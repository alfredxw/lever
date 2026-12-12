import test from "node:test";
import assert from "node:assert/strict";
import {
  b64Encode,
  deriveWebE2EEKeys,
  encodeWireFrame,
  endorsementMessage,
  generateBrowserIdentity,
  generateEphemeralP256,
  openWebE2EEPayload,
  restoreBrowserIdentity,
  sealWebE2EEPayload,
  serializeBrowserIdentity,
  signEd25519,
  utf8Bytes,
  verifyEd25519,
  verifyEndorsementChain,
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

test("web-e2ee-v1 ECDH P-256 + HKDF-SHA256 + AES-256-GCM & streaming framing", async () => {
  const clientEph = await generateEphemeralP256();
  const hostEph = await generateEphemeralP256();
  assert.equal(clientEph.publicKeyRaw.byteLength, 65);
  assert.equal(hostEph.publicKeyRaw.byteLength, 65);

  const clientNonce = new Uint8Array(new ArrayBuffer(32));
  const serverNonce = new Uint8Array(new ArrayBuffer(32));
  crypto.getRandomValues(clientNonce);
  crypto.getRandomValues(serverNonce);

  const clientKeys = await deriveWebE2EEKeys(clientEph.privateKey, hostEph.publicKeyRaw, clientNonce, serverNonce);
  const hostKeys = await deriveWebE2EEKeys(hostEph.privateKey, clientEph.publicKeyRaw, clientNonce, serverNonce);

  // Client -> Host (c2s)
  const msg1 = utf8Bytes(JSON.stringify({ type: "req", id: 1, method: "GET", path: "/peer/v1/overview" }));
  const sealed1 = await sealWebE2EEPayload(clientKeys.c2sKey, 1, msg1);
  const opened1 = await openWebE2EEPayload(hostKeys.c2sKey, 1, sealed1);
  assert.deepEqual(opened1, msg1);

  // Out-of-order / replayed seq rejected
  await assert.rejects(() => openWebE2EEPayload(hostKeys.c2sKey, 2, sealed1));

  // Host -> Client (s2c) through split + coalesced WireFrameDecoder chunks
  const msg2 = utf8Bytes(JSON.stringify({ type: "res", id: 1, status: 200 }));
  const sealed2 = await sealWebE2EEPayload(hostKeys.s2cKey, 1, msg2);
  const wire = encodeWireFrame(sealed2);
  const decoder = new WireFrameDecoder();
  assert.deepEqual(decoder.push(wire.slice(0, 2)), []);
  assert.deepEqual(decoder.push(wire.slice(2, 10)), []);
  const decodedFrames = decoder.push(wire.slice(10));
  assert.equal(decodedFrames.length, 1);
  const opened2 = await openWebE2EEPayload(clientKeys.s2cKey, 1, decodedFrames[0]);
  assert.deepEqual(opened2, msg2);
});
