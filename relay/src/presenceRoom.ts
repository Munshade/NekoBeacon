import { DurableObject } from "cloudflare:workers";
import type { Env } from "./types";
import { parseAndValidateEnvelope } from "./validation";

interface StoredState {
  envelope: string;
  expiresAt: number;
}

interface SubscriberAttachment {
  connectedAt: number;
}

const LATEST_KEY = "latest";
const SUBSCRIBER_TAG = "subscribers";
export const MAX_SUBSCRIBERS = 3;
const IDLE_ROOM_MAX_TTL_SEC = 300;

function getConnectedAt(ws: WebSocket): number {
  if (typeof ws.deserializeAttachment !== "function") {
    return 0;
  }
  try {
    const attachment = ws.deserializeAttachment() as Partial<SubscriberAttachment> | null | undefined;
    if (
      attachment &&
      typeof attachment.connectedAt === "number" &&
      Number.isFinite(attachment.connectedAt)
    ) {
      return attachment.connectedAt;
    }
  } catch {
    // Ignore unreadable attachments.
  }
  return 0;
}

export class PresenceRoom extends DurableObject<Env> {
  constructor(ctx: DurableObjectState, env: Env) {
    super(ctx, env);
    if (
      typeof WebSocketRequestResponsePair !== "undefined" &&
      typeof this.ctx.setWebSocketAutoResponse === "function"
    ) {
      this.ctx.setWebSocketAutoResponse(new WebSocketRequestResponsePair("ping", "pong"));
    }
  }

  async fetch(request: Request): Promise<Response> {
    const url = new URL(request.url);

    if (request.method === "GET" && url.pathname === "/subscribe") {
      const upgrade = request.headers.get("Upgrade");
      if (!upgrade || upgrade.toLowerCase() !== "websocket") {
        return new Response("Expected WebSocket upgrade", { status: 426 });
      }

      const existing = this.ctx.getWebSockets(SUBSCRIBER_TAG);
      if (existing.length >= MAX_SUBSCRIBERS) {
        const sorted = [...existing].sort((a, b) => getConnectedAt(a) - getConnectedAt(b));
        const overflow = sorted.length - MAX_SUBSCRIBERS + 1;
        for (let i = 0; i < overflow; i++) {
          try {
            sorted[i]?.close(1008, "max subscribers exceeded");
          } catch {
            // Ignore already-closed sockets.
          }
        }
      }

      const pair = new WebSocketPair();
      const client = pair[0];
      const server = pair[1];
      this.ctx.acceptWebSocket(server, [SUBSCRIBER_TAG]);
      if (typeof server.serializeAttachment === "function") {
        server.serializeAttachment({ connectedAt: Date.now() } satisfies SubscriberAttachment);
      }

      const latest = await this.ctx.storage.get<StoredState>(LATEST_KEY);
      if (latest && latest.expiresAt > Date.now()) {
        try {
          server.send(latest.envelope);
        } catch {
          // Ignore send failure on newly opened socket; runtime will close it.
        }
      }

      return new Response(null, { status: 101, webSocket: client });
    }

    if (request.method === "POST" && url.pathname === "/publish") {
      const rawBytes = new Uint8Array(await request.arrayBuffer());
      const validation = parseAndValidateEnvelope(rawBytes);
      if (!validation.ok) {
        return Response.json({ error: validation.error }, { status: validation.status });
      }

      const sockets = this.ctx.getWebSockets(SUBSCRIBER_TAG);
      const effectiveTtl =
        sockets.length > 0
          ? validation.ttlSec
          : Math.min(validation.ttlSec, IDLE_ROOM_MAX_TTL_SEC);
      const expiresAt = Date.now() + effectiveTtl * 1000;

      await this.ctx.storage.put<StoredState>(LATEST_KEY, {
        envelope: validation.json,
        expiresAt,
      });
      await this.ctx.storage.setAlarm(expiresAt);

      for (const socket of sockets) {
        try {
          socket.send(validation.json);
        } catch {
          // Dead sockets are cleaned up by the hibernation runtime.
        }
      }

      return new Response(null, { status: 204 });
    }

    return new Response("Not Found", { status: 404 });
  }

  async alarm(): Promise<void> {
    const latest = await this.ctx.storage.get<StoredState>(LATEST_KEY);
    if (latest && latest.expiresAt > Date.now()) {
      await this.ctx.storage.setAlarm(latest.expiresAt);
      return;
    }

    const sockets = this.ctx.getWebSockets(SUBSCRIBER_TAG);
    if (sockets.length === 0) {
      await this.ctx.storage.deleteAll();
      return;
    }

    await this.ctx.storage.delete(LATEST_KEY);
    const clearMsg = JSON.stringify({ v: 1, clear: true });
    for (const socket of sockets) {
      try {
        socket.send(clearMsg);
      } catch {
        // Ignore dead sockets during alarm broadcast.
      }
    }
  }

  async webSocketMessage(ws: WebSocket, message: string | ArrayBuffer): Promise<void> {
    if (message === "ping") {
      try {
        ws.send("pong");
      } catch {
        // Ignore send errors.
      }
      return;
    }

    try {
      ws.close(1008, "unexpected client message");
    } catch {
      // Ignore already closed sockets.
    }
  }

  async webSocketClose(ws: WebSocket, code: number): Promise<void> {
    const safeCode = code === 1000 || (code >= 3000 && code <= 4999) ? code : 1000;
    try {
      ws.close(safeCode, "closed");
    } catch {
      // Ignore already closed sockets.
    }
  }

  async webSocketError(ws: WebSocket): Promise<void> {
    try {
      ws.close(1011, "error");
    } catch {
      // Ignore already closed sockets.
    }
  }
}
