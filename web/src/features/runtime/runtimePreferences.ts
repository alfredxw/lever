import { useEffect, useMemo, useSyncExternalStore } from "react";
import { useQueryClient, type QueryClient } from "@tanstack/react-query";
import {
  clientApi,
  getClientPeer,
  localQueryClient,
  setStarredModelsSyncHandler,
} from "../../api/client.ts";
import type { Agent, Selection } from "@/api/types.gen";
import {
  isMeaningfulEffortSource,
  type EffortSource,
} from "./effortMapping.ts";
import { selectionSpeed, withSpeed } from "./speed.ts";

export type RuntimePreferences = {
  provider?: string;
  models: Record<string, Pick<Selection, "model" | "effort" | "fast" | "speed">>;
  favoriteSelections?: Record<string, string>;
  permissions?: Record<string, string>;
  effortHabit?: EffortSource;
};

const changes = new EventTarget();
// Keep the existing key so previously saved model choices still load.
const storageKey = (agentId: string) => `lever:model-preferences:${agentId}`;
const LOCAL_HOST_KEY = "local";
const starredModelsPrefix = (hostId: string) =>
  hostId === LOCAL_HOST_KEY
    ? "lever:starred-models:"
    : `lever:node:${hostId}:starred-models:`;
const starredModelsKey = (provider: string, hostId = LOCAL_HOST_KEY) =>
  `${starredModelsPrefix(hostId)}${provider}`;
const starredModelsMigratedKey = (hostId: string) =>
  hostId === LOCAL_HOST_KEY
    ? "lever:starred-models-migrated"
    : `lever:node:${hostId}:starred-models-migrated`;

function hostIdForClient(client: QueryClient): string {
  return getClientPeer(client)?.nodeId ?? LOCAL_HOST_KEY;
}

const rawCache = new Map<string, string | null>();
let preferenceVersion = 0;
let storageListenerAttached = false;

function attachStorageListener() {
  if (storageListenerAttached || typeof window === "undefined") return;
  storageListenerAttached = true;
  window.addEventListener("storage", (event) => {
    if (event.storageArea && event.storageArea !== localStorage) return;
    if (event.key === null) {
      rawCache.clear();
    } else {
      rawCache.delete(event.key);
    }
    preferenceVersion += 1;
    changes.dispatchEvent(new Event("change"));
  });
}

function readStoredRaw(key: string): string | null {
  if (typeof localStorage === "undefined") return null;
  attachStorageListener();
  if (rawCache.has(key)) return rawCache.get(key) ?? null;
  const raw = localStorage.getItem(key);
  rawCache.set(key, raw);
  return raw;
}

function writeStoredRaw(key: string, serialized: string) {
  attachStorageListener();
  rawCache.set(key, serialized);
  if (typeof localStorage !== "undefined") {
    localStorage.setItem(key, serialized);
  }
  preferenceVersion += 1;
}

function parse(raw: string | null): RuntimePreferences | undefined {
  try {
    const saved = raw === null ? undefined : JSON.parse(raw);
    return saved?.models ? saved : undefined;
  } catch {
    return undefined;
  }
}

function subscribe(notify: () => void) {
  attachStorageListener();
  changes.addEventListener("change", notify);
  return () => {
    changes.removeEventListener("change", notify);
  };
}

function getPreferenceVersion() {
  return preferenceVersion;
}

function useStoredPreference(key: string) {
  return useSyncExternalStore(subscribe, () => readStoredRaw(key));
}

function savePreference(key: string, value: unknown) {
  writeStoredRaw(key, JSON.stringify(value));
  changes.dispatchEvent(new Event("change"));
}

export function readRuntimePreferences(agentId: string) {
  if (!agentId || typeof localStorage === "undefined") return undefined;
  return parse(readStoredRaw(storageKey(agentId)));
}

export function agentProfileSelection(
  profile: Pick<
    Agent["profile"],
    "provider" | "model" | "effort" | "fast" | "speed"
  >,
): Selection {
  return withSpeed(
    {
      provider: profile.provider,
      model: profile.model,
      effort: profile.effort ?? "",
      fast: false,
    },
    selectionSpeed(profile),
  );
}

export function selectionForAgentProvider(
  profile: Pick<
    Agent["profile"],
    "provider" | "model" | "effort" | "fast" | "speed"
  >,
  provider: string,
  preferences?: RuntimePreferences,
  previous?: Selection,
): Selection {
  if (previous) {
    return withSpeed(
      {
        provider: previous.provider,
        model: previous.model,
        effort: previous.effort,
        fast: false,
      },
      selectionSpeed(previous),
    );
  }
  const fallback: Selection =
    provider === profile.provider
      ? agentProfileSelection(profile)
      : { provider, model: "", effort: "", fast: false };
  const remembered = preferences?.models[provider];
  return withSpeed(
    {
      provider,
      model: remembered?.model ?? fallback.model,
      effort: remembered?.effort ?? fallback.effort,
      fast: false,
    },
    selectionSpeed(remembered ?? fallback),
  );
}

export function recentAgentSelection(
  profile: Pick<
    Agent["profile"],
    "provider" | "model" | "effort" | "fast" | "speed"
  >,
  preferences?: RuntimePreferences,
): Selection | undefined {
  if (!preferences?.provider) return undefined;
  return selectionForAgentProvider(profile, preferences.provider, preferences);
}

export function useRuntimePreferences(agentId: string) {
  const raw = useStoredPreference(storageKey(agentId));
  return useMemo(() => parse(raw), [raw]);
}

export function useAgentRuntimePreferences(agentIds: string[]) {
  const version = useSyncExternalStore(subscribe, getPreferenceVersion);
  const idsKey = agentIds.join("\0");
  return useMemo(() => {
    void version;
    return idsKey
      ? idsKey.split("\0").map((id) => parse(readStoredRaw(storageKey(id))))
      : [];
  }, [idsKey, version]);
}

function updatePreferences(
  agentId: string,
  update: (previous: RuntimePreferences) => RuntimePreferences,
) {
  const key = storageKey(agentId);
  const previous = parse(readStoredRaw(key)) ?? { models: {} };
  savePreference(key, update(previous));
}

function parseStarredModels(raw: string | null): Set<string> {
  try {
    const ids: unknown = JSON.parse(raw ?? "[]");
    return new Set(
      Array.isArray(ids) ? ids.filter((id) => typeof id === "string") : [],
    );
  } catch {
    return new Set();
  }
}

const syncedStarredHosts = new Set<string>();
const starredMutationGen = new Map<string, number>();

function removeStoredRaw(key: string) {
  attachStorageListener();
  rawCache.set(key, null);
  if (typeof localStorage !== "undefined") {
    localStorage.removeItem(key);
  }
  preferenceVersion += 1;
}

function readAllLocalStarredModels(hostId = LOCAL_HOST_KEY): Record<string, string[]> {
  const out: Record<string, string[]> = {};
  if (typeof localStorage === "undefined") return out;
  const prefix = starredModelsPrefix(hostId);
  for (let i = 0; i < localStorage.length; i++) {
    const key = localStorage.key(i);
    if (!key?.startsWith(prefix)) continue;
    const provider = key.slice(prefix.length);
    const list = [...parseStarredModels(localStorage.getItem(key))];
    if (provider && list.length) out[provider] = list;
  }
  return out;
}

function listStoredStarredProviders(hostId: string): string[] {
  if (typeof localStorage === "undefined") return [];
  const prefix = starredModelsPrefix(hostId);
  const providers: string[] = [];
  for (let i = 0; i < localStorage.length; i++) {
    const key = localStorage.key(i);
    if (!key?.startsWith(prefix)) continue;
    const provider = key.slice(prefix.length);
    if (provider) providers.push(provider);
  }
  return providers;
}

function sameStarredLists(a: readonly string[], b: readonly string[]): boolean {
  if (a.length !== b.length) return false;
  const bSet = new Set(b);
  return a.every((id) => bSet.has(id));
}

function pushAllStarredModelsToServer(
  client: QueryClient = localQueryClient,
  hostId = hostIdForClient(client),
) {
  if (typeof localStorage === "undefined") return;
  void clientApi(
    client,
    "/settings/starred-models",
    readAllLocalStarredModels(hostId),
    "PUT",
  ).catch(() => undefined);
}

/**
 * Reconciles server-fetched starred models into per-host localStorage.
 * Once migrated (and always for remote hosts), the server snapshot is treated
 * as authoritative so unstarring a model on another device is never resurrected.
 */
export function applyRemoteStarredModels(
  hostId: string,
  remote: Record<string, string[]> | null | undefined,
): { changedLocal: boolean; needsPush: boolean } {
  const normalizedRemote: Record<string, string[]> = {};
  for (const [provider, ids] of Object.entries(remote ?? {})) {
    if (!provider || !Array.isArray(ids)) continue;
    const deduped = [
      ...new Set(ids.filter((id): id is string => typeof id === "string")),
    ];
    if (deduped.length) normalizedRemote[provider] = deduped;
  }

  const migratedKey = starredModelsMigratedKey(hostId);
  const migrated =
    hostId !== LOCAL_HOST_KEY || readStoredRaw(migratedKey) === "1";

  let changedLocal = false;
  let needsPush = false;

  if (!migrated) {
    // One-time migration for pre-sync local-only starred models on local host.
    const local = readAllLocalStarredModels(hostId);
    const merged: Record<string, string[]> = { ...local };
    for (const [provider, ids] of Object.entries(normalizedRemote)) {
      const set = new Set(merged[provider] ?? []);
      const before = set.size;
      for (const id of ids) set.add(id);
      if (set.size > before) {
        merged[provider] = [...set];
        writeStoredRaw(
          starredModelsKey(provider, hostId),
          JSON.stringify(merged[provider]),
        );
        changedLocal = true;
      }
    }
    for (const [provider, ids] of Object.entries(merged)) {
      const remoteSet = new Set(normalizedRemote[provider] ?? []);
      if (ids.some((id) => !remoteSet.has(id))) {
        needsPush = true;
        break;
      }
    }
    writeStoredRaw(migratedKey, "1");
  } else {
    const existingProviders = new Set(listStoredStarredProviders(hostId));
    for (const [provider, ids] of Object.entries(normalizedRemote)) {
      existingProviders.delete(provider);
      const key = starredModelsKey(provider, hostId);
      const current = [...parseStarredModels(readStoredRaw(key))];
      if (!sameStarredLists(current, ids)) {
        writeStoredRaw(key, JSON.stringify(ids));
        changedLocal = true;
      }
    }
    for (const removedProvider of existingProviders) {
      const key = starredModelsKey(removedProvider, hostId);
      const current = parseStarredModels(readStoredRaw(key));
      removeStoredRaw(key);
      if (current.size > 0) changedLocal = true;
    }
  }

  if (changedLocal) {
    changes.dispatchEvent(new Event("change"));
  }
  return { changedLocal, needsPush };
}

export function syncStarredModelsForClient(
  client: QueryClient = localQueryClient,
  options?: { force?: boolean },
): Promise<void> {
  if (typeof localStorage === "undefined") return Promise.resolve();
  const hostId = hostIdForClient(client);
  if (!options?.force && syncedStarredHosts.has(hostId)) {
    return Promise.resolve();
  }
  syncedStarredHosts.add(hostId);
  const startGen = starredMutationGen.get(hostId) ?? 0;
  return clientApi<Record<string, string[]>>(
    client,
    "/settings/starred-models",
    undefined,
    "GET",
  )
    .then((remote) => {
      if ((starredMutationGen.get(hostId) ?? 0) !== startGen) return;
      const { needsPush } = applyRemoteStarredModels(hostId, remote);
      if (needsPush) pushAllStarredModelsToServer(client, hostId);
    })
    .catch(() => {
      if (!options?.force) syncedStarredHosts.delete(hostId);
    });
}

setStarredModelsSyncHandler((client) => {
  void syncStarredModelsForClient(client, { force: true });
});

export function resetStarredModelsSyncStateForTests() {
  syncedStarredHosts.clear();
  starredMutationGen.clear();
  rawCache.clear();
}

export function useStarredModels(provider: string) {
  const queryClient = useQueryClient();
  const hostId = hostIdForClient(queryClient);
  useEffect(() => {
    void syncStarredModelsForClient(queryClient);
  }, [queryClient, hostId]);
  const raw = useStoredPreference(starredModelsKey(provider, hostId));
  const starred = useMemo(() => parseStarredModels(raw), [raw]);
  return {
    starred,
    toggleStar: (model: string) => toggleModelStar(provider, model, queryClient),
  };
}

export function useStarredModelsByProvider(providers: string[]) {
  const queryClient = useQueryClient();
  const hostId = hostIdForClient(queryClient);
  useEffect(() => {
    void syncStarredModelsForClient(queryClient);
  }, [queryClient, hostId]);
  const version = useSyncExternalStore(subscribe, getPreferenceVersion);
  const providersKey = providers.join("\0");
  return useMemo(() => {
    void version;
    const result = new Map<string, Set<string>>();
    if (!providersKey) return result;
    for (const id of providersKey.split("\0")) {
      result.set(
        id,
        parseStarredModels(readStoredRaw(starredModelsKey(id, hostId))),
      );
    }
    return result;
  }, [providersKey, hostId, version]);
}

export function toggleModelStar(
  provider: string,
  model: string,
  client: QueryClient = localQueryClient,
) {
  const hostId = hostIdForClient(client);
  const key = starredModelsKey(provider, hostId);
  const next = parseStarredModels(readStoredRaw(key));
  if (next.has(model)) next.delete(model);
  else next.add(model);
  starredMutationGen.set(hostId, (starredMutationGen.get(hostId) ?? 0) + 1);
  writeStoredRaw(starredModelsMigratedKey(hostId), "1");
  savePreference(key, [...next]);
  pushAllStarredModelsToServer(client, hostId);
}

export function rememberModel(
  agentId: string,
  { provider, model, effort, fast, speed }: Selection,
  fromFavorites?: boolean,
  modelEfforts?: readonly string[],
) {
  const effectiveSpeed = selectionSpeed({ fast, speed });
  updatePreferences(agentId, (previous) => {
    const favoriteSelections = { ...previous.favoriteSelections };
    if (fromFavorites) favoriteSelections[provider] = model;
    else if (fromFavorites === false) delete favoriteSelections[provider];
    const effortHabit =
      effort && isMeaningfulEffortSource(effort, modelEfforts)
        ? {
            effort,
            ...(modelEfforts?.length ? { efforts: [...modelEfforts] } : {}),
          }
        : previous.effortHabit;
    return {
      ...previous,
      provider,
      models: {
        ...previous.models,
        [provider]: withSpeed({ model, effort, fast: false }, effectiveSpeed),
      },
      favoriteSelections,
      effortHabit,
    };
  });
}

export function rememberPermission(
  agentId: string,
  provider: string,
  permission: string,
) {
  updatePreferences(agentId, (previous) => ({
    ...previous,
    permissions: { ...previous.permissions, [provider]: permission },
  }));
}

export function resetModelPreferences(agentId: string) {
  updatePreferences(agentId, (previous) => ({
    ...previous,
    provider: undefined,
    models: {},
    favoriteSelections: undefined,
    effortHabit: undefined,
  }));
}

export function resetPermissionPreference(agentId: string, provider: string) {
  updatePreferences(agentId, (previous) => {
    const permissions = { ...previous.permissions };
    delete permissions[provider];
    return { ...previous, permissions };
  });
}
