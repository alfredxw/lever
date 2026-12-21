import assert from "node:assert/strict";
import { mkdtempSync, readFileSync, rmSync, symlinkSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import test from "node:test";
import {
  resolveExistingLocalPath,
  resolveExistingLocalPathSync,
  validateLocalFilesystemPath,
} from "../src/main/pathSafety.ts";
import { createWindowOpenGuard } from "../src/main/windowOpenGuard.ts";

test("validateLocalFilesystemPath rejects empty, relative, UNC, and URI-scheme paths", () => {
  const rejected = [
    "",
    "   ",
    "relative/path.txt",
    "./local.txt",
    "../parent.txt",
    "\\\\server\\share\\file.txt",
    "//server/share/file.txt",
    "\\/server/share",
    "/\\server\\share",
    "\\\\?\\UNC\\server\\share\\file.txt",
    "file:///etc/passwd",
    "https://example.com/payload",
    "http://127.0.0.1:8080/x",
    "ms-msdt:/id PCWDiagnostic",
    "search-ms:query=test",
    "javascript:alert(1)",
    "/tmp/with\0null",
    "C:relative.txt",
  ];
  for (const input of rejected) {
    assert.throws(
      () => validateLocalFilesystemPath(input, { platform: "darwin", homeDir: "/var/tmp/tester" }),
      `expected rejected on darwin: ${JSON.stringify(input)}`,
    );
    assert.throws(
      () => validateLocalFilesystemPath(input, { platform: "win32", homeDir: "C:\\LeverHome\\tester" }),
      `expected rejected on win32: ${JSON.stringify(input)}`,
    );
  }
  assert.throws(() =>
    validateLocalFilesystemPath("\\root-relative\\file.txt", {
      platform: "win32",
      homeDir: "C:\\LeverHome\\tester",
    }),
  );
  assert.throws(() =>
    validateLocalFilesystemPath("/posix/only", {
      platform: "win32",
      homeDir: "C:\\LeverHome\\tester",
    }),
  );
});

test("validateLocalFilesystemPath accepts absolute local paths and home expansion", () => {
  assert.equal(
    validateLocalFilesystemPath("/var/tmp/tester/docs/a.txt", {
      platform: "darwin",
      homeDir: "/var/tmp/tester",
    }),
    "/var/tmp/tester/docs/a.txt",
  );
  assert.equal(
    validateLocalFilesystemPath("~/docs/a.txt", {
      platform: "darwin",
      homeDir: "/var/tmp/tester",
    }),
    join("/var/tmp/tester", "docs/a.txt"),
  );
  assert.equal(
    validateLocalFilesystemPath("C:\\LeverHome\\tester\\a.txt", {
      platform: "win32",
      homeDir: "C:\\LeverHome\\tester",
    }),
    "C:\\LeverHome\\tester\\a.txt",
  );
});

test("resolveExistingLocalPath and resolveExistingLocalPathSync verify real local entries", async () => {
  const dir = mkdtempSync(join(tmpdir(), "lever-path-safety-"));
  try {
    const file = join(dir, "sample.txt");
    writeFileSync(file, "hello");
    const link = join(dir, "sample-link.txt");
    symlinkSync(file, link);

    const resolvedFile = await resolveExistingLocalPath(file);
    const resolvedLink = await resolveExistingLocalPath(link);
    assert.equal(resolvedLink, resolvedFile);
    assert.equal(resolveExistingLocalPathSync(link), resolvedFile);

    const resolvedDir = await resolveExistingLocalPath(dir, {
      requireDirectory: true,
    });
    assert.ok(resolvedDir.length > 0);
    assert.equal(
      resolveExistingLocalPathSync(dir, { requireDirectory: true }),
      resolvedDir,
    );
    await assert.rejects(() =>
      resolveExistingLocalPath(file, { requireDirectory: true }),
    );
    assert.throws(() =>
      resolveExistingLocalPathSync(file, { requireDirectory: true }),
    );
    assert.throws(() =>
      resolveExistingLocalPathSync("\\\\server\\share\\folder", {
        requireDirectory: true,
      }),
    );
    await assert.rejects(() =>
      resolveExistingLocalPath(join(dir, "does-not-exist.txt")),
    );
    assert.throws(() =>
      resolveExistingLocalPathSync(join(dir, "does-not-exist.txt")),
    );
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

test("createWindowOpenGuard blocks hidden windows, unknown dispositions, and bursts", () => {
  let now = 1_000;
  const allow = createWindowOpenGuard({
    maxOpens: 3,
    windowMs: 5_000,
    now: () => now,
  });

  // Hidden windows can never open external URLs.
  assert.equal(allow({ disposition: "foreground-tab", windowVisible: false }), false);
  // Disallowed disposition is blocked.
  assert.equal(allow({ disposition: "other", windowVisible: true }), false);

  // Up to 3 legitimate clicks within the window succeed.
  assert.equal(allow({ disposition: "foreground-tab", windowVisible: true }), true);
  assert.equal(allow({ disposition: "new-window", windowVisible: true }), true);
  assert.equal(allow({ disposition: "background-tab", windowVisible: true }), true);
  // 4th rapid open is rate-limited.
  assert.equal(allow({ disposition: "foreground-tab", windowVisible: true }), false);

  // Once the sliding window elapses, opens are allowed again.
  now += 5_001;
  assert.equal(allow({ disposition: "foreground-tab", windowVisible: true }), true);
});

test("createWindowOpenGuard defaults to 10 opens per 5s so rapid multi-link clicks work smoothly", () => {
  let now = 10_000;
  const allow = createWindowOpenGuard({ now: () => now });
  for (let i = 0; i < 10; i++) {
    assert.equal(
      allow({ disposition: "foreground-tab", windowVisible: true }),
      true,
      `expected click ${i + 1} to be allowed`,
    );
  }
  assert.equal(
    allow({ disposition: "foreground-tab", windowVisible: true }),
    false,
    "expected 11th click in 5s window to be rate-limited",
  );
  // Undefined disposition (used by will-navigate / will-redirect) is gated on visibility & rate limit.
  now += 5_001;
  assert.equal(allow({ windowVisible: false }), false);
  assert.equal(allow({ windowVisible: true }), true);
});

test("Electron windows validate URLs before windowOpenGuard, gate will-navigate, preserve symlink reveal, and force reload on same-document reconnect", () => {
  const mainSrc = readFileSync(
    resolve(import.meta.dirname, "../src/main/index.ts"),
    "utf8",
  );
  const windowSrc = readFileSync(
    resolve(import.meta.dirname, "../src/main/window.ts"),
    "utf8",
  );
  const traySrc = readFileSync(
    resolve(import.meta.dirname, "../src/main/tray.ts"),
    "utf8",
  );
  const dialogsSrc = readFileSync(
    resolve(import.meta.dirname, "../src/main/dialogs.ts"),
    "utf8",
  );

  // Main and tray both validate URL before calling allowExternalWindowOpen, and route will-navigate through it.
  for (const [name, src] of [
    ["window.ts", windowSrc],
    ["tray.ts", traySrc],
  ] as const) {
    const parseIdx = src.indexOf("parseBrowserURL(url)");
    const allowIdx = src.indexOf("allowExternalWindowOpen({");
    assert.ok(parseIdx > 0, `${name} must validate URL via parseBrowserURL`);
    assert.ok(allowIdx > parseIdx, `${name} must validate URL before consuming windowOpenGuard quota`);
    assert.match(src, /openExternalGuarded\(url\)/, `${name} must gate will-navigate/will-redirect with windowOpenGuard`);
  }

  // Same-origin hash-only token rotation forces reloadIgnoringCache on both main and flyout windows.
  assert.match(mainSrc, /isSameDocumentURL\(wc\.getURL\(\),\s*reattached\.pairUrl\)/);
  assert.match(mainSrc, /wc\.reloadIgnoringCache\(\)/);
  assert.match(traySrc, /isSameDocumentURL\(wc\.getURL\(\),\s*targetUrl\)/);
  assert.match(traySrc, /wc\.reloadIgnoringCache\(\)/);

  // Tray clears attentionSnapshot on mainWindow closed & render-process-gone instead of 60s expiry.
  assert.doesNotMatch(traySrc, /60_000/);
  assert.match(traySrc, /render-process-gone/);

  // Dialogs route PickDirectories through resolveExistingLocalPathSync({ requireDirectory: true })
  // and reveal symlinks in-place via resolve(expanded) after security verification.
  assert.match(dialogsSrc, /resolveExistingLocalPathSync\(rawPath,\s*\{\s*requireDirectory:\s*true\s*\}\)/);
  assert.match(dialogsSrc, /shell\.showItemInFolder\(resolve\(expanded\)\)/);
});

test("Electron main installs session guards before tray/window startup and binds dynamic origin getters", () => {
  const mainSrc = readFileSync(
    resolve(import.meta.dirname, "../src/main/index.ts"),
    "utf8",
  );
  const guardIdx = mainSrc.indexOf(
    "installTrustedSessionGuards(session.defaultSession, getTrustedOrigin)",
  );
  const trayStartIdx = mainSrc.indexOf("tray.start()");
  const ensureWinIdx = mainSrc.indexOf("ensureMainWindow()");
  assert.ok(guardIdx > 0, "expected unconditional installTrustedSessionGuards in boot()");
  assert.ok(guardIdx < trayStartIdx, "session guards must install before tray.start()");
  assert.ok(guardIdx < ensureWinIdx, "session guards must install before ensureMainWindow()");
  assert.match(mainSrc, /reloadFlyoutForReconnect\(\)/);
});
