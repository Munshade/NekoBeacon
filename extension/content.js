(() => {
  "use strict";

  if (window.location.origin !== "https://music.youtube.com") {
    return;
  }

  const ALLOWED_ARTWORK_HOSTS = new Set([
    "lh3.googleusercontent.com",
    "i.ytimg.com",
  ]);
  const MAX_ARTWORK_URL_LEN = 300;
  const VIDEO_ID_RE = /^[A-Za-z0-9_-]{11}$/;
  const YTIMG_ID_RE = /https:\/\/i\.ytimg\.com\/vi(?:_webp)?\/([A-Za-z0-9_-]{11})\//;
  const KEEPALIVE_MS = 20000;
  const SEEK_THRESHOLD_MS = 2500;
  const VIDEO_EVENTS = ["play", "pause", "ended", "seeked", "loadedmetadata", "playing"];

  const bootId =
    typeof crypto !== "undefined" && typeof crypto.randomUUID === "function"
      ? crypto.randomUUID()
      : `${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 12)}`;

  let seq = 0;
  let port = null;
  let reconnectTimer = null;
  let portReconnectAttempts = 0;
  let coalesceTimer = null;
  let boundVideo = null;

  let lastSentKey = "";
  let lastSentStatus = "stopped";
  let lastSentPosMs = 0;
  let lastSentAtMs = 0;

  let lastLocationHref = window.location.href;
  let titleForCurrentLocation = "";
  let lastObservedVideo = null;
  let lastObservedTrackIdentity = "";
  let lastObservedDomDurationMs = 0;
  let gaplessMismatchDetected = false;

  function sanitizeArtworkUrl(raw) {
    if (!raw || typeof raw !== "string" || raw.length > MAX_ARTWORK_URL_LEN) {
      return "";
    }
    if (/[\x00-\x1f\x7f]/.test(raw)) {
      return "";
    }
    try {
      const parsed = new URL(raw);
      if (parsed.protocol !== "https:") {
        return "";
      }
      if (parsed.username || parsed.password || parsed.port) {
        return "";
      }
      if (!ALLOWED_ARTWORK_HOSTS.has(parsed.hostname.toLowerCase())) {
        return "";
      }
      const out = parsed.toString();
      return out.length <= MAX_ARTWORK_URL_LEN ? out : "";
    } catch {
      return "";
    }
  }

  function upgradeArtworkSize(raw) {
    const clean = sanitizeArtworkUrl(raw);
    if (!clean) {
      return "";
    }
    try {
      const parsed = new URL(clean);
      if (parsed.hostname.toLowerCase() === "lh3.googleusercontent.com") {
        parsed.pathname = parsed.pathname.replace(
          /=(?:w\d+-h\d+|s\d+)[^/]*$/,
          "=w544-h544-l90-rj",
        );
      }
      return sanitizeArtworkUrl(parsed.toString());
    } catch {
      return clean;
    }
  }

  function pickBestArtwork(metadata) {
    if (
      !metadata ||
      !metadata.artwork ||
      typeof metadata.artwork.length !== "number" ||
      metadata.artwork.length === 0
    ) {
      return "";
    }
    let bestUrl = "";
    let bestArea = -1;
    for (const item of metadata.artwork) {
      if (!item || typeof item.src !== "string") {
        continue;
      }
      const clean = upgradeArtworkSize(item.src);
      if (!clean) {
        continue;
      }
      let area = 0;
      if (typeof item.sizes === "string") {
        const match = /(\d+)x(\d+)/.exec(item.sizes);
        if (match) {
          area = Number(match[1]) * Number(match[2]);
        }
      }
      if (area >= bestArea) {
        bestArea = area;
        bestUrl = clean;
      }
    }
    return bestUrl;
  }

  function isAdPlaying() {
    return Boolean(
      document.querySelector(
        "#movie_player.ad-showing, #movie_player.ad-interrupting, ytmusic-player.ad-showing, .html5-video-player.ad-showing, .html5-video-player.ad-interrupting",
      ),
    );
  }

  function findMainVideo() {
    const main = document.querySelector("video.html5-main-video");
    if (main) {
      return main;
    }
    const videos = Array.from(document.querySelectorAll("video"));
    const active = videos.find(
      (v) =>
        !v.paused ||
        v.readyState > 0 ||
        (Number.isFinite(v.duration) && v.duration > 0) ||
        Boolean(v.currentSrc),
    );
    return active || videos[0] || null;
  }

  function extractVideoId(currentTitle) {
    const href = window.location.href;
    if (href !== lastLocationHref) {
      lastLocationHref = href;
      titleForCurrentLocation = currentTitle || "";
    } else if (!titleForCurrentLocation && currentTitle) {
      titleForCurrentLocation = currentTitle;
    }

    // Prefer player-bar links and thumbnails over location.search to avoid SPA desync.
    const linkSelectors = [
      "ytmusic-player-bar a.ytp-title-link",
      "a.ytp-title-link",
      "ytmusic-player-bar .title a",
      'ytmusic-player-bar a[href*="watch?v="]',
      'ytmusic-player-queue-item[selected] a[href*="watch?v="]',
    ];
    for (const selector of linkSelectors) {
      const el = document.querySelector(selector);
      if (el && el.href) {
        try {
          const v = new URL(el.href).searchParams.get("v");
          if (v && VIDEO_ID_RE.test(v)) {
            return v;
          }
        } catch {
          // Ignore malformed hrefs.
        }
      }
    }

    const imgSelectors = [
      "ytmusic-player-bar img.image",
      "ytmusic-player-bar .thumbnail-image-wrapper img",
      "#song-image img#img",
      "ytmusic-player img#img",
      "ytmusic-player-queue-item[selected] img",
    ];
    for (const selector of imgSelectors) {
      const img = document.querySelector(selector);
      const src = img ? img.currentSrc || img.src || "" : "";
      const match = YTIMG_ID_RE.exec(src);
      if (match && VIDEO_ID_RE.test(match[1])) {
        return match[1];
      }
    }

    // Avoid returning a stale location.search videoId if the track title changed without a URL change.
    if (!currentTitle || !titleForCurrentLocation || currentTitle === titleForCurrentLocation) {
      const pageVideoId = new URLSearchParams(window.location.search).get("v");
      if (pageVideoId && VIDEO_ID_RE.test(pageVideoId)) {
        return pageVideoId;
      }
    }

    return "";
  }

  function firstNonEmptyText(selectors) {
    for (const selector of selectors) {
      const el = document.querySelector(selector);
      if (el && el.textContent) {
        const text = el.textContent.replace(/\s+/g, " ").trim();
        if (text.length > 0) {
          return text;
        }
      }
    }
    return "";
  }

  function extractDomMetadata() {
    let title = firstNonEmptyText([
      "ytmusic-player-bar .content-info-wrapper yt-formatted-string.title",
      "ytmusic-player-bar .middle-controls yt-formatted-string.title",
      "ytmusic-player-bar .content-info-wrapper .title",
    ]);

    if (!title) {
      const bar = document.querySelector("ytmusic-player-bar");
      if (bar) {
        for (const el of bar.querySelectorAll(".title")) {
          const text = el.textContent ? el.textContent.replace(/\s+/g, " ").trim() : "";
          if (text.length > 0) {
            title = text;
            break;
          }
        }
      }
    }

    let artist = "";
    let album = "";
    const bylineText = firstNonEmptyText([
      "ytmusic-player-bar .content-info-wrapper .byline",
      "ytmusic-player-bar .middle-controls .byline",
      "ytmusic-player-bar .subtitle",
      "ytmusic-player-bar .byline",
    ]);
    if (bylineText) {
      const parts = bylineText
        .split("\u2022")
        .map((s) => s.trim())
        .filter(Boolean);
      artist = parts[0] || "";
      if (
        parts[1] &&
        !/^\d{4}$/.test(parts[1]) &&
        !/^\d[\d.,]*[KMB]?\s+(?:views|plays|likes)$/i.test(parts[1])
      ) {
        album = parts[1];
      }
    }

    let artworkUrl = "";
    const artSelectors = [
      "ytmusic-player-bar img.image",
      "ytmusic-player-bar .thumbnail-image-wrapper img",
      "#song-image img#img",
      "ytmusic-player img#img",
    ];
    for (const selector of artSelectors) {
      const img = document.querySelector(selector);
      if (!img) {
        continue;
      }
      const candidate = upgradeArtworkSize(img.currentSrc || img.src || "");
      if (candidate) {
        artworkUrl = candidate;
        break;
      }
    }

    return { title, artist, album, artworkUrl };
  }

  function parseClockToMs(text) {
    if (!text || typeof text !== "string") {
      return -1;
    }
    const clean = text.trim();
    if (!/^\d{1,3}(?:[:.]\d{2}){1,2}$/.test(clean)) {
      return -1;
    }
    const parts = clean.split(/[:.]/).map(Number);
    if (parts.some((n) => !Number.isFinite(n) || n < 0)) {
      return -1;
    }
    let totalSec = 0;
    if (parts.length === 2) {
      totalSec = parts[0] * 60 + parts[1];
    } else if (parts.length === 3) {
      totalSec = parts[0] * 3600 + parts[1] * 60 + parts[2];
    } else {
      return -1;
    }
    return totalSec * 1000;
  }

  function extractDomTiming() {
    // Prefer the player bar's per-track clock over <video>.currentTime/duration,
    // because YouTube Music MSE gapless playback appends playlist tracks onto one
    // cumulative <video> timeline.
    const timeText = firstNonEmptyText([
      "ytmusic-player-bar span.time-info",
      "ytmusic-player-bar .time-info",
    ]);
    if (timeText) {
      const parts = timeText.split("/");
      if (parts.length === 2) {
        const posMs = parseClockToMs(parts[0]);
        const durMs = parseClockToMs(parts[1]);
        if (durMs > 0 && posMs >= 0 && posMs <= durMs + 2000) {
          return {
            durationMs: durMs,
            positionMs: Math.min(posMs, durMs),
          };
        }
      }
    }

    const slider = document.querySelector("ytmusic-player-bar #progress-bar");
    if (slider) {
      const propMax =
        typeof slider.max === "number" || (typeof slider.max === "string" && slider.max !== "")
          ? Number(slider.max)
          : NaN;
      const propNow =
        typeof slider.value === "number" || (typeof slider.value === "string" && slider.value !== "")
          ? Number(slider.value)
          : NaN;
      const attrMax = slider.getAttribute("aria-valuemax") ?? slider.getAttribute("max");
      const attrNow = slider.getAttribute("aria-valuenow") ?? slider.getAttribute("value");
      const maxSec =
        Number.isFinite(propMax) && propMax > 0
          ? propMax
          : attrMax !== null && attrMax !== ""
            ? Number(attrMax)
            : NaN;
      const nowSec =
        Number.isFinite(propNow) && propNow >= 0
          ? propNow
          : attrNow !== null && attrNow !== ""
            ? Number(attrNow)
            : NaN;
      if (
        Number.isFinite(maxSec) &&
        maxSec > 0 &&
        Number.isFinite(nowSec) &&
        nowSec >= 0 &&
        nowSec <= maxSec + 2
      ) {
        return {
          durationMs: Math.round(maxSec * 1000),
          positionMs: Math.round(Math.min(nowSec, maxSec) * 1000),
        };
      }
    }

    return null;
  }

  function stoppedState() {
    return {
      v: 1,
      source: "desktop",
      bootId,
      seq,
      sentAtMs: Date.now(),
      status: "stopped",
      title: "",
      artist: "",
      album: "",
      durationMs: 0,
      positionMs: 0,
      videoId: "",
      artworkUrl: "",
    };
  }

  function readCurrentState() {
    if (isAdPlaying()) {
      return stoppedState();
    }

    const video = findMainVideo();
    let mediaMeta = null;
    try {
      mediaMeta =
        typeof navigator !== "undefined" && navigator.mediaSession
          ? navigator.mediaSession.metadata
          : null;
    } catch {
      mediaMeta = null;
    }
    const domMeta = extractDomMetadata();

    const videoActive =
      Boolean(video) &&
      (video.readyState > 0 ||
        !video.paused ||
        video.currentTime > 0 ||
        (Number.isFinite(video.duration) && video.duration > 0));

    // Never fall back to document.title so playlist/search page titles cannot leak.
    const title = (mediaMeta?.title || domMeta.title || "").trim();
    const artist = (mediaMeta?.artist || domMeta.artist || "").trim();
    const album = (mediaMeta?.album || domMeta.album || "").trim();
    const artworkUrl = pickBestArtwork(mediaMeta) || domMeta.artworkUrl || "";
    const videoId = extractVideoId(title);

    const hasTrack = title.length > 0 && videoActive;
    if (!hasTrack) {
      return stoppedState();
    }

    if (video !== lastObservedVideo) {
      lastObservedVideo = video;
      gaplessMismatchDetected = false;
    }
    const trackIdentity = `${title}|${artist}`;
    if (trackIdentity !== lastObservedTrackIdentity) {
      lastObservedTrackIdentity = trackIdentity;
      lastObservedDomDurationMs = 0;
    }

    const domTiming = extractDomTiming();
    const videoDurMs =
      Number.isFinite(video.duration) && video.duration > 0
        ? Math.round(video.duration * 1000)
        : 0;
    const videoPosMs =
      Number.isFinite(video.currentTime) && video.currentTime >= 0
        ? Math.round(video.currentTime * 1000)
        : 0;

    let durationMs = 0;
    let positionMs = 0;
    if (domTiming) {
      durationMs = domTiming.durationMs;
      positionMs = domTiming.positionMs;
      lastObservedDomDurationMs = domTiming.durationMs;
      if (videoDurMs > 0) {
        const diff = Math.abs(videoDurMs - domTiming.durationMs);
        if (diff > 5000) {
          gaplessMismatchDetected = true;
        } else if (diff <= 2000) {
          gaplessMismatchDetected = false;
        }
      }
    } else if (videoDurMs > 0 && !gaplessMismatchDetected) {
      const matchesPriorDom =
        lastObservedDomDurationMs === 0 ||
        Math.abs(videoDurMs - lastObservedDomDurationMs) <= 5000;
      if (matchesPriorDom && videoPosMs <= videoDurMs + 2000) {
        durationMs = videoDurMs;
        positionMs = Math.min(videoPosMs, videoDurMs);
      }
    }
    const status = video.ended
      ? "stopped"
      : video.paused
        ? "paused"
        : "playing";

    return {
      v: 1,
      source: "desktop",
      bootId,
      seq,
      sentAtMs: Date.now(),
      status,
      title,
      artist,
      album,
      durationMs,
      positionMs,
      videoId,
      artworkUrl,
    };
  }

  function ensurePort() {
    if (port) {
      return port;
    }
    try {
      const connectedAt = Date.now();
      const nextPort = chrome.runtime.connect({ name: "ytm-tab" });
      nextPort.onDisconnect.addListener(() => {
        if (chrome.runtime.lastError) {
          // Service worker or Gecko event page asleep or reloaded; reconnect so popup reflects active tab.
        }
        if (port === nextPort) {
          port = null;
        }
        if (Date.now() - connectedAt > 10000) {
          portReconnectAttempts = 0;
        }
        if (!reconnectTimer) {
          const delayMs = Math.min(1000 * Math.pow(2, portReconnectAttempts), 15000);
          portReconnectAttempts += 1;
          reconnectTimer = setTimeout(() => {
            reconnectTimer = null;
            const reconnected = ensurePort();
            if (reconnected && readCurrentState().status !== "stopped") {
              evaluateAndSend(true);
            }
          }, delayMs);
        }
      });
      port = nextPort;
      return port;
    } catch {
      return null;
    }
  }

  function postState(state) {
    const activePort = ensurePort();
    if (!activePort) {
      return;
    }
    seq += 1;
    state.seq = seq;
    state.sentAtMs = Date.now();
    try {
      activePort.postMessage({ type: "track_state", payload: state });
      lastSentKey = `${state.title}|${state.artist}|${state.album}|${state.videoId}|${state.artworkUrl}|${state.durationMs}`;
      lastSentStatus = state.status;
      lastSentPosMs = state.positionMs;
      lastSentAtMs = state.sentAtMs;
    } catch {
      port = null;
    }
  }

  function evaluateAndSend(force) {
    const state = readCurrentState();
    const key = `${state.title}|${state.artist}|${state.album}|${state.videoId}|${state.artworkUrl}|${state.durationMs}`;
    const now = state.sentAtMs;

    if (state.status === "stopped") {
      if (lastSentStatus !== "stopped") {
        postState(state);
      }
      return;
    }

    let shouldSend = Boolean(force);
    if (key !== lastSentKey || state.status !== lastSentStatus) {
      shouldSend = true;
    } else if (state.status === "playing") {
      const expectedPos = lastSentPosMs + (now - lastSentAtMs);
      if (Math.abs(state.positionMs - expectedPos) > SEEK_THRESHOLD_MS) {
        shouldSend = true;
      } else if (now - lastSentAtMs >= KEEPALIVE_MS) {
        shouldSend = true;
      }
    }

    if (shouldSend) {
      postState(state);
    }
  }

  function scheduleCoalescedEval(force) {
    if (coalesceTimer) {
      clearTimeout(coalesceTimer);
    }
    coalesceTimer = setTimeout(() => {
      coalesceTimer = null;
      evaluateAndSend(force);
    }, 150);
  }

  const onVideoEvent = () => scheduleCoalescedEval(true);

  function bindVideoListeners() {
    const video = findMainVideo();
    if (video === boundVideo) {
      return;
    }
    if (boundVideo) {
      for (const evt of VIDEO_EVENTS) {
        boundVideo.removeEventListener(evt, onVideoEvent);
      }
    }
    boundVideo = video;
    if (boundVideo) {
      for (const evt of VIDEO_EVENTS) {
        boundVideo.addEventListener(evt, onVideoEvent, {
          passive: true,
        });
      }
    }
  }

  function sendStoppedImmediately() {
    if (lastSentStatus === "stopped") {
      return;
    }
    postState(stoppedState());
  }

  window.addEventListener("pagehide", sendStoppedImmediately, { passive: true });
  window.addEventListener("beforeunload", sendStoppedImmediately, { passive: true });

  bindVideoListeners();
  ensurePort();
  setTimeout(() => evaluateAndSend(true), 300);
  setInterval(() => {
    bindVideoListeners();
    evaluateAndSend(false);
  }, 1000);
})();
