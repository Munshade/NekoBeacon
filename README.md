<p align="center">
  <img src="assets/nekobeacon-icon-512.png" width="112" alt="NekoBeacon icon" />
</p>

<h1 align="center">NekoBeacon</h1>

<p align="center">
  <strong>Show what you're listening to on YouTube Music in Discord — lightweight, private, and cross-device.</strong><br/>
  Works across <strong>Windows</strong> (Chrome, Brave, Edge, Firefox, Zen Browser) and <strong>Android</strong>.
</p>

<p align="center">
  <a href="https://github.com/Munshade/NekoBeacon/releases/latest"><strong>Download Latest Release</strong></a>
  &nbsp;&middot;&nbsp;
  <a href="#install-in-2-minutes">Install Guide</a>
  &nbsp;&middot;&nbsp;
  <a href="PRIVACY.md">Privacy Policy</a>
  &nbsp;&middot;&nbsp;
  <a href="docs/self-hosting.md">Self-Host Relay</a>
</p>

<p align="center">
  <img src="assets/preview.png" width="760" alt="NekoBeacon preview showing browser extension popup and Discord Listening status" />
</p>

---

## Why NekoBeacon?

- **Tiny & fast:** A single lightweight Windows tray app (~8 MB, zero Electron bloat) that stays out of your way.
- **Strictly YouTube Music only:** The browser extension only runs on `https://music.youtube.com/*` with Incognito/Private windows disabled. Regular YouTube videos and other tabs are never touched.
- **Rich Discord status:** Displays album cover art, live progress bar, clickable **Listen on YouTube Music** links, and lets you choose whether Discord shows the **Artist**, **Track Title**, or **NekoBeacon**.
- **Optional Android phone sync (QR code):** Listening on your phone while away from your browser? Scan a QR code once to sync mobile playback to Discord using end-to-end encryption (`AES-256-GCM`). If you only listen on PC, NekoBeacon makes **zero** cloud requests.

---

## Install in 2 Minutes

### Step 1: Install the Windows App
1. Download **`NekoBeacon-Setup-vX.Y.Z.exe`** from the [**Latest Release**](https://github.com/Munshade/NekoBeacon/releases/latest).
2. Run the installer (installs per-user, no administrator prompt needed; **Start with Windows** is enabled by default and optional).
3. NekoBeacon starts in your Windows system tray automatically. Left-click the tray icon anytime to open Settings, or right-click to pause sharing, toggle **Start with Windows**, or switch display modes.

<details>
<summary>Windows SmartScreen warning? How to verify your download</summary>

Because NekoBeacon is a free open-source project without an expensive EV code-signing certificate, Windows SmartScreen may show an *"Unknown publisher"* popup on first run. Before clicking **More info -> Run anyway**, you can verify the installer's SHA-256 checksum against `SHA256SUMS.txt` on the same release page:

```powershell
Get-FileHash .\NekoBeacon-Setup-vX.Y.Z.exe -Algorithm SHA256
```

</details>

### Step 2: Add the Browser Extension
- **Chrome, Brave, Edge** *(Vivaldi & Opera also inherit Chrome's native host on most setups)*: Install **NekoBeacon** from the [**Chrome Web Store**](https://chromewebstore.google.com/detail/aeiicdpkgobmhfknljpcigchjokhefop).
- **Firefox & Zen Browser:** Install **NekoBeacon** from [**Firefox Add-ons (AMO)**](https://addons.mozilla.org/en-US/firefox/addon/nekobeacon/).
- Open [music.youtube.com](https://music.youtube.com) and hit play. Your Discord status updates automatically.

<details>
<summary>Developer / unpacked extension install?</summary>

Download `NekoBeacon-Chromium-vX.Y.Z.zip` from Releases, unzip it, load it via `chrome://extensions` (or `brave://extensions`) with **Developer mode** enabled, copy the 32-character Extension ID, and run once in PowerShell:

```powershell
& "$env:LOCALAPPDATA\Programs\NekoBeacon\nekobeacon-setup.exe" --register-chromium <32-char-extension-id>
```

*(Release builds of Firefox require AMO-signed add-ons; `NekoBeacon-Firefox-vX.Y.Z.zip` is provided for source inspection and Firefox Developer/Nightly testing.)*

</details>

### Step 3 (Optional): Pair Your Android Phone
1. Download and install **`NekoBeacon-vX.Y.Z.apk`** from the [**Latest Release**](https://github.com/Munshade/NekoBeacon/releases/latest) (Android 12+).
2. Open the app and follow its 3-step checklist:
   - **Notification Access** (used strictly to read YouTube Music's media player; personal messages, chats, and alerts are ignored at the OS level).
   - **Battery -> Unrestricted** (keeps playback syncing reliably in the background).
   - **Scan QR Code.**
3. On Windows, click the **NekoBeacon** tray icon -> **Pair Android Phone**, and scan the QR code with your phone.

<details>
<summary>Android 14–16: "Blocked by Play Protect" with no "Install anyway" button?</summary>

Google Play Protect's **Enhanced Fraud Protection** automatically blocks browser/file-manager sideloaded APKs that declare `BIND_NOTIFICATION_LISTENER_SERVICE` — even clean, open-source apps. Android strictly requires that permission to read YouTube Music's active media session (NekoBeacon ignores all actual notifications at the OS level).

Before installing, you can verify the APK's SHA-256 against `SHA256SUMS.txt` on the release page, then install using any of these options:

1. **ADB from your PC (cleanest, also skips Restricted Settings):**
   ```powershell
   adb install NekoBeacon-vX.Y.Z.apk
   ```
2. **Obtainium + Shizuku:** Point [Obtainium](https://github.com/ImranR98/Obtainium) at `https://github.com/Munshade/NekoBeacon` with Shizuku enabled to install and auto-update releases cleanly (also skips Restricted Settings).
3. **Standard browser sideload:** Open **Google Play Store -> profile icon -> Play Protect -> gear icon**, temporarily turn off **Scan apps with Play Protect**, install the APK, and turn Play Protect right back on immediately afterward.

</details>

<details>
<summary>Android 13–16: "Notification Access" toggle grayed out (Restricted Settings)?</summary>

Android hides Notification Access for browser-sideloaded APKs until you explicitly unlock it *(not needed if you installed via ADB or Shizuku)*:
1. Tap **Open Notification Access** and tap the grayed-out **NekoBeacon** entry once (this makes the unlock option appear).
2. Go back to NekoBeacon, expand **Toggle grayed out? (Android 13+ sideload help)**, and tap **Open App Info**.
3. Tap the **3-dot menu** in the top-right corner -> **Allow restricted settings** -> confirm with PIN/fingerprint.
4. Return to Notification Access and switch **NekoBeacon** on.

</details>

---

## Privacy & Security (TL;DR)

- **Zero telemetry, zero accounts, zero tracking.** The browser extension never connects to the internet.
- **Desktop-only = 100% local.** Unless you explicitly pair an Android phone, the Windows app never contacts any cloud server.
- **End-to-end encrypted phone sync:** Android playback updates are encrypted on your phone with `AES-256-GCM` using a key shared directly with your PC via QR code. The relay cannot read your songs and automatically deletes expired ciphertext after at most 15 minutes.
- **Self-hostable:** Want your own private relay on Cloudflare's free tier? Follow [docs/self-hosting.md](docs/self-hosting.md) (takes ~2 minutes).

Read the full [Privacy Policy](PRIVACY.md) and [Security Policy](SECURITY.md).

---

## For Developers & Building From Source

<details>
<summary>Architecture & Build Commands</summary>

- `daemon/`: Zero-CGO Go Windows tray app (`nekobeacon.exe`), Native Messaging shim (`nekobeacon-nm-host.exe`), per-user setup helper (`nekobeacon-setup.exe`), embedded localhost Settings/QR UI, DPAPI storage, and local Discord IPC.
- `extension/`: Manifest V3 extension strictly scoped to `https://music.youtube.com/*`.
- `relay/`: Stateless multi-tenant zero-knowledge Cloudflare Worker + SQLite Durable Object (`PresenceRoom`) with WebSocket Hibernation.
- `android/`: Privacy-hardened Kotlin companion (`minSdk = 31`) with offline CameraX + ZXing QR pairing and Keystore-encrypted DataStore.
- `installer/`: Per-user Inno Setup 6 installer (`installer/setup.iss`).

See [docs/protocol.md](docs/protocol.md), [docs/self-hosting.md](docs/self-hosting.md), and [THIRD_PARTY_NOTICES.txt](THIRD_PARTY_NOTICES.txt).

**Relay:**
```powershell
cd relay
npm install
npm test
```

**Windows Daemon:**
```powershell
cd daemon
go vet ./...
$env:CGO_ENABLED = '0'
go test ./...
go build -ldflags "-H=windowsgui -s -w" -o ..\bin\nekobeacon.exe .\cmd\nekobeacon
go build -ldflags "-s -w" -o ..\bin\nekobeacon-nm-host.exe .\cmd\nekobeacon-nm-host
go build -ldflags "-s -w" -o ..\bin\nekobeacon-setup.exe .\cmd\nekobeacon-setup
```

**Browser Extension Archives:**
```powershell
node scripts/build-extensions.mjs
```

**Android APK** *(requires JDK 17+, Android SDK API 35, and Gradle 8.10.2 on PATH)*:
```powershell
cd android
gradle testDebugUnitTest assembleDebug
```

</details>

---

<sub>MIT Licensed &middot; Unofficial open-source project; not affiliated with, endorsed by, or sponsored by Google, YouTube, or Discord.</sub>
