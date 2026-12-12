export class FakeWebSocket {
  public sent: string[] = [];
  public closed = false;
  public closeCode: number | undefined;
  public closeReason: string | undefined;
  public peer: FakeWebSocket | null = null;
  public throwOnSend = false;
  private attachment: unknown = null;
  private closeListeners: Array<() => void> = [];

  onClose(listener: () => void): void {
    this.closeListeners.push(listener);
  }

  serializeAttachment(value: unknown): void {
    this.attachment = value === undefined ? null : structuredClone(value);
  }

  deserializeAttachment(): unknown {
    return this.attachment === null ? null : structuredClone(this.attachment);
  }

  send(data: string | ArrayBuffer | ArrayBufferView): void {
    if (this.throwOnSend) {
      throw new Error("socket write error");
    }
    const text =
      typeof data === "string"
        ? data
        : new TextDecoder().decode(
            data instanceof ArrayBuffer ? new Uint8Array(data) : new Uint8Array(data.buffer),
          );
    if (this.peer) {
      this.peer.sent.push(text);
    } else {
      this.sent.push(text);
    }
  }

  close(code?: number, reason?: string): void {
    this.closed = true;
    this.closeCode = code;
    this.closeReason = reason;
    const listeners = this.closeListeners;
    this.closeListeners = [];
    for (const listener of listeners) {
      listener();
    }
  }
}

export class FakeWebSocketPair {
  0: FakeWebSocket;
  1: FakeWebSocket;

  constructor() {
    const client = new FakeWebSocket();
    const server = new FakeWebSocket();
    client.peer = server;
    server.peer = client;
    this[0] = client;
    this[1] = server;
  }
}

export class FakeWebSocketRequestResponsePair {
  constructor(
    public readonly request: string,
    public readonly response: string,
  ) {}
}

export class FakeDurableObjectStorage {
  public data = new Map<string, unknown>();
  public alarmAt: number | null = null;
  public deleteAllCount = 0;

  async get<T>(key: string): Promise<T | undefined> {
    return this.data.get(key) as T | undefined;
  }

  async put<T>(key: string, value: T): Promise<void> {
    this.data.set(key, value);
  }

  async delete(key: string): Promise<boolean> {
    return this.data.delete(key);
  }

  async deleteAll(): Promise<void> {
    this.deleteAllCount += 1;
    this.data.clear();
    this.alarmAt = null;
  }

  async setAlarm(scheduledTime: number | Date): Promise<void> {
    this.alarmAt =
      scheduledTime instanceof Date ? scheduledTime.getTime() : scheduledTime;
  }
}

export class FakeDurableObjectState {
  public storage = new FakeDurableObjectStorage();
  private sockets = new Map<string, Set<FakeWebSocket>>();
  public autoResponsePair: FakeWebSocketRequestResponsePair | null = null;

  acceptWebSocket(ws: WebSocket, tags?: string[]): void {
    const fake = ws as unknown as FakeWebSocket;
    const appliedTags = tags ?? ["default"];
    for (const tag of appliedTags) {
      let set = this.sockets.get(tag);
      if (!set) {
        set = new Set();
        this.sockets.set(tag, set);
      }
      set.add(fake);
    }
    fake.onClose(() => {
      for (const tag of appliedTags) {
        this.sockets.get(tag)?.delete(fake);
      }
    });
  }

  getWebSockets(tag?: string): WebSocket[] {
    if (tag !== undefined) {
      return Array.from(this.sockets.get(tag) ?? []) as unknown as WebSocket[];
    }
    const all = new Set<FakeWebSocket>();
    for (const set of this.sockets.values()) {
      for (const s of set) {
        all.add(s);
      }
    }
    return Array.from(all) as unknown as WebSocket[];
  }

  setWebSocketAutoResponse(pair?: FakeWebSocketRequestResponsePair): void {
    this.autoResponsePair = pair ?? null;
  }
}

export class DurableObject<Env = unknown> {
  protected ctx: DurableObjectState;
  protected env: Env;

  constructor(ctx: DurableObjectState, env: Env) {
    this.ctx = ctx;
    this.env = env;
  }
}
