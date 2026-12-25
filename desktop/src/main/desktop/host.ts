import {
  BrowserWindow,
  desktopCapturer,
  type Display,
  globalShortcut,
  powerMonitor,
  powerSaveBlocker,
  screen,
  systemPreferences,
} from "electron";
import { spawn, type ChildProcess } from "node:child_process";
import { join } from "node:path";
import WebSocket from "ws";
import { desktopStream } from "./stream";
import { inputSession, type NativeEvent } from "./input";
import { windowsPrivacy, windowsPrivacySupported } from "./privacyWindows";
import { virtualDisplay, type VirtualDriver } from "./virtual";
import { virtualScreen, type DesktopDescription } from "../../shared/desktopRTC";
import type { Command, DesktopPolicy, Share } from "./protocol";

const mac = process.platform === "darwin";
const screenSources = () => desktopCapturer.getSources({
  types: ["screen"],
  thumbnailSize: { width: 0, height: 0 },
});

export function desktopHost(binary: string, zh: () => boolean) {
  let socket: WebSocket | undefined;
  let reconnect: ReturnType<typeof setTimeout> | undefined;
  let policy: DesktopPolicy = { mode: "off", audio: false, system: false, lockOnDisconnect: false, allowPrivacy: false };
  let locked = powerMonitor.getSystemIdleState(1) === "locked";
  let inactive = false;
  type ActiveSession = {
    id: string;
    system: boolean;
    control: boolean;
    stream?: ReturnType<typeof desktopStream>;
    virtual?: ReturnType<typeof virtualDisplay>;
    curtain?: ReturnType<typeof windowsPrivacy>;
    displays: Set<number>;
    close: (viewerLeft: boolean) => void;
  };
  let active: ActiveSession | undefined;
  let driver: VirtualDriver | undefined;
  let addon: {
    post: (event: NativeEvent) => void;
    requestCapture: () => boolean;
    wakeDisplay: () => void;
  } | undefined;
  if (mac) {
    try {
      addon = require("./input_darwin.node");
    } catch {
      /* View only. */
    }
    if (!process.mas) {
      try {
        const native: VirtualDriver = require("./display_darwin.node");
        if (native.available) driver = native;
      } catch {
        /* Ordinary displays remain available. */
      }
    }
  }

  function send(message: unknown) {
    if (socket?.readyState === WebSocket.OPEN)
      socket.send(JSON.stringify(message));
  }
  function capabilities() {
    const screens = screen.getAllDisplays().length;
    const virtualDisplay = !!driver && screens < 8;
    return {
      locked: locked || inactive,
      screens,
      virtualDisplay,
      privacySupported: virtualDisplay || (windowsPrivacySupported && screens <= 8),
      capture:
        !mac || systemPreferences.getMediaAccessStatus("screen") === "granted",
      input: mac
        ? !!addon && systemPreferences.isTrustedAccessibilityClient(false)
        : process.platform === "win32",
    };
  }
  function report() {
    send({ type: "status", caps: capabilities() });
  }
  function end(error?: string, viewerLeft = false) {
    const session = active;
    if (!session) return;
    active = undefined;
    session.close(viewerLeft);
    if (error) send({ type: "answer", id: session.id, error });
    send({ type: "stop", id: session.id });
  }
  const lock = () => {
    locked = true;
    if (!active?.system) end("locked");
    report();
  };
  const unlock = () => {
    locked = false;
    report();
  };
  const leaveUser = () => {
    inactive = true;
    if (!active?.system) end("locked");
    report();
  };
  const returnUser = () => {
    inactive = false;
    report();
  };
  const added = (_event: unknown, display: Display) => {
    const privateId = active?.virtual?.activeId;
    if (active?.curtain?.active || (privateId !== undefined && privateId !== display.id)) end("display");
    report();
  };
  const changed = (_event: unknown, display: Display) => {
    // Removing a provisional display (or a previous session's late removal)
    // is not a topology change to any screen offered by this session.
    if (active && !active.system && (
      active.displays.has(display.id) || active.virtual?.activeId === display.id || active.curtain?.active
    )) end("display");
    report();
  };
  const suspend = () => end();
  const metrics = (event: unknown, display: Display, keys: string[]) => {
    if (keys.some((key) => key !== "workArea")) changed(event, display);
  };
  powerMonitor.on("lock-screen", lock);
  powerMonitor.on("unlock-screen", unlock);
  powerMonitor.on("suspend", suspend);
  if (mac) powerMonitor.on("user-did-resign-active", leaveUser);
  if (mac) powerMonitor.on("user-did-become-active", returnUser);
  screen.on("display-added", added);
  screen.on("display-removed", changed);
  screen.on("display-metrics-changed", metrics);

  async function start(msg: Command) {
    const system = msg.type === "system";
    const caps = capabilities();
    if (
      active ||
      policy.mode === "off" ||
      (system ? !policy.system : caps.locked || !caps.capture)
    ) {
      send({
        type: "answer",
        id: msg.id,
        error: caps.locked ? "locked" : "capture",
      });
      send({ type: "stop", id: msg.id });
      return;
    }
    let win: BrowserWindow | undefined;
    let pipe: ChildProcess | undefined;
    let input: ReturnType<typeof inputSession> | undefined;
    let usedInput = false;
    let checkDisplay: ReturnType<typeof setInterval> | undefined;
    const control =
      !system && policy.mode === "control" && msg.policy?.mode === "control" && caps.input;
    const privacy = control && caps.privacySupported && policy.allowPrivacy && msg.policy?.allowPrivacy === true;
    const blocker = powerSaveBlocker.start("prevent-display-sleep");
    const session: ActiveSession = {
      id: msg.id,
      system,
      control,
      displays: new Set(screen.getAllDisplays().map((d) => d.id)),
      virtual: privacy && caps.virtualDisplay && driver
        ? virtualDisplay(driver, () => screen.getAllDisplays(), screenSources)
        : undefined,
      close: (viewerLeft: boolean) => {
        clearInterval(checkDisplay);
        session.stream?.close();
        input?.reset();
        if (viewerLeft && usedInput && policy.lockOnDisconnect && !locked && !inactive && capabilities().input)
          input?.lock();
        session.curtain?.close();
        pipe?.stdin?.end();
        session.virtual?.close();
        const indicator = win;
        if (indicator && !indicator.isDestroyed()) {
          // Revoke input synchronously. Give the isolated sender one task
          // to stop its tracks and tell the viewer before tearing it down.
          if (!indicator.webContents.isDestroyed())
            indicator.webContents.send("desktop:stop");
          setTimeout(() => {
            if (!indicator.isDestroyed()) indicator.destroy();
          }, 100);
        }
        if (powerSaveBlocker.isStarted(blocker)) powerSaveBlocker.stop(blocker);
      },
    };
    active = session;
    const finish = (error?: string, viewerLeft = false) => {
      if (active === session) end(error, viewerLeft);
    };
    try {
      addon?.wakeDisplay();
      if (!mac) {
        const helper = spawn(binary, ["--desktop-input"], {
          stdio: ["pipe", "pipe", "ignore"],
          windowsHide: true,
        });
        if (control) {
          pipe = helper;
          helper.on("error", () => finish("input"));
          helper.stdin.on("error", () => finish("input"));
          helper.on("exit", () => finish("input"));
        } else {
          // Reset the display idle timer only. No input pipe for view or
          // system sessions. A failed wake request must not block viewing.
          helper.on("error", () => {});
          helper.stdin.on("error", () => {});
          helper.stdin.end();
        }
      }
      const primary = screen.getPrimaryDisplay();
      const sources = system ? [] : await screenSources();
      if (active !== session) return;
      const displays = screen
        .getAllDisplays()
        .sort(
          (a, b) => Number(b.id === primary.id) - Number(a.id === primary.id),
        )
        .flatMap((d) => {
          const source = sources.find((s) => s.display_id === String(d.id));
          return source
            ? [
                {
                  id: String(d.id),
                  source: source.id,
                  name: d.label || source.name,
                },
              ]
            : [];
        });
      if (!system && !displays.length) {
        finish("display");
        return;
      }
      function post(event: NativeEvent) {
        if (event.down || event.kind === "text" || event.kind === "wheel") usedInput = true;
        if (mac) {
          addon?.post(event);
          return;
        }
        if (event.kind === "move" || event.kind === "button") {
          Object.assign(
            event,
            screen.dipToScreenPoint({ x: event.x!, y: event.y! }),
          );
        }
        if (!pipe?.stdin?.writable) return;
        if (pipe.stdin.writableLength > 65536) {
          finish("input");
          return;
        }
        pipe.stdin.write(JSON.stringify(event) + "\n");
      }
      const virtual = session.virtual;
      for (const display of displays) session.displays.add(Number(display.id));
      const allowed = () => active === session && !locked && !inactive && policy.mode === "control";
      let physical = "";
      function select(id: string, shield?: boolean) {
        if (active !== session || locked || inactive) return false;
        if (id === virtualScreen) {
          if (!virtual || !allowed() || !policy.allowPrivacy || shield !== true) return false;
          const display = virtual.activate(zh()
            ? "Lever 正在共享 · 断开并恢复本机屏幕"
            : "Lever is sharing · Stop and restore this screen");
          if (!display) return false;
          input?.reset();
          input = inputSession(mac, display.bounds, post);
          // Local Stop and topology changes must work during a transport outage.
          checkDisplay = setInterval(() => {
            if (!virtual.valid()) finish("display");
          }, 250);
          return true;
        }
        if (!displays.some((d) => d.id === id)) return false;
        const display = screen.getAllDisplays().find((d) => String(d.id) === id);
        if (!display) return false;
        if (virtual?.activeId !== undefined) {
          if (id !== physical || shield !== false) return false;
          if (!virtual.restore()) {
            finish("display");
            return false;
          }
          clearInterval(checkDisplay);
        }
        input?.reset();
        input = control ? inputSession(mac, display.bounds, post) : undefined;
        physical = id;
        return true;
      }
      if (control) select(displays[0].id);
      const area = primary.workArea;
      win = new BrowserWindow({
        x: area.x + Math.round((area.width - 358) / 2),
        y: area.y + 10,
        width: 358,
        height: 48,
        frame: false,
        show: false,
        resizable: false,
        alwaysOnTop: true,
        skipTaskbar: true,
        maximizable: false,
        minimizable: false,
        fullscreenable: false,
        webPreferences: {
          preload: join(__dirname, "share.cjs"),
          sandbox: true,
          contextIsolation: true,
          nodeIntegration: false,
          backgroundThrottling: false,
          partition: "lever-desktop-share",
          devTools: false,
        },
      });
      win.setVisibleOnAllWorkspaces(true, { visibleOnFullScreen: true });
      win.setContentProtection(true);
      win.on("closed", () => finish());
      const wc = win.webContents;
      if (!system && msg.frames) session.stream = desktopStream(wc);
      wc.setWindowOpenHandler(() => ({ action: "deny" }));
      wc.on("will-navigate", (event) => event.preventDefault());
      wc.on("render-process-gone", () => finish("capture"));
      wc.on("unresponsive", () => finish("capture"));
      wc.ipc.on("desktop:answer", (_, description: DesktopDescription) => {
        if (active === session)
          send({ ...description, type: "answer", id: session.id });
      });
      wc.ipc.on("desktop:end", (_, error?: string, viewerLeft?: boolean) => finish(error, viewerLeft));
      wc.ipc.handle("desktop:display", (_, id: string, shield?: boolean) => select(id, shield));
      if (virtual) {
        wc.ipc.handle("desktop:virtual", (_, width: number, height: number) => {
          if (allowed() && policy.allowPrivacy) return virtual.open(width, height);
        });
        wc.ipc.on("desktop:cancel-virtual", () => virtual.cancel());
        wc.ipc.handle("desktop:move-window", () => {
          if (!allowed() || !policy.allowPrivacy) return false;
          const moved = virtual.moveFocused();
          usedInput ||= moved;
          return moved;
        });
      }
      if (privacy && windowsPrivacySupported && pipe) {
        const curtain = windowsPrivacy(
          { BrowserWindow, globalShortcut, screen }, win, pipe, zh(), () => finish(),
        );
        session.curtain = curtain;
        wc.ipc.handle("desktop:privacy", (_, enabled: boolean) => {
          if (!allowed() || !policy.allowPrivacy || typeof enabled !== "boolean") return false;
          input?.reset();
          return curtain.set(enabled);
        });
      }
      wc.ipc.on("desktop:input", (_, event) => {
        if (active === session && !locked && !inactive && control) input?.handle(event);
      });
      await win.loadFile(join(__dirname, "share.html"));
      if (active !== session) return;
      win.showInactive();
      if (system) send({ type: "answer", id: session.id });
      wc.send("desktop:start", {
        ...msg,
        zh: zh(),
        input: control,
        privacy: virtual ? "independent" : session.curtain ? "overlay" : undefined,
        audio: policy.audio && !mac,
        displays,
      } satisfies Share);
    } catch {
      finish("capture");
    }
  }
  function command(msg: Command, endpoint: URL, headers: Record<string, string>) {
    if (msg.type === "stream" || msg.type === "ice") {
      if (!active || active.id !== msg.id || locked || inactive) return;
      if (msg.type === "ice") active.stream?.ice(msg.iceServers ?? []);
      else if (msg.channel) active.stream?.open(msg.channel, endpoint, headers);
      return;
    }
    if (msg.type === "stop" || msg.type === "disconnect") {
      if (msg.id === active?.id) end(undefined, msg.type === "disconnect");
      return;
    }
    if (msg.type === "policy" || msg.type === "configure") {
      if (!msg.policy) return;
      policy = msg.policy;
      if (mac && msg.type === "configure" && policy.mode !== "off") {
        if (!capabilities().capture && addon) addon.requestCapture();
        if (policy.mode === "control" && capabilities().capture)
          systemPreferences.isTrustedAccessibilityClient(true);
      }
      report();
      return;
    }
    if (msg.type === "offer" || msg.type === "system") void start(msg);
  }
  function disconnect() {
    clearTimeout(reconnect);
    end();
    const old = socket;
    socket = undefined;
    old?.terminate();
  }
  function attach(url: string, headers: Record<string, string>) {
    disconnect();
    if (!mac && process.platform !== "win32") return;
    const endpoint = new URL("/api/remote-desktop/shell", url);
    endpoint.protocol = "ws:";
    const ws = new WebSocket(endpoint, {
      headers,
      handshakeTimeout: 5000,
      maxPayload: 128 * 1024,
    });
    socket = ws;
    let lastPing = Date.now();
    const timer = setInterval(() => {
      if (Date.now() - lastPing > 12000) {
        ws.terminate();
        return;
      }
      if (!active) return;
      const caps = capabilities();
      if (!active.system) {
        if (!caps.capture) end("capture");
        else if (active.control && !caps.input) end("input");
      }
      if (policy.mode !== "off") send({ type: "status", caps });
    }, 4000);
    ws.on("ping", () => {
      lastPing = Date.now();
    });
    ws.on("message", (raw) => {
      if (ws !== socket) return;
      try {
        command(JSON.parse(raw.toString()), endpoint, headers);
      } catch {
        ws.terminate();
      }
    });
    ws.on("error", () => ws.terminate());
    ws.on("close", () => {
      clearInterval(timer);
      if (ws !== socket) return;
      socket = undefined;
      end();
      reconnect = setTimeout(() => attach(url, headers), 3000);
    });
  }
  return {
    attach,
    disconnect,
    dispose() {
      disconnect();
      powerMonitor.off("lock-screen", lock);
      powerMonitor.off("unlock-screen", unlock);
      powerMonitor.off("suspend", suspend);
      if (mac) powerMonitor.off("user-did-resign-active", leaveUser);
      if (mac) powerMonitor.off("user-did-become-active", returnUser);
      screen.off("display-added", added);
      screen.off("display-removed", changed);
      screen.off("display-metrics-changed", metrics);
    },
  };
}
