import { RelayQuickSetup } from "./RelayQuickSetup";
import { useEffect, useState } from "react";
import {
  keepPreviousData,
  useMutation,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { QRCodeSVG } from "qrcode.react";
import {
  ArrowUpRight,
  Cloud,
  Copy,
  Loader2,
  QrCode,
  RefreshCw,
  RotateCcw,
  ShieldCheck,
  Unlink,
} from "lucide-react";
import { toast } from "sonner";
import { api } from "@/api/client";
import {
  CLOUD_STATUS_QUERY_KEY,
  activeCloudDevices,
  type CloudStatus,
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
    queryFn: () =>
      api<CloudStatus>("/remote", {
        action: "cloud_status",
        cloud: { scope: "summary" },
      }),
    placeholderData: keepPreviousData,
    staleTime: 10_000,
    refetchInterval: visible ? 15_000 : false,
  });

  const relayQuery = useQuery({
    queryKey: ["remote", "relay-status"],
    enabled: visible,
    queryFn: () => api<RelayStatus>("/remote", { action: "relay_status" }),
    placeholderData: keepPreviousData,
    staleTime: 10_000,
    refetchInterval: visible ? 15_000 : false,
  });

  // Cloud relay preference & reset-root state
  const [resetRootDialogOpen, setResetRootDialogOpen] = useState(false);
  const [cloudPreferredRegion, setCloudPreferredRegion] = useState("");
  const [cloudCustomRelayUrl, setCloudCustomRelayUrl] = useState("");
  const [cloudRelayTlsPin, setCloudRelayTlsPin] = useState("");
  const [cloudSettingsInit, setCloudSettingsInit] = useState(false);

  // Standalone relay state
  const [relayExpanded, setRelayExpanded] = useState(false);
  const [relayEndpoint, setRelayEndpoint] = useState("");
  const [relayQuicPort, setRelayQuicPort] = useState("");
  const [relaySecret, setRelaySecret] = useState("");
  const [relayTlsPin, setRelayTlsPin] = useState("");
  const [relayInitialized, setRelayInitialized] = useState(false);
  const [issuingRelayLink, setIssuingRelayLink] = useState(false);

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
    if (!data?.signedIn) {
      if (cloudSettingsInit) setCloudSettingsInit(false);
      return;
    }
    if (cloudSettingsInit) return;
    setCloudPreferredRegion(data.preferredRegion ?? "");
    setCloudCustomRelayUrl(data.customRelayUrl ?? "");
    setCloudRelayTlsPin(data.relayTlsPin ?? "");
    setCloudSettingsInit(true);
  }, [cloudQuery.data, cloudSettingsInit]);

  const invalidateAll = () => {
    void qc.invalidateQueries({ queryKey: ["remote"] });
    void qc.invalidateQueries({ queryKey: ["nodes"] });
  };

  const cloudActionMutation = useMutation({
    mutationFn: (payload: Record<string, unknown>) =>
      api<Record<string, unknown>>("/remote", payload),
    onSuccess: (_res, payload) => {
      const action = String(payload.action ?? "");
      if (action === "cloud_sync") {
        toast.success("已同步云端设备");
      } else if (action === "cloud_reconnect") {
        toast.success("已重新发起 Lever Cloud 连接");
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
      } else if (action === "cloud_reset_root") {
        setResetRootDialogOpen(false);
        toast.success("已重置设备信任并将本机设为新根设备");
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
  const cloudDevices = activeCloudDevices(cloud?.devices);
  const controlPlaneUrl = cloud?.controlPlaneUrl ?? "";

  return {
    cloud,
    relay,
    cloudDevices,
    controlPlaneUrl,
    resetRootDialogOpen,
    setResetRootDialogOpen,
    cloudPreferredRegion,
    setCloudPreferredRegion,
    cloudCustomRelayUrl,
    setCloudCustomRelayUrl,
    cloudRelayTlsPin,
    setCloudRelayTlsPin,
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

export function CloudReachabilityStrip({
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
  const { cloud, cloudActionMutation, setResetRootDialogOpen } = controller;

  if (!cloud?.signedIn) {
    return (
      <section
        className="panel-surface flex flex-wrap items-center justify-between gap-3 px-[18px] py-3.5"
        aria-label="Lever Cloud 状态"
      >
        <div className="flex min-w-0 flex-1 items-center gap-3">
          <span className="account-method-icon" aria-hidden="true">
            <Cloud className="size-4 text-foreground/85" />
          </span>
          <div className="min-w-0">
            <div className="text-[13.5px] font-medium text-foreground">
              尚未登录 Lever Cloud
            </div>
            <p className="mt-0.5 text-xs text-muted-foreground">
              登录后自动发现名下设备并跨网端到端连接；也可仅使用下方局域网或
              SSH 直连。
            </p>
          </div>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <Button
            type="button"
            variant="outline"
            size="sm"
            onClick={onOpenQrLogin}
          >
            <QrCode data-icon="inline-start" />
            扫码登录
          </Button>
          {onOpenAccountSettings && (
            <Button
              type="button"
              size="sm"
              onClick={onOpenAccountSettings}
            >
              前往登录
            </Button>
          )}
        </div>
      </section>
    );
  }

  const syncing =
    cloudActionMutation.isPending &&
    (cloudActionMutation.variables as { action?: string } | undefined)
      ?.action === "cloud_sync";

  return (
    <section
      className="panel-surface overflow-hidden"
      aria-label="实时连接通道概览"
    >
      <div className="flex flex-wrap items-center justify-between gap-3 px-[18px] py-3 text-xs">
        <div className="flex min-w-0 flex-wrap items-center gap-x-4 gap-y-1.5">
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

        <div className="flex flex-wrap items-center gap-1">
          <Button
            type="button"
            variant="ghost"
            size="xs"
            disabled={cloudActionMutation.isPending}
            onClick={() => cloudActionMutation.mutate({ action: "cloud_sync" })}
          >
            <RefreshCw
              data-icon="inline-start"
              className={syncing ? "animate-spin" : undefined}
            />
            同步
          </Button>
          {cloud.endorsed ? (
            <Button
              type="button"
              variant="ghost"
              size="xs"
              onClick={onOpenApproveLink}
            >
              <ShieldCheck data-icon="inline-start" />
              批准链接
            </Button>
          ) : (
            <Button
              type="button"
              variant="ghost"
              size="xs"
              onClick={() => setResetRootDialogOpen(true)}
            >
              <RotateCcw data-icon="inline-start" />
              重置信任
            </Button>
          )}
          {onOpenAccountSettings && (
            <Button
              type="button"
              variant="ghost"
              size="xs"
              onClick={onOpenAccountSettings}
            >
              账号与额度
              <ArrowUpRight className="size-3 opacity-70" />
            </Button>
          )}
        </div>
      </div>

      {(cloud.error || cloud.sessionExpired || !cloud.endorsed) && (
        <div className="flex flex-wrap items-center justify-between gap-2 border-t border-[var(--surface-border)] bg-foreground/[0.015] px-[18px] py-2 text-xs">
          {cloud.sessionExpired ? (
            <span className="text-destructive">
              云端登录已过期，请前往「账号与额度」重新登录。
            </span>
          ) : cloud.error ? (
            <span className="text-destructive">连接异常：{cloud.error}</span>
          ) : (
            <span className="text-muted-foreground">
              当前设备尚未背书。请在一台已背书设备上批准此设备，或点击「重置信任」将本机设为新根设备。
            </span>
          )}
          {cloud.error && !cloud.sessionExpired && (
            <Button
              type="button"
              variant="outline"
              size="xs"
              disabled={cloudActionMutation.isPending}
              onClick={() =>
                cloudActionMutation.mutate({ action: "cloud_reconnect" })
              }
            >
              <RefreshCw data-icon="inline-start" />
              重连
            </Button>
          )}
        </div>
      )}
    </section>
  );
}

export function CloudRelayPreferencesBlock({
  controller,
}: {
  controller: CloudRelayController;
}) {
  const {
    cloud,
    cloudPreferredRegion,
    setCloudPreferredRegion,
    cloudCustomRelayUrl,
    setCloudCustomRelayUrl,
    cloudRelayTlsPin,
    setCloudRelayTlsPin,
    setResetRootDialogOpen,
    cloudActionMutation,
  } = controller;

  if (!cloud?.signedIn) return null;

  return (
    <div className="flex flex-col gap-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="min-w-0">
          <div className="text-[13px] font-medium text-foreground">
            Lever Cloud 中继偏好
          </div>
          <p className="mt-0.5 text-xs text-muted-foreground">
            留空默认自动就近接入；也可指定区域或自建私有中继节点。
          </p>
        </div>
        {!cloud.endorsed && (
          <Button
            type="button"
            variant="outline"
            size="sm"
            onClick={() => setResetRootDialogOpen(true)}
          >
            <RotateCcw data-icon="inline-start" />
            设为新根设备
          </Button>
        )}
      </div>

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
          variant="outline"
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
  );
}

export function CloudResetRootDialog({
  controller,
}: {
  controller: CloudRelayController;
}) {
  const { resetRootDialogOpen, setResetRootDialogOpen, cloudActionMutation } =
    controller;

  return (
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
  sshHosts,
}: {
  sshHosts: string[];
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
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="min-w-0 flex-1 basis-52">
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
              : relay?.enabled
                ? relay.endpoint
                : "通过 SSH 快速部署，或打开开关手动填写已有中继。"}
          </p>
        </div>
        <div className="flex shrink-0 items-center gap-2">
          <RelayQuickSetup controller={controller} hosts={sshHosts} />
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
