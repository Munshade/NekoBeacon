<img src="assets/nekobeacon-icon-512.png" width="96" align="right" alt="NekoBeacon icon" />

# NekoBeacon

Private, zero-bloat Discord Rich Presence (`Listening to ...`) for **YouTube Music** across **Windows** (Chrome, Brave, Edge, Vivaldi, Opera, Firefox, Zen Browser) and **Android**.

> **Disclaimer:** NekoBeacon is an unofficial open-source project and is not affiliated with, endorsed by, or sponsored by Google, YouTube, or Discord.

- **Zero Electron bloat:** Native zero-CGO Go Windows tray app (`< 10 MB`).
- **Strict privacy scope:** Browser extension runs **only** on `https://music.youtube.com/*` (`"incognito": "not_allowed"`). Regular YouTube videos and private tabs are never touched.
- **Zero-knowledge Android sync:** End-to-end encrypted (`AES-256-GCM`) via a stateless Cloudflare relay—use the best-effort isolated Free-tier community relay or self-host your own private relay with `RELAY_ACCESS_KEY` in two minutes. Desktop-only usage makes zero cloud requests.
- **Hollow Android listener:** Reads only `com.google.android.apps.youtube.music` media sessions; personal notifications, messages, and alerts are filtered out at the Android manifest level.
- **Clickable track links & live progress:** Shows album artwork, accurate timestamps, and clickable **Listen on YouTube Music** buttons on Discord.

---

## Quick Start (End Users)

### 1. Install NekoBeacon on Windows
1. Download `NekoBeacon-Setup-vX.Y.Z.exe` (and optionally `SHA256SUMS.txt`) from [GitHub Releases](https://github.com/Munshade/NekoBeacon/releases).
   - **Windows SmartScreen & Checksum Verification:** Because NekoBeacon is a free open-source project without an EV code-signing certificate, Windows SmartScreen may display an *"Unknown publisher"* warning. Before clicking **More info -> Run anyway**, you can verify the installer's SHA-256 hash against `SHA256SUMS.txt` from the same release:
     ```powershell
     Get-FileHash .\NekoBeacon-Setup-vX.Y.Z.exe -Algorithm SHA256
     ```
   - Per-user install (no administrator prompt required).
   - Automatically registers Native Messaging for Chrome, Brave, Edge, Chromium, Firefox, and Zen Browser. Vivaldi and Opera rely on Chrome's per-user Native Messaging host registry key (support may vary by browser/profile).
2. NekoBeacon starts in your Windows system tray automatically with zero CLI configuration.

### 2. Install the Browser Extension
- **Chrome / Brave / Edge / Vivaldi / Opera:** Install NekoBeacon from the Chrome Web Store, or load `NekoBeacon-Chromium-vX.Y.Z.zip` from GitHub Releases unpacked in Developer Mode (then register the unpacked extension ID with `"$env:LOCALAPPDATA\Programs\NekoBeacon\nekobeacon-setup.exe" --register-chromium <extension-id>`).
- **Firefox / Zen Browser:** Install NekoBeacon from Mozilla Add-ons (AMO). *(Release builds of Firefox require AMO-signed add-ons; `NekoBeacon-Firefox-vX.Y.Z.zip` is provided for source inspection or Developer/Nightly testing.)*
- Open `https://music.youtube.com` and play a song—Discord updates automatically.

### 3. Optional: Pair Android Phone (QR Code)
1. Download and install the signed `NekoBeacon-vX.Y.Z.apk` from GitHub Releases on your Android 12+ phone.
2. Follow the in-app 3-step setup checklist (Notification Access, Unrestricted Battery, Scan QR Code).
   - On Android 14–16 sideloads, tap **Open App Info** inside the app -> 3-dot menu -> **Allow restricted settings** before enabling Notification Access.
3. On Windows, right-click the NekoBeacon tray icon -> **Settings & Pair Phone...** -> **Pair Android Phone** and scan the QR code with your phone.
   - Want a private relay? See [docs/self-hosting.md](docs/self-hosting.md) to deploy your own Cloudflare Worker relay with `RELAY_ACCESS_KEY` on the Free plan.

---

## Architecture

- `daemon/`: Zero-CGO Go Windows tray application (`nekobeacon.exe`), Native Messaging shim (`nekobeacon-nm-host.exe`), embedded localhost Settings & QR pairing web UI, user-SID ACL Named Pipe server, DPAPI config encryption, and local Discord IPC.
- `extension/`: Cross-browser Manifest V3 extension scoped strictly to `https://music.youtube.com/*`.
- `relay/`: Stateless multi-tenant zero-knowledge Cloudflare Worker + SQLite Durable Object (`PresenceRoom`) with WebSocket Hibernation (self-hostable with optional `RELAY_ACCESS_KEY`, or deployed as an isolated Free-only community relay).
- `android/`: Privacy-hardened Kotlin companion app (`minSdk = 31`) with offline CameraX + ZXing QR pairing, Keystore-encrypted DataStore, and AES-256-GCM encryption.
- `installer/`: Per-user Inno Setup 6 installer script (`installer/setup.iss`).

See [docs/protocol.md](docs/protocol.md) for the full cryptographic and IPC specification, [docs/self-hosting.md](docs/self-hosting.md) to deploy your own Cloudflare relay, [PRIVACY.md](PRIVACY.md), [SECURITY.md](SECURITY.md), and [THIRD_PARTY_NOTICES.txt](THIRD_PARTY_NOTICES.txt).

---

## Building From Source

### Relay
```powershell
cd relay
npm install
npm test
```

### Windows Daemon
```powershell
cd daemon
go vet ./...
$env:CGO_ENABLED = '0'
go test ./...
go build -ldflags "-H=windowsgui -s -w" -o ..\bin\nekobeacon.exe .\cmd\nekobeacon
go build -ldflags "-s -w" -o ..\bin\nekobeacon-nm-host.exe .\cmd\nekobeacon-nm-host
go build -ldflags "-s -w" -o ..\bin\nekobeacon-setup.exe .\cmd\nekobeacon-setup
```

### Browser Extension Archives
```powershell
node scripts/build-extensions.mjs
```

### Android APK
Requires JDK 17, Android SDK (API 35), and **Gradle 8.10.2** installed on `PATH` (no Gradle wrapper binary is committed in this repository):
```powershell
cd android
gradle testDebugUnitTest assembleDebug
```
