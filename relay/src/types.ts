export interface Env {
  PRESENCE_ROOM: DurableObjectNamespace;
  RELAY_ACCESS_KEY?: string;
}

export interface WireEnvelope {
  v: 1;
  nonce: string;
  ciphertext: string;
  ttlSec: number;
}
