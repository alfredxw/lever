import { CornerUpLeft, MessagesCircle } from "lucide-react";
import { useTranslation } from "react-i18next";
import { useHost } from "@/api/hostContext";
import type { Agent, Session, TopicOpening, TopicSource } from "@/api/types.gen";
import { Button } from "@/components/ui/button";
import {
  Message,
  MessageContent,
  MessageHeader,
} from "@/components/ui/message";
import { MessageScrollerItem } from "@/components/ui/message-scroller";
import { AgentAvatar } from "@/features/agents/AgentAvatar";
import { ChatResponse, type OpenChatFile } from "./ChatResponse";
import { stripCitationMarkers } from "./chatCitations";
import { MessageActions, type MessageActionHandlers } from "./MessageActions";
import type { OpenRun } from "./DelegatedTasks";
import { UserMessage } from "./UserMessage";

export function TopicOpeningContent({
  opening,
  session,
  onOpenFile,
  onOpenRun,
}: {
  opening: TopicOpening;
  session: Session;
  onOpenFile: OpenChatFile;
  onOpenRun: OpenRun;
}) {
  const { t } = useTranslation();
  const brief = opening.brief.trim();
  if (!brief) return null;
  return (
    <MessageScrollerItem
      className="run-content"
      role="group"
      aria-label={t("chat.topicOpening")}
    >
      <div className="rounded-xl border border-border/70 bg-(--panel-background) px-4 py-3.5">
        <div className="mb-2 flex items-center justify-between gap-2">
          <span className="flex min-w-0 items-center gap-1.5 text-xs font-medium text-muted-foreground">
            <MessagesCircle className="size-3.5 shrink-0" aria-hidden />
            <span className="truncate">{t("chat.topicOpening")}</span>
          </span>
          {opening.originSessionId && (
            <Button
              type="button"
              variant="ghost"
              size="sm"
              className="h-7 shrink-0 px-2 text-xs text-muted-foreground"
              onClick={() =>
                onOpenRun(
                  {
                    chatId: session.chatId,
                    sessionId: opening.originSessionId ?? "",
                    runId: opening.originRunId ?? "",
                    agentId: session.agentId,
                    topic: Boolean(opening.originTopic),
                  },
                  t("chat.backToTopicOrigin"),
                )
              }
            >
              <CornerUpLeft data-icon="inline-start" />
              {t("chat.backToTopicOrigin")}
            </Button>
          )}
        </div>
        <div className="message-body">
          <ChatResponse
            runId={opening.originRunId || session.id}
            text={brief}
            running={false}
            session={session}
            onOpenFile={onOpenFile}
          />
        </div>
      </div>
    </MessageScrollerItem>
  );
}

export function TopicSourceContent({
  source,
  session,
  agent,
  onOpenFile,
  onQuote,
  onForward,
}: MessageActionHandlers & {
  source: TopicSource;
  session: Session;
  agent: Agent;
  onOpenFile: OpenChatFile;
}) {
  const { t } = useTranslation();
  const host = useHost();
  const { message, items } = source;
  const output = items
    .filter((item) => item.kind === "text")
    .map((item) => stripCitationMarkers(item.text))
    .join("\n\n");
  const userMessage = (entry: TopicSource["message"]) => (
    <UserMessage
      key={entry.id}
      sessionId={session.id}
      message={entry}
      archived={agent.archived}
      onQuote={onQuote}
      onForward={onForward}
    />
  );
  return (
    <MessageScrollerItem
      className="run-content"
      role="group"
      aria-label={t("chat.topicSource")}
    >
      {userMessage(message)}
      {items.length > 0 && (
        <Message
          className="agent-message"
          aria-label={agent.name}
          data-clip-host={host.id}
          data-clip-session={session.id}
          data-clip-run={message.id}
          data-clip-role="assistant"
        >
          <MessageContent className="gap-4">
            <MessageHeader className="agent-author gap-2 px-0">
              <AgentAvatar agent={agent} size="sm" />
              <span className="truncate">{agent.name}</span>
            </MessageHeader>
            <div className="message-body">
              {items.map((item) =>
                item.message ? (
                  userMessage(item.message)
                ) : (
                  <ChatResponse
                    key={item.id}
                    runId={message.id}
                    text={item.text}
                    citations={item.citations}
                    running={false}
                    session={session}
                    onOpenFile={onOpenFile}
                  />
                ),
              )}
            </div>
            <MessageActions
              sessionId={session.id}
              message={{
                runId: message.id,
                role: "assistant",
                author: agent.name,
                text: output,
              }}
              timestamp={source.finishedAt}
              disabled={agent.archived}
              onQuote={onQuote}
              onForward={onForward}
            />
          </MessageContent>
        </Message>
      )}
    </MessageScrollerItem>
  );
}
