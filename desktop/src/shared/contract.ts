// Shared desktop IPC contract between Electron main process and preload.
// Mirrors web/src/api/desktop.ts exactly.

export interface BrowserElement {
  url: string;
  tag: string;
  text: string;
  selector: string;
}

export const DEFAULT_BROWSER_PROFILE_ID = "default";
export const INCOGNITO_BROWSER_PROFILE_ID = "incognito";
export const BROWSER_PROFILE_MAX_COUNT = 24;
export const BROWSER_PROFILE_NAME_MAX_LENGTH = 48;

export type BrowserProfileKind = "persistent" | "incognito";

export interface BrowserProfile {
  id: string;
  name: string;
  kind: BrowserProfileKind;
}

export type BrowserClearScope = "cookies" | "cache" | "all";

export const BROWSER_IMPORT_SOURCE_IDS = [
  "chrome",
  "chromium",
  "edge",
  "brave",
  "vivaldi",
  "opera",
  "arc",
  "helium",
  "firefox",
  "zen",
] as const;

export type BrowserImportSourceId = (typeof BROWSER_IMPORT_SOURCE_IDS)[number];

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

export interface TrayPreferences {
  enabled: boolean;
  closeToTray: boolean;
  hideDockClosed: boolean;
  statusTextMode: string;
  globalShortcut: string;
}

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

export interface TrayVisibilityEvent {
  visible: boolean;
  focusComposer: boolean;
}

export interface TrayNotice {
  id: string;
  kind: "approval" | "input" | "completed" | "failed" | "unknown" | string;
  agentName: string;
  target: NotificationTarget;
}

export interface UpdatePreferences {
  automaticChecks: boolean;
  automaticDownloads: boolean;
  prereleases: boolean;
}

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

export const IPC_INVOKE_CHANNEL = "lever:invoke";

export const ALLOWED_METHODS = new Set<string>([
  "Window.ListAuxiliaryKeys",
  "Window.OpenAuxiliary",
  "Window.SetAlwaysOnTop",
  "Window.ToggleFullScreen",
  "Window.UpdateAuxiliaryKey",
  "Appearance.SetLanguage",
  "Appearance.SetWindowButtonsTheme",
  "Dialogs.NotePDF",
  "Dialogs.OpenDirectory",
  "Dialogs.OpenPath",
  "Dialogs.OpenPreviewInBrowser",
  "Dialogs.PickDirectories",
  "Dialogs.ReadClipboardText",
  "Dialogs.ShowAbout",
  "Dialogs.ShowContextMenu",
  "Dialogs.MacAppBundlePath",
  "Dialogs.OpenSharingSettings",
  "Dialogs.ShowItemInFolder",
  "Dialogs.WriteClipboard",
  "Notifications.Dismiss",
  "Notifications.Show",
  "Notifications.Supported",
  "Notifications.TakeClick",
  "Browser.CancelPick",
  "Browser.ClearProfileData",
  "Browser.Close",
  "Browser.Command",
  "Browser.ImportCookies",
  "Browser.ListImportDomains",
  "Browser.ListImportSources",
  "Browser.Open",
  "Browser.Pick",
  "Browser.Place",
  "Browser.Screenshot",
  "Updates.CancelDownload",
  "Updates.Check",
  "Updates.Download",
  "Updates.RestartToUpdate",
  "Updates.SetPreferences",
  "Updates.SkipVersion",
  "Updates.State",
  "Updates.TakeOpenRequest",
  "Tray.GetSnapshot",
  "Tray.HidePanel",
  "Tray.OpenTarget",
  "Tray.PublishSnapshot",
  "Tray.Quit",
  "Tray.SetDesktopNotifications",
  "Tray.SetKeepAwake",
  "Tray.SetOpenAtLogin",
  "Tray.SetPreferences",
  "Tray.ShowMainWindow",
  "Tray.State",
  "Tray.TogglePanel",
]);

export const ALLOWED_EVENTS = new Set<string>([
  "lever:aux-windows-changed",
  "lever:browser-changed",
  "lever:browser-pressed",
  "lever:desktop-frame",
  "lever:agent-notification-clicked",
  "lever:tray-snapshot",
  "lever:tray-state",
  "lever:tray-visibility",
  "lever:update-state",
  "lever:open-updates",
]);
