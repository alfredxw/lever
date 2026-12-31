import assert from "node:assert/strict";
import { EventEmitter } from "node:events";
import { createRequire } from "node:module";
import { test } from "node:test";
import { buildSync } from "esbuild";
import type { UpdatesService } from "../src/main/updater.ts";
import type { WindowsUpdateConsent } from "../src/main/window.ts";

// Run the real desktop service with independent Electron and electron-updater
// emitters. No app, backend, network, writable-directory probe or installer.
const bundle = buildSync({
  entryPoints: ["src/main/updater.ts"],
  bundle: true,
  platform: "node",
  format: "cjs",
  external: ["electron", "electron-updater", "./sidecar"],
  write: false,
}).outputFiles[0].text;
const load = new Function("module", "require", "process", bundle);
const requireNode = createRequire(import.meta.url);

async function fixture(platform = "darwin") {
  const native = new EventEmitter();
  const app = Object.assign(new EventEmitter(), { isPackaged: true });
  const calls: string[] = [];
  const info = { version: "2.0.0" };
  const updater = Object.assign(new EventEmitter(), {
    checkForUpdates: async () => ({
      updateInfo: info,
      isUpdateAvailable: true,
    }),
    downloadUpdate: async () => {
      updater.emit("update-downloaded", info);
    },
    quitAndInstall: () => {
      calls.push("install");
    },
  });
  const sidecar = {
    isDesktopRestartBusy: async () => !calls.includes("pause"),
  };
  const mod = { exports: {} as { UpdatesService: typeof UpdatesService } };
  load(
    mod,
    (id: string) => {
      if (id === "electron")
        return { app, autoUpdater: native };
      if (id === "electron-updater")
        return { autoUpdater: updater, CancellationToken: class {} };
      if (id === "./sidecar") return sidecar;
      if (id.startsWith("node:")) return requireNode(id);
      throw new Error(id);
    },
    { platform },
  );
  const opts = {
    currentVersion: "1.0.0",
    isDev: false,
    dataDir: "",
    sidecarBinary: "",
    getWindows: () => [],
    showMainWindow: () => {},
    confirmWindowsUpdate: undefined as
      | ((checkBusy: () => Promise<void>) => Promise<"clean" | "cancel" | WindowsUpdateConsent>)
      | undefined,
    prepareRestart: async () => {
      calls.push("pause");
      return async () => {
        calls.push("resume");
      };
    },
    onBeforeQuitAndInstall: () => {
      calls.push("quit");
    },
    onQuitAndInstallFailed: () => {
      calls.push("reopen");
    },
  };
  const service = new mod.exports.UpdatesService(opts);
  await service.check();
  await service.download();
  return { service, updater, app, native, calls, sidecar, opts };
}

test("macOS waits for native readiness, including across a slow preparation", async (t) => {
  t.mock.timers.enable({ apis: ["setTimeout"] });
  const { service, native, calls } = await fixture();
  assert.equal(service.state().status, "preparing");
  await service.check();
  await service.download();
  service.setPreferences({
    automaticDownloads: false,
    automaticChecks: false,
    prereleases: true,
  });
  t.mock.timers.tick(60_000);
  assert.equal(service.state().error, "update_preparation_slow");
  await assert.rejects(service.restartToUpdate(true), /No downloaded update/);
  native.emit("update-downloaded");
  assert.equal(service.state().status, "ready");
  assert.equal(service.state().error, undefined);
  assert.deepEqual(calls, []);
});

test("staging error and retry never schedule a deferred quit", async () => {
  const { service, native, updater, calls } = await fixture();
  updater.emit("error", new Error("signature"));
  assert.equal(service.state().status, "error");
  await service.download();
  native.emit("update-not-available");
  assert.equal(service.state().status, "error");
  await service.download();
  native.emit("update-downloaded");
  assert.equal(service.state().status, "ready");
  assert.deepEqual(calls, []);
});

test("async install failure after pause restores tasks once and releases listeners", async () => {
  const { service, native, calls, updater } = await fixture();
  native.emit("update-downloaded");
  await assert.rejects(service.restartToUpdate(), /desktop_restart_busy/);
  assert.deepEqual(calls, []);
  const restart = service.restartToUpdate(true);
  await service.restartToUpdate(true);
  await new Promise<void>((resolve) => setImmediate(resolve));
  assert.deepEqual(calls, ["pause", "quit", "install"]);
  updater.emit("error", new Error("rejected"));
  updater.emit("error", new Error("duplicate"));
  await restart;
  assert.deepEqual(calls, ["pause", "quit", "install", "reopen", "resume"]);
  assert.equal(service.state().error, "rejected");
  assert.equal(native.listenerCount("before-quit-for-update"), 0);
  await service.download();
  native.emit("update-downloaded");
  assert.equal(calls.filter((c) => c === "install").length, 1);
});

test("Windows synchronous errors and thrown exceptions both undo the pause", async () => {
  for (const throws of [false, true]) {
    const { service, updater, calls } = await fixture("win32");
    assert.equal(service.state().status, "ready");
    updater.quitAndInstall = () => {
      if (throws) throw new Error("failed");
      updater.emit("error", new Error("failed"));
    };
    await service.restartToUpdate(true);
    assert.equal(service.state().error, "failed");
    assert.deepEqual(calls, ["pause", "quit", "reopen", "resume"]);
  }
});

test("declining an unsaved window cancels before Windows can launch the installer", async () => {
  const { service, updater, native, calls, opts } = await fixture("win32");
  opts.confirmWindowsUpdate = async () => {
    calls.push("stay");
    return "cancel";
  };
  updater.quitAndInstall = () => {
    calls.push("install");
    native.emit("before-quit-for-update");
  };
  await service.restartToUpdate(true);
  assert.deepEqual(calls, ["pause", "stay", "resume"]);
  assert.equal(service.state().status, "ready");
  opts.confirmWindowsUpdate = async () => ({
    approve: () => calls.push("approved"),
    release: () => calls.push("released"),
  });
  await service.restartToUpdate(true);
  assert.deepEqual(calls.slice(3), ["pause", "quit", "install", "approved", "released"]);
});

test("a rejected Windows spawn vetoes only its already scheduled quit", async () => {
  const { service, updater, native, app, calls, opts } = await fixture("win32");
  opts.confirmWindowsUpdate = async () => ({
    approve: () => calls.push("approved"),
    release: () => calls.push("released"),
  });
  updater.quitAndInstall = () => {
    queueMicrotask(() => updater.emit("error", new Error("spawn rejected")));
    setImmediate(() => {
      native.emit("before-quit-for-update");
      const event = new Event("before-quit", { cancelable: true });
      app.emit("before-quit", event);
      calls.push(event.defaultPrevented ? "kept" : "exited");
    });
  };
  await service.restartToUpdate(true);
  await new Promise<void>((resolve) => setImmediate(resolve));
  assert.deepEqual(calls, ["pause", "quit", "released", "reopen", "resume", "kept"]);
  assert.equal(service.state().status, "error");
  assert.equal(native.listenerCount("before-quit-for-update"), 0);
  assert.equal(app.listenerCount("before-quit"), 0);
});

test("Windows rechecks for remote work after a discard dialog but not on a clean restart", async () => {
  const { service, updater, native, sidecar, calls, opts } = await fixture("win32");
  let busy = false;
  let checks = 0;
  sidecar.isDesktopRestartBusy = async () => {
    checks++;
    return busy;
  };
  opts.confirmWindowsUpdate = async (checkBusy) => {
    await checkBusy();
    busy = true;
    return {
      approve: () => calls.push("approved"),
      release: () => calls.push("released"),
    };
  };
  updater.quitAndInstall = () => {
    native.emit("before-quit-for-update");
  };
  await assert.rejects(service.restartToUpdate(), /desktop_restart_busy/);
  assert.equal(checks, 2);
  assert.deepEqual(calls, ["released"]);
  busy = false;
  opts.confirmWindowsUpdate = async (checkBusy) => {
    await checkBusy();
    return "clean";
  };
  await service.restartToUpdate();
  assert.equal(checks, 3);
  assert.deepEqual(calls, ["released", "quit"]);
});

test("native handoff commits once and late errors cannot resume a quitting backend", async () => {
  const { service, updater, native, calls } = await fixture("win32");
  updater.quitAndInstall = () => {
    native.emit("before-quit-for-update");
  };
  await service.restartToUpdate(true);
  updater.emit("error", new Error("late"));
  await service.restartToUpdate(true);
  assert.equal(service.state().status, "installing");
  assert.deepEqual(calls, ["pause", "quit"]);
});

test("invalidated update during pause rolls back without calling the installer", async () => {
  const { service, updater, calls } = await fixture("win32");
  const pending = service.restartToUpdate(true);
  updater.emit("error", new Error("invalidated"));
  await assert.rejects(pending, /invalidated/);
  assert.deepEqual(calls, ["pause", "resume"]);
});

test("failed busy probe does not quit and a failed recovery is visible", async () => {
  const { service, updater, sidecar, calls, opts } = await fixture("win32");
  sidecar.isDesktopRestartBusy = async () => {
    throw new Error("probe failed");
  };
  await assert.rejects(service.restartToUpdate(), /probe failed/);
  assert.deepEqual(calls, []);
  sidecar.isDesktopRestartBusy = async () => false;
  opts.prepareRestart = async () => async () => {
    throw new Error("offline");
  };
  updater.quitAndInstall = () => {
    throw new Error("failed");
  };
  await service.restartToUpdate(true);
  assert.equal(service.state().error, "update_recovery_failed");
});

test("idle restart needs no pause and cannot resume unrelated work", async () => {
  for (const failed of [false, true]) {
    const { service, updater, native, sidecar, calls } = await fixture();
    sidecar.isDesktopRestartBusy = async () => false;
    native.emit("update-downloaded");
    updater.quitAndInstall = () => {
      if (failed) updater.emit("error", new Error("failed"));
      else native.emit("before-quit-for-update");
    };
    await service.restartToUpdate();
    assert.deepEqual(calls, failed ? ["quit", "reopen"] : ["quit"]);
    assert.equal(service.state().status, failed ? "error" : "installing");
  }
});

test("a remaining blocker after suspension reopens the backend without quitting", async () => {
  const { service, sidecar, calls } = await fixture("win32");
  sidecar.isDesktopRestartBusy = async () => true;
  await assert.rejects(service.restartToUpdate(true), /desktop_restart_busy/);
  assert.deepEqual(calls, ["pause", "resume"]);
  assert.equal(service.state().status, "ready");
});

test("a rejected prepare request owns no rollback", async () => {
  const { service, opts, calls } = await fixture("win32");
  opts.prepareRestart = async () => {
    throw new Error("another restart");
  };
  await assert.rejects(service.restartToUpdate(true), /another restart/);
  assert.deepEqual(calls, []);
  assert.equal(service.state().status, "ready");
});
