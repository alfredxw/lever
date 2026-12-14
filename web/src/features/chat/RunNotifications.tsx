import { useState } from "react";
import { useTranslation } from "react-i18next";
import {
  AlertTriangle,
  Bell,
  Check,
  ChevronDown,
  ChevronUp,
  Copy,
} from "lucide-react";
import type { ScriptNotification } from "@/api/types.gen";
import { Button } from "@/components/ui/button";
import { copyTextToClipboard } from "@/lib/clipboard";
import { cn } from "@/lib/utils";

function isLongNotificationBody(body: string): boolean {
  return body.length > 240 || body.split("\n").length > 4;
}

function RunNotificationCard({ notice }: { notice: ScriptNotification }) {
  const { t } = useTranslation();
  const body = notice.body?.trim() ?? "";
  const isLong = body !== "" && isLongNotificationBody(body);
  const [expanded, setExpanded] = useState(false);
  const [copied, setCopied] = useState(false);
  const isError = notice.severity === "error";

  const handleCopy = () => {
    const content = body || notice.title;
    if (!content) return;
    void copyTextToClipboard(content)
      .then(() => {
        setCopied(true);
        window.setTimeout(() => setCopied(false), 1600);
      })
      .catch(() => {});
  };

  return (
    <div
      data-notice-id={notice.id}
      className={cn(
        "rounded-lg border bg-(--panel-background) px-3 py-2.5 text-sm",
        isError ? "border-destructive/35" : "border-border/75",
      )}
    >
      <div className="flex items-start gap-2">
        {isError ? (
          <AlertTriangle
            className="mt-0.5 size-4 shrink-0 text-destructive"
            aria-hidden
          />
        ) : (
          <Bell
            className="mt-0.5 size-4 shrink-0 text-muted-foreground"
            aria-hidden
          />
        )}
        <div className="min-w-0 flex-1">
          <div className="flex items-start justify-between gap-2">
            <span className="min-w-0 font-medium leading-snug text-foreground wrap-break-word">
              {notice.title}
            </span>
            <div className="flex shrink-0 items-center gap-0.5">
              {(body !== "" || notice.title !== "") && (
                <Button
                  type="button"
                  variant="ghost"
                  size="xs"
                  className="h-6 px-1.5 text-xs text-muted-foreground"
                  onClick={handleCopy}
                  aria-label={t("chat.notification.copy")}
                >
                  {copied ? (
                    <Check className="size-3.5" aria-hidden />
                  ) : (
                    <Copy className="size-3.5" aria-hidden />
                  )}
                  <span>
                    {copied
                      ? t("chat.notification.copied")
                      : t("chat.notification.copy")}
                  </span>
                </Button>
              )}
              {isLong && (
                <Button
                  type="button"
                  variant="ghost"
                  size="xs"
                  className="h-6 px-1.5 text-xs text-muted-foreground"
                  onClick={() => setExpanded((prev) => !prev)}
                  aria-expanded={expanded}
                >
                  {expanded ? (
                    <>
                      <span>{t("chat.notification.collapse")}</span>
                      <ChevronUp className="size-3.5" aria-hidden />
                    </>
                  ) : (
                    <>
                      <span>{t("chat.notification.expand")}</span>
                      <ChevronDown className="size-3.5" aria-hidden />
                    </>
                  )}
                </Button>
              )}
            </div>
          </div>
          {body !== "" && (
            <div
              className={cn(
                "mt-1.5 whitespace-pre-wrap break-words text-[13px] leading-relaxed text-muted-foreground select-text",
                isLong && !expanded && "line-clamp-3 cursor-pointer",
              )}
              onClick={
                isLong && !expanded ? () => setExpanded(true) : undefined
              }
            >
              {body}
            </div>
          )}
        </div>
      </div>
    </div>
  );
}

export function RunNotifications({
  notifications,
}: {
  notifications?: ScriptNotification[];
}) {
  if (!notifications?.length) return null;
  return (
    <div className="flex flex-col gap-2">
      {notifications.map((notice) => (
        <RunNotificationCard key={notice.id} notice={notice} />
      ))}
    </div>
  );
}
