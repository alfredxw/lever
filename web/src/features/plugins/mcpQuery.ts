import { queryOptions, type QueryClient } from "@tanstack/react-query";
import { clientApi, localQueryClient } from "@/api/client";
import type {
  AutomationEnvironment,
  CuaDriverSetup,
  DiscoveredMCPServer,
  EgoLiteSetup,
  ImportDiscoveredMCPInput,
  MCPOAuthStartResult,
  MCPProbeResult,
  MCPServer,
  MCPServerInput,
} from "@/api/types.gen";

export const mcpServersQuery = queryOptions({
  queryKey: ["mcp-servers"],
  queryFn: ({ client, signal }) =>
    clientApi<MCPServer[]>(client, "/mcp-servers", undefined, undefined, signal),
});

export function discoveredMcpServersQuery(enabled = true, hostId = "local") {
  return queryOptions({
    queryKey: ["mcp-servers-discover", hostId] as const,
    queryFn: ({ client, signal }) =>
      clientApi<DiscoveredMCPServer[]>(
        client,
        "/mcp-servers/discover",
        undefined,
        undefined,
        signal,
      ),
    enabled,
    staleTime: 30_000,
  });
}

export function automationEnvironmentQuery(enabled = true, hostId = "local") {
  return queryOptions({
    queryKey: ["automation-environment", hostId] as const,
    queryFn: ({ client, signal }) =>
      clientApi<AutomationEnvironment>(
        client,
        "/automation/environment",
        undefined,
        undefined,
        signal,
      ),
    enabled,
    staleTime: 5_000,
  });
}

export function createMcpServer(
  input: MCPServerInput,
  client: QueryClient = localQueryClient,
) {
  return clientApi<MCPServer>(client, "/mcp-servers", input, "POST");
}

export function updateMcpServer(
  id: string,
  input: MCPServerInput,
  client: QueryClient = localQueryClient,
) {
  return clientApi<MCPServer>(
    client,
    `/mcp-servers/${encodeURIComponent(id)}`,
    input,
    "PUT",
  );
}

export function setMcpServerEnabled(
  id: string,
  enabled: boolean,
  client: QueryClient = localQueryClient,
) {
  return clientApi<MCPServer>(
    client,
    `/mcp-servers/${encodeURIComponent(id)}/enabled`,
    { enabled },
    "PATCH",
  );
}

export function setMcpServerAgentScope(
  id: string,
  agentScope: "all" | "selected",
  client: QueryClient = localQueryClient,
) {
  return clientApi<MCPServer>(
    client,
    `/mcp-servers/${encodeURIComponent(id)}/scope`,
    { agentScope },
    "PATCH",
  );
}

export function setMcpServerToolLoading(
  id: string,
  toolLoading: "auto" | "direct" | "on_demand",
  client: QueryClient = localQueryClient,
) {
  return clientApi<MCPServer>(
    client,
    `/mcp-servers/${encodeURIComponent(id)}/tool-loading`,
    { toolLoading },
    "PATCH",
  );
}

export function setMcpServerDisabledTools(
  id: string,
  disabledTools: string[],
  client: QueryClient = localQueryClient,
) {
  return clientApi<MCPServer>(
    client,
    `/mcp-servers/${encodeURIComponent(id)}/disabled-tools`,
    { disabledTools },
    "PATCH",
  );
}

export function deleteMcpServer(
  id: string,
  client: QueryClient = localQueryClient,
) {
  return clientApi<{ deleted: boolean }>(
    client,
    `/mcp-servers/${encodeURIComponent(id)}`,
    undefined,
    "DELETE",
  );
}

export function probeMcpServer(
  id: string,
  client: QueryClient = localQueryClient,
) {
  return clientApi<MCPServer>(
    client,
    `/mcp-servers/${encodeURIComponent(id)}/probe`,
    {},
    "POST",
  );
}

export function reconnectMcpServer(
  id: string,
  client: QueryClient = localQueryClient,
) {
  return clientApi<MCPServer>(
    client,
    `/mcp-servers/${encodeURIComponent(id)}/reconnect`,
    {},
    "POST",
  );
}

export function startMcpOAuth(
  id: string,
  openBrowser = true,
  client: QueryClient = localQueryClient,
) {
  return clientApi<MCPOAuthStartResult>(
    client,
    `/mcp-servers/${encodeURIComponent(id)}/oauth/start`,
    { openBrowser },
    "POST",
  );
}

export function cancelMcpOAuth(
  id: string,
  client: QueryClient = localQueryClient,
) {
  return clientApi<{ cancelled: boolean }>(
    client,
    `/mcp-servers/${encodeURIComponent(id)}/oauth/cancel`,
    {},
    "POST",
  );
}

export function logoutMcpOAuth(
  id: string,
  client: QueryClient = localQueryClient,
) {
  return clientApi<MCPServer>(
    client,
    `/mcp-servers/${encodeURIComponent(id)}/oauth`,
    undefined,
    "DELETE",
  );
}

export function probeMcpServerInput(
  input: MCPServerInput,
  existingId?: string,
  client: QueryClient = localQueryClient,
) {
  const qs = existingId
    ? `?existingId=${encodeURIComponent(existingId)}`
    : "";
  return clientApi<MCPProbeResult>(
    client,
    `/mcp-servers/probe${qs}`,
    input,
    "POST",
  );
}

export function importDiscoveredMcpServer(
  input: ImportDiscoveredMCPInput,
  client: QueryClient = localQueryClient,
) {
  return clientApi<MCPServer>(
    client,
    "/mcp-servers/import-discovered",
    input,
    "POST",
  );
}

export type MacPrivacyPane =
  | "accessibility"
  | "screenRecording"
  | "filesAndFolders"
  | "fullDiskAccess";

export function openMacPrivacySettings(
  pane: MacPrivacyPane,
  client: QueryClient = localQueryClient,
) {
  return clientApi<{ opened: boolean }>(
    client,
    "/automation/open-privacy",
    { pane },
    "POST",
  );
}

export function openChromeBrowser(client: QueryClient = localQueryClient) {
  return clientApi<{ opened: boolean }>(
    client,
    "/automation/open-chrome",
    {},
    "POST",
  );
}

export function isCuaSetupBusy(phase?: CuaDriverSetup["phase"]): boolean {
  return (
    phase === "resolving" || phase === "installing" || phase === "cancelling"
  );
}

export function cuaDriverSetupQuery(enabled = true) {
  return queryOptions({
    queryKey: ["cua-driver-setup"] as const,
    queryFn: ({ client, signal }) =>
      clientApi<CuaDriverSetup>(
        client,
        "/automation/cua/setup",
        undefined,
        undefined,
        signal,
      ),
    enabled,
    refetchInterval: (query) =>
      isCuaSetupBusy(query.state.data?.phase) ? 1000 : false,
  });
}

export function runCuaDriverSetup(
  action: "install" | "cancel",
  client: QueryClient = localQueryClient,
) {
  return clientApi<CuaDriverSetup>(
    client,
    "/automation/cua/setup",
    { action },
    "POST",
  );
}

export function verifyCuaPermissions(client: QueryClient = localQueryClient) {
  return clientApi<AutomationEnvironment>(
    client,
    "/automation/cua/verify-permissions",
    {},
    "POST",
  );
}

export function isEgoSetupBusy(phase?: EgoLiteSetup["phase"]): boolean {
  return (
    phase === "downloading" ||
    phase === "verifying" ||
    phase === "installing" ||
    phase === "opening" ||
    phase === "cancelling"
  );
}

export function egoLiteSetupQuery(enabled = true, hostId = "local") {
  return queryOptions({
    queryKey: ["ego-lite-setup", hostId] as const,
    queryFn: ({ client, signal }) =>
      clientApi<EgoLiteSetup>(
        client,
        "/automation/ego/setup",
        undefined,
        undefined,
        signal,
      ),
    enabled,
    refetchInterval: (query) =>
      isEgoSetupBusy(query.state.data?.phase) ? 1000 : false,
  });
}

export function runEgoLiteSetup(
  action: "install" | "open" | "cancel",
  client: QueryClient = localQueryClient,
) {
  return clientApi<EgoLiteSetup>(
    client,
    "/automation/ego/setup",
    { action },
    "POST",
  );
}
