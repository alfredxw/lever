import { useState, type FormEvent } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  AlertTriangle,
  Check,
  Clock,
  ExternalLink,
  GitPullRequest,
  Link2,
  LoaderCircle,
  MessageSquare,
  RefreshCw,
  SendHorizontal,
  Unlink,
  X,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { useHost } from "@/api/hostContext";
import type {
  BindPRWatchInput,
  OperatePRCheckInput,
  OperatePRCheckResponse,
  PRCheckItem,
  SessionPRBinding,
  SessionPRStatusResponse,
} from "@/api/types.gen";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { cn } from "@/lib/utils";
import {
  formatChangeRequestRef,
  resolveForgeKind,
  resolveForgePlatformName,
} from "./prWatchModel";

function safeExternalHttpUrl(raw?: string): string | null {
  const trimmed = raw?.trim();
  if (!trimmed) return null;
  try {
    const parsed = new URL(trimmed);
    if (parsed.protocol === "http:" || parsed.protocol === "https:") {
      return parsed.toString();
    }
  } catch {
    // Reject malformed or non-HTTP(S) URLs.
  }
  return null;
}

function checkRank(status: PRCheckItem["status"]): number {
  switch (status) {
    case "failed":
      return 0;
    case "running":
      return 1;
    case "pending":
      return 2;
    case "passed":
      return 3;
    default:
      return 4;
  }
}

function CheckIcon({ status }: { status: PRCheckItem["status"] }) {
  switch (status) {
    case "failed":
      return <X className="size-3 shrink-0 text-destructive" aria-hidden="true" />;
    case "running":
      return (
        <LoaderCircle
          className="size-3 shrink-0 animate-spin text-(--status-attention) motion-reduce:animate-none"
          aria-hidden="true"
        />
      );
    case "pending":
      return (
        <Clock
          className="size-3 shrink-0 text-muted-foreground"
          aria-hidden="true"
        />
      );
    case "passed":
      return (
        <Check
          className="size-3 shrink-0 text-(--status-positive)"
          aria-hidden="true"
        />
      );
    default:
      return (
        <span
          className="size-1.5 shrink-0 rounded-full bg-muted-foreground/60"
          aria-hidden="true"
        />
      );
  }
}

function resolveBindingStateBadge(
  binding: SessionPRBinding,
  t: (key: string, opts?: Record<string, unknown>) => string,
): { label: string; tone: "positive" | "danger" | "attention" | "neutral" } {
  if (binding.state === "merged") {
    return {
      label: t("prWatch.state.merged", { defaultValue: "已合并" }),
      tone: "positive",
    };
  }
  if (binding.state === "closed") {
    return {
      label: t("prWatch.state.closed", { defaultValue: "已关闭" }),
      tone: "neutral",
    };
  }
  if (binding.hasConflicts) {
    return {
      label: t("prWatch.state.conflict", { defaultValue: "有冲突" }),
      tone: "danger",
    };
  }
  const checks = binding.checks ?? [];
  const failedCount = checks.filter((c) => c.status === "failed").length;
  const runningCount = checks.filter(
    (c) => c.status === "running" || c.status === "pending",
  ).length;
  if (failedCount > 0) {
    return {
      label: t("prWatch.state.ciFailed", {
        count: failedCount,
        defaultValue: "CI 失败 ({{count}})",
      }),
      tone: "danger",
    };
  }
  if (runningCount > 0) {
    return {
      label: t("prWatch.state.ciRunning", { defaultValue: "CI 运行中" }),
      tone: "attention",
    };
  }
  if (binding.state === "draft") {
    return {
      label: t("prWatch.state.draft", { defaultValue: "Draft" }),
      tone: "neutral",
    };
  }
  if (binding.mergeable) {
    return {
      label: t("prWatch.state.ready", { defaultValue: "可合并" }),
      tone: "positive",
    };
  }
  return {
    label: t("prWatch.state.open", { defaultValue: "Open" }),
    tone: "neutral",
  };
}

export function SessionPRStatusSection({
  sessionId,
  open,
  readOnly,
  onAfterSendFix,
}: {
  sessionId?: string;
  open: boolean;
  readOnly?: boolean;
  onAfterSendFix?: () => void;
}) {
  const { t } = useTranslation();
  const host = useHost();
  const queryClient = useQueryClient();
  const [urlInput, setUrlInput] = useState("");
  const [showUrlForm, setShowUrlForm] = useState(false);
  const [showAllChecks, setShowAllChecks] = useState(false);

  const canControl = !readOnly && host.capabilities.online && host.capabilities.canControl;

  const prQuery = useQuery({
    queryKey: ["session-pr", sessionId],
    enabled: Boolean(sessionId && open),
    staleTime: 10_000,
    queryFn: ({ signal }) =>
      host.api<SessionPRStatusResponse>(
        `/sessions/${encodeURIComponent(sessionId!)}/pr`,
        undefined,
        "GET",
        signal,
      ),
  });

  const invalidateAll = (targetSessionId = sessionId) => {
    if (!targetSessionId) return;
    void queryClient.invalidateQueries({
      queryKey: ["session-pr", targetSessionId],
    });
    void host.client.invalidateQueries({ queryKey: ["pr-alerts"] });
    void host.client.invalidateQueries({ queryKey: ["overview"] });
  };

  const refreshMutation = useMutation({
    mutationFn: async () => {
      const targetSessionId = sessionId!;
      const fresh = await host.api<SessionPRStatusResponse>(
        `/sessions/${encodeURIComponent(targetSessionId)}/pr?refresh=1`,
        undefined,
        "GET",
      );
      return { targetSessionId, fresh };
    },
    onSuccess: ({ targetSessionId, fresh }) => {
      queryClient.setQueryData(["session-pr", targetSessionId], fresh);
      void host.client.invalidateQueries({ queryKey: ["pr-alerts"] });
      void host.client.invalidateQueries({ queryKey: ["overview"] });
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const bindMutation = useMutation({
    mutationFn: async (body: BindPRWatchInput) => {
      const targetSessionId = sessionId!;
      const fresh = await host.api<SessionPRStatusResponse>(
        `/sessions/${encodeURIComponent(targetSessionId)}/pr/watch`,
        body,
        "POST",
      );
      return { targetSessionId, fresh };
    },
    onSuccess: ({ targetSessionId, fresh }) => {
      queryClient.setQueryData(["session-pr", targetSessionId], fresh);
      setUrlInput("");
      setShowUrlForm(false);
      invalidateAll(targetSessionId);
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const unbindMutation = useMutation({
    mutationFn: async () => {
      const targetSessionId = sessionId!;
      await host.api(
        `/sessions/${encodeURIComponent(targetSessionId)}/pr/watch`,
        undefined,
        "DELETE",
      );
      return targetSessionId;
    },
    onSuccess: (targetSessionId) => {
      invalidateAll(targetSessionId);
      toast.success(
        t("prWatch.unboundToast", { defaultValue: "已取消 PR/MR 绑定与巡检" }),
      );
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const sendFixMutation = useMutation({
    mutationFn: async () => {
      const targetSessionId = sessionId!;
      await host.api(
        `/sessions/${encodeURIComponent(targetSessionId)}/pr/send-fix`,
        {},
        "POST",
      );
      return targetSessionId;
    },
    onSuccess: (targetSessionId) => {
      invalidateAll(targetSessionId);
      toast.success(
        t("prWatch.sentFixToast", {
          defaultValue: "已携带日志与评论送回原会话修复（不自动 push / merge）",
        }),
      );
      onAfterSendFix?.();
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const operateCheckMutation = useMutation({
    mutationFn: async (input: OperatePRCheckInput) => {
      const targetSessionId = sessionId!;
      const res = await host.api<OperatePRCheckResponse>(
        `/sessions/${encodeURIComponent(targetSessionId)}/pr/checks/operate`,
        input,
        "POST",
      );
      return { targetSessionId, res };
    },
    onSuccess: ({ targetSessionId, res }) => {
      if (res.status) {
        queryClient.setQueryData(["session-pr", targetSessionId], res.status);
      }
      invalidateAll(targetSessionId);
      toast.success(
        res.message ||
          t("prWatch.checkOperatedToast", {
            defaultValue: "已触发检查操作并刷新状态",
          }),
      );
    },
    onError: (err: Error) => toast.error(err.message),
  });

  if (!sessionId) return null;

  const data = prQuery.data;
  const binding = data?.binding;
  const busy =
    refreshMutation.isPending ||
    bindMutation.isPending ||
    unbindMutation.isPending ||
    sendFixMutation.isPending ||
    operateCheckMutation.isPending;

  const handleManualBind = (e: FormEvent) => {
    e.preventDefault();
    const trimmed = urlInput.trim();
    if (!trimmed || busy || !canControl) return;
    bindMutation.mutate({ url: trimmed, enabled: true });
  };

  if (prQuery.isPending && !data) {
    return null;
  }

  if (prQuery.isError && !data) {
    return (
      <div className="flex items-center justify-between gap-2 border-t border-border px-3 py-2 text-xs">
        <span className="min-w-0 truncate text-destructive">
          {prQuery.error instanceof Error
            ? prQuery.error.message
            : t("prWatch.loadFailed", { defaultValue: "PR/MR 状态加载失败" })}
        </span>
        <Button
          type="button"
          variant="ghost"
          size="xs"
          className="h-6 shrink-0 px-1.5 text-[11px]"
          onClick={() => void prQuery.refetch()}
        >
          <RefreshCw className="size-3" aria-hidden="true" />
          <span>{t("common.retry", { defaultValue: "重试" })}</span>
        </Button>
      </div>
    );
  }

  // Only show the section if we have a binding, detected a GitHub/GitLab remote, or user opened manual bind.
  if (!binding && !data?.detectedProvider && !showUrlForm) {
    return (
      <div className="border-t border-border px-3 py-2">
        <button
          type="button"
          className="inline-flex items-center gap-1.5 text-[11.5px] text-muted-foreground transition-colors hover:text-foreground focus-visible:text-foreground focus-visible:outline-none"
          disabled={!canControl}
          onClick={() => setShowUrlForm(true)}
        >
          <GitPullRequest className="size-3.5 shrink-0" aria-hidden="true" />
          <span>
            {t("prWatch.bindManualAction", {
              defaultValue: "关联 GitHub PR / GitLab MR",
            })}
          </span>
        </button>
      </div>
    );
  }

  if (binding) {
    const refLabel = formatChangeRequestRef(
      binding.number,
      binding.provider,
      binding.providerKind,
    );
    const platformLabel = resolveForgePlatformName(
      binding.provider,
      binding.providerKind,
      binding.providerName,
    );
    const badge = resolveBindingStateBadge(binding, t);
    const shortSha = binding.headSha ? binding.headSha.slice(0, 7) : "";
    const localSha = data?.detectedHeadSha ? data.detectedHeadSha.slice(0, 7) : "";
    const shaDrifted = Boolean(
      localSha && shortSha && data?.detectedHeadSha !== binding.headSha,
    );
    const checks = [...(binding.checks ?? [])].sort(
      (a, b) => checkRank(a.status) - checkRank(b.status),
    );
    const visibleChecks = showAllChecks ? checks : checks.slice(0, 4);
    const hiddenCheckCount = checks.length - visibleChecks.length;
    const comments = binding.unresolvedComments ?? [];
    const failedCount = checks.filter((c) => c.status === "failed").length;
    const isTerminal = binding.state === "merged" || binding.state === "closed";
    const hasFixableIssues =
      !isTerminal &&
      (failedCount > 0 || comments.length > 0 || Boolean(binding.hasConflicts));
    const safeBindingUrl = safeExternalHttpUrl(binding.url);

    return (
      <div className="border-t border-border px-3 py-2.5 space-y-2 text-xs">
        <div className="flex items-center justify-between gap-2">
          <div className="flex min-w-0 items-center gap-1.5">
            <GitPullRequest
              className="size-3.5 shrink-0 text-muted-foreground"
              aria-hidden="true"
            />
            <span className="shrink-0 rounded bg-muted px-1.5 py-0.5 text-[10px] font-medium text-muted-foreground">
              {platformLabel}
            </span>
            {safeBindingUrl ? (
              <a
                href={safeBindingUrl}
                target="_blank"
                rel="noopener noreferrer"
                className="inline-flex min-w-0 items-center gap-1 font-semibold text-foreground hover:underline focus-visible:underline focus-visible:outline-none"
                title={binding.title || `${binding.repo} ${refLabel}`}
              >
                <span className="tabular-nums">{refLabel}</span>
                <ExternalLink
                  className="size-2.5 shrink-0 text-muted-foreground"
                  aria-hidden="true"
                />
              </a>
            ) : (
              <span className="font-semibold text-foreground tabular-nums">
                {refLabel}
              </span>
            )}
            {shortSha && (
              <span
                className="shrink-0 font-mono text-[10.5px] text-muted-foreground tabular-nums"
                title={binding.headSha}
              >
                @{shortSha}
              </span>
            )}
          </div>
          <div className="flex shrink-0 items-center gap-1">
            <span
              className={cn(
                "rounded-full px-2 py-0.5 text-[10.5px] font-medium tabular-nums",
                badge.tone === "positive" &&
                  "bg-(--status-positive)/12 text-(--status-positive)",
                badge.tone === "danger" &&
                  "bg-destructive/12 text-destructive",
                badge.tone === "attention" &&
                  "bg-(--status-attention)/12 text-(--status-attention)",
                badge.tone === "neutral" &&
                  "bg-muted text-muted-foreground",
              )}
            >
              {badge.label}
            </span>
            <Button
              type="button"
              variant="ghost"
              size="icon-sm"
              className="size-5 text-muted-foreground"
              aria-label={t("prWatch.refresh", { defaultValue: "刷新 PR/MR 状态" })}
              title={t("prWatch.refresh", { defaultValue: "刷新 PR/MR 状态" })}
              disabled={busy || !host.capabilities.online}
              onClick={() => refreshMutation.mutate()}
            >
              <RefreshCw
                className={cn(
                  "size-3",
                  refreshMutation.isPending && "animate-spin",
                )}
                aria-hidden="true"
              />
            </Button>
          </div>
        </div>

        {binding.title && (
          <div
            className="truncate text-[11.5px] text-muted-foreground"
            title={binding.title}
          >
            {binding.title}
          </div>
        )}

        {shaDrifted && !isTerminal && (
          <div className="rounded-md border border-dashed border-border bg-muted/40 px-2 py-1 text-[11px] text-muted-foreground tabular-nums">
            {t("prWatch.localAheadNotice", {
              localSha,
              remoteSha: shortSha,
              defaultValue:
                "本地 HEAD ({{localSha}}) 不同于远端 ({{remoteSha}})，推送后将自动失效旧检查",
            })}
          </div>
        )}

        {(binding.watchPausedReason || data?.authError) && (
          <div className="flex items-start gap-1.5 rounded-md border border-dashed border-(--status-attention)/40 bg-(--status-attention)/8 px-2 py-1.5 text-[11px] text-(--status-attention)">
            <AlertTriangle className="mt-0.5 size-3 shrink-0" aria-hidden="true" />
            <span className="min-w-0 flex-1 break-words">
              {binding.watchPausedReason || data?.authError}
            </span>
          </div>
        )}

        {visibleChecks.length > 0 && (
          <div className="space-y-1">
            {visibleChecks.map((check) => {
              const safeCheckUrl = safeExternalHttpUrl(check.url);
              const operations =
                canControl && !isTerminal && check.jobId
                  ? (check.operations ?? [])
                  : [];
              return (
                <div
                  key={`${check.name}:${check.jobId ?? ""}`}
                  className="space-y-1"
                >
                  <div className="flex items-center justify-between gap-2 text-[11.5px]">
                    <span className="flex min-w-0 items-center gap-1.5">
                      <CheckIcon status={check.status} />
                      {safeCheckUrl ? (
                        <a
                          href={safeCheckUrl}
                          target="_blank"
                          rel="noopener noreferrer"
                          className="truncate text-foreground/90 hover:underline focus-visible:underline focus-visible:outline-none"
                          title={check.name}
                        >
                          {check.name}
                        </a>
                      ) : (
                        <span
                          className="truncate text-foreground/90"
                          title={check.name}
                        >
                          {check.name}
                        </span>
                      )}
                    </span>
                    <span className="shrink-0 text-[10.5px] text-muted-foreground">
                      {t(`chat.evidence.status.${check.status}`, {
                        defaultValue: check.status,
                      })}
                    </span>
                  </div>
                  {operations.length > 0 && (
                    <div className="flex flex-wrap items-center gap-1 ps-4.5">
                      {operations.map((op) => {
                        const isOperatingThis =
                          operateCheckMutation.isPending &&
                          operateCheckMutation.variables?.checkRunId ===
                            check.jobId &&
                          operateCheckMutation.variables?.operationId === op.id;
                        return (
                          <Button
                            key={op.id}
                            type="button"
                            variant="outline"
                            size="xs"
                            className="h-5 px-1.5 text-[10.5px]"
                            title={op.description || op.label}
                            disabled={busy}
                            onClick={() =>
                              operateCheckMutation.mutate({
                                checkRunId: check.jobId!,
                                operationId: op.id,
                              })
                            }
                          >
                            {isOperatingThis && (
                              <LoaderCircle
                                className="size-2.5 animate-spin motion-reduce:animate-none"
                                aria-hidden="true"
                              />
                            )}
                            <span>{op.label}</span>
                          </Button>
                        );
                      })}
                    </div>
                  )}
                </div>
              );
            })}
            {checks.length > 4 && (
              <button
                type="button"
                className="text-[11px] text-muted-foreground hover:text-foreground focus-visible:text-foreground focus-visible:outline-none tabular-nums"
                onClick={() => setShowAllChecks((v) => !v)}
              >
                {showAllChecks
                  ? t("prWatch.showFewerChecks", { defaultValue: "收起检查项" })
                  : t("prWatch.showMoreChecks", {
                      count: hiddenCheckCount,
                      defaultValue: "展开其余 {{count}} 项检查",
                    })}
              </button>
            )}
          </div>
        )}

        {comments.length > 0 && (
          <div className="space-y-1 rounded-md border border-border bg-muted/30 px-2 py-1.5">
            <div className="flex items-center gap-1.5 text-[11px] font-medium text-foreground tabular-nums">
              <MessageSquare className="size-3 text-muted-foreground" aria-hidden="true" />
              <span>
                {t("prWatch.unresolvedCommentsCount", {
                  count: comments.length,
                  defaultValue: "{{count}} 条未解决 Review 评论",
                })}
              </span>
            </div>
            {comments.slice(0, 2).map((c) => (
              <div
                key={c.id}
                className="truncate text-[11px] text-muted-foreground"
                title={`${c.author}: ${c.body}`}
              >
                <span className="font-medium text-foreground/85">{c.author}</span>
                {c.path ? ` (${c.path}${c.line ? `:${c.line}` : ""})` : ""}:{" "}
                {c.body}
              </div>
            ))}
          </div>
        )}

        {hasFixableIssues && canControl && (
          <div className="space-y-1 pt-0.5">
            <Button
              type="button"
              size="xs"
              className="h-7 w-full justify-center gap-1.5 text-[11.5px]"
              disabled={busy}
              onClick={() => sendFixMutation.mutate()}
            >
              {sendFixMutation.isPending ? (
                <LoaderCircle className="size-3 animate-spin motion-reduce:animate-none" />
              ) : (
                <SendHorizontal className="size-3" aria-hidden="true" />
              )}
              <span>
                {t("prWatch.sendFixToSession", {
                  defaultValue: "携带日志/评论送回原会话修复",
                })}
              </span>
            </Button>
            <p className="text-center text-[10px] text-muted-foreground">
              {t("prWatch.safeBoundaryHint", {
                defaultValue: "仅送回原会话修复，绝不自动 push 或 merge",
              })}
            </p>
          </div>
        )}

        <div className="flex items-center justify-between gap-2 border-t border-border/70 pt-2">
          <label className="flex items-center gap-2 text-[11px] text-muted-foreground">
            <Switch
              checked={binding.watchEnabled}
              disabled={busy || isTerminal || !canControl}
              onCheckedChange={(checked) =>
                bindMutation.mutate({ enabled: checked })
              }
              aria-label={t("prWatch.watchToggle", {
                defaultValue: "自动巡检 PR/MR 状态",
              })}
            />
            <span>
              {isTerminal
                ? t("prWatch.watchStoppedTerminal", {
                    defaultValue: "已收敛停表",
                  })
                : t("prWatch.watchZeroToken", {
                    defaultValue: "自动巡检 (0 token)",
                  })}
            </span>
          </label>
          {canControl && (
            <Button
              type="button"
              variant="ghost"
              size="xs"
              className="h-6 px-1.5 text-[11px] text-muted-foreground hover:text-destructive"
              disabled={busy}
              title={t("prWatch.unbind", { defaultValue: "解除绑定" })}
              onClick={() => unbindMutation.mutate()}
            >
              <Unlink className="size-3" aria-hidden="true" />
              <span>{t("prWatch.unbind", { defaultValue: "解绑" })}</span>
            </Button>
          )}
        </div>
      </div>
    );
  }

  // Unbound state: show detected remote forge + auto-discover or paste URL.
  const detectedIsGitLab =
    resolveForgeKind(data?.detectedProvider, data?.detectedProviderKind) ===
    "gitlab";
  const detectedPlatform = resolveForgePlatformName(
    data?.detectedProvider,
    data?.detectedProviderKind,
    data?.detectedProviderName,
  );

  return (
    <div className="border-t border-border px-3 py-2.5 space-y-2 text-xs">
      <div className="flex items-center justify-between gap-2">
        <div className="flex min-w-0 items-center gap-1.5">
          <GitPullRequest
            className="size-3.5 shrink-0 text-muted-foreground"
            aria-hidden="true"
          />
          {data?.detectedProvider && (
            <span className="shrink-0 rounded bg-muted px-1.5 py-0.5 text-[10px] font-medium text-muted-foreground">
              {detectedPlatform}
            </span>
          )}
          <span
            className="truncate text-[11.5px] font-medium text-foreground"
            title={data?.detectedRepo}
          >
            {data?.detectedRepo ||
              t("prWatch.sectionTitle", { defaultValue: "PR / MR 交付跟踪" })}
          </span>
        </div>
        {!showUrlForm && (
          <button
            type="button"
            className="shrink-0 text-[11px] text-muted-foreground hover:text-foreground focus-visible:text-foreground focus-visible:outline-none"
            onClick={() => setShowUrlForm(true)}
          >
            {t("prWatch.pasteUrl", { defaultValue: "粘贴链接" })}
          </button>
        )}
      </div>

      {data?.authError && (
        <div className="rounded-md border border-dashed border-border bg-muted/40 px-2 py-1 text-[11px] text-muted-foreground">
          {data.authError}
        </div>
      )}

      {data?.detectedProvider && !showUrlForm && canControl && (
        <Button
          type="button"
          size="xs"
          variant="outline"
          className="h-7 w-full justify-center gap-1.5 text-[11.5px]"
          disabled={busy}
          onClick={() => bindMutation.mutate({ enabled: true })}
        >
          {bindMutation.isPending ? (
            <LoaderCircle className="size-3 animate-spin motion-reduce:animate-none" />
          ) : (
            <Link2 className="size-3" aria-hidden="true" />
          )}
          <span>
            {detectedIsGitLab
              ? t("prWatch.autoBindMR", {
                  defaultValue: "自动查找并跟踪当前分支 MR",
                })
              : t("prWatch.autoBindPR", {
                  defaultValue: "自动查找并跟踪当前分支 PR",
                })}
          </span>
        </Button>
      )}

      {showUrlForm && (
        <form onSubmit={handleManualBind} className="space-y-1.5">
          <Input
            value={urlInput}
            onChange={(e) => setUrlInput(e.target.value)}
            placeholder={t("prWatch.urlPlaceholder", {
              defaultValue: "粘贴 GitHub PR 或 GitLab MR 链接…",
            })}
            className="h-7 font-mono text-[11px]"
            disabled={busy || !canControl}
            autoFocus
          />
          <div className="flex items-center justify-end gap-1.5">
            <Button
              type="button"
              variant="ghost"
              size="xs"
              className="h-6 px-2 text-[11px]"
              onClick={() => {
                setShowUrlForm(false);
                setUrlInput("");
              }}
            >
              {t("common.cancel")}
            </Button>
            <Button
              type="submit"
              size="xs"
              className="h-6 px-2 text-[11px]"
              disabled={busy || !urlInput.trim() || !canControl}
            >
              {bindMutation.isPending ? (
                <LoaderCircle className="size-3 animate-spin motion-reduce:animate-none" />
              ) : (
                t("prWatch.bindConfirm", { defaultValue: "绑定并巡检" })
              )}
            </Button>
          </div>
        </form>
      )}
    </div>
  );
}
