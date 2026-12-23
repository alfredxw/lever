import assert from "node:assert/strict";
import { test } from "node:test";
import {
  disconnectRealtimePath,
  nudgeRealtimeReconnect,
  setRealtimeWebSocketFactory,
  subscribeChannel,
} from "../src/api/realtime.ts";

class StubWebSocket {
  static readonly CONNECTING = 0;
  static readonly OPEN = 1;
  static readonly CLOSING = 2;
  static readonly CLOSED = 3;

  static instances: StubWebSocket[] = [];

  readonly url: string;
  readyState = StubWebSocket.CONNECTING;
  onopen: ((ev: Event) => void) | null = null;
  onclose: ((ev: CloseEvent) => void) | null = null;
  onerror: ((ev: Event) => void) | null = null;
  onmessage: ((ev: MessageEvent) => void) | null = null;

  constructor(url: string) {
    this.url = url;
    StubWebSocket.instances.push(this);
  }

  send() {}

  close(code = 1000, reason = "") {
    if (this.readyState === StubWebSocket.CLOSED) return;
    this.readyState = StubWebSocket.CLOSED;
    this.onclose?.({ code, reason, wasClean: true } as CloseEvent);
  }

  fail() {
    this.readyState = StubWebSocket.CLOSED;
    this.onerror?.({} as Event);
    this.onclose?.({ code: 1006, reason: "network error", wasClean: false } as CloseEvent);
  }
}

test("nudgeRealtimeReconnect wakes Cloud Web /api/spaces/<hostId>/realtime immediately without touching other hosts", () => {
  StubWebSocket.instances = [];
  setRealtimeWebSocketFactory(StubWebSocket as unknown as typeof WebSocket);
  const hostA = "host-alpha";
  const hostB = "host-beta";
  const pathA = `/api/spaces/${encodeURIComponent(hostA)}/realtime`;
  const pathB = `/api/spaces/${encodeURIComponent(hostB)}/realtime`;

  const unsubA = subscribeChannel(pathA, `node:${hostA}:overview`, {
    onMessage: () => {},
  });
  const unsubB = subscribeChannel(pathB, `node:${hostB}:overview`, {
    onMessage: () => {},
  });

  try {
    assert.equal(StubWebSocket.instances.length, 2);
    const [wsA, wsB] = StubWebSocket.instances;
    assert.ok(wsA.url.includes(pathA));
    assert.ok(wsB.url.includes(pathB));

    // Put both Centrifuge clients into reconnect backoff (`State.Connecting`).
    wsA.fail();
    wsB.fail();
    assert.equal(StubWebSocket.instances.length, 2);

    // Nudging hostA must cancel its backoff timer and open a fresh socket
    // immediately while leaving hostB untouched.
    nudgeRealtimeReconnect(hostA);
    assert.equal(StubWebSocket.instances.length, 3);
    assert.ok(StubWebSocket.instances[2].url.includes(pathA));

    // Terminally disconnected (3503) sockets must not be resurrected by nudge.
    StubWebSocket.instances[2].close(3503, "revoked");
    nudgeRealtimeReconnect(hostA);
    assert.equal(StubWebSocket.instances.length, 3);
  } finally {
    unsubA();
    unsubB();
    disconnectRealtimePath(pathA);
    disconnectRealtimePath(pathB);
    setRealtimeWebSocketFactory(null);
  }
});

test("visibilitychange cancels Centrifuge reconnect backoff immediately (wake(true))", () => {
  const prevWindow = globalThis.window;
  const prevDocument = globalThis.document;
  const winTarget = new EventTarget();
  const docTarget = new EventTarget() as EventTarget & { visibilityState: string };
  docTarget.visibilityState = "visible";
  (globalThis as unknown as { window: unknown }).window = Object.assign(
    winTarget,
    { location: { href: "https://lever.invalid/" } },
  );
  (globalThis as unknown as { document: unknown }).document = docTarget;

  StubWebSocket.instances = [];
  setRealtimeWebSocketFactory(StubWebSocket as unknown as typeof WebSocket);
  const path = "/api/realtime";
  const unsub = subscribeChannel(path, "local:overview", { onMessage: () => {} });
  try {
    assert.equal(StubWebSocket.instances.length, 1);
    // Enter reconnect backoff (State.Connecting).
    StubWebSocket.instances[0].fail();
    assert.equal(StubWebSocket.instances.length, 1);

    // Returning to a visible tab must immediately cancel backoff and open a fresh socket.
    docTarget.dispatchEvent(new Event("visibilitychange"));
    assert.equal(StubWebSocket.instances.length, 2);
  } finally {
    unsub();
    disconnectRealtimePath(path);
    setRealtimeWebSocketFactory(null);
    (globalThis as unknown as { window: unknown }).window = prevWindow;
    (globalThis as unknown as { document: unknown }).document = prevDocument;
  }
});

test("second listener joining an already-subscribed channel receives onSubscribed via microtask", async () => {
  StubWebSocket.instances = [];
  class AutoSubWebSocket extends StubWebSocket {
    constructor(url: string) {
      super(url);
      queueMicrotask(() => {
        if (this.readyState === StubWebSocket.CLOSED) return;
        this.readyState = StubWebSocket.OPEN;
        this.onopen?.(new Event("open"));
      });
    }
    override send(data: string) {
      for (const line of String(data).split("\n")) {
        if (!line.trim()) continue;
        const msg = JSON.parse(line) as {
          id?: number;
          connect?: unknown;
          subscribe?: { channel?: string };
        };
        if (msg.connect) {
          this.onmessage?.({
            data: JSON.stringify({
              id: msg.id,
              connect: { client: "c1", version: "5", ping: 0 },
            }),
          } as MessageEvent);
        } else if (msg.subscribe) {
          this.onmessage?.({
            data: JSON.stringify({
              id: msg.id,
              subscribe: { recoverable: true, positioned: true, epoch: "e1", offset: 0 },
            }),
          } as MessageEvent);
        }
      }
    }
  }

  setRealtimeWebSocketFactory(AutoSubWebSocket as unknown as typeof WebSocket);
  const path = "/api/realtime";
  let firstSubbed = 0;
  let secondInfo: { wasRecovering: boolean; recovered: boolean } | undefined;
  let canceledInfo: { wasRecovering: boolean; recovered: boolean } | undefined;

  const unsub1 = subscribeChannel(path, "local:chat:c1", {
    onMessage: () => {},
    onSubscribed: () => {
      firstSubbed += 1;
    },
  });
  let unsub2 = () => {};
  try {
    await new Promise((resolve) => setTimeout(resolve, 20));
    assert.equal(firstSubbed, 1);

    unsub2 = subscribeChannel(path, "local:chat:c1", {
      onMessage: () => {},
      onSubscribed: (info) => {
        secondInfo = info;
      },
    });
    const unsub3 = subscribeChannel(path, "local:chat:c1", {
      onMessage: () => {},
      onSubscribed: (info) => {
        canceledInfo = info;
      },
    });
    // Immediate unsubscribe before microtask must suppress onSubscribed.
    unsub3();
    assert.equal(secondInfo, undefined);
    await new Promise((resolve) => queueMicrotask(() => resolve(undefined)));
    assert.deepEqual(secondInfo, { wasRecovering: false, recovered: true });
    assert.equal(canceledInfo, undefined);
  } finally {
    unsub2();
    unsub1();
    disconnectRealtimePath(path);
    setRealtimeWebSocketFactory(null);
  }
});
