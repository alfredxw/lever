import {
  useEffect,
  useMemo,
  useRef,
  useState,
  type MutableRefObject,
} from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import {
  AlarmClock,
  AlarmClockOff,
  AlertTriangle,
  ArrowUpRight,
  Ban,
  Bell,
  BellOff,
  CalendarClock,
  Check,
  ChevronDown,
  ChevronRight,
  ChevronUp,
  CircleDot,
  Copy,
  Flag,
  Folder,
  GitPullRequest,
  ListTodo,
  NotebookPen,
  RotateCcw,
  UserRound,
  X,
  Zap,
} from "lucide-react";
import { Dialog as DialogPrimitive } from "radix-ui";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { active, clientApi } from "@/api/client";
import { useHost } from "@/api/hostContext";
import type {
  Agent,
  Issue,
  IssueUpdate,
  Overview,
  Project,
  Request,
  TaskDeadlineInput,
  TaskExecution,
  TaskReminderSettings,
  WorkItemPriority,
} from "@/api/types.gen";
import { MessageResponse } from "@/components/ai-elements/message-response";
import { ErrorNotice, Loading } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Dialog, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@/components/ui/popover";
import { Textarea } from "@/components/ui/textarea";
import { AgentAvatar } from "@/features/agents/AgentAvatar";
import type { OpenRun } from "@/features/chat/DelegatedTasks";
import { RequestCard } from "@/features/chat/RequestCard";
import { HostBadge } from "@/features/nodes/HostScopeMenu";
import { TaskActivity } from "./TaskActivity";
import { TaskBoardActions, type TaskBoardActionKind } from "./TaskBoardActions";
import { TaskAssignee } from "./TaskAssignee";
import { TaskSnoozeMenu } from "./TaskSnoozeMenu";
import {
  formatSnoozeUntilLabel,
  isTaskSnoozeEnded,
  isTaskSnoozed,
} from "./taskTriageLogic";
import {
  defaultReminderSettings,
  formatDeadlineFull,
  formatDeadlineLabel,
  formatLocalDateISO,
  formatReminderOffset,
  issueLocalDeadline,
  localEndOfDayMs,
  resolveTaskDeadline,
  useClearTaskDeadline,
  useSaveTaskDeadline,
  useSnoozeTaskDeadline,
} from "./taskDeadlines";
import { TaskDeadlinePicker } from "./TaskDeadlinePicker";
import { TaskDetailActions } from "./TaskDetail";
import { TaskDispatchPanel } from "./TaskDispatchPanel";
import { TaskPriorityIcon, workItemPriorities } from "./TaskPriorityIcon";
import {
  TaskSafeDispatchButton,
  usePendingDispatch,
} from "./TaskSafeDispatch";
import { TaskSourceIcon } from "./TaskSourceIcon";
import {
  canHandOffTask,
  hasUnfinishedTaskRun,
  issueToTaskStatus,
  patchIssue,
  setTaskDoneState,
  type AgentQueueMetrics,
} from "./taskBoardModel";
import {
  markdownToNoteDoc,
  taskBlocks,
  taskImages,
  taskNoteSchema,
  taskStatus,
} from "./taskDocument";
import {
  changeTaskWorkflow,
  useTaskWorkflowUpdate,
  type TaskWorkflow,
} from "./taskWorkflow";
import { useTaskDispatch, type TaskTarget } from "./useTaskDispatch";
import { taskNoteQuery } from "./noteQueries";
import {
  noteDraftDocument,
  TaskNoteConflict,
  useTaskDrafts,
} from "./useTaskNote";

export function BoardTaskDetail({
  target,
  agents,
  execution,
  workflow,
  requests,
  agentMetrics,
  reminderSettings = defaultReminderSettings,
  nowMs = Date.now(),
  embedded = false,
  showHostBadge = false,
  snoozeOpen,
  onSnoozeOpenChange,
  assignTriggerRef,
  onTriageAction,
  onClose,
  onPrev,
  onNext,
  onLocate,
  onOpenChat,
  onOpenAutomation,
  onOpenRun,
  onOpenOrigin,
}: {
  target: TaskTarget;
  agents: Agent[];
  execution?: TaskExecution;
  workflow?: TaskWorkflow;
  requests?: Request[];
  agentMetrics?: Map<string, AgentQueueMetrics>;
  reminderSettings?: TaskReminderSettings;
  nowMs?: number;
  embedded?: boolean;
  showHostBadge?: boolean;
  snoozeOpen?: boolean;
  onSnoozeOpenChange?: (open: boolean) => void;
  assignTriggerRef?: MutableRefObject<(() => void) | null>;
  onTriageAction?: (
    action:
      | TaskBoardActionKind
      | "accept"
      | "complete"
      | "enqueue",
    meta?: { previousSnoozedUntil?: number; snoozedUntil?: number },
  ) => void;
  onClose?: () => void;
  onPrev?: () => void;
  onNext?: () => void;
  onLocate: (noteId: string, taskId: string) => void;
  onOpenChat: (execution: TaskExecution, title: string) => void;
  onOpenAutomation: (id: string) => void;
  onOpenRun: OpenRun;
  onOpenOrigin: (item: Issue) => void;
}) {
  const { t, i18n } = useTranslation();
  const { id, noteId, record } = target;
  const automationId =
    record === "automation" ? execution?.automationId : undefined;
  const closeButton = useRef<HTMLButtonElement>(null);
  const [assigning, setAssigning] = useState(false);
  const [followup, setFollowup] = useState("");
  const [priorityOpen, setPriorityOpen] = useState(false);
  const [projectOpen, setProjectOpen] = useState(false);
  const [assigneeOpen, setAssigneeOpen] = useState(false);
  const [projectDraft, setProjectDraft] = useState("");
  const [localNoteDraft, setLocalNoteDraft] = useState("");
  const [decisionMode, setDecisionMode] = useState<"cancel" | "duplicate" | null>(null);
  const [cancelReasonDraft, setCancelReasonDraft] = useState("");
  const [duplicateTargetId, setDuplicateTargetId] = useState("");
  const host = useHost();
  const queryClient = host.client;
  const overviewProjects =
    queryClient.getQueryData<Overview>(["overview"])?.projects ?? [];
  const cachedAllIssues = queryClient.getQueryData<Issue[]>(["issues"]) ?? [];
  const localNoteFocusedRef = useRef(false);
  const dispatch = useTaskDispatch();
  const pendingDispatch = usePendingDispatch();
  const activeAgents = useMemo(
    () => agents.filter((item) => !item.archived),
    [agents],
  );
  const automation =
    record === "automation" && execution
      ? { title: execution.title ?? "", done: execution.done }
      : undefined;
  const issueQuery = useQuery({
    queryKey: ["issues", id],
    queryFn: ({ client, signal }) =>
      clientApi<Issue>(client, "/tasks/issues/" + id, undefined, "GET", signal),
    initialData: () =>
      queryClient.getQueryData<Issue[]>(["issues"])?.find((item) => item.id === id),
    enabled: record !== "automation",
    retry: false,
  });
  const noteQuery = useQuery({
    ...taskNoteQuery(noteId ?? ""),
    enabled: record === "note" && !!noteId,
  });
  const drafts = useTaskDrafts();
  const draft = record === "note" && noteId ? drafts.get(noteId) : undefined;
  const note = record === "note" ? (draft?.note ?? noteQuery.data) : undefined;
  const written = useMemo(() => {
    if (!note) return;
    const doc = draft
      ? noteDraftDocument(draft)
      : taskNoteSchema.nodeFromJSON(markdownToNoteDoc(note.markdown ?? ""));
    return taskBlocks(doc).find((block) => block.id === id);
  }, [draft, note, id]);
  const issue = record !== "automation" ? issueQuery.data : undefined;
  const isExternal = issue?.sourceKind === "external" || record === "external";
  const isManualOrAgent =
    issue?.sourceKind === "manual" ||
    issue?.sourceKind === "agent" ||
    record === "workItem";
  const images = written && taskImages(written);
  const query =
    record === "automation"
      ? undefined
      : record === "note" && !issue
        ? noteQuery
        : issueQuery;
  const task =
    written ??
    (issue ? { id: issue.id, title: issue.title, done: issue.done } : undefined) ??
    automation;
  const resolvedExecution = issue?.execution ?? execution;
  const status = issue
    ? issueToTaskStatus(issue)
    : task && taskStatus(task, resolvedExecution, workflow, false);
  const agentId =
    resolvedExecution?.agentId ??
    written?.agentId ??
    (issue?.assigneeAgentId || undefined);
  const agent = agents.find(({ id }) => id === agentId);
  const project = note?.project || issue?.project || "";
  const canAssign =
    !!status && canHandOffTask({ record, status, execution: resolvedExecution });

  useEffect(() => {
    if (!localNoteFocusedRef.current) {
      setLocalNoteDraft(issue?.localNote ?? "");
    }
  }, [id, issue?.localNote]);

  const dispatchTarget = useMemo(
    () => ({
      ...target,
      title: task?.title ?? "",
      agentId,
      sourceId: issue?.sourceId || undefined,
      sourceName: issue?.sourceName || undefined,
      defaultAgentId: issue?.defaultAgentId || undefined,
      localNote: localNoteDraft || issue?.localNote || undefined,
      images,
    }),
    [
      target,
      task?.title,
      agentId,
      issue?.sourceId,
      issue?.sourceName,
      issue?.defaultAgentId,
      issue?.localNote,
      localNoteDraft,
      images,
    ],
  );

  useEffect(() => {
    if (!assignTriggerRef) return;
    assignTriggerRef.current = canAssign
      ? () => {
          if (pendingDispatch) {
            pendingDispatch.smartDispatch(dispatchTarget);
          } else {
            setAssigning(true);
          }
        }
      : null;
    return () => {
      assignTriggerRef.current = null;
    };
  }, [assignTriggerRef, canAssign, pendingDispatch, dispatchTarget]);

  const snoozedUntil =
    issue?.snoozedUntil || workflow?.snoozedUntil || undefined;
  const activeSnooze = !!status && isTaskSnoozed({ status, snoozedUntil }, nowMs);
  const snoozeEnded = !!status && isTaskSnoozeEnded({ status, snoozedUntil }, nowMs);
  const hostReadOnly = host.isRemote && Boolean(host.node?.readOnlyFs);
  const canMutateCompletion =
    !hostReadOnly || (record !== "note" && record !== "automation");
  const canReopenTask =
    canMutateCompletion ||
    (record === "note" &&
      !task?.done &&
      (status === "closed" || status === "cancelled"));
  const canEditIssue =
    record !== "automation" && !!issue && !execution;
  const canEditProject =
    record !== "automation" && !!issue && issue.sourceKind !== "note";
  const canHaveDeadline = record !== "automation";
  const canEditDeadline =
    canHaveDeadline &&
    status !== "done" &&
    status !== "cancelled" &&
    status !== "closed";
  const duplicateCandidates = useMemo(() => {
    if (!issue) return [];
    const sameProject: Issue[] = [];
    const others: Issue[] = [];
    for (const candidate of cachedAllIssues) {
      if (
        candidate.id === issue.id ||
        candidate.archived ||
        candidate.status === "cancelled"
      ) {
        continue;
      }
      if (
        issue.project &&
        candidate.project &&
        candidate.project.toLowerCase() === issue.project.toLowerCase()
      ) {
        sameProject.push(candidate);
      } else {
        others.push(candidate);
      }
    }
    return [...sameProject, ...others].slice(0, 12);
  }, [cachedAllIssues, issue]);
  const duplicateTargetIssue = issue?.duplicateOfIssueId
    ? cachedAllIssues.find((item) => item.id === issue.duplicateOfIssueId)
    : undefined;
  const effectiveDeadline = useMemo(
    () =>
      canHaveDeadline
        ? resolveTaskDeadline({
            local: issueLocalDeadline(issue),
            externalDueAt: isExternal ? issue?.dueAt : undefined,
            externalDueDate: isExternal ? issue?.dueDate : undefined,
            done: status === "done",
            closed: status === "closed",
            settings: reminderSettings,
            nowMs: Date.now(),
          })
        : undefined,
    [
      canHaveDeadline,
      issue,
      isExternal,
      status,
      reminderSettings,
    ],
  );
  const saveDeadline = useSaveTaskDeadline();
  const clearDeadline = useClearTaskDeadline();
  const snoozeDeadline = useSnoozeTaskDeadline();

  function handleDeadlineChange(next: TaskDeadlineInput | null) {
    if (next === null) {
      clearDeadline.mutate(id, {
        onError: (err) => toast.error(err.message),
      });
    } else {
      saveDeadline.mutate(
        { taskId: id, input: next },
        { onError: (err) => toast.error(err.message) },
      );
    }
  }

  function postponeToTomorrow() {
    const tomorrow = new Date();
    tomorrow.setDate(tomorrow.getDate() + 1);
    const keepReminders = effectiveDeadline?.remindOffsets;
    handleDeadlineChange({
      dueAt: localEndOfDayMs(tomorrow),
      dueDate: formatLocalDateISO(tomorrow),
      remindOffsets: keepReminders ?? reminderSettings.defaultRemindOffsets,
    });
  }
  const KindIcon = issue?.externalKind === "pr" ? GitPullRequest : CircleDot;
  const source =
    isExternal && issue
      ? issue.sourceName ||
        t("tasks.source." + issue.source, { defaultValue: issue.source })
      : "";
  const sourceLabel = t("tasks.openSource", { source });

  const pendingRequests = useMemo(() => {
    if (!execution?.runId || !requests?.length) return [];
    return requests.filter(
      (req) => req.status === "pending" && req.runId === execution.runId,
    );
  }, [requests, execution?.runId]);

  useEffect(() => {
    if (!onPrev && !onNext) return;
    function onKeyDown(event: KeyboardEvent) {
      if (event.metaKey || event.ctrlKey || event.altKey || event.shiftKey)
        return;
      const el = event.target as HTMLElement | null;
      if (
        el &&
        (el.tagName === "INPUT" ||
          el.tagName === "TEXTAREA" ||
          el.isContentEditable)
      ) {
        return;
      }
      if (event.key === "j" && onNext) {
        event.preventDefault();
        onNext();
      } else if (event.key === "k" && onPrev) {
        event.preventDefault();
        onPrev();
      }
    }
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [onPrev, onNext]);

  const update = useMutation({
    mutationFn: (done: boolean) =>
      setTaskDoneState(target, done, t("tasks.sourceRemoved"), queryClient),
  });

  const updateIssueMutation = useMutation({
    mutationFn: (patch: IssueUpdate) => patchIssue(id, patch, queryClient),
    onError: (err) => toast.error(err.message),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["issues", id] });
    },
  });

  function saveLocalNoteIfChanged() {
    if (!issue) return;
    const current = issue.localNote ?? "";
    if (localNoteDraft === current) return;
    updateIssueMutation.mutate({ localNote: localNoteDraft });
  }

  const sendFollowup = useMutation({
    mutationFn: async (text: string) => {
      if (!execution) return;
      await host.api("/messages", {
        commandId: crypto.randomUUID(),
        chatId: execution.chatId,
        sessionId: execution.topic ? execution.sessionId : undefined,
        text,
        operation: execution.topic ? "reply" : "main",
        delivery:
          active(execution.status) || execution.status === "queued"
            ? "queue"
            : undefined,
      });
    },
    onSuccess: () => {
      setFollowup("");
      toast.success(t("tasks.followupSent"));
      void queryClient.invalidateQueries({ queryKey: ["issues"] });
      if (execution?.sessionId) {
        void queryClient.invalidateQueries({
          queryKey: ["session", execution.sessionId],
        });
      }
    },
    onError: (err) => toast.error(err.message),
  });

  const retryRun = useMutation({
    mutationFn: async () => {
      if (!execution?.runId) return;
      await host.api(`/runs/${execution.runId}/retry`, {
        commandId: crypto.randomUUID(),
      });
    },
    onSuccess: () => {
      toast.success(t("tasks.retriedRun"));
      void queryClient.invalidateQueries({ queryKey: ["issues"] });
      void queryClient.invalidateQueries({ queryKey: ["overview"] });
      if (execution?.sessionId) {
        void queryClient.invalidateQueries({
          queryKey: ["session", execution.sessionId],
        });
      }
    },
    onError: (err) => toast.error(err.message),
  });

  const workflowUpdate = useTaskWorkflowUpdate(target);
  const error =
    workflowUpdate.error ?? update.error ?? draft?.error ?? query?.error;
  const conflict = error instanceof TaskNoteConflict;
  const actionsDisabled =
    update.isPending ||
    workflowUpdate.isPending ||
    assigning ||
    conflict ||
    !!draft?.error;
  const retry =
    update.isError && !conflict
      ? () => update.mutate(update.variables!)
      : query?.error && !conflict && !draft?.error
        ? () => void query.refetch()
        : undefined;

  const assignedExecution = !workflow?.closed && workflow?.disposition !== "todo" && !execution?.automationId;
  const canRetryExecution =
    !!execution &&
    assignedExecution &&
    (execution.status === "failed" || execution.status === "interrupted");
  const canFollowup =
    !!execution &&
    assignedExecution &&
    !execution.done &&
    pendingRequests.length === 0;

  async function acceptAndEnqueue() {
    if (!canAssign) return;
    if (pendingDispatch) {
      pendingDispatch.smartDispatch(dispatchTarget);
      onTriageAction?.("enqueue");
      return;
    }
    const preferredAgentId = issue?.assigneeAgentId || issue?.defaultAgentId;
    const directAgent =
      (preferredAgentId
        ? activeAgents.find((a) => a.id === preferredAgentId)
        : undefined) ??
      (activeAgents.length === 1 ? activeAgents[0] : undefined);
    if (!directAgent) {
      setAssigning(true);
      return;
    }
    try {
      await dispatch({ id, record, noteId }, { agentId: directAgent.id });
      toast.success(t("tasks.enqueuedTo", { name: directAgent.name }));
      onTriageAction?.("enqueue");
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err));
    }
  }

  const inner = (
    <>
      {!embedded && !task && (
        <DialogTitle className="sr-only">{t("tasks.detail")}</DialogTitle>
      )}
      <header className="task-board-detail-header">
        {noteId && note && (
          <Button
            variant="ghost"
            size="sm"
            className="min-w-0 shrink justify-start"
            title={t("tasks.locate")}
            aria-label={t("tasks.locate")}
            onClick={() => onLocate(noteId, id)}
          >
            <NotebookPen data-icon="inline-start" />
            <span className="truncate">
              {note.title.trim() || t("tasks.note")}
            </span>
          </Button>
        )}
        {isExternal && issue && (
          <span className="task-board-card-context">
            <TaskSourceIcon
              pluginId={issue.pluginId}
              contributionId={issue.contributionId}
              source={issue.source}
              size={14}
              className="shrink-0"
            />
            {(issue.project || issue.sourceName) && (
              <>
                <span
                  className="truncate"
                  title={issue.project || issue.sourceName}
                >
                  {issue.project || issue.sourceName}
                </span>
                {issue.externalRef && (
                  <ChevronRight
                    className="size-3.5 shrink-0"
                    aria-hidden="true"
                  />
                )}
              </>
            )}
            {issue.externalRef && (
              <span className="task-board-detail-reference">
                <KindIcon className="size-3.5 shrink-0" aria-hidden="true" />
                {issue.externalRef}
              </span>
            )}
          </span>
        )}
        {automationId && (
          <Button
            variant="ghost"
            size="sm"
            onClick={() => onOpenAutomation(automationId)}
          >
            <Zap data-icon="inline-start" />
            {t("automations.openPlan")}
          </Button>
        )}
        {isManualOrAgent && issue && (
          <span className="task-board-card-context">
            {issue.createdByAgentId ? (
              <UserRound className="size-3.5 shrink-0" aria-hidden="true" />
            ) : (
              <ListTodo className="size-3.5 shrink-0" aria-hidden="true" />
            )}
            {t(
              issue.createdByAgentId
                ? "tasks.source.agent"
                : "tasks.source.workItem",
            )}
          </span>
        )}
        {showHostBadge && <HostBadge host={host} />}
        <div className="ml-auto flex shrink-0 items-center gap-1 empty:hidden">
          {(onPrev || onNext) && (
            <>
              <Button
                variant="ghost"
                size="icon-sm"
                disabled={!onPrev}
                aria-label={t("tasks.prevTask")}
                title={t("tasks.prevTask")}
                onClick={onPrev}
              >
                <ChevronUp />
              </Button>
              <Button
                variant="ghost"
                size="icon-sm"
                disabled={!onNext}
                aria-label={t("tasks.nextTask")}
                title={t("tasks.nextTask")}
                onClick={onNext}
              >
                <ChevronDown />
              </Button>
            </>
          )}
          {issue?.origin && issue.createdByAgentId && (
            <Button
              variant="ghost"
              size="icon-sm"
              aria-label={t("tasks.openOrigin")}
              title={t("tasks.openOrigin")}
              onClick={() => onOpenOrigin(issue)}
            >
              <ArrowUpRight />
            </Button>
          )}
          {issue?.externalUrl && (
            <Button variant="ghost" size="icon-sm" asChild>
              <a
                href={issue.externalUrl}
                target="_blank"
                rel="noopener noreferrer"
                aria-label={sourceLabel}
                title={sourceLabel}
              >
                <ArrowUpRight />
              </a>
            </Button>
          )}
          {!embedded && onClose && (
            <Button
              ref={closeButton}
              variant="ghost"
              size="icon-sm"
              aria-label={t("tasks.closeDetail")}
              onClick={onClose}
            >
              <X />
            </Button>
          )}
        </div>
      </header>
      <div className="task-board-detail-scroll">
        {query?.isPending && !task ? (
          <Loading />
        ) : !task || !status ? (
          <ErrorNotice
            error={query?.error ?? t("tasks.sourceRemoved")}
            retry={query?.error ? () => void query.refetch() : undefined}
          />
        ) : (
          <div className="task-board-detail-content">
            {embedded ? (
              <h2 className="task-board-detail-title">
                {task.title || t("tasks.untitled")}
              </h2>
            ) : (
              <DialogTitle className="task-board-detail-title">
                {task.title || t("tasks.untitled")}
              </DialogTitle>
            )}
            {status === "cancelled" && issue && (
              <div className="task-detail-decision-banner">
                <div className="task-detail-decision-copy">
                  <span className="task-detail-decision-badge">
                    {issue.resolution === "duplicate" || issue.duplicateOfIssueId ? (
                      <>
                        <Copy className="size-3" aria-hidden="true" />
                        <span>{t("tasks.decision.duplicateBadge")}</span>
                      </>
                    ) : (
                      <>
                        <Ban className="size-3" aria-hidden="true" />
                        <span>{t("tasks.status.cancelled")}</span>
                      </>
                    )}
                  </span>
                  {duplicateTargetIssue && (
                    <span className="text-xs text-muted-foreground">
                      {t("tasks.decision.duplicateOf", {
                        title:
                          duplicateTargetIssue.externalRef ||
                          duplicateTargetIssue.title,
                      })}
                    </span>
                  )}
                  {issue.decisionReason && (
                    <p className="text-xs text-foreground">
                      {issue.decisionReason}
                    </p>
                  )}
                </div>
                <Button
                  type="button"
                  size="xs"
                  variant="outline"
                  disabled={actionsDisabled}
                  onClick={() =>
                    workflowUpdate.mutate("reopen", {
                      onSuccess: () => onTriageAction?.("reopen"),
                    })
                  }
                >
                  <RotateCcw data-icon="inline-start" />
                  {t("tasks.decision.reopen")}
                </Button>
              </div>
            )}
            <div className="task-detail-props-grid">
              <div className="task-detail-prop-cell">
                <span className="task-detail-prop-label">
                  {t("tasks.filterStatus")}
                </span>
                <div className="task-detail-prop-value">
                  <span className="task-status-chip" data-status={status}>
                    <span
                      className="task-dot"
                      data-status={status}
                      aria-hidden="true"
                    />
                    {t("tasks.status." + status)}
                  </span>
                </div>
              </div>

              <div className="task-detail-prop-cell">
                <span className="task-detail-prop-label">
                  {t("tasks.assignee")}
                </span>
                <div className="task-detail-prop-value">
                  {canEditIssue ? (
                    <Popover open={assigneeOpen} onOpenChange={setAssigneeOpen}>
                      <PopoverTrigger asChild>
                        <Button
                          type="button"
                          variant="ghost"
                          size="xs"
                          className="task-detail-prop-trigger"
                          aria-label={t("tasks.assignee")}
                        >
                          <TaskAssignee agent={agent} assigned={!!agentId} />
                        </Button>
                      </PopoverTrigger>
                      <PopoverContent
                        align="start"
                        className="task-quick-popover w-52 p-1"
                      >
                        <button
                          type="button"
                          className="task-quick-option"
                          data-selected={!issue.assigneeAgentId || undefined}
                          onClick={() => {
                            updateIssueMutation.mutate({ assigneeAgentId: "" });
                            setAssigneeOpen(false);
                          }}
                        >
                          <UserRound className="size-3.5 text-muted-foreground" />
                          <span className="truncate">
                            {t("tasks.unassigned")}
                          </span>
                          {!issue.assigneeAgentId && (
                            <Check className="ml-auto size-3.5" />
                          )}
                        </button>
                        {activeAgents.map((item) => (
                          <button
                            key={item.id}
                            type="button"
                            className="task-quick-option"
                            data-selected={
                              issue.assigneeAgentId === item.id || undefined
                            }
                            onClick={() => {
                              updateIssueMutation.mutate({
                                assigneeAgentId: item.id,
                              });
                              setAssigneeOpen(false);
                            }}
                          >
                            <AgentAvatar agent={item} size="sm" />
                            <span className="truncate">{item.name}</span>
                            {issue.assigneeAgentId === item.id && (
                              <Check className="ml-auto size-3.5" />
                            )}
                          </button>
                        ))}
                      </PopoverContent>
                    </Popover>
                  ) : (
                    <TaskAssignee agent={agent} assigned={!!agentId} />
                  )}
                </div>
              </div>

              {(canEditIssue || issue?.priority) && (
                <div className="task-detail-prop-cell">
                  <span className="task-detail-prop-label">
                    {t("tasks.priority")}
                  </span>
                  <div className="task-detail-prop-value">
                    {canEditIssue ? (
                      <Popover
                        open={priorityOpen}
                        onOpenChange={setPriorityOpen}
                      >
                        <PopoverTrigger asChild>
                          <Button
                            type="button"
                            variant="ghost"
                            size="xs"
                            className="task-detail-prop-trigger"
                            aria-label={t("tasks.priority")}
                          >
                            {issue.priority ? (
                              <TaskPriorityIcon priority={issue.priority} />
                            ) : (
                              <Flag className="size-3.5 text-muted-foreground" />
                            )}
                            <span>
                              {issue.priority
                                ? t("tasks.priority." + issue.priority)
                                : t("tasks.priority.none")}
                            </span>
                          </Button>
                        </PopoverTrigger>
                        <PopoverContent
                          align="start"
                          className="task-quick-popover w-40 p-1"
                        >
                          <button
                            type="button"
                            className="task-quick-option"
                            data-selected={!issue.priority || undefined}
                            onClick={() => {
                              updateIssueMutation.mutate({
                                priority: "" as WorkItemPriority,
                              });
                              setPriorityOpen(false);
                            }}
                          >
                            <span className="size-3.5" />
                            <span>{t("tasks.priority.none")}</span>
                            {!issue.priority && (
                              <Check className="ml-auto size-3.5" />
                            )}
                          </button>
                          {workItemPriorities.map((value) => (
                            <button
                              key={value}
                              type="button"
                              className="task-quick-option"
                              data-selected={
                                issue.priority === value || undefined
                              }
                              onClick={() => {
                                updateIssueMutation.mutate({ priority: value });
                                setPriorityOpen(false);
                              }}
                            >
                              <TaskPriorityIcon priority={value} />
                              <span>{t("tasks.priority." + value)}</span>
                              {issue.priority === value && (
                                <Check className="ml-auto size-3.5" />
                              )}
                            </button>
                          ))}
                        </PopoverContent>
                      </Popover>
                    ) : (
                      <span className="inline-flex items-center gap-1.5">
                        <TaskPriorityIcon priority={issue?.priority} />
                        <span>{t("tasks.priority." + issue?.priority)}</span>
                      </span>
                    )}
                  </div>
                </div>
              )}

              {(canEditProject || project) && (
                <div className="task-detail-prop-cell">
                  <span className="task-detail-prop-label">
                    {t("tasks.project")}
                  </span>
                  <div className="task-detail-prop-value">
                    {canEditProject && issue ? (
                      <Popover
                        open={projectOpen}
                        onOpenChange={(open) => {
                          setProjectOpen(open);
                          if (open) setProjectDraft(issue.project ?? "");
                        }}
                      >
                        <PopoverTrigger asChild>
                          <Button
                            type="button"
                            variant="ghost"
                            size="xs"
                            className="task-detail-prop-trigger"
                            aria-label={t("tasks.project")}
                          >
                            <Folder className="size-3.5 text-muted-foreground" />
                            <span className="max-w-36 truncate">
                              {project || t("tasks.noProject")}
                            </span>
                          </Button>
                        </PopoverTrigger>
                        <PopoverContent
                          align="start"
                          className="task-quick-popover w-56 p-1.5"
                        >
                          {overviewProjects.length > 0 && (
                            <div className="mb-1.5 grid gap-0.5 border-b border-border/60 pb-1.5">
                              <button
                                type="button"
                                className="task-quick-option"
                                data-selected={!issue.project || undefined}
                                onClick={() => {
                                  updateIssueMutation.mutate({ project: "" });
                                  setProjectOpen(false);
                                }}
                              >
                                <span className="truncate text-muted-foreground">
                                  {t("tasks.noProject")}
                                </span>
                                {!issue.project && (
                                  <Check className="ml-auto size-3.5" />
                                )}
                              </button>
                              {overviewProjects.map((proj: Project) => (
                                <button
                                  key={proj.id}
                                  type="button"
                                  className="task-quick-option"
                                  data-selected={
                                    issue.project === proj.name || undefined
                                  }
                                  onClick={() => {
                                    updateIssueMutation.mutate({
                                      project: proj.name,
                                    });
                                    setProjectOpen(false);
                                  }}
                                >
                                  <Folder className="size-3.5 text-muted-foreground" />
                                  <span className="truncate">{proj.name}</span>
                                  {issue.project === proj.name && (
                                    <Check className="ml-auto size-3.5" />
                                  )}
                                </button>
                              ))}
                            </div>
                          )}
                          <form
                            className="flex items-center gap-1"
                            onSubmit={(event) => {
                              event.preventDefault();
                              updateIssueMutation.mutate({
                                project: projectDraft.trim(),
                              });
                              setProjectOpen(false);
                            }}
                          >
                            <Input
                              type="text"
                              className="h-7 text-xs"
                              placeholder={t("tasks.projectName")}
                              value={projectDraft}
                              onChange={(event) =>
                                setProjectDraft(event.target.value)
                              }
                            />
                            <Button type="submit" size="xs" variant="outline">
                              {t("common.save")}
                            </Button>
                          </form>
                        </PopoverContent>
                      </Popover>
                    ) : (
                      <span
                        className="inline-flex min-w-0 items-center gap-1.5"
                        title={project}
                      >
                        <Folder
                          className="size-3.5 shrink-0 text-muted-foreground"
                          aria-hidden="true"
                        />
                        <span className="truncate">{project}</span>
                      </span>
                    )}
                  </div>
                </div>
              )}

              {(canEditDeadline || effectiveDeadline) && (
                <div className="task-detail-prop-cell">
                  <span className="task-detail-prop-label">
                    {t("tasks.deadline.label")}
                  </span>
                  <div className="task-detail-prop-value">
                    {canEditDeadline ? (
                      <TaskDeadlinePicker
                        value={
                          effectiveDeadline
                            ? {
                                dueAt: effectiveDeadline.dueAt,
                                dueDate: effectiveDeadline.dueDate,
                                remindOffsets: effectiveDeadline.remindOffsets,
                              }
                            : undefined
                        }
                        defaultRemindOffsets={
                          reminderSettings.defaultRemindOffsets
                        }
                        allDayReminderTime={reminderSettings.allDayReminderTime}
                        allowClear={!!effectiveDeadline?.hasLocalOverride}
                        clearLabel={
                          isExternal && issue?.dueAt
                            ? t("tasks.deadline.resetToSource")
                            : t("tasks.deadline.clear")
                        }
                        align="start"
                        onChange={handleDeadlineChange}
                      >
                        <Button
                          type="button"
                          variant="ghost"
                          size="xs"
                          className="task-detail-prop-trigger task-detail-deadline-trigger tabular-nums"
                          data-urgency={effectiveDeadline?.urgency}
                          aria-label={t("tasks.deadline.label")}
                        >
                          {effectiveDeadline?.urgency === "overdue" ? (
                            <AlertTriangle
                              className="size-3.5 shrink-0"
                              aria-hidden="true"
                            />
                          ) : (
                            <CalendarClock
                              className="size-3.5 shrink-0 text-muted-foreground"
                              aria-hidden="true"
                            />
                          )}
                          <span className="truncate">
                            {effectiveDeadline
                              ? formatDeadlineFull(
                                  effectiveDeadline,
                                  t,
                                  i18n.language,
                                )
                              : t("tasks.deadline.setDeadline")}
                          </span>
                        </Button>
                      </TaskDeadlinePicker>
                    ) : effectiveDeadline ? (
                      <span
                        className="inline-flex min-w-0 items-center gap-1.5 text-muted-foreground tabular-nums"
                        title={formatDeadlineFull(
                          effectiveDeadline,
                          t,
                          i18n.language,
                        )}
                      >
                        <CalendarClock
                          className="size-3.5 shrink-0"
                          aria-hidden="true"
                        />
                        <span className="truncate">
                          {formatDeadlineFull(
                            effectiveDeadline,
                            t,
                            i18n.language,
                          )}
                        </span>
                      </span>
                    ) : null}
                  </div>
                </div>
              )}

              {effectiveDeadline && (
                <div className="task-detail-prop-cell">
                  <span className="task-detail-prop-label">
                    {t("tasks.reminder.label")}
                  </span>
                  <div className="task-detail-prop-value">
                    {canEditDeadline ? (
                      <TaskDeadlinePicker
                        value={{
                          dueAt: effectiveDeadline.dueAt,
                          dueDate: effectiveDeadline.dueDate,
                          remindOffsets: effectiveDeadline.remindOffsets,
                        }}
                        defaultRemindOffsets={
                          reminderSettings.defaultRemindOffsets
                        }
                        allDayReminderTime={reminderSettings.allDayReminderTime}
                        allowClear={!!effectiveDeadline.hasLocalOverride}
                        clearLabel={
                          isExternal && issue?.dueAt
                            ? t("tasks.deadline.resetToSource")
                            : t("tasks.deadline.clear")
                        }
                        align="start"
                        onChange={handleDeadlineChange}
                      >
                        <Button
                          type="button"
                          variant="ghost"
                          size="xs"
                          className="task-detail-prop-trigger tabular-nums"
                          aria-label={t("tasks.reminder.label")}
                        >
                          {effectiveDeadline.remindOffsets.length > 0 ? (
                            <Bell
                              className="size-3.5 shrink-0 text-muted-foreground"
                              aria-hidden="true"
                            />
                          ) : (
                            <BellOff
                              className="size-3.5 shrink-0 text-muted-foreground"
                              aria-hidden="true"
                            />
                          )}
                          <span className="truncate">
                            {effectiveDeadline.remindOffsets.length > 0
                              ? effectiveDeadline.remindOffsets
                                  .map((m) =>
                                    formatReminderOffset(
                                      m,
                                      effectiveDeadline.isAllDay,
                                      reminderSettings.allDayReminderTime,
                                      t,
                                    ),
                                  )
                                  .join(" · ")
                              : t("tasks.reminder.none")}
                          </span>
                        </Button>
                      </TaskDeadlinePicker>
                    ) : (
                      <span className="inline-flex min-w-0 items-center gap-1.5 text-muted-foreground tabular-nums">
                        {effectiveDeadline.remindOffsets.length > 0 ? (
                          <Bell
                            className="size-3.5 shrink-0"
                            aria-hidden="true"
                          />
                        ) : (
                          <BellOff
                            className="size-3.5 shrink-0"
                            aria-hidden="true"
                          />
                        )}
                        <span className="truncate">
                          {effectiveDeadline.remindOffsets.length > 0
                            ? effectiveDeadline.remindOffsets
                                .map((m) =>
                                  formatReminderOffset(
                                    m,
                                    effectiveDeadline.isAllDay,
                                    reminderSettings.allDayReminderTime,
                                    t,
                                  ),
                                )
                                .join(" · ")
                            : t("tasks.reminder.none")}
                        </span>
                      </span>
                    )}
                  </div>
                </div>
              )}

              {isExternal && issue && (
                <>
                  {issue.externalKind && (
                    <div className="task-detail-prop-cell">
                      <span className="task-detail-prop-label">
                        {t("tasks.filterKind")}
                      </span>
                      <div className="task-detail-prop-value">
                        <KindIcon
                          className="size-3.5 shrink-0 text-muted-foreground"
                          aria-hidden="true"
                        />
                        <span>
                          {t("tasks.kind." + issue.externalKind, {
                            defaultValue: issue.externalKind,
                          })}
                        </span>
                      </div>
                    </div>
                  )}
                  {issue.externalState && (
                    <div className="task-detail-prop-cell">
                      <span className="task-detail-prop-label">
                        {t("tasks.filterRemote")}
                      </span>
                      <div className="task-detail-prop-value">
                        <span>{t("tasks.remote." + issue.externalState)}</span>
                      </div>
                    </div>
                  )}
                  {issue.meta && issue.meta.length > 0 && (
                    <div className="task-detail-prop-cell task-detail-prop-cell-wide">
                      <span className="task-detail-prop-label">
                        {t("tasks.column.details")}
                      </span>
                      <div className="task-detail-meta-list">
                        {issue.meta.map((item, index) => (
                          <span
                            key={`${item}-${index}`}
                            className="task-list-detail-chip"
                            title={item}
                          >
                            {item}
                          </span>
                        ))}
                      </div>
                    </div>
                  )}
                </>
              )}
            </div>
            {activeSnooze && snoozedUntil && (
              <div className="task-detail-snooze-banner" data-state="active">
                <span className="task-detail-deadline-banner-text tabular-nums">
                  <AlarmClock className="size-3.5 shrink-0" aria-hidden="true" />
                  <span className="truncate">
                    {t("tasks.snooze.untilBanner", {
                      time: formatSnoozeUntilLabel(
                        snoozedUntil,
                        nowMs,
                        {
                          today: t("tasks.deadline.today"),
                          tomorrow: t("tasks.deadline.tomorrow"),
                        },
                        i18n.language,
                      ),
                    })}
                  </span>
                </span>
                <div className="task-detail-deadline-banner-actions">
                  <Button
                    type="button"
                    size="xs"
                    variant="outline"
                    disabled={actionsDisabled}
                    onClick={() => {
                      const prev = snoozedUntil;
                      workflowUpdate.mutate("unsnooze", {
                        onSuccess: () => {
                          if (prev && prev > Date.now()) {
                            toast(t("tasks.toast.unsnoozedOne"), {
                              duration: 10_000,
                              action: {
                                label: t("tasks.undo"),
                                onClick: () => {
                                  void changeTaskWorkflow(
                                    target,
                                    "snooze",
                                    { snoozedUntil: prev },
                                    queryClient,
                                  ).catch((err: Error) =>
                                    toast.error(err.message),
                                  );
                                },
                              },
                            });
                          }
                          onTriageAction?.("unsnooze", {
                            previousSnoozedUntil: prev,
                          });
                        },
                        onError: (err) => toast.error(err.message),
                      });
                    }}
                  >
                    <AlarmClockOff data-icon="inline-start" />
                    {t("tasks.snooze.wakeNow")}
                  </Button>
                </div>
              </div>
            )}
            {snoozeEnded && (
              <div className="task-detail-snooze-banner" data-state="ended">
                <span className="task-detail-deadline-banner-text">
                  <AlarmClock className="size-3.5 shrink-0" aria-hidden="true" />
                  <span className="truncate">{t("tasks.snooze.endedBanner")}</span>
                </span>
                <div className="task-detail-deadline-banner-actions">
                  <Button
                    type="button"
                    size="xs"
                    variant="outline"
                    disabled={actionsDisabled}
                    onClick={() => {
                      workflowUpdate.mutate("unsnooze", {
                        onSuccess: () => {
                          onTriageAction?.("unsnooze");
                        },
                        onError: (err) => toast.error(err.message),
                      });
                    }}
                  >
                    <Check data-icon="inline-start" />
                    {t("tasks.snooze.acknowledge")}
                  </Button>
                  <TaskSnoozeMenu
                    nowMs={nowMs}
                    disabled={actionsDisabled}
                    align="end"
                    side="bottom"
                    onSnooze={(untilMs) => {
                      workflowUpdate.mutate(
                        { action: "snooze", snoozedUntil: untilMs },
                        {
                          onSuccess: () => {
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
                              t("tasks.toast.snoozedOne", { time: untilLabel }),
                              {
                                duration: 10_000,
                                action: {
                                  label: t("tasks.undo"),
                                  onClick: () => {
                                    void changeTaskWorkflow(
                                      target,
                                      "unsnooze",
                                      undefined,
                                      queryClient,
                                    ).catch((err: Error) =>
                                      toast.error(err.message),
                                    );
                                  },
                                },
                              },
                            );
                            onTriageAction?.("snooze", {
                              snoozedUntil: untilMs,
                            });
                          },
                          onError: (err) => toast.error(err.message),
                        },
                      );
                    }}
                  >
                    <Button
                      type="button"
                      size="xs"
                      variant="outline"
                      disabled={actionsDisabled}
                    >
                      {t("tasks.snooze.again")}
                    </Button>
                  </TaskSnoozeMenu>
                </div>
              </div>
            )}
            {canEditDeadline && effectiveDeadline?.attentionActive && (
              <div
                className="task-detail-deadline-banner"
                data-urgency={effectiveDeadline.urgency}
              >
                <span className="task-detail-deadline-banner-text tabular-nums">
                  {effectiveDeadline.urgency === "overdue" ? (
                    <AlertTriangle
                      className="size-3.5 shrink-0"
                      aria-hidden="true"
                    />
                  ) : (
                    <Bell className="size-3.5 shrink-0" aria-hidden="true" />
                  )}
                  <span className="truncate">
                    {formatDeadlineLabel(
                      effectiveDeadline,
                      Date.now(),
                      t,
                      i18n.language,
                    )}
                  </span>
                </span>
                <div className="task-detail-deadline-banner-actions">
                  <Button
                    type="button"
                    size="xs"
                    variant="outline"
                    disabled={snoozeDeadline.isPending}
                    onClick={() =>
                      snoozeDeadline.mutate(
                        { taskId: id, minutes: 15 },
                        {
                          onSuccess: () =>
                            toast.success(
                              t("tasks.reminder.snoozed", { count: 15 }),
                            ),
                          onError: (err) => toast.error(err.message),
                        },
                      )
                    }
                  >
                    {t("tasks.reminder.snooze15m")}
                  </Button>
                  <Button
                    type="button"
                    size="xs"
                    variant="outline"
                    disabled={snoozeDeadline.isPending}
                    onClick={() =>
                      snoozeDeadline.mutate(
                        { taskId: id, minutes: 60 },
                        {
                          onSuccess: () =>
                            toast.success(
                              t("tasks.reminder.snoozedHours", { count: 1 }),
                            ),
                          onError: (err) => toast.error(err.message),
                        },
                      )
                    }
                  >
                    {t("tasks.reminder.snooze1h")}
                  </Button>
                  <Button
                    type="button"
                    size="xs"
                    variant="outline"
                    disabled={saveDeadline.isPending}
                    onClick={postponeToTomorrow}
                  >
                    {t("tasks.deadline.postponeTomorrow")}
                  </Button>
                </div>
              </div>
            )}
            {issue?.body &&
              (isExternal ? (
                <div className="task-detail-synced-box">
                  <div className="task-detail-section-kicker">
                    <span>{t("tasks.remoteSyncedBody")}</span>
                  </div>
                  <MessageResponse
                    className="task-board-detail-description"
                    text={issue.body}
                  />
                </div>
              ) : (
                <MessageResponse
                  className="task-board-detail-description"
                  text={issue.body}
                />
              ))}
            {issue && record !== "automation" && (
              <div className="task-detail-local-note">
                <div className="task-detail-section-kicker">
                  <span>{t("tasks.localNote")}</span>
                  <span className="truncate font-normal opacity-80">
                    {updateIssueMutation.isPending
                      ? t("common.saving", { defaultValue: "保存中…" })
                      : localNoteDraft !== (issue.localNote ?? "")
                        ? t("tasks.localNoteUnsaved", {
                            defaultValue: "失焦自动保存",
                          })
                        : t("tasks.localNoteHint")}
                  </span>
                </div>
                <Textarea
                  aria-label={t("tasks.localNote")}
                  className="task-detail-local-note-input"
                  placeholder={t("tasks.localNotePlaceholder")}
                  value={localNoteDraft}
                  onFocus={() => {
                    localNoteFocusedRef.current = true;
                  }}
                  onBlur={() => {
                    localNoteFocusedRef.current = false;
                    saveLocalNoteIfChanged();
                  }}
                  onChange={(event) => setLocalNoteDraft(event.target.value)}
                  onKeyDown={(event) => {
                    if (
                      (event.metaKey || event.ctrlKey) &&
                      event.key === "Enter"
                    ) {
                      event.preventDefault();
                      saveLocalNoteIfChanged();
                      (event.currentTarget as HTMLTextAreaElement).blur();
                    }
                  }}
                />
              </div>
            )}
            {canAssign && assigning && (
              <TaskDispatchPanel
                task={dispatchTarget}
                agents={activeAgents}
                agentMetrics={agentMetrics}
                onCancel={() => setAssigning(false)}
                onDispatch={async (options) => {
                  await dispatch({ ...target, images }, options);
                  setAssigning(false);
                }}
              />
            )}
            {!!error && (
              <ErrorNotice
                error={conflict ? t("tasks.noteConflict") : error}
                retry={retry}
              />
            )}
            {pendingRequests.length > 0 && (
              <div className="task-detail-requests">
                {pendingRequests.map((request) => (
                  <div key={request.id} className="task-detail-approval-shell">
                    <RequestCard request={request} />
                  </div>
                ))}
              </div>
            )}
            {canRetryExecution && (
              <div className="task-detail-retry-bar">
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  className="task-btn-danger"
                  disabled={retryRun.isPending}
                  onClick={() => retryRun.mutate()}
                >
                  <RotateCcw data-icon="inline-start" />
                  {t("tasks.retryRun")}
                </Button>
              </div>
            )}
            <TaskActivity
              execution={execution}
              agent={agent}
              agents={agents}
              onOpenRun={onOpenRun}
            />
          </div>
        )}
      </div>
      {task && status && (
        <footer className="task-board-detail-footer">
          {decisionMode && issue && (
            <div className="task-detail-decision-tray">
              {decisionMode === "cancel" ? (
                <>
                  <div className="task-detail-decision-chips">
                    {[
                      t("tasks.decision.presetOutOfScope"),
                      t("tasks.decision.presetNotRepro"),
                      t("tasks.decision.presetDeferred"),
                    ].map((preset) => (
                      <button
                        key={preset}
                        type="button"
                        className="task-decision-chip"
                        data-selected={cancelReasonDraft === preset || undefined}
                        onClick={() => setCancelReasonDraft(preset)}
                      >
                        {preset}
                      </button>
                    ))}
                  </div>
                  <div className="flex items-center gap-1.5">
                    <Input
                      className="h-7 text-xs"
                      placeholder={t("tasks.decision.cancelReasonPlaceholder")}
                      value={cancelReasonDraft}
                      onChange={(event) =>
                        setCancelReasonDraft(event.target.value)
                      }
                      onKeyDown={(event) => {
                        if (event.key === "Enter" && !event.nativeEvent.isComposing) {
                          event.preventDefault();
                          workflowUpdate.mutate(
                            {
                              action: "cancel",
                              decisionReason: cancelReasonDraft.trim(),
                            },
                            {
                              onSuccess: () => {
                                setDecisionMode(null);
                                setCancelReasonDraft("");
                                toast(t("tasks.decision.cancelledToast"), {
                                  duration: 8_000,
                                  action: {
                                    label: t("tasks.undo"),
                                    onClick: () => {
                                      void changeTaskWorkflow(
                                        target,
                                        "reopen",
                                        undefined,
                                        queryClient,
                                      );
                                    },
                                  },
                                });
                              },
                            },
                          );
                        }
                      }}
                    />
                    <Button
                      type="button"
                      size="xs"
                      variant="ghost"
                      onClick={() => setDecisionMode(null)}
                    >
                      {t("common.cancel")}
                    </Button>
                    <Button
                      type="button"
                      size="xs"
                      variant="default"
                      disabled={workflowUpdate.isPending}
                      onClick={() => {
                        workflowUpdate.mutate(
                          {
                            action: "cancel",
                            decisionReason: cancelReasonDraft.trim(),
                          },
                          {
                            onSuccess: () => {
                              setDecisionMode(null);
                              setCancelReasonDraft("");
                              toast(t("tasks.decision.cancelledToast"), {
                                duration: 8_000,
                                action: {
                                  label: t("tasks.undo"),
                                  onClick: () => {
                                    void changeTaskWorkflow(
                                      target,
                                      "reopen",
                                      undefined,
                                      queryClient,
                                    );
                                  },
                                },
                              });
                            },
                          },
                        );
                      }}
                    >
                      {t("tasks.decision.confirmCancel")}
                    </Button>
                  </div>
                </>
              ) : (
                <>
                  <div className="task-detail-dup-list">
                    {duplicateCandidates.length === 0 ? (
                      <p className="text-xs text-muted-foreground">
                        {t("tasks.decision.noDuplicateCandidates")}
                      </p>
                    ) : (
                      duplicateCandidates.map((cand) => (
                        <button
                          key={cand.id}
                          type="button"
                          className="task-detail-dup-option"
                          data-selected={
                            duplicateTargetId === cand.id || undefined
                          }
                          onClick={() => setDuplicateTargetId(cand.id)}
                        >
                          {cand.externalRef && (
                            <span className="task-review-ref">
                              {cand.externalRef}
                            </span>
                          )}
                          <span className="truncate">{cand.title}</span>
                          {duplicateTargetId === cand.id && (
                            <Check className="ml-auto size-3.5 shrink-0" />
                          )}
                        </button>
                      ))
                    )}
                  </div>
                  <div className="flex items-center justify-end gap-1.5">
                    <Button
                      type="button"
                      size="xs"
                      variant="ghost"
                      onClick={() => {
                        setDecisionMode(null);
                        setDuplicateTargetId("");
                      }}
                    >
                      {t("common.cancel")}
                    </Button>
                    <Button
                      type="button"
                      size="xs"
                      variant="default"
                      disabled={!duplicateTargetId || workflowUpdate.isPending}
                      onClick={() => {
                        workflowUpdate.mutate(
                          {
                            action: "duplicate",
                            duplicateOfIssueId: duplicateTargetId,
                          },
                          {
                            onSuccess: () => {
                              setDecisionMode(null);
                              setDuplicateTargetId("");
                              toast(t("tasks.decision.duplicateToast"), {
                                duration: 8_000,
                                action: {
                                  label: t("tasks.undo"),
                                  onClick: () => {
                                    void changeTaskWorkflow(
                                      target,
                                      "reopen",
                                      undefined,
                                      queryClient,
                                    );
                                  },
                                },
                              });
                            },
                          },
                        );
                      }}
                    >
                      {t("tasks.decision.confirmDuplicate")}
                    </Button>
                  </div>
                </>
              )}
            </div>
          )}
          {canFollowup && (
            <form
              className="task-detail-followup"
              onSubmit={(event) => {
                event.preventDefault();
                const text = followup.trim();
                if (!text || sendFollowup.isPending) return;
                sendFollowup.mutate(text);
              }}
            >
              <input
                type="text"
                className="task-detail-followup-input"
                aria-label={t("tasks.sendFollowup")}
                placeholder={t("tasks.followupPlaceholder")}
                value={followup}
                disabled={sendFollowup.isPending}
                onChange={(event) => setFollowup(event.target.value)}
              />
              <Button
                type="submit"
                size="xs"
                variant="outline"
                disabled={!followup.trim() || sendFollowup.isPending}
                aria-label={t("tasks.sendFollowup")}
              >
                {t("tasks.followupSend")}
              </Button>
            </form>
          )}
          <div className="task-board-detail-footer-actions">
            <div className="flex items-center gap-1">
              <TaskBoardActions
                task={{ ...target, title: task.title }}
                status={status}
                snoozedUntil={snoozedUntil}
                nowMs={nowMs}
                snoozeOpen={snoozeOpen}
                onSnoozeOpenChange={onSnoozeOpenChange}
                disabled={actionsDisabled}
                inline
                onDeleted={() => {
                  onTriageAction?.("delete");
                  onClose?.();
                }}
                onActionApplied={(action, meta) => {
                  onTriageAction?.(action, meta);
                }}
              />
              {issue &&
                record !== "automation" &&
                status !== "done" &&
                status !== "cancelled" &&
                status !== "closed" && (
                  <>
                    <Button
                      type="button"
                      variant="ghost"
                      size="xs"
                      disabled={actionsDisabled}
                      onClick={() =>
                        setDecisionMode((prev) =>
                          prev === "duplicate" ? null : "duplicate",
                        )
                      }
                    >
                      <Copy className="size-3" aria-hidden="true" />
                      <span>{t("tasks.decision.markDuplicate")}</span>
                    </Button>
                    <Button
                      type="button"
                      variant="ghost"
                      size="xs"
                      disabled={actionsDisabled}
                      onClick={() =>
                        setDecisionMode((prev) =>
                          prev === "cancel" ? null : "cancel",
                        )
                      }
                    >
                      <Ban className="size-3" aria-hidden="true" />
                      <span>{t("tasks.decision.cancelWork")}</span>
                    </Button>
                  </>
                )}
            </div>
            <TaskDetailActions
              task={{ title: task.title, status }}
              onOpenChat={
                execution && (() => onOpenChat(execution, task.title))
              }
              openChatLabel={
                execution?.topic ? t("automations.openTopic") : undefined
              }
              dispatchAction={
                canAssign &&
                !actionsDisabled &&
                activeAgents.length > 0 &&
                pendingDispatch ? (
                  <TaskSafeDispatchButton
                    task={dispatchTarget}
                    variant={status === "unconfirmed" ? "default" : "outline"}
                    disabled={actionsDisabled}
                  />
                ) : undefined
              }
              onAssign={
                canAssign && !actionsDisabled && !pendingDispatch
                  ? () => setAssigning(true)
                  : undefined
              }
              onComplete={
                canMutateCompletion &&
                !actionsDisabled &&
                !hasUnfinishedTaskRun(execution)
                  ? () =>
                      update.mutate(true, {
                        onSuccess: () => onTriageAction?.("complete"),
                      })
                  : undefined
              }
              onReopen={
                actionsDisabled || !canReopenTask
                  ? undefined
                  : status === "closed" || status === "cancelled"
                    ? () =>
                        workflowUpdate.mutate("reopen", {
                          onSuccess: () => onTriageAction?.("reopen"),
                        })
                    : () => update.mutate(false)
              }
              onAccept={
                !actionsDisabled && status === "unconfirmed"
                  ? () =>
                      workflowUpdate.mutate("accept", {
                        onSuccess: () => {
                          toast(t("tasks.toast.acceptedOne"), {
                            duration: 10_000,
                            action: {
                              label: t("tasks.undo"),
                              onClick: () => {
                                void changeTaskWorkflow(
                                  target,
                                  "unaccept",
                                  undefined,
                                  queryClient,
                                ).catch((err: Error) =>
                                  toast.error(err.message),
                                );
                              },
                            },
                          });
                          onTriageAction?.("accept");
                        },
                      })
                  : undefined
              }
              onAcceptAndEnqueue={
                !actionsDisabled &&
                status === "unconfirmed" &&
                activeAgents.length > 0 &&
                !pendingDispatch
                  ? () => void acceptAndEnqueue()
                  : undefined
              }
            />
          </div>
        </footer>
      )}
    </>
  );

  if (embedded) {
    return (
      <section
        className="task-inbox-detail"
        aria-label={task?.title || t("tasks.detail")}
      >
        {inner}
      </section>
    );
  }

  return (
    <Dialog open modal={false} onOpenChange={(open) => !open && onClose?.()}>
      <DialogPrimitive.Content
        className="task-board-detail dialog-surface"
        aria-describedby={undefined}
        onInteractOutside={(event) => event.preventDefault()}
        onOpenAutoFocus={(event) => {
          event.preventDefault();
          closeButton.current?.focus({ preventScroll: true });
        }}
        onCloseAutoFocus={(event) => event.preventDefault()}
      >
        {inner}
      </DialogPrimitive.Content>
    </Dialog>
  );
}
