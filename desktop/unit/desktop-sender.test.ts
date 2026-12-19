import assert from "node:assert/strict";
import test from "node:test";
import { desktopSender } from "../src/main/desktop/sender.ts";

test("pause detaches capture, and overlapping quality and display changes resume only the target screen", async (t) => {
  const operations: string[] = [];
  let pending = false;
  const track = (id: string) => ({ id, getSettings: () => ({ width: 1920 }) }) as MediaStreamTrack;
  const a = track("a"),
    b = track("b");
  const slots = ["0", "1"].map((mid) => ({
    mid,
    receiver: { track: { kind: "video" } },
    sender: {
      track: null as MediaStreamTrack | null,
      async replaceTrack(value: MediaStreamTrack | null) {
        assert.equal(pending, false);
        await Promise.resolve();
        this.track = value;
        operations.push(mid + " " + (value?.id ?? "pause"));
      },
      getParameters() {
        assert.equal(pending, false);
        pending = true;
        return { encodings: [{}] };
      },
      async setParameters(params: RTCRtpSendParameters) {
        await Promise.resolve();
        operations.push(mid + " " + params.encodings[0].maxFramerate);
        pending = false;
      },
    },
  }));

  class Peer {
    iceGatheringState = "complete";
    getConfiguration() {
      return {};
    }
    getTransceivers() {
      return slots;
    }
    async setRemoteDescription() {}
    async setLocalDescription() {}
    async createAnswer() {
      return { sdp: "v=0" };
    }
    close() {}
  }
  const original = Object.getOwnPropertyDescriptor(globalThis, "RTCPeerConnection");
  Object.defineProperty(globalThis, "RTCPeerConnection", { configurable: true, value: Peer });
  t.after(() => {
    if (original) Object.defineProperty(globalThis, "RTCPeerConnection", original);
    else Reflect.deleteProperty(globalThis, "RTCPeerConnection");
  });

  const lost = t.mock.fn();
  const sender = desktopSender(
    [],
    () => {},
    lost,
    () => {},
  );
  await sender.answer({ sdp: "v=0" }, a, 0);
  await Promise.all([
    sender.tune("balanced", false, false, false),
    sender.tune("balanced", false, false, true),
    sender.replace(b, 1),
    sender.tune("low", false, false, true),
  ]);
  assert.equal(sender.mid, "1");
  assert.deepEqual(
    slots.map((s) => s.sender.track),
    [null, null],
  );
  await sender.tune("high", true, true, false);
  assert.deepEqual(
    slots.map((s) => s.sender.track),
    [null, b],
  );
  assert.deepEqual(operations, ["0 a", "0 30", "0 pause", "1 b", "1 12"]);
  sender.close();
  await sender.tune("low", false, false, false);
  assert.equal(operations.length, 5);
  assert.equal(lost.mock.callCount(), 0);
});
