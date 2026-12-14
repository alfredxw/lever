import assert from "node:assert/strict";
import { test } from "node:test";
import {
  activeCloudDevices,
  canShowCloudBillingPortal,
  canShowCloudUpgrade,
  cloudUsagePercent,
  cloudUsedBytes,
  deriveCloudVisualState,
  emailHandle,
  emailInitial,
  formatCloudBytes,
  type CloudDeviceView,
  type CloudStatus,
} from "../src/features/cloud/cloudStatusModel.ts";

function baseCloud(overrides: Partial<CloudStatus> = {}): CloudStatus {
  return {
    enabled: true,
    signedIn: true,
    controlPlaneUrl: "https://api.lever.wang",
    email: "alex@example.com",
    accountId: "acc_1",
    deviceId: "dev_1",
    registered: true,
    isRoot: true,
    endorsed: true,
    online: true,
    transport: "quic",
    ...overrides,
  };
}

test("emailHandle extracts clean local-part and falls back gracefully", () => {
  assert.equal(emailHandle("alex@example.com"), "alex");
  assert.equal(emailHandle("  alexander.chen@example.org  "), "alexander.chen");
  assert.equal(emailHandle("localname"), "localname");
  assert.equal(emailHandle("@domain.com"), "@domain.com");
  assert.equal(emailHandle(""), "");
  assert.equal(emailHandle(undefined), "");
});

test("emailInitial uppercases first character including CJK and falls back to L", () => {
  assert.equal(emailInitial("alex@example.com"), "A");
  assert.equal(emailInitial("张三@example.com"), "张");
  assert.equal(emailInitial(""), "L");
  assert.equal(emailInitial(undefined), "L");
});

test("deriveCloudVisualState distinguishes signed-out, pending, online, error, and offline", () => {
  assert.equal(deriveCloudVisualState(undefined), "signed-out");
  assert.equal(deriveCloudVisualState(baseCloud({ signedIn: false })), "signed-out");
  assert.equal(deriveCloudVisualState(baseCloud({ endorsed: false, online: false })), "pending");
  assert.equal(deriveCloudVisualState(baseCloud({ endorsed: true, online: true })), "online");
  assert.equal(
    deriveCloudVisualState(baseCloud({ endorsed: true, online: false, error: "handshake timeout" })),
    "error",
  );
  assert.equal(
    deriveCloudVisualState(baseCloud({ endorsed: true, online: false, error: "   " })),
    "offline",
  );
});

test("formatCloudBytes and usage helpers clamp and format cleanly", () => {
  assert.equal(formatCloudBytes(0), "0 B");
  assert.equal(formatCloudBytes(-10), "0 B");
  assert.equal(formatCloudBytes(512), "512 B");
  assert.equal(formatCloudBytes(1024 * 1024 * 1.5), "1.5 MB");
  assert.equal(formatCloudBytes(1024 ** 3 * 50), "50 GB");

  const ent = {
    monthlyRelayBytes: 1000,
    usedBytesIn: 300,
    usedBytesOut: 450,
  };
  assert.equal(cloudUsedBytes(ent), 750);
  assert.equal(cloudUsagePercent(ent), 75);
  assert.equal(
    cloudUsagePercent({ monthlyRelayBytes: 100, usedBytesIn: 200, usedBytesOut: 0 }),
    100,
  );
  assert.equal(
    cloudUsagePercent({ monthlyRelayBytes: 0, usedBytesIn: 200, usedBytesOut: 0 }),
    0,
  );
});

test("activeCloudDevices filters revoked devices and prioritizes current then online", () => {
  const devices: CloudDeviceView[] = [
    {
      id: "d1",
      name: "iPhone",
      platform: "ios",
      role: "controller",
      isRoot: false,
      online: false,
      verifiedEndorsed: true,
      current: false,
    },
    {
      id: "d2",
      name: "Revoked Box",
      platform: "linux",
      role: "workstation",
      isRoot: false,
      online: false,
      revokedAt: "2026-12-01T00:00:00Z",
      verifiedEndorsed: false,
      current: false,
    },
    {
      id: "d3",
      name: "Linux Lab",
      platform: "linux",
      role: "workstation",
      isRoot: false,
      online: true,
      verifiedEndorsed: true,
      current: false,
    },
    {
      id: "d4",
      name: "MacBook Pro",
      platform: "darwin",
      role: "workstation",
      isRoot: true,
      online: true,
      verifiedEndorsed: true,
      current: true,
    },
  ];
  const sorted = activeCloudDevices(devices);
  assert.deepEqual(
    sorted.map((d) => d.id),
    ["d4", "d3", "d1"],
  );
});

test("canShowCloudUpgrade and canShowCloudBillingPortal hide unconfigured billing actions", () => {
  assert.equal(canShowCloudUpgrade(undefined), false);
  assert.equal(canShowCloudUpgrade({ plan: "free" }), false);
  assert.equal(canShowCloudUpgrade({ plan: "free", checkoutEnabled: false }), false);
  assert.equal(canShowCloudUpgrade({ plan: "free", checkoutEnabled: true }), true);
  assert.equal(canShowCloudUpgrade({ plan: "pro", checkoutEnabled: true }), false);

  assert.equal(canShowCloudBillingPortal(undefined), false);
  assert.equal(canShowCloudBillingPortal({ plan: "free", portalEnabled: true }), false);
  assert.equal(canShowCloudBillingPortal({ plan: "pro" }), false);
  assert.equal(canShowCloudBillingPortal({ plan: "pro", portalEnabled: false }), false);
  assert.equal(canShowCloudBillingPortal({ plan: "pro", portalEnabled: true }), true);
  assert.equal(canShowCloudBillingPortal({ plan: "team", portalEnabled: true }), true);
});
