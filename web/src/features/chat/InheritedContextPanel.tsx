import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { ChevronRight, GitFork } from "lucide-react";
import { useTranslation } from "react-i18next";
import { clientApi } from "@/api/client";
import type {
  Agent,
  InheritedRuns,
  Run,
  Session,
  SessionHandoff,
} from "@/api/types.gen";
import { MessageScrollerItem } from "@/components/ui/message-scroller";
import { cn } from "@/lib/utils";
import { ChatResponse, type OpenChatFile } from "./ChatResponse";
import { stripCitationMarkers } from "./chatCitations";

function inheritedRunText(run: Run): string {
  return run.items
    .filter((item) => item.kind === "text")
    .map((item) => stripCitationMarkers(item.text))
    .filter((text) => text.trim().length > 0)
    .join("\n\n");
}

export function InheritedContextPanel({
  handoff,
  session,
  agent,
  hasOwnRuns,
  onOpenFile,
}: {
  handoff: SessionHandoff;
  session: Session;
  agent: Agent;
  hasOwnRuns: boolean;
  onOpenFile: OpenChatFile;
}) {
  const { t } = useTranslation();
  const [expanded, setExpanded] = useState(false);

  const inherited = useQuery({
    queryKey: ["session", session.id, "inherited-runs"],
    queryFn: ({ client, signal }) =>
      clientApi<InheritedRuns>(
        client,
        `/sessions/${encodeURIComponent(session.id)}/inherited-runs`,
        undefined,
        "GET",
        signal,
      ),
    enabled: expanded,
    staleTime: 60_000,
  });

  const turnCount = handoff.turnCount ?? inherited.data?.total ?? 0;
  const heading =
    turnCount > 0
      ? t("context.inheritedTurns", { count: turnCount })
      : t("context.inheritedGeneric");
  const modeLabel =
    handoff.mode === "native"
      ? t("context.inheritedNative")
      : handoff.mode === "handoff"
        ? t("context.inheritedHandoff")
        : "";

  return (
    <MessageScrollerItem
      className="run-content"
      role="region"
      aria-label={heading}
    >
      <div className="rounded-xl border border-border/70 bg-(--panel-background)">
        <button
          type="button"
          className="flex w-full items-center gap-1.5 rounded-xl px-3 py-2 text-left text-xs text-muted-foreground transition-colors outline-none hover:bg-control-hover hover:text-foreground focus-visible:bg-control-hover focus-visible:text-foreground"
          aria-expanded={expanded}
          onClick={() => setExpanded((prev) => !prev)}
        >
          <ChevronRight
            className={cn(
              "size-3.5 shrink-0 transition-transform duration-150",
              expanded && "rotate-90",
            )}
            aria-hidden
          />
          <GitFork className="size-3.5 shrink-0" aria-hidden />
          <span className="font-medium text-foreground">{heading}</span>
          {modeLabel && (
            <span className="shrink-0 text-muted-foreground">
              · {modeLabel}
            </span>
          )}
        </button>

        {expanded && (
          <div className="border-t border-border/60 px-3.5 py-3">
            {inherited.isLoading && (
              <p className="text-xs text-muted-foreground">
                {t("common.loading")}
              </p>
            )}
            {inherited.error && (
              <p className="text-xs text-destructive">
                {inherited.error.message}
              </p>
            )}
            {inherited.data && (
              <div className="space-y-4">
                {inherited.data.truncated && (
                  <p className="text-xs text-muted-foreground">
                    {t("context.inheritedTruncated", {
                      shown: inherited.data.runs.length,
                      total: inherited.data.total,
                    })}
                  </p>
                )}
                {inherited.data.runs.length === 0 ? (
                  <p className="text-xs text-muted-foreground">
                    {t("context.inheritedEmpty")}
                  </p>
                ) : (
                  <div className="space-y-4 border-l border-border/80 pl-3.5">
                    {inherited.data.runs.map((run) => {
                      const reply = inheritedRunText(run);
                      return (
                        <div key={run.id} className="space-y-2 text-sm">
                          {run.input.trim() && (
                            <div className="rounded-lg bg-(--control-hover)/60 px-3 py-2 text-foreground/90 whitespace-pre-wrap break-words">
                              {run.input}
                            </div>
                          )}
                          {reply && (
                            <div className="message-body text-foreground/85">
                              <div className="mb-1 text-xs font-medium text-muted-foreground">
                                {agent.name}
                              </div>
                              <ChatResponse
                                runId={run.id}
                                text={reply}
                                running={false}
                                session={session}
                                onOpenFile={onOpenFile}
                              />
                            </div>
                          )}
                        </div>
                      );
                    })}
                  </div>
                )}
              </div>
            )}
          </div>
        )}
      </div>

      {hasOwnRuns && (
        <div
          className="mt-4 flex items-center gap-3 text-xs text-muted-foreground"
          aria-hidden="true"
        >
          <span className="h-px flex-1 bg-border/60" />
          <span>{t("context.forkDivider")}</span>
          <span className="h-px flex-1 bg-border/60" />
        </div>
      )}
    </MessageScrollerItem>
  );
}
