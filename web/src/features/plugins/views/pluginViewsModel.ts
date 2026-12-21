import type { Plugin, ViewContribution } from "@/api/types.gen";

export type PluginPrimaryPage = `plugin:${string}:${string}`;

export type PluginViewDescriptor = {
  key: string;
  pluginId: string;
  pluginName: string;
  pluginRevision: number;
  view: ViewContribution;
};

export function pluginViewKey(pluginId: string, viewId: string): string {
  return `${pluginId}:${viewId}`;
}

export function pluginPrimaryPage(
  pluginId: string,
  viewId: string,
): PluginPrimaryPage {
  return `plugin:${pluginId}:${viewId}`;
}

export function isPluginPrimaryPage(page: string): page is PluginPrimaryPage {
  return page.startsWith("plugin:");
}

export function parsePluginPrimaryPage(
  page: string,
): { pluginId: string; viewId: string; key: string } | null {
  if (!page.startsWith("plugin:")) return null;
  const rest = page.slice("plugin:".length);
  const sep = rest.indexOf(":");
  if (sep <= 0 || sep === rest.length - 1) return null;
  const pluginId = rest.slice(0, sep);
  const viewId = rest.slice(sep + 1);
  return { pluginId, viewId, key: pluginViewKey(pluginId, viewId) };
}

export function pluginWorkspaceTabId(pluginId: string, viewId: string): string {
  return `plugin:${pluginId}:${viewId}`;
}

export function collectEnabledPluginViews(plugins: readonly Plugin[] = []) {
  const all: PluginViewDescriptor[] = [];
  const primary: PluginViewDescriptor[] = [];
  const workspaceTabs: PluginViewDescriptor[] = [];
  const byKey = new Map<string, PluginViewDescriptor>();

  for (const plugin of plugins) {
    if (!plugin.installed || !plugin.enabled) continue;
    const views = plugin.manifest.contributes.views ?? [];
    for (const view of views) {
      const key = pluginViewKey(plugin.id, view.id);
      const item: PluginViewDescriptor = {
        key,
        pluginId: plugin.id,
        pluginName: plugin.manifest.name,
        pluginRevision: plugin.revision ?? 0,
        view,
      };
      all.push(item);
      byKey.set(key, item);
      if (view.surface === "primary") {
        primary.push(item);
      } else if (view.surface === "workspaceTab") {
        workspaceTabs.push(item);
      }
    }
  }
  return { all, primary, workspaceTabs, byKey };
}

export function orderPrimaryPluginViews(
  primaryViews: readonly PluginViewDescriptor[],
  order: readonly string[],
  unpinned: readonly string[],
): {
  pinned: PluginViewDescriptor[];
  unpinnedViews: PluginViewDescriptor[];
} {
  const unpinnedSet = new Set(unpinned);
  const rank = new Map(order.map((key, index) => [key, index]));
  const sorted = [...primaryViews].sort((a, b) => {
    const ra = rank.get(a.key);
    const rb = rank.get(b.key);
    if (ra !== undefined && rb !== undefined) return ra - rb;
    if (ra !== undefined) return -1;
    if (rb !== undefined) return 1;
    return 0;
  });
  const pinned: PluginViewDescriptor[] = [];
  const unpinnedViews: PluginViewDescriptor[] = [];
  for (const item of sorted) {
    if (unpinnedSet.has(item.key)) unpinnedViews.push(item);
    else pinned.push(item);
  }
  return { pinned, unpinnedViews };
}

export type PluginViewBadgeTone =
  | "neutral"
  | "attention"
  | "danger"
  | "positive";

export type PluginViewBadge = {
  count?: number;
  tone: PluginViewBadgeTone;
};

const VALID_BADGE_TONES = new Set<PluginViewBadgeTone>([
  "neutral",
  "attention",
  "danger",
  "positive",
]);

export function normalizePluginViewBadge(raw: unknown): PluginViewBadge | null {
  if (raw === null || raw === undefined || typeof raw !== "object") {
    return null;
  }
  const input = raw as { count?: unknown; tone?: unknown };
  const hasValidTone =
    typeof input.tone === "string" &&
    VALID_BADGE_TONES.has(input.tone as PluginViewBadgeTone);
  const tone: PluginViewBadgeTone = hasValidTone
    ? (input.tone as PluginViewBadgeTone)
    : "neutral";

  if (input.count !== undefined && input.count !== null) {
    const numeric =
      typeof input.count === "number" ? input.count : Number(input.count);
    if (!Number.isFinite(numeric)) return null;
    const count = Math.floor(numeric);
    if (count <= 0) return null;
    return { count, tone };
  }
  if (hasValidTone) {
    return { tone };
  }
  return null;
}

export function parsePluginViewSetBadgeParams(
  params: Record<string, unknown> | undefined,
): PluginViewBadge | null {
  if (!params || typeof params !== "object") return null;
  const raw = "badge" in params ? params.badge : params;
  return normalizePluginViewBadge(raw);
}

export function formatPluginViewBadgeCount(count?: number): string {
  if (count === undefined || !Number.isFinite(count) || count <= 0) return "";
  const normalized = Math.floor(count);
  return normalized > 99 ? "99+" : String(normalized);
}

export function applyPluginViewBadgeUpdate(
  previous: ReadonlyMap<string, PluginViewBadge>,
  key: string,
  badge: PluginViewBadge | null,
): Map<string, PluginViewBadge> {
  const existing = previous.get(key);
  if (badge === null) {
    if (!existing) return previous as Map<string, PluginViewBadge>;
    const next = new Map(previous);
    next.delete(key);
    return next;
  }
  if (
    existing &&
    existing.count === badge.count &&
    existing.tone === badge.tone
  ) {
    return previous as Map<string, PluginViewBadge>;
  }
  const next = new Map(previous);
  next.set(key, badge);
  return next;
}

export function prunePluginViewBadges(
  previous: ReadonlyMap<string, PluginViewBadge>,
  validKeys: ReadonlySet<string>,
): Map<string, PluginViewBadge> {
  let changed = false;
  for (const key of previous.keys()) {
    if (!validKeys.has(key)) {
      changed = true;
      break;
    }
  }
  if (!changed) return previous as Map<string, PluginViewBadge>;
  const next = new Map<string, PluginViewBadge>();
  for (const [key, badge] of previous) {
    if (validKeys.has(key)) {
      next.set(key, badge);
    }
  }
  return next;
}
