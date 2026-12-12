export const MAX_BODY_BYTES = 4096;
export const MIN_TTL_SEC = 15;
export const MAX_TTL_SEC = 900;

const NONCE_REGEX = /^[A-Za-z0-9_-]{16}$/;
const CIPHERTEXT_REGEX = /^[A-Za-z0-9_-]{22,3072}$/;
const ALLOWED_KEYS = new Set(["v", "nonce", "ciphertext", "ttlSec"]);

export type ValidationResult =
  | { ok: true; json: string; ttlSec: number }
  | { ok: false; status: 400 | 413; error: string };

export function parseAndValidateEnvelope(rawBytes: Uint8Array): ValidationResult {
  if (rawBytes.byteLength > MAX_BODY_BYTES) {
    return { ok: false, status: 413, error: "Payload exceeds 4096 bytes" };
  }
  if (rawBytes.byteLength === 0) {
    return { ok: false, status: 400, error: "Empty payload" };
  }

  let decoded: string;
  try {
    decoded = new TextDecoder("utf-8", { fatal: true, ignoreBOM: false }).decode(rawBytes);
  } catch {
    return { ok: false, status: 400, error: "Invalid UTF-8 body" };
  }

  let parsed: unknown;
  try {
    parsed = JSON.parse(decoded);
  } catch {
    return { ok: false, status: 400, error: "Invalid JSON" };
  }

  if (typeof parsed !== "object" || parsed === null || Array.isArray(parsed)) {
    return { ok: false, status: 400, error: "Envelope must be a JSON object" };
  }

  const record = parsed as Record<string, unknown>;
  const keys = Object.keys(record);
  if (keys.length !== ALLOWED_KEYS.size) {
    return { ok: false, status: 400, error: "Envelope must contain exactly v, nonce, ciphertext, ttlSec" };
  }
  for (const key of keys) {
    if (!ALLOWED_KEYS.has(key)) {
      return { ok: false, status: 400, error: "Unexpected envelope field" };
    }
  }

  if (record.v !== 1) {
    return { ok: false, status: 400, error: "Unsupported envelope version" };
  }
  if (typeof record.nonce !== "string" || !NONCE_REGEX.test(record.nonce)) {
    return { ok: false, status: 400, error: "Invalid nonce format" };
  }
  if (
    typeof record.ciphertext !== "string" ||
    !CIPHERTEXT_REGEX.test(record.ciphertext) ||
    record.ciphertext.length % 4 === 1
  ) {
    return { ok: false, status: 400, error: "Invalid ciphertext format" };
  }
  if (
    typeof record.ttlSec !== "number" ||
    !Number.isInteger(record.ttlSec) ||
    record.ttlSec < MIN_TTL_SEC ||
    record.ttlSec > MAX_TTL_SEC
  ) {
    return { ok: false, status: 400, error: "Invalid ttlSec range" };
  }

  const canonical = JSON.stringify({
    v: 1,
    nonce: record.nonce,
    ciphertext: record.ciphertext,
    ttlSec: record.ttlSec,
  });

  return { ok: true, json: canonical, ttlSec: record.ttlSec };
}
