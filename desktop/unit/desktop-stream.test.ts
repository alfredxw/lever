import assert from "node:assert/strict";
import { EventEmitter, once } from "node:events";
import test from "node:test";
import type { WebContents } from "electron";
import { WebSocketServer, type WebSocket } from "ws";
import { desktopStream } from "../src/main/desktop/stream.ts";

test(
  "desktop media is bound to one sharing window and a single active attachment",
  { timeout: 5000 },
  async (t) => {
    const local = new WebSocketServer({ host: "127.0.0.1", port: 0 });
    const ipc = new EventEmitter();
    const renderer = new EventEmitter();
    const stream = desktopStream({
      ipc,
      send: (name: string, ...args: unknown[]) => renderer.emit(name, ...args),
      isDestroyed: () => false,
    } as unknown as WebContents);
    t.after(() => {
      stream.close();
      for (const socket of local.clients) socket.terminate();
      local.close();
    });
    await once(local, "listening");
    const address = local.address();
    assert.ok(address && typeof address === "object");
    const url = new URL("ws://127.0.0.1:" + address.port + "/api/remote-desktop/shell");

    async function connect(key: string): Promise<WebSocket> {
      const accepted = once(local, "connection");
      stream.open(key, url, { Authorization: "Bearer local-fixture" });
    const ready = once(renderer, "desktop:stream");
      const [socket, request] = await accepted;
      assert.equal(request.url, url.pathname);
      assert.equal(request.headers["x-lever-desktop-stream"], key);
      assert.equal(request.headers.authorization, "Bearer local-fixture");
      assert.deepEqual(await ready, [key, undefined]);
      return socket;
    }
    const first = await connect("first");
    const firstClose = once(first, "close");
  const released = once(renderer, "desktop:stream");
  const replacing = connect("second");
  assert.deepEqual(await released, ["first", null]);
  const second = await replacing;
    await firstClose;

    const control = once(renderer, "desktop:stream");
    second.send('{"type":"frame","serial":1}');
    assert.deepEqual(await control, ["second", '{"type":"frame","serial":1}']);
    const response = once(second, "message");
    ipc.emit("desktop:stream", {}, "first", new Uint8Array([12]));
    ipc.emit("desktop:stream", {}, "second", new Uint8Array([0, 0, 0, 1, 255, 216]));
    const [payload, binary] = await response;
    assert.equal(binary, true);
    assert.deepEqual([...payload], [0, 0, 0, 1, 255, 216]);

    const update = once(renderer, "desktop:ice");
    stream.ice([{ urls: "stun:127.0.0.1:3478" }]);
    assert.deepEqual(await update, [[{ urls: "stun:127.0.0.1:3478" }]]);
    const disconnected = once(renderer, "desktop:stream");
    second.close();
    assert.deepEqual(await disconnected, ["second", null]);
  },
);
