import { useEffect, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { QRCodeSVG } from "qrcode.react";
import {
  Cloud,
  Copy,
  ExternalLink,
  Loader2,
  LogOut,
  QrCode,
  RefreshCw,
  RotateCcw,
  Settings2,
  ShieldCheck,
  Unlink,
  User,
} from "lucide-react";
import { toast } from "sonner";
import { api } from "@/api/client";
import {
  OAuthProviderButtons,
  OAuthProviderIcon,
  oauthProviderLabel,
} from "@/cloud/OAuthProviderButtons";
import { AccountAvatar } from "@/features/cloud/AccountAvatar";
import {
  CLOUD_STATUS_QUERY_KEY,
  accountDisplayName,
  activeCloudDevices,
  canShowCloudBillingPortal,
  canShowCloudUpgrade,
  cloudUsagePercent,
  cloudUsedBytes,
  formatCloudBytes as formatBytes,
  isCustomDisplayName,
  type CloudAuthProvidersResponse,
  type CloudDeviceView,
  type CloudStatus,
  type PendingDesktopOAuth,
} from "@/features/cloud/cloudStatusModel";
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
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { copyTextToClipboard } from "@/lib/clipboard";

export interface RelayStatus {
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

export interface ChannelSummaryPill {
  id: string;
  online: boolean;
  attention?: boolean;
  label: string;
  detail: string;
}

export function useCloudRelayController(visible = true) {
  const qc = useQueryClient();

  const cloudQuery = useQuery({
    queryKey: CLOUD_STATUS_QUERY_KEY,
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

  // Cloud login & OTP state
  const [email, setEmail] = useState("");
  const [code, setCode] = useState("");
  const [otpSent, setOtpSent] = useState(false);
  const [showAdvancedCloud, setShowAdvancedCloud] = useState(false);
  const [controlPlaneUrl, setControlPlaneUrl] = useState("");

  // Cloud account / relay preference state
  const [cloudAccountOpen, setCloudAccountOpen] = useState(false);
  const [resetRootDialogOpen, setResetRootDialogOpen] = useState(false);
  const [deleteDialogOpen, setDeleteDialogOpen] = useState(false);
  const [cloudPreferredRegion, setCloudPreferredRegion] = useState("");
  const [cloudCustomRelayUrl, setCloudCustomRelayUrl] = useState("");
  const [cloudRelayTlsPin, setCloudRelayTlsPin] = useState("");
  const [cloudSettingsInit, setCloudSettingsInit] = useState(false);
  const [pendingOAuth, setPendingOAuth] = useState<PendingDesktopOAuth | null>(
    null,
  );
  const [startingOAuthProvider, setStartingOAuthProvider] = useState<
    string | null
  >(null);

  // Standalone relay state
  const [relayExpanded, setRelayExpanded] = useState(false);
  const [relayEndpoint, setRelayEndpoint] = useState("");
  const [relayQuicPort, setRelayQuicPort] = useState("");
  const [relaySecret, setRelaySecret] = useState("");
  const [relayTlsPin, setRelayTlsPin] = useState("");
  const [relayInitialized, setRelayInitialized] = useState(false);
  const [issuingRelayLink, setIssuingRelayLink] = useState(false);

  const effectiveControlPlaneUrl =
    controlPlaneUrl.trim() || cloudQuery.data?.controlPlaneUrl || "";

  const providersQuery = useQuery({
    queryKey: ["remote", "cloud-providers", effectiveControlPlaneUrl],
    enabled: visible,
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

  useEffect(() => {
    const data = relayQuery.data;
    if (!data || relayInitialized) return;
    setRelayEndpoint(data.endpoint ?? "");
    setRelayQuicPort(data.quicPort ? String(data.quicPort) : "");
    setRelayTlsPin(data.tlsPin ?? "");
    setRelayExpanded(data.enabled);
    setRelayInitialized(true);
  }, [relayQuery.data, relayInitialized]);

  useEffect(() => {
    const data = cloudQuery.data;
    if (!data?.signedIn || cloudSettingsInit) return;
    setCloudPreferredRegion(data.preferredRegion ?? "");
    setCloudCustomRelayUrl(data.customRelayUrl ?? "");
    setCloudRelayTlsPin(data.relayTlsPin ?? "");
    setCloudSettingsInit(true);
  }, [cloudQuery.data, cloudSettingsInit]);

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
        devices?: CloudDeviceView[];
      }>("/remote", {
        action: "cloud_email_verify",
        cloud: {
          email: email.trim(),
          code: code.trim(),
          controlPlaneUrl: controlPlaneUrl.trim() || undefined,
        },
      }),
    onSuccess: () => {
      setCode("");
      setOtpSent(false);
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
        const cloudIn = payload.cloud as { persistent?: boolean } | undefined;
        toast.success(
          cloudIn?.persistent
            ? "已签发长期端到端背书"
            : "已为目标设备签发端到端背书",
        );
      } else if (action === "cloud_revoke_device") {
        toast.success("已吊销该设备并断开中继");
      } else if (action === "cloud_update_device") {
        const cloudIn = payload.cloud as
          | { deviceName?: string; draining?: boolean }
          | undefined;
        if (typeof cloudIn?.draining === "boolean") {
          toast.success(
            cloudIn.draining
              ? "已暂停该主机接单（维护排空）"
              : "已恢复该主机接单",
          );
        } else {
          toast.success("已更新云端设备名称");
        }
      } else if (action === "cloud_update_settings") {
        toast.success("云端中继偏好已保存并重连");
      } else if (action === "cloud_logout") {
        setCloudSettingsInit(false);
        setCloudAccountOpen(false);
        toast.success("已退出 Lever Cloud");
      } else if (action === "cloud_delete_account") {
        setDeleteDialogOpen(false);
        setCloudSettingsInit(false);
        setCloudAccountOpen(false);
        toast.success("已注销 Lever Cloud 账号");
      } else if (action === "cloud_reset_root") {
        setResetRootDialogOpen(false);
        toast.success("已重置设备信任并将本机设为新根设备");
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

  const issueRelayPairingLink = async () => {
    setIssuingRelayLink(true);
    try {
      const ticket = await api<{ link?: string }>("/remote", {
        action: "lan_ticket",
      });
      if (!ticket?.link) {
        throw new Error("未获取到配对链接");
      }
      await copyTextToClipboard(ticket.link);
      toast.success(
        "已复制 10 分钟一次性中继配对链接（可用于网页版或手机配对）",
      );
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err));
    } finally {
      setIssuingRelayLink(false);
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
  const cloudDevices = activeCloudDevices(cloud?.devices);

  return {
    cloud,
    relay,
    cloudDevices,
    oauthProviders,
    cloudIdentities,
    linkableOAuthProviders,
    email,
    setEmail,
    code,
    setCode,
    otpSent,
    showAdvancedCloud,
    setShowAdvancedCloud,
    controlPlaneUrl,
    setControlPlaneUrl,
    cloudAccountOpen,
    setCloudAccountOpen,
    resetRootDialogOpen,
    setResetRootDialogOpen,
    deleteDialogOpen,
    setDeleteDialogOpen,
    cloudPreferredRegion,
    setCloudPreferredRegion,
    cloudCustomRelayUrl,
    setCloudCustomRelayUrl,
    cloudRelayTlsPin,
    setCloudRelayTlsPin,
    pendingOAuth,
    setPendingOAuth,
    startingOAuthProvider,
    startOAuth,
    startOtpMutation,
    verifyOtpMutation,
    cloudActionMutation,
    relayExpanded,
    setRelayExpanded,
    relayEndpoint,
    setRelayEndpoint,
    relayQuicPort,
    setRelayQuicPort,
    relaySecret,
    setRelaySecret,
    relayTlsPin,
    setRelayTlsPin,
    relaySaveMutation,
    relayDisconnectMutation,
    issuingRelayLink,
    issueRelayPairingLink,
    invalidateAll,
  };
}

export type CloudRelayController = ReturnType<typeof useCloudRelayController>;

export function CloudHeroCard({
  controller,
  channelPills,
  onOpenApproveLink,
  onOpenQrLogin,
  onOpenAccountSettings,
}: {
  controller: CloudRelayController;
  channelPills: ChannelSummaryPill[];
  onOpenApproveLink: () => void;
  onOpenQrLogin: () => void;
  onOpenAccountSettings?: () => void;
}) {
  const {
    cloud,
    oauthProviders,
    email,
    setEmail,
    code,
    setCode,
    otpSent,
    showAdvancedCloud,
    setShowAdvancedCloud,
    controlPlaneUrl,
    setControlPlaneUrl,
    pendingOAuth,
    setPendingOAuth,
    startingOAuthProvider,
    startOAuth,
    startOtpMutation,
    verifyOtpMutation,
    cloudActionMutation,
    setCloudAccountOpen,
    setResetRootDialogOpen,
  } = controller;

  const copyAuthLink = async (text: string) => {
    try {
      await copyTextToClipboard(text);
      toast.success("已复制授权链接");
    } catch {
      toast.error("复制失败");
    }
  };

  if (!cloud?.signedIn) {
    return (
      <section
        className="panel-surface overflow-hidden"
        aria-label="Lever Cloud 登录"
      >
        <div className="flex flex-col gap-3 px-[18px] py-4">
          <div className="flex flex-wrap items-start justify-between gap-3">
            <div className="flex min-w-0 flex-1 items-start gap-3">
              <span className="mt-0.5 flex size-8 shrink-0 items-center justify-center rounded-lg border border-[var(--surface-border)] bg-background text-foreground">
                <Cloud className="size-4" />
              </span>
              <div className="min-w-0 flex-1">
                <div className="flex flex-wrap items-center gap-2 text-[14px] font-medium">
                  <span>登录 Lever Cloud</span>
                  <Badge variant="outline">零知识端到端加密</Badge>
                </div>
                <p className="mt-0.5 text-xs leading-relaxed text-muted-foreground">
                  跨网自动发现名下设备、建立加密盲中继并接收手机锁屏推送，云端无法解密任何内容。
                </p>
              </div>
            </div>
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={onOpenQrLogin}
            >
              <QrCode data-icon="inline-start" />
              已有设备扫码登录
            </Button>
          </div>

          {pendingOAuth && pendingOAuth.intent === "login" && (
            <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-[var(--surface-border)] bg-background px-3 py-2 text-xs">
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
                  onClick={() => void copyAuthLink(pendingOAuth.authUrl)}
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
              <div className="flex items-center gap-2.5 text-[11.5px] text-muted-foreground">
                <span className="h-px flex-1 bg-[var(--surface-border)]" />
                <span>或使用邮箱验证码</span>
                <span className="h-px flex-1 bg-[var(--surface-border)]" />
              </div>
            </>
          )}

          <div className="flex flex-wrap items-center gap-2">
            <Input
              type="email"
              placeholder="输入邮箱地址"
              value={email}
              onChange={(e) => setEmail(e.target.value)}
              disabled={
                startOtpMutation.isPending || verifyOtpMutation.isPending
              }
              className="min-w-[200px] flex-1 bg-background"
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
                  className="w-[126px] bg-background font-mono"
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

          <div className="flex flex-wrap items-center justify-between gap-2">
            <span className="text-[11.5px] text-muted-foreground">
              {channelPills.length > 0
                ? `当前本地通道：${channelPills.map((p) => p.label).join(" · ")}`
                : "无需 Cloud 也可通过右上角使用局域网直连、SSH 或独立盲中继。"}
            </span>
            <button
              type="button"
              className="text-xs text-muted-foreground transition-colors hover:text-foreground"
              onClick={() => setShowAdvancedCloud((v) => !v)}
            >
              {showAdvancedCloud ? "隐藏控制面地址" : "自定义控制面地址"}
            </button>
          </div>
          {showAdvancedCloud && (
            <Input
              placeholder={cloud?.controlPlaneUrl || "https://api.lever.wang"}
              value={controlPlaneUrl}
              onChange={(e) => setControlPlaneUrl(e.target.value)}
              className="bg-background font-mono text-xs"
            />
          )}
        </div>
      </section>
    );
  }

  const entitlements = cloud.entitlements;
  const usedBytes = cloudUsedBytes(entitlements);
  const usedPct = cloudUsagePercent(entitlements);
  const syncing =
    cloudActionMutation.isPending &&
    (cloudActionMutation.variables as { action?: string } | undefined)
      ?.action === "cloud_sync";

  return (
    <section
      className="panel-surface overflow-hidden"
      aria-label="Lever Cloud 状态概览"
    >
      <div className="flex flex-wrap items-center justify-between gap-3.5 px-[18px] py-[15px]">
        <div className="flex min-w-0 flex-1 items-center gap-3">
          <AccountAvatar
            displayName={cloud.displayName}
            email={cloud.email}
            avatar={cloud.avatar}
            size="md"
          />
          <div className="min-w-0 flex-1">
            <div className="flex flex-wrap items-center gap-1.5 text-[14px] font-medium">
              <span
                className={`size-[7px] shrink-0 rounded-full ${
                  cloud.online
                    ? "bg-[var(--status-positive)]"
                    : !cloud.endorsed
                      ? "bg-[var(--status-attention)]"
                      : cloud.error
                        ? "bg-destructive"
                        : "bg-muted-foreground/50"
                }`}
                aria-hidden="true"
              />
              <span className="truncate">
                {accountDisplayName(cloud.displayName, cloud.email)}
              </span>
              {isCustomDisplayName(cloud.displayName) && cloud.email && (
                <span className="truncate text-xs font-normal text-muted-foreground">
                  {cloud.email}
                </span>
              )}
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
                <Badge
                  variant="outline"
                  className="border-transparent bg-[color-mix(in_srgb,var(--status-attention)_12%,transparent)] text-[var(--status-attention)]"
                >
                  待背书
                </Badge>
              )}
            </div>

            {cloud.error ? (
              <p className="mt-0.5 text-xs text-destructive">
                连接异常：{cloud.error}
              </p>
            ) : !cloud.endorsed ? (
              <p className="mt-0.5 text-xs text-muted-foreground">
                请在一台已背书设备（或根设备）上批准此设备，之后自动接通中继。
              </p>
            ) : (
              <div className="mt-0.5 flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-muted-foreground tabular-nums">
                <span>
                  {cloud.relayId
                    ? `中继 ${cloud.relayId}${cloud.transport ? ` (${cloud.transport.toUpperCase()})` : ""}`
                    : "已连接控制面"}
                </span>
                {entitlements && entitlements.monthlyRelayBytes > 0 && (
                  <>
                    <span className="opacity-45">·</span>
                    <span className="inline-flex items-center gap-2">
                      <span>
                        本月 {formatBytes(usedBytes)} /{" "}
                        {formatBytes(entitlements.monthlyRelayBytes)}
                      </span>
                      <span
                        className="inline-block h-1 w-14 overflow-hidden rounded-full bg-control-selected"
                        aria-hidden="true"
                      >
                        <span
                          className="block h-full rounded-full bg-foreground/70 transition-[width] duration-200"
                          style={{
                            width: `${Math.max(usedBytes > 0 ? 4 : 0, usedPct)}%`,
                          }}
                        />
                      </span>
                    </span>
                  </>
                )}
              </div>
            )}
          </div>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <Button
            type="button"
            variant="ghost"
            size="icon-sm"
            aria-label="同步云端设备"
            title="立即同步云端设备"
            disabled={cloudActionMutation.isPending}
            onClick={() => cloudActionMutation.mutate({ action: "cloud_sync" })}
          >
            <RefreshCw className={syncing ? "animate-spin" : undefined} />
          </Button>
          {canShowCloudUpgrade(entitlements) ? (
            <Button
              type="button"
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
          ) : canShowCloudBillingPortal(entitlements) ? (
            <Button
              type="button"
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
          ) : null}
          {onOpenAccountSettings && (
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={onOpenAccountSettings}
            >
              <User data-icon="inline-start" />
              账号与安全
            </Button>
          )}
          <Button
            type="button"
            variant="outline"
            size="sm"
            onClick={() => setCloudAccountOpen(true)}
          >
            <Settings2 data-icon="inline-start" />
            {onOpenAccountSettings ? "中继偏好" : "账号与中继"}
          </Button>
        </div>
      </div>

      {/* Bottom Live Reachability Strip */}
      <div className="flex flex-wrap items-center justify-between gap-2.5 border-t border-[var(--surface-border)] bg-foreground/[0.015] px-[18px] py-2.5 text-xs">
        <div className="flex flex-wrap items-center gap-x-3.5 gap-y-1.5">
          {channelPills.map((pill) => (
            <span
              key={pill.id}
              className="inline-flex items-center gap-1.5 text-muted-foreground"
            >
              <span
                className={`size-[6.5px] shrink-0 rounded-full ${
                  pill.attention
                    ? "bg-[var(--status-attention)]"
                    : pill.online
                      ? "bg-[var(--status-positive)]"
                      : "bg-muted-foreground/45"
                }`}
                aria-hidden="true"
              />
              <span className="font-medium text-foreground">{pill.label}</span>
              <span className="font-mono text-[11.5px] tabular-nums">
                {pill.detail}
              </span>
            </span>
          ))}
        </div>

        {cloud.endorsed ? (
          <Button
            type="button"
            variant="ghost"
            size="xs"
            className="text-foreground"
            onClick={onOpenApproveLink}
          >
            <ShieldCheck data-icon="inline-start" />
            批准网页 / 新设备链接
          </Button>
        ) : (
          <Button
            type="button"
            variant="ghost"
            size="xs"
            className="text-foreground"
            onClick={() => setResetRootDialogOpen(true)}
          >
            <RotateCcw data-icon="inline-start" />
            重置信任并设为新根设备
          </Button>
        )}
      </div>
    </section>
  );
}

export function CloudAccountDialog({
  controller,
}: {
  controller: CloudRelayController;
}) {
  const {
    cloud,
    cloudIdentities,
    linkableOAuthProviders,
    cloudAccountOpen,
    setCloudAccountOpen,
    resetRootDialogOpen,
    setResetRootDialogOpen,
    deleteDialogOpen,
    setDeleteDialogOpen,
    cloudPreferredRegion,
    setCloudPreferredRegion,
    cloudCustomRelayUrl,
    setCloudCustomRelayUrl,
    cloudRelayTlsPin,
    setCloudRelayTlsPin,
    pendingOAuth,
    setPendingOAuth,
    startingOAuthProvider,
    startOAuth,
    cloudActionMutation,
  } = controller;

  const entitlements = cloud?.entitlements;
  const usedBytes = cloudUsedBytes(entitlements);

  return (
    <>
      <Dialog open={cloudAccountOpen} onOpenChange={setCloudAccountOpen}>
        <DialogContent className="sm:max-w-[540px]">
          <DialogHeader>
            <DialogTitle>Lever Cloud 账号与中继</DialogTitle>
            <DialogDescription className="tabular-nums">
              {[
                cloud?.email,
                entitlements?.plan ? entitlements.plan.toUpperCase() : null,
                entitlements && entitlements.monthlyRelayBytes > 0
                  ? `本月已用 ${formatBytes(usedBytes)} / ${formatBytes(entitlements.monthlyRelayBytes)}`
                  : null,
              ]
                .filter(Boolean)
                .join(" · ")}
            </DialogDescription>
          </DialogHeader>

          <div className="flex flex-col gap-4 py-1">
            {(cloudIdentities.length > 0 ||
              linkableOAuthProviders.length > 0) && (
              <div className="flex flex-col gap-2">
                <span className="text-xs font-semibold text-muted-foreground">
                  已关联登录方式
                </span>
                <div className="flex flex-col gap-2.5 rounded-xl border border-[var(--surface-border)] bg-[var(--panel-background)] p-3.5">
                  <p className="text-xs leading-relaxed text-muted-foreground">
                    绑定多个登录方式后，可在各端免收验证码一键登录，也便于将
                    Apple 隐藏邮箱绑定至当前账号。
                  </p>
                  <div className="flex flex-wrap items-center gap-2">
                    {cloudIdentities.map((id) => (
                      <span
                        key={`${id.provider}-${id.email ?? ""}`}
                        className="inline-flex h-7 items-center gap-1.5 rounded-md border border-[var(--surface-border)] bg-background px-2.5 text-xs"
                      >
                        <OAuthProviderIcon
                          provider={id.provider}
                          className="size-3.5 shrink-0"
                        />
                        <span>{oauthProviderLabel(id.provider)}</span>
                        {cloudIdentities.length > 1 && (
                          <button
                            type="button"
                            className="ml-0.5 flex size-4 items-center justify-center rounded text-muted-foreground transition-colors hover:bg-destructive/10 hover:text-destructive"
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

                  {pendingOAuth && pendingOAuth.intent === "link" && (
                    <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-[var(--surface-border)] bg-background px-3 py-2 text-xs">
                      <div className="flex items-center gap-2 text-foreground">
                        <Loader2 className="size-3.5 animate-spin text-muted-foreground" />
                        <span>
                          请在浏览器中完成{" "}
                          {oauthProviderLabel(pendingOAuth.provider)} 关联授权…
                        </span>
                      </div>
                      <div className="flex items-center gap-1.5">
                        <Button
                          type="button"
                          variant="outline"
                          size="xs"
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
                          size="xs"
                          onClick={() => setPendingOAuth(null)}
                        >
                          取消
                        </Button>
                      </div>
                    </div>
                  )}
                </div>
              </div>
            )}

            <div className="flex flex-col gap-2">
              <span className="text-xs font-semibold text-muted-foreground">
                中继区域与自建私有中继
              </span>
              <div className="flex flex-col gap-3 rounded-xl border border-[var(--surface-border)] bg-[var(--panel-background)] p-3.5">
                <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
                  <div className="flex flex-col gap-1">
                    <label
                      htmlFor="cloud-preferred-region"
                      className="text-xs font-medium text-muted-foreground"
                    >
                      首选区域（可选）
                    </label>
                    <Input
                      id="cloud-preferred-region"
                      placeholder="留空自动就近"
                      value={cloudPreferredRegion}
                      onChange={(e) => setCloudPreferredRegion(e.target.value)}
                      className="bg-background font-mono text-xs"
                    />
                  </div>
                  <div className="flex flex-col gap-1">
                    <label
                      htmlFor="cloud-custom-relay"
                      className="text-xs font-medium text-muted-foreground"
                    >
                      自建私有中继 URL（可选）
                    </label>
                    <Input
                      id="cloud-custom-relay"
                      placeholder="https://relay.example.com"
                      value={cloudCustomRelayUrl}
                      onChange={(e) => setCloudCustomRelayUrl(e.target.value)}
                      className="bg-background font-mono text-xs"
                    />
                  </div>
                </div>
                <div className="flex flex-col gap-1">
                  <label
                    htmlFor="cloud-relay-tls-pin"
                    className="text-xs font-medium text-muted-foreground"
                  >
                    自签 TLS SPKI 指纹（可选）
                  </label>
                  <Input
                    id="cloud-relay-tls-pin"
                    placeholder="sha256:..."
                    value={cloudRelayTlsPin}
                    onChange={(e) => setCloudRelayTlsPin(e.target.value)}
                    className="bg-background font-mono text-xs"
                  />
                </div>
                <div className="flex justify-end">
                  <Button
                    type="button"
                    size="sm"
                    disabled={cloudActionMutation.isPending}
                    onClick={() =>
                      cloudActionMutation.mutate({
                        action: "cloud_update_settings",
                        cloud: {
                          preferredRegion: cloudPreferredRegion.trim(),
                          customRelayUrl: cloudCustomRelayUrl.trim(),
                          relayTlsPin: cloudRelayTlsPin.trim(),
                        },
                      })
                    }
                  >
                    保存并重连
                  </Button>
                </div>
              </div>
            </div>

            <div className="flex flex-col gap-2">
              <span className="text-xs font-semibold text-muted-foreground">
                账号操作
              </span>
              <div className="flex flex-col gap-3 rounded-xl border border-[var(--surface-border)] bg-[var(--panel-background)] p-3.5">
                {!cloud?.endorsed && (
                  <div className="flex items-center justify-between gap-3 border-b border-[var(--surface-border)] pb-3">
                    <div className="min-w-0">
                      <div className="text-[13px] font-medium">
                        重置设备信任
                      </div>
                      <p className="text-xs text-muted-foreground">
                        若所有旧设备已丢失，可将本机设为新根设备并吊销旧设备。
                      </p>
                    </div>
                    <Button
                      type="button"
                      variant="outline"
                      size="sm"
                      onClick={() => setResetRootDialogOpen(true)}
                    >
                      <RotateCcw data-icon="inline-start" />
                      设为新根设备
                    </Button>
                  </div>
                )}

                <div className="flex items-center justify-between gap-3">
                  <div className="min-w-0">
                    <div className="text-[13px] font-medium">退出当前账号</div>
                    <p className="text-xs text-muted-foreground">
                      仅断开本机云端连接，保留云端账号与本地数据。
                    </p>
                  </div>
                  <Button
                    type="button"
                    variant="outline"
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

                <div className="flex items-center justify-between gap-3 border-t border-[var(--surface-border)] pt-3">
                  <div className="min-w-0">
                    <div className="text-[13px] font-medium text-destructive">
                      注销 Lever Cloud 账号
                    </div>
                    <p className="text-xs text-muted-foreground">
                      永久删除云端账号与所有设备背书并断开中继，本地数据不受影响。
                    </p>
                  </div>
                  <Button
                    type="button"
                    variant="destructive"
                    size="sm"
                    onClick={() => setDeleteDialogOpen(true)}
                  >
                    注销账号
                  </Button>
                </div>
              </div>
            </div>
          </div>
        </DialogContent>
      </Dialog>

      {/* Reset Root Trust Confirmation Dialog */}
      <Dialog open={resetRootDialogOpen} onOpenChange={setResetRootDialogOpen}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>重置设备信任并设为新根设备？</DialogTitle>
            <DialogDescription>
              将吊销此账号下所有旧设备与登录会话并立即断开旧中继，仅保留本机作为新的根设备。旧电脑需重新登录并获得本机背书；你的账号与订阅不受影响。
            </DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button
              variant="outline"
              onClick={() => setResetRootDialogOpen(false)}
            >
              取消
            </Button>
            <Button
              variant="destructive"
              disabled={cloudActionMutation.isPending}
              onClick={() =>
                cloudActionMutation.mutate({ action: "cloud_reset_root" })
              }
            >
              确认重置并接管
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {/* Delete Account Confirmation Dialog */}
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

export function CloudAddDevicePanel({
  active,
  initialSub,
  controller,
  onDone,
}: {
  active: boolean;
  initialSub: "qr" | "approve" | "join";
  controller: CloudRelayController;
  onDone: () => void;
}) {
  const {
    cloud,
    controlPlaneUrl,
    cloudActionMutation,
    setResetRootDialogOpen,
    invalidateAll,
  } = controller;

  const signedIn = Boolean(cloud?.signedIn);
  const endorsed = Boolean(cloud?.endorsed);

  const [authedSub, setAuthedSub] = useState<"qr" | "approve">(
    initialSub === "approve" ? "approve" : "qr",
  );
  const [unauthSub, setUnauthSub] = useState<"show" | "paste">(
    initialSub === "join" ? "paste" : "show",
  );

  // Authenticated inviter QR state
  const [activeInvite, setActiveInvite] = useState<{
    inviteId: string;
    qrLink: string;
    expiresAt: string;
  } | null>(null);
  const [inviteLoading, setInviteLoading] = useState(false);
  const [inviteExpired, setInviteExpired] = useState(false);
  const [webQrLink, setWebQrLink] = useState("");
  const [webApproveMode, setWebApproveMode] = useState<
    "temporary" | "persistent"
  >("temporary");

  // Unauthenticated QR login / invite join state
  const [pendingQrLogin, setPendingQrLogin] = useState<{
    challengeId: string;
    pollSecret: string;
    qrLink: string;
    expiresAt: string;
    controlPlaneUrl: string;
  } | null>(null);
  const [qrLoginLoading, setQrLoginLoading] = useState(false);
  const [qrLoginExpired, setQrLoginExpired] = useState(false);
  const [inviteJoinInput, setInviteJoinInput] = useState("");
  const [inviteJoining, setInviteJoining] = useState(false);

  useEffect(() => {
    if (!active) return;
    if (initialSub === "approve") setAuthedSub("approve");
    else if (initialSub === "qr") setAuthedSub("qr");
    if (initialSub === "join") setUnauthSub("paste");
    else setUnauthSub("show");
  }, [active, initialSub]);

  const startDeviceInvite = async () => {
    setInviteLoading(true);
    setInviteExpired(false);
    try {
      const res = await api<{
        inviteId: string;
        expiresAt: string;
        qrLink: string;
      }>("/remote", { action: "cloud_invite_start" });
      setActiveInvite(res);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err));
    } finally {
      setInviteLoading(false);
    }
  };

  const startQrLogin = async () => {
    setQrLoginLoading(true);
    setQrLoginExpired(false);
    try {
      const res = await api<{
        challengeId: string;
        pollSecret: string;
        expiresAt: string;
        qrLink: string;
        controlPlaneUrl: string;
      }>("/remote", {
        action: "cloud_qr_login_start",
        cloud: {
          controlPlaneUrl: controlPlaneUrl.trim() || undefined,
        },
      });
      setPendingQrLogin(res);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err));
    } finally {
      setQrLoginLoading(false);
    }
  };

  // Start / cancel invite QR when active & signed-in & on QR sub-tab
  useEffect(() => {
    if (!active || !signedIn || !endorsed || authedSub !== "qr") {
      return;
    }
    if (!activeInvite && !inviteLoading && !inviteExpired) {
      void startDeviceInvite();
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [active, signedIn, endorsed, authedSub]);

  // Cleanup active invite on panel unmount / deactivation
  useEffect(() => {
    if (active) return;
    const id = activeInvite?.inviteId;
    if (id) {
      setActiveInvite(null);
      setInviteExpired(false);
      void api("/remote", {
        action: "cloud_invite_cancel",
        cloud: { inviteId: id },
      }).catch(() => {});
    }
    setPendingQrLogin(null);
    setQrLoginExpired(false);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [active]);

  // Poll active invite QR
  useEffect(() => {
    if (
      !active ||
      !signedIn ||
      !endorsed ||
      authedSub !== "qr" ||
      !activeInvite
    )
      return;
    let cancelled = false;
    let inFlight = false;

    const pollOnce = async () => {
      if (cancelled || inFlight) return;
      inFlight = true;
      try {
        const res = await api<{
          status: "pending" | "approved" | "expired" | "consumed";
          device?: { name?: string };
        }>("/remote", {
          action: "cloud_invite_poll",
          cloud: { inviteId: activeInvite.inviteId },
        });
        if (cancelled) return;
        if (res.status === "approved") {
          const devName = res.device?.name || "新设备";
          setActiveInvite(null);
          toast.success(`已添加并背书「${devName}」`);
          invalidateAll();
          onDone();
        } else if (res.status === "expired" || res.status === "consumed") {
          setActiveInvite(null);
          setInviteExpired(true);
        }
      } catch (err) {
        if (!cancelled) {
          setActiveInvite(null);
          setInviteExpired(true);
          toast.error(err instanceof Error ? err.message : String(err));
        }
      } finally {
        inFlight = false;
      }
    };

    const timer = window.setInterval(() => {
      void pollOnce();
    }, 1200);
    return () => {
      cancelled = true;
      window.clearInterval(timer);
    };
  }, [
    active,
    signedIn,
    endorsed,
    authedSub,
    activeInvite,
    invalidateAll,
    onDone,
  ]);

  // Start QR login when unauthenticated & on show sub-tab
  useEffect(() => {
    if (!active || signedIn || unauthSub !== "show") return;
    if (!pendingQrLogin && !qrLoginLoading && !qrLoginExpired) {
      void startQrLogin();
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [active, signedIn, unauthSub]);

  // Poll QR login when unauthenticated
  useEffect(() => {
    if (!active || signedIn || unauthSub !== "show" || !pendingQrLogin) return;
    let cancelled = false;
    let inFlight = false;

    const pollOnce = async () => {
      if (cancelled || inFlight) return;
      inFlight = true;
      try {
        const res = await api<{ status: "pending" | "approved" | "expired" }>(
          "/remote",
          {
            action: "cloud_qr_login_poll",
            cloud: {
              challengeId: pendingQrLogin.challengeId,
              pollSecret: pendingQrLogin.pollSecret,
              controlPlaneUrl: pendingQrLogin.controlPlaneUrl || undefined,
            },
          },
        );
        if (cancelled) return;
        if (res.status === "approved") {
          setPendingQrLogin(null);
          toast.success("已通过扫码登录并完成端到端背书");
          invalidateAll();
          onDone();
        } else if (res.status === "expired") {
          setPendingQrLogin(null);
          setQrLoginExpired(true);
        }
      } catch {
        // Ignore transient network hiccups while waiting for scan.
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
  }, [active, signedIn, unauthSub, pendingQrLogin, invalidateAll, onDone]);

  const copyLink = async (text: string, msg: string) => {
    try {
      await copyTextToClipboard(text);
      toast.success(msg);
    } catch {
      toast.error("复制失败");
    }
  };

  const submitInviteJoin = async () => {
    const link = inviteJoinInput.trim();
    if (!link) return;
    setInviteJoining(true);
    try {
      await api("/remote", {
        action: "cloud_invite_join",
        cloud: { qrLink: link },
      });
      setInviteJoinInput("");
      toast.success("已通过邀请链接加入并完成端到端背书");
      invalidateAll();
      onDone();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err));
    } finally {
      setInviteJoining(false);
    }
  };

  if (!signedIn) {
    return (
      <div className="flex flex-col gap-3.5 py-1">
        <ToggleGroup
          type="single"
          variant="segmented"
          size="sm"
          value={unauthSub}
          onValueChange={(v) => {
            if (v === "show" || v === "paste") {
              setUnauthSub(v);
              if (v === "show" && !pendingQrLogin && !qrLoginLoading) {
                void startQrLogin();
              }
            }
          }}
          className="w-full"
        >
          <ToggleGroupItem value="show" className="flex-1">
            展示登录二维码
          </ToggleGroupItem>
          <ToggleGroupItem value="paste" className="flex-1">
            粘贴邀请链接
          </ToggleGroupItem>
        </ToggleGroup>

        {unauthSub === "show" ? (
          <div className="flex flex-col items-center gap-3 py-1">
            {qrLoginLoading ? (
              <div className="flex size-[196px] items-center justify-center rounded-xl border border-border bg-muted/30">
                <Loader2 className="size-5 animate-spin text-muted-foreground" />
              </div>
            ) : pendingQrLogin && !qrLoginExpired ? (
              <>
                <div className="rounded-xl border border-border bg-white p-3 shadow-xs">
                  <QRCodeSVG value={pendingQrLogin.qrLink} size={172} />
                </div>
                <div className="flex items-center gap-2 text-xs text-muted-foreground">
                  <Loader2 className="size-3.5 animate-spin" />
                  <span>打开已登录手机上的 Lever 扫码批准，5 分钟内有效</span>
                </div>
                <div className="flex items-center gap-2">
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    onClick={() =>
                      void copyLink(pendingQrLogin.qrLink, "已复制扫码登录链接")
                    }
                  >
                    <Copy data-icon="inline-start" />
                    复制链接
                  </Button>
                  <Button
                    type="button"
                    variant="ghost"
                    size="sm"
                    onClick={() => void startQrLogin()}
                  >
                    <RefreshCw data-icon="inline-start" />
                    刷新
                  </Button>
                </div>
              </>
            ) : (
              <div className="flex flex-col items-center gap-2.5 py-6 text-center">
                <p className="text-xs text-muted-foreground">
                  {qrLoginExpired
                    ? "二维码已过期，请重新生成"
                    : "无法生成登录二维码"}
                </p>
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  onClick={() => void startQrLogin()}
                >
                  <RefreshCw data-icon="inline-start" />
                  重新生成
                </Button>
              </div>
            )}
          </div>
        ) : (
          <div className="flex flex-col gap-3 py-1">
            <p className="text-xs leading-relaxed text-muted-foreground">
              在另一台已登录的 Lever
              上点击「添加设备」生成二维码并复制链接，粘贴到此处即可一步完成登录与背书。
            </p>
            <Input
              placeholder="leverdevice://cloud-invite?..."
              value={inviteJoinInput}
              onChange={(e) => setInviteJoinInput(e.target.value)}
              disabled={inviteJoining}
              className="font-mono text-xs"
            />
            <div className="flex justify-end gap-2">
              <Button
                type="button"
                variant="outline"
                size="sm"
                onClick={onDone}
              >
                取消
              </Button>
              <Button
                type="button"
                size="sm"
                disabled={!inviteJoinInput.trim() || inviteJoining}
                onClick={() => void submitInviteJoin()}
              >
                {inviteJoining ? "正在等待原设备签发…" : "加入并完成背书"}
              </Button>
            </div>
          </div>
        )}
      </div>
    );
  }

  if (!endorsed) {
    return (
      <div className="flex flex-col gap-3 rounded-xl border border-[var(--surface-border)] bg-[var(--panel-background)] p-4 text-xs leading-relaxed text-muted-foreground">
        <p>
          当前设备尚未获得端到端背书，暂无法邀请或批准其他设备。请在已背书的手机或电脑上批准本机；若所有旧设备已丢失，可将本机重置为新根设备。
        </p>
        <div className="flex justify-end">
          <Button
            type="button"
            variant="outline"
            size="sm"
            onClick={() => {
              onDone();
              setResetRootDialogOpen(true);
            }}
          >
            <RotateCcw data-icon="inline-start" />
            重置信任并设为新根设备
          </Button>
        </div>
      </div>
    );
  }

  return (
    <div className="flex flex-col gap-3.5 py-1">
      <ToggleGroup
        type="single"
        variant="segmented"
        size="sm"
        value={authedSub}
        onValueChange={(v) => {
          if (v === "qr" || v === "approve") {
            setAuthedSub(v);
          }
        }}
        className="w-full"
      >
        <ToggleGroupItem value="qr" className="flex-1">
          扫码添加新设备
        </ToggleGroupItem>
        <ToggleGroupItem value="approve" className="flex-1">
          批准网页 / 新设备链接
        </ToggleGroupItem>
      </ToggleGroup>

      {authedSub === "qr" ? (
        <div className="flex flex-col items-center gap-3 py-1">
          {inviteLoading ? (
            <div className="flex size-[196px] items-center justify-center rounded-xl border border-border bg-muted/30">
              <Loader2 className="size-5 animate-spin text-muted-foreground" />
            </div>
          ) : activeInvite && !inviteExpired ? (
            <>
              <div className="rounded-xl border border-border bg-white p-3 shadow-xs">
                <QRCodeSVG value={activeInvite.qrLink} size={172} />
              </div>
              <div className="flex items-center gap-2 text-center text-xs text-muted-foreground">
                <Loader2 className="size-3.5 shrink-0 animate-spin" />
                <span>
                  用新手机 Lever 扫码（或复制链接给新电脑），一步完成登录与背书
                </span>
              </div>
              <div className="flex items-center gap-2">
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  onClick={() =>
                    void copyLink(activeInvite.qrLink, "已复制设备邀请链接")
                  }
                >
                  <Copy data-icon="inline-start" />
                  复制邀请链接
                </Button>
                <Button
                  type="button"
                  variant="ghost"
                  size="sm"
                  onClick={() => void startDeviceInvite()}
                >
                  <RefreshCw data-icon="inline-start" />
                  刷新
                </Button>
              </div>
            </>
          ) : (
            <div className="flex flex-col items-center gap-2.5 py-6 text-center">
              <p className="text-xs text-muted-foreground">
                {inviteExpired
                  ? "邀请二维码已过期或失效，请重新生成"
                  : "无法生成邀请二维码"}
              </p>
              <Button
                type="button"
                variant="outline"
                size="sm"
                onClick={() => void startDeviceInvite()}
              >
                <RefreshCw data-icon="inline-start" />
                重新生成
              </Button>
            </div>
          )}
        </div>
      ) : (
        <div className="flex flex-col gap-3 py-1">
          <div className="flex flex-col gap-1.5">
            <label
              htmlFor="cloud-approve-link-input"
              className="text-xs font-medium text-muted-foreground"
            >
              粘贴网页版或新设备生成的授权链接
            </label>
            <Input
              id="cloud-approve-link-input"
              placeholder="leverdevice://web-auth?..."
              value={webQrLink}
              onChange={(e) => setWebQrLink(e.target.value)}
              disabled={cloudActionMutation.isPending}
              className="font-mono text-xs"
            />
          </div>
          <div className="flex flex-col gap-1.5">
            <span className="text-xs font-medium text-muted-foreground">
              网页登录期限（仅对浏览器生效）
            </span>
            <ToggleGroup
              type="single"
              variant="segmented"
              size="sm"
              className="w-full"
              value={webApproveMode}
              onValueChange={(v) => {
                if (v === "temporary" || v === "persistent") {
                  setWebApproveMode(v);
                }
              }}
            >
              <ToggleGroupItem value="temporary" className="flex-1">
                临时登录（7 天）
              </ToggleGroupItem>
              <ToggleGroupItem value="persistent" className="flex-1">
                长期登录（本人电脑）
              </ToggleGroupItem>
            </ToggleGroup>
          </div>
          <p className="text-xs leading-relaxed text-muted-foreground">
            {webApproveMode === "persistent"
              ? "长期网页登录适用于本人常用电脑，不会自动过期，可随时在设备列表中撤销；新原生客户端始终签发长期背书。"
              : "临时网页登录将在 7 天后自动过期（适合借用或公共电脑）；新原生客户端始终签发长期背书。"}
          </p>
          <div className="flex justify-end gap-2">
            <Button type="button" variant="outline" size="sm" onClick={onDone}>
              取消
            </Button>
            <Button
              type="button"
              size="sm"
              disabled={!webQrLink.trim() || cloudActionMutation.isPending}
              onClick={() => {
                const link = webQrLink.trim();
                const persistent = webApproveMode === "persistent";
                cloudActionMutation.mutate(
                  {
                    action: "cloud_approve_web_qr",
                    cloud: { qrLink: link, persistent },
                  },
                  {
                    onSuccess: (res) => {
                      setWebQrLink("");
                      const isWeb = res?.isWebEphemeral !== false;
                      const isPersistent = res?.persistent === true;
                      toast.success(
                        !isWeb
                          ? "已批准新设备登录并签发端到端背书"
                          : isPersistent
                            ? "已批准长期网页登录"
                            : "已批准临时网页登录（7 天自动过期）",
                      );
                      onDone();
                    },
                  },
                );
              }}
            >
              <ShieldCheck data-icon="inline-start" />
              批准登录
            </Button>
          </div>
        </div>
      )}
    </div>
  );
}

export function StandaloneRelayBlock({
  controller,
}: {
  controller: CloudRelayController;
}) {
  const {
    relay,
    relayExpanded,
    setRelayExpanded,
    relayEndpoint,
    setRelayEndpoint,
    relayQuicPort,
    setRelayQuicPort,
    relaySecret,
    setRelaySecret,
    relayTlsPin,
    setRelayTlsPin,
    relaySaveMutation,
    relayDisconnectMutation,
    issuingRelayLink,
    issueRelayPairingLink,
  } = controller;

  const isOpen = relayExpanded || Boolean(relay?.enabled);

  return (
    <div className="flex flex-col gap-3">
      <div className="flex items-center justify-between gap-3">
        <div className="min-w-0">
          <div className="flex flex-wrap items-center gap-2 text-[13px] font-medium">
            <span>独立盲中继（自部署 lever-relay）</span>
            {relay?.enabled && (
              <Badge
                variant="secondary"
                className={
                  relay.online
                    ? "bg-[color-mix(in_srgb,var(--status-positive)_12%,transparent)] text-[var(--status-positive)]"
                    : undefined
                }
              >
                {relay.online
                  ? `在线${relay.transport ? ` · ${relay.transport.toUpperCase()}` : ""}`
                  : "连接中"}
              </Badge>
            )}
          </div>
          <p
            className={`mt-0.5 text-xs ${
              relay?.error ? "text-destructive" : "text-muted-foreground"
            }`}
          >
            {relay?.error
              ? `连接异常：${relay.error}`
              : "无需账号或数据库，仅部署单个无状态 lever-relay 二进制即可跨网端到端加密转发。"}
          </p>
        </div>
        <Switch
          checked={isOpen}
          onCheckedChange={(checked) => {
            if (!checked && relay?.enabled) {
              relayDisconnectMutation.mutate();
            } else {
              setRelayExpanded(checked);
            }
          }}
          aria-label="启用自部署盲中继"
        />
      </div>

      {isOpen && (
        <div className="flex flex-col gap-3 pt-1">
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
                  relay?.hasSecret
                    ? "已保存（留空保持不变）"
                    : "输入 RELAY_SECRET"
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

          <div className="flex flex-wrap items-center justify-end gap-2">
            {relay?.enabled && (
              <>
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  disabled={issuingRelayLink}
                  onClick={() => void issueRelayPairingLink()}
                >
                  <Copy data-icon="inline-start" />
                  {issuingRelayLink ? "生成中…" : "复制配对链接"}
                </Button>
                <Button
                  type="button"
                  variant="ghost"
                  size="sm"
                  disabled={relayDisconnectMutation.isPending}
                  onClick={() => relayDisconnectMutation.mutate()}
                >
                  <Unlink data-icon="inline-start" />
                  断开
                </Button>
              </>
            )}
            <Button
              type="button"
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
    </div>
  );
}
