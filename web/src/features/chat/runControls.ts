import type { QueryClient } from "@tanstack/react-query";
import { clientApi, localQueryClient } from "@/api/client";
import type { Run } from "@/api/types.gen";
export { canContinueRun, canRecoverRun } from "./runRecovery";

type InterruptibleReply = Pick<Run, "id" | "canPause" | "channel">;

export const canPauseReply = (run: InterruptibleReply) =>
  !!run.canPause && !run.channel;

export function interruptReply(
  run: InterruptibleReply,
  client: QueryClient = localQueryClient,
) {
  return clientApi(
    client,
    `/runs/${run.id}/${canPauseReply(run) ? "pause" : "stop"}`,
    {},
  );
}

export function resumeReply(
  run: Pick<Run, "id" | "nativeTurnId">,
  client: QueryClient = localQueryClient,
) {
  return clientApi(client, `/runs/${run.id}/resume`, {
    nativeTurnId: run.nativeTurnId,
  });
}

export function recoverRun(
  run: Pick<Run, "id" | "status" | "nativeTurnId">,
  commandId?: string,
  client: QueryClient = localQueryClient,
  provider?: string,
) {
  return run.status === "paused"
    ? resumeReply(run, client)
    : clientApi(client, `/runs/${run.id}/retry`, {
        commandId,
        ...(provider ? { provider } : {}),
      });
}
