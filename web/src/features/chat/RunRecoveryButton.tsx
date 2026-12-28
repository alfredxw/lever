import type { ComponentProps } from "react";
import { useMutation } from "@tanstack/react-query";
import { LoaderCircle, Play, RotateCcw } from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { APIError } from "@/api/client";
import { useHost } from "@/api/hostContext";
import type { Run, Session } from "@/api/types.gen";
import { Button } from "@/components/ui/button";
import { canContinueRun, canRecoverRun, recoverRun } from "./runControls";

export { canRecoverRun };

export function RunRecoveryButton({
  run,
  session,
  disabled,
  variant = "outline",
  size = "xs",
  className,
  onRetried,
}: {
  run: Run;
  session?: Session;
  disabled?: boolean;
  variant?: ComponentProps<typeof Button>["variant"];
  size?: ComponentProps<typeof Button>["size"];
  className?: string;
  onRetried?: () => void;
}) {
  const { t } = useTranslation();
  const host = useHost();
  const paused = run.status === "paused";
  const continuing = canContinueRun(run, session);
  const action = useMutation({
    mutationFn: (commandId?: string) => recoverRun(run, commandId, host.client),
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
      if (!paused) onRetried?.();
    },
    onError: (error) => toast.error(error.message),
  });
  const responseUncertain =
    action.isError &&
    (!(action.error instanceof APIError) || action.error.status >= 500);
  const Icon = continuing ? Play : RotateCcw;
  return (
    <Button
      type="button"
      variant={variant}
      size={size}
      className={className}
      disabled={action.isPending || disabled}
      onClick={() =>
        action.mutate(
          paused
            ? undefined
            : (responseUncertain && action.variables) || crypto.randomUUID(),
        )
      }
    >
      {action.isPending ? (
        <LoaderCircle
          data-icon="inline-start"
          className="animate-spin motion-reduce:animate-none"
        />
      ) : (
        <Icon data-icon="inline-start" />
      )}
      {t(continuing ? "chat.resumeReply" : "common.retry")}
    </Button>
  );
}
