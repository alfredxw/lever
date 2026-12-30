import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type MutableRefObject,
  type ReactNode,
} from "react";
import {
  DndContext,
  KeyboardSensor,
  TouchSensor,
  closestCenter,
  pointerWithin,
  useDraggable,
  useDroppable,
  useSensor,
  useSensors,
  type ClientRect,
  type CollisionDetection,
} from "@dnd-kit/core";
import { sortableKeyboardCoordinates } from "@dnd-kit/sortable";
import { MouseSensor } from "@/lib/dndSensors";
import { useMutation } from "@tanstack/react-query";
import { toast } from "sonner";
import {
  AlertCircle,
  ArrowDownUp,
  Ban,
  Bookmark,
  CalendarClock,
  Check,
  ChevronRight,
  CircleCheck,
  CircleDot,
  FileText,
  Folder,
  GitPullRequest,
  Inbox,
  Kanban,
  LayoutGrid,
  List,
  NotebookPen,
  Play,
  Sparkles,
  UserRound,
  type LucideIcon,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import {
  HostProvider,
  useHost,
  useHostRegistry,
  type HostId,
  type HostRuntime,
} from "@/api/hostContext";
import {
  TaskSourceKindIssue,
  TaskSourceKindPR,
  type Agent,
  type Project,
  type Request,
  type TaskDeadlineInput,
  type TaskExecution,
  type TaskNoteSummary,
  type TaskReminderSettings,
  type TaskView,
} from "@/api/types.gen";
import { ErrorNotice, Loading } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Empty, EmptyMedia, EmptyTitle } from "@/components/ui/empty";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { AgentAvatar } from "@/features/agents/AgentAvatar";
import { RunStatus } from "@/features/chat/RunStatus";
import { ActivityTime } from "@/components/workbench/ActivityTime";
import { TaskAgentDock } from "./TaskAgentDock";
import { changeTaskWorkflow, type TaskWorkflow } from "./taskWorkflow";
import { TaskBoardActions } from "./TaskBoardActions";
import { TaskAssignee } from "./TaskAssignee";
import { TaskBoardFilter } from "./TaskBoardFilter";
import { TaskDeadlineBadge } from "./TaskDeadlineBadge";
import {
  defaultReminderSettings,
  dueFilterValues,
  matchesDueFilter,
  useClearTaskDeadline,
  useSaveTaskDeadline,
} from "./taskDeadlines";
import { TaskListView } from "./TaskListView";
import { useBoardDisplayMode } from "./taskBoardDisplay";
import { extractTaskCardTags } from "./taskDetailSummary";
import { TaskPriorityIcon } from "./TaskPriorityIcon";
import { TaskQuickCreate } from "./TaskQuickCreate";
import {
  TaskSafeDispatchButton,
  usePendingDispatch,
} from "./TaskSafeDispatch";
import { TaskSourceIcon } from "./TaskSourceIcon";
import {
  columnsByStatus,
  canHandOffTask,
  hasUnfinishedTaskRun,
  compareTasksByDeadline,
  compareTasksByPriority,
  needsAttention,
  setTaskDoneState,
  taskColumn,
  type AgentQueueMetrics,
  type BoardTask,
} from "./taskBoardModel";
import { isHiddenFromDefaultBoard, isTaskSnoozed } from "./taskTriageLogic";
import { useTaskDispatch, type TaskDispatchTarget } from "./useTaskDispatch";
import type { useTaskDrafts } from "./useTaskNote";

type Group = TaskView["group"];
export type BoardSort = "deadline" | "priority";
export type BoardView = Pick<
  TaskView,
  "group" | "sort" | "filters" | "quickFilter"
>;

const taskStatuses = [
  "todo",
  "unconfirmed",
  "running",
  "attention",
  "review",
  "done",
  "cancelled",
  "closed",
] as const;

const groups = {
  status: CircleDot,
  project: Folder,
  agent: UserRound,
} satisfies Record<Group, LucideIcon>;

type TaskCardAction = (
  task: TaskDispatchTarget,
  trigger: HTMLButtonElement,
) => void;

type ActiveCardDrag = {
  id: string;
  task: BoardTask;
  rect: ClientRect;
};

function boardTaskKey(task: Pick<BoardTask, "id" | "hostId">): string {
  return task.hostId ? `${task.hostId}::${task.id}` : task.id;
}

function parseAgentDockId(overId: string): { hostId?: HostId; agentId: string } {
  const rest = overId.slice("agent-dock:".length);
  const sep = rest.indexOf(":");
  if (sep < 0) return { agentId: rest };
  const hostId = rest.slice(0, sep) || undefined;
  const agentId = rest.slice(sep + 1);
  return { hostId, agentId };
}

export function TaskBoard({
  viewKey,
  name,
  projectContext,
  configuredProjects = [],
  consumingOnly = false,
  tasks,
  drafts,
  sourceLabels,
  reminderSettings = defaultReminderSettings,
  loading,
  failed,
  notes,
  agents,
  executions,
  workflows,
  requests = [],
  agentMetricsList,
  agentMetricsMap,
  view,
  search,
  selectedTaskId,
  selectedTaskHostId,
  showHostBadge = false,
  createTargetHosts,
  createHostId,
  onCreateHostChange,
  createHostAgents,
  agentsByHost,
  visibleTasksRef,
  detail,
  saveLabel,
  saving,
  onViewChange,
  onSave,
  onSaveAs,
  onOpen,
  onAssign,
  onOpenTriage,
  triageBanner,
  toolbarExtra,
  onAiTriage,
}: {
  viewKey: string;
  name: string;
  projectContext?: {
    projectName: string;
    subItemName: string;
    lockedDisplay?: "list" | "board";
    defaultDisplay?: "list" | "board";
  };
  configuredProjects?: readonly Project[];
  consumingOnly?: boolean;
  tasks: BoardTask[];
  drafts: ReturnType<typeof useTaskDrafts>;
  sourceLabels: Map<string, string>;
  reminderSettings?: TaskReminderSettings;
  loading: boolean;
  failed?: { error: unknown; refetch: () => unknown };
  notes: TaskNoteSummary[];
  agents: Agent[];
  executions: Map<string, TaskExecution>;
  workflows: Map<string, TaskWorkflow>;
  requests?: Request[];
  agentMetricsList: AgentQueueMetrics[];
  agentMetricsMap: Map<string, AgentQueueMetrics>;
  view: BoardView;
  search: string;
  selectedTaskId?: string;
  selectedTaskHostId?: HostId;
  showHostBadge?: boolean;
  createTargetHosts?: readonly HostRuntime[];
  createHostId?: HostId;
  onCreateHostChange?: (hostId: HostId) => void;
  createHostAgents?: Agent[];
  agentsByHost?: ReadonlyMap<HostId, Agent[]>;
  visibleTasksRef?: MutableRefObject<BoardTask[]>;
  detail?: ReactNode;
  saveLabel?: string;
  saving: boolean;
  onViewChange: (view: BoardView) => void;
  onSave: () => void;
  onSaveAs?: () => void;
  onOpen: TaskCardAction;
  onAssign: TaskCardAction;
  onOpenTriage?: () => void;
  triageBanner?: ReactNode;
  toolbarExtra?: ReactNode;
  onAiTriage?: (request: {
    scope: "selected" | "todo";
    selected?: BoardTask[];
    todo: BoardTask[];
  }) => void;
}) {
  const { t } = useTranslation();
  const host = useHost();
  const registry = useHostRegistry();
  const resolveHost = useCallback(
    (hostId?: string) => (hostId && registry.getHost(hostId)) || host,
    [host, registry],
  );
  const createHost = resolveHost(createHostId);
  const dispatch = useTaskDispatch();
  const pendingDispatch = usePendingDispatch();
  const { group, filters, quickFilter } = view;
  const sort: BoardSort = view.sort === "priority" ? "priority" : "deadline";
  const setFilters = (nextFilters: BoardView["filters"]) =>
    onViewChange({ group, sort: view.sort, filters: nextFilters, quickFilter });
  const setSort = (nextSort: BoardSort) =>
    onViewChange({ group, sort: nextSort, filters, quickFilter });

  const [storedDisplay, setDisplay] = useBoardDisplayMode(
    viewKey,
    projectContext?.defaultDisplay,
  );
  const display = projectContext?.lockedDisplay ?? storedDisplay;
  const [showDone, setShowDone] = useState(false);
  const [showCancelled, setShowCancelled] = useState(false);
  const [activeDrag, setActiveDrag] = useState<ActiveCardDrag>();
  const [nowMs, setNowMs] = useState(() => Date.now());
  const quickAssignFallbackRef = useRef<HTMLButtonElement>(null);

  const saveDeadline = useSaveTaskDeadline();
  const clearDeadline = useClearTaskDeadline();
  const handleChangeDeadline = useCallback(
    (task: BoardTask, next: TaskDeadlineInput | null) => {
      if (next === null) {
        clearDeadline.mutate(
          { taskId: task.id, hostId: task.hostId },
          { onError: (error) => toast.error(error.message) },
        );
      } else {
        saveDeadline.mutate(
          { taskId: task.id, input: next, hostId: task.hostId },
          { onError: (error) => toast.error(error.message) },
        );
      }
    },
    [clearDeadline, saveDeadline],
  );

  const activeAgents = useMemo(
    () => agents.filter((agent) => !agent.archived),
    [agents],
  );

  const requestByRunId = useMemo(() => {
    const map = new Map<string, Request>();
    for (const req of requests) {
      if (req.status === "pending" && req.runId && !map.has(req.runId)) {
        map.set(req.runId, req);
      }
    }
    return map;
  }, [requests]);

  const hasActiveDeadlines = useMemo(
    () =>
      tasks.some(
        (task) => !!task.deadline && task.deadline.urgency !== "done",
      ),
    [tasks],
  );
  useEffect(() => {
    if (!hasActiveDeadlines) return;
    const tick = () => {
      if (document.visibilityState === "visible") setNowMs(Date.now());
    };
    const timer = window.setInterval(tick, 30_000);
    document.addEventListener("visibilitychange", tick);
    return () => {
      window.clearInterval(timer);
      document.removeEventListener("visibilitychange", tick);
    };
  }, [hasActiveDeadlines]);

  const noteOptions = notes.map(({ id, title }) => ({
    id,
    label: (drafts.get(id)?.note.title ?? title).trim() || t("tasks.note"),
  }));
  const projects = new Set(tasks.map((task) => task.project));
  for (const proj of configuredProjects) {
    if (proj.name.trim()) projects.add(proj.name.trim());
  }
  // Keep selected project labels editable even if their last task was moved.
  for (const project of filters.project ?? []) projects.add(project);
  const projectOptions = [...projects].map((id) => ({
    id,
    label: id || t("tasks.noProject"),
  }));
  const namedProjects = useMemo(
    () => [...projects].filter(Boolean).sort((a, b) => a.localeCompare(b)),
    [projects],
  );

  const pendingTriageCount = useMemo(
    () =>
      tasks.filter(
        (task) =>
          task.status === "unconfirmed" && !isTaskSnoozed(task, nowMs),
      ).length,
    [tasks, nowMs],
  );

  const effectiveStatusFilter = useMemo(() => {
    if (filters.status?.length) return filters.status;
    if (showCancelled) return undefined;
    return undefined;
  }, [filters.status, showCancelled]);

  const term = search.trim().toLocaleLowerCase();
  const scoped = tasks.filter((task) => {
    if (
      consumingOnly &&
      task.status !== "running" &&
      task.status !== "attention"
    )
      return false;
    if (
      isHiddenFromDefaultBoard(task, {
        statusFilter:
          showCancelled && !filters.status?.length
            ? ["cancelled"]
            : effectiveStatusFilter,
        consumingOnly,
        hasSearch: !!term,
        hasPendingRequest: !!(
          task.execution?.runId && requestByRunId.has(task.execution.runId)
        ),
        nowMs,
      })
    )
      return false;
    if (
      !filters.remote?.length &&
      !term &&
      task.remote &&
      task.remote !== "open" &&
      task.status === "todo" &&
      (workflows.get(boardTaskKey(task)) ?? workflows.get(task.id))
        ?.disposition !== "todo" &&
      !executions.has(boardTaskKey(task)) &&
      !executions.has(task.id) &&
      !task.execution
    )
      return false;
    const values = {
      agent: task.agentId ?? "",
      note: task.noteId ?? "",
      project: task.project,
      source: task.source,
      kind: task.kind ?? "",
      remote: task.remote ?? "",
    };
    const matchesFilters =
      (Object.keys(values) as (keyof typeof values)[]).every(
        (key) => !filters[key]?.length || filters[key].includes(values[key]),
      ) && matchesDueFilter(task.deadline, filters.due ?? [], nowMs);
    return (
      matchesFilters &&
      (!term ||
        [
          task.title,
          task.noteTitle,
          task.project,
          task.agent?.name,
          task.reference,
          task.reference && task.project + task.reference,
          ...(task.meta ?? []),
          task.summary,
        ].some((value) => value?.toLocaleLowerCase().includes(term)))
    );
  });

  const explicitDoneFilter = !!filters.status?.includes("done");
  const showingDone = showDone || explicitDoneFilter;

  const shown = scoped.filter((task) => {
    if (filters.status?.length) {
      return filters.status.some(
        (status) =>
          status === task.status ||
          status === taskColumn(task.status) ||
          (status === "attention" && needsAttention(task)),
      );
    }
    if (
      (group === "status" || display === "list") &&
      !showingDone &&
      task.status === "done"
    ) {
      return false;
    }
    return true;
  });

  if (visibleTasksRef) {
    visibleTasksRef.current = shown;
  }

  const acceptTask = useMutation({
    mutationFn: (task: BoardTask) =>
      changeTaskWorkflow(task, "accept", undefined, resolveHost(task.hostId).client),
    onError: (error) => toast.error(error.message),
  });

  const completeTask = useMutation({
    mutationFn: ({ task, done }: { task: BoardTask; done: boolean }) =>
      setTaskDoneState(
        task,
        done,
        t("tasks.sourceRemoved"),
        resolveHost(task.hostId).client,
      ),
    onError: (error) => toast.error(error.message),
  });

  const approveRequest = useMutation({
    mutationFn: ({
      hostId,
      requestId,
    }: {
      hostId?: HostId;
      requestId: string;
    }) => resolveHost(hostId).api(`/requests/${requestId}/answer`, { allow: true }),
    onError: (error) => toast.error(error.message),
    onSuccess: (_data, vars) => {
      const targetClient = resolveHost(vars.hostId).client;
      void targetClient.invalidateQueries({ queryKey: ["overview"] });
      void targetClient.invalidateQueries({ queryKey: ["issues"] });
    },
  });

  const retryRun = useMutation({
    mutationFn: ({ hostId, runId }: { hostId?: HostId; runId: string }) =>
      resolveHost(hostId).api(`/runs/${runId}/retry`, {
        commandId: crypto.randomUUID(),
      }),
    onError: (error) => toast.error(error.message),
    onSuccess: (_data, vars) => {
      const targetClient = resolveHost(vars.hostId).client;
      void targetClient.invalidateQueries({ queryKey: ["overview"] });
      void targetClient.invalidateQueries({ queryKey: ["issues"] });
    },
  });

  const columns = new Map<
    string,
    { label: string; hostId?: HostId; tasks: BoardTask[] }
  >();
  if (group === "status") {
    const visibleColumns = new Set(
      shown.map(({ status }) => taskColumn(status)),
    );
    for (const status of [...columnsByStatus, "closed"] as const) {
      if (filters.status?.length) {
        if (!visibleColumns.has(status) && !filters.status.includes(status))
          continue;
      } else {
        if (status === "closed") continue;
        if (status === "done" && !showingDone) continue;
      }
      columns.set(status, {
        label: t("tasks.status." + status),
        tasks: [],
      });
    }
  }
  for (const task of shown) {
    const key =
      group === "status"
        ? taskColumn(task.status)
        : group === "agent"
          ? task.hostId
            ? `${task.hostId}::${task.agentId ?? ""}`
            : (task.agentId ?? "")
          : task.project;
    let column = columns.get(key);
    if (!column) {
      column = {
        label:
          group === "agent"
            ? (task.agent?.name ?? t("tasks.unassigned"))
            : task.project || t("tasks.noProject"),
        hostId: group === "agent" ? task.hostId : undefined,
        tasks: [],
      };
      columns.set(key, column);
    }
    column.tasks.push(task);
  }

  const sensors = useSensors(
    useSensor(MouseSensor, { activationConstraint: { distance: 8 } }),
    useSensor(TouchSensor, {
      activationConstraint: { delay: 200, tolerance: 5 },
    }),
    useSensor(KeyboardSensor, {
      coordinateGetter: sortableKeyboardCoordinates,
      keyboardCodes: { start: ["Space"], cancel: ["Escape"], end: ["Space"] },
    }),
  );

  const collisionDetection = useCallback<CollisionDetection>((args) => {
    const hits = args.pointerCoordinates ? pointerWithin(args) : [];
    const dockHit = hits.find((hit) =>
      String(hit.id).startsWith("agent-dock:"),
    );
    if (dockHit) return [dockHit];

    const columnHit = hits.find((hit) =>
      String(hit.id).startsWith("column:"),
    );
    if (columnHit) return [columnHit];

    return closestCenter(args);
  }, []);

  function activeAgentsForTask(task: BoardTask): Agent[] {
    const list =
      (task.hostId && agentsByHost?.get(task.hostId)) ??
      (task.hostId ? registry.overviews.get(task.hostId)?.data?.agents : undefined) ??
      agents;
    return list.filter((item) => !item.archived);
  }

  async function enqueueTaskDirect(task: BoardTask, agentId: string) {
    const agent = activeAgentsForTask(task).find((item) => item.id === agentId);
    if (!agent) return;
    try {
      await dispatch(task, { agentId: agent.id });
    } catch (error) {
      toast.error(error instanceof Error ? error.message : String(error));
    }
  }

  function handleQuickEnqueue(task: BoardTask, trigger?: HTMLButtonElement) {
    if (pendingDispatch) {
      pendingDispatch.smartDispatch(task, { trigger });
      return;
    }
    const hostActiveAgents = activeAgentsForTask(task);
    const directAgent =
      hostActiveAgents.find((item) => item.id === task.agentId) ??
      (hostActiveAgents.length === 1 ? hostActiveAgents[0] : undefined);
    if (directAgent) {
      void enqueueTaskDirect(task, directAgent.id);
    } else if (trigger || quickAssignFallbackRef.current) {
      onAssign(task, trigger ?? quickAssignFallbackRef.current!);
    }
  }

  function handleDragEnd(_activeId: string, overId: string | undefined, task: BoardTask | undefined) {
    setActiveDrag(undefined);
    if (!overId || !task) return;

    if (overId.startsWith("agent-dock:")) {
      const { hostId: targetHostId, agentId: targetAgentId } =
        parseAgentDockId(overId);
      if (targetHostId && task.hostId && targetHostId !== task.hostId) {
        toast.info(
          t("tasks.crossDeviceDropUnsupported", {
            defaultValue: "不能跨设备拖放派发到另一台设备的 Agent",
          }),
        );
        return;
      }
      if (canHandOffTask(task)) {
        void enqueueTaskDirect(task, targetAgentId);
      }
      return;
    }

    if (overId === "column:done") {
      if (task.status === "review" || task.status === "todo") {
        completeTask.mutate({ task, done: true });
      }
      return;
    }

    if (overId === "column:todo" && task.status !== "todo") {
      void changeTaskWorkflow(
        task,
        "todo",
        undefined,
        resolveHost(task.hostId).client,
      ).catch((error: Error) => toast.error(error.message));
    }
  }

  const filterCount = Object.values(filters).reduce(
    (count, values) => count + values.length,
    0,
  );
  const GroupIcon = groups[group];

  const defaultCreateAgent =
    filters.agent?.length === 1 && filters.agent[0] !== ""
      ? filters.agent[0]
      : undefined;
  const defaultCreateProject =
    projectContext?.projectName ??
    (filters.project?.length === 1 && filters.project[0] !== ""
      ? filters.project[0]
      : undefined);

  function renderCard(task: BoardTask) {
    const canDragCrossColumn = display === "board";
    const pendingRequest = task.execution?.runId
      ? requestByRunId.get(task.execution.runId)
      : undefined;
    const canRetry =
      !!task.execution?.runId &&
      !task.execution.automationId &&
      (task.execution.status === "failed" ||
        task.execution.status === "interrupted");
    const canEditDeadline =
      task.record !== "automation" &&
      task.status !== "done" &&
      task.status !== "closed";
    return (
      <TaskCard
        key={boardTaskKey(task)}
        task={task}
        group={group}
        showHostBadge={showHostBadge}
        sourceLabel={sourceLabels.get(task.source) ?? task.source}
        nowMs={nowMs}
        reminderSettings={reminderSettings}
        selected={
          task.id === selectedTaskId &&
          (!selectedTaskHostId ||
            !task.hostId ||
            task.hostId === selectedTaskHostId)
        }
        draggable={canDragCrossColumn}
        activeDrag={activeDrag}
        pendingRequest={pendingRequest}
        approving={approveRequest.isPending}
        retrying={retryRun.isPending}
        onOpen={onOpen}
        onAssign={onAssign}
        onQuickEnqueue={handleQuickEnqueue}
        onChangeDeadline={
          canEditDeadline
            ? (next) => handleChangeDeadline(task, next)
            : undefined
        }
        onApproveRequest={
          pendingRequest
            ? () =>
                approveRequest.mutate({
                  hostId: task.hostId,
                  requestId: pendingRequest.id,
                })
            : undefined
        }
        onRetryRun={
          canRetry
            ? () =>
                retryRun.mutate({
                  hostId: task.hostId,
                  runId: task.execution!.runId,
                })
            : undefined
        }
        onAccept={
          task.status === "unconfirmed"
            ? () => acceptTask.mutate(task)
            : undefined
        }
        onAcceptAndEnqueue={
          task.status === "unconfirmed" && activeAgentsForTask(task).length > 0
            ? (trigger) => handleQuickEnqueue(task, trigger)
            : undefined
        }
        onQuickComplete={
          task.status === "review" &&
          !(
            resolveHost(task.hostId).isRemote &&
            Boolean(resolveHost(task.hostId).node?.readOnlyFs) &&
            (task.record === "note" || task.record === "automation")
          )
            ? () => completeTask.mutate({ task, done: true })
            : undefined
        }
      />
    );
  }

  const todoBacklog = useMemo(() => {
    const comparator =
      sort === "priority" ? compareTasksByPriority : compareTasksByDeadline;
    return shown
      .filter(
        (task) =>
          task.record !== "automation" &&
          (task.status === "todo" || task.status === "unconfirmed"),
      )
      .sort(comparator);
  }, [shown, sort]);

  const content =
    loading && !shown.length ? (
      <Loading />
    ) : failed && !shown.length ? (
      <ErrorNotice error={failed.error} retry={() => void failed.refetch()} />
    ) : !shown.length ? (
      <Empty>
        <EmptyMedia variant="icon">
          <LayoutGrid />
        </EmptyMedia>
        <EmptyTitle>
          {t(filterCount || term ? "tasks.noMatches" : "tasks.emptyBoard")}
        </EmptyTitle>
        {!!filterCount && (
          <Button variant="outline" size="sm" onClick={() => setFilters({})}>
            {t("tasks.clearFilters")}
          </Button>
        )}
        {!filterCount && !term && !consumingOnly && pendingTriageCount > 0 && onOpenTriage && (
          <Button variant="outline" size="sm" onClick={onOpenTriage}>
            <Inbox data-icon="inline-start" />
            {t("tasks.goToPendingTriage", { count: pendingTriageCount })}
          </Button>
        )}
      </Empty>
    ) : display === "list" ? (
      <TaskListView
        tasks={shown}
        group={group}
        sort={sort}
        agents={agents}
        agentMetrics={agentMetricsMap}
        reminderSettings={reminderSettings}
        selectedTaskId={selectedTaskId}
        selectedTaskHostId={selectedTaskHostId}
        showHostBadge={showHostBadge}
        activeDrag={activeDrag}
        nowMs={nowMs}
        onOpen={onOpen}
        onAssign={onAssign}
        onAccept={(task) => acceptTask.mutate(task)}
        onQuickComplete={(task) => {
          const targetHost = resolveHost(task.hostId);
          if (
            targetHost.isRemote &&
            Boolean(targetHost.node?.readOnlyFs) &&
            (task.record === "note" || task.record === "automation")
          ) {
            return;
          }
          completeTask.mutate({ task, done: true });
        }}
        onChangeDeadline={handleChangeDeadline}
        onAiTriage={
          !consumingOnly && onAiTriage
            ? (selected) =>
                onAiTriage({ scope: "selected", selected, todo: todoBacklog })
            : undefined
        }
      />
    ) : (
      <div
        className="task-board-columns"
        data-group={group}
        data-column-count={columns.size}
      >
        {[...columns].map(([key, { label, hostId: columnHostId, tasks: columnTasks }]) => {
          const agent = group === "agent" ? columnTasks[0]?.agent : undefined;
          const columnHost = resolveHost(columnHostId);
          const droppableColumn =
            group === "status" && (key === "todo" || key === "done");
          const comparator =
            sort === "priority"
              ? compareTasksByPriority
              : compareTasksByDeadline;
          const sortedColumnTasks =
            group === "status" && key === "running"
              ? [...columnTasks].sort((a, b) => {
                  const attDiff =
                    Number(needsAttention(b)) - Number(needsAttention(a));
                  if (attDiff !== 0) return attDiff;
                  return comparator(a, b);
                })
              : group === "status" && key === "done"
                ? columnTasks
                : [...columnTasks].sort(comparator);
          return (
            <BoardColumn
              key={key}
              columnKey={key}
              label={label}
              count={columnTasks.length}
              group={group}
              agent={agent}
              agentHost={columnHost}
              hostName={
                showHostBadge && group === "agent"
                  ? columnTasks[0]?.hostName
                  : undefined
              }
              GroupIcon={GroupIcon}
              droppable={droppableColumn}
              activeDragTask={activeDrag?.task}
              headerAction={
                !consumingOnly &&
                onAiTriage &&
                activeAgents.length > 0 &&
                group === "status" &&
                key === "todo" &&
                todoBacklog.length > 0 ? (
                  <Button
                    type="button"
                    variant="ghost"
                    size="xs"
                    className="ml-auto h-6 px-1.5 text-[11px]"
                    title={t("tasks.aiTriage.triggerTodoColumn")}
                    onClick={() =>
                      onAiTriage({ scope: "todo", todo: todoBacklog })
                    }
                  >
                    <Sparkles className="size-3" aria-hidden="true" />
                    <span>{t("tasks.aiTriage.shortTrigger")}</span>
                  </Button>
                ) : undefined
              }
            >
              {columnTasks.length === 0 ? (
                <div className="task-board-column-empty">
                  {t("tasks.emptyColumn")}
                </div>
              ) : (
                <ul className="task-board-cards">
                  {sortedColumnTasks.map((task) => renderCard(task))}
                </ul>
              )}
            </BoardColumn>
          );
        })}
      </div>
    );

  return (
    <section className="tasks-board">
      <header className="task-board-toolbar">
        <div className="task-board-heading">
          {projectContext ? (
            <div className="task-board-breadcrumb">
              <Folder
                className="size-3.5 shrink-0 text-muted-foreground"
                aria-hidden="true"
              />
              <span className="task-board-crumb-project truncate">
                {projectContext.projectName}
              </span>
              <ChevronRight
                className="size-3.5 shrink-0 text-muted-foreground/60"
                aria-hidden="true"
              />
              <h1 className="truncate" title={projectContext.subItemName}>
                {projectContext.subItemName}
              </h1>
            </div>
          ) : (
            <>
              <LayoutGrid
                className="size-4 shrink-0 text-muted-foreground"
                aria-hidden="true"
              />
              <h1 className="truncate" title={name}>
                {name}
              </h1>
            </>
          )}
          {!loading && !failed && (
            <span className="task-board-total">
              {t("tasks.boardTotal", { count: shown.length })}
            </span>
          )}
          {saveLabel && (
            <Button
              variant="outline"
              size="sm"
              className="ml-auto"
              onClick={onSave}
              disabled={saving}
            >
              <Bookmark data-icon="inline-start" />
              {saveLabel}
            </Button>
          )}
        </div>
        <div className="task-board-controls">
          <TaskBoardFilter
            filters={filters}
            count={filterCount}
            quickFilter={quickFilter}
            onChange={setFilters}
            onQuickFilterChange={(nextQuickFilter) =>
              onViewChange({
                group,
                sort: view.sort,
                filters,
                quickFilter: nextQuickFilter,
              })
            }
            onSaveAs={onSaveAs}
            fields={[
              {
                id: "due",
                label: t("tasks.deadline.label"),
                icon: CalendarClock,
                options: dueFilterValues.map((id) => ({
                  id,
                  label: t("tasks.deadline.filter." + id),
                })),
              },
              {
                id: "status",
                label: t("tasks.filterStatus"),
                icon: CircleDot,
                options: taskStatuses.map((id) => ({
                  id,
                  label: t("tasks.status." + id),
                })),
              },
              {
                id: "project",
                label: t("tasks.project"),
                icon: Folder,
                options: projectOptions,
              },
              {
                id: "agent",
                label: t("tasks.assignee"),
                icon: UserRound,
                options: [
                  { id: "", label: t("tasks.unassigned") },
                  ...agents.map(({ id, name }) => ({ id, label: name })),
                ],
              },
              {
                id: "note",
                label: t("tasks.filterNote"),
                icon: NotebookPen,
                options: noteOptions,
              },
              {
                id: "source",
                label: t("tasks.filterSource"),
                icon: FileText,
                options: [...sourceLabels].map(([id, label]) => ({
                  id,
                  label,
                })),
              },
              {
                id: "kind",
                label: t("tasks.filterKind"),
                icon: GitPullRequest,
                options: [
                  ...new Set([
                    TaskSourceKindIssue,
                    TaskSourceKindPR,
                    ...tasks.flatMap((task) => (task.kind ? [task.kind] : [])),
                    ...(filters.kind ?? []),
                  ]),
                ].map((id) => ({
                  id,
                  label: t("tasks.kind." + id, { defaultValue: id }),
                  shortLabel: id === TaskSourceKindPR ? "PR" : undefined,
                  icon:
                    id === TaskSourceKindIssue
                      ? CircleDot
                      : id === TaskSourceKindPR
                        ? GitPullRequest
                        : undefined,
                })),
              },
              {
                id: "remote",
                label: t("tasks.filterRemote"),
                icon: CircleCheck,
                options: [
                  ...new Set([
                    ...tasks.flatMap((task) =>
                      task.remote ? [task.remote] : [],
                    ),
                    ...(filters.remote ?? []),
                  ]),
                ].map((id) => ({ id, label: t("tasks.remote." + id) })),
              },
            ]}
          />
          <ToggleGroup
            type="single"
            variant="segmented"
            size="sm"
            aria-label={t("tasks.sort.label")}
            value={sort}
            onValueChange={(value) => {
              if (value === "deadline" || value === "priority") setSort(value);
            }}
          >
            <ToggleGroupItem value="deadline" title={t("tasks.sort.deadlineHint")}>
              <ArrowDownUp className="size-3.5" aria-hidden="true" />
              <span>{t("tasks.sort.deadline")}</span>
            </ToggleGroupItem>
            <ToggleGroupItem value="priority" title={t("tasks.sort.priorityHint")}>
              <span>{t("tasks.sort.priority")}</span>
            </ToggleGroupItem>
          </ToggleGroup>
          <ToggleGroup
            type="single"
            variant="segmented"
            size="sm"
            className="task-board-group"
            aria-label={t("tasks.group")}
            value={group}
            onValueChange={(value) => {
              if (value)
                onViewChange({
                  group: value as Group,
                  sort: view.sort,
                  filters,
                  quickFilter,
                });
            }}
          >
            {Object.keys(groups).map((id) => (
              <ToggleGroupItem key={id} value={id}>
                {t("tasks.group." + id)}
              </ToggleGroupItem>
            ))}
          </ToggleGroup>
          {!consumingOnly &&
            !filters.status?.includes("unconfirmed") &&
            pendingTriageCount > 0 &&
            onOpenTriage && (
              <Button
                type="button"
                variant="ghost"
                size="xs"
                className="task-triage-pill"
                onClick={onOpenTriage}
              >
                <Inbox className="size-3.5" aria-hidden="true" />
                <span className="tabular-nums">
                  {t("tasks.pendingTriagePill", { count: pendingTriageCount })}
                </span>
              </Button>
            )}
          {!consumingOnly &&
            onAiTriage &&
            activeAgents.length > 0 &&
            (todoBacklog.length > 0 || pendingTriageCount > 0) && (
              <Button
                type="button"
                variant="outline"
                size="xs"
                onClick={() =>
                  onAiTriage({ scope: "todo", todo: todoBacklog })
                }
              >
                <Sparkles className="size-3.5" aria-hidden="true" />
                <span>{t("tasks.aiTriage.trigger")}</span>
              </Button>
            )}
          {toolbarExtra}
          {!filters.status?.length && (group === "status" || display === "list") && (
            <Button
              ref={quickAssignFallbackRef}
              type="button"
              variant="ghost"
              size="xs"
              className="task-show-done-btn"
              aria-pressed={showingDone}
              data-active={showingDone || undefined}
              onClick={() => setShowDone((prev) => !prev)}
            >
              {t("tasks.showDone")}
            </Button>
          )}
          {!consumingOnly &&
            !filters.status?.length &&
            display === "list" && (
              <Button
                type="button"
                variant="ghost"
                size="xs"
                className="task-show-done-btn"
                aria-pressed={showCancelled}
                data-active={showCancelled || undefined}
                onClick={() => setShowCancelled((prev) => !prev)}
              >
                <Ban className="size-3" aria-hidden="true" />
                <span>{t("tasks.showCancelled")}</span>
              </Button>
            )}
          {!projectContext?.lockedDisplay && (
            <ToggleGroup
              type="single"
              variant="segmented"
              size="sm"
              aria-label={t("tasks.display")}
              value={display}
              onValueChange={(value) => {
                if (value === "board" || value === "list") setDisplay(value);
              }}
            >
              <ToggleGroupItem value="board">
                <Kanban className="size-3.5" aria-hidden="true" />
                <span>{t("tasks.display.board")}</span>
              </ToggleGroupItem>
              <ToggleGroupItem value="list">
                <List className="size-3.5" aria-hidden="true" />
                <span>{t("tasks.display.list")}</span>
              </ToggleGroupItem>
            </ToggleGroup>
          )}
        </div>
      </header>

      <DndContext
        id="task-board-dnd"
        sensors={sensors}
        collisionDetection={collisionDetection}
        onDragStart={({ active, activatorEvent }) => {
          const task = active.data.current?.task as BoardTask | undefined;
          const el = (activatorEvent.target as HTMLElement | null)?.closest(
            ".task-board-card, .task-list-row",
          );
          if (task && el) {
            setActiveDrag({
              id: String(active.id),
              task,
              rect: el.getBoundingClientRect(),
            });
          }
        }}
        onDragMove={({ active }) => {
          const rect = active.rect.current.translated;
          if (rect) {
            setActiveDrag((current) => (current ? { ...current, rect } : current));
          }
        }}
        onDragCancel={() => setActiveDrag(undefined)}
        onDragEnd={({ active, over }) =>
          handleDragEnd(
            String(active.id),
            over ? String(over.id) : undefined,
            active.data.current?.task as BoardTask | undefined,
          )
        }
      >
        <TaskAgentDock
          metrics={agentMetricsList}
          selectedAgents={filters.agent ?? []}
          showHostBadge={showHostBadge}
          draggingTask={!!activeDrag && canHandOffTask(activeDrag.task)}
          onToggleAgentFilter={(agentId) => {
            const current = filters.agent ?? [];
            const next = current.includes(agentId)
              ? current.filter((id) => id !== agentId)
              : [agentId];
            setFilters({ ...filters, agent: next.length ? next : undefined });
          }}
        />

        <div className="task-board-subbar">
          <HostProvider host={createHost}>
            <TaskQuickCreate
              agents={createHostAgents ?? agents}
              projects={namedProjects}
              defaultAgentId={defaultCreateAgent}
              defaultProject={defaultCreateProject}
              reminderSettings={reminderSettings}
              targetHosts={createTargetHosts}
              selectedHostId={createHost.id}
              onTargetHostChange={onCreateHostChange}
              onNeedsDispatch={onAssign}
            />
          </HostProvider>
        </div>
        {triageBanner}

        <div className="task-board-workspace">
          <div className="task-board-body">
            {failed && shown.length > 0 && (
              <ErrorNotice
                error={failed.error}
                retry={() => void failed.refetch()}
              />
            )}
            {content}
          </div>
          {detail}
        </div>
      </DndContext>
    </section>
  );
}

function BoardColumn({
  columnKey,
  label,
  count,
  group,
  agent,
  agentHost,
  hostName,
  GroupIcon,
  droppable,
  activeDragTask,
  headerAction,
  children,
}: {
  columnKey: string;
  label: string;
  count: number;
  group: Group;
  agent?: Agent;
  agentHost?: HostRuntime;
  hostName?: string;
  GroupIcon: LucideIcon;
  droppable: boolean;
  activeDragTask?: BoardTask;
  headerAction?: ReactNode;
  children: ReactNode;
}) {
  const { t } = useTranslation();
  const accepts =
    droppable &&
    !!activeDragTask &&
    ((columnKey === "todo" && activeDragTask.status !== "todo") ||
      (columnKey === "done" &&
        (activeDragTask.status === "review" ||
          activeDragTask.status === "todo")));

  const { setNodeRef, isOver } = useDroppable({
    id: `column:${columnKey}`,
    disabled: !droppable,
    data: { type: "column", columnKey },
  });

  const dropHint =
    columnKey === "todo"
      ? t("tasks.dropColumnTodo")
      : columnKey === "done"
        ? t("tasks.dropColumnDone")
        : "";

  return (
    <section
      ref={setNodeRef}
      className="task-board-column"
      data-column={columnKey}
      data-drop-accept={accepts || undefined}
      data-drop-over={(accepts && isOver) || undefined}
    >
      <h2 className="task-board-column-title">
        {group === "status" ? (
          <span
            className="task-dot"
            data-status={columnKey}
            aria-hidden="true"
          />
        ) : agent ? (
          agentHost ? (
            <HostProvider host={agentHost}>
              <AgentAvatar agent={agent} size="sm" />
            </HostProvider>
          ) : (
            <AgentAvatar agent={agent} size="sm" />
          )
        ) : (
          <GroupIcon
            className="size-3.5 shrink-0 text-muted-foreground"
            aria-hidden="true"
          />
        )}
        <span className="truncate" title={label}>
          {label}
        </span>
        {hostName && (
          <span className="task-list-tag task-host-tag shrink-0">
            {hostName}
          </span>
        )}
        <small className="task-board-column-count">{count}</small>
        {accepts && isOver && dropHint ? (
          <span className="task-board-column-drop-hint">{dropHint}</span>
        ) : (
          headerAction
        )}
      </h2>
      <div className="task-board-column-scroll">{children}</div>
    </section>
  );
}

function TaskCard({
  task,
  group,
  showHostBadge = false,
  sourceLabel,
  nowMs,
  reminderSettings,
  selected,
  draggable,
  activeDrag,
  pendingRequest,
  approving,
  retrying,
  onOpen,
  onAssign,
  onQuickEnqueue,
  onChangeDeadline,
  onApproveRequest,
  onRetryRun,
  onAccept,
  onAcceptAndEnqueue,
  onQuickComplete,
}: {
  task: BoardTask;
  group: Group;
  showHostBadge?: boolean;
  sourceLabel: string;
  nowMs: number;
  reminderSettings: TaskReminderSettings;
  selected: boolean;
  draggable: boolean;
  activeDrag?: ActiveCardDrag;
  pendingRequest?: Request;
  approving?: boolean;
  retrying?: boolean;
  onOpen: TaskCardAction;
  onAssign: TaskCardAction;
  onQuickEnqueue: (task: BoardTask, trigger?: HTMLButtonElement) => void;
  onChangeDeadline?: (next: TaskDeadlineInput | null) => void;
  onApproveRequest?: () => void;
  onRetryRun?: () => void;
  onAccept?: () => void;
  onAcceptAndEnqueue?: (trigger: HTMLButtonElement) => void;
  onQuickComplete?: () => void;
}) {
  const { t } = useTranslation();
  const host = useHost();
  const registry = useHostRegistry();
  const taskHost = (task.hostId && registry.getHost(task.hostId)) || host;
  const pendingDispatch = usePendingDispatch();
  const dragId = `card:${boardTaskKey(task)}`;
  const {
    isDragging,
    setNodeRef,
    setActivatorNodeRef,
    attributes,
    listeners,
  } = useDraggable({
    id: dragId,
    disabled: !draggable,
    data: { task },
  });

  const cardRef = useCallback(
    (node: HTMLLIElement | null) => {
      setNodeRef(node);
      if (selected) revealCard(node);
    },
    [setNodeRef, selected],
  );

  const project = group === "project" ? "" : task.project;
  const context =
    project || (!task.reference && (task.noteTitle || sourceLabel));
  const showNote = !!project && !!task.noteTitle && project !== task.noteTitle;
  const cardTags = useMemo(
    () =>
      extractTaskCardTags(task, {
        contextTag: context || undefined,
        maxChips: 2,
      }),
    [task, context],
  );
  const runStatus =
    (task.status === "running" || task.status === "attention" ||
      (task.status === "todo" && hasUnfinishedTaskRun(task.execution))) &&
    task.execution?.status;
  const showStatus = group !== "status" && (!runStatus || task.status === "todo");
  const isFailed =
    task.status === "attention" &&
    (task.execution?.status === "failed" ||
      task.execution?.status === "interrupted");

  const floatingRect =
    isDragging && activeDrag?.id === dragId ? activeDrag.rect : undefined;

  const canDrag = draggable;

  return (
    <li
      ref={cardRef}
      className="task-board-card-slot"
      data-dragging={isDragging || undefined}
      style={floatingRect ? { height: floatingRect.height } : undefined}
    >
      <div
        className="task-board-card"
        data-selected={selected}
        data-dragging={isDragging || undefined}
        data-status={task.status}
        data-attention={(needsAttention(task) && !isFailed) || undefined}
        data-failed={isFailed || undefined}
        data-overdue={task.deadline?.urgency === "overdue" || undefined}
        style={
          floatingRect
            ? {
                position: "fixed",
                left: floatingRect.left,
                top: floatingRect.top,
                width: floatingRect.width,
                height: floatingRect.height,
                zIndex: 40,
                pointerEvents: "none",
              }
            : undefined
        }
      >
        <Button
          ref={canDrag ? setActivatorNodeRef : undefined}
          {...(canDrag ? attributes : {})}
          {...(canDrag ? listeners : {})}
          variant="ghost"
          className="task-board-card-open"
          aria-haspopup="dialog"
          aria-expanded={selected}
          onClick={(event) => onOpen(task, event.currentTarget)}
        >
          <span className="task-board-card-meta">
            <span className="task-board-card-context">
              <TaskSourceIcon
                pluginId={task.pluginId}
                contributionId={task.contributionId}
                source={task.source}
                size={12}
                className="shrink-0 opacity-75"
              />
              {task.priority && <TaskPriorityIcon priority={task.priority} />}
              {context && (
                <span className="truncate" title={context}>
                  {context}
                </span>
              )}
              {task.reference && (
                <span className="shrink-0 font-mono">{task.reference}</span>
              )}
            </span>
            <span className="task-board-card-badges">
              {pendingDispatch?.hasPending(task) && (
                <span className="task-status-chip" data-status="running">
                  {t("tasks.dispatchPendingBadge")}
                </span>
              )}
              {runStatus && <RunStatus status={runStatus} />}
              {!runStatus && task.status === "review" && (
                <span className="task-status-chip" data-status="review">
                  {t("tasks.status.review")}
                </span>
              )}
              {!runStatus && task.status === "unconfirmed" && (
                <span className="task-status-chip">
                  {t("tasks.status.unconfirmed")}
                </span>
              )}
            </span>
          </span>
          <span
            className="task-board-card-title line-clamp-2"
            title={task.title}
          >
            {task.title}
          </span>
          {(showStatus ||
            showNote ||
            task.remote ||
            cardTags.length > 0 ||
            (showHostBadge && !!task.hostName)) && (
            <span className="task-board-card-tags">
              {showHostBadge && task.hostName && (
                <span
                  className="task-list-tag task-host-tag truncate"
                  title={task.hostName}
                >
                  {task.hostName}
                </span>
              )}
              {showStatus && (
                <span className="task-status-chip" data-status={task.status}>
                  <span
                    className="task-dot"
                    data-status={task.status}
                    aria-hidden="true"
                  />
                  {t("tasks.status." + task.status)}
                </span>
              )}
              {showNote && (
                <span className="task-list-tag truncate" title={task.noteTitle}>
                  {task.noteTitle}
                </span>
              )}
              {cardTags.map((tag, index) => (
                <span
                  key={`${tag}-${index}`}
                  className="task-list-tag truncate"
                  title={tag}
                >
                  {tag}
                </span>
              ))}
              {task.remote && (
                <span className="task-list-tag">
                  {t("tasks.remote." + task.remote)}
                </span>
              )}
            </span>
          )}
        </Button>

        {pendingRequest && (
          <div className="task-card-approval-strip">
            <span
              className="task-card-strip-text truncate"
              title={pendingRequest.detail || pendingRequest.title}
            >
              <AlertCircle className="size-3 shrink-0" aria-hidden="true" />
              <span className="truncate">{pendingRequest.title}</span>
            </span>
            {onApproveRequest && (
              <Button
                type="button"
                variant="outline"
                size="xs"
                className="task-card-micro-btn task-btn-positive"
                disabled={approving}
                onClick={onApproveRequest}
              >
                {t("tasks.approveQuick")}
              </Button>
            )}
          </div>
        )}

        {!pendingRequest && isFailed && (
          <div className="task-card-retry-strip">
            <span className="task-card-strip-text truncate">
              {t("status." + (task.execution?.status ?? "failed"))}
            </span>
            {onRetryRun && (
              <Button
                type="button"
                variant="outline"
                size="xs"
                className="task-card-micro-btn task-btn-danger"
                disabled={retrying}
                onClick={onRetryRun}
              >
                {t("tasks.retryQuick")}
              </Button>
            )}
          </div>
        )}

        {task.deadline && (
          <div className="task-board-card-deadline-row">
            <TaskDeadlineBadge
              deadline={task.deadline}
              nowMs={nowMs}
              defaultRemindOffsets={reminderSettings.defaultRemindOffsets}
              allDayReminderTime={reminderSettings.allDayReminderTime}
              editable={!!onChangeDeadline}
              onChange={onChangeDeadline}
            />
          </div>
        )}

        <div className="task-board-card-footer">
          <HostProvider host={taskHost}>
            <TaskAssignee agent={task.agent} assigned={!!task.agentId} />
          </HostProvider>

          {task.status === "unconfirmed" && (onAccept || onAcceptAndEnqueue) ? (
            <span className="task-card-footer-actions">
              {onAccept && (
                <Button
                  type="button"
                  variant="ghost"
                  size="xs"
                  className="task-card-micro-btn"
                  onClick={onAccept}
                >
                  {t("tasks.acceptTask")}
                </Button>
              )}
              {onAcceptAndEnqueue && (
                <Button
                  type="button"
                  size="xs"
                  className="task-card-micro-btn"
                  onClick={(event) => onAcceptAndEnqueue(event.currentTarget)}
                >
                  {t("tasks.acceptAndEnqueue")}
                </Button>
              )}
            </span>
          ) : canHandOffTask(task) ? (
            pendingDispatch ? (
              <TaskSafeDispatchButton
                task={task}
                size="xs"
                variant="outline"
                unassignedAriaLabel={t("tasks.assign")}
                className="task-card-inline-action"
              />
            ) : (
              <Button
                type="button"
                variant="outline"
                size="xs"
                className="task-card-micro-btn task-card-inline-action"
                aria-label={t("tasks.assign")}
                title={t("tasks.assign")}
                aria-haspopup={task.agentId ? undefined : "dialog"}
                onClick={(event) => {
                  if (task.agentId) onQuickEnqueue(task, event.currentTarget);
                  else onAssign(task, event.currentTarget);
                }}
              >
                <Play className="size-2.5 fill-current" aria-hidden="true" />
                {t("tasks.enqueue")}
              </Button>
            )
          ) : onQuickComplete ? (
            <Button
              type="button"
              variant="outline"
              size="xs"
              className="task-card-micro-btn task-btn-positive"
              aria-label={t("tasks.complete")}
              title={t("tasks.complete")}
              onClick={onQuickComplete}
            >
              <Check className="size-3" aria-hidden="true" />
              {t("tasks.reviewQuick")}
            </Button>
          ) : task.execution?.activityAt ? (
            <ActivityTime timestamp={task.execution.activityAt} compact />
          ) : null}
          <TaskBoardActions
            task={task}
            status={task.status}
            snoozedUntil={task.snoozedUntil}
            nowMs={nowMs}
          />
        </div>
      </div>
    </li>
  );
}

function revealCard(card: HTMLLIElement | null) {
  card?.scrollIntoView({ block: "nearest", inline: "nearest" });
}
