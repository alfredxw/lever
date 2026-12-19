import assert from "node:assert/strict";
import test from "node:test";
import { setImmediate as flush } from "node:timers/promises";
import { virtualDisplay, virtualSize } from "../src/main/desktop/virtual.ts";

test("the private display follows the viewport with a fixed host-side pixel budget", () => {
  for (const [w, h] of [
    [390, 714],
    [412, 918],
    [1024, 1366],
    [2208, 900],
    [1024, 1024],
  ]) {
    const { width, height } = virtualSize(w, h)!;
    assert.ok(Math.abs((width * h) / (height * w) - 1) < 0.002);
    assert.deepEqual(virtualSize(h, w), { width: height, height: width });
    assert.equal((width % 2) + (height % 2), 0);
    assert.ok(width * height <= 1_200_000);
  }
  assert.deepEqual(virtualSize(1, 32000), { width: 540, height: 1600 });
  for (const value of [Number.NaN, -1, 0, Infinity, 1e8, "390", {}])
    assert.equal(virtualSize(value as number, 820), undefined);
});

function fixture() {
  const physical = { id: 1, bounds: { x: 0, y: 0, width: 1920, height: 1080 } };
  const extra = { id: 81, bounds: { x: -720, y: 0, width: 720, height: 1440 } };
  const monitors = [physical, extra];
  const sources = [
    { display_id: "1", id: "screen:1" },
    { display_id: "81", id: "screen:81" },
  ];
  const state = { mirrored: false, covered: false, released: [] as number[], created: 0 };
  const driver = {
    available: true,
    create(w: number, h: number) {
      assert.deepEqual([w, h], [extra.bounds.width, extra.bounds.height]);
      state.created++;
      return 81;
    },
    independent(id: number) {
      return id === 81 && !state.mirrored;
    },
    release(id: number) {
      state.released.push(id);
      state.covered = false;
    },
    covered: () => state.covered,
    setPrivacy(id: number, message?: string) {
      assert.equal(id, 81);
      state.covered = !!message;
      return true;
    },
    moveFocused: (id: number) => id === 81,
  };
  return { state, driver, monitors, sources };
}

test("only confirmed privacy creates a movable target and turning it off releases it immediately", async () => {
  const { state, driver, monitors, sources } = fixture();
  const display = virtualDisplay(driver, () => monitors, async () => sources);
  assert.equal(display.moveFocused(), false);
  assert.equal(display.activate("stop"), undefined);
  assert.equal(state.created, 0);
  assert.equal(await display.open(400, 800), "screen:81");
  assert.equal(display.activeId, undefined);
  assert.equal(display.moveFocused(), false);
  assert.equal(display.activate("stop")?.id, 81);
  assert.equal(display.moveFocused(), true);
  assert.equal(await display.open(800, 400), undefined);
  display.cancel();
  assert.equal(state.created, 1);
  assert.equal(display.activeId, 81);
  assert.equal(display.valid(), true);
  assert.equal(display.restore(), true);
  assert.deepEqual(state.released, [81]);
  assert.equal(state.covered, false);
  assert.equal(display.activeId, undefined);
  assert.equal(display.moveFocused(), false);

  // A second request in the same session uses the new viewport.
  Object.assign(monitors[1].bounds, { width: 1440, height: 720 });
  assert.equal(await display.open(800, 400), "screen:81");
  assert.equal(display.activate("stop")?.bounds.width, 1440);
  assert.equal(state.created, 2);
  state.covered = false;
  assert.equal(display.valid(), false);
  assert.equal(display.moveFocused(), false);
  assert.equal(display.restore(), false, "a local Stop must win a concurrent return request");
  assert.equal(display.activeId, 81, "the host must end the lease before removing the display");
  display.close();
  display.close();
  assert.deepEqual(state.released, [81, 81]);
  assert.equal(await display.open(400, 800), undefined);
  assert.equal(display.activate("stop"), undefined);
});

test("an unconfirmed cover releases the provisional display without granting control", async () => {
  const { state, driver, monitors, sources } = fixture();
  driver.covered = () => false;
  const display = virtualDisplay(driver, () => monitors, async () => sources);
  assert.equal(await display.open(400, 800), "screen:81");
  assert.equal(display.activate("stop"), undefined);
  assert.equal(display.activeId, undefined);
  assert.equal(display.moveFocused(), false);
  display.cancel();
  assert.equal(state.covered, false);
  assert.deepEqual(state.released, [81]);
});

test("never substitute the primary screen or accept a mirrored or removed monitor", async (t) => {
  t.mock.timers.enable({ apis: ["setTimeout", "Date"] });
  const { state, driver, monitors, sources } = fixture();
  const display = virtualDisplay(
    driver,
    () => monitors,
    async () => sources.slice(0, 1),
  );
  const opening = display.open(400, 800);
  await flush();
  t.mock.timers.tick(4100);
  assert.equal(await opening, undefined);
  display.cancel();
  assert.deepEqual(state.released, [81]);
  const current = virtualDisplay(
    driver,
    () => monitors,
    async () => sources,
  );
  await current.open(400, 800);
  state.mirrored = true;
  assert.equal(current.activate("stop"), undefined);
  assert.equal(current.activeId, undefined);
  state.mirrored = false;
  await current.open(400, 800);
  assert.equal(current.activate("stop")?.id, 81);
  monitors[1].bounds.x += 1;
  assert.equal(current.valid(), false);
  monitors.pop();
  assert.equal(current.activeId, 81, "the removal event must still identify the active display");
  assert.equal(current.valid(), false);
  assert.equal(current.moveFocused(), false);
  current.close();
  assert.deepEqual(state.released, [81, 81, 81]);
});

test("closing during source discovery cannot revive a stale display", async () => {
  const { state, driver, monitors, sources } = fixture();
  let resolveSources!: (value: typeof sources) => void;
  const late = new Promise<typeof sources>((resolve) => {
    resolveSources = resolve;
  });
  const display = virtualDisplay(
    driver,
    () => monitors,
    () => late,
  );
  const opening = display.open(400, 800);
  display.close();
  resolveSources(sources);
  assert.equal(await opening, undefined);
  assert.equal(display.activate("stop"), undefined);
  assert.deepEqual(state.released, [81]);
});

test("a late source cannot win after cancellation and reuse of the same native ID", async () => {
  const { state, driver, monitors, sources } = fixture();
  let resolve!: (value: typeof sources) => void;
  const stale = new Promise<typeof sources>((done) => { resolve = done; });
  const display = virtualDisplay(driver, () => monitors, () =>
    state.created === 1 ? stale : Promise.resolve(sources));
  const opening = display.open(400, 800);
  display.cancel();
  assert.equal(await display.open(400, 800), "screen:81");
  resolve(sources);
  assert.equal(await opening, undefined);
  assert.equal(display.activate("stop")?.id, 81);
  display.close();
  assert.deepEqual(state.released, [81, 81]);
});
