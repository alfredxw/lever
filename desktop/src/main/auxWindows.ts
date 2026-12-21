import {
  BrowserWindow,
  clipboard,
  dialog,
  Menu,
  nativeTheme,
  screen,
  type BrowserWindowConstructorOptions,
  type WebContents,
} from "electron";
import { join } from "node:path";
import type {
  AuxiliaryWindowKind,
  DesktopFrame,
} from "../shared/contract";
import {
  AUXILIARY_WINDOW_DEFAULTS,
  auxiliaryWindowURL,
  computeAuxiliaryWindowBounds,
  isSameDocumentURL,
  isTrustedOriginURL,
  parseBrowserURL,
  validateAuxiliaryWindowRequest,
} from "../shared/validation";
import { buildMainContextMenuTemplate } from "./contextMenu";
import { nativeText } from "./locale";
import { attachNonDarwinShortcuts, type ViewShortcutHandlers } from "./menu";
import {
  installTrustedSessionGuards,
  openExternalSafe,
  readJsonFile,
  writeJsonFileAtomic,
} from "./util";
import { applyWindowsCaptionTheme } from "./window";
import { createWindowOpenGuard } from "./windowOpenGuard";

const AUX_WINDOW_STATE_FILE = "desktop-aux-window-state.json";
const MAX_AUXILIARY_WINDOWS = 16;
const AUX_MAC_TITLEBAR_HEIGHT = 40;
const AUX_MAC_TRAFFIC_LIGHT_INSET = 72;
const AUX_WIN_TITLEBAR_HEIGHT = 40;
const AUX_WIN_CAPTION_INSET_RIGHT = 138;
const ERR_ABORTED = -3;

interface PersistedAuxSize {
  width: number;
  height: number;
}

type PersistedAuxSizes = Partial<Record<AuxiliaryWindowKind, PersistedAuxSize>>;

interface AuxiliaryWindowEntry {
  key: string;
  kind: AuxiliaryWindowKind;
  path: string;
  win: BrowserWindow;
  saveTimer?: ReturnType<typeof setTimeout>;
}

export interface AuxiliaryWindowManagerOptions {
  dataDir: string;
  getTrustedOrigin: () => string;
  getPairUrl: () => string;
  preloadPath: string;
  iconPath?: string;
  getAdditionalArguments: () => string[];
  isDev: boolean;
  getLocale: () => string;
  viewShortcuts: ViewShortcutHandlers;
  getAnchorWindow: () => BrowserWindow | null;
  onVisibilityChange?: () => void;
  onKeysChange?: (keys: string[]) => void;
  onQuitCancelled?: () => void;
  onLog?: (msg: string) => void;
}

function computeAuxiliaryFrame(win: BrowserWindow): DesktopFrame {
  if (process.platform === "darwin") {
    const full = win.isFullScreen();
    return {
      height: AUX_MAC_TITLEBAR_HEIGHT,
      left: full ? 0 : AUX_MAC_TRAFFIC_LIGHT_INSET,
      right: 0,
    };
  }
  if (process.platform === "win32") {
    return {
      height: AUX_WIN_TITLEBAR_HEIGHT,
      left: 0,
      right: win.isFullScreen() ? 0 : AUX_WIN_CAPTION_INSET_RIGHT,
    };
  }
  return { height: 0, left: 0, right: 0 };
}

function applySafeAlwaysOnTop(win: BrowserWindow, pinned: boolean): boolean {
  if (win.isDestroyed()) return false;
  if (process.platform === "darwin") {
    // Use "floating" level so pinned auxiliary windows stay above normal apps
    // without covering IME candidate bars or system permission sheets.
    win.setAlwaysOnTop(pinned, pinned ? "floating" : "normal");
  } else {
    win.setAlwaysOnTop(pinned);
  }
  return win.isAlwaysOnTop();
}

export class AuxiliaryWindowManager {
  private readonly entries = new Map<string, AuxiliaryWindowEntry>();
  private readonly byWebContents = new Map<number, AuxiliaryWindowEntry>();
  private savedSizes: PersistedAuxSizes;
  private cascadeSeq = 0;

  constructor(private readonly opts: AuxiliaryWindowManagerOptions) {
    this.savedSizes = this.loadSavedSizes();
  }

  private loadSavedSizes(): PersistedAuxSizes {
    if (!this.opts.dataDir) return {};
    const parsed = readJsonFile<PersistedAuxSizes>(
      join(this.opts.dataDir, AUX_WINDOW_STATE_FILE),
    );
    if (!parsed || typeof parsed !== "object") return {};
    const out: PersistedAuxSizes = {};
    for (const kind of ["html", "media", "note"] as const) {
      const item = parsed[kind];
      const defaults = AUXILIARY_WINDOW_DEFAULTS[kind];
      if (
        item &&
        typeof item.width === "number" &&
        typeof item.height === "number" &&
        Number.isFinite(item.width) &&
        Number.isFinite(item.height) &&
        item.width >= defaults.minWidth &&
        item.height >= defaults.minHeight
      ) {
        out[kind] = {
          width: Math.min(4096, Math.round(item.width)),
          height: Math.min(4096, Math.round(item.height)),
        };
      }
    }
    return out;
  }

  private persistSize(kind: AuxiliaryWindowKind, win: BrowserWindow): void {
    if (!this.opts.dataDir || win.isDestroyed() || win.isMinimized()) return;
    const defaults = AUXILIARY_WINDOW_DEFAULTS[kind];
    try {
      const bounds =
        win.isMaximized() || win.isFullScreen()
          ? win.getNormalBounds()
          : win.getBounds();
      if (
        bounds.width < defaults.minWidth ||
        bounds.height < defaults.minHeight
      ) {
        return;
      }
      this.savedSizes[kind] = {
        width: Math.min(4096, Math.round(bounds.width)),
        height: Math.min(4096, Math.round(bounds.height)),
      };
      writeJsonFileAtomic(
        join(this.opts.dataDir, AUX_WINDOW_STATE_FILE),
        this.savedSizes,
      );
    } catch {
      // Non-fatal window geometry persistence failure.
    }
  }

  private targetWorkArea() {
    const focused = BrowserWindow.getFocusedWindow();
    const anchor =
      (focused && !focused.isDestroyed() ? focused : null) ??
      this.opts.getAnchorWindow();
    if (anchor && !anchor.isDestroyed()) {
      return screen.getDisplayMatching(anchor.getBounds()).workArea;
    }
    try {
      return screen.getDisplayNearestPoint(screen.getCursorScreenPoint())
        .workArea;
    } catch {
      return screen.getPrimaryDisplay().workArea;
    }
  }

  isAuxiliaryWebContents(sender: WebContents): boolean {
    if (sender.isDestroyed()) return false;
    const entry = this.byWebContents.get(sender.id);
    return Boolean(entry && !entry.win.isDestroyed() && entry.win.webContents === sender);
  }

  hasVisibleWindows(): boolean {
    for (const entry of this.entries.values()) {
      if (!entry.win.isDestroyed() && entry.win.isVisible()) return true;
    }
    return false;
  }

  getWindows(): BrowserWindow[] {
    const result: BrowserWindow[] = [];
    for (const entry of this.entries.values()) {
      if (!entry.win.isDestroyed()) result.push(entry.win);
    }
    return result;
  }

  listKeys(): string[] {
    const keys: string[] = [];
    for (const entry of this.entries.values()) {
      if (!entry.win.isDestroyed()) keys.push(entry.key);
    }
    return keys;
  }

  private emitKeysChanged(): void {
    this.opts.onKeysChange?.(this.listKeys());
  }

  setAlwaysOnTop(sender: WebContents, pinned: boolean): boolean {
    if (sender.isDestroyed()) {
      throw new Error("Auxiliary window is closed");
    }
    const entry = this.byWebContents.get(sender.id);
    if (!entry || entry.win.isDestroyed() || entry.win.webContents !== sender) {
      throw new Error("Always-on-top is only available for auxiliary windows");
    }
    return applySafeAlwaysOnTop(entry.win, pinned);
  }

  updateKey(sender: WebContents, rawKey: unknown, rawPath?: unknown): void {
    if (sender.isDestroyed()) return;
    const entry = this.byWebContents.get(sender.id);
    if (!entry || entry.win.isDestroyed() || entry.win.webContents !== sender) {
      return;
    }
    const key = typeof rawKey === "string" ? rawKey.trim() : "";
    if (!key || key.length > 512 || /[\u0000-\u001f\u007f]/.test(key)) {
      return;
    }
    const existing = this.entries.get(key);
    if (existing && existing !== entry && !existing.win.isDestroyed()) {
      return;
    }
    let nextPath = entry.path;
    if (typeof rawPath === "string" && rawPath.trim()) {
      const normalized = validateAuxiliaryWindowRequest({
        kind: entry.kind,
        key,
        path: rawPath,
      });
      nextPath = normalized.path;
    }
    const changed = entry.key !== key;
    if (changed) {
      this.entries.delete(entry.key);
      entry.key = key;
      this.entries.set(key, entry);
    }
    entry.path = nextPath;
    if (changed) {
      this.emitKeysChanged();
    }
  }

  open(rawRequest: unknown): void {
    const req = validateAuxiliaryWindowRequest(rawRequest);
    const origin = this.opts.getTrustedOrigin();
    if (!origin) {
      throw new Error("Backend is not ready");
    }
    const targetUrl = auxiliaryWindowURL(
      origin,
      req.path,
      this.opts.getPairUrl(),
    );

    const existing = this.entries.get(req.key);
    if (existing && !existing.win.isDestroyed()) {
      const win = existing.win;
      if (win.isMinimized()) win.restore();
      if (req.title && req.title !== "Lever") {
        win.setTitle(req.title);
      }
      if (existing.path !== req.path) {
        existing.path = req.path;
        void win.loadURL(targetUrl).catch((err: unknown) => {
          this.opts.onLog?.(
            `reload auxiliary window (${req.kind}) failed: ${String(err)}`,
          );
        });
      }
      win.show();
      win.focus();
      this.opts.onVisibilityChange?.();
      return;
    }

    if (this.entries.size >= MAX_AUXILIARY_WINDOWS) {
      throw new Error(
        `Maximum of ${MAX_AUXILIARY_WINDOWS} auxiliary windows reached`,
      );
    }

    const defaults = AUXILIARY_WINDOW_DEFAULTS[req.kind];
    const saved = this.savedSizes[req.kind];
    const bounds = computeAuxiliaryWindowBounds({
      width: req.width ?? saved?.width ?? defaults.width,
      height: req.height ?? saved?.height ?? defaults.height,
      minWidth: defaults.minWidth,
      minHeight: defaults.minHeight,
      workArea: this.targetWorkArea(),
      cascadeIndex: this.entries.size === 0 ? 0 : ++this.cascadeSeq,
    });

    const dark = nativeTheme.shouldUseDarkColors;
    const windowOpts: BrowserWindowConstructorOptions = {
      title: req.title,
      width: bounds.width,
      height: bounds.height,
      x: bounds.x,
      y: bounds.y,
      minWidth: defaults.minWidth,
      minHeight: defaults.minHeight,
      show: false,
      backgroundColor: dark ? "#1f1f1f" : "#ececec",
      icon: this.opts.iconPath,
      webPreferences: {
        preload: this.opts.preloadPath,
        contextIsolation: true,
        nodeIntegration: false,
        sandbox: true,
        webSecurity: true,
        additionalArguments: this.opts.getAdditionalArguments(),
      },
    };

    if (process.platform === "darwin") {
      windowOpts.titleBarStyle = "hidden";
      windowOpts.trafficLightPosition = { x: 12, y: 14 };
    } else if (process.platform === "win32") {
      windowOpts.titleBarStyle = "hidden";
      windowOpts.titleBarOverlay = {
        color: "#00000000",
        symbolColor: dark ? "#f5f5f5" : "#171717",
        height: AUX_WIN_TITLEBAR_HEIGHT,
      };
      windowOpts.autoHideMenuBar = true;
    }

    const win = new BrowserWindow(windowOpts);
    const wc = win.webContents;
    const entry: AuxiliaryWindowEntry = {
      key: req.key,
      kind: req.kind,
      path: req.path,
      win,
    };
    this.entries.set(req.key, entry);
    this.byWebContents.set(wc.id, entry);
    this.emitKeysChanged();

    if (req.alwaysOnTop) {
      applySafeAlwaysOnTop(win, true);
    }

    installTrustedSessionGuards(wc.session, this.opts.getTrustedOrigin);
    const allowExternalWindowOpen = createWindowOpenGuard();
    attachNonDarwinShortcuts(wc, this.opts.viewShortcuts);

    // Auxiliary windows have no workspace tabs, so Cmd/Ctrl+W closes this
    // window directly without risking the main workbench window.
    wc.on("before-input-event", (event, input) => {
      if (input.type !== "keyDown" || win.isDestroyed() || wc.isDestroyed()) {
        return;
      }
      const key = input.key.toLowerCase();
      const closeShortcut =
        process.platform === "darwin"
          ? input.meta && !input.control && !input.alt && !input.shift && key === "w"
          : input.control && !input.meta && !input.alt && !input.shift && key === "w";
      if (closeShortcut) {
        event.preventDefault();
        win.close();
      }
    });

    let lastFrame: DesktopFrame | null = null;
    const emitFrame = (force = false) => {
      if (win.isDestroyed() || wc.isDestroyed()) return;
      const next = computeAuxiliaryFrame(win);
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
    wc.on("did-finish-load", () => emitFrame());
    win.on("enter-full-screen", () => emitFrame());
    win.on("leave-full-screen", () => emitFrame());
    win.on("maximize", () => emitFrame());
    win.on("unmaximize", () => emitFrame());

    const scheduleSave = () => {
      if (entry.saveTimer) clearTimeout(entry.saveTimer);
      entry.saveTimer = setTimeout(() => {
        entry.saveTimer = undefined;
        this.persistSize(entry.kind, win);
      }, 300);
    };
    win.on("resize", scheduleSave);
    win.on("close", () => {
      if (entry.saveTimer) {
        clearTimeout(entry.saveTimer);
        entry.saveTimer = undefined;
      }
      this.persistSize(entry.kind, win);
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
        this.opts.onLog?.(
          `blocked auxiliary external window open disposition=${disposition ?? "navigate"} visible=${visible}`,
        );
      }
    };
    wc.setWindowOpenHandler((details) => {
      openExternalGuarded(details.url, details.disposition);
      return { action: "deny" };
    });
    const guardTrustedUrl = (event: Electron.Event, url: string) => {
      if (!isTrustedOriginURL(url, this.opts.getTrustedOrigin())) {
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
      const text = nativeText(this.opts.getLocale(), process.platform);
      const choice = dialog.showMessageBoxSync(win, {
        type: "question",
        buttons: [text.unsavedLeave, text.unsavedStay],
        defaultId: 1,
        cancelId: 1,
        title: text.unsavedTitle,
        message: text.unsavedTitle,
        detail: text.unsavedMessage,
      });
      if (choice === 0) {
        event.preventDefault();
      } else {
        this.opts.onQuitCancelled?.();
      }
    });

    wc.on("context-menu", (_event, params) => {
      if (win.isDestroyed() || wc.isDestroyed()) return;
      let externalLink: string | undefined;
      if (
        params.linkURL &&
        !isTrustedOriginURL(params.linkURL, this.opts.getTrustedOrigin())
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
        text: nativeText(this.opts.getLocale(), process.platform),
        platform: process.platform,
        isDev: this.opts.isDev,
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

    let revealed = false;
    const reveal = () => {
      if (revealed || win.isDestroyed()) return;
      revealed = true;
      win.show();
      win.focus();
      this.opts.onVisibilityChange?.();
    };
    win.once("ready-to-show", reveal);
    win.on("show", () => this.opts.onVisibilityChange?.());
    win.on("hide", () => this.opts.onVisibilityChange?.());

    wc.on("did-fail-load", (_event, code, desc, _url, isMainFrame) => {
      this.opts.onLog?.(
        `auxiliary page (${req.kind}) failed code=${code} desc=${desc}`,
      );
      if (isMainFrame && code !== ERR_ABORTED) {
        reveal();
      }
    });

    let crashRecoveries = 0;
    wc.on("render-process-gone", (_event, details) => {
      this.opts.onLog?.(
        `auxiliary renderer (${req.kind}) gone reason=${details.reason} exitCode=${details.exitCode}`,
      );
      if (
        details.reason !== "clean-exit" &&
        crashRecoveries < 2 &&
        !win.isDestroyed() &&
        !wc.isDestroyed()
      ) {
        crashRecoveries += 1;
        const freshOrigin = this.opts.getTrustedOrigin();
        if (freshOrigin) {
          const freshUrl = auxiliaryWindowURL(
            freshOrigin,
            entry.path,
            this.opts.getPairUrl(),
          );
          void win.loadURL(freshUrl).catch(() => {});
        }
      }
    });

    const wcId = wc.id;
    win.on("closed", () => {
      if (entry.saveTimer) {
        clearTimeout(entry.saveTimer);
        entry.saveTimer = undefined;
      }
      if (this.entries.get(req.key) === entry) {
        this.entries.delete(req.key);
      }
      this.byWebContents.delete(wcId);
      if (this.entries.size === 0) {
        this.cascadeSeq = 0;
      }
      this.emitKeysChanged();
      this.opts.onVisibilityChange?.();
    });

    void win.loadURL(targetUrl).catch((err: unknown) => {
      this.opts.onLog?.(
        `load auxiliary window (${req.kind}) failed: ${String(err)}`,
      );
      reveal();
    });
  }

  reloadForReconnect(): void {
    const origin = this.opts.getTrustedOrigin();
    if (!origin) return;
    const pairUrl = this.opts.getPairUrl();
    for (const entry of this.entries.values()) {
      const win = entry.win;
      if (win.isDestroyed() || win.webContents.isDestroyed()) continue;
      const wc = win.webContents;
      let logicalPath = entry.path;
      try {
        const current = new URL(wc.getURL());
        if (current.pathname.startsWith("/popout/")) {
          logicalPath = `${current.pathname}${current.search}`;
          entry.path = logicalPath;
        }
      } catch {
        // Keep last recorded logical path.
      }
      let targetUrl: string;
      try {
        targetUrl = auxiliaryWindowURL(origin, logicalPath, pairUrl);
      } catch {
        continue;
      }
      const sameDoc = isSameDocumentURL(wc.getURL(), targetUrl);
      void win
        .loadURL(targetUrl)
        .then(() => {
          if (sameDoc && !win.isDestroyed() && !wc.isDestroyed()) {
            wc.reloadIgnoringCache();
          }
        })
        .catch((err: unknown) => {
          this.opts.onLog?.(
            `reload auxiliary window after sidecar reconnect failed: ${String(err)}`,
          );
        });
    }
  }

  reloadAllIgnoringCache(): void {
    for (const entry of this.entries.values()) {
      if (!entry.win.isDestroyed() && !entry.win.webContents.isDestroyed()) {
        entry.win.webContents.reloadIgnoringCache();
      }
    }
  }

  applyThemeToWindows(dark: boolean): void {
    for (const entry of this.entries.values()) {
      if (!entry.win.isDestroyed()) {
        applyWindowsCaptionTheme(entry.win, dark);
      }
    }
  }

  closeAll(): void {
    for (const entry of [...this.entries.values()]) {
      if (entry.saveTimer) {
        clearTimeout(entry.saveTimer);
        entry.saveTimer = undefined;
      }
      if (!entry.win.isDestroyed()) {
        entry.win.destroy();
      }
    }
    this.entries.clear();
    this.byWebContents.clear();
    this.cascadeSeq = 0;
    this.emitKeysChanged();
  }
}
