import { useMemo } from "react";
import { useQueries, useQuery } from "@tanstack/react-query";
import { clientApi } from "@/api/client";
import {
  useHost,
  type HostId,
  type HostRegistry,
} from "@/api/hostContext";
import type { ScriptDecision } from "@/api/types.gen";

export function usePendingScriptDecisions(enabled = true) {
  const host = useHost();
  const online = host.capabilities.online;
  return useQuery({
    queryKey: ["script-decisions", host.id],
    queryFn: ({ client, signal }) =>
      clientApi<ScriptDecision[]>(
        client,
        "/script/decisions?status=pending",
        undefined,
        "GET",
        signal,
      ),
    enabled: enabled && online,
    staleTime: 30_000,
    refetchInterval: enabled && online ? 120_000 : false,
    retry: false,
  });
}

export function useAllPendingScriptDecisions(
  registry: HostRegistry,
  enabled = true,
): ReadonlyMap<HostId, readonly ScriptDecision[]> {
  const eligibleHosts = useMemo(
    () =>
      registry.hosts.filter(
        (host) =>
          host.capabilities.online &&
          (!host.isRemote || host.node?.accessLevel === "admin"),
      ),
    [registry.hosts],
  );

  const results = useQueries({
    queries: eligibleHosts.map((host) => ({
      queryKey: ["script-decisions", host.id] as const,
      queryFn: ({ signal }: { signal: AbortSignal }) =>
        host.api<ScriptDecision[]>(
          "/script/decisions?status=pending",
          undefined,
          "GET",
          signal,
        ),
      enabled,
      staleTime: 30_000,
      refetchInterval: enabled ? 120_000 : false,
      retry: false,
    })),
  });

  const depsKey = results.map((r) => r.dataUpdatedAt).join(",");
  return useMemo(() => {
    void depsKey;
    const map = new Map<HostId, readonly ScriptDecision[]>();
    eligibleHosts.forEach((host, idx) => {
      const data = results[idx]?.data;
      if (data?.length) map.set(host.id, data);
    });
    return map;
  }, [eligibleHosts, depsKey]);
}
