import type { ReadRange, Run } from "@/api/types.gen";

const activeStatuses = new Set([
  "starting",
  "running",
  "waiting_user",
  "cancelling",
  "unknown",
]);

export function pickFirstUnreadRun(
  runs: readonly Pick<Run, "id" | "status" | "unreadSequence">[],
  readCursor: number,
  readAhead: readonly ReadRange[] = [],
): { run?: Pick<Run, "id" | "status" | "unreadSequence">; matched: boolean } {
  const wasRead = (seq: number) =>
    readAhead.some(({ after, through }) => seq > after && seq <= through);
  const firstUnread = runs.find(({ unreadSequence = 0 }) =>
    unreadSequence > readCursor && !wasRead(unreadSequence),
  );
  if (firstUnread) return { run: firstUnread, matched: true };
  // Legacy runs predating per-run unread cursors fall back to the newest turn
  // that could have surfaced the unread state.
  let fallback: (typeof runs)[number] | undefined;
  for (let i = runs.length - 1; i >= 0; i--) {
    const run = runs[i];
    if (wasRead(run.unreadSequence ?? 0)) continue;
    fallback ??= run;
    if (
      !activeStatuses.has(run.status) ||
      run.status === "waiting_user" ||
      run.status === "unknown"
    ) {
      return { run, matched: false };
    }
  }
  return { run: fallback, matched: false };
}
