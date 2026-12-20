import assert from "node:assert/strict";
import { describe, it } from "node:test";
import {
  reorderTieredItems,
  sortByPinnedAndOrder,
  togglePinnedId,
} from "../src/features/tasks/worksOrganizationModel.ts";

describe("worksOrganization helpers", () => {
  it("places pinned items first in pinned order, then custom order, then fallback", () => {
    const items = [
      { id: "a", name: "Alpha" },
      { id: "b", name: "Beta" },
      { id: "c", name: "Gamma" },
      { id: "d", name: "Delta" },
      { id: "e", name: "Epsilon" },
    ];
    const sorted = sortByPinnedAndOrder(
      items,
      (x) => x.id,
      ["d", "b"],
      ["e", "a"],
      (x, y) => x.name.localeCompare(y.name),
    );
    assert.deepEqual(
      sorted.map((x) => x.id),
      ["d", "b", "e", "a", "c"],
    );
  });

  it("toggles pin by inserting newly pinned item at front and removing existing", () => {
    assert.deepEqual(togglePinnedId(["b", "c"], "a"), ["a", "b", "c"]);
    assert.deepEqual(togglePinnedId(["a", "b", "c"], "b"), ["a", "c"]);
  });

  it("reorders pinned and unpinned items independently without crossing tiers", () => {
    const visible = ["p1", "p2", "u1", "u2", "u3"];

    // Reorder inside pinned tier
    const r1 = reorderTieredItems({
      visibleIds: visible,
      activeId: "p2",
      overId: "p1",
      pinnedIds: ["p1", "p2", "offscreen-p"],
      customOrder: ["u1", "u2", "u3"],
    });
    assert.equal(r1.changed, true);
    assert.deepEqual(r1.pinnedIds, ["p2", "p1", "offscreen-p"]);
    assert.deepEqual(r1.customOrder, ["u1", "u2", "u3"]);

    // Reorder inside unpinned tier
    const r2 = reorderTieredItems({
      visibleIds: visible,
      activeId: "u3",
      overId: "u1",
      pinnedIds: ["p1", "p2"],
      customOrder: ["u1", "u2", "u3", "offscreen-u"],
    });
    assert.equal(r2.changed, true);
    assert.deepEqual(r2.pinnedIds, ["p1", "p2"]);
    assert.deepEqual(r2.customOrder, ["u3", "u1", "u2", "offscreen-u"]);

    // Dragging an unpinned item over a pinned item clamps to top of unpinned tier
    const r3 = reorderTieredItems({
      visibleIds: visible,
      activeId: "u3",
      overId: "p1",
      pinnedIds: ["p1", "p2"],
      customOrder: ["u1", "u2", "u3"],
    });
    assert.equal(r3.changed, true);
    assert.deepEqual(r3.pinnedIds, ["p1", "p2"]);
    assert.deepEqual(r3.customOrder, ["u3", "u1", "u2"]);
  });
});
