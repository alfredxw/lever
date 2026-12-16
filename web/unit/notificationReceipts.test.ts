import assert from "node:assert/strict";
import test from "node:test";
import type {
  AutomationRun,
  Issue,
  Overview,
  Run,
  ScriptNotification,
} from "../src/api/types.gen.ts";
import { selectUnifiedAttentionItems } from "../src/features/inbox/attentionModel.ts";
import { extractLiveTurnContext } from "../src/features/inbox/decisionContextModel.ts";

const original = {
  id: "fire",
  automationId: "watch",
  status: "completed",
  reportItems: ["Two decisions"],
  notificationState: "handled",
  execution: { sessionId: "topic", runId: "original", done: false },
} as AutomationRun;
const replied: AutomationRun = {
  ...original,
  replyCount: 1,
  latestStatus: "completed",
  latestRunId: "reply",
  latestNotificationState: "handled",
  latestSummary: "Sent",
};

function project(runs: AutomationRun[], read = false, issues: Issue[] = []) {
  return selectUnifiedAttentionItems({
    hosts: [
      {
        hostId: "host",
        isRemote: true,
        automationRuns: runs,
        overview: {
          conversations: [
            { id: "topic", unreadSequence: 12, readSequence: read ? 12 : 0 },
          ],
        } as Overview,
        issues,
      },
    ],
  });
}

test("historical receipts, unread action results and their automatic reviews do not reopen pending", () => {
  const review = {
    id: "fire",
    sourceKind: "automation",
    status: "in_review",
    boardStatus: "review",
    execution: { status: "completed", notificationState: "handled" },
  } as Issue;
  for (const row of [original, replied]) {
    const result = project([row], false, [review]);
    assert.equal(result.domainCounts.total, 0);
    assert.deepEqual(result.snoozed, []);
  }
});

test("partial actions keep the source card after a read, alongside a new fire of the same plan", () => {
  const partial: AutomationRun = {
    ...replied,
    notificationState: "active",
    pendingNotificationRunId: "original",
  };
  const next: AutomationRun = {
    ...original,
    id: "next",
    notificationState: "active",
    reportItems: [],
    pendingNotificationRunId: "new",
    createdAt: "2026-12-16T12:30:00Z",
  };
  for (const read of [false, true]) {
    const result = project([partial, next], read);
    assert.deepEqual(
      result.pending.map((item) => item.runId),
      ["new", "original"],
    );
    assert.equal(result.pending[1].title, "Two decisions");
    assert.deepEqual(
      project([replied, next], read).pending.map((item) => item.runId),
      ["new"],
    );
  }
});

test("pending choices omit receipts without touching the original conversation", () => {
  const cards = [
    { id: "one", acted: { actionId: "skip", runId: "reply" } },
    { id: "two", actions: [{ id: "confirm", label: "Confirm" }] },
  ] as ScriptNotification[];
  const run = {
    id: "original",
    status: "completed",
    sequence: 1,
    notifications: cards,
  } as Run;
  const context = extractLiveTurnContext({
    sessionRuns: [run],
    baseRunId: run.id,
  });
  assert.deepEqual(
    context.notifications.map((n) => n.id),
    ["two"],
  );
  assert.equal(context.targetRun?.id, "original");
  assert.equal(run.notifications?.length, 2);
});

test("fresh notifications, failures and independent proposals survive previous receipts", () => {
  const fresh = {
    ...replied,
    pendingNotificationRunId: "reply",
    latestNotificationState: "active",
  } as AutomationRun;
  assert.equal(project([fresh], true).pending[0]?.runId, "reply");
  const failed = {
    ...replied,
    latestStatus: "failed",
    latestError: "delivery failed",
    latestNotificationState: undefined,
  };
  assert.equal(project([failed], true).pending[0]?.effectiveStatus, "failed");
  const triage = {
    id: "manual",
    sourceKind: "manual",
    status: "triage",
  } as Issue;
  const result = project([{ ...replied, workItemIds: ["manual"] }], true, [
    triage,
  ]);
  assert.equal(result.pending[0]?.linkedIssues?.[0]?.id, "manual");
});

test("an actionable fire covers its own routine review, but not a deadline", () => {
  const decision = {
    ...original,
    pendingNotificationRunId: "original",
    notificationState: "active",
  } as AutomationRun;
  const review = {
    id: "fire",
    sourceKind: "automation",
    boardStatus: "review",
    status: "in_review",
  } as Issue;
  assert.equal(project([decision], false, [review]).domainCounts.total, 1);
  const deadline = { ...review, dueAt: Date.now() + 1000 };
  assert.equal(project([decision], false, [deadline]).domainCounts.works, 1);
});
