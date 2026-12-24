import assert from "node:assert/strict";
import { test } from "node:test";
import {
  accountDisplayName,
  accountInitial,
  activeCloudDevices,
  buildReferralInstallPrompt,
  canShowCloudBillingPortal,
  canShowCloudMaxUpgrade,
  canShowCloudUpgrade,
  cloudUsagePercent,
  cloudUsedBytes,
  deriveCloudVisualState,
  emailHandle,
  emailInitial,
  formatCloudBytes,
  formatSessionLabel,
  getAccountAvatarColor,
  isPrivateRelayEmail,
  isReauthRequiredError,
  isRelayQuotaExceeded,
  isRelayUnmetered,
  isWebCloudPlatform,
  pendingCloudEndorsementDevices,
  splitSafetyCode,
  summarizePendingDeviceNames,
  type CloudDeviceView,
  type CloudStatus,
} from "../src/features/cloud/cloudStatusModel.ts";
import { deviceSafetyCode } from "../src/cloud/crypto.ts";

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

test("canShowCloudUpgrade, canShowCloudMaxUpgrade, and canShowCloudBillingPortal respect Free/Pro/Max and referral Pro", () => {
  assert.equal(canShowCloudUpgrade(undefined), false);
  assert.equal(canShowCloudUpgrade({ plan: "free" }), false);
  assert.equal(canShowCloudUpgrade({ plan: "free", checkoutEnabled: false }), false);
  assert.equal(canShowCloudUpgrade({ plan: "free", checkoutEnabled: true }), true);
  assert.equal(canShowCloudUpgrade({ plan: "pro", checkoutEnabled: true }), false);
  // Referral Pro users can still subscribe to paid Pro
  assert.equal(
    canShowCloudUpgrade({ plan: "pro", planSource: "referral", checkoutEnabled: true }),
    true,
  );

  assert.equal(canShowCloudMaxUpgrade(undefined), false);
  assert.equal(canShowCloudMaxUpgrade({ plan: "free", maxCheckoutEnabled: true }), true);
  assert.equal(canShowCloudMaxUpgrade({ plan: "pro", maxCheckoutEnabled: true }), true);
  assert.equal(canShowCloudMaxUpgrade({ plan: "max", maxCheckoutEnabled: true }), false);
  assert.equal(canShowCloudMaxUpgrade({ plan: "pro", maxCheckoutEnabled: false }), false);

  assert.equal(canShowCloudBillingPortal(undefined), false);
  assert.equal(canShowCloudBillingPortal({ plan: "free", portalEnabled: true }), false);
  assert.equal(canShowCloudBillingPortal({ plan: "pro" }), false);
  assert.equal(canShowCloudBillingPortal({ plan: "pro", portalEnabled: false }), false);
  assert.equal(canShowCloudBillingPortal({ plan: "pro", portalEnabled: true }), true);
  assert.equal(canShowCloudBillingPortal({ plan: "max", portalEnabled: true }), true);
  assert.equal(
    canShowCloudBillingPortal({ plan: "pro", planSource: "referral", portalEnabled: true }),
    false,
  );
});

test("isRelayUnmetered, isRelayQuotaExceeded, and buildReferralInstallPrompt behave as expected", () => {
  assert.equal(isRelayUnmetered(undefined), false);
  assert.equal(isRelayUnmetered({ plan: "free", monthlyRelayBytes: 10 * 1024 ** 3 }), false);
  assert.equal(isRelayUnmetered({ plan: "pro", monthlyRelayBytes: 0, relayUnmetered: true }), true);
  assert.equal(isRelayUnmetered({ plan: "max", monthlyRelayBytes: 0 }), true);

  assert.equal(
    isRelayQuotaExceeded({
      plan: "free",
      monthlyRelayBytes: 1000,
      usedBytesIn: 600,
      usedBytesOut: 400,
    }),
    true,
  );
  assert.equal(
    isRelayQuotaExceeded({
      plan: "pro",
      monthlyRelayBytes: 0,
      relayUnmetered: true,
      usedBytesIn: 999999,
      usedBytesOut: 0,
    }),
    false,
  );

  const zhPrompt = buildReferralInstallPrompt("AB12CD34", "https://lever.wang/?ref=AB12CD34", "zh-CN", 14);
  assert.match(zhPrompt, /AB12CD34/);
  assert.match(zhPrompt, /14/);
  const enPrompt = buildReferralInstallPrompt("AB12CD34", "https://lever.wang/?ref=AB12CD34", "en-US", 14);
  assert.match(enPrompt, /AB12CD34/);
  assert.match(enPrompt, /14 days/);
});

test("accountDisplayName & accountInitial respect custom name, skip private relay emails, and fall back cleanly", () => {
  const appleRelay = ["a8f2k9", "privaterelay.appleid.com"].join("@");
  const githubRelay = ["12345+octocat", "users.noreply.github.com"].join("@");
  assert.equal(accountDisplayName("  Alex Chen ", "alex@example.com"), "Alex Chen");
  assert.equal(accountDisplayName("", "alex@example.com"), "alex");
  assert.equal(accountDisplayName("", appleRelay, "Lever 用户"), "Lever 用户");
  assert.equal(accountDisplayName("", githubRelay, "Lever User"), "Lever User");
  assert.equal(accountDisplayName("林深", appleRelay), "林深");
  assert.equal(isPrivateRelayEmail(appleRelay), true);
  assert.equal(isPrivateRelayEmail(githubRelay), true);
  assert.equal(isPrivateRelayEmail("alex@example.com"), false);
  assert.equal(accountInitial("林深", appleRelay), "林");
  assert.equal(accountInitial("", appleRelay), "L");
  assert.equal(accountInitial("", "alex@example.com"), "A");
});

test("formatSessionLabel produces readable device and user-agent labels", () => {
  assert.equal(
    formatSessionLabel({
      deviceName: "MacBook Pro",
      devicePlatform: "darwin",
      userAgent: "Go-http-client/2.0",
    }),
    "MacBook Pro · macOS",
  );
  assert.equal(
    formatSessionLabel({
      userAgent: "Lever-Desktop/1 (darwin)",
    }),
    "Lever Desktop (macOS)",
  );
  assert.equal(
    formatSessionLabel({
      userAgent:
        "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 Chrome/131.0.0.0 Safari/537.36",
    }),
    "Chrome · macOS",
  );
});

test("deviceSafetyCode matches cross-language Go/Swift SHA-256 test vector", async () => {
  const pub = new Uint8Array(32);
  for (let i = 0; i < 32; i++) pub[i] = i;
  const pubB64 = Buffer.from(pub).toString("base64");
  assert.equal(await deviceSafetyCode("dev-vector-1", pub), "B114 · 35E0");
  assert.equal(await deviceSafetyCode("dev-vector-1", pubB64), "B114 · 35E0");
  assert.equal(await deviceSafetyCode("", pub), "");
  assert.equal(await deviceSafetyCode("dev-vector-1", pub.subarray(0, 16)), "");
  assert.deepEqual(splitSafetyCode("B114 · 35E0"), ["B114", "35E0"]);
  assert.equal(splitSafetyCode("bad"), null);
});

test("pendingCloudEndorsementDevices enforces endorsed host invariant and sorts newest first", () => {
  const devices: CloudDeviceView[] = [
    {
      id: "self",
      name: "MacBook Pro",
      platform: "darwin",
      role: "workstation",
      isRoot: true,
      online: true,
      verifiedEndorsed: true,
      current: true,
    },
    {
      id: "old-pending",
      name: "Chrome · macOS",
      platform: "web",
      role: "controller",
      createdAt: "2026-12-18T10:20:00Z",
      isRoot: false,
      online: false,
      verifiedEndorsed: false,
      current: false,
    },
    {
      id: "new-pending",
      name: "iPhone 16 Pro",
      platform: "ios",
      role: "controller",
      createdAt: "2026-12-18T10:24:00Z",
      isRoot: false,
      online: false,
      verifiedEndorsed: false,
      current: false,
    },
    {
      id: "revoked-pending",
      name: "Revoked Safari",
      platform: "web_ephemeral",
      role: "controller",
      revokedAt: "2026-12-18T10:25:00Z",
      isRoot: false,
      online: false,
      verifiedEndorsed: false,
      current: false,
    },
  ];

  // Unendorsed or signed-out clients must never receive endorsement prompts.
  assert.deepEqual(
    pendingCloudEndorsementDevices(baseCloud({ signedIn: false, devices })),
    [],
  );
  assert.deepEqual(
    pendingCloudEndorsementDevices(baseCloud({ endorsed: false, devices })),
    [],
  );

  const pending = pendingCloudEndorsementDevices(baseCloud({ devices }));
  assert.deepEqual(
    pending.map((d) => d.id),
    ["new-pending", "old-pending"],
  );
  assert.equal(isWebCloudPlatform("web"), true);
  assert.equal(isWebCloudPlatform("web_ephemeral"), true);
  assert.equal(isWebCloudPlatform("ios"), false);
  assert.equal(summarizePendingDeviceNames(pending, "、"), "iPhone 16 Pro、Chrome");
});

test("isReauthRequiredError detects both structured code and proxied message", () => {
  assert.equal(isReauthRequiredError({ code: "reauth_required" }), true);
  assert.equal(
    isReauthRequiredError(
      new Error("lever-cloud (403): recent sign-in verification is required"),
    ),
    true,
  );
  assert.equal(isReauthRequiredError(new Error("network timeout")), false);
  assert.equal(getAccountAvatarColor("gradient-prism").id, "gradient-prism");
  assert.equal(getAccountAvatarColor("unknown").id, "default");
});
