import { useEffect, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  CheckCircle2,
  Cloud,
  Copy,
  ExternalLink,
  KeyRound,
  Loader2,
  LogOut,
  Radio,
  RefreshCw,
  ShieldCheck,
  Trash2,
  Unlink,
} from "lucide-react";
import { toast } from "sonner";
import { api } from "@/api/client";
import {
  OAuthProviderButtons,
  OAuthProviderIcon,
  oauthProviderLabel,
  type OAuthProviderDescriptor,
} from "@/cloud/OAuthProviderButtons";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { copyTextToClipboard } from "@/lib/clipboard";
import { SettingsGroup, SettingsRow } from "./SettingsControls";

interface RelayStatus {
  enabled: boolean;
  endpoint?: string;
  quicPort?: number;
  tlsPin?: string;
  hasSecret: boolean;
  online: boolean;
  transport?: string;
  error?: string;
  deviceId: string;
}

interface CloudEntitlements {
  plan: string;
  status: string;
  maxOnlineHosts: number;
  maxDevices: number;
  monthlyRelayBytes: number;
  usedBytesIn: number;
  usedBytesOut: number;
  monthKey?: string;
}

interface CloudDeviceView {
  id: string;
  name: string;
  platform: string;
  role: string;
  isRoot: boolean;
  online: boolean;
  revokedAt?: string;
  verifiedEndorsed: boolean;
  current: boolean;
}

interface CloudAuthIdentity {
  provider: string;
  email?: string;
  createdAt: string;
}

interface CloudAuthProvidersResponse {
  emailOtp: boolean;
  oauth: OAuthProviderDescriptor[];
}

interface PendingDesktopOAuth {
  provider: string;
  intent: "login" | "link";
  loginId: string;
  pollSecret: string;
  codeVerifier: string;
  authUrl: string;
  controlPlaneUrl: string;
  expiresAt: string;
}

interface CloudStatus {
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
  error?: string;
  policyVersion?: number;
  entitlements?: CloudEntitlements;
  devices?: CloudDeviceView[];
  identities?: CloudAuthIdentity[];
}

const ROLE_LABELS: Record<string, string> = {
  workstation: "工作机",
  executor: "仅执行",
  controller: "控制端",
};

function formatBytes(bytes: number): string {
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

export function CloudRelaySection({ visible = true }: { visible?: boolean }) {
  const qc = useQueryClient();

  const cloudQuery = useQuery({
    queryKey: ["remote", "cloud-status"],
    enabled: visible,
    queryFn: () => api<CloudStatus>("/remote", { action: "cloud_status" }),
    refetchInterval: visible ? 8000 : false,
  });

  const relayQuery = useQuery({
    queryKey: ["remote", "relay-status"],
    enabled: visible,
    queryFn: () => api<RelayStatus>("/remote", { action: "relay_status" }),
    refetchInterval: visible ? 8000 : false,
  });

  // Cloud OTP state
  const [email, setEmail] = useState("");
  const [code, setCode] = useState("");
  const [otpSent, setOtpSent] = useState(false);
  const [showAdvancedCloud, setShowAdvancedCloud] = useState(false);
  const [controlPlaneUrl, setControlPlaneUrl] = useState("");
  const [recoveryKeyBanner, setRecoveryKeyBanner] = useState("");
  const [recoverDialogOpen, setRecoverDialogOpen] = useState(false);
  const [recoverInput, setRecoverInput] = useState("");
  const [webQrLink, setWebQrLink] = useState("");
  const [deleteDialogOpen, setDeleteDialogOpen] = useState(false);
  const [pendingOAuth, setPendingOAuth] = useState<PendingDesktopOAuth | null>(
    null,
  );
  const [startingOAuthProvider, setStartingOAuthProvider] = useState<
    string | null
  >(null);

  const effectiveControlPlaneUrl =
    controlPlaneUrl.trim() || cloudQuery.data?.controlPlaneUrl || "";

  const providersQuery = useQuery({
    queryKey: ["remote", "cloud-providers", effectiveControlPlaneUrl],
    queryFn: () =>
      api<CloudAuthProvidersResponse>("/remote", {
        action: "cloud_providers",
        cloud: effectiveControlPlaneUrl
          ? { controlPlaneUrl: effectiveControlPlaneUrl }
          : undefined,
      }),
    staleTime: 60_000,
    retry: false,
  });

  // Standalone relay form state
  const [relayExpanded, setRelayExpanded] = useState(false);
  const [relayEndpoint, setRelayEndpoint] = useState("");
  const [relayQuicPort, setRelayQuicPort] = useState("");
  const [relaySecret, setRelaySecret] = useState("");
  const [relayTlsPin, setRelayTlsPin] = useState("");
  const [relayInitialized, setRelayInitialized] = useState(false);

  useEffect(() => {
    const data = relayQuery.data;
    if (!data || relayInitialized) return;
    setRelayEndpoint(data.endpoint ?? "");
    setRelayQuicPort(data.quicPort ? String(data.quicPort) : "");
    setRelayTlsPin(data.tlsPin ?? "");
    setRelayExpanded(data.enabled);
    setRelayInitialized(true);
  }, [relayQuery.data, relayInitialized]);

  const invalidateAll = () => {
    void qc.invalidateQueries({ queryKey: ["remote"] });
    void qc.invalidateQueries({ queryKey: ["nodes"] });
  };

  // Poll active browser OAuth login/link flow until completed, failed, or expired.
  useEffect(() => {
    if (!pendingOAuth) return;
    let cancelled = false;
    let inFlight = false;

    const pollOnce = async () => {
      if (cancelled || inFlight) return;
      inFlight = true;
      try {
        const res = await api<{
          status: "pending" | "completed" | "failed" | "expired";
          intent?: "login" | "link";
          provider?: string;
          error?: string;
          recoveryKey?: string;
        }>("/remote", {
          action: "cloud_oauth_poll",
          cloud: {
            loginId: pendingOAuth.loginId,
            pollSecret: pendingOAuth.pollSecret,
            codeVerifier: pendingOAuth.codeVerifier,
            controlPlaneUrl: pendingOAuth.controlPlaneUrl || undefined,
          },
        });
        if (cancelled) return;
        if (res.status === "completed") {
          setPendingOAuth(null);
          if (res.recoveryKey) {
            setRecoveryKeyBanner(res.recoveryKey);
          }
          toast.success(
            pendingOAuth.intent === "link"
              ? `已关联 ${oauthProviderLabel(pendingOAuth.provider)} 登录`
              : `已通过 ${oauthProviderLabel(pendingOAuth.provider)} 登录 Lever Cloud`,
          );
          invalidateAll();
        } else if (res.status === "failed") {
          setPendingOAuth(null);
          toast.error(res.error || "授权登录失败，请重试");
        } else if (res.status === "expired") {
          setPendingOAuth(null);
          toast.error("授权链接已过期，请重新发起登录");
        }
      } catch {
        // Ignore transient polling errors while user finishes browser consent.
      } finally {
        inFlight = false;
      }
    };

    const timer = window.setInterval(() => {
      void pollOnce();
    }, 1500);
    return () => {
      cancelled = true;
      window.clearInterval(timer);
    };
  }, [pendingOAuth]);

  const startOAuth = async (provider: string, intent: "login" | "link") => {
    setStartingOAuthProvider(provider);
    try {
      const res = await api<{
        loginId: string;
        provider: string;
        authUrl: string;
        pollSecret: string;
        codeVerifier: string;
        expiresAt: string;
        controlPlaneUrl: string;
      }>("/remote", {
        action: "cloud_oauth_start",
        cloud: {
          provider,
          intent,
          clientType: "desktop",
          controlPlaneUrl:
            intent === "login"
              ? controlPlaneUrl.trim() || undefined
              : undefined,
        },
      });
      setPendingOAuth({
        provider: res.provider || provider,
        intent,
        loginId: res.loginId,
        pollSecret: res.pollSecret,
        codeVerifier: res.codeVerifier,
        authUrl: res.authUrl,
        controlPlaneUrl: res.controlPlaneUrl || effectiveControlPlaneUrl,
        expiresAt: res.expiresAt,
      });
      window.open(res.authUrl, "_blank", "noopener,noreferrer");
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err));
    } finally {
      setStartingOAuthProvider(null);
    }
  };

  const startOtpMutation = useMutation({
    mutationFn: () =>
      api<{ challengeId: string; expiresIn: number }>("/remote", {
        action: "cloud_email_start",
        cloud: {
          email: email.trim(),
          controlPlaneUrl: controlPlaneUrl.trim() || undefined,
        },
      }),
    onSuccess: () => {
      setOtpSent(true);
      toast.success("验证码已发送到邮箱");
    },
    onError: (err) => {
      toast.error(err instanceof Error ? err.message : String(err));
    },
  });

  const verifyOtpMutation = useMutation({
    mutationFn: () =>
      api<{
        status: CloudStatus;
        recoveryKey?: string;
        devices?: CloudDeviceView[];
      }>("/remote", {
        action: "cloud_email_verify",
        cloud: {
          email: email.trim(),
          code: code.trim(),
          controlPlaneUrl: controlPlaneUrl.trim() || undefined,
        },
      }),
    onSuccess: (res) => {
      setCode("");
      setOtpSent(false);
      if (res.recoveryKey) {
        setRecoveryKeyBanner(res.recoveryKey);
      }
      toast.success("已登录 Lever Cloud");
      invalidateAll();
    },
    onError: (err) => {
      toast.error(err instanceof Error ? err.message : String(err));
    },
  });

  const cloudActionMutation = useMutation({
    mutationFn: (payload: Record<string, unknown>) =>
      api<Record<string, unknown>>("/remote", payload),
    onSuccess: (res, payload) => {
      const action = String(payload.action ?? "");
      if (action === "cloud_sync") {
        toast.success("已同步云端设备");
      } else if (action === "cloud_endorse") {
        toast.success("已为目标设备签发端到端背书");
      } else if (action === "cloud_revoke_device") {
        toast.success("已吊销该设备并断开中继");
      } else if (action === "cloud_logout") {
        setRecoveryKeyBanner("");
        toast.success("已退出 Lever Cloud");
      } else if (action === "cloud_delete_account") {
        setDeleteDialogOpen(false);
        setRecoveryKeyBanner("");
        toast.success("已注销 Lever Cloud 账号");
      } else if (action === "cloud_recover_root") {
        setRecoverDialogOpen(false);
        setRecoverInput("");
        const nextKey =
          typeof res?.recoveryKey === "string" ? res.recoveryKey : "";
        if (nextKey) setRecoveryKeyBanner(nextKey);
        toast.success("已接管为新的根设备");
      } else if (action === "cloud_unlink_identity") {
        toast.success("已解除关联该登录方式");
      } else if (action === "cloud_checkout" || action === "cloud_portal") {
        const url = typeof res?.url === "string" ? res.url : "";
        if (url) {
          window.open(url, "_blank", "noopener,noreferrer");
        }
      }
      invalidateAll();
    },
    onError: (err) => {
      toast.error(err instanceof Error ? err.message : String(err));
    },
  });

  const relaySaveMutation = useMutation({
    mutationFn: () => {
      const parsedPort = relayQuicPort.trim()
        ? Number.parseInt(relayQuicPort.trim(), 10)
        : 0;
      if (
        relayQuicPort.trim() &&
        (!Number.isInteger(parsedPort) || parsedPort < 1 || parsedPort > 65535)
      ) {
        throw new Error("QUIC 端口必须是 1-65535 之间的整数");
      }
      return api<RelayStatus>("/remote", {
        action: "relay_save",
        relay: {
          enabled: true,
          endpoint: relayEndpoint.trim(),
          quicPort: parsedPort,
          secret: relaySecret.trim(),
          tlsPin: relayTlsPin.trim(),
        },
      });
    },
    onSuccess: () => {
      setRelaySecret("");
      toast.success("独立盲中继配置已保存");
      invalidateAll();
    },
    onError: (err) => {
      toast.error(err instanceof Error ? err.message : String(err));
    },
  });

  const relayDisconnectMutation = useMutation({
    mutationFn: () =>
      api<RelayStatus>("/remote", { action: "relay_disconnect" }),
    onSuccess: () => {
      setRelayExpanded(false);
      toast.success("已断开独立盲中继");
      invalidateAll();
    },
    onError: (err) => {
      toast.error(err instanceof Error ? err.message : String(err));
    },
  });

  const copyText = async (text: string, label: string) => {
    try {
      await copyTextToClipboard(text);
      toast.success(label);
    } catch {
      toast.error("复制失败");
    }
  };

  const cloud = cloudQuery.data;
  const relay = relayQuery.data;
  const oauthProviders = (providersQuery.data?.oauth ?? []).filter(
    (p) => p.webFlow,
  );
  const cloudIdentities = cloud?.identities ?? [];
  const linkedProviderSet = new Set(cloudIdentities.map((i) => i.provider));
  const linkableOAuthProviders = oauthProviders.filter(
    (p) => !linkedProviderSet.has(p.id),
  );
  const cloudDevices = (cloud?.devices ?? []).filter((d) => !d.revokedAt);
  const entitlements = cloud?.entitlements;
  const usedBytes =
    (entitlements?.usedBytesIn ?? 0) + (entitlements?.usedBytesOut ?? 0);

  return (
    <>
      {/* Lever Cloud */}
      <SettingsGroup title="Lever Cloud">
        {recoveryKeyBanner && (
          <div className="flex flex-col gap-2 border-b border-border bg-muted/40 p-4">
            <div className="flex items-center justify-between gap-2">
              <div className="flex items-center gap-2 text-[13px] font-medium">
                <KeyRound className="size-4 text-amber-500" />
                <span>请立即离线保存账号恢复密钥（仅显示一次）</span>
              </div>
              <Button
                variant="ghost"
                size="sm"
                onClick={() => setRecoveryKeyBanner("")}
              >
                我已保存
              </Button>
            </div>
            <p className="text-xs text-muted-foreground">
              若所有已背书设备全部丢失，仅此恢复密钥可在新设备上重建根设备身份；Lever
              Cloud 不保存明文。
            </p>
            <div className="flex items-center gap-2">
              <code className="min-w-0 flex-1 truncate rounded-md border border-border bg-background px-2.5 py-1.5 font-mono text-xs">
                {recoveryKeyBanner}
              </code>
              <Button
                variant="outline"
                size="sm"
                onClick={() =>
                  void copyText(recoveryKeyBanner, "已复制离线恢复密钥")
                }
              >
                <Copy data-icon="inline-start" />
                复制
              </Button>
            </div>
          </div>
        )}

        {!cloud?.signedIn ? (
          <div className="flex flex-col gap-3 p-4">
            <div className="flex items-start gap-3">
              <span className="mt-0.5 flex size-8 shrink-0 items-center justify-center rounded-lg border border-border bg-background text-muted-foreground">
                <Cloud className="size-4" />
              </span>
              <div className="min-w-0 flex-1">
                <div className="flex flex-wrap items-center gap-2 text-[13.5px] font-medium">
                  <span>零知识跨网直连与推送</span>
                  <Badge variant="outline">端到端加密</Badge>
                </div>
                <p className="mt-0.5 text-xs leading-relaxed text-muted-foreground">
                  {oauthProviders.length > 0
                    ? "支持第三方账号一键登录或邮箱验证码登录，自动发现名下设备、建立端到端加密盲中继隧道并接收系统推送，云端无法解密任何消息与工作区内容。"
                    : "使用邮箱验证码登录即可自动发现名下设备、建立端到端加密盲中继隧道并接收系统推送，云端无法解密任何消息与工作区内容。"}
                </p>
              </div>
            </div>

            {pendingOAuth && pendingOAuth.intent === "login" && (
              <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-border bg-muted/40 px-3 py-2.5 text-xs">
                <div className="flex items-center gap-2 text-foreground">
                  <Loader2 className="size-3.5 animate-spin text-muted-foreground" />
                  <span>
                    请在浏览器中完成 {oauthProviderLabel(pendingOAuth.provider)}{" "}
                    授权…
                  </span>
                </div>
                <div className="flex items-center gap-1.5">
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    onClick={() =>
                      window.open(
                        pendingOAuth.authUrl,
                        "_blank",
                        "noopener,noreferrer",
                      )
                    }
                  >
                    <ExternalLink data-icon="inline-start" />
                    打开浏览器
                  </Button>
                  <Button
                    type="button"
                    variant="ghost"
                    size="sm"
                    onClick={() =>
                      void copyText(pendingOAuth.authUrl, "已复制授权链接")
                    }
                  >
                    <Copy data-icon="inline-start" />
                    复制链接
                  </Button>
                  <Button
                    type="button"
                    variant="ghost"
                    size="sm"
                    onClick={() => setPendingOAuth(null)}
                  >
                    取消
                  </Button>
                </div>
              </div>
            )}

            {oauthProviders.length > 0 && (
              <>
                <OAuthProviderButtons
                  providers={oauthProviders}
                  layout="row"
                  activeProvider={
                    startingOAuthProvider ??
                    (pendingOAuth?.intent === "login"
                      ? pendingOAuth.provider
                      : null)
                  }
                  disabled={
                    startOtpMutation.isPending || verifyOtpMutation.isPending
                  }
                  onSelect={(provider) => void startOAuth(provider, "login")}
                />
                <div className="flex items-center gap-3 text-[11.5px] text-muted-foreground">
                  <span className="h-px flex-1 bg-border" />
                  <span>或使用邮箱验证码</span>
                  <span className="h-px flex-1 bg-border" />
                </div>
              </>
            )}

            <div className="flex flex-wrap items-center gap-2">
              <Input
                type="email"
                placeholder="输入邮箱地址"
                value={email}
                onChange={(e) => setEmail(e.target.value)}
                disabled={startOtpMutation.isPending || verifyOtpMutation.isPending}
                className="min-w-[220px] flex-1"
              />
              {!otpSent ? (
                <Button
                  size="sm"
                  disabled={!email.trim() || startOtpMutation.isPending}
                  onClick={() => startOtpMutation.mutate()}
                >
                  {startOtpMutation.isPending ? "发送中…" : "发送验证码"}
                </Button>
              ) : (
                <>
                  <Input
                    inputMode="numeric"
                    placeholder="6 位验证码"
                    value={code}
                    onChange={(e) => setCode(e.target.value)}
                    disabled={verifyOtpMutation.isPending}
                    className="w-[130px] font-mono"
                  />
                  <Button
                    size="sm"
                    disabled={!code.trim() || verifyOtpMutation.isPending}
                    onClick={() => verifyOtpMutation.mutate()}
                  >
                    {verifyOtpMutation.isPending ? "验证中…" : "验证登录"}
                  </Button>
                  <Button
                    variant="ghost"
                    size="sm"
                    disabled={startOtpMutation.isPending}
                    onClick={() => startOtpMutation.mutate()}
                  >
                    重发
                  </Button>
                </>
              )}
            </div>

            <div className="flex flex-col gap-2">
              <button
                type="button"
                className="self-start text-xs text-muted-foreground transition-colors hover:text-foreground"
                onClick={() => setShowAdvancedCloud((v) => !v)}
              >
                {showAdvancedCloud ? "隐藏高级选项" : "自定义控制面地址"}
              </button>
              {showAdvancedCloud && (
                <Input
                  placeholder={cloud?.controlPlaneUrl || "https://api.lever.wang"}
                  value={controlPlaneUrl}
                  onChange={(e) => setControlPlaneUrl(e.target.value)}
                  className="font-mono text-xs"
                />
              )}
            </div>
          </div>
        ) : (
          <>
            <SettingsRow
              title={
                <span className="flex flex-wrap items-center gap-2">
                  <span
                    className={`size-2 shrink-0 rounded-full ${
                      cloud.online
                        ? "bg-emerald-500"
                        : cloud.endorsed
                          ? "bg-muted-foreground/50"
                          : "bg-amber-500"
                    }`}
                    aria-hidden="true"
                  />
                  <span className="font-medium">{cloud.email}</span>
                  {entitlements?.plan && (
                    <Badge variant="secondary">
                      {entitlements.plan.toUpperCase()}
                    </Badge>
                  )}
                  {cloud.isRoot ? (
                    <Badge variant="outline">根设备</Badge>
                  ) : cloud.endorsed ? (
                    <Badge variant="outline">已背书</Badge>
                  ) : (
                    <Badge variant="outline">待背书</Badge>
                  )}
                  {cloud.online && cloud.transport && (
                    <Badge variant="secondary">
                      {cloud.transport.toUpperCase()}
                    </Badge>
                  )}
                </span>
              }
              description={
                cloud.error
                  ? `连接异常：${cloud.error}`
                  : !cloud.endorsed
                    ? "请在一台已背书设备（或根设备）上点击「背书」批准此设备，之后自动接通中继。"
                    : [
                        cloud.relayId ? `中继 ${cloud.relayId}` : "已连接控制面",
                        entitlements && entitlements.monthlyRelayBytes > 0
                          ? `本月已用 ${formatBytes(usedBytes)} / ${formatBytes(entitlements.monthlyRelayBytes)}`
                          : null,
                      ]
                        .filter(Boolean)
                        .join(" · ")
              }
            >
              <div className="flex flex-wrap items-center gap-2">
                <Button
                  variant="outline"
                  size="sm"
                  disabled={cloudActionMutation.isPending}
                  onClick={() =>
                    cloudActionMutation.mutate({ action: "cloud_sync" })
                  }
                >
                  <RefreshCw data-icon="inline-start" />
                  同步
                </Button>
                {entitlements && entitlements.plan === "free" ? (
                  <Button
                    variant="outline"
                    size="sm"
                    disabled={cloudActionMutation.isPending}
                    onClick={() =>
                      cloudActionMutation.mutate({
                        action: "cloud_checkout",
                        cloud: { plan: "pro" },
                      })
                    }
                  >
                    <ExternalLink data-icon="inline-start" />
                    升级 Pro
                  </Button>
                ) : (
                  entitlements && (
                    <Button
                      variant="outline"
                      size="sm"
                      disabled={cloudActionMutation.isPending}
                      onClick={() =>
                        cloudActionMutation.mutate({ action: "cloud_portal" })
                      }
                    >
                      <ExternalLink data-icon="inline-start" />
                      订阅管理
                    </Button>
                  )
                )}
                <Button
                  variant="ghost"
                  size="sm"
                  disabled={cloudActionMutation.isPending}
                  onClick={() =>
                    cloudActionMutation.mutate({ action: "cloud_logout" })
                  }
                >
                  <LogOut data-icon="inline-start" />
                  退出
                </Button>
              </div>
            </SettingsRow>

            {!cloud.endorsed ? (
              <SettingsRow
                title="根设备离线恢复"
                description="若所有旧设备已丢失，可使用首次登录时备份的离线恢复密钥将本机提升为新根设备。"
              >
                <Button
                  variant="outline"
                  size="sm"
                  onClick={() => setRecoverDialogOpen(true)}
                >
                  <KeyRound data-icon="inline-start" />
                  使用恢复密钥
                </Button>
              </SettingsRow>
            ) : (
              <SettingsRow
                title="授权临时网页登录"
                description="在陌生电脑打开 Lever 网页版并复制或扫码授权链接，签发 7 天自动过期的临时端到端访问权限。"
              >
                <div className="flex flex-wrap items-center gap-2">
                  <Input
                    placeholder="leverdevice://web-auth?..."
                    value={webQrLink}
                    onChange={(e) => setWebQrLink(e.target.value)}
                    disabled={cloudActionMutation.isPending}
                    className="w-[220px] font-mono text-xs"
                  />
                  <Button
                    variant="outline"
                    size="sm"
                    disabled={
                      !webQrLink.trim() || cloudActionMutation.isPending
                    }
                    onClick={() => {
                      const link = webQrLink.trim();
                      cloudActionMutation.mutate(
                        {
                          action: "cloud_approve_web_qr",
                          cloud: { qrLink: link },
                        },
                        {
                          onSuccess: () => {
                            setWebQrLink("");
                            toast.success("已批准临时网页登录（7 天自动过期）");
                          },
                        },
                      );
                    }}
                  >
                    <ShieldCheck data-icon="inline-start" />
                    批准登录
                  </Button>
                </div>
              </SettingsRow>
            )}

            {cloudDevices.map((d) => (
              <SettingsRow
                key={d.id}
                title={
                  <span className="flex flex-wrap items-center gap-2">
                    <span
                      className={`size-1.5 shrink-0 rounded-full ${
                        d.online ? "bg-emerald-500" : "bg-muted-foreground/40"
                      }`}
                      aria-hidden="true"
                    />
                    <span className="text-[13px] font-medium">
                      {d.name || d.id.slice(0, 8)}
                    </span>
                    {d.current && <Badge variant="secondary">本机</Badge>}
                    {d.isRoot && <Badge variant="outline">根设备</Badge>}
                    <Badge variant="outline">
                      {ROLE_LABELS[d.role] ?? d.role}
                    </Badge>
                    {d.verifiedEndorsed ? (
                      <Badge variant="secondary">
                        <CheckCircle2 className="mr-1 size-3" />
                        已背书
                      </Badge>
                    ) : (
                      <Badge variant="outline">待背书</Badge>
                    )}
                  </span>
                }
                description={`${d.platform} · ${d.id.slice(0, 12)}`}
              >
                <div className="flex items-center gap-1.5">
                  {!d.verifiedEndorsed && cloud.endorsed && (
                    <Button
                      size="sm"
                      disabled={cloudActionMutation.isPending}
                      onClick={() =>
                        cloudActionMutation.mutate({
                          action: "cloud_endorse",
                          cloud: { targetDeviceId: d.id },
                        })
                      }
                    >
                      <ShieldCheck data-icon="inline-start" />
                      背书
                    </Button>
                  )}
                  {!d.current && (
                    <Button
                      variant="ghost"
                      size="sm"
                      disabled={cloudActionMutation.isPending}
                      onClick={() =>
                        cloudActionMutation.mutate({
                          action: "cloud_revoke_device",
                          cloud: { targetDeviceId: d.id },
                        })
                      }
                    >
                      <Trash2 data-icon="inline-start" />
                      吊销
                    </Button>
                  )}
                </div>
              </SettingsRow>
            ))}

            {(cloudIdentities.length > 0 || linkableOAuthProviders.length > 0) && (
              <SettingsRow
                title="已关联登录方式"
                description="绑定多个登录方式后，可在各端免收验证码一键登录，也便于将 Apple 隐藏邮箱绑定至当前账号。"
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
                          disabled={cloudActionMutation.isPending}
                          onClick={() =>
                            cloudActionMutation.mutate({
                              action: "cloud_unlink_identity",
                              cloud: { provider: id.provider },
                            })
                          }
                          aria-label={`解绑 ${oauthProviderLabel(id.provider)}`}
                        >
                          ×
                        </button>
                      )}
                    </span>
                  ))}
                  {linkableOAuthProviders.map((p) => (
                    <Button
                      key={p.id}
                      type="button"
                      variant="outline"
                      size="sm"
                      disabled={
                        Boolean(startingOAuthProvider) ||
                        Boolean(pendingOAuth) ||
                        cloudActionMutation.isPending
                      }
                      onClick={() => void startOAuth(p.id, "link")}
                    >
                      <OAuthProviderIcon
                        provider={p.id}
                        className="size-3.5 shrink-0"
                      />
                      关联 {p.name || oauthProviderLabel(p.id)}
                    </Button>
                  ))}
                </div>
              </SettingsRow>
            )}

            {pendingOAuth && pendingOAuth.intent === "link" && (
              <div className="flex flex-wrap items-center justify-between gap-2 border-t border-border bg-muted/40 px-4 py-2.5 text-xs">
                <div className="flex items-center gap-2 text-foreground">
                  <Loader2 className="size-3.5 animate-spin text-muted-foreground" />
                  <span>
                    请在浏览器中完成 {oauthProviderLabel(pendingOAuth.provider)}{" "}
                    关联授权…
                  </span>
                </div>
                <div className="flex items-center gap-1.5">
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    onClick={() =>
                      window.open(
                        pendingOAuth.authUrl,
                        "_blank",
                        "noopener,noreferrer",
                      )
                    }
                  >
                    <ExternalLink data-icon="inline-start" />
                    打开浏览器
                  </Button>
                  <Button
                    type="button"
                    variant="ghost"
                    size="sm"
                    onClick={() => setPendingOAuth(null)}
                  >
                    取消
                  </Button>
                </div>
              </div>
            )}

            <SettingsRow
              title="注销 Lever Cloud 账号"
              description="永久删除云端账号、设备列表与活跃会话，并立即断开所有云中继隧道。"
            >
              <Button
                variant="ghost"
                size="sm"
                className="text-destructive hover:text-destructive"
                onClick={() => setDeleteDialogOpen(true)}
              >
                注销账号
              </Button>
            </SettingsRow>
          </>
        )}
      </SettingsGroup>

      {/* Standalone Blind Relay (Self-Hosted lever-relay) */}
      <SettingsGroup title="独立盲中继（自部署 lever-relay）">
        <SettingsRow
          title={
            <span className="flex flex-wrap items-center gap-2">
              <Radio className="size-4 text-muted-foreground" />
              <span>启用自部署盲中继</span>
              {relay?.enabled && (
                <Badge variant={relay.online ? "secondary" : "outline"}>
                  {relay.online
                    ? `在线${relay.transport ? ` · ${relay.transport.toUpperCase()}` : ""}`
                    : "连接中"}
                </Badge>
              )}
            </span>
          }
          description={
            relay?.error
              ? `连接异常：${relay.error}`
              : "无需账号或数据库，仅部署单个无状态 lever-relay 二进制即可跨网端到端加密转发。"
          }
        >
          <Switch
            checked={relayExpanded || Boolean(relay?.enabled)}
            onCheckedChange={(checked) => {
              if (!checked && relay?.enabled) {
                relayDisconnectMutation.mutate();
              } else {
                setRelayExpanded(checked);
              }
            }}
            aria-label="启用自部署盲中继"
          />
        </SettingsRow>

        {(relayExpanded || relay?.enabled) && (
          <div className="flex flex-col gap-3 border-t border-border p-4">
            <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
              <div className="flex flex-col gap-1">
                <label
                  htmlFor="relay-endpoint"
                  className="text-xs font-medium text-muted-foreground"
                >
                  中继地址（HTTPS）
                </label>
                <Input
                  id="relay-endpoint"
                  placeholder="https://relay.example.com"
                  value={relayEndpoint}
                  onChange={(e) => setRelayEndpoint(e.target.value)}
                  className="font-mono text-xs"
                />
              </div>
              <div className="flex flex-col gap-1">
                <label
                  htmlFor="relay-quic-port"
                  className="text-xs font-medium text-muted-foreground"
                >
                  QUIC UDP 端口（可选）
                </label>
                <Input
                  id="relay-quic-port"
                  inputMode="numeric"
                  placeholder="例如 443 或 8443"
                  value={relayQuicPort}
                  onChange={(e) => setRelayQuicPort(e.target.value)}
                  className="font-mono text-xs"
                />
              </div>
              <div className="flex flex-col gap-1">
                <label
                  htmlFor="relay-secret"
                  className="text-xs font-medium text-muted-foreground"
                >
                  接入密钥
                </label>
                <Input
                  id="relay-secret"
                  type="password"
                  placeholder={
                    relay?.hasSecret ? "已保存（留空保持不变）" : "输入 RELAY_SECRET"
                  }
                  value={relaySecret}
                  onChange={(e) => setRelaySecret(e.target.value)}
                  className="font-mono text-xs"
                />
              </div>
              <div className="flex flex-col gap-1">
                <label
                  htmlFor="relay-tls-pin"
                  className="text-xs font-medium text-muted-foreground"
                >
                  自签证书 TLS SPKI 指纹（可选）
                </label>
                <Input
                  id="relay-tls-pin"
                  placeholder="sha256:..."
                  value={relayTlsPin}
                  onChange={(e) => setRelayTlsPin(e.target.value)}
                  className="font-mono text-xs"
                />
              </div>
            </div>

            <div className="flex items-center justify-end gap-2">
              {relay?.enabled && (
                <Button
                  variant="ghost"
                  size="sm"
                  disabled={relayDisconnectMutation.isPending}
                  onClick={() => relayDisconnectMutation.mutate()}
                >
                  <Unlink data-icon="inline-start" />
                  断开
                </Button>
              )}
              <Button
                size="sm"
                disabled={
                  !relayEndpoint.trim() ||
                  (!relaySecret.trim() && !relay?.hasSecret) ||
                  relaySaveMutation.isPending
                }
                onClick={() => relaySaveMutation.mutate()}
              >
                {relaySaveMutation.isPending ? "保存中…" : "保存并连接"}
              </Button>
            </div>
          </div>
        )}
      </SettingsGroup>

      {/* Root Recovery Dialog */}
      <Dialog open={recoverDialogOpen} onOpenChange={setRecoverDialogOpen}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>使用恢复密钥接管根设备</DialogTitle>
            <DialogDescription>
              输入首次初始化账号时保存的离线恢复密钥（以{" "}
              <code>lvrec_</code> 开头）。成功后会生成新的恢复密钥并使旧恢复密钥失效。
            </DialogDescription>
          </DialogHeader>
          <Input
            placeholder="lvrec_..."
            value={recoverInput}
            onChange={(e) => setRecoverInput(e.target.value)}
            className="font-mono text-xs"
          />
          <DialogFooter>
            <Button
              variant="outline"
              onClick={() => setRecoverDialogOpen(false)}
            >
              取消
            </Button>
            <Button
              disabled={
                !recoverInput.trim() || cloudActionMutation.isPending
              }
              onClick={() =>
                cloudActionMutation.mutate({
                  action: "cloud_recover_root",
                  cloud: { recoveryKey: recoverInput.trim() },
                })
              }
            >
              确认接管
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {/* Delete Account Dialog */}
      <Dialog open={deleteDialogOpen} onOpenChange={setDeleteDialogOpen}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>确认注销 Lever Cloud 账号？</DialogTitle>
            <DialogDescription>
              此操作不可撤销，会永久删除云端账号与全部设备背书记录，并立即断开所有云中继隧道。本地工作区与对话数据不受影响。
            </DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button
              variant="outline"
              onClick={() => setDeleteDialogOpen(false)}
            >
              取消
            </Button>
            <Button
              variant="destructive"
              disabled={cloudActionMutation.isPending}
              onClick={() =>
                cloudActionMutation.mutate({ action: "cloud_delete_account" })
              }
            >
              确认注销
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  );
}
