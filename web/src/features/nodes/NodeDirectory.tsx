import { useEffect, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { RefreshCw, Server, Terminal, WifiOff } from "lucide-react";
import { localApi } from "@/api/client";
import type { NodeDescriptor } from "@/api/hub.gen";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  formatDisconnectSummary,
  resolveRouteDisplayLabel,
  type NodeDiagnostics,
  type NodeOverview,
} from "./nodes";

const directoryKey = ["remote", "nodes"] as const;

const ACCESS_LABEL: Record<string, string> = {
  admin: "管理权限",
  workspace: "工作区权限",
  chat: "仅对话",
};

export function useNodeDirectory(enabled = true) {
  // Topology discovery (new/removed/online/offline/route) receives realtime
  // `node-overview` pushes over local:overview; keep an adaptive fallback poll
  // (5s while any peer is offline/reconnecting, 15s when all peers are healthy).
  return useQuery({
    queryKey: directoryKey,
    queryFn: () => localApi<NodeOverview[]>("/nodes"),
    enabled,
    refetchInterval: (query) => {
      if (!enabled) return false;
      const entries = query.state.data;
      if (!entries) return 5000;
      const hasOffline = entries.some((entry) => !entry.node.online);
      return hasOffline ? 5000 : 15_000;
    },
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
  diagnostics,
  reconnecting: hostReconnecting = false,
  onReconnect,
  onWakeSSH,
}: {
  node: NodeDescriptor;
  route?: string;
  diagnostics?: NodeDiagnostics;
  reconnecting?: boolean;
  onReconnect?: () => Promise<void>;
  onWakeSSH?: () => Promise<void>;
}) {
  const [reconnecting, setReconnecting] = useState(false);
  const [waking, setWaking] = useState(false);
  // Grace period suppresses layout-shifting offline banners during brief 1-2s
  // reconnect blips while surfacing confirmed offline/draining states immediately.
  const transientReconnect = !node.online && !node.draining && hostReconnecting;
  const [graceElapsed, setGraceElapsed] = useState(!transientReconnect);
  useEffect(() => {
    if (!transientReconnect) {
      setGraceElapsed(true);
      return;
    }
    setGraceElapsed(false);
    const timer = setTimeout(() => setGraceElapsed(true), 2500);
    return () => clearTimeout(timer);
  }, [transientReconnect]);
  if (node.online && !node.draining) return null;
  if (transientReconnect && !graceElapsed) return null;
  const routeLabel = resolveRouteDisplayLabel({
    route,
    accessMode: diagnostics?.accessMode,
    lastRoute: diagnostics?.lastRoute,
  });
  const accessLabel = ACCESS_LABEL[node.accessLevel] ?? node.accessLevel;
  const offline = !node.online;
  const diagnosis = formatDisconnectSummary({
    accessMode: diagnostics?.accessMode,
    route,
    lastRoute: diagnostics?.lastRoute,
    disconnectStage: diagnostics?.disconnectStage,
    disconnectReason: diagnostics?.disconnectReason,
    reconnecting: hostReconnecting || reconnecting || waking,
    canWakeSsh: diagnostics?.canWakeSsh,
  });
  const showWakeSSH =
    offline &&
    Boolean(diagnostics?.canWakeSsh) &&
    diagnostics?.accessMode !== "ssh" &&
    route !== "ssh" &&
    Boolean(onWakeSSH);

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
          <span
            className="truncate text-[11px] text-amber-700 dark:text-amber-300"
            title={diagnosis.detail || diagnosis.headline}
          >
            · {diagnosis.headline}
          </span>
        )}
        {!offline && node.draining && (
          <span className="truncate text-[11px] text-amber-700 dark:text-amber-300">
            · 暂停接单
          </span>
        )}
      </div>

      <div className="flex shrink-0 items-center gap-1.5">
        {showWakeSSH && onWakeSSH && (
          <Button
            type="button"
            size="xs"
            variant="outline"
            disabled={waking || reconnecting}
            onClick={async () => {
              setWaking(true);
              try {
                await onWakeSSH();
              } finally {
                setWaking(false);
              }
            }}
          >
            <Terminal className="size-3" data-icon="inline-start" />
            {waking ? "唤醒中…" : "SSH 唤醒"}
          </Button>
        )}
        {offline && onReconnect && (
          <Button
            type="button"
            size="xs"
            variant="outline"
            disabled={reconnecting || waking}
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
              className={`size-3 ${reconnecting || hostReconnecting ? "animate-spin" : ""}`}
              data-icon="inline-start"
            />
            {reconnecting ? "重连中…" : "重新连接"}
          </Button>
        )}
      </div>
    </div>
  );
}
