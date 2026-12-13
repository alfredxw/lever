import { useEffect, useMemo, useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { QRCodeSVG } from "qrcode.react";
import {
  Check,
  Copy,
  Globe,
  Laptop,
  Link2,
  Plus,
  QrCode,
  Radar,
  RefreshCw,
  Server,
  ShieldCheck,
  SlidersHorizontal,
  Smartphone,
  Terminal,
  Trash2,
  Unlink,
  Wifi,
} from "lucide-react";
import { toast } from "sonner";
import { api, localApi } from "@/api/client";
import { clearNodeState, type NodeOverview } from "@/features/nodes/nodes";
import type {
  Agent,
  Chat,
  ScreenShareStatus,
  SharedScope,
} from "@/api/types.gen";
import type { Device, Role } from "@/api/hub.gen";
import {
  SSHDeviceControls,
  SSHHostConnectDialog,
  type SSHPeerConfig,
} from "./SSHHostDialog";
import { CloudRelaySection } from "./CloudRelaySection";
import { deviceLink } from "@/hub/client";
import { AgentAvatar } from "@/features/agents/AgentAvatar";
import { Badge } from "@/components/ui/badge";
import { copyTextToClipboard } from "@/lib/clipboard";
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
import { SettingsGroup, SettingsRow } from "./SettingsControls";

type Access = "chat" | "workspace" | "admin";

export interface Binding extends SharedScope {
  login: boolean;
  loginSupported: boolean;
  lan: boolean;
  lanAddr?: string;
  lanError?: string;
  direct?: boolean;
  origin: string;
  tlsPin?: string;
  spaceKind?: string;
  deviceId: string;
  role: Role;
  online: boolean;
  error?: string;
  accessLevel?: Access | "none";
  requireApproval?: boolean;
  readOnlyFs?: boolean;
  exposeAll: boolean;
  allowDelegation?: boolean;
  agents: string[];
}

interface LocalPolicy {
  accessLevel: Access;
  readOnlyFs: boolean;
  requireApproval: boolean;
  exposeAll: boolean;
  allowDelegation: boolean;
  agents: string[];
  lan: boolean;
}

interface LocalInfo {
  deviceId: string;
  hostName: string;
  platform: string;
  login: boolean;
  loginSupported: boolean;
  lanAddr?: string;
  lanAddrs?: string[];
  lanAddrLink?: string;
  lanError?: string;
  policy?: LocalPolicy;
}

interface LANTicketResult {
  fingerprint: string;
  code: string;
  expires: number;
  hostId: string;
  hostName: string;
  lan: string;
  link: string;
  scope: SharedScope;
}

interface TrustedController {
  id: string;
  name: string;
}

interface PairedPeer {
  nodeId: string;
  name: string;
  platform?: string;
  address: string;
}

interface PeerHint {
  id: string;
  name?: string;
  platform?: string;
  address: string;
}

interface PairTarget {
  hub: string;
  code: string;
  role: string;
  link?: string;
}

interface UnifiedDevice {
  id: string;
  name: string;
  role: Role;
  platform: string;
  online: boolean;
  draining: boolean;
  revoked: boolean;
  viaHub: boolean;
  viaDirectController: boolean;
  viaDirectPeer: boolean;
  viaSSH: boolean;
  sshHost?: string;
  remoteOs?: string;
  remoteArch?: string;
  remoteVersion?: string;
  sshLastError?: string;
  route?: string;
  rttMs?: number;
  peerAddress?: string;
  accessLevel?: string;
  requireApproval?: boolean;
  hubTrusted: boolean;
  hubScope?: SharedScope;
  hubCanControl: boolean;
  hubCanExecute: boolean;
  hubOnline: boolean;
}

const ROLE_LABELS: Record<string, string> = {
  workstation: "工作机",
  executor: "仅执行",
  controller: "控制端",
};

const ACCESS_LABELS: Record<string, string> = {
  chat: "对话",
  workspace: "工作区",
  admin: "管理",
};

function parsePairingInput(raw: string, fallbackOrigin: string) {
  const trimmed = raw.trim();
  if (!trimmed) return { ok: false as const, error: "请输入配对链接或配对码" };
  if (trimmed.includes("://")) {
    try {
      const u = new URL(trimmed);
      if (u.protocol !== "leverdevice:" || u.hostname !== "pair")
        throw new Error();
      const hub = (u.searchParams.get("hub") ?? "").trim();
      const lan = (u.searchParams.get("lan") ?? "").trim();
      const addr = (u.searchParams.get("addr") ?? "").trim();
      const code = (u.searchParams.get("code") ?? "").trim();
      if ((!hub && !lan && !addr) || !code) throw new Error();
      return { ok: true as const, hub, code, link: trimmed };
    } catch {
      return {
        ok: false as const,
        error: "请粘贴目标设备或 Hub 生成的完整配对链接",
      };
    }
  }
  const hub = fallbackOrigin.trim();
  if (!hub)
    return {
      ok: false as const,
      error: "使用配对码连接时请填写 Hub 地址（或直接粘贴完整配对链接）",
    };
  return { ok: true as const, hub, code: trimmed, link: undefined };
}

function useNowSeconds(active: boolean) {
  const [now, setNow] = useState(() => Math.floor(Date.now() / 1000));
  useEffect(() => {
    if (!active) return;
    setNow(Math.floor(Date.now() / 1000));
    const timer = setInterval(
      () => setNow(Math.floor(Date.now() / 1000)),
      1000,
    );
    return () => clearInterval(timer);
  }, [active]);
  return now;
}

function DeviceIcon({ platform, role }: { platform?: string; role?: string }) {
  const p = (platform ?? "").toLowerCase();
  if (p === "ios" || p === "android" || role === "controller") {
    return <Smartphone className="size-4 text-muted-foreground" />;
  }
  if (p === "linux" && role === "executor") {
    return <Server className="size-4 text-muted-foreground" />;
  }
  return <Laptop className="size-4 text-muted-foreground" />;
}

export function useRemoteBindings(visible = true) {
  return useQuery({
    queryKey: ["remote", "bindings"],
    queryFn: () => api<Binding[]>("/remote", { action: "status" }),
    enabled: visible,
    refetchInterval: visible ? 8000 : false,
  });
}

export function RemoteDevices({
  visible = true,
  title = "远程与设备",
  titleId = "settings-section-remoteDevices",
  agents,
}: {
  visible?: boolean;
  title?: string;
  titleId?: string;
  agents: Agent[];
  chats?: Chat[];
}) {
  const bindings = useRemoteBindings(visible);
  const localInfo = useQuery({
    queryKey: ["remote", "local-info"],
    queryFn: () => api<LocalInfo>("/remote", { action: "local_info" }),
    enabled: visible,
    refetchInterval: visible ? 10000 : false,
  });
  const loginStatus = useQuery({
    queryKey: ["remote", "login-status"],
    queryFn: () =>
      api<{ login: boolean; loginSupported: boolean }>("/remote", {
        action: "login_status",
      }),
    enabled: visible,
    refetchInterval: false,
  });
  const qc = useQueryClient();
  const [addingHub, setAddingHub] = useState(false);
  const [pairModalOpen, setPairModalOpen] = useState(false);
  const [sshModalOpen, setSshModalOpen] = useState(false);
  const [lanAddrModalOpen, setLanAddrModalOpen] = useState(false);
  const [editingDevice, setEditingDevice] = useState<UnifiedDevice>();
  const [unpairHubTarget, setUnpairHubTarget] = useState<Binding>();
  const [manualControllerId, setManualControllerId] = useState("");
  const [browsePath, setBrowsePath] = useState("");

  const list = bindings.data ?? [];
  const directBinding = useMemo(
    () => list.find((b) => b.direct || !b.origin),
    [list],
  );
  const hubBindings = useMemo(
    () => list.filter((b) => !b.direct && !!b.origin),
    [list],
  );
  const hubExecBindings = useMemo(
    () => hubBindings.filter((b) => b.role !== "controller"),
    [hubBindings],
  );
  const primaryHubBinding = useMemo(
    () =>
      hubBindings.find((b) => b.role !== "executor" && b.online) ??
      hubBindings.find((b) => b.role !== "executor") ??
      hubBindings[0],
    [hubBindings],
  );
  const primaryExecBinding = useMemo(
    () => directBinding ?? hubExecBindings[0],
    [directBinding, hubExecBindings],
  );

  const activeAgents = useMemo(
    () => agents.filter((a) => !a.archived),
    [agents],
  );
  const directScope = useMemo(
    () =>
      directBinding
        ? { hubId: directBinding.hubId, spaceId: directBinding.spaceId }
        : undefined,
    [directBinding],
  );
  const hubScope = useMemo(
    () =>
      primaryHubBinding
        ? {
            hubId: primaryHubBinding.hubId,
            spaceId: primaryHubBinding.spaceId,
          }
        : undefined,
    [primaryHubBinding],
  );

  const effectivePolicy: LocalPolicy = useMemo(() => {
    const fallback = localInfo.data?.policy;
    return {
      accessLevel:
        primaryExecBinding?.accessLevel &&
        primaryExecBinding.accessLevel !== "none"
          ? primaryExecBinding.accessLevel
          : (fallback?.accessLevel ?? "workspace"),
      readOnlyFs:
        primaryExecBinding?.readOnlyFs ?? fallback?.readOnlyFs ?? false,
      requireApproval:
        hubExecBindings[0]?.requireApproval ??
        fallback?.requireApproval ??
        false,
      exposeAll: primaryExecBinding?.exposeAll ?? fallback?.exposeAll ?? true,
      allowDelegation:
        primaryExecBinding?.allowDelegation ??
        fallback?.allowDelegation ??
        true,
      agents: primaryExecBinding?.agents ?? fallback?.agents ?? [],
      lan: list.some((b) => b.lan) || (fallback?.lan ?? false),
    };
  }, [primaryExecBinding, hubExecBindings, localInfo.data?.policy, list]);

  const browseRoots = useQuery({
    queryKey: ["remote", "browse-roots"],
    enabled: visible && effectivePolicy.accessLevel === "admin",
    queryFn: () =>
      api<{ id: string; path: string }[]>("/remote", {
        action: "browse_roots",
      }),
  });

  const pairedPeers = useQuery({
    queryKey: ["remote", "peers"],
    enabled: visible,
    queryFn: () => localApi<PairedPeer[]>("/remote", { action: "peers" }),
    refetchInterval: visible ? 6000 : false,
  });

  const sshPeers = useQuery({
    queryKey: ["remote", "ssh"],
    enabled: visible,
    queryFn: () => localApi<SSHPeerConfig[]>("/remote", { action: "ssh_list" }),
    refetchInterval: visible ? 8000 : false,
  });

  const remoteNodes = useQuery({
    queryKey: ["remote", "nodes"],
    enabled: visible,
    queryFn: () => localApi<NodeOverview[]>("/nodes"),
    refetchInterval: visible ? 6000 : false,
  });

  const screenShare = useQuery({
    queryKey: ["screen-share", "local"],
    enabled: visible,
    queryFn: () => api<ScreenShareStatus>("/screen-share"),
    refetchInterval: visible ? 10000 : false,
  });

  const screenShareMutation = useMutation({
    mutationFn: (enabled: boolean) =>
      api<ScreenShareStatus>("/screen-share", { enabled }, "PUT"),
    onSuccess: (next) => {
      qc.setQueryData(["screen-share", "local"], next);
      toast.success(next.enabled ? "已开启远程屏幕共享" : "已关闭远程屏幕共享");
    },
    onError: (err) => {
      toast.error(err instanceof Error ? err.message : "更新远程屏幕共享失败");
    },
  });

  const pendingDirect = useQuery({
    queryKey: ["remote", "pending-controllers", directScope?.spaceId],
    enabled: visible && !!directScope,
    refetchInterval: visible ? 5000 : false,
    queryFn: () =>
      api<TrustedController[]>("/remote", {
        action: "pending_controllers",
        scope: directScope,
      }),
  });

  const directTrusted = useQuery({
    queryKey: ["remote", "trusted", directScope?.hubId, directScope?.spaceId],
    enabled: visible && !!directScope,
    queryFn: () =>
      api<TrustedController[]>("/remote", {
        action: "trusted",
        scope: directScope,
      }),
    refetchInterval: visible ? (pairModalOpen ? 2500 : 6000) : false,
  });

  const hubTrusted = useQuery({
    queryKey: ["remote", "trusted", hubScope?.hubId, hubScope?.spaceId],
    enabled: visible && !!hubScope && primaryHubBinding?.role !== "controller",
    queryFn: () =>
      api<TrustedController[]>("/remote", {
        action: "trusted",
        scope: hubScope,
      }),
  });

  const hubDevices = useQuery({
    queryKey: ["remote", "devices", hubScope?.hubId, hubScope?.spaceId],
    enabled:
      visible &&
      !!hubScope &&
      !!primaryHubBinding?.online &&
      primaryHubBinding.role !== "executor",
    queryFn: () =>
      api<Device[]>("/remote", { action: "devices", scope: hubScope }),
    refetchInterval: visible ? (pairModalOpen ? 3000 : 12000) : false,
  });

  const mutation = useMutation({
    mutationFn: (input: unknown) => api("/remote", input),
    onSuccess: (_, input) => {
      const { action, id, controllerId } = input as {
        action: string;
        id?: string;
        controllerId?: string;
      };
      if (action === "forget_peer" && id) clearNodeState(id, qc);
      if (action === "untrust" && controllerId)
        clearNodeState(controllerId, qc);
      if (
        action === "local_only" ||
        action === "expose" ||
        action === "expose_all"
      ) {
        void qc.invalidateQueries({ queryKey: ["overview"] });
      }
      void qc.invalidateQueries({ queryKey: ["remote"] });
    },
    onError: (err) => {
      toast.error(err instanceof Error ? err.message : String(err));
    },
  });

  const pairTarget = async (pair: PairTarget) => {
    await api("/remote", {
      action: "pair",
      pair,
    });
    await qc.invalidateQueries({ queryKey: ["remote"] });
    await qc.invalidateQueries({ queryKey: ["nodes"] });
  };

  const ownDeviceId = localInfo.data?.deviceId ?? list[0]?.deviceId ?? "";
  const hostName = localInfo.data?.hostName || "本机电脑";
  const hostPlatform = localInfo.data?.platform || "darwin";
  const loginSupported =
    loginStatus.data?.loginSupported ??
    localInfo.data?.loginSupported ??
    list[0]?.loginSupported ??
    false;
  const loginEnabled =
    loginStatus.data?.login ??
    localInfo.data?.login ??
    list[0]?.login ??
    false;
  const lanAddr =
    directBinding?.lanAddr ??
    hubBindings.find((b) => b.lanAddr)?.lanAddr ??
    localInfo.data?.lanAddr;
  const lanAddrs = useMemo(() => {
    const list = localInfo.data?.lanAddrs ?? [];
    if (list.length > 0) return list;
    return lanAddr ? [lanAddr] : [];
  }, [localInfo.data?.lanAddrs, lanAddr]);
  const lanAddrLink = localInfo.data?.lanAddrLink;
  const lanError =
    directBinding?.lanError ??
    hubBindings.find((b) => b.lanError)?.lanError ??
    localInfo.data?.lanError;

  const unifiedDevices = useMemo<UnifiedDevice[]>(() => {
    const map = new Map<string, UnifiedDevice>();
    const hubTrustSet = new Set((hubTrusted.data ?? []).map((t) => t.id));
    const sshMap = new Map((sshPeers.data ?? []).map((s) => [s.nodeId, s]));
    const nodeMap = new Map(
      (remoteNodes.data ?? []).map((entry) => [entry.node.nodeId, entry]),
    );
    const hubCanControl = !!primaryHubBinding && primaryHubBinding.role !== "executor";
    const hubCanExecute = !!primaryHubBinding && primaryHubBinding.role !== "controller";
    const hubOnline = !!primaryHubBinding?.online;

    for (const d of hubDevices.data ?? []) {
      if (d.revoked) continue;
      const liveEntry = nodeMap.get(d.id);
      const liveNode = liveEntry?.node;
      map.set(d.id, {
        id: d.id,
        name: d.name,
        role: d.role,
        platform: d.platform || "unknown",
        online: liveNode ? liveNode.online : d.online,
        draining: d.draining,
        revoked: d.revoked,
        viaHub: true,
        viaDirectController: false,
        viaDirectPeer: false,
        viaSSH: false,
        route: liveEntry?.route,
        rttMs: liveEntry?.rttMs,
        accessLevel: liveNode?.accessLevel ?? d.node?.accessLevel,
        requireApproval: d.node?.requireApproval,
        hubTrusted: hubTrustSet.has(d.id),
        hubScope,
        hubCanControl,
        hubCanExecute,
        hubOnline,
      });
    }

    for (const t of hubTrusted.data ?? []) {
      if (!map.has(t.id)) {
        map.set(t.id, {
          id: t.id,
          name: t.name,
          role: "controller",
          platform: "mobile",
          online: false,
          draining: false,
          revoked: false,
          viaHub: true,
          viaDirectController: false,
          viaDirectPeer: false,
          viaSSH: false,
          hubTrusted: true,
          hubScope,
          hubCanControl,
          hubCanExecute,
          hubOnline,
        });
      }
    }

    for (const peer of pairedPeers.data ?? []) {
      const sshInfo = sshMap.get(peer.nodeId);
      const liveEntry = nodeMap.get(peer.nodeId);
      const liveNode = liveEntry?.node;
      const isSSH = peer.address.startsWith("ssh://") || !!sshInfo;
      const sshHost =
        sshInfo?.sshHost ??
        (peer.address.startsWith("ssh://")
          ? peer.address.slice("ssh://".length)
          : undefined);
      const existing = map.get(peer.nodeId);
      if (existing) {
        existing.viaDirectPeer = true;
        existing.peerAddress = peer.address;
        if (isSSH) {
          existing.viaSSH = true;
          existing.sshHost = sshHost;
          existing.remoteOs = sshInfo?.remoteOs;
          existing.remoteArch = sshInfo?.remoteArch;
          existing.remoteVersion = sshInfo?.remoteVersion;
          existing.sshLastError = sshInfo?.lastError;
        }
        if (liveNode) {
          existing.online = liveNode.online;
          existing.route = liveEntry?.route ?? existing.route;
          existing.rttMs = liveEntry?.rttMs;
          existing.accessLevel = liveNode.accessLevel || existing.accessLevel;
        }
        if (!existing.platform || existing.platform === "unknown") {
          existing.platform =
            sshInfo?.remoteOs || peer.platform || "linux";
        }
      } else {
        map.set(peer.nodeId, {
          id: peer.nodeId,
          name: peer.name || liveNode?.name || peer.nodeId.slice(0, 8),
          role: "workstation",
          platform: sshInfo?.remoteOs || peer.platform || "darwin",
          online: liveNode ? liveNode.online : !isSSH,
          draining: liveNode?.draining ?? false,
          revoked: false,
          viaHub: false,
          viaDirectController: false,
          viaDirectPeer: true,
          viaSSH: isSSH,
          sshHost,
          remoteOs: sshInfo?.remoteOs,
          remoteArch: sshInfo?.remoteArch,
          remoteVersion: sshInfo?.remoteVersion,
          sshLastError: sshInfo?.lastError,
          route: liveEntry?.route,
          rttMs: liveEntry?.rttMs,
          peerAddress: peer.address,
          accessLevel: liveNode?.accessLevel,
          hubTrusted: false,
          hubScope,
          hubCanControl,
          hubCanExecute,
          hubOnline,
        });
      }
    }

    for (const t of directTrusted.data ?? []) {
      const existing = map.get(t.id);
      if (existing) {
        existing.viaDirectController = true;
        if (!existing.name) existing.name = t.name;
      } else {
        map.set(t.id, {
          id: t.id,
          name: t.name,
          role: "controller",
          platform: "mobile",
          online: effectivePolicy.lan && !!lanAddr,
          draining: false,
          revoked: false,
          viaHub: false,
          viaDirectController: true,
          viaDirectPeer: false,
          viaSSH: false,
          hubTrusted: false,
          hubScope,
          hubCanControl,
          hubCanExecute,
          hubOnline,
        });
      }
    }

    return [...map.values()].sort((a, c) => {
      if (a.id === ownDeviceId) return -1;
      if (c.id === ownDeviceId) return 1;
      if (a.online !== c.online) return a.online ? -1 : 1;
      return a.name.localeCompare(c.name);
    });
  }, [
    hubDevices.data,
    hubTrusted.data,
    pairedPeers.data,
    sshPeers.data,
    remoteNodes.data,
    directTrusted.data,
    primaryHubBinding,
    hubScope,
    effectivePolicy.lan,
    lanAddr,
    ownDeviceId,
  ]);

  const externalDevicesCount = unifiedDevices.filter(
    (d) => d.id !== ownDeviceId,
  ).length;

  const copyText = async (text: string, msg: string) => {
    try {
      await copyTextToClipboard(text);
      toast.success(msg);
    } catch {
      toast.error("复制失败");
    }
  };

  const hasExecutorRole =
    list.length === 0 || list.some((b) => b.role !== "controller");

  return (
    <div className="flex flex-col gap-6">
      {/* Page Header */}
      <div className="flex flex-wrap items-start justify-between gap-4">
        <div className="min-w-0 flex-1">
          <h2
            id={titleId}
            className="text-[length:var(--page-title-size)] leading-[1.4] font-semibold tracking-[-0.025em]"
          >
            {title}
          </h2>
          <p className="mt-1 text-[13px] text-muted-foreground">
            支持通过 Lever Cloud、自部署盲中继（lever-relay）、SSH 直连或同网免中继直连手机与其他电脑。
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <Button variant="outline" onClick={() => setSshModalOpen(true)}>
            <Terminal data-icon="inline-start" />
            连接 SSH 主机
          </Button>
          <Button onClick={() => setPairModalOpen(true)}>
            <QrCode data-icon="inline-start" />
            配对新设备
          </Button>
        </div>
      </div>

      {bindings.error && (
        <p role="alert" className="text-xs text-destructive">
          {String(bindings.error)}
        </p>
      )}

      {/* 0. Lever Cloud 与独立盲中继 */}
      <CloudRelaySection visible={visible} />

      {/* 1. Lever Hub 连接 */}
      <SettingsGroup title="Lever Hub 连接">
        {hubBindings.length === 0 ? (
          <div className="flex flex-col gap-3.5 p-4">
            <div className="flex items-start gap-3">
              <span className="mt-0.5 flex size-8 shrink-0 items-center justify-center rounded-lg border border-border bg-background text-muted-foreground">
                <Globe className="size-4" />
              </span>
              <div className="min-w-0 flex-1">
                <div className="flex flex-wrap items-center gap-2 text-[13.5px] font-medium">
                  <span>连接自托管 Lever Hub</span>
                  <Badge variant="outline">可选</Badge>
                </div>
                <p className="mt-0.5 text-xs leading-relaxed text-muted-foreground">
                  局域网下可直接点击右上角「配对新设备」免 Hub
                  连接；接入 Hub 后支持公网跨网访问、共享任务与系统锁屏推送。
                </p>
              </div>
            </div>
            <PairHubForm
              inline
              submitLabel="连接 Hub"
              onPair={async (pair) => {
                await pairTarget(pair);
                toast.success("配对成功");
              }}
            />
          </div>
        ) : (
          <>
            {hubBindings.map((b) => (
              <SettingsRow
                key={b.hubId + ":" + b.spaceId}
                title={
                  <span className="flex flex-wrap items-center gap-2">
                    <span
                      className={`size-2 shrink-0 rounded-full ${
                        b.online ? "bg-emerald-500" : "bg-muted-foreground/50"
                      }`}
                      aria-hidden="true"
                    />
                    <span className="font-mono text-[13px]">{b.origin}</span>
                    <Badge variant="outline">
                      {ROLE_LABELS[b.role] ?? b.role}
                    </Badge>
                    <Badge variant={b.online ? "secondary" : "outline"}>
                      {b.online ? "已连接" : "离线"}
                    </Badge>
                  </span>
                }
                description={
                  b.error
                    ? `连接异常：${b.error}`
                    : `空间 ${b.spaceId.slice(0, 8)}`
                }
              >
                <Button
                  variant="ghost"
                  size="sm"
                  onClick={() => setUnpairHubTarget(b)}
                >
                  <Unlink data-icon="inline-start" />
                  断开配对
                </Button>
              </SettingsRow>
            ))}
            {ownDeviceId && (
              <SettingsRow
                title="本机设备 ID"
                description="用于在配对设备列表中识别此电脑。"
              >
                <div className="flex items-center gap-2">
                  <code className="rounded-md bg-muted px-2 py-1 font-mono text-xs text-muted-foreground">
                    {ownDeviceId}
                  </code>
                  <Button
                    variant="outline"
                    size="icon-sm"
                    aria-label="复制设备 ID"
                    title="复制设备 ID"
                    onClick={() => void copyText(ownDeviceId, "已复制设备 ID")}
                  >
                    <Copy />
                  </Button>
                </div>
              </SettingsRow>
            )}
          </>
        )}
      </SettingsGroup>

      {/* 2. 已配对设备（统一去重视图：融合本机、Hub 设备、直连手机与直连电脑） */}
      <SettingsGroup title="已连接设备">
        {!unifiedDevices.some((d) => d.id === ownDeviceId) && (
          <SettingsRow
            title={
              <span className="flex flex-wrap items-center gap-2">
                <span className="flex size-7 shrink-0 items-center justify-center rounded-md border border-border bg-muted/60">
                  <DeviceIcon platform={hostPlatform} role="workstation" />
                </span>
                <span className="font-medium">{hostName}</span>
                <Badge variant="secondary">本机</Badge>
                {effectivePolicy.lan && lanAddr ? (
                  <Badge variant="secondary">
                    <span className="size-1.5 rounded-full bg-emerald-500" />
                    局域网就绪
                  </Badge>
                ) : (
                  <Badge variant="outline">局域网未开启</Badge>
                )}
              </span>
            }
            description={
              effectivePolicy.lan && lanAddr
                ? `直连地址 ${lanAddr} · 共 ${activeAgents.length} 个本机 Agent`
                : `共 ${activeAgents.length} 个本机 Agent · 点击右侧生成配对码即可连接新设备`
            }
          >
            <div className="flex items-center gap-2">
              {effectivePolicy.lan && lanAddr && lanAddrLink && (
                <Button
                  variant="ghost"
                  size="sm"
                  onClick={() => setLanAddrModalOpen(true)}
                >
                  <QrCode data-icon="inline-start" />
                  地址码
                </Button>
              )}
              {ownDeviceId && (
                <Button
                  variant="ghost"
                  size="icon-sm"
                  aria-label="复制设备 ID"
                  title="复制设备 ID"
                  onClick={() => void copyText(ownDeviceId, "已复制设备 ID")}
                >
                  <Copy />
                </Button>
              )}
              {externalDevicesCount === 0 && (
                <Button
                  variant="outline"
                  size="sm"
                  onClick={() => setPairModalOpen(true)}
                >
                  <QrCode data-icon="inline-start" />
                  配对新设备
                </Button>
              )}
            </div>
          </SettingsRow>
        )}

        {pendingDirect.data?.map((controller) => (
          <SettingsRow
            key={"pending:" + controller.id}
            title={controller.name}
            description="等待本机允许局域网接入"
          >
            <Button
              variant="ghost"
              size="sm"
              onClick={() =>
                mutation.mutate({
                  action: "discard_controller",
                  scope: directScope,
                  controllerId: controller.id,
                })
              }
            >
              拒绝
            </Button>
            <Button
              size="sm"
              onClick={() =>
                mutation.mutate({
                  action: "trust",
                  scope: directScope,
                  controllerId: controller.id,
                })
              }
            >
              允许接入
            </Button>
          </SettingsRow>
        ))}

        {unifiedDevices.map((d) => {
          const isSelf = d.id === ownDeviceId;
          const statusText = d.draining
            ? "暂停接单"
            : d.online
              ? "在线"
              : "离线";
          const showHubApprovalBadge =
            !isSelf &&
            d.viaHub &&
            effectivePolicy.requireApproval &&
            d.role !== "executor";

          return (
            <SettingsRow
              key={d.id}
              title={
                <span className="flex flex-wrap items-center gap-2">
                  <span className="flex size-7 shrink-0 items-center justify-center rounded-md border border-border bg-muted/60">
                    <DeviceIcon platform={d.platform} role={d.role} />
                  </span>
                  <span className="font-medium">{d.name}</span>
                  <span
                    className={`size-1.5 shrink-0 rounded-full ${
                      d.online ? "bg-emerald-500" : "bg-muted-foreground/40"
                    }`}
                    aria-hidden="true"
                  />
                  {isSelf && <Badge variant="secondary">本机</Badge>}
                  {isSelf &&
                    (effectivePolicy.lan && lanAddr ? (
                      <Badge variant="secondary">
                        <span className="size-1.5 rounded-full bg-emerald-500" />
                        局域网就绪
                      </Badge>
                    ) : (
                      <Badge variant="outline">局域网未开启</Badge>
                    ))}
                  {d.viaHub && <Badge variant="outline">Hub</Badge>}
                  {d.viaSSH ? (
                    <Badge variant="secondary">
                      <Terminal className="size-3" />
                      SSH 直连
                    </Badge>
                  ) : (
                    (d.viaDirectController || d.viaDirectPeer) && (
                      <Badge variant="secondary">
                        <Wifi className="size-3" />
                        局域网直连
                      </Badge>
                    )
                  )}
                  {d.accessLevel &&
                    d.accessLevel !== "none" &&
                    d.role !== "controller" && (
                      <Badge variant="outline">
                        {ACCESS_LABELS[d.accessLevel] ?? d.accessLevel}
                      </Badge>
                    )}
                  {showHubApprovalBadge && (
                    <Badge variant={d.hubTrusted ? "secondary" : "outline"}>
                      {d.hubTrusted ? "已允许接入" : "待允许接入"}
                    </Badge>
                  )}
                </span>
              }
              description={
                d.viaSSH
                  ? [
                      d.sshHost,
                      d.remoteOs && d.remoteArch
                        ? `${d.remoteOs}/${d.remoteArch}`
                        : d.platform,
                      d.remoteVersion ? `v${d.remoteVersion}` : "",
                      d.online && d.rttMs && d.rttMs > 0
                        ? `${statusText} · ${d.rttMs}ms`
                        : statusText,
                      !d.online && d.sshLastError ? d.sshLastError : "",
                    ]
                      .filter(Boolean)
                      .join(" · ")
                  : [
                      ROLE_LABELS[d.role] ?? d.role,
                      d.platform || "unknown",
                      isSelf && effectivePolicy.lan && lanAddr ? lanAddr : "",
                      !isSelf && d.online && d.route
                        ? `${
                            d.route === "lan"
                              ? "局域网"
                              : d.route === "hub"
                                ? "Hub"
                                : d.route === "relay"
                                  ? "盲中继"
                                  : d.route.toUpperCase()
                          }${d.rttMs && d.rttMs > 0 ? ` ${d.rttMs}ms` : ""}`
                        : "",
                      d.peerAddress,
                      statusText,
                    ]
                      .filter(Boolean)
                      .join(" · ")
              }
            >
              <div className="flex items-center gap-2">
                {isSelf && effectivePolicy.lan && lanAddr && lanAddrLink && (
                  <Button
                    variant="ghost"
                    size="sm"
                    onClick={() => setLanAddrModalOpen(true)}
                  >
                    <QrCode data-icon="inline-start" />
                    地址码
                  </Button>
                )}
                {(!isSelf || (d.viaHub && d.hubCanControl && d.hubOnline)) && (
                  <Button
                    variant="outline"
                    size="sm"
                    onClick={() => setEditingDevice(d)}
                  >
                    <SlidersHorizontal data-icon="inline-start" />
                    管理
                  </Button>
                )}
              </div>
            </SettingsRow>
          );
        })}

        {primaryHubBinding?.role === "executor" &&
          effectivePolicy.requireApproval && (
            <SettingsRow
              title="按 ID 允许控制端接入"
              description="仅执行节点不读取空间设备目录，可输入手机或电脑显示的设备 ID 授权接入。"
            >
              <div className="flex items-center gap-2">
                <Input
                  aria-label="控制端设备 ID"
                  placeholder="输入控制端设备 ID"
                  className="w-56 font-mono text-xs"
                  value={manualControllerId}
                  onChange={(e) => setManualControllerId(e.target.value)}
                />
                <Button
                  size="sm"
                  variant="outline"
                  disabled={
                    !manualControllerId.trim() ||
                    !primaryHubBinding.online ||
                    mutation.isPending
                  }
                  onClick={() =>
                    mutation.mutate(
                      {
                        action: "trust",
                        scope: hubScope,
                        controllerId: manualControllerId.trim(),
                      },
                      {
                        onSuccess: () => {
                          setManualControllerId("");
                          toast.success("已允许该设备接入");
                        },
                      },
                    )
                  }
                >
                  允许接入
                </Button>
              </div>
            </SettingsRow>
          )}
      </SettingsGroup>

      {/* 3. 远程设备可使用的本机权限（未配对前也可预先设定，自动同步到直连与个人 Hub） */}
      {hasExecutorRole && (
        <SettingsGroup title="远程设备可使用的本机权限">
          <SettingsRow
            title="权限档位"
            description={
              effectivePolicy.accessLevel === "admin"
                ? "允许对话、读写工作区文件、远程打开终端 Shell 及创建/编辑 Agent。"
                : effectivePolicy.accessLevel === "workspace"
                  ? "允许对话、上传附件、浏览与编辑已开放 Agent 的工作区文件和 Git 状态。"
                  : "仅允许与已开放 Agent 对话、审批操作和跨设备委派，不开放工作区文件。"
            }
          >
            <ToggleGroup
              type="single"
              variant="outline"
              spacing={0}
              value={effectivePolicy.accessLevel}
              onValueChange={(value) =>
                value &&
                mutation.mutate({
                  action: "access",
                  accessLevel: value,
                })
              }
              aria-label="本机权限档位"
            >
              <ToggleGroupItem value="chat">对话</ToggleGroupItem>
              <ToggleGroupItem value="workspace">工作区</ToggleGroupItem>
              <ToggleGroupItem value="admin">管理</ToggleGroupItem>
            </ToggleGroup>
          </SettingsRow>

          {effectivePolicy.accessLevel !== "chat" && (
            <SettingsRow
              title="工作区文件只读"
              description="开启后远程设备可浏览文件与 Diff，但禁止修改或上传文件。"
            >
              <Switch
                aria-label="工作区文件只读"
                checked={effectivePolicy.readOnlyFs}
                onCheckedChange={(readOnlyFs) =>
                  mutation.mutate({ action: "access", readOnlyFs })
                }
              />
            </SettingsRow>
          )}

          <SettingsRow
            title="允许跨设备委派"
            description="允许已配对的其他电脑将子任务委派给本机已开放的 Agent 执行。"
          >
            <Switch
              aria-label="允许跨设备委派"
              checked={effectivePolicy.allowDelegation}
              onCheckedChange={(enabled) =>
                mutation.mutate({ action: "allow_delegation", enabled })
              }
            />
          </SettingsRow>

          {effectivePolicy.accessLevel !== "chat" && (
            <SettingsRow
              title="远程屏幕共享（VNC 5900）"
              description={
                screenShare.data?.listening
                  ? `已检测到本机屏幕共享服务（127.0.0.1:5900${screenShare.data.banner ? ` · ${screenShare.data.banner}` : ""}）。开启后，具备工作区权限的远程设备可通过加密隧道查看或接管桌面。`
                  : screenShare.data?.os === "darwin"
                    ? "未检测到 127.0.0.1:5900 服务。请先在「系统设置 → 通用 → 共享 → 屏幕共享」中开启，再允许远程接入。"
                    : "未检测到 127.0.0.1:5900 的 VNC 服务。请先在本机启动 VNC 服务，再允许远程接入。"
              }
            >
              <Switch
                aria-label="远程屏幕共享"
                checked={!!screenShare.data?.enabled}
                disabled={screenShareMutation.isPending}
                onCheckedChange={(enabled) =>
                  screenShareMutation.mutate(enabled)
                }
              />
            </SettingsRow>
          )}

          {hubExecBindings.length > 0 && (
            <SettingsRow
              title="新设备接入需本机确认"
              description="开启后，通过 Hub 新加入的手机或电脑需在本机允许后才能访问；纯浏览器无法使用。"
            >
              <Switch
                aria-label="新设备接入需本机确认"
                checked={effectivePolicy.requireApproval}
                onCheckedChange={(requireApproval) =>
                  mutation.mutate({
                    action: "access",
                    scope: {
                      hubId: hubExecBindings[0].hubId,
                      spaceId: hubExecBindings[0].spaceId,
                    },
                    requireApproval,
                  })
                }
              />
            </SettingsRow>
          )}
        </SettingsGroup>
      )}

      {/* 4. 远程创建 Agent 允许目录 */}
      {hasExecutorRole && effectivePolicy.accessLevel === "admin" && (
        <SettingsGroup title="远程创建 Agent 的允许目录">
          {browseRoots.data?.map((r) => (
            <SettingsRow key={r.id} title={r.path}>
              <Button
                variant="ghost"
                size="sm"
                onClick={() =>
                  mutation.mutate({ action: "remove_browse_root", id: r.id })
                }
              >
                移除
              </Button>
            </SettingsRow>
          ))}
          <SettingsRow title="添加本机目录">
            <Input
              aria-label="允许目录"
              placeholder="/path/to/projects"
              value={browsePath}
              onChange={(e) => setBrowsePath(e.target.value)}
            />
            <Button
              size="sm"
              disabled={!browsePath.trim() || mutation.isPending}
              onClick={() =>
                mutation.mutate(
                  { action: "add_browse_root", path: browsePath.trim() },
                  { onSuccess: () => setBrowsePath("") },
                )
              }
            >
              添加
            </Button>
          </SettingsRow>
        </SettingsGroup>
      )}

      {/* 5. 本机 Agent 开放范围 */}
      {hasExecutorRole && (
        <AgentExposureGroup
          title="本机 Agent 开放范围"
          exposeAll={effectivePolicy.exposeAll}
          selectedIds={effectivePolicy.agents}
          agents={activeAgents}
          mutate={(v) => mutation.mutate(v)}
        />
      )}

      {/* 6. 连接与后台 */}
      {(hasExecutorRole || loginSupported) && (
        <SettingsGroup title="连接与后台">
          {hasExecutorRole && (
            <SettingsRow
              title="局域网直连"
              description={
                lanError ||
                (effectivePolicy.lan && lanAddr
                  ? `已启用局域网直连服务（${lanAddr}），同网设备低延迟直连并在离线时保持可用。`
                  : "开启后本机在局域网提供 TLS 1.3 端到端加密直连服务。")
              }
            >
              <div className="flex items-center gap-2">
                {effectivePolicy.lan && lanAddr && lanAddrLink && (
                  <Button
                    variant="ghost"
                    size="sm"
                    onClick={() => setLanAddrModalOpen(true)}
                  >
                    <QrCode data-icon="inline-start" />
                    地址码
                  </Button>
                )}
                <Switch
                  aria-label="局域网直连"
                  checked={effectivePolicy.lan}
                  onCheckedChange={(enabled) =>
                    mutation.mutate({ action: "lan", enabled })
                  }
                />
              </div>
            </SettingsRow>
          )}
          {loginSupported && (
            <SettingsRow
              title="登录时后台保持在线"
              description="开机登录后自动启动本地 Host，便于手机与远端设备随时连接。"
            >
              <Switch
                aria-label="登录时后台保持在线"
                checked={loginEnabled}
                onCheckedChange={(enabled) =>
                  mutation.mutate({ action: "login", enabled })
                }
              />
            </SettingsRow>
          )}
        </SettingsGroup>
      )}

      {hubBindings.length > 0 && (
        <div className="flex justify-start">
          <Button variant="ghost" size="sm" onClick={() => setAddingHub(true)}>
            <Plus data-icon="inline-start" />
            接入其他 Hub 空间
          </Button>
        </div>
      )}

      {/* Lightweight Local LAN Address QR Dialog (Reconnect existing paired devices without re-pairing) */}
      <Dialog open={lanAddrModalOpen} onOpenChange={setLanAddrModalOpen}>
        <DialogContent className="sm:max-w-sm">
          <DialogHeader>
            <DialogTitle>本机局域网直连地址</DialogTitle>
            <DialogDescription>
              已配对设备换网重连时，在对应设备里扫码或输入地址即可恢复直连，无需重新配对。
            </DialogDescription>
          </DialogHeader>
          {lanAddr && lanAddrLink ? (
            <div className="flex flex-col items-center gap-4 py-1">
              <div className="rounded-xl border border-border bg-white p-3.5 shadow-xs">
                <QRCodeSVG value={lanAddrLink} size={176} marginSize={1} />
              </div>
              <div className="flex w-full flex-col gap-1.5">
                {lanAddrs.map((addr, idx) => (
                  <div
                    key={addr}
                    className="flex items-center justify-between gap-2 rounded-lg border border-border bg-muted/40 px-3 py-2"
                  >
                    <code className="truncate font-mono text-xs text-foreground tabular-nums">
                      {addr}
                    </code>
                    <Button
                      variant="ghost"
                      size="sm"
                      onClick={() =>
                        void copyText(
                          addr,
                          idx === 0 ? "已复制局域网直连地址" : "已复制备选地址",
                        )
                      }
                    >
                      <Copy data-icon="inline-start" />
                      复制
                    </Button>
                  </div>
                ))}
              </div>
              <p className="text-center text-xs text-muted-foreground">
                地址码不含配对密钥、不会过期，仅用于更新已配对设备的连接地址。
              </p>
            </div>
          ) : (
            <p className="py-4 text-center text-xs text-muted-foreground">
              当前未检测到可用的局域网地址，请确认已开启局域网直连并连接网络。
            </p>
          )}
        </DialogContent>
      </Dialog>

      {/* Pair Device Modal: Issue Ticket OR Connect to Another Device / Hub */}
      <PairDeviceModal
        open={pairModalOpen}
        onOpenChange={setPairModalOpen}
        hubBinding={primaryHubBinding}
        directTrustedCount={
          (directTrusted.data?.length ?? 0) + (pairedPeers.data?.length ?? 0)
        }
        onPair={async (pair) => {
          await pairTarget(pair);
          toast.success("配对成功");
          setPairModalOpen(false);
        }}
        onOpenSSH={() => {
          setPairModalOpen(false);
          setSshModalOpen(true);
        }}
        onRefreshStatus={() =>
          void qc.invalidateQueries({ queryKey: ["remote"] })
        }
      />

      {/* SSH Host / Devbox Deploy & Connect Dialog */}
      <SSHHostConnectDialog
        open={sshModalOpen}
        onOpenChange={setSshModalOpen}
      />

      {/* Manage Paired Device Dialog */}
      {editingDevice && (
        <DeviceManageDialog
          device={editingDevice}
          isSelf={editingDevice.id === ownDeviceId}
          requireApproval={effectivePolicy.requireApproval}
          directScope={directScope}
          onClose={() => setEditingDevice(undefined)}
          onMutate={(input, onDone) =>
            mutation.mutate(input, onDone ? { onSuccess: onDone } : undefined)
          }
          onControl={async (path, method, body) => {
            if (!editingDevice.hubScope) return;
            await api("/remote", {
              action: "control",
              scope: editingDevice.hubScope,
              method,
              path,
              body,
            });
            void qc.invalidateQueries({ queryKey: ["remote"] });
          }}
        />
      )}

      {/* Unpair Hub Confirmation Dialog */}
      <Dialog
        open={!!unpairHubTarget}
        onOpenChange={(open) => {
          if (!open) setUnpairHubTarget(undefined);
        }}
      >
        <DialogContent className="sm:max-w-md">
          <DialogHeader>
            <DialogTitle>断开 Hub 配对</DialogTitle>
            <DialogDescription>
              确认解除本机与{" "}
              <span className="font-mono text-foreground">
                {unpairHubTarget?.origin}
              </span>{" "}
              的配对？本机对话与数据会完整保留，仅停止与该 Hub 同步。
            </DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button
              variant="outline"
              onClick={() => setUnpairHubTarget(undefined)}
            >
              取消
            </Button>
            <Button
              variant="destructive"
              disabled={mutation.isPending}
              onClick={() => {
                if (!unpairHubTarget) return;
                const scope = {
                  hubId: unpairHubTarget.hubId,
                  spaceId: unpairHubTarget.spaceId,
                };
                mutation.mutate(
                  { action: "unpair", scope },
                  {
                    onSuccess: () => {
                      setUnpairHubTarget(undefined);
                      toast.success("已断开 Hub 配对");
                    },
                  },
                );
              }}
            >
              确认断开
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {/* Add Another Hub Modal */}
      <Dialog open={addingHub} onOpenChange={setAddingHub}>
        <DialogContent className="sm:max-w-lg">
          <DialogHeader>
            <DialogTitle>接入其他 Hub 空间</DialogTitle>
            <DialogDescription>
              粘贴另一处 Lever Hub 空间生成的配对链接或输入配对码。
            </DialogDescription>
          </DialogHeader>
          <PairHubForm
            inline
            submitLabel="连接并配对"
            onPair={async (pair) => {
              await pairTarget(pair);
              toast.success("已连接到新空间");
              setAddingHub(false);
            }}
          />
        </DialogContent>
      </Dialog>
    </div>
  );
}

function AgentExposureGroup({
  title,
  exposeAll,
  selectedIds,
  agents,
  mutate,
}: {
  title: string;
  exposeAll: boolean;
  selectedIds: string[];
  agents: Agent[];
  mutate: (input: unknown) => void;
}) {
  const exposedAgents = agents.filter((a) => !a.localOnly);
  const hiddenAgents = agents.filter((a) => a.localOnly);

  return (
    <SettingsGroup title={title}>
      <SettingsRow
        title="默认开放策略"
        description={
          exposeAll
            ? "当前及今后新建的所有未归档 Agent 均自动向已配对设备开放。"
            : "仅下方开启开关的 Agent 向已配对设备开放。"
        }
      >
        <ToggleGroup
          type="single"
          variant="outline"
          spacing={0}
          aria-label="Agent 开放策略"
          value={exposeAll ? "all" : "selected"}
          onValueChange={(value) => {
            if (!value) return;
            const enabled = value === "all";
            if (enabled === exposeAll) return;
            mutate({ action: "expose_all", enabled });
          }}
        >
          <ToggleGroupItem value="all">全部 Agent（含新增）</ToggleGroupItem>
          <ToggleGroupItem value="selected">仅选定 Agent</ToggleGroupItem>
        </ToggleGroup>
      </SettingsRow>

      {exposeAll ? (
        <>
          <div className="flex flex-col gap-2 px-4 py-3">
            <div className="flex flex-wrap items-center gap-2">
              {exposedAgents.length === 0 ? (
                <span className="text-xs text-muted-foreground">
                  当前暂无活跃 Agent，新建后将自动开放。
                </span>
              ) : (
                exposedAgents.map((a) => (
                  <span
                    key={a.id}
                    className="inline-flex items-center gap-1.5 rounded-md border border-border bg-background px-2 py-1 text-xs"
                  >
                    <AgentAvatar agent={a} size="xs" />
                    <span className="max-w-36 truncate">{a.name}</span>
                  </span>
                ))
              )}
            </div>
            <p className="text-xs text-muted-foreground">
              共 {exposedAgents.length} 个未归档 Agent 已开放。
            </p>
          </div>
          {hiddenAgents.map((a) => (
            <SettingsRow
              key={a.id}
              title={
                <span className="flex min-w-0 items-center gap-2.5">
                  <AgentAvatar agent={a} size="sm" />
                  <span className="truncate">{a.name}</span>
                </span>
              }
              description="当前已排除开放，开启后恢复对已配对设备可见"
            >
              <Switch
                aria-label={"开放 " + a.name}
                checked={false}
                onCheckedChange={(enabled) =>
                  enabled &&
                  mutate({
                    action: "local_only",
                    operation: "agent",
                    id: a.id,
                    enabled: false,
                  })
                }
              />
            </SettingsRow>
          ))}
        </>
      ) : agents.length === 0 ? (
        <div className="px-4 py-3 text-xs text-muted-foreground">
          暂无可开放的 Agent。
        </div>
      ) : (
        agents.map((a) => (
          <SettingsRow
            key={a.id}
            title={
              <span className="flex min-w-0 items-center gap-2.5">
                <AgentAvatar agent={a} size="sm" />
                <span className="truncate">{a.name}</span>
              </span>
            }
            description={a.profile.provider || "向已配对设备开放"}
          >
            <Switch
              aria-label={"开放 " + a.name}
              checked={!a.localOnly && selectedIds.includes(a.id)}
              onCheckedChange={(v) =>
                mutate({
                  action: v ? "expose" : "hide",
                  agentId: a.id,
                })
              }
            />
          </SettingsRow>
        ))
      )}
    </SettingsGroup>
  );
}

function PairHubForm({
  inline,
  submitLabel = "连接 Hub",
  onPair,
}: {
  inline?: boolean;
  submitLabel?: string;
  onPair: (pair: PairTarget) => Promise<void>;
}) {
  const [link, setLink] = useState("");
  const [origin, setOrigin] = useState("");
  const [role, setRole] = useState("workstation");
  const [error, setError] = useState("");
  const [pending, setPending] = useState(false);

  const trimmed = link.trim();
  const isLink = trimmed.includes("://");
  const detectedHub = useMemo(() => {
    if (!isLink) return "";
    try {
      const u = new URL(trimmed);
      if (u.protocol === "leverdevice:" && u.hostname === "pair") {
        return u.searchParams.get("hub") ?? "";
      }
    } catch {
      /* ignore partial input */
    }
    return "";
  }, [isLink, trimmed]);

  const form = (
    <form
      className="flex flex-col gap-3"
      onSubmit={async (e) => {
        e.preventDefault();
        setError("");
        const parsed = parsePairingInput(link, origin);
        if (!parsed.ok) {
          setError(parsed.error);
          return;
        }
        setPending(true);
        try {
          await onPair({
            hub: parsed.hub,
            code: parsed.code,
            role,
            link: parsed.link,
          });
          setLink("");
          setOrigin("");
        } catch (err) {
          setError(err instanceof Error ? err.message : String(err));
        } finally {
          setPending(false);
        }
      }}
    >
      <div className="flex flex-col gap-2">
        <div className="flex items-center gap-2">
          <Input
            aria-label="配对链接或短码"
            placeholder="粘贴设备或 Hub 配对链接，或输入 Hub 短码"
            autoComplete="off"
            className="flex-1 font-mono text-xs"
            value={link}
            onChange={(e) => {
              setLink(e.target.value);
              if (error) setError("");
            }}
          />
          <Button type="submit" disabled={pending}>
            {pending ? "连接中…" : submitLabel}
          </Button>
        </div>

        {detectedHub ? (
          <p className="flex items-center gap-1.5 text-xs text-muted-foreground">
            <Link2 className="size-3.5" />
            已识别 Hub 地址：
            <span className="font-mono text-foreground">{detectedHub}</span>
          </p>
        ) : (
          !isLink &&
          trimmed.length > 0 && (
            <Input
              aria-label="Hub 地址"
              placeholder="Hub 地址，例如 https://hub.example.com"
              type="url"
              value={origin}
              onChange={(e) => {
                setOrigin(e.target.value);
                if (error) setError("");
              }}
            />
          )
        )}
      </div>

      <div className="flex flex-wrap items-center justify-between gap-2">
        <span className="text-xs text-muted-foreground">本机角色</span>
        <ToggleGroup
          type="single"
          variant="outline"
          spacing={0}
          size="sm"
          value={role}
          aria-label="本机角色"
          onValueChange={(v) => {
            if (v) setRole(v);
          }}
        >
          <ToggleGroupItem value="workstation">工作机（推荐）</ToggleGroupItem>
          <ToggleGroupItem value="executor">仅执行</ToggleGroupItem>
          <ToggleGroupItem value="controller">仅控制</ToggleGroupItem>
        </ToggleGroup>
      </div>

      {error && (
        <p role="alert" className="text-xs text-destructive">
          {error}
        </p>
      )}
    </form>
  );

  if (inline) return form;
  return (
    <SettingsGroup title="Lever Hub 连接">
      <div className="p-4">{form}</div>
    </SettingsGroup>
  );
}

function DirectPeerJoinForm({
  onPair,
}: {
  onPair: (target: PairTarget) => Promise<void>;
}) {
  const [address, setAddress] = useState("");
  const [code, setCode] = useState("");
  const [pending, setPending] = useState(false);
  const [error, setError] = useState("");

  const discover = useMutation({
    mutationFn: () => api<PeerHint[]>("/remote", { action: "discover_peers" }),
  });

  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    setError("");
    const addr = address.trim();
    const rawCode = code.trim();
    if (!addr || !rawCode) {
      setError("请输入目标电脑地址与配对码（形如 ABCDE-123456）");
      return;
    }
    setPending(true);
    try {
      const link = `leverdevice://pair?addr=${encodeURIComponent(addr)}&code=${encodeURIComponent(rawCode)}&feature=reciprocal_v1`;
      await onPair({
        hub: "",
        code: "",
        role: "workstation",
        link,
      });
      setAddress("");
      setCode("");
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setPending(false);
    }
  };

  return (
    <form className="flex flex-col gap-3" onSubmit={submit}>
      <div className="flex items-center justify-between gap-2">
        <span className="text-xs font-medium text-muted-foreground">
          局域网与 VPN 地址直连（公钥标签防篡改校验）
        </span>
        <Button
          type="button"
          variant="outline"
          size="xs"
          disabled={discover.isPending}
          onClick={() => discover.mutate()}
        >
          <Radar data-icon="inline-start" />
          {discover.isPending ? "扫描中…" : "扫描局域网电脑"}
        </Button>
      </div>

      {discover.data && discover.data.length === 0 && (
        <p className="text-xs text-muted-foreground">
          当前网段未广播其他电脑，可直接输入目标电脑显示的 IP:Port 或 Tailscale
          地址。
        </p>
      )}

      {(discover.data?.length ?? 0) > 0 && (
        <div className="flex flex-col gap-1.5 rounded-lg border border-border bg-muted/30 p-2">
          {discover.data!.map((peer) => (
            <button
              type="button"
              key={peer.id}
              onClick={() => {
                setAddress(peer.address);
                setError("");
              }}
              className="flex items-center justify-between gap-2 rounded-md px-2.5 py-1.5 text-left text-xs hover:bg-muted"
            >
              <span className="flex min-w-0 items-center gap-2">
                <DeviceIcon platform={peer.platform} role="workstation" />
                <span className="truncate font-medium">
                  {peer.name || peer.id.slice(0, 8)}
                </span>
              </span>
              <code className="shrink-0 font-mono text-[11px] text-muted-foreground">
                {peer.address}
              </code>
            </button>
          ))}
        </div>
      )}

      <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
        <Input
          aria-label="目标电脑地址"
          placeholder="地址，如 192.0.2.10:54321"
          className="font-mono text-xs"
          value={address}
          onChange={(e) => {
            setAddress(e.target.value);
            if (error) setError("");
          }}
        />
        <Input
          aria-label="配对码"
          placeholder="配对码，如 ABCDE-123456"
          className="font-mono text-xs uppercase"
          value={code}
          onChange={(e) => {
            setCode(e.target.value);
            if (error) setError("");
          }}
        />
      </div>

      <Button
        type="submit"
        variant="outline"
        disabled={pending || !address.trim() || !code.trim()}
      >
        {pending ? "验证公钥并配对中…" : "验证并双向配对电脑"}
      </Button>

      {(error || discover.error) && (
        <p role="alert" className="text-xs text-destructive">
          {error || String(discover.error)}
        </p>
      )}
    </form>
  );
}

function PairDeviceModal({
  open,
  onOpenChange,
  hubBinding,
  directTrustedCount,
  onPair,
  onOpenSSH,
  onRefreshStatus,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  hubBinding?: Binding;
  directTrustedCount: number;
  onPair: (pair: PairTarget) => Promise<void>;
  onOpenSSH: () => void;
  onRefreshStatus: () => void;
}) {
  const qc = useQueryClient();
  const canIssueHub =
    !!hubBinding && hubBinding.role !== "executor" && hubBinding.online;

  const [tab, setTab] = useState<"issue" | "join">("issue");
  const [channel, setChannel] = useState<"lan" | "hub">(
    canIssueHub ? "hub" : "lan",
  );
  const [hubMode, setHubMode] = useState<"mobile" | "desktop" | "cli">(
    "mobile",
  );
  const [lanTicket, setLanTicket] = useState<LANTicketResult>();
  const [hubTicket, setHubTicket] = useState<{
    code: string;
    expires: number;
    tlsPin?: string;
  }>();
  const [loading, setLoading] = useState(false);
  const [err, setErr] = useState("");
  const [copiedKey, setCopiedKey] = useState("");
  const nowSec = useNowSeconds(open && tab === "issue");

  const hubDevices = useQuery({
    queryKey: ["remote", "devices", hubBinding?.hubId, hubBinding?.spaceId],
    enabled: open && tab === "issue" && channel === "hub" && canIssueHub,
    queryFn: () =>
      api<Device[]>("/remote", {
        action: "devices",
        scope: { hubId: hubBinding!.hubId, spaceId: hubBinding!.spaceId },
      }),
    refetchInterval:
      open && tab === "issue" && channel === "hub" && canIssueHub
        ? 2500
        : false,
  });

  const initialDirectCount = useRef<number | undefined>(undefined);
  const initialHubCount = useRef<number | undefined>(undefined);

  const hubRole: Role =
    hubMode === "mobile"
      ? "controller"
      : hubMode === "desktop"
        ? "workstation"
        : "executor";

  const generateLAN = async () => {
    setLoading(true);
    setErr("");
    setLanTicket(undefined);
    try {
      const next = await api<LANTicketResult>("/remote", {
        action: "lan_ticket",
      });
      setLanTicket(next);
      void qc.invalidateQueries({ queryKey: ["remote"] });
    } catch (e) {
      setErr(e instanceof Error ? e.message : String(e));
    } finally {
      setLoading(false);
    }
  };

  const generateHub = async (targetRole: Role) => {
    if (!hubBinding || !canIssueHub) return;
    setLoading(true);
    setErr("");
    setHubTicket(undefined);
    try {
      const next = await api<{
        code: string;
        expires: number;
        tlsPin?: string;
      }>("/remote", {
        action: "control",
        scope: { hubId: hubBinding.hubId, spaceId: hubBinding.spaceId },
        method: "POST",
        path: `/api/spaces/${hubBinding.spaceId}/tickets`,
        body: { role: targetRole },
      });
      setHubTicket(next);
    } catch (e) {
      setErr(e instanceof Error ? e.message : String(e));
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    if (!open) {
      initialDirectCount.current = undefined;
      initialHubCount.current = undefined;
      setLanTicket(undefined);
      setHubTicket(undefined);
      setErr("");
      setTab("issue");
      return;
    }
    setChannel(canIssueHub ? "hub" : "lan");
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open]);

  useEffect(() => {
    if (!open || tab !== "issue") return;
    if (channel === "lan") {
      void generateLAN();
    } else if (canIssueHub) {
      void generateHub(hubRole);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [
    open,
    tab,
    channel,
    canIssueHub,
    hubRole,
    hubBinding?.hubId,
    hubBinding?.spaceId,
  ]);

  useEffect(() => {
    if (!open || tab !== "issue" || channel !== "lan") return;
    if (initialDirectCount.current === undefined) {
      initialDirectCount.current = directTrustedCount;
      return;
    }
    if (directTrustedCount > initialDirectCount.current) {
      toast.success("新设备已完成局域网直连配对");
      initialDirectCount.current = directTrustedCount;
    }
  }, [open, tab, channel, directTrustedCount]);

  const hubDevCount = hubDevices.data?.length ?? 0;
  useEffect(() => {
    if (
      !open ||
      tab !== "issue" ||
      channel !== "hub" ||
      !canIssueHub ||
      !hubDevices.data
    )
      return;
    if (initialHubCount.current === undefined) {
      initialHubCount.current = hubDevCount;
      return;
    }
    if (hubDevCount > initialHubCount.current) {
      toast.success("检测到新设备已完成配对");
      initialHubCount.current = hubDevCount;
    }
  }, [open, tab, channel, canIssueHub, hubDevices.data, hubDevCount]);

  const hubPin = hubTicket?.tlsPin || hubBinding?.tlsPin;
  const hubLink =
    hubTicket && hubBinding
      ? deviceLink(hubBinding.origin, hubTicket.code, hubPin)
      : "";
  const cliCommand = hubBinding
    ? `lever remote pair --hub ${hubBinding.origin}${hubPin ? ` --tls-pin ${hubPin}` : ""} --code-stdin --no-control --access admin --expose-all`
    : "";

  const lanExpired = !!lanTicket && lanTicket.expires <= nowSec;
  const hubExpired = !!hubTicket && hubTicket.expires <= nowSec;

  const copy = async (text: string, key: string) => {
    try {
      await copyTextToClipboard(text);
      setCopiedKey(key);
      toast.success("已复制到剪贴板");
      setTimeout(() => setCopiedKey(""), 1800);
    } catch {
      toast.error("复制失败");
    }
  };

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>配对设备</DialogTitle>
          <DialogDescription>
            展示本机配对码供手机或其他电脑连接，或输入目标设备信息主动建立连接。
          </DialogDescription>
        </DialogHeader>

        <ToggleGroup
          type="single"
          variant="outline"
          spacing={0}
          className="w-full"
          value={tab}
          onValueChange={(v) => {
            if (v === "issue" || v === "join") {
              setErr("");
              setTab(v);
            }
          }}
        >
          <ToggleGroupItem value="issue" className="flex-1">
            展示本机配对码
          </ToggleGroupItem>
          <ToggleGroupItem value="join" className="flex-1">
            连接其他设备或 Hub
          </ToggleGroupItem>
        </ToggleGroup>

        {tab === "join" ? (
          <div className="flex flex-col gap-4 py-1">
            <div className="flex items-center justify-between gap-3 rounded-xl border border-border bg-muted/30 px-3.5 py-2.5">
              <div className="min-w-0">
                <div className="flex items-center gap-1.5 text-[13px] font-medium">
                  <Terminal className="size-3.5 text-muted-foreground" />
                  连接 SSH 主机 / Devbox
                </div>
                <p className="mt-0.5 text-xs text-muted-foreground">
                  免开端口、免 Hub，一键部署远端 Lever 并通过 SSH 加密隧道接入。
                </p>
              </div>
              <Button variant="outline" size="sm" onClick={onOpenSSH}>
                立即连接
              </Button>
            </div>
            <PairHubForm
              inline
              submitLabel="连接并配对"
              onPair={onPair}
            />
            <div className="border-t border-border pt-3">
              <DirectPeerJoinForm onPair={onPair} />
            </div>
          </div>
        ) : (
          <>
            <ToggleGroup
              type="single"
              variant="outline"
              spacing={0}
              className="w-full"
              value={channel}
              onValueChange={(v) => {
                if (v === "lan" || v === "hub") {
                  setErr("");
                  setChannel(v);
                }
              }}
            >
              <ToggleGroupItem value="lan" className="flex-1">
                <Wifi data-icon="inline-start" />
                局域网直连（免 Hub）
              </ToggleGroupItem>
              <ToggleGroupItem value="hub" className="flex-1">
                <Globe data-icon="inline-start" />经 Hub 配对
              </ToggleGroupItem>
            </ToggleGroup>

            {channel === "lan" ? (
              <div className="flex flex-col items-center gap-4 py-1">
                {err && (
                  <p role="alert" className="w-full text-xs text-destructive">
                    {err}
                  </p>
                )}
                {loading && !lanTicket ? (
                  <div className="flex h-48 items-center justify-center text-xs text-muted-foreground">
                    正在启动局域网加密服务并生成配对码…
                  </div>
                ) : (
                  lanTicket && (
                    <>
                      <div
                        className={`rounded-xl border border-border bg-white p-3.5 shadow-xs ${
                          lanExpired ? "opacity-40" : ""
                        }`}
                      >
                        <QRCodeSVG
                          value={lanTicket.link}
                          size={176}
                          marginSize={1}
                        />
                      </div>
                      <div className="flex flex-col items-center gap-1 text-center">
                        <div className="flex items-center gap-2">
                          <span className="font-mono text-base font-semibold tracking-wider tabular-nums">
                            {lanTicket.code}
                          </span>
                          <Badge
                            variant={lanExpired ? "destructive" : "outline"}
                            className="tabular-nums"
                          >
                            {lanExpired
                              ? "已过期，请刷新"
                              : `${new Date(
                                  lanTicket.expires * 1000,
                                ).toLocaleTimeString()} 失效`}
                          </Badge>
                        </div>
                        <p className="text-xs text-muted-foreground">
                          手机或另一台电脑可扫码，或输入地址{" "}
                          <code className="font-mono text-foreground">
                            {lanTicket.lan}
                          </code>{" "}
                          与上方配对码直连
                        </p>
                      </div>
                      <div className="flex w-full items-center gap-2">
                        <Button
                          className="flex-1"
                          disabled={lanExpired}
                          onClick={() => void copy(lanTicket.link, "lan-link")}
                        >
                          {copiedKey === "lan-link" ? (
                            <Check data-icon="inline-start" />
                          ) : (
                            <Copy data-icon="inline-start" />
                          )}
                          复制直连链接
                        </Button>
                        <Button
                          variant="outline"
                          disabled={loading}
                          onClick={() => void generateLAN()}
                        >
                          <RefreshCw data-icon="inline-start" />
                          刷新
                        </Button>
                      </div>
                    </>
                  )
                )}
              </div>
            ) : !hubBinding ? (
              <div className="flex flex-col gap-3.5 py-1">
                <div className="rounded-xl border border-border bg-muted/35 p-3 text-xs leading-relaxed text-muted-foreground">
                  本机尚未接入 Lever Hub。同网连接请切回左侧「局域网直连」；如需跨网远程访问，请先接入
                  Hub：
                </div>
                <PairHubForm inline submitLabel="连接 Hub" onPair={onPair} />
              </div>
            ) : hubBinding.role === "executor" ? (
              <div className="flex flex-col gap-3 py-1 text-xs leading-relaxed text-muted-foreground">
                <div className="rounded-xl border border-border bg-muted/35 p-3">
                  本机以 <strong className="text-foreground">仅执行</strong>{" "}
                  角色连接{" "}
                  <code className="font-mono text-foreground">
                    {hubBinding.origin}
                  </code>
                  ，请前往 Hub 网页签发新设备配对码，或切换左侧「局域网直连」。
                </div>
                <div className="flex items-center gap-2">
                  <Button
                    variant="outline"
                    className="flex-1"
                    onClick={() => void copy(hubBinding.origin, "hub-origin")}
                  >
                    <Copy data-icon="inline-start" />
                    复制 Hub 地址
                  </Button>
                  <Button onClick={() => setChannel("lan")}>
                    改用局域网直连
                  </Button>
                </div>
              </div>
            ) : !hubBinding.online ? (
              <div className="flex flex-col gap-3 py-1 text-xs leading-relaxed text-muted-foreground">
                <div className="rounded-xl border border-border bg-muted/35 p-3">
                  当前与{" "}
                  <code className="font-mono text-foreground">
                    {hubBinding.origin}
                  </code>{" "}
                  离线
                  {hubBinding.error ? `（${hubBinding.error}）` : ""}
                  。可先切回「局域网直连」扫码，或恢复网络后重试。
                </div>
                <div className="flex justify-end gap-2">
                  <Button variant="outline" onClick={onRefreshStatus}>
                    <RefreshCw data-icon="inline-start" />
                    刷新状态
                  </Button>
                  <Button onClick={() => setChannel("lan")}>
                    改用局域网直连
                  </Button>
                </div>
              </div>
            ) : (
              <>
                <ToggleGroup
                  type="single"
                  variant="outline"
                  spacing={0}
                  className="w-full"
                  value={hubMode}
                  onValueChange={(v) => {
                    if (v === "mobile" || v === "desktop" || v === "cli")
                      setHubMode(v);
                  }}
                >
                  <ToggleGroupItem value="mobile" className="flex-1">
                    <Smartphone data-icon="inline-start" />
                    手机 App
                  </ToggleGroupItem>
                  <ToggleGroupItem value="desktop" className="flex-1">
                    <Laptop data-icon="inline-start" />
                    另一台电脑
                  </ToggleGroupItem>
                  <ToggleGroupItem value="cli" className="flex-1">
                    <Terminal data-icon="inline-start" />
                    服务器 CLI
                  </ToggleGroupItem>
                </ToggleGroup>

                {err && (
                  <p role="alert" className="text-xs text-destructive">
                    {err}
                  </p>
                )}

                {loading && !hubTicket ? (
                  <div className="flex h-48 items-center justify-center text-xs text-muted-foreground">
                    正在生成 Hub 配对码…
                  </div>
                ) : (
                  hubTicket && (
                    <div className="flex flex-col items-center gap-4 py-1">
                      {hubMode !== "cli" && (
                        <div
                          className={`rounded-xl border border-border bg-white p-3.5 shadow-xs ${
                            hubExpired ? "opacity-40" : ""
                          }`}
                        >
                          <QRCodeSVG value={hubLink} size={172} marginSize={1} />
                        </div>
                      )}

                      <div className="flex w-full flex-col items-center gap-1 text-center">
                        <div className="flex items-center gap-2">
                          <span className="font-mono text-base font-semibold tracking-wider tabular-nums">
                            {hubTicket.code}
                          </span>
                          <Badge
                            variant={hubExpired ? "destructive" : "outline"}
                            className="tabular-nums"
                          >
                            {hubExpired
                              ? "已过期，请刷新"
                              : `${new Date(
                                  hubTicket.expires * 1000,
                                ).toLocaleTimeString()} 失效`}
                          </Badge>
                        </div>
                        {hubMode === "cli" ? (
                          <div className="mt-2 flex w-full flex-col gap-1.5 text-left">
                            <p className="text-xs text-muted-foreground">
                              在目标服务器上执行以下命令，按提示粘贴上方一次性配对码（避免配对码留在终端历史）：
                            </p>
                            <pre className="overflow-x-auto rounded-lg border border-border bg-muted/60 p-3 font-mono text-xs leading-relaxed">
                              {cliCommand}
                            </pre>
                          </div>
                        ) : (
                          <p className="text-xs text-muted-foreground">
                            {hubMode === "mobile"
                              ? "在手机 Lever 中扫码或输入 Hub 地址与配对码即可接入"
                              : "在另一台电脑「设置 → 远程与设备」中粘贴配对链接即可接入"}
                          </p>
                        )}
                      </div>

                      <div className="flex w-full flex-wrap items-center gap-2">
                        <Button
                          className="flex-1"
                          disabled={hubExpired}
                          onClick={() =>
                            void copy(
                              hubMode === "cli" ? cliCommand : hubLink,
                              "hub-main",
                            )
                          }
                        >
                          {copiedKey === "hub-main" ? (
                            <Check data-icon="inline-start" />
                          ) : hubMode === "cli" ? (
                            <Terminal data-icon="inline-start" />
                          ) : (
                            <Copy data-icon="inline-start" />
                          )}
                          {hubMode === "cli" ? "复制命令" : "复制配对链接"}
                        </Button>
                        {hubMode === "cli" && (
                          <Button
                            variant="outline"
                            disabled={hubExpired}
                            onClick={() =>
                              void copy(hubTicket.code, "hub-code")
                            }
                          >
                            {copiedKey === "hub-code" ? (
                              <Check data-icon="inline-start" />
                            ) : (
                              <Copy data-icon="inline-start" />
                            )}
                            复制配对码
                          </Button>
                        )}
                        <Button
                          variant="outline"
                          disabled={loading}
                          onClick={() => void generateHub(hubRole)}
                        >
                          <RefreshCw data-icon="inline-start" />
                          刷新
                        </Button>
                      </div>
                    </div>
                  )
                )}
              </>
            )}
          </>
        )}
      </DialogContent>
    </Dialog>
  );
}

function DeviceManageDialog({
  device,
  isSelf,
  requireApproval,
  directScope,
  onClose,
  onMutate,
  onControl,
}: {
  device: UnifiedDevice;
  isSelf: boolean;
  requireApproval: boolean;
  directScope?: SharedScope;
  onClose: () => void;
  onMutate: (input: unknown, onDone?: () => void) => void;
  onControl: (path: string, method?: string, body?: unknown) => Promise<void>;
}) {
  const [nameDraft, setNameDraft] = useState(device.name);
  const [savingName, setSavingName] = useState(false);
  const [drainingBusy, setDrainingBusy] = useState(false);
  const [confirmRemove, setConfirmRemove] = useState(false);
  const [removing, setRemoving] = useState(false);

  const canRenameHub =
    device.viaHub && device.hubCanControl && device.hubOnline && !device.revoked;
  const canRenameDirect =
    !device.viaHub && device.viaDirectController && !isSelf && !!directScope;

  const canToggleHubApproval =
    !isSelf &&
    device.viaHub &&
    device.hubCanExecute &&
    requireApproval &&
    device.role !== "executor" &&
    !!device.hubScope;

  const canToggleDraining =
    device.viaHub &&
    device.hubCanControl &&
    device.hubOnline &&
    device.role !== "controller" &&
    !device.revoked;

  const canRemove =
    !isSelf &&
    ((device.viaHub && device.hubCanControl && device.hubOnline) ||
      device.viaDirectPeer ||
      device.viaDirectController);

  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
    >
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2">
            <DeviceIcon platform={device.platform} role={device.role} />
            <span>{device.name}</span>
            {isSelf && <Badge variant="secondary">本机</Badge>}
            {device.viaHub && <Badge variant="outline">Hub</Badge>}
            {device.viaSSH ? (
              <Badge variant="secondary">SSH 直连</Badge>
            ) : (
              (device.viaDirectController || device.viaDirectPeer) && (
                <Badge variant="secondary">局域网直连</Badge>
              )
            )}
          </DialogTitle>
          <DialogDescription>
            {[
              ROLE_LABELS[device.role] ?? device.role,
              device.viaSSH && device.remoteOs && device.remoteArch
                ? `${device.remoteOs}/${device.remoteArch}`
                : device.platform,
              device.viaSSH ? device.sshHost : device.peerAddress,
              device.draining ? "暂停接单" : device.online ? "在线" : "离线",
            ]
              .filter(Boolean)
              .join(" · ")}
          </DialogDescription>
        </DialogHeader>

        <div className="flex flex-col gap-4 py-1">
          {device.viaSSH && (
            <SSHDeviceControls
              nodeId={device.id}
              sshHost={device.sshHost}
              remoteOs={device.remoteOs}
              remoteArch={device.remoteArch}
              remoteVersion={device.remoteVersion}
              online={device.online}
              rttMs={device.rttMs}
              lastError={device.sshLastError}
              canAdmin={device.accessLevel === "admin" || !device.accessLevel}
              onUpdated={() => {
                /* query invalidation handled inside SSHDeviceControls */
              }}
            />
          )}
          {(canRenameHub || canRenameDirect) && (
            <div className="flex flex-col gap-1.5">
              <label
                htmlFor="device-rename-input"
                className="text-[13px] font-medium"
              >
                设备名称
              </label>
              <div className="flex items-center gap-2">
                <Input
                  id="device-rename-input"
                  value={nameDraft}
                  onChange={(e) => setNameDraft(e.target.value)}
                />
                <Button
                  variant="outline"
                  size="sm"
                  disabled={
                    savingName ||
                    !nameDraft.trim() ||
                    nameDraft.trim() === device.name
                  }
                  onClick={async () => {
                    if (canRenameDirect && directScope) {
                      onMutate(
                        {
                          action: "rename_trusted",
                          scope: directScope,
                          controllerId: device.id,
                          name: nameDraft.trim(),
                        },
                        () => {
                          toast.success("已更新设备名称");
                          onClose();
                        },
                      );
                      return;
                    }
                    if (!device.hubScope) return;
                    setSavingName(true);
                    try {
                      await onControl(
                        `/api/spaces/${device.hubScope.spaceId}/devices/${device.id}`,
                        "PATCH",
                        { name: nameDraft.trim() },
                      );
                      toast.success("已更新设备名称");
                      onClose();
                    } catch (e) {
                      toast.error(e instanceof Error ? e.message : String(e));
                    } finally {
                      setSavingName(false);
                    }
                  }}
                >
                  保存
                </Button>
              </div>
            </div>
          )}

          {canToggleHubApproval && (
            <div className="flex items-center justify-between gap-3 rounded-xl border border-border bg-muted/25 p-3.5">
              <div className="flex flex-col gap-0.5">
                <div className="flex items-center gap-1.5 text-[13px] font-medium">
                  <ShieldCheck className="size-4 text-muted-foreground" />
                  允许访问本机
                </div>
                <p className="text-xs text-muted-foreground">
                  允许此设备访问本机已开放的 Agent 与工作区。
                </p>
              </div>
              <Switch
                aria-label="允许访问本机"
                checked={device.hubTrusted}
                disabled={!device.hubOnline && !device.hubTrusted}
                onCheckedChange={(enabled) =>
                  onMutate(
                    {
                      action: enabled ? "trust" : "untrust",
                      scope: device.hubScope,
                      controllerId: device.id,
                    },
                    () => onClose(),
                  )
                }
              />
            </div>
          )}

          {canToggleDraining && (
            <div className="flex items-center justify-between gap-3 rounded-xl border border-border bg-muted/25 p-3.5">
              <div className="flex flex-col gap-0.5">
                <span className="text-[13px] font-medium">暂停接单</span>
                <p className="text-xs text-muted-foreground">
                  开启后不再向此机器发起新消息或共享任务派发。
                </p>
              </div>
              <Switch
                aria-label="暂停接单"
                checked={device.draining}
                disabled={drainingBusy}
                onCheckedChange={async (draining) => {
                  if (!device.hubScope) return;
                  setDrainingBusy(true);
                  try {
                    await onControl(
                      `/api/spaces/${device.hubScope.spaceId}/devices/${device.id}`,
                      "PATCH",
                      { draining },
                    );
                    toast.success(draining ? "已暂停接单" : "已恢复接单");
                    onClose();
                  } catch (e) {
                    toast.error(e instanceof Error ? e.message : String(e));
                  } finally {
                    setDrainingBusy(false);
                  }
                }}
              />
            </div>
          )}

          {canRemove && (
            <div className="border-t border-border pt-3">
              {!confirmRemove ? (
                <Button
                  variant="outline"
                  size="sm"
                  className="text-destructive hover:text-destructive"
                  onClick={() => setConfirmRemove(true)}
                >
                  <Trash2 data-icon="inline-start" />
                  {device.viaSSH
                    ? "断开 SSH 主机"
                    : device.viaHub
                      ? "撤销设备配对"
                      : "解除直连配对"}
                </Button>
              ) : (
                <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-border bg-muted/30 p-2.5 text-xs">
                  <span className="text-muted-foreground">
                    确认移除「{device.name}」的访问连接？
                  </span>
                  <div className="flex items-center gap-2">
                    <Button
                      size="xs"
                      variant="ghost"
                      onClick={() => setConfirmRemove(false)}
                    >
                      取消
                    </Button>
                    <Button
                      size="xs"
                      variant="destructive"
                      disabled={removing}
                      onClick={async () => {
                        setRemoving(true);
                        try {
                          if (device.viaHub && device.hubScope) {
                            await onControl(
                              `/api/spaces/${device.hubScope.spaceId}/devices/${device.id}`,
                              "DELETE",
                            );
                          }
                          if (device.viaDirectPeer) {
                            await api("/remote", {
                              action: "forget_peer",
                              id: device.id,
                            });
                          } else if (
                            device.viaDirectController &&
                            directScope
                          ) {
                            await api("/remote", {
                              action: "untrust",
                              scope: directScope,
                              controllerId: device.id,
                            });
                          }
                          toast.success("已移除设备连接");
                          onClose();
                        } catch (e) {
                          toast.error(
                            e instanceof Error ? e.message : String(e),
                          );
                        } finally {
                          setRemoving(false);
                        }
                      }}
                    >
                      确认移除
                    </Button>
                  </div>
                </div>
              )}
            </div>
          )}
        </div>
      </DialogContent>
    </Dialog>
  );
}
