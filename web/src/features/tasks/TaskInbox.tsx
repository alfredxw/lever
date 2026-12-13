import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react";
import {
  AlarmClock,
  AlarmClockOff,
  Archive,
  Check,
  CheckCheck,
  CircleCheck,
  Ellipsis,
  Inbox,
  Sparkles,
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
  Issue,
  Request,
  TaskExecution,
  TaskReminderSettings,
} from "@/api/types.gen";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import {
  Empty,
  EmptyDescription,
  EmptyMedia,
  EmptyTitle,
} from "@/components/ui/empty";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { AgentAvatar } from "@/features/agents/AgentAvatar";
import type { OpenRun } from "@/features/chat/DelegatedTasks";
import { BoardTaskDetail } from "./BoardTaskDetail";
import { TaskDeadlineBadge } from "./TaskDeadlineBadge";
import { usePendingDispatch } from "./TaskSafeDispatch";
import { TaskSnoozeMenu } from "./TaskSnoozeMenu";
import { TaskSourceIcon } from "./TaskSourceIcon";
import { defaultReminderSettings, formatDeadlineLabel } from "./taskDeadlines";
import {
  sortInboxTasks,
  sortSnoozedTasks,
  taskInboxReason,
  type AgentQueueMetrics,
  type BoardTask,
  type InboxReason,
} from "./taskBoardModel";
import {
  canSnoozeTask,
  computeRangeSelection,
  formatSnoozeUntilLabel,
} from "./taskTriageLogic";
import {
  batchChangeTaskWorkflowMultiHost,
  changeTaskWorkflow,
  type TaskWorkflow,
} from "./taskWorkflow";
import type { HostWorksData } from "./useMultiHostWorks";

function inboxTaskKey(task: Pick<BoardTask, "id" | "hostId">): string {
  return task.hostId ? `${task.hostId}::${task.id}` : task.id;
}

type InboxTab = "inbox" | "snoozed";

type UndoEntry = {
  expiresAt: number;
  run: () => Promise<void>;
};

type BulkArchiveConfirm = {
  title: string;
  description: string;
  targets: BoardTask[];
};

function isEditableElement(target: EventTarget | null): boolean {
  if (!(target instanceof HTMLElement)) return false;
  if (target.isContentEditable) return true;
  const tag = target.tagName;
  return tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT";
}

function hasOpenOverlay(): boolean {
  return !!document.querySelector(
    '[role="dialog"][data-state="open"], [role="alertdialog"][data-state="open"], [role="menu"][data-state="open"], [role="listbox"][data-state="open"], .floating-surface[data-state="open"]',
  );
}

export function TaskInbox({
  active = true,
  tasks,
  agents,
  executions,
  workflows,
  requests,
  requestRunIds,
  agentMetrics,
  reminderSettings = defaultReminderSettings,
  showHostBadge = false,
  hostDataById,
  nowMs = Date.now(),
  search,
  initialFilter,
  triageBanner,
  toolbarExtra,
  onAiTriage,
  onLocate,
  onOpenChat,
  onOpenAutomation,
  onOpenRun,
  onOpenOrigin,
}: {
  active?: boolean;
  tasks: BoardTask[];
  agents: Agent[];
  executions: Map<string, TaskExecution>;
  workflows: Map<string, TaskWorkflow>;
  requests: Request[];
  requestRunIds: ReadonlySet<string>;
  agentMetrics: Map<string, AgentQueueMetrics>;
  reminderSettings?: TaskReminderSettings;
  showHostBadge?: boolean;
  hostDataById?: ReadonlyMap<HostId, HostWorksData>;
  nowMs?: number;
  search: string;
  initialFilter?: { reason: InboxReason | "all"; key: number };
  triageBanner?: ReactNode;
  toolbarExtra?: ReactNode;
  onAiTriage?: (request: {
    scope: "selected" | "unconfirmed";
    selected?: BoardTask[];
    unconfirmed: BoardTask[];
  }) => void;
  onLocate: (hostId: HostId, noteId: string, taskId: string) => void;
  onOpenChat: (
    hostId: HostId,
    execution: TaskExecution,
    title: string,
  ) => void;
  onOpenAutomation: (id: string, hostId?: HostId) => void;
  onOpenRun: (
    hostId: HostId,
    ...args: Parameters<OpenRun>
  ) => ReturnType<OpenRun>;
  onOpenOrigin: (hostId: HostId, item: Issue) => void;
}) {
  const { t, i18n } = useTranslation();
  const host = useHost();
  const registry = useHostRegistry();
  const resolveHost = useCallback(
    (hostId?: string) => (hostId && registry.getHost(hostId)) || host,
    [host, registry],
  );
  const resolveClient = useCallback(
    (hostId?: string) => resolveHost(hostId).client,
    [resolveHost],
  );
  const pendingDispatch = usePendingDispatch();
  const [tab, setTab] = useState<InboxTab>("inbox");
  const [reasonFilter, setReasonFilter] = useState<InboxReason | "all">("all");
  const [selectedId, setSelectedId] = useState<string>();
  const [selectedIds, setSelectedIds] = useState<Set<string>>(() => new Set());
  const [batchBusy, setBatchBusy] = useState(false);
  const [batchSnoozeOpen, setBatchSnoozeOpen] = useState(false);
  const [detailSnoozeOpen, setDetailSnoozeOpen] = useState(false);
  const [bulkConfirm, setBulkConfirm] = useState<BulkArchiveConfirm>();
  const lastClickedIdRef = useRef<string | undefined>(undefined);
  const lastShiftRef = useRef(false);
  const assignTriggerRef = useRef<(() => void) | null>(null);
  const undoRef = useRef<UndoEntry | null>(null);
  const appliedFilterKeyRef = useRef<number | undefined>(undefined);

  useEffect(() => {
    if (
      initialFilter &&
      initialFilter.key !== appliedFilterKeyRef.current
    ) {
      appliedFilterKeyRef.current = initialFilter.key;
      setTab("inbox");
      setReasonFilter(initialFilter.reason);
      setSelectedIds(new Set());
    }
  }, [initialFilter]);

  const requestByRunId = useMemo(() => {
    const map = new Map<string, Request>();
    for (const req of requests) {
      if (req.status === "pending" && req.runId && !map.has(req.runId)) {
        map.set(req.runId, req);
      }
    }
    return map;
  }, [requests]);

  const allInbox = useMemo(
    () => sortInboxTasks(tasks, requestRunIds, nowMs),
    [tasks, requestRunIds, nowMs],
  );
  const allSnoozed = useMemo(
    () => sortSnoozedTasks(tasks, nowMs),
    [tasks, nowMs],
  );

  const term = search.trim().toLocaleLowerCase();
  const matchesTerm = useCallback(
    (task: BoardTask) => {
      if (!term) return true;
      return [
        task.title,
        task.project,
        task.agent?.name,
        task.noteTitle,
        task.reference,
      ].some((value) => value?.toLocaleLowerCase().includes(term));
    },
    [term],
  );

  const filteredInbox = useMemo(
    () =>
      allInbox.filter((task) => {
        const reason = taskInboxReason(task, requestRunIds, nowMs);
        if (reasonFilter !== "all" && reason !== reasonFilter) return false;
        return matchesTerm(task);
      }),
    [allInbox, requestRunIds, nowMs, reasonFilter, matchesTerm],
  );
  const filteredSnoozed = useMemo(
    () => allSnoozed.filter(matchesTerm),
    [allSnoozed, matchesTerm],
  );

  const filtered = tab === "snoozed" ? filteredSnoozed : filteredInbox;

  const reasonCounts = useMemo(() => {
    const counts: Record<InboxReason, number> = {
      request: 0,
      attention: 0,
      deadline: 0,
      snoozed: 0,
      review: 0,
      unconfirmed: 0,
    };
    for (const task of allInbox) {
      const reason = taskInboxReason(task, requestRunIds, nowMs);
      if (reason) counts[reason] += 1;
    }
    return counts;
  }, [allInbox, requestRunIds, nowMs]);

  const activeCategories = (
    [
      "request",
      "attention",
      "deadline",
      "snoozed",
      "review",
      "unconfirmed",
    ] as const
  ).filter((key) => reasonCounts[key] > 0);

  useEffect(() => {
    if (reasonFilter !== "all" && reasonCounts[reasonFilter] === 0) {
      setReasonFilter("all");
    }
  }, [reasonFilter, reasonCounts]);

  const orderedIds = useMemo(
    () => filtered.map((item) => inboxTaskKey(item)),
    [filtered],
  );
  const visibleIds = useMemo(() => new Set(orderedIds), [orderedIds]);
  const selectedTasks = useMemo(
    () => filtered.filter((item) => selectedIds.has(inboxTaskKey(item))),
    [filtered, selectedIds],
  );
  const allChecked =
    filtered.length > 0 && selectedTasks.length === filtered.length;
  const someChecked =
    selectedTasks.length > 0 && selectedTasks.length < filtered.length;
  const unconfirmedInView = useMemo(
    () => filteredInbox.filter((item) => item.status === "unconfirmed"),
    [filteredInbox],
  );
  const unconfirmedSelected = selectedTasks.filter(
    (item) => item.status === "unconfirmed",
  );
  const snoozableSelected = selectedTasks.filter((item) => canSnoozeTask(item));

  const selectedIndex = useMemo(() => {
    if (!filtered.length) return -1;
    const index = filtered.findIndex((item) => inboxTaskKey(item) === selectedId);
    return index >= 0 ? index : 0;
  }, [filtered, selectedId]);

  // Keep a task pinned in the detail pane while an in-place follow-up/retry runs.
  const pinnedRunning = useMemo(
    () =>
      tab === "inbox" &&
      selectedId &&
      !filtered.some((item) => inboxTaskKey(item) === selectedId)
        ? tasks.find(
            (item) =>
              inboxTaskKey(item) === selectedId && item.status === "running",
          )
        : undefined,
    [tab, selectedId, filtered, tasks],
  );

  const activeTask =
    pinnedRunning ?? (selectedIndex >= 0 ? filtered[selectedIndex] : undefined);

  const registerUndo = useCallback(
    (message: string, undo: () => Promise<void>) => {
      const entry: UndoEntry = {
        expiresAt: Date.now() + 10_000,
        run: undo,
      };
      undoRef.current = entry;
      toast(message, {
        duration: 10_000,
        action: {
          label: t("tasks.undo"),
          onClick: () => {
            if (undoRef.current === entry) undoRef.current = null;
            void undo().catch((error: Error) => toast.error(error.message));
          },
        },
      });
    },
    [t],
  );

  const advancePast = useCallback(
    (key: string) => {
      const index = filtered.findIndex((item) => inboxTaskKey(item) === key);
      if (index < 0) return;
      const next = filtered[index + 1] ?? filtered[index - 1];
      setSelectedId(next ? inboxTaskKey(next) : undefined);
    },
    [filtered],
  );

  const snoozeDateLabels = useMemo(
    () => ({
      today: t("tasks.deadline.today"),
      tomorrow: t("tasks.deadline.tomorrow"),
    }),
    [t],
  );

  const handleQuickAccept = useCallback(
    async (task: BoardTask) => {
      if (batchBusy) return;
      const client = resolveClient(task.hostId);
      advancePast(inboxTaskKey(task));
      try {
        if (task.status === "unconfirmed") {
          await changeTaskWorkflow(task, "accept", undefined, client);
          registerUndo(t("tasks.toast.acceptedOne"), () =>
            changeTaskWorkflow(task, "unaccept", undefined, client),
          );
        } else {
          const prevSnoozed = task.snoozedUntil;
          await changeTaskWorkflow(task, "unsnooze", undefined, client);
          if (prevSnoozed && prevSnoozed > Date.now()) {
            registerUndo(t("tasks.toast.unsnoozedOne"), () =>
              changeTaskWorkflow(
                task,
                "snooze",
                { snoozedUntil: prevSnoozed },
                client,
              ),
            );
          }
        }
      } catch (error) {
        toast.error(error instanceof Error ? error.message : String(error));
      }
    },
    [advancePast, batchBusy, registerUndo, resolveClient, t],
  );

  const handleQuickArchive = useCallback(
    async (task: BoardTask) => {
      if (batchBusy) return;
      const client = resolveClient(task.hostId);
      advancePast(inboxTaskKey(task));
      try {
        await changeTaskWorkflow(task, "close", undefined, client);
        registerUndo(t("tasks.toast.archivedOne"), () =>
          changeTaskWorkflow(task, "reopen", undefined, client),
        );
      } catch (error) {
        toast.error(error instanceof Error ? error.message : String(error));
      }
    },
    [advancePast, batchBusy, registerUndo, resolveClient, t],
  );

  const handleQuickSnooze = useCallback(
    async (task: BoardTask, untilMs: number) => {
      if (batchBusy) return;
      const client = resolveClient(task.hostId);
      const prevSnoozed = task.snoozedUntil;
      advancePast(inboxTaskKey(task));
      try {
        await changeTaskWorkflow(
          task,
          "snooze",
          { snoozedUntil: untilMs },
          client,
        );
        const untilLabel = formatSnoozeUntilLabel(
          untilMs,
          Date.now(),
          snoozeDateLabels,
          i18n.language,
        );
        registerUndo(
          t("tasks.toast.snoozedOne", { time: untilLabel }),
          () =>
            prevSnoozed && prevSnoozed > Date.now()
              ? changeTaskWorkflow(
                  task,
                  "snooze",
                  { snoozedUntil: prevSnoozed },
                  client,
                )
              : changeTaskWorkflow(task, "unsnooze", undefined, client),
        );
      } catch (error) {
        toast.error(error instanceof Error ? error.message : String(error));
      }
    },
    [
      advancePast,
      batchBusy,
      i18n.language,
      registerUndo,
      resolveClient,
      snoozeDateLabels,
      t,
    ],
  );

  const handleQuickUnsnooze = useCallback(
    async (task: BoardTask) => {
      if (batchBusy) return;
      const client = resolveClient(task.hostId);
      const prevSnoozed = task.snoozedUntil;
      advancePast(inboxTaskKey(task));
      try {
        await changeTaskWorkflow(task, "unsnooze", undefined, client);
        if (prevSnoozed && prevSnoozed > Date.now()) {
          registerUndo(t("tasks.toast.unsnoozedOne"), () =>
            changeTaskWorkflow(
              task,
              "snooze",
              { snoozedUntil: prevSnoozed },
              client,
            ),
          );
        }
      } catch (error) {
        toast.error(error instanceof Error ? error.message : String(error));
      }
    },
    [advancePast, batchBusy, registerUndo, resolveClient, t],
  );

  const runBatchAccept = useCallback(
    async (targets: BoardTask[]) => {
      if (!targets.length || batchBusy) return;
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
          const applied = targets.filter((item) => updatedIds.has(item.id));
          setSelectedIds(new Set());
          registerUndo(
            t("tasks.toast.acceptedCount", { count: result.updated }),
            async () => {
              await batchChangeTaskWorkflowMultiHost(
                applied,
                "unaccept",
                resolveClient,
              );
            },
          );
        }
        if (result.skipped > 0) {
          toast.error(
            t("tasks.batchPartialSkipped", { count: result.skipped }),
          );
        }
      } catch (error) {
        toast.error(error instanceof Error ? error.message : String(error));
      } finally {
        setBatchBusy(false);
      }
    },
    [batchBusy, registerUndo, resolveClient, t],
  );

  const runBatchArchive = useCallback(
    async (targets: BoardTask[]) => {
      if (!targets.length || batchBusy) return;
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
          const applied = targets.filter((item) => updatedIds.has(item.id));
          setSelectedIds(new Set());
          registerUndo(
            t("tasks.toast.archivedCount", { count: result.updated }),
            async () => {
              await batchChangeTaskWorkflowMultiHost(
                applied,
                "reopen",
                resolveClient,
              );
            },
          );
        }
        if (result.skipped > 0) {
          toast.error(
            t("tasks.batchPartialSkipped", { count: result.skipped }),
          );
        }
      } catch (error) {
        toast.error(error instanceof Error ? error.message : String(error));
      } finally {
        setBatchBusy(false);
        setBulkConfirm(undefined);
      }
    },
    [batchBusy, registerUndo, resolveClient, t],
  );

  const runBatchSnooze = useCallback(
    async (targets: BoardTask[], untilMs: number) => {
      if (!targets.length || batchBusy) return;
      setBatchSnoozeOpen(false);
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
          const applied = targets.filter((item) => updatedIds.has(item.id));
          setSelectedIds(new Set());
          const untilLabel = formatSnoozeUntilLabel(
            untilMs,
            Date.now(),
            snoozeDateLabels,
            i18n.language,
          );
          registerUndo(
            t("tasks.toast.snoozedCount", {
              count: result.updated,
              time: untilLabel,
            }),
            async () => {
              await batchChangeTaskWorkflowMultiHost(
                applied,
                "unsnooze",
                resolveClient,
              );
            },
          );
        }
        if (result.skipped > 0) {
          toast.error(
            t("tasks.batchPartialSkipped", { count: result.skipped }),
          );
        }
      } catch (error) {
        toast.error(error instanceof Error ? error.message : String(error));
      } finally {
        setBatchBusy(false);
      }
    },
    [batchBusy, i18n.language, registerUndo, resolveClient, snoozeDateLabels, t],
  );

  const runBatchUnsnooze = useCallback(
    async (targets: BoardTask[]) => {
      if (!targets.length || batchBusy) return;
      setBatchBusy(true);
      try {
        const result = await batchChangeTaskWorkflowMultiHost(
          targets,
          "unsnooze",
          resolveClient,
        );
        if (result.updated > 0) {
          setSelectedIds(new Set());
          toast(t("tasks.toast.unsnoozedCount", { count: result.updated }));
        }
      } catch (error) {
        toast.error(error instanceof Error ? error.message : String(error));
      } finally {
        setBatchBusy(false);
      }
    },
    [batchBusy, resolveClient, t],
  );

  function toggleOne(id: string, checked: boolean, shiftKey: boolean) {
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

  function toggleAll(checked: boolean) {
    setSelectedIds(checked ? new Set(orderedIds) : new Set());
  }

  useEffect(() => {
    if (!active) return;
    function onKeyDown(event: KeyboardEvent) {
      if (
        event.defaultPrevented ||
        event.metaKey ||
        event.ctrlKey ||
        event.altKey ||
        event.isComposing
      ) {
        return;
      }
      if (isEditableElement(event.target) || hasOpenOverlay()) return;
      const key = event.key.toLowerCase();
      if (key === "z" && !event.shiftKey) {
        if (pendingDispatch && pendingDispatch.entries.size > 0) {
          return;
        }
        const entry = undoRef.current;
        if (entry && entry.expiresAt > Date.now()) {
          event.preventDefault();
          undoRef.current = null;
          void entry.run().catch((error: Error) => toast.error(error.message));
        }
        return;
      }
      if (!filtered.length) return;
      if (key === "j") {
        event.preventDefault();
        const nextIndex = Math.min(filtered.length - 1, selectedIndex + 1);
        if (filtered[nextIndex]) setSelectedId(inboxTaskKey(filtered[nextIndex]));
        return;
      }
      if (key === "k") {
        event.preventDefault();
        const prevIndex = Math.max(0, selectedIndex - 1);
        if (filtered[prevIndex]) setSelectedId(inboxTaskKey(filtered[prevIndex]));
        return;
      }
      if (!activeTask) return;
      if (key === "a") {
        const reason =
          tab === "snoozed"
            ? "snoozed"
            : taskInboxReason(activeTask, requestRunIds, nowMs);
        if (
          activeTask.status === "unconfirmed" ||
          reason === "snoozed" ||
          tab === "snoozed"
        ) {
          event.preventDefault();
          if (tab === "snoozed") void handleQuickUnsnooze(activeTask);
          else void handleQuickAccept(activeTask);
        }
        return;
      }
      if (key === "e") {
        if (activeTask.status !== "closed") {
          event.preventDefault();
          void handleQuickArchive(activeTask);
        }
        return;
      }
      if (key === "h") {
        if (canSnoozeTask(activeTask)) {
          event.preventDefault();
          setDetailSnoozeOpen(true);
        }
        return;
      }
      if (key === "d") {
        if (event.shiftKey && pendingDispatch) {
          event.preventDefault();
          pendingDispatch.openDispatchModal(activeTask, activeTask.agentId);
        } else if (assignTriggerRef.current) {
          event.preventDefault();
          assignTriggerRef.current();
        }
      }
    }
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [
    active,
    activeTask,
    filtered,
    handleQuickAccept,
    handleQuickArchive,
    handleQuickUnsnooze,
    nowMs,
    pendingDispatch,
    requestRunIds,
    selectedIndex,
    tab,
  ]);

  function rowPreview(task: BoardTask, reason: InboxReason) {
    if (reason === "request" && task.execution?.runId) {
      const req = requestByRunId.get(task.execution.runId);
      if (req?.detail) return req.detail;
      if (req?.title) return req.title;
    }
    if (reason === "deadline" && task.deadline) {
      return formatDeadlineLabel(task.deadline, nowMs, t, i18n.language);
    }
    if (task.queue?.error) return task.queue.error;
    if (task.localNote?.trim()) return task.localNote.trim().split("\n")[0];
    if (task.body) return task.body.split("\n")[0];
    if (task.summary) return task.summary.split("\n")[0];
    if (task.agent?.name) return task.agent.name;
    return task.noteTitle ?? "";
  }

  const showSnoozedTab = allSnoozed.length > 0 || tab === "snoozed";

  return (
    <section className="task-inbox-page" aria-label={t("tasks.focus.inbox")}>
      <header className="task-inbox-topbar">
        <div className="task-inbox-heading">
          <Inbox
            className="size-4 shrink-0 text-muted-foreground"
            aria-hidden="true"
          />
          <h1>{t("tasks.focus.inbox")}</h1>
          {showSnoozedTab ? (
            <ToggleGroup
              type="single"
              variant="outline"
              size="sm"
              spacing={0}
              className="task-segmented-toggle"
              aria-label={t("tasks.inboxTabs")}
              value={tab}
              onValueChange={(value) => {
                if (value === "inbox" || value === "snoozed") {
                  setTab(value);
                  setSelectedIds(new Set());
                  setSelectedId(undefined);
                }
              }}
            >
              <ToggleGroupItem value="inbox">
                {t("tasks.inboxTab.pending")}
                <span className="ml-1 text-[11px] opacity-70 tabular-nums">
                  {allInbox.length}
                </span>
              </ToggleGroupItem>
              <ToggleGroupItem value="snoozed">
                {t("tasks.inboxTab.snoozed")}
                <span className="ml-1 text-[11px] opacity-70 tabular-nums">
                  {allSnoozed.length}
                </span>
              </ToggleGroupItem>
            </ToggleGroup>
          ) : (
            <span className="task-board-total">
              {t("tasks.inboxPendingCount", { count: allInbox.length })}
            </span>
          )}
        </div>
        <div className="task-inbox-topbar-right">
          {tab === "inbox" ? (
            activeCategories.length > 1 ? (
              <ToggleGroup
                type="single"
                variant="outline"
                size="sm"
                spacing={0}
                className="task-segmented-toggle"
                aria-label={t("tasks.filter")}
                value={reasonFilter}
                onValueChange={(value) => {
                  if (value) {
                    setReasonFilter(value as InboxReason | "all");
                    setSelectedIds(new Set());
                  }
                }}
              >
                <ToggleGroupItem value="all">
                  {t("tasks.allView")}
                </ToggleGroupItem>
                {activeCategories.map((reason) => (
                  <ToggleGroupItem key={reason} value={reason}>
                    {t("tasks.inboxReason." + reason)}
                    <span className="ml-1 text-[11px] opacity-70 tabular-nums">
                      {reasonCounts[reason]}
                    </span>
                  </ToggleGroupItem>
                ))}
              </ToggleGroup>
            ) : (
              <span className="task-inbox-subtitle">
                {t("tasks.inboxSubtitle")}
              </span>
            )
          ) : (
            <span className="task-inbox-subtitle">
              {t("tasks.snooze.tabHint")}
            </span>
          )}
          {tab === "inbox" &&
            onAiTriage &&
            (unconfirmedInView.length > 0 || selectedTasks.length > 0) &&
            agents.some((agent) => !agent.archived) && (
              <Button
                type="button"
                variant="outline"
                size="xs"
                disabled={batchBusy}
                onClick={() =>
                  onAiTriage({
                    scope:
                      selectedTasks.length > 0 ? "selected" : "unconfirmed",
                    selected:
                      selectedTasks.length > 0 ? selectedTasks : undefined,
                    unconfirmed: unconfirmedInView,
                  })
                }
              >
                <Sparkles className="size-3.5" aria-hidden="true" />
                <span>{t("tasks.aiTriage.trigger")}</span>
              </Button>
            )}
          {toolbarExtra}
          {filtered.length > 0 && (
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button
                  type="button"
                  variant="ghost"
                  size="icon-sm"
                  disabled={batchBusy}
                  aria-label={t("tasks.inboxMoreActions")}
                  title={t("tasks.inboxMoreActions")}
                >
                  <Ellipsis />
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end" className="w-56">
                {tab === "inbox" && unconfirmedInView.length > 0 && (
                  <>
                    <DropdownMenuItem
                      onSelect={() => void runBatchAccept(unconfirmedInView)}
                    >
                      <CheckCheck />
                      {t("tasks.inboxBulk.acceptUnconfirmed", {
                        count: unconfirmedInView.length,
                      })}
                    </DropdownMenuItem>
                    <DropdownMenuItem
                      onSelect={() => {
                        if (unconfirmedInView.length === 1) {
                          void runBatchArchive(unconfirmedInView);
                        } else {
                          setBulkConfirm({
                            title: t(
                              "tasks.inboxBulk.archiveUnconfirmedTitle",
                              { count: unconfirmedInView.length },
                            ),
                            description: t(
                              "tasks.inboxBulk.archiveUnconfirmedDesc",
                              { count: unconfirmedInView.length },
                            ),
                            targets: unconfirmedInView,
                          });
                        }
                      }}
                    >
                      <Archive />
                      {t("tasks.inboxBulk.archiveUnconfirmed", {
                        count: unconfirmedInView.length,
                      })}
                    </DropdownMenuItem>
                    {filtered.length > unconfirmedInView.length && (
                      <DropdownMenuSeparator />
                    )}
                  </>
                )}
                {tab === "snoozed" && (
                  <>
                    <DropdownMenuItem
                      onSelect={() => void runBatchUnsnooze(filtered)}
                    >
                      <AlarmClockOff />
                      {t("tasks.inboxBulk.wakeAllSnoozed", {
                        count: filtered.length,
                      })}
                    </DropdownMenuItem>
                    <DropdownMenuSeparator />
                  </>
                )}
                <DropdownMenuItem
                  onSelect={() => {
                    if (filtered.length === 1) {
                      void runBatchArchive(filtered);
                    } else {
                      setBulkConfirm({
                        title: t("tasks.inboxBulk.archiveAllTitle", {
                          count: filtered.length,
                        }),
                        description: t("tasks.inboxBulk.archiveAllDesc", {
                          count: filtered.length,
                        }),
                        targets: filtered,
                      });
                    }
                  }}
                >
                  <Archive />
                  {t("tasks.inboxBulk.archiveAll", {
                    count: filtered.length,
                  })}
                </DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>
          )}
        </div>
      </header>
      {triageBanner}

      <div className="task-inbox">
        <div className="task-inbox-list-pane">
          {filtered.length > 0 && (
            <div className="task-inbox-list-toolbar">
              <Checkbox
                aria-label={t("tasks.selectAllTasks")}
                checked={
                  allChecked ? true : someChecked ? "indeterminate" : false
                }
                onCheckedChange={(checked) => toggleAll(checked === true)}
              />
              <span className="task-inbox-list-toolbar-label tabular-nums">
                {selectedTasks.length > 0
                  ? t("tasks.batchSelected", { count: selectedTasks.length })
                  : t("tasks.boardTotal", { count: filtered.length })}
              </span>
              {selectedTasks.length > 0 && (
                <div className="task-inbox-list-toolbar-actions">
                  {tab === "inbox" &&
                    onAiTriage &&
                    agents.some((agent) => !agent.archived) && (
                      <Button
                        type="button"
                        size="xs"
                        variant="outline"
                        disabled={batchBusy}
                        onClick={() =>
                          onAiTriage({
                            scope: "selected",
                            selected: selectedTasks,
                            unconfirmed: unconfirmedInView,
                          })
                        }
                      >
                        <Sparkles data-icon="inline-start" />
                        {t("tasks.aiTriage.trigger")}
                      </Button>
                    )}
                  {tab === "inbox" && unconfirmedSelected.length > 0 && (
                    <Button
                      type="button"
                      size="xs"
                      disabled={batchBusy}
                      onClick={() => void runBatchAccept(unconfirmedSelected)}
                    >
                      <Check data-icon="inline-start" />
                      {t("tasks.batchAccept")}
                    </Button>
                  )}
                  {tab === "snoozed" && (
                    <Button
                      type="button"
                      size="xs"
                      variant="outline"
                      disabled={batchBusy}
                      onClick={() => void runBatchUnsnooze(selectedTasks)}
                    >
                      <AlarmClockOff data-icon="inline-start" />
                      {t("tasks.snooze.wakeNow")}
                    </Button>
                  )}
                  {tab === "inbox" && snoozableSelected.length > 0 && (
                    <TaskSnoozeMenu
                      open={batchSnoozeOpen}
                      onOpenChange={setBatchSnoozeOpen}
                      nowMs={nowMs}
                      disabled={batchBusy}
                      align="start"
                      side="bottom"
                      onSnooze={(untilMs) =>
                        void runBatchSnooze(snoozableSelected, untilMs)
                      }
                    >
                      <Button
                        type="button"
                        size="xs"
                        variant="outline"
                        disabled={batchBusy}
                        aria-label={t("tasks.batchSnooze")}
                        title={t("tasks.batchSnooze")}
                      >
                        <AlarmClock className="size-3.5" />
                      </Button>
                    </TaskSnoozeMenu>
                  )}
                  <Button
                    type="button"
                    size="xs"
                    variant="outline"
                    disabled={batchBusy}
                    onClick={() => void runBatchArchive(selectedTasks)}
                  >
                    <Archive data-icon="inline-start" />
                    {t("tasks.batchArchive")}
                  </Button>
                  <Button
                    type="button"
                    size="icon-xs"
                    variant="ghost"
                    disabled={batchBusy}
                    aria-label={t("tasks.clearSelection")}
                    onClick={() => setSelectedIds(new Set())}
                  >
                    <X className="size-3.5" />
                  </Button>
                </div>
              )}
            </div>
          )}

          {filtered.length === 0 ? (
            <div className="task-inbox-empty">
              <Empty>
                <EmptyMedia variant="icon">
                  {tab === "snoozed" ? <AlarmClock /> : <CircleCheck />}
                </EmptyMedia>
                <EmptyTitle>
                  {t(
                    term
                      ? "tasks.noMatches"
                      : tab === "snoozed"
                        ? "tasks.snooze.empty"
                        : "tasks.inboxEmpty",
                  )}
                </EmptyTitle>
                {!term && (
                  <EmptyDescription>
                    {t(
                      tab === "snoozed"
                        ? "tasks.snooze.emptyDescription"
                        : "tasks.inboxEmptyDescription",
                    )}
                  </EmptyDescription>
                )}
              </Empty>
            </div>
          ) : (
            <ul className="task-inbox-items" role="list">
              {filtered.map((task) => {
                const taskHost = resolveHost(task.hostId);
                const key = inboxTaskKey(task);
                const reason =
                  tab === "snoozed"
                    ? "snoozed"
                    : (taskInboxReason(task, requestRunIds, nowMs) ?? "review");
                const isCurrent =
                  activeTask !== undefined && key === inboxTaskKey(activeTask);
                const isChecked = selectedIds.has(key);
                const preview =
                  tab === "snoozed" && task.snoozedUntil
                    ? t("tasks.snooze.untilLabel", {
                        time: formatSnoozeUntilLabel(
                          task.snoozedUntil,
                          nowMs,
                          snoozeDateLabels,
                          i18n.language,
                        ),
                      })
                    : rowPreview(task, reason);
                const chipStatus =
                  reason === "attention" ||
                  (reason === "deadline" && task.deadline?.urgency === "overdue")
                    ? "failed"
                    : reason === "request" ||
                        reason === "review" ||
                        reason === "deadline" ||
                        reason === "snoozed"
                      ? "attention"
                      : "todo";
                const canQuickAccept =
                  tab === "inbox" &&
                  (task.status === "unconfirmed" || reason === "snoozed");
                return (
                  <li
                    key={key}
                    className="task-inbox-row"
                    data-current={isCurrent || undefined}
                    data-checked={isChecked || undefined}
                    data-selecting={selectedTasks.length > 0 || undefined}
                  >
                    <Checkbox
                      className="task-inbox-row-check"
                      aria-label={t("tasks.selectTask", { title: task.title })}
                      checked={isChecked}
                      onClick={(event) => {
                        lastShiftRef.current = event.shiftKey;
                      }}
                      onCheckedChange={(value) => {
                        const shift = lastShiftRef.current;
                        lastShiftRef.current = false;
                        toggleOne(key, value === true, shift);
                      }}
                    />
                    <button
                      type="button"
                      className="task-inbox-item"
                      aria-current={isCurrent ? "true" : undefined}
                      data-reason={reason}
                      onClick={() => setSelectedId(key)}
                    >
                      <div className="task-inbox-item-top">
                        <span className="task-inbox-item-meta">
                          <TaskSourceIcon
                            pluginId={task.pluginId}
                            contributionId={task.contributionId}
                            source={task.source}
                            size={13}
                            className="shrink-0 opacity-80"
                          />
                          {pendingDispatch?.hasPending(task) ? (
                            <span
                              className="task-status-chip"
                              data-status="running"
                            >
                              {t("tasks.dispatchPendingBadge")}
                            </span>
                          ) : (
                            <span
                              className="task-status-chip"
                              data-status={chipStatus}
                            >
                              {tab === "snoozed" && task.snoozedUntil
                                ? formatSnoozeUntilLabel(
                                    task.snoozedUntil,
                                    nowMs,
                                    snoozeDateLabels,
                                    i18n.language,
                                  )
                                : reason === "deadline" &&
                                    task.deadline?.urgency === "overdue"
                                  ? t("tasks.inboxReason.overdue")
                                  : t("tasks.inboxReason." + reason)}
                            </span>
                          )}
                          {showHostBadge && task.hostName && (
                            <span className="task-list-tag task-host-tag shrink-0">
                              {task.hostName}
                            </span>
                          )}
                          {task.deadline && reason !== "deadline" && (
                            <TaskDeadlineBadge
                              deadline={task.deadline}
                              nowMs={nowMs}
                              compact
                            />
                          )}
                          {(task.project || task.reference) && (
                            <span className="truncate text-muted-foreground">
                              {task.project}
                              {task.reference ? ` ${task.reference}` : ""}
                            </span>
                          )}
                        </span>
                        {task.agent ? (
                          <HostProvider host={taskHost}>
                            <AgentAvatar agent={task.agent} size="sm" />
                          </HostProvider>
                        ) : (
                          <span
                            className="task-avatar-empty"
                            aria-hidden="true"
                          >
                            ?
                          </span>
                        )}
                      </div>
                      <div className="task-inbox-item-title line-clamp-2">
                        {task.title}
                      </div>
                      {preview && (
                        <div className="task-inbox-item-preview truncate">
                          {preview}
                        </div>
                      )}
                    </button>
                    <div className="task-inbox-row-quick">
                      {canQuickAccept && (
                        <Button
                          type="button"
                          variant="ghost"
                          size="icon-xs"
                          disabled={batchBusy}
                          aria-label={
                            task.status === "unconfirmed"
                              ? t("tasks.acceptTask")
                              : t("tasks.snooze.acknowledge")
                          }
                          title={
                            task.status === "unconfirmed"
                              ? t("tasks.acceptTask")
                              : t("tasks.snooze.acknowledge")
                          }
                          onClick={() => void handleQuickAccept(task)}
                        >
                          <Check className="size-3.5" />
                        </Button>
                      )}
                      {tab === "snoozed" ? (
                        <Button
                          type="button"
                          variant="ghost"
                          size="icon-xs"
                          disabled={batchBusy}
                          aria-label={t("tasks.snooze.wakeNow")}
                          title={t("tasks.snooze.wakeNow")}
                          onClick={() => void handleQuickUnsnooze(task)}
                        >
                          <AlarmClockOff className="size-3.5" />
                        </Button>
                      ) : (
                        canSnoozeTask(task) && (
                          <TaskSnoozeMenu
                            nowMs={nowMs}
                            snoozedUntil={task.snoozedUntil}
                            disabled={batchBusy}
                            align="end"
                            side="bottom"
                            onSnooze={(untilMs) =>
                              void handleQuickSnooze(task, untilMs)
                            }
                          >
                            <Button
                              type="button"
                              variant="ghost"
                              size="icon-xs"
                              disabled={batchBusy}
                              aria-label={t("tasks.snooze.action")}
                              title={t("tasks.snooze.action")}
                            >
                              <AlarmClock className="size-3.5" />
                            </Button>
                          </TaskSnoozeMenu>
                        )
                      )}
                      <Button
                        type="button"
                        variant="ghost"
                        size="icon-xs"
                        disabled={batchBusy}
                        aria-label={t("tasks.archiveItem")}
                        title={t("tasks.archiveItem")}
                        onClick={() => void handleQuickArchive(task)}
                      >
                        <Archive className="size-3.5" />
                      </Button>
                    </div>
                  </li>
                );
              })}
            </ul>
          )}

          {filtered.length > 0 && selectedTasks.length === 0 && (
            <div className="task-inbox-shortcut-hint" aria-hidden="true">
              {t("tasks.inboxShortcutsHint")}
            </div>
          )}
        </div>

        <div className="task-inbox-detail-pane">
          {activeTask ? (
            (() => {
              const activeTaskHost = resolveHost(activeTask.hostId);
              const activeHostData = hostDataById?.get(activeTaskHost.id);
              const activeClient = activeTaskHost.client;
              return (
                <HostProvider host={activeTaskHost}>
                  <BoardTaskDetail
                    key={inboxTaskKey(activeTask)}
                    embedded
                    showHostBadge={showHostBadge}
                    target={activeTask}
                    agents={activeHostData?.agents ?? agents}
                    execution={
                      activeHostData?.executions.get(activeTask.id) ??
                      executions.get(activeTask.id)
                    }
                    workflow={
                      activeHostData?.workflows.get(activeTask.id) ??
                      workflows.get(activeTask.id)
                    }
                    requests={activeHostData?.requests ?? requests}
                    agentMetrics={activeHostData?.agentMetricsMap ?? agentMetrics}
                    reminderSettings={
                      activeHostData?.reminderSettings ?? reminderSettings
                    }
                    nowMs={nowMs}
                    snoozeOpen={detailSnoozeOpen}
                    onSnoozeOpenChange={setDetailSnoozeOpen}
                    assignTriggerRef={assignTriggerRef}
                    onTriageAction={(action, meta) => {
                      if (
                        action === "accept" ||
                        action === "close" ||
                        action === "snooze" ||
                        action === "unsnooze" ||
                        action === "delete" ||
                        action === "complete" ||
                        action === "enqueue"
                      ) {
                        advancePast(inboxTaskKey(activeTask));
                      }
                      if (action === "close") {
                        undoRef.current = {
                          expiresAt: Date.now() + 10_000,
                          run: () =>
                            changeTaskWorkflow(
                              activeTask,
                              "reopen",
                              undefined,
                              activeClient,
                            ),
                        };
                      } else if (action === "accept") {
                        undoRef.current = {
                          expiresAt: Date.now() + 10_000,
                          run: () =>
                            changeTaskWorkflow(
                              activeTask,
                              "unaccept",
                              undefined,
                              activeClient,
                            ),
                        };
                      } else if (action === "snooze") {
                        const prev = meta?.previousSnoozedUntil;
                        undoRef.current = {
                          expiresAt: Date.now() + 10_000,
                          run: () =>
                            prev && prev > Date.now()
                              ? changeTaskWorkflow(
                                  activeTask,
                                  "snooze",
                                  { snoozedUntil: prev },
                                  activeClient,
                                )
                              : changeTaskWorkflow(
                                  activeTask,
                                  "unsnooze",
                                  undefined,
                                  activeClient,
                                ),
                        };
                      } else if (
                        action === "unsnooze" &&
                        meta?.previousSnoozedUntil &&
                        meta.previousSnoozedUntil > Date.now()
                      ) {
                        const prev = meta.previousSnoozedUntil;
                        undoRef.current = {
                          expiresAt: Date.now() + 10_000,
                          run: () =>
                            changeTaskWorkflow(
                              activeTask,
                              "snooze",
                              { snoozedUntil: prev },
                              activeClient,
                            ),
                        };
                      }
                    }}
                    onPrev={
                      selectedIndex > 0
                        ? () =>
                            setSelectedId(
                              inboxTaskKey(filtered[selectedIndex - 1]),
                            )
                        : undefined
                    }
                    onNext={
                      selectedIndex < filtered.length - 1
                        ? () =>
                            setSelectedId(
                              inboxTaskKey(filtered[selectedIndex + 1]),
                            )
                        : undefined
                    }
                    onLocate={(noteId, taskId) =>
                      onLocate(activeTaskHost.id, noteId, taskId)
                    }
                    onOpenChat={(exec, title) =>
                      onOpenChat(activeTaskHost.id, exec, title)
                    }
                    onOpenAutomation={(id) =>
                      onOpenAutomation(id, activeTaskHost.id)
                    }
                    onOpenRun={(run, title, opts) =>
                      onOpenRun(activeTaskHost.id, run, title, opts)
                    }
                    onOpenOrigin={(item) =>
                      onOpenOrigin(activeTaskHost.id, item)
                    }
                  />
                </HostProvider>
              );
            })()
          ) : (
            <div className="task-inbox-empty">
              <Empty>
                <EmptyMedia variant="icon">
                  {tab === "snoozed" ? <AlarmClock /> : <CircleCheck />}
                </EmptyMedia>
                <EmptyTitle>
                  {t(
                    tab === "snoozed"
                      ? "tasks.snooze.empty"
                      : "tasks.inboxEmpty",
                  )}
                </EmptyTitle>
              </Empty>
            </div>
          )}
        </div>
      </div>

      <Dialog
        open={!!bulkConfirm}
        onOpenChange={(open) => {
          if (!open && !batchBusy) setBulkConfirm(undefined);
        }}
      >
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{bulkConfirm?.title}</DialogTitle>
            <DialogDescription>{bulkConfirm?.description}</DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              disabled={batchBusy}
              onClick={() => setBulkConfirm(undefined)}
            >
              {t("common.cancel")}
            </Button>
            <Button
              type="button"
              variant="destructive"
              disabled={batchBusy}
              onClick={() => {
                if (bulkConfirm) void runBatchArchive(bulkConfirm.targets);
              }}
            >
              {t("tasks.batchArchive")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </section>
  );
}
