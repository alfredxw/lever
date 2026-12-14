import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { isDesktopApp } from "@/api/desktop";
import {
  ArrowUpRight,
  Check,
  ChevronDown,
  CircleAlert,
  Coffee,
  LoaderCircle,
  MessageCircleQuestion,
  RefreshCw,
  Send,
  Settings2,
  ShieldCheck,
  Sparkles,
  X,
} from "lucide-react";
import {
  api,
  connectEvents,
  fetchLocalOverview,
  queryClient,
} from "@/api/client";
import {
  Tray,
  Updates,
  events as desktopEvents,
  type NotificationTarget,
  type UpdateState,
} from "@/api/desktop";
import type { Answer, Overview, Run } from "@/api/types.gen";
import { Button } from "@/components/ui/button";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@/components/ui/popover";
import { preferredAgentChat } from "@/components/workbench/chatHistoryModel";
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
import { selectSummaryWindows } from "@/features/runtime/subscriptionUsageModel";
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
import i18n, { syncLanguageFromStorage } from "@/i18n";
import {
  buildTrayActivity,
  formatRelativeElapsed,
  pickDefaultDispatchAgent,
  pickDefaultTrayTab,
  type TrayPendingItem,
  type TrayTab,
} from "./trayModel";
import "./tray.css";

const AGENT_STORAGE_KEY = "lever:tray-agent";
const READ_STORAGE_KEY = "lever:read-sessions";

function formatShortStatus(
  pending: number,
  running: number,
  unread: number,
  t: ReturnType<typeof useTranslation>["t"],
): { text: string; tone: "attention" | "running" | "unread" | "idle" } {
  if (pending > 0) {
    return {
      text: t("tray.statusPending", { count: pending }),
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

function PendingRequestCard({
  item,
  now,
  zh,
  onOpen,
}: {
  item: TrayPendingItem;
  now: number;
  zh: boolean;
  onOpen: (target: NotificationTarget) => void;
}) {
  const { t } = useTranslation();
  const { request } = item;
  const isApproval = request.kind === "approval";
  const isQuestion =
    request.kind === "question" && (request.questions?.length ?? 0) > 0;

  const answer = useMutation({
    mutationFn: (value: Answer | "allow-run") =>
      value === "allow-run"
        ? api(`/runs/${request.runId}/approvals`, { allow: true })
        : api(`/requests/${request.id}/answer`, value),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["overview"] });
    },
  });

  const elapsed = formatRelativeElapsed(item.createdAtMs, now, zh);

  return (
    <div className="tray-request-card" data-kind={request.kind}>
      <button
        type="button"
        className="tray-request-head"
        onClick={() => onOpen(item.target)}
      >
        {item.agent ? (
          <AgentAvatar agent={item.agent} size="xs" />
        ) : (
          <span className="mt-0.5 text-(--status-attention)">
            {isApproval ? (
              <ShieldCheck className="size-4" />
            ) : (
              <MessageCircleQuestion className="size-4" />
            )}
          </span>
        )}
        <div className="tray-row-body">
          <div className="tray-row-top">
            <span className="tray-row-title">{item.title}</span>
            {elapsed && (
              <span className="tray-row-time tabular-nums">{elapsed}</span>
            )}
          </div>
          <span className="tray-row-sub">
            {item.agent?.name ? `${item.agent.name} · ` : ""}
            {item.subtitle ||
              t(
                isApproval
                  ? "tray.approvalNeeded"
                  : "tray.inputNeeded",
              )}
          </span>
        </div>
      </button>

      {item.detail && <pre className="tray-request-detail">{item.detail}</pre>}

      {answer.error && (
        <div className="text-xs text-destructive">
          {answer.error instanceof Error
            ? answer.error.message
            : String(answer.error)}
        </div>
      )}

      <div className="tray-request-actions">
        {isQuestion ? (
          <Button
            type="button"
            size="xs"
            onClick={() => onOpen(item.target)}
          >
            {t("tray.openToAnswer")}
            <ArrowUpRight className="size-3" />
          </Button>
        ) : (
          <>
            {request.options?.map((option) => (
              <Button
                key={option.id}
                type="button"
                size="xs"
                variant={option.allow ? "default" : "outline"}
                disabled={answer.isPending}
                onClick={() =>
                  answer.mutate({
                    allow: option.allow,
                    optionId: option.id,
                    answers: {},
                  })
                }
              >
                {option.name}
              </Button>
            ))}
            {!request.options?.some((option) => !option.allow) && (
              <Button
                type="button"
                size="xs"
                variant="outline"
                disabled={answer.isPending}
                onClick={() => answer.mutate({ allow: false, answers: {} })}
              >
                <X className="size-3" />
                {t("chat.deny")}
              </Button>
            )}
            {isApproval && request.allowOnce && (
              <Button
                type="button"
                size="xs"
                variant="outline"
                disabled={answer.isPending}
                onClick={() => answer.mutate("allow-run")}
              >
                {t("permissions.allowRun")}
              </Button>
            )}
            {!request.options?.length && (
              <Button
                type="button"
                size="xs"
                disabled={answer.isPending}
                onClick={() => answer.mutate({ allow: true, answers: {} })}
              >
                {answer.isPending ? (
                  <LoaderCircle className="size-3 animate-spin motion-reduce:animate-none" />
                ) : (
                  <Check className="size-3" />
                )}
                {t(isApproval ? "chat.allow" : "chat.answer")}
              </Button>
            )}
          </>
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

  // Mark document root for transparent vibrancy surface.
  useEffect(() => {
    document.documentElement.classList.add("tray-surface");
    return () => document.documentElement.classList.remove("tray-surface");
  }, []);

  // Sync theme, language, and read cursors written by the main window.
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

  // Subscribe to native tray state, visibility, and desktop update state.
  useEffect(() => {
    if (!desktop) return;
    let active = true;
    const offTray = desktopEvents.leverTrayState.on(() => {
      if (active) {
        void queryClient.invalidateQueries({ queryKey: ["keep-awake-settings"] });
      }
    });
    const offVis = desktopEvents.leverTrayVisibility.on((ev) => {
      if (!active) return;
      setVisible(ev.visible);
      if (ev.visible) {
        setManualTab(false);
        setReadCursors(loadSessionCursors(READ_STORAGE_KEY));
        setNow(Date.now());
        void queryClient.invalidateQueries({ queryKey: ["overview"] });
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
      offTray();
      offVis();
      offUpdates();
    };
  }, [desktop]);

  // Tick elapsed clocks only while panel is open.
  useEffect(() => {
    if (!visible) return;
    setNow(Date.now());
    const timer = window.setInterval(() => setNow(Date.now()), 5_000);
    return () => window.clearInterval(timer);
  }, [visible]);

  const overviewQuery = useQuery<Overview>({
    queryKey: ["overview"],
    queryFn: fetchLocalOverview,
    enabled: visible,
    subscribed: visible,
    staleTime: 10_000,
    refetchOnWindowFocus: true,
  });

  // Only keep the local realtime stream open while the tray flyout is visible
  // so a hidden popover does not duplicate main-window overview traffic.
  useEffect(() => {
    if (!visible || !overviewQuery.isSuccess) return;
    return connectEvents(0);
  }, [visible, overviewQuery.isSuccess]);

  const providersQuery = useProviders(visible);
  const timeZone = useMemo(browserTimeZone, []);
  const { subscriptions, refreshAll: refreshLimits } = useSubscriptionUsage(
    providersQuery.data ?? [],
    visible,
  );
  const localSummary = useLocalStatsSummary(timeZone, visible);

  const activity = useMemo(
    () =>
      buildTrayActivity(
        overviewQuery.data,
        readCursors,
        t("chat.topic"),
      ),
    [overviewQuery.data, readCursors, t],
  );

  // Choose smart default tab when opening panel, without overriding manual user selection.
  useEffect(() => {
    if (!manualTab && visible) {
      setTab(pickDefaultTrayTab(activity));
    }
  }, [activity.pending.length, activity.running.length, manualTab, visible]);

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

  const dispatchTopic = useMutation({
    mutationFn: async (text: string) => {
      if (!dispatchAgent) {
        throw new Error(t("tray.noAgentAvailable"));
      }
      const chats = overviewQuery.data?.chats ?? [];
      const existingChat = preferredAgentChat(chats, dispatchAgent.id);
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
    },
  });

  const handleRefresh = useCallback(async () => {
    setRefreshing(true);
    try {
      await Promise.all([
        overviewQuery.refetch(),
        refreshLimits(),
        localSummary.refetch(),
      ]);
    } finally {
      setRefreshing(false);
    }
  }, [overviewQuery, refreshLimits, localSummary]);

  const keepAwakeQuery = useKeepAwakeSettings(visible);
  const saveKeepAwake = useSaveKeepAwakeSettings();
  const keepAwake =
    keepAwakeQuery.data ??
    overviewQuery.data?.keepAwakeSettings ??
    defaultKeepAwakeSettings;
  const keepAwakeMode = resolveKeepAwakeMode(keepAwake);
  const keepAwakeActive = Boolean(keepAwake.active);
  const keepAwakeTitle = (() => {
    if (keepAwakeMode === "always") {
      return t("tray.keepAwakeAlways");
    }
    if (keepAwakeActive) {
      if (keepAwake.reason === "remote_ac") {
        return t("tray.keepAwakeRemoteAC");
      }
      return t("tray.keepAwakeOn");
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
    activity.pending.length,
    activity.running.length,
    activity.unreadCount,
    t,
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
          <span className="tray-status-pill tabular-nums" data-tone={statusInfo.tone}>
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
            <PopoverContent
              align="start"
              sideOffset={4}
              className="w-52 p-1"
            >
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
      <div className="tray-tabs" role="tablist" aria-label={t("tray.activityTabs")}>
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
          {activity.pending.length > 0 && (
            <span
              className="tray-tab-count tabular-nums"
              data-tone="attention"
            >
              {activity.pending.length}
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
          {activity.running.length > 0 && (
            <span className="tray-tab-count tabular-nums" data-tone="running">
              {activity.running.length}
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
          {activity.unreadCount > 0 && (
            <span className="tray-tab-count tabular-nums">
              {activity.unreadCount}
            </span>
          )}
        </button>
      </div>

      {/* Tab Content */}
      <div className="tray-list" role="tabpanel">
        {tab === "pending" &&
          (activity.pending.length > 0 ? (
            activity.pending.map((item) => (
              <PendingRequestCard
                key={item.id}
                item={item}
                now={now}
                zh={zh}
                onOpen={openTarget}
              />
            ))
          ) : (
            <div className="tray-empty">
              <span>{t("tray.emptyPending")}</span>
            </div>
          ))}

        {tab === "running" &&
          (activity.running.length > 0 ? (
            activity.running.map((item) => {
              const elapsed = formatRelativeElapsed(item.startedAtMs, now, zh);
              return (
                <button
                  key={item.id}
                  type="button"
                  className="tray-row"
                  onClick={() => openTarget(item.target)}
                >
                  {item.agent ? (
                    <AgentAvatar agent={item.agent} size="xs" />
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
                      {item.agent?.name ? `${item.agent.name} · ` : ""}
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
          (activity.recent.length > 0 ? (
            activity.recent.map((item) => {
              const elapsed = formatRelativeElapsed(item.lastActivityMs, now, zh);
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
              {subscriptions.slice(0, 3).map((sub, idx) => {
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
