import {
  memo,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useSyncExternalStore,
} from "react";
import { useQuery } from "@tanstack/react-query";
import { active } from "@/api/client";
import {
  HostProvider,
  type HostId,
  type HostRuntime,
} from "@/api/hostContext";
import type {
  Automation,
  AutomationRun,
  Issue,
  TaskExecution,
} from "@/api/types.gen";
import {
  useTaskActivity,
  type TaskWorkflow,
} from "@/features/tasks/taskWorkflow";
import {
  automationRunsFeedQuery,
  automationSnapshotQuery,
  automationsQuery,
  automationWorkItemsQuery,
  type EventSourceOption,
} from "./automationsQuery";

export interface HostAutomationData {
  readonly host: HostRuntime;
  readonly plans: readonly Automation[];
  readonly plansPending: boolean;
  readonly plansError: Error | null;
  readonly refetchPlans: () => Promise<unknown>;
  readonly runs: readonly AutomationRun[];
  readonly runsPending: boolean;
  readonly runsError: Error | null;
  readonly refetchRuns: () => Promise<unknown>;
  readonly eventSources: readonly EventSourceOption[];
  readonly workItems: readonly Issue[];
  readonly executions: ReadonlyMap<string, TaskExecution>;
  readonly workflows: ReadonlyMap<string, TaskWorkflow>;
}

const emptyPlans: readonly Automation[] = [];
const emptyRuns: readonly AutomationRun[] = [];
const emptyEventSources: readonly EventSourceOption[] = [];
const emptyIssues: readonly Issue[] = [];

export function createMultiHostAutomationStore() {
  const listeners = new Set<() => void>();
  let entries = new Map<HostId, HostAutomationData>();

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
    getSnapshot(): ReadonlyMap<HostId, HostAutomationData> {
      return entries;
    },
    set(hostId: HostId, next: HostAutomationData) {
      const prev = entries.get(hostId);
      if (
        prev &&
        prev.host === next.host &&
        prev.plans === next.plans &&
        prev.plansPending === next.plansPending &&
        prev.plansError === next.plansError &&
        prev.runs === next.runs &&
        prev.runsPending === next.runsPending &&
        prev.runsError === next.runsError &&
        prev.eventSources === next.eventSources &&
        prev.workItems === next.workItems &&
        prev.executions === next.executions &&
        prev.workflows === next.workflows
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
      const copy = new Map<HostId, HostAutomationData>();
      for (const [id, entry] of entries) {
        if (activeIds.has(id)) copy.set(id, entry);
      }
      entries = copy;
      emit();
    },
  };
}

export type MultiHostAutomationStore = ReturnType<
  typeof createMultiHostAutomationStore
>;

const HostAutomationObserver = memo(function HostAutomationObserver({
  host,
  store,
  enabled,
}: {
  host: HostRuntime;
  store: MultiHostAutomationStore;
  enabled: boolean;
}) {
  const activeQuery = enabled && (!host.isRemote || host.capabilities.online);

  const plans = useQuery({
    ...automationsQuery,
    enabled: activeQuery,
    refetchOnWindowFocus: true,
  });
  const feed = useQuery({
    ...automationRunsFeedQuery,
    enabled: activeQuery,
    refetchOnWindowFocus: true,
    refetchInterval: (query) => {
      const items = query.state.data;
      if (items?.some((run) => run.status === "queued" || active(run.status))) {
        return 10_000;
      }
      return false;
    },
  });
  const snapshot = useQuery({
    ...automationSnapshotQuery,
    enabled: activeQuery,
    staleTime: 60_000,
  });
  const workItems = useQuery({
    ...automationWorkItemsQuery,
    enabled: activeQuery,
    refetchOnWindowFocus: true,
  });
  const { executions, workflows } = useTaskActivity(activeQuery);

  const eventSources = useMemo<readonly EventSourceOption[]>(() => {
    const items = snapshot.data?.eventTypes;
    if (!items?.length) return emptyEventSources;
    return items.map((item) => ({
      pluginId: item.pluginId,
      contribution: item.contribution,
      enabled: item.enabled,
      label: item.label,
    }));
  }, [snapshot.data?.eventTypes]);

  const refetchPlansRef = useRef(plans.refetch);
  refetchPlansRef.current = plans.refetch;
  const stableRefetchPlans = useMemo(() => () => refetchPlansRef.current(), []);

  const refetchRunsRef = useRef(feed.refetch);
  refetchRunsRef.current = feed.refetch;
  const stableRefetchRuns = useMemo(() => () => refetchRunsRef.current(), []);

  useLayoutEffect(() => {
    store.set(host.id, {
      host,
      plans: plans.data ?? emptyPlans,
      plansPending: activeQuery && plans.isPending,
      plansError: plans.error,
      refetchPlans: stableRefetchPlans,
      runs: feed.data ?? emptyRuns,
      runsPending: activeQuery && feed.isPending,
      runsError: feed.error,
      refetchRuns: stableRefetchRuns,
      eventSources,
      workItems: workItems.data ?? emptyIssues,
      executions,
      workflows,
    });
  }, [
    store,
    host,
    activeQuery,
    plans.data,
    plans.isPending,
    plans.error,
    stableRefetchPlans,
    feed.data,
    feed.isPending,
    feed.error,
    stableRefetchRuns,
    eventSources,
    workItems.data,
    executions,
    workflows,
  ]);

  return null;
});

export function MultiHostAutomationBridges({
  hosts,
  store,
  enabled,
}: {
  hosts: readonly HostRuntime[];
  store: MultiHostAutomationStore;
  enabled: boolean;
}) {
  useEffect(() => {
    store.prune(new Set(hosts.map((host) => host.id)));
  }, [hosts, store]);

  return (
    <>
      {hosts.map((host) => (
        <HostProvider key={host.id} host={host}>
          <HostAutomationObserver host={host} store={store} enabled={enabled} />
        </HostProvider>
      ))}
    </>
  );
}

export function useMultiHostAutomationStore(
  hosts: readonly HostRuntime[],
) {
  const storeRef = useRef<MultiHostAutomationStore | null>(null);
  if (!storeRef.current) storeRef.current = createMultiHostAutomationStore();
  const store = storeRef.current;
  const dataByHost = useSyncExternalStore(store.subscribe, store.getSnapshot);
  useEffect(() => {
    store.prune(new Set(hosts.map((host) => host.id)));
  }, [hosts, store]);
  return { store, dataByHost };
}
