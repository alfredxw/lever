import assert from "node:assert/strict";
import test from "node:test";
import { editorEventSource, editorSchedule, scheduleInput } from "../src/features/automations/automationSchedule.ts";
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
    ...input,
    enabled,
    pendingEvents: 0,
    createdAt: "2026-12-08T00:00:00Z",
    updatedAt: "2026-12-08T00:00:00Z",
  };
}

test("matchLarkxAutomations matches both built-in presets and collects custom automations", () => {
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
  assert.equal(result.presetMatches.assistant?.id, "preset-assistant");
  assert.equal(result.presetMatches.digest?.id, "preset-digest");
  assert.deepEqual(
    result.customAutomations.map((p) => p.id),
    ["custom-event", "custom-schedule"],
  );
  assert.equal(result.activeCount, 2);
  assert.equal(result.totalCount, 4);
});

test("matchLarkxAutomations prefers an enabled duplicate for a preset slot", () => {
  const pluginId = "lever.larkx";
  const disabledAssistant = makeAutomationFromInput(
    "assistant-old",
    buildLarkxPresetAutomation("assistant", pluginId, "agent-1", true),
    false,
  );
  const enabledAssistant = makeAutomationFromInput(
    "assistant-new",
    buildLarkxPresetAutomation("assistant", pluginId, "agent-1", true),
    true,
  );
  const result = matchLarkxAutomations([disabledAssistant, enabledAssistant], pluginId);
  assert.equal(result.presetMatches.assistant?.id, "assistant-new");
  assert.deepEqual(
    result.customAutomations.map((p) => p.id),
    ["assistant-old"],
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
    myAckedLatestOther: false,
    otherAckedLatestMine: false,
    lastReactions: [],
    replyState: "awaiting_me",
  });

  const ackedByMe: ResourceItem = {
    ...awaitingItem,
    meta: {
      ...awaitingItem.meta,
      myAckedLatestOther: true,
      lastReactions: [{ type: "OK", count: 1, users: ["我"], hasMine: true }],
    },
  };
  const parsedAckedByMe = parseLarkxThreadMeta(ackedByMe);
  assert.equal(parsedAckedByMe.replyState, "none");
  assert.equal(parsedAckedByMe.myAckedLatestOther, true);
  assert.deepEqual(parsedAckedByMe.lastReactions, [
    { type: "OK", count: 1, users: ["我"], hasMine: true },
  ]);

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

  const ackedByOther: ResourceItem = {
    ...waitingItem,
    meta: {
      ...waitingItem.meta,
      otherAckedLatestMine: true,
      lastReactions: [{ type: "OK", count: 1, users: ["王小松"], hasMine: false }],
    },
  };
  assert.equal(parseLarkxThreadMeta(ackedByOther).replyState, "none");
  assert.equal(parseLarkxThreadMeta(ackedByOther).otherAckedLatestMine, true);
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
  assert.equal(full.count, 5);
  assert.ok(full.summary.startsWith("personal.replyMode.plain"));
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

test("both languages create a confirmation-first assistant and a calendar digest", () => {
  assert.deepEqual(LARKX_PRESET_IDS, ["assistant", "digest"]);
  for (const zh of [true, false]) {
    const assistant = buildLarkxPresetAutomation("assistant", "installed", "a", zh);
    const digest = buildLarkxPresetAutomation("digest", "installed", "a", zh);
    for (const input of [assistant, digest]) {
      assert.equal(input.memoryEnabled, true);
      assert.equal(input.workItem, false);
      assert.equal(input.notifyPolicy, "actionable");
      assert.deepEqual(input.destination, { mode: "topic", agentId: "a" });
      assert.match(input.prompt, /installed\/messages/);
    }
    assert.deepEqual(assistant.trigger, { kind: "schedule", schedule: { intervalMinutes: 30 } });
    assert.deepEqual(assistant.preRunHook, { kind: "larkx_assistant" });
    assert.match(assistant.prompt, /--state awaiting_me --since <since> --until <until>/);
    const plan = makeAutomationFromInput("batch", assistant);
    const source = editorEventSource(plan);
    assert.equal(source?.pluginId, "lever.larkx");
    assert.deepEqual(source?.config, {
      triggers: "mention,dm", quietSeconds: "45", ignoreMineOnly: "true",
    });
    const event = { ...plan, trigger: { kind: "event" as const, source, batchSize: 1 } };
    assert.deepEqual(scheduleInput(editorSchedule(event)), { intervalMinutes: 30 });
    assert.equal(editorEventSource(event), source);
    assert.ok(assistant.prompt.startsWith(zh ? "智能代回授权范围：无" : "Auto-reply scope: none"));
    assert.match(assistant.prompt, /--payload-label/);
    assert.match(assistant.prompt, /primary:/);
    assert.match(assistant.prompt, /subtle:/);
    assert.deepEqual(digest.trigger.schedule, {
      time: "19:00", weekdays: [1, 2, 3, 4, 5],
      timezone: Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC",
    });
    assert.deepEqual(digest.preRunHook, { kind: "larkx_digest" });
    assert.match(digest.prompt, /URGENT_CHECK/);
    assert.match(digest.prompt, /--status triage/);
    assert.match(digest.prompt, /--state waiting_on/);
  }
});

test("old tasks stay manageable without occupying either new slot", () => {
  const old = [
    ["飞书待办与承诺整理", "lever.larkx/messages --trigger mention,dm,my_reply lever work-items create"],
    ["飞书等待回复提醒", "lever.larkx/messages --state waiting_on"],
    ["每日进展与飞书汇总", "lever.larkx/messages lever context find"],
    ["飞书提问自动排查", "飞书高信号消息事件"],
  ].map(([name, prompt], i) => makeAutomationFromInput(name, {
    ...buildLarkxPresetAutomation(i === 3 ? "assistant" : "digest", "lever.larkx", "a", true),
    ...(i === 3 ? { trigger: { kind: "event" as const, source: { pluginId: "lever.larkx", contributionId: "messages" } } } : {}),
    preRunHook: undefined, name, prompt,
  }));
  const result = matchLarkxAutomations(old, "lever.larkx");
  assert.deepEqual(result.presetMatches, {});
  assert.deepEqual(result.customAutomations, old);
});
