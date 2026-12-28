import type { Overview } from "../../api/types.gen.ts";
import { hasConversationDraft } from "../../features/chat/composerDraft.ts";
import { effectiveDelegationVisibility } from "../../features/agents/delegationPolicyModel.ts";
import {
  isRunWaiting,
  isRunWaitingBlocked,
} from "../../features/chat/waitRuns.ts";
import {
  getActiveBackgroundTasks,
  hasQuietBackgroundTask,
  isBackgroundWaitingRun,
} from "../../features/chat/backgroundTasksModel.ts";

function isActiveRunStatus(status: string) {
  return (
    status === "starting" ||
    status === "running" ||
    status === "waiting_user" ||
    status === "cancelling" ||
    status === "unknown"
  );
}

function projectWorkbenchRun(run: Overview["runs"][number]) {
  const activeBg = getActiveBackgroundTasks(run);
  return {
    id: run.id,
    agentId: run.agentId,
    chatId: run.chatId,
    sessionId: run.sessionId,
    status: run.status,
    waiting: isRunWaiting(run),
    waitingBlocked: isRunWaitingBlocked(run),
    backgroundWaiting: activeBg.length > 0,
    backgroundQuiet: hasQuietBackgroundTask(activeBg),
    canPause: run.canPause && !run.channel,
    nativeTurnId: run.status === "paused" ? run.nativeTurnId : undefined,
    quiet: run.quiet,
    quietFailure: run.quietFailure,
    autoWakeReceipt: run.autoWakeReceipt,
    localDelegation: run.localDelegation,
    operation: run.operation,
    createdAt: run.createdAt,
    title:
      run.operation === "topic" && run.status === "queued"
        ? run.input.trim() ||
          run.quote?.text ||
          run.attachments?.[0]?.name ||
          run.references?.[0]?.name ||
          ""
        : "",
  };
}

type WorkbenchRunSummary = ReturnType<typeof projectWorkbenchRun>;

function sameWorkbenchRun(
  prev: WorkbenchRunSummary,
  run: Overview["runs"][number],
): boolean {
  const nextTitle =
    run.operation === "topic" && run.status === "queued"
      ? run.input.trim() ||
        run.quote?.text ||
        run.attachments?.[0]?.name ||
        run.references?.[0]?.name ||
        ""
      : "";
  return (
    prev.id === run.id &&
    prev.agentId === run.agentId &&
    prev.chatId === run.chatId &&
    prev.sessionId === run.sessionId &&
    prev.status === run.status &&
    prev.waiting === isRunWaiting(run) &&
    prev.waitingBlocked === isRunWaitingBlocked(run) &&
    prev.backgroundWaiting === isBackgroundWaitingRun(run) &&
    prev.backgroundQuiet === hasQuietBackgroundTask(getActiveBackgroundTasks(run)) &&
    prev.canPause === (run.canPause && !run.channel) &&
    prev.nativeTurnId ===
      (run.status === "paused" ? run.nativeTurnId : undefined) &&
    prev.quiet === run.quiet &&
    prev.quietFailure === run.quietFailure &&
    prev.autoWakeReceipt === run.autoWakeReceipt &&
    prev.localDelegation === run.localDelegation &&
    prev.operation === run.operation &&
    prev.createdAt === run.createdAt &&
    prev.title === nextTitle
  );
}

function sameOverviewShellFields(a: Overview, b: Overview): boolean {
  const aKeys = Object.keys(a) as (keyof Overview)[];
  const bKeys = Object.keys(b) as (keyof Overview)[];
  if (aKeys.length !== bKeys.length) return false;
  for (const key of aKeys) {
    if (key === "runs" || key === "cursor" || key === "syncCursor") continue;
    if (a[key] !== b[key]) return false;
  }
  return true;
}

const workbenchOverviewCache = new Map<
  string,
  { input: Overview; result: WorkbenchOverview }
>();

// The shell needs activity indicators and titles. A streamed change to the
// body of a reply should only notify the conversation displaying that reply.
export function selectWorkbenchOverview(input: Overview): WorkbenchOverview {
  const cacheKey = input.deviceId ?? "";
  const cached = workbenchOverviewCache.get(cacheKey);
  if (cached) {
    if (cached.input === input) return cached.result;
    if (
      sameOverviewShellFields(cached.input, input) &&
      cached.result.runs.length === input.runs.length &&
      input.runs.every((run, index) =>
        sameWorkbenchRun(cached.result.runs[index], run),
      )
    ) {
      cached.input = input;
      return cached.result;
    }
  }
  const { runs, cursor: _cursor, syncCursor: _syncCursor, ...overview } = input;
  const result = {
    ...overview,
    runs: runs.map(projectWorkbenchRun),
  };
  if (workbenchOverviewCache.size > 16) workbenchOverviewCache.clear();
  workbenchOverviewCache.set(cacheKey, { input, result });
  return result;
}

export type WorkbenchOverview = Omit<
  Overview,
  "runs" | "cursor" | "syncCursor"
> & {
  runs: WorkbenchRunSummary[];
};

export function visibleActivityRun(
  run: Pick<Overview["runs"][number], "quiet" | "status" | "localDelegation">,
  settings?: Overview["delegationSettings"],
) {
  return (
    !run.quiet ||
    run.status === "waiting_user" ||
    run.status === "unknown" ||
    (run.localDelegation &&
      isActiveRunStatus(run.status) &&
      effectiveDelegationVisibility(settings) === "running")
  );
}

export function selectAgentActivity(
  overview: WorkbenchOverview,
  pinned: ReadonlySet<string>,
  draftKeys?: ReadonlySet<string>,
  watchedSessionIds?: ReadonlySet<string>,
): WorkbenchOverview {
  if (
    !overview.conversations.some((item) => item.backgroundOnly) &&
    !overview.runs.some((run) => run.quiet)
  )
    return overview;
  const pendingSessions = new Set(
    overview.requests.map((request) => request.sessionId),
  );
  const runs = overview.runs.filter((run) =>
    visibleActivityRun(run, overview.delegationSettings),
  );
  const activeRunSessions = new Set(runs.map((run) => run.sessionId));
  const conversations = overview.conversations.filter(
    (item) =>
      !item.backgroundOnly ||
      pinned.has(item.id) ||
      (item.pinnedAt ?? 0) > 0 ||
      hasConversationDraft(draftKeys, item) ||
      pendingSessions.has(item.id) ||
      activeRunSessions.has(item.id) ||
      Boolean(watchedSessionIds?.has(item.id)),
  );
  const backgroundChats = new Set(
    overview.conversations
      .filter((item) => item.backgroundOnly)
      .map((item) => item.chatId),
  );
  for (const item of conversations) backgroundChats.delete(item.chatId);
  return {
    ...overview,
    conversations,
    // Explicitly created empty Chats are also valid navigation targets.
    chats: overview.chats.filter(
      (chat) =>
        !chat.source ||
        chat.source === "user" ||
        !backgroundChats.has(chat.id) ||
        Boolean(draftKeys?.has(chat.id)),
    ),
    runs,
  };
}
