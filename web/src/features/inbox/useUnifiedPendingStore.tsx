import {
  memo,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useSyncExternalStore,
} from "react";
import { useQuery } from "@tanstack/react-query";
import {
  HostProvider,
  type HostId,
  type HostRuntime,
} from "@/api/hostContext";
import type { Automation, AutomationRun, Issue, PRWatchAlert } from "@/api/types.gen";
import { clientApi } from "@/api/client";
import {
  automationRunsFeedQuery,
  automationsQuery,
  automationWorkItemsQuery,
} from "@/features/automations/automationsQuery";

export interface HostUnifiedPendingData {
  readonly automations: readonly Automation[];
  readonly automationRuns: readonly AutomationRun[];
  readonly issues: readonly Issue[];
  readonly prAlerts: readonly PRWatchAlert[];
}

const emptyAutomations: readonly Automation[] = [];
const emptyRuns: readonly AutomationRun[] = [];
const emptyIssues: readonly Issue[] = [];
const emptyPRAlerts: readonly PRWatchAlert[] = [];

export function createUnifiedPendingStore() {
  const listeners = new Set<() => void>();
  let entries = new Map<HostId, HostUnifiedPendingData>();

  function emit() {
    for (const listener of listeners) listener();
  }

  return {
    subscribe(listener: () => void) {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
    getSnapshot(): ReadonlyMap<HostId, HostUnifiedPendingData> {
      return entries;
    },
    set(hostId: HostId, next: HostUnifiedPendingData) {
      const prev = entries.get(hostId);
      if (
        prev &&
        prev.automations === next.automations &&
        prev.automationRuns === next.automationRuns &&
        prev.issues === next.issues &&
        prev.prAlerts === next.prAlerts
      ) {
        return;
      }
      const copy = new Map(entries);
      copy.set(hostId, next);
      entries = copy;
      emit();
    },
    prune(activeIds: ReadonlySet<HostId>) {
      let changed = false;
      for (const id of entries.keys()) {
        if (!activeIds.has(id)) {
          changed = true;
          break;
        }
      }
      if (!changed) return;
      const copy = new Map<HostId, HostUnifiedPendingData>();
      for (const [id, value] of entries) {
        if (activeIds.has(id)) copy.set(id, value);
      }
      entries = copy;
      emit();
    },
  };
}

export type UnifiedPendingStore = ReturnType<typeof createUnifiedPendingStore>;

const HostUnifiedPendingObserver = memo(function HostUnifiedPendingObserver({
  host,
  store,
  enabled,
}: {
  host: HostRuntime;
  store: UnifiedPendingStore;
  enabled: boolean;
}) {
  const online = enabled && (!host.isRemote || host.capabilities.online);
  const queryAutos = online && host.capabilities.automations;
  const queryWorks = online && host.capabilities.works;

  const plans = useQuery({
    ...automationsQuery,
    enabled: queryAutos,
    staleTime: 10_000,
    retry: false,
  });
  const runs = useQuery({
    ...automationRunsFeedQuery,
    enabled: queryAutos,
    staleTime: 5_000,
    retry: false,
  });
  const issues = useQuery({
    ...automationWorkItemsQuery,
    enabled: queryWorks,
    staleTime: 5_000,
    retry: false,
  });
  const prAlerts = useQuery({
    queryKey: ["pr-alerts"],
    queryFn: ({ client, signal }) =>
      clientApi<PRWatchAlert[]>(client, "/pr/alerts", undefined, "GET", signal),
    enabled: online && (!host.isRemote || host.capabilities.files || host.capabilities.works),
    staleTime: 10_000,
    retry: false,
  });

  useLayoutEffect(() => {
    store.set(host.id, {
      automations: plans.data ?? emptyAutomations,
      automationRuns: runs.data ?? emptyRuns,
      issues: issues.data ?? emptyIssues,
      prAlerts: prAlerts.data ?? emptyPRAlerts,
    });
  }, [store, host.id, plans.data, runs.data, issues.data, prAlerts.data]);

  return null;
});

export function UnifiedPendingBridges({
  hosts,
  store,
  enabled = true,
}: {
  hosts: readonly HostRuntime[];
  store: UnifiedPendingStore;
  enabled?: boolean;
}) {
  const activeKey = hosts.map((h) => h.id).join("\0");
  useEffect(() => {
    void activeKey;
    store.prune(new Set(hosts.map((h) => h.id)));
  }, [store, hosts, activeKey]);

  return (
    <>
      {hosts.map((host) => (
        <HostProvider key={host.id} host={host}>
          <HostUnifiedPendingObserver
            host={host}
            store={store}
            enabled={enabled}
          />
        </HostProvider>
      ))}
    </>
  );
}

export function useUnifiedPendingStore(hosts: readonly HostRuntime[]) {
  const storeRef = useRef<UnifiedPendingStore | null>(null);
  if (!storeRef.current) {
    storeRef.current = createUnifiedPendingStore();
  }
  const store = storeRef.current;
  const dataByHost = useSyncExternalStore(
    store.subscribe,
    store.getSnapshot,
    store.getSnapshot,
  );
  return useMemo(() => ({ store, dataByHost, hosts }), [store, dataByHost, hosts]);
}
