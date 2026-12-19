import assert from "node:assert/strict";
import test from "node:test";
import {
  desktopSetup,
  type DesktopAccess,
} from "../src/features/remoteDesktop/setup.ts";
import type { DesktopStatus } from "../src/features/remoteDesktop/session.ts";

function check(
  status: Partial<DesktopStatus> = {},
  access: Partial<DesktopAccess> = {},
) {
  return desktopSetup(
    {
      mode: "control",
      system: true,
      audio: false,
      lockOnDisconnect: true,
      capture: true,
      input: true,
      locked: false,
      online: true,
      busy: false,
      os: "darwin",
      systemReady: false,
      ...status,
    },
    { admin: true, channel: true, paired: true, readOnly: false, ...access },
  );
}

test("a missing sign-in service only blocks locked access", () => {
  assert.deepEqual(check(), {
    desktop: "control",
    login: "missing",
    lockWarning: true,
  });
  assert.equal(check({ locked: true }).desktop, "locked");
  assert.equal(check({ system: false }).lockWarning, true);
  assert.equal(check({ systemReady: true }).lockWarning, false);
  assert.equal(check({ lockOnDisconnect: false }).lockWarning, false);
  assert.equal(check({ os: "windows" }).login, "missing");
});

test("sign-in is independent of recording and accessibility", () => {
  assert.deepEqual(check({ capture: false, input: false, systemReady: true }), {
    desktop: "capture",
    login: "detected",
    lockWarning: false,
  });
  assert.equal(check({ input: false }).desktop, "input");
  assert.equal(check({ mode: "view", input: false }).desktop, "view");
  assert.equal(check({ mode: "off" }).desktop, "off");
  assert.deepEqual(check({ systemReady: true }, { readOnly: true }), {
    desktop: "readOnly",
    login: "off",
    lockWarning: false,
  });
});

test("do not infer readiness without pairing, access or a live host", () => {
  assert.equal(check({}, { admin: false }).desktop, "admin");
  assert.equal(check({}, { paired: false }).desktop, "pair");
  assert.equal(check({}, { paired: undefined }).desktop, "unknown");
  assert.equal(check({ online: false }).desktop, "offline");
  assert.equal(check({ screens: 0 }).desktop, "display");
  assert.equal(check({}, { channel: false }).desktop, "channel");
  assert.deepEqual(check({ busy: true }), {
    desktop: "busy",
    login: "off",
    lockWarning: false,
  });
});
