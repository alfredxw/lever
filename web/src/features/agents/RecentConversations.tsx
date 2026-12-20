import type { WorkbenchOverview } from "@/components/workbench/workbenchOverview";
import { useQuery } from "@tanstack/react-query";
import {
  CircleAlert,
  CircleHelp,
  CirclePause,
  Clock,
  LoaderCircle,
  Pin,
  Radio,
} from "lucide-react";
import { memo, useCallback, useEffect, useMemo, useState } from "react";
import type { TFunction } from "i18next";
import { useTranslation } from "react-i18next";
import { active } from "@/api/client";
import {
  LOCAL_HOST_ID,
  useHostRegistry,
  type HostId,
  type HostRuntime,
} from "@/api/hostContext";
import type {
  Conversation,
  SharedConversation,
  SharedConversations,
} from "@/api/types.gen";
import { ErrorNotice, Loading } from "@/components/common";
import { RuntimeIcon } from "@/components/RuntimeIcon";
import { tabIcons } from "@/components/workbench/WorkspaceTabs";
import { Button } from "@/components/ui/button";
import { Toggle } from "@/components/ui/toggle";
import {
  Tooltip,
  TooltipContent,
  TooltipProvider,
  TooltipTrigger,
} from "@/components/ui/tooltip";
import {
  conversationDraftKey,
  draftUpdatedAtIso,
  formatDraftPreview,
  hasConversationDraft,
  useComposerDraftSummary,
} from "@/features/chat/composerDraft";
import { draftChatId } from "@/features/chat/NewChat";
import { latestIsoTimestamp } from "./topicOrder";
import { isWorking } from "@/features/chat/RunStatus";
import {
  sharedConversationKey,
  sharedConversationsPath,
} from "@/features/chat/sharedConversations";
import { useEventCallback } from "@/hooks/useEventCallback";
import { cn } from "@/lib/utils";

import { pinId, type MultiHostRecentState } from "./useRecentState";
import { isConversationUnread } from "./useConversationReadState";
import { EraserFillIcon } from "./sidebarIcons";
import type { MenuTarget, SidebarNavigation } from "./AgentSidebarMenus";
import {
  rowMenuHandlers,
  type MenuAnchor,
} from "@/components/ui/action-context-menu";
import { displayChatTitle } from "@/features/chat/conversationTitle";
import {
  formatSessionWatchLabel,
  type SessionWatchSummary,
} from "@/features/chat/sessionWatchModel";
import { conversationIntent } from "@/features/chat/queries";
import type { DirectoryRow } from "./useAgentOrder";
import { PressStableList } from "./PressStableList";

type RecentDraftSource = {
  kind: "draft";
  agentId: string;
  chatId?: string;
  draftKey: string;
  preview?: undefined;
};
function isRecentDraft(
  source: RecentEntry["source"],
): source is RecentDraftSource {
  return "draftKey" in source;
}
type RecentTarget = Extract<
  MenuTarget,
  { kind: "conversation" | "shared" | "draft" }
>;
const sharedRefreshInterval = 3000;
const eagerRows = 24;
const emptyStringSet: ReadonlySet<string> = new Set();
const emptyReadCursors: Record<string, number> = {};

type RecentEntry = {
  entryKey: string;
  hostId: HostId;
  host: HostRuntime;
  deviceName?: string;
  source: Conversation | SharedConversation | RecentDraftSource;
  id: string;
  draftKey: string;
  hasDraft: boolean;
  title: string;
  origin: string;
  updatedAt: string;
  status?: string;
  watchSummary?: SessionWatchSummary;
  sequence?: number;
  finishedAt?: string;
};

function createRowObserver() {
  const pending = new WeakMap<Element, () => void>();
  let observer: IntersectionObserver;
  return (row: HTMLLIElement, reveal: () => void) => {
    observer ??= new IntersectionObserver(
      (entries) => {
        for (const { isIntersecting, target } of entries) {
          if (isIntersecting) pending.get(target)?.();
        }
      },
      { root: row.closest(".agent-list"), rootMargin: "480px 0px" },
    );
    pending.set(row, reveal);
    observer.observe(row);
    return () => {
      observer.unobserve(row);
      pending.delete(row);
    };
  };
}

export function RecentConversations({
  rows,
  showLocalShared,
  activitiesByHost,
  visible,
  selectedHostId,
  selected,
  selectedDraftKey,
  draftKeysByHost,
  draftActivityByHost,
  readCursorsByHost,
  protectedAttentionSessionsByHost,
  sessionWatchesBySession,
  onConversation,
  onOpenChat,
  onNewChat,
  onShared,
  recent,
  onMenu,
}: {
  rows: DirectoryRow[];
  showLocalShared: boolean;
  activitiesByHost: ReadonlyMap<HostId, WorkbenchOverview>;
  visible: boolean;
  recent: MultiHostRecentState;
  draftKeysByHost: ReadonlyMap<HostId, ReadonlySet<string>>;
  draftActivityByHost: ReadonlyMap<HostId, ReadonlyMap<string, number>>;
  onMenu: (anchor: MenuAnchor, target: MenuTarget) => void;
  selectedHostId: HostId;
  selected?: string;
  selectedDraftKey?: string;
  readCursorsByHost: ReadonlyMap<HostId, Record<string, number>>;
  protectedAttentionSessionsByHost?: ReadonlyMap<HostId, ReadonlySet<string>>;
  sessionWatchesBySession?: ReadonlyMap<string, SessionWatchSummary>;
  onConversation: (hostId: HostId, conversation: Conversation) => void;
  onOpenChat: SidebarNavigation["onOpenChat"];
  onNewChat: SidebarNavigation["onNewChat"];
  onShared: (conversation: SharedConversation) => void;
}) {
  const { t, i18n } = useTranslation();
  const registry = useHostRegistry();
  const localHost = registry.localHost;
  const [observeRow] = useState(createRowObserver);
  const [today, setToday] = useState(() => {
    const date = new Date();
    date.setHours(0, 0, 0, 0);
    return date;
  });
  useEffect(() => {
    const next = new Date(today);
    next.setDate(next.getDate() + 1);
    const timer = window.setTimeout(
      () => {
        const date = new Date();
        date.setHours(0, 0, 0, 0);
        setToday(date);
      },
      Math.max(0, next.getTime() - Date.now()),
    );
    return () => window.clearTimeout(timer);
  }, [today]);

  const sources = useQuery({
    queryKey: ["shared-conversations"],
    queryFn: ({ signal }) =>
      localHost!.api<SharedConversations>(
        sharedConversationsPath,
        undefined,
        "GET",
        signal,
      ),
    enabled: visible && showLocalShared && localHost !== null,
    subscribed: visible,
    refetchOnWindowFocus: true,
    refetchInterval: visible ? sharedRefreshInterval : false,
    staleTime: sharedRefreshInterval,
    retry: false,
  });

  const openEntry = useEventCallback((target: RecentTarget) => {
    if (target.kind === "shared") onShared(target.session);
    else if (target.kind === "draft") {
      if (target.chatId) onOpenChat(target.hostId, target.chatId);
      else onNewChat(target.hostId, target.agentId);
    } else onConversation(target.hostId, target.conversation);
  });

  const { groups, priority, eagerIds } = useMemo(() => {
    const entries: RecentEntry[] = [];
    const rowsByHost = new Map<HostId, DirectoryRow[]>();
    for (const row of rows) {
      const list = rowsByHost.get(row.hostId);
      if (list) list.push(row);
      else rowsByHost.set(row.hostId, [row]);
    }

    for (const [hostId, hostRows] of rowsByHost) {
      const host = hostRows[0].host;
      const overview = activitiesByHost.get(hostId);
      if (!overview) continue;
      const deviceName = host.isRemote ? host.node?.name : undefined;
      const draftKeys = draftKeysByHost.get(hostId) ?? emptyStringSet;
      const draftActivity = draftActivityByHost.get(hostId);
      const visibleAgentIds = new Set(hostRows.map((row) => row.agent.id));
      const agentsById = new Map(
        hostRows.map((row) => [row.agent.id, row.agent]),
      );
      const chatsById = new Map(overview.chats.map((chat) => [chat.id, chat]));
      const pending = new Set(overview.requests.map((req) => req.sessionId));
      const statusBySession = new Map<string, string>();
      for (const run of overview.runs) {
        if (active(run.status)) {
          statusBySession.set(run.sessionId, run.status);
        } else if (run.waiting && !statusBySession.has(run.sessionId)) {
          statusBySession.set(
            run.sessionId,
            run.waitingBlocked ? "waiting_blocked" : "waiting",
          );
        }
      }
      const mainChats = new Set<string>();
      for (const conversation of overview.conversations) {
        if (!visibleAgentIds.has(conversation.agentId)) continue;
        const agent = agentsById.get(conversation.agentId);
        const chat = chatsById.get(conversation.chatId);
        if (!agent || agent.archived || !chat) continue;
        if (conversation.kind === "main") mainChats.add(conversation.chatId);
        const topic = conversation.kind === "topic";
        const messageAt = conversation.messageAt || chat.updatedAt;
        const sequence = conversation.unreadSequence;
        // Older saved activity predates the completion timestamp.
        const finishedAt =
          conversation.finishedAt ?? (sequence ? messageAt : undefined);
        const draftKey = draftKeys.has(conversation.id)
          ? conversation.id
          : conversationDraftKey(conversation);
        const hasDraft = hasConversationDraft(draftKeys, conversation);
        const draftIso = hasDraft
          ? draftUpdatedAtIso(draftActivity?.get(draftKey))
          : undefined;
        entries.push({
          entryKey: `${hostId}:${conversation.id}`,
          hostId,
          host,
          deviceName,
          source: conversation,
          id: conversation.id,
          draftKey,
          hasDraft,
          title: topic
            ? conversation.title || t("chat.topic")
            : displayChatTitle(chat, t),
          origin: topic
            ? `${agent.name} · ${displayChatTitle(chat, t)}`
            : agent.name,
          updatedAt: latestIsoTimestamp(finishedAt, messageAt, draftIso),
          status: pending.has(conversation.id)
            ? "waiting_user"
            : statusBySession.get(conversation.id),
          watchSummary:
            hostId === LOCAL_HOST_ID
              ? sessionWatchesBySession?.get(conversation.id)
              : undefined,
          sequence,
          finishedAt,
        });
      }
      for (const row of hostRows) {
        const agent = row.agent;
        if (agent.archived) continue;
        const newChatKey = draftChatId(agent.id);
        if (draftKeys.has(newChatKey)) {
          entries.push({
            entryKey: `${hostId}:${newChatKey}`,
            hostId,
            host,
            deviceName,
            source: { kind: "draft", agentId: agent.id, draftKey: newChatKey },
            id: newChatKey,
            draftKey: newChatKey,
            hasDraft: true,
            title: t("workspace.newChat"),
            origin: agent.name,
            updatedAt: draftUpdatedAtIso(draftActivity?.get(newChatKey)) ?? "",
          });
        }
      }
      for (const chat of overview.chats) {
        if (
          !visibleAgentIds.has(chat.agentId) ||
          mainChats.has(chat.id) ||
          !draftKeys.has(chat.id)
        ) {
          continue;
        }
        const agent = agentsById.get(chat.agentId);
        if (!agent || agent.archived) continue;
        entries.push({
          entryKey: `${hostId}:${chat.id}`,
          hostId,
          host,
          deviceName,
          source: {
            kind: "draft",
            agentId: agent.id,
            chatId: chat.id,
            draftKey: chat.id,
          },
          id: chat.id,
          draftKey: chat.id,
          hasDraft: true,
          title: displayChatTitle(chat, t),
          origin: agent.name,
          updatedAt: latestIsoTimestamp(
            chat.updatedAt || chat.createdAt,
            draftUpdatedAtIso(draftActivity?.get(chat.id)),
          ),
        });
      }
    }

    // Native CLI shared conversations on the local machine.
    if (showLocalShared && localHost) {
      const localRecent = recent.forHost(LOCAL_HOST_ID);
      const localDraftKeys = draftKeysByHost.get(LOCAL_HOST_ID) ?? emptyStringSet;
      const localDraftActivity = draftActivityByHost.get(LOCAL_HOST_ID);
      const shared = new Map<string, SharedConversation>();
      for (const pin of localRecent.pins) {
        if (typeof pin !== "string")
          shared.set(sharedConversationKey(pin), { ...pin, activity: undefined });
      }
      for (const session of sources.data?.conversations ?? [])
        shared.set(sharedConversationKey(session), session);
      for (const [id, session] of shared) {
        const directory =
          session.cwd.split(/[\\/]/).filter(Boolean).at(-1) ?? "";
        const hasDraft = localDraftKeys.has(id);
        entries.push({
          entryKey: `${LOCAL_HOST_ID}:${id}`,
          hostId: LOCAL_HOST_ID,
          host: localHost,
          id,
          draftKey: id,
          hasDraft,
          source: session,
          title: session.title || t("shared.untitled"),
          origin: directory,
          updatedAt: latestIsoTimestamp(
            session.updatedAt,
            hasDraft
              ? draftUpdatedAtIso(localDraftActivity?.get(id))
              : undefined,
          ),
          status: session.activity?.status,
        });
      }
    }

    const entryTime = (entry: RecentEntry) =>
      Date.parse(entry.updatedAt) ||
      (isRecentDraft(entry.source) && !entry.source.chatId
        ? Number.MAX_SAFE_INTEGER
        : 0);
    entries.sort((a, b) => entryTime(b) - entryTime(a));

    const todayKey = today.toDateString();
    const yesterday = new Date(today);
    yesterday.setDate(yesterday.getDate() - 1);
    const yesterdayKey = yesterday.toDateString();
    const priority: RecentEntry[] = [];
    const pinnedEntries = new Map<string, RecentEntry>();
    const dates = new Map<string, { title: string; entries: RecentEntry[] }>();

    for (const entry of entries) {
      const hostRecent = recent.forHost(entry.hostId);
      if (hostRecent.pinnedIds.has(entry.id)) {
        pinnedEntries.set(entry.entryKey, entry);
      } else if (
        entry.hasDraft ||
        entry.status ||
        entry.watchSummary?.hasActive ||
        (entry.finishedAt &&
          Date.parse(entry.finishedAt) >= today.getTime() &&
          (entry.sequence ?? 0) > (hostRecent.cleared[entry.id] ?? 0))
      ) {
        priority.push(entry);
      } else {
        const date = new Date(entry.updatedAt);
        const day = date.toDateString();
        const group = dates.get(day);
        if (group) {
          group.entries.push(entry);
          continue;
        }
        const title =
          day === todayKey
            ? t("agents.recentToday")
            : day === yesterdayKey
              ? t("agents.recentYesterday")
              : Number.isFinite(date.getTime())
                ? date.toLocaleDateString(i18n.language, {
                    month: "short",
                    day: "numeric",
                    ...(date.getFullYear() !== today.getFullYear() && {
                      year: "numeric",
                    }),
                  })
                : t("agents.recentEarlier");
        dates.set(day, { title, entries: [entry] });
      }
    }

    // Order pinned items by each host's pin order, preserving host ordering.
    const orderedPinned: RecentEntry[] = [];
    const seenPinned = new Set<string>();
    for (const host of registry.hosts) {
      const hostRecent = recent.forHost(host.id);
      for (const pin of hostRecent.pins) {
        const key = `${host.id}:${pinId(pin)}`;
        const entry = pinnedEntries.get(key);
        if (entry && !seenPinned.has(key)) {
          seenPinned.add(key);
          orderedPinned.push(entry);
        }
      }
    }
    for (const [key, entry] of pinnedEntries) {
      if (!seenPinned.has(key)) orderedPinned.push(entry);
    }

    const groups = [
      { id: "priority", title: t("agents.recentPriority"), entries: priority },
      { id: "pinned", title: t("agents.recentPinned"), entries: orderedPinned },
      ...Array.from(dates, ([id, group]) => ({ id, ...group })),
    ];
    const eagerIds = new Set<string>();
    for (const { entries } of groups) {
      for (const { entryKey } of entries.slice(0, eagerRows - eagerIds.size))
        eagerIds.add(entryKey);
      if (eagerIds.size === eagerRows) break;
    }
    return {
      groups: groups.filter((group) => group.entries.length),
      priority,
      eagerIds,
    };
  }, [
    rows,
    showLocalShared,
    localHost,
    registry.hosts,
    activitiesByHost,
    sources.data,
    recent.byHost,
    draftKeysByHost,
    draftActivityByHost,
    sessionWatchesBySession,
    today,
    i18n.language,
    t,
  ]);

  const isUnread = (entry: RecentEntry) => {
    const hostCursors =
      readCursorsByHost.get(entry.hostId) ?? emptyReadCursors;
    if ("runtime" in entry.source || isRecentDraft(entry.source)) {
      return (entry.sequence ?? 0) > (hostCursors[entry.id] ?? 0);
    }
    return isConversationUnread(entry.source, hostCursors[entry.id] ?? 0);
  };

  const clearableByHost = useMemo(() => {
    const map = new Map<HostId, Conversation[]>();
    for (const entry of priority) {
      if (
        entry.hasDraft ||
        entry.status ||
        entry.watchSummary?.hasActive ||
        isUnread(entry) ||
        "runtime" in entry.source ||
        isRecentDraft(entry.source) ||
        protectedAttentionSessionsByHost?.get(entry.hostId)?.has(entry.id)
      ) {
        continue;
      }
      const list = map.get(entry.hostId);
      if (list) list.push(entry.source);
      else map.set(entry.hostId, [entry.source]);
    }
    return map;
  }, [priority, readCursorsByHost, protectedAttentionSessionsByHost]);

  const hasClearable = clearableByHost.size > 0;
  const clearAllRead = () => {
    for (const [hostId, items] of clearableByHost) {
      recent.clearConversations(hostId, items);
    }
  };
  const anyOverview = activitiesByHost.size > 0;
  const clearLabel = t("agents.clearReadChats");

  const list = (
    <TooltipProvider delayDuration={350}>
      {!groups.length && (!anyOverview || (showLocalShared && sources.isLoading)) && (
        <Loading />
      )}
      {groups.map(({ id, title, entries }) => (
        <section key={id} aria-label={title} className="not-first:mt-3">
          <div className="flex h-8 items-center justify-between gap-2 px-2 text-muted-foreground">
            <h2 className="truncate text-xs font-medium">{title}</h2>
            {id === "priority" && (
              <Tooltip>
                <TooltipTrigger asChild>
                  <span>
                    <Button
                      variant="ghost"
                      size="icon-xs"
                      className="agent-fill-action"
                      aria-label={clearLabel}
                      disabled={!hasClearable}
                      onClick={clearAllRead}
                    >
                      <EraserFillIcon />
                    </Button>
                  </span>
                </TooltipTrigger>
                <TooltipContent>{clearLabel}</TooltipContent>
              </Tooltip>
            )}
          </div>
          <ul>
            {entries.map((entry) => (
              <RecentConversationRow
                key={entry.entryKey}
                observe={eagerIds.has(entry.entryKey) ? undefined : observeRow}
                t={t}
                entryKey={entry.entryKey}
                hostId={entry.hostId}
                host={entry.host}
                deviceName={entry.deviceName}
                id={entry.id}
                draftKey={entry.draftKey}
                hasDraft={entry.hasDraft}
                source={entry.source}
                title={entry.title}
                origin={entry.origin}
                status={entry.status}
                watchSummary={entry.watchSummary}
                selected={
                  entry.hostId === selectedHostId &&
                  (isRecentDraft(entry.source)
                    ? selectedDraftKey === entry.draftKey
                    : selected === entry.id)
                }
                unread={isUnread(entry)}
                isPinned={recent.forHost(entry.hostId).pinnedIds.has(entry.id)}
                setPinned={recent.setPinned}
                onOpen={openEntry}
                onMenu={onMenu}
              />
            ))}
          </ul>
        </section>
      ))}
      {anyOverview && !(showLocalShared && sources.isLoading) && !groups.length && (
        <p className="sidebar-empty">{t("shared.empty")}</p>
      )}
      {showLocalShared && sources.error && (
        <ErrorNotice
          error={sources.error}
          retry={() => void sources.refetch()}
        />
      )}
      {showLocalShared && !!sources.data?.unavailable.length && (
        <p role="status" className="sidebar-empty">
          {t("shared.sourceUnavailable", {
            sources: sources.data.unavailable.join(", "),
          })}
        </p>
      )}
    </TooltipProvider>
  );
  return <PressStableList>{list}</PressStableList>;
}

const RecentConversationRow = memo(function RecentConversationRow({
  entryKey,
  hostId,
  host,
  deviceName,
  observe,
  t,
  id,
  draftKey,
  hasDraft,
  source,
  title,
  origin,
  status,
  watchSummary,
  selected,
  unread,
  isPinned,
  setPinned,
  onOpen,
  onMenu,
}: Pick<
  RecentEntry,
  | "entryKey"
  | "hostId"
  | "host"
  | "deviceName"
  | "id"
  | "draftKey"
  | "hasDraft"
  | "source"
  | "title"
  | "origin"
  | "status"
  | "watchSummary"
> & {
  observe?: ReturnType<typeof createRowObserver>;
  t: TFunction;
  selected: boolean;
  unread: boolean;
  isPinned: boolean;
  setPinned: MultiHostRecentState["setPinned"];
  onOpen: (target: RecentTarget) => void;
  onMenu: (anchor: MenuAnchor, target: MenuTarget) => void;
}) {
  const [revealed, setRevealed] = useState(false);
  const detailed = !observe || revealed || selected;
  const reveal = useCallback(() => setRevealed(true), []);
  const rowRef = useCallback(
    (row: HTMLLIElement | null) => {
      if (row && !detailed) return observe?.(row, reveal);
    },
    [observe, detailed, reveal],
  );
  const draftSummary = useComposerDraftSummary(
    hasDraft ? draftKey : undefined,
    host.draftPrefix,
  );
  const draftPreview = hasDraft ? formatDraftPreview(draftSummary, t) : "";
  const isDraftOnly = isRecentDraft(source);
  const target: RecentTarget =
    "runtime" in source
      ? {
          kind: "shared",
          session: source,
          draftKey: hasDraft ? draftKey : undefined,
        }
      : isRecentDraft(source)
        ? {
            kind: "draft",
            hostId,
            agentId: source.agentId,
            chatId: source.chatId,
            draftKey: source.draftKey,
            title,
          }
        : {
            kind: "conversation",
            hostId,
            conversation: source,
            draftKey: hasDraft ? draftKey : undefined,
          };
  const ConversationIcon =
    tabIcons[
      target.kind === "conversation" && target.conversation.kind === "topic"
        ? "topic"
        : "chat"
    ];
  const summary = source.preview || origin;
  const pinLabel = t(
    isPinned ? "agents.unpinConversation" : "agents.pinConversation",
  );
  const pinButtonId = `recent-pin-${encodeURIComponent(entryKey)}`;
  const waiting = status === "waiting";
  const waitingBlocked = status === "waiting_blocked";
  const StatusIcon =
    status === "waiting_user"
      ? CirclePause
      : waitingBlocked
        ? CircleAlert
        : waiting
          ? Clock
          : status === "unknown"
            ? CircleHelp
            : status && isWorking(status)
              ? LoaderCircle
              : undefined;
  const statusLabel = waitingBlocked
    ? t("after.statusBlocked")
    : waiting
      ? t("after.statusWaiting")
      : status
        ? t(`status.${status}`)
        : "";
  const draftTitle = hasDraft
    ? draftPreview
      ? t("agents.draftPreview", { preview: draftPreview })
      : t("agents.draft")
    : "";
  const watchLabel = formatSessionWatchLabel(watchSummary, t);
  return (
    <li
      ref={rowRef}
      className="recent-row relative"
      data-deferred={detailed ? undefined : ""}
      onFocusCapture={detailed ? undefined : reveal}
    >
      <button
        type="button"
        className={cn(
          "agent-contact conversation-contact recent-conversation",
          selected && "selected",
        )}
        aria-current={selected ? "true" : undefined}
        aria-label={
          detailed
            ? undefined
            : [
                title,
                deviceName,
                (hasDraft || source.preview) && origin,
                watchLabel,
                draftTitle,
                unread && t("agents.unread"),
                statusLabel,
                !hasDraft && summary,
              ]
                .filter(Boolean)
                .join(" ")
        }
        data-session-id={isDraftOnly ? undefined : id}
        data-draft={hasDraft ? "true" : undefined}
        data-draft-key={draftKey}
        data-watch={
          watchSummary
            ? watchSummary.hasActive
              ? "active"
              : "paused"
            : undefined
        }
        title={[
          title,
          target.kind === "shared" ? target.session.cwd || origin : origin,
          deviceName,
          watchLabel,
          draftTitle,
        ]
          .filter(Boolean)
          .join("\n")}
        {...rowMenuHandlers((anchor) => onMenu(anchor, target))}
        {...(host.capabilities.online &&
          target.kind === "conversation" &&
          conversationIntent(
            target.conversation.chatId,
            target.conversation.id,
            host.client,
          ))}
        onClick={() => onOpen(target)}
      >
        {detailed ? (
          <span className="conversation-content">
            <span className="contact-name">
              <span
                aria-hidden="true"
                className="shrink-0 text-muted-foreground"
              >
                {target.kind === "shared" ? (
                  <RuntimeIcon provider={target.session.runtime} size={12} />
                ) : (
                  <ConversationIcon size={12} />
                )}
              </span>
              <span className="flex h-[1lh] min-w-0 flex-1 flex-wrap gap-x-1.5 overflow-hidden">
                <span className="max-w-full truncate">{title}</span>
                {(hasDraft || source.preview) && origin && (
                  <span className="max-w-full truncate font-normal text-muted-foreground">
                    {origin}
                  </span>
                )}
              </span>
              {deviceName && (
                <span className="max-w-[45%] shrink-0 truncate text-[11px] font-normal text-muted-foreground">
                  {deviceName}
                </span>
              )}
              {watchSummary && (
                <Radio
                  className={cn(
                    "agent-watch",
                    !watchSummary.hasActive && "agent-watch-paused",
                  )}
                  role="img"
                  aria-label={watchLabel}
                />
              )}
              {unread && (
                <span
                  className="agent-unread shrink-0"
                  role="img"
                  aria-label={t("agents.unread")}
                />
              )}
              {StatusIcon && (
                <StatusIcon
                  className={cn(
                    "size-3.5 shrink-0",
                    waitingBlocked
                      ? "text-destructive"
                      : "text-muted-foreground",
                    StatusIcon === LoaderCircle &&
                      "animate-spin motion-reduce:animate-none",
                  )}
                  aria-label={statusLabel}
                  role="img"
                />
              )}
            </span>
            {(hasDraft || summary) && (
              <span className="conversation-origin">
                <span
                  className={cn(
                    "min-w-0",
                    hasDraft || source.preview
                      ? "line-clamp-2 wrap-anywhere"
                      : "truncate",
                  )}
                >
                  {hasDraft && (
                    <span className="recent-draft-label">
                      {t("agents.draft")}
                    </span>
                  )}
                  {hasDraft ? draftPreview || summary : summary}
                </span>
              </span>
            )}
          </span>
        ) : (
          <span className="conversation-content">
            <span className="contact-name truncate">{title}</span>
            {(hasDraft || summary) && (
              <span className="conversation-origin truncate">
                {hasDraft ? draftTitle : summary}
              </span>
            )}
          </span>
        )}
      </button>
      {!isDraftOnly && (
        <Toggle
          id={pinButtonId}
          size="sm"
          className="recent-pin absolute end-1 top-1 size-7 min-w-0 p-0 text-muted-foreground"
          pressed={isPinned}
          aria-label={pinLabel}
          title={pinLabel}
          onPressedChange={(pressed) => {
            const focused = document
              .getElementById(pinButtonId)
              ?.matches(":focus-visible");
            setPinned(
              hostId,
              target.kind === "shared" ? target.session : id,
              pressed,
            );
            if (focused)
              window.requestAnimationFrame(() =>
                document.getElementById(pinButtonId)?.focus(),
              );
          }}
        >
          {detailed && <Pin className={cn(isPinned && "fill-current")} />}
        </Toggle>
      )}
    </li>
  );
});
