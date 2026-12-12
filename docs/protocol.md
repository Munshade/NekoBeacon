# NekoBeacon Protocol Specification (v2)

## 1. Canonical Track State (`TrackState`)

Used between the browser extension and Windows daemon (Native Messaging -> Windows Named Pipe) and encrypted inside the Android-to-PC cloud relay envelope.

```json
{
  "v": 1,
  "source": "desktop",
  "bootId": "11111111-2222-4333-8444-555555555555",
  "seq": 42,
  "sentAtMs": 1795700000000,
  "status": "playing",
  "title": "Track Title",
  "artist": "Artist Name",
  "album": "Album Name",
  "durationMs": 214000,
  "positionMs": 38500,
  "videoId": "dQw4w9WgXcQ",
  "artworkUrl": "https://lh3.googleusercontent.com/..."
}
```

### Field Constraints

- `v`: integer, must be `1`.
- `source`: `"desktop"` or `"android"` (overwritten by the receiving daemon boundary based on ingress channel).
- `bootId`: session UUID generated on client startup; combined with monotonic `seq` for replay defense.
- `seq`: monotonically increasing unsigned 64-bit integer per `bootId`.
- `sentAtMs`: client wall-clock timestamp in Unix milliseconds. Relay packets outside `[-150s, +30s]` relative to daemon wall clock are rejected.
- `status`: `"playing"`, `"paused"`, or `"stopped"`.
- `title`, `artist`, `album`: UTF-8 strings; control characters stripped and clamped to at most 128 runes on daemon ingress.
- `durationMs`, `positionMs`: non-negative integer milliseconds.
- `videoId`: optional 11-character YouTube Music video ID matching `^[A-Za-z0-9_-]{11}$`.
- `artworkUrl`: optional HTTPS URL matching an allowlisted image CDN host (`lh3.googleusercontent.com`, `i.ytimg.com`, `is1-ssl.mzstatic.com` through `is5-ssl.mzstatic.com`).

---

## 2. Stateless Multi-Tenant Room Derivation & Auth (v2)

Desktop generates three independent 32-byte cryptographically random secrets encoded as unpadded Base64URL (`43` characters each):

- `pubToken` (`P`)
- `subToken` (`S`)
- `e2eeKey` (`K`)

Derived public identifiers (all unpadded Base64URL SHA-256 digests, `43` characters each):

- `pubHash = Base64URL(SHA-256("pub:" || P))`
- `subHash = Base64URL(SHA-256("sub:" || S))`
- `roomId  = Base64URL(SHA-256("room:v2:" || pubHash || ":" || subHash))`

### Relay Endpoints

- **Publish (Android):** `POST /v2/rooms/:roomId/publish`
  - `Authorization: Bearer <pubToken>`
  - `X-Room-Peer: <subHash>`
  - Optional (private self-host only): `X-Relay-Key: <relayAccessKey>`
  - Maximum request body size: `MAX_BODY_BYTES = 4096` bytes (`413 Payload Too Large` if exceeded).
- **Subscribe (Desktop):** `GET /v2/rooms/:roomId/subscribe` (`Upgrade: websocket`)
  - `Authorization: Bearer <subToken>`
  - `X-Room-Peer: <pubHash>`
  - Optional (private self-host only): `X-Relay-Key: <relayAccessKey>`
  - Maximum concurrent subscribers per room: `MAX_SUBSCRIBERS = 3`. When a fourth subscriber connects, the oldest existing subscriber is evicted with WebSocket close code `1008`.
- **Health:** `GET /health` -> `200 {"ok":true,"protocol":2}`

The Worker verifies room membership statelessly by hashing the presented bearer token with its role prefix (`"pub:"` or `"sub:"`), combining it with `X-Room-Peer` in canonical order, and comparing the resulting SHA-256 digest in constant time against `:roomId`. Per-isolate IP rate limits are enforced in memory (up to a 10-minute rolling window) in addition to any edge Cloudflare WAF rules configured by the operator.

---

## 3. Cloud Relay Wire Envelope (`WireEnvelope`)

```json
{
  "v": 1,
  "nonce": "<12-byte unpadded base64url (16 chars)>",
  "ciphertext": "<AES-256-GCM ciphertext + 16-byte auth tag, unpadded base64url>",
  "ttlSec": 300
}
```

- **Body Size Limit:** `MAX_BODY_BYTES = 4096` bytes (strict UTF-8 JSON containing exactly `v`, `nonce`, `ciphertext`, and `ttlSec`).
- **`nonce`:** 12-byte unpadded Base64URL string matching `^[A-Za-z0-9_-]{16}$`.
- **`ciphertext`:** Unpadded Base64URL string (`^[A-Za-z0-9_-]{22,3072}$`, `22..3072` characters, with `length % 4 != 1`).
- **`ttlSec`:** integer in `[15, 900]`. Sets the Durable Object alarm expiry (clamped to `<= 300` when no subscriber WebSocket is attached). When the alarm fires with no active subscribers, the Durable Object reclaims its SQLite storage via `deleteAll()`.
- **Clear Broadcast:** Emitted by the Durable Object alarm on expiry: `{"v":1,"clear":true}`. This control frame is unauthenticated (the relay does not hold `e2eeKey`); see [SECURITY.md](../SECURITY.md).
- **WebSocket Keepalive & Read-Only Enforcement:** Subscribers are strictly read-only after upgrade. The daemon sends exact text frame `"ping"`, and Cloudflare's WebSocket Hibernation edge auto-response replies `"pong"` without waking the Durable Object. Any client frame other than exact text `"ping"` (including binary frames or unexpected text) causes the Durable Object to close the socket immediately with `close(1008)`.

---

## 4. End-to-End Encryption (E2EE v2) Specification

- **Cipher:** `AES-256-GCM` with 128-bit (16-byte) authentication tag.
- **Key:** 32 random bytes encoded as unpadded Base64URL (`43` characters).
- **Nonce:** 12 cryptographically random bytes per published message, encoded as unpadded Base64URL (`16` characters).
- **AAD (Additional Authenticated Data):** UTF-8 bytes of `"nekobeacon:v2:" + roomId`.
- **Ciphertext Encoding:** `ciphertext || tag` concatenated, encoded as unpadded Base64URL (`22..3072` characters).

---

## 5. QR Pairing URI Format

```text
nekobeacon://pair?v=2&r=<urlEncodedRelayUrl>&id=<roomId>&p=<pubToken>&sh=<subHash>&k=<e2eeKey>[&ak=<urlEncodedRelayAccessKey>]
```

- `r` must be an `https://` origin URL (no userinfo, query, or fragment).
- `id`, `p`, `sh`, `k` must each be 43-character unpadded Base64URL strings, and `id` must match the v2 room derivation from `p` and `sh`.
- `ak` (optional `relayAccessKey`) must consist strictly of printable header-safe ASCII characters (`0x21..0x7E`, no spaces, newlines, or control characters).
- On Android pairing completion, Android sends a single encrypted heartbeat (`status: "stopped"` or active track) so Desktop detects successful pairing, commits the paired state, and clears the ephemeral `pubToken` from memory.

---

## 6. Local Desktop Bridge & Discord IPC

- **Native Messaging Host Name:** `com.nekobeacon.host`
- **Chromium Registry Keys (Per-User):** Chrome, Brave, Edge, and Chromium (`HKCU\Software\...\NativeMessagingHosts\com.nekobeacon.host` -> `com.nekobeacon.host.json`). Vivaldi and Opera rely on Chrome's native messaging host key.
- **Firefox / Zen Registry Key (Per-User):** `HKCU\Software\Mozilla\NativeMessagingHosts\com.nekobeacon.host` (`com.nekobeacon.host.firefox.json`, `allowed_extensions`)
- **Local Daemon Pipe:** `\\.\pipe\nekobeacon-<UserSID>` with SDDL `D:P(A;;GA;;;<UserSID>)` (up to 8 concurrent browser pipe clients, arbitrated independently per session)
- **Pipe Framing:** 4-byte little-endian `uint32` length (`1..16384`) followed by UTF-8 `TrackState` JSON.
- **Discord IPC:** Connects to `\\.\pipe\discord-ipc-0`..`9`, sets `activity.type = 2` (`Listening`) and configurable `status_display_type` (`0`, `1`, or `2`).
