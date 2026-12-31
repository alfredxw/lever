import {
  app,
  BrowserWindow,
  dialog,
  nativeImage,
  powerMonitor,
  session,
  type WebContents,
} from "electron";
import {
  createWriteStream,
  existsSync,
  mkdirSync,
  rmSync,
  statSync,
  watch,
  writeFileSync,
  type WriteStream,
} from "node:fs";
import { join, resolve } from "node:path";
import { isSameDocumentURL, trayPlatformSupported } from "../shared/validation";
import { desktopHost } from "./desktop/host";
import { AuxiliaryWindowManager } from "./auxWindows";
import { BrowserService } from "./browser";
import { DialogsService } from "./dialogs";
import { registerDesktopIpc } from "./ipc";
import {
  isChinese,
  isSupportedLanguagePreference,
  nativeText,
  normalizeLocale,
  resolveLocalePreference,
  type DesktopLanguagePreference,
  type DesktopLocale,
} from "./locale";
import { applyAppMenu, type ViewShortcutHandlers, type ZoomAction } from "./menu";
import { NotificationsService } from "./notifications";
import {
  attachDesktopBackend,
  resolveDataDir,
  resolveSidecarBinary,
  type AttachedBackend,
} from "./sidecar";
import { systemTrayUsesDarkColors, TrayService } from "./tray";
import { UpdatesService } from "./updater";
import {
  installTrustedSessionGuards,
  readJsonFile,
  writeJsonFileAtomic,
} from "./util";
import { applyWindowsCaptionTheme, confirmWindowsUpdate, createMainWindow } from "./window";

interface CliFlags {
  dataDir: string;
  listen: string;
  devOrigin: string;
  sidecar: string;
  freshBackend: boolean;
  reloadOnSighup: boolean;
  background: boolean;
  noSingleInstance: boolean;
}

function normalizeFlagToken(raw: string): string {
  if (raw.startsWith("--") || !raw.startsWith("-") || raw.length <= 2) {
    return raw;
  }
  return `-${raw}`;
}

function parseCliFlags(argv: string[]): CliFlags {
  const flags: CliFlags = {
    dataDir: "",
    listen: "127.0.0.1:4778",
    devOrigin: "",
    sidecar: "",
    freshBackend: false,
    reloadOnSighup: false,
    background: false,
    noSingleInstance: false,
  };
  for (let i = 0; i < argv.length; i++) {
    const arg = normalizeFlagToken(argv[i] ?? "");
    const next = () => argv[++i] ?? "";
    if (arg === "--data-dir") flags.dataDir = next();
    else if (arg.startsWith("--data-dir=")) flags.dataDir = arg.slice(11);
    else if (arg === "--listen") flags.listen = next();
    else if (arg.startsWith("--listen=")) flags.listen = arg.slice(9);
    else if (arg === "--dev-origin") flags.devOrigin = next();
    else if (arg.startsWith("--dev-origin=")) flags.devOrigin = arg.slice(13);
    else if (arg === "--sidecar") flags.sidecar = next();
    else if (arg.startsWith("--sidecar=")) flags.sidecar = arg.slice(10);
    else if (arg === "--fresh-backend") flags.freshBackend = true;
    else if (arg === "--reload-on-sighup") flags.reloadOnSighup = true;
    else if (arg === "--background") flags.background = true;
    else if (arg === "--no-single-instance") flags.noSingleInstance = true;
  }
  return flags;
}

function resolveDevIconPath(): string | undefined {
  if (app.isPackaged) return undefined;
  const candidate = resolve(app.getAppPath(), "build/icon.png");
  return existsSync(candidate) ? candidate : undefined;
}

const DESKTOP_LANGUAGE_FILE = "desktop-language.json";

function loadLanguagePreference(dataDir: string): DesktopLanguagePreference {
  if (!dataDir) return "system";
  const parsed = readJsonFile<{ preference?: string }>(
    join(dataDir, DESKTOP_LANGUAGE_FILE),
  );
  if (parsed?.preference && isSupportedLanguagePreference(parsed.preference)) {
    return parsed.preference;
  }
  return "system";
}

function saveLanguagePreference(
  dataDir: string,
  preference: DesktopLanguagePreference,
): void {
  if (!dataDir) return;
  writeJsonFileAtomic(join(dataDir, DESKTOP_LANGUAGE_FILE), { preference });
}

function detectInitialLocale(): DesktopLocale {
  try {
    const preferred = app.getPreferredSystemLanguages();
    if (Array.isArray(preferred) && preferred[0]) {
      return normalizeLocale(preferred[0]);
    }
  } catch {
    // Fall back to app.getLocale().
  }
  return normalizeLocale(app.getLocale());
}

const flags = parseCliFlags(process.argv.slice(1));
const explicitDataDir =
  flags.dataDir.trim() || (process.env.LEVER_DATA_DIR ?? "").trim();

app.setName("Lever");
if (process.platform === "win32") {
  app.setAppUserModelId("app.lever.desktop");
}
if (explicitDataDir) {
  app.setPath(
    "userData",
    join(resolve(explicitDataDir), "electron-user-data"),
  );
}

const hasInstanceLock = flags.noSingleInstance
  ? true
  : app.requestSingleInstanceLock();
if (!hasInstanceLock) {
  app.quit();
}
let earlySidecarSetup: Promise<{ sidecarBinary: string; dataDir: string }> | null =
  null;
if (hasInstanceLock) {
  // Start resolving the sidecar binary and data directory immediately in
  // parallel with app.whenReady() to overlap Go process launch with Chromium init.
  earlySidecarSetup = (async () => {
    const sidecarBinary = resolveSidecarBinary({
      explicit: flags.sidecar || undefined,
      isPackaged: app.isPackaged,
      resourcesPath: process.resourcesPath,
      appPath: app.getAppPath(),
    });
    const dataDir = await resolveDataDir(
      sidecarBinary,
      explicitDataDir || undefined,
    );
    return { sidecarBinary, dataDir };
  })();
  // Prevent unhandled rejection if app quits before boot() awaits this promise.
  earlySidecarSetup.catch(() => {});
}

let activeLocale: DesktopLocale = "en-US";
let logStream: WriteStream | null = null;
let backend: AttachedBackend | null = null;
let reconnectTimer: ReturnType<typeof setTimeout> | null = null;
let trayService: TrayService | null = null;
let auxWindowsService: AuxiliaryWindowManager | null = null;
let updatesService: UpdatesService | null = null;
let pendingSecondInstance = false;
let appQuitting = false;
let lastSystemResumeNotifyAt = 0;
let unregisterPowerListeners: (() => void) | null = null;
const browserService = new BrowserService();

function extractPairToken(pairUrl: string): string {
  try {
    const hash = new URL(pairUrl).hash.replace(/^#/, "");
    return new URLSearchParams(hash).get("token")?.trim() ?? "";
  } catch {
    return "";
  }
}

function backendAuthHeaders(current: AttachedBackend): Record<string, string> {
  const headers: Record<string, string> = {
    "Content-Type": "application/json",
    "X-Lever-Surface": "desktop",
  };
  const token = extractPairToken(current.pairUrl);
  if (token) {
    headers.Authorization = `Bearer ${token}`;
  }
  return headers;
}

async function prepareUpdateRestart(): Promise<() => Promise<void>> {
  // Bind rollback to the same backend even if the desktop reconnects.
  const current = backend;
  if (!current?.url) throw new Error("Desktop backend is unavailable");
  const base = new URL(current.url).origin;
  const request = async (action: "prepare" | "cancel") => {
    const response = await fetch(`${base}/api/desktop/${action}-restart`, {
      method: "POST",
      headers: backendAuthHeaders(current),
      body: "{}",
      redirect: "error",
    });
    if (!response.ok) {
      const result = (await response.json()) as { error?: string };
      throw new Error(result.error || `HTTP ${response.status}`);
    }
    // A successful status commits the pause. Do not lose rollback ownership
    // if the response body is interrupted after the headers arrive.
    await response.body?.cancel().catch(() => {});
  };
  await request("prepare");
  return () => request("cancel");
}

function notifyBackendSystemResume(trigger: string): void {
  const current = backend;
  if (!current?.url || appQuitting) return;
  const now = Date.now();
  // Coalesce back-to-back resume + unlock-screen events into one backend wake.
  if (now - lastSystemResumeNotifyAt < 3_000) return;
  lastSystemResumeNotifyAt = now;
  const endpoint = `${new URL(current.url).origin}/api/remote`;
  writeLog(`notifying backend of OS ${trigger}`);
  void fetch(endpoint, {
    method: "POST",
    headers: backendAuthHeaders(current),
    body: JSON.stringify({ action: "system_resume" }),
    signal: AbortSignal.timeout(5_000),
  })
    .then((res) => {
      if (!res.ok) {
        writeLog(`backend system_resume (${trigger}) failed: HTTP ${res.status}`);
      }
    })
    .catch((err) => {
      writeLog(`backend system_resume (${trigger}) failed: ${String(err)}`);
    });
}

function writeLog(message: string): void {
  const line = `${new Date().toISOString()} ${message}\n`;
  try {
    logStream?.write(line);
  } catch {
    // Non-fatal.
  }
}

function openDesktopLog(dataDir: string): void {
  if (!dataDir) return;
  try {
    mkdirSync(dataDir, { recursive: true, mode: 0o700 });
    // Keeping desktop.log open lets restart-desktop.{sh,ps1} locate live windows.
    logStream = createWriteStream(join(dataDir, "desktop.log"), {
      flags: "a",
      mode: 0o600,
    });
    logStream.on("error", () => {});
  } catch {
    logStream = null;
  }
}

function listenForWindowsDevQuit(dataDir: string): void {
  // The restart script writes to this file after checking for active runs.
  const request = join(dataDir, `desktop-quit-${process.pid}`);
  const checkRequest = () => {
    try {
      if (statSync(request, { throwIfNoEntry: false })?.size && !appQuitting) {
        app.quit();
      }
    } catch (err) {
      writeLog(`could not read dev quit request: ${err}`);
    }
  };
  try {
    writeFileSync(request, "");
    const watcher = watch(request, { persistent: false }, checkRequest);
    watcher.on("error", (err) => writeLog(`dev quit watcher failed: ${err}`));
    app.once("will-quit", () => {
      watcher.close();
      try {
        rmSync(request, { force: true });
      } catch (err) {
        writeLog(`could not remove dev quit request: ${err}`);
      }
    });
    checkRequest();
  } catch (err) {
    writeLog(`could not listen for dev quit requests: ${err}`);
  }
}

function adjustHostZoom(target: WebContents, action: ZoomAction): void {
  if (target.isDestroyed()) return;
  const current = target.getZoomFactor() || 1;
  const next =
    action === "reset"
      ? 1
      : Math.min(3, Math.max(0.5, Math.round((current + (action === "in" ? 0.1 : -0.1)) * 100) / 100));
  target.setZoomFactor(next);
  if (trayService?.getMainWindow()?.webContents === target) {
    browserService.relayoutForHostZoom();
  }
}

const viewShortcuts: ViewShortcutHandlers = {
  onReload(target, ignoreCache) {
    if (target.isDestroyed()) return;
    if (browserService.reloadWebContents(target, ignoreCache)) return;
    if (ignoreCache) target.reloadIgnoringCache();
    else target.reload();
  },
  onZoom(target, action) {
    if (target.isDestroyed()) return;
    if (browserService.zoomWebContents(target, action)) return;
    adjustHostZoom(target, action);
  },
  onToggleDevTools(target) {
    if (target.isDestroyed()) return;
    if (browserService.toggleDevToolsForWebContents(target)) return;
    if (target.isDevToolsOpened()) target.closeDevTools();
    else target.openDevTools();
  },
};

browserService.configure({
  getLocale: () => activeLocale,
  viewShortcuts,
});

app.on("second-instance", () => {
  if (trayService) {
    trayService.showMainWindow();
  } else {
    pendingSecondInstance = true;
  }
});

app.on("before-quit", (event) => {
  if (event.defaultPrevented) return;
  appQuitting = true;
  trayService?.markQuitting();
});

app.on("will-quit", () => {
  appQuitting = true;
  if (reconnectTimer) {
    clearTimeout(reconnectTimer);
    reconnectTimer = null;
  }
  unregisterPowerListeners?.();
  unregisterPowerListeners = null;
  browserService.reset();
  auxWindowsService?.destroyAll();
  auxWindowsService = null;
  updatesService?.stop();
  trayService?.stop();
  backend?.close();
  backend = null;
  if (logStream) {
    logStream.end();
    logStream = null;
  }
});

app.on("window-all-closed", () => {
  if (
    trayService &&
    !trayService.isQuitting() &&
    trayService.shouldCloseToTray()
  ) {
    return;
  }
  app.quit();
});

app.on("activate", (_event, hasVisibleWindows) => {
  if (appQuitting || trayService?.isQuitting()) return;
  // A note can stay open after its main window has closed.
  if (
    !hasVisibleWindows ||
    (!trayService?.getMainWindow() && auxWindowsService?.hasVisibleWindows())
  ) {
    trayService?.showMainWindow();
  }
});

async function boot(): Promise<void> {
  activeLocale = detectInitialLocale();
  const isDev = !app.isPackaged || Boolean(flags.devOrigin);
  const packaged = app.isPackaged && !flags.devOrigin;
  const appVersion = app.getVersion() || "0.0.0";
  const iconPath = resolveDevIconPath();

  app.setAboutPanelOptions({
    applicationName: "Lever",
    applicationVersion: appVersion,
  });

  if (process.platform === "darwin" && iconPath && app.dock) {
    try {
      app.dock.setIcon(nativeImage.createFromPath(iconPath));
    } catch {
      // Non-fatal dev Dock icon setup.
    }
  }

  let sidecarBinary: string;
  let dataDir: string;
  try {
    const resolved = earlySidecarSetup
      ? await earlySidecarSetup
      : await (async () => {
          const bin = resolveSidecarBinary({
            explicit: flags.sidecar || undefined,
            isPackaged: app.isPackaged,
            resourcesPath: process.resourcesPath,
            appPath: app.getAppPath(),
          });
          return {
            sidecarBinary: bin,
            dataDir: await resolveDataDir(bin, explicitDataDir || undefined),
          };
        })();
    sidecarBinary = resolved.sidecarBinary;
    dataDir = resolved.dataDir;
  } catch (err) {
    const msg = err instanceof Error ? err.message : String(err);
    process.stderr.write(`lever: ${msg}\n`);
    if (!flags.freshBackend) {
      dialog.showErrorBox(
        nativeText(activeLocale, process.platform).startError,
        msg,
      );
    }
    app.exit(1);
    return;
  }

  openDesktopLog(dataDir);
  const systemLocale = detectInitialLocale();
  const savedLanguagePreference = loadLanguagePreference(dataDir);
  activeLocale = resolveLocalePreference(savedLanguagePreference, systemLocale);
  writeLog(
    `desktop starting pid=${process.pid} version=${appVersion} packaged=${packaged} devOrigin=${flags.devOrigin || "-"}`,
  );

  const getTrustedOrigin = (): string => {
    const url = backend?.url;
    if (!url) return "";
    try {
      return new URL(url).origin;
    } catch {
      return "";
    }
  };
  const getPairUrl = (): string => backend?.pairUrl ?? "";

  // Install session guards unconditionally before starting the tray or creating
  // any window so background-tray boots are protected from startup.
  installTrustedSessionGuards(session.defaultSession, getTrustedOrigin);

  const notifications = new NotificationsService();
  const tray = new TrayService(
    dataDir,
    notifications,
    () => activeLocale,
    writeLog,
    iconPath,
  );
  trayService = tray;

  const sharing = desktopHost(sidecarBinary, () => isChinese(activeLocale));
  app.once("will-quit", () => sharing.dispose());
  let reconnectDelayMs = 1_000;
  const scheduleSidecarReconnect = (reason: string) => {
    if (appQuitting || tray.isQuitting() || reconnectTimer) return;
    sharing.disconnect();
    const delay = reconnectDelayMs;
    reconnectDelayMs = Math.min(reconnectDelayMs * 2, 15_000);
    writeLog(`scheduling sidecar reconnect in ${delay}ms (${reason})`);
    reconnectTimer = setTimeout(() => {
      reconnectTimer = null;
      if (appQuitting || tray.isQuitting()) return;
      void attachDesktopBackend({
        binaryPath: sidecarBinary,
        dataDir,
        listen: flags.listen,
        devOrigin: flags.devOrigin,
        freshBackend: false,
        version: appVersion,
        packaged,
        isDev,
        trayMonitor: trayPlatformSupported(),
        trayMode: tray.state().preferences.statusTextMode,
        trayDark: systemTrayUsesDarkColors(),
        trayZh: isChinese(activeLocale),
        onTray: (payload) => tray.onTrayVisual(payload),
        onNotice: (notice) => tray.onMonitorNotice(notice),
        onUnexpectedExit: scheduleSidecarReconnect,
        onLog: writeLog,
      }).then(
        (reattached) => {
          if (appQuitting || tray.isQuitting()) {
            reattached.close();
            return;
          }
          const prevUrl = backend?.url ?? "";
          const prevPairUrl = backend?.pairUrl ?? "";
          backend = reattached;
          sharing.attach(reattached.url, backendAuthHeaders(reattached));
          reconnectDelayMs = 1_000;
          tray.setUpdateTrayConfig((patch) =>
            reattached.updateTrayConfig(patch),
          );
          tray.onTrayVisual(reattached.initialTray);
          if (
            (prevUrl && reattached.url !== prevUrl) ||
            (prevPairUrl && reattached.pairUrl !== prevPairUrl)
          ) {
            writeLog(
              `sidecar endpoint changed (${prevUrl} -> ${reattached.url}); reloading active windows`,
            );
            const win = tray.getMainWindow();
            if (win && !win.isDestroyed() && !win.webContents.isDestroyed()) {
              browserService.reset();
              const wc = win.webContents;
              const sameDoc = isSameDocumentURL(wc.getURL(), reattached.pairUrl);
              void win
                .loadURL(reattached.pairUrl)
                .then(() => {
                  if (sameDoc && !win.isDestroyed() && !wc.isDestroyed()) {
                    wc.reloadIgnoringCache();
                  }
                })
                .catch((err: unknown) => {
                  writeLog(
                    `reload main window after sidecar reconnect failed: ${String(err)}`,
                  );
                });
            }
            tray.reloadFlyoutForReconnect();
            auxWindowsService?.reloadForReconnect();
          }
          writeLog(`sidecar reattached url=${reattached.url}`);
        },
        (err: unknown) => {
          const msg = err instanceof Error ? err.message : String(err);
          writeLog(`sidecar reconnect failed: ${msg}`);
          scheduleSidecarReconnect(msg);
        },
      );
    }, delay);
    reconnectTimer.unref();
  };

  try {
    backend = await attachDesktopBackend({
      binaryPath: sidecarBinary,
      dataDir,
      listen: flags.listen,
      devOrigin: flags.devOrigin,
      freshBackend: flags.freshBackend,
      version: appVersion,
      packaged,
      isDev,
      trayMonitor: trayPlatformSupported(),
      trayMode: tray.initialStatusTextMode(),
      trayDark: systemTrayUsesDarkColors(),
      trayZh: isChinese(activeLocale),
      onTray: (payload) => tray.onTrayVisual(payload),
      onNotice: (notice) => tray.onMonitorNotice(notice),
      onUnexpectedExit: scheduleSidecarReconnect,
      onLog: writeLog,
    });
  } catch (err) {
    const msg = err instanceof Error ? err.message : String(err);
    writeLog(`attach failed: ${msg}`);
    process.stderr.write(`lever: ${msg}\n`);
    if (!flags.freshBackend) {
      dialog.showErrorBox(
        nativeText(activeLocale, process.platform).startError,
        msg,
      );
    }
    app.exit(1);
    return;
  }

  const attached = backend;
  const effectiveVersion = appVersion || attached.version;
  const dialogs = new DialogsService(
    sidecarBinary,
    () => activeLocale,
    () => effectiveVersion,
  );
  const preloadPath = join(__dirname, "../preload/index.cjs");
  const getAdditionalArguments = () => [
    `--lever-locale=${activeLocale}`,
    `--lever-system-locale=${detectInitialLocale()}`,
    `--lever-version=${effectiveVersion}`,
    `--lever-packaged=${packaged ? "1" : "0"}`,
  ];

  let mainWindow: BrowserWindow | null = null;
  const auxWindows = new AuxiliaryWindowManager({
    dataDir: attached.dataDir || dataDir,
    getTrustedOrigin,
    getPairUrl,
    preloadPath,
    iconPath,
    getAdditionalArguments,
    isDev,
    getLocale: () => activeLocale,
    viewShortcuts,
    getAnchorWindow: () => tray.getMainWindow(),
    onVisibilityChange: () => {
      const main = tray.getMainWindow();
      tray.syncDockPolicy(Boolean(main && !main.isDestroyed() && main.isVisible()));
    },
    onKeysChange: (keys) => {
      const main = tray.getMainWindow();
      if (main && !main.isDestroyed() && !main.webContents.isDestroyed()) {
        main.webContents.send("lever:aux-windows-changed", keys);
      }
      for (const win of auxWindows.getWindows()) {
        if (!win.isDestroyed() && !win.webContents.isDestroyed()) {
          win.webContents.send("lever:aux-windows-changed", keys);
        }
      }
    },
    onQuitCancelled: () => {
      appQuitting = false;
      tray.clearQuitting();
    },
    onLog: writeLog,
  });
  auxWindowsService = auxWindows;

  const ensureMainWindow = (): BrowserWindow => {
    if (mainWindow && !mainWindow.isDestroyed()) return mainWindow;
    const win = createMainWindow({
      dataDir: attached.dataDir || dataDir,
      getTrustedOrigin,
      getPairUrl,
      preloadPath,
      iconPath,
      additionalArguments: getAdditionalArguments(),
      isDev,
      getLocale: () => activeLocale,
      viewShortcuts,
      onResetBrowsers: () => browserService.reset(),
      onQuitCancelled: () => {
        appQuitting = false;
        tray.clearQuitting();
      },
      onLog: writeLog,
    });
    mainWindow = win;
    browserService.attachWindow(win);
    tray.attachMainWindow(win);
    // An auxiliary window may veto an app quit before this window finishes
    // closing. Do not ask it to close a second time after that cancellation.
    let closingForQuit = false;
    win.on("close", () => {
      closingForQuit = appQuitting;
    });
    win.on("closed", () => {
      if (mainWindow === win) {
        mainWindow = null;
        browserService.attachWindow(null);
      }
      if (!closingForQuit && !appQuitting && !tray.shouldCloseToTray()) {
        auxWindows.closeAll();
      }
    });
    return win;
  };

  notifications.setWindowHooks(
    () => tray.getMainWindow(),
    (onShown) => tray.showMainWindow(onShown),
  );
  notifications.setRuntimeHooks({
    getLocale: () => activeLocale,
    onLog: writeLog,
    answerRequest: async (requestId, allow, nodeId) => {
      const current = backend;
      if (!current?.url || !requestId) return false;
      const base = new URL(current.url).origin;
      const endpoint = nodeId
        ? `${base}/api/nodes/${encodeURIComponent(nodeId)}/requests/${encodeURIComponent(requestId)}/answer`
        : `${base}/api/requests/${encodeURIComponent(requestId)}/answer`;
      try {
        const res = await fetch(endpoint, {
          method: "POST",
          headers: backendAuthHeaders(current),
          body: JSON.stringify({ allow, answers: {} }),
          signal: AbortSignal.timeout(8_000),
        });
        if (!res.ok) {
          writeLog(`inline notification answer failed: HTTP ${res.status}`);
        }
        return res.ok;
      } catch (err) {
        writeLog(`inline notification answer failed: ${String(err)}`);
        return false;
      }
    },
  });

  const updates = new UpdatesService({
    dataDir: attached.dataDir || dataDir,
    sidecarBinary,
    currentVersion: effectiveVersion,
    isDev,
    getWindows: () => {
      const flyout = tray.getFlyoutWindow();
      return [
        tray.getMainWindow(),
        flyout && !flyout.isDestroyed() && flyout.isVisible() ? flyout : null,
      ];
    },
    showMainWindow: () => tray.showMainWindow(),
    onStateChange: (state) => tray.onUpdateState(state),
    prepareRestart: prepareUpdateRestart,
    confirmWindowsUpdate: (checkBusy) => {
      const main = tray.getMainWindow();
      return confirmWindowsUpdate(
        main ? [main, ...auxWindows.getWindows()] : auxWindows.getWindows(),
        activeLocale,
        checkBusy,
      );
    },
    onBeforeQuitAndInstall: () => {
      appQuitting = true;
      tray.markQuitting();
    },
    onQuitAndInstallFailed: () => {
      appQuitting = false;
      tray.clearQuitting();
    },
    onLog: writeLog,
  });
  updatesService = updates;

  tray.bindRuntime({
    getTrustedOrigin,
    getPairUrl,
    preloadPath,
    getAdditionalArguments,
    initialTray: attached.initialTray,
    ensureMainWindow,
    hasVisibleAuxiliaryWindows: () => auxWindows.hasVisibleWindows(),
    updateTrayConfig: (patch) => backend?.updateTrayConfig(patch),
    onCheckForUpdates: () => updates.requestCheckFromMenu(),
  });

  const refreshMenu = () => {
    applyAppMenu({
      locale: activeLocale,
      onCheckForUpdates: () => updates.requestCheckFromMenu(),
      viewShortcuts,
    });
  };
  refreshMenu();

  registerDesktopIpc({
    getTrustedOrigin,
    isTrustedSender: (sender) => {
      const main = tray.getMainWindow();
      const flyout = tray.getFlyoutWindow();
      return (
        (main !== null && sender === main.webContents) ||
        (flyout !== null && sender === flyout.webContents) ||
        auxWindows.isAuxiliaryWebContents(sender)
      );
    },
    setLanguage: (language) => {
      if (!isSupportedLanguagePreference(language)) {
        throw new Error(`unsupported language: ${language}`);
      }
      saveLanguagePreference(attached.dataDir || dataDir, language);
      const nextLocale = resolveLocalePreference(language, detectInitialLocale());
      if (nextLocale === activeLocale) return;
      activeLocale = nextLocale;
      refreshMenu();
      tray.onLocaleChanged(nextLocale);
    },
    setWindowButtonsTheme: (sender, dark) => {
      const win = BrowserWindow.fromWebContents(sender) ?? tray.getMainWindow();
      if (win) applyWindowsCaptionTheme(win, dark);
    },
    dialogs,
    notifications,
    browser: browserService,
    updates,
    tray,
    auxWindows,
  });

  if (flags.reloadOnSighup && process.platform !== "win32") {
    process.on("SIGHUP", () => {
      const win = tray.getMainWindow();
      if (win && !win.isDestroyed() && !win.webContents.isDestroyed()) {
        writeLog("reloading main window on SIGHUP");
        win.webContents.reloadIgnoringCache();
      }
      const flyout = tray.getFlyoutWindow();
      if (
        flyout &&
        !flyout.isDestroyed() &&
        !flyout.webContents.isDestroyed()
      ) {
        flyout.webContents.reloadIgnoringCache();
      }
      auxWindows.reloadAllIgnoringCache();
    });
  }

  if (appQuitting) return;

  // Create and start loading the main window BEFORE secondary services
  // (tray/updater/menu/remote-desktop WS) so renderer HTML/JS loading overlaps
  // with main-process peripheral initialization.
  const openMainNow =
    pendingSecondInstance || !tray.startInBackground(flags.background);
  if (openMainNow) {
    pendingSecondInstance = false;
    ensureMainWindow();
  }

  tray.start();
  updates.start();
  sharing.attach(attached.url, backendAuthHeaders(attached));

  const onPowerResume = () => notifyBackendSystemResume("resume");
  const onScreenUnlock = () => notifyBackendSystemResume("unlock-screen");
  powerMonitor.on("resume", onPowerResume);
  powerMonitor.on("unlock-screen", onScreenUnlock);
  unregisterPowerListeners = () => {
    powerMonitor.off("resume", onPowerResume);
    powerMonitor.off("unlock-screen", onScreenUnlock);
  };

  if (process.platform === "win32" && !app.isPackaged && flags.devOrigin) {
    listenForWindowsDevQuit(dataDir);
  }
  if (!openMainNow) {
    tray.syncDockPolicy(false);
    writeLog("started in background tray mode");
  }

  if (flags.devOrigin) {
    process.stdout.write(`Lever Desktop: ${attached.url}\n`);
  }
}

if (hasInstanceLock) {
  void app.whenReady().then(boot);
}
