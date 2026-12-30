import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
  ArrowDown,
  ArrowUp,
  Check,
  ChevronDown,
  ChevronRight,
  FileDiff,
  GitBranch,
  GitCompare,
  RefreshCw,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { clientApi } from "@/api/client";
import type { Agent, GitCommit, GitRootSummary } from "@/api/types.gen";
import { Button } from "@/components/ui/button";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@/components/ui/popover";
import { Skeleton } from "@/components/ui/skeleton";
import { rootName } from "@/features/files/filePaths";
import {
  classifyWorkspaceChangeEvent,
  createMinGapThrottle,
  GIT_WATCH_MIN_GAP_MS,
  useWorkspaceWatch,
} from "@/features/files/useWorkspaceWatch";
import { scopeParams } from "@/features/worktrees/scope";
import { cn } from "@/lib/utils";
import {
  formatCompactCommitTime,
  summarizeGitRoots,
  useGitSummary,
  type DiffTarget,
} from "./useGitSummary";
import { ChangeActionPanelSection } from "./ChangeActionControls";
import { SessionPRStatusSection } from "./SessionPRStatusSection";

const previewCommitCount = 3;

function CommitTime({ timestamp }: { timestamp?: string }) {
  const { i18n } = useTranslation();
  if (!timestamp) return null;
  const formatted = formatCompactCommitTime(timestamp, i18n.language);
  if (!formatted) return null;
  return (
    <time
      className="git-status-commit-time"
      dateTime={timestamp}
      title={formatted.full}
    >
      {formatted.displayed}
    </time>
  );
}

function LineStats({
  additions,
  deletions,
  formatted = false,
  className,
}: {
  additions: number;
  deletions: number;
  formatted?: boolean;
  className?: string;
}) {
  const fmt = (value: number) =>
    formatted ? value.toLocaleString("en-US") : String(value);
  return (
    <span className={cn("diff-stats tabular-nums", className)}>
      <span className={additions > 0 ? "diff-added" : "text-muted-foreground"}>
        +{fmt(additions)}
      </span>
      <span className={deletions > 0 ? "diff-removed" : "text-muted-foreground"}>
        −{fmt(deletions)}
      </span>
    </span>
  );
}

function branchLabel(repo: GitRootSummary, detached: string) {
  if (repo.branch) return repo.branch;
  if (repo.head) return `${detached} · ${repo.head.slice(0, 7)}`;
  return detached;
}

export function GitStatusControl({
  agent,
  chatId,
  sessionId,
  actionSessionId,
  primaryRootId,
  enabled,
  active,
  onOpenDiff,
}: {
  agent: Agent;
  chatId?: string;
  sessionId?: string;
  actionSessionId?: string;
  primaryRootId: string;
  enabled: boolean;
  active?: boolean;
  onOpenDiff: (target: DiffTarget) => void;
}) {
  const { t } = useTranslation();
  const queryClient = useQueryClient();
  const [open, setOpen] = useState(false);
  const openRef = useRef(open);
  openRef.current = open;
  const suppressCloseFocus = useRef(false);
  const [selectedRootId, setSelectedRootId] = useState<string>();
  const [commitsOpen, setCommitsOpen] = useState(true);
  const [expandedCommits, setExpandedCommits] = useState(false);

  const gitWatchThrottle = useMemo(
    () =>
      createMinGapThrottle(
        () => {
          void queryClient.invalidateQueries({
            queryKey: ["git-summary", agent.id],
          });
          if (openRef.current) {
            void queryClient.invalidateQueries({
              queryKey: ["commits", agent.id],
            });
          }
        },
        GIT_WATCH_MIN_GAP_MS,
        {
          isPaused: () =>
            typeof document !== "undefined" &&
            document.visibilityState === "hidden",
        },
      ),
    [queryClient, agent.id],
  );
  useEffect(() => () => gitWatchThrottle.cancel(), [gitWatchThrottle]);
  useWorkspaceWatch({
    agentId: agent.id,
    sessionId,
    enabled,
    onEvent: (ev) => {
      const cls = classifyWorkspaceChangeEvent(ev);
      if (cls.refreshGitStatus || cls.refreshGitRefs) {
        gitWatchThrottle.trigger();
      }
    },
    onFocusRevalidate: (degraded) => {
      if (degraded) {
        gitWatchThrottle.trigger();
      } else {
        gitWatchThrottle.flushIfPending();
      }
    },
  });

  const summary = useGitSummary(
    agent.id,
    agent.profile.roots,
    sessionId,
    enabled,
  );
  const repos = summary.data ?? [];
  const activeRepo =
    repos.find((item) => item.root.id === selectedRootId) ??
    repos.find((item) => item.root.id === primaryRootId) ??
    repos[0];

  const commits = useQuery({
    queryKey: [
      "commits",
      agent.id,
      activeRepo?.root.id,
      activeRepo?.root.path,
      sessionId,
    ],
    enabled: enabled && open && !!activeRepo && !activeRepo.error,
    queryFn: ({ client, signal }) =>
      clientApi<GitCommit[]>(
        client,
        `/agents/${encodeURIComponent(agent.id)}/commits?${new URLSearchParams({
          root: activeRepo!.root.id,
          ...scopeParams(sessionId),
        })}`,
        undefined,
        "GET",
        signal,
      ),
  });

  const totals = summarizeGitRoots(summary.data);
  const hasLineStats = totals.additions > 0 || totals.deletions > 0;
  const hasFileOnly = !hasLineStats && totals.files > 0;
  const triggerCompact = !hasLineStats && !hasFileOnly;

  const triggerTitleParts = [t("git.status")];
  if (activeRepo && !activeRepo.error) {
    triggerTitleParts.push(branchLabel(activeRepo, t("git.detachedHead")));
  }
  if (hasLineStats) {
    triggerTitleParts.push(`+${totals.additions} −${totals.deletions}`);
  } else if (hasFileOnly) {
    triggerTitleParts.push(t("git.changedFiles", { count: totals.files }));
  }

  function handleOpenChange(nextOpen: boolean) {
    if (nextOpen) suppressCloseFocus.current = false;
    setOpen(nextOpen);
    if (nextOpen) {
      setExpandedCommits(false);
      void summary.refetch();
      if (activeRepo && !activeRepo.error) void commits.refetch();
    }
  }

  function refresh() {
    void summary.refetch();
    if (activeRepo && !activeRepo.error) void commits.refetch();
  }

  function openWorkingDiff(rootId: string) {
    setOpen(false);
    onOpenDiff({
      key: crypto.randomUUID(),
      rootId,
      mode: "working",
    });
  }

  function openCommitDiff(rootId: string, hash: string) {
    setOpen(false);
    onOpenDiff({
      key: crypto.randomUUID(),
      rootId,
      mode: "committed",
      commit: hash,
    });
  }

  const refreshing = summary.isFetching || (open && commits.isFetching);
  const commitList = commits.data ?? [];
  const visibleCommits = expandedCommits
    ? commitList
    : commitList.slice(0, previewCommitCount);
  const hiddenCommitCount = commitList.length - visibleCommits.length;

  return (
    <Popover open={open} onOpenChange={handleOpenChange}>
      <PopoverTrigger asChild>
        <Button
          variant="ghost"
          size={triggerCompact ? "icon-sm" : "sm"}
          className={cn(
            "git-status-trigger",
            !triggerCompact && "git-status-trigger-expanded",
            active && "text-foreground bg-accent",
          )}
          aria-label={t("git.status")}
          title={triggerTitleParts.join(" · ")}
        >
          <GitCompare aria-hidden="true" />
          {hasLineStats ? (
            <LineStats
              additions={totals.additions}
              deletions={totals.deletions}
              className="git-status-trigger-stats"
            />
          ) : hasFileOnly ? (
            <span className="git-status-trigger-count tabular-nums">
              {totals.files}
            </span>
          ) : null}
        </Button>
      </PopoverTrigger>
      <PopoverContent
        align="end"
        sideOffset={6}
        className="git-status-popover"
        aria-label={t("git.status")}
        onCloseAutoFocus={(event) => {
          if (!suppressCloseFocus.current) return;
          suppressCloseFocus.current = false;
          event.preventDefault();
        }}
      >
        <div className="git-status-header">
          <div className="git-status-identity">
            {activeRepo ? (
              <>
                <span
                  className="truncate text-[13px] font-semibold text-foreground"
                  title={activeRepo.root.path}
                >
                  {rootName(activeRepo.root)}
                </span>
                {!activeRepo.error && (
                  <>
                    <span
                      className="shrink-0 text-[11px] text-muted-foreground/60"
                      aria-hidden="true"
                    >
                      ·
                    </span>
                    <span
                      className="git-status-branch-chip"
                      title={
                        activeRepo.upstream
                          ? `${branchLabel(activeRepo, t("git.detachedHead"))} → ${activeRepo.upstream}`
                          : branchLabel(activeRepo, t("git.detachedHead"))
                      }
                    >
                      <GitBranch
                        className="size-3 shrink-0 opacity-75"
                        aria-hidden="true"
                      />
                      <span className="truncate">
                        {branchLabel(activeRepo, t("git.detachedHead"))}
                      </span>
                    </span>
                  </>
                )}
              </>
            ) : (
              <span className="truncate text-[13px] font-semibold text-foreground">
                {t("git.status")}
              </span>
            )}
          </div>
          <div className="flex shrink-0 items-center gap-1">
            {activeRepo && !activeRepo.error && !!activeRepo.ahead && (
              <span
                className="git-status-sync"
                title={t("git.ahead", { count: activeRepo.ahead })}
                aria-label={t("git.ahead", { count: activeRepo.ahead })}
              >
                <ArrowUp className="size-2.5" aria-hidden="true" />
                {activeRepo.ahead}
              </span>
            )}
            {activeRepo && !activeRepo.error && !!activeRepo.behind && (
              <span
                className="git-status-sync is-behind"
                title={t("git.behind", { count: activeRepo.behind })}
                aria-label={t("git.behind", { count: activeRepo.behind })}
              >
                <ArrowDown className="size-2.5" aria-hidden="true" />
                {activeRepo.behind}
              </span>
            )}
            <Button
              variant="ghost"
              size="icon-sm"
              className="size-6 text-muted-foreground"
              aria-label={t("git.refresh")}
              title={t("git.refresh")}
              disabled={refreshing}
              onClick={refresh}
            >
              <RefreshCw
                className={cn("size-3.5", refreshing && "animate-spin")}
                aria-hidden="true"
              />
            </Button>
          </div>
        </div>

        {summary.isPending && !summary.data ? (
          <div className="git-status-section space-y-2">
            <Skeleton className="h-8 w-full rounded-lg" />
            <Skeleton className="h-9 w-full rounded-lg" />
            <Skeleton className="h-9 w-full rounded-lg" />
          </div>
        ) : summary.error && !summary.data ? (
          <div className="git-status-section text-xs text-destructive">
            {summary.error.message || t("git.loadFailed")}
          </div>
        ) : !activeRepo ? (
          <div className="git-status-section text-xs text-muted-foreground">
            {t("diff.noRepository")}
          </div>
        ) : (
          <>
            {repos.length > 1 && (
              <div className="git-status-repos-wrap">
                <div
                  className="git-status-repos"
                  role="listbox"
                  aria-label={t("git.repositories")}
                >
                  {repos.map((repo) => {
                    const selected = repo.root.id === activeRepo.root.id;
                    const dirty = !repo.error && repo.files > 0;
                    const title = repo.error
                      ? `${repo.root.path} · ${t("git.loadFailed")}`
                      : `${repo.root.path} · ${branchLabel(repo, t("git.detachedHead"))}`;
                    return (
                      <button
                        key={repo.root.id}
                        type="button"
                        role="option"
                        aria-selected={selected}
                        className={cn(
                          "git-status-repo",
                          selected && "selected",
                        )}
                        title={title}
                        onClick={() => {
                          setSelectedRootId(repo.root.id);
                          setExpandedCommits(false);
                        }}
                      >
                        <span
                          className={cn(
                            "git-status-repo-dot",
                            repo.error
                              ? "is-error"
                              : dirty && "is-dirty",
                          )}
                          aria-hidden="true"
                        />
                        <span className="truncate">{rootName(repo.root)}</span>
                      </button>
                    );
                  })}
                </div>
              </div>
            )}

            {activeRepo.error ? (
              <div className="git-status-section text-xs text-destructive">
                {activeRepo.error}
              </div>
            ) : (
              <div className="git-status-status-wrap">
                <button
                  type="button"
                  className="git-status-action-row"
                  title={
                    activeRepo.truncated
                      ? t("git.statsTruncated")
                      : activeRepo.files > 0
                        ? t("git.uncommitted")
                        : t("git.clean")
                  }
                  onClick={() => openWorkingDiff(activeRepo.root.id)}
                >
                  <span className="flex min-w-0 flex-1 items-center gap-1.5">
                    {activeRepo.files > 0 ? (
                      <FileDiff
                        className="size-3.5 shrink-0 text-muted-foreground"
                        aria-hidden="true"
                      />
                    ) : (
                      <Check
                        className="size-3.5 shrink-0 text-muted-foreground"
                        aria-hidden="true"
                      />
                    )}
                    <span className="truncate text-[12px] font-medium text-foreground tabular-nums">
                      {activeRepo.files > 0
                        ? t("git.uncommittedFiles", { count: activeRepo.files })
                        : t("git.clean")}
                    </span>
                  </span>
                  <span className="flex shrink-0 items-center gap-1.5">
                    {activeRepo.files > 0 ? (
                      <LineStats
                        additions={activeRepo.additions}
                        deletions={activeRepo.deletions}
                        formatted
                        className="text-[12px] font-medium"
                      />
                    ) : (
                      <span className="text-[11px] text-muted-foreground">
                        {t("diff.viewChanges")}
                      </span>
                    )}
                    <ChevronRight
                      className="size-3 shrink-0 text-muted-foreground"
                      aria-hidden="true"
                    />
                  </span>
                </button>
              </div>
            )}

            {!activeRepo.error && (actionSessionId ?? sessionId) && (
              <SessionPRStatusSection
                key={actionSessionId ?? sessionId}
                sessionId={actionSessionId ?? sessionId}
                open={open}
                readOnly={agent.archived}
                onAfterSendFix={() => {
                  suppressCloseFocus.current = true;
                  setOpen(false);
                }}
              />
            )}

            {!activeRepo.error && !agent.archived && (
              <ChangeActionPanelSection
                scopedActions={agent.profile.changeActions}
                target={{
                  agentId: agent.id,
                  chatId,
                  sessionId: actionSessionId ?? sessionId,
                }}
                promptContext={{
                  multiRoot: repos.length > 1,
                  repoName: rootName(activeRepo.root),
                  rootPath: activeRepo.root.path,
                  branch: activeRepo.branch,
                }}
                onAfterTrigger={() => {
                  suppressCloseFocus.current = true;
                  setOpen(false);
                }}
              />
            )}

            {!activeRepo.error && (
              <div className="git-status-commits">
                <button
                  type="button"
                  className="git-status-drawer-toggle"
                  aria-expanded={commitsOpen}
                  onClick={() => setCommitsOpen((v) => !v)}
                >
                  <span className="inline-flex items-center gap-1.5">
                    <span>{t("git.recentCommits")}</span>
                    {commits.data && commitList.length > 0 && (
                      <span className="font-normal text-muted-foreground tabular-nums">
                        · {commitList.length}
                      </span>
                    )}
                  </span>
                  <ChevronDown
                    className={cn(
                      "size-3.5 text-muted-foreground transition-transform duration-150",
                      !commitsOpen && "-rotate-90",
                    )}
                    aria-hidden="true"
                  />
                </button>
                {commitsOpen && (
                  <div className="git-status-drawer-body">
                    {commits.isPending && !commits.data ? (
                      <div className="space-y-1 px-1.5 py-1">
                        <Skeleton className="h-6 w-full rounded-md" />
                        <Skeleton className="h-6 w-full rounded-md" />
                        <Skeleton className="h-6 w-full rounded-md" />
                      </div>
                    ) : commits.error ? (
                      <p className="px-2 py-1.5 text-xs text-destructive">
                        {commits.error.message}
                      </p>
                    ) : visibleCommits.length === 0 ? (
                      <p className="px-2 py-2 text-xs text-muted-foreground">
                        {t("diff.noCommits")}
                      </p>
                    ) : (
                      <>
                        <div className="git-status-commit-list">
                          {visibleCommits.map((item, index) => {
                            const unpushed =
                              (activeRepo.ahead ?? 0) > 0 &&
                              index < (activeRepo.ahead ?? 0);
                            return (
                              <button
                                key={item.hash}
                                type="button"
                                className="git-status-commit-row"
                                title={`${item.hash.slice(0, 7)} · ${item.subject}`}
                                onClick={() =>
                                  openCommitDiff(activeRepo.root.id, item.hash)
                                }
                              >
                                <span
                                  className={cn(
                                    "git-status-commit-dot",
                                    unpushed && "is-unpushed",
                                  )}
                                  aria-hidden="true"
                                />
                                <span
                                  className={cn(
                                    "min-w-0 flex-1 truncate text-[12px]",
                                    unpushed || !(activeRepo.ahead ?? 0)
                                      ? "text-foreground"
                                      : "text-foreground/75",
                                  )}
                                >
                                  {item.subject}
                                </span>
                                <CommitTime timestamp={item.committedAt} />
                              </button>
                            );
                          })}
                        </div>
                        {(hiddenCommitCount > 0 || expandedCommits) && (
                          <button
                            type="button"
                            className="git-status-commits-more"
                            onClick={() => setExpandedCommits((v) => !v)}
                          >
                            {expandedCommits
                              ? t("git.showFewerCommits")
                              : t("git.showMoreCommits", {
                                  count: hiddenCommitCount,
                                })}
                          </button>
                        )}
                      </>
                    )}
                  </div>
                )}
              </div>
            )}
          </>
        )}
      </PopoverContent>
    </Popover>
  );
}
