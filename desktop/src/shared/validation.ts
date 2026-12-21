import {
  BROWSER_IMPORT_SOURCE_IDS,
  DEFAULT_BROWSER_PROFILE_ID,
  type AuxiliaryWindowKind,
  type AuxiliaryWindowRequest,
  type BrowserClearScope,
  type BrowserImportSourceId,
  type TrayPreferences,
  type TrayStatusSummary,
} from "./contract.ts";

export const TRAY_STATUS_MODES = new Set([
  "icon",
  "counts",
  "quota",
  "today",
]);

export function macAppBundlePath(executable: string): string | null {
  const marker = executable.indexOf(".app/Contents/MacOS/");
  return executable.startsWith("/") && marker > 0
    ? executable.slice(0, marker + 4)
    : null;
}

export function parseBrowserURL(raw: string): URL {
  if (!raw || raw.length > 8192) {
    throw new Error("expected an HTTP or HTTPS address without credentials");
  }
  let parsed: URL;
  try {
    parsed = new URL(raw);
  } catch {
    throw new Error("expected an HTTP or HTTPS address without credentials");
  }
  if (
    !parsed.hostname ||
    parsed.username !== "" ||
    parsed.password !== "" ||
    (parsed.protocol !== "http:" && parsed.protocol !== "https:")
  ) {
    throw new Error("expected an HTTP or HTTPS address without credentials");
  }
  return parsed;
}

export function isValidBrowserTab(agent: string, id: string): boolean {
  return (
    agent.length > 0 &&
    agent.length <= 160 &&
    id.startsWith("browser:") &&
    id.length <= 200
  );
}

const BROWSER_PROFILE_ID_RE = /^[^\p{Cc}]+$/u;

export function isValidBrowserProfileId(id: unknown): id is string {
  return (
    typeof id === "string" &&
    id.length > 0 &&
    id.length <= 64 &&
    id === id.trim() &&
    BROWSER_PROFILE_ID_RE.test(id)
  );
}

export function normalizeBrowserProfileId(id: unknown): string {
  if (typeof id !== "string") return DEFAULT_BROWSER_PROFILE_ID;
  const trimmed = id.trim();
  return isValidBrowserProfileId(trimmed)
    ? trimmed
    : DEFAULT_BROWSER_PROFILE_ID;
}

export function isValidBrowserClearScope(
  scope: unknown,
): scope is BrowserClearScope {
  return scope === "cookies" || scope === "cache" || scope === "all";
}

const BROWSER_IMPORT_SOURCE_ID_SET = new Set<string>(BROWSER_IMPORT_SOURCE_IDS);

export function isValidBrowserImportSourceId(
  id: unknown,
): id is BrowserImportSourceId {
  return typeof id === "string" && BROWSER_IMPORT_SOURCE_ID_SET.has(id);
}

export function isTrustedOriginURL(
  rawUrl: string,
  trustedOrigin: string,
): boolean {
  try {
    const parsed = new URL(rawUrl);
    const base = new URL(trustedOrigin);
    return parsed.protocol === base.protocol && parsed.host === base.host;
  } catch {
    return false;
  }
}

export function isSameDocumentURL(
  currentUrl: string,
  targetUrl: string,
): boolean {
  try {
    const cur = new URL(currentUrl);
    const next = new URL(targetUrl);
    return (
      cur.origin === next.origin &&
      cur.pathname === next.pathname &&
      cur.search === next.search
    );
  } catch {
    return false;
  }
}

export function clippedText(value: string, limit: number): string {
  const chars = Array.from(value);
  if (chars.length <= limit) return value;
  return chars.slice(0, limit).join("");
}

export function trayPlatformSupported(
  platform: string = process.platform,
): boolean {
  return platform === "darwin" || platform === "win32";
}

export function defaultTrayPreferences(
  platform: string = process.platform,
): TrayPreferences {
  const supported = trayPlatformSupported(platform);
  return {
    enabled: supported,
    closeToTray: supported,
    hideDockClosed: false,
    statusTextMode: "icon",
    globalShortcut: "",
  };
}

export function normalizeTrayPreferences(
  input: TrayPreferences,
  platform: string = process.platform,
): TrayPreferences {
  const out: TrayPreferences = {
    enabled: Boolean(input.enabled),
    closeToTray: Boolean(input.closeToTray),
    hideDockClosed: Boolean(input.hideDockClosed),
    statusTextMode: TRAY_STATUS_MODES.has(input.statusTextMode)
      ? input.statusTextMode
      : "icon",
    globalShortcut: (input.globalShortcut ?? "").trim(),
  };
  if (!out.enabled) {
    out.closeToTray = false;
    out.hideDockClosed = false;
  }
  if (!out.closeToTray || platform !== "darwin") {
    out.hideDockClosed = false;
  }
  if (platform !== "darwin") {
    out.statusTextMode = "icon";
  }
  return out;
}

export function validateGlobalShortcut(shortcut: string): void {
  const trimmed = (shortcut ?? "").trim();
  if (!trimmed) return;
  const parts = trimmed
    .split("+")
    .map((p) => p.trim())
    .filter(Boolean);
  if (parts.length < 2) {
    throw new Error("global shortcut must include a modifier and key");
  }
}

export function trayPairToken(pairUrl: string): string {
  const marker = "#token=";
  const idx = pairUrl.indexOf(marker);
  if (idx < 0) return "";
  let token = pairUrl.slice(idx + marker.length);
  const amp = token.indexOf("&");
  if (amp >= 0) token = token.slice(0, amp);
  return token.trim();
}

export function trayPanelURL(origin: string, pairUrl: string): string {
  const base = `${origin.replace(/\/+$/, "")}/tray`;
  const token = trayPairToken(pairUrl);
  return token ? `${base}#token=${token}` : base;
}

export const AUXILIARY_WINDOW_KINDS = new Set<AuxiliaryWindowKind>([
  "html",
  "media",
  "note",
]);

export const AUXILIARY_WINDOW_DEFAULTS: Record<
  AuxiliaryWindowKind,
  { width: number; height: number; minWidth: number; minHeight: number }
> = {
  html: { width: 1120, height: 780, minWidth: 440, minHeight: 360 },
  media: { width: 960, height: 720, minWidth: 400, minHeight: 320 },
  note: { width: 820, height: 760, minWidth: 440, minHeight: 420 },
};

const CONTROL_CHAR_RE = /[\u0000-\u001f\u007f]/;
const CONTROL_CHAR_GLOBAL_RE = /[\u0000-\u001f\u007f]+/g;

export interface NormalizedAuxiliaryWindowRequest {
  kind: AuxiliaryWindowKind;
  key: string;
  title: string;
  path: string;
  width?: number;
  height?: number;
  alwaysOnTop: boolean;
}

export function validateAuxiliaryWindowRequest(
  raw: unknown,
): NormalizedAuxiliaryWindowRequest {
  if (!raw || typeof raw !== "object") {
    throw new Error("expected auxiliary window request");
  }
  const input = raw as Partial<AuxiliaryWindowRequest>;
  if (
    typeof input.kind !== "string" ||
    !AUXILIARY_WINDOW_KINDS.has(input.kind as AuxiliaryWindowKind)
  ) {
    throw new Error(`unsupported auxiliary window kind: ${String(input.kind)}`);
  }
  const kind = input.kind as AuxiliaryWindowKind;
  const key = typeof input.key === "string" ? input.key.trim() : "";
  if (!key || key.length > 512 || CONTROL_CHAR_RE.test(key)) {
    throw new Error("invalid auxiliary window key");
  }
  const path = typeof input.path === "string" ? input.path.trim() : "";
  if (
    !path ||
    path.length > 8192 ||
    !path.startsWith("/popout/") ||
    path.startsWith("//") ||
    path.includes("\\") ||
    CONTROL_CHAR_RE.test(path)
  ) {
    throw new Error("invalid auxiliary window path");
  }
  let parsed: URL;
  try {
    parsed = new URL(path, "http://lever.invalid");
  } catch {
    throw new Error("invalid auxiliary window path");
  }
  if (
    parsed.origin !== "http://lever.invalid" ||
    !parsed.pathname.startsWith("/popout/")
  ) {
    throw new Error("invalid auxiliary window path");
  }
  const normalizedPath = `${parsed.pathname}${parsed.search}${parsed.hash}`;
  const defaults = AUXILIARY_WINDOW_DEFAULTS[kind];
  const clampDim = (
    value: unknown,
    min: number,
    max: number,
  ): number | undefined => {
    if (typeof value !== "number" || !Number.isFinite(value)) return undefined;
    return Math.min(max, Math.max(min, Math.round(value)));
  };
  const rawTitle =
    typeof input.title === "string"
      ? input.title.replace(CONTROL_CHAR_GLOBAL_RE, " ").trim()
      : "";
  const title = clippedText(rawTitle || "Lever", 160);
  return {
    kind,
    key,
    title,
    path: normalizedPath,
    width: clampDim(input.width, defaults.minWidth, 4096),
    height: clampDim(input.height, defaults.minHeight, 4096),
    alwaysOnTop: input.alwaysOnTop === true,
  };
}

export function auxiliaryWindowURL(
  origin: string,
  path: string,
  pairUrl: string,
): string {
  const base = origin.replace(/\/+$/, "");
  const resolved = new URL(path, `${base}/`);
  if (!isTrustedOriginURL(resolved.toString(), origin)) {
    throw new Error("auxiliary window URL escaped trusted origin");
  }
  const token = trayPairToken(pairUrl);
  if (token) {
    const existingHash = resolved.hash.replace(/^#/, "");
    const params = new URLSearchParams(existingHash);
    if (!params.has("token")) {
      params.set("token", token);
      resolved.hash = params.toString();
    }
  }
  return resolved.toString();
}

export function computeAuxiliaryWindowBounds(opts: {
  width: number;
  height: number;
  minWidth: number;
  minHeight: number;
  workArea: Rect2D;
  cascadeIndex: number;
}): Rect2D {
  const { workArea: wa } = opts;
  const width = Math.min(
    Math.max(opts.minWidth, Math.round(opts.width)),
    Math.max(opts.minWidth, wa.width),
  );
  const height = Math.min(
    Math.max(opts.minHeight, Math.round(opts.height)),
    Math.max(opts.minHeight, wa.height),
  );
  const step = 28;
  const slots = Math.max(1, Math.min(8, Math.floor(Math.min(wa.width - width, wa.height - height) / step) + 1));
  const offset = (Math.max(0, Math.floor(opts.cascadeIndex)) % slots) * step;
  const centeredX = wa.x + Math.round((wa.width - width) / 2);
  const centeredY = wa.y + Math.round((wa.height - height) / 2);
  const maxX = Math.max(wa.x, wa.x + wa.width - width);
  const maxY = Math.max(wa.y, wa.y + wa.height - height);
  const x = Math.min(Math.max(centeredX + offset, wa.x), maxX);
  const y = Math.min(Math.max(centeredY + offset, wa.y), maxY);
  return { x, y, width, height };
}

export function formatTrayStatusLine(
  summary: TrayStatusSummary,
  zh: boolean,
): string {
  const parts: string[] = [];
  const offlineHosts = summary.offlineHostCount ?? 0;
  if (zh) {
    if (summary.pendingCount > 0) {
      parts.push(`${summary.pendingCount} 项待处理`);
    }
    if (summary.runningCount > 0) {
      parts.push(`${summary.runningCount} 个运行中`);
    }
    if (summary.unreadCount > 0) {
      parts.push(`${summary.unreadCount} 条未读`);
    }
    if (summary.pendingCount === 0 && offlineHosts > 0) {
      parts.push(`${offlineHosts} 台主机离线`);
    }
    return parts.length === 0 ? "Lever · 空闲" : parts.join(" · ");
  }
  if (summary.pendingCount > 0) {
    parts.push(`${summary.pendingCount} needs attention`);
  }
  if (summary.runningCount > 0) {
    parts.push(`${summary.runningCount} running`);
  }
  if (summary.unreadCount > 0) {
    parts.push(`${summary.unreadCount} unread`);
  }
  if (summary.pendingCount === 0 && offlineHosts > 0) {
    parts.push(
      offlineHosts === 1 ? "1 host offline" : `${offlineHosts} hosts offline`,
    );
  }
  return parts.length === 0 ? "Lever · Idle" : parts.join(" · ");
}

export interface Rect2D {
  x: number;
  y: number;
  width: number;
  height: number;
}

export interface Point2D {
  x: number;
  y: number;
}

export const TRAY_PANEL_WIDTH = 384;
export const TRAY_PANEL_HEIGHT = 520;
export const TRAY_PANEL_GAP = 6;

export function computeFlyoutBounds(opts: {
  platform: string;
  trayBounds: Rect2D;
  cursor: Point2D;
  workArea: Rect2D;
  displayBounds: Rect2D;
}): Rect2D {
  const { platform, trayBounds, cursor, workArea: wa, displayBounds } = opts;
  const width = Math.min(TRAY_PANEL_WIDTH, Math.max(280, wa.width - 16));
  const height = Math.min(TRAY_PANEL_HEIGHT, Math.max(240, wa.height - 16));
  const hasTray = trayBounds.width > 0 || trayBounds.height > 0;
  const anchorRect: Rect2D = hasTray
    ? trayBounds
    : { x: cursor.x, y: cursor.y, width: 0, height: 0 };
  const centerX = anchorRect.x + anchorRect.width / 2;
  const centerY = anchorRect.y + anchorRect.height / 2;

  let x = Math.round(centerX - width / 2);
  let y: number;

  if (platform === "darwin") {
    y = hasTray
      ? Math.max(
          wa.y + TRAY_PANEL_GAP,
          anchorRect.y + anchorRect.height + TRAY_PANEL_GAP,
        )
      : wa.y + TRAY_PANEL_GAP;
  } else {
    const leftBar = wa.x - displayBounds.x;
    const rightBar = displayBounds.x + displayBounds.width - (wa.x + wa.width);
    const topBar = wa.y - displayBounds.y;
    const bottomBar =
      displayBounds.y + displayBounds.height - (wa.y + wa.height);

    if (
      leftBar >= 24 &&
      leftBar >= rightBar &&
      leftBar >= topBar &&
      leftBar >= bottomBar
    ) {
      x = wa.x + TRAY_PANEL_GAP;
      y = Math.round(centerY - height / 2);
    } else if (rightBar >= 24 && rightBar >= topBar && rightBar >= bottomBar) {
      x = wa.x + wa.width - width - TRAY_PANEL_GAP;
      y = Math.round(centerY - height / 2);
    } else if (centerY > wa.y + wa.height / 2) {
      y = anchorRect.y - height - TRAY_PANEL_GAP;
    } else {
      y = anchorRect.y + anchorRect.height + TRAY_PANEL_GAP;
    }
  }

  const padX = 8;
  const padY = platform === "darwin" ? TRAY_PANEL_GAP : 8;
  const minX = wa.x + padX;
  const maxX = Math.max(minX, wa.x + wa.width - width - padX);
  const minY = wa.y + padY;
  const maxY = Math.max(minY, wa.y + wa.height - height - padY);
  return {
    x: Math.min(Math.max(x, minX), maxX),
    y: Math.min(Math.max(y, minY), maxY),
    width,
    height,
  };
}

export function stripIpcErrorPrefix(message: string): string {
  return message.replace(
    /^Error invoking remote method '[^']+': (?:Error: )?/,
    "",
  );
}

export function formatReleaseNotes(raw: unknown): string {
  if (typeof raw === "string") return raw;
  if (Array.isArray(raw)) {
    return raw
      .map((entry) => {
        if (typeof entry === "string") return entry;
        if (entry && typeof entry === "object") {
          const rec = entry as { version?: unknown; note?: unknown };
          const note = typeof rec.note === "string" ? rec.note.trim() : "";
          const ver = typeof rec.version === "string" ? rec.version.trim() : "";
          if (ver && note) return `## ${ver}\n${note}`;
          return note;
        }
        return "";
      })
      .filter(Boolean)
      .join("\n\n");
  }
  return "";
}
