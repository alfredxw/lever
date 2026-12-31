import {
  BrowserWindow,
  clipboard,
  dialog,
  Menu,
  nativeTheme,
  screen,
  type BrowserWindowConstructorOptions,
  type Rectangle,
} from "electron";
import { join } from "node:path";
import type { DesktopFrame } from "../shared/contract";
import { isTrustedOriginURL, parseBrowserURL } from "../shared/validation";
import { buildMainContextMenuTemplate } from "./contextMenu";
import { nativeText } from "./locale";
import { attachNonDarwinShortcuts, type ViewShortcutHandlers } from "./menu";
import {
  installTrustedSessionGuards,
  openExternalSafe,
  readJsonFile,
  writeJsonFileAtomic,
} from "./util";
import { createWindowOpenGuard } from "./windowOpenGuard";

const WINDOW_STATE_FILE = "desktop-window-state.json";
const DEFAULT_WIDTH = 1320;
const DEFAULT_HEIGHT = 860;
const MIN_WIDTH = 680;
const MIN_HEIGHT = 500;
const MAC_TITLEBAR_HEIGHT = 48;
const MAC_TRAFFIC_LIGHT_INSET = 72;
const WIN_TITLEBAR_HEIGHT = 40;
const WIN_CAPTION_INSET_RIGHT = 138;
const ERR_ABORTED = -3;

interface PersistedWindowState {
  x?: number;
  y?: number;
  width: number;
  height: number;
  maximized?: boolean;
}

function loadWindowState(dataDir: string): PersistedWindowState {
  const fallback: PersistedWindowState = {
    width: DEFAULT_WIDTH,
    height: DEFAULT_HEIGHT,
  };
  if (!dataDir) return fallback;
  const parsed = readJsonFile<Partial<PersistedWindowState>>(
    join(dataDir, WINDOW_STATE_FILE),
  );
  if (!parsed) return fallback;
  const width =
    typeof parsed.width === "number" && parsed.width >= MIN_WIDTH
      ? Math.round(parsed.width)
      : DEFAULT_WIDTH;
  const height =
    typeof parsed.height === "number" && parsed.height >= MIN_HEIGHT
      ? Math.round(parsed.height)
      : DEFAULT_HEIGHT;
  const result: PersistedWindowState = {
    width,
    height,
    maximized: Boolean(parsed.maximized),
  };
  if (typeof parsed.x === "number" && typeof parsed.y === "number") {
    const rect: Rectangle = {
      x: Math.round(parsed.x),
      y: Math.round(parsed.y),
      width,
      height,
    };
    const visible = screen.getAllDisplays().some((d) => {
      const wa = d.workArea;
      const overlapX =
        Math.min(rect.x + rect.width, wa.x + wa.width) -
        Math.max(rect.x, wa.x);
      const overlapY =
        Math.min(rect.y + rect.height, wa.y + wa.height) -
        Math.max(rect.y, wa.y);
      return overlapX >= 80 && overlapY >= 60;
    });
    if (visible) {
      result.x = rect.x;
      result.y = rect.y;
    }
  }
  return result;
}

function saveWindowState(dataDir: string, win: BrowserWindow): void {
  if (!dataDir || win.isDestroyed() || win.isMinimized()) return;
  try {
    const fullScreen = win.isFullScreen();
    const maximized = win.isMaximized();
    const bounds =
      maximized || fullScreen ? win.getNormalBounds() : win.getBounds();
    if (bounds.width < MIN_WIDTH || bounds.height < MIN_HEIGHT) return;
    writeJsonFileAtomic(join(dataDir, WINDOW_STATE_FILE), {
      x: bounds.x,
      y: bounds.y,
      width: bounds.width,
      height: bounds.height,
      maximized: maximized && !fullScreen,
    } satisfies PersistedWindowState);
  } catch {
    // Non-fatal window geometry persistence failure.
  }
}

export function computeDesktopFrame(win: BrowserWindow): DesktopFrame {
  if (process.platform === "darwin") {
    const full = win.isFullScreen();
    return {
      height: MAC_TITLEBAR_HEIGHT,
      left: full ? 0 : MAC_TRAFFIC_LIGHT_INSET,
      right: 0,
    };
  }
  if (process.platform === "win32") {
    return {
      height: WIN_TITLEBAR_HEIGHT,
      left: 0,
      right: win.isFullScreen() ? 0 : WIN_CAPTION_INSET_RIGHT,
    };
  }
  return { height: 0, left: 0, right: 0 };
}

export function applyWindowsCaptionTheme(
  win: BrowserWindow,
  dark: boolean,
): void {
  if (process.platform !== "win32" || win.isDestroyed()) return;
  try {
    win.setTitleBarOverlay({
      color: "#00000000",
      symbolColor: dark ? "#f5f5f5" : "#171717",
      height: WIN_TITLEBAR_HEIGHT,
    });
  } catch {
    // Ignore on platforms/modes without titleBarOverlay.
  }
}

// Windows can launch the installer before Electron asks whether to quit.
// Ask only the workbench windows that would veto the close, without
// dispatching beforeunload (which also saves drafts and announces closure).
let confirmedForUpdate = new WeakSet<BrowserWindow>();

export function allowDiscard(win: BrowserWindow, locale: string): boolean {
  if (confirmedForUpdate.delete(win)) return true;
  const text = nativeText(locale, process.platform);
  const choice = dialog.showMessageBoxSync(win, {
    type: "question",
    buttons: [text.unsavedLeave, text.unsavedStay],
    defaultId: 1,
    cancelId: 1,
    title: text.unsavedTitle,
    message: text.unsavedTitle,
    detail: text.unsavedMessage,
  });
  if (choice !== 0) confirmedForUpdate = new WeakSet();
  return choice === 0;
}

export type WindowsUpdateConsent = { approve: () => void; release: () => void };

export async function confirmWindowsUpdate(
  windows: BrowserWindow[],
  locale: string,
  checkBusy: () => Promise<void>,
): Promise<"clean" | "cancel" | WindowsUpdateConsent> {
  // A renderer that stops responding must not leave the backend suspended.
  const check = async (win: BrowserWindow) => {
    if (win.isDestroyed()) return;
    try {
      const clean = await win.webContents.executeJavaScript(
        'window.dispatchEvent(new Event("lever:check-unsaved", {cancelable: true}))',
      );
      if (!clean && !win.isDestroyed()) return win;
    } catch (error) {
      if (!win.isDestroyed()) throw error;
    }
  };
  let timeout: ReturnType<typeof setTimeout> | undefined;
  const pending = await Promise.race([
    Promise.all(windows.map(check)),
    new Promise<never>((_, reject) => {
      timeout = setTimeout(
        () => reject(new Error("Timed out checking unsaved changes")),
        5000,
      );
    }),
  ]).finally(() => clearTimeout(timeout));
  // A slow renderer can take seconds to reply. Check for remote work
  // after the probe and before asking anyone to discard edits.
  await checkBusy();
  const dirty = pending.filter((win): win is BrowserWindow => !!win && !win.isDestroyed());
  if (!dirty.length) return "clean";
  const disabled: BrowserWindow[] = [];
  const release = () => {
    for (const win of disabled) {
      if (!win.isDestroyed()) win.setEnabled(true);
    }
  };
  try {
    for (const win of dirty) {
      if (win.isDestroyed()) continue;
      if (!allowDiscard(win, locale)) {
        release();
        return "cancel";
      }
      // Consent covers only existing edits. Prevent new input while other
      // dialogs, the final busy check and installer handoff are pending.
      if (!win.isDestroyed() && win.isEnabled()) {
        win.setEnabled(false);
        disabled.push(win);
      }
    }
    return {
      approve: () => {
        for (const win of dirty) {
          if (!win.isDestroyed()) confirmedForUpdate.add(win);
        }
      },
      release,
    };
  } catch (error) {
    release();
    throw error;
  }
}

export function createMainWindow(opts: {
  dataDir: string;
  getTrustedOrigin: () => string;
  getPairUrl: () => string;
  preloadPath: string;
  iconPath?: string;
  additionalArguments: string[];
  isDev: boolean;
  getLocale: () => string;
  viewShortcuts: ViewShortcutHandlers;
  onResetBrowsers: () => void;
  onQuitCancelled: () => void;
  onLog?: (msg: string) => void;
}): BrowserWindow {
  const saved = loadWindowState(opts.dataDir);
  const dark = nativeTheme.shouldUseDarkColors;
  const windowOpts: BrowserWindowConstructorOptions = {
    title: "Lever",
    width: saved.width,
    height: saved.height,
    x: saved.x,
    y: saved.y,
    minWidth: MIN_WIDTH,
    minHeight: MIN_HEIGHT,
    show: false,
    backgroundColor: dark ? "#1f1f1f" : "#ececec",
    icon: opts.iconPath,
    webPreferences: {
      preload: opts.preloadPath,
      contextIsolation: true,
      nodeIntegration: false,
      sandbox: true,
      webSecurity: true,
      additionalArguments: opts.additionalArguments,
    },
  };

  if (process.platform === "darwin") {
    windowOpts.titleBarStyle = "hidden";
    windowOpts.trafficLightPosition = { x: 12, y: 17 };
  } else if (process.platform === "win32") {
    windowOpts.titleBarStyle = "hidden";
    windowOpts.titleBarOverlay = {
      color: "#00000000",
      symbolColor: dark ? "#f5f5f5" : "#171717",
      height: WIN_TITLEBAR_HEIGHT,
    };
    windowOpts.autoHideMenuBar = true;
  }

  const win = new BrowserWindow(windowOpts);
  const wc = win.webContents;
  installTrustedSessionGuards(wc.session, opts.getTrustedOrigin);
  const allowExternalWindowOpen = createWindowOpenGuard();
  let remoteKeyboard = false;
  function setRemoteKeyboard(active: boolean) {
    if (remoteKeyboard === active || wc.isDestroyed()) return;
    remoteKeyboard = active;
    wc.setIgnoreMenuShortcuts(active);
  }
  wc.ipc.on("desktop:remote-keyboard", (event, active) => {
    if (event.senderFrame === wc.mainFrame) setRemoteKeyboard(active === true);
  });
  attachNonDarwinShortcuts(wc, opts.viewShortcuts, () => remoteKeyboard);

  let lastFrame: DesktopFrame | null = null;
  const emitFrame = (force = false) => {
    if (win.isDestroyed() || wc.isDestroyed()) return;
    const next = computeDesktopFrame(win);
    if (
      !force &&
      lastFrame &&
      lastFrame.height === next.height &&
      lastFrame.left === next.left &&
      lastFrame.right === next.right
    ) {
      return;
    }
    lastFrame = next;
    wc.send("lever:desktop-frame", next);
  };

  wc.on("dom-ready", () => emitFrame(true));
  win.on("enter-full-screen", () => emitFrame());
  win.on("leave-full-screen", () => emitFrame());
  win.on("maximize", () => emitFrame());
  win.on("unmaximize", () => emitFrame());

  let saveTimer: ReturnType<typeof setTimeout> | undefined;
  const scheduleSave = () => {
    if (saveTimer) clearTimeout(saveTimer);
    saveTimer = setTimeout(() => {
      saveTimer = undefined;
      saveWindowState(opts.dataDir, win);
    }, 300);
  };
  win.on("resize", scheduleSave);
  win.on("move", scheduleSave);
  win.on("maximize", scheduleSave);
  win.on("unmaximize", scheduleSave);
  win.on("enter-full-screen", scheduleSave);
  win.on("leave-full-screen", scheduleSave);
  win.on("close", () => {
    if (saveTimer) {
      clearTimeout(saveTimer);
      saveTimer = undefined;
    }
    saveWindowState(opts.dataDir, win);
  });

  const openExternalGuarded = (url: string, disposition?: string) => {
    let parsed: URL;
    try {
      parsed = parseBrowserURL(url);
    } catch {
      return;
    }
    const visible = !win.isDestroyed() && win.isVisible();
    if (
      allowExternalWindowOpen({
        disposition,
        windowVisible: visible,
      })
    ) {
      openExternalSafe(parsed.toString());
    } else {
      opts.onLog?.(
        `blocked external window open disposition=${disposition ?? "navigate"} visible=${visible}`,
      );
    }
  };
  wc.setWindowOpenHandler((details) => {
    openExternalGuarded(details.url, details.disposition);
    return { action: "deny" };
  });
  const guardTrustedUrl = (event: Electron.Event, url: string) => {
    if (!isTrustedOriginURL(url, opts.getTrustedOrigin())) {
      event.preventDefault();
      openExternalGuarded(url);
    }
  };
  wc.on("will-navigate", guardTrustedUrl);
  wc.on("will-redirect", (event) => {
    if (!event.isMainFrame) return;
    guardTrustedUrl(event, event.url);
  });
  wc.on("will-prevent-unload", (event) => {
    if (win.isDestroyed()) {
      event.preventDefault();
      return;
    }
    if (allowDiscard(win, opts.getLocale())) {
      event.preventDefault();
    } else {
      opts.onQuitCancelled();
    }
  });
  wc.on("context-menu", (_event, params) => {
    if (win.isDestroyed() || wc.isDestroyed()) return;
    let externalLink: string | undefined;
    if (
      params.linkURL &&
      !isTrustedOriginURL(params.linkURL, opts.getTrustedOrigin())
    ) {
      try {
        parseBrowserURL(params.linkURL);
        externalLink = params.linkURL;
      } catch {
        externalLink = undefined;
      }
    }
    const template = buildMainContextMenuTemplate({
      params,
      text: nativeText(opts.getLocale(), process.platform),
      platform: process.platform,
      isDev: opts.isDev,
      externalLink,
      actions: {
        replaceMisspelling: (word) => {
          if (!wc.isDestroyed()) wc.replaceMisspelling(word);
        },
        lookUpSelection: () => {
          if (!wc.isDestroyed()) wc.showDefinitionForSelection();
        },
        openExternal: (url) => openExternalSafe(url),
        copyText: (value) => clipboard.writeText(value),
        copyImage: () => {
          if (!wc.isDestroyed()) wc.copyImageAt(params.x, params.y);
        },
        inspectElement: () => {
          if (!wc.isDestroyed()) wc.inspectElement(params.x, params.y);
        },
      },
    });
    if (template.length === 0) return;
    Menu.buildFromTemplate(template).popup({
      window: win,
      ...(params.menuSourceType === "keyboard"
        ? { x: Math.round(params.x), y: Math.round(params.y) }
        : {}),
      sourceType: params.menuSourceType,
    });
  });
  wc.on("did-navigate", () => {
    setRemoteKeyboard(false);
    opts.onResetBrowsers();
  });

  let revealed = false;
  const revealInitial = () => {
    if (revealed || win.isDestroyed()) return;
    revealed = true;
    if (saved.maximized) {
      win.maximize();
    }
    win.show();
  };

  wc.on("did-fail-load", (_event, code, desc, _url, isMainFrame) => {
    opts.onLog?.(`desktop page failed code=${code} desc=${desc}`);
    if (isMainFrame && code !== ERR_ABORTED) {
      revealInitial();
    }
  });
  wc.on("did-finish-load", () => {
    opts.onLog?.("desktop page loaded");
    emitFrame();
  });

  let crashRecoveries = 0;
  wc.on("render-process-gone", (_event, details) => {
    setRemoteKeyboard(false);
    opts.onLog?.(
      `desktop renderer gone reason=${details.reason} exitCode=${details.exitCode}`,
    );
    opts.onResetBrowsers();
    if (
      details.reason !== "clean-exit" &&
      crashRecoveries < 2 &&
      !win.isDestroyed() &&
      !wc.isDestroyed()
    ) {
      crashRecoveries += 1;
      const pairUrl = opts.getPairUrl();
      if (pairUrl) {
        void win.loadURL(pairUrl).catch(() => {});
      }
    }
  });

  win.once("ready-to-show", revealInitial);
  win.on("closed", () => {
    opts.onResetBrowsers();
  });

  void win.loadURL(opts.getPairUrl()).catch((err: unknown) => {
    opts.onLog?.(`load workbench failed: ${String(err)}`);
    revealInitial();
  });
  return win;
}
