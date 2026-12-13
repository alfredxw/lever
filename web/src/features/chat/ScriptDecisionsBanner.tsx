import { useMemo } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Laptop, Terminal, X } from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { useHostRegistry, type HostRuntime } from "@/api/hostContext";
import type { ScriptDecision, ScriptDecisionAnswer } from "@/api/types.gen";
import { Button } from "@/components/ui/button";
import { useAllPendingScriptDecisions } from "@/features/inbox/usePendingScriptDecisions";

export function ScriptDecisionsBanner({ hidden = false }: { hidden?: boolean }) {
  const { t } = useTranslation();
  const registry = useHostRegistry();
  const shellClient = useQueryClient();
  const decisionsByHost = useAllPendingScriptDecisions(registry, !hidden);

  const items = useMemo(() => {
    const out: Array<{ host: HostRuntime; decision: ScriptDecision }> = [];
    for (const host of registry.hosts) {
      if (!host.capabilities.online || !host.capabilities.canControl) continue;
      const list = decisionsByHost.get(host.id);
      if (!list?.length) continue;
      for (const decision of list) {
        out.push({ host, decision });
      }
    }
    return out;
  }, [registry.hosts, decisionsByHost]);

  const answer = useMutation({
    mutationFn: ({
      host,
      id,
      body,
    }: {
      host: HostRuntime;
      id: string;
      body: ScriptDecisionAnswer;
    }) =>
      host.api<ScriptDecision>(
        `/script/decisions/${encodeURIComponent(id)}/answer`,
        body,
        "POST",
      ),
    onSuccess: (_data, { host }) => {
      void host.client.invalidateQueries({ queryKey: ["script-decisions"] });
      if (shellClient !== host.client) {
        void shellClient.invalidateQueries({
          queryKey: ["script-decisions", host.id],
        });
      }
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const withdraw = useMutation({
    mutationFn: ({ host, id }: { host: HostRuntime; id: string }) =>
      host.api<ScriptDecision>(
        `/script/decisions/${encodeURIComponent(id)}/withdraw`,
        {},
        "POST",
      ),
    onSuccess: (_data, { host }) => {
      void host.client.invalidateQueries({ queryKey: ["script-decisions"] });
      if (shellClient !== host.client) {
        void shellClient.invalidateQueries({
          queryKey: ["script-decisions", host.id],
        });
      }
    },
    onError: (err: Error) => toast.error(err.message),
  });

  if (hidden || items.length === 0) return null;

  return (
    <div
      className="pointer-events-none fixed right-4 bottom-4 z-50 flex w-full max-w-sm flex-col gap-2"
      role="region"
      aria-label={t("script.pendingDecisions")}
    >
      {items.slice(0, 3).map(({ host, decision: item }) => (
        <div
          key={`${host.id}:${item.id}`}
          className="floating-surface pointer-events-auto rounded-lg p-3"
        >
          <div className="flex items-start justify-between gap-2">
            <div className="flex min-w-0 items-center gap-1.5 text-xs font-medium text-muted-foreground">
              <Terminal size={13} className="shrink-0" />
              <span className="truncate">
                {item.source || t("script.cliRequest")}
              </span>
              {host.isRemote && host.node?.name && (
                <span className="inline-flex shrink-0 items-center gap-1 text-[11px]">
                  <Laptop size={11} className="shrink-0" aria-hidden="true" />
                  <span className="max-w-28 truncate">{host.node.name}</span>
                </span>
              )}
            </div>
            <Button
              type="button"
              variant="ghost"
              size="icon-sm"
              className="h-5 w-5 shrink-0 text-muted-foreground"
              disabled={withdraw.isPending}
              title={t("script.dismiss")}
              aria-label={t("script.dismiss")}
              onClick={() => withdraw.mutate({ host, id: item.id })}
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
                      host,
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
                    answer.mutate({
                      host,
                      id: item.id,
                      body: { allow: false },
                    })
                  }
                >
                  {t("chat.deny")}
                </Button>
                <Button
                  type="button"
                  size="sm"
                  disabled={answer.isPending}
                  onClick={() =>
                    answer.mutate({
                      host,
                      id: item.id,
                      body: { allow: true },
                    })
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
