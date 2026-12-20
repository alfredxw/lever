import { useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { QRCodeSVG } from "qrcode.react";
import {
  ArrowUpRight,
  Check,
  ChevronDown,
  ChevronRight,
  Copy,
  Loader2,
  QrCode,
  RefreshCw,
  Server,
  ShieldOff,
  Terminal,
  Upload,
  Wifi,
} from "lucide-react";
import { toast } from "sonner";
import { localApi } from "@/api/client";
import { nodePath } from "@/features/nodes/nodes";
import { copyTextToClipboard } from "@/lib/clipboard";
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

export type SSHTransportMode = "auto" | "cloud" | "relay" | "direct" | "ssh";
export type ResolvedSSHTransport = "cloud" | "relay" | "direct" | "ssh";

export interface SSHPeerConfig {
  shared?: boolean;
  nodeId: string;
  sshHost: string;
  remoteBin?: string;
  remoteOs?: string;
  remoteArch?: string;
  remoteVersion?: string;
  lastError?: string;
  name?: string;
  platform?: string;
  transport?: ResolvedSSHTransport;
  peerAddress?: string;
}

export interface SSHProbeResult {
  sshHost: string;
  hostname: string;
  os: string;
  arch: string;
  home: string;
  remoteBin: string;
  installed: boolean;
  remoteVersion?: string;
  localVersion?: string;
  needsDeploy: boolean;
  supportsSharing?: boolean;
  supportsNativeBootstrap?: boolean;
  systemdUser: boolean;
  detectedRuntimes?: string[];
  binaryAvailable: boolean;
  binarySource?: string;
  binaryUnavailable?: string;
  localCloudReady?: boolean;
  localRelayReady?: boolean;
  remoteCloudReachable?: boolean;
  remoteRelayReachable?: boolean;
  remoteProxyDetected?: string;
  remoteLanIps?: string[];
  directCandidateHost?: string;
  recommendedTransport?: ResolvedSSHTransport;
  transportReason?: string;
}

export interface SSHAddResult {
  nodeId: string;
  name: string;
  sshHost: string;
  remoteBin: string;
  remoteOs: string;
  remoteArch: string;
  remoteVersion: string;
  transport?: ResolvedSSHTransport;
  peerAddress?: string;
  deployed: boolean;
  browseRoots?: string[];
  probe: SSHProbeResult;
}

export interface AdminLANTicketResult {
  fingerprint: string;
  code: string;
  expires: number;
  hostId: string;
  hostName: string;
  lan: string;
  link: string;
}

type SSHAccess = "chat" | "workspace" | "admin";

const ACCESS_HINT: Record<SSHAccess, string> = {
  admin: "允许对话、文件与 Diff、远程终端，以及直接在此主机创建/管理 Agent（推荐）。",
  workspace: "允许对话、浏览/编辑工作区文件与 Diff，不含远程创建 Agent 与终端。",
  chat: "仅允许与该主机上已开放的 Agent 对话，不开放工作区文件。",
};

const TRANSPORT_LABEL: Record<ResolvedSSHTransport, string> = {
  cloud: "Lever Cloud",
  relay: "独立中继",
  direct: "内网直连",
  ssh: "SSH 隧道",
};

function transportDescription(
  mode: SSHTransportMode,
  probe: SSHProbeResult | null,
  localCloudReady: boolean,
  localRelayReady: boolean,
): string {
  switch (mode) {
    case "auto":
      if (probe?.transportReason) return probe.transportReason;
      return "SSH 仅用于初次部署与引导；完成后自动优先走 Lever Cloud / 独立中继或内网直连，端口受限时自动回退 SSH 隧道。";
    case "cloud":
      if (!localCloudReady) {
        return "需先在本机登录并背书 Lever Cloud 后才能自动接入云端通道。";
      }
      if (probe && !probe.remoteCloudReachable) {
        return "探测显示远端暂不可直连 Lever Cloud 控制面，请确认远端出网或代理设置。";
      }
      return "通过 SSH 完成一次性零扫码注册与背书；后续走 Lever 原生加密通道，手机和所有设备可直接连接，不再依赖 SSH。";
    case "relay":
      if (!localRelayReady) {
        return "需先在本机配置并启用独立中继后才能自动接入。";
      }
      if (probe && !probe.remoteRelayReachable) {
        return "探测显示远端暂不可达当前独立中继，请确认中继地址和远端出网策略。";
      }
      return "通过 SSH 一次性签发中继接入凭证；后续由远端主动连上你的独立中继，摆脱 SSH 断连。";
    case "direct":
      return "开启远端内网 TLS 1.3 监听并直连配对（零云端、零外网），脱离 SSH 与 Kerberos 过期断连；需办公网或 VPN 放行节点端口。";
    case "ssh":
      return "不开放任何远端端口且不依赖外部中继，所有流量持续经由本机 SSH 加密隧道传输。";
  }
}

function SSHSharingSwitch({
  checked,
  disabled,
  onChange,
}: {
  checked: boolean;
  disabled: boolean;
  onChange: (value: boolean) => void;
}) {
  return (
    <label className="flex items-center justify-between gap-4">
      <span className="flex flex-col gap-1">
        <span className="text-[13px] font-medium">允许其他个人设备通过本机访问</span>
        <span className="text-xs text-muted-foreground">
          同一账号下可管理本机的可信设备也能管理此节点，包括文件和终端。本机需要保持在线。
        </span>
      </span>
      <Switch checked={checked} disabled={disabled} onCheckedChange={onChange} />
    </label>
  );
}

export function SSHHostConnectDialog({
  open,
  onOpenChange,
  onConnected,
  localCloudReady = false,
  localRelayReady = false,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onConnected?: (result: SSHAddResult) => void;
  localCloudReady?: boolean;
  localRelayReady?: boolean;
}) {
  const qc = useQueryClient();
  const [sshHost, setSshHost] = useState("");
  const [name, setName] = useState("");
  const [access, setAccess] = useState<SSHAccess>("admin");
  const [transport, setTransport] = useState<SSHTransportMode>("auto");
  const [shared, setShared] = useState(false);
  const [showAdvanced, setShowAdvanced] = useState(false);
  const [remoteBin, setRemoteBin] = useState("");
  const [browseRootsText, setBrowseRootsText] = useState("");
  const [rebuildBinary, setRebuildBinary] = useState(false);
  const [installSystemd, setInstallSystemd] = useState(true);
  const [probe, setProbe] = useState<SSHProbeResult | null>(null);
  const cloudReady = probe?.localCloudReady ?? localCloudReady;
  const relayReady = probe?.localRelayReady ?? localRelayReady;
  const remoteRelayValue: SSHTransportMode = cloudReady
    ? "cloud"
    : relayReady
      ? "relay"
      : "cloud";
  const effectiveTransport: ResolvedSSHTransport =
    transport === "auto"
      ? (probe?.recommendedTransport ??
        (cloudReady ? "cloud" : relayReady ? "relay" : "direct"))
      : transport;
  const wantsNative = effectiveTransport !== "ssh";
  const needsDeploy =
    probe?.needsDeploy ||
    (wantsNative && !probe?.supportsNativeBootstrap) ||
    (shared && !probe?.supportsSharing);
  const [testing, setTesting] = useState(false);
  const [connecting, setConnecting] = useState(false);
  const [error, setError] = useState("");

  const trimmedHost = sshHost.trim();
  const busy = testing || connecting;

  const resetOnClose = (nextOpen: boolean) => {
    if (!nextOpen && !connecting) {
      setError("");
      setShared(false);
      setTransport("auto");
    }
    if (!connecting) {
      onOpenChange(nextOpen);
    }
  };

  const handleTest = async () => {
    if (!trimmedHost || busy) return;
    setTesting(true);
    setError("");
    setProbe(null);
    try {
      const res = await localApi<SSHProbeResult>("/remote", {
        action: "ssh_test",
        sshHost: trimmedHost,
        remoteBin: remoteBin.trim() || undefined,
      });
      setProbe(res);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setTesting(false);
    }
  };

  const handleConnect = async () => {
    if (!trimmedHost || busy) return;
    setConnecting(true);
    setError("");
    try {
      const browseRoots = browseRootsText
        .split(/[\n,]/)
        .map((s) => s.trim())
        .filter(Boolean);
      const res = await localApi<SSHAddResult>("/remote", {
        action: "ssh_add",
        ssh: {
          sshHost: trimmedHost,
          name: name.trim() || undefined,
          remoteBin: remoteBin.trim() || undefined,
          access,
          transport,
          shared: shared && access === "admin" && effectiveTransport === "ssh",
          rebuildBinary,
          installSystemd,
          browseRoots: browseRoots.length > 0 ? browseRoots : undefined,
        },
      });
      await Promise.all([
        qc.invalidateQueries({ queryKey: ["remote"] }),
        qc.invalidateQueries({ queryKey: ["remote", "ssh"] }),
        qc.invalidateQueries({ queryKey: ["remote", "nodes"] }),
        qc.invalidateQueries({ queryKey: ["remote", "cloud-status"] }),
        qc.invalidateQueries({ queryKey: ["nodes"] }),
      ]);
      const modeLabel = res.transport
        ? TRANSPORT_LABEL[res.transport]
        : "SSH 隧道";
      toast.success(
        res.deployed
          ? `已部署并通过 ${modeLabel} 连接 ${res.name}`
          : `已通过 ${modeLabel} 连接 ${res.name}`,
      );
      setShared(false);
      setSshHost("");
      setName("");
      setTransport("auto");
      setProbe(null);
      setError("");
      onConnected?.(res);
      onOpenChange(false);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setConnecting(false);
    }
  };

  return (
    <Dialog open={open} onOpenChange={resetOnClose}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2">
            <Terminal className="size-4 text-muted-foreground" />
            连接 SSH 主机 / Devbox
          </DialogTitle>
          <DialogDescription>
            使用本机 SSH 自动部署并引导远端主机接入 Lever；配置完成后优先切换为 Lever 原生通信（云端/中继或内网直连），脱离 SSH 长连。
          </DialogDescription>
        </DialogHeader>

        <div className="flex flex-col gap-3.5 py-1">
          <div className="flex flex-col gap-1.5">
            <label
              htmlFor="ssh-host-input"
              className="text-[13px] font-medium"
            >
              SSH 主机
            </label>
            <div className="flex items-center gap-2">
              <Input
                id="ssh-host-input"
                placeholder="user@host 或 ~/.ssh/config 别名（如 devbox）"
                className="font-mono text-xs"
                value={sshHost}
                disabled={busy}
                onChange={(e) => {
                  setSshHost(e.target.value);
                  setProbe(null);
                  setError("");
                }}
                onKeyDown={(e) => {
                  if (e.key === "Enter" && trimmedHost && !busy) {
                    e.preventDefault();
                    void handleTest();
                  }
                }}
              />
              <Button
                type="button"
                variant="outline"
                size="sm"
                disabled={!trimmedHost || busy}
                onClick={() => void handleTest()}
              >
                {testing ? (
                  <Loader2 className="animate-spin" data-icon="inline-start" />
                ) : (
                  <Wifi data-icon="inline-start" />
                )}
                测试连接
              </Button>
            </div>
            <p className="text-[11.5px] text-muted-foreground">
              直接复用你本机的 <code className="font-mono">~/.ssh/config</code>
              、SSH 密钥或 Kerberos 凭证。
            </p>
          </div>

          {probe && (
            <div className="flex flex-col gap-2 rounded-xl border border-border bg-muted/35 p-3 text-xs">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex items-center gap-2 font-medium text-foreground">
                  <span className="size-2 rounded-full bg-emerald-500" />
                  <span>{probe.hostname || probe.sshHost}</span>
                  <Badge variant="outline" className="font-mono text-[11px]">
                    {probe.os}/{probe.arch}
                  </Badge>
                </div>
                <Badge variant={probe.installed ? "secondary" : "outline"}>
                  {probe.installed
                    ? `已安装 ${probe.remoteVersion || "lever"}`
                    : "首次部署"}
                </Badge>
              </div>
              <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-[11.5px] text-muted-foreground">
                <span>主目录：{probe.home || "~"}</span>
                <span>
                  后台保活：{probe.systemdUser ? "systemd --user" : "后台常驻进程"}
                </span>
                {needsDeploy && probe.binaryAvailable && (
                  <span>
                    {probe.installed
                      ? "将升级并重启节点，有任务运行时会暂停升级"
                      : "将自动上传匹配版本"}
                  </span>
                )}
              </div>
              {probe.detectedRuntimes && probe.detectedRuntimes.length > 0 && (
                <div className="flex flex-wrap items-center gap-1.5 pt-0.5">
                  <span className="text-[11px] text-muted-foreground">
                    已检测到 CLI：
                  </span>
                  {probe.detectedRuntimes.map((rt) => (
                    <Badge
                      key={rt}
                      variant="secondary"
                      className="font-mono text-[10.5px]"
                    >
                      {rt}
                    </Badge>
                  ))}
                </div>
              )}
              <div className="flex flex-wrap items-center gap-1.5 pt-0.5">
                <span className="text-[11px] text-muted-foreground">
                  网络探测：
                </span>
                {probe.recommendedTransport && (
                  <Badge variant="secondary" className="text-[10.5px]">
                    推荐 {TRANSPORT_LABEL[probe.recommendedTransport]}
                  </Badge>
                )}
                {probe.remoteCloudReachable && (
                  <Badge variant="outline" className="text-[10.5px]">
                    Cloud 可达
                  </Badge>
                )}
                {probe.remoteRelayReachable && (
                  <Badge variant="outline" className="text-[10.5px]">
                    独立中继可达
                  </Badge>
                )}
                {((probe.remoteLanIps?.length ?? 0) > 0 ||
                  probe.directCandidateHost) && (
                  <Badge variant="outline" className="font-mono text-[10.5px]">
                    {probe.directCandidateHost || probe.remoteLanIps?.[0]}
                  </Badge>
                )}
                {probe.remoteProxyDetected && (
                  <Badge variant="outline" className="text-[10.5px]">
                    经代理出站
                  </Badge>
                )}
              </div>
              {needsDeploy && !probe.binaryAvailable && (
                <p className="rounded-md bg-destructive/10 px-2.5 py-1.5 text-[11.5px] text-destructive">
                  {probe.binaryUnavailable ||
                    `未找到 ${probe.os}/${probe.arch} 对应的 Lever 二进制文件`}
                </p>
              )}
            </div>
          )}

          <div className="flex flex-col gap-1.5">
            <label
              htmlFor="ssh-name-input"
              className="text-[13px] font-medium"
            >
              显示名称（可选）
            </label>
            <Input
              id="ssh-name-input"
              placeholder={probe?.hostname || "例如：Devbox 主力机"}
              value={name}
              disabled={busy}
              onChange={(e) => setName(e.target.value)}
            />
          </div>

          <div className="flex flex-col gap-1.5">
            <span className="text-[13px] font-medium">后续通信方式</span>
            <ToggleGroup
              type="single"
              variant="segmented"
              className="w-full"
              value={transport}
              onValueChange={(v) => {
                if (
                  v === "auto" ||
                  v === "cloud" ||
                  v === "relay" ||
                  v === "direct" ||
                  v === "ssh"
                ) {
                  if (v !== "ssh") setShared(false);
                  setTransport(v);
                }
              }}
            >
              <ToggleGroupItem value="auto" className="flex-1" disabled={busy}>
                自动（推荐）
              </ToggleGroupItem>
              <ToggleGroupItem
                value={remoteRelayValue}
                className="flex-1"
                disabled={busy || (!cloudReady && !relayReady)}
              >
                {cloudReady ? "Cloud" : relayReady ? "独立中继" : "云端/中继"}
              </ToggleGroupItem>
              <ToggleGroupItem
                value="direct"
                className="flex-1"
                disabled={busy}
              >
                内网直连
              </ToggleGroupItem>
              <ToggleGroupItem value="ssh" className="flex-1" disabled={busy}>
                仅 SSH
              </ToggleGroupItem>
            </ToggleGroup>
            <p className="text-[11.5px] text-muted-foreground">
              {transportDescription(transport, probe, cloudReady, relayReady)}
            </p>
          </div>

          <div className="flex flex-col gap-1.5">
            <span className="text-[13px] font-medium">权限档位</span>
            <ToggleGroup
              type="single"
              variant="segmented"
              className="w-full"
              value={access}
              onValueChange={(v) => {
                if (v === "admin" || v === "workspace" || v === "chat") {
                  if (v !== "admin") setShared(false);
                  setAccess(v);
                }
              }}
            >
              <ToggleGroupItem value="admin" className="flex-1" disabled={busy}>
                管理（推荐）
              </ToggleGroupItem>
              <ToggleGroupItem
                value="workspace"
                className="flex-1"
                disabled={busy}
              >
                工作区
              </ToggleGroupItem>
              <ToggleGroupItem value="chat" className="flex-1" disabled={busy}>
                仅对话
              </ToggleGroupItem>
            </ToggleGroup>
            <p className="text-[11.5px] text-muted-foreground">
              {ACCESS_HINT[access]}
            </p>
          </div>

          {access === "admin" && effectiveTransport === "ssh" && (
            <SSHSharingSwitch
              checked={shared}
              disabled={busy}
              onChange={setShared}
            />
          )}

          <div className="border-t border-border pt-2">
            <button
              type="button"
              className="flex items-center gap-1.5 text-xs font-medium text-muted-foreground transition-colors hover:text-foreground"
              onClick={() => setShowAdvanced((v) => !v)}
            >
              {showAdvanced ? (
                <ChevronDown className="size-3.5" />
              ) : (
                <ChevronRight className="size-3.5" />
              )}
              高级设置
            </button>
            {showAdvanced && (
              <div className="mt-3 flex flex-col gap-3 rounded-xl border border-border bg-muted/20 p-3">
                <div className="flex flex-col gap-1">
                  <label
                    htmlFor="ssh-remote-bin"
                    className="text-xs font-medium"
                  >
                    远端程序路径
                  </label>
                  <Input
                    id="ssh-remote-bin"
                    placeholder="~/.local/bin/lever"
                    className="font-mono text-xs"
                    value={remoteBin}
                    disabled={busy}
                    onChange={(e) => {
                      setRemoteBin(e.target.value);
                      setProbe(null);
                    }}
                  />
                </div>
                <div className="flex flex-col gap-1">
                  <label
                    htmlFor="ssh-browse-roots"
                    className="text-xs font-medium"
                  >
                    允许远程浏览的目录（可选）
                  </label>
                  <Input
                    id="ssh-browse-roots"
                    placeholder="逗号分隔，留空默认开放主目录与 /workspace、/data00"
                    className="font-mono text-xs"
                    value={browseRootsText}
                    disabled={busy}
                    onChange={(e) => setBrowseRootsText(e.target.value)}
                  />
                </div>
                <div className="flex items-center justify-between gap-3">
                  <div className="flex flex-col">
                    <span className="text-xs font-medium">
                      配置 systemd 用户常驻服务
                    </span>
                    <span className="text-[11px] text-muted-foreground">
                      远端支持时自动写入用户级 service，SSH 断开后 Agent 仍持续运行。
                    </span>
                  </div>
                  <Switch
                    aria-label="配置 systemd 用户常驻服务"
                    checked={installSystemd}
                    disabled={busy}
                    onCheckedChange={setInstallSystemd}
                  />
                </div>
                <div className="flex items-center justify-between gap-3">
                  <div className="flex flex-col">
                    <span className="text-xs font-medium">
                      强制重新编译并上传节点程序
                    </span>
                    <span className="text-[11px] text-muted-foreground">
                      忽略本地缓存二进制，从当前源码重新构建目标平台版本。
                    </span>
                  </div>
                  <Switch
                    aria-label="强制重新编译并上传节点程序"
                    checked={rebuildBinary}
                    disabled={busy}
                    onCheckedChange={setRebuildBinary}
                  />
                </div>
              </div>
            )}
          </div>

          {connecting && (
            <div className="flex items-center gap-2 rounded-lg border border-border bg-muted/40 px-3 py-2 text-xs text-muted-foreground">
              <Loader2 className="size-3.5 shrink-0 animate-spin" />
              <span>
                正在探测网络、部署远端 Lever 并完成原生通道接入（首次编译或上传可能需要数十秒）…
              </span>
            </div>
          )}

          {error && (
            <p
              role="alert"
              className="rounded-lg border border-destructive/30 bg-destructive/5 px-3 py-2 text-xs leading-relaxed text-destructive"
            >
              {error}
            </p>
          )}
        </div>

        <DialogFooter>
          <Button
            type="button"
            variant="outline"
            disabled={connecting}
            onClick={() => resetOnClose(false)}
          >
            取消
          </Button>
          <Button
            type="button"
            disabled={
              !trimmedHost ||
              busy ||
              (probe !== null && needsDeploy && !probe.binaryAvailable)
            }
            onClick={() => void handleConnect()}
          >
            {connecting ? (
              <Loader2 className="animate-spin" data-icon="inline-start" />
            ) : (
              <Server data-icon="inline-start" />
            )}
            {probe?.installed
              ? needsDeploy || rebuildBinary
                ? "升级并连接"
                : "直接连接"
              : "一键部署并连接"}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export function SSHDeviceControls({
  shared,
  nodeId,
  sshHost,
  remoteOs,
  remoteArch,
  remoteVersion,
  transport = "ssh",
  peerAddress,
  route,
  online,
  rttMs,
  lastError,
  canAdmin,
  localCloudReady = false,
  localRelayReady = false,
  onUpdated,
}: {
  shared: boolean;
  nodeId: string;
  sshHost?: string;
  remoteOs?: string;
  remoteArch?: string;
  remoteVersion?: string;
  transport?: ResolvedSSHTransport;
  peerAddress?: string;
  route?: string;
  online: boolean;
  rttMs?: number;
  lastError?: string;
  canAdmin: boolean;
  localCloudReady?: boolean;
  localRelayReady?: boolean;
  onUpdated: () => void;
}) {
  const qc = useQueryClient();
  const [sharing, setSharing] = useState(false);
  const [reconnecting, setReconnecting] = useState(false);
  const [waking, setWaking] = useState(false);
  const [upgrading, setUpgrading] = useState(false);
  const [deploying, setDeploying] = useState(false);
  const [ticketLoading, setTicketLoading] = useState(false);
  const [disablingLan, setDisablingLan] = useState(false);
  const [lanTicket, setLanTicket] = useState<AdminLANTicketResult | null>(null);
  const [lanErr, setLanErr] = useState("");
  const [copied, setCopied] = useState(false);

  const isSSHTunnel = transport === "ssh";
  const busy = reconnecting || waking || upgrading || deploying;
  const preferredNativeTransport: ResolvedSSHTransport = localCloudReady
    ? "cloud"
    : localRelayReady
      ? "relay"
      : "direct";

  const refreshAll = async () => {
    await Promise.all([
      qc.invalidateQueries({ queryKey: ["remote"] }),
      qc.invalidateQueries({ queryKey: ["remote", "ssh"] }),
      qc.invalidateQueries({ queryKey: ["remote", "nodes"] }),
      qc.invalidateQueries({ queryKey: ["remote", "cloud-status"] }),
      qc.invalidateQueries({ queryKey: ["nodes"] }),
    ]);
    onUpdated();
  };

  const handleSharing = async (enabled: boolean) => {
    setSharing(true);
    try {
      await localApi("/remote", { action: "ssh_share", id: nodeId, enabled });
      await refreshAll();
    } catch (e) {
      toast.error(e instanceof Error ? e.message : String(e));
    } finally {
      setSharing(false);
    }
  };

  const handleReconnect = async () => {
    setReconnecting(true);
    try {
      await localApi("/remote", {
        action: isSSHTunnel ? "ssh_reconnect" : "peer_reconnect",
        id: nodeId,
      });
      await refreshAll();
      toast.success(isSSHTunnel ? "已发起 SSH 隧道重连" : "已重新发起节点连接");
    } catch (e) {
      toast.error(e instanceof Error ? e.message : String(e));
    } finally {
      setReconnecting(false);
    }
  };

  const handleWake = async () => {
    setWaking(true);
    try {
      await localApi("/remote", { action: "ssh_wake", id: nodeId });
      await refreshAll();
      toast.success("已通过 SSH 唤醒远端 Lever 节点");
    } catch (e) {
      toast.error(e instanceof Error ? e.message : String(e));
    } finally {
      setWaking(false);
    }
  };

  const handleSwitchTransport = async (next: ResolvedSSHTransport) => {
    if (next === transport || busy) return;
    setUpgrading(true);
    try {
      const res = await localApi<SSHPeerConfig>("/remote", {
        action: "ssh_upgrade_transport",
        id: nodeId,
        transport: next,
      });
      await refreshAll();
      const label = res?.transport
        ? TRANSPORT_LABEL[res.transport]
        : TRANSPORT_LABEL[next];
      toast.success(`已切换为「${label}」通信`);
    } catch (e) {
      toast.error(e instanceof Error ? e.message : String(e));
    } finally {
      setUpgrading(false);
    }
  };

  const handleDeploy = async () => {
    setDeploying(true);
    try {
      const res = await localApi<{ remoteVersion?: string }>("/remote", {
        action: "ssh_deploy",
        id: nodeId,
      });
      await refreshAll();
      toast.success(
        res?.remoteVersion
          ? `远端节点已更新至 ${res.remoteVersion}`
          : "远端节点已更新并重启",
      );
    } catch (e) {
      toast.error(e instanceof Error ? e.message : String(e));
    } finally {
      setDeploying(false);
    }
  };

  const handleIssueMobileLAN = async () => {
    setTicketLoading(true);
    setLanErr("");
    try {
      const res = await localApi<AdminLANTicketResult>(
        nodePath(nodeId, "/admin/lan-ticket"),
        {},
        "POST",
      );
      setLanTicket(res);
    } catch (e) {
      setLanErr(e instanceof Error ? e.message : String(e));
    } finally {
      setTicketLoading(false);
    }
  };

  const handleDisableMobileLAN = async () => {
    setDisablingLan(true);
    setLanErr("");
    try {
      await localApi(nodePath(nodeId, "/admin/lan-disable"), {}, "POST");
      setLanTicket(null);
      toast.success("已关闭远端内网监听端口");
    } catch (e) {
      setLanErr(e instanceof Error ? e.message : String(e));
    } finally {
      setDisablingLan(false);
    }
  };

  const copyLink = async (text: string) => {
    try {
      await copyTextToClipboard(text);
      setCopied(true);
      toast.success("已复制直连配对链接");
      setTimeout(() => setCopied(false), 1800);
    } catch {
      toast.error("复制失败");
    }
  };

  const liveRouteLabel =
    route === "lan"
      ? "直连"
      : route === "relay"
        ? transport === "relay"
          ? "独立中继"
          : "云端中继"
        : route === "ssh"
          ? "SSH 隧道"
          : TRANSPORT_LABEL[transport];

  const remoteRelayValue: ResolvedSSHTransport = localCloudReady
    ? "cloud"
    : localRelayReady
      ? "relay"
      : transport === "relay"
        ? "relay"
        : "cloud";

  return (
    <div className="flex flex-col gap-3">
      <div className="flex flex-col gap-2.5 rounded-xl border border-border bg-muted/25 p-3.5 text-xs">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-1.5">
            <span className="font-medium text-foreground">
              {isSSHTunnel ? "SSH 隧道连接" : "Lever 原生连接（SSH 运维）"}
            </span>
            <Badge variant="outline" className="text-[10.5px]">
              {TRANSPORT_LABEL[transport]}
            </Badge>
          </div>
          <Badge variant={online ? "secondary" : "outline"}>
            <span
              className={`size-1.5 rounded-full ${
                online ? "bg-emerald-500" : "bg-muted-foreground/50"
              }`}
            />
            {online
              ? rttMs && rttMs > 0
                ? `${liveRouteLabel} · ${rttMs}ms`
                : liveRouteLabel
              : "未连接"}
          </Badge>
        </div>

        <div className="flex flex-col gap-1 text-muted-foreground">
          {sshHost && (
            <div>
              SSH 入口：<code className="font-mono text-foreground">{sshHost}</code>
            </div>
          )}
          {!isSSHTunnel && peerAddress && !peerAddress.startsWith("relay://") && (
            <div>
              直连地址：
              <code className="font-mono text-foreground">{peerAddress}</code>
            </div>
          )}
          {(remoteOs || remoteArch || remoteVersion) && (
            <div>
              环境：
              {[
                remoteOs && remoteArch ? `${remoteOs}/${remoteArch}` : remoteOs,
                remoteVersion ? `Lever ${remoteVersion}` : "",
              ]
                .filter(Boolean)
                .join(" · ")}
            </div>
          )}
        </div>

        <div className="flex flex-col gap-1.5 pt-0.5">
          <div className="flex items-center justify-between gap-2">
            <span className="text-[11.5px] font-medium text-muted-foreground">
              通信方式
            </span>
            {isSSHTunnel && (
              <Button
                type="button"
                variant="outline"
                size="xs"
                disabled={busy}
                onClick={() =>
                  void handleSwitchTransport(preferredNativeTransport)
                }
              >
                {upgrading ? (
                  <Loader2 className="size-3 animate-spin" data-icon="inline-start" />
                ) : (
                  <ArrowUpRight className="size-3" data-icon="inline-start" />
                )}
                升级为 {TRANSPORT_LABEL[preferredNativeTransport]}
              </Button>
            )}
          </div>
          <ToggleGroup
            type="single"
            variant="segmented"
            size="sm"
            className="w-full"
            value={transport}
            onValueChange={(v) => {
              if (
                v === "cloud" ||
                v === "relay" ||
                v === "direct" ||
                v === "ssh"
              ) {
                void handleSwitchTransport(v);
              }
            }}
          >
            <ToggleGroupItem
              value={remoteRelayValue}
              className="flex-1"
              disabled={busy || (!localCloudReady && !localRelayReady && transport !== "cloud" && transport !== "relay")}
            >
              {localCloudReady || transport === "cloud"
                ? "Cloud"
                : localRelayReady || transport === "relay"
                  ? "独立中继"
                  : "云端/中继"}
            </ToggleGroupItem>
            <ToggleGroupItem
              value="direct"
              className="flex-1"
              disabled={busy}
            >
              内网直连
            </ToggleGroupItem>
            <ToggleGroupItem value="ssh" className="flex-1" disabled={busy}>
              SSH 隧道
            </ToggleGroupItem>
          </ToggleGroup>
        </div>

        {(isSSHTunnel || shared) && (canAdmin || shared) && (
          <SSHSharingSwitch
            checked={shared}
            disabled={sharing || busy || (!shared && !online)}
            onChange={(value) => void handleSharing(value)}
          />
        )}
        {lastError && (
          <p className="rounded-md bg-destructive/10 px-2.5 py-1.5 text-[11.5px] text-destructive">
            {lastError}
          </p>
        )}
        <div className="flex flex-wrap items-center gap-2 pt-1">
          {!isSSHTunnel && (
            <Button
              type="button"
              variant="outline"
              size="sm"
              disabled={busy}
              onClick={() => void handleWake()}
            >
              {waking ? (
                <Loader2 className="animate-spin" data-icon="inline-start" />
              ) : (
                <Terminal data-icon="inline-start" />
              )}
              SSH 唤醒
            </Button>
          )}
          <Button
            type="button"
            variant="outline"
            size="sm"
            disabled={busy}
            onClick={() => void handleReconnect()}
          >
            {reconnecting ? (
              <Loader2 className="animate-spin" data-icon="inline-start" />
            ) : (
              <RefreshCw data-icon="inline-start" />
            )}
            重新连接
          </Button>
          <Button
            type="button"
            variant="outline"
            size="sm"
            disabled={busy}
            onClick={() => void handleDeploy()}
          >
            {deploying ? (
              <Loader2 className="animate-spin" data-icon="inline-start" />
            ) : (
              <Upload data-icon="inline-start" />
            )}
            更新节点
          </Button>
        </div>
      </div>

      {canAdmin && transport !== "cloud" && (
        <div className="flex flex-col gap-2.5 rounded-xl border border-border bg-muted/20 p-3.5 text-xs">
          <div className="flex flex-col gap-0.5">
            <div className="flex items-center gap-1.5 text-[13px] font-medium text-foreground">
              <QrCode className="size-3.5 text-muted-foreground" />
              手机办公网 / VPN 直连
            </div>
            <p className="text-muted-foreground">
              不经过云端，按需开启该主机内网 TLS 直连监听并签发 10 分钟一次性配对码，供同办公网或
              VPN 下的手机 Lever App 扫码直连。
            </p>
          </div>

          {lanErr && (
            <p role="alert" className="text-destructive">
              {lanErr}
            </p>
          )}

          {lanTicket ? (
            <div className="flex flex-col items-center gap-3 pt-1">
              <div className="rounded-xl border border-border bg-white p-3 shadow-xs">
                <QRCodeSVG value={lanTicket.link} size={160} marginSize={1} />
              </div>
              <div className="flex flex-col items-center gap-1 text-center">
                <div className="flex items-center gap-2">
                  <span className="font-mono text-sm font-semibold tracking-wider tabular-nums">
                    {lanTicket.code}
                  </span>
                  <Badge variant="outline" className="tabular-nums">
                    {new Date(lanTicket.expires * 1000).toLocaleTimeString()} 失效
                  </Badge>
                </div>
                <span className="font-mono text-[11px] text-muted-foreground">
                  {lanTicket.lan}
                </span>
              </div>
              <div className="flex w-full flex-wrap items-center gap-2">
                <Button
                  type="button"
                  size="sm"
                  className="flex-1"
                  onClick={() => void copyLink(lanTicket.link)}
                >
                  {copied ? (
                    <Check data-icon="inline-start" />
                  ) : (
                    <Copy data-icon="inline-start" />
                  )}
                  复制直连链接
                </Button>
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  disabled={ticketLoading}
                  onClick={() => void handleIssueMobileLAN()}
                >
                  <RefreshCw data-icon="inline-start" />
                  刷新
                </Button>
                <Button
                  type="button"
                  variant="ghost"
                  size="sm"
                  disabled={disablingLan}
                  onClick={() => void handleDisableMobileLAN()}
                >
                  <ShieldOff data-icon="inline-start" />
                  关闭监听
                </Button>
              </div>
            </div>
          ) : (
            <div className="flex flex-wrap items-center gap-2">
              <Button
                type="button"
                variant="outline"
                size="sm"
                disabled={!online || ticketLoading}
                onClick={() => void handleIssueMobileLAN()}
              >
                {ticketLoading ? (
                  <Loader2 className="animate-spin" data-icon="inline-start" />
                ) : (
                  <QrCode data-icon="inline-start" />
                )}
                生成手机直连码
              </Button>
              <Button
                type="button"
                variant="ghost"
                size="sm"
                disabled={!online || disablingLan}
                onClick={() => void handleDisableMobileLAN()}
              >
                <ShieldOff data-icon="inline-start" />
                关闭内网监听
              </Button>
            </div>
          )}
        </div>
      )}
    </div>
  );
}
