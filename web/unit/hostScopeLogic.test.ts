import assert from "node:assert/strict";
import test from "node:test";
import {
  applyDefaultPinnedMigration,
  computeHostScope,
  excludeAllExcept,
  parseStringList,
  partitionSidebarAgents,
  sortAgentDirectoryRows,
  toggleHostExclusion,
  toggleListKey,
} from "../src/features/nodes/hostScopeLogic.ts";

test("parseStringList deduplicates and ignores invalid JSON or non-strings", () => {
  assert.deepEqual(parseStringList(null), []);
  assert.deepEqual(parseStringList("not-json"), []);
  assert.deepEqual(parseStringList('{"a":1}'), []);
  assert.deepEqual(
    parseStringList(JSON.stringify(["a", "", 42, "b", "a", null, "c"])),
    ["a", "b", "c"],
  );
});

test("toggleListKey toggles membership and respects prepend", () => {
  assert.deepEqual(toggleListKey(["a", "b"], "c"), ["a", "b", "c"]);
  assert.deepEqual(toggleListKey(["a", "b"], "c", true), ["c", "a", "b"]);
  assert.deepEqual(toggleListKey(["a", "b", "c"], "b"), ["a", "c"]);
});

test("computeHostScope auto-includes newly connected hosts and ignores stale exclusions", () => {
  // Excluding dev-b leaves local + dev-a included; newly added dev-c appears automatically.
  const scope = computeHostScope(["local", "dev-a", "dev-b", "dev-c"], [
    "dev-b",
    "stale-offline-device",
  ]);
  assert.deepEqual(scope.includedIds, ["local", "dev-a", "dev-c"]);
  assert.equal(scope.isFiltered, true);
  assert.equal(scope.singleIncludedId, undefined);

  // Stale excluded IDs alone do not mark active scope as filtered.
  const clean = computeHostScope(["local", "dev-a"], ["removed-device"]);
  assert.deepEqual(clean.includedIds, ["local", "dev-a"]);
  assert.equal(clean.isFiltered, false);
  assert.equal(clean.singleIncludedId, undefined);

  // Local-only mode yields singleIncludedId.
  const localOnlyExcluded = excludeAllExcept("local", [
    "local",
    "dev-a",
    "dev-b",
  ]);
  const localOnly = computeHostScope(
    ["local", "dev-a", "dev-b"],
    localOnlyExcluded,
  );
  assert.deepEqual(localOnly.includedIds, ["local"]);
  assert.equal(localOnly.isFiltered, true);
  assert.equal(localOnly.singleIncludedId, "local");

  // Single host is never marked filtered even if an exclusion existed.
  const single = computeHostScope(["local"], ["local"]);
  assert.deepEqual(single.includedIds, []);
  assert.equal(single.isFiltered, false);
  assert.equal(single.singleIncludedId, undefined);
});

test("toggleHostExclusion adds and removes hosts cleanly", () => {
  const afterExclude = toggleHostExclusion("dev-a", []);
  assert.deepEqual(afterExclude, ["dev-a"]);
  const afterReinclude = toggleHostExclusion("dev-a", afterExclude);
  assert.deepEqual(afterReinclude, []);
});

test("partitionSidebarAgents filters device scope, separates hidden agents, and applies pinnedOnly", () => {
  const rows = [
    { key: "local:a1", hostId: "local", agent: { archived: false } },
    { key: "local:a2", hostId: "local", agent: { archived: false } },
    { key: "local:a3", hostId: "local", agent: { archived: true } },
    { key: "dev-a:b1", hostId: "dev-a", agent: { archived: false } },
    { key: "dev-b:c1", hostId: "dev-b", agent: { archived: false } },
  ];

  const base = partitionSidebarAgents(rows, {
    includedHostIds: new Set(["local", "dev-a"]),
    hiddenKeys: new Set(["local:a2"]),
    pinnedKeys: new Set(["local:a1", "local:a2"]),
    pinnedOnly: false,
  });

  assert.deepEqual(
    base.visibleRows.map((r) => r.key),
    ["local:a1", "dev-a:b1"],
  );
  assert.deepEqual(
    base.hiddenRows.map((r) => r.key),
    ["local:a2"],
  );
  // local:a2 is hidden so only local:a1 counts as a visible pinned agent.
  assert.equal(base.pinnedCount, 1);

  const pinnedOnly = partitionSidebarAgents(rows, {
    includedHostIds: new Set(["local", "dev-a"]),
    hiddenKeys: new Set(["local:a2"]),
    pinnedKeys: new Set(["local:a1"]),
    pinnedOnly: true,
  });
  assert.deepEqual(
    pinnedOnly.visibleRows.map((r) => r.key),
    ["local:a1"],
  );
  assert.deepEqual(
    pinnedOnly.hiddenRows.map((r) => r.key),
    ["local:a2"],
  );

  // When pinnedOnly is enabled but no visible agents are pinned in scope, show all visible agents.
  const pinnedFallback = partitionSidebarAgents(rows, {
    includedHostIds: new Set(["dev-a"]),
    hiddenKeys: new Set(),
    pinnedKeys: new Set(["local:a1"]),
    pinnedOnly: true,
  });
  assert.deepEqual(
    pinnedFallback.visibleRows.map((r) => r.key),
    ["dev-a:b1"],
  );
  assert.equal(pinnedFallback.pinnedCount, 0);
});

test("applyDefaultPinnedMigration pins Master once on first run and respects unpin or hide afterwards", () => {
  const firstRun = applyDefaultPinnedMigration(
    ["local:worker"],
    [],
    "local:master",
    false,
  );
  assert.equal(firstRun.changed, true);
  assert.deepEqual(firstRun.pinnedKeys, ["local:master", "local:worker"]);

  // After migration flag is set, unpinning Master is respected permanently.
  const afterUnpin = applyDefaultPinnedMigration(
    ["local:worker"],
    [],
    "local:master",
    true,
  );
  assert.equal(afterUnpin.changed, false);
  assert.deepEqual(afterUnpin.pinnedKeys, ["local:worker"]);

  // Hidden Master is never force-pinned.
  const hiddenMaster = applyDefaultPinnedMigration(
    [],
    ["local:master"],
    "local:master",
    false,
  );
  assert.equal(hiddenMaster.changed, false);
  assert.deepEqual(hiddenMaster.pinnedKeys, []);

  // Already pinned Master is not duplicated.
  const alreadyPinned = applyDefaultPinnedMigration(
    ["local:master"],
    [],
    "local:master",
    false,
  );
  assert.equal(alreadyPinned.changed, false);
  assert.deepEqual(alreadyPinned.pinnedKeys, ["local:master"]);
});

test("sortAgentDirectoryRows keeps pinned Agents at the top across manual, name, and recent sorts", () => {
  const rows = [
    {
      key: "notes",
      lastActivity: 500,
      agent: { name: "Notes", createdAt: "2026-01-01T00:00:00Z" },
    },
    {
      key: "master",
      lastActivity: 100,
      agent: { name: "Master", createdAt: "2026-01-02T00:00:00Z" },
    },
    {
      key: "colab",
      lastActivity: 300,
      agent: { name: "Colab", createdAt: "2026-01-03T00:00:00Z" },
    },
  ];
  const compareText = (a: string, b: string) => a.localeCompare(b);

  // Manual sort still places pinned Agents first in pin order, then unpinned in manual order.
  assert.deepEqual(
    sortAgentDirectoryRows(rows, {
      sort: "manual",
      pinnedKeys: ["colab", "master"],
      manualOrder: ["notes", "master", "colab"],
      compareText,
    }).map((r) => r.key),
    ["colab", "master", "notes"],
  );

  // Single pinned Master overrides manual order where Notes came earlier.
  assert.deepEqual(
    sortAgentDirectoryRows(rows, {
      sort: "manual",
      pinnedKeys: ["master"],
      manualOrder: ["notes", "master", "colab"],
      compareText,
    }).map((r) => r.key),
    ["master", "notes", "colab"],
  );

  // Recent sort keeps pinned Agents at top in pin order, followed by recent activity.
  assert.deepEqual(
    sortAgentDirectoryRows(rows, {
      sort: "recent",
      pinnedKeys: ["master"],
      manualOrder: [],
      compareText,
    }).map((r) => r.key),
    ["master", "notes", "colab"],
  );

  // Name sort keeps pinned Agents at top in pin order, followed by alphabetical order.
  assert.deepEqual(
    sortAgentDirectoryRows(rows, {
      sort: "name",
      pinnedKeys: ["master"],
      manualOrder: [],
      compareText,
    }).map((r) => r.key),
    ["master", "colab", "notes"],
  );
});
