import assert from "node:assert/strict";
import test, { type TestContext } from "node:test";
import { setImmediate as flush } from "node:timers/promises";
import {
  linkPressure,
  pictureInterval,
  pictureSize,
  videoLimits,
} from "../../desktop/src/shared/desktopQuality.ts";
import { rates, videoHealth } from "../src/features/remoteDesktop/diagnostics.ts";
import { pictureReceiver } from "../src/features/remoteDesktop/pictures.ts";
import { desktopSession, type Ready, type Signal } from "../src/features/remoteDesktop/session.ts";

test("desktop quality preserves detail through loss and only recovers after sustained improvement", () => {
  const pressure = linkPressure();
  for (const [loss, weak] of [
    [0.1, false],
    [0.01, false],
    [0.06, false],
    [0.06, true],
    [undefined, true],
    [0.01, true],
    [0.03, true],
    [0, true],
    [0, true],
    [0, false],
  ] as const)
    assert.equal(pressure(loss), weak);
  assert.deepEqual(videoLimits("high", true, true, 3840), {
    maxFramerate: 12,
    maxBitrate: 2500000,
    scaleResolutionDownBy: 1,
  });
  assert.equal(videoLimits("low", false, false, 3840).scaleResolutionDownBy, 3);
  assert.equal(videoLimits("low", false, false, 1080, 3200).scaleResolutionDownBy, 2.5);
  assert.equal(videoLimits("low", false, false, 3200, 1080).scaleResolutionDownBy, 2.5);
  assert.equal(videoLimits("balanced", false, false, 1440, 3120).scaleResolutionDownBy, 1);
  assert.equal(videoLimits("high", false, false, 1440, 3120).scaleResolutionDownBy, 1);
  assert.equal(videoLimits("high", false, false, 1280).maxFramerate, 60);
  assert.deepEqual(pictureSize("balanced", 2160, 3840), { width: 900, height: 1600, jpeg: 0.78 });
  assert.equal(pictureInterval("balanced", 4), 250);
  assert.ok(pictureInterval("low", 100000) > pictureInterval("high", 100000));
});

test("desktop metrics use deltas from the active stream and skip small loss samples or counter resets", () => {
  const start = {
    id: "a",
    timestamp: 10,
    bytesReceived: 1000,
    framesDecoded: 3,
    packetsReceived: 40,
    packetsLost: 2,
  };
  const end = {
    ...start,
    timestamp: 2010,
    bytesReceived: 251000,
    framesDecoded: 43,
    packetsReceived: 235,
    packetsLost: 7,
  };
  assert.deepEqual(rates(end, start), { kbps: 1000, fps: 20, loss: 0.025 });
  assert.deepEqual(rates({ ...end, id: "b" }, start), {});
  assert.deepEqual(rates(start, end), {});
  assert.deepEqual(rates({ ...end, bytesReceived: 0 }, start), {});
  assert.equal(rates({ ...end, packetsReceived: 43 }, start).loss, undefined);
});

test("idle video stays healthy, while stalled decoding, rendering or a muted capture recovers", () => {
  const check = videoHealth();
  let encoded = 0,
    decoded = 0,
    presented = 0,
    timestamp = 0;
  function sample(muted = false) {
    timestamp += 2000;
    const stats = [
      { id: "transport", type: "transport", selectedCandidatePairId: "path" },
      { id: "path", type: "candidate-pair", remoteCandidateId: "remote", currentRoundTripTime: 0.043 },
      { id: "remote", candidateType: "relay" },
      { id: "codec", mimeType: "video/H264" },
      {
        id: "main",
        type: "inbound-rtp",
        kind: "video",
        mid: "1",
        framesDecoded: decoded,
        frameWidth: 1920,
        frameHeight: 1080,
        codecId: "codec",
        bytesReceived: 9000,
        timestamp,
      },
      { id: "old", type: "inbound-rtp", kind: "video", mid: "0", framesDecoded: 0, frameWidth: 640 },
    ];
    const report = new Map(stats.map((s) => [s.id, s])) as unknown as RTCStatsReport;
    return check(report, { time: timestamp - 20, muted, encoded }, presented, timestamp, "1");
  }
  assert.deepEqual(sample().link, { route: "relay", ms: 43, width: 1920, height: 1080, codec: "H264" });
  for (let i = 0; i < 20; i++) assert.equal(sample().frozen, false);
  for (let i = 0; i < 3; i++) {
    encoded++;
    assert.equal(sample().frozen, i === 2);
  }
  decoded++;
  presented++;
  assert.equal(sample().frozen, false);
  for (let i = 0; i < 3; i++) {
    decoded++;
    assert.equal(sample().frozen, i === 2);
  }
  assert.equal(sample().frozen, false);
  for (let i = 0; i < 3; i++) assert.equal(sample(true).frozen, i === 2);
});

const screen: Ready = {
  display: "1",
  displays: [
    { id: "1", name: "a" },
    { id: "2", name: "b" },
  ],
  control: true,
  audio: true,
};

function frame(serial: number, image = true) {
  const data = new ArrayBuffer(image ? 10 : 4);
  new DataView(data).setUint32(0, serial);
  return data;
}

function receiverEnv(t: TestContext) {
  const original = new Map();
  const bitmap = { width: 1280, height: 720, close: t.mock.fn() };
  for (const [key, value] of Object.entries({
    window: new EventTarget(),
    createImageBitmap: async () => bitmap,
    RTCPeerConnection: undefined,
  })) {
    original.set(key, Object.getOwnPropertyDescriptor(globalThis, key));
    Object.defineProperty(globalThis, key, { configurable: true, value });
  }
  t.after(() => {
    for (const [key, descriptor] of original) {
      if (descriptor) Object.defineProperty(globalThis, key, descriptor);
      else Reflect.deleteProperty(globalThis, key);
    }
  });
  t.mock.timers.enable({ apis: ["setInterval", "setTimeout", "Date"], now: 1000 });
  t.mock.method(performance, "now", () => Date.now());
  const draw = t.mock.fn();
  const canvas = { hidden: true, getContext: () => ({ drawImage: draw }) } as unknown as HTMLCanvasElement;
  const video = { dataset: {} } as HTMLVideoElement;
  return { video, canvas, draw, bitmap };
}

test("a late picture cannot change monitors, renew input or overwrite a newer frame", async (t) => {
  const { canvas, draw, bitmap } = receiverEnv(t);
  const requests: number[][] = [];
  const receiver = pictureReceiver(
    canvas,
    () => "balanced",
    (...args) => requests.push(args),
    () => {},
    () => assert.fail("decode failed"),
  );
  receiver.start(screen);
  receiver.receive(frame(1));
  receiver.start({ ...screen, display: "2" });
  await flush();
  assert.equal(bitmap.close.mock.callCount(), 1);
  assert.equal(draw.mock.callCount(), 0);
  receiver.receive(frame(2, false));
  assert.equal(receiver.current(), 0);
  receiver.receive(frame(2));
  await flush();
  assert.equal(receiver.current(), 2);
  t.mock.timers.tick(250);
  assert.deepEqual(requests, [
    [1, 0],
    [2, 0],
    [3, 2],
  ]);
  receiver.receive(frame(3, false));
  assert.equal(draw.mock.callCount(), 1);
  assert.equal(receiver.current(), 3);
  t.mock.timers.tick(250);
  t.mock.timers.tick(3250);
  assert.equal(receiver.current(), 0);
  t.mock.timers.tick(800);
  assert.deepEqual(requests.at(-1), [5, 3]);
  receiver.receive(frame(4));
  await flush();
  assert.equal(receiver.current(), 0);
  receiver.reset();
  t.mock.timers.tick(5000);
  assert.equal(requests.length, 5);
});

class MediaSocket {
  sent: Record<string, unknown>[] = [];
  readyState = 1;
  bufferedAmount = 0;
  onopen?: () => void;
  onmessage?: (event: { data: ArrayBuffer | string }) => void;
  onclose?: (event: { code: number }) => void;
  send(raw: string) {
    this.sent.push(JSON.parse(raw));
  }
  close() {
    this.readyState = 3;
  }
  deliver(message: object) {
    this.onmessage!({ data: message instanceof ArrayBuffer ? message : JSON.stringify(message) });
  }
  async connect(serial: number, initial: Ready = screen) {
    this.onopen!();
    this.deliver({ ...initial, type: "ready" });
    this.deliver(frame(serial));
    await flush();
  }
}

async function openPictures(t: TestContext) {
  let session: ReturnType<typeof desktopSession> | undefined;
  t.after(() => session?.close());
  const { video, canvas } = receiverEnv(t);
  const sockets: MediaSocket[] = [];
  const actions: string[] = [];
  const errors: string[] = [];
  const states: Ready[] = [];
  const notices: string[] = [];
  const signal = async (action: string) => {
    actions.push(action);
    if (action === "prepare") return { id: "prep" };
    if (action === "offer") return { id: "lease", frames: true };
  };
  session = desktopSession(
    video,
    canvas,
    signal as Signal,
    async () => {
      const socket = new MediaSocket();
      sockets.push(socket);
      return socket as unknown as WebSocket;
    },
    {
      recovering() {},
      ready: (state) => states.push(state),
      notice: (reason) => notices.push(reason),
      viewport: () => ({ width: 390, height: 720 }),
      failed: (reason) => errors.push(reason),
      stats() {},
    },
  );
  await flush();
  t.mock.timers.tick(0);
  await flush();
  return { session, sockets, actions, states, errors, notices };
}

test("fallback resumes the same grant and never replays stale input or reconnects after revocation", async (t) => {
  const { session, sockets, actions, states, errors } = await openPictures(t);
  const first = sockets[0];
  await first.connect(1);
  assert.equal(states[0].audio, false);
  assert.deepEqual(first.sent[0], { type: "attach", display: "", id: "lease" });
  session.control(true);
  session.key("KeyA", true);
  assert.equal(first.sent.at(-1)?.serial, 1);
  session.pause(true);
  session.key("KeyB", true);
  session.pause(false);
  session.key("KeyC", true);
  t.mock.timers.tick(0);
  await flush();
  const second = sockets[1];
  first.deliver({ type: "stopped" });
  first.deliver(frame(2));
  await second.connect(2);
  session.key("KeyD", true);
  t.mock.timers.tick(3500);
  session.key("KeyE", true);
  assert.deepEqual(
    sockets.flatMap((s) => s.sent.filter((m) => m.type === "key").map((m) => m.code)),
    ["KeyA", "KeyD"],
  );
  second.onclose!({ code: 4403 });
  t.mock.timers.tick(30000);
  await flush();
  assert.deepEqual(errors, ["desktop_stopped"]);
  assert.equal(sockets.length, 2);
  assert.deepEqual(actions, ["prepare", "offer", "close"]);
});

test("an unavailable media socket cannot keep a desktop lease alive indefinitely", async (t) => {
  const { sockets, actions, errors } = await openPictures(t);
  for (let i = 0; i < 16; i++) {
    const socket = sockets.at(-1)!;
    if (socket.readyState === 1) socket.onclose!({ code: 1006 });
    t.mock.timers.tick(1000);
    await flush();
  }
  assert.ok(sockets.length > 1 && sockets.length <= 8);
  assert.deepEqual(errors, ["desktop_timeout"]);
  assert.deepEqual(actions, ["prepare", "offer", "close"]);
});

test("a silent handshake is replaced in time and its delayed callback cannot replace the live socket", async (t) => {
  const { session, sockets, states, errors } = await openPictures(t);
  t.mock.timers.tick(5000);
  t.mock.timers.tick(600);
  await flush();
  assert.equal(sockets.length, 2);
  const [late, current] = sockets;
  await current.connect(1);
  await late.connect(2);
  assert.equal(states.length, 1);
  assert.equal(late.sent.length, 0);
  session.control(true);
  session.text("新画面");
  assert.equal(current.sent.at(-1)?.text, "新画面");
  assert.deepEqual(errors, []);
});

const capable: Ready = { ...screen, privacyTarget: "virtual", privacy: false };
const privateDesktop: Ready = {
  ...screen, display: "virtual", displays: [], privacy: true, privacyTarget: "2",
};

test("privacy is not a monitor, requires control and returns to the selected second monitor", async (t) => {
  const { session, sockets, states, notices } = await openPictures(t);
  const socket = sockets[0];
  await socket.connect(1, capable);
  session.privacy(true);
  session.moveWindow();
  session.control(true);
  session.select("virtual");
  assert.ok(!socket.sent.some((m) => m.type === "display" || m.type === "move-window"));
  session.select("2");
  socket.deliver({ ...capable, display: "2", type: "ready" });
  socket.deliver(frame(2));
  await flush();
  session.privacy(true);
  assert.deepEqual(socket.sent.at(-1), {
    type: "display", display: "2", id: "virtual", width: 390, height: 720, privacy: true,
  });
  socket.deliver({ ...privateDesktop, type: "ready" });
  session.text("too early");
  assert.equal(states.at(-1)?.privacy, false);
  socket.deliver(frame(3));
  await flush();
  assert.equal(states.at(-1)?.privacy, true);
  assert.deepEqual(states.at(-1)?.displays, []);
  session.moveWindow();
  assert.equal(socket.sent.at(-1)?.type, "move-window");
  session.select("1");
  assert.equal(socket.sent.at(-1)?.type, "move-window");
  session.text("ok");
  session.control(false);
  session.privacy(false);
  assert.deepEqual(socket.sent.at(-1), {
    type: "display", display: "virtual", id: "2", privacy: false,
  });
  socket.deliver({ ...capable, display: "2", type: "ready" });
  session.text("not yet");
  socket.deliver(frame(4));
  await flush();
  assert.equal(states.at(-1)?.display, "2");
  assert.equal(states.at(-1)?.privacy, false);
  assert.deepEqual(socket.sent.filter((m) => m.type === "text").map((m) => m.text), ["ok"]);
  assert.deepEqual(notices, []);
});

test("a rejected return keeps the private screen and offers a retry without reconnecting", async (t) => {
  const { session, sockets, states, notices, errors } = await openPictures(t);
  const socket = sockets[0];
  await socket.connect(1, privateDesktop);
  session.privacy(false);
  socket.deliver({ ...privateDesktop, type: "ready", rejected: "2" });
  socket.deliver(frame(2));
  await flush();
  assert.equal(states.at(-1)?.privacy, true);
  assert.deepEqual(notices, ["restore"]);
  session.privacy(false);
  assert.equal(socket.sent.at(-1)?.id, "2");
  socket.deliver({ ...capable, display: "2", type: "ready" });
  socket.deliver(frame(3));
  await flush();
  assert.equal(states.at(-1)?.display, "2");
  assert.equal(states.at(-1)?.privacy, false);
  assert.deepEqual(errors, []);
});

test("a privacy request survives reconnect and a rejection keeps the old screen in view only", async (t) => {
  const { session, sockets, actions, states, errors, notices } = await openPictures(t);
  const first = sockets[0];
  await first.connect(1, capable);
  session.control(true);
  session.privacy(true);
  const request = first.sent.at(-1);
  first.onclose!({ code: 1006 });
  t.mock.timers.tick(0);
  await flush();
  const second = sockets[1];
  second.onopen!();
  second.deliver({ type: "ready", ...capable });
  assert.deepEqual(second.sent.at(-1), request);
  second.deliver({ type: "ready", ...capable, rejected: "virtual" });
  second.deliver(frame(2));
  await flush();
  assert.equal(states.at(-1)?.display, "1");
  assert.deepEqual(notices, ["privacy"]);
  session.text("sensitive input");
  assert.ok(!second.sent.some((m) => m.type === "text"));
  session.control(true);
  session.text("back");
  assert.equal(second.sent.at(-1)?.text, "back");
  assert.deepEqual(actions, ["prepare", "offer"]);
  assert.deepEqual(errors, []);
});

test("a denied privacy request never reports a shield and a missing capability sends no request", async (t) => {
  const { session, sockets, states, notices } = await openPictures(t);
  const socket = sockets[0];
  await socket.connect(1, { ...screen, privacy: false });
  session.control(true);
  session.privacy(true);
  assert.equal(socket.sent.at(-1)?.id, "1");
  socket.deliver({ type: "ready", ...screen });
  socket.deliver(frame(2));
  await flush();
  assert.deepEqual(notices, ["privacy"]);
  assert.equal(states.at(-1)?.privacy, undefined);
  session.text("sensitive input");
  assert.equal(socket.sent.filter((m) => m.type === "text").length, 0);
  session.privacy(true);
  session.select("virtual");
  assert.equal(socket.sent.filter((m) => m.type === "display").length, 1);
});
