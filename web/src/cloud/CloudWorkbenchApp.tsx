import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { QRCodeSVG } from "qrcode.react";
import { toast } from "sonner";
import {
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
  queryClient,
  setApiWebSocketFactory,
  setPeerNode,
} from "@/api/client";
import type { Device } from "@/api/hub.gen";
import { setRealtimeWebSocketFactory } from "@/api/realtime";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Empty,
  EmptyDescription,
  EmptyHeader,
  EmptyTitle,
} from "@/components/ui/empty";
import { Input } from "@/components/ui/input";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import {
  ICON_RAIL_WIDTH,
  NAVIGATION_MAX_WIDTH,
  WorkbenchShell,
  type NavigationSizing,
} from "@/components/workbench/PrimaryNavigation";
import { SecondarySidebar } from "@/components/workbench/SecondarySidebar";
import { usePreferences } from "@/features/settings/Preferences";
import { SettingsGroup, SettingsRow } from "@/features/settings/SettingsControls";
import { useTheme, type Theme } from "@/hooks/useTheme";
import { HubNavIcon, LeverMark } from "@/hub/ui";
import { copyTextToClipboard } from "@/lib/clipboard";
import { cn } from "@/lib/utils";
import {
  CloudAPIError,
  exchangeOAuthCode,
  generatePKCE,
  getAuthProviders,
  getCloudMe,
  listCloudDevices,
  logoutCloud,
  mintWebE2EEConnectTicket,
  normalizeOrigin,
  pollWebQRLogin,
  refreshCloudSession,
  registerWebEphemeralDevice,
  revokeCloudDevice,
  startEmailOTP,
  startOAuthLogin,
  startWebQRLogin,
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
  oauthProviderLabel,
} from "./OAuthProviderButtons";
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

const DEFAULT_CONTROL_PLANE = "https://api.lever.wang";
const STORAGE_KEY = "lever.cloud.web.session.v1";
const OAUTH_PENDING_KEY = "lever.cloud.oauth.pending.v1";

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

function clearWorkbenchQueries() {
  queryClient.removeQueries({
    predicate: (q) => !String(q.queryKey[0] ?? "").startsWith("cloud-web:"),
  });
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
    setPeerNode(null);
    clearPersistedSession();
    clearWorkbenchQueries();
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
      onUpdatePersisted={(next) => {
        savePersistedSession(next);
        setStored(next);
      }}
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
  const { preferences } = usePreferences();
  const [section, setSection] = useState<HubPrimaryPage>("agents");
  const [sidebarOpen, setSidebarOpen] = useState(true);
  const [tunnelStatus, setTunnelStatus] = useState<WebE2EEStatus>("connecting");
  const [tunnelError, setTunnelError] = useState("");
  const [hostDevice, setHostDevice] = useState<Device | null>(null);
  const sessionRef = useRef<WebE2EEHostSession | null>(null);
  const persistedRef = useRef(persisted);
  persistedRef.current = persisted;

  // Token auto-refresh helper for Cloud mode
  const getValidAccessToken = useCallback(async (): Promise<string> => {
    const cur = persistedRef.current;
    if (cur.mode !== "cloud") return "";
    const expMs = Date.parse(cur.session.accessExpiresAt);
    if (Number.isFinite(expMs) && expMs - Date.now() > 60_000) {
      return cur.session.accessToken;
    }
    const refreshed = await refreshCloudSession(cur.controlPlaneUrl, cur.session.refreshToken);
    const updated: PersistedCloudSession = {
      ...cur,
      account: refreshed.account,
      session: refreshed.session,
    };
    onUpdatePersisted(updated);
    return refreshed.session.accessToken;
  }, [onUpdatePersisted]);

  // Fetch & locally verify Cloud devices (polls every 3s while unendorsed, 15s once endorsed)
  const cloudDevicesQuery = useQuery({
    queryKey: ["cloud-web:devices", persisted.mode === "cloud" ? persisted.account.id : "none"],
    enabled: persisted.mode === "cloud",
    queryFn: async () => {
      const cur = persistedRef.current;
      if (cur.mode !== "cloud") return null;
      const token = await getValidAccessToken();
      const [{ devices, policyVersion }, me] = await Promise.all([
        listCloudDevices(cur.controlPlaneUrl, token),
        getCloudMe(cur.controlPlaneUrl, token).catch(() => null),
      ]);
      const pinned = cur.pinnedRootPubB64 ? b64Decode(cur.pinnedRootPubB64) : null;
      const verifiedMap = await verifyEndorsementChain(cur.account.id, devices, pinned);

      // Pin root public key on first verified sync
      if (!cur.pinnedRootPubB64) {
        for (const d of verifiedMap.values()) {
          if (d.isRoot && d.publicKey) {
            onUpdatePersisted({
              ...cur,
              pinnedRootPubB64: d.publicKey,
              entitlements: me?.entitlements ?? cur.entitlements,
            });
            break;
          }
        }
      } else if (me?.entitlements) {
        onUpdatePersisted({ ...cur, entitlements: me.entitlements });
      }

      const selfVerified = verifiedMap.get(identity.deviceId) ?? null;
      const hosts = Array.from(verifiedMap.values()).filter(
        (d) => d.id !== identity.deviceId && (d.role === "workstation" || d.role === "executor"),
      );
      return {
        policyVersion,
        devices,
        verifiedMap,
        selfVerified,
        hosts,
        entitlements: me?.entitlements ?? cur.entitlements,
      };
    },
    refetchInterval: (q) => (q.state.data?.selfVerified ? 15_000 : 3_000),
    retry: (count, err) => {
      if (err instanceof CloudAPIError && err.status === 401) return false;
      return count < 2;
    },
  });

  // Select active host (prefer saved hostId -> online host -> first verified host)
  const verifiedHosts: CloudDevice[] = cloudDevicesQuery.data?.hosts ?? [];
  const activeHostId = useMemo(() => {
    if (persisted.mode === "standalone") return persisted.hostId;
    if (persisted.activeHostId && verifiedHosts.some((h) => h.id === persisted.activeHostId)) {
      return persisted.activeHostId;
    }
    const online = verifiedHosts.find((h) => h.online);
    return online?.id ?? verifiedHosts[0]?.id ?? "";
  }, [persisted, verifiedHosts]);

  const activeCloudHost = useMemo(
    () => verifiedHosts.find((h) => h.id === activeHostId) ?? null,
    [verifiedHosts, activeHostId],
  );

  const isCloudEndorsed =
    persisted.mode === "standalone" || Boolean(cloudDevicesQuery.data?.selfVerified);

  // Establish & bind the `web-e2ee` v2 E2EE session whenever activeHostId changes
  useEffect(() => {
    setHostDevice(null);
    setTunnelError("");
    bindMobileNodeRequests(undefined);
    bindNodeBlobFetcher(undefined);
    setApiWebSocketFactory(undefined);
    setRealtimeWebSocketFactory(null);
    setPeerNode(null);
    clearWorkbenchQueries();

    if (!isCloudEndorsed || !activeHostId) {
      return;
    }

    let hostPubRaw: Uint8Array<ArrayBuffer>;
    let authCfg: ConstructorParameters<typeof WebE2EEHostSession>[0]["auth"];

    if (persisted.mode === "cloud") {
      if (!activeCloudHost) return;
      hostPubRaw = b64Decode(activeCloudHost.publicKey);
      const accountId = persisted.account.id;
      const deviceName = persisted.deviceName;
      authCfg = {
        mode: "cloud_ephemeral",
        accountId,
        deviceName,
        getConnectTarget: async () => {
          const cur = persistedRef.current;
          if (cur.mode !== "cloud") throw new Error("not in cloud mode");
          const token = await getValidAccessToken();
          const ct = await mintWebE2EEConnectTicket(
            cur.controlPlaneUrl,
            token,
            identity,
            activeHostId,
          );
          const relayEndpoint = ct.customRelayUrl || ct.relay.endpoint;
          return { relayEndpoint, ticket: ct.ticket };
        },
      };
    } else {
      hostPubRaw = b64Decode(persisted.hostPubB64);
      authCfg = {
        mode: "standalone",
        relayEndpoint: persisted.relayEndpoint,
        relaySecret: persisted.relaySecret,
        deviceName: persisted.deviceName,
        pairCode: persisted.pairCode,
        grant: persisted.grant,
        onGrantIssued: (grant) => {
          const cur = persistedRef.current;
          if (cur.mode === "standalone" && cur.grant !== grant) {
            onUpdatePersisted({ ...cur, grant, pairCode: undefined });
          }
        },
      };
    }

    const sess = new WebE2EEHostSession({
      hostId: activeHostId,
      hostPublicKeyRaw: hostPubRaw,
      identity,
      auth: authCfg,
      onStatus: (st, detail) => {
        setTunnelStatus(st);
        if (detail) setTunnelError(detail);
      },
      onHostDescriptor: (dev) => {
        setHostDevice(dev);
        if (dev.node) {
          setPeerNode({
            nodeId: activeHostId,
            node: dev.node,
            spaceId: dev.spaceId || activeHostId,
          });
        }
      },
    });
    sessionRef.current = sess;

    bindMobileNodeRequests((path, method, body, signal) =>
      sess.requestNodeApi(path, method, body, signal),
    );
    bindNodeBlobFetcher((path, signal) => sess.fetchNodeBlob(path, signal));
    setApiWebSocketFactory((url, protocols) => sess.createWebSocket(url, protocols));
    setRealtimeWebSocketFactory(sess.createWebSocketConstructor());

    let cancelled = false;
    sess.connect().catch((err) => {
      if (cancelled) return;
      setTunnelStatus("error");
      setTunnelError(err instanceof Error ? err.message : String(err));
    });

    return () => {
      cancelled = true;
      if (sessionRef.current === sess) {
        sessionRef.current = null;
      }
      sess.dispose();
      bindMobileNodeRequests(undefined);
      bindNodeBlobFetcher(undefined);
      setApiWebSocketFactory(undefined);
      setRealtimeWebSocketFactory(null);
      setPeerNode(null);
    };
  }, [
    activeHostId,
    activeCloudHost?.publicKey,
    isCloudEndorsed,
    persisted.mode,
    identity,
    getValidAccessToken,
  ]);

  const handleFullLogout = useCallback(async () => {
    if (persisted.mode === "standalone" && sessionRef.current) {
      await sessionRef.current.unpair();
    }
    sessionRef.current?.dispose();
    await onBurnLogout();
  }, [persisted.mode, onBurnLogout]);

  const renderNavigation = useCallback(
    (navigation: NavigationSizing) => {
      const { sizing, restingWidth, width, resizing, toggle, handleProps } = navigation;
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

          <button
            type="button"
            className={cn("navigation-item", section === "settings" && "active")}
            aria-label="设置"
            title="设置"
            aria-current={section === "settings" ? "page" : undefined}
            onClick={() => setSection("settings")}
          >
            <HubNavIcon name="settings" />
            <span>设置</span>
          </button>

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
    [section],
  );

  const deviceSelector = useMemo(() => {
    if (persisted.mode === "standalone") {
      return (
        <div className="mx-(--sidebar-gutter) mb-1 flex items-center gap-1.5 rounded-md border border-(--surface-border) bg-muted/40 px-2.5 py-1 text-[11px] text-muted-foreground">
          <span
            className={cn(
              "size-1.5 shrink-0 rounded-full",
              tunnelStatus === "connected"
                ? "bg-emerald-500"
                : tunnelStatus === "error"
                  ? "bg-destructive"
                  : "bg-amber-500",
            )}
          />
          <span className="truncate">
            {hostDevice?.name || persisted.hostId.slice(0, 8)} · 端到端加密
          </span>
        </div>
      );
    }
    if (verifiedHosts.length === 0) return undefined;
    return (
      <div className="mx-(--sidebar-gutter) mb-1 flex flex-col gap-1">
        {verifiedHosts.length > 1 ? (
          <Select
            value={activeHostId}
            onValueChange={(nextId) => {
              onUpdatePersisted({ ...persisted, activeHostId: nextId });
            }}
          >
            <SelectTrigger size="sm" className="h-8 w-full text-xs" aria-label="切换主机">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {verifiedHosts.map((h) => (
                <SelectItem key={h.id} value={h.id}>
                  <span className="inline-flex items-center gap-1.5">
                    <span
                      className={cn(
                        "size-1.5 rounded-full",
                        h.online ? "bg-emerald-500" : "bg-muted-foreground/45",
                      )}
                    />
                    <span>{h.name}</span>
                  </span>
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        ) : (
          <div className="flex items-center gap-1.5 rounded-md border border-(--surface-border) bg-muted/40 px-2.5 py-1 text-[11px] text-muted-foreground">
            <span
              className={cn(
                "size-1.5 shrink-0 rounded-full",
                tunnelStatus === "connected"
                  ? "bg-emerald-500"
                  : tunnelStatus === "error"
                    ? "bg-destructive"
                    : "bg-amber-500",
              )}
            />
            <span className="truncate">
              {activeCloudHost?.name || hostDevice?.name || "主机"} ·{" "}
              {tunnelStatus === "connected"
                ? "E2EE 已连接"
                : tunnelStatus === "reconnecting"
                  ? "正在重连…"
                  : tunnelStatus === "error"
                    ? "连接中断"
                    : "加密握手中…"}
            </span>
          </div>
        )}
      </div>
    );
  }, [persisted, verifiedHosts, activeHostId, activeCloudHost, hostDevice, tunnelStatus, onUpdatePersisted]);

  const renderPage = useCallback(
    (page: Exclude<HubPrimaryPage, "agents" | "tasks">) => {
      const devices = cloudDevicesQuery.data?.devices.filter((d) => !d.revokedAt) ?? [];
      const verifiedMap = cloudDevicesQuery.data?.verifiedMap;
      const entitlements =
        persisted.mode === "cloud"
          ? cloudDevicesQuery.data?.entitlements ?? persisted.entitlements
          : undefined;
      const usedBytes = entitlements
        ? (entitlements.usedBytesIn ?? 0) + (entitlements.usedBytesOut ?? 0)
        : 0;

      return (
        <div className={cn("workspace-frame", page === "settings" && "settings-page")}>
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
                  onClick={() => void qc.invalidateQueries({ queryKey: ["cloud-web:devices"] })}
                >
                  <RefreshCw className="size-4" />
                </Button>
              )}
            </div>
            <div className="px-(--sidebar-gutter) py-2 text-xs leading-relaxed text-muted-foreground">
              {page === "devices"
                ? "所有主机公钥均在浏览器本地沿根设备背书链校验，盲中继无法解密任何对话或文件。"
                : "陌生电脑使用完毕后，点击「退出并清除本地密钥」即可彻底撤销并抹除本地临时身份。"}
            </div>
          </SecondarySidebar>

          <main className="workbench overflow-y-auto px-(--page-gutter) py-6">
            <div className="mx-auto flex w-full max-w-[720px] flex-col gap-6">
              {page === "devices" ? (
                <SettingsGroup title="已连接的远端设备">
                  {persisted.mode === "standalone" ? (
                    <SettingsRow
                      title={hostDevice?.name || persisted.hostId}
                      description={`独立盲中继 ${persisted.relayEndpoint} · ${tunnelStatus === "connected" ? "端到端已连接" : tunnelError || "连接中"}`}
                    >
                      <Badge variant="outline">
                        <Radio className="mr-1 size-3" />
                        自部署中继
                      </Badge>
                    </SettingsRow>
                  ) : devices.length === 0 ? (
                    <div className="px-4 py-6 text-center text-xs text-muted-foreground">
                      暂无已登记设备
                    </div>
                  ) : (
                    devices.map((d) => {
                      const isSelf = d.id === identity.deviceId;
                      const isHost = d.role === "workstation" || d.role === "executor";
                      const isVerified = Boolean(verifiedMap?.has(d.id));
                      return (
                        <SettingsRow
                          key={d.id}
                          title={
                            <span className="flex flex-wrap items-center gap-2">
                              <span
                                className={cn(
                                  "size-1.5 shrink-0 rounded-full",
                                  d.online ? "bg-emerald-500" : "bg-muted-foreground/40",
                                )}
                              />
                              {d.platform === "ios" || d.platform === "android" ? (
                                <Smartphone className="size-3.5 text-muted-foreground" />
                              ) : isHost ? (
                                <Laptop className="size-3.5 text-muted-foreground" />
                              ) : (
                                <Monitor className="size-3.5 text-muted-foreground" />
                              )}
                              <span className="text-[13px] font-medium">{d.name}</span>
                              {isSelf && <Badge variant="secondary">当前浏览器</Badge>}
                              {d.isRoot && <Badge variant="outline">根设备</Badge>}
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
                            </span>
                          }
                          description={`${d.platform} · ${d.role}${d.relayRegion ? ` · ${d.relayRegion}` : ""}`}
                        >
                          <div className="flex items-center gap-2">
                            {isHost && isVerified && d.id !== activeHostId && (
                              <Button
                                size="sm"
                                variant="outline"
                                onClick={() => {
                                  onUpdatePersisted({ ...persisted, activeHostId: d.id });
                                  setSection("agents");
                                }}
                              >
                                切换工作台
                              </Button>
                            )}
                            {!isSelf && (
                              <Button
                                size="sm"
                                variant="ghost"
                                onClick={async () => {
                                  try {
                                    const tok = await getValidAccessToken();
                                    await revokeCloudDevice(persisted.controlPlaneUrl, tok, d.id);
                                    toast.success("已撤销设备访问权限");
                                    void qc.invalidateQueries({ queryKey: ["cloud-web:devices"] });
                                  } catch (err) {
                                    toast.error(err instanceof Error ? err.message : String(err));
                                  }
                                }}
                              >
                                <Trash2 data-icon="inline-start" />
                                吊销
                              </Button>
                            )}
                          </div>
                        </SettingsRow>
                      );
                    })
                  )}
                </SettingsGroup>
              ) : (
                <>
                  <SettingsGroup title="外观">
                    <SettingsRow title="主题模式" description="浅色与深色主题均采用黑白灰阶中性表面">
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
                  </SettingsGroup>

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
                          {persisted.ephemeral ? "关闭标签页即焚" : "7 天记住本机"}
                        </Badge>
                      </SettingsRow>
                    )}
                    <SettingsRow
                      title="退出并清除本地密钥"
                      description="立即断开端到端加密通道、吊销本次临时浏览器授权并彻底抹除本地存储。"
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
      cloudDevicesQuery.data,
      persisted,
      sidebarOpen,
      hostDevice,
      tunnelStatus,
      tunnelError,
      identity.deviceId,
      activeHostId,
      theme,
      onThemeChange,
      onUpdatePersisted,
      getValidAccessToken,
      handleFullLogout,
      qc,
    ],
  );

  const hubHost = useMemo<HubWorkbenchHost | undefined>(() => {
    if (!hostDevice?.node || !activeHostId) return undefined;
    return {
      page: section,
      onPageChange: setSection,
      activeNode: hostDevice.node,
      deviceSelector,
      renderNavigation,
      renderPage,
    };
  }, [hostDevice, activeHostId, section, deviceSelector, renderNavigation, renderPage]);

  // Once E2EE handshake completes and NodeDescriptor is loaded, mount Lever's FULL Workbench App!
  if (hubHost && activeHostId) {
    return <App key={activeHostId} hub={hubHost} />;
  }

  // Fallback shell while waiting for endorsement, host selection, or initial E2EE handshake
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
      onAutomations={noop}
      onSkills={noop}
      onUsageStats={noop}
      onSettings={() => setSection("settings")}
      onPlugins={noop}
    >
      {section !== "agents" && section !== "tasks" ? (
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
                      : tunnelStatus === "error"
                        ? "无法连接到远端电脑"
                        : activeHostId
                          ? "正在建立端到端加密通道…"
                          : "暂无已在线的云端工作机"}
                  </EmptyTitle>
                  <EmptyDescription>
                    {!isCloudEndorsed
                      ? `请在你的手机或电脑端「Lever Cloud → 云端设备」中找到「${persisted.deviceName}」并点击「背书」，批准后此处将自动进入工作台。`
                      : tunnelStatus === "error"
                        ? tunnelError || "目标电脑当前可能处于离线或休眠状态，请确认其已接入中继。"
                        : activeHostId
                          ? "正在验证主机 Ed25519 身份并协商 P-256 ECDH 会话密钥…"
                          : "请先在你的 Mac / Linux / Windows 电脑端登录 Lever Cloud，之后即可在此端到端远程操控。"}
                  </EmptyDescription>
                </EmptyHeader>
                <div className="flex flex-wrap items-center justify-center gap-2">
                  {tunnelStatus === "error" && (
                    <Button
                      size="sm"
                      variant="outline"
                      onClick={() => void sessionRef.current?.connect().catch(() => {})}
                    >
                      <RefreshCw data-icon="inline-start" />
                      重试连接
                    </Button>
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
