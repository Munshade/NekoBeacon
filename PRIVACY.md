# Privacy Policy

**Last Updated:** 2026-12-12

> **Disclaimer:** NekoBeacon is an unofficial open-source project; it is not affiliated with, endorsed by, or sponsored by Google, YouTube, or Discord.

NekoBeacon is designed from the ground up for minimal data exposure and zero telemetry.

## 1. Browser Extension (Chrome, Brave, Edge, Firefox, Zen Browser)
- **Strict Scope:** The extension runs **only** on `https://music.youtube.com/*`. It does not read, access, or inject scripts into regular `youtube.com` videos or any other website.
- **Incognito / Private Windows Disabled:** `"incognito": "not_allowed"` is enforced at the manifest level.
- **Local-Only Transmission:** Track metadata (title, artist, album, duration, playback position, video ID, and artwork URL) is sent strictly to the local NekoBeacon desktop process via Browser Native Messaging. The extension makes **zero** external network requests.
- **No Analytics or Tracking:** The extension collects no personal information, browsing history, cookies, account credentials, or analytics.

## 2. Windows Desktop Application
- **Local Discord IPC & Discord Servers:** The daemon sends your active track status directly to your local Discord desktop client (`\\.\pipe\discord-ipc-*`). Your local Discord desktop client then transmits your Rich Presence activity to Discord's servers and displays it according to your Discord Activity Privacy settings and [Discord's Privacy Policy](https://discord.com/privacy).
- **Desktop-Only Mode = Zero Cloud Traffic:** Unless you explicitly complete pairing with an Android phone, the desktop app opens zero connections to the relay server.
- **Optional External Cover Art (Disabled by Default):** If you explicitly enable *External Cover Art (Apple iTunes)* in Settings, the daemon queries Apple's public iTunes Search API with the artist and track title only when YouTube Music does not provide a usable artwork URL, caching the returned artwork URL locally keyed by SHA-256 hash.
- **Local Storage & Data Deletion (`%LOCALAPPDATA%\NekoBeacon\`):**
  - `config.dat`: Stores app preferences and (when paired) relay and encryption secrets, encrypted at rest using Windows DPAPI (`CryptProtectData`) bound to your local Windows user account.
  - `art-cache.json`: Stores locally cached Apple CDN cover art URLs and expiration timestamps (up to 30 days) only if *External Cover Art* has been enabled.
  - **How to delete:** Uninstalling NekoBeacon removes the program binaries; to permanently delete all local configuration, pairing secrets, and artwork cache, remove the `%LOCALAPPDATA%\NekoBeacon\` folder (via File Explorer or PowerShell: `Remove-Item -Recurse -Force "$env:LOCALAPPDATA\NekoBeacon"`).

## 3. Android Companion Application
- **Media Session Only:** Android requires Notification Access to inspect active media sessions. NekoBeacon declares `<meta-data android:name="android.service.notification.disabled_filter_types" android:value="conversations|alerting|silent" />` (and `<meta-data android:name="android.service.notification.default_filter_types" android:value="ongoing" />`) on its hollow `NotificationListenerService` so personal notifications, messages, and alerts are filtered out by the Android OS and never read, stored, or transmitted.
- **Exact Package Filter:** Only media sessions belonging strictly to `com.google.android.apps.youtube.music` are read.
- **Camera Permission (Optional):** Requested only if you tap **Scan QR Code** to pair with your PC. QR decoding runs 100% offline on-device using ZXing.
- **Local Security:** Pairing secrets are stored in Android Keystore AES-256-GCM encrypted DataStore, excluded from cloud and device-to-device backups (`allowBackup="false"` and `data_extraction_rules.xml`), and protected by `FLAG_SECURE`. Uninstalling the app or clearing app storage deletes all local secrets.

## 4. Zero-Knowledge Cloud Relay (Android Sync Only)
- **End-to-End Encryption:** Every playback update sent from Android to your Windows PC is encrypted on your phone with **AES-256-GCM** using a 256-bit key exchanged directly between your PC and phone via QR code. The relay server never receives your encryption key and cannot decrypt track titles, artists, albums, or video IDs.
- **TTL-Expiring SQLite Storage (No User Accounts or Persistent History):** Rooms are authenticated statelessly via cryptographic hashes. The relay retains at most the single latest encrypted ciphertext per room in Cloudflare Durable Object SQLite storage with an automatic TTL alarm: up to **15 minutes** while a desktop subscriber is connected, or clamped to **5 minutes** when no subscriber is attached. When the alarm fires with no active subscribers, the Durable Object reclaims its SQLite storage via `deleteAll()`.
- **Cloudflare Edge & Rate-Limit Metadata:** Because the relay runs on Cloudflare Workers, Cloudflare's edge network processes standard transport metadata (such as client IP address and TLS connection details) to route and protect traffic under Cloudflare's Privacy Policy. The relay Worker also maintains short-lived, in-memory IP rate-limit counters (retained for up to **10 minutes** per Worker isolate) to prevent abuse. NekoBeacon disables Workers observability logging (`observability.enabled = false`) and stores no persistent IP logs or user profiles.
- **Self-Hosting:** You may point NekoBeacon to your own self-hosted Cloudflare Worker relay (with an optional private `RELAY_ACCESS_KEY`) at any time in **Settings -> Advanced**.

## 5. Contact
For privacy inquiries or data questions, please open an issue on the NekoBeacon GitHub repository.
