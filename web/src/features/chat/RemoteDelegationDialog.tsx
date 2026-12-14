import { useMemo } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { FileDiff, LoaderCircle, Monitor, Square } from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { active } from "@/api/client";
import { useHost, useHostRegistry } from "@/api/hostContext";
import { MaxHistoryPageSize } from "@/api/hub.gen";
import type { Answer, ChatView } from "@/api/types.gen";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { ErrorNotice } from "@/components/common";
import { RequestCard } from "./RequestCard";

export interface RemoteDelegationTarget {
  remoteRowId?: string;
  hubId: string;
  spaceId: string;
  deviceId: string;
  deviceName: string;
  agentName: string;
  chatId: string;
  sessionId?: string;
  title: string;
  status: string;
}

export function RemoteDelegationDialog({
  target,
  onOpenChange,
}: {
  target: RemoteDelegationTarget | null;
  onOpenChange: (open: boolean) => void;
}) {
  const { t } = useTranslation();
  const host = useHost();
  const registry = useHostRegistry();
  const targetHost = target?.deviceId
    ? registry.getHost(target.deviceId)
    : undefined;
  const canPoll = Boolean(
    target &&
      target.deviceId &&
      target.chatId &&
      (targetHost || (!host.isRemote && target.hubId && target.spaceId)),
  );
  const chatView = useQuery({
    queryKey: [
      "remote-delegation-chat",
      target?.hubId,
      target?.spaceId,
      target?.deviceId,
      target?.chatId,
      target?.sessionId,
      targetHost?.id,
    ],
    enabled: canPoll,
    queryFn: ({ signal }) => {
      if (targetHost) {
        const directPath = target!.sessionId
          ? `/sessions/${encodeURIComponent(target!.sessionId)}/runs?limit=${MaxHistoryPageSize}&steps=lazy`
          : `/chats/${encodeURIComponent(target!.chatId)}?limit=${MaxHistoryPageSize}&steps=lazy`;
        return targetHost.api<Pick<ChatView, "runs" | "requests">>(
          directPath,
          undefined,
          "GET",
          signal,
        );
      }
      const path = target!.sessionId
        ? `/api/spaces/${encodeURIComponent(target!.spaceId)}/nodes/${encodeURIComponent(target!.deviceId)}/sessions/${encodeURIComponent(target!.sessionId)}/runs?limit=${MaxHistoryPageSize}&steps=lazy`
        : `/api/spaces/${encodeURIComponent(target!.spaceId)}/nodes/${encodeURIComponent(target!.deviceId)}/chats/${encodeURIComponent(target!.chatId)}?limit=${MaxHistoryPageSize}&steps=lazy`;
      return host.api<Pick<ChatView, "runs" | "requests">>(
        "/remote",
        {
          action: "control",
          scope: { hubId: target!.hubId, spaceId: target!.spaceId },
          method: "GET",
          path,
        },
        "POST",
        signal,
      );
    },
    refetchInterval: target && active(target.status) ? 2000 : false,
  });

  const stopMutation = useMutation({
    mutationFn: () =>
      host.api(`/delegations/remote/${target!.remoteRowId}/stop`, {}),
    onSuccess: () => {
      void host.client.invalidateQueries({ queryKey: ["delegations"] });
      void chatView.refetch();
    },
    onError: (err) =>
      toast.error(err instanceof Error ? err.message : String(err)),
  });

  const runs = useMemo(
    () =>
      (chatView.data?.runs ?? [])
        .filter(
          (run) =>
            !run.superseded &&
            (!target?.sessionId ||
              !run.sessionId ||
              run.sessionId === target.sessionId),
        )
        .sort((a, b) => (a.sequence ?? 0) - (b.sequence ?? 0)),
    [chatView.data?.runs, target?.sessionId],
  );
  const pendingRequests = useMemo(
    () =>
      (chatView.data?.requests ?? []).filter(
        (req) =>
          req.status === "pending" &&
          (!target?.sessionId ||
            !req.sessionId ||
            req.sessionId === target.sessionId),
      ),
    [chatView.data?.requests, target?.sessionId],
  );
  const latestStatus = runs.at(-1)?.status || target?.status || "";
  const isRunning = active(latestStatus);

  return (
    <Dialog open={!!target} onOpenChange={onOpenChange}>
      <DialogContent className="flex max-h-[85dvh] flex-col gap-0 overflow-hidden p-0 sm:max-w-2xl">
        <DialogHeader className="border-b px-5 py-4">
          <div className="flex items-start justify-between gap-3 pr-6">
            <div className="min-w-0">
              <DialogTitle className="flex items-center gap-2 text-base">
                <Monitor className="size-4 shrink-0 text-muted-foreground" />
                <span className="truncate">
                  {target
                    ? t("chat.remoteDelegationTitle", {
                        device: target.deviceName || target.deviceId,
                        agent: target.agentName,
                      })
                    : ""}
                </span>
              </DialogTitle>
              <DialogDescription className="mt-1 line-clamp-2 text-xs">
                {target?.title}
              </DialogDescription>
            </div>
            <div className="flex shrink-0 items-center gap-2">
              {latestStatus && (
                <Badge variant="outline">
                  {t(
                    latestStatus === "running"
                      ? "tasks.status.running"
                      : `status.${latestStatus}`,
                    { defaultValue: latestStatus },
                  )}
                </Badge>
              )}
              {target?.remoteRowId && isRunning && (
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  disabled={stopMutation.isPending}
                  onClick={() => stopMutation.mutate()}
                >
                  <Square className="size-3" data-icon="inline-start" />
                  {t("chat.remoteDelegationStop")}
                </Button>
              )}
            </div>
          </div>
        </DialogHeader>

        <div className="flex flex-1 flex-col gap-4 overflow-y-auto px-5 py-4">
          {!target?.chatId ? (
            <div className="flex items-center gap-2 py-8 text-sm text-muted-foreground">
              <LoaderCircle className="size-4 animate-spin" />
              {t("chat.remoteDelegationWaitingAccept")}
            </div>
          ) : chatView.isLoading ? (
            <div className="flex items-center gap-2 py-8 text-sm text-muted-foreground">
              <LoaderCircle className="size-4 animate-spin" />
              {t("chat.remoteDelegationLoading")}
            </div>
          ) : chatView.error ? (
            <ErrorNotice
              error={chatView.error}
              retry={() => void chatView.refetch()}
            />
          ) : runs.length === 0 ? (
            <p className="py-6 text-sm text-muted-foreground">
              {t("chat.remoteDelegationEmpty")}
            </p>
          ) : (
            runs.map((run) => (
              <div
                key={run.id}
                className="flex flex-col gap-2.5 rounded-lg border border-border bg-(--panel-background) p-3.5"
              >
                {run.input && (
                  <div className="rounded-md bg-muted/60 px-3 py-2 text-xs whitespace-pre-wrap text-foreground">
                    {run.input}
                  </div>
                )}
                <div className="flex flex-col gap-2">
                  {(run.items ?? []).map((item) => {
                    if (item.kind === "text" && item.text) {
                      return (
                        <div
                          key={item.id}
                          className="text-sm leading-relaxed whitespace-pre-wrap wrap-break-word text-foreground"
                        >
                          {item.text}
                        </div>
                      );
                    }
                    if (item.kind === "tool" || item.kind === "command") {
                      return (
                        <div
                          key={item.id}
                          className="rounded-md border border-border/70 bg-muted/30 px-2.5 py-1.5 text-xs text-muted-foreground"
                        >
                          <span className="font-medium text-foreground">
                            {item.title || item.kind}
                          </span>
                          {item.text && (
                            <p className="mt-1 line-clamp-3 whitespace-pre-wrap">
                              {item.text}
                            </p>
                          )}
                        </div>
                      );
                    }
                    return null;
                  })}
                </div>
                {run.turnDiff && run.turnDiff.files.length > 0 && (
                  <div className="flex flex-wrap items-center gap-1.5 border-t border-border/60 pt-2 text-xs text-muted-foreground">
                    <FileDiff className="size-3.5 shrink-0" aria-hidden />
                    {run.turnDiff.files.map((file) => (
                      <span
                        key={file.path}
                        className="rounded bg-muted px-1.5 py-0.5 font-mono text-[11px]"
                      >
                        {file.path} (+{file.additions}/-{file.deletions})
                      </span>
                    ))}
                  </div>
                )}
                {run.error && (
                  <p className="text-xs text-destructive whitespace-pre-wrap">
                    {run.error}
                  </p>
                )}
              </div>
            ))
          )}

          {target?.remoteRowId && pendingRequests.length > 0 && (
            <div className="flex flex-col gap-2">
              {pendingRequests.map((request) => (
                <RequestCard
                  key={request.id}
                  request={request}
                  source={t("chat.requestFromRemoteCollaborator", {
                    device: target.deviceName || target.deviceId,
                    agent: target.agentName,
                  })}
                  onSubmit={async (value: Answer | "allow-run") => {
                    await host.api(
                      `/delegations/remote/${target.remoteRowId}/answer`,
                      value === "allow-run"
                        ? { requestId: request.id, allowRun: true }
                        : { requestId: request.id, answer: value },
                    );
                    void chatView.refetch();
                  }}
                />
              ))}
            </div>
          )}
        </div>
      </DialogContent>
    </Dialog>
  );
}
