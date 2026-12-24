import { cloudFetch } from "./cloudApi";
import type { CloudAccountAvatar } from "@/features/cloud/cloudStatusModel";

export interface AdminSummary {
  totalUsers: number;
  proUsers: number;
  stripeProUsers: number;
  manualProUsers: number;
  suspendedUsers: number;
  onlineHosts: number;
  totalUsedBytes: number;
  highTrafficUsers: number;
  alertUsers: number;
}

export interface AdminUserRow {
  id: string;
  email: string;
  displayName?: string;
  avatar?: CloudAccountAvatar;
  status: "active" | "suspended" | string;
  createdAt: string;
  plan: "free" | "pro" | "max" | string;
  rawPlan: string;
  subStatus: string;
  provider: "none" | "manual" | "stripe" | "apple" | "referral" | string;
  externalCustomerId?: string;
  currentPeriodEnd?: string;
  referralProUntil?: string;
  grantNote?: string;
  maxOnlineHosts: number;
  maxDevices: number;
  monthlyRelayBytes: number;
  relayUnmetered?: boolean;
  overrideMaxOnlineHosts?: number | null;
  overrideMaxDevices?: number | null;
  overrideMonthlyRelayBytes?: number | null;
  hasOverride: boolean;
  usedBytesIn: number;
  usedBytesOut: number;
  onlineHosts: number;
  deviceCount: number;
  lastSeenAt?: string;
  authProviders: string[];
}

export interface AdminDeviceInfo {
  id: string;
  name: string;
  platform: string;
  role: string;
  isRoot: boolean;
  endorsed: boolean;
  online: boolean;
  draining: boolean;
  lastSeenAt?: string;
  createdAt: string;
}

export interface AdminUserDetail {
  user: AdminUserRow;
  devices: AdminDeviceInfo[];
}

export interface AdminRelayNode {
  id: string;
  region: string;
  endpoint: string;
  quicPort: number;
  tier: string;
  healthy: boolean;
  loadScore: number;
  updatedAt: string;
}

export interface AdminOverviewResponse {
  monthKey: string;
  summary: AdminSummary;
  topUsers: AdminUserRow[];
  expiringGrants: AdminUserRow[];
  overQuotaUsers: AdminUserRow[];
  relays: AdminRelayNode[];
}

export interface AdminUsersResponse {
  users: AdminUserRow[];
  total: number;
  page: number;
  pageSize: number;
  monthKey: string;
  summary: AdminSummary;
}

export interface AdminPlanConfig {
  plan: "free" | "pro" | "max" | string;
  maxOnlineHosts: number;
  maxDevices: number;
  monthlyRelayBytes: number;
  allowPremiumRelay: boolean;
  userCount: number;
  updatedAt: string;
}

export interface AdminReferralRow {
  id: string;
  referrerEmail: string;
  refereeEmail: string;
  code: string;
  status: string;
  rejectReason?: string;
  rewardDays: number;
  createdAt: string;
  rewardedAt?: string;
}

export interface AdminReferralOverview {
  totalReferrals: number;
  pendingReferrals: number;
  rewardedReferrals: number;
  rejectedReferrals: number;
  expiredReferrals: number;
  totalRewardDaysGranted: number;
  rewardDaysPerReferral: number;
  recent: AdminReferralRow[];
}

export interface AdminAuditLog {
  id: string;
  adminAccountId?: string;
  adminEmail: string;
  action: string;
  targetAccountId?: string;
  targetEmail: string;
  summary: string;
  reason: string;
  details?: Record<string, unknown>;
  createdAt: string;
}

export interface AdminAuditLogsResponse {
  logs: AdminAuditLog[];
  total: number;
  page: number;
  pageSize: number;
}

export interface AdminBatchGrantResponse {
  updated: number;
  skippedStripe: number;
  skippedIds?: string[];
  notFoundCount?: number;
}

export function fetchAdminOverview(
  baseUrl: string,
  accessToken: string,
): Promise<AdminOverviewResponse> {
  return cloudFetch(baseUrl, "GET", "/v1/admin/overview", { accessToken });
}

export function fetchAdminUsers(
  baseUrl: string,
  accessToken: string,
  params: {
    q?: string;
    plan?: string;
    filter?: string;
    sort?: string;
    dir?: string;
    page?: number;
    pageSize?: number;
  },
): Promise<AdminUsersResponse> {
  const sp = new URLSearchParams();
  if (params.q?.trim()) sp.set("q", params.q.trim());
  if (params.plan && params.plan !== "all") sp.set("plan", params.plan);
  if (params.filter && params.filter !== "all") sp.set("filter", params.filter);
  if (params.sort) sp.set("sort", params.sort);
  if (params.dir) sp.set("dir", params.dir);
  if (params.page) sp.set("page", String(params.page));
  if (params.pageSize) sp.set("pageSize", String(params.pageSize));
  const qs = sp.toString();
  return cloudFetch(
    baseUrl,
    "GET",
    `/v1/admin/users${qs ? `?${qs}` : ""}`,
    { accessToken },
  );
}

export function fetchAdminUserDetail(
  baseUrl: string,
  accessToken: string,
  accountId: string,
): Promise<AdminUserDetail> {
  return cloudFetch(
    baseUrl,
    "GET",
    `/v1/admin/users/${encodeURIComponent(accountId)}`,
    { accessToken },
  );
}

export function updateAdminUserEntitlement(
  baseUrl: string,
  accessToken: string,
  accountId: string,
  body: {
    plan: string;
    currentPeriodEnd?: string | null;
    overrideMaxOnlineHosts?: number | null;
    overrideMaxDevices?: number | null;
    overrideMonthlyRelayBytes?: number | null;
    reason?: string;
    confirmStripeOverride?: boolean;
  },
): Promise<AdminUserDetail> {
  return cloudFetch(
    baseUrl,
    "PUT",
    `/v1/admin/users/${encodeURIComponent(accountId)}/entitlement`,
    { accessToken, body },
  );
}

export function batchGrantAdminPlan(
  baseUrl: string,
  accessToken: string,
  body: {
    accountIds: string[];
    plan: string;
    currentPeriodEnd?: string | null;
    reason?: string;
  },
): Promise<AdminBatchGrantResponse> {
  return cloudFetch(baseUrl, "POST", "/v1/admin/users/batch-grant", {
    accessToken,
    body,
  });
}

export function resetAdminUserUsage(
  baseUrl: string,
  accessToken: string,
  accountId: string,
  reason?: string,
): Promise<AdminUserDetail> {
  return cloudFetch(
    baseUrl,
    "POST",
    `/v1/admin/users/${encodeURIComponent(accountId)}/reset-usage`,
    { accessToken, body: reason ? { reason } : {} },
  );
}

export function batchResetAdminUsage(
  baseUrl: string,
  accessToken: string,
  accountIds: string[],
  reason?: string,
): Promise<{ ok: boolean; updated: number }> {
  return cloudFetch(baseUrl, "POST", "/v1/admin/users/batch-reset-usage", {
    accessToken,
    body: { accountIds, reason },
  });
}

export function setAdminAccountStatus(
  baseUrl: string,
  accessToken: string,
  accountId: string,
  status: "active" | "suspended",
  reason?: string,
): Promise<AdminUserDetail> {
  return cloudFetch(
    baseUrl,
    "POST",
    `/v1/admin/users/${encodeURIComponent(accountId)}/status`,
    { accessToken, body: { status, reason } },
  );
}

export function disconnectAdminUserRelays(
  baseUrl: string,
  accessToken: string,
  accountId: string,
): Promise<{ ok: boolean }> {
  return cloudFetch(
    baseUrl,
    "POST",
    `/v1/admin/users/${encodeURIComponent(accountId)}/disconnect`,
    { accessToken },
  );
}

export function fetchAdminPlans(
  baseUrl: string,
  accessToken: string,
): Promise<{ plans: AdminPlanConfig[] }> {
  return cloudFetch(baseUrl, "GET", "/v1/admin/plans", { accessToken });
}

export function updateAdminPlanDefaults(
  baseUrl: string,
  accessToken: string,
  plan: string,
  body: {
    maxOnlineHosts: number;
    maxDevices: number;
    monthlyRelayBytes: number;
  },
): Promise<{ plan: AdminPlanConfig }> {
  return cloudFetch(
    baseUrl,
    "PUT",
    `/v1/admin/plans/${encodeURIComponent(plan)}`,
    { accessToken, body },
  );
}

export function fetchAdminAuditLogs(
  baseUrl: string,
  accessToken: string,
  page = 1,
  pageSize = 25,
): Promise<AdminAuditLogsResponse> {
  return cloudFetch(
    baseUrl,
    "GET",
    `/v1/admin/audit-logs?page=${page}&pageSize=${pageSize}`,
    { accessToken },
  );
}

export function fetchAdminReferrals(
  baseUrl: string,
  accessToken: string,
): Promise<AdminReferralOverview> {
  return cloudFetch(baseUrl, "GET", "/v1/admin/referrals", { accessToken });
}
