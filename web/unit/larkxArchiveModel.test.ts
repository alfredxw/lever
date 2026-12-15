import assert from "node:assert/strict";
import test from "node:test";
import type { TFunction } from "i18next";
import type {
  Automation,
  PersonalChannelArchiveSettings,
  PersonalChannelSettings,
  ResourceItem,
} from "../src/api/types.gen.ts";
import {
  buildLarkxPresetAutomation,
  effectiveChannelReplyMode,
  formatArchiveBytes,
  formatRelativeUnixTime,
  LARKX_PRESET_IDS,
  matchLarkxAutomations,
  parseLarkxThreadMeta,
  summarizeAdvancedReply,
  summarizeArchiveRules,
  summarizeRouteOverrides,
} from "../src/features/plugins/larkxArchiveModel.ts";

const mockT = ((key: string, opts?: Record<string, unknown>) => {
  if (!opts) return key;
  return `${key}:${JSON.stringify(opts)}`;
}) as unknown as TFunction;

function makeAutomationFromInput(
  id: string,
  input: ReturnType<typeof buildLarkxPresetAutomation>,
  enabled = true,
): Automation {
  return {
    id,
    name: input.name,
    prompt: input.prompt,
    trigger: input.trigger,
    destination: input.destination,
    enabled,
    pendingEvents: 0,
    createdAt: "2026-12-08T00:00:00Z",
    updatedAt: "2026-12-08T00:00:00Z",
  };
}

test("matchLarkxAutomations matches all four built-in presets and collects custom automations", () => {
  const pluginId = "lever.larkx";
  const presets = LARKX_PRESET_IDS.map((preset, index) =>
    makeAutomationFromInput(
      `preset-${preset}`,
      buildLarkxPresetAutomation(preset, pluginId, "agent-1", index % 2 === 0),
      preset !== "digest",
    ),
  );
  const customEvent: Automation = {
    id: "custom-event",
    name: "On-call group triage",
    prompt: "Check alerts from the on-call group",
    trigger: {
      kind: "event",
      batchSize: 1,
      source: {
        pluginId,
        contributionId: "messages",
        config: { chatIds: "12345" },
      },
    },
    destination: { mode: "topic", agentId: "agent-1" },
    enabled: true,
    pendingEvents: 0,
    createdAt: "2026-12-08T00:00:00Z",
    updatedAt: "2026-12-08T00:00:00Z",
  };
  const customSchedule: Automation = {
    id: "custom-schedule",
    name: "Weekly customer digest",
    prompt: "Run `lever resources query --source lever.larkx/messages --chat 999`",
    trigger: {
      kind: "schedule",
      schedule: { time: "09:00", weekdays: [1], timezone: "Asia/Shanghai" },
    },
    destination: { mode: "topic", agentId: "agent-2" },
    enabled: false,
    pendingEvents: 0,
    createdAt: "2026-12-08T00:00:00Z",
    updatedAt: "2026-12-08T00:00:00Z",
  };
  const unrelated: Automation = {
    id: "other-email",
    name: "Email digest",
    prompt: "Summarize inbox",
    trigger: {
      kind: "event",
      batchSize: 1,
      source: {
        pluginId: "lever.imap-mail",
        contributionId: "new-email",
        config: {},
      },
    },
    destination: { mode: "topic", agentId: "agent-1" },
    enabled: true,
    pendingEvents: 0,
    createdAt: "2026-12-08T00:00:00Z",
    updatedAt: "2026-12-08T00:00:00Z",
  };

  const result = matchLarkxAutomations(
    [...presets, customEvent, customSchedule, unrelated],
    pluginId,
  );
  assert.equal(result.presetMatches.todos?.id, "preset-todos");
  assert.equal(result.presetMatches.investigate?.id, "preset-investigate");
  assert.equal(result.presetMatches.waiting?.id, "preset-waiting");
  assert.equal(result.presetMatches.digest?.id, "preset-digest");
  assert.deepEqual(
    result.customAutomations.map((p) => p.id),
    ["custom-event", "custom-schedule"],
  );
  assert.equal(result.activeCount, 4);
  assert.equal(result.totalCount, 6);
});

test("matchLarkxAutomations prefers an enabled duplicate for a preset slot", () => {
  const pluginId = "lever.larkx";
  const disabledTodos = makeAutomationFromInput(
    "todos-old",
    buildLarkxPresetAutomation("todos", pluginId, "agent-1", true),
    false,
  );
  const enabledTodos = makeAutomationFromInput(
    "todos-new",
    buildLarkxPresetAutomation("todos", pluginId, "agent-1", true),
    true,
  );
  const result = matchLarkxAutomations([disabledTodos, enabledTodos], pluginId);
  assert.equal(result.presetMatches.todos?.id, "todos-new");
  assert.deepEqual(
    result.customAutomations.map((p) => p.id),
    ["todos-old"],
  );
});

test("parseLarkxThreadMeta derives reply states cleanly", () => {
  const awaitingItem: ResourceItem = {
    id: "lever.larkx/messages/dm:1",
    itemId: "dm:1",
    source: "lever.larkx/messages",
    title: "Alice",
    meta: {
      chatId: "1001",
      chatName: "Alice",
      chatType: "dm",
      triggers: ["dm", "mention"],
      messageCount: 4,
      lastSender: "Alice",
      lastSenderIsMe: false,
      myLastReplyAt: 100,
      otherLastMsgAt: 200,
    },
  };
  assert.deepEqual(parseLarkxThreadMeta(awaitingItem), {
    chatId: "1001",
    chatName: "Alice",
    chatType: "dm",
    triggers: ["dm", "mention"],
    messageCount: 4,
    lastSender: "Alice",
    lastSenderIsMe: false,
    replyState: "awaiting_me",
  });

  const waitingItem: ResourceItem = {
    id: "lever.larkx/messages/chat:2",
    itemId: "chat:2",
    source: "lever.larkx/messages",
    title: "Design Group",
    meta: {
      chatId: "1002",
      chatName: "Design Group",
      chatType: "group",
      triggers: ["my_reply"],
      messageCount: 2,
      lastSender: "Me",
      lastSenderIsMe: true,
      myLastReplyAt: 300,
      otherLastMsgAt: 200,
    },
  };
  assert.equal(parseLarkxThreadMeta(waitingItem).replyState, "waiting_on");
});

test("formatArchiveBytes and formatRelativeUnixTime handle edge values", () => {
  assert.equal(formatArchiveBytes(0), "0 KB");
  assert.equal(formatArchiveBytes(512), "512 B");
  assert.equal(formatArchiveBytes(4096), "4 KB");
  assert.equal(formatArchiveBytes(1.5 * 1024 * 1024), "1.5 MB");

  const now = Date.UTC(2026, 11, 8, 9, 0, 0);
  assert.equal(formatRelativeUnixTime(undefined, "zh-CN", mockT, now), "");
  assert.equal(
    formatRelativeUnixTime(Math.floor(now / 1000) - 20, "zh-CN", mockT, now),
    "personal.archive.justNow",
  );
  assert.ok(
    formatRelativeUnixTime(Math.floor(now / 1000) - 300, "en-US", mockT, now).includes(
      "5",
    ),
  );
});

test("summarizeArchiveRules and summarizeAdvancedReply produce concise summaries", () => {
  const archive: PersonalChannelArchiveSettings = {
    enabled: true,
    mentions: true,
    includeAll: true,
    directMessages: true,
    myReplies: true,
    retentionDays: 30,
  };
  const archiveText = summarizeArchiveRules(archive, 1, 2, mockT);
  assert.ok(archiveText.includes("personal.archive.summaryMentionsAll"));
  assert.ok(archiveText.includes("personal.archive.summaryDm"));
  assert.ok(archiveText.includes("personal.archive.summaryMyReplies"));
  assert.ok(archiveText.includes('personal.archive.summaryRetention:{"count":30}'));
  assert.ok(archiveText.includes('personal.archive.summaryWatched:{"count":1}'));
  assert.ok(archiveText.includes('personal.archive.summaryExcluded:{"count":2}'));

  const settings: PersonalChannelSettings = {
    routes: [],
    chatIds: [],
    chatMode: "single",
    replyMode: "thread",
    threadReply: true,
    reaction: "OnIt",
    prompt: "Be concise.",
    signature: "AI · {agent}",
    contextLimit: 20,
  };
  const replyText = summarizeAdvancedReply(settings, true, true, mockT);
  assert.ok(!replyText.includes("personal.advanced.hasSuffix"));
  assert.ok(replyText.includes("personal.advanced.hasPrompt"));
  assert.ok(replyText.includes('personal.advanced.contextRecent:{"count":20}'));

  const genericReplyText = summarizeAdvancedReply(settings, false, true, mockT);
  assert.ok(genericReplyText.includes("personal.advanced.hasSignature"));
  assert.ok(genericReplyText.includes("personal.advanced.hasPrompt"));
});

test("effectiveChannelReplyMode and summarizeRouteOverrides handle defaults and overrides", () => {
  assert.equal(
    effectiveChannelReplyMode({ replyMode: "", threadReply: true }),
    "thread",
  );
  assert.equal(
    effectiveChannelReplyMode({ replyMode: "", threadReply: false }),
    "quote",
  );
  assert.equal(
    effectiveChannelReplyMode({ replyMode: "plain", threadReply: false }),
    "plain",
  );
  assert.equal(
    effectiveChannelReplyMode({ replyMode: "lever", threadReply: true }),
    "lever",
  );

  const none = summarizeRouteOverrides({}, true, true, true, mockT);
  assert.equal(none.count, 0);
  assert.equal(none.summary, "personal.routeOverrides.allDefault");

  const full = summarizeRouteOverrides(
    {
      replyMode: "plain",
      chatMode: "byChat",
      reaction: "",
      signature: "",
      prompt: "Translate only.",
      contextLimit: 0,
    },
    true,
    true,
    true,
    mockT,
  );
  assert.equal(full.count, 6);
  assert.ok(full.summary.startsWith("personal.replyMode.plain"));
  assert.ok(
    full.summary.includes("personal.routeOverrides.chatModeByChatShort"),
  );
  assert.ok(full.summary.includes("personal.routeOverrides.reactionOff"));
  assert.ok(full.summary.includes("personal.advanced.noSuffix"));
  assert.ok(full.summary.includes("personal.advanced.hasPrompt"));
  assert.ok(full.summary.includes("personal.quoted"));

  const partial = summarizeRouteOverrides(
    {
      reaction: "DONE",
      signature: "Custom",
      prompt: "",
      contextLimit: 8,
    },
    false,
    true,
    false,
    mockT,
    "Done",
  );
  assert.equal(partial.count, 4);
  assert.ok(
    partial.summary.includes('personal.advanced.reactionLabel:{"label":"Done"}'),
  );
  assert.ok(partial.summary.includes("personal.advanced.hasSignature"));
  assert.ok(partial.summary.includes("personal.advanced.noPrompt"));
  assert.ok(
    partial.summary.includes('personal.advanced.contextRecent:{"count":8}'),
  );
});
