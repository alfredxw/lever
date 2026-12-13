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
  viewerCount: number;
  createdAt: string;
  updatedAt: string;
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
