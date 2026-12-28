import assert from "node:assert/strict";
import test from "node:test";
import type { Run, ScriptNotification } from "../src/api/types.gen.ts";
import { conversationRetentionKey } from "../src/components/workbench/useRecentConversations.ts";
import {
  estimateRunHeight,
  estimateTopicCardHeight,
} from "../src/features/chat/estimateRunHeight.ts";

test("conversationRetentionKey isolates same-agent hub chats and inline topics while preserving standalone ids", () => {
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
