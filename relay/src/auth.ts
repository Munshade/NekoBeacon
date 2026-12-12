const encoder = new TextEncoder();

export const BASE64URL_43_REGEX = /^[A-Za-z0-9_-]{43}$/;

export function extractBearerToken(request: Request): string | null {
  const header = request.headers.get("Authorization");
  if (!header) {
    return null;
  }
  const match = /^Bearer\s+([^\s]+)$/i.exec(header.trim());
  return match ? match[1] ?? null : null;
}

export function base64UrlEncode(bytes: Uint8Array): string {
  let binary = "";
  for (let i = 0; i < bytes.length; i++) {
    binary += String.fromCharCode(bytes[i]!);
  }
  return btoa(binary).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/g, "");
}

async function sha256Base64Url(input: string): Promise<string> {
  const digest = await crypto.subtle.digest("SHA-256", encoder.encode(input));
  return base64UrlEncode(new Uint8Array(digest));
}

export async function derivePubHash(pubToken: string): Promise<string> {
  return sha256Base64Url(`pub:${pubToken}`);
}

export async function deriveSubHash(subToken: string): Promise<string> {
  return sha256Base64Url(`sub:${subToken}`);
}

export async function deriveRoomId(pubHash: string, subHash: string): Promise<string> {
  return sha256Base64Url(`room:v2:${pubHash}:${subHash}`);
}

export async function timingSafeEqualString(a: string, b: string): Promise<boolean> {
  if (a.length === 0 || b.length === 0) {
    return false;
  }
  const [hashA, hashB] = await Promise.all([
    crypto.subtle.digest("SHA-256", encoder.encode(a)),
    crypto.subtle.digest("SHA-256", encoder.encode(b)),
  ]);

  const subtleWithTimingSafe = crypto.subtle as SubtleCrypto & {
    timingSafeEqual?: (a: ArrayBuffer | ArrayBufferView, b: ArrayBuffer | ArrayBufferView) => boolean;
  };

  if (typeof subtleWithTimingSafe.timingSafeEqual === "function") {
    return subtleWithTimingSafe.timingSafeEqual(hashA, hashB);
  }

  const viewA = new Uint8Array(hashA);
  const viewB = new Uint8Array(hashB);
  let diff = 0;
  for (let i = 0; i < viewA.length; i++) {
    diff |= (viewA[i] ?? 0) ^ (viewB[i] ?? 0);
  }
  return diff === 0;
}

export async function verifyRoomAccess(
  role: "publish" | "subscribe",
  roomId: string,
  bearerToken: string,
  peerHash: string,
): Promise<boolean> {
  if (
    !BASE64URL_43_REGEX.test(roomId) ||
    !BASE64URL_43_REGEX.test(bearerToken) ||
    !BASE64URL_43_REGEX.test(peerHash)
  ) {
    return false;
  }

  let expectedRoomId: string;
  if (role === "publish") {
    const pubHash = await derivePubHash(bearerToken);
    expectedRoomId = await deriveRoomId(pubHash, peerHash);
  } else {
    const subHash = await deriveSubHash(bearerToken);
    expectedRoomId = await deriveRoomId(peerHash, subHash);
  }

  return timingSafeEqualString(roomId, expectedRoomId);
}
