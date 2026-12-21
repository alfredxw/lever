import type { Plugin, PluginContributions } from "@/api/types.gen";

export type PluginSignalTone =
  | "muted"
  | "positive"
  | "attention"
  | "running"
  | "error";

/**
 * Group display order prioritized by how often users configure each kind on the
 * Plugins page: messaging channels (only home) and custom views first; runtimes
 * last because they are numerous and already have a dedicated Settings entry.
 */
export const PLUGIN_KIND_ORDER = [
  "channels",
  "views",
  "taskSources",
  "eventSources",
  "resourceSources",
  "gitForges",
  "providers",
] as const satisfies readonly (keyof PluginContributions)[];

export type PluginKindId = (typeof PLUGIN_KIND_ORDER)[number];
export type PluginGroupId = PluginKindId | "other";

const validGroupIds: ReadonlySet<string> = new Set<PluginGroupId>([
  ...PLUGIN_KIND_ORDER,
  "other",
]);

export const COLLAPSED_PLUGIN_GROUPS_STORAGE_KEY =
  "lever:plugins:collapsed-groups";

export function pluginPrimaryKind(plugin: Plugin): PluginGroupId {
  return (
    PLUGIN_KIND_ORDER.find(
      (kind) => plugin.manifest.contributes[kind]?.length,
    ) ?? "other"
  );
}

/**
 * Operational sort priority within a plugin group:
 * 0: enabled with error (broken connection / detection failure)
 * 1: enabled and active (online / connecting / detected)
 * 2: enabled and needs setup / attention
 * 3: enabled with neutral status
 * 4: disabled
 */
export function pluginSortRank(
  plugin: Pick<Plugin, "enabled">,
  tone?: PluginSignalTone,
): number {
  if (!plugin.enabled) return 4;
  switch (tone) {
    case "error":
      return 0;
    case "positive":
    case "running":
      return 1;
    case "attention":
      return 2;
    default:
      return 3;
  }
}

export function comparePlugins(
  a: Plugin,
  b: Plugin,
  options: {
    nameOf: (plugin: Plugin) => string;
    toneOf?: (plugin: Plugin) => PluginSignalTone;
    locale?: string;
  },
): number {
  const rankDiff =
    pluginSortRank(a, options.toneOf?.(a)) -
    pluginSortRank(b, options.toneOf?.(b));
  if (rankDiff !== 0) return rankDiff;
  return options
    .nameOf(a)
    .localeCompare(options.nameOf(b), options.locale);
}

export function groupAlertTone(
  entries: readonly Plugin[],
  toneOf: (plugin: Plugin) => PluginSignalTone,
): "error" | undefined {
  return entries.some((entry) => entry.enabled && toneOf(entry) === "error")
    ? "error"
    : undefined;
}

export function readCollapsedPluginGroups(
  raw: string | null,
): Set<PluginGroupId> {
  if (!raw) return new Set();
  try {
    const parsed: unknown = JSON.parse(raw);
    if (!Array.isArray(parsed)) return new Set();
    const out = new Set<PluginGroupId>();
    for (const item of parsed) {
      if (typeof item === "string" && validGroupIds.has(item)) {
        out.add(item as PluginGroupId);
      }
    }
    return out;
  } catch {
    return new Set();
  }
}

export function serializeCollapsedPluginGroups(
  collapsed: ReadonlySet<PluginGroupId>,
): string | null {
  if (collapsed.size === 0) return null;
  return JSON.stringify([...collapsed].sort());
}

export function isPluginGroupExpanded(
  groupId: PluginGroupId,
  collapsed: ReadonlySet<PluginGroupId>,
  searching: boolean,
  searchCollapsed?: ReadonlySet<PluginGroupId>,
): boolean {
  if (searching) return !searchCollapsed?.has(groupId);
  return !collapsed.has(groupId);
}
