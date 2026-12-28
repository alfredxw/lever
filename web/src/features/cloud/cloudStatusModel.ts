export interface CloudAccountAvatar {
  kind: "monogram" | "emoji";
  color?: string;
  value?: string;
}

export interface CloudEntitlements {
  plan: string;
  status: string;
  provider?: string;
  planSource?: "free" | "stripe" | "manual" | "referral" | string;
  maxOnlineHosts: number;
  maxDevices: number;
  monthlyRelayBytes: number;
  relayUnmetered?: boolean;
  allowPremiumRelay?: boolean;
  currentPeriodEnd?: string;
  referralProUntil?: string;
  usedBytesIn: number;
  usedBytesOut: number;
  monthKey?: string;
  checkoutEnabled?: boolean;
  maxCheckoutEnabled?: boolean;
  portalEnabled?: boolean;
}

export interface CloudReferralItem {
  id: string;
  refereeEmail: string;
  status: "pending_host" | "rewarded" | "rejected" | "expired" | string;
  rewardDays: number;
  rewardType?: string;
  creditCents?: number;
  createdAt: string;
  activatedAt?: string;
  rewardedAt?: string;
}

export interface CloudReferredByInfo {
  code: string;
  referrerEmail: string;
  status: "pending_host" | "rewarded" | "rejected" | "expired" | string;
  rewardDays: number;
  createdAt: string;
  rewardedAt?: string;
}

export interface CloudReferralSummary {
  code: string;
  inviteUrl: string;
  rewardDays: number;
  maxYearlyRewards: number;
  claimWindowDays: number;
  activateWindowDays: number;
  rewardedCount: number;
  pendingCount: number;
  totalRewardDays: number;
  totalCreditCents?: number;
  yearlyRewardedCount: number;
  remainingYearlyRewards: number;
  canClaim: boolean;
  claimDeadline?: string;
  referredBy?: CloudReferredByInfo;
  items: CloudReferralItem[];
}

export interface CloudDeviceView {
  id: string;
  name: string;
  platform: string;
  role: string;
  publicKey?: string;
  safetyCode?: string;
  createdAt?: string;
  isRoot: boolean;
  online: boolean;
  draining?: boolean;
  relayNodeId?: string;
  relayRegion?: string;
  revokedAt?: string;
  verifiedEndorsed: boolean;
  current: boolean;
}

export interface CloudAuthIdentity {
  provider: string;
  email?: string;
  createdAt: string;
}

export interface CloudSessionInfo {
  id: string;
  deviceId?: string;
  deviceName?: string;
  devicePlatform?: string;
  deviceRole?: string;
  userAgent: string;
  accessExpiresAt: string;
  refreshExpiresAt: string;
  ephemeral?: boolean;
  maxExpiresAt?: string;
  createdAt: string;
  current: boolean;
}

export interface CloudOAuthProviderDescriptor {
  id: string;
  name: string;
  webFlow: boolean;
  nativeIos?: boolean;
}

export interface CloudAuthProvidersResponse {
  emailOtp: boolean;
  oauth: CloudOAuthProviderDescriptor[];
}

export interface PendingDesktopOAuth {
  provider: string;
  intent: "login" | "link" | "reauth";
  loginId: string;
  pollSecret: string;
  codeVerifier: string;
  authUrl: string;
  controlPlaneUrl: string;
  expiresAt: string;
}

export interface CloudStatus {
  enabled: boolean;
  signedIn: boolean;
  controlPlaneUrl: string;
  email?: string;
  displayName?: string;
  avatar?: CloudAccountAvatar;
  createdAt?: string;
  accountId?: string;
  deviceId: string;
  registered: boolean;
  isRoot: boolean;
  endorsed: boolean;
  online: boolean;
  freshPrimaryAuth?: boolean;
  ephemeral?: boolean;
  transport?: string;
  relayId?: string;
  relayEndpoint?: string;
  preferredRegion?: string;
  customRelayUrl?: string;
  relayTlsPin?: string;
  error?: string;
  sessionExpired?: boolean;
  cached?: boolean;
  policyVersion?: number;
  entitlements?: CloudEntitlements;
  devices?: CloudDeviceView[];
  identities?: CloudAuthIdentity[];
  sessions?: CloudSessionInfo[];
}

export type CloudVisualState =
  | "signed-out"
  | "online"
  | "pending"
  | "offline"
  | "error";

export const CLOUD_STATUS_QUERY_KEY = ["remote", "cloud-status"] as const;
export const CLOUD_SECURITY_QUERY_KEY = [
  "remote",
  "cloud-status",
  "security",
] as const;
export const CLOUD_REFERRALS_QUERY_KEY = ["remote", "cloud-referrals"] as const;

export interface AccountAvatarColorSpec {
  id: string;
  background: string;
  foreground: string;
}

export const ACCOUNT_AVATAR_COLORS: readonly AccountAvatarColorSpec[] = [
  { id: "default", background: "var(--primary)", foreground: "var(--primary-foreground)" },
  { id: "slate", background: "#475569", foreground: "#ffffff" },
  { id: "blue", background: "#2563eb", foreground: "#ffffff" },
  { id: "green", background: "#15803d", foreground: "#ffffff" },
  { id: "amber", background: "#d97706", foreground: "#ffffff" },
  { id: "clay", background: "#c2410c", foreground: "#ffffff" },
  { id: "violet", background: "#7c3aed", foreground: "#ffffff" },
  {
    id: "gradient-coast",
    background: "linear-gradient(135deg, #0284c7 0%, #0d9488 100%)",
    foreground: "#ffffff",
  },
  {
    id: "gradient-prism",
    background: "linear-gradient(135deg, #4f46e5 0%, #db2777 100%)",
    foreground: "#ffffff",
  },
  {
    id: "gradient-jade",
    background: "linear-gradient(135deg, #059669 0%, #2563eb 100%)",
    foreground: "#ffffff",
  },
] as const;

export const ACCOUNT_AVATAR_EMOJIS = [
  "🦊",
  "🐙",
  "⚡",
  "🧭",
  "🪐",
  "🌿",
  "🛠️",
  "🎯",
  "🚀",
  "✨",
  "🧠",
  "☕",
] as const;

export function getAccountAvatarColor(colorId?: string): AccountAvatarColorSpec {
  const key = (colorId ?? "").trim().toLowerCase();
  return (
    ACCOUNT_AVATAR_COLORS.find((c) => c.id === key) ?? ACCOUNT_AVATAR_COLORS[0]
  );
}

export function isPrivateRelayEmail(email?: string): boolean {
  const lower = (email ?? "").trim().toLowerCase();
  return (
    lower.endsWith("@privaterelay.appleid.com") ||
    lower.endsWith("@users.noreply.github.com")
  );
}

export function emailHandle(email?: string): string {
  const trimmed = (email ?? "").trim();
  if (!trimmed) return "";
  const at = trimmed.indexOf("@");
  if (at > 0) return trimmed.slice(0, at);
  return trimmed;
}

export function isCustomDisplayName(displayName?: string): boolean {
  return (displayName ?? "").trim().length > 0;
}

export function accountDisplayName(
  displayName?: string,
  email?: string,
  fallbackLabel = "Lever User",
): string {
  const trimmed = (displayName ?? "").trim();
  if (trimmed) return trimmed;
  if (email && !isPrivateRelayEmail(email)) {
    const handle = emailHandle(email);
    if (handle) return handle;
  }
  return fallbackLabel;
}

export function emailInitial(label?: string): string {
  const source = emailHandle(label) || (label ?? "").trim();
  if (!source) return "L";
  const first = Array.from(source)[0];
  return first ? first.toUpperCase() : "L";
}

export function accountInitial(displayName?: string, email?: string): string {
  const trimmed = (displayName ?? "").trim();
  if (trimmed) {
    const first = Array.from(trimmed)[0];
    return first ? first.toUpperCase() : "L";
  }
  if (email && !isPrivateRelayEmail(email)) {
    return emailInitial(email);
  }
  return "L";
}

export function formatPlatformLabel(platform?: string): string {
  switch ((platform ?? "").trim().toLowerCase()) {
    case "darwin":
    case "macos":
      return "macOS";
    case "windows":
      return "Windows";
    case "linux":
      return "Linux";
    case "ios":
      return "iOS";
    case "android":
      return "Android";
    case "web":
    case "web_ephemeral":
      return "Web";
    default:
      return platform?.trim() || "";
  }
}

export function parseSessionUserAgent(userAgent?: string): string {
  const ua = (userAgent ?? "").trim();
  if (!ua) return "";
  const leverDesktop = /^Lever-Desktop\/[^\s]+\s*\(([^)]+)\)/i.exec(ua);
  if (leverDesktop) {
    const plat = formatPlatformLabel(leverDesktop[1]);
    return plat ? `Lever Desktop (${plat})` : "Lever Desktop";
  }
  const leverMobile = /^Lever-Mobile\/[^\s]+\s*\(([^)]+)\)/i.exec(ua);
  if (leverMobile) {
    const plat = formatPlatformLabel(leverMobile[1]);
    return plat ? `Lever Mobile (${plat})` : "Lever Mobile";
  }
  const leverClient = /^Lever-Client\/[^\s]+\s*\(([^)]+)\)/i.exec(ua);
  if (leverClient) {
    const plat = formatPlatformLabel(leverClient[1]);
    return plat ? `Lever Client (${plat})` : "Lever Client";
  }
  if (/^Go-http-client/i.test(ua)) {
    return "Lever Client";
  }
  let browser = "";
  if (/Edg\//i.test(ua)) browser = "Edge";
  else if (/Chrome\//i.test(ua) && !/Chromium\//i.test(ua)) browser = "Chrome";
  else if (/Firefox\//i.test(ua)) browser = "Firefox";
  else if (/Safari\//i.test(ua) && !/Chrome\//i.test(ua)) browser = "Safari";

  let os = "";
  if (/iPhone|iPad|iOS/i.test(ua)) os = "iOS";
  else if (/Android/i.test(ua)) os = "Android";
  else if (/Macintosh|Mac OS X/i.test(ua)) os = "macOS";
  else if (/Windows/i.test(ua)) os = "Windows";
  else if (/Linux/i.test(ua)) os = "Linux";

  if (browser && os) return `${browser} · ${os}`;
  if (browser) return browser;
  if (os) return os;
  return ua.length > 48 ? `${ua.slice(0, 45)}…` : ua;
}

export function formatSessionLabel(
  session: Pick<CloudSessionInfo, "deviceName" | "devicePlatform" | "userAgent">,
  fallback = "Lever Client",
): string {
  const name = (session.deviceName ?? "").trim();
  const plat = formatPlatformLabel(session.devicePlatform);
  if (name && plat) return `${name} · ${plat}`;
  if (name) return name;
  return parseSessionUserAgent(session.userAgent) || fallback;
}

export function isReauthRequiredError(err: unknown): boolean {
  if (!err || typeof err !== "object") return false;
  const maybeCode = (err as { code?: unknown }).code;
  if (maybeCode === "reauth_required") return true;
  const maybeMsg =
    err instanceof Error
      ? err.message
      : typeof (err as { message?: unknown }).message === "string"
        ? (err as { message: string }).message
        : "";
  const lower = maybeMsg.toLowerCase();
  return (
    lower.includes("reauth_required") ||
    lower.includes("recent sign-in verification")
  );
}

export function formatCloudBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB"];
  let value = bytes;
  let idx = 0;
  while (value >= 1024 && idx < units.length - 1) {
    value /= 1024;
    idx += 1;
  }
  return `${value >= 10 || idx === 0 ? value.toFixed(0) : value.toFixed(1)} ${units[idx]}`;
}

export function cloudUsedBytes(
  entitlements?: Pick<CloudEntitlements, "usedBytesIn" | "usedBytesOut">,
): number {
  if (!entitlements) return 0;
  const sum = (entitlements.usedBytesIn ?? 0) + (entitlements.usedBytesOut ?? 0);
  return Number.isFinite(sum) && sum > 0 ? sum : 0;
}

export function cloudUsagePercent(
  entitlements?: Pick<
    CloudEntitlements,
    "monthlyRelayBytes" | "usedBytesIn" | "usedBytesOut"
  >,
): number {
  if (!entitlements || !Number.isFinite(entitlements.monthlyRelayBytes)) {
    return 0;
  }
  if (entitlements.monthlyRelayBytes <= 0) return 0;
  const pct = (cloudUsedBytes(entitlements) / entitlements.monthlyRelayBytes) * 100;
  return Math.max(0, Math.min(100, pct));
}

export function activeCloudDevices(
  devices?: readonly CloudDeviceView[],
): CloudDeviceView[] {
  if (!devices?.length) return [];
  return devices
    .filter((d) => !d.revokedAt)
    .slice()
    .sort((a, b) => {
      if (a.current !== b.current) return a.current ? -1 : 1;
      if (a.online !== b.online) return a.online ? -1 : 1;
      return a.name.localeCompare(b.name);
    });
}

export function isWebCloudPlatform(platform?: string): boolean {
  const normalized = (platform ?? "").trim().toLowerCase();
  return normalized === "web" || normalized === "web_ephemeral";
}

/**
 * Returns active, unendorsed cloud devices awaiting approval from this device.
 * Only already-endorsed native accounts can approve other devices.
 */
export function pendingCloudEndorsementDevices(
  cloud?: Pick<CloudStatus, "signedIn" | "endorsed" | "devices">,
): CloudDeviceView[] {
  if (!cloud?.signedIn || !cloud.endorsed || !cloud.devices?.length) {
    return [];
  }
  return cloud.devices
    .filter((d) => !d.revokedAt && !d.current && !d.verifiedEndorsed)
    .slice()
    .sort((a, b) => {
      const aMs = a.createdAt ? Date.parse(a.createdAt) : 0;
      const bMs = b.createdAt ? Date.parse(b.createdAt) : 0;
      if (Number.isFinite(aMs) && Number.isFinite(bMs) && aMs !== bMs) {
        return bMs - aMs;
      }
      return a.name.localeCompare(b.name);
    });
}

export function summarizePendingDeviceNames(
  devices: readonly Pick<CloudDeviceView, "name">[],
  separator = "、",
): string {
  if (!devices.length) return "";
  if (devices.length === 1) return devices[0].name;
  return devices
    .map((d) => d.name.split(" · ")[0]?.trim() || d.name)
    .join(separator);
}

export function splitSafetyCode(code?: string): [string, string] | null {
  const clean = (code ?? "").replace(/[^0-9A-Fa-f]/g, "").toUpperCase();
  if (clean.length !== 8) return null;
  return [clean.slice(0, 4), clean.slice(4, 8)];
}

export function deriveCloudVisualState(cloud?: CloudStatus): CloudVisualState {
  if (!cloud?.signedIn) return "signed-out";
  if (cloud.sessionExpired) return "error";
  if (!cloud.endorsed) return "pending";
  if (cloud.online) return "online";
  if (cloud.error?.trim()) return "error";
  return "offline";
}

export function isRelayUnmetered(
  entitlements?: Pick<CloudEntitlements, "monthlyRelayBytes" | "relayUnmetered">,
): boolean {
  if (!entitlements) return false;
  return (
    entitlements.relayUnmetered === true ||
    !Number.isFinite(entitlements.monthlyRelayBytes) ||
    entitlements.monthlyRelayBytes <= 0
  );
}

export function isRelayQuotaExceeded(
  entitlements?: Pick<
    CloudEntitlements,
    "monthlyRelayBytes" | "relayUnmetered" | "usedBytesIn" | "usedBytesOut"
  >,
): boolean {
  if (!entitlements || isRelayUnmetered(entitlements)) return false;
  return cloudUsedBytes(entitlements) >= entitlements.monthlyRelayBytes;
}

export function buildReferralInstallPrompt(
  code: string,
  inviteUrl: string,
  locale: string,
  rewardDays = 14,
): string {
  const cleanCode = code.trim().toUpperCase();
  const isZh = locale.toLowerCase().startsWith("zh");
  if (isZh) {
    return `帮我在这台电脑上安装并配置 Lever（https://github.com/alfredxw/lever）：\n\n1. 先查看仓库 README 和 GitHub Releases，直接安装适配我当前系统的 Lever 桌面安装包；若没有预编译包再按源码构建并启动。\n2. 启动后确认已检测到的本机运行时 CLI（如 Codex、Claude Code、Pi、Antigravity 等）。\n3. 提醒我登录 Lever Cloud 账号并在 7 天内填写好友邀请码 ${cleanCode}（或通过 ${inviteUrl} 登录），绑定首台电脑后双方各得 ${rewardDays} 天不限流量 Pro。`;
  }
  return `Install and set up Lever (https://github.com/alfredxw/lever) on this machine:\n\n1. Check the README and GitHub Releases first and install the Lever desktop package for my OS (or build from source if unavailable), then launch Lever.\n2. Confirm which local runtime CLIs (such as Codex, Claude Code, Pi, or Antigravity) are detected.\n3. Remind me to sign in to Lever Cloud and enter referral code ${cleanCode} within 7 days (or sign in via ${inviteUrl}) so both of us receive ${rewardDays} days of unmetered Pro once this host connects.`;
}

export function canShowCloudUpgrade(
  entitlements?: Pick<CloudEntitlements, "plan" | "planSource" | "checkoutEnabled">,
): boolean {
  return Boolean(
    entitlements &&
      (entitlements.plan === "free" || entitlements.planSource === "referral") &&
      entitlements.checkoutEnabled === true,
  );
}

export function canShowCloudMaxUpgrade(
  entitlements?: Pick<CloudEntitlements, "plan" | "maxCheckoutEnabled">,
): boolean {
  return Boolean(
    entitlements &&
      entitlements.plan !== "max" &&
      entitlements.maxCheckoutEnabled === true,
  );
}

export function canShowCloudBillingPortal(
  entitlements?: Pick<CloudEntitlements, "plan" | "planSource" | "portalEnabled">,
): boolean {
  return Boolean(
    entitlements &&
      entitlements.plan !== "free" &&
      entitlements.planSource !== "referral" &&
      entitlements.portalEnabled === true,
  );
}
