/**
 * Pure WebCrypto primitives for Lever Cloud & `web-e2ee-v1` Zero-Knowledge Blind Relay.
 * Wire-compatible with Go `internal/remote/web_e2ee.go`, `internal/cloudclient`,
 * and Apple CryptoKit `WebE2EERelayPrefetcher`.
 */

const textEncoder = new TextEncoder();

export function utf8Bytes(str: string): Uint8Array<ArrayBuffer> {
  const encoded = textEncoder.encode(str);
  const copy = new Uint8Array(new ArrayBuffer(encoded.byteLength));
  copy.set(encoded);
  return copy;
}

export function concatBytes(...chunks: Uint8Array[]): Uint8Array<ArrayBuffer> {
  let total = 0;
  for (const c of chunks) total += c.byteLength;
  const out = new Uint8Array(new ArrayBuffer(total));
  let offset = 0;
  for (const c of chunks) {
    out.set(c, offset);
    offset += c.byteLength;
  }
  return out;
}

export function b64Encode(bytes: Uint8Array): string {
  let bin = "";
  const chunk = 0x8000;
  for (let i = 0; i < bytes.length; i += chunk) {
    bin += String.fromCharCode(...bytes.subarray(i, i + chunk));
  }
  return btoa(bin);
}

export function b64Decode(b64: string): Uint8Array<ArrayBuffer> {
  const clean = b64.trim();
  const bin = atob(clean);
  const out = new Uint8Array(new ArrayBuffer(bin.length));
  for (let i = 0; i < bin.length; i++) {
    out[i] = bin.charCodeAt(i);
  }
  return out;
}

export function b64urlEncode(bytes: Uint8Array): string {
  return b64Encode(bytes).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/g, "");
}

export function b64urlDecode(str: string): Uint8Array<ArrayBuffer> {
  let s = str.trim().replace(/-/g, "+").replace(/_/g, "/");
  while (s.length % 4 !== 0) s += "=";
  return b64Decode(s);
}

export function bytesEqual(a: Uint8Array, b: Uint8Array): boolean {
  if (a.byteLength !== b.byteLength) return false;
  let diff = 0;
  for (let i = 0; i < a.byteLength; i++) {
    diff |= a[i] ^ b[i];
  }
  return diff === 0;
}

export async function sha256(data: Uint8Array<ArrayBuffer>): Promise<Uint8Array<ArrayBuffer>> {
  const digest = await crypto.subtle.digest("SHA-256", data);
  return new Uint8Array(digest);
}

export async function sha256Hex(data: Uint8Array<ArrayBuffer>): Promise<string> {
  const bytes = await sha256(data);
  let out = "";
  for (const b of bytes) {
    out += b.toString(16).padStart(2, "0");
  }
  return out;
}

export interface BrowserEd25519Identity {
  deviceId: string;
  publicKeyRaw: Uint8Array<ArrayBuffer>;
  publicKeyB64: string;
  publicKeyB64Url: string;
  pkcs8B64: string;
  privateKey: CryptoKey;
  publicKey: CryptoKey;
}

export interface SerializedBrowserIdentity {
  deviceId: string;
  publicKeyB64: string;
  pkcs8B64: string;
}

export async function generateBrowserIdentity(deviceId?: string): Promise<BrowserEd25519Identity> {
  const kp = (await crypto.subtle.generateKey(
    { name: "Ed25519" },
    true,
    ["sign", "verify"],
  )) as CryptoKeyPair;
  const pubRaw = new Uint8Array(await crypto.subtle.exportKey("raw", kp.publicKey));
  const pkcs8 = new Uint8Array(await crypto.subtle.exportKey("pkcs8", kp.privateKey));
  return {
    deviceId: deviceId || crypto.randomUUID(),
    publicKeyRaw: pubRaw,
    publicKeyB64: b64Encode(pubRaw),
    publicKeyB64Url: b64urlEncode(pubRaw),
    pkcs8B64: b64Encode(pkcs8),
    privateKey: kp.privateKey,
    publicKey: kp.publicKey,
  };
}

export async function restoreBrowserIdentity(saved: SerializedBrowserIdentity): Promise<BrowserEd25519Identity> {
  const pubRaw = b64Decode(saved.publicKeyB64);
  const pkcs8 = b64Decode(saved.pkcs8B64);
  const [privateKey, publicKey] = await Promise.all([
    crypto.subtle.importKey("pkcs8", pkcs8, { name: "Ed25519" }, true, ["sign"]),
    crypto.subtle.importKey("raw", pubRaw, { name: "Ed25519" }, true, ["verify"]),
  ]);
  return {
    deviceId: saved.deviceId,
    publicKeyRaw: pubRaw,
    publicKeyB64: saved.publicKeyB64,
    publicKeyB64Url: b64urlEncode(pubRaw),
    pkcs8B64: saved.pkcs8B64,
    privateKey,
    publicKey,
  };
}

export function serializeBrowserIdentity(id: BrowserEd25519Identity): SerializedBrowserIdentity {
  return {
    deviceId: id.deviceId,
    publicKeyB64: id.publicKeyB64,
    pkcs8B64: id.pkcs8B64,
  };
}

export async function signEd25519(
  privateKey: CryptoKey,
  message: Uint8Array<ArrayBuffer>,
): Promise<Uint8Array<ArrayBuffer>> {
  const sig = await crypto.subtle.sign({ name: "Ed25519" }, privateKey, message);
  return new Uint8Array(sig);
}

export async function verifyEd25519(
  publicKeyRaw: Uint8Array<ArrayBuffer>,
  message: Uint8Array<ArrayBuffer>,
  signature: Uint8Array<ArrayBuffer>,
): Promise<boolean> {
  if (publicKeyRaw.byteLength !== 32 || signature.byteLength !== 64) return false;
  try {
    const key = await crypto.subtle.importKey("raw", publicKeyRaw, { name: "Ed25519" }, false, ["verify"]);
    return await crypto.subtle.verify({ name: "Ed25519" }, key, signature, message);
  } catch {
    return false;
  }
}

// --- Lever Cloud Canonical Signing Messages ---

export function webQRProofMessage(deviceId: string, pubB64Url: string, timestamp: number): Uint8Array<ArrayBuffer> {
  return utf8Bytes(["lever-web-qr-v1", deviceId, pubB64Url, String(timestamp)].join("\n"));
}

export function deviceRegisterMessage(
  accountId: string,
  deviceId: string,
  pubB64Url: string,
  role: string,
  timestamp: number,
): Uint8Array<ArrayBuffer> {
  return utf8Bytes(["lever-device-register-v1", accountId, deviceId, pubB64Url, role, String(timestamp)].join("\n"));
}

export async function devicePoPMessage(
  method: string,
  path: string,
  deviceId: string,
  timestamp: number,
  body: Uint8Array<ArrayBuffer>,
): Promise<Uint8Array<ArrayBuffer>> {
  const digest = await sha256Hex(body);
  return utf8Bytes(
    ["lever-device-pop-v1", method.toUpperCase().trim(), path, deviceId, String(timestamp), digest].join("\n"),
  );
}

export function endorsementMessage(
  accountId: string,
  targetDeviceId: string,
  targetPubB64Url: string,
  targetRole: string,
  expiresAtUnix: number,
): Uint8Array<ArrayBuffer> {
  return utf8Bytes(
    ["lever-endorse-v1", accountId, targetDeviceId, targetPubB64Url, targetRole, String(expiresAtUnix)].join("\n"),
  );
}

export interface EndorsableCloudDevice {
  id: string;
  role: string;
  publicKey: string; // Go []byte standard base64
  isRoot: boolean;
  endorsedBy?: string;
  endorsementSig?: string; // standard base64
  endorsementExp?: string; // RFC3339 timestamp
  revokedAt?: string;
}

/**
 * Locally verifies each device's Ed25519 endorsement chain up to pinnedRootPub
 * (or the unique isRoot anchor if pinnedRootPub is not yet pinned).
 * Mirrors Go `cloudclient.VerifyEndorsementChain`.
 */
export async function verifyEndorsementChain<T extends EndorsableCloudDevice>(
  accountId: string,
  devices: T[],
  pinnedRootPub: Uint8Array<ArrayBuffer> | null,
  nowMs = Date.now(),
): Promise<Map<string, T>> {
  const byId = new Map<string, { dev: T; pub: Uint8Array<ArrayBuffer> }>();
  for (const dev of devices) {
    if (dev.revokedAt) continue;
    try {
      const pub = b64Decode(dev.publicKey);
      if (pub.byteLength === 32) {
        byId.set(dev.id, { dev, pub });
      }
    } catch {
      /* skip malformed key */
    }
  }

  const verified = new Map<string, T>();
  const verifyOne = async (startId: string): Promise<boolean> => {
    let curId = startId;
    const visited = new Set<string>();
    for (let depth = 0; depth < 16; depth++) {
      if (visited.has(curId)) return false;
      visited.add(curId);
      const entry = byId.get(curId);
      if (!entry) return false;
      const { dev, pub } = entry;
      if (dev.isRoot) {
        return pinnedRootPub && pinnedRootPub.byteLength === 32 ? bytesEqual(pub, pinnedRootPub) : true;
      }
      if (!dev.endorsedBy || !dev.endorsementSig) return false;
      let expUnix = 0;
      if (dev.endorsementExp) {
        const expMs = Date.parse(dev.endorsementExp);
        if (!Number.isFinite(expMs) || expMs <= nowMs) return false;
        expUnix = Math.floor(expMs / 1000);
      }
      const parent = byId.get(dev.endorsedBy);
      if (!parent) return false;
      let sig: Uint8Array<ArrayBuffer>;
      try {
        sig = b64Decode(dev.endorsementSig);
      } catch {
        return false;
      }
      const msg = endorsementMessage(accountId, dev.id, b64urlEncode(pub), dev.role, expUnix);
      const ok = await verifyEd25519(parent.pub, msg, sig);
      if (!ok) return false;
      curId = parent.dev.id;
    }
    return false;
  };

  for (const [id, entry] of byId.entries()) {
    if (await verifyOne(id)) {
      verified.set(id, entry.dev);
    }
  }
  return verified;
}

// --- `web-e2ee-v1` Handshake, HKDF-SHA256 & AES-256-GCM Framing ---

export function webE2EEGrantSignMessage(hostId: string, clientEphPub: string, clientNonce: string): Uint8Array<ArrayBuffer> {
  return utf8Bytes(["lever-web-e2ee-grant-v1", hostId, clientEphPub, clientNonce].join("\n"));
}

export function webE2EECloudSignMessage(
  accountId: string,
  hostId: string,
  deviceId: string,
  clientEphPub: string,
  clientNonce: string,
  timestamp: number,
): Uint8Array<ArrayBuffer> {
  return utf8Bytes(
    ["lever-web-e2ee-cloud-v1", accountId, hostId, deviceId, clientEphPub, clientNonce, String(timestamp)].join("\n"),
  );
}

export function webE2EEPairSignMessage(
  hostId: string,
  deviceId: string,
  clientEphPub: string,
  clientNonce: string,
  code: string,
): Uint8Array<ArrayBuffer> {
  return utf8Bytes(["lever-web-e2ee-pair-v1", hostId, deviceId, clientEphPub, clientNonce, code].join("\n"));
}

export function webE2EEServerSignMessage(
  hostId: string,
  clientEphPub: string,
  clientNonce: string,
  hostEphPub: string,
  serverNonce: string,
): Uint8Array<ArrayBuffer> {
  return utf8Bytes(
    ["lever-web-e2ee-srv-v1", hostId, clientEphPub, clientNonce, hostEphPub, serverNonce].join("\n"),
  );
}

export async function generateEphemeralP256(): Promise<{
  privateKey: CryptoKey;
  publicKeyRaw: Uint8Array<ArrayBuffer>;
  publicKeyB64Url: string;
}> {
  const kp = (await crypto.subtle.generateKey(
    { name: "ECDH", namedCurve: "P-256" },
    true,
    ["deriveBits"],
  )) as CryptoKeyPair;
  const publicKeyRaw = new Uint8Array(await crypto.subtle.exportKey("raw", kp.publicKey));
  return {
    privateKey: kp.privateKey,
    publicKeyRaw,
    publicKeyB64Url: b64urlEncode(publicKeyRaw),
  };
}

export async function deriveWebE2EEKeys(
  myEphPriv: CryptoKey,
  peerEphPubRaw: Uint8Array<ArrayBuffer>,
  clientNonce: Uint8Array<ArrayBuffer>,
  serverNonce: Uint8Array<ArrayBuffer>,
): Promise<{ c2sKey: CryptoKey; s2cKey: CryptoKey }> {
  const peerPub = await crypto.subtle.importKey(
    "raw",
    peerEphPubRaw,
    { name: "ECDH", namedCurve: "P-256" },
    false,
    [],
  );
  const sharedBits = await crypto.subtle.deriveBits(
    { name: "ECDH", public: peerPub },
    myEphPriv,
    256,
  );
  const hkdfBase = await crypto.subtle.importKey("raw", sharedBits, "HKDF", false, ["deriveKey"]);
  const salt = await sha256(concatBytes(utf8Bytes("lever-web-e2ee-salt-v1\n"), clientNonce, serverNonce));

  const [c2sKey, s2cKey] = await Promise.all([
    crypto.subtle.deriveKey(
      { name: "HKDF", hash: "SHA-256", salt, info: utf8Bytes("lever-web-e2ee-c2s-v1") },
      hkdfBase,
      { name: "AES-GCM", length: 256 },
      false,
      ["encrypt", "decrypt"],
    ),
    crypto.subtle.deriveKey(
      { name: "HKDF", hash: "SHA-256", salt, info: utf8Bytes("lever-web-e2ee-s2c-v1") },
      hkdfBase,
      { name: "AES-GCM", length: 256 },
      false,
      ["encrypt", "decrypt"],
    ),
  ]);
  return { c2sKey, s2cKey };
}

function encodeSeqBE(seq: number): Uint8Array<ArrayBuffer> {
  const buf = new Uint8Array(new ArrayBuffer(8));
  const view = new DataView(buf.buffer);
  view.setBigUint64(0, BigInt(seq), false);
  return buf;
}

export async function sealWebE2EEPayload(
  key: CryptoKey,
  seq: number,
  plaintext: Uint8Array<ArrayBuffer>,
): Promise<Uint8Array<ArrayBuffer>> {
  const aad = encodeSeqBE(seq);
  const iv = new Uint8Array(new ArrayBuffer(12));
  iv.set(aad, 4);
  const ciphertext = new Uint8Array(
    await crypto.subtle.encrypt({ name: "AES-GCM", iv, additionalData: aad, tagLength: 128 }, key, plaintext),
  );
  return concatBytes(aad, ciphertext);
}

export async function openWebE2EEPayload(
  key: CryptoKey,
  expectedSeq: number,
  frame: Uint8Array<ArrayBuffer>,
): Promise<Uint8Array<ArrayBuffer>> {
  if (frame.byteLength < 8 + 16) {
    throw new Error("encrypted frame too short");
  }
  const expectedAAD = encodeSeqBE(expectedSeq);
  const actualAAD = frame.slice(0, 8);
  if (!bytesEqual(actualAAD, expectedAAD)) {
    throw new Error(`web-e2ee sequence mismatch (expected ${expectedSeq})`);
  }
  const iv = new Uint8Array(new ArrayBuffer(12));
  iv.set(expectedAAD, 4);
  const ciphertext = frame.slice(8);
  const plain = await crypto.subtle.decrypt(
    { name: "AES-GCM", iv, additionalData: expectedAAD, tagLength: 128 },
    key,
    ciphertext,
  );
  return new Uint8Array(plain);
}

export function encodeWireFrame(payload: Uint8Array): Uint8Array<ArrayBuffer> {
  const out = new Uint8Array(new ArrayBuffer(4 + payload.byteLength));
  new DataView(out.buffer).setUint32(0, payload.byteLength, false);
  out.set(payload, 4);
  return out;
}

export class WireFrameDecoder {
  private buf: Uint8Array<ArrayBuffer> = new Uint8Array(new ArrayBuffer(0));
  private readonly maxBytes: number;

  constructor(maxBytes = 24 * 1024 * 1024) {
    this.maxBytes = maxBytes;
  }

  push(chunk: Uint8Array): Uint8Array<ArrayBuffer>[] {
    if (chunk.byteLength > 0) {
      this.buf = concatBytes(this.buf, chunk);
    }
    const frames: Uint8Array<ArrayBuffer>[] = [];
    while (this.buf.byteLength >= 4) {
      const len = new DataView(this.buf.buffer, this.buf.byteOffset, 4).getUint32(0, false);
      if (len === 0 || len > this.maxBytes) {
        throw new Error(`invalid wire frame length ${len}`);
      }
      if (this.buf.byteLength < 4 + len) break;
      const frame = this.buf.slice(4, 4 + len);
      this.buf = this.buf.slice(4 + len);
      frames.push(frame);
    }
    return frames;
  }
}
