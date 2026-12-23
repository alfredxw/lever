import assert from "node:assert/strict";
import { existsSync } from "node:fs";
import { registerHooks } from "node:module";
import { dirname, resolve } from "node:path";
import test from "node:test";
import { fileURLToPath, pathToFileURL } from "node:url";
import {
  connectEvents,
  createQueryClient,
  registerClientPeer,
  type PeerNodeConfig,
} from "../src/api/client.ts";
import {
  setRealtimeSubscribeOverride,
  type ChannelHandlers,
} from "../src/api/realtime.ts";
import {
  applyRemoteStarredModels,
  resetStarredModelsSyncStateForTests,
  syncStarredModelsForClient,
  toggleModelStar,
} from "../src/features/runtime/runtimePreferences.ts";

function installMemoryLocalStorage() {
  const store = new Map<string, string>();
  const storage: Storage = {
    get length() {
      return store.size;
    },
    clear() {
      store.clear();
    },
    getItem(key: string) {
      return store.has(key) ? store.get(key)! : null;
    },
    key(index: number) {
      return Array.from(store.keys())[index] ?? null;
    },
    removeItem(key: string) {
      store.delete(key);
    },
    setItem(key: string, value: string) {
      store.set(key, String(value));
    },
  };
  return { storage, store };
}

test("starred models sync per-host without resurrecting unstarred models and refresh on starred-models realtime event", async () => {
  const prevStorage = globalThis.localStorage;
  const prevFetch = globalThis.fetch;
  const { storage, store } = installMemoryLocalStorage();
  (globalThis as unknown as { localStorage: Storage }).localStorage = storage;
  resetStarredModelsSyncStateForTests();

  const localClient = createQueryClient();
  const remoteClient = createQueryClient();
  const remotePeer: PeerNodeConfig = {
    nodeId: "node-cloud-1",
    spaceId: "space-1",
    node: {
      nodeId: "node-cloud-1",
      publicKey: "",
      name: "Cloud Box",
      platform: "linux",
      protocolVersion: 1,
      minCompatibleProtocol: 1,
      features: ["peer_v1"],
      online: true,
      draining: false,
      canControl: true,
      accessLevel: "admin",
      readOnlyFs: false,
    },
  };
  registerClientPeer(remoteClient, remotePeer);
  remoteClient.setQueryData(["overview"], {
    cursor: 1,
    agents: [{ id: "agent-r1", archived: false }],
    projects: [],
    chats: [],
    conversations: [],
    runs: [],
    requests: [],
  });

  const requests: Array<{ url: string; method: string; body?: string }> = [];
  let serverLocalStars: Record<string, string[]> = { claude: ["m1", "m2"] };
  let serverRemoteStars: Record<string, string[]> = { codex: ["r-m1"] };

  globalThis.fetch = (async (input: string | URL | Request, init?: RequestInit) => {
    const url = typeof input === "string" ? input : input instanceof URL ? input.href : input.url;
    const method = init?.method ?? "GET";
    requests.push({
      url,
      method,
      body: typeof init?.body === "string" ? init.body : undefined,
    });
    if (url === "/api/settings/starred-models" && method === "GET") {
      return new Response(JSON.stringify(serverLocalStars), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }
    if (url === "/api/settings/starred-models" && method === "PUT") {
      serverLocalStars = JSON.parse(String(init?.body ?? "{}")) as Record<string, string[]>;
      return new Response(JSON.stringify(serverLocalStars), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }
    if (url.includes("/api/nodes/node-cloud-1/agents/agent-r1/composer") && method === "GET") {
      return new Response(
        JSON.stringify({
          providers: [{ id: "codex", name: "Codex", type: "codex" }],
          starredModels: serverRemoteStars,
          skills: [],
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }
    if (url === "/api/nodes/node-cloud-1/settings/starred-models" && method === "PUT") {
      serverRemoteStars = JSON.parse(String(init?.body ?? "{}")) as Record<string, string[]>;
      return new Response(JSON.stringify(serverRemoteStars), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }
    throw new Error(`unexpected fetch: ${method} ${url}`);
  }) as typeof fetch;

  const subs = new Map<string, Set<ChannelHandlers<unknown>>>();
  setRealtimeSubscribeOverride((_wsPath, channel, handlers) => {
    let set = subs.get(channel);
    if (!set) {
      set = new Set();
      subs.set(channel, set);
    }
    set.add(handlers);
    return () => set?.delete(handlers);
  });

  const closeLocal = connectEvents(0, undefined, { client: localClient, peer: null });
  const closeRemote = connectEvents(0, undefined, { client: remoteClient, peer: remotePeer });

  try {
    // 1. Initial local sync pulls server state & marks migrated.
    await syncStarredModelsForClient(localClient);
    assert.deepEqual(JSON.parse(store.get("lever:starred-models:claude") ?? "[]"), ["m1", "m2"]);
    assert.equal(store.get("lever:starred-models-migrated"), "1");

    // 2. Another device unstars m2 -> authoritative sync removes m2 instead of resurrecting it!
    serverLocalStars = { claude: ["m1"] };
    const { needsPush } = applyRemoteStarredModels("local", serverLocalStars);
    assert.equal(needsPush, false);
    assert.deepEqual(JSON.parse(store.get("lever:starred-models:claude") ?? "[]"), ["m1"]);

    // 3. Remote host syncs via its own Peer API & isolated storage key (never touches local keys).
    await syncStarredModelsForClient(remoteClient);
    assert.deepEqual(
      JSON.parse(store.get("lever:node:node-cloud-1:starred-models:codex") ?? "[]"),
      ["r-m1"],
    );
    toggleModelStar("codex", "r-m2", remoteClient);
    await new Promise((resolve) => setTimeout(resolve, 10));
    assert.deepEqual(serverRemoteStars, { codex: ["r-m1", "r-m2"] });

    // 4. Realtime `starred-models` event on remote host forces refresh from server.
    serverRemoteStars = { codex: ["r-m2"] };
    for (const h of subs.get("node:node-cloud-1:overview") ?? []) {
      h.onMessage({ type: "starred-models", sequence: 10 });
    }
    await new Promise((resolve) => setTimeout(resolve, 20));
    assert.deepEqual(
      JSON.parse(store.get("lever:node:node-cloud-1:starred-models:codex") ?? "[]"),
      ["r-m2"],
    );
  } finally {
    closeLocal();
    closeRemote();
    localClient.clear();
    remoteClient.clear();
    setRealtimeSubscribeOverride(null);
    globalThis.fetch = prevFetch;
    (globalThis as unknown as { localStorage: Storage }).localStorage = prevStorage;
    resetStarredModelsSyncStateForTests();
  }
});

test("createAgentSidebarState syncs order, sort, filter, pinned, hidden, and device grouping across browser tabs via storage events", async () => {
  const webSrcDir = resolve(import.meta.dirname, "../src");
  const stubHostContextUrl = `${pathToFileURL(resolve(webSrcDir, "api/hostContext.tsx")).href}?unit-stub`;
  registerHooks({
    resolve(specifier, context, nextResolve) {
      if (specifier === "@/api/hostContext") {
        return { url: stubHostContextUrl, shortCircuit: true };
      }
      if (specifier.startsWith("@/")) {
        const base = resolve(webSrcDir, specifier.slice(2));
        for (const candidate of [base, `${base}.ts`, `${base}.tsx`, resolve(base, "index.ts")]) {
          if (existsSync(candidate)) {
            return { url: pathToFileURL(candidate).href, shortCircuit: true };
          }
        }
      }
      if (
        (specifier.startsWith("./") || specifier.startsWith("../")) &&
        context.parentURL?.startsWith("file://")
      ) {
        const parentDir = dirname(fileURLToPath(context.parentURL.split("?")[0]));
        const base = resolve(parentDir, specifier);
        if (!existsSync(base)) {
          for (const candidate of [`${base}.ts`, `${base}.tsx`]) {
            if (existsSync(candidate)) {
              return { url: pathToFileURL(candidate).href, shortCircuit: true };
            }
          }
        }
      }
      return nextResolve(specifier, context);
    },
    load(url, context, nextLoad) {
      if (url === stubHostContextUrl) {
        return {
          format: "module",
          source: `export const agentAddressKey = (h, a) => h === "local" ? a : "node/" + h + "/" + a;`,
          shortCircuit: true,
        };
      }
      return nextLoad(url, context);
    },
  });

  const prevStorage = globalThis.localStorage;
  const prevWindow = globalThis.window;
  const { storage } = installMemoryLocalStorage();
  const winTarget = new EventTarget();
  (globalThis as unknown as { localStorage: Storage }).localStorage = storage;
  (globalThis as unknown as { window: unknown }).window = winTarget;

  try {
    const { createAgentSidebarState } = await import(
      "../src/features/agents/useAgentOrder.ts"
    );
    const sidebar = createAgentSidebarState();
    let notifications = 0;
    const unsub = sidebar.subscribe(() => {
      notifications += 1;
    });

    assert.equal(sidebar.getSnapshot().sort, "recent");
    assert.deepEqual(sidebar.getSnapshot().pinnedAgents, []);

    // Simulate another browser tab mutating sidebar preferences in localStorage.
    storage.setItem("lever:agent-sort", "manual");
    storage.setItem("lever:agent-order", JSON.stringify(["a2", "a1"]));
    storage.setItem("lever:agent-view", "recent");
    storage.setItem("lever:agent-pinned", JSON.stringify(["a2"]));
    storage.setItem("lever:agent-hidden", JSON.stringify(["a3"]));
    storage.setItem("lever:agent-group-device", "1");

    winTarget.dispatchEvent(
      Object.assign(new Event("storage"), {
        key: "lever:agent-order",
        storageArea: storage,
      }),
    );

    const snap = sidebar.getSnapshot();
    assert.equal(notifications, 1);
    assert.equal(snap.sort, "manual");
    assert.deepEqual(snap.manualOrder, ["a2", "a1"]);
    assert.equal(snap.filter, "recent");
    assert.deepEqual(snap.pinnedAgents, ["a2"]);
    assert.deepEqual(snap.hiddenAgents, ["a3"]);
    assert.equal(snap.groupByDevice, true);

    // Unrelated storage keys do not notify listeners.
    winTarget.dispatchEvent(
      Object.assign(new Event("storage"), {
        key: "unrelated-key",
        storageArea: storage,
      }),
    );
    assert.equal(notifications, 1);
    unsub();
  } finally {
    (globalThis as unknown as { localStorage: Storage }).localStorage = prevStorage;
    (globalThis as unknown as { window: unknown }).window = prevWindow;
  }
});
