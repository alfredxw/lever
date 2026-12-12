import assert from "node:assert/strict";
import test from "node:test";
import {
  apiBaseUrl,
  apiUrl,
  peerApi,
  peerRealtimeConfig,
  setPeerNode,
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
  try {
    setPeerNode({
      nodeId: sampleNode.nodeId,
      node: sampleNode,
      spaceId: "",
    });
    const cfg = peerRealtimeConfig();
    assert.equal(cfg.wsPath, "/api/realtime");
    assert.equal(cfg.overviewChannel, "node:node-ssh-1:overview");
    assert.equal(cfg.worksChannel, "node:node-ssh-1:works");
    assert.equal(cfg.chatChannel("c1"), "node:node-ssh-1:chat:c1");
    assert.equal(cfg.liveChannel("c1"), "node:node-ssh-1:live:c1");
    assert.equal(apiBaseUrl(), "/api/nodes/node-ssh-1");
    assert.equal(apiUrl("/avatars/abc"), "/api/nodes/node-ssh-1/avatars/abc");
    assert.equal(
      apiUrl("/nodes/other/overview"),
      "/api/nodes/other/overview",
    );
  } finally {
    setPeerNode(null);
  }
});

test("peerRealtimeConfig uses space realtime endpoint when spaceId is set (Hub mode)", () => {
  try {
    setPeerNode({
      nodeId: sampleNode.nodeId,
      node: sampleNode,
      spaceId: "space-42",
    });
    const cfg = peerRealtimeConfig();
    assert.equal(cfg.wsPath, "/api/spaces/space-42/realtime");
    assert.equal(cfg.overviewChannel, "node:node-ssh-1:overview");
  } finally {
    setPeerNode(null);
  }
});

test("peerRealtimeConfig falls back to local channels when no peer is active", () => {
  setPeerNode(null);
  const cfg = peerRealtimeConfig();
  assert.equal(cfg.wsPath, "/api/realtime");
  assert.equal(cfg.overviewChannel, "local:overview");
  assert.equal(cfg.worksChannel, "local:works");
  assert.equal(cfg.chatChannel("c1"), "local:chat:c1");
  assert.equal(cfg.liveChannel("c1"), "local:live:c1");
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
  try {
    setPeerNode(modernPeer);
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
  } finally {
    setPeerNode(null);
  }
});
