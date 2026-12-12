import assert from "node:assert/strict";
import test from "node:test";
import {
  nextTrayKeepAwakeMode,
  resolveKeepAwakeMode,
} from "../src/features/runtime/keepAwakeModel.ts";

test("resolveKeepAwakeMode preserves legacy v0.5.0 boolean settings and explicit modes", () => {
  assert.equal(resolveKeepAwakeMode(undefined), "remote_ac");
  assert.equal(resolveKeepAwakeMode({ enabled: true }), "remote_ac");
  assert.equal(resolveKeepAwakeMode({ enabled: false }), "off");
  assert.equal(
    resolveKeepAwakeMode({ enabled: true, mode: "active" }),
    "active",
  );
  assert.equal(
    resolveKeepAwakeMode({ enabled: true, mode: "always" }),
    "always",
  );
  assert.equal(resolveKeepAwakeMode({ enabled: false, mode: "off" }), "off");
});

test("nextTrayKeepAwakeMode visibly toggles active state on every click", () => {
  // Always -> restore smart default (remote_ac)
  assert.equal(
    nextTrayKeepAwakeMode({ enabled: true, mode: "always", active: true }),
    "remote_ac",
  );
  // Active via remote_ac (plugged in) -> pause standby (active tasks only)
  assert.equal(
    nextTrayKeepAwakeMode({
      enabled: true,
      mode: "remote_ac",
      active: true,
      reason: "remote_ac",
    }),
    "active",
  );
  // Inactive on battery -> pin awake always
  assert.equal(
    nextTrayKeepAwakeMode({
      enabled: true,
      mode: "remote_ac",
      active: false,
      reason: "on_battery",
    }),
    "always",
  );
  // Inactive in active-only mode -> pin awake always
  assert.equal(
    nextTrayKeepAwakeMode({ enabled: true, mode: "active", active: false }),
    "always",
  );
  // Active during a task in active-only mode -> turn off
  assert.equal(
    nextTrayKeepAwakeMode({ enabled: true, mode: "active", active: true }),
    "off",
  );
});
