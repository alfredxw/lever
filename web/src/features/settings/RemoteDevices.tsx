import { useEffect, useMemo, useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { QRCodeSVG } from "qrcode.react";
import {
  Check,
  ChevronRight,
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
  X,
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
import type { CloudDeviceView } from "@/features/cloud/cloudStatusModel";
import {
  SSHDeviceControls,
  SSHHostConnectDialog,
  type SSHPeerConfig,
} from "./SSHHostDialog";
import {
  CloudAccountDialog,
  CloudAddDevicePanel,
  CloudHeroCard,
  StandaloneRelayBlock,
  useCloudRelayController,
  type ChannelSummaryPill,
  type CloudRelayController,
} from "./CloudRelaySection";
import { deviceLink } from "@/hub/client";
import { AgentAvatar } from "@/features/agents/AgentAvatar";
import { Badge } from "@/components/ui/badge";
import { copyTextToClipboard } from "@/lib/clipboard";
import { Button } from "@/components/ui/button";
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "@/components/ui/collapsible";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { FieldGroup } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { SettingsRow } from "./SettingsControls";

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
  isSelf: boolean;
  viaCloud: boolean;
  cloudIsRoot: boolean;
  cloudEndorsed: boolean;
  cloudDevice?: CloudDeviceView;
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

function shortDeviceId(id: string): string {
  if (id.length <= 14) return id;
  return `${id.slice(0, 8)}…${id.slice(-4)}`;
}

function normalizeRole(role?: string): Role {
  if (role === "executor" || role === "controller") return role;
  return "workstation";
}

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

function DeviceIcon({
  platform,
  role,
  viaSSH,
}: {
  platform?: string;
  role?: string;
  viaSSH?: boolean;
}) {
  const p = (platform ?? "").toLowerCase();
  if (
    p === "ios" ||
    p === "android" ||
    p === "mobile" ||
    role === "controller"
  ) {
    return <Smartphone className="size-4 text-foreground/80" />;
  }
  if (viaSSH || (p === "linux" && role === "executor")) {
    return <Server className="size-4 text-foreground/80" />;
  }
  return <Laptop className="size-4 text-foreground/80" />;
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
  const cloudRelay = useCloudRelayController(visible);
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
  const [addModalOpen, setAddModalOpen] = useState(false);
  const [addModalInitialTab, setAddModalInitialTab] = useState<
    "cloud" | "pair"
  >("cloud");
  const [addModalCloudSub, setAddModalCloudSub] = useState<
    "qr" | "approve" | "join"
  >("qr");
  const [sshModalOpen, setSshModalOpen] = useState(false);
  const [lanAddrModalOpen, setLanAddrModalOpen] = useState(false);
  const [editingDeviceId, setEditingDeviceId] = useState<string>();
  const [unpairHubTarget, setUnpairHubTarget] = useState<Binding>();
  const [manualControllerId, setManualControllerId] = useState("");
  const [browsePath, setBrowsePath] = useState("");
  const [advancedOpen, setAdvancedOpen] = useState(false);
  const advancedAutoOpened = useRef(false);

  // Auto-open self-hosted collapsible if standalone relay is already active or errored.
  useEffect(() => {
    if (advancedAutoOpened.current) return;
    if (cloudRelay.relay?.enabled || cloudRelay.relay?.error) {
      setAdvancedOpen(true);
      advancedAutoOpened.current = true;
    }
  }, [cloudRelay.relay?.enabled, cloudRelay.relay?.error]);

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
    refetchInterval: visible ? (addModalOpen ? 2500 : 6000) : false,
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
    refetchInterval: visible ? (addModalOpen ? 3000 : 12000) : false,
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

  const cloud = cloudRelay.cloud;
  const relay = cloudRelay.relay;
  const ownDeviceId =
    localInfo.data?.deviceId || cloud?.deviceId || list[0]?.deviceId || "";
  const hostName = localInfo.data?.hostName || "本机电脑";
  const hostPlatform = localInfo.data?.platform || "darwin";
  const loginSupported =
    loginStatus.data?.loginSupported ??
    localInfo.data?.loginSupported ??
    list[0]?.loginSupported ??
    false;
  const loginEnabled =
    loginStatus.data?.login ?? localInfo.data?.login ?? list[0]?.login ?? false;
  const lanAddr =
    directBinding?.lanAddr ??
    hubBindings.find((b) => b.lanAddr)?.lanAddr ??
    localInfo.data?.lanAddr;
  const lanAddrs = useMemo(() => {
    const items = localInfo.data?.lanAddrs ?? [];
    if (items.length > 0) return items;
    return lanAddr ? [lanAddr] : [];
  }, [localInfo.data?.lanAddrs, lanAddr]);
  const lanAddrLink = localInfo.data?.lanAddrLink;
  const lanError =
    directBinding?.lanError ??
    hubBindings.find((b) => b.lanError)?.lanError ??
    localInfo.data?.lanError;

  // Deduplicated unified device roster merging Cloud, Hub, Direct LAN, SSH, and Self.
  const unifiedDevices = useMemo<UnifiedDevice[]>(() => {
    const map = new Map<string, UnifiedDevice>();
    const hubTrustSet = new Set((hubTrusted.data ?? []).map((t) => t.id));
    const sshMap = new Map((sshPeers.data ?? []).map((s) => [s.nodeId, s]));
    const nodeMap = new Map(
      (remoteNodes.data ?? []).map((entry) => [entry.node.nodeId, entry]),
    );
    const hubCanControl =
      !!primaryHubBinding && primaryHubBinding.role !== "executor";
    const hubCanExecute =
      !!primaryHubBinding && primaryHubBinding.role !== "controller";
    const hubOnline = !!primaryHubBinding?.online;

    // 1. Seed from active Lever Cloud devices
    for (const cd of cloudRelay.cloudDevices) {
      const liveEntry = nodeMap.get(cd.id);
      const liveNode = liveEntry?.node;
      const isSelf = cd.current || (!!ownDeviceId && cd.id === ownDeviceId);
      map.set(cd.id, {
        id: cd.id,
        name: cd.name || (isSelf ? hostName : cd.id.slice(0, 8)),
        role: normalizeRole(cd.role),
        platform: cd.platform || (isSelf ? hostPlatform : "unknown"),
        online: isSelf
          ? true
          : liveNode
            ? liveNode.online || cd.online
            : cd.online,
        draining: Boolean(cd.draining),
        revoked: false,
        isSelf,
        viaCloud: true,
        cloudIsRoot: cd.isRoot,
        cloudEndorsed: cd.verifiedEndorsed,
        cloudDevice: cd,
        viaHub: false,
        viaDirectController: false,
        viaDirectPeer: false,
        viaSSH: false,
        route: liveEntry?.route,
        rttMs: liveEntry?.rttMs,
        accessLevel: liveNode?.accessLevel,
        hubTrusted: hubTrustSet.has(cd.id),
        hubScope,
        hubCanControl,
        hubCanExecute,
        hubOnline,
      });
    }

    // 2. Merge Hub devices
    for (const d of hubDevices.data ?? []) {
      if (d.revoked) continue;
      const liveEntry = nodeMap.get(d.id);
      const liveNode = liveEntry?.node;
      const isSelf = !!ownDeviceId && d.id === ownDeviceId;
      const existing = map.get(d.id);
      if (existing) {
        existing.viaHub = true;
        existing.online = isSelf
          ? true
          : existing.online || (liveNode ? liveNode.online : d.online);
        existing.draining = existing.draining || d.draining;
        existing.route = liveEntry?.route ?? existing.route;
        existing.rttMs = liveEntry?.rttMs ?? existing.rttMs;
        existing.accessLevel =
          liveNode?.accessLevel ?? d.node?.accessLevel ?? existing.accessLevel;
        existing.requireApproval = d.node?.requireApproval;
        existing.hubTrusted = hubTrustSet.has(d.id);
        existing.hubScope = hubScope;
        existing.hubCanControl = hubCanControl;
        existing.hubCanExecute = hubCanExecute;
        existing.hubOnline = hubOnline;
      } else {
        map.set(d.id, {
          id: d.id,
          name: d.name,
          role: d.role,
          platform: d.platform || "unknown",
          online: isSelf ? true : liveNode ? liveNode.online : d.online,
          draining: d.draining,
          revoked: d.revoked,
          isSelf,
          viaCloud: false,
          cloudIsRoot: false,
          cloudEndorsed: true,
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
    }

    // 3. Merge Hub trusted controllers
    for (const t of hubTrusted.data ?? []) {
      const existing = map.get(t.id);
      if (existing) {
        existing.viaHub = true;
        existing.hubTrusted = true;
      } else {
        map.set(t.id, {
          id: t.id,
          name: t.name,
          role: "controller",
          platform: "mobile",
          online: false,
          draining: false,
          revoked: false,
          isSelf: false,
          viaCloud: false,
          cloudIsRoot: false,
          cloudEndorsed: true,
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

    // 4. Merge Direct LAN peers & SSH hosts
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
          existing.online = existing.online || liveNode.online;
          existing.route = liveEntry?.route ?? existing.route;
          existing.rttMs = liveEntry?.rttMs ?? existing.rttMs;
          existing.accessLevel = liveNode.accessLevel || existing.accessLevel;
        }
        if (!existing.platform || existing.platform === "unknown") {
          existing.platform = sshInfo?.remoteOs || peer.platform || "linux";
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
          isSelf: false,
          viaCloud: false,
          cloudIsRoot: false,
          cloudEndorsed: true,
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

    // 5. Merge Direct LAN trusted controllers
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
          isSelf: false,
          viaCloud: false,
          cloudIsRoot: false,
          cloudEndorsed: true,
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

    // 6. Ensure Self (this computer) always appears once even when signed-out and Hub-less
    const hasSelf = [...map.values()].some((d) => d.isSelf);
    if (!hasSelf) {
      const selfId = ownDeviceId || "__local_self__";
      map.set(selfId, {
        id: selfId,
        name: hostName,
        role: primaryHubBinding?.role ?? "workstation",
        platform: hostPlatform,
        online: true,
        draining: false,
        revoked: false,
        isSelf: true,
        viaCloud: false,
        cloudIsRoot: false,
        cloudEndorsed: true,
        viaHub: hubBindings.length > 0,
        viaDirectController: false,
        viaDirectPeer: false,
        viaSSH: false,
        hubTrusted: false,
        hubScope,
        hubCanControl,
        hubCanExecute,
        hubOnline,
      });
    } else if (hubBindings.length > 0) {
      // If Hub is bound in executor role, hubDevices isn't queried, so still reflect Hub channel on Self.
      for (const d of map.values()) {
        if (d.isSelf) {
          d.viaHub = true;
        }
      }
    }

    return [...map.values()].sort((a, c) => {
      if (a.isSelf !== c.isSelf) return a.isSelf ? -1 : 1;
      const aPending = a.viaCloud && !a.cloudEndorsed;
      const cPending = c.viaCloud && !c.cloudEndorsed;
      if (aPending !== cPending) return aPending ? -1 : 1;
      if (a.online !== c.online) return a.online ? -1 : 1;
      return a.name.localeCompare(c.name);
    });
  }, [
    cloudRelay.cloudDevices,
    hubDevices.data,
    hubTrusted.data,
    pairedPeers.data,
    sshPeers.data,
    remoteNodes.data,
    directTrusted.data,
    primaryHubBinding,
    hubBindings.length,
    hubScope,
    effectivePolicy.lan,
    lanAddr,
    ownDeviceId,
    hostName,
    hostPlatform,
  ]);

  const editingDevice = useMemo(
    () =>
      editingDeviceId
        ? unifiedDevices.find((d) => d.id === editingDeviceId)
        : undefined,
    [editingDeviceId, unifiedDevices],
  );

  const onlineDevicesCount = unifiedDevices.filter((d) => d.online).length;

  const pendingCloudEndorsements = useMemo(
    () =>
      cloud?.signedIn && cloud.endorsed
        ? unifiedDevices.filter((d) => d.viaCloud && !d.cloudEndorsed)
        : [],
    [cloud?.signedIn, cloud?.endorsed, unifiedDevices],
  );

  const pendingLanControllers = pendingDirect.data ?? [];

  const channelPills = useMemo<ChannelSummaryPill[]>(() => {
    const pills: ChannelSummaryPill[] = [];
    if (cloud?.signedIn) {
      pills.push({
        id: "cloud",
        online: cloud.online,
        attention: !cloud.endorsed,
        label: "Lever Cloud",
        detail: cloud.relayId
          ? `${cloud.relayId}${cloud.transport ? ` · ${cloud.transport.toUpperCase()}` : ""}`
          : cloud.endorsed
            ? cloud.online
              ? "在线"
              : "未连接"
            : "待背书",
      });
    }
    if (hubBindings.length > 0) {
      const host = hubBindings[0].origin.replace(/^https?:\/\//, "");
      pills.push({
        id: "hub",
        online: hubBindings.some((b) => b.online),
        label: "Hub",
        detail:
          hubBindings.length > 1 ? `${host} +${hubBindings.length - 1}` : host,
      });
    }
    if (effectivePolicy.lan && lanAddr) {
      pills.push({
        id: "lan",
        online: true,
        label: "局域网",
        detail: lanAddr,
      });
    }
    if (relay?.enabled) {
      pills.push({
        id: "relay",
        online: relay.online,
        label: "盲中继",
        detail: (relay.endpoint || "已启用").replace(/^https?:\/\//, ""),
      });
    }
    return pills;
  }, [cloud, hubBindings, effectivePolicy.lan, lanAddr, relay]);

  const selfHostedSummary = useMemo(() => {
    const parts = [
      hubBindings.length > 0
        ? `Hub 已连 ${hubBindings.length} 个空间`
        : "Hub 未连接",
      relay?.enabled
        ? relay.online
          ? "独立盲中继在线"
          : "独立盲中继连接中"
        : "独立盲中继未启用",
    ];
    return parts.join(" · ");
  }, [hubBindings.length, relay]);

  const copyText = async (text: string, msg: string) => {
    try {
      await copyTextToClipboard(text);
      toast.success(msg);
    } catch {
      toast.error("复制失败");
    }
  };

  const openAddDevice = (
    tab: "cloud" | "pair",
    cloudSub: "qr" | "approve" | "join" = "qr",
  ) => {
    setAddModalInitialTab(tab);
    setAddModalCloudSub(cloudSub);
    setAddModalOpen(true);
  };

  const hasExecutorRole =
    list.length === 0 || list.some((b) => b.role !== "controller");

  const exposedAgents = activeAgents.filter((a) => !a.localOnly);
  const hiddenAgents = activeAgents.filter((a) => a.localOnly);

  const firstPendingCloud = pendingCloudEndorsements[0];
  const firstPendingLan = pendingLanControllers[0];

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
            管理本机远程可达性、已连接设备与安全边界。
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <Button variant="outline" onClick={() => setSshModalOpen(true)}>
            <Terminal data-icon="inline-start" />
            连接 SSH 主机
          </Button>
          <Button
            onClick={() =>
              openAddDevice(cloud?.signedIn ? "cloud" : "pair", "qr")
            }
          >
            <QrCode data-icon="inline-start" />
            添加设备
          </Button>
        </div>
      </div>

      {bindings.error && (
        <p role="alert" className="text-xs text-destructive">
          {String(bindings.error)}
        </p>
      )}

      {/* Focal Point: Live Lever Cloud & Host Reachability Strip */}
      <CloudHeroCard
        controller={cloudRelay}
        channelPills={channelPills}
        onOpenApproveLink={() => openAddDevice("cloud", "approve")}
        onOpenQrLogin={() => openAddDevice("cloud", "qr")}
      />

      {/* Attention Strip: Pending Endorsement / Direct LAN Approval */}
      {firstPendingCloud && (
        <div className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-[color-mix(in_srgb,var(--status-attention)_28%,transparent)] bg-[color-mix(in_srgb,var(--status-attention)_10%,transparent)] px-4 py-3">
          <div className="flex min-w-0 flex-1 items-center gap-2.5">
            <span
              className="size-2 shrink-0 rounded-full bg-[var(--status-attention)]"
              aria-hidden="true"
            />
            <div className="min-w-0">
              <div className="text-[13px] font-semibold text-foreground">
                「{firstPendingCloud.name}」正在等待端到端背书
                {pendingCloudEndorsements.length > 1
                  ? `（共 ${pendingCloudEndorsements.length} 台）`
                  : ""}
              </div>
              <p className="mt-0.5 text-xs text-muted-foreground">
                确认是你的设备后点击批准，批准后即可安全访问本机与云端中继。
              </p>
            </div>
          </div>
          <div className="flex items-center gap-2">
            <Button
              variant="ghost"
              size="sm"
              disabled={cloudRelay.cloudActionMutation.isPending}
              onClick={() => setEditingDeviceId(firstPendingCloud.id)}
            >
              查看
            </Button>
            <Button
              size="sm"
              disabled={cloudRelay.cloudActionMutation.isPending}
              onClick={() =>
                cloudRelay.cloudActionMutation.mutate({
                  action: "cloud_endorse",
                  cloud: { targetDeviceId: firstPendingCloud.id },
                })
              }
            >
              <ShieldCheck data-icon="inline-start" />
              批准背书
            </Button>
          </div>
        </div>
      )}

      {!firstPendingCloud && firstPendingLan && (
        <div className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-[color-mix(in_srgb,var(--status-attention)_28%,transparent)] bg-[color-mix(in_srgb,var(--status-attention)_10%,transparent)] px-4 py-3">
          <div className="flex min-w-0 flex-1 items-center gap-2.5">
            <span
              className="size-2 shrink-0 rounded-full bg-[var(--status-attention)]"
              aria-hidden="true"
            />
            <div className="min-w-0">
              <div className="text-[13px] font-semibold text-foreground">
                「{firstPendingLan.name}」请求局域网直连接入
                {pendingLanControllers.length > 1
                  ? `（共 ${pendingLanControllers.length} 台）`
                  : ""}
              </div>
              <p className="mt-0.5 text-xs text-muted-foreground">
                允许后该设备可在当前局域网内访问本机已开放的 Agent 与工作区。
              </p>
            </div>
          </div>
          <div className="flex items-center gap-2">
            <Button
              variant="ghost"
              size="sm"
              disabled={mutation.isPending}
              onClick={() =>
                mutation.mutate({
                  action: "discard_controller",
                  scope: directScope,
                  controllerId: firstPendingLan.id,
                })
              }
            >
              拒绝
            </Button>
            <Button
              size="sm"
              disabled={mutation.isPending}
              onClick={() =>
                mutation.mutate({
                  action: "trust",
                  scope: directScope,
                  controllerId: firstPendingLan.id,
                })
              }
            >
              允许接入
            </Button>
          </div>
        </div>
      )}

      {/* Group 1: Unified Deduplicated Devices */}
      <section
        className="settings-section"
        aria-labelledby="remote-devices-heading"
      >
        <div className="settings-section-heading">
          <div className="flex items-center gap-2">
            <h3 id="remote-devices-heading">已连接设备</h3>
            <span className="inline-flex h-5 items-center rounded-full bg-control-hover px-2 text-[11px] font-medium text-muted-foreground tabular-nums">
              {onlineDevicesCount} / {unifiedDevices.length} 在线
            </span>
          </div>
          <span className="hidden text-xs text-muted-foreground sm:inline">
            已按设备去重合并 Cloud、Hub、局域网与 SSH
          </span>
        </div>

        <div className="panel-surface px-5">
          {unifiedDevices.map((d, idx) => {
            const isPendingEndorse = d.viaCloud && !d.cloudEndorsed;
            const showHubApprovalBadge =
              !d.isSelf &&
              d.viaHub &&
              effectivePolicy.requireApproval &&
              d.role !== "executor";

            const channelLabels: string[] = [];
            if (d.viaCloud) channelLabels.push("Cloud");
            if (d.viaHub) channelLabels.push("Hub");
            if (d.viaSSH) {
              channelLabels.push("SSH");
            } else if (
              (d.isSelf && effectivePolicy.lan && !!lanAddr) ||
              d.viaDirectController ||
              d.viaDirectPeer
            ) {
              channelLabels.push("局域网");
            }
            const channelPillText =
              channelLabels.length > 0
                ? channelLabels.join(" · ")
                : d.isSelf
                  ? "仅本地"
                  : "";

            const routeText = (() => {
              if (d.viaSSH) {
                return [
                  d.sshHost,
                  d.online && d.rttMs && d.rttMs > 0 ? `${d.rttMs}ms` : "",
                  !d.online && d.sshLastError ? d.sshLastError : "",
                ]
                  .filter(Boolean)
                  .join(" · ");
              }
              if (isPendingEndorse) return "等待端到端背书";
              if (d.draining) return "已暂停接单";
              if (d.isSelf && effectivePolicy.lan && lanAddr) return lanAddr;
              if (d.isSelf && d.viaCloud && cloud?.relayId) {
                return cloud.relayId;
              }
              if (!d.isSelf && d.online && d.route) {
                const routeName =
                  d.route === "lan"
                    ? "局域网"
                    : d.route === "hub"
                      ? "Hub"
                      : d.route === "relay"
                        ? "盲中继"
                        : d.route.toUpperCase();
                return `${routeName}${d.rttMs && d.rttMs > 0 ? ` ${d.rttMs}ms` : ""}`;
              }
              if (d.peerAddress) return d.peerAddress;
              return d.online ? "" : "离线";
            })();

            const metaItems = [
              ROLE_LABELS[d.role] ?? d.role,
              d.viaSSH && d.remoteOs && d.remoteArch
                ? `${d.remoteOs}/${d.remoteArch}`
                : d.platform || "unknown",
              routeText,
            ].filter(Boolean);

            return (
              <div
                key={d.id}
                className={`grid grid-cols-1 items-center gap-3 py-3 sm:grid-cols-[minmax(0,1fr)_auto] sm:gap-4 ${
                  idx > 0 ? "border-t border-[var(--surface-border)]" : ""
                }`}
              >
                <div className="flex min-w-0 items-center gap-3">
                  <span className="flex size-8 shrink-0 items-center justify-center rounded-lg border border-[var(--surface-border)] bg-background">
                    <DeviceIcon
                      platform={d.platform}
                      role={d.role}
                      viaSSH={d.viaSSH}
                    />
                  </span>
                  <div className="min-w-0 flex-1">
                    <div className="flex flex-wrap items-center gap-1.5 text-[13.5px] font-medium">
                      <span
                        className={`size-[7px] shrink-0 rounded-full ${
                          isPendingEndorse || d.draining
                            ? "bg-[var(--status-attention)]"
                            : d.online
                              ? "bg-[var(--status-positive)]"
                              : "bg-muted-foreground/45"
                        }`}
                        aria-hidden="true"
                      />
                      <span className="truncate">{d.name}</span>
                      {d.isSelf && <Badge variant="secondary">本机</Badge>}
                      {isPendingEndorse && (
                        <Badge
                          variant="outline"
                          className="border-transparent bg-[color-mix(in_srgb,var(--status-attention)_12%,transparent)] text-[var(--status-attention)]"
                        >
                          待背书
                        </Badge>
                      )}
                      {d.draining && (
                        <Badge
                          variant="outline"
                          className="border-transparent bg-[color-mix(in_srgb,var(--status-attention)_12%,transparent)] text-[var(--status-attention)]"
                        >
                          暂停接单
                        </Badge>
                      )}
                      {showHubApprovalBadge && !d.hubTrusted && (
                        <Badge
                          variant="outline"
                          className="border-transparent bg-[color-mix(in_srgb,var(--status-attention)_12%,transparent)] text-[var(--status-attention)]"
                        >
                          待允许接入
                        </Badge>
                      )}
                      {channelPillText && (
                        <Badge variant="outline">{channelPillText}</Badge>
                      )}
                    </div>

                    <div className="mt-0.5 flex flex-wrap items-center gap-x-1.5 gap-y-1 text-xs text-muted-foreground">
                      <span className="tabular-nums">
                        {metaItems.join(" · ")}
                      </span>
                      {d.isSelf && ownDeviceId && (
                        <>
                          <span className="opacity-45">·</span>
                          <button
                            type="button"
                            onClick={() =>
                              void copyText(ownDeviceId, "已复制本机设备 ID")
                            }
                            aria-label="复制本机设备 ID"
                            title={`复制完整设备 ID：${ownDeviceId}`}
                            className="inline-flex h-[22px] items-center gap-1.5 rounded-md bg-control-hover px-1.5 font-mono text-[11.5px] text-muted-foreground transition-colors hover:bg-control-selected hover:text-foreground focus-visible:bg-control-focus focus-visible:text-foreground"
                          >
                            <span>{shortDeviceId(ownDeviceId)}</span>
                            <Copy className="size-3" aria-hidden="true" />
                          </button>
                        </>
                      )}
                    </div>
                  </div>
                </div>

                <div className="flex items-center gap-1.5">
                  {isPendingEndorse && cloud?.endorsed && (
                    <Button
                      variant="outline"
                      size="sm"
                      disabled={cloudRelay.cloudActionMutation.isPending}
                      onClick={() =>
                        cloudRelay.cloudActionMutation.mutate({
                          action: "cloud_endorse",
                          cloud: { targetDeviceId: d.id },
                        })
                      }
                    >
                      <ShieldCheck data-icon="inline-start" />
                      背书
                    </Button>
                  )}
                  {d.isSelf &&
                    effectivePolicy.lan &&
                    lanAddr &&
                    lanAddrLink && (
                      <Button
                        variant="ghost"
                        size="sm"
                        onClick={() => setLanAddrModalOpen(true)}
                      >
                        <QrCode data-icon="inline-start" />
                        地址码
                      </Button>
                    )}
                  <Button
                    variant="ghost"
                    size="sm"
                    className="text-foreground"
                    onClick={() => setEditingDeviceId(d.id)}
                  >
                    <SlidersHorizontal data-icon="inline-start" />
                    管理
                  </Button>
                </div>
              </div>
            );
          })}

          {primaryHubBinding?.role === "executor" &&
            effectivePolicy.requireApproval && (
              <div className="border-t border-[var(--surface-border)]">
                <SettingsRow
                  title="按 ID 允许控制端接入"
                  description="仅执行节点不读取空间设备目录，可输入手机或电脑显示的设备 ID 授权接入。"
                >
                  <div className="flex items-center gap-2">
                    <Input
                      aria-label="控制端设备 ID"
                      placeholder="输入控制端设备 ID"
                      className="w-56 bg-background font-mono text-xs"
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
              </div>
            )}
        </div>
      </section>

      {/* Group 2: Host Permissions & Agent Exposure (Unified) */}
      {hasExecutorRole && (
        <section
          className="settings-section"
          aria-labelledby="remote-permissions-heading"
        >
          <div className="settings-section-heading">
            <h3 id="remote-permissions-heading">本机开放与权限</h3>
            <span className="hidden text-xs text-muted-foreground sm:inline">
              对所有已接入本机的远程设备生效
            </span>
          </div>

          <FieldGroup className="settings-group panel-surface">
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
                variant="segmented"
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

            {/* Inline Admin Allowed Directories (no separate card!) */}
            {effectivePolicy.accessLevel === "admin" && (
              <div className="mb-3.5 flex flex-col gap-2.5 rounded-[9px] border border-[var(--surface-border)] bg-background p-3.5">
                <div className="flex items-center justify-between gap-2">
                  <span className="text-[12.5px] font-medium text-foreground">
                    远程创建 Agent 允许目录
                  </span>
                  <span className="text-[11.5px] text-muted-foreground">
                    仅「管理」档位生效
                  </span>
                </div>
                <div className="flex flex-wrap items-center gap-1.5">
                  {(browseRoots.data?.length ?? 0) === 0 ? (
                    <span className="text-xs text-muted-foreground">
                      暂未限定目录，添加后远程仅可在指定路径下创建 Agent。
                    </span>
                  ) : (
                    browseRoots.data!.map((r) => (
                      <span
                        key={r.id}
                        className="inline-flex h-[26px] items-center gap-1.5 rounded-[7px] border border-[var(--surface-border)] bg-[var(--panel-background)] pr-1.5 pl-2.5 font-mono text-[11.5px] text-foreground"
                      >
                        <span className="max-w-[280px] truncate">{r.path}</span>
                        <button
                          type="button"
                          aria-label={`移除目录 ${r.path}`}
                          onClick={() =>
                            mutation.mutate({
                              action: "remove_browse_root",
                              id: r.id,
                            })
                          }
                          className="flex size-4 items-center justify-center rounded text-muted-foreground transition-colors hover:bg-control-hover hover:text-destructive"
                        >
                          <X className="size-3" />
                        </button>
                      </span>
                    ))
                  )}
                </div>
                <div className="flex items-center gap-2">
                  <Input
                    aria-label="允许目录"
                    placeholder="/path/to/projects"
                    value={browsePath}
                    onChange={(e) => setBrowsePath(e.target.value)}
                    onKeyDown={(e) => {
                      if (
                        e.key === "Enter" &&
                        browsePath.trim() &&
                        !mutation.isPending
                      ) {
                        mutation.mutate(
                          {
                            action: "add_browse_root",
                            path: browsePath.trim(),
                          },
                          { onSuccess: () => setBrowsePath("") },
                        );
                      }
                    }}
                    className="h-7 flex-1 font-mono text-xs"
                  />
                  <Button
                    variant="outline"
                    size="sm"
                    disabled={!browsePath.trim() || mutation.isPending}
                    onClick={() =>
                      mutation.mutate(
                        {
                          action: "add_browse_root",
                          path: browsePath.trim(),
                        },
                        { onSuccess: () => setBrowsePath("") },
                      )
                    }
                  >
                    <Plus data-icon="inline-start" />
                    添加目录
                  </Button>
                </div>
              </div>
            )}

            {/* Agent Exposure Scope (merged cleanly into Permissions group) */}
            <div className="border-t border-[var(--surface-border)]">
              <SettingsRow
                title="开放的 Agent"
                description={
                  effectivePolicy.exposeAll
                    ? `当前及今后新建的未归档 Agent 均自动开放（共 ${exposedAgents.length} 个）。`
                    : "仅下方开启开关的 Agent 向已配对设备开放。"
                }
              >
                <ToggleGroup
                  type="single"
                  variant="segmented"
                  aria-label="Agent 开放策略"
                  value={effectivePolicy.exposeAll ? "all" : "selected"}
                  onValueChange={(value) => {
                    if (!value) return;
                    const enabled = value === "all";
                    if (enabled === effectivePolicy.exposeAll) return;
                    mutation.mutate({ action: "expose_all", enabled });
                  }}
                >
                  <ToggleGroupItem value="all">全部（含新增）</ToggleGroupItem>
                  <ToggleGroupItem value="selected">
                    仅选定 Agent
                  </ToggleGroupItem>
                </ToggleGroup>
              </SettingsRow>

              {effectivePolicy.exposeAll ? (
                <div className="flex flex-col gap-2.5 pb-3.5">
                  {exposedAgents.length === 0 ? (
                    <span className="text-xs text-muted-foreground">
                      当前暂无活跃 Agent，新建后将自动开放。
                    </span>
                  ) : (
                    <div className="flex flex-wrap items-center gap-1.5">
                      {exposedAgents.map((a) => (
                        <span
                          key={a.id}
                          className="inline-flex h-[26px] items-center gap-1.5 rounded-[7px] border border-[var(--surface-border)] bg-background pr-2.5 pl-1.5 text-xs"
                        >
                          <AgentAvatar agent={a} size="xs" />
                          <span className="max-w-36 truncate">{a.name}</span>
                        </span>
                      ))}
                    </div>
                  )}
                  {hiddenAgents.length > 0 && (
                    <div className="flex flex-col gap-2 rounded-[9px] border border-[var(--surface-border)] bg-background p-3">
                      <span className="text-[11.5px] font-medium text-muted-foreground">
                        已排除的 Agent（开启以恢复开放）
                      </span>
                      {hiddenAgents.map((a) => (
                        <div
                          key={a.id}
                          className="flex items-center justify-between gap-3"
                        >
                          <span className="flex min-w-0 items-center gap-2 text-[13px] font-medium">
                            <AgentAvatar agent={a} size="xs" />
                            <span className="truncate">{a.name}</span>
                          </span>
                          <Switch
                            aria-label={"开放 " + a.name}
                            checked={false}
                            onCheckedChange={(enabled) =>
                              enabled &&
                              mutation.mutate({
                                action: "local_only",
                                operation: "agent",
                                id: a.id,
                                enabled: false,
                              })
                            }
                          />
                        </div>
                      ))}
                    </div>
                  )}
                </div>
              ) : (
                <div className="mb-3.5 flex flex-col gap-2.5 rounded-[9px] border border-[var(--surface-border)] bg-background p-3.5">
                  {activeAgents.length === 0 ? (
                    <span className="text-xs text-muted-foreground">
                      暂无可开放的 Agent。
                    </span>
                  ) : (
                    activeAgents.map((a) => (
                      <div
                        key={a.id}
                        className="flex items-center justify-between gap-3 py-0.5"
                      >
                        <div className="flex min-w-0 items-center gap-2.5">
                          <AgentAvatar agent={a} size="sm" />
                          <div className="min-w-0">
                            <div className="truncate text-[13px] font-medium">
                              {a.name}
                            </div>
                            {a.profile.provider && (
                              <div className="text-[11.5px] text-muted-foreground">
                                {a.profile.provider}
                              </div>
                            )}
                          </div>
                        </div>
                        <Switch
                          aria-label={"开放 " + a.name}
                          checked={
                            !a.localOnly &&
                            effectivePolicy.agents.includes(a.id)
                          }
                          onCheckedChange={(v) =>
                            mutation.mutate({
                              action: v ? "expose" : "hide",
                              agentId: a.id,
                            })
                          }
                        />
                      </div>
                    ))
                  )}
                </div>
              )}
            </div>

            {effectivePolicy.accessLevel !== "chat" && (
              <div className="border-t border-[var(--surface-border)]">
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
              </div>
            )}

            <div className="border-t border-[var(--surface-border)]">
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
            </div>

            {effectivePolicy.accessLevel !== "chat" && (
              <div className="border-t border-[var(--surface-border)]">
                <SettingsRow
                  title={
                    <span className="flex flex-wrap items-center gap-2">
                      <span>远程屏幕共享（VNC 5900）</span>
                      {screenShare.data?.listening ? (
                        <Badge
                          variant="secondary"
                          className="bg-[color-mix(in_srgb,var(--status-positive)_12%,transparent)] text-[var(--status-positive)]"
                        >
                          服务就绪
                        </Badge>
                      ) : screenShare.data ? (
                        <Badge variant="outline">未检测到 5900 端口</Badge>
                      ) : null}
                    </span>
                  }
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
              </div>
            )}

            {hubExecBindings.length > 0 && (
              <div className="border-t border-[var(--surface-border)]">
                <SettingsRow
                  title="Hub 新设备接入需本机确认"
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
              </div>
            )}
          </FieldGroup>
        </section>
      )}

      {/* Group 3: Connectivity Channels & Background (with Collapsible Self-Hosted) */}
      <section
        className="settings-section"
        aria-labelledby="remote-channels-heading"
      >
        <div className="settings-section-heading">
          <h3 id="remote-channels-heading">连接通道与后台</h3>
        </div>

        <FieldGroup className="settings-group panel-surface">
          {hasExecutorRole && (
            <SettingsRow
              title={
                <span className="flex flex-wrap items-center gap-2">
                  <span>局域网直连</span>
                  {effectivePolicy.lan && lanAddr && (
                    <Badge
                      variant="secondary"
                      className="bg-[color-mix(in_srgb,var(--status-positive)_12%,transparent)] text-[var(--status-positive)]"
                    >
                      就绪
                    </Badge>
                  )}
                </span>
              }
              description={
                lanError ||
                (effectivePolicy.lan && lanAddr
                  ? `同网设备低延迟直连（${lanAddr}），断网环境下仍可本地协同。`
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
            <div
              className={
                hasExecutorRole
                  ? "border-t border-[var(--surface-border)]"
                  : undefined
              }
            >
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
            </div>
          )}

          {/* Active self-hosted Lever Hub rows */}
          {hubBindings.map((b) => (
            <div
              key={b.hubId + ":" + b.spaceId}
              className="border-t border-[var(--surface-border)]"
            >
              <SettingsRow
                title={
                  <span className="flex flex-wrap items-center gap-2">
                    <span
                      className={`size-[7px] shrink-0 rounded-full ${
                        b.online
                          ? "bg-[var(--status-positive)]"
                          : "bg-muted-foreground/50"
                      }`}
                      aria-hidden="true"
                    />
                    <span>自托管 Lever Hub</span>
                    <Badge variant="outline">
                      {ROLE_LABELS[b.role] ?? b.role}
                    </Badge>
                  </span>
                }
                description={
                  b.error ? (
                    <span className="text-destructive">
                      连接异常：{b.error}
                    </span>
                  ) : (
                    <span className="font-mono">
                      {b.origin} · 空间 {b.spaceId.slice(0, 8)}
                    </span>
                  )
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
            </div>
          ))}

          {/* Collapsible Advanced & Self-Hosted Channels */}
          <Collapsible
            open={advancedOpen}
            onOpenChange={setAdvancedOpen}
            className={
              hasExecutorRole || loginSupported || hubBindings.length > 0
                ? "border-t border-[var(--surface-border)]"
                : undefined
            }
          >
            <CollapsibleTrigger asChild>
              <button
                type="button"
                className="flex w-full items-center justify-between gap-4 rounded-lg py-3.5 text-left transition-colors hover:text-foreground focus-visible:bg-control-focus"
              >
                <div className="min-w-0 flex-1">
                  <div className="text-[14px] font-medium text-foreground">
                    高级与自托管通道
                  </div>
                  <div className="mt-0.5 text-xs text-muted-foreground">
                    {selfHostedSummary}
                  </div>
                </div>
                <div className="flex shrink-0 items-center gap-1.5 text-xs text-muted-foreground">
                  <span>{advancedOpen ? "收起" : "展开"}</span>
                  <ChevronRight
                    className={`size-4 transition-transform duration-150 ${
                      advancedOpen ? "rotate-90" : ""
                    }`}
                    aria-hidden="true"
                  />
                </div>
              </button>
            </CollapsibleTrigger>

            <CollapsibleContent>
              <div className="mb-4 flex flex-col gap-3.5 rounded-[9px] border border-[var(--surface-border)] bg-background p-3.5">
                <StandaloneRelayBlock controller={cloudRelay} />

                <div className="flex flex-wrap items-center justify-between gap-3 border-t border-[var(--surface-border)] pt-3">
                  <div className="min-w-0">
                    <div className="text-[13px] font-medium">
                      Lever Hub 空间
                    </div>
                    <p className="mt-0.5 text-xs text-muted-foreground">
                      接入自托管 Lever Hub
                      以支持公网跨网访问、共享任务或额外空间。
                    </p>
                  </div>
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    onClick={() => setAddingHub(true)}
                  >
                    <Plus data-icon="inline-start" />
                    {hubBindings.length > 0
                      ? "接入其他 Hub 空间"
                      : "连接 Lever Hub"}
                  </Button>
                </div>
              </div>
            </CollapsibleContent>
          </Collapsible>
        </FieldGroup>
      </section>

      {/* Lever Cloud Account, Relay & Danger Zone Dialogs */}
      <CloudAccountDialog controller={cloudRelay} />

      {/* Lightweight Local LAN Address QR Dialog */}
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

      {/* Unified Add / Pair / Approve Device Modal */}
      <AddDeviceModal
        open={addModalOpen}
        onOpenChange={setAddModalOpen}
        initialTab={addModalInitialTab}
        initialCloudSub={addModalCloudSub}
        cloudRelay={cloudRelay}
        hubBinding={primaryHubBinding}
        directTrustedCount={
          (directTrusted.data?.length ?? 0) + (pairedPeers.data?.length ?? 0)
        }
        onPair={async (pair) => {
          await pairTarget(pair);
          toast.success("配对成功");
          setAddModalOpen(false);
        }}
        onOpenSSH={() => {
          setAddModalOpen(false);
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

      {/* Unified Manage Device Dialog (Cloud + Hub + Direct LAN + SSH) */}
      {editingDevice && (
        <DeviceManageDialog
          device={editingDevice}
          ownDeviceId={ownDeviceId}
          cloudEndorsedSelf={Boolean(cloud?.endorsed)}
          requireApproval={effectivePolicy.requireApproval}
          directScope={directScope}
          onClose={() => setEditingDeviceId(undefined)}
          onInvalidate={cloudRelay.invalidateAll}
          onMutate={(input, onDone) =>
            mutation.mutate(input, onDone ? { onSuccess: onDone } : undefined)
          }
          onCloudMutate={(payload, onDone) =>
            cloudRelay.cloudActionMutation.mutate(
              payload,
              onDone ? { onSuccess: onDone } : undefined,
            )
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

      {/* Connect / Add Lever Hub Modal */}
      <Dialog open={addingHub} onOpenChange={setAddingHub}>
        <DialogContent className="sm:max-w-lg">
          <DialogHeader>
            <DialogTitle>
              {hubBindings.length > 0
                ? "接入其他 Hub 空间"
                : "连接自托管 Lever Hub"}
            </DialogTitle>
            <DialogDescription>
              粘贴 Lever Hub 空间生成的配对链接或输入配对码。
            </DialogDescription>
          </DialogHeader>
          <PairHubForm
            inline
            submitLabel="连接并配对"
            onPair={async (pair) => {
              await pairTarget(pair);
              toast.success("已连接到 Hub 空间");
              setAddingHub(false);
            }}
          />
        </DialogContent>
      </Dialog>
    </div>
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
          variant="segmented"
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
  return <div className="panel-surface p-4">{form}</div>;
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

function AddDeviceModal({
  open,
  onOpenChange,
  initialTab,
  initialCloudSub,
  cloudRelay,
  hubBinding,
  directTrustedCount,
  onPair,
  onOpenSSH,
  onRefreshStatus,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  initialTab: "cloud" | "pair";
  initialCloudSub: "qr" | "approve" | "join";
  cloudRelay: CloudRelayController;
  hubBinding?: Binding;
  directTrustedCount: number;
  onPair: (pair: PairTarget) => Promise<void>;
  onOpenSSH: () => void;
  onRefreshStatus: () => void;
}) {
  const qc = useQueryClient();
  const canIssueHub =
    !!hubBinding && hubBinding.role !== "executor" && hubBinding.online;

  const [topTab, setTopTab] = useState<"cloud" | "pair">(initialTab);
  const [pairTab, setPairTab] = useState<"issue" | "join">("issue");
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
  const nowSec = useNowSeconds(
    open && topTab === "pair" && pairTab === "issue",
  );

  const hubDevices = useQuery({
    queryKey: ["remote", "devices", hubBinding?.hubId, hubBinding?.spaceId],
    enabled:
      open &&
      topTab === "pair" &&
      pairTab === "issue" &&
      channel === "hub" &&
      canIssueHub,
    queryFn: () =>
      api<Device[]>("/remote", {
        action: "devices",
        scope: { hubId: hubBinding!.hubId, spaceId: hubBinding!.spaceId },
      }),
    refetchInterval:
      open &&
      topTab === "pair" &&
      pairTab === "issue" &&
      channel === "hub" &&
      canIssueHub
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
      setPairTab("issue");
      return;
    }
    setTopTab(initialTab);
    setChannel(canIssueHub ? "hub" : "lan");
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, initialTab]);

  useEffect(() => {
    if (!open || topTab !== "pair" || pairTab !== "issue") return;
    if (channel === "lan") {
      void generateLAN();
    } else if (canIssueHub) {
      void generateHub(hubRole);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [
    open,
    topTab,
    pairTab,
    channel,
    canIssueHub,
    hubRole,
    hubBinding?.hubId,
    hubBinding?.spaceId,
  ]);

  useEffect(() => {
    if (!open || topTab !== "pair" || pairTab !== "issue" || channel !== "lan")
      return;
    if (initialDirectCount.current === undefined) {
      initialDirectCount.current = directTrustedCount;
      return;
    }
    if (directTrustedCount > initialDirectCount.current) {
      toast.success("新设备已完成局域网直连配对");
      initialDirectCount.current = directTrustedCount;
    }
  }, [open, topTab, pairTab, channel, directTrustedCount]);

  const hubDevCount = hubDevices.data?.length ?? 0;
  useEffect(() => {
    if (
      !open ||
      topTab !== "pair" ||
      pairTab !== "issue" ||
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
  }, [
    open,
    topTab,
    pairTab,
    channel,
    canIssueHub,
    hubDevices.data,
    hubDevCount,
  ]);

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
          <DialogTitle>添加或批准设备</DialogTitle>
          <DialogDescription>
            通过 Lever Cloud 扫码或批准链接加入设备，也可使用局域网直连或 Hub
            配对。
          </DialogDescription>
        </DialogHeader>

        <ToggleGroup
          type="single"
          variant="segmented"
          className="w-full"
          value={topTab}
          onValueChange={(v) => {
            if (v === "cloud" || v === "pair") {
              setErr("");
              setTopTab(v);
            }
          }}
        >
          <ToggleGroupItem value="cloud" className="flex-1">
            Lever Cloud
          </ToggleGroupItem>
          <ToggleGroupItem value="pair" className="flex-1">
            局域网 / Hub 配对
          </ToggleGroupItem>
        </ToggleGroup>

        {topTab === "cloud" ? (
          <CloudAddDevicePanel
            active={open && topTab === "cloud"}
            initialSub={initialCloudSub}
            controller={cloudRelay}
            onDone={() => onOpenChange(false)}
          />
        ) : (
          <>
            <ToggleGroup
              type="single"
              variant="segmented"
              size="sm"
              className="w-full"
              value={pairTab}
              onValueChange={(v) => {
                if (v === "issue" || v === "join") {
                  setErr("");
                  setPairTab(v);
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

            {pairTab === "join" ? (
              <div className="flex flex-col gap-4 py-1">
                <div className="flex items-center justify-between gap-3 rounded-xl border border-border bg-muted/30 px-3.5 py-2.5">
                  <div className="min-w-0">
                    <div className="flex items-center gap-1.5 text-[13px] font-medium">
                      <Terminal className="size-3.5 text-muted-foreground" />
                      连接 SSH 主机 / Devbox
                    </div>
                    <p className="mt-0.5 text-xs text-muted-foreground">
                      免开端口、免 Hub，一键部署远端 Lever 并通过 SSH
                      加密隧道接入。
                    </p>
                  </div>
                  <Button variant="outline" size="sm" onClick={onOpenSSH}>
                    立即连接
                  </Button>
                </div>
                <PairHubForm inline submitLabel="连接并配对" onPair={onPair} />
                <div className="border-t border-border pt-3">
                  <DirectPeerJoinForm onPair={onPair} />
                </div>
              </div>
            ) : (
              <>
                <ToggleGroup
                  type="single"
                  variant="segmented"
                  size="sm"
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
                      <p
                        role="alert"
                        className="w-full text-xs text-destructive"
                      >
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
                              size={172}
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
                              onClick={() =>
                                void copy(lanTicket.link, "lan-link")
                              }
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
                      本机尚未接入 Lever
                      Hub。同网连接请切回左侧「局域网直连」；如需跨网远程访问，请先接入
                      Hub：
                    </div>
                    <PairHubForm
                      inline
                      submitLabel="连接 Hub"
                      onPair={onPair}
                    />
                  </div>
                ) : hubBinding.role === "executor" ? (
                  <div className="flex flex-col gap-3 py-1 text-xs leading-relaxed text-muted-foreground">
                    <div className="rounded-xl border border-border bg-muted/35 p-3">
                      本机以 <strong className="text-foreground">仅执行</strong>{" "}
                      角色连接{" "}
                      <code className="font-mono text-foreground">
                        {hubBinding.origin}
                      </code>
                      ，请前往 Hub
                      网页签发新设备配对码，或切换左侧「局域网直连」。
                    </div>
                    <div className="flex items-center gap-2">
                      <Button
                        variant="outline"
                        className="flex-1"
                        onClick={() =>
                          void copy(hubBinding.origin, "hub-origin")
                        }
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
                      variant="segmented"
                      size="sm"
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
                              <QRCodeSVG
                                value={hubLink}
                                size={172}
                                marginSize={1}
                              />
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
          </>
        )}
      </DialogContent>
    </Dialog>
  );
}

function DeviceManageDialog({
  device,
  ownDeviceId,
  cloudEndorsedSelf,
  requireApproval,
  directScope,
  onClose,
  onInvalidate,
  onMutate,
  onCloudMutate,
  onControl,
}: {
  device: UnifiedDevice;
  ownDeviceId: string;
  cloudEndorsedSelf: boolean;
  requireApproval: boolean;
  directScope?: SharedScope;
  onClose: () => void;
  onInvalidate: () => void;
  onMutate: (input: unknown, onDone?: () => void) => void;
  onCloudMutate: (
    payload: Record<string, unknown>,
    onDone?: () => void,
  ) => void;
  onControl: (path: string, method?: string, body?: unknown) => Promise<void>;
}) {
  const [nameDraft, setNameDraft] = useState(device.name);
  const [savingName, setSavingName] = useState(false);
  const [drainingBusy, setDrainingBusy] = useState(false);
  const [confirmRemove, setConfirmRemove] = useState(false);
  const [removing, setRemoving] = useState(false);

  const isHost = device.role === "workstation" || device.role === "executor";
  const displayId = device.isSelf ? ownDeviceId || device.id : device.id;

  const canRenameCloud = device.viaCloud;
  const canRenameHub =
    device.viaHub &&
    device.hubCanControl &&
    device.hubOnline &&
    !device.revoked;
  const canRenameDirect =
    !device.viaHub &&
    !device.viaCloud &&
    device.viaDirectController &&
    !device.isSelf &&
    !!directScope;
  const canRename = canRenameCloud || canRenameHub || canRenameDirect;

  const canToggleHubApproval =
    !device.isSelf &&
    device.viaHub &&
    device.hubCanExecute &&
    requireApproval &&
    device.role !== "executor" &&
    !!device.hubScope;

  const canToggleDrainingCloud = device.viaCloud && isHost;
  const canToggleDrainingHub =
    device.viaHub &&
    device.hubCanControl &&
    device.hubOnline &&
    isHost &&
    !device.revoked;
  const canToggleDraining = canToggleDrainingCloud || canToggleDrainingHub;

  const canEndorseCloud =
    device.viaCloud && !device.cloudEndorsed && cloudEndorsedSelf;

  const canRemove =
    !device.isSelf &&
    (device.viaCloud ||
      (device.viaHub && device.hubCanControl && device.hubOnline) ||
      device.viaDirectPeer ||
      device.viaDirectController);

  const channelSummary = [
    device.viaCloud ? "Lever Cloud" : null,
    device.viaHub ? "Lever Hub" : null,
    device.viaSSH ? "SSH 直连" : null,
    !device.viaSSH && (device.viaDirectController || device.viaDirectPeer)
      ? "局域网直连"
      : null,
  ]
    .filter(Boolean)
    .join(" · ");

  const copyId = async () => {
    try {
      await copyTextToClipboard(displayId);
      toast.success("已复制设备 ID");
    } catch {
      toast.error("复制失败");
    }
  };

  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
    >
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle className="flex flex-wrap items-center gap-2">
            <DeviceIcon
              platform={device.platform}
              role={device.role}
              viaSSH={device.viaSSH}
            />
            <span>{device.name}</span>
            {device.isSelf && <Badge variant="secondary">本机</Badge>}
            {device.cloudIsRoot && <Badge variant="outline">根设备</Badge>}
            {device.accessLevel &&
              device.accessLevel !== "none" &&
              device.role !== "controller" && (
                <Badge variant="outline">
                  {ACCESS_LABELS[device.accessLevel] ?? device.accessLevel}
                </Badge>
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

        <div className="flex flex-col gap-3.5 py-1">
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

          {canRename && (
            <div className="flex flex-col gap-1.5">
              <label
                htmlFor="device-rename-input"
                className="text-xs font-medium text-muted-foreground"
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
                    const nextName = nameDraft.trim();
                    if (!nextName) return;
                    if (canRenameDirect && directScope) {
                      onMutate(
                        {
                          action: "rename_trusted",
                          scope: directScope,
                          controllerId: device.id,
                          name: nextName,
                        },
                        () => {
                          toast.success("已更新设备名称");
                          onClose();
                        },
                      );
                      return;
                    }
                    setSavingName(true);
                    try {
                      if (canRenameCloud) {
                        await api("/remote", {
                          action: "cloud_update_device",
                          cloud: {
                            targetDeviceId: device.id,
                            deviceName: nextName,
                          },
                        });
                      }
                      if (canRenameHub && device.hubScope) {
                        await onControl(
                          `/api/spaces/${device.hubScope.spaceId}/devices/${device.id}`,
                          "PATCH",
                          { name: nextName },
                        );
                      }
                      onInvalidate();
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

          {/* Device metadata card */}
          <div className="flex flex-col gap-2 rounded-xl border border-[var(--surface-border)] bg-[var(--panel-background)] p-3.5 text-xs">
            {displayId && displayId !== "__local_self__" && (
              <div className="flex items-center justify-between gap-2">
                <span className="text-muted-foreground">设备 ID</span>
                <button
                  type="button"
                  onClick={() => void copyId()}
                  className="inline-flex h-[22px] items-center gap-1.5 rounded-md bg-control-hover px-2 font-mono text-[11.5px] text-foreground transition-colors hover:bg-control-selected"
                >
                  <span>{shortDeviceId(displayId)}</span>
                  <Copy className="size-3 text-muted-foreground" />
                </button>
              </div>
            )}
            <div className="flex items-center justify-between gap-2">
              <span className="text-muted-foreground">连接通道</span>
              <span className="font-medium text-foreground">
                {channelSummary || (device.isSelf ? "仅本地" : "—")}
              </span>
            </div>
          </div>

          {canEndorseCloud && (
            <div className="flex items-center justify-between gap-3 rounded-xl border border-[color-mix(in_srgb,var(--status-attention)_28%,transparent)] bg-[color-mix(in_srgb,var(--status-attention)_10%,transparent)] p-3.5">
              <div className="flex flex-col gap-0.5">
                <span className="text-[13px] font-medium">等待端到端背书</span>
                <p className="text-xs text-muted-foreground">
                  签发背书后该设备即可安全接入云端中继。
                </p>
              </div>
              <Button
                size="sm"
                onClick={() =>
                  onCloudMutate(
                    {
                      action: "cloud_endorse",
                      cloud: { targetDeviceId: device.id },
                    },
                    () => onClose(),
                  )
                }
              >
                <ShieldCheck data-icon="inline-start" />
                批准背书
              </Button>
            </div>
          )}

          {canToggleHubApproval && (
            <div className="flex items-center justify-between gap-3 rounded-xl border border-[var(--surface-border)] bg-[var(--panel-background)] p-3.5">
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
            <div className="flex items-center justify-between gap-3 rounded-xl border border-[var(--surface-border)] bg-[var(--panel-background)] p-3.5">
              <div className="flex flex-col gap-0.5">
                <span className="text-[13px] font-medium">
                  暂停接单（维护排空）
                </span>
                <p className="text-xs text-muted-foreground">
                  开启后不再向此机器发起新消息或共享任务派发。
                </p>
              </div>
              <Switch
                aria-label="暂停接单"
                checked={device.draining}
                disabled={drainingBusy}
                onCheckedChange={async (draining) => {
                  setDrainingBusy(true);
                  try {
                    if (canToggleDrainingCloud) {
                      await api("/remote", {
                        action: "cloud_update_device",
                        cloud: { targetDeviceId: device.id, draining },
                      });
                    }
                    if (canToggleDrainingHub && device.hubScope) {
                      await onControl(
                        `/api/spaces/${device.hubScope.spaceId}/devices/${device.id}`,
                        "PATCH",
                        { draining },
                      );
                    }
                    onInvalidate();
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
            <div className="border-t border-[var(--surface-border)] pt-3">
              {!confirmRemove ? (
                <div className="flex items-center justify-between gap-2">
                  <Button
                    variant="destructive"
                    size="sm"
                    onClick={() => setConfirmRemove(true)}
                  >
                    <Trash2 data-icon="inline-start" />
                    {device.viaSSH
                      ? "断开 SSH 主机"
                      : device.viaCloud
                        ? "吊销 / 移除设备"
                        : device.viaHub
                          ? "撤销设备配对"
                          : "解除直连配对"}
                  </Button>
                  <Button variant="outline" size="sm" onClick={onClose}>
                    完成
                  </Button>
                </div>
              ) : (
                <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-border bg-muted/30 p-2.5 text-xs">
                  <span className="text-muted-foreground">
                    确认吊销并移除「{device.name}」的全部连接？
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
                          if (device.viaCloud) {
                            await api("/remote", {
                              action: "cloud_revoke_device",
                              cloud: { targetDeviceId: device.id },
                            });
                          }
                          if (
                            device.viaHub &&
                            device.hubCanControl &&
                            device.hubOnline &&
                            device.hubScope
                          ) {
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
                          onInvalidate();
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

          {!canRemove && (
            <DialogFooter>
              <Button variant="outline" size="sm" onClick={onClose}>
                完成
              </Button>
            </DialogFooter>
          )}
        </div>
      </DialogContent>
    </Dialog>
  );
}
