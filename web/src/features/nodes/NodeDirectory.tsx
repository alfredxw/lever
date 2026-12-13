import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { RefreshCw, Server, WifiOff } from "lucide-react";
import { localApi } from "@/api/client";
import type { NodeDescriptor } from "@/api/hub.gen";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import type { NodeOverview } from "./nodes";

const directoryKey = ["remote", "nodes"] as const;

const ROUTE_LONG_LABEL: Record<string, string> = {
  ssh: "SSH 直连",
  lan: "局域网直连",
  relay: "经中继连接",
  hub: "经 Hub 连接",
};

const ACCESS_LABEL: Record<string, string> = {
  admin: "管理权限",
  workspace: "工作区权限",
  chat: "仅对话",
};

export function useNodeDirectory(enabled = true) {
  // Topology discovery (new/removed/online/offline/route) polls /api/nodes.
  // Live Agent/chat/run updates for each online peer flow directly through its
  // HostConnectionObserver realtime stream without re-fetching all peers here.
  return useQuery({
    queryKey: directoryKey,
    queryFn: () => localApi<NodeOverview[]>("/nodes"),
    enabled,
    refetchInterval: enabled ? 5000 : false,
  });
}

export interface RemoteOpenTarget {
  agentId: string;
  chatId?: string;
  topicId?: string;
  newChat?: boolean;
}

export function RemoteWorkbenchBanner({
  node,
  route,
  onReconnect,
}: {
  node: NodeDescriptor;
  route?: string;
  onReconnect?: () => Promise<void>;
}) {
  const [reconnecting, setReconnecting] = useState(false);
  if (node.online && !node.draining) return null;
  const routeLabel = route ? (ROUTE_LONG_LABEL[route] ?? route) : "远程连接";
  const accessLabel = ACCESS_LABEL[node.accessLevel] ?? node.accessLevel;
  const offline = !node.online;

  return (
    <div className="flex shrink-0 items-center justify-between gap-2 border-b border-amber-500/30 bg-amber-500/10 px-3 py-1 text-xs text-foreground">
      <div className="flex min-w-0 items-center gap-2">
        {offline ? (
          <WifiOff className="size-3.5 shrink-0 text-amber-600 dark:text-amber-400" />
        ) : (
          <Server className="size-3.5 shrink-0 text-muted-foreground" />
        )}
        <span className="truncate font-medium text-foreground">
          {node.name}
        </span>
        <Badge variant="outline" className="h-4.5 px-1.5 text-[10.5px]">
          {routeLabel}
        </Badge>
        {accessLabel && (
          <span className="hidden text-[11px] sm:inline">· {accessLabel}</span>
        )}
        {offline && (
          <span className="truncate text-[11px] text-amber-700 dark:text-amber-300">
            · 节点离线，当前为只读缓存
          </span>
        )}
        {!offline && node.draining && (
          <span className="truncate text-[11px] text-amber-700 dark:text-amber-300">
            · 暂停接单
          </span>
        )}
      </div>

      <div className="flex shrink-0 items-center gap-1.5">
        {offline && route === "ssh" && onReconnect && (
          <Button
            type="button"
            size="xs"
            variant="outline"
            disabled={reconnecting}
            onClick={async () => {
              setReconnecting(true);
              try {
                await onReconnect();
              } finally {
                setReconnecting(false);
              }
            }}
          >
            <RefreshCw
              className={`size-3 ${reconnecting ? "animate-spin" : ""}`}
              data-icon="inline-start"
            />
            重新连接
          </Button>
        )}
      </div>
    </div>
  );
}
