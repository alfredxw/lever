import { useQuery } from "@tanstack/react-query";
import { clientApi } from "@/api/client";
import type { GitRootSummary, Root } from "@/api/types.gen";
import { scopeParams } from "@/features/worktrees/scope";

export {
  formatCompactCommitTime,
  summarizeGitRoots,
  type DiffTarget,
} from "./gitSummary";

export function useGitSummary(
  agentId: string | undefined,
  roots: Root[] | undefined,
  sessionId: string | undefined,
  enabled: boolean,
) {
  return useQuery({
    queryKey: [
      "git-summary",
      agentId,
      sessionId ?? "",
      sessionId ? undefined : roots,
    ],
    queryFn: ({ client, signal }) =>
      clientApi<GitRootSummary[]>(
        client,
        `/agents/${encodeURIComponent(agentId!)}/git-summary?${new URLSearchParams(scopeParams(sessionId))}`,
        undefined,
        "GET",
        signal,
      ),
    enabled: enabled && !!agentId && (!!sessionId || !!roots?.length),
    staleTime: 30_000,
    refetchOnWindowFocus: true,
  });
}
