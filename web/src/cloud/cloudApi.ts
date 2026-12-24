import {
  b64Encode,
  b64urlEncode,
  devicePoPMessage,
  deviceRegisterMessage,
  sha256,
  signEd25519,
  utf8Bytes,
  webQRProofMessage,
  type BrowserEd25519Identity,
  type EndorsableCloudDevice,
} from "./crypto";

import type {
  CloudAccountAvatar,
  CloudReferralSummary,
} from "@/features/cloud/cloudStatusModel";

export interface CloudAccount {
  id: string;
  email: string;
  displayName?: string;
  avatar?: CloudAccountAvatar;
  status: string;
  policyVersion: number;
  rootInitialized: boolean;
  createdAt: string;
}

export interface CloudSessionTokens {
  sessionId: string;
  accessToken: string;
  refreshToken: string;
  accessExpiresAt: string;
  refreshExpiresAt: string;
  ephemeral?: boolean;
  maxExpiresAt?: string;
}

export interface CloudEntitlements {
  accountId: string;
  plan: string;
  status: string;
  provider?: string;
  planSource?: "free" | "stripe" | "manual" | "referral" | string;
  currentPeriodEnd?: string;
  referralProUntil?: string;
  maxOnlineHosts: number;
  maxDevices: number;
  monthlyRelayBytes: number;
  relayUnmetered?: boolean;
  allowPremiumRelay: boolean;
  usedBytesIn: number;
  usedBytesOut: number;
  monthKey?: string;
  checkoutEnabled?: boolean;
  maxCheckoutEnabled?: boolean;
  portalEnabled?: boolean;
}

export interface CloudDevice extends EndorsableCloudDevice {
  accountId: string;
  name: string;
  platform: string;
  relayRegion?: string;
  relayNodeId?: string;
  lanHints?: string[];
  customRelayUrl?: string;
  online: boolean;
  draining?: boolean;
  lastSeenAt?: string;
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

export interface CloudMeSessionMeta {
  id: string;
  deviceId?: string;
  ephemeral: boolean;
  maxExpiresAt?: string;
  freshPrimaryAuth: boolean;
}

export interface CloudWebPushState {
  enabled: boolean;
  endpoint?: string;
  notifyRequests: boolean;
  notifyAlerts?: boolean;
  notifyResults: boolean;
  notifyFailures: boolean;
}

export interface WebQRStartResponse {
  challengeId: string;
  pollSecret: string;
  expiresAt: string;
  qrLink: string;
}

export interface WebQRPollResponse {
  status: "pending" | "approved" | "expired";
  account?: CloudAccount;
  session?: CloudSessionTokens;
  entitlements?: CloudEntitlements;
  device?: CloudDevice;
}

export interface CloudAuthProviderInfo {
  id: string;
  name: string;
  webFlow: boolean;
  nativeIos?: boolean;
}

export interface CloudAuthProvidersResponse {
  emailOtp: boolean;
  oauth: CloudAuthProviderInfo[];
}

export interface CloudAuthIdentity {
  provider: string;
  email?: string;
  createdAt: string;
}

export interface CloudOAuthStartResponse {
  loginId: string;
  provider: string;
  authUrl: string;
  handoffMode: "redirect" | "poll";
  pollSecret?: string;
  expiresAt: string;
}

export interface CloudOAuthExchangeResponse {
  status: "pending" | "completed" | "failed" | "expired";
  intent?: "login" | "link" | "reauth";
  provider?: string;
  email?: string;
  error?: string;
  account?: CloudAccount;
  session?: CloudSessionTokens;
  entitlements?: CloudEntitlements;
}

export interface CloudConnectTicket {
  ticket: string;
  expiresAt: string;
  reusable?: boolean;
  relay: {
    id: string;
    region: string;
    endpoint: string;
    quicPort: number;
    tier: string;
  };
  targetHostPub: string;
  targetLanHints?: string[];
  customRelayUrl?: string;
  quotaExceeded: boolean;
}

export class CloudAPIError extends Error {
  readonly status: number;
  readonly code?: string;
  constructor(message: string, status: number, code?: string) {
    super(message);
    this.status = status;
    this.code = code;
  }
}

export function normalizeOrigin(raw: string): string {
  return raw.trim().replace(/\/+$/, "");
}

const DEFAULT_CLOUD_FETCH_TIMEOUT_MS = 15_000;

export async function cloudFetch<T>(
  baseUrl: string,
  method: string,
  path: string,
  opts: {
    accessToken?: string;
    identity?: BrowserEd25519Identity;
    body?: unknown;
    extraHeaders?: Record<string, string>;
    signal?: AbortSignal;
    timeoutMs?: number;
  } = {},
): Promise<T> {
  const url = `${normalizeOrigin(baseUrl)}${path}`;
  const rawBodyStr = opts.body !== undefined ? JSON.stringify(opts.body) : "";
  const bodyBytes = utf8Bytes(rawBodyStr);

  const headers: Record<string, string> = {
    Accept: "application/json",
    ...(opts.extraHeaders ?? {}),
  };
  if (opts.body !== undefined) {
    headers["Content-Type"] = "application/json";
  }
  if (opts.accessToken) {
    headers["Authorization"] = `Bearer ${opts.accessToken}`;
  }
  if (opts.identity) {
    const ts = Math.floor(Date.now() / 1000);
    const msg = await devicePoPMessage(method, path, opts.identity.deviceId, ts, bodyBytes);
    const sig = await signEd25519(opts.identity.privateKey, msg);
    headers["X-Lever-Device-ID"] = opts.identity.deviceId;
    headers["X-Lever-Timestamp"] = String(ts);
    headers["X-Lever-Signature"] = b64urlEncode(sig);
  }

  const timeoutMs = opts.timeoutMs ?? DEFAULT_CLOUD_FETCH_TIMEOUT_MS;
  const controller = new AbortController();
  const onCallerAbort = () => controller.abort(opts.signal?.reason);
  if (opts.signal) {
    if (opts.signal.aborted) {
      controller.abort(opts.signal.reason);
    } else {
      opts.signal.addEventListener("abort", onCallerAbort, { once: true });
    }
  }
  const timer =
    timeoutMs > 0
      ? setTimeout(() => {
          controller.abort(new DOMException("Cloud request timed out", "TimeoutError"));
        }, timeoutMs)
      : null;

  let resp: Response;
  let text: string;
  try {
    resp = await fetch(url, {
      method,
      headers,
      body: opts.body !== undefined ? rawBodyStr : undefined,
      signal: controller.signal,
    });
    text = await resp.text();
  } catch (err) {
    if (
      timer !== null &&
      controller.signal.aborted &&
      !opts.signal?.aborted
    ) {
      throw new Error("云端请求超时，请检查网络连接");
    }
    throw err;
  } finally {
    if (timer !== null) clearTimeout(timer);
    opts.signal?.removeEventListener("abort", onCallerAbort);
  }
  if (!resp.ok) {
    let msg = text;
    let code: string | undefined;
    try {
      const parsed = JSON.parse(text);
      if (typeof parsed?.error === "string" && parsed.error) msg = parsed.error;
      if (typeof parsed?.code === "string" && parsed.code) code = parsed.code;
    } catch {
      /* keep raw text */
    }
    throw new CloudAPIError(msg || `HTTP ${resp.status}`, resp.status, code);
  }
  if (!text) return undefined as T;
  return JSON.parse(text) as T;
}

export async function startWebQRLogin(
  baseUrl: string,
  identity: BrowserEd25519Identity,
  deviceName: string,
): Promise<WebQRStartResponse> {
  const ts = Math.floor(Date.now() / 1000);
  const sig = await signEd25519(
    identity.privateKey,
    webQRProofMessage(identity.deviceId, identity.publicKeyB64Url, ts),
  );
  return cloudFetch<WebQRStartResponse>(baseUrl, "POST", "/v1/auth/web-qr/start", {
    body: {
      deviceId: identity.deviceId,
      deviceName,
      publicKey: identity.publicKeyB64,
      timestamp: ts,
      proof: b64Encode(sig),
    },
  });
}

export async function pollWebQRLogin(
  baseUrl: string,
  challengeId: string,
  pollSecret: string,
  signal?: AbortSignal,
): Promise<WebQRPollResponse> {
  return cloudFetch<WebQRPollResponse>(
    baseUrl,
    "GET",
    `/v1/auth/web-qr/${encodeURIComponent(challengeId)}`,
    {
      extraHeaders: { "X-Lever-Poll-Secret": pollSecret },
      signal,
    },
  );
}

export async function startEmailOTP(
  baseUrl: string,
  email: string,
): Promise<{ challengeId: string; expiresIn: number }> {
  return cloudFetch(baseUrl, "POST", "/v1/auth/email/start", {
    body: { email },
  });
}

export async function verifyEmailOTP(
  baseUrl: string,
  email: string,
  code: string,
  referralCode?: string,
): Promise<{
  account: CloudAccount;
  session: CloudSessionTokens;
  entitlements: CloudEntitlements;
}> {
  return cloudFetch(baseUrl, "POST", "/v1/auth/email/verify", {
    body: {
      email,
      code,
      ...(referralCode?.trim() ? { referralCode: referralCode.trim() } : {}),
    },
  });
}

export async function generatePKCE(): Promise<{
  verifier: string;
  challenge: string;
}> {
  const bytes = new Uint8Array(new ArrayBuffer(32));
  crypto.getRandomValues(bytes);
  const verifier = b64urlEncode(bytes);
  const challenge = b64urlEncode(await sha256(utf8Bytes(verifier)));
  return { verifier, challenge };
}

export async function getAuthProviders(
  baseUrl: string,
  signal?: AbortSignal,
): Promise<CloudAuthProvidersResponse> {
  try {
    return await cloudFetch<CloudAuthProvidersResponse>(
      baseUrl,
      "GET",
      "/v1/auth/providers",
      { signal },
    );
  } catch (err) {
    if (err instanceof CloudAPIError && err.status === 404) {
      return { emailOtp: true, oauth: [] };
    }
    throw err;
  }
}

export async function startOAuthLogin(
  baseUrl: string,
  provider: string,
  params: {
    clientType: "web" | "desktop" | "cli" | "ios" | "android";
    handoffMode?: "redirect" | "poll";
    returnUrl?: string;
    codeChallenge?: string;
    intent?: "login" | "link" | "reauth";
    referralCode?: string;
    accessToken?: string;
  },
): Promise<CloudOAuthStartResponse> {
  return cloudFetch<CloudOAuthStartResponse>(
    baseUrl,
    "POST",
    `/v1/auth/oauth/${encodeURIComponent(provider)}/start`,
    {
      accessToken: params.accessToken,
      body: {
        clientType: params.clientType,
        handoffMode: params.handoffMode,
        returnUrl: params.returnUrl,
        codeChallenge: params.codeChallenge,
        intent: params.intent ?? "login",
        ...(params.referralCode?.trim()
          ? { referralCode: params.referralCode.trim() }
          : {}),
      },
    },
  );
}

export async function exchangeOAuthCode(
  baseUrl: string,
  code: string,
  codeVerifier: string,
): Promise<CloudOAuthExchangeResponse> {
  return cloudFetch<CloudOAuthExchangeResponse>(
    baseUrl,
    "POST",
    "/v1/auth/oauth/exchange",
    {
      body: { code, codeVerifier },
    },
  );
}

export async function listAuthIdentities(
  baseUrl: string,
  accessToken: string,
): Promise<CloudAuthIdentity[]> {
  const res = await cloudFetch<{ identities: CloudAuthIdentity[] }>(
    baseUrl,
    "GET",
    "/v1/auth/identities",
    { accessToken },
  );
  return res.identities ?? [];
}

export async function unlinkAuthIdentity(
  baseUrl: string,
  accessToken: string,
  provider: string,
): Promise<void> {
  await cloudFetch(
    baseUrl,
    "DELETE",
    `/v1/auth/identities/${encodeURIComponent(provider)}`,
    { accessToken },
  );
}

export async function refreshCloudSession(
  baseUrl: string,
  refreshToken: string,
): Promise<{ account: CloudAccount; session: CloudSessionTokens }> {
  return cloudFetch(baseUrl, "POST", "/v1/auth/refresh", {
    body: { refreshToken },
  });
}

export async function registerWebEphemeralDevice(
  baseUrl: string,
  accessToken: string,
  identity: BrowserEd25519Identity,
  accountId: string,
  deviceName: string,
): Promise<{ device: CloudDevice; endorsed: boolean }> {
  const ts = Math.floor(Date.now() / 1000);
  const sig = await signEd25519(
    identity.privateKey,
    deviceRegisterMessage(accountId, identity.deviceId, identity.publicKeyB64Url, "controller", ts),
  );
  return cloudFetch(baseUrl, "POST", "/v1/devices", {
    accessToken,
    body: {
      id: identity.deviceId,
      name: deviceName,
      platform: "web_ephemeral",
      role: "controller",
      publicKey: identity.publicKeyB64,
      timestamp: ts,
      proof: b64Encode(sig),
    },
  });
}

export async function listCloudDevices(
  baseUrl: string,
  accessToken: string,
): Promise<{ policyVersion: number; devices: CloudDevice[] }> {
  return cloudFetch(baseUrl, "GET", "/v1/devices", { accessToken });
}

export async function getCloudMe(
  baseUrl: string,
  accessToken: string,
): Promise<{
  account: CloudAccount;
  entitlements: CloudEntitlements;
  session?: CloudMeSessionMeta;
  isAdmin?: boolean;
}> {
  return cloudFetch(baseUrl, "GET", "/v1/me", { accessToken });
}

export async function updateCloudDevice(
  baseUrl: string,
  accessToken: string,
  deviceId: string,
  patch: { name?: string; draining?: boolean },
  identity?: BrowserEd25519Identity,
): Promise<{ device: CloudDevice }> {
  return cloudFetch(baseUrl, "PATCH", `/v1/devices/${encodeURIComponent(deviceId)}`, {
    accessToken,
    identity,
    body: patch,
  });
}

export async function revokeCloudDevice(
  baseUrl: string,
  accessToken: string,
  deviceId: string,
  identity?: BrowserEd25519Identity,
): Promise<void> {
  await cloudFetch(baseUrl, "DELETE", `/v1/devices/${encodeURIComponent(deviceId)}`, {
    accessToken,
    identity,
  });
}

export async function listCloudSessions(
  baseUrl: string,
  accessToken: string,
): Promise<CloudSessionInfo[]> {
  const res = await cloudFetch<{ sessions: CloudSessionInfo[] }>(
    baseUrl,
    "GET",
    "/v1/auth/sessions",
    { accessToken },
  );
  return res.sessions ?? [];
}

export async function revokeCloudSession(
  baseUrl: string,
  accessToken: string,
  sessionId: string,
  identity?: BrowserEd25519Identity,
): Promise<void> {
  await cloudFetch(
    baseUrl,
    "DELETE",
    `/v1/auth/sessions/${encodeURIComponent(sessionId)}`,
    { accessToken, identity },
  );
}

export async function revokeOtherCloudSessions(
  baseUrl: string,
  accessToken: string,
  identity?: BrowserEd25519Identity,
): Promise<{ ok: boolean; revoked: number }> {
  return cloudFetch(baseUrl, "POST", "/v1/auth/sessions/revoke-others", {
    accessToken,
    identity,
  });
}

export async function updateCloudProfile(
  baseUrl: string,
  accessToken: string,
  patch: {
    displayName?: string;
    avatar?: CloudAccountAvatar | null;
  },
): Promise<{ account: CloudAccount }> {
  return cloudFetch(baseUrl, "PATCH", "/v1/me", {
    accessToken,
    body: patch,
  });
}

export async function startCloudEmailChange(
  baseUrl: string,
  accessToken: string,
  email: string,
): Promise<{ challengeId: string; expiresIn: number }> {
  return cloudFetch(baseUrl, "POST", "/v1/account/email/start", {
    accessToken,
    body: { email },
  });
}

export async function confirmCloudEmailChange(
  baseUrl: string,
  accessToken: string,
  email: string,
  code: string,
): Promise<{ account: CloudAccount }> {
  return cloudFetch(baseUrl, "POST", "/v1/account/email/confirm", {
    accessToken,
    body: { email, code },
  });
}

export async function startCloudReauthEmail(
  baseUrl: string,
  accessToken: string,
): Promise<{ challengeId: string; email?: string; expiresIn: number }> {
  return cloudFetch(baseUrl, "POST", "/v1/auth/reauth/email/start", {
    accessToken,
  });
}

export async function verifyCloudReauthEmail(
  baseUrl: string,
  accessToken: string,
  code: string,
): Promise<{ ok: boolean; freshPrimaryAuth: boolean }> {
  return cloudFetch(baseUrl, "POST", "/v1/auth/reauth/email/verify", {
    accessToken,
    body: { code },
  });
}

export async function createCloudCheckout(
  baseUrl: string,
  accessToken: string,
  plan: string,
  successUrl?: string,
  cancelUrl?: string,
): Promise<{ url: string }> {
  return cloudFetch(baseUrl, "POST", "/v1/billing/checkout", {
    accessToken,
    body: { plan, successUrl, cancelUrl },
  });
}

export async function createCloudBillingPortal(
  baseUrl: string,
  accessToken: string,
  returnUrl?: string,
): Promise<{ url: string }> {
  return cloudFetch(baseUrl, "POST", "/v1/billing/portal", {
    accessToken,
    body: { returnUrl },
  });
}

export async function getCloudReferrals(
  baseUrl: string,
  accessToken: string,
): Promise<CloudReferralSummary> {
  return cloudFetch<CloudReferralSummary>(baseUrl, "GET", "/v1/referrals", {
    accessToken,
  });
}

export async function claimCloudReferral(
  baseUrl: string,
  accessToken: string,
  code: string,
): Promise<{
  ok: boolean;
  rewarded: boolean;
  referral?: CloudReferralSummary;
  entitlements?: CloudEntitlements;
}> {
  return cloudFetch(baseUrl, "POST", "/v1/referrals/claim", {
    accessToken,
    body: { code },
  });
}

export async function deleteCloudAccount(
  baseUrl: string,
  accessToken: string,
  identity?: BrowserEd25519Identity,
): Promise<void> {
  await cloudFetch(baseUrl, "DELETE", "/v1/account", {
    accessToken,
    identity,
  });
}

export async function getCloudWebPushVAPIDKey(
  baseUrl: string,
  accessToken: string,
): Promise<{ available: boolean; publicKey: string }> {
  return cloudFetch(baseUrl, "GET", "/v1/push/web/vapid-key", { accessToken });
}

export async function getCloudWebPushState(
  baseUrl: string,
  accessToken: string,
  identity: BrowserEd25519Identity,
): Promise<CloudWebPushState> {
  return cloudFetch(baseUrl, "GET", "/v1/push/web", { accessToken, identity });
}

export async function putCloudWebPushSubscription(
  baseUrl: string,
  accessToken: string,
  identity: BrowserEd25519Identity,
  body: {
    endpoint: string;
    keys: { p256dh: string; auth: string };
    locale?: string;
    notifyRequests?: boolean;
    notifyAlerts?: boolean;
    notifyResults?: boolean;
    notifyFailures?: boolean;
  },
): Promise<CloudWebPushState> {
  return cloudFetch(baseUrl, "PUT", "/v1/push/web", {
    accessToken,
    identity,
    body,
  });
}

export async function deleteCloudWebPushSubscription(
  baseUrl: string,
  accessToken: string,
  identity: BrowserEd25519Identity,
): Promise<{ enabled: boolean }> {
  return cloudFetch(baseUrl, "DELETE", "/v1/push/web", {
    accessToken,
    identity,
  });
}

export async function testCloudWebPush(
  baseUrl: string,
  accessToken: string,
  identity: BrowserEd25519Identity,
): Promise<{ ok: boolean }> {
  return cloudFetch(baseUrl, "POST", "/v1/push/web/test", {
    accessToken,
    identity,
  });
}

export async function logoutCloud(baseUrl: string, accessToken: string): Promise<void> {
  await cloudFetch(baseUrl, "POST", "/v1/auth/logout", { accessToken });
}

export async function mintWebE2EEConnectTicket(
  baseUrl: string,
  accessToken: string,
  identity: BrowserEd25519Identity,
  targetHostId: string,
): Promise<CloudConnectTicket> {
  return cloudFetch(baseUrl, "POST", "/v1/relay/connect-ticket", {
    accessToken,
    identity,
    body: {
      clientDeviceId: identity.deviceId,
      targetHostId,
      protocol: "web-e2ee-v1",
    },
  });
}
