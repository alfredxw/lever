import {
  Ellipsis,
  Maximize2,
  MessageCircle,
  Minimize2,
  PanelRight,
  Plus,
} from "lucide-react";
import { useEffect, useRef, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuCheckboxItem,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuSubTrigger,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { PluginViewIcon } from "@/features/plugins/views/PluginViewIcon";
import {
  pluginWorkspaceTabId,
  type PluginViewDescriptor,
} from "@/features/plugins/views/pluginViewsModel";
import {
  toolbarTools,
  usePreferences,
  workspaceTools,
  type ToolbarTool,
  type WorkspaceTool,
} from "@/features/settings/Preferences";
import { cn } from "@/lib/utils";
import { tabIcons } from "./WorkspaceTabs";
import type { WorkspaceTab } from "./useWorkspaces";

const availableTools = (
  canOpenDiff: boolean,
  allowedTools?: readonly WorkspaceTool[],
) =>
  workspaceTools.filter(
    (kind) =>
      (canOpenDiff || kind !== "diff") &&
      (allowedTools ? allowedTools.includes(kind) : kind !== "desktop"),
  );
export function toolTab(kind: WorkspaceTool, sessionId?: string): WorkspaceTab {
  const id = sessionId ? `${kind}:${sessionId}` : kind;
  if (kind === "terminal") {
    const paneId = crypto.randomUUID();
    return {
      id: `${id}:${paneId}`,
      kind,
      title: kind,
      sessionId,
      terminalLayout: { id: paneId },
    };
  }
  return {
    id: kind === "browser" ? `${id}:${crypto.randomUUID()}` : id,
    kind,
    title: kind,
    sessionId,
  };
}
export function pluginViewTab(item: PluginViewDescriptor): WorkspaceTab {
  return {
    id: pluginWorkspaceTabId(item.pluginId, item.view.id),
    kind: "plugin",
    title: item.view.title,
    pluginView: {
      pluginId: item.pluginId,
      viewId: item.view.id,
      icon: item.view.icon,
      revision: item.pluginRevision,
    },
  };
}

type NewTabActions = {
  archived: boolean;
  canOpenDiff: boolean;
  allowedTools?: readonly WorkspaceTool[];
  pluginViews?: readonly PluginViewDescriptor[];
  onNewChat: () => void;
  onOpen: (tab: WorkspaceTab) => void;
};

export function WorkspaceActions({
  compact,
  configurableTools = false,
  selected,
  gitStatus,
  extraActions,
  ...newTabActions
}: {
  compact: boolean;
  configurableTools?: boolean;
  selected?: WorkspaceTab;
  gitStatus?: ReactNode;
  extraActions?: ReactNode;
} & NewTabActions) {
  const { t } = useTranslation();
  const { archived, onNewChat, onOpen } = newTabActions;
  const toolVisibility = useToolbarToolVisibility(
    newTabActions.allowedTools,
    newTabActions.pluginViews,
  );
  const hasConfigurableItems =
    toolVisibility.supported.length > 0 ||
    (newTabActions.pluginViews?.length ?? 0) > 0;
  return (
    <>
      {extraActions}
      {compact ? (
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <Button
              variant="ghost"
              size="icon-sm"
              aria-label={t("workspace.openTab")}
              title={t("workspace.openTab")}
            >
              <Plus />
            </Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end" className="min-w-40">
            <NewTabMenuItems {...newTabActions} />
            {configurableTools && hasConfigurableItems && (
              <>
                <DropdownMenuSeparator />
                <ToolbarToolsSubmenu
                  supported={toolVisibility.supported}
                  hidden={toolVisibility.hidden}
                  onToggle={toolVisibility.toggle}
                  pluginViews={newTabActions.pluginViews}
                  pinnedPluginViewKeys={toolVisibility.pinnedPluginViewKeys}
                  onTogglePluginView={toolVisibility.togglePluginView}
                />
              </>
            )}
          </DropdownMenuContent>
        </DropdownMenu>
      ) : (
        <Button
          variant="ghost"
          size="icon-sm"
          aria-label={t("workspace.newChat")}
          title={t("workspace.newChat")}
          onClick={onNewChat}
          disabled={archived}
        >
          <Plus />
        </Button>
      )}
      {!compact && (
        <>
          <span className="tab-action-divider" />
          <ToolbarTools
            selected={selected}
            gitStatus={gitStatus}
            allowedTools={newTabActions.allowedTools}
            pluginViews={newTabActions.pluginViews}
            onOpen={onOpen}
          />
        </>
      )}
    </>
  );
}

const SPLIT_TOOL_BUTTON_WIDTH = 28; // size="icon-sm"
const SPLIT_TOOL_SLOT_WIDTH = SPLIT_TOOL_BUTTON_WIDTH + 1; // + 1px flex gap
const MIN_SPLIT_TAB_AREA_WIDTH = 148; // 1 readable tab + "+" trigger

function isPluginViewSelected(
  selected: WorkspaceTab | undefined,
  item: PluginViewDescriptor,
) {
  return (
    selected?.kind === "plugin" &&
    selected.pluginView?.pluginId === item.pluginId &&
    selected.pluginView?.viewId === item.view.id
  );
}

function useToolbarToolVisibility(
  allowedTools?: readonly WorkspaceTool[],
  pluginViews: readonly PluginViewDescriptor[] = [],
) {
  const {
    preferences: { hiddenWorkspaceTools, pinnedToolbarPluginViews },
    updatePreferences,
  } = usePreferences();
  const supported = allowedTools
    ? toolbarTools.filter((kind) => allowedTools.includes(kind))
    : toolbarTools.filter((kind) => kind !== "desktop");
  const hidden = supported.filter((kind) =>
    hiddenWorkspaceTools.includes(kind),
  );
  const visible = supported.filter((kind) => !hidden.includes(kind));
  const toggle = (kind: ToolbarTool, shown: boolean) =>
    updatePreferences({
      hiddenWorkspaceTools: toolbarTools.filter((tool) =>
        tool === kind ? !shown : hiddenWorkspaceTools.includes(tool),
      ),
    });

  const visiblePluginViews = pluginViews.filter((item) =>
    pinnedToolbarPluginViews.includes(item.key),
  );
  const hiddenPluginViews = pluginViews.filter(
    (item) => !pinnedToolbarPluginViews.includes(item.key),
  );
  const togglePluginView = (key: string, shown: boolean) =>
    updatePreferences({
      pinnedToolbarPluginViews: shown
        ? Array.from(new Set([...pinnedToolbarPluginViews, key]))
        : pinnedToolbarPluginViews.filter((item) => item !== key),
    });

  return {
    supported,
    visible,
    hidden,
    toggle,
    visiblePluginViews,
    hiddenPluginViews,
    pinnedPluginViewKeys: pinnedToolbarPluginViews,
    togglePluginView,
  };
}

function ToolbarToolButtons({
  tools,
  pluginViews = [],
  selected,
  onOpen,
}: {
  tools: readonly ToolbarTool[];
  pluginViews?: readonly PluginViewDescriptor[];
  selected?: WorkspaceTab;
  onOpen: (tab: WorkspaceTab) => void;
}) {
  const { t } = useTranslation();
  return (
    <>
      {tools.map((kind) => {
        const Icon = tabIcons[kind];
        return (
          <Button
            key={kind}
            variant="ghost"
            size="icon-sm"
            aria-label={t(`workspace.${kind}`)}
            title={t(`workspace.${kind}`)}
            className={cn(
              selected?.kind === kind && "text-foreground bg-accent",
            )}
            onClick={() => onOpen(toolTab(kind))}
          >
            <Icon />
          </Button>
        );
      })}
      {pluginViews.map((item) => (
        <Button
          key={item.key}
          variant="ghost"
          size="icon-sm"
          aria-label={item.view.title}
          title={item.view.title}
          className={cn(
            isPluginViewSelected(selected, item) && "text-foreground bg-accent",
          )}
          onClick={() => onOpen(pluginViewTab(item))}
        >
          <PluginViewIcon
            pluginId={item.pluginId}
            viewId={item.view.id}
            revision={item.pluginRevision}
            icon={item.view.icon}
            size={15}
          />
        </Button>
      ))}
    </>
  );
}

function ToolbarToolsSubmenu({
  supported,
  hidden,
  onToggle,
  pluginViews = [],
  pinnedPluginViewKeys = [],
  onTogglePluginView,
}: {
  supported: readonly ToolbarTool[];
  hidden: readonly ToolbarTool[];
  onToggle: (kind: ToolbarTool, shown: boolean) => void;
  pluginViews?: readonly PluginViewDescriptor[];
  pinnedPluginViewKeys?: readonly string[];
  onTogglePluginView?: (key: string, shown: boolean) => void;
}) {
  const { t } = useTranslation();
  return (
    <DropdownMenuSub>
      <DropdownMenuSubTrigger>
        {t("workspace.toolbarTools")}
      </DropdownMenuSubTrigger>
      <DropdownMenuSubContent className="min-w-40">
        {supported.map((kind) => {
          const Icon = tabIcons[kind];
          return (
            <DropdownMenuCheckboxItem
              key={kind}
              checked={!hidden.includes(kind)}
              // Keep the menu open while arranging several tools.
              onSelect={(event) => event.preventDefault()}
              onCheckedChange={(shown) => onToggle(kind, shown)}
            >
              <Icon />
              {t(`workspace.${kind}`)}
            </DropdownMenuCheckboxItem>
          );
        })}
        {pluginViews.length > 0 && onTogglePluginView && (
          <>
            {supported.length > 0 && <DropdownMenuSeparator />}
            <DropdownMenuGroup>
              <DropdownMenuLabel className="text-xs text-muted-foreground">
                {t("plugins.views.workspaceGroup")}
              </DropdownMenuLabel>
              {pluginViews.map((item) => (
                <DropdownMenuCheckboxItem
                  key={item.key}
                  checked={pinnedPluginViewKeys.includes(item.key)}
                  onSelect={(event) => event.preventDefault()}
                  onCheckedChange={(shown) =>
                    onTogglePluginView(item.key, Boolean(shown))
                  }
                >
                  <PluginViewIcon
                    pluginId={item.pluginId}
                    viewId={item.view.id}
                    revision={item.pluginRevision}
                    icon={item.view.icon}
                    size={14}
                  />
                  {item.view.title}
                </DropdownMenuCheckboxItem>
              ))}
            </DropdownMenuGroup>
          </>
        )}
      </DropdownMenuSubContent>
    </DropdownMenuSub>
  );
}

function measureSplitToolCapacity(
  controls: HTMLElement,
  layout: HTMLElement,
): number {
  const sideStrip = layout.querySelector<HTMLElement>(
    ':scope > .tab-strip[data-pane="side"]',
  );
  const mainStrip = layout.querySelector<HTMLElement>(
    ':scope > .tab-strip[data-pane="main"]',
  );
  const stacked =
    layout.dataset.view === "split" &&
    sideStrip != null &&
    sideStrip.getBoundingClientRect().top >
      layout.getBoundingClientRect().top + 1;
  const hostStrip = stacked ? mainStrip : sideStrip;
  const hostWidth = hostStrip?.getBoundingClientRect().width ?? 0;
  if (hostWidth <= 0) return 0;

  let fixedWidth = 6; // matches .workspace-panel-controls horizontal padding (0 3px)
  let fixedCount = 0;
  for (const child of controls.children) {
    if (child instanceof HTMLElement && child.dataset.splitTools !== "true") {
      fixedWidth += child.getBoundingClientRect().width;
      fixedCount += 1;
    }
  }
  if (fixedCount > 1) fixedWidth += fixedCount - 1;
  const available =
    hostWidth -
    MIN_SPLIT_TAB_AREA_WIDTH -
    fixedWidth -
    (fixedCount > 0 ? 1 : 0);
  if (available < SPLIT_TOOL_BUTTON_WIDTH) return 0;
  return (
    1 +
    Math.floor((available - SPLIT_TOOL_BUTTON_WIDTH) / SPLIT_TOOL_SLOT_WIDTH)
  );
}

function ToolbarTools({
  selected,
  gitStatus,
  allowedTools,
  pluginViews = [],
  onOpen,
}: {
  selected?: WorkspaceTab;
  gitStatus?: ReactNode;
  allowedTools?: readonly WorkspaceTool[];
  pluginViews?: readonly PluginViewDescriptor[];
  onOpen: (tab: WorkspaceTab) => void;
}) {
  const { t } = useTranslation();
  const {
    supported,
    visible,
    hidden,
    toggle,
    visiblePluginViews,
    hiddenPluginViews,
    pinnedPluginViewKeys,
    togglePluginView,
  } = useToolbarToolVisibility(allowedTools, pluginViews);
  const moreLabel = t("workspace.moreTools");
  const selectedHiddenPluginView =
    selected?.kind === "plugin" &&
    hiddenPluginViews.some((item) => isPluginViewSelected(selected, item));
  return (
    <>
      <ToolbarToolButtons
        tools={visible}
        pluginViews={visiblePluginViews}
        selected={selected}
        onOpen={onOpen}
      />
      {gitStatus}
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <Button
            variant="ghost"
            size="icon-sm"
            aria-label={moreLabel}
            title={moreLabel}
            className={cn(
              (hidden.some((kind) => kind === selected?.kind) ||
                selectedHiddenPluginView) &&
                "text-foreground bg-accent",
            )}
          >
            <Ellipsis />
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="end" className="min-w-40">
          {hidden.length > 0 && (
            <>
              <DropdownMenuGroup>
                {hidden.map((kind) => {
                  const Icon = tabIcons[kind];
                  return (
                    <DropdownMenuItem
                      key={kind}
                      onSelect={() => onOpen(toolTab(kind))}
                    >
                      <Icon />
                      {t(`workspace.${kind}`)}
                    </DropdownMenuItem>
                  );
                })}
              </DropdownMenuGroup>
              <DropdownMenuSeparator />
            </>
          )}
          {hiddenPluginViews.length > 0 && (
            <>
              <DropdownMenuGroup>
                <DropdownMenuLabel className="text-xs text-muted-foreground">
                  {t("plugins.views.workspaceGroup")}
                </DropdownMenuLabel>
                {hiddenPluginViews.map((item) => (
                  <DropdownMenuItem
                    key={item.key}
                    onSelect={() => onOpen(pluginViewTab(item))}
                  >
                    <PluginViewIcon
                      pluginId={item.pluginId}
                      viewId={item.view.id}
                      revision={item.pluginRevision}
                      icon={item.view.icon}
                      size={14}
                    />
                    {item.view.title}
                  </DropdownMenuItem>
                ))}
              </DropdownMenuGroup>
              <DropdownMenuSeparator />
            </>
          )}
          <ToolbarToolsSubmenu
            supported={supported}
            hidden={hidden}
            onToggle={toggle}
            pluginViews={pluginViews}
            pinnedPluginViewKeys={pinnedPluginViewKeys}
            onTogglePluginView={togglePluginView}
          />
        </DropdownMenuContent>
      </DropdownMenu>
    </>
  );
}

export function WorkspacePanelControls({
  compact,
  visible,
  hasTabs,
  maximized,
  selected,
  leading,
  onToggle,
  onMaximize,
  ...newTabActions
}: {
  compact?: boolean;
  visible: boolean;
  hasTabs: boolean;
  maximized: boolean;
  selected?: WorkspaceTab;
  leading?: ReactNode;
  onToggle: () => void;
  onMaximize: () => void;
} & NewTabActions) {
  const { t } = useTranslation();
  const controls = useRef<HTMLDivElement>(null);
  const {
    visible: configuredTools,
    visiblePluginViews: configuredPluginViews,
  } = useToolbarToolVisibility(
    newTabActions.allowedTools,
    newTabActions.pluginViews,
  );
  const totalConfiguredTools =
    configuredTools.length + configuredPluginViews.length;
  const splitToolsEnabled = visible && !compact && totalConfiguredTools > 0;
  const [splitToolCapacity, setSplitToolCapacity] = useState(0);
  const shownSplitTools = splitToolsEnabled
    ? configuredTools.slice(0, splitToolCapacity)
    : [];
  const shownSplitPluginViews = splitToolsEnabled
    ? configuredPluginViews.slice(
        0,
        Math.max(0, splitToolCapacity - shownSplitTools.length),
      )
    : [];

  useEffect(() => {
    const element = controls.current;
    const layout = element?.parentElement;
    if (!element || !layout) return;
    return () => {
      for (const strip of layout.querySelectorAll<HTMLElement>(
        ":scope > .tab-strip",
      )) {
        strip.style.removeProperty("--workspace-controls-width");
      }
    };
  }, []);

  useEffect(() => {
    const element = controls.current;
    const layout = element?.parentElement;
    if (!element || !layout) return;
    let lastWidth = "";
    const applyControlsWidth = (rawWidth: number) => {
      if (rawWidth <= 0) return;
      const nextWidth = `${Math.ceil(rawWidth)}px`;
      if (nextWidth !== lastWidth) {
        lastWidth = nextWidth;
        for (const strip of layout.querySelectorAll<HTMLElement>(
          ":scope > .tab-strip",
        )) {
          strip.style.setProperty("--workspace-controls-width", nextWidth);
        }
      }
    };
    const sync = (entries?: ResizeObserverEntry[]) => {
      if (splitToolsEnabled) {
        const next = measureSplitToolCapacity(element, layout);
        setSplitToolCapacity((prev) => (prev === next ? prev : next));
      }
      const controlsEntry = entries?.find((entry) => entry.target === element);
      const observedWidth =
        controlsEntry?.borderBoxSize?.[0]?.inlineSize ??
        controlsEntry?.contentRect.width;
      applyControlsWidth(
        observedWidth ?? element.getBoundingClientRect().width,
      );
    };
    const resizeObserver = new ResizeObserver((entries) => sync(entries));
    const observeStrips = () => {
      resizeObserver.disconnect();
      resizeObserver.observe(element);
      if (splitToolsEnabled) {
        resizeObserver.observe(layout);
        for (const strip of layout.querySelectorAll<HTMLElement>(
          ":scope > .tab-strip",
        )) {
          resizeObserver.observe(strip);
        }
      }
    };
    const isTabStripNode = (node: Node) =>
      node instanceof HTMLElement && node.classList.contains("tab-strip");
    // Re-attach when .tab-strip elements mount/unmount (e.g. split toggle),
    // ignoring conversation .tab-panel mounts so switches avoid forced layout.
    const mutationObserver = new MutationObserver((records) => {
      const stripChanged = records.some(
        (record) =>
          Array.from(record.addedNodes).some(isTabStripNode) ||
          Array.from(record.removedNodes).some(isTabStripNode),
      );
      if (stripChanged) {
        if (lastWidth) {
          for (const strip of layout.querySelectorAll<HTMLElement>(
            ":scope > .tab-strip",
          )) {
            strip.style.setProperty("--workspace-controls-width", lastWidth);
          }
        }
        if (splitToolsEnabled) observeStrips();
      }
    });
    observeStrips();
    mutationObserver.observe(layout, { childList: true });
    return () => {
      mutationObserver.disconnect();
      resizeObserver.disconnect();
    };
  }, [splitToolsEnabled, maximized, hasTabs]);

  const sideLabel = t(
    visible ? "workspace.hideSidePane" : "workspace.showSidePane",
  );
  const maximizeLabel = t(
    maximized ? "workspace.restorePanel" : "workspace.maximizePanel",
  );
  const sideButton = (
    <Button
      variant="ghost"
      size="icon-sm"
      aria-label={sideLabel}
      title={sideLabel}
      aria-pressed={hasTabs ? visible : undefined}
      className={cn(visible && "text-foreground bg-accent")}
      onClick={hasTabs ? onToggle : undefined}
    >
      <PanelRight />
    </Button>
  );
  return (
    <div className="workspace-panel-controls" ref={controls}>
      {(shownSplitTools.length > 0 || shownSplitPluginViews.length > 0) && (
        <div className="workspace-panel-tools" data-split-tools="true">
          <ToolbarToolButtons
            tools={shownSplitTools}
            pluginViews={shownSplitPluginViews}
            selected={selected}
            onOpen={newTabActions.onOpen}
          />
        </div>
      )}
      {leading}
      {visible && !compact && (
        <Button
          variant="ghost"
          size="icon-sm"
          aria-label={maximizeLabel}
          title={maximizeLabel}
          aria-pressed={maximized}
          onClick={onMaximize}
        >
          {maximized ? <Minimize2 /> : <Maximize2 />}
        </Button>
      )}
      {hasTabs ? (
        sideButton
      ) : (
        <DropdownMenu>
          <DropdownMenuTrigger asChild>{sideButton}</DropdownMenuTrigger>
          <DropdownMenuContent align="end" className="min-w-40">
            <NewTabMenuItems {...newTabActions} />
          </DropdownMenuContent>
        </DropdownMenu>
      )}
    </div>
  );
}

function NewTabMenuItems({
  archived,
  canOpenDiff,
  allowedTools,
  pluginViews = [],
  onNewChat,
  onOpen,
}: NewTabActions) {
  const { t } = useTranslation();
  return (
    <>
      <DropdownMenuGroup>
        <DropdownMenuItem disabled={archived} onSelect={onNewChat}>
          <MessageCircle />
          {t("workspace.newChat")}
        </DropdownMenuItem>
        {availableTools(canOpenDiff, allowedTools).map((kind) => {
          const Icon = tabIcons[kind];
          return (
            <DropdownMenuItem key={kind} onSelect={() => onOpen(toolTab(kind))}>
              <Icon />
              {t(`workspace.${kind}`)}
            </DropdownMenuItem>
          );
        })}
      </DropdownMenuGroup>
      {pluginViews.length > 0 && (
        <>
          <DropdownMenuSeparator />
          <DropdownMenuGroup>
            <DropdownMenuLabel className="text-xs text-muted-foreground">
              {t("plugins.views.workspaceGroup")}
            </DropdownMenuLabel>
            {pluginViews.map((item) => (
              <DropdownMenuItem
                key={item.key}
                onSelect={() => onOpen(pluginViewTab(item))}
              >
                <PluginViewIcon
                  pluginId={item.pluginId}
                  viewId={item.view.id}
                  revision={item.pluginRevision}
                  icon={item.view.icon}
                  size={14}
                />
                {item.view.title}
              </DropdownMenuItem>
            ))}
          </DropdownMenuGroup>
        </>
      )}
    </>
  );
}
