import type {
  ChatDelegations,
  DelegatedRun,
  Run,
  Session,
  TimelineEntry,
} from "../../api/types.gen.ts";

// Same-chat Topic work uses the session ID as its delegation ID. A remote
// device can have an identical session ID, but owns a different conversation.
export function isBackgroundTopic(run: DelegatedRun, chatId: string) {
  return (
    !run.deviceId &&
    !run.remoteRowId &&
    !run.subagent &&
    run.topic === true &&
    run.chatId === chatId &&
    !!run.sessionId &&
    run.delegationId === run.sessionId
  );
}

export function embeddedTopics(
  entries: readonly TimelineEntry[],
  sessions: ReadonlyMap<string, Session>,
  runs: ReadonlyMap<string, Run>,
  delegations?: ChatDelegations,
) {
  const result = new Map<
    string,
    { entry: TimelineEntry; parentId: string; child: DelegatedRun }
  >();
  if (!delegations) return result;
  const parents = new Set(
    entries
      .filter((e) => e.kind === "main" && !e.comparisonId)
      .map((e) => e.runId),
  );
  for (const entry of entries) {
    if (entry.kind !== "topic" || entry.comparisonId) continue;
    const session = sessions.get(entry.sessionId);
    const parentId = session?.opening?.originRunId;
    // Never hide the only way into a topic in a partial or filtered history.
    if (
      !session?.opening?.autoCreated ||
      !parentId ||
      !parents.has(parentId) ||
      !runs.has(entry.runId)
    )
      continue;
    const parent = runs.get(parentId);
    if (
      !parent ||
      parent.chatId !== session.chatId ||
      parent.agentId !== session.agentId ||
      !sessions.has(parent.sessionId)
    )
      continue;
    const child = delegations.outgoing[parentId]?.find(
      (run) =>
        run.sessionId === session.id &&
        run.agentId === session.agentId &&
        isBackgroundTopic(run, session.chatId),
    );
    if (child) result.set(session.id, { entry, parentId, child });
  }
  return result;
}
