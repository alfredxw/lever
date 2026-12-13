import type { InfiniteData } from "@tanstack/react-query";
import type { Event, Run } from "./types.gen";

// Track the highest applied latest-wins revision per device and run item so
// out-of-order frames never regress visible streaming text.
const latestProgressRev = new Map<string, number>();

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
    if (text === item.text || (rev === 0 && text.length < item.text.length)) {
      return run;
    }
  } else {
    const base = patch.base ?? "";
    const append = patch.append ?? "";
    text = base + append;
    if (
      !item.text.startsWith(base) ||
      !text.startsWith(item.text) ||
      text === item.text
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
