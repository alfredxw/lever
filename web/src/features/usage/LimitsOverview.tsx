import { useEffect, useMemo, useState } from "react";
import { RefreshCw } from "lucide-react";
import { useTranslation } from "react-i18next";
import { RuntimeIcon } from "@/components/RuntimeIcon";
import {
  Empty,
  EmptyDescription,
  EmptyHeader,
  EmptyTitle,
} from "@/components/ui/empty";
import {
  deduplicateSingleHostSubscriptions,
  formatSubscriptionMeta,
  groupSubscriptionsByProvider,
  visibleOtherHostIssues,
  type AggregatedMultiHostUsage,
  type DeduplicatedSubscription,
  type Subscription,
} from "@/features/runtime/subscriptionUsageModel";
import { cn } from "@/lib/utils";
import {
  computeWindowPace,
  providerAccent,
  providerGroupTitle,
  resetCountdown,
  windowLabel,
} from "./format";
import { UsageHostIssueCard, UsageHostPills } from "./UsageHostStatus";

const MINUTE_MS = 60_000;

export function LimitsOverview({
  aggregated,
  multiHost,
  activeHostId,
  refreshingHostIds,
  onRefreshHosts,
  onReconnectSSH,
}: {
  aggregated: AggregatedMultiHostUsage;
  multiHost: boolean;
  activeHostId?: string;
  refreshingHostIds: ReadonlySet<string>;
  onRefreshHosts: (hostIds: readonly string[]) => Promise<void>;
  onReconnectSSH?: (nodeId: string) => Promise<void>;
}) {
  const { t, i18n } = useTranslation();
  const [now, setNow] = useState(Date.now);

  useEffect(() => {
    const timer = setInterval(() => setNow(Date.now()), MINUTE_MS);
    return () => clearInterval(timer);
  }, []);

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

  const singleHostSubs = useMemo(
    () =>
      !multiHost
        ? deduplicateSingleHostSubscriptions(
            aggregated.activeHostSnapshot?.subscriptions ?? [],
          )
        : [],
    [multiHost, aggregated.activeHostSnapshot],
  );
  const allIssues = [
    ...aggregated.activeHostIssues,
    ...visibleOtherHostIssues(aggregated),
  ];
  const isEmpty = multiHost
    ? aggregated.subscriptions.length === 0 && allIssues.length === 0
    : singleHostSubs.length === 0;

  const groupedMultiHost = useMemo(
    () =>
      groupSubscriptionsByProvider(
        aggregated.subscriptions,
        (item) => item.subscription,
        now,
      ),
    [aggregated.subscriptions, now],
  );
  const groupedSingleHost = useMemo(
    () =>
      groupSubscriptionsByProvider(
        singleHostSubs,
        (item) => item.subscription,
        now,
      ),
    [singleHostSubs, now],
  );

  const renderLimitCard = (
    sub: Subscription,
    idx: number,
    options?: {
      key?: string;
      hosts?: DeduplicatedSubscription["hosts"];
      cardRefreshing?: boolean;
      onRefreshCard?: () => void;
    },
  ) => {
    const color = providerAccent(sub.provider.type || sub.provider.id, idx);
    const metaText = formatSubscriptionMeta(sub, sub.provider.name);
    const badgeLabel = sub.plan?.trim() || sub.provider.type;
    return (
      <div
        key={options?.key ?? sub.provider.id}
        className="panel-surface usage-limit-card"
      >
        <div className="usage-limit-card-head">
          <div className="min-w-0">
            <div className="usage-limit-card-title">
              {multiHost ? (
                <RuntimeIcon provider={sub.provider} size={16} />
              ) : (
                <span
                  className="usage-series-dot"
                  style={{ backgroundColor: color }}
                />
              )}
              <span className="truncate">{sub.provider.name}</span>
            </div>
            {metaText && (
              <div className="usage-limit-card-sub truncate" title={metaText}>
                {metaText}
              </div>
            )}
          </div>
          <div className="inline-flex shrink-0 items-center gap-1.5">
            <span className="usage-limit-badge">{badgeLabel}</span>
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
                  size={12}
                  strokeWidth={1.9}
                  className={cn(options.cardRefreshing && "animate-spin")}
                  aria-hidden="true"
                />
              </button>
            )}
          </div>
        </div>

        {multiHost && options?.hosts && options.hosts.length > 0 && (
          <UsageHostPills
            hosts={options.hosts}
            activeHostId={activeHostId}
            className="mb-0 -mt-1.5"
          />
        )}

        {sub.notice && (
          <p className="text-xs text-muted-foreground">{t(sub.notice)}</p>
        )}

        {sub.windows.map((win, winIdx) => {
          const pace = computeWindowPace(win, now);
          const resetMs = win.resetsAt ? Date.parse(win.resetsAt) : NaN;
          const showGroup =
            win.group && win.group !== sub.windows[winIdx - 1]?.group;
          const paceText =
            pace.usedPercent >= 90
              ? t("usage.paceNearLimit")
              : pace.delta !== null
                ? pace.delta >= 6
                  ? t("usage.paceNoteFast", { delta: pace.delta })
                  : pace.delta <= -6
                    ? t("usage.paceNoteLow", {
                        delta: Math.abs(pace.delta),
                      })
                    : t("usage.paceNoteSteady", {
                        delta:
                          pace.delta >= 0
                            ? `+${pace.delta}`
                            : String(pace.delta),
                      })
                : null;

          return (
            <div key={win.id} className="usage-limit-win">
              {showGroup && (
                <div className="text-xs font-medium text-muted-foreground">
                  {win.group}
                </div>
              )}
              <div className="usage-limit-win-row tabular-nums">
                <div className="usage-limit-win-meta">
                  <span>{windowLabel(win, t)}</span>
                  {Number.isFinite(resetMs) && resetMs > now && (
                    <time
                      dateTime={win.resetsAt}
                      title={resetFormat.format(resetMs)}
                    >
                      {t("usage.reset", {
                        when: resetCountdown(resetMs - now),
                      })}
                    </time>
                  )}
                </div>
                <span className="usage-limit-win-pct">
                  {t("usage.remaining", {
                    percent: percentFormat.format(pace.remainingPercent / 100),
                  })}
                </span>
              </div>

              <div
                className="usage-pace-bar"
                style={{
                  backgroundColor: `color-mix(in srgb, ${color} 15%, transparent)`,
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

              <div className="usage-pace-note">
                <span
                  className={
                    pace.status === "fast"
                      ? "usage-pace-fast"
                      : pace.status === "ok"
                        ? "usage-pace-ok"
                        : undefined
                  }
                >
                  {paceText ?? ""}
                </span>
                <span className="tabular-nums">
                  {pace.elapsedPercent !== null
                    ? t("usage.paceUsedElapsed", {
                        used: pace.usedPercent,
                        elapsed: pace.elapsedPercent,
                      })
                    : t("usage.paceUsedOnly", {
                        used: pace.usedPercent,
                      })}
                </span>
              </div>
            </div>
          );
        })}
      </div>
    );
  };

  return (
    <section className="flex flex-col gap-4">
      <div className="flex flex-wrap items-baseline justify-between gap-2">
        <div>
          <h3 className="usage-section-title">{t("usage.limitsHeading")}</h3>
          <p className="mt-1 text-xs text-muted-foreground">
            {multiHost
              ? t("usage.limitsSubtitleMultiHost")
              : t("usage.limitsSubtitle")}
          </p>
        </div>
      </div>

      {isEmpty ? (
        <Empty className="panel-surface py-10">
          <EmptyHeader>
            <EmptyTitle>{t("usage.limitsEmptyTitle")}</EmptyTitle>
            <EmptyDescription>{t("usage.limitsEmptyDesc")}</EmptyDescription>
          </EmptyHeader>
        </Empty>
      ) : !multiHost ? (
        <div className="flex flex-col gap-5">
          {groupedSingleHost
            .filter((g) => g.grouped)
            .map((group) => (
              <div key={`group:${group.type}`} className="usage-limit-group">
                <div className="usage-limit-group-head">
                  <RuntimeIcon
                    provider={group.items[0].subscription.provider}
                    size={15}
                  />
                  <span>{providerGroupTitle(group.type)}</span>
                  <span className="usage-pop-group-count tabular-nums">
                    {group.items.length}
                  </span>
                </div>
                <div className="usage-limits-grid">
                  {group.items.map((item, idx) =>
                    renderLimitCard(item.subscription, idx, { key: item.key }),
                  )}
                </div>
              </div>
            ))}
          {groupedSingleHost.some((g) => !g.grouped) && (
            <div className="usage-limits-grid">
              {groupedSingleHost
                .filter((g) => !g.grouped)
                .map((group, idx) =>
                  renderLimitCard(group.items[0].subscription, idx, {
                    key: group.items[0].key,
                  }),
                )}
            </div>
          )}
        </div>
      ) : (
        <div className="flex flex-col gap-5">
          {groupedMultiHost
            .filter((g) => g.grouped)
            .map((group) => (
              <div key={`group:${group.type}`} className="usage-limit-group">
                <div className="usage-limit-group-head">
                  <RuntimeIcon
                    provider={group.items[0].subscription.provider}
                    size={15}
                  />
                  <span>{providerGroupTitle(group.type)}</span>
                  <span className="usage-pop-group-count tabular-nums">
                    {group.items.length}
                  </span>
                </div>
                <div className="usage-limits-grid">
                  {group.items.map((item, idx) => {
                    const hostIds = item.hosts.map((h) => h.id);
                    const cardRefreshing = hostIds.some((id) =>
                      refreshingHostIds.has(id),
                    );
                    return renderLimitCard(item.subscription, idx, {
                      key: item.key,
                      hosts: item.hosts,
                      cardRefreshing,
                      onRefreshCard: () => void onRefreshHosts(hostIds),
                    });
                  })}
                </div>
              </div>
            ))}
          {groupedMultiHost.some((g) => !g.grouped) && (
            <div className="usage-limits-grid">
              {groupedMultiHost
                .filter((g) => !g.grouped)
                .map((group, idx) => {
                  const item = group.items[0];
                  const hostIds = item.hosts.map((h) => h.id);
                  const cardRefreshing = hostIds.some((id) =>
                    refreshingHostIds.has(id),
                  );
                  return renderLimitCard(item.subscription, idx, {
                    key: item.key,
                    hosts: item.hosts,
                    cardRefreshing,
                    onRefreshCard: () => void onRefreshHosts(hostIds),
                  });
                })}
            </div>
          )}

          {allIssues.length > 0 && (
            <div className="flex flex-col gap-2.5">
              <div className="text-xs font-medium text-muted-foreground">
                {t("usage.limitsDegradedHeading")}
              </div>
              <div className="usage-limits-grid">
                {allIssues.map((issue) => (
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
            </div>
          )}
        </div>
      )}
    </section>
  );
}
