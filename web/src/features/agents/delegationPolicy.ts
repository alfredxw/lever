import { useMutation, useQuery } from "@tanstack/react-query";
import { clientApi } from "@/api/client";
import { useHost } from "@/api/hostContext";
import type { DelegationSettings, RemoteAgentTarget } from "@/api/types.gen";

export {
  allowsRemoteDelegation,
  canAcceptDelegations,
  defaultDelegationSettings,
  delegationChatModes,
  delegationVisibilities,
  delegationWaitModes,
  effectiveDelegationChatMode,
  effectiveDelegationPolicy,
  effectiveDelegationVisibility,
  effectiveDelegationWaitMode,
  effectiveGlobalDelegationWaitMode,
  effectiveMaxDelegationDepth,
} from "./delegationPolicyModel";

export function useDelegationSettings(enabled = true) {
  return useQuery({
    queryKey: ["delegation-settings"],
    queryFn: ({ client, signal }) =>
      clientApi<DelegationSettings>(
        client,
        "/settings/delegation",
        undefined,
        undefined,
        signal,
      ),
    enabled,
  });
}

export function useSaveDelegationSettings() {
  const host = useHost();
  return useMutation({
    mutationFn: (settings: DelegationSettings) =>
      host.api<DelegationSettings>("/settings/delegation", settings, "PUT"),
    onSuccess: (saved) => {
      host.client.setQueryData(["delegation-settings"], saved);
      void host.client.invalidateQueries({ queryKey: ["overview"] });
    },
  });
}

export function useRemoteDelegationTargets({
  chatId,
  agentId,
  enabled = true,
}: {
  chatId?: string;
  agentId?: string;
  enabled?: boolean;
} = {}) {
  return useQuery({
    queryKey: ["remote-delegation-targets", chatId ?? "", agentId ?? ""],
    queryFn: ({ client, signal }) => {
      const params = new URLSearchParams();
      if (chatId) params.set("chatId", chatId);
      if (agentId) params.set("agentId", agentId);
      const query = params.toString();
      return clientApi<RemoteAgentTarget[]>(
        client,
        `/delegation/remote-targets${query ? `?${query}` : ""}`,
        undefined,
        "GET",
        signal,
      );
    },
    enabled,
    staleTime: 10_000,
    retry: false,
  });
}
