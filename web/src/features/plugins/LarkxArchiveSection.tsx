import {
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent,
} from "react";
import { keepPreviousData, useMutation, useQuery } from "@tanstack/react-query";
import {
  ArrowUpRight,
  AtSign,
  Ban,
  ChevronDown,
  Copy,
  FileText,
  Plus,
  RefreshCw,
  Search,
  Sparkles,
  Trash2,
  X,
  Zap,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { api, queryClient } from "@/api/client";
import type {
  Agent,
  Automation,
  PersonalChannelArchiveSettings,
  PersonalChannelArchiveStats,
  Reference,
  ResourceItem,
  ResourceQueryResult,
} from "@/api/types.gen";
import { ErrorNotice } from "@/components/common";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "@/components/ui/collapsible";
import { FieldError } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { SearchableSelect } from "@/components/ui/searchable-select";
import { Switch } from "@/components/ui/switch";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { AgentAvatar } from "@/features/agents/AgentAvatar";
import {
  automationPath,
  automationsQuery,
  nextLabel,
  planTargets,
  triggerLabel,
} from "@/features/automations/automationsQuery";
import { ExternalResourceDialog } from "@/features/chat/ExternalResourceDialog";
import {
  SettingsChoiceRow,
  SettingsRow,
} from "@/features/settings/SettingsControls";
import type { AutoSaveMode } from "@/lib/autoSave";
import { FEISHU_REACTION_ICONS } from "./feishuReactions";
import {
  buildLarkxPresetAutomation,
  formatArchiveBytes,
  formatRelativeUnixTime,
  LARKX_PRESET_IDS,
  LARKX_RETENTION_OPTIONS,
  matchLarkxAutomations,
  parseLarkxThreadMeta,
  summarizeArchiveRules,
  type LarkxPresetId,
} from "./larkxArchiveModel";

type FeedFilter = "all" | "mention" | "dm" | "awaiting_me" | "waiting_on";

function splitIds(raw: string): string[] {
  return raw.split(/[\s,，]+/u).filter(Boolean);
}

function presetIcon(preset: LarkxPresetId) {
  return preset === "assistant" ? Zap : FileText;
}

function triggerDisplayLabel(
  token: string,
  t: ReturnType<typeof useTranslation>["t"],
): string {
  const key = `personal.archive.trigger.${token}`;
  const translated = t(key);
  return translated === key ? token : translated;
}

export function LarkxArchiveSection({
  pluginId,
  channelState,
  archive,
  stats,
  watchedText,
  excludedText,
  watchedInvalid,
  excludedInvalid,
  agents,
  onChangeArchive,
  onChangeWatched,
  onChangeExcluded,
  onFlush,
  onKeyDown,
  onCleared,
  onReconnect,
  onOpenAutomations,
}: {
  pluginId: string;
  channelState: string;
  archive: PersonalChannelArchiveSettings;
  stats?: PersonalChannelArchiveStats;
  watchedText: string;
  excludedText: string;
  watchedInvalid: boolean;
  excludedInvalid: boolean;
  agents: Agent[];
  onChangeArchive: (
    patch: Partial<PersonalChannelArchiveSettings>,
    mode: AutoSaveMode,
  ) => void;
  onChangeWatched: (value: string, mode?: AutoSaveMode) => void;
  onChangeExcluded: (value: string, mode?: AutoSaveMode) => void;
  onFlush: () => void;
  onKeyDown: (event: KeyboardEvent<HTMLInputElement>) => void;
  onCleared: () => Promise<unknown>;
  onReconnect?: () => void;
  onOpenAutomations?: (automationId?: string) => void;
}) {
  const { t, i18n } = useTranslation();
  const key = useId();
  const [touchedWatched, setTouchedWatched] = useState(false);
  const [touchedExcluded, setTouchedExcluded] = useState(false);
  const [confirmClear, setConfirmClear] = useState(false);
  const [rulesOpen, setRulesOpen] = useState(false);

  // Live verification feed state
  const [filter, setFilter] = useState<FeedFilter>("all");
  const [searchInput, setSearchInput] = useState("");
  const [debouncedSearch, setDebouncedSearch] = useState("");
  const [showAllFeed, setShowAllFeed] = useState(false);
  const [selectedReference, setSelectedReference] = useState<Reference | null>(
    null,
  );
  const [chatNames, setChatNames] = useState<Record<string, string>>({});

  useEffect(() => {
    const timer = window.setTimeout(
      () => setDebouncedSearch(searchInput.trim()),
      220,
    );
    return () => window.clearTimeout(timer);
  }, [searchInput]);

  useEffect(() => {
    if (watchedInvalid || excludedInvalid) setRulesOpen(true);
  }, [watchedInvalid, excludedInvalid]);

  const activeAgents = useMemo(
    () => agents.filter((agent) => !agent.archived),
    [agents],
  );
  const agentsById = useMemo(
    () => new Map(agents.map((agent) => [agent.id, agent])),
    [agents],
  );
  const [selectedAgentId, setSelectedAgentId] = useState(
    () => activeAgents[0]?.id ?? "",
  );
  const presetAgentId = activeAgents.some((a) => a.id === selectedAgentId)
    ? selectedAgentId
    : (activeAgents[0]?.id ?? "");

  const hasArchivedData =
    (stats?.messages ?? 0) > 0 || (stats?.sizeBytes ?? 0) > 0;
  const feedEnabled = archive.enabled || hasArchivedData;
  const sourceId = `${pluginId}/messages`;

  const feedQuery = useQuery({
    queryKey: [
      "larkx-archive-feed",
      pluginId,
      filter,
      debouncedSearch,
      showAllFeed ? 15 : 5,
    ],
    queryFn: ({ signal }) => {
      const params: Record<string, unknown> = {};
      if (filter === "mention") params.trigger = "mention";
      else if (filter === "dm") params.trigger = "dm";
      else if (filter === "awaiting_me") params.state = "awaiting_me";
      else if (filter === "waiting_on") params.state = "waiting_on";
      return api<ResourceQueryResult>(
        "/resources/query",
        {
          source: sourceId,
          query: debouncedSearch || undefined,
          params,
          limit: showAllFeed ? 15 : 5,
          offset: 0,
        },
        "POST",
        signal,
      );
    },
    enabled: feedEnabled,
    placeholderData: keepPreviousData,
    refetchInterval:
      archive.enabled && channelState === "online" ? 15_000 : false,
    retry: false,
  });

  // Automatically refresh the live message feed when channel stats detect new messages.
  const prevStatsRef = useRef<{ messages?: number; latest?: number }>({
    messages: stats?.messages,
    latest: stats?.latestMessageAt,
  });
  useEffect(() => {
    const prev = prevStatsRef.current;
    if (
      feedEnabled &&
      (prev.messages !== stats?.messages ||
        prev.latest !== stats?.latestMessageAt)
    ) {
      prevStatsRef.current = {
        messages: stats?.messages,
        latest: stats?.latestMessageAt,
      };
      void queryClient.invalidateQueries({
        queryKey: ["larkx-archive-feed", pluginId],
      });
    }
  }, [feedEnabled, pluginId, stats?.messages, stats?.latestMessageAt]);

  // Cache observed chatId -> chatName so excluded chat chips stay human-readable.
  useEffect(() => {
    const items = feedQuery.data?.items;
    if (!items?.length) return;
    setChatNames((prev) => {
      let changed = false;
      const next = { ...prev };
      for (const item of items) {
        const meta = parseLarkxThreadMeta(item);
        const label = meta.chatName || item.title;
        if (meta.chatId && label && next[meta.chatId] !== label) {
          next[meta.chatId] = label;
          changed = true;
        }
      }
      return changed ? next : prev;
    });
  }, [feedQuery.data?.items]);

  const automations = useQuery({
    ...automationsQuery,
    enabled: archive.enabled,
  });
  const matchedAutomations = useMemo(
    () => matchLarkxAutomations(automations.data ?? [], pluginId),
    [automations.data, pluginId],
  );

  const clearMutation = useMutation({
    mutationFn: () =>
      api(
        `/plugins/${encodeURIComponent(pluginId)}/channel/archive`,
        undefined,
        "DELETE",
      ),
    onSuccess: () => {
      setConfirmClear(false);
      void queryClient.invalidateQueries({ queryKey: ["resource-references"] });
      void queryClient.invalidateQueries({
        queryKey: ["larkx-archive-feed", pluginId],
      });
      void onCleared();
      toast.success(t("personal.archive.cleared"));
    },
    onError: (err: Error) => {
      setConfirmClear(false);
      toast.error(err.message);
    },
  });

  const createPreset = useMutation({
    mutationFn: async (preset: LarkxPresetId) => {
      const isZh = i18n.language.toLowerCase().startsWith("zh");
      const input = buildLarkxPresetAutomation(
        preset,
        pluginId,
        presetAgentId,
        isZh,
      );
      await api(automationPath, input, "POST");
      return preset;
    },
    onSuccess: () => {
      toast.success(t("personal.archive.presetCreated"));
      return queryClient.invalidateQueries({ queryKey: ["automations"] });
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const toggleAutomation = useMutation({
    mutationFn: ({ plan, enabled }: { plan: Automation; enabled: boolean }) =>
      api(`${automationPath}/${plan.id}`, { enabled }, "PATCH"),
    onSuccess: (_, { plan, enabled }) => {
      void queryClient.invalidateQueries({ queryKey: ["automations"] });
      toast.success(
        t(
          enabled
            ? "personal.archive.autoEnabledToast"
            : "personal.archive.autoPausedToast",
          { name: plan.name || plan.id },
        ),
      );
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const retentionDays = LARKX_RETENTION_OPTIONS.includes(
    archive.retentionDays as (typeof LARKX_RETENTION_OPTIONS)[number],
  )
    ? String(archive.retentionDays)
    : "30";

  const watchedIds = useMemo(() => splitIds(watchedText), [watchedText]);
  const excludedIds = useMemo(() => splitIds(excludedText), [excludedText]);
  const excludedSet = useMemo(() => new Set(excludedIds), [excludedIds]);

  const showWatchedError = touchedWatched && watchedInvalid;
  const showExcludedError = touchedExcluded && excludedInvalid;

  const visibleItems = useMemo(() => {
    const items = feedQuery.data?.items ?? [];
    if (excludedSet.size === 0) return items;
    return items.filter((item) => {
      const meta = parseLarkxThreadMeta(item);
      return !meta.chatId || !excludedSet.has(meta.chatId);
    });
  }, [feedQuery.data?.items, excludedSet]);

  const totalMatches = feedQuery.data?.total ?? visibleItems.length;
  const hasFilterActive = filter !== "all" || debouncedSearch.length > 0;
  const nowMs = Date.now();
  const latestLabel = stats?.latestMessageAt
    ? formatRelativeUnixTime(stats.latestMessageAt, i18n.language, t, nowMs)
    : t("personal.archive.noneYet");

  const rulesSummary = summarizeArchiveRules(
    archive,
    watchedIds.length,
    excludedIds.length,
    t,
  );

  function excludeChat(chatId: string, chatName: string) {
    if (!chatId || excludedSet.has(chatId)) return;
    const previousText = excludedText;
    const nextList = [...excludedIds, chatId];
    onChangeExcluded(nextList.join(" "), "immediate");
    if (chatName) {
      setChatNames((prev) => ({ ...prev, [chatId]: chatName }));
    }
    toast.success(
      t("personal.archive.excludedToast", { name: chatName || chatId }),
      {
        action: {
          label: t("personal.archive.undo"),
          onClick: () => {
            onChangeExcluded(previousText, "immediate");
          },
        },
      },
    );
  }

  function removeExcludedId(targetId: string) {
    const next = excludedIds.filter((id) => id !== targetId);
    onChangeExcluded(next.join(" "), "immediate");
    toast.success(t("personal.archive.restoredToast"));
  }

  function copySamplePrompt() {
    const prompt = t("personal.archive.useAgentPrompt");
    if (navigator.clipboard?.writeText) {
      void navigator.clipboard.writeText(prompt).then(
        () => toast.success(t("personal.archive.copiedPrompt")),
        () => toast.info(prompt),
      );
    } else {
      toast.info(prompt);
    }
  }

  function openThreadItem(item: ResourceItem) {
    setSelectedReference({
      id: item.id,
      path: "",
      kind: "externalContext",
      name: item.title,
      description: item.description,
    });
  }

  return (
    <div className="flex min-w-0 flex-col gap-5">
      {/* 1. Master collection control & 4-cell live health strip */}
      <section className="panel-surface overflow-hidden rounded-xl border border-[var(--surface-border)]">
        <div className="settings-group">
          <SettingsRow
            id={key + "enabled"}
            title={
              <span className="inline-flex flex-wrap items-center gap-2">
                <span>{t("personal.archive.enable")}</span>
                <span
                  className="plugins-pill"
                  data-tone={archive.enabled ? "positive" : undefined}
                >
                  {t(
                    archive.enabled
                      ? "personal.archive.on"
                      : "personal.archive.off",
                  )}
                </span>
              </span>
            }
            description={t("personal.archive.enableHint")}
          >
            <Switch
              id={key + "enabled"}
              checked={archive.enabled}
              onCheckedChange={(enabled) =>
                onChangeArchive({ enabled }, "immediate")
              }
            />
          </SettingsRow>
        </div>

        {feedEnabled && (
          <div className="larkx-metric-strip">
            <div className="larkx-metric-cell">
              <span className="larkx-metric-label">
                {t("personal.archive.metricLatest")}
              </span>
              <span className="larkx-metric-val tabular-nums">
                {latestLabel}
              </span>
            </div>
            <div className="larkx-metric-cell">
              <span className="larkx-metric-label">
                {t("personal.archive.metricThreads")}
              </span>
              <span className="larkx-metric-val tabular-nums">
                {t("personal.archive.threadsUnit", {
                  count: stats?.threads ?? 0,
                })}
              </span>
            </div>
            <div className="larkx-metric-cell">
              <span className="larkx-metric-label">
                {t("personal.archive.metricMessages")}
              </span>
              <span className="larkx-metric-val tabular-nums">
                {t("personal.archive.messagesUnit", {
                  count: stats?.messages ?? 0,
                })}
              </span>
            </div>
            <div className="larkx-metric-cell">
              <span className="larkx-metric-label">
                {t("personal.archive.metricSize")}
              </span>
              <span className="larkx-metric-val tabular-nums">
                {formatArchiveBytes(stats?.sizeBytes)}
              </span>
            </div>
          </div>
        )}
      </section>

      {/* Value pitch when disabled and no archive data yet */}
      {!archive.enabled && (
        <section className="panel-surface flex flex-col gap-3 rounded-xl border border-[var(--surface-border)] p-4">
          <div>
            <h3 className="text-sm font-semibold text-foreground">
              {t("personal.archive.whyTitle")}
            </h3>
            <p className="mt-1 text-xs leading-relaxed text-muted-foreground">
              {t("personal.archive.whyDesc")}
            </p>
          </div>
          <div className="larkx-uses-grid">
            <div className="larkx-use-card">
              <div className="larkx-use-card-title">
                <AtSign className="size-3.5 shrink-0" aria-hidden="true" />
                <span>{t("personal.archive.useMentionTitle")}</span>
              </div>
              <p className="larkx-use-card-desc">
                {t("personal.archive.useMentionDesc")}
              </p>
            </div>
            <div className="larkx-use-card">
              <div className="larkx-use-card-title">
                <Zap className="size-3.5 shrink-0" aria-hidden="true" />
                <span>{t("personal.archive.autoTitle")}</span>
              </div>
              <p className="larkx-use-card-desc">
                {t("personal.archive.autoIntro")}
              </p>
            </div>
          </div>
          <div>
            <Button
              type="button"
              size="sm"
              onClick={() => onChangeArchive({ enabled: true }, "immediate")}
            >
              {t("personal.archive.enableCta")}
            </Button>
          </div>
        </section>
      )}

      {/* 2. Live verification feed: recently received messages */}
      {feedEnabled && (
        <section
          className="flex min-w-0 flex-col gap-2"
          aria-labelledby={key + "feed-heading"}
        >
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="min-w-0">
              <h3
                id={key + "feed-heading"}
                className="text-sm font-semibold text-foreground"
              >
                {t("personal.archive.feedTitle")}
              </h3>
              <p className="mt-0.5 text-xs text-muted-foreground">
                {t("personal.archive.feedSub")}
              </p>
            </div>
            <Button
              type="button"
              variant="outline"
              size="xs"
              disabled={feedQuery.isFetching}
              onClick={() => void feedQuery.refetch()}
            >
              <RefreshCw
                data-icon="inline-start"
                className={feedQuery.isFetching ? "animate-spin" : undefined}
              />
              {t("personal.archive.feedRefresh")}
            </Button>
          </div>

          {!archive.enabled && hasArchivedData && (
            <p className="plugins-disabled-note" role="status">
              {t("personal.archive.pausedArchiveNote")}
            </p>
          )}

          <div className="larkx-feed-card">
            <div className="larkx-feed-toolbar">
              <ToggleGroup
                type="single"
                variant="segmented"
                size="sm"
                aria-label={t("personal.archive.feedTitle")}
                value={filter}
                onValueChange={(next) => {
                  if (next) setFilter(next as FeedFilter);
                }}
              >
                {(
                  [
                    ["all", "personal.archive.filter.all"],
                    ["mention", "personal.archive.filter.mention"],
                    ["dm", "personal.archive.filter.dm"],
                    ["awaiting_me", "personal.archive.filter.awaitingMe"],
                    ["waiting_on", "personal.archive.filter.waitingOn"],
                  ] as const
                ).map(([value, labelKey]) => (
                  <ToggleGroupItem key={value} value={value}>
                    {t(labelKey)}
                  </ToggleGroupItem>
                ))}
              </ToggleGroup>

              <div className="larkx-feed-search">
                <Search
                  className="pointer-events-none size-3.5 text-muted-foreground"
                  aria-hidden="true"
                />
                <Input
                  type="search"
                  value={searchInput}
                  onChange={(event) => setSearchInput(event.target.value)}
                  placeholder={t("personal.archive.feedSearch")}
                  aria-label={t("personal.archive.feedSearch")}
                  className="h-7 border-0 bg-transparent px-1.5 text-xs shadow-none focus-visible:ring-0"
                />
              </div>
            </div>

            {feedQuery.error ? (
              <div className="p-3">
                <ErrorNotice
                  error={feedQuery.error}
                  retry={() => void feedQuery.refetch()}
                />
              </div>
            ) : visibleItems.length === 0 ? (
              <div className="larkx-feed-empty">
                {channelState === "paused" && !hasFilterActive && !hasArchivedData ? (
                  <>
                    <div className="text-[13px] font-medium text-foreground">
                      {t("personal.archive.emptyPausedTitle")}
                    </div>
                    <p className="max-w-md text-xs leading-relaxed text-muted-foreground">
                      {t("personal.archive.emptyPausedDesc")}
                    </p>
                    {onReconnect && (
                      <Button
                        type="button"
                        variant="outline"
                        size="sm"
                        className="mt-1"
                        onClick={onReconnect}
                      >
                        {t("channels.reconnect")}
                      </Button>
                    )}
                  </>
                ) : hasFilterActive ? (
                  <>
                    <div className="text-[13px] font-medium text-foreground">
                      {t("personal.archive.emptyFilterTitle")}
                    </div>
                    <p className="max-w-md text-xs leading-relaxed text-muted-foreground">
                      {t("personal.archive.emptyFilterDesc")}
                    </p>
                    <Button
                      type="button"
                      variant="outline"
                      size="sm"
                      className="mt-1"
                      onClick={() => {
                        setFilter("all");
                        setSearchInput("");
                        setDebouncedSearch("");
                      }}
                    >
                      {t("personal.archive.resetFilter")}
                    </Button>
                  </>
                ) : (
                  <>
                    <div className="text-[13px] font-medium text-foreground">
                      {t("personal.archive.emptyWaitingTitle")}
                    </div>
                    <p className="max-w-md text-xs leading-relaxed text-muted-foreground">
                      {t("personal.archive.emptyWaitingDesc")}
                    </p>
                  </>
                )}
              </div>
            ) : (
              <>
                <div className="divide-y divide-border/60">
                  {visibleItems.map((item) => {
                    const meta = parseLarkxThreadMeta(item);
                    const relTime = formatRelativeUnixTime(
                      item.updatedAt,
                      i18n.language,
                      t,
                      nowMs,
                    );
                    const sender = meta.lastSenderIsMe
                      ? t("personal.archive.me")
                      : meta.lastSender;
                    return (
                      <div key={item.id} className="larkx-msg-row">
                        <button
                          type="button"
                          className="larkx-msg-main"
                          onClick={() => openThreadItem(item)}
                        >
                          <div className="larkx-msg-top">
                            <span className="truncate text-[13px] font-semibold text-foreground">
                              {item.title}
                            </span>
                            {meta.triggers.slice(0, 3).map((tok) => (
                              <span key={tok} className="plugins-pill">
                                {triggerDisplayLabel(tok, t)}
                              </span>
                            ))}
                            {meta.replyState === "awaiting_me" && (
                              <span
                                className="plugins-pill"
                                data-tone="attention"
                              >
                                {t("personal.archive.filter.awaitingMe")}
                              </span>
                            )}
                            {meta.replyState === "waiting_on" && (
                              <span
                                className="plugins-pill"
                                data-tone="running"
                              >
                                {t("personal.archive.filter.waitingOn")}
                              </span>
                            )}
                            {meta.lastReactions.slice(0, 3).map((rx) => {
                              const icon = FEISHU_REACTION_ICONS.get(rx.type);
                              const tooltip =
                                rx.users.length > 0
                                  ? `${rx.type}: ${rx.users.join(", ")}`
                                  : rx.type;
                              return (
                                <span
                                  key={rx.type}
                                  className="plugins-pill tabular-nums"
                                  title={tooltip}
                                  aria-label={tooltip}
                                >
                                  {icon && <span aria-hidden="true">{icon}</span>}
                                  <span>{rx.type}</span>
                                  {rx.count > 1 && <span>{rx.count}</span>}
                                </span>
                              );
                            })}
                            {relTime && (
                              <span className="ms-auto shrink-0 text-[11.5px] text-muted-foreground tabular-nums">
                                {relTime}
                              </span>
                            )}
                          </div>
                          {item.summary && (
                            <div className="larkx-msg-preview">
                              {sender && (
                                <strong className="font-medium text-foreground">
                                  {i18n.language.toLowerCase().startsWith("zh")
                                    ? `${sender}：`
                                    : `${sender}: `}
                                </strong>
                              )}
                              {item.summary}
                            </div>
                          )}
                        </button>
                        {meta.chatId && (
                          <div className="larkx-msg-actions">
                            <Button
                              type="button"
                              variant="ghost"
                              size="xs"
                              aria-label={t("personal.archive.excludeAria", {
                                name: meta.chatName || item.title,
                              })}
                              title={t("personal.archive.excludeAria", {
                                name: meta.chatName || item.title,
                              })}
                              onClick={() =>
                                excludeChat(
                                  meta.chatId,
                                  meta.chatName || item.title,
                                )
                              }
                            >
                              <Ban className="size-3" aria-hidden="true" />
                              <span>{t("personal.archive.excludeAction")}</span>
                            </Button>
                          </div>
                        )}
                      </div>
                    );
                  })}
                </div>
                {(feedQuery.data?.hasMore || showAllFeed) && totalMatches > 5 && (
                  <div className="flex justify-center border-t border-border/60 bg-[var(--panel-background)] py-1.5">
                    <Button
                      type="button"
                      variant="ghost"
                      size="xs"
                      onClick={() => setShowAllFeed((v) => !v)}
                    >
                      {showAllFeed
                        ? t("personal.archive.showLess")
                        : t("personal.archive.showMore", {
                            total: totalMatches,
                          })}
                    </Button>
                  </div>
                )}
              </>
            )}
          </div>
        </section>
      )}

      {/* 3. What you can do with collected messages (2 instant uses + synced automations) */}
      {archive.enabled && (
        <section
          className="flex min-w-0 flex-col gap-3"
          aria-labelledby={key + "uses-heading"}
        >
          <div>
            <h3
              id={key + "uses-heading"}
              className="text-sm font-semibold text-foreground"
            >
              {t("personal.archive.usesTitle")}
            </h3>
            <p className="mt-0.5 text-xs text-muted-foreground">
              {t("personal.archive.usesSub")}
            </p>
          </div>

          <div className="larkx-uses-grid">
            <div className="larkx-use-card">
              <div className="flex items-center justify-between gap-2">
                <span className="larkx-use-card-title">
                  <AtSign className="size-3.5 shrink-0" aria-hidden="true" />
                  <span>{t("personal.archive.useMentionTitle")}</span>
                </span>
                <span className="plugins-pill" data-tone="positive">
                  {t("personal.archive.ready")}
                </span>
              </div>
              <p className="larkx-use-card-desc">
                {t("personal.archive.useMentionDesc")}
              </p>
              <span className="mt-auto pt-1 text-[11.5px] text-muted-foreground">
                {t("personal.archive.useMentionTip")}
              </span>
            </div>

            <div className="larkx-use-card">
              <div className="flex items-center justify-between gap-2">
                <span className="larkx-use-card-title">
                  <Sparkles className="size-3.5 shrink-0" aria-hidden="true" />
                  <span>{t("personal.archive.useAgentTitle")}</span>
                </span>
                <span className="plugins-pill" data-tone="positive">
                  {t("personal.archive.ready")}
                </span>
              </div>
              <p className="larkx-use-card-desc">
                {t("personal.archive.useAgentDesc")}
              </p>
              <button
                type="button"
                className="larkx-prompt-chip"
                onClick={copySamplePrompt}
              >
                <Copy className="size-3 shrink-0" aria-hidden="true" />
                <span className="truncate">
                  {t("personal.archive.copyPrompt")}
                </span>
              </button>
            </div>
          </div>

          {/* Synced Automations panel */}
          <div className="plugins-panel panel-surface">
            <div className="plugins-panel-head">
              <div className="min-w-0 flex-1">
                <div className="flex flex-wrap items-center gap-2">
                  <h3>{t("personal.archive.autoTitle")}</h3>
                  <span className="plugins-pill tabular-nums">
                    {t("personal.archive.autoActiveCount", {
                      count: matchedAutomations.activeCount,
                    })}
                  </span>
                </div>
                <p className="mt-0.5 text-xs text-muted-foreground">
                  {t("personal.archive.autoHint")}
                </p>
              </div>
              <div className="flex flex-wrap items-center gap-2">
                {activeAgents.length > 0 && (
                  <SearchableSelect
                    id={key + "preset-agent"}
                    label={t("personal.archive.presetAgent")}
                    searchLabel={t("personal.archive.presetAgent")}
                    emptyLabel={t("personal.archive.noAgents")}
                    className="w-40 max-w-full"
                    value={presetAgentId}
                    options={activeAgents.map((agent) => ({
                      id: agent.id,
                      label: agent.name,
                      icon: <AgentAvatar agent={agent} size="xs" />,
                    }))}
                    onChange={setSelectedAgentId}
                  />
                )}
                {onOpenAutomations && (
                  <Button
                    type="button"
                    variant="ghost"
                    size="sm"
                    onClick={() => onOpenAutomations()}
                  >
                    {t("plugins.openAutomations")}
                    <ArrowUpRight data-icon="inline-end" />
                  </Button>
                )}
              </div>
            </div>

            {automations.error && (
              <div className="p-3">
                <ErrorNotice
                  error={automations.error}
                  retry={() => void automations.refetch()}
                />
              </div>
            )}

            <div className="divide-y divide-border/60 bg-[var(--card)]">
              {LARKX_PRESET_IDS.map((preset) => {
                const Icon = presetIcon(preset);
                const existing = matchedAutomations.presetMatches[preset];
                const target = existing ? planTargets(existing)[0] : undefined;
                const targetAgent = target
                  ? agentsById.get(target.agentId)
                  : undefined;
                const statusTone = existing
                  ? !existing.enabled || existing.sourceDisabled
                    ? undefined
                    : existing.sourceError
                      ? "error"
                      : "positive"
                  : undefined;
                const statusText = existing
                  ? nextLabel(existing, t, i18n.language, nowMs)
                  : t(`personal.archive.preset.${preset}.meta`);

                return (
                  <div key={preset} className="larkx-auto-row">
                    <div className="larkx-auto-left">
                      <span
                        className="larkx-auto-icon"
                        data-active={existing?.enabled || undefined}
                        aria-hidden="true"
                      >
                        <Icon className="size-3.5" />
                      </span>
                      <div className="min-w-0 flex-1">
                        <div className="flex flex-wrap items-center gap-1.5">
                          <span className="text-[13.5px] font-medium text-foreground">
                            {existing?.name ||
                              t(`personal.archive.preset.${preset}.title`)}
                          </span>
                          {existing ? (
                            <span className="plugins-pill" data-tone={statusTone}>
                              {existing.sourceError
                                ? t("personal.archive.autoError")
                                : existing.enabled
                                  ? t("personal.archive.autoRunning")
                                  : t("personal.archive.autoPaused")}
                            </span>
                          ) : (
                            <span className="plugins-pill">
                              {t("personal.archive.autoRecommended")}
                            </span>
                          )}
                          {targetAgent && (
                            <span className="inline-flex items-center gap-1.5 rounded-full border border-border/60 bg-background px-2 py-0.5 text-[11px] text-muted-foreground">
                              <AgentAvatar agent={targetAgent} size="xs" />
                              <span className="max-w-28 truncate">
                                {targetAgent.name}
                              </span>
                            </span>
                          )}
                        </div>
                        <p className="mt-0.5 text-xs leading-relaxed text-muted-foreground">
                          {t(`personal.archive.preset.${preset}.desc`)}
                        </p>
                        <p className="mt-1 text-[11.5px] text-muted-foreground tabular-nums">
                          {existing
                            ? [triggerLabel(existing, t), statusText]
                                .filter(Boolean)
                                .join(" · ")
                            : statusText}
                        </p>
                      </div>
                    </div>

                    <div className="flex shrink-0 items-center gap-2">
                      {existing ? (
                        <>
                          {onOpenAutomations && (
                            <Button
                              type="button"
                              variant="ghost"
                              size="xs"
                              onClick={() => onOpenAutomations(existing.id)}
                            >
                              {t("personal.archive.autoEdit")}
                              <ArrowUpRight data-icon="inline-end" />
                            </Button>
                          )}
                          <Switch
                            checked={existing.enabled}
                            disabled={toggleAutomation.isPending}
                            aria-label={t("personal.archive.autoToggleAria", {
                              name:
                                existing.name ||
                                t(`personal.archive.preset.${preset}.title`),
                            })}
                            onCheckedChange={(enabled) =>
                              toggleAutomation.mutate({
                                plan: existing,
                                enabled,
                              })
                            }
                          />
                        </>
                      ) : (
                        <Button
                          type="button"
                          size="sm"
                          variant="outline"
                          disabled={!presetAgentId || !automations.isSuccess || automations.isFetching || createPreset.isPending}
                          onClick={() => createPreset.mutate(preset)}
                        >
                          <Plus className="size-3.5" />
                          {t("personal.archive.autoEnableScene")}
                        </Button>
                      )}
                    </div>
                  </div>
                );
              })}

              {matchedAutomations.customAutomations.map((plan) => {
                const target = planTargets(plan)[0];
                const targetAgent = target
                  ? agentsById.get(target.agentId)
                  : undefined;
                const statusTone =
                  !plan.enabled || plan.sourceDisabled
                    ? undefined
                    : plan.sourceError
                      ? "error"
                      : "positive";
                return (
                  <div key={plan.id} className="larkx-auto-row">
                    <div className="larkx-auto-left">
                      <span
                        className="larkx-auto-icon"
                        data-active={plan.enabled || undefined}
                        aria-hidden="true"
                      >
                        <Zap className="size-3.5" />
                      </span>
                      <div className="min-w-0 flex-1">
                        <div className="flex flex-wrap items-center gap-1.5">
                          <span className="truncate text-[13.5px] font-medium text-foreground">
                            {plan.name || plan.id}
                          </span>
                          <Badge variant="outline" className="h-5 px-1.5 text-[10.5px]">
                            {t("personal.archive.autoCustom")}
                          </Badge>
                          <span className="plugins-pill" data-tone={statusTone}>
                            {plan.sourceError
                              ? t("personal.archive.autoError")
                              : plan.enabled
                                ? t("personal.archive.autoRunning")
                                : t("personal.archive.autoPaused")}
                          </span>
                          {targetAgent && (
                            <span className="inline-flex items-center gap-1.5 rounded-full border border-border/60 bg-background px-2 py-0.5 text-[11px] text-muted-foreground">
                              <AgentAvatar agent={targetAgent} size="xs" />
                              <span className="max-w-28 truncate">
                                {targetAgent.name}
                              </span>
                            </span>
                          )}
                        </div>
                        <p className="mt-1 text-[11.5px] text-muted-foreground tabular-nums">
                          {[
                            triggerLabel(plan, t),
                            nextLabel(plan, t, i18n.language, nowMs),
                          ]
                            .filter(Boolean)
                            .join(" · ")}
                        </p>
                      </div>
                    </div>

                    <div className="flex shrink-0 items-center gap-2">
                      {onOpenAutomations && (
                        <Button
                          type="button"
                          variant="ghost"
                          size="xs"
                          onClick={() => onOpenAutomations(plan.id)}
                        >
                          {t("personal.archive.autoEdit")}
                          <ArrowUpRight data-icon="inline-end" />
                        </Button>
                      )}
                      <Switch
                        checked={plan.enabled}
                        disabled={toggleAutomation.isPending}
                        aria-label={t("personal.archive.autoToggleAria", {
                          name: plan.name || plan.id,
                        })}
                        onCheckedChange={(enabled) =>
                          toggleAutomation.mutate({ plan, enabled })
                        }
                      />
                    </div>
                  </div>
                );
              })}
            </div>
          </div>
        </section>
      )}

      {/* 4. Collapsible collection rules, retention & clear archive */}
      {feedEnabled && (
        <Collapsible
          open={rulesOpen}
          onOpenChange={setRulesOpen}
          className="panel-surface overflow-hidden rounded-xl border border-[var(--surface-border)]"
        >
          <CollapsibleTrigger asChild>
            <button type="button" className="feishu-advanced-trigger">
              <div className="flex min-w-0 flex-col gap-0.5 text-left">
                <span className="text-sm font-semibold text-foreground">
                  {t("personal.archive.rulesTitle")}
                </span>
                <span className="truncate text-xs text-muted-foreground">
                  {rulesSummary}
                </span>
              </div>
              <ChevronDown
                className={`size-4 shrink-0 text-muted-foreground transition-transform ${rulesOpen ? "rotate-180" : ""}`}
                aria-hidden="true"
              />
            </button>
          </CollapsibleTrigger>

          <CollapsibleContent className="border-t border-[var(--surface-border)]">
            <div className="settings-group">
              {archive.enabled && (
                <>
                  <SettingsRow
                    id={key + "mentions"}
                    title={t("personal.archive.mentions")}
                  >
                    <Switch
                      id={key + "mentions"}
                      checked={archive.mentions}
                      onCheckedChange={(mentions) =>
                        onChangeArchive({ mentions }, "immediate")
                      }
                    />
                  </SettingsRow>
                  {archive.mentions && (
                    <SettingsRow
                      id={key + "includeAll"}
                      title={t("personal.archive.includeAll")}
                      description={t("personal.archive.includeAllHint")}
                    >
                      <Switch
                        id={key + "includeAll"}
                        checked={archive.includeAll}
                        onCheckedChange={(includeAll) =>
                          onChangeArchive({ includeAll }, "immediate")
                        }
                      />
                    </SettingsRow>
                  )}
                  <SettingsRow id={key + "dm"} title={t("personal.archive.dm")}>
                    <Switch
                      id={key + "dm"}
                      checked={archive.directMessages}
                      onCheckedChange={(directMessages) =>
                        onChangeArchive({ directMessages }, "immediate")
                      }
                    />
                  </SettingsRow>
                  <SettingsRow
                    id={key + "myReplies"}
                    title={t("personal.archive.myReplies")}
                    description={t("personal.archive.myRepliesHint")}
                  >
                    <Switch
                      id={key + "myReplies"}
                      checked={archive.myReplies}
                      onCheckedChange={(myReplies) =>
                        onChangeArchive({ myReplies }, "immediate")
                      }
                    />
                  </SettingsRow>
                  <SettingsChoiceRow
                    title={t("personal.archive.retention")}
                    value={retentionDays}
                    options={LARKX_RETENTION_OPTIONS.map((days) => ({
                      value: String(days),
                      label: t("personal.archive.days", { count: days }),
                    }))}
                    onChange={(value) =>
                      onChangeArchive(
                        { retentionDays: Number(value) },
                        "immediate",
                      )
                    }
                  />
                  <SettingsRow
                    id={key + "excluded"}
                    title={t("personal.archive.excludedChats")}
                    description={
                      <span className="flex flex-col gap-2">
                        <span>{t("personal.archive.excludedHint")}</span>
                        {excludedIds.length > 0 && (
                          <span className="feishu-chip-list" data-align="start">
                            {excludedIds.map((id) => (
                              <span key={id} className="feishu-chip">
                                {chatNames[id] ? (
                                  <>
                                    <span className="max-w-36 truncate">
                                      {chatNames[id]}
                                    </span>
                                    <span className="font-mono text-[10.5px] text-muted-foreground">
                                      {id}
                                    </span>
                                  </>
                                ) : (
                                  <span className="font-mono">{id}</span>
                                )}
                                <button
                                  type="button"
                                  className="feishu-chip-remove"
                                  aria-label={t(
                                    "personal.archive.removeExcludedAria",
                                    { id },
                                  )}
                                  onClick={() => removeExcludedId(id)}
                                >
                                  <X className="size-3" />
                                </button>
                              </span>
                            ))}
                          </span>
                        )}
                      </span>
                    }
                  >
                    <div className="flex w-full flex-col gap-1 sm:w-64">
                      <Input
                        id={key + "excluded"}
                        value={excludedText}
                        placeholder={t("personal.archive.optional")}
                        aria-invalid={showExcludedError || undefined}
                        onChange={(event) =>
                          onChangeExcluded(event.target.value, "debounced")
                        }
                        onBlur={() => {
                          setTouchedExcluded(true);
                          onFlush();
                        }}
                        onKeyDown={onKeyDown}
                      />
                      {showExcludedError && (
                        <FieldError className="text-xs">
                          {t("personal.invalidChatIds")}
                        </FieldError>
                      )}
                    </div>
                  </SettingsRow>
                  <SettingsRow
                    id={key + "watched"}
                    title={t("personal.archive.watchedChats")}
                    description={t("personal.archive.chatIdsHint")}
                  >
                    <div className="flex w-full flex-col gap-1 sm:w-64">
                      <Input
                        id={key + "watched"}
                        value={watchedText}
                        placeholder={t("personal.archive.optional")}
                        aria-invalid={showWatchedError || undefined}
                        onChange={(event) =>
                          onChangeWatched(event.target.value, "debounced")
                        }
                        onBlur={() => {
                          setTouchedWatched(true);
                          onFlush();
                        }}
                        onKeyDown={onKeyDown}
                      />
                      {showWatchedError && (
                        <FieldError className="text-xs">
                          {t("personal.invalidChatIds")}
                        </FieldError>
                      )}
                    </div>
                  </SettingsRow>
                </>
              )}

              {hasArchivedData && (
                <SettingsRow
                  title={
                    <span className="text-destructive">
                      {t("personal.archive.clear")}
                    </span>
                  }
                  description={t("personal.archive.clearDesc")}
                >
                  {confirmClear ? (
                    <div className="flex items-center gap-1.5">
                      <Button
                        type="button"
                        size="sm"
                        variant="destructive"
                        disabled={clearMutation.isPending}
                        onClick={() => clearMutation.mutate()}
                      >
                        {t("personal.archive.confirmClear")}
                      </Button>
                      <Button
                        type="button"
                        size="sm"
                        variant="ghost"
                        disabled={clearMutation.isPending}
                        onClick={() => setConfirmClear(false)}
                      >
                        {t("common.cancel")}
                      </Button>
                    </div>
                  ) : (
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      onClick={() => setConfirmClear(true)}
                    >
                      <Trash2 className="size-3.5" />
                      {t("personal.archive.clear")}
                    </Button>
                  )}
                </SettingsRow>
              )}
            </div>
          </CollapsibleContent>
        </Collapsible>
      )}

      <ExternalResourceDialog
        reference={selectedReference}
        onClose={() => setSelectedReference(null)}
      />
    </div>
  );
}
