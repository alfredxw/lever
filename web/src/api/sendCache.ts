import type { InfiniteData, QueryClient } from "@tanstack/react-query";
import type {
  AgentTopicsView,
  Chat,
  ChatView,
  Conversation,
  Overview,
  Run,
  Scope,
  Session,
  SessionHandoff,
  SessionRuns,
  SessionView,
  TimelineEntry,
} from "./types.gen";
import { mergeRunSnapshot, patchCachedOverview } from "./runProgress.ts";

export const OPTIMISTIC_RUN_PREFIX = "optimistic:";

const MAX_KNOWN_SEND_KEYS = 256;
const knownSendKeys = new Map<string, string>();

const MAX_LIVE_RUN_WRITES = 256;
const liveRunWrites = new Map<string, number>();

export function optimisticRunId(commandId: string): string {
  return `${OPTIMISTIC_RUN_PREFIX}${commandId}`;
}

export function isOptimisticRunId(runId: string | undefined): boolean {
  return Boolean(runId?.startsWith(OPTIMISTIC_RUN_PREFIX));
}

function optimisticCommandIdOf(run: Pick<Run, "id" | "commandId">): string {
  if (run.commandId) return run.commandId;
  if (isOptimisticRunId(run.id)) {
    return run.id.slice(OPTIMISTIC_RUN_PREFIX.length);
  }
  return "";
}

/**
 * Remembers the stable `cmd:<commandId>` UI key for a confirmed run ID so
 * inline steer items (which only carry `item.id = run.id`) and remote runs
 * (whose server-side `commandId` is hashed to `hub:<digest>`) keep the exact
 * same React/virtualizer key as their optimistic frame-0 bubble.
 */
export function rememberRunSendKey(
  runId: string | undefined,
  commandId: string | undefined,
): void {
  if (!runId || !commandId || isOptimisticRunId(runId)) return;
  const sendKey = `cmd:${commandId}`;
  const existing = knownSendKeys.get(runId);
  // Keep a previously bound client UUID key rather than overwriting it with a
  // remote host's hashed `hub:` commandId.
  if (existing && commandId.startsWith("hub:") && !existing.startsWith("cmd:hub:")) {
    return;
  }
  if (existing === sendKey) return;
  if (knownSendKeys.size >= MAX_KNOWN_SEND_KEYS) {
    const oldest = knownSendKeys.keys().next().value;
    if (oldest !== undefined) knownSendKeys.delete(oldest);
  }
  knownSendKeys.set(runId, sendKey);
}

/**
 * Stable UI row identity across the optimistic-to-server swap.
 * Optimistic runs use `optimistic:<commandId>` while confirmed runs carry
 * `commandId`; mapping both to `cmd:<commandId>` keeps list keys stable so
 * bubbles never unmount/remount or replay entry animations when confirmed.
 */
export function runSendKey(
  run: Pick<Run, "id" | "commandId"> | undefined,
): string {
  if (!run) return "";
  if (isOptimisticRunId(run.id)) {
    return `cmd:${run.id.slice(OPTIMISTIC_RUN_PREFIX.length)}`;
  }
  const remembered = knownSendKeys.get(run.id);
  if (remembered) return remembered;
  if (run.commandId) return `cmd:${run.commandId}`;
  return run.id;
}

export function matchesOptimisticRun(optimistic: Run, realRun: Run): boolean {
  if (!isOptimisticRunId(optimistic.id) || isOptimisticRunId(realRun.id)) {
    return false;
  }
  const optCmd = optimisticCommandIdOf(optimistic);
  if (realRun.commandId) {
    if (
      (optCmd && optCmd === realRun.commandId) ||
      optimistic.id === optimisticRunId(realRun.commandId)
    ) {
      return true;
    }
    // Remote hosts hash client commandIds to `hub:<digest>` in ApplyPeer; allow
    // payload+recency matching in that case, while keeping distinct local UUIDs
    // strictly separated even when prompt texts match.
    const isRemoteHashed =
      realRun.commandId.startsWith("hub:") && !optCmd.startsWith("hub:");
    if (optCmd && !isRemoteHashed) return false;
  }
  if (
    optimistic.sessionId !== realRun.sessionId ||
    optimistic.input !== realRun.input
  ) {
    return false;
  }
  if (
    (optimistic.steerRunId || realRun.steerRunId) &&
    optimistic.steerRunId !== realRun.steerRunId
  ) {
    return false;
  }
  // Fallback (remote `hub:` or legacy hosts without run.commandId): never let an
  // older turn with identical text (e.g. a previous "continue") swallow a
  // freshly sent bubble.
  const optMs = Date.parse(optimistic.createdAt || "");
  const realMs = Date.parse(realRun.createdAt || "");
  if (Number.isFinite(optMs) && Number.isFinite(realMs) && realMs < optMs - 15_000) {
    return false;
  }
  return true;
}

// Per-scope monotonic live-write watermarks so an in-flight history snapshot
// started before a local/realtime write cannot wipe newly seeded or optimistic
// turns when it resolves later.
const liveChatWrites = new Map<string, number>();
const liveSessionWrites = new Map<string, number>();
const liveAgentTopicsWrites = new Map<string, number>();

export function markLiveChatWrite(chatId: string, at = Date.now()): void {
  if (!chatId) return;
  const prev = liveChatWrites.get(chatId) ?? 0;
  if (at >= prev) liveChatWrites.set(chatId, at);
}

export function markLiveSessionWrite(sessionId: string, at = Date.now()): void {
  if (!sessionId) return;
  const prev = liveSessionWrites.get(sessionId) ?? 0;
  if (at >= prev) liveSessionWrites.set(sessionId, at);
}

export function markLiveAgentTopicsWrite(agentId: string, at = Date.now()): void {
  if (!agentId) return;
  const prev = liveAgentTopicsWrites.get(agentId) ?? 0;
  if (at >= prev) liveAgentTopicsWrites.set(agentId, at);
}

export function markLiveRunWrite(runId: string, at = Date.now()): void {
  if (!runId) return;
  const prev = liveRunWrites.get(runId) ?? 0;
  if (at < prev) return;
  if (!liveRunWrites.has(runId) && liveRunWrites.size >= MAX_LIVE_RUN_WRITES) {
    const oldest = liveRunWrites.keys().next().value;
    if (oldest !== undefined) liveRunWrites.delete(oldest);
  }
  liveRunWrites.set(runId, at);
}

function matchAndBindOptimisticRun(
  optimistic: Run,
  incomingRuns: readonly Run[],
): boolean {
  const matched = incomingRuns.find((realRun) =>
    matchesOptimisticRun(optimistic, realRun),
  );
  if (!matched) return false;
  const optCmd = optimisticCommandIdOf(optimistic);
  if (optCmd) rememberRunSendKey(matched.id, optCmd);
  return true;
}

function isRecentCachedRun(run: Run, requestedAt: number): boolean {
  const localWriteMs = liveRunWrites.get(run.id);
  if (localWriteMs !== undefined && localWriteMs >= requestedAt) {
    return true;
  }
  const createdMs = Date.parse(run.createdAt || "");
  return Number.isFinite(createdMs) && createdMs >= requestedAt - 15_000;
}

/**
 * Reconciles an incoming tail `ChatView` snapshot against the existing live
 * cache when a fetch was initiated before a live or optimistic write landed.
 */
export function reconcileChatViewTailPage(
  existing: InfiniteData<ChatView> | undefined,
  incoming: ChatView,
  requestedAt: number,
): ChatView {
  if (incoming.nextAfter || !existing?.pages?.length) return incoming;
  const prevTail = existing.pages[0];
  if (!prevTail || prevTail.nextAfter) return incoming;
  const lastLiveWrite = liveChatWrites.get(incoming.chat.id) ?? 0;
  const hasOptimistic = prevTail.runs.some((r) => isOptimisticRunId(r.id));
  if (!hasOptimistic && lastLiveWrite < requestedAt) return incoming;

  const incomingRunIds = new Set(incoming.runs.map((r) => r.id));
  const incomingCommandIds = new Set(
    incoming.runs.map((r) => r.commandId).filter(Boolean),
  );
  const incomingEntryRunIds = new Set(incoming.entries.map((e) => e.runId));
  const incomingSessionIds = new Set(incoming.sessions.map((s) => s.id));

  let runs = incoming.runs;
  let entries = incoming.entries;
  let sessions = incoming.sessions;
  let changed = false;

  for (const cachedRun of prevTail.runs) {
    const optimistic = isOptimisticRunId(cachedRun.id);
    if (!optimistic && lastLiveWrite < requestedAt) continue;
    if (incomingRunIds.has(cachedRun.id)) continue;
    if (cachedRun.commandId && incomingCommandIds.has(cachedRun.commandId)) {
      continue;
    }
    if (optimistic && matchAndBindOptimisticRun(cachedRun, incoming.runs)) {
      continue;
    }
    if (!optimistic && !isRecentCachedRun(cachedRun, requestedAt)) {
      continue;
    }
    runs = insertRunBySequence(runs, cachedRun);
    if (!incomingEntryRunIds.has(cachedRun.id)) {
      const prevEntry = prevTail.entries.find((e) => e.runId === cachedRun.id);
      if (prevEntry) {
        entries = insertEntryBySequence(entries, prevEntry);
        incomingEntryRunIds.add(cachedRun.id);
      }
    }
    if (!incomingSessionIds.has(cachedRun.sessionId)) {
      const prevSession = prevTail.sessions.find(
        (s) => s.id === cachedRun.sessionId,
      );
      if (prevSession) {
        sessions = [...sessions, prevSession];
        incomingSessionIds.add(cachedRun.sessionId);
      }
    }
    changed = true;
  }

  return changed ? { ...incoming, runs, entries, sessions } : incoming;
}

/**
 * Reconciles an incoming tail `SessionRuns` snapshot against cached optimistic
 * or recently written live runs that arrived after the fetch began.
 */
export function reconcileSessionRunsTailPage(
  sessionId: string,
  existing: InfiniteData<SessionRuns> | undefined,
  incoming: SessionRuns,
  requestedAt: number,
): SessionRuns {
  if (incoming.nextAfter || !existing?.pages?.length) return incoming;
  const prevTail = existing.pages[0];
  if (!prevTail || prevTail.nextAfter) return incoming;
  const lastLiveWrite = liveSessionWrites.get(sessionId) ?? 0;
  const hasOptimistic = prevTail.runs.some((r) => isOptimisticRunId(r.id));
  if (!hasOptimistic && lastLiveWrite < requestedAt) return incoming;

  const incomingRunIds = new Set(incoming.runs.map((r) => r.id));
  const incomingCommandIds = new Set(
    incoming.runs.map((r) => r.commandId).filter(Boolean),
  );
  let runs = incoming.runs;
  let changed = false;

  for (const cachedRun of prevTail.runs) {
    const optimistic = isOptimisticRunId(cachedRun.id);
    if (!optimistic && lastLiveWrite < requestedAt) continue;
    if (incomingRunIds.has(cachedRun.id)) continue;
    if (cachedRun.commandId && incomingCommandIds.has(cachedRun.commandId)) {
      continue;
    }
    if (optimistic && matchAndBindOptimisticRun(cachedRun, incoming.runs)) {
      continue;
    }
    if (!optimistic && !isRecentCachedRun(cachedRun, requestedAt)) {
      continue;
    }
    runs = insertRunBySequence(runs, cachedRun);
    changed = true;
  }

  return changed ? { ...incoming, runs } : incoming;
}

/**
 * Reconciles an incoming tail `AgentTopicsView` snapshot against cached
 * optimistic or recently written live topic/chat runs that arrived after the
 * fetch began.
 */
export function reconcileAgentTopicsTailPage(
  agentId: string,
  existing: InfiniteData<AgentTopicsView> | undefined,
  incoming: AgentTopicsView,
  requestedAt: number,
): AgentTopicsView {
  if (incoming.nextAfter || !existing?.pages?.length) return incoming;
  const prevTail = existing.pages[0];
  if (!prevTail || prevTail.nextAfter) return incoming;
  const lastLiveWrite = liveAgentTopicsWrites.get(agentId) ?? 0;
  const hasOptimistic = prevTail.runs.some((r) => isOptimisticRunId(r.id));
  if (!hasOptimistic && lastLiveWrite < requestedAt) return incoming;

  const incomingRunIds = new Set(incoming.runs.map((r) => r.id));
  const incomingCommandIds = new Set(
    incoming.runs.map((r) => r.commandId).filter(Boolean),
  );
  const incomingEntryRunIds = new Set(incoming.entries.map((e) => e.runId));
  const incomingEntrySessionIds = new Set(
    incoming.entries.map((e) => e.sessionId),
  );
  const incomingSessionIds = new Set(incoming.sessions.map((s) => s.id));
  const incomingChatIds = new Set((incoming.chats ?? []).map((c) => c.id));

  let runs = incoming.runs;
  let entries = incoming.entries;
  let sessions = incoming.sessions;
  let chats = incoming.chats ?? [];
  let changed = false;

  for (const cachedRun of prevTail.runs) {
    const optimistic = isOptimisticRunId(cachedRun.id);
    if (!optimistic && lastLiveWrite < requestedAt) continue;
    if (incomingRunIds.has(cachedRun.id)) continue;
    if (cachedRun.commandId && incomingCommandIds.has(cachedRun.commandId)) {
      continue;
    }
    if (optimistic && matchAndBindOptimisticRun(cachedRun, incoming.runs)) {
      continue;
    }
    if (!optimistic && !isRecentCachedRun(cachedRun, requestedAt)) {
      continue;
    }
    runs = insertRunBySequence(runs, cachedRun);
    if (
      !incomingEntryRunIds.has(cachedRun.id) &&
      !incomingEntrySessionIds.has(cachedRun.sessionId)
    ) {
      const prevEntry = prevTail.entries.find((e) => e.runId === cachedRun.id);
      if (prevEntry) {
        entries = insertEntryBySequence(entries, prevEntry);
        incomingEntryRunIds.add(cachedRun.id);
        incomingEntrySessionIds.add(prevEntry.sessionId);
      }
    }
    if (!incomingSessionIds.has(cachedRun.sessionId)) {
      const prevSession = prevTail.sessions.find(
        (s) => s.id === cachedRun.sessionId,
      );
      if (prevSession) {
        sessions = [...sessions, prevSession];
        incomingSessionIds.add(cachedRun.sessionId);
      }
    }
    if (cachedRun.chatId && !incomingChatIds.has(cachedRun.chatId)) {
      const prevChat = (prevTail.chats ?? []).find(
        (c) => c.id === cachedRun.chatId,
      );
      if (prevChat) {
        chats = [...chats, prevChat];
        incomingChatIds.add(cachedRun.chatId);
      }
    }
    changed = true;
  }

  return changed ? { ...incoming, runs, entries, sessions, chats } : incoming;
}

const STEER_TARGET_STATUSES = new Set([
  "starting",
  "running",
  "waiting_user",
]);

function isSteerClaimedOnRun(
  target: Run | undefined,
  steerRun: Pick<Run, "id" | "input">,
  optimistic: boolean,
): boolean {
  if (!target?.items?.length) return false;
  return target.items.some(
    (item) =>
      item.kind === "user" &&
      (item.id === steerRun.id ||
        (optimistic &&
          Boolean(steerRun.input) &&
          item.message?.input === steerRun.input)),
  );
}

/**
 * Reconciles an incoming `Overview` snapshot against cached optimistic steers
 * and recently written live runs that arrived after the fetch began, so an
 * in-flight `/api/overview` refetch cannot wipe newly sent turns or steers.
 */
export function reconcileOverviewSnapshot(
  existing: Overview | undefined,
  incoming: Overview,
  requestedAt: number,
): Overview {
  if (!existing?.runs?.length) return incoming;
  const hasCandidate = existing.runs.some(
    (r) =>
      isOptimisticRunId(r.id) || (liveRunWrites.get(r.id) ?? 0) >= requestedAt,
  );
  if (!hasCandidate) return incoming;

  const incomingIndexById = new Map<string, number>();
  for (let i = 0; i < incoming.runs.length; i++) {
    incomingIndexById.set(incoming.runs[i].id, i);
  }
  const incomingCommandIds = new Set(
    incoming.runs.map((r) => r.commandId).filter(Boolean),
  );

  let runs = incoming.runs;
  let changed = false;

  for (const cachedRun of existing.runs) {
    const optimistic = isOptimisticRunId(cachedRun.id);
    const localWriteMs = liveRunWrites.get(cachedRun.id);
    if (!optimistic) {
      if (localWriteMs === undefined || localWriteMs < requestedAt) continue;
      if (!isLiveOverviewRun(cachedRun)) continue;
    }

    const existingIdx = incomingIndexById.get(cachedRun.id);
    if (existingIdx !== undefined) {
      // Preserve an optimistic queued-to-steer promotion or fresher streamed
      // progress if the incoming overview snapshot predates the local write.
      const incomingRun = runs[existingIdx];
      let nextRun = mergeRunSnapshot(incomingRun, cachedRun);
      if (
        cachedRun.steerRunId &&
        !nextRun.steerRunId &&
        nextRun.status === "queued"
      ) {
        const targetIdx = incomingIndexById.get(cachedRun.steerRunId);
        const target = targetIdx !== undefined ? runs[targetIdx] : undefined;
        if (
          target &&
          STEER_TARGET_STATUSES.has(target.status) &&
          !isSteerClaimedOnRun(target, cachedRun, false)
        ) {
          nextRun = { ...nextRun, steerRunId: cachedRun.steerRunId };
        }
      }
      if (nextRun !== incomingRun) {
        if (runs === incoming.runs) runs = incoming.runs.slice();
        runs[existingIdx] = nextRun;
        changed = true;
      }
      continue;
    }

    if (cachedRun.commandId && incomingCommandIds.has(cachedRun.commandId)) {
      continue;
    }
    if (optimistic && matchAndBindOptimisticRun(cachedRun, incoming.runs)) {
      continue;
    }
    if (cachedRun.steerRunId) {
      const targetIdx = incomingIndexById.get(cachedRun.steerRunId);
      const target = targetIdx !== undefined ? runs[targetIdx] : undefined;
      if (!target || !STEER_TARGET_STATUSES.has(target.status)) continue;
      if (isSteerClaimedOnRun(target, cachedRun, optimistic)) continue;
    }
    if (runs === incoming.runs) runs = incoming.runs.slice();
    runs.push(cachedRun);
    changed = true;
  }

  return changed ? { ...incoming, runs } : incoming;
}

/**
 * Merges Topic root, paginated history runs, and live overview runs without
 * producing duplicate entries when a real server run arrives before optimistic
 * cleanup or when a remote receipt's estimated sequence updates to the server's
 * canonical sequence.
 */
export function mergeTopicRuns(
  sessionId: string,
  root: Run | undefined,
  history: readonly Run[],
  activeRuns: readonly Run[],
): Run[] {
  const byId = new Map<string, Run>();
  const upsert = (run: Run) => {
    const existing = byId.get(run.id);
    if (existing) {
      const merged = mergeRunSnapshot(run, existing);
      // Prefer the canonical non-zero/higher sequence when the same run ID is
      // observed with both a temporary receipt estimate and a server sequence.
      const sequence =
        run.sequence > 0 && (existing.sequence <= 0 || run.sequence !== existing.sequence)
          ? Math.max(run.sequence, existing.sequence)
          : merged.sequence;
      byId.set(
        run.id,
        sequence === merged.sequence ? merged : { ...merged, sequence },
      );
      return;
    }
    // Replace any superseded/different run sharing the exact same sequence slot
    // (e.g. a replacement run arriving before root metadata refreshes), while
    // never colliding an optimistic run against an unrelated real run.
    if (!isOptimisticRunId(run.id) && run.sequence > 0) {
      for (const [otherId, other] of byId) {
        if (
          !isOptimisticRunId(otherId) &&
          other.sequence === run.sequence &&
          otherId !== run.id
        ) {
          byId.delete(otherId);
        }
      }
    }
    byId.set(run.id, run);
  };

  if (root && !root.superseded) {
    upsert(root);
  }
  for (const run of history) {
    upsert(run);
  }
  for (const run of activeRuns) {
    if (
      run.sessionId === sessionId &&
      (isActiveRunStatus(run.status) ||
        run.status === "paused" ||
        (run.status === "queued" && run.id === root?.id))
    ) {
      upsert(run);
    }
  }

  const values = [...byId.values()];
  const confirmed = values.filter((r) => !isOptimisticRunId(r.id));
  const deduped =
    confirmed.length === values.length
      ? values
      : values.filter(
          (candidate) =>
            !isOptimisticRunId(candidate.id) ||
            !confirmed.some((real) => matchesOptimisticRun(candidate, real)),
        );
  return deduped.sort((a, b) => a.sequence - b.sequence);
}

function stripMatchingOptimisticEntries(
  entries: readonly TimelineEntry[],
  runs: readonly Run[],
  realRun: Run,
): { entries: TimelineEntry[]; runs: Run[] } {
  if (isOptimisticRunId(realRun.id)) {
    return { entries: entries as TimelineEntry[], runs: runs as Run[] };
  }
  const removed = new Set<string>();
  for (const item of runs) {
    if (matchesOptimisticRun(item, realRun)) {
      removed.add(item.id);
      const optCmd = optimisticCommandIdOf(item);
      if (optCmd) rememberRunSendKey(realRun.id, optCmd);
    }
  }
  if (removed.size === 0) {
    return { entries: entries as TimelineEntry[], runs: runs as Run[] };
  }
  return {
    entries: entries.filter((entry) => !removed.has(entry.runId)),
    runs: runs.filter((item) => !removed.has(item.id)),
  };
}

export function stripMatchingOptimisticRuns(
  runs: readonly Run[],
  realRun: Run,
): Run[] {
  if (isOptimisticRunId(realRun.id)) return runs as Run[];
  let hasMatch = false;
  for (const item of runs) {
    if (matchesOptimisticRun(item, realRun)) {
      hasMatch = true;
      const optCmd = optimisticCommandIdOf(item);
      if (optCmd) rememberRunSendKey(realRun.id, optCmd);
    }
  }
  if (!hasMatch) return runs as Run[];
  return runs.filter((item) => !matchesOptimisticRun(item, realRun));
}

export function removeOptimisticRunFromCaches(
  queryClient: QueryClient,
  target: { runId: string; chatId: string; sessionId: string },
): void {
  const { runId, chatId, sessionId } = target;
  if (!isOptimisticRunId(runId)) return;
  patchQueriesPreservingInvalidation<Overview>(
    queryClient,
    ["overview"],
    (old) => {
      if (!old?.runs?.some((r) => r.id === runId)) return undefined;
      return {
        ...old,
        runs: old.runs.filter((r) => r.id !== runId),
      };
    },
  );
  if (chatId) {
    patchQueriesPreservingInvalidation<InfiniteData<ChatView>>(
      queryClient,
      ["chat", chatId],
      (old) => {
        if (!old?.pages?.length) return undefined;
        let changed = false;
        const pages = old.pages.map((page) => {
          const hasRun =
            Array.isArray(page.runs) && page.runs.some((r) => r.id === runId);
          const hasEntry =
            Array.isArray(page.entries) &&
            page.entries.some((e) => e.runId === runId);
          if (!hasRun && !hasEntry) return page;
          changed = true;
          return {
            ...page,
            runs: hasRun ? page.runs.filter((r) => r.id !== runId) : page.runs,
            entries: hasEntry
              ? page.entries.filter((e) => e.runId !== runId)
              : page.entries,
          };
        });
        return changed ? { ...old, pages } : undefined;
      },
    );
  }
  if (sessionId) {
    patchQueriesPreservingInvalidation<InfiniteData<SessionRuns>>(
      queryClient,
      ["session", sessionId, "runs"],
      (old) => {
        if (!old?.pages?.length) return undefined;
        let changed = false;
        const pages = old.pages.map((page) => {
          if (!Array.isArray(page.runs) || !page.runs.some((r) => r.id === runId))
            return page;
          changed = true;
          return {
            ...page,
            runs: page.runs.filter((r) => r.id !== runId),
          };
        });
        return changed ? { ...old, pages } : undefined;
      },
    );
  }
}

export function seedOptimisticRunInCaches(
  queryClient: QueryClient,
  run: Run,
  sourceSession?: Session,
): void {
  const nowMs = Date.now();
  markLiveRunWrite(run.id, nowMs);
  if (run.chatId) markLiveChatWrite(run.chatId, nowMs);
  if (run.sessionId) markLiveSessionWrite(run.sessionId, nowMs);
  if (run.operation === "main") {
    if (run.chatId) {
      patchQueriesPreservingInvalidation<InfiniteData<ChatView>>(
        queryClient,
        ["chat", run.chatId],
        (old) => appendRunToChatHistory(old, run, sourceSession),
      );
    }
    if (run.sessionId) {
      patchQueriesPreservingInvalidation<InfiniteData<SessionRuns>>(
        queryClient,
        ["session", run.sessionId, "runs"],
        (old) => appendRunToSessionRuns(old, run),
      );
    }
  } else if (run.operation === "reply" && run.sessionId) {
    patchQueriesPreservingInvalidation<InfiniteData<SessionRuns>>(
      queryClient,
      ["session", run.sessionId, "runs"],
      (old) => appendRunToSessionRuns(old, run),
    );
  }
}

export function seedOptimisticSteerInCaches(
  queryClient: QueryClient,
  run: Run,
): void {
  const nowMs = Date.now();
  markLiveRunWrite(run.id, nowMs);
  if (run.chatId) markLiveChatWrite(run.chatId, nowMs);
  if (run.sessionId) markLiveSessionWrite(run.sessionId, nowMs);
  patchQueriesPreservingInvalidation<Overview>(
    queryClient,
    ["overview"],
    (old) => {
      if (!old) return undefined;
      if (old.runs.some((item) => item.id === run.id)) return undefined;
      return {
        ...old,
        runs: [...old.runs, run],
      };
    },
  );
}

// Only the steer target is speculative. A failed request must leave newer
// messages, approvals and server-confirmed queue transitions intact.
export function promoteQueuedSteer(
  queryClient: QueryClient,
  run: Run,
  targetId: string,
) {
  function replaceTarget(expected: string | undefined, next: string | undefined) {
    return patchCachedOverview(queryClient, (old) => {
      const index = old.runs.findIndex((item) => item.id === run.id);
      const current = old.runs[index];
      if (
        current?.status !== "queued" ||
        current.steerRunId !== expected ||
        current.delivery !== run.delivery
      ) {
        return;
      }
      const runs = old.runs.slice();
      runs[index] = { ...current, steerRunId: next };
      markLiveRunWrite(run.id);
      return { ...old, runs };
    });
  }
  if (!replaceTarget(run.steerRunId, targetId)) return;
  return () => replaceTarget(targetId, run.steerRunId);
}

export const ACTIVE_STATUSES = new Set([
  "starting",
  "running",
  "waiting_user",
  "cancelling",
  "unknown",
]);

const SKIPPED_TIMELINE_STATUSES = new Set([
  "steering",
  "steered",
  "cancelled",
]);

function isActiveRunStatus(status: string): boolean {
  return ACTIVE_STATUSES.has(status);
}

export function isLiveOverviewRun(
  run: Pick<Run, "status" | "steerRunId">,
): boolean {
  return (
    isActiveRunStatus(run.status) ||
    run.status === "queued" ||
    run.status === "paused" ||
    (run.status === "steering" && Boolean(run.steerRunId))
  );
}

/**
 * Ensures a fast-steered message whose status already reached `"steered"` is
 * present on its target active run's inline items even if the active run's own
 * updated snapshot has not landed yet.
 */
export function ensureSteeredUserItem(target: Run, steerRun: Run): Run {
  if (!steerRun.steerRunId || target.id !== steerRun.steerRunId) return target;
  const items = Array.isArray(target.items) ? target.items : [];
  if (items.some((item) => item.kind === "user" && item.id === steerRun.id)) {
    return target;
  }
  return {
    ...target,
    items: [
      ...items,
      {
        id: steerRun.id,
        kind: "user",
        title: "",
        status: steerRun.error ? "unknown" : "completed",
        text: steerRun.input,
        message: {
          id: steerRun.id,
          input: steerRun.input,
          attachments: steerRun.attachments ?? [],
          references: steerRun.references,
          quote: steerRun.quote,
          createdAt: steerRun.createdAt,
        },
      },
    ],
  };
}

/**
 * Patches the target active run inside an infinite history cache so a
 * `"steered"` run's inline user item is immediately visible if the active run's
 * own snapshot has not landed yet.
 */
export function patchSteeredTargetInHistory<Page extends { runs: Run[] }>(
  history: InfiniteData<Page> | undefined,
  steerRun: Run,
): InfiniteData<Page> | undefined {
  if (!history?.pages?.length || !steerRun.steerRunId) return undefined;
  let changed = false;
  const pages = history.pages.map((page) => {
    const idx = page.runs.findIndex((item) => item.id === steerRun.steerRunId);
    if (idx < 0) return page;
    const patched = ensureSteeredUserItem(page.runs[idx], steerRun);
    if (patched === page.runs[idx]) return page;
    changed = true;
    const runs = page.runs.slice();
    runs[idx] = patched;
    return { ...page, runs };
  });
  return changed ? { ...history, pages } : undefined;
}

export function seedRunTitle(
  run: Pick<Run, "input" | "quote" | "attachments" | "references">,
): string {
  const firstLine = run.input
    ?.split(/\r?\n/)
    .map((line) => line.trim())
    .find((line) => line.length > 0);
  if (firstLine) return firstLine.slice(0, 120);
  const quoteLine = run.quote?.text
    ?.split(/\r?\n/)
    .map((line) => line.trim())
    .find((line) => line.length > 0);
  if (quoteLine) return quoteLine.slice(0, 120);
  return run.attachments?.[0]?.name || run.references?.[0]?.name || "";
}

export function buildSeedSession({
  run,
  kind,
  scope,
  projectId,
  workingCopyId,
  workingCopyName,
  handoffFrom,
  conversation,
}: {
  run: Run;
  kind: "topic" | "main";
  scope?: Scope;
  projectId?: string;
  workingCopyId?: string;
  workingCopyName?: string;
  handoffFrom?: SessionHandoff;
  conversation?: Conversation;
}): Session {
  const effectiveWorkingCopyId = workingCopyId ?? conversation?.workingCopyId;
  const effectiveWorkingCopyName =
    workingCopyName ?? conversation?.workingCopyName;
  return {
    id: run.sessionId,
    chatId: run.chatId,
    agentId: run.agentId,
    kind,
    nativeId: "",
    selection: run.selection,
    roots: scope?.roots ?? [],
    primaryRootId: scope?.primaryRootId ?? scope?.roots?.[0]?.id ?? "",
    ...(projectId ? { projectId } : {}),
    ...(effectiveWorkingCopyId
      ? { workingCopyId: effectiveWorkingCopyId }
      : {}),
    ...(effectiveWorkingCopyName
      ? { workingCopyName: effectiveWorkingCopyName }
      : {}),
    ...(conversation?.source ? { source: conversation.source } : {}),
    ...(conversation?.automationId
      ? { automationId: conversation.automationId }
      : {}),
    ...(conversation?.taskId ? { taskId: conversation.taskId } : {}),
    ...(conversation?.delegationSender
      ? { delegationSender: conversation.delegationSender }
      : {}),
    ...(conversation?.channel ? { channel: conversation.channel } : {}),
    ...(handoffFrom ? { handoffFrom } : {}),
    createdAt: conversation?.createdAt || run.createdAt,
  };
}

function mergeSessionSeed(existing: Session, seed?: Session): Session {
  if (!seed) return existing;
  const needsHandoff = !existing.handoffFrom && Boolean(seed.handoffFrom);
  const needsWorkingCopy =
    !existing.workingCopyId && Boolean(seed.workingCopyId);
  const needsWorkingCopyName =
    !existing.workingCopyName && Boolean(seed.workingCopyName);
  const needsRoots =
    (!existing.roots || existing.roots.length === 0) &&
    Boolean(seed.roots?.length);
  if (
    !needsHandoff &&
    !needsWorkingCopy &&
    !needsWorkingCopyName &&
    !needsRoots
  ) {
    return existing;
  }
  return {
    ...existing,
    ...(needsHandoff ? { handoffFrom: seed.handoffFrom } : {}),
    ...(needsWorkingCopy ? { workingCopyId: seed.workingCopyId } : {}),
    ...(needsWorkingCopyName
      ? { workingCopyName: seed.workingCopyName }
      : {}),
    ...(needsRoots
      ? { roots: seed.roots, primaryRootId: seed.primaryRootId }
      : {}),
  };
}

function upsertSessionInPages<Page extends { sessions: Session[] }>(
  pages: readonly Page[],
  seed: Session | undefined,
): { pages: Page[]; changed: boolean } {
  if (!seed) return { pages: pages as Page[], changed: false };
  let found = false;
  let changed = false;
  const nextPages = pages.map((page) => {
    if (!Array.isArray(page.sessions)) return page;
    const index = page.sessions.findIndex((item) => item.id === seed.id);
    if (index < 0) return page;
    found = true;
    const merged = mergeSessionSeed(page.sessions[index], seed);
    if (merged === page.sessions[index]) return page;
    changed = true;
    const sessions = page.sessions.slice();
    sessions[index] = merged;
    return { ...page, sessions };
  });
  if (found) return { pages: nextPages, changed };
  const page0 = nextPages[0];
  if (!page0 || !Array.isArray(page0.sessions)) {
    return { pages: nextPages, changed: false };
  }
  const updated = nextPages.slice();
  updated[0] = { ...page0, sessions: [...page0.sessions, seed] };
  return { pages: updated, changed: true };
}

function insertEntryBySequence(
  entries: readonly TimelineEntry[],
  entry: TimelineEntry,
): TimelineEntry[] {
  if (
    entries.length === 0 ||
    entry.sequence >= entries[entries.length - 1].sequence
  ) {
    return [...entries, entry];
  }
  const out = entries.slice();
  let insertAt = out.length;
  while (insertAt > 0 && out[insertAt - 1].sequence > entry.sequence) {
    insertAt -= 1;
  }
  out.splice(insertAt, 0, entry);
  return out;
}

function insertRunBySequence(runs: readonly Run[], run: Run): Run[] {
  const existing = runs.findIndex((item) => item.id === run.id);
  if (existing >= 0) {
    const merged = mergeRunSnapshot(run, runs[existing]);
    if (merged === runs[existing]) return runs as Run[];
    const next = runs.slice();
    next[existing] = merged;
    if (merged.sequence !== runs[existing].sequence) {
      next.sort((a, b) => a.sequence - b.sequence);
    }
    return next;
  }
  if (runs.length === 0 || run.sequence >= runs[runs.length - 1].sequence) {
    return [...runs, run];
  }
  const out = runs.slice();
  let insertAt = out.length;
  while (insertAt > 0 && out[insertAt - 1].sequence > run.sequence) {
    insertAt -= 1;
  }
  out.splice(insertAt, 0, run);
  return out;
}

function canAppendTimelineRun(run: Run): boolean {
  if (!run.id || !run.sessionId || !run.chatId) return false;
  if (run.superseded || run.comparisonId || run.localDelegation) return false;
  if (SKIPPED_TIMELINE_STATUSES.has(run.status)) return false;
  return true;
}

function resolveChatTimelineKind(
  run: Run,
  pages: readonly { sessions?: Session[] }[],
  session?: Session,
): "topic" | "main" | undefined {
  if (run.operation === "topic") return "topic";
  if (run.operation === "main") {
    return run.status === "queued" ? undefined : "main";
  }
  if (run.operation === "reply") return undefined;
  // When operation is omitted on legacy/minimal run snapshots, infer from session kind.
  const known =
    session ??
    pages
      .flatMap((page) => (Array.isArray(page.sessions) ? page.sessions : []))
      .find((s) => s.id === run.sessionId);
  if (!known) return undefined;
  if (known.kind === "topic") return "topic";
  if (known.kind === "main" && run.status !== "queued") return "main";
  return undefined;
}

/**
 * Synchronously inserts a newly created Topic (or non-queued Main) run into a
 * live-tail `ChatView` cache so the card renders in the same commit as composer
 * clearing rather than waiting for a second `/api/chats/{id}` round-trip.
 */
export function appendRunToChatHistory(
  history: InfiniteData<ChatView> | undefined,
  run: Run,
  session?: Session,
): InfiniteData<ChatView> | undefined {
  if (!history?.pages?.length) return undefined;
  const page0 = history.pages[0];
  if (
    !page0 ||
    page0.nextAfter ||
    !Array.isArray(page0.entries) ||
    !Array.isArray(page0.runs) ||
    !Array.isArray(page0.sessions)
  ) {
    return undefined;
  }
  if (!canAppendTimelineRun(run)) return undefined;

  const kind = resolveChatTimelineKind(run, history.pages, session);
  if (!kind) return undefined;

  const hasRunEntry = history.pages.some(
    (page) =>
      Array.isArray(page.entries) &&
      page.entries.some((entry) => entry.runId === run.id),
  );
  if (hasRunEntry) {
    const enriched = upsertSessionInPages(history.pages, session);
    return enriched.changed ? { ...history, pages: enriched.pages } : undefined;
  }
  if (
    kind === "topic" &&
    history.pages.some(
      (page) =>
        Array.isArray(page.entries) &&
        page.entries.some((entry) => entry.sessionId === run.sessionId),
    )
  ) {
    return undefined;
  }

  const existingSession = history.pages
    .flatMap((page) => (Array.isArray(page.sessions) ? page.sessions : []))
    .find((s) => s.id === run.sessionId);
  if (!existingSession && !session) return undefined;

  const sessionUpdate = upsertSessionInPages(history.pages, session);
  const nextPages = sessionUpdate.pages.slice();
  const nextPage0 = nextPages[0];
  const entry: TimelineEntry = {
    sessionId: run.sessionId,
    runId: run.id,
    kind,
    sequence: run.sequence,
    replyCount: 0,
  };
  const cleaned = stripMatchingOptimisticEntries(
    nextPage0.entries,
    nextPage0.runs,
    run,
  );
  nextPages[0] = {
    ...nextPage0,
    entries: insertEntryBySequence(cleaned.entries, entry),
    runs: insertRunBySequence(cleaned.runs, run),
  };
  return { ...history, pages: nextPages };
}

/**
 * Synchronously inserts a newly created Topic (or first Main run of a new Chat)
 * into a live-tail `AgentTopicsView` cache.
 */
export function appendRunToAgentTopicsHistory(
  history: InfiniteData<AgentTopicsView> | undefined,
  run: Run,
  session?: Session,
  chat?: Chat,
): InfiniteData<AgentTopicsView> | undefined {
  if (!history?.pages?.length) return undefined;
  const page0 = history.pages[0];
  if (
    !page0 ||
    page0.nextAfter ||
    !Array.isArray(page0.entries) ||
    !Array.isArray(page0.runs) ||
    !Array.isArray(page0.sessions)
  ) {
    return undefined;
  }
  if (!canAppendTimelineRun(run)) return undefined;

  const kind = resolveChatTimelineKind(run, history.pages, session);
  if (!kind) return undefined;

  const hasEntry = history.pages.some(
    (page) =>
      Array.isArray(page.entries) &&
      page.entries.some(
        (entry) => entry.runId === run.id || entry.sessionId === run.sessionId,
      ),
  );
  if (hasEntry) {
    const enriched = upsertSessionInPages(history.pages, session);
    return enriched.changed ? { ...history, pages: enriched.pages } : undefined;
  }

  const existingSession = history.pages
    .flatMap((page) => (Array.isArray(page.sessions) ? page.sessions : []))
    .find((s) => s.id === run.sessionId);
  if (!existingSession && !session) return undefined;

  const sessionUpdate = upsertSessionInPages(history.pages, session);
  const nextPages = sessionUpdate.pages.slice();
  const nextPage0 = nextPages[0];
  const hasChat =
    !chat ||
    history.pages.some(
      (page) =>
        Array.isArray(page.chats) &&
        page.chats.some((item) => item.id === chat.id),
    );
  const entry: TimelineEntry = {
    sessionId: run.sessionId,
    runId: run.id,
    kind,
    sequence: run.sequence,
    replyCount: 0,
  };
  nextPages[0] = {
    ...nextPage0,
    ...(chat && !hasChat && Array.isArray(nextPage0.chats)
      ? { chats: [...nextPage0.chats, chat] }
      : {}),
    entries: insertEntryBySequence(nextPage0.entries, entry),
    runs: insertRunBySequence(nextPage0.runs, run),
  };
  return { ...history, pages: nextPages };
}

/**
 * Synchronously inserts a newly created run into a live-tail `SessionRuns` cache.
 */
export function appendRunToSessionRuns(
  history: InfiniteData<SessionRuns> | undefined,
  run: Run,
): InfiniteData<SessionRuns> | undefined {
  if (!history?.pages?.length) return undefined;
  const page0 = history.pages[0];
  if (!page0 || page0.nextAfter || !Array.isArray(page0.runs)) {
    return undefined;
  }
  if (!run.id || run.superseded || SKIPPED_TIMELINE_STATUSES.has(run.status)) {
    return undefined;
  }
  const hasExistingRuns = history.pages.some(
    (page) => Array.isArray(page.runs) && page.runs.length > 0,
  );
  if (run.status === "queued" && (run.operation !== "topic" || hasExistingRuns)) {
    return undefined;
  }
  if (
    history.pages.some(
      (page) =>
        Array.isArray(page.runs) && page.runs.some((item) => item.id === run.id),
    )
  ) {
    return undefined;
  }
  const nextPages = history.pages.slice();
  nextPages[0] = {
    ...page0,
    runs: insertRunBySequence(stripMatchingOptimisticRuns(page0.runs, run), run),
  };
  return { ...history, pages: nextPages };
}

function patchQueriesPreservingInvalidation<T>(
  queryClient: QueryClient,
  queryKey: readonly unknown[],
  updater: (old: T | undefined) => T | undefined,
) {
  for (const query of queryClient.getQueryCache().findAll({ queryKey })) {
    const prev = query.state.data as T | undefined;
    const next = updater(prev);
    if (next === undefined || next === prev) continue;
    const wasInvalidated = query.state.isInvalidated;
    const updatedAt = query.state.dataUpdatedAt;
    queryClient.setQueryData<T>(
      query.queryKey,
      next,
      updatedAt > 0 ? { updatedAt } : undefined,
    );
    if (wasInvalidated) {
      query.setState({ isInvalidated: true });
    }
  }
}

export interface SeedSentRunOptions {
  run: Run;
  agentId: string;
  scope?: Scope;
  projectId?: string;
  workingCopyId?: string;
  workingCopyName?: string;
  sourceSession?: Session;
  handoffFromSessionId?: string;
  isNewChat?: boolean;
  initialTopicPageSize?: number;
}

/**
 * Seeds the canonical server-returned Run from `POST /api/messages` into active
 * Chat, AgentTopics, Overview, and Topic session caches so the UI reflects the
 * created topic/message in the exact same commit that clears the Composer.
 */
export function seedSentRunInCaches(
  queryClient: QueryClient,
  options: SeedSentRunOptions,
): void {
  const {
    run: sent,
    agentId,
    scope,
    projectId,
    sourceSession,
    handoffFromSessionId,
    isNewChat = false,
    initialTopicPageSize = 12,
  } = options;
  if (!sent.id || !sent.chatId || !sent.sessionId) return;
  const isTopic = sent.operation === "topic";
  const isMain = sent.operation === "main";
  const isReply = sent.operation === "reply";
  if (sent.commandId) rememberRunSendKey(sent.id, sent.commandId);
  // A reply can reach the visible timeline before the send response. A
  // standalone Topic or the Agent's topic list need not have a Chat tab.
  const cachedRun = (key: readonly unknown[]) =>
    queryClient
      .getQueryData<InfiniteData<{ runs: Run[] }>>(key)
      ?.pages[0]?.runs.find((item) => item.id === sent.id);
  const overviewCachedRun = queryClient
    .getQueryData<Overview>(["overview"])
    ?.runs.find((item) => item.id === sent.id);
  let run = mergeRunSnapshot(sent, overviewCachedRun);
  run = mergeRunSnapshot(run, cachedRun(["chat", sent.chatId]));
  if (isTopic) {
    run = mergeRunSnapshot(run, cachedRun(["agent-topics", agentId]));
  } else if (isReply || isMain) {
    run = mergeRunSnapshot(
      run,
      cachedRun(["session", sent.sessionId, "runs", initialTopicPageSize]),
    );
  }
  const nowMs = Date.now();
  markLiveRunWrite(run.id, nowMs);
  markLiveChatWrite(run.chatId, nowMs);
  markLiveSessionWrite(run.sessionId, nowMs);
  if (agentId) markLiveAgentTopicsWrite(agentId, nowMs);

  const effectiveWorkingCopyId =
    options.workingCopyId ??
    (handoffFromSessionId ? sourceSession?.workingCopyId : undefined);
  const effectiveWorkingCopyName =
    options.workingCopyName ??
    (handoffFromSessionId ? sourceSession?.workingCopyName : undefined);
  const handoffFrom: SessionHandoff | undefined =
    isTopic && handoffFromSessionId && sourceSession
      ? {
          sessionId: sourceSession.id,
          kind: sourceSession.kind,
          upToSequence: 0,
          turnCount: 0,
        }
      : undefined;

  const seedSession: Session | undefined = isTopic
    ? buildSeedSession({
        run,
        kind: "topic",
        scope,
        projectId,
        workingCopyId: effectiveWorkingCopyId,
        workingCopyName: effectiveWorkingCopyName,
        handoffFrom,
      })
    : isMain
      ? buildSeedSession({
          run,
          kind: "main",
          scope,
          projectId,
          workingCopyId: effectiveWorkingCopyId,
          workingCopyName: effectiveWorkingCopyName,
        })
      : undefined;

  const title = seedRunTitle(run);
  const seedChat: Chat = {
    id: run.chatId,
    agentId,
    title,
    source: "user",
    createdAt: run.createdAt,
    updatedAt: run.createdAt,
  };

  // 1. Update ["overview"] runs, conversations, and (for brand-new chats) chats.
  patchQueriesPreservingInvalidation<Overview>(
    queryClient,
    ["overview"],
    (old) => {
      if (!old) return undefined;
      let changed = false;
      const stripped = stripMatchingOptimisticRuns(old.runs, run);
      let runs = stripped;
      if (stripped !== old.runs) changed = true;
      const index = runs.findIndex((item) => item.id === run.id);
      const merged = index >= 0 ? mergeRunSnapshot(run, runs[index]) : run;
      if (isLiveOverviewRun(merged)) {
        if (index < 0 || merged !== runs[index]) {
          runs = runs.slice();
          runs[index < 0 ? runs.length : index] = merged;
          changed = true;
        }
      } else if (index >= 0) {
        runs = runs.filter((item) => item.id !== run.id);
        changed = true;
      }
      if (merged.status === "steered" && merged.steerRunId) {
        const targetIdx = runs.findIndex((item) => item.id === merged.steerRunId);
        if (targetIdx >= 0) {
          const patchedTarget = ensureSteeredUserItem(runs[targetIdx], merged);
          if (patchedTarget !== runs[targetIdx]) {
            runs = runs.slice();
            runs[targetIdx] = patchedTarget;
            changed = true;
          }
        }
      }
      let chats = old.chats;
      if (isNewChat && !chats.some((item) => item.id === run.chatId)) {
        chats = [seedChat, ...chats];
        changed = true;
      }
      let conversations = old.conversations;
      if (
        (isTopic || (isMain && isNewChat)) &&
        !conversations.some((item) => item.id === run.sessionId)
      ) {
        const createdConv: Conversation = {
          id: run.sessionId,
          chatId: run.chatId,
          agentId,
          kind: isTopic ? "topic" : "main",
          title,
          preview: "",
          createdAt: run.createdAt,
          messageAt: run.createdAt,
          unreadSequence: 0,
          ...(effectiveWorkingCopyId
            ? { workingCopyId: effectiveWorkingCopyId }
            : {}),
          ...(effectiveWorkingCopyName
            ? { workingCopyName: effectiveWorkingCopyName }
            : {}),
        };
        conversations = [...conversations, createdConv];
        changed = true;
      }
      if (!changed) return undefined;
      return { ...old, runs, chats, conversations };
    },
  );

  // 2. Patch existing ["chat", chatId] queries or seed an initial page for a new chat.
  const chatQueries = queryClient
    .getQueryCache()
    .findAll({ queryKey: ["chat", run.chatId] });
  if (chatQueries.length > 0) {
    patchQueriesPreservingInvalidation<InfiniteData<ChatView>>(
      queryClient,
      ["chat", run.chatId],
      (old) => appendRunToChatHistory(old, run, seedSession),
    );
  } else if (
    isNewChat &&
    seedSession &&
    canAppendTimelineRun(run) &&
    (isTopic || (isMain && run.status !== "queued"))
  ) {
    const entry: TimelineEntry = {
      sessionId: run.sessionId,
      runId: run.id,
      kind: isTopic ? "topic" : "main",
      sequence: run.sequence,
      replyCount: 0,
    };
    queryClient.setQueryData<InfiniteData<ChatView>>(["chat", run.chatId], {
      pages: [
        {
          chat: seedChat,
          sessions: [seedSession],
          entries: [entry],
          runs: [run],
          requests: [],
          cursor: 0,
          hasMore: false,
        },
      ],
      pageParams: [{ before: 0 }],
    });
    queryClient
      .getQueryCache()
      .find({ queryKey: ["chat", run.chatId], exact: true })
      ?.setState({ isInvalidated: true });
  }

  // 3. Patch ["agent-topics", agentId] for Topics or brand-new main chats.
  if (isTopic || (isMain && isNewChat)) {
    patchQueriesPreservingInvalidation<InfiniteData<AgentTopicsView>>(
      queryClient,
      ["agent-topics", agentId],
      (old) =>
        appendRunToAgentTopicsHistory(
          old,
          run,
          seedSession,
          isNewChat ? seedChat : undefined,
        ),
    );
  }

  // 4. Seed ["session", sessionId, "info"] & ["session", sessionId, "runs", ...]
  //    for new topics (instant /side or New Topic open) and topic replies.
  if (isTopic && seedSession) {
    const infoKey = ["session", run.sessionId, "info"] as const;
    const existingInfo = queryClient.getQueryData<SessionView>(infoKey);
    if (!existingInfo) {
      queryClient.setQueryData<SessionView>(infoKey, {
        session: seedSession,
        root: run,
      });
      queryClient
        .getQueryCache()
        .find({ queryKey: infoKey, exact: true })
        ?.setState({ isInvalidated: true });
    } else {
      const mergedSession = mergeSessionSeed(existingInfo.session, seedSession);
      if (mergedSession !== existingInfo.session) {
        patchQueriesPreservingInvalidation<SessionView>(
          queryClient,
          infoKey,
          (old) => (old ? { ...old, session: mergedSession } : undefined),
        );
      }
    }

    const runsKey = [
      "session",
      run.sessionId,
      "runs",
      initialTopicPageSize,
    ] as const;
    if (!queryClient.getQueryData<InfiniteData<SessionRuns>>(runsKey)) {
      queryClient.setQueryData<InfiniteData<SessionRuns>>(runsKey, {
        pages: [{ runs: [run], cursor: 0 }],
        pageParams: [{ before: 0 }],
      });
      queryClient
        .getQueryCache()
        .find({ queryKey: runsKey, exact: true })
        ?.setState({ isInvalidated: true });
    } else {
      patchQueriesPreservingInvalidation<InfiniteData<SessionRuns>>(
        queryClient,
        ["session", run.sessionId, "runs"],
        (old) => appendRunToSessionRuns(old, run),
      );
    }
  } else if (isReply || isMain) {
    patchQueriesPreservingInvalidation<InfiniteData<SessionRuns>>(
      queryClient,
      ["session", run.sessionId, "runs"],
      (old) => appendRunToSessionRuns(old, run),
    );
  }

  // 5. If a fast steer was already marked `"steered"` before the target active
  //    run's updated snapshot arrived, project its inline user item onto the
  //    cached active run in history so the bubble never vanishes in between.
  if (run.status === "steered" && run.steerRunId) {
    patchQueriesPreservingInvalidation<InfiniteData<ChatView>>(
      queryClient,
      ["chat", run.chatId],
      (old) => patchSteeredTargetInHistory(old, run),
    );
    patchQueriesPreservingInvalidation<InfiniteData<SessionRuns>>(
      queryClient,
      ["session", run.sessionId, "runs"],
      (old) => patchSteeredTargetInHistory(old, run),
    );
  }
}
