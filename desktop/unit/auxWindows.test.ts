import assert from "node:assert/strict";
import { EventEmitter } from "node:events";
import { readFileSync } from "node:fs";
import { createRequire } from "node:module";
import { resolve } from "node:path";
import test from "node:test";
import { buildSync } from "esbuild";
import type { AuxiliaryWindowManager } from "../src/main/auxWindows.ts";
import {
  AUXILIARY_WINDOW_DEFAULTS,
  auxiliaryWindowURL,
  computeAuxiliaryWindowBounds,
  validateAuxiliaryWindowRequest,
} from "../src/shared/validation.ts";

function loadWindowManagers(electron: object) {
  const bundle = buildSync({
    stdin: {
      contents: `export { AuxiliaryWindowManager } from "./auxWindows";
        export { allowDiscard, confirmWindowsUpdate } from "./window";`,
      resolveDir: resolve(import.meta.dirname, "../src/main"),
    },
    bundle: true, platform: "node", format: "cjs", write: false,
    external: ["electron", "./util"],
  }).outputFiles[0].text;
  const requireNode = createRequire(import.meta.url);
  const mod = { exports: {} as {
    AuxiliaryWindowManager: typeof AuxiliaryWindowManager;
  } & Pick<typeof import("../src/main/window.ts"), "allowDiscard" | "confirmWindowsUpdate"> };
  new Function("module", "require", bundle)(mod, (id: string) => {
    if (id === "electron") return electron;
    if (id === "./util") return { installTrustedSessionGuards() {} };
    if (id.startsWith("node:")) return requireNode(id);
    throw new Error(id);
  });
  return mod.exports;
}

test("Windows installation prompts only dirty windows and consumes consent only at handoff", async () => {
  let choice = 1;
  let prompts = 0;
  const { allowDiscard, confirmWindowsUpdate } = loadWindowManagers({
    dialog: { showMessageBoxSync() { prompts++; return choice; } },
  });
  function windowFor(clean: boolean) {
    let enabled = true;
    return {
      isDestroyed: () => false,
      isEnabled: () => enabled,
      setEnabled: (value: boolean) => { enabled = value; },
      webContents: {
        async executeJavaScript(code: string) {
          assert.match(code, /lever:check-unsaved/);
          assert.doesNotMatch(code, /beforeunload/);
          return clean;
        },
      },
    } as unknown as Electron.BrowserWindow;
  }
  const clean = windowFor(true);
  const dirty = windowFor(false);
  const idle = async () => {};
  const check = () => confirmWindowsUpdate([clean, dirty], "en-US", idle);
  assert.equal(await confirmWindowsUpdate([clean], "en-US", idle), "clean");
  assert.equal(prompts, 0);
  assert.equal(await check(), "cancel");
  assert.equal(prompts, 1);
  choice = 0;
  const failed = await check();
  assert.ok(typeof failed === "object");
  assert.equal(dirty.isEnabled(), false);
  assert.equal(clean.isEnabled(), true);
  failed.release();
  assert.equal(dirty.isEnabled(), true);
  // An installer failure before handoff must not approve a later close.
  choice = 1;
  assert.equal(allowDiscard(dirty, "en-US"), false);
  assert.equal(prompts, 3);
  choice = 0;
  const commit = await check();
  assert.ok(typeof commit === "object");
  commit.approve();
  commit.release();
  choice = 1;
  assert.equal(allowDiscard(dirty, "en-US"), true);
  assert.equal(prompts, 4);
  assert.equal(allowDiscard(clean, "en-US"), false);
  assert.equal(allowDiscard(dirty, "en-US"), false);
  assert.equal(prompts, 6);
});

test("a later Windows update veto restores only windows disabled after consent", async () => {
  const enabled = [true, false, true];
  const windows = enabled.map((_, i) => ({
    isDestroyed: () => false,
    isEnabled: () => enabled[i],
    setEnabled: (value: boolean) => { enabled[i] = value; },
    webContents: { executeJavaScript: async () => false },
  } as unknown as Electron.BrowserWindow));
  const { confirmWindowsUpdate } = loadWindowManagers({
    dialog: { showMessageBoxSync(win: Electron.BrowserWindow) {
      if (win !== windows[2]) return 0;
      assert.deepEqual(enabled, [false, false, true]);
      return 1;
    } },
  });
  assert.equal(await confirmWindowsUpdate(windows, "en-US", async () => {}), "cancel");
  assert.deepEqual(enabled, [true, false, true]);
});

test("a new task during the Windows renderer probe blocks even a clean install", async () => {
  const { confirmWindowsUpdate } = loadWindowManagers({});
  let busy = false;
  const win = {
    isDestroyed: () => false,
    webContents: { executeJavaScript: async () => { busy = true; return true; } },
  } as unknown as Electron.BrowserWindow;
  await assert.rejects(confirmWindowsUpdate([win], "en-US", async () => {
    if (busy) throw new Error("desktop_restart_busy");
  }), /desktop_restart_busy/);
});

test("closing the main window respects note drafts and retains cancelled windows", () => {
  let nextId = 0;
  let prompts = 0;
  let forced = 0;
  let choice = 1;
  class Window extends EventEmitter {
    static getFocusedWindow = () => null;
    closed = false;
    webContents = Object.assign(new EventEmitter(), {
      id: ++nextId,
      isDestroyed: () => this.closed,
      setWindowOpenHandler() {},
    });
    isDestroyed() { return this.closed; }
    async loadURL() {}
    close() {
      this.emit("close");
      if (this.webContents.id === dirtyId) {
        let leave = false;
        this.webContents.emit("will-prevent-unload", {
          preventDefault: () => { leave = true; },
        });
        if (!leave) return;
      }
      this.closed = true;
      this.emit("closed");
    }
    destroy() {
      forced++;
      this.closed = true;
      this.emit("closed");
    }
  }
  const windows = loadWindowManagers({
    BrowserWindow: Window,
    nativeTheme: {},
    dialog: { showMessageBoxSync: () => { prompts++; return choice; } },
    screen: {
      getCursorScreenPoint: () => ({}),
      getDisplayNearestPoint: () => ({ workArea: { x: 0, y: 0, width: 1200, height: 900 } }),
    },
  });
  const manager = new windows.AuxiliaryWindowManager({
    dataDir: "", getTrustedOrigin: () => "http://localhost", getPairUrl: () => "",
    getAdditionalArguments: () => [], getAnchorWindow: () => null,
    getLocale: () => "en-US", preloadPath: "", isDev: false,
    viewShortcuts: { onReload() {}, onZoom() {}, onToggleDevTools() {} },
  });
  for (const key of ["dirty", "clean"]) {
    manager.open({ kind: "note", key, path: "/popout/note?id=" + key });
  }
  const [dirty, clean] = manager.getWindows();
  assert.ok(dirty && clean);
  const dirtyId = dirty.webContents.id;
  manager.closeAll();
  assert.equal(prompts, 1);
  assert.equal(forced, 0);
  assert.equal(clean.isDestroyed(), true);
  assert.equal(manager.isAuxiliaryWebContents(dirty.webContents), true);
  assert.deepEqual(manager.listKeys(), ["dirty"]);
  manager.updateKey(dirty.webContents, "edited");
  assert.deepEqual(manager.listKeys(), ["edited"]);
  choice = 0;
  manager.closeAll();
  assert.equal(prompts, 2);
  assert.equal(forced, 0);
  assert.deepEqual(manager.listKeys(), []);
});

test("validateAuxiliaryWindowRequest accepts valid html, media, and note requests and normalizes fields", () => {
  const htmlReq = validateAuxiliaryWindowRequest({
    kind: "html",
    key: "html:/api/runs/r1/preview?kind=html&path=proto.html",
    title: "  Prototype\tA\nPreview  ",
    path: "/popout/html?src=%2Fapi%2Fruns%2Fr1%2Fpreview%3Fkind%3Dhtml%26path%3Dproto.html",
    width: 1200.4,
    height: 820.6,
  });
  assert.equal(htmlReq.kind, "html");
  assert.equal(htmlReq.title, "Prototype A Preview");
  assert.equal(htmlReq.width, 1200);
  assert.equal(htmlReq.height, 821);
  assert.equal(htmlReq.alwaysOnTop, false);

  const mediaReq = validateAuxiliaryWindowRequest({
    kind: "media",
    key: "media:image:/api/attachments/a1",
    title: "x".repeat(300),
    path: "/popout/media?kind=image&src=%2Fapi%2Fattachments%2Fa1",
    width: 100,
    height: 99999,
    alwaysOnTop: true,
  });
  assert.equal(mediaReq.title.length, 160);
  assert.equal(mediaReq.width, AUXILIARY_WINDOW_DEFAULTS.media.minWidth);
  assert.equal(mediaReq.height, 4096);
  assert.equal(mediaReq.alwaysOnTop, true);

  const noteReq = validateAuxiliaryWindowRequest({
    kind: "note",
    key: "note:local:note-123",
    title: "Architecture Plan",
    path: "/popout/note?id=note-123",
  });
  assert.equal(noteReq.kind, "note");
  assert.equal(noteReq.key, "note:local:note-123");
  assert.equal(noteReq.title, "Architecture Plan");
  assert.equal(noteReq.path, "/popout/note?id=note-123");
  assert.equal(noteReq.alwaysOnTop, false);
});

test("validateAuxiliaryWindowRequest rejects unsafe kinds, keys, and non-popout paths", () => {
  const invalid = [
    null,
    {},
    { kind: "unknown", key: "k", path: "/popout/html?src=a" },
    { kind: "html", key: "", path: "/popout/html?src=a" },
    { kind: "html", key: "bad\nkey", path: "/popout/html?src=a" },
    { kind: "html", key: "k".repeat(600), path: "/popout/html?src=a" },
    { kind: "html", key: "k", path: "/" },
    { kind: "html", key: "k", path: "/view/runs/1" },
    { kind: "html", key: "k", path: "//evil.test/popout/html" },
    { kind: "html", key: "k", path: "https://evil.test/popout/html" },
    { kind: "html", key: "k", path: "/popout/../api/overview" },
    { kind: "html", key: "k", path: "/popout/html\\..\\secret" },
    { kind: "html", key: "k", path: "/popout/html?a=1\x00" },
  ];
  for (const input of invalid) {
    assert.throws(
      () => validateAuxiliaryWindowRequest(input),
      `expected rejection for ${JSON.stringify(input)}`,
    );
  }
});

test("auxiliaryWindowURL binds trusted origin and forwards pair token", () => {
  assert.equal(
    auxiliaryWindowURL(
      "http://127.0.0.1:4778",
      "/popout/html?src=%2Fapi%2Fruns%2F1%2Fpreview",
      "http://127.0.0.1:4778/#token=secret123",
    ),
    "http://127.0.0.1:4778/popout/html?src=%2Fapi%2Fruns%2F1%2Fpreview#token=secret123",
  );
  assert.equal(
    auxiliaryWindowURL(
      "http://127.0.0.1:4778/",
      "/popout/media?kind=image&src=%2Fapi%2Fattachments%2F1",
      "http://127.0.0.1:4778/",
    ),
    "http://127.0.0.1:4778/popout/media?kind=image&src=%2Fapi%2Fattachments%2F1",
  );
});

test("computeAuxiliaryWindowBounds cascades and clamps windows inside visible display workArea", () => {
  const wa = { x: 0, y: 25, width: 1440, height: 875 };
  const first = computeAuxiliaryWindowBounds({
    width: 960,
    height: 720,
    minWidth: 400,
    minHeight: 320,
    workArea: wa,
    cascadeIndex: 0,
  });
  const second = computeAuxiliaryWindowBounds({
    width: 960,
    height: 720,
    minWidth: 400,
    minHeight: 320,
    workArea: wa,
    cascadeIndex: 1,
  });
  assert.equal(first.width, 960);
  assert.equal(first.height, 720);
  assert.equal(second.x, first.x + 28);
  assert.equal(second.y, first.y + 28);

  // Small secondary display clamps dimensions and keeps window strictly inside workArea.
  const small = computeAuxiliaryWindowBounds({
    width: 1400,
    height: 1000,
    minWidth: 440,
    minHeight: 360,
    workArea: { x: 1920, y: 0, width: 800, height: 600 },
    cascadeIndex: 5,
  });
  assert.equal(small.width, 800);
  assert.equal(small.height, 600);
  assert.equal(small.x, 1920);
  assert.equal(small.y, 0);
});

test("auxWindows.ts enforces trusted session guards, URL validation before rate limit, safe always-on-top level, and reconnect reload", () => {
  const src = readFileSync(
    resolve(import.meta.dirname, "../src/main/auxWindows.ts"),
    "utf8",
  );
  const parseIdx = src.indexOf("parseBrowserURL(url)");
  const allowIdx = src.indexOf("allowExternalWindowOpen({");
  assert.ok(parseIdx > 0, "auxWindows.ts must validate external URLs with parseBrowserURL");
  assert.ok(
    allowIdx > parseIdx,
    "auxWindows.ts must validate URL before consuming windowOpenGuard quota",
  );
  assert.match(src, /installTrustedSessionGuards\(wc\.session/);
  assert.match(src, /openExternalGuarded\(url\)/);
  assert.match(src, /win\.setAlwaysOnTop\(pinned,\s*pinned \? "floating" : "normal"\)/);
  assert.match(src, /isSameDocumentURL\(wc\.getURL\(\),\s*targetUrl\)/);
  assert.match(src, /wc\.reloadIgnoringCache\(\)/);
  assert.match(src, /win\.close\(\)/);
  assert.match(src, /wc\.on\("will-prevent-unload"/);
  assert.match(src, /listKeys\(\): string\[\]/);
  assert.match(src, /updateKey\(/);
});
