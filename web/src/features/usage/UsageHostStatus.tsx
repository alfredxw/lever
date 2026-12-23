import { useState } from "react";
import { RefreshCw } from "lucide-react";
import { useTranslation } from "react-i18next";
import { RuntimeIcon } from "@/components/RuntimeIcon";
import { HostIcon } from "@/features/nodes/HostScopeMenu";
import {
  hostIssueFailedSubscriptions,
  hostIssueSeverity,
  type HostUsageIssue,
  type UsageHostMeta,
} from "@/features/runtime/subscriptionUsageModel";
import { cn } from "@/lib/utils";
import {
  computeWindowPace,
  providerAccent,
  resetCountdown,
  windowLabel,
} from "./format";

export function UsageHostPills({
  hosts,
  activeHostId,
  className,
}: {
  hosts: readonly UsageHostMeta[];
  activeHostId?: string;
  className?: string;
}) {
  const { t } = useTranslation();
  if (!hosts.length) return null;

  return (
    <div className={cn("usage-host-pills", className)}>
      {hosts.map((host) => {
        const isCurrent = host.id === activeHostId;
        const isSsh = host.isRemote && host.route === "ssh";
        return (
          <span
            key={host.id}
            className={cn(
              "usage-host-pill",
              isCurrent && "usage-host-pill--current",
            )}
            title={isSsh ? `${host.name} (${t("usage.hostRouteSsh")})` : host.name}
          >
            <HostIcon
              host={{
                id: host.id,
                isRemote: host.isRemote,
                node: host.platform ? ({ platform: host.platform } as never) : undefined,
              }}
              className="size-2.5 shrink-0"
            />
            <span className="usage-host-pill-label">{host.name}</span>
            {isSsh && (
              <span className="usage-host-pill-route">
                {t("usage.hostRouteSsh")}
              </span>
            )}
            {isCurrent && (
              <span className="usage-host-pill-current">
                {t("usage.currentHost")}
              </span>
            )}
          </span>
        );
      })}
    </div>
  );
}

function formatShortTime(
  iso: string | undefined,
  locale: string,
): string | undefined {
  if (!iso) return undefined;
  const ms = Date.parse(iso);
  if (!Number.isFinite(ms)) return undefined;
  return new Intl.DateTimeFormat(locale, {
    hour: "2-digit",
    minute: "2-digit",
    hour12: false,
  }).format(ms);
}

export function UsageHostIssueCard({
  issue,
  activeHostId,
  now,
  refreshing = false,
  onRetry,
  onReconnect,
  resetFormat,
  percentFormat,
}: {
  issue: HostUsageIssue;
  activeHostId?: string;
  now: number;
  refreshing?: boolean;
  onRetry?: (hostId: string) => void;
  onReconnect?: (hostId: string) => Promise<void>;
  resetFormat: Intl.DateTimeFormat;
  percentFormat: Intl.NumberFormat;
}) {
  const { t, i18n } = useTranslation();
  const [reconnecting, setReconnecting] = useState(false);
  const { host, kind, cachedSubscriptions, cachedExpired } = issue;
  const failedSubscriptions = hostIssueFailedSubscriptions(issue);
  const loadingSubscriptions = issue.loadingSubscriptions ?? [];
  const severity = hostIssueSeverity(issue);
  const isCurrent = host.id === activeHostId;
  const isSsh = host.isRemote && host.route === "ssh";
  const lastTime = formatShortTime(issue.lastUpdatedAt, i18n.language);

  let dotClass = "usage-host-dot--offline";
  let badgeText: string | null = t("usage.hostOfflineBadge");
  if (kind === "unsupported") {
    dotClass = "usage-host-dot--warn";
    badgeText = t("usage.hostUnsupportedBadge");
  } else if (kind === "loading") {
    dotClass = "usage-host-dot--online";
    badgeText = t("usage.hostOnlineBadge");
  } else if (kind === "error") {
    dotClass = "usage-host-dot--error";
    badgeText = t("usage.hostErrorBadge");
  } else if (kind === "read_failed") {
    dotClass =
      severity === "danger"
        ? "usage-host-dot--error"
        : severity === "attention"
          ? "usage-host-dot--warn"
          : "usage-host-dot--offline";
    badgeText = null;
  }

  const canReconnect = kind === "offline" && host.isRemote && Boolean(onReconnect);
  const canRetry =
    (kind === "error" || kind === "read_failed") &&
    host.online &&
    Boolean(onRetry);
  const hasAction = canReconnect || canRetry;

  let statusLine: string | null = null;
  let warnTone = false;
  if (kind === "offline") {
    if (cachedSubscriptions.length > 0) {
      warnTone = true;
      statusLine = lastTime
        ? t("usage.hostOfflineCached", { time: lastTime })
        : t("usage.hostOfflineCachedNoTime");
    } else if (cachedExpired) {
      statusLine = t("usage.hostOfflineExpired");
    } else {
      statusLine = t("usage.hostOfflineUnavailable");
    }
  } else if (kind === "unsupported") {
    statusLine = t("usage.hostUnsupportedDesc");
  } else if (kind === "loading") {
    statusLine = t("usage.hostLoading");
  } else if (kind === "read_failed") {
    if (failedSubscriptions.length === 0) {
      statusLine = t("usage.hostErrorUnavailable");
    }
  } else if (kind === "error") {
    if (cachedSubscriptions.length > 0) {
      warnTone = true;
      statusLine = lastTime
        ? t("usage.hostErrorCached", { time: lastTime })
        : t("usage.hostErrorCachedNoTime");
    } else {
      statusLine = t("usage.hostErrorUnavailable");
    }
  }

  return (
    <div className="usage-host-issue-card">
      <div className="usage-host-issue-head">
        <span className="usage-host-issue-title">
          <span className={cn("usage-host-dot", dotClass)} aria-hidden="true" />
          <HostIcon
            host={{
              id: host.id,
              isRemote: host.isRemote,
              node: host.platform ? ({ platform: host.platform } as never) : undefined,
            }}
            className="size-3 shrink-0 text-muted-foreground"
          />
          <span className="truncate" title={host.name}>
            {host.name}
          </span>
          {isSsh && (
            <span className="usage-host-issue-route">
              {t("usage.hostRouteSsh")}
            </span>
          )}
          {isCurrent && (
            <span className="usage-host-pill-current">
              {t("usage.currentHost")}
            </span>
          )}
        </span>

        {canReconnect && (
          <button
            type="button"
            className="usage-pop-text-btn"
            disabled={reconnecting}
            onClick={async () => {
              if (!onReconnect) return;
              setReconnecting(true);
              try {
                await onReconnect(host.id);
              } finally {
                setReconnecting(false);
              }
            }}
          >
            <RefreshCw
              size={11}
              strokeWidth={1.9}
              className={cn(reconnecting && "animate-spin")}
              aria-hidden="true"
            />
            <span>
              {reconnecting
                ? t("usage.hostReconnecting")
                : t("usage.hostReconnect")}
            </span>
          </button>
        )}

        {canRetry && (
          <button
            type="button"
            className="usage-pop-text-btn"
            disabled={refreshing}
            onClick={() => onRetry?.(host.id)}
          >
            <RefreshCw
              size={11}
              strokeWidth={1.9}
              className={cn(refreshing && "animate-spin")}
              aria-hidden="true"
            />
            <span>{t("usage.hostRetry")}</span>
          </button>
        )}

        {!hasAction && badgeText && (
          <span className="usage-host-issue-badge">{badgeText}</span>
        )}
      </div>

      {kind === "read_failed" &&
        (failedSubscriptions.length > 0 || loadingSubscriptions.length > 0) && (
          <div className="usage-host-issue-providers">
            {failedSubscriptions.map((sub) => (
              <div
                key={`${host.id}:${sub.provider.id}`}
                className="usage-host-issue-provider"
              >
                <div className="usage-host-issue-provider-head">
                  <RuntimeIcon provider={sub.provider} size={12} />
                  <span className="truncate">{sub.provider.name}</span>
                </div>
                <p className="usage-host-issue-desc">
                  {t(sub.notice ?? "usage.readFailed")}
                </p>
              </div>
            ))}
            {loadingSubscriptions.map((sub) => (
              <div
                key={`${host.id}:loading:${sub.provider.id}`}
                className="usage-host-issue-provider"
              >
                <div className="usage-host-issue-provider-head">
                  <RuntimeIcon provider={sub.provider} size={12} />
                  <span className="truncate">{sub.provider.name}</span>
                  <span className="usage-host-issue-badge">
                    {t("usage.loading")}
                  </span>
                </div>
              </div>
            ))}
          </div>
        )}

      {statusLine && (
        <p className={warnTone ? "usage-host-issue-warn" : "usage-host-issue-desc"}>
          {statusLine}
        </p>
      )}

      {cachedSubscriptions.length > 0 && (
        <div className="usage-stale-windows flex flex-col gap-2">
          {cachedSubscriptions.map((sub, idx) => {
            const color = providerAccent(
              sub.provider.type || sub.provider.id,
              idx,
            );
            return (
              <div key={`${host.id}:${sub.provider.id}`}>
                <div className="mb-1 flex items-center gap-1.5 text-xs font-medium text-foreground">
                  <RuntimeIcon provider={sub.provider} size={12} />
                  <span className="truncate">{sub.provider.name}</span>
                </div>
                {sub.windows.map((window, windowIndex) => {
                  const reset = Date.parse(window.resetsAt ?? "");
                  const pace = computeWindowPace(window, now);
                  const showGroup =
                    window.group &&
                    window.group !== sub.windows[windowIndex - 1]?.group;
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
                            percent: percentFormat.format(
                              pace.remainingPercent / 100,
                            ),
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
                          />
                        )}
                      </div>
                    </div>
                  );
                })}
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}
