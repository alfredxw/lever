import type { AttentionDomain, AttentionItem } from "./attentionModel.ts";

export type DeckMode = "focused" | "expanded" | "minimized";
export type DomainFilter = "all" | AttentionDomain;

export function isRunningBlockerItem(item: AttentionItem): boolean {
  return (
    item.kind === "approval" ||
    item.kind === "question" ||
    item.kind === "script"
  );
}

export function isPlainAutomationReportItem(item: AttentionItem): boolean {
  if (item.kind !== "automation_run") return false;
  const status = item.effectiveStatus || item.automationRun?.status;
  if (status === "failed") return false;
  return (item.linkedIssues?.length ?? 0) === 0;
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
