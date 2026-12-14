import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { QRCodeSVG } from "qrcode.react";
import { toast } from "sonner";
import {
  Bell,
  Check,
  Copy,
  Flame,
  Laptop,
  Lock,
  LogOut,
  Monitor,
  Radio,
  RefreshCw,
  ShieldCheck,
  Smartphone,
  Trash2,
} from "lucide-react";
import App, {
  type HubPrimaryPage,
  type HubWorkbenchHost,
} from "@/App";
import {
  bindMobileNodeRequests,
  bindNodeBlobFetcher,
  clearPeerCache,
  setApiWebSocketFactory,
} from "@/api/client";
import {
  createHostRuntime,
  HostProvider,
  HostRegistryProvider,
  sameHostList,
  type HostRuntime,
} from "@/api/hostContext";
import type { Device, NodeDescriptor } from "@/api/hub.gen";
import type { NodeOverview } from "@/features/nodes/nodes";
import {
  disconnectRealtimePath,
  setRealtimeWebSocketFactory,
} from "@/api/realtime";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Empty,
  EmptyDescription,
  EmptyHeader,
  EmptyTitle,
} from "@/components/ui/empty";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import {
  ICON_RAIL_WIDTH,
  NAVIGATION_MAX_WIDTH,
  WorkbenchShell,
  type NavigationSizing,
} from "@/components/workbench/PrimaryNavigation";
import { NavigationSplitFooter } from "@/components/workbench/NavigationSplitFooter";
import { SecondarySidebar } from "@/components/workbench/SecondarySidebar";
import {
  cloudUsagePercent,
  cloudUsedBytes,
  emailHandle,
  emailInitial,
  formatCloudBytes,
  type CloudVisualState,
} from "@/features/cloud/cloudStatusModel";
import {
  chatFontSizes,
  chatWidths,
  sendShortcuts,
  usePreferences,
} from "@/features/settings/Preferences";
import { isMac } from "@/features/settings/shortcuts";
import {
  SettingsChoiceRow,
  SettingsGroup,
  SettingsRow,
} from "@/features/settings/SettingsControls";
import { useTheme, type Theme } from "@/hooks/useTheme";
import { isWebPushSupported } from "@/hub/webPush";
import { HubNavIcon, LeverMark } from "@/hub/ui";
import i18n, {
  changeLanguage,
  languages,
  useLanguagePreference,
} from "@/i18n";
import { copyTextToClipboard } from "@/lib/clipboard";
import { cn } from "@/lib/utils";
import {
  CloudAPIError,
  exchangeOAuthCode,
  generatePKCE,
  getAuthProviders,
  getCloudMe,
  getCloudWebPushState,
  listAuthIdentities,
  listCloudDevices,
  listCloudSessions,
  logoutCloud,
  mintWebE2EEConnectTicket,
  normalizeOrigin,
  pollWebQRLogin,
  refreshCloudSession,
  registerWebEphemeralDevice,
  revokeCloudDevice,
  revokeCloudSession,
  startEmailOTP,
  startOAuthLogin,
  startWebQRLogin,
  testCloudWebPush,
  unlinkAuthIdentity,
  updateCloudDevice,
  verifyEmailOTP,
  type CloudAccount,
  type CloudAuthProviderInfo,
  type CloudDevice,
  type CloudEntitlements,
  type CloudSessionTokens,
  type WebQRStartResponse,
} from "./cloudApi";
import {
  OAuthProviderButtons,
  OAuthProviderIcon,
  oauthProviderLabel,
} from "./OAuthProviderButtons";
import {
  clearCloudPushSealKeys,
  disableCloudBrowserWebPush,
  enableCloudBrowserWebPush,
  syncCloudPushKeyToHost,
  updateCloudBrowserWebPushPrefs,
} from "./webPush";
import {
  b64Decode,
  b64urlDecode,
  generateBrowserIdentity,
  restoreBrowserIdentity,
  serializeBrowserIdentity,
  verifyEndorsementChain,
  type BrowserEd25519Identity,
  type SerializedBrowserIdentity,
} from "./crypto";
import {
  WebE2EEHostSession,
  type WebE2EEStatus,
} from "./webE2EESession";
import { WebE2EERouter } from "./webE2EERouter";

const DEFAULT_CONTROL_PLANE = "https://api.lever.wang";
const STORAGE_KEY = "lever.cloud.web.session.v1";
const OAUTH_PENDING_KEY = "lever.cloud.oauth.pending.v1";
const MAX_EAGER_CLOUD_TUNNELS = 8;

interface PendingWebOAuth {
  controlPlaneUrl: string;
  verifier: string;
  ephemeral: boolean;
  provider: string;
}

type LoginTab = "qr" | "email" | "relay";

interface PersistedCloudSession {
  mode: "cloud";
  ephemeral: boolean;
  controlPlaneUrl: string;
  identity: SerializedBrowserIdentity;
  account: CloudAccount;
  session: CloudSessionTokens;
  entitlements?: CloudEntitlements;
  pinnedRootPubB64?: string;
  activeHostId?: string;
  deviceName: string;
}

interface PersistedStandaloneSession {
  mode: "standalone";
  ephemeral: boolean;
  identity: SerializedBrowserIdentity;
  relayEndpoint: string;
  relaySecret: string;
  hostId: string;
  hostPubB64: string;
  hostName?: string;
  pairCode?: string;
  grant?: string;
  deviceName: string;
}

type PersistedWebSession = PersistedCloudSession | PersistedStandaloneSession;

function detectBrowserName(): string {
  if (typeof navigator === "undefined") return "Web Browser";
  const ua = navigator.userAgent;
  const browser = ua.includes("Edg/")
    ? "Edge"
    : ua.includes("Chrome/")
      ? "Chrome"
      : ua.includes("Firefox/")
        ? "Firefox"
        : ua.includes("Safari/")
          ? "Safari"
          : "Browser";
  const os = ua.includes("Mac OS")
    ? "macOS"
    : ua.includes("Windows")
      ? "Windows"
      : ua.includes("Linux")
        ? "Linux"
        : ua.includes("iPhone") || ua.includes("iPad")
          ? "iOS"
          : ua.includes("Android")
            ? "Android"
            : "";
  return os ? `${browser} on ${os}` : browser;
}

function initialControlPlaneUrl(): string {
  if (typeof window === "undefined") return DEFAULT_CONTROL_PLANE;
  const fromQuery = new URLSearchParams(window.location.search).get("cp")?.trim();
  if (fromQuery) return normalizeOrigin(fromQuery);
  return DEFAULT_CONTROL_PLANE;
}

function loadPersistedSession(): PersistedWebSession | null {
  try {
    const raw = sessionStorage.getItem(STORAGE_KEY) || localStorage.getItem(STORAGE_KEY);
    if (!raw) return null;
    return JSON.parse(raw) as PersistedWebSession;
  } catch {
    return null;
  }
}

function savePersistedSession(data: PersistedWebSession) {
  try {
    sessionStorage.removeItem(STORAGE_KEY);
    localStorage.removeItem(STORAGE_KEY);
    const target = data.ephemeral ? sessionStorage : localStorage;
    target.setItem(STORAGE_KEY, JSON.stringify(data));
  } catch {
    /* private mode quota fallback */
  }
}

function clearPersistedSession() {
  try {
    sessionStorage.removeItem(STORAGE_KEY);
    localStorage.removeItem(STORAGE_KEY);
  } catch {
    /* ignore */
  }
}

function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB"];
  let v = bytes;
  let i = 0;
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024;
    i++;
  }
  return `${v >= 10 || i === 0 ? v.toFixed(0) : v.toFixed(1)} ${units[i]}`;
}

function decodePubKeyFlexible(raw: string): Uint8Array<ArrayBuffer> {
  const s = raw.trim();
  if (!s) throw new Error("请输入目标主机 Ed25519 公钥");
  const bytes = s.includes("-") || s.includes("_") || !s.includes("=")
    ? b64urlDecode(s)
    : b64Decode(s);
  if (bytes.byteLength !== 32) {
    throw new Error("目标主机公钥长度无效（应为 32 字节 Ed25519 公钥）");
  }
  return bytes;
}

function parsePairLinkIntoFields(raw: string): {
  hostId?: string;
  hostPub?: string;
  code?: string;
  hostName?: string;
} | null {
  try {
    const u = new URL(raw.trim());
    if (u.protocol !== "leverdevice:") return null;
    const hostId = u.searchParams.get("host") || u.searchParams.get("id") || undefined;
    const hostPub = u.searchParams.get("pub") || undefined;
    const code = u.searchParams.get("code") || undefined;
    const hostName = u.searchParams.get("name") || undefined;
    if (!hostId && !hostPub && !code) return null;
    return { hostId, hostPub, code, hostName };
  } catch {
    return null;
  }
}

export function CloudWorkbenchApp() {
  const { theme, setTheme } = useTheme();
  const [stored, setStored] = useState<PersistedWebSession | null>(() => loadPersistedSession());
  const [identity, setIdentity] = useState<BrowserEd25519Identity | null>(null);
  const [restoring, setRestoring] = useState<boolean>(() => stored !== null);

  useEffect(() => {
    if (!stored) {
      setIdentity(null);
      setRestoring(false);
      return;
    }
    let cancelled = false;
    setRestoring(true);
    restoreBrowserIdentity(stored.identity)
      .then((id) => {
        if (!cancelled) {
          setIdentity(id);
          setRestoring(false);
        }
      })
      .catch(() => {
        if (!cancelled) {
          clearPersistedSession();
          setStored(null);
          setIdentity(null);
          setRestoring(false);
        }
      });
    return () => {
      cancelled = true;
    };
  }, [stored?.identity.deviceId, stored?.identity.pkcs8B64]);

  const handleAuthenticated = useCallback(
    (next: PersistedWebSession, nextIdentity: BrowserEd25519Identity) => {
      savePersistedSession(next);
      setIdentity(nextIdentity);
      setStored(next);
    },
    [],
  );

  const handleBurnLogout = useCallback(async () => {
    const cur = stored;
    bindMobileNodeRequests(undefined);
    bindNodeBlobFetcher(undefined);
    setApiWebSocketFactory(undefined);
    setRealtimeWebSocketFactory(null);
    clearPersistedSession();
    setStored(null);
    setIdentity(null);
    if (cur?.mode === "cloud") {
      try {
        await revokeCloudDevice(cur.controlPlaneUrl, cur.session.accessToken, cur.identity.deviceId);
      } catch {
        /* best-effort revoke */
      }
      try {
        await logoutCloud(cur.controlPlaneUrl, cur.session.accessToken);
      } catch {
        /* best-effort logout */
      }
    }
    toast.success("已退出并彻底清除本浏览器临时密钥");
  }, [stored]);

  const handleUpdatePersisted = useCallback((next: PersistedWebSession) => {
    savePersistedSession(next);
    setStored(next);
  }, []);

  if (restoring) {
    return (
      <div className="flex min-h-screen items-center justify-center bg-(--canvas-background) text-sm text-muted-foreground">
        正在恢复加密会话…
      </div>
    );
  }

  if (!stored || !identity) {
    return <CloudLoginView onAuthenticated={handleAuthenticated} />;
  }

  return (
    <AuthenticatedCloudWorkbench
      persisted={stored}
      identity={identity}
      theme={theme}
      onThemeChange={setTheme}
      onUpdatePersisted={handleUpdatePersisted}
      onBurnLogout={handleBurnLogout}
    />
  );
}

// ============================================================================
// Login View: QR Temporary Login (default) · Email OTP · Standalone Blind Relay
// ============================================================================

function CloudLoginView({
  onAuthenticated,
}: {
  onAuthenticated: (
    session: PersistedWebSession,
    identity: BrowserEd25519Identity,
  ) => void;
}) {
  const [tab, setTab] = useState<LoginTab>("qr");
  const [ephemeral, setEphemeral] = useState(true);
  const [controlPlaneUrl, setControlPlaneUrl] = useState(initialControlPlaneUrl);
  const [showAdvanced, setShowAdvanced] = useState(false);
  const [error, setError] = useState("");
  const deviceName = useMemo(() => detectBrowserName(), []);

  // --- Tab 1: QR Temporary Login ---
  const qrIdentityRef = useRef<BrowserEd25519Identity | null>(null);
  const [qrChallenge, setQrChallenge] = useState<WebQRStartResponse | null>(null);
  const [qrLoading, setQrLoading] = useState(false);
  const [qrRemainingSec, setQrRemainingSec] = useState(0);
  const [copiedLink, setCopiedLink] = useState(false);

  const startFreshQR = useCallback(async () => {
    setError("");
    setQrLoading(true);
    try {
      const id = await generateBrowserIdentity();
      qrIdentityRef.current = id;
      const res = await startWebQRLogin(controlPlaneUrl, id, deviceName);
      setQrChallenge(res);
      const sec = Math.max(0, Math.floor((Date.parse(res.expiresAt) - Date.now()) / 1000));
      setQrRemainingSec(sec);
    } catch (e) {
      setQrChallenge(null);
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setQrLoading(false);
    }
  }, [controlPlaneUrl, deviceName]);

  useEffect(() => {
    if (tab !== "qr") return;
    if (!qrChallenge && !qrLoading) {
      void startFreshQR();
    }
  }, [tab, qrChallenge, qrLoading, startFreshQR]);

  // Countdown + 2s polling while QR challenge is active
  useEffect(() => {
    if (tab !== "qr" || !qrChallenge) return;
    const ctrl = new AbortController();
    const tick = setInterval(() => {
      const sec = Math.max(0, Math.floor((Date.parse(qrChallenge.expiresAt) - Date.now()) / 1000));
      setQrRemainingSec(sec);
    }, 1000);
    const poll = setInterval(async () => {
      try {
        const res = await pollWebQRLogin(
          controlPlaneUrl,
          qrChallenge.challengeId,
          qrChallenge.pollSecret,
          ctrl.signal,
        );
        if (res.status === "expired") {
          setQrRemainingSec(0);
          clearInterval(poll);
          return;
        }
        if (res.status === "approved" && res.account && res.session && qrIdentityRef.current) {
          clearInterval(poll);
          const id = qrIdentityRef.current;
          onAuthenticated(
            {
              mode: "cloud",
              ephemeral,
              controlPlaneUrl: normalizeOrigin(controlPlaneUrl),
              identity: serializeBrowserIdentity(id),
              account: res.account,
              session: res.session,
              entitlements: res.entitlements,
              deviceName,
            },
            id,
          );
        }
      } catch {
        /* transient poll error; keep polling */
      }
    }, 2000);
    return () => {
      ctrl.abort();
      clearInterval(tick);
      clearInterval(poll);
    };
  }, [tab, qrChallenge, controlPlaneUrl, ephemeral, deviceName, onAuthenticated]);

  // --- Tab 2: Account Login (OAuth + Email OTP) ---
  const [email, setEmail] = useState("");
  const [otpCode, setOtpCode] = useState("");
  const [otpSent, setOtpSent] = useState(false);
  const [busy, setBusy] = useState(false);
  const [oauthProviders, setOauthProviders] = useState<CloudAuthProviderInfo[]>([]);
  const [oauthBusyProvider, setOauthBusyProvider] = useState<string | null>(null);

  useEffect(() => {
    const ctrl = new AbortController();
    getAuthProviders(controlPlaneUrl, ctrl.signal)
      .then((res) => {
        if (!ctrl.signal.aborted) {
          setOauthProviders((res.oauth ?? []).filter((p) => p.webFlow));
        }
      })
      .catch(() => {
        if (!ctrl.signal.aborted) {
          setOauthProviders([]);
        }
      });
    return () => ctrl.abort();
  }, [controlPlaneUrl]);

  // Complete browser redirect OAuth callback (?oauth_code=... or ?oauth_error=...).
  useEffect(() => {
    if (typeof window === "undefined") return;
    const params = new URLSearchParams(window.location.search);
    const oauthCode = params.get("oauth_code")?.trim() ?? "";
    const oauthErr = params.get("oauth_error")?.trim() ?? "";
    const returnedProvider = params.get("provider")?.trim() ?? "";
    if (!oauthCode && !oauthErr) return;

    // Immediately strip one-time OAuth query parameters from browser history.
    params.delete("oauth_code");
    params.delete("oauth_error");
    params.delete("provider");
    params.delete("intent");
    params.delete("state");
    const nextSearch = params.toString();
    const cleanedUrl = `${window.location.pathname}${nextSearch ? `?${nextSearch}` : ""}${window.location.hash}`;
    window.history.replaceState(null, "", cleanedUrl);

    setTab("email");
    let pending: PendingWebOAuth | null = null;
    try {
      const raw = sessionStorage.getItem(OAUTH_PENDING_KEY);
      sessionStorage.removeItem(OAUTH_PENDING_KEY);
      if (raw) pending = JSON.parse(raw) as PendingWebOAuth;
    } catch {
      pending = null;
    }

    if (oauthErr) {
      setError(oauthErr);
      return;
    }
    if (!pending?.verifier) {
      setError("登录状态已失效，请重新发起授权登录");
      return;
    }

    let cancelled = false;
    setBusy(true);
    setOauthBusyProvider(pending.provider || returnedProvider || "oauth");
    (async () => {
      try {
        const cp = normalizeOrigin(pending.controlPlaneUrl || controlPlaneUrl);
        const res = await exchangeOAuthCode(cp, oauthCode, pending.verifier);
        if (cancelled) return;
        if (!res.account || !res.session) {
          throw new Error(res.error || "授权响应缺少账号或会话信息");
        }
        const id = await generateBrowserIdentity();
        await registerWebEphemeralDevice(
          cp,
          res.session.accessToken,
          id,
          res.account.id,
          deviceName,
        );
        if (cancelled) return;
        onAuthenticated(
          {
            mode: "cloud",
            ephemeral: pending.ephemeral,
            controlPlaneUrl: cp,
            identity: serializeBrowserIdentity(id),
            account: res.account,
            session: res.session,
            entitlements: res.entitlements,
            deviceName,
          },
          id,
        );
      } catch (e) {
        if (!cancelled) {
          setError(e instanceof Error ? e.message : String(e));
        }
      } finally {
        if (!cancelled) {
          setBusy(false);
          setOauthBusyProvider(null);
        }
      }
    })();

    return () => {
      cancelled = true;
    };
  }, [controlPlaneUrl, deviceName, onAuthenticated]);

  const handleStartOAuth = async (provider: string) => {
    setError("");
    setBusy(true);
    setOauthBusyProvider(provider);
    try {
      const cp = normalizeOrigin(controlPlaneUrl);
      const { verifier, challenge } = await generatePKCE();
      const returnUrl = `${window.location.origin}${window.location.pathname}`;
      const started = await startOAuthLogin(cp, provider, {
        clientType: "web",
        handoffMode: "redirect",
        returnUrl,
        codeChallenge: challenge,
        intent: "login",
      });
      const pending: PendingWebOAuth = {
        controlPlaneUrl: cp,
        verifier,
        ephemeral,
        provider,
      };
      sessionStorage.setItem(OAUTH_PENDING_KEY, JSON.stringify(pending));
      window.location.assign(started.authUrl);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
      setBusy(false);
      setOauthBusyProvider(null);
    }
  };

  const handleSendOtp = async () => {
    setError("");
    setBusy(true);
    try {
      await startEmailOTP(controlPlaneUrl, email.trim());
      setOtpSent(true);
      toast.success("验证码已发送到邮箱");
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const handleVerifyOtp = async () => {
    setError("");
    setBusy(true);
    try {
      const auth = await verifyEmailOTP(controlPlaneUrl, email.trim(), otpCode.trim());
      const id = await generateBrowserIdentity();
      await registerWebEphemeralDevice(
        controlPlaneUrl,
        auth.session.accessToken,
        id,
        auth.account.id,
        deviceName,
      );
      onAuthenticated(
        {
          mode: "cloud",
          ephemeral,
          controlPlaneUrl: normalizeOrigin(controlPlaneUrl),
          identity: serializeBrowserIdentity(id),
          account: auth.account,
          session: auth.session,
          entitlements: auth.entitlements,
          deviceName,
        },
        id,
      );
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  // --- Tab 3: Standalone Blind Relay ---
  const [relayEndpoint, setRelayEndpoint] = useState("");
  const [relaySecret, setRelaySecret] = useState("");
  const [pairLink, setPairLink] = useState("");
  const [hostId, setHostId] = useState("");
  const [hostPub, setHostPub] = useState("");
  const [pairCode, setPairCode] = useState("");

  const handleStandaloneConnect = async () => {
    setError("");
    setBusy(true);
    try {
      const ep = normalizeOrigin(relayEndpoint);
      if (!ep || !relaySecret.trim()) {
        throw new Error("请填写独立盲中继地址与访问密钥");
      }
      if (!hostId.trim() || !hostPub.trim() || !pairCode.trim()) {
        throw new Error("请粘贴电脑端配对链接，或填写目标主机 ID、公钥与一次性配对码");
      }
      const pubBytes = decodePubKeyFlexible(hostPub);
      const id = await generateBrowserIdentity();
      onAuthenticated(
        {
          mode: "standalone",
          ephemeral,
          identity: serializeBrowserIdentity(id),
          relayEndpoint: ep,
          relaySecret: relaySecret.trim(),
          hostId: hostId.trim(),
          hostPubB64: btoa(String.fromCharCode(...pubBytes)),
          pairCode: pairCode.trim(),
          deviceName,
        },
        id,
      );
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const mm = String(Math.floor(qrRemainingSec / 60)).padStart(2, "0");
  const ss = String(qrRemainingSec % 60).padStart(2, "0");

  return (
    <div className="flex min-h-screen flex-col items-center justify-center bg-(--canvas-background) px-4 py-10 text-foreground">
      <div className="panel-surface w-full max-w-[440px] rounded-2xl border border-(--surface-border) p-6 shadow-sm">
        <div className="mb-5 flex flex-col items-center text-center">
          <div className="mb-3">
            <LeverMark size={44} />
          </div>
          <h1 className="text-[20px] font-semibold tracking-tight">Lever Web</h1>
          <p className="mt-1 text-xs text-muted-foreground">
            零知识端到端加密工作台 · 陌生电脑免装客户端即开即用
          </p>
        </div>

        <ToggleGroup
          type="single"
          variant="segmented"
          size="sm"
          value={tab}
          onValueChange={(v) => {
            if (v) {
              setTab(v as LoginTab);
              setError("");
            }
          }}
          className="mb-5 w-full"
        >
          <ToggleGroupItem value="qr" className="flex-1">
            扫码临时登录
          </ToggleGroupItem>
          <ToggleGroupItem value="email" className="flex-1">
            {oauthProviders.length > 0 ? "账号登录" : "邮箱验证码"}
          </ToggleGroupItem>
          <ToggleGroupItem value="relay" className="flex-1">
            自部署盲中继
          </ToggleGroupItem>
        </ToggleGroup>

        {error && (
          <div className="mb-4 rounded-lg border border-destructive/30 bg-destructive/10 px-3 py-2 text-xs text-destructive">
            {error}
          </div>
        )}

        {tab === "qr" && (
          <div className="flex flex-col items-center gap-4">
            <div className="relative flex size-[216px] items-center justify-center rounded-xl border border-(--surface-border) bg-white p-3">
              {qrLoading ? (
                <span className="text-xs text-neutral-500">正在生成加密二维码…</span>
              ) : qrChallenge && qrRemainingSec > 0 ? (
                <QRCodeSVG
                  value={qrChallenge.qrLink}
                  size={190}
                  bgColor="#ffffff"
                  fgColor="#111111"
                  level="M"
                />
              ) : (
                <div className="flex flex-col items-center gap-2 text-center">
                  <span className="text-xs text-neutral-600">二维码已过期</span>
                  <Button size="sm" variant="outline" onClick={() => void startFreshQR()}>
                    <RefreshCw data-icon="inline-start" />
                    刷新二维码
                  </Button>
                </div>
              )}
            </div>

            <div className="text-center text-xs leading-relaxed text-muted-foreground">
              <p>使用已登录的手机 Lever「扫码」或桌面端「Lever Cloud」批准登录</p>
              <p className="mt-0.5 tabular-nums">
                {qrChallenge && qrRemainingSec > 0
                  ? `等待批准 · 有效期 ${mm}:${ss} · 批准后 7 天自动失效`
                  : "无需在本机输入密码或打开邮箱"}
              </p>
            </div>

            <div className="flex w-full items-center gap-2">
              <Button
                type="button"
                variant="outline"
                size="sm"
                className="flex-1"
                disabled={!qrChallenge || qrRemainingSec <= 0}
                onClick={async () => {
                  if (!qrChallenge) return;
                  await copyTextToClipboard(qrChallenge.qrLink);
                  setCopiedLink(true);
                  toast.success("已复制临时授权链接，可粘贴到桌面端批准");
                  setTimeout(() => setCopiedLink(false), 2000);
                }}
              >
                {copiedLink ? (
                  <Check data-icon="inline-start" />
                ) : (
                  <Copy data-icon="inline-start" />
                )}
                复制授权链接
              </Button>
              <Button
                type="button"
                variant="ghost"
                size="sm"
                disabled={qrLoading}
                onClick={() => void startFreshQR()}
              >
                <RefreshCw data-icon="inline-start" />
                刷新
              </Button>
            </div>
          </div>
        )}

        {tab === "email" && (
          <div className="flex flex-col gap-3">
            {oauthProviders.length > 0 && (
              <>
                <OAuthProviderButtons
                  providers={oauthProviders}
                  layout="stack"
                  activeProvider={oauthBusyProvider}
                  disabled={busy}
                  onSelect={(provider) => void handleStartOAuth(provider)}
                />
                {oauthBusyProvider && (
                  <p className="text-center text-xs text-muted-foreground">
                    正在完成 {oauthProviderLabel(oauthBusyProvider)} 登录…
                  </p>
                )}
                <div className="flex items-center gap-3 text-[11.5px] text-muted-foreground">
                  <span className="h-px flex-1 bg-border" />
                  <span>或使用邮箱验证码</span>
                  <span className="h-px flex-1 bg-border" />
                </div>
              </>
            )}
            <Input
              type="email"
              placeholder="输入 Lever Cloud 邮箱地址"
              value={email}
              onChange={(e) => setEmail(e.target.value)}
              disabled={busy}
            />
            {!otpSent ? (
              <Button
                type="button"
                disabled={!email.trim() || busy}
                onClick={() => void handleSendOtp()}
              >
                {busy ? "发送中…" : "发送 6 位验证码"}
              </Button>
            ) : (
              <>
                <Input
                  inputMode="numeric"
                  placeholder="输入 6 位邮箱验证码"
                  value={otpCode}
                  onChange={(e) => setOtpCode(e.target.value)}
                  disabled={busy}
                  className="font-mono tracking-widest"
                />
                <div className="flex items-center gap-2">
                  <Button
                    type="button"
                    className="flex-1"
                    disabled={otpCode.trim().length < 6 || busy}
                    onClick={() => void handleVerifyOtp()}
                  >
                    {busy ? "验证中…" : "验证并登录"}
                  </Button>
                  <Button
                    type="button"
                    variant="ghost"
                    disabled={busy}
                    onClick={() => void handleSendOtp()}
                  >
                    重发
                  </Button>
                </div>
              </>
            )}
            <p className="text-xs leading-relaxed text-muted-foreground">
              登录后需在已有手机或电脑端点击一次「背书」，以签发 7 天临时端到端访问权限。
            </p>
          </div>
        )}

        {tab === "relay" && (
          <div className="flex flex-col gap-2.5">
            <Input
              placeholder="盲中继地址，如 https://relay.example.com"
              value={relayEndpoint}
              onChange={(e) => setRelayEndpoint(e.target.value)}
              disabled={busy}
              className="font-mono text-xs"
            />
            <Input
              type="password"
              placeholder="独立盲中继访问密钥（LEVER_RELAY_SECRET）"
              value={relaySecret}
              onChange={(e) => setRelaySecret(e.target.value)}
              disabled={busy}
              className="font-mono text-xs"
            />
            <Input
              placeholder="粘贴电脑端配对链接（自动填充下方三项）"
              value={pairLink}
              onChange={(e) => {
                const val = e.target.value;
                setPairLink(val);
                const parsed = parsePairLinkIntoFields(val);
                if (parsed) {
                  if (parsed.hostId) setHostId(parsed.hostId);
                  if (parsed.hostPub) setHostPub(parsed.hostPub);
                  if (parsed.code) setPairCode(parsed.code);
                }
              }}
              disabled={busy}
              className="font-mono text-xs"
            />
            <div className="grid grid-cols-2 gap-2">
              <Input
                placeholder="目标主机 ID"
                value={hostId}
                onChange={(e) => setHostId(e.target.value)}
                disabled={busy}
                className="font-mono text-xs"
              />
              <Input
                placeholder="一次性配对码"
                value={pairCode}
                onChange={(e) => setPairCode(e.target.value)}
                disabled={busy}
                className="font-mono text-xs"
              />
            </div>
            <Input
              placeholder="目标主机 Ed25519 公钥（Base64 / Base64URL）"
              value={hostPub}
              onChange={(e) => setHostPub(e.target.value)}
              disabled={busy}
              className="font-mono text-xs"
            />
            <Button
              type="button"
              disabled={busy || !relayEndpoint.trim() || !relaySecret.trim() || !hostId.trim()}
              onClick={() => void handleStandaloneConnect()}
            >
              {busy ? "建立加密通道中…" : "建立端到端加密连接"}
            </Button>
          </div>
        )}

        <div className="mt-5 flex items-center justify-between border-t border-(--surface-border) pt-4">
          <div className="pr-3">
            <div className="text-[13px] font-medium">关闭标签页即清除密钥</div>
            <div className="text-[11.5px] text-muted-foreground">
              {ephemeral ? "仅保存在本次标签页内存，适合陌生电脑" : "本机免登录保留最多 7 天"}
            </div>
          </div>
          <Switch checked={ephemeral} onCheckedChange={setEphemeral} />
        </div>

        {tab !== "relay" && (
          <div className="mt-3 flex flex-col gap-2">
            <button
              type="button"
              className="self-start text-[11.5px] text-muted-foreground transition-colors hover:text-foreground"
              onClick={() => setShowAdvanced((v) => !v)}
            >
              {showAdvanced ? "收起控制面地址" : "自定义 Lever Cloud 控制面地址"}
            </button>
            {showAdvanced && (
              <div className="flex items-center gap-2">
                <Input
                  value={controlPlaneUrl}
                  onChange={(e) => setControlPlaneUrl(e.target.value)}
                  placeholder={DEFAULT_CONTROL_PLANE}
                  className="font-mono text-xs"
                />
                {tab === "qr" && (
                  <Button size="sm" variant="outline" onClick={() => void startFreshQR()}>
                    应用
                  </Button>
                )}
              </div>
            )}
          </div>
        )}
      </div>

      <div className="mt-4 flex items-center gap-1.5 text-[11.5px] text-muted-foreground">
        <Lock className="size-3.5" aria-hidden="true" />
        <span>WebCrypto P-256 ECDH + AES-256-GCM + Ed25519 主机公钥钉扎</span>
      </div>
    </div>
  );
}

// ============================================================================
// Authenticated Workbench: Reuses Lever's Full Desktop/Hub `<App hub={...} />`
// ============================================================================

interface CloudTunnelEntry {
  status: WebE2EEStatus | "offline";
  error?: string;
  device?: Device;
}

interface CloudTargetSpec {
  hostId: string;
  publicKey: string;
  name: string;
}

function AuthenticatedCloudWorkbench({
  persisted,
  identity,
  theme,
  onThemeChange,
  onUpdatePersisted,
  onBurnLogout,
}: {
  persisted: PersistedWebSession;
  identity: BrowserEd25519Identity;
  theme: Theme;
  onThemeChange: (next: Theme) => void;
  onUpdatePersisted: (next: PersistedWebSession) => void;
  onBurnLogout: () => Promise<void>;
}) {
  const qc = useQueryClient();
  const { t } = useTranslation();
  const { preferences, updatePreferences } = usePreferences();
  const languagePreference = useLanguagePreference();
  const [section, setSection] = useState<HubPrimaryPage>("agents");
  const [sidebarOpen, setSidebarOpen] = useState(true);
  const [accountMenuOpen, setAccountMenuOpen] = useState(false);
  const [tunnels, setTunnels] = useState<Record<string, CloudTunnelEntry>>({});
  const [manualHostIds, setManualHostIds] = useState<string[]>([]);
  const [editingDeviceId, setEditingDeviceId] = useState<string | undefined>();
  const [confirmRevokeDeviceId, setConfirmRevokeDeviceId] = useState<
    string | undefined
  >();
  const [deviceBusyId, setDeviceBusyId] = useState<string | undefined>();
  const [webPushBusy, setWebPushBusy] = useState(false);
  const syncedPushHostsRef = useRef<Map<string, string>>(new Map());

  const routerRef = useRef<WebE2EERouter | null>(null);
  if (!routerRef.current) routerRef.current = new WebE2EERouter();
  const sessionsRef = useRef<
    Map<string, { session: WebE2EEHostSession; publicKey: string }>
  >(new Map());
  const hostRuntimesRef = useRef<Map<string, HostRuntime>>(new Map());
  const tunnelsRef = useRef(tunnels);
  tunnelsRef.current = tunnels;
  const persistedRef = useRef(persisted);
  persistedRef.current = persisted;
  const inflightRefreshRef = useRef<Promise<string> | null>(null);
  const endorsementCacheRef = useRef<{
    fingerprint: string;
    verifiedIds: Set<string>;
  } | null>(null);
  const prevVerifiedHostsRef = useRef<CloudDevice[]>([]);

  // Token auto-refresh helper for Cloud mode with singleflight deduplication so
  // N concurrent host handshakes never race on single-use refresh tokens.
  const getValidAccessToken = useCallback(async (): Promise<string> => {
    const cur = persistedRef.current;
    if (cur.mode !== "cloud") return "";
    const expMs = Date.parse(cur.session.accessExpiresAt);
    if (Number.isFinite(expMs) && expMs - Date.now() > 60_000) {
      return cur.session.accessToken;
    }
    if (inflightRefreshRef.current) {
      return inflightRefreshRef.current;
    }
    const refreshPromise = (async () => {
      const latest = persistedRef.current;
      if (latest.mode !== "cloud") return "";
      const latestExpMs = Date.parse(latest.session.accessExpiresAt);
      if (Number.isFinite(latestExpMs) && latestExpMs - Date.now() > 60_000) {
        return latest.session.accessToken;
      }
      const refreshed = await refreshCloudSession(
        latest.controlPlaneUrl,
        latest.session.refreshToken,
      );
      const updated: PersistedCloudSession = {
        ...latest,
        account: refreshed.account,
        session: refreshed.session,
      };
      persistedRef.current = updated;
      onUpdatePersisted(updated);
      return refreshed.session.accessToken;
    })().finally(() => {
      inflightRefreshRef.current = null;
    });
    inflightRefreshRef.current = refreshPromise;
    return refreshPromise;
  }, [onUpdatePersisted]);

  // Refresh subscription & relay quota only when Settings is open (already populated on login).
  const cloudMeQuery = useQuery({
    queryKey: [
      "cloud-web:me",
      persisted.mode === "cloud" ? persisted.account.id : "none",
    ],
    enabled: persisted.mode === "cloud" && section === "settings",
    staleTime: 60_000,
    queryFn: async () => {
      const cur = persistedRef.current;
      if (cur.mode !== "cloud") return null;
      const token = await getValidAccessToken();
      const me = await getCloudMe(cur.controlPlaneUrl, token);
      if (
        me.entitlements &&
        JSON.stringify(me.entitlements) !== JSON.stringify(cur.entitlements)
      ) {
        onUpdatePersisted({ ...persistedRef.current as PersistedCloudSession, entitlements: me.entitlements });
      }
      return me;
    },
    retry: false,
  });

  // Fetch & locally verify Cloud devices (polls every 3s while unendorsed, 15s once endorsed)
  const cloudDevicesQuery = useQuery({
    queryKey: [
      "cloud-web:devices",
      persisted.mode === "cloud" ? persisted.account.id : "none",
    ],
    enabled: persisted.mode === "cloud",
    queryFn: async () => {
      const cur = persistedRef.current;
      if (cur.mode !== "cloud") return null;
      const token = await getValidAccessToken();
      const { devices, policyVersion } = await listCloudDevices(
        cur.controlPlaneUrl,
        token,
      );

      // Skip Ed25519 re-verification when endorsement fields & policyVersion are unchanged.
      const fingerprint =
        `${cur.account.id}|${cur.pinnedRootPubB64 ?? ""}|${policyVersion}|` +
        devices
          .map(
            (d) =>
              `${d.id}:${d.role}:${d.publicKey}:${d.isRoot ? 1 : 0}:${d.endorsedBy ?? ""}:${d.endorsementSig ?? ""}:${d.endorsementExp ?? ""}:${d.revokedAt ?? ""}`,
          )
          .join(";");
      let verifiedMap: Map<string, CloudDevice>;
      const nowMs = Date.now();
      const cached = endorsementCacheRef.current;
      if (
        cached &&
        cached.fingerprint === fingerprint &&
        devices.every(
          (d) =>
            !cached.verifiedIds.has(d.id) ||
            !d.endorsementExp ||
            Date.parse(d.endorsementExp) > nowMs,
        )
      ) {
        verifiedMap = new Map<string, CloudDevice>();
        for (const d of devices) {
          if (cached.verifiedIds.has(d.id)) verifiedMap.set(d.id, d);
        }
      } else {
        const pinned = cur.pinnedRootPubB64 ? b64Decode(cur.pinnedRootPubB64) : null;
        verifiedMap = await verifyEndorsementChain(
          cur.account.id,
          devices,
          pinned,
          nowMs,
        );
        endorsementCacheRef.current = {
          fingerprint,
          verifiedIds: new Set(verifiedMap.keys()),
        };
      }

      // Pin root public key once on first verified sync.
      if (!cur.pinnedRootPubB64) {
        for (const d of verifiedMap.values()) {
          if (d.isRoot && d.publicKey) {
            const latest = persistedRef.current;
            if (latest.mode === "cloud" && !latest.pinnedRootPubB64) {
              const updated: PersistedCloudSession = {
                ...latest,
                pinnedRootPubB64: d.publicKey,
              };
              persistedRef.current = updated;
              onUpdatePersisted(updated);
            }
            break;
          }
        }
      }

      const selfVerified = verifiedMap.get(identity.deviceId) ?? null;
      const nextHosts = Array.from(verifiedMap.values()).filter(
        (d) =>
          d.id !== identity.deviceId &&
          (d.role === "workstation" || d.role === "executor"),
      );
      // Keep verifiedHosts referentially stable when only volatile telemetry (e.g. lastSeenAt) changed.
      const prevHosts = prevVerifiedHostsRef.current;
      const hosts =
        prevHosts.length === nextHosts.length &&
        prevHosts.every(
          (prev, i) =>
            prev.id === nextHosts[i].id &&
            prev.name === nextHosts[i].name &&
            prev.online === nextHosts[i].online &&
            Boolean(prev.draining) === Boolean(nextHosts[i].draining) &&
            prev.publicKey === nextHosts[i].publicKey &&
            prev.role === nextHosts[i].role &&
            prev.revokedAt === nextHosts[i].revokedAt,
        )
          ? prevHosts
          : (prevVerifiedHostsRef.current = nextHosts);
      return {
        policyVersion,
        devices,
        verifiedMap,
        selfVerified,
        hosts,
      };
    },
    refetchInterval: (q) => (q.state.data?.selfVerified ? 15_000 : 3_000),
    retry: (count, err) => {
      if (err instanceof CloudAPIError && err.status === 401) return false;
      return count < 2;
    },
  });

  const verifiedHosts: CloudDevice[] = cloudDevicesQuery.data?.hosts ?? [];
  const isCloudEndorsed =
    persisted.mode === "standalone" ||
    Boolean(cloudDevicesQuery.data?.selfVerified);

  const webPushSupported = isWebPushSupported();

  // Zero-knowledge Browser Web Push subscription state (queried once endorsed so
  // connected hosts automatically receive this browser's AES-256-GCM sealKey).
  const cloudWebPushQuery = useQuery({
    queryKey: [
      "cloud-web:web-push",
      persisted.mode === "cloud" ? persisted.account.id : "none",
      identity.deviceId,
    ],
    enabled: persisted.mode === "cloud" && isCloudEndorsed && webPushSupported,
    staleTime: 60_000,
    queryFn: async () => {
      const cur = persistedRef.current;
      if (cur.mode !== "cloud") return null;
      const token = await getValidAccessToken();
      return getCloudWebPushState(cur.controlPlaneUrl, token, identity);
    },
    retry: false,
  });

  const cloudSessionsQuery = useQuery({
    queryKey: [
      "cloud-web:sessions",
      persisted.mode === "cloud" ? persisted.account.id : "none",
    ],
    enabled: persisted.mode === "cloud" && section === "settings",
    staleTime: 30_000,
    queryFn: async () => {
      const cur = persistedRef.current;
      if (cur.mode !== "cloud") return [];
      const token = await getValidAccessToken();
      return listCloudSessions(cur.controlPlaneUrl, token);
    },
    retry: false,
  });

  const cloudIdentitiesQuery = useQuery({
    queryKey: [
      "cloud-web:identities",
      persisted.mode === "cloud" ? persisted.account.id : "none",
    ],
    enabled: persisted.mode === "cloud" && section === "settings",
    staleTime: 60_000,
    queryFn: async () => {
      const cur = persistedRef.current;
      if (cur.mode !== "cloud") return [];
      const token = await getValidAccessToken();
      return listAuthIdentities(cur.controlPlaneUrl, token);
    },
    retry: false,
  });

  // Automatically share this browser's local AES-256-GCM push sealKey over E2EE
  // whenever a Host connects while Cloud Web Push is enabled.
  const webPushEnabled = Boolean(cloudWebPushQuery.data?.enabled);
  const webPushPrefsSig = cloudWebPushQuery.data
    ? `${cloudWebPushQuery.data.notifyRequests ? 1 : 0}:${cloudWebPushQuery.data.notifyAlerts !== false ? 1 : 0}:${cloudWebPushQuery.data.notifyResults ? 1 : 0}:${cloudWebPushQuery.data.notifyFailures ? 1 : 0}`
    : "";
  const connectedHostIdsSig = Object.entries(tunnels)
    .filter(([, entry]) => entry.status === "connected")
    .map(([hostId]) => hostId)
    .sort()
    .join(",");

  useEffect(() => {
    if (persisted.mode !== "cloud" || !webPushEnabled) {
      syncedPushHostsRef.current.clear();
      return;
    }
    const pushState = cloudWebPushQuery.data;
    if (!pushState?.enabled) return;
    const connectedIds = connectedHostIdsSig
      ? connectedHostIdsSig.split(",")
      : [];
    for (const hostId of connectedIds) {
      if (syncedPushHostsRef.current.get(hostId) === webPushPrefsSig) continue;
      const entry = sessionsRef.current.get(hostId);
      if (!entry) continue;
      syncedPushHostsRef.current.set(hostId, webPushPrefsSig);
      void syncCloudPushKeyToHost(hostId, entry.session, identity.deviceId, {
        notifyRequests: pushState.notifyRequests,
        notifyAlerts: pushState.notifyAlerts ?? true,
        notifyResults: pushState.notifyResults,
        notifyFailures: pushState.notifyFailures,
      }).catch(() => {
        syncedPushHostsRef.current.delete(hostId);
      });
    }
  }, [
    persisted.mode,
    webPushEnabled,
    webPushPrefsSig,
    connectedHostIdsSig,
    cloudWebPushQuery.data,
    identity.deviceId,
  ]);

  const sessionMode = persisted.mode;
  const sessionAccountId =
    persisted.mode === "cloud" ? persisted.account.id : "";
  const standaloneHostId =
    persisted.mode === "standalone" ? persisted.hostId : "";
  const standaloneHostPubB64 =
    persisted.mode === "standalone" ? persisted.hostPubB64 : "";
  const standaloneHostName =
    persisted.mode === "standalone"
      ? persisted.hostName || persisted.hostId.slice(0, 8)
      : "";
  const standaloneRelayEndpoint =
    persisted.mode === "standalone" ? persisted.relayEndpoint : "";
  const standaloneRelaySecret =
    persisted.mode === "standalone" ? persisted.relaySecret : "";
  const browserDeviceName = persisted.deviceName;

  // Bind all 4 global transport hooks ONCE to the stable multi-host router so
  // individual E2EE tunnels can come and go without disrupting other hosts.
  useEffect(() => {
    const router = routerRef.current!;
    bindMobileNodeRequests((path, method, body, signal) =>
      router.requestNodeApi(path, method, body, signal),
    );
    bindNodeBlobFetcher((path, signal) => router.fetchNodeBlob(path, signal));
    setApiWebSocketFactory((url, protocols) =>
      router.createWebSocket(url, protocols),
    );
    setRealtimeWebSocketFactory(router.createRealtimeWebSocketConstructor());

    return () => {
      for (const [hostId, entry] of sessionsRef.current) {
        entry.session.dispose();
        disconnectRealtimePath(
          `/api/spaces/${encodeURIComponent(hostId)}/realtime`,
        );
      }
      sessionsRef.current.clear();
      router.clear();
      bindMobileNodeRequests(undefined);
      bindNodeBlobFetcher(undefined);
      setApiWebSocketFactory(undefined);
      setRealtimeWebSocketFactory(null);
      for (const rt of hostRuntimesRef.current.values()) {
        clearPeerCache(rt.client);
        rt.client.clear();
      }
      hostRuntimesRef.current.clear();
    };
  }, []);

  const disposeHostSession = useCallback(
    (hostId: string, options: { removeRuntime: boolean }) => {
      const existing = sessionsRef.current.get(hostId);
      if (existing) {
        sessionsRef.current.delete(hostId);
        routerRef.current?.deleteSession(hostId, existing.session);
        existing.session.dispose();
      }
      disconnectRealtimePath(
        `/api/spaces/${encodeURIComponent(hostId)}/realtime`,
      );
      if (options.removeRuntime) {
        const rt = hostRuntimesRef.current.get(hostId);
        if (rt) {
          clearPeerCache(rt.client);
          rt.client.clear();
          hostRuntimesRef.current.delete(hostId);
        }
        setTunnels((prev) => {
          if (!(hostId in prev)) return prev;
          const next = { ...prev };
          delete next[hostId];
          return next;
        });
      } else {
        setTunnels((prev) => {
          const cur = prev[hostId];
          if (!cur) return prev;
          if (!cur.device) {
            const next = { ...prev };
            delete next[hostId];
            return next;
          }
          if (cur.status === "offline" && !cur.error) return prev;
          return {
            ...prev,
            [hostId]: {
              device: cur.device,
              status: "offline",
              error: undefined,
            },
          };
        });
      }
    },
    [],
  );

  const openHostSession = useCallback(
    (target: CloudTargetSpec) => {
      const cur = persistedRef.current;
      const hostId = target.hostId;
      const prevEntry = sessionsRef.current.get(hostId);
      if (prevEntry) {
        sessionsRef.current.delete(hostId);
        routerRef.current?.deleteSession(hostId, prevEntry.session);
        prevEntry.session.dispose();
      }

      const hostPubRaw = b64Decode(target.publicKey);
      let authCfg: ConstructorParameters<typeof WebE2EEHostSession>[0]["auth"];

      if (cur.mode === "cloud") {
        const accountId = cur.account.id;
        const deviceName = cur.deviceName;
        authCfg = {
          mode: "cloud_ephemeral",
          accountId,
          deviceName,
          getConnectTarget: async () => {
            const latest = persistedRef.current;
            if (latest.mode !== "cloud") throw new Error("not in cloud mode");
            const token = await getValidAccessToken();
            const ct = await mintWebE2EEConnectTicket(
              latest.controlPlaneUrl,
              token,
              identity,
              hostId,
            );
            const relayEndpoint = ct.customRelayUrl || ct.relay.endpoint;
            return { relayEndpoint, ticket: ct.ticket };
          },
        };
      } else {
        authCfg = {
          mode: "standalone",
          relayEndpoint: cur.relayEndpoint,
          relaySecret: cur.relaySecret,
          deviceName: cur.deviceName,
          pairCode: cur.pairCode,
          grant: cur.grant,
          onGrantIssued: (grant) => {
            const latest = persistedRef.current;
            if (latest.mode === "standalone" && latest.grant !== grant) {
              onUpdatePersisted({ ...latest, grant, pairCode: undefined });
            }
          },
        };
      }

      const isCurrent = (candidate: WebE2EEHostSession) =>
        sessionsRef.current.get(hostId)?.session === candidate;

      const sess = new WebE2EEHostSession({
        hostId,
        hostPublicKeyRaw: hostPubRaw,
        identity,
        auth: authCfg,
        onStatus: (st, detail) => {
          if (!isCurrent(sess)) return;
          setTunnels((prev) => {
            const existing = prev[hostId];
            const nextError =
              st === "connected" || st === "connecting"
                ? undefined
                : detail ?? existing?.error;
            if (existing?.status === st && existing?.error === nextError) {
              return prev;
            }
            return {
              ...prev,
              [hostId]: {
                ...existing,
                status: st,
                error: nextError,
              },
            };
          });
        },
        onHostDescriptor: (dev) => {
          if (!isCurrent(sess)) return;
          setTunnels((prev) => ({
            ...prev,
            [hostId]: {
              status: prev[hostId]?.status ?? "connecting",
              error: prev[hostId]?.error,
              device: dev,
            },
          }));
        },
      });

      sessionsRef.current.set(hostId, {
        session: sess,
        publicKey: target.publicKey,
      });
      routerRef.current?.setSession(hostId, sess);
      setTunnels((prev) => ({
        ...prev,
        [hostId]: {
          ...prev[hostId],
          status: "connecting",
          error: undefined,
        },
      }));

      void sess.connect().catch((err) => {
        if (!isCurrent(sess)) return;
        const message = err instanceof Error ? err.message : String(err);
        setTunnels((prev) => ({
          ...prev,
          [hostId]: {
            ...prev[hostId],
            status: "error",
            error: message,
          },
        }));
      });
    },
    [getValidAccessToken, identity, onUpdatePersisted],
  );

  // Compute the set of hosts that should currently hold active E2EE tunnels:
  // - Standalone: the single paired host
  // - Cloud: all online verified hosts (up to MAX_EAGER_CLOUD_TUNNELS) plus
  //   any verified hosts explicitly requested by the user.
  const targetHosts = useMemo<CloudTargetSpec[]>(() => {
    if (!isCloudEndorsed) return [];
    if (sessionMode === "standalone") {
      if (!standaloneHostId || !standaloneHostPubB64) return [];
      return [
        {
          hostId: standaloneHostId,
          publicKey: standaloneHostPubB64,
          name: standaloneHostName,
        },
      ];
    }
    const manualSet = new Set(manualHostIds);
    const selected: CloudTargetSpec[] = [];
    const seen = new Set<string>();
    for (const h of verifiedHosts) {
      if (!h.online) continue;
      if (selected.length >= MAX_EAGER_CLOUD_TUNNELS && !manualSet.has(h.id)) {
        continue;
      }
      seen.add(h.id);
      selected.push({ hostId: h.id, publicKey: h.publicKey, name: h.name });
    }
    for (const h of verifiedHosts) {
      if (!seen.has(h.id) && manualSet.has(h.id)) {
        seen.add(h.id);
        selected.push({ hostId: h.id, publicKey: h.publicKey, name: h.name });
      }
    }
    return selected;
  }, [
    isCloudEndorsed,
    sessionMode,
    standaloneHostId,
    standaloneHostPubB64,
    standaloneHostName,
    verifiedHosts,
    manualHostIds,
  ]);

  // Reconcile open E2EE tunnels in parallel against targetHosts & verifiedHosts.
  useEffect(() => {
    if (!isCloudEndorsed) {
      for (const hostId of Array.from(sessionsRef.current.keys())) {
        disposeHostSession(hostId, { removeRuntime: true });
      }
      return;
    }

    const validHostIds =
      sessionMode === "standalone"
        ? new Set(standaloneHostId ? [standaloneHostId] : [])
        : new Set(verifiedHosts.map((h) => h.id));
    const targetById = new Map(targetHosts.map((t) => [t.hostId, t]));

    // 1. Tear down revoked hosts completely; tear down offline hosts whose
    //    tunnels are no longer connected (keeping cached HostRuntime read-only).
    for (const hostId of Array.from(sessionsRef.current.keys())) {
      if (!validHostIds.has(hostId)) {
        disposeHostSession(hostId, { removeRuntime: true });
        continue;
      }
      if (!targetById.has(hostId)) {
        const curStatus = tunnelsRef.current[hostId]?.status;
        if (curStatus !== "connected") {
          disposeHostSession(hostId, { removeRuntime: false });
        }
      }
    }

    // Also prune cached HostRuntimes for hosts that were revoked while offline.
    for (const hostId of Array.from(hostRuntimesRef.current.keys())) {
      if (!validHostIds.has(hostId)) {
        disposeHostSession(hostId, { removeRuntime: true });
      }
    }

      // Prune revoked host IDs from manualHostIds so disconnected IDs do not accumulate.
      setManualHostIds((prev) => {
        const next = prev.filter((id) => validHostIds.has(id));
        return next.length === prev.length ? prev : next;
      });

      // 2. Open or rotate tunnels for every desired target in parallel.
    for (const target of targetHosts) {
      const existing = sessionsRef.current.get(target.hostId);
      if (existing && existing.publicKey === target.publicKey) {
        continue;
      }
      openHostSession(target);
    }
  }, [
    isCloudEndorsed,
    sessionMode,
    sessionAccountId,
    standaloneHostId,
    standaloneHostPubB64,
    standaloneRelayEndpoint,
    standaloneRelaySecret,
    browserDeviceName,
    verifiedHosts,
    targetHosts,
    disposeHostSession,
    openHostSession,
  ]);

  const reconnectHost = useCallback(
    (hostId: string) => {
      if (persistedRef.current.mode === "standalone") {
        if (hostId !== persistedRef.current.hostId) return;
        openHostSession({
          hostId: persistedRef.current.hostId,
          publicKey: persistedRef.current.hostPubB64,
          name:
            persistedRef.current.hostName ||
            persistedRef.current.hostId.slice(0, 8),
        });
        return;
      }
      const target = verifiedHosts.find((h) => h.id === hostId);
      if (!target) return;
      setManualHostIds((prev) =>
        prev.includes(hostId) ? prev : [...prev, hostId],
      );
      openHostSession({
        hostId: target.id,
        publicKey: target.publicKey,
        name: target.name,
      });
    },
    [verifiedHosts, openHostSession],
  );

  const handleFullLogout = useCallback(async () => {
    const entries = Array.from(sessionsRef.current.entries());
    const cur = persistedRef.current;
    if (cur.mode === "cloud") {
      try {
        const activeSessions = new Map(
          entries.map(([hostId, entry]) => [hostId, entry.session]),
        );
        const token = await getValidAccessToken().catch(
          () => cur.session.accessToken,
        );
        await disableCloudBrowserWebPush({
          controlPlaneUrl: cur.controlPlaneUrl,
          accessToken: token,
          identity,
          sessions: activeSessions,
        });
      } catch {
        await clearCloudPushSealKeys().catch(() => {});
      }
    } else {
      await Promise.allSettled(
        entries.map(([, entry]) => entry.session.unpair()),
      );
      await clearCloudPushSealKeys().catch(() => {});
    }
    for (const [hostId, entry] of entries) {
      entry.session.dispose();
      disconnectRealtimePath(
        `/api/spaces/${encodeURIComponent(hostId)}/realtime`,
      );
    }
    sessionsRef.current.clear();
    syncedPushHostsRef.current.clear();
    routerRef.current?.clear();
    for (const rt of hostRuntimesRef.current.values()) {
      clearPeerCache(rt.client);
      rt.client.clear();
    }
    hostRuntimesRef.current.clear();
    await onBurnLogout();
  }, [getValidAccessToken, identity, onBurnLogout]);

  const renderNavigation = useCallback(
    (navigation: NavigationSizing) => {
      const { sizing, restingWidth, width, resizing, toggle, handleProps } =
        navigation;

      const cloudEntitlements =
        persisted.mode === "cloud"
          ? cloudMeQuery.data?.entitlements ?? persisted.entitlements
          : undefined;
      const cloudUsed = cloudUsedBytes(cloudEntitlements);
      const cloudUsagePct = cloudUsagePercent(cloudEntitlements);
      const connectedHosts = verifiedHosts.filter(
        (h) => tunnels[h.id]?.status === "connected",
      );
      const hasErroredHost = Object.values(tunnels).some(
        (entry) => entry.status === "error",
      );
      const standaloneTunnel =
        persisted.mode === "standalone" ? tunnels[persisted.hostId] : undefined;

      const footerVisualState: CloudVisualState =
        persisted.mode === "cloud"
          ? !isCloudEndorsed
            ? "pending"
            : connectedHosts.length > 0
              ? "online"
              : hasErroredHost
                ? "error"
                : "offline"
          : standaloneTunnel?.status === "connected"
            ? "online"
            : standaloneTunnel?.status === "error"
              ? "error"
              : "pending";

      const accountLabel =
        persisted.mode === "cloud"
          ? emailHandle(persisted.account.email) || t("cloudNav.subtitle")
          : standaloneTunnel?.device?.name ||
            persisted.hostName ||
            persisted.hostId.slice(0, 8);
      const accountEmailOrHost =
        persisted.mode === "cloud" ? persisted.account.email : accountLabel;
      const accountInitial = emailInitial(accountEmailOrHost);
      const accountSublabel =
        persisted.mode === "cloud"
          ? !isCloudEndorsed
            ? t("cloudNav.statusPending")
            : connectedHosts.length > 0
              ? t("cloudNav.statusOnlineDevices", {
                  count: connectedHosts.length,
                })
              : hasErroredHost
                ? t("cloudNav.statusError")
                : t("cloudNav.statusOffline")
          : footerVisualState === "online"
            ? t("cloudNav.e2eeBadge")
            : footerVisualState === "error"
              ? t("cloudNav.statusError")
              : t("cloudNav.statusPending");

      const statusTone =
        footerVisualState === "online"
          ? "positive"
          : footerVisualState === "pending"
            ? "attention"
            : footerVisualState === "error"
              ? "danger"
              : "neutral";

      const statusPillText =
        footerVisualState === "online"
          ? t("cloudNav.statusConnected")
          : footerVisualState === "pending"
            ? t("cloudNav.statusPending")
            : footerVisualState === "error"
              ? t("cloudNav.statusError")
              : t("cloudNav.statusOffline");

      const popoverContent = (
        <>
          <div className="cloud-pop-section">
            <div className="cloud-pop-identity">
              <span className="cloud-pop-avatar-lg" aria-hidden="true">
                {accountInitial}
                <span
                  className="cloud-nav-avatar-dot"
                  data-state={footerVisualState}
                />
              </span>
              <div className="cloud-pop-id-meta">
                {persisted.mode === "cloud" ? (
                  <button
                    type="button"
                    className="cloud-pop-email-btn"
                    title={t("cloudNav.copyEmail")}
                    onClick={() => {
                      void copyTextToClipboard(persisted.account.email)
                        .then(() =>
                          toast.success(
                            t("cloudNav.emailCopied", {
                              email: persisted.account.email,
                            }),
                          ),
                        )
                        .catch(() => {});
                    }}
                  >
                    <span className="cloud-pop-email-text">
                      {persisted.account.email}
                    </span>
                    <Copy className="size-[11px] shrink-0 text-muted-foreground" />
                  </button>
                ) : (
                  <div className="truncate text-[13px] font-semibold text-foreground">
                    {accountLabel}
                  </div>
                )}
                <div className="cloud-pop-badges">
                  <span className="cloud-pop-pill" data-tone={statusTone}>
                    {statusPillText}
                  </span>
                  {cloudEntitlements?.plan && (
                    <span className="cloud-pop-pill">
                      {cloudEntitlements.plan.toUpperCase()}
                    </span>
                  )}
                  <span className="cloud-pop-pill">
                    <ShieldCheck className="size-[11px]" />
                    {t("cloudNav.e2eeBadge")}
                  </span>
                </div>
              </div>
            </div>
          </div>

          {persisted.mode === "cloud" && (
            <div className="cloud-pop-section cloud-pop-telemetry">
              {cloudEntitlements && cloudEntitlements.monthlyRelayBytes > 0 && (
                <>
                  <div className="cloud-pop-stat-row">
                    <span>{t("cloudNav.monthlyTraffic")}</span>
                    <strong>
                      {formatCloudBytes(cloudUsed)} /{" "}
                      {formatCloudBytes(cloudEntitlements.monthlyRelayBytes)}
                    </strong>
                  </div>
                  <div className="cloud-pop-progress" aria-hidden="true">
                    <div
                      className="cloud-pop-progress-fill"
                      style={{ width: `${cloudUsagePct}%` }}
                    />
                  </div>
                </>
              )}
              {verifiedHosts.length > 0 && (
                <div className="cloud-pop-devices">
                  {verifiedHosts.slice(0, 4).map((host) => {
                    const online = tunnels[host.id]?.status === "connected";
                    return (
                      <span
                        key={host.id}
                        className="cloud-pop-device-chip"
                        title={host.name}
                      >
                        <span
                          className="cloud-pop-device-dot"
                          data-online={online ? "true" : "false"}
                        />
                        <span className="truncate">{host.name}</span>
                      </span>
                    );
                  })}
                  {verifiedHosts.length > 4 && (
                    <span className="cloud-pop-device-chip tabular-nums">
                      {t("cloudNav.moreDevices", {
                        count: verifiedHosts.length - 4,
                      })}
                    </span>
                  )}
                </div>
              )}
            </div>
          )}

          <div className="cloud-pop-menu">
            {persisted.mode === "cloud" && (
              <>
                <button
                  type="button"
                  className="cloud-pop-menu-item"
                  onClick={() => {
                    void qc.invalidateQueries({
                      queryKey: ["cloud-web:devices"],
                    });
                    void qc.invalidateQueries({ queryKey: ["cloud-web:me"] });
                    toast.success(t("cloudNav.syncedToast"));
                  }}
                >
                  <RefreshCw className="size-3.5" />
                  <span>{t("cloudNav.webRefreshDevices")}</span>
                </button>
                <button
                  type="button"
                  className="cloud-pop-menu-item"
                  onClick={() => {
                    setAccountMenuOpen(false);
                    setSection("devices");
                  }}
                >
                  <Laptop className="size-3.5" />
                  <span>{t("cloudNav.webManageDevices")}</span>
                  {verifiedHosts.length > 0 && (
                    <span className="cloud-pop-menu-right">
                      {t("cloudNav.deviceCount", {
                        count: verifiedHosts.length,
                      })}
                    </span>
                  )}
                </button>
              </>
            )}
            <button
              type="button"
              className="cloud-pop-menu-item"
              onClick={() => {
                setAccountMenuOpen(false);
                setSection("settings");
              }}
            >
              <ShieldCheck className="size-3.5" />
              <span>{t("cloudNav.webOpenSettings")}</span>
            </button>
            <div className="cloud-pop-menu-sep" role="separator" />
            <button
              type="button"
              className="cloud-pop-menu-item is-danger"
              onClick={() => {
                setAccountMenuOpen(false);
                void handleFullLogout();
              }}
            >
              <LogOut className="size-3.5" />
              <span>{t("cloudNav.webSessionBurn")}</span>
            </button>
          </div>
        </>
      );

      return (
        <nav
          aria-label="Lever Cloud 工作台导航"
          className="primary-navigation"
          data-expanded={sizing.expanded}
          data-resizing={resizing}
        >
          <div className="navigation-drag-area" aria-hidden="true">
            <span className="navigation-wordmark">Lever</span>
          </div>

          <button
            type="button"
            className={cn("navigation-item", section === "agents" && "active")}
            aria-label="Agents"
            title="Agents"
            aria-current={section === "agents" ? "page" : undefined}
            onClick={() => setSection("agents")}
          >
            <HubNavIcon name="agents" />
            <span>Agents</span>
          </button>

          <button
            type="button"
            className={cn("navigation-item", section === "tasks" && "active")}
            aria-label="Works"
            title="Works"
            aria-current={section === "tasks" ? "page" : undefined}
            onClick={() => setSection("tasks")}
          >
            <HubNavIcon name="tasks" />
            <span>Works</span>
          </button>

          <button
            type="button"
            className={cn(
              "navigation-item",
              section === "automations" && "active",
            )}
            aria-label="自动化"
            title="自动化"
            aria-current={section === "automations" ? "page" : undefined}
            onClick={() => setSection("automations")}
          >
            <HubNavIcon name="automations" />
            <span>自动化</span>
          </button>

          <button
            type="button"
            className={cn("navigation-item", section === "devices" && "active")}
            aria-label="设备"
            title="设备"
            aria-current={section === "devices" ? "page" : undefined}
            onClick={() => setSection("devices")}
          >
            <HubNavIcon name="devices" />
            <span>设备</span>
          </button>

          <div className="hub-nav-spacer flex-1" />

          <NavigationSplitFooter
            visualState={footerVisualState}
            label={accountLabel}
            initial={accountInitial}
            plan={cloudEntitlements?.plan}
            sublabel={accountSublabel}
            accountTitle={`${accountEmailOrHost} · ${accountSublabel}`}
            accountAriaLabel={`${accountEmailOrHost} · ${accountSublabel}`}
            popoverOpen={accountMenuOpen}
            onPopoverOpenChange={setAccountMenuOpen}
            popoverContent={popoverContent}
            settings={{
              active: section === "settings",
              label: t("nav.settings"),
              title: t("nav.settings"),
              icon: <HubNavIcon name="settings" size={18} />,
              onClick: () => setSection("settings"),
            }}
          />

          <div
            className="navigation-resize"
            role="separator"
            tabIndex={0}
            aria-label="调整导航栏宽度"
            aria-orientation="vertical"
            aria-valuemin={ICON_RAIL_WIDTH}
            aria-valuemax={NAVIGATION_MAX_WIDTH}
            aria-valuenow={resizing ? Math.round(width.get()) : restingWidth}
            onDoubleClick={toggle}
            {...handleProps}
          />
        </nav>
      );
    },
    [
      section,
      persisted,
      cloudMeQuery.data?.entitlements,
      verifiedHosts,
      tunnels,
      isCloudEndorsed,
      accountMenuOpen,
      handleFullLogout,
      qc,
      t,
    ],
  );

  // Only show the quiet E2EE status strip in Standalone Blind Relay mode;
  // Cloud mode merges all connected hosts' Agents flat with zero switcher UI.
  const deviceSelector = useMemo(() => {
    if (persisted.mode !== "standalone") return undefined;
    const standaloneTunnel = tunnels[persisted.hostId];
    const status = standaloneTunnel?.status ?? "connecting";
    return (
      <div className="mx-(--sidebar-gutter) mb-1 flex items-center gap-1.5 rounded-md border border-(--surface-border) bg-muted/40 px-2.5 py-1 text-[11px] text-muted-foreground">
        <span
          className={cn(
            "size-1.5 shrink-0 rounded-full",
            status === "connected"
              ? "bg-emerald-500"
              : status === "error"
                ? "bg-destructive"
                : "bg-amber-500",
          )}
        />
        <span className="truncate">
          {standaloneTunnel?.device?.name ||
            persisted.hostName ||
            persisted.hostId.slice(0, 8)}{" "}
          · 端到端加密
        </span>
      </div>
    );
  }, [persisted, tunnels]);

  const pageDataActive = section === "devices" || section === "settings";
  const renderPageDevicesData = pageDataActive ? cloudDevicesQuery.data : undefined;
  const renderPageEntitlements = pageDataActive
    ? cloudMeQuery.data?.entitlements
    : undefined;
  const renderPageWebPush = pageDataActive ? cloudWebPushQuery.data : undefined;
  const renderPageSessions = pageDataActive ? cloudSessionsQuery.data : undefined;
  const renderPageIdentities = pageDataActive
    ? cloudIdentitiesQuery.data
    : undefined;
  const renderPageTunnels = pageDataActive ? tunnels : undefined;

  const activeConnectedSessionsMap = useCallback(() => {
    const map = new Map<string, WebE2EEHostSession>();
    for (const [hostId, entry] of sessionsRef.current) {
      if (tunnelsRef.current[hostId]?.status === "connected") {
        map.set(hostId, entry.session);
      }
    }
    return map;
  }, []);

  const renderPage = useCallback(
    (page: Exclude<HubPrimaryPage, "agents" | "tasks" | "automations">) => {
      const devices =
        cloudDevicesQuery.data?.devices.filter((d) => !d.revokedAt) ?? [];
      const verifiedMap = cloudDevicesQuery.data?.verifiedMap;
      const entitlements =
        persisted.mode === "cloud"
          ? cloudMeQuery.data?.entitlements ?? persisted.entitlements
          : undefined;
      const usedBytes = entitlements
        ? (entitlements.usedBytesIn ?? 0) + (entitlements.usedBytesOut ?? 0)
        : 0;
      const standaloneTunnel =
        persisted.mode === "standalone" ? tunnels[persisted.hostId] : undefined;
      const widthLabels: Record<(typeof chatWidths)[number], string> = {
        comfortable: t("hub.settings.width.comfortable"),
        wide: t("hub.settings.width.wide"),
        full: t("hub.settings.width.full"),
      };
      const cloudSessions = cloudSessionsQuery.data ?? [];
      const cloudIdentities = cloudIdentitiesQuery.data ?? [];
      const webPushData = cloudWebPushQuery.data;

      return (
        <div
          className={cn("workspace-frame", page === "settings" && "settings-page")}
        >
          <SecondarySidebar
            id={`cloud-${page}-sidebar`}
            open={sidebarOpen}
            onOpenChange={setSidebarOpen}
            label={sidebarOpen ? "收起侧栏" : "展开侧栏"}
          >
            <div className="sidebar-heading">
              <h1>{page === "devices" ? "云端设备" : "设置与安全"}</h1>
              {persisted.mode === "cloud" && (
                <Button
                  type="button"
                  variant="ghost"
                  size="icon-sm"
                  aria-label="刷新设备列表"
                  onClick={() =>
                    void qc.invalidateQueries({
                      queryKey: ["cloud-web:devices"],
                    })
                  }
                >
                  <RefreshCw className="size-4" />
                </Button>
              )}
            </div>
            <div className="px-(--sidebar-gutter) py-2 text-xs leading-relaxed text-muted-foreground">
              {page === "devices"
                ? "所有在线工作机均会自动并行建立端到端加密通道，并在 Agents 列表中打平展示；盲中继无法解密任何对话或文件。"
                : "陌生电脑使用完毕后，点击「退出并清除本地密钥」即可彻底撤销并抹除本地临时身份与推送密钥。"}
            </div>
          </SecondarySidebar>

          <main className="workbench overflow-y-auto px-(--page-gutter) py-6">
            <div className="mx-auto flex w-full max-w-[720px] flex-col gap-6">
              {page === "devices" ? (
                <SettingsGroup title="已连接的远端设备">
                  {persisted.mode === "standalone" ? (
                    <SettingsRow
                      title={
                        standaloneTunnel?.device?.name ||
                        persisted.hostName ||
                        persisted.hostId
                      }
                      description={`独立盲中继 ${persisted.relayEndpoint} · ${
                        standaloneTunnel?.status === "connected"
                          ? "端到端已连接"
                          : standaloneTunnel?.error || "连接中"
                      }`}
                    >
                      <div className="flex items-center gap-2">
                        {standaloneTunnel?.status === "error" && (
                          <Button
                            size="sm"
                            variant="outline"
                            onClick={() => reconnectHost(persisted.hostId)}
                          >
                            <RefreshCw data-icon="inline-start" />
                            重试连接
                          </Button>
                        )}
                        <Badge variant="outline">
                          <Radio className="mr-1 size-3" />
                          自部署中继
                        </Badge>
                      </div>
                    </SettingsRow>
                  ) : devices.length === 0 ? (
                    <div className="px-4 py-6 text-center text-xs text-muted-foreground">
                      暂无已登记设备
                    </div>
                  ) : (
                    devices.map((d) => {
                      const isSelf = d.id === identity.deviceId;
                      const isHost =
                        d.role === "workstation" || d.role === "executor";
                      const isVerified = Boolean(verifiedMap?.has(d.id));
                      const isEditing = editingDeviceId === d.id;
                      const isBusy = deviceBusyId === d.id;
                      const tunnel = tunnels[d.id];
                      const dotClass = d.draining
                        ? "bg-amber-500"
                        : isHost && tunnel && tunnel.status !== "offline"
                          ? tunnel.status === "connected"
                            ? "bg-emerald-500"
                            : tunnel.status === "error"
                              ? "bg-destructive"
                              : "bg-amber-500"
                          : d.online
                            ? "bg-emerald-500"
                            : "bg-muted-foreground/40";
                      const tunnelBadge =
                        isHost && isVerified ? (
                          tunnel?.status === "connected" ? (
                            <Badge variant="secondary">E2EE 已连接</Badge>
                          ) : tunnel?.status === "connecting" ? (
                            <Badge variant="outline">握手中…</Badge>
                          ) : tunnel?.status === "reconnecting" ? (
                            <Badge variant="outline">重连中…</Badge>
                          ) : tunnel?.status === "error" ? (
                            <Badge variant="outline">连接失败</Badge>
                          ) : d.online ? (
                            <Badge variant="outline">待连接</Badge>
                          ) : (
                            <Badge variant="outline">离线</Badge>
                          )
                        ) : null;
                      const baseDescription = `${d.platform} · ${d.role}${
                        d.relayRegion ? ` · ${d.relayRegion}` : ""
                      }`;
                      const description =
                        tunnel?.status === "error" && tunnel.error
                          ? `${baseDescription} · ${tunnel.error}`
                          : baseDescription;

                      return (
                        <div key={d.id} className="flex flex-col">
                          <SettingsRow
                            title={
                              <span className="flex flex-wrap items-center gap-2">
                                <span
                                  className={cn(
                                    "size-1.5 shrink-0 rounded-full",
                                    dotClass,
                                  )}
                                />
                                {d.platform === "ios" ||
                                d.platform === "android" ? (
                                  <Smartphone className="size-3.5 text-muted-foreground" />
                                ) : isHost ? (
                                  <Laptop className="size-3.5 text-muted-foreground" />
                                ) : (
                                  <Monitor className="size-3.5 text-muted-foreground" />
                                )}
                                <span className="text-[13px] font-medium">
                                  {d.name}
                                </span>
                                {isSelf && (
                                  <Badge variant="secondary">当前浏览器</Badge>
                                )}
                                {d.isRoot && (
                                  <Badge variant="outline">根设备</Badge>
                                )}
                                {d.draining && (
                                  <Badge variant="outline">暂停接单</Badge>
                                )}
                                {d.platform === "web_ephemeral" && (
                                  <Badge variant="outline">7 天临时</Badge>
                                )}
                                {isVerified ? (
                                  <Badge variant="outline">
                                    <ShieldCheck className="mr-1 size-3" />
                                    已验证
                                  </Badge>
                                ) : (
                                  <Badge variant="outline">待背书</Badge>
                                )}
                                {tunnelBadge}
                              </span>
                            }
                            description={description}
                          >
                            <div className="flex items-center gap-2">
                              {isHost &&
                                isVerified &&
                                tunnel?.status === "error" && (
                                  <Button
                                    size="sm"
                                    variant="outline"
                                    onClick={() => reconnectHost(d.id)}
                                  >
                                    <RefreshCw data-icon="inline-start" />
                                    重试连接
                                  </Button>
                                )}
                              {isHost &&
                                isVerified &&
                                (!tunnel || tunnel.status === "offline") &&
                                d.online && (
                                  <Button
                                    size="sm"
                                    variant="outline"
                                    onClick={() => reconnectHost(d.id)}
                                  >
                                    连接
                                  </Button>
                                )}
                              <Button
                                type="button"
                                size="sm"
                                variant="ghost"
                                onClick={() => {
                                  setEditingDeviceId(
                                    isEditing ? undefined : d.id,
                                  );
                                  setConfirmRevokeDeviceId(undefined);
                                }}
                              >
                                {isEditing ? "收起" : "管理"}
                              </Button>
                            </div>
                          </SettingsRow>

                          {isEditing && (
                            <div className="mx-4 mb-3 flex flex-col gap-3 rounded-xl border border-(--surface-border) bg-background p-3.5">
                              <form
                                className="flex items-center gap-2"
                                onSubmit={async (e) => {
                                  e.preventDefault();
                                  const nextName = String(
                                    new FormData(e.currentTarget).get("name") ??
                                      "",
                                  ).trim();
                                  if (!nextName) return;
                                  setDeviceBusyId(d.id);
                                  try {
                                    const tok = await getValidAccessToken();
                                    await updateCloudDevice(
                                      persisted.controlPlaneUrl,
                                      tok,
                                      d.id,
                                      { name: nextName },
                                    );
                                    setEditingDeviceId(undefined);
                                    toast.success("已更新设备名称");
                                    void qc.invalidateQueries({
                                      queryKey: ["cloud-web:devices"],
                                    });
                                  } catch (err) {
                                    toast.error(
                                      err instanceof Error
                                        ? err.message
                                        : String(err),
                                    );
                                  } finally {
                                    setDeviceBusyId(undefined);
                                  }
                                }}
                              >
                                <Input
                                  key={d.name}
                                  name="name"
                                  aria-label="设备名称"
                                  defaultValue={d.name}
                                  disabled={isBusy}
                                  className="flex-1"
                                />
                                <Button
                                  type="submit"
                                  size="sm"
                                  variant="outline"
                                  disabled={isBusy}
                                >
                                  重命名
                                </Button>
                              </form>

                              <div className="flex flex-wrap items-center justify-between gap-3">
                                {isHost ? (
                                  <label className="flex cursor-pointer items-center gap-2 text-xs font-medium">
                                    <Switch
                                      checked={Boolean(d.draining)}
                                      disabled={isBusy}
                                      onCheckedChange={async (draining) => {
                                        setDeviceBusyId(d.id);
                                        try {
                                          const tok =
                                            await getValidAccessToken();
                                          await updateCloudDevice(
                                            persisted.controlPlaneUrl,
                                            tok,
                                            d.id,
                                            { draining },
                                          );
                                          toast.success(
                                            draining
                                              ? "已暂停该主机接单（维护排空）"
                                              : "已恢复该主机接单",
                                          );
                                          void qc.invalidateQueries({
                                            queryKey: ["cloud-web:devices"],
                                          });
                                        } catch (err) {
                                          toast.error(
                                            err instanceof Error
                                              ? err.message
                                              : String(err),
                                          );
                                        } finally {
                                          setDeviceBusyId(undefined);
                                        }
                                      }}
                                    />
                                    <span>暂停接单（维护排空）</span>
                                  </label>
                                ) : (
                                  <span />
                                )}

                                {!isSelf &&
                                  (confirmRevokeDeviceId === d.id ? (
                                    <div className="flex items-center gap-2">
                                      <Button
                                        type="button"
                                        size="sm"
                                        variant="ghost"
                                        disabled={isBusy}
                                        onClick={() =>
                                          setConfirmRevokeDeviceId(undefined)
                                        }
                                      >
                                        取消
                                      </Button>
                                      <Button
                                        type="button"
                                        size="sm"
                                        variant="destructive"
                                        disabled={isBusy}
                                        onClick={async () => {
                                          setDeviceBusyId(d.id);
                                          try {
                                            const tok =
                                              await getValidAccessToken();
                                            await revokeCloudDevice(
                                              persisted.controlPlaneUrl,
                                              tok,
                                              d.id,
                                            );
                                            disposeHostSession(d.id, {
                                              removeRuntime: true,
                                            });
                                            setConfirmRevokeDeviceId(undefined);
                                            setEditingDeviceId(undefined);
                                            toast.success("已吊销设备访问权限");
                                            void qc.invalidateQueries({
                                              queryKey: ["cloud-web:devices"],
                                            });
                                          } catch (err) {
                                            toast.error(
                                              err instanceof Error
                                                ? err.message
                                                : String(err),
                                            );
                                          } finally {
                                            setDeviceBusyId(undefined);
                                          }
                                        }}
                                      >
                                        确认吊销
                                      </Button>
                                    </div>
                                  ) : (
                                    <Button
                                      type="button"
                                      size="sm"
                                      variant="ghost"
                                      disabled={isBusy}
                                      onClick={() =>
                                        setConfirmRevokeDeviceId(d.id)
                                      }
                                    >
                                      <Trash2 data-icon="inline-start" />
                                      吊销设备
                                    </Button>
                                  ))}
                              </div>
                            </div>
                          )}
                        </div>
                      );
                    })
                  )}
                </SettingsGroup>
              ) : (
                <>
                  <SettingsGroup title="外观与语言">
                    <SettingsRow
                      title="主题模式"
                      description="浅色与深色主题均采用黑白灰阶中性表面"
                    >
                      <ToggleGroup
                        type="single"
                        variant="segmented"
                        size="sm"
                        value={theme}
                        onValueChange={(v) => {
                          if (v) onThemeChange(v as Theme);
                        }}
                      >
                        <ToggleGroupItem value="system">跟随系统</ToggleGroupItem>
                        <ToggleGroupItem value="light">浅色</ToggleGroupItem>
                        <ToggleGroupItem value="dark">深色</ToggleGroupItem>
                      </ToggleGroup>
                    </SettingsRow>
                    <SettingsChoiceRow
                      title={t("hub.settings.language")}
                      description={t("hub.settings.languageDescription")}
                      value={languagePreference}
                      onChange={(value) => {
                        void changeLanguage(value);
                      }}
                      options={[
                        { value: "system", label: t("settings.system") },
                        ...languages,
                      ]}
                    />
                  </SettingsGroup>

                  <SettingsGroup title={t("hub.settings.reading")}>
                    <SettingsChoiceRow
                      title={t("hub.settings.sendShortcut")}
                      description={t("hub.settings.sendShortcutDescription")}
                      value={preferences.sendShortcut}
                      onChange={(value) => {
                        const next = sendShortcuts.find((o) => o === value);
                        if (next) updatePreferences({ sendShortcut: next });
                      }}
                      options={sendShortcuts.map((value) => ({
                        value,
                        label:
                          value === "enter"
                            ? "Enter"
                            : `${isMac ? "⌘" : "Ctrl"} + Enter`,
                      }))}
                    />
                    <SettingsChoiceRow
                      title={t("hub.settings.chatFontSize")}
                      description={t("hub.settings.chatFontSizeDescription")}
                      value={String(preferences.chatFontSize)}
                      onChange={(value) => {
                        const next = chatFontSizes.find(
                          (s) => String(s) === value,
                        );
                        if (next) updatePreferences({ chatFontSize: next });
                      }}
                      options={chatFontSizes.map((value) => ({
                        value: String(value),
                        label:
                          value === 14
                            ? t("hub.settings.defaultFontSize", { size: value })
                            : `${value} px`,
                      }))}
                    />
                    <SettingsChoiceRow
                      title={t("hub.settings.chatWidth")}
                      description={t("hub.settings.chatWidthDescription")}
                      value={preferences.chatWidth}
                      onChange={(value) => {
                        const next = chatWidths.find((w) => w === value);
                        if (next) updatePreferences({ chatWidth: next });
                      }}
                      options={chatWidths.map((value) => ({
                        value,
                        label: widthLabels[value],
                      }))}
                    />
                  </SettingsGroup>

                  {persisted.mode === "cloud" && (
                    <SettingsGroup title="浏览器后台推送">
                      <SettingsRow
                        id="cloud-web-push-switch"
                        title="零知识浏览器推送通知"
                        description={
                          !webPushSupported
                            ? "当前浏览器或非 HTTPS 环境不支持 Web Push"
                            : "宿主机端到端加密推送内容，由本浏览器 Service Worker 在本地解密展示，Lever Cloud 不可见任何明文。"
                        }
                      >
                        <div className="flex items-center gap-2">
                          {webPushData?.enabled && (
                            <Button
                              type="button"
                              size="sm"
                              variant="outline"
                              disabled={webPushBusy}
                              onClick={async () => {
                                setWebPushBusy(true);
                                try {
                                  const tok = await getValidAccessToken();
                                  await testCloudWebPush(
                                    persisted.controlPlaneUrl,
                                    tok,
                                    identity,
                                  );
                                  toast.success("已发送浏览器测试推送");
                                } catch (err) {
                                  toast.error(
                                    err instanceof Error
                                      ? err.message
                                      : String(err),
                                  );
                                } finally {
                                  setWebPushBusy(false);
                                }
                              }}
                            >
                              <Bell data-icon="inline-start" />
                              发送测试
                            </Button>
                          )}
                          <Switch
                            id="cloud-web-push-switch"
                            aria-label="零知识浏览器推送通知"
                            checked={Boolean(webPushData?.enabled)}
                            disabled={
                              !webPushSupported ||
                              !isCloudEndorsed ||
                              webPushBusy ||
                              cloudWebPushQuery.isLoading
                            }
                            onCheckedChange={async (enabled) => {
                              setWebPushBusy(true);
                              try {
                                const tok = await getValidAccessToken();
                                const sessions = activeConnectedSessionsMap();
                                if (enabled) {
                                  await enableCloudBrowserWebPush({
                                    controlPlaneUrl: persisted.controlPlaneUrl,
                                    accessToken: tok,
                                    identity,
                                    sessions,
                                  });
                                  syncedPushHostsRef.current.clear();
                                  toast.success("已开启端到端加密浏览器推送");
                                } else {
                                  await disableCloudBrowserWebPush({
                                    controlPlaneUrl: persisted.controlPlaneUrl,
                                    accessToken: tok,
                                    identity,
                                    sessions,
                                  });
                                  syncedPushHostsRef.current.clear();
                                  toast.success("已关闭浏览器推送并清除推送密钥");
                                }
                                await cloudWebPushQuery.refetch();
                              } catch (err) {
                                toast.error(
                                  err instanceof Error
                                    ? err.message
                                    : String(err),
                                );
                              } finally {
                                setWebPushBusy(false);
                              }
                            }}
                          />
                        </div>
                      </SettingsRow>

                      {webPushData?.enabled && (
                        <>
                          {(
                            [
                              {
                                key: "notifyRequests",
                                title: "审批与提问提醒",
                                checked: webPushData.notifyRequests,
                              },
                              {
                                key: "notifyAlerts",
                                title: "主动提醒与巡检通知",
                                checked: webPushData.notifyAlerts ?? true,
                              },
                              {
                                key: "notifyResults",
                                title: "任务完成提醒",
                                checked: webPushData.notifyResults,
                              },
                              {
                                key: "notifyFailures",
                                title: "失败与中断提醒",
                                checked: webPushData.notifyFailures,
                              },
                            ] as const
                          ).map((item) => (
                            <SettingsRow key={item.key} title={item.title}>
                              <Switch
                                aria-label={item.title}
                                checked={item.checked}
                                disabled={webPushBusy}
                                onCheckedChange={async (val) => {
                                  setWebPushBusy(true);
                                  try {
                                    const tok = await getValidAccessToken();
                                    await updateCloudBrowserWebPushPrefs({
                                      controlPlaneUrl:
                                        persisted.controlPlaneUrl,
                                      accessToken: tok,
                                      identity,
                                      sessions: activeConnectedSessionsMap(),
                                      prefs: { [item.key]: val },
                                    });
                                    syncedPushHostsRef.current.clear();
                                    await cloudWebPushQuery.refetch();
                                  } catch (err) {
                                    toast.error(
                                      err instanceof Error
                                        ? err.message
                                        : String(err),
                                    );
                                  } finally {
                                    setWebPushBusy(false);
                                  }
                                }}
                              />
                            </SettingsRow>
                          ))}
                        </>
                      )}
                    </SettingsGroup>
                  )}

                  {persisted.mode === "cloud" && cloudIdentities.length > 0 && (
                    <SettingsGroup title="已关联登录方式">
                      <SettingsRow
                        title="账号登录方式"
                        description="可在桌面端或移动端绑定多种登录方式，至少保留一种。"
                      >
                        <div className="flex flex-wrap items-center justify-end gap-1.5">
                          {cloudIdentities.map((id) => (
                            <span
                              key={`${id.provider}-${id.email ?? ""}`}
                              className="inline-flex items-center gap-1.5 rounded-md border border-border bg-background px-2 py-1 text-xs"
                            >
                              <OAuthProviderIcon
                                provider={id.provider}
                                className="size-3.5 shrink-0"
                              />
                              <span>{oauthProviderLabel(id.provider)}</span>
                              {cloudIdentities.length > 1 && (
                                <button
                                  type="button"
                                  className="ml-0.5 text-muted-foreground transition-colors hover:text-destructive"
                                  aria-label={`解绑 ${oauthProviderLabel(id.provider)}`}
                                  onClick={async () => {
                                    try {
                                      const tok = await getValidAccessToken();
                                      await unlinkAuthIdentity(
                                        persisted.controlPlaneUrl,
                                        tok,
                                        id.provider,
                                      );
                                      toast.success(
                                        `已解绑 ${oauthProviderLabel(id.provider)}`,
                                      );
                                      void cloudIdentitiesQuery.refetch();
                                    } catch (err) {
                                      toast.error(
                                        err instanceof Error
                                          ? err.message
                                          : String(err),
                                      );
                                    }
                                  }}
                                >
                                  ×
                                </button>
                              )}
                            </span>
                          ))}
                        </div>
                      </SettingsRow>
                    </SettingsGroup>
                  )}

                  {persisted.mode === "cloud" && (
                    <SettingsGroup title="活跃登录会话">
                      {cloudSessions.length === 0 ? (
                        <div className="px-4 py-5 text-center text-xs text-muted-foreground">
                          暂无其他活跃会话
                        </div>
                      ) : (
                        cloudSessions.map((s) => (
                          <SettingsRow
                            key={s.id}
                            title={
                              <span className="flex items-center gap-2">
                                <span className="truncate">
                                  {s.current
                                    ? "当前浏览器会话"
                                    : s.userAgent || "Lever 客户端"}
                                </span>
                                {s.current && (
                                  <Badge variant="secondary">当前</Badge>
                                )}
                              </span>
                            }
                            description={`有效期至 ${new Date(s.refreshExpiresAt).toLocaleDateString(i18n.resolvedLanguage)}`}
                          >
                            {!s.current && (
                              <Button
                                type="button"
                                size="sm"
                                variant="outline"
                                onClick={async () => {
                                  try {
                                    const tok = await getValidAccessToken();
                                    await revokeCloudSession(
                                      persisted.controlPlaneUrl,
                                      tok,
                                      s.id,
                                    );
                                    toast.success("已下线该会话");
                                    void cloudSessionsQuery.refetch();
                                  } catch (err) {
                                    toast.error(
                                      err instanceof Error
                                        ? err.message
                                        : String(err),
                                    );
                                  }
                                }}
                              >
                                下线
                              </Button>
                            )}
                          </SettingsRow>
                        ))
                      )}
                    </SettingsGroup>
                  )}

                  <SettingsGroup title="当前临时网页会话">
                    {persisted.mode === "cloud" && (
                      <SettingsRow
                        title={persisted.account.email}
                        description={
                          entitlements
                            ? `${entitlements.plan.toUpperCase()} 套餐 · 本月流量 ${formatBytes(usedBytes)} / ${formatBytes(entitlements.monthlyRelayBytes)}`
                            : "Lever Cloud 端到端加密会话"
                        }
                      >
                        <Badge variant="secondary">
                          {persisted.ephemeral
                            ? "关闭标签页即焚"
                            : "7 天记住本机"}
                        </Badge>
                      </SettingsRow>
                    )}
                    <SettingsRow
                      title="退出并清除本地密钥"
                      description="立即断开端到端加密通道、吊销本次临时浏览器授权并彻底抹除本地身份与推送密钥。"
                    >
                      <Button
                        variant="destructive"
                        size="sm"
                        onClick={() => void handleFullLogout()}
                      >
                        <Flame data-icon="inline-start" />
                        退出并清除密钥
                      </Button>
                    </SettingsRow>
                  </SettingsGroup>
                </>
              )}
            </div>
          </main>
        </div>
      );
    },
    [
      renderPageDevicesData,
      renderPageEntitlements,
      renderPageWebPush,
      renderPageSessions,
      renderPageIdentities,
      persisted,
      sidebarOpen,
      renderPageTunnels,
      identity,
      isCloudEndorsed,
      webPushSupported,
      webPushBusy,
      editingDeviceId,
      confirmRevokeDeviceId,
      deviceBusyId,
      theme,
      onThemeChange,
      languagePreference,
      preferences,
      updatePreferences,
      t,
      reconnectHost,
      disposeHostSession,
      getValidAccessToken,
      activeConnectedSessionsMap,
      handleFullLogout,
      cloudWebPushQuery,
      cloudSessionsQuery,
      cloudIdentitiesQuery,
      qc,
    ],
  );

  const prevCloudHostsRef = useRef<readonly HostRuntime[]>([]);

  // Build concurrent HostRuntimes for every host whose E2EE handshake has
  // yielded a NodeDescriptor. Always use `spaceId: hostId` so each host owns an
  // isolated Centrifuge realtime connection in `realtime.ts`'s pool.
  const cloudHostEntries = useMemo(() => {
    const orderedIds =
      sessionMode === "standalone"
        ? standaloneHostId
          ? [standaloneHostId]
          : []
        : verifiedHosts.map((h) => h.id);
    const cloudById = new Map(verifiedHosts.map((h) => [h.id, h]));
    const entries: Array<{
      hostId: string;
      node: NodeDescriptor;
      reconnecting: boolean;
    }> = [];
    const list: HostRuntime[] = [];

    for (const hostId of orderedIds) {
      const tunnel = tunnels[hostId];
      const dev = tunnel?.device;
      if (!dev?.node) continue;
      const cloudHost = cloudById.get(hostId);
      const reconnecting = tunnel.status === "reconnecting";
      const node: NodeDescriptor = {
        ...dev.node,
        nodeId: hostId,
        name: cloudHost?.name || dev.name || dev.node.name,
        online: tunnel.status === "connected",
        draining: Boolean(cloudHost?.draining || dev.node.draining),
      };
      let runtime = hostRuntimesRef.current.get(hostId);
      if (!runtime) {
        runtime = createHostRuntime({
          id: hostId,
          node,
          spaceId: hostId,
          reconnecting,
        });
        hostRuntimesRef.current.set(hostId, runtime);
      }
      entries.push({ hostId, node, reconnecting });
      list.push(runtime);
    }
    const hosts = sameHostList(prevCloudHostsRef.current, list)
      ? prevCloudHostsRef.current
      : (prevCloudHostsRef.current = list);
    return { hosts, entries };
  }, [sessionMode, standaloneHostId, verifiedHosts, tunnels]);

  const cloudHosts = cloudHostEntries.hosts;

  // Apply descriptor/reconnecting changes outside render so useSyncExternalStore
  // listeners are never notified synchronously during render.
  useLayoutEffect(() => {
    for (const { hostId, node, reconnecting } of cloudHostEntries.entries) {
      hostRuntimesRef.current
        .get(hostId)
        ?.updateDescriptor(node, undefined, undefined, hostId, reconnecting);
    }
  }, [cloudHostEntries]);

  const defaultCloudHost = useMemo(
    () => cloudHosts.find((h) => h.node?.online) ?? cloudHosts[0] ?? null,
    [cloudHosts],
  );

  const cloudDirectorySignature = cloudHostEntries.entries
    .map(
      ({ hostId, node }) =>
        `${hostId}:${node.name}:${node.online ? 1 : 0}:${node.draining ? 1 : 0}:${node.accessLevel}`,
    )
    .join("|");

  const cloudDirectory = useMemo<readonly NodeOverview[]>(
    () =>
      cloudHostEntries.entries.map(({ node }) => ({
        node,
        agents: [],
        chats: [],
        conversations: [],
        cursor: 0,
      })),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [cloudDirectorySignature],
  );

  const hubHost = useMemo<HubWorkbenchHost | undefined>(() => {
    if (!defaultCloudHost || cloudHosts.length === 0) return undefined;
    return {
      page: section,
      onPageChange: setSection,
      deviceSelector,
      renderNavigation,
      renderPage,
    };
  }, [
    defaultCloudHost,
    cloudHosts.length,
    section,
    deviceSelector,
    renderNavigation,
    renderPage,
  ]);

  // Mount ONE persistent Workbench App once at least one E2EE host is ready;
  // additional hosts seamlessly appear in HostRegistryProvider without remounting.
  if (hubHost && defaultCloudHost && cloudHosts.length > 0) {
    return (
      <HostRegistryProvider
        hosts={cloudHosts}
        localHost={null}
        nodeDirectory={cloudDirectory}
        nodeDirectoryLoaded={true}
      >
        <HostProvider host={defaultCloudHost}>
          <App
            key={
              persisted.mode === "cloud"
                ? persisted.account.id
                : persisted.hostId
            }
            hub={hubHost}
          />
        </HostProvider>
      </HostRegistryProvider>
    );
  }

  // Fallback shell while waiting for endorsement, online hosts, or initial E2EE handshakes
  const erroredTargets = targetHosts.filter(
    (t) => tunnels[t.hostId]?.status === "error",
  );
  const allTargetsErrored =
    targetHosts.length > 0 && erroredTargets.length === targetHosts.length;
  const firstTargetError = erroredTargets
    .map((t) => tunnels[t.hostId]?.error)
    .find(Boolean);
  const hasOfflineVerifiedHosts =
    persisted.mode === "cloud" &&
    verifiedHosts.length > 0 &&
    targetHosts.length === 0;

  const noop = () => {};
  return (
    <WorkbenchShell
      className="hub-workbench-shell"
      customNavigation={renderNavigation}
      secondarySidebarWidth={preferences.secondarySidebarWidth}
      page="agents"
      providers={[]}
      onPreview={noop}
      onAgents={() => setSection("agents")}
      onTasks={() => setSection("tasks")}
      onAutomations={() => setSection("automations")}
      onSkills={noop}
      onUsageStats={noop}
      onSettings={() => setSection("settings")}
      onPlugins={noop}
    >
      {section !== "agents" &&
      section !== "tasks" &&
      section !== "automations" ? (
        renderPage(section)
      ) : (
        <div className="workspace-frame agents-frame">
          <main className="workbench">
            <div className="flex flex-1 items-center justify-center p-6">
              <Empty>
                <EmptyHeader>
                  <div className="mb-2 flex justify-center">
                    <LeverMark size={48} />
                  </div>
                  <EmptyTitle>
                    {!isCloudEndorsed
                      ? "等待已有设备批准背书"
                      : allTargetsErrored
                        ? "无法连接到远端电脑"
                        : targetHosts.length > 0
                          ? "正在建立端到端加密通道…"
                          : hasOfflineVerifiedHosts
                            ? "暂无在线的云端工作机"
                            : "暂无已连接的云端工作机"}
                  </EmptyTitle>
                  <EmptyDescription>
                    {!isCloudEndorsed
                      ? `请在你的手机或电脑端「Lever Cloud → 云端设备」中找到「${persisted.deviceName}」并点击「背书」，批准后此处将自动进入工作台。`
                      : allTargetsErrored
                        ? firstTargetError ||
                          "目标电脑当前可能处于离线或休眠状态，请确认其已接入中继。"
                        : targetHosts.length > 0
                          ? targetHosts.length > 1
                            ? `正在并行验证 ${targetHosts.length} 台主机的 Ed25519 身份并协商 P-256 ECDH 会话密钥…`
                            : "正在验证主机 Ed25519 身份并协商 P-256 ECDH 会话密钥…"
                          : hasOfflineVerifiedHosts
                            ? "你的云端工作机当前均处于离线或休眠状态，上线后将自动建立端到端加密连接。"
                            : "请先在你的 Mac / Linux / Windows 电脑端登录 Lever Cloud，之后即可在此端到端远程操控。"}
                  </EmptyDescription>
                </EmptyHeader>
                <div className="flex flex-wrap items-center justify-center gap-2">
                  {allTargetsErrored && (
                    <Button
                      size="sm"
                      variant="outline"
                      onClick={() => {
                        for (const target of erroredTargets) {
                          reconnectHost(target.hostId);
                        }
                      }}
                    >
                      <RefreshCw data-icon="inline-start" />
                      重试连接
                    </Button>
                  )}
                  {hasOfflineVerifiedHosts && (
                    <>
                      <Button
                        size="sm"
                        variant="outline"
                        onClick={() =>
                          void qc.invalidateQueries({
                            queryKey: ["cloud-web:devices"],
                          })
                        }
                      >
                        <RefreshCw data-icon="inline-start" />
                        刷新状态
                      </Button>
                      <Button
                        size="sm"
                        variant="outline"
                        onClick={() => setSection("devices")}
                      >
                        查看设备
                      </Button>
                    </>
                  )}
                  <Button
                    size="sm"
                    variant="ghost"
                    onClick={() => void handleFullLogout()}
                  >
                    <LogOut data-icon="inline-start" />
                    退出并清除密钥
                  </Button>
                </div>
              </Empty>
            </div>
          </main>
        </div>
      )}
    </WorkbenchShell>
  );
}
