import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
} from "react";
import {
  keepPreviousData,
  QueryObserver,
  useQueries,
  useQuery,
  type QueryObserverResult,
} from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { api, localQueryClient } from "@/api/client";
import {
  LOCAL_HOST_ID,
  useHost,
  useHostRegistry,
  type HostId,
  type HostRuntime,
} from "@/api/hostContext";
import type { PeerUsageOverview } from "@/api/hub.gen";
import type {
  LocalStats,
  LocalStatsQuickSummary,
  ProviderInfo,
  ProviderUsage,
} from "@/api/types.gen";
import { browserTimeZone } from "./format";
import { hostDisplayName } from "@/features/nodes/useHostScope";
import { useRuntimeProbesEnabled } from "@/features/runtime/queries";
import {
  deduplicateHostSubscriptions,
  normalizeUsageResponse,
  peerUsageToSubscriptions,
  resolveSubscriptions,
  usageSources,
  type AggregatedMultiHostUsage,
  type HostUsageSnapshot,
  type HostUsageStatus,
  type Subscription,
  type UsageHostMeta,
  type UsageResponse,
} from "@/features/runtime/subscriptionUsageModel";
import {
  createCachedProviderUsagesStore,
  peerUsageOverviewQueryKey,
  providerUsageQueryKey,
} from "./cachedProviderUsages";
import {
  pruneCachedPeerUsage,
  readCachedPeerUsage,
  writeCachedPeerUsage,
} from "./peerUsageCache";

export { peerUsageOverviewQueryKey, providerUsageQueryKey };

export type LocalStatsPeriod = "24h" | "7d" | "30d" | "90d";
export type LocalStatsScope = "all" | "lever";

const MINUTE_MS = 60_000;
const USAGE_STALE_MS = 30_000;

export function localStatsQueryKey(
  period: LocalStatsPeriod,
  scope: LocalStatsScope,
  timeZone: string,
) {
  return ["local-stats", period, scope, timeZone] as const;
}

export function localStatsSummaryQueryKey(timeZone: string) {
  return ["local-stats-summary", timeZone] as const;
}

function fetchLocalStats(
  period: LocalStatsPeriod,
  scope: LocalStatsScope,
  timeZone: string,
  signal?: AbortSignal,
) {
  const params = new URLSearchParams({ period, scope });
  if (timeZone) params.set("tz", timeZone);
  return api<LocalStats>(
    `/stats/local?${params.toString()}`,
    undefined,
    "GET",
    signal,
  );
}

function fetchLocalStatsSummary(timeZone: string, signal?: AbortSignal) {
  const params = new URLSearchParams();
  if (timeZone) params.set("tz", timeZone);
  const qs = params.toString();
  return api<LocalStatsQuickSummary>(
    `/stats/local/summary${qs ? `?${qs}` : ""}`,
    undefined,
    "GET",
    signal,
  );
}

export function prefetchLocalStatsSummary(timeZone: string) {
  return localQueryClient.prefetchQuery({
    queryKey: localStatsSummaryQueryKey(timeZone),
    staleTime: USAGE_STALE_MS,
    queryFn: ({ signal }) => fetchLocalStatsSummary(timeZone, signal),
  });
}

export function prefetchLocalStats(
  period: LocalStatsPeriod,
  scope: LocalStatsScope,
  timeZone: string,
) {
  return localQueryClient.prefetchQuery({
    queryKey: localStatsQueryKey(period, scope, timeZone),
    staleTime: USAGE_STALE_MS,
    queryFn: ({ signal }) => fetchLocalStats(period, scope, timeZone, signal),
  });
}

export function useLocalStats(
  period: LocalStatsPeriod,
  scope: LocalStatsScope,
  timeZone: string,
  enabled: boolean,
) {
  const [refreshing, setRefreshing] = useState(false);

  const query = useQuery<LocalStats>(
    {
      queryKey: localStatsQueryKey(period, scope, timeZone),
      enabled,
      staleTime: USAGE_STALE_MS,
      placeholderData: keepPreviousData,
      queryFn: ({ signal }) => fetchLocalStats(period, scope, timeZone, signal),
    },
    localQueryClient,
  );

  const refresh = useCallback(async () => {
    setRefreshing(true);
    try {
      const params = new URLSearchParams({ period, scope, refresh: "true" });
      if (timeZone) params.set("tz", timeZone);
      const fresh = await api<LocalStats>(
        `/stats/local?${params.toString()}`,
        undefined,
        "GET",
      );
      localQueryClient.setQueryData(
        localStatsQueryKey(period, scope, timeZone),
        fresh,
      );
      void localQueryClient.invalidateQueries({
        queryKey: ["local-stats-summary"],
      });
    } finally {
      setRefreshing(false);
    }
  }, [period, scope, timeZone]);

  return { ...query, refreshing, refresh };
}

export function useLocalStatsSummary(timeZone: string, enabled: boolean) {
  return useQuery(
    {
      queryKey: localStatsSummaryQueryKey(timeZone),
      enabled,
      staleTime: USAGE_STALE_MS,
      placeholderData: keepPreviousData,
      retry: false,
      queryFn: ({ signal }) => fetchLocalStatsSummary(timeZone, signal),
    },
    localQueryClient,
  );
}

export function useSubscriptionUsage(
  providers: ProviderInfo[],
  enabled = true,
  now?: number,
): {
  subscriptions: Subscription[];
  refreshAll: () => Promise<void>;
} {
  const probesEnabled = useRuntimeProbesEnabled();
  const active = enabled && probesEnabled;
  const sources = useMemo(() => usageSources(providers), [providers]);
  const samples = useQueries(
    {
      queries: sources.map(({ id, reportsUsage }) => ({
        queryKey: providerUsageQueryKey(id),
        enabled: active && !!reportsUsage,
        queryFn: ({ signal }: { signal: AbortSignal }) =>
          api<UsageResponse>(
            `/providers/${encodeURIComponent(id)}/usage`,
            undefined,
            "GET",
            signal,
          ),
        staleTime: USAGE_STALE_MS,
        gcTime: Infinity,
        refetchInterval: active ? MINUTE_MS : false,
        refetchOnWindowFocus: active,
        retry: false,
      })),
    },
    localQueryClient,
  );

  const refreshAll = useCallback(async () => {
    await Promise.all(
      sources
        .filter((s) => s.reportsUsage)
        .map(async (s) => {
          const key = providerUsageQueryKey(s.id);
          try {
            const data = await api<UsageResponse>(
              `/providers/${encodeURIComponent(s.id)}/usage?refresh=true`,
              undefined,
              "GET",
            );
            localQueryClient.setQueryData(key, data);
          } catch {
            void localQueryClient.invalidateQueries({ queryKey: key });
          }
        }),
    );
  }, [sources]);

  return {
    subscriptions: resolveSubscriptions(sources, samples, now),
    refreshAll,
  };
}

/**
 * Reactively reads already-cached subscription usage for the current host's
 * providers without triggering any CLI probes, network requests, or Query
 * option mutations. Works on both local hosts (`["provider-usage", id]`)
 * and remote hosts (`["peer-usage-overview", hostId, timeZone]`).
 */
export function useCachedProviderUsages(
  providers: readonly ProviderInfo[],
): Map<string, ProviderUsage | undefined> {
  const host = useHost();
  const timeZone = useMemo(browserTimeZone, []);
  const providerIdsKey = JSON.stringify(providers.map((p) => p.id));

  const store = useMemo(
    () =>
      createCachedProviderUsagesStore(host.client, {
        hostId: host.id,
        isRemote: host.isRemote,
        timeZone,
        providerIds: JSON.parse(providerIdsKey) as string[],
      }),
    [host.client, host.id, host.isRemote, timeZone, providerIdsKey],
  );

  return useSyncExternalStore(store.subscribe, store.getSnapshot);
}

function isUsageUnsupportedError(error: unknown): boolean {
  if (!error || typeof error !== "object") return false;
  const record = error as { status?: number; code?: string };
  return (
    record.code === "usage_unsupported" ||
    record.status === 426 ||
    record.status === 404 ||
    record.status === 501
  );
}

function isExplicitlyUsageUnsupported(host: HostRuntime): boolean {
  const node = host.node;
  if (!node || !node.online) return false;
  return (
    Array.isArray(node.features) &&
    node.features.length > 0 &&
    !node.features.includes("usage_v1")
  );
}

async function fetchPeerUsageOverview(
  host: HostRuntime,
  timeZone: string,
  refresh: boolean,
  signal?: AbortSignal,
): Promise<PeerUsageOverview> {
  const params = new URLSearchParams();
  if (timeZone) params.set("tz", timeZone);
  if (refresh) params.set("refresh", "true");
  const qs = params.toString();
  const data = await host.api<PeerUsageOverview>(
    `/usage/overview${qs ? `?${qs}` : ""}`,
    undefined,
    "GET",
    signal,
  );
  writeCachedPeerUsage(host.id, host.node?.publicKey, data);
  return data;
}

function peerUsageOverviewBaseOptions(host: HostRuntime, timeZone: string) {
  return {
    queryKey: peerUsageOverviewQueryKey(host.id, timeZone),
    staleTime: USAGE_STALE_MS,
    gcTime: Infinity,
    retry: false as const,
    queryFn: ({ signal }: { signal: AbortSignal }) =>
      fetchPeerUsageOverview(host, timeZone, false, signal),
  };
}

export function prefetchPeerUsageOverview(host: HostRuntime, timeZone: string) {
  if (!host.isRemote || !host.node?.online || isExplicitlyUsageUnsupported(host)) {
    return Promise.resolve();
  }
  return host.client
    .prefetchQuery(peerUsageOverviewBaseOptions(host, timeZone))
    .catch(() => {});
}

export interface MultiHostSubscriptionUsageResult {
  aggregated: AggregatedMultiHostUsage;
  multiHost: boolean;
  hosts: readonly HostRuntime[];
  refreshingHostIds: ReadonlySet<string>;
  isRefreshing: boolean;
  refreshAll: () => Promise<void>;
  refreshHosts: (hostIds: readonly string[]) => Promise<void>;
  prefetchAll: () => void;
  reconnectSSH?: (nodeId: string) => Promise<void>;
}

/**
 * Queries subscription quotas across local and all connected remote hosts with
 * strict per-host QueryClient isolation, deduplicating shared subscriptions at
 * presentation time while keeping offline/degraded hosts explicitly separated.
 *
 * - `scope = "active"`: polls only the active executing host (for the closed
 *   sidebar ring without waking idle SSH nodes).
 * - `scope = "all"`: polls all online hosts (when the popover or Limits view is open).
 */
export function useMultiHostSubscriptionUsage({
  providers,
  activeHostId,
  timeZone,
  enabled = true,
  scope = "all",
  now,
}: {
  providers: ProviderInfo[];
  activeHostId?: HostId;
  timeZone: string;
  enabled?: boolean;
  scope?: "active" | "all";
  now?: number;
}): MultiHostSubscriptionUsageResult {
  const { t } = useTranslation();
  const registry = useHostRegistry();
  const probesEnabled = useRuntimeProbesEnabled();
  const active = enabled && probesEnabled;

  const resolvedActiveHostId = activeHostId ?? registry.defaultHost.id;
  const hasLocalHost = registry.localHost !== null;
  const localEnabled =
    active &&
    hasLocalHost &&
    (scope === "all" || resolvedActiveHostId === LOCAL_HOST_ID);

  const { subscriptions: localSubscriptions, refreshAll: refreshLocalUsage } =
    useSubscriptionUsage(providers, localEnabled, now);

  // Subscribe to remote host descriptor changes (online/offline/name/route/features).
  const [metaTick, setMetaTick] = useState(0);
  useEffect(() => {
    if (!registry.remoteHosts.length) return;
    const unsubs = registry.remoteHosts.map((host) =>
      host.subscribeMeta(() => setMetaTick((n) => n + 1)),
    );
    return () => {
      for (const unsub of unsubs) unsub();
    };
  }, [registry.remoteHosts]);

  // Prune offline persistence cache when a node is removed from the directory.
  useEffect(() => {
    if (!registry.nodeDirectoryLoaded) return;
    pruneCachedPeerUsage(new Set(registry.remoteHosts.map((h) => h.id)));
  }, [registry.nodeDirectoryLoaded, registry.remoteHosts]);

  // Manage one QueryObserver per remote host on that host's own isolated QueryClient.
  const observersRef = useRef<
    Map<
      HostId,
      {
        host: HostRuntime;
        observer: QueryObserver<PeerUsageOverview>;
        unsubscribe: () => void;
      }
    >
  >(new Map());
  const [remoteResults, setRemoteResults] = useState<
    ReadonlyMap<HostId, QueryObserverResult<PeerUsageOverview>>
  >(() => new Map());

  const remoteDescriptorSig = registry.remoteHosts
    .map(
      (h) =>
        `${h.id}:${h.node?.online ? 1 : 0}:${h.node?.publicKey ?? ""}:${h.node?.features?.includes("usage_v1") ? 1 : 0}:${h.node?.features?.length ?? 0}`,
    )
    .join("|");

  useEffect(() => {
    const map = observersRef.current;
    const nextIds = new Set(registry.remoteHosts.map((h) => h.id));

    for (const [id, entry] of map) {
      if (!nextIds.has(id) || entry.host !== registry.getHost(id)) {
        entry.unsubscribe();
        entry.observer.destroy();
        map.delete(id);
      }
    }

    const syncSnapshot = () => {
      const next = new Map<HostId, QueryObserverResult<PeerUsageOverview>>();
      for (const [id, entry] of map) {
        next.set(id, entry.observer.getCurrentResult());
      }
      setRemoteResults(next);
    };

    for (const host of registry.remoteHosts) {
      const online = Boolean(host.node?.online);
      const unsupported = isExplicitlyUsageUnsupported(host);
      const shouldFetch =
        active &&
        online &&
        !unsupported &&
        (scope === "all" || host.id === resolvedActiveHostId);
      const queryOptions = {
        ...peerUsageOverviewBaseOptions(host, timeZone),
        enabled: shouldFetch,
        refetchInterval: shouldFetch ? MINUTE_MS : (false as const),
        refetchOnWindowFocus: shouldFetch,
      };

      const existing = map.get(host.id);
      if (existing) {
        existing.observer.setOptions(queryOptions);
      } else {
        const observer = new QueryObserver<PeerUsageOverview>(
          host.client,
          queryOptions,
        );
        const unsubscribe = observer.subscribe((result) => {
          setRemoteResults((prev) => {
            if (prev.get(host.id) === result) return prev;
            const copy = new Map(prev);
            copy.set(host.id, result);
            return copy;
          });
        });
        map.set(host.id, { host, observer, unsubscribe });
      }
    }

    syncSnapshot();
  }, [
    registry,
    registry.remoteHosts,
    remoteDescriptorSig,
    active,
    scope,
    resolvedActiveHostId,
    timeZone,
    metaTick,
  ]);

  useEffect(() => {
    const map = observersRef.current;
    return () => {
      for (const entry of map.values()) {
        entry.unsubscribe();
        entry.observer.destroy();
      }
      map.clear();
    };
  }, []);

  const [refreshingHostIds, setRefreshingHostIds] = useState<ReadonlySet<string>>(
    () => new Set(),
  );

  const refreshHosts = useCallback(
    async (hostIds: readonly string[]) => {
      const targetSet = new Set(hostIds);
      const targets = registry.hosts.filter((h) => {
        if (!targetSet.has(h.id)) return false;
        if (!h.isRemote) return true;
        return Boolean(h.node?.online) && !isExplicitlyUsageUnsupported(h);
      });
      if (!targets.length) return;

      setRefreshingHostIds((prev) => {
        const next = new Set(prev);
        for (const h of targets) next.add(h.id);
        return next;
      });

      try {
        await Promise.allSettled(
          targets.map(async (host) => {
            try {
              if (!host.isRemote) {
                await refreshLocalUsage();
                return;
              }
              const queryKey = peerUsageOverviewQueryKey(host.id, timeZone);
              try {
                const fresh = await fetchPeerUsageOverview(
                  host,
                  timeZone,
                  true,
                );
                host.client.setQueryData(queryKey, fresh);
              } catch {
                // Fall back to the canonical non-forced observer query so any
                // connectivity/unsupported error surfaces cleanly without
                // overwriting the cached queryFn with refresh=true.
                await host.client
                  .invalidateQueries({ queryKey })
                  .catch(() => {});
              }
            } catch {
              // Error state is recorded on host.client and surfaced via QueryObserver.
            } finally {
              setRefreshingHostIds((prev) => {
                if (!prev.has(host.id)) return prev;
                const next = new Set(prev);
                next.delete(host.id);
                return next;
              });
            }
          }),
        );
      } finally {
        setRefreshingHostIds((prev) => {
          let changed = false;
          const next = new Set(prev);
          for (const h of targets) {
            if (next.delete(h.id)) changed = true;
          }
          return changed ? next : prev;
        });
      }
    },
    [registry.hosts, refreshLocalUsage, timeZone],
  );

  const refreshAll = useCallback(
    () => refreshHosts(registry.hosts.map((h) => h.id)),
    [refreshHosts, registry.hosts],
  );

  const prefetchAll = useCallback(() => {
    if (hasLocalHost) {
      void prefetchLocalStatsSummary(timeZone);
    }
    for (const host of registry.remoteHosts) {
      void prefetchPeerUsageOverview(host, timeZone);
    }
  }, [hasLocalHost, registry.remoteHosts, timeZone]);

  const effectiveNow = now ?? Date.now();

  const aggregated = useMemo<AggregatedMultiHostUsage>(() => {
    const snapshots: HostUsageSnapshot[] = [];

    for (const host of registry.hosts) {
      if (!host.isRemote) {
        const meta: UsageHostMeta = {
          id: host.id,
          name: hostDisplayName(host, t),
          isRemote: false,
          online: true,
          supportsUsage: true,
        };
        snapshots.push({
          host: meta,
          status: "ready",
          subscriptions: localSubscriptions,
        });
        continue;
      }

      const online = Boolean(host.node?.online);
      const unsupportedByFeatures = isExplicitlyUsageUnsupported(host);
      const result = remoteResults.get(host.id);
      const queryKey = peerUsageOverviewQueryKey(host.id, timeZone);
      const cachedState = host.client.getQueryState<PeerUsageOverview>(queryKey);
      const liveData = result?.data ?? cachedState?.data;
      const persistedData = !liveData
        ? readCachedPeerUsage(host.id, host.node?.publicKey, effectiveNow)
        : undefined;
      const overview = liveData ?? persistedData;
      const error = result?.error ?? cachedState?.error;
      const unsupported = unsupportedByFeatures || isUsageUnsupportedError(error);

      let status: HostUsageStatus;
      if (!online) {
        status = "offline";
      } else if (unsupported) {
        status = "unsupported";
      } else if (result?.isError || (!result && cachedState?.status === "error")) {
        status = "error";
      } else if (!overview) {
        status = "loading";
      } else {
        status = "ready";
      }

      const meta: UsageHostMeta = {
        id: host.id,
        name: hostDisplayName(host, t),
        isRemote: true,
        platform: host.node?.platform,
        route: host.route,
        online,
        supportsUsage: !unsupported,
      };

      const preserveExpired = status === "offline" || status === "error";
      snapshots.push({
        host: meta,
        status,
        subscriptions: overview
          ? peerUsageToSubscriptions(
              overview.subscriptions,
              effectiveNow,
              preserveExpired,
            )
          : [],
        localSummary: overview?.local,
        fetchedAt: overview?.fetchedAt,
        errorMessage:
          error instanceof Error
            ? error.message
            : error
              ? String(error)
              : undefined,
      });
    }

    return deduplicateHostSubscriptions(
      snapshots,
      resolvedActiveHostId,
      effectiveNow,
    );
  }, [
    registry.hosts,
    t,
    localSubscriptions,
    remoteResults,
    timeZone,
    resolvedActiveHostId,
    effectiveNow,
    metaTick,
  ]);

  return {
    aggregated,
    multiHost: registry.hosts.length > 1,
    hosts: registry.hosts,
    refreshingHostIds,
    isRefreshing: refreshingHostIds.size > 0,
    refreshAll,
    refreshHosts,
    prefetchAll,
    reconnectSSH: registry.reconnectSSH,
  };
}
