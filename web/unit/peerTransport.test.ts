import assert from "node:assert/strict";
import test from "node:test";
import {
  peerApi,
  peerApiBaseUrl,
  peerApiUrl,
  peerRealtimeConfig,
} from "../src/api/peerTransport.ts";

const sampleNode = {
  nodeId: "node-ssh-1",
  name: "devbox-1",
  online: true,
  draining: false,
  accessLevel: "admin" as const,
  features: ["peer_v1", "fs_v1", "terminal_v1", "agent_manage_v1"],
  exposedCount: 1,
};

test("peerRealtimeConfig uses local /api/realtime when spaceId is empty (Desktop SSH/LAN mode)", () => {
  const peer = {
    nodeId: sampleNode.nodeId,
    node: sampleNode,
    spaceId: "",
  };
  const cfg = peerRealtimeConfig(peer);
  assert.equal(cfg.wsPath, "/api/realtime");
  assert.equal(cfg.overviewChannel, "node:node-ssh-1:overview");
  assert.equal(cfg.worksChannel, "node:node-ssh-1:works");
  assert.equal(cfg.chatChannel("c1"), "node:node-ssh-1:chat:c1");
  assert.equal(cfg.liveChannel("c1"), "node:node-ssh-1:live:c1");
  assert.equal(peerApiBaseUrl(peer), "/api/nodes/node-ssh-1");
  assert.equal(
    peerApiUrl(peer, "/avatars/abc"),
    "/api/nodes/node-ssh-1/avatars/abc",
  );
  assert.equal(
    peerApiUrl(peer, "/nodes/other/overview"),
    "/api/nodes/other/overview",
  );
});

test("peerRealtimeConfig uses space realtime endpoint when spaceId is set (Cloud E2EE per-host realtime pool)", () => {
  const peer = {
    nodeId: sampleNode.nodeId,
    node: sampleNode,
    spaceId: "space-42",
  };
  const cfg = peerRealtimeConfig(peer);
  assert.equal(cfg.wsPath, "/api/spaces/space-42/realtime");
  assert.equal(cfg.overviewChannel, "node:node-ssh-1:overview");
});

test("peerRealtimeConfig falls back to local channels when no peer is given", () => {
  const cfg = peerRealtimeConfig(null);
  assert.equal(cfg.wsPath, "/api/realtime");
  assert.equal(cfg.overviewChannel, "local:overview");
  assert.equal(cfg.worksChannel, "local:works");
  assert.equal(cfg.chatChannel("c1"), "local:chat:c1");
  assert.equal(cfg.liveChannel("c1"), "local:live:c1");
  assert.equal(peerApiBaseUrl(null), "/api");
  assert.equal(peerApiUrl(null, "/avatars/abc"), "/api/avatars/abc");
});

test("peerApi forwards DELETE /agents/{id}/terminal and tolerates 404/405 on legacy hosts", async () => {
  const calls: Array<{ path: string; body: unknown; method?: string }> = [];
  const peer = {
    nodeId: sampleNode.nodeId,
    node: sampleNode,
    spaceId: "space-1",
  };
  const fakeQC = {} as never;
  const res = await peerApi<{ closed: boolean }>(
    peer,
    "/agents/agent-1/terminal?sessionId=s1",
    { ids: ["11111111-2222-3333-4444-555555555555"] },
    "DELETE",
    undefined,
    async (path, body, method) => {
      calls.push({ path, body, method });
      return { closed: true } as never;
    },
    fakeQC,
  );
  assert.deepEqual(res, { closed: true });
  assert.equal(calls.length, 1);
  assert.equal(
    calls[0].path,
    "/nodes/node-ssh-1/agents/agent-1/terminal?sessionId=s1",
  );
  assert.equal(calls[0].method, "DELETE");

  // Legacy terminal_v1 host returning 404 degrades gracefully to true.
  const fallback = await peerApi<boolean>(
    peer,
    "/agents/agent-1/terminal",
    { ids: ["11111111-2222-3333-4444-555555555555"] },
    "DELETE",
    undefined,
    async () => {
      throw Object.assign(new Error("Not Found"), { status: 404 });
    },
    fakeQC,
  );
  assert.equal(fallback, true);
});

test("peerApi synthesizes SessionView for main sessions with title fallback and forwards agent-topics comparisons", async () => {
  const peer = {
    nodeId: "node-unified-1",
    node: { ...sampleNode, nodeId: "node-unified-1" },
    spaceId: "space-1",
  };
  const overview = {
    agents: [],
    chats: [{ id: "chat-1", agentId: "agent-1", title: "Release Notes", source: "user" }],
    conversations: [{ id: "sess-main", chatId: "chat-1", agentId: "agent-1", kind: "main", title: "Release Notes" }],
    runs: [],
    requests: [],
  };
  const fakeQC = {
    getQueryData: (key: unknown[]) => {
      if (key[0] === "overview") return overview;
      return undefined;
    },
    setQueryData: () => {},
  } as never;

  const topicsPage = await peerApi<{
    sessions: Array<{ id: string; title: string }>;
    comparisons?: Array<{ id: string }>;
  }>(
    peer,
    "/agents/agent-1/topics?limit=12&includeMain=1",
    undefined,
    "GET",
    undefined,
    async () =>
      ({
        agentId: "agent-1",
        chats: [{ id: "chat-1", agentId: "agent-1", title: "Release Notes" }],
        sessions: [{ id: "sess-main", chatId: "chat-1", agentId: "agent-1", kind: "main", title: "" }],
        entries: [{ sessionId: "sess-main", runId: "run-1", kind: "main", sequence: 1, replyCount: 0 }],
        runs: [{ id: "run-1", sessionId: "sess-main", chatId: "chat-1", agentId: "agent-1", status: "completed", sequence: 1 }],
        requests: [],
        comparisons: [{ id: "cmp-1", chatId: "chat-1", sequence: 2, sessionIds: ["sess-main"], message: { id: "m1", input: "compare" } }],
        cursor: 2,
        hasMore: false,
      }) as never,
    fakeQC,
  );
  assert.equal(topicsPage.sessions[0].title, "Release Notes");
  assert.equal(topicsPage.comparisons?.[0].id, "cmp-1");

  const sessionView = await peerApi<{ session: { id: string; kind: string; title: string } }>(
    peer,
    "/sessions/sess-main",
    undefined,
    "GET",
    undefined,
    async () =>
      ({
        session: { id: "sess-main", chatId: "chat-1", agentId: "agent-1", kind: "main", title: "" },
        runs: [{ id: "run-1", sessionId: "sess-main", chatId: "chat-1", agentId: "agent-1", status: "completed", sequence: 1 }],
        requests: [],
        cursor: 2,
      }) as never,
    fakeQC,
  );
  assert.equal(sessionView.session.kind, "main");
  assert.equal(sessionView.session.title, "Release Notes");
});

test("peerApi GET /providers/{id}/models?refresh=true triggers live remote refresh and degrades on offline/legacy hosts", async () => {
  const fakeQC = {
    getQueryData: (key: unknown[]) =>
      key[0] === "overview"
        ? { agents: [{ id: "agent-1", archived: false }] }
        : undefined,
  } as never;

  const modernPeer = {
    nodeId: sampleNode.nodeId,
    node: {
      ...sampleNode,
      features: [...sampleNode.features, "model_refresh_v1"],
    },
    spaceId: "space-1",
  };
  const calls: string[] = [];
  const cat = await peerApi<{ provider: string; models: Array<{ id: string }> }>(
    modernPeer,
    "/providers/codex/models?refresh=true&cwd=%2Frepo",
    undefined,
    "GET",
    undefined,
    async (path) => {
      calls.push(path);
      return {
        providers: [
          {
            id: "codex",
            name: "Codex",
            type: "codex",
            models: [{ id: "gpt-6-new", name: "GPT-6 New" }],
          },
        ],
        starredModels: {},
        skills: [],
      } as never;
    },
    fakeQC,
  );
  assert.deepEqual(calls, [
    "/nodes/node-ssh-1/agents/agent-1/composer?provider=codex&refresh=true",
  ]);
  assert.equal(cat.provider, "codex");
  assert.deepEqual(
    cat.models.map((m) => m.id),
    ["gpt-6-new"],
  );

  // Offline node fails fast with 503.
  const offlinePeer = {
    ...modernPeer,
    node: { ...modernPeer.node, online: false },
  };
  await assert.rejects(
    () =>
      peerApi(
        offlinePeer,
        "/providers/codex/models?refresh=true",
        undefined,
        "GET",
        undefined,
        async () => {
          throw new Error("should not call remote");
        },
        fakeQC,
      ),
    (err: Error & { status?: number }) => err.status === 503,
  );

  // Legacy desktop without model_refresh_v1 fails fast with 426.
  const legacyPeer = {
    ...modernPeer,
    node: { ...sampleNode },
  };
  await assert.rejects(
    () =>
      peerApi(
        legacyPeer,
        "/providers/codex/models?refresh=true",
        undefined,
        "GET",
        undefined,
        async () => {
          throw new Error("should not call remote");
        },
        fakeQC,
      ),
    (err: Error & { status?: number; code?: string }) =>
      err.status === 426 && err.code === "model_refresh_unsupported",
  );
});

test("peerApi GET /usage/overview forwards on usage_v1 peers and fails fast on offline/legacy hosts", async () => {
  const fakeQC = {} as never;
  const modernPeer = {
    nodeId: sampleNode.nodeId,
    node: {
      ...sampleNode,
      features: [...sampleNode.features, "usage_v1"],
    },
    spaceId: "",
  };
  const calls: string[] = [];
  const overview = await peerApi<{ subscriptions: unknown[]; fetchedAt: string }>(
    modernPeer,
    "/usage/overview?tz=UTC&refresh=true",
    undefined,
    "GET",
    undefined,
    async (path) => {
      calls.push(path);
      return { subscriptions: [], fetchedAt: "2026-12-14T10:00:00Z" } as never;
    },
    fakeQC,
  );
  assert.deepEqual(calls, ["/nodes/node-ssh-1/usage/overview?tz=UTC&refresh=true"]);
  assert.equal(overview.fetchedAt, "2026-12-14T10:00:00Z");

  // Offline peer fails fast with 503 without sending a network request.
  const offlinePeer = {
    ...modernPeer,
    node: { ...modernPeer.node, online: false },
  };
  await assert.rejects(
    () =>
      peerApi(
        offlinePeer,
        "/usage/overview?tz=UTC",
        undefined,
        "GET",
        undefined,
        async () => {
          throw new Error("should not call remote");
        },
        fakeQC,
      ),
    (err: Error & { status?: number; code?: string }) =>
      err.status === 503 && err.code === "host_offline",
  );

  // Online peer missing usage_v1 fails fast with 426 usage_unsupported.
  const legacyPeer = {
    ...modernPeer,
    node: { ...sampleNode },
  };
  await assert.rejects(
    () =>
      peerApi(
        legacyPeer,
        "/usage/overview?tz=UTC",
        undefined,
        "GET",
        undefined,
        async () => {
          throw new Error("should not call remote");
        },
        fakeQC,
      ),
    (err: Error & { status?: number; code?: string }) =>
      err.status === 426 && err.code === "usage_unsupported",
  );

  // 404/501 from remote normalizes to usage_unsupported.
  await assert.rejects(
    () =>
      peerApi(
        modernPeer,
        "/usage/overview?tz=UTC",
        undefined,
        "GET",
        undefined,
        async () => {
          throw Object.assign(new Error("Not Found"), { status: 404 });
        },
        fakeQC,
      ),
    (err: Error & { status?: number; code?: string }) =>
      err.status === 426 && err.code === "usage_unsupported",
  );
});
