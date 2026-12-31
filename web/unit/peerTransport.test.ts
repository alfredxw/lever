import assert from "node:assert/strict";
import test from "node:test";
import { QueryClient } from "@tanstack/react-query";
import {
  hasDirectoryOverview,
  invalidatePeerComposerCache,
  invalidatePeerSessionCache,
  peerApi,
  peerApiBaseUrl,
  peerApiUrl,
  peerRealtimeConfig,
  preparePeerOverview,
  shouldApplyDirectoryOverview,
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

test("peerApi GET /providers/{id}/models?refresh=true evicts stale composerMeta cache and targets the matching cwd agent", async () => {
  const fakeQC = {
    getQueryData: (key: unknown[]) =>
      key[0] === "overview"
        ? {
            agents: [
              {
                id: "agent-default",
                archived: false,
                profile: {
                  primaryRootId: "r1",
                  roots: [{ id: "r1", path: "/workspace" }],
                },
              },
              {
                id: "agent-repo",
                archived: false,
                profile: {
                  primaryRootId: "r2",
                  roots: [{ id: "r2", path: "/workspace/repo" }],
                },
              },
            ],
          }
        : undefined,
  } as never;

  const modernPeer = {
    nodeId: "node-refresh-cache",
    node: {
      ...sampleNode,
      nodeId: "node-refresh-cache",
      features: [...sampleNode.features, "model_refresh_v1"],
    },
    spaceId: "",
  };

  const calls: string[] = [];
  let refreshed = false;
  const raw = async (path: string) => {
    calls.push(path);
    if (path.includes("refresh=true")) {
      refreshed = true;
    }
    const isCodexSuggestions = path.includes("provider=codex");
    return {
      providers: [
        {
          id: "claude",
          name: "Claude Code",
          type: "claude",
          models: refreshed
            ? [
                { id: "default", name: "Default", resolvedModel: "relay/custom" },
                { id: "relay/custom", name: "Relay · custom" },
              ]
            : [{ id: "default", name: "Default", resolvedModel: "claude-opus-5-5" }],
        },
      ],
      starredModels: {},
      skills: isCodexSuggestions
        ? [{ kind: "command", name: "codex-cmd", id: "codex-cmd", provider: "codex" }]
        : [{ kind: "command", name: "claude-cmd", id: "claude-cmd", provider: "claude" }],
    } as never;
  };

  // 1. Prime cache with pre-refresh models for agent-repo.
  const initial = await peerApi<{ models: Array<{ id: string }> }>(
    modernPeer,
    "/providers/claude/models?cwd=%2Fworkspace%2Frepo",
    undefined,
    "GET",
    undefined,
    raw,
    fakeQC,
  );
  assert.deepEqual(
    initial.models.map((m) => m.id),
    ["default"],
  );
  assert.deepEqual(calls, [
    "/nodes/node-refresh-cache/agents/agent-repo/composer",
  ]);

  // 2. Refresh claude models for agent-repo -> must hit agent-repo with refresh=true.
  const fresh = await peerApi<{ models: Array<{ id: string }> }>(
    modernPeer,
    "/providers/claude/models?refresh=true&cwd=%2Fworkspace%2Frepo",
    undefined,
    "GET",
    undefined,
    raw,
    fakeQC,
  );
  assert.deepEqual(
    fresh.models.map((m) => m.id),
    ["default", "relay/custom"],
  );
  assert.deepEqual(calls, [
    "/nodes/node-refresh-cache/agents/agent-repo/composer",
    "/nodes/node-refresh-cache/agents/agent-repo/composer?provider=claude&refresh=true",
  ]);

  // 3. Subsequent non-refresh model lookup must return the refreshed catalog
  //    (not the stale pre-refresh cache) without re-fetching.
  const after = await peerApi<{ models: Array<{ id: string }> }>(
    modernPeer,
    "/providers/claude/models?cwd=%2Fworkspace%2Frepo",
    undefined,
    "GET",
    undefined,
    raw,
    fakeQC,
  );
  assert.deepEqual(
    after.models.map((m) => m.id),
    ["default", "relay/custom"],
  );
  assert.equal(calls.length, 2);

  // 4. Provider-specific slash suggestions for a different provider must still
  //    fetch its own skills instead of reusing claude's refreshed skills.
  const codexSuggestions = await peerApi<Array<{ name: string }>>(
    modernPeer,
    "/agents/agent-repo/suggestions?kind=slash&provider=codex",
    undefined,
    "GET",
    undefined,
    raw,
    fakeQC,
  );
  assert.deepEqual(
    codexSuggestions.map((s) => s.name),
    ["codex-cmd"],
  );
  assert.equal(calls.length, 3);
  assert.equal(
    calls[2],
    "/nodes/node-refresh-cache/agents/agent-repo/composer?provider=codex",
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

test("preparePeerOverview wires remote projects, preserves runs/requests on directory polls, and shouldApplyDirectoryOverview guards cursor regression", () => {
  const qc = new QueryClient();
  const node = { ...sampleNode, nodeId: "node-proj-1" };
  const initial = preparePeerOverview(
    {
      node,
      agents: [],
      projects: [{ id: "p1", name: "Alpha", rootPath: "/alpha" }] as never,
      chats: [],
      conversations: [],
      runs: [{ id: "r1", status: "running", items: [{ id: "i1", kind: "text", title: "", text: "live", status: "running" }], attachments: [] }] as never,
      requests: [{ id: "req1", status: "pending", questions: [] }] as never,
      cursor: 40,
      syncCursor: { epoch: "ep-1", seq: 40 },
    } as never,
    node as never,
    qc,
  );
  assert.equal(initial.projects.length, 1);
  assert.equal(initial.projects[0].name, "Alpha");
  qc.setQueryData(["overview"], initial);

  // Stale directory poll (cursor <= 40) must NOT overwrite realtime overview.
  assert.equal(
    shouldApplyDirectoryOverview(initial, {
      node,
      agents: [],
      chats: [],
      conversations: [],
      cursor: 35,
      syncCursor: { epoch: "ep-1", seq: 35 },
    } as never),
    false,
  );
  assert.equal(
    shouldApplyDirectoryOverview(
      { ...initial, syncCursor: undefined },
      {
        node,
        agents: [],
        chats: [],
        conversations: [],
        cursor: 35,
        syncCursor: { epoch: "ep-1", seq: 35 },
      } as never,
    ),
    false,
  );

  // Newer directory poll without `runs`/`requests`/`projects` preserves existing live state.
  assert.equal(
    shouldApplyDirectoryOverview(initial, {
      node,
      agents: [],
      chats: [],
      conversations: [],
      cursor: 45,
      syncCursor: { epoch: "ep-1", seq: 45 },
    } as never),
    true,
  );
  const merged = preparePeerOverview(
    {
      node,
      agents: [],
      chats: [],
      conversations: [],
      cursor: 45,
      syncCursor: { epoch: "ep-1", seq: 45 },
    } as never,
    node as never,
    qc,
  );
  assert.equal(merged.cursor, 45);
  assert.equal(merged.projects.length, 1);
  assert.equal(merged.runs.length, 1);
  assert.equal(merged.requests.length, 1);
  qc.clear();
});

test("delayed peer overviews cannot clear a newer turn or approval, but a restored host can reset its cursor", async () => {
  const client = new QueryClient();
  const peer = { nodeId: sampleNode.nodeId, node: sampleNode, spaceId: "" };
  const live = {
    cursor: 42,
    syncCursor: { epoch: "current", sequence: 42 },
    runs: [{ id: "r1", status: "running", items: [{ id: "i", text: "partial" }] }],
    requests: [{ id: "p1", status: "pending" }],
  };
  const read = (epoch: string, cursor: number, reset = false) =>
    peerApi<typeof live>(peer, "/overview", undefined, "GET", undefined, async () =>
      ({ cursor, syncCursor: { epoch, sequence: cursor }, reset, runs: [], requests: [] }) as never,
      client,
    );
  client.setQueryData(["overview"], {
    ...live,
    cursor: 40,
    syncCursor: { epoch: "current", sequence: 40 },
  });
  const fullRefresh = read("current", 41, true);
  const delayedReset = read("current", 2, true);
  const currentLive = client.setQueryData(["overview"], live);
  assert.equal(await fullRefresh, currentLive);
  assert.equal(await delayedReset, currentLive);
  assert.equal(await read("current", 41), currentLive);
  const restored = await read("restored", 1);
  for (const fresh of [restored, await read("current", 2, true)]) {
    assert.equal(fresh.cursor, fresh.syncCursor.sequence);
    assert.deepEqual(fresh.runs, []);
    assert.deepEqual(fresh.requests, []);
  }
  const inflight = read("current", 43);
  const current = client.setQueryData(["overview"], restored);
  assert.equal(await inflight, current);
  client.setQueryData(["overview"], live);
  let finish!: () => void;
  const wait = new Promise<void>((resolve) => { finish = resolve; });
  const beforeRestore = peerApi(peer, "/overview", undefined, "GET", undefined, async () => {
    await wait;
    return { cursor: 43, syncCursor: { epoch: "current", sequence: 43 } } as never;
  }, client);
  const rewind = client.setQueryData(["overview"], await read("current", 2, true));
  finish();
  assert.equal(await beforeRestore, rewind);
  client.clear();
});

test("a confirmed restore refreshes cached history and cancels reads from the previous database", async () => {
  const client = new QueryClient();
  const peer = { nodeId: sampleNode.nodeId, node: sampleNode, spaceId: "" };
  const snapshot = (cursor: number, reset = false) => ({
    cursor, syncCursor: { epoch: "e", sequence: cursor }, reset, runs: [], requests: [],
  });
  client.setQueryData(["overview"], snapshot(1000));
  const chat = ["chat", "c1"];
  const topic = ["session", "s1", "runs", 30];
  client.setQueryData(chat, "old");
  client.setQueryData(["providers"], "keep");
  const refresh = async (cursor: number) => {
    const next = await peerApi(peer, "/overview", undefined, "GET", undefined,
      async () => snapshot(cursor, true) as never, client);
    client.setQueryData(["overview"], next);
  };
  await refresh(1001); // Incremental log pruned, same history.
  assert.equal(client.getQueryData(chat), "old");
  let finish!: () => void;
  const delay = new Promise<void>((resolve) => { finish = resolve; });
  const pending = client.prefetchQuery({
    queryKey: topic,
    queryFn: async () => { await delay; return "old"; },
  });
  await refresh(400);
  finish();
  await pending;
  assert.equal(client.getQueryData(topic), undefined);
  assert.equal(await client.fetchQuery({
    queryKey: chat, staleTime: 300_000, queryFn: async () => "restored",
  }), "restored");
  assert.equal(client.getQueryData(["providers"]), "keep");
  client.clear();
});

test("a lightweight peer overview updates run controls without discarding loaded text", () => {
  const client = new QueryClient();
  const items = [{ id: "i", text: "partial", kind: "text", status: "running" }];
  const run = { id: "r1", status: "running", canPause: true, canSteer: true, items, attachments: [] };
  client.setQueryData(["overview"], { cursor: 42, runs: [run], requests: [] });
  const fresh = preparePeerOverview({
    cursor: 43,
    runs: [{ id: "r1", status: "waiting_user", items: null }],
  } as never, sampleNode, client);
  assert.equal(fresh.runs[0].status, "waiting_user");
  assert.equal(fresh.runs[0].canSteer, undefined);
  assert.equal(fresh.runs[0].canPause, undefined);
  assert.equal(fresh.runs[0].items, items);
  client.clear();
});

test("invalidatePeerSessionCache and invalidatePeerComposerCache evict cached remote session and composer metadata", async () => {
  const qc = new QueryClient();
  const peer = {
    nodeId: "node-cache-1",
    node: { ...sampleNode, nodeId: "node-cache-1" },
    spaceId: "",
  };
  qc.setQueryData(["overview"], {
    agents: [{ id: "agent-1", archived: false }],
    chats: [],
    conversations: [],
    runs: [],
    requests: [],
  });

  let sessionTitle = "Old Title";
  let sessionFetches = 0;
  let composerVersion = 1;
  let composerFetches = 0;
  const raw = async <T,>(path: string, _body?: unknown, method?: string): Promise<T> => {
    if (path.includes("/sessions/s1/runs")) {
      sessionFetches += 1;
      return {
        session: { id: "s1", chatId: "c1", agentId: "agent-1", kind: "topic", title: sessionTitle },
        runs: [],
        requests: [],
        cursor: 1,
      } as T;
    }
    if (path.includes("/composer")) {
      composerFetches += 1;
      return {
        providers: [{ id: "claude", name: `Claude v${composerVersion}`, type: "claude" }],
        starredModels: { claude: composerVersion === 1 ? ["m1"] : ["m2"] },
        skills: [],
      } as T;
    }
    if (path.endsWith("/settings/starred-models") && method === "PUT") {
      return { ok: true } as T;
    }
    throw new Error(`unexpected path: ${path}`);
  };

  // Initial fetches populate PeerCache.
  const s1 = await peerApi<{ session: { title: string } }>(peer, "/sessions/s1", undefined, "GET", undefined, raw, qc);
  assert.equal(s1.session.title, "Old Title");
  assert.equal(sessionFetches, 1);

  // Without invalidation, PeerCache serves cached session.
  sessionTitle = "Renamed Title";
  const s1Cached = await peerApi<{ session: { title: string } }>(peer, "/sessions/s1", undefined, "GET", undefined, raw, qc);
  assert.equal(s1Cached.session.title, "Old Title");
  assert.equal(sessionFetches, 1);

  // After invalidatePeerSessionCache, GET /sessions/s1 fetches fresh metadata from host.
  invalidatePeerSessionCache(qc, "s1");
  const s1Fresh = await peerApi<{ session: { title: string } }>(peer, "/sessions/s1", undefined, "GET", undefined, raw, qc);
  assert.equal(s1Fresh.session.title, "Renamed Title");
  assert.equal(sessionFetches, 2);

  // Composer cache & starred models refresh after invalidatePeerComposerCache or PUT.
  const stars1 = await peerApi<Record<string, string[]>>(peer, "/settings/starred-models", undefined, "GET", undefined, raw, qc);
  assert.deepEqual(stars1, { claude: ["m1"] });
  assert.equal(composerFetches, 1);

  composerVersion = 2;
  invalidatePeerComposerCache(qc);
  const stars2 = await peerApi<Record<string, string[]>>(peer, "/settings/starred-models", undefined, "GET", undefined, raw, qc);
  assert.deepEqual(stars2, { claude: ["m2"] });
  assert.equal(composerFetches, 2);

  // PUT /settings/starred-models also evicts composer cache.
  await peerApi(peer, "/settings/starred-models", { claude: ["m3"] }, "PUT", undefined, raw, qc);
  await peerApi(peer, "/settings/starred-models", undefined, "GET", undefined, raw, qc);
  assert.equal(composerFetches, 3);
  qc.clear();
});

test("peerApi GET /overview requests runs+requests with incremental cursor and coalesces anchored session runs", async () => {
  const qc = new QueryClient();
  const peer = {
    nodeId: "node-inc-1",
    node: { ...sampleNode, nodeId: "node-inc-1" },
    spaceId: "",
  };
  const calls: string[] = [];
  let overviewCall = 0;
  let sessionRunCalls = 0;
  const raw = async <T,>(path: string): Promise<T> => {
    calls.push(path);
    if (path.includes("/overview?")) {
      overviewCall += 1;
      if (overviewCall === 1) {
        return {
          node: peer.node,
          agents: [{ id: "a1", name: "Alpha", archived: false }],
          chats: [
            { id: "c1", agentId: "a1", title: "One", updatedAt: "2026-12-23T01:00:00Z" },
            { id: "c2", agentId: "a1", title: "Two", updatedAt: "2026-12-23T02:00:00Z" },
          ],
          conversations: [
            { id: "s1", chatId: "c1", agentId: "a1", kind: "main", title: "One", preview: "p1", messageAt: "2026-12-23T01:00:00Z" },
          ],
          runs: [],
          requests: [],
          cursor: 10,
          syncCursor: { epoch: "ep-1", sequence: 10 },
        } as T;
      }
      if (overviewCall === 2) {
        return {
          node: peer.node,
          incremental: true,
          noChanges: true,
          agents: [],
          chats: [],
          conversations: [],
          runs: [],
          requests: [],
          cursor: 10,
          syncCursor: { epoch: "ep-1", sequence: 10 },
        } as T;
      }
      return {
        node: peer.node,
        incremental: true,
        agents: [],
        allChatIds: ["c1", "c3"],
        allConversationIds: ["s1"],
        chats: [
          { id: "c3", agentId: "a1", title: "Three", updatedAt: "2026-12-23T03:00:00Z" },
        ],
        conversations: [
          { id: "s1", chatId: "c1", agentId: "a1", kind: "main", title: "One", preview: "updated", messageAt: "2026-12-23T03:00:00Z" },
        ],
        runs: [],
        requests: [],
        cursor: 15,
        syncCursor: { epoch: "ep-1", sequence: 15 },
      } as T;
    }
    if (path.includes("/sessions/s-anchor/runs")) {
      sessionRunCalls += 1;
      await new Promise((r) => setTimeout(r, 15));
      return {
        session: { id: "s-anchor", chatId: "c1", agentId: "a1", kind: "topic", title: "Anchored" },
        runs: [{ id: "r-anchor", chatId: "c1", sessionId: "s-anchor", agentId: "a1", status: "completed", sequence: 5 }],
        requests: [],
        cursor: 5,
      } as T;
    }
    throw new Error(`unexpected path: ${path}`);
  };

  // 1. Cold overview requests runs+requests without progress=1.
  const ov1 = await peerApi<{ agents: Array<{ id: string }>; chats: Array<{ id: string }>; cursor: number }>(
    peer, "/overview", undefined, "GET", undefined, raw, qc,
  );
  assert.equal(calls[0], "/nodes/node-inc-1/overview?runs=1&requests=1");
  assert.equal(ov1.agents.length, 1);
  assert.equal(ov1.chats.length, 2);
  qc.setQueryData(["overview"], ov1);

  // 2. Subsequent overview passes incremental after+epoch; noChanges preserves cached data.
  const ov2 = await peerApi<{ agents: Array<{ id: string }>; chats: Array<{ id: string }>; cursor: number }>(
    peer, "/overview", undefined, "GET", undefined, raw, qc,
  );
  assert.equal(calls[1], "/nodes/node-inc-1/overview?runs=1&requests=1&after=10&epoch=ep-1");
  assert.equal(ov2.agents.length, 1);
  assert.equal(ov2.chats.length, 2);
  qc.setQueryData(["overview"], ov2);

  // 3. Delta merges new chat c3, prunes removed c2, updates conversation preview, keeps agents.
  const ov3 = await peerApi<{
    agents: Array<{ id: string }>;
    chats: Array<{ id: string }>;
    conversations: Array<{ id: string; preview: string }>;
    cursor: number;
  }>(peer, "/overview", undefined, "GET", undefined, raw, qc);
  assert.equal(ov3.agents.length, 1);
  assert.deepEqual(ov3.chats.map((c) => c.id), ["c3", "c1"]);
  assert.equal(ov3.conversations[0].preview, "updated");
  assert.equal(ov3.cursor, 15);

  // 4. Anchored /sessions/{id}/runs?through=... coalesces concurrent GET /sessions/{id} into 1 RTT.
  const [runsRes, sessRes] = await Promise.all([
    peerApi<{ runs: Array<{ id: string }> }>(peer, "/sessions/s-anchor/runs?before=0&limit=30&through=r-anchor", undefined, "GET", undefined, raw, qc),
    peerApi<{ session: { title: string } }>(peer, "/sessions/s-anchor", undefined, "GET", undefined, raw, qc),
  ]);
  assert.equal(sessionRunCalls, 1);
  assert.equal(runsRes.runs[0].id, "r-anchor");
  assert.equal(sessRes.session.title, "Anchored");
  qc.clear();
});

test("preparePeerOverview and peerApi clear finished runs, answered requests, and last deleted entities across new and legacy v0.7.0 hosts", async () => {
  const qc = new QueryClient();
  const peer = {
    nodeId: "node-tristate-1",
    node: { ...sampleNode, nodeId: "node-tristate-1", accessLevel: "admin" as const },
    spaceId: "",
  };

  // Seed active run, pending approval, single agent, project, chat, and conversation.
  const seeded = preparePeerOverview(
    {
      node: peer.node,
      agents: [{ id: "a1", name: "Alpha", archived: false }] as never,
      projects: [{ id: "p1", name: "SoloProj", rootPath: "/proj" }] as never,
      chats: [{ id: "c1", agentId: "a1", title: "SoloChat", updatedAt: "2026-12-25T01:00:00Z" }] as never,
      conversations: [
        { id: "s1", chatId: "c1", agentId: "a1", kind: "main", title: "SoloChat", messageAt: "2026-12-25T01:00:00Z" },
      ] as never,
      runs: [{ id: "r1", chatId: "c1", sessionId: "s1", agentId: "a1", status: "running", items: [], attachments: [] }] as never,
      requests: [{ id: "req1", runId: "r1", chatId: "c1", sessionId: "s1", status: "pending", questions: [] }] as never,
      cursor: 10,
      syncCursor: { epoch: "ep-1", sequence: 10 },
    } as never,
    peer.node as never,
    qc,
  );
  qc.setQueryData(["overview"], seeded);

  // 1. Legacy v0.7.0 host omits empty runs & requests on GET /overview?runs=1&requests=1 ->
  // peerApi knows runs=1&requests=1 were requested and clears stale running/pending state.
  const afterLegacyEmpty = await peerApi<{
    runs: unknown[];
    requests: unknown[];
    agents: unknown[];
    projects: unknown[];
    chats: unknown[];
    conversations: unknown[];
  }>(
    peer,
    "/overview",
    undefined,
    "GET",
    undefined,
    async () =>
      ({
        node: peer.node,
        incremental: true,
        noChanges: true,
        agents: [],
        chats: [],
        conversations: [],
        // runs and requests intentionally omitted (v0.7.0 Go omitempty wire format)
        cursor: 11,
        syncCursor: { epoch: "ep-1", sequence: 11 },
      }) as never,
    qc,
  );
  assert.equal(afterLegacyEmpty.runs.length, 0);
  assert.equal(afterLegacyEmpty.requests.length, 0);
  assert.equal(afterLegacyEmpty.agents.length, 1);
  assert.equal(afterLegacyEmpty.projects.length, 1);
  assert.equal(afterLegacyEmpty.chats.length, 1);
  qc.setQueryData(["overview"], afterLegacyEmpty);

  // 2. New host emits explicit empty allAgentIds/allChatIds/allConversationIds/projects []
  // when deleting the last entities -> zero ghosts remain.
  const afterDeleteAll = await peerApi<{
    agents: unknown[];
    projects: unknown[];
    chats: unknown[];
    conversations: unknown[];
    runs: unknown[];
    requests: unknown[];
  }>(
    peer,
    "/overview",
    undefined,
    "GET",
    undefined,
    async () =>
      ({
        node: peer.node,
        incremental: true,
        agents: [],
        projects: [],
        allAgentIds: [],
        allChatIds: [],
        allConversationIds: [],
        chats: [],
        conversations: [],
        runs: [],
        requests: [],
        cursor: 12,
        syncCursor: { epoch: "ep-1", sequence: 12 },
      }) as never,
    qc,
  );
  assert.equal(afterDeleteAll.agents.length, 0);
  assert.equal(afterDeleteAll.projects.length, 0);
  assert.equal(afterDeleteAll.chats.length, 0);
  assert.equal(afterDeleteAll.conversations.length, 0);

  // 3. Directory snapshot (/api/nodes) with 0 agents still counts as synced via syncCursor/cursor
  // and clears stale runs/requests when explicit empty arrays are present.
  const zeroAgentEntry = {
    node: peer.node,
    agents: [],
    projects: [],
    chats: [],
    conversations: [],
    runs: [],
    requests: [],
    cursor: 13,
    syncCursor: { epoch: "ep-1", sequence: 13 },
  };
  assert.equal(hasDirectoryOverview(zeroAgentEntry as never), true);
  assert.equal(
    hasDirectoryOverview({ node: peer.node, agents: [], chats: [], conversations: [], cursor: 0 } as never),
    false,
  );
  qc.setQueryData(["overview"], seeded);
  const fromDir = preparePeerOverview(zeroAgentEntry as never, peer.node as never, qc);
  assert.equal(fromDir.agents.length, 0);
  assert.equal(fromDir.projects.length, 0);
  assert.equal(fromDir.runs.length, 0);
  assert.equal(fromDir.requests.length, 0);

  // 4. Scoped chat/session page refresh returning requests: [] clears stale pending requests
  // only for that chat/session without touching other chats.
  qc.setQueryData(["overview"], {
    ...seeded,
    requests: [
      { id: "req-c1", runId: "r1", chatId: "c1", sessionId: "s1", status: "pending", questions: [] },
      { id: "req-c2", runId: "r2", chatId: "c2", sessionId: "s2", status: "pending", questions: [] },
    ],
  });
  await peerApi(
    peer,
    "/chats/c1?limit=20",
    undefined,
    "GET",
    undefined,
    async () => ({ chat: { id: "c1" }, sessions: [], entries: [], runs: [], requests: [], cursor: 14 }) as never,
    qc,
  );
  const afterChatRefresh = qc.getQueryData<{ requests: Array<{ id: string }> }>(["overview"]);
  assert.deepEqual(
    afterChatRefresh?.requests.map((r) => r.id),
    ["req-c2"],
  );
  await peerApi(
    peer,
    "/sessions/s2/runs?before=0&limit=20",
    undefined,
    "GET",
    undefined,
    async () => ({ runs: [], requests: [], cursor: 15 }) as never,
    qc,
  );
  const afterSessionRefresh = qc.getQueryData<{ requests: Array<{ id: string }> }>(["overview"]);
  assert.deepEqual(afterSessionRefresh?.requests, []);
  qc.clear();
});

test("delayed peer history cannot erase new approvals or resurrect answered questions", async () => {
  const client = new QueryClient();
  const peer = { nodeId: sampleNode.nodeId, node: sampleNode, spaceId: "" };
  const pending = {
    id: "approval", runId: "r1", sessionId: "s1", chatId: "c1",
    status: "pending", questions: [],
  };
  const overview = {
    runs: [],
    requests: [pending],
    cursor: 25,
    syncCursor: { epoch: "new", sequence: 20 },
  };
  for (const path of ["/chats/c1", "/sessions/s1/runs", "/agents/a1/topics"]) {
    for (const [epoch, sequence] of [["new", 22], ["old", 70]] as const) {
      client.setQueryData(["overview"], overview, { updatedAt: 10 });
      await client.invalidateQueries({ queryKey: ["overview"], refetchType: "none" });
      const page = {
        runs: [],
        requests: [{ ...pending, id: "already-answered" }],
        cursor: sequence,
        syncCursor: { epoch, sequence },
      };
      await peerApi(peer, path, undefined, "GET", undefined, async () => page as never, client);
      assert.deepEqual(client.getQueryData(["overview"]), overview);
      assert.equal(client.getQueryState(["overview"])?.isInvalidated, true);
      assert.equal(client.getQueryState(["overview"])?.dataUpdatedAt, 10);
    }
  }
  await peerApi(peer, "/sessions/s1/runs", undefined, "GET", undefined, async () =>
    ({ runs: [], requests: [], cursor: 26 }) as never, client);
  assert.deepEqual(client.getQueryData(["overview"]), { ...overview, requests: [] });
  assert.equal(client.getQueryState(["overview"])?.isInvalidated, true);
  assert.equal(client.getQueryState(["overview"])?.dataUpdatedAt, 10);
  client.clear();
});

test("old peer pages cannot finish a restored run or dismiss a newer approval", async () => {
  const client = new QueryClient();
  const peer = { nodeId: sampleNode.nodeId, node: sampleNode, spaceId: "" };
  const run = { id: "r1", chatId: "c1", sessionId: "s1", status: "waiting_user", items: [] };
  const live = {
    cursor: 25,
    syncCursor: { epoch: "new", sequence: 25 },
    runs: [run],
    requests: [{ id: "p1", sessionId: "s1", chatId: "c1", status: "pending" }],
  };
  for (const path of ["/chats/c1", "/sessions/s1/runs", "/agents/a1/topics"]) {
    for (const [epoch, sequence] of [["old", 70], ["new", 22]] as const) {
      client.setQueryData(["overview"], live);
      await peerApi(peer, path, undefined, "GET", undefined, async () => ({
        cursor: sequence,
        syncCursor: { epoch, sequence },
        runs: [{ ...run, status: epoch === "old" ? "completed" : "running" }],
        requests: [],
      }) as never, client);
      assert.deepEqual(client.getQueryData(["overview"]), live);
    }
  }
  client.clear();
});

test("failed and aborted peer reads release their inflight entry without updating the overview", async () => {
  const client = new QueryClient();
  const peer = { nodeId: sampleNode.nodeId, node: sampleNode, spaceId: "" };
  const key = ["overview"];
  const overview = { cursor: 2, conversations: [], runs: [], requests: [{ id: "req", sessionId: "s1" }] };
  client.setQueryData(key, overview);
  const path = "/sessions/s1/runs?before=0";
  await assert.rejects(peerApi(peer, path, undefined, "GET", undefined,
    async () => { throw new Error("read failed"); }, client), /read failed/);
  // A transport may still deliver the response after cancellation.
  const controller = new AbortController();
  const request = peerApi(peer, path, undefined, "GET", controller.signal, async () => ({
    cursor: 3, runs: [], requests: [], session: { id: "s1", title: "old" },
  }) as never, client);
  controller.abort();
  await assert.rejects(request, { name: "AbortError" });
  assert.deepEqual(client.getQueryData(key), overview);
  const next = await peerApi<{ session: { title: string } }>(
    peer, "/sessions/s1", undefined, "GET", undefined, async () =>
      ({ cursor: 4, runs: [], session: { id: "s1", title: "fresh" } }) as never,
    client,
  );
  assert.equal(next.session.title, "fresh");
  client.clear();
});

test("peerApi POST /messages Receipt synthesis preserves tail sequence, commandId, steerRunId, attachments, and fresher WS runs", async () => {
  const { createQueryClient } = await import("../src/api/client.ts");
  const { optimisticRunId, runSendKey } = await import("../src/api/sendCache.ts");
  const qc = createQueryClient();
  const peer = {
    nodeId: "node-send-1",
    spaceId: "space-1",
    node: {
      nodeId: "node-send-1",
      name: "Remote Mac",
      platform: "darwin",
      online: true,
      accessLevel: "admin" as const,
      canControl: true,
      features: ["peer_v1"],
    },
  } as unknown as PeerNodeConfig;

  const existingRun = {
    id: "run-existing-1",
    chatId: "chat-r1",
    sessionId: "sess-r1",
    agentId: "agent-r1",
    sequence: 40,
    input: "prior turn",
    selection: { provider: "codex", model: "gpt-5" },
    attachments: [],
    handoff: false,
    status: "completed",
    items: [],
    createdAt: "2026-12-30T00:00:00Z",
    operation: "main",
  };
  const optCmdId = "11111111-1111-4111-8111-111111111111";
  const optRun = {
    ...existingRun,
    id: optimisticRunId(optCmdId),
    commandId: optCmdId,
    sequence: 41,
    input: "hello remote",
    status: "starting",
    attachments: [
      { id: "att-1", name: "shot.png", contentType: "image/png", size: 128 },
    ],
  };

  qc.setQueryData(["overview"], {
    cursor: 10,
    agents: [],
    projects: [],
    chats: [{ id: "chat-r1", agentId: "agent-r1", title: "Remote", source: "user", createdAt: "", updatedAt: "" }],
    conversations: [],
    runs: [],
    requests: [],
  });
  qc.setQueryData(["chat", "chat-r1"], {
    pages: [
      {
        chat: { id: "chat-r1", agentId: "agent-r1", title: "Remote", source: "user", createdAt: "", updatedAt: "" },
        sessions: [],
        entries: [
          { sessionId: "sess-r1", runId: existingRun.id, kind: "main", sequence: 40, replyCount: 0 },
          { sessionId: "sess-r1", runId: optRun.id, kind: "main", sequence: 41, replyCount: 0 },
        ],
        runs: [existingRun, optRun],
        requests: [],
        cursor: 10,
        hasMore: false,
      },
    ],
    pageParams: [{ before: 0 }],
  });

  // 1. Idle remote main send: Receipt synthesizes sequence=41 (NOT 0), keeps commandId, agentId, attachments.
  const sent = await peerApi<{
    id: string;
    commandId?: string;
    agentId: string;
    sequence: number;
    status: string;
    attachments: Array<{ id: string }>;
  }>(
    peer,
    "/messages",
    {
      commandId: optCmdId,
      chatId: "chat-r1",
      operation: "main",
      text: "hello remote",
      attachmentIds: ["att-1"],
      selection: { provider: "codex", model: "gpt-5" },
    },
    "POST",
    undefined,
    async () =>
      ({
        id: optCmdId,
        status: "accepted",
        chatId: "chat-r1",
        sessionId: "sess-r1",
        runId: "run-remote-real-1",
      }) as never,
    qc,
  );
  assert.equal(sent.id, "run-remote-real-1");
  assert.equal(sent.sequence, 41);
  assert.equal(sent.commandId, optCmdId);
  assert.equal(sent.agentId, "agent-r1");
  assert.equal(sent.status, "starting");
  assert.deepEqual(sent.attachments.map((a) => a.id), ["att-1"]);
  // Even after the remote host later returns a `hub:` hashed commandId, runSendKey stays stable.
  assert.equal(
    runSendKey({ id: "run-remote-real-1", commandId: "hub:hashed999" }),
    `cmd:${optCmdId}`,
  );

  // 2. Remote steer send: Receipt status="accepted" still yields status="queued" + steerRunId.
  const steerCmdId = "22222222-2222-4222-8222-222222222222";
  const steered = await peerApi<{
    id: string;
    status: string;
    steerRunId?: string;
    sequence: number;
  }>(
    peer,
    "/messages",
    {
      commandId: steerCmdId,
      chatId: "chat-r1",
      operation: "main",
      delivery: "steer",
      steerRunId: "run-remote-real-1",
      text: "actually change it",
    },
    "POST",
    undefined,
    async () =>
      ({
        id: steerCmdId,
        status: "accepted",
        chatId: "chat-r1",
        sessionId: "sess-r1",
        runId: "run-remote-steer-2",
      }) as never,
    qc,
  );
  assert.equal(steered.status, "queued");
  assert.equal(steered.steerRunId, "run-remote-real-1");
  assert.equal(steered.sequence, 41);

  // 3. If WS already delivered the canonical run with real sequence=88 before Receipt, return it directly.
  const wsCmdId = "33333333-3333-4333-8333-333333333333";
  qc.setQueryData(["overview"], {
    cursor: 20,
    agents: [],
    projects: [],
    chats: [{ id: "chat-r1", agentId: "agent-r1", title: "Remote", source: "user", createdAt: "", updatedAt: "" }],
    conversations: [],
    runs: [
      {
        ...existingRun,
        id: "run-ws-ahead",
        sequence: 88,
        status: "running",
        items: [{ id: "txt-1", kind: "text", title: "", status: "running", text: "streaming..." }],
      },
    ],
    requests: [],
  });
  const fromWs = await peerApi<{ id: string; sequence: number; status: string; items: unknown[] }>(
    peer,
    "/messages",
    {
      commandId: wsCmdId,
      chatId: "chat-r1",
      operation: "main",
      text: "fast ws",
    },
    "POST",
    undefined,
    async () =>
      ({
        id: wsCmdId,
        status: "accepted",
        chatId: "chat-r1",
        sessionId: "sess-r1",
        runId: "run-ws-ahead",
      }) as never,
    qc,
  );
  assert.equal(fromWs.sequence, 88);
  assert.equal(fromWs.status, "running");
  assert.equal(fromWs.items.length, 1);
  qc.clear();
});
