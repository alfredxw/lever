import {
  app,
  autoUpdater as nativeUpdater,
  powerMonitor,
  type BrowserWindow,
} from "electron";
import {
  autoUpdater,
  CancellationToken,
  type ProgressInfo,
  type UpdateInfo,
} from "electron-updater";
import { mkdtemp, rmdir } from "node:fs/promises";
import { dirname, join } from "node:path";
import type { UpdatePreferences, UpdateState } from "../shared/contract";
import { formatReleaseNotes, macAppBundlePath } from "../shared/validation";
import { isDesktopRestartBusy } from "./sidecar";
import type { WindowsUpdateConsent } from "./window";
import { readJsonFile, writeJsonFileAtomic } from "./util";

const UPDATE_STATE_FILE = "updater.json";
const FIRST_CHECK_DELAY_MS = 10_000;
const CHECK_INTERVAL_MS = 24 * 60 * 60 * 1000;
const RETRY_INTERVAL_MS = 60 * 60 * 1000;
const PROGRESS_THROTTLE_MS = 100;
const PREPARATION_WARNING_MS = 60_000;

interface PersistedUpdateState {
  automaticChecks?: boolean;
  automaticDownloads?: boolean;
  prereleases?: boolean;
  skippedVersion?: string;
  lastCheckedAt?: string;
}

function resolveInstallParentDir(): string | null {
  const exe = process.execPath;
  if (process.platform === "darwin") {
    if (exe.includes("/AppTranslocation/")) return null;
    const bundlePath = macAppBundlePath(exe);
    return bundlePath ? dirname(bundlePath) : null;
  }
  if (process.platform === "win32") {
    return dirname(exe);
  }
  return null;
}

async function isInstallDirWritable(): Promise<boolean> {
  const dir = resolveInstallParentDir();
  if (!dir) return false;
  try {
    const probe = await mkdtemp(join(dir, ".lever-update-probe-"));
    await rmdir(probe);
    return true;
  } catch {
    return false;
  }
}

export class UpdatesService {
  private prefs: UpdatePreferences = {
    automaticChecks: true,
    automaticDownloads: false,
    prereleases: false,
  };
  private skippedVersion = "";
  private lastCheckedAt = "";
  private lastFailedAt = 0;

  private status = "idle";
  private version = "";
  private notes = "";
  private publishedAt = "";
  private downloaded = 0;
  private total = 0;
  private errorText = "";

  private supported: boolean;
  private disabledReason: string | undefined;
  private writabilityChecked = false;
  private stopped = false;
  private openPending = false;
  private checkInFlight = false;
  private restartPending = false;
  private preparationTimer: ReturnType<typeof setTimeout> | null = null;
  private cancelToken: CancellationToken | null = null;
  private timer: ReturnType<typeof setTimeout> | null = null;
  private lastProgressEmit = 0;
  private listenersWired = false;
  private resumeHandler: (() => void) | null = null;

  constructor(
    private readonly opts: {
      dataDir: string;
      sidecarBinary: string;
      currentVersion: string;
      isDev: boolean;
      getWindows: () => Array<BrowserWindow | null>;
      showMainWindow: () => void;
      onStateChange?: (state: UpdateState) => void;
      prepareRestart: () => Promise<() => Promise<void>>;
      confirmWindowsUpdate?: (
        checkBusy: () => Promise<void>,
      ) => Promise<"clean" | "cancel" | WindowsUpdateConsent>;
      onBeforeQuitAndInstall?: () => void;
      onQuitAndInstallFailed?: () => void;
      onLog?: (msg: string) => void;
    },
  ) {
    if (opts.isDev || !app.isPackaged) {
      this.supported = false;
      this.disabledReason = "dev";
      this.writabilityChecked = true;
    } else {
      this.supported =
        process.platform === "darwin" || process.platform === "win32";
      this.disabledReason = this.supported ? undefined : "unsupported";
      this.writabilityChecked = !this.supported;
    }
    this.loadPersisted();
  }

  private loadPersisted(): void {
    if (!this.opts.dataDir) return;
    const parsed = readJsonFile<PersistedUpdateState>(
      join(this.opts.dataDir, UPDATE_STATE_FILE),
    );
    if (!parsed) return;
    this.prefs = {
      automaticChecks:
        typeof parsed.automaticChecks === "boolean"
          ? parsed.automaticChecks
          : true,
      automaticDownloads: Boolean(parsed.automaticDownloads),
      prereleases: Boolean(parsed.prereleases),
    };
    this.skippedVersion =
      typeof parsed.skippedVersion === "string" ? parsed.skippedVersion : "";
    this.lastCheckedAt =
      typeof parsed.lastCheckedAt === "string" ? parsed.lastCheckedAt : "";
  }

  private savePersisted(): void {
    if (!this.opts.dataDir) return;
    try {
      writeJsonFileAtomic(join(this.opts.dataDir, UPDATE_STATE_FILE), {
        automaticChecks: this.prefs.automaticChecks,
        automaticDownloads: this.prefs.automaticDownloads,
        prereleases: this.prefs.prereleases,
        skippedVersion: this.skippedVersion || undefined,
        lastCheckedAt: this.lastCheckedAt || undefined,
      } satisfies PersistedUpdateState);
    } catch {
      // Non-fatal persistence failure.
    }
  }

  private applyUpdaterConfig(): void {
    autoUpdater.autoDownload = false;
    // On macOS, letting Squirrel.Mac stage/verify during downloadUpdate avoids
    // deferring a ~150MB unzip + codesign check until the user clicks Restart.
    autoUpdater.autoInstallOnAppQuit = process.platform === "darwin";
    autoUpdater.allowPrerelease = this.prefs.prereleases;
  }

  // Squirrel does not identify individual attempts. Until it settles, never
  // start another download whose native events could be confused with this one.
  private finishPreparation(error?: string): void {
    if (this.status !== "preparing") return;
    if (this.preparationTimer) clearTimeout(this.preparationTimer);
    this.preparationTimer = null;
    this.status = error ? "error" : "ready";
    this.errorText = error ?? "";
    this.emitState();
  }

  private get updateLocked(): boolean {
    return (
      this.restartPending ||
      ["downloading", "preparing", "ready", "installing"].includes(this.status)
    );
  }

  private wireListeners(): void {
    if (this.listenersWired) return;
    this.listenersWired = true;

    autoUpdater.on("download-progress", (progress: ProgressInfo) => {
      if (this.status !== "downloading") return;
      this.downloaded = Math.round(progress.transferred || 0);
      this.total = Math.round(progress.total || 0);
      const now = Date.now();
      if (
        now - this.lastProgressEmit >= PROGRESS_THROTTLE_MS ||
        (this.total > 0 && this.downloaded >= this.total)
      ) {
        this.lastProgressEmit = now;
        this.emitState();
      }
    });

    autoUpdater.on("update-downloaded", (info: UpdateInfo) => {
      if (this.stopped || this.status !== "downloading") return;
      this.cancelToken = null;
      this.status = process.platform === "darwin" ? "preparing" : "ready";
      if (this.status === "preparing") {
        this.preparationTimer = setTimeout(() => {
          // A timeout cannot cancel Squirrel. A late success may enable Restart,
          // but must never trigger an install on its own.
          this.errorText = "update_preparation_slow";
          this.emitState();
        }, PREPARATION_WARNING_MS);
        this.preparationTimer.unref();
      }
      this.version = info.version || this.version;
      this.notes = formatReleaseNotes(info.releaseNotes) || this.notes;
      this.publishedAt = info.releaseDate || this.publishedAt;
      if (this.total > 0) this.downloaded = this.total;
      this.errorText = "";
      this.emitState();
    });

    if (process.platform === "darwin") {
      nativeUpdater.on("update-downloaded", () => this.finishPreparation());
      nativeUpdater.on("update-not-available", () =>
        this.finishPreparation("The downloaded update is unavailable."),
      );
    }

    autoUpdater.on("error", (err: Error) => {
      const msg = err?.message || String(err);
      this.opts.onLog?.(`updater error: ${msg}`);
      if (this.status === "preparing") {
        this.finishPreparation(msg);
      } else if (this.status === "ready") {
        this.status = "error";
        this.errorText = msg;
        this.emitState();
      }
    });
  }

  start(): void {
    if (!this.supported) return;
    this.stopped = false;
    const activate = () => {
      if (this.stopped || !this.supported) return;
      this.applyUpdaterConfig();
      this.wireListeners();
      this.scheduleNext(FIRST_CHECK_DELAY_MS);
      this.resumeHandler = () => {
        this.scheduleFromTimestamps();
      };
      powerMonitor.on("resume", this.resumeHandler);
    };
    if (this.writabilityChecked) {
      activate();
      return;
    }
    // Probe install-dir writability asynchronously so cold startup never
    // blocks the main thread on AV/Gatekeeper filesystem checks.
    void isInstallDirWritable().then((writable) => {
      this.writabilityChecked = true;
      if (this.stopped) return;
      if (!writable) {
        this.supported = false;
        this.disabledReason = "unwritable";
        this.emitState();
        return;
      }
      activate();
    });
  }

  stop(): void {
    this.stopped = true;
    if (this.preparationTimer) clearTimeout(this.preparationTimer);
    this.preparationTimer = null;
    if (this.timer) {
      clearTimeout(this.timer);
      this.timer = null;
    }
    if (this.resumeHandler) {
      powerMonitor.removeListener("resume", this.resumeHandler);
      this.resumeHandler = null;
    }
    if (this.cancelToken) {
      this.cancelToken.cancel();
      this.cancelToken = null;
    }
  }

  private scheduleNext(delayMs: number): void {
    if (this.timer) {
      clearTimeout(this.timer);
      this.timer = null;
    }
    if (!this.supported || !this.prefs.automaticChecks) return;
    const clamped = Math.max(FIRST_CHECK_DELAY_MS, delayMs);
    this.timer = setTimeout(() => {
      this.timer = null;
      void this.runCheck(false);
    }, clamped);
    this.timer.unref();
  }

  private scheduleFromTimestamps(): void {
    if (!this.supported || !this.prefs.automaticChecks) return;
    const now = Date.now();
    if (this.lastFailedAt > 0) {
      this.scheduleNext(this.lastFailedAt + RETRY_INTERVAL_MS - now);
      return;
    }
    if (this.lastCheckedAt) {
      const parsed = Date.parse(this.lastCheckedAt);
      if (Number.isFinite(parsed)) {
        this.scheduleNext(parsed + CHECK_INTERVAL_MS - now);
        return;
      }
    }
    this.scheduleNext(FIRST_CHECK_DELAY_MS);
  }

  private emitState(): void {
    const snap = this.state();
    this.opts.onStateChange?.(snap);
    for (const win of this.opts.getWindows()) {
      if (win && !win.isDestroyed() && !win.webContents.isDestroyed()) {
        win.webContents.send("lever:update-state", snap);
      }
    }
  }

  requestCheckFromMenu(): void {
    this.openPending = true;
    this.opts.showMainWindow();
    for (const win of this.opts.getWindows()) {
      if (win && !win.isDestroyed() && !win.webContents.isDestroyed()) {
        win.webContents.send("lever:open-updates", {});
      }
    }
    if (this.supported && !this.updateLocked) {
      void this.runCheck(true).catch(() => {});
    }
  }

  takeOpenRequest(): boolean {
    const pending = this.openPending;
    this.openPending = false;
    return pending;
  }

  state(): UpdateState {
    return {
      supported: this.supported,
      disabledReason: this.disabledReason,
      currentVersion: this.opts.currentVersion,
      status: this.status,
      version: this.version || undefined,
      notes: this.notes || undefined,
      publishedAt: this.publishedAt || undefined,
      downloaded: this.downloaded || undefined,
      total: this.total || undefined,
      error: this.errorText || undefined,
      lastCheckedAt: this.lastCheckedAt || undefined,
      automaticChecks: this.prefs.automaticChecks,
      automaticDownloads: this.prefs.automaticDownloads,
      prereleases: this.prefs.prereleases,
      skippedVersion: this.skippedVersion || undefined,
    };
  }

  async check(): Promise<UpdateState> {
    if (!this.supported) return this.state();
    return this.runCheck(true);
  }

  private async runCheck(userInitiated: boolean): Promise<UpdateState> {
    if (!this.supported) return this.state();
    if (this.checkInFlight || this.updateLocked) {
      return this.state();
    }
    this.applyUpdaterConfig();
    this.wireListeners();
    this.checkInFlight = true;
    if (userInitiated) {
      this.status = "checking";
      this.errorText = "";
      this.emitState();
    }

    try {
      const result = await autoUpdater.checkForUpdates();
      this.lastCheckedAt = new Date().toISOString();
      this.lastFailedAt = 0;
      this.savePersisted();

      const info = result?.updateInfo;
      const isNewer = Boolean(
        info?.version &&
        info.version !== this.opts.currentVersion &&
        result?.isUpdateAvailable !== false,
      );

      if (isNewer && info) {
        if (!userInitiated && this.skippedVersion === info.version) {
          if (this.status === "available" && this.version === info.version) {
            this.status = "idle";
            this.version = "";
            this.notes = "";
            this.publishedAt = "";
            this.emitState();
          }
        } else {
          if (userInitiated && this.skippedVersion === info.version) {
            this.skippedVersion = "";
            this.savePersisted();
          }
          this.status = "available";
          this.version = info.version;
          this.notes = formatReleaseNotes(info.releaseNotes);
          this.publishedAt = info.releaseDate || "";
          this.downloaded = 0;
          this.total = 0;
          this.errorText = "";
          this.emitState();
          if (this.prefs.automaticDownloads && !userInitiated) {
            void this.download(false).catch(() => {});
          }
          this.scheduleNext(CHECK_INTERVAL_MS);
          return this.state();
        }
      } else if (userInitiated) {
        this.status = "up-to-date";
        this.version = "";
        this.notes = "";
        this.publishedAt = "";
        this.errorText = "";
        this.emitState();
      } else {
        // Keep background checks silent unless clearing a stale available notice.
        this.emitState();
      }
      this.scheduleNext(CHECK_INTERVAL_MS);
      return this.state();
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      this.lastFailedAt = Date.now();
      this.scheduleNext(RETRY_INTERVAL_MS);
      if (userInitiated) {
        this.status = "error";
        this.errorText = msg;
        this.emitState();
        throw err;
      }
      this.opts.onLog?.(`background update check failed: ${msg}`);
      return this.state();
    } finally {
      this.checkInFlight = false;
    }
  }

  async download(userInitiated = true): Promise<void> {
    if (!this.supported) {
      throw new Error("Updates are unavailable in development builds");
    }
    if (this.updateLocked) {
      return;
    }
    if (
      (this.status !== "available" && this.status !== "error") ||
      !this.version
    ) {
      throw new Error("No update available to download");
    }
    this.wireListeners();
    const token = new CancellationToken();
    this.cancelToken = token;
    this.status = "downloading";
    this.downloaded = 0;
    this.total = 0;
    this.errorText = "";
    this.lastProgressEmit = 0;
    this.emitState();

    try {
      await autoUpdater.downloadUpdate(token);
      if (this.cancelToken === token) {
        this.cancelToken = null;
      }
    } catch (err) {
      // The downloaded event transfers ownership to native preparation.
      // Its error event can also reject this original download promise.
      if (this.cancelToken !== token) return;
      this.cancelToken = null;
      const msg = err instanceof Error ? err.message : String(err);
      if (userInitiated) {
        this.status = "error";
        this.errorText = msg;
        this.emitState();
        throw err;
      }
      this.opts.onLog?.(`background update download failed: ${msg}`);
      this.status = this.version ? "available" : "idle";
      this.downloaded = 0;
      this.total = 0;
      this.errorText = "";
      this.emitState();
    }
  }

  cancelDownload(): UpdateState {
    if (this.cancelToken) {
      this.cancelToken.cancel();
      this.cancelToken = null;
      this.status = this.version ? "available" : "idle";
      this.downloaded = 0;
      this.total = 0;
      this.errorText = "";
      this.emitState();
    }
    return this.state();
  }

  skipVersion(version: string): UpdateState {
    const trimmed = (version ?? "").trim();
    if (!trimmed) return this.state();
    this.skippedVersion = trimmed;
    if (this.version === trimmed && this.status === "available") {
      this.status = "idle";
      this.version = "";
      this.notes = "";
      this.publishedAt = "";
    }
    this.savePersisted();
    this.emitState();
    return this.state();
  }

  setPreferences(prefs: UpdatePreferences): UpdateState {
    const prevPrereleases = this.prefs.prereleases;
    this.prefs = {
      automaticChecks: Boolean(prefs.automaticChecks),
      automaticDownloads: Boolean(prefs.automaticDownloads),
      prereleases: Boolean(prefs.prereleases),
    };
    this.savePersisted();
    if (this.supported) {
      this.applyUpdaterConfig();
      if (!this.prefs.automaticChecks && this.timer) {
        clearTimeout(this.timer);
        this.timer = null;
      } else if (this.prefs.automaticChecks && !this.timer) {
        this.scheduleFromTimestamps();
      }
      if (prevPrereleases !== this.prefs.prereleases && !this.updateLocked) {
        this.status = "idle";
        this.version = "";
        this.notes = "";
        this.publishedAt = "";
        this.downloaded = 0;
        this.total = 0;
        this.errorText = "";
      }
    }
    this.emitState();
    return this.state();
  }

  // quitAndInstall returns void, including when it reports a synchronous
  // error event. Only the native quit signal hands ownership to the installer.
  private handOffInstall(approveClose?: () => void): Promise<void> {
    return new Promise((resolve, reject) => {
      const cleanup = () => {
        nativeUpdater.off("before-quit-for-update", committed);
        autoUpdater.off("error", failed);
      };
      const committed = () => {
        cleanup();
        approveClose?.();
        resolve();
      };
      let returned = false;
      const failed = (error: unknown) => {
        cleanup();
        // A rejected Windows spawn can still have a native quit queued
        // for the next tick. Veto only the quit paired with that signal.
        if (process.platform === "win32" && returned) {
          const veto = (event: Electron.Event) => event.preventDefault();
          const cancel = () => {
            app.prependOnceListener("before-quit", veto);
            queueMicrotask(() => app.off("before-quit", veto));
          };
          nativeUpdater.once("before-quit-for-update", cancel);
          setImmediate(() => nativeUpdater.off("before-quit-for-update", cancel));
        }
        reject(error);
      };
      nativeUpdater.once("before-quit-for-update", committed);
      autoUpdater.once("error", failed);
      try {
        this.opts.onBeforeQuitAndInstall?.();
        autoUpdater.quitAndInstall(false, true);
        returned = true;
      } catch (error) {
        failed(error);
      }
    });
  }

  async restartToUpdate(allowSuspend = false): Promise<void> {
    if (this.restartPending || this.status === "installing") return;
    if (!this.supported || this.status !== "ready") {
      throw new Error("No downloaded update is ready to install");
    }
    this.restartPending = true;
    const cancelled = Symbol("cancelled");
    let consent: WindowsUpdateConsent | undefined;
    let rollback: (() => Promise<void>) | undefined;
    try {
      if (allowSuspend) rollback = await this.opts.prepareRestart();
      const checkBusy = async () => {
        if (await isDesktopRestartBusy(this.opts.sidecarBinary, this.opts.dataDir)) {
          throw new Error("desktop_restart_busy");
        }
      };
      if (process.platform === "win32" && this.opts.confirmWindowsUpdate) {
        const decision = await this.opts.confirmWindowsUpdate(checkBusy);
        if (decision === "cancel") throw cancelled;
        if (decision !== "clean") {
          consent = decision;
          // Another device may have started work while a dialog was open.
          if (!allowSuspend) await checkBusy();
        }
      } else {
        await checkBusy();
      }
      // Native errors can invalidate a staged update during the backend call.
      if (this.status !== "ready" || this.stopped) {
        throw new Error(this.errorText || "Update is no longer ready");
      }
      this.status = "installing";
      this.errorText = "";
      this.emitState();
      await this.handOffInstall(consent?.approve);
    } catch (error) {
      // Rollback can involve a slow backend. Restore editing immediately.
      consent?.release();
      consent = undefined;
      if (this.status === "installing") this.opts.onQuitAndInstallFailed?.();
      if (rollback) {
        try {
          await rollback();
        } catch (recoveryError) {
          this.opts.onLog?.(
            `Update failed: ${error}. Task recovery failed: ${recoveryError}`,
          );
          this.status = "error";
          this.errorText = "update_recovery_failed";
          this.emitState();
          return;
        }
      }
      if (error === cancelled) return;
      if (this.status !== "installing") throw error;
      this.status = "error";
      this.errorText = error instanceof Error ? error.message : String(error);
      this.emitState();
      this.opts.onLog?.(`Update installation failed: ${this.errorText}`);
    } finally {
      consent?.release();
      this.restartPending = false;
    }
  }
}
