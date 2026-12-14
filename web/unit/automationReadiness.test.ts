import assert from "node:assert/strict";
import test from "node:test";
import type { AutomationEnvironment, MCPServer } from "../src/api/types.gen.ts";
import { buildAutomationReadiness } from "../src/features/settings/automationReadiness.ts";
import { enUS } from "../src/i18n/en-US.ts";
import { zhCN } from "../src/i18n/zh-CN.ts";

function makeServer(
  overrides: Partial<MCPServer> & { id: string },
): MCPServer {
  return {
    name: overrides.id,
    transport: "stdio",
    enabled: true,
    agentScope: "all",
    createdAt: "2026-12-14T00:00:00Z",
    updatedAt: "2026-12-14T00:00:00Z",
    ...overrides,
  };
}

test("buildAutomationReadiness splits Chrome and Computer Use readiness cleanly", () => {
  const servers: MCPServer[] = [
    makeServer({
      id: "chrome-devtools",
      command: "npx",
      args: ["-y", "chrome-devtools-mcp@latest", "--autoConnect"],
    }),
    makeServer({
      id: "cua-driver",
      command: "cua-driver",
      args: ["mcp"],
      probe: { ok: true, toolCount: 28, estimatedTokens: 4200, checkedAt: "" },
    }),
  ];
  const env: AutomationEnvironment = {
    os: "darwin",
    npxAvailable: true,
    macHostApp: "Electron",
    macHostAppIsDev: true,
    cuaDriverAvailable: true,
    chrome: { status: "macos_permission" },
    cuaPermissions: {
      status: "ok",
      accessibility: true,
      screenRecording: true,
      directCaptureStatus: "not_checked",
      daemonRunning: true,
      responsibleApp: "CuaDriver",
    },
  };

  const model = buildAutomationReadiness(servers, env);
  assert.ok(model.chrome);
  assert.ok(model.cua);

  // Chrome: macOS folder access pending -> remote debugging waiting -> MCP not connected
  assert.equal(model.chrome.tcc?.status, "pending");
  assert.equal(model.chrome.tcc?.targetLabel, "Electron");
  assert.equal(model.chrome.tcc?.targetIsDev, true);
  assert.equal(model.chrome.remoteDebugging.status, "waiting");
  assert.equal(model.chrome.mcpConnected, false);
  assert.equal(model.chrome.allReady, false);

  // Cua: driver + probe ok, 2/3 macOS permissions ok, optional existing-profile off
  assert.equal(model.cua.driverAvailable, true);
  assert.equal(model.cua.mcpConnected, true);
  assert.equal(model.cua.macApp, "CuaDriver");
  assert.equal(model.cua.macPermissions.length, 3);
  assert.equal(model.cua.macPermissionsReadyCount, 2);
  assert.equal(model.cua.macPermissionsAllOk, false);
  assert.equal(model.cua.existingProfileEnabled, false);
  assert.equal(model.cua.allReady, false);

  // Total required: Chrome (3) + Cua (1 driver + 3 perms = 4) = 7, ready = 3 (driver + acc + screen)
  assert.equal(model.totalCount, 7);
  assert.equal(model.readyCount, 3);
  assert.equal(model.requiredPendingCount, 4);
  assert.equal(model.chromeBlocked, true);
  assert.equal(model.cuaBlocked, true);
  assert.equal(model.allReady, false);
});

test("optional existing-profile toggle OFF does not block Computer Use readiness", () => {
  const servers: MCPServer[] = [
    makeServer({
      id: "chrome-devtools",
      command: "npx",
      args: ["-y", "chrome-devtools-mcp@latest", "--autoConnect"],
      probe: { ok: true, toolCount: 26, estimatedTokens: 14200, checkedAt: "" },
    }),
    makeServer({
      id: "cua-driver",
      command: "cua-driver",
      args: ["mcp"], // NO --grant existing-profile
      probe: { ok: true, toolCount: 28, estimatedTokens: 4200, checkedAt: "" },
    }),
  ];
  const env: AutomationEnvironment = {
    os: "darwin",
    npxAvailable: true,
    macHostApp: "Lever",
    macHostAppIsDev: false,
    cuaDriverAvailable: true,
    chrome: { status: "ready", port: 9222 },
    cuaPermissions: {
      status: "ok",
      accessibility: true,
      screenRecording: true,
      directCaptureStatus: "ready",
      daemonRunning: true,
      responsibleApp: "CuaDriver",
    },
  };

  const model = buildAutomationReadiness(servers, env);
  assert.equal(model.chrome?.allReady, true);
  assert.equal(model.cua?.existingProfileEnabled, false);
  assert.equal(model.cua?.allReady, true);
  assert.equal(model.requiredPendingCount, 0);
  assert.equal(model.allReady, true);
  assert.equal(model.chromeBlocked, false);
  assert.equal(model.cuaBlocked, false);
});

test("buildAutomationReadiness adapts cleanly for non-macOS hosts and unavailable direct capture", () => {
  const servers: MCPServer[] = [
    makeServer({
      id: "chrome-devtools",
      command: "npx",
      args: ["-y", "chrome-devtools-mcp@latest", "--autoConnect"],
    }),
    makeServer({
      id: "cua-driver",
      command: "cua-driver",
      args: ["mcp", "--grant", "existing-profile"],
      probe: { ok: true, toolCount: 28, estimatedTokens: 4200, checkedAt: "" },
    }),
  ];

  // Windows/Linux: omits macOS TCC & macOS Cua permissions
  const linuxModel = buildAutomationReadiness(servers, {
    os: "linux",
    npxAvailable: true,
    cuaDriverAvailable: true,
    chrome: { status: "remote_debugging_off" },
  });
  assert.equal(linuxModel.chrome?.tcc, null);
  assert.equal(linuxModel.chrome?.remoteDebugging.status, "pending");
  assert.equal(linuxModel.cua?.macPermissions.length, 0);
  assert.equal(linuxModel.cua?.existingProfileEnabled, true);
  assert.equal(linuxModel.cua?.allReady, true);
  assert.equal(linuxModel.chromeBlocked, true);
  assert.equal(linuxModel.cuaBlocked, false);

  // macOS where ScreenCaptureKit direct capture is unavailable omits direct capture sub-row
  const olderMac = buildAutomationReadiness(
    [
      makeServer({
        id: "cua-driver",
        command: "cua-driver",
        args: ["mcp"],
        probe: { ok: true, toolCount: 28, estimatedTokens: 4200, checkedAt: "" },
      }),
    ],
    {
      os: "darwin",
      npxAvailable: true,
      cuaDriverAvailable: true,
      cuaPermissions: {
        status: "ok",
        accessibility: true,
        screenRecording: true,
        directCaptureStatus: "unavailable",
        daemonRunning: true,
      },
    },
  );
  assert.equal(olderMac.cua?.macPermissions.length, 2);
  assert.equal(olderMac.cua?.allReady, true);
  assert.equal(olderMac.requiredPendingCount, 0);

  // macOS when Screen Recording is still off keeps direct capture in waiting even if status is not_checked
  const screenOff = buildAutomationReadiness(
    [
      makeServer({
        id: "cua-driver",
        command: "cua-driver",
        args: ["mcp"],
        probe: { ok: true, toolCount: 28, estimatedTokens: 4200, checkedAt: "" },
      }),
    ],
    {
      os: "darwin",
      npxAvailable: true,
      cuaDriverAvailable: true,
      cuaPermissions: {
        status: "ok",
        accessibility: true,
        screenRecording: false,
        directCaptureStatus: "not_checked",
        daemonRunning: true,
      },
    },
  );
  assert.equal(
    screenOff.cua?.macPermissions.find((item) => item.id === "cua_direct_capture")
      ?.status,
    "waiting",
  );
});

test("buildAutomationReadiness returns empty when no capabilities are enabled", () => {
  const model = buildAutomationReadiness([], {
    os: "darwin",
    npxAvailable: true,
    cuaDriverAvailable: true,
    chrome: { status: "macos_permission" },
  });
  assert.equal(model.chrome, null);
  assert.equal(model.cua, null);
  assert.equal(model.totalCount, 0);
  assert.equal(model.allReady, false);
});

test("automation.stepper.* and automation.readiness.* i18n keys have full zh-CN and en-US parity", () => {
  for (const prefix of ["automation.stepper.", "automation.readiness."]) {
    const zhKeys = Object.keys(zhCN)
      .filter((k) => k.startsWith(prefix))
      .sort();
    const enKeys = Object.keys(enUS)
      .filter((k) => k.startsWith(prefix))
      .sort();
    assert.ok(zhKeys.length >= 15, `expected >=15 keys for ${prefix}, got ${zhKeys.length}`);
    assert.deepEqual(zhKeys, enKeys);
  }
});
