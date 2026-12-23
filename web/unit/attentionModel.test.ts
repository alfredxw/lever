import assert from "node:assert/strict";
import test from "node:test";
import type {
  Agent,
  Automation,
  AutomationRun,
  Chat,
  Conversation,
  Issue,
  Overview,
  PRWatchAlert,
  Request,
  Run,
  ScriptDecision,
} from "../src/api/types.gen.ts";
import type { NodeDescriptor } from "../src/api/hub.gen.ts";
import {
  isBatchCleanableItem,
  isRunningBlockerItem,
} from "../src/features/inbox/floatingStackModel.ts";
import {
  bindingModeOfAttentionItem,
  buildCardQuoteForSecretary,
  findSecretaryAgent,
  formatWaitDuration,
  isProtectedAttentionSessionItem,
  selectAttentionItems,
  selectUnifiedAttentionItems,
  type RemoteNodeSnapshot,
} from "../src/features/inbox/attentionModel.ts";

function makeAgent(id: string, name: string): Agent {
  return {
    id,
    name,
    createdAt: "2026-12-12T00:00:00Z",
    profile: { roots: [] },
  } as unknown as Agent;
}

function makeChat(id: string, agentId: string, title: string): Chat {
  return {
    id,
    agentId,
    title,
    updatedAt: "2026-12-12T10:00:00Z",
  } as unknown as Chat;
}

function makeConv(
  id: string,
  chatId: string,
  agentId: string,
  title: string,
  kind: "main" | "topic" = "topic",
): Conversation {
  return {
    id,
    chatId,
    agentId,
    kind,
    title,
    createdAt: "2026-12-12T10:00:00Z",
    messageAt: "2026-12-12T10:05:00Z",
  } as unknown as Conversation;
}

function makeReq(overrides: Partial<Request> & { id: string }): Request {
  return {
    runId: "run-1",
    chatId: "chat-1",
    sessionId: "sess-1",
    kind: "approval",
    title: "Run go test",
    detail: "go test ./...",
    questions: [],
    status: "pending",
    ...overrides,
  };
}

test("selectAttentionItems aggregates local, remote online, and script decisions oldest-first while excluding offline & non-pending", () => {
  const localOverview = {
    agents: [makeAgent("ag-local", "Lever Core")],
    chats: [makeChat("chat-1", "ag-local", "Main")],
    conversations: [makeConv("sess-1", "chat-1", "ag-local", "Reconnect fix")],
    runs: [
      {
        id: "run-1",
        chatId: "chat-1",
        sessionId: "sess-1",
        agentId: "ag-local",
        status: "waiting_user",
        startedAt: "2026-12-12T10:10:00Z",
      } as unknown as Run,
    ],
    requests: [
      makeReq({ id: "req-local", nodeId: "node-local" }),
      makeReq({ id: "req-done", status: "answered" }),
    ],
  } as unknown as Overview;

  const onlineRemote: RemoteNodeSnapshot = {
    node: {
      nodeId: "node-remote",
      name: "Build Mac",
      online: true,
      canControl: false,
      draining: false,
    } as NodeDescriptor,
    agents: [makeAgent("ag-remote", "Release Bot")],
    chats: [makeChat("chat-r", "ag-remote", "Deploy")],
    conversations: [makeConv("sess-r", "chat-r", "ag-remote", "Docs publish")],
    requests: [
      makeReq({
        id: "req-remote",
        nodeId: "node-remote",
        chatId: "chat-r",
        sessionId: "sess-r",
        kind: "question",
        title: "Confirm domain?",
      }),
    ],
    cursor: 1,
  };

  const offlineRemote: RemoteNodeSnapshot = {
    node: {
      nodeId: "node-off",
      name: "Sleepy Box",
      online: false,
      canControl: true,
      draining: false,
    } as NodeDescriptor,
    agents: [makeAgent("ag-off", "Offline Agent")],
    chats: [],
    conversations: [],
    requests: [makeReq({ id: "req-stale", nodeId: "node-off" })],
    cursor: 1,
  };

  const scriptDecisions: ScriptDecision[] = [
    {
      id: "dec-1",
      title: "Publish production docs",
      source: "publish-docs.sh",
      status: "pending",
      createdAt: "2026-12-12T09:50:00Z",
    } as ScriptDecision,
  ];

  const result = selectAttentionItems({
    overview: localOverview,
    remoteNodes: [onlineRemote, offlineRemote],
    scriptDecisions,
    localNodeId: "node-local",
  });

  assert.equal(result.length, 3);
  assert.equal(result[0].id, "script:dec-1");
  assert.equal(result[0].kind, "script");
  assert.equal(result[1].request?.id, "req-remote");
  assert.equal(result[1].kind, "question");
  assert.equal(result[1].isRemote, true);
  assert.equal(result[1].canControl, false);
  assert.equal(result[2].request?.id, "req-local");
  assert.equal(result[2].isRemote, false);
  assert.equal(result[2].canControl, true);
});

test("formatWaitDuration formats Chinese and English durations cleanly", () => {
  const now = Date.parse("2026-12-12T12:00:00Z");
  assert.equal(formatWaitDuration(now - 20_000, now, true), "刚刚");
  assert.equal(formatWaitDuration(now - 20_000, now, false), "Just now");
  assert.equal(formatWaitDuration(now - 9 * 60_000, now, true), "9 分钟前");
  assert.equal(formatWaitDuration(now - 2 * 3600_000, now, false), "2h ago");
});

test("selectAttentionItems multi-host mode attributes hostId across equal agent/request IDs and excludes offline hosts", () => {
  const sharedAgent = makeAgent("shared-agent", "Notes");
  const sharedChat = makeChat("shared-chat", "shared-agent", "Main");
  const sharedConv = makeConv("shared-sess", "shared-chat", "shared-agent", "Deploy");
  const sharedReq = makeReq({
    id: "req-1",
    chatId: "shared-chat",
    sessionId: "shared-sess",
    kind: "approval",
    title: "Run deploy",
  });
  const sharedOverview = {
    agents: [sharedAgent],
    chats: [sharedChat],
    conversations: [sharedConv],
    runs: [
      {
        id: "run-1",
        chatId: "shared-chat",
        sessionId: "shared-sess",
        agentId: "shared-agent",
        status: "waiting_user",
        startedAt: "2026-12-12T10:10:00Z",
      } as unknown as Run,
    ],
    requests: [sharedReq],
  } as unknown as Overview;

  const result = selectAttentionItems({
    hosts: [
      {
        hostId: "local",
        isRemote: false,
        overview: sharedOverview,
        scriptDecisions: [
          {
            id: "dec-local",
            title: "Local confirm",
            source: "local.sh",
            status: "pending",
            createdAt: "2026-12-12T09:50:00Z",
          } as ScriptDecision,
        ],
      },
      {
        hostId: "MacBook",
        isRemote: true,
        node: {
          nodeId: "MacBook",
          name: "MacBook",
          online: true,
          canControl: true,
          draining: false,
        } as NodeDescriptor,
        overview: sharedOverview,
      },
      {
        hostId: "OfflineBox",
        isRemote: true,
        node: {
          nodeId: "OfflineBox",
          name: "OfflineBox",
          online: false,
          canControl: true,
          draining: false,
        } as NodeDescriptor,
        overview: sharedOverview,
      },
    ],
  });

  assert.equal(result.length, 3);
  assert.equal(result[0].hostId, "local");
  assert.equal(result[0].kind, "script");
  const reqHosts = result.slice(1).map((item) => item.hostId).sort();
  assert.deepEqual(reqHosts, ["MacBook", "local"]);
  const remoteItem = result.find((item) => item.hostId === "MacBook")!;
  assert.equal(remoteItem.isRemote, true);
  assert.equal(remoteItem.nodeName, "MacBook");
  assert.equal(remoteItem.canControl, true);
});

test("findSecretaryAgent prefers local starter Lever preset and skips archived or offline hosts", () => {
  const remoteStarter: Agent = {
    ...makeAgent("ag-remote-lever", "Lever"),
    avatar: { kind: "preset", value: "lever" },
  };
  const localStarter: Agent = {
    ...makeAgent("ag-local-lever", "Lever"),
    avatar: { kind: "preset", value: "lever" },
  };
  const archivedStarter: Agent = {
    ...makeAgent("ag-arch", "Lever"),
    archived: true,
    avatar: { kind: "preset", value: "lever" },
  };
  const fallbackNamed = makeAgent("ag-named", "Lever");

  const preferred = findSecretaryAgent([
    {
      hostId: "remote-1",
      isRemote: true,
      node: { nodeId: "remote-1", name: "Mac", online: true } as NodeDescriptor,
      overview: { agents: [remoteStarter] } as unknown as Overview,
    },
    {
      hostId: "local",
      isRemote: false,
      overview: { agents: [archivedStarter, localStarter] } as unknown as Overview,
    },
  ]);
  assert.equal(preferred?.hostId, "local");
  assert.equal(preferred?.agent.id, "ag-local-lever");

  const fallback = findSecretaryAgent([
    {
      hostId: "offline",
      isRemote: true,
      node: { nodeId: "offline", name: "Off", online: false } as NodeDescriptor,
      overview: { agents: [remoteStarter] } as unknown as Overview,
    },
    {
      hostId: "local",
      isRemote: false,
      overview: { agents: [archivedStarter, fallbackNamed] } as unknown as Overview,
    },
  ]);
  assert.equal(fallback?.agent.id, "ag-named");
});

test("selectUnifiedAttentionItems merges agents, automations, and works with deduplication and snoozed separation", () => {
  const now = Date.parse("2026-12-12T12:00:00Z");
  const coreAgent = makeAgent("ag-core", "Codex Core");
  const opsAgent = makeAgent("ag-ops", "Ops Oncall");
  const overview = {
    agents: [coreAgent, opsAgent],
    chats: [makeChat("chat-1", "ag-core", "Main")],
    conversations: [makeConv("sess-1", "chat-1", "ag-core", "Deploy check")],
    runs: [
      {
        id: "run-wait",
        chatId: "chat-1",
        sessionId: "sess-1",
        agentId: "ag-core",
        status: "waiting_user",
        startedAt: "2026-12-12T11:50:00Z",
      } as unknown as Run,
    ],
    requests: [makeReq({ id: "req-1", runId: "run-wait" })],
  } as unknown as Overview;

  const automations: Automation[] = [
    {
      id: "auto-deliver",
      name: "Nightly Audit",
      notifyPolicy: "actionable",
      destination: { mode: "topic", agentId: "ag-ops" },
    } as unknown as Automation,
    {
      id: "auto-silent",
      name: "Quiet Heartbeat",
      notifyPolicy: "silent",
      quiet: true,
      destination: { mode: "topic", agentId: "ag-ops" },
    } as unknown as Automation,
  ];

  const automationRuns: AutomationRun[] = [
    // Duplicate of pending request run-wait -> should be deduplicated out
    {
      id: "arun-dup-req",
      automationId: "auto-deliver",
      name: "Nightly Audit",
      status: "waiting_user",
      createdAt: "2026-12-12T11:50:00Z",
      execution: { runId: "run-wait", chatId: "chat-1", sessionId: "sess-1" },
    } as unknown as AutomationRun,
    // Actionable automation deliverable with linked triage work item
    {
      id: "arun-ok",
      automationId: "auto-deliver",
      name: "Nightly Audit",
      status: "completed",
      summary: "Found 2 stale flags",
      reportItems: ["Remove flag A"],
      workItemIds: ["iss-linked"],
      createdAt: "2026-12-12T11:30:00Z",
    } as unknown as AutomationRun,
    // Locally snoozed automation failure -> should go to snoozed[]
    {
      id: "arun-snoozed",
      automationId: "auto-deliver",
      name: "Nightly Audit",
      status: "failed",
      error: "Transient timeout",
      createdAt: "2026-12-12T11:00:00Z",
    } as unknown as AutomationRun,
    // Silent healthy run -> should NOT surface
    {
      id: "arun-silent",
      automationId: "auto-silent",
      name: "Quiet Heartbeat",
      status: "completed",
      summary: "All good",
      reportItems: ["OK"],
      createdAt: "2026-12-12T11:40:00Z",
    } as unknown as AutomationRun,
  ];

  const issues: Issue[] = [
    // Linked to arun-ok -> deduplicated out of works[]
    {
      id: "iss-linked",
      title: "Remove flag A",
      status: "triage",
      createdAt: "2026-12-12T11:30:00Z",
      updatedAt: "2026-12-12T11:30:00Z",
    } as unknown as Issue,
    // Standalone external triage issue -> surfaced in works[]
    {
      id: "iss-triage",
      title: "Customer dark mode report",
      status: "triage",
      sourceName: "GitHub",
      assigneeAgentId: "ag-core",
      createdAt: "2026-12-12T10:00:00Z",
      updatedAt: "2026-12-12T11:10:00Z",
    } as unknown as Issue,
    // Deadline due soon -> surfaced ahead of triage in works[]
    {
      id: "iss-deadline",
      title: "v0.6 release review",
      status: "todo",
      dueAt: now + 2 * 3600_000,
      createdAt: "2026-12-12T09:00:00Z",
      updatedAt: "2026-12-12T10:00:00Z",
    } as unknown as Issue,
    // Actively snoozed work item -> goes to snoozed[]
    {
      id: "iss-snoozed",
      title: "ARM64 doc polish",
      status: "triage",
      snoozedUntil: now + 24 * 3600_000,
      createdAt: "2026-12-12T08:00:00Z",
      updatedAt: "2026-12-12T08:00:00Z",
    } as unknown as Issue,
  ];

  const res = selectUnifiedAttentionItems({
    hosts: [
      {
        hostId: "local",
        isRemote: false,
        overview,
        automations,
        automationRuns,
        issues,
      },
    ],
    nowMs: now,
    locallySnoozedUntil: {
      "auto:local:arun-snoozed": now + 12 * 3600_000,
    },
  });

  assert.deepEqual(res.domainCounts, {
    agent: 1,
    automation: 1,
    works: 2,
    total: 4,
  });
  assert.equal(res.pending[0].domain, "agent");
  assert.equal(res.pending[1].id, "auto:local:arun-ok");
  assert.equal(res.pending[1].linkedIssues?.length, 1);
  assert.equal(res.pending[1].linkedIssues?.[0].id, "iss-linked");
  const quote = buildCardQuoteForSecretary(res.pending[1], true);
  assert.equal(quote.role, "assistant");
  assert.ok(quote.text.includes("Found 2 stale flags"));
  assert.ok(quote.text.includes("Remove flag A"));
  const liveQuote = buildCardQuoteForSecretary(
    res.pending[1],
    true,
    "Full live markdown with complete reply draft",
  );
  assert.ok(liveQuote.text.includes("Full live markdown with complete reply draft"));
  assert.equal(res.pending[2].id, "work:local:iss-deadline");
  assert.equal(res.pending[2].workReason, "deadline");
  assert.equal(res.pending[3].id, "work:local:iss-triage");
  assert.equal(res.pending[3].workReason, "triage");
  assert.equal(res.snoozed.length, 2);
  assert.deepEqual(
    res.snoozed.map((s) => s.id),
    ["auto:local:arun-snoozed", "work:local:iss-snoozed"],
  );
});

test("selectUnifiedAttentionItems syncs cards with Topic follow-up progress under Option 1 conservative rules", () => {
  const now = Date.parse("2026-12-14T10:00:00Z");
  const opsAgent = makeAgent("ag-ops", "Ops Oncall");
  const convCleared: Conversation = {
    ...makeConv("sess-cleared", "chat-1", "ag-ops", "Cleared topic"),
    unreadSequence: 5,
    readSequence: 5,
    clearedSequence: 5,
  };
  const convRepliedRead: Conversation = {
    ...makeConv("sess-replied-read", "chat-1", "ag-ops", "Fixed in topic"),
    unreadSequence: 6,
    readSequence: 6,
  };
  const convRepliedUnread: Conversation = {
    ...makeConv("sess-replied-unread", "chat-1", "ag-ops", "Waiting to read fix"),
    unreadSequence: 8,
    readSequence: 3,
  };
  const convGlancedOnly: Conversation = {
    ...makeConv("sess-glanced", "chat-1", "ag-ops", "Glanced report"),
    unreadSequence: 2,
    readSequence: 2,
  };
  const convRunning: Conversation = {
    ...makeConv("sess-running", "chat-1", "ag-ops", "Currently running"),
    unreadSequence: 4,
    readSequence: 2,
  };
  const convWorkReviewed: Conversation = {
    ...makeConv("sess-work-done", "chat-1", "ag-ops", "Work finished in topic"),
    unreadSequence: 9,
    readSequence: 9,
  };

  const overview = {
    agents: [opsAgent],
    chats: [makeChat("chat-1", "ag-ops", "Ops")],
    conversations: [
      convCleared,
      convRepliedRead,
      convRepliedUnread,
      convGlancedOnly,
      convRunning,
      convWorkReviewed,
    ],
    runs: [
      {
        id: "run-active",
        chatId: "chat-1",
        sessionId: "sess-running",
        agentId: "ag-ops",
        status: "running",
        startedAt: "2026-12-14T09:59:00Z",
      } as unknown as Run,
    ],
    requests: [],
  } as unknown as Overview;

  const automations: Automation[] = [
    {
      id: "auto-1",
      name: "Stability Check",
      notifyPolicy: "actionable",
      destination: { mode: "topic", agentId: "ag-ops" },
    } as unknown as Automation,
    {
      id: "auto-2",
      name: "PR Audit",
      notifyPolicy: "actionable",
      destination: { mode: "topic", agentId: "ag-ops" },
    } as unknown as Automation,
    {
      id: "auto-3",
      name: "Docs Sync",
      notifyPolicy: "actionable",
      destination: { mode: "topic", agentId: "ag-ops" },
    } as unknown as Automation,
    {
      id: "auto-4",
      name: "Metric Watch",
      notifyPolicy: "actionable",
      destination: { mode: "topic", agentId: "ag-ops" },
    } as unknown as Automation,
    {
      id: "auto-5",
      name: "Canary Check",
      notifyPolicy: "actionable",
      destination: { mode: "topic", agentId: "ag-ops" },
    } as unknown as Automation,
  ];

  const automationRuns: AutomationRun[] = [
    // 1) Plain report Topic explicitly cleared -> auto-graduated!
    {
      id: "arun-cleared",
      automationId: "auto-1",
      name: "Stability Check",
      status: "completed",
      summary: "Daily stability summary",
      reportItems: ["All probes nominal"],
      createdAt: "2026-12-14T09:00:00Z",
      execution: { chatId: "chat-1", sessionId: "sess-cleared", runId: "r-c1", topic: true },
    } as unknown as AutomationRun,
    // 1b) Unresolved failed automation even if session has clearedSequence -> protected!
    {
      id: "arun-cleared-failed",
      automationId: "auto-1",
      name: "Stability Check",
      status: "failed",
      error: "Old timeout",
      createdAt: "2026-12-14T09:05:00Z",
      execution: { chatId: "chat-1", sessionId: "sess-cleared", runId: "r-cf1", topic: true },
    } as unknown as AutomationRun,
    // 2) Failed round 1, user replied in Topic, round 2 completed & user read it -> auto-graduated!
    {
      id: "arun-replied-read",
      automationId: "auto-2",
      name: "PR Audit",
      status: "failed",
      error: "Initial lint error",
      replyCount: 1,
      latestRunId: "r-rr2",
      latestStatus: "completed",
      latestSummary: "Lint fixed and all tests pass",
      createdAt: "2026-12-14T09:10:00Z",
      execution: { chatId: "chat-1", sessionId: "sess-replied-read", runId: "r-rr1", topic: true },
    } as unknown as AutomationRun,
    // 3) Failed round 1, user replied in Topic, round 2 completed & STILL UNREAD -> kept, synced to round 2!
    {
      id: "arun-replied-unread",
      automationId: "auto-3",
      name: "Docs Sync",
      status: "failed",
      error: "Old 502 error",
      replyCount: 2,
      latestRunId: "r-ru2",
      latestStatus: "completed",
      latestSummary: "Merged PR #428 and verified recovery",
      latestActivityAt: "2026-12-14T09:50:00Z",
      createdAt: "2026-12-14T09:20:00Z",
      execution: { chatId: "chat-1", sessionId: "sess-replied-unread", runId: "r-ru1", topic: true },
    } as unknown as AutomationRun,
    // 4) Plain completed report with NO pending decisions/triage, explicitly read in Topic -> auto-graduated!
    {
      id: "arun-glanced",
      automationId: "auto-4",
      name: "Metric Watch",
      status: "completed",
      summary: "Latency crept up 12%",
      reportItems: ["Investigate DB query plan"],
      createdAt: "2026-12-14T09:30:00Z",
      execution: { chatId: "chat-1", sessionId: "sess-glanced", runId: "r-g1", topic: true },
    } as unknown as AutomationRun,
    // 4b) Pending actionable decision card merely read (not clicked/replied) -> KEPT!
    {
      id: "arun-glanced-decision",
      automationId: "auto-4",
      name: "Metric Watch",
      status: "completed",
      summary: "Confirm scaling replica count",
      pendingNotificationRunId: "r-gd1",
      createdAt: "2026-12-14T09:31:00Z",
      execution: { chatId: "chat-1", sessionId: "sess-glanced", runId: "r-gd1", topic: true },
    } as unknown as AutomationRun,
    // 5) Follow-up actively running right now -> temporarily hidden!
    {
      id: "arun-running",
      automationId: "auto-5",
      name: "Canary Check",
      status: "failed",
      error: "Canary warning",
      replyCount: 1,
      latestRunId: "run-active",
      latestStatus: "running",
      createdAt: "2026-12-14T09:40:00Z",
      execution: { chatId: "chat-1", sessionId: "sess-running", runId: "r-run1", topic: true },
    } as unknown as AutomationRun,
  ];

  const issues: Issue[] = [
    // Review issue where user replied in Topic & read latest completed round -> auto-graduated!
    {
      id: "iss-reviewed-in-topic",
      title: "Fix mobile retry",
      status: "in_review",
      boardStatus: "review",
      done: false,
      execution: {
        chatId: "chat-1",
        sessionId: "sess-work-done",
        runId: "w-2",
        status: "completed",
        replyCount: 1,
      },
      createdAt: "2026-12-14T08:00:00Z",
      updatedAt: "2026-12-14T09:45:00Z",
    } as unknown as Issue,
    // External triage item -> strictly preserved!
    {
      id: "iss-triage-keep",
      title: "New external bug report",
      status: "triage",
      boardStatus: "triage",
      done: false,
      createdAt: "2026-12-14T08:30:00Z",
      updatedAt: "2026-12-14T08:30:00Z",
    } as unknown as Issue,
  ];

  const res = selectUnifiedAttentionItems({
    hosts: [
      {
        hostId: "local",
        isRemote: false,
        overview,
        automations,
        automationRuns,
        issues,
      },
    ],
    nowMs: now,
  });

  assert.deepEqual(
    res.pending.map((item) => item.id),
    [
      "auto:local:arun-replied-unread",
      "auto:local:arun-glanced-decision",
      "auto:local:arun-cleared-failed",
      "work:local:iss-triage-keep",
    ],
  );
  const updated = res.pending[0];
  assert.equal(updated.effectiveStatus, "completed");
  assert.equal(updated.topicUpdated, true);
  assert.equal(updated.followUpCount, 2);
  assert.equal(updated.title, "Merged PR #428 and verified recovery");
  assert.equal(updated.runId, "r-ru2");
});

test("selectUnifiedAttentionItems respects server-persisted automation run snoozedUntil and covers linked issues", () => {
  const now = Date.parse("2026-12-17T10:00:00Z");
  const overview = {
    agents: [{ id: "ag-core", name: "Core Agent" }],
    chats: [],
    conversations: [],
    runs: [],
    requests: [],
  } as unknown as Overview;
  const automations: Automation[] = [
    {
      id: "plan-digest",
      name: "Daily Digest",
      notifyPolicy: "always",
      destination: { mode: "topic", agentId: "ag-core" },
    } as unknown as Automation,
  ];
  const automationRuns: AutomationRun[] = [
    {
      id: "arun-server-snoozed",
      automationId: "plan-digest",
      name: "Daily Digest",
      trigger: "schedule",
      status: "completed",
      done: false,
      snoozedUntil: now + 3 * 3600_000,
      createdAt: "2026-12-17T08:00:00Z",
      finishedAt: "2026-12-17T08:02:00Z",
      reportItems: ["2 pending PRs"],
      workItemIds: ["iss-linked-snoozed"],
      notificationState: "active",
    } as unknown as AutomationRun,
  ];
  const issues: Issue[] = [
    {
      id: "iss-linked-snoozed",
      title: "Review PR #99",
      status: "triage",
      boardStatus: "triage",
      done: false,
      createdAt: "2026-12-17T08:02:00Z",
      updatedAt: "2026-12-17T08:02:00Z",
    } as unknown as Issue,
  ];

  const res = selectUnifiedAttentionItems({
    hosts: [
      {
        hostId: "local",
        isRemote: false,
        overview,
        automations,
        automationRuns,
        issues,
      },
    ],
    nowMs: now,
  });

  assert.deepEqual(res.pending, []);
  assert.deepEqual(
    res.snoozed.map((i) => i.id),
    ["auto:local:arun-server-snoozed"],
  );
  assert.equal(res.snoozed[0].snoozedUntil, now + 3 * 3600_000);
});

test("receipts follow the result, not the newest message in its session", () => {
  const report = (id: string, reportState: "read" | "unread" | "kept", sequence: number) =>
    ({
      id,
      name: "Daily",
      automationId: "plan",
      status: "completed",
      notificationState: "active",
      reportItems: ["Daily status"],
      execution: {
        runId: id, sessionId: "topic", chatId: "chat", resultSequence: sequence,
        reportState, sessionRead: reportState !== "read",
      },
    }) as unknown as AutomationRun;
  const old = report("old", "read", 12);
  const kept = report("kept", "kept", 13);
  const latest = report("latest", "unread", 17);
  const decision = { ...old, id: "decision", pendingNotificationRunId: "choice" };
  const issue = {
    id: "old", sourceKind: "automation", status: "in_review", boardStatus: "review",
    execution: old.execution,
  } as Issue;
  const host = {
    hostId: "local", isRemote: false,
    overview: {
      conversations: [{ id: "topic", readSequence: 12, unreadSequence: 17 }],
    } as Overview,
    automationRuns: [old, latest, kept, decision],
    issues: [issue],
  };
  const result = selectUnifiedAttentionItems({ hosts: [host] });
  assert.deepEqual(result.readReports.map((v) => v.report), [
    { id: "old", runId: "old", sequence: 12 },
  ]);
  assert.deepEqual(result.pending.map((v) => v.automationRun?.id).sort(), [
    "decision", "kept", "latest",
  ]);
  assert.equal(result.pending.find((v) => v.automationRun?.id === "decision")?.report, undefined);
  assert.equal(result.domainCounts.total, 3);
  // No revival when the original automation leaves the recent feed.
  assert.equal(selectUnifiedAttentionItems({ hosts: [{ ...host, automationRuns: [] }] }).pending.length, 0);
});

test("an explicit snooze wins over automatic report dismissal", () => {
  const run = {
    id: "r", automationId: "a", name: "Later", status: "completed",
    reportItems: ["Summary"], snoozedUntil: 3000,
    execution: { sessionId: "s", runId: "run", resultSequence: 7, reportState: "read" },
  } as unknown as AutomationRun;
  const hosts = [{ hostId: "local", isRemote: false, automationRuns: [run] }];
  assert.equal(selectUnifiedAttentionItems({ hosts, nowMs: 2000 }).snoozed.length, 1);
  assert.equal(selectUnifiedAttentionItems({ hosts, nowMs: 4000 }).pending.length, 1);
});

test("binding modes protect recovery & decision cards and decouple board_state from sidebar clear", () => {
  const now = Date.parse("2026-12-18T10:00:00Z");
  const convCleared = {
    id: "sess-cleared",
    chatId: "chat-1",
    agentId: "ag-1",
    kind: "topic",
    title: "Cleared topic",
    unreadSequence: 5,
    readSequence: 5,
    clearedSequence: 5,
  };
  const overview = {
    agents: [makeAgent("ag-1", "Ops")],
    chats: [makeChat("chat-1", "ag-1", "Ops")],
    conversations: [convCleared],
    runs: [],
    requests: [],
  } as unknown as Overview;

  const failedRun = {
    id: "arun-fail",
    automationId: "plan-1",
    name: "Nightly Sync",
    status: "failed",
    error: "401 expired",
    createdAt: "2026-12-18T08:00:00Z",
    execution: { sessionId: "sess-cleared", chatId: "chat-1", runId: "r-f1", topic: true },
  } as unknown as AutomationRun;
  const recoveredRun = {
    id: "arun-recovered",
    automationId: "plan-2",
    name: "Retry Sync",
    status: "failed",
    error: "initial 401",
    replyCount: 1,
    latestRunId: "r-rec2",
    latestStatus: "completed",
    latestSummary: "Recovered cleanly",
    createdAt: "2026-12-18T08:30:00Z",
    execution: {
      sessionId: "sess-cleared",
      chatId: "chat-1",
      runId: "r-rec1",
      topic: true,
      reportState: "read",
      resultSequence: 5,
    },
  } as unknown as AutomationRun;
  const reviewIssue = {
    id: "iss-review-board",
    title: "PR #418 review",
    status: "in_review",
    boardStatus: "review",
    done: false,
    execution: {
      chatId: "chat-1",
      sessionId: "sess-cleared",
      runId: "r-rev1",
      status: "completed",
      sessionCleared: true,
    },
    createdAt: "2026-12-18T07:00:00Z",
    updatedAt: "2026-12-18T07:30:00Z",
  } as unknown as Issue;

  const host = {
    hostId: "local",
    isRemote: false,
    overview,
    automations: [],
    automationRuns: [failedRun, recoveredRun],
    issues: [reviewIssue],
  };

  // Default recoveryAutoConverge=true: recoveredRun auto-converges, while
  // unresolved failedRun and board_state reviewIssue stay visible despite cleared session.
  const autoOn = selectUnifiedAttentionItems({ hosts: [host], nowMs: now, recoveryAutoConverge: true });
  assert.deepEqual(
    autoOn.pending.map((i) => i.id),
    ["auto:local:arun-fail", "work:local:iss-review-board"],
  );
  assert.equal(bindingModeOfAttentionItem(autoOn.pending[0]), "recovery");
  assert.equal(isProtectedAttentionSessionItem(autoOn.pending[0]), true);
  assert.equal(bindingModeOfAttentionItem(autoOn.pending[1]), "board_state");
  assert.equal(isProtectedAttentionSessionItem(autoOn.pending[1]), false);

  // With recoveryAutoConverge=false: recoveredRun remains pending until explicitly dismissed.
  const autoOff = selectUnifiedAttentionItems({ hosts: [host], nowMs: now, recoveryAutoConverge: false });
  assert.deepEqual(
    autoOff.pending.map((i) => i.id),
    ["auto:local:arun-recovered", "auto:local:arun-fail", "work:local:iss-review-board"],
  );
});

test("selectUnifiedAttentionItems retains offline remote cached items as read-only and surfaces PR/MR watch alerts as protected blockers", () => {
  const now = Date.parse("2026-12-21T10:00:00Z");
  const localAgent = makeAgent("ag-local", "Builder");
  const remoteAgent = makeAgent("ag-remote", "GPU Worker");

  const localOverview = {
    agents: [localAgent],
    chats: [makeChat("chat-1", "ag-local", "PR Delivery")],
    conversations: [makeConv("sess-pr", "chat-1", "ag-local", "Auth refactor")],
    runs: [],
    requests: [],
  } as unknown as Overview;

  const remoteOfflineOverview = {
    agents: [remoteAgent],
    chats: [makeChat("chat-r", "ag-remote", "Remote Build")],
    conversations: [makeConv("sess-r", "chat-r", "ag-remote", "Deploy")],
    runs: [],
    requests: [makeReq({ id: "req-remote-cached", chatId: "chat-r", sessionId: "sess-r", agentId: "ag-remote" })],
  } as unknown as Overview;

  const prAlerts: PRWatchAlert[] = [
    {
      id: "alert-gh",
      sessionId: "sess-pr",
      chatId: "chat-1",
      agentId: "ag-local",
      provider: "github",
      host: "github.com",
      repo: "acme/lever",
      prNumber: 42,
      headSha: "abc1234deadbeef",
      kind: "ci_failure",
      dedupeKey: "ci_fail:github:acme/lever#42:abc1234deadbeef",
      title: "CI 失败：unit-tests (+1)",
      summary: "2 个检查失败",
      logExcerpt: "FAIL TestAuth",
      url: "https://github.com/acme/lever/pull/42",
      status: "open",
      createdAt: "2026-12-21T09:50:00Z",
      updatedAt: "2026-12-21T09:50:00Z",
    },
    {
      id: "alert-gl",
      sessionId: "sess-pr",
      chatId: "chat-1",
      agentId: "ag-local",
      provider: "gitlab",
      host: "gitlab.example.com",
      repo: "platform/core/service",
      prNumber: 18,
      headSha: "def5678cafebabe",
      kind: "review_comments",
      dedupeKey: "review:gitlab:platform/core/service!18:def5678cafebabe",
      title: "收到 2 条未解决 Review 评论",
      url: "https://gitlab.example.com/platform/core/service/-/merge_requests/18",
      status: "open",
      createdAt: "2026-12-21T09:55:00Z",
      updatedAt: "2026-12-21T09:55:00Z",
    },
  ];

  const res = selectUnifiedAttentionItems({
    hosts: [
      {
        hostId: "local",
        isRemote: false,
        overview: localOverview,
        prAlerts,
      },
      {
        hostId: "node-gpu",
        isRemote: true,
        node: {
          nodeId: "node-gpu",
          name: "Mac Studio GPU",
          online: false,
          canControl: true,
          accessLevel: "admin",
        } as unknown as NodeDescriptor,
        nodeDiagnostics: {
          lastSyncedAt: "2026-12-21T09:30:00Z",
          accessMode: "lan_only",
          lastRoute: "lan",
          canWakeSsh: true,
          disconnectStage: "host_offline",
        },
        overview: remoteOfflineOverview,
      },
    ],
    nowMs: now,
  });

  // Offline host is explicitly reported and never folded to 0.
  assert.equal(res.offlineHosts.length, 1);
  assert.equal(res.offlineHosts[0].hostId, "node-gpu");
  assert.equal(res.offlineHosts[0].name, "Mac Studio GPU");
  assert.equal(res.offlineHosts[0].lastSyncedAt, "2026-12-21T09:30:00Z");
  assert.equal(res.offlineHosts[0].accessMode, "lan_only");
  assert.equal(res.offlineHosts[0].lastRoute, "lan");
  assert.equal(res.offlineHosts[0].canWakeSsh, true);
  assert.equal(res.offlineHosts[0].cachedPendingCount, 1);

  // Cached remote approval is retained as read-only (online=false, canControl=false) and NOT batch-cleanable.
  const offlineItem = res.pending.find((i) => i.hostId === "node-gpu");
  assert.ok(offlineItem, "offline cached item should be retained");
  assert.equal(offlineItem.online, false);
  assert.equal(offlineItem.canControl, false);
  assert.equal(isBatchCleanableItem(offlineItem), false);

  // Both GitHub PR and GitLab MR alerts surface as protected decision blockers immune to batch clear.
  const prItems = res.pending.filter((i) => i.kind === "pr_watch");
  assert.equal(prItems.length, 2);
  for (const prItem of prItems) {
    assert.equal(prItem.domain, "agent");
    assert.equal(bindingModeOfAttentionItem(prItem), "decision");
    assert.equal(isRunningBlockerItem(prItem), true);
    assert.equal(isBatchCleanableItem(prItem), false);
    assert.equal(isProtectedAttentionSessionItem(prItem), true);
  }
});
