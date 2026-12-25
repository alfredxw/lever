import { useEffect, useMemo, useRef, useState } from "react";
import { QueryObserver, useQuery } from "@tanstack/react-query";
import { clientApi } from "@/api/client";
import {
  useHost,
  type HostId,
  type HostRegistry,
  type HostRuntime,
} from "@/api/hostContext";
import type { ScriptDecision } from "@/api/types.gen";

const EMPTY_DECISIONS_BY_HOST: ReadonlyMap<
  HostId,
  readonly ScriptDecision[]
> = new Map();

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

function isScriptDecisionEligible(host: HostRuntime): boolean {
  return (
    host.capabilities.online &&
    (!host.isRemote || host.node?.accessLevel === "admin")
  );
}

/**
 * Observes pending script decisions directly on each host's isolated
 * `host.client` so realtime `script-decision` events, `reset` / WS reconnect
 * invalidations, offline->online transitions, and Cloud Web `defaultCloudHost`
 * switches all sync immediately without lagging behind the 120s poll interval.
 */
export function useAllPendingScriptDecisions(
  registry: HostRegistry,
  enabled = true,
): ReadonlyMap<HostId, readonly ScriptDecision[]> {
  const [metaVersion, setMetaVersion] = useState(0);
  const [dataVersion, setDataVersion] = useState(0);

  useEffect(() => {
    const unsubs = registry.hosts.map((host) =>
      host.subscribeMeta(() => setMetaVersion((v) => v + 1)),
    );
    return () => {
      for (const unsub of unsubs) unsub();
    };
  }, [registry.hosts]);

  const eligibleHosts = useMemo(() => {
    void metaVersion;
    return registry.hosts.filter(isScriptDecisionEligible);
  }, [registry.hosts, metaVersion]);

  const observersRef = useRef(
    new Map<
      HostId,
      {
        host: HostRuntime;
        observer: QueryObserver<ScriptDecision[]>;
        unsubscribe: () => void;
      }
    >(),
  );
  const seenOfflineRef = useRef(new Set<HostId>());

  useEffect(() => {
    const activeIds = new Set(enabled ? eligibleHosts.map((h) => h.id) : []);
    let changed = false;

    for (const host of registry.hosts) {
      if (!isScriptDecisionEligible(host)) {
        seenOfflineRef.current.add(host.id);
      }
    }

    for (const [hostId, entry] of observersRef.current) {
      const nextHost = eligibleHosts.find((h) => h.id === hostId);
      if (!enabled || !nextHost || nextHost !== entry.host) {
        entry.unsubscribe();
        entry.observer.destroy();
        observersRef.current.delete(hostId);
        changed = true;
      }
    }

    if (enabled) {
      for (const host of eligibleHosts) {
        if (observersRef.current.has(host.id)) continue;
        const wasOffline = seenOfflineRef.current.delete(host.id);
        const queryKey = ["script-decisions", host.id] as const;
        if (wasOffline) {
          void host.client.invalidateQueries({ queryKey });
        }
        const observer = new QueryObserver<ScriptDecision[]>(host.client, {
          queryKey,
          queryFn: ({ signal }) =>
            host.api<ScriptDecision[]>(
              "/script/decisions?status=pending",
              undefined,
              "GET",
              signal,
            ),
          staleTime: 30_000,
          refetchInterval: 120_000,
          retry: false,
        });
        let lastData = observer.getCurrentResult().data;
        const unsubscribe = observer.subscribe((result) => {
          if (result.data === lastData) return;
          lastData = result.data;
          setDataVersion((v) => v + 1);
        });
        observersRef.current.set(host.id, { host, observer, unsubscribe });
        changed = true;
      }
    }

    if (changed) {
      setDataVersion((v) => v + 1);
    }

    for (const hostId of [...seenOfflineRef.current]) {
      if (!registry.hosts.some((h) => h.id === hostId)) {
        seenOfflineRef.current.delete(hostId);
      }
    }
    void activeIds;
  }, [registry.hosts, eligibleHosts, enabled]);

  useEffect(
    () => () => {
      for (const entry of observersRef.current.values()) {
        entry.unsubscribe();
        entry.observer.destroy();
      }
      observersRef.current.clear();
    },
    [],
  );

  return useMemo(() => {
    void dataVersion;
    if (!enabled || observersRef.current.size === 0) {
      return EMPTY_DECISIONS_BY_HOST;
    }
    const map = new Map<HostId, readonly ScriptDecision[]>();
    for (const host of eligibleHosts) {
      const data = observersRef.current
        .get(host.id)
        ?.observer.getCurrentResult().data;
      if (data?.length) map.set(host.id, data);
    }
    return map.size ? map : EMPTY_DECISIONS_BY_HOST;
  }, [eligibleHosts, enabled, dataVersion]);
}
