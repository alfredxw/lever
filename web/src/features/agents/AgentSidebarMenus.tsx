import { lazy, Suspense, useState } from "react";
import { useTranslation } from "react-i18next";
import {
  canPauseReply,
  interruptReply,
  resumeReply,
} from "@/features/chat/runControls";
import { active } from "@/api/client";
import {
  agentAddressKey,
  canWriteHostNotes,
  HostProvider,
  LOCAL_HOST_ID,
  useHostRegistry,
  type HostId,
} from "@/api/hostContext";
import type { Agent, Conversation, SharedConversation } from "@/api/types.gen";
import {
  ActionContextMenu,
  type MenuAction,
  type MenuAnchor,
} from "@/components/ui/action-context-menu";
import {
  RenameConversationDialog,
  type RenameTarget,
} from "@/features/chat/RenameConversationDialog";
import type { AddToNoteTarget } from "@/features/tasks/AddToNoteDialog";
import { toolTab } from "@/components/workbench/WorkspaceActions";
import type { WorkspaceTab } from "@/components/workbench/useWorkspaces";
import type { WorkbenchOverview } from "@/components/workbench/workbenchOverview";
import { displayChatTitle } from "@/features/chat/conversationTitle";
import type { SessionWatchSummary } from "@/features/chat/sessionWatchModel";
import { pinId, type MultiHostRecentState } from "./useRecentState";
import { isConversationUnread } from "./useConversationReadState";

const AddToNoteDialog = lazy(
  () => import("@/features/tasks/AddToNoteDialog"),
);

export type OpenConversationMode = "keep" | "other";
export type SidebarNavigation = {
  onConversation: (
    hostId: HostId,
    conversation: Conversation,
    mode?: OpenConversationMode,
  ) => void;
  onOpenChat: (
    hostId: HostId,
    chatId: string,
    mode?: OpenConversationMode,
  ) => void;
  onShared: (session: SharedConversation) => void;
  onLocate: (hostId: HostId, conversation: Conversation) => void;
  tabState: (
    hostId: HostId,
    conversation: Conversation,
  ) => "closed" | "preview" | "open";
  canSplit: boolean;
  onNewChat: (hostId: HostId, agentId: string) => void;
  onDuplicate: (hostId: HostId, source: Agent) => void;
  onChat: (hostId: HostId, agent: Agent) => void;
  onOpen: (tab: WorkspaceTab, agentKey: string) => void;
  onOpenAutomation?: (id: string, hostId?: HostId) => void;
};

export type MenuTarget =
  | {
      kind: "agent";
      hostId: HostId;
      agent: Agent;
      hasChats: boolean;
      mainConversation?: Conversation;
      mainDraftKey?: string;
      unread: Conversation[];
      clearable: Conversation[];
      clearedCount: number;
      pinned?: boolean;
      hidden?: boolean;
    }
  | {
      kind: "conversation";
      hostId: HostId;
      conversation: Conversation;
      clearable?: boolean;
      clearableAfterRead?: boolean;
      restorable?: boolean;
      draftKey?: string;
    }
  | { kind: "shared"; session: SharedConversation; draftKey?: string }
  | {
      kind: "draft";
      hostId: HostId;
      agentId: string;
      chatId?: string;
      draftKey: string;
      title: string;
    };

export function AgentSidebarMenus({
  menu,
  close,
  navigation,
  overviewsByHost,
  sessionWatchesByHost,
  recent,
  readCursorsByHost,
  markRead,
  markUnread,
  clear,
  restore,
  revealCleared,
  discardDraft,
  onTogglePinAgent,
  onHideAgent,
  onUnhideAgent,
}: {
  menu?: { anchor: MenuAnchor; target: MenuTarget };
  close: () => void;
  navigation: SidebarNavigation;
  overviewsByHost: ReadonlyMap<HostId, WorkbenchOverview>;
  sessionWatchesByHost?: ReadonlyMap<
    HostId,
    ReadonlyMap<string, SessionWatchSummary>
  >;
  recent: MultiHostRecentState;
  readCursorsByHost: ReadonlyMap<HostId, Record<string, number>>;
  markRead: (hostId: HostId, items: Conversation[]) => void;
  markUnread?: (hostId: HostId, items: Conversation[]) => void;
  clear: (hostId: HostId, conversations: Conversation[]) => void;
  restore: (hostId: HostId, id: string, agentKey?: string) => void;
  revealCleared: (agentKey: string) => void;
  discardDraft: (hostId: HostId, key: string, agentKey?: string) => void;
  onTogglePinAgent: (agentKey: string) => void;
  onHideAgent: (agentKey: string, agentName: string) => void;
  onUnhideAgent: (agentKey: string) => void;
}) {
  const { t } = useTranslation();
  const registry = useHostRegistry();
  const [renaming, setRenaming] = useState<{
    hostId: HostId;
    target: RenameTarget;
  }>();
  const [addingToNote, setAddingToNote] = useState<{
    hostId: HostId;
    target: AddToNoteTarget;
  }>();
  if (renaming) {
    const renameHost = registry.getHost(renaming.hostId) ?? registry.defaultHost;
    return (
      <HostProvider host={renameHost}>
        <RenameConversationDialog
          target={renaming.target}
          onClose={() => setRenaming(undefined)}
        />
      </HostProvider>
    );
  }
  if (addingToNote) {
    const noteHost =
      registry.getHost(addingToNote.hostId) ??
      registry.localHost ??
      registry.defaultHost;
    return (
      <HostProvider host={noteHost}>
        <Suspense fallback={null}>
          <AddToNoteDialog
            target={addingToNote.target}
            onClose={() => setAddingToNote(undefined)}
          />
        </Suspense>
      </HostProvider>
    );
  }
  if (!menu) return null;
  const { target, anchor } = menu;
  const hostId: HostId =
    target.kind === "shared" ? LOCAL_HOST_ID : target.hostId;
  const host = registry.getHost(hostId) ?? registry.defaultHost;
  const overview = overviewsByHost.get(hostId);
  if (!overview && target.kind !== "shared") return null;
  const caps = host.capabilities;
  const hostRecent = recent.forHost(hostId);
  const readCursors = readCursorsByHost.get(hostId) ?? {};
  const groups: MenuAction[][] = [];
  let label: string;
  function group(...items: (MenuAction | false | undefined)[]) {
    const actions = items.filter((item): item is MenuAction => !!item);
    if (actions.length) groups.push(actions);
  }
  function pin(
    entry: string | SharedConversation,
    pinLabel = t("agents.pinToRecent"),
  ): MenuAction {
    const pinned = hostRecent.pinnedIds.has(pinId(entry));
    return {
      id: "pin",
      label: pinned ? t("agents.unpinConversation") : pinLabel,
      run: () => recent.setPinned(hostId, entry, !pinned),
    };
  }
  if (target.kind === "agent") {
    const {
      agent,
      hasChats,
      mainConversation,
      mainDraftKey,
      unread,
      clearable,
      clearedCount,
      pinned = false,
      hidden = false,
    } = target;
    const agentKey = agentAddressKey(hostId, agent.id);
    const mainUnread = mainConversation
      ? isConversationUnread(
          mainConversation,
          readCursors[mainConversation.id] ?? 0,
        )
      : false;
    label = agent.name;
    const archive: MenuAction | false = caps.canManage && caps.online && {
      id: "archive",
      label: t("profile.archive"),
      disabled: overview!.runs.some(
        (run) =>
          run.agentId === agent.id &&
          (active(run.status) || (run.waiting && !run.waitingBlocked)),
      ),
      run: async () => {
        await host.api(
          "/agents/" + agent.id,
          { ...agent, archived: true },
          "PUT",
        );
        await host.client.invalidateQueries({ queryKey: ["overview"] });
      },
    };
    group(
      (caps.canControl && caps.online && !caps.draining) || hasChats
        ? {
            id: "open-chat",
            label: t("agents.openChat", { name: agent.name }),
            run: () =>
              caps.canControl && caps.online && !caps.draining
                ? navigation.onNewChat(hostId, agent.id)
                : navigation.onChat(hostId, agent),
          }
        : false,
    );
    group(
      !hidden && {
        id: "pin-agent",
        label: pinned ? t("agents.unpinAgent") : t("agents.pinAgent"),
        run: () => onTogglePinAgent(agentKey),
      },
      hidden
        ? {
            id: "unhide-agent",
            label: t("agents.showInSidebar"),
            restoreFocus: false,
            run: () => onUnhideAgent(agentKey),
          }
        : {
            id: "hide-agent",
            label: t("agents.hideInSidebar"),
            restoreFocus: false,
            run: () => onHideAgent(agentKey, agent.name),
          },
    );
    group(
      caps.files && {
        id: "files",
        label: t("agents.workspaceFiles"),
        run: () => navigation.onOpen(toolTab("files"), agentKey),
      },
      caps.terminal &&
        caps.online &&
        !caps.draining && {
          id: "terminal",
          label: t("agents.workspaceTerminal"),
          run: () => navigation.onOpen(toolTab("terminal"), agentKey),
        },
      caps.profile && {
        id: "profile",
        label: t("profile.title"),
        run: () => navigation.onOpen(toolTab("profile"), agentKey),
      },
      caps.canManage &&
        caps.online && {
          id: "duplicate",
          label: `${t("agents.duplicate")}…`,
          run: () => navigation.onDuplicate(hostId, agent),
        },
    );
    group(
      unread.length > 0 && {
        id: "mark-all-read",
        label: t("agents.markAllRead"),
        run: () => markRead(hostId, unread),
      },
      mainConversation &&
        !mainUnread &&
        markUnread && {
          id: "mark-main-unread",
          label: t("agents.markUnread"),
          run: () => markUnread(hostId, [mainConversation]),
        },
      !!mainDraftKey && {
        id: "discard-main-draft",
        label: t("agents.discardDraft"),
        restoreFocus: false,
        run: () => discardDraft(hostId, mainDraftKey, agentKey),
      },
      clearable.length > 0 && {
        id: "clear-read",
        label: t("agents.clearReadActivity"),
        run: () => clear(hostId, clearable),
      },
      clearedCount > 0 && {
        id: "reveal-cleared",
        label: t("agents.showClearedConversations"),
        run: () => revealCleared(agentKey),
      },
    );
    group(archive);
  } else if (target.kind === "shared") {
    label = target.session.title || t("shared.untitled");
    group({
      id: "open",
      label: t("agents.openConversation"),
      run: () => navigation.onShared(target.session),
    });
    group(
      pin(target.session),
      !!target.draftKey && {
        id: "discard-draft",
        label: t("agents.discardDraft"),
        restoreFocus: false,
        run: () => discardDraft(LOCAL_HOST_ID, target.draftKey!),
      },
    );
  } else if (target.kind === "draft") {
    const agentKey = agentAddressKey(hostId, target.agentId);
    label = target.title;
    group(
      target.chatId
        ? {
            id: "open",
            label: t("agents.openConversation"),
            run: () => navigation.onOpenChat(hostId, target.chatId!, "keep"),
          }
        : {
            id: "open",
            label: t("workspace.openDraft"),
            run: () => navigation.onNewChat(hostId, target.agentId),
          },
      !!target.chatId &&
        navigation.canSplit && {
          id: "open-other",
          label: t("agents.openOtherPane"),
          run: () => navigation.onOpenChat(hostId, target.chatId!, "other"),
        },
    );
    group({
      id: "discard-draft",
      label: t("agents.discardDraft"),
      restoreFocus: false,
      run: () => discardDraft(hostId, target.draftKey, agentKey),
    });
  } else {
    const { conversation } = target;
    const chat = overview!.chats.find((item) => item.id === conversation.chatId);
    if (!chat) return null;
    const topic = conversation.kind === "topic";
    const agentKey = agentAddressKey(hostId, conversation.agentId);
    const archived = overview!.agents.some(
      (agent) => agent.id === conversation.agentId && agent.archived,
    );
    label = topic
      ? conversation.title || t("chat.topic")
      : displayChatTitle(chat, t);
    const state = navigation.tabState(hostId, conversation);
    const run =
      overview!.runs.find(
        (item) =>
          item.sessionId === conversation.id &&
          (active(item.status) || item.status === "paused"),
      ) ??
      overview!.runs.find(
        (item) => item.sessionId === conversation.id && item.waiting,
      );
    group(
      {
        id: "open",
        label: t(
          state === "preview"
            ? "workspace.keepTabOpen"
            : state === "open"
              ? "agents.openConversation"
              : "agents.openNewTab",
        ),
        run: () => navigation.onConversation(hostId, conversation, "keep"),
      },
      navigation.canSplit && {
        id: "open-other",
        label: t("agents.openOtherPane"),
        run: () => navigation.onConversation(hostId, conversation, "other"),
      },
      {
        id: "locate",
        label: t(
          conversation.comparison ? "comparison.back" : "chat.locateTopic",
        ),
        run: () => navigation.onLocate(hostId, conversation),
      },
      (() => {
        const watchSummary = sessionWatchesByHost
          ?.get(hostId)
          ?.get(conversation.id);
        return watchSummary && navigation.onOpenAutomation
          ? {
              id: "open-watch",
              label: t("agents.openWatch"),
              run: () =>
                navigation.onOpenAutomation!(
                  watchSummary.primaryWatch.id,
                  hostId,
                ),
            }
          : false;
      })(),
    );
    group(
      caps.canControl &&
        caps.online && {
          id: "rename",
          label: t("agents.renameConversation") + "…",
          run: () =>
            setRenaming({
              hostId,
              target: {
                chatId: conversation.chatId,
                topicId: topic ? conversation.id : undefined,
                title: label,
                trigger: anchor.trigger,
              },
            }),
        },
      pin(conversation.id, topic ? t("chat.pinTopic") : undefined),
      canWriteHostNotes(host) && {
        id: "add-to-note",
        label: t("tasks.addToNote") + "…",
        run: () =>
          setAddingToNote({
            hostId,
            target: {
              conversation: {
                id: conversation.id,
                chatId: conversation.chatId,
                kind: topic ? "topic" : "chat",
                label,
                agentId: conversation.agentId,
              },
              canClear: Boolean(target.clearable),
              onClear: target.clearable
                ? () => clear(hostId, [conversation])
                : undefined,
              trigger: anchor.trigger,
            },
          }),
      },
      isConversationUnread(conversation, readCursors[conversation.id] ?? 0) && {
        id: "mark-read",
        label: t("agents.markRead"),
        run: () => markRead(hostId, [conversation]),
      },
      isConversationUnread(conversation, readCursors[conversation.id] ?? 0) &&
        target.clearableAfterRead && {
          id: "mark-read-and-clear",
          label: t("agents.markReadAndClear"),
          run: () => {
            markRead(hostId, [conversation]);
            clear(hostId, [conversation]);
          },
        },
      !isConversationUnread(conversation, readCursors[conversation.id] ?? 0) &&
        !target.restorable &&
        markUnread && {
          id: "mark-unread",
          label: t("agents.markUnread"),
          run: () => markUnread(hostId, [conversation]),
        },
      target.clearable && {
        id: "clear",
        label: t("agents.clearFromActivity"),
        run: () => clear(hostId, [conversation]),
      },
      target.restorable && {
        id: "restore",
        label: t("agents.restoreConversation"),
        restoreFocus: false,
        run: () => restore(hostId, conversation.id, agentKey),
      },
      !!target.draftKey && {
        id: "discard-draft",
        label: t("agents.discardDraft"),
        restoreFocus: false,
        run: () => discardDraft(hostId, target.draftKey!, agentKey),
      },
    );
    group(
      caps.canControl &&
        caps.online &&
        !archived &&
        run?.status === "paused" && {
          id: "resume",
          label: t("chat.resumeReply"),
          run: () => resumeReply(run, host.client),
        },
      caps.canControl &&
        caps.online &&
        run &&
        ["starting", "running", "waiting_user"].includes(run.status) && {
          id: "stop",
          label: t(
            canPauseReply(run) ? "chat.pauseReply" : "agents.stopExecution",
          ),
          run: () => interruptReply(run, host.client),
        },
      caps.canControl &&
        caps.online &&
        !archived &&
        run?.waiting && {
          id: "cancel-waiting",
          label: t("after.cancelWaiting"),
          run: async () => {
            await host.api(`/runs/${run.id}/queue`, { action: "remove" });
            await Promise.all([
              host.client.invalidateQueries({ queryKey: ["overview"] }),
              host.client.invalidateQueries({ queryKey: ["chat", run.chatId] }),
              host.client.invalidateQueries({
                queryKey: ["session", run.sessionId],
              }),
            ]);
          },
        },
    );
  }
  const actions = groups.flatMap<MenuAction | null>((items, i) =>
    i ? [null, ...items] : items,
  );
  return (
    <ActionContextMenu
      label={label}
      actions={actions}
      point={anchor}
      onClose={(restoreFocus) => {
        close();
        if (restoreFocus) anchor.trigger.focus({ preventScroll: true });
      }}
    />
  );
}
