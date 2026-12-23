import { useEffect, useMemo, useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { ArrowRightLeft, Clock, LoaderCircle, X } from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { APIError } from "@/api/client";
import { useHost } from "@/api/hostContext";
import type { Run } from "@/api/types.gen";
import { Button } from "@/components/ui/button";
import { connectionName } from "@/features/runtime/connections";
import { useProviders } from "@/features/runtime/queries";
import {
  isUsageLimitFailure,
  pickBestAlternativeAccount,
} from "@/features/runtime/subscriptionUsageModel";
import { useCachedProviderUsages } from "@/features/usage/queries";
import { recoverRun } from "./runControls";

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

export function AutoRetryNotice({
  run,
  canSwitchAccount = false,
  onSwitched,
}: {
  run: Run;
  canSwitchAccount?: boolean;
  onSwitched?: () => void;
}) {
  const { t } = useTranslation();
  const host = useHost();
  const [nowMs, setNowMs] = useState(() => Date.now());
  const targetMs = run.autoRetryAt ? Date.parse(run.autoRetryAt) : Number.NaN;
  const active =
    run.status === "failed" && !run.superseded && Number.isFinite(targetMs);
  const usageLimit = isUsageLimitFailure(run);
  const canSuggestSwitch = Boolean(canSwitchAccount && usageLimit);

  const providersQuery = useProviders(canSuggestSwitch);
  const providers = providersQuery.data ?? [];
  const usageByProviderId = useCachedProviderUsages(
    canSuggestSwitch ? providers : [],
  );

  const alternative = useMemo(() => {
    if (!canSuggestSwitch || !providers.length) return null;
    return pickBestAlternativeAccount(
      run.selection.provider,
      providers,
      usageByProviderId,
      nowMs,
    );
  }, [canSuggestSwitch, providers, run.selection.provider, usageByProviderId, nowMs]);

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

  const switchAccount = useMutation({
    mutationFn: ({
      commandId,
      providerId,
    }: {
      commandId: string;
      providerId: string;
    }) => recoverRun(run, commandId, host.client, providerId),
    onSuccess: () => {
      void host.client.invalidateQueries({ queryKey: ["overview"] });
      void host.client.invalidateQueries({ queryKey: ["chat", run.chatId] });
      void host.client.invalidateQueries({
        queryKey: ["session", run.sessionId],
      });
      if (run.comparisonId) {
        void host.client.invalidateQueries({
          queryKey: ["comparison", run.comparisonId],
        });
      }
      onSwitched?.();
    },
    onError: (error) => toast.error(error.message),
  });

  if (!active && !alternative) return null;

  const remaining = active ? Math.max(0, targetMs - nowMs) : 0;
  const isUsage = run.autoRetryReason === "usage_limit";
  const label = isUsage
    ? t("chat.autoRetryUsageScheduled", {
        countdown: formatCountdown(remaining),
      })
    : t("chat.autoRetryTransientScheduled", {
        countdown: formatCountdown(remaining),
        attempt: (run.autoRetryCount ?? 0) + 1,
      });

  const switchUncertain =
    switchAccount.isError &&
    (!(switchAccount.error instanceof APIError) ||
      switchAccount.error.status >= 500);
  const altName = alternative
    ? connectionName(alternative.provider, providers, t)
    : "";
  const switchLabel = alternative
    ? alternative.remainingPercent !== undefined
      ? t("chat.switchAccountContinueWithQuota", {
          name: altName,
          percent: alternative.remainingPercent,
        })
      : t("chat.switchAccountContinue", { name: altName })
    : "";

  return (
    <div
      className="mt-2 flex flex-wrap items-center gap-2 text-xs text-muted-foreground tabular-nums"
      role="status"
    >
      {active && (
        <>
          <Clock className="size-3.5 shrink-0" />
          <span>{label}</span>
          <Button
            type="button"
            variant="ghost"
            size="xs"
            disabled={cancel.isPending || switchAccount.isPending}
            onClick={() => cancel.mutate()}
          >
            <X data-icon="inline-start" />
            {t("chat.cancelAutoRetry")}
          </Button>
        </>
      )}
      {alternative && (
        <Button
          type="button"
          variant="outline"
          size="xs"
          disabled={switchAccount.isPending || cancel.isPending}
          onClick={() => {
            const commandId =
              (switchUncertain &&
                switchAccount.variables?.providerId ===
                  alternative.provider.id &&
                switchAccount.variables.commandId) ||
              crypto.randomUUID();
            switchAccount.mutate({
              commandId,
              providerId: alternative.provider.id,
            });
          }}
        >
          {switchAccount.isPending ? (
            <LoaderCircle
              data-icon="inline-start"
              className="animate-spin motion-reduce:animate-none"
            />
          ) : (
            <ArrowRightLeft data-icon="inline-start" />
          )}
          {switchLabel}
        </Button>
      )}
    </div>
  );
}
