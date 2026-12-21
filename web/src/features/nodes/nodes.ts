import type { QueryClient } from "@tanstack/react-query";
import { localApi } from "@/api/client";
import type {
  NodeDescriptor,
  NodeOverview as PeerNodeOverview,
} from "@/api/hub.gen";

export interface NodeDiagnostics {
  accessMode?: string;
  cloudManaged?: boolean;
  lastRoute?: string;
  disconnectStage?: string;
  disconnectReason?: string;
  lastSeenAt?: string;
  lastSyncedAt?: string;
  sshHost?: string;
  canWakeSsh?: boolean;
}

export interface NodeOverview extends PeerNodeOverview, NodeDiagnostics {
  route?: string;
  rttMs?: number;
}

const ROUTE_DISPLAY_LABEL: Record<string, string> = {
  via: "SSH 共享",
  ssh: "SSH 直连",
  lan: "局域网直连",
  lan_only: "内网直连",
  relay: "云端中继",
  standalone_relay: "独立中继",
  cloud: "云端中继",
  cloud_lan: "云端 / 局域网",
};

export function resolveRouteDisplayLabel(opts: {
  route?: string;
  accessMode?: string;
  lastRoute?: string;
}): string {
  const mode = (opts.accessMode ?? "").trim().toLowerCase();
  const route = (opts.route ?? "").trim().toLowerCase();
  const last = (opts.lastRoute ?? "").trim().toLowerCase();
  if (route === "via" || mode === "via") return "SSH 共享";
  if (route === "ssh" || mode === "ssh") return "SSH 直连";
  if (route === "lan") {
    return mode === "lan_only" ? "内网直连" : "局域网直连";
  }
  if (route === "relay") {
    return mode === "relay" || mode === "standalone_relay"
      ? "独立中继"
      : "云端中继";
  }
  if (mode === "cloud" || mode === "cloud_lan") return "云端中继";
  if (mode === "relay" || mode === "standalone_relay") return "独立中继";
  if (mode === "lan" || mode === "lan_only") return "内网直连";
  if (last && ROUTE_DISPLAY_LABEL[last]) return ROUTE_DISPLAY_LABEL[last];
  return "远程连接";
}

export function formatDisconnectSummary(opts: {
  accessMode?: string;
  route?: string;
  lastRoute?: string;
  disconnectStage?: string;
  disconnectReason?: string;
  reconnecting?: boolean;
  canWakeSsh?: boolean;
}): { headline: string; detail?: string } {
  if (opts.reconnecting) {
    return { headline: "正在自动重连，当前显示只读缓存" };
  }
  if (opts.accessMode === "via" || opts.lastRoute === "via") {
    return { headline: "共享连接已断开，请检查中转设备和 SSH 连接" };
  }
  const stage = (opts.disconnectStage ?? "").trim().toLowerCase();
  const reason = (opts.disconnectReason ?? "").trim();
  const mode = (opts.accessMode ?? "").trim().toLowerCase();
  switch (stage) {
    case "cloud_auth_expired":
      return {
        headline: "云端登录已过期，请重新登录 Lever Cloud",
        detail: reason || undefined,
      };
    case "cloud_unreachable":
      return {
        headline: "本机暂时无法连接云端控制面，正在重试",
        detail: reason || undefined,
      };
    case "relay_timeout":
      return { headline: "等待目标电脑响应超时，请检查两端网络后重试" };
    case "relay_unreachable":
      return {
        headline:
          mode === "standalone_relay"
            ? "本机与独立中继连接断开"
            : "本机与云端中继连接断开",
        detail: reason || undefined,
      };
    case "host_offline":
      return {
        headline: opts.canWakeSsh
          ? "已连上中继，远端 Lever 节点未运行，可点击「SSH 唤醒」拉起"
          : "已连上中继，目标设备离线或未启动 Lever",
        detail: reason || undefined,
      };
    case "lan_unreachable":
      return {
        headline: opts.canWakeSsh
          ? "内网直连不可达，可重试或点击「SSH 唤醒」刷新地址"
          : "局域网无法连接目标电脑",
        detail: reason || undefined,
      };
    case "ssh_unreachable":
      return {
        headline: "SSH 隧道连接已断开",
        detail: reason || undefined,
      };
    default:
      if (mode === "cloud" || mode === "cloud_lan") {
        return {
          headline: "云端连接已断开，当前显示只读缓存",
          detail: reason || undefined,
        };
      }
      if (mode === "relay" || mode === "standalone_relay") {
        return {
          headline: "中继连接已断开，当前显示只读缓存",
          detail: reason || undefined,
        };
      }
      if (mode === "ssh" || opts.route === "ssh") {
        return {
          headline: "SSH 连接已断开，当前显示只读缓存",
          detail: reason || undefined,
        };
      }
      return {
        headline: "节点离线，当前为只读缓存",
        detail: reason || undefined,
      };
  }
}
export const nodeAgentKey = (nodeId: string, agentId: string) =>
  `node/${nodeId}/${agentId}`;
export const nodePath = (id: string, path: string) =>
  `/nodes/${encodeURIComponent(id)}${path}`;

export const nodeApi = <T>(
  id: string,
  path: string,
  body?: unknown,
  method?: string,
  signal?: AbortSignal,
) => localApi<T>(nodePath(id, path), body, method, signal);

export const canUsePeerChat = (n: NodeDescriptor) =>
  n.features?.includes("peer_v1") &&
  ["chat", "workspace", "admin"].includes(n.accessLevel);

export const canUseFiles = (n: NodeDescriptor) =>
  n.features?.includes("fs_v1") &&
  ["workspace", "admin"].includes(n.accessLevel);

export function clearNodeState(id: string, client: QueryClient) {
  client.removeQueries({ queryKey: ["node", id] });
  client.removeQueries({
    queryKey: ["activity-detail"],
    predicate: ({ queryKey }) =>
      typeof queryKey[1] === "string" &&
      queryKey[1].startsWith(nodePath(id, "/")),
  });
  for (const key of Object.keys(sessionStorage))
    if (key.startsWith(`lever:node:${id}:`)) sessionStorage.removeItem(key);
}
