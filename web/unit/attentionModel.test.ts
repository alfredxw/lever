import assert from "node:assert/strict";
import test from "node:test";
import type {
  Agent,
  Chat,
  Conversation,
  Overview,
  Request,
  Run,
  ScriptDecision,
} from "../src/api/types.gen.ts";
import type { NodeDescriptor } from "../src/api/hub.gen.ts";
import {
  formatWaitDuration,
  selectAttentionItems,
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
