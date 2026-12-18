import assert from "node:assert/strict";
import test from "node:test";
import {
  AGENT_BROWSER_MCP_ID,
  AGENT_BROWSER_MCP_INPUT,
  BROWSER_CAPABILITY_MCP_IDS,
  CHROME_DEVTOOLS_MCP_ID,
  CHROME_DEVTOOLS_MCP_INPUT,
  PLAYWRIGHT_EXTENSION_DOCS_URL,
  PLAYWRIGHT_EXTENSION_STORE_URL,
  PLAYWRIGHT_EXTENSION_TOKEN_ENV,
  PLAYWRIGHT_MCP_ID,
  PLAYWRIGHT_MCP_INPUT,
  RECOMMENDED_MCP_PRESETS,
  CUA_DRIVER_INSTALL_CMD_UNIX,
  CUA_DRIVER_INSTALL_CMD_WINDOWS,
  CUA_DRIVER_MCP_ID,
  CUA_DRIVER_MCP_INPUT,
  buildCuaDriverServerInput,
  buildPlaywrightServerInput,
  cuaExistingProfileEnabled,
  cuaInstallDestinationSummary,
  cuaManualInstallCommand,
  effectiveMcpServerStats,
  formatArgsLine,
  formatCommandLine,
  hasPlaywrightExtensionToken,
  isBrowserCapabilityMcpId,
  isRemoteMcpTransport,
  isSystemCapabilityMcpId,
  looksLikeSecretKey,
  MCP_HUB_SERVER_ID,
  mcpEndpointSummary,
  mcpTransportBadge,
  normalizePlaywrightExtensionToken,
  parseCommandLine,
  parseKeyValueLines,
  parseMcpServersJson,
  planAgentMcpFootprint,
  playwrightConnectionModeOf,
  sanitizeMcpId,
  splitArgsLine,
  suggestUniqueMcpId,
} from "../src/features/plugins/mcpPresets.ts";

test("parseMcpServersJson parses stdio and http entries and separates secret keys", () => {
  const res = parseMcpServersJson(
    JSON.stringify({
      mcpServers: {
        "Chrome DevTools": {
          command: "npx",
          args: ["-y", "chrome-devtools-mcp@latest", "--autoConnect"],
          env: {
            LOG_LEVEL: "info",
            API_TOKEN: "tok-123",
          },
        },
        github: {
          url: "https://api.githubcopilot.com/mcp/",
          headers: {
            "X-MCP-Readonly": "true",
            Authorization: "Bearer ghp_xxx",
          },
        },
      },
    }),
  );
  assert.ok(res.entries);
  assert.equal(res.entries.length, 2);
  const [chrome, github] = res.entries;
  assert.equal(chrome.input.id, "chrome-devtools");
  assert.equal(chrome.input.transport, "stdio");
  assert.deepEqual(chrome.input.env, { LOG_LEVEL: "info" });
  assert.deepEqual(chrome.input.secretEnv, { API_TOKEN: "tok-123" });
  assert.deepEqual(chrome.secretKeys, ["API_TOKEN"]);

  assert.equal(github.input.id, "github");
  assert.equal(github.input.transport, "http");
  assert.deepEqual(github.input.headers, { "X-MCP-Readonly": "true" });
  assert.deepEqual(github.input.secretHeaders, {
    Authorization: "Bearer ghp_xxx",
  });
  assert.deepEqual(github.secretKeys, ["Authorization"]);
});

test("parseMcpServersJson supports Codex mcp_servers key and rejects reserved lever ID", () => {
  const ok = parseMcpServersJson(
    JSON.stringify({
      mcp_servers: {
        cua: {
          url: "http://127.0.0.1:9000/mcp",
          http_headers: { "X-API-Key": "k" },
        },
      },
    }),
  );
  assert.ok(ok.entries);
  assert.equal(ok.entries[0].input.id, "cua");
  assert.deepEqual(ok.entries[0].secretKeys, ["X-API-Key"]);

  const reserved = parseMcpServersJson(
    JSON.stringify({ mcpServers: { Lever: { command: "echo" } } }),
  );
  assert.equal(reserved.error, "reserved_id");
});

test("looksLikeSecretKey, sanitizeMcpId, and args line helpers handle edge cases", () => {
  assert.equal(looksLikeSecretKey("DATABASE_URI"), true);
  assert.equal(looksLikeSecretKey("Authorization"), true);
  assert.equal(looksLikeSecretKey("PGAPPNAME"), false);
  assert.equal(sanitizeMcpId("  --My Server! 2 "), "my-server-2");

  const args = ["-y", "pkg", "--dir", "/path with spaces/dir", 'a"b'];
  assert.deepEqual(splitArgsLine(formatArgsLine(args)), args);
});

test("system capability helpers identify guided MCP IDs and summarize endpoints", () => {
  assert.deepEqual(
    [...BROWSER_CAPABILITY_MCP_IDS],
    [CHROME_DEVTOOLS_MCP_ID, PLAYWRIGHT_MCP_ID, AGENT_BROWSER_MCP_ID],
  );
  assert.equal(isBrowserCapabilityMcpId(CHROME_DEVTOOLS_MCP_ID), true);
  assert.equal(isBrowserCapabilityMcpId(PLAYWRIGHT_MCP_ID), true);
  assert.equal(isBrowserCapabilityMcpId(AGENT_BROWSER_MCP_ID), true);
  assert.equal(isBrowserCapabilityMcpId(CUA_DRIVER_MCP_ID), false);
  assert.equal(isSystemCapabilityMcpId(CHROME_DEVTOOLS_MCP_ID), true);
  assert.equal(isSystemCapabilityMcpId(PLAYWRIGHT_MCP_ID), true);
  assert.equal(isSystemCapabilityMcpId(AGENT_BROWSER_MCP_ID), true);
  assert.equal(isSystemCapabilityMcpId(CUA_DRIVER_MCP_ID), true);
  assert.equal(isSystemCapabilityMcpId("figma"), false);
  assert.equal(
    mcpEndpointSummary({
      transport: "stdio",
      command: "npx",
      args: ["-y", "pkg"],
    }),
    "npx -y pkg",
  );
  assert.equal(
    mcpEndpointSummary({
      transport: "http",
      url: "https://mcp.example.com/mcp",
    }),
    "https://mcp.example.com/mcp",
  );

  const parsed = parseMcpServersJson(
    JSON.stringify({
      mcpServers: {
        figma: {
          description: "Read design\nfiles",
          url: "https://mcp.figma.com/mcp",
        },
      },
    }),
  );
  assert.ok(parsed.entries);
  assert.equal(parsed.entries[0].input.description, "Read design files");
});

test("cua install helpers return isolated OS-specific commands and destinations", () => {
  assert.equal(cuaManualInstallCommand("darwin"), CUA_DRIVER_INSTALL_CMD_UNIX);
  assert.equal(cuaManualInstallCommand("linux"), CUA_DRIVER_INSTALL_CMD_UNIX);
  assert.equal(
    cuaManualInstallCommand("windows"),
    CUA_DRIVER_INSTALL_CMD_WINDOWS,
  );
  assert.match(CUA_DRIVER_INSTALL_CMD_UNIX, /CUA_DRIVER_NO_CONNECT=1/);
  assert.match(CUA_DRIVER_INSTALL_CMD_UNIX, /CUA_DRIVER_NO_TEST=1/);
  assert.match(CUA_DRIVER_INSTALL_CMD_WINDOWS, /CUA_DRIVER_NO_CONNECT='1'/);
  assert.match(CUA_DRIVER_INSTALL_CMD_WINDOWS, /CUA_DRIVER_NO_TEST='1'/);
  assert.match(cuaInstallDestinationSummary("darwin"), /CuaDriver\.app/);
  assert.match(cuaInstallDestinationSummary("linux"), /\.cua-driver/);
  assert.match(cuaInstallDestinationSummary("windows"), /LOCALAPPDATA/);
  assert.equal(CHROME_DEVTOOLS_MCP_INPUT.agentScope, "all");
  assert.equal(PLAYWRIGHT_MCP_INPUT.id, PLAYWRIGHT_MCP_ID);
  assert.equal(PLAYWRIGHT_MCP_INPUT.agentScope, "all");
  assert.equal(AGENT_BROWSER_MCP_INPUT.id, AGENT_BROWSER_MCP_ID);
  assert.equal(AGENT_BROWSER_MCP_INPUT.agentScope, "all");
  assert.equal(CUA_DRIVER_MCP_INPUT.agentScope, "all");
  assert.equal(RECOMMENDED_MCP_PRESETS.length, 0);
});

test("parseMcpServersJson handles single bare server objects, command lines, unique IDs, and KEY=VALUE paste", () => {
  const bareHttp = parseMcpServersJson(
    JSON.stringify({
      url: "https://mcp.notion.com/mcp",
      headers: { Authorization: "Bearer ntn_123" },
    }),
  );
  assert.ok(bareHttp.entries);
  assert.equal(bareHttp.entries.length, 1);
  assert.equal(bareHttp.entries[0].input.id, "notion");
  assert.deepEqual(bareHttp.entries[0].secretKeys, ["Authorization"]);

  const bareStdio = parseMcpServersJson(
    JSON.stringify({
      command: "npx",
      args: ["-y", "@modelcontextprotocol/server-github"],
      env: { GITHUB_TOKEN: "ghp_1" },
    }),
  );
  assert.ok(bareStdio.entries);
  assert.equal(bareStdio.entries[0].input.id, "github");

  const cmdLine = formatCommandLine("/Applications/My Tool/bin", [
    "-y",
    "--dir",
    "/tmp/a b",
  ]);
  assert.deepEqual(parseCommandLine(cmdLine), {
    command: "/Applications/My Tool/bin",
    args: ["-y", "--dir", "/tmp/a b"],
  });

  const existing = new Set(["mcp-server", "mcp-server-2"]);
  assert.equal(suggestUniqueMcpId("内部文档库", existing), "mcp-server-3");
  assert.equal(suggestUniqueMcpId("lever", existing), "mcp-server-3");

  assert.deepEqual(
    parseKeyValueLines(
      "# comment\nexport API_TOKEN=\"tok_1\"\nLOG_LEVEL=info",
      "stdio",
    ),
    [
      { key: "API_TOKEN", value: "tok_1", secret: true },
      { key: "LOG_LEVEL", value: "info", secret: false },
    ],
  );
  assert.deepEqual(
    parseKeyValueLines("Authorization: Bearer abc\nX-Env: prod", "http"),
    [
      { key: "Authorization", value: "Bearer abc", secret: true },
      { key: "X-Env", value: "prod", secret: false },
    ],
  );
});

test("Playwright connection helpers toggle --extension and manage secret token safely", () => {
  assert.match(PLAYWRIGHT_EXTENSION_STORE_URL, /^https:\/\/chromewebstore\.google\.com\//);
  assert.match(PLAYWRIGHT_EXTENSION_DOCS_URL, /^https:\/\/github\.com\/microsoft\/playwright\//);
  assert.equal(looksLikeSecretKey(PLAYWRIGHT_EXTENSION_TOKEN_ENV), true);

  assert.equal(playwrightConnectionModeOf(undefined), "standalone");
  assert.equal(
    playwrightConnectionModeOf({ args: ["-y", "@playwright/mcp@latest"] }),
    "standalone",
  );
  assert.equal(
    playwrightConnectionModeOf({
      args: ["-y", "@playwright/mcp@latest", "--extension"],
    }),
    "extension",
  );
  assert.equal(
    playwrightConnectionModeOf({
      args: ["-y", "@playwright/mcp@latest"],
      env: { PLAYWRIGHT_MCP_EXTENSION: "1" },
    }),
    "extension",
  );

  assert.equal(hasPlaywrightExtensionToken(undefined), false);
  assert.equal(
    hasPlaywrightExtensionToken({
      secretEnvKeys: [PLAYWRIGHT_EXTENSION_TOKEN_ENV],
    }),
    true,
  );
  assert.equal(
    hasPlaywrightExtensionToken({
      env: { [PLAYWRIGHT_EXTENSION_TOKEN_ENV]: "tok-legacy" },
    }),
    true,
  );

  const freshExt = buildPlaywrightServerInput(undefined, "extension", {
    description: "Playwright",
    extensionToken: "  pw-secret-token  ",
  });
  assert.equal(freshExt.id, PLAYWRIGHT_MCP_ID);
  assert.equal(freshExt.agentScope, "all");
  assert.deepEqual(freshExt.args, ["-y", "@playwright/mcp@latest", "--extension"]);
  assert.deepEqual(freshExt.secretEnv, {
    [PLAYWRIGHT_EXTENSION_TOKEN_ENV]: "pw-secret-token",
  });
  assert.equal(freshExt.clearSecrets, undefined);

  const existing = {
    id: PLAYWRIGHT_MCP_ID,
    name: "Playwright",
    description: "Custom desc",
    transport: "stdio" as const,
    enabled: true,
    agentScope: "selected" as const,
    command: "npx",
    args: ["-y", "@playwright/mcp@latest", "--extension", "--headless"],
    env: {
      PLAYWRIGHT_MCP_EXTENSION: "1",
      PLAYWRIGHT_MCP_CAPS: "vision",
      [PLAYWRIGHT_EXTENSION_TOKEN_ENV]: "legacy-plain",
    },
    secretEnvKeys: [PLAYWRIGHT_EXTENSION_TOKEN_ENV],
    createdAt: "2026-12-10T00:00:00Z",
    updatedAt: "2026-12-10T00:00:00Z",
  };

  // Switching to standalone removes --extension & env flag, preserves custom args/scope and omits secret mutations.
  const toStandalone = buildPlaywrightServerInput(existing, "standalone");
  assert.equal(toStandalone.agentScope, "selected");
  assert.deepEqual(toStandalone.args, [
    "-y",
    "@playwright/mcp@latest",
    "--headless",
  ]);
  assert.deepEqual(toStandalone.env, {
    PLAYWRIGHT_MCP_CAPS: "vision",
    [PLAYWRIGHT_EXTENSION_TOKEN_ENV]: "legacy-plain",
  });
  assert.equal(toStandalone.secretEnv, undefined);
  assert.equal(toStandalone.clearSecrets, undefined);

  // Clearing token emits clearSecrets and strips any legacy plain env copy.
  const cleared = buildPlaywrightServerInput(existing, "extension", {
    clearExtensionToken: true,
  });
  assert.deepEqual(cleared.args, [
    "-y",
    "@playwright/mcp@latest",
    "--headless",
    "--extension",
  ]);
  assert.deepEqual(cleared.env, {
    PLAYWRIGHT_MCP_EXTENSION: "1",
    PLAYWRIGHT_MCP_CAPS: "vision",
  });
  assert.deepEqual(cleared.clearSecrets, [PLAYWRIGHT_EXTENSION_TOKEN_ENV]);
  assert.equal(cleared.secretEnv, undefined);

  // Extension copy button pastes full KEY=VALUE assignment; normalize all common formats.
  assert.equal(
    normalizePlaywrightExtensionToken(
      "PLAYWRIGHT_MCP_EXTENSION_TOKEN=x6E2QRl8CWSuCPHhn32H7Tm4mn3R-IL5UCkiNnBkl3I",
    ),
    "x6E2QRl8CWSuCPHhn32H7Tm4mn3R-IL5UCkiNnBkl3I",
  );
  assert.equal(
    normalizePlaywrightExtensionToken(
      'export PLAYWRIGHT_MCP_EXTENSION_TOKEN="pw-quoted-token";',
    ),
    "pw-quoted-token",
  );
  assert.equal(
    normalizePlaywrightExtensionToken(
      "$env:PLAYWRIGHT_MCP_EXTENSION_TOKEN='pw-ps-token'",
    ),
    "pw-ps-token",
  );
  assert.equal(
    normalizePlaywrightExtensionToken(
      '"PLAYWRIGHT_MCP_EXTENSION_TOKEN": "pw-json-token",',
    ),
    "pw-json-token",
  );
  assert.equal(
    normalizePlaywrightExtensionToken("PLAYWRIGHT_MCP_EXTENSION_TOKEN=abc123=="),
    "abc123==",
  );
  assert.equal(normalizePlaywrightExtensionToken("abc123=="), "abc123==");
  assert.equal(
    normalizePlaywrightExtensionToken("PLAYWRIGHT_MCP_EXTENSION_TOKEN="),
    "",
  );
  assert.equal(
    normalizePlaywrightExtensionToken('PLAYWRIGHT_MCP_EXTENSION_TOKEN=""'),
    "",
  );

  const pastedAssign = buildPlaywrightServerInput(undefined, "extension", {
    extensionToken:
      "  PLAYWRIGHT_MCP_EXTENSION_TOKEN=pw-from-extension-copy  \n",
  });
  assert.deepEqual(pastedAssign.secretEnv, {
    [PLAYWRIGHT_EXTENSION_TOKEN_ENV]: "pw-from-extension-copy",
  });

  const emptyAssign = buildPlaywrightServerInput(existing, "extension", {
    extensionToken: "PLAYWRIGHT_MCP_EXTENSION_TOKEN=",
  });
  assert.equal(emptyAssign.secretEnv, undefined);
  assert.deepEqual(emptyAssign.env, {
    PLAYWRIGHT_MCP_EXTENSION: "1",
    PLAYWRIGHT_MCP_CAPS: "vision",
    [PLAYWRIGHT_EXTENSION_TOKEN_ENV]: "legacy-plain",
  });
});

test("Cua Driver existing-profile grant helpers toggle flag while preserving other args", () => {
  assert.equal(cuaExistingProfileEnabled(undefined), false);
  assert.equal(cuaExistingProfileEnabled({ args: ["mcp"] }), false);
  assert.equal(
    cuaExistingProfileEnabled({ args: ["mcp", "--grant", "existing-profile"] }),
    true,
  );
  assert.equal(
    cuaExistingProfileEnabled({ args: ["mcp", "--grant=existing-profile"] }),
    true,
  );

  const enabled = buildCuaDriverServerInput(undefined, {
    existingProfile: true,
    description: "Cua Driver",
  });
  assert.equal(enabled.id, CUA_DRIVER_MCP_ID);
  assert.deepEqual(enabled.args, ["mcp", "--grant", "existing-profile"]);

  const existing = {
    id: CUA_DRIVER_MCP_ID,
    name: "Cua Driver",
    description: "Custom",
    transport: "stdio" as const,
    enabled: true,
    agentScope: "selected" as const,
    command: "cua-driver",
    disabledTools: ["click"],
    args: ["mcp", "--cursor-theme", "minimal", "--grant=existing-profile"],
    createdAt: "2026-12-10T00:00:00Z",
    updatedAt: "2026-12-10T00:00:00Z",
  };
  const disabled = buildCuaDriverServerInput(existing, {
    existingProfile: false,
  });
  assert.equal(disabled.agentScope, "selected");
  assert.deepEqual(disabled.disabledTools, ["click"]);
  assert.deepEqual(disabled.args, ["mcp", "--cursor-theme", "minimal"]);

  const reenabled = buildCuaDriverServerInput(existing, {
    existingProfile: true,
  });
  assert.deepEqual(reenabled.args, [
    "mcp",
    "--cursor-theme",
    "minimal",
    "--grant",
    "existing-profile",
  ]);
});

test("SSE transport is preserved in JSON import and endpoint helpers", () => {
  assert.equal(isRemoteMcpTransport("sse"), true);
  assert.equal(isRemoteMcpTransport("http"), true);
  assert.equal(isRemoteMcpTransport("stdio"), false);
  assert.equal(mcpTransportBadge("sse"), "SSE");
  assert.equal(mcpTransportBadge("http"), "HTTP");
  assert.equal(mcpTransportBadge("stdio"), "Stdio");
  assert.equal(
    mcpEndpointSummary({ transport: "sse", url: "https://example.com/sse" }),
    "https://example.com/sse",
  );

  const parsed = parseMcpServersJson(
    JSON.stringify({
      mcpServers: {
        legacy: {
          type: "sse",
          url: "https://example.com/sse",
          headers: { Authorization: "Bearer sse-tok" },
        },
      },
    }),
  );
  assert.equal(parsed.error, undefined);
  assert.equal(parsed.entries?.length, 1);
  assert.equal(parsed.entries?.[0].input.transport, "sse");
  assert.equal(parsed.entries?.[0].input.url, "https://example.com/sse");
  assert.deepEqual(parsed.entries?.[0].secretKeys, ["Authorization"]);
});

test("effectiveMcpServerStats and planAgentMcpFootprint mirror backend auto folding and reserved hub ID", () => {
  const reservedHub = parseMcpServersJson(
    JSON.stringify({
      mcpServers: { [MCP_HUB_SERVER_ID]: { url: "https://example.com/mcp" } },
    }),
  );
  assert.equal(reservedHub.error, "reserved_id");
  assert.equal(suggestUniqueMcpId("lever-tools", new Set()), "mcp-server");

  const small = {
    id: "small",
    name: "Small",
    transport: "http" as const,
    enabled: true,
    agentScope: "all" as const,
    toolLoading: "auto" as const,
    createdAt: "2026-12-18T00:00:00Z",
    updatedAt: "2026-12-18T00:00:00Z",
    probe: {
      ok: true,
      probedAt: "2026-12-18T00:00:00Z",
      toolCount: 4,
      estimatedTokens: 900,
      tools: [
        { name: "t1", tokens: 300 },
        { name: "t2", tokens: 300 },
        { name: "t3", tokens: 200 },
        { name: "t4", tokens: 100 },
      ],
    },
    disabledTools: ["t4"],
  };
  const stats = effectiveMcpServerStats(small);
  assert.equal(stats.enabledTools, 3);
  assert.equal(stats.effectiveTokens, 800);
  assert.equal(stats.disabledCount, 1);

  const heavy = {
    id: "heavy",
    name: "Heavy",
    transport: "stdio" as const,
    enabled: true,
    agentScope: "all" as const,
    toolLoading: "auto" as const,
    createdAt: "2026-12-18T00:00:00Z",
    updatedAt: "2026-12-18T00:00:00Z",
    probe: {
      ok: true,
      probedAt: "2026-12-18T00:00:00Z",
      toolCount: 40,
      estimatedTokens: 12000,
    },
  };

  const cua = { ...heavy, id: CUA_DRIVER_MCP_ID, cuaCliPreferred: true };
  const cliPlan = planAgentMcpFootprint([small, cua], new Set(), {
    skills: true,
  });
  assert.equal(cliPlan.initialTokens, 800);
  assert.equal(cliPlan.deferredIds.size, 0);
  const fallback = planAgentMcpFootprint([cua], new Set(), { skills: false });
  assert.ok(fallback.deferredIds.has(CUA_DRIVER_MCP_ID));

  // Below threshold: all direct.
  const smallPlan = planAgentMcpFootprint([small], new Set());
  assert.deepEqual([...smallPlan.directIds], ["small"]);
  assert.equal(smallPlan.deferredIds.size, 0);
  assert.equal(smallPlan.savedTokens, 0);

  // Over threshold: greedy folds heavy while keeping small direct.
  const mixedPlan = planAgentMcpFootprint([small, heavy], new Set());
  assert.deepEqual([...mixedPlan.directIds], ["small"]);
  assert.deepEqual([...mixedPlan.deferredIds], ["heavy"]);
  assert.equal(mixedPlan.initialTokens, 800 + 650);
  assert.equal(mixedPlan.savedTokens, 12000 - 650);

  // Native Tool Search (official Claude) keeps auto servers direct.
  const nativePlan = planAgentMcpFootprint([small, heavy], new Set(), {
    nativeToolSearch: true,
  });
  assert.equal(nativePlan.deferredIds.size, 0);
  assert.equal(nativePlan.directIds.size, 2);
});
