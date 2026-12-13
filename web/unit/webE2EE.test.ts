import test from "node:test";
import assert from "node:assert/strict";
import {
  b64Encode,
  b64urlEncode,
  buildWebE2EEClientTranscript,
  buildWebE2EEFullTranscript,
  decodeWebE2EEMuxFrame,
  decodeWebE2EEWSClose,
  deriveWebE2EEKeys,
  encodeWebE2EEMuxFrame,
  encodeWebE2EEWSClose,
  encodeWireFrame,
  endorsementMessage,
  generateBrowserIdentity,
  generateEphemeralP256,
  openWebE2EEPayload,
  restoreBrowserIdentity,
  sealWebE2EEPayload,
  sealWebE2EEWireFrame,
  serializeBrowserIdentity,
  signEd25519,
  utf8Bytes,
  verifyEd25519,
  verifyEndorsementChain,
  WEB_E2EE_FLAG_FIN,
  WEB_E2EE_FRAME_REQ_HEAD,
  WEB_E2EE_FRAME_RES_BODY,
  WireFrameDecoder,
} from "../src/cloud/crypto.ts";

test("Browser Ed25519 identity round-trip & signature verification", async () => {
  const id = await generateBrowserIdentity();
  assert.equal(id.publicKeyRaw.byteLength, 32);

  const restored = await restoreBrowserIdentity(serializeBrowserIdentity(id));
  assert.equal(restored.deviceId, id.deviceId);
  assert.equal(restored.publicKeyB64, id.publicKeyB64);

  const msg = utf8Bytes("lever-web-e2ee-test-payload");
  const sig = await signEd25519(restored.privateKey, msg);
  assert.equal(sig.byteLength, 64);
  assert.equal(await verifyEd25519(id.publicKeyRaw, msg, sig), true);
  assert.equal(await verifyEd25519(id.publicKeyRaw, utf8Bytes("tampered"), sig), false);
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
