import assert from "node:assert/strict";
import test from "node:test";
import type {
  Agent,
  AttentionSummary,
  Automation,
  AutomationRun,
  Chat,
  Conversation,
  Overview,
  PRWatchAlert,
  Request,
  Run,
  ScriptDecision,
} from "../src/api/types.gen.ts";
import type { NodeDescriptor } from "../src/api/hub.gen.ts";
import { selectUnifiedAttentionItems } from "../src/features/inbox/attentionModel.ts";
import {
  buildTrayActivity,
  buildTrayAttentionSnapshot,
  formatRelativeElapsed,
  pickDefaultDispatchAgent,
  pickDefaultTrayTab,
  pickDefaultTrayTabForSnapshot,
  traySnapshotFromBackendSummary,
  type TrayActivity,
} from "../src/features/tray/trayModel.ts";

function makeAgent(id: string, name: string, archived = false): Agent {
  return {
    id,
    name,
    archived,
    createdAt: "2026-12-21T08:00:00Z",
    profile: { roots: [] },
  } as unknown as Agent;
}

function makeChat(id: string, agentId: string, title: string): Chat {
  return {
    id,
    agentId,
    title,
    createdAt: "2026-12-21T08:00:00Z",
  } as unknown as Chat;
}

function makeConv(
  id: string,
  chatId: string,
  agentId: string,
  title: string,
): Conversation {
  return {
    id,
    chatId,
    agentId,
    kind: "topic",
    title,
    updatedAt: "2026-12-21T09:00:00Z",
  } as unknown as Conversation;
}

function makeOverview(partial: Partial<Overview>): Overview {
  return {
    cursor: 1,
    agents: [],
    projects: [],
    chats: [],
    conversations: [],
    runs: [],
    requests: [],
    delegationSettings: {
      visibility: "collapsed",
      waitMode: "auto",
      chatMode: "reuse",
    },
    permissionSettings: { mode: "default" },
    questionSettings: { timeoutMinutes: 0 },
    autoRetrySettings: { enabled: false, maxAttempts: 0 },
    dataDir: "",
    homeDir: "",
    deviceId: "d1",
    deviceName: "Mac",
    platform: "darwin",
    ...partial,
  } as Overview;
}

const emptyActivity: TrayActivity = {
  pending: [],
  running: [],
  recent: [],
  unreadCount: 0,
};

test("buildTrayActivity sorts pending oldest-first and keeps running stable by start time", () => {
  const overview = makeOverview({
    agents: [makeAgent("a1", "Builder"), makeAgent("a2", "Reviewer")],
    chats: [
      {
        id: "c1",
        agentId: "a1",
        title: "Main Chat",
        createdAt: "2026-12-03T10:00:00Z",
        updatedAt: "2026-12-03T10:00:00Z",
      } as Overview["chats"][number],
    ],
    conversations: [
      {
        id: "t1",
        chatId: "c1",
        agentId: "a1",
        kind: "topic",
        title: "Fix tests",
        preview: "Running go test",
        createdAt: "2026-12-03T10:00:00Z",
        messageAt: "2026-12-03T10:01:00Z",
        finishedAt: "",
        unreadSequence: 0,
        readSequence: 0,
      } as Conversation,
      {
        id: "t2",
        chatId: "c1",
        agentId: "a1",
        kind: "topic",
        title: "Refactor tray",
        preview: "Done!",
        createdAt: "2026-12-03T09:00:00Z",
        messageAt: "2026-12-03T09:05:00Z",
        finishedAt: "2026-12-03T09:06:00Z",
        unreadSequence: 12,
        readSequence: 5,
      } as Conversation,
      {
        id: "bg1",
        chatId: "c1",
        agentId: "a1",
        kind: "topic",
        title: "Background",
        backgroundOnly: true,
        unreadSequence: 99,
        readSequence: 0,
      } as Conversation,
    ],
    runs: [
      {
        id: "r1",
        agentId: "a1",
        chatId: "c1",
        sessionId: "t1",
        status: "running",
        input: "fix failing tests",
        createdAt: "2026-12-03T10:00:00Z",
        startedAt: "2026-12-03T10:02:00Z",
      } as Run,
      {
        id: "r0",
        agentId: "a1",
        chatId: "c1",
        sessionId: "t1",
        status: "waiting_user",
        input: "ask strategy",
        createdAt: "2026-12-03T10:00:00Z",
        startedAt: "2026-12-03T10:01:00Z",
      } as Run,
      {
        id: "r2",
        agentId: "a1",
        chatId: "c1",
        sessionId: "t2",
        status: "completed",
        input: "refactor tray",
        createdAt: "2026-12-03T09:00:00Z",
      } as Run,
    ],
    requests: [
      {
        id: "req-newer",
        chatId: "c1",
        sessionId: "t1",
        runId: "r1",
        kind: "approval",
        status: "pending",
        title: "Run command",
        detail: "go test ./...",
      } as Request,
      {
        id: "req-older",
        chatId: "c1",
        sessionId: "t1",
        runId: "r0",
        kind: "question",
        status: "pending",
        title: "Pick strategy",
        detail: "",
      } as Request,
    ],
  });

  const activity = buildTrayActivity(overview, {});
  assert.equal(activity.pending.length, 2);
  assert.equal(activity.pending[0].id, "req-older");
  assert.equal(activity.pending[1].id, "req-newer");
  assert.equal(activity.pending[0].target.topicId, "t1");

  assert.equal(activity.running.length, 1);
  assert.equal(activity.running[0].id, "r1");
  assert.equal(activity.running[0].title, "Fix tests");

  assert.equal(activity.unreadCount, 1);
  assert.equal(activity.recent.length, 1);
  assert.equal(activity.recent[0].id, "t2");
  assert.equal(activity.recent[0].unread, true);
  assert.equal(pickDefaultTrayTab(activity), "pending");
});

test("pickDefaultTrayTab falls back from pending to running to recent", () => {
  assert.equal(
    pickDefaultTrayTab({
      pending: [],
      running: [{} as never],
      recent: [],
      unreadCount: 0,
    }),
    "running",
  );
  assert.equal(pickDefaultTrayTab(emptyActivity), "recent");
});

test("pickDefaultDispatchAgent skips archived agents and honors stored selection", () => {
  const agents = [
    makeAgent("a0", "Archived", true),
    makeAgent("a1", "Alpha"),
    makeAgent("a2", "Beta"),
  ];
  assert.equal(pickDefaultDispatchAgent(agents, "a2")?.id, "a2");
  assert.equal(pickDefaultDispatchAgent(agents, "a0")?.id, "a1");
  assert.equal(pickDefaultDispatchAgent(agents, null)?.id, "a1");
});

test("formatRelativeElapsed formats zh and en concisely", () => {
  const now = 1_700_000_000_000;
  assert.equal(formatRelativeElapsed(now - 25_000, now, true), "25秒");
  assert.equal(formatRelativeElapsed(now - 25_000, now, false), "25s");
  assert.equal(formatRelativeElapsed(now - 180_000, now, true), "3分");
  assert.equal(formatRelativeElapsed(now - 7_200_000, now, false), "2h");
});

test("buildTrayAttentionSnapshot stays 100% consistent with unified pending across remote approval, local script, PR/MR alert, cleanable report, and offline host", () => {
  const now = Date.parse("2026-12-21T10:00:00Z");
  const localAgent = makeAgent("ag-local", "Builder");
  const onlineRemoteAgent = makeAgent("ag-r1", "Staging");
  const offlineRemoteAgent = makeAgent("ag-r2", "Home Mac");

  const localOverview = {
    agents: [localAgent],
    chats: [makeChat("chat-l", "ag-local", "Main")],
    conversations: [makeConv("sess-l", "chat-l", "ag-local", "Feature PR")],
    runs: [
      {
        id: "run-local-active",
        chatId: "chat-l",
        sessionId: "sess-l",
        agentId: "ag-local",
        status: "running",
        startedAt: "2026-12-21T09:58:00Z",
      } as unknown as Run,
    ],
    requests: [],
  } as unknown as Overview;

  const onlineRemoteOverview = {
    agents: [onlineRemoteAgent],
    chats: [makeChat("chat-r1", "ag-r1", "Deploy")],
    conversations: [makeConv("sess-r1", "chat-r1", "ag-r1", "Prod Rollout")],
    runs: [],
    requests: [
      {
        id: "req-remote-online",
        runId: "run-r1",
        chatId: "chat-r1",
        sessionId: "sess-r1",
        agentId: "ag-r1",
        kind: "approval",
        status: "pending",
        title: "Run kubectl apply",
        allowOnce: { allow: true, answers: {} },
        options: [{ id: "opt-1", name: "Allow", allow: true }],
        createdAt: "2026-12-21T09:52:00Z",
      } as unknown as Request,
    ],
  } as unknown as Overview;

  const offlineRemoteOverview = {
    agents: [offlineRemoteAgent],
    chats: [makeChat("chat-r2", "ag-r2", "Offline")],
    conversations: [makeConv("sess-r2", "chat-r2", "ag-r2", "Offline Task")],
    runs: [],
    requests: [
      {
        id: "req-remote-offline",
        runId: "run-r2",
        chatId: "chat-r2",
        sessionId: "sess-r2",
        agentId: "ag-r2",
        kind: "approval",
        status: "pending",
        title: "Cached remote approval",
        createdAt: "2026-12-21T09:10:00Z",
      } as unknown as Request,
    ],
  } as unknown as Overview;

  const localScript: ScriptDecision = {
    id: "sd-1",
    title: "Confirm DB migration",
    source: "migrate.sh",
    status: "pending",
    createdAt: "2026-12-21T09:54:00Z",
  } as unknown as ScriptDecision;

  const localPRAlert: PRWatchAlert = {
    id: "pr-alert-1",
    sessionId: "sess-l",
    chatId: "chat-l",
    agentId: "ag-local",
    provider: "gitlab",
    host: "gitlab.example.com",
    repo: "core/api",
    prNumber: 77,
    headSha: "11223344",
    kind: "ci_failure",
    dedupeKey: "ci_fail:gitlab:core/api!77:11223344",
    title: "Pipeline 失败：go-test",
    status: "open",
    createdAt: "2026-12-21T09:55:00Z",
    updatedAt: "2026-12-21T09:55:00Z",
  };

  const localAutomation: Automation = {
    id: "auto-1",
    name: "Daily Digest",
    notifyPolicy: "actionable",
    destination: { mode: "topic", agentId: "ag-local" },
  } as unknown as Automation;

  const localAutoRun: AutomationRun = {
    id: "arun-1",
    automationId: "auto-1",
    name: "Daily Digest",
    status: "completed",
    summary: "Summary ready",
    reportItems: ["All checks green"],
    createdAt: "2026-12-21T09:40:00Z",
  } as unknown as AutomationRun;

  const unified = selectUnifiedAttentionItems({
    hosts: [
      {
        hostId: "local",
        isRemote: false,
        overview: localOverview,
        scriptDecisions: [localScript],
        prAlerts: [localPRAlert],
        automations: [localAutomation],
        automationRuns: [localAutoRun],
      },
      {
        hostId: "node-staging",
        isRemote: true,
        node: {
          nodeId: "node-staging",
          name: "Staging Box",
          online: true,
          canControl: true,
          accessLevel: "admin",
        } as unknown as NodeDescriptor,
        overview: onlineRemoteOverview,
      },
      {
        hostId: "node-home",
        isRemote: true,
        node: {
          nodeId: "node-home",
          name: "Home Mac",
          online: false,
          canControl: true,
          accessLevel: "admin",
        } as unknown as NodeDescriptor,
        nodeDiagnostics: {
          lastSyncedAt: "2026-12-21T09:15:00Z",
          disconnectStage: "host_offline",
        },
        overview: offlineRemoteOverview,
      },
    ],
    nowMs: now,
  });

  const snapshot = buildTrayAttentionSnapshot({
    unified,
    hosts: [
      {
        hostId: "local",
        hostName: "本机",
        isRemote: false,
        online: true,
        overview: localOverview,
      },
      {
        hostId: "node-staging",
        hostName: "Staging Box",
        isRemote: true,
        online: true,
        overview: onlineRemoteOverview,
      },
      {
        hostId: "node-home",
        hostName: "Home Mac",
        isRemote: true,
        online: false,
        overview: offlineRemoteOverview,
      },
    ],
    nowMs: now,
  });

  // Exact count parity: 5 unified pending items total (4 online + 1 offline cached).
  assert.equal(snapshot.counts.totalPending, unified.pending.length);
  assert.equal(snapshot.counts.totalPending, 5);
  assert.equal(snapshot.counts.onlinePending, 4);
  assert.equal(snapshot.counts.offlineCachedPending, 1);
  assert.equal(snapshot.counts.offlineHostCount, 1);
  assert.equal(snapshot.counts.runningCount, 1);

  // Only the cleanable automation report is bulk-cleanable; every blocker & offline cached item is strictly protected.
  assert.equal(snapshot.counts.cleanableCount, 1);
  const cleanableItems = snapshot.pending.filter((i) => i.cleanable);
  assert.equal(cleanableItems.length, 1);
  assert.equal(cleanableItems[0].kind, "automation_run");
  assert.equal(cleanableItems[0].automationRunId, "arun-1");
  assert.equal(cleanableItems[0].hasLinkedIssues, false);

  const byKind = new Map(snapshot.pending.map((i) => [i.id, i]));
  const remoteOnline = snapshot.pending.find(
    (i) => i.requestId === "req-remote-online",
  );
  const scriptItem = snapshot.pending.find(
    (i) => i.scriptDecisionId === "sd-1",
  );
  const prItem = snapshot.pending.find((i) => i.prAlertId === "pr-alert-1");
  const offlineCached = snapshot.pending.find(
    (i) => i.requestId === "req-remote-offline",
  );

  assert.ok(
    remoteOnline &&
      remoteOnline.blocking &&
      !remoteOnline.cleanable &&
      remoteOnline.online &&
      remoteOnline.allowOnce === true &&
      remoteOnline.options?.length === 1,
  );
  assert.ok(scriptItem && scriptItem.blocking && !scriptItem.cleanable);
  assert.ok(
    prItem &&
      prItem.blocking &&
      !prItem.cleanable &&
      prItem.kind === "pr_watch" &&
      prItem.prAlertKind === "ci_failure",
  );
  assert.ok(
    offlineCached &&
      !offlineCached.online &&
      !offlineCached.canControl &&
      !offlineCached.cleanable,
  );
  assert.equal(byKind.size, 5);

  // Offline host metadata is preserved explicitly.
  assert.equal(snapshot.offlineHosts.length, 1);
  assert.equal(snapshot.offlineHosts[0].name, "Home Mac");
  assert.equal(snapshot.offlineHosts[0].lastSyncedAt, "2026-12-21T09:15:00Z");
  assert.equal(snapshot.offlineHosts[0].cachedPendingCount, 1);

  assert.equal(pickDefaultTrayTabForSnapshot(snapshot, emptyActivity), "pending");
  assert.equal(
    pickDefaultTrayTabForSnapshot(null, {
      ...emptyActivity,
      running: [{} as never],
    }),
    "running",
  );
  assert.equal(pickDefaultTrayTabForSnapshot(null, emptyActivity), "recent");
});

test("traySnapshotFromBackendSummary maps extended action fields and keeps offline hosts explicit", () => {
  const summary: AttentionSummary = {
    updatedAt: "2026-12-21T10:00:00Z",
    counts: {
      totalPending: 2,
      onlinePending: 2,
      offlineCachedPending: 0,
      blockerCount: 1,
      cleanableCount: 1,
      runningCount: 0,
      offlineHostCount: 1,
    },
    offlineHosts: [
      {
        hostId: "node-office",
        name: "Office Mac",
        lastSyncedAt: "2026-12-21T09:00:00Z",
        disconnectStage: "host_offline",
        cachedPendingCount: 0,
      },
    ],
    pending: [
      {
        id: "local:pr:1",
        hostId: "local",
        hostName: "Local",
        isRemote: false,
        online: true,
        canControl: true,
        domain: "agent",
        kind: "pr_watch",
        blocking: true,
        cleanable: false,
        title: "Watch paused",
        prAlertId: "pr-1",
        prAlertKind: "watch_paused",
        createdAt: "2026-12-21T09:50:00Z",
      },
      {
        id: "local:auto:1",
        hostId: "local",
        hostName: "Local",
        isRemote: false,
        online: true,
        canControl: true,
        domain: "automation",
        kind: "automation_run",
        blocking: false,
        cleanable: true,
        title: "Daily digest",
        automationId: "auto-1",
        automationRunId: "arun-9",
        automationRunSequence: 4,
        hasLinkedIssues: true,
        workReason: "triage",
        createdAt: "2026-12-21T09:40:00Z",
      },
    ],
    running: [],
  };

  const snap = traySnapshotFromBackendSummary(summary);
  assert.equal(snap.counts.totalPending, 2);
  assert.equal(snap.counts.offlineHostCount, 1);
  assert.equal(snap.offlineHosts[0].name, "Office Mac");
  assert.equal(snap.pending[0].prAlertKind, "watch_paused");
  assert.equal(snap.pending[1].automationRunId, "arun-9");
  assert.equal(snap.pending[1].automationRunSequence, 4);
  assert.equal(snap.pending[1].hasLinkedIssues, true);
  assert.equal(snap.pending[1].workReason, "triage");

  // Even with 0 online items, offline host keeps tray focused on pending tab.
  const offlineOnly = traySnapshotFromBackendSummary({
    ...summary,
    counts: {
      totalPending: 0,
      onlinePending: 0,
      offlineCachedPending: 0,
      blockerCount: 0,
      cleanableCount: 0,
      runningCount: 0,
      offlineHostCount: 1,
    },
    pending: [],
  });
  assert.equal(
    pickDefaultTrayTabForSnapshot(offlineOnly, emptyActivity),
    "pending",
  );
});
