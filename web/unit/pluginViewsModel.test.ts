import assert from "node:assert/strict";
import test from "node:test";
import type { Plugin } from "../src/api/types.gen.ts";
import {
  applyPluginViewBadgeUpdate,
  collectEnabledPluginViews,
  formatPluginViewBadgeCount,
  normalizePluginViewBadge,
  orderPrimaryPluginViews,
  parsePluginPrimaryPage,
  parsePluginViewSetBadgeParams,
  pluginPrimaryPage,
  pluginViewKey,
  prunePluginViewBadges,
  type PluginViewBadge,
} from "../src/features/plugins/views/pluginViewsModel.ts";

function makePlugin(
  id: string,
  enabled: boolean,
  views: NonNullable<Plugin["manifest"]["contributes"]["views"]>,
): Plugin {
  return {
    id,
    enabled,
    installed: true,
    builtin: false,
    revision: 2,
    manifest: {
      manifestVersion: 1,
      id: `example.${id}`,
      name: `Plugin ${id}`,
      version: "1.0.0",
      contributes: {
        providers: [],
        views,
      },
    },
  };
}

test("collectEnabledPluginViews separates primary and workspaceTab views and skips disabled plugins", () => {
  const plugins: Plugin[] = [
    makePlugin("p1", true, [
      { id: "desk", title: "Desk", surface: "primary", entry: "ui/desk.html" },
      {
        id: "kit",
        title: "Kit",
        surface: "workspaceTab",
        entry: "ui/kit.html",
      },
    ]),
    makePlugin("p2", false, [
      {
        id: "hidden",
        title: "Hidden",
        surface: "primary",
        entry: "ui/hidden.html",
      },
    ]),
  ];

  const result = collectEnabledPluginViews(plugins);
  assert.equal(result.all.length, 2);
  assert.equal(result.primary.length, 1);
  assert.equal(result.workspaceTabs.length, 1);
  assert.equal(result.primary[0].key, pluginViewKey("p1", "desk"));
  assert.equal(result.workspaceTabs[0].key, pluginViewKey("p1", "kit"));
  assert.equal(result.byKey.has(pluginViewKey("p2", "hidden")), false);
});

test("orderPrimaryPluginViews auto-pins newly installed views, respects unpin and custom order", () => {
  const collected = collectEnabledPluginViews([
    makePlugin("a", true, [
      { id: "one", title: "One", surface: "primary", entry: "ui/1.html" },
    ]),
    makePlugin("b", true, [
      { id: "two", title: "Two", surface: "primary", entry: "ui/2.html" },
    ]),
    makePlugin("c", true, [
      { id: "three", title: "Three", surface: "primary", entry: "ui/3.html" },
    ]),
  ]);

  const defaultResult = orderPrimaryPluginViews(collected.primary, [], []);
  assert.deepEqual(
    defaultResult.pinned.map((item) => item.key),
    ["a:one", "b:two", "c:three"],
  );
  assert.equal(defaultResult.unpinnedViews.length, 0);

  const customResult = orderPrimaryPluginViews(
    collected.primary,
    ["c:three", "a:one"],
    ["b:two"],
  );
  assert.deepEqual(
    customResult.pinned.map((item) => item.key),
    ["c:three", "a:one"],
  );
  assert.deepEqual(
    customResult.unpinnedViews.map((item) => item.key),
    ["b:two"],
  );
});

test("pluginPrimaryPage and parsePluginPrimaryPage round-trip cleanly", () => {
  const page = pluginPrimaryPage("inst-1", "desk.main");
  assert.equal(page, "plugin:inst-1:desk.main");
  assert.deepEqual(parsePluginPrimaryPage(page), {
    pluginId: "inst-1",
    viewId: "desk.main",
    key: "inst-1:desk.main",
  });
  assert.equal(parsePluginPrimaryPage("agents"), null);
  assert.equal(parsePluginPrimaryPage("plugin:missing"), null);
});

test("normalizePluginViewBadge and parsePluginViewSetBadgeParams validate tones, counts, and clear conditions", () => {
  assert.equal(normalizePluginViewBadge(null), null);
  assert.equal(normalizePluginViewBadge(undefined), null);
  assert.equal(normalizePluginViewBadge({}), null);
  assert.equal(normalizePluginViewBadge({ count: 0 }), null);
  assert.equal(normalizePluginViewBadge({ count: 0, tone: "danger" }), null);
  assert.equal(normalizePluginViewBadge({ count: -3, tone: "attention" }), null);
  assert.equal(normalizePluginViewBadge({ count: Number.NaN }), null);

  assert.deepEqual(normalizePluginViewBadge({ count: 4 }), {
    count: 4,
    tone: "neutral",
  });
  assert.deepEqual(normalizePluginViewBadge({ count: 7.9, tone: "attention" }), {
    count: 7,
    tone: "attention",
  });
  assert.deepEqual(normalizePluginViewBadge({ count: 2, tone: "invalid" }), {
    count: 2,
    tone: "neutral",
  });
  assert.deepEqual(normalizePluginViewBadge({ tone: "positive" }), {
    tone: "positive",
  });

  // Bridge wrapper `{ badge }` and direct params both normalize cleanly
  assert.deepEqual(
    parsePluginViewSetBadgeParams({ badge: { count: 12, tone: "danger" } }),
    { count: 12, tone: "danger" },
  );
  assert.equal(parsePluginViewSetBadgeParams({ badge: null }), null);
  assert.deepEqual(
    parsePluginViewSetBadgeParams({ count: 3, tone: "attention" }),
    { count: 3, tone: "attention" },
  );

  assert.equal(formatPluginViewBadgeCount(undefined), "");
  assert.equal(formatPluginViewBadgeCount(0), "");
  assert.equal(formatPluginViewBadgeCount(9), "9");
  assert.equal(formatPluginViewBadgeCount(99), "99");
  assert.equal(formatPluginViewBadgeCount(100), "99+");
});

test("applyPluginViewBadgeUpdate and prunePluginViewBadges manage lifecycle cleanup", () => {
  const initial = new Map<string, PluginViewBadge>();

  // Clearing an absent key preserves map reference
  assert.equal(applyPluginViewBadgeUpdate(initial, "p1:desk", null), initial);

  const withOne = applyPluginViewBadgeUpdate(initial, "p1:desk", {
    count: 5,
    tone: "attention",
  });
  assert.deepEqual(withOne.get("p1:desk"), { count: 5, tone: "attention" });

  // Identical update preserves map reference
  assert.equal(
    applyPluginViewBadgeUpdate(withOne, "p1:desk", {
      count: 5,
      tone: "attention",
    }),
    withOne,
  );

  const withTwo = applyPluginViewBadgeUpdate(withOne, "p2:mr", {
    count: 2,
    tone: "danger",
  });
  assert.equal(withTwo.size, 2);

  // Disabling or uninstalling p2 prunes its badge while keeping p1
  const pruned = prunePluginViewBadges(withTwo, new Set(["p1:desk"]));
  assert.equal(pruned.size, 1);
  assert.equal(pruned.has("p2:mr"), false);
  assert.deepEqual(pruned.get("p1:desk"), { count: 5, tone: "attention" });

  // Pruning when all keys are valid preserves reference
  assert.equal(prunePluginViewBadges(pruned, new Set(["p1:desk"])), pruned);

  // Explicit null clears remaining badge
  const cleared = applyPluginViewBadgeUpdate(pruned, "p1:desk", null);
  assert.equal(cleared.size, 0);
});
