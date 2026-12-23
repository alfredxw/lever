import { memo, useEffect, useMemo, useState } from "react";
import { ArrowRight, Gauge, RefreshCw } from "lucide-react";
import { useTranslation } from "react-i18next";
import type { HostId } from "@/api/hostContext";
import type { LocalStatsQuickSummary, ProviderInfo } from "@/api/types.gen";
import { RuntimeIcon } from "@/components/RuntimeIcon";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@/components/ui/popover";
import { Skeleton } from "@/components/ui/skeleton";
import {
  browserTimeZone,
  computeWindowPace,
  fmtPct,
  fmtTokens,
  fmtUsd,
  providerAccent,
  providerGroupTitle,
  resetCountdown,
  windowLabel,
} from "@/features/usage/format";
import {
  prefetchLocalStats,
  useLocalStatsSummary,
  useMultiHostSubscriptionUsage,
} from "@/features/usage/queries";
import {
  UsageHostIssueCard,
  UsageHostPills,
} from "@/features/usage/UsageHostStatus";
import "@/features/usage/usage-stats.css";
import { cn } from "@/lib/utils";
import {
  deduplicateSingleHostSubscriptions,
  formatSubscriptionMeta,
  formatUsageRingTitle,
  groupSubscriptionsByProvider,
  hostIssueFailedSubscriptions,
  resolveSidebarTriggerUsage,
  selectSidebarSummaryRings,
  selectSummaryWindows,
  subscriptionCollisionTag,
  summarizeUsageRing,
  visibleOtherHostIssues,
  type AggregatedMultiHostUsage,
  type DeduplicatedSubscription,
  type Subscription,
} from "./subscriptionUsageModel";

const minuteMs = 60_000;
const MAX_SUMMARY_RINGS = 3;
const WARN_USED_THRESHOLD = 85;
const CRITICAL_USED_THRESHOLD = 95;

function ringStrokeColor(usedPercent: number, accent: string): string {
  return usedPercent >= CRITICAL_USED_THRESHOLD ? "var(--destructive)" : accent;
}

function SubscriptionRing({
  subscription,
  index,
  title,
  collisionTag,
}: {
  subscription: Subscription;
  index: number;
  title?: string;
  collisionTag?: string;
}) {
  const { outerUsed, innerUsed } = summarizeUsageRing(
    subscription.windows,
    subscription.provider.type || subscription.provider.id,
  );
  const accent = providerAccent(
    subscription.provider.type || subscription.provider.id,
    index,
  );
  const isDual = innerUsed !== undefined;
  const outerAlert = outerUsed >= WARN_USED_THRESHOLD;
  const outerStroke = ringStrokeColor(outerUsed, accent);
  const innerAlert =
    innerUsed !== undefined && innerUsed >= WARN_USED_THRESHOLD;
  const innerCritical =
    innerUsed !== undefined && innerUsed >= CRITICAL_USED_THRESHOLD;
  const innerStroke =
    innerUsed !== undefined ? ringStrokeColor(innerUsed, accent) : accent;

  return (
    <span
      className="subscription-usage-ring"
      data-ring-kind={isDual ? "dual" : "single"}
      data-provider-id={subscription.provider.id}
      title={title}
    >
      <svg
        viewBox="0 0 32 32"
        className="subscription-usage-ring-svg"
        aria-hidden="true"
      >
        {isDual ? (
          <>
            <circle
              cx="16"
              cy="16"
              r="14.1"
              fill="none"
              stroke={outerStroke}
              strokeOpacity={outerAlert ? 0.24 : 0.18}
              strokeWidth="2.9"
            />
            {outerUsed > 0 && (
              <circle
                cx="16"
                cy="16"
                r="14.1"
                fill="none"
                stroke={outerStroke}
                strokeWidth="2.9"
                pathLength="100"
                strokeDasharray={`${outerUsed} 100`}
                strokeLinecap="round"
                transform="rotate(-90 16 16)"
              />
            )}
            <circle
              cx="16"
              cy="16"
              r="10.2"
              fill="none"
              stroke={innerStroke}
              strokeOpacity={innerAlert ? 0.2 : 0.13}
              strokeWidth="2.5"
            />
            {innerUsed > 0 && (
              <circle
                cx="16"
                cy="16"
                r="10.2"
                fill="none"
                stroke={innerStroke}
                strokeOpacity={innerCritical ? 0.92 : innerAlert ? 0.8 : 0.58}
                strokeWidth="2.5"
                pathLength="100"
                strokeDasharray={`${innerUsed} 100`}
                strokeLinecap="round"
                transform="rotate(-90 16 16)"
              />
            )}
          </>
        ) : (
          <>
            <circle
              cx="16"
              cy="16"
              r="13.5"
              fill="none"
              stroke={outerStroke}
              strokeOpacity={outerAlert ? 0.24 : 0.18}
              strokeWidth="3.3"
            />
            {outerUsed > 0 && (
              <circle
                cx="16"
                cy="16"
                r="13.5"
                fill="none"
                stroke={outerStroke}
                strokeWidth="3.3"
                pathLength="100"
                strokeDasharray={`${outerUsed} 100`}
                strokeLinecap="round"
                transform="rotate(-90 16 16)"
              />
            )}
          </>
        )}
      </svg>
      <span
        className={
          isDual
            ? "subscription-usage-ring-icon is-dual"
            : "subscription-usage-ring-icon"
        }
        aria-hidden="true"
      >
        <RuntimeIcon provider={subscription.provider} size={14} />
      </span>
      {collisionTag && (
        <span
          className="subscription-usage-ring-tag tabular-nums"
          aria-hidden="true"
        >
          {collisionTag}
        </span>
      )}
    </span>
  );
}

const COLLAPSED_PAIR_LAYOUT = [
  { cx: 7.4, cy: 14 },
  { cx: 20.6, cy: 14 },
] as const;

const COLLAPSED_TRIAD_LAYOUT = [
  { cx: 14, cy: 8.6 },
  { cx: 7.9, cy: 19.2 },
  { cx: 20.1, cy: 19.2 },
] as const;

function CollapsedUsageRings({
  subscriptions,
  overflow,
}: {
  subscriptions: Subscription[];
  overflow: number;
}) {
  const isPair = subscriptions.length === 2;
  const positions = isPair ? COLLAPSED_PAIR_LAYOUT : COLLAPSED_TRIAD_LAYOUT;
  const radius = isPair ? 4.6 : 4.15;
  const strokeWidth = isPair ? 2.55 : 2.45;

  return (
    <svg
      width={26}
      height={26}
      viewBox="0 0 28 28"
      className="subscription-usage-collapsed-svg"
      aria-hidden="true"
    >
      {subscriptions.map((subscription, index) => {
        const pos = positions[index];
        if (!pos) return null;
        const { maxUsed } = summarizeUsageRing(
          subscription.windows,
          subscription.provider.type || subscription.provider.id,
        );
        const color = providerAccent(
          subscription.provider.type || subscription.provider.id,
          index,
        );
        const dotColor =
          maxUsed >= CRITICAL_USED_THRESHOLD
            ? "var(--destructive)"
            : maxUsed >= WARN_USED_THRESHOLD
              ? "var(--status-attention)"
              : undefined;

        return (
          <g key={subscription.provider.id}>
            <circle
              cx={pos.cx}
              cy={pos.cy}
              r={radius}
              fill="none"
              stroke={color}
              strokeOpacity={0.2}
              strokeWidth={strokeWidth}
            />
            {maxUsed > 0 && (
              <circle
                cx={pos.cx}
                cy={pos.cy}
                r={radius}
                fill="none"
                stroke={color}
                strokeWidth={strokeWidth}
                pathLength="100"
                strokeDasharray={`${maxUsed} 100`}
                strokeLinecap="round"
                transform={`rotate(-90 ${pos.cx} ${pos.cy})`}
              />
            )}
            {dotColor && (
              <circle
                cx={pos.cx}
                cy={pos.cy}
                r={maxUsed >= CRITICAL_USED_THRESHOLD ? 1.45 : 1.35}
                fill={dotColor}
              />
            )}
          </g>
        );
      })}
      {overflow > 0 && (
        <circle
          cx="24.2"
          cy="4.2"
          r="2.1"
          fill="currentColor"
          opacity={0.55}
        />
      )}
    </svg>
  );
}

const UsagePopoverBody = memo(function UsagePopoverBody({
  aggregated,
  multiHost,
  activeHostId,
  timeZone,
  now,
  refreshingHostIds,
  isRefreshing,
  onRefreshAll,
  onRefreshHosts,
  onReconnectSSH,
  onClose,
  onOpenUsageStats,
  warmFullStats,
}: {
  aggregated: AggregatedMultiHostUsage;
  multiHost: boolean;
  activeHostId?: string;
  timeZone: string;
  now: number;
  refreshingHostIds: ReadonlySet<string>;
  isRefreshing: boolean;
  onRefreshAll: () => Promise<void>;
  onRefreshHosts: (hostIds: readonly string[]) => Promise<void>;
  onReconnectSSH?: (nodeId: string) => Promise<void>;
  onClose: () => void;
  onOpenUsageStats?: () => void;
  warmFullStats: () => void;
}) {
  const { t, i18n } = useTranslation();
  const [popRange, setPopRange] = useState<"today" | "7d">("today");
  const activeSnapshot = aggregated.activeHostSnapshot;
  const activeIsRemote = Boolean(activeSnapshot?.host.isRemote);
  const localSummary = useLocalStatsSummary(timeZone, !activeIsRemote);

  const resetFormat = useMemo(
    () =>
      new Intl.DateTimeFormat(i18n.language, {
        month: "short",
        day: "numeric",
        hour: "numeric",
        minute: "2-digit",
      }),
    [i18n.language],
  );
  const percentFormat = useMemo(
    () =>
      new Intl.NumberFormat(i18n.language, {
        style: "percent",
        maximumFractionDigits: 1,
      }),
    [i18n.language],
  );

  // In single-host mode, deduplicate same-account subscriptions by accountKey
  // while preserving legacy local notices (loading / readFailed / noAllowance).
  const singleHostSubs = useMemo(() => {
    if (multiHost) return [];
    return deduplicateSingleHostSubscriptions(
      activeSnapshot?.subscriptions ?? [],
    );
  }, [multiHost, activeSnapshot]);

  const singleHostGroups = useMemo(
    () =>
      groupSubscriptionsByProvider(
        singleHostSubs,
        (item) => item.subscription,
        now,
      ),
    [singleHostSubs, now],
  );

  const liveItems: DeduplicatedSubscription[] = aggregated.subscriptions;
  const multiHostGroups = useMemo(
    () =>
      groupSubscriptionsByProvider(
        liveItems,
        (item) => item.subscription,
        now,
      ),
    [liveItems, now],
  );
  const otherIssues = useMemo(
    () => visibleOtherHostIssues(aggregated),
    [aggregated],
  );
  const hasAnyQuotaSection = multiHost
    ? liveItems.length > 0 ||
      aggregated.activeHostIssues.length > 0 ||
      otherIssues.length > 0
    : singleHostSubs.length > 0;

  const hasAnyPaceTick = multiHost
    ? liveItems.some((item) =>
        item.subscription.windows.some(
          (w) => computeWindowPace(w, now).elapsedPercent !== null,
        ),
      ) ||
      [...aggregated.activeHostIssues, ...otherIssues].some(
        (issue) =>
          issue.cachedSubscriptions.some((s) =>
            s.windows.some(
              (w) => computeWindowPace(w, now).elapsedPercent !== null,
            ),
          ),
      )
    : singleHostSubs.some((s) =>
        s.subscription.windows.some(
          (w) => computeWindowPace(w, now).elapsedPercent !== null,
        ),
      );

  const quickSummaryData: LocalStatsQuickSummary | undefined = activeIsRemote
    ? activeSnapshot?.localSummary
    : localSummary.data;
  const activeLocal =
    popRange === "today" ? quickSummaryData?.today : quickSummaryData?.last7d;
  const statsPending = activeIsRemote
    ? activeSnapshot?.status === "loading" && !activeLocal
    : localSummary.isPending && !activeLocal;

  const renderSubscriptionSection = (
    subscription: Subscription,
    idx: number,
    options?: {
      key?: string;
      hosts?: DeduplicatedSubscription["hosts"];
      onRefreshCard?: () => void;
      cardRefreshing?: boolean;
      inGroup?: boolean;
    },
  ) => {
    const { provider, windows, sampledAt, notice } = subscription;
    const sampled = sampledAt ? Date.parse(sampledAt) : NaN;
    const sampledTitle = Number.isFinite(sampled)
      ? resetFormat.format(sampled)
      : undefined;
    const color = providerAccent(provider.type || provider.id, idx);
    const metaText = formatSubscriptionMeta(subscription, provider.name);

    const leadWindow = selectSummaryWindows(
      windows,
      provider.type || provider.id,
    )[0];
    const leadPace = leadWindow ? computeWindowPace(leadWindow, now) : null;
    let paceBadgeText = "";
    let paceBadgeClass = "usage-pop-provider-pace";
    if (leadPace) {
      if (leadPace.usedPercent >= 90) {
        paceBadgeText = t("usage.paceNearLimit");
        paceBadgeClass += " usage-pace-critical";
      } else if (leadPace.delta !== null && leadPace.delta >= 6) {
        paceBadgeText = t("usage.paceFastDelta", {
          delta: leadPace.delta,
        });
        paceBadgeClass += " usage-pace-fast";
      } else if (leadPace.delta !== null && leadPace.delta <= -6) {
        paceBadgeText = t("usage.paceAmple");
        paceBadgeClass += " usage-pace-ok";
      } else if (leadPace.delta !== null) {
        paceBadgeText = t("usage.paceSteady");
      }
    }

    const showHostPills = Boolean(multiHost && options?.hosts?.length);

    return (
      <section
        key={options?.key ?? provider.id}
        className={cn(
          "usage-pop-provider",
          options?.inGroup && "usage-pop-provider--grouped",
        )}
      >
        <div
          className={cn(
            "usage-pop-provider-name",
            (showHostPills || metaText) && "usage-pop-provider-name--with-hosts",
          )}
        >
          <span className="usage-pop-provider-title">
            {multiHost && !options?.inGroup && (
              <RuntimeIcon provider={provider} size={14} />
            )}
            <span className="truncate">{provider.name}</span>
          </span>
          <span className="usage-pop-provider-right">
            {paceBadgeText && (
              <span className={paceBadgeClass}>{paceBadgeText}</span>
            )}
            {multiHost && options?.onRefreshCard && (
              <button
                type="button"
                className="usage-pop-icon-btn"
                aria-label={t("usage.refreshSubscription")}
                title={t("usage.refreshSubscription")}
                disabled={options.cardRefreshing}
                onClick={options.onRefreshCard}
              >
                <RefreshCw
                  size={11}
                  strokeWidth={1.9}
                  className={cn(options.cardRefreshing && "animate-spin")}
                  aria-hidden="true"
                />
              </button>
            )}
          </span>
        </div>

        {metaText && (
          <div className="usage-pop-provider-sub truncate" title={metaText}>
            {metaText}
          </div>
        )}

        {showHostPills && options?.hosts && (
          <UsageHostPills
            hosts={options.hosts}
            activeHostId={activeHostId}
          />
        )}

        {notice && (
          <p
            title={notice === "usage.lastReading" ? sampledTitle : undefined}
            className={
              windows.length
                ? "mb-1.5 text-xs text-muted-foreground"
                : "text-xs text-muted-foreground"
            }
          >
            {t(notice)}
          </p>
        )}

        {windows.map((window, windowIndex) => {
          const reset = Date.parse(window.resetsAt ?? "");
          const pace = computeWindowPace(window, now);
          const showGroup =
            window.group && window.group !== windows[windowIndex - 1]?.group;
          return (
            <div key={window.id} className="usage-pop-win">
              {showGroup && (
                <div className="mb-1 pt-0.5 text-[11px] font-medium text-muted-foreground">
                  {window.group}
                </div>
              )}
              <div className="usage-pop-win-top tabular-nums">
                <span className="usage-pop-win-left">
                  <span>{windowLabel(window, t)}</span>
                  {Number.isFinite(reset) && reset > now && (
                    <time
                      dateTime={window.resetsAt}
                      title={resetFormat.format(reset)}
                    >
                      {t("usage.reset", {
                        when: resetCountdown(reset - now),
                      })}
                    </time>
                  )}
                </span>
                <span className="usage-pop-win-right">
                  {t("usage.remaining", {
                    percent: percentFormat.format(pace.remainingPercent / 100),
                  })}
                </span>
              </div>
              <div
                aria-hidden="true"
                className="usage-pace-bar"
                style={{
                  backgroundColor: `color-mix(in srgb, ${color} 14%, transparent)`,
                }}
              >
                <div
                  className="usage-pace-bar-fill"
                  style={{
                    width: `${pace.usedPercent}%`,
                    backgroundColor: color,
                  }}
                />
                {pace.elapsedPercent !== null && (
                  <div
                    className="usage-pace-tick"
                    style={{ left: `${pace.elapsedPercent}%` }}
                    title={t("usage.paceElapsedTitle", {
                      percent: pace.elapsedPercent,
                    })}
                  />
                )}
              </div>
            </div>
          );
        })}
      </section>
    );
  };

  return (
    <>
      <div className="usage-pop-body">
        {hasAnyQuotaSection && (
          <>
            <div className="usage-pop-head">
              <span className="usage-pop-label">{t("usage.title")}</span>
              <span className="usage-pop-head-right">
                {hasAnyPaceTick && (
                  <span className="usage-pop-label tabular-nums">
                    {t("usage.paceLegend")}
                  </span>
                )}
                <button
                  type="button"
                  className="usage-pop-icon-btn"
                  aria-label={t("usage.refreshAll")}
                  title={t("usage.refreshAll")}
                  disabled={isRefreshing}
                  onClick={() => void onRefreshAll()}
                >
                  <RefreshCw
                    size={12}
                    strokeWidth={1.9}
                    className={cn(isRefreshing && "animate-spin")}
                    aria-hidden="true"
                  />
                </button>
              </span>
            </div>

            {multiHost ? (
              <>
                {aggregated.activeHostIssues.length > 0 && (
                  <div
                    className={cn(
                      "usage-host-issues-block",
                      liveItems.length > 0 || otherIssues.length > 0
                        ? "usage-host-issues-block--top"
                        : "usage-host-issues-block--standalone",
                    )}
                  >
                    {aggregated.activeHostIssues.map((issue) => (
                      <UsageHostIssueCard
                        key={issue.key}
                        issue={issue}
                        activeHostId={activeHostId}
                        now={now}
                        refreshing={refreshingHostIds.has(issue.host.id)}
                        onRetry={(hostId) => void onRefreshHosts([hostId])}
                        onReconnect={onReconnectSSH}
                        resetFormat={resetFormat}
                        percentFormat={percentFormat}
                      />
                    ))}
                  </div>
                )}

                {multiHostGroups.length > 0 && (
                  <div className="usage-pop-sub-list">
                    {multiHostGroups.map((group, groupIdx) => {
                      if (!group.grouped) {
                        const item = group.items[0];
                        const hostIds = item.hosts.map((h) => h.id);
                        const cardRefreshing = hostIds.some((id) =>
                          refreshingHostIds.has(id),
                        );
                        return renderSubscriptionSection(
                          item.subscription,
                          groupIdx,
                          {
                            key: item.key,
                            hosts: item.hosts,
                            cardRefreshing,
                            onRefreshCard: () => void onRefreshHosts(hostIds),
                          },
                        );
                      }
                      const sampleProvider = group.items[0].subscription.provider;
                      return (
                        <div key={`group:${group.type}`} className="usage-pop-group">
                          <div className="usage-pop-group-head">
                            <span className="usage-pop-group-title">
                              <RuntimeIcon provider={sampleProvider} size={13} />
                              <span>{providerGroupTitle(group.type)}</span>
                            </span>
                            <span className="usage-pop-group-count tabular-nums">
                              {group.items.length}
                            </span>
                          </div>
                          <div className="usage-pop-group-items">
                            {group.items.map((item, idx) => {
                              const hostIds = item.hosts.map((h) => h.id);
                              const cardRefreshing = hostIds.some((id) =>
                                refreshingHostIds.has(id),
                              );
                              return renderSubscriptionSection(
                                item.subscription,
                                idx,
                                {
                                  key: item.key,
                                  hosts: item.hosts,
                                  cardRefreshing,
                                  onRefreshCard: () =>
                                    void onRefreshHosts(hostIds),
                                  inGroup: true,
                                },
                              );
                            })}
                          </div>
                        </div>
                      );
                    })}
                  </div>
                )}

                {otherIssues.length > 0 && (
                  <div
                    className={cn(
                      "usage-host-issues-block",
                      liveItems.length === 0 &&
                        aggregated.activeHostIssues.length === 0 &&
                        "usage-host-issues-block--standalone",
                    )}
                  >
                    {otherIssues.map((issue) => (
                      <UsageHostIssueCard
                        key={issue.key}
                        issue={issue}
                        activeHostId={activeHostId}
                        now={now}
                        refreshing={refreshingHostIds.has(issue.host.id)}
                        onRetry={(hostId) => void onRefreshHosts([hostId])}
                        onReconnect={onReconnectSSH}
                        resetFormat={resetFormat}
                        percentFormat={percentFormat}
                      />
                    ))}
                  </div>
                )}
              </>
            ) : (
              <div className="usage-pop-sub-list">
                {singleHostGroups.map((group, groupIdx) => {
                  if (!group.grouped) {
                    const item = group.items[0];
                    return renderSubscriptionSection(
                      item.subscription,
                      groupIdx,
                      { key: item.key },
                    );
                  }
                  const sampleProvider = group.items[0].subscription.provider;
                  return (
                    <div key={`group:${group.type}`} className="usage-pop-group">
                      <div className="usage-pop-group-head">
                        <span className="usage-pop-group-title">
                          <RuntimeIcon provider={sampleProvider} size={13} />
                          <span>{providerGroupTitle(group.type)}</span>
                        </span>
                        <span className="usage-pop-group-count tabular-nums">
                          {group.items.length}
                        </span>
                      </div>
                      <div className="usage-pop-group-items">
                        {group.items.map((item, idx) =>
                          renderSubscriptionSection(item.subscription, idx, {
                            key: item.key,
                            inGroup: true,
                          }),
                        )}
                      </div>
                    </div>
                  );
                })}
              </div>
            )}
          </>
        )}

        {/* Quick Usage Overview (follows active executing host!) */}
        <div
          className={
            hasAnyQuotaSection
              ? "usage-pop-stats"
              : "usage-pop-stats usage-pop-stats--standalone"
          }
        >
          <div className="usage-pop-stats-head">
            <span className="usage-pop-label truncate">
              {multiHost && activeIsRemote && activeSnapshot
                ? t("usage.popoverHostStatsTitle", {
                    host: activeSnapshot.host.name,
                  })
                : t("usage.popoverLocalTitle")}
            </span>
            <div className="usage-mini-seg" role="group">
              <button
                type="button"
                aria-pressed={popRange === "today"}
                onClick={() => setPopRange("today")}
              >
                {t("usage.popoverToday")}
              </button>
              <button
                type="button"
                aria-pressed={popRange === "7d"}
                onClick={() => setPopRange("7d")}
              >
                {t("usage.popover7d")}
              </button>
            </div>
          </div>

          {statsPending ? (
            <div className="usage-pop-stats-grid">
              <div className="flex flex-col gap-1.5">
                <Skeleton className="h-3 w-14" />
                <Skeleton className="h-5 w-16" />
                <Skeleton className="h-3 w-20" />
              </div>
              <div className="flex flex-col gap-1.5">
                <Skeleton className="h-3 w-14" />
                <Skeleton className="h-5 w-16" />
                <Skeleton className="h-3 w-20" />
              </div>
            </div>
          ) : activeIsRemote && !activeLocal ? (
            <p className="usage-host-issue-desc">
              {activeSnapshot && !activeSnapshot.host.online
                ? t("usage.popoverHostStatsOffline")
                : t("usage.popoverHostStatsUnavailable")}
            </p>
          ) : (
            <div className="usage-pop-stats-grid tabular-nums">
              <div className="usage-pop-stat-item">
                <div className="k">{t("usage.popoverTokens")}</div>
                <div className="v">{fmtTokens(activeLocal?.tokens ?? 0)}</div>
                <div className="s">
                  {t("usage.popoverCacheHit", {
                    rate: fmtPct(activeLocal?.cacheHitRate ?? 0),
                  })}
                </div>
              </div>
              <div className="usage-pop-stat-item">
                <div className="k">{t("usage.popoverCost")}</div>
                <div className="v">{fmtUsd(activeLocal?.costUsd ?? 0)}</div>
                <div className="s">
                  {t("usage.popoverSessionsRuns", {
                    sessions: activeLocal?.sessions ?? 0,
                    runs: (activeLocal?.runs ?? 0).toLocaleString(),
                  })}
                </div>
              </div>
            </div>
          )}
        </div>
      </div>

      {onOpenUsageStats && (
        <div className="usage-pop-footer">
          <button
            type="button"
            className="usage-pop-footer-btn"
            onPointerEnter={warmFullStats}
            onFocus={warmFullStats}
            onClick={() => {
              onClose();
              onOpenUsageStats();
            }}
          >
            <span>{t("usage.popoverViewFull")}</span>
            <ArrowRight size={14} strokeWidth={1.8} aria-hidden="true" />
          </button>
        </div>
      )}
    </>
  );
});

function subscriptionRingTitle(
  subscription: Subscription,
  t: ReturnType<typeof useTranslation>["t"],
  hostPrefix?: string,
): string {
  const summary = summarizeUsageRing(
    subscription.windows,
    subscription.provider.type || subscription.provider.id,
  );
  const meta = formatSubscriptionMeta(subscription, subscription.provider.name);
  const nameWithMeta = meta
    ? `${subscription.provider.name} (${meta})`
    : subscription.provider.name;
  const base = formatUsageRingTitle(
    nameWithMeta,
    summary,
    (window) => windowLabel(window, t),
  );
  return hostPrefix ? `${hostPrefix} · ${base}` : base;
}

export const SubscriptionUsage = memo(function SubscriptionUsage({
  providers,
  activeHostId,
  onOpenUsageStats,
}: {
  providers: ProviderInfo[];
  activeHostId?: HostId;
  onOpenUsageStats?: () => void;
}) {
  const { t } = useTranslation();
  const [open, setOpen] = useState(false);
  const [now, setNow] = useState(Date.now);
  const timeZone = useMemo(browserTimeZone, []);

  useEffect(() => {
    if (!open) return;
    setNow(Date.now());
    const timer = setInterval(() => setNow(Date.now()), minuteMs);
    return () => clearInterval(timer);
  }, [open]);

  const {
    aggregated,
    multiHost,
    refreshingHostIds,
    isRefreshing,
    refreshAll,
    refreshHosts,
    prefetchAll,
    reconnectSSH,
  } = useMultiHostSubscriptionUsage({
    providers,
    activeHostId,
    timeZone,
    enabled: true,
    scope: open ? "all" : "active",
    now: open ? now : undefined,
  });

  const trigger = resolveSidebarTriggerUsage(aggregated, multiHost);
  const measured = trigger.items.map((item) => item.subscription);
  const hostLabelBySub = new Map(
    trigger.items.map((item) => [item.subscription, item.hostLabel]),
  );
  const summary = selectSidebarSummaryRings(measured, MAX_SUMMARY_RINGS);
  const overflow = measured.length - summary.length;
  const ringTypeCounts = new Map<string, number>();
  for (const sub of summary) {
    const typeKey = (sub.provider.type || sub.provider.id).toLowerCase();
    ringTypeCounts.set(typeKey, (ringTypeCounts.get(typeKey) ?? 0) + 1);
  }
  const ringTypeSeen = new Map<string, number>();
  const summaryCollisionTags = summary.map((sub) => {
    const typeKey = (sub.provider.type || sub.provider.id).toLowerCase();
    const seen = ringTypeSeen.get(typeKey) ?? 0;
    ringTypeSeen.set(typeKey, seen + 1);
    if ((ringTypeCounts.get(typeKey) ?? 0) < 2) return undefined;
    return subscriptionCollisionTag(sub, seen);
  });

  const activeSnapshot = aggregated.activeHostSnapshot;

  const warmFullStats = () => {
    void prefetchLocalStats("7d", "all", timeZone);
  };

  const ringTooltipLines = summary.map((sub) =>
    subscriptionRingTitle(sub, t, hostLabelBySub.get(sub)),
  );
  const statusTooltipLines: string[] = [];
  if (trigger.activeOffline && activeSnapshot) {
    statusTooltipLines.push(
      t("usage.triggerHostOffline", { host: activeSnapshot.host.name }),
    );
  } else if (trigger.activeDegraded && activeSnapshot) {
    for (const issue of trigger.degradedIssues) {
      if (issue.kind === "read_failed") {
        const failed = hostIssueFailedSubscriptions(issue).filter(
          (sub) => sub.notice !== "usage.noAllowance",
        );
        if (failed.length > 0) {
          for (const sub of failed) {
            const detail = sub.notice ? t(sub.notice) : t("usage.readFailed");
            statusTooltipLines.push(
              multiHost
                ? `${activeSnapshot.host.name} · ${sub.provider.name}: ${detail}`
                : `${sub.provider.name}: ${detail}`,
            );
          }
          continue;
        }
      }
      statusTooltipLines.push(
        t("usage.triggerHostUnavailable", { host: activeSnapshot.host.name }),
      );
    }
  }
  const triggerTitle =
    ringTooltipLines.length || statusTooltipLines.length
      ? [...ringTooltipLines, ...statusTooltipLines].join("\n")
      : t("usage.navigation");

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        <button
          type="button"
          className="navigation-item subscription-usage-trigger data-[state=open]:bg-control-hover data-[state=open]:text-foreground"
          data-usage-count={summary.length}
          data-usage-overflow={overflow > 0 || undefined}
          data-usage-alert={trigger.alertTone || undefined}
          aria-label={t("usage.title")}
          title={triggerTitle}
          onPointerEnter={prefetchAll}
          onFocus={prefetchAll}
        >
          {summary.length === 0 ? (
            <>
              <span className="usage-trigger-icon-wrap" aria-hidden="true">
                <Gauge size={18} strokeWidth={1.6} />
                {trigger.alertTone && (
                  <span
                    className="usage-trigger-status-dot"
                    style={{
                      backgroundColor:
                        trigger.alertTone === "attention"
                          ? "var(--status-attention)"
                          : "var(--destructive)",
                    }}
                  />
                )}
              </span>
              <span>{t("usage.navigation")}</span>
            </>
          ) : summary.length === 1 ? (
            <>
              <span
                className="subscription-usage-single-ring"
                aria-hidden="true"
              >
                <SubscriptionRing subscription={summary[0]} index={0} />
              </span>
              <span>{t("usage.navigation")}</span>
              {trigger.alertTone && (
                <span
                  className="navigation-item-badge navigation-item-badge-dot usage-trigger-alert-dot"
                  data-tone={trigger.alertTone}
                  aria-hidden="true"
                />
              )}
            </>
          ) : (
            <>
              <span
                className="subscription-usage-collapsed"
                aria-hidden="true"
              >
                <CollapsedUsageRings
                  subscriptions={summary}
                  overflow={overflow}
                />
              </span>
              <span className="subscription-usage-expanded">
                {summary.map((subscription, index) => (
                  <SubscriptionRing
                    key={`${hostLabelBySub.get(subscription) ?? ""}:${subscription.provider.id}`}
                    subscription={subscription}
                    index={index}
                    collisionTag={summaryCollisionTags[index]}
                    title={subscriptionRingTitle(
                      subscription,
                      t,
                      hostLabelBySub.get(subscription),
                    )}
                  />
                ))}
                {overflow > 0 && (
                  <span
                    aria-hidden="true"
                    className="subscription-usage-overflow tabular-nums"
                  >
                    +{overflow}
                  </span>
                )}
              </span>
              {trigger.alertTone && (
                <span
                  className="navigation-item-badge navigation-item-badge-dot usage-trigger-alert-dot"
                  data-tone={trigger.alertTone}
                  aria-hidden="true"
                />
              )}
            </>
          )}
        </button>
      </PopoverTrigger>

      <PopoverContent
        side="right"
        align="end"
        sideOffset={8}
        className={cn(
          "usage-popover-content",
          multiHost && "usage-popover-content--multi",
        )}
      >
        {open && (
          <UsagePopoverBody
            aggregated={aggregated}
            multiHost={multiHost}
            activeHostId={activeSnapshot?.host.id ?? activeHostId}
            timeZone={timeZone}
            now={now}
            refreshingHostIds={refreshingHostIds}
            isRefreshing={isRefreshing}
            onRefreshAll={refreshAll}
            onRefreshHosts={refreshHosts}
            onReconnectSSH={reconnectSSH}
            onClose={() => setOpen(false)}
            onOpenUsageStats={onOpenUsageStats}
            warmFullStats={warmFullStats}
          />
        )}
      </PopoverContent>
    </Popover>
  );
});
