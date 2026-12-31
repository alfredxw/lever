import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { isDesktopApp } from "@/api/desktop";
import {
  ArrowUpRight,
  Check,
  ChevronDown,
  CircleAlert,
  Clock,
  Coffee,
  GitPullRequest,
  Inbox,
  LoaderCircle,
  MessageCircleQuestion,
  RefreshCw,
  Send,
  Settings2,
  ShieldCheck,
  Sparkles,
  Terminal,
  WifiOff,
  Wrench,
  X,
} from "lucide-react";
import {
  api,
  fetchLocalOverview,
  queryClient,
} from "@/api/client";
import {
  Tray,
  Updates,
  events as desktopEvents,
  type NotificationTarget,
  type TrayAttentionItem,
  type TrayAttentionSnapshot,
  type UpdateState,
} from "@/api/desktop";
import type {
  Agent,
  Answer,
  AttentionSummary,
  AutomationRunBatchResult,
  IssueBatchResult,
  Overview,
  Run,
} from "@/api/types.gen";
import { Button } from "@/components/ui/button";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@/components/ui/popover";
import { preferredMainChat } from "@/components/workbench/chatHistoryModel";
import { AgentAvatar } from "@/features/agents/AgentAvatar";
import { loadSessionCursors } from "@/features/agents/useConversationReadState";
import {
  defaultKeepAwakeSettings,
  nextTrayKeepAwakeMode,
  resolveKeepAwakeMode,
  useKeepAwakeSettings,
  useSaveKeepAwakeSettings,
} from "@/features/runtime/keepAwakeSettings";
import { useProviders } from "@/features/runtime/queries";
import {
  deduplicateSingleHostSubscriptions,
  selectSidebarSummaryRings,
  selectSummaryWindows,
} from "@/features/runtime/subscriptionUsageModel";
import {
  browserTimeZone,
  fmtTokens,
  fmtUsd,
  providerAccent,
  resetCountdown,
  windowLabel,
} from "@/features/usage/format";
import {
  useLocalStatsSummary,
  useSubscriptionUsage,
} from "@/features/usage/queries";
import { useTheme } from "@/hooks/useTheme";
import { syncLanguageFromStorage } from "@/i18n";
import {
  buildTrayActivity,
  formatRelativeElapsed,
  pickDefaultDispatchAgent,
  pickDefaultTrayTabForSnapshot,
  traySnapshotFromBackendSummary,
  type TrayTab,
} from "./trayModel";
import "./tray.css";

const AGENT_STORAGE_KEY = "lever:tray-agent";
const READ_STORAGE_KEY = "lever:read-sessions";

function hostPrefix(hostId: string, isRemote: boolean): string {
  return isRemote && hostId && hostId !== "local"
    ? `/nodes/${encodeURIComponent(hostId)}`
    : "";
}

function isActionablyCleanable(it: TrayAttentionItem): boolean {
  if (!it.cleanable || it.blocking || !it.online || !it.canControl) {
    return false;
  }
  if (it.kind === "automation_run") return Boolean(it.automationRunId);
  if (it.kind === "work_item") return Boolean(it.issueId);
  return false;
}

function formatShortStatus(
  pending: number,
  running: number,
  unread: number,
  offlineHosts: number,
  t: ReturnType<typeof useTranslation>["t"],
  zh: boolean,
): { text: string; tone: "attention" | "running" | "unread" | "idle" } {
  if (pending > 0 && offlineHosts > 0) {
    return {
      text: zh
        ? `${pending} 待处理 · ${offlineHosts} 离线`
        : `${pending} pending · ${offlineHosts} offline`,
      tone: "attention",
    };
  }
  if (pending > 0) {
    return {
      text: t("tray.statusPending", { count: pending }),
      tone: "attention",
    };
  }
  if (offlineHosts > 0) {
    return {
      text: zh
        ? `${offlineHosts} 台主机离线`
        : offlineHosts === 1
          ? "1 host offline"
          : `${offlineHosts} hosts offline`,
      tone: "attention",
    };
  }
  if (running > 0) {
    return {
      text: t("tray.statusRunning", { count: running }),
      tone: "running",
    };
  }
  if (unread > 0) {
    return {
      text: t("tray.statusUnread", { count: unread }),
      tone: "unread",
    };
  }
  return { text: t("tray.statusIdle"), tone: "idle" };
}

function UnifiedPendingCard({
  item,
  agent,
  now,
  zh,
  onOpen,
  onMutated,
}: {
  item: TrayAttentionItem;
  agent?: Agent;
  now: number;
  zh: boolean;
  onOpen: (target: NotificationTarget) => void;
  onMutated: (itemId: string) => void;
}) {
  const { t } = useTranslation();
  const prefix = hostPrefix(item.hostId, item.isRemote);
  const isOffline = item.isRemote && !item.online;

  const action = useMutation({
    mutationFn: async (
      op:
        | { type: "answer"; value: Answer }
        | { type: "allow-run" }
        | { type: "script"; allow: boolean }
        | { type: "pr-fix" }
        | { type: "pr-dismiss" }
        | { type: "clean-auto" }
        | { type: "clean-issue" },
    ) => {
      switch (op.type) {
        case "answer":
          return api(`${prefix}/requests/${encodeURIComponent(item.requestId!)}/answer`, op.value);
        case "allow-run":
          return api(`${prefix}/runs/${encodeURIComponent(item.runId!)}/approvals`, { allow: true });
        case "script":
          return api(
            `${prefix}/script/decisions/${encodeURIComponent(item.scriptDecisionId!)}/answer`,
            { allow: op.allow },
          );
        case "pr-fix":
          return api(
            `${prefix}/sessions/${encodeURIComponent(item.sessionId!)}/pr/send-fix`,
            { alertId: item.prAlertId },
          );
        case "pr-dismiss":
          return api(
            `${prefix}/pr/alerts/${encodeURIComponent(item.prAlertId!)}/dismiss`,
            {},
          );
        case "clean-auto": {
          const result = await api<AutomationRunBatchResult>(
            `${prefix}/tasks/automation-runs/batch`,
            {
              ids: [item.automationRunId!],
              done: true,
              ...(item.hasLinkedIssues ? { dismissLinkedIssues: true } : {}),
              ...(item.automationRunSequence
                ? {
                    resultSequences: {
                      [item.automationRunId!]: item.automationRunSequence,
                    },
                  }
                : {}),
            },
          );
          if (result?.skipped) {
            throw new Error(
              t("attentionInbox.partialUpdate", {
                defaultValue: zh
                  ? "状态已变更，请刷新后重试"
                  : "Item changed; please refresh",
              }),
            );
          }
          return result;
        }
        case "clean-issue": {
          const result = await api<IssueBatchResult>(
            `${prefix}/tasks/issues/batch`,
            {
              ids: [item.issueId!],
              action: item.workReason === "triage" ? "archive" : "done",
            },
          );
          if (result?.skipped) {
            throw new Error(
              t("attentionInbox.partialUpdate", {
                defaultValue: zh
                  ? "状态已变更，请刷新后重试"
                  : "Item changed; please refresh",
              }),
            );
          }
          return result;
        }
      }
    },
    onSuccess: () => {
      onMutated(item.id);
      void queryClient.invalidateQueries({ queryKey: ["attention-summary"] });
    },
  });

  const elapsed = formatRelativeElapsed(item.createdAtMs, now, zh);

  const kindTag = (() => {
    switch (item.kind) {
      case "approval":
        return {
          label: zh ? "审批" : "Approval",
          tone: "attention" as const,
          icon: <ShieldCheck className="size-3.5 text-(--status-attention)" />,
        };
      case "question":
        return {
          label: zh ? "提问" : "Question",
          tone: "attention" as const,
          icon: <MessageCircleQuestion className="size-3.5 text-(--status-attention)" />,
        };
      case "script":
        return {
          label: zh ? "脚本确认" : "Script",
          tone: "attention" as const,
          icon: <Terminal className="size-3.5 text-(--status-attention)" />,
        };
      case "pr_watch":
        return {
          label: "PR/MR",
          tone: "danger" as const,
          icon: <GitPullRequest className="size-3.5 text-destructive" />,
        };
      case "automation_run":
        return {
          label: item.blocking
            ? zh
              ? "待确认"
              : "Needs Action"
            : zh
              ? "自动化"
              : "Automation",
          tone: item.blocking ? ("attention" as const) : ("neutral" as const),
          icon: (
            <Clock
              className={
                item.blocking
                  ? "size-3.5 text-(--status-attention)"
                  : "size-3.5 text-muted-foreground"
              }
            />
          ),
        };
      case "work_item":
        return {
          label: zh ? "工作项" : "Works",
          tone: "neutral" as const,
          icon: <Inbox className="size-3.5 text-muted-foreground" />,
        };
    }
  })();

  return (
    <div
      className={isOffline ? "tray-request-card is-offline" : "tray-request-card"}
      data-kind={item.kind}
    >
      <button
        type="button"
        className="tray-request-head"
        onClick={() => onOpen(item.target)}
      >
        {agent ? (
          <AgentAvatar agent={agent} size="xs" />
        ) : (
          <span className="mt-0.5 shrink-0">{kindTag.icon}</span>
        )}
        <div className="tray-row-body">
          <div className="tray-row-top">
            <span className="tray-row-title">{item.title}</span>
            {elapsed && (
              <span className="tray-row-time tabular-nums">{elapsed}</span>
            )}
          </div>
          <div className="mt-0.5 flex flex-wrap items-center gap-1 text-[11px] text-muted-foreground">
            <span className="tray-kind-tag" data-tone={kindTag.tone}>
              {kindTag.label}
            </span>
            {item.agentName && (
              <span className="max-w-28 truncate">{item.agentName}</span>
            )}
            {item.isRemote && (
              <span className="max-w-28 truncate">
                · {item.hostName}
                {isOffline ? (zh ? "（离线缓存）" : " (offline)") : ""}
              </span>
            )}
          </div>
          {item.subtitle && item.subtitle !== item.title && (
            <span className="tray-row-sub mt-0.5">{item.subtitle}</span>
          )}
        </div>
      </button>

      {item.detail && <pre className="tray-request-detail">{item.detail}</pre>}

      {action.error && (
        <div className="text-xs text-destructive">
          {action.error instanceof Error
            ? action.error.message
            : String(action.error)}
        </div>
      )}

      <div className="tray-request-actions">
        {isOffline || !item.canControl ? (
          <Button
            type="button"
            size="xs"
            variant="outline"
            onClick={() => onOpen(item.target)}
          >
            {zh ? "在主窗口查看" : "View in Lever"}
            <ArrowUpRight className="size-3" />
          </Button>
        ) : item.kind === "question" && item.hasQuestions !== false ? (
          <Button
            type="button"
            size="xs"
            onClick={() => onOpen(item.target)}
          >
            {t("tray.openToAnswer")}
            <ArrowUpRight className="size-3" />
          </Button>
        ) : (item.kind === "approval" || item.kind === "question") && item.requestId ? (
          <>
            {item.options?.map((option) => (
              <Button
                key={option.id}
                type="button"
                size="xs"
                variant={option.allow ? "default" : "outline"}
                disabled={action.isPending}
                onClick={() =>
                  action.mutate({
                    type: "answer",
                    value: {
                      allow: option.allow,
                      optionId: option.id,
                      answers: {},
                    },
                  })
                }
              >
                {option.name}
              </Button>
            ))}
            {!item.options?.some((o) => !o.allow) && (
              <Button
                type="button"
                size="xs"
                variant="outline"
                disabled={action.isPending}
                onClick={() =>
                  action.mutate({
                    type: "answer",
                    value: { allow: false, answers: {} },
                  })
                }
              >
                <X className="size-3" />
                {t("chat.deny")}
              </Button>
            )}
            {item.kind === "approval" && item.allowOnce && item.runId && (
              <Button
                type="button"
                size="xs"
                variant="outline"
                disabled={action.isPending}
                onClick={() => action.mutate({ type: "allow-run" })}
              >
                {t("permissions.allowRun")}
              </Button>
            )}
            {!item.options?.length && (
              <Button
                type="button"
                size="xs"
                disabled={action.isPending}
                onClick={() =>
                  action.mutate({
                    type: "answer",
                    value: { allow: true, answers: {} },
                  })
                }
              >
                {action.isPending ? (
                  <LoaderCircle className="size-3 animate-spin motion-reduce:animate-none" />
                ) : (
                  <Check className="size-3" />
                )}
                {t(item.kind === "approval" ? "chat.allow" : "chat.answer")}
              </Button>
            )}
          </>
        ) : item.kind === "script" && item.scriptDecisionId ? (
          <>
            <Button
              type="button"
              size="xs"
              variant="outline"
              disabled={action.isPending}
              onClick={() => action.mutate({ type: "script", allow: false })}
            >
              <X className="size-3" />
              {t("chat.deny")}
            </Button>
            <Button
              type="button"
              size="xs"
              disabled={action.isPending}
              onClick={() => action.mutate({ type: "script", allow: true })}
            >
              {action.isPending ? (
                <LoaderCircle className="size-3 animate-spin motion-reduce:animate-none" />
              ) : (
                <Check className="size-3" />
              )}
              {t("chat.allow")}
            </Button>
          </>
        ) : item.kind === "pr_watch" && item.prAlertId ? (
          <>
            <Button
              type="button"
              size="xs"
              variant="outline"
              disabled={action.isPending}
              onClick={() => action.mutate({ type: "pr-dismiss" })}
            >
              {zh ? "忽略" : "Dismiss"}
            </Button>
            {item.sessionId && item.prAlertKind !== "watch_paused" && (
              <Button
                type="button"
                size="xs"
                disabled={action.isPending}
                onClick={() => action.mutate({ type: "pr-fix" })}
              >
                {action.isPending ? (
                  <LoaderCircle className="size-3 animate-spin motion-reduce:animate-none" />
                ) : (
                  <Wrench className="size-3" />
                )}
                {zh ? "带日志回会话修" : "Fix in session"}
              </Button>
            )}
          </>
        ) : item.cleanable && item.kind === "automation_run" && item.automationRunId ? (
          <>
            <Button
              type="button"
              size="xs"
              variant="outline"
              disabled={action.isPending}
              onClick={() => action.mutate({ type: "clean-auto" })}
            >
              {zh ? "清理" : "Clear"}
            </Button>
            <Button
              type="button"
              size="xs"
              variant="ghost"
              onClick={() => onOpen(item.target)}
            >
              {zh ? "打开" : "Open"}
              <ArrowUpRight className="size-3" />
            </Button>
          </>
        ) : item.kind === "automation_run" && item.automationRunId ? (
          <>
            <Button
              type="button"
              size="xs"
              variant="outline"
              onClick={() => onOpen(item.target)}
            >
              {zh ? "去处理" : "Review"}
              <ArrowUpRight className="size-3" />
            </Button>
            <Button
              type="button"
              size="xs"
              variant="ghost"
              disabled={action.isPending}
              onClick={() => action.mutate({ type: "clean-auto" })}
            >
              {action.isPending ? (
                <LoaderCircle className="size-3 animate-spin motion-reduce:animate-none" />
              ) : (
                <X className="size-3" />
              )}
              {zh ? "忽略" : "Dismiss"}
            </Button>
          </>
        ) : item.cleanable && item.kind === "work_item" && item.issueId ? (
          <>
            <Button
              type="button"
              size="xs"
              variant="outline"
              disabled={action.isPending}
              onClick={() => action.mutate({ type: "clean-issue" })}
            >
              {item.workReason === "triage"
                ? zh
                  ? "归档"
                  : "Archive"
                : zh
                  ? "标完成"
                  : "Done"}
            </Button>
            <Button
              type="button"
              size="xs"
              variant="ghost"
              onClick={() => onOpen(item.target)}
            >
              {zh ? "打开" : "Open"}
              <ArrowUpRight className="size-3" />
            </Button>
          </>
        ) : (
          <Button
            type="button"
            size="xs"
            variant="outline"
            onClick={() => onOpen(item.target)}
          >
            {zh ? "去处理" : "Review"}
            <ArrowUpRight className="size-3" />
          </Button>
        )}
      </div>
    </div>
  );
}

export function TrayPopoverApp() {
  const { t, i18n: i18nInst } = useTranslation();
  const { setTheme } = useTheme();
  const zh = (i18nInst.resolvedLanguage ?? i18nInst.language).startsWith("zh");
  const desktop = isDesktopApp();

  const [visible, setVisible] = useState(true);
  const [updateState, setUpdateState] = useState<UpdateState | null>(null);
  const [mainSnapshot, setMainSnapshot] =
    useState<TrayAttentionSnapshot | null>(null);
  const [initialSnapshotChecked, setInitialSnapshotChecked] = useState(
    () => !desktop,
  );
  const [optimisticDoneIds, setOptimisticDoneIds] = useState<Set<string>>(
    () => new Set(),
  );
  const lastSnapshotVersionRef = useRef<{
    source: "main" | "backend" | null;
    version: number;
  }>({ source: null, version: 0 });
  const applyMainSnapshot = useCallback((snap: TrayAttentionSnapshot) => {
    const prev = lastSnapshotVersionRef.current;
    const advanced = prev.source !== "main" || snap.updatedAtMs > prev.version;
    if (advanced) {
      lastSnapshotVersionRef.current = {
        source: "main",
        version: snap.updatedAtMs,
      };
      setOptimisticDoneIds(new Set());
    }
    setMainSnapshot(snap);
  }, []);
  const [readCursors, setReadCursors] = useState<Record<string, number>>(() =>
    loadSessionCursors(READ_STORAGE_KEY),
  );
  const [selectedAgentId, setSelectedAgentId] = useState<string | null>(() =>
    localStorage.getItem(AGENT_STORAGE_KEY),
  );
  const [agentMenuOpen, setAgentMenuOpen] = useState(false);
  const [draft, setDraft] = useState("");
  const [dispatched, setDispatched] = useState<{
    agentName: string;
    target: NotificationTarget;
  } | null>(null);
  const [tab, setTab] = useState<TrayTab>("pending");
  const [manualTab, setManualTab] = useState(false);
  const [now, setNow] = useState(Date.now);
  const [refreshing, setRefreshing] = useState(false);

  const inputRef = useRef<HTMLInputElement>(null);

  useEffect(() => {
    document.documentElement.classList.add("tray-surface");
    return () => document.documentElement.classList.remove("tray-surface");
  }, []);

  useEffect(() => {
    const onStorage = (event: StorageEvent) => {
      if (event.key === "lever:theme" && event.newValue) {
        if (
          event.newValue === "system" ||
          event.newValue === "light" ||
          event.newValue === "dark"
        ) {
          setTheme(event.newValue);
        }
      } else if (event.key === "lever:language") {
        syncLanguageFromStorage(event.newValue);
      } else if (event.key === READ_STORAGE_KEY) {
        setReadCursors(loadSessionCursors(READ_STORAGE_KEY));
      }
    };
    window.addEventListener("storage", onStorage);
    return () => window.removeEventListener("storage", onStorage);
  }, [setTheme]);

  // Subscribe to Main Process cached unified attention snapshot (0ms, zero multi-host polling).
  useEffect(() => {
    if (!desktop) return;
    let active = true;
    const loadCachedSnapshot = () => {
      void Tray.getSnapshot()
        .then((snap) => {
          if (!active) return;
          setInitialSnapshotChecked(true);
          if (snap) {
            applyMainSnapshot(snap);
          }
        })
        .catch(() => {
          if (active) setInitialSnapshotChecked(true);
        });
    };
    loadCachedSnapshot();

    const offSnap = desktopEvents.leverTraySnapshot.on((snap) => {
      if (!active) return;
      setInitialSnapshotChecked(true);
      applyMainSnapshot(snap);
    });
    let lastKeepAwakeSig = "";
    const offTray = desktopEvents.leverTrayState.on((nextState) => {
      if (!active) return;
      const sig = `${nextState?.summary?.keepAwakeMode ?? ""}|${nextState?.summary?.keepAwakeActive ?? ""}`;
      if (sig === lastKeepAwakeSig) return;
      lastKeepAwakeSig = sig;
      void queryClient.invalidateQueries({ queryKey: ["keep-awake-settings"] });
    });
    const offVis = desktopEvents.leverTrayVisibility.on((ev) => {
      if (!active) return;
      setVisible(ev.visible);
      if (ev.visible) {
        setManualTab(false);
        setReadCursors(loadSessionCursors(READ_STORAGE_KEY));
        setNow(Date.now());
        loadCachedSnapshot();
        void queryClient.invalidateQueries({ queryKey: ["keep-awake-settings"] });
        if (ev.focusComposer) {
          requestAnimationFrame(() => inputRef.current?.focus());
        }
      } else {
        setAgentMenuOpen(false);
      }
    });
    const offUpdates = desktopEvents.leverUpdateState.on((next) => {
      if (active) setUpdateState(next);
    });
    void Updates.state()
      .then((initial) => {
        if (active) setUpdateState(initial);
      })
      .catch(() => undefined);
    return () => {
      active = false;
      offSnap();
      offTray();
      offVis();
      offUpdates();
    };
  }, [desktop, applyMainSnapshot]);

  useEffect(() => {
    if (!visible) return;
    setNow(Date.now());
    const timer = window.setInterval(() => setNow(Date.now()), 5_000);
    return () => window.clearInterval(timer);
  }, [visible]);

  // Cold-start fallback ONLY when Main Window has not published a snapshot yet
  // (e.g. --background launch before opening Main Window, or plain web preview).
  const needBackendFallback = visible && mainSnapshot === null;
  const backendSummaryQuery = useQuery<AttentionSummary>({
    queryKey: ["attention-summary"],
    queryFn: ({ signal }) =>
      api<AttentionSummary>("/attention/summary", undefined, "GET", signal),
    enabled: needBackendFallback,
    staleTime: 10_000,
    refetchOnWindowFocus: false,
  });

  useEffect(() => {
    if (mainSnapshot !== null || !backendSummaryQuery.dataUpdatedAt) return;
    const prev = lastSnapshotVersionRef.current;
    if (
      prev.source !== "backend" ||
      backendSummaryQuery.dataUpdatedAt > prev.version
    ) {
      lastSnapshotVersionRef.current = {
        source: "backend",
        version: backendSummaryQuery.dataUpdatedAt,
      };
      setOptimisticDoneIds(new Set());
    }
  }, [mainSnapshot, backendSummaryQuery.dataUpdatedAt]);

  // Local overview is kept only for Quick Topic agent selection & local recent chats
  // with long staleTime (no continuous SSE/multi-host polling from tray!).
  const overviewQuery = useQuery<Overview>({
    queryKey: ["overview"],
    queryFn: fetchLocalOverview,
    enabled: visible,
    staleTime: 30_000,
    refetchOnWindowFocus: false,
  });

  const providersQuery = useProviders(visible);
  const timeZone = useMemo(browserTimeZone, []);
  const { subscriptions, refreshAll: refreshLimits } = useSubscriptionUsage(
    providersQuery.data ?? [],
    visible,
  );
  const localSummary = useLocalStatsSummary(timeZone, visible);

  const localActivity = useMemo(
    () => buildTrayActivity(overviewQuery.data, readCursors, t("chat.topic")),
    [overviewQuery.data, readCursors, t],
  );

  const effectiveSnapshot = useMemo<TrayAttentionSnapshot | null>(() => {
    const base =
      mainSnapshot ??
      (backendSummaryQuery.data
        ? traySnapshotFromBackendSummary(backendSummaryQuery.data)
        : null);
    if (!base) return null;
    if (optimisticDoneIds.size === 0) return base;
    const remaining = base.pending.filter((it) => !optimisticDoneIds.has(it.id));
    let onlinePending = 0;
    let offlineCachedPending = 0;
    let blockerCount = 0;
    let cleanableCount = 0;
    for (const it of remaining) {
      if (it.online) {
        onlinePending += 1;
        if (it.blocking) blockerCount += 1;
        if (it.cleanable) cleanableCount += 1;
      } else {
        offlineCachedPending += 1;
      }
    }
    return {
      ...base,
      pending: remaining,
      counts: {
        ...base.counts,
        totalPending: remaining.length,
        onlinePending,
        offlineCachedPending,
        blockerCount,
        cleanableCount,
      },
    };
  }, [mainSnapshot, backendSummaryQuery.data, optimisticDoneIds]);

  const localAgentById = useMemo(() => {
    const map = new Map<string, Agent>();
    for (const a of overviewQuery.data?.agents ?? []) {
      map.set(a.id, a);
    }
    return map;
  }, [overviewQuery.data?.agents]);

  const pendingItems = effectiveSnapshot?.pending ?? [];
  const runningItems = effectiveSnapshot?.running ?? [];
  const offlineHosts = effectiveSnapshot?.offlineHosts ?? [];
  const snapshotLoading =
    effectiveSnapshot === null &&
    (!initialSnapshotChecked ||
      (needBackendFallback && backendSummaryQuery.isPending));
  const totalPendingCount = effectiveSnapshot
    ? effectiveSnapshot.counts.totalPending
    : 0;
  const totalRunningCount = effectiveSnapshot
    ? effectiveSnapshot.counts.runningCount
    : 0;
  const cleanableItems = useMemo(
    () => pendingItems.filter(isActionablyCleanable),
    [pendingItems],
  );

  useEffect(() => {
    if (!manualTab && visible) {
      setTab(pickDefaultTrayTabForSnapshot(effectiveSnapshot, localActivity));
    }
  }, [
    effectiveSnapshot?.counts.totalPending,
    effectiveSnapshot?.counts.runningCount,
    effectiveSnapshot?.counts.offlineHostCount,
    localActivity.pending.length,
    localActivity.running.length,
    manualTab,
    visible,
  ]);

  const agents = useMemo(
    () => (overviewQuery.data?.agents ?? []).filter((a) => !a.archived),
    [overviewQuery.data?.agents],
  );
  const dispatchAgent = useMemo(
    () => pickDefaultDispatchAgent(agents, selectedAgentId),
    [agents, selectedAgentId],
  );

  const chooseAgent = useCallback((agentId: string) => {
    setSelectedAgentId(agentId);
    localStorage.setItem(AGENT_STORAGE_KEY, agentId);
    setAgentMenuOpen(false);
    requestAnimationFrame(() => inputRef.current?.focus());
  }, []);

  const openTarget = useCallback(
    (target: NotificationTarget) => {
      if (desktop) {
        void Tray.openTarget(target);
      } else {
        window.open("/", "_blank");
      }
    },
    [desktop],
  );

  const openMainWindow = useCallback(() => {
    if (desktop) {
      void Tray.showMainWindow();
    } else {
      window.open("/", "_blank");
    }
  }, [desktop]);

  const markOptimisticDone = useCallback((id: string) => {
    setOptimisticDoneIds((prev) => {
      const next = new Set(prev);
      next.add(id);
      return next;
    });
  }, []);

  // Batch clean ONLY cleanable non-blocking online items with valid target IDs
  // (blockers & offline items 100% immune).
  const bulkClean = useMutation({
    mutationFn: async (items: TrayAttentionItem[]) => {
      const safe = items.filter(isActionablyCleanable);
      const autoGroups = new Map<
        string,
        {
          hostId: string;
          isRemote: boolean;
          dismissLinkedIssues: boolean;
          items: TrayAttentionItem[];
          ids: string[];
          seqs: Record<string, number>;
        }
      >();
      const issueGroups = new Map<
        string,
        {
          hostId: string;
          isRemote: boolean;
          action: "archive" | "done";
          items: TrayAttentionItem[];
          ids: string[];
        }
      >();
      for (const it of safe) {
        if (it.kind === "automation_run" && it.automationRunId) {
          const dismissLinkedIssues = Boolean(it.hasLinkedIssues);
          const key = `${it.hostId}:${dismissLinkedIssues ? 1 : 0}`;
          const entry = autoGroups.get(key) ?? {
            hostId: it.hostId,
            isRemote: it.isRemote,
            dismissLinkedIssues,
            items: [],
            ids: [],
            seqs: {},
          };
          entry.items.push(it);
          entry.ids.push(it.automationRunId);
          if (it.automationRunSequence) {
            entry.seqs[it.automationRunId] = it.automationRunSequence;
          }
          autoGroups.set(key, entry);
        } else if (it.kind === "work_item" && it.issueId) {
          const action: "archive" | "done" =
            it.workReason === "triage" ? "archive" : "done";
          const key = `${it.hostId}:${action}`;
          const entry = issueGroups.get(key) ?? {
            hostId: it.hostId,
            isRemote: it.isRemote,
            action,
            items: [],
            ids: [],
          };
          entry.items.push(it);
          entry.ids.push(it.issueId);
          issueGroups.set(key, entry);
        }
      }
      const clearedIds: string[] = [];
      const ops: Promise<void>[] = [];
      for (const group of autoGroups.values()) {
        const prefix = hostPrefix(group.hostId, group.isRemote);
        ops.push(
          api<AutomationRunBatchResult>(
            `${prefix}/tasks/automation-runs/batch`,
            {
              ids: group.ids,
              done: true,
              ...(group.dismissLinkedIssues
                ? { dismissLinkedIssues: true }
                : {}),
              ...(Object.keys(group.seqs).length > 0
                ? { resultSequences: group.seqs }
                : {}),
            },
          ).then((res) => {
            if (!res?.skipped) {
              for (const it of group.items) clearedIds.push(it.id);
            }
          }),
        );
      }
      for (const group of issueGroups.values()) {
        const prefix = hostPrefix(group.hostId, group.isRemote);
        ops.push(
          api<IssueBatchResult>(`${prefix}/tasks/issues/batch`, {
            ids: group.ids,
            action: group.action,
          }).then((res) => {
            if (res?.results?.length) {
              const skippedIds = new Set(
                res.results
                  .filter((r) => r.outcome === "skipped")
                  .map((r) => r.id),
              );
              for (const it of group.items) {
                if (it.issueId && !skippedIds.has(it.issueId)) {
                  clearedIds.push(it.id);
                }
              }
            } else if (!res?.skipped) {
              for (const it of group.items) clearedIds.push(it.id);
            }
          }),
        );
      }
      await Promise.all(ops);
      return clearedIds;
    },
    onSuccess: (clearedIds) => {
      if (clearedIds.length > 0) {
        setOptimisticDoneIds((prev) => {
          const next = new Set(prev);
          for (const id of clearedIds) next.add(id);
          return next;
        });
      }
      void queryClient.invalidateQueries({ queryKey: ["attention-summary"] });
    },
  });

  const dispatchTopic = useMutation({
    mutationFn: async (text: string) => {
      if (!dispatchAgent) {
        throw new Error(t("tray.noAgentAvailable"));
      }
      const existingChat = overviewQuery.data
        ? preferredMainChat(overviewQuery.data, dispatchAgent.id)
        : undefined;
      const payload = existingChat
        ? {
            commandId: crypto.randomUUID(),
            chatId: existingChat.id,
            operation: "topic",
            text,
          }
        : {
            commandId: crypto.randomUUID(),
            agentId: dispatchAgent.id,
            operation: "topic",
            text,
          };
      const run = await api<Run>("/messages", payload);
      return {
        agentName: dispatchAgent.name,
        target: {
          kind: "chat",
          chatId: run.chatId,
          topicId: run.sessionId,
          runId: run.id,
        } satisfies NotificationTarget,
      };
    },
    onSuccess: (result) => {
      setDraft("");
      setDispatched(result);
      setTab("running");
      setManualTab(true);
      void queryClient.invalidateQueries({ queryKey: ["overview"] });
      void queryClient.invalidateQueries({ queryKey: ["attention-summary"] });
    },
  });

  const handleRefresh = useCallback(async () => {
    setRefreshing(true);
    try {
      const jobs: Promise<unknown>[] = [
        overviewQuery.refetch(),
        refreshLimits(),
        localSummary.refetch(),
      ];
      if (desktop) {
        jobs.push(
          Tray.getSnapshot()
            .then((snap) => {
              if (snap) {
                applyMainSnapshot(snap);
              }
            })
            .catch(() => undefined),
        );
      }
      if (needBackendFallback) {
        jobs.push(backendSummaryQuery.refetch());
      }
      await Promise.all(jobs);
    } finally {
      setRefreshing(false);
    }
  }, [
    overviewQuery,
    refreshLimits,
    localSummary,
    desktop,
    applyMainSnapshot,
    needBackendFallback,
    backendSummaryQuery,
  ]);

  const keepAwakeQuery = useKeepAwakeSettings(visible);
  const saveKeepAwake = useSaveKeepAwakeSettings();
  const keepAwake =
    keepAwakeQuery.data ??
    overviewQuery.data?.keepAwakeSettings ??
    defaultKeepAwakeSettings;
  const keepAwakeMode = resolveKeepAwakeMode(keepAwake);
  const keepAwakeActive = Boolean(keepAwake.active);
  const keepAwakeTitle = (() => {
    if (keepAwakeMode === "always") return t("tray.keepAwakeAlways");
    if (keepAwakeActive) {
      return keepAwake.reason === "remote_ac"
        ? t("tray.keepAwakeRemoteAC")
        : t("tray.keepAwakeOn");
    }
    if (keepAwakeMode === "remote_ac" && keepAwake.reason === "on_battery") {
      return t("tray.keepAwakeBattery");
    }
    return t("tray.keepAwakeOff");
  })();

  const toggleKeepAwake = useCallback(() => {
    const next = nextTrayKeepAwakeMode(keepAwake);
    saveKeepAwake.mutate({ enabled: next !== "off", mode: next });
  }, [keepAwake, saveKeepAwake]);

  const statusInfo = formatShortStatus(
    totalPendingCount,
    totalRunningCount,
    localActivity.unreadCount,
    offlineHosts.length,
    t,
    zh,
  );

  const today = localSummary.data?.today;
  const hasTodayStats = Boolean(
    today && (today.tokens > 0 || today.costUsd > 0),
  );
  const showUsageStrip = subscriptions.length > 0 || hasTodayStats;
  const showUpdateBar =
    updateState &&
    (updateState.status === "ready" || updateState.status === "available") &&
    Boolean(updateState.version);

  const runStatusLabel = (status: string) => {
    switch (status) {
      case "starting":
        return t("tray.runStarting");
      case "waiting_user":
        return t("tray.runWaiting");
      case "cancelling":
        return t("tray.runCancelling");
      case "unknown":
        return t("tray.runUnknown");
      default:
        return t("tray.runRunning");
    }
  };

  return (
    <div className="tray-shell">
      {/* Header */}
      <header className="tray-header">
        <div className="tray-brand">
          <span className="tray-mark" aria-hidden="true">
            L
          </span>
          <span
            className="tray-status-pill tabular-nums"
            data-tone={statusInfo.tone}
          >
            <span className="tray-dot" data-tone={statusInfo.tone} />
            <span>{statusInfo.text}</span>
          </span>
        </div>

        <div className="tray-header-actions">
          {desktop && (
            <Button
              type="button"
              variant={keepAwakeActive ? "secondary" : "ghost"}
              size="icon-xs"
              disabled={saveKeepAwake.isPending}
              aria-label={t("tray.keepAwake")}
              aria-pressed={keepAwakeActive}
              title={keepAwakeTitle}
              onClick={toggleKeepAwake}
            >
              <Coffee
                className={
                  keepAwakeActive
                    ? "size-3.5 text-(--status-attention)"
                    : "size-3.5 text-muted-foreground"
                }
              />
            </Button>
          )}
          <Button
            type="button"
            variant="ghost"
            size="icon-xs"
            aria-label={t("common.refresh")}
            title={t("common.refresh")}
            disabled={refreshing}
            onClick={() => void handleRefresh()}
          >
            <RefreshCw
              className={
                refreshing
                  ? "size-3.5 animate-spin text-muted-foreground motion-reduce:animate-none"
                  : "size-3.5 text-muted-foreground"
              }
            />
          </Button>
          <Button
            type="button"
            variant="ghost"
            size="icon-xs"
            aria-label={t("tray.settings")}
            title={t("tray.settings")}
            onClick={() => openTarget({ kind: "settings", section: "general" })}
          >
            <Settings2 className="size-3.5 text-muted-foreground" />
          </Button>
          <Button
            type="button"
            variant="ghost"
            size="xs"
            onClick={openMainWindow}
            className="px-2 text-xs"
          >
            {t("tray.openLever")}
            <ArrowUpRight className="size-3" />
          </Button>
        </div>
      </header>

      {/* Explicit Offline Hosts Strip (NEVER collapse offline hosts to 0) */}
      {offlineHosts.length > 0 && (
        <div className="tray-offline-strip" role="status">
          <div className="flex min-w-0 items-center gap-1.5">
            <WifiOff className="size-3.5 shrink-0 text-(--status-attention)" />
            <span className="truncate">
              {offlineHosts.length === 1 ? (
                <>
                  <strong>{offlineHosts[0].name}</strong>{" "}
                  {zh ? "已离线" : "offline"}
                  {(() => {
                    const ts = Date.parse(
                      offlineHosts[0].lastSyncedAt ||
                        offlineHosts[0].lastSeenAt ||
                        "",
                    );
                    const rel = Number.isFinite(ts)
                      ? formatRelativeElapsed(ts, now, zh)
                      : "";
                    return rel
                      ? zh
                        ? ` · 最后同步 ${rel}前`
                        : ` · synced ${rel} ago`
                      : "";
                  })()}
                  {offlineHosts[0].cachedPendingCount > 0
                    ? zh
                      ? `（${offlineHosts[0].cachedPendingCount} 条缓存）`
                      : ` (${offlineHosts[0].cachedPendingCount} cached)`
                    : ""}
                </>
              ) : zh ? (
                `${offlineHosts.length} 台远端主机已离线（未折算为 0）`
              ) : (
                `${offlineHosts.length} remote hosts offline`
              )}
            </span>
          </div>
          <Button
            type="button"
            variant="ghost"
            size="xs"
            className="h-5 shrink-0 px-1.5 text-[11px]"
            onClick={() =>
              openTarget({
                kind: "inbox",
                nodeId: offlineHosts[0].hostId,
              })
            }
          >
            {zh ? "查看" : "View"}
          </Button>
        </div>
      )}

      {/* Quick Topic Composer */}
      <form
        className="tray-composer"
        onSubmit={(event) => {
          event.preventDefault();
          const trimmed = draft.trim();
          if (!trimmed || dispatchTopic.isPending || !dispatchAgent) return;
          dispatchTopic.mutate(trimmed);
        }}
      >
        <div className="tray-composer-box">
          <input
            ref={inputRef}
            type="text"
            className="tray-composer-input"
            value={draft}
            onChange={(event) => {
              setDraft(event.target.value);
              if (dispatched) setDispatched(null);
            }}
            placeholder={
              dispatchAgent
                ? t("tray.quickTopicPlaceholder", { name: dispatchAgent.name })
                : t("tray.noAgentAvailable")
            }
            disabled={!dispatchAgent || dispatchTopic.isPending}
            aria-label={t("tray.quickTopicAria")}
          />
          <Button
            type="submit"
            size="icon-xs"
            variant={draft.trim() ? "default" : "ghost"}
            disabled={!draft.trim() || !dispatchAgent || dispatchTopic.isPending}
            aria-label={t("tray.sendTopic")}
            title={t("tray.sendTopic")}
          >
            {dispatchTopic.isPending ? (
              <LoaderCircle className="size-3.5 animate-spin motion-reduce:animate-none" />
            ) : (
              <Send className="size-3.5" />
            )}
          </Button>
        </div>

        <div className="tray-composer-meta">
          <Popover open={agentMenuOpen} onOpenChange={setAgentMenuOpen}>
            <PopoverTrigger asChild>
              <button
                type="button"
                className="tray-agent-trigger"
                disabled={agents.length === 0}
              >
                {dispatchAgent ? (
                  <>
                    <AgentAvatar agent={dispatchAgent} size="xs" />
                    <span className="truncate">{dispatchAgent.name}</span>
                  </>
                ) : (
                  <span className="text-muted-foreground">
                    {t("tray.noAgentAvailable")}
                  </span>
                )}
                <ChevronDown className="size-3 shrink-0 text-muted-foreground" />
              </button>
            </PopoverTrigger>
            <PopoverContent align="start" sideOffset={4} className="w-52 p-1">
              <div className="max-h-48 overflow-y-auto">
                {agents.map((agent) => (
                  <button
                    key={agent.id}
                    type="button"
                    className="flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left text-xs transition-colors hover:bg-control-hover focus-visible:bg-control-focus focus-visible:outline-none"
                    onClick={() => chooseAgent(agent.id)}
                  >
                    <AgentAvatar agent={agent} size="xs" />
                    <span className="flex-1 truncate font-medium">
                      {agent.name}
                    </span>
                    {dispatchAgent?.id === agent.id && (
                      <Check className="size-3.5 shrink-0 text-foreground" />
                    )}
                  </button>
                ))}
              </div>
            </PopoverContent>
          </Popover>

          <span className="text-[11px] text-muted-foreground">
            {t("tray.quickTopicHint")}
          </span>
        </div>

        {dispatchTopic.error && (
          <div className="text-xs text-destructive">
            {dispatchTopic.error instanceof Error
              ? dispatchTopic.error.message
              : String(dispatchTopic.error)}
          </div>
        )}

        {dispatched && (
          <div className="tray-dispatch-banner">
            <span className="truncate">
              {t("tray.dispatchedTo", { name: dispatched.agentName })}
            </span>
            <Button
              type="button"
              variant="ghost"
              size="xs"
              className="h-5 px-1.5 text-xs"
              onClick={() => openTarget(dispatched.target)}
            >
              {t("tray.viewTopic")}
              <ArrowUpRight className="size-3" />
            </Button>
          </div>
        )}
      </form>

      {/* Activity Tabs */}
      <div
        className="tray-tabs"
        role="tablist"
        aria-label={t("tray.activityTabs")}
      >
        <button
          type="button"
          role="tab"
          className="tray-tab"
          aria-selected={tab === "pending"}
          onClick={() => {
            setTab("pending");
            setManualTab(true);
          }}
        >
          <span>{t("tray.tabPending")}</span>
          {totalPendingCount > 0 && (
            <span
              className="tray-tab-count tabular-nums"
              data-tone="attention"
            >
              {totalPendingCount}
            </span>
          )}
        </button>

        <button
          type="button"
          role="tab"
          className="tray-tab"
          aria-selected={tab === "running"}
          onClick={() => {
            setTab("running");
            setManualTab(true);
          }}
        >
          <span>{t("tray.tabRunning")}</span>
          {totalRunningCount > 0 && (
            <span className="tray-tab-count tabular-nums" data-tone="running">
              {totalRunningCount}
            </span>
          )}
        </button>

        <button
          type="button"
          role="tab"
          className="tray-tab"
          aria-selected={tab === "recent"}
          onClick={() => {
            setTab("recent");
            setManualTab(true);
          }}
        >
          <span>{t("tray.tabRecent")}</span>
          {localActivity.unreadCount > 0 && (
            <span className="tray-tab-count tabular-nums">
              {localActivity.unreadCount}
            </span>
          )}
        </button>
      </div>

      {/* Tab Content */}
      <div className="tray-list" role="tabpanel">
        {tab === "pending" &&
          (snapshotLoading ? (
            <div className="tray-empty">
              <LoaderCircle className="size-4 animate-spin text-muted-foreground motion-reduce:animate-none" />
            </div>
          ) : pendingItems.length > 0 ? (
            pendingItems.map((item) => (
              <UnifiedPendingCard
                key={item.id}
                item={item}
                agent={
                  !item.isRemote && item.agentId
                    ? localAgentById.get(item.agentId)
                    : undefined
                }
                now={now}
                zh={zh}
                onOpen={openTarget}
                onMutated={markOptimisticDone}
              />
            ))
          ) : (
            <div className="tray-empty">
              <span>
                {offlineHosts.length > 0
                  ? zh
                    ? `在线主机已清空，但有 ${offlineHosts.length} 台主机离线（未折算为 0）`
                    : offlineHosts.length === 1
                      ? "Online hosts clear; 1 host offline"
                      : `Online hosts clear; ${offlineHosts.length} hosts offline`
                  : t("tray.emptyPending")}
              </span>
            </div>
          ))}

        {tab === "running" &&
          (snapshotLoading ? (
            <div className="tray-empty">
              <LoaderCircle className="size-4 animate-spin text-muted-foreground motion-reduce:animate-none" />
            </div>
          ) : runningItems.length > 0 ? (
            runningItems.map((item) => {
              const elapsed = formatRelativeElapsed(item.startedAtMs, now, zh);
              const agent =
                !item.isRemote && item.agentId
                  ? localAgentById.get(item.agentId)
                  : undefined;
              return (
                <button
                  key={item.id}
                  type="button"
                  className="tray-row"
                  onClick={() => openTarget(item.target)}
                >
                  {agent ? (
                    <AgentAvatar agent={agent} size="xs" />
                  ) : (
                    <LoaderCircle className="mt-0.5 size-4 animate-spin text-(--status-positive) motion-reduce:animate-none" />
                  )}
                  <div className="tray-row-body">
                    <div className="tray-row-top">
                      <span className="tray-row-title">{item.title}</span>
                      {elapsed && (
                        <span className="tray-row-time tabular-nums">
                          {elapsed}
                        </span>
                      )}
                    </div>
                    <span className="tray-row-sub">
                      {item.agentName ? `${item.agentName} · ` : ""}
                      {item.isRemote ? `${item.hostName} · ` : ""}
                      <span className="text-(--status-positive)">
                        {runStatusLabel(item.status)}
                      </span>
                      {item.subtitle ? ` · ${item.subtitle}` : ""}
                    </span>
                  </div>
                </button>
              );
            })
          ) : (
            <div className="tray-empty">
              <span>{t("tray.emptyRunning")}</span>
            </div>
          ))}

        {tab === "recent" &&
          (localActivity.recent.length > 0 ? (
            localActivity.recent.map((item) => {
              const elapsed = formatRelativeElapsed(
                item.lastActivityMs,
                now,
                zh,
              );
              return (
                <button
                  key={item.id}
                  type="button"
                  className="tray-row"
                  onClick={() => openTarget(item.target)}
                >
                  <div className="relative shrink-0">
                    {item.agent ? (
                      <AgentAvatar agent={item.agent} size="xs" />
                    ) : (
                      <span className="inline-block size-5 rounded-full bg-muted" />
                    )}
                    {item.unread && (
                      <span
                        className="absolute -right-0.5 -top-0.5 size-2 rounded-full bg-foreground ring-1 ring-background"
                        aria-hidden="true"
                      />
                    )}
                  </div>
                  <div className="tray-row-body">
                    <div className="tray-row-top">
                      <span
                        className={
                          item.unread
                            ? "tray-row-title font-semibold"
                            : "tray-row-title"
                        }
                      >
                        {item.title}
                      </span>
                      {elapsed && (
                        <span className="tray-row-time tabular-nums">
                          {elapsed}
                        </span>
                      )}
                    </div>
                    <span className="tray-row-sub">
                      {item.failed && (
                        <CircleAlert className="mr-1 inline size-3 align-text-bottom text-destructive" />
                      )}
                      {item.agent?.name ? `${item.agent.name}` : ""}
                      {item.preview
                        ? `${item.agent?.name ? " · " : ""}${item.preview}`
                        : ""}
                    </span>
                  </div>
                </button>
              );
            })
          ) : (
            <div className="tray-empty">
              <span>{t("tray.emptyRecent")}</span>
            </div>
          ))}
      </div>

      {/* Batch clean bar (only cleanable non-blocking online items; blockers immune) */}
      {tab === "pending" && (cleanableItems.length > 0 || Boolean(bulkClean.error)) && (
        <div className="tray-clean-bar flex-col items-stretch gap-1">
          {cleanableItems.length > 0 && (
            <div className="flex items-center justify-between gap-2">
              <span className="tabular-nums">
                {zh
                  ? `阻塞项 ${effectiveSnapshot?.counts.blockerCount ?? 0} 受保护`
                  : `${effectiveSnapshot?.counts.blockerCount ?? 0} blockers protected`}
              </span>
              <Button
                type="button"
                variant="outline"
                size="xs"
                disabled={bulkClean.isPending}
                onClick={() => bulkClean.mutate(cleanableItems)}
              >
                {bulkClean.isPending && (
                  <LoaderCircle className="size-3 animate-spin motion-reduce:animate-none" />
                )}
                {zh
                  ? `清理 ${cleanableItems.length} 条可清理项`
                  : `Clear ${cleanableItems.length} cleanable`}
              </Button>
            </div>
          )}
          {bulkClean.error && (
            <div className="text-[11px] text-destructive">
              {bulkClean.error instanceof Error
                ? bulkClean.error.message
                : String(bulkClean.error)}
            </div>
          )}
        </div>
      )}

      {/* Subscription Quota & Today's Usage Strip */}
      {showUsageStrip && (
        <section className="tray-usage" aria-label={t("tray.usageSection")}>
          <div className="tray-usage-head">
            <span className="tray-usage-title">
              {subscriptions.length > 0
                ? t("usage.title")
                : t("tray.todayUsage")}
            </span>
            <button
              type="button"
              className="tray-usage-link"
              onClick={() => openTarget({ kind: "settings", section: "usage" })}
            >
              {hasTodayStats && today && (
                <span className="tabular-nums">
                  {today.costUsd > 0 ? fmtUsd(today.costUsd) : ""}
                  {today.costUsd > 0 && today.tokens > 0 ? " · " : ""}
                  {today.tokens > 0 ? fmtTokens(today.tokens) : ""}
                </span>
              )}
              <ArrowUpRight className="size-3" />
            </button>
          </div>

          {subscriptions.length > 0 && (
            <div className="tray-quota-grid">
              {selectSidebarSummaryRings(
                deduplicateSingleHostSubscriptions(subscriptions)
                  .map((item) => item.subscription)
                  .filter((sub) => sub.windows.length > 0),
                3,
              ).map((sub, idx) => {
                const win = selectSummaryWindows(
                  sub.windows,
                  sub.provider.type || sub.provider.id,
                )[0];
                if (!win) return null;
                const remaining = Math.max(
                  0,
                  Math.min(100, Math.round(100 - win.usedPercent)),
                );
                const resetMs = win.resetsAt ? Date.parse(win.resetsAt) : NaN;
                const countdown =
                  Number.isFinite(resetMs) && resetMs > now
                    ? resetCountdown(resetMs - now)
                    : "";
                const fillColor =
                  remaining <= 10
                    ? "var(--destructive)"
                    : remaining <= 30
                      ? "var(--status-attention)"
                      : providerAccent(sub.provider.type || sub.provider.id, idx);

                return (
                  <div key={sub.provider.id} className="tray-quota-row">
                    <div className="tray-quota-meta col-span-2">
                      <span className="truncate font-medium text-foreground">
                        {sub.provider.name}
                        <span className="ml-1.5 font-normal text-muted-foreground">
                          {windowLabel(win, t)}
                        </span>
                      </span>
                      <span className="shrink-0 tabular-nums text-muted-foreground">
                        <span
                          className={
                            remaining <= 10
                              ? "font-semibold text-destructive"
                              : remaining <= 30
                                ? "font-semibold text-(--status-attention)"
                                : "font-medium text-foreground"
                          }
                        >
                          {remaining}%
                        </span>
                        {countdown ? ` · ${countdown}` : ""}
                      </span>
                    </div>
                    <div className="tray-quota-track">
                      <div
                        className="tray-quota-fill"
                        style={{
                          width: `${remaining}%`,
                          backgroundColor: fillColor,
                        }}
                      />
                    </div>
                  </div>
                );
              })}
            </div>
          )}
        </section>
      )}

      {/* Update Banner */}
      {showUpdateBar && updateState && (
        <button
          type="button"
          className="tray-update-bar"
          onClick={() => openTarget({ kind: "settings", section: "updates" })}
        >
          <span className="inline-flex min-w-0 items-center gap-1.5">
            <Sparkles className="size-3.5 shrink-0 text-(--status-attention)" />
            <span className="truncate">
              {updateState.status === "ready"
                ? t("tray.updateReady", { version: updateState.version })
                : t("tray.updateAvailable", { version: updateState.version })}
            </span>
          </span>
          <ArrowUpRight className="size-3.5 shrink-0 text-muted-foreground" />
        </button>
      )}
    </div>
  );
}
