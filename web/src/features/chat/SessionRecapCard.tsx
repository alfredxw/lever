import { useEffect, useRef } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { X } from "lucide-react";
import { useTranslation } from "react-i18next";
import { useHost } from "@/api/hostContext";
import type { SessionRecap, SessionRecapEnsureResult } from "@/api/types.gen";
import { Button } from "@/components/ui/button";

interface SessionRecapResponse {
  recap?: SessionRecap | null;
}

export function SessionRecapCard({
  sessionId,
  latestRunId,
  isWorking,
  visible,
}: {
  sessionId?: string;
  latestRunId?: string;
  isWorking: boolean;
  visible: boolean;
}) {
  const { t } = useTranslation();
  const host = useHost();
  const queryClient = useQueryClient();
  const ensuredKeyRef = useRef("");

  const queryKey = ["session", sessionId ?? "", "recap", host.id] as const;

  const recapQuery = useQuery({
    queryKey,
    queryFn: async () => {
      if (!sessionId) return null;
      try {
        const res = await host.api<SessionRecapResponse>(
          `/sessions/${encodeURIComponent(sessionId)}/recap`,
        );
        return res?.recap ?? null;
      } catch {
        return null;
      }
    },
    enabled: Boolean(sessionId && visible && !isWorking),
    staleTime: 30_000,
  });

  useEffect(() => {
    if (!sessionId || !visible || isWorking || !latestRunId) return;
    const ensureKey = `${host.id}:${sessionId}:${latestRunId}`;
    if (ensuredKeyRef.current === ensureKey) return;
    ensuredKeyRef.current = ensureKey;
    void host
      .api<SessionRecapEnsureResult>(
        `/sessions/${encodeURIComponent(sessionId)}/recap/ensure`,
        {},
      )
      .then((res) => {
        if (res?.recap) {
          queryClient.setQueryData(queryKey, res.recap);
        }
      })
      .catch(() => {
        // Silent degradation on unconfigured or older hosts.
      });
  }, [host, isWorking, latestRunId, queryClient, sessionId, visible]);

  const dismiss = useMutation({
    mutationFn: () =>
      sessionId
        ? host.api<{ ok: boolean }>(
            `/sessions/${encodeURIComponent(sessionId)}/recap/dismiss`,
            {},
          )
        : Promise.resolve({ ok: true }),
    onMutate: () => {
      queryClient.setQueryData(queryKey, null);
    },
  });

  const recap = recapQuery.data;
  if (
    !visible ||
    isWorking ||
    !sessionId ||
    !recap ||
    !recap.recap ||
    recap.dismissedAt ||
    (latestRunId && recap.afterRunId !== latestRunId)
  ) {
    return null;
  }

  return (
    <div className="mx-auto mb-2 w-full max-w-[var(--chat-content-width)] px-1">
      <div
        role="note"
        aria-label={t("chat.recap.ariaLabel")}
        className="flex items-start justify-between gap-3 rounded-xl border border-[var(--surface-border)] bg-[var(--sidebar)]/85 px-3.5 py-2.5 text-foreground"
      >
        <div className="min-w-0 flex-1 space-y-1">
          {recap.ask && (
            <p className="text-xs leading-snug text-muted-foreground">
              <span className="mr-1.5 font-medium text-foreground/80">
                {t("chat.recap.askLabel")}
              </span>
              <span>{recap.ask}</span>
            </p>
          )}
          <p className="text-[13px] leading-relaxed text-foreground/95">
            <span className="mr-1.5 text-xs font-medium text-muted-foreground">
              {t("chat.recap.recapLabel")}
            </span>
            <span>{recap.recap}</span>
          </p>
        </div>
        <Button
          type="button"
          variant="ghost"
          size="icon"
          className="h-6 w-6 shrink-0 text-muted-foreground hover:text-foreground"
          aria-label={t("chat.recap.dismiss")}
          onClick={() => dismiss.mutate()}
        >
          <X className="h-3.5 w-3.5" />
        </Button>
      </div>
    </div>
  );
}
