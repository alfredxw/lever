import assert from "node:assert/strict";
import test from "node:test";
import { inputSession, type NativeEvent } from "../src/main/desktop/input.ts";

const bounds = { x: -1920, y: 80, width: 1920, height: 1080 };
test("only a local lock request emits a complete system shortcut or a Windows lock command", () => {
  for (const mac of [true, false]) {
    const events: NativeEvent[] = [];
    const input = inputSession(mac, bounds, (event) => events.push(event));
    input.handle({ type: "lock" });
    assert.deepEqual(events, []);
    input.lock();
    input.reset();
    if (!mac) {
      assert.deepEqual(events, [{ kind: "lock" }]);
      continue;
    }
    assert.deepEqual(events.map((e) => e.code), [59, 55, 12, 12, 55, 59]);
    assert.deepEqual(events.map((e) => e.down), [true, true, true, false, false, false]);
    assert.equal(events[2].flags, (1 << 18) | (1 << 20));
    assert.equal(events[5].flags, 0);
  }
});
test("remote input maps negative-origin displays and releases held buttons and keys exactly once", () => {
  const events: NativeEvent[] = [];
  const input = inputSession(true, bounds, (e) => events.push(e));
  input.handle({ type: "move", x: 0, y: 1 });
  input.handle({ type: "key", code: "MetaLeft", down: true });
  input.handle({ type: "key", code: "KeyC", down: true });
  input.handle({ type: "button", x: 1, y: 0, button: 0, down: true });
  input.handle({ type: "move", x: 1, y: 1 });
  input.reset();
  input.reset();
  input.handle({ type: "key", code: "KeyC", down: false });
  assert.deepEqual(events[0], {
    kind: "move",
    code: -1,
    x: -1920,
    y: 1159,
    flags: 0,
  });
  assert.deepEqual(events.slice(1, 3), [
    { kind: "key", code: 55, down: true, flags: 1 << 20 },
    { kind: "key", code: 8, down: true, flags: 1 << 20 },
  ]);
  assert.deepEqual(events[4], {
    kind: "move",
    x: -1,
    y: 1159,
    code: 0,
    flags: 1 << 20,
  });
  assert.deepEqual(events.slice(5), [
    {
      kind: "button",
      x: -1,
      y: 1159,
      code: 0,
      down: false,
      clicks: 1,
      flags: 1 << 20,
    },
    { kind: "key", code: 8, down: false, flags: 1 << 20 },
    { kind: "key", code: 55, down: false, flags: 0 },
  ]);
});
test("rejects invalid native events and maps Windows virtual keys independently of the client", () => {
  const events: NativeEvent[] = [];
  const input = inputSession(false, bounds, (e) => events.push(e));
  for (const invalid of [
    null,
    [],
    {},
    { type: "text", text: "bad\0text" },
    { type: "text", text: "n".repeat(4097) },
    { type: "key", code: "Unknown", down: true },
    { type: "key", code: "KeyA", down: 1 },
    { type: "wheel", dx: NaN, dy: 10 },
    { type: "move", x: -0.1, y: 0.5 },
    { type: "button", button: 9, x: 0.2, y: 0.5, down: true },
    { type: "key", code: "KeyA", down: false },
  ])
    input.handle(invalid);
  assert.equal(events.length, 0);
  input.handle({ type: "text", text: "汉字 👋" });
  input.handle({ type: "key", code: "ControlLeft", down: true });
  input.handle({ type: "key", code: "KeyV", down: true });
  input.handle({ type: "wheel", dx: 1000000, dy: -30000 });
  assert.deepEqual(events[0], { kind: "text", text: "汉字 👋" });
  assert.equal(events[1].code, 162);
  assert.equal(events[2].code, 86);
  assert.deepEqual(events[3], {
    kind: "wheel",
    flags: 1 << 18,
    x: 1200,
    y: -1200,
  });
});
