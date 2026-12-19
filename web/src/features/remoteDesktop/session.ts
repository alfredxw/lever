import { desktopTiming, virtualScreen, type DesktopNotice, type DesktopDescription } from "../../../../desktop/src/shared/desktopRTC.ts";
import type { Quality } from "../../../../desktop/src/shared/desktopQuality.ts";
import type { LinkStats } from "./diagnostics.ts";
import { videoReceiver, viewerFeatures } from "./receiver.ts";
import { pictureReceiver } from "./pictures.ts";

export type { Quality };

export type DesktopStatus = {
  mode: "off" | "view" | "control";
  system: boolean;
  audio: boolean;
  lockOnDisconnect: boolean;
  allowPrivacy?: boolean;
  privacySupported?: boolean;
  virtualDisplay?: boolean;
  capture: boolean;
  screens?: number;
  locked: boolean;
  input: boolean;
  online: boolean;
  busy: boolean;
  device?: string;
  os: string;
  systemReady: boolean;
  resumeDesktop?: boolean;
  systemPort?: number;
};
export type Ready = {
  control: boolean;
  privacy?: boolean;
  privacyTarget?: string;
  display: string;
  mid?: string;
  displays: { id: string; name: string }[];
  audio: boolean;
};
export type Signal = <T>(
  action: "prepare" | "offer" | "close" | "ice",
  body: object,
  signal?: AbortSignal,
) => Promise<T>;
type Events = {
  ready: (state: Ready) => void;
  notice?: (reason: DesktopNotice) => void;
  viewport?: () => { width: number; height: number };
  failed: (error: string) => void;
  stats: (link: LinkStats) => void;
  recovering: (value: boolean) => void;
};
export type Point = { x: number; y: number };
type Input =
  | { type: "key"; code: string; down: boolean }
  | { type: "text"; text: string }
  | { type: "move-window" }
  | { type: "wheel"; dx: number; dy: number }
  | ({ type: "move"; seq: number } & Point)
  | ({ type: "button"; button: number; down: boolean; seq: number } & Point);

// Keep Tab and plain Escape available to the remote app while providing a
// keyboard-only way back to the local toolbar, including system sign-in.
export function isReleaseShortcut(
  event: Pick<KeyboardEvent, "code" | "ctrlKey" | "altKey" | "metaKey" | "shiftKey">,
) {
  return event.code === "Escape" && event.ctrlKey && event.altKey && !event.metaKey && !event.shiftKey;
}

export function surfaceSize(video: HTMLVideoElement, canvas?: HTMLCanvasElement) {
  return canvas && !canvas.hidden
    ? { width: canvas.width, height: canvas.height }
    : { width: video.videoWidth, height: video.videoHeight };
}

export function videoRect(video: HTMLVideoElement, canvas?: HTMLCanvasElement) {
  const source = surfaceSize(video, canvas);
  const { width, height, left, top } = video.getBoundingClientRect();
  const scale = Math.min(width / source.width, height / source.height);
  const w = source.width * scale,
    h = source.height * scale;
  return {
    left: left + (width - w) / 2,
    top: top + (height - h) / 2,
    width: w,
    height: h,
  };
}

export function videoPoint(
  rect: ReturnType<typeof videoRect>,
  x: number,
  y: number,
  dragging = false,
): Point | undefined {
  if (!(rect.width > 0 && rect.height > 0)) return;
  const nx = (x - rect.left) / rect.width,
    ny = (y - rect.top) / rect.height;
  if (!dragging && (nx < 0 || nx > 1 || ny < 0 || ny > 1)) return;
  return { x: Math.min(1, Math.max(0, nx)), y: Math.min(1, Math.max(0, ny)) };
}

export function screenshot(video: HTMLVideoElement, picture?: HTMLCanvasElement) {
  const source = surfaceSize(video, picture);
  if (!source.width || (picture?.hidden !== false && video.readyState < 2) || video.dataset.switching)
    throw new Error("desktop_capture");
  const canvas = document.createElement("canvas");
  const scale = Math.min(
    1,
    2560 / Math.max(source.width, source.height),
    Math.sqrt((2560 * 1600) / (source.width * source.height)),
  );
  canvas.width = Math.round(source.width * scale);
  canvas.height = Math.round(source.height * scale);
  canvas
    .getContext("2d")!
    .drawImage(picture && !picture.hidden ? picture : video, 0, 0, canvas.width, canvas.height);
  return canvas;
}

// A viewer gets one lease. Network recovery may replace its transports, never
// issue a second offer to the host API or resurrect a revoked session.
export function desktopSession(
  video: HTMLVideoElement,
  canvas: HTMLCanvasElement,
  signal: Signal,
  openStream: () => Promise<WebSocket>,
  events: Events,
) {
  const abort = new AbortController();
  let closed = false,
    paused = false,
    controlling = false,
    blocked = false;
  let id = "", display = "";
  let switching: { id: string; width?: number; height?: number; privacy?: boolean } | undefined;
  let ice: RTCIceServer[] = [];
  // TURN allows new allocations for 90 seconds. Allow time for both
  // endpoints to gather candidates on the next recovery attempt.
  const renewAfter = 75000;
  let renewAt = performance.now() + renewAfter;
  let screens = 1;
  let frames = false;
  let quality: Quality = "balanced";
  let relay = false,
    weak = false;
  let seq = 0;
  const held = new Set<string>();
  let pendingLive = false;
  let rtc: ReturnType<typeof videoReceiver> | undefined;
  let socket: WebSocket | undefined;
  let fallback = false;
  let handoff = false;
  let generation = 0,
    retries = 0,
    attempt = 0;
  let probeAt = 0,
    probeDelay = 12000;
  let rtcDeadline = 0,
    lastPong = 0,
    lastPing = 0;
  let deadline = performance.now() + 35000;
  let retry: ReturnType<typeof setTimeout> | undefined;
  let monitor: Ready | undefined;
  const timer = setInterval(tick, 1000);
  const pictures = pictureReceiver(
    canvas,
    () => quality,
    (serial, base) => send("frame", { serial, base }),
    (state) => {
      if (blocked || !display) {
        present(state);
        events.stats({ route: "pictures", ms: 0, width: canvas.width, height: canvas.height, codec: "JPEG" });
      }
    },
    () => recover("desktop_capture"),
  );

  function closePeer() {
    const old = rtc;
    rtc = undefined;
    rtcDeadline = 0;
    handoff = pendingLive = false;
    old?.close();
  }
  function closeSocket() {
    generation++;
    clearTimeout(retry);
    pictures.reset();
    const old = socket;
    socket = undefined;
    old?.close();
  }
  function close() {
    if (closed) return;
    closed = true;
    clearInterval(timer);
    abort.abort();
    const raw = '{"type":"close"}';
    if (socket?.readyState === 1) {
      try {
        socket.send(raw);
      } catch {
        /* also close via signaling */
      }
    } else rtc?.send(raw);
    if (id) void signal("close", { id }).catch(() => {});
    closePeer();
    closeSocket();
    canvas.hidden = true;
    canvas.width = 0;
    delete video.dataset.switching;
    window.removeEventListener("online", online);
  }
  function fail(reason: string) {
    if (closed) return;
    close();
    events.failed(reason);
  }
  function send(type: string, data: object = {}, fast = false) {
    if (closed) return;
    const raw = JSON.stringify({ type, display: monitor?.display || display, ...data });
    if (!fallback) return rtc?.send(raw, fast);
    if (socket?.readyState !== 1) return;
    if (fast && socket.bufferedAmount > 8192) return;
    if (socket.bufferedAmount > 256 * 1024) return recover("desktop_timeout");
    try {
      socket.send(raw);
    } catch {
      recover("desktop_network");
    }
  }
  function reset() {
    held.clear();
    send("reset");
    if (pendingLive && !paused && !blocked) goLive();
  }
  function block() {
    if (blocked || closed) return;
    blocked = true;
    held.clear();
    video.dataset.switching = "true";
    if (monitor) send("control", { value: false });
    events.recovering(true);
  }
  function setQuality(value: Quality) {
    quality = value;
    send("quality", { value, relay, weak });
  }
  function privacyDenied() {
    // A failed attempt to cover the host must not leave typing enabled.
    controlling = false;
    events.notice?.("privacy");
  }
  function present(state: Ready) {
    if (closed || paused || (switching && switching.id !== state.display)) return;
    monitor = state;
    display = state.display;
    if (switching?.privacy === true && !state.privacy) privacyDenied();
    if (switching?.privacy === false && state.privacy) events.notice?.("restore");
    switching = undefined;
    blocked = false;
    deadline = 0;
    retries = 0;
    delete video.dataset.switching;
    controlling &&= state.control;
    send("control", { value: controlling });
    if (blocked || closed) return;
    events.recovering(false);
    events.ready({ ...state, audio: state.audio && !fallback });
  }
  function ping() {
    lastPing = performance.now();
    send("ping", { time: lastPing });
  }
  function goLive() {
    // Do not split a drag or modifier chord across two input transports.
    pendingLive = held.size > 0;
    if (pendingLive) return;
    handoff = true;
    rtcDeadline = performance.now() + 4000;
    send("live");
  }
  function ready(state: Ready, stream: boolean) {
    if (switching && switching.id !== state.display) {
      if (stream) send("display", switching);
      return;
    }
    if (!stream && fallback) {
      if (state.display !== display || paused || blocked || handoff) return;
      // Queue the handoff after all input on the reliable picture socket.
      // The acknowledgement must arrive over the new video connection.
      goLive();
      return;
    }
    monitor = state;
    lastPong = performance.now();
    ping();
    setQuality(quality);
    if (closed || monitor !== state) return;
    if (paused) {
      send("pause", { value: true });
      return;
    }
    if (stream) {
      send("pause", { value: false });
      if (closed || monitor !== state) return;
      probeAt = performance.now() + probeDelay;
      pictures.start(state);
    } else {
      rtcDeadline = 0;
      probeDelay = 5000;
      present(state);
    }
  }
  function receive(raw: string, stream: boolean) {
    if (closed) return;
    let m;
    try {
      m = JSON.parse(raw);
    } catch {
      return;
    }
    if (m?.type === "stopped") return fail("desktop_stopped");
    if (m?.type === "notice" && m.reason === "window" && stream === fallback)
      return events.notice?.("window");
    if (m?.type === "ready") {
      if (stream === fallback && switching && m.rejected === switching.id &&
          m.display === display) {
        if (switching.privacy) privacyDenied();
        else if (switching.privacy === false) events.notice?.("restore");
        switching = undefined;
        // The sender never replaced its source. Reuse the last valid video.
        return ready(m, stream);
      }
      if (stream) {
        clearTimeout(retry);
        ready(m, true);
      } else if (switching && switching.id !== m.display) return;
      else if (switching && switching.id !== display && frames && m.mid && m.mid === monitor?.mid)
        recover("desktop_display");
      else rtc?.ready(m, !fallback && blocked && switching?.id !== display);
      return;
    }
    if (stream && m?.type === "answer" && m.attempt === attempt && rtc) {
      const peer = rtc;
      void peer.answer(m).catch(() => {
        if (rtc === peer) closePeer();
      });
      return;
    }
    if (!stream && handoff && m?.type === "live" && monitor) {
      handoff = false;
      fallback = false;
      canvas.hidden = true;
      canvas.width = 0;
      closeSocket();
      ready(monitor, false);
      return;
    }
    if (m?.type !== "pong" || stream !== fallback || paused) return;
    lastPong = performance.now();
    if (lastPong - m.time >= desktopTiming.silent) return recover("desktop_timeout");
    if (stream) {
      if (pictures.current()) events.stats(pictures.stats(Math.round(lastPong - m.time)));
      return;
    }
    const peer = rtc;
    void peer
      ?.stats(m)
      .then(({ link, weak: pressure, frozen }) => {
        if (closed || peer !== rtc || paused || switching) return;
        if (frozen) return recover("desktop_timeout");
        const nextRelay = link.route === "connected" ? relay : link.route === "relay";
        if (relay !== nextRelay || weak !== pressure) {
          relay = nextRelay;
          weak = pressure;
          setQuality(quality);
        }
        events.stats(link);
      })
      .catch(() => {});
  }
  function newPeer() {
    const peer = videoReceiver(
      video,
      ice,
      screens,
      (state) => ready(state, false),
      (raw) => receive(raw, false),
      () => {
        if (rtc !== peer || closed) return;
        if (fallback && !handoff) closePeer();
        else if (id) recover("desktop_network");
      },
      () => {
        if (rtc !== peer || fallback || !id || paused) return;
        block();
        rtcDeadline = performance.now() + desktopTiming.silent;
      },
    );
    rtc = peer;
    return peer;
  }
  async function probe() {
    probeAt = performance.now() + probeDelay;
    probeDelay = Math.min(60000, probeDelay * 2);
    if (!window.RTCPeerConnection) return;
    const n = ++attempt;
    if (performance.now() >= renewAt) {
      const ticket = generation;
      renewAt = performance.now() + renewAfter;
      try {
        const update = await signal<{ iceServers: RTCIceServer[] | null }>(
          "ice",
          { id },
          AbortSignal.timeout(4500),
        );
        if (!closed && n === attempt) ice = update.iceServers ?? [];
      } catch {
        // A direct connection is still possible without fresh TURN credentials.
        if (n === attempt) ice = [];
      }
      if (ticket !== generation || n !== attempt || blocked || paused || closed) return;
    }
    try {
      const peer = newPeer();
      rtcDeadline = performance.now() + 12000;
      const offer = await peer.offer();
      if (peer === rtc && !closed && fallback) send("offer", { ...offer, attempt: n });
    } catch {
      if (attempt === n && fallback) closePeer();
    }
  }

  function recover(reason: string) {
    if (closed) return;
    if (!id || !frames) return fail(reason);
    if (paused) deadline = 0;
    else if (!fallback || !deadline) deadline = performance.now() + desktopTiming.recovery;
    closePeer();
    closeSocket();
    fallback = true;
    weak = relay = false;
    lastPong = 0;
    monitor = undefined;
    block();
    if (paused) return;
    const ticket = generation;
    retry = setTimeout(async () => {
      if (closed || paused || ticket !== generation) return;
      // A silent socket handshake must leave time for another route to open.
      retry = setTimeout(() => recover("desktop_timeout"), 5000);
      try {
        const ws = await openStream();
        if (closed || paused || ticket !== generation) {
          ws.close();
          return;
        }
        socket = ws;
        ws.binaryType = "arraybuffer";
        ws.onopen = () => {
          if (ws !== socket) return;
          send("attach", { id });
          send("hello", viewerFeatures);
        };
        ws.onmessage = (event) => {
          if (ws !== socket) return;
          if (typeof event.data === "string") receive(event.data, true);
          else if (!paused) pictures.receive(event.data);
        };
        ws.onclose = (event) => {
          if (ws !== socket) return;
          if (event.code === 4403 || event.code === 4404 || event.code === 1008) fail("desktop_stopped");
          else recover("desktop_network");
        };
      } catch {
        if (ticket === generation) recover("desktop_network");
      }
    }, [0, 600, 1500, 3000][Math.min(retries++, 3)]);
  }

  function tick() {
    if (closed || paused) return;
    const now = performance.now();
    if (deadline && now >= deadline) {
      if (switching && !fallback) return recover("desktop_display");
      return fail(switching ? "desktop_display" : "desktop_timeout");
    }
    if (rtcDeadline && now >= rtcDeadline) {
      if (!fallback || handoff) return recover("desktop_timeout");
      closePeer();
    }
    if (lastPong && now - lastPong >= desktopTiming.silent) return recover("desktop_timeout");
    if (lastPong && now - lastPing >= desktopTiming.heartbeat - 100) ping();
    if (fallback && monitor && !switching) {
      if (!pictures.current() && !blocked) {
        block();
        deadline = now + desktopTiming.silent;
      }
      if (!blocked && !rtc && now >= probeAt) void probe();
    }
  }
  function online() {
    if (!paused && fallback && !rtc) probeAt = performance.now();
  }
  window.addEventListener("online", online);
  function pause(value: boolean) {
    if (closed || value === paused) return;
    paused = value;
    if (value) {
      block();
      deadline = 0;
      if (fallback) {
        closePeer();
        pictures.reset();
      }
    }
    send("pause", { value });
    if (value) return;
    if (fallback) return recover("desktop_network");
    if (id && !rtc) return recover("desktop_network");
    // A background WebView can retain the last (now obsolete) video frame.
    // Resume only after the host replies and a new frame is presented.
    lastPong = 0;
    deadline = performance.now() + (id ? 8000 : 35000);
    if (id) rtcDeadline = performance.now() + desktopTiming.silent;
    send("hello", viewerFeatures);
    void video.play().catch(() => {});
  }

  async function connect() {
    const config = await signal<{ id: string; screens?: number; iceServers: RTCIceServer[] | null }>(
      "prepare",
      {},
      abort.signal,
    );
    if (closed) return;
    ice = config.iceServers ?? [];
    screens = config.screens || 1;
    let offer: DesktopDescription = { sdp: "" };
    try {
      offer = await newPeer().offer();
    } catch {
      closePeer();
    }
    if (closed) return;
    const answer = await signal<DesktopDescription & { id: string; frames?: boolean }>(
      "offer",
      { id: config.id, ...offer, frames: true },
      abort.signal,
    );
    if (closed) {
      void signal("close", { id: answer.id }).catch(() => {});
      return;
    }
    id = answer.id;
    frames = !!answer.frames;
    const noPaths = [offer, answer].every((d) => !d.candidates?.length && !d.sdp?.includes("a=candidate:"));
    if (!rtc || !answer.sdp || (frames && noPaths)) return recover("desktop_network");
    rtcDeadline = performance.now() + (frames ? 7500 : 25000);
    const peer = rtc;
    try {
      await peer.answer(answer);
    } catch {
      if (peer === rtc) recover("desktop_network");
    }
  }
  void connect().catch((error) => {
    const message = String(error?.message ?? error);
    fail(message.match(/desktop_[a-z]+/)?.[0] ?? "desktop_network");
  });

  function input(event: Input) {
    if (closed || blocked || handoff || !controlling || paused || !display || switching) return;
    if (!lastPong || performance.now() - lastPong >= desktopTiming.silent) return recover("desktop_timeout");
    const fast = event.type === "move";
    if (!fallback) return send(event.type, event, fast);
    const serial = pictures.current();
    if (!serial) return reset();
    if (event.type === "key" || event.type === "button") {
      const key = event.type === "key" ? event.code : "button" + event.button;
      if (event.down) held.add(key);
      else held.delete(key);
    }
    send(event.type, { ...event, serial }, fast);
    if (pendingLive && !held.size) goLive();
  }
  function key(code: string, down: boolean) {
    input({ type: "key", code, down });
  }
  function changeDisplay(id: string, privacy?: boolean) {
    if (closed || paused || blocked || handoff || !display || !id) return;
    const viewport = id === virtualScreen ? events.viewport?.() ?? video.getBoundingClientRect() : undefined;
    block();
    if (fallback) {
      closePeer();
      pictures.reset();
    }
    switching = { id, width: viewport?.width, height: viewport?.height, privacy };
    deadline = performance.now() + 12000;
    send("display", switching);
  }
  return {
    close,
    reset,
    pause,
    setQuality,
    key,
    select(id: string) {
      if (id === display || id === virtualScreen || !monitor?.displays.some((d) => d.id === id)) return;
      changeDisplay(id);
    },
    privacy(value: boolean) {
      if (!monitor || monitor.privacy === undefined || monitor.privacy === value || (value && !controlling)) return;
      changeDisplay(monitor.privacyTarget ?? display, value);
    },
    moveWindow() {
      if (monitor?.privacy && display === virtualScreen) input({ type: "move-window" });
    },
    control(value: boolean) {
      controlling = !!monitor?.control && value;
      if (!blocked) send("control", { value: controlling });
      if (!controlling) reset();
    },
    shortcut(codes: string[]) {
      for (const code of codes) key(code, true);
      for (const code of [...codes].reverse()) key(code, false);
    },
    text(text: string) {
      for (let i = 0; i < text.length; ) {
        let end = Math.min(text.length, i + 4096);
        if (end < text.length && /[\uD800-\uDBFF]/.test(text[end - 1])) end--;
        input({ type: "text", text: text.slice(i, end) });
        i = end;
      }
    },
    move(point: Point) {
      input({ type: "move", ...point, seq: ++seq });
    },
    button(point: Point, button: number, down: boolean) {
      input({ type: "button", ...point, button, down, seq: ++seq });
    },
    wheel(dx: number, dy: number) {
      input({ type: "wheel", dx, dy });
    },
  };
}
export type DesktopSession = ReturnType<typeof desktopSession>;
