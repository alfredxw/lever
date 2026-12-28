import { memo, type ReactNode } from "react";
import {
  Bookmark,
  Forward,
  LoaderCircle,
  NotebookPen,
  Pencil,
  Quote,
  Split,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { canWriteHostNotes, useHost } from "@/api/hostContext";
import type { MessageQuote } from "@/api/types.gen";
import { Button } from "@/components/ui/button";
import { CodeBlockCopyButton } from "@/components/ui/code-block";
import { MessageFooter } from "@/components/ui/message";
import { useLocalDayKey } from "@/hooks/useLocalDayKey";
import { useChatClip } from "./ChatClipContext";
import { formatMessageTime } from "./messageTime";

export type MessageActionHandlers = {
  onQuote?: (message: MessageQuote) => void;
  onForward?: (message: MessageQuote) => void;
};

export const MessageActions = memo(function MessageActions({
  message,
  sessionId,
  timestamp,
  disabled,
  onQuote,
  onForward,
  onFork,
  forking = false,
  onEdit,
  leadingAction,
  leadingActionPersistent = false,
  children,
}: MessageActionHandlers & {
  message: MessageQuote;
  sessionId?: string;
  timestamp?: string;
  disabled?: boolean;
  onFork?: () => void;
  forking?: boolean;
  onEdit?: () => void;
  leadingAction?: ReactNode;
  leadingActionPersistent?: boolean;
  children?: ReactNode;
}) {
  const { t, i18n } = useTranslation();
  const host = useHost();
  const clip = useChatClip();
  const canClip = Boolean(
    clip && sessionId && message.runId && canWriteHostNotes(host),
  );
  useLocalDayKey();
  const formattedTime = formatMessageTime(timestamp, i18n.language, {
    formatYesterday: (time) => t("chat.yesterdayTime", { time }),
  });
  return (
    <MessageFooter className="message-actions gap-1 px-0">
      {leadingActionPersistent && leadingAction}
      <div className="message-actions-secondary scrollbar-none flex min-w-0 items-center gap-1 overflow-x-auto">
        {!leadingActionPersistent && leadingAction}
        {onEdit && (
          <Button
            type="button"
            variant="ghost"
            size="icon-xs"
            aria-label={t("chat.editFromHere")}
            title={t("chat.editFromHere")}
            onClick={onEdit}
          >
            <Pencil />
          </Button>
        )}
        {message.text.trim() && (
          <CodeBlockCopyButton
            value={message.text}
            size="icon-xs"
            copyLabel={t("chat.copy")}
            copiedLabel={t("chat.copied")}
            onCopyError={() => toast.error(t("chat.copyFailed"))}
          />
        )}
        {onFork && (
          <Button
            type="button"
            variant="ghost"
            size="icon-xs"
            aria-label={t("chat.forkFromHere")}
            title={t("chat.forkFromHere")}
            disabled={disabled || forking}
            onClick={onFork}
          >
            {forking ? (
              <LoaderCircle className="animate-spin" />
            ) : (
              <Split />
            )}
          </Button>
        )}
        {message.text.trim() && (
          <>
            {onQuote && (
              <Button
                variant="ghost"
                size="icon-xs"
                aria-label={t("chat.quote")}
                title={t("chat.quote")}
                disabled={disabled}
                onClick={() => onQuote(message)}
              >
                <Quote />
              </Button>
            )}
            {onForward && (
              <Button
                variant="ghost"
                size="icon-xs"
                aria-label={t("chat.forward")}
                title={t("chat.forward")}
                onClick={() => onForward(message)}
              >
                <Forward />
              </Button>
            )}
            {canClip && (
              <>
                <Button
                  type="button"
                  variant="ghost"
                  size="icon-xs"
                  aria-label={t("tasks.bookmark")}
                  title={t("tasks.bookmark")}
                  onClick={() =>
                    clip!.bookmarkMessage(sessionId!, message, host.id)
                  }
                >
                  <Bookmark />
                </Button>
                <Button
                  type="button"
                  variant="ghost"
                  size="icon-xs"
                  aria-label={t("tasks.addToNote")}
                  title={t("tasks.addToNote")}
                  onClick={(event) =>
                    clip!.addMessageToNote(
                      sessionId!,
                      message,
                      event.currentTarget,
                      host.id,
                    )
                  }
                >
                  <NotebookPen />
                </Button>
              </>
            )}
          </>
        )}
        {children}
        {formattedTime && (
          <time
            className="ml-1 shrink-0 whitespace-nowrap font-normal tabular-nums"
            dateTime={timestamp}
            title={formattedTime.full}
          >
            {formattedTime.displayed}
          </time>
        )}
      </div>
    </MessageFooter>
  );
});
