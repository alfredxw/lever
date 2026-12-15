import type { MCPServer, MCPServerInput } from "@/api/types.gen";

export const CHROME_DEVTOOLS_MCP_ID = "chrome-devtools";
export const PLAYWRIGHT_MCP_ID = "playwright";
export const AGENT_BROWSER_MCP_ID = "agent-browser";
export const CUA_DRIVER_MCP_ID = "cua-driver";
export const CHROME_REMOTE_DEBUGGING_URL =
  "chrome://inspect/#remote-debugging";
export const PLAYWRIGHT_EXTENSION_STORE_URL =
  "https://chromewebstore.google.com/detail/playwright-extension/mmlmfjhmonkocbjadbfplnigmagldckm";
export const PLAYWRIGHT_EXTENSION_DOCS_URL =
  "https://github.com/microsoft/playwright/tree/main/packages/extension#readme";
export const PLAYWRIGHT_EXTENSION_TOKEN_ENV = "PLAYWRIGHT_MCP_EXTENSION_TOKEN";
export const CUA_DRIVER_RELEASES_URL =
  "https://github.com/trycua/cua/releases";
export const CUA_SPACES_DOWNLOAD_URL = "https://cua.ai/download";
export const CUA_DRIVER_INSTALL_CMD_UNIX =
  'CUA_DRIVER_NO_CONNECT=1 CUA_DRIVER_NO_TEST=1 /bin/bash -c "$(curl -fsSL https://cua.ai/driver/install.sh)"';
export const CUA_DRIVER_INSTALL_CMD_WINDOWS =
  "$env:CUA_DRIVER_NO_CONNECT='1'; $env:CUA_DRIVER_NO_TEST='1'; irm https://cua.ai/driver/install.ps1 | iex";

export function cuaManualInstallCommand(os?: string): string {
  return os === "windows"
    ? CUA_DRIVER_INSTALL_CMD_WINDOWS
    : CUA_DRIVER_INSTALL_CMD_UNIX;
}

export function cuaInstallDestinationSummary(os?: string): string {
  if (os === "darwin") {
    return "/Applications/CuaDriver.app · ~/.local/bin/cua-driver";
  }
  if (os === "windows") {
    return "%LOCALAPPDATA%\\Programs\\Cua\\cua-driver\\bin";
  }
  return "~/.cua-driver · ~/.local/bin/cua-driver";
}

export const BROWSER_CAPABILITY_MCP_IDS = [
  CHROME_DEVTOOLS_MCP_ID,
  PLAYWRIGHT_MCP_ID,
  AGENT_BROWSER_MCP_ID,
] as const;

export type BrowserCapabilityMcpId =
  (typeof BROWSER_CAPABILITY_MCP_IDS)[number];

export type PlaywrightConnectionMode = "standalone" | "extension";

export const SYSTEM_CAPABILITY_MCP_IDS: ReadonlySet<string> = new Set([
  ...BROWSER_CAPABILITY_MCP_IDS,
  CUA_DRIVER_MCP_ID,
]);

export function isBrowserCapabilityMcpId(
  id: string,
): id is BrowserCapabilityMcpId {
  return (BROWSER_CAPABILITY_MCP_IDS as readonly string[]).includes(id);
}

export function isSystemCapabilityMcpId(id: string): boolean {
  return SYSTEM_CAPABILITY_MCP_IDS.has(id);
}

export const CHROME_DEVTOOLS_MCP_INPUT: MCPServerInput = {
  id: CHROME_DEVTOOLS_MCP_ID,
  name: "Chrome DevTools",
  transport: "stdio",
  enabled: true,
  agentScope: "all",
  command: "npx",
  args: ["-y", "chrome-devtools-mcp@latest", "--autoConnect"],
};

export const PLAYWRIGHT_MCP_INPUT: MCPServerInput = {
  id: PLAYWRIGHT_MCP_ID,
  name: "Playwright",
  transport: "stdio",
  enabled: true,
  agentScope: "all",
  command: "npx",
  args: ["-y", "@playwright/mcp@latest"],
};

function isExtensionArg(arg: string): boolean {
  const lower = arg.trim().toLowerCase();
  return (
    lower === "--extension" ||
    lower === "--extension=true" ||
    lower === "--extension=1"
  );
}

function isAnyExtensionArg(arg: string): boolean {
  const lower = arg.trim().toLowerCase();
  return lower === "--extension" || lower.startsWith("--extension=");
}

export function playwrightConnectionModeOf(
  server?: Pick<MCPServer, "args" | "env">,
): PlaywrightConnectionMode {
  if ((server?.args ?? []).some(isExtensionArg)) {
    return "extension";
  }
  const envFlag = server?.env?.PLAYWRIGHT_MCP_EXTENSION?.trim().toLowerCase();
  if (envFlag === "1" || envFlag === "true") {
    return "extension";
  }
  return "standalone";
}

const PLAYWRIGHT_TOKEN_ASSIGN_RE =
  /^(?:(?:export|set)\s+|\$env:)?PLAYWRIGHT_MCP_EXTENSION_TOKEN\s*=\s*(.*)$/i;
const PLAYWRIGHT_TOKEN_JSON_RE =
  /^["']?PLAYWRIGHT_MCP_EXTENSION_TOKEN["']?\s*:\s*(.*)$/i;

function unwrapMatchingQuotes(value: string): string {
  if (
    value.length >= 2 &&
    ((value.startsWith('"') && value.endsWith('"')) ||
      (value.startsWith("'") && value.endsWith("'")))
  ) {
    return value.slice(1, -1).trim();
  }
  return value;
}

export function normalizePlaywrightExtensionToken(raw?: string): string {
  const trimmed = raw?.trim() ?? "";
  if (!trimmed) return "";

  const assignMatch = PLAYWRIGHT_TOKEN_ASSIGN_RE.exec(trimmed);
  if (assignMatch) {
    let val = assignMatch[1].trim();
    if (val.endsWith(";")) {
      val = val.slice(0, -1).trim();
    }
    return unwrapMatchingQuotes(val);
  }

  const jsonMatch = PLAYWRIGHT_TOKEN_JSON_RE.exec(trimmed);
  if (jsonMatch) {
    let val = jsonMatch[1].trim();
    if (val.endsWith(",")) {
      val = val.slice(0, -1).trim();
    }
    return unwrapMatchingQuotes(val);
  }

  return unwrapMatchingQuotes(trimmed);
}

export function hasPlaywrightExtensionToken(
  server?: Pick<MCPServer, "env" | "secretEnvKeys">,
): boolean {
  if ((server?.secretEnvKeys ?? []).includes(PLAYWRIGHT_EXTENSION_TOKEN_ENV)) {
    return true;
  }
  return Boolean(
    normalizePlaywrightExtensionToken(
      server?.env?.[PLAYWRIGHT_EXTENSION_TOKEN_ENV],
    ),
  );
}

export function buildPlaywrightServerInput(
  existing: MCPServer | undefined,
  connectionMode: PlaywrightConnectionMode,
  options?: {
    description?: string;
    extensionToken?: string;
    clearExtensionToken?: boolean;
  },
): MCPServerInput {
  const baseArgs = existing?.args?.length
    ? [...existing.args]
    : [...(PLAYWRIGHT_MCP_INPUT.args ?? [])];
  const filteredArgs = baseArgs.filter((arg) => !isAnyExtensionArg(arg));
  const nextArgs =
    connectionMode === "extension"
      ? [...filteredArgs, "--extension"]
      : filteredArgs;

  const normalizedToken = normalizePlaywrightExtensionToken(
    options?.extensionToken,
  );
  const nextEnv = existing?.env ? { ...existing.env } : undefined;
  if (nextEnv) {
    if (connectionMode === "standalone") {
      delete nextEnv.PLAYWRIGHT_MCP_EXTENSION;
    }
    if (normalizedToken || options?.clearExtensionToken) {
      delete nextEnv[PLAYWRIGHT_EXTENSION_TOKEN_ENV];
    }
  }
  const cleanedEnv =
    nextEnv && Object.keys(nextEnv).length > 0 ? nextEnv : undefined;

  const clearSecrets = options?.clearExtensionToken
    ? [PLAYWRIGHT_EXTENSION_TOKEN_ENV]
    : undefined;
  const secretEnv =
    !options?.clearExtensionToken && normalizedToken
      ? { [PLAYWRIGHT_EXTENSION_TOKEN_ENV]: normalizedToken }
      : undefined;

  return {
    id: PLAYWRIGHT_MCP_ID,
    name: existing?.name || PLAYWRIGHT_MCP_INPUT.name,
    description: existing?.description ?? options?.description,
    transport: existing?.transport ?? PLAYWRIGHT_MCP_INPUT.transport,
    enabled: existing ? existing.enabled : true,
    agentScope: existing?.agentScope ?? PLAYWRIGHT_MCP_INPUT.agentScope,
    command: existing?.command || PLAYWRIGHT_MCP_INPUT.command,
    args: nextArgs,
    env: cleanedEnv,
    secretEnv,
    clearSecrets,
  };
}

export const AGENT_BROWSER_MCP_INPUT: MCPServerInput = {
  id: AGENT_BROWSER_MCP_ID,
  name: "agent-browser",
  transport: "stdio",
  enabled: true,
  agentScope: "all",
  command: "npx",
  args: ["-y", "agent-browser", "mcp"],
};

export const CUA_DRIVER_MCP_INPUT: MCPServerInput = {
  id: CUA_DRIVER_MCP_ID,
  name: "Cua Driver",
  transport: "stdio",
  enabled: true,
  agentScope: "all",
  command: "cua-driver",
  args: ["mcp"],
};

export function cuaExistingProfileEnabled(
  server?: Pick<MCPServer, "args">,
): boolean {
  const args = server?.args ?? [];
  for (let i = 0; i < args.length; i++) {
    const arg = args[i].trim().toLowerCase();
    if (arg === "--grant=existing-profile") {
      return true;
    }
    if (
      arg === "--grant" &&
      i + 1 < args.length &&
      args[i + 1].trim().toLowerCase() === "existing-profile"
    ) {
      return true;
    }
  }
  return false;
}

export function buildCuaDriverServerInput(
  existing: MCPServer | undefined,
  options: {
    existingProfile: boolean;
    description?: string;
  },
): MCPServerInput {
  const baseArgs = existing?.args?.length
    ? [...existing.args]
    : [...(CUA_DRIVER_MCP_INPUT.args ?? [])];
  const filteredArgs: string[] = [];
  for (let i = 0; i < baseArgs.length; i++) {
    const lower = baseArgs[i].trim().toLowerCase();
    if (lower === "--grant=existing-profile") {
      continue;
    }
    if (
      lower === "--grant" &&
      i + 1 < baseArgs.length &&
      baseArgs[i + 1].trim().toLowerCase() === "existing-profile"
    ) {
      i++;
      continue;
    }
    filteredArgs.push(baseArgs[i]);
  }
  const nextArgs = options.existingProfile
    ? [...filteredArgs, "--grant", "existing-profile"]
    : filteredArgs;

  return {
    id: CUA_DRIVER_MCP_ID,
    name: existing?.name || CUA_DRIVER_MCP_INPUT.name,
    description: existing?.description ?? options.description,
    transport: existing?.transport ?? CUA_DRIVER_MCP_INPUT.transport,
    enabled: existing ? existing.enabled : true,
    agentScope: existing?.agentScope ?? CUA_DRIVER_MCP_INPUT.agentScope,
    command: existing?.command || CUA_DRIVER_MCP_INPUT.command,
    args: nextArgs,
    env: existing?.env ? { ...existing.env } : undefined,
  };
}

export const BROWSER_MCP_PRESET_INPUTS: Readonly<
  Record<BrowserCapabilityMcpId, MCPServerInput>
> = {
  [CHROME_DEVTOOLS_MCP_ID]: CHROME_DEVTOOLS_MCP_INPUT,
  [PLAYWRIGHT_MCP_ID]: PLAYWRIGHT_MCP_INPUT,
  [AGENT_BROWSER_MCP_ID]: AGENT_BROWSER_MCP_INPUT,
};

export type RecommendedMcpPreset = {
  input: MCPServerInput;
  descriptionKey: string;
};

export const RECOMMENDED_MCP_PRESETS: readonly RecommendedMcpPreset[] = [];

export function isRemoteMcpTransport(
  transport: MCPServer["transport"] | string,
): boolean {
  return transport === "http" || transport === "sse";
}

export function mcpTransportBadge(
  transport: MCPServer["transport"] | string,
): string {
  if (transport === "sse") return "SSE";
  if (transport === "http") return "HTTP";
  return "Stdio";
}

export function mcpEndpointSummary(
  server: Pick<MCPServer, "transport" | "url" | "command" | "args">,
): string {
  if (isRemoteMcpTransport(server.transport)) return server.url ?? "";
  return [server.command, ...(server.args ?? [])].filter(Boolean).join(" ");
}

export function mcpFallbackDescriptionKey(id: string): string | undefined {
  if (id === CHROME_DEVTOOLS_MCP_ID) {
    return "automation.browser.chromeDevtoolsDesc";
  }
  if (id === PLAYWRIGHT_MCP_ID) {
    return "automation.browser.playwrightDesc";
  }
  if (id === AGENT_BROWSER_MCP_ID) {
    return "automation.browser.agentBrowserDesc";
  }
  if (id === CUA_DRIVER_MCP_ID) {
    return "automation.computer.cuaDriverDesc";
  }
  return undefined;
}

const SECRET_KEY_RE =
  /(^|[_-])(token|secret|password|passwd|pwd|api[_-]?key|access[_-]?key|private[_-]?key|auth|authorization|cookie|credential|dsn|connection[_-]?string|database[_-]?url|database[_-]?uri)($|[_-])|^(authorization|x-api-key)$/i;

export function looksLikeSecretKey(key: string): boolean {
  const trimmed = key.trim();
  if (!trimmed) return false;
  return SECRET_KEY_RE.test(trimmed);
}

export function sanitizeMcpId(raw: string): string {
  return raw
    .trim()
    .toLowerCase()
    .replace(/[^a-z0-9_-]+/g, "-")
    .replace(/^[^a-z0-9]+|[^a-z0-9]+$/g, "")
    .slice(0, 64);
}

export function suggestUniqueMcpId(
  raw: string,
  existingIds?: ReadonlySet<string>,
): string {
  let base = sanitizeMcpId(raw);
  if (!base || base === "lever") base = "mcp-server";
  if (!existingIds || !existingIds.has(base)) return base;
  for (let i = 2; i < 100; i++) {
    const suffix = `-${i}`;
    const candidate = `${base.slice(0, 64 - suffix.length)}${suffix}`;
    if (!existingIds.has(candidate)) return candidate;
  }
  return base;
}

function inferSingleServerKey(cfg: Record<string, unknown>): string {
  if (typeof cfg.name === "string" && cfg.name.trim()) {
    return cfg.name.trim();
  }
  if (typeof cfg.url === "string" && cfg.url.trim()) {
    try {
      const host = new URL(cfg.url.trim()).hostname.replace(/^mcp\./i, "");
      const label = host.split(".")[0];
      if (label) return label;
    } catch {
      // fall through
    }
  }
  if (Array.isArray(cfg.args)) {
    const pkg = cfg.args
      .map((item) => String(item))
      .find(
        (arg) =>
          !arg.startsWith("-") &&
          (arg.startsWith("@") || /mcp|server/i.test(arg)),
      );
    if (pkg) {
      const cleaned = pkg
        .replace(/@[^@/]+$/, "")
        .replace(/^@[^/]+\//, "")
        .replace(/^(mcp-)?server-/, "")
        .replace(/-mcp$/, "");
      if (sanitizeMcpId(cleaned)) return cleaned;
    }
  }
  if (typeof cfg.command === "string" && cfg.command.trim()) {
    const bin = cfg.command.trim().split(/[\\/]/).pop() ?? "";
    if (sanitizeMcpId(bin)) return bin;
  }
  return "mcp-server";
}

export type ParsedMcpEntry = {
  input: MCPServerInput;
  secretKeys: string[];
};

export type ParseMcpJsonResult =
  | { entries: ParsedMcpEntry[]; error?: never }
  | { entries?: never; error: string };

export function parseMcpServersJson(raw: string): ParseMcpJsonResult {
  const text = raw.trim();
  if (!text) return { error: "empty" };
  let parsed: unknown;
  try {
    parsed = JSON.parse(text);
  } catch {
    return { error: "invalid_json" };
  }
  if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
    return { error: "invalid_shape" };
  }
  const root = parsed as Record<string, unknown>;
  const hasWrappedMap =
    (root.mcpServers &&
      typeof root.mcpServers === "object" &&
      !Array.isArray(root.mcpServers)) ||
    (root.mcp_servers &&
      typeof root.mcp_servers === "object" &&
      !Array.isArray(root.mcp_servers));
  const looksLikeSingleEntry =
    !hasWrappedMap &&
    (typeof root.url === "string" || typeof root.command === "string");
  const mapSource =
    root.mcpServers &&
    typeof root.mcpServers === "object" &&
    !Array.isArray(root.mcpServers)
      ? (root.mcpServers as Record<string, unknown>)
      : root.mcp_servers &&
          typeof root.mcp_servers === "object" &&
          !Array.isArray(root.mcp_servers)
        ? (root.mcp_servers as Record<string, unknown>)
        : looksLikeSingleEntry
          ? { [inferSingleServerKey(root)]: root }
          : root;

  const entries: ParsedMcpEntry[] = [];
  const seen = new Set<string>();
  for (const [rawKey, value] of Object.entries(mapSource)) {
    if (!value || typeof value !== "object" || Array.isArray(value)) {
      return { error: "invalid_entry" };
    }
    const cfg = value as Record<string, unknown>;
    const id = sanitizeMcpId(rawKey);
    if (!id || id === "lever" || seen.has(id)) {
      return { error: id === "lever" ? "reserved_id" : "invalid_id" };
    }
    seen.add(id);

    const description =
      typeof cfg.description === "string"
        ? cfg.description.replace(/[\r\n]+/g, " ").trim().slice(0, 240)
        : "";
    const url = typeof cfg.url === "string" ? cfg.url.trim() : "";
    const command = typeof cfg.command === "string" ? cfg.command.trim() : "";
    const explicitType =
      typeof cfg.type === "string" ? cfg.type.trim().toLowerCase() : "";
    const isSse = explicitType === "sse";
    const isHttp =
      explicitType === "http" ||
      explicitType === "streamable_http" ||
      explicitType === "streamable-http" ||
      (!isSse && !command && url.length > 0);
    const isRemote = isSse || isHttp;
    const isStdio = explicitType === "stdio" || (!isRemote && command.length > 0);
    if (!isRemote && !isStdio) {
      return { error: "missing_transport" };
    }

    const secretKeys: string[] = [];
    if (isRemote) {
      if (!/^https?:\/\//i.test(url)) {
        return { error: "invalid_url" };
      }
      const headers: Record<string, string> = {};
      const secretHeaders: Record<string, string> = {};
      const rawHeaders =
        (cfg.headers &&
        typeof cfg.headers === "object" &&
        !Array.isArray(cfg.headers)
          ? cfg.headers
          : cfg.http_headers &&
              typeof cfg.http_headers === "object" &&
              !Array.isArray(cfg.http_headers)
            ? cfg.http_headers
            : null) as Record<string, unknown> | null;
      if (rawHeaders) {
        for (const [k, v] of Object.entries(rawHeaders)) {
          const key = k.trim();
          const val = v == null ? "" : String(v);
          if (!key) continue;
          if (looksLikeSecretKey(key)) {
            secretHeaders[key] = val;
            secretKeys.push(key);
          } else {
            headers[key] = val;
          }
        }
      }
      entries.push({
        input: {
          id,
          name: rawKey.trim(),
          ...(description ? { description } : {}),
          transport: isSse ? "sse" : "http",
          enabled: cfg.enabled !== false,
          url,
          headers: Object.keys(headers).length ? headers : undefined,
          secretHeaders: Object.keys(secretHeaders).length
            ? secretHeaders
            : undefined,
        },
        secretKeys,
      });
    } else {
      const args = Array.isArray(cfg.args)
        ? cfg.args.map((item) => String(item))
        : [];
      const env: Record<string, string> = {};
      const secretEnv: Record<string, string> = {};
      if (cfg.env && typeof cfg.env === "object" && !Array.isArray(cfg.env)) {
        for (const [k, v] of Object.entries(
          cfg.env as Record<string, unknown>,
        )) {
          const key = k.trim();
          const val = v == null ? "" : String(v);
          if (!key) continue;
          if (looksLikeSecretKey(key)) {
            secretEnv[key] = val;
            secretKeys.push(key);
          } else {
            env[key] = val;
          }
        }
      }
      entries.push({
        input: {
          id,
          name: rawKey.trim(),
          ...(description ? { description } : {}),
          transport: "stdio",
          enabled: cfg.enabled !== false,
          command,
          args,
          env: Object.keys(env).length ? env : undefined,
          secretEnv: Object.keys(secretEnv).length ? secretEnv : undefined,
        },
        secretKeys,
      });
    }
  }
  if (!entries.length) return { error: "empty" };
  return { entries };
}

export function splitArgsLine(line: string): string[] {
  const out: string[] = [];
  let current = "";
  let quote: '"' | "'" | null = null;
  let escaping = false;
  for (let i = 0; i < line.length; i++) {
    const ch = line[i];
    if (escaping) {
      current += ch;
      escaping = false;
      continue;
    }
    if (ch === "\\" && quote !== "'") {
      escaping = true;
      continue;
    }
    if (quote) {
      if (ch === quote) quote = null;
      else current += ch;
      continue;
    }
    if (ch === '"' || ch === "'") {
      quote = ch;
      continue;
    }
    if (/\s/.test(ch)) {
      if (current) {
        out.push(current);
        current = "";
      }
      continue;
    }
    current += ch;
  }
  if (current) out.push(current);
  return out;
}

export function formatArgsLine(args?: string[]): string {
  if (!args?.length) return "";
  return args
    .map((arg) =>
      /[\s"'\\]/.test(arg) ? `"${arg.replace(/(["\\])/g, "\\$1")}"` : arg,
    )
    .join(" ");
}

export function parseCommandLine(line: string): {
  command: string;
  args: string[];
} {
  const parts = splitArgsLine(line);
  return {
    command: parts[0] ?? "",
    args: parts.slice(1),
  };
}

export function formatCommandLine(command?: string, args?: string[]): string {
  const trimmed = command?.trim() ?? "";
  if (!trimmed) return "";
  return formatArgsLine([trimmed, ...(args ?? [])]);
}

export function parseKeyValueLines(
  raw: string,
  transport: "http" | "sse" | "stdio",
): Array<{ key: string; value: string; secret: boolean }> | null {
  if (!raw.includes("\n")) return null;
  const lines = raw
    .split(/\r?\n/)
    .map((line) => line.trim())
    .filter((line) => line && !line.startsWith("#"));
  if (!lines.length) return null;
  const parsed: Array<{ key: string; value: string; secret: boolean }> = [];
  for (const line of lines) {
    const clean = line.replace(/^export\s+/, "");
    const sepIndex =
      isRemoteMcpTransport(transport) && !clean.includes("=")
        ? clean.indexOf(":")
        : clean.indexOf("=");
    if (sepIndex <= 0) return null;
    const key = clean.slice(0, sepIndex).trim();
    let value = clean.slice(sepIndex + 1).trim();
    if (
      (value.startsWith('"') && value.endsWith('"')) ||
      (value.startsWith("'") && value.endsWith("'"))
    ) {
      value = value.slice(1, -1);
    }
    if (!key) return null;
    parsed.push({ key, value, secret: looksLikeSecretKey(key) });
  }
  return parsed.length ? parsed : null;
}

export function formatTokenCount(tokens: number): string {
  if (tokens >= 1000) {
    return `~${(tokens / 1000).toFixed(1).replace(/\.0$/, "")}k`;
  }
  return `~${tokens}`;
}
