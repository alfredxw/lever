import { useEffect, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  AlertTriangle,
  ArrowUpRight,
  Check,
  ChevronDown,
  Clock,
  Columns2,
  Columns3,
  FileCode2,
  GitBranch,
  LoaderCircle,
  Table2,
  Trash2,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { useHost } from "@/api/hostContext";
import type {
  Agent,
  Comparison,
  ComparisonAdoptInput,
  ComparisonAdoptPreflight,
  ComparisonResult,
  Request,
  Run,
  Session,
  SessionEvidence,
} from "@/api/types.gen";
import { ErrorNotice, Loading } from "@/components/common";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { MessageScrollerItem } from "@/components/ui/message-scroller";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@/components/ui/popover";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { AgentAvatar } from "@/features/agents/AgentAvatar";
import { useProviders } from "@/features/runtime/queries";
import { cn } from "@/lib/utils";
import type { OpenChatFile } from "./ChatResponse";
import type { MessageActionHandlers } from "./MessageActions";
import { comparisonQuery } from "./queries";
import { comparisonModelLabel } from "./useComparisonModels";
import { RunStatus } from "./RunStatus";
import { AnsweredQuestionCard } from "./AnsweredQuestionCard";
import { isResolvedQuestionRequest } from "./questionState";
import { type RunResponseProps, useRunResponse } from "./useRunResponse";
import { UserMessage } from "./UserMessage";
import { useConversationFindTarget } from "./ConversationFindBar";
import { PortChips } from "./PortChips";
import { sortSessionEvidences } from "./SessionEvidences";

const viewKey = "lever:comparison-view";

function isBusyStatus(status: string): boolean {
  return (
    status === "queued" ||
    status === "starting" ||
    status === "running" ||
    status === "waiting_user" ||
    status === "cancelling" ||
    status === "unknown"
  );
}

function formatRunElapsed(run: Run): string {
  const start = Date.parse(run.createdAt);
  if (!Number.isFinite(start)) return "";
  const end = run.finishedAt ? Date.parse(run.finishedAt) : NaN;
  if (!Number.isFinite(end) || end < start) return "";
  const sec = Math.max(1, Math.round((end - start) / 1000));
  if (sec < 60) return `${sec}s`;
  const m = Math.floor(sec / 60);
  const s = sec % 60;
  return s > 0 ? `${m}m ${s}s` : `${m}m`;
}

function summarizeRunDiff(run: Run): {
  files: number;
  additions: number;
  deletions: number;
} | null {
  if (run.diff && (run.diff.files || run.diff.additions || run.diff.deletions)) {
    return {
      files: run.diff.files ?? 0,
      additions: run.diff.additions ?? 0,
      deletions: run.diff.deletions ?? 0,
    };
  }
  const files = new Set<string>();
  let additions = 0;
  let deletions = 0;
  for (const group of run.changes ?? []) {
    for (const file of group.files ?? []) {
      files.add(`${group.root.id}:${file.path}`);
      additions += file.additions ?? 0;
      deletions += file.deletions ?? 0;
    }
  }
  if (files.size === 0 && run.turnDiff?.files?.length) {
    for (const file of run.turnDiff.files) {
      files.add(file.path);
      additions += file.additions ?? 0;
      deletions += file.deletions ?? 0;
    }
  }
  if (files.size === 0 && additions === 0 && deletions === 0) return null;
  return { files: files.size, additions, deletions };
}

function extractReplyText(run: Run): string {
  const parts: string[] = [];
  for (const item of run.items ?? []) {
    if ((item.kind === "message" || item.kind === "tool") && item.text) {
      parts.push(item.text);
    }
  }
  return parts.join("\n");
}

function CompactEvidencePills({
  evidences,
}: {
  evidences?: SessionEvidence[];
}) {
  const sorted = sortSessionEvidences(evidences);
  if (sorted.length === 0) return null;
  return (
    <div className="flex flex-wrap items-center gap-1.5">
      {sorted.slice(0, 4).map((ev) => {
        const tone = ev.stale
          ? "text-muted-foreground"
          : ev.status === "passed"
            ? "text-(--status-positive)"
            : ev.status === "failed"
              ? "text-destructive"
              : ev.status === "running" || ev.status === "pending"
                ? "text-(--status-attention)"
                : "text-muted-foreground";
        const content = (
          <>
            <span className={cn("size-1.5 rounded-full bg-current", tone)} />
            <span className="max-w-36 truncate">{ev.label}</span>
          </>
        );
        const isHttp = ev.url && /^https?:\/\//i.test(ev.url.trim());
        if (isHttp) {
          return (
            <a
              key={ev.key}
              href={ev.url}
              target="_blank"
              rel="noreferrer"
              className="inline-flex h-6 items-center gap-1.5 rounded-md border bg-background px-2 text-xs text-foreground hover:bg-control-hover"
              title={ev.summary || ev.label}
            >
              {content}
            </a>
          );
        }
        return (
          <span
            key={ev.key}
            className="inline-flex h-6 items-center gap-1.5 rounded-md border bg-background px-2 text-xs text-foreground"
            title={ev.summary || ev.label}
          >
            {content}
          </span>
        );
      })}
    </div>
  );
}

export function ComparisonMessage({
  comparison,
  enabled,
  agents,
  requests,
  archived,
  onOpenTopic,
  onOpenFile,
  ...messageActions
}: MessageActionHandlers & {
  comparison: Comparison;
  enabled: boolean;
  agents: Agent[];
  requests: Request[];
  archived?: boolean;
  onOpenTopic: (session: Session) => void;
  onOpenFile: OpenChatFile;
}) {
  const { t } = useTranslation();
  const host = useHost();
  const queryClient = useQueryClient();
  const [view, setView] = useState(() => {
    const saved = localStorage.getItem(viewKey);
    return saved === "columns" || saved === "table" ? saved : "tabs";
  });
  const [tab, setTab] = useState<string>();
  const [showEliminated, setShowEliminated] = useState(false);
  const [blockedSessionId, setBlockedSessionId] = useState<string | null>(null);
  const [preflightBySession, setPreflightBySession] = useState<
    Record<string, ComparisonAdoptPreflight>
  >({});
  const findTarget = useConversationFindTarget();
  const isWorktreeMode = comparison.mode === "worktree";
  const decision = comparison.decision;
  const canControl = Boolean(
    !archived && host.capabilities.online && host.capabilities.canControl,
  );

  const query = useQuery({
    ...comparisonQuery(comparison.id),
    enabled,
    subscribed: enabled,
    refetchInterval: (q) =>
      isWorktreeMode &&
      !decision &&
      (q.state.data ?? []).some(
        (item) => item.workingCopyState === "preparing",
      )
        ? 2000
        : false,
  });
  const results = query.data ?? [];

  useEffect(() => {
    if (
      view === "tabs" &&
      findTarget?.entryId === comparison.id &&
      findTarget.subSessionId &&
      results.some((item) => item.session.id === findTarget.subSessionId)
    ) {
      setTab(findTarget.subSessionId);
    }
  }, [view, findTarget, comparison.id, results]);

  // Default to the winning tab once adopted.
  useEffect(() => {
    if (
      decision?.status === "adopted" &&
      decision.winnerSessionId &&
      results.some((item) => item.session.id === decision.winnerSessionId)
    ) {
      setTab(decision.winnerSessionId);
    }
  }, [decision?.status, decision?.winnerSessionId, results]);

  const invalidateAfterDecision = () =>
    Promise.all([
      queryClient.invalidateQueries({ queryKey: ["comparison", comparison.id] }),
      queryClient.invalidateQueries({ queryKey: ["chat", comparison.chatId] }),
      queryClient.invalidateQueries({ queryKey: ["working-copies"] }),
      queryClient.invalidateQueries({ queryKey: ["worktrees"] }),
      queryClient.invalidateQueries({ queryKey: ["overview"] }),
    ]);

  const adoptMutation = useMutation({
    mutationFn: (input: ComparisonAdoptInput) =>
      host.api<Comparison>(
        `/comparisons/${encodeURIComponent(comparison.id)}/adopt`,
        input,
        "POST",
      ),
    onSuccess: (updated) => {
      setBlockedSessionId(null);
      void invalidateAfterDecision();
      const dec = updated.decision;
      if (dec?.strategy === "apply_to_base") {
        toast.success(
          t("comparison.adoptedSuccessApplied", {
            count: dec.cleanedWorktrees ?? 0,
          }),
        );
      } else if (dec?.strategy === "keep_worktree") {
        toast.success(
          t("comparison.adoptedSuccessKept", {
            count: dec.cleanedWorktrees ?? 0,
          }),
        );
      } else {
        toast.success(t("comparison.adoptedSuccessTopic"));
      }
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const discardMutation = useMutation({
    mutationFn: () =>
      host.api<Comparison>(
        `/comparisons/${encodeURIComponent(comparison.id)}/discard`,
        {},
        "POST",
      ),
    onSuccess: (updated) => {
      setBlockedSessionId(null);
      void invalidateAfterDecision();
      toast.success(
        t("comparison.discardedSuccess", {
          count: updated.decision?.cleanedWorktrees ?? 0,
        }),
      );
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const fetchPreflight = async (sessionId: string) => {
    const pf = await host.api<ComparisonAdoptPreflight>(
      `/comparisons/${encodeURIComponent(comparison.id)}/adopt-preflight?sessionId=${encodeURIComponent(sessionId)}`,
      undefined,
      "GET",
    );
    setPreflightBySession((prev) => ({ ...prev, [sessionId]: pf }));
    return pf;
  };

  const handlePrimaryAdopt = async (sessionId: string) => {
    if (!isWorktreeMode) {
      adoptMutation.mutate({ sessionId, strategy: "adopt_topic" });
      return;
    }
    try {
      const pf = await fetchPreflight(sessionId);
      if (pf.canApplyToBase) {
        adoptMutation.mutate({ sessionId, strategy: "apply_to_base" });
      } else {
        setBlockedSessionId(sessionId);
      }
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err));
    }
  };

  const completed = results.filter(
    ({ run }) => run.status === "completed",
  ).length;
  const distinctAgents = new Set(results.map((item) => item.session.agentId));
  const mixedAgents = distinctAgents.size > 1;
  const agentFor = (session: Session) =>
    agents.find((agent) => agent.id === session.agentId);

  const visibleResults =
    decision?.status === "adopted" &&
    decision.winnerSessionId &&
    view !== "tabs" &&
    !showEliminated
      ? results.filter((item) => item.session.id === decision.winnerSessionId)
      : results;
  const eliminatedCount =
    decision?.status === "adopted" && decision.winnerSessionId
      ? results.filter((item) => item.session.id !== decision.winnerSessionId)
          .length
      : 0;

  const identity = (result: ComparisonResult, index: number) => {
    const agent = agentFor(result.session);
    const isWinner =
      decision?.status === "adopted" &&
      decision.winnerSessionId === result.session.id;
    const isEliminated =
      Boolean(decision) &&
      (decision?.status === "discarded" ||
        (decision?.status === "adopted" && !isWinner));
    return (
      <ComparisonAgent
        agent={agent}
        run={result.run}
        modelName={result.session.comparison?.modelName}
        slotIndex={result.session.comparison?.slotIndex ?? index}
        mixedAgents={mixedAgents}
        isWinner={isWinner}
        isEliminated={isEliminated}
      />
    );
  };

  const outcomeSignals = (result: ComparisonResult) => {
    const diffStat = summarizeRunDiff(result.run);
    const replyText = extractReplyText(result.run);
    const hasEvidences = (result.session.evidences?.length ?? 0) > 0;
    const isPreparing = result.workingCopyState === "preparing";
    const hasWtError =
      result.workingCopyState === "error" && Boolean(result.workingCopyError);
    if (!diffStat && !hasEvidences && !isPreparing && !hasWtError && !replyText) {
      return null;
    }
    return (
      <div className="flex flex-col gap-1.5">
        {(isPreparing || hasWtError || diffStat || hasEvidences) && (
          <div className="flex flex-wrap items-center gap-1.5">
            {isPreparing && (
              <span className="inline-flex h-6 items-center gap-1.5 rounded-md border bg-muted/50 px-2 text-xs text-muted-foreground">
                <LoaderCircle className="size-3 animate-spin" />
                {t("comparison.preparingWorktree")}
              </span>
            )}
            {hasWtError && (
              <span
                className="inline-flex h-6 items-center gap-1.5 rounded-md border border-destructive/40 bg-destructive/5 px-2 text-xs text-destructive"
                title={result.workingCopyError}
              >
                <AlertTriangle className="size-3 shrink-0" />
                {t("comparison.worktreeError")}
              </span>
            )}
            {diffStat && (
              <Button
                type="button"
                variant="outline"
                size="sm"
                className="h-6 gap-1.5 px-2 text-xs font-normal tabular-nums"
                onClick={() => onOpenTopic(result.session)}
              >
                <FileCode2 className="size-3 text-muted-foreground" />
                <span>
                  {t("comparison.filesChanged", { count: diffStat.files })}
                </span>
                {(diffStat.additions > 0 || diffStat.deletions > 0) && (
                  <span className="text-muted-foreground">
                    +{diffStat.additions} / -{diffStat.deletions}
                  </span>
                )}
              </Button>
            )}
            <CompactEvidencePills evidences={result.session.evidences} />
          </div>
        )}
        <PortChips text={replyText} agentId={result.session.agentId} />
      </div>
    );
  };

  const adoptControls = (result: ComparisonResult) => {
    if (decision || !canControl) return null;
    const { session, run } = result;
    const busy = isBusyStatus(run.status);
    const readyForAdopt =
      !busy &&
      run.status !== "failed" &&
      (!isWorktreeMode || result.workingCopyState === "ready");
    if (!readyForAdopt) return null;

    const pf = preflightBySession[session.id];
    const adoptingThis =
      adoptMutation.isPending &&
      adoptMutation.variables?.sessionId === session.id;
    const busyMutating = adoptMutation.isPending || discardMutation.isPending;

    if (!isWorktreeMode) {
      return (
        <Button
          type="button"
          variant="secondary"
          size="sm"
          disabled={busyMutating}
          onClick={() => void handlePrimaryAdopt(session.id)}
        >
          <Check data-icon="inline-start" />
          {adoptingThis ? t("comparison.adopting") : t("comparison.adopt")}
        </Button>
      );
    }

    return (
      <div className="inline-flex items-center gap-1">
        <Popover
          open={blockedSessionId === session.id}
          onOpenChange={(open) => {
            if (!open) setBlockedSessionId(null);
          }}
        >
          <PopoverTrigger asChild>
            <Button
              type="button"
              variant="default"
              size="sm"
              disabled={busyMutating}
              onClick={() => void handlePrimaryAdopt(session.id)}
            >
              <Check data-icon="inline-start" />
              {adoptingThis ? t("comparison.adopting") : t("comparison.adopt")}
            </Button>
          </PopoverTrigger>
          <PopoverContent
            align="end"
            className="w-80 max-w-[calc(100vw-24px)] p-3"
          >
            <div className="flex flex-col gap-2.5">
              <div className="flex items-start gap-2">
                <AlertTriangle className="mt-0.5 size-4 shrink-0 text-(--status-attention)" />
                <div className="min-w-0">
                  <p className="text-sm font-medium">
                    {t("comparison.applyBlockedTitle")}
                  </p>
                  {pf?.applyBlocker && (
                    <p className="mt-0.5 text-xs text-muted-foreground">
                      {pf.applyBlocker}
                    </p>
                  )}
                </div>
              </div>
              <Button
                type="button"
                variant="default"
                size="sm"
                className="w-full"
                disabled={busyMutating}
                onClick={() =>
                  adoptMutation.mutate({
                    sessionId: session.id,
                    strategy: "keep_worktree",
                  })
                }
              >
                <GitBranch data-icon="inline-start" />
                {t("comparison.adoptKeepWorktree")}
              </Button>
            </div>
          </PopoverContent>
        </Popover>
        <DropdownMenu
          onOpenChange={(open) => {
            if (open) void fetchPreflight(session.id).catch(() => {});
          }}
        >
          <DropdownMenuTrigger asChild>
            <Button
              type="button"
              variant="outline"
              size="icon-sm"
              disabled={busyMutating}
              aria-label={t("comparison.adoptOptions")}
            >
              <ChevronDown className="size-3.5" />
            </Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end" className="w-72">
            <DropdownMenuItem
              disabled={busyMutating || (pf !== undefined && !pf.canApplyToBase)}
              onSelect={() =>
                adoptMutation.mutate({
                  sessionId: session.id,
                  strategy: "apply_to_base",
                })
              }
            >
              <Check className="size-3.5" />
              <div className="min-w-0 flex-1">
                <div className="truncate">
                  {t("comparison.adoptApplyToBase")}
                </div>
                {pf && !pf.canApplyToBase && pf.applyBlocker && (
                  <div className="truncate text-xs text-muted-foreground">
                    {pf.applyBlocker}
                  </div>
                )}
              </div>
            </DropdownMenuItem>
            <DropdownMenuItem
              disabled={busyMutating}
              onSelect={() =>
                adoptMutation.mutate({
                  sessionId: session.id,
                  strategy: "keep_worktree",
                })
              }
            >
              <GitBranch className="size-3.5" />
              <span className="truncate">
                {t("comparison.adoptKeepWorktree")}
              </span>
            </DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      </div>
    );
  };

  const open = ({ session, run }: ComparisonResult) => (
    <Button
      variant="outline"
      size="sm"
      className="shrink-0"
      aria-label={t("comparison.openAgentTopic", {
        name: agentFor(session)?.name ?? session.agentId,
      })}
      onClick={() => onOpenTopic(session)}
    >
      {t(
        run.status === "waiting_user" || run.status === "unknown"
          ? "comparison.openTopicToReview"
          : "comparison.openTopic",
      )}
      <ArrowUpRight data-icon="inline-end" />
    </Button>
  );

  const agentDetails = (result: ComparisonResult, index: number) => (
    <div className="flex min-w-0 flex-col items-start gap-2">
      {identity(result, index)}
      <div className="flex flex-wrap items-center gap-1.5">
        {adoptControls(result)}
        {open(result)}
      </div>
    </div>
  );

  const reply = ({ run, session, requests: runRequests }: ComparisonResult) => (
    <ComparisonReply
      key={run.id}
      run={run}
      session={session}
      agent={agentFor(session)}
      requests={requests.filter((request) => request.runId === run.id)}
      resolvedQuestions={runRequests?.filter(isResolvedQuestionRequest)}
      onOpenFile={onOpenFile}
      {...messageActions}
    />
  );

  const decisionBadge = decision ? (
    <Badge
      variant="secondary"
      className={cn(
        "gap-1 font-normal",
        decision.status === "adopted"
          ? "text-(--status-positive)"
          : "text-muted-foreground",
      )}
    >
      {decision.status === "adopted" && <Check className="size-3" />}
      {decision.status === "discarded"
        ? t("comparison.discardedBadge")
        : decision.strategy === "apply_to_base"
          ? t("comparison.adoptedApplied")
          : decision.strategy === "keep_worktree"
            ? t("comparison.adoptedKept")
            : t("comparison.adoptedBadge")}
    </Badge>
  ) : null;

  return (
    <MessageScrollerItem
      data-comparison-id={comparison.id}
      tabIndex={-1}
      className="flex min-w-0 flex-col gap-3"
    >
      <UserMessage
        message={comparison.message}
        archived={archived}
        {...messageActions}
      />
      <section
        className="comparison-panel min-w-0 rounded-xl border bg-background"
        aria-label={t("comparison.title")}
      >
        <div className="comparison-toolbar sticky top-0 z-10 flex flex-wrap items-center gap-x-2.5 gap-y-2 rounded-t-xl border-b bg-background px-3 py-2">
          <h3 className="mr-auto flex items-center gap-2 text-sm font-medium">
            <Columns2 className="size-4" />
            {t("comparison.title")}
            {isWorktreeMode && (
              <Badge variant="outline" className="gap-1 font-normal">
                <GitBranch className="size-3" />
                {t("comparison.isolatedBadge")}
              </Badge>
            )}
            {decisionBadge}
          </h3>
          <span
            className="text-xs text-muted-foreground tabular-nums"
            role="status"
          >
            {t("comparison.completed", {
              count: completed,
              total: comparison.sessionIds.length,
            })}
          </span>
          {isWorktreeMode && !decision && canControl && (
            <Button
              type="button"
              variant="ghost"
              size="sm"
              className="h-7 px-2 text-xs text-muted-foreground hover:text-destructive"
              disabled={adoptMutation.isPending || discardMutation.isPending}
              onClick={() => discardMutation.mutate()}
            >
              <Trash2 data-icon="inline-start" className="size-3.5" />
              {discardMutation.isPending
                ? t("comparison.discarding")
                : t("comparison.discardAll")}
            </Button>
          )}
          <ToggleGroup
            type="single"
            variant="segmented"
            size="sm"
            value={view}
            onValueChange={(value) => {
              if (!value) return;
              setView(value);
              localStorage.setItem(viewKey, value);
            }}
            aria-label={t("comparison.view")}
          >
            <ToggleGroupItem value="tabs">
              <Columns2 data-icon="inline-start" />
              {t("comparison.tabs")}
            </ToggleGroupItem>
            <ToggleGroupItem value="table">
              <Table2 data-icon="inline-start" />
              {t("comparison.table")}
            </ToggleGroupItem>
            <ToggleGroupItem value="columns">
              <Columns3 data-icon="inline-start" />
              {t("comparison.columns")}
            </ToggleGroupItem>
          </ToggleGroup>
        </div>
        {query.error && (
          <div className="p-3">
            <ErrorNotice
              error={query.error}
              retry={() => void query.refetch()}
            />
          </div>
        )}
        {query.isPending && (
          <div className="p-3">
            <Loading />
          </div>
        )}
        {results.length > 0 &&
          (view === "tabs" ? (
            <Tabs
              value={tab ?? results[0].session.id}
              onValueChange={setTab}
              className="min-w-0 gap-0"
            >
              <div className="min-w-0 overflow-x-auto px-3">
                <TabsList
                  className="mt-2 justify-start"
                  aria-label={t("comparison.agents")}
                >
                  {results.map(({ session, run }, index) => {
                    const agent = agentFor(session);
                    const isWinner =
                      decision?.status === "adopted" &&
                      decision.winnerSessionId === session.id;
                    const isEliminated =
                      Boolean(decision) && !isWinner;
                    const slotLabel = mixedAgents
                      ? (agent?.name ?? session.agentId)
                      : `#${(session.comparison?.slotIndex ?? index) + 1} ${session.comparison?.modelName || run.selection.model || run.selection.provider}`;
                    return (
                      <TabsTrigger
                        key={session.id}
                        value={session.id}
                        className={cn(
                          "max-w-56 shrink-0 gap-1.5",
                          isEliminated && "opacity-60",
                        )}
                      >
                        {mixedAgents && agent && (
                          <AgentAvatar agent={agent} size="sm" />
                        )}
                        {isWinner && (
                          <Check className="size-3.5 shrink-0 text-(--status-positive)" />
                        )}
                        <span className="truncate">{slotLabel}</span>
                      </TabsTrigger>
                    );
                  })}
                </TabsList>
              </div>
              {results.map((result, index) => (
                <TabsContent
                  key={result.session.id}
                  value={result.session.id}
                  className="min-w-0 px-3 pb-4"
                >
                  <div className="my-3 flex flex-wrap items-center gap-x-3 gap-y-2">
                    <div className="mr-auto min-w-0">
                      {identity(result, index)}
                    </div>
                    <div className="flex flex-wrap items-center gap-1.5">
                      {adoptControls(result)}
                      {open(result)}
                    </div>
                  </div>
                  <div className="mb-3">{outcomeSignals(result)}</div>
                  {reply(result)}
                </TabsContent>
              ))}
            </Tabs>
          ) : view === "columns" ? (
            <div className="flex flex-col">
              <div
                className="max-w-full overflow-x-auto overscroll-x-contain"
                role="region"
                aria-label={t("comparison.columns")}
                tabIndex={0}
              >
                <table
                  className="w-full table-fixed text-left"
                  style={{ minWidth: `${visibleResults.length * 16}rem` }}
                  aria-label={t("comparison.title")}
                >
                  <thead className="bg-muted/50">
                    <tr className="divide-x align-top">
                      {visibleResults.map((result, index) => (
                        <th
                          key={result.session.id}
                          scope="col"
                          className="px-3 py-3 font-normal"
                        >
                          {agentDetails(result, index)}
                        </th>
                      ))}
                    </tr>
                  </thead>
                  <tbody>
                    <tr className="divide-x border-t align-top">
                      {visibleResults.map((result) => (
                        <td key={result.session.id} className="px-3 py-3">
                          <div className="mb-2.5">{outcomeSignals(result)}</div>
                          {reply(result)}
                        </td>
                      ))}
                    </tr>
                  </tbody>
                </table>
              </div>
              {eliminatedCount > 0 && (
                <div className="border-t px-3 py-1.5">
                  <Button
                    type="button"
                    variant="ghost"
                    size="sm"
                    className="h-7 px-2 text-xs text-muted-foreground"
                    onClick={() => setShowEliminated((prev) => !prev)}
                  >
                    {showEliminated
                      ? t("comparison.hideEliminated")
                      : t("comparison.showEliminated", {
                          count: eliminatedCount,
                        })}
                  </Button>
                </div>
              )}
            </div>
          ) : (
            <div className="flex flex-col">
              <table
                className="comparison-table w-full table-fixed text-left"
                aria-label={t("comparison.title")}
              >
                <thead className="bg-muted/50 text-xs text-muted-foreground">
                  <tr role="row">
                    <th className="w-48 px-3 py-2 font-medium" scope="col">
                      Agent
                    </th>
                    <th className="px-3 py-2 font-medium" scope="col">
                      {t("comparison.reply")}
                    </th>
                  </tr>
                </thead>
                <tbody>
                  {visibleResults.map((result, index) => (
                    <tr
                      key={result.session.id}
                      role="row"
                      className="border-t align-top"
                    >
                      <th
                        className="comparison-agent-cell px-3 py-3 text-left font-normal"
                        role="rowheader"
                        scope="row"
                      >
                        {agentDetails(result, index)}
                      </th>
                      <td className="px-3 py-3" role="cell">
                        <div className="mb-2.5">{outcomeSignals(result)}</div>
                        {reply(result)}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
              {eliminatedCount > 0 && (
                <div className="border-t px-3 py-1.5">
                  <Button
                    type="button"
                    variant="ghost"
                    size="sm"
                    className="h-7 px-2 text-xs text-muted-foreground"
                    onClick={() => setShowEliminated((prev) => !prev)}
                  >
                    {showEliminated
                      ? t("comparison.hideEliminated")
                      : t("comparison.showEliminated", {
                          count: eliminatedCount,
                        })}
                  </Button>
                </div>
              )}
            </div>
          ))}
      </section>
    </MessageScrollerItem>
  );
}

function ComparisonReply({
  resolvedQuestions,
  ...props
}: RunResponseProps & { resolvedQuestions?: Request[] }) {
  const { t } = useTranslation();
  const { run } = props;
  const { body, work, hasWorkDetails, unanchoredResolvedQuestions } =
    useRunResponse({
      ...props,
      resolvedQuestions,
    });
  return (
    <div className="comparison-response flex min-w-0 flex-col gap-2">
      {hasWorkDetails && work}
      {unanchoredResolvedQuestions.map((request) => (
        <AnsweredQuestionCard key={request.id} request={request} />
      ))}
      {body ||
        (!hasWorkDetails &&
          unanchoredResolvedQuestions.length === 0 &&
          run.status === "completed" &&
          !run.error && (
            <span className="text-sm text-muted-foreground">
              {t("comparison.noReply")}
            </span>
          ))}
      {run.error && (
        <span className="text-xs text-destructive">{run.error}</span>
      )}
    </div>
  );
}

function ComparisonAgent({
  agent,
  run,
  modelName,
  slotIndex,
  mixedAgents,
  isWinner,
  isEliminated,
}: {
  agent?: Agent;
  run: Run;
  modelName?: string;
  slotIndex: number;
  mixedAgents: boolean;
  isWinner: boolean;
  isEliminated: boolean;
}) {
  const { t } = useTranslation();
  const { data } = useProviders();
  const provider = data?.find((item) => item.id === run.selection.provider);
  const iconOnly = run.status === "completed" || run.status === "running";
  const elapsed = formatRunElapsed(run);
  return (
    <div
      className={cn(
        "flex min-w-0 items-center gap-2",
        isEliminated && "opacity-60",
      )}
    >
      {agent && <AgentAvatar agent={agent} size="sm" />}
      <div className="min-w-0">
        <p
          className={cn(
            "flex items-center gap-x-1.5 text-sm font-medium",
            !iconOnly && "flex-wrap",
          )}
        >
          <span className="min-w-0 break-words">
            {mixedAgents
              ? (agent?.name ?? run.agentId)
              : `#${slotIndex + 1} · ${agent?.name ?? run.agentId}`}
          </span>
          <RunStatus status={run.status} iconOnly={iconOnly} />
          {isWinner && (
            <Badge
              variant="secondary"
              className="h-5 gap-1 px-1.5 text-[11px] font-normal text-(--status-positive)"
            >
              <Check className="size-3" />
              {t("comparison.adoptedBadge")}
            </Badge>
          )}
          {elapsed && (
            <span className="inline-flex items-center gap-0.5 text-xs font-normal text-muted-foreground tabular-nums">
              <Clock className="size-3" />
              {elapsed}
            </span>
          )}
        </p>
        <p className="text-xs break-words text-muted-foreground">
          {comparisonModelLabel(t, provider?.name ?? run.selection.provider, {
            ...run.selection,
            modelName,
          })}
        </p>
      </div>
    </div>
  );
}
