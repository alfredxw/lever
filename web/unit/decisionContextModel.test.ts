import assert from "node:assert/strict";
import test from "node:test";
import type { Run } from "../src/api/types.gen.ts";
import {
  extractLiveTurnContext,
  extractRunMarkdown,
} from "../src/features/inbox/decisionContextModel.ts";

function makeRun(
  overrides: Partial<Run> & { id: string; sequence: number },
): Run {
  return {
    chatId: "chat-1",
    sessionId: "sess-1",
    agentId: "ag-1",
    status: "completed",
    input: "",
    items: [],
    attachments: [],
    createdAt: "2026-12-14T09:00:00Z",
    startedAt: "2026-12-14T09:00:00Z",
    finishedAt: "2026-12-14T09:01:00Z",
    ...overrides,
  } as unknown as Run;
}

test("extractLiveTurnContext handles DESC /sessions/:id/runs order and isolates Topic watch cycles without leaking older runs", () => {
  const olderCycle = makeRun({
    id: "run-1606",
    sequence: 10,
    automationId: "auto-watch",
    finishedAt: "2026-12-14T08:06:00Z",
    items: [
      {
        id: "i1",
        kind: "text",
        text: "本轮仅 1 条私聊告警（私聊：邓波），无需处理。",
      },
    ] as Run["items"],
  });
  const currentCycle = makeRun({
    id: "run-1716",
    sequence: 20,
    automationId: "auto-watch",
    finishedAt: "2026-12-14T09:16:00Z",
    items: [
      {
        id: "i2",
        kind: "text",
        text: "收到新的 Oncall 追问：原账号 uid=2424839679259704 已确认全链路真实解封。\n\n拟代发草稿：请在 Eagleye 后台走解除处罚模块提交解除。\n\n如确认无误，回我「发吧」即可代发到群里。",
      },
    ] as Run["items"],
    notifications: [
      {
        id: "n1",
        title: "Eagleye P2:许一诺 新追问（待确认回复）",
        body: "【追问】我现在需要解封，该怎么操作？",
        severity: "info",
        createdAt: "2026-12-14T09:16:00Z",
      },
    ],
  });

  // Backend `/sessions/:id/runs` returns DESC order (newest at index 0, oldest last).
  const descRuns = [currentCycle, olderCycle];

  const currentCtx = extractLiveTurnContext({
    sessionRuns: descRuns,
    sessionId: "sess-1",
    baseRunId: "run-1716",
    preferredRunId: "run-1716",
  });
  assert.equal(currentCtx.phase, "ready");
  assert.equal(currentCtx.targetRun?.id, "run-1716");
  assert.equal(currentCtx.isolatedEarlierCycles, true);
  assert.ok(currentCtx.latestReply?.includes("uid=2424839679259704"));
  assert.ok(!currentCtx.latestReply?.includes("邓波"));
  assert.equal(currentCtx.notifications.length, 1);
  assert.equal(
    currentCtx.notifications[0].title,
    "Eagleye P2:许一诺 新追问（待确认回复）",
  );

  // Older cycle bounded by nextFireSequence=20 must never bleed into cycle 20.
  const olderCtx = extractLiveTurnContext({
    sessionRuns: descRuns,
    sessionId: "sess-1",
    baseRunId: "run-1606",
    preferredRunId: "run-1606",
    nextFireSequence: 20,
  });
  assert.equal(olderCtx.phase, "ready");
  assert.equal(olderCtx.targetRun?.id, "run-1606");
  assert.equal(olderCtx.followUpCount, 0);
  assert.ok(olderCtx.latestReply?.includes("邓波"));
});

test("extractLiveTurnContext overlays live active follow-up from overview.runs and transitions cleanly on completion", () => {
  const fireRun = makeRun({
    id: "run-1716",
    sequence: 20,
    automationId: "auto-watch",
    items: [
      { id: "i1", kind: "text", text: "草稿已就绪，回我「发吧」即可代发。" },
    ] as Run["items"],
  });
  const liveFollowUp = makeRun({
    id: "run-1717",
    sequence: 21,
    status: "running",
    input: "发吧",
    items: [
      { id: "t1", kind: "tool", title: "feishu_send", status: "running" },
    ] as Run["items"],
  });

  const executing = extractLiveTurnContext({
    sessionRuns: [fireRun],
    liveOverviewRuns: [liveFollowUp],
    sessionId: "sess-1",
    baseRunId: "run-1716",
  });
  assert.equal(executing.phase, "executing_followup");
  assert.equal(executing.targetRun?.id, "run-1717");
  assert.equal(executing.taskPrompt, "发吧");
  assert.equal(executing.followUpCount, 1);
  assert.equal(executing.recentTools.length, 1);

  const completedFollowUp = makeRun({
    id: "run-1717",
    sequence: 21,
    status: "completed",
    input: "发吧",
    finishedAt: "2026-12-14T09:17:02Z",
    items: [
      {
        id: "i2",
        kind: "text",
        text: "已发送到 Eagleye P2:许一诺 群并完成回读校验，巡检状态已同步更新。",
      },
    ] as Run["items"],
  });

  // DESC order from backend after completion
  const completed = extractLiveTurnContext({
    sessionRuns: [completedFollowUp, fireRun],
    sessionId: "sess-1",
    baseRunId: "run-1716",
  });
  assert.equal(completed.phase, "followup_completed");
  assert.equal(completed.targetRun?.id, "run-1717");
  assert.equal(completed.taskPrompt, "发吧");
  assert.ok(completed.latestReply?.includes("已发送到 Eagleye P2:许一诺 群"));
});

test("extractRunMarkdown preserves drafts written before a final notify tool while dropping short planning chatter", () => {
  // Case 1: Short planning chatter before tool + full final answer -> drop chatter
  const cleanReport = makeRun({
    id: "r-clean",
    sequence: 1,
    items: [
      { id: "1", kind: "text", text: "Let me check the logs." },
      { id: "2", kind: "tool", title: "check_logs", status: "completed" },
      {
        id: "3",
        kind: "text",
        text: "## Full Report\n\nAll services are healthy. Detailed verification across 4 regions completed with zero errors, latency p99 remained under 42ms, and no alerts were triggered during the last 30-minute window.",
      },
    ] as Run["items"],
  });
  const mdClean = extractRunMarkdown(cleanReport);
  assert.ok(mdClean?.startsWith("## Full Report"));
  assert.ok(!mdClean?.includes("Let me check"));

  // Case 2: Substantial draft before `lever run notify` + short closing line -> keep BOTH
  const draftThenNotify = makeRun({
    id: "r-draft",
    sequence: 2,
    items: [
      {
        id: "1",
        kind: "text",
        text: "排查结论：原账号 uid=2424839679259704 已确认全链路真实解封。\n\n拟代发群回复草稿：\n@许一诺 核实了原账号目前全链路已经真实解除，如果还有其他同类 uid 需要解封，请在 Eagleye 后台走「解除处罚」模块提交解除任务。",
      },
      { id: "2", kind: "tool", title: "lever run notify", status: "completed" },
      {
        id: "3",
        kind: "text",
        text: "如确认无误，回我「发吧」即可代发到群里。",
      },
    ] as Run["items"],
  });
  const mdDraft = extractRunMarkdown(draftThenNotify);
  assert.ok(mdDraft?.includes("拟代发群回复草稿"));
  assert.ok(mdDraft?.includes("回我「发吧」即可代发到群里"));

  // Case 3: Paused blocker with pre-tool reasoning and no trailing text -> keep pre-tool text
  const pausedBlocker = makeRun({
    id: "r-pause",
    sequence: 3,
    status: "waiting_user",
    items: [
      { id: "1", kind: "text", text: "Need approval before running migration." },
      { id: "2", kind: "tool", title: "migrate_db", status: "running" },
    ] as Run["items"],
  });
  assert.equal(
    extractRunMarkdown(pausedBlocker),
    "Need approval before running migration.",
  );
});
