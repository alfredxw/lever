import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  AlarmClock,
  AlertTriangle,
  Archive,
  ArrowUpRight,
  Check,
  ChevronDown,
  ChevronRight,
  Info,
  LoaderCircle,
  MessageSquare,
  RotateCw,
  Sparkles,
  Square,
  X,
} from "lucide-react";
import { Dialog as DialogPrimitive } from "radix-ui";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { useHost } from "@/api/hostContext";
import type {
  Agent,
  Request,
  TaskTriageItem,
  TaskTriageSnapshot,
} from "@/api/types.gen";
import { MessageResponse } from "@/components/ai-elements/message-response";
import { ActivityTime } from "@/components/workbench/ActivityTime";
import { Alert, AlertDescription } from "@/components/ui/alert";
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
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@/components/ui/popover";
import { Skeleton } from "@/components/ui/skeleton";
import { AgentAvatar } from "@/features/agents/AgentAvatar";
import type { OpenRun } from "@/features/chat/DelegatedTasks";
import { RequestCard } from "@/features/chat/RequestCard";
import { TaskSnoozeMenu } from "./TaskSnoozeMenu";
import {
  canHandOffTask,
  formatWaitDuration,
  type BoardTask,
} from "./taskBoardModel";
import {
  buildClarifyDraftText,
  triageTierTone,
  type AiTriageAction,
} from "./taskAiTriageLogic";
import { canSnoozeTask, formatSnoozeUntilLabel } from "./taskTriageLogic";
import { batchChangeTaskWorkflow } from "./taskWorkflow";
import {
  batchEnqueueTasks,
  clearTaskTriage,
  isTriageSnapshotActive,
  stopTaskTriageRun,
  undoBatchEnqueue,
} from "./useTaskAiTriage";

type UndoEntry = {
  expiresAt: number;
  run: () => Promise<void>;
};

type PartialBanner = {
  succeeded: number;
  skipped: number;
  firstReason: string;
};

const GROUP_ORDER: ReadonlyArray<{
  id: AiTriageAction;
  dot: "positive" | "attention" | "muted";
}> = [
  { id: "enqueue", dot: "positive" },
  { id: "review", dot: "attention" },
  { id: "clarify", dot: "muted" },
  { id: "defer", dot: "muted" },
];

function isEditableElement(target: EventTarget | null): boolean {
  if (!(target instanceof HTMLElement)) return false;
  if (target.isContentEditable) return true;
  const tag = target.tagName;
  return tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT";
}

function liveTaskTerminalLabel(
  task: BoardTask | undefined,
  action: AiTriageAction,
  t: (key: string, opts?: Record<string, unknown>) => string,
): string | undefined {
  if (!task) return t("tasks.aiTriage.stateRemoved");
  if (task.status === "done") return t("tasks.status.done");
  if (task.status === "closed") return t("tasks.status.closed");
  if (action === "enqueue" || action === "review") {
    if (task.status === "queued") return t("tasks.status.queued");
    if (task.status === "running" || task.status === "attention")
      return t("tasks.status.running");
    if (task.status === "review") return t("tasks.status.review");
  }
  return undefined;
}

export function TaskAiTriageBanner({
  snapshot,
  tasks,
  agents,
  onOpen,
  onClear,
}: {
  snapshot: TaskTriageSnapshot;
  tasks: BoardTask[];
  agents: Agent[];
  onOpen: () => void;
  onClear: () => void;
}) {
  const { t } = useTranslation();
  const running = isTriageSnapshotActive(snapshot);
  const agent = agents.find((a) => a.id === snapshot.agentId);
  const remainingCount = useMemo(() => {
    if (running || snapshot.fallback || !snapshot.items?.length) return 0;
    const byId = new Map(tasks.map((task) => [task.id, task]));
    return snapshot.items.filter(
      (item) => !liveTaskTerminalLabel(byId.get(item.taskId), item.action, t),
    ).length;
  }, [running, snapshot.fallback, snapshot.items, t, tasks]);

  return (
    <div className="task-ai-triage-banner" role="region" aria-label={t("tasks.aiTriage.title")}>
      {running ? (
        <LoaderCircle
          className="size-3.5 shrink-0 animate-spin text-[var(--status-positive)]"
          aria-hidden="true"
        />
      ) : (
        <span
          className="task-ai-triage-dot"
          data-tone={
            snapshot.status === "failed" || snapshot.status === "interrupted"
              ? "danger"
              : snapshot.fallback
                ? "attention"
                : "positive"
          }
          aria-hidden="true"
        />
      )}
      <span className="truncate text-xs text-foreground/85">
        {running
          ? t("tasks.aiTriage.bannerRunning", {
              count: snapshot.taskIds.length,
              agent: agent?.name ?? "",
            })
          : snapshot.status === "failed" || snapshot.status === "interrupted"
            ? t("tasks.aiTriage.bannerFailed", {
                agent: agent?.name ?? "",
              })
            : snapshot.fallback
              ? t("tasks.aiTriage.bannerFallback", {
                  agent: agent?.name ?? "",
                })
              : t("tasks.aiTriage.bannerReady", {
                  agent: agent?.name ?? "",
                  remaining: remainingCount,
                })}
      </span>
      <div className="task-ai-triage-banner-actions">
        <Button type="button" size="xs" variant="outline" onClick={onOpen}>
          {running ? t("tasks.aiTriage.viewProgress") : t("tasks.aiTriage.resumeView")}
        </Button>
        {!running && (
          <Button
            type="button"
            size="icon-xs"
            variant="ghost"
            aria-label={t("tasks.aiTriage.clearSnapshot")}
            title={t("tasks.aiTriage.clearSnapshot")}
            onClick={onClear}
          >
            <X className="size-3.5" />
          </Button>
        )}
      </div>
    </div>
  );
}

export function TaskAiTriageSheet({
  open,
  snapshot,
  tasks,
  agents,
  requests,
  nowMs = Date.now(),
  onOpenChange,
  onRerun,
  onOpenRun,
  onComposeDraft,
  onOpenTask,
}: {
  open: boolean;
  snapshot: TaskTriageSnapshot | null | undefined;
  tasks: BoardTask[];
  agents: Agent[];
  requests: Request[];
  nowMs?: number;
  onOpenChange: (open: boolean) => void;
  onRerun: () => void;
  onOpenRun: OpenRun;
  onComposeDraft: (input: { agentId: string; mode: "topic"; text: string }) => void;
  onOpenTask?: (task: BoardTask) => void;
}) {
  const { t, i18n } = useTranslation();
  const [checkedIds, setCheckedIds] = useState<Set<string>>(() => new Set());
  const [agentOverrides, setAgentOverrides] = useState<Record<string, string>>({});
  const [appliedLabels, setAppliedLabels] = useState<Record<string, string>>({});
  const [rowErrors, setRowErrors] = useState<Record<string, string>>({});
  const [partialBanner, setPartialBanner] = useState<PartialBanner | null>(null);
  const [collapsedGroups, setCollapsedGroups] = useState<Set<string>>(() => new Set());
  const host = useHost();
  const [unclassifiedOpen, setUnclassifiedOpen] = useState(false);
  const [openAgentPickerId, setOpenAgentPickerId] = useState<string | null>(null);
  const [snoozeMenuOpen, setSnoozeMenuOpen] = useState(false);
  const [closeConfirmTargets, setCloseConfirmTargets] = useState<BoardTask[] | null>(null);
  const [busy, setBusy] = useState(false);
  const [stopping, setStopping] = useState(false);
  const [tickMs, setTickMs] = useState(() => Date.now());
  const initializedKeyRef = useRef<string>("");
  const undoRef = useRef<UndoEntry | null>(null);

  const running = isTriageSnapshotActive(snapshot);

  useEffect(() => {
    if (!open || !running) return;
    setTickMs(Date.now());
    const timer = window.setInterval(() => setTickMs(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, [open, running]);

  const activeAgents = useMemo(
    () => agents.filter((agent) => !agent.archived),
    [agents],
  );
  const agentsById = useMemo(
    () => new Map(agents.map((agent) => [agent.id, agent])),
    [agents],
  );
  const tasksById = useMemo(
    () => new Map(tasks.map((task) => [task.id, task])),
    [tasks],
  );

  // Initialize default checked set once per completed snapshot run:
  // only "enqueue" items that are still handoff-eligible are pre-selected.
  useEffect(() => {
    if (!snapshot) {
      initializedKeyRef.current = "";
      return;
    }
    const items = snapshot.items ?? [];
    const key = `${snapshot.runId}:${snapshot.status}:${items.length}`;
    if (key === initializedKeyRef.current) return;
    if (snapshot.runId !== initializedKeyRef.current.split(":")[0]) {
      setAgentOverrides({});
      setAppliedLabels({});
      setRowErrors({});
      setPartialBanner(null);
      setCollapsedGroups(new Set());
      setUnclassifiedOpen(false);
      setOpenAgentPickerId(null);
    }
    if (!isTriageSnapshotActive(snapshot) && items.length > 0) {
      const next = new Set<string>();
      for (const item of items) {
        if (item.action !== "enqueue") continue;
        const task = tasksById.get(item.taskId);
        if (task && canHandOffTask(task)) {
          next.add(item.taskId);
        }
      }
      setCheckedIds(next);
      initializedKeyRef.current = key;
    } else if (isTriageSnapshotActive(snapshot)) {
      setCheckedIds(new Set());
      initializedKeyRef.current = key;
    }
  }, [snapshot, tasksById]);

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

  useEffect(() => {
    if (!open) return;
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
      if (isEditableElement(event.target)) return;
      if (event.key.toLowerCase() === "z") {
        const entry = undoRef.current;
        if (entry && entry.expiresAt > Date.now()) {
          event.preventDefault();
          undoRef.current = null;
          void entry.run().catch((error: Error) => toast.error(error.message));
        }
      }
    }
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [open]);

  const snoozeDateLabels = useMemo(
    () => ({
      today: t("tasks.deadline.today"),
      tomorrow: t("tasks.deadline.tomorrow"),
    }),
    [t],
  );

  const pendingRequest = useMemo(() => {
    if (!snapshot) return undefined;
    return requests.find(
      (req) => req.status === "pending" && req.runId === snapshot.runId,
    );
  }, [requests, snapshot]);

  const itemsByGroup = useMemo(() => {
    const grouped: Record<AiTriageAction, TaskTriageItem[]> = {
      enqueue: [],
      review: [],
      clarify: [],
      defer: [],
    };
    for (const item of snapshot?.items ?? []) {
      grouped[item.action]?.push(item);
    }
    return grouped;
  }, [snapshot?.items]);

  const isItemActionable = useCallback(
    (item: TaskTriageItem) => {
      if (appliedLabels[item.taskId]) return false;
      const task = tasksById.get(item.taskId);
      if (!task) return false;
      if (liveTaskTerminalLabel(task, item.action, t)) return false;
      if (item.action === "enqueue" || item.action === "review") {
        return canHandOffTask(task);
      }
      if (item.action === "defer") {
        return task.status !== "closed" && task.status !== "done";
      }
      return true;
    },
    [appliedLabels, t, tasksById],
  );

  const resolvedAgentId = useCallback(
    (item: TaskTriageItem) => {
      const candidate =
        agentOverrides[item.taskId] ??
        item.recommendedAgentId ??
        snapshot?.agentId;
      if (candidate && activeAgents.some((a) => a.id === candidate)) {
        return candidate;
      }
      return activeAgents[0]?.id ?? "";
    },
    [activeAgents, agentOverrides, snapshot?.agentId],
  );

  const remainingTotal = useMemo(() => {
    return (snapshot?.items ?? []).filter((item) => isItemActionable(item))
      .length;
  }, [isItemActionable, snapshot?.items]);

  if (!snapshot) return null;

  const triageAgent = agentsById.get(snapshot.agentId);
  const tierTone = triageTierTone(snapshot.permissionTier);
  const startedMs = Date.parse(snapshot.startedAt || snapshot.createdAt);
  const elapsedMs =
    running && Number.isFinite(startedMs) ? Math.max(1000, tickMs - startedMs) : 0;

  function openOriginalConversation() {
    if (!snapshot) return;
    onOpenChange(false);
    onOpenRun(
      {
        chatId: snapshot.chatId,
        sessionId: snapshot.sessionId,
        runId: snapshot.runId,
        topic: true,
        agentId: snapshot.agentId,
      },
      t("tasks.aiTriage.topicTitle", { count: snapshot.taskIds.length }),
    );
  }

  async function handleStop() {
    if (!snapshot || stopping) return;
    setStopping(true);
    try {
      await stopTaskTriageRun(snapshot.runId, host.client);
      toast(t("tasks.aiTriage.toast.stopped"));
    } catch (error) {
      toast.error(error instanceof Error ? error.message : String(error));
    } finally {
      setStopping(false);
    }
  }

  async function handleClear() {
    try {
      await clearTaskTriage(host.client);
      onOpenChange(false);
      toast(t("tasks.aiTriage.toast.cleared"));
    } catch (error) {
      toast.error(error instanceof Error ? error.message : String(error));
    }
  }

  function toggleOne(taskId: string) {
    setCheckedIds((prev) => {
      const next = new Set(prev);
      if (next.has(taskId)) next.delete(taskId);
      else next.add(taskId);
      return next;
    });
  }

  function toggleGroup(action: AiTriageAction) {
    const actionable = itemsByGroup[action].filter((item) =>
      isItemActionable(item),
    );
    if (!actionable.length) return;
    const allSelected = actionable.every((item) => checkedIds.has(item.taskId));
    setCheckedIds((prev) => {
      const next = new Set(prev);
      for (const item of actionable) {
        if (allSelected) next.delete(item.taskId);
        else next.add(item.taskId);
      }
      return next;
    });
  }

  function toggleCollapse(groupId: string) {
    setCollapsedGroups((prev) => {
      const next = new Set(prev);
      if (next.has(groupId)) next.delete(groupId);
      else next.add(groupId);
      return next;
    });
  }

  async function handleBatchEnqueue(action: "enqueue" | "review") {
    if (busy) return;
    const selectedItems = itemsByGroup[action].filter(
      (item) => checkedIds.has(item.taskId) && isItemActionable(item),
    );
    if (!selectedItems.length) return;

    const entries = selectedItems
      .map((item) => {
        const task = tasksById.get(item.taskId);
        const agentId = resolvedAgentId(item);
        return task && agentId ? { task, agentId } : null;
      })
      .filter((entry): entry is { task: BoardTask; agentId: string } => !!entry);
    if (!entries.length) {
      toast.error(t("tasks.aiTriage.noAgents"));
      return;
    }

    setBusy(true);
    setPartialBanner(null);
    try {
      const outcome = await batchEnqueueTasks(
        entries,
        {
          sourceRemoved: t("tasks.sourceRemoved"),
          imagesChanged: t("tasks.dispatchImagesChanged"),
        },
        host.client,
      );

      const nextApplied: Record<string, string> = {};
      const clearedErrorIds: string[] = [];
      const appliedIds = new Set<string>();
      for (const entry of outcome.applied) {
        const agentName = agentsById.get(entry.agentId)?.name;
        nextApplied[entry.task.id] = agentName
          ? t("tasks.aiTriage.appliedQueuedAgent", { agent: agentName })
          : t("tasks.aiTriage.appliedQueued");
        clearedErrorIds.push(entry.task.id);
        appliedIds.add(entry.task.id);
      }

      const nextErrors: Record<string, string> = {};
      for (const item of outcome.skipped) {
        nextErrors[item.task.id] = item.message;
      }

      setAppliedLabels((prev) => ({ ...prev, ...nextApplied }));
      setRowErrors((prev) => {
        const updated = { ...prev };
        for (const id of clearedErrorIds) delete updated[id];
        return { ...updated, ...nextErrors };
      });
      setCheckedIds((prev) => {
        const next = new Set(prev);
        for (const id of appliedIds) next.delete(id);
        return next;
      });

      if (outcome.skipped.length > 0) {
        const first = outcome.skipped[0];
        const label = first.task.reference || first.task.title;
        setPartialBanner({
          succeeded: outcome.applied.length,
          skipped: outcome.skipped.length,
          firstReason: `${label}: ${first.message}`,
        });
      }

      if (outcome.applied.length > 0) {
        const appliedSnapshot = outcome.applied;
        const msg =
          outcome.skipped.length > 0
            ? t("tasks.aiTriage.toast.enqueuedPartial", {
                enqueued: outcome.applied.length,
                skipped: outcome.skipped.length,
              })
            : t("tasks.aiTriage.toast.enqueuedCount", {
                count: outcome.applied.length,
              });
        registerUndo(msg, async () => {
          const undone = await undoBatchEnqueue(appliedSnapshot, host.client);
          const withdrawnIds = new Set(undone.withdrawn.map((e) => e.task.id));
          setAppliedLabels((prev) => {
            const next = { ...prev };
            for (const id of withdrawnIds) delete next[id];
            for (const started of undone.alreadyStarted) {
              next[started.task.id] = t("tasks.status.running");
            }
            return next;
          });
          setCheckedIds((prev) => {
            const next = new Set(prev);
            for (const id of withdrawnIds) next.add(id);
            return next;
          });
          if (undone.alreadyStarted.length > 0) {
            toast(
              t("tasks.aiTriage.toast.undidEnqueuePartial", {
                withdrawn: undone.withdrawn.length,
                started: undone.alreadyStarted.length,
              }),
            );
          } else {
            toast(
              t("tasks.aiTriage.toast.undidEnqueue", {
                count: undone.withdrawn.length,
              }),
            );
          }
        });
      } else if (outcome.skipped.length > 0) {
        toast.error(
          t("tasks.batchPartialSkipped", { count: outcome.skipped.length }),
        );
      }
    } catch (error) {
      toast.error(error instanceof Error ? error.message : String(error));
    } finally {
      setBusy(false);
    }
  }

  async function handleBatchSnooze(untilMs: number) {
    setSnoozeMenuOpen(false);
    if (busy) return;
    const targets = itemsByGroup.defer
      .filter((item) => checkedIds.has(item.taskId) && isItemActionable(item))
      .map((item) => tasksById.get(item.taskId))
      .filter((task): task is BoardTask => !!task && canSnoozeTask(task));
    if (!targets.length) return;

    setBusy(true);
    try {
      const result = await batchChangeTaskWorkflow(
        targets,
        "snooze",
        { snoozedUntil: untilMs },
        host.client,
      );
      if (result.updated > 0) {
        const updatedIds = new Set(
          result.results
            .filter((entry) => entry.outcome === "updated")
            .map((entry) => entry.id),
        );
        const applied = targets.filter((task) => updatedIds.has(task.id));
        const untilLabel = formatSnoozeUntilLabel(
          untilMs,
          Date.now(),
          snoozeDateLabels,
          i18n.language,
        );
        setAppliedLabels((prev) => {
          const next = { ...prev };
          for (const id of updatedIds) {
            next[id] = t("tasks.aiTriage.appliedSnoozed", { time: untilLabel });
          }
          return next;
        });
        setCheckedIds((prev) => {
          const next = new Set(prev);
          for (const id of updatedIds) next.delete(id);
          return next;
        });
        registerUndo(
          t("tasks.toast.snoozedCount", {
            count: result.updated,
            time: untilLabel,
          }),
          async () => {
            await batchChangeTaskWorkflow(
              applied,
              "unsnooze",
              undefined,
              host.client,
            );
            setAppliedLabels((prev) => {
              const next = { ...prev };
              for (const task of applied) delete next[task.id];
              return next;
            });
            setCheckedIds((prev) => {
              const next = new Set(prev);
              for (const task of applied) next.add(task.id);
              return next;
            });
          },
        );
      }
      if (result.skipped > 0) {
        toast.error(t("tasks.batchPartialSkipped", { count: result.skipped }));
      }
    } catch (error) {
      toast.error(error instanceof Error ? error.message : String(error));
    } finally {
      setBusy(false);
    }
  }

  async function executeBatchClose(targets: BoardTask[]) {
    if (!targets.length || busy) return;
    setBusy(true);
    try {
      const result = await batchChangeTaskWorkflow(
        targets,
        "close",
        undefined,
        host.client,
      );
      if (result.updated > 0) {
        const updatedIds = new Set(
          result.results
            .filter((entry) => entry.outcome === "updated")
            .map((entry) => entry.id),
        );
        const applied = targets.filter((task) => updatedIds.has(task.id));
        setAppliedLabels((prev) => {
          const next = { ...prev };
          for (const id of updatedIds) next[id] = t("tasks.status.closed");
          return next;
        });
        setCheckedIds((prev) => {
          const next = new Set(prev);
          for (const id of updatedIds) next.delete(id);
          return next;
        });
        registerUndo(
          t("tasks.toast.archivedCount", { count: result.updated }),
          async () => {
            await batchChangeTaskWorkflow(
              applied,
              "reopen",
              undefined,
              host.client,
            );
            setAppliedLabels((prev) => {
              const next = { ...prev };
              for (const task of applied) delete next[task.id];
              return next;
            });
            setCheckedIds((prev) => {
              const next = new Set(prev);
              for (const task of applied) next.add(task.id);
              return next;
            });
          },
        );
      }
      if (result.skipped > 0) {
        toast.error(t("tasks.batchPartialSkipped", { count: result.skipped }));
      }
    } catch (error) {
      toast.error(error instanceof Error ? error.message : String(error));
    } finally {
      setBusy(false);
      setCloseConfirmTargets(null);
    }
  }

  function requestBatchClose() {
    const targets = itemsByGroup.defer
      .filter((item) => checkedIds.has(item.taskId) && isItemActionable(item))
      .map((item) => tasksById.get(item.taskId))
      .filter((task): task is BoardTask => !!task && task.status !== "closed");
    if (!targets.length) return;
    if (targets.length === 1) {
      void executeBatchClose(targets);
    } else {
      setCloseConfirmTargets(targets);
    }
  }

  function handleClarify(item: TaskTriageItem) {
    const task = tasksById.get(item.taskId);
    const targetAgentId = resolvedAgentId(item);
    if (!task || !targetAgentId) {
      toast.error(t("tasks.aiTriage.noAgents"));
      return;
    }
    const text = buildClarifyDraftText(task, item.questions ?? [], i18n.language);
    onOpenChange(false);
    onComposeDraft({ agentId: targetAgentId, mode: "topic", text });
  }

  const enqueueCheckedCount = itemsByGroup.enqueue.filter(
    (item) => checkedIds.has(item.taskId) && isItemActionable(item),
  ).length;
  const isTerminalError =
    snapshot.status === "failed" ||
    snapshot.status === "interrupted" ||
    snapshot.status === "cancelled";
  const hasMoreCandidates =
    (snapshot.totalCandidates ?? 0) > snapshot.taskIds.length;

  return (
    <>
      <Dialog open={open} onOpenChange={onOpenChange}>
        <DialogPrimitive.Portal>
          <DialogPrimitive.Overlay className="task-ai-triage-overlay" />
          <DialogPrimitive.Content
            className="task-ai-triage-sheet"
            aria-describedby={undefined}
          >
            <header className="task-ai-triage-sheet-head">
              <div className="min-w-0 flex-1">
                <div className="task-ai-triage-sheet-title-row">
                  {running ? (
                    <LoaderCircle
                      className="size-4 shrink-0 animate-spin text-[var(--status-positive)]"
                      aria-hidden="true"
                    />
                  ) : (
                    <Sparkles
                      className="size-4 shrink-0 text-muted-foreground"
                      aria-hidden="true"
                    />
                  )}
                  <DialogPrimitive.Title className="truncate text-sm font-semibold">
                    {running
                      ? t("tasks.aiTriage.runningTitle", {
                          count: snapshot.taskIds.length,
                        })
                      : snapshot.fallback
                        ? t("tasks.aiTriage.reportTitle")
                        : t("tasks.aiTriage.title")}
                  </DialogPrimitive.Title>
                  <span className="task-ai-triage-chip" data-tone={tierTone}>
                    {t("tasks.aiTriage.tier." + snapshot.permissionTier)}
                  </span>
                  {snapshot.fallback && !running && (
                    <span className="task-ai-triage-chip" data-tone="attention">
                      {t("tasks.aiTriage.markdownFallbackBadge")}
                    </span>
                  )}
                </div>
                <div className="task-ai-triage-sheet-sub">
                  {triageAgent && (
                    <span className="inline-flex items-center gap-1.5">
                      <AgentAvatar agent={triageAgent} size="sm" />
                      <span>{triageAgent.name}</span>
                    </span>
                  )}
                  <span aria-hidden="true">·</span>
                  {running && elapsedMs > 0 ? (
                    <span className="tabular-nums">
                      {t("tasks.aiTriage.elapsed", {
                        duration: formatWaitDuration(elapsedMs, t),
                      })}
                    </span>
                  ) : (
                    <ActivityTime timestamp={snapshot.finishedAt || snapshot.createdAt} />
                  )}
                  {!running && !snapshot.fallback && (snapshot.items?.length ?? 0) > 0 && (
                    <>
                      <span aria-hidden="true">·</span>
                      <span className="tabular-nums">
                        {t("tasks.aiTriage.summaryCounts", {
                          total: snapshot.taskIds.length,
                          remaining: remainingTotal,
                        })}
                      </span>
                    </>
                  )}
                  <span aria-hidden="true">·</span>
                  <span>{t("tasks.aiTriage.ephemeralHint")}</span>
                </div>
              </div>
              <div className="task-ai-triage-sheet-actions">
                <Button
                  type="button"
                  size="xs"
                  variant="outline"
                  onClick={openOriginalConversation}
                >
                  <span>{t("tasks.aiTriage.openConversation")}</span>
                  <ArrowUpRight className="size-3.5" aria-hidden="true" />
                </Button>
                {running ? (
                  <Button
                    type="button"
                    size="xs"
                    variant="ghost"
                    disabled={stopping}
                    onClick={() => void handleStop()}
                  >
                    <Square className="size-3" aria-hidden="true" />
                    <span>{t("chat.stop")}</span>
                  </Button>
                ) : (
                  <Button
                    type="button"
                    size="icon-xs"
                    variant="ghost"
                    aria-label={t("tasks.aiTriage.rerun")}
                    title={t("tasks.aiTriage.rerun")}
                    onClick={() => {
                      onOpenChange(false);
                      onRerun();
                    }}
                  >
                    <RotateCw className="size-3.5" />
                  </Button>
                )}
                <DialogPrimitive.Close asChild>
                  <Button
                    type="button"
                    size="icon-xs"
                    variant="ghost"
                    aria-label={t("common.close")}
                    title={running ? t("tasks.aiTriage.runInBackground") : t("common.close")}
                  >
                    <X className="size-3.5" />
                  </Button>
                </DialogPrimitive.Close>
              </div>
            </header>

            <div className="task-ai-triage-sheet-body">
              {pendingRequest && (
                <div className="flex flex-col gap-2">
                  <Alert className="task-ai-triage-notice" data-tone="attention">
                    <AlertTriangle aria-hidden="true" />
                    <AlertDescription>
                      {t("tasks.aiTriage.pendingApprovalHint")}
                    </AlertDescription>
                  </Alert>
                  <RequestCard request={pendingRequest} />
                </div>
              )}

              {running ? (
                <div className="flex flex-col gap-3">
                  <div className="task-ai-triage-trace">
                    <div className="task-ai-triage-trace-head">
                      <span
                        className="task-ai-triage-dot"
                        data-tone="positive"
                        aria-hidden="true"
                      />
                      <span>{t("tasks.aiTriage.analyzingRepo")}</span>
                    </div>
                    {snapshot.steps && snapshot.steps.length > 0 && (
                      <ul className="task-ai-triage-trace-steps" role="list">
                        {snapshot.steps.map((step) => (
                          <li key={step.id} className="truncate">
                            <span aria-hidden="true">
                              {step.status === "completed" ? "✓ " : "⋯ "}
                            </span>
                            {step.title}
                          </li>
                        ))}
                      </ul>
                    )}
                  </div>
                  <div className="task-ai-triage-skel-card">
                    <Skeleton className="h-3.5 w-32" />
                    <Skeleton className="h-3 w-5/6" />
                    <Skeleton className="h-3 w-2/3" />
                    <Skeleton className="h-3 w-3/4" />
                  </div>
                  <div className="task-ai-triage-skel-card">
                    <Skeleton className="h-3.5 w-40" />
                    <Skeleton className="h-3 w-4/5" />
                    <Skeleton className="h-3 w-3/5" />
                  </div>
                </div>
              ) : isTerminalError && !(snapshot.items?.length) ? (
                <div className="flex flex-col gap-3">
                  <Alert className="task-ai-triage-notice" data-tone="danger">
                    <AlertTriangle aria-hidden="true" />
                    <AlertDescription>
                      {snapshot.error ||
                        t("tasks.aiTriage.runEndedStatus", {
                          status: snapshot.status,
                        })}
                    </AlertDescription>
                  </Alert>
                  {snapshot.rawMarkdown && (
                    <div className="task-ai-triage-markdown">
                      <MessageResponse text={snapshot.rawMarkdown} mode="static" />
                    </div>
                  )}
                </div>
              ) : snapshot.fallback || !(snapshot.items?.length) ? (
                <div className="flex flex-col gap-3">
                  <Alert className="task-ai-triage-notice" data-tone="attention">
                    <AlertTriangle aria-hidden="true" />
                    <AlertDescription>
                      {t("tasks.aiTriage.fallbackNotice")}
                    </AlertDescription>
                  </Alert>
                  {snapshot.rawMarkdown ? (
                    <div className="task-ai-triage-markdown">
                      <MessageResponse text={snapshot.rawMarkdown} mode="static" />
                    </div>
                  ) : (
                    <p className="text-xs text-muted-foreground">
                      {t("tasks.aiTriage.emptyOutput")}
                    </p>
                  )}
                </div>
              ) : (
                <>
                  {partialBanner ? (
                    <Alert className="task-ai-triage-notice" data-tone="danger">
                      <AlertTriangle aria-hidden="true" />
                      <AlertDescription>
                        {t("tasks.aiTriage.partialFailureNotice", partialBanner)}
                      </AlertDescription>
                    </Alert>
                  ) : (
                    <Alert className="task-ai-triage-notice">
                      <Info aria-hidden="true" />
                      <AlertDescription>
                        {t("tasks.aiTriage.safetyNotice")}
                      </AlertDescription>
                    </Alert>
                  )}

                  {GROUP_ORDER.map(({ id: groupId, dot }) => {
                    const list = itemsByGroup[groupId];
                    if (list.length === 0) return null;
                    const actionable = list.filter((item) => isItemActionable(item));
                    const checked = actionable.filter((item) =>
                      checkedIds.has(item.taskId),
                    );
                    const allChecked =
                      actionable.length > 0 && checked.length === actionable.length;
                    const someChecked =
                      checked.length > 0 && checked.length < actionable.length;
                    const collapsed = collapsedGroups.has(groupId);
                    const showCheckboxes = groupId !== "clarify";

                    return (
                      <section key={groupId} className="task-ai-triage-group">
                        <div
                          className="task-ai-triage-group-head"
                          data-collapsed={collapsed || undefined}
                        >
                          {showCheckboxes && (
                            <Checkbox
                              aria-label={t("tasks.selectGroupTasks", {
                                label: t("tasks.aiTriage.group." + groupId),
                              })}
                              disabled={actionable.length === 0 || busy}
                              checked={
                                allChecked
                                  ? true
                                  : someChecked
                                    ? "indeterminate"
                                    : false
                              }
                              onCheckedChange={() => toggleGroup(groupId)}
                            />
                          )}
                          <button
                            type="button"
                            className="task-ai-triage-group-toggle"
                            aria-expanded={!collapsed}
                            onClick={() => toggleCollapse(groupId)}
                          >
                            {collapsed ? (
                              <ChevronRight className="size-3.5 text-muted-foreground" aria-hidden="true" />
                            ) : (
                              <ChevronDown className="size-3.5 text-muted-foreground" aria-hidden="true" />
                            )}
                            <span
                              className="task-ai-triage-dot"
                              data-tone={dot}
                              aria-hidden="true"
                            />
                            <span>{t("tasks.aiTriage.group." + groupId)}</span>
                            <span className="task-ai-triage-group-count tabular-nums">
                              {actionable.length}/{list.length}
                            </span>
                          </button>

                          <div className="task-ai-triage-group-actions">
                            {groupId === "enqueue" && actionable.length > 0 && (
                              <Button
                                type="button"
                                size="xs"
                                disabled={checked.length === 0 || busy}
                                onClick={() => void handleBatchEnqueue("enqueue")}
                              >
                                <Check data-icon="inline-start" />
                                {t("tasks.aiTriage.enqueueSelected", {
                                  count: checked.length,
                                })}
                              </Button>
                            )}
                            {groupId === "review" && actionable.length > 0 && (
                              <Button
                                type="button"
                                size="xs"
                                variant="outline"
                                disabled={checked.length === 0 || busy}
                                onClick={() => void handleBatchEnqueue("review")}
                              >
                                {t("tasks.aiTriage.queueCount", {
                                  count: checked.length,
                                })}
                              </Button>
                            )}
                            {groupId === "defer" && actionable.length > 0 && (
                              <>
                                <TaskSnoozeMenu
                                  open={snoozeMenuOpen}
                                  onOpenChange={setSnoozeMenuOpen}
                                  nowMs={nowMs}
                                  disabled={checked.length === 0 || busy}
                                  align="end"
                                  side="bottom"
                                  onSnooze={(untilMs) =>
                                    void handleBatchSnooze(untilMs)
                                  }
                                >
                                  <Button
                                    type="button"
                                    size="xs"
                                    variant="outline"
                                    disabled={checked.length === 0 || busy}
                                  >
                                    <AlarmClock className="size-3.5" aria-hidden="true" />
                                    <span>{t("tasks.snooze.action")}</span>
                                  </Button>
                                </TaskSnoozeMenu>
                                <Button
                                  type="button"
                                  size="xs"
                                  variant="outline"
                                  disabled={checked.length === 0 || busy}
                                  onClick={requestBatchClose}
                                >
                                  <Archive className="size-3.5" aria-hidden="true" />
                                  <span>
                                    {t("tasks.aiTriage.closeCount", {
                                      count: checked.length,
                                    })}
                                  </span>
                                </Button>
                              </>
                            )}
                          </div>
                        </div>

                        {!collapsed && (
                          <ul className="task-ai-triage-items" role="list">
                            {list.map((item) => {
                              const task = tasksById.get(item.taskId);
                              const liveLabel =
                                appliedLabels[item.taskId] ??
                                liveTaskTerminalLabel(task, item.action, t);
                              const actionableRow = isItemActionable(item);
                              const errMsg = rowErrors[item.taskId];
                              const recAgentId = resolvedAgentId(item);
                              const recAgent = agentsById.get(recAgentId);
                              const title = task?.title ?? item.taskId;

                              return (
                                <li
                                  key={item.taskId}
                                  className="task-ai-triage-item"
                                  data-applied={(!actionableRow && !!liveLabel) || undefined}
                                >
                                  {showCheckboxes ? (
                                    <Checkbox
                                      className="mt-0.5"
                                      aria-label={t("tasks.selectTask", { title })}
                                      disabled={!actionableRow || busy}
                                      checked={
                                        actionableRow && checkedIds.has(item.taskId)
                                      }
                                      onCheckedChange={() => toggleOne(item.taskId)}
                                    />
                                  ) : (
                                    <MessageSquare
                                      className="mt-0.5 size-3.5 shrink-0 text-muted-foreground"
                                      aria-hidden="true"
                                    />
                                  )}

                                  <div className="min-w-0 flex-1">
                                    <div className="task-ai-triage-item-top">
                                      {task?.reference && (
                                        <span className="task-ai-triage-ref">
                                          {task.reference}
                                        </span>
                                      )}
                                      {task && onOpenTask ? (
                                        <button
                                          type="button"
                                          className="task-ai-triage-item-title truncate"
                                          title={title}
                                          onClick={() => onOpenTask(task)}
                                        >
                                          {title}
                                        </button>
                                      ) : (
                                        <span
                                          className="task-ai-triage-item-title truncate"
                                          title={title}
                                        >
                                          {title}
                                        </span>
                                      )}
                                      {item.duplicateOf && (
                                        <span className="task-ai-triage-chip">
                                          {t("tasks.aiTriage.duplicateTag", {
                                            ref: item.duplicateOf,
                                          })}
                                        </span>
                                      )}
                                      {errMsg && (
                                        <span
                                          className="task-ai-triage-chip"
                                          data-tone="danger"
                                          title={errMsg}
                                        >
                                          {errMsg}
                                        </span>
                                      )}
                                      {liveLabel && (
                                        <span
                                          className="task-ai-triage-chip"
                                          data-tone={
                                            appliedLabels[item.taskId]
                                              ? "positive"
                                              : undefined
                                          }
                                        >
                                          {liveLabel}
                                        </span>
                                      )}
                                    </div>
                                    {item.reason && (
                                      <p className="task-ai-triage-reason">
                                        {item.reason}
                                      </p>
                                    )}
                                    {item.verifyHint && (
                                      <p className="task-ai-triage-verify-hint">
                                        {t("tasks.aiTriage.verifyHint", {
                                          hint: item.verifyHint,
                                        })}
                                      </p>
                                    )}
                                    {item.questions && item.questions.length > 0 && (
                                      <ul className="task-ai-triage-questions">
                                        {item.questions.map((question, idx) => (
                                          <li key={idx}>{question}</li>
                                        ))}
                                      </ul>
                                    )}
                                  </div>

                                  <div className="task-ai-triage-item-right">
                                    {actionableRow &&
                                      (groupId === "enqueue" ||
                                        groupId === "review") &&
                                      activeAgents.length > 0 && (
                                        <Popover
                                          open={openAgentPickerId === item.taskId}
                                          onOpenChange={(next) =>
                                            setOpenAgentPickerId(
                                              next ? item.taskId : null,
                                            )
                                          }
                                        >
                                          <PopoverTrigger asChild>
                                            <button
                                              type="button"
                                              className="task-ai-triage-agent-pill"
                                              disabled={busy}
                                              aria-label={t(
                                                "tasks.aiTriage.changeRecommendedAgent",
                                              )}
                                              title={t(
                                                "tasks.aiTriage.changeRecommendedAgent",
                                              )}
                                            >
                                              {recAgent && (
                                                <AgentAvatar
                                                  agent={recAgent}
                                                  size="sm"
                                                />
                                              )}
                                              <span className="max-w-[92px] truncate">
                                                {recAgent?.name ??
                                                  t("tasks.unassigned")}
                                              </span>
                                              <ChevronDown
                                                className="size-3 opacity-60"
                                                aria-hidden="true"
                                              />
                                            </button>
                                          </PopoverTrigger>
                                          <PopoverContent
                                            align="end"
                                            side="bottom"
                                            className="task-quick-popover w-52 p-1"
                                          >
                                            {activeAgents.map((opt) => (
                                              <button
                                                key={opt.id}
                                                type="button"
                                                className="task-quick-option"
                                                data-selected={
                                                  opt.id === recAgentId ||
                                                  undefined
                                                }
                                                onClick={() => {
                                                  setAgentOverrides((prev) => ({
                                                    ...prev,
                                                    [item.taskId]: opt.id,
                                                  }));
                                                  setOpenAgentPickerId(null);
                                                }}
                                              >
                                                <AgentAvatar
                                                  agent={opt}
                                                  size="sm"
                                                />
                                                <span className="truncate">
                                                  {opt.name}
                                                </span>
                                                {opt.id === recAgentId && (
                                                  <Check
                                                    className="ml-auto size-3.5 shrink-0"
                                                    aria-hidden="true"
                                                  />
                                                )}
                                              </button>
                                            ))}
                                          </PopoverContent>
                                        </Popover>
                                      )}
                                    {actionableRow && groupId === "clarify" && (
                                      <Button
                                        type="button"
                                        size="xs"
                                        variant="outline"
                                        disabled={busy || !task}
                                        onClick={() => handleClarify(item)}
                                      >
                                        {t("tasks.aiTriage.discussAction")}
                                      </Button>
                                    )}
                                  </div>
                                </li>
                              );
                            })}
                          </ul>
                        )}
                      </section>
                    );
                  })}

                  {snapshot.unclassifiedIds &&
                    snapshot.unclassifiedIds.length > 0 && (
                      <section className="task-ai-triage-group">
                        <div
                          className="task-ai-triage-group-head"
                          data-collapsed={!unclassifiedOpen || undefined}
                        >
                          <button
                            type="button"
                            className="task-ai-triage-group-toggle"
                            aria-expanded={unclassifiedOpen}
                            onClick={() => setUnclassifiedOpen((prev) => !prev)}
                          >
                            {unclassifiedOpen ? (
                              <ChevronDown className="size-3.5 text-muted-foreground" aria-hidden="true" />
                            ) : (
                              <ChevronRight className="size-3.5 text-muted-foreground" aria-hidden="true" />
                            )}
                            <span>{t("tasks.aiTriage.unclassifiedTitle")}</span>
                            <span className="task-ai-triage-group-count tabular-nums">
                              {snapshot.unclassifiedIds.length}
                            </span>
                          </button>
                        </div>
                        {unclassifiedOpen && (
                          <ul className="task-ai-triage-items" role="list">
                            {snapshot.unclassifiedIds.map((id) => {
                              const task = tasksById.get(id);
                              return (
                                <li key={id} className="task-ai-triage-item">
                                  <span className="truncate text-xs text-muted-foreground">
                                    {task?.reference ? `${task.reference} · ` : ""}
                                    {task?.title ?? id}
                                  </span>
                                </li>
                              );
                            })}
                          </ul>
                        )}
                      </section>
                    )}
                </>
              )}
            </div>

            <footer className="task-ai-triage-sheet-foot">
              {running ? (
                <>
                  <span className="text-xs text-muted-foreground">
                    {t("tasks.aiTriage.runningFooterHint")}
                  </span>
                  <div className="ml-auto flex items-center gap-2">
                    <Button
                      type="button"
                      size="xs"
                      variant="outline"
                      onClick={() => onOpenChange(false)}
                    >
                      {t("tasks.aiTriage.runInBackground")}
                    </Button>
                  </div>
                </>
              ) : (
                <>
                  <Button
                    type="button"
                    size="xs"
                    variant="ghost"
                    disabled={busy}
                    onClick={() => void handleClear()}
                  >
                    {t("tasks.aiTriage.clearSnapshot")}
                  </Button>
                  {hasMoreCandidates && (
                    <Button
                      type="button"
                      size="xs"
                      variant="ghost"
                      disabled={busy}
                      onClick={() => {
                        onOpenChange(false);
                        onRerun();
                      }}
                    >
                      {t("tasks.aiTriage.triageNextBatch", {
                        remaining:
                          (snapshot.totalCandidates ?? 0) -
                          snapshot.taskIds.length,
                      })}
                    </Button>
                  )}
                  <div className="ml-auto flex items-center gap-2">
                    {snapshot.fallback || isTerminalError ? (
                      <>
                        <Button
                          type="button"
                          size="xs"
                          variant="outline"
                          onClick={openOriginalConversation}
                        >
                          {t("tasks.aiTriage.followUpInChat")}
                        </Button>
                        <Button
                          type="button"
                          size="xs"
                          onClick={() => {
                            onOpenChange(false);
                            onRerun();
                          }}
                        >
                          {t("tasks.aiTriage.rerun")}
                        </Button>
                      </>
                    ) : enqueueCheckedCount > 0 ? (
                      <Button
                        type="button"
                        size="xs"
                        disabled={busy}
                        onClick={() => void handleBatchEnqueue("enqueue")}
                      >
                        {t("tasks.aiTriage.confirmEnqueue", {
                          count: enqueueCheckedCount,
                        })}
                      </Button>
                    ) : (
                      <Button
                        type="button"
                        size="xs"
                        variant="outline"
                        onClick={() => onOpenChange(false)}
                      >
                        {t("tasks.aiTriage.done")}
                      </Button>
                    )}
                  </div>
                </>
              )}
            </footer>
          </DialogPrimitive.Content>
        </DialogPrimitive.Portal>
      </Dialog>

      <Dialog
        open={!!closeConfirmTargets}
        onOpenChange={(next) => {
          if (!next && !busy) setCloseConfirmTargets(null);
        }}
      >
        <DialogContent>
          <DialogHeader>
            <DialogTitle>
              {t("tasks.aiTriage.confirmCloseTitle", {
                count: closeConfirmTargets?.length ?? 0,
              })}
            </DialogTitle>
            <DialogDescription>
              {t("tasks.aiTriage.confirmCloseDesc", {
                count: closeConfirmTargets?.length ?? 0,
              })}
            </DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              disabled={busy}
              onClick={() => setCloseConfirmTargets(null)}
            >
              {t("common.cancel")}
            </Button>
            <Button
              type="button"
              variant="destructive"
              disabled={busy}
              onClick={() => {
                if (closeConfirmTargets) {
                  void executeBatchClose(closeConfirmTargets);
                }
              }}
            >
              {t("tasks.batchArchive")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  );
}
