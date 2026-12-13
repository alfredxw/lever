import { useMemo, useRef, useState } from "react";
import { useDraggable, type ClientRect } from "@dnd-kit/core";
import {
  AlarmClock,
  Archive,
  ArchiveRestore,
  ArrowUpRight,
  Check,
  Clock,
  Folder,
  PauseCircle,
  Sparkles,
  Undo2,
  UserRound,
  X,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import {
  HostProvider,
  useHost,
  useHostRegistry,
  type HostId,
} from "@/api/hostContext";
import type {
  Agent,
  TaskDeadlineInput,
  TaskReminderSettings,
  TaskView,
} from "@/api/types.gen";
import { ActivityTime } from "@/components/workbench/ActivityTime";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@/components/ui/popover";
import { AgentAvatar } from "@/features/agents/AgentAvatar";
import { RunStatus } from "@/features/chat/RunStatus";
import { TaskAssignee } from "./TaskAssignee";
import { TaskBoardActions } from "./TaskBoardActions";
import { TaskDeadlineBadge } from "./TaskDeadlineBadge";
import { defaultReminderSettings } from "./taskDeadlines";
import { extractTaskDetails } from "./taskDetailSummary";
import { TaskPriorityIcon } from "./TaskPriorityIcon";
import { TaskSnoozeMenu } from "./TaskSnoozeMenu";
import { TaskSourceIcon } from "./TaskSourceIcon";
import {
  canSnoozeTask,
  computeRangeSelection,
  formatSnoozeUntilLabel,
  isTaskSnoozed,
} from "./taskTriageLogic";
import { batchChangeTaskWorkflowMultiHost } from "./taskWorkflow";
import {
  canHandOffTask,
  compareTasksByDeadline,
  compareTasksByPriority,
  formatWaitDuration,
  needsAttention,
  queueWaitState,
  setTaskDoneState,
  type AgentQueueMetrics,
  type BoardTask,
} from "./taskBoardModel";
import type { TaskStatus } from "./taskDocument";
import {
  batchEnqueueTasksMultiHost,
  undoBatchEnqueueMultiHost,
} from "./useTaskAiTriage";
import type { TaskDispatchTarget } from "./useTaskDispatch";

function taskKey(task: Pick<BoardTask, "id" | "hostId">): string {
  return task.hostId ? `${task.hostId}::${task.id}` : task.id;
}

type Group = TaskView["group"];

export type ActiveListDrag = {
  id: string;
  task: BoardTask;
  rect: ClientRect;
};

const statusGroupOrder = [
  "running",
  "queued",
  "review",
  "unconfirmed",
  "todo",
  "done",
  "closed",
] as const;

function listStatusGroup(status: TaskStatus) {
  return status === "attention" ? "running" : status;
}

export function TaskListView({
  tasks,
  group,
  sort = "deadline",
  agents,
  agentMetrics,
  reminderSettings = defaultReminderSettings,
  selectedTaskId,
  selectedTaskHostId,
  showHostBadge = false,
  activeDrag,
  nowMs,
  onOpen,
  onAssign,
  onAccept,
  onQuickComplete,
  onChangeDeadline,
  onAiTriage,
}: {
  tasks: BoardTask[];
  group: Group;
  sort?: "deadline" | "priority";
  agents: Agent[];
  agentMetrics: Map<string, AgentQueueMetrics>;
  reminderSettings?: TaskReminderSettings;
  selectedTaskId?: string;
  selectedTaskHostId?: HostId;
  showHostBadge?: boolean;
  activeDrag?: ActiveListDrag;
  nowMs: number;
  onOpen: (task: TaskDispatchTarget, trigger: HTMLButtonElement) => void;
  onAssign: (task: TaskDispatchTarget, trigger: HTMLButtonElement) => void;
  onAccept?: (task: BoardTask) => void;
  onQuickComplete?: (task: BoardTask) => void;
  onChangeDeadline?: (task: BoardTask, next: TaskDeadlineInput | null) => void;
  onAiTriage?: (tasks: BoardTask[]) => void;
}) {
  const { t, i18n } = useTranslation();
  const host = useHost();
  const registry = useHostRegistry();
  const resolveHost = (hostId?: string) =>
    (hostId && registry.getHost(hostId)) || host;
  const resolveClient = (hostId?: string) => resolveHost(hostId).client;
  const activeAgents = useMemo(
    () => agents.filter((agent) => !agent.archived),
    [agents],
  );
  const [selectedIds, setSelectedIds] = useState<Set<string>>(() => new Set());
  const [enqueueOpen, setEnqueueOpen] = useState(false);
  const [snoozeOpen, setSnoozeOpen] = useState(false);
  const [batchBusy, setBatchBusy] = useState(false);
  const lastClickedIdRef = useRef<string | undefined>(undefined);

  const visibleIds = useMemo(
    () => new Set(tasks.map((item) => taskKey(item))),
    [tasks],
  );
  const selectedTasks = useMemo(
    () => tasks.filter((item) => selectedIds.has(taskKey(item))),
    [tasks, selectedIds],
  );
  const allChecked =
    tasks.length > 0 && selectedTasks.length === tasks.length;
  const someChecked =
    selectedTasks.length > 0 && selectedTasks.length < tasks.length;

  const unconfirmedSelected = selectedTasks.filter(
    (item) => item.status === "unconfirmed",
  );
  const dispatchableSelected = selectedTasks.filter(canHandOffTask);
  const dispatchableHostIds = useMemo(
    () => new Set(dispatchableSelected.map((item) => item.hostId ?? host.id)),
    [dispatchableSelected, host.id],
  );
  const singleDispatchHostId =
    dispatchableHostIds.size === 1 ? [...dispatchableHostIds][0] : undefined;
  const singleDispatchHost = singleDispatchHostId
    ? resolveHost(singleDispatchHostId)
    : undefined;
  const batchEnqueueAgents = useMemo(() => {
    if (!singleDispatchHostId) return [];
    const hostAgents =
      registry.overviews.get(singleDispatchHostId)?.data?.agents ?? agents;
    return hostAgents.filter((agent) => !agent.archived);
  }, [agents, registry.overviews, singleDispatchHostId]);
  const queuedSelected = selectedTasks.filter((item) => !!item.queue);
  const completableSelected = selectedTasks.filter(
    (item) => item.status === "todo" || item.status === "review",
  );
  const snoozableSelected = selectedTasks.filter((item) =>
    canSnoozeTask(item),
  );
  const archivableSelected = selectedTasks.filter(
    (item) => item.status !== "closed",
  );
  const closedSelected = selectedTasks.filter(
    (item) => item.status === "closed",
  );

  const grouped = useMemo(() => {
    const map = new Map<
      string,
      {
        key: string;
        label: string;
        agent?: Agent;
        hostId?: HostId;
        hostName?: string;
        statusDot?: string;
        items: BoardTask[];
      }
    >();

    for (const task of tasks) {
      const key =
        group === "status"
          ? listStatusGroup(task.status)
          : group === "agent"
            ? `${task.hostId ?? ""}::${task.agentId ?? ""}`
            : task.project;
      let bucket = map.get(key);
      if (!bucket) {
        bucket = {
          key,
          label:
            group === "status"
              ? t("tasks.status." + key)
              : group === "agent"
                ? (task.agent?.name ?? t("tasks.unassigned"))
                : task.project || t("tasks.noProject"),
          agent: group === "agent" ? task.agent : undefined,
          hostId: group === "agent" ? task.hostId : undefined,
          hostName: group === "agent" ? task.hostName : undefined,
          statusDot: group === "status" ? key : undefined,
          items: [],
        };
        map.set(key, bucket);
      }
      bucket.items.push(task);
    }

    const list = [...map.values()];
    if (group === "status") {
      list.sort(
        (a, b) =>
          statusGroupOrder.indexOf(
            a.key as (typeof statusGroupOrder)[number],
          ) -
          statusGroupOrder.indexOf(b.key as (typeof statusGroupOrder)[number]),
      );
    }

    const comparator =
      sort === "priority" ? compareTasksByPriority : compareTasksByDeadline;
    for (const bucket of list) {
      if (group === "status" && bucket.key === "running") {
        bucket.items.sort((a, b) => {
          const attDiff = Number(needsAttention(b)) - Number(needsAttention(a));
          if (attDiff !== 0) return attDiff;
          return comparator(a, b);
        });
      } else if (group === "status" && bucket.key === "queued") {
        bucket.items.sort((a, b) => {
          const agDiff = (a.agent?.name ?? "").localeCompare(
            b.agent?.name ?? "",
          );
          if (agDiff !== 0) return agDiff;
          return (
            (a.queue?.position ?? Infinity) - (b.queue?.position ?? Infinity)
          );
        });
      } else {
        bucket.items.sort(comparator);
      }
    }
    return list;
  }, [tasks, group, sort, t]);

  const orderedIds = useMemo(
    () => grouped.flatMap((bucket) => bucket.items.map((item) => taskKey(item))),
    [grouped],
  );

  function toggleOne(id: string, checked: boolean, shiftKey = false) {
    setSelectedIds((prev) => {
      if (shiftKey && lastClickedIdRef.current) {
        return computeRangeSelection(
          orderedIds,
          prev,
          lastClickedIdRef.current,
          id,
          checked,
        );
      }
      const next = new Set([...prev].filter((item) => visibleIds.has(item)));
      if (checked) next.add(id);
      else next.delete(id);
      return next;
    });
    lastClickedIdRef.current = id;
  }

  function toggleGroup(items: BoardTask[], checked: boolean) {
    setSelectedIds((prev) => {
      const next = new Set([...prev].filter((item) => visibleIds.has(item)));
      for (const item of items) {
        const key = taskKey(item);
        if (checked) next.add(key);
        else next.delete(key);
      }
      return next;
    });
  }

  function toggleAll(checked: boolean) {
    setSelectedIds(
      checked ? new Set(tasks.map((item) => taskKey(item))) : new Set(),
    );
  }

  async function batchAccept() {
    if (!unconfirmedSelected.length || batchBusy) return;
    const targets = [...unconfirmedSelected];
    setBatchBusy(true);
    try {
      const result = await batchChangeTaskWorkflowMultiHost(
        targets,
        "accept",
        resolveClient,
      );
      if (result.updated > 0) {
        const updatedIds = new Set(
          result.results
            .filter((entry) => entry.outcome === "updated")
            .map((entry) => entry.id),
        );
        const appliedTargets = targets.filter((item) =>
          updatedIds.has(item.id),
        );
        setSelectedIds(new Set());
        toast(t("tasks.toast.acceptedCount", { count: result.updated }), {
          duration: 10_000,
          action: {
            label: t("tasks.undo"),
            onClick: () => {
              void batchChangeTaskWorkflowMultiHost(
                appliedTargets,
                "unaccept",
                resolveClient,
              ).catch((error: Error) => toast.error(error.message));
            },
          },
        });
      }
      if (result.skipped > 0) {
        toast.error(t("tasks.batchPartialSkipped", { count: result.skipped }));
      }
    } catch (error) {
      toast.error(error instanceof Error ? error.message : String(error));
    } finally {
      setBatchBusy(false);
    }
  }

  async function batchEnqueueTo(agent: Agent) {
    if (!dispatchableSelected.length || batchBusy) return;
    setEnqueueOpen(false);
    setBatchBusy(true);
    try {
      const outcome = await batchEnqueueTasksMultiHost(
        dispatchableSelected.map((task) => ({ task, agentId: agent.id })),
        {
          sourceRemoved: t("tasks.sourceRemoved"),
          imagesChanged: t("tasks.dispatchImagesChanged"),
        },
        resolveClient,
      );
      if (outcome.applied.length > 0) {
        const appliedSnapshot = outcome.applied;
        setSelectedIds(new Set());
        toast(
          outcome.skipped.length > 0
            ? t("tasks.aiTriage.toast.enqueuedPartial", {
                enqueued: outcome.applied.length,
                skipped: outcome.skipped.length,
              })
            : t("tasks.aiTriage.toast.enqueuedCount", {
                count: outcome.applied.length,
              }),
          {
            duration: 10_000,
            action: {
              label: t("tasks.undo"),
              onClick: () => {
                void undoBatchEnqueueMultiHost(appliedSnapshot, resolveClient)
                  .then((undone) => {
                    if (undone.alreadyStarted.length > 0) {
                      toast(
                        t("tasks.aiTriage.toast.undidEnqueuePartial", {
                          withdrawn: undone.withdrawn.length,
                          started: undone.alreadyStarted.length,
                        }),
                      );
                    }
                  })
                  .catch((error: Error) => toast.error(error.message));
              },
            },
          },
        );
      } else if (outcome.skipped.length > 0) {
        toast.error(
          t("tasks.batchPartialSkipped", { count: outcome.skipped.length }),
        );
      }
    } catch (error) {
      toast.error(error instanceof Error ? error.message : String(error));
    } finally {
      setBatchBusy(false);
    }
  }

  async function batchWithdraw() {
    if (!queuedSelected.length || batchBusy) return;
    setBatchBusy(true);
    try {
      const targets = queuedSelected
        .filter((task) => !!task.queue)
        .map((task) => ({ ...task, queueId: task.queue!.id }));
      const result = await batchChangeTaskWorkflowMultiHost(
        targets,
        "withdraw",
        resolveClient,
      );
      if (result.updated > 0) {
        setSelectedIds(new Set());
      }
      if (result.skipped > 0) {
        toast.error(t("tasks.batchPartialSkipped", { count: result.skipped }));
      }
    } catch (error) {
      toast.error(error instanceof Error ? error.message : String(error));
    } finally {
      setBatchBusy(false);
    }
  }

  async function batchComplete() {
    if (!completableSelected.length || batchBusy) return;
    setBatchBusy(true);
    try {
      for (const task of completableSelected) {
        await setTaskDoneState(
          task,
          true,
          t("tasks.sourceRemoved"),
          resolveClient(task.hostId),
        );
      }
      setSelectedIds(new Set());
    } catch (error) {
      toast.error(error instanceof Error ? error.message : String(error));
    } finally {
      setBatchBusy(false);
    }
  }

  async function batchSnooze(untilMs: number) {
    if (!snoozableSelected.length || batchBusy) return;
    const targets = [...snoozableSelected];
    setSnoozeOpen(false);
    setBatchBusy(true);
    try {
      const result = await batchChangeTaskWorkflowMultiHost(
        targets,
        "snooze",
        resolveClient,
        { snoozedUntil: untilMs },
      );
      if (result.updated > 0) {
        const updatedIds = new Set(
          result.results
            .filter((entry) => entry.outcome === "updated")
            .map((entry) => entry.id),
        );
        const appliedTargets = targets.filter((item) =>
          updatedIds.has(item.id),
        );
        setSelectedIds(new Set());
        const untilLabel = formatSnoozeUntilLabel(
          untilMs,
          Date.now(),
          {
            today: t("tasks.deadline.today"),
            tomorrow: t("tasks.deadline.tomorrow"),
          },
          i18n.language,
        );
        toast(
          t("tasks.toast.snoozedCount", {
            count: result.updated,
            time: untilLabel,
          }),
          {
            duration: 10_000,
            action: {
              label: t("tasks.undo"),
              onClick: () => {
                void batchChangeTaskWorkflowMultiHost(
                  appliedTargets,
                  "unsnooze",
                  resolveClient,
                ).catch((error: Error) => toast.error(error.message));
              },
            },
          },
        );
      }
      if (result.skipped > 0) {
        toast.error(t("tasks.batchPartialSkipped", { count: result.skipped }));
      }
    } catch (error) {
      toast.error(error instanceof Error ? error.message : String(error));
    } finally {
      setBatchBusy(false);
    }
  }

  async function batchArchive() {
    if (!archivableSelected.length || batchBusy) return;
    const targets = [...archivableSelected];
    setBatchBusy(true);
    try {
      const result = await batchChangeTaskWorkflowMultiHost(
        targets,
        "close",
        resolveClient,
      );
      if (result.updated > 0) {
        const updatedIds = new Set(
          result.results
            .filter((entry) => entry.outcome === "updated")
            .map((entry) => entry.id),
        );
        const appliedTargets = targets.filter((item) =>
          updatedIds.has(item.id),
        );
        setSelectedIds(new Set());
        toast(t("tasks.toast.archivedCount", { count: result.updated }), {
          duration: 10_000,
          action: {
            label: t("tasks.undo"),
            onClick: () => {
              void batchChangeTaskWorkflowMultiHost(
                appliedTargets,
                "reopen",
                resolveClient,
              ).catch((error: Error) => toast.error(error.message));
            },
          },
        });
      }
      if (result.skipped > 0) {
        toast.error(t("tasks.batchPartialSkipped", { count: result.skipped }));
      }
    } catch (error) {
      toast.error(error instanceof Error ? error.message : String(error));
    } finally {
      setBatchBusy(false);
    }
  }

  async function batchReopen() {
    if (!closedSelected.length || batchBusy) return;
    const targets = [...closedSelected];
    setBatchBusy(true);
    try {
      const result = await batchChangeTaskWorkflowMultiHost(
        targets,
        "reopen",
        resolveClient,
      );
      if (result.updated > 0) {
        const updatedIds = new Set(
          result.results
            .filter((entry) => entry.outcome === "updated")
            .map((entry) => entry.id),
        );
        const appliedTargets = targets.filter((item) =>
          updatedIds.has(item.id),
        );
        setSelectedIds(new Set());
        toast(t("tasks.toast.restoredCount", { count: result.updated }), {
          duration: 10_000,
          action: {
            label: t("tasks.undo"),
            onClick: () => {
              void batchChangeTaskWorkflowMultiHost(
                appliedTargets,
                "close",
                resolveClient,
              ).catch((error: Error) => toast.error(error.message));
            },
          },
        });
      }
    } catch (error) {
      toast.error(error instanceof Error ? error.message : String(error));
    } finally {
      setBatchBusy(false);
    }
  }

  return (
    <div className="task-list-view">
      <div className="task-list-scroll">
        <div className="task-list-header">
          <Checkbox
            aria-label={t("tasks.selectAllTasks")}
            checked={
              allChecked ? true : someChecked ? "indeterminate" : false
            }
            onCheckedChange={(checked) => toggleAll(checked === true)}
          />
          <div className="task-list-header-cols" aria-hidden="true">
            <span className="task-list-row-prio" />
            <span className="task-list-header-cell">
              {t("tasks.column.task")}
            </span>
            <span className="task-list-header-cell task-list-row-detail">
              {t("tasks.column.details")}
            </span>
            <span className="task-list-header-cell task-list-row-status">
              {t("tasks.filterStatus")}
            </span>
            <span className="task-list-header-cell task-list-row-owner">
              {t("tasks.assignee")}
            </span>
            <span className="task-list-header-cell task-list-row-meta">
              {t("tasks.column.updated")}
            </span>
          </div>
          <span
            className="task-list-header-cell task-list-row-due"
            aria-hidden="true"
          >
            {t("tasks.deadline.shortLabel")}
          </span>
          <span className="task-list-row-actions" aria-hidden="true" />
        </div>
        {grouped.map((bucket) => {
          const metrics = bucket.agent
            ? agentMetrics.get(
                bucket.hostId
                  ? `${bucket.hostId}::${bucket.agent.id}`
                  : bucket.agent.id,
              ) ?? agentMetrics.get(bucket.agent.id)
            : undefined;
          const bucketHost = resolveHost(bucket.hostId);
          const groupSelectedCount = bucket.items.filter((item) =>
            selectedIds.has(taskKey(item)),
          ).length;
          const groupAllChecked =
            bucket.items.length > 0 &&
            groupSelectedCount === bucket.items.length;
          const groupSomeChecked =
            groupSelectedCount > 0 && groupSelectedCount < bucket.items.length;
          return (
            <section
              key={bucket.key}
              className="task-list-group"
              data-group-key={bucket.key}
            >
              <div className="task-list-group-bar">
                <Checkbox
                  aria-label={t("tasks.selectGroupTasks", {
                    label: bucket.label,
                  })}
                  checked={
                    groupAllChecked
                      ? true
                      : groupSomeChecked
                        ? "indeterminate"
                        : false
                  }
                  onCheckedChange={(checked) =>
                    toggleGroup(bucket.items, checked === true)
                  }
                />
                <h2 className="task-list-group-head">
                  {bucket.statusDot ? (
                    <span
                      className="task-dot"
                      data-status={bucket.statusDot}
                      aria-hidden="true"
                    />
                  ) : bucket.agent ? (
                    <HostProvider host={bucketHost}>
                      <AgentAvatar agent={bucket.agent} size="sm" />
                    </HostProvider>
                  ) : group === "agent" ? (
                    <UserRound
                      className="size-3.5 shrink-0 text-muted-foreground"
                      aria-hidden="true"
                    />
                  ) : (
                    <Folder
                      className="size-3.5 shrink-0 text-muted-foreground"
                      aria-hidden="true"
                    />
                  )}
                  <span className="truncate">{bucket.label}</span>
                  {showHostBadge && bucket.hostName && (
                    <span className="task-list-tag task-host-tag shrink-0">
                      {bucket.hostName}
                    </span>
                  )}
                  <span className="task-list-group-count tabular-nums">
                    {bucket.items.length}
                  </span>
                  {metrics && (
                    <span className="task-list-group-slots tabular-nums">
                      {t("tasks.agentDockRunning", {
                        running: metrics.running,
                        concurrency: metrics.concurrency,
                      })}
                      {metrics.paused ? ` · ${t("tasks.queuePaused")}` : ""}
                    </span>
                  )}
                </h2>
              </div>

              <ul className="task-list-rows" role="list">
                {bucket.items.map((task) => {
                  const key = taskKey(task);
                  const rowMetrics = task.queue
                    ? agentMetrics.get(
                        task.hostId
                          ? `${task.hostId}::${task.queue.agentId}`
                          : task.queue.agentId,
                      ) ?? agentMetrics.get(task.queue.agentId)
                    : undefined;
                  return (
                    <TaskListRow
                      key={key}
                      task={task}
                      group={group}
                      showHostBadge={showHostBadge}
                      nowMs={nowMs}
                      reminderSettings={reminderSettings}
                      checked={selectedIds.has(key)}
                      selected={
                        task.id === selectedTaskId &&
                        (!selectedTaskHostId ||
                          !task.hostId ||
                          task.hostId === selectedTaskHostId)
                      }
                      activeDrag={activeDrag}
                      waitState={queueWaitState(task.queue, rowMetrics, nowMs)}
                      onToggleCheck={(value, shiftKey) =>
                        toggleOne(key, value, shiftKey)
                      }
                      onOpen={onOpen}
                      onAssign={onAssign}
                      onAccept={onAccept}
                      onQuickComplete={onQuickComplete}
                      onChangeDeadline={onChangeDeadline}
                    />
                  );
                })}
              </ul>
            </section>
          );
        })}
      </div>

      {selectedTasks.length > 0 && (
        <div
          className="task-batch-bar"
          role="region"
          aria-label={t("tasks.batchSelected", { count: selectedTasks.length })}
        >
          <span className="task-batch-count tabular-nums">
            {t("tasks.batchSelected", { count: selectedTasks.length })}
          </span>
          <span className="task-batch-divider" aria-hidden="true" />
          <div className="task-batch-actions">
            {onAiTriage &&
              activeAgents.length > 0 &&
              selectedTasks.some(
                (item) =>
                  item.record !== "automation" &&
                  item.status !== "done" &&
                  item.status !== "closed",
              ) && (
                <Button
                  size="xs"
                  variant="outline"
                  disabled={batchBusy}
                  onClick={() => onAiTriage(selectedTasks)}
                >
                  <Sparkles data-icon="inline-start" />
                  {t("tasks.aiTriage.trigger")}
                </Button>
              )}
            {unconfirmedSelected.length > 0 && (
              <Button
                size="xs"
                disabled={batchBusy}
                onClick={() => void batchAccept()}
              >
                <Check data-icon="inline-start" />
                {t("tasks.batchAccept")}
              </Button>
            )}
            {dispatchableSelected.length > 0 &&
              batchEnqueueAgents.length > 0 &&
              singleDispatchHost && (
                <Popover open={enqueueOpen} onOpenChange={setEnqueueOpen}>
                  <PopoverTrigger asChild>
                    <Button
                      size="xs"
                      variant={
                        unconfirmedSelected.length > 0 ? "outline" : "default"
                      }
                      disabled={batchBusy}
                    >
                      <ArrowUpRight data-icon="inline-start" />
                      {t("tasks.batchEnqueue")}
                    </Button>
                  </PopoverTrigger>
                  <PopoverContent
                    align="center"
                    side="top"
                    aria-label={t("tasks.batchEnqueue")}
                    className="task-quick-popover w-52 p-1"
                  >
                    <HostProvider host={singleDispatchHost}>
                      {batchEnqueueAgents.map((agent) => (
                        <button
                          key={agent.id}
                          type="button"
                          className="task-quick-option"
                          onClick={() => void batchEnqueueTo(agent)}
                        >
                          <AgentAvatar agent={agent} size="sm" />
                          <span className="truncate">{agent.name}</span>
                        </button>
                      ))}
                    </HostProvider>
                  </PopoverContent>
                </Popover>
              )}
            {queuedSelected.length > 0 && (
              <Button
                size="xs"
                variant="outline"
                disabled={batchBusy}
                onClick={() => void batchWithdraw()}
              >
                <Undo2 data-icon="inline-start" />
                {t("tasks.batchWithdraw")}
              </Button>
            )}
            {completableSelected.length > 0 && (
              <Button
                size="xs"
                variant="outline"
                disabled={batchBusy}
                onClick={() => void batchComplete()}
              >
                <Check data-icon="inline-start" />
                {t("tasks.batchComplete")}
              </Button>
            )}
            {snoozableSelected.length > 0 && (
              <TaskSnoozeMenu
                open={snoozeOpen}
                onOpenChange={setSnoozeOpen}
                nowMs={nowMs}
                disabled={batchBusy}
                align="center"
                side="top"
                onSnooze={(untilMs) => void batchSnooze(untilMs)}
              >
                <Button size="xs" variant="outline" disabled={batchBusy}>
                  <AlarmClock data-icon="inline-start" />
                  {t("tasks.batchSnooze")}
                </Button>
              </TaskSnoozeMenu>
            )}
            {archivableSelected.length > 0 && (
              <Button
                size="xs"
                variant="outline"
                disabled={batchBusy}
                onClick={() => void batchArchive()}
              >
                <Archive data-icon="inline-start" />
                {t("tasks.batchArchive")}
              </Button>
            )}
            {closedSelected.length > 0 && (
              <Button
                size="xs"
                variant="outline"
                disabled={batchBusy}
                onClick={() => void batchReopen()}
              >
                <ArchiveRestore data-icon="inline-start" />
                {t("tasks.batchRestore")}
              </Button>
            )}
            <Button
              size="icon-xs"
              variant="ghost"
              disabled={batchBusy}
              aria-label={t("tasks.clearSelection")}
              title={t("tasks.clearSelection")}
              onClick={() => setSelectedIds(new Set())}
            >
              <X className="size-3.5" />
            </Button>
          </div>
        </div>
      )}
    </div>
  );
}

function TaskListRow({
  task,
  group,
  showHostBadge = false,
  nowMs,
  reminderSettings,
  checked,
  selected,
  activeDrag,
  waitState,
  onToggleCheck,
  onOpen,
  onAssign,
  onAccept,
  onQuickComplete,
  onChangeDeadline,
}: {
  task: BoardTask;
  group: Group;
  showHostBadge?: boolean;
  nowMs: number;
  reminderSettings: TaskReminderSettings;
  checked: boolean;
  selected: boolean;
  activeDrag?: ActiveListDrag;
  waitState?: ReturnType<typeof queueWaitState>;
  onToggleCheck: (checked: boolean, shiftKey: boolean) => void;
  onOpen: (task: TaskDispatchTarget, trigger: HTMLButtonElement) => void;
  onAssign: (task: TaskDispatchTarget, trigger: HTMLButtonElement) => void;
  onAccept?: (task: BoardTask) => void;
  onQuickComplete?: (task: BoardTask) => void;
  onChangeDeadline?: (task: BoardTask, next: TaskDeadlineInput | null) => void;
}) {
  const { t, i18n } = useTranslation();
  const host = useHost();
  const registry = useHostRegistry();
  const taskHost = (task.hostId && registry.getHost(task.hostId)) || host;
  const shiftPressedRef = useRef(false);
  const dragId = task.queue
    ? `${task.hostId ?? ""}::${task.queue.id}`
    : `card:${taskKey(task)}`;
  const draggable =
    task.record !== "automation" &&
    (task.status === "todo" ||
      task.status === "unconfirmed" ||
      task.status === "queued");

  const {
    attributes,
    listeners,
    setNodeRef,
    setActivatorNodeRef,
    isDragging,
  } = useDraggable({
    id: dragId,
    disabled: !draggable,
    data: { task },
  });

  const floatingRect =
    isDragging && activeDrag?.id === dragId ? activeDrag.rect : undefined;

  const canAssign = canHandOffTask(task);
  const contextTag =
    (group === "project" ? "" : task.project) || task.noteTitle || "";
  const details = useMemo(
    () =>
      extractTaskDetails(task, {
        contextTag,
        kindLabel: task.kind
          ? t("tasks.kind." + task.kind, { defaultValue: task.kind })
          : undefined,
        remoteLabel: task.remote
          ? t("tasks.remote." + task.remote, { defaultValue: task.remote })
          : undefined,
      }),
    [task, contextTag, t],
  );
  const waitText =
    waitState?.kind === "paused"
      ? t("tasks.waitReason.paused")
      : waitState?.kind === "slots"
        ? t("tasks.waitReason.slots")
        : waitState?.kind === "cooldown"
          ? t("tasks.waitReason.cooldown", {
              time: formatWaitDuration(waitState.remainingMs, t),
            })
          : undefined;

  const chipStatus =
    task.status === "attention" &&
    (task.execution?.status === "failed" ||
      task.execution?.status === "interrupted" ||
      !!task.queue?.error)
      ? "failed"
      : task.status;

  const canEditDeadline =
    !!onChangeDeadline &&
    task.record !== "automation" &&
    task.status !== "done" &&
    task.status !== "closed";

  return (
    <li
      ref={setNodeRef}
      className="task-list-row-slot"
      data-dragging={isDragging || undefined}
      style={floatingRect ? { height: floatingRect.height } : undefined}
    >
      <div
        className="task-list-row"
        data-selected={selected || undefined}
        data-checked={checked || undefined}
        data-dragging={isDragging || undefined}
        data-status={task.status}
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
        <Checkbox
          aria-label={t("tasks.selectTask", { title: task.title })}
          checked={checked}
          onClick={(event) => {
            shiftPressedRef.current = event.shiftKey;
          }}
          onCheckedChange={(value) => {
            const shiftKey = shiftPressedRef.current;
            shiftPressedRef.current = false;
            onToggleCheck(value === true, shiftKey);
          }}
        />
        <button
          ref={draggable ? setActivatorNodeRef : undefined}
          {...(draggable ? attributes : {})}
          {...(draggable ? listeners : {})}
          type="button"
          className="task-list-row-open"
          aria-haspopup="dialog"
          aria-expanded={selected}
          onClick={(event) => onOpen(task, event.currentTarget)}
        >
          <span className="task-list-row-prio">
            <TaskPriorityIcon priority={task.priority} />
          </span>
          <span className="task-list-row-main">
            <span
              className="task-dot"
              data-status={chipStatus}
              aria-hidden="true"
            />
            <TaskSourceIcon
              pluginId={task.pluginId}
              contributionId={task.contributionId}
              source={task.source}
              size={13}
              className="shrink-0 opacity-75"
            />
            <span
              className="task-list-row-title truncate"
              title={task.title}
            >
              {task.title}
            </span>
            {showHostBadge && task.hostName && (
              <span
                className="task-list-tag task-host-tag shrink-0"
                title={task.hostName}
              >
                {task.hostName}
              </span>
            )}
            {contextTag && (
              <span className="task-list-tag truncate" title={contextTag}>
                {contextTag}
              </span>
            )}
            {task.reference && (
              <span className="task-list-tag task-list-ref shrink-0">
                {task.reference}
              </span>
            )}
            {isTaskSnoozed(task, nowMs) && task.snoozedUntil && (
              <span
                className="task-list-tag task-list-snoozed-tag shrink-0 tabular-nums"
                title={t("tasks.snooze.untilLabel", {
                  time: formatSnoozeUntilLabel(
                    task.snoozedUntil,
                    nowMs,
                    {
                      today: t("tasks.deadline.today"),
                      tomorrow: t("tasks.deadline.tomorrow"),
                    },
                    i18n.language,
                  ),
                })}
              >
                <AlarmClock className="size-3 shrink-0" aria-hidden="true" />
                <span>
                  {formatSnoozeUntilLabel(
                    task.snoozedUntil,
                    nowMs,
                    {
                      today: t("tasks.deadline.today"),
                      tomorrow: t("tasks.deadline.tomorrow"),
                    },
                    i18n.language,
                  )}
                </span>
              </span>
            )}
          </span>
          <span
            className="task-list-row-detail"
            title={details.tooltip || undefined}
          >
            {details.chips.map((chip, index) => (
              <span key={`${chip}-${index}`} className="task-list-detail-chip">
                {chip}
              </span>
            ))}
            {details.summary && (
              <span className="task-list-detail-text">{details.summary}</span>
            )}
          </span>
          <span className="task-list-row-status">
            {task.status === "running" || task.status === "attention" ? (
              task.execution?.status ? (
                <RunStatus status={task.execution.status} />
              ) : (
                <span className="task-status-chip" data-status={chipStatus}>
                  {t("tasks.status." + task.status)}
                </span>
              )
            ) : (
              <span className="task-status-chip" data-status={chipStatus}>
                {t("tasks.status." + task.status)}
                {task.queue?.position ? ` #${task.queue.position}` : ""}
              </span>
            )}
          </span>
          <span className="task-list-row-owner">
            <HostProvider host={taskHost}>
              <TaskAssignee agent={task.agent} assigned={!!task.agentId} />
            </HostProvider>
          </span>
          <span className="task-list-row-meta tabular-nums">
            {waitText ? (
              <span
                className="task-list-wait-inline"
                data-reason={waitState?.kind}
                title={waitText}
              >
                {waitState?.kind === "paused" ? (
                  <PauseCircle className="size-3 shrink-0" aria-hidden="true" />
                ) : (
                  <Clock className="size-3 shrink-0" aria-hidden="true" />
                )}
                <span className="truncate">{waitText}</span>
              </span>
            ) : (
              <ActivityTime
                timestamp={task.execution?.activityAt ?? task.updatedAt}
                compact
              />
            )}
          </span>
        </button>
        <div className="task-list-row-due">
          {task.deadline && (
            <TaskDeadlineBadge
              deadline={task.deadline}
              nowMs={nowMs}
              defaultRemindOffsets={reminderSettings.defaultRemindOffsets}
              allDayReminderTime={reminderSettings.allDayReminderTime}
              editable={canEditDeadline}
              compact
              onChange={(next) => onChangeDeadline?.(task, next)}
            />
          )}
        </div>
        <div className="task-list-row-actions">
          {task.status === "unconfirmed" && onAccept && (
            <Button
              type="button"
              variant="outline"
              size="icon-xs"
              className="task-row-inline-btn"
              aria-label={t("tasks.acceptTask")}
              title={t("tasks.acceptTask")}
              onClick={() => onAccept(task)}
            >
              <Check className="size-3.5" />
            </Button>
          )}
          {canAssign && (
            <Button
              type="button"
              variant="outline"
              size="xs"
              className="task-row-inline-btn"
              aria-label={t("tasks.assign")}
              title={t("tasks.assign")}
              aria-haspopup="dialog"
              onClick={(event) => onAssign(task, event.currentTarget)}
            >
              <ArrowUpRight data-icon="inline-start" />
              <span>{t("tasks.enqueue")}</span>
            </Button>
          )}
          {task.status === "review" && onQuickComplete && (
            <Button
              type="button"
              variant="outline"
              size="xs"
              className="task-row-inline-btn task-btn-positive"
              aria-label={t("tasks.complete")}
              title={t("tasks.complete")}
              onClick={() => onQuickComplete(task)}
            >
              <Check data-icon="inline-start" />
              <span>{t("tasks.complete")}</span>
            </Button>
          )}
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
