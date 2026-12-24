import test from "node:test";
import assert from "node:assert/strict";
import {
  b64Encode,
  b64urlDecode,
  b64urlEncode,
  buildWebE2EEClientAuthTranscript,
  buildWebE2EEClientTranscript,
  buildWebE2EEFullTranscript,
  decodeWebE2EEMuxFrame,
  decodeWebE2EEWSClose,
  deriveWebE2EEKeys,
  encodeWebE2EEMuxFrame,
  encodeWebE2EEWSClose,
  encodeWireFrame,
  endorsementMessage,
  deletePersistedBrowserIdentity,
  generateBrowserIdentity,
  generateEphemeralP256,
  openWebE2EEPayload,
  persistBrowserIdentity,
  restoreBrowserIdentity,
  sealWebE2EEPayload,
  sealWebE2EEWireFrame,
  serializeBrowserIdentity,
  setBrowserIdentityKeyStoreForTest,
  signEd25519,
  utf8Bytes,
  verifyEd25519,
  verifyEndorsementChain,
  WEB_E2EE_FLAG_FIN,
  WEB_E2EE_FRAME_REQ_HEAD,
  WEB_E2EE_FRAME_RES_BODY,
  WEB_E2EE_FRAME_RES_HEAD,
  WireFrameDecoder,
} from "../src/cloud/crypto.ts";
import { TerminalE2EEError, WebE2EEHostSession } from "../src/cloud/webE2EESession.ts";

test("Browser Ed25519 identity round-trip, non-extractability, and legacy PKCS#8 migration", async () => {
  const backing = new Map<string, { deviceId: string; publicKeyRaw: Uint8Array; privateKey: CryptoKey; publicKey: CryptoKey }>();
  setBrowserIdentityKeyStoreForTest({
    async get(deviceId) {
      return backing.get(deviceId) ?? null;
    },
    async put(record) {
      backing.set(record.deviceId, record);
      return true;
    },
    async delete(deviceId) {
      backing.delete(deviceId);
    },
  });
  try {
    const id = await generateBrowserIdentity();
    assert.equal(id.publicKeyRaw.byteLength, 32);
    assert.equal(id.privateKey.extractable, false);

    const serialized = serializeBrowserIdentity(id);
    assert.equal(serialized.pkcs8B64, undefined);
    assert.equal(await persistBrowserIdentity(id), true);

    const restored = await restoreBrowserIdentity(serialized);
    assert.equal(restored.deviceId, id.deviceId);
    assert.equal(restored.publicKeyB64, id.publicKeyB64);
    assert.equal(restored.privateKey.extractable, false);

    const msg = utf8Bytes("lever-web-e2ee-test-payload");
    const sig = await signEd25519(restored.privateKey, msg);
    assert.equal(sig.byteLength, 64);
    assert.equal(await verifyEd25519(id.publicKeyRaw, msg, sig), true);
    assert.equal(await verifyEd25519(id.publicKeyRaw, utf8Bytes("tampered"), sig), false);

    // Legacy localStorage PKCS#8 entry migrates seamlessly into non-extractable store.
    const legacyKp = (await crypto.subtle.generateKey(
      { name: "Ed25519" },
      true,
      ["sign", "verify"],
    )) as CryptoKeyPair;
    const legacyPub = new Uint8Array(await crypto.subtle.exportKey("raw", legacyKp.publicKey));
    const legacyPkcs8 = new Uint8Array(await crypto.subtle.exportKey("pkcs8", legacyKp.privateKey));
    const migrated = await restoreBrowserIdentity({
      deviceId: "legacy-dev-1",
      publicKeyB64: b64Encode(legacyPub),
      pkcs8B64: b64Encode(legacyPkcs8),
    });
    assert.equal(migrated.privateKey.extractable, false);
    assert.equal(backing.has("legacy-dev-1"), true);
    const legacySig = await signEd25519(migrated.privateKey, msg);
    assert.equal(await verifyEd25519(legacyPub, msg, legacySig), true);

    await deletePersistedBrowserIdentity(id.deviceId);
    assert.equal(backing.has(id.deviceId), false);
  } finally {
    setBrowserIdentityKeyStoreForTest(null);
  }
});

test("Local Ed25519 endorsement chain verification enforces root pinning and 7d expiry", async () => {
  const accountId = "acc-001";
  const root = await generateBrowserIdentity("dev-root");
  const host = await generateBrowserIdentity("dev-host");
  const browser = await generateBrowserIdentity("dev-web");
  const rogue = await generateBrowserIdentity("dev-rogue");

  const nowMs = Date.now();
  const expUnix = Math.floor(nowMs / 1000) + 7 * 24 * 3600;
  const expiredUnix = Math.floor(nowMs / 1000) - 60;

  const hostSig = await signEd25519(
    root.privateKey,
    endorsementMessage(accountId, host.deviceId, host.publicKeyB64Url, "workstation", 0),
  );
  const webSig = await signEd25519(
    host.privateKey,
    endorsementMessage(accountId, browser.deviceId, browser.publicKeyB64Url, "controller", expUnix),
  );
  const expiredSig = await signEd25519(
    root.privateKey,
    endorsementMessage(accountId, rogue.deviceId, rogue.publicKeyB64Url, "controller", expiredUnix),
  );

  const devices = [
    { id: root.deviceId, role: "workstation", publicKey: root.publicKeyB64, isRoot: true },
    {
      id: host.deviceId,
      role: "workstation",
      publicKey: host.publicKeyB64,
      isRoot: false,
      endorsedBy: root.deviceId,
      endorsementSig: b64Encode(hostSig),
    },
    {
      id: browser.deviceId,
      role: "controller",
      publicKey: browser.publicKeyB64,
      isRoot: false,
      endorsedBy: host.deviceId,
      endorsementSig: b64Encode(webSig),
      endorsementExp: new Date(expUnix * 1000).toISOString(),
    },
    {
      id: rogue.deviceId,
      role: "controller",
      publicKey: rogue.publicKeyB64,
      isRoot: false,
      endorsedBy: root.deviceId,
      endorsementSig: b64Encode(expiredSig),
      endorsementExp: new Date(expiredUnix * 1000).toISOString(),
    },
  ];

  const verified = await verifyEndorsementChain(accountId, devices, root.publicKeyRaw, nowMs);
  assert.equal(verified.has(root.deviceId), true);
  assert.equal(verified.has(host.deviceId), true);
  assert.equal(verified.has(browser.deviceId), true);
  assert.equal(verified.has(rogue.deviceId), false, "expired endorsement must be rejected");

  // Swapped root key must fail when pinnedRootPub is enforced.
  const wrongPinVerified = await verifyEndorsementChain(accountId, devices, rogue.publicKeyRaw, nowMs);
  assert.equal(wrongPinVerified.size, 0);

  // Unpinned verification succeeds when there is exactly one active isRoot anchor.
  const unpinnedSingle = await verifyEndorsementChain(accountId, devices, null, nowMs);
  assert.equal(unpinnedSingle.has(root.deviceId), true);
  assert.equal(unpinnedSingle.has(host.deviceId), true);
  assert.equal(unpinnedSingle.has(browser.deviceId), true);
  assert.equal(unpinnedSingle.has(rogue.deviceId), false);

  // Unpinned verification MUST reject multi-root injection (2 active isRoot devices).
  const injectedRoot = await generateBrowserIdentity("dev-rogue-root");
  const multiRootDevices = [
    ...devices,
    { id: injectedRoot.deviceId, role: "workstation", publicKey: injectedRoot.publicKeyB64, isRoot: true },
  ];
  const unpinnedMulti = await verifyEndorsementChain(accountId, multiRootDevices, null, nowMs);
  assert.equal(unpinnedMulti.size, 0, "unpinned verification must reject multiple isRoot devices");

  // Unpinned verification MUST reject 0 active roots.
  const noRootDevices = devices.filter((d) => !d.isRoot);
  const unpinnedZero = await verifyEndorsementChain(accountId, noRootDevices, null, nowMs);
  assert.equal(unpinnedZero.size, 0, "unpinned verification must reject zero roots");

  // Malformed non-empty pinnedRootPub must fail closed.
  const malformedPin = new Uint8Array(new ArrayBuffer(16));
  const malformedRes = await verifyEndorsementChain(accountId, devices, malformedPin, nowMs);
  assert.equal(malformedRes.size, 0, "malformed pinnedRootPub must fail closed");
});

test("web-e2ee v2 full-transcript ECDH P-256 + HKDF-SHA256 + AES-256-GCM & binary mux framing", async () => {
  const clientEph = await generateEphemeralP256();
  const hostEph = await generateEphemeralP256();
  assert.equal(clientEph.publicKeyRaw.byteLength, 65);
  assert.equal(hostEph.publicKeyRaw.byteLength, 65);

  const clientNonce = new Uint8Array(new ArrayBuffer(32));
  const serverNonce = new Uint8Array(new ArrayBuffer(32));
  crypto.getRandomValues(clientNonce);
  crypto.getRandomValues(serverNonce);

  const clientTranscript = buildWebE2EEClientTranscript({
    authMode: "grant",
    hostId: "host-01",
    clientEphemeralPub: clientEph.publicKeyB64Url,
    clientNonce: b64urlEncode(clientNonce),
    grant: "signed-grant-token",
  });
  const fullTranscript = buildWebE2EEFullTranscript(
    clientTranscript,
    "space-01",
    hostEph.publicKeyB64Url,
    b64urlEncode(serverNonce),
  );
  const tamperedTranscript = buildWebE2EEFullTranscript(
    clientTranscript,
    "space-02",
    hostEph.publicKeyB64Url,
    b64urlEncode(serverNonce),
  );

  const clientKeys = await deriveWebE2EEKeys(clientEph.privateKey, hostEph.publicKeyRaw, fullTranscript);
  const hostKeys = await deriveWebE2EEKeys(hostEph.privateKey, clientEph.publicKeyRaw, fullTranscript);
  const wrongSpaceKeys = await deriveWebE2EEKeys(hostEph.privateKey, clientEph.publicKeyRaw, tamperedTranscript);

  // Client -> Host (c2s) binary mux frame
  const reqPlain = encodeWebE2EEMuxFrame(
    WEB_E2EE_FRAME_REQ_HEAD,
    WEB_E2EE_FLAG_FIN,
    7,
    utf8Bytes(JSON.stringify({ method: "GET", path: "/peer/v1/overview" })),
  );
  const sealed1 = await sealWebE2EEPayload(clientKeys.c2sKey, 1, reqPlain);
  const opened1 = await openWebE2EEPayload(hostKeys.c2sKey, 1, sealed1);
  const decoded1 = decodeWebE2EEMuxFrame(opened1);
  assert.equal(decoded1.type, WEB_E2EE_FRAME_REQ_HEAD);
  assert.equal(decoded1.flags, WEB_E2EE_FLAG_FIN);
  assert.equal(decoded1.streamId, 7);

  // Full transcript mismatch (e.g. altered spaceId) must produce incompatible keys
  await assert.rejects(() => openWebE2EEPayload(wrongSpaceKeys.c2sKey, 1, sealed1));

  // Out-of-order / replayed seq rejected
  await assert.rejects(() => openWebE2EEPayload(hostKeys.c2sKey, 2, sealed1));

  // Single-alloc sealWebE2EEWireFrame + O(N) WireFrameDecoder (fast path, 1-byte split, and coalesced multi-frame batch)
  const decoder = new WireFrameDecoder();
  const batchWires: Uint8Array<ArrayBuffer>[] = [];
  for (let i = 1; i <= 20; i++) {
    const chunkPayload = new Uint8Array(new ArrayBuffer(64));
    chunkPayload.fill(i);
    const mux = encodeWebE2EEMuxFrame(WEB_E2EE_FRAME_RES_BODY, i === 20 ? WEB_E2EE_FLAG_FIN : 0, 7, chunkPayload);
    batchWires.push(await sealWebE2EEWireFrame(hostKeys.s2cKey, i, mux));
  }
  // Exact single-frame zero-copy fast path
  const fastDecoded = decoder.push(batchWires[0]);
  assert.equal(fastDecoded.length, 1);
  const openedFast = decodeWebE2EEMuxFrame(await openWebE2EEPayload(clientKeys.s2cKey, 1, fastDecoded[0]));
  assert.equal(openedFast.payload[0], 1);

  // Split 4-byte header across 1-byte pushes + coalesced multi-frame buffer
  const totalRest = batchWires.slice(1).reduce((sum, b) => sum + b.byteLength, 0);
  const coalesced = new Uint8Array(new ArrayBuffer(totalRest));
  let offset = 0;
  for (const w of batchWires.slice(1)) {
    coalesced.set(w, offset);
    offset += w.byteLength;
  }
  assert.deepEqual(decoder.push(coalesced.subarray(0, 1)), []);
  assert.deepEqual(decoder.push(coalesced.subarray(1, 3)), []);
  assert.deepEqual(decoder.push(coalesced.subarray(3, 10)), []);
  const restFrames = decoder.push(coalesced.subarray(10));
  assert.equal(restFrames.length, 19);
  for (let idx = 0; idx < restFrames.length; idx++) {
    const seq = idx + 2;
    const opened = decodeWebE2EEMuxFrame(await openWebE2EEPayload(clientKeys.s2cKey, seq, restFrames[idx]));
    assert.equal(opened.streamId, 7);
    assert.equal(opened.payload[0], seq);
  }

  // WS close code round-trip (preserving Centrifuge 3503 / 3014)
  const closeDecoded = decodeWebE2EEWSClose(encodeWebE2EEWSClose(3503, "revoked"));
  assert.deepEqual(closeDecoded, { code: 3503, reason: "revoked" });
});

test("WebE2EEHostSession uses 2-phase encrypted pair_e2ee handshake without plaintext pairing code", async () => {
  const hostId = "host-pair-test";
  const pairCode = "ABCD-999888";
  const hostIdentity = await generateBrowserIdentity(hostId);
  const browserIdentity = await generateBrowserIdentity("browser-pair-test");

  const decoder = new WireFrameDecoder();
  const textDecoder = new TextDecoder();
  const capturedRawSent: Uint8Array[] = [];

  let hostEph: Awaited<ReturnType<typeof generateEphemeralP256>> | null = null;
  let hostKeys: { c2sKey: CryptoKey; s2cKey: CryptoKey } | null = null;
  let fullTranscript: Uint8Array<ArrayBuffer> | null = null;
  let hostStep = 0;

  class MockWebSocket {
    static readonly CONNECTING = 0;
    static readonly OPEN = 1;
    static readonly CLOSING = 2;
    static readonly CLOSED = 3;
    readyState = 0;
    binaryType = "arraybuffer";
    bufferedAmount = 0;
    onopen: ((ev: Event) => void) | null = null;
    onmessage: ((ev: MessageEvent) => void) | null = null;
    onerror: ((ev: Event) => void) | null = null;
    onclose: ((ev: CloseEvent) => void) | null = null;

    constructor(_url: string, _protocols?: string | string[]) {
      queueMicrotask(() => {
        this.readyState = 1;
        this.onopen?.(new Event("open"));
      });
    }

    emitFrame(wire: Uint8Array<ArrayBuffer>): void {
      const ab = wire.buffer.slice(wire.byteOffset, wire.byteOffset + wire.byteLength);
      this.onmessage?.({ data: ab } as MessageEvent);
    }

    send(data: Uint8Array | ArrayBuffer): void {
      const bytes = data instanceof Uint8Array ? new Uint8Array(data) : new Uint8Array(data);
      capturedRawSent.push(bytes);
      void this.handleFromClient(bytes);
    }

    private async handleFromClient(chunk: Uint8Array<ArrayBuffer>): Promise<void> {
      const frames = decoder.push(chunk);
      for (const frame of frames) {
        if (hostStep === 0) {
          // Phase 1 plaintext ClientHello MUST NOT carry pairing code or browser name/key.
          const rawJson = textDecoder.decode(frame);
          assert.equal(rawJson.includes(pairCode), false, "plaintext ClientHello leaked pair code");
          const ch = JSON.parse(rawJson) as {
            v: number;
            authMode: string;
            clientEphemeralPub: string;
            clientNonce: string;
            code?: string;
            deviceId?: string;
          };
          assert.equal(ch.authMode, "pair_e2ee");
          assert.equal(ch.code, undefined);
          assert.equal(ch.deviceId, undefined);

          hostEph = await generateEphemeralP256();
          const serverNonce = new Uint8Array(new ArrayBuffer(32));
          crypto.getRandomValues(serverNonce);
          const serverNonceB64 = b64urlEncode(serverNonce);
          const clientTranscript = buildWebE2EEClientTranscript({
            authMode: ch.authMode,
            hostId,
            clientEphemeralPub: ch.clientEphemeralPub,
            clientNonce: ch.clientNonce,
          });
          fullTranscript = buildWebE2EEFullTranscript(
            clientTranscript,
            hostId,
            hostEph.publicKeyB64Url,
            serverNonceB64,
          );
          const srvSig = await signEd25519(hostIdentity.privateKey, fullTranscript);
          hostKeys = await deriveWebE2EEKeys(
            hostEph.privateKey,
            b64urlDecode(ch.clientEphemeralPub),
            fullTranscript,
          );
          hostStep = 1;
          this.emitFrame(
            encodeWireFrame(
              utf8Bytes(
                JSON.stringify({
                  ok: true,
                  hostId,
                  spaceId: hostId,
                  hostEphemeralPub: hostEph.publicKeyB64Url,
                  serverNonce: serverNonceB64,
                  signature: b64urlEncode(srvSig),
                }),
              ),
            ),
          );
        } else if (hostStep === 1) {
          // Phase 2 encrypted ClientAuth at c2sSeq = 1.
          assert.ok(hostKeys && fullTranscript);
          const plain = await openWebE2EEPayload(hostKeys.c2sKey, 1, frame);
          const ca = JSON.parse(textDecoder.decode(plain)) as {
            deviceId: string;
            name: string;
            publicKey: string;
            code: string;
            signature: string;
          };
          assert.equal(ca.deviceId, browserIdentity.deviceId);
          assert.equal(ca.code, pairCode);
          const authTranscript = buildWebE2EEClientAuthTranscript(fullTranscript, {
            deviceId: ca.deviceId,
            publicKey: ca.publicKey,
            code: ca.code,
          });
          const sigOK = await verifyEd25519(
            b64urlDecode(ca.publicKey),
            authTranscript,
            b64urlDecode(ca.signature),
          );
          assert.equal(sigOK, true, "ClientAuth Ed25519 signature must verify");
          hostStep = 2;
          this.emitFrame(
            await sealWebE2EEWireFrame(hostKeys.s2cKey, 1, utf8Bytes(JSON.stringify({ ok: true }))),
          );
        } else if (hostStep === 2) {
          // Subsequent encrypted mux frame GET /host MUST start at c2sSeq = 2.
          assert.ok(hostKeys);
          const plain = await openWebE2EEPayload(hostKeys.c2sKey, 2, frame);
          const mux = decodeWebE2EEMuxFrame(plain);
          assert.equal(mux.type, WEB_E2EE_FRAME_REQ_HEAD);
          const req = JSON.parse(textDecoder.decode(mux.payload)) as { method: string; path: string };
          assert.equal(req.method, "GET");
          assert.equal(req.path, "/host");
          hostStep = 3;
          const headMux = encodeWebE2EEMuxFrame(
            WEB_E2EE_FRAME_RES_HEAD,
            0,
            mux.streamId,
            utf8Bytes(JSON.stringify({ status: 200, headers: { "x-lever-grant": ["issued-grant-1"] } })),
          );
          const bodyMux = encodeWebE2EEMuxFrame(
            WEB_E2EE_FRAME_RES_BODY,
            WEB_E2EE_FLAG_FIN,
            mux.streamId,
            utf8Bytes(JSON.stringify({ name: "Test Mac", online: true })),
          );
          this.emitFrame(await sealWebE2EEWireFrame(hostKeys.s2cKey, 2, headMux));
          this.emitFrame(await sealWebE2EEWireFrame(hostKeys.s2cKey, 3, bodyMux));
        }
      }
    }

    close(code = 1000, reason = ""): void {
      if (this.readyState === 3) return;
      this.readyState = 3;
      this.onclose?.({ code, reason } as CloseEvent);
    }
  }

  const origWS = globalThis.WebSocket;
  (globalThis as unknown as { WebSocket: typeof WebSocket }).WebSocket =
    MockWebSocket as unknown as typeof WebSocket;
  let issuedGrant = "";
  const session = new WebE2EEHostSession({
    hostId,
    hostPublicKeyRaw: hostIdentity.publicKeyRaw,
    identity: browserIdentity,
    auth: {
      mode: "standalone",
      relayEndpoint: "https://relay.example.test",
      relaySecret: "secret-1",
      deviceName: "Unit Test Browser",
      pairCode,
      onGrantIssued: (g) => {
        issuedGrant = g;
      },
    },
  });
  try {
    const dev = await session.connect();
    assert.equal(dev.name, "Test Mac");
    assert.equal(issuedGrant, "issued-grant-1");
    assert.ok(capturedRawSent.length >= 3);
    // Double-check no plaintext frame on wire ever contained the pairing code.
    assert.equal(textDecoder.decode(capturedRawSent[0]).includes(pairCode), false);
    assert.equal(textDecoder.decode(capturedRawSent[1]).includes(pairCode), false);
  } finally {
    session.dispose();
    (globalThis as unknown as { WebSocket: typeof WebSocket }).WebSocket = origWS;
  }
});

test("WebE2EEHostSession pumpSendQueues aborts stale frames when ws/key rotate across reconnect", async () => {
  const hostIdentity = await generateBrowserIdentity("host-pin");
  const browserIdentity = await generateBrowserIdentity("browser-pin");
  const session = new WebE2EEHostSession({
    hostId: "host-pin",
    hostPublicKeyRaw: hostIdentity.publicKeyRaw,
    identity: browserIdentity,
    auth: {
      mode: "standalone",
      relayEndpoint: "https://relay.example.test",
      relaySecret: "secret-1",
      deviceName: "Pin Test",
      grant: "dummy-grant",
    },
  });

  const oldKey = await crypto.subtle.generateKey({ name: "AES-GCM", length: 256 }, false, ["encrypt", "decrypt"]);
  const newKey = await crypto.subtle.generateKey({ name: "AES-GCM", length: 256 }, false, ["encrypt", "decrypt"]);
  const oldSent: Uint8Array[] = [];
  const newSent: Uint8Array[] = [];
  const oldWs = { readyState: 1, bufferedAmount: 0, send: (d: Uint8Array) => oldSent.push(d), close: () => {} };
  const newWs = { readyState: 1, bufferedAmount: 0, send: (d: Uint8Array) => newSent.push(d), close: () => {} };

  const origWS = globalThis.WebSocket;
  (globalThis as unknown as { WebSocket: { OPEN: number } }).WebSocket = { OPEN: 1 };
  const origEncrypt = crypto.subtle.encrypt.bind(crypto.subtle);
  let releaseEncrypt!: () => void;
  const encryptGate = new Promise<void>((resolve) => {
    releaseEncrypt = resolve;
  });
  let encryptStarted!: () => void;
  const encryptStartedPromise = new Promise<void>((resolve) => {
    encryptStarted = resolve;
  });

  try {
    const internal = session as unknown as {
      ws: unknown;
      c2sKey: CryptoKey | null;
      c2sSeq: number;
    };
    internal.ws = oldWs;
    internal.c2sKey = oldKey;
    internal.c2sSeq = 5;

    crypto.subtle.encrypt = (async (...args: Parameters<typeof crypto.subtle.encrypt>) => {
      encryptStarted();
      await encryptGate;
      return origEncrypt(...args);
    }) as typeof crypto.subtle.encrypt;

    const sendPromise = session._sendMuxFrame(WEB_E2EE_FRAME_REQ_HEAD, WEB_E2EE_FLAG_FIN, 1, utf8Bytes("{}"));
    await encryptStartedPromise;

    // Simulate reconnect replacing ws and c2sKey while sealWebE2EEWireFrame is awaiting WebCrypto.
    internal.ws = newWs;
    internal.c2sKey = newKey;
    internal.c2sSeq = 0;
    releaseEncrypt();

    await assert.rejects(sendPromise, /E2EE tunnel not connected/);
    assert.equal(oldSent.length, 0, "stale frame must not be sent on old socket");
    assert.equal(newSent.length, 0, "stale frame encrypted with old key must never be sent on new socket");
  } finally {
    crypto.subtle.encrypt = origEncrypt;
    (globalThis as unknown as { WebSocket: typeof WebSocket }).WebSocket = origWS;
    session.dispose();
  }
});

test("WebE2EEHostSession escalates deterministic 4xx handshake errors to TerminalE2EEError while keeping 408/429/503 retryable", async () => {
  const hostId = "host-err-test";
  const hostIdentity = await generateBrowserIdentity(hostId);
  const browserIdentity = await generateBrowserIdentity("browser-err-test");

  async function runServerHelloStatus(status: number): Promise<unknown> {
    class StatusMockWS {
      static readonly CONNECTING = 0;
      static readonly OPEN = 1;
      static readonly CLOSING = 2;
      static readonly CLOSED = 3;
      readyState = 0;
      binaryType = "arraybuffer";
      bufferedAmount = 0;
      onopen: ((ev: Event) => void) | null = null;
      onmessage: ((ev: MessageEvent) => void) | null = null;
      onerror: ((ev: Event) => void) | null = null;
      onclose: ((ev: CloseEvent) => void) | null = null;
      constructor() {
        queueMicrotask(() => {
          this.readyState = 1;
          this.onopen?.(new Event("open"));
        });
      }
      send(): void {
        const wire = encodeWireFrame(
          utf8Bytes(JSON.stringify({ ok: false, status, error: `rejected ${status}` })),
        );
        const ab = wire.buffer.slice(wire.byteOffset, wire.byteOffset + wire.byteLength);
        this.onmessage?.({ data: ab } as MessageEvent);
      }
      close(): void {
        this.readyState = 3;
      }
    }

    const origWS = globalThis.WebSocket;
    (globalThis as unknown as { WebSocket: typeof WebSocket }).WebSocket =
      StatusMockWS as unknown as typeof WebSocket;
    const session = new WebE2EEHostSession({
      hostId,
      hostPublicKeyRaw: hostIdentity.publicKeyRaw,
      identity: browserIdentity,
      auth: {
        mode: "standalone",
        relayEndpoint: "https://relay.example.test",
        relaySecret: "secret-1",
        deviceName: "Test Browser",
        grant: "grant-1",
      },
    });
    try {
      await session.connect();
      return null;
    } catch (err) {
      return err;
    } finally {
      session.dispose();
      (globalThis as unknown as { WebSocket: typeof WebSocket }).WebSocket = origWS;
    }
  }

  for (const status of [400, 401, 403, 404, 426]) {
    const err = await runServerHelloStatus(status);
    assert.ok(
      err instanceof TerminalE2EEError && err.status === status,
      `expected TerminalE2EEError(${status}), got ${String(err)}`,
    );
  }
  for (const status of [408, 429, 503]) {
    const err = await runServerHelloStatus(status);
    assert.ok(
      err instanceof Error && !(err instanceof TerminalE2EEError),
      `expected retryable non-terminal Error for ${status}, got ${String(err)}`,
    );
  }
});
