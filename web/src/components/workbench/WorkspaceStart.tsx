import { displayChatTitle } from "@/features/chat/conversationTitle";
import type { TFunction } from "i18next";
import { useMemo, useRef, useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import {
  ArrowRight,
  ChevronDown,
  History,
  LogIn,
  MessageCircle,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { localQueryClient } from "@/api/client";
import { useHost } from "@/api/hostContext";
import type {
  Agent,
  Chat,
  Conversation,
  SharedConversation,
  SharedConversations,
} from "@/api/types.gen";
import { RuntimeIcon } from "@/components/RuntimeIcon";
import { Button } from "@/components/ui/button";
import { AgentAvatar } from "@/features/agents/AgentAvatar";
import {
  ImagePreview,
  ImagePreviewProvider,
} from "@/features/chat/ImagePreview";
import { formatCompactTime } from "@/features/chat/messageTime";
import { NewChatComposer } from "@/features/chat/NewChat";
import { sharedConversationsPath } from "@/features/chat/sharedConversations";
import {
  connectionsQuery,
  useRuntimeProbesEnabled,
} from "@/features/runtime/queries";
import type { WorkspaceTool } from "@/features/settings/Preferences";
import { useProviderLogin } from "@/features/settings/ProviderLogin";
import { directoryName } from "@/lib/paths";
import {
  ChatSourceIcon,
  chatSourceBadgeLabel,
} from "./ChatSourceIcon";
import { classifyChatSource, type ChatSourceBadge } from "./chatHistoryModel";
import { ExternalMcpImportStrip } from "./ExternalMcpImportStrip";
import { toolTab } from "./WorkspaceActions";
import { tabIcons } from "./WorkspaceTabs";
import type { WorkspaceTab } from "./useWorkspaces";

const recentPageSize = 5;
const sharedSessionPreviewLimit = 5;
const tools = ["files", "profile", "terminal"] as const;

type RecentConversation = {
  chatId: string;
  topicId?: string;
  title: string;
  sourceBadge?: ChatSourceBadge;
  sourceLabel?: string;
  lastActive: number;
};

function recentConversations(
  agentId: string,
  chats: Chat[],
  conversations: Conversation[],
  t: TFunction,
): RecentConversation[] {
  const byChatId = new Map(
    chats.map((chat) => {
      const { badge } = classifyChatSource(chat);
      return [
        chat.id,
        {
          chatId: chat.id,
          title: displayChatTitle(chat, t),
          sourceBadge: badge,
          sourceLabel: chatSourceBadgeLabel(badge, t),
          lastActive: Date.parse(chat.updatedAt) || 0,
        },
      ];
    }),
  );
  const topics: RecentConversation[] = [];
  for (const conversation of conversations) {
    if (conversation.agentId !== agentId) continue;
    const chat = byChatId.get(conversation.chatId);
    if (!chat) continue;
    const lastActive = Date.parse(conversation.messageAt) || 0;
    if (conversation.kind === "main") {
      chat.lastActive = Math.max(chat.lastActive, lastActive);
    } else if (conversation.kind === "topic") {
      topics.push({
        chatId: conversation.chatId,
        topicId: conversation.id,
        title: conversation.title,
        lastActive,
      });
    }
  }
  return [...byChatId.values(), ...topics].sort(
    (a, b) => b.lastActive - a.lastActive,
  );
}

export function WorkspaceStart({
  agent,
  agents,
  chats,
  conversations,
  visible,
  defaultToMain,
  hasDraft,
  allowedTools,
  onFocus,
  onOpenDraft,
  onConversation,
  onShared,
  onOpen,
  onSent,
}: {
  agent: Agent;
  agents: Agent[];
  chats: Chat[];
  conversations: Conversation[];
  visible: boolean;
  defaultToMain?: boolean;
  hasDraft: boolean;
  allowedTools?: readonly WorkspaceTool[];
  onFocus: () => void;
  onOpenDraft: () => void;
  onConversation: (chatId: string, topicId?: string) => void;
  onShared?: (conversation: SharedConversation) => void;
  onOpen: (tab: WorkspaceTab) => void;
  onSent: (chatId: string) => void;
}) {
  const { t, i18n } = useTranslation();
  const host = useHost();
  const isLocal = !host.isRemote;
  const visibleTools = allowedTools
    ? tools.filter((kind) => allowedTools.includes(kind))
    : tools;
  const openDraft = !agent.archived && hasDraft;
  const [limit, setLimit] = useState(recentPageSize);
  const list = useRef<HTMLUListElement>(null);
  const recent = useMemo(
    () => recentConversations(agent.id, chats, conversations, t),
    [agent.id, chats, conversations, t],
  );

  // Non-blocking login status check for local host runtimes (respects initial setup probe gate).
  const probesEnabled = useRuntimeProbesEnabled();
  const connections = useQuery({
    ...connectionsQuery,
    enabled: visible && isLocal && !agent.archived && probesEnabled,
  });
  const login = useProviderLogin(visible && isLocal);

  const currentProvider = useMemo(
    () => connections.data?.find((p) => p.id === agent.profile.provider),
    [connections.data, agent.profile.provider],
  );
  const showSignedOutBanner = Boolean(
    isLocal &&
      !agent.archived &&
      currentProvider?.available &&
      currentProvider.installed &&
      currentProvider.loginStatus === "signedOut",
  );
  const readyAlternative = useMemo(
    () =>
      showSignedOutBanner
        ? connections.data?.find(
            (p) =>
              p.id !== currentProvider?.id &&
              p.available &&
              p.installed &&
              p.loginStatus === "signedIn",
          )
        : undefined,
    [connections.data, currentProvider?.id, showSignedOutBanner],
  );

  const switchProvider = useMutation({
    mutationFn: (providerId: string) =>
      host.api(
        `/agents/${encodeURIComponent(agent.id)}/selection`,
        { provider: providerId },
        "PUT",
      ),
    onSuccess: (_, providerId) => {
      const target = connections.data?.find((p) => p.id === providerId);
      void localQueryClient.invalidateQueries({ queryKey: ["overview"] });
      if (target) {
        toast.success(
          t("onboarding.auth.switchedToast", { name: target.name }),
        );
      }
    },
    onError: (err) => {
      toast.error(err instanceof Error ? err.message : t("common.error"));
    },
  });

  // Surface recent native CLI sessions only before Lever has its own chats.
  const sharedQuery = useQuery({
    queryKey: ["shared-conversations"],
    queryFn: ({ signal }) =>
      host.api<SharedConversations>(
        sharedConversationsPath,
        undefined,
        "GET",
        signal,
      ),
    enabled:
      visible &&
      isLocal &&
      probesEnabled &&
      recent.length === 0 &&
      Boolean(onShared),
    staleTime: 10_000,
    retry: false,
  });
  const sharedSessions = useMemo(
    () =>
      recent.length === 0 && isLocal && onShared
        ? (sharedQuery.data?.conversations ?? []).slice(
            0,
            sharedSessionPreviewLimit,
          )
        : [],
    [isLocal, onShared, recent.length, sharedQuery.data?.conversations],
  );

  function loadMore() {
    setLimit(limit + recentPageSize);
    requestAnimationFrame(() =>
      list.current?.children.item(limit)?.querySelector("button")?.focus(),
    );
  }
  return (
    <div
      className="workspace-start"
      data-pane="main"
      inert={!visible}
      aria-hidden={!visible}
      onPointerDown={onFocus}
      onFocusCapture={onFocus}
    >
      <ImagePreviewProvider>
        <div className="flex min-h-0 flex-1 flex-col overflow-auto px-(--page-gutter) pt-6 pb-[clamp(24px,8vh,80px)]">
          <div className="mx-auto my-auto w-full max-w-[40rem] shrink-0">
            <header className="mb-4 flex items-center gap-3">
              <AgentAvatar agent={agent} />
              <div className="min-w-0">
                <h2
                  className="truncate text-lg leading-tight font-semibold tracking-tight outline-none"
                  title={agent.name}
                  tabIndex={-1}
                >
                  {agent.name}
                </h2>
                <p className="text-xs text-muted-foreground">
                  {t("workspace.label")}
                </p>
              </div>
            </header>
            {showSignedOutBanner && currentProvider && (
              <div
                role="status"
                className="mb-2.5 flex flex-wrap items-center justify-between gap-2 rounded-xl border border-(--status-attention)/30 bg-(--status-attention)/[0.07] px-3 py-2"
              >
                <div className="flex min-w-0 items-center gap-2 text-[12.5px] text-foreground">
                  <span
                    className="size-[7px] shrink-0 rounded-full bg-(--status-attention)"
                    aria-hidden="true"
                  />
                  <span className="truncate">
                    {t("onboarding.auth.signedOutBanner", {
                      name: currentProvider.name,
                    })}
                  </span>
                </div>
                <div className="flex shrink-0 items-center gap-1.5">
                  {currentProvider.canLogin && (
                    <Button
                      type="button"
                      size="xs"
                      onClick={() => login.open(currentProvider)}
                    >
                      <LogIn className="size-3" aria-hidden="true" />
                      {t("onboarding.auth.signInNow")}
                    </Button>
                  )}
                  {readyAlternative && (
                    <Button
                      type="button"
                      size="xs"
                      variant="outline"
                      disabled={switchProvider.isPending}
                      onClick={() => switchProvider.mutate(readyAlternative.id)}
                    >
                      {t("onboarding.auth.switchTo", {
                        name: readyAlternative.name,
                      })}
                    </Button>
                  )}
                </div>
              </div>
            )}
            {!agent.archived && !hasDraft && (
              <NewChatComposer
                defaultToMain={defaultToMain}
                agent={agent}
                agents={agents}
                visible={visible}
                onSent={onSent}
              />
            )}
            <div className="mt-3 flex flex-wrap gap-2">
              {openDraft && (
                <Button type="button" size="sm" onClick={onOpenDraft}>
                  <MessageCircle aria-hidden="true" />
                  {t("workspace.openDraft")}
                </Button>
              )}
              {visibleTools.map((kind) => {
                const Icon = tabIcons[kind];
                const label = t(`workspace.${kind}`);
                return (
                  <Button
                    key={kind}
                    type="button"
                    variant="outline"
                    size="sm"
                    aria-label={t("workspace.openTool", { tool: label })}
                    onClick={() => onOpen(toolTab(kind))}
                  >
                    <Icon aria-hidden="true" />
                    {label}
                  </Button>
                );
              })}
            </div>
            {isLocal && !agent.archived && (
              <ExternalMcpImportStrip visible={visible && probesEnabled} />
            )}
            {recent.length > 0 && (
              <section className="mt-6" aria-labelledby="workspace-recent">
                <h3
                  id="workspace-recent"
                  className="mb-2 flex items-center gap-2 text-xs font-medium text-muted-foreground"
                >
                  <History className="size-3.5" aria-hidden="true" />
                  {t("workspace.recentConversations")}
                </h3>
                <ul
                  ref={list}
                  className="divide-y divide-(--surface-border) rounded-xl border border-(--surface-border) bg-(--panel-background)"
                >
                  {recent.slice(0, limit).map(({ chatId, topicId, title, sourceBadge, sourceLabel }) => {
                    const TopicIcon = tabIcons.topic;
                    const label = title || t("chat.topic");
                    return (
                      <li key={topicId ?? chatId} className="p-0.5">
                        <Button
                          type="button"
                          variant="ghost"
                          className="min-h-10 w-full justify-start gap-3 px-3 text-left"
                          title={label}
                          onClick={() => onConversation(chatId, topicId)}
                        >
                          {topicId ? (
                            <TopicIcon
                              className="text-muted-foreground"
                              aria-hidden="true"
                            />
                          ) : (
                            <ChatSourceIcon
                              badge={sourceBadge ?? "user"}
                              size={16}
                              className="text-muted-foreground"
                            />
                          )}
                          <span className="min-w-0 flex-1 truncate">
                            {label}
                          </span>
                          <span className="text-xs font-normal text-muted-foreground">
                            {topicId
                              ? t("chat.topic")
                              : sourceLabel || t("workspace.chat")}
                          </span>
                          <ArrowRight
                            className="size-3.5 text-muted-foreground"
                            aria-hidden="true"
                          />
                        </Button>
                      </li>
                    );
                  })}
                </ul>
                {recent.length > limit && (
                  <Button
                    type="button"
                    variant="ghost"
                    size="sm"
                    className="mt-2 text-muted-foreground"
                    onClick={loadMore}
                  >
                    {t("workspace.loadMoreConversations")}
                    <ChevronDown aria-hidden="true" />
                  </Button>
                )}
              </section>
            )}
            {sharedSessions.length > 0 && onShared && (
              <section
                className="mt-6"
                aria-labelledby="workspace-shared-recent"
              >
                <div className="mb-2 flex items-center justify-between gap-2">
                  <h3
                    id="workspace-shared-recent"
                    className="flex items-center gap-2 text-xs font-medium text-muted-foreground"
                  >
                    <History className="size-3.5" aria-hidden="true" />
                    {t("onboarding.sharedSessions.title")}
                  </h3>
                  <span className="text-[11.5px] text-muted-foreground">
                    {t("onboarding.sharedSessions.hint")}
                  </span>
                </div>
                <ul className="divide-y divide-(--surface-border) rounded-xl border border-(--surface-border) bg-(--panel-background)">
                  {sharedSessions.map((session) => {
                    const label = session.title || t("shared.untitled");
                    const repo = session.cwd ? directoryName(session.cwd) : "";
                    const when = formatCompactTime(
                      session.updatedAt,
                      i18n.language,
                    );
                    return (
                      <li
                        key={`${session.provider}:${session.id}`}
                        className="p-0.5"
                      >
                        <Button
                          type="button"
                          variant="ghost"
                          className="min-h-10 w-full justify-start gap-2.5 px-3 text-left"
                          title={session.cwd ? `${label} (${session.cwd})` : label}
                          onClick={() => onShared(session)}
                        >
                          <RuntimeIcon
                            provider={{
                              pluginId: `lever.${session.runtime}`,
                              type: session.runtime,
                            }}
                            size={15}
                          />
                          <span className="min-w-0 flex-1 truncate">
                            {label}
                          </span>
                          {(repo || when) && (
                            <span className="flex shrink-0 items-center gap-1.5 text-xs font-normal text-muted-foreground">
                              {repo && (
                                <span className="max-w-32 truncate font-mono text-[11px]">
                                  {repo}
                                </span>
                              )}
                              {repo && when && <span aria-hidden="true">·</span>}
                              {when && <span>{when}</span>}
                            </span>
                          )}
                          <ArrowRight
                            className="size-3.5 shrink-0 text-muted-foreground"
                            aria-hidden="true"
                          />
                        </Button>
                      </li>
                    );
                  })}
                </ul>
              </section>
            )}
          </div>
        </div>
        <ImagePreview />
      </ImagePreviewProvider>
      {login.dialog}
    </div>
  );
}
