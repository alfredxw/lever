import { useQuery, type QueryClient } from "@tanstack/react-query";
import { clientApi } from "@/api/client";
import type { Root } from "@/api/types.gen";
import { scopeParams } from "@/features/worktrees/scope";

export function useGitRoots(
  agentId: string | undefined,
  roots: Root[] | undefined,
  sessionId?: string,
  nodeId?: string,
  queryClient?: QueryClient,
) {
  const rootsKey =
    !sessionId && roots?.length
      ? roots.map((r) => `${r.id}:${r.path}`).join("\0")
      : undefined;
  return useQuery(
    {
      queryKey: [
        "git-roots",
        nodeId ? [nodeId, agentId] : agentId,
        sessionId,
        rootsKey,
      ],
      queryFn: ({ client, signal }) =>
        clientApi<Root[]>(
          client,
          `${nodeId ? "/nodes/" + encodeURIComponent(nodeId) : ""}/agents/${encodeURIComponent(agentId!)}/git-roots?${new URLSearchParams(scopeParams(sessionId))}`,
          undefined,
          "GET",
          signal,
        ),
      enabled: !!agentId && (!!sessionId || !!roots?.length),
      staleTime: 60_000,
      refetchOnWindowFocus: true,
    },
    queryClient,
  );
}
