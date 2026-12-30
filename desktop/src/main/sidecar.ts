import { execFile, spawn, type ChildProcess } from "node:child_process";
import { existsSync } from "node:fs";
import { homedir } from "node:os";
import { join, normalize, resolve } from "node:path";
import { createInterface } from "node:readline";
import { promisify } from "node:util";
import type { TrayNotice, TrayStatusSummary } from "../shared/contract";

const execFileAsync = promisify(execFile);

export interface TrayVisualPayload {
  summary: TrayStatusSummary;
  iconPng: string;
  iconLightPng?: string;
  iconDarkPng?: string;
  iconTemplate: boolean;
  title: string;
  tooltip: string;
}

export interface AttachedBackend {
  url: string;
  pairUrl: string;
  version: string;
  dataDir: string;
  initialTray: TrayVisualPayload;
  updateTrayConfig(patch: {
    mode?: string;
    dark?: boolean;
    zh?: boolean;
    keepAwakeMode?: string;
  }): void;
  close(): void;
}

export interface SidecarOptions {
  binaryPath: string;
  dataDir?: string;
  listen: string;
  devOrigin: string;
  freshBackend: boolean;
  version: string;
  packaged: boolean;
  isDev: boolean;
  trayMonitor: boolean;
  trayMode: string;
  trayDark: boolean;
  trayZh: boolean;
  onTray?: (payload: TrayVisualPayload) => void;
  onNotice?: (notice: TrayNotice) => void;
  onMigrationProgress?: (progress: {
    step: number;
    total: number;
    name: string;
  }) => void;
  onUnexpectedExit?: (detail: string) => void;
  onLog?: (line: string) => void;
}

export function resolveSidecarBinary(opts: {
  explicit?: string;
  isPackaged: boolean;
  resourcesPath: string;
  appPath: string;
}): string {
  const exe = process.platform === "win32" ? "lever.exe" : "lever";
  const candidates: string[] = [];
  if (opts.explicit) candidates.push(resolve(opts.explicit));
  if (process.env.LEVER_SIDECAR) candidates.push(resolve(process.env.LEVER_SIDECAR));
  if (opts.isPackaged) {
    candidates.push(join(opts.resourcesPath, "bin", exe));
  } else {
    const repoRoot = resolve(opts.appPath, "..");
    candidates.push(join(repoRoot, "desktop", "resources", "bin", exe));
    candidates.push(join(repoRoot, "bin", "desktop", exe));
    candidates.push(join(repoRoot, "bin", exe));
  }
  for (const candidate of candidates) {
    if (existsSync(candidate)) {
      return candidate;
    }
  }
  throw new Error(
    `Lever Go sidecar binary not found. Checked:\n${candidates.join("\n")}`,
  );
}

function defaultDataDirLocal(): string | null {
  if (process.env.LEVER_DATA_DIR) {
    return normalize(process.env.LEVER_DATA_DIR);
  }
  const home = homedir();
  if (process.platform === "darwin") {
    return home ? join(home, "Library", "Application Support", "Lever") : null;
  }
  if (process.platform === "win32") {
    const appData = process.env.AppData || (home ? join(home, "AppData", "Roaming") : "");
    return appData ? join(appData, "Lever") : null;
  }
  const configHome = process.env.XDG_CONFIG_HOME || (home ? join(home, ".config") : "");
  return configHome ? join(configHome, "Lever") : null;
}

export async function resolveDataDir(
  binaryPath: string,
  explicitDataDir?: string,
): Promise<string> {
  if (explicitDataDir) {
    return normalize(explicitDataDir);
  }
  const local = defaultDataDirLocal();
  if (local) {
    return local;
  }
  const args = ["--print-data-dir"];
  const { stdout } = await execFileAsync(binaryPath, args, {
    timeout: 10_000,
    windowsHide: true,
  });
  return stdout.trim();
}

export async function isDesktopRestartBusy(
  binaryPath: string,
  dataDir: string,
): Promise<boolean> {
  const { stdout } = await execFileAsync(
    binaryPath,
    ["--print-restart-busy", "--data-dir", dataDir],
    { timeout: 10_000, windowsHide: true },
  );
  const result = stdout.trim();
  if (result !== "true" && result !== "false") {
    throw new Error("Could not determine whether tasks are running");
  }
  return result === "true";
}

export async function openPreviewInSystemBrowser(
  binaryPath: string,
  filePath: string,
  fragment: string,
): Promise<void> {
  try {
    await execFileAsync(
      binaryPath,
      ["--open-preview-browser", filePath, "--fragment", fragment],
      { timeout: 15_000, windowsHide: true },
    );
  } catch (err: unknown) {
    const execErr = err as { stderr?: unknown; message?: string };
    const stderr =
      typeof execErr?.stderr === "string" ? execErr.stderr.trim() : "";
    if (stderr) {
      throw new Error(stderr);
    }
    throw err instanceof Error ? err : new Error(String(err));
  }
}

interface RawAttachMessage {
  type?: string;
  url?: string;
  pairUrl?: string;
  version?: string;
  dataDir?: string;
  error?: string;
  summary?: TrayStatusSummary;
  iconPng?: string;
  iconLightPng?: string;
  iconDarkPng?: string;
  iconTemplate?: boolean;
  title?: string;
  tooltip?: string;
  notice?: TrayNotice;
  step?: number;
  total?: number;
  name?: string;
}

export function attachDesktopBackend(
  opts: SidecarOptions,
): Promise<AttachedBackend> {
  const args = [
    "--desktop-attach",
    "--listen",
    opts.listen,
    "--dev-origin",
    opts.devOrigin,
    "--tray-mode",
    opts.trayMode,
  ];
  if (opts.dataDir) args.push("--data-dir", opts.dataDir);
  if (opts.version) args.push("--desktop-version", opts.version);
  if (opts.packaged) args.push("--packaged");
  if (opts.isDev) args.push("--dev");
  if (opts.freshBackend) args.push("--fresh-backend");
  if (opts.trayMonitor) args.push("--tray-monitor");
  if (opts.trayDark) args.push("--tray-dark");
  if (opts.trayZh) args.push("--tray-zh");

  const child: ChildProcess = spawn(opts.binaryPath, args, {
    stdio: ["pipe", "pipe", "pipe"],
    windowsHide: true,
  });

  let closed = false;
  // Pipe errors can arrive asynchronously after the sidecar has reported failure.
  child.stdin?.on("error", (err) => {
    if (!closed) opts.onLog?.(`[sidecar] stdin error: ${err.message}`);
  });
  const close = () => {
    if (closed) return;
    closed = true;
    try {
      if (child.stdin?.writable) child.stdin.end('{"type":"quit"}\n');
    } catch {
      // Pipe already closed.
    }
    const timer = setTimeout(() => {
      if (child.exitCode === null) {
        try {
          child.kill("SIGTERM");
        } catch {
          // Ignore already exited child.
        }
      }
    }, 1500);
    timer.unref();
  };

  const stderrChunks: string[] = [];
  if (child.stderr) {
    const errLines = createInterface({ input: child.stderr });
    errLines.on("line", (line) => {
      if (stderrChunks.length < 32) stderrChunks.push(line);
      opts.onLog?.(`[sidecar] ${line}`);
    });
  }

  return new Promise<AttachedBackend>((resolveReady, rejectReady) => {
    let settled = false;
    let startupTimer: ReturnType<typeof setTimeout> | null = null;
    const resetStartupTimer = () => {
      if (startupTimer) clearTimeout(startupTimer);
      startupTimer = setTimeout(() => {
        if (!settled) {
          settled = true;
          close();
          rejectReady(new Error("Timed out waiting for Lever backend to attach"));
        }
      }, 55_000);
    };
    const clearStartupTimer = () => {
      if (startupTimer) {
        clearTimeout(startupTimer);
        startupTimer = null;
      }
    };
    resetStartupTimer();

    const fail = (err: Error) => {
      if (!settled) {
        settled = true;
        clearStartupTimer();
        close();
        rejectReady(err);
      }
    };

    child.on("error", (err) => {
      if (!settled) {
        fail(err);
      } else if (!closed) {
        opts.onLog?.(`[sidecar] process error: ${err.message}`);
      }
    });
    child.on("exit", (code, signal) => {
      const detail =
        stderrChunks.join("\n").trim() ||
        `Lever sidecar exited prematurely (code=${code ?? "null"}, signal=${signal ?? "null"})`;
      if (!settled) {
        fail(new Error(detail));
      } else if (!closed) {
        closed = true;
        opts.onLog?.(`[sidecar] unexpected exit: ${detail}`);
        opts.onUnexpectedExit?.(detail);
      }
    });

    if (!child.stdout) {
      fail(new Error("Lever sidecar stdout unavailable"));
      return;
    }

    const lines = createInterface({ input: child.stdout });
    lines.on("line", (line) => {
      if (!line.trim()) return;
      let msg: RawAttachMessage;
      try {
        msg = JSON.parse(line) as RawAttachMessage;
      } catch {
        opts.onLog?.(`[sidecar stdout] ${line}`);
        return;
      }
      if (msg.type === "migrating" && !settled) {
        resetStartupTimer();
        const step = msg.step ?? 1;
        const total = msg.total ?? step;
        const name = msg.name ?? "";
        opts.onLog?.(
          `[sidecar] upgrading database (${step}/${total})${name ? `: ${name}` : ""}`,
        );
        opts.onMigrationProgress?.({ step, total, name });
        return;
      }
      if (msg.type === "error") {
        fail(new Error(msg.error || "Failed to attach Lever backend"));
        return;
      }
      if (msg.type === "ready" && !settled) {
        settled = true;
        clearStartupTimer();
        const initialTray: TrayVisualPayload = {
          summary: msg.summary ?? {
            pendingCount: 0,
            runningCount: 0,
            unreadCount: 0,
            lowestQuotaPercent: -1,
            todayCostUsd: 0,
            todayTokens: 0,
          },
          iconPng: msg.iconPng ?? "",
          iconLightPng: msg.iconLightPng || undefined,
          iconDarkPng: msg.iconDarkPng || undefined,
          iconTemplate: Boolean(msg.iconTemplate),
          title: msg.title ?? "",
          tooltip: msg.tooltip ?? "Lever",
        };
        resolveReady({
          url: msg.url ?? `http://${opts.listen}`,
          pairUrl: msg.pairUrl ?? msg.url ?? `http://${opts.listen}`,
          version: msg.version ?? "",
          dataDir: msg.dataDir ?? opts.dataDir ?? "",
          initialTray,
          updateTrayConfig(patch) {
            if (closed || !child.stdin?.writable) return;
            try {
              child.stdin.write(
                `${JSON.stringify({ type: "config", ...patch })}\n`,
              );
            } catch {
              // Ignore broken pipe during shutdown.
            }
          },
          close,
        });
        return;
      }
      if (msg.type === "tray" && msg.summary) {
        opts.onTray?.({
          summary: msg.summary,
          iconPng: msg.iconPng ?? "",
          iconLightPng: msg.iconLightPng || undefined,
          iconDarkPng: msg.iconDarkPng || undefined,
          iconTemplate: Boolean(msg.iconTemplate),
          title: msg.title ?? "",
          tooltip: msg.tooltip ?? "Lever",
        });
        return;
      }
      if (msg.type === "notice" && msg.notice) {
        opts.onNotice?.(msg.notice);
      }
    });
  });
}
