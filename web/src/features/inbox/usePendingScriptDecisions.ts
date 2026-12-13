import { useQuery } from "@tanstack/react-query";
import { api, getPeerNode } from "@/api/client";
import type { ScriptDecision } from "@/api/types.gen";

export function usePendingScriptDecisions(enabled = true) {
  const peer = getPeerNode();
  const nodeKey = peer?.nodeId ?? "local";
  const online = peer ? peer.node.online : true;
  return useQuery({
    queryKey: ["script-decisions", nodeKey],
    queryFn: () => api<ScriptDecision[]>("/script/decisions?status=pending"),
    enabled: enabled && online,
    refetchInterval: enabled && online ? 30_000 : false,
    retry: false,
  });
}
