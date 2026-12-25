import {
  memo,
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { useMutation } from "@tanstack/react-query";
import { AnimatePresence, motion } from "motion/react";
import {
  ArrowUpRight,
  Ban,
  Brain,
  Check,
  ChevronDown,
  ChevronLeft,
  ChevronRight,
  ChevronUp,
  Clock,
  Copy,
  ExternalLink,
  GitPullRequest,
  History,
  Inbox,
  Laptop,
  Layers,
  ListTodo,
  LoaderCircle,
  Lock,
  MessageSquare,
  Play,
  RefreshCw,
  RotateCcw,
  SendHorizontal,
  Sparkles,
  SquareKanban,
  Terminal,
  WifiOff,
  X,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import translations from "@/i18n";
import type { MasterChatStatus } from "@/components/workbench/chatHistoryModel";
import { MasterStatus } from "./MasterStatus";
import {
  HostProvider,
  useHost,
  useHostRegistry,
  type HostId,
  type HostRuntime,
} from "@/api/hostContext";
import type {
  Agent,
  Answer,
  AutomationRun,
  AutomationRunBatchResult,
  AutomationRunBatchUpdate,
  Chat,
  Issue,
  IssueBatchResult,
  IssueBatchUpdate,
  IssueDispatchInput,
  IssueDispatchResult,
  IssueUpdate,
  Overview,
  PRWatchAlert,
  Run,
  ScriptDecision,
  ScriptDecisionAnswer,
  ScriptDecisionOption,
  SendInput,
} from "@/api/types.gen";
import {
  formatForgeBadge,
  resolveForgeKind,
} from "@/features/diff/prWatchModel";
import { Dialog, DialogContent, DialogTitle } from "@/components/ui/dialog";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@/components/ui/popover";
import { MessageResponse } from "@/components/ai-elements/message-response";
import { Button } from "@/components/ui/button";
import {
  Empty,
  EmptyDescription,
  EmptyMedia,
  EmptyTitle,
} from "@/components/ui/empty";
import { Input } from "@/components/ui/input";
import {
  Item,
  ItemActions,
  ItemContent,
  ItemDescription,
  ItemFooter,
  ItemHeader,
  ItemMedia,
  ItemTitle,
} from "@/components/ui/item";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { AgentAvatar } from "@/features/agents/AgentAvatar";
import { displayChatTitle } from "@/features/chat/conversationTitle";
import { automationPath } from "@/features/automations/automationsQuery";
import { ComposerDockSlotProvider } from "@/features/chat/ComposerDockSlot";
import { RequestCard } from "@/features/chat/RequestCard";
import {
  computeSnoozePresetUntil,
  formatSnoozeUntilLabel,
  type SnoozePresetId,
} from "@/features/tasks/taskTriageLogic";
import { useCompactPanel } from "@/hooks/useCompactPanel";
import { usePrefersReducedMotion } from "@/hooks/usePrefersReducedMotion";
import { AgentMemoryModal } from "./AgentMemoryModal";
import {
  AutomationDecisionContext,
  BlockerDecisionContext,
  DecisionContextActiveProvider,
  useLiveSessionTurnContext,
  WorkItemDecisionContext,
} from "./CardDecisionContext";
import type { LiveTurnPhase } from "./decisionContextModel";
import {
  clampDeckIndex,
  filterActiveStackItems,
  isBatchCleanableItem,
  isReportOrFailedAutomationItem,
  isRunningBlockerItem,
  partitionTriageItems,
  peekNextStackItem,
  stepDeckIndex,
  toggleRangeSelection,
  type DeckMode,
  type DomainFilter,
} from "./floatingStackModel";
import { dispatchRejectTuningTurn } from "./rejectTuning";
import {
  formatWaitDuration,
  type AttentionDomain,
  type AttentionDomainCounts,
  type AttentionItem,
  type OfflineHostAttentionInfo,
  type ResolvedAttentionEntry,
  type SecretaryAgentMatch,
} from "./attentionModel";
import {
  MasterTasksFloat,
  useMasterPadSummary,
  type MasterSideOpenTarget,
} from "./MasterTasksPad";
import type { PadReadSessionMark } from "./masterTasksPadModel";
import "./attentionInbox.css";

type HistoryTab = "snoozed" | "done" | "chats";

export interface InboxOriginTarget {
  hostId: HostId;
  nodeId?: string;
  agentId?: string;
  agent?: Agent;
  agentName: string;
  topicTitle: string;
  chatId?: string;
  sessionId?: string;
  topicId?: string;
  online: boolean;
  canControl: boolean;
}

const SMOOTH_EASE: [number, number, number, number] = [0.22, 1, 0.36, 1];
const OPTIMISTIC_DISMISS_TTL_MS = 6_000;

function isEditableTarget(target: EventTarget | null): boolean {
  if (!(target instanceof HTMLElement)) return false;
  if (target.isContentEditable) return true;
  const tag = target.tagName;
  return tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT";
}

function summarizeAnswer(
  value: Answer | "allow-run",
  t: (key: string) => string,
): string {
  if (value === "allow-run") return t("attentionInbox.receiptAllowRun");
  if (!value.allow) return t("attentionInbox.receiptDenied");
  const answers = value.answers ? Object.values(value.answers).flat() : [];
  if (answers.length > 0) {
    return `${t("attentionInbox.receiptAnswered")} ${answers.join(" · ")}`;
  }
  return t("attentionInbox.receiptAllowed");
}

/**
 * Smoothly interpolates height changes for the single-card floating stack so
 * switching between cards of different heights glides without jumping.
 */
function SmoothStackHeight({
  reducedMotion,
  className,
  children,
}: {
  reducedMotion: boolean;
  className?: string;
  children: ReactNode;
}) {
  const innerRef = useRef<HTMLDivElement | null>(null);
  const [height, setHeight] = useState<number | undefined>(undefined);

  useLayoutEffect(() => {
    const el = innerRef.current;
    if (!el || reducedMotion || typeof ResizeObserver === "undefined") {
      setHeight(undefined);
      return;
    }
    const applyHeight = (raw: number) => {
      const next = Math.ceil(raw);
      if (next > 0) {
        setHeight((prev) => (prev === next ? prev : next));
      }
    };
    const observer = new ResizeObserver((entries) => {
      const entry = entries[0];
      if (!entry) return;
      const blockSize = entry.borderBoxSize?.[0]?.blockSize;
      applyHeight(blockSize ?? entry.contentRect.height);
    });
    observer.observe(el);
    return () => observer.disconnect();
  }, [reducedMotion]);

  return (
    <div
      className={className}
      style={
        !reducedMotion && height !== undefined
          ? { height: `${height}px` }
          : undefined
      }
    >
      <div ref={innerRef} className="master-stack-measure-inner">
        {children}
      </div>
    </div>
  );
}

function ScriptDecisionDetailCard({
  decision,
  disabled,
  onResolved,
}: {
  decision: ScriptDecision;
  disabled: boolean;
  onResolved: (summary: string) => void;
}) {
  const { t } = useTranslation();
  const host = useHost();
  const registry = useHostRegistry();
  const [confirmOpt, setConfirmOpt] = useState<ScriptDecisionOption | null>(
    null,
  );
  const invalidateDecisions = () => {
    void host.client.invalidateQueries({ queryKey: ["script-decisions"] });
    const shellClient = (registry.localHost ?? registry.defaultHost).client;
    if (shellClient !== host.client) {
      void shellClient.invalidateQueries({
        queryKey: ["script-decisions", host.id],
      });
    }
  };

  const answer = useMutation({
    mutationFn: ({ body }: { body: ScriptDecisionAnswer; summary: string }) =>
      host.api<ScriptDecision>(
        `/script/decisions/${encodeURIComponent(decision.id)}/answer`,
        body,
        "POST",
      ),
    onSuccess: (_data, vars) => {
      setConfirmOpt(null);
      invalidateDecisions();
      onResolved(vars.summary);
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const withdraw = useMutation({
    mutationFn: () =>
      host.api<ScriptDecision>(
        `/script/decisions/${encodeURIComponent(decision.id)}/withdraw`,
        {},
        "POST",
      ),
    onSuccess: () => {
      setConfirmOpt(null);
      invalidateDecisions();
      onResolved(t("attentionInbox.receiptDismissed"));
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const busy = disabled || answer.isPending || withdraw.isPending;

  return (
    <Item
      variant="outline"
      className="request-card bg-background"
      data-kind="script"
      role="group"
      aria-label={decision.title}
    >
      <ItemHeader>
        <ItemMedia variant="icon">
          <Terminal />
        </ItemMedia>
        <ItemContent className="min-w-0">
          <ItemTitle>{decision.title}</ItemTitle>
          <ItemDescription>
            {decision.source || t("script.cliRequest")}
            {decision.ref ? ` · ${decision.ref}` : ""}
          </ItemDescription>
        </ItemContent>
      </ItemHeader>
      <ItemContent className="min-w-0 basis-full">
        {decision.body && (
          <div className="whitespace-pre-wrap break-words rounded-md border border-border bg-(--panel-background) p-3 text-xs leading-relaxed text-foreground">
            {decision.body}
          </div>
        )}
        {confirmOpt && (
          <div className="attention-confirm-bar mt-2">
            <span>
              <strong>{t("attentionInbox.dangerConfirmPrefix")}</strong>{" "}
              {confirmOpt.label}
            </span>
            <div className="flex items-center gap-1.5">
              <Button
                type="button"
                variant="ghost"
                size="xs"
                disabled={busy}
                onClick={() => setConfirmOpt(null)}
              >
                {t("common.cancel")}
              </Button>
              <Button
                type="button"
                variant="destructive"
                size="xs"
                disabled={busy}
                onClick={() =>
                  answer.mutate({
                    body: { allow: true, selected: confirmOpt.id },
                    summary: confirmOpt.label,
                  })
                }
              >
                <Check data-icon="inline-start" />
                {t("attentionInbox.confirmExecute")}
              </Button>
            </div>
          </div>
        )}
      </ItemContent>
      {!confirmOpt && (
        <ItemFooter className="justify-between gap-2">
          <Button
            type="button"
            variant="ghost"
            size="sm"
            disabled={busy}
            onClick={() => withdraw.mutate()}
          >
            {t("script.dismiss")}
          </Button>
          <ItemActions className="flex-wrap justify-end">
            {decision.options && decision.options.length > 0 ? (
              decision.options.map((opt) => (
                <Button
                  key={opt.id}
                  type="button"
                  size="sm"
                  variant={
                    opt.style === "danger"
                      ? "destructive"
                      : opt.style === "primary"
                        ? "default"
                        : "outline"
                  }
                  disabled={busy}
                  onClick={() => {
                    if (opt.style === "danger") {
                      setConfirmOpt(opt);
                      return;
                    }
                    answer.mutate({
                      body: { allow: true, selected: opt.id },
                      summary: opt.label,
                    });
                  }}
                >
                  {opt.label}
                </Button>
              ))
            ) : (
              <>
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  disabled={busy}
                  onClick={() =>
                    answer.mutate({
                      body: { allow: false },
                      summary: t("attentionInbox.receiptDenied"),
                    })
                  }
                >
                  <X data-icon="inline-start" />
                  {t("chat.deny")}
                </Button>
                <Button
                  type="button"
                  size="sm"
                  disabled={busy}
                  onClick={() =>
                    answer.mutate({
                      body: { allow: true },
                      summary: t("attentionInbox.receiptAllowed"),
                    })
                  }
                >
                  <Check data-icon="inline-start" />
                  {t("script.approve")}
                </Button>
              </>
            )}
          </ItemActions>
        </ItemFooter>
      )}
    </Item>
  );
}

function PRWatchAlertDetailCard({
  alert,
  disabled,
  onResolved,
}: {
  alert: PRWatchAlert;
  disabled: boolean;
  onResolved: (summary: string) => void;
}) {
  const { t } = useTranslation();
  const host = useHost();

  const invalidatePRQueries = () => {
    void host.client.invalidateQueries({ queryKey: ["pr-alerts"] });
    if (alert.sessionId) {
      void host.client.invalidateQueries({
        queryKey: ["session-pr", alert.sessionId],
      });
    }
    void host.client.invalidateQueries({ queryKey: ["overview"] });
  };

  const sendFix = useMutation({
    mutationFn: () =>
      host.api(
        `/sessions/${encodeURIComponent(alert.sessionId)}/pr/send-fix`,
        { alertId: alert.id },
        "POST",
      ),
    onSuccess: () => {
      invalidatePRQueries();
      const label = t("prWatch.sentFixToast", {
        defaultValue: "已携带日志与评论送回原会话修复（不自动 push / merge）",
      });
      toast.success(label);
      onResolved(
        t("prWatch.receiptSentFix", { defaultValue: "已送回原会话修复" }),
      );
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const dismiss = useMutation({
    mutationFn: () =>
      host.api(
        `/pr/alerts/${encodeURIComponent(alert.id)}/dismiss`,
        {},
        "POST",
      ),
    onSuccess: () => {
      invalidatePRQueries();
      onResolved(t("attentionInbox.receiptDismissed"));
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const busy = disabled || sendFix.isPending || dismiss.isPending;
  const isGitLab =
    resolveForgeKind(alert.provider, alert.providerKind) === "gitlab";
  const refBadge = formatForgeBadge(
    alert.provider,
    alert.providerKind,
    alert.providerName,
    alert.prNumber,
  );
  const shortSha = alert.headSha ? alert.headSha.slice(0, 7) : "";

  return (
    <Item
      variant="outline"
      className="request-card bg-background"
      data-kind="pr_watch"
      role="group"
      aria-label={alert.title}
    >
      <ItemHeader>
        <ItemMedia variant="icon">
          <GitPullRequest />
        </ItemMedia>
        <ItemContent className="min-w-0">
          <ItemTitle>{alert.title}</ItemTitle>
          <ItemDescription className="flex flex-wrap items-center gap-1.5">
            <span className="font-medium text-foreground">{refBadge}</span>
            <span>·</span>
            <span className="truncate">{alert.repo}</span>
            {shortSha && (
              <>
                <span>·</span>
                <span className="font-mono text-[11px] tabular-nums">
                  {shortSha}
                </span>
              </>
            )}
          </ItemDescription>
        </ItemContent>
      </ItemHeader>
      <ItemContent className="min-w-0 basis-full space-y-2">
        {alert.summary && (
          <div className="whitespace-pre-wrap break-words text-xs leading-relaxed text-muted-foreground">
            {alert.summary}
          </div>
        )}
        {alert.logExcerpt && (
          <pre className="attention-pr-log">{alert.logExcerpt}</pre>
        )}
      </ItemContent>
      <ItemFooter>
        <ItemActions className="flex flex-wrap items-center gap-1.5">
          {alert.sessionId && alert.kind !== "watch_paused" && (
            <Button
              type="button"
              size="sm"
              disabled={busy}
              onClick={() => sendFix.mutate()}
            >
              {sendFix.isPending ? (
                <LoaderCircle className="size-3.5 animate-spin motion-reduce:animate-none" />
              ) : (
                <SendHorizontal data-icon="inline-start" />
              )}
              {t("prWatch.sendFixToSession", {
                defaultValue: "携带日志/评论送回原会话修复",
              })}
            </Button>
          )}
          {(() => {
            const rawUrl = alert.url?.trim();
            if (!rawUrl) return null;
            let safeUrl: string | null = null;
            try {
              const parsed = new URL(rawUrl);
              if (parsed.protocol === "http:" || parsed.protocol === "https:") {
                safeUrl = parsed.toString();
              }
            } catch {
              safeUrl = null;
            }
            if (!safeUrl) return null;
            return (
              <Button
                type="button"
                size="sm"
                variant="outline"
                onClick={() =>
                  window.open(safeUrl, "_blank", "noopener,noreferrer")
                }
              >
                <ExternalLink data-icon="inline-start" />
                {isGitLab
                  ? t("prWatch.openMR", { defaultValue: "打开 MR" })
                  : t("prWatch.openPR", { defaultValue: "打开 PR" })}
              </Button>
            );
          })()}
          <Button
            type="button"
            size="sm"
            variant="ghost"
            disabled={busy}
            onClick={() => dismiss.mutate()}
          >
            {t("attentionInbox.actionDismiss", { defaultValue: "忽略" })}
          </Button>
        </ItemActions>
      </ItemFooter>
    </Item>
  );
}

function pillInfoForItem(
  item: AttentionItem,
  t: (key: string) => string,
  livePhase?: LiveTurnPhase,
): {
  label: string;
  tone?: "attention" | "danger" | "positive";
  pulsing?: boolean;
} {
  if (item.kind === "approval") {
    return {
      label: t("attentionInbox.kind.approval"),
      tone: "attention",
      pulsing: true,
    };
  }
  if (item.kind === "question") {
    return {
      label: t("attentionInbox.kind.question"),
      tone: "attention",
      pulsing: true,
    };
  }
  if (item.kind === "script") {
    return {
      label: t("attentionInbox.kind.script"),
      tone: "attention",
      pulsing: true,
    };
  }
  if (item.kind === "pr_watch") {
    const kind = item.prAlert?.kind;
    if (kind === "ci_failure") {
      return {
        label: t("attentionInbox.kind.prCiFailure"),
        tone: "danger",
        pulsing: true,
      };
    }
    if (kind === "merge_conflict") {
      return {
        label: t("attentionInbox.kind.prConflict"),
        tone: "danger",
        pulsing: true,
      };
    }
    if (kind === "review_comments") {
      return {
        label: t("attentionInbox.kind.prReview"),
        tone: "attention",
        pulsing: true,
      };
    }
    return {
      label: t("attentionInbox.kind.prWatchPaused"),
      tone: "attention",
    };
  }
  if (livePhase === "executing" || livePhase === "executing_followup") {
    return {
      label: t("attentionInbox.kind.liveExecuting"),
      tone: "attention",
      pulsing: true,
    };
  }
  if (livePhase === "followup_failed") {
    return {
      label: t("attentionInbox.kind.liveFollowUpFailed"),
      tone: "danger",
    };
  }
  if (item.report && item.automationRun?.execution?.reportState === "kept") {
    return { label: t("attentionInbox.readReport") };
  }
  if (livePhase === "followup_completed") {
    return {
      label: t("attentionInbox.kind.liveFollowUpDone"),
      tone: "positive",
    };
  }
  if (item.kind === "automation_run") {
    const status = item.effectiveStatus || item.automationRun?.status;
    if (status === "failed") {
      return {
        label: t("attentionInbox.kind.automationFailed"),
        tone: "danger",
      };
    }
    if (item.topicUpdated) {
      return {
        label: t("attentionInbox.kind.automationUpdated"),
        tone: "positive",
      };
    }
    return { label: t("attentionInbox.kind.automation"), tone: "positive" };
  }
  switch (item.workReason) {
    case "deadline":
      return { label: t("attentionInbox.kind.workDeadline"), tone: "danger" };
    case "review":
      return { label: t("attentionInbox.kind.workReview"), tone: "positive" };
    case "attention":
      return {
        label: t("attentionInbox.kind.workAttention"),
        tone: "attention",
      };
    case "snoozed_ended":
      return {
        label: t("attentionInbox.kind.workWakeup"),
        tone: "attention",
      };
    default:
      return { label: t("attentionInbox.kind.workTriage") };
  }
}

function acceptLabelForItem(
  item: AttentionItem,
  t: (key: string, opts?: Record<string, unknown>) => string,
): string {
  if (item.kind === "work_item") {
    if (item.workReason === "review") return t("attentionInbox.actionApproveWork");
    if (item.workReason === "triage") return t("attentionInbox.actionAcceptBoard");
    return t("attentionInbox.actionAccept");
  }
  if (item.kind === "automation_run") {
    const status = item.effectiveStatus || item.automationRun?.status;
    if (status === "failed") {
      return t("attentionInbox.actionAcknowledge");
    }
    const linkedCount = item.linkedIssues?.length ?? 0;
    if (linkedCount > 0) {
      return t("attentionInbox.actionAcceptCount", { count: linkedCount });
    }
  }
  return t("attentionInbox.actionAccept");
}

async function resolveAutomationCard(
  host: HostRuntime,
  run: AutomationRun,
  linkedAction?: "accept" | "dismiss",
) {
  const resultSequence = run.execution?.resultSequence;
  if (linkedAction && resultSequence) {
    // Resolve the proposals and the displayed result in the same transaction.
    const result = await host.api<AutomationRunBatchResult>(
      "/tasks/automation-runs/batch",
      {
        ids: [run.id],
        resultSequences: { [run.id]: resultSequence },
        done: true,
        acceptLinkedIssues: linkedAction === "accept",
        dismissLinkedIssues: linkedAction === "dismiss",
      } satisfies AutomationRunBatchUpdate,
      "POST",
    );
    if (result.skipped) throw new Error(translations.t("attentionInbox.partialUpdate"));
    return;
  }
  if (linkedAction === "accept") {
    // Legacy hosts do not advertise versioned batch actions.
    await Promise.all((run.workItemIds ?? []).map((id) =>
      host.api<Issue>(`/tasks/issues/${encodeURIComponent(id)}`, { action: "accept" }, "PATCH"),
    ));
  } else if (linkedAction === "dismiss") {
    try {
      await host.api("/tasks/automation-runs/batch", {
        ids: [run.id], done: true, dismissLinkedIssues: true,
      } satisfies AutomationRunBatchUpdate, "POST");
      return;
    } catch {
      // Hosts predating batch actions only support the individual card.
    }
  }
  await host.api(`/tasks/automation-runs/${encodeURIComponent(run.id)}`,
    { done: true, resultSequence }, "PATCH");
}

function replyDraftKey(item: AttentionItem) {
  const result = item.automationRun?.execution ?? item.issue?.execution;
  return `${item.id}:${item.runId ?? ""}:${result?.resultSequence ?? 0}`;
}

function DecisionStreamCard({
  item,
  surface = "floating",
  isSnoozed,
  isReferenced,
  pendingInlineText,
  inlineDraft,
  setInlineDraft,
  nowMs,
  zh,
  locale,
  secretaryAgentId,
  secretaryName,
  onResolved,
  onSnoozed,
  onInlineReplySent,
  onSnoozeLocal,
  onUnsnoozeLocal,
  onAskLever,
  onReadReport,
  onPeekOrigin,
  onOpenMemory,
  onOpenWorks,
  onOpenAutomation,
}: {
  item: AttentionItem;
  surface?: "floating" | "flat" | "drawer";
  isSnoozed: boolean;
  isReferenced: boolean;
  pendingInlineText?: string;
  inlineDraft: string;
  setInlineDraft: (value: string) => void;
  nowMs: number;
  zh: boolean;
  locale: string;
  secretaryAgentId?: string;
  secretaryName?: string;
  onResolved: (
    item: AttentionItem,
    summary: string,
    tuning?: ResolvedAttentionEntry["tuning"],
  ) => void;
  onSnoozed?: (item: AttentionItem) => void;
  onInlineReplySent?: (item: AttentionItem, sentText: string) => void;
  onSnoozeLocal?: (itemId: string, untilMs: number) => void;
  onUnsnoozeLocal?: (itemId: string) => void;
  onAskLever: (item: AttentionItem, liveText?: string) => void;
  onReadReport: (text: string) => void;
  onPeekOrigin: (item: AttentionItem) => void;
  onOpenMemory?: (item: AttentionItem) => void;
  onOpenWorks?: (issueId: string, hostId?: HostId) => void;
  onOpenAutomation?: (automationId: string, hostId?: HostId) => void;
}) {
  const { t } = useTranslation();
  const host = useHost();
  const [rejectOpen, setRejectOpen] = useState(false);
  const [rejectDraft, setRejectDraft] = useState("");
  const [workDecisionPanel, setWorkDecisionPanel] = useState<
    "cancel" | "duplicate" | null
  >(null);
  const [workCancelReason, setWorkCancelReason] = useState("");
  const [workDuplicateId, setWorkDuplicateId] = useState("");
  const [workPlanPickerOpen, setWorkPlanPickerOpen] = useState(false);
  const [workSnoozeOpen, setWorkSnoozeOpen] = useState(false);
  const [busyAction, setBusyAction] = useState<string | null>(null);

  const cachedOverview = host.client.getQueryData<Overview>(["overview"]);
  const cachedHostIssues = host.client.getQueryData<Issue[]>(["issues"]) ?? [];
  const activeHostAgents = useMemo(
    () => (cachedOverview?.agents ?? []).filter((a) => !a.archived),
    [cachedOverview?.agents],
  );
  const resolvedWorkTargetAgent = useMemo(() => {
    if (item.kind !== "work_item" || !item.issue) return undefined;
    const preferred =
      item.issue.assigneeAgentId || item.issue.defaultAgentId || item.agentId;
    if (preferred) {
      const matched = activeHostAgents.find((a) => a.id === preferred);
      if (matched) return matched;
    }
    if (item.issue.project) {
      const matchedProject = (cachedOverview?.projects ?? []).find(
        (p) =>
          p.name.trim().toLowerCase() ===
          item.issue!.project!.trim().toLowerCase(),
      );
      if (matchedProject) {
        const projAgents = activeHostAgents.filter(
          (a) => a.profile.projectId === matchedProject.id,
        );
        if (projAgents.length === 1) return projAgents[0];
      }
    }
    if (activeHostAgents.length === 1) return activeHostAgents[0];
    return undefined;
  }, [item, activeHostAgents, cachedOverview?.projects]);

  const workDuplicateCandidates = useMemo(() => {
    if (item.kind !== "work_item" || !item.issue) return [];
    const current = item.issue;
    const sameProj: Issue[] = [];
    const other: Issue[] = [];
    for (const candidate of cachedHostIssues) {
      if (
        candidate.id === current.id ||
        candidate.archived ||
        candidate.status === "cancelled"
      ) {
        continue;
      }
      if (
        current.project &&
        candidate.project &&
        current.project.toLowerCase() === candidate.project.toLowerCase()
      ) {
        sameProj.push(candidate);
      } else {
        other.push(candidate);
      }
    }
    return [...sameProj, ...other].slice(0, 10);
  }, [item, cachedHostIssues]);

  const liveState = useLiveSessionTurnContext(item, pendingInlineText);
  const livePhase = liveState.live.phase;
  const isLiveExecuting =
    livePhase === "executing" || livePhase === "executing_followup";
  const isLiveFollowUpDone = livePhase === "followup_completed";
  const isLiveFollowUpFailed = livePhase === "followup_failed";

  const canAct = item.online && item.canControl;
  const pill = pillInfoForItem(item, t, livePhase);
  const waitText = formatWaitDuration(
    (liveState.live.activityAt ? Date.parse(liveState.live.activityAt) : 0) ||
      item.createdAtMs,
    nowMs,
    zh,
  );

  const invalidateDomainQueries = () => {
    void host.client.invalidateQueries({ queryKey: ["overview"] });
    if (item.sessionId) {
      void host.client.invalidateQueries({
        queryKey: ["attention-decision-context", item.sessionId],
      });
    }
    if (item.kind === "automation_run") {
      void host.client.invalidateQueries({ queryKey: ["automation-runs"] });
      void host.client.invalidateQueries({ queryKey: ["issues"] });
    } else if (item.kind === "work_item") {
      void host.client.invalidateQueries({ queryKey: ["issues"] });
    }
  };

  const handleAccept = async () => {
    if (!canAct || busyAction) return;
    setBusyAction("accept");
    try {
      if (item.kind === "work_item" && item.issue) {
        const patch: IssueUpdate =
          item.workReason === "review"
            ? { done: true }
            : { action: "accept", snoozedUntil: 0 };
        await host.api<Issue>(
          `/tasks/issues/${encodeURIComponent(item.issue.id)}`,
          { ...patch, resultSequence: item.issue.execution?.resultSequence },
          "PATCH",
        );
        invalidateDomainQueries();
        const summary =
          item.workReason === "review"
            ? t("attentionInbox.receiptWorkDone")
            : t("attentionInbox.receiptWorkAccepted");
        toast.success(summary);
        onResolved(item, summary);
      } else if (item.kind === "automation_run" && item.automationRun) {
        const linkedCount = item.linkedIssues?.length ?? 0;
        await resolveAutomationCard(host, item.automationRun, linkedCount ? "accept" : undefined);
        onUnsnoozeLocal?.(item.id);
        invalidateDomainQueries();
        const summary =
          linkedCount > 0
            ? t("attentionInbox.receiptAutoAcceptedLinked", {
                count: linkedCount,
              })
            : t("attentionInbox.receiptMarkedHandled");
        toast.success(summary);
        onResolved(item, summary);
      }
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err));
    } finally {
      setBusyAction(null);
    }
  };

  const handleInlineReply = async () => {
    const trimmed = inlineDraft.trim();
    if (!canAct || busyAction || !trimmed || !item.chatId) return;
    setBusyAction("reply");
    try {
      const isTopicReply = Boolean(item.sessionId && item.topicId);
      const resultSequence = (item.automationRun ?? item.issue)?.execution?.resultSequence;
      const input: SendInput = {
        readResult: item.runId && resultSequence
          ? { runId: item.runId, sequence: resultSequence }
          : undefined,
        commandId: `inbox-reply:${crypto.randomUUID()}`,
        chatId: item.chatId,
        ...(item.agentId ? { agentId: item.agentId } : {}),
        text: trimmed,
        operation: isTopicReply ? "reply" : "main",
        delivery: "queue",
        ...(isTopicReply && item.sessionId ? { sessionId: item.sessionId } : {}),
      };
      await host.api<Run>("/messages", input, "POST");
      setInlineDraft("");
      onInlineReplySent?.(item, trimmed);
      invalidateDomainQueries();
      if (item.sessionId) {
        void host.client.invalidateQueries({
          queryKey: ["session", item.sessionId],
        });
      }
      void host.client.invalidateQueries({ queryKey: ["chat", item.chatId] });
      toast.success(t("attentionInbox.inlineReplySentToast"));
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err));
    } finally {
      setBusyAction(null);
    }
  };

  const handleRerunAutomation = async () => {
    if (!canAct || busyAction || !item.automationPlan) return;
    setBusyAction("rerun");
    try {
      await host.api(
        `${automationPath}/${encodeURIComponent(item.automationPlan.id)}/run`,
        {
          commandId: crypto.randomUUID(),
          ...(item.automationRun?.targetId
            ? { targetId: item.automationRun.targetId }
            : {}),
        },
        "POST",
      );
      invalidateDomainQueries();
      toast.success(t("attentionInbox.rerunStartedToast"));
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err));
    } finally {
      setBusyAction(null);
    }
  };

  const handleConfirmReject = async () => {
    if (!canAct || busyAction) return;
    const feedback = rejectDraft.trim();
    setBusyAction("reject");
    try {
      if (item.kind === "work_item" && item.issue) {
        await host.api<Issue>(
          `/tasks/issues/${encodeURIComponent(item.issue.id)}`,
          { archived: true, resultSequence: item.issue.execution?.resultSequence } satisfies IssueUpdate,
          "PATCH",
        );
      } else if (item.kind === "automation_run" && item.automationRun) {
        await resolveAutomationCard(host, item.automationRun, item.linkedIssues?.length ? "dismiss" : undefined);
        onUnsnoozeLocal?.(item.id);
      }

      let summary = t("attentionInbox.receiptRejected");
      let tuning: ResolvedAttentionEntry["tuning"];
      if (feedback) {
        const { sent, error } = await dispatchRejectTuningTurn({
          host,
          item,
          feedback,
          fallbackAgentId: secretaryAgentId,
          zh,
        });
        if (sent) {
          tuning = {
            sent,
            detail: t("attentionInbox.rejectTuneDispatched", {
              name: item.agentName,
              feedback,
            }),
          };
          toast.success(
            t("attentionInbox.rejectTuneToast", { name: item.agentName }),
          );
        } else {
          tuning = { sent, detail: feedback };
          summary = t("attentionInbox.rejectTuneFailed");
          toast.warning(summary, { description: error });
        }
      } else {
        toast.success(summary);
      }

      invalidateDomainQueries();
      setRejectOpen(false);
      setRejectDraft("");
      onResolved(item, summary, tuning);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err));
    } finally {
      setBusyAction(null);
    }
  };

  const handleSnooze = async (preset: SnoozePresetId = "tomorrow") => {
    if (!canAct || busyAction) return;
    const untilMs = computeSnoozePresetUntil(preset, Date.now());
    setBusyAction("snooze");
    setWorkSnoozeOpen(false);
    try {
      if (item.kind === "work_item" && item.issue) {
        const issueId = item.issue.id;
        await host.api<Issue>(
          `/tasks/issues/${encodeURIComponent(issueId)}`,
          { snoozedUntil: untilMs } satisfies IssueUpdate,
          "PATCH",
        );
        invalidateDomainQueries();
        toast(
          t("tasks.toast.snoozedOne", {
            time: formatSnoozeUntilLabel(
              untilMs,
              Date.now(),
              {
                today: t("tasks.deadline.today"),
                tomorrow: t("tasks.deadline.tomorrow"),
              },
              locale,
            ),
          }),
          {
            duration: 8_000,
            action: {
              label: t("tasks.undo"),
              onClick: () => {
                void host
                  .api<Issue>(
                    `/tasks/issues/${encodeURIComponent(issueId)}`,
                    { snoozedUntil: 0 } satisfies IssueUpdate,
                    "PATCH",
                  )
                  .then(() => invalidateDomainQueries())
                  .catch((err: Error) => toast.error(err.message));
              },
            },
          },
        );
      } else if (item.kind === "automation_run" && item.automationRun) {
        try {
          await host.api(
            `/tasks/automation-runs/${encodeURIComponent(item.automationRun.id)}`,
            { snoozedUntil: untilMs },
            "PATCH",
          );
          onUnsnoozeLocal?.(item.id);
          invalidateDomainQueries();
        } catch {
          onSnoozeLocal?.(item.id, untilMs);
        }
        toast.success(t("attentionInbox.snoozedTomorrowToast"));
      } else if (item.kind === "automation_run") {
        onSnoozeLocal?.(item.id, untilMs);
        toast.success(t("attentionInbox.snoozedTomorrowToast"));
      }
      onSnoozed?.(item);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err));
    } finally {
      setBusyAction(null);
    }
  };

  const handleDispatchWorkItem = async (
    agent: Agent,
    mode: "plan" | "execute",
  ) => {
    if (!canAct || busyAction || item.kind !== "work_item" || !item.issue)
      return;
    setBusyAction(mode);
    setWorkPlanPickerOpen(false);
    try {
      const payload: IssueDispatchInput = {
        commandId: crypto.randomUUID(),
        agentId: agent.id,
        mode,
        readOnly: mode === "plan",
      };
      await host.api<IssueDispatchResult>(
        `/tasks/issues/${encodeURIComponent(item.issue.id)}/dispatch`,
        payload,
        "POST",
      );
      invalidateDomainQueries();
      const summary =
        mode === "plan"
          ? t("attentionInbox.receiptPlanDispatched", { name: agent.name })
          : t("attentionInbox.receiptExecDispatched", { name: agent.name });
      toast.success(summary);
      onResolved(item, summary);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err));
    } finally {
      setBusyAction(null);
    }
  };

  const handleWorkCancel = async () => {
    if (!canAct || busyAction || item.kind !== "work_item" || !item.issue)
      return;
    const issueId = item.issue.id;
    const reason = workCancelReason.trim();
    setBusyAction("cancel");
    try {
      await host.api<Issue>(
        `/tasks/issues/${encodeURIComponent(issueId)}`,
        {
          action: "cancel",
          ...(reason ? { decisionReason: reason } : {}),
          resultSequence: item.issue.execution?.resultSequence,
        } satisfies IssueUpdate,
        "PATCH",
      );
      invalidateDomainQueries();
      setWorkDecisionPanel(null);
      setWorkCancelReason("");
      const summary = t("tasks.decision.cancelledToast");
      toast(summary, {
        duration: 8_000,
        action: {
          label: t("tasks.undo"),
          onClick: () => {
            void host
              .api<Issue>(
                `/tasks/issues/${encodeURIComponent(issueId)}`,
                { action: "reopen" } satisfies IssueUpdate,
                "PATCH",
              )
              .then(() => invalidateDomainQueries())
              .catch((err: Error) => toast.error(err.message));
          },
        },
      });
      onResolved(item, summary);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err));
    } finally {
      setBusyAction(null);
    }
  };

  const handleWorkDuplicate = async () => {
    if (
      !canAct ||
      busyAction ||
      item.kind !== "work_item" ||
      !item.issue ||
      !workDuplicateId
    )
      return;
    const issueId = item.issue.id;
    setBusyAction("duplicate");
    try {
      await host.api<Issue>(
        `/tasks/issues/${encodeURIComponent(issueId)}`,
        {
          action: "duplicate",
          duplicateOfIssueId: workDuplicateId,
          resultSequence: item.issue.execution?.resultSequence,
        } satisfies IssueUpdate,
        "PATCH",
      );
      invalidateDomainQueries();
      setWorkDecisionPanel(null);
      setWorkDuplicateId("");
      const summary = t("tasks.decision.duplicateToast");
      toast(summary, {
        duration: 8_000,
        action: {
          label: t("tasks.undo"),
          onClick: () => {
            void host
              .api<Issue>(
                `/tasks/issues/${encodeURIComponent(issueId)}`,
                { action: "reopen" } satisfies IssueUpdate,
                "PATCH",
              )
              .then(() => invalidateDomainQueries())
              .catch((err: Error) => toast.error(err.message));
          },
        },
      });
      onResolved(item, summary);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err));
    } finally {
      setBusyAction(null);
    }
  };

  const handleUnsnooze = async () => {
    if (!canAct || busyAction) return;
    setBusyAction("unsnooze");
    try {
      if (item.kind === "work_item" && item.issue) {
        await host.api<Issue>(
          `/tasks/issues/${encodeURIComponent(item.issue.id)}`,
          { snoozedUntil: 0 } satisfies IssueUpdate,
          "PATCH",
        );
        invalidateDomainQueries();
      } else if (item.kind === "automation_run" && item.automationRun) {
        try {
          await host.api(
            `/tasks/automation-runs/${encodeURIComponent(item.automationRun.id)}`,
            { snoozedUntil: 0 },
            "PATCH",
          );
          invalidateDomainQueries();
        } catch {
          // Older remote hosts fall back to local snooze removal below.
        }
        onUnsnoozeLocal?.(item.id);
      } else {
        onUnsnoozeLocal?.(item.id);
      }
      toast.success(t("attentionInbox.unsnoozedToast"));
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err));
    } finally {
      setBusyAction(null);
    }
  };

  const handleCloseQuietly = async () => {
    if (!canAct || busyAction) return;
    setBusyAction("close");
    try {
      if (item.kind === "work_item" && item.issue) {
        const patch: IssueUpdate =
          item.workReason === "triage" ? { archived: true } : { done: true };
        await host.api<Issue>(
          `/tasks/issues/${encodeURIComponent(item.issue.id)}`,
          { ...patch, resultSequence: item.issue.execution?.resultSequence },
          "PATCH",
        );
      } else if (item.kind === "automation_run" && item.automationRun) {
        await resolveAutomationCard(host, item.automationRun, item.linkedIssues?.length ? "dismiss" : undefined);
        onUnsnoozeLocal?.(item.id);
      }
      invalidateDomainQueries();
      toast.success(t("attentionInbox.receiptClosed"));
      onResolved(item, t("attentionInbox.receiptClosed"));
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err));
    } finally {
      setBusyAction(null);
    }
  };

  const hasOriginTarget = Boolean(item.chatId || item.sessionId || item.agentId);
  const rejectCues = [
    t("attentionInbox.rejectCueLowValue"),
    t("attentionInbox.rejectCueLowerFreq"),
    t("attentionInbox.rejectCueOnlyCritical"),
  ];

  const isRunningBlocker = isRunningBlockerItem(item);
  const linkedWorkCount = item.linkedIssues?.length ?? 0;
  const isFailedAutomation =
    item.kind === "automation_run" &&
    ((item.effectiveStatus || item.automationRun?.status) === "failed" ||
      isLiveFollowUpFailed);
  const isPlainAutomationReport =
    item.kind === "automation_run" &&
    linkedWorkCount === 0 &&
    !isFailedAutomation;
  const canInlineReply =
    !isRunningBlocker &&
    !isSnoozed &&
    canAct &&
    !isLiveExecuting &&
    Boolean(item.chatId) &&
    (item.kind === "automation_run" ||
      (item.kind === "work_item" && Boolean(item.sessionId)));

  const askLabel = secretaryName
    ? t("attentionInbox.askAgentWithName", { name: secretaryName })
    : t("attentionInbox.askLever");

  return (
    <article
      className="decision-card"
      data-surface={surface}
      data-blocker={isRunningBlocker || undefined}
      data-offline={!item.online || undefined}
      data-active-ref={isReferenced || undefined}
      data-domain={item.domain}
      data-live-phase={livePhase}
    >
      <div className="decision-card-head">
        <div className="decision-card-meta">
          {item.agent && <AgentAvatar agent={item.agent} size="xs" />}
          <strong className="text-xs font-semibold text-foreground">
            {item.agentName}
          </strong>
          <span className="decision-meta-sep" aria-hidden="true">
            ·
          </span>
          <span className="decision-status-inline" data-tone={pill.tone}>
            {pill.pulsing && (
              <span className="decision-live-dot" aria-hidden="true" />
            )}
            <span>{pill.label}</span>
          </span>
          {item.sourceLabel && item.sourceLabel !== item.agentName && (
            <>
              <span className="decision-meta-sep" aria-hidden="true">
                ·
              </span>
              <span className="decision-card-source" title={item.sourceLabel}>
                {item.sourceLabel}
              </span>
            </>
          )}
          {item.isRemote && item.nodeName && (
            <span className="decision-pill">
              <Laptop className="size-3" />
              <span>{item.nodeName}</span>
            </span>
          )}
          {isSnoozed && item.snoozedUntil && item.snoozedUntil > nowMs && (
            <span className="decision-pill">
              <Clock className="size-3" />
              <span>
                {t("attentionInbox.snoozedUntil", {
                  time: formatSnoozeUntilLabel(
                    item.snoozedUntil,
                    nowMs,
                    {
                      today: t("tasks.deadline.today"),
                      tomorrow: t("tasks.deadline.tomorrow"),
                    },
                    locale,
                  ),
                })}
              </span>
            </span>
          )}
        </div>
        {waitText && <span className="decision-card-time">{waitText}</span>}
      </div>

      <div
        className={
          surface === "floating"
            ? "master-card-body-scroll"
            : "master-card-body-flat"
        }
      >
        {!canAct && (
          <div className="flex items-center gap-1.5 rounded-lg border border-border bg-background px-2.5 py-1.5 text-xs text-muted-foreground">
            <Lock className="size-3.5 shrink-0" />
            <span>
              {!item.online
                ? t("attentionInbox.offlineReadOnly")
                : t("attentionInbox.readOnlyControl")}
            </span>
          </div>
        )}

        {item.request ? (
          <div className="decision-rich-stack">
            <BlockerDecisionContext
              item={item}
              liveState={liveState}
              locale={locale}
            />
            <RequestCard
              request={item.request}
              disabled={!canAct}
              onAnswered={(value) => {
                onResolved(item, summarizeAnswer(value, t));
              }}
            />
          </div>
        ) : item.scriptDecision ? (
          <ScriptDecisionDetailCard
            decision={item.scriptDecision}
            disabled={!canAct}
            onResolved={(summary) => {
              onResolved(item, summary);
            }}
          />
        ) : item.prAlert ? (
          <PRWatchAlertDetailCard
            alert={item.prAlert}
            disabled={!canAct}
            onResolved={(summary) => {
              onResolved(item, summary);
            }}
          />
        ) : item.kind === "automation_run" ? (
          <AutomationDecisionContext
            onReadReport={item.report && !isSnoozed && !isLiveExecuting &&
              liveState.live.targetRun?.id === item.report.runId &&
              liveState.live.targetRun.unreadSequence === item.report.sequence
              ? onReadReport : undefined}
            item={item}
            liveState={liveState}
            locale={locale}
            onOpenWorks={onOpenWorks}
            onAllNotificationsActed={(summary) => {
              onResolved(item, summary);
            }}
          />
        ) : (
          <WorkItemDecisionContext
            item={item}
            liveState={liveState}
            nowMs={nowMs}
            zh={zh}
            locale={locale}
          />
        )}

        {canInlineReply && (
          <div className="decision-quick-reply">
            <input
              type="text"
              value={inlineDraft}
              onChange={(event) => setInlineDraft(event.target.value)}
              placeholder={t("attentionInbox.inlineReplyPlaceholder")}
              aria-label={t("attentionInbox.inlineReplyPlaceholder")}
              disabled={busyAction !== null}
              className="decision-quick-reply-input"
              onKeyDown={(event) => {
                if (event.key === "Enter" && !event.nativeEvent.isComposing) {
                  event.preventDefault();
                  void handleInlineReply();
                }
              }}
            />
            <Button
              type="button"
              size="xs"
              variant="default"
              className="shrink-0"
              disabled={busyAction !== null || !inlineDraft.trim()}
              onClick={() => void handleInlineReply()}
            >
              {busyAction === "reply" ? (
                <LoaderCircle className="size-3 animate-spin motion-reduce:animate-none" />
              ) : (
                <SendHorizontal className="size-3" />
              )}
              <span>{t("attentionInbox.inlineReplySend")}</span>
            </Button>
          </div>
        )}

        {workDecisionPanel &&
          item.kind === "work_item" &&
          item.issue &&
          !isRunningBlocker &&
          !isSnoozed &&
          !isLiveExecuting && (
            <div className="reject-tune-panel">
              {workDecisionPanel === "cancel" ? (
                <>
                  <div className="reject-tune-title">
                    {t("tasks.decision.cancelReasonTitle")}
                  </div>
                  <div className="reject-tune-chips">
                    {[
                      t("tasks.decision.presetOutOfScope"),
                      t("tasks.decision.presetNotRepro"),
                      t("tasks.decision.presetDeferred"),
                    ].map((preset) => (
                      <button
                        key={preset}
                        type="button"
                        className="secretary-chip-btn"
                        data-selected={workCancelReason === preset || undefined}
                        onClick={() => setWorkCancelReason(preset)}
                      >
                        {preset}
                      </button>
                    ))}
                  </div>
                  <div className="flex items-center gap-2">
                    <Input
                      value={workCancelReason}
                      onChange={(event) =>
                        setWorkCancelReason(event.target.value)
                      }
                      placeholder={t("tasks.decision.cancelReasonPlaceholder")}
                      className="h-8 text-xs"
                      onKeyDown={(event) => {
                        if (
                          event.key === "Enter" &&
                          !event.nativeEvent.isComposing
                        ) {
                          event.preventDefault();
                          void handleWorkCancel();
                        }
                      }}
                    />
                    <Button
                      type="button"
                      size="sm"
                      className="h-8 shrink-0"
                      disabled={!canAct || busyAction !== null}
                      onClick={() => void handleWorkCancel()}
                    >
                      {busyAction === "cancel" && (
                        <LoaderCircle className="size-3.5 animate-spin motion-reduce:animate-none" />
                      )}
                      <span>{t("tasks.decision.confirmCancel")}</span>
                    </Button>
                  </div>
                </>
              ) : (
                <>
                  <div className="reject-tune-title">
                    {t("tasks.decision.duplicatePickTitle")}
                  </div>
                  <div className="decision-dup-list">
                    {workDuplicateCandidates.length === 0 ? (
                      <span className="text-xs text-muted-foreground">
                        {t("tasks.decision.noDuplicateCandidates")}
                      </span>
                    ) : (
                      workDuplicateCandidates.map((cand) => (
                        <button
                          key={cand.id}
                          type="button"
                          className="decision-dup-option"
                          data-selected={
                            workDuplicateId === cand.id || undefined
                          }
                          onClick={() => setWorkDuplicateId(cand.id)}
                        >
                          {cand.externalRef && (
                            <span className="decision-dup-ref">
                              {cand.externalRef}
                            </span>
                          )}
                          <span className="truncate">{cand.title}</span>
                          {workDuplicateId === cand.id && (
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
                        setWorkDecisionPanel(null);
                        setWorkDuplicateId("");
                      }}
                    >
                      {t("common.cancel")}
                    </Button>
                    <Button
                      type="button"
                      size="xs"
                      disabled={
                        !canAct || !workDuplicateId || busyAction !== null
                      }
                      onClick={() => void handleWorkDuplicate()}
                    >
                      {busyAction === "duplicate" && (
                        <LoaderCircle className="size-3 animate-spin" />
                      )}
                      <span>{t("tasks.decision.confirmDuplicate")}</span>
                    </Button>
                  </div>
                </>
              )}
            </div>
          )}

        {rejectOpen && !isRunningBlocker && !isSnoozed && !isLiveExecuting && (
          <div className="reject-tune-panel">
            <div className="reject-tune-title">
              {t("attentionInbox.rejectTunePrompt", { name: item.agentName })}
            </div>
            <div className="reject-tune-chips">
              {rejectCues.map((cue) => (
                <button
                  key={cue}
                  type="button"
                  className="secretary-chip-btn"
                  onClick={() => setRejectDraft(cue)}
                >
                  {cue}
                </button>
              ))}
            </div>
            <div className="flex items-center gap-2">
              <Input
                value={rejectDraft}
                onChange={(event) => setRejectDraft(event.target.value)}
                placeholder={t("attentionInbox.rejectTunePlaceholder")}
                className="h-8 text-xs"
                onKeyDown={(event) => {
                  if (event.key === "Enter" && !event.nativeEvent.isComposing) {
                    event.preventDefault();
                    void handleConfirmReject();
                  }
                }}
              />
              <Button
                type="button"
                size="sm"
                className="h-8 shrink-0"
                disabled={!canAct || busyAction !== null}
                onClick={() => void handleConfirmReject()}
              >
                {busyAction === "reject" && (
                  <LoaderCircle className="size-3.5 animate-spin motion-reduce:animate-none" />
                )}
                <span>{t("attentionInbox.confirmReject")}</span>
              </Button>
            </div>
          </div>
        )}
      </div>

      <div className="decision-card-footer">
        <div className="decision-card-actions">
          {!isRunningBlocker && isSnoozed && (
            <>
              <Button
                type="button"
                size="xs"
                variant="default"
                className="rounded-full"
                disabled={!canAct || busyAction !== null}
                onClick={() => void handleUnsnooze()}
              >
                <RotateCcw className="size-3" />
                <span>{t("attentionInbox.actionUnsnooze")}</span>
              </Button>
              <Button
                type="button"
                size="xs"
                variant="ghost"
                className="rounded-full"
                disabled={!canAct || busyAction !== null}
                onClick={() => void handleCloseQuietly()}
              >
                <span>{t("attentionInbox.actionClose")}</span>
              </Button>
            </>
          )}

          {!isRunningBlocker && !isSnoozed && isLiveExecuting && (
            <span className="text-xs text-muted-foreground">
              {t("attentionInbox.liveExecutingLocked")}
            </span>
          )}

          {!isRunningBlocker && !isSnoozed && !isLiveExecuting && (
            <>
              {isPlainAutomationReport ? (
                <>
                  <Button
                    type="button"
                    size="xs"
                    variant="default"
                    className="rounded-full"
                    disabled={!canAct || busyAction !== null}
                    onClick={() => void handleAccept()}
                  >
                    {busyAction === "accept" ? (
                      <LoaderCircle className="size-3 animate-spin motion-reduce:animate-none" />
                    ) : (
                      <Check className="size-3" />
                    )}
                    <span>
                      {isLiveFollowUpDone
                        ? t("attentionInbox.actionDismissDone")
                        : t("attentionInbox.actionMarkHandled")}
                    </span>
                  </Button>
                  {!isLiveFollowUpDone && (
                    <>
                      <Button
                        type="button"
                        size="xs"
                        variant="ghost"
                        className="rounded-full"
                        disabled={!canAct || busyAction !== null}
                        onClick={() => {
                          setRejectOpen((prev) => !prev);
                          setRejectDraft("");
                        }}
                      >
                        <X className="size-3" />
                        <span>{t("attentionInbox.actionReject")}</span>
                      </Button>
                      <Button
                        type="button"
                        size="xs"
                        variant="ghost"
                        className="rounded-full"
                        disabled={!canAct || busyAction !== null}
                        onClick={() => void handleSnooze()}
                      >
                        <Clock className="size-3" />
                        <span>{t("attentionInbox.actionSnooze")}</span>
                      </Button>
                    </>
                  )}
                </>
              ) : isFailedAutomation ? (
                <>
                  {item.automationPlan && (
                    <Button
                      type="button"
                      size="xs"
                      variant="default"
                      className="rounded-full"
                      disabled={!canAct || busyAction !== null}
                      onClick={() => void handleRerunAutomation()}
                    >
                      {busyAction === "rerun" ? (
                        <LoaderCircle className="size-3 animate-spin motion-reduce:animate-none" />
                      ) : (
                        <Play className="size-3" />
                      )}
                      <span>{t("attentionInbox.actionRerun")}</span>
                    </Button>
                  )}
                  <Button
                    type="button"
                    size="xs"
                    variant={item.automationPlan ? "outline" : "default"}
                    className="rounded-full"
                    disabled={!canAct || busyAction !== null}
                    onClick={() => void handleAccept()}
                  >
                    {busyAction === "accept" ? (
                      <LoaderCircle className="size-3 animate-spin motion-reduce:animate-none" />
                    ) : (
                      <Check className="size-3" />
                    )}
                    <span>{t("attentionInbox.actionAcknowledge")}</span>
                  </Button>
                  <Button
                    type="button"
                    size="xs"
                    variant="ghost"
                    className="rounded-full"
                    disabled={!canAct || busyAction !== null}
                    onClick={() => {
                      setRejectOpen((prev) => !prev);
                      setRejectDraft("");
                    }}
                  >
                    <X className="size-3" />
                    <span>{t("attentionInbox.actionReject")}</span>
                  </Button>
                  <Button
                    type="button"
                    size="xs"
                    variant="ghost"
                    className="rounded-full"
                    disabled={!canAct || busyAction !== null}
                    onClick={() => void handleSnooze()}
                  >
                    <Clock className="size-3" />
                    <span>{t("attentionInbox.actionSnooze")}</span>
                  </Button>
                </>
              ) : item.kind === "work_item" &&
                item.issue &&
                item.workReason !== "review" &&
                !item.issue.execution ? (
                <>
                  {resolvedWorkTargetAgent ? (
                    <div className="decision-split-cta">
                      <Button
                        type="button"
                        size="xs"
                        variant="default"
                        className="rounded-l-full rounded-r-none pr-2"
                        disabled={!canAct || busyAction !== null}
                        onClick={() =>
                          void handleDispatchWorkItem(
                            resolvedWorkTargetAgent,
                            "plan",
                          )
                        }
                      >
                        {busyAction === "plan" ? (
                          <LoaderCircle className="size-3 animate-spin motion-reduce:animate-none" />
                        ) : (
                          <Sparkles className="size-3" />
                        )}
                        <span>
                          {t("attentionInbox.actionAgentPlan", {
                            name: resolvedWorkTargetAgent.name,
                          })}
                        </span>
                      </Button>
                      <DropdownMenu>
                        <DropdownMenuTrigger asChild>
                          <Button
                            type="button"
                            size="xs"
                            variant="default"
                            className="rounded-l-none rounded-r-full border-l border-primary-foreground/20 px-1.5"
                            disabled={!canAct || busyAction !== null}
                            aria-label={t("attentionInbox.moreStartOptions")}
                          >
                            <ChevronDown className="size-3" />
                          </Button>
                        </DropdownMenuTrigger>
                        <DropdownMenuContent align="start" className="w-48">
                          <DropdownMenuItem
                            onSelect={() =>
                              void handleDispatchWorkItem(
                                resolvedWorkTargetAgent,
                                "execute",
                              )
                            }
                          >
                            <Play className="size-3.5" />
                            <span>
                              {t("attentionInbox.actionDirectExecute")}
                            </span>
                          </DropdownMenuItem>
                          <DropdownMenuItem
                            onSelect={() => void handleAccept()}
                          >
                            <ListTodo className="size-3.5" />
                            <span>{t("attentionInbox.actionAcceptOnly")}</span>
                          </DropdownMenuItem>
                        </DropdownMenuContent>
                      </DropdownMenu>
                    </div>
                  ) : activeHostAgents.length > 0 ? (
                    <Popover
                      open={workPlanPickerOpen}
                      onOpenChange={setWorkPlanPickerOpen}
                    >
                      <PopoverTrigger asChild>
                        <Button
                          type="button"
                          size="xs"
                          variant="default"
                          className="rounded-full"
                          disabled={!canAct || busyAction !== null}
                        >
                          <Sparkles className="size-3" />
                          <span>{t("attentionInbox.actionChooseAgentPlan")}</span>
                          <ChevronDown className="size-3" />
                        </Button>
                      </PopoverTrigger>
                      <PopoverContent align="start" className="w-56 p-1.5">
                        <div className="mb-1 px-2 py-1 text-[11px] font-medium text-muted-foreground">
                          {t("attentionInbox.pickAgentForPlan")}
                        </div>
                        <div className="grid gap-0.5">
                          {activeHostAgents.map((ag) => (
                            <button
                              key={ag.id}
                              type="button"
                              className="decision-dup-option"
                              onClick={() =>
                                void handleDispatchWorkItem(ag, "plan")
                              }
                            >
                              <AgentAvatar agent={ag} size="xs" />
                              <span className="truncate">{ag.name}</span>
                            </button>
                          ))}
                        </div>
                        <div className="mt-1 border-t border-border/60 pt-1">
                          <button
                            type="button"
                            className="decision-dup-option text-muted-foreground"
                            onClick={() => {
                              setWorkPlanPickerOpen(false);
                              void handleAccept();
                            }}
                          >
                            <ListTodo className="size-3.5" />
                            <span>{t("attentionInbox.actionAcceptOnly")}</span>
                          </button>
                        </div>
                      </PopoverContent>
                    </Popover>
                  ) : (
                    <Button
                      type="button"
                      size="xs"
                      variant="default"
                      className="rounded-full"
                      disabled={!canAct || busyAction !== null}
                      onClick={() => void handleAccept()}
                    >
                      <Check className="size-3" />
                      <span>{t("attentionInbox.actionAcceptBoard")}</span>
                    </Button>
                  )}

                  <Popover
                    open={workSnoozeOpen}
                    onOpenChange={setWorkSnoozeOpen}
                  >
                    <PopoverTrigger asChild>
                      <Button
                        type="button"
                        size="xs"
                        variant="ghost"
                        className="rounded-full"
                        disabled={!canAct || busyAction !== null}
                      >
                        <Clock className="size-3" />
                        <span>{t("attentionInbox.actionDefer")}</span>
                      </Button>
                    </PopoverTrigger>
                    <PopoverContent align="start" className="w-40 p-1">
                      {(
                        [
                          ["tomorrow", t("tasks.snooze.preset.tomorrow")],
                          ["3days", t("tasks.snooze.preset.3days")],
                          ["nextMonday", t("tasks.snooze.preset.nextMonday")],
                        ] as const
                      ).map(([preset, label]) => (
                        <button
                          key={preset}
                          type="button"
                          className="decision-dup-option"
                          onClick={() => void handleSnooze(preset)}
                        >
                          <Clock className="size-3 text-muted-foreground" />
                          <span>{label}</span>
                        </button>
                      ))}
                    </PopoverContent>
                  </Popover>

                  <Button
                    type="button"
                    size="xs"
                    variant="ghost"
                    className="rounded-full"
                    disabled={!canAct || busyAction !== null}
                    onClick={() => {
                      setRejectOpen(false);
                      setWorkDecisionPanel((prev) =>
                        prev === "duplicate" ? null : "duplicate",
                      );
                    }}
                  >
                    <Copy className="size-3" />
                    <span>{t("tasks.decision.markDuplicate")}</span>
                  </Button>

                  <Button
                    type="button"
                    size="xs"
                    variant="ghost"
                    className="rounded-full"
                    disabled={!canAct || busyAction !== null}
                    onClick={() => {
                      setRejectOpen(false);
                      setWorkDecisionPanel((prev) =>
                        prev === "cancel" ? null : "cancel",
                      );
                    }}
                  >
                    <Ban className="size-3" />
                    <span>{t("tasks.decision.cancelWork")}</span>
                  </Button>
                </>
              ) : (
                <>
                  <Button
                    type="button"
                    size="xs"
                    variant="default"
                    className="rounded-full"
                    disabled={!canAct || busyAction !== null}
                    onClick={() => void handleAccept()}
                  >
                    {busyAction === "accept" ? (
                      <LoaderCircle className="size-3 animate-spin motion-reduce:animate-none" />
                    ) : (
                      <Check className="size-3" />
                    )}
                    <span>{acceptLabelForItem(item, t)}</span>
                  </Button>
                  <Button
                    type="button"
                    size="xs"
                    variant="ghost"
                    className="rounded-full"
                    disabled={!canAct || busyAction !== null}
                    onClick={() => {
                      setRejectOpen((prev) => !prev);
                      setRejectDraft("");
                    }}
                  >
                    <X className="size-3" />
                    <span>{t("attentionInbox.actionReject")}</span>
                  </Button>
                  <Button
                    type="button"
                    size="xs"
                    variant="ghost"
                    className="rounded-full"
                    disabled={!canAct || busyAction !== null}
                    onClick={() => void handleSnooze()}
                  >
                    <Clock className="size-3" />
                    <span>{t("attentionInbox.actionSnooze")}</span>
                  </Button>
                  <Button
                    type="button"
                    size="xs"
                    variant="ghost"
                    className="rounded-full"
                    disabled={!canAct || busyAction !== null}
                    onClick={() => void handleCloseQuietly()}
                  >
                    <span>{t("attentionInbox.actionClose")}</span>
                  </Button>
                </>
              )}
            </>
          )}
        </div>

        <div className="decision-card-actions">
          {item.agent && onOpenMemory && (
            <Button
              type="button"
              size="xs"
              variant="ghost"
              className="rounded-full"
              title={t("attentionInbox.sharedMemoryBtn")}
              aria-label={t("attentionInbox.sharedMemoryBtn")}
              onClick={() => onOpenMemory(item)}
            >
              <Brain className="size-3" />
            </Button>
          )}
          {item.kind === "work_item" && item.issue && onOpenWorks && (
            <Button
              type="button"
              size="xs"
              variant="ghost"
              className="rounded-full"
              onClick={() => onOpenWorks(item.issue!.id, item.hostId)}
            >
              <SquareKanban className="size-3" />
              <span>{t("attentionInbox.openInWorks")}</span>
            </Button>
          )}
          {item.kind === "automation_run" &&
            item.automationPlan &&
            onOpenAutomation && (
              <Button
                type="button"
                size="xs"
                variant="ghost"
                className="rounded-full"
                onClick={() =>
                  onOpenAutomation(item.automationPlan!.id, item.hostId)
                }
              >
                <ArrowUpRight className="size-3" />
                <span>{t("attentionInbox.openAutomationPlan")}</span>
              </Button>
            )}
          <Button
            type="button"
            size="xs"
            variant="ghost"
            className="rounded-full"
            disabled={!secretaryAgentId}
            onClick={() => onAskLever(item, liveState.live.latestReply)}
          >
            <Sparkles className="size-3" />
            <span>{askLabel}</span>
          </Button>
          {hasOriginTarget && (
            <Button
              type="button"
              size="xs"
              variant="ghost"
              className="rounded-full"
              onClick={() => onPeekOrigin(item)}
            >
              <MessageSquare className="size-3" />
              <span>{t("attentionInbox.originSession")}</span>
            </Button>
          )}
        </div>
      </div>
    </article>
  );
}

export const AttentionInbox = memo(function AttentionInbox({
  items,
  snoozedItems = [],
  offlineHosts = [],
  onReconnectHost,
  onWakeHostSSH,
  activeSessionKeys,
  domainCounts,
  secretary,
  masterStatus,
  masterChatId,
  legacyMasterChats = [],
  sideSplitOpen = false,
  activeSideSessionId,
  masterReadCursors,
  active = true,
  keyboardActive,
  resolved: receipts,
  readReports,
  focusHostId,
  focusItemId,
  focusRequestId,
  focusScriptDecisionId,
  focusAutomationId,
  focusTaskId,
  focusPrAlertId,
  focusAgentId,
  focusDomain,
  focusNonce = 0,
  onRecordResolved,
  onSnoozeLocal,
  onUnsnoozeLocal,
  onAskSecretary,
  children,
  renderOrigin,
  onClose,
  onOpenConversation,
  onOpenMasterSideItem,
  onMarkMasterRead,
  onOpenLegacyChat,
  onOpenWorks,
  onOpenAutomation,
}: {
  items: AttentionItem[];
  snoozedItems?: AttentionItem[];
  offlineHosts?: readonly OfflineHostAttentionInfo[];
  onReconnectHost?: (nodeId: string) => void | Promise<void>;
  onWakeHostSSH?: (nodeId: string) => void | Promise<void>;
  activeSessionKeys?: ReadonlySet<string>;
  domainCounts?: AttentionDomainCounts;
  secretary?: SecretaryAgentMatch;
  masterStatus?: MasterChatStatus;
  masterChatId?: string;
  legacyMasterChats?: Chat[];
  sideSplitOpen?: boolean;
  activeSideSessionId?: string;
  masterReadCursors?: Readonly<Record<string, number>>;
  active?: boolean;
  keyboardActive: boolean;
  resolved: ResolvedAttentionEntry[];
  focusHostId?: HostId;
  focusItemId?: string;
  focusRequestId?: string;
  focusScriptDecisionId?: string;
  focusAutomationId?: string;
  focusTaskId?: string;
  focusPrAlertId?: string;
  focusAgentId?: string;
  focusDomain?: AttentionDomain;
  focusNonce?: number;
  onRecordResolved: (entry: ResolvedAttentionEntry) => void;
  onSnoozeLocal?: (itemId: string, untilMs: number) => void;
  onUnsnoozeLocal?: (itemId: string) => void;
  readReports: AttentionItem[];
  onAskSecretary?: (item: AttentionItem, liveText?: string) => void;
  children?: ReactNode;
  renderOrigin: (target: InboxOriginTarget) => ReactNode;
  onClose: () => void;
  onOpenConversation: (item: {
    hostId?: HostId;
    nodeId?: string;
    agentId?: string;
    chatId?: string;
    topicId?: string;
  }) => void;
  onOpenMasterSideItem?: (target: MasterSideOpenTarget) => void;
  onMarkMasterRead?: (hostId: HostId, items: PadReadSessionMark[]) => void;
  onOpenLegacyChat?: (chat: Chat) => void;
  onOpenWorks?: (issueId: string, hostId?: HostId) => void;
  onOpenAutomation?: (automationId: string, hostId?: HostId) => void;
}) {
  const { t, i18n } = useTranslation();
  const registry = useHostRegistry();
  const reducedMotion = usePrefersReducedMotion();
  const zh = i18n.language.toLowerCase().startsWith("zh");

  const inboxRef = useRef<HTMLElement>(null);
  const shortPane = useCompactPanel(inboxRef, 520, "height");
  const narrowForPad = useCompactPanel(inboxRef, 860, "width");
  const padSummary = useMasterPadSummary({
    secretary,
    masterChatId,
    pendingItems: items,
    readCursors: masterReadCursors,
    enabled: active,
  });
  const hasMasterPad = Boolean(secretary && children && padSummary.host);
  const compactPad = sideSplitOpen || narrowForPad;
  const [padColumn, setPadColumn] = useState<HTMLDivElement | null>(null);
  const [deckMode, setDeckMode] = useState<DeckMode>("focused");
  const [domainFilter, setDomainFilter] = useState<DomainFilter>("all");
  const [dockIndex, setDockIndex] = useState(0);
  const [slideDir, setSlideDir] = useState<1 | -1>(1);
  const [activeRefId, setActiveRefId] = useState<string | null>(null);
  const [originTarget, setOriginTarget] = useState<
    InboxOriginTarget | undefined
  >(undefined);
  // Keep drafts outside the moving deck. A replacement result must never
  // inherit a reply composed for the previous one.
  const [drafts, setDrafts] = useState<Record<string, string>>({});
  const changeDraft = (key: string, value: string) => {
    setDrafts((old) => {
      const next = { ...old };
      if (value) next[key] = value;
      else delete next[key];
      return next;
    });
  };
  const [reader, setReader] = useState<{ title: string; text: string }>();
  const resolved = useMemo<ResolvedAttentionEntry[]>(() => [
    ...receipts,
    ...readReports.map((item) => ({
      ...item,
      id: `read:${item.id}:${item.report?.sequence}`,
      summary: t("attentionInbox.readReport"),
      report: item.canControl ? item.report : undefined,
    })),
  ], [receipts, readReports, t]);
  const updateReport = useMutation({
    mutationFn: async ({ hostId, report, keep }: {
      hostId: HostId;
      report: NonNullable<AttentionItem["report"]>;
      keep: boolean;
    }) => {
      const host = registry.getHost(hostId);
      if (!host?.capabilities.online) throw new Error(t("attentionInbox.offlineReadOnly"));
      await host.api(`/tasks/automation-runs/${encodeURIComponent(report.id)}/read`,
        { runId: report.runId, sequence: report.sequence, keep }, "POST");
      for (const key of ["automation-runs", "issues", "overview"]) {
        void host.client.invalidateQueries({ queryKey: [key] });
      }
      if (keep) toast.success(t("attentionInbox.returned"));
    },
    onError: (err) => toast.error(err.message),
  });
  const [historyOpen, setHistoryOpen] = useState(false);
  const [historyTab, setHistoryTab] = useState<HistoryTab>("snoozed");
  const [batchBusy, setBatchBusy] = useState(false);
  const [rowBusyId, setRowBusyId] = useState<string | null>(null);
  const [selectedIds, setSelectedIds] = useState<Set<string>>(() => new Set());
  const [lastSelectedId, setLastSelectedId] = useState<string | null>(null);
  const [expandedRowId, setExpandedRowId] = useState<string | null>(null);
  const [memoryModal, setMemoryModal] = useState<{
    hostId: HostId;
    agent: Agent;
    readOnly: boolean;
  } | null>(null);
  const [inlineTracked, setInlineTracked] = useState<
    Record<
      string,
      {
        item: AttentionItem;
        sentText: string;
        sentAtMs: number;
        sawActive: boolean;
      }
    >
  >({});
  // Optimistically hides resolved/snoozed items on the exact frame mutation
  // succeeds so cards animate smoothly out without waiting for query refetch.
  const [optimisticallyDismissed, setOptimisticallyDismissed] = useState<
    Record<string, number>
  >({});
  const [nowMs, setNowMs] = useState(Date.now);
  const nowMsRef = useRef(nowMs);
  nowMsRef.current = nowMs;

  useEffect(() => {
    if (!active) return;
    if (Date.now() - nowMsRef.current >= 30_000) {
      setNowMs(Date.now());
    }
    const timer = window.setInterval(() => setNowMs(Date.now()), 30_000);
    return () => window.clearInterval(timer);
  }, [active]);

  const markOptimisticallyDismissed = useCallback((id: string) => {
    const now = Date.now();
    setOptimisticallyDismissed((prev) => ({ ...prev, [id]: now }));
  }, []);

  const markOptimisticallyDismissedMany = useCallback((ids: readonly string[]) => {
    if (!ids.length) return;
    const now = Date.now();
    setOptimisticallyDismissed((prev) => {
      const next = { ...prev };
      for (const id of ids) next[id] = now;
      return next;
    });
  }, []);

  const clearOptimisticallyDismissedMany = useCallback((ids: readonly string[]) => {
    if (!ids.length) return;
    setOptimisticallyDismissed((prev) => {
      let changed = false;
      const next = { ...prev };
      for (const id of ids) {
        if (Object.prototype.hasOwnProperty.call(next, id)) {
          delete next[id];
          changed = true;
        }
      }
      return changed ? next : prev;
    });
  }, []);

  // Reconcile optimistic dismissals once items have left the source list or TTL elapses.
  useEffect(() => {
    const entries = Object.entries(optimisticallyDismissed);
    if (!entries.length) return;
    const presentIds = new Set(items.map((it) => it.id));
    const now = Date.now();
    let changed = false;
    const next: Record<string, number> = {};
    for (const [id, at] of entries) {
      if (!presentIds.has(id) || now - at > OPTIMISTIC_DISMISS_TTL_MS) {
        changed = true;
        continue;
      }
      next[id] = at;
    }
    if (changed) {
      setOptimisticallyDismissed(next);
    }
  }, [items, optimisticallyDismissed, nowMs]);

  useEffect(() => {
    setInlineTracked((prev) => {
      const entries = Object.entries(prev);
      if (!entries.length) return prev;
      const pendingIds = new Set(items.map((it) => it.id));
      const snoozedIds = new Set(snoozedItems.map((it) => it.id));
      const now = Date.now();
      let changed = false;
      const next: typeof prev = {};
      for (const [id, entry] of entries) {
        if (snoozedIds.has(id)) {
          changed = true;
          continue;
        }
        const sessionKey = entry.item.sessionId
          ? `${entry.item.hostId}:${entry.item.sessionId}`
          : "";
        const isActive = Boolean(
          sessionKey && activeSessionKeys?.has(sessionKey),
        );
        const inItems = pendingIds.has(id);
        if (inItems && !isActive && entry.sawActive) {
          changed = true;
          continue;
        }
        if (
          !inItems &&
          !isActive &&
          (entry.sawActive || now - entry.sentAtMs > 15_000)
        ) {
          changed = true;
          continue;
        }
        const nextSawActive = entry.sawActive || isActive;
        if (nextSawActive !== entry.sawActive) changed = true;
        next[id] = { ...entry, sawActive: nextSawActive };
      }
      return changed ? next : prev;
    });
  }, [items, snoozedItems, activeSessionKeys, nowMs]);

  const dismissedSet = useMemo(
    () => new Set(Object.keys(optimisticallyDismissed)),
    [optimisticallyDismissed],
  );

  const effectivePendingItems = useMemo(() => {
    const trackedEntries = Object.values(inlineTracked);
    const merged = !trackedEntries.length
      ? items
      : (() => {
          const presentIds = new Set(items.map((it) => it.id));
          const pinnedActive = trackedEntries
            .filter((entry) => !presentIds.has(entry.item.id))
            .map((entry) => entry.item);
          return pinnedActive.length ? [...pinnedActive, ...items] : items;
        })();
    return filterActiveStackItems(merged, dismissedSet, "all");
  }, [items, inlineTracked, dismissedSet]);

  const counts = useMemo<AttentionDomainCounts>(() => {
    if (dismissedSet.size === 0 && !Object.keys(inlineTracked).length && domainCounts) {
      return domainCounts;
    }
    const agent = effectivePendingItems.filter((i) => i.domain === "agent").length;
    const automation = effectivePendingItems.filter(
      (i) => i.domain === "automation",
    ).length;
    const works = effectivePendingItems.filter((i) => i.domain === "works").length;
    return {
      agent,
      automation,
      works,
      total: effectivePendingItems.length,
    };
  }, [domainCounts, effectivePendingItems, dismissedSet.size, inlineTracked]);

  const visibleItems = useMemo(
    () =>
      filterActiveStackItems(effectivePendingItems, new Set(), domainFilter),
    [effectivePendingItems, domainFilter],
  );

  // Auto-reset domain filter, stale selection, or fold expanded deck when items clear out
  useEffect(() => {
    const activeIds = new Set(effectivePendingItems.map((it) => it.id));
    setSelectedIds((prev) => {
      if (prev.size === 0) return prev;
      let changed = false;
      const next = new Set<string>();
      for (const id of prev) {
        if (activeIds.has(id)) {
          next.add(id);
        } else {
          changed = true;
        }
      }
      return changed ? next : prev;
    });
    setExpandedRowId((cur) => (cur && activeIds.has(cur) ? cur : null));

    if (effectivePendingItems.length === 0) {
      if (domainFilter !== "all") setDomainFilter("all");
      if (deckMode !== "focused") setDeckMode("focused");
      if (dockIndex !== 0) setDockIndex(0);
      return;
    }
    if (domainFilter !== "all" && visibleItems.length === 0) {
      setDomainFilter("all");
      setDockIndex(0);
      return;
    }
    const clamped = clampDeckIndex(dockIndex, visibleItems.length);
    if (clamped !== dockIndex) {
      setDockIndex(clamped);
    }
  }, [
    effectivePendingItems,
    visibleItems.length,
    domainFilter,
    deckMode,
    dockIndex,
  ]);

  const resolveHost = useCallback(
    (hostId?: HostId, nodeId?: string) =>
      (hostId ? registry.getHost(hostId) : undefined) ??
      (nodeId ? registry.getHost(nodeId) : undefined) ??
      registry.defaultHost,
    [registry],
  );

  // Deep-link focus handling (from sidebar, notifications, tray, Works, Automations)
  const lastHandledFocusNonceRef = useRef(0);
  useEffect(() => {
    if (!focusNonce || focusNonce === lastHandledFocusNonceRef.current) return;
    lastHandledFocusNonceRef.current = focusNonce;
    setOriginTarget(undefined);
    setHistoryOpen(false);
    const matchesHost = (it: AttentionItem) =>
      !focusHostId || it.hostId === focusHostId;
    const matchedIdx = effectivePendingItems.findIndex((it) => {
      if (focusItemId && it.id === focusItemId) return true;
      if (!matchesHost(it)) return false;
      if (focusRequestId && it.request?.id === focusRequestId) return true;
      if (
        focusScriptDecisionId &&
        it.scriptDecision?.id === focusScriptDecisionId
      )
        return true;
      if (focusPrAlertId && it.prAlert?.id === focusPrAlertId) return true;
      if (focusTaskId && it.issue?.id === focusTaskId) return true;
      if (
        focusAutomationId &&
        (it.automationRun?.automationId === focusAutomationId ||
          it.automationPlan?.id === focusAutomationId)
      )
        return true;
      return false;
    });
    if (matchedIdx >= 0) {
      setDomainFilter("all");
      setDockIndex(matchedIdx);
      setActiveRefId(effectivePendingItems[matchedIdx].id);
      setDeckMode("focused");
      return;
    }
    if (focusAgentId) {
      const idx = effectivePendingItems.findIndex(
        (it) => matchesHost(it) && it.agentId === focusAgentId,
      );
      if (idx >= 0) {
        setDomainFilter("all");
        setDockIndex(idx);
        setActiveRefId(effectivePendingItems[idx].id);
        setDeckMode("focused");
        return;
      }
    }
    if (focusDomain) {
      const domainItems = effectivePendingItems.filter(
        (it) => it.domain === focusDomain,
      );
      setDomainFilter(focusDomain);
      setDockIndex(0);
      setDeckMode(domainItems.length > 1 ? "expanded" : "focused");
    }
  }, [
    focusNonce,
    focusHostId,
    focusItemId,
    focusRequestId,
    focusScriptDecisionId,
    focusAutomationId,
    focusTaskId,
    focusPrAlertId,
    focusAgentId,
    focusDomain,
    effectivePendingItems,
  ]);

  // Keyboard navigation: J/K step through focused stack; Esc closes overlays step-by-step
  useEffect(() => {
    if (!keyboardActive) return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.defaultPrevented || event.isComposing) return;
      if (event.metaKey || event.ctrlKey || event.altKey) return;
      if (
        document.querySelector(
          '[role="dialog"][data-state="open"], [role="alertdialog"][data-state="open"], [role="menu"][data-state="open"]',
        )
      ) {
        return;
      }
      if (event.key === "Escape") {
        if (isEditableTarget(event.target)) {
          (event.target as HTMLElement).blur();
          return;
        }
        if (originTarget) {
          event.preventDefault();
          setOriginTarget(undefined);
          return;
        }
        if (historyOpen) {
          event.preventDefault();
          setHistoryOpen(false);
          return;
        }
        if (selectedIds.size > 0) {
          event.preventDefault();
          setSelectedIds(new Set());
          setLastSelectedId(null);
          return;
        }
        if (expandedRowId) {
          event.preventDefault();
          setExpandedRowId(null);
          return;
        }
        if (deckMode === "expanded") {
          event.preventDefault();
          setDeckMode("focused");
          return;
        }
        event.preventDefault();
        onClose();
        return;
      }
      if (isEditableTarget(event.target)) return;
      if (deckMode !== "focused" || visibleItems.length <= 1) return;
      if (event.key === "j" || event.key === "J") {
        event.preventDefault();
        setSlideDir(1);
        setDockIndex((prev) => stepDeckIndex(prev, 1, visibleItems.length));
      } else if (event.key === "k" || event.key === "K") {
        event.preventDefault();
        setSlideDir(-1);
        setDockIndex((prev) => stepDeckIndex(prev, -1, visibleItems.length));
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [
    keyboardActive,
    onClose,
    originTarget,
    historyOpen,
    selectedIds.size,
    expandedRowId,
    deckMode,
    visibleItems.length,
  ]);

  const handleInlineReplySent = useCallback(
    (item: AttentionItem, sentText: string) => {
      setInlineTracked((prev) => ({
        ...prev,
        [item.id]: {
          item,
          sentText,
          sentAtMs: Date.now(),
          sawActive: false,
        },
      }));
    },
    [],
  );

  const handleResolvedItem = useCallback(
    (
      item: AttentionItem,
      summary: string,
      tuning?: ResolvedAttentionEntry["tuning"],
    ) => {
      markOptimisticallyDismissed(item.id);
      setSlideDir(1);
      setInlineTracked((prev) => {
        if (!prev[item.id]) return prev;
        const copy = { ...prev };
        delete copy[item.id];
        return copy;
      });
      if (activeRefId === item.id) {
        setActiveRefId(null);
      }
      onRecordResolved({
        id: `${item.id}:${Date.now()}`,
        hostId: item.hostId,
        domain: item.domain,
        kind: item.kind,
        title: item.title,
        agent: item.agent,
        agentId: item.agentId,
        agentName: item.agentName,
        topicTitle: item.topicTitle,
        nodeId: item.nodeId,
        nodeName: item.nodeName,
        isRemote: item.isRemote,
        summary,
        tuning,
        resolvedAtMs: Date.now(),
        chatId: item.chatId,
        sessionId: item.sessionId,
        topicId: item.topicId,
      });
    },
    [activeRefId, markOptimisticallyDismissed, onRecordResolved],
  );

  const handleSnoozedItem = useCallback(
    (item: AttentionItem) => {
      markOptimisticallyDismissed(item.id);
      setSlideDir(1);
    },
    [markOptimisticallyDismissed],
  );

  const handleAskLever = useCallback(
    (item: AttentionItem, liveText?: string) => {
      setActiveRefId(item.id);
      setOriginTarget(undefined);
      setHistoryOpen(false);
      if (deckMode === "expanded") {
        setDeckMode("focused");
      }
      onAskSecretary?.(item, liveText);
    },
    [deckMode, onAskSecretary],
  );

  const handlePeekOrigin = useCallback((item: AttentionItem) => {
    setActiveRefId(item.id);
    setHistoryOpen(false);
    setOriginTarget({
      hostId: item.hostId,
      nodeId: item.nodeId,
      agentId: item.agentId,
      agent: item.agent,
      agentName: item.agentName,
      topicTitle: item.topicTitle || item.title,
      chatId: item.chatId,
      sessionId: item.sessionId,
      topicId: item.topicId,
      online: item.online,
      canControl: item.canControl,
    });
  }, []);

  const handleOpenMemory = useCallback((item: AttentionItem) => {
    if (!item.agent) return;
    setMemoryModal({
      hostId: item.hostId,
      agent: item.agent,
      readOnly: !item.online || !item.canControl,
    });
  }, []);

  const { blockers: visibleBlockers, asyncItems: visibleAsyncItems } = useMemo(
    () => partitionTriageItems(visibleItems),
    [visibleItems],
  );

  const allCleanableAsync = useMemo(
    () => effectivePendingItems.filter(isBatchCleanableItem),
    [effectivePendingItems],
  );

  const visibleCleanableAsync = useMemo(
    () => visibleAsyncItems.filter(isBatchCleanableItem),
    [visibleAsyncItems],
  );

  const visibleReportOrFailedItems = useMemo(
    () =>
      visibleCleanableAsync.filter((it) => isReportOrFailedAutomationItem(it)),
    [visibleCleanableAsync],
  );

  const orderedSelectableIds = useMemo(
    () => visibleCleanableAsync.map((it) => it.id),
    [visibleCleanableAsync],
  );

  const selectedItems = useMemo(
    () => visibleCleanableAsync.filter((it) => selectedIds.has(it.id)),
    [visibleCleanableAsync, selectedIds],
  );

  const selectedHasTriageWorks = useMemo(
    () =>
      selectedItems.some(
        (it) => it.kind === "work_item" && it.workReason === "triage",
      ),
    [selectedItems],
  );

  const allVisibleAsyncSelected =
    visibleCleanableAsync.length > 0 &&
    selectedItems.length === visibleCleanableAsync.length;

  const batchSetAutomationRunsDone = useCallback(
    async (
      itemHost: ReturnType<typeof resolveHost>,
      runIds: readonly string[],
      done: boolean,
      resultSequences: Record<string, number>,
      acceptLinkedIssues = false,
    ) => {
      if (!runIds.length) return;
      try {
        const result = await itemHost.api<AutomationRunBatchResult>(
          "/tasks/automation-runs/batch",
          {
            ids: [...runIds],
            resultSequences: Object.keys(resultSequences).length ? resultSequences : undefined,
            done,
            ...(acceptLinkedIssues ? { acceptLinkedIssues: true } : {}),
          } satisfies AutomationRunBatchUpdate,
          "POST",
        );
        if (result.skipped) throw new Error(t("attentionInbox.partialUpdate"));
      } catch (error) {
        if (Object.keys(resultSequences).length) throw error;
        // Older hosts may lack the batch endpoint.
        await Promise.all(
          runIds.map((id) =>
            itemHost.api(
              `/tasks/automation-runs/${encodeURIComponent(id)}`,
              { done },
              "PATCH",
            ),
          ),
        );
      }
    },
    [t],
  );

  const invalidateHostAttention = useCallback(
    (itemHost: ReturnType<typeof resolveHost>) => {
      void itemHost.client.invalidateQueries({ queryKey: ["automation-runs"] });
      void itemHost.client.invalidateQueries({ queryKey: ["issues"] });
      void itemHost.client.invalidateQueries({ queryKey: ["overview"] });
    },
    [],
  );

  const handleBatchClear = useCallback(
    async (targets: readonly AttentionItem[], mode: "done" | "accept") => {
      const actionable = targets.filter(isBatchCleanableItem);
      if (batchBusy || actionable.length === 0) return;
      setBatchBusy(true);
      const targetIds = actionable.map((it) => it.id);
      markOptimisticallyDismissedMany(targetIds);
      setSelectedIds((prev) => {
        if (prev.size === 0) return prev;
        const next = new Set(prev);
        for (const id of targetIds) next.delete(id);
        return next;
      });

      const byHost = new Map<
        string,
        {
          host: ReturnType<typeof resolveHost>;
          autoRunIds: string[];
          resultSequences: Record<string, number>;
          issueSequences: Record<string, number>;
          autoLinkedIssueIds: string[];
          triageIssueIds: string[];
          doneIssueIds: string[];
          previousIssueStates: Array<{
            id: string;
            status: Issue["status"];
            archived: boolean;
          }>;
        }
      >();

      for (const item of actionable) {
        const key = item.hostId;
        let bucket = byHost.get(key);
        if (!bucket) {
          bucket = {
            host: resolveHost(item.hostId, item.nodeId),
            autoRunIds: [],
            resultSequences: {},
            issueSequences: {},
            autoLinkedIssueIds: [],
            triageIssueIds: [],
            doneIssueIds: [],
            previousIssueStates: [],
          };
          byHost.set(key, bucket);
        }
        if (item.kind === "automation_run" && item.automationRun) {
          bucket.autoRunIds.push(item.automationRun.id);
          if (item.automationRun.execution?.resultSequence) {
            bucket.resultSequences[item.automationRun.id] = item.automationRun.execution.resultSequence;
          }
          for (const linked of item.linkedIssues ?? []) {
            if (linked.status === "triage" && !linked.archived && !linked.done) {
              if (mode === "accept") {
                bucket.autoLinkedIssueIds.push(linked.id);
              } else {
                bucket.triageIssueIds.push(linked.id);
                bucket.previousIssueStates.push({
                  id: linked.id,
                  status: linked.status,
                  archived: Boolean(linked.archived),
                });
              }
            }
          }
          onUnsnoozeLocal?.(item.id);
        } else if (item.kind === "work_item" && item.issue) {
          if (item.issue.execution?.resultSequence) {
            bucket.issueSequences[item.issue.id] = item.issue.execution.resultSequence;
          }
          bucket.previousIssueStates.push({
            id: item.issue.id,
            status: item.issue.status,
            archived: Boolean(item.issue.archived),
          });
          if (item.workReason === "triage") {
            bucket.triageIssueIds.push(item.issue.id);
          } else {
            bucket.doneIssueIds.push(item.issue.id);
          }
        }
      }

      try {
        await Promise.all(
          [...byHost.values()].map(async (bucket) => {
            if (bucket.autoRunIds.length > 0) {
              await batchSetAutomationRunsDone(
                bucket.host,
                bucket.autoRunIds,
                true,
                bucket.resultSequences,
                mode === "accept",
              );
            }
            for (const [ids, action] of [
              [bucket.triageIssueIds, mode === "accept" ? "accept" : "archive"],
              [bucket.doneIssueIds, mode === "accept" ? "accept" : "done"],
            ] as const) {
              if (!ids.length) continue;
              const result = await bucket.host.api<IssueBatchResult>(
                "/tasks/issues/batch",
                {
                  ids, action,
                  resultSequences: Object.keys(bucket.issueSequences).length ? bucket.issueSequences : undefined,
                } satisfies IssueBatchUpdate,
                "POST",
              );
              if (result.skipped) throw new Error(t("attentionInbox.partialUpdate"));
            }
            invalidateHostAttention(bucket.host);
          }),
        );

        const receiptLabel =
          mode === "accept"
            ? t("attentionInbox.receiptWorkAccepted")
            : t("attentionInbox.receiptMarkedHandled");
        for (const item of actionable) {
          handleResolvedItem(item, receiptLabel);
        }

        const undoBatch = async () => {
          clearOptimisticallyDismissedMany(targetIds);
          await Promise.all(
            [...byHost.values()].map(async (bucket) => {
              if (bucket.autoRunIds.length > 0) {
                await batchSetAutomationRunsDone(
                  bucket.host,
                  bucket.autoRunIds,
                  false,
                  bucket.resultSequences,
                );
              }
              if (bucket.autoLinkedIssueIds.length > 0) {
                await bucket.host.api(
                  "/tasks/issues/batch",
                  {
                    ids: bucket.autoLinkedIssueIds,
                    action: "unaccept",
                  } satisfies IssueBatchUpdate,
                  "POST",
                );
              }
              for (const prev of bucket.previousIssueStates) {
                if (mode === "accept" && prev.status === "triage") {
                  await bucket.host.api(
                    `/tasks/issues/${encodeURIComponent(prev.id)}`,
                    { action: "unaccept" } satisfies IssueUpdate,
                    "PATCH",
                  );
                } else {
                  await bucket.host.api(
                    `/tasks/issues/${encodeURIComponent(prev.id)}`,
                    {
                      status: prev.status,
                      archived: prev.archived,
                    } satisfies IssueUpdate,
                    "PATCH",
                  );
                }
              }
              invalidateHostAttention(bucket.host);
            }),
          );
          toast.success(
            t("attentionInbox.bulkUndoRestoredToast", {
              count: actionable.length,
            }),
          );
        };

        toast.success(
          mode === "accept"
            ? t("attentionInbox.bulkAcceptedToast", { count: actionable.length })
            : t("attentionInbox.bulkHandledToast", { count: actionable.length }),
          {
            duration: 8_000,
            action: {
              label: t("attentionInbox.bulkUndoAction"),
              onClick: () => {
                void undoBatch().catch((err) => toast.error(String(err)));
              },
            },
          },
        );
      } catch (err) {
        clearOptimisticallyDismissedMany(targetIds);
        for (const bucket of byHost.values()) invalidateHostAttention(bucket.host);
        toast.error(err instanceof Error ? err.message : String(err));
      } finally {
        setBatchBusy(false);
      }
    },
    [
      batchBusy,
      batchSetAutomationRunsDone,
      clearOptimisticallyDismissedMany,
      handleResolvedItem,
      invalidateHostAttention,
      markOptimisticallyDismissedMany,
      onUnsnoozeLocal,
      resolveHost,
      t,
    ],
  );

  const handleBatchSnooze = useCallback(
    async (targets: readonly AttentionItem[]) => {
      const actionable = targets.filter(isBatchCleanableItem);
      if (batchBusy || actionable.length === 0) return;
      setBatchBusy(true);
      const untilMs = computeSnoozePresetUntil("tomorrow", Date.now());
      const targetIds = actionable.map((it) => it.id);
      markOptimisticallyDismissedMany(targetIds);
      setSelectedIds((prev) => {
        if (prev.size === 0) return prev;
        const next = new Set(prev);
        for (const id of targetIds) next.delete(id);
        return next;
      });

      const byHost = new Map<
        string,
        {
          host: ReturnType<typeof resolveHost>;
          issueIds: string[];
          autoRunIds: string[];
          autoItemIds: string[];
        }
      >();
      const fallbackLocalAutoIds: string[] = [];

      for (const item of actionable) {
        let bucket = byHost.get(item.hostId);
        if (!bucket) {
          bucket = {
            host: resolveHost(item.hostId, item.nodeId),
            issueIds: [],
            autoRunIds: [],
            autoItemIds: [],
          };
          byHost.set(item.hostId, bucket);
        }
        if (item.kind === "work_item" && item.issue) {
          bucket.issueIds.push(item.issue.id);
        } else if (item.kind === "automation_run" && item.automationRun) {
          bucket.autoRunIds.push(item.automationRun.id);
          bucket.autoItemIds.push(item.id);
        } else if (item.kind === "automation_run") {
          fallbackLocalAutoIds.push(item.id);
          onSnoozeLocal?.(item.id, untilMs);
        }
      }

      try {
        await Promise.allSettled(
          [...byHost.values()].map(async (bucket) => {
            if (bucket.issueIds.length > 0) {
              await bucket.host.api(
                "/tasks/issues/batch",
                {
                  ids: bucket.issueIds,
                  action: "snooze",
                  snoozedUntil: untilMs,
                } satisfies IssueBatchUpdate,
                "POST",
              );
            }
            if (bucket.autoRunIds.length > 0) {
              try {
                await bucket.host.api(
                  "/tasks/automation-runs/batch",
                  {
                    ids: bucket.autoRunIds,
                    done: false,
                    snoozedUntil: untilMs,
                  } satisfies AutomationRunBatchUpdate,
                  "POST",
                );
                for (const id of bucket.autoItemIds) onUnsnoozeLocal?.(id);
              } catch {
                for (const id of bucket.autoItemIds) {
                  fallbackLocalAutoIds.push(id);
                  onSnoozeLocal?.(id, untilMs);
                }
              }
            }
            invalidateHostAttention(bucket.host);
          }),
        );

        const undoSnooze = async () => {
          clearOptimisticallyDismissedMany(targetIds);
          for (const id of fallbackLocalAutoIds) onUnsnoozeLocal?.(id);
          await Promise.allSettled(
            [...byHost.values()].map(async (bucket) => {
              if (bucket.issueIds.length > 0) {
                await bucket.host.api(
                  "/tasks/issues/batch",
                  {
                    ids: bucket.issueIds,
                    action: "unsnooze",
                  } satisfies IssueBatchUpdate,
                  "POST",
                );
              }
              if (bucket.autoRunIds.length > 0) {
                try {
                  await bucket.host.api(
                    "/tasks/automation-runs/batch",
                    {
                      ids: bucket.autoRunIds,
                      done: false,
                      snoozedUntil: 0,
                    } satisfies AutomationRunBatchUpdate,
                    "POST",
                  );
                } catch {
                  // Already cleared local fallback above.
                }
              }
              invalidateHostAttention(bucket.host);
            }),
          );
          toast.success(
            t("attentionInbox.bulkUndoRestoredToast", {
              count: actionable.length,
            }),
          );
        };

        toast.success(
          t("attentionInbox.bulkSnoozedToast", { count: actionable.length }),
          {
            duration: 8_000,
            action: {
              label: t("attentionInbox.bulkUndoAction"),
              onClick: () => {
                void undoSnooze();
              },
            },
          },
        );
      } catch (err) {
        clearOptimisticallyDismissedMany(targetIds);
        toast.error(err instanceof Error ? err.message : String(err));
      } finally {
        setBatchBusy(false);
      }
    },
    [
      batchBusy,
      clearOptimisticallyDismissedMany,
      invalidateHostAttention,
      markOptimisticallyDismissedMany,
      onSnoozeLocal,
      onUnsnoozeLocal,
      resolveHost,
      t,
    ],
  );

  const handleRowQuickAction = useCallback(
    async (item: AttentionItem) => {
      if (!item.online || !item.canControl || rowBusyId || batchBusy) return;
      setRowBusyId(item.id);
      const itemHost = resolveHost(item.hostId, item.nodeId);
      try {
        if (item.kind === "work_item" && item.issue) {
          const patch: IssueUpdate =
            item.workReason === "review"
              ? { done: true }
              : { action: "accept", snoozedUntil: 0 };
          await itemHost.api<Issue>(
            `/tasks/issues/${encodeURIComponent(item.issue.id)}`,
            { ...patch, resultSequence: item.issue.execution?.resultSequence },
            "PATCH",
          );
          invalidateHostAttention(itemHost);
          const summary =
            item.workReason === "review"
              ? t("attentionInbox.receiptWorkDone")
              : t("attentionInbox.receiptWorkAccepted");
          toast.success(summary);
          handleResolvedItem(item, summary);
        } else if (item.kind === "automation_run" && item.automationRun) {
          const linkedCount = item.linkedIssues?.length ?? 0;
          await resolveAutomationCard(itemHost, item.automationRun, linkedCount ? "accept" : undefined);
          onUnsnoozeLocal?.(item.id);
          invalidateHostAttention(itemHost);
          const summary =
            linkedCount > 0
              ? t("attentionInbox.receiptAutoAcceptedLinked", {
                  count: linkedCount,
                })
              : t("attentionInbox.receiptMarkedHandled");
          toast.success(summary);
          handleResolvedItem(item, summary);
        }
      } catch (err) {
        toast.error(err instanceof Error ? err.message : String(err));
      } finally {
        setRowBusyId(null);
      }
    },
    [
      batchBusy,
      handleResolvedItem,
      invalidateHostAttention,
      onUnsnoozeLocal,
      resolveHost,
      rowBusyId,
      t,
    ],
  );

  const handleRowQuickSnooze = useCallback(
    async (item: AttentionItem) => {
      if (!item.online || !item.canControl || rowBusyId || batchBusy) return;
      setRowBusyId(item.id);
      const untilMs = computeSnoozePresetUntil("tomorrow", Date.now());
      const itemHost = resolveHost(item.hostId, item.nodeId);
      try {
        if (item.kind === "work_item" && item.issue) {
          await itemHost.api<Issue>(
            `/tasks/issues/${encodeURIComponent(item.issue.id)}`,
            { snoozedUntil: untilMs } satisfies IssueUpdate,
            "PATCH",
          );
          invalidateHostAttention(itemHost);
        } else if (item.kind === "automation_run" && item.automationRun) {
          try {
            await itemHost.api(
              `/tasks/automation-runs/${encodeURIComponent(item.automationRun.id)}`,
              { snoozedUntil: untilMs },
              "PATCH",
            );
            onUnsnoozeLocal?.(item.id);
            invalidateHostAttention(itemHost);
          } catch {
            onSnoozeLocal?.(item.id, untilMs);
          }
        } else if (item.kind === "automation_run") {
          onSnoozeLocal?.(item.id, untilMs);
        }
        handleSnoozedItem(item);
        toast.success(t("attentionInbox.snoozedTomorrowToast"));
      } catch (err) {
        toast.error(err instanceof Error ? err.message : String(err));
      } finally {
        setRowBusyId(null);
      }
    },
    [
      batchBusy,
      handleSnoozedItem,
      invalidateHostAttention,
      onSnoozeLocal,
      resolveHost,
      rowBusyId,
      t,
    ],
  );

  const renderCard = (
    item: AttentionItem,
    surface: "floating" | "flat" | "drawer",
    isSnoozed = false,
  ) => {
    const itemHost = resolveHost(item.hostId, item.nodeId);
    const isRef =
      activeRefId === item.id ||
      (Boolean(originTarget) &&
        originTarget?.hostId === item.hostId &&
        Boolean(item.sessionId && originTarget.sessionId === item.sessionId));
    return (
      <HostProvider key={item.id} host={itemHost}>
        <DecisionStreamCard
          item={item}
          surface={surface}
          isSnoozed={isSnoozed}
          isReferenced={isRef}
          pendingInlineText={inlineTracked[item.id]?.sentText}
          inlineDraft={drafts[replyDraftKey(item)] ?? ""}
          setInlineDraft={(value) => changeDraft(replyDraftKey(item), value)}
          nowMs={nowMs}
          zh={zh}
          locale={i18n.language}
          secretaryAgentId={secretary?.agent.id}
          secretaryName={secretary?.agent.name}
          onResolved={handleResolvedItem}
          onSnoozed={handleSnoozedItem}
          onInlineReplySent={handleInlineReplySent}
          onSnoozeLocal={onSnoozeLocal}
          onUnsnoozeLocal={onUnsnoozeLocal}
          onAskLever={handleAskLever}
          onReadReport={(text) => {
            setReader({ title: item.sourceLabel || item.agentName, text });
            if (item.canControl && item.report && item.automationRun?.execution?.reportState === "unread") {
              updateReport.mutate({ hostId: item.hostId, report: item.report, keep: false });
            }
          }}
          onPeekOrigin={handlePeekOrigin}
          onOpenMemory={handleOpenMemory}
          onOpenWorks={onOpenWorks}
          onOpenAutomation={onOpenAutomation}
        />
      </HostProvider>
    );
  };

  const safeIndex = clampDeckIndex(dockIndex, visibleItems.length);
  const activeItem = visibleItems[safeIndex];
  const nextPeekItem = peekNextStackItem(visibleItems, safeIndex);
  const behindCount = Math.min(2, Math.max(0, visibleItems.length - 1));
  const hasPending = effectivePendingItems.length > 0;
  const isExpanded = hasPending && deckMode === "expanded";
  // In a short split pane, open the list from the header so the composer stays usable.
  const overlayDeck = !children || shortPane;
  const motionTransition = reducedMotion
    ? { duration: 0 }
    : { duration: 0.2, ease: SMOOTH_EASE };
  const quickTransition = reducedMotion
    ? { duration: 0 }
    : { duration: 0.16, ease: SMOOTH_EASE };

  const headerStatusText = !hasPending
    ? offlineHosts.length > 0
      ? t("attentionInbox.headerStatusOffline", {
          count: offlineHosts.length,
          defaultValue: "已连接主机已清空 · {{count}} 台远端离线",
        })
      : t("attentionInbox.headerStatusClear")
    : counts.agent > 0
      ? t("attentionInbox.headerStatusBlockers", {
          blockers: counts.agent,
          total: counts.total,
        })
      : t("attentionInbox.headerStatusPending", { count: counts.total });

  const railSummaryLabel =
    counts.agent > 0
      ? counts.total > counts.agent
        ? t("attentionInbox.stackBlockerTotal", {
            blockers: counts.agent,
            total: counts.total,
          })
        : t("attentionInbox.stackBlockerOnly", { count: counts.agent })
      : counts.total === 1
        ? t("attentionInbox.stackPendingSingle")
        : t("attentionInbox.stackPendingTotal", { count: counts.total });

  // Floating deck rendered inside Master's native floating composer dock slot
  const dockSlotContent = (
    <AnimatePresence initial={false} mode="wait">
      {!hasPending ? null : deckMode === "minimized" && activeItem ? (
        <motion.div
          key="master-deck-minimized"
          className="master-dock-min-wrap"
          initial={reducedMotion ? false : { opacity: 0, y: 8, scale: 0.96 }}
          animate={{ opacity: 1, y: 0, scale: 1 }}
          exit={reducedMotion ? undefined : { opacity: 0, y: 6, scale: 0.96 }}
          transition={quickTransition}
        >
          <button
            type="button"
            className="master-min-pill"
            data-has-blocker={counts.agent > 0 || undefined}
            title={t("attentionInbox.stackRestore")}
            onClick={() => setDeckMode("focused")}
          >
            <span
              className="master-min-pill-count"
              data-tone={counts.agent > 0 ? "attention" : undefined}
            >
              {counts.agent > 0 && (
                <span className="decision-live-dot" aria-hidden="true" />
              )}
              <span className="tabular-nums">{railSummaryLabel}</span>
            </span>
            <span className="decision-meta-sep" aria-hidden="true">
              ·
            </span>
            <span className="master-min-pill-title truncate">
              {activeItem.title}
            </span>
            <ChevronUp className="size-3.5 shrink-0 text-muted-foreground" />
          </button>
        </motion.div>
      ) : deckMode === "expanded" ? (
        <motion.div
          key="master-deck-expanded"
          className="master-dock-expanded-anchor"
          initial={reducedMotion ? false : { opacity: 0 }}
          animate={{ opacity: 1 }}
          exit={reducedMotion ? undefined : { opacity: 0 }}
          transition={quickTransition}
        >
          <motion.section
            className="master-expanded-wrap"
            role="region"
            aria-label={t("attentionInbox.pendingList")}
            initial={
              reducedMotion ? false : { opacity: 0, y: 14, scale: 0.985 }
            }
            animate={{ opacity: 1, y: 0, scale: 1 }}
            exit={
              reducedMotion ? undefined : { opacity: 0, y: 10, scale: 0.985 }
            }
            transition={motionTransition}
          >
            <div className="master-triage-panel">
              <div className="master-deck-head">
                <ToggleGroup
                  type="single"
                  variant="segmented"
                  size="sm"
                  value={domainFilter}
                  aria-label={t("attentionInbox.domainFilterLabel")}
                  onValueChange={(value) => {
                    if (
                      value === "all" ||
                      value === "agent" ||
                      value === "automation" ||
                      value === "works"
                    ) {
                      setDomainFilter(value);
                      setSelectedIds(new Set());
                      setLastSelectedId(null);
                      setDockIndex(0);
                    }
                  }}
                >
                  <ToggleGroupItem value="all">
                    <span className="tabular-nums">
                      {t("attentionInbox.domainAll", { count: counts.total })}
                    </span>
                  </ToggleGroupItem>
                  {(counts.agent > 0 || domainFilter === "agent") && (
                    <ToggleGroupItem value="agent" className="gap-1.5">
                      {counts.agent > 0 && (
                        <span
                          className="decision-live-dot text-(--status-attention)"
                          aria-hidden="true"
                        />
                      )}
                      <span className="tabular-nums">
                        {t("attentionInbox.domainAgent", {
                          count: counts.agent,
                        })}
                      </span>
                    </ToggleGroupItem>
                  )}
                  {(counts.automation > 0 || domainFilter === "automation") && (
                    <ToggleGroupItem value="automation">
                      <span className="tabular-nums">
                        {t("attentionInbox.domainAutomation", {
                          count: counts.automation,
                        })}
                      </span>
                    </ToggleGroupItem>
                  )}
                  {(counts.works > 0 || domainFilter === "works") && (
                    <ToggleGroupItem value="works">
                      <span className="tabular-nums">
                        {t("attentionInbox.domainWorks", {
                          count: counts.works,
                        })}
                      </span>
                    </ToggleGroupItem>
                  )}
                </ToggleGroup>

                <div className="master-deck-head-actions">
                  {visibleCleanableAsync.length > 0 && (
                    <>
                      <Button
                        type="button"
                        size="xs"
                        variant="ghost"
                        disabled={batchBusy}
                        onClick={() => {
                          if (allVisibleAsyncSelected) {
                            setSelectedIds(new Set());
                            setLastSelectedId(null);
                          } else {
                            setSelectedIds(new Set(orderedSelectableIds));
                            setLastSelectedId(
                              orderedSelectableIds[
                                orderedSelectableIds.length - 1
                              ] ?? null,
                            );
                          }
                        }}
                      >
                        <span className="tabular-nums">
                          {allVisibleAsyncSelected
                            ? t("attentionInbox.stackUnselectAll")
                            : t("attentionInbox.stackSelectAllAsync", {
                                count: visibleCleanableAsync.length,
                              })}
                        </span>
                      </Button>
                      <Button
                        type="button"
                        size="xs"
                        variant="outline"
                        disabled={batchBusy}
                        onClick={() =>
                          void handleBatchClear(visibleCleanableAsync, "done")
                        }
                      >
                        {batchBusy && (
                          <LoaderCircle className="size-3 animate-spin motion-reduce:animate-none" />
                        )}
                        <span className="tabular-nums">
                          {t("attentionInbox.stackClearVisible", {
                            count: visibleCleanableAsync.length,
                          })}
                        </span>
                      </Button>
                    </>
                  )}
                  <Button
                    type="button"
                    size="xs"
                    variant="secondary"
                    onClick={() => setDeckMode("focused")}
                  >
                    <ChevronDown className="size-3.5" />
                    <span>{t("attentionInbox.stackCollapse")}</span>
                  </Button>
                </div>
              </div>

              <div className="master-deck-list">
                {visibleBlockers.length > 0 && (
                  <div className="master-triage-section">
                    <div className="master-triage-section-head">
                      <span
                        className="master-triage-section-title tabular-nums"
                        data-tone="attention"
                      >
                        <span
                          className="decision-live-dot"
                          aria-hidden="true"
                        />
                        <span>
                          {t("attentionInbox.triageBlockerHeading", {
                            count: visibleBlockers.length,
                          })}
                        </span>
                      </span>
                      <span className="master-triage-section-hint">
                        {t("attentionInbox.triageBlockerHint")}
                      </span>
                    </div>
                    <AnimatePresence initial={false} mode="popLayout">
                      {visibleBlockers.map((item) => (
                        <motion.div
                          key={item.id}
                          layout={reducedMotion ? false : "position"}
                          initial={
                            reducedMotion
                              ? false
                              : { opacity: 0, y: 6, scale: 0.99 }
                          }
                          animate={{ opacity: 1, y: 0, scale: 1 }}
                          exit={
                            reducedMotion
                              ? undefined
                              : { opacity: 0, y: -6, scale: 0.98 }
                          }
                          transition={motionTransition}
                          className="master-deck-flat-slot"
                        >
                          {renderCard(item, "flat")}
                        </motion.div>
                      ))}
                    </AnimatePresence>
                  </div>
                )}

                {visibleAsyncItems.length > 0 && (
                  <div className="master-triage-section">
                    <div className="master-triage-section-head">
                      <span className="master-triage-section-title tabular-nums">
                        {t("attentionInbox.triageAsyncHeading", {
                          count: visibleAsyncItems.length,
                        })}
                      </span>
                      {visibleReportOrFailedItems.length > 0 &&
                        visibleReportOrFailedItems.length <
                          visibleCleanableAsync.length && (
                          <Button
                            type="button"
                            size="xs"
                            variant="ghost"
                            disabled={batchBusy}
                            onClick={() =>
                              void handleBatchClear(
                                visibleReportOrFailedItems,
                                "done",
                              )
                            }
                          >
                            <span className="tabular-nums">
                              {t("attentionInbox.stackClearReports", {
                                count: visibleReportOrFailedItems.length,
                              })}
                            </span>
                          </Button>
                        )}
                    </div>
                    <AnimatePresence initial={false} mode="popLayout">
                      {visibleAsyncItems.map((item) => {
                        const isChecked = selectedIds.has(item.id);
                        const isRowExpanded = expandedRowId === item.id;
                        const canSelect = isBatchCleanableItem(item);
                        const pill = pillInfoForItem(item, t);
                        const waitText = formatWaitDuration(
                          item.createdAtMs,
                          nowMs,
                          zh,
                        );
                        const isRowBusy = rowBusyId === item.id || batchBusy;
                        const quickLabel =
                          item.kind === "automation_run" &&
                          (item.linkedIssues?.length ?? 0) === 0 &&
                          (item.effectiveStatus || item.automationRun?.status) !==
                            "failed"
                            ? t("attentionInbox.actionMarkHandled")
                            : acceptLabelForItem(item, t);
                        return (
                          <motion.div
                            key={item.id}
                            layout={reducedMotion ? false : "position"}
                            initial={
                              reducedMotion
                                ? false
                                : { opacity: 0, y: 6, scale: 0.99 }
                            }
                            animate={{ opacity: 1, y: 0, scale: 1 }}
                            exit={
                              reducedMotion
                                ? undefined
                                : { opacity: 0, y: -6, scale: 0.98 }
                            }
                            transition={motionTransition}
                            className="master-triage-row"
                            data-selected={isChecked || undefined}
                            data-expanded={isRowExpanded || undefined}
                          >
                            <div
                              className="master-triage-row-line"
                              role="button"
                              tabIndex={0}
                              aria-expanded={isRowExpanded}
                              onClick={() =>
                                setExpandedRowId((cur) =>
                                  cur === item.id ? null : item.id,
                                )
                              }
                              onKeyDown={(event) => {
                                if (
                                  event.key === "Enter" ||
                                  event.key === " "
                                ) {
                                  event.preventDefault();
                                  setExpandedRowId((cur) =>
                                    cur === item.id ? null : item.id,
                                  );
                                }
                              }}
                            >
                              <button
                                type="button"
                                className="master-triage-checkbox"
                                role="checkbox"
                                aria-checked={isChecked}
                                aria-label={t("attentionInbox.triageSelectRow")}
                                data-checked={isChecked || undefined}
                                disabled={!canSelect || batchBusy}
                                onClick={(event) => {
                                  event.stopPropagation();
                                  const res = toggleRangeSelection({
                                    selectedIds,
                                    targetId: item.id,
                                    lastSelectedId,
                                    orderedSelectableIds,
                                    shiftKey: event.shiftKey,
                                  });
                                  setSelectedIds(res.next);
                                  setLastSelectedId(res.lastSelectedId);
                                }}
                              >
                                {isChecked && <Check className="size-3" />}
                              </button>
                              {item.agent && (
                                <AgentAvatar agent={item.agent} size="xs" />
                              )}
                              <div className="master-triage-row-main">
                                <div className="master-triage-row-top">
                                  <span
                                    className="decision-status-inline"
                                    data-tone={pill.tone}
                                  >
                                    {pill.label}
                                  </span>
                                  <span
                                    className="master-triage-row-title truncate"
                                    title={item.title}
                                  >
                                    {item.title}
                                  </span>
                                </div>
                                <div className="master-triage-row-sub">
                                  <span className="truncate">
                                    {item.sourceLabel &&
                                    item.sourceLabel !== item.agentName
                                      ? `${item.agentName} · ${item.sourceLabel}`
                                      : item.agentName}
                                  </span>
                                  {waitText && (
                                    <>
                                      <span
                                        className="decision-meta-sep"
                                        aria-hidden="true"
                                      >
                                        ·
                                      </span>
                                      <span className="shrink-0 tabular-nums">
                                        {waitText}
                                      </span>
                                    </>
                                  )}
                                </div>
                              </div>
                              <div
                                className="master-triage-row-actions"
                                onClick={(event) => event.stopPropagation()}
                              >
                                {canSelect && (
                                  <>
                                    <Button
                                      type="button"
                                      size="xs"
                                      variant="outline"
                                      className="rounded-full"
                                      disabled={isRowBusy}
                                      onClick={() =>
                                        void handleRowQuickAction(item)
                                      }
                                    >
                                      {rowBusyId === item.id ? (
                                        <LoaderCircle className="size-3 animate-spin motion-reduce:animate-none" />
                                      ) : (
                                        <Check className="size-3" />
                                      )}
                                      <span>{quickLabel}</span>
                                    </Button>
                                    <Button
                                      type="button"
                                      size="icon-xs"
                                      variant="ghost"
                                      className="rounded-full"
                                      title={t("attentionInbox.actionSnooze")}
                                      aria-label={t(
                                        "attentionInbox.actionSnooze",
                                      )}
                                      disabled={isRowBusy}
                                      onClick={() =>
                                        void handleRowQuickSnooze(item)
                                      }
                                    >
                                      <Clock className="size-3.5" />
                                    </Button>
                                  </>
                                )}
                                <span
                                  className="inline-flex size-5 items-center justify-center text-muted-foreground"
                                  aria-hidden="true"
                                >
                                  {isRowExpanded ? (
                                    <ChevronDown className="size-3.5" />
                                  ) : (
                                    <ChevronRight className="size-3.5" />
                                  )}
                                </span>
                              </div>
                            </div>
                            {isRowExpanded && (
                              <div className="master-triage-row-detail">
                                {renderCard(item, "flat")}
                              </div>
                            )}
                          </motion.div>
                        );
                      })}
                    </AnimatePresence>
                  </div>
                )}
              </div>

              {selectedItems.length > 0 && (
                <div className="master-bulk-bar" role="toolbar">
                  <span className="master-bulk-bar-count tabular-nums">
                    {t("attentionInbox.bulkSelectedCount", {
                      count: selectedItems.length,
                    })}
                  </span>
                  <div className="master-bulk-bar-actions">
                    {selectedHasTriageWorks && (
                      <button
                        type="button"
                        className="master-bulk-btn"
                        disabled={batchBusy}
                        onClick={() =>
                          void handleBatchClear(selectedItems, "accept")
                        }
                      >
                        <Check className="size-3" />
                        <span>{t("attentionInbox.bulkAcceptWorks")}</span>
                      </button>
                    )}
                    <button
                      type="button"
                      className="master-bulk-btn"
                      disabled={batchBusy}
                      onClick={() =>
                        void handleBatchClear(selectedItems, "done")
                      }
                    >
                      <Check className="size-3" />
                      <span>{t("attentionInbox.bulkMarkHandled")}</span>
                    </button>
                    <button
                      type="button"
                      className="master-bulk-btn"
                      disabled={batchBusy}
                      onClick={() => void handleBatchSnooze(selectedItems)}
                    >
                      <Clock className="size-3" />
                      <span>{t("attentionInbox.bulkSnooze")}</span>
                    </button>
                    <button
                      type="button"
                      className="master-bulk-btn"
                      disabled={batchBusy}
                      onClick={() => {
                        setSelectedIds(new Set());
                        setLastSelectedId(null);
                      }}
                    >
                      <span>{t("attentionInbox.bulkCancel")}</span>
                    </button>
                  </div>
                </div>
              )}
            </div>
          </motion.section>
        </motion.div>
      ) : activeItem ? (
        <motion.div
          key="master-deck-focused"
          className="master-dock-focused-wrap"
          initial={reducedMotion ? false : { opacity: 0, y: 12, scale: 0.985 }}
          animate={{ opacity: 1, y: 0, scale: 1 }}
          exit={reducedMotion ? undefined : { opacity: 0, y: 10, scale: 0.98 }}
          transition={motionTransition}
        >
          <div className="master-rail">
            <div className="master-rail-left">
              <button
                type="button"
                className="master-rail-pill"
                data-tone={counts.agent > 0 ? "attention" : undefined}
                title={
                  counts.total > 1
                    ? t("attentionInbox.stackExpandAllTitle", {
                        count: counts.total,
                      })
                    : undefined
                }
                onClick={() => {
                  if (counts.total > 1) setDeckMode("expanded");
                }}
              >
                {counts.agent > 0 && (
                  <span className="decision-live-dot" aria-hidden="true" />
                )}
                <span className="tabular-nums">{railSummaryLabel}</span>
              </button>
              {allCleanableAsync.length >= 2 && (
                <button
                  type="button"
                  className="master-rail-btn"
                  disabled={batchBusy}
                  onClick={() =>
                    void handleBatchClear(allCleanableAsync, "done")
                  }
                >
                  {batchBusy && (
                    <LoaderCircle className="size-3 animate-spin motion-reduce:animate-none" />
                  )}
                  <span className="tabular-nums">
                    {t("attentionInbox.stackClearAsync", {
                      count: allCleanableAsync.length,
                    })}
                  </span>
                </button>
              )}
            </div>

            <div className="master-rail-right">
              {visibleItems.length > 1 && (
                <div className="master-rail-pager tabular-nums">
                  <button
                    type="button"
                    className="master-rail-pager-btn"
                    aria-label={t("attentionInbox.stackPrev")}
                    title={t("attentionInbox.stackPrev")}
                    onClick={() => {
                      setSlideDir(-1);
                      setDockIndex((prev) =>
                        stepDeckIndex(prev, -1, visibleItems.length),
                      );
                    }}
                  >
                    <ChevronLeft className="size-3.5" />
                  </button>
                  <span className="master-rail-pager-label">
                    {safeIndex + 1}/{visibleItems.length}
                  </span>
                  <button
                    type="button"
                    className="master-rail-pager-btn"
                    aria-label={t("attentionInbox.stackNext")}
                    title={t("attentionInbox.stackNext")}
                    onClick={() => {
                      setSlideDir(1);
                      setDockIndex((prev) =>
                        stepDeckIndex(prev, 1, visibleItems.length),
                      );
                    }}
                  >
                    <ChevronRight className="size-3.5" />
                  </button>
                </div>
              )}

              {counts.total > 1 && (
                <button
                  type="button"
                  className="master-rail-btn"
                  title={t("attentionInbox.stackExpandAllTitle", {
                    count: counts.total,
                  })}
                  onClick={() => setDeckMode("expanded")}
                >
                  <Layers className="size-3" />
                  <span>{t("attentionInbox.stackExpand")}</span>
                </button>
              )}

              <button
                type="button"
                className="master-rail-btn is-icon"
                aria-label={t("attentionInbox.stackMinimize")}
                title={t("attentionInbox.stackMinimize")}
                onClick={() => setDeckMode("minimized")}
              >
                <ChevronDown className="size-3.5" />
              </button>
            </div>
          </div>

          <div
            className="master-stack-scene"
            data-behind={behindCount}
          >
            <AnimatePresence initial={false}>
              {behindCount >= 2 && (
                <motion.div
                  key="peek-layer-2"
                  className="master-peek-layer is-layer-2"
                  aria-hidden="true"
                  initial={reducedMotion ? false : { opacity: 0, y: 6 }}
                  animate={{ opacity: 0.72, y: 0 }}
                  exit={reducedMotion ? undefined : { opacity: 0, y: 6 }}
                  transition={quickTransition}
                  onClick={() => setDeckMode("expanded")}
                />
              )}
              {behindCount >= 1 && nextPeekItem && (
                <motion.button
                  key="peek-layer-1"
                  type="button"
                  className="master-peek-layer is-layer-1"
                  title={t("attentionInbox.stackExpandAllTitle", {
                    count: counts.total,
                  })}
                  initial={reducedMotion ? false : { opacity: 0, y: 6 }}
                  animate={{ opacity: 1, y: 0 }}
                  exit={reducedMotion ? undefined : { opacity: 0, y: 6 }}
                  transition={quickTransition}
                  onClick={() => setDeckMode("expanded")}
                >
                  <span className="master-peek-left">
                    {nextPeekItem.agent && (
                      <AgentAvatar agent={nextPeekItem.agent} size="xs" />
                    )}
                    <span className="truncate">{nextPeekItem.title}</span>
                  </span>
                  <span className="master-peek-right tabular-nums">
                    <span>
                      {counts.total > 2
                        ? t("attentionInbox.stackPeekMore", {
                            count: counts.total - 1,
                          })
                        : t("attentionInbox.stackPeekNext")}
                    </span>
                    <ChevronUp className="size-3" />
                  </span>
                </motion.button>
              )}
            </AnimatePresence>

            <SmoothStackHeight
              reducedMotion={reducedMotion}
              className="master-stack-height-frame"
            >
              <AnimatePresence
                initial={false}
                mode="popLayout"
                custom={slideDir}
              >
                <motion.div
                  key={activeItem.id}
                  custom={slideDir}
                  initial={
                    reducedMotion
                      ? false
                      : { opacity: 0, y: slideDir > 0 ? 8 : -6, scale: 0.985 }
                  }
                  animate={{ opacity: 1, y: 0, scale: 1 }}
                  exit={
                    reducedMotion
                      ? undefined
                      : { opacity: 0, y: -10, scale: 0.975 }
                  }
                  transition={motionTransition}
                  className="master-float-card-motion"
                >
                  {renderCard(activeItem, "floating")}
                </motion.div>
              </AnimatePresence>
            </SmoothStackHeight>
          </div>
        </motion.div>
      ) : null}
    </AnimatePresence>
  );

  // Soft frosted veil inside Master's chat viewport when flattened stack is expanded
  const dockBackdrop = (
    <AnimatePresence initial={false}>
      {isExpanded && (
        <motion.div
          key="master-expand-veil"
          className="master-expand-veil"
          role="button"
          tabIndex={-1}
          aria-label={t("attentionInbox.stackBackdropClose")}
          initial={reducedMotion ? false : { opacity: 0 }}
          animate={{ opacity: 1 }}
          exit={reducedMotion ? undefined : { opacity: 0 }}
          transition={quickTransition}
          onClick={() => setDeckMode("focused")}
        />
      )}
    </AnimatePresence>
  );

  const memoryModalHost = memoryModal
    ? resolveHost(memoryModal.hostId)
    : undefined;
  const totalHistoryCount = snoozedItems.length + resolved.length;
  const orphanDrafts = Object.entries(drafts).filter(([key]) =>
    !items.some((item) => replyDraftKey(item) === key) &&
    !snoozedItems.some((item) => replyDraftKey(item) === key),
  );

  return (
    <DecisionContextActiveProvider value={active}>
    <section
      ref={inboxRef}
      className="attention-inbox-page"
      data-deck-mode={hasPending ? deckMode : "clear"}
      aria-label={t("attentionInbox.title")}
    >
      <header className="attention-inbox-topbar">
        <div className="attention-inbox-topbar-left">
          <h2 className="attention-inbox-heading">
            {secretary ? (
              <AgentAvatar agent={secretary.agent} size="sm" />
            ) : (
              <Inbox className="size-4" aria-hidden="true" />
            )}
            <span className="truncate" title={secretary?.agent.name}>
              {secretary?.agent.name || t("attentionInbox.title")}
            </span>
          </h2>
          {masterStatus && <MasterStatus status={masterStatus} />}
          {(hasPending || !masterStatus) && (
            <button
              type="button"
              className="master-header-status"
              data-clickable={hasPending || undefined}
              data-tone={counts.agent > 0 ? "attention" : undefined}
              aria-expanded={isExpanded}
              disabled={!hasPending}
              onClick={() => {
                if (!hasPending) return;
                setDeckMode((prev) =>
                  prev === "expanded"
                    ? "focused"
                    : counts.total > 1 || overlayDeck
                      ? "expanded"
                      : "focused",
                );
              }}
            >
              {counts.agent > 0 && (
                <span className="decision-live-dot" aria-hidden="true" />
              )}
              <span className="truncate tabular-nums">{headerStatusText}</span>
            </button>
          )}
        </div>

        <div className="attention-inbox-topbar-right">
          <button
            type="button"
            className="master-topbar-ghost-btn"
            data-active={historyOpen || undefined}
            onClick={() => {
              setOriginTarget(undefined);
              setHistoryTab(
                snoozedItems.length > 0 || resolved.length === 0
                  ? legacyMasterChats.length > 0 && snoozedItems.length === 0
                    ? "chats"
                    : "snoozed"
                  : "done",
              );
              setHistoryOpen((prev) => !prev);
            }}
          >
            <History className="size-3.5" />
            <span className="master-history-label tabular-nums">
              {totalHistoryCount > 0
                ? t("attentionInbox.historyButton", {
                    snoozed: snoozedItems.length,
                    done: resolved.length,
                  })
                : t("attentionInbox.historyButtonShort")}
            </span>
          </button>
          {hasMasterPad && (
            <MasterTasksFloat
              host={padSummary.host}
              masterChatId={masterChatId}
              activeItems={padSummary.activeItems}
              doneItems={padSummary.doneItems}
              waitingCount={padSummary.waitingCount}
              compact={compactPad}
              active={active}
              columnSlot={padColumn}
              activeSideSessionId={activeSideSessionId}
              onOpenSideItem={onOpenMasterSideItem}
              onMarkRead={onMarkMasterRead}
            />
          )}
        </div>
      </header>
      {offlineHosts.length > 0 && (
        <div
          className="attention-offline-strip"
          role="status"
          aria-live="polite"
        >
          <span className="inline-flex items-center gap-1.5 font-medium text-foreground">
            <WifiOff className="size-3.5 shrink-0 text-muted-foreground" />
            <span className="tabular-nums">
              {t("attentionInbox.offlineHostsBanner", {
                count: offlineHosts.length,
                defaultValue: "{{count}} 台远端主机离线（状态未计入清零）",
              })}
            </span>
          </span>
          {offlineHosts.map((oh) => {
            const syncIso = oh.lastSyncedAt || oh.lastSeenAt;
            const syncMs = syncIso ? Date.parse(syncIso) : 0;
            const syncAge =
              syncMs > 0 ? formatWaitDuration(syncMs, nowMs, zh) : "";
            const stage = (oh.disconnectStage ?? "").trim().toLowerCase();
            const stageHint =
              stage === "ssh_unreachable"
                ? t("attentionInbox.offlineReasonSsh", {
                    defaultValue: "SSH 隧道已断开",
                  })
                : stage === "host_offline"
                  ? t("attentionInbox.offlineReasonHostOffline", {
                      defaultValue: "远端节点未启动",
                    })
                  : "";
            const showWake =
              Boolean(oh.canWakeSsh) &&
              oh.accessMode !== "ssh" &&
              Boolean(onWakeHostSSH);
            const chipTitle = oh.disconnectReason || stageHint || undefined;
            return (
              <span
                key={oh.hostId}
                className="attention-offline-chip"
                title={chipTitle}
              >
                <span className="font-medium">{oh.name}</span>
                {stageHint && (
                  <span className="text-muted-foreground">· {stageHint}</span>
                )}
                {syncAge && (
                  <span className="text-muted-foreground tabular-nums">
                    {t("attentionInbox.lastSyncedAge", {
                      age: syncAge,
                      defaultValue: "最后同步 {{age}}",
                    })}
                  </span>
                )}
                {oh.cachedPendingCount > 0 && (
                  <span className="text-muted-foreground tabular-nums">
                    ·{" "}
                    {t("attentionInbox.offlineCachedCount", {
                      count: oh.cachedPendingCount,
                      defaultValue: "{{count}} 条离线缓存",
                    })}
                  </span>
                )}
                {showWake && onWakeHostSSH && (
                  <button
                    type="button"
                    className="inline-flex items-center gap-0.5 rounded px-1 text-[11px] font-medium text-foreground underline-offset-2 hover:underline focus-visible:bg-control-focus focus-visible:underline focus-visible:outline-none"
                    onClick={() => void onWakeHostSSH(oh.hostId)}
                  >
                    <Terminal className="size-2.5" />
                    <span>
                      {t("common.wake", { defaultValue: "唤醒" })}
                    </span>
                  </button>
                )}
                {onReconnectHost && (
                  <button
                    type="button"
                    className="inline-flex items-center gap-0.5 rounded px-1 text-[11px] font-medium text-foreground underline-offset-2 hover:underline focus-visible:bg-control-focus focus-visible:underline focus-visible:outline-none"
                    onClick={() => void onReconnectHost(oh.hostId)}
                  >
                    <RefreshCw className="size-2.5" />
                    <span>
                      {t("common.reconnect", { defaultValue: "重连" })}
                    </span>
                  </button>
                )}
              </span>
            );
          })}
        </div>
      )}
      {orphanDrafts.length > 0 && (
        <div className="max-h-36 overflow-auto border-b px-4 py-2">
          <p className="text-xs text-muted-foreground">{t("attentionInbox.savedDraft")}</p>
          {orphanDrafts.map(([key, text]) => (
            <div key={key} className="mt-1 flex items-center gap-2">
              <Input readOnly value={text} aria-label={t("attentionInbox.savedDraft")}
                onFocus={(event) => event.currentTarget.select()} />
              <Button size="icon" variant="ghost" aria-label={t("common.close")}
                onClick={() => changeDraft(key, "")}><X className="size-4" /></Button>
            </div>
          ))}
        </div>
      )}

      <div className="master-main-stage">
        <div className="master-stage-body">
          <div className="master-chat-column">
            <ComposerDockSlotProvider
              content={overlayDeck ? null : dockSlotContent}
              backdrop={overlayDeck ? null : dockBackdrop}
            >
              <div
                className="secretary-native-host"
                inert={overlayDeck && isExpanded}
              >
                {children}
              </div>
            </ComposerDockSlotProvider>
            {(!children || (shortPane && isExpanded)) && (
              <div className="master-standalone-inbox">{dockSlotContent}</div>
            )}
            {hasMasterPad && (
              <div ref={setPadColumn} className="master-pad-float" />
            )}
          </div>
        </div>

        <AnimatePresence initial={false}>
          {originTarget && (
            <motion.div
              key="origin-drawer-backdrop"
              className="master-drawer-backdrop"
              initial={reducedMotion ? false : { opacity: 0 }}
              animate={{ opacity: 1 }}
              exit={reducedMotion ? undefined : { opacity: 0 }}
              transition={quickTransition}
              onClick={() => setOriginTarget(undefined)}
            >
              <motion.aside
                className="master-side-drawer is-origin"
                role="dialog"
                aria-label={t("attentionInbox.originDrawerTitle", {
                  name: originTarget.agentName,
                })}
                initial={reducedMotion ? false : { x: 28, opacity: 0 }}
                animate={{ x: 0, opacity: 1 }}
                exit={reducedMotion ? undefined : { x: 24, opacity: 0 }}
                transition={motionTransition}
                onClick={(event) => event.stopPropagation()}
              >
                <div className="master-drawer-head">
                  <div className="master-drawer-title">
                    {originTarget.agent && (
                      <AgentAvatar agent={originTarget.agent} size="sm" />
                    )}
                    <div className="min-w-0">
                      <div className="truncate text-sm font-semibold text-foreground">
                        {t("attentionInbox.originDrawerTitle", {
                          name: originTarget.agentName,
                        })}
                      </div>
                      <div className="truncate text-xs text-muted-foreground">
                        {originTarget.topicTitle}
                      </div>
                    </div>
                  </div>
                  <div className="flex shrink-0 items-center gap-1.5">
                    {(originTarget.chatId || originTarget.agentId) && (
                      <Button
                        type="button"
                        variant="outline"
                        size="xs"
                        className="gap-1"
                        onClick={() =>
                          onOpenConversation({
                            hostId: originTarget.hostId,
                            nodeId: originTarget.nodeId,
                            agentId: originTarget.agentId,
                            chatId: originTarget.chatId,
                            topicId: originTarget.topicId,
                          })
                        }
                      >
                        <span>{t("attentionInbox.openFullConversation")}</span>
                        <ArrowUpRight className="size-3" />
                      </Button>
                    )}
                    <Button
                      type="button"
                      variant="ghost"
                      size="icon-xs"
                      aria-label={t("common.close")}
                      onClick={() => setOriginTarget(undefined)}
                    >
                      <X className="size-4" />
                    </Button>
                  </div>
                </div>
                <div className="secretary-native-host">
                  {renderOrigin(originTarget)}
                </div>
              </motion.aside>
            </motion.div>
          )}
        </AnimatePresence>

        <AnimatePresence initial={false}>
          {historyOpen && (
            <motion.div
              key="history-drawer-backdrop"
              className="master-drawer-backdrop"
              initial={reducedMotion ? false : { opacity: 0 }}
              animate={{ opacity: 1 }}
              exit={reducedMotion ? undefined : { opacity: 0 }}
              transition={quickTransition}
              onClick={() => setHistoryOpen(false)}
            >
              <motion.aside
                className="master-side-drawer"
                role="dialog"
                aria-label={t("attentionInbox.historyDrawerTitle")}
                initial={reducedMotion ? false : { x: 28, opacity: 0 }}
                animate={{ x: 0, opacity: 1 }}
                exit={reducedMotion ? undefined : { x: 24, opacity: 0 }}
                transition={motionTransition}
                onClick={(event) => event.stopPropagation()}
              >
                <div className="master-drawer-head">
                  <div className="master-drawer-title">
                    <History className="size-4 text-muted-foreground" />
                    <span className="text-sm font-semibold text-foreground">
                      {t("attentionInbox.historyDrawerTitle")}
                    </span>
                  </div>
                  <Button
                    type="button"
                    variant="ghost"
                    size="icon-xs"
                    aria-label={t("common.close")}
                    onClick={() => setHistoryOpen(false)}
                  >
                    <X className="size-4" />
                  </Button>
                </div>

                <div className="master-drawer-tabs">
                  <ToggleGroup
                    type="single"
                    variant="segmented"
                    size="sm"
                    className="w-full"
                    value={historyTab}
                    onValueChange={(value) => {
                      if (
                        value === "snoozed" ||
                        value === "done" ||
                        value === "chats"
                      ) {
                        setHistoryTab(value);
                      }
                    }}
                  >
                    <ToggleGroupItem value="snoozed" className="flex-1">
                      <span className="tabular-nums">
                        {snoozedItems.length > 0
                          ? t("attentionInbox.tabSnoozedCount", {
                              count: snoozedItems.length,
                            })
                          : t("attentionInbox.tabSnoozed")}
                      </span>
                    </ToggleGroupItem>
                    <ToggleGroupItem value="done" className="flex-1">
                      <span className="tabular-nums">
                        {resolved.length > 0
                          ? t("attentionInbox.tabDoneCount", {
                              count: resolved.length,
                            })
                          : t("attentionInbox.tabDone")}
                      </span>
                    </ToggleGroupItem>
                    {legacyMasterChats.length > 0 && (
                      <ToggleGroupItem value="chats" className="flex-1">
                        <span className="tabular-nums">
                          {t("masterPad.legacyChatsTab")} (
                          {legacyMasterChats.length})
                        </span>
                      </ToggleGroupItem>
                    )}
                  </ToggleGroup>
                </div>

                <div className="master-drawer-body">
                  {historyTab === "chats" ? (
                    legacyMasterChats.length === 0 ? (
                      <Empty className="py-12">
                        <EmptyMedia variant="icon">
                          <MessageSquare />
                        </EmptyMedia>
                        <EmptyTitle>
                          {t("masterPad.legacyChatsEmpty")}
                        </EmptyTitle>
                      </Empty>
                    ) : (
                      <div className="flex flex-col gap-2">
                        <p className="px-1 text-xs text-muted-foreground">
                          {t("masterPad.legacyChatsHint")}
                        </p>
                        {legacyMasterChats.map((chat) => (
                          <button
                            key={chat.id}
                            type="button"
                            className="flex w-full items-center justify-between gap-2 rounded-xl border border-(--surface-border) bg-(--panel-background) px-3 py-2.5 text-left transition-colors hover:bg-control-hover"
                            onClick={() => {
                              setHistoryOpen(false);
                              onOpenLegacyChat?.(chat);
                            }}
                          >
                            <span className="min-w-0 flex-1 truncate text-xs font-medium text-foreground">
                              {displayChatTitle(chat, t)}
                            </span>
                            <ArrowUpRight className="size-3.5 shrink-0 text-muted-foreground" />
                          </button>
                        ))}
                      </div>
                    )
                  ) : historyTab === "snoozed" ? (
                    snoozedItems.length === 0 ? (
                      <Empty className="py-12">
                        <EmptyMedia variant="icon">
                          <Clock />
                        </EmptyMedia>
                        <EmptyTitle>
                          {t("attentionInbox.emptySnoozedTitle")}
                        </EmptyTitle>
                        <EmptyDescription>
                          {t("attentionInbox.emptySnoozedDesc")}
                        </EmptyDescription>
                      </Empty>
                    ) : (
                      snoozedItems.map((item) =>
                        renderCard(item, "drawer", true),
                      )
                    )
                  ) : resolved.length === 0 ? (
                    <Empty className="py-12">
                      <EmptyMedia variant="icon">
                        <Check />
                      </EmptyMedia>
                      <EmptyTitle>
                        {t("attentionInbox.emptyDoneTitle")}
                      </EmptyTitle>
                      <EmptyDescription>
                        {t("attentionInbox.emptyDoneDescription")}
                      </EmptyDescription>
                    </Empty>
                  ) : (
                    resolved.map((entry) => (
                      <article
                        key={entry.id}
                        className="decision-card"
                        data-surface="drawer"
                      >
                        <div className="decision-card-head">
                          <div className="decision-card-meta">
                            {entry.agent && (
                              <AgentAvatar agent={entry.agent} size="xs" />
                            )}
                            <strong className="text-xs font-semibold">
                              {entry.agentName}
                            </strong>
                            <span
                              className="decision-pill"
                              data-tone="positive"
                            >
                              {entry.summary}
                            </span>
                            {entry.isRemote && entry.nodeName && (
                              <span className="decision-pill">
                                <Laptop className="size-3" />
                                <span>{entry.nodeName}</span>
                              </span>
                            )}
                          </div>
                          {entry.resolvedAtMs !== undefined && (
                            <span className="decision-card-time">
                              {formatWaitDuration(entry.resolvedAtMs, nowMs, zh)}
                            </span>
                          )}
                        </div>
                        <h3 className="decision-card-title">{entry.title}</h3>
                        {entry.tuning && (
                          <div className="tune-receipt-box">
                            {entry.tuning.sent && (
                              <strong className="text-foreground">
                                ✓ {t("attentionInbox.rejectTuneReceiptTitle")}
                              </strong>
                            )}
                            <span className="whitespace-pre-wrap break-words text-muted-foreground">
                              {entry.tuning.detail}
                            </span>
                          </div>
                        )}
                        {entry.chatId && (
                          <div className="decision-card-footer">
                            {entry.report && entry.hostId && (
                              <Button
                                size="xs"
                                variant="ghost"
                                disabled={updateReport.isPending}
                                onClick={() => updateReport.mutate({
                                  hostId: entry.hostId!, report: entry.report!, keep: true,
                                })}
                              >
                                {t("attentionInbox.readLater")}
                              </Button>
                            )}
                            <span className="truncate text-xs text-muted-foreground">
                              {entry.topicTitle}
                            </span>
                            <Button
                              type="button"
                              size="xs"
                              variant="outline"
                              onClick={() => {
                                setHistoryOpen(false);
                                onOpenConversation({
                                  hostId: entry.hostId,
                                  nodeId: entry.nodeId,
                                  agentId: entry.agentId,
                                  chatId: entry.chatId,
                                  topicId: entry.topicId,
                                });
                              }}
                            >
                              <MessageSquare className="size-3" />
                              <span>{t("attentionInbox.openOrigin")}</span>
                            </Button>
                          </div>
                        )}
                      </article>
                    ))
                  )}
                </div>
              </motion.aside>
            </motion.div>
          )}
        </AnimatePresence>
      </div>

      {reader && (
        <Dialog open onOpenChange={(open) => { if (!open) setReader(undefined); }}>
          <DialogContent className="sm:max-w-2xl" aria-describedby={undefined}>
            <DialogTitle className="pr-8">{reader.title}</DialogTitle>
            <div className="max-h-[72dvh] overflow-auto">
              <MessageResponse mode="static" text={reader.text} />
            </div>
          </DialogContent>
        </Dialog>
      )}
      {memoryModal && memoryModalHost && (
        <HostProvider host={memoryModalHost}>
          <AgentMemoryModal
            open={Boolean(memoryModal)}
            onOpenChange={(open) => {
              if (!open) setMemoryModal(null);
            }}
            agent={memoryModal.agent}
            agentName={memoryModal.agent.name}
            readOnly={memoryModal.readOnly}
          />
        </HostProvider>
      )}
    </section>
    </DecisionContextActiveProvider>
  );
});
