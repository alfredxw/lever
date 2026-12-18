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
