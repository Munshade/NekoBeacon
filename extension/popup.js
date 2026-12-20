(() => {
  "use strict";

  const statusPill = document.getElementById("status-pill");
  const trackTitle = document.getElementById("track-title");
  const trackArtist = document.getElementById("track-artist");
  const helpCard = document.getElementById("help-card");
  const helpText = document.getElementById("help-text");
  const setupCmd = document.getElementById("setup-cmd");
  const copyBtn = document.getElementById("copy-btn");
  const devDetails = document.getElementById("dev-details");
  const errorText = document.getElementById("error-text");

  const isGecko = chrome.runtime.getURL("").startsWith("moz-extension://");
  let cmdString = "";

  chrome.runtime.sendMessage({ type: "get_status" }, (resp) => {
    if (chrome.runtime.lastError || !resp) {
      statusPill.textContent = "Unavailable";
      statusPill.className = "pill warn";
      return;
    }

    const registerFlag = isGecko ? "--register-firefox" : "--register-chromium";
    const safeExtId = String(resp.extensionId || "").replace(/'/g, "''");
    cmdString = `& "$env:LOCALAPPDATA\\Programs\\NekoBeacon\\nekobeacon-setup.exe" ${registerFlag} '${safeExtId}'`;
    setupCmd.textContent = cmdString;

    if (resp.connected) {
      statusPill.textContent = "Connected";
      statusPill.className = "pill ok";
      helpCard.classList.remove("show");
    } else if (resp.lastError) {
      statusPill.textContent = "Disconnected";
      statusPill.className = "pill warn";
      helpCard.classList.add("show");
      if (/forbidden/i.test(resp.lastError)) {
        helpText.textContent =
          "This unpacked extension ID is not registered yet. Open Developer / Unpacked Extension Setup below and run the register command.";
        if (devDetails) {
          devDetails.open = true;
        }
      } else {
        helpText.textContent =
          "Make sure NekoBeacon is installed and running in your Windows system tray.";
      }
      errorText.textContent = resp.lastError;
    } else {
      statusPill.textContent = "Standby";
      statusPill.className = "pill";
      helpCard.classList.remove("show");
    }

    if (resp.lastTrack && resp.lastTrack.status !== "stopped" && resp.lastTrack.title) {
      trackTitle.textContent =
        resp.lastTrack.status === "paused"
          ? `${resp.lastTrack.title} (Paused)`
          : resp.lastTrack.title;
      trackArtist.textContent = resp.lastTrack.artist || "music.youtube.com";
    } else if (typeof resp.tabCount === "number" && resp.tabCount > 0) {
      trackTitle.textContent = "Idle";
      trackArtist.textContent = "Connected to music.youtube.com tab, waiting for playback";
    } else {
      trackTitle.textContent = "Idle";
      trackArtist.textContent = "Open or refresh music.youtube.com to connect";
    }
  });

  copyBtn.addEventListener("click", async () => {
    if (!cmdString) {
      return;
    }
    try {
      await navigator.clipboard.writeText(cmdString);
      copyBtn.textContent = "Copied!";
      setTimeout(() => {
        copyBtn.textContent = "Copy Register Command";
      }, 1500);
    } catch {
      copyBtn.textContent = "Copy failed";
    }
  });
})();
