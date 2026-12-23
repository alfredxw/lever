import assert from "node:assert/strict";
import test from "node:test";
import { APIError } from "../src/api/client.ts";
import {
  disconnectRealtimePath,
  nudgeRealtimeReconnect,
  setRealtimeWebSocketFactory,
  subscribeChannel,
} from "../src/api/realtime.ts";
import {
  extractHostIdFromCloudUrl,
  WebE2EERouter,
  type WebE2EEHostSessionLike,
} from "../src/cloud/webE2EERouter.ts";

interface RecordedCall {
  kind: "api" | "blob" | "ws";
  url: string;
  method?: string;
  body?: unknown;
  protocols?: string | string[];
}

function createFakeSession(hostId: string) {
  const calls: RecordedCall[] = [];
  const session: WebE2EEHostSessionLike = {
    async requestNodeApi<T>(
      fullPath: string,
      method: string,
      body?: unknown,
    ): Promise<T> {
      calls.push({ kind: "api", url: fullPath, method, body });
      return { hostId, path: fullPath, method } as T;
    },
    async fetchNodeBlob(fullPath: string) {
      calls.push({ kind: "blob", url: fullPath });
      return {
        blob: new Blob([hostId], { type: "text/plain" }),
        contentType: "text/plain",
      };
    },
    createWebSocket(rawUrl: string, protocols?: string | string[]) {
      calls.push({ kind: "ws", url: rawUrl, protocols });
      return {
        url: rawUrl,
        protocol: hostId,
        readyState: 1,
      } as unknown as WebSocket;
    },
  };
  return { session, calls };
}

test("extractHostIdFromCloudUrl parses node API, blob, feature WS, and realtime paths", () => {
  assert.equal(
    extractHostIdFromCloudUrl("/api/nodes/host-alpha/overview"),
    "host-alpha",
  );
  assert.equal(
    extractHostIdFromCloudUrl(
      "/api/nodes/host%2Fbeta%3A1/agents/a1/chat?limit=50",
    ),
    "host/beta:1",
  );
  assert.equal(
    extractHostIdFromCloudUrl(
      "wss://app.lever.wang/api/nodes/host-alpha/agents/a1/terminal?cols=120",
    ),
    "host-alpha",
  );
  assert.equal(
    extractHostIdFromCloudUrl("/api/spaces/host-beta/realtime"),
    "host-beta",
  );
  assert.equal(
    extractHostIdFromCloudUrl(
      "wss://app.lever.wang/api/spaces/host%3Agamma/realtime?format=json",
    ),
    "host:gamma",
  );
  assert.equal(extractHostIdFromCloudUrl("/api/overview"), null);
  assert.equal(extractHostIdFromCloudUrl("/api/realtime"), null);
  assert.equal(extractHostIdFromCloudUrl("/api/spaces/space-1/devices"), null);
});

test("WebE2EERouter routes JSON API, blobs, feature WS, and realtime WS concurrently across hosts", async () => {
  const router = new WebE2EERouter();
  const hostA = createFakeSession("host-a");
  const hostB = createFakeSession("host-b");
  router.setSession("host-a", hostA.session);
  router.setSession("host-b", hostB.session);

  const [resA, resB, blobA, blobB] = await Promise.all([
    router.requestNodeApi<{ hostId: string }>(
      "/api/nodes/host-a/overview",
      "GET",
    ),
    router.requestNodeApi<{ hostId: string }>(
      "/api/nodes/host-b/chats/c1/send",
      "POST",
      { text: "hello" },
    ),
    router.fetchNodeBlob("/api/nodes/host-a/files/raw?path=a.png"),
    router.fetchNodeBlob("/api/nodes/host-b/files/raw?path=b.png"),
  ]);

  assert.equal(resA.hostId, "host-a");
  assert.equal(resB.hostId, "host-b");
  assert.equal(await blobA.blob.text(), "host-a");
  assert.equal(await blobB.blob.text(), "host-b");

  const termWsA = router.createWebSocket(
    "wss://app.lever.wang/api/nodes/host-a/agents/a1/terminal",
    "terminal",
  );
  const RealtimeWS = router.createRealtimeWebSocketConstructor();
  assert.equal(router.createRealtimeWebSocketConstructor(), RealtimeWS);
  const rtWsA = new RealtimeWS("wss://app.lever.wang/api/spaces/host-a/realtime");
  const rtWsB = new RealtimeWS("wss://app.lever.wang/api/spaces/host-b/realtime");

  assert.equal(termWsA.protocol, "host-a");
  assert.equal(rtWsA.protocol, "host-a");
  assert.equal(rtWsB.protocol, "host-b");

  assert.equal(hostA.calls.length, 4);
  assert.equal(hostB.calls.length, 3);
});

test("WebE2EERouter isolates disconnected or removed hosts without affecting live peers", async () => {
  const router = new WebE2EERouter();
  const hostA = createFakeSession("host-a");
  const hostB = createFakeSession("host-b");
  router.setSession("host-a", hostA.session);
  router.setSession("host-b", hostB.session);

  // Removing host-b must not touch host-a
  assert.equal(router.deleteSession("host-b", hostA.session), false);
  assert.equal(router.deleteSession("host-b", hostB.session), true);

  const ok = await router.requestNodeApi<{ hostId: string }>(
    "/api/nodes/host-a/overview",
    "GET",
  );
  assert.equal(ok.hostId, "host-a");

  await assert.rejects(
    router.requestNodeApi("/api/nodes/host-b/overview", "GET"),
    (err: unknown) => err instanceof APIError && err.status === 503,
  );
  await assert.rejects(
    router.fetchNodeBlob("/api/nodes/host-b/files/raw?path=x"),
    (err: unknown) => err instanceof APIError && err.status === 503,
  );
  await assert.rejects(
    router.requestNodeApi("/api/overview", "GET"),
    (err: unknown) => err instanceof APIError && err.status === 400,
  );

  // Realtime WebSocket for unavailable host settles asynchronously with transient close 1006
  // so Centrifuge backs off transiently and reconnects immediately on nudgeRealtimeReconnect.
  const RealtimeWS = router.createRealtimeWebSocketConstructor();
  const closedWs = new RealtimeWS(
    "wss://app.lever.wang/api/spaces/host-b/realtime",
  );
  const closeEvent = await new Promise<CloseEvent>((resolve) => {
    closedWs.onclose = (ev) => resolve(ev);
  });
  assert.equal(closeEvent.code, 1006);
  assert.equal(closedWs.readyState, 3);
});

test("disconnectRealtimePath isolates per-host Centrifuge pool teardown", () => {
  const opened: Array<{ url: string; closed: boolean }> = [];
  class FakeWS extends EventTarget {
    static readonly CONNECTING = 0;
    static readonly OPEN = 1;
    static readonly CLOSING = 2;
    static readonly CLOSED = 3;
    readonly CONNECTING = 0;
    readonly OPEN = 1;
    readonly CLOSING = 2;
    readonly CLOSED = 3;
    readyState = 0;
    readonly url: string;
    private readonly record: { url: string; closed: boolean };
    onopen: ((ev: Event) => void) | null = null;
    onmessage: ((ev: MessageEvent) => void) | null = null;
    onerror: ((ev: Event) => void) | null = null;
    onclose: ((ev: CloseEvent) => void) | null = null;
    constructor(url: string) {
      super();
      this.url = url;
      this.record = { url, closed: false };
      opened.push(this.record);
    }
    send() {}
    close() {
      this.readyState = 3;
      this.record.closed = true;
    }
  }

  const router = new WebE2EERouter();
  const makeWsSession = (): WebE2EEHostSessionLike => ({
    requestNodeApi: async () => undefined as never,
    fetchNodeBlob: async () => ({
      blob: new Blob([]),
      contentType: "application/octet-stream",
    }),
    createWebSocket: (url) => new FakeWS(url) as unknown as WebSocket,
  });
  router.setSession("host-a", makeWsSession());
  router.setSession("host-b", makeWsSession());
  setRealtimeWebSocketFactory(router.createRealtimeWebSocketConstructor());

  const unsubA = subscribeChannel(
    "/api/spaces/host-a/realtime",
    "node:host-a:overview",
    { onMessage: () => {} },
  );
  const unsubB = subscribeChannel(
    "/api/spaces/host-b/realtime",
    "node:host-b:overview",
    { onMessage: () => {} },
  );

  try {
    assert.equal(opened.length, 2);
    disconnectRealtimePath("/api/spaces/host-b/realtime");

    const sockA = opened.find((item) => item.url.includes("host-a"));
    const sockB = opened.find((item) => item.url.includes("host-b"));
    assert.ok(sockA && sockB);
    assert.equal(sockA.closed, false);
    assert.equal(sockB.closed, true);
  } finally {
    unsubA();
    unsubB();
    setRealtimeWebSocketFactory(null);
  }
});

test("DisconnectedE2EEWebSocket closes transiently (1006) so nudgeRealtimeReconnect connects once host tunnel is ready", async () => {
  const opened: string[] = [];
  class LiveFakeWS extends EventTarget {
    static readonly CONNECTING = 0;
    static readonly OPEN = 1;
    static readonly CLOSING = 2;
    static readonly CLOSED = 3;
    readonly CONNECTING = 0;
    readonly OPEN = 1;
    readonly CLOSING = 2;
    readonly CLOSED = 3;
    readyState = 0;
    readonly url: string;
    onopen: ((ev: Event) => void) | null = null;
    onmessage: ((ev: MessageEvent) => void) | null = null;
    onerror: ((ev: Event) => void) | null = null;
    onclose: ((ev: CloseEvent) => void) | null = null;
    constructor(url: string) {
      super();
      this.url = url;
      opened.push(url);
    }
    send() {}
    close() {
      this.readyState = 3;
    }
  }

  const router = new WebE2EERouter();
  setRealtimeWebSocketFactory(router.createRealtimeWebSocketConstructor());
  const hostId = "host-reconnect";
  const path = `/api/spaces/${hostId}/realtime`;

  const unsub = subscribeChannel(path, `node:${hostId}:overview`, {
    onMessage: () => {},
  });
  try {
    // Allow DisconnectedE2EEWebSocket microtask to emit transient close 1006.
    await new Promise((resolve) => setTimeout(resolve, 10));
    assert.equal(opened.length, 0);

    // Once the E2EE tunnel comes up, register session and nudge reconnect.
    router.setSession(hostId, {
      requestNodeApi: async () => undefined as never,
      fetchNodeBlob: async () => ({
        blob: new Blob([]),
        contentType: "application/octet-stream",
      }),
      createWebSocket: (url) => new LiveFakeWS(url) as unknown as WebSocket,
    });
    nudgeRealtimeReconnect(hostId);
    assert.equal(opened.length, 1);
    assert.ok(opened[0].includes(path));
  } finally {
    unsub();
    disconnectRealtimePath(path);
    setRealtimeWebSocketFactory(null);
  }
});
