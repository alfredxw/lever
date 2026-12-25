import {
  app,
  BrowserWindow,
  globalShortcut,
  Menu,
  nativeImage,
  nativeTheme,
  screen,
  Tray,
  type MenuItemConstructorOptions,
  type Point,
  type Rectangle,
} from "electron";
import { existsSync } from "node:fs";
import { createRequire } from "node:module";
import { join, sep } from "node:path";
import type {
  NotificationTarget,
  TrayAttentionSnapshot,
  TrayNotice,
  TrayPreferences,
  TrayState,
  TrayStatusSummary,
  UpdateState,
} from "../shared/contract";
import {
  computeFlyoutBounds,
  defaultTrayPreferences,
  formatTrayStatusLine,
  isSameDocumentURL,
  isTrustedOriginURL,
  normalizeTrayPreferences,
  parseBrowserURL,
  TRAY_PANEL_HEIGHT,
  TRAY_PANEL_WIDTH,
  trayPanelURL,
  trayPlatformSupported,
  validateGlobalShortcut,
} from "../shared/validation";
import {
  formatLabel,
  isChinese,
  nativeText,
  notificationTitleForKind,
} from "./locale";
import type { NotificationsService } from "./notifications";
import type { TrayVisualPayload } from "./sidecar";
import {
  installTrustedSessionGuards,
  openExternalSafe,
  readJsonFile,
  writeJsonFileAtomic,
} from "./util";
import { createWindowOpenGuard } from "./windowOpenGuard";

const TRAY_PREFS_FILE = "desktop-tray.json";
const TRAY_GUID = "c8e1d9b4-5c34-4c6e-9d1c-9e4d2e7b4a10";
const TRAY_CLICK_SUPPRESS_MS = 600;
const LOGIN_ITEM_ARGS = ["--background"];

function loadTrayPreferences(dataDir: string): TrayPreferences {
  const defaults = defaultTrayPreferences();
  if (!dataDir) return normalizeTrayPreferences(defaults);
  const parsed = readJsonFile<Partial<TrayPreferences>>(
    join(dataDir, TRAY_PREFS_FILE),
  );
  if (!parsed) return normalizeTrayPreferences(defaults);
  return normalizeTrayPreferences({
    enabled:
      typeof parsed.enabled === "boolean" ? parsed.enabled : defaults.enabled,
    closeToTray:
      typeof parsed.closeToTray === "boolean"
        ? parsed.closeToTray
        : defaults.closeToTray,
    hideDockClosed:
      typeof parsed.hideDockClosed === "boolean"
        ? parsed.hideDockClosed
        : defaults.hideDockClosed,
    statusTextMode:
      typeof parsed.statusTextMode === "string"
        ? parsed.statusTextMode
        : defaults.statusTextMode,
    globalShortcut:
      typeof parsed.globalShortcut === "string"
        ? parsed.globalShortcut
        : defaults.globalShortcut,
  });
}

function saveTrayPreferences(dataDir: string, prefs: TrayPreferences): void {
  if (!dataDir) return;
  writeJsonFileAtomic(
    join(dataDir, TRAY_PREFS_FILE),
    normalizeTrayPreferences(prefs),
  );
}

function detectOpenAtLoginSupported(): boolean {
  if (process.platform === "win32") return true;
  if (process.platform === "darwin") {
    return process.execPath.includes(".app/Contents/MacOS/");
  }
  return false;
}

function readLoginItemSettings() {
  if (process.platform === "win32") {
    return app.getLoginItemSettings({ args: LOGIN_ITEM_ARGS });
  }
  return app.getLoginItemSettings();
}

function pointInRect(pt: Point, rect: Rectangle, pad = 4): boolean {
  if (rect.width <= 0 && rect.height <= 0) return false;
  return (
    pt.x >= rect.x - pad &&
    pt.x <= rect.x + rect.width + pad &&
    pt.y >= rect.y - pad &&
    pt.y <= rect.y + rect.height + pad
  );
}

interface DarwinTrayAddon {
  setAdaptiveTrayImage(
    lightPng: Buffer,
    darkPng: Buffer,
    scaleFactor?: number,
  ): boolean;
}

let darwinTrayAddonLoaded = false;
let darwinTrayAddon: DarwinTrayAddon | null = null;

function loadDarwinTrayAddon(
  onLog?: (msg: string) => void,
): DarwinTrayAddon | null {
  if (process.platform !== "darwin") return null;
  if (darwinTrayAddonLoaded) return darwinTrayAddon;
  darwinTrayAddonLoaded = true;
  try {
    const candidate = join(__dirname, "tray_appearance_darwin.node");
    const unpacked = candidate.replace(
      `${sep}app.asar${sep}`,
      `${sep}app.asar.unpacked${sep}`,
    );
    const addonPath = existsSync(unpacked) ? unpacked : candidate;
    if (!existsSync(addonPath)) {
      onLog?.(`darwin tray appearance addon missing at ${addonPath}`);
      return null;
    }
    const nodeRequire = createRequire(__filename);
    const loaded = nodeRequire(addonPath) as Partial<DarwinTrayAddon>;
    if (typeof loaded.setAdaptiveTrayImage === "function") {
      darwinTrayAddon = loaded as DarwinTrayAddon;
    }
  } catch (err) {
    onLog?.(`load darwin tray appearance addon failed: ${String(err)}`);
  }
  return darwinTrayAddon;
}

export function systemTrayUsesDarkColors(): boolean {
  if (process.platform === "win32") {
    return nativeTheme.shouldUseDarkColorsForSystemIntegratedUI;
  }
  return nativeTheme.shouldUseDarkColors;
}

function buildTrayImage(iconPng: string, isTemplate: boolean) {
  if (!iconPng) return nativeImage.createEmpty();
  const img = nativeImage.createFromBuffer(Buffer.from(iconPng, "base64"), {
    scaleFactor: 2,
  });
  if (process.platform === "darwin") {
    img.setTemplateImage(isTemplate);
  }
  return img;
}

export class TrayService {
  private prefs: TrayPreferences;
  private summary: TrayStatusSummary = {
    pendingCount: 0,
    runningCount: 0,
    unreadCount: 0,
    lowestQuotaPercent: -1,
    todayCostUsd: 0,
    todayTokens: 0,
  };
  private visual: TrayVisualPayload = {
    summary: this.summary,
    iconPng: "",
    iconTemplate: true,
    title: "",
    tooltip: "Lever",
  };
  private receivedLiveTray = false;
  private attentionSnapshot: TrayAttentionSnapshot | null = null;

  private desktopNotifications = false;
  private openAtLogin = false;
  private readonly openAtLoginSupported = detectOpenAtLoginSupported();
  private openAtLoginError = "";
  private shortcutRegistered = "";
  private shortcutError = "";

  private tray: Tray | null = null;
  private trayImageSized = false;
  private lastTrayIconKey = "";
  private lastTrayTitle = "";
  private lastTrayTooltip = "";
  private lastClickBounds: Rectangle | null = null;

  private flyout: BrowserWindow | null = null;
  private flyoutLoaded = false;
  private flyoutFocusNext = false;
  private pendingFlyoutShow: { focusComposer: boolean } | null = null;
  private cancelPendingFlyoutReveal: (() => void) | null = null;
  private suppressNextTrayClickUntil = 0;

  private mainWindow: BrowserWindow | null = null;
  private mainWindowReady = false;
  private ensureMainWindow: (() => BrowserWindow) | null = null;
  private hasVisibleAuxiliaryWindows: (() => boolean) | null = null;
  private getAdditionalArguments: () => string[] = () => [];
  private updateTrayConfigFn:
    | ((patch: {
        mode?: string;
        dark?: boolean;
        zh?: boolean;
        keepAwakeMode?: string;
      }) => void)
    | null = null;
  private onCheckForUpdates: (() => void) | null = null;

  private getTrustedOrigin: () => string = () => "";
  private getPairUrl: () => string = () => "";
  private preloadPath = "";

  private lastBadge = -1;
  private started = false;
  private quitting = false;
  private themeHandler: (() => void) | null = null;
  private devDockImage: Electron.NativeImage | null = null;

  constructor(
    private readonly dataDir: string,
    private readonly notifications: NotificationsService,
    private readonly getLocale: () => string,
    private readonly onLog?: (msg: string) => void,
    private readonly devIconPath?: string,
  ) {
    this.prefs = loadTrayPreferences(dataDir);
  }

  initialStatusTextMode(): string {
    return this.prefs.statusTextMode;
  }

  bindRuntime(opts: {
    getTrustedOrigin: () => string;
    getPairUrl: () => string;
    preloadPath: string;
    getAdditionalArguments: () => string[];
    initialTray: TrayVisualPayload;
    ensureMainWindow: () => BrowserWindow;
    hasVisibleAuxiliaryWindows?: () => boolean;
    updateTrayConfig: (patch: {
      mode?: string;
      dark?: boolean;
      zh?: boolean;
      keepAwakeMode?: string;
    }) => void;
    onCheckForUpdates: () => void;
  }): void {
    this.getTrustedOrigin = opts.getTrustedOrigin;
    this.getPairUrl = opts.getPairUrl;
    this.preloadPath = opts.preloadPath;
    this.getAdditionalArguments = opts.getAdditionalArguments;
    this.ensureMainWindow = opts.ensureMainWindow;
    this.hasVisibleAuxiliaryWindows = opts.hasVisibleAuxiliaryWindows ?? null;
    this.updateTrayConfigFn = opts.updateTrayConfig;
    this.onCheckForUpdates = opts.onCheckForUpdates;
    if (!this.receivedLiveTray) {
      this.applyVisualPayload(opts.initialTray, false);
    }
  }

  setUpdateTrayConfig(
    fn: (patch: {
      mode?: string;
      dark?: boolean;
      zh?: boolean;
      keepAwakeMode?: string;
    }) => void,
  ): void {
    this.updateTrayConfigFn = fn;
    fn({
      mode: this.prefs.statusTextMode,
      dark: systemTrayUsesDarkColors(),
      zh: isChinese(this.getLocale()),
    });
  }

  getFlyoutWindow(): BrowserWindow | null {
    return this.flyout && !this.flyout.isDestroyed() ? this.flyout : null;
  }

  getMainWindow(): BrowserWindow | null {
    return this.mainWindow && !this.mainWindow.isDestroyed()
      ? this.mainWindow
      : null;
  }

  isQuitting(): boolean {
    return this.quitting;
  }

  markQuitting(): void {
    this.quitting = true;
  }

  clearQuitting(): void {
    this.quitting = false;
  }

  shouldCloseToTray(): boolean {
    return (
      trayPlatformSupported() && this.prefs.enabled && this.prefs.closeToTray
    );
  }

  startInBackground(flagBackground: boolean): boolean {
    if (!this.shouldCloseToTray()) return false;
    if (flagBackground) return true;
    try {
      const settings = readLoginItemSettings();
      return Boolean(
        settings.wasOpenedAtLogin ||
          (settings as { wasOpenedAsHidden?: boolean }).wasOpenedAsHidden,
      );
    } catch {
      return false;
    }
  }

  attachMainWindow(win: BrowserWindow): void {
    this.mainWindow = win;
    this.mainWindowReady = win.isVisible();
    win.once("ready-to-show", () => {
      if (this.mainWindow === win) {
        this.mainWindowReady = true;
      }
    });
    win.on("show", () => {
      if (this.mainWindow === win) {
        this.mainWindowReady = true;
      }
      this.syncDockPolicy(true);
    });
    win.on("close", (event) => {
      if (this.quitting || !this.shouldCloseToTray()) return;
      event.preventDefault();
      win.hide();
      this.syncDockPolicy(false);
    });
    win.webContents.on("render-process-gone", () => {
      if (this.mainWindow === win) {
        this.attentionSnapshot = null;
      }
    });
    win.on("closed", () => {
      if (this.mainWindow === win) {
        this.mainWindow = null;
        this.mainWindowReady = false;
        this.attentionSnapshot = null;
      }
      if (
        !this.quitting &&
        !this.shouldCloseToTray() &&
        this.flyout &&
        !this.flyout.isDestroyed()
      ) {
        this.flyout.destroy();
        this.flyout = null;
        this.flyoutLoaded = false;
      }
    });
  }

  start(): void {
    if (!trayPlatformSupported() || this.started) return;
    this.started = true;

    if (this.openAtLoginSupported) {
      try {
        this.openAtLogin = readLoginItemSettings().openAtLogin;
      } catch {
        this.openAtLogin = false;
      }
    }

    if (this.prefs.enabled) {
      this.installTrayItem();
    }
    this.applyGlobalShortcut(this.prefs.globalShortcut);

    this.themeHandler = () => {
      this.updateTrayConfigFn?.({ dark: systemTrayUsesDarkColors() });
    };
    nativeTheme.on("updated", this.themeHandler);

    this.emitState();
  }

  stop(): void {
    this.quitting = true;
    if (this.themeHandler) {
      nativeTheme.removeListener("updated", this.themeHandler);
      this.themeHandler = null;
    }
    if (this.shortcutRegistered) {
      try {
        globalShortcut.unregister(this.shortcutRegistered);
      } catch {
        // Ignore teardown errors.
      }
      this.shortcutRegistered = "";
    }
    if (this.flyout && !this.flyout.isDestroyed()) {
      this.flyout.destroy();
    }
    this.flyout = null;
    this.flyoutLoaded = false;
    // On macOS, calling removeStatusItem: during app exit clears the user's
    // Command-dragged menu bar position for the autosaveName; let process exit
    // reclaim it instead.
    if (process.platform !== "darwin" && this.tray && !this.tray.isDestroyed()) {
      this.tray.destroy();
    }
    this.tray = null;
  }

  onTrayVisual(payload: TrayVisualPayload): void {
    this.receivedLiveTray = true;
    this.applyVisualPayload(payload, true);
  }

  private applyVisualPayload(payload: TrayVisualPayload, emit: boolean): void {
    const mainAlive = Boolean(
      this.mainWindow &&
        !this.mainWindow.isDestroyed() &&
        !this.mainWindow.webContents.isDestroyed(),
    );
    const useSnapshotCounts = this.attentionSnapshot !== null && mainAlive;
    const nextSummary: TrayStatusSummary = {
      ...payload.summary,
      ...(useSnapshotCounts && this.attentionSnapshot
        ? {
            pendingCount: this.attentionSnapshot.counts.totalPending,
            runningCount: this.attentionSnapshot.counts.runningCount,
            offlineHostCount: this.attentionSnapshot.counts.offlineHostCount,
          }
        : {}),
      updateStatus: this.summary.updateStatus,
      updateVersion: this.summary.updateVersion,
    };
    this.summary = nextSummary;
    this.visual = payload.iconPng
      ? { ...payload, summary: nextSummary }
      : {
          ...this.visual,
          ...payload,
          iconPng: this.visual.iconPng,
          iconLightPng: this.visual.iconLightPng,
          iconDarkPng: this.visual.iconDarkPng,
          iconTemplate: this.visual.iconTemplate,
          summary: nextSummary,
        };
    this.syncNativeTray();
    if (emit) {
      this.emitState();
    }
  }

  onMonitorNotice(notice: TrayNotice): void {
    if (!this.desktopNotifications) return;
    const title = notificationTitleForKind(this.getLocale(), notice.kind);
    this.notifications.showBackground(
      notice.id,
      notice.target,
      title,
      notice.agentName,
    );
  }

  onUpdateState(state: UpdateState): void {
    const changed =
      this.summary.updateStatus !== state.status ||
      this.summary.updateVersion !== state.version;
    this.summary = {
      ...this.summary,
      updateStatus: state.status,
      updateVersion: state.version,
    };
    if (changed) {
      this.emitState();
    }
  }

  onLocaleChanged(locale: string): void {
    this.updateTrayConfigFn?.({ zh: isChinese(locale) });
  }

  private isMainWindowVisible(): boolean {
    return Boolean(
      this.mainWindow &&
        !this.mainWindow.isDestroyed() &&
        this.mainWindow.isVisible(),
    );
  }

  private applyDevDockIcon(): void {
    if (process.platform !== "darwin" || !this.devIconPath || !app.dock) return;
    try {
      this.devDockImage ??= nativeImage.createFromPath(this.devIconPath);
      app.dock.setIcon(this.devDockImage);
    } catch {
      // Non-fatal dev Dock icon restore.
    }
  }

  private installTrayItem(): void {
    if (this.tray || this.quitting) return;
    try {
      const img = buildTrayImage(this.visual.iconPng, this.visual.iconTemplate);
      const tray = new Tray(img, TRAY_GUID);
      if (process.platform === "darwin") {
        tray.setIgnoreDoubleClickEvents(true);
      }
      tray.on("click", (event, bounds) => {
        if (process.platform === "darwin" && event.ctrlKey) {
          this.showContextMenu();
          return;
        }
        this.togglePanel(bounds);
      });
      tray.on("right-click", () => {
        this.showContextMenu();
      });
      this.tray = tray;
      this.trayImageSized = Boolean(this.visual.iconPng);
      this.lastTrayIconKey = "";
      this.lastTrayTitle = "";
      this.lastTrayTooltip = "";
      this.syncNativeTray();
    } catch (err) {
      this.onLog?.(`create tray icon failed: ${String(err)}`);
    }
  }

  private removeTrayItem(): void {
    if (this.flyout && !this.flyout.isDestroyed()) {
      this.flyout.destroy();
    }
    this.flyout = null;
    this.flyoutLoaded = false;
    if (this.tray && !this.tray.isDestroyed()) {
      this.tray.destroy();
    }
    this.tray = null;
    this.trayImageSized = false;
    this.lastTrayIconKey = "";
    this.lastTrayTitle = "";
    this.lastTrayTooltip = "";
  }

  private syncNativeTray(): void {
    if (process.platform === "darwin") {
      const badge = this.summary.pendingCount;
      if (badge !== this.lastBadge) {
        this.lastBadge = badge;
        try {
          app.setBadgeCount(badge);
        } catch {
          // Non-fatal.
        }
      }
    }
    if (!this.tray || this.tray.isDestroyed()) return;
    if (this.visual.iconPng) {
      const iconKey = `${this.visual.iconTemplate ? "T" : "C"}:${this.visual.iconPng}:${this.visual.iconLightPng ?? ""}:${this.visual.iconDarkPng ?? ""}`;
      if (iconKey !== this.lastTrayIconKey) {
        let adaptiveApplied = false;
        if (
          process.platform === "darwin" &&
          !this.visual.iconTemplate &&
          this.visual.iconLightPng &&
          this.visual.iconDarkPng
        ) {
          if (!this.trayImageSized) {
            this.tray.setImage(buildTrayImage(this.visual.iconPng, false));
            this.trayImageSized = true;
          }
          const addon = loadDarwinTrayAddon(this.onLog);
          if (addon) {
            try {
              adaptiveApplied = addon.setAdaptiveTrayImage(
                Buffer.from(this.visual.iconLightPng, "base64"),
                Buffer.from(this.visual.iconDarkPng, "base64"),
                2,
              );
              if (!adaptiveApplied) {
                this.onLog?.(
                  "apply adaptive tray image returned false; using fallback",
                );
              }
            } catch (err) {
              this.onLog?.(`apply adaptive tray image failed: ${String(err)}`);
            }
          }
        }
        if (!adaptiveApplied) {
          this.tray.setImage(
            buildTrayImage(this.visual.iconPng, this.visual.iconTemplate),
          );
          this.trayImageSized = true;
        }
        this.lastTrayIconKey = iconKey;
      }
    }
    if (process.platform === "darwin" && this.visual.title !== this.lastTrayTitle) {
      this.tray.setTitle(this.visual.title, { fontType: "monospacedDigit" });
      this.lastTrayTitle = this.visual.title;
    }
    const tooltip = this.visual.tooltip || "Lever";
    if (tooltip !== this.lastTrayTooltip) {
      this.tray.setToolTip(tooltip);
      this.lastTrayTooltip = tooltip;
    }
  }

  syncDockPolicy(windowVisible: boolean): void {
    if (process.platform !== "darwin" || !app.dock) return;
    const hideDock =
      this.prefs.enabled && this.prefs.closeToTray && this.prefs.hideDockClosed;
    const anyVisible =
      windowVisible || Boolean(this.hasVisibleAuxiliaryWindows?.());
    if (anyVisible || !hideDock) {
      void app.dock.show().then(
        () => this.applyDevDockIcon(),
        () => {},
      );
    } else {
      app.dock.hide();
    }
  }

  private applyGlobalShortcut(raw: string): void {
    const shortcut = raw.trim();
    if (!shortcut) {
      this.shortcutError = "";
    }
    if (this.shortcutRegistered === shortcut) return;
    if (this.shortcutRegistered) {
      try {
        globalShortcut.unregister(this.shortcutRegistered);
      } catch {
        // Ignore.
      }
      this.shortcutRegistered = "";
      this.shortcutError = "";
    }
    if (!shortcut) return;
    try {
      const ok = globalShortcut.register(shortcut, () => {
        this.toggleFromShortcut();
      });
      if (ok) {
        this.shortcutRegistered = shortcut;
        this.shortcutError = "";
      } else {
        this.shortcutError = `Failed to register shortcut "${shortcut}"`;
      }
    } catch (err) {
      this.shortcutError = err instanceof Error ? err.message : String(err);
    }
  }

  private toggleFromShortcut(): void {
    if (!this.prefs.enabled || !this.tray || this.tray.isDestroyed()) {
      this.showMainWindow();
      return;
    }
    if (this.flyout && !this.flyout.isDestroyed() && this.flyout.isVisible()) {
      this.flyout.hide();
      return;
    }
    this.showPanel(true);
  }

  private positionFlyout(win: BrowserWindow, clickedBounds?: Rectangle): void {
    if (!this.tray || this.tray.isDestroyed()) return;
    const liveBounds = this.tray.getBounds();
    const trayBounds =
      clickedBounds && (clickedBounds.width > 0 || clickedBounds.height > 0)
        ? clickedBounds
        : liveBounds;
    if (trayBounds.width > 0 || trayBounds.height > 0) {
      this.lastClickBounds = trayBounds;
    }
    const cursor = screen.getCursorScreenPoint();
    const anchor =
      trayBounds.width > 0 || trayBounds.height > 0
        ? {
            x: trayBounds.x + trayBounds.width / 2,
            y: trayBounds.y + trayBounds.height / 2,
          }
        : cursor;
    const targetDisplay = screen.getDisplayNearestPoint(anchor);
    const prevDisplay = screen.getDisplayMatching(win.getBounds());
    const nextBounds = computeFlyoutBounds({
      platform: process.platform,
      trayBounds,
      cursor,
      workArea: targetDisplay.workArea,
      displayBounds: targetDisplay.bounds,
    });
    win.setBounds(nextBounds);
    // Windows mixed-DPI displays can mis-scale on the first cross-monitor move.
    if (
      process.platform === "win32" &&
      prevDisplay.scaleFactor !== targetDisplay.scaleFactor
    ) {
      win.setBounds(nextBounds);
    }
  }

  reloadFlyoutForReconnect(): void {
    if (
      !this.flyout ||
      this.flyout.isDestroyed() ||
      this.flyout.webContents.isDestroyed()
    ) {
      return;
    }
    const origin = this.getTrustedOrigin();
    if (!origin) return;
    const targetUrl = trayPanelURL(origin, this.getPairUrl());
    const win = this.flyout;
    const wc = win.webContents;
    this.flyoutLoaded = false;
    const sameDoc = isSameDocumentURL(wc.getURL(), targetUrl);
    void win
      .loadURL(targetUrl)
      .then(() => {
        if (sameDoc && !win.isDestroyed() && !wc.isDestroyed()) {
          wc.reloadIgnoringCache();
        }
      })
      .catch((err) => {
        this.onLog?.(`reload tray panel after reconnect failed: ${String(err)}`);
      });
  }

  private ensureFlyout(): BrowserWindow | null {
    if (this.flyout && !this.flyout.isDestroyed()) return this.flyout;
    const origin = this.getTrustedOrigin();
    if (!this.tray || !origin) return null;

    const isMac = process.platform === "darwin";
    const win = new BrowserWindow({
      width: TRAY_PANEL_WIDTH,
      height: TRAY_PANEL_HEIGHT,
      type: isMac ? "panel" : undefined,
      frame: false,
      resizable: false,
      movable: false,
      minimizable: false,
      maximizable: false,
      fullscreenable: false,
      skipTaskbar: true,
      alwaysOnTop: true,
      show: false,
      hasShadow: true,
      roundedCorners: true,
      transparent: isMac,
      backgroundColor: isMac
        ? "#00000000"
        : nativeTheme.shouldUseDarkColors
          ? "#171717"
          : "#ffffff",
      vibrancy: isMac ? "popover" : undefined,
      visualEffectState: isMac ? "followWindow" : undefined,
      webPreferences: {
        preload: this.preloadPath,
        contextIsolation: true,
        nodeIntegration: false,
        sandbox: true,
        webSecurity: true,
        spellcheck: false,
        additionalArguments: this.getAdditionalArguments(),
      },
    });

    if (isMac) {
      win.setAlwaysOnTop(true, "pop-up-menu");
      win.setVisibleOnAllWorkspaces(true, {
        visibleOnFullScreen: true,
        skipTransformProcessType: true,
      });
    } else {
      win.setVisibleOnAllWorkspaces(true, { visibleOnFullScreen: true });
    }

    const wc = win.webContents;
    installTrustedSessionGuards(wc.session, this.getTrustedOrigin);
    const allowExternalWindowOpen = createWindowOpenGuard();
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
        this.onLog?.(
          `blocked tray external window open disposition=${disposition ?? "navigate"} visible=${visible}`,
        );
      }
    };
    wc.setWindowOpenHandler((details) => {
      openExternalGuarded(details.url, details.disposition);
      return { action: "deny" };
    });
    const guardOrigin = (event: Electron.Event, url: string) => {
      if (!isTrustedOriginURL(url, this.getTrustedOrigin())) {
        event.preventDefault();
        openExternalGuarded(url);
      }
    };
    wc.on("will-navigate", guardOrigin);
    wc.on("will-redirect", (event) => {
      if (!event.isMainFrame) return;
      guardOrigin(event, event.url);
    });
    wc.on("before-input-event", (event, input) => {
      if (
        input.type === "keyDown" &&
        input.key === "Escape" &&
        !input.control &&
        !input.meta &&
        !input.alt &&
        !win.isDestroyed() &&
        win.isVisible()
      ) {
        event.preventDefault();
        win.hide();
      }
    });
    wc.on("did-finish-load", () => {
      if (this.flyout !== win) return;
      this.flyoutLoaded = true;
      if (this.pendingFlyoutShow && !win.isDestroyed() && win.isVisible()) {
        const pending = this.pendingFlyoutShow;
        this.pendingFlyoutShow = null;
        wc.send("lever:tray-visibility", {
          visible: true,
          focusComposer: pending.focusComposer,
        });
        if (this.attentionSnapshot) {
          wc.send("lever:tray-snapshot", this.attentionSnapshot);
        }
      }
    });

    win.on("close", (event) => {
      if (this.quitting) return;
      event.preventDefault();
      win.hide();
    });
    win.on("closed", () => {
      if (this.flyout === win) {
        this.flyout = null;
        this.flyoutLoaded = false;
        this.pendingFlyoutShow = null;
      }
    });
    win.on("blur", () => {
      if (!win.isDestroyed() && win.isVisible()) {
        const cursor = screen.getCursorScreenPoint();
        const hitLive =
          this.tray && !this.tray.isDestroyed()
            ? pointInRect(cursor, this.tray.getBounds())
            : false;
        const hitLast = this.lastClickBounds
          ? pointInRect(cursor, this.lastClickBounds)
          : false;
        this.suppressNextTrayClickUntil =
          hitLive || hitLast ? Date.now() + TRAY_CLICK_SUPPRESS_MS : 0;
        win.hide();
      }
    });
    win.on("show", () => {
      const focusComposer = this.flyoutFocusNext;
      this.flyoutFocusNext = false;
      if (!this.flyoutLoaded) {
        this.pendingFlyoutShow = { focusComposer };
        return;
      }
      if (!wc.isDestroyed()) {
        wc.send("lever:tray-visibility", { visible: true, focusComposer });
        if (this.attentionSnapshot) {
          wc.send("lever:tray-snapshot", this.attentionSnapshot);
        }
      }
    });
    win.on("hide", () => {
      this.pendingFlyoutShow = null;
      if (!wc.isDestroyed()) {
        wc.send("lever:tray-visibility", {
          visible: false,
          focusComposer: false,
        });
      }
    });

    this.flyoutLoaded = false;
    void win.loadURL(trayPanelURL(origin, this.getPairUrl())).catch((err) => {
      this.onLog?.(`load tray panel failed: ${String(err)}`);
    });
    this.flyout = win;
    return win;
  }

  private showPanel(focusComposer: boolean, clickedBounds?: Rectangle): void {
    if (this.quitting) return;
    if (!this.tray || this.tray.isDestroyed()) {
      this.showMainWindow();
      return;
    }
    this.flyoutFocusNext = focusComposer;
    const win = this.ensureFlyout();
    if (!win) return;
    this.positionFlyout(win, clickedBounds);
    const reveal = () => {
      if (this.quitting || this.flyout !== win || win.isDestroyed()) return;
      const wasVisible = win.isVisible();
      this.positionFlyout(win, clickedBounds);
      win.show();
      win.focus();
      if (!win.webContents.isDestroyed()) {
        win.webContents.send("lever:tray-state", this.state());
        if (wasVisible && this.attentionSnapshot) {
          win.webContents.send("lever:tray-snapshot", this.attentionSnapshot);
        }
      }
    };
    this.cancelPendingFlyoutReveal?.();
    if (this.flyoutLoaded) {
      reveal();
      return;
    }
    let settled = false;
    const cancelReveal = () => {
      if (settled) return;
      settled = true;
      clearTimeout(fallbackTimer);
      win.off("ready-to-show", finishReveal);
      if (this.cancelPendingFlyoutReveal === cancelReveal) {
        this.cancelPendingFlyoutReveal = null;
      }
    };
    const finishReveal = () => {
      if (settled) return;
      cancelReveal();
      reveal();
    };
    const fallbackTimer = setTimeout(finishReveal, 450);
    this.cancelPendingFlyoutReveal = cancelReveal;
    win.once("ready-to-show", finishReveal);
  }

  private showContextMenu(): void {
    if (!this.tray || this.tray.isDestroyed()) return;
    if (this.flyout && !this.flyout.isDestroyed() && this.flyout.isVisible()) {
      this.flyout.hide();
    }
    const locale = this.getLocale();
    const text = nativeText(locale, process.platform);
    const keepAwakeMode = this.summary.keepAwakeMode || "remote_ac";
    const statusLabel = formatTrayStatusLine(this.summary, isChinese(locale));

    const items: MenuItemConstructorOptions[] = [
      { label: statusLabel, enabled: false },
      { type: "separator" },
      {
        label: text.trayOpenLever,
        click: () => this.showMainWindow(),
      },
      {
        label: text.trayQuickPanel,
        accelerator: this.shortcutRegistered || undefined,
        click: () => this.showPanel(true),
      },
      { type: "separator" },
      {
        label: text.trayKeepAwake,
        submenu: [
          {
            label: text.trayKeepAwakeOff,
            type: "radio",
            checked: keepAwakeMode === "off",
            click: () => this.setKeepAwakeMode("off"),
          },
          {
            label: text.trayKeepAwakeActive,
            type: "radio",
            checked: keepAwakeMode === "active",
            click: () => this.setKeepAwakeMode("active"),
          },
          {
            label: text.trayKeepAwakeRemoteAC,
            type: "radio",
            checked: keepAwakeMode === "remote_ac",
            click: () => this.setKeepAwakeMode("remote_ac"),
          },
          {
            label: text.trayKeepAwakeAlways,
            type: "radio",
            checked: keepAwakeMode === "always",
            click: () => this.setKeepAwakeMode("always"),
          },
        ],
      },
    ];

    if (this.summary.updateStatus === "ready" && this.summary.updateVersion) {
      items.push({
        label: formatLabel(text.trayRestartToUpdate, this.summary.updateVersion),
        click: () =>
          this.openTarget({ kind: "settings", section: "updates" }),
      });
    } else if (
      this.summary.updateStatus === "available" &&
      this.summary.updateVersion
    ) {
      items.push({
        label: formatLabel(text.trayUpdateAvailable, this.summary.updateVersion),
        click: () =>
          this.openTarget({ kind: "settings", section: "updates" }),
      });
    } else if (this.onCheckForUpdates) {
      items.push({
        label: text.checkForUpdates,
        click: () => {
          this.showMainWindow();
          this.onCheckForUpdates?.();
        },
      });
    }

    items.push(
      {
        label: text.traySettings,
        click: () => this.openTarget({ kind: "settings", section: "general" }),
      },
      { type: "separator" },
      {
        label: text.trayQuit,
        click: () => this.quit(),
      },
    );

    this.tray.popUpContextMenu(Menu.buildFromTemplate(items));
  }

  private emitState(): void {
    const snapshot = this.state();
    if (
      this.mainWindow &&
      !this.mainWindow.isDestroyed() &&
      !this.mainWindow.webContents.isDestroyed()
    ) {
      this.mainWindow.webContents.send("lever:tray-state", snapshot);
    }
    if (
      this.flyout &&
      !this.flyout.isDestroyed() &&
      this.flyout.isVisible() &&
      !this.flyout.webContents.isDestroyed()
    ) {
      this.flyout.webContents.send("lever:tray-state", snapshot);
    }
  }

  getSnapshot(): TrayAttentionSnapshot | null {
    return this.attentionSnapshot;
  }

  publishSnapshot(snapshot: TrayAttentionSnapshot): void {
    if (!snapshot || typeof snapshot !== "object" || !snapshot.counts) return;
    this.attentionSnapshot = snapshot;
    const prevPending = this.summary.pendingCount;
    const prevRunning = this.summary.runningCount;
    const prevOffline = this.summary.offlineHostCount ?? 0;
    this.summary = {
      ...this.summary,
      pendingCount: Math.max(0, Number(snapshot.counts.totalPending) || 0),
      runningCount: Math.max(0, Number(snapshot.counts.runningCount) || 0),
      offlineHostCount: Math.max(0, Number(snapshot.counts.offlineHostCount) || 0),
    };
    if (
      this.summary.pendingCount !== prevPending ||
      this.summary.runningCount !== prevRunning ||
      (this.summary.offlineHostCount ?? 0) !== prevOffline
    ) {
      this.syncNativeTray();
      this.emitState();
    }
    if (
      this.flyout &&
      !this.flyout.isDestroyed() &&
      this.flyout.isVisible() &&
      !this.flyout.webContents.isDestroyed()
    ) {
      this.flyout.webContents.send("lever:tray-snapshot", snapshot);
    }
  }

  // ---- IPC methods ----

  state(): TrayState {
    return {
      supported: trayPlatformSupported(),
      platform: process.platform === "win32" ? "windows" : process.platform,
      preferences: { ...this.prefs },
      openAtLogin: this.openAtLogin,
      openAtLoginSupported: this.openAtLoginSupported,
      openAtLoginError: this.openAtLoginError || undefined,
      keepAwake: Boolean(this.summary.keepAwakeActive),
      globalShortcutError: this.shortcutError || undefined,
      summary: { ...this.summary },
    };
  }

  setPreferences(input: TrayPreferences): TrayState {
    if (!trayPlatformSupported()) return this.state();
    validateGlobalShortcut(input.globalShortcut);
    const next = normalizeTrayPreferences(input);
    saveTrayPreferences(this.dataDir, next);

    const prev = this.prefs;
    this.prefs = next;

    if (prev.enabled !== next.enabled) {
      if (next.enabled) {
        this.installTrayItem();
      } else {
        this.removeTrayItem();
        if (!this.isMainWindowVisible()) {
          this.showMainWindow();
        }
      }
    }
    if (prev.statusTextMode !== next.statusTextMode) {
      this.updateTrayConfigFn?.({ mode: next.statusTextMode });
    }
    if (prev.globalShortcut !== next.globalShortcut || (!next.globalShortcut && this.shortcutError)) {
      this.applyGlobalShortcut(next.globalShortcut);
    }
    this.syncDockPolicy(this.isMainWindowVisible());
    this.syncNativeTray();
    this.emitState();
    return this.state();
  }

  setOpenAtLogin(enabled: boolean): TrayState {
    if (!trayPlatformSupported()) return this.state();
    const want = Boolean(enabled);
    try {
      if (process.platform === "win32") {
        app.setLoginItemSettings({
          openAtLogin: want,
          args: LOGIN_ITEM_ARGS,
        });
      } else {
        app.setLoginItemSettings({
          openAtLogin: want,
          openAsHidden: want,
        });
      }
      this.openAtLoginError = "";
      if (this.openAtLoginSupported) {
        const settings = readLoginItemSettings();
        this.openAtLogin = settings.openAtLogin;
        const status = (settings as { status?: string }).status;
        if (want && status === "requires-approval") {
          this.openAtLoginError = nativeText(
            this.getLocale(),
            process.platform,
          ).loginRequiresApproval;
        }
      } else {
        this.openAtLogin = want;
      }
    } catch (err) {
      this.openAtLoginError = err instanceof Error ? err.message : String(err);
      if (this.openAtLoginSupported) {
        try {
          this.openAtLogin = readLoginItemSettings().openAtLogin;
        } catch {
          // Keep existing state.
        }
      }
      this.emitState();
      throw err;
    }
    this.emitState();
    return this.state();
  }

  setKeepAwakeMode(mode: "off" | "active" | "remote_ac" | "always"): TrayState {
    if (this.quitting) {
      throw new Error("application is quitting");
    }
    this.summary = {
      ...this.summary,
      keepAwakeMode: mode,
      keepAwakeActive:
        mode === "always"
          ? true
          : mode === "off"
            ? false
            : this.summary.keepAwakeActive,
    };
    this.updateTrayConfigFn?.({ keepAwakeMode: mode });
    this.emitState();
    return this.state();
  }

  setKeepAwake(enabled: boolean): TrayState {
    const mode = enabled ? "always" : "active";
    return this.setKeepAwakeMode(mode);
  }

  setDesktopNotifications(enabled: boolean): void {
    this.desktopNotifications = Boolean(enabled);
  }

  togglePanel(clickedBounds?: Rectangle): void {
    if (this.flyout && !this.flyout.isDestroyed() && this.flyout.isVisible()) {
      this.flyout.hide();
      return;
    }
    if (Date.now() < this.suppressNextTrayClickUntil) {
      this.suppressNextTrayClickUntil = 0;
      return;
    }
    this.suppressNextTrayClickUntil = 0;
    this.showPanel(false, clickedBounds);
  }

  hidePanel(): void {
    if (this.flyout && !this.flyout.isDestroyed() && this.flyout.isVisible()) {
      this.flyout.hide();
    }
  }

  showMainWindow(onShown?: () => void): void {
    if (this.flyout && !this.flyout.isDestroyed() && this.flyout.isVisible()) {
      this.flyout.hide();
    }
    const reveal = () => {
      this.applyDevDockIcon();
      let created = false;
      if (
        (!this.mainWindow || this.mainWindow.isDestroyed()) &&
        this.ensureMainWindow
      ) {
        this.mainWindow = this.ensureMainWindow();
        created = true;
      }
      const win = this.mainWindow;
      if (!win || win.isDestroyed()) return;
      const focusNow = () => {
        if (win.isDestroyed()) return;
        if (win.isMinimized()) win.restore();
        if (!win.isVisible()) win.show();
        app.focus({ steal: true });
        win.focus();
        onShown?.();
      };
      if (created && !this.mainWindowReady) {
        win.once("ready-to-show", focusNow);
        return;
      }
      focusNow();
    };
    if (process.platform === "darwin" && app.dock) {
      void app.dock.show().then(reveal, reveal);
    } else {
      reveal();
    }
  }

  openTarget(target: NotificationTarget): void {
    this.hidePanel();
    this.notifications.openTarget(target);
  }

  quit(): void {
    this.quitting = true;
    app.quit();
  }
}
