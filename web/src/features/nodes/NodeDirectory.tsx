import { useEffect, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
  LoaderCircle,
  RefreshCw,
  Server,
  Terminal,
  WifiOff,
} from "lucide-react";
import { localApi } from "@/api/client";
import { subscribeChannel } from "@/api/realtime";
import type { NodeDescriptor } from "@/api/hub.gen";
import type { Event as LeverEvent } from "@/api/types.gen";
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
  const client = useQueryClient();
  const directory = useQuery({
    queryKey: directoryKey,
    queryFn: () => localApi<NodeOverview[]>("/nodes"),
    enabled,
    refetchInterval: enabled ? 5000 : false,
  });
  const onlineNodeKey = enabled
    ? (directory.data ?? [])
        .filter(({ node }) => node.online)
        .map(({ node }) => node.nodeId)
        .sort()
        .join(",")
    : "";
  useEffect(() => {
    if (!onlineNodeKey) return;
    const nodeIds = onlineNodeKey.split(",").filter(Boolean);
    let refreshTimer: ReturnType<typeof setTimeout> | undefined;
    const scheduleDirectoryRefresh = () => {
      if (refreshTimer) return;
      refreshTimer = setTimeout(() => {
        refreshTimer = undefined;
        void client.invalidateQueries({ queryKey: directoryKey });
      }, 250);
    };
    const handleEvent = (e: LeverEvent) => {
      if (!e || typeof e !== "object") return;
      if (e.type === "conversation-read" && e.readSequence) {
        const read = e.readSequence;
        client.setQueryData<NodeOverview[]>(directoryKey, (entries) =>
          entries?.map((v) => {
            if (v.node.nodeId !== e.nodeId) return v;
            const conversations = (v.conversations ?? []).map((c) =>
              c.id === e.sessionId
                ? { ...c, readSequence: Math.max(c.readSequence ?? 0, read) }
                : c,
            );
            return { ...v, conversations };
          }),
        );
        return;
      }
      if (
        e.type === "reset" ||
        e.type === "run" ||
        e.type === "request" ||
        e.type === "chats" ||
        e.type === "agents" ||
        e.type === "topic-created" ||
        e.type === "conversation-title"
      ) {
        scheduleDirectoryRefresh();
      }
    };
    const unsubs = nodeIds.map((nodeId) =>
      subscribeChannel<LeverEvent>("/api/realtime", `node:${nodeId}:overview`, {
        onMessage: handleEvent,
        onGap: scheduleDirectoryRefresh,
      }),
    );
    return () => {
      for (const stop of unsubs) stop();
      if (refreshTimer) clearTimeout(refreshTimer);
    };
  }, [onlineNodeKey, client]);
  return directory;
}

export interface RemoteOpenTarget {
  agentId: string;
  chatId?: string;
  topicId?: string;
  newChat?: boolean;
}

/**
 * Slim status bar at the top of the Desktop workbench when operating on a
 * remote/Devbox node, giving clear context and offline reconnect action.
 */
export function RemoteWorkbenchBanner({
  node,
  route,
  rttMs,
  onReconnect,
  onReturnLocal,
}: {
  node: NodeDescriptor;
  route?: string;
  rttMs?: number;
  onReconnect?: () => Promise<void>;
  onReturnLocal: () => void;
}) {
  const [reconnecting, setReconnecting] = useState(false);
  const routeLabel = route ? ROUTE_LONG_LABEL[route] ?? route : "远程连接";
  const accessLabel = ACCESS_LABEL[node.accessLevel] ?? node.accessLevel;
  const offline = !node.online;

  return (
    <div
      className={`flex shrink-0 items-center justify-between gap-2 border-b px-3 py-1 text-xs ${
        offline
          ? "border-amber-500/30 bg-amber-500/10 text-foreground"
          : "border-border/70 bg-muted/30 text-muted-foreground"
      }`}
    >
      <div className="flex min-w-0 items-center gap-2">
        {offline ? (
          <WifiOff className="size-3.5 shrink-0 text-amber-600 dark:text-amber-400" />
        ) : route === "ssh" ? (
          <Terminal className="size-3.5 shrink-0 text-muted-foreground" />
        ) : (
          <Server className="size-3.5 shrink-0 text-muted-foreground" />
        )}
        <span className="truncate font-medium text-foreground">
          {node.name}
        </span>
        <Badge variant="outline" className="h-4.5 px-1.5 text-[10.5px]">
          {routeLabel}
        </Badge>
        {!offline && rttMs && rttMs > 0 ? (
          <span className="tabular-nums text-[11px]">{rttMs}ms</span>
        ) : null}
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
        <Button
          type="button"
          size="xs"
          variant="ghost"
          onClick={onReturnLocal}
        >
          切回本机
        </Button>
      </div>
    </div>
  );
}
