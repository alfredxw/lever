import assert from "node:assert/strict";
import test from "node:test";
import type { Agent, Chat, Conversation, Run, ScriptNotification } from "../src/api/types.gen.ts";
import { conversationRetentionKey } from "../src/components/workbench/useRecentConversations.ts";
import {
  readyToReveal,
  resolveSwitchGateState,
} from "../src/components/workbench/useConversationSwitchGate.ts";
import type { WorkbenchOverview } from "../src/components/workbench/workbenchOverview.ts";
import {
  estimateRunHeight,
  estimateTopicCardHeight,
} from "../src/features/chat/estimateRunHeight.ts";
import {
  selectLocalPrewarmCandidates,
} from "../src/features/chat/idlePrewarmModel.ts";

test("conversationRetentionKey isolates inline topics in both hub and detached Chats", () => {
  const detached = { id: "c1", kind: "chat", title: "Chat" } as const;
  assert.equal(conversationRetentionKey(detached), "c1");
  assert.equal(
    conversationRetentionKey({ ...detached, expandedTopicId: "t1" }),
    "c1:topic:t1",
  );
  assert.equal(
    conversationRetentionKey({
      id: "chats:a1",
      kind: "chats",
      title: "Chats",
      chatId: "c1",
    }),
    "chats:a1:c1",
  );
  assert.equal(
    conversationRetentionKey({
      id: "chats:a1",
      kind: "chats",
      title: "Chats",
      chatMode: "chat",
      chatId: "c1",
    }),
    "chats:a1:c1",
  );
  assert.equal(
    conversationRetentionKey({
      id: "chats:a1",
      kind: "chats",
      title: "Chats",
      chatMode: "chat",
      chatId: "c2",
    }),
    "chats:a1:c2",
  );
  assert.equal(
    conversationRetentionKey({
      id: "chats:a1",
      kind: "chats",
      title: "Chats",
      chatMode: "chat",
      chatId: "c1",
      expandedTopicId: "t1",
    }),
    "chats:a1:c1:topic:t1",
  );
  assert.equal(
    conversationRetentionKey({
      id: "chats:a1",
      kind: "chats",
      title: "Chats",
      chatMode: "all",
    }),
    "chats:a1:all",
  );
  assert.equal(
    conversationRetentionKey({
      id: "topic:t1",
      kind: "topic",
      title: "Topic 1",
    }),
    "topic:t1",
  );
});

test("estimateRunHeight scales with markdown prose, tables, and fenced code blocks", () => {
  const shortRun = {
    input: "hello",
    items: [{ kind: "text", text: "Hi there!" }],
  } as unknown as Run;
  const heavyRun = {
    input: "Please audit cold switch performance in detail.",
    items: [
      {
        kind: "text",
        text: [
          "## Summary",
          "Paragraph explaining virtualizer reflows and layout caching.",
          "",
          "| Col A | Col B |",
          "| --- | --- |",
          "| 1 | 2 |",
          "| 3 | 4 |",
          "",
          "```ts",
          "export const a = 1;",
          "export const b = 2;",
          "export const c = 3;",
          "export const d = 4;",
          "```",
        ].join("\n"),
      },
    ],
  } as unknown as Run;

  const shortHeight = estimateRunHeight(shortRun);
  const heavyHeight = estimateRunHeight(heavyRun);
  assert.ok(shortHeight >= 120 && shortHeight < 240, `shortHeight=${shortHeight}`);
  assert.ok(heavyHeight > shortHeight + 250, `heavyHeight=${heavyHeight}`);
  assert.ok(estimateTopicCardHeight(3) > estimateTopicCardHeight(0));
});

test("folded topics reserve one compact row even with cached previews", () => {
  assert.equal(estimateTopicCardHeight(0, true), 34);
  assert.equal(estimateTopicCardHeight(5, true), 34);
  assert.equal(estimateTopicCardHeight(5, false), estimateTopicCardHeight(5));
  assert.ok(estimateTopicCardHeight(5, false) > estimateTopicCardHeight(5, true));
  assert.equal(
    estimateTopicCardHeight(0, false, undefined, false, true),
    estimateTopicCardHeight(0, false, undefined, false, false) + 32,
  );
});

test("estimateRunHeight reserves space for each collapsed notice and its visible draft", () => {
  const notice: ScriptNotification = {
    id: "notice",
    title: "工作群消息",
    severity: "info",
    createdAt: "2026-12-15T03:00:00Z",
    badge: "群@",
    body: "一\n二\n三\n四\n五",
    payload: { text: "第一行\n第二行" },
    actions: [{ id: "reply", label: "回复" }],
  };
  const estimate = (...notifications: ScriptNotification[]) =>
    estimateRunHeight({ input: "汇总", items: [], notifications } as Run);

  const single = estimate(notice);
  assert.ok(single > estimate() + 200);
  assert.ok(estimate({ ...notice, inline: true }) > single);
  assert.equal(estimate({ ...notice, inline: true, severity: "error" }), single);
  // The collapsed body only shows three lines, but drafts are shown in full.
  assert.equal(estimate({ ...notice, body: "长正文".repeat(200) }), single);
  assert.ok(estimate({ ...notice, payload: { text: "短草稿" } }) < single);
  const acted = {
    actionId: "reply",
    label: "回复",
    runId: "reply",
    actedAt: notice.createdAt,
  };
  assert.ok(
    estimate({ ...notice, acted: { ...acted, editedText: "一\n二\n三\n四" } }) >
      estimate({ ...notice, acted }),
  );
  const stack = Array.from({ length: 16 }, (_, i) => ({ ...notice, id: String(i) }));
  assert.ok(estimate(...stack) > 16 * 200);
  assert.ok(estimate(...stack, notice) > estimate(...stack));
});

test("only mounted, previously displayed panels cover a cold destination", () => {
  const transition = (key: string, ready: boolean, mounted = true) =>
    resolveSwitchGateState({
      lastReadyByPane: { main: { panelKey: "a1:c1", owner: "a1" } },
      targets: key ? { main: { panelKey: key, owner: "a2", ready } } : {},
      mountedKeys: new Set(mounted ? ["a1:c1"] : []),
    });
  assert.deepEqual(transition("a2:c2", true), {});
  for (const key of ["a2:c2", "a2:c3"]) {
    assert.deepEqual(transition(key, false), {
      main: { heldPanelKey: "a1:c1", targetPanelKey: key },
    });
  }
  assert.deepEqual(transition("a2:c2", false, false), {});
  assert.deepEqual(transition("", false), {});
});

test("resolveSwitchGateState holds warm sibling pane in lockstep during cross-agent split switches", () => {
  const mounted = new Set(["a1:c1", "a1:t1", "a2:c2", "a2:t2"]);
  const gate = resolveSwitchGateState({
    lastReadyByPane: {
      main: { panelKey: "a2:c2", owner: "a2" },
      side: { panelKey: "a2:t2", owner: "a2" },
    },
    targets: {
      main: { panelKey: "a1:c1", owner: "a1", ready: true },
      side: { panelKey: "a1:t1", owner: "a1", ready: false },
    },
    mountedKeys: mounted,
  });
  assert.deepEqual(gate, {
    side: {
      heldPanelKey: "a2:t2",
      targetPanelKey: "a1:t1",
    },
    main: {
      heldPanelKey: "a2:c2",
      targetPanelKey: "a1:c1",
    },
  });
  // Once the cold side topic becomes ready, both panes release together.
  const released = resolveSwitchGateState({
    lastReadyByPane: {
      main: { panelKey: "a2:c2", owner: "a2" },
      side: { panelKey: "a2:t2", owner: "a2" },
    },
    targets: {
      main: { panelKey: "a1:c1", owner: "a1", ready: true },
      side: { panelKey: "a1:t1", owner: "a1", ready: true },
    },
    mountedKeys: mounted,
  });
  assert.deepEqual(released, {});
});

test("selectLocalPrewarmCandidates prioritizes active topics of selected agent then other unarchived agents' main chats", () => {
  const mkAgent = (id: string, archived = false): Agent =>
    ({ id, name: id, archived, profile: { roots: [] } }) as unknown as Agent;
  const mkChat = (id: string, agentId: string): Chat =>
    ({
      id,
      agentId,
      title: id,
      source: "user",
      createdAt: "2026-12-20T00:00:00Z",
      updatedAt: "2026-12-20T00:00:00Z",
    }) as unknown as Chat;
  const mkConv = (
    id: string,
    agentId: string,
    chatId: string,
    kind: "main" | "topic",
    extra: Partial<Conversation> = {},
  ): Conversation =>
    ({
      id,
      agentId,
      chatId,
      kind,
      title: id,
      preview: "hello",
      messageAt: "2026-12-20T10:00:00Z",
      unreadSequence: 2,
      readSequence: 2,
      ...extra,
    }) as unknown as Conversation;

  const overview = {
    agents: [mkAgent("a1"), mkAgent("a2"), mkAgent("a3", true), mkAgent("a4")],
    chats: [
      mkChat("c1", "a1"),
      mkChat("c2", "a2"),
      mkChat("c3", "a3"),
      mkChat("c4", "a4"),
    ],
    conversations: [
      mkConv("s1-main", "a1", "c1", "main"),
      mkConv("s1-t-old", "a1", "c1", "topic", {
        messageAt: "2026-12-20T09:00:00Z",
      }),
      mkConv("s1-t-new", "a1", "c1", "topic", {
        messageAt: "2026-12-20T11:00:00Z",
      }),
      mkConv("s1-t-cleared", "a1", "c1", "topic", {
        unreadSequence: 2,
        clearedSequence: 2,
      }),
      mkConv("s2-main", "a2", "c2", "main"),
      mkConv("s4-main", "a4", "c4", "main"),
    ],
    runs: [],
    requests: [],
  } as unknown as WorkbenchOverview;

  const candidates = selectLocalPrewarmCandidates({
    overview,
    selectedAgentId: "a1",
    orderedAgentIds: ["a1", "a4", "a2", "a3"],
  });
  assert.deepEqual(candidates, [
    { kind: "topic", sessionId: "s1-t-new", chatId: "c1" },
    { kind: "topic", sessionId: "s1-t-old", chatId: "c1" },
    { kind: "chat", chatId: "c4" },
    { kind: "chat", chatId: "c2" },
  ]);
});

test("two cold split panes stay covered until both commits, in either order", () => {
  const gate = resolveSwitchGateState({
    lastReadyByPane: {
      main: { panelKey: "a:c", owner: "a" },
      side: { panelKey: "a:t", owner: "a" },
    },
    targets: {
      main: { panelKey: "b:c", owner: "b", ready: false },
      side: { panelKey: "b:t", owner: "b", ready: false },
    },
    mountedKeys: new Set(["a:c", "a:t", "b:c", "b:t"]),
  });
  assert.equal(readyToReveal(gate, new Set(["b:c"])), false);
  assert.equal(readyToReveal(gate, new Set(["b:t"])), false);
  assert.equal(readyToReveal(gate, new Set(["b:c", "b:t"])), true);
});

test("a ready companion waits for a cold topic when both change within one Agent", () => {
  const gate = resolveSwitchGateState({
    lastReadyByPane: {
      main: { panelKey: "chat1", owner: "a" },
      side: { panelKey: "topic1", owner: "a" },
    },
    targets: {
      main: { panelKey: "chat2", owner: "a", ready: true },
      side: { panelKey: "topic2", owner: "a", ready: false },
    },
    mountedKeys: new Set(["chat1", "topic1"]),
  });
  assert.equal(gate.main?.heldPanelKey, "chat1");
  assert.equal(gate.side?.heldPanelKey, "topic1");
});

test("opening a split can keep the current Chat but never an unrelated Agent", () => {
  const switchTo = (owner: string) =>
    resolveSwitchGateState({
      lastReadyByPane: { main: { panelKey: "old", owner: "a" } },
      targets: {
        main: { panelKey: "new", owner, ready: false },
        side: { panelKey: "preview", owner, ready: true },
      },
      mountedKeys: new Set(["old"]),
    });
  assert.equal(switchTo("a").main?.heldPanelKey, "old");
  assert.deepEqual(switchTo("b"), {});
});
