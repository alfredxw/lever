import {
  memo,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useSyncExternalStore,
} from "react";
import { useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import {
  HostProvider,
  useHostRegistry,
  type HostId,
  type HostRuntime,
} from "@/api/hostContext";
import type {
  Agent,
  Chat,
  Project,
  Request,
  TaskExecution,
  TaskNoteSummary,
  TaskReminderSettings,
  TaskSource,
  TaskTriageSnapshot,
  TaskView,
  WorksOrganizationSettings,
} from "@/api/types.gen";
import { hostDisplayName } from "@/features/nodes/useHostScope";
import { taskNotesQuery } from "./noteQueries";
import {
  emptyWorksOrganization,
  worksOrganizationQuery,
} from "./worksOrganization";
import {
  buildAgentQueueMetrics,
  pendingRequestRunIds,
  useBoardTasks,
  type AgentQueueMetrics,
  type BoardTask,
} from "./taskBoardModel";
import { defaultReminderSettings } from "./taskDeadlines";
import { useTaskSources } from "./TaskSources";
import { useTaskActivity, type TaskWorkflow } from "./taskWorkflow";
import { useTaskTriageSnapshot } from "./useTaskAiTriage";
import { useTaskViews } from "./useTaskViews";

export interface HostWorksData {
  readonly host: HostRuntime;
  readonly hostName: string;
  readonly homeDir: string;
  readonly agents: Agent[];
  readonly projects: Project[];
  readonly chats: Chat[];
  readonly requests: Request[];
  readonly requestRunIds: ReadonlySet<string>;
  readonly views: TaskView[];
  readonly viewsError: unknown;
  readonly refetchViews: () => Promise<unknown>;
  readonly viewsSuccess: boolean;
  readonly sources: TaskSource[];
  readonly sourcesError: unknown;
  readonly refetchSources: () => Promise<unknown>;
  readonly notes: TaskNoteSummary[];
  readonly liveNotes: TaskNoteSummary[];
  readonly notesPending: boolean;
  readonly notesError: unknown;
  readonly refetchNotes: () => Promise<unknown>;
  readonly tasks: BoardTask[];
  readonly issuesById: Map<string, BoardTask>;
  readonly sourceLabels: Map<string, string>;
  readonly reminderSettings: TaskReminderSettings;
  readonly organization: WorksOrganizationSettings;
  readonly boardLoading: boolean;
  readonly boardFailed?: { error: unknown; refetch: () => unknown };
  readonly executions: Map<string, TaskExecution>;
  readonly workflows: Map<string, TaskWorkflow>;
  readonly runError: unknown;
  readonly workflowPending: boolean;
  readonly workflowError: unknown;
  readonly refetchRuns: () => Promise<unknown>;
  readonly refetchWorkflow: () => Promise<unknown>;
  readonly agentMetricsList: AgentQueueMetrics[];
  readonly agentMetricsMap: Map<string, AgentQueueMetrics>;
  readonly triageSnapshot: TaskTriageSnapshot | null;
}

const emptyAgents: Agent[] = [];
const emptyProjects: Project[] = [];
const emptyChats: Chat[] = [];
const emptyRequests: Request[] = [];
const emptyNotes: TaskNoteSummary[] = [];
const emptyViews: TaskView[] = [];
const emptySources: TaskSource[] = [];

export function createMultiHostWorksStore() {
  const listeners = new Set<() => void>();
  let entries = new Map<HostId, HostWorksData>();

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
    getSnapshot(): ReadonlyMap<HostId, HostWorksData> {
      return entries;
    },
    set(hostId: HostId, next: HostWorksData) {
      const prev = entries.get(hostId);
      if (
        prev &&
        prev.host === next.host &&
        prev.hostName === next.hostName &&
        prev.homeDir === next.homeDir &&
        prev.agents === next.agents &&
        prev.projects === next.projects &&
        prev.chats === next.chats &&
        prev.requests === next.requests &&
        prev.views === next.views &&
        prev.viewsError === next.viewsError &&
        prev.viewsSuccess === next.viewsSuccess &&
        prev.sources === next.sources &&
        prev.sourcesError === next.sourcesError &&
        prev.notes === next.notes &&
        prev.notesPending === next.notesPending &&
        prev.notesError === next.notesError &&
        prev.tasks === next.tasks &&
        prev.issuesById === next.issuesById &&
        prev.sourceLabels === next.sourceLabels &&
        prev.reminderSettings === next.reminderSettings &&
        prev.organization === next.organization &&
        prev.boardLoading === next.boardLoading &&
        prev.boardFailed === next.boardFailed &&
        prev.executions === next.executions &&
        prev.workflows === next.workflows &&
        prev.runError === next.runError &&
        prev.workflowPending === next.workflowPending &&
        prev.workflowError === next.workflowError &&
        prev.agentMetricsList === next.agentMetricsList &&
        prev.triageSnapshot === next.triageSnapshot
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
      const copy = new Map<HostId, HostWorksData>();
      for (const [id, entry] of entries) {
        if (activeIds.has(id)) copy.set(id, entry);
      }
      entries = copy;
      emit();
    },
  };
}

export type MultiHostWorksStore = ReturnType<typeof createMultiHostWorksStore>;

const HostWorksObserver = memo(function HostWorksObserver({
  host,
  store,
  visible,
  nowMs,
}: {
  host: HostRuntime;
  store: MultiHostWorksStore;
  visible: boolean;
  nowMs: number;
}) {
  const { t } = useTranslation();
  const registry = useHostRegistry();
  const hostName = hostDisplayName(host, t);
  const overview = registry.overviews.get(host.id)?.data;
  const homeDir = overview?.homeDir ?? "";
  const agents = overview?.agents ?? emptyAgents;
  const projects = overview?.projects ?? emptyProjects;
  const chats = overview?.chats ?? emptyChats;
  const requests = overview?.requests ?? emptyRequests;
  const activeQuery = visible && (!host.isRemote || host.capabilities.online);

  const views = useTaskViews(activeQuery);
  const sources = useTaskSources(activeQuery);
  const notes = useQuery({ ...taskNotesQuery, enabled: activeQuery });
  const organizationQuery = useQuery({
    ...worksOrganizationQuery,
    enabled: activeQuery,
  });
  const organization = organizationQuery.data ?? emptyWorksOrganization;
  const liveNotes = useMemo(
    () =>
      notes.data?.filter(
        (item) => item.state !== "deleted" && !item.conflict,
      ) ?? emptyNotes,
    [notes.data],
  );
  const { runQuery, workflowQuery, executions, workflows } =
    useTaskActivity(activeQuery);

  const noteList = useMemo(
    () => ({
      isPending: activeQuery && notes.isPending,
      error: notes.error,
      refetch: notes.refetch,
    }),
    [activeQuery, notes.isPending, notes.error, notes.refetch],
  );

  const boardData = useBoardTasks({
    visible: activeQuery,
    notes: liveNotes,
    noteList,
    agents,
    executions,
    workflows,
    nowMs,
  });

  const taggedTasks = useMemo(
    () =>
      boardData.tasks.map((task) => ({
        ...task,
        hostId: host.id,
        hostName,
      })),
    [boardData.tasks, host.id, hostName],
  );

  const requestRunIds = useMemo(
    () => pendingRequestRunIds(requests),
    [requests],
  );

  const agentMetricsList = useMemo(
    () =>
      buildAgentQueueMetrics(agents, taggedTasks, requestRunIds, {
        hostId: host.id,
        hostName,
      }),
    [agents, taggedTasks, requestRunIds, host.id, hostName],
  );
  const agentMetricsMap = useMemo(
    () => new Map(agentMetricsList.map((item) => [item.agent.id, item])),
    [agentMetricsList],
  );

  const triageSnapshotQuery = useTaskTriageSnapshot(activeQuery);
  const triageSnapshot = triageSnapshotQuery.data ?? null;

  const refetchViewsRef = useRef(views.refetch);
  refetchViewsRef.current = views.refetch;
  const stableRefetchViews = useMemo(() => () => refetchViewsRef.current(), []);

  const refetchSourcesRef = useRef(sources.refetch);
  refetchSourcesRef.current = sources.refetch;
  const stableRefetchSources = useMemo(
    () => () => refetchSourcesRef.current(),
    [],
  );

  const refetchNotesRef = useRef(notes.refetch);
  refetchNotesRef.current = notes.refetch;
  const stableRefetchNotes = useMemo(() => () => refetchNotesRef.current(), []);

  const refetchRunsRef = useRef(runQuery.refetch);
  refetchRunsRef.current = runQuery.refetch;
  const stableRefetchRuns = useMemo(() => () => refetchRunsRef.current(), []);

  const refetchWorkflowRef = useRef(workflowQuery.refetch);
  refetchWorkflowRef.current = workflowQuery.refetch;
  const stableRefetchWorkflow = useMemo(
    () => () => refetchWorkflowRef.current(),
    [],
  );

  useLayoutEffect(() => {
    store.set(host.id, {
      host,
      hostName,
      homeDir,
      agents,
      projects,
      chats,
      requests,
      requestRunIds,
      views: views.data ?? emptyViews,
      viewsError: views.error,
      refetchViews: stableRefetchViews,
      viewsSuccess: views.isSuccess,
      sources: sources.data ?? emptySources,
      sourcesError: sources.error,
      refetchSources: stableRefetchSources,
      notes: notes.data ?? emptyNotes,
      liveNotes,
      notesPending: activeQuery && notes.isPending,
      notesError: notes.error,
      refetchNotes: stableRefetchNotes,
      tasks: taggedTasks,
      issuesById: boardData.issuesById,
      sourceLabels: boardData.sourceLabels,
      reminderSettings: boardData.reminderSettings ?? defaultReminderSettings,
      organization,
      boardLoading: activeQuery && boardData.loading,
      boardFailed: boardData.failed,
      executions,
      workflows,
      runError: runQuery.error,
      workflowPending: activeQuery && workflowQuery.isPending,
      workflowError: workflowQuery.error,
      refetchRuns: stableRefetchRuns,
      refetchWorkflow: stableRefetchWorkflow,
      agentMetricsList,
      agentMetricsMap,
      triageSnapshot,
    });
  }, [
    store,
    host,
    hostName,
    homeDir,
    agents,
    projects,
    chats,
    requests,
    requestRunIds,
    views.data,
    views.error,
    views.isSuccess,
    stableRefetchViews,
    sources.data,
    sources.error,
    stableRefetchSources,
    notes.data,
    notes.isPending,
    notes.error,
    liveNotes,
    stableRefetchNotes,
    activeQuery,
    taggedTasks,
    boardData.issuesById,
    boardData.sourceLabels,
    boardData.reminderSettings,
    organization,
    boardData.loading,
    boardData.failed,
    executions,
    workflows,
    runQuery.error,
    workflowQuery.isPending,
    workflowQuery.error,
    stableRefetchRuns,
    stableRefetchWorkflow,
    agentMetricsList,
    agentMetricsMap,
    triageSnapshot,
  ]);

  return null;
});

export function MultiHostWorksBridges({
  hosts,
  store,
  visible,
  nowMs,
}: {
  hosts: readonly HostRuntime[];
  store: MultiHostWorksStore;
  visible: boolean;
  nowMs: number;
}) {
  useEffect(() => {
    store.prune(new Set(hosts.map((host) => host.id)));
  }, [hosts, store]);

  return (
    <>
      {hosts.map((host) => (
        <HostProvider key={host.id} host={host}>
          <HostWorksObserver
            host={host}
            store={store}
            visible={visible}
            nowMs={nowMs}
          />
        </HostProvider>
      ))}
    </>
  );
}

export function useMultiHostWorksStore(hosts: readonly HostRuntime[]) {
  const storeRef = useRef<MultiHostWorksStore | null>(null);
  if (!storeRef.current) storeRef.current = createMultiHostWorksStore();
  const store = storeRef.current;
  const dataByHost = useSyncExternalStore(store.subscribe, store.getSnapshot);
  useEffect(() => {
    store.prune(new Set(hosts.map((host) => host.id)));
  }, [hosts, store]);
  return { store, dataByHost };
}
