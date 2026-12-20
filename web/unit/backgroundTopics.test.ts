import assert from "node:assert/strict";
import test from "node:test";
import type {
  DelegatedRun,
  Run,
  Session,
  TimelineEntry,
} from "../src/api/types.gen.ts";
import { embeddedTopics } from "../src/features/chat/backgroundTopics.ts";

const owner = { chatId: "chat", agentId: "agent" };
const parent = { ...owner, sessionId: "main", id: "parent" } as Run;
const main = {
  kind: "main",
  runId: parent.id,
  sessionId: parent.sessionId,
} as TimelineEntry;
const task = {
  kind: "topic",
  sessionId: "task",
  runId: "root",
} as TimelineEntry;
const child: DelegatedRun = {
  ...owner,
  sessionId: task.sessionId,
  delegationId: task.sessionId,
  runId: task.runId,
  topic: true,
  title: "Review",
  status: "completed",
  turn: 1,
  turns: 2,
};

function project(
  entries: TimelineEntry[],
  outgoing: DelegatedRun[],
  autoCreated = true,
) {
  const sessions = new Map<string, Session>([
    ["main", { ...owner, id: "main", kind: "main" } as Session],
    ...[task.sessionId, "other"].map((id): [string, Session] => [
      id,
      {
        ...owner,
        id,
        kind: "topic",
        title: "Review",
        opening: { autoCreated, originRunId: parent.id, brief: "Review" },
      } as Session,
    ]),
  ]);
  const runs = new Map<string, Run>([
    [parent.id, parent],
    [task.runId, { id: task.runId } as Run],
    ["second", { id: "second" } as Run],
  ]);
  return embeddedTopics(entries, sessions, runs, {
    outgoing: { parent: outgoing },
  });
}

test("only an explicitly linked local task with its original parent visible is embedded", () => {
  const entries = [main, task];
  assert.equal(project(entries, [child]).get("task")?.parentId, "parent");
  assert.equal(project([task], [child]).size, 0);
  assert.equal(project([main], [child]).size, 0);
  assert.equal(project(entries, []).size, 0);
  assert.equal(project(entries, [child], false).size, 0);
  for (const override of [
    { deviceId: "other" },
    { remoteRowId: "remote" },
    { subagent: true },
    { chatId: "other" },
    { agentId: "worker" },
    { delegationId: "unrelated" },
  ]) {
    assert.equal(project(entries, [{ ...child, ...override }]).size, 0);
  }
});

test("a follow-up does not add a card or combine independent same-title tasks", () => {
  const other = { ...task, sessionId: "other", runId: "second" };
  const entries = [main, task, other];
  const followup = { ...child, runId: "next", turn: 2 };
  const links = project(entries, [
    child,
    followup,
    { ...child, sessionId: "other", delegationId: "other", runId: "second" },
  ]);
  assert.deepEqual([...links.keys()], ["task", "other"]);
  assert.equal(links.get("task")?.child, child);
  assert.equal(project(entries, [child]).has("other"), false);
});
