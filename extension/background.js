(() => {
  "use strict";

  const NATIVE_HOST_NAME = "com.nekobeacon.host";
  const ALLOWED_ORIGIN = "https://music.youtube.com";
  const VALID_STATUSES = new Set(["playing", "paused", "stopped"]);
  const RECONNECT_BACKOFF_MS = [3000, 6000, 12000, 30000, 30000];

  const tabStates = new Map();
  let nextPortId = 1;
  let activePortId = null;

  let nativePort = null;
  let nativeConnected = false;
  let lastError = "";
  let lastTrack = null;
  let reconnectTimer = null;
  let reconnectAttempts = 0;

  function isTrustedSender(sender) {
    if (!sender || sender.id !== chrome.runtime.id) {
      return false;
    }
    if (!sender.tab || sender.tab.incognito) {
      return false;
    }
    if (sender.frameId !== 0) {
      return false;
    }
    if (typeof sender.url !== "string" || !sender.url.startsWith(`${ALLOWED_ORIGIN}/`)) {
      return false;
    }
    if (typeof sender.origin === "string") {
      if (sender.origin !== ALLOWED_ORIGIN) {
        return false;
      }
    } else {
      try {
        if (new URL(sender.url).origin !== ALLOWED_ORIGIN) {
          return false;
        }
      } catch {
        return false;
      }
    }
    return true;
  }

  function normalizePayload(raw) {
    if (!raw || typeof raw !== "object") {
      return null;
    }
    if (raw.v !== 1 || !VALID_STATUSES.has(raw.status)) {
      return null;
    }
    if (
      typeof raw.bootId !== "string" ||
      typeof raw.seq !== "number" ||
      !Number.isFinite(raw.seq) ||
      typeof raw.sentAtMs !== "number" ||
      !Number.isFinite(raw.sentAtMs)
    ) {
      return null;
    }
    return {
      v: 1,
      source: "desktop",
      bootId: raw.bootId.slice(0, 64),
      seq: Math.max(0, Math.floor(raw.seq)),
      sentAtMs: Math.floor(raw.sentAtMs),
      status: raw.status,
      title: typeof raw.title === "string" ? raw.title.slice(0, 256) : "",
      artist: typeof raw.artist === "string" ? raw.artist.slice(0, 256) : "",
      album: typeof raw.album === "string" ? raw.album.slice(0, 256) : "",
      durationMs:
        typeof raw.durationMs === "number" && Number.isFinite(raw.durationMs)
          ? Math.max(0, Math.floor(raw.durationMs))
          : 0,
      positionMs:
        typeof raw.positionMs === "number" && Number.isFinite(raw.positionMs)
          ? Math.max(0, Math.floor(raw.positionMs))
          : 0,
      videoId: typeof raw.videoId === "string" ? raw.videoId.slice(0, 16) : "",
      artworkUrl: typeof raw.artworkUrl === "string" ? raw.artworkUrl.slice(0, 300) : "",
    };
  }

  function clearReconnectTimer() {
    if (reconnectTimer) {
      clearTimeout(reconnectTimer);
      reconnectTimer = null;
    }
  }

  function connectNativeHost() {
    if (nativePort) {
      return nativePort;
    }
    try {
      const port = chrome.runtime.connectNative(NATIVE_HOST_NAME);
      nativePort = port;
      nativeConnected = false;

      port.onMessage.addListener((msg) => {
        if (msg && msg.ok === true) {
          nativeConnected = true;
          lastError = "";
          reconnectAttempts = 0;
          clearReconnectTimer();
        } else if (msg && msg.ok === false) {
          nativeConnected = false;
          lastError =
            typeof msg.error === "string" && msg.error
              ? msg.error
              : "Native host reported an error";
        }
      });

      port.onDisconnect.addListener(() => {
        const err = chrome.runtime.lastError;
        lastError = err ? err.message : "Native host disconnected";
        if (nativePort === port) {
          nativePort = null;
        }
        nativeConnected = false;
        scheduleNativeReconnect();
      });

      return port;
    } catch (err) {
      lastError = err instanceof Error ? err.message : String(err);
      nativePort = null;
      nativeConnected = false;
      scheduleNativeReconnect();
      return null;
    }
  }

  function scheduleNativeReconnect() {
    if (reconnectTimer || !lastTrack || lastTrack.status === "stopped") {
      return;
    }
    if (reconnectAttempts >= RECONNECT_BACKOFF_MS.length) {
      return;
    }
    const delayMs = RECONNECT_BACKOFF_MS[reconnectAttempts];
    reconnectAttempts += 1;
    reconnectTimer = setTimeout(() => {
      reconnectTimer = null;
      const port = connectNativeHost();
      if (port && lastTrack && lastTrack.status !== "stopped") {
        sendToNative(lastTrack, true);
      }
    }, delayMs);
  }

  function sendToNative(payload, fromReconnect = false) {
    const prevStatus = lastTrack ? lastTrack.status : "stopped";
    lastTrack = payload;
    if (payload.status === "stopped") {
      clearReconnectTimer();
      reconnectAttempts = 0;
    } else if (!fromReconnect && prevStatus === "stopped") {
      reconnectAttempts = 0;
    }
    const port = connectNativeHost();
    if (!port) {
      return;
    }
    try {
      port.postMessage(payload);
    } catch (err) {
      lastError = err instanceof Error ? err.message : String(err);
      try {
        port.disconnect();
      } catch {
        // Ignore disconnect error.
      }
      if (nativePort === port) {
        nativePort = null;
      }
      nativeConnected = false;
      scheduleNativeReconnect();
    }
  }

  function buildFallbackPayload(payload) {
    const now = Date.now();
    const elapsed = Math.max(0, now - (payload.sentAtMs || now));
    let nextPos = (payload.positionMs || 0) + elapsed;
    if (payload.durationMs > 0 && nextPos > payload.durationMs) {
      nextPos = payload.durationMs;
    }
    return {
      ...payload,
      positionMs: Math.floor(nextPos),
      sentAtMs: now,
    };
  }

  function pickFallbackPlayingTab(excludePortId = null) {
    for (const [id, entry] of tabStates.entries()) {
      if (id !== excludePortId && entry.lastPayload && entry.lastPayload.status === "playing") {
        return { id, payload: buildFallbackPayload(entry.lastPayload) };
      }
    }
    return null;
  }

  chrome.runtime.onConnect.addListener((port) => {
    if (port.name !== "ytm-tab" || !isTrustedSender(port.sender)) {
      try {
        port.disconnect();
      } catch {
        // Ignore disconnect error.
      }
      return;
    }

    const portId = nextPortId++;
    tabStates.set(portId, { port, lastPayload: null });

    port.onMessage.addListener((msg) => {
      if (!msg || msg.type !== "track_state") {
        return;
      }
      const payload = normalizePayload(msg.payload);
      if (!payload) {
        return;
      }
      tabStates.set(portId, { port, lastPayload: payload });

      if (payload.status === "playing") {
        activePortId = portId;
        sendToNative(payload);
        return;
      }

      if (activePortId === portId || activePortId === null) {
        if (payload.status === "paused" || payload.status === "stopped") {
          const fallback = pickFallbackPlayingTab(portId);
          if (fallback) {
            activePortId = fallback.id;
            sendToNative(fallback.payload);
            return;
          }
          if (payload.status === "stopped") {
            activePortId = null;
          }
        }
        sendToNative(payload);
      }
    });

    port.onDisconnect.addListener(() => {
      if (chrome.runtime.lastError) {
        // Tab closed or navigated away.
      }
      const prev = tabStates.get(portId);
      tabStates.delete(portId);

      if (activePortId === portId) {
        const fallback = pickFallbackPlayingTab();
        if (fallback) {
          activePortId = fallback.id;
          sendToNative(fallback.payload);
        } else {
          activePortId = null;
          if (prev && prev.lastPayload && prev.lastPayload.status !== "stopped") {
            sendToNative({
              v: 1,
              source: "desktop",
              bootId: prev.lastPayload.bootId,
              seq: (prev.lastPayload.seq || 0) + 1,
              sentAtMs: Date.now(),
              status: "stopped",
              title: "",
              artist: "",
              album: "",
              durationMs: 0,
              positionMs: 0,
              videoId: "",
              artworkUrl: "",
            });
          }
        }
      }
    });
  });

  chrome.runtime.onMessage.addListener((msg, sender, sendResponse) => {
    const extPrefix = chrome.runtime.getURL("");
    if (
      !sender ||
      sender.id !== chrome.runtime.id ||
      typeof sender.url !== "string" ||
      !extPrefix ||
      !sender.url.startsWith(extPrefix)
    ) {
      return false;
    }
    if (msg && msg.type === "get_status") {
      sendResponse({
        connected: nativeConnected,
        lastError,
        tabCount: tabStates.size,
        extensionId: chrome.runtime.id,
        lastTrack: lastTrack
          ? {
              status: lastTrack.status,
              title: lastTrack.title,
              artist: lastTrack.artist,
            }
          : null,
      });
      return false;
    }
    return false;
  });
})();
