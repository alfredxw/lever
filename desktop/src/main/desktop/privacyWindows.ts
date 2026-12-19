import type { BrowserWindow, Rectangle } from "electron";
import type { ChildProcess } from "node:child_process";
import { release } from "node:os";

type InputPipe = Pick<ChildProcess, "stdin" | "stdout">;

const exitKey = "Control+Alt+Shift+F10";
export const windowsPrivacySupported =
  process.platform === "win32" && Number(release().split(".")[2]) >= 19041;

// Electron's setContentProtection has no result. Check the actual compositor
// setting of our own windows over the already-open local input pipe.
function verify(pipe: InputPipe, handles: number[]) {
  return new Promise<boolean | undefined>((resolve) => {
    const { stdin, stdout } = pipe;
    if (!stdin?.writable || !stdout?.readable || !handles.every(Number.isSafeInteger))
      return resolve(false);
    function reply(data?: Buffer) {
      clearTimeout(timeout);
      stdout?.off("data", reply);
      stdout?.off("close", reply);
      resolve(data && data.length === 1 && data[0] === 1);
    }
    const timeout = setTimeout(() => reply(), 2000);
    stdout.once("data", reply);
    stdout.once("close", reply);
    stdin.write(JSON.stringify({ kind: "verify-privacy", handles }) + "\n");
  });
}

function coversDisplay(win: BrowserWindow, bounds: Rectangle) {
  if (win.isDestroyed() || !win.isVisible() || !win.isAlwaysOnTop()) return false;
  const rect = win.getBounds();
  return (
    rect.x === bounds.x &&
    rect.y === bounds.y &&
    rect.width === bounds.width &&
    rect.height === bounds.height
  );
}

export function windowsPrivacy(
  {
    BrowserWindow,
    globalShortcut,
    screen,
  }: Pick<typeof import("electron"), "BrowserWindow" | "globalShortcut" | "screen">,
  indicator: BrowserWindow,
  pipe: InputPipe,
  zh: boolean,
  stop: () => void,
) {
  let covers: BrowserWindow[] = [];
  let registered = false;
  let closed = false;
  let verified = false;
  const caption = zh
    ? "Lever 正在共享 · 按 Ctrl + Alt + Shift + F10 断开并恢复屏幕"
    : "Lever is sharing · Press Ctrl + Alt + Shift + F10 to stop and restore this screen";
  const page = `<!doctype html><meta charset="utf-8">
    <meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'">
    <style>body{background:#000;color:#ddd;display:grid;height:100vh;margin:0;place-items:center;font:15px system-ui}</style>
    <body>${caption}</body>`;

  function clear() {
    verified = false;
    if (registered) globalShortcut.unregister(exitKey);
    registered = false;
    const old = covers;
    covers = [];
    for (const win of old) if (!win.isDestroyed()) win.destroy();
  }
  async function set(enabled: boolean) {
    if (closed) return false;
    if (!enabled) {
      clear();
      return true;
    }
    if (registered) return verified;
    try {
      registered = globalShortcut.register(exitKey, stop);
      if (!registered) return false;
      const monitors = screen.getAllDisplays();
      if (!monitors.length || monitors.length > 8) return false;
      for (const display of monitors) {
        const win = new BrowserWindow({
          ...display.bounds,
          frame: false,
          show: false,
          focusable: false,
          skipTaskbar: true,
          resizable: false,
          movable: false,
          minimizable: false,
          hasShadow: false,
          transparent: true,
          alwaysOnTop: true,
          enableLargerThanScreen: true,
          webPreferences: {
            sandbox: true,
            contextIsolation: true,
            nodeIntegration: false,
            devTools: false,
          },
        });
        covers.push(win);
        win.setBounds(display.bounds);
        // Establish the layered window style before requesting capture exclusion.
        win.setIgnoreMouseEvents(true);
        win.setContentProtection(true);
        const interrupted = () => {
          if (covers.includes(win)) stop();
        };
        const check = () => {
          if (verified && !coversDisplay(win, display.bounds)) interrupted();
        };
        win.on("move", check);
        win.on("resize", check);
        win.on("closed", interrupted);
        win.on("hide", interrupted);
        win.on("minimize", interrupted);
        win.on("always-on-top-changed", (_, onTop) => {
          if (!onTop) interrupted();
        });
        win.webContents.on("render-process-gone", interrupted);
        win.webContents.on("unresponsive", interrupted);
      }
      await Promise.all(
        covers.map((win) =>
          win.loadURL("data:text/html;charset=utf-8," + encodeURIComponent(page)),
        ),
      );
      if (closed) return false;
      for (const win of covers) win.showInactive();
      indicator.moveTop();
      const handles = covers.map((win) => {
        const handle = win.getNativeWindowHandle();
        return handle.length === 4 ? handle.readUInt32LE() : Number(handle.readBigUInt64LE());
      });
      const excluded = await verify(pipe, handles);
      // Don't let a late pipe reply attest to a different set of windows.
      if (excluded === undefined) closed = true;
      if (!excluded || closed) return false;
      verified =
        covers.length === monitors.length &&
        covers.every((win, i) => coversDisplay(win, monitors[i].bounds));
      return verified;
    } catch {
      return false;
    } finally {
      if (!verified) clear();
    }
  }
  return {
    set,
    get active() {
      return registered;
    },
    close() {
      closed = true;
      clear();
    },
  };
}
