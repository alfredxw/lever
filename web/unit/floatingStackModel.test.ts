import assert from "node:assert/strict";
import { describe, it } from "node:test";
import type { AttentionItem } from "../src/features/inbox/attentionModel.ts";
import {
  canQuickActAsyncRow,
  clampDeckIndex,
  filterActiveStackItems,
  getAsyncRowQuickActionKind,
  isBatchCleanableItem,
  isPlainAutomationReportItem,
  isReportOrFailedAutomationItem,
  isRunningBlockerItem,
  partitionTriageItems,
  peekNextStackItem,
  stepDeckIndex,
  toggleRangeSelection,
} from "../src/features/inbox/floatingStackModel.ts";

function makeItem(
  id: string,
  overrides: Partial<AttentionItem> = {},
): AttentionItem {
  return {
    id,
    hostId: "local",
    domain: "agent",
    kind: "approval",
    title: `Item ${id}`,
    subtitle: "",
    agentName: "lever",
    topicTitle: "Topic",
    isRemote: false,
    online: true,
    canControl: true,
    createdAtMs: 1_000,
    ...overrides,
  };
}

describe("floatingStackModel", () => {
  it("filters optimistically dismissed items immediately and applies domain filter", () => {
    const items = [
      makeItem("a1", { domain: "agent", kind: "approval" }),
      makeItem("auto1", { domain: "automation", kind: "automation_run" }),
      makeItem("w1", { domain: "works", kind: "work_item" }),
    ];

    const allActive = filterActiveStackItems(items, new Set(["a1"]), "all");
    assert.deepEqual(
      allActive.map((i) => i.id),
      ["auto1", "w1"],
    );

    const onlyAuto = filterActiveStackItems(
      items,
      new Set(["a1"]),
      "automation",
    );
    assert.deepEqual(
      onlyAuto.map((i) => i.id),
      ["auto1"],
    );
  });

  it("clamps and wraps deck index safely", () => {
    assert.equal(clampDeckIndex(3, 2), 1);
    assert.equal(clampDeckIndex(-1, 2), 0);
    assert.equal(clampDeckIndex(0, 0), 0);

    assert.equal(stepDeckIndex(0, 1, 3), 1);
    assert.equal(stepDeckIndex(2, 1, 3), 0);
    assert.equal(stepDeckIndex(0, -1, 3), 2);
    assert.equal(stepDeckIndex(0, 1, 1), 0);
  });

  it("peeks the next card cyclically and returns undefined for <= 1 item", () => {
    const a = makeItem("a");
    const b = makeItem("b");
    const c = makeItem("c");

    assert.equal(peekNextStackItem([], 0), undefined);
    assert.equal(peekNextStackItem([a], 0), undefined);
    assert.equal(peekNextStackItem([a, b, c], 0)?.id, "b");
    assert.equal(peekNextStackItem([a, b, c], 2)?.id, "a");
  });

  it("classifies blockers and plain automation reports accurately", () => {
    assert.equal(isRunningBlockerItem(makeItem("1", { kind: "approval" })), true);
    assert.equal(isRunningBlockerItem(makeItem("2", { kind: "question" })), true);
    assert.equal(isRunningBlockerItem(makeItem("3", { kind: "script" })), true);
    assert.equal(
      isRunningBlockerItem(
        makeItem("4", { domain: "automation", kind: "automation_run" }),
      ),
      false,
    );

    assert.equal(
      isPlainAutomationReportItem(
        makeItem("r1", {
          domain: "automation",
          kind: "automation_run",
          effectiveStatus: "completed",
        }),
      ),
      true,
    );
    assert.equal(
      isPlainAutomationReportItem(
        makeItem("r2", {
          domain: "automation",
          kind: "automation_run",
          effectiveStatus: "failed",
        }),
      ),
      false,
    );
    assert.equal(
      isPlainAutomationReportItem(
        makeItem("r3", {
          domain: "automation",
          kind: "automation_run",
          linkedIssues: [{ id: "iss-1" } as NonNullable<AttentionItem["issue"]>],
        }),
      ),
      false,
    );
    assert.equal(
      isPlainAutomationReportItem(
        makeItem("r4", {
          domain: "automation",
          kind: "automation_run",
          effectiveStatus: "completed",
          automationRun: {
            id: "ar-4",
            pendingNotificationRunId: "run-4",
          } as NonNullable<AttentionItem["automationRun"]>,
        }),
      ),
      false,
    );
    assert.equal(
      isReportOrFailedAutomationItem(
        makeItem("r5", {
          domain: "automation",
          kind: "automation_run",
          effectiveStatus: "failed",
        }),
      ),
      true,
    );
    // Batch clean protects decision (pendingNotificationRunId) and recovery (failed) items.
    assert.equal(
      isBatchCleanableItem(
        makeItem("b-plain", {
          domain: "automation",
          kind: "automation_run",
          effectiveStatus: "completed",
        }),
      ),
      true,
    );
    assert.equal(
      isBatchCleanableItem(
        makeItem("b-failed", {
          domain: "automation",
          kind: "automation_run",
          effectiveStatus: "failed",
        }),
      ),
      false,
    );
    assert.equal(
      isBatchCleanableItem(
        makeItem("b-notice", {
          domain: "automation",
          kind: "automation_run",
          effectiveStatus: "completed",
          automationRun: {
            id: "ar-notice",
            pendingNotificationRunId: "run-n1",
          } as NonNullable<AttentionItem["automationRun"]>,
        }),
      ),
      false,
    );
  });

  it("partitions blockers vs async items and supports range multi-selection", () => {
    const b1 = makeItem("b1", { domain: "agent", kind: "approval" });
    const a1 = makeItem("a1", { domain: "automation", kind: "automation_run" });
    const w1 = makeItem("w1", { domain: "works", kind: "work_item" });
    const w2 = makeItem("w2", { domain: "works", kind: "work_item", online: false });

    const { blockers, asyncItems } = partitionTriageItems([b1, a1, w1, w2]);
    assert.deepEqual(
      blockers.map((i) => i.id),
      ["b1"],
    );
    assert.deepEqual(
      asyncItems.map((i) => i.id),
      ["a1", "w1", "w2"],
    );
    assert.equal(isBatchCleanableItem(b1), false);
    assert.equal(isBatchCleanableItem(a1), true);
    assert.equal(isBatchCleanableItem(w1), true);
    assert.equal(isBatchCleanableItem(w2), false);

    const ordered = ["a1", "w1", "w3", "w4"];
    const first = toggleRangeSelection({
      selectedIds: new Set(),
      targetId: "a1",
      lastSelectedId: null,
      orderedSelectableIds: ordered,
      shiftKey: false,
    });
    assert.deepEqual([...first.next], ["a1"]);

    const shifted = toggleRangeSelection({
      selectedIds: first.next,
      targetId: "w3",
      lastSelectedId: first.lastSelectedId,
      orderedSelectableIds: ordered,
      shiftKey: true,
    });
    assert.deepEqual([...shifted.next], ["a1", "w1", "w3"]);
  });

  it("decouples single-row quick actions from bulk-clear protection", () => {
    const plain = makeItem("auto-plain", {
      domain: "automation",
      kind: "automation_run",
      effectiveStatus: "completed",
    });
    const pendingDecision = makeItem("auto-decision", {
      domain: "automation",
      kind: "automation_run",
      effectiveStatus: "completed",
      automationRun: {
        id: "ar-dec",
        pendingNotificationRunId: "run-dec",
      } as NonNullable<AttentionItem["automationRun"]>,
    });
    const failed = makeItem("auto-failed", {
      domain: "automation",
      kind: "automation_run",
      effectiveStatus: "failed",
    });
    const linked = makeItem("auto-linked", {
      domain: "automation",
      kind: "automation_run",
      effectiveStatus: "completed",
      linkedIssues: [{ id: "iss-1" } as NonNullable<AttentionItem["issue"]>],
    });
    const work = makeItem("work-1", {
      domain: "works",
      kind: "work_item",
      workReason: "triage",
    });
    const offline = makeItem("auto-offline", {
      domain: "automation",
      kind: "automation_run",
      online: false,
    });
    const readOnly = makeItem("auto-ro", {
      domain: "automation",
      kind: "automation_run",
      canControl: false,
    });
    const blocker = makeItem("req-1", {
      domain: "agent",
      kind: "approval",
    });

    // Protected automations stay excluded from blind bulk-clear, yet support single-row quick dismiss/re-run.
    assert.equal(isBatchCleanableItem(pendingDecision), false);
    assert.equal(isBatchCleanableItem(failed), false);
    assert.equal(canQuickActAsyncRow(pendingDecision), true);
    assert.equal(canQuickActAsyncRow(failed), true);

    assert.equal(getAsyncRowQuickActionKind(plain), "plain_report");
    assert.equal(
      getAsyncRowQuickActionKind(pendingDecision),
      "pending_decision",
    );
    assert.equal(getAsyncRowQuickActionKind(failed), "failed_automation");
    assert.equal(getAsyncRowQuickActionKind(linked), "linked_automation");
    assert.equal(getAsyncRowQuickActionKind(work), "work_item");

    assert.equal(getAsyncRowQuickActionKind(offline), null);
    assert.equal(getAsyncRowQuickActionKind(readOnly), null);
    assert.equal(getAsyncRowQuickActionKind(blocker), null);
  });
});
