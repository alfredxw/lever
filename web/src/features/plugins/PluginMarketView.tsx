import { useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import {
  AlertTriangle,
  ArrowLeft,
  Bot,
  Building2,
  Check,
  ChevronRight,
  Compass,
  Database,
  Download,
  ExternalLink,
  GitPullRequest,
  Globe,
  KeyRound,
  LayoutGrid,
  List,
  MessagesSquare,
  Plus,
  RefreshCw,
  Rss,
  Search,
  ShieldCheck,
  SlidersHorizontal,
  Star,
  X,
  Zap,
} from "lucide-react";
import type {
  Plugin,
  PluginCatalogItem,
  PluginMarketCatalog,
  PluginSource,
} from "@/api/types.gen";
import { ErrorNotice, Loading } from "@/components/common";
import { Button } from "@/components/ui/button";
import {
  Empty,
  EmptyDescription,
  EmptyHeader,
  EmptyMedia,
  EmptyTitle,
} from "@/components/ui/empty";
import {
  InputGroup,
  InputGroupAddon,
  InputGroupButton,
  InputGroupInput,
} from "@/components/ui/input-group";
import { Skeleton } from "@/components/ui/skeleton";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { pluginSourceDisplayName } from "./PluginSourceDialog";
import { sourceStatusTone } from "./PluginSourcesDrawer";

const CAPABILITY_FILTERS = [
  "all",
  "views",
  "taskSources",
  "eventSources",
  "gitForges",
  "resourceSources",
  "channels",
  "providers",
] as const;

type CapabilityFilter = (typeof CAPABILITY_FILTERS)[number];
type SortMode = "featured" | "updated" | "stars";
type ViewMode = "grid" | "list";

function CapabilityIcon({
  kind,
  size = 17,
}: {
  kind: string;
  size?: number;
}) {
  switch (kind) {
    case "channels":
      return <MessagesSquare size={size} aria-hidden="true" />;
    case "taskSources":
      return <Rss size={size} aria-hidden="true" />;
    case "eventSources":
      return <Zap size={size} aria-hidden="true" />;
    case "resourceSources":
      return <Database size={size} aria-hidden="true" />;
    case "gitForges":
      return <GitPullRequest size={size} aria-hidden="true" />;
    case "providers":
      return <Bot size={size} aria-hidden="true" />;
    default:
      return <LayoutGrid size={size} aria-hidden="true" />;
  }
}

export type MarketItemInstallState =
  | { kind: "install" }
  | { kind: "builtin"; plugin: Plugin }
  | { kind: "installed"; plugin: Plugin }
  | { kind: "upgrade"; plugin: Plugin };

function normalizeRepo(url?: string) {
  return (url ?? "")
    .trim()
    .replace(/\/+$/, "")
    .replace(/\.git$/i, "")
    .toLowerCase();
}

export function resolveInstallState(
  item: PluginCatalogItem,
  installedPlugins: Plugin[],
): MarketItemInstallState {
  const existing = installedPlugins.find((p) => p.manifest.id === item.id);
  if (!existing) return { kind: "install" };
  if (existing.builtin) return { kind: "builtin", plugin: existing };
  if (existing.current) {
    const sameRepo =
      normalizeRepo(existing.current.source.url) === normalizeRepo(item.repoUrl) &&
      (existing.current.source.path || "") === (item.path || "");
    if (sameRepo) {
      if (item.tree && existing.current.tree) {
        if (item.tree !== existing.current.tree) {
          return { kind: "upgrade", plugin: existing };
        }
        return { kind: "installed", plugin: existing };
      }
      if (item.version && item.version !== existing.manifest.version) {
        return { kind: "upgrade", plugin: existing };
      }
    }
  }
  return { kind: "installed", plugin: existing };
}

function TrustBadge({
  item,
  source,
}: {
  item: PluginCatalogItem;
  source?: PluginSource;
}) {
  const { t } = useTranslation();
  if (item.trust === "official") {
    return (
      <span className="plugins-pill" data-tone="running">
        <ShieldCheck className="size-2.5" aria-hidden="true" />
        {t("plugins.market.trustOfficial")}
      </span>
    );
  }
  if (item.trust === "verified") {
    return (
      <span className="plugins-pill" data-tone="positive">
        <ShieldCheck className="size-2.5" aria-hidden="true" />
        {source ? pluginSourceDisplayName(source, t) : item.sourceName}
      </span>
    );
  }
  if (item.trust === "intranet") {
    return (
      <span className="plugin-origin-pill">
        <Building2 className="size-2.5" aria-hidden="true" />
        {source ? pluginSourceDisplayName(source, t) : item.sourceName}
      </span>
    );
  }
  return (
    <span className="plugin-origin-pill">
      <Globe className="size-2.5" aria-hidden="true" />
      {t("plugins.market.trustCommunity")}
    </span>
  );
}

function formatDateShort(raw?: string) {
  if (!raw) return "";
  const iso = raw.slice(0, 10);
  if (/^\d{4}-\d{2}-\d{2}$/.test(iso)) return iso.slice(5);
  return iso;
}

export function PluginMarketView({
  catalog,
  loading,
  error,
  refreshingAll,
  installedPlugins,
  onRetry,
  onRefreshAll,
  onRefreshSource,
  refreshingSourceId,
  onOpenSourcesDrawer,
  onAddSource,
  onConfigureToken,
  onInstallItem,
  onUpdateItem,
  onOpenInstalledPlugin,
}: {
  catalog?: PluginMarketCatalog;
  loading: boolean;
  error: unknown;
  refreshingAll: boolean;
  installedPlugins: Plugin[];
  onRetry: () => void;
  onRefreshAll: () => void;
  onRefreshSource: (id: string) => void;
  refreshingSourceId?: string;
  onOpenSourcesDrawer: () => void;
  onAddSource: () => void;
  onConfigureToken: (source: PluginSource) => void;
  onInstallItem: (item: PluginCatalogItem) => void;
  onUpdateItem: (plugin: Plugin, item: PluginCatalogItem) => void;
  onOpenInstalledPlugin: (pluginId: string) => void;
}) {
  const { t } = useTranslation();
  const [sourceFilter, setSourceFilter] = useState("all");
  const [capFilter, setCapFilter] = useState<CapabilityFilter>("all");
  const [search, setSearch] = useState("");
  const [sortMode, setSortMode] = useState<SortMode>("featured");
  const [viewMode, setViewMode] = useState<ViewMode>("grid");
  const [detailKey, setDetailKey] = useState<string | null>(null);

  const sources = catalog?.sources ?? [];
  const enabledSources = useMemo(
    () => sources.filter((s) => s.enabled),
    [sources],
  );
  const sourceById = useMemo(
    () => new Map(sources.map((s) => [s.id, s])),
    [sources],
  );
  const allItems = catalog?.items ?? [];

  const activeSourceFilter =
    sourceFilter === "all" || enabledSources.some((s) => s.id === sourceFilter)
      ? sourceFilter
      : "all";

  const issueCount = enabledSources.filter((s) => Boolean(s.lastError)).length;

  const visibleItems = useMemo(() => {
    const q = search.trim().toLowerCase();
    let list = allItems;
    if (activeSourceFilter !== "all") {
      list = list.filter((it) => it.sourceId === activeSourceFilter);
    }
    if (capFilter !== "all") {
      list = list.filter((it) => (it.capabilities ?? []).includes(capFilter));
    }
    if (q) {
      list = list.filter((it) => {
        const src = sourceById.get(it.sourceId);
        const hay = [
          it.name,
          it.id,
          it.description ?? "",
          it.author ?? "",
          it.repoUrl,
          src ? pluginSourceDisplayName(src, t) : it.sourceName,
          ...(it.tags ?? []),
          ...(it.capabilities ?? []).map((c) => t(`plugins.kind.${c}`)),
        ]
          .join(" ")
          .toLowerCase();
        return hay.includes(q);
      });
    }

    const sorted = [...list];
    if (sortMode === "updated") {
      sorted.sort((a, b) =>
        (b.updatedAt ?? "").localeCompare(a.updatedAt ?? ""),
      );
    } else if (sortMode === "stars") {
      sorted.sort(
        (a, b) =>
          (b.stars ?? -1) - (a.stars ?? -1) ||
          (b.updatedAt ?? "").localeCompare(a.updatedAt ?? ""),
      );
    } else {
      const rank = (it: PluginCatalogItem) => {
        const st = resolveInstallState(it, installedPlugins);
        const up = st.kind === "upgrade" ? 30 : 0;
        const trust =
          it.trust === "intranet"
            ? 20
            : it.trust === "verified"
              ? 18
              : it.trust === "official"
                ? 15
                : 0;
        const feat = it.featured ? 5 : 0;
        return up + trust + feat;
      };
      sorted.sort(
        (a, b) =>
          rank(b) - rank(a) ||
          (b.updatedAt ?? "").localeCompare(a.updatedAt ?? "") ||
          a.name.localeCompare(b.name),
      );
    }
    return sorted;
  }, [
    allItems,
    activeSourceFilter,
    capFilter,
    search,
    sortMode,
    sourceById,
    installedPlugins,
    t,
  ]);

  const detailItem = useMemo(() => {
    if (!detailKey) return undefined;
    return allItems.find((it) => `${it.sourceId}::${it.id}` === detailKey);
  }, [allItems, detailKey]);

  const degradedSources = useMemo(
    () =>
      enabledSources.filter(
        (s) =>
          Boolean(s.lastError) &&
          (activeSourceFilter === "all" || s.id === activeSourceFilter),
      ),
    [enabledSources, activeSourceFilter],
  );

  // In-canvas Market Item Detail View (Scheme A)
  if (detailItem) {
    const src = sourceById.get(detailItem.sourceId);
    const installState = resolveInstallState(detailItem, installedPlugins);
    return (
      <article className="plugins-detail">
        <div className="plugins-detail-topline">
          <Button
            variant="ghost"
            size="sm"
            className="plugins-back"
            onClick={() => setDetailKey(null)}
          >
            <ArrowLeft data-icon="inline-start" />
            {t("plugins.market.backToMarket")}
          </Button>
          <TrustBadge item={detailItem} source={src} />
        </div>

        <div className="plugins-title">
          <div className="plugins-detail-identity">
            <span className="plugin-icon">
              <CapabilityIcon kind={detailItem.primaryKind} size={22} />
            </span>
            <div className="min-w-0">
              <div className="plugins-detail-name">
                <h2>{detailItem.name}</h2>
                <span className="plugin-origin-pill font-mono">
                  v{detailItem.version}
                </span>
                {installState.kind === "installed" && (
                  <span className="plugins-pill" data-tone="positive">
                    <Check className="size-2.5" aria-hidden="true" />
                    {t("plugins.market.installed")}
                  </span>
                )}
                {installState.kind === "upgrade" && (
                  <span className="plugins-pill" data-tone="running">
                    {t("plugins.market.upgradeFrom", {
                      version: installState.plugin.manifest.version,
                    })}
                  </span>
                )}
              </div>
              {detailItem.description && (
                <p className="plugins-description">{detailItem.description}</p>
              )}
            </div>
          </div>
        </div>

        {detailItem.trust === "community" && (
          <div className="plugins-info-banner" data-tone="attention">
            <div className="plugins-info-banner-copy">
              <AlertTriangle className="size-3.5 shrink-0" aria-hidden="true" />
              <span>{t("plugins.market.communityUnreviewedNotice")}</span>
            </div>
          </div>
        )}

        <div className="plugin-market-detail-grid">
          <div className="flex min-w-0 flex-col gap-4">
            <section className="plugins-panel panel-surface">
              <div className="plugins-panel-head">
                <h3>{t("plugins.market.capabilities")}</h3>
              </div>
              <div className="flex flex-wrap gap-2 bg-background px-4 py-3.5">
                {(detailItem.capabilities ?? []).length > 0 ? (
                  detailItem.capabilities.map((cap) => (
                    <span key={cap} className="plugin-origin-pill">
                      {t(`plugins.kind.${cap}`)}
                    </span>
                  ))
                ) : (
                  <span className="text-xs text-muted-foreground">
                    {t("plugins.kind.other")}
                  </span>
                )}
              </div>
            </section>

            {(detailItem.readmeSummary || detailItem.description) && (
              <section className="plugins-panel panel-surface">
                <div className="plugins-panel-head">
                  <h3>{t("plugins.market.overviewSection")}</h3>
                </div>
                <div className="space-y-3 bg-background px-4 py-3.5 text-[13px] leading-relaxed text-muted-foreground">
                  <p className="whitespace-pre-wrap break-words text-foreground">
                    {detailItem.readmeSummary || detailItem.description}
                  </p>
                  {detailItem.hasLocalExec && (
                    <p className="rounded-md border border-border bg-muted/40 px-3 py-2 text-xs text-muted-foreground">
                      {t("plugins.localExecutableNotice")}
                    </p>
                  )}
                </div>
              </section>
            )}
          </div>

          <aside className="plugin-market-detail-aside">
            {installState.kind === "install" && (
              <Button
                className="w-full"
                onClick={() => onInstallItem(detailItem)}
              >
                <Download data-icon="inline-start" />
                {t("plugins.market.previewInstall", {
                  version: detailItem.version,
                })}
              </Button>
            )}
            {installState.kind === "upgrade" && (
              <Button
                className="w-full"
                onClick={() => onUpdateItem(installState.plugin, detailItem)}
              >
                <Download data-icon="inline-start" />
                {t("plugins.market.previewUpgrade", {
                  version: detailItem.version,
                })}
              </Button>
            )}
            {(installState.kind === "installed" ||
              installState.kind === "builtin") && (
              <Button
                variant="outline"
                className="w-full"
                onClick={() => onOpenInstalledPlugin(installState.plugin.id)}
              >
                <SlidersHorizontal data-icon="inline-start" />
                {t("plugins.market.manageInstalled")}
              </Button>
            )}

            <div className="h-px bg-border/60" />

            <dl className="grid gap-2 text-xs">
              <div className="flex justify-between gap-3">
                <dt className="text-muted-foreground">
                  {t("plugins.market.metaId")}
                </dt>
                <dd className="min-w-0 truncate font-mono font-medium text-foreground">
                  {detailItem.id}
                </dd>
              </div>
              <div className="flex justify-between gap-3">
                <dt className="text-muted-foreground">
                  {t("plugins.market.metaSource")}
                </dt>
                <dd className="min-w-0 truncate font-medium text-foreground">
                  {src ? pluginSourceDisplayName(src, t) : detailItem.sourceName}
                </dd>
              </div>
              {detailItem.author && (
                <div className="flex justify-between gap-3">
                  <dt className="text-muted-foreground">
                    {t("plugins.market.metaAuthor")}
                  </dt>
                  <dd className="min-w-0 truncate font-medium text-foreground">
                    {detailItem.author}
                  </dd>
                </div>
              )}
              {detailItem.updatedAt && (
                <div className="flex justify-between gap-3">
                  <dt className="text-muted-foreground">
                    {t("plugins.market.metaUpdated")}
                  </dt>
                  <dd className="font-medium tabular-nums text-foreground">
                    {detailItem.updatedAt.slice(0, 10)}
                  </dd>
                </div>
              )}
              {detailItem.ref && (
                <div className="flex justify-between gap-3">
                  <dt className="text-muted-foreground">
                    {t("plugins.market.metaRef")}
                  </dt>
                  <dd className="font-mono font-medium text-foreground">
                    {detailItem.ref}
                  </dd>
                </div>
              )}
              {detailItem.path && (
                <div className="flex justify-between gap-3">
                  <dt className="text-muted-foreground">
                    {t("plugins.subdir")}
                  </dt>
                  <dd className="min-w-0 truncate font-mono font-medium text-foreground">
                    {detailItem.path}
                  </dd>
                </div>
              )}
              {detailItem.commit && (
                <div className="flex justify-between gap-3">
                  <dt className="text-muted-foreground">Commit</dt>
                  <dd className="font-mono font-medium text-foreground">
                    {detailItem.commit.slice(0, 8)}
                  </dd>
                </div>
              )}
            </dl>

            {(detailItem.permissions ?? []).length > 0 && (
              <>
                <div className="h-px bg-border/60" />
                <div>
                  <div className="mb-1.5 text-[11.5px] font-medium text-foreground">
                    {t("plugins.market.permissions")}
                  </div>
                  <div className="flex flex-wrap gap-1">
                    {detailItem.permissions!.map((perm) => (
                      <span
                        key={perm}
                        className="plugin-market-cap-tag font-mono"
                      >
                        {perm}
                      </span>
                    ))}
                  </div>
                </div>
              </>
            )}

            <div className="h-px bg-border/60" />
            <div className="break-all font-mono text-[11px] text-muted-foreground">
              {detailItem.repoUrl}
            </div>
            {detailItem.homepage && (
              <a
                href={detailItem.homepage}
                target="_blank"
                rel="noreferrer"
                className="inline-flex items-center gap-1 text-xs text-muted-foreground underline-offset-4 hover:text-foreground hover:underline"
              >
                <span>{t("plugins.market.openHomepage")}</span>
                <ExternalLink className="size-3" aria-hidden="true" />
              </a>
            )}
          </aside>
        </div>
      </article>
    );
  }

  return (
    <section
      className="plugins-library"
      aria-labelledby="plugin-market-heading"
    >
      <header className="plugins-library-heading">
        <div className="min-w-0 flex-1">
          <div className="flex min-w-0 flex-wrap items-baseline gap-x-3 gap-y-1">
            <h2 id="plugin-market-heading">{t("plugins.market.title")}</h2>
            <div className="plugins-results" role="status">
              {catalog &&
                t("plugins.market.results", { count: visibleItems.length })}
            </div>
          </div>
          <p className="plugins-library-subtitle">
            {t("plugins.market.subtitle")}
          </p>
        </div>
        <div className="plugins-overview-actions">
          <Button variant="outline" size="sm" onClick={onOpenSourcesDrawer}>
            <span
              className="plugins-status-dot"
              data-tone={issueCount > 0 ? "attention" : "positive"}
              aria-hidden="true"
            />
            <span className="tabular-nums">
              {t("plugins.sources.buttonLabel", {
                enabled: enabledSources.length,
                total: sources.length,
              })}
            </span>
            {issueCount > 0 && (
              <span className="plugins-pill" data-tone="attention">
                {t("plugins.sources.issueCount", { count: issueCount })}
              </span>
            )}
          </Button>
          <Button
            variant="outline"
            size="sm"
            disabled={refreshingAll}
            onClick={onRefreshAll}
          >
            <RefreshCw
              data-icon="inline-start"
              className={refreshingAll ? "animate-spin" : undefined}
            />
            {t("plugins.sources.syncAll")}
          </Button>
          <Button size="sm" onClick={onAddSource}>
            <Plus data-icon="inline-start" />
            {t("plugins.sources.add")}
          </Button>
        </div>
      </header>

      {sources.length > 0 && (
        <div
          className="plugin-source-strip"
          role="group"
          aria-label={t("plugins.sources.filterBySource")}
        >
          <button
            type="button"
            className="plugin-source-chip"
            data-active={activeSourceFilter === "all"}
            onClick={() => setSourceFilter("all")}
          >
            <span>{t("plugins.sources.allSources")}</span>
            <span className="plugin-source-chip-count tabular-nums">
              {allItems.length}
            </span>
          </button>
          {enabledSources.map((src) => {
            const tone = sourceStatusTone(src);
            const active = activeSourceFilter === src.id;
            return (
              <button
                key={src.id}
                type="button"
                className="plugin-source-chip"
                data-active={active}
                onClick={() => setSourceFilter(src.id)}
              >
                <span
                  className="plugins-status-dot"
                  data-tone={tone}
                  aria-hidden="true"
                />
                <span>{pluginSourceDisplayName(src, t)}</span>
                <span className="plugin-source-chip-count tabular-nums">
                  {src.pluginCount}
                </span>
              </button>
            );
          })}
          <Button
            variant="ghost"
            size="xs"
            className="ms-auto text-muted-foreground hover:text-foreground"
            onClick={onOpenSourcesDrawer}
          >
            <SlidersHorizontal data-icon="inline-start" />
            {t("plugins.sources.manageLink")}
          </Button>
        </div>
      )}

      {degradedSources.map((src) => {
        const tone = sourceStatusTone(src);
        const name = pluginSourceDisplayName(src, t);
        const isRefreshing = refreshingSourceId === src.id;
        return (
          <div
            key={src.id}
            className="plugins-info-banner"
            data-tone={tone === "error" ? "error" : "attention"}
          >
            <div className="plugins-info-banner-copy">
              <AlertTriangle className="size-3.5 shrink-0" aria-hidden="true" />
              <span>
                <strong>{name}：</strong>
                {src.lastError}
              </span>
            </div>
            {src.errorKind === "rate_limit" || src.errorKind === "auth" ? (
              <Button
                variant="outline"
                size="sm"
                onClick={() => onConfigureToken(src)}
              >
                <KeyRound data-icon="inline-start" />
                {t("plugins.sources.setToken")}
              </Button>
            ) : (
              <Button
                variant="outline"
                size="sm"
                disabled={isRefreshing}
                onClick={() => onRefreshSource(src.id)}
              >
                <RefreshCw
                  data-icon="inline-start"
                  className={isRefreshing ? "animate-spin" : undefined}
                />
                {t("common.retry")}
              </Button>
            )}
          </div>
        );
      })}

      <div className="flex flex-col gap-2">
        <div className="flex flex-wrap items-center gap-2">
          <InputGroup className="min-w-52 flex-1">
            <InputGroupAddon>
              <Search />
            </InputGroupAddon>
            <InputGroupInput
              type="search"
              autoComplete="off"
              spellCheck={false}
              className="[&::-webkit-search-cancel-button]:hidden"
              aria-label={t("plugins.market.searchPlaceholder")}
              placeholder={t("plugins.market.searchPlaceholder")}
              value={search}
              onChange={(e) => setSearch(e.target.value)}
            />
            {search && (
              <InputGroupAddon align="inline-end">
                <InputGroupButton
                  size="icon-xs"
                  aria-label={t("plugins.clearSearch")}
                  onClick={() => setSearch("")}
                >
                  <X />
                </InputGroupButton>
              </InputGroupAddon>
            )}
          </InputGroup>

          <ToggleGroup
            type="single"
            variant="segmented"
            size="sm"
            aria-label={t("plugins.market.sortLabel")}
            value={sortMode}
            onValueChange={(v) => {
              if (v) setSortMode(v as SortMode);
            }}
          >
            <ToggleGroupItem value="featured">
              {t("plugins.market.sortFeatured")}
            </ToggleGroupItem>
            <ToggleGroupItem value="updated">
              {t("plugins.market.sortUpdated")}
            </ToggleGroupItem>
            <ToggleGroupItem value="stars">
              {t("plugins.market.sortStars")}
            </ToggleGroupItem>
          </ToggleGroup>

          <ToggleGroup
            type="single"
            variant="segmented"
            size="sm"
            aria-label={t("plugins.market.viewLabel")}
            value={viewMode}
            onValueChange={(v) => {
              if (v) setViewMode(v as ViewMode);
            }}
          >
            <ToggleGroupItem
              value="grid"
              aria-label={t("plugins.market.viewGrid")}
            >
              <LayoutGrid className="size-3.5" />
            </ToggleGroupItem>
            <ToggleGroupItem
              value="list"
              aria-label={t("plugins.market.viewList")}
            >
              <List className="size-3.5" />
            </ToggleGroupItem>
          </ToggleGroup>
        </div>

        <div
          className="plugin-market-cap-bar"
          role="group"
          aria-label={t("plugins.category")}
        >
          {CAPABILITY_FILTERS.map((cap) => (
            <button
              key={cap}
              type="button"
              className="plugin-market-cap-pill"
              data-active={capFilter === cap}
              onClick={() => setCapFilter(cap)}
            >
              {cap === "all"
                ? t("plugins.market.allCapabilities")
                : t(`plugins.kind.${cap}`)}
            </button>
          ))}
        </div>
      </div>

      {Boolean(error) && <ErrorNotice error={error} retry={onRetry} />}

      {loading && !catalog ? (
        <Loading className="p-0">
          <div className="plugins-grid">
            {[0, 1, 2, 3, 4, 5].map((idx) => (
              <Skeleton key={idx} className="h-32" />
            ))}
          </div>
        </Loading>
      ) : visibleItems.length === 0 ? (
        <Empty>
          <EmptyHeader>
            <EmptyMedia variant="icon">
              <Compass />
            </EmptyMedia>
            <EmptyTitle>{t("plugins.market.emptyTitle")}</EmptyTitle>
            <EmptyDescription>
              {t("plugins.market.emptyDescription")}
            </EmptyDescription>
          </EmptyHeader>
          <div className="flex flex-wrap items-center justify-center gap-2">
            {(search ||
              capFilter !== "all" ||
              activeSourceFilter !== "all") && (
              <Button
                variant="outline"
                size="sm"
                onClick={() => {
                  setSearch("");
                  setCapFilter("all");
                  setSourceFilter("all");
                }}
              >
                {t("plugins.resetFilters")}
              </Button>
            )}
            <Button size="sm" onClick={onAddSource}>
              <Plus data-icon="inline-start" />
              {t("plugins.sources.add")}
            </Button>
          </div>
        </Empty>
      ) : (
        <div
          className={
            viewMode === "list"
              ? "plugin-market-list"
              : "plugins-grid plugin-market-grid"
          }
        >
          {visibleItems.map((item) => {
            const src = sourceById.get(item.sourceId);
            const st = resolveInstallState(item, installedPlugins);
            const itemKey = `${item.sourceId}::${item.id}`;
            const actionButton =
              st.kind === "upgrade" ? (
                <Button
                  size="xs"
                  title={t("plugins.market.upgradeFrom", {
                    version: st.plugin.manifest.version,
                  })}
                  onClick={() => onUpdateItem(st.plugin, item)}
                >
                  <Download data-icon="inline-start" />
                  {t("plugins.market.updateShort")}
                </Button>
              ) : st.kind === "installed" || st.kind === "builtin" ? (
                <Button
                  variant="secondary"
                  size="xs"
                  onClick={() => onOpenInstalledPlugin(st.plugin.id)}
                >
                  <Check data-icon="inline-start" />
                  {t(
                    st.kind === "builtin"
                      ? "plugins.builtin"
                      : "plugins.market.installed",
                  )}
                </Button>
              ) : (
                <Button
                  variant="outline"
                  size="xs"
                  onClick={() => onInstallItem(item)}
                >
                  <Plus data-icon="inline-start" />
                  {t("plugins.installShort")}
                </Button>
              );

            if (viewMode === "list") {
              return (
                <article key={itemKey} className="plugin-market-row">
                  <span className="plugin-card-mark">
                    <CapabilityIcon kind={item.primaryKind} />
                  </span>
                  <div className="min-w-0 flex-1">
                    <div className="plugin-market-card-title">
                      <Button
                        variant="ghost"
                        className="plugin-card-open"
                        onClick={() => setDetailKey(itemKey)}
                      >
                        <span className="truncate">{item.name}</span>
                      </Button>
                      <span className="plugin-market-version">
                        v{item.version}
                      </span>
                      <TrustBadge item={item} source={src} />
                      {st.kind === "upgrade" && (
                        <span className="plugins-pill" data-tone="running">
                          {t("plugins.updateAvailable")}
                        </span>
                      )}
                    </div>
                    {item.description && (
                      <p className="plugin-card-description line-clamp-1">
                        {item.description}
                      </p>
                    )}
                    <div className="mt-1 flex flex-wrap items-center gap-x-2 gap-y-0.5 text-[11.5px] text-muted-foreground tabular-nums">
                      {item.author && <span>{item.author}</span>}
                      {(item.capabilities ?? []).length > 0 && (
                        <>
                          {item.author && <span aria-hidden="true">·</span>}
                          <span>
                            {item.capabilities
                              .map((c) => t(`plugins.kind.${c}`))
                              .join(" / ")}
                          </span>
                        </>
                      )}
                      {item.stars !== undefined && (
                        <>
                          <span aria-hidden="true">·</span>
                          <span className="inline-flex items-center gap-0.5">
                            <Star className="size-3" aria-hidden="true" />
                            {item.stars}
                          </span>
                        </>
                      )}
                      {item.updatedAt && (
                        <>
                          <span aria-hidden="true">·</span>
                          <span>{formatDateShort(item.updatedAt)}</span>
                        </>
                      )}
                    </div>
                  </div>
                  <div className="plugin-card-switch">{actionButton}</div>
                </article>
              );
            }

            return (
              <article key={itemKey} className="plugin-card">
                <div className="plugin-card-top">
                  <span className="plugin-card-mark">
                    <CapabilityIcon kind={item.primaryKind} />
                  </span>
                  <div className="plugin-card-copy">
                    <div className="plugin-market-card-title">
                      <Button
                        variant="ghost"
                        className="plugin-card-open"
                        title={item.name}
                        onClick={() => setDetailKey(itemKey)}
                      >
                        <span className="truncate">{item.name}</span>
                      </Button>
                      <span className="plugin-market-version">
                        v{item.version}
                      </span>
                    </div>
                    {item.description && (
                      <p
                        className="plugin-card-description line-clamp-2"
                        title={item.description}
                      >
                        {item.description}
                      </p>
                    )}
                    <div className="mt-1.5 flex flex-wrap gap-1">
                      <TrustBadge item={item} source={src} />
                      {st.kind === "upgrade" && (
                        <span className="plugins-pill" data-tone="running">
                          {t("plugins.updateAvailable")}
                        </span>
                      )}
                      {(item.capabilities ?? []).slice(0, 2).map((cap) => (
                        <span key={cap} className="plugin-market-cap-tag">
                          {t(`plugins.kind.${cap}`)}
                        </span>
                      ))}
                      {(item.capabilities ?? []).length > 2 && (
                        <span className="plugin-market-cap-tag">
                          +{item.capabilities.length - 2}
                        </span>
                      )}
                    </div>
                  </div>
                  <div className="plugin-card-switch">{actionButton}</div>
                </div>
                <div className="plugin-card-strip">
                  <div className="plugin-card-meta">
                    {item.author && (
                      <span className="truncate">{item.author}</span>
                    )}
                    {item.stars !== undefined ? (
                      <>
                        {item.author && <span aria-hidden="true">·</span>}
                        <span className="inline-flex shrink-0 items-center gap-0.5">
                          <Star className="size-3" aria-hidden="true" />
                          {item.stars}
                        </span>
                      </>
                    ) : (
                      src && (
                        <>
                          {item.author && <span aria-hidden="true">·</span>}
                          <span className="truncate">
                            {pluginSourceDisplayName(src, t)}
                          </span>
                        </>
                      )
                    )}
                    {item.updatedAt && (
                      <>
                        <span aria-hidden="true">·</span>
                        <span className="shrink-0">
                          {formatDateShort(item.updatedAt)}
                        </span>
                      </>
                    )}
                  </div>
                  <span className="plugin-card-cta" aria-hidden="true">
                    {t("plugins.market.details")}
                    <ChevronRight className="size-3" />
                  </span>
                </div>
              </article>
            );
          })}
        </div>
      )}
    </section>
  );
}
