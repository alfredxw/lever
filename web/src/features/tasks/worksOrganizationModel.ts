export function togglePinnedId(
  pinnedIds: readonly string[] | undefined,
  id: string,
): string[] {
  const clean = id.trim();
  if (!clean) return [...(pinnedIds ?? [])];
  const current = pinnedIds ?? [];
  if (current.includes(clean)) {
    return current.filter((item) => item !== clean);
  }
  return [clean, ...current];
}

export function sortByPinnedAndOrder<T>(
  items: readonly T[],
  getId: (item: T) => string,
  pinnedIds: readonly string[] | undefined,
  customOrder: readonly string[] | undefined,
  fallbackCompare?: (a: T, b: T) => number,
): T[] {
  const pinRank = new Map<string, number>();
  (pinnedIds ?? []).forEach((id, idx) => {
    if (!pinRank.has(id)) pinRank.set(id, idx);
  });
  const orderRank = new Map<string, number>();
  (customOrder ?? []).forEach((id, idx) => {
    if (!orderRank.has(id)) orderRank.set(id, idx);
  });
  const originalIndex = new Map<T, number>();
  items.forEach((item, idx) => originalIndex.set(item, idx));

  return [...items].sort((a, b) => {
    const aId = getId(a);
    const bId = getId(b);
    const aPin = pinRank.get(aId);
    const bPin = pinRank.get(bId);
    if (aPin !== undefined || bPin !== undefined) {
      if (aPin === undefined) return 1;
      if (bPin === undefined) return -1;
      return aPin - bPin;
    }
    const aOrd = orderRank.get(aId);
    const bOrd = orderRank.get(bId);
    if (aOrd !== undefined || bOrd !== undefined) {
      if (aOrd === undefined) return 1;
      if (bOrd === undefined) return -1;
      return aOrd - bOrd;
    }
    if (fallbackCompare) {
      const cmp = fallbackCompare(a, b);
      if (cmp !== 0) return cmp;
    }
    return (originalIndex.get(a) ?? 0) - (originalIndex.get(b) ?? 0);
  });
}

/**
 * Merges a reordered subsequence of visible IDs back into a persisted full order list
 * while preserving off-screen or filtered IDs in place.
 */
export function mergeSubsequenceOrder(
  baseOrder: readonly string[] | undefined,
  visibleOrderedIds: readonly string[],
  reorderedVisibleIds: readonly string[],
): string[] {
  const visibleSet = new Set(visibleOrderedIds);
  const full: string[] = [];
  const seen = new Set<string>();
  for (const id of visibleOrderedIds) {
    if (!seen.has(id)) {
      seen.add(id);
      full.push(id);
    }
  }
  for (const id of baseOrder ?? []) {
    if (!seen.has(id)) {
      seen.add(id);
      full.push(id);
    }
  }
  let cursor = 0;
  return full.map((id) =>
    visibleSet.has(id) ? (reorderedVisibleIds[cursor++] ?? id) : id,
  );
}

/**
 * Applies a drag reorder inside a single combined list of pinned + unpinned items.
 * Pinned items reorder within `pinnedIds`, unpinned items reorder within `customOrder`,
 * and dragging never unexpectedly pins or unpins an item across the boundary.
 */
export function reorderTieredItems(params: {
  visibleIds: readonly string[];
  activeId: string;
  overId: string;
  pinnedIds: readonly string[] | undefined;
  customOrder: readonly string[] | undefined;
}): { pinnedIds: string[]; customOrder: string[]; changed: boolean } {
  const { visibleIds, activeId, overId, pinnedIds, customOrder } = params;
  const currentPinned = [...(pinnedIds ?? [])];
  const currentOrder = [...(customOrder ?? [])];
  if (activeId === overId) {
    return {
      pinnedIds: currentPinned,
      customOrder: currentOrder,
      changed: false,
    };
  }
  const pinSet = new Set(currentPinned);
  const activePinned = pinSet.has(activeId);
  const overPinned = pinSet.has(overId);

  const tierVisible = visibleIds.filter((id) => pinSet.has(id) === activePinned);
  const from = tierVisible.indexOf(activeId);
  if (from < 0) {
    return {
      pinnedIds: currentPinned,
      customOrder: currentOrder,
      changed: false,
    };
  }

  let to: number;
  if (activePinned === overPinned) {
    to = tierVisible.indexOf(overId);
  } else if (activePinned && !overPinned) {
    to = tierVisible.length - 1;
  } else {
    to = 0;
  }

  if (to < 0 || from === to) {
    return {
      pinnedIds: currentPinned,
      customOrder: currentOrder,
      changed: false,
    };
  }

  const nextTier = [...tierVisible];
  const [moved] = nextTier.splice(from, 1);
  nextTier.splice(to, 0, moved);

  if (activePinned) {
    return {
      pinnedIds: mergeSubsequenceOrder(currentPinned, tierVisible, nextTier),
      customOrder: currentOrder,
      changed: true,
    };
  }
  return {
    pinnedIds: currentPinned,
    customOrder: mergeSubsequenceOrder(currentOrder, tierVisible, nextTier),
    changed: true,
  };
}
