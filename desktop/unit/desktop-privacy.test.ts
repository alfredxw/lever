import assert from "node:assert/strict";
import { EventEmitter } from "node:events";
import { PassThrough } from "node:stream";
import test from "node:test";
import { setImmediate as flush } from "node:timers/promises";
import type { BrowserWindow, Rectangle } from "electron";
import { windowsPrivacy } from "../src/main/desktop/privacyWindows.ts";

function setup(shortcut = true) {
  const covers: Cover[] = [];
  class Cover extends EventEmitter {
    webContents = new EventEmitter();
    bounds!: Rectangle;
    destroyed = false;
    visible = false;
    constructor() {
      super();
      covers.push(this);
    }
    setBounds(bounds: Rectangle) {
      this.bounds = { ...bounds };
    }
    getBounds() {
      return this.bounds;
    }
    setIgnoreMouseEvents(enabled: boolean) {
      assert.equal(enabled, true);
    }
    setContentProtection(enabled: boolean) {
      assert.equal(enabled, true);
    }
    async loadURL() {}
    showInactive() {
      this.visible = true;
    }
    isVisible() {
      return this.visible;
    }
    isAlwaysOnTop() {
      return true;
    }
    isDestroyed() {
      return this.destroyed;
    }
    destroy() {
      this.destroyed = true;
      this.emit("closed");
    }
    getNativeWindowHandle() {
      const buf = Buffer.alloc(8);
      buf.writeUInt32LE(covers.indexOf(this) + 1);
      return buf;
    }
  }
  const stdin = new PassThrough(),
    stdout = new PassThrough();
  const indicator = { moveTop() {} } as BrowserWindow;
  let exit: (() => void) | undefined;
  const api = {
    BrowserWindow: Cover,
    screen: {
      getAllDisplays: () =>
        [-1280, 0].map((x) => ({ bounds: { x, y: 0, width: 1280, height: 720 } })),
    },
    globalShortcut: {
      register(_key: string, stop: () => void) {
        if (shortcut) exit = stop;
        return shortcut;
      },
      unregister() {
        exit = undefined;
      },
    },
  } as unknown as Parameters<typeof windowsPrivacy>[0];
  const privacy = windowsPrivacy(api, indicator, { stdin, stdout }, true, () => {
    privacy.close();
  });
  return { privacy, stdin, stdout, covers, exit: () => exit };
}

test("Windows requires both a local way out and verified capture exclusion for all monitors", async () => {
  const busy = setup(false);
  assert.equal(await busy.privacy.set(true), false);
  assert.equal(busy.covers.length, 0);
  const { privacy, covers, stdin, stdout, exit } = setup();
  const pending = privacy.set(true);
  await flush();
  assert.deepEqual(JSON.parse(stdin.read()), { kind: "verify-privacy", handles: [1, 2] });
  stdout.write(Buffer.of(0));
  assert.equal(await pending, false);
  assert.ok(covers.every((w) => w.destroyed));
  assert.equal(exit(), undefined);
  assert.equal(privacy.active, false);
});

test("local stop, hiding or moving a screen cover ends privacy and tears down every cover", async () => {
  for (const action of ["exit", "hide", "move", "crash", "off"]) {
    const { privacy, covers, stdout, exit } = setup();
    const pending = privacy.set(true);
    await flush();
    stdout.write(Buffer.of(1));
    assert.equal(await pending, true);
    if (action === "exit") exit()!();
    if (action === "hide") covers[0].emit("hide");
    if (action === "move") {
      covers[1].bounds.x++;
      covers[1].emit("move");
    }
    if (action === "crash") covers[1].webContents.emit("render-process-gone");
    if (action === "off") assert.equal(await privacy.set(false), true);
    assert.equal(privacy.active, false);
    assert.ok(covers.every((w) => w.destroyed));
    assert.equal(exit(), undefined);
  }
});

test("a timed-out compositor response cannot validate a later privacy request", async (t) => {
  t.mock.timers.enable({ apis: ["setTimeout"] });
  const { privacy, stdout, covers, exit } = setup();
  const pending = privacy.set(true);
  await flush();
  t.mock.timers.tick(2500);
  assert.equal(await pending, false);
  stdout.write(Buffer.of(1));
  assert.equal(await privacy.set(true), false);
  assert.equal(covers.length, 2);
  assert.ok(covers.every((w) => w.destroyed));
  assert.equal(exit(), undefined);
});
