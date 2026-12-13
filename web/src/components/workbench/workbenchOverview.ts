import type { Overview } from "../../api/types.gen.ts";
import { conversationDraftKey } from "../../features/chat/composerDraft.ts";
import { effectiveDelegationVisibility } from "../../features/agents/delegationPolicyModel.ts";
import {
  isRunWaiting,
  isRunWaitingBlocked,
} from "../../features/chat/waitRuns.ts";

function isActiveRunStatus(status: string) {
  return (
    status === "starting" ||
    status === "running" ||
    status === "waiting_user" ||
    status === "cancelling" ||
    status === "unknown"
  );
}

// The shell needs activity indicators and titles. A streamed change to the
// body of a reply should only notify the conversation displaying that reply.
export function selectWorkbenchOverview({
  runs,
  cursor: _cursor,
  syncCursor: _syncCursor,
  ...overview
}: Overview) {
  return {
    ...overview,
    runs: runs.map((run) => ({
      id: run.id,
      agentId: run.agentId,
      chatId: run.chatId,
      sessionId: run.sessionId,
      status: run.status,
      waiting: isRunWaiting(run),
      waitingBlocked: isRunWaitingBlocked(run),
      canPause: run.canPause && !run.channel,
      nativeTurnId: run.status === "paused" ? run.nativeTurnId : undefined,
      quiet: run.quiet,
      quietFailure: run.quietFailure,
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
    })),
  };
}

export type WorkbenchOverview = ReturnType<typeof selectWorkbenchOverview>;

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
      Boolean(draftKeys?.has(conversationDraftKey(item))) ||
      pendingSessions.has(item.id) ||
      activeRunSessions.has(item.id),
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
