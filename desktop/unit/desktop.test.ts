import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import test from "node:test";
import { ALLOWED_EVENTS, ALLOWED_METHODS } from "../src/shared/contract.ts";
import {
  clippedText,
  computeFlyoutBounds,
  formatReleaseNotes,
  formatTrayStatusLine,
  isSameDocumentURL,
  isTrustedOriginURL,
  isValidBrowserTab,
  macAppBundlePath,
  normalizeTrayPreferences,
  parseBrowserURL,
  stripIpcErrorPrefix,
  trayPanelURL,
  validateGlobalShortcut,
} from "../src/shared/validation.ts";
import {
  buildMainContextMenuTemplate,
  type MainContextMenuActions,
  type MainContextMenuParams,
} from "../src/main/contextMenu.ts";
import {
  formatLabel,
  isChinese,
  isSupportedLanguagePreference,
  isSupportedLocale,
  nativeText,
  normalizeLocale,
  notificationTitleForKind,
  resolveLocalePreference,
} from "../src/main/locale.ts";

test("macAppBundlePath selects the running bundle, including nested development installs", () => {
  const dev = "/opt/workspace/Lever Dev/node_modules/.pnpm/electron@35/node_modules/electron/dist/Electron.app";
  assert.equal(macAppBundlePath(dev + "/Contents/MacOS/Electron"), dev);
  assert.equal(macAppBundlePath("/Applications/Lever.app/Contents/MacOS/Lever"), "/Applications/Lever.app");
  assert.equal(macAppBundlePath("/opt/lever"), null);
  assert.equal(macAppBundlePath("Electron.app/Contents/MacOS/Electron"), null);
});

test("parseBrowserURL accepts clean HTTP(S) URLs and rejects unsafe schemes or credentials", () => {
  assert.equal(parseBrowserURL("https://example.com/path?a=1#h").hostname, "example.com");
  assert.equal(parseBrowserURL("http://127.0.0.1:4789/").port, "4789");

  for (const bad of [
    "",
    "javascript:alert(1)",
    "file:///etc/passwd",
    "ftp://example.com",
    "https://user:pass@example.com/",
    "https://user@example.com/",
    "https://",
    `https://example.com/${"a".repeat(8200)}`,
  ]) {
    assert.throws(() => parseBrowserURL(bad), bad || "<empty>");
  }
});

test("isValidBrowserTab enforces bounds and prefix", () => {
  assert.equal(isValidBrowserTab("agent-1", "browser:tab-1"), true);
  assert.equal(isValidBrowserTab("", "browser:tab-1"), false);
  assert.equal(isValidBrowserTab("a".repeat(161), "browser:tab-1"), false);
  assert.equal(isValidBrowserTab("agent-1", "tab-1"), false);
  assert.equal(isValidBrowserTab("agent-1", `browser:${"x".repeat(200)}`), false);
});

test("isTrustedOriginURL matches exact scheme and host:port", () => {
  assert.equal(
    isTrustedOriginURL("http://127.0.0.1:4789/tray#token=abc", "http://127.0.0.1:4789"),
    true,
  );
  assert.equal(
    isTrustedOriginURL("http://127.0.0.1:4790/", "http://127.0.0.1:4789"),
    false,
  );
  assert.equal(
    isTrustedOriginURL("https://127.0.0.1:4789/", "http://127.0.0.1:4789"),
    false,
  );
  assert.equal(isTrustedOriginURL("https://evil.test/", "http://127.0.0.1:4789"), false);
  assert.equal(isTrustedOriginURL("not-a-url", "http://127.0.0.1:4789"), false);
});

test("isSameDocumentURL detects hash-only token rotations on the same origin/path/search", () => {
  assert.equal(
    isSameDocumentURL("http://127.0.0.1:4778/", "http://127.0.0.1:4778/#token=new"),
    true,
  );
  assert.equal(
    isSameDocumentURL("http://127.0.0.1:4778/tray#token=old", "http://127.0.0.1:4778/tray#token=new"),
    true,
  );
  assert.equal(
    isSameDocumentURL("http://127.0.0.1:4778/tray", "http://127.0.0.1:4779/tray#token=new"),
    false,
  );
  assert.equal(
    isSameDocumentURL("http://127.0.0.1:4778/other", "http://127.0.0.1:4778/#token=new"),
    false,
  );
  assert.equal(
    isSameDocumentURL("", "http://127.0.0.1:4778/tray#token=new"),
    false,
  );
});

test("clippedText preserves Unicode code points", () => {
  assert.equal(clippedText("hello", 10), "hello");
  assert.equal(clippedText("你好世界😀!", 5), "你好世界😀");
});

test("normalizeTrayPreferences enforces platform and dependency invariants", () => {
  const macOff = normalizeTrayPreferences(
    {
      enabled: false,
      closeToTray: true,
      hideDockClosed: true,
      statusTextMode: "counts",
      globalShortcut: "  Alt+Space ",
    },
    "darwin",
  );
  assert.deepEqual(macOff, {
    enabled: false,
    closeToTray: false,
    hideDockClosed: false,
    statusTextMode: "counts",
    globalShortcut: "Alt+Space",
  });

  const winOn = normalizeTrayPreferences(
    {
      enabled: true,
      closeToTray: true,
      hideDockClosed: true,
      statusTextMode: "quota",
      globalShortcut: "CmdOrCtrl+Shift+L",
    },
    "win32",
  );
  assert.equal(winOn.hideDockClosed, false);
  assert.equal(winOn.statusTextMode, "icon");

  const invalidMode = normalizeTrayPreferences(
    {
      enabled: true,
      closeToTray: false,
      hideDockClosed: true,
      statusTextMode: "bogus",
      globalShortcut: "",
    },
    "darwin",
  );
  assert.equal(invalidMode.statusTextMode, "icon");
  assert.equal(invalidMode.hideDockClosed, false);
});

test("validateGlobalShortcut allows empty or modifier+key", () => {
  assert.doesNotThrow(() => validateGlobalShortcut(""));
  assert.doesNotThrow(() => validateGlobalShortcut("Alt+Space"));
  assert.doesNotThrow(() => validateGlobalShortcut("CmdOrCtrl+Shift+L"));
  assert.throws(() => validateGlobalShortcut("Space"));
  assert.throws(() => validateGlobalShortcut("Alt+"));
});

test("trayPanelURL forwards token fragment when present", () => {
  assert.equal(
    trayPanelURL("http://127.0.0.1:4789/", "http://127.0.0.1:4789/#token=sec&x=1"),
    "http://127.0.0.1:4789/tray#token=sec",
  );
  assert.equal(
    trayPanelURL("http://127.0.0.1:4789", "http://127.0.0.1:4789/"),
    "http://127.0.0.1:4789/tray",
  );
});

test("formatTrayStatusLine and locale helpers produce localized copy", () => {
  assert.equal(normalizeLocale("zh-Hans"), "zh-CN");
  assert.equal(normalizeLocale("en-GB"), "en-US");
  assert.equal(isChinese("zh-CN"), true);
  assert.equal(nativeText("en-US", "darwin").trayKeepAwake, "Keep Mac Awake");
  assert.equal(nativeText("en-US", "win32").trayKeepAwake, "Keep Awake");
  assert.equal(formatLabel("Update (%s)", "0.4.0"), "Update (0.4.0)");
  assert.equal(notificationTitleForKind("zh-CN", "approval"), "Agent 等待审批");
  assert.equal(notificationTitleForKind("en-US", "failed"), "Agent run failed");

  const idle = {
    pendingCount: 0,
    runningCount: 0,
    unreadCount: 0,
    lowestQuotaPercent: -1,
    todayCostUsd: 0,
    todayTokens: 0,
  };
  assert.equal(formatTrayStatusLine(idle, false), "Lever · Idle");
  assert.equal(formatTrayStatusLine(idle, true), "Lever · 空闲");
  assert.equal(
    formatTrayStatusLine({ ...idle, offlineHostCount: 1 }, false),
    "1 host offline",
  );
  assert.equal(
    formatTrayStatusLine({ ...idle, offlineHostCount: 2 }, false),
    "2 hosts offline",
  );
  assert.equal(
    formatTrayStatusLine({ ...idle, offlineHostCount: 2 }, true),
    "2 台主机离线",
  );
  assert.equal(
    formatTrayStatusLine({ ...idle, pendingCount: 2, runningCount: 1 }, true),
    "2 项待处理 · 1 个运行中",
  );
});

test("formatReleaseNotes flattens string and array release notes", () => {
  assert.equal(formatReleaseNotes("hello"), "hello");
  assert.equal(
    formatReleaseNotes([{ version: "0.4.0", note: "Fast Electron shell" }]),
    "## 0.4.0\nFast Electron shell",
  );
  assert.equal(formatReleaseNotes(null), "");
});

test("IPC contract whitelist matches every method and event referenced in web/src/api/desktop.ts", () => {
  const webBridgePath = resolve(import.meta.dirname, "../../web/src/api/desktop.ts");
  const source = readFileSync(webBridgePath, "utf8");

  const invokeMatches = new Set(
    Array.from(source.matchAll(/invoke<[^>]+>\(\s*"([^"]+)"/g), (m) => m[1]),
  );
  const eventMatches = new Set(
    Array.from(
      source.matchAll(/eventChannel<(?:[^<>]|<[^<>]*>)+>\(\s*"([^"]+)"/gs),
      (m) => m[1],
    ),
  );

  assert.equal(invokeMatches.size, ALLOWED_METHODS.size);
  for (const method of invokeMatches) {
    assert.ok(ALLOWED_METHODS.has(method), `Missing method in ALLOWED_METHODS: ${method}`);
  }
  assert.equal(eventMatches.size, ALLOWED_EVENTS.size);
  for (const channel of eventMatches) {
    assert.ok(ALLOWED_EVENTS.has(channel), `Missing event in ALLOWED_EVENTS: ${channel}`);
  }
});

test("computeFlyoutBounds handles empty trayBounds, small screens, vertical taskbars, and macOS gap", () => {
  // Windows overflow area (empty trayBounds) with cursor at bottom-right stays anchored near bottom, not top.
  const winOverflow = computeFlyoutBounds({
    platform: "win32",
    trayBounds: { x: 0, y: 0, width: 0, height: 0 },
    cursor: { x: 1750, y: 1020 },
    workArea: { x: 0, y: 0, width: 1920, height: 1040 },
    displayBounds: { x: 0, y: 0, width: 1920, height: 1080 },
  });
  assert.ok(winOverflow.y > 400, `expected bottom anchoring, got y=${winOverflow.y}`);

  // Windows left vertical taskbar aligns panel along the left workArea edge.
  const winLeft = computeFlyoutBounds({
    platform: "win32",
    trayBounds: { x: 10, y: 500, width: 32, height: 32 },
    cursor: { x: 26, y: 516 },
    workArea: { x: 64, y: 0, width: 1856, height: 1080 },
    displayBounds: { x: 0, y: 0, width: 1920, height: 1080 },
  });
  assert.equal(winLeft.x, 72);

  // Small / high-DPI workArea shrinks flyout height to remain inside the screen.
  const small = computeFlyoutBounds({
    platform: "win32",
    trayBounds: { x: 760, y: 440, width: 24, height: 40 },
    cursor: { x: 772, y: 460 },
    workArea: { x: 0, y: 0, width: 854, height: 440 },
    displayBounds: { x: 0, y: 0, width: 854, height: 480 },
  });
  assert.equal(small.height, 424);
  assert.ok(small.y >= 8 && small.y + small.height <= 432);

  // macOS menu bar gap (6px) is preserved instead of clamped to 8px.
  const mac = computeFlyoutBounds({
    platform: "darwin",
    trayBounds: { x: 1200, y: 0, width: 28, height: 25 },
    cursor: { x: 1214, y: 12 },
    workArea: { x: 0, y: 25, width: 1440, height: 875 },
    displayBounds: { x: 0, y: 0, width: 1440, height: 900 },
  });
  assert.equal(mac.y, 31);
});

test("stripIpcErrorPrefix and locale validation/labels behave cleanly", () => {
  assert.equal(
    stripIpcErrorPrefix("Error invoking remote method 'lever:invoke': Error: desktop_restart_busy"),
    "desktop_restart_busy",
  );
  assert.equal(stripIpcErrorPrefix("plain error"), "plain error");
  assert.equal(isSupportedLocale("zh-CN"), true);
  assert.equal(isSupportedLocale("en-US"), true);
  assert.equal(isSupportedLocale("fr-FR"), false);
  assert.equal(isSupportedLanguagePreference("system"), true);
  assert.equal(isSupportedLanguagePreference("zh-CN"), true);
  assert.equal(isSupportedLanguagePreference("en-US"), true);
  assert.equal(isSupportedLanguagePreference("fr-FR"), false);
  assert.equal(resolveLocalePreference("system", "zh-Hans-CN"), "zh-CN");
  assert.equal(resolveLocalePreference("system", "en-GB"), "en-US");
  assert.equal(resolveLocalePreference("en-US", "zh-CN"), "en-US");
  assert.equal(resolveLocalePreference("zh-CN", "en-US"), "zh-CN");
  assert.equal(nativeText("zh-CN", "darwin").menuReload, "重新载入");
  assert.equal(nativeText("en-US", "darwin").menuReload, "Reload");
});

function baseContextParams(
  overrides: Partial<MainContextMenuParams> = {},
): MainContextMenuParams {
  return {
    isEditable: false,
    formControlType: "none",
    selectionText: "",
    misspelledWord: "",
    dictionarySuggestions: [],
    mediaType: "none",
    hasImageContents: false,
    editFlags: {
      canUndo: false,
      canRedo: false,
      canCut: false,
      canCopy: false,
      canPaste: false,
      canDelete: false,
      canSelectAll: false,
      canEditRichly: false,
    },
    ...overrides,
  };
}

function makeNoopActions(log: string[] = []): MainContextMenuActions {
  return {
    replaceMisspelling: (word) => log.push(`spell:${word}`),
    lookUpSelection: () => log.push("lookup"),
    openExternal: (url) => log.push(`open:${url}`),
    copyText: (value) => log.push(`copyText:${value}`),
    copyImage: () => log.push("copyImage"),
    inspectElement: () => log.push("inspect"),
  };
}

function assertCleanSeparators(
  items: ReadonlyArray<{ type?: string }>,
): void {
  if (items.length === 0) return;
  assert.notEqual(items[0]?.type, "separator", "leading separator");
  assert.notEqual(items.at(-1)?.type, "separator", "trailing separator");
  for (let i = 1; i < items.length; i++) {
    assert.ok(
      !(items[i - 1]?.type === "separator" && items[i]?.type === "separator"),
      `consecutive separators at ${i}`,
    );
  }
}

test("buildMainContextMenuTemplate returns full macOS menu for selected text and link", () => {
  const log: string[] = [];
  const items = buildMainContextMenuTemplate({
    params: baseContextParams({
      selectionText: "echo $&\n这是一个非常长的选中内容用于验证查询菜单截断效果是否正常",
    }),
    text: nativeText("zh-CN", "darwin"),
    platform: "darwin",
    isDev: true,
    externalLink: "https://example.com/docs",
    actions: makeNoopActions(log),
  });
  assertCleanSeparators(items);

  assert.equal(items[0]?.label, "查询“echo $& 这是一个非常长的选中内容用于验证…”");
  assert.ok(items.some((i) => i.label === "在默认浏览器中打开"));
  assert.ok(items.some((i) => i.label === "复制链接地址"));
  assert.ok(items.some((i) => i.role === "copy" && i.label === "拷贝"));
  assert.ok(items.some((i) => i.label === "语音" && Array.isArray(i.submenu)));
  assert.ok(items.some((i) => i.role === "shareMenu" && i.label === "共享"));
  assert.ok(items.some((i) => i.label === "检查元素"));

  items[0]?.click?.({} as never, undefined, {} as never);
  items.find((i) => i.label === "在默认浏览器中打开")?.click?.({} as never, undefined, {} as never);
  items.find((i) => i.label === "复制链接地址")?.click?.({} as never, undefined, {} as never);
  items.find((i) => i.label === "检查元素")?.click?.({} as never, undefined, {} as never);
  assert.deepEqual(log, [
    "lookup",
    "open:https://example.com/docs",
    "copyText:https://example.com/docs",
    "inspect",
  ]);
});

test("buildMainContextMenuTemplate handles Windows editable rich text, spellcheck, images, and passwords", () => {
  const log: string[] = [];
  const richItems = buildMainContextMenuTemplate({
    params: baseContextParams({
      isEditable: true,
      selectionText: "R&D",
      misspelledWord: "rnd",
      dictionarySuggestions: ["R&D"],
      mediaType: "image",
      hasImageContents: true,
      editFlags: {
        canUndo: true,
        canRedo: false,
        canCut: true,
        canCopy: true,
        canPaste: true,
        canDelete: true,
        canSelectAll: true,
        canEditRichly: true,
      },
    }),
    text: nativeText("en-US", "win32"),
    platform: "win32",
    isDev: false,
    actions: makeNoopActions(log),
  });
  assertCleanSeparators(richItems);
  assert.equal(richItems[0]?.label, "R&&D");
  assert.ok(richItems.some((i) => i.label === "Copy Image"));
  assert.ok(richItems.some((i) => i.role === "undo" && i.enabled === true));
  assert.ok(richItems.some((i) => i.role === "redo" && i.enabled === false));
  assert.ok(richItems.some((i) => i.role === "pasteAndMatchStyle"));
  assert.ok(richItems.some((i) => i.role === "delete"));
  assert.ok(richItems.some((i) => i.role === "selectAll"));
  assert.ok(!richItems.some((i) => i.role === "shareMenu"));
  assert.ok(!richItems.some((i) => i.label === "Inspect Element"));

  richItems[0]?.click?.({} as never, undefined, {} as never);
  richItems.find((i) => i.label === "Copy Image")?.click?.({} as never, undefined, {} as never);
  assert.deepEqual(log, ["spell:R&D", "copyImage"]);

  // Password inputs must not expose dictionary suggestions, Look Up, Speech, or Share.
  const pwItems = buildMainContextMenuTemplate({
    params: baseContextParams({
      isEditable: true,
      formControlType: "input-password",
      selectionText: "secret",
      misspelledWord: "secret",
      dictionarySuggestions: ["secrets"],
      editFlags: {
        canUndo: true,
        canRedo: false,
        canCut: false,
        canCopy: false,
        canPaste: true,
        canDelete: true,
        canSelectAll: true,
        canEditRichly: false,
      },
    }),
    text: nativeText("en-US", "darwin"),
    platform: "darwin",
    isDev: false,
    actions: makeNoopActions(),
  });
  assertCleanSeparators(pwItems);
  assert.ok(!pwItems.some((i) => i.label === "secrets"));
  assert.ok(!pwItems.some((i) => i.label?.startsWith("Look Up")));
  assert.ok(!pwItems.some((i) => i.label === "Speech"));
  assert.ok(!pwItems.some((i) => i.role === "shareMenu"));
  assert.ok(!pwItems.some((i) => i.role === "pasteAndMatchStyle"));

  // Empty area yields no menu in packaged builds and Inspect Element in dev builds.
  assert.deepEqual(
    buildMainContextMenuTemplate({
      params: baseContextParams(),
      text: nativeText("en-US", "darwin"),
      platform: "darwin",
      isDev: false,
      actions: makeNoopActions(),
    }),
    [],
  );
  const devEmpty = buildMainContextMenuTemplate({
    params: baseContextParams(),
    text: nativeText("en-US", "darwin"),
    platform: "darwin",
    isDev: true,
    actions: makeNoopActions(),
  });
  assert.equal(devEmpty.length, 1);
  assert.equal(devEmpty[0]?.label, "Inspect Element");

  // Oversized selections skip shareMenu while preserving Copy.
  const hugeItems = buildMainContextMenuTemplate({
    params: baseContextParams({ selectionText: "x".repeat(120_000) }),
    text: nativeText("en-US", "darwin"),
    platform: "darwin",
    isDev: false,
    actions: makeNoopActions(),
  });
  assertCleanSeparators(hugeItems);
  assert.ok(hugeItems.some((i) => i.role === "copy"));
  assert.ok(!hugeItems.some((i) => i.role === "shareMenu"));
});
