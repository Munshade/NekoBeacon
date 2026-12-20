(() => {
  "use strict";
  let currentURI = "";
  let advLoaded = false;
  let statusEpoch = 0;

  const el = (id) => document.getElementById(id);
  const toast = (msg) => {
    const t = el("toast");
    t.textContent = msg;
    t.classList.add("show");
    setTimeout(() => t.classList.remove("show"), 2600);
  };

  async function api(path, body) {
    const opts = body !== undefined
      ? {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify(body),
        }
      : { method: "GET" };
    const res = await fetch(path, opts);
    if (!res.ok) {
      const text = await res.text();
      throw new Error(text.trim() || ("HTTP " + res.status));
    }
    return res.json();
  }

  function closeQRPanel() {
    el("qr-panel").classList.remove("open");
    el("qr-img").removeAttribute("src");
    el("qr-uri").textContent = "";
    currentURI = "";
  }

  function renderStatus(s) {
    const overall = el("overall-pill");
    if (s.paused) {
      overall.textContent = "Paused";
      overall.className = "pill warn";
    } else if (s.activeTrack) {
      overall.textContent = "Sharing Live";
      overall.className = "pill ok";
    } else {
      overall.textContent = "Running";
      overall.className = "pill ok";
    }

    el("app-id-warning").classList.toggle("show", !s.hasEffectiveDiscordAppId);

    const relayErrBanner = el("relay-error-banner");
    if (s.relayError) {
      relayErrBanner.textContent = "Relay error: " + s.relayError;
      relayErrBanner.classList.add("show");
    } else {
      relayErrBanner.textContent = "";
      relayErrBanner.classList.remove("show");
    }

    el("now-playing").textContent = s.activeTrack || "Idle (play a track on YouTube Music)";

    let relayLabel = "Phone: Not paired";
    if (s.relayError) {
      relayLabel = "Phone relay: Auth error";
    } else if (s.pairingPending) {
      relayLabel = s.relayConnected ? "Phone pairing: Waiting for scan" : "Phone pairing: Connecting...";
    } else if (s.phonePaired) {
      relayLabel = s.relayConnected ? "Phone relay: Connected" : "Phone relay: Connecting...";
    }

    const discordLabel = s.discordConnected ? "Connected" : "Ready (connects on playback)";
    el("conn-summary").textContent = "Discord: " + discordLabel + " | " + relayLabel;

    el("btn-pause").textContent = s.paused ? "Resume Sharing" : "Pause Sharing";

    const hasRelay = !!s.hasEffectiveRelayUrl;
    el("no-relay-notice").classList.toggle("show", !hasRelay);
    el("btn-pair").disabled = !hasRelay;

    const phonePill = el("phone-pill");
    if (s.relayError && (s.phonePaired || s.pairingPending)) {
      phonePill.textContent = "Relay Error";
      phonePill.className = "pill err";
    } else if (s.pairingPending) {
      phonePill.textContent = "Waiting for Scan";
      phonePill.className = "pill warn";
    } else if (s.phonePaired) {
      phonePill.textContent = s.relayConnected ? "Paired (Online)" : "Paired";
      phonePill.className = "pill ok";
    } else {
      phonePill.textContent = "Not Paired";
      phonePill.className = "pill";
    }

    el("btn-unpair").classList.toggle("hidden", !s.phonePaired);
    el("btn-pair").textContent = s.phonePaired ? "Re-pair Android Phone" : "Pair Android Phone";

    el("sel-display-mode").value = String(s.displayMode);
    el("chk-ext-art").checked = !!s.externalArtwork;
    el("chk-autostart").checked = !!s.autostart;

    const keyPill = el("relay-key-pill");
    if (s.hasRelayAccessKey) {
      keyPill.textContent = "Saved (encrypted)";
      keyPill.className = "pill ok";
      el("clear-relay-key-wrap").classList.remove("hidden");
    } else {
      keyPill.textContent = "Not set";
      keyPill.className = "pill";
      el("clear-relay-key-wrap").classList.add("hidden");
      el("chk-clear-relay-key").checked = false;
    }

    if (!advLoaded) {
      el("inp-relay-url").value = s.customRelayUrl || "";
      el("inp-discord-id").value = s.customDiscordAppId || "";
      advLoaded = true;
    }

    if (s.pairingConfirmed && el("qr-panel").classList.contains("open")) {
      closeQRPanel();
      toast("Android phone paired and verified!");
    } else if (!s.pairingPending && !s.pairingConfirmed && el("qr-panel").classList.contains("open")) {
      closeQRPanel();
    }
  }

  async function refresh() {
    if (document.hidden) {
      return;
    }
    const epoch = statusEpoch;
    try {
      const s = await api("/api/status");
      if (epoch !== statusEpoch) {
        return;
      }
      renderStatus(s);
    } catch {
      if (epoch !== statusEpoch) {
        return;
      }
      el("overall-pill").textContent = "Disconnected";
      el("overall-pill").className = "pill warn";
    }
  }

  el("btn-pause").addEventListener("click", async () => {
    statusEpoch += 1;
    try {
      const s = await api("/api/toggle-pause", {});
      statusEpoch += 1;
      renderStatus(s);
    } catch (err) {
      toast("Failed: " + err.message);
    }
  });

  el("sel-display-mode").addEventListener("change", async (e) => {
    statusEpoch += 1;
    try {
      const s = await api("/api/preferences", { displayMode: Number(e.target.value) });
      statusEpoch += 1;
      renderStatus(s);
      toast("Display mode updated");
    } catch (err) {
      toast("Failed: " + err.message);
    }
  });

  el("chk-ext-art").addEventListener("change", async (e) => {
    statusEpoch += 1;
    try {
      const s = await api("/api/preferences", { externalArtwork: e.target.checked });
      statusEpoch += 1;
      renderStatus(s);
      toast(e.target.checked ? "External cover art enabled" : "External cover art disabled");
    } catch (err) {
      toast("Failed: " + err.message);
    }
  });

  el("chk-autostart").addEventListener("change", async (e) => {
    statusEpoch += 1;
    try {
      const s = await api("/api/preferences", { autostart: e.target.checked });
      statusEpoch += 1;
      renderStatus(s);
      toast(e.target.checked ? "Windows startup enabled" : "Windows startup disabled");
    } catch (err) {
      toast("Failed: " + err.message);
    }
  });

  el("btn-pair").addEventListener("click", async () => {
    statusEpoch += 1;
    try {
      const p = await api("/api/pair/start", {});
      statusEpoch += 1;
      currentURI = p.pairingUri;
      const qrSrc = p.qrDataUri || ("data:image/svg+xml;base64," + btoa(p.qrSvg));
      el("qr-img").setAttribute("src", qrSrc);
      el("qr-uri").textContent = p.pairingUri;
      el("qr-panel").classList.add("open");
      await refresh();
    } catch (err) {
      toast("Pairing failed: " + err.message);
    }
  });

  el("btn-close-qr").addEventListener("click", async () => {
    statusEpoch += 1;
    closeQRPanel();
    try {
      await api("/api/pair/dismiss", {});
      statusEpoch += 1;
      await refresh();
    } catch {}
  });

  el("btn-copy-uri").addEventListener("click", async () => {
    if (!currentURI) return;
    try {
      await navigator.clipboard.writeText(currentURI);
      toast("Pairing link copied");
    } catch {
      toast("Clipboard copy failed");
    }
  });

  el("btn-unpair").addEventListener("click", async () => {
    statusEpoch += 1;
    try {
      const s = await api("/api/pair/unpair", {});
      statusEpoch += 1;
      closeQRPanel();
      renderStatus(s);
      toast("Phone unpaired and keys cleared");
    } catch (err) {
      toast("Failed: " + err.message);
    }
  });

  el("btn-save-adv").addEventListener("click", async () => {
    statusEpoch += 1;
    try {
      const s = await api("/api/advanced", {
        relayUrl: el("inp-relay-url").value.trim(),
        relayAccessKey: el("inp-relay-key").value.trim(),
        clearRelayAccessKey: el("chk-clear-relay-key").checked,
        discordAppId: el("inp-discord-id").value.trim(),
      });
      statusEpoch += 1;
      el("inp-relay-key").value = "";
      el("chk-clear-relay-key").checked = false;
      closeQRPanel();
      renderStatus(s);
      toast("Advanced settings saved");
    } catch (err) {
      toast("Save failed: " + err.message);
    }
  });

  document.addEventListener("visibilitychange", () => {
    if (!document.hidden) {
      refresh();
    }
  });

  refresh();
  setInterval(refresh, 2000);
})();
