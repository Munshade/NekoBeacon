import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { base64UrlEncode, derivePubHash, deriveRoomId, deriveSubHash } from "./auth";
import worker, { PresenceRoom, resetRateLimiterForTests } from "./index";
import { MAX_SUBSCRIBERS } from "./presenceRoom";
import type { Env } from "./types";
import { parseAndValidateEnvelope } from "./validation";
import {
  FakeDurableObjectState,
  FakeWebSocketPair,
  FakeWebSocketRequestResponsePair,
  type FakeWebSocket,
} from "../test/cloudflareWorkersMock";

const VALID_ENVELOPE = {
  v: 1,
  nonce: "oaKjpKWmp6ipqqus",
  ciphertext: "Xc3xTc5kEk39EccCN6fuSUD2REsFKj3jwLMVMgt3",
  ttlSec: 300,
};

const NativeResponse = globalThis.Response;

class TestResponse extends NativeResponse {
  override readonly webSocket: WebSocket | null = null;

  constructor(body?: BodyInit | null, init?: ResponseInit & { webSocket?: WebSocket | null }) {
    if (init?.status === 101) {
      super(null, { ...init, status: 200 });
      Object.defineProperty(this, "status", { value: 101 });
      this.webSocket = init.webSocket ?? null;
      return;
    }
    super(body, init);
  }
}

interface RoomCreds {
  pubToken: string;
  subToken: string;
  pubHash: string;
  subHash: string;
  roomId: string;
}

async function makeRoomCreds(seed: number): Promise<RoomCreds> {
  const pubBytes = new Uint8Array(32).fill(seed);
  const subBytes = new Uint8Array(32).fill(seed + 100);
  const pubToken = base64UrlEncode(pubBytes);
  const subToken = base64UrlEncode(subBytes);
  const pubHash = await derivePubHash(pubToken);
  const subHash = await deriveSubHash(subToken);
  const roomId = await deriveRoomId(pubHash, subHash);
  return { pubToken, subToken, pubHash, subHash, roomId };
}

function makeSubscribeRequest(
  creds: RoomCreds,
  extraHeaders: Record<string, string> = {},
): Request {
  return new Request(`https://relay.example/v2/rooms/${creds.roomId}/subscribe`, {
    method: "GET",
    headers: {
      Authorization: `Bearer ${creds.subToken}`,
      "X-Room-Peer": creds.pubHash,
      Upgrade: "websocket",
      Connection: "Upgrade",
      "Sec-WebSocket-Key": "dGhlIHNhbXBsZSBub25jZQ==",
      "Sec-WebSocket-Version": "13",
      ...extraHeaders,
    },
  });
}

function makePublishRequest(
  creds: RoomCreds,
  body: BodyInit,
  extraHeaders: Record<string, string> = {},
): Request {
  return new Request(`https://relay.example/v2/rooms/${creds.roomId}/publish`, {
    method: "POST",
    headers: {
      Authorization: `Bearer ${creds.pubToken}`,
      "X-Room-Peer": creds.subHash,
      ...extraHeaders,
    },
    body,
  });
}

function makeMultiRoomEnv(relayAccessKey?: string) {
  const states = new Map<string, FakeDurableObjectState>();
  const rooms = new Map<string, PresenceRoom>();
  const stubFetchSpy = vi.fn((roomName: string, req: Request) => {
    let state = states.get(roomName);
    let room = rooms.get(roomName);
    if (!state || !room) {
      state = new FakeDurableObjectState();
      room = new PresenceRoom(state as unknown as DurableObjectState, {} as Env);
      states.set(roomName, state);
      rooms.set(roomName, room);
    }
    return room.fetch(req);
  });

  const namespace = {
    idFromName: vi.fn((name: string) => ({ toString: () => name }) as DurableObjectId),
    get: vi.fn(
      (id: DurableObjectId) =>
        ({
          fetch: (req: Request) => stubFetchSpy(id.toString(), req),
        }) as unknown as DurableObjectStub,
    ),
  } as unknown as DurableObjectNamespace;

  const env: Env = {
    PRESENCE_ROOM: namespace,
    ...(relayAccessKey !== undefined ? { RELAY_ACCESS_KEY: relayAccessKey } : {}),
  };

  return { env, states, rooms, stubFetchSpy };
}

describe("NekoBeacon Multi-Tenant Zero-Knowledge Relay", () => {
  beforeEach(() => {
    resetRateLimiterForTests();
    vi.stubGlobal("WebSocketPair", FakeWebSocketPair);
    vi.stubGlobal("WebSocketRequestResponsePair", FakeWebSocketRequestResponsePair);
    vi.stubGlobal("Response", TestResponse);
  });

  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });

  it("returns 200 OK on /health and hardened cached status page on / with rate limiting", async () => {
    const { env } = makeMultiRoomEnv();
    const health = await worker.fetch(
      new Request("https://relay.example/health", {
        headers: { "CF-Connecting-IP": "198.51.100.10" },
      }),
      env,
    );
    expect(health.status).toBe(200);
    expect(await health.json()).toEqual({ ok: true, protocol: 2 });

    const home = await worker.fetch(
      new Request("https://relay.example/", {
        headers: { "CF-Connecting-IP": "198.51.100.10" },
      }),
      env,
    );
    expect(home.status).toBe(200);
    expect(home.headers.get("Cache-Control")).toBe("public, max-age=300");
    expect(home.headers.get("Content-Security-Policy")).toBe(
      "default-src 'none'; style-src 'unsafe-inline'",
    );
    expect(home.headers.get("X-Content-Type-Options")).toBe("nosniff");
    const html = await home.text();
    expect(html).toContain("NekoBeacon Zero-Knowledge Relay");
    expect(html).toContain("no user accounts or persistent playback database");
    expect(html).not.toContain("no databases");

    // Exhaust GET / rate limit (30 requests per 10s window; 1 already sent above)
    for (let i = 0; i < 29; i++) {
      const ok = await worker.fetch(
        new Request("https://relay.example/", {
          headers: { "CF-Connecting-IP": "198.51.100.10" },
        }),
        env,
      );
      expect(ok.status).toBe(200);
    }
    const limited = await worker.fetch(
      new Request("https://relay.example/", {
        headers: { "CF-Connecting-IP": "198.51.100.10" },
      }),
      env,
    );
    expect(limited.status).toBe(429);
  });

  it("enforces stateless room auth, methods, and prevents role swap or peer-hash tampering", async () => {
    const { env, stubFetchSpy } = makeMultiRoomEnv();
    const creds = await makeRoomCreds(1);
    const other = await makeRoomCreds(2);

    // Unknown route -> 404
    const notFound = await worker.fetch(new Request("https://relay.example/unknown"), env);
    expect(notFound.status).toBe(404);

    // Wrong HTTP methods -> 405
    const getPublish = await worker.fetch(
      new Request(`https://relay.example/v2/rooms/${creds.roomId}/publish`, { method: "GET" }),
      env,
    );
    expect(getPublish.status).toBe(405);

    const postSubscribe = await worker.fetch(
      new Request(`https://relay.example/v2/rooms/${creds.roomId}/subscribe`, { method: "POST" }),
      env,
    );
    expect(postSubscribe.status).toBe(405);

    // Missing auth headers -> 401
    const noAuth = await worker.fetch(
      new Request(`https://relay.example/v2/rooms/${creds.roomId}/publish`, {
        method: "POST",
        body: JSON.stringify(VALID_ENVELOPE),
      }),
      env,
    );
    expect(noAuth.status).toBe(401);

    // Subscriber token cannot publish -> 401
    const subOnPub = await worker.fetch(
      new Request(`https://relay.example/v2/rooms/${creds.roomId}/publish`, {
        method: "POST",
        headers: {
          Authorization: `Bearer ${creds.subToken}`,
          "X-Room-Peer": creds.pubHash,
        },
        body: JSON.stringify(VALID_ENVELOPE),
      }),
      env,
    );
    expect(subOnPub.status).toBe(401);

    // Publisher token cannot subscribe -> 401
    const pubOnSub = await worker.fetch(
      new Request(`https://relay.example/v2/rooms/${creds.roomId}/subscribe`, {
        method: "GET",
        headers: {
          Authorization: `Bearer ${creds.pubToken}`,
          "X-Room-Peer": creds.subHash,
          Upgrade: "websocket",
          Connection: "Upgrade",
          "Sec-WebSocket-Key": "dGhlIHNhbXBsZSBub25jZQ==",
        },
      }),
      env,
    );
    expect(pubOnSub.status).toBe(401);

    // Wrong peer hash -> 401
    const wrongPeer = await worker.fetch(
      new Request(`https://relay.example/v2/rooms/${creds.roomId}/publish`, {
        method: "POST",
        headers: {
          Authorization: `Bearer ${creds.pubToken}`,
          "X-Room-Peer": other.subHash,
        },
        body: JSON.stringify(VALID_ENVELOPE),
      }),
      env,
    );
    expect(wrongPeer.status).toBe(401);
    expect(stubFetchSpy).not.toHaveBeenCalled();
  });

  it("rejects invalid WebSocket upgrades before waking DO and strips sensitive headers", async () => {
    const { env, stubFetchSpy } = makeMultiRoomEnv("secret-relay-key");
    const creds = await makeRoomCreds(5);

    const invalidCases: Array<Record<string, string>> = [
      // Missing Upgrade
      { Connection: "Upgrade", "Sec-WebSocket-Key": "abc123==" },
      // Missing Connection
      { Upgrade: "websocket", "Sec-WebSocket-Key": "abc123==" },
      // Connection without upgrade token
      { Upgrade: "websocket", Connection: "keep-alive", "Sec-WebSocket-Key": "abc123==" },
      // Missing Sec-WebSocket-Key
      { Upgrade: "websocket", Connection: "Upgrade" },
      // Blank Sec-WebSocket-Key
      { Upgrade: "websocket", Connection: "Upgrade", "Sec-WebSocket-Key": "   " },
    ];

    for (const headers of invalidCases) {
      const res = await worker.fetch(
        new Request(`https://relay.example/v2/rooms/${creds.roomId}/subscribe`, {
          method: "GET",
          headers: {
            Authorization: `Bearer ${creds.subToken}`,
            "X-Room-Peer": creds.pubHash,
            "X-Relay-Key": "secret-relay-key",
            ...headers,
          },
        }),
        env,
      );
      expect(res.status).toBe(426);
    }
    expect(stubFetchSpy).not.toHaveBeenCalled();

    // Valid upgrade with multi-token Connection header forwards only allowlisted WS headers
    const validRes = await worker.fetch(
      new Request(`https://relay.example/v2/rooms/${creds.roomId}/subscribe`, {
        method: "GET",
        headers: {
          Authorization: `Bearer ${creds.subToken}`,
          "X-Room-Peer": creds.pubHash,
          "X-Relay-Key": "secret-relay-key",
          Cookie: "session=super-secret",
          Upgrade: "websocket",
          Connection: "keep-alive, Upgrade",
          "Sec-WebSocket-Key": "dGhlIHNhbXBsZSBub25jZQ==",
          "Sec-WebSocket-Version": "13",
          "Sec-WebSocket-Protocol": "nekobeacon",
          "Sec-WebSocket-Extensions": "permessage-deflate",
        },
      }),
      env,
    );
    expect(validRes.status).toBe(101);
    expect(stubFetchSpy).toHaveBeenCalledTimes(1);

    const forwardedReq = stubFetchSpy.mock.calls[0]![1] as Request;
    expect(forwardedReq.headers.get("Upgrade")).toBe("websocket");
    expect(forwardedReq.headers.get("Connection")).toBe("keep-alive, Upgrade");
    expect(forwardedReq.headers.get("Sec-WebSocket-Key")).toBe("dGhlIHNhbXBsZSBub25jZQ==");
    expect(forwardedReq.headers.get("Sec-WebSocket-Version")).toBe("13");
    expect(forwardedReq.headers.get("Sec-WebSocket-Protocol")).toBe("nekobeacon");
    expect(forwardedReq.headers.get("Sec-WebSocket-Extensions")).toBe("permessage-deflate");
    expect(forwardedReq.headers.get("Authorization")).toBeNull();
    expect(forwardedReq.headers.get("X-Room-Peer")).toBeNull();
    expect(forwardedReq.headers.get("X-Relay-Key")).toBeNull();
    expect(forwardedReq.headers.get("Cookie")).toBeNull();
  });

  it("isolates multiple rooms, replays to late subscribers, handles ping/pong, and expires via alarm", async () => {
    const { env, states, rooms } = makeMultiRoomEnv();
    const roomA = await makeRoomCreds(10);
    const roomB = await makeRoomCreds(20);

    const subA = (await worker.fetch(
      makeSubscribeRequest(roomA, { "CF-Connecting-IP": "198.51.100.1" }),
      env,
    )) as unknown as { status: number; webSocket: FakeWebSocket };
    expect(subA.status).toBe(101);

    const subB = (await worker.fetch(
      makeSubscribeRequest(roomB, { "CF-Connecting-IP": "198.51.100.2" }),
      env,
    )) as unknown as { status: number; webSocket: FakeWebSocket };
    expect(subB.status).toBe(101);

    const stateA = states.get(roomA.roomId)!;
    const doA = rooms.get(roomA.roomId)!;
    expect(stateA.autoResponsePair).toEqual(new FakeWebSocketRequestResponsePair("ping", "pong"));

    // Publish to Room A -> only Room A subscriber receives it
    const pubA = await worker.fetch(
      makePublishRequest(roomA, JSON.stringify(VALID_ENVELOPE), {
        "CF-Connecting-IP": "198.51.100.1",
      }),
      env,
    );
    expect(pubA.status).toBe(204);
    expect(subA.webSocket.sent).toHaveLength(1);
    expect(JSON.parse(subA.webSocket.sent[0]!)).toEqual(VALID_ENVELOPE);
    expect(subB.webSocket.sent).toHaveLength(0);

    // Late subscriber joining Room A before expiry receives replay immediately
    const lateSubA = (await worker.fetch(
      makeSubscribeRequest(roomA, { "CF-Connecting-IP": "198.51.100.3" }),
      env,
    )) as unknown as { status: number; webSocket: FakeWebSocket };
    expect(lateSubA.status).toBe(101);
    expect(lateSubA.webSocket.sent).toHaveLength(1);
    expect(JSON.parse(lateSubA.webSocket.sent[0]!)).toEqual(VALID_ENVELOPE);

    // Exact "ping" text frame replies "pong" without closing the socket
    const serverSocketA = subA.webSocket.peer!;
    await doA.webSocketMessage(serverSocketA as unknown as WebSocket, "ping");
    expect(subA.webSocket.sent[1]).toBe("pong");
    expect(serverSocketA.closed).toBe(false);

    // Alarm expiry in Room A with active subscribers deletes latest key (not deleteAll) and notifies Room A only
    await stateA.storage.put("latest", {
      envelope: JSON.stringify(VALID_ENVELOPE),
      expiresAt: Date.now() - 1000,
    });
    const alarmBefore = stateA.storage.alarmAt;
    await doA.alarm();
    expect(await stateA.storage.get("latest")).toBeUndefined();
    expect(stateA.storage.deleteAllCount).toBe(0);
    expect(stateA.storage.alarmAt).toBe(alarmBefore);
    expect(JSON.parse(subA.webSocket.sent[2]!)).toEqual({ v: 1, clear: true });
    expect(JSON.parse(lateSubA.webSocket.sent[1]!)).toEqual({ v: 1, clear: true });
    expect(subB.webSocket.sent).toHaveLength(0);
  });

  it("closes sockets with 1008 on any non-ping WebSocket client message (text or binary)", async () => {
    const { env, states, rooms } = makeMultiRoomEnv();
    const creds = await makeRoomCreds(15);

    const sub1 = (await worker.fetch(makeSubscribeRequest(creds), env)) as unknown as {
      status: number;
      webSocket: FakeWebSocket;
    };
    const sub2 = (await worker.fetch(makeSubscribeRequest(creds), env)) as unknown as {
      status: number;
      webSocket: FakeWebSocket;
    };
    expect(sub1.status).toBe(101);
    expect(sub2.status).toBe(101);

    const state = states.get(creds.roomId)!;
    const room = rooms.get(creds.roomId)!;
    expect(state.getWebSockets("subscribers")).toHaveLength(2);

    // Non-ping text message -> immediate 1008 close and removed from active sockets
    const server1 = sub1.webSocket.peer!;
    await room.webSocketMessage(server1 as unknown as WebSocket, "PING");
    expect(server1.closed).toBe(true);
    expect(server1.closeCode).toBe(1008);
    expect(server1.closeReason).toBe("unexpected client message");
    expect(state.getWebSockets("subscribers")).toHaveLength(1);

    // Binary ArrayBuffer (even containing ASCII "ping") -> immediate 1008 close
    const server2 = sub2.webSocket.peer!;
    const encoded = new TextEncoder().encode("ping");
    const binaryPing = encoded.buffer.slice(
      encoded.byteOffset,
      encoded.byteOffset + encoded.byteLength,
    ) as ArrayBuffer;
    await room.webSocketMessage(server2 as unknown as WebSocket, binaryPing);
    expect(server2.closed).toBe(true);
    expect(server2.closeCode).toBe(1008);
    expect(server2.closeReason).toBe("unexpected client message");
    expect(state.getWebSockets("subscribers")).toHaveLength(0);
  });

  it("evicts oldest subscriber first by persisted connectedAt when MAX_SUBSCRIBERS is exceeded", async () => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date("2026-01-01T00:00:00.000Z"));

    const { env, states } = makeMultiRoomEnv();
    const creds = await makeRoomCreds(22);

    const subs: FakeWebSocket[] = [];
    for (let i = 0; i < MAX_SUBSCRIBERS; i++) {
      vi.advanceTimersByTime(1000);
      const res = (await worker.fetch(makeSubscribeRequest(creds), env)) as unknown as {
        status: number;
        webSocket: FakeWebSocket;
      };
      expect(res.status).toBe(101);
      subs.push(res.webSocket);
    }

    const state = states.get(creds.roomId)!;
    const serverSockets = subs.map((s) => s.peer!);
    expect(serverSockets[0]!.deserializeAttachment()).toEqual({
      connectedAt: new Date("2026-01-01T00:00:01.000Z").getTime(),
    });
    expect(serverSockets[1]!.deserializeAttachment()).toEqual({
      connectedAt: new Date("2026-01-01T00:00:02.000Z").getTime(),
    });
    expect(serverSockets[2]!.deserializeAttachment()).toEqual({
      connectedAt: new Date("2026-01-01T00:00:03.000Z").getTime(),
    });

    // Simulate non-chronological getWebSockets() return order after DO hibernation
    const origGetWebSockets = state.getWebSockets.bind(state);
    vi.spyOn(state, "getWebSockets").mockImplementation((tag?: string) => {
      const list = origGetWebSockets(tag);
      return list.length === 3 ? [list[2]!, list[0]!, list[1]!] : list;
    });

    vi.advanceTimersByTime(1000);
    const sub4 = (await worker.fetch(makeSubscribeRequest(creds), env)) as unknown as {
      status: number;
      webSocket: FakeWebSocket;
    };
    expect(sub4.status).toBe(101);

    // Oldest socket (subs[0]) must be evicted, while newer sockets stay open
    expect(serverSockets[0]!.closed).toBe(true);
    expect(serverSockets[0]!.closeCode).toBe(1008);
    expect(serverSockets[0]!.closeReason).toBe("max subscribers exceeded");
    expect(serverSockets[1]!.closed).toBe(false);
    expect(serverSockets[2]!.closed).toBe(false);
    expect(sub4.webSocket.peer!.closed).toBe(false);
    expect(origGetWebSockets("subscribers")).toHaveLength(MAX_SUBSCRIBERS);
  });

  it("clamps TTL to 300s on idle rooms and preserves full TTL when subscribers are connected", async () => {
    vi.useFakeTimers();
    const baseNow = new Date("2026-01-01T12:00:00.000Z").getTime();
    vi.setSystemTime(baseNow);

    const { env, states } = makeMultiRoomEnv();
    const creds = await makeRoomCreds(25);
    const longTtlEnvelope = { ...VALID_ENVELOPE, ttlSec: 900 };

    // Idle room (0 subscribers) -> clamped to 300s
    const idlePub = await worker.fetch(
      makePublishRequest(creds, JSON.stringify(longTtlEnvelope)),
      env,
    );
    expect(idlePub.status).toBe(204);
    const state = states.get(creds.roomId)!;
    expect(state.storage.alarmAt).toBe(baseNow + 300_000);
    const storedIdle = await state.storage.get<{ envelope: string; expiresAt: number }>("latest");
    expect(storedIdle?.expiresAt).toBe(baseNow + 300_000);

    // Connect subscriber, advance 10s, publish 900s -> full 900s preserved
    const sub = await worker.fetch(makeSubscribeRequest(creds), env);
    expect(sub.status).toBe(101);

    vi.advanceTimersByTime(10_000);
    const activeNow = Date.now();
    const activePub = await worker.fetch(
      makePublishRequest(creds, JSON.stringify(longTtlEnvelope)),
      env,
    );
    expect(activePub.status).toBe(204);
    expect(state.storage.alarmAt).toBe(activeNow + 900_000);
  });

  it("reclaims storage via deleteAll() on empty alarm and reschedules premature alarms", async () => {
    vi.useFakeTimers();
    const baseNow = new Date("2026-01-01T12:00:00.000Z").getTime();
    vi.setSystemTime(baseNow);

    const { env, states, rooms } = makeMultiRoomEnv();
    const creds = await makeRoomCreds(28);

    const pub = await worker.fetch(makePublishRequest(creds, JSON.stringify(VALID_ENVELOPE)), env);
    expect(pub.status).toBe(204);

    const state = states.get(creds.roomId)!;
    const room = rooms.get(creds.roomId)!;

    // Premature alarm fires before expiresAt -> reschedules and keeps data
    vi.advanceTimersByTime(60_000);
    state.storage.alarmAt = null;
    await room.alarm();
    expect(state.storage.deleteAllCount).toBe(0);
    expect(state.storage.alarmAt).toBe(baseNow + 300_000);
    expect(await state.storage.get("latest")).toBeDefined();

    // Expired alarm with 0 subscribers -> calls deleteAll() to reclaim SQLite storage
    vi.advanceTimersByTime(250_000);
    await room.alarm();
    expect(state.storage.deleteAllCount).toBe(1);
    expect(state.storage.data.size).toBe(0);
    expect(state.storage.alarmAt).toBeNull();
  });

  it("sanitizes close codes in webSocketClose and closes with 1011 in webSocketError", async () => {
    const { env, states, rooms } = makeMultiRoomEnv();
    const creds = await makeRoomCreds(29);

    const testCases: Array<{ input: number; expected: number }> = [
      { input: 1000, expected: 1000 },
      { input: 3000, expected: 3000 },
      { input: 4999, expected: 4999 },
      { input: 1004, expected: 1000 },
      { input: 1005, expected: 1000 },
      { input: 1006, expected: 1000 },
      { input: 1015, expected: 1000 },
      { input: 2000, expected: 1000 },
      { input: 5000, expected: 1000 },
    ];

    for (const { input, expected } of testCases) {
      const sub = (await worker.fetch(makeSubscribeRequest(creds), env)) as unknown as {
        status: number;
        webSocket: FakeWebSocket;
      };
      expect(sub.status).toBe(101);
      const room = rooms.get(creds.roomId)!;
      const server = sub.webSocket.peer!;
      await room.webSocketClose(server as unknown as WebSocket, input);
      expect(server.closed).toBe(true);
      expect(server.closeCode).toBe(expected);
      expect(server.closeReason).toBe("closed");
    }

    const errSub = (await worker.fetch(makeSubscribeRequest(creds), env)) as unknown as {
      status: number;
      webSocket: FakeWebSocket;
    };
    const room = rooms.get(creds.roomId)!;
    const state = states.get(creds.roomId)!;
    await room.webSocketError(errSub.webSocket.peer as unknown as WebSocket);
    expect(errSub.webSocket.peer!.closed).toBe(true);
    expect(errSub.webSocket.peer!.closeCode).toBe(1011);
    expect(state.getWebSockets("subscribers")).toHaveLength(0);
  });

  it("enforces optional RELAY_ACCESS_KEY and trims surrounding or whitespace-only secrets", async () => {
    const creds = await makeRoomCreds(33);

    // Secret with accidental leading/trailing whitespace & newline
    const padded = makeMultiRoomEnv("  my-private-relay-key\r\n");
    const missingKey = await worker.fetch(
      makePublishRequest(creds, JSON.stringify(VALID_ENVELOPE)),
      padded.env,
    );
    expect(missingKey.status).toBe(401);

    const withKey = await worker.fetch(
      makePublishRequest(creds, JSON.stringify(VALID_ENVELOPE), {
        "X-Relay-Key": "my-private-relay-key",
      }),
      padded.env,
    );
    expect(withKey.status).toBe(204);

    // Whitespace-only RELAY_ACCESS_KEY treated as unset (does not lock out clients)
    const blankSecret = makeMultiRoomEnv("   \n\t  ");
    const allowedWithoutKey = await worker.fetch(
      makePublishRequest(creds, JSON.stringify(VALID_ENVELOPE)),
      blankSecret.env,
    );
    expect(allowedWithoutKey.status).toBe(204);
  });

  it("blocks oversized payloads (Content-Length and chunked) and enforces 32 distinct rooms per IP", async () => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date("2026-01-01T00:00:00.000Z"));

    const { env, stubFetchSpy } = makeMultiRoomEnv();
    const creds = await makeRoomCreds(50);

    // Oversized body with Content-Length -> 413
    const huge = await worker.fetch(
      makePublishRequest(creds, "x".repeat(4097), { "CF-Connecting-IP": "203.0.113.5" }),
      env,
    );
    expect(huge.status).toBe(413);

    // Oversized streamed body without Content-Length -> 413
    const stream = new ReadableStream<Uint8Array>({
      start(controller) {
        controller.enqueue(new Uint8Array(2048).fill(65));
        controller.enqueue(new Uint8Array(2049).fill(66));
        controller.close();
      },
    });
    const chunkedHuge = await worker.fetch(
      new Request(`https://relay.example/v2/rooms/${creds.roomId}/publish`, {
        method: "POST",
        headers: {
          Authorization: `Bearer ${creds.pubToken}`,
          "X-Room-Peer": creds.subHash,
          "CF-Connecting-IP": "203.0.113.5",
        },
        body: stream,
        duplex: "half",
      } as RequestInit),
      env,
    );
    expect(chunkedHuge.status).toBe(413);
    expect(stubFetchSpy).not.toHaveBeenCalled();

    // 32 distinct rooms from one IP succeed (advancing past 10s publish burst window); 33rd hits 429 Too Many Rooms
    for (let i = 0; i < 32; i++) {
      if (i === 20) {
        vi.advanceTimersByTime(11_000);
      }
      const c = await makeRoomCreds(60 + i);
      const res = await worker.fetch(
        makePublishRequest(c, JSON.stringify(VALID_ENVELOPE), {
          "CF-Connecting-IP": "203.0.113.99",
        }),
        env,
      );
      expect(res.status).toBe(204);
    }

    const room33 = await makeRoomCreds(120);
    const blocked = await worker.fetch(
      makePublishRequest(room33, JSON.stringify(VALID_ENVELOPE), {
        "CF-Connecting-IP": "203.0.113.99",
      }),
      env,
    );
    expect(blocked.status).toBe(429);
    expect(await blocked.json()).toEqual({ error: "Too Many Rooms" });
  });
});

describe("parseAndValidateEnvelope", () => {
  const enc = (value: unknown) => new TextEncoder().encode(JSON.stringify(value));

  it("accepts valid envelopes including valid unpadded Base64URL lengths (len % 4 in {0, 2, 3})", () => {
    for (const len of [22, 23, 24, 3072]) {
      const res = parseAndValidateEnvelope(
        enc({
          v: 1,
          nonce: "oaKjpKWmp6ipqqus",
          ciphertext: "a".repeat(len),
          ttlSec: 15,
        }),
      );
      expect(res.ok).toBe(true);
    }
  });

  it("rejects all invalid envelope shapes, encodings, lengths, and field ranges", () => {
    // Empty & oversized
    expect(parseAndValidateEnvelope(new Uint8Array(0))).toEqual({
      ok: false,
      status: 400,
      error: "Empty payload",
    });
    expect(parseAndValidateEnvelope(new Uint8Array(4097))).toEqual({
      ok: false,
      status: 413,
      error: "Payload exceeds 4096 bytes",
    });

    // Invalid UTF-8
    expect(parseAndValidateEnvelope(new Uint8Array([0xff, 0xfe]))).toEqual({
      ok: false,
      status: 400,
      error: "Invalid UTF-8 body",
    });

    // Invalid JSON
    expect(parseAndValidateEnvelope(new TextEncoder().encode("{bad"))).toEqual({
      ok: false,
      status: 400,
      error: "Invalid JSON",
    });

    // Non-object JSON values
    for (const bad of [null, [], "str", 123]) {
      expect(parseAndValidateEnvelope(enc(bad))).toEqual({
        ok: false,
        status: 400,
        error: "Envelope must be a JSON object",
      });
    }

    // Wrong key count / unexpected key
    expect(parseAndValidateEnvelope(enc({ v: 1, nonce: "oaKjpKWmp6ipqqus" }))).toEqual({
      ok: false,
      status: 400,
      error: "Envelope must contain exactly v, nonce, ciphertext, ttlSec",
    });
    expect(
      parseAndValidateEnvelope(enc({ ...VALID_ENVELOPE, extra: true })),
    ).toEqual({
      ok: false,
      status: 400,
      error: "Envelope must contain exactly v, nonce, ciphertext, ttlSec",
    });
    expect(
      parseAndValidateEnvelope(
        enc({ v: 1, nonce: "oaKjpKWmp6ipqqus", ciphertext: "a".repeat(24), nope: 1 }),
      ),
    ).toEqual({
      ok: false,
      status: 400,
      error: "Unexpected envelope field",
    });

    // Version
    expect(parseAndValidateEnvelope(enc({ ...VALID_ENVELOPE, v: 2 }))).toEqual({
      ok: false,
      status: 400,
      error: "Unsupported envelope version",
    });

    // Nonce
    expect(parseAndValidateEnvelope(enc({ ...VALID_ENVELOPE, nonce: "short" }))).toEqual({
      ok: false,
      status: 400,
      error: "Invalid nonce format",
    });
    expect(parseAndValidateEnvelope(enc({ ...VALID_ENVELOPE, nonce: "oaKjpKWmp6ipqq+/" }))).toEqual({
      ok: false,
      status: 400,
      error: "Invalid nonce format",
    });

    // Ciphertext: too short, too long, invalid chars, and impossible Base64URL length (len % 4 === 1)
    for (const badCt of [
      "a".repeat(21),
      "a".repeat(25), // 25 % 4 === 1
      "a".repeat(3073),
      "a".repeat(22) + "==",
      "a".repeat(23) + "+",
    ]) {
      expect(parseAndValidateEnvelope(enc({ ...VALID_ENVELOPE, ciphertext: badCt }))).toEqual({
        ok: false,
        status: 400,
        error: "Invalid ciphertext format",
      });
    }

    // ttlSec
    for (const badTtl of [14, 901, 30.5, "300", null]) {
      expect(parseAndValidateEnvelope(enc({ ...VALID_ENVELOPE, ttlSec: badTtl }))).toEqual({
        ok: false,
        status: 400,
        error: "Invalid ttlSec range",
      });
    }
  });
});
