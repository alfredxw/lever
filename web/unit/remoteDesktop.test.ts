import assert from "node:assert/strict";
import test from "node:test";
import {
  isReleaseShortcut,
  videoPoint,
  videoRect,
} from "../src/features/remoteDesktop/session.ts";
import { addDesktopCandidates, localDescription } from "../../desktop/src/shared/desktopRTC.ts";

test("only Control+Alt+Escape releases remote keyboard focus", () => {
  const chord = { code: "Escape", ctrlKey: true, altKey: true, metaKey: false, shiftKey: false };
  assert.ok(isReleaseShortcut(chord));
  for (const change of [{ ctrlKey: false }, { altKey: false }, { shiftKey: true }, { metaKey: true }, { code: "Tab" }])
    assert.equal(isReleaseShortcut({ ...chord, ...change }), false);
});

test("desktop hit-testing ignores letterboxing but lets a drag finish at an edge", () => {
  const video = {
    videoWidth: 1920,
    videoHeight: 1080,
    getBoundingClientRect: () => ({
      width: 320,
      height: 540,
      left: 20,
      top: 41,
    }),
  } as HTMLVideoElement;
  const rect = videoRect(video);
  assert.deepEqual(rect, { left: 20, top: 221, width: 320, height: 180 });
  assert.equal(videoPoint(rect, 180, 150), undefined);
  assert.deepEqual(videoPoint(rect, 180, 311), { x: 0.5, y: 0.5 });
  assert.deepEqual(videoPoint(rect, 450, 150, true), { x: 1, y: 0 });
  assert.equal(videoPoint({ ...rect, width: Number.NaN }, 1, 1), undefined);
});
test("local ICE gathering keeps LAN and public mappings, excluding loopback STUN", async () => {
  const pc = {
    iceGatheringState: "complete",
    getConfiguration: () => ({}),
    onicecandidate: null as ((event: unknown) => void) | null,
    async setLocalDescription() {
      for (const [type, address] of [
        ["host", "device.local"],
        ["srflx", "127.0.0.1"],
        ["srflx", "::1"],
        ["srflx", "192.0.2.1"],
        ["relay", "192.0.2.2"],
      ]) {
        const text = "candidate:a 1 udp 1 " + address + " 1000 typ " + type;
        this.onicecandidate?.({ candidate: { type, address, candidate: text, toJSON: () => ({ candidate: text }) } });
      }
    },
  };
  const result = await localDescription(pc as unknown as RTCPeerConnection, { type: "offer", sdp: "v=0" });
  assert.deepEqual(result.candidates?.map((c) => c.candidate?.split(" ")[4]), ["device.local", "192.0.2.1", "192.0.2.2"]);
  assert.equal(pc.onicecandidate, null);
});
test("ICE starts direct and falls back only if needed", async (t) => {
  t.mock.timers.enable({ apis: ["setTimeout"] });
  const added: string[] = [];
  const pc = {
    iceConnectionState: "checking",
    signalingState: "stable",
    addIceCandidate: async (c) => {
      added.push(c.candidate);
    },
  } as RTCPeerConnection;
  const local = { candidate: "candidate:a 1 udp 1 127.0.0.1 3000 typ host" };
  const relay = {
    candidate:
      "candidate:b 1 udp 2 127.0.0.1 4000 typ relay raddr 0.0.0.0 rport 0",
  };
  const mixed = { sdp: "", candidates: [relay, local] };
  const forced = { sdp: "", candidates: [relay] };
  await addDesktopCandidates(pc, mixed, mixed);
  assert.deepEqual(added, [local.candidate]);
  t.mock.timers.tick(1000);
  assert.deepEqual(added, [local.candidate, relay.candidate]);
  added.length = 0;
  await addDesktopCandidates(pc, mixed, forced);
  assert.deepEqual(added, [relay.candidate]);
  added.length = 0;
  await addDesktopCandidates(pc, forced, mixed);
  assert.deepEqual(added, [relay.candidate]);
});

test("a local mDNS candidate also delays TURN, preserving fallback on route loss", async (t) => {
  t.mock.timers.enable({ apis: ["setTimeout"] });
  const added: string[] = [];
  const pc = Object.assign(new EventTarget(), {
    iceConnectionState: "checking",
    signalingState: "stable",
    addIceCandidate: async (c: RTCIceCandidateInit) => added.push(c.candidate!),
  });
  const mdns = { candidate: "candidate:a 1 udp 1 test.local 3000 typ host" };
  const host = { candidate: "candidate:b 1 udp 1 192.0.2.1 3001 typ host" };
  const relay = { candidate: "candidate:c 1 udp 1 192.0.2.2 3002 typ relay" };
  await addDesktopCandidates(
    pc as unknown as RTCPeerConnection,
    { sdp: "", candidates: [mdns, relay] },
    { sdp: "", candidates: [host, relay] },
  );
  t.mock.timers.tick(1400);
  assert.deepEqual(added, [host.candidate]);
  pc.iceConnectionState = "connected";
  t.mock.timers.tick(1000);
  assert.deepEqual(added, [host.candidate]);
  pc.iceConnectionState = "disconnected";
  pc.dispatchEvent(new Event("iceconnectionstatechange"));
  assert.deepEqual(added, [host.candidate, relay.candidate]);
});
