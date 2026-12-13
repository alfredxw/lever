import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Terminal, X } from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { api, getPeerNode } from "@/api/client";
import type { ScriptDecision, ScriptDecisionAnswer } from "@/api/types.gen";
import { Button } from "@/components/ui/button";
import { usePendingScriptDecisions } from "@/features/inbox/usePendingScriptDecisions";

export function ScriptDecisionsBanner({ hidden = false }: { hidden?: boolean }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const peer = getPeerNode();
  const online = peer ? peer.node.online : true;

  const query = usePendingScriptDecisions(!hidden);

  const answer = useMutation({
    mutationFn: ({ id, body }: { id: string; body: ScriptDecisionAnswer }) =>
      api<ScriptDecision>(
        `/script/decisions/${encodeURIComponent(id)}/answer`,
        body,
        "POST",
      ),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["script-decisions"] });
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const withdraw = useMutation({
    mutationFn: (id: string) =>
      api<ScriptDecision>(
        `/script/decisions/${encodeURIComponent(id)}/withdraw`,
        {},
        "POST",
      ),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["script-decisions"] });
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const items = query.data ?? [];
  if (hidden || !online || items.length === 0) return null;

  return (
    <div
      className="pointer-events-none fixed right-4 bottom-4 z-50 flex w-full max-w-sm flex-col gap-2"
      role="region"
      aria-label={t("script.pendingDecisions")}
    >
      {items.slice(0, 3).map((item) => (
        <div
          key={item.id}
          className="floating-surface pointer-events-auto rounded-lg p-3"
        >
          <div className="flex items-start justify-between gap-2">
            <div className="flex min-w-0 items-center gap-1.5 text-xs font-medium text-muted-foreground">
              <Terminal size={13} className="shrink-0" />
              <span className="truncate">
                {item.source || t("script.cliRequest")}
              </span>
            </div>
            <Button
              type="button"
              variant="ghost"
              size="icon-sm"
              className="h-5 w-5 shrink-0 text-muted-foreground"
              disabled={withdraw.isPending}
              title={t("script.dismiss")}
              aria-label={t("script.dismiss")}
              onClick={() => withdraw.mutate(item.id)}
            >
              <X size={13} />
            </Button>
          </div>
          <div className="mt-1 text-sm font-medium text-foreground">
            {item.title}
          </div>
          {item.body && (
            <div className="mt-1 max-h-28 overflow-auto whitespace-pre-wrap break-words text-xs text-muted-foreground">
              {item.body}
            </div>
          )}
          <div className="mt-2.5 flex flex-wrap items-center justify-end gap-1.5">
            {item.options && item.options.length > 0 ? (
              item.options.map((opt) => (
                <Button
                  key={opt.id}
                  type="button"
                  size="sm"
                  variant={
                    opt.style === "danger"
                      ? "destructive"
                      : opt.style === "primary"
                        ? "default"
                        : "outline"
                  }
                  disabled={answer.isPending}
                  onClick={() =>
                    answer.mutate({
                      id: item.id,
                      body: { allow: true, selected: opt.id },
                    })
                  }
                >
                  {opt.label}
                </Button>
              ))
            ) : (
              <>
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  disabled={answer.isPending}
                  onClick={() =>
                    answer.mutate({ id: item.id, body: { allow: false } })
                  }
                >
                  {t("chat.deny")}
                </Button>
                <Button
                  type="button"
                  size="sm"
                  disabled={answer.isPending}
                  onClick={() =>
                    answer.mutate({ id: item.id, body: { allow: true } })
                  }
                >
                  {t("script.approve")}
                </Button>
              </>
            )}
          </div>
        </div>
      ))}
    </div>
  );
}
