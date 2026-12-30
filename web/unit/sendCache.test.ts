import assert from "node:assert/strict";
import { test } from "node:test";
import type { InfiniteData } from "@tanstack/react-query";
import { createQueryClient } from "../src/api/client.ts";
import {
  appendRunToAgentTopicsHistory,
  appendRunToChatHistory,
  appendRunToSessionRuns,
  buildSeedSession,
  markLiveChatWrite,
  markLiveSessionWrite,
  optimisticRunId,
  reconcileChatViewTailPage,
  reconcileSessionRunsTailPage,
  runSendKey,
  seedSentRunInCaches,
} from "../src/api/sendCache.ts";
import type {
  AgentTopicsView,
  ChatView,
  Overview,
  Run,
  Session,
  SessionRuns,
  SessionView,
} from "../src/api/types.gen.ts";

function makeRun(overrides: Partial<Run> = {}): Run {
  return {
    id: "run-topic-1",
    sessionId: "sess-topic-1",
    chatId: "chat-1",
    agentId: "agent-1",
    sequence: 10,
    input: "Investigate OAuth lock\nSecond line",
    selection: { provider: "codex", model: "gpt-5", effort: "medium", fast: false },
    attachments: [],
    handoff: false,
    status: "starting",
    items: [],
    createdAt: "2026-12-23T09:00:00Z",
    operation: "topic",
    ...overrides,
  };
}

function makeChatHistory(): InfiniteData<ChatView> {
  return {
    pages: [
      {
        chat: {
          id: "chat-1",
          agentId: "agent-1",
          title: "Main chat",
          source: "user",
          createdAt: "2026-12-23T08:00:00Z",
          updatedAt: "2026-12-23T08:30:00Z",
        },
        sessions: [
          {
            id: "sess-main",
            chatId: "chat-1",
            agentId: "agent-1",
            kind: "main",
            nativeId: "",
            selection: { provider: "codex", model: "gpt-5", effort: "", fast: false },
            roots: [{ id: "root", path: "/repo" }],
            primaryRootId: "root",
            createdAt: "2026-12-23T08:00:00Z",
          },
        ],
        entries: [
          {
            sessionId: "sess-main",
            runId: "run-main-1",
            kind: "main",
            sequence: 5,
            replyCount: 0,
          },
        ],
        runs: [
          makeRun({
            id: "run-main-1",
            sessionId: "sess-main",
            sequence: 5,
            operation: "main",
            status: "completed",
            input: "Hello",
          }),
        ],
        requests: [],
        cursor: 50,
        hasMore: false,
      },
    ],
    pageParams: [{ before: 0 }],
  };
}

test("appendRunToChatHistory inserts a newly created topic at the live tail and dedupes repeats", () => {
  const history = makeChatHistory();
  const run = makeRun();
  const session = buildSeedSession({ run, kind: "topic" });

  const next = appendRunToChatHistory(history, run, session);
  assert.ok(next);
  assert.equal(next.pages[0].entries.length, 2);
  assert.deepEqual(next.pages[0].entries[1], {
    sessionId: "sess-topic-1",
    runId: "run-topic-1",
    kind: "topic",
    sequence: 10,
    replyCount: 0,
  });
  assert.equal(next.pages[0].runs.length, 2);
  assert.equal(next.pages[0].sessions.length, 2);
  assert.equal(next.pages[0].sessions[1].kind, "topic");

  // Idempotent on duplicate call.
  assert.equal(appendRunToChatHistory(next, run, session), undefined);

  // Enriches existing session with handoffFrom when called later with more context.
  const enrichedSession: Session = {
    ...session,
    handoffFrom: { sessionId: "sess-main", kind: "main", upToSequence: 0, turnCount: 0 },
  };
  const enriched = appendRunToChatHistory(next, run, enrichedSession);
  assert.ok(enriched);
  assert.equal(enriched.pages[0].entries.length, 2);
  assert.equal(enriched.pages[0].sessions[1].handoffFrom?.sessionId, "sess-main");
});

test("appendRunToChatHistory skips anchored pages, replies, queued main runs, and local delegations", () => {
  const history = makeChatHistory();
  const run = makeRun();
  const session = buildSeedSession({ run, kind: "topic" });

  // Anchored page (nextAfter set) is untouched.
  const anchored: InfiniteData<ChatView> = {
    ...history,
    pages: [{ ...history.pages[0], nextAfter: 5 }],
  };
  assert.equal(appendRunToChatHistory(anchored, run, session), undefined);

  // Topic replies do not create new ChatView entries.
  assert.equal(
    appendRunToChatHistory(
      history,
      makeRun({ id: "run-reply-1", operation: "reply", sequence: 11 }),
      session,
    ),
    undefined,
  );

  // Queued main messages belong in QueuedMessages, not ChatView entries.
  assert.equal(
    appendRunToChatHistory(
      history,
      makeRun({
        id: "run-main-queued",
        sessionId: "sess-main",
        operation: "main",
        status: "queued",
        sequence: 11,
      }),
    ),
    undefined,
  );

  // Local delegations embed inside parent runs and are skipped.
  assert.equal(
    appendRunToChatHistory(
      history,
      makeRun({ id: "run-deleg-1", localDelegation: true }),
      session,
    ),
    undefined,
  );

  // Queued topics (e.g. waiting on /after dependencies) DO appear as topic cards.
  const waitingTopic = makeRun({
    id: "run-topic-queued",
    sessionId: "sess-topic-queued",
    status: "queued",
    afterRunIds: ["run-main-1"],
  });
  const withWaiting = appendRunToChatHistory(
    history,
    waitingTopic,
    buildSeedSession({ run: waitingTopic, kind: "topic" }),
  );
  assert.ok(withWaiting);
  assert.equal(withWaiting.pages[0].entries.at(-1)?.runId, "run-topic-queued");
});

test("appendRunToAgentTopicsHistory and appendRunToSessionRuns maintain sequence order and dedupe", () => {
  const agentTopics: InfiniteData<AgentTopicsView> = {
    pages: [
      {
        agentId: "agent-1",
        chats: [],
        sessions: [],
        entries: [],
        runs: [],
        requests: [],
        cursor: 10,
        hasMore: false,
      },
    ],
    pageParams: [{ before: 0 }],
  };
  const run = makeRun({ sequence: 20 });
  const session = buildSeedSession({ run, kind: "topic" });
  const nextTopics = appendRunToAgentTopicsHistory(agentTopics, run, session);
  assert.ok(nextTopics);
  assert.equal(nextTopics.pages[0].entries.length, 1);
  assert.equal(appendRunToAgentTopicsHistory(nextTopics, run, session), undefined);

  const sessionRuns: InfiniteData<SessionRuns> = {
    pages: [{ runs: [makeRun({ id: "run-1", sequence: 10, status: "completed" })], cursor: 10 }],
    pageParams: [{ before: 0 }],
  };
  const reply = makeRun({ id: "run-2", operation: "reply", sequence: 12, status: "starting" });
  const nextRuns = appendRunToSessionRuns(sessionRuns, reply);
  assert.ok(nextRuns);
  assert.deepEqual(
    nextRuns.pages[0].runs.map((r) => r.id),
    ["run-1", "run-2"],
  );
  // Queued follow-up reply is not appended to executed session runs.
  assert.equal(
    appendRunToSessionRuns(
      nextRuns,
      makeRun({ id: "run-3", operation: "reply", sequence: 13, status: "queued" }),
    ),
    undefined,
  );
});

test("seedSentRunInCaches updates chat, agent-topics, overview, and session caches atomically while preserving invalidation", () => {
  const client = createQueryClient();
  client.setQueryData<Overview>(["overview"], {
    agents: [],
    projects: [],
    chats: [
      {
        id: "chat-1",
        agentId: "agent-1",
        title: "Main chat",
        source: "user",
        createdAt: "2026-12-23T08:00:00Z",
        updatedAt: "2026-12-23T08:30:00Z",
      },
    ],
    conversations: [],
    runs: [],
    requests: [],
  });
  client.setQueryData<InfiniteData<ChatView>>(["chat", "chat-1"], makeChatHistory());
  client.setQueryData<InfiniteData<AgentTopicsView>>(["agent-topics", "agent-1"], {
    pages: [
      {
        agentId: "agent-1",
        chats: [],
        sessions: [],
        entries: [],
        runs: [],
        requests: [],
        cursor: 50,
        hasMore: false,
      },
    ],
    pageParams: [{ before: 0 }],
  });

  const run = makeRun();
  const mainSession = makeChatHistory().pages[0].sessions[0];
  seedSentRunInCaches(client, {
    run,
    agentId: "agent-1",
    scope: { roots: [{ id: "root", path: "/repo" }], primaryRootId: "root" },
    sourceSession: mainSession,
    handoffFromSessionId: "sess-main",
    workingCopyId: "wc-1",
    workingCopyName: "feat/oauth",
  });

  const chat = client.getQueryData<InfiniteData<ChatView>>(["chat", "chat-1"]);
  assert.equal(chat?.pages[0].entries.length, 2);
  assert.equal(chat?.pages[0].entries[1].runId, "run-topic-1");
  assert.equal(chat?.pages[0].sessions[1].workingCopyName, "feat/oauth");
  assert.equal(chat?.pages[0].sessions[1].handoffFrom?.sessionId, "sess-main");

  const topics = client.getQueryData<InfiniteData<AgentTopicsView>>([
    "agent-topics",
    "agent-1",
  ]);
  assert.equal(topics?.pages[0].entries.length, 1);

  const overview = client.getQueryData<Overview>(["overview"]);
  assert.equal(overview?.runs.length, 1);
  assert.equal(overview?.conversations.length, 1);
  assert.equal(overview?.conversations[0].id, "sess-topic-1");
  assert.equal(overview?.conversations[0].title, "Investigate OAuth lock");

  const info = client.getQueryData<SessionView>(["session", "sess-topic-1", "info"]);
  assert.equal(info?.session.id, "sess-topic-1");
  assert.equal(info?.root?.id, "run-topic-1");
  assert.equal(
    client.getQueryState(["session", "sess-topic-1", "info"])?.isInvalidated,
    true,
  );

  const runs = client.getQueryData<InfiniteData<SessionRuns>>([
    "session",
    "sess-topic-1",
    "runs",
    12,
  ]);
  assert.equal(runs?.pages[0].runs.length, 1);
  assert.equal(
    client.getQueryState(["session", "sess-topic-1", "runs", 12])?.isInvalidated,
    true,
  );
  client.clear();
});

test("a late send response keeps the topic already completed by the event stream", () => {
  const client = createQueryClient();
  const sent = makeRun({ commandId: "fast-topic" });
  const finished = makeRun({
    ...sent,
    status: "completed",
    items: [{ id: "text", kind: "text", text: "Ready", title: "", status: "completed" }],
  });
  const history = appendRunToChatHistory(
    makeChatHistory(),
    finished,
    buildSeedSession({ run: finished, kind: "topic" }),
  );
  assert.ok(history);
  client.setQueryData(["chat", sent.chatId], history);
  client.setQueryData(["overview"], { runs: [], chats: [], conversations: [] });
  seedSentRunInCaches(client, { run: sent, agentId: sent.agentId });
  const overview = client.getQueryData<Overview>(["overview"]);
  assert.deepEqual(overview?.runs, []);
  const info = client.getQueryData<SessionView>(["session", sent.sessionId, "info"]);
  assert.equal(info?.root?.status, "completed");
  assert.equal(info?.root?.items[0]?.text, "Ready");
  const saved = client.getQueryData<InfiniteData<ChatView>>(["chat", sent.chatId]);
  assert.equal(saved?.pages[0].entries.length, 2);
  client.clear();
});

test("a late confirmation respects an open Agent topic list or reply without a Chat tab", () => {
  for (const operation of ["topic", "reply"]) {
    const client = createQueryClient();
    const sent = makeRun({ operation });
    const finished = { ...sent, status: "completed" };
    const key =
      operation === "topic"
        ? ["agent-topics", sent.agentId]
        : ["session", sent.sessionId, "runs", 12];
    client.setQueryData(key, {
      pages: [
        {
          sessions: [buildSeedSession({ run: finished, kind: "topic" })],
          entries: [],
          chats: [],
          runs: [finished],
          cursor: 20,
        },
      ],
      pageParams: [{ before: 0 }],
    });
    client.setQueryData(["overview"], {
      runs: [sent, makeRun({ id: "other" })],
      chats: [],
      conversations: [],
    });
    seedSentRunInCaches(client, { run: sent, agentId: sent.agentId });
    const overview = client.getQueryData<Overview>(["overview"]);
    assert.deepEqual(overview?.runs.map((run) => run.id), ["other"]);
    if (operation === "topic") {
      const info = client.getQueryData<SessionView>(["session", sent.sessionId, "info"]);
      assert.equal(info?.root?.status, "completed");
    }
    client.clear();
  }
});

test("seedSentRunInCaches bootstraps initial chat cache when sending from a draft chat", () => {
  const client = createQueryClient();
  client.setQueryData<Overview>(["overview"], {
    agents: [],
    projects: [],
    chats: [],
    conversations: [],
    runs: [],
    requests: [],
  });
  const run = makeRun({ chatId: "chat-brand-new", sessionId: "sess-new-topic" });
  seedSentRunInCaches(client, {
    run,
    agentId: "agent-1",
    scope: { roots: [{ id: "root", path: "/repo" }], primaryRootId: "root" },
    isNewChat: true,
  });

  const overview = client.getQueryData<Overview>(["overview"]);
  assert.equal(overview?.chats.length, 1);
  assert.equal(overview?.chats[0].id, "chat-brand-new");
  assert.equal(overview?.conversations.length, 1);

  const chat = client.getQueryData<InfiniteData<ChatView>>([
    "chat",
    "chat-brand-new",
  ]);
  assert.equal(chat?.pages[0].entries.length, 1);
  assert.equal(chat?.pages[0].entries[0].kind, "topic");
  assert.equal(
    client.getQueryState(["chat", "chat-brand-new"])?.isInvalidated,
    true,
  );
  client.clear();
});

test("runSendKey stays identical across optimistic and confirmed server runs", () => {
  const optimistic = makeRun({
    id: optimisticRunId("cmd-abc"),
    commandId: "cmd-abc",
    operation: "reply",
  });
  const confirmed = makeRun({
    id: "run-server-99",
    commandId: "cmd-abc",
    operation: "reply",
  });
  assert.equal(runSendKey(optimistic), "cmd:cmd-abc");
  assert.equal(runSendKey(confirmed), "cmd:cmd-abc");
  assert.equal(runSendKey(makeRun({ id: "run-legacy-1" })), "run-legacy-1");
});

test("appendRunToSessionRuns replaces only the matching commandId optimistic run when prompts match", () => {
  const opt1 = makeRun({
    id: optimisticRunId("cmd-1"),
    commandId: "cmd-1",
    sessionId: "sess-dup",
    input: "continue",
    sequence: 10,
    operation: "reply",
  });
  const opt2 = makeRun({
    id: optimisticRunId("cmd-2"),
    commandId: "cmd-2",
    sessionId: "sess-dup",
    input: "continue",
    sequence: 11,
    operation: "reply",
  });
  const history: InfiniteData<SessionRuns> = {
    pages: [{ runs: [opt1, opt2], cursor: 0 }],
    pageParams: [{ before: 0 }],
  };
  const real1 = makeRun({
    id: "run-real-1",
    commandId: "cmd-1",
    sessionId: "sess-dup",
    input: "continue",
    sequence: 10,
    operation: "reply",
  });
  const next = appendRunToSessionRuns(history, real1);
  assert.ok(next);
  assert.deepEqual(
    next.pages[0].runs.map((r) => r.id),
    ["run-real-1", opt2.id],
  );
});

test("reconcileChatViewTailPage and reconcileSessionRunsTailPage preserve optimistic and post-request live runs", () => {
  const requestedAt = 1_700_000_000_000;
  const oldRun = makeRun({
    id: "run-old",
    chatId: "chat-fence",
    sessionId: "sess-fence",
    operation: "main",
    sequence: 1,
    createdAt: new Date(requestedAt - 60_000).toISOString(),
  });
  const optRun = makeRun({
    id: optimisticRunId("cmd-fence"),
    commandId: "cmd-fence",
    chatId: "chat-fence",
    sessionId: "sess-fence",
    operation: "main",
    sequence: 2,
    createdAt: new Date(requestedAt + 100).toISOString(),
  });
  const liveRun = makeRun({
    id: "run-live-newer",
    chatId: "chat-fence",
    sessionId: "sess-fence",
    operation: "main",
    sequence: 3,
    createdAt: new Date(requestedAt + 200).toISOString(),
  });
  markLiveChatWrite("chat-fence", requestedAt + 200);
  markLiveSessionWrite("sess-fence", requestedAt + 200);

  const session: Session = {
    id: "sess-fence",
    chatId: "chat-fence",
    agentId: "agent-1",
    kind: "main",
    nativeId: "",
    selection: { provider: "p1", model: "m1" },
    roots: [],
    primaryRootId: "",
    createdAt: oldRun.createdAt,
  };
  const existingChat: InfiniteData<ChatView> = {
    pages: [
      {
        chat: {
          id: "chat-fence",
          agentId: "agent-1",
          title: "Fence",
          source: "user",
          createdAt: oldRun.createdAt,
          updatedAt: liveRun.createdAt,
        },
        sessions: [session],
        entries: [
          { sessionId: "sess-fence", runId: oldRun.id, kind: "main", sequence: 1, replyCount: 0 },
          { sessionId: "sess-fence", runId: optRun.id, kind: "main", sequence: 2, replyCount: 0 },
          { sessionId: "sess-fence", runId: liveRun.id, kind: "main", sequence: 3, replyCount: 0 },
        ],
        runs: [oldRun, optRun, liveRun],
        requests: [],
        cursor: 0,
        hasMore: false,
      },
    ],
    pageParams: [{ before: 0 }],
  };
  const staleIncomingChat: ChatView = {
    chat: existingChat.pages[0].chat,
    sessions: [session],
    entries: [
      { sessionId: "sess-fence", runId: oldRun.id, kind: "main", sequence: 1, replyCount: 0 },
    ],
    runs: [oldRun],
    requests: [],
    cursor: 0,
    hasMore: false,
  };
  const reconciledChat = reconcileChatViewTailPage(
    existingChat,
    staleIncomingChat,
    requestedAt,
  );
  assert.deepEqual(
    reconciledChat.runs.map((r) => r.id),
    [oldRun.id, optRun.id, liveRun.id],
  );

  const existingSession: InfiniteData<SessionRuns> = {
    pages: [{ runs: [oldRun, optRun, liveRun], cursor: 0 }],
    pageParams: [{ before: 0 }],
  };
  const reconciledSession = reconcileSessionRunsTailPage(
    "sess-fence",
    existingSession,
    { runs: [oldRun], cursor: 0 },
    requestedAt,
  );
  assert.deepEqual(
    reconciledSession.runs.map((r) => r.id),
    [oldRun.id, optRun.id, liveRun.id],
  );
});
