import assert from "node:assert/strict";
import { test } from "node:test";
import {
  defaultWaitRunIds,
  dependencyProgress,
  isRunWaiting,
  isRunWaitingBlocked,
  listWaitableRuns,
  runDisplayTitle,
  selectWaitRunOverview,
  sharesDirectory,
} from "../src/features/chat/waitRuns.ts";
import type { Agent, Overview, Run, Scope } from "../src/api/types.gen.ts";

function makeAgent(id: string, name: string, path: string): Agent {
  return {
    id,
    name,
    archived: false,
    createdAt: "",
    updatedAt: "",
    profile: {
      roots: [{ id: `root-${id}`, path }],
      primaryRootId: `root-${id}`,
      instructions: "",
      provider: "codex",
      model: "",
      permission: "ask",
      skills: [],
      delegations: [],
    },
  };
}

function makeRun(overrides: Partial<Run> & Pick<Run, "id" | "sessionId" | "chatId" | "agentId" | "status" | "sequence">): Run {
  return {
    input: "",
    selection: { provider: "codex", model: "", effort: "", fast: false },
    attachments: [],
    handoff: false,
    items: [],
    createdAt: "",
    ...overrides,
  };
}

test("wait picker and selected dependencies use the same title for multiline inputs", () => {
  const run = makeRun({
    id: "run",
    sessionId: "session",
    chatId: "chat",
    agentId: "agent",
    status: "running",
    sequence: 1,
    input: " \r\n\t \n  中文 👋  \r\n" + "long body\n".repeat(2000),
  });
  const scope: Scope = { roots: [], primaryRootId: "" };
  for (const kind of ["main", "topic"] as const) {
    const overview = {
      agents: [makeAgent("agent", "Agent", "/repo")],
      chats: [],
      conversations: [{ id: "session", kind, title: "Saved title" }],
      runs: [run],
    };
    const title = kind === "main" ? "中文 👋" : "Saved title";
    assert.equal(runDisplayTitle(run, overview), title);
    assert.equal(listWaitableRuns(overview, scope)[0].title, title);
    assert.equal(runDisplayTitle({ ...run, input: " \r\n " }, overview), "Saved title");
  }
  assert.equal(runDisplayTitle({ ...run, input: " \t" }), run.id);
  assert.equal(runDisplayTitle({ ...run, input: "x".repeat(81) }), "x".repeat(80) + "…");
});

test("sharesDirectory matches exact roots and subpaths without matching sibling worktrees", () => {
  assert.equal(sharesDirectory(["/code/lever"], ["/code/lever/"]), true);
  assert.equal(sharesDirectory(["/code/lever"], ["/code/lever/web"]), true);
  assert.equal(sharesDirectory(["/code/lever/web"], ["/code/lever"]), true);
  assert.equal(sharesDirectory(["/code/lever"], ["/code/lever-wt1"]), false);
  assert.equal(sharesDirectory(["/code/lever"], ["/code/other"]), false);
  assert.equal(
    sharesDirectory(["C:\\Work\\Repo\\"], ["c:/work/repo/pkg"]),
    true,
  );
});

test("listWaitableRuns and defaultWaitRunIds preselect only same-directory active runs", () => {
  const scope: Scope = {
    roots: [{ id: "r1", path: "/repo/lever" }],
    primaryRootId: "r1",
  };
  const overview: Pick<Overview, "agents" | "chats" | "conversations" | "runs"> = {
    agents: [
      makeAgent("a1", "Coder", "/repo/lever"),
      makeAgent("a2", "Reviewer", "/repo/lever"),
      makeAgent("a3", "Other", "/repo/other"),
    ],
    chats: [
      { id: "c1", agentId: "a1", title: "Main", source: "user", createdAt: "", updatedAt: "" },
      { id: "c2", agentId: "a2", title: "Review", source: "user", createdAt: "", updatedAt: "" },
      { id: "c3", agentId: "a3", title: "Other Chat", source: "user", createdAt: "", updatedAt: "" },
    ],
    conversations: [
      { id: "s1", chatId: "c1", agentId: "a1", kind: "topic", title: "Fix auth", preview: "", messageAt: "", unreadSequence: 0 },
      { id: "s2", chatId: "c2", agentId: "a2", kind: "topic", title: "Add tests", preview: "", messageAt: "", unreadSequence: 0 },
    ],
    runs: [
      makeRun({ id: "r-other", sessionId: "s3", chatId: "c3", agentId: "a3", status: "running", sequence: 1, input: "other repo", scopePaths: ["/repo/other"] }),
      makeRun({ id: "r-wt", sessionId: "s-wt", chatId: "c1", agentId: "a1", status: "running", sequence: 2, input: "worktree task", scopePaths: ["/repo/lever-wt1"] }),
      makeRun({ id: "r-same-1", sessionId: "s1", chatId: "c1", agentId: "a1", status: "running", sequence: 3, input: "fix auth", scopePaths: ["/repo/lever"] }),
      makeRun({ id: "r-same-2", sessionId: "s2", chatId: "c2", agentId: "a2", status: "waiting_user", sequence: 4, input: "add tests", scopePaths: ["/repo/lever"] }),
      makeRun({ id: "r-same-queued", sessionId: "s4", chatId: "c1", agentId: "a1", status: "queued", sequence: 5, input: "later", scopePaths: ["/repo/lever"] }),
      makeRun({ id: "r-quiet", sessionId: "s5", chatId: "c1", agentId: "a1", status: "running", sequence: 6, quiet: true, scopePaths: ["/repo/lever"] }),
      makeRun({ id: "r-unknown", sessionId: "s6", chatId: "c1", agentId: "a1", status: "unknown", sequence: 7, scopePaths: ["/repo/lever"] }),
    ],
  };

  const candidates = listWaitableRuns(overview, scope);
  assert.deepEqual(
    candidates.map((item) => ({ id: item.run.id, sameScope: item.sameScope, title: item.title })),
    [
      { id: "r-same-1", sameScope: true, title: "Fix auth" },
      { id: "r-same-2", sameScope: true, title: "Add tests" },
      { id: "r-same-queued", sameScope: true, title: "later" },
      { id: "r-other", sameScope: false, title: "other repo" },
      { id: "r-wt", sameScope: false, title: "worktree task" },
    ],
  );
  assert.deepEqual(defaultWaitRunIds(candidates), ["r-same-1", "r-same-2"]);

  // Excluding current session and editing run works cleanly.
  const filtered = listWaitableRuns(overview, scope, {
    excludeSessionId: "s1",
    excludeRunId: "r-same-queued",
  });
  assert.deepEqual(
    filtered.map((item) => item.run.id),
    ["r-same-2", "r-other", "r-wt"],
  );
});

test("dependencyProgress counts completed, blocked, and pending dependencies", () => {
  assert.deepEqual(
    dependencyProgress([
      { runId: "1", sessionId: "s1", chatId: "c1", agentId: "a1", title: "A", status: "completed" },
      { runId: "2", sessionId: "s2", chatId: "c1", agentId: "a1", title: "B", status: "running" },
      { runId: "3", sessionId: "s3", chatId: "c1", agentId: "a1", title: "C", status: "failed" },
      { runId: "4", sessionId: "s4", chatId: "c1", agentId: "a1", title: "D", status: "queued", blocked: true },
    ]),
    { total: 4, completed: 1, blocked: 2, pending: 1 },
  );
});

test("listWaitableRuns includes active waiting tasks, excludes blocked/paused queues and downstream cycles", () => {
  const scope: Scope = {
    roots: [{ id: "r1", path: "/repo/lever" }],
    primaryRootId: "r1",
  };
  const overview: Pick<Overview, "agents" | "chats" | "conversations" | "runs"> = {
    agents: [makeAgent("a1", "Coder", "/repo/lever")],
    chats: [
      { id: "c1", agentId: "a1", title: "Main", source: "user", createdAt: "", updatedAt: "" },
    ],
    conversations: [],
    runs: [
      makeRun({ id: "r-run", sessionId: "s1", chatId: "c1", agentId: "a1", status: "running", sequence: 1, input: "active task", scopePaths: ["/repo/lever"] }),
      makeRun({
        id: "r-wait",
        sessionId: "s2",
        chatId: "c1",
        agentId: "a1",
        status: "queued",
        sequence: 2,
        input: "waiting task",
        scopePaths: ["/repo/lever"],
        afterRunIds: ["r-run"],
        waitingOn: [{ runId: "r-run", sessionId: "s1", chatId: "c1", agentId: "a1", title: "active task", status: "running" }],
      }),
      makeRun({
        id: "r-wait-child",
        sessionId: "s3",
        chatId: "c1",
        agentId: "a1",
        status: "queued",
        sequence: 3,
        input: "chained waiting task",
        scopePaths: ["/repo/lever"],
        afterRunIds: ["r-wait"],
        waitingOn: [{ runId: "r-wait", sessionId: "s2", chatId: "c1", agentId: "a1", title: "waiting task", status: "queued" }],
      }),
      makeRun({
        id: "r-wait-blocked",
        sessionId: "s4",
        chatId: "c1",
        agentId: "a1",
        status: "queued",
        sequence: 4,
        input: "blocked waiting task",
        scopePaths: ["/repo/lever"],
        afterRunIds: ["r-dead"],
        waitingOn: [{ runId: "r-dead", sessionId: "s9", chatId: "c1", agentId: "a1", title: "dead", status: "queued", blocked: true }],
      }),
      makeRun({ id: "r-paused", sessionId: "s5", chatId: "c1", agentId: "a1", status: "paused", sequence: 5, input: "paused task", scopePaths: ["/repo/lever"] }),
      makeRun({ id: "r-queued-behind-pause", sessionId: "s5", chatId: "c1", agentId: "a1", status: "queued", sequence: 6, input: "stuck behind pause", scopePaths: ["/repo/lever"] }),
    ],
  };

  assert.equal(isRunWaiting(overview.runs[1]), true);
  assert.equal(isRunWaitingBlocked(overview.runs[1]), false);
  assert.equal(isRunWaitingBlocked(overview.runs[3]), true);

  const candidates = listWaitableRuns(overview, scope);
  assert.deepEqual(
    candidates.map((item) => item.run.id),
    ["r-run", "r-wait", "r-wait-child"],
  );
  // Same-directory active and actively waiting tasks are all preselected.
  assert.deepEqual(defaultWaitRunIds(candidates), [
    "r-run",
    "r-wait",
    "r-wait-child",
  ]);

  // Editing r-wait must exclude r-wait and its transitive dependent r-wait-child.
  const editingWait = listWaitableRuns(overview, scope, { excludeRunId: "r-wait" });
  assert.deepEqual(
    editingWait.map((item) => item.run.id),
    ["r-run"],
  );
});

test("selectWaitRunOverview ignores streamed run items and sidebar preview churn", () => {
  const base: Overview = {
    cursor: 1,
    agents: [makeAgent("a1", "Coder", "/repo/lever")],
    chats: [],
    conversations: [
      {
        id: "s1",
        chatId: "c1",
        agentId: "a1",
        kind: "topic",
        title: "Topic A",
        preview: "initial preview",
        messageAt: "2026-11-29T00:00:00Z",
        unreadSequence: 0,
      },
    ],
    runs: [
      makeRun({
        id: "r1",
        sessionId: "s1",
        chatId: "c1",
        agentId: "a1",
        status: "running",
        sequence: 1,
        input: "stream work",
        items: [{ id: "m1", kind: "text", title: "", text: "hello", status: "running" }],
      }),
    ],
    requests: [],
    dataDir: "",
    homeDir: "",
    deviceId: "d1",
    deviceName: "d1",
    platform: "darwin",
  };
  const streamed: Overview = {
    ...base,
    conversations: [
      {
        ...base.conversations[0],
        preview: "updated preview",
        messageAt: "2026-11-29T00:00:01Z",
      },
    ],
    runs: [
      {
        ...base.runs[0],
        canSteer: true,
        items: [
          {
            id: "m1",
            kind: "text",
            title: "",
            text: "hello world with much longer output",
            status: "running",
          },
        ],
      },
    ],
  };
  assert.deepEqual(selectWaitRunOverview(base), selectWaitRunOverview(streamed));
});
