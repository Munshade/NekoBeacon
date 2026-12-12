# Self-Hosting the NekoBeacon Relay

NekoBeacon's Android sync uses a zero-knowledge Cloudflare Worker + SQLite Durable Object relay. Desktop-only usage never talks to any relay. If you use Android sync, self-hosting your own private relay on the **Cloudflare Workers Free Plan** takes about two minutes and gives you full control over uptime and access.

> **Important Security & Billing Warning:**
> - **Never host an unauthenticated open relay on a Paid Cloudflare Workers plan.** Cloudflare Workers Paid billing is account-wide with no hard spend cap, so an open relay without `RELAY_ACCESS_KEY` carries uncapped denial-of-wallet risk (anyone can locally derive valid v2 room IDs and trigger Durable Object creation/requests).
> - **Never host an unauthenticated open relay on your primary personal Cloudflare account.** An open E2EE relay exposes your account to Free-tier quota exhaustion (100k requests/day shared across workers) and potential abuse/ToS enforcement affecting unrelated domains or services on that account.
> - **Recommended setups:**
>   1. **Personal self-hosting (recommended):** Deploy on your own Cloudflare account **with `RELAY_ACCESS_KEY` enabled** so only your own devices can publish or subscribe.
>   2. **Public / community relay (advanced):** Host only on a **dedicated, isolated Free-tier-only Cloudflare account** (no payment method attached, no personal domains), behind a custom domain with `workers_dev = false` in `relay/wrangler.toml` and Cloudflare Zone WAF Rate Limiting Rules applied at the edge before requests reach your Worker or Durable Objects.

---

## 1. Deploy to Cloudflare

Prerequisites: Node.js 20+ and a Cloudflare account.

```powershell
cd relay
npm install
npx wrangler login
npx wrangler deploy
```

Note your deployed Worker URL (for example, `https://nekobeacon-relay.<your-subdomain>.workers.dev`, or your custom domain if configured).

## 2. Lock Your Relay with `RELAY_ACCESS_KEY` (Strongly Recommended)

By default, the v2 relay is stateless and multi-tenant (each room is isolated by cryptographic hashes of `pubToken` and `subToken`). For personal self-hosting, always set `RELAY_ACCESS_KEY` so unauthenticated callers are rejected before touching any Durable Object:

```powershell
npx wrangler secret put RELAY_ACCESS_KEY
```

- Generate a random 32+ character key using **header-safe printable ASCII characters with no spaces or newlines** (for example, `[A-Za-z0-9._~-]`, printable ASCII `0x21..0x7E`).
- Avoid leading/trailing whitespace when pasting the secret.

## 3. Hardening a Custom-Domain / Community Relay (Optional)

If you operate a shared or community relay without `RELAY_ACCESS_KEY`:

1. Use a **dedicated, isolated Free-only Cloudflare account** with no billing method on file and no personal domains.
2. Attach a custom domain route in `relay/wrangler.toml` and set `workers_dev = false` so callers cannot bypass your zone's edge protections via `*.workers.dev`.
3. Configure **Cloudflare WAF Rate Limiting Rules** on `/v2/rooms/*` (for example, bounding per-IP publish and WebSocket upgrade rates at the edge before Worker execution).

## 4. Configure NekoBeacon Desktop

1. Right-click the **NekoBeacon** tray icon and click **Settings & Pair Phone...**.
2. Expand **Advanced / Self-Hosting**.
3. Enter your deployed Worker URL in **Custom Relay URL** (and your `RELAY_ACCESS_KEY` if set) and click **Save Advanced Settings**.
4. Click **Pair Android Phone** (or **Unpair / Rotate Keys** then pair again) to generate a new QR code pointing your Android app at your self-hosted relay.

## 5. Custom Discord Application (Optional)

If you prefer to use your own Discord Application ID in **Settings -> Advanced / Self-Hosting**:

1. Create an application in the [Discord Developer Portal](https://discord.com/developers/applications) with an original name (do not impersonate "YouTube Music" or official Google/Discord brands).
2. Under **Rich Presence -> Art Assets**, upload an original fallback icon image named **`nekobeacon_default`**. NekoBeacon uses `nekobeacon_default` as the fallback `large_image` key whenever YouTube Music does not provide a usable album cover URL and external cover art lookup is disabled.
3. Paste your numeric Application ID into **Custom Discord App ID** in **Settings -> Advanced / Self-Hosting** and save.
