export interface CloudEntitlements {
  plan: string;
  status: string;
  maxOnlineHosts: number;
  maxDevices: number;
  monthlyRelayBytes: number;
  usedBytesIn: number;
  usedBytesOut: number;
  monthKey?: string;
  checkoutEnabled?: boolean;
  portalEnabled?: boolean;
}

export interface CloudDeviceView {
  id: string;
  name: string;
  platform: string;
  role: string;
  isRoot: boolean;
  online: boolean;
  draining?: boolean;
  revokedAt?: string;
  verifiedEndorsed: boolean;
  current: boolean;
}

export interface CloudAuthIdentity {
  provider: string;
  email?: string;
  createdAt: string;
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
  intent: "login" | "link";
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
  accountId?: string;
  deviceId: string;
  registered: boolean;
  isRoot: boolean;
  endorsed: boolean;
  online: boolean;
  transport?: string;
  relayId?: string;
  relayEndpoint?: string;
  preferredRegion?: string;
  customRelayUrl?: string;
  relayTlsPin?: string;
  error?: string;
  policyVersion?: number;
  entitlements?: CloudEntitlements;
  devices?: CloudDeviceView[];
  identities?: CloudAuthIdentity[];
}

export type CloudVisualState =
  | "signed-out"
  | "online"
  | "pending"
  | "offline"
  | "error";

export const CLOUD_STATUS_QUERY_KEY = ["remote", "cloud-status"] as const;

export function emailHandle(email?: string): string {
  const trimmed = (email ?? "").trim();
  if (!trimmed) return "";
  const at = trimmed.indexOf("@");
  if (at > 0) return trimmed.slice(0, at);
  return trimmed;
}

export function emailInitial(label?: string): string {
  const source = emailHandle(label) || (label ?? "").trim();
  if (!source) return "L";
  const first = Array.from(source)[0];
  return first ? first.toUpperCase() : "L";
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

export function deriveCloudVisualState(cloud?: CloudStatus): CloudVisualState {
  if (!cloud?.signedIn) return "signed-out";
  if (!cloud.endorsed) return "pending";
  if (cloud.online) return "online";
  if (cloud.error?.trim()) return "error";
  return "offline";
}

export function canShowCloudUpgrade(
  entitlements?: Pick<CloudEntitlements, "plan" | "checkoutEnabled">,
): boolean {
  return Boolean(
    entitlements &&
      entitlements.plan === "free" &&
      entitlements.checkoutEnabled === true,
  );
}

export function canShowCloudBillingPortal(
  entitlements?: Pick<CloudEntitlements, "plan" | "portalEnabled">,
): boolean {
  return Boolean(
    entitlements &&
      entitlements.plan !== "free" &&
      entitlements.portalEnabled === true,
  );
}
