import type { InfiniteData, QueryClient } from "@tanstack/react-query";
import type { Event, Item, Overview, Run } from "./types.gen";

// Track the highest applied latest-wins revision per device and run item so
// out-of-order frames never regress visible streaming text.
const latestProgressRev = new Map<string, number>();

export function resetProgressRevisions(nodeId?: string): void {
  if (nodeId === undefined) {
    latestProgressRev.clear();
    return;
  }
  const prefix = `${nodeId}:`;
  for (const key of latestProgressRev.keys()) {
    if (key.startsWith(prefix)) {
      latestProgressRev.delete(key);
    }
  }
}

function isActiveRunStatus(status: string): boolean {
  return (
    status === "starting" ||
    status === "running" ||
    status === "waiting_user" ||
    status === "cancelling" ||
    status === "unknown"
  );
}

function isPendingRunStatus(status: string): boolean {
  return status === "queued" || status === "paused" || status === "steering";
}

function runStatusRank(status: string): number {
  if (isPendingRunStatus(status)) return 1;
  if (status === "starting") return 2;
  if (isActiveRunStatus(status)) return 3;
  return 4; // terminal: completed, failed, stopped, cancelled, interrupted, steered, etc.
}

function isTerminalItemStatus(status: string): boolean {
  return (
    Boolean(status) &&
    status !== "running" &&
    status !== "pending" &&
    status !== "starting"
  );
}

/**
 * Merges two snapshots of the same run monotonically:
 * - Terminal run status wins over active/pending status.
 * - Between active snapshots, the snapshot with more items (or higher lifecycle
 *   rank) wins as the base, while preserving any item that already reached a
 *   terminal status or longer prefix-matching streamed text on the other snapshot.
 * - Returns the unchanged base reference when no fields improve so React memo
 *   checks remain referentially stable.
 */
export function mergeRunSnapshot(primary: Run, secondary: Run | undefined): Run {
  if (!secondary || secondary === primary || secondary.id !== primary.id) {
    return primary;
  }
  const primaryRank = runStatusRank(primary.status);
  const secondaryRank = runStatusRank(secondary.status);
  const primaryItems = Array.isArray(primary.items) ? primary.items : [];
  const secondaryItems = Array.isArray(secondary.items) ? secondary.items : [];

  if (primaryRank === 4 && secondaryRank < 4) {
    if (primaryItems.length === 0 && secondaryItems.length > 0) {
      return {
        ...primary,
        items: secondaryItems,
        attachments: primary.attachments?.length
          ? primary.attachments
          : (secondary.attachments ?? []),
      };
    }
    return primary;
  }
  if (secondaryRank === 4 && primaryRank < 4) {
    if (secondaryItems.length === 0 && primaryItems.length > 0) {
      return {
        ...secondary,
        items: primaryItems,
        attachments: secondary.attachments?.length
          ? secondary.attachments
          : (primary.attachments ?? []),
      };
    }
    return secondary;
  }
  if (primaryRank === 4 && secondaryRank === 4) {
    if (secondaryItems.length > primaryItems.length) return secondary;
    if (primaryItems.length > secondaryItems.length) return primary;
    const altById = new Map<string, Item>(secondaryItems.map((it) => [it.id, it]));
    let patched = false;
    const mergedItems = primaryItems.map((it) => {
      const alt = altById.get(it.id);
      if (
        alt &&
        typeof alt.text === "string" &&
        typeof it.text === "string" &&
        alt.text.length > it.text.length &&
        alt.text.startsWith(it.text)
      ) {
        patched = true;
        return { ...it, text: alt.text };
      }
      return it;
    });
    return patched ? { ...primary, items: mergedItems } : primary;
  }

  let base = primary;
  let other = secondary;
  if (secondaryRank > primaryRank) {
    base = secondary;
    other = primary;
  } else if (
    secondaryRank === primaryRank &&
    secondaryItems.length > primaryItems.length
  ) {
    base = secondary;
    other = primary;
  }

  const baseItems = Array.isArray(base.items) ? base.items : [];
  const otherItems = Array.isArray(other.items) ? other.items : [];
  let nextItems = baseItems;
  if (baseItems.length === 0 && otherItems.length > 0) {
    nextItems = otherItems;
  } else if (otherItems.length > 0) {
    const otherById = new Map<string, Item>(otherItems.map((it) => [it.id, it]));
    let patched = false;
    const merged = baseItems.map((it) => {
      const alt = otherById.get(it.id);
      if (!alt) return it;
      if (!isTerminalItemStatus(it.status) && isTerminalItemStatus(alt.status)) {
        patched = true;
        return alt;
      }
      if (
        !isTerminalItemStatus(it.status) &&
        typeof alt.text === "string" &&
        typeof it.text === "string" &&
        alt.text.length > it.text.length &&
        alt.text.startsWith(it.text)
      ) {
        patched = true;
        return { ...it, text: alt.text };
      }
      return it;
    });
    if (patched) nextItems = merged;
  }

  const baseAttachments = Array.isArray(base.attachments) ? base.attachments : [];
  const nextAttachments =
    baseAttachments.length === 0 && other.attachments?.length
      ? other.attachments
      : baseAttachments;

  if (nextItems === base.items && nextAttachments === base.attachments) {
    return base;
  }
  return { ...base, items: nextItems, attachments: nextAttachments };
}

export function pickFresherRun(
  liveRun: Run | undefined,
  pageRun: Run | undefined,
): Run | undefined {
  if (!liveRun) return pageRun;
  if (!pageRun) return liveRun;
  return mergeRunSnapshot(liveRun, pageRun);
}

/**
 * Reconciles freshly fetched history runs back into `["overview"].runs` so a
 * stale overview snapshot never shadows fresher items, streamed text, or
 * terminal completions loaded by `/chats/{id}`, `/agents/{id}/topics`, or
 * `/sessions/{id}/runs`.
 */
export function syncOverviewRunItems(
  queryClient: QueryClient,
  runs: readonly Run[],
): void {
  if (!runs.length) return;
  const byId = new Map(runs.map((r) => [r.id, r]));
  const query =
    typeof queryClient.getQueryCache === "function"
      ? queryClient.getQueryCache().find({ queryKey: ["overview"] })
      : undefined;
  const old = (query?.state.data ??
    (typeof queryClient.getQueryData === "function"
      ? queryClient.getQueryData<Overview>(["overview"])
      : undefined)) as Overview | undefined;
  if (!old?.runs?.length) return;

  let changed = false;
  const nextRuns: Run[] = [];
  for (const run of old.runs) {
    const fresh = byId.get(run.id);
    if (!fresh) {
      nextRuns.push(run);
      continue;
    }
    const merged = mergeRunSnapshot(fresh, run);
    if (runStatusRank(merged.status) === 4) {
      changed = true;
      continue;
    }
    if (merged !== run) {
      changed = true;
      nextRuns.push(merged);
    } else {
      nextRuns.push(run);
    }
  }
  if (!changed) return;

  const wasInvalidated = query?.state.isInvalidated ?? false;
  const updatedAt = query?.state.dataUpdatedAt ?? 0;
  queryClient.setQueryData<Overview>(
    ["overview"],
    (current) => (current ? { ...current, runs: nextRuns } : current),
    updatedAt > 0 ? { updatedAt } : undefined,
  );
  if (wasInvalidated && query) {
    query.setState({ isInvalidated: true });
  }
}

export function applyRunProgress(run: Run, event: Event): Run {
  const patch = event.progress;
  if (!patch || run.id !== event.runId || run.status !== "running") return run;
  const index = run.items?.findIndex((item) => item.id === patch.id) ?? -1;
  const item = run.items?.[index];
  if (!item || item.kind !== patch.kind || item.status !== "running")
    return run;

  const key = `${event.nodeId ?? ""}:${run.id}:${patch.id}`;
  const rev = patch.rev ?? 0;
  const prevRev = latestProgressRev.get(key) ?? 0;
  if (rev > 0 && rev < prevRev) return run;

  let text: string;
  if (typeof patch.text === "string" && patch.text.length > 0) {
    // Latest-wins direct replacement: resilient to dropped intermediate frames.
    text = patch.text;
    if (rev === 0 && text.length < item.text.length) {
      return run;
    }
  } else if (typeof patch.delta === "string" && patch.delta.length > 0) {
    // Checkpoint-anchored UTF-16 offset + delta: O(N) wire size, stateless,
    // and self-healing across dropped or coalesced frames. If the local item
    // has not caught up to the checkpoint offset yet, skip without advancing
    // latestProgressRev so the next frame applies once the durable run arrives.
    const offset = patch.offset ?? 0;
    if (offset < 0 || item.text.length < offset) {
      return run;
    }
    text = item.text.slice(0, offset) + patch.delta;
    if (rev === 0 && text.length < item.text.length) {
      return run;
    }
  } else {
    const base = patch.base ?? "";
    const append = patch.append ?? "";
    text = base + append;
    if (
      !item.text.startsWith(base) ||
      !text.startsWith(item.text)
    ) {
      return run;
    }
  }

  if (rev > 0) {
    if (latestProgressRev.has(key)) {
      latestProgressRev.delete(key);
    } else if (latestProgressRev.size >= 512) {
      const oldest = latestProgressRev.keys().next().value;
      if (oldest !== undefined) latestProgressRev.delete(oldest);
    }
    latestProgressRev.set(key, rev);
  }
  if (text === item.text) return run;
  const items = run.items!.slice();
  items[index] = { ...item, text };
  return { ...run, items };
}

export function progressRuns(runs: Run[], event: Event): Run[] | undefined {
  const index = runs.findIndex((run) => run.id === event.runId);
  if (index < 0) return;
  const next = applyRunProgress(runs[index], event);
  if (next === runs[index]) return;
  const updated = runs.slice();
  updated[index] = next;
  return updated;
}

export function progressHistory<Page extends { runs: Run[] }>(
  history: InfiniteData<Page> | undefined,
  event: Event,
): InfiniteData<Page> | undefined {
  if (!history) return;
  let changed = false;
  const pages = history.pages.map((page) => {
    const runs = progressRuns(page.runs, event);
    if (!runs) return page;
    changed = true;
    return { ...page, runs };
  });
  return changed ? { ...history, pages } : undefined;
}
