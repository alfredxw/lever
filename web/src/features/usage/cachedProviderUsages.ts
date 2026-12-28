import type { QueryClient } from "@tanstack/react-query";
import type { PeerUsageOverview } from "../../api/hub.gen.ts";
import type { ProviderUsage } from "../../api/types.gen.ts";
import {
  normalizeUsageResponse,
  type UsageResponse,
} from "../runtime/subscriptionUsageModel.ts";

export function providerUsageQueryKey(id: string) {
  return ["provider-usage", id] as const;
}

export function peerUsageOverviewQueryKey(hostId: string, timeZone: string) {
  return ["peer-usage-overview", hostId, timeZone] as const;
}

export interface CachedProviderUsagesOptions {
  hostId: string;
  isRemote: boolean;
  timeZone: string;
  providerIds: readonly string[];
}

export interface CachedProviderUsagesStore {
  subscribe: (onStoreChange: () => void) => () => void;
  getSnapshot: () => Map<string, ProviderUsage | undefined>;
}

/**
 * Pure read-only subscription over a host's QueryCache for provider usage.
 *
 * Intentionally avoids `useQuery` / `useQueries` with `enabled: false` and a
 * placeholder `queryFn`: in TanStack Query v5, registering a QueryObserver
 * calls `query.setOptions(observer.options)`, overwriting the shared Query's
 * `queryFn` and causing subsequent `invalidateQueries` refetches to execute
 * the placeholder `queryFn` and wipe cached subscription readings.
 */
export function createCachedProviderUsagesStore(
  client: QueryClient,
  options: CachedProviderUsagesOptions,
): CachedProviderUsagesStore {
  const { hostId, isRemote, timeZone, providerIds } = options;
  const watchedIds = new Set(providerIds);
  const remoteKey = peerUsageOverviewQueryKey(hostId, timeZone);

  let initialized = false;
  let lastLocalValues: Array<UsageResponse | undefined> = [];
  let lastRemoteOverview: PeerUsageOverview | undefined;
  let lastMap = new Map<string, ProviderUsage | undefined>();

  const getSnapshot = (): Map<string, ProviderUsage | undefined> => {
    if (!isRemote) {
      const nextValues = providerIds.map((id) =>
        client.getQueryData<UsageResponse>(providerUsageQueryKey(id)),
      );
      if (
        initialized &&
        nextValues.length === lastLocalValues.length &&
        nextValues.every((value, i) => Object.is(value, lastLocalValues[i]))
      ) {
        return lastMap;
      }
      const nextMap = new Map<string, ProviderUsage | undefined>();
      for (let i = 0; i < providerIds.length; i++) {
        const usage = normalizeUsageResponse(nextValues[i]);
        if (usage) nextMap.set(providerIds[i], usage);
      }
      initialized = true;
      lastLocalValues = nextValues;
      lastMap = nextMap;
      return lastMap;
    }

    const overview = client.getQueryData<PeerUsageOverview>(remoteKey);
    if (initialized && Object.is(overview, lastRemoteOverview)) {
      return lastMap;
    }
    const nextMap = new Map<string, ProviderUsage | undefined>();
    for (const item of overview?.subscriptions ?? []) {
      const usage: ProviderUsage = {
        windows: item.windows ?? [],
        sampledAt: item.sampledAt,
        stale: Boolean(item.stale || item.notice === "last_reading"),
        accountKey: item.accountKey,
        accountLabel: item.accountLabel,
        plan: item.plan,
      };
      nextMap.set(item.providerId, usage);
      for (const id of item.providerIds ?? []) {
        if (!nextMap.has(id)) nextMap.set(id, usage);
      }
    }
    initialized = true;
    lastRemoteOverview = overview;
    lastMap = nextMap;
    return lastMap;
  };

  const subscribe = (onStoreChange: () => void): (() => void) => {
    if (!isRemote && watchedIds.size === 0) {
      return () => {};
    }
    return client.getQueryCache().subscribe((event) => {
      if (
        event.type !== "added" &&
        event.type !== "updated" &&
        event.type !== "removed"
      ) {
        return;
      }
      const key = event.query.queryKey;
      if (!isRemote) {
        if (
          key[0] === "provider-usage" &&
          typeof key[1] === "string" &&
          watchedIds.has(key[1])
        ) {
          onStoreChange();
        }
        return;
      }
      if (
        key[0] === remoteKey[0] &&
        key[1] === remoteKey[1] &&
        key[2] === remoteKey[2]
      ) {
        onStoreChange();
      }
    });
  };

  return { subscribe, getSnapshot };
}
