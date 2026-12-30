import type {
  Agent,
  Overview,
  Run,
  RunDependency,
  Scope,
} from "@/api/types.gen";

const ACTIVE_STATUSES = new Set([
  "starting",
  "running",
  "waiting_user",
  "cancelling",
  "unknown",
]);

const WAITABLE_STATUSES = new Set([
  "starting",
  "running",
  "waiting_user",
  "cancelling",
  "queued",
]);

const BLOCKED_STATUSES = new Set([
  "failed",
  "interrupted",
  "cancelled",
  "unknown",
  "paused",
]);

export type WaitRunSource = Pick<
  Run,
  | "id"
  | "sessionId"
  | "chatId"
  | "agentId"
  | "sequence"
  | "status"
  | "quiet"
  | "superseded"
  | "steerRunId"
  | "afterRunIds"
  | "waitingOn"
  | "scopePaths"
  | "input"
  | "quote"
  | "attachments"
  | "references"
>;

export type WaitRunOverview = Pick<
  Overview,
  "agents" | "chats" | "delegationSettings"
> & {
  conversations: Pick<
    Overview["conversations"][number],
    "id" | "kind" | "title"
  >[];
  runs: WaitRunSource[];
};

function sameStringList(
  a: readonly string[] | undefined,
  b: readonly string[] | undefined,
): boolean {
  if (a === b) return true;
  if (!a?.length && !b?.length) return true;
  if (!a || !b || a.length !== b.length) return false;
  for (let i = 0; i < a.length; i++) {
    if (a[i] !== b[i]) return false;
  }
  return true;
}

function sameIdOrNameList<T extends { id?: string; name?: string }>(
  a: readonly T[] | undefined,
  b: readonly T[] | undefined,
): boolean {
  if (a === b) return true;
  if (!a?.length && !b?.length) return true;
  if (!a || !b || a.length !== b.length) return false;
  for (let i = 0; i < a.length; i++) {
    if (a[i]?.id !== b[i]?.id || a[i]?.name !== b[i]?.name) return false;
  }
  return true;
}

function sameWaitingOn(
  a: readonly RunDependency[] | undefined,
  b: readonly RunDependency[] | undefined,
): boolean {
  if (a === b) return true;
  if (!a?.length && !b?.length) return true;
  if (!a || !b || a.length !== b.length) return false;
  for (let i = 0; i < a.length; i++) {
    if (
      a[i].runId !== b[i].runId ||
      a[i].status !== b[i].status ||
      a[i].blocked !== b[i].blocked
    ) {
      return false;
    }
  }
  return true;
}

function sameWaitRunSource(
  prev: WaitRunSource,
  run: Overview["runs"][number],
): boolean {
  return (
    prev.id === run.id &&
    prev.sessionId === run.sessionId &&
    prev.chatId === run.chatId &&
    prev.agentId === run.agentId &&
    prev.sequence === run.sequence &&
    prev.status === run.status &&
    prev.quiet === run.quiet &&
    prev.superseded === run.superseded &&
    prev.steerRunId === run.steerRunId &&
    prev.input === run.input &&
    (prev.quote === run.quote ||
      (prev.quote?.runId === run.quote?.runId &&
        prev.quote?.text === run.quote?.text)) &&
    sameStringList(prev.afterRunIds, run.afterRunIds) &&
    sameWaitingOn(prev.waitingOn, run.waitingOn) &&
    sameStringList(prev.scopePaths, run.scopePaths) &&
    sameIdOrNameList(prev.attachments, run.attachments) &&
    sameIdOrNameList(prev.references, run.references)
  );
}

const waitRunOverviewCache = new Map<
  string,
  {
    agents: Overview["agents"];
    chats: Overview["chats"];
    conversations: Overview["conversations"];
    delegationSettings: Overview["delegationSettings"];
    result: WaitRunOverview;
  }
>();

function sameWaitConversations(
  prev: readonly Pick<Overview["conversations"][number], "id" | "kind" | "title">[],
  next: Overview["conversations"],
): boolean {
  if (prev.length !== next.length) return false;
  for (let i = 0; i < prev.length; i++) {
    const a = prev[i];
    const b = next[i];
    if (a.id !== b.id || a.kind !== b.kind || a.title !== b.title) {
      return false;
    }
  }
  return true;
}

// Waiting only needs a run's identity and status. Dropping streamed items and
// sidebar previews keeps the selection stable while replies stream.
export function selectWaitRunOverview({
  deviceId,
  agents,
  chats,
  conversations,
  delegationSettings,
  runs,
}: Overview): WaitRunOverview {
  const cacheKey = deviceId ?? "";
  const cached = waitRunOverviewCache.get(cacheKey);
  const conversationsUnchanged = Boolean(
    cached &&
      (cached.conversations === conversations ||
        sameWaitConversations(cached.result.conversations, conversations)),
  );
  if (
    cached &&
    cached.agents === agents &&
    cached.chats === chats &&
    conversationsUnchanged &&
    cached.delegationSettings === delegationSettings &&
    cached.result.runs.length === runs.length &&
    runs.every((run, index) => sameWaitRunSource(cached.result.runs[index], run))
  ) {
    cached.conversations = conversations;
    return cached.result;
  }
  const result: WaitRunOverview = {
    agents,
    chats,
    delegationSettings,
    conversations: conversationsUnchanged
      ? cached!.result.conversations
      : conversations.map(({ id, kind, title }) => ({
          id,
          kind,
          title,
        })),
    runs: runs.map((run) => ({
      id: run.id,
      sessionId: run.sessionId,
      chatId: run.chatId,
      agentId: run.agentId,
      sequence: run.sequence,
      status: run.status,
      quiet: run.quiet,
      superseded: run.superseded,
      steerRunId: run.steerRunId,
      afterRunIds: run.afterRunIds,
      waitingOn: run.waitingOn,
      scopePaths: run.scopePaths,
      input: run.input,
      quote: run.quote,
      attachments: run.attachments,
      references: run.references,
    })),
  };
  if (waitRunOverviewCache.size > 16) waitRunOverviewCache.clear();
  waitRunOverviewCache.set(cacheKey, {
    agents,
    chats,
    conversations,
    delegationSettings,
    result,
  });
  return result;
}

export type WaitableRun = {
  run: WaitRunSource;
  title: string;
  agent?: Agent;
  chatTitle?: string;
  directoryLabel: string;
  sameScope: boolean;
};

export function normalizeScopePath(path: string) {
  const normalized = path.replace(/\\/g, "/").replace(/\/+$/, "");
  return /^[A-Za-z]:/.test(normalized) ? normalized.toLowerCase() : normalized;
}

export function sharesDirectory(aPaths: string[], bPaths: string[]) {
  if (!aPaths.length || !bPaths.length) return false;
  const left = aPaths.map(normalizeScopePath).filter(Boolean);
  const right = bPaths.map(normalizeScopePath).filter(Boolean);
  for (const a of left) {
    for (const b of right) {
      if (a === b || a.startsWith(`${b}/`) || b.startsWith(`${a}/`)) {
        return true;
      }
    }
  }
  return false;
}

function directoryBasename(path?: string) {
  if (!path) return "";
  const normalized = path.replace(/\\/g, "/").replace(/\/+$/, "");
  return normalized.split("/").pop() || normalized;
}

export function isDependencyBlocked(status: string, blocked?: boolean) {
  return Boolean(blocked) || BLOCKED_STATUSES.has(status);
}

export function isRunWaiting(run: Pick<Run, "status" | "waitingOn">) {
  return run.status === "queued" && (run.waitingOn?.length ?? 0) > 0;
}

export function isRunWaitingBlocked(run: Pick<Run, "status" | "waitingOn">) {
  return isRunWaiting(run) && dependencyProgress(run.waitingOn).blocked > 0;
}

export function dependencyProgress(waitingOn?: RunDependency[]) {
  const deps = waitingOn ?? [];
  const total = deps.length;
  let completed = 0;
  let blocked = 0;
  for (const dep of deps) {
    if (dep.status === "completed") completed++;
    else if (isDependencyBlocked(dep.status, dep.blocked)) blocked++;
  }
  return {
    total,
    completed,
    blocked,
    pending: total - completed - blocked,
  };
}

export function runDisplayTitle(
  run: WaitRunSource,
  overview?: Pick<WaitRunOverview, "conversations" | "chats" | "agents">,
) {
  const conversation = overview?.conversations.find(
    (item) => item.id === run.sessionId,
  );
  return displayTitle(
    run,
    conversation,
    overview?.chats.find((item) => item.id === run.chatId)?.title,
    overview?.agents.find((item) => item.id === run.agentId)?.name,
  );
}

function displayTitle(
  run: WaitRunSource,
  conversation: WaitRunOverview["conversations"][number] | undefined,
  chatTitle?: string,
  agentName?: string,
) {
  const raw =
    (conversation?.kind === "topic" && conversation.title) ||
    run.input.match(/\S[^\n]*/)?.[0].trim() ||
    conversation?.title ||
    run.quote?.text?.trim() ||
    run.attachments?.[0]?.name ||
    run.references?.[0]?.name ||
    chatTitle ||
    agentName ||
    run.id;
  return raw.length > 80 ? `${raw.slice(0, 80)}…` : raw;
}

function descendantRunIds(rootId: string, runs: WaitRunSource[]) {
  const excluded = new Set<string>([rootId]);
  let changed = true;
  while (changed) {
    changed = false;
    for (const run of runs) {
      if (excluded.has(run.id)) continue;
      const deps =
        run.afterRunIds ?? run.waitingOn?.map((dep) => dep.runId) ?? [];
      if (deps.some((id) => excluded.has(id))) {
        excluded.add(run.id);
        changed = true;
      }
    }
  }
  return excluded;
}

function waitableRank(run: WaitRunSource) {
  if (ACTIVE_STATUSES.has(run.status)) return 0;
  if (isRunWaiting(run)) return 1;
  return 2;
}

export function listWaitableRuns(
  overview:
    | Pick<WaitRunOverview, "agents" | "chats" | "conversations" | "runs">
    | undefined,
  currentScope: Scope,
  options?: { excludeSessionId?: string; excludeRunId?: string },
): WaitableRun[] {
  if (!overview?.runs.length) return [];
  const currentPaths = currentScope.roots.map((root) => root.path);
  const agents = new Map(overview.agents.map((agent) => [agent.id, agent]));
  const chats = new Map(overview.chats.map((chat) => [chat.id, chat]));
  const pausedSessions = new Set(
    overview.runs
      .filter((run) => run.status === "paused")
      .map((run) => run.sessionId),
  );
  const excludedRuns = options?.excludeRunId
    ? descendantRunIds(options.excludeRunId, overview.runs)
    : undefined;
  const result: WaitableRun[] = [];
  const conversations = new Map<string, WaitRunOverview["conversations"][number]>();
  const missing = new Set(overview.runs.map((run) => run.sessionId));
  for (const conversation of overview.conversations) {
    if (!missing.delete(conversation.id)) continue;
    conversations.set(conversation.id, conversation);
    if (!missing.size) break;
  }
  for (const run of overview.runs) {
    if (run.quiet || run.superseded || run.steerRunId) continue;
    if (!WAITABLE_STATUSES.has(run.status)) continue;
    if (isRunWaitingBlocked(run)) continue;
    if (
      run.status === "queued" &&
      !isRunWaiting(run) &&
      pausedSessions.has(run.sessionId)
    )
      continue;
    if (excludedRuns?.has(run.id)) continue;
    if (options?.excludeSessionId && run.sessionId === options.excludeSessionId)
      continue;
    const agent = agents.get(run.agentId);
    const runPaths =
      run.scopePaths?.length
        ? run.scopePaths
        : (agent?.profile.roots.map((root) => root.path) ?? []);
    const sameScope = sharesDirectory(currentPaths, runPaths);
    const chatTitle = chats.get(run.chatId)?.title;
    result.push({
      run,
      title: displayTitle(run, conversations.get(run.sessionId), chatTitle, agent?.name),
      agent,
      chatTitle,
      directoryLabel: directoryBasename(runPaths[0]),
      sameScope,
    });
  }
  result.sort((a, b) => {
    if (a.sameScope !== b.sameScope) return a.sameScope ? -1 : 1;
    const aRank = waitableRank(a.run);
    const bRank = waitableRank(b.run);
    if (aRank !== bRank) return aRank - bRank;
    return a.run.sequence - b.run.sequence;
  });
  return result;
}

export function defaultWaitRunIds(candidates: WaitableRun[]) {
  const sameScope = candidates.filter((item) => item.sameScope);
  const primarySameScope = sameScope.filter(
    (item) => ACTIVE_STATUSES.has(item.run.status) || isRunWaiting(item.run),
  );
  const picked = primarySameScope.length > 0 ? primarySameScope : sameScope;
  return picked.map((item) => item.run.id);
}
