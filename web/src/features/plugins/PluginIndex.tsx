import {
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type KeyboardEvent,
} from "react";
import { useTranslation } from "react-i18next";
import { ChevronRight, Compass, Plug, Rss, Search, X } from "lucide-react";
import type { Plugin, UpdateSettings } from "@/api/types.gen";
import { Button } from "@/components/ui/button";
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "@/components/ui/collapsible";
import {
  InputGroup,
  InputGroupAddon,
  InputGroupButton,
  InputGroupInput,
} from "@/components/ui/input-group";
import { OverviewNavigation } from "@/components/workbench/OverviewNavigation";
import { PluginIcon, pluginName, type PluginSignal } from "./PluginCard";
import type { PluginGroup } from "./pluginGroups";
import {
  COLLAPSED_PLUGIN_GROUPS_STORAGE_KEY,
  groupAlertTone,
  isPluginGroupExpanded,
  readCollapsedPluginGroups,
  serializeCollapsedPluginGroups,
  type PluginGroupId,
} from "./pluginGroupsModel";

function persistCollapsedGroups(next: ReadonlySet<PluginGroupId>) {
  try {
    const serialized = serializeCollapsedPluginGroups(next);
    if (serialized === null) {
      localStorage.removeItem(COLLAPSED_PLUGIN_GROUPS_STORAGE_KEY);
    } else {
      localStorage.setItem(COLLAPSED_PLUGIN_GROUPS_STORAGE_KEY, serialized);
    }
  } catch {
    /* Ignore storage failures in restricted contexts. */
  }
}

export function PluginIndex({
  groups,
  selected,
  marketActive,
  marketCount,
  subscriptionsActive,
  mcpActive,
  mcpCount,
  updateCount,
  updateSettings,
  signalFor,
  total,
  subscriptionCount,
  search,
  onSearch,
  onSelect,
  onOverview,
  onMarket,
  onSubscriptions,
  onMcp,
  open,
  onOpenChange,
  compact,
  loading,
}: {
  groups: PluginGroup[];
  selected?: string;
  marketActive?: boolean;
  marketCount?: number;
  subscriptionsActive?: boolean;
  mcpActive?: boolean;
  mcpCount: number;
  updateCount: number;
  updateSettings: UpdateSettings;
  signalFor: (plugin: Plugin) => PluginSignal;
  total: number;
  subscriptionCount: number;
  search: string;
  onSearch: (value: string) => void;
  onSelect: (id: string, trigger: HTMLElement) => void;
  onOverview: () => void;
  onMarket: () => void;
  onSubscriptions: () => void;
  onMcp: () => void;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  compact: boolean;
  loading: boolean;
}) {
  const { t } = useTranslation();
  const input = useRef<HTMLInputElement>(null);
  const names = useRef<HTMLDivElement>(null);
  const wasOpen = useRef(open);
  const isSearching = search.trim().length > 0;
  const [collapsed, setCollapsed] = useState<Set<PluginGroupId>>(() => {
    try {
      return readCollapsedPluginGroups(
        localStorage.getItem(COLLAPSED_PLUGIN_GROUPS_STORAGE_KEY),
      );
    } catch {
      return new Set();
    }
  });
  const [searchCollapsed, setSearchCollapsed] = useState<Set<PluginGroupId>>(
    () => new Set(),
  );

  useEffect(() => {
    setSearchCollapsed((prev) => (prev.size ? new Set() : prev));
  }, [search]);

  const expandedForSelection = useRef<string | undefined>(undefined);
  useEffect(() => {
    if (!selected) {
      expandedForSelection.current = undefined;
      return;
    }
    if (selected === expandedForSelection.current) return;
    const owner = groups.find((group) =>
      group.entries.some((entry) => entry.id === selected),
    );
    if (!owner) return;
    expandedForSelection.current = selected;
    setCollapsed((prev) => {
      if (!prev.has(owner.id)) return prev;
      const next = new Set(prev);
      next.delete(owner.id);
      persistCollapsedGroups(next);
      return next;
    });
  }, [selected, groups]);

  function handleGroupOpenChange(id: PluginGroupId, nextOpen: boolean) {
    if (isSearching) {
      setSearchCollapsed((prev) => {
        if (nextOpen ? !prev.has(id) : prev.has(id)) return prev;
        const next = new Set(prev);
        if (nextOpen) next.delete(id);
        else next.add(id);
        return next;
      });
      return;
    }
    setCollapsed((prev) => {
      if (nextOpen ? !prev.has(id) : prev.has(id)) return prev;
      const next = new Set(prev);
      if (nextOpen) next.delete(id);
      else next.add(id);
      persistCollapsedGroups(next);
      return next;
    });
  }

  useLayoutEffect(() => {
    if (open && !wasOpen.current) input.current?.focus({ preventScroll: true });
    wasOpen.current = open;
  }, [open]);

  useEffect(() => {
    const find = (event: globalThis.KeyboardEvent) => {
      if (
        event.key !== "/" ||
        event.defaultPrevented ||
        event.isComposing ||
        event.keyCode === 229 ||
        event.altKey ||
        event.metaKey ||
        event.ctrlKey ||
        (event.target instanceof HTMLElement &&
          (event.target.isContentEditable ||
            event.target.closest(
              'input, textarea, select, [role="textbox"], [role="menu"], [role="listbox"], [role="dialog"]',
            ))) ||
        document.querySelector(
          ':is([role="dialog"], [role="alertdialog"])[data-state="open"]',
        )
      )
        return;
      event.preventDefault();
      if (!open) onOpenChange(true);
      else {
        input.current?.focus({ preventScroll: true });
        input.current?.select();
      }
    };
    window.addEventListener("keydown", find);
    return () => window.removeEventListener("keydown", find);
  }, [open, onOpenChange]);

  function handleKeys(event: KeyboardEvent<HTMLElement>) {
    if (
      event.nativeEvent.isComposing ||
      event.keyCode === 229 ||
      event.altKey ||
      event.ctrlKey ||
      event.metaKey
    )
      return;
    const target = event.target;
    if (event.key === "Escape") {
      if (search) {
        event.preventDefault();
        onSearch("");
        input.current?.focus();
      } else if (compact) {
        event.preventDefault();
        onOpenChange(false);
      }
      return;
    }
    if (target === input.current && event.key === "Enter") {
      event.preventDefault();
      const first = groups[0]?.entries[0];
      if (first && input.current) onSelect(first.id, input.current);
      return;
    }
    if (event.key !== "ArrowDown" && event.key !== "ArrowUp") return;
    const items = Array.from(
      names.current?.querySelectorAll<HTMLButtonElement>(
        "button.sidebar-nav-item",
      ) ?? [],
    );
    if (!items.length) return;
    event.preventDefault();
    const down = event.key === "ArrowDown";
    const index =
      target instanceof HTMLButtonElement
        ? items.indexOf(target)
        : down
          ? -1
          : items.length;
    items[
      Math.max(0, Math.min(items.length - 1, index + (down ? 1 : -1)))
    ].focus();
  }

  return (
    <OverviewNavigation
      label={t("nav.plugins")}
      overviewLabel={t("plugins.allPlugins")}
      count={total}
      current={!selected && !marketActive && !subscriptionsActive && !mcpActive}
      onOverview={onOverview}
      topItems={
        <>
          <Button
            variant="ghost"
            className="sidebar-nav-item"
            aria-current={marketActive ? "page" : undefined}
            onClick={onMarket}
          >
            <Compass data-icon="inline-start" className="text-muted-foreground" />
            <span className="min-w-0 flex-1 truncate text-start">
              {t("plugins.market.title")}
            </span>
            {marketCount !== undefined && (
              <span
                className="text-[11px] text-muted-foreground tabular-nums"
                aria-hidden="true"
              >
                {marketCount}
              </span>
            )}
          </Button>
          <Button
            variant="ghost"
            className="sidebar-nav-item"
            aria-current={mcpActive ? "page" : undefined}
            onClick={onMcp}
          >
            <Plug data-icon="inline-start" className="text-muted-foreground" />
            <span className="min-w-0 flex-1 truncate text-start">
              {t("mcp.title")}
            </span>
            <span
              className="text-[11px] text-muted-foreground tabular-nums"
              aria-hidden="true"
            >
              {mcpCount}
            </span>
          </Button>
          <Button
            variant="ghost"
            className="sidebar-nav-item"
            aria-current={subscriptionsActive ? "page" : undefined}
            onClick={onSubscriptions}
          >
            <Rss data-icon="inline-start" className="text-muted-foreground" />
            <span className="min-w-0 flex-1 truncate text-start">
              {t("plugins.subscriptions")}
            </span>
            {updateCount > 0 ? (
              <span
                className="plugins-sidebar-badge tabular-nums"
                aria-hidden="true"
              >
                {updateCount}
              </span>
            ) : (
              <span
                className="text-[11px] text-muted-foreground tabular-nums"
                aria-hidden="true"
              >
                {subscriptionCount}
              </span>
            )}
          </Button>
        </>
      }
      search={
        <InputGroup className="sidebar-search-control mb-2 shrink-0">
          <InputGroupAddon>
            <Search />
          </InputGroupAddon>
          <InputGroupInput
            ref={input}
            type="search"
            autoComplete="off"
            spellCheck={false}
            className="[&::-webkit-search-cancel-button]:hidden"
            aria-label={t("plugins.search")}
            placeholder={t("plugins.search")}
            aria-keyshortcuts="/"
            aria-controls="plugin-index-groups"
            value={search}
            onChange={(event) => onSearch(event.target.value)}
            onKeyDown={handleKeys}
          />
          <InputGroupAddon align="inline-end">
            {search ? (
              <InputGroupButton
                size="icon-xs"
                aria-label={t("plugins.clearSearch")}
                onClick={() => {
                  onSearch("");
                  input.current?.focus();
                }}
              >
                <X />
              </InputGroupButton>
            ) : (
              <kbd aria-hidden="true" className="rounded border px-1 text-xs">
                /
              </kbd>
            )}
          </InputGroupAddon>
        </InputGroup>
      }
      footer={
        <div className="flex items-center justify-between gap-2 px-1 text-[11px] text-muted-foreground">
          <span className="flex min-w-0 items-center gap-1.5 truncate">
            <span
              className="plugins-status-dot"
              data-tone={
                updateSettings.mode === "auto"
                  ? "positive"
                  : updateSettings.mode === "notify"
                    ? "running"
                    : "muted"
              }
              aria-hidden="true"
            />
            <span className="truncate tabular-nums">
              {t(`updates.policy.${updateSettings.mode}`)}
              {updateSettings.mode !== "manual"
                ? ` · ${updateSettings.interval}`
                : ""}
            </span>
          </span>
          <Button
            variant="ghost"
            size="xs"
            className="h-6 px-1.5 text-[11px] text-muted-foreground hover:text-foreground"
            onClick={onSubscriptions}
          >
            {t("updates.policy")}
          </Button>
        </div>
      }
    >
      <div
        id="plugin-index-groups"
        className="flex flex-col gap-2.5"
        ref={names}
        onKeyDown={handleKeys}
      >
        {groups.map(({ id, label, entries }) => {
          const expanded = isPluginGroupExpanded(
            id,
            collapsed,
            isSearching,
            searchCollapsed,
          );
          const hasSelected =
            !!selected && entries.some((entry) => entry.id === selected);
          const alertTone = !expanded
            ? groupAlertTone(entries, (entry) => signalFor(entry).tone)
            : undefined;
          return (
            <section key={id} aria-labelledby={`plugin-index-${id}`}>
              <Collapsible
                open={expanded}
                onOpenChange={(nextOpen) => handleGroupOpenChange(id, nextOpen)}
              >
                <h2
                  id={`plugin-index-${id}`}
                  className="plugin-index-group-heading"
                >
                  <CollapsibleTrigger asChild>
                    <Button
                      variant="ghost"
                      className="plugin-index-group-trigger"
                      data-has-active={
                        hasSelected && !expanded ? "true" : undefined
                      }
                    >
                      <ChevronRight
                        className="plugin-index-chevron size-3"
                        aria-hidden="true"
                      />
                      <span className="min-w-0 flex-1 truncate text-start">
                        {t(label)}
                      </span>
                      {alertTone && (
                        <span
                          className="plugins-status-dot"
                          data-tone={alertTone}
                          aria-hidden="true"
                        />
                      )}
                      <span
                        aria-hidden="true"
                        className="text-[11px] font-normal tabular-nums"
                      >
                        {entries.length}
                      </span>
                    </Button>
                  </CollapsibleTrigger>
                </h2>
                <CollapsibleContent>
                  <ul>
                    {entries.map((entry) => {
                      const name = pluginName(entry, t);
                      const signal = signalFor(entry);
                      return (
                        <li key={entry.id}>
                          <Button
                            variant="ghost"
                            className="sidebar-nav-item plugin-index-item"
                            data-enabled={entry.enabled}
                            title={`${name} · ${signal.label}`}
                            aria-current={
                              entry.id === selected ? "page" : undefined
                            }
                            onClick={(event) =>
                              onSelect(entry.id, event.currentTarget)
                            }
                          >
                            <PluginIcon plugin={entry} size={16} />
                            <span className="min-w-0 flex-1 truncate text-start">
                              {name}
                            </span>
                            <span
                              className="plugins-status-dot ms-auto"
                              data-tone={signal.tone}
                              aria-hidden="true"
                            />
                          </Button>
                        </li>
                      );
                    })}
                  </ul>
                </CollapsibleContent>
              </Collapsible>
            </section>
          );
        })}
        {!loading && !groups.length && (
          <p role="status" className="px-2 py-1 text-xs text-muted-foreground">
            {t("plugins.noMatches")}
          </p>
        )}
      </div>
    </OverviewNavigation>
  );
}
