import { queryOptions } from "@tanstack/react-query";
import { api, getPeerNode } from "@/api/client";
import type {
  AutomationEnvironment,
  CuaDriverSetup,
  DiscoveredMCPServer,
  ImportDiscoveredMCPInput,
  MCPProbeResult,
  MCPServer,
  MCPServerInput,
} from "@/api/types.gen";

export const mcpServersQuery = queryOptions({
  queryKey: ["mcp-servers"],
  queryFn: () => api<MCPServer[]>("/mcp-servers"),
});

export function discoveredMcpServersQuery(enabled = true) {
  const peerNodeId = getPeerNode()?.node.nodeId ?? "local";
  return queryOptions({
    queryKey: ["mcp-servers-discover", peerNodeId] as const,
    queryFn: () => api<DiscoveredMCPServer[]>("/mcp-servers/discover"),
    enabled,
    staleTime: 30_000,
  });
}

export function automationEnvironmentQuery(enabled = true) {
  const peerNodeId = getPeerNode()?.node.nodeId ?? "local";
  return queryOptions({
    queryKey: ["automation-environment", peerNodeId] as const,
    queryFn: () => api<AutomationEnvironment>("/automation/environment"),
    enabled,
    staleTime: 15_000,
  });
}

export function createMcpServer(input: MCPServerInput) {
  return api<MCPServer>("/mcp-servers", input, "POST");
}

export function updateMcpServer(id: string, input: MCPServerInput) {
  return api<MCPServer>(
    `/mcp-servers/${encodeURIComponent(id)}`,
    input,
    "PUT",
  );
}

export function setMcpServerEnabled(id: string, enabled: boolean) {
  return api<MCPServer>(
    `/mcp-servers/${encodeURIComponent(id)}/enabled`,
    { enabled },
    "PATCH",
  );
}

export function setMcpServerAgentScope(
  id: string,
  agentScope: "all" | "selected",
) {
  return api<MCPServer>(
    `/mcp-servers/${encodeURIComponent(id)}/scope`,
    { agentScope },
    "PATCH",
  );
}

export function deleteMcpServer(id: string) {
  return api<{ deleted: boolean }>(
    `/mcp-servers/${encodeURIComponent(id)}`,
    undefined,
    "DELETE",
  );
}

export function probeMcpServer(id: string) {
  return api<MCPServer>(
    `/mcp-servers/${encodeURIComponent(id)}/probe`,
    {},
    "POST",
  );
}

export function probeMcpServerInput(
  input: MCPServerInput,
  existingId?: string,
) {
  const qs = existingId
    ? `?existingId=${encodeURIComponent(existingId)}`
    : "";
  return api<MCPProbeResult>(`/mcp-servers/probe${qs}`, input, "POST");
}

export function importDiscoveredMcpServer(input: ImportDiscoveredMCPInput) {
  return api<MCPServer>("/mcp-servers/import-discovered", input, "POST");
}

export type MacPrivacyPane =
  | "accessibility"
  | "screenRecording"
  | "filesAndFolders"
  | "fullDiskAccess";

export function openMacPrivacySettings(pane: MacPrivacyPane) {
  return api<{ opened: boolean }>("/automation/open-privacy", { pane }, "POST");
}

export function isCuaSetupBusy(phase?: CuaDriverSetup["phase"]): boolean {
  return (
    phase === "resolving" || phase === "installing" || phase === "cancelling"
  );
}

export function cuaDriverSetupQuery(enabled = true) {
  return queryOptions({
    queryKey: ["cua-driver-setup"] as const,
    queryFn: () => api<CuaDriverSetup>("/automation/cua/setup"),
    enabled,
    refetchInterval: (query) =>
      isCuaSetupBusy(query.state.data?.phase) ? 1000 : false,
  });
}

export function runCuaDriverSetup(action: "install" | "cancel") {
  return api<CuaDriverSetup>("/automation/cua/setup", { action }, "POST");
}
