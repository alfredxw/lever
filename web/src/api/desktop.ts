// Unified desktop native bridge backed by Electron's preload script
// (`window.__leverDesktop`). Safe to import in plain web browsers and Node
// unit tests where the bridge is absent.

// ---- Types ----

export interface BrowserElement {
  url: string;
  tag: string;
  text: string;
  selector: string;
}

export type BrowserProfileKind = "persistent" | "incognito";

export interface BrowserProfile {
  id: string;
  name: string;
  kind: BrowserProfileKind;
}

export type BrowserClearScope = "cookies" | "cache" | "all";

export type BrowserImportSourceId =
  | "chrome"
  | "chromium"
  | "edge"
  | "brave"
  | "vivaldi"
  | "opera"
  | "arc"
  | "helium"
  | "firefox"
  | "zen";

export type BrowserImportUnavailableReason =
  | "notInstalled"
  | "needsDiskAccess"
  | "needsKeychainApproval"
  | "keychainItemMissing"
  | "browserRunning"
  | "unsupportedPlatform";

export type BrowserImportFailureReason =
  | BrowserImportUnavailableReason
  | "keychainUnavailable"
  | "unknownSource"
  | "unknownSourceProfile"
  | "sessionUnavailable"
  | "importInProgress"
  | "readFailed";

export interface BrowserImportSourceProfile {
  directory: string;
  name: string;
  cookieCount?: number;
}

export interface BrowserImportSource {
  id: BrowserImportSourceId;
  name: string;
  profiles: BrowserImportSourceProfile[];
  unavailable?: BrowserImportUnavailableReason;
}

export interface BrowserImportDomainSummary {
  domain: string;
  cookieCount: number;
}

export interface BrowserImportInput {
  sourceId: BrowserImportSourceId;
  sourceProfileDirectory: string;
  targetProfileId: string;
  domains?: string[];
}

export interface BrowserImportResult {
  imported: number;
  skipped: number;
  skippedDomains: string[];
}

export interface BrowserState {
  id: string;
  url: string;
  title: string;
  error: string;
  back: boolean;
  forward: boolean;
  loading: boolean;
  zoom: number;
  appearance?: string;
  profileId?: string;
}

export interface BrowserViewport {
  x: number;
  y: number;
  width: number;
  height: number;
  scale?: number;
}

export interface ContextMenuItem {
  id: string;
  label: string;
  disabled?: boolean;
}

export interface DesktopFrame {
  height: number;
  left: number;
  right: number;
}

export type AuxiliaryWindowKind = "html" | "media" | "note";

export interface AuxiliaryWindowRequest {
  kind: AuxiliaryWindowKind;
  key: string;
  title?: string;
  path: string;
  width?: number;
  height?: number;
  alwaysOnTop?: boolean;
}

export interface NotificationTarget {
  kind?: string;
  chatId?: string;
  topicId?: string;
  runId?: string;
  requestId?: string;
  nodeId?: string;
  taskId?: string;
  noteId?: string;
  section?: string;
  domain?: string;
  itemId?: string;
  scriptDecisionId?: string;
  automationId?: string;
  prAlertId?: string;
}

export interface NotificationInlineApproval {
  requestId: string;
  nodeId?: string;
  detail?: string;
  canControl?: boolean;
  hasCustomOptions?: boolean;
  allowLabel?: string;
  denyLabel?: string;
}

/** TrayPreferences configures Lever's menu bar / system tray presence and window lifecycle. */
export interface TrayPreferences {
  enabled: boolean;
  closeToTray: boolean;
  hideDockClosed: boolean;
  statusTextMode: string;
  globalShortcut: string;
}

/** TrayState is pushed to desktop pages (main Settings and the /tray Quick Panel). */
export interface TrayState {
  supported: boolean;
  platform: string;
  preferences: TrayPreferences;
  openAtLogin: boolean;
  openAtLoginSupported: boolean;
  openAtLoginError?: string;
  keepAwake: boolean;
  globalShortcutError?: string;
  summary: TrayStatusSummary;
}

/** TrayStatusSummary captures the glanceable background state rendered on the status bar item. */
export interface TrayStatusSummary {
  pendingCount: number;
  runningCount: number;
  unreadCount: number;
  offlineHostCount?: number;
  lowestQuotaPercent: number;
  todayCostUsd: number;
  todayTokens: number;
  updateStatus?: string;
  updateVersion?: string;
  keepAwakeMode?: string;
  keepAwakeActive?: boolean;
  keepAwakeReason?: string;
}

export interface TrayAttentionOption {
  id: string;
  name: string;
  allow: boolean;
}

export interface TrayAttentionItem {
  id: string;
  hostId: string;
  hostName: string;
  isRemote: boolean;
  online: boolean;
  canControl: boolean;
  domain: "agent" | "automation" | "works";
  kind:
    | "approval"
    | "question"
    | "script"
    | "automation_run"
    | "work_item"
    | "pr_watch";
  blocking: boolean;
  cleanable: boolean;
  title: string;
  subtitle?: string;
  detail?: string;
  agentId?: string;
  agentName?: string;
  chatId?: string;
  sessionId?: string;
  topicId?: string;
  runId?: string;
  requestId?: string;
  scriptDecisionId?: string;
  automationId?: string;
  automationRunId?: string;
  automationRunSequence?: number;
  issueId?: string;
  prAlertId?: string;
  prAlertKind?: string;
  workReason?: string;
  hasLinkedIssues?: boolean;
  url?: string;
  allowOnce?: boolean;
  hasQuestions?: boolean;
  options?: TrayAttentionOption[];
  createdAtMs: number;
  target: NotificationTarget;
}

export interface TrayOfflineHost {
  hostId: string;
  name: string;
  lastSyncedAt?: string;
  lastSeenAt?: string;
  disconnectStage?: string;
  disconnectReason?: string;
  cachedPendingCount: number;
}

export interface TrayRunningSnapshotItem {
  id: string;
  hostId: string;
  hostName: string;
  isRemote: boolean;
  sessionId: string;
  title: string;
  subtitle?: string;
  agentId?: string;
  agentName?: string;
  status: string;
  startedAtMs: number;
  target: NotificationTarget;
}

export interface TrayAttentionSnapshot {
  updatedAtMs: number;
  counts: {
    totalPending: number;
    onlinePending: number;
    offlineCachedPending: number;
    blockerCount: number;
    cleanableCount: number;
    runningCount: number;
    offlineHostCount: number;
  };
  offlineHosts: TrayOfflineHost[];
  pending: TrayAttentionItem[];
  running: TrayRunningSnapshotItem[];
}

/** TrayVisibilityEvent notifies the /tray Quick Panel when it is shown or hidden. */
export interface TrayVisibilityEvent {
  visible: boolean;
  focusComposer: boolean;
}

/** UpdatePreferences configures how Lever Desktop checks for and installs updates. */
export interface UpdatePreferences {
  automaticChecks: boolean;
  automaticDownloads: boolean;
  prereleases: boolean;
}

/** UpdateState is the snapshot pushed to the desktop workbench UI. */
export interface UpdateState {
  supported: boolean;
  disabledReason?: string;
  currentVersion: string;
  status: string;
  version?: string;
  notes?: string;
  publishedAt?: string;
  downloaded?: number;
  total?: number;
  error?: string;
  lastCheckedAt?: string;
  automaticChecks: boolean;
  automaticDownloads: boolean;
  prereleases: boolean;
  skippedVersion?: string;
}

export interface DesktopRuntimeInfo {
  platform: string;
  locale: string;
  systemLocale?: string;
  version: string;
  isPackaged: boolean;
}

export interface LeverDesktopBridge extends DesktopRuntimeInfo {
  invoke<T = unknown>(method: string, ...args: unknown[]): Promise<T>;
  on<T = unknown>(channel: string, listener: (payload: T) => void): () => void;
}

declare global {
  interface Window {
    __leverDesktop?: LeverDesktopBridge;
  }
}

function getBridge(): LeverDesktopBridge | undefined {
  if (typeof window === "undefined") return undefined;
  return window.__leverDesktop;
}

export function isDesktopApp(): boolean {
  return getBridge() !== undefined;
}

export function desktopRuntime(): DesktopRuntimeInfo {
  const bridge = getBridge();
  if (!bridge) {
    return {
      platform: "",
      locale: typeof navigator !== "undefined" ? navigator.language : "en-US",
      version: "",
      isPackaged: false,
    };
  }
  return {
    platform: bridge.platform,
    locale: bridge.locale,
    systemLocale: bridge.systemLocale ?? bridge.locale,
    version: bridge.version,
    isPackaged: bridge.isPackaged,
  };
}

export function desktopLocale(): string {
  const bridge = getBridge();
  if (bridge?.locale) return bridge.locale;
  return typeof navigator !== "undefined" ? navigator.language : "en-US";
}

export function desktopSystemLocale(): string {
  const bridge = getBridge();
  if (bridge?.systemLocale) return bridge.systemLocale;
  if (bridge?.locale) return bridge.locale;
  return typeof navigator !== "undefined" ? navigator.language : "en-US";
}

function invoke<T>(method: string, ...args: unknown[]): Promise<T> {
  const bridge = getBridge();
  if (!bridge) {
    return Promise.reject(new Error(`Desktop bridge unavailable for ${method}`));
  }
  return bridge.invoke<T>(method, ...args);
}

function eventChannel<T>(channel: string) {
  return {
    on(listener: (payload: T) => void): () => void {
      const bridge = getBridge();
      if (!bridge) return () => {};
      return bridge.on<T>(channel, listener);
    },
  };
}

export const currentWindow = {
  listAuxiliaryKeys: (): Promise<string[]> =>
    invoke<string[]>("Window.ListAuxiliaryKeys"),
  openAuxiliary: (request: AuxiliaryWindowRequest): Promise<void> =>
    invoke<void>("Window.OpenAuxiliary", request),
  setAlwaysOnTop: (pinned: boolean): Promise<boolean> =>
    invoke<boolean>("Window.SetAlwaysOnTop", pinned),
  toggleFullScreen: (): Promise<void> => invoke<void>("Window.ToggleFullScreen"),
  updateAuxiliaryKey: (key: string, path?: string): Promise<void> =>
    invoke<void>("Window.UpdateAuxiliaryKey", key, path ?? ""),
} as const;

// ---- Services ----

export const Appearance = {
  setLanguage: (language: string): Promise<void> =>
    invoke<void>("Appearance.SetLanguage", language),
  setWindowButtonsTheme: (dark: boolean): Promise<void> =>
    invoke<void>("Appearance.SetWindowButtonsTheme", dark),
} as const;

export const Dialogs = {
  /** NotePDF renders the note's print layout in the calling desktop window. */
  notePDF: (): Promise<string> => invoke<string>("Dialogs.NotePDF"),
  openDirectory: (path: string): Promise<void> =>
    invoke<void>("Dialogs.OpenDirectory", path),
  openPath: (path: string): Promise<void> =>
    invoke<void>("Dialogs.OpenPath", path),
  openPreviewInBrowser: (path: string, fragment: string): Promise<void> =>
    invoke<void>("Dialogs.OpenPreviewInBrowser", path, fragment),
  pickDirectories: (defaultPath: string, multiple: boolean): Promise<string[]> =>
    invoke<string[]>("Dialogs.PickDirectories", defaultPath, multiple),
  readClipboardText: (): Promise<string> =>
    invoke<string>("Dialogs.ReadClipboardText"),
  showAbout: (): Promise<void> => invoke<void>("Dialogs.ShowAbout"),
  /**
   * ShowContextMenu returns the chosen action, or an empty string on dismissal.
   * Empty IDs separate groups.
   */
  showContextMenu: (
    items: ContextMenuItem[],
    x: number,
    y: number,
  ): Promise<string> =>
    invoke<string>("Dialogs.ShowContextMenu", items, x, y),
  openSharingSettings: (): Promise<void> =>
    invoke<void>("Dialogs.OpenSharingSettings"),
  macAppBundlePath: (): Promise<string | null> =>
    invoke<string | null>("Dialogs.MacAppBundlePath"),
  showItemInFolder: (path: string): Promise<void> =>
    invoke<void>("Dialogs.ShowItemInFolder", path),
  writeClipboard: (text: string, markup: string): Promise<void> =>
    invoke<void>("Dialogs.WriteClipboard", text, markup),
} as const;

export const Notifications = {
  dismiss: (id: string): Promise<void> =>
    invoke<void>("Notifications.Dismiss", id),
  show: (
    id: string,
    target: NotificationTarget,
    title: string,
    body: string,
    inlineApproval?: NotificationInlineApproval,
  ): Promise<void> =>
    invoke<void>("Notifications.Show", id, target, title, body, inlineApproval),
  supported: (): Promise<boolean> => invoke<boolean>("Notifications.Supported"),
  takeClick: (): Promise<NotificationTarget | null> =>
    invoke<NotificationTarget | null>("Notifications.TakeClick"),
} as const;

export const Browser = {
  cancelPick: (id: string): Promise<void> =>
    invoke<void>("Browser.CancelPick", id),
  clearProfileData: (
    profileId: string,
    scope: BrowserClearScope,
  ): Promise<void> =>
    invoke<void>("Browser.ClearProfileData", profileId, scope),
  close: (id: string): Promise<void> => invoke<void>("Browser.Close", id),
  command: (id: string, action: string, value: string): Promise<void> =>
    invoke<void>("Browser.Command", id, action, value),
  importCookies: (input: BrowserImportInput): Promise<BrowserImportResult> =>
    invoke<BrowserImportResult>("Browser.ImportCookies", input),
  listImportDomains: (
    sourceId: BrowserImportSourceId,
    sourceProfileDirectory: string,
  ): Promise<BrowserImportDomainSummary[]> =>
    invoke<BrowserImportDomainSummary[]>(
      "Browser.ListImportDomains",
      sourceId,
      sourceProfileDirectory,
    ),
  listImportSources: (): Promise<BrowserImportSource[]> =>
    invoke<BrowserImportSource[]>("Browser.ListImportSources"),
  open: (
    agent: string,
    id: string,
    raw: string,
    profileId?: string,
  ): Promise<BrowserState> =>
    invoke<BrowserState>("Browser.Open", agent, id, raw, profileId ?? ""),
  pick: (id: string): Promise<BrowserElement | null> =>
    invoke<BrowserElement | null>("Browser.Pick", id),
  place: (id: string, box: BrowserViewport): Promise<void> =>
    invoke<void>("Browser.Place", id, box),
  screenshot: (id: string): Promise<string> =>
    invoke<string>("Browser.Screenshot", id),
} as const;

export const Updates = {
  cancelDownload: (): Promise<UpdateState> =>
    invoke<UpdateState>("Updates.CancelDownload"),
  check: (): Promise<UpdateState> => invoke<UpdateState>("Updates.Check"),
  download: (): Promise<void> => invoke<void>("Updates.Download"),
  restartToUpdate: (): Promise<void> =>
    invoke<void>("Updates.RestartToUpdate"),
  setPreferences: (prefs: UpdatePreferences): Promise<UpdateState> =>
    invoke<UpdateState>("Updates.SetPreferences", prefs),
  skipVersion: (version: string): Promise<UpdateState> =>
    invoke<UpdateState>("Updates.SkipVersion", version),
  state: (): Promise<UpdateState> => invoke<UpdateState>("Updates.State"),
  takeOpenRequest: (): Promise<boolean> =>
    invoke<boolean>("Updates.TakeOpenRequest"),
} as const;

export const Tray = {
  getSnapshot: (): Promise<TrayAttentionSnapshot | null> =>
    invoke<TrayAttentionSnapshot | null>("Tray.GetSnapshot"),
  hidePanel: (): Promise<void> => invoke<void>("Tray.HidePanel"),
  openTarget: (target: NotificationTarget): Promise<void> =>
    invoke<void>("Tray.OpenTarget", target),
  publishSnapshot: (snapshot: TrayAttentionSnapshot): Promise<void> =>
    invoke<void>("Tray.PublishSnapshot", snapshot),
  quit: (): Promise<void> => invoke<void>("Tray.Quit"),
  setDesktopNotifications: (enabled: boolean): Promise<void> =>
    invoke<void>("Tray.SetDesktopNotifications", enabled),
  setKeepAwake: (enabled: boolean): Promise<TrayState> =>
    invoke<TrayState>("Tray.SetKeepAwake", enabled),
  setOpenAtLogin: (enabled: boolean): Promise<TrayState> =>
    invoke<TrayState>("Tray.SetOpenAtLogin", enabled),
  setPreferences: (in_: TrayPreferences): Promise<TrayState> =>
    invoke<TrayState>("Tray.SetPreferences", in_),
  showMainWindow: (): Promise<void> => invoke<void>("Tray.ShowMainWindow"),
  state: (): Promise<TrayState> => invoke<TrayState>("Tray.State"),
  togglePanel: (): Promise<void> => invoke<void>("Tray.TogglePanel"),
} as const;

// ---- Events ----

export const events = {
  leverAuxWindowsChanged: eventChannel<string[]>("lever:aux-windows-changed"),
  leverBrowserChanged: eventChannel<BrowserState>("lever:browser-changed"),
  leverBrowserPressed: eventChannel<string>("lever:browser-pressed"),
  leverDesktopFrame: eventChannel<DesktopFrame>("lever:desktop-frame"),
  leverAgentNotificationClicked: eventChannel<Record<string, never>>(
    "lever:agent-notification-clicked",
  ),
  leverTraySnapshot: eventChannel<TrayAttentionSnapshot>("lever:tray-snapshot"),
  leverTrayState: eventChannel<TrayState>("lever:tray-state"),
  leverTrayVisibility: eventChannel<TrayVisibilityEvent>(
    "lever:tray-visibility",
  ),
  leverUpdateState: eventChannel<UpdateState>("lever:update-state"),
  leverOpenUpdates: eventChannel<Record<string, never>>("lever:open-updates"),
} as const;
