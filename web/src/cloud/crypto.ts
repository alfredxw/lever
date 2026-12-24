/**
 * Pure WebCrypto primitives for Lever Cloud & `web-e2ee` v2 Zero-Knowledge Blind Relay.
 * Wire-compatible with Go `internal/remote/web_e2ee.go`, `internal/cloudclient`,
 * and Apple CryptoKit `WebE2EERelayPrefetcher`.
 */

const textEncoder = new TextEncoder();
const textDecoder = new TextDecoder();

export function utf8Bytes(str: string): Uint8Array<ArrayBuffer> {
  return textEncoder.encode(str) as Uint8Array<ArrayBuffer>;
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

/**
 * Derives the 8-character human-verifiable safety code ("XXXX · XXXX") bound
 * to a device's ID and 32-byte Ed25519 public key. Wire-identical to Go
 * `cloudclient.DeviceSafetyCode` and Swift `CloudAccountProfileHelper.deviceSafetyCode`.
 */
export async function deviceSafetyCode(
  deviceId: string,
  publicKey?: Uint8Array | string | null,
): Promise<string> {
  const id = deviceId.trim();
  if (!id || !publicKey) return "";
  let pub: Uint8Array;
  try {
    pub = typeof publicKey === "string" ? b64Decode(publicKey) : publicKey;
  } catch {
    return "";
  }
  if (pub.byteLength !== 32) return "";
  const input = concatBytes(utf8Bytes(`lever-safety-code-v1\n${id}\n`), pub);
  const sum = await sha256(input);
  const hex = Array.from(sum.subarray(0, 4))
    .map((b) => b.toString(16).padStart(2, "0").toUpperCase())
    .join("");
  return `${hex.slice(0, 4)} · ${hex.slice(4, 8)}`;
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
  privateKey: CryptoKey;
  publicKey: CryptoKey;
}

export interface SerializedBrowserIdentity {
  deviceId: string;
  publicKeyB64: string;
  // Legacy localStorage field; read once for seamless upgrade to IndexedDB and
  // stripped immediately on save.
  pkcs8B64?: string;
}

interface StoredBrowserIdentityRecord {
  deviceId: string;
  publicKeyRaw: Uint8Array;
  privateKey: CryptoKey;
  publicKey: CryptoKey;
}

const IDENTITY_KEY_DB = "lever-cloud-identity-v1";
const IDENTITY_KEY_STORE = "identities";

// Optional override for unit tests where global indexedDB is absent.
export interface BrowserIdentityKeyStore {
  get(deviceId: string): Promise<StoredBrowserIdentityRecord | null>;
  put(record: StoredBrowserIdentityRecord): Promise<boolean>;
  delete(deviceId: string): Promise<void>;
}

let customIdentityKeyStore: BrowserIdentityKeyStore | null = null;

export function setBrowserIdentityKeyStoreForTest(
  store: BrowserIdentityKeyStore | null,
): void {
  customIdentityKeyStore = store;
}

function openIdentityDB(): Promise<IDBDatabase | null> {
  if (typeof indexedDB === "undefined") return Promise.resolve(null);
  return new Promise((resolve) => {
    try {
      const req = indexedDB.open(IDENTITY_KEY_DB, 1);
      req.onupgradeneeded = () => {
        const db = req.result;
        if (!db.objectStoreNames.contains(IDENTITY_KEY_STORE)) {
          db.createObjectStore(IDENTITY_KEY_STORE);
        }
      };
      req.onerror = () => resolve(null);
      req.onsuccess = () => resolve(req.result);
    } catch {
      resolve(null);
    }
  });
}

async function readIdentityRecord(
  deviceId: string,
): Promise<StoredBrowserIdentityRecord | null> {
  if (customIdentityKeyStore) {
    return customIdentityKeyStore.get(deviceId);
  }
  const db = await openIdentityDB();
  if (!db) return null;
  try {
    return await new Promise<StoredBrowserIdentityRecord | null>((resolve) => {
      const tx = db.transaction(IDENTITY_KEY_STORE, "readonly");
      const req = tx.objectStore(IDENTITY_KEY_STORE).get(deviceId);
      req.onsuccess = () => {
        const val = req.result as Partial<StoredBrowserIdentityRecord> | undefined;
        if (
          val &&
          val.deviceId === deviceId &&
          val.publicKeyRaw instanceof Uint8Array &&
          val.publicKeyRaw.byteLength === 32 &&
          val.privateKey &&
          val.publicKey
        ) {
          resolve(val as StoredBrowserIdentityRecord);
          return;
        }
        resolve(null);
      };
      req.onerror = () => resolve(null);
    });
  } catch {
    return null;
  } finally {
    db.close();
  }
}

export async function persistBrowserIdentity(
  id: BrowserEd25519Identity,
): Promise<boolean> {
  const record: StoredBrowserIdentityRecord = {
    deviceId: id.deviceId,
    publicKeyRaw: new Uint8Array(id.publicKeyRaw),
    privateKey: id.privateKey,
    publicKey: id.publicKey,
  };
  if (customIdentityKeyStore) {
    return customIdentityKeyStore.put(record);
  }
  const db = await openIdentityDB();
  if (!db) return false;
  try {
    return await new Promise<boolean>((resolve) => {
      const tx = db.transaction(IDENTITY_KEY_STORE, "readwrite");
      tx.objectStore(IDENTITY_KEY_STORE).put(record, id.deviceId);
      tx.oncomplete = () => resolve(true);
      tx.onerror = () => resolve(false);
      tx.onabort = () => resolve(false);
    });
  } catch {
    return false;
  } finally {
    db.close();
  }
}

export async function deletePersistedBrowserIdentity(
  deviceId?: string,
): Promise<void> {
  if (!deviceId) return;
  if (customIdentityKeyStore) {
    await customIdentityKeyStore.delete(deviceId);
    return;
  }
  const db = await openIdentityDB();
  if (!db) return;
  try {
    await new Promise<void>((resolve) => {
      const tx = db.transaction(IDENTITY_KEY_STORE, "readwrite");
      tx.objectStore(IDENTITY_KEY_STORE).delete(deviceId);
      tx.oncomplete = () => resolve();
      tx.onerror = () => resolve();
      tx.onabort = () => resolve();
    });
  } catch {
    /* best-effort cleanup */
  } finally {
    db.close();
  }
}

export async function generateBrowserIdentity(deviceId?: string): Promise<BrowserEd25519Identity> {
  const kp = (await crypto.subtle.generateKey(
    { name: "Ed25519" },
    false,
    ["sign", "verify"],
  )) as CryptoKeyPair;
  const pubRaw = new Uint8Array(await crypto.subtle.exportKey("raw", kp.publicKey));
  return {
    deviceId: deviceId || crypto.randomUUID(),
    publicKeyRaw: pubRaw,
    publicKeyB64: b64Encode(pubRaw),
    publicKeyB64Url: b64urlEncode(pubRaw),
    privateKey: kp.privateKey,
    publicKey: kp.publicKey,
  };
}

export async function restoreBrowserIdentity(saved: SerializedBrowserIdentity): Promise<BrowserEd25519Identity> {
  const pubRaw = b64Decode(saved.publicKeyB64);
  const stored = await readIdentityRecord(saved.deviceId);
  if (stored) {
    const storedPubB64 = b64Encode(stored.publicKeyRaw);
    if (storedPubB64 === saved.publicKeyB64) {
      const copy = new Uint8Array(new ArrayBuffer(stored.publicKeyRaw.byteLength));
      copy.set(stored.publicKeyRaw);
      return {
        deviceId: saved.deviceId,
        publicKeyRaw: copy,
        publicKeyB64: saved.publicKeyB64,
        publicKeyB64Url: b64urlEncode(copy),
        privateKey: stored.privateKey,
        publicKey: stored.publicKey,
      };
    }
  }
  // One-time seamless migration from legacy localStorage PKCS#8 private key
  // into non-extractable IndexedDB CryptoKey storage.
  if (saved.pkcs8B64) {
    const pkcs8 = b64Decode(saved.pkcs8B64);
    const [privateKey, publicKey] = await Promise.all([
      crypto.subtle.importKey("pkcs8", pkcs8, { name: "Ed25519" }, false, ["sign"]),
      crypto.subtle.importKey("raw", pubRaw, { name: "Ed25519" }, true, ["verify"]),
    ]);
    pkcs8.fill(0);
    const migrated: BrowserEd25519Identity = {
      deviceId: saved.deviceId,
      publicKeyRaw: pubRaw,
      publicKeyB64: saved.publicKeyB64,
      publicKeyB64Url: b64urlEncode(pubRaw),
      privateKey,
      publicKey,
    };
    await persistBrowserIdentity(migrated);
    return migrated;
  }
  throw new Error("Persisted browser identity key not found in IndexedDB");
}

export function serializeBrowserIdentity(id: BrowserEd25519Identity): SerializedBrowserIdentity {
  return {
    deviceId: id.deviceId,
    publicKeyB64: id.publicKeyB64,
  };
}

export async function signEd25519(
  privateKey: CryptoKey,
  message: Uint8Array<ArrayBuffer>,
): Promise<Uint8Array<ArrayBuffer>> {
  const sig = await crypto.subtle.sign({ name: "Ed25519" }, privateKey, message);
  return new Uint8Array(sig);
}

const MAX_ED25519_VERIFY_KEY_CACHE = 256;
const ed25519VerifyKeyCache = new Map<string, Promise<CryptoKey>>();

function getEd25519VerifyKey(publicKeyRaw: Uint8Array<ArrayBuffer>): Promise<CryptoKey> {
  const cacheKey = b64Encode(publicKeyRaw);
  const cached = ed25519VerifyKeyCache.get(cacheKey);
  if (cached) {
    ed25519VerifyKeyCache.delete(cacheKey);
    ed25519VerifyKeyCache.set(cacheKey, cached);
    return cached;
  }
  const promise = crypto.subtle
    .importKey("raw", publicKeyRaw, { name: "Ed25519" }, false, ["verify"])
    .catch((err) => {
      if (ed25519VerifyKeyCache.get(cacheKey) === promise) {
        ed25519VerifyKeyCache.delete(cacheKey);
      }
      throw err;
    });
  if (ed25519VerifyKeyCache.size >= MAX_ED25519_VERIFY_KEY_CACHE) {
    const oldest = ed25519VerifyKeyCache.keys().next().value;
    if (oldest !== undefined) ed25519VerifyKeyCache.delete(oldest);
  }
  ed25519VerifyKeyCache.set(cacheKey, promise);
  return promise;
}

export async function verifyEd25519(
  publicKeyRaw: Uint8Array<ArrayBuffer>,
  message: Uint8Array<ArrayBuffer>,
  signature: Uint8Array<ArrayBuffer>,
): Promise<boolean> {
  if (publicKeyRaw.byteLength !== 32 || signature.byteLength !== 64) return false;
  try {
    const key = await getEd25519VerifyKey(publicKeyRaw);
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
  platform?: string;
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
  if (pinnedRootPub && pinnedRootPub.byteLength > 0 && pinnedRootPub.byteLength !== 32) {
    return new Map<string, T>();
  }
  const hasPinnedRoot = Boolean(pinnedRootPub && pinnedRootPub.byteLength === 32);
  const byId = new Map<string, { dev: T; pub: Uint8Array<ArrayBuffer> }>();
  let rootCount = 0;
  for (const dev of devices) {
    if (dev.revokedAt) continue;
    try {
      const pub = b64Decode(dev.publicKey);
      if (pub.byteLength === 32) {
        byId.set(dev.id, { dev, pub });
        if (dev.isRoot) rootCount++;
      }
    } catch {
      /* skip malformed key */
    }
  }
  if (!hasPinnedRoot && rootCount !== 1) {
    return new Map<string, T>();
  }

  // Verify every device's single parent endorsement edge at most once, in parallel,
  // then walk chains up to depth 16 to confirm cycle-free anchorage on pinnedRootPub.
  const validEdge = new Map<string, string>();
  const edgeChecks: Array<Promise<void>> = [];

  for (const [id, entry] of byId.entries()) {
    const { dev, pub } = entry;
    if (dev.isRoot) continue;
    if (!dev.endorsedBy || !dev.endorsementSig) continue;
    let expUnix = 0;
    if (dev.endorsementExp) {
      const expMs = Date.parse(dev.endorsementExp);
      if (!Number.isFinite(expMs) || expMs <= nowMs) continue;
      expUnix = Math.floor(expMs / 1000);
    }
    const parent = byId.get(dev.endorsedBy);
    if (
      !parent ||
      parent.dev.platform === "web" ||
      parent.dev.platform === "web_ephemeral"
    ) {
      continue;
    }
    let sig: Uint8Array<ArrayBuffer>;
    try {
      sig = b64Decode(dev.endorsementSig);
    } catch {
      continue;
    }
    const msg = endorsementMessage(accountId, dev.id, b64urlEncode(pub), dev.role, expUnix);
    edgeChecks.push(
      verifyEd25519(parent.pub, msg, sig).then((ok) => {
        if (ok) validEdge.set(id, parent.dev.id);
      }),
    );
  }

  if (edgeChecks.length > 0) {
    await Promise.all(edgeChecks);
  }

  const verified = new Map<string, T>();
  for (const [id, entry] of byId.entries()) {
    let curId = id;
    const visited = new Set<string>();
    let anchored = false;
    for (let depth = 0; depth < 16; depth++) {
      if (visited.has(curId)) break;
      visited.add(curId);
      const cur = byId.get(curId);
      if (!cur) break;
      if (cur.dev.isRoot) {
        anchored =
          pinnedRootPub && pinnedRootPub.byteLength === 32
            ? bytesEqual(cur.pub, pinnedRootPub)
            : true;
        break;
      }
      const nextId = validEdge.get(curId);
      if (!nextId) break;
      curId = nextId;
    }
    if (anchored) {
      verified.set(id, entry.dev);
    }
  }
  return verified;
}

// --- `web-e2ee` v2 Full-Transcript Handshake, HKDF-SHA256, AES-256-GCM & Binary Mux Framing ---

export const WEB_E2EE_PROTOCOL_VERSION = 2;
export const WEB_E2EE_MAX_FRAME_BYTES = 16 * 1024 * 1024;
export const WEB_E2EE_CHUNK_BYTES = 64 * 1024;

export const WEB_E2EE_DOMAIN = "lever-web-e2ee-v2";
export const WEB_E2EE_INFO_C2S = "lever-web-e2ee-c2s-v2";
export const WEB_E2EE_INFO_S2C = "lever-web-e2ee-s2c-v2";

export const WEB_E2EE_GOAWAY_SHUTDOWN = 1001;
export const WEB_E2EE_GOAWAY_REVOKED = 4401;
export const WEB_E2EE_GOAWAY_POLICY_DENIED = 4403;
export const WEB_E2EE_GOAWAY_SLOW_CLIENT = 4408;

export const WEB_E2EE_FRAME_PING = 0x01;
export const WEB_E2EE_FRAME_PONG = 0x02;
export const WEB_E2EE_FRAME_GOAWAY = 0x03;
export const WEB_E2EE_FRAME_REQ_HEAD = 0x10;
export const WEB_E2EE_FRAME_REQ_BODY = 0x11;
export const WEB_E2EE_FRAME_RES_HEAD = 0x12;
export const WEB_E2EE_FRAME_RES_BODY = 0x13;
export const WEB_E2EE_FRAME_STREAM_RST = 0x14;
export const WEB_E2EE_FRAME_WS_OPEN = 0x20;
export const WEB_E2EE_FRAME_WS_OPEN_OK = 0x21;
export const WEB_E2EE_FRAME_WS_FRAME = 0x22;
export const WEB_E2EE_FRAME_WS_CLOSE = 0x23;

export const WEB_E2EE_FLAG_FIN = 0x01;
export const WEB_E2EE_FLAG_WS_TEXT = 0x01;
export const WEB_E2EE_FLAG_WS_BINARY = 0x02;

export interface WebE2EEClientTranscriptInput {
  authMode: string;
  hostId: string;
  clientEphemeralPub: string;
  clientNonce: string;
  accountId?: string;
  deviceId?: string;
  publicKey?: string;
  grant?: string;
  code?: string;
  timestamp?: number;
}

function encodeTranscriptField(value: string): Uint8Array<ArrayBuffer> {
  const bytes = utf8Bytes(value);
  const out = new Uint8Array(new ArrayBuffer(4 + bytes.byteLength));
  new DataView(out.buffer).setUint32(0, bytes.byteLength, false);
  out.set(bytes, 4);
  return out;
}

export function buildWebE2EEClientTranscript(input: WebE2EEClientTranscriptInput): Uint8Array<ArrayBuffer> {
  const ts = input.timestamp ? String(input.timestamp) : "";
  return concatBytes(
    encodeTranscriptField(WEB_E2EE_DOMAIN),
    encodeTranscriptField("client"),
    encodeTranscriptField(input.authMode),
    encodeTranscriptField(input.hostId),
    encodeTranscriptField(input.clientEphemeralPub),
    encodeTranscriptField(input.clientNonce),
    encodeTranscriptField(input.accountId ?? ""),
    encodeTranscriptField(input.deviceId ?? ""),
    encodeTranscriptField(input.publicKey ?? ""),
    encodeTranscriptField(input.grant ?? ""),
    encodeTranscriptField(input.code ?? ""),
    encodeTranscriptField(ts),
  );
}

export function buildWebE2EEFullTranscript(
  clientTranscript: Uint8Array,
  spaceId: string,
  hostEphemeralPub: string,
  serverNonce: string,
): Uint8Array<ArrayBuffer> {
  return concatBytes(
    clientTranscript,
    encodeTranscriptField("server"),
    encodeTranscriptField(spaceId),
    encodeTranscriptField(hostEphemeralPub),
    encodeTranscriptField(serverNonce),
  );
}

export interface WebE2EEClientAuthTranscriptInput {
  deviceId: string;
  publicKey: string;
  code: string;
}

export function buildWebE2EEClientAuthTranscript(
  fullTranscript: Uint8Array,
  input: WebE2EEClientAuthTranscriptInput,
): Uint8Array<ArrayBuffer> {
  return concatBytes(
    fullTranscript,
    encodeTranscriptField("client_auth"),
    encodeTranscriptField(input.deviceId),
    encodeTranscriptField(input.publicKey),
    encodeTranscriptField(input.code),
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

const WEB_E2EE_INFO_C2S_BYTES = utf8Bytes(WEB_E2EE_INFO_C2S);
const WEB_E2EE_INFO_S2C_BYTES = utf8Bytes(WEB_E2EE_INFO_S2C);

export async function deriveWebE2EEKeys(
  myEphPriv: CryptoKey,
  peerEphPubRaw: Uint8Array<ArrayBuffer>,
  fullTranscript: Uint8Array<ArrayBuffer>,
): Promise<{ c2sKey: CryptoKey; s2cKey: CryptoKey }> {
  const saltPromise = sha256(fullTranscript);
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
  const [hkdfBase, salt] = await Promise.all([
    crypto.subtle.importKey("raw", sharedBits, "HKDF", false, ["deriveKey"]),
    saltPromise,
  ]);

  const [c2sKey, s2cKey] = await Promise.all([
    crypto.subtle.deriveKey(
      { name: "HKDF", hash: "SHA-256", salt, info: WEB_E2EE_INFO_C2S_BYTES },
      hkdfBase,
      { name: "AES-GCM", length: 256 },
      false,
      ["encrypt", "decrypt"],
    ),
    crypto.subtle.deriveKey(
      { name: "HKDF", hash: "SHA-256", salt, info: WEB_E2EE_INFO_S2C_BYTES },
      hkdfBase,
      { name: "AES-GCM", length: 256 },
      false,
      ["encrypt", "decrypt"],
    ),
  ]);
  return { c2sKey, s2cKey };
}

export interface WebE2EEMuxFrame {
  type: number;
  flags: number;
  streamId: number;
  payload: Uint8Array<ArrayBuffer>;
}

export function encodeWebE2EEMuxFrame(
  type: number,
  flags: number,
  streamId: number,
  payload?: Uint8Array,
): Uint8Array<ArrayBuffer> {
  const bodyLen = payload?.byteLength ?? 0;
  const out = new Uint8Array(new ArrayBuffer(6 + bodyLen));
  out[0] = type & 0xff;
  out[1] = flags & 0xff;
  new DataView(out.buffer).setUint32(2, streamId >>> 0, false);
  if (payload && bodyLen > 0) {
    out.set(payload, 6);
  }
  return out;
}

export function decodeWebE2EEMuxFrame(plain: Uint8Array<ArrayBuffer>): WebE2EEMuxFrame {
  if (plain.byteLength < 6) {
    throw new Error("web-e2ee mux frame too short");
  }
  const view = new DataView(plain.buffer, plain.byteOffset, 6);
  return {
    type: plain[0],
    flags: plain[1],
    streamId: view.getUint32(2, false),
    payload: plain.subarray(6),
  };
}

export function encodeWebE2EEWSClose(code = 1000, reason = ""): Uint8Array<ArrayBuffer> {
  const safeCode = code >= 1000 ? code : 1000;
  const reasonBytes = utf8Bytes(reason.slice(0, 123));
  const out = new Uint8Array(new ArrayBuffer(2 + reasonBytes.byteLength));
  new DataView(out.buffer).setUint16(0, safeCode, false);
  out.set(reasonBytes, 2);
  return out;
}

export function decodeWebE2EEWSClose(payload: Uint8Array): { code: number; reason: string } {
  if (payload.byteLength < 2) {
    return { code: 1000, reason: "" };
  }
  const code = new DataView(payload.buffer, payload.byteOffset, 2).getUint16(0, false);
  const reason = textDecoder.decode(payload.subarray(2));
  return { code, reason };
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
  const out = new Uint8Array(new ArrayBuffer(8 + ciphertext.byteLength));
  out.set(aad, 0);
  out.set(ciphertext, 8);
  return out;
}

/**
 * Encrypts plaintext and emits a single wire-ready `[4B len][8B seq][ciphertext+tag]`
 * buffer without intermediate copies.
 */
export async function sealWebE2EEWireFrame(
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
  const frameLen = 8 + ciphertext.byteLength;
  const out = new Uint8Array(new ArrayBuffer(4 + frameLen));
  new DataView(out.buffer).setUint32(0, frameLen, false);
  out.set(aad, 4);
  out.set(ciphertext, 12);
  return out;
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
  const actualAAD = frame.subarray(0, 8);
  if (!bytesEqual(actualAAD, expectedAAD)) {
    throw new Error(`web-e2ee sequence mismatch (expected ${expectedSeq})`);
  }
  const iv = new Uint8Array(new ArrayBuffer(12));
  iv.set(expectedAAD, 4);
  const ciphertext = frame.subarray(8);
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

/**
 * O(N) streaming 4-byte length-prefixed frame decoder using a chunk queue with
 * read cursor, eliminating O(N^2) re-allocation on fragmented or coalesced
 * WebSocket messages.
 */
export class WireFrameDecoder {
  private chunks: Uint8Array<ArrayBuffer>[] = [];
  private headIdx = 0;
  private headOff = 0;
  private buffered = 0;
  private readonly maxBytes: number;

  constructor(maxBytes = WEB_E2EE_MAX_FRAME_BYTES) {
    this.maxBytes = maxBytes;
  }

  private peekUint32(): number {
    const first = this.chunks[this.headIdx];
    const avail = first.byteLength - this.headOff;
    if (avail >= 4) {
      return new DataView(first.buffer, first.byteOffset + this.headOff, 4).getUint32(0, false);
    }
    let val = 0;
    let idx = this.headIdx;
    let off = this.headOff;
    for (let i = 0; i < 4; i++) {
      while (off >= this.chunks[idx].byteLength) {
        idx++;
        off = 0;
      }
      val = ((val << 8) | this.chunks[idx][off]) >>> 0;
      off++;
    }
    return val;
  }

  private advance(n: number): void {
    this.buffered -= n;
    let remain = n;
    while (remain > 0) {
      const cur = this.chunks[this.headIdx];
      const avail = cur.byteLength - this.headOff;
      if (remain < avail) {
        this.headOff += remain;
        return;
      }
      remain -= avail;
      this.headIdx++;
      this.headOff = 0;
    }
    if (this.headIdx >= this.chunks.length) {
      this.chunks.length = 0;
      this.headIdx = 0;
      this.headOff = 0;
    } else if (this.headIdx >= 32 && this.headIdx * 2 >= this.chunks.length) {
      this.chunks = this.chunks.slice(this.headIdx);
      this.headIdx = 0;
    }
  }

  private readBytes(n: number): Uint8Array<ArrayBuffer> {
    const cur = this.chunks[this.headIdx];
    const avail = cur.byteLength - this.headOff;
    if (avail >= n) {
      const view = cur.subarray(this.headOff, this.headOff + n);
      this.advance(n);
      return view;
    }
    const out = new Uint8Array(new ArrayBuffer(n));
    let written = 0;
    while (written < n) {
      const c = this.chunks[this.headIdx];
      const take = Math.min(n - written, c.byteLength - this.headOff);
      out.set(c.subarray(this.headOff, this.headOff + take), written);
      written += take;
      this.advance(take);
    }
    return out;
  }

  push(chunk: Uint8Array<ArrayBuffer>): Uint8Array<ArrayBuffer>[] {
    if (chunk.byteLength === 0) return [];
    // Zero-copy fast path when a single WebSocket message holds exactly one frame.
    if (this.buffered === 0 && chunk.byteLength >= 4) {
      const len = new DataView(chunk.buffer, chunk.byteOffset, 4).getUint32(0, false);
      if (len === 0 || len > this.maxBytes) {
        throw new Error(`invalid wire frame length ${len}`);
      }
      if (chunk.byteLength === 4 + len) {
        return [chunk.subarray(4, 4 + len)];
      }
    }
    this.chunks.push(chunk);
    this.buffered += chunk.byteLength;
    const frames: Uint8Array<ArrayBuffer>[] = [];
    while (this.buffered >= 4) {
      const len = this.peekUint32();
      if (len === 0 || len > this.maxBytes) {
        throw new Error(`invalid wire frame length ${len}`);
      }
      if (this.buffered < 4 + len) break;
      this.advance(4);
      frames.push(this.readBytes(len));
    }
    return frames;
  }
}
