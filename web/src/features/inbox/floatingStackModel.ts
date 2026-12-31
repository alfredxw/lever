import {
  bindingModeOfAttentionItem,
  type AttentionDomain,
  type AttentionItem,
} from "./attentionModel.ts";

export type DeckMode = "focused" | "expanded" | "minimized";
export type DomainFilter = "all" | AttentionDomain;

export function isRunningBlockerItem(item: AttentionItem): boolean {
  return (
    item.kind === "approval" ||
    item.kind === "question" ||
    item.kind === "script" ||
    item.kind === "pr_watch"
  );
}

export type AsyncRowQuickActionKind =
  | "plain_report"
  | "pending_decision"
  | "failed_automation"
  | "linked_automation"
  | "work_item";

export function isBatchCleanableItem(item: AttentionItem): boolean {
  const mode = bindingModeOfAttentionItem(item);
  if (mode === "decision" || mode === "recovery") return false;
  return item.online && item.canControl;
}

export function canQuickActAsyncRow(item: AttentionItem): boolean {
  if (isRunningBlockerItem(item)) return false;
  return item.online && item.canControl;
}

export function getAsyncRowQuickActionKind(
  item: AttentionItem,
): AsyncRowQuickActionKind | null {
  if (!canQuickActAsyncRow(item)) return null;
  if (item.kind === "work_item") return "work_item";
  if (item.kind !== "automation_run") return null;
  const mode = bindingModeOfAttentionItem(item);
  if (mode === "decision") return "pending_decision";
  if (mode === "recovery") return "failed_automation";
  if (mode === "board_state") return "linked_automation";
  return "plain_report";
}

export function isPlainAutomationReportItem(item: AttentionItem): boolean {
  if (item.kind !== "automation_run") return false;
  if (item.automationRun?.pendingNotificationRunId) return false;
  const status = item.effectiveStatus || item.automationRun?.status;
  if (status === "failed") return false;
  return (item.linkedIssues?.length ?? 0) === 0;
}

export function isReportOrFailedAutomationItem(item: AttentionItem): boolean {
  if (item.kind !== "automation_run") return false;
  if (item.automationRun?.pendingNotificationRunId) return false;
  return (item.linkedIssues?.length ?? 0) === 0;
}

export function partitionTriageItems(items: readonly AttentionItem[]): {
  blockers: AttentionItem[];
  asyncItems: AttentionItem[];
} {
  const blockers: AttentionItem[] = [];
  const asyncItems: AttentionItem[] = [];
  for (const item of items) {
    if (isRunningBlockerItem(item)) {
      blockers.push(item);
    } else {
      asyncItems.push(item);
    }
  }
  return { blockers, asyncItems };
}

export function toggleRangeSelection(params: {
  selectedIds: ReadonlySet<string>;
  targetId: string;
  lastSelectedId: string | null;
  orderedSelectableIds: readonly string[];
  shiftKey: boolean;
}): { next: Set<string>; lastSelectedId: string } {
  const { selectedIds, targetId, lastSelectedId, orderedSelectableIds, shiftKey } =
    params;
  const next = new Set(selectedIds);
  if (shiftKey && lastSelectedId) {
    const startIdx = orderedSelectableIds.indexOf(lastSelectedId);
    const endIdx = orderedSelectableIds.indexOf(targetId);
    if (startIdx !== -1 && endIdx !== -1) {
      const [lo, hi] = startIdx < endIdx ? [startIdx, endIdx] : [endIdx, startIdx];
      for (let i = lo; i <= hi; i++) {
        next.add(orderedSelectableIds[i]);
      }
      return { next, lastSelectedId: targetId };
    }
  }
  if (next.has(targetId)) {
    next.delete(targetId);
  } else {
    next.add(targetId);
  }
  return { next, lastSelectedId: targetId };
}

export function filterActiveStackItems(
  items: readonly AttentionItem[],
  dismissedIds: ReadonlySet<string>,
  domainFilter: DomainFilter,
): AttentionItem[] {
  const active =
    dismissedIds.size > 0
      ? items.filter((item) => !dismissedIds.has(item.id))
      : [...items];
  if (domainFilter === "all") return active;
  return active.filter((item) => item.domain === domainFilter);
}

export function clampDeckIndex(index: number, length: number): number {
  if (length <= 0) return 0;
  if (index < 0) return 0;
  if (index >= length) return length - 1;
  return index;
}

export function stepDeckIndex(
  current: number,
  delta: number,
  length: number,
): number {
  if (length <= 1) return 0;
  return ((current + delta) % length + length) % length;
}

export function peekNextStackItem(
  items: readonly AttentionItem[],
  activeIndex: number,
): AttentionItem | undefined {
  if (items.length <= 1) return undefined;
  const safeIndex = clampDeckIndex(activeIndex, items.length);
  return items[(safeIndex + 1) % items.length];
}
