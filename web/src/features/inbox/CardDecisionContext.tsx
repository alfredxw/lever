import {
  createContext,
  useCallback,
  useContext,
  useMemo,
  useRef,
  useState,
} from "react";
import { useQuery } from "@tanstack/react-query";
import {
  AlertTriangle,
  ArrowUpRight,
  CalendarClock,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  Code2,
  FileDiff,
  FolderGit2,
  GitPullRequest,
  ListChecks,
  LoaderCircle,
  SquareKanban,
  StickyNote,
  Wrench,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { fetchLocalOverview } from "@/api/client";
import { useHost } from "@/api/hostContext";
import type { Issue, Overview, Run, SessionRuns } from "@/api/types.gen";
import { MessageResponse } from "@/components/ai-elements/message-response";
import { Button } from "@/components/ui/button";
import {
  formatCompactTime,
  formatRunDuration,
} from "@/features/automations/automationsQuery";
import { stripCitationMarkers } from "@/features/chat/chatCitations";
import { RunNotifications } from "@/features/chat/RunNotifications";
import { directoryName } from "@/lib/paths";
import type { AttentionItem } from "./attentionModel";
import {
  extractLiveTurnContext,
  type LiveTurnContext,
  type LiveTurnTool,
} from "./decisionContextModel";

export interface LiveSessionTurnState {
  live: LiveTurnContext;
  isPending: boolean;
  hasError: boolean;
  hasLiveContent: boolean;
}

const emptyRuns: Run[] = [];
const DecisionContextActiveContext = createContext(true);
export const DecisionContextActiveProvider =
  DecisionContextActiveContext.Provider;

/**
 * Live-projected session context for any Pending card backed by a session.
 * Automation cards have an authoritative target, possibly many cycles back.
 * Other cards and in-flight inline replies follow the live session window.
 */
export function useLiveSessionTurnContext(
  item: AttentionItem,
  pendingInlineText?: string,
): LiveSessionTurnState {
  const host = useHost();
  const contextActive = useContext(DecisionContextActiveContext);
  const sessionId = item.sessionId;
  const baseRunId =
    item.kind === "automation_run"
      ? item.automationRun?.pendingNotificationRunId ?? item.automationRun?.execution?.runId
      : item.kind === "work_item"
        ? item.issue?.execution?.runId
        : item.request?.runId || item.runId;
  const preferredRunId = item.runId;
  const exactRunId =
    item.kind === "automation_run" && !pendingInlineText
      ? preferredRunId
      : undefined;
  const nextFireSequence = item.automationRun?.nextFireSequence;
  const enabled = Boolean(contextActive && sessionId && item.online);

  const runsQuery = useQuery({
    queryKey: [
      "attention-decision-context",
      sessionId ?? "",
      preferredRunId ?? baseRunId ?? "",
      exactRunId ? "run" : "session",
      item.automationRun?.execution?.resultSequence,
    ],
    queryFn: async ({ signal }) => {
      if (exactRunId) {
        const run = await host.api<Run>(
          `/runs/${encodeURIComponent(exactRunId)}?toolOutput=lazy`,
          undefined,
          "GET",
          signal,
        );
        return [run];
      }
      const page = await host.api<SessionRuns>(
        `/sessions/${encodeURIComponent(sessionId!)}/runs?limit=8&toolOutput=lazy`,
        undefined,
        undefined,
        signal,
      );
      return page.runs;
    },
    enabled,
    staleTime: 30_000,
    retry: false,
  });

  const prevOverviewRunsRef = useRef<{ sessionId?: string; runs: Run[] }>({
    runs: emptyRuns,
  });
  const liveOverviewRuns = useQuery({
    queryKey: ["overview"],
    queryFn: fetchLocalOverview,
    staleTime: Infinity,
    enabled: enabled && !exactRunId,
    subscribed: enabled && !exactRunId,
    select: useCallback(
      (overview: Overview) => {
        if (!sessionId) return emptyRuns;
        let matched: Run[] | undefined;
        for (const run of overview.runs) {
          if (run.sessionId !== sessionId) continue;
          if (!matched) matched = [run];
          else matched.push(run);
        }
        const next = matched ?? emptyRuns;
        const prev = prevOverviewRunsRef.current;
        if (
          prev.sessionId === sessionId &&
          prev.runs.length === next.length &&
          next.every((run, idx) => prev.runs[idx] === run)
        ) {
          return prev.runs;
        }
        prevOverviewRunsRef.current = { sessionId, runs: next };
        return next;
      },
      [sessionId],
    ),
  });

  const live = useMemo<LiveTurnContext>(() => {
    const extracted = extractLiveTurnContext({
      sessionRuns: runsQuery.data,
      liveOverviewRuns: exactRunId ? undefined : liveOverviewRuns.data,
      sessionId,
      baseRunId,
      preferredRunId,
      nextFireSequence,
    });
    // Bridge the brief gap immediately after an inline reply is dispatched
    // before the SSE run event lands in overview.runs.
    if (
      pendingInlineText &&
      extracted.phase === "ready" &&
      extracted.followUpCount === 0
    ) {
      return {
        ...extracted,
        phase: "executing_followup",
        taskPrompt: pendingInlineText,
        latestReply: undefined,
        notifications: [],
        recentTools: [],
      };
    }
    return extracted;
  }, [
    runsQuery.data,
    exactRunId,
    liveOverviewRuns.data,
    sessionId,
    baseRunId,
    preferredRunId,
    nextFireSequence,
    pendingInlineText,
  ]);

  const hasLiveContent = Boolean(
    live.latestReply ||
      live.notifications.length > 0 ||
      live.phase === "executing" ||
      live.phase === "executing_followup" ||
      live.phase === "followup_completed" ||
      live.phase === "followup_failed",
  );

  return {
    live,
    isPending: Boolean(
      sessionId && item.online && runsQuery.isPending && !hasLiveContent,
    ),
    hasError: Boolean(runsQuery.error),
    hasLiveContent,
  };
}

function formatDeadlineBadge(
  issue: Issue,
  nowMs: number,
  zh: boolean,
  locale: string,
): { label: string; overdue: boolean } | null {
  if (issue.dueAt && issue.dueAt > 0) {
    const diffMs = issue.dueAt - nowMs;
    const overdue = diffMs < 0;
    const formatted = new Date(issue.dueAt).toLocaleString(locale, {
      month: "numeric",
      day: "numeric",
      hour: "2-digit",
      minute: "2-digit",
    });
    if (overdue) {
      const hoursLate = Math.max(1, Math.round(Math.abs(diffMs) / 3_600_000));
      return {
        label: zh
          ? `已逾期 ${hoursLate}h · ${formatted}`
          : `Overdue ${hoursLate}h · ${formatted}`,
        overdue: true,
      };
    }
    const hoursLeft = Math.round(diffMs / 3_600_000);
    return {
      label:
        hoursLeft <= 24
          ? zh
            ? `剩 ${Math.max(1, hoursLeft)}h · ${formatted}`
            : `Due in ${Math.max(1, hoursLeft)}h · ${formatted}`
          : zh
            ? `截止 ${formatted}`
            : `Due ${formatted}`,
      overdue: hoursLeft <= 4,
    };
  }
  if (issue.dueDate) {
    return {
      label: zh ? `截止 ${issue.dueDate}` : `Due ${issue.dueDate}`,
      overdue: false,
    };
  }
  return null;
}

function formatPriorityLabel(
  priority: Issue["priority"],
  t: (key: string) => string,
): { label: string; tone?: "danger" | "attention" } | null {
  if (!priority) return null;
  if (priority === "urgent") {
    return { label: t("attentionInbox.priorityUrgent"), tone: "danger" };
  }
  if (priority === "high") {
    return { label: t("attentionInbox.priorityHigh"), tone: "attention" };
  }
  if (priority === "medium") {
    return { label: t("attentionInbox.priorityMedium") };
  }
  return { label: t("attentionInbox.priorityLow") };
}

function formatJsonPreview(raw: string): string {
  try {
    return JSON.stringify(JSON.parse(raw), null, 2);
  } catch {
    return raw;
  }
}

function ExpandableMarkdown({
  text,
  onReadReport,
  clampThreshold = 720,
  maxLines = 12,
  surface = "default",
}: {
  text: string;
  onReadReport?: (text: string) => void;
  clampThreshold?: number;
  maxLines?: number;
  surface?: "default" | "live";
}) {
  const { t } = useTranslation();
  const [expanded, setExpanded] = useState(false);
  const clean = stripCitationMarkers(text).trim();
  if (!clean) return null;
  const needsClamp =
    clean.length > clampThreshold || clean.split("\n").length > maxLines;

  return (
    <div className="decision-md-wrap">
      <div
        className={
          needsClamp && !expanded
            ? surface === "live"
              ? "decision-md-body is-clamped is-live-clamped"
              : "decision-md-body is-clamped"
            : "decision-md-body"
        }
      >
        <MessageResponse mode="static" text={clean} />
      </div>
      {onReadReport ? (
        <button type="button" className="decision-expand-btn" onClick={() => onReadReport(clean)}>
          <ChevronRight className="size-3" />
          <span>{t("attentionInbox.fullReport")}</span>
        </button>
      ) : needsClamp && (
        <button
          type="button"
          className="decision-expand-btn"
          onClick={() => setExpanded((prev) => !prev)}
        >
          {expanded ? (
            <>
              <ChevronDown className="size-3" />
              <span>{t("attentionInbox.collapseDetail")}</span>
            </>
          ) : (
            <>
              <ChevronRight className="size-3" />
              <span>{t("attentionInbox.expandDetail")}</span>
            </>
          )}
        </button>
      )}
    </div>
  );
}

function RecentToolsStrip({ tools }: { tools: readonly LiveTurnTool[] }) {
  const { t } = useTranslation();
  if (!tools.length) return null;
  return (
    <div className="decision-tools-row">
      <span className="decision-context-kicker inline-flex items-center gap-1">
        <Wrench className="size-3" />
        {t("attentionInbox.contextRecentSteps")}
      </span>
      <div className="decision-tools-list">
        {tools.map((tool) => (
          <span key={tool.id} className="decision-tool-chip">
            <span
              className="decision-tool-dot"
              data-status={tool.status}
              aria-hidden="true"
            />
            <span className="truncate">{tool.title}</span>
          </span>
        ))}
      </div>
    </div>
  );
}

/**
 * Renders live session context for blockers and work items using the
 * chronologically accurate, cycle-isolated live turn state.
 */
function LiveSessionMirrorBlock({
  sessionId,
  online,
  liveState,
  headingLabel,
  locale,
  showTaskPrompt,
  showTools,
  defaultCollapsed = false,
}: {
  sessionId?: string;
  online: boolean;
  liveState: LiveSessionTurnState;
  headingLabel: string;
  locale: string;
  showTaskPrompt?: boolean;
  showTools?: boolean;
  defaultCollapsed?: boolean;
}) {
  const { t } = useTranslation();
  const [collapsed, setCollapsed] = useState(defaultCollapsed);

  if (!sessionId || !online) return null;
  if (liveState.isPending) {
    return (
      <div className="decision-context-block is-loading">
        <LoaderCircle className="size-3.5 animate-spin motion-reduce:animate-none" />
        <span>{t("attentionInbox.loadingContext")}</span>
      </div>
    );
  }

  const { live } = liveState;
  if (
    liveState.hasError ||
    (!live.taskPrompt &&
      !live.latestReply &&
      !live.notifications.length &&
      !live.recentTools.length)
  ) {
    return null;
  }

  const timeLabel = live.activityAt
    ? formatCompactTime(live.activityAt, locale)
    : "";

  return (
    <div
      className="decision-context-block"
      data-open={!collapsed ? "true" : undefined}
    >
      <div className="decision-context-head">
        <button
          type="button"
          className="decision-context-toggle"
          aria-expanded={!collapsed}
          onClick={() => setCollapsed((prev) => !prev)}
        >
          {collapsed ? (
            <ChevronRight className="size-3.5 shrink-0" />
          ) : (
            <ChevronDown className="size-3.5 shrink-0" />
          )}
          <span>{headingLabel}</span>
        </button>
        <div className="flex items-center gap-2">
          {collapsed && showTools && live.recentTools.length > 0 && (
            <span className="decision-card-time">
              {t("attentionInbox.contextStepsCount", {
                count: live.recentTools.length,
              })}
            </span>
          )}
          {timeLabel && <span className="decision-card-time">{timeLabel}</span>}
        </div>
      </div>

      {!collapsed && (
        <div className="decision-context-body">
          {showTaskPrompt && live.taskPrompt && (
            <div className="decision-context-prompt">
              <span className="decision-context-kicker">
                {t("attentionInbox.contextTaskGoal")}
              </span>
              <span className="decision-context-prompt-text">
                {live.taskPrompt.length > 260
                  ? `${live.taskPrompt.slice(0, 260)}…`
                  : live.taskPrompt}
              </span>
            </div>
          )}

          {live.latestReply && (
            <div className="decision-context-narrative">
              <ExpandableMarkdown text={live.latestReply} surface="live" />
            </div>
          )}

          {live.notifications.length > 0 && (
            <RunNotifications
              notifications={live.notifications}
              runId={live.targetRun?.id}
              chatId={live.targetRun?.chatId}
              sessionId={sessionId}
              disabled={!online}
              inInbox
            />
          )}

          {showTools && <RecentToolsStrip tools={live.recentTools} />}
        </div>
      )}
    </div>
  );
}

export function BlockerDecisionContext({
  item,
  liveState,
  locale,
  defaultCollapsed = false,
}: {
  item: AttentionItem;
  liveState: LiveSessionTurnState;
  locale: string;
  defaultCollapsed?: boolean;
}) {
  const { t } = useTranslation();
  return (
    <>
      {item.scopePath && (
        <div className="decision-meta-strip">
          <span className="decision-meta-chip" title={item.scopePath}>
            <FolderGit2 className="size-3 shrink-0" />
            <span className="truncate">{directoryName(item.scopePath)}</span>
          </span>
        </div>
      )}
      <LiveSessionMirrorBlock
        sessionId={item.sessionId}
        online={item.online}
        liveState={liveState}
        headingLabel={t("attentionInbox.contextBeforeBlock")}
        locale={locale}
        showTaskPrompt
        showTools
        defaultCollapsed={defaultCollapsed}
      />
    </>
  );
}

export function AutomationDecisionContext({
  item,
  liveState,
  locale,
  onOpenWorks,
  onReadReport,
  onAllNotificationsActed,
}: {
  item: AttentionItem;
  liveState: LiveSessionTurnState;
  locale: string;
  onOpenWorks?: (issueId: string, hostId?: string) => void;
  onReadReport?: (text: string) => void;
  onAllNotificationsActed?: (summary: string) => void;
}) {
  const { t } = useTranslation();
  const [payloadOpen, setPayloadOpen] = useState(false);
  const run = item.automationRun;
  if (!run) return null;

  const { live } = liveState;
  const isLiveExecuting =
    live.phase === "executing" || live.phase === "executing_followup";
  const isFollowUpCompleted = live.phase === "followup_completed";
  const isFollowUpFailed = live.phase === "followup_failed";
  const effectiveStatus = isFollowUpFailed
    ? "failed"
    : isFollowUpCompleted
      ? "completed"
      : item.effectiveStatus || run.status;
  const effectiveError = isFollowUpFailed
    ? live.error || run.latestError?.trim() || ""
    : item.topicUpdated
      ? run.latestError?.trim() || ""
      : run.error?.trim() || "";
  const effectiveFollowUpCount = Math.max(
    item.followUpCount ?? 0,
    live.followUpCount,
  );
  const triggerText =
    run.trigger === "event"
      ? t("attentionInbox.triggerEvent")
      : run.trigger === "manual"
        ? t("attentionInbox.triggerManual")
        : t("attentionInbox.triggerSchedule");
  const durationText = formatRunDuration(
    run.createdAt,
    live.activityAt && (isFollowUpCompleted || isFollowUpFailed)
      ? live.activityAt
      : item.topicUpdated && run.latestFinishedAt
        ? run.latestFinishedAt
        : run.finishedAt,
    t,
  );
  const roundTimeLabel = live.activityAt
    ? formatCompactTime(live.activityAt, locale)
    : "";

  // Show the live message mirror whenever the session is online and loaded;
  // only fall back to the truncated summary + 3-bullet reportItems when offline
  // or when no session run exists (e.g. pre-dispatch failure).
  const hasLiveMirror =
    Boolean(item.sessionId && item.online) &&
    (liveState.isPending || liveState.hasLiveContent);

  return (
    <div className="decision-rich-stack">
      <div className="decision-meta-strip">
        <span className="decision-meta-chip">{triggerText}</span>
        {effectiveFollowUpCount > 0 && !isLiveExecuting && (
          <span className="decision-pill" data-tone="positive">
            {t("attentionInbox.topicFollowUpPill", {
              count: effectiveFollowUpCount,
            })}
          </span>
        )}
        {durationText && (
          <span className="decision-meta-chip tabular-nums">
            {durationText}
          </span>
        )}
        {item.scopePath && (
          <span className="decision-meta-chip" title={item.scopePath}>
            <FolderGit2 className="size-3 shrink-0" />
            <span className="truncate">{directoryName(item.scopePath)}</span>
          </span>
        )}
        {run.eventCount && run.eventCount > 1 && (
          <span className="decision-meta-chip tabular-nums">
            {t("attentionInbox.eventBatchCount", { count: run.eventCount })}
          </span>
        )}
      </div>

      {/* Live executing banner when user replied inline or in the origin session */}
      {isLiveExecuting ? (
        <div className="decision-sync-banner" data-tone="running">
          <div className="decision-sync-head">
            <span className="decision-sync-title">
              <LoaderCircle className="size-3.5 shrink-0 animate-spin motion-reduce:animate-none" />
              <span>
                {live.phase === "executing_followup"
                  ? t("attentionInbox.liveExecutingTitle")
                  : t("attentionInbox.liveExecutingDefaultTitle")}
              </span>
            </span>
          </div>
          {live.taskPrompt && live.phase === "executing_followup" && (
            <div className="decision-sync-prompt">
              {t("attentionInbox.liveFollowUpYourReply", {
                text:
                  live.taskPrompt.length > 140
                    ? `${live.taskPrompt.slice(0, 140)}…`
                    : live.taskPrompt,
              })}
            </div>
          )}
          <div className="decision-sync-hint">
            {t("attentionInbox.liveExecutingHint")}
          </div>
          {live.latestReply && (
            <div className="decision-sync-live-md">
              <ExpandableMarkdown text={live.latestReply} surface="live" />
            </div>
          )}
          {live.notifications.length > 0 && (
            <RunNotifications
              notifications={live.notifications}
              runId={live.targetRun?.id}
              chatId={item.chatId}
              sessionId={item.sessionId}
              disabled={!item.online || !item.canControl}
              inInbox
              onActedAll={onAllNotificationsActed}
            />
          )}
          <RecentToolsStrip tools={live.recentTools} />
        </div>
      ) : isFollowUpCompleted ? (
        /* Live completed follow-up receipt — replaces stale pre-reply summary */
        <div className="decision-sync-banner" data-tone="positive">
          <div className="decision-sync-head">
            <span className="decision-sync-title">
              <CheckCircle2 className="size-3.5 shrink-0" />
              <span>{t("attentionInbox.liveFollowUpBannerTitle")}</span>
            </span>
            {roundTimeLabel && (
              <span className="decision-card-time">{roundTimeLabel}</span>
            )}
          </div>
          {live.taskPrompt && (
            <div className="decision-sync-prompt">
              {t("attentionInbox.liveFollowUpYourReply", {
                text:
                  live.taskPrompt.length > 140
                    ? `${live.taskPrompt.slice(0, 140)}…`
                    : live.taskPrompt,
              })}
            </div>
          )}
          {live.latestReply && (
            <div className="decision-sync-live-md">
              <ExpandableMarkdown text={live.latestReply} surface="live" onReadReport={onReadReport} />
            </div>
          )}
          {live.notifications.length > 0 && (
            <RunNotifications
              notifications={live.notifications}
              runId={live.targetRun?.id}
              chatId={item.chatId}
              sessionId={item.sessionId}
              disabled={!item.online || !item.canControl}
              inInbox
              onActedAll={onAllNotificationsActed}
            />
          )}
        </div>
      ) : hasLiveMirror ? (
        <>
          {effectiveError && (
            <div className="decision-error-callout">
              <AlertTriangle className="size-3.5 shrink-0" />
              <span className="whitespace-pre-wrap break-words font-mono text-xs">
                {effectiveError}
              </span>
            </div>
          )}

          {liveState.isPending ? (
            <div className="decision-context-block is-loading">
              <LoaderCircle className="size-3.5 animate-spin motion-reduce:animate-none" />
              <span>{t("attentionInbox.loadingContext")}</span>
            </div>
          ) : (
            <div className="decision-live-surface">
              <div className="decision-live-surface-bar">
                <span>
                  {item.topicUpdated || isFollowUpFailed
                    ? t("attentionInbox.contextLatestRound")
                    : t("attentionInbox.contextLiveMirror")}
                </span>
                {roundTimeLabel && (
                  <span className="tabular-nums">{roundTimeLabel}</span>
                )}
              </div>
              <div className="decision-live-surface-body">
                {live.latestReply && (
                  <ExpandableMarkdown text={live.latestReply} surface="live" onReadReport={onReadReport} />
                )}
                {live.notifications.length > 0 && (
                  <RunNotifications
                    notifications={live.notifications}
                    runId={live.targetRun?.id}
                    chatId={item.chatId}
                    sessionId={item.sessionId}
                    disabled={!item.online || !item.canControl}
                    inInbox
                    onActedAll={onAllNotificationsActed}
                  />
                )}
                {(effectiveStatus === "failed" || isFollowUpFailed) && (
                  <RecentToolsStrip tools={live.recentTools} />
                )}
              </div>
            </div>
          )}
        </>
      ) : (
        /* Fallback when offline or pre-dispatch failure has no session transcript */
        <>
          <h3 className="decision-card-title">{item.title}</h3>

          {effectiveError && (
            <div className="decision-error-callout">
              <AlertTriangle className="size-3.5 shrink-0" />
              <span className="whitespace-pre-wrap break-words font-mono text-xs">
                {effectiveError}
              </span>
            </div>
          )}

          {item.subtitle &&
            item.subtitle !== item.title &&
            item.subtitle !== effectiveError &&
            item.subtitle !== run.reportItems?.[0] && (
              <p className="decision-card-summary">{item.subtitle}</p>
            )}

          {run.reportItems && run.reportItems.length > 0 && (
            <div className="decision-findings-box">
              <div className="decision-section-label">
                <ListChecks className="size-3.5" />
                <span>
                  {t("attentionInbox.findingsHeading", {
                    count: run.reportItems.length,
                  })}
                </span>
              </div>
              <ul className="decision-findings-list">
                {run.reportItems.map((entry, idx) => (
                  <li key={idx}>{entry}</li>
                ))}
              </ul>
            </div>
          )}
        </>
      )}

      {/* PR links & diff stats */}
      {(item.pullRequests?.length || item.changeSummary) && (
        <div className="decision-artifacts-stack">
          {item.pullRequests?.map((pr) => {
            const href = `https://github.com/${pr.repository}/pull/${pr.number}`;
            return (
              <div key={href} className="decision-change-strip">
                <span className="inline-flex min-w-0 items-center gap-1.5">
                  <GitPullRequest className="size-3.5 shrink-0 text-(--status-positive)" />
                  <span className="truncate font-medium text-foreground">
                    PR #{pr.number} · {pr.label || pr.repository}
                  </span>
                </span>
                <span className="inline-flex shrink-0 items-center gap-1.5">
                  <Button asChild size="xs" variant="outline">
                    <a
                      href={`${href}/files`}
                      target="_blank"
                      rel="noopener noreferrer"
                    >
                      <Code2 className="size-3" />
                      <span>Diff</span>
                    </a>
                  </Button>
                  <Button asChild size="xs" variant="ghost">
                    <a href={href} target="_blank" rel="noopener noreferrer">
                      <span>PR</span>
                      <ArrowUpRight className="size-3" />
                    </a>
                  </Button>
                </span>
              </div>
            );
          })}

          {item.changeSummary && (
            <div className="decision-change-strip">
              <span className="inline-flex items-center gap-1.5 text-foreground">
                <FileDiff className="size-3.5 text-muted-foreground" />
                <span>
                  {t("attentionInbox.changedFiles", {
                    count: item.changeSummary.files,
                  })}
                </span>
              </span>
              <span className="font-mono tabular-nums">
                <span className="text-(--status-positive)">
                  +{item.changeSummary.additions}
                </span>
                {" / "}
                <span className="text-destructive">
                  -{item.changeSummary.deletions}
                </span>
              </span>
            </div>
          )}
        </div>
      )}

      {/* Linked work items so user sees exact items Accept will promote */}
      {item.linkedIssues && item.linkedIssues.length > 0 && (
        <div className="decision-findings-box">
          <div className="decision-section-label">
            <SquareKanban className="size-3.5" />
            <span>
              {t("attentionInbox.linkedWorksHeading", {
                count: item.linkedIssues.length,
              })}
            </span>
          </div>
          <div className="decision-linked-works">
            {item.linkedIssues.map((linked) => (
              <div key={linked.id} className="decision-linked-work-row">
                <CheckCircle2 className="size-3.5 shrink-0 text-muted-foreground" />
                <span className="min-w-0 flex-1 truncate text-xs text-foreground">
                  {linked.title}
                </span>
                {onOpenWorks && (
                  <button
                    type="button"
                    className="decision-inline-link"
                    onClick={() => onOpenWorks(linked.id, item.hostId)}
                  >
                    {t("attentionInbox.inspectLink")}
                  </button>
                )}
              </div>
            ))}
          </div>
        </div>
      )}

      {/* Event payload preview for event-triggered automations */}
      {run.eventPayload && (
        <div>
          <button
            type="button"
            className="decision-evidence-trigger"
            aria-expanded={payloadOpen}
            onClick={() => setPayloadOpen((prev) => !prev)}
          >
            {payloadOpen ? (
              <ChevronDown className="size-3.5" />
            ) : (
              <ChevronRight className="size-3.5" />
            )}
            <span>{t("attentionInbox.eventPayloadLabel")}</span>
          </button>
          {payloadOpen && (
            <pre className="decision-payload-pre">
              {formatJsonPreview(run.eventPayload)}
            </pre>
          )}
        </div>
      )}
    </div>
  );
}

export function WorkItemDecisionContext({
  item,
  liveState,
  nowMs,
  zh,
  locale,
}: {
  item: AttentionItem;
  liveState: LiveSessionTurnState;
  nowMs: number;
  zh: boolean;
  locale: string;
}) {
  const { t } = useTranslation();
  const issue = item.issue;
  if (!issue) return null;

  const priority = formatPriorityLabel(issue.priority, t);
  const deadline = formatDeadlineBadge(issue, nowMs, zh, locale);
  const fullBody = issue.body?.trim();
  const summaryText = issue.summary?.trim();
  const localNote = issue.localNote?.trim();
  const { live } = liveState;
  const isLiveExecuting =
    live.phase === "executing" || live.phase === "executing_followup";

  return (
    <div className="decision-rich-stack">
      <div className="decision-meta-strip">
        {priority && (
          <span className="decision-pill" data-tone={priority.tone}>
            {priority.label}
          </span>
        )}
        {item.followUpCount && item.followUpCount > 0 && (
          <span className="decision-pill" data-tone="positive">
            {t("attentionInbox.topicFollowUpPill", {
              count: item.followUpCount,
            })}
          </span>
        )}
        {deadline && (
          <span
            className="decision-pill"
            data-tone={deadline.overdue ? "danger" : "attention"}
          >
            <CalendarClock className="size-3" />
            <span>{deadline.label}</span>
          </span>
        )}
        {issue.project && (
          <span className="decision-meta-chip">{issue.project}</span>
        )}
        {issue.meta?.slice(0, 3).map((tag) => (
          <span key={tag} className="decision-meta-chip">
            {tag}
          </span>
        ))}
        {issue.externalUrl && (
          <a
            href={issue.externalUrl}
            target="_blank"
            rel="noopener noreferrer"
            className="decision-meta-link"
          >
            <span>
              {issue.externalRef || issue.sourceName || issue.source}
            </span>
            <ArrowUpRight className="size-3" />
          </a>
        )}
      </div>

      <h3 className="decision-card-title">{item.title}</h3>

      {summaryText && summaryText !== fullBody && (
        <p className="decision-card-summary">{summaryText}</p>
      )}

      {fullBody && (
        <div className="decision-body-box">
          <ExpandableMarkdown text={fullBody} />
        </div>
      )}

      {localNote && (
        <div className="decision-note-callout">
          <StickyNote className="size-3.5 shrink-0 text-muted-foreground" />
          <div className="min-w-0 flex-1 whitespace-pre-wrap break-words text-xs leading-relaxed text-foreground">
            {localNote}
          </div>
        </div>
      )}

      {issue.execution?.sessionId &&
        (isLiveExecuting ? (
          <div className="decision-sync-banner" data-tone="running">
            <div className="decision-sync-head">
              <span className="decision-sync-title">
                <LoaderCircle className="size-3.5 shrink-0 animate-spin motion-reduce:animate-none" />
                <span>{t("attentionInbox.liveExecutingTitle")}</span>
              </span>
            </div>
            {live.taskPrompt && (
              <div className="decision-sync-prompt">
                {t("attentionInbox.liveFollowUpYourReply", {
                  text: live.taskPrompt,
                })}
              </div>
            )}
            <div className="decision-sync-hint">
              {t("attentionInbox.liveExecutingHint")}
            </div>
          </div>
        ) : (
          <LiveSessionMirrorBlock
            sessionId={issue.execution.sessionId}
            online={item.online}
            liveState={liveState}
            headingLabel={
              item.topicUpdated || live.phase === "followup_completed"
                ? t("attentionInbox.contextLatestRound")
                : item.workReason === "review"
                  ? t("attentionInbox.contextWorkDeliverable")
                  : t("attentionInbox.contextWorkExecution")
            }
            locale={locale}
            showTaskPrompt={
              Boolean(item.topicUpdated) ||
              live.phase === "followup_completed"
            }
            showTools
          />
        ))}
    </div>
  );
}
