import assert from "node:assert/strict";
import test from "node:test";
import type {
  Agent,
  Automation,
  AutomationRun,
  Issue,
  Overview,
} from "../src/api/types.gen.ts";
import { selectUnifiedAttentionItems } from "../src/features/inbox/attentionModel.ts";
import { isSilentOutcome } from "../src/features/automations/automationAttention.ts";

const agent = {
  id: "ag-ops",
  name: "Ops",
  createdAt: "2026-12-16T00:00:00Z",
  profile: { roots: [] },
} as unknown as Agent;

const actionablePlan = {
  id: "auto-ops",
  name: "On-call check",
  notifyPolicy: "actionable",
  destination: { mode: "topic", agentId: agent.id },
} as unknown as Automation;

function selectRun(run: AutomationRun, issues: Issue[] = [], plan = actionablePlan) {
  return selectUnifiedAttentionItems({
    hosts: [
      {
        hostId: "local",
        isRemote: false,
        overview: {
          agents: [agent],
          chats: [],
          conversations: [],
          runs: [],
          requests: [],
        } as unknown as Overview,
        automations: [plan],
        automationRuns: [run],
        issues,
      },
    ],
    nowMs: Date.parse("2026-12-16T12:00:00Z"),
  });
}

function completedRun(overrides: Partial<AutomationRun> = {}): AutomationRun {
  return {
    id: "arun-1",
    automationId: actionablePlan.id,
    name: actionablePlan.name,
    status: "completed",
    summary: "本轮无需要介入的事项，已静默结束",
    reportItems: ["巡检完成，无异常"],
    createdAt: "2026-12-16T11:50:00Z",
    notificationState: "quiet",
    execution: {
      taskId: "arun-1",
      chatId: "chat-1",
      sessionId: "sess-1",
      agentId: agent.id,
      runId: "run-1",
      status: "completed",
      done: false,
      notificationState: "quiet",
    },
    ...overrides,
  } as AutomationRun;
}

test("silent actionable run with a report list stays out of unified pending", () => {
  const result = selectRun(completedRun());
  assert.equal(result.pending.length, 0);
  assert.equal(result.domainCounts.automation, 0);
});

test("explicit notify and always-on reports keep their existing visibility", () => {
  const notified = selectRun(completedRun({ notificationState: "active" }));
  assert.deepEqual(notified.pending.map((item) => item.id), ["auto:local:arun-1"]);

  const always = selectRun(
    completedRun({ notificationState: "active" }),
    [],
    { ...actionablePlan, notifyPolicy: "always" },
  );
  assert.equal(always.pending.length, 1);
});

test("failed quiet automation remains visible", () => {
  const result = selectRun(
    completedRun({
      status: "failed",
      error: "check failed",
      notificationState: undefined,
      execution: undefined,
    }),
  );
  assert.deepEqual(result.pending.map((item) => item.id), ["auto:local:arun-1"]);
});

test("explicit manual proposal remains visible even when source run is quiet", () => {
  const proposal = {
    id: "issue-proposal",
    title: "Investigate stale alert",
    sourceKind: "manual",
    status: "triage",
    boardStatus: "triage",
    done: false,
    createdAt: "2026-12-16T11:50:00Z",
    updatedAt: "2026-12-16T11:50:00Z",
  } as unknown as Issue;
  const result = selectRun(
    completedRun({ workItemIds: [proposal.id] }),
    [proposal],
  );
  const card = result.pending.find((item) => item.id === "auto:local:arun-1");
  assert.ok(card);
  assert.equal(card.linkedIssues?.[0]?.id, proposal.id);
  assert.equal(result.domainCounts.works, 0);
});

test("quiet follow-up does not resurrect a card, but an active user follow-up can", () => {
  const quietFollowUp = completedRun({
    replyCount: 1,
    latestRunId: "run-2",
    latestStatus: "completed",
    latestSummary: "Nothing else",
    latestNotificationState: "quiet",
  });
  assert.equal(selectRun(quietFollowUp).pending.length, 0);

  const activeFollowUp = completedRun({
    replyCount: 1,
    latestRunId: "run-2",
    latestStatus: "completed",
    latestSummary: "Here is the requested result",
    latestNotificationState: "active",
  });
  assert.equal(selectRun(activeFollowUp).pending.length, 1);
});

test("quiet automation execution review is hidden without hiding manual review", () => {
  const automationIssue = {
    id: "arun-1",
    title: "On-call check",
    sourceKind: "automation",
    automationId: actionablePlan.id,
    status: "in_review",
    boardStatus: "review",
    done: false,
    execution: {
      taskId: "arun-1",
      runId: "run-1",
      status: "completed",
      notificationState: "quiet",
    },
  } as unknown as Issue;
  assert.equal(selectRun(completedRun(), [automationIssue]).pending.length, 0);

  const manualIssue = {
    ...automationIssue,
    id: "issue-manual-review",
    sourceKind: "manual",
    execution: {
      ...automationIssue.execution,
      notificationState: "quiet",
    },
  } as unknown as Issue;
  const manual = selectRun(completedRun(), [manualIssue]);
  assert.ok(manual.pending.some((item) => item.id === "work:local:issue-manual-review"));
});

test("run-level silent outcome overrides plan while legacy hosts keep plan fallback", () => {
  assert.equal(isSilentOutcome(completedRun(), actionablePlan), true);
  assert.equal(
    isSilentOutcome(completedRun({ notificationState: "active" }), actionablePlan),
    false,
  );
  assert.equal(
    isSilentOutcome(completedRun({ notificationState: undefined }), {
      ...actionablePlan,
      notifyPolicy: "silent",
      quiet: true,
    }),
    true,
  );
  assert.equal(
    isSilentOutcome(
      completedRun({ workItemIds: ["issue-proposal"] }),
      actionablePlan,
    ),
    false,
  );
});

test("silent scheduled reports stay out of pending even with a legacy active state or board mirror", () => {
  const plan = { ...actionablePlan, notifyPolicy: "silent", quiet: true } as Automation;
  const run = completedRun({
    trigger: "schedule",
    notificationState: "active",
    reportItems: ["检查 9 个仓库，同步 1 个"],
  });
  const execution = { ...run.execution!, notificationState: "active" as const };
  const mirror = {
    id: run.id, automationId: plan.id, sourceKind: "automation",
    status: "in_review", boardStatus: "review", execution,
  } as Issue;
  for (const notificationState of ["active", "quiet", undefined] as const) {
    const result = selectRun({ ...run, execution, notificationState }, [mirror], plan);
    assert.deepEqual(result.pending, []);
  }
  // The board can include older fires outside the recent automation feed.
  assert.deepEqual(selectRun(run, [{ ...mirror, id: "older" }], plan).pending, []);
  const notifiedMirror = {
    ...mirror, id: "notified", execution: { ...execution, explicitNotify: true },
  };
  assert.deepEqual(
    selectRun(run, [notifiedMirror], plan).pending.map(item => item.id),
    ["work:local:notified"],
  );
  for (const overrides of [
    { execution: { ...execution, explicitNotify: true } },
    { pendingNotificationRunId: execution.runId, reportItems: [] },
    { status: "failed", error: "sync failed" },
    { status: "waiting_user" },
    { error: "partial sync" },
    { workItemIds: ["proposal"] },
    { replyCount: 1, latestRunId: "reply", latestStatus: "completed", latestNotificationState: "active" },
  ] as Partial<AutomationRun>[]) {
    const result = selectRun({ ...run, execution, ...overrides }, [mirror], plan);
    assert.deepEqual(result.pending.map(item => item.id), ["auto:local:arun-1"]);
  }
});
