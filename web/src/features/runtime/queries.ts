import { createContext, useContext } from "react";
import { queryOptions, useQuery, type QueryClient } from "@tanstack/react-query";
import { APIError, clientApi, localQueryClient } from "@/api/client";
import type {
  Agent,
  Catalog,
  Overview,
  Provider,
  ProviderCandidate,
  ProviderCLIInstall,
  ProviderInfo,
  Selection,
} from "@/api/types.gen";
import { selectionSpeed, withSpeed } from "./speed";

const RuntimeProbesEnabledContext = createContext(true);
export const RuntimeProbesEnabledProvider = RuntimeProbesEnabledContext.Provider;

export function useRuntimeProbesEnabled() {
  return useContext(RuntimeProbesEnabledContext);
}

export const providersQuery = queryOptions({
  queryKey: ["providers"],
  queryFn: ({ client, signal }) =>
    clientApi<ProviderInfo[]>(client, "/providers", undefined, "GET", signal),
  staleTime: 60_000,
  refetchOnWindowFocus: true,
});

export function useProviders(enabled = true) {
  const probesEnabled = useRuntimeProbesEnabled();
  const active = enabled && probesEnabled;
  return useQuery({ ...providersQuery, enabled: active, subscribed: active });
}

export const connectionsQuery = queryOptions({
  ...providersQuery,
  queryKey: ["providers", "connections"],
  queryFn: ({ client, signal }) =>
    clientApi<ProviderInfo[]>(
      client,
      "/providers?login=true",
      undefined,
      "GET",
      signal,
    ),
  placeholderData: (_prev, prevQuery) =>
    prevQuery?.state.data ?? localQueryClient.getQueryData(providersQuery.queryKey),
  refetchOnWindowFocus: "always" as const,
});

export const providerCandidatesQuery = queryOptions({
  queryKey: ["providers", "candidates"],
  queryFn: ({ client, signal }) =>
    discoveryRequest<ProviderCandidate[]>(client, "/provider-candidates", signal),
  refetchOnWindowFocus: "always" as const,
});

export const providerInstallsQuery = queryOptions({
  queryKey: ["providers", "installs"],
  queryFn: ({ client, signal }) =>
    discoveryRequest<Record<string, ProviderCLIInstall>>(
      client,
      "/provider-installs",
      signal,
    ),
});

export function installProviderCLI(
  pluginId: string,
  action: "install" | "cancel",
  client: QueryClient = localQueryClient,
) {
  return clientApi<ProviderCLIInstall>(
    client,
    `/provider-installs/${encodeURIComponent(pluginId)}`,
    { action },
    "POST",
  );
}

// A desktop can reconnect to an older backend while that backend owns live runs.
// Only discovery's missing routes mean "unavailable on this backend".
async function discoveryRequest<T>(
  client: QueryClient,
  path: string,
  signal?: AbortSignal,
  body?: object,
) {
  try {
    return await clientApi<T>(
      client,
      path,
      body,
      body === undefined ? "GET" : "POST",
      signal,
    );
  } catch (error) {
    if (
      error instanceof APIError &&
      error.status === 404 &&
      error.message.trim() === "404 page not found"
    )
      return null;
    throw error;
  }
}

export async function scanLocalProviders(client: QueryClient = localQueryClient) {
  if ((await client.fetchQuery(providerCandidatesQuery)) === null)
    return null;
  return discoveryRequest<{ connected: boolean }>(
    client,
    "/provider-candidates/scan",
    undefined,
    {},
  );
}

export async function setModelVisibility(
  provider: string,
  models: string[],
  visible: boolean,
  client: QueryClient = localQueryClient,
) {
  const saved = await clientApi<Provider>(
    client,
    `/providers/${encodeURIComponent(provider)}/models/visibility`,
    { models, visible },
    "PATCH",
  );
  const update = (current: ProviderInfo[] | undefined) =>
    current?.map((item) =>
      item.id === provider
        ? { ...item, hiddenModels: saved.hiddenModels }
        : item,
    );
  client.setQueryData<ProviderInfo[]>(providersQuery.queryKey, update);
  client.setQueryData<ProviderInfo[]>(connectionsQuery.queryKey, update);
}

const catalogRetryMs = 30_000;

export function isAntigravityCLIAuthRequired(error: unknown) {
  return (
    error instanceof APIError && error.code === "antigravity_cli_auth_required"
  );
}

export function modelsQuery(provider: string, cwd = "") {
  return queryOptions({
    queryKey: ["models", provider, cwd],
    queryFn: ({ client, signal }) =>
      clientApi<Catalog | null>(
        client,
        `/providers/${provider}/models?cwd=${encodeURIComponent(cwd)}`,
        undefined,
        "GET",
        signal,
      ),
    staleTime: (query) => {
      const catalog = query.state.data;
      return catalog === null
        ? 0
        : catalog?.provisional
          ? catalogRetryMs
          : 5 * 60_000;
    },
    refetchInterval: ({ state }) =>
      state.data && (state.data.provisional || state.status === "error")
        ? catalogRetryMs
        : false,
    refetchOnWindowFocus: true,
    retry: false,
  });
}

export function useModels(provider: string, cwd = "", enabled = true) {
  const probesEnabled = useRuntimeProbesEnabled();
  return useQuery({
    ...modelsQuery(provider, cwd),
    enabled: enabled && probesEnabled,
  });
}

export async function refreshModels(
  provider: string,
  cwd = "",
  client: QueryClient = localQueryClient,
) {
  const catalog = await client.fetchQuery({
    ...modelsQuery(provider, cwd),
    queryFn: ({ client: qc, signal }) =>
      clientApi<Catalog | null>(
        qc,
        `/providers/${encodeURIComponent(provider)}/models?refresh=true&cwd=${encodeURIComponent(cwd)}`,
        undefined,
        "GET",
        signal,
      ),
    staleTime: 0,
  });
  await client.invalidateQueries({
    queryKey: ["models", provider],
    predicate: (query) => query.queryKey[2] !== cwd,
    refetchType: "none",
  });
  return catalog;
}

const agentSelectionSeq = new WeakMap<QueryClient, Map<string, number>>();
function nextSelectionSeq(client: QueryClient, agentId: string) {
  let map = agentSelectionSeq.get(client);
  if (!map) {
    map = new Map();
    agentSelectionSeq.set(client, map);
  }
  const seq = (map.get(agentId) ?? 0) + 1;
  map.set(agentId, seq);
  return { map, seq };
}

export async function persistAgentSelection(
  agentId: string,
  selection: Pick<Selection, "provider" | "model" | "effort" | "fast" | "speed">,
  client: QueryClient = localQueryClient,
) {
  if (!agentId || !selection.provider) return;
  const speed = selectionSpeed(selection);
  const clean: Selection = withSpeed(
    {
      provider: selection.provider,
      model: selection.model,
      effort: selection.effort,
      fast: false,
    },
    speed,
  );
  const { map, seq } = nextSelectionSeq(client, agentId);
  client.setQueryData<Overview>(["overview"], (current) => {
    if (!current) return current;
    return {
      ...current,
      lastSelection: clean,
      agents: current.agents.map((item) =>
        item.id === agentId
          ? {
              ...item,
              profile: {
                ...item.profile,
                provider: clean.provider,
                model: clean.model,
                effort: clean.effort || undefined,
                fast: clean.fast || undefined,
                speed: clean.speed || undefined,
              },
            }
          : item,
      ),
    };
  });
  try {
    const saved = await clientApi<Agent>(
      client,
      `/agents/${encodeURIComponent(agentId)}/selection`,
      clean,
      "PUT",
    );
    if (map.get(agentId) !== seq) return;
    client.setQueryData<Overview>(["overview"], (current) => {
      if (!current) return current;
      return {
        ...current,
        lastSelection: clean,
        agents: current.agents.map((item) =>
          item.id === saved.id ? saved : item,
        ),
      };
    });
  } catch {
    if (map.get(agentId) === seq) {
      void client.invalidateQueries({ queryKey: ["overview"] });
    }
  }
}
