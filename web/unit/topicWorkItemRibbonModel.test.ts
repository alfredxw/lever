import assert from "node:assert/strict";
import test from "node:test";
import type { Issue } from "../src/api/types.gen.ts";
import {
  findBoundExecutionIssue,
  resolveActionableWorkRibbonStage,
} from "../src/features/chat/topicWorkItemRibbonModel.ts";

function makeIssue(overrides: Partial<Issue>): Issue {
  return {
    id: "issue-1",
    sourceKind: "manual",
    source: "agent",
    title: "Add PR watch",
    status: "todo",
    boardStatus: "todo",
    done: false,
    createdAt: "2026-12-20T16:00:00Z",
    updatedAt: "2026-12-20T16:00:00Z",
    ...overrides,
  };
}

test("findBoundExecutionIssue ignores origin-only issues from discussion topics", () => {
  const discussionSessionId = "topic-discussion";
  const issues: Issue[] = [
    makeIssue({
      id: "spawned-todo",
      origin: {
        chatId: "chat-1",
        sessionId: discussionSessionId,
        runId: "run-1",
        topic: true,
      },
      status: "todo",
      boardStatus: "todo",
    }),
    makeIssue({
      id: "spawned-running-elsewhere",
      origin: {
        chatId: "chat-1",
        sessionId: discussionSessionId,
        runId: "run-1",
        topic: true,
      },
      status: "in_progress",
      boardStatus: "running",
      execution: {
        topic: true,
        record: "workItem",
        taskId: "spawned-running-elsewhere",
        chatId: "chat-exec",
        agentId: "agent-1",
        sessionId: "topic-dedicated-exec",
        runId: "run-exec",
        status: "running",
        done: false,
      },
    }),
  ];

  assert.equal(
    findBoundExecutionIssue(issues, discussionSessionId),
    undefined,
  );
  assert.equal(
    findBoundExecutionIssue(issues, "topic-dedicated-exec")?.id,
    "spawned-running-elsewhere",
  );
});

test("findBoundExecutionIssue prefers explicit effectiveTaskId", () => {
  const issues: Issue[] = [
    makeIssue({ id: "issue-a" }),
    makeIssue({
      id: "issue-b",
      execution: {
        topic: true,
        record: "workItem",
        taskId: "issue-b",
        chatId: "chat-1",
        agentId: "agent-1",
        sessionId: "session-1",
        runId: "run-1",
        status: "completed",
        done: false,
      },
    }),
  ];

  assert.equal(
    findBoundExecutionIssue(issues, "session-1", "issue-a")?.id,
    "issue-a",
  );
  assert.equal(
    findBoundExecutionIssue(issues, "session-1")?.id,
    "issue-b",
  );
});

test("resolveActionableWorkRibbonStage only shows plan_ready and review", () => {
  const reviewIssue = makeIssue({
    status: "in_review",
    boardStatus: "review",
  });

  // Executing or planning while active: hidden.
  assert.equal(
    resolveActionableWorkRibbonStage(reviewIssue, {
      isRunning: true,
      latestRun: { status: "running", disableWriteTools: false },
    }),
    null,
  );
  assert.equal(
    resolveActionableWorkRibbonStage(reviewIssue, {
      isRunning: true,
      latestRun: { status: "running", disableWriteTools: true },
    }),
    null,
  );

  // Completed read-only plan run: plan_ready.
  assert.equal(
    resolveActionableWorkRibbonStage(
      makeIssue({ status: "in_progress", boardStatus: "running" }),
      {
        isRunning: false,
        latestRun: { status: "completed", disableWriteTools: true },
      },
    ),
    "plan_ready",
  );

  // Ready for review after normal execution: review.
  assert.equal(
    resolveActionableWorkRibbonStage(reviewIssue, {
      isRunning: false,
      latestRun: { status: "completed", disableWriteTools: false },
    }),
    "review",
  );

  // Passive states: todo, done, cancelled stay hidden.
  assert.equal(
    resolveActionableWorkRibbonStage(makeIssue({ status: "todo", boardStatus: "todo" }), {
      isRunning: false,
      latestRun: { status: "completed", disableWriteTools: false },
    }),
    null,
  );
  assert.equal(
    resolveActionableWorkRibbonStage(
      makeIssue({ status: "done", boardStatus: "done", done: true }),
      {
        isRunning: false,
        latestRun: { status: "completed", disableWriteTools: true },
      },
    ),
    null,
  );
  assert.equal(
    resolveActionableWorkRibbonStage(
      makeIssue({ status: "cancelled", boardStatus: "review" }),
      {
        isRunning: false,
        latestRun: { status: "completed", disableWriteTools: false },
      },
    ),
    null,
  );
});
