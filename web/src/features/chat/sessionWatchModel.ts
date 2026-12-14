import type { TFunction } from "i18next";
import type { Automation } from "../../api/types.gen.ts";

export type SessionWatchSummary = {
  watches: Automation[];
  activeCount: number;
  pausedCount: number;
  expiredCount: number;
  hasActive: boolean;
  primaryWatch: Automation;
};

export function formatSessionWatchRemaining(
  targetSec: number,
  nowMs: number,
): string | null {
  const diffSec = Math.round(targetSec - nowMs / 1000);
  if (diffSec <= 0) return null;
  if (diffSec < 60) return `${diffSec}s`;
  const mins = Math.floor(diffSec / 60);
  if (mins < 60) return `${mins}m`;
  const hours = Math.floor(mins / 60);
  const remMins = mins % 60;
  return remMins > 0 ? `${hours}h ${remMins}m` : `${hours}h`;
}

export function isSessionWatch(plan: Pick<Automation, "sessionBound" | "destination">): boolean {
  return Boolean(
    plan.sessionBound &&
      plan.destination.mode === "session" &&
      plan.destination.sessionId,
  );
}

export function isSessionWatchExpired(
  watch: Pick<Automation, "enabled" | "trigger">,
  nowMs: number,
): boolean {
  const expiresAt = watch.trigger.schedule?.expiresAt;
  return Boolean(expiresAt) && !watch.enabled && (expiresAt ?? 0) * 1000 <= nowMs;
}

export function groupSessionWatches(
  plans: readonly Automation[] | undefined,
  nowMs: number,
): Map<string, SessionWatchSummary> {
  const grouped = new Map<string, Automation[]>();
  for (const plan of plans ?? []) {
    if (!isSessionWatch(plan)) continue;
    const sessionId = plan.destination.sessionId!;
    const list = grouped.get(sessionId);
    if (list) list.push(plan);
    else grouped.set(sessionId, [plan]);
  }
  const summaries = new Map<string, SessionWatchSummary>();
  for (const [sessionId, watches] of grouped) {
    let activeCount = 0;
    let pausedCount = 0;
    let expiredCount = 0;
    let firstActive: Automation | undefined;
    for (const watch of watches) {
      if (watch.enabled) {
        activeCount += 1;
        firstActive ??= watch;
      } else if (isSessionWatchExpired(watch, nowMs)) {
        expiredCount += 1;
      } else {
        pausedCount += 1;
      }
    }
    summaries.set(sessionId, {
      watches,
      activeCount,
      pausedCount,
      expiredCount,
      hasActive: activeCount > 0,
      primaryWatch: firstActive ?? watches[0],
    });
  }
  return summaries;
}

export function formatSessionWatchLabel(
  summary: SessionWatchSummary | undefined,
  t: TFunction,
): string {
  if (!summary) return "";
  if (summary.hasActive) {
    const names = summary.watches
      .filter((watch) => watch.enabled)
      .map((watch) => watch.name.trim())
      .filter(Boolean);
    return names.length
      ? t("agents.watchActiveNamed", { name: names.join(" · ") })
      : t("agents.watchActive");
  }
  const names = summary.watches
    .map((watch) => watch.name.trim())
    .filter(Boolean);
  if (summary.pausedCount > 0) {
    return names.length
      ? t("agents.watchPausedNamed", { name: names.join(" · ") })
      : t("agents.watchPaused");
  }
  return names.length
    ? t("agents.watchExpiredNamed", { name: names.join(" · ") })
    : t("agents.watchExpired");
}
