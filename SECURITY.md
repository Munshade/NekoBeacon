# Security Policy

## Architecture & Threat Model

NekoBeacon is built around strict least-privilege boundaries:

1. **Zero-Knowledge Mobile Relay (Protocol v2):**
   - Desktop generates three independent 256-bit random secrets: `pubToken` (`P`), `subToken` (`S`), and `e2eeKey` (`K`).
   - `pubHash = Base64URL(SHA-256("pub:" || P))`, `subHash = Base64URL(SHA-256("sub:" || S))`, and `roomId = Base64URL(SHA-256("room:v2:" || pubHash || ":" || subHash))`.
   - Android holds only `P`, `subHash`, and `K` (cannot subscribe to desktop). Desktop stores `S`, `pubHash`, and `K` (discards `P` after QR pairing completes).
   - Payloads are encrypted with AES-256-GCM using a 12-byte random nonce per message and AAD `"nekobeacon:v2:" + roomId`.
   - Desktop enforces strict monotonic sequence numbers per `bootId` and timestamp skew bounds (`[-150s, +30s]`) to prevent replay attacks.
   - **Unauthenticated `ClearMessage` Trade-off:** Relay expiry broadcasts (`{"v":1,"clear":true}`) are emitted directly by the Durable Object alarm (which does not possess `e2eeKey`) and are therefore unauthenticated plaintext control frames. A compromised or malicious relay can at most trigger a denial-of-service clear of the active mobile Rich Presence; it cannot forge, modify, or decrypt track metadata.

2. **Local IPC Hardening (Windows):**
   - Browser-to-daemon Named Pipe (`\\.\pipe\nekobeacon-<UserSID>`) is protected with an explicit per-user SDDL (`D:P(A;;GA;;;<UserSID>)`) and rejects remote network clients.
   - Localhost Settings/QR UI binds exclusively to `127.0.0.1:0` (ephemeral port), validates `Host`, `Origin`, and `Sec-Fetch-Site` headers against DNS rebinding and CSRF, serves all assets offline via `go:embed` with a strict CSP and `Referrer-Policy: no-referrer`, and exchanges a **single-use 60-second bootstrap nonce** (`/auth?t=<nonce>`) for an independent random `nb_session` cookie (`HttpOnly; SameSite=Strict`) so the launch URL cannot be replayed from browser history or process listings.
   - The Settings server shuts down automatically after **15 minutes of inactivity** (passive background status polls such as `GET /api/status` do not reset the idle timer).

3. **Content & Metadata Sanitization:**
   - All strings entering Discord IPC are stripped of control characters and clamped to 128 runes.
   - Artwork URLs are restricted strictly to HTTPS URLs on an explicit allowlist of trusted image CDNs.
   - Video IDs are validated against `^[A-Za-z0-9_-]{11}$`.
   - Outbound HTTP/WebSocket clients disable automatic redirect following to prevent TLS downgrade or credential leakage.

## Reporting a Vulnerability

If you discover a security vulnerability in NekoBeacon, please **do not** open a public issue. Use GitHub's private Security Advisory feature ("Report a vulnerability" under the Security tab) with steps to reproduce and impact details.
