export function parseStringList(raw: string | null): string[] {
  if (!raw) return [];
  try {
    const parsed: unknown = JSON.parse(raw);
    if (!Array.isArray(parsed)) return [];
    const seen = new Set<string>();
    const out: string[] = [];
    for (const item of parsed) {
      if (typeof item === "string" && item.length > 0 && !seen.has(item)) {
        seen.add(item);
        out.push(item);
      }
    }
    return out;
  } catch {
    return [];
  }
}

export function toggleListKey(
  list: readonly string[],
  key: string,
  prepend = false,
): string[] {
  if (list.includes(key)) {
    return list.filter((item) => item !== key);
  }
  return prepend ? [key, ...list] : [...list, key];
}

export function applyDefaultPinnedMigration(
  pinnedKeys: readonly string[],
  hiddenKeys: readonly string[],
  defaultKey: string,
  alreadyMigrated: boolean,
): { readonly pinnedKeys: string[]; readonly changed: boolean } {
  if (
    alreadyMigrated ||
    !defaultKey ||
    pinnedKeys.includes(defaultKey) ||
    hiddenKeys.includes(defaultKey)
  ) {
    return { pinnedKeys: [...pinnedKeys], changed: false };
  }
  return { pinnedKeys: [defaultKey, ...pinnedKeys], changed: true };
}

export interface HostScopeProjection {
  readonly includedIds: string[];
  readonly excludedSet: ReadonlySet<string>;
  readonly isFiltered: boolean;
  readonly singleIncludedId: string | undefined;
}

export function computeHostScope(
  hostIds: readonly string[],
  excludedIds: readonly string[],
): HostScopeProjection {
  const excludedSet = new Set(excludedIds);
  const includedIds: string[] = [];
  let hasExcludedVisibleHost = false;
  for (const id of hostIds) {
    if (excludedSet.has(id)) {
      hasExcludedVisibleHost = true;
    } else {
      includedIds.push(id);
    }
  }
  return {
    includedIds,
    excludedSet,
    isFiltered: hostIds.length > 1 && hasExcludedVisibleHost,
    singleIncludedId:
      hostIds.length > 1 && includedIds.length === 1
        ? includedIds[0]
        : undefined,
  };
}

export function toggleHostExclusion(
  hostId: string,
  excludedIds: readonly string[],
): string[] {
  return toggleListKey(excludedIds, hostId);
}

export function excludeAllExcept(
  targetHostId: string,
  allHostIds: readonly string[],
): string[] {
  return allHostIds.filter((id) => id !== targetHostId);
}

export interface SidebarAgentLike {
  readonly key: string;
  readonly hostId: string;
  readonly agent: { readonly archived?: boolean };
}

export function partitionSidebarAgents<T extends SidebarAgentLike>(
  rows: readonly T[],
  options: {
    readonly includedHostIds: ReadonlySet<string>;
    readonly hiddenKeys: ReadonlySet<string>;
    readonly pinnedKeys: ReadonlySet<string>;
    readonly pinnedOnly: boolean;
  },
): {
  readonly visibleRows: T[];
  readonly hiddenRows: T[];
  readonly pinnedCount: number;
} {
  const inScope: T[] = [];
  const hiddenRows: T[] = [];
  let pinnedCount = 0;

  for (const row of rows) {
    if (row.agent.archived) continue;
    if (!options.includedHostIds.has(row.hostId)) continue;
    if (options.hiddenKeys.has(row.key)) {
      hiddenRows.push(row);
      continue;
    }
    if (options.pinnedKeys.has(row.key)) pinnedCount += 1;
    inScope.push(row);
  }

  const visibleRows =
    options.pinnedOnly && pinnedCount > 0
      ? inScope.filter((row) => options.pinnedKeys.has(row.key))
      : inScope;

  return { visibleRows, hiddenRows, pinnedCount };
}

export type AgentDirectorySort = "recent" | "name" | "manual";

export interface SortableAgentDirectoryRow {
  readonly key: string;
  readonly lastActivity: number;
  readonly agent: {
    readonly name: string;
    readonly createdAt?: string;
  };
  readonly node?: {
    readonly name?: string;
  };
}

/**
 * Sorts Agent sidebar rows with pinned Agents always placed first in pin order,
 * followed by unpinned Agents ordered by the active sort mode (manual / name / recent).
 */
export function sortAgentDirectoryRows<T extends SortableAgentDirectoryRow>(
  rows: readonly T[],
  options: {
    readonly sort: AgentDirectorySort;
    readonly pinnedKeys: readonly string[];
    readonly manualOrder: readonly string[];
    readonly compareText: (a: string, b: string) => number;
  },
): T[] {
  const { sort, pinnedKeys, manualOrder, compareText } = options;
  const pinRank = new Map<string, number>();
  pinnedKeys.forEach((key, index) => {
    if (!pinRank.has(key)) pinRank.set(key, index);
  });
  const positions = new Map<string, number>();
  manualOrder.forEach((key, index) => {
    if (!positions.has(key)) positions.set(key, index);
  });
  const fallbackPosition = manualOrder.length;

  return [...rows].sort((a, b) => {
    const aPin = pinRank.get(a.key);
    const bPin = pinRank.get(b.key);
    if (aPin !== undefined || bPin !== undefined) {
      if (aPin === undefined) return 1;
      if (bPin === undefined) return -1;
      return aPin - bPin;
    }
    if (sort === "manual") {
      return (
        (positions.get(a.key) ?? fallbackPosition) -
          (positions.get(b.key) ?? fallbackPosition) ||
        (a.agent.createdAt ?? "").localeCompare(b.agent.createdAt ?? "")
      );
    }
    return sort === "name"
      ? compareText(a.agent.name, b.agent.name) ||
          compareText(a.node?.name ?? "", b.node?.name ?? "")
      : b.lastActivity - a.lastActivity ||
          compareText(a.agent.name, b.agent.name);
  });
}
