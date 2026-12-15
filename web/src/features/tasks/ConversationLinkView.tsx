import { createContext, useContext, useState } from "react";
import {
  ArrowUpRight,
  Columns2,
  GitBranch,
  MessageCircle,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { NodeViewWrapper, type NodeViewProps } from "@tiptap/react";
import type { Agent, Chat, Conversation } from "@/api/types.gen";
import { Button } from "@/components/ui/button";
import {
  HoverCard,
  HoverCardContent,
  HoverCardTrigger,
} from "@/components/ui/hover-card";
import { AgentAvatar } from "@/features/agents/AgentAvatar";
import { displayChatTitle } from "@/features/chat/conversationTitle";
import {
  conversationActivityMs,
  formatConversationPreviewTime,
  isConversationCleared,
  isConversationUnread,
  plainConversationPreview,
  readLocalRecentSnapshot,
} from "./noteConversationLink";

export type ConversationLinkKind = "topic" | "chat";

export type ConversationLinkRole = "user" | "assistant";

export type ConversationLinkAttrs = {
  id: string;
  chatId: string;
  kind: ConversationLinkKind;
  label: string;
  agentId: string;
  runId?: string;
  role?: ConversationLinkRole;
  itemId?: string;
  quote?: string;
  prefix?: string;
  suffix?: string;
};

export type NoteConversationStatus =
  | "running"
  | "attention"
  | "queued"
  | "paused";

export type NoteConversationsContextValue = {
  loaded: boolean;
  conversations: ReadonlyMap<string, Conversation>;
  chats: ReadonlyMap<string, Chat>;
  agents: ReadonlyMap<string, Agent>;
  statuses: ReadonlyMap<string, NoteConversationStatus>;
  canSplit?: boolean;
  previewDisabled?: boolean;
  onOpen: (attrs: ConversationLinkAttrs, mode?: "keep" | "other") => void;
};

export const NoteConversationsContext =
  createContext<NoteConversationsContextValue | null>(null);

export function ConversationLinkView({ node, editor }: NodeViewProps) {
  const { t, i18n } = useTranslation();
  const ctx = useContext(NoteConversationsContext);
  const [open, setOpen] = useState(false);
  const rawRole = node.attrs.role;
  const role: ConversationLinkRole | undefined =
    rawRole === "user" || rawRole === "assistant" ? rawRole : undefined;
  const attrs: ConversationLinkAttrs = {
    id: String(node.attrs.id ?? ""),
    chatId: String(node.attrs.chatId ?? ""),
    kind: node.attrs.kind === "chat" ? "chat" : "topic",
    label: String(node.attrs.label ?? ""),
    agentId: String(node.attrs.agentId ?? ""),
    ...(node.attrs.runId ? { runId: String(node.attrs.runId) } : {}),
    ...(role ? { role } : {}),
    ...(node.attrs.itemId ? { itemId: String(node.attrs.itemId) } : {}),
    ...(node.attrs.quote ? { quote: String(node.attrs.quote) } : {}),
    ...(node.attrs.prefix ? { prefix: String(node.attrs.prefix) } : {}),
    ...(node.attrs.suffix ? { suffix: String(node.attrs.suffix) } : {}),
  };

  const session = ctx?.conversations.get(attrs.id);
  const kind: ConversationLinkKind = session
    ? session.kind === "topic"
      ? "topic"
      : "chat"
    : attrs.kind;
  const chatId = session?.chatId || attrs.chatId;
  const chat = chatId ? ctx?.chats.get(chatId) : undefined;
  const agent = ctx?.agents.get(session?.agentId || attrs.agentId);
  const unavailable = Boolean(ctx?.loaded && (!session || !chat));
  const status = session && chat ? ctx?.statuses.get(attrs.id) : undefined;
  const pillDotStatus =
    status === "running" || status === "attention" ? status : undefined;
  const cleared = session
    ? isConversationCleared(session, {
        local: readLocalRecentSnapshot(),
        active:
          status === "running" ||
          status === "attention" ||
          status === "queued",
      })
    : false;
  const unread = Boolean(
    session && chat && !status && !cleared && isConversationUnread(session),
  );
  const fallbackLabel =
    attrs.label || t(kind === "topic" ? "chat.topic" : "workspace.chat");
  const chatTitle = chat ? displayChatTitle(chat, t) : "";
  const displayTitle = session
    ? kind === "topic"
      ? session.title || fallbackLabel
      : chatTitle || fallbackLabel
    : fallbackLabel;

  const Icon = MessageCircle;
  const resolvedAttrs: ConversationLinkAttrs = {
    id: attrs.id,
    chatId,
    kind,
    label: displayTitle,
    agentId: session?.agentId || attrs.agentId,
    ...(attrs.runId ? { runId: attrs.runId } : {}),
    ...(attrs.role ? { role: attrs.role } : {}),
    ...(attrs.itemId ? { itemId: attrs.itemId } : {}),
    ...(attrs.quote ? { quote: attrs.quote } : {}),
    ...(attrs.prefix ? { prefix: attrs.prefix } : {}),
    ...(attrs.suffix ? { suffix: attrs.suffix } : {}),
  };

  const inner = (
    <>
      <Icon className="task-conversation-link-icon" aria-hidden="true" />
      <span className="task-conversation-link-name">{displayTitle}</span>
      {pillDotStatus && (
        <span
          className="task-conversation-link-dot"
          data-status={pillDotStatus}
          aria-hidden="true"
        />
      )}
    </>
  );

  const effectiveOpen = Boolean(ctx && open && !ctx.previewDisabled);
  const handleOpenChange = (next: boolean) => {
    if (next && (ctx?.previewDisabled || editor.view.composing)) {
      setOpen(false);
      return;
    }
    setOpen(next);
  };

  const openConversation = (mode?: "keep" | "other") => {
    if (!ctx) return;
    setOpen(false);
    ctx.onOpen(resolvedAttrs, mode);
  };

  const statusBadge = unavailable
    ? {
        tone: "unavailable" as const,
        label: t("tasks.conversationUnavailableShort"),
        title: t("tasks.conversationUnavailable"),
      }
    : status === "attention"
      ? {
          tone: "attention" as const,
          label: t("tasks.status.attention"),
        }
      : status === "running"
        ? {
            tone: "running" as const,
            label: t("status.running"),
          }
        : status === "queued"
          ? {
              tone: "neutral" as const,
              label: t("status.queued"),
            }
          : status === "paused"
            ? {
                tone: "neutral" as const,
                label: t("status.paused"),
              }
            : unread
              ? {
                  tone: "unread" as const,
                  label: t("tasks.conversationUnread"),
                  title: t("agents.unread"),
                }
              : cleared
                ? {
                    tone: "neutral" as const,
                    label: t("tasks.conversationCleared"),
                  }
                : undefined;

  const previewText =
    effectiveOpen && session && !unavailable
      ? plainConversationPreview(session.preview)
      : "";
  const placeholderText = unavailable
    ? t("tasks.conversationUnavailable")
    : session?.backgroundOnly
      ? t("tasks.conversationBackgroundOnly")
      : ctx?.loaded
        ? t("tasks.conversationNoPreview")
        : "";
  const activityMs =
    effectiveOpen && session && !unavailable
      ? conversationActivityMs(session, kind === "chat" ? chat?.updatedAt : undefined)
      : 0;
  const formattedTime = activityMs
    ? formatConversationPreviewTime(activityMs, i18n.language)
    : undefined;
  const kindLabel = t(kind === "topic" ? "chat.topic" : "workspace.chat");
  const worktreeLabel = session?.workingCopyId
    ? session.workingCopyName || t("tasks.conversationWorktree")
    : "";

  return (
    <NodeViewWrapper
      as="span"
      contentEditable={false}
      data-conversation-link={attrs.id}
      data-conversation-chat={chatId || undefined}
      data-conversation-kind={kind}
      data-conversation-agent={resolvedAttrs.agentId || undefined}
      data-conversation-label={displayTitle}
      data-conversation-run={attrs.runId || undefined}
      data-conversation-role={attrs.role || undefined}
      data-conversation-item={attrs.itemId || undefined}
      data-conversation-quote={attrs.quote || undefined}
      data-conversation-prefix={attrs.prefix || undefined}
      data-conversation-suffix={attrs.suffix || undefined}
    >
      {ctx ? (
        <HoverCard open={effectiveOpen} onOpenChange={handleOpenChange}>
          <HoverCardTrigger asChild>
            <Button
              type="button"
              variant="ghost"
              size="xs"
              className="task-conversation-link"
              data-unavailable={unavailable || undefined}
              data-cleared={cleared || undefined}
              aria-label={displayTitle}
              onMouseDown={(event) => event.preventDefault()}
              onClick={(event) => {
                event.stopPropagation();
                const openOther =
                  ctx.canSplit &&
                  (event.metaKey || event.ctrlKey || event.altKey);
                openConversation(openOther ? "other" : undefined);
              }}
            >
              {inner}
            </Button>
          </HoverCardTrigger>
          <HoverCardContent
            className="task-conversation-preview"
            data-conversation-preview={attrs.id}
            data-unavailable={unavailable || undefined}
            aria-label={displayTitle}
            onMouseDown={(event) => event.stopPropagation()}
          >
            <div className="task-conversation-preview-head">
              <div className="task-conversation-preview-title-row">
                <Icon
                  className="task-conversation-preview-icon"
                  aria-hidden="true"
                />
                <span className="task-conversation-preview-title">
                  {displayTitle}
                </span>
                {statusBadge && (
                  <span
                    className="task-conversation-preview-status"
                    data-tone={statusBadge.tone}
                    title={statusBadge.title}
                  >
                    {(statusBadge.tone === "running" ||
                      statusBadge.tone === "attention" ||
                      statusBadge.tone === "unread") && (
                      <span
                        className="task-conversation-preview-status-dot"
                        aria-hidden="true"
                      />
                    )}
                    {statusBadge.label}
                  </span>
                )}
              </div>
              <div className="task-conversation-preview-meta">
                {agent ? (
                  <span className="task-conversation-preview-meta-item">
                    <AgentAvatar agent={agent} size="xs" />
                    <span className="truncate">{agent.name}</span>
                  </span>
                ) : (
                  <span className="task-conversation-preview-meta-item">
                    {kindLabel}
                  </span>
                )}
                {!unavailable && kind === "topic" && chatTitle && (
                  <>
                    <span
                      className="task-conversation-preview-sep"
                      aria-hidden="true"
                    >
                      ·
                    </span>
                    <span
                      className="task-conversation-preview-meta-item truncate"
                      title={chatTitle}
                    >
                      {chatTitle}
                    </span>
                  </>
                )}
                {!unavailable && worktreeLabel && (
                  <>
                    <span
                      className="task-conversation-preview-sep"
                      aria-hidden="true"
                    >
                      ·
                    </span>
                    <span
                      className="task-conversation-preview-meta-item"
                      title={worktreeLabel}
                    >
                      <GitBranch className="size-3 shrink-0" aria-hidden="true" />
                      <span className="truncate">{worktreeLabel}</span>
                    </span>
                  </>
                )}
                {!unavailable && session?.comparison && (
                  <>
                    <span
                      className="task-conversation-preview-sep"
                      aria-hidden="true"
                    >
                      ·
                    </span>
                    <span className="task-conversation-preview-meta-item">
                      <Columns2 className="size-3 shrink-0" aria-hidden="true" />
                      <span>{t("chatHistory.badge.comparison")}</span>
                    </span>
                  </>
                )}
              </div>
            </div>

            {previewText ? (
              <p className="task-conversation-preview-body">{previewText}</p>
            ) : placeholderText ? (
              <p
                className="task-conversation-preview-body"
                data-muted="true"
              >
                {placeholderText}
              </p>
            ) : null}

            {!unavailable && (
              <div className="task-conversation-preview-foot">
                {formattedTime ? (
                  <time
                    className="task-conversation-preview-time tabular-nums"
                    dateTime={formattedTime.iso}
                    title={formattedTime.full}
                  >
                    {formattedTime.text}
                  </time>
                ) : (
                  <span className="task-conversation-preview-time">
                    {kindLabel}
                  </span>
                )}
                {session && chat && (
                  <div className="task-conversation-preview-actions">
                    {ctx.canSplit && (
                      <Button
                        type="button"
                        variant="ghost"
                        size="xs"
                        aria-label={t("chatHistory.openInOtherPane")}
                        title={t("chatHistory.openInOtherPane")}
                        onMouseDown={(event) => event.preventDefault()}
                        onClick={(event) => {
                          event.stopPropagation();
                          openConversation("other");
                        }}
                      >
                        <Columns2 data-icon="inline-start" aria-hidden="true" />
                        {t("tasks.conversationOpenSplit")}
                      </Button>
                    )}
                    <Button
                      type="button"
                      variant="ghost"
                      size="xs"
                      onMouseDown={(event) => event.preventDefault()}
                      onClick={(event) => {
                        event.stopPropagation();
                        openConversation();
                      }}
                    >
                      {t("tasks.conversationOpen")}
                      <ArrowUpRight data-icon="inline-end" aria-hidden="true" />
                    </Button>
                  </div>
                )}
              </div>
            )}
          </HoverCardContent>
        </HoverCard>
      ) : (
        <button
          type="button"
          className="task-conversation-link"
          aria-label={displayTitle}
          title={displayTitle}
          onMouseDown={(event) => event.preventDefault()}
        >
          {inner}
        </button>
      )}
    </NodeViewWrapper>
  );
}
