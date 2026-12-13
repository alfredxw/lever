import { useEffect, useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { Clock, X } from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { useHost } from "@/api/hostContext";
import type { Run } from "@/api/types.gen";
import { Button } from "@/components/ui/button";

function formatCountdown(remainingMs: number): string {
  const totalSeconds = Math.max(0, Math.ceil(remainingMs / 1000));
  if (totalSeconds < 60) return `${totalSeconds}s`;
  const minutes = Math.floor(totalSeconds / 60);
  const seconds = totalSeconds % 60;
  if (minutes < 60) {
    return seconds > 0 ? `${minutes}m ${seconds}s` : `${minutes}m`;
  }
  const hours = Math.floor(minutes / 60);
  const remMin = minutes % 60;
  return remMin > 0 ? `${hours}h ${remMin}m` : `${hours}h`;
}

export function AutoRetryNotice({ run }: { run: Run }) {
  const { t } = useTranslation();
  const host = useHost();
  const [nowMs, setNowMs] = useState(() => Date.now());
  const targetMs = run.autoRetryAt ? Date.parse(run.autoRetryAt) : Number.NaN;
  const active = run.status === "failed" && Number.isFinite(targetMs);

  useEffect(() => {
    if (!active) return;
    setNowMs(Date.now());
    const id = window.setInterval(() => setNowMs(Date.now()), 1000);
    return () => window.clearInterval(id);
  }, [active, run.autoRetryAt]);

  const cancel = useMutation({
    mutationFn: () => host.api(`/runs/${run.id}/cancel-retry`, {}),
    onSuccess: async () => {
      await Promise.all([
        host.client.invalidateQueries({ queryKey: ["overview"] }),
        host.client.invalidateQueries({ queryKey: ["chat", run.chatId] }),
        host.client.invalidateQueries({ queryKey: ["session", run.sessionId] }),
      ]);
    },
    onError: (error) => toast.error(error.message),
  });

  if (!active) return null;

  const remaining = Math.max(0, targetMs - nowMs);
  const isUsage = run.autoRetryReason === "usage_limit";
  const label = isUsage
    ? t("chat.autoRetryUsageScheduled", {
        countdown: formatCountdown(remaining),
      })
    : t("chat.autoRetryTransientScheduled", {
        countdown: formatCountdown(remaining),
        attempt: (run.autoRetryCount ?? 0) + 1,
      });

  return (
    <div
      className="mt-2 flex flex-wrap items-center gap-2 text-xs text-muted-foreground tabular-nums"
      role="status"
    >
      <Clock className="size-3.5 shrink-0" />
      <span>{label}</span>
      <Button
        type="button"
        variant="ghost"
        size="xs"
        disabled={cancel.isPending}
        onClick={() => cancel.mutate()}
      >
        <X data-icon="inline-start" />
        {t("chat.cancelAutoRetry")}
      </Button>
    </div>
  );
}
