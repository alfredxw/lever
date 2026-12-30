import assert from "node:assert/strict";
import { test } from "node:test";
import { QueryObserver } from "@tanstack/react-query";
import {
  api,
  bindMobileNodeRequests,
  connectEvents,
  createQueryClient,
  queryClient,
  resolveHttpMethod,
} from "../src/api/client.ts";
import { peerApi, type PeerNodeConfig } from "../src/api/peerTransport.ts";
import {
  setRealtimeSubscribeOverride,
  type ChannelHandlers,
} from "../src/api/realtime.ts";
import {
  agentNoticeConversationKey,
  createAgentNotificationTracker,
  observeAgentNotifications,
  shouldShowInAppNotice,
  type AgentNotice,
} from "../src/features/agents/desktopNotifications.ts";
import type {
  Event,
  Overview,
  Run,
  SessionRuns,
} from "../src/api/types.gen.ts";

function mockRunStream(onEvent?: (event: Event) => void) {
  const subs = new Map<string, Set<ChannelHandlers<unknown>>>();
  setRealtimeSubscribeOverride((_wsPath, channel, handlers) => {
    let set = subs.get(channel);
    if (!set) {
      set = new Set();
      subs.set(channel, set);
    }
    set.add(handlers);
    return () => {
      set?.delete(handlers);
    };
  });
  const close = connectEvents(1, onEvent);
  return {
    send(event: Event, _name?: string) {
      const target =
        subs.get("local:overview") ??
        subs.values().next().value;
      assert.ok(target && target.size > 0);
      for (const h of target) {
        h.onMessage(event);
      }
    },
    close() {
      close();
      queryClient.clear();
      setRealtimeSubscribeOverride(null);
    },
  };
}

const run: Run = {
  id: "run",
  agentId: "agent",
  chatId: "chat",
  sessionId: "session",
  sequence: 1,
  input: "Latest request",
  status: "running",
  createdAt: "2026-11-06T00:00:00Z",
  selection: { provider: "codex", model: "", effort: "", fast: false },
  attachments: [],
  items: [],
  handoff: false,
};

test("local and two peers receive concurrent updates for identical session IDs", () => {
  const channels = new Map<string, ChannelHandlers<unknown>>();
  setRealtimeSubscribeOverride((_path, channel, handlers) => {
    channels.set(channel, handlers);
    return () => channels.delete(channel);
  });
  const key = ["session", run.sessionId, "runs", 12];
  const clients = ["local", "mac", "linux"].map((nodeId) => {
    const client = createQueryClient();
    const peer = nodeId === "local" ? null : { nodeId, spaceId: "" } as PeerNodeConfig;
    client.setQueryData(key, {
      pages: [{ runs: [{ ...run, items: [{ id: "answer", kind: "text", text: "a", status: "running" }] }] }],
      pageParams: [0],
    });
    const close = connectEvents(0, undefined, { client, peer });
    return { client, close, nodeId };
  });
  try {
    for (const { nodeId } of clients) {
      const prefix = nodeId === "local" ? "local" : "node:" + nodeId;
      channels.get(prefix + ":overview")!.onMessage({
        type: "run-progress", sequence: 0, runId: run.id, sessionId: run.sessionId,
        chatId: run.chatId, progress: { id: "answer", kind: "text", base: "a", append: nodeId, rev: nodeId === "local" ? 42 : 1 },
      });
    }
    for (const { nodeId, client } of clients) {
      const data = client.getQueryData<{ pages: SessionRuns[] }>(key)!;
      assert.equal(data.pages[0].runs[0].items[0].text, "a" + nodeId);
    }
  } finally {
    for (const { close, client } of clients) {
      close();
      client.clear();
    }
    setRealtimeSubscribeOverride(null);
  }
  assert.equal(channels.size, 0);
});

test("cursorless frames patch loaded text without advancing history or notifying", () => {
  const notifications: Event[] = [];
  const stream = mockRunStream((event) => notifications.push(event));
  const key = ["session", run.sessionId, "runs", 12];
  const active = {
    ...run,
    items: [{ id: "answer", kind: "text", title: "", status: "running", text: "a" }],
  };
  const frame = {
    type: "run-progress",
    sequence: 0,
    runId: run.id,
    sessionId: run.sessionId,
    chatId: run.chatId,
    progress: { id: "answer", kind: "text", base: "a", append: "bc" },
  };
  const page = () => queryClient.getQueryData<{ pages: SessionRuns[] }>(key)!.pages[0];
  queryClient.setQueryData(key, {
    pages: [{ runs: [active], cursor: 12 }],
    pageParams: [0],
  });
  try {
    stream.send(frame, "run-progress");
    assert.equal(page().runs[0].items[0].text, "abc");
    assert.equal(page().cursor, 12);
    assert.equal(queryClient.getQueryState(["run", run.id]), undefined);
    const final = { ...active, status: "completed" };
    stream.send({ type: "run", sequence: 13, run: final });
    stream.send(frame, "run-progress");
    assert.equal(page().runs[0].items[0].text, "a");
    assert.deepEqual(notifications.map((event) => event.sequence), [13]);
  } finally {
    stream.close();
  }
});

test("a delayed progress frame cannot replace a newer frame in the same render batch", () => {
  const stream = mockRunStream();
  const key = ["run", run.id];
  queryClient.setQueryData(key, {
    ...run,
    items: [{ id: "cmd", kind: "tool", text: "", status: "running" }],
  });
  const { requestAnimationFrame, cancelAnimationFrame } = globalThis;
  let render: FrameRequestCallback | undefined;
  globalThis.requestAnimationFrame = (callback) => {
    render = callback;
    return 1;
  };
  globalThis.cancelAnimationFrame = () => {};
  try {
    const send = (rev: number, text: string) => stream.send({
      type: "run-progress", sequence: 0, runId: run.id, chatId: run.chatId,
      sessionId: run.sessionId, progress: { id: "cmd", kind: "tool", rev, text },
    });
    send(3, "一二");
    send(2, "一");
    render!(0);
    assert.equal(queryClient.getQueryData<Run>(key)?.items[0].text, "一二");
    send(5, "一二");
    render!(0);
    send(4, "old");
    render!(0);
    assert.equal(queryClient.getQueryData<Run>(key)?.items[0].text, "一二");
  } finally {
    globalThis.requestAnimationFrame = requestAnimationFrame;
    globalThis.cancelAnimationFrame = cancelAnimationFrame;
    stream.close();
  }
});

test("quiet successes suppress desktop alerts while attention and foreground results are delivered once", () => {
  const kinds: string[] = [];
  const observe = observeAgentNotifications((notice) =>
    kinds.push(notice.kind),
  );
  const conversation = {
    id: "session",
    chatId: "chat",
    agentId: "agent",
    kind: "main",
    title: "Chat",
    messageAt: "",
    unreadSequence: 0,
  };
  function result(
    id: string,
    status: string,
    quiet: boolean,
    quietFailure = false,
    customNotified = false,
  ) {
    observe({
      sequence: 1,
      type: "run",
      conversation,
      run: { ...run, id, status, quiet, quietFailure, customNotified },
    });
  }
  result("routine", "completed", true);
  result("custom-done", "completed", false, false, true);
  result("custom-fail", "failed", false, false, true);
  result("delegated-fail", "failed", true, true);
  result("problem", "unknown", true);
  result("problem", "failed", true);
  result("problem", "failed", true);
  result("manual", "completed", false);
  observe({
    sequence: 2,
    type: "request",
    conversation,
    request: {
      id: "ask",
      runId: "routine",
      chatId: "chat",
      sessionId: "session",
      status: "pending",
      kind: "input",
      title: "Input",
      detail: "",
      questions: [],
    },
  });
  assert.deepEqual(kinds, ["failed", "unknown", "failed", "completed", "input"]);

  assert.equal(
    shouldShowInAppNotice(
      { kind: "input" },
      { windowFocused: true, conversationVisible: false, desktopNotifications: false },
    ),
    true,
  );
  assert.equal(
    shouldShowInAppNotice(
      { kind: "approval" },
      { windowFocused: true, conversationVisible: true, desktopNotifications: true },
    ),
    false,
  );
  assert.equal(
    shouldShowInAppNotice(
      { kind: "completed" },
      { windowFocused: true, conversationVisible: false, desktopNotifications: false },
    ),
    false,
  );
  assert.equal(
    shouldShowInAppNotice(
      { kind: "completed" },
      { windowFocused: true, conversationVisible: false, desktopNotifications: true },
    ),
    true,
  );
  assert.equal(
    shouldShowInAppNotice(
      { kind: "input" },
      { windowFocused: false, conversationVisible: false, desktopNotifications: true },
    ),
    false,
  );
  assert.equal(
    agentNoticeConversationKey({ kind: "chat", chatId: "c1" }),
    "c1:main",
  );
  assert.equal(
    agentNoticeConversationKey({ kind: "chat", chatId: "c1", topicId: "t1" }),
    "c1:t1",
  );
});

test("a completion keeps its sidebar result when an older overview fetch is cancelled", async () => {
  const stream = mockRunStream();
  const overview: Overview = {
    cursor: 1,
    agents: [],
    chats: [
      {
        id: "chat",
        agentId: "agent",
        title: "First request",
        source: "user",
        createdAt: run.createdAt,
        updatedAt: run.createdAt,
      },
    ],
    conversations: [
      {
        id: run.sessionId,
        chatId: run.chatId,
        agentId: run.agentId,
        kind: "main",
        title: "First request",
        preview: run.input,
        messageAt: run.createdAt,
        unreadSequence: 0,
      },
    ],
    runs: [run],
    requests: [],
    dataDir: "",
    deviceId: "local",
    deviceName: "",
    platform: "",
  };
  queryClient.setQueryData(["overview"], overview);
  try {
    let resolveSnapshot!: (value: Overview) => void;
    const pending = queryClient
      .fetchQuery({
        queryKey: ["overview"],
        staleTime: 0,
        queryFn: () =>
          new Promise<Overview>((resolve) => {
            resolveSnapshot = resolve;
          }),
      })
      .catch(() => undefined);
    const event: Event = {
      type: "run",
      sequence: 2,
      chatId: run.chatId,
      run: { ...run, status: "completed", finishedAt: "2026-11-06T00:00:01Z" },
      conversation: {
        ...overview.conversations[0],
        preview: "Latest reply",
        messageAt: "2026-11-06T00:00:01Z",
        unreadSequence: 2,
      },
    };
    stream.send(event);
    resolveSnapshot(overview);
    await pending;
    const current = queryClient.getQueryData<Overview>(["overview"])!;
    assert.deepEqual(current.conversations[0], event.conversation);
    assert.deepEqual(current.runs, []);
  } finally {
    stream.close();
  }
});

test("a streamed run updates its loaded page and leaves unseen history invalidated", async () => {
  const stream = mockRunStream();
  const key = ["session", run.sessionId, "runs", 12];
  const older = { runs: [{ ...run, id: "older" }], cursor: 1 };
  const history = {
    pages: [{ runs: [run], cursor: 2 }, older],
    pageParams: [0, 2],
  };
  queryClient.setQueryData(key, history);
  try {
    const changed = {
      ...run,
      items: [
        {
          id: "answer",
          kind: "text",
          text: "Streaming",
          title: "",
          status: "running",
        },
      ],
    };
    stream.send({ type: "run", sequence: 3, run: changed });
    const updated = queryClient.getQueryData<{ pages: SessionRuns[] }>(key)!;
    assert.deepEqual(updated.pages[0].runs, [changed]);
    assert.equal(updated.pages[1], older);
    await queryClient.invalidateQueries({ queryKey: key, refetchType: "none" });
    stream.send({ type: "run", sequence: 4, run: { ...run, id: "new" } });
    assert.equal(queryClient.getQueryData(key), updated);
    assert.equal(queryClient.getQueryState(key)?.isInvalidated, true);
  } finally {
    stream.close();
  }
});

test("a read receipt advances only its session without refetching message pages", () => {
  const stream = mockRunStream();
  const conversation = {
    nodeId: "local",
    id: run.sessionId,
    chatId: run.chatId,
    agentId: run.agentId,
    kind: "topic",
    title: "",
    messageAt: "",
    unreadSequence: 7,
    readSequence: 1,
  };
  const key = ["overview"];
  const historyKey = ["chat", run.chatId];
  queryClient.setQueryData(
    key,
    { conversations: [conversation] },
    { updatedAt: 10 },
  );
  queryClient.setQueryData(historyKey, { pages: [], pageParams: [] });
  try {
    const receipt = {
      type: "conversation-read",
      sessionId: run.sessionId,
      chatId: run.chatId,
      nodeId: "local",
      sequence: 10,
      readSequence: 7,
    };
    stream.send(receipt);
    stream.send({ ...receipt, readSequence: 3 });
    assert.equal(
      queryClient.getQueryData<Overview>(key)?.conversations[0].readSequence,
      7,
    );
    assert.equal(queryClient.getQueryState(key)?.dataUpdatedAt, 10);
    assert.equal(queryClient.getQueryState(key)?.isInvalidated, false);
    stream.send({ ...receipt, nodeId: "other" });
    assert.equal(queryClient.getQueryState(key)?.isInvalidated, true);
    assert.equal(queryClient.getQueryState(historyKey)?.isInvalidated, false);
  } finally {
    stream.close();
  }
});

test("provider-usage events invalidate usage queries independently of providers and overview", () => {
  const stream = mockRunStream();
  queryClient.setQueryData(["overview"], { cursor: 1 });
  queryClient.setQueryData(["providers"], []);
  queryClient.setQueryData(["provider-usage", "codex"], { windows: [] });
  try {
    stream.send({ type: "providers", sequence: 2 });
    assert.equal(
      queryClient.getQueryState(["providers"])?.isInvalidated,
      true,
    );
    assert.equal(
      queryClient.getQueryState(["provider-usage", "codex"])?.isInvalidated,
      false,
    );

    queryClient.setQueryData(["overview"], { cursor: 2 });
    stream.send({ type: "provider-usage", sequence: 3 });
    assert.equal(
      queryClient.getQueryState(["provider-usage", "codex"])?.isInvalidated,
      true,
    );
    assert.equal(
      queryClient.getQueryState(["overview"])?.isInvalidated,
      false,
    );
  } finally {
    stream.close();
  }
});

test("conversation-cleared events patch overview clearedSequence in place for both clear and restore", () => {
  const stream = mockRunStream();
  const conversation = {
    nodeId: "local",
    id: run.sessionId,
    chatId: run.chatId,
    agentId: run.agentId,
    kind: "topic",
    title: "",
    messageAt: "",
    unreadSequence: 7,
    readSequence: 7,
    clearedSequence: 0,
  };
  const key = ["overview"];
  const historyKey = ["chat", run.chatId];
  queryClient.setQueryData(
    key,
    { conversations: [conversation] },
    { updatedAt: 10 },
  );
  queryClient.setQueryData(historyKey, { pages: [], pageParams: [] });
  try {
    stream.send({
      type: "conversation-cleared",
      sessionId: run.sessionId,
      chatId: run.chatId,
      nodeId: "local",
      sequence: 11,
      clearedSequence: 7,
    });
    assert.equal(
      queryClient.getQueryData<Overview>(key)?.conversations[0].clearedSequence,
      7,
    );
    assert.equal(queryClient.getQueryState(key)?.isInvalidated, true);
    assert.equal(queryClient.getQueryState(historyKey)?.isInvalidated, false);

    // Reset invalidated flag and test restore (clearedSequence = 0).
    queryClient.setQueryData(
      key,
      { conversations: [{ ...conversation, clearedSequence: 7 }] },
      { updatedAt: 20 },
    );
    stream.send({
      type: "conversation-cleared",
      sessionId: run.sessionId,
      chatId: run.chatId,
      nodeId: "local",
      sequence: 12,
      clearedSequence: 0,
    });
    assert.equal(
      queryClient.getQueryData<Overview>(key)?.conversations[0].clearedSequence,
      0,
    );
  } finally {
    stream.close();
  }
});

test("peerApi POST /sessions/cleared syncs to node when online and skips when offline", async () => {
  const receipt = { rejected: [{ sessionId: "sess-1", reason: "new_activity" }] };
  const calls: { path: string; body: unknown; method: string }[] = [];
  const rawRequest = async <T,>(
    path: string,
    body?: unknown,
    method = "GET",
  ): Promise<T> => {
    calls.push({ path, body, method });
    return receipt as T;
  };
  const onlinePeer: PeerNodeConfig = {
    nodeId: "node-1",
    spaceId: "node-1",
    node: {
      nodeId: "node-1",
      name: "Mac",
      platform: "darwin",
      online: true,
      accessLevel: "workspace",
      features: ["peer_v1"],
      protocolVersion: 1,
      minCompatibleProtocol: 1,
    },
  };
  const items = [{ sessionId: "sess-1", sequence: 42 }];
  const result = await peerApi(
    onlinePeer,
    "/sessions/cleared",
    { items },
    "POST",
    undefined,
    rawRequest,
    queryClient,
  );
  assert.deepEqual(result, receipt);
  assert.deepEqual(
    calls.map((c) => c.path),
    ["/nodes/node-1/sessions/cleared"],
  );
  assert.deepEqual(calls[0].body, { items });

  calls.length = 0;
  const offlinePeer: PeerNodeConfig = {
    ...onlinePeer,
    node: { ...onlinePeer.node, online: false },
  };
  await peerApi(
    offlinePeer,
    "/sessions/cleared",
    { items },
    "POST",
    undefined,
    rawRequest,
    queryClient,
  );
  assert.deepEqual(calls, []);
});

test("exact (nodeId, epoch, sequence) dedup keeps out-of-order sibling signals and resets cleanly on reset/epoch rollover", () => {
  const received: Event[] = [];
  const stream = mockRunStream((event) => received.push(event));
  try {
    // Full run event at sequence 50 under epoch ep-1.
    stream.send({ type: "run", sequence: 50, epoch: "ep-1", chatId: "chat", run });
    // Exact duplicate signal-only delivery for sequence 50 in the same epoch must be deduplicated.
    stream.send({ type: "run", sequence: 50, epoch: "ep-1", chatId: "chat", runId: run.id, runStatus: "running" });
    // Older-sequence sibling signals arriving out of order from overview/works must NOT be dropped.
    stream.send({ type: "conversation-read", sequence: 40, epoch: "ep-1", chatId: "chat" });
    stream.send({ type: "conversation-title", sequence: 41, epoch: "ep-1", chatId: "chat" });
    stream.send({ type: "session-evidences", sequence: 42, epoch: "ep-1", chatId: "chat" });
    stream.send({ type: "session-pr", sequence: 43, epoch: "ep-1", chatId: "chat" });
    stream.send({ type: "issues", sequence: 44, epoch: "ep-1" });
    stream.send({ type: "automations", sequence: 45, epoch: "ep-1" });
    stream.send({ type: "task-note", sequence: 46, epoch: "ep-1", taskNoteId: "n1" });
    // Duplicate delivery of one of those signals is deduplicated.
    stream.send({ type: "conversation-read", sequence: 40, epoch: "ep-1", chatId: "chat" });
    assert.deepEqual(received.map((e) => `${e.type}:${e.sequence}`), [
      "run:50",
      "conversation-read:40",
      "conversation-title:41",
      "session-evidences:42",
      "session-pr:43",
      "issues:44",
      "automations:45",
      "task-note:46",
    ]);

    // A reset clears exact dedup caches so a re-issued sequence 50 is delivered again.
    stream.send({ type: "reset", sequence: 1, epoch: "ep-1", chatId: "chat" });
    stream.send({ type: "conversation-read", sequence: 50, epoch: "ep-1", chatId: "chat" });
    assert.equal(received.at(-1)?.type, "conversation-read");
    assert.equal(received.at(-1)?.sequence, 50);

    // Epoch rollover without an explicit reset clears old epoch entries.
    stream.send({ type: "run", sequence: 80, epoch: "ep-1", chatId: "chat", run });
    stream.send({ type: "queue", sequence: 80, epoch: "ep-2", chatId: "chat" });
    assert.equal(received.at(-1)?.type, "queue");
    assert.equal(received.at(-1)?.sequence, 80);
  } finally {
    stream.close();
  }
});

test("api() and rawApi() preserve explicit DELETE/POST/PUT/PATCH methods when body is undefined", async () => {
  assert.equal(resolveHttpMethod(undefined), "GET");
  assert.equal(resolveHttpMethod({ ok: true }), "POST");
  assert.equal(resolveHttpMethod(undefined, "DELETE"), "DELETE");
  assert.equal(resolveHttpMethod(undefined, "POST"), "POST");
  assert.equal(resolveHttpMethod(undefined, "PUT"), "PUT");
  assert.equal(resolveHttpMethod(undefined, "PATCH"), "PATCH");

  const originalFetch = globalThis.fetch;
  const seen: { url: string; method?: string; body?: unknown; headers?: unknown }[] = [];
  globalThis.fetch = (async (url: string | URL | Request, init?: RequestInit) => {
    seen.push({
      url: String(url),
      method: init?.method,
      body: init?.body,
      headers: init?.headers,
    });
    return new Response(JSON.stringify({ ok: true }), {
      status: 200,
      headers: { "Content-Type": "application/json" },
    });
  }) as typeof fetch;

  const mobileSeen: { path: string; method: string; body: unknown }[] = [];
  try {
    await api("/overview");
    await api("/pair", { token: "t" });
    await api("/mcp-servers/srv-1", undefined, "DELETE");
    await api("/runs/run-1/stop", undefined, "POST");
    await api("/plugins/p1/storage?all=true", undefined, "DELETE");

    assert.deepEqual(seen, [
      { url: "/api/overview", method: "GET", body: undefined, headers: undefined },
      {
        url: "/api/pair",
        method: "POST",
        body: JSON.stringify({ token: "t" }),
        headers: { "Content-Type": "application/json" },
      },
      { url: "/api/mcp-servers/srv-1", method: "DELETE", body: undefined, headers: undefined },
      { url: "/api/runs/run-1/stop", method: "POST", body: undefined, headers: undefined },
      {
        url: "/api/plugins/p1/storage?all=true",
        method: "DELETE",
        body: undefined,
        headers: undefined,
      },
    ]);

    bindMobileNodeRequests(async <T,>(path: string, method: string, body?: unknown) => {
      mobileSeen.push({ path, method, body });
      return { ok: true } as T;
    });
    await api("/nodes/n1/mcp-servers/playwright", undefined, "DELETE");
    await api("/nodes/n1/overview");
    assert.deepEqual(mobileSeen, [
      { path: "/api/nodes/n1/mcp-servers/playwright", method: "DELETE", body: undefined },
      { path: "/api/nodes/n1/overview", method: "GET", body: undefined },
    ]);
  } finally {
    bindMobileNodeRequests(undefined as unknown as Parameters<typeof bindMobileNodeRequests>[0]);
    globalThis.fetch = originalFetch;
  }
});

test("peerApi aligns explicit verbs, unified paths, bare Run, and overview pending requests", async () => {
  queryClient.clear();
  const calls: { path: string; body: unknown; method?: string }[] = [];
  const rawRequest = async <T,>(
    path: string,
    body?: unknown,
    method?: string,
  ): Promise<T> => {
    calls.push({ path, body, method });
    if (path.startsWith("/nodes/node-1/overview?")) {
      return {
        node: peer.node,
        agents: [],
        chats: [],
        conversations: [],
        runs: [],
        requests: calls.length === 1
          ? [
              {
                id: "req-1",
                runId: "run-1",
                chatId: "chat-1",
                sessionId: "sess-1",
                kind: "approval",
                status: "pending",
                title: "Approve",
              },
            ]
          : [],
        cursor: calls.length,
      } as T;
    }
    if (path === "/nodes/node-1/runs/run-1?toolOutput=lazy") {
      return { ...run, id: "run-1", items: [{ id: "m1", kind: "text", status: "completed", text: "hi" }] } as T;
    }
    return { ok: true } as T;
  };
  const peer: PeerNodeConfig = {
    nodeId: "node-1",
    spaceId: "space-1",
    node: {
      nodeId: "node-1",
      name: "Mac",
      platform: "darwin",
      online: true,
      accessLevel: "admin",
      features: ["peer_v1", "agent_manage_v1"],
      protocolVersion: 1,
      minCompatibleProtocol: 1,
    },
  };
  try {
    const firstOv = await peerApi<Overview>(peer, "/overview", undefined, "GET", undefined, rawRequest, queryClient);
    assert.deepEqual(firstOv.requests.map((r) => r.id), ["req-1"]);
    queryClient.setQueryData(["overview"], firstOv);

    // Subsequent overview with empty requests must clear resolved requests instead of preserving stale ones.
    const secondOv = await peerApi<Overview>(peer, "/overview", undefined, "GET", undefined, rawRequest, queryClient);
    assert.deepEqual(secondOv.requests, []);

    const fetchedRun = await peerApi<Run>(peer, "/runs/run-1?toolOutput=lazy", undefined, "GET", undefined, rawRequest, queryClient);
    assert.equal(fetchedRun.id, "run-1");
    assert.equal(fetchedRun.items.length, 1);

    calls.length = 0;
    await peerApi(peer, "/sessions/s1/evidences?key=pr", undefined, "DELETE", undefined, rawRequest, queryClient);
    await peerApi(peer, "/runs/run-1/stop", undefined, "POST", undefined, rawRequest, queryClient);
    await peerApi(peer, "/sessions/read", { items: [] }, "POST", undefined, rawRequest, queryClient);
    await peerApi(peer, "/sessions/pinned", { items: [] }, "POST", undefined, rawRequest, queryClient);
    await peerApi(peer, "/settings/starred-models", { codex: ["gpt-5.4"] }, "PUT", undefined, rawRequest, queryClient);

    assert.equal(calls[0].path, "/nodes/node-1/sessions/s1/evidences?key=pr");
    assert.equal(calls[0].method, "DELETE");
    assert.equal(calls[1].path, "/nodes/node-1/runs/run-1/stop");
    assert.equal(calls[1].method, "POST");
    assert.equal(typeof (calls[1].body as { commandId?: string }).commandId, "string");
    assert.equal(calls[2].path, "/nodes/node-1/sessions/read");
    assert.equal(calls[2].method, "POST");
    assert.equal(calls[3].path, "/nodes/node-1/sessions/pinned");
    assert.equal(calls[3].method, "POST");
    assert.equal(calls[4].path, "/nodes/node-1/settings/starred-models");
    assert.equal(calls[4].method, "PUT");
  } finally {
    queryClient.clear();
  }
});

test("in-place history patches keep invalidated cache stale and preserve updatedAt", async () => {
  const stream = mockRunStream();
  const key = ["session", run.sessionId, "runs", 12];
  const activeRun: Run = {
    ...run,
    status: "waiting_user",
    items: [{ id: "answer", kind: "text", title: "", status: "running", text: "a" }],
  };
  queryClient.setQueryData(
    key,
    { pages: [{ runs: [activeRun], requests: [], cursor: 12 }], pageParams: [0] },
    { updatedAt: 100 },
  );
  try {
    await queryClient.invalidateQueries({ queryKey: key, refetchType: "none" });
    assert.equal(queryClient.getQueryState(key)?.isInvalidated, true);

    stream.send({
      type: "request",
      sequence: 14,
      chatId: run.chatId,
      request: {
        id: "req-1",
        runId: run.id,
        chatId: run.chatId,
        sessionId: run.sessionId,
        kind: "question",
        title: "Choose scope",
        status: "answered",
        questions: [],
      },
    });
    assert.equal(queryClient.getQueryState(key)?.isInvalidated, true);
    assert.equal(queryClient.getQueryState(key)?.dataUpdatedAt, 100);

    stream.send({
      type: "run",
      sequence: 15,
      chatId: run.chatId,
      run: { ...activeRun, status: "running" },
    });
    assert.equal(queryClient.getQueryState(key)?.isInvalidated, true);
    assert.equal(queryClient.getQueryState(key)?.dataUpdatedAt, 100);

    stream.send({
      type: "run-progress",
      sequence: 0,
      runId: run.id,
      sessionId: run.sessionId,
      chatId: run.chatId,
      progress: { id: "answer", kind: "text", base: "a", append: "bc" },
    });
    const page = queryClient.getQueryData<{ pages: SessionRuns[] }>(key)!.pages[0];
    assert.equal(page.requests?.[0]?.status, "answered");
    assert.equal(page.runs[0].status, "running");
    assert.equal(page.runs[0].items[0].text, "abc");
    assert.equal(page.cursor, 12);
    assert.equal(queryClient.getQueryState(key)?.isInvalidated, true);
    assert.equal(queryClient.getQueryState(key)?.dataUpdatedAt, 100);
  } finally {
    stream.close();
  }
});

test("signal-only request and unread run events invalidate lagging session history", () => {
  const stream = mockRunStream();
  const sessionKey = ["session", run.sessionId, "runs", 12];
  const chatKey = ["chat", run.chatId];
  const topicsKey = ["agent-topics", run.agentId];
  const baseConversation = {
    id: run.sessionId,
    chatId: run.chatId,
    agentId: run.agentId,
    kind: "topic" as const,
    title: "Daily debt check",
    messageAt: "",
    unreadSequence: 10,
  };
  queryClient.setQueryData(["overview"], {
    conversations: [baseConversation],
    runs: [],
    requests: [],
  });
  queryClient.setQueryData(sessionKey, {
    pages: [{ runs: [run], cursor: 10 }],
    pageParams: [0],
  });
  queryClient.setQueryData(chatKey, {
    pages: [{ entries: [], sessions: [], runs: [], cursor: 10 }],
    pageParams: [0],
  });
  queryClient.setQueryData(topicsKey, {
    pages: [{ entries: [], sessions: [], runs: [], cursor: 10 }],
    pageParams: [0],
  });
  try {
    // 1. Signal-only request event with empty sessionId falls back to conversation.id.
    stream.send({
      type: "request",
      sequence: 20,
      chatId: run.chatId,
      sessionId: "",
      requestId: "req-1",
      conversation: { ...baseConversation, unreadSequence: 20 },
    });
    assert.equal(queryClient.getQueryState(sessionKey)?.isInvalidated, true);
    assert.equal(queryClient.getQueryState(chatKey)?.isInvalidated, true);

    // 2. Signal-only run event advancing unreadSequence invalidates topic, chat, and agent-topics.
    queryClient.setQueryData(sessionKey, {
      pages: [{ runs: [run], cursor: 20 }],
      pageParams: [0],
    });
    queryClient.setQueryData(chatKey, {
      pages: [{ entries: [], sessions: [], runs: [], cursor: 20 }],
      pageParams: [0],
    });
    queryClient.setQueryData(topicsKey, {
      pages: [{ entries: [], sessions: [], runs: [], cursor: 20 }],
      pageParams: [0],
    });
    stream.send({
      type: "run",
      sequence: 30,
      chatId: run.chatId,
      sessionId: run.sessionId,
      runId: run.id,
      conversation: { ...baseConversation, unreadSequence: 30 },
    });
    assert.equal(queryClient.getQueryState(sessionKey)?.isInvalidated, true);
    assert.equal(queryClient.getQueryState(chatKey)?.isInvalidated, true);
    assert.equal(queryClient.getQueryState(topicsKey)?.isInvalidated, true);

    // 3. Even when overview already holds unreadSequence=30, an idle lagging page is invalidated.
    queryClient.setQueryData(sessionKey, {
      pages: [{ runs: [run], cursor: 20 }],
      pageParams: [0],
    });
    stream.send({
      type: "run",
      sequence: 31,
      chatId: run.chatId,
      sessionId: run.sessionId,
      runId: run.id,
      conversation: { ...baseConversation, unreadSequence: 30 },
    });
    assert.equal(queryClient.getQueryState(sessionKey)?.isInvalidated, true);

    // 4. Full request event advancing unreadSequence invalidates cached session history.
    queryClient.setQueryData(sessionKey, {
      pages: [{ runs: [run], cursor: 31 }],
      pageParams: [0],
    });
    stream.send({
      type: "request",
      sequence: 40,
      chatId: run.chatId,
      sessionId: run.sessionId,
      request: {
        id: "req-2",
        runId: run.id,
        chatId: run.chatId,
        sessionId: run.sessionId,
        kind: "question",
        title: "Next question",
        status: "pending",
        questions: [],
      },
      conversation: { ...baseConversation, unreadSequence: 40 },
    });
    assert.equal(queryClient.getQueryState(sessionKey)?.isInvalidated, true);
  } finally {
    stream.close();
  }
});

test("steady-state background run signals skip overview invalidation while status changes still invalidate", () => {
  const stream = mockRunStream();
  const baseConversation = {
    id: run.sessionId,
    chatId: run.chatId,
    agentId: run.agentId,
    kind: "main" as const,
    title: "Background chat",
    preview: "step 1",
    messageAt: "2026-11-06T00:00:01Z",
    unreadSequence: 10,
  };
  queryClient.setQueryData(["overview"], {
    conversations: [baseConversation],
    runs: [{ ...run, status: "running", canPause: false }],
    requests: [],
  });
  try {
    // Same status, no waiting, same canPause: updates conversation preview without invalidating overview.
    stream.send({
      type: "run",
      sequence: 50,
      chatId: run.chatId,
      sessionId: run.sessionId,
      runId: run.id,
      runStatus: "running",
      runCanPause: false,
      conversation: { ...baseConversation, preview: "step 2", unreadSequence: 50 },
    });
    assert.equal(queryClient.getQueryState(["overview"])?.isInvalidated, false);
    assert.equal(
      queryClient.getQueryData<Overview>(["overview"])?.conversations[0]?.preview,
      "step 2",
    );

    // Same sequence delivered later as full run event is still applied (not masked by signal dedup).
    stream.send({
      type: "run",
      sequence: 50,
      chatId: run.chatId,
      sessionId: run.sessionId,
      runId: run.id,
      run: { ...run, status: "running", canPause: true },
    });
    assert.equal(
      queryClient.getQueryData<Overview>(["overview"])?.runs[0]?.canPause,
      true,
    );

    // canPause flip or terminal transition via signal invalidates overview.
    stream.send({
      type: "run",
      sequence: 51,
      chatId: run.chatId,
      sessionId: run.sessionId,
      runId: run.id,
      runStatus: "completed",
      conversation: { ...baseConversation, preview: "done", unreadSequence: 51 },
    });
    assert.equal(queryClient.getQueryState(["overview"])?.isInvalidated, true);
  } finally {
    stream.close();
  }
});

test("duplicate signal-only works events across overview and works channels run once", () => {
  const seen: Event[] = [];
  const stream = mockRunStream((event) => seen.push(event));
  try {
    const ev: Event = { type: "issues", sequence: 88, epoch: "e1" };
    stream.send(ev);
    stream.send(ev);
    assert.equal(seen.length, 1);
  } finally {
    stream.close();
  }
});

test("request event arriving before initial overview resolves refetches instead of stalling", async () => {
  const stream = mockRunStream();
  const resolvers: Array<(value: Overview) => void> = [];
  const aborted: boolean[] = [];
  const observer = new QueryObserver<Overview>(queryClient, {
    queryKey: ["overview"],
    staleTime: Infinity,
    queryFn: ({ signal }) =>
      new Promise<Overview>((resolve) => {
        const idx = resolvers.length;
        aborted.push(false);
        signal.addEventListener("abort", () => {
          aborted[idx] = true;
        });
        resolvers.push(resolve);
      }),
  });
  const unsub = observer.subscribe(() => {});
  const snapshot: Overview = {
    cursor: 5,
    agents: [],
    chats: [],
    conversations: [],
    runs: [],
    requests: [
      {
        id: "req-1",
        runId: run.id,
        chatId: run.chatId,
        sessionId: run.sessionId,
        status: "pending",
        kind: "input",
        title: "Need approval",
        detail: "",
        questions: [],
      },
    ],
    dataDir: "",
    deviceId: "local",
    deviceName: "",
    platform: "",
  };
  try {
    assert.equal(resolvers.length, 1);
    assert.equal(queryClient.getQueryData(["overview"]), undefined);

    stream.send({
      type: "request",
      sequence: 5,
      chatId: run.chatId,
      request: snapshot.requests[0],
    });

    // Wait a microtask tick for invalidateOverview(true) -> refetchQueries to kick off.
    await new Promise((resolve) => setTimeout(resolve, 10));

    assert.equal(aborted[0], true);
    assert.equal(resolvers.length, 2);

    // Resolving the stale first promise must not populate cache; resolving the second must.
    resolvers[0]({ ...snapshot, cursor: 1, requests: [] });
    resolvers[1](snapshot);
    await new Promise((resolve) => setTimeout(resolve, 10));

    const current = queryClient.getQueryData<Overview>(["overview"]);
    assert.equal(current?.cursor, 5);
    assert.equal(current?.requests.length, 1);
    assert.equal(current?.requests[0]?.id, "req-1");
  } finally {
    unsub();
    observer.destroy();
    stream.close();
  }
});

test("chat channel onGap invalidates chat, its sessions, agent-topics, and overview", () => {
  const subs = new Map<string, Set<ChannelHandlers<unknown>>>();
  setRealtimeSubscribeOverride((_wsPath, channel, handlers) => {
    let set = subs.get(channel);
    if (!set) {
      set = new Set();
      subs.set(channel, set);
    }
    set.add(handlers);
    return () => {
      set?.delete(handlers);
    };
  });

  const client = createQueryClient();
  const chatId = "chat-gap";
  const otherChatId = "chat-other";
  const topicSessionId = "sess-topic-gap";
  const otherSessionId = "sess-other";
  const agentId = "agent-gap";
  const otherAgentId = "agent-other";

  client.setQueryData(["overview"], {
    conversations: [
      { id: topicSessionId, chatId, agentId, kind: "topic", title: "Topic", messageAt: "", unreadSequence: 1 },
      { id: otherSessionId, chatId: otherChatId, agentId: otherAgentId, kind: "topic", title: "Other", messageAt: "", unreadSequence: 1 },
    ],
    chats: [{ id: chatId, agentId }, { id: otherChatId, agentId: otherAgentId }],
    runs: [],
    requests: [],
  });
  client.setQueryData(["chat", chatId], { pages: [{ runs: [], cursor: 1 }], pageParams: [0] });
  client.setQueryData(["session", topicSessionId, "runs", 12], { pages: [{ runs: [], cursor: 1 }], pageParams: [0] });
  client.setQueryData(["session", otherSessionId, "runs", 12], { pages: [{ runs: [], cursor: 1 }], pageParams: [0] });
  client.setQueryData(["agent-topics", agentId], { pages: [{ entries: [], sessions: [], runs: [], cursor: 1 }], pageParams: [0] });
  client.setQueryData(["agent-topics", otherAgentId], { pages: [{ entries: [], sessions: [], runs: [], cursor: 1 }], pageParams: [0] });

  const obs = new QueryObserver(client, {
    queryKey: ["chat", chatId],
    queryFn: async () => ({ pages: [], pageParams: [] }),
    enabled: false,
  });
  const unsubObs = obs.subscribe(() => {});
  const close = connectEvents(0, undefined, { client });
  try {
    const chatHandlers = subs.get(`local:chat:${chatId}`);
    assert.ok(chatHandlers && chatHandlers.size > 0);
    for (const h of chatHandlers) {
      h.onGap?.();
    }
    assert.equal(client.getQueryState(["chat", chatId])?.isInvalidated, true);
    assert.equal(client.getQueryState(["session", topicSessionId, "runs", 12])?.isInvalidated, true);
    assert.equal(client.getQueryState(["agent-topics", agentId])?.isInvalidated, true);
    assert.equal(client.getQueryState(["overview"])?.isInvalidated, true);
    // Unrelated chat's session and agent-topics stay intact.
    assert.equal(client.getQueryState(["session", otherSessionId, "runs", 12])?.isInvalidated, false);
    assert.equal(client.getQueryState(["agent-topics", otherAgentId])?.isInvalidated, false);
  } finally {
    unsubObs();
    obs.destroy();
    close();
    client.clear();
    setRealtimeSubscribeOverride(null);
  }
});

test("updating session info for an older topic not in overview immediately subscribes to chat and live channels", () => {
  const subs = new Map<string, Set<ChannelHandlers<unknown>>>();
  setRealtimeSubscribeOverride((_wsPath, channel, handlers) => {
    let set = subs.get(channel);
    if (!set) {
      set = new Set();
      subs.set(channel, set);
    }
    set.add(handlers);
    return () => {
      set?.delete(handlers);
    };
  });

  const client = createQueryClient();
  const sessionId = "sess-older-topic";
  const chatId = "chat-older-topic";
  client.setQueryData(["overview"], {
    conversations: [],
    chats: [],
    runs: [],
    requests: [],
  });

  const infoObs = new QueryObserver(client, {
    queryKey: ["session", sessionId, "info"],
    queryFn: async () => ({ session: { id: sessionId, chatId, agentId: "a1" } }),
    enabled: false,
  });
  const unsubInfo = infoObs.subscribe(() => {});
  const close = connectEvents(0, undefined, { client, peer: null });
  try {
    // Before session info resolves, chatId is unknown so chat/live channels are not subscribed yet.
    assert.equal(subs.get(`local:chat:${chatId}`)?.size ?? 0, 0);
    assert.equal(subs.get(`local:live:${chatId}`)?.size ?? 0, 0);

    // Once ["session", sessionId, "info"] populates with session.chatId, subscriptions attach immediately.
    client.setQueryData(["session", sessionId, "info"], {
      session: { id: sessionId, chatId, agentId: "a1" },
    });
    assert.equal(subs.get(`local:chat:${chatId}`)?.size ?? 0, 1);
    assert.equal(subs.get(`local:live:${chatId}`)?.size ?? 0, 1);
  } finally {
    unsubInfo();
    infoObs.destroy();
    close();
    client.clear();
    setRealtimeSubscribeOverride(null);
  }
});

test("api rejects synthetic 202 dropbox-queued responses on stateful routes while allowing cursor routes", async () => {
  const originalFetch = globalThis.fetch;
  globalThis.fetch = (async () =>
    new Response(JSON.stringify({ queued: true, via: "dropbox" }), {
      status: 202,
      headers: {
        "Content-Type": "application/json",
        "X-Lever-Dropbox-Queued": "1",
      },
    })) as typeof fetch;
  try {
    await assert.rejects(
      () =>
        api(
          "/nodes/peer-1/tasks/organization",
          { pinnedProjectIds: ["p1"] },
          "PUT",
        ),
      (err: unknown) => {
        const e = err as { status?: number; code?: string };
        return e.status === 503 && e.code === "host_offline";
      },
    );

    const cursorRes = await api<{ queued: boolean; via: string }>(
      "/nodes/peer-1/sessions/read",
      { items: [{ sessionId: "s1", sequence: 3 }] },
      "POST",
    );
    assert.equal(cursorRes.queued, true);
    assert.equal(cursorRes.via, "dropbox");
  } finally {
    globalThis.fetch = originalFetch;
  }
});

test("session-runtime with inline payload patches caches in place without invalidating history or unrelated agents", () => {
  const client = createQueryClient();
  const subs = new Map<string, Set<ChannelHandlers<unknown>>>();
  setRealtimeSubscribeOverride((_wsPath, channel, handlers) => {
    let set = subs.get(channel);
    if (!set) {
      set = new Set();
      subs.set(channel, set);
    }
    set.add(handlers);
    return () => {
      set?.delete(handlers);
    };
  });

  const session = {
    id: "sess-1",
    chatId: "chat-1",
    agentId: "agent-1",
    kind: "main",
    nativeId: "",
    selection: { provider: "claude", model: "sonnet", effort: "", fast: false },
    createdAt: "2026-12-22T00:00:00Z",
    runtime: { context: { used: 1000, window: 200000 } },
  };
  client.setQueryData(["overview"], {
    cursor: 1,
    agents: [],
    projects: [],
    chats: [],
    conversations: [{ id: "sess-1", chatId: "chat-1", agentId: "agent-1", kind: "main", title: "", preview: "", messageAt: "", unreadSequence: 0 }],
    runs: [],
    requests: [],
  });
  client.setQueryData(["session", "sess-1", "info"], { session });
  client.setQueryData(["session", "sess-1", "runs", 12], {
    pages: [{ runs: [], cursor: 1 }],
    pageParams: [0],
  });
  client.setQueryData(["chat", "chat-1"], {
    pages: [{ chat: { id: "chat-1" }, sessions: [session], entries: [], runs: [], requests: [], cursor: 1, hasMore: false }],
    pageParams: [0],
  });
  client.setQueryData(["agent-topics", "agent-1"], {
    pages: [{ agentId: "agent-1", chats: [], sessions: [session], entries: [], runs: [], requests: [], cursor: 1, hasMore: false }],
    pageParams: [0],
  });
  client.setQueryData(["agent-topics", "agent-2"], {
    pages: [{ agentId: "agent-2", chats: [], sessions: [], entries: [], runs: [], requests: [], cursor: 1, hasMore: false }],
    pageParams: [0],
  });

  const chatObs = new QueryObserver(client, {
    queryKey: ["chat", "chat-1"],
    queryFn: async () => client.getQueryData(["chat", "chat-1"]),
    enabled: false,
  });
  const unsubObs = chatObs.subscribe(() => {});
  const close = connectEvents(0, undefined, { client, peer: null });
  try {
    const chatHandlers = subs.get("local:chat:chat-1");
    assert.ok(chatHandlers && chatHandlers.size > 0);
    for (const h of chatHandlers) {
      h.onMessage({
        type: "session-runtime",
        sequence: 10,
        agentId: "agent-1",
        chatId: "chat-1",
        sessionId: "sess-1",
        runtime: { context: { used: 42000, window: 200000, promptCacheExpiresAt: 1893456000000 } },
      } as Event);
    }

    // All matching caches updated in place with zero invalidations.
    assert.equal(
      (client.getQueryData(["session", "sess-1", "info"]) as { session: { runtime?: { context?: { used: number } } } }).session.runtime?.context?.used,
      42000,
    );
    assert.equal(
      (client.getQueryData(["chat", "chat-1"]) as { pages: { sessions: { runtime?: { context?: { used: number } } }[] }[] }).pages[0].sessions[0].runtime?.context?.used,
      42000,
    );
    assert.equal(
      (client.getQueryData(["agent-topics", "agent-1"]) as { pages: { sessions: { runtime?: { context?: { used: number } } }[] }[] }).pages[0].sessions[0].runtime?.context?.used,
      42000,
    );
    for (const key of [
      ["overview"],
      ["chat", "chat-1"],
      ["session", "sess-1", "info"],
      ["session", "sess-1", "runs", 12],
      ["agent-topics", "agent-1"],
      ["agent-topics", "agent-2"],
    ]) {
      assert.equal(client.getQueryState(key)?.isInvalidated, false, `unexpected invalidation for ${JSON.stringify(key)}`);
    }

    // Empty runtime payload clears session.runtime in place without invalidating.
    for (const h of chatHandlers) {
      h.onMessage({
        type: "session-runtime",
        sequence: 11,
        agentId: "agent-1",
        chatId: "chat-1",
        sessionId: "sess-1",
        runtime: {},
      } as Event);
    }
    assert.equal(
      (client.getQueryData(["session", "sess-1", "info"]) as { session: { runtime?: unknown } }).session.runtime,
      undefined,
    );
    assert.equal(client.getQueryState(["chat", "chat-1"])?.isInvalidated, false);

    // session-context-reset invalidates only scoped chat/info/agent-topics, not unrelated agents or runs.
    for (const h of chatHandlers) {
      h.onMessage({
        type: "session-context-reset",
        sequence: 12,
        agentId: "agent-1",
        chatId: "chat-1",
        sessionId: "sess-1",
      } as Event);
    }
    assert.equal(client.getQueryState(["chat", "chat-1"])?.isInvalidated, true);
    assert.equal(client.getQueryState(["session", "sess-1", "info"])?.isInvalidated, true);
    assert.equal(client.getQueryState(["agent-topics", "agent-1"])?.isInvalidated, true);
    assert.equal(client.getQueryState(["agent-topics", "agent-2"])?.isInvalidated, false);
    assert.equal(client.getQueryState(["session", "sess-1", "runs", 12])?.isInvalidated, false);
  } finally {
    unsubObs();
    chatObs.destroy();
    close();
    client.clear();
    setRealtimeSubscribeOverride(null);
  }
});

test("new active/queued/waiting_user run from another device invalidates timeline while existing topic replies do not spam chat invalidation", () => {
  const client = createQueryClient();
  const subs = new Map<string, Set<ChannelHandlers<unknown>>>();
  setRealtimeSubscribeOverride((_wsPath, channel, handlers) => {
    let set = subs.get(channel);
    if (!set) {
      set = new Set();
      subs.set(channel, set);
    }
    set.add(handlers);
    return () => set?.delete(handlers);
  });

  client.setQueryData(["overview"], {
    cursor: 10,
    agents: [],
    projects: [],
    chats: [],
    conversations: [],
    runs: [],
    requests: [],
  });
  client.setQueryData(["chat", "chat-1"], {
    pages: [
      {
        chat: { id: "chat-1" },
        sessions: [
          { id: "sess-main", chatId: "chat-1", agentId: "agent-1", kind: "main" },
          { id: "sess-topic", chatId: "chat-1", agentId: "agent-1", kind: "topic" },
        ],
        entries: [
          { kind: "topic", sessionId: "sess-topic", runId: "run-topic-root", sequence: 1, replyCount: 0 },
        ],
        runs: [{ id: "run-topic-root", sessionId: "sess-topic", chatId: "chat-1", agentId: "agent-1", status: "completed", sequence: 1, items: [], attachments: [] }],
        requests: [],
        cursor: 10,
        hasMore: false,
      },
    ],
    pageParams: [0],
  });
  client.setQueryData(["agent-topics", "agent-1"], {
    pages: [{ entries: [], sessions: [], runs: [], cursor: 10, hasMore: false }],
    pageParams: [0],
  });
  client.setQueryData(["session", "sess-topic", "runs", 12], {
    pages: [{ runs: [{ id: "run-topic-root", sessionId: "sess-topic", chatId: "chat-1", agentId: "agent-1", status: "completed", sequence: 1, items: [], attachments: [] }], cursor: 10 }],
    pageParams: [0],
  });

  const chatObs = new QueryObserver(client, {
    queryKey: ["chat", "chat-1"],
    queryFn: async () => client.getQueryData(["chat", "chat-1"]),
    enabled: false,
  });
  const unsubObs = chatObs.subscribe(() => {});
  const close = connectEvents(0, undefined, { client, peer: null });
  try {
    const chatHandlers = subs.get("local:chat:chat-1");
    assert.ok(chatHandlers && chatHandlers.size > 0);

    // 1. New running message started on Mobile in main session (never saw "starting").
    for (const h of chatHandlers) {
      h.onMessage({
        type: "run",
        sequence: 20,
        chatId: "chat-1",
        sessionId: "sess-main",
        runId: "run-mobile-1",
        run: {
          id: "run-mobile-1",
          chatId: "chat-1",
          sessionId: "sess-main",
          agentId: "agent-1",
          status: "running",
          sequence: 2,
          input: "hello from phone",
          items: [{ id: "i1", kind: "text", title: "", text: "working", status: "running" }],
          attachments: [],
          handoff: false,
          selection: { provider: "", model: "", effort: "", fast: false },
          createdAt: "2026-12-22T00:00:00Z",
        },
      } as Event);
    }
    assert.equal(client.getQueryState(["chat", "chat-1"])?.isInvalidated, true);
    assert.equal(client.getQueryState(["agent-topics", "agent-1"])?.isInvalidated, true);
    // Overview cursor also advanced monotonically from realtime sequence 20.
    assert.equal(client.getQueryData<Overview>(["overview"])?.cursor, 20);

    // Reset invalidation flags for next check.
    client.getQueryCache().find({ queryKey: ["chat", "chat-1"] })?.setState({ isInvalidated: false });
    client.getQueryCache().find({ queryKey: ["agent-topics", "agent-1"] })?.setState({ isInvalidated: false });

    // 2. Follow-up queued reply inside an existing topic invalidates session runs,
    //    and when session runs isn't missing it doesn't spam chat invalidation.
    client.setQueryData(["session", "sess-topic", "runs", 12], {
      pages: [
        {
          runs: [
            { id: "run-topic-root", sessionId: "sess-topic", chatId: "chat-1", agentId: "agent-1", status: "completed", sequence: 1, items: [], attachments: [] },
            { id: "run-topic-reply", sessionId: "sess-topic", chatId: "chat-1", agentId: "agent-1", status: "queued", sequence: 3, items: [], attachments: [] },
          ],
          cursor: 21,
        },
      ],
      pageParams: [0],
    });
    for (const h of chatHandlers) {
      h.onMessage({
        type: "run",
        sequence: 22,
        chatId: "chat-1",
        sessionId: "sess-topic",
        runId: "run-topic-reply",
        run: {
          id: "run-topic-reply",
          chatId: "chat-1",
          sessionId: "sess-topic",
          agentId: "agent-1",
          status: "running",
          sequence: 3,
          input: "follow-up",
          items: [],
          attachments: [],
          handoff: false,
          selection: { provider: "", model: "", effort: "", fast: false },
          createdAt: "2026-12-22T00:00:00Z",
        },
      } as Event);
    }
    assert.equal(client.getQueryState(["chat", "chat-1"])?.isInvalidated, false);
  } finally {
    unsubObs();
    chatObs.destroy();
    close();
    client.clear();
    setRealtimeSubscribeOverride(null);
  }
});

test("realtime events invalidate queue session, auto-retry-settings, agent-skills, projects, node-overview, and diff extended conversation fields", () => {
  const client = createQueryClient();
  const subs = new Map<string, Set<ChannelHandlers<unknown>>>();
  setRealtimeSubscribeOverride((_wsPath, channel, handlers) => {
    let set = subs.get(channel);
    if (!set) {
      set = new Set();
      subs.set(channel, set);
    }
    set.add(handlers);
    return () => set?.delete(handlers);
  });

  const baseConv = {
    id: "sess-1",
    chatId: "chat-1",
    agentId: "agent-1",
    kind: "topic",
    title: "Topic",
    preview: "hi",
    messageAt: "2026-12-22T00:00:00Z",
    unreadSequence: 5,
    readSequence: 5,
    readAhead: [{ after: 1, through: 3 }],
  };
  client.setQueryData(["overview"], {
    cursor: 1,
    agents: [],
    projects: [],
    chats: [],
    conversations: [baseConv],
    runs: [],
    requests: [],
  });
  for (const key of [
    ["session", "sess-1", "runs", 12],
    ["auto-retry-settings"],
    ["skills"],
    ["projects"],
    ["remote", "nodes"],
    ["nodes"],
  ]) {
    client.setQueryData(key, []);
  }

  const close = connectEvents(0, undefined, { client, peer: null });
  try {
    const overviewHandlers = subs.get("local:overview")!;
    const send = (ev: Event) => {
      for (const h of overviewHandlers) h.onMessage(ev);
    };

    send({ type: "queue", sequence: 30, sessionId: "sess-1" });
    assert.equal(client.getQueryState(["session", "sess-1", "runs", 12])?.isInvalidated, true);

    send({ type: "auto-retry-settings", sequence: 31 });
    assert.equal(client.getQueryState(["auto-retry-settings"])?.isInvalidated, true);

    send({ type: "agent-skills", sequence: 32 });
    assert.equal(client.getQueryState(["skills"])?.isInvalidated, true);

    send({ type: "projects", sequence: 33 });
    assert.equal(client.getQueryState(["projects"])?.isInvalidated, true);

    send({ type: "node-overview", sequence: 34 });
    assert.equal(client.getQueryState(["remote", "nodes"])?.isInvalidated, true);
    assert.equal(client.getQueryState(["nodes"])?.isInvalidated, true);

    // sameConversation detects changes to readAhead value, manualUnreadSequence, readAt, taskId, evidences, prBinding.
    send({
      type: "run",
      sequence: 35,
      chatId: "chat-1",
      sessionId: "sess-1",
      runId: "r-diff",
      runStatus: "running",
      conversation: {
        ...baseConv,
        manualUnreadSequence: 5,
        readAt: 123456,
        readAhead: [{ after: 1, through: 4 }],
        taskId: "task-9",
      },
    });
    const updatedConv = client.getQueryData<Overview>(["overview"])?.conversations[0];
    assert.equal(updatedConv?.manualUnreadSequence, 5);
    assert.equal(updatedConv?.readAt, 123456);
    assert.deepEqual(updatedConv?.readAhead, [{ after: 1, through: 4 }]);
    assert.equal(updatedConv?.taskId, "task-9");
    assert.equal(client.getQueryData<Overview>(["overview"])?.cursor, 35);
  } finally {
    close();
    client.clear();
    setRealtimeSubscribeOverride(null);
  }
});

test("syncActiveChats onSubscribed closes bootstrap gap for active Topic and All-Topics queries", () => {
  const client = createQueryClient();
  const subs = new Map<string, Set<ChannelHandlers<unknown>>>();
  setRealtimeSubscribeOverride((_wsPath, channel, handlers) => {
    let set = subs.get(channel);
    if (!set) {
      set = new Set();
      subs.set(channel, set);
    }
    set.add(handlers);
    return () => set?.delete(handlers);
  });

  client.setQueryData(["overview"], {
    cursor: 20,
    agents: [],
    projects: [],
    chats: [{ id: "chat-t1", agentId: "agent-t1" }],
    conversations: [
      { id: "sess-t1", chatId: "chat-t1", agentId: "agent-t1", kind: "topic", title: "T1", preview: "", messageAt: "", unreadSequence: 20 },
    ],
    runs: [],
    requests: [],
  });
  client.setQueryData(
    ["session", "sess-t1", "runs", 12],
    { pages: [{ runs: [], cursor: 10 }], pageParams: [0] },
    { updatedAt: Date.now() - 5000 },
  );
  client.setQueryData(
    ["agent-topics", "agent-t1"],
    { pages: [{ agentId: "agent-t1", chats: [{ id: "chat-t1" }], sessions: [], entries: [], runs: [], cursor: 10 }], pageParams: [0] },
    { updatedAt: Date.now() - 5000 },
  );

  const sessObs = new QueryObserver(client, {
    queryKey: ["session", "sess-t1", "runs", 12],
    queryFn: async () => client.getQueryData(["session", "sess-t1", "runs", 12]),
    enabled: false,
  });
  const topicsObs = new QueryObserver(client, {
    queryKey: ["agent-topics", "agent-t1"],
    queryFn: async () => client.getQueryData(["agent-topics", "agent-t1"]),
    enabled: false,
  });
  const unsub1 = sessObs.subscribe(() => {});
  const unsub2 = topicsObs.subscribe(() => {});
  const close = connectEvents(0, undefined, { client, peer: null });
  try {
    const chatHandlers = subs.get("local:chat:chat-t1");
    assert.ok(chatHandlers && chatHandlers.size > 0);
    for (const h of chatHandlers) {
      h.onSubscribed?.({ wasRecovering: false, recovered: true });
    }
    assert.equal(client.getQueryState(["session", "sess-t1", "runs", 12])?.isInvalidated, true);
    assert.equal(client.getQueryState(["agent-topics", "agent-t1"])?.isInvalidated, true);
  } finally {
    unsub1();
    unsub2();
    sessObs.destroy();
    topicsObs.destroy();
    close();
    client.clear();
    setRealtimeSubscribeOverride(null);
  }
});

test("createAgentNotificationTracker notifies background chats via overview/signals, deduplicates active chats, and dismisses remotely resolved requests", () => {
  const notices: AgentNotice[] = [];
  const dismissed: string[] = [];
  const tracker = createAgentNotificationTracker({
    deliver: (n) => notices.push(n),
    onDismissRequest: (id) => dismissed.push(id),
    defaultNodeId: "node-1",
  });

  const conv = {
    id: "sess-bg",
    chatId: "chat-bg",
    agentId: "agent-bg",
    kind: "topic",
    title: "Background Topic",
    preview: "",
    messageAt: "2026-12-22T00:00:00Z",
    unreadSequence: 1,
  };

  // Initial overview seeds existing pending request without firing stale notifications.
  tracker.observeOverview({
    chats: [{ id: "chat-bg", agentId: "agent-bg" }] as Overview["chats"],
    conversations: [conv] as Overview["conversations"],
    runs: [{ id: "run-bg", sessionId: "sess-bg", chatId: "chat-bg", agentId: "agent-bg", status: "running", items: [], attachments: [] }] as unknown as Overview["runs"],
    requests: [{ id: "req-initial", runId: "run-0", chatId: "chat-bg", sessionId: "sess-bg", kind: "approval", status: "pending", title: "Old", detail: "", questions: [] }] as unknown as Overview["requests"],
  });
  assert.equal(notices.length, 0);

  // New pending request in background chat arrives via overview refresh -> delivers once.
  const newReq = {
    id: "req-bg-1",
    runId: "run-bg",
    chatId: "chat-bg",
    sessionId: "sess-bg",
    kind: "approval",
    status: "pending",
    title: "Run rm?",
    detail: "",
    questions: [],
  };
  tracker.observeOverview({
    chats: [{ id: "chat-bg", agentId: "agent-bg" }] as Overview["chats"],
    conversations: [conv] as Overview["conversations"],
    runs: [{ id: "run-bg", sessionId: "sess-bg", chatId: "chat-bg", agentId: "agent-bg", status: "waiting_user", items: [], attachments: [] }] as unknown as Overview["runs"],
    requests: [newReq] as unknown as Overview["requests"],
  });
  assert.equal(notices.length, 1);
  assert.equal(notices[0].id, "req-bg-1");
  assert.equal(notices[0].kind, "approval");
  assert.deepEqual(dismissed, ["req-initial"]);

  // If the same request also arrives on `:chat:<chatId>`, dedup suppresses duplicates.
  tracker.observeEvent({
    type: "request",
    sequence: 10,
    conversation: conv as Event["conversation"],
    request: newReq as unknown as Event["request"],
  });
  assert.equal(notices.length, 1);

  // Resolving req-bg-1 on another device removes it from overview.requests -> dismisses notification.
  tracker.observeOverview({
    chats: [{ id: "chat-bg", agentId: "agent-bg" }] as Overview["chats"],
    conversations: [conv] as Overview["conversations"],
    runs: [{ id: "run-bg", sessionId: "sess-bg", chatId: "chat-bg", agentId: "agent-bg", status: "running", items: [], attachments: [] }] as unknown as Overview["runs"],
    requests: [],
  });
  assert.deepEqual(dismissed, ["req-initial", "req-bg-1"]);

  // Background chat completion arrives as signal-only `:overview` event (no `event.run`) -> notifies once.
  tracker.observeEvent({
    type: "run",
    sequence: 11,
    chatId: "chat-bg",
    sessionId: "sess-bg",
    runId: "run-bg",
    runStatus: "completed",
    conversation: conv as Event["conversation"],
  });
  assert.equal(notices.length, 2);
  assert.equal(notices[1].id, "run-bg");
  assert.equal(notices[1].kind, "completed");

  // Silent backgroundOnly conversation does not fire completion notice.
  tracker.observeEvent({
    type: "run",
    sequence: 12,
    chatId: "chat-silent",
    sessionId: "sess-silent",
    runId: "run-silent",
    runStatus: "completed",
    conversation: { ...conv, id: "sess-silent", chatId: "chat-silent", backgroundOnly: true } as Event["conversation"],
  });
  assert.equal(notices.length, 2);
});

test("remote node-overview skips redundant refetch when overview cursor is current and non-task signal run skips issues invalidation", () => {
  const client = createQueryClient();
  const subs = new Map<string, Set<ChannelHandlers<unknown>>>();
  setRealtimeSubscribeOverride((_wsPath, channel, handlers) => {
    let set = subs.get(channel);
    if (!set) {
      set = new Set();
      subs.set(channel, set);
    }
    set.add(handlers);
    return () => set?.delete(handlers);
  });

  const remotePeer: PeerNodeConfig = {
    nodeId: "node-sync-opt",
    spaceId: "",
    node: {
      nodeId: "node-sync-opt",
      publicKey: "",
      name: "Remote Mac",
      platform: "darwin",
      protocolVersion: 1,
      minCompatibleProtocol: 1,
      features: ["peer_v1"],
      online: true,
      draining: false,
      canControl: true,
      accessLevel: "admin",
      readOnlyFs: false,
    },
  };

  client.setQueryData(["overview"], {
    cursor: 50,
    syncCursor: { epoch: "ep-1", sequence: 50 },
    agents: [],
    projects: [],
    chats: [],
    conversations: [],
    runs: [{ id: "r-chat", chatId: "c1", sessionId: "s1", agentId: "a1", status: "running", items: [], attachments: [] }],
    requests: [],
  });
  client.setQueryData(["issues"], []);

  const close = connectEvents(0, undefined, { client, peer: remotePeer });
  try {
    const overviewHandlers = subs.get("node:node-sync-opt:overview")!;
    const send = (ev: Event) => {
      for (const h of overviewHandlers) h.onMessage(ev);
    };

    // node-overview with same epoch and sequence <= cached cursor must NOT invalidate overview.
    send({ type: "node-overview", nodeId: "node-sync-opt", sequence: 50, epoch: "ep-1" });
    assert.equal(client.getQueryState(["overview"])?.isInvalidated, false);

    // Non-task signal-only run completion must NOT invalidate unrelated ["issues"].
    send({
      type: "run",
      nodeId: "node-sync-opt",
      sequence: 51,
      epoch: "ep-1",
      chatId: "c1",
      sessionId: "s1",
      runId: "r-chat",
      runStatus: "completed",
    });
    assert.equal(client.getQueryState(["issues"])?.isInvalidated, false);

    // node-overview with a newer epoch MUST invalidate overview.
    send({ type: "node-overview", nodeId: "node-sync-opt", sequence: 1, epoch: "ep-2" });
    assert.equal(client.getQueryState(["overview"])?.isInvalidated, true);
  } finally {
    close();
    client.clear();
    setRealtimeSubscribeOverride(null);
  }
});

test("WS steering event preserves pending steer in overview until steered/claimed and WS reply replaces optimistic topic reply", async () => {
  const stream = mockRunStream();
  const activeTurn: Run = {
    ...run,
    id: "run-active-ws",
    chatId: "chat-ws",
    sessionId: "sess-ws",
    sequence: 10,
    operation: "main",
    status: "running",
    items: [],
  };
  const optSteer: Run = {
    ...run,
    id: "optimistic:cmd-ws-steer",
    commandId: "cmd-ws-steer",
    chatId: "chat-ws",
    sessionId: "sess-ws",
    sequence: 11,
    operation: "main",
    status: "queued",
    steerRunId: activeTurn.id,
    input: "adjust plan",
  };
  queryClient.setQueryData<Overview>(["overview"], {
    cursor: 10,
    agents: [],
    projects: [],
    chats: [],
    conversations: [],
    runs: [activeTurn, optSteer],
    requests: [],
  });
  queryClient.setQueryData(["session", "sess-topic-ws", "runs", 12], {
    pages: [
      {
        runs: [
          {
            ...run,
            id: "optimistic:cmd-ws-reply",
            commandId: "cmd-ws-reply",
            chatId: "chat-ws",
            sessionId: "sess-topic-ws",
            sequence: 21,
            operation: "reply",
            status: "starting",
            input: "topic follow-up",
          },
        ],
        cursor: 20,
      },
    ],
    pageParams: [{ before: 0 }],
  });

  try {
    // 1. Event #1 from NextSteer(): status="steering" arrives before activeRun.items updates.
    const steeringEvRun: Run = {
      ...optSteer,
      id: "run-steer-ws",
      status: "steering",
    };
    stream.send({ type: "run", sequence: 11, chatId: "chat-ws", run: steeringEvRun });

    const ovAfterSteering = queryClient.getQueryData<Overview>(["overview"])!;
    // Optimistic steer replaced by confirmed steering run without vanishing!
    assert.deepEqual(
      ovAfterSteering.runs.map((r) => ({ id: r.id, status: r.status })),
      [
        { id: activeTurn.id, status: "running" },
        { id: "run-steer-ws", status: "steering" },
      ],
    );
    assert.equal(queryClient.getQueryState(["overview"])?.isInvalidated, false);

    // 2. If status="steered" arrives before activeRun's own update, user item is still projected.
    stream.send({
      type: "run",
      sequence: 12,
      chatId: "chat-ws",
      run: { ...steeringEvRun, status: "steered" },
    });
    const ovAfterSteered = queryClient.getQueryData<Overview>(["overview"])!;
    assert.deepEqual(
      ovAfterSteered.runs.map((r) => r.id),
      [activeTurn.id],
    );
    assert.equal(ovAfterSteered.runs[0].items[0]?.id, "run-steer-ws");
    assert.equal(ovAfterSteered.runs[0].items[0]?.kind, "user");

    // 3. WS reply run appends directly into ["session", id, "runs"] and strips optimistic duplicate.
    const realReply: Run = {
      ...run,
      id: "run-reply-ws-real",
      commandId: "cmd-ws-reply",
      chatId: "chat-ws",
      sessionId: "sess-topic-ws",
      sequence: 55,
      operation: "reply",
      status: "starting",
      input: "topic follow-up",
    };
    stream.send({ type: "run", sequence: 13, chatId: "chat-ws", run: realReply });
    const topicRuns = queryClient.getQueryData<{ pages: SessionRuns[] }>([
      "session",
      "sess-topic-ws",
      "runs",
      12,
    ])!;
    assert.deepEqual(
      topicRuns.pages[0].runs.map((r) => r.id),
      ["run-reply-ws-real"],
    );
  } finally {
    stream.close();
  }
});
