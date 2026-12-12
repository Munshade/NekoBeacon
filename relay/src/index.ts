import {
  BASE64URL_43_REGEX,
  extractBearerToken,
  timingSafeEqualString,
  verifyRoomAccess,
} from "./auth";
import type { Env } from "./types";
import { MAX_BODY_BYTES, parseAndValidateEnvelope } from "./validation";

export { PresenceRoom } from "./presenceRoom";
export type { Env } from "./types";

const RATE_WINDOW_MS = 10_000;
const RATE_MAX_TRACKED_KEYS = 2048;

const ROOM_SPAM_WINDOW_MS = 10 * 60 * 1000;
const MAX_DISTINCT_ROOMS_PER_IP = 32;
const MAX_TRACKED_ROOM_IPS = 1024;

const ROUTE_LIMITS: Record<string, number> = {
  publish: 30,
  subscribe: 20,
  health: 30,
  status: 30,
};

const WS_FORWARD_HEADERS = [
  "Upgrade",
  "Connection",
  "Sec-WebSocket-Key",
  "Sec-WebSocket-Version",
  "Sec-WebSocket-Protocol",
  "Sec-WebSocket-Extensions",
] as const;

function hasUpgradeConnectionToken(connectionHeader: string | null): boolean {
  if (!connectionHeader) {
    return false;
  }
  return connectionHeader
    .split(",")
    .some((token) => token.trim().toLowerCase() === "upgrade");
}

const ipHits = new Map<string, number[]>();
const ipRooms = new Map<string, Map<string, number>>();

const V2_ROOM_ROUTE_REGEX = /^\/v2\/rooms\/([A-Za-z0-9_-]{43})\/(publish|subscribe)$/;

function isRateLimited(route: string, ip: string, now: number): boolean {
  const maxRequests = ROUTE_LIMITS[route] ?? 20;
  const key = `${route}:${ip}`;
  const cutoff = now - RATE_WINDOW_MS;
  const recent = (ipHits.get(key) ?? []).filter((ts) => ts > cutoff);
  if (recent.length >= maxRequests) {
    ipHits.set(key, recent);
    return true;
  }
  recent.push(now);
  if (!ipHits.has(key) && ipHits.size >= RATE_MAX_TRACKED_KEYS) {
    const oldestKey = ipHits.keys().next().value;
    if (oldestKey !== undefined) {
      ipHits.delete(oldestKey);
    }
  }
  ipHits.set(key, recent);
  return false;
}

function isRoomSpamLimited(ip: string, roomId: string, now: number): boolean {
  const cutoff = now - ROOM_SPAM_WINDOW_MS;
  let seen = ipRooms.get(ip);
  if (!seen) {
    if (ipRooms.size >= MAX_TRACKED_ROOM_IPS) {
      const oldestIp = ipRooms.keys().next().value;
      if (oldestIp !== undefined) {
        ipRooms.delete(oldestIp);
      }
    }
    seen = new Map<string, number>();
    ipRooms.set(ip, seen);
  } else {
    for (const [id, ts] of seen.entries()) {
      if (ts <= cutoff) {
        seen.delete(id);
      }
    }
  }

  if (seen.has(roomId)) {
    seen.set(roomId, now);
    return false;
  }
  if (seen.size >= MAX_DISTINCT_ROOMS_PER_IP) {
    return true;
  }
  seen.set(roomId, now);
  return false;
}

export function resetRateLimiterForTests(): void {
  ipHits.clear();
  ipRooms.clear();
}

async function readBodyCapped(request: Request, maxBytes: number): Promise<Uint8Array | null> {
  const declaredLen = request.headers.get("Content-Length");
  if (declaredLen !== null) {
    const parsedLen = Number(declaredLen);
    if (Number.isFinite(parsedLen) && parsedLen > maxBytes) {
      return null;
    }
  }

  if (!request.body) {
    return new Uint8Array(0);
  }

  const reader = request.body.getReader();
  const chunks: Uint8Array[] = [];
  let total = 0;

  try {
    while (true) {
      const { done, value } = await reader.read();
      if (done) {
        break;
      }
      if (!value) {
        continue;
      }
      total += value.byteLength;
      if (total > maxBytes) {
        await reader.cancel();
        return null;
      }
      chunks.push(value);
    }
  } finally {
    reader.releaseLock();
  }

  const out = new Uint8Array(total);
  let offset = 0;
  for (const chunk of chunks) {
    out.set(chunk, offset);
    offset += chunk.byteLength;
  }
  return out;
}

function renderStatusPage(origin: string): Response {
  const html = `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1" />
  <title>NekoBeacon Relay</title>
  <style>
    :root { color-scheme: dark; }
    body {
      margin: 0; min-height: 100vh; display: grid; place-items: center;
      background: #0b0d12; color: #f3f4f6;
      font-family: system-ui, -apple-system, Segoe UI, Roboto, sans-serif;
    }
    .card {
      width: min(500px, calc(100vw - 32px));
      background: #131722; border: 1px solid #252b3b; border-radius: 16px;
      padding: 28px;
    }
    h1 { margin: 0 0 10px; font-size: 22px; display: flex; align-items: center; gap: 10px; }
    .dot { width: 10px; height: 10px; border-radius: 999px; background: #34d399; display: inline-block; }
    p { margin: 0 0 14px; color: #9ca3af; font-size: 14px; line-height: 1.55; }
    code {
      display: block; background: #0b0d12; border: 1px solid #252b3b;
      padding: 10px 12px; border-radius: 10px; color: #93c5fd;
      font-family: ui-monospace, SFMono-Regular, Consolas, monospace;
      font-size: 13px; word-break: break-all;
    }
  </style>
</head>
<body>
  <div class="card">
    <h1><span class="dot"></span>NekoBeacon Zero-Knowledge Relay</h1>
    <p>Stateless, end-to-end encrypted presence relay for NekoBeacon Android-to-PC sync. This server holds no user accounts or persistent playback database, and cannot decrypt playback metadata.</p>
    <code>${origin}/health</code>
  </div>
</body>
</html>`;
  return new Response(html, {
    status: 200,
    headers: {
      "Content-Type": "text/html; charset=utf-8",
      "Cache-Control": "public, max-age=300",
      "Content-Security-Policy": "default-src 'none'; style-src 'unsafe-inline'",
      "X-Content-Type-Options": "nosniff",
    },
  });
}

async function checkOptionalAccessKey(request: Request, env: Env): Promise<boolean> {
  const expected = env.RELAY_ACCESS_KEY?.trim();
  if (!expected) {
    return true;
  }
  const provided = request.headers.get("X-Relay-Key")?.trim() ?? "";
  if (!provided) {
    return false;
  }
  return timingSafeEqualString(provided, expected);
}

export default {
  async fetch(request: Request, env: Env): Promise<Response> {
    const url = new URL(request.url);
    const path = url.pathname;
    const clientIP = request.headers.get("CF-Connecting-IP") ?? "unknown";
    const now = Date.now();

    if (request.method === "GET" && (path === "/" || path === "")) {
      if (isRateLimited("status", clientIP, now)) {
        return Response.json({ error: "Too Many Requests" }, { status: 429 });
      }
      return renderStatusPage(url.origin);
    }

    if (request.method === "GET" && path === "/health") {
      if (isRateLimited("health", clientIP, now)) {
        return Response.json({ error: "Too Many Requests" }, { status: 429 });
      }
      return Response.json(
        { ok: true, protocol: 2 },
        { status: 200, headers: { "Cache-Control": "no-store" } },
      );
    }

    const match = V2_ROOM_ROUTE_REGEX.exec(path);
    if (!match) {
      return new Response("Not Found", { status: 404 });
    }

    const roomId = match[1]!;
    const action = match[2] as "publish" | "subscribe";

    if (action === "publish" && request.method !== "POST") {
      return new Response("Method Not Allowed", { status: 405 });
    }
    if (action === "subscribe" && request.method !== "GET") {
      return new Response("Method Not Allowed", { status: 405 });
    }

    if (isRateLimited(action, clientIP, now)) {
      return Response.json({ error: "Too Many Requests" }, { status: 429 });
    }

    if (!(await checkOptionalAccessKey(request, env))) {
      return Response.json({ error: "Unauthorized" }, { status: 401 });
    }

    const token = extractBearerToken(request);
    const peerHash = request.headers.get("X-Room-Peer")?.trim() ?? "";
    if (
      !token ||
      !BASE64URL_43_REGEX.test(token) ||
      !BASE64URL_43_REGEX.test(peerHash) ||
      !(await verifyRoomAccess(action, roomId, token, peerHash))
    ) {
      return Response.json({ error: "Unauthorized" }, { status: 401 });
    }

    if (isRoomSpamLimited(clientIP, roomId, now)) {
      return Response.json({ error: "Too Many Rooms" }, { status: 429 });
    }

    if (action === "publish") {
      const rawBytes = await readBodyCapped(request, MAX_BODY_BYTES);
      if (rawBytes === null) {
        return Response.json({ error: "Payload Too Large" }, { status: 413 });
      }

      const validation = parseAndValidateEnvelope(rawBytes);
      if (!validation.ok) {
        return Response.json({ error: validation.error }, { status: validation.status });
      }

      const stub = env.PRESENCE_ROOM.get(env.PRESENCE_ROOM.idFromName(roomId));
      return stub.fetch(
        new Request("https://relay.internal/publish", {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: validation.json,
        }),
      );
    }

    const upgrade = request.headers.get("Upgrade");
    const connection = request.headers.get("Connection");
    const wsKey = request.headers.get("Sec-WebSocket-Key")?.trim() ?? "";
    if (
      !upgrade ||
      upgrade.trim().toLowerCase() !== "websocket" ||
      !hasUpgradeConnectionToken(connection) ||
      !wsKey
    ) {
      return new Response("Expected valid WebSocket upgrade headers", { status: 426 });
    }

    const forwardHeaders = new Headers();
    for (const name of WS_FORWARD_HEADERS) {
      const value = request.headers.get(name);
      if (value !== null) {
        forwardHeaders.set(name, value);
      }
    }

    const stub = env.PRESENCE_ROOM.get(env.PRESENCE_ROOM.idFromName(roomId));
    return stub.fetch(
      new Request("https://relay.internal/subscribe", {
        method: "GET",
        headers: forwardHeaders,
      }),
    );
  },
};
