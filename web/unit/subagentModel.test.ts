import assert from "node:assert/strict";
import test from "node:test";
import type { TFunction } from "i18next";
import type { DelegatedRun, Item, Request, Run } from "../src/api/types.gen.ts";
import {
  buildUnifiedSubagents,
  splitDelegatedRuns,
  subagentSummaryPhrase,
  tallySubagents,
} from "../src/features/chat/subagentModel.ts";

const fakeT = ((key: string, opts?: Record<string, unknown>) => {
  const count = opts?.count;
  switch (key) {
    case "chat.subagent":
      return "Subagent";
    case "chat.subagentCount":
      return `${count} subagents`;
    case "chat.subagentsRunning":
      return `${count} running`;
    case "chat.subagentsWaiting":
      return `${count} waiting`;
    case "chat.subagentsFailed":
      return `${count} failed`;
    case "chat.subagentsAllCompleted":
      return `${count} subagents completed`;
    default:
      return key;
  }
}) as unknown as TFunction;

test("splitDelegatedRuns separates managed subagents from peer collaborator delegations", () => {
  const runs = [
    { runId: "r1", sessionId: "s1", chatId: "c1", agentId: "a1", title: "Sub", status: "running", subagent: true },
    { runId: "r2", sessionId: "s2", chatId: "c2", agentId: "a2", title: "Peer", status: "running" },
  ] as DelegatedRun[];
  const { managedSubagents, peerDelegations } = splitDelegatedRuns(runs);
  assert.equal(managedSubagents.length, 1);
  assert.equal(managedSubagents[0].runId, "r1");
  assert.equal(peerDelegations.length, 1);
  assert.equal(peerDelegations[0].runId, "r2");
});

test("buildUnifiedSubagents unifies native and managed subagents and promotes waiting_user on pending requests", () => {
  const run = {
    id: "run-1",
    selection: { provider: "claude", model: "claude-opus-4-6" },
  } as Run;
  const nativeItems = [
    {
      id: "subagent:1",
      kind: "subagent",
      title: "Audit protocol",
      text: "",
      status: "running",
      subagent: {
        model: "claude-sonnet-4-6",
        prompt: "Inspect types.go",
        progress: "Reading types.go",
        startedAt: "2026-12-21T00:00:00Z",
      },
    },
    {
      id: "subagent:2",
      kind: "subagent",
      title: "Draw diagram",
      text: "Done",
      status: "completed",
      subagent: {
        startedAt: "2026-12-21T00:00:00Z",
        finishedAt: "2026-12-21T00:00:14Z",
      },
    },
  ] as Item[];
  const managedRuns = [
    {
      delegationId: "del-1",
      runId: "child-run-1",
      sessionId: "child-sess-1",
      chatId: "child-chat-1",
      agentId: "agent-1",
      title: "Run tests",
      status: "running",
      provider: "codex",
      model: "gpt-5.4",
      subagent: true,
    },
  ] as DelegatedRun[];
  const requests = [
    {
      id: "req-1",
      chatId: "child-chat-1",
      sessionId: "child-sess-1",
      runId: "child-run-1",
      kind: "approval",
      title: "Run go test",
      detail: "",
      status: "pending",
      questions: [],
    },
  ] as Request[];

  const unified = buildUnifiedSubagents({
    run,
    nativeItems,
    managedRuns,
    requests: [],
    allRequests: requests,
    t: fakeT,
  });

  assert.equal(unified.length, 3);
  assert.equal(unified[0].origin, "native");
  assert.equal(unified[0].provider, "claude");
  assert.equal(unified[0].canStop, false);
  assert.equal(unified[2].origin, "managed");
  assert.equal(unified[2].status, "waiting_user");
  assert.equal(unified[2].canStop, true);
  assert.equal(unified[2].canOpenThread, true);

  assert.deepEqual(tallySubagents(unified), {
    total: 3,
    waiting: 1,
    running: 1,
    failed: 0,
    completed: 1,
    active: 2,
  });
  assert.equal(
    subagentSummaryPhrase(unified, fakeT),
    "3 subagents · 1 waiting · 1 running",
  );
});

test("subagentSummaryPhrase summarizes all-completed subagents concisely", () => {
  const unified = buildUnifiedSubagents({
    run: { id: "r1", selection: { provider: "codex", model: "gpt-5.4" } } as Run,
    nativeItems: [
      { id: "subagent:1", kind: "subagent", title: "A", text: "ok", status: "completed" } as Item,
      { id: "subagent:2", kind: "subagent", title: "B", text: "ok", status: "completed" } as Item,
    ],
    managedRuns: [],
    requests: [],
    t: fakeT,
  });
  assert.equal(subagentSummaryPhrase(unified, fakeT), "2 subagents completed");
});
