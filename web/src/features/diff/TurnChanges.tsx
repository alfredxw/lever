import {
  createContext,
  useContext,
  useEffect,
  useId,
  useRef,
  useState,
  type ReactNode,
  type RefObject,
} from "react";
import { useTranslation } from "react-i18next";
import {
  AlertTriangle,
  ArrowUpRight,
  ChevronDown,
  ChevronRight,
  FileDiff,
  Folder,
} from "lucide-react";
import type {
  ChangeAction,
  DiffFile,
  Run,
  RunChanges,
} from "@/api/types.gen";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuLabel,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { rootName } from "@/features/files/filePaths";
import { cn } from "@/lib/utils";
import { ChangeActionFooterActions } from "./ChangeActionControls";
import { formatCaptureError } from "./captureError";
import {
  useEffectiveChangeActions,
  type ChangeActionPromptContext,
} from "./changeActions";

const previewFileCount = 3;
const drawerPreviewFileCount = 5;

export type TurnSelection = {
  runId: string;
  rootId: string;
  sessionId: string;
  path?: string;
};
export const DiffNavigation = createContext<
  (selection: TurnSelection, owner: string) => void
>(() => {});

function sumDiffStats(files: readonly DiffFile[]) {
  let additions = 0;
  let deletions = 0;
  for (const file of files) {
    additions += file.additions;
    deletions += file.deletions;
  }
  return { additions, deletions };
}

export function DiffStats({ files }: { files: DiffFile[] }) {
  const { additions, deletions } = sumDiffStats(files);
  return (
    <span className="diff-stats">
      <span className="diff-added">+{additions}</span>
      <span className="diff-removed">−{deletions}</span>
    </span>
  );
}

function visibleFooterActionsForWidth(width: number, reserveLeft: number) {
  if (width <= 0) return 4;
  if (width < 360 + reserveLeft) return 1;
  if (width < 470 + reserveLeft) return 2;
  if (width < 570 + reserveLeft) return 3;
  return 4;
}

function useCardWidth(ref: RefObject<HTMLElement | null>, enabled: boolean) {
  const [cardWidth, setCardWidth] = useState(0);
  useEffect(() => {
    if (!enabled) return;
    const node = ref.current;
    if (!node || typeof ResizeObserver === "undefined") return;
    setCardWidth(node.clientWidth);
    const observer = new ResizeObserver((entries) => {
      const next = Math.round(entries[0]?.contentRect.width ?? 0);
      setCardWidth((prev) => (prev === next ? prev : next));
    });
    observer.observe(node);
    return () => observer.disconnect();
  }, [ref, enabled]);
  return cardWidth;
}

function fileBasename(path: string) {
  const idx = path.lastIndexOf("/");
  return idx >= 0 ? path.slice(idx + 1) : path;
}

function summarizeFilesHint(
  files: readonly DiffFile[],
  t: (key: string, options?: Record<string, unknown>) => string,
) {
  const preview = files
    .slice(0, 3)
    .map((file) => fileBasename(file.path))
    .join(", ");
  if (files.length <= 3) return preview;
  return t("diff.filesSummaryMore", {
    files: preview,
    count: files.length,
    more: files.length - 3,
  });
}

function TurnFileRow({
  file,
  selection,
  agentId,
  className,
}: {
  file: DiffFile;
  selection: TurnSelection;
  agentId: string;
  className?: string;
}) {
  const open = useContext(DiffNavigation);
  const nameStart = file.path.lastIndexOf("/") + 1;
  return (
    <Button
      variant="ghost"
      className={cn("turn-changes-file", className)}
      title={file.path}
      onClick={() => open({ ...selection, path: file.path }, agentId)}
    >
      <span className="turn-changes-path truncate">
        <span className="text-muted-foreground">
          {file.path.slice(0, nameStart)}
        </span>
        {file.path.slice(nameStart)}
      </span>
      <DiffStats files={[file]} />
    </Button>
  );
}

function TurnErrorRows({
  errors,
}: {
  errors: readonly Pick<RunChanges, "root" | "error">[];
}) {
  const { t } = useTranslation();
  if (errors.length === 0) return null;
  return (
    <>
      {errors.map((change) => (
        <div
          key={change.root.id}
          className="turn-changes-error-row"
          role="status"
          title={change.error}
        >
          <AlertTriangle
            className="turn-changes-error-icon size-3.5 shrink-0"
            aria-hidden="true"
          />
          <span className="min-w-0 truncate">
            <strong className="font-medium text-foreground">
              {rootName(change.root)}
            </strong>
            {" · "}
            {formatCaptureError(change.error ?? "", t)}
          </span>
        </div>
      ))}
    </>
  );
}

function TurnSingleChangeCard({
  run,
  change,
  errors,
  preview,
  scopedActions,
  showActions,
  multiRoot,
}: {
  run: Run;
  change: Pick<RunChanges, "root" | "files">;
  errors: readonly Pick<RunChanges, "root" | "error">[];
  preview?: ReactNode;
  scopedActions?: readonly ChangeAction[];
  showActions?: boolean;
  multiRoot?: boolean;
}) {
  const { t } = useTranslation();
  const open = useContext(DiffNavigation);
  const { actions, context } = useEffectiveChangeActions(scopedActions);
  const [expanded, setExpanded] = useState(false);
  const cardRef = useRef<HTMLElement>(null);
  const filesId = useId();
  const remaining = change.files.length - previewFileCount;
  const files = expanded
    ? change.files
    : change.files.slice(0, previewFileCount);
  const selection = {
    runId: run.id,
    rootId: change.root.id,
    sessionId: run.sessionId,
  };
  const title = t("diff.fileCount", { count: change.files.length });
  const repoLabel = rootName(change.root);
  const mergedFooter = Boolean(
    showActions && context && (actions.length > 0 || context.openManager),
  );
  const cardWidth = useCardWidth(cardRef, mergedFooter);
  const maxVisible = visibleFooterActionsForWidth(
    cardWidth,
    remaining > 0 ? 40 : 0,
  );
  const showRepoInHeader = Boolean(multiRoot && remaining > 0);

  return (
    <section ref={cardRef} className="turn-changes" aria-label={title}>
      <div className="turn-changes-summary">
        <span className="turn-changes-icon" aria-hidden="true">
          <FileDiff />
        </span>
        <div className="turn-changes-heading">
          <span>{title}</span>
          <div className="turn-changes-meta-row">
            <DiffStats files={change.files} />
            {showRepoInHeader && (
              <span
                className="turn-changes-subtitle truncate"
                title={change.root.path}
              >
                {"· "}
                {repoLabel}
              </span>
            )}
          </div>
        </div>
        <Button
          variant="outline"
          size="sm"
          onClick={() => open(selection, run.agentId)}
        >
          {t("diff.viewChanges")}
        </Button>
      </div>
      <div
        className={cn("turn-changes-files", expanded && "is-scrollable")}
        id={filesId}
      >
        {files.map((file) => (
          <TurnFileRow
            key={file.path}
            file={file}
            selection={selection}
            agentId={run.agentId}
          />
        ))}
      </div>
      <TurnErrorRows errors={errors} />
      {preview}
      {mergedFooter ? (
        <div className="turn-changes-footer">
          {remaining > 0 ? (
            <Button
              type="button"
              variant="ghost"
              size="sm"
              className="turn-changes-footer-expand"
              aria-expanded={expanded}
              aria-controls={filesId}
              onClick={() => setExpanded((value) => !value)}
            >
              <span>
                {expanded
                  ? t("changeActions.collapseFiles")
                  : t("changeActions.remainingFiles", { count: remaining })}
              </span>
              <ChevronDown className="size-3.5" aria-hidden="true" />
            </Button>
          ) : (
            <span className="turn-changes-footer-repo" title={change.root.path}>
              <Folder className="size-3 shrink-0" aria-hidden="true" />
              <span className="truncate">{repoLabel}</span>
            </span>
          )}
          <ChangeActionFooterActions
            scopedActions={scopedActions}
            maxVisible={maxVisible}
            target={{
              agentId: run.agentId,
              chatId: run.chatId,
              sessionId: run.sessionId,
            }}
            promptContext={{
              multiRoot,
              repoName: repoLabel,
              rootPath: change.root.path,
            }}
          />
        </div>
      ) : remaining > 0 ? (
        <Button
          variant="ghost"
          className="turn-changes-toggle"
          aria-expanded={expanded}
          aria-controls={filesId}
          onClick={() => setExpanded((value) => !value)}
        >
          {expanded
            ? t("diff.showFewerFiles")
            : t("diff.showMoreFiles", { count: remaining })}
          <ChevronDown data-icon="inline-end" />
        </Button>
      ) : null}
    </section>
  );
}

function TurnMultiChangeCard({
  run,
  changes,
  errors,
  preview,
  scopedActions,
  showActions,
}: {
  run: Run;
  changes: readonly Pick<RunChanges, "root" | "files">[];
  errors: readonly Pick<RunChanges, "root" | "error">[];
  preview?: ReactNode;
  scopedActions?: readonly ChangeAction[];
  showActions?: boolean;
}) {
  const { t } = useTranslation();
  const open = useContext(DiffNavigation);
  const { actions, context } = useEffectiveChangeActions(scopedActions);
  const cardRef = useRef<HTMLElement>(null);
  const baseId = useId();
  const [actionScope, setActionScope] = useState<string>("all");
  const [openedRoots, setOpenedRoots] = useState<Set<string>>(() => new Set());
  const [expandedRoots, setExpandedRoots] = useState<Set<string>>(
    () => new Set(),
  );

  const mergedFooter = Boolean(
    showActions && context && (actions.length > 0 || context.openManager),
  );
  const cardWidth = useCardWidth(cardRef, true);
  const effectiveScope =
    actionScope === "all" ||
    changes.some((change) => change.root.id === actionScope)
      ? actionScope
      : "all";
  const scopedChange =
    effectiveScope === "all"
      ? undefined
      : changes.find((change) => change.root.id === effectiveScope);

  const allFiles = changes.flatMap((change) => change.files);
  const totalFiles = allFiles.length;
  const title = t("diff.fileCount", { count: totalFiles });
  const dirSummary = [
    t("diff.directoryCount", { count: changes.length }),
    errors.length > 0 ? t("diff.errorCount", { count: errors.length }) : null,
  ]
    .filter(Boolean)
    .join(" · ");

  const primaryRoot = scopedChange?.root ?? changes[0].root;
  const primarySelection: TurnSelection = {
    runId: run.id,
    rootId: primaryRoot.id,
    sessionId: run.sessionId,
  };
  const maxVisible = visibleFooterActionsForWidth(cardWidth, 85);
  const showDiffBar = cardWidth === 0 || cardWidth >= 420;

  const promptContext: ChangeActionPromptContext = scopedChange
    ? {
        multiRoot: true,
        repoName: rootName(scopedChange.root),
        rootPath: scopedChange.root.path,
      }
    : {
        multiRoot: true,
        repos: changes.map((change) => ({
          name: rootName(change.root),
          path: change.root.path,
        })),
      };

  function toggleDrawer(rootId: string) {
    setOpenedRoots((prev) => {
      const next = new Set(prev);
      if (next.has(rootId)) next.delete(rootId);
      else next.add(rootId);
      return next;
    });
  }

  function toggleFullFiles(rootId: string) {
    setExpandedRoots((prev) => {
      const next = new Set(prev);
      if (next.has(rootId)) next.delete(rootId);
      else next.add(rootId);
      return next;
    });
  }

  return (
    <section ref={cardRef} className="turn-changes" aria-label={title}>
      <div className="turn-changes-summary">
        <span className="turn-changes-icon" aria-hidden="true">
          <FileDiff />
        </span>
        <div className="turn-changes-heading">
          <span>{title}</span>
          <div className="turn-changes-meta-row">
            <DiffStats files={allFiles} />
            <span className="turn-changes-subtitle truncate">
              {"· "}
              {dirSummary}
            </span>
          </div>
        </div>
        <Button
          variant="outline"
          size="sm"
          onClick={() => open(primarySelection, run.agentId)}
        >
          {t("diff.viewChanges")}
        </Button>
      </div>

      <div className="turn-changes-repos">
        {changes.map((change) => {
          const repoLabel = rootName(change.root);
          const isOpen = openedRoots.has(change.root.id);
          const isFull = expandedRoots.has(change.root.id);
          const isTargeted =
            mergedFooter && scopedChange?.root.id === change.root.id;
          const isDimmed =
            mergedFooter &&
            Boolean(scopedChange) &&
            scopedChange?.root.id !== change.root.id;
          const drawerId = `${baseId}-${change.root.id}`;
          const selection: TurnSelection = {
            runId: run.id,
            rootId: change.root.id,
            sessionId: run.sessionId,
          };
          const shownFiles = isFull
            ? change.files
            : change.files.slice(0, drawerPreviewFileCount);
          const remaining = Math.max(
            0,
            change.files.length - drawerPreviewFileCount,
          );
          const { additions, deletions } = sumDiffStats(change.files);
          const totalLines = additions + deletions;
          const addPct =
            totalLines > 0 ? Math.round((additions / totalLines) * 100) : 0;
          const delPct = totalLines > 0 ? 100 - addPct : 0;

          return (
            <div
              key={change.root.id}
              className={cn(
                "turn-changes-repo-item",
                isTargeted && "is-targeted",
                isDimmed && "is-dimmed",
              )}
            >
              <div className="turn-changes-repo-row">
                <button
                  type="button"
                  className="turn-changes-repo-trigger"
                  aria-expanded={isOpen}
                  aria-controls={drawerId}
                  aria-label={t(
                    isOpen ? "diff.collapseRepoFiles" : "diff.expandRepoFiles",
                    { name: repoLabel },
                  )}
                  title={change.root.path}
                  onClick={() => toggleDrawer(change.root.id)}
                >
                  <ChevronRight
                    className="turn-changes-repo-chevron size-3.5 shrink-0"
                    aria-hidden="true"
                  />
                  <span className="turn-changes-repo-main">
                    <span className="turn-changes-repo-top">
                      <Folder
                        className="turn-changes-repo-folder size-3.5 shrink-0"
                        aria-hidden="true"
                      />
                      <span className="turn-changes-repo-name truncate">
                        {repoLabel}
                      </span>
                      <span className="turn-changes-repo-pill">
                        {t("diff.repoFilesCount", {
                          count: change.files.length,
                        })}
                      </span>
                    </span>
                    {!isOpen && (
                      <span className="turn-changes-repo-hint truncate">
                        {summarizeFilesHint(change.files, t)}
                      </span>
                    )}
                  </span>
                </button>
                <div className="turn-changes-repo-right">
                  <Button
                    type="button"
                    variant="ghost"
                    size="icon-sm"
                    className="turn-changes-repo-diff-btn"
                    aria-label={t("diff.viewRepoChanges", { name: repoLabel })}
                    title={t("diff.viewRepoChanges", { name: repoLabel })}
                    onClick={() => open(selection, run.agentId)}
                  >
                    <ArrowUpRight className="size-3.5" aria-hidden="true" />
                  </Button>
                  <div className="turn-changes-repo-stat-col">
                    <DiffStats files={change.files} />
                    {showDiffBar && totalLines > 0 && (
                      <span className="turn-changes-diff-bar" aria-hidden="true">
                        {addPct > 0 && (
                          <span
                            className="turn-changes-diff-bar-add"
                            style={{ width: `${addPct}%` }}
                          />
                        )}
                        {delPct > 0 && (
                          <span
                            className="turn-changes-diff-bar-del"
                            style={{ width: `${delPct}%` }}
                          />
                        )}
                      </span>
                    )}
                  </div>
                </div>
              </div>
              {isOpen && (
                <div
                  id={drawerId}
                  className={cn(
                    "turn-changes-drawer",
                    isFull && "is-scrollable",
                  )}
                >
                  {shownFiles.map((file) => (
                    <TurnFileRow
                      key={file.path}
                      file={file}
                      selection={selection}
                      agentId={run.agentId}
                      className="turn-changes-drawer-file"
                    />
                  ))}
                  {remaining > 0 && (
                    <Button
                      type="button"
                      variant="ghost"
                      size="sm"
                      className="turn-changes-drawer-more"
                      aria-expanded={isFull}
                      onClick={() => toggleFullFiles(change.root.id)}
                    >
                      <span>
                        {isFull
                          ? t("changeActions.collapseFiles")
                          : t("changeActions.remainingFiles", {
                              count: remaining,
                            })}
                      </span>
                      <ChevronDown className="size-3.5" aria-hidden="true" />
                    </Button>
                  )}
                </div>
              )}
            </div>
          );
        })}
        <TurnErrorRows errors={errors} />
      </div>

      {preview}

      {mergedFooter && (
        <div className="turn-changes-footer">
          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <button
                type="button"
                className={cn(
                  "turn-changes-scope-trigger",
                  scopedChange && "is-scoped",
                )}
                aria-label={t("changeActions.scopeLabel")}
                title={
                  scopedChange
                    ? scopedChange.root.path
                    : t("changeActions.scopeAll")
                }
              >
                <Folder className="size-3 shrink-0 text-muted-foreground" aria-hidden="true" />
                <span className="truncate">
                  {scopedChange
                    ? t("changeActions.scopeOnly", {
                        name: rootName(scopedChange.root),
                      })
                    : t("changeActions.scopeAllShort", {
                        count: changes.length,
                      })}
                </span>
                <ChevronDown
                  className="size-3 shrink-0 text-muted-foreground"
                  aria-hidden="true"
                />
              </button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="start" side="top" className="min-w-52">
              <DropdownMenuLabel>
                {t("changeActions.scopeLabel")}
              </DropdownMenuLabel>
              <DropdownMenuRadioGroup
                value={effectiveScope}
                onValueChange={setActionScope}
              >
                <DropdownMenuRadioItem value="all">
                  <span className="min-w-0 flex-1 truncate">
                    {t("changeActions.scopeAll")}
                  </span>
                  <span className="text-[11.5px] text-muted-foreground tabular-nums">
                    {t("changeActions.scopeAllCount", {
                      count: changes.length,
                    })}
                  </span>
                </DropdownMenuRadioItem>
                <DropdownMenuSeparator />
                {changes.map((change) => {
                  const name = rootName(change.root);
                  return (
                    <DropdownMenuRadioItem
                      key={change.root.id}
                      value={change.root.id}
                      title={change.root.path}
                    >
                      <span className="min-w-0 flex-1 truncate">
                        {t("changeActions.scopeOnly", { name })}
                      </span>
                      <span className="text-[11.5px] text-muted-foreground tabular-nums">
                        {t("diff.repoFilesCount", {
                          count: change.files.length,
                        })}
                      </span>
                    </DropdownMenuRadioItem>
                  );
                })}
              </DropdownMenuRadioGroup>
            </DropdownMenuContent>
          </DropdownMenu>

          <ChangeActionFooterActions
            scopedActions={scopedActions}
            maxVisible={maxVisible}
            target={{
              agentId: run.agentId,
              chatId: run.chatId,
              sessionId: run.sessionId,
            }}
            promptContext={promptContext}
          />
        </div>
      )}
    </section>
  );
}

export function TurnChanges({
  run,
  preview,
  scopedActions,
  showActions,
  multiRoot,
}: {
  run: Run;
  preview?: (rootId: string, file: DiffFile) => ReactNode;
  scopedActions?: readonly ChangeAction[];
  showActions?: boolean;
  multiRoot?: boolean;
}) {
  const { t } = useTranslation();
  if (!run.finishedAt && run.status !== "paused") return null;
  const native = run.turnDiff;
  if (native && !native.reported && !native.error) return null;
  const changes = native ? [native] : (run.changes ?? []);
  const validChanges = changes.filter(
    (change) => !change.error && change.files.length > 0,
  );
  const errorChanges = changes.filter((change) => Boolean(change.error));

  if (validChanges.length === 0) {
    if (errorChanges.length === 0) return null;
    return (
      <>
        {errorChanges.map((change) => (
          <p
            key={change.root.id}
            className="text-xs text-muted-foreground"
            role="status"
            title={change.error}
          >
            {formatCaptureError(change.error ?? "", t)}
          </p>
        ))}
      </>
    );
  }

  const firstPreviewChange = validChanges.find((change) =>
    change.files.some((file) => !file.binary),
  );
  const previewFile = firstPreviewChange?.files.find((item) => !item.binary);
  const previewNode =
    firstPreviewChange && previewFile
      ? preview?.(firstPreviewChange.root.id, previewFile)
      : undefined;

  if (validChanges.length === 1) {
    return (
      <TurnSingleChangeCard
        run={run}
        change={validChanges[0]}
        errors={errorChanges}
        preview={previewNode}
        scopedActions={scopedActions}
        showActions={showActions}
        multiRoot={multiRoot}
      />
    );
  }

  return (
    <TurnMultiChangeCard
      run={run}
      changes={validChanges}
      errors={errorChanges}
      preview={previewNode}
      scopedActions={scopedActions}
      showActions={showActions}
    />
  );
}
