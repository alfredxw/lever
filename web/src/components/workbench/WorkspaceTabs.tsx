import {
  createContext,
  lazy,
  memo,
  Suspense,
  useCallback,
  useMemo,
  useContext,
  useEffect,
  useRef,
  useState,
  type KeyboardEvent,
  type ReactNode,
  type SyntheticEvent,
} from "react";
import {
  AutoScrollActivator,
  closestCenter,
  DndContext,
  pointerWithin,
  useDroppable,
  useSensor,
  useSensors,
  type ClientRect,
  type CollisionDetection,
} from "@dnd-kit/core";
import {
  horizontalListSortingStrategy,
  SortableContext,
  useSortable,
  type AnimateLayoutChanges,
} from "@dnd-kit/sortable";
import { CSS } from "@dnd-kit/utilities";
import { useReducedMotion } from "motion/react";
import {
  Folders,
  Globe,
  Monitor,
  GitCompare,
  MessageCircle,
  MessagesCircle,
  NotebookText,
  Puzzle,
  TerminalSquare,
  User,
  X,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { useQueryClient } from "@tanstack/react-query";
import { canWriteHostNotes, useHost } from "@/api/hostContext";
import type { Agent, Overview } from "@/api/types.gen";
import { AgentAvatar } from "@/features/agents/AgentAvatar";
import { PluginViewIcon } from "@/features/plugins/views/PluginViewIcon";
import type { AddToNoteTarget } from "@/features/tasks/AddToNoteDialog";
import {
  ActionContextMenu,
  rowMenuHandlers,
  type MenuAction,
  type MenuAnchor,
} from "@/components/ui/action-context-menu";
import {
  RenameConversationDialog,
  type RenameTarget,
} from "@/features/chat/RenameConversationDialog";
import { PointerSensor } from "@/lib/dndSensors";
import { cn } from "@/lib/utils";
import { paneOf, type Pane, type WorkspaceTab } from "./useWorkspaces";

const AddToNoteDialog = lazy(
  () => import("@/features/tasks/AddToNoteDialog"),
);

export const tabIcons = {
  chats: MessagesCircle,
  chat: MessageCircle,
  shared: MessageCircle,
  draft: MessageCircle,
  topic: MessageCircle,
  files: Folders,
  diff: GitCompare,
  terminal: TerminalSquare,
  browser: Globe,
  desktop: Monitor,
  notes: NotebookText,
  profile: User,
  plugin: Puzzle,
};
export type TabKind = keyof typeof tabIcons;
type TabDrag = { id: string; rect: ClientRect; row: DOMRect };
const TabDragContext = createContext<TabDrag | undefined>(undefined);

const animateTabLayoutChanges: AnimateLayoutChanges = ({
  wasDragging,
  previousItems,
  items,
}) => wasDragging && previousItems === items;

const resolveTabCollision: CollisionDetection = (args) => {
  const probeX =
    args.pointerCoordinates?.x ??
    args.collisionRect.left + args.collisionRect.width / 2;
  const centerY = args.collisionRect.top + args.collisionRect.height / 2;
  const paneContainers = args.droppableContainers.filter((item) =>
    String(item.id).startsWith("pane:"),
  );
  // Track the pointer horizontally while staying row-aligned vertically.
  let pane = pointerWithin({
    ...args,
    droppableContainers: paneContainers,
    pointerCoordinates: { x: probeX, y: centerY },
  })[0];
  if (!pane) {
    // Bridge the 1px divider and outer row bounds on the same strip row.
    let bestDistance = Infinity;
    for (const candidate of paneContainers) {
      const rect = args.droppableRects.get(candidate.id);
      if (!rect || centerY < rect.top || centerY > rect.bottom) continue;
      const distance =
        probeX < rect.left
          ? rect.left - probeX
          : probeX > rect.right
            ? probeX - rect.right
            : 0;
      if (distance < bestDistance) {
        bestDistance = distance;
        pane = {
          id: candidate.id,
          data: { droppableContainer: candidate, value: distance },
        };
      }
    }
  }
  if (!pane) return [];
  const containerId = String(pane.id).slice("pane:".length);
  const tabs = args.droppableContainers.filter(
    (item) => item.data.current?.sortable?.containerId === containerId,
  );
  if (!tabs.length) return [pane];
  const samePane =
    args.active.data.current?.sortable?.containerId === containerId;
  if (samePane) {
    return closestCenter({ ...args, droppableContainers: tabs });
  }
  // Cross-pane drops insert before the first tab whose midpoint is at or after
  // the pointer, or append to the pane once past the last midpoint.
  const ordered = tabs
    .map((item) => ({ item, rect: args.droppableRects.get(item.id) }))
    .filter(
      (entry): entry is { item: (typeof tabs)[number]; rect: ClientRect } =>
        Boolean(entry.rect),
    )
    .sort((a, b) => a.rect.left - b.rect.left);
  const next = ordered.find(({ rect }) => rect.left + rect.width / 2 >= probeX);
  return next
    ? [
        {
          id: next.item.id,
          data: {
            droppableContainer: next.item,
            value: next.rect.left + next.rect.width / 2 - probeX,
          },
        },
      ]
    : [pane];
};

const workspacePointerSensorOptions = { activationConstraint: { distance: 6 } };
const workspaceDragAutoScroll = {
  activator: AutoScrollActivator.DraggableRect,
};
const workspaceDragAccessibility =
  typeof document !== "undefined" ? { container: document.body } : undefined;

export function WorkspaceDrag({
  scope,
  children,
  onDrop,
}: {
  scope: string;
  children: ReactNode;
  onDrop: (id: string, targetId: string) => void;
}) {
  const [drag, setDrag] = useState<TabDrag>();
  const [dragScope, setDragScope] = useState(scope);
  if (dragScope !== scope) {
    setDrag(undefined);
    setDragScope(scope);
  }
  const sensors = useSensors(
    useSensor(PointerSensor, workspacePointerSensorOptions),
  );
  const modifiers = useMemo(
    () => [
      ({
        transform,
        activeNodeRect,
      }: {
        transform: { x: number; y: number; scaleX: number; scaleY: number };
        activeNodeRect: ClientRect | null;
      }) => ({
        ...transform,
        x:
          drag && activeNodeRect
            ? Math.max(
                drag.row.left - activeNodeRect.left,
                Math.min(drag.row.right - activeNodeRect.right, transform.x),
              )
            : transform.x,
        y: 0,
      }),
    ],
    [drag],
  );
  return (
    <DndContext
      sensors={sensors}
      accessibility={workspaceDragAccessibility}
      autoScroll={workspaceDragAutoScroll}
      modifiers={modifiers}
      collisionDetection={resolveTabCollision}
      onDragStart={({ active, activatorEvent }) => {
        const target = activatorEvent.target;
        if (!(target instanceof Element)) return;
        const tab = target.closest(".workspace-tab-slot");
        const row = target.closest(".workspace-layout");
        if (tab && row)
          setDrag({
            id: String(active.id),
            rect: tab.getBoundingClientRect(),
            row: row.getBoundingClientRect(),
          });
      }}
      onDragMove={({ active }) => {
        const rect = active.rect.current.translated;
        if (!rect) return;
        setDrag((current) =>
          current &&
          (current.rect.left !== rect.left ||
            current.rect.top !== rect.top ||
            current.rect.width !== rect.width ||
            current.rect.height !== rect.height)
            ? { ...current, rect }
            : current,
        );
      }}
      onDragCancel={() => setDrag(undefined)}
      onDragEnd={({ active, collisions, over }) => {
        setDrag(undefined);
        // `over` lags one effect flush behind `collisions` on quick releases.
        const targetId = collisions ? collisions[0]?.id : over?.id;
        if (drag && targetId !== undefined && active.id !== targetId)
          onDrop(String(active.id), String(targetId));
      }}
    >
      <TabDragContext value={drag}>{children}</TabDragContext>
    </DndContext>
  );
}

export function WorkspaceTabs({
  tabs,
  tabAgents,
  selected,
  previewId,
  onSelect,
  onClose,
  onClosePaneTabs,
  onMove,
  onKeep,
  onPrefetch,
  pane = "main",
  visible = true,
  onFocus,
  leading,
  actions,
}: {
  tabs: WorkspaceTab[];
  tabAgents?: ReadonlyMap<string, Agent>;
  selected?: string;
  previewId?: string;
  onSelect: (id: string) => void;
  onClose: (id: string) => void;
  onClosePaneTabs: (id: string, scope: "all" | "others") => void;
  onMove: (id: string, pane: Pane) => void;
  onKeep: (id: string) => void;
  onPrefetch?: (id: string) => void;
  pane?: Pane;
  visible?: boolean;
  onFocus?: () => void;
  leading?: ReactNode;
  actions?: ReactNode;
}) {
  const { t } = useTranslation();
  const scroll = useRef<HTMLDivElement>(null);
  const { setNodeRef, isOver } = useDroppable({
    id: `pane:${pane}`,
    disabled: !visible,
  });
  const tabIds = useMemo(() => tabs.map((tab) => tab.id), [tabs]);
  const scrollSelectedIntoView = useCallback(() => {
    const element = scroll.current;
    if (!element) return;
    const active = element.querySelector<HTMLElement>(
      ".workspace-tab.selected",
    );
    if (!active) return;
    const item = active.getBoundingClientRect();
    const viewport = element.getBoundingClientRect();
    if (item.left < viewport.left)
      element.scrollLeft += item.left - viewport.left;
    else if (item.right > viewport.right)
      element.scrollLeft += item.right - viewport.right;
  }, []);
  useEffect(() => {
    const element = scroll.current;
    if (!element || !visible) return;
    const observer = new ResizeObserver(scrollSelectedIntoView);
    observer.observe(element);
    return () => observer.disconnect();
  }, [visible, scrollSelectedIntoView]);
  useEffect(() => {
    if (!visible) return;
    const frame = requestAnimationFrame(scrollSelectedIntoView);
    return () => cancelAnimationFrame(frame);
  }, [selected, tabs.length, visible, scrollSelectedIntoView]);
  const navigate = useCallback(
    (event: KeyboardEvent<HTMLButtonElement>, index: number) => {
      let next: number;
      switch (event.key) {
        case "ArrowRight":
          next = (index + 1) % tabs.length;
          break;
        case "ArrowLeft":
          next = (index + tabs.length - 1) % tabs.length;
          break;
        case "Home":
          next = 0;
          break;
        case "End":
          next = tabs.length - 1;
          break;
        case "Delete":
          onClose(tabs[index].id);
          return;
        default:
          return;
      }
      event.preventDefault();
      onSelect(tabs[next].id);
      document
        .getElementById(`tab-${encodeURIComponent(tabs[next].id)}`)
        ?.focus();
    },
    [tabs, onSelect, onClose],
  );
  function focusStrip(event: SyntheticEvent) {
    // Selecting another tab should switch directly from the current tab.
    if (
      !(event.target instanceof Element) ||
      !event.currentTarget.contains(event.target) ||
      event.target.closest('.tab-close, [role="tab"][aria-selected="false"]')
    )
      return;
    onFocus?.();
  }
  return (
    <div
      ref={setNodeRef}
      className={cn("tab-strip", isOver && "drop-target")}
      data-pane={pane}
      aria-hidden={!visible}
      inert={!visible}
      onPointerDown={(event) => {
        if (event.button === 0) focusStrip(event);
      }}
      onFocusCapture={focusStrip}
    >
      {leading}
      <SortableContext
        id={pane}
        items={tabIds}
        strategy={horizontalListSortingStrategy}
        disabled={!visible}
      >
        <div
          className="tab-scroll"
          role="tablist"
          aria-label={t(
            pane === "main" ? "workspace.label" : "workspace.sidePane",
          )}
          ref={scroll}
        >
          {tabs.map((tab) => (
            <SortableTab
              key={tab.id}
              tab={tab}
              tabAgent={tabAgents?.get(tab.id)}
              active={tab.id === selected}
              preview={tab.id === previewId}
              onSelect={onSelect}
              onClose={onClose}
              onClosePaneTabs={onClosePaneTabs}
              onMove={onMove}
              onKeep={onKeep}
              onPrefetch={onPrefetch}
              onKeyDown={navigate}
            />
          ))}
        </div>
      </SortableContext>
      <div className="tab-shortcuts">{actions}</div>
    </div>
  );
}

const SortableTab = memo(function SortableTab({
  tab,
  tabAgent,
  active,
  preview,
  onSelect,
  onClose,
  onClosePaneTabs,
  onMove,
  onKeep,
  onPrefetch,
  onKeyDown,
}: {
  tab: WorkspaceTab;
  tabAgent?: Agent;
  active: boolean;
  preview: boolean;
  onSelect: (id: string) => void;
  onClose: (id: string) => void;
  onClosePaneTabs: (id: string, scope: "all" | "others") => void;
  onMove: (id: string, pane: Pane) => void;
  onKeep: (id: string) => void;
  onPrefetch?: (id: string) => void;
  onKeyDown: (event: KeyboardEvent<HTMLButtonElement>, index: number) => void;
}) {
  const { t } = useTranslation();
  const host = useHost();
  const queryClient = useQueryClient();
  const [menu, setMenu] = useState<MenuAnchor>();
  const [renaming, setRenaming] = useState<RenameTarget>();
  const [addingToNote, setAddingToNote] = useState<AddToNoteTarget>();
  const hubSingleChatId =
    tab.kind === "chats" && tab.chatMode === "chat" ? tab.chatId : undefined;
  const isConversationTab =
    tab.kind === "chat" || tab.kind === "topic" || Boolean(hubSingleChatId);
  const canRename =
    isConversationTab && host.capabilities.canControl && host.capabilities.online;
  const menuActions: (MenuAction | null)[] = [];
  if (menu) {
    if (preview)
      menuActions.push({
        id: "keep",
        label: t("workspace.keepTabOpen"),
        run: () => onKeep(tab.id),
      });
    if (isConversationTab) {
      const overview = queryClient.getQueryData<Overview>(["overview"]);
      const targetChatId =
        tab.kind === "topic" ? tab.topic.chatId : (hubSingleChatId ?? tab.id);
      const targetTitle = hubSingleChatId
        ? (overview?.chats.find((item) => item.id === hubSingleChatId)?.title ||
          tab.title)
        : tab.title;
      const session =
        tab.kind === "topic"
          ? overview?.conversations.find(
              (item) => item.id === tab.topic?.sessionId,
            )
          : overview?.conversations.find(
              (item) => item.chatId === targetChatId && item.kind === "main",
            );
      if (canRename) {
        menuActions.push({
          id: "rename",
          label: t("agents.renameConversation") + "…",
          run: () =>
            setRenaming({
              chatId: targetChatId,
              topicId:
                tab.kind === "topic" && session?.kind !== "main"
                  ? tab.topic.sessionId
                  : undefined,
              title: targetTitle,
              trigger: menu.trigger,
            }),
        });
      }
      if (session && canWriteHostNotes(host)) {
        menuActions.push({
          id: "add-to-note",
          label: t("tasks.addToNote") + "…",
          run: () =>
            setAddingToNote({
              conversation: {
                id: session.id,
                chatId: session.chatId,
                kind: session.kind === "topic" ? "topic" : "chat",
                label: targetTitle,
                agentId: session.agentId,
              },
              trigger: menu.trigger,
            }),
        });
      }
    }
    const destination = paneOf(tab) === "main" ? "side" : "main";
    menuActions.push(
      {
        id: "move",
        label: t(
          destination === "side"
            ? "workspace.moveTabRight"
            : "workspace.moveTabLeft",
        ),
        restoreFocus: false,
        run: () => onMove(tab.id, destination),
      },
      null,
      {
        id: "close-others",
        label: t("workspace.closeOtherTabs"),
        run: () => onClosePaneTabs(tab.id, "others"),
      },
      {
        id: "close-all",
        label: t("workspace.closeAllTabs"),
        run: () => onClosePaneTabs(tab.id, "all"),
      },
    );
  }
  const reduceMotion = useReducedMotion();
  const drag = useContext(TabDragContext);
  const {
    listeners,
    setNodeRef,
    setActivatorNodeRef,
    transform,
    transition,
    isDragging,
    active: draggingTab,
    over,
    items,
    index,
  } = useSortable({
    id: tab.id,
    data: { tab },
    animateLayoutChanges: animateTabLayoutChanges,
    transition: reduceMotion
      ? null
      : { duration: 160, easing: "cubic-bezier(0.23, 1, 0.32, 1)" },
  });
  const Icon = tabIcons[tab.kind];
  const pane = paneOf(tab);
  const position = isDragging && drag?.id === tab.id ? drag : undefined;
  const makeRoom =
    drag &&
    draggingTab &&
    over &&
    !items.includes(draggingTab.id) &&
    items.includes(over.id) &&
    index >= items.indexOf(over.id);
  const closeGap =
    drag &&
    draggingTab &&
    over &&
    items.includes(draggingTab.id) &&
    !items.includes(over.id) &&
    over.id !== `pane:${pane}` &&
    index > items.indexOf(draggingTab.id);
  return (
    <div
      ref={setNodeRef}
      className="workspace-tab-slot"
      style={
        isDragging
          ? undefined
          : {
              transform: makeRoom
                ? `translateX(${drag.rect.width + 4}px)`
                : closeGap
                  ? `translateX(-${drag.rect.width + 4}px)`
                  : CSS.Translate.toString(transform),
              transition,
            }
      }
    >
      <div
        {...rowMenuHandlers(setMenu)}
        className={cn(
          "workspace-tab",
          active && "selected",
          isDragging && "dragging",
        )}
        // Move the existing tab, keeping its slot in the flex layout. Positioning
        // against the shared row lets it cross pane scrollports without a clone.
        style={
          position
            ? {
                position: "absolute",
                left: position.rect.left - position.row.left,
                top: position.rect.top - position.row.top,
                width: position.rect.width,
                height: position.rect.height,
              }
            : undefined
        }
      >
        <button
          {...listeners}
          ref={setActivatorNodeRef}
          data-menu-focus
          role="tab"
          id={`tab-${encodeURIComponent(tab.id)}`}
          aria-controls={`panel-${encodeURIComponent(tab.id)}`}
          aria-selected={active}
          tabIndex={active ? 0 : -1}
          aria-description={preview ? t("workspace.previewTab") : undefined}
          title={
            tabAgent
              ? `${tabAgent.name} · ${tab.title}${preview ? ` · ${t("workspace.previewTab")}` : ""}`
              : preview
                ? `${tab.title} · ${t("workspace.previewTab")}`
                : tab.title
          }
          onClick={() => onSelect(tab.id)}
          onDoubleClick={preview ? () => onKeep(tab.id) : undefined}
          onPointerDown={(event) => {
            listeners?.onPointerDown?.(event);
            if (!drag && event.button === 0) onPrefetch?.(tab.id);
          }}
          onPointerEnter={(event) => {
            if (drag || event.pointerType === "touch" || !onPrefetch) return;
            const target = event.currentTarget;
            window.setTimeout(() => {
              if (target.matches(":hover")) onPrefetch(tab.id);
            }, 70);
          }}
          onFocus={() => onPrefetch?.(tab.id)}
          onKeyDown={(event) => {
            if (preview && active && event.key === "Enter") {
              event.preventDefault();
              onKeep(tab.id);
            } else {
              onKeyDown(event, index);
            }
          }}
        >
          {tabAgent ? (
            <AgentAvatar agent={tabAgent} size="xs" />
          ) : tab.kind === "plugin" ? (
            <PluginViewIcon
              pluginId={tab.pluginView.pluginId}
              viewId={tab.pluginView.viewId}
              revision={tab.pluginView.revision}
              icon={tab.pluginView.icon}
              size={14}
            />
          ) : (
            <Icon size={14} />
          )}
          <span className={preview ? "italic" : undefined}>{tab.title}</span>
        </button>
        {menu && (
          <ActionContextMenu
            point={menu}
            label={tab.title}
            actions={menuActions}
            onClose={(restoreFocus) => {
              setMenu(undefined);
              if (restoreFocus) menu.trigger.focus({ preventScroll: true });
            }}
          />
        )}
        {renaming && (
          <RenameConversationDialog
            target={renaming}
            onClose={() => setRenaming(undefined)}
          />
        )}
        {addingToNote && (
          <Suspense fallback={null}>
            <AddToNoteDialog
              target={addingToNote}
              onClose={() => setAddingToNote(undefined)}
            />
          </Suspense>
        )}
        <button
          className="tab-close"
          tabIndex={active ? 0 : -1}
          aria-label={t("workspace.closeTab", { title: tab.title })}
          onClick={() => onClose(tab.id)}
        >
          <X size={12} />
        </button>
      </div>
    </div>
  );
});
