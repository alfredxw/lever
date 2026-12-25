import { useCallback, useEffect, useMemo, useState } from "react";
import type { TFunction } from "i18next";
import { LOCAL_HOST_ID, type HostId, type HostRuntime } from "@/api/hostContext";
import {
  computeHostScope,
  excludeAllExcept,
  parseStringList,
  toggleHostExclusion,
} from "./hostScopeLogic";

const SCOPE_SYNC_EVENT = "lever:host-scope-sync";

function readExcluded(storageKey: string): string[] {
  try {
    return parseStringList(localStorage.getItem(storageKey));
  } catch {
    return [];
  }
}

function writeExcluded(storageKey: string, ids: readonly string[]) {
  try {
    if (ids.length === 0) {
      localStorage.removeItem(storageKey);
    } else {
      localStorage.setItem(storageKey, JSON.stringify(ids));
    }
    window.dispatchEvent(
      new CustomEvent(SCOPE_SYNC_EVENT, { detail: storageKey }),
    );
  } catch {
    // Ignore storage quota / private-mode write errors.
  }
}

export function hostDisplayName(
  host: Pick<HostRuntime, "id" | "isRemote" | "node">,
  t: TFunction,
): string {
  if (!host.isRemote || host.id === LOCAL_HOST_ID) {
    return t("common.local");
  }
  return host.node?.name?.trim() || host.id;
}

export interface HostScopeController {
  readonly hosts: readonly HostRuntime[];
  readonly activeHosts: readonly HostRuntime[];
  readonly activeHostIds: ReadonlySet<HostId>;
  readonly excludedIds: readonly string[];
  readonly isFiltered: boolean;
  readonly hasMultipleHosts: boolean;
  readonly singleActiveHost: HostRuntime | undefined;
  readonly isIncluded: (hostId: HostId) => boolean;
  readonly toggleHost: (hostId: HostId) => void;
  readonly selectOnly: (hostId: HostId) => void;
  readonly selectAll: () => void;
}

export function useHostScope(
  storageKey: string,
  hosts: readonly HostRuntime[],
): HostScopeController {
  const [excludedIds, setExcludedIds] = useState<string[]>(() =>
    readExcluded(storageKey),
  );

  useEffect(() => {
    setExcludedIds(readExcluded(storageKey));
    const onSync = (event: Event) => {
      if ((event as CustomEvent<string>).detail === storageKey) {
        setExcludedIds(readExcluded(storageKey));
      }
    };
    const onStorage = (event: StorageEvent) => {
      if (event.storageArea === localStorage && event.key === storageKey) {
        setExcludedIds(readExcluded(storageKey));
      }
    };
    window.addEventListener(SCOPE_SYNC_EVENT, onSync);
    window.addEventListener("storage", onStorage);
    return () => {
      window.removeEventListener(SCOPE_SYNC_EVENT, onSync);
      window.removeEventListener("storage", onStorage);
    };
  }, [storageKey]);

  const hostIds = useMemo(() => hosts.map((host) => host.id), [hosts]);
  const projection = useMemo(
    () => computeHostScope(hostIds, excludedIds),
    [hostIds, excludedIds],
  );

  const activeHostIds = useMemo(
    () => new Set<HostId>(projection.includedIds),
    [projection.includedIds],
  );
  const activeHosts = useMemo(
    () => hosts.filter((host) => activeHostIds.has(host.id)),
    [hosts, activeHostIds],
  );
  const singleActiveHost = useMemo(
    () =>
      projection.singleIncludedId
        ? hosts.find((host) => host.id === projection.singleIncludedId)
        : undefined,
    [hosts, projection.singleIncludedId],
  );

  const commit = useCallback(
    (next: string[]) => {
      setExcludedIds(next);
      writeExcluded(storageKey, next);
    },
    [storageKey],
  );

  const toggleHost = useCallback(
    (hostId: HostId) => {
      commit(toggleHostExclusion(hostId, readExcluded(storageKey)));
    },
    [commit, storageKey],
  );

  const selectOnly = useCallback(
    (hostId: HostId) => {
      commit(excludeAllExcept(hostId, hostIds));
    },
    [commit, hostIds],
  );

  const selectAll = useCallback(() => {
    commit([]);
  }, [commit]);

  const isIncluded = useCallback(
    (hostId: HostId) => activeHostIds.has(hostId),
    [activeHostIds],
  );

  const hasMultipleHosts = hosts.length > 1;
  return useMemo(
    () => ({
      hosts,
      activeHosts,
      activeHostIds,
      excludedIds,
      isFiltered: projection.isFiltered,
      hasMultipleHosts,
      singleActiveHost,
      isIncluded,
      toggleHost,
      selectOnly,
      selectAll,
    }),
    [
      hosts,
      activeHosts,
      activeHostIds,
      excludedIds,
      projection.isFiltered,
      hasMultipleHosts,
      singleActiveHost,
      isIncluded,
      toggleHost,
      selectOnly,
      selectAll,
    ],
  );
}
