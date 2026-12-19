// Runs only in the isolated preload world of the local sharing indicator.
// The page itself has no scripts, Node integration or IPC bridge.
import { ipcRenderer } from "electron";
import { desktopTiming, virtualScreen, type DesktopDescription } from "../../shared/desktopRTC";
import type { Quality } from "../../shared/desktopQuality";
import { desktopSender } from "./sender";
import { pictureSource } from "./pictures";
import type { Share } from "./protocol";

let stopped = false;
function stop(error?: string, viewerLeft = false) {
  if (stopped) return;
  stopped = true;
  ipcRenderer.send("desktop:end", error, viewerLeft);
}
const disconnected = () => stop(undefined, true);

ipcRenderer.once("desktop:start", (_, share: Share) => {
  const label = document.querySelector("span")!;
  const button = document.querySelector("button")!;
  button.textContent = share.zh ? "断开" : "Stop";
  button.onclick = () => stop();
  const system = share.type === "system";
  const describe = (control: boolean) => {
    const action = share.zh
      ? system
        ? "系统登录"
        : control
          ? "正在控制"
          : "正在查看"
      : system
        ? "System login"
        : control
          ? "Controlling"
          : "Viewing";
    label.textContent = label.title = action + " · " + share.device;
  };
  describe(false);
  if (!system) void stream(share, describe).catch(() => stop("capture"));
});

async function capture(source: string, audio: boolean) {
  const desktop = { chromeMediaSource: "desktop", chromeMediaSourceId: source };
  return navigator.mediaDevices.getUserMedia({
    video: {
      mandatory: { ...desktop, maxFrameRate: 60 },
    } as MediaTrackConstraints,
    audio: audio
      ? ({
          mandatory: { chromeMediaSource: "desktop" },
        } as MediaTrackConstraints)
      : false,
  });
}

async function stream(share: Share, describe: (control: boolean) => void) {
  const displays = share.displays.map(({ id, name }) => ({ id, name }));
  const independent = share.privacy === "independent";
  const targets = independent
    ? [...share.displays, { id: virtualScreen, source: "", name: "" }]
    : share.displays;
  let physical = share.displays[0];
  let current = physical;
  let switching = false;
  let canShield = false;
  let privacy = false;
  let moving = false;
  let controlling = false;
  let pausedSince = 0;
  let seq = 0;
  let lastPing = Date.now();
  let ready = false;
  let quality: Quality = "balanced";
  let relay = false;
  let weak = false;
  let rtc: ReturnType<typeof desktopSender> | undefined;
  let channel = "";
  let pictures: ReturnType<typeof pictureSource> | undefined;

  const media = await capture(current.source, share.audio).catch((err) => {
    if (!share.audio) throw err;
    return capture(current.source, false);
  });
  let [track] = media.getVideoTracks();
  const [audioTrack] = media.getAudioTracks();
  const reset = () => ipcRenderer.send("desktop:input", { type: "reset" });
  const control = (value: boolean) => {
    controlling = value && share.input;
    if (!controlling) reset();
    describe(controlling);
  };
  const send = (message: object) => {
    if (channel) ipcRenderer.send("desktop:stream", channel, JSON.stringify(message));
    else rtc?.send(message);
  };
  const capabilities = () => ({
    type: "ready",
    control: share.input,
    display: current.id,
    mid: rtc?.mid,
    privacy: canShield ? privacy : undefined,
    privacyTarget: canShield && independent ? (privacy ? physical.id : virtualScreen) : undefined,
    displays: independent && privacy ? [] : displays,
    audio: !!audioTrack,
  });
  const tune = () => rtc?.tune(quality, relay, weak, !!pausedSince);
  const clearPictures = () => {
    pictures?.close();
    pictures = undefined;
  };
  ipcRenderer.once("desktop:stop", () => {
    stopped = true;
    send({ type: "stopped" });
    clearPictures();
    track.stop();
    audioTrack?.stop();
  });
  const setupTrack = (video: MediaStreamTrack) => {
    video.contentHint = "detail";
    video.onended = () => {
      // Returning from the private display destroys its capture source.
      if (video === track && !(switching && current.id === virtualScreen)) stop("capture");
    };
    video.onmute = reset;
  };
  setupTrack(track);
  ipcRenderer.on("desktop:ice", (_, servers: RTCIceServer[]) => {
    share.iceServers = servers;
  });

  function dropRTC() {
    rtc?.close();
    rtc = undefined;
    if (!channel) control(false);
  }
  async function negotiate(offer: DesktopDescription, attempt?: number) {
    dropRTC();
    const sender = desktopSender(
      share.iceServers,
      (data, fast) => receive(data, fast, false),
      () => {
        if (sender !== rtc) return;
        dropRTC();
        // A broken transport is not the end of the desktop lease. The
        // heartbeat below still bounds recovery and lock-on-disconnect.
        if (!share.frames) disconnected();
      },
      () => {
        if (!channel) reset();
      },
    );
    rtc = sender;
    try {
      const answer = await sender.answer(offer, track, targets.indexOf(current), audioTrack);
      if (rtc !== sender || stopped) return;
      if (attempt === undefined) ipcRenderer.send("desktop:answer", { ...answer, frames: share.frames });
      else send({ type: "answer", attempt, ...answer });
      void tune();
    } catch {
      if (rtc !== sender || stopped) return;
      dropRTC();
      if (attempt === undefined) {
        if (share.frames) ipcRenderer.send("desktop:answer", { frames: true });
        else stop("capture");
      }
    }
  }

  async function replacement(display: Share["displays"][number], width: number, height: number) {
    let expired = false;
    let timer: ReturnType<typeof setTimeout> | undefined;
    async function open() {
      const source = display.id === virtualScreen
        ? await ipcRenderer.invoke("desktop:virtual", width, height)
        : display.source;
      if (!source || expired || pausedSince || stopped) return;
      const [next] = (await capture(source, false)).getVideoTracks();
      if (expired || pausedSince || stopped) {
        next?.stop();
        return;
      }
      return next;
    }
    // Both the OS source list and the media permission request can stall.
    // A late result must not replace the user's still-working capture.
    try {
      return await Promise.race([
        open(),
        new Promise<undefined>((resolve) => {
          timer = setTimeout(() => {
            expired = true;
            resolve(undefined);
          }, 8000);
        }),
      ]);
    } finally {
      clearTimeout(timer);
    }
  }

  async function select(id: string, width: number, height: number, shield?: boolean) {
    const display = targets.find((d) => d.id === id);
    if (!display || switching || pausedSince || stopped) return;
    // An ordinary screen change must never create a private display or lift a cover.
    if (independent && (privacy || id === virtualScreen || shield !== undefined)) {
      if (!canShield || shield !== (id === virtualScreen)) return;
      if (!shield && display !== physical) return;
    }
    if (display === current && (shield === undefined || shield === privacy)) {
      send(capabilities());
      return;
    }
    switching = true;
    reset();
    clearPictures();
    let next: MediaStreamTrack | undefined;
    let committed = false;
    try {
      if (display !== current) {
        next = await replacement(display, width, height);
        if (!next || next.readyState === "ended") throw new Error("display");
        committed = await ipcRenderer.invoke("desktop:display", id, shield);
        if (!committed || stopped) throw new Error("display");
        setupTrack(next);
        if (channel) dropRTC(); // discard a probe for the old monitor
        await rtc?.replace(next, targets.indexOf(display));
        if (stopped) return next.stop();
        track.stop();
        track = next;
        next = undefined;
        current = display;
        if (id !== virtualScreen) physical = current;
        if (independent) privacy = id === virtualScreen;
        await tune();
      }
      if (!independent && shield !== undefined && shield !== privacy && !pausedSince && !stopped) {
        const ok = await ipcRenderer.invoke("desktop:privacy", shield).catch(() => false);
        if (ok) privacy = shield;
      }
      if (stopped) return;
      if (track.readyState === "ended") return stop("capture");
      send(capabilities());
    } catch {
      next?.stop();
      if (stopped) return;
      if (committed || track.readyState === "ended" || !independent || shield === undefined)
        return stop("capture");
      if (id === virtualScreen) ipcRenderer.send("desktop:cancel-virtual");
      // The prior capture, covers and input map are intact.
      send({ ...capabilities(), rejected: id });
    } finally {
      switching = false;
    }
  }

  function receive(raw: unknown, fast: boolean, viaStream: boolean) {
    if (stopped || typeof raw !== "string" || raw.length > 128 * 1024) return;
    let m;
    try {
      m = JSON.parse(raw);
    } catch {
      return;
    }
    if (!m || (fast && m.type !== "move")) return;
    // The replacement peer may report its first decoded frame while the
    // picture socket is still live. Never handle input on both transports.
    if (!viaStream && channel) {
      if (m.type === "hello") rtc?.send(capabilities());
      return;
    }
    if (viaStream && m.type === "live") {
      if (rtc?.connected && m.display === current.id && !switching && !pausedSince) {
        channel = "";
        clearPictures();
        control(false);
        if (audioTrack) audioTrack.enabled = true;
        rtc.send({ type: "live" });
      }
      return;
    }
    if (viaStream && m.type === "offer") {
      if (
        !switching &&
        !pausedSince &&
        Number.isSafeInteger(m.attempt) &&
        typeof m.sdp === "string" &&
        m.sdp.startsWith("v=0") &&
        Array.isArray(m.candidates) &&
        m.candidates.length <= 128
      )
        void negotiate(m, m.attempt).catch(() => {});
      return;
    }
    if (raw.length > 32768) return;
    switch (m.type) {
      case "hello":
        canShield ||= !!share.privacy && m.privacyScreen === true;
        ready = true;
        lastPing = Date.now();
        if (!switching) send(capabilities());
        return;
      case "ping": {
        lastPing = Date.now();
        const peer = rtc;
        const pong = { type: "pong", time: m.time, muted: track.muted };
        if (channel || !peer || pausedSince) send(pong);
        else
          void peer
            .encoded()
            .then((encoded) => {
              if (rtc === peer) peer.send({ ...pong, encoded });
            })
            .catch(() => peer.send(pong));
        return;
      }
      case "frame": {
        if (!channel || switching || pausedSince || m.display !== current.id) return;
        const key = channel;
        const source = (pictures ??= pictureSource(track));
        void source
          .capture(quality, m.serial, m.base, (data) => {
            ipcRenderer.send("desktop:stream", key, data);
          })
          .catch(() => {
            if (pictures === source) clearPictures();
          });
        return;
      }
      case "close":
        disconnected();
        return;
      case "display":
        if (Date.now() - lastPing < desktopTiming.silent)
          void select(m.id, m.width, m.height,
            canShield && typeof m.privacy === "boolean" ? m.privacy : undefined);
        return;
      case "pause":
        if (pausedSince && m.value === false) lastPing = Date.now();
        pausedSince = m.value === true ? pausedSince || Date.now() : 0;
        if (pausedSince) {
          control(false);
          clearPictures();
        }
        void tune();
        if (audioTrack) audioTrack.enabled = !pausedSince && !channel;
        return;
      case "quality":
        if (m.value !== "balanced" && m.value !== "low" && m.value !== "high") return;
        quality = m.value;
        relay = m.relay === true;
        weak = m.weak === true;
        void tune();
        return;
      case "control":
        control(m.value === true && !pausedSince);
        return;
      case "reset":
        reset();
        return;
    }
    if (
      !controlling ||
      moving ||
      switching ||
      pausedSince ||
      track.muted ||
      m.display !== current.id ||
      Date.now() - lastPing > desktopTiming.silent ||
      (!viaStream && !rtc?.connected)
    )
      return;
    if (viaStream && !pictures?.fresh(m.serial)) {
      reset();
      return;
    }
    if (m.type === "move-window") {
      if (current.id !== virtualScreen) return;
      moving = true;
      reset();
      void ipcRenderer.invoke("desktop:move-window").catch(() => false).then((ok) => {
        moving = false;
        if (!ok) send({ type: "notice", reason: "window" });
      });
      return;
    }
    if (m.type === "move" || m.type === "button") {
      // Motion can overtake the reliable button channel. Dropping a late
      // release here would leave a button held on the host.
      if (!Number.isSafeInteger(m.seq) || (m.type === "move" && m.seq <= seq)) return;
      seq = Math.max(seq, m.seq);
    }
    ipcRenderer.send("desktop:input", m);
  }

  ipcRenderer.on("desktop:stream", (_, key: string, data?: string | null) => {
    if (stopped) return;
    if (data === undefined) {
      dropRTC();
      control(false);
      clearPictures();
      channel = key;
      if (audioTrack) audioTrack.enabled = false;
    } else if (channel === key) {
      if (data === null) {
        clearPictures();
        channel = "";
        dropRTC();
      } else receive(data, false, true);
    }
  });
  setInterval(() => {
    // A background receiver may be suspended even if the socket stays open.
    const age = Date.now() - (pausedSince || lastPing);
    if (age > (pausedSince ? 65000 : ready ? desktopTiming.hostDisconnect : 30000)) disconnected();
    else if (controlling && !pausedSince && age > desktopTiming.silent) control(false);
  }, 1000);
  if (share.sdp) await negotiate(share);
  else ipcRenderer.send("desktop:answer", { frames: true });
}
