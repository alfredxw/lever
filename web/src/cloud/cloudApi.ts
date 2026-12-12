import {
  b64Encode,
  b64urlEncode,
  devicePoPMessage,
  deviceRegisterMessage,
  signEd25519,
  utf8Bytes,
  webQRProofMessage,
  type BrowserEd25519Identity,
  type EndorsableCloudDevice,
} from "./crypto";

export interface CloudAccount {
  id: string;
  email: string;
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
}

export interface CloudEntitlements {
  accountId: string;
  plan: string;
  status: string;
  maxOnlineHosts: number;
  maxDevices: number;
  monthlyRelayBytes: number;
  allowPremiumRelay: boolean;
  usedBytesIn: number;
  usedBytesOut: number;
  monthKey?: string;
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
  lastSeenAt?: string;
  createdAt: string;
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

export interface CloudConnectTicket {
  ticket: string;
  expiresAt: string;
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
  constructor(message: string, status: number) {
    super(message);
    this.status = status;
  }
}

export function normalizeOrigin(raw: string): string {
  return raw.trim().replace(/\/+$/, "");
}

async function cloudFetch<T>(
  baseUrl: string,
  method: string,
  path: string,
  opts: {
    accessToken?: string;
    identity?: BrowserEd25519Identity;
    body?: unknown;
    extraHeaders?: Record<string, string>;
    signal?: AbortSignal;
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

  const resp = await fetch(url, {
    method,
    headers,
    body: opts.body !== undefined ? rawBodyStr : undefined,
    signal: opts.signal,
  });
  const text = await resp.text();
  if (!resp.ok) {
    let msg = text;
    try {
      const parsed = JSON.parse(text);
      if (typeof parsed?.error === "string" && parsed.error) msg = parsed.error;
    } catch {
      /* keep raw text */
    }
    throw new CloudAPIError(msg || `HTTP ${resp.status}`, resp.status);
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
): Promise<{
  account: CloudAccount;
  session: CloudSessionTokens;
  entitlements: CloudEntitlements;
}> {
  return cloudFetch(baseUrl, "POST", "/v1/auth/email/verify", {
    body: { email, code },
  });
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
): Promise<{ account: CloudAccount; entitlements: CloudEntitlements }> {
  return cloudFetch(baseUrl, "GET", "/v1/me", { accessToken });
}

export async function revokeCloudDevice(
  baseUrl: string,
  accessToken: string,
  deviceId: string,
): Promise<void> {
  await cloudFetch(baseUrl, "DELETE", `/v1/devices/${encodeURIComponent(deviceId)}`, {
    accessToken,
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
