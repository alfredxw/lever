import assert from "node:assert/strict";
import test from "node:test";
import type { Plugin, PluginContributions } from "../src/api/types.gen.ts";
import {
  PLUGIN_KIND_ORDER,
  comparePlugins,
  groupAlertTone,
  isPluginGroupExpanded,
  pluginPrimaryKind,
  pluginSortRank,
  readCollapsedPluginGroups,
  serializeCollapsedPluginGroups,
  type PluginSignalTone,
} from "../src/features/plugins/pluginGroupsModel.ts";

function makePlugin(
  id: string,
  name: string,
  contributes: PluginContributions,
  enabled = true,
): Plugin {
  return {
    id,
    enabled,
    installed: true,
    builtin: true,
    revision: 1,
    manifest: {
      manifestVersion: 1,
      id,
      name,
      version: "1.0.0",
      contributes,
    },
  };
}

test("PLUGIN_KIND_ORDER places channels first and providers last", () => {
  assert.deepEqual(PLUGIN_KIND_ORDER, [
    "channels",
    "views",
    "taskSources",
    "eventSources",
    "resourceSources",
    "gitForges",
    "providers",
  ]);
});

test("pluginPrimaryKind follows display priority for multi-contribution plugins", () => {
  const hybrid = makePlugin("hybrid", "Hybrid", {
    providers: [{ id: "p", name: "P", driver: "acp", command: "", args: [] }],
    channels: [{ id: "c", name: "C" }],
    taskSources: [{ id: "t", name: "T" }],
  });
  assert.equal(pluginPrimaryKind(hybrid), "channels");

  const forgeOnly = makePlugin("codebase", "Codebase", {
    providers: [],
    gitForges: [
      {
        id: "codebase",
        name: "Codebase",
        driver: "forge-stdio-v1",
        command: "bin/forge",
        hosts: ["code.example.org"],
        kind: "gitlab",
      },
    ],
  });
  assert.equal(pluginPrimaryKind(forgeOnly), "gitForges");

  const empty = makePlugin("empty", "Empty", { providers: [] });
  assert.equal(pluginPrimaryKind(empty), "other");
});

test("comparePlugins sorts by operational status before name", () => {
  const plugins = [
    makePlugin("disabled-a", "Alpha", { providers: [] }, false),
    makePlugin("muted-a", "Beta", { providers: [] }, true),
    makePlugin("attention-a", "Gamma", { providers: [] }, true),
    makePlugin("positive-z", "Zeta", { providers: [] }, true),
    makePlugin("positive-a", "Delta", { providers: [] }, true),
    makePlugin("running-b", "Epsilon", { providers: [] }, true),
    makePlugin("error-z", "Omega", { providers: [] }, true),
    makePlugin("disabled-error", "BrokenOff", { providers: [] }, false),
  ];

  const tones = new Map<string, PluginSignalTone>([
    ["disabled-a", "muted"],
    ["muted-a", "muted"],
    ["attention-a", "attention"],
    ["positive-z", "positive"],
    ["positive-a", "positive"],
    ["running-b", "running"],
    ["error-z", "error"],
    ["disabled-error", "error"],
  ]);

  assert.equal(pluginSortRank({ enabled: false }, "error"), 4);

  const sorted = [...plugins].sort((a, b) =>
    comparePlugins(a, b, {
      nameOf: (p) => p.manifest.name,
      toneOf: (p) => tones.get(p.id) ?? "muted",
      locale: "en-US",
    }),
  );

  assert.deepEqual(
    sorted.map((p) => p.id),
    [
      "error-z",
      "positive-a",
      "running-b",
      "positive-z",
      "attention-a",
      "muted-a",
      "disabled-a",
      "disabled-error",
    ],
  );
});

test("groupAlertTone only reports errors from enabled plugins", () => {
  const disabledErr = makePlugin("off", "Off", { providers: [] }, false);
  const attn = makePlugin("attn", "Attn", { providers: [] }, true);
  const activeErr = makePlugin("err", "Err", { providers: [] }, true);

  const tones = new Map<string, PluginSignalTone>([
    ["off", "error"],
    ["attn", "attention"],
    ["err", "error"],
  ]);
  const toneOf = (p: Plugin) => tones.get(p.id) ?? "muted";

  assert.equal(groupAlertTone([disabledErr, attn], toneOf), undefined);
  assert.equal(groupAlertTone([disabledErr, attn, activeErr], toneOf), "error");
});

test("collapsed plugin groups serialize and parse safely", () => {
  assert.deepEqual([...readCollapsedPluginGroups(null)], []);
  assert.deepEqual([...readCollapsedPluginGroups("not-json")], []);
  assert.deepEqual([...readCollapsedPluginGroups('{"providers":true}')], []);
  assert.deepEqual(
    [...readCollapsedPluginGroups('["providers","unknown",123,"channels"]')],
    ["providers", "channels"],
  );

  assert.equal(serializeCollapsedPluginGroups(new Set()), null);
  assert.equal(
    serializeCollapsedPluginGroups(new Set(["providers", "channels"])),
    '["channels","providers"]',
  );
});

test("isPluginGroupExpanded auto-expands during search without mutating persisted state", () => {
  const collapsed = new Set<"providers">(["providers"]);
  assert.equal(isPluginGroupExpanded("providers", collapsed, false), false);
  assert.equal(isPluginGroupExpanded("channels", collapsed, false), true);
  assert.equal(isPluginGroupExpanded("providers", collapsed, true), true);
  assert.equal(
    isPluginGroupExpanded("providers", collapsed, true, new Set(["providers"])),
    false,
  );
});
