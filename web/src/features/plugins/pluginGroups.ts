import {
  Bot,
  Database,
  GitPullRequest,
  LayoutGrid,
  MessagesSquare,
  Puzzle,
  Rss,
  Zap,
} from "lucide-react";
import type { TFunction } from "i18next";
import type { Plugin, PluginContributions } from "@/api/types.gen";
import { pluginDescription, pluginName, type PluginSignal } from "./PluginCard";
import {
  PLUGIN_KIND_ORDER,
  comparePlugins,
  pluginPrimaryKind,
  type PluginGroupId,
  type PluginKindId,
} from "./pluginGroupsModel";

export const PLUGIN_KIND_META = {
  channels: { label: "plugins.kind.channels", icon: MessagesSquare },
  views: { label: "plugins.kind.views", icon: LayoutGrid },
  taskSources: { label: "plugins.kind.taskSources", icon: Rss },
  eventSources: { label: "plugins.kind.eventSources", icon: Zap },
  resourceSources: { label: "plugins.kind.resourceSources", icon: Database },
  gitForges: { label: "plugins.kind.gitForges", icon: GitPullRequest },
  providers: { label: "plugins.kind.providers", icon: Bot },
} as const satisfies Record<
  keyof PluginContributions,
  { label: string; icon: typeof Bot }
>;

export function pluginKindLabel(plugin: Plugin) {
  const id = pluginPrimaryKind(plugin);
  return id === "other" ? "plugins.kind.other" : PLUGIN_KIND_META[id].label;
}

export function groupPlugins(
  plugins: Plugin[],
  search: string,
  t: TFunction,
  locale?: string,
  signalFor?: (plugin: Plugin) => PluginSignal,
) {
  const groups: {
    id: PluginKindId;
    label: string;
    icon: typeof Bot;
    entries: Plugin[];
  }[] = PLUGIN_KIND_ORDER.map((id) => ({
    id,
    ...PLUGIN_KIND_META[id],
    entries: [],
  }));
  const other: {
    id: PluginGroupId;
    label: string;
    icon: typeof Bot;
    entries: Plugin[];
  } = {
    id: "other",
    label: "plugins.kind.other",
    icon: Puzzle,
    entries: [],
  };
  const term = search.trim().toLocaleLowerCase(locale);
  for (const plugin of plugins) {
    // A package has a single settings page, even if it contributes to several groups.
    const offered = groups.filter(
      ({ id }) => plugin.manifest.contributes[id]?.length,
    );
    const group = offered[0] ?? other;
    if (term) {
      const terms = [
        pluginName(plugin, t),
        plugin.manifest.name,
        plugin.manifest.id,
        plugin.id,
        pluginDescription(plugin, t),
        ...offered.map(({ label }) => t(label)),
      ];
      if (
        !terms.some((value) => value.toLocaleLowerCase(locale).includes(term))
      )
        continue;
    }
    group.entries.push(plugin);
  }
  const toneOf = signalFor ? (plugin: Plugin) => signalFor(plugin).tone : undefined;
  return [...groups, other]
    .filter(({ entries }) => entries.length)
    .map((group) => ({
      ...group,
      entries: group.entries.sort((a, b) =>
        comparePlugins(a, b, {
          nameOf: (plugin) => pluginName(plugin, t),
          toneOf,
          locale,
        }),
      ),
    }));
}

export type PluginGroup = ReturnType<typeof groupPlugins>[number];
