import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { useMutation } from "@tanstack/react-query";
import {
  ArrowUpRight,
  Brain,
  Check,
  Clock,
  Inbox,
  Laptop,
  LoaderCircle,
  Lock,
  MessageSquare,
  Play,
  RotateCcw,
  SendHorizontal,
  Sparkles,
  SquareKanban,
  Terminal,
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
  Answer,
  Issue,
  IssueUpdate,
  Run,
  ScriptDecision,
  ScriptDecisionAnswer,
  ScriptDecisionOption,
  SendInput,
} from "@/api/types.gen";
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
import { automationPath } from "@/features/automations/automationsQuery";
import { RequestCard } from "@/features/chat/RequestCard";
import {
  computeSnoozePresetUntil,
  formatSnoozeUntilLabel,
} from "@/features/tasks/taskTriageLogic";
import { AgentMemoryModal } from "./AgentMemoryModal";
import {
  AutomationDecisionContext,
  BlockerDecisionContext,
  useLiveSessionTurnContext,
  WorkItemDecisionContext,
} from "./CardDecisionContext";
import type { LiveTurnPhase } from "./decisionContextModel";
import { dispatchRejectTuningTurn } from "./rejectTuning";
import {
  formatWaitDuration,
  type AttentionDomain,
  type AttentionDomainCounts,
  type AttentionItem,
  type ResolvedAttentionEntry,
  type SecretaryAgentMatch,
} from "./attentionModel";
import "./attentionInbox.css";

type DomainFilter = "all" | AttentionDomain;
type StatusTab = "pending" | "snoozed" | "done";
type GroupMode = "agent" | "domain" | "timeline";
type LayoutMode = "split" | "chatOnly";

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

const SPLIT_RATIO_STORAGE_KEY = "lever:inbox:splitRatio";
const DEFAULT_LEFT_RATIO = 0.48;
const MIN_LEFT_RATIO = 0.34;
const MAX_LEFT_RATIO = 0.66;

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
    return { label: t("attentionInbox.kind.approval"), tone: "attention" };
  }
  if (item.kind === "question") {
    return { label: t("attentionInbox.kind.question"), tone: "attention" };
  }
  if (item.kind === "script") {
    return { label: t("attentionInbox.kind.script"), tone: "attention" };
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

function DecisionStreamCard({
  item,
  showAgentBadge,
  isSnoozed,
  isReferenced,
  pendingInlineText,
  nowMs,
  zh,
  locale,
  secretaryAgentId,
  onResolved,
  onInlineReplySent,
  onSnoozeLocal,
  onUnsnoozeLocal,
  onAskLever,
  onPeekOrigin,
  onOpenWorks,
  onOpenAutomation,
}: {
  item: AttentionItem;
  showAgentBadge: boolean;
  isSnoozed: boolean;
  isReferenced: boolean;
  pendingInlineText?: string;
  nowMs: number;
  zh: boolean;
  locale: string;
  secretaryAgentId?: string;
  onResolved: (
    item: AttentionItem,
    summary: string,
    tuning?: ResolvedAttentionEntry["tuning"],
  ) => void;
  onInlineReplySent?: (item: AttentionItem, sentText: string) => void;
  onSnoozeLocal?: (itemId: string, untilMs: number) => void;
  onUnsnoozeLocal?: (itemId: string) => void;
  onAskLever: (item: AttentionItem, liveText?: string) => void;
  onPeekOrigin: (item: AttentionItem) => void;
  onOpenWorks?: (issueId: string, hostId?: HostId) => void;
  onOpenAutomation?: (automationId: string, hostId?: HostId) => void;
}) {
  const { t } = useTranslation();
  const host = useHost();
  const [rejectOpen, setRejectOpen] = useState(false);
  const [rejectDraft, setRejectDraft] = useState("");
  const [inlineDraft, setInlineDraft] = useState("");
  const [busyAction, setBusyAction] = useState<string | null>(null);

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
          patch,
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
        const linkedIds = item.automationRun.workItemIds ?? [];
        if (linkedIds.length > 0) {
          await Promise.allSettled(
            linkedIds.map((id) =>
              host.api<Issue>(
                `/tasks/issues/${encodeURIComponent(id)}`,
                { action: "accept" } satisfies IssueUpdate,
                "PATCH",
              ),
            ),
          );
        }
        await host.api(
          `/tasks/automation-runs/${encodeURIComponent(item.automationRun.id)}`,
          { done: true },
          "PATCH",
        );
        onUnsnoozeLocal?.(item.id);
        invalidateDomainQueries();
        const summary =
          linkedIds.length > 0
            ? t("attentionInbox.receiptAutoAcceptedLinked", {
                count: linkedIds.length,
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
      const input: SendInput = {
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
          { archived: true } satisfies IssueUpdate,
          "PATCH",
        );
      } else if (item.kind === "automation_run" && item.automationRun) {
        await host.api(
          `/tasks/automation-runs/${encodeURIComponent(item.automationRun.id)}`,
          { done: true },
          "PATCH",
        );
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

  const handleSnooze = async () => {
    if (!canAct || busyAction) return;
    const untilMs = computeSnoozePresetUntil("tomorrow", Date.now());
    setBusyAction("snooze");
    try {
      if (item.kind === "work_item" && item.issue) {
        await host.api<Issue>(
          `/tasks/issues/${encodeURIComponent(item.issue.id)}`,
          { snoozedUntil: untilMs } satisfies IssueUpdate,
          "PATCH",
        );
        invalidateDomainQueries();
      } else if (item.kind === "automation_run") {
        onSnoozeLocal?.(item.id, untilMs);
      }
      toast.success(t("attentionInbox.snoozedTomorrowToast"));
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
          patch,
          "PATCH",
        );
      } else if (item.kind === "automation_run" && item.automationRun) {
        await host.api(
          `/tasks/automation-runs/${encodeURIComponent(item.automationRun.id)}`,
          { done: true },
          "PATCH",
        );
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

  const isRunningBlocker =
    item.kind === "approval" ||
    item.kind === "question" ||
    item.kind === "script";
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

  return (
    <article
      className="decision-card"
      data-active-ref={isReferenced || undefined}
      data-domain={item.domain}
      data-live-phase={livePhase}
    >
      <div className="decision-card-head">
        <div className="decision-card-meta">
          {showAgentBadge && (
            <>
              {item.agent && <AgentAvatar agent={item.agent} size="xs" />}
              <strong className="text-xs font-semibold text-foreground">
                {item.agentName}
              </strong>
            </>
          )}
          <span className="decision-pill" data-tone={pill.tone}>
            {pill.pulsing && (
              <span className="decision-live-dot" aria-hidden="true" />
            )}
            <span>{pill.label}</span>
          </span>
          {item.sourceLabel && (
            <span className="decision-card-source" title={item.sourceLabel}>
              {item.sourceLabel}
            </span>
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
      ) : item.kind === "automation_run" ? (
        <AutomationDecisionContext
          item={item}
          liveState={liveState}
          locale={locale}
          onOpenWorks={onOpenWorks}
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

      <div className="decision-card-footer">
        <div className="decision-card-actions">
          {!isRunningBlocker && isSnoozed && (
            <>
              <Button
                type="button"
                size="xs"
                variant="default"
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
                    variant={isLiveFollowUpDone ? "default" : "outline"}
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
                        variant="outline"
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
                    variant="outline"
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
                    disabled={!canAct || busyAction !== null}
                    onClick={() => void handleSnooze()}
                  >
                    <Clock className="size-3" />
                    <span>{t("attentionInbox.actionSnooze")}</span>
                  </Button>
                </>
              ) : (
                <>
                  <Button
                    type="button"
                    size="xs"
                    variant="default"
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
                    variant="outline"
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
                    variant="secondary"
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
          {item.kind === "work_item" && item.issue && onOpenWorks && (
            <Button
              type="button"
              size="xs"
              variant="ghost"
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
            variant="secondary"
            onClick={() => onAskLever(item, liveState.live.latestReply)}
          >
            <Sparkles className="size-3" />
            <span>{t("attentionInbox.askLever")}</span>
          </Button>
          {hasOriginTarget && (
            <Button
              type="button"
              size="xs"
              variant="outline"
              onClick={() => onPeekOrigin(item)}
            >
              <MessageSquare className="size-3" />
              <span>{t("attentionInbox.originSession")}</span>
            </Button>
          )}
        </div>
      </div>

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
    </article>
  );
}

export function AttentionInbox({
  items,
  snoozedItems = [],
  activeSessionKeys,
  domainCounts,
  secretary,
  resolved,
  focusHostId,
  focusRequestId,
  focusAgentId,
  focusDomain,
  focusNonce = 0,
  onRecordResolved,
  onSnoozeLocal,
  onUnsnoozeLocal,
  onMarkTopicRead,
  onAskSecretary,
  renderRightSession,
  onClose,
  onOpenConversation,
  onOpenWorks,
  onOpenAutomation,
}: {
  items: AttentionItem[];
  snoozedItems?: AttentionItem[];
  activeSessionKeys?: ReadonlySet<string>;
  domainCounts?: AttentionDomainCounts;
  secretary?: SecretaryAgentMatch;
  resolved: ResolvedAttentionEntry[];
  focusHostId?: HostId;
  focusRequestId?: string;
  focusAgentId?: string;
  focusDomain?: AttentionDomain;
  focusNonce?: number;
  onRecordResolved: (entry: ResolvedAttentionEntry) => void;
  onSnoozeLocal?: (itemId: string, untilMs: number) => void;
  onUnsnoozeLocal?: (itemId: string) => void;
  onMarkTopicRead?: (
    hostId: HostId,
    sessionId: string,
    unreadSequence: number,
  ) => void;
  onAskSecretary?: (item: AttentionItem, liveText?: string) => void;
  renderRightSession?: (ctx: {
    mode: "lever" | "originTopic";
    layoutMode: LayoutMode;
    originTarget?: InboxOriginTarget;
  }) => ReactNode;
  onClose: () => void;
  onOpenConversation: (item: {
    hostId?: HostId;
    nodeId?: string;
    agentId?: string;
    chatId?: string;
    topicId?: string;
  }) => void;
  onOpenWorks?: (issueId: string, hostId?: HostId) => void;
  onOpenAutomation?: (automationId: string, hostId?: HostId) => void;
}) {
  const { t, i18n } = useTranslation();
  const registry = useHostRegistry();
  const zh = i18n.language.toLowerCase().startsWith("zh");

  const [domainFilter, setDomainFilter] = useState<DomainFilter>("all");
  const [statusTab, setStatusTab] = useState<StatusTab>("pending");
  const [groupMode, setGroupMode] = useState<GroupMode>("agent");
  const [layoutMode, setLayoutMode] = useState<LayoutMode>("split");
  const [rightMode, setRightMode] = useState<"lever" | "originTopic">("lever");
  const [activeRefId, setActiveRefId] = useState<string | null>(null);
  const [originTarget, setOriginTarget] = useState<
    InboxOriginTarget | undefined
  >(undefined);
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
  const [nowMs, setNowMs] = useState(Date.now);

  const splitContainerRef = useRef<HTMLDivElement | null>(null);
  const [leftRatio, setLeftRatio] = useState<number>(() => {
    try {
      const saved = Number(localStorage.getItem(SPLIT_RATIO_STORAGE_KEY));
      if (Number.isFinite(saved) && saved >= MIN_LEFT_RATIO && saved <= MAX_LEFT_RATIO) {
        return saved;
      }
    } catch {
      // ignore
    }
    return DEFAULT_LEFT_RATIO;
  });
  const [resizing, setResizing] = useState(false);

  useEffect(() => {
    const timer = window.setInterval(() => setNowMs(Date.now()), 30_000);
    return () => window.clearInterval(timer);
  }, []);

  const counts = useMemo<AttentionDomainCounts>(() => {
    if (domainCounts) return domainCounts;
    const agent = items.filter((i) => i.domain === "agent").length;
    const automation = items.filter((i) => i.domain === "automation").length;
    const works = items.filter((i) => i.domain === "works").length;
    return { agent, automation, works, total: items.length };
  }, [domainCounts, items]);

  const resolveHost = (hostId?: HostId, nodeId?: string) =>
    (hostId ? registry.getHost(hostId) : undefined) ??
    (nodeId ? registry.getHost(nodeId) : undefined) ??
    registry.defaultHost;

  useEffect(() => {
    if (!focusNonce) return;
    setLayoutMode("split");
    setStatusTab("pending");
    if (focusDomain) {
      setDomainFilter(focusDomain);
      return;
    }
    if (focusRequestId) {
      const match = items.find(
        (it) =>
          (!focusHostId || it.hostId === focusHostId) &&
          it.request?.id === focusRequestId,
      );
      if (match) {
        setDomainFilter("all");
        setActiveRefId(match.id);
        return;
      }
    }
    if (focusAgentId) {
      const match = items.find(
        (it) =>
          (!focusHostId || it.hostId === focusHostId) &&
          it.agentId === focusAgentId,
      );
      if (match) {
        setDomainFilter("all");
        setActiveRefId(match.id);
      }
    }
  }, [focusNonce, focusHostId, focusRequestId, focusAgentId, focusDomain, items]);

  // Escape returns to previous workbench conversation when not inside inputs/dialogs
  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.defaultPrevented || event.isComposing) return;
      if (event.metaKey || event.ctrlKey || event.altKey) return;
      if (event.key !== "Escape") return;
      if (
        document.querySelector(
          '[role="dialog"][data-state="open"], [role="alertdialog"][data-state="open"], [role="menu"][data-state="open"]',
        )
      ) {
        return;
      }
      if (isEditableTarget(event.target)) {
        (event.target as HTMLElement).blur();
        return;
      }
      event.preventDefault();
      onClose();
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [onClose]);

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
        const isActive = Boolean(sessionKey && activeSessionKeys?.has(sessionKey));
        const inItems = pendingIds.has(id);
        if (inItems && !isActive && entry.sawActive) {
          // Run finished and returned to live items with fresh follow-up state.
          changed = true;
          continue;
        }
        if (!inItems && !isActive && (entry.sawActive || now - entry.sentAtMs > 15_000)) {
          // Run finished and auto-graduated (e.g. user read it in origin pane).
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

  const effectivePendingItems = useMemo(() => {
    const trackedEntries = Object.values(inlineTracked);
    if (!trackedEntries.length) return items;
    const presentIds = new Set(items.map((it) => it.id));
    const pinnedActive = trackedEntries
      .filter((entry) => !presentIds.has(entry.item.id))
      .map((entry) => entry.item);
    return pinnedActive.length ? [...pinnedActive, ...items] : items;
  }, [items, inlineTracked]);

  const activeSourceList =
    statusTab === "snoozed" ? snoozedItems : effectivePendingItems;
  const visibleItems = useMemo(() => {
    if (domainFilter === "all") return activeSourceList;
    return activeSourceList.filter((it) => it.domain === domainFilter);
  }, [activeSourceList, domainFilter]);

  const handleInlineReplySent = (item: AttentionItem, sentText: string) => {
    setInlineTracked((prev) => ({
      ...prev,
      [item.id]: {
        item,
        sentText,
        sentAtMs: Date.now(),
        sawActive: false,
      },
    }));
  };

  const handleResolvedItem = (
    item: AttentionItem,
    summary: string,
    tuning?: ResolvedAttentionEntry["tuning"],
  ) => {
    setInlineTracked((prev) => {
      if (!prev[item.id]) return prev;
      const copy = { ...prev };
      delete copy[item.id];
      return copy;
    });
    if (activeRefId === item.id) {
      setActiveRefId(null);
    }
    // Bidirectional sync: handling a card in the unified inbox also marks its
    // originating Topic read so the sidebar doesn't keep flashing an unread dot.
    if (
      onMarkTopicRead &&
      item.sessionId &&
      item.sessionUnreadSequence &&
      item.sessionUnreadSequence > 0
    ) {
      onMarkTopicRead(item.hostId, item.sessionId, item.sessionUnreadSequence);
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
      topicId: item.topicId,
    });
  };

  const handleAskLever = (item: AttentionItem, liveText?: string) => {
    setActiveRefId(item.id);
    setRightMode("lever");
    onAskSecretary?.(item, liveText);
  };

  const handlePeekOrigin = (item: AttentionItem) => {
    setActiveRefId(item.id);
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
    setRightMode("originTopic");
  };

  const startResize = (event: React.PointerEvent<HTMLDivElement>) => {
    if (event.button !== 0 || !splitContainerRef.current) return;
    event.preventDefault();
    const container = splitContainerRef.current;
    setResizing(true);
    let latest = leftRatio;
    const onMove = (moveEvent: PointerEvent) => {
      const rect = container.getBoundingClientRect();
      if (rect.width <= 0) return;
      const next = (moveEvent.clientX - rect.left) / rect.width;
      latest = Math.min(MAX_LEFT_RATIO, Math.max(MIN_LEFT_RATIO, next));
      setLeftRatio(latest);
    };
    const onUp = () => {
      setResizing(false);
      window.removeEventListener("pointermove", onMove);
      window.removeEventListener("pointerup", onUp);
      try {
        localStorage.setItem(SPLIT_RATIO_STORAGE_KEY, String(latest));
      } catch {
        // ignore
      }
    };
    window.addEventListener("pointermove", onMove);
    window.addEventListener("pointerup", onUp);
  };

  const agentGroups = useMemo(() => {
    const map = new Map<
      string,
      {
        key: string;
        hostId: HostId;
        agent?: Agent;
        agentName: string;
        online: boolean;
        canControl: boolean;
        items: AttentionItem[];
      }
    >();
    for (const item of visibleItems) {
      const key = `${item.hostId}:${item.agentId || item.agentName}`;
      const existing = map.get(key);
      if (existing) {
        existing.items.push(item);
      } else {
        map.set(key, {
          key,
          hostId: item.hostId,
          agent: item.agent,
          agentName: item.agentName,
          online: item.online,
          canControl: item.canControl,
          items: [item],
        });
      }
    }
    return Array.from(map.values());
  }, [visibleItems]);

  const domainGroups = useMemo(() => {
    const defs: Array<{ key: AttentionDomain; label: string }> = [
      { key: "agent", label: t("attentionInbox.groupDomainAgent") },
      { key: "automation", label: t("attentionInbox.groupDomainAutomation") },
      { key: "works", label: t("attentionInbox.groupDomainWorks") },
    ];
    return defs
      .map((def) => ({
        ...def,
        items: visibleItems.filter((it) => it.domain === def.key),
      }))
      .filter((g) => g.items.length > 0);
  }, [visibleItems, t]);

  const renderCard = (item: AttentionItem, showAgentBadge: boolean) => {
    const itemHost = resolveHost(item.hostId, item.nodeId);
    const isRef =
      activeRefId === item.id ||
      (rightMode === "originTopic" &&
        originTarget?.hostId === item.hostId &&
        Boolean(item.sessionId && originTarget.sessionId === item.sessionId));
    return (
      <HostProvider key={item.id} host={itemHost}>
        <DecisionStreamCard
          item={item}
          showAgentBadge={showAgentBadge}
          isSnoozed={statusTab === "snoozed"}
          isReferenced={isRef}
          pendingInlineText={inlineTracked[item.id]?.sentText}
          nowMs={nowMs}
          zh={zh}
          locale={i18n.language}
          secretaryAgentId={secretary?.agent.id}
          onResolved={handleResolvedItem}
          onInlineReplySent={handleInlineReplySent}
          onSnoozeLocal={onSnoozeLocal}
          onUnsnoozeLocal={onUnsnoozeLocal}
          onAskLever={handleAskLever}
          onPeekOrigin={handlePeekOrigin}
          onOpenWorks={onOpenWorks}
          onOpenAutomation={onOpenAutomation}
        />
      </HostProvider>
    );
  };

  const effectiveRightMode: "lever" | "originTopic" =
    layoutMode === "chatOnly" || !originTarget ? "lever" : rightMode;
  const memoryModalHost = memoryModal
    ? resolveHost(memoryModal.hostId)
    : undefined;

  return (
    <section
      className="attention-inbox-page"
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
            <span>{secretary?.agent.name || t("attentionInbox.title")}</span>
          </h2>

          {layoutMode === "split" ? (
            <>
              <ToggleGroup
                type="single"
                variant="segmented"
                size="sm"
                value={statusTab === "pending" ? domainFilter : ""}
                aria-label={t("attentionInbox.domainFilterLabel")}
                onValueChange={(value) => {
                  if (
                    value === "all" ||
                    value === "agent" ||
                    value === "automation" ||
                    value === "works"
                  ) {
                    setStatusTab("pending");
                    setDomainFilter(value);
                  }
                }}
              >
                <ToggleGroupItem value="all">
                  {t("attentionInbox.domainAll", { count: counts.total })}
                </ToggleGroupItem>
                <ToggleGroupItem value="agent">
                  {t("attentionInbox.domainAgent", { count: counts.agent })}
                </ToggleGroupItem>
                <ToggleGroupItem value="automation">
                  {t("attentionInbox.domainAutomation", {
                    count: counts.automation,
                  })}
                </ToggleGroupItem>
                <ToggleGroupItem value="works">
                  {t("attentionInbox.domainWorks", { count: counts.works })}
                </ToggleGroupItem>
              </ToggleGroup>

              <ToggleGroup
                type="single"
                variant="segmented"
                size="sm"
                value={statusTab === "pending" ? "" : statusTab}
                aria-label={t("attentionInbox.statusFilterLabel")}
                onValueChange={(value) => {
                  if (value === "snoozed" || value === "done") {
                    setStatusTab(value);
                  } else {
                    setStatusTab("pending");
                  }
                }}
              >
                <ToggleGroupItem value="snoozed">
                  {snoozedItems.length > 0
                    ? t("attentionInbox.tabSnoozedCount", {
                        count: snoozedItems.length,
                      })
                    : t("attentionInbox.tabSnoozed")}
                </ToggleGroupItem>
                <ToggleGroupItem value="done">
                  {resolved.length > 0
                    ? t("attentionInbox.tabDoneCount", {
                        count: resolved.length,
                      })
                    : t("attentionInbox.tabDone")}
                </ToggleGroupItem>
              </ToggleGroup>
            </>
          ) : (
            <span className="decision-pill">
              {t("attentionInbox.chatOnlyBadge")}
            </span>
          )}
        </div>

        <div className="attention-inbox-topbar-right">
          {layoutMode === "split" && statusTab !== "done" && (
            <ToggleGroup
              type="single"
              variant="segmented"
              size="sm"
              value={groupMode}
              aria-label={t("attentionInbox.groupModeLabel")}
              onValueChange={(value) => {
                if (
                  value === "agent" ||
                  value === "domain" ||
                  value === "timeline"
                ) {
                  setGroupMode(value);
                }
              }}
            >
              <ToggleGroupItem value="agent">
                {t("attentionInbox.groupByAgent")}
              </ToggleGroupItem>
              <ToggleGroupItem value="domain">
                {t("attentionInbox.groupByDomain")}
              </ToggleGroupItem>
              <ToggleGroupItem value="timeline">
                {t("attentionInbox.groupByTimeline")}
              </ToggleGroupItem>
            </ToggleGroup>
          )}

          <ToggleGroup
            type="single"
            variant="segmented"
            size="sm"
            value={layoutMode}
            aria-label={t("attentionInbox.layoutModeLabel")}
            onValueChange={(value) => {
              if (value === "split" || value === "chatOnly") {
                setLayoutMode(value);
              }
            }}
          >
            <ToggleGroupItem value="split">
              {t("attentionInbox.layoutSplit")}
            </ToggleGroupItem>
            <ToggleGroupItem value="chatOnly">
              {t("attentionInbox.layoutChatOnly")}
            </ToggleGroupItem>
          </ToggleGroup>
        </div>
      </header>

      <div
        ref={splitContainerRef}
        className="secretary-split"
        data-resizing={resizing || undefined}
      >
        {layoutMode === "split" && (
          <>
            <div
              className="secretary-stream-scroll"
              style={{ flexBasis: `${Math.round(leftRatio * 1000) / 10}%` }}
            >
              <div className="secretary-stream-inner">
                {statusTab === "done" ? (
                  resolved.length === 0 ? (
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
                      <article key={entry.id} className="decision-card">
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
                          <span className="decision-card-time">
                            {formatWaitDuration(entry.resolvedAtMs, nowMs, zh)}
                          </span>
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
                            <span className="truncate text-xs text-muted-foreground">
                              {entry.topicTitle}
                            </span>
                            <Button
                              type="button"
                              size="xs"
                              variant="outline"
                              onClick={() =>
                                onOpenConversation({
                                  hostId: entry.hostId,
                                  nodeId: entry.nodeId,
                                  agentId: entry.agentId,
                                  chatId: entry.chatId,
                                  topicId: entry.topicId,
                                })
                              }
                            >
                              <MessageSquare className="size-3" />
                              <span>{t("attentionInbox.openOrigin")}</span>
                            </Button>
                          </div>
                        )}
                      </article>
                    ))
                  )
                ) : visibleItems.length === 0 ? (
                  statusTab === "pending" && items.length === 0 ? (
                    <div className="secretary-empty-card">
                      {secretary ? (
                        <AgentAvatar agent={secretary.agent} size="default" />
                      ) : (
                        <Inbox className="size-6 text-muted-foreground" />
                      )}
                      <div className="text-sm font-semibold text-foreground">
                        {t("attentionInbox.emptyPendingTitle")}
                      </div>
                      <p className="m-0 max-w-md text-xs leading-relaxed text-muted-foreground">
                        {t("attentionInbox.emptyPendingSecretaryDesc")}
                      </p>
                      <Button
                        type="button"
                        size="sm"
                        onClick={() => setLayoutMode("chatOnly")}
                      >
                        <Sparkles className="size-3.5" />
                        <span>{t("attentionInbox.expandSecretaryChat")}</span>
                      </Button>
                    </div>
                  ) : (
                    <Empty className="py-12">
                      <EmptyMedia variant="icon">
                        {statusTab === "snoozed" ? <Clock /> : <Inbox />}
                      </EmptyMedia>
                      <EmptyTitle>
                        {statusTab === "snoozed"
                          ? t("attentionInbox.emptySnoozedTitle")
                          : t("attentionInbox.emptyFilteredTitle")}
                      </EmptyTitle>
                      <EmptyDescription>
                        {statusTab === "snoozed"
                          ? t("attentionInbox.emptySnoozedDesc")
                          : t("attentionInbox.emptyFilteredDesc")}
                      </EmptyDescription>
                      {statusTab === "pending" && domainFilter !== "all" && (
                        <Button
                          type="button"
                          size="sm"
                          variant="outline"
                          onClick={() => setDomainFilter("all")}
                        >
                          {t("attentionInbox.showAllPending")}
                        </Button>
                      )}
                    </Empty>
                  )
                ) : groupMode === "agent" ? (
                  agentGroups.map((group) => (
                    <section
                      key={group.key}
                      className="secretary-group-section"
                    >
                      <div className="secretary-group-head">
                        <div className="secretary-group-title">
                          {group.agent && (
                            <AgentAvatar agent={group.agent} size="xs" />
                          )}
                          <span className="truncate">{group.agentName}</span>
                          <span className="decision-pill tabular-nums">
                            {t("attentionInbox.groupCount", {
                              count: group.items.length,
                            })}
                          </span>
                        </div>
                        {group.agent && (
                          <Button
                            type="button"
                            size="xs"
                            variant="ghost"
                            onClick={() =>
                              setMemoryModal({
                                hostId: group.hostId,
                                agent: group.agent!,
                                readOnly: !group.online || !group.canControl,
                              })
                            }
                          >
                            <Brain className="size-3.5" />
                            <span>{t("attentionInbox.sharedMemoryBtn")}</span>
                          </Button>
                        )}
                      </div>
                      {group.items.map((item) => renderCard(item, false))}
                    </section>
                  ))
                ) : groupMode === "domain" ? (
                  domainGroups.map((group) => (
                    <section
                      key={group.key}
                      className="secretary-group-section"
                    >
                      <div className="secretary-group-head">
                        <span className="text-xs font-semibold text-muted-foreground">
                          {group.label}
                        </span>
                        <span className="decision-pill tabular-nums">
                          {group.items.length}
                        </span>
                      </div>
                      {group.items.map((item) => renderCard(item, true))}
                    </section>
                  ))
                ) : (
                  visibleItems.map((item) => renderCard(item, true))
                )}
              </div>
            </div>

            <div
              role="separator"
              aria-orientation="vertical"
              aria-label={t("attentionInbox.resizeSplit")}
              className="secretary-split-resizer"
              onPointerDown={startResize}
            />
          </>
        )}

        <aside
          className={
            layoutMode === "chatOnly"
              ? "secretary-session-pane is-full"
              : "secretary-session-pane"
          }
          aria-label={t("attentionInbox.secretaryPaneLabel")}
        >
          {layoutMode === "split" && (
            <div className="secretary-pane-header">
              <ToggleGroup
                type="single"
                variant="segmented"
                size="sm"
                className="w-full"
                value={effectiveRightMode}
                onValueChange={(value) => {
                  if (value === "lever" || value === "originTopic") {
                    setRightMode(value);
                  }
                }}
              >
                <ToggleGroupItem value="lever" className="flex-1 gap-1.5">
                  <Sparkles className="size-3.5 shrink-0" />
                  <span className="truncate">
                    {secretary?.agent.name
                      ? t("attentionInbox.secretaryTab", {
                          name: secretary.agent.name,
                        })
                      : t("attentionInbox.secretaryFallbackName")}
                  </span>
                </ToggleGroupItem>
                <ToggleGroupItem
                  value="originTopic"
                  disabled={!originTarget}
                  className="flex-1 gap-1.5"
                >
                  <MessageSquare className="size-3.5 shrink-0" />
                  <span className="truncate">
                    {originTarget
                      ? t("attentionInbox.originTabWithAgent", {
                          name: originTarget.agentName,
                        })
                      : t("attentionInbox.originTabEmpty")}
                  </span>
                </ToggleGroupItem>
              </ToggleGroup>
            </div>
          )}

          {effectiveRightMode === "originTopic" && originTarget && (
            <div className="secretary-origin-bar">
              <div className="flex min-w-0 items-center gap-2">
                {originTarget.agent && (
                  <AgentAvatar agent={originTarget.agent} size="xs" />
                )}
                <span className="truncate text-xs font-medium text-foreground">
                  {originTarget.topicTitle}
                </span>
              </div>
              {(originTarget.chatId || originTarget.agentId) && (
                <Button
                  type="button"
                  variant="outline"
                  size="xs"
                  className="shrink-0 gap-1"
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
            </div>
          )}

          <div className="secretary-native-host">
            {renderRightSession?.({
              mode: effectiveRightMode,
              layoutMode,
              originTarget,
            })}
          </div>
        </aside>
      </div>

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
  );
}
