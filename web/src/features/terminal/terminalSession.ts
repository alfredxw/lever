import type { QueryClient } from "@tanstack/react-query";
import { APIError, clientApi, localQueryClient } from "@/api/client";
export {
  normalizeTerminalId,
  terminalLeaves,
  type SplitDirection,
  type TerminalLayout,
  type TerminalLeaf,
} from "./terminalId";

export type TerminalSummary = {
  id: string;
  agentId: string;
  sessionId?: string;
  cwd: string;
  cols: number;
  rows: number;
  status: "running" | "exited";
  exitCode?: number;
  lastCommand?: string;
  lastExitCode?: number;
  viewerCount: number;
  createdAt: string;
  updatedAt: string;
};

export type TerminalSnapshot = {
  terminalId: string;
  cwd?: string;
  status: string;
  command?: string;
  exitCode?: number;
  text: string;
  lines: number;
  truncated?: boolean;
  altScreen?: boolean;
  sensitiveHint?: boolean;
};

export function terminalPath(agentId: string, sessionId?: string) {
  const path = `/agents/${encodeURIComponent(agentId)}/terminal`;
  return sessionId
    ? `${path}?sessionId=${encodeURIComponent(sessionId)}`
    : path;
}

export function terminalsPath(agentId: string, sessionId?: string) {
  const path = `/agents/${encodeURIComponent(agentId)}/terminals`;
  return sessionId
    ? `${path}?sessionId=${encodeURIComponent(sessionId)}`
    : path;
}

export function terminalSnapshotPath(
  agentId: string,
  terminalId: string,
  sessionId?: string,
  lines?: number,
) {
  const params = new URLSearchParams();
  if (sessionId) params.set("sessionId", sessionId);
  if (lines && lines > 0) params.set("lines", String(lines));
  const query = params.toString();
  const base = `/agents/${encodeURIComponent(agentId)}/terminals/${encodeURIComponent(terminalId)}/snapshot`;
  return query ? `${base}?${query}` : base;
}

export function fetchTerminalSnapshot(
  agentId: string,
  terminalId: string,
  sessionId?: string,
  lines = 80,
  client: QueryClient = localQueryClient,
): Promise<TerminalSnapshot> {
  return clientApi<TerminalSnapshot>(
    client,
    terminalSnapshotPath(agentId, terminalId, sessionId, lines),
  );
}

export async function listTerminals(
  agentId: string,
  sessionId?: string,
  client: QueryClient = localQueryClient,
): Promise<TerminalSummary[]> {
  try {
    return await clientApi<TerminalSummary[]>(
      client,
      terminalsPath(agentId, sessionId),
    );
  } catch (error) {
    if (error instanceof APIError && (error.status === 404 || error.status === 405)) {
      return [];
    }
    throw error;
  }
}

export function closeTerminals(
  agentId: string,
  sessionId: string | undefined,
  ids: string[],
  client: QueryClient = localQueryClient,
) {
  return clientApi(client, terminalPath(agentId, sessionId), { ids }, "DELETE");
}
