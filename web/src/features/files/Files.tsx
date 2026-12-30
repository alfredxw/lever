import { useTranslation } from "react-i18next";
import {
  lazy,
  Suspense,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react";
import type { JSONContent } from "@tiptap/core";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
  AlertCircle,
  AppWindow,
  Copy,
  Download,
  ExternalLink,
  Eye,
  FileCode,
  FolderOpen,
  Folders,
  MoreHorizontal,
  RefreshCw,
  Save,
  Search,
  WrapText,
} from "lucide-react";
import { isDesktopApp, desktopRuntime } from "@/api/desktop";
import { toast } from "sonner";
import type { Root, Scope } from "@/api/types.gen";
import { Dialogs } from "@/api/desktop";
import { APIError, hasNodeBlobFetcher } from "@/api/client";
import { useHost } from "@/api/hostContext";
import { downloadApiFile, useResolvedApiUrl } from "@/api/mediaUrl";
import { copyTextToClipboard } from "@/lib/clipboard";
import { cn } from "@/lib/utils";
import { useCompactPanel } from "@/hooks/useCompactPanel";
import { Button } from "@/components/ui/button";
import { ErrorNotice, Loading } from "@/components/common";
import { MarkdownPreview } from "./MarkdownPreview";
import { MarkdownReviewLayer } from "./MarkdownReviewLayer";
import {
  buildDocReviewContent,
  buildDocReviewMarkdown,
  docDisplayPath,
  docFileKey,
  formatDocLineRange,
  isDocCommentOutdated,
  loadDocReviewComments,
  resolveCommentFileSelection,
  saveDocReviewComments,
  sortDocComments,
  type DocComment,
  type DocCommentKind,
} from "./docReview";
import {
  ReviewSummaryControls,
  type ReviewSummaryItem,
} from "@/components/workbench/ReviewControls";
import { TooltipProvider } from "@/components/ui/tooltip";
import {
  ariaShortcut,
  fileSaveShortcut,
  useShortcutListener,
} from "@/features/settings/shortcuts";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import {
  Empty,
  EmptyDescription,
  EmptyHeader,
  EmptyMedia,
  EmptyTitle,
} from "@/components/ui/empty";
import {
  fileCacheKeyPrefix,
  fileContentQuery,
  fileSaveError,
  fileURL,
  isDirectoryError,
  isFileConflict,
  isRecentSelfSave,
  markFileExternallyChanged,
  useFileDraft,
} from "./fileDrafts";
import {
  classifyWorkspaceChangeEvent,
  REMOVED_FILE_RECHECK_MS,
  runOrDeferTreeInvalidation,
  useWorkspaceWatch,
} from "./useWorkspaceWatch";
import { FileToolbar } from "./FileToolbar";
import { ToolbarButton } from "@/components/ui/toolbar-button";
import { FileSidebar } from "./FileSidebar";
import { FileTree } from "./FileTree";
import {
  absoluteFilePath,
  hostFileSelection,
  resolveWorkspaceFile,
  workspaceFilePath,
  type FileSelection,
  type DirectorySelection,
} from "./filePaths";
import { savedPreference, useFilePreviewMode } from "./filePreferences";
import {
  FileSourceContext,
  fileReadOnly,
  fileSourceKey,
  hostFileSource,
  isSkillEntry,
  useFileSource,
  type FileSource,
  type HostFileSource,
  type SkillFileSource,
} from "./fileSource";
import { relocateEntry, useEntryChanges } from "./fileOperations";
import { fileKind, isTextKind } from "./preview/fileKind";
import { HtmlFrame } from "./preview/HtmlFrame";
import { htmlPreviewTitle } from "./preview/htmlPreviewNavigation";
import {
  canOpenPopoutForSrc,
  openHtmlPopout,
  openMediaPopout,
} from "@/features/popout/openPopout";
import {
  PreviewDownload,
  PreviewUnavailable,
} from "./preview/PreviewUnavailable";
import "./preview/preview.css";
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
  DialogDescription,
  DialogFooter,
  DialogClose,
} from "@/components/ui/dialog";

const FileEditor = lazy(() => import("./Editor"));
const AssetPreview = lazy(() => import("./preview/AssetPreview"));
const RichTextPreview = lazy(() => import("./preview/RichTextPreview"));

type SidebarMode = "path" | "content";
type SidebarView = SidebarMode | "closed";

type ExternalFileSelection = FileSelection & {
  source?: SkillFileSource | HostFileSource;
};

export type FileDocumentControls = {
  path: string;
  preview: boolean;
  sourceAvailable: boolean;
  readOnly: boolean;
  status: ReactNode;
  setPreview: (value: boolean) => void;
  canSave: boolean;
  save: () => void;
};

type DocumentHeader = (document?: FileDocumentControls) => ReactNode;

const parentDirectory = (selection: FileSelection): DirectorySelection => ({
  root: selection.root,
  path:
    selection.path === "."
      ? "."
      : selection.path.split("/").slice(0, -1).join("/") || ".",
});

export type FilesReviewProps = {
  scopeKey: string;
  canSubmit: boolean;
  onSubmit: (content: JSONContent[]) => Promise<void>;
};

export function Files({
  source,
  scope,
  dark,
  initialFile,
  initialDirectoryOpen = true,
  initialPreview,
  active,
  detail,
  workspaceRoots,
  onOpenExternalFile,
  review,
}: {
  source: FileSource;
  scope: Scope;
  dark: boolean;
  initialFile?: FileSelection;
  initialDirectoryOpen?: boolean;
  initialPreview?: boolean;
  active: boolean;
  detail?: {
    rootLabel: string;
    header: (
      directoryToggle: ReactNode,
      document?: FileDocumentControls,
    ) => ReactNode;
  };
  workspaceRoots?: Root[];
  onOpenExternalFile?: (file: ExternalFileSelection) => void;
  review?: FilesReviewProps;
}) {
  const { t } = useTranslation();
  const queryClient = useQueryClient();
  const host = source.kind === "host";
  const sourceKey = fileSourceKey(source);
  useWorkspaceWatch({
    agentId: source.kind === "agent" ? source.id : undefined,
    sessionId: source.kind === "agent" ? source.sessionId : undefined,
    workingCopyId: source.kind === "agent" ? source.workingCopyId : undefined,
    enabled: active && source.kind === "agent",
    onEvent: (ev) => {
      const cls = classifyWorkspaceChangeEvent(ev);
      if (cls.refreshDirs) {
        const dirsToRefresh = cls.refreshDirs;
        const rootId = ev.rootId;
        runOrDeferTreeInvalidation(sourceKey, () => {
          void queryClient.invalidateQueries({
            queryKey: rootId ? ["files", sourceKey, rootId] : ["files", sourceKey],
            predicate: (q) => {
              if (dirsToRefresh === "all") return true;
              const dir = q.queryKey[4];
              return typeof dir === "string" && dirsToRefresh.includes(dir);
            },
          });
        });
      }
      if (cls.refreshSearch) {
        void queryClient.invalidateQueries({
          queryKey: ["file-search", sourceKey],
        });
      }
    },
    onFocusRevalidate: (degraded) => {
      if (!degraded) return;
      runOrDeferTreeInvalidation(sourceKey, () => {
        void queryClient.invalidateQueries({ queryKey: ["files", sourceKey] });
      });
      void queryClient.invalidateQueries({
        queryKey: ["file-search", sourceKey],
      });
    },
  });
  const panel = useRef<HTMLDivElement>(null);
  const directoryToggle = useRef<HTMLButtonElement>(null);
  const [file, setFile] = useState<FileSelection | undefined>(initialFile);
  const [directory, setDirectory] = useState<DirectorySelection | undefined>(
    () => initialFile && parentDirectory(initialFile),
  );
  const revealDirectory = useCallback((next: DirectorySelection) => {
    setDirectory((current) =>
      current &&
      current.root.id === next.root.id &&
      current.root.path === next.root.path &&
      current.path === next.path
        ? current
        : next,
    );
  }, []);
  const compact = useCompactPanel(panel);
  const [wideSidebar, setWideSidebar] = useState<SidebarView>(
    !host && initialDirectoryOpen ? "path" : "closed",
  );
  const [compactSidebar, setCompactSidebar] = useState<SidebarView>();
  const sidebarView = compact
    ? (compactSidebar ?? (file ? "closed" : "path"))
    : wideSidebar;
  const showSidebar = !host && sidebarView !== "closed";
  const [wordWrap, setWordWrap] = useState(() => savedPreference("wrap", true));
  const [preview, setPreview] = useFilePreviewMode(initialPreview);
  const reviewScopeKey = review?.scopeKey;
  const [docComments, setDocComments] = useState<DocComment[]>(() =>
    reviewScopeKey ? loadDocReviewComments(reviewScopeKey) : [],
  );
  const [submittingReview, setSubmittingReview] = useState(false);
  const [focusComment, setFocusComment] = useState<{
    id: string;
    fileKey: string;
  }>();
  const [currentOutdatedIds, setCurrentOutdatedIds] = useState<
    ReadonlySet<string>
  >(() => new Set());
  const handleOutdatedChange = useCallback((next: ReadonlySet<string>) => {
    setCurrentOutdatedIds((previous) => {
      if (
        previous.size === next.size &&
        [...previous].every((id) => next.has(id))
      ) {
        return previous;
      }
      return next;
    });
  }, []);
  const handleFocusHandled = useCallback(() => setFocusComment(undefined), []);
  useEffect(() => {
    setDocComments(reviewScopeKey ? loadDocReviewComments(reviewScopeKey) : []);
    setFocusComment(undefined);
    setCurrentOutdatedIds(new Set());
  }, [reviewScopeKey]);
  const updateDocComments = useCallback(
    (updater: (previous: DocComment[]) => DocComment[]) => {
      if (!reviewScopeKey) return;
      setDocComments((previous) => {
        const next = updater(previous);
        saveDocReviewComments(reviewScopeKey, next);
        return next;
      });
    },
    [reviewScopeKey],
  );
  const addDocComment = useCallback(
    (comment: DocComment) => {
      updateDocComments((previous) => [...previous, comment]);
    },
    [updateDocComments],
  );
  const editDocComment = useCallback(
    (id: string, kind: DocCommentKind, body: string) => {
      updateDocComments((previous) =>
        previous.map((item) =>
          item.id === id ? { ...item, kind, body } : item,
        ),
      );
    },
    [updateDocComments],
  );
  const deleteDocComment = useCallback(
    (id: string) => {
      updateDocComments((previous) => previous.filter((item) => item.id !== id));
    },
    [updateDocComments],
  );
  const currentFileKey = file ? docFileKey(source, file) : undefined;
  const sortedDocComments = useMemo(
    () => sortDocComments(docComments, currentFileKey),
    [docComments, currentFileKey],
  );
  const clearDocComments = useCallback(() => {
    const removed = docComments;
    if (removed.length === 0) return;
    updateDocComments(() => []);
    toast(t("diff.commentsCleared", { count: removed.length }), {
      action: {
        label: t("diff.undoSubmit"),
        onClick: () =>
          updateDocComments((previous) => [
            ...removed,
            ...previous.filter(
              (item) => !removed.some((old) => old.id === item.id),
            ),
          ]),
      },
    });
  }, [docComments, t, updateDocComments]);
  const docReviewLabels = useCallback(
    (count: number) => ({
      header: t("files.reviewHeader", { count }),
      removeTag: t("files.reviewKindRemove"),
      removeDefaultBody: t("files.reviewRemoveDefault"),
      outdatedLabel: t("diff.commentOutdated"),
    }),
    [t],
  );
  const copyDocReview = useCallback(() => {
    if (sortedDocComments.length === 0) return;
    const markdown = buildDocReviewMarkdown(
      sortedDocComments,
      docReviewLabels(sortedDocComments.length),
      currentOutdatedIds,
    );
    void copyTextToClipboard(markdown).then(
      () => toast.success(t("diff.reviewCopied")),
      (error) => toast.error(String(error)),
    );
  }, [sortedDocComments, docReviewLabels, currentOutdatedIds, t]);
  const submitDocReview = useCallback(async () => {
    if (!review || !review.canSubmit || sortedDocComments.length === 0) return;
    const submitted = [...sortedDocComments];
    const content = buildDocReviewContent(
      submitted,
      docReviewLabels(submitted.length),
      currentOutdatedIds,
    );
    setSubmittingReview(true);
    try {
      await review.onSubmit(content);
      updateDocComments(() => []);
      toast.success(t("files.reviewLoaded", { count: submitted.length }), {
        action: {
          label: t("diff.undoSubmit"),
          onClick: () =>
            updateDocComments((previous) => [
              ...submitted,
              ...previous.filter(
                (item) => !submitted.some((old) => old.id === item.id),
              ),
            ]),
        },
      });
    } catch {
      // onSubmit already reports error toast.
    } finally {
      setSubmittingReview(false);
    }
  }, [
    review,
    sortedDocComments,
    docReviewLabels,
    currentOutdatedIds,
    updateDocComments,
    t,
  ]);
  useEntryChanges((change) => {
    setFile((current) => relocateEntry(current, change));
    setDirectory((current) => relocateEntry(current, change));
  });
  useEffect(() => {
    try {
      localStorage.setItem("lever:files:wrap", String(wordWrap));
    } catch {
      /* View preferences are optional in restricted webviews. */
    }
  }, [wordWrap]);
  const selectFile = (next: FileSelection, created = false) => {
    setFile(next);
    if (detail && created) setPreview(false);
    if (compact) {
      if (
        panel.current
          ?.querySelector(".file-sidebar")
          ?.contains(document.activeElement)
      )
        requestAnimationFrame(() => directoryToggle.current?.focus());
      setCompactSidebar(undefined);
    }
    setDirectory(parentDirectory(next));
  };
  useEffect(() => {
    if (initialFile) selectFile(initialFile);
  }, [initialFile]);
  const toggleSidebar = (mode: SidebarMode) => {
    const setSidebar = compact ? setCompactSidebar : setWideSidebar;
    setSidebar(sidebarView === mode ? "closed" : mode);
  };
  const treeToggle = (
    <ToolbarButton
      ref={directoryToggle}
      label={t(
        sidebarView === "path" ? "files.hideDirectory" : "files.showDirectory",
      )}
      active={sidebarView === "path"}
      onClick={() => toggleSidebar("path")}
    >
      <Folders />
    </ToolbarButton>
  );
  const jumpToDocComment = useCallback(
    (id: string) => {
      const comment = docComments.find((item) => item.id === id);
      if (!comment) return;
      setPreview(true);
      if (comment.fileKey !== currentFileKey) {
        if (comment.isHost && onOpenExternalFile) {
          const target = hostFileSelection(comment.path);
          if (target) {
            onOpenExternalFile({ ...target, source: hostFileSource });
          }
        } else {
          const next = resolveCommentFileSelection(
            comment,
            workspaceRoots?.length ? workspaceRoots : scope.roots,
            scope.roots[0],
          );
          if (next) selectFile(next);
        }
      }
      setFocusComment({ id: comment.id, fileKey: comment.fileKey });
    },
    [
      docComments,
      currentFileKey,
      onOpenExternalFile,
      workspaceRoots,
      scope.roots,
      setPreview,
    ],
  );
  const docSummaryItems = useMemo<ReviewSummaryItem[]>(
    () =>
      sortedDocComments.map((comment) => {
        const range = formatDocLineRange(comment.startLine, comment.endLine);
        const meta = comment.section ? `${range} · ${comment.section}` : range;
        return {
          id: comment.id,
          group: comment.path,
          meta,
          badge:
            comment.kind === "remove" ? t("files.reviewKindRemove") : undefined,
          badgeTone: comment.kind === "remove" ? "destructive" : undefined,
          outdated: currentOutdatedIds.has(comment.id),
          body:
            comment.body.trim() ||
            comment.quote ||
            t("files.reviewRemoveDefault"),
        };
      }),
    [sortedDocComments, currentOutdatedIds, t],
  );
  const reviewControls =
    review && !detail && docSummaryItems.length > 0 ? (
      <ReviewSummaryControls
        items={docSummaryItems}
        countLabel={t("files.reviewComments", {
          count: docSummaryItems.length,
        })}
        submitLabel={t("diff.submitReview", { count: docSummaryItems.length })}
        copyLabel={t("diff.copyReview")}
        clearLabel={t("diff.clearComments")}
        outdatedLabel={t("diff.commentOutdated")}
        deleteLabel={t("diff.deleteComment")}
        submitting={submittingReview}
        canSubmit={review.canSubmit}
        onJump={jumpToDocComment}
        onDelete={deleteDocComment}
        onClearAll={clearDocComments}
        onCopy={copyDocReview}
        onSubmit={() => void submitDocReview()}
      />
    ) : null;
  const documentHeader: DocumentHeader | undefined =
    detail && ((document) => detail.header(treeToggle, document));
  const navigation = !host && !detail && (
    <>
      <ToolbarButton
        label={t("files.search")}
        active={sidebarView === "content"}
        onClick={() => toggleSidebar("content")}
      >
        <Search />
      </ToolbarButton>
      {treeToggle}
    </>
  );
  const sidebar = !host && (
    <FileSidebar
      scope={scope}
      mode={sidebarView === "closed" ? "path" : sidebarView}
      hidden={!showSidebar}
      selected={file}
      directory={directory}
      detail={
        detail && { rootLabel: detail.rootLabel, entryPath: initialFile?.path }
      }
      onFile={selectFile}
    />
  );
  return (
    <FileSourceContext.Provider value={source}>
      <TooltipProvider delayDuration={350}>
        <div
          className={cn("files-panel", showSidebar && "has-sidebar")}
          ref={panel}
        >
          {file ? (
            <FilePreview
              key={JSON.stringify([
                source.kind,
                source.id,
                file.root.id,
                file.root.path,
                file.path,
              ])}
              file={file}
              dark={dark}
              active={active && !(detail && compact && showSidebar)}
              navigation={navigation}
              documentHeader={documentHeader}
              wordWrap={wordWrap}
              setWordWrap={setWordWrap}
              preview={preview}
              setPreview={(value) => {
                setPreview(value);
                if (detail && compact) setCompactSidebar("closed");
                setFile((current) =>
                  current?.location
                    ? { ...current, location: undefined }
                    : current,
                );
              }}
              workspaceRoots={workspaceRoots}
              onFile={selectFile}
              onDirectoryDetected={revealDirectory}
              onOpenExternalFile={onOpenExternalFile}
              docReview={
                review && !detail
                  ? {
                      comments: docComments,
                      focusCommentId:
                        focusComment && focusComment.fileKey === currentFileKey
                          ? focusComment.id
                          : undefined,
                      controls: reviewControls,
                      onFocusHandled: handleFocusHandled,
                      onOutdatedChange: handleOutdatedChange,
                      onAddComment: addDocComment,
                      onEditComment: editDocComment,
                      onDeleteComment: deleteDocComment,
                    }
                  : undefined
              }
            />
          ) : (
            <>
              {documentHeader ? (
                documentHeader()
              ) : (
                <FileToolbar
                  root={
                    scope.roots.find(
                      (root) => root.id === scope.primaryRootId,
                    ) ?? scope.roots[0]
                  }
                  onFile={selectFile}
                >
                  {reviewControls}
                  {navigation}
                </FileToolbar>
              )}
              <main className="file-preview">
                <Empty>
                  <EmptyHeader>
                    <EmptyMedia variant="icon">
                      <FileCode />
                    </EmptyMedia>
                    <EmptyTitle>{t("files.browse")}</EmptyTitle>
                    <EmptyDescription>{t("files.select")}</EmptyDescription>
                  </EmptyHeader>
                </Empty>
              </main>
            </>
          )}
          {sidebar}
        </div>
      </TooltipProvider>
    </FileSourceContext.Provider>
  );
}

function FilePreview({
  file,
  dark,
  active,
  navigation,
  documentHeader,
  wordWrap,
  setWordWrap,
  preview,
  setPreview,
  workspaceRoots,
  onFile,
  onDirectoryDetected,
  onOpenExternalFile,
  docReview,
}: {
  file: FileSelection;
  dark: boolean;
  active: boolean;
  navigation: ReactNode;
  documentHeader?: DocumentHeader;
  wordWrap: boolean;
  setWordWrap: (value: boolean) => void;
  preview: boolean;
  setPreview: (value: boolean) => void;
  workspaceRoots?: Root[];
  onFile: (file: FileSelection, created?: boolean) => void;
  onDirectoryDetected?: (directory: DirectorySelection) => void;
  onOpenExternalFile?: (file: ExternalFileSelection) => void;
  docReview?: {
    comments: readonly DocComment[];
    focusCommentId?: string;
    controls: ReactNode;
    onFocusHandled: () => void;
    onOutdatedChange: (ids: ReadonlySet<string>) => void;
    onAddComment: (comment: DocComment) => void;
    onEditComment: (id: string, kind: DocCommentKind, body: string) => void;
    onDeleteComment: (id: string) => void;
  };
}) {
  const { t } = useTranslation();
  const hostRuntime = useHost();
  const queryClient = useQueryClient();
  const source = useFileSource();
  const host = source.kind === "host";
  const native = isDesktopApp();
  const { root, path, location } = file;
  const target = { source, root, path };
  const kind = fileKind(path);
  const editable = isTextKind(kind);
  const writable = editable && !fileReadOnly(source);
  const richText = editable && kind !== "text";
  const [revision, setRevision] = useState(0);
  const [previewHash, setPreviewHash] = useState<{
    key: string;
    hash: string;
  }>();
  const previewKey = `${root.id}:${root.path}:${path}`;
  const activePreviewHash =
    previewHash?.key === previewKey ? previewHash.hash : "";
  const resource = hostRuntime.apiUrl(fileURL(target));
  const rawAssetUrl = !editable ? `${resource}&raw=true&revision=${revision}` : undefined;
  const resolvedAssetUrl = useResolvedApiUrl(rawAssetUrl);
  const content = useQuery({
    ...fileContentQuery(target),
    enabled: editable && path !== ".",
  });
  const isDirectory = path === "." || isDirectoryError(content.error);
  useEffect(() => {
    if (isDirectory) onDirectoryDetected?.({ root, path });
  }, [isDirectory, onDirectoryDetected, root, path]);
  const {
    draft,
    changingFile,
    change,
    save,
    reload: reloadDraft,
  } = useFileDraft(target, content.data);
  const [confirmReload, setConfirmReload] = useState(false);
  const data = draft?.base ?? content.data;
  const unsupported =
    content.error instanceof APIError && content.error.status === 415;
  const text = draft?.content ?? data?.content;
  const showPreview =
    (documentHeader ? editable : richText) && preview && !location;
  const showSource = !showPreview && !!data;
  const [sourceOpened, setSourceOpened] = useState(false);
  useEffect(() => {
    if (showSource) setSourceOpened(true);
  }, [showSource]);
  const conflict = isFileConflict(draft?.error);
  const externalChange = draft?.externalChange;
  const showExternalBanner = conflict || Boolean(externalChange);
  const fileBusy =
    draft?.saving || draft?.reloading || content.isFetching || changingFile;
  const canSave =
    !isDirectory &&
    writable &&
    !!draft &&
    !draft.saving &&
    !draft.reloading &&
    !conflict &&
    !externalChange &&
    !data?.truncated &&
    !changingFile;
  const removeRecheckTimer = useRef<ReturnType<typeof setTimeout> | undefined>(
    undefined,
  );
  useEffect(
    () => () => {
      if (removeRecheckTimer.current !== undefined) {
        clearTimeout(removeRecheckTimer.current);
        removeRecheckTimer.current = undefined;
      }
    },
    [],
  );
  useWorkspaceWatch({
    agentId: source.kind === "agent" ? source.id : undefined,
    sessionId: source.kind === "agent" ? source.sessionId : undefined,
    workingCopyId: source.kind === "agent" ? source.workingCopyId : undefined,
    enabled: active && source.kind === "agent" && !isDirectory && path !== ".",
    onEvent: (ev) => {
      const cls = classifyWorkspaceChangeEvent(ev, { rootId: root.id, path });
      if (cls.openFileAction === "none") return;
      if (cls.openFileAction === "removed") {
        const state = markFileExternallyChanged(
          hostRuntime.id,
          target,
          "removed",
        );
        if (state === "clean") {
          if (removeRecheckTimer.current !== undefined) {
            clearTimeout(removeRecheckTimer.current);
          }
          removeRecheckTimer.current = setTimeout(() => {
            removeRecheckTimer.current = undefined;
            if (editable) {
              void queryClient.invalidateQueries({
                queryKey: fileCacheKeyPrefix(target),
              });
            } else {
              setRevision((value) => value + 1);
            }
          }, REMOVED_FILE_RECHECK_MS);
        }
        return;
      }
      if (removeRecheckTimer.current !== undefined) {
        clearTimeout(removeRecheckTimer.current);
        removeRecheckTimer.current = undefined;
      }
      const state = markFileExternallyChanged(
        hostRuntime.id,
        target,
        "modified",
      );
      if (state === "clean") {
        if (editable) {
          void queryClient.invalidateQueries({
            queryKey: fileCacheKeyPrefix(target),
          });
        } else {
          setRevision((value) => value + 1);
        }
      }
    },
    onFocusRevalidate: (degraded) => {
      if (!degraded || draft || isRecentSelfSave(target, hostRuntime.id)) {
        return;
      }
      if (editable) {
        void queryClient.invalidateQueries({
          queryKey: fileCacheKeyPrefix(target),
        });
      } else {
        setRevision((value) => value + 1);
      }
    },
  });
  useShortcutListener(
    (shortcut) => {
      if (shortcut !== fileSaveShortcut) return;
      if (canSave) save();
      return true;
    },
    active && writable && !unsupported && !isDirectory,
  );
  const reload = async () => {
    setConfirmReload(false);
    if (isDirectory) {
      await queryClient.invalidateQueries({
        queryKey: ["files", fileSourceKey(source), root.id, root.path],
      });
      if (path !== ".") void content.refetch();
      return;
    }
    if (kind === "html") setRevision((value) => value + 1);
    if (!editable) {
      setRevision((value) => value + 1);
    } else if (!draft) {
      void content.refetch();
    } else {
      try {
        await reloadDraft();
      } catch (error) {
        toast.error(t("files.reloadFailed"), {
          description: fileSaveError(error),
        });
      }
    }
  };
  const downloadDraft = () => {
    if (!draft) return;
    const url = URL.createObjectURL(
      new Blob([draft.content], { type: "text/plain;charset=utf-8" }),
    );
    const link = document.createElement("a");
    link.href = url;
    link.download = `${path.split("/").at(-1)}.draft`;
    link.click();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
  };
  const copy = async (value: string) => {
    try {
      await copyTextToClipboard(value);
      toast.success(t("chat.copied"));
    } catch {
      toast.error(t("chat.copyFailed"));
    }
  };
  const fullPath = (host ? data?.path : undefined) || absoluteFilePath(file);
  const activeFileKey = docFileKey(source, file);
  const activeDisplayPath = docDisplayPath(source, file);
  const fileComments = useMemo(
    () =>
      docReview
        ? docReview.comments.filter((item) => item.fileKey === activeFileKey)
        : [],
    [docReview, activeFileKey],
  );
  const fileOutdatedIds = useMemo(() => {
    const ids = new Set<string>();
    if (!docReview || kind !== "markdown" || text === undefined) return ids;
    for (const comment of fileComments) {
      if (isDocCommentOutdated(comment, text)) ids.add(comment.id);
    }
    return ids;
  }, [docReview, kind, text, fileComments]);
  const onOutdatedChange = docReview?.onOutdatedChange;
  useEffect(() => {
    onOutdatedChange?.(fileOutdatedIds);
  }, [onOutdatedChange, fileOutdatedIds]);
  const frontmatterMatch =
    kind === "markdown" && isSkillEntry(source, path)
      ? /^\uFEFF?---[ \t]*\r?\n(?:[^\n]*\n)*?(?:---|\.\.\.)[ \t]*(?:\r?\n|$)/.exec(
          text ?? "",
        )
      : null;
  const markdownText = frontmatterMatch
    ? (text ?? "").slice(frontmatterMatch[0].length)
    : (text ?? "");
  const markdownLineOffset = frontmatterMatch
    ? frontmatterMatch[0].split(/\r?\n/).length - 1
    : 0;
  const canOpenNative = native && !hostRuntime.isRemote && !fullPath.startsWith("~");
  const readOnly = isDirectory
    ? fileReadOnly(source)
    : !writable || !!data?.truncated;
  const status = (readOnly || draft) && (
    <span className="file-save-status" role="status" data-dirty={!!draft}>
      {readOnly
        ? t("files.readOnly")
        : draft?.reloading
          ? t("common.loading")
          : draft?.saving
            ? t("files.saving")
            : t("files.unsaved")}
    </span>
  );
  const htmlPopoutSrc =
    !isDirectory && kind === "html"
      ? `${resource}&preview=html${activePreviewHash}`
      : undefined;
  const canPopOutHtml = Boolean(htmlPopoutSrc && canOpenPopoutForSrc(htmlPopoutSrc));
  const canPopOutVideo = Boolean(
    !isDirectory && kind === "video" && rawAssetUrl && canOpenPopoutForSrc(rawAssetUrl),
  );
  const popOutFile = () => {
    if (canPopOutHtml && htmlPopoutSrc) {
      void openHtmlPopout({
        items: [
          {
            src: htmlPopoutSrc,
            title: htmlPreviewTitle(path) || path,
            ...(!hostRuntime.isRemote && !fullPath.startsWith("~")
              ? { filePath: fullPath }
              : {}),
          },
        ],
        index: 0,
      }).catch((error) => {
        toast.error(error instanceof Error ? error.message : String(error));
      });
      return;
    }
    if (canPopOutVideo && rawAssetUrl) {
      void openMediaPopout({
        items: [
          {
            src: rawAssetUrl,
            name: path.split("/").at(-1) || path,
            kind: "video",
            downloadUrl: `${resource}&download=true`,
          },
        ],
        index: 0,
      }).catch((error) => {
        toast.error(error instanceof Error ? error.message : String(error));
      });
    }
  };
  function renderHeader() {
    if (documentHeader)
      return documentHeader({
        path,
        preview: showPreview || !editable || unsupported || isDirectory,
        sourceAvailable: editable && !!data && !unsupported && !isDirectory,
        readOnly,
        status,
        setPreview,
        canSave,
        save,
      });
    return (
      <FileToolbar
        root={root}
        path={path === "." ? undefined : path}
        displayPath={host ? fullPath : undefined}
        onFile={onFile}
      >
        {status}
        {docReview?.controls}
        {(canPopOutHtml || canPopOutVideo) && (
          <ToolbarButton
            label={t("popout.openInNewWindow")}
            disabled={canPopOutHtml && !data}
            onClick={popOutFile}
          >
            <AppWindow />
          </ToolbarButton>
        )}
        {richText && !isDirectory && (
          <ToolbarButton
            label={t(showPreview ? "files.showSource" : "files.preview")}
            active={showPreview}
            disabled={!data}
            onClick={() => setPreview(!showPreview)}
          >
            <Eye />
          </ToolbarButton>
        )}
        {editable && !unsupported && !isDirectory && (
          <ToolbarButton
            label={t(wordWrap ? "files.disableWrap" : "files.enableWrap")}
            active={wordWrap}
            disabled={showPreview}
            onClick={() => setWordWrap(!wordWrap)}
          >
            <WrapText />
          </ToolbarButton>
        )}
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <ToolbarButton label={t("files.more")}>
              <MoreHorizontal />
            </ToolbarButton>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end" className="min-w-56">
            <DropdownMenuGroup>
              <DropdownMenuItem onSelect={() => void copy(fullPath)}>
                <Copy />
                {t("files.copyPath")}
              </DropdownMenuItem>
              {!host && path !== "." && (
                <DropdownMenuItem onSelect={() => void copy(path)}>
                  <Copy />
                  {t("files.copyRelativePath")}
                </DropdownMenuItem>
              )}
              {editable && !unsupported && !isDirectory && (
                <DropdownMenuItem
                  disabled={text === undefined}
                  onSelect={() => void copy(text ?? "")}
                >
                  <Copy />
                  {t("files.copyContents")}
                </DropdownMenuItem>
              )}
              {(host || isDirectory) && canOpenNative && (
                <>
                  <DropdownMenuItem
                    onSelect={() => void Dialogs.showItemInFolder(fullPath)}
                  >
                    <FolderOpen />
                    {t(
                      desktopRuntime().platform === "darwin"
                        ? "files.revealInFinder"
                        : "files.revealInFileManager",
                    )}
                  </DropdownMenuItem>
                  <DropdownMenuItem
                    onSelect={() => void Dialogs.openPath(fullPath)}
                  >
                    <ExternalLink />
                    {t("files.openDefault")}
                  </DropdownMenuItem>
                </>
              )}
              {(canPopOutHtml || canPopOutVideo) && (
                <DropdownMenuItem onSelect={popOutFile}>
                  <AppWindow />
                  {t("popout.openInNewWindow")}
                </DropdownMenuItem>
              )}
              {!isDirectory && !native && kind === "html" && !hasNodeBlobFetcher() && (
                <DropdownMenuItem asChild>
                  <a
                    href={`${resource}&preview=html${activePreviewHash}`}
                    target="_blank"
                    rel="noopener noreferrer"
                  >
                    <ExternalLink />
                    {t("chat.htmlPreviewOpenTab")}
                  </a>
                </DropdownMenuItem>
              )}
              {!isDirectory && (
                <DropdownMenuItem asChild>
                  <a
                    href={`${resource}&download=true`}
                    download={path.split("/").at(-1)}
                    onClick={(event) => {
                      if (!hasNodeBlobFetcher()) return;
                      event.preventDefault();
                      void downloadApiFile(
                        `${resource}&download=true`,
                        path.split("/").at(-1) || "download",
                      );
                    }}
                  >
                    <Download />
                    {t("files.download")}
                  </a>
                </DropdownMenuItem>
              )}
            </DropdownMenuGroup>
            <DropdownMenuSeparator />
            <DropdownMenuGroup>
              {writable && !unsupported && !isDirectory && (
                <DropdownMenuItem
                  disabled={!canSave}
                  aria-keyshortcuts={ariaShortcut(fileSaveShortcut)}
                  onSelect={save}
                >
                  <Save />
                  {t("files.save")}
                </DropdownMenuItem>
              )}
              <DropdownMenuItem
                disabled={fileBusy}
                onSelect={() =>
                  draft ? setConfirmReload(true) : void reload()
                }
              >
                <RefreshCw />
                {t(isDirectory ? "files.refreshTree" : "files.refresh")}
              </DropdownMenuItem>
            </DropdownMenuGroup>
          </DropdownMenuContent>
        </DropdownMenu>
        {navigation}
      </FileToolbar>
    );
  }
  return (
    <>
      {renderHeader()}
      <main className="file-preview">
        <PreviewDownload.Provider value={`${resource}&download=true`}>
          {showExternalBanner ? (
            <div role="alert" className="error-notice flex-wrap">
              <AlertCircle size={16} />
              <span className="min-w-0 basis-44">
                {externalChange === "removed"
                  ? t("files.externalDeleted")
                  : externalChange === "modified"
                    ? t("files.externalChanged")
                    : t("files.conflict")}
              </span>
              <div className="ml-auto flex flex-wrap gap-2">
                <Button variant="outline" size="sm" onClick={downloadDraft}>
                  {t("files.downloadDraft")}
                </Button>
                <Button
                  variant="outline"
                  size="sm"
                  disabled={fileBusy}
                  onClick={() => setConfirmReload(true)}
                >
                  {t("files.reloadDisk")}
                </Button>
              </div>
            </div>
          ) : (
            !!draft?.error && (
              <ErrorNotice error={fileSaveError(draft.error)} retry={save} />
            )
          )}
          {content.error &&
            !isDirectory &&
            (unsupported ? (
              <PreviewUnavailable />
            ) : (
              <ErrorNotice
                error={content.error}
                retry={() => void content.refetch()}
              />
            ))}
          {isDirectory ? (
            <DirectoryPreview root={root} path={path} onFile={onFile} />
          ) : !editable ? (
            resolvedAssetUrl ? (
              <Suspense fallback={<Loading />}>
                <AssetPreview
                  key={revision}
                  kind={kind}
                  src={resolvedAssetUrl}
                  popoutSrc={rawAssetUrl}
                  name={path}
                />
              </Suspense>
            ) : (
              <Loading />
            )
          ) : !data ? (
            content.isPending && <Loading />
          ) : (
            <>
              {data.truncated && (
                <div className="file-warning">{t("files.truncated")}</div>
              )}
              {showPreview && kind === "text" && (
                <pre
                  className="file-text-preview"
                  aria-label={t("files.preview")}
                >
                  <code>{text}</code>
                </pre>
              )}
              {showPreview && kind === "markdown" && (
                <article
                  className="file-markdown"
                  aria-label={t("files.preview")}
                >
                  {docReview ? (
                    <MarkdownReviewLayer
                      fileKey={activeFileKey}
                      path={activeDisplayPath}
                      rootId={host ? undefined : root.id}
                      rootPath={host ? undefined : root.path}
                      isHost={host}
                      sourceText={text ?? ""}
                      comments={fileComments}
                      outdatedIds={fileOutdatedIds}
                      focusCommentId={docReview.focusCommentId}
                      onFocusHandled={docReview.onFocusHandled}
                      onAddComment={docReview.onAddComment}
                      onEditComment={docReview.onEditComment}
                      onDeleteComment={docReview.onDeleteComment}
                    >
                      <MarkdownPreview
                        file={file}
                        text={markdownText}
                        lineOffset={markdownLineOffset}
                        workspaceRoots={workspaceRoots}
                        onFile={onFile}
                        onOpenExternalFile={onOpenExternalFile}
                      />
                    </MarkdownReviewLayer>
                  ) : (
                    <MarkdownPreview
                      file={file}
                      text={markdownText}
                      lineOffset={markdownLineOffset}
                      workspaceRoots={workspaceRoots}
                      onFile={onFile}
                      onOpenExternalFile={onOpenExternalFile}
                    />
                  )}
                </article>
              )}
              {showPreview && kind === "html" && !draft && !data.truncated ? (
                <HtmlFrame
                  className="file-document-frame"
                  title={path}
                  src={`${resource}&preview=html&revision=${revision}&version=${data.version ?? ""}${activePreviewHash}`}
                  navigationBasePath={
                    host ? absoluteFilePath({ root, path }) : undefined
                  }
                  onNavigate={(next) => {
                    if (host) {
                      const currentAbs = workspaceFilePath(
                        absoluteFilePath({ root, path }),
                      );
                      const nextAbs = workspaceFilePath(next.path);
                      if (nextAbs && nextAbs === currentAbs) {
                        if (next.hash !== activePreviewHash) {
                          setPreviewHash({ key: previewKey, hash: next.hash });
                        } else {
                          setRevision((value) => value + 1);
                        }
                        return;
                      }
                      const nextFile =
                        resolveWorkspaceFile(next.path, undefined, [root]) ??
                        hostFileSelection(next.path);
                      if (!nextFile || nextFile.path === ".") return;
                      setPreviewHash(
                        next.hash
                          ? {
                              key: `${nextFile.root.id}:${nextFile.root.path}:${nextFile.path}`,
                              hash: next.hash,
                            }
                          : undefined,
                      );
                      onFile(nextFile);
                      return;
                    }
                    if (next.path === path) {
                      if (next.hash !== activePreviewHash) {
                        setPreviewHash({ key: previewKey, hash: next.hash });
                      } else {
                        setRevision((value) => value + 1);
                      }
                      return;
                    }
                    setPreviewHash(
                      next.hash
                        ? {
                            key: `${root.id}:${root.path}:${next.path}`,
                            hash: next.hash,
                          }
                        : undefined,
                    );
                    onFile({ root, path: next.path });
                  }}
                />
              ) : (
                showPreview &&
                (kind === "html" || kind === "mermaid" || kind === "table") && (
                  <Suspense fallback={<Loading />}>
                    <RichTextPreview
                      kind={kind}
                      text={text ?? ""}
                      name={path}
                    />
                  </Suspense>
                )
              )}
              {(!showPreview || sourceOpened) && (
                <div className="editor-host" hidden={showPreview}>
                  <Suspense fallback={<Loading />}>
                    <FileEditor
                      path={path}
                      content={text ?? ""}
                      dark={dark}
                      readOnly={
                        !writable ||
                        data.truncated ||
                        content.isFetching ||
                        !!draft?.reloading ||
                        changingFile
                      }
                      wordWrap={wordWrap}
                      selection={location}
                      onChange={change}
                      active={active && !showPreview}
                    />
                  </Suspense>
                </div>
              )}
            </>
          )}
        </PreviewDownload.Provider>
      </main>
      <Dialog open={confirmReload} onOpenChange={setConfirmReload}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{t("files.reloadTitle")}</DialogTitle>
            <DialogDescription>
              {t("files.reloadDescription")}
            </DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <DialogClose asChild>
              <Button variant="outline">{t("files.keepEditing")}</Button>
            </DialogClose>
            <Button variant="destructive" disabled={fileBusy} onClick={reload}>
              {t("files.discardReload")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  );
}

function DirectoryPreview({
  root,
  path,
  onFile,
}: {
  root: Root;
  path: string;
  onFile: (file: FileSelection, created?: boolean) => void;
}) {
  const [expanded, setExpanded] = useState<Set<string>>(() => new Set());
  return (
    <div className="file-directory-preview">
      <FileTree
        root={root}
        path={path}
        expanded={expanded}
        onExpandedChange={(key, open) =>
          setExpanded((old) => {
            const next = new Set(old);
            if (open) next.add(key);
            else next.delete(key);
            return next;
          })
        }
        onFile={onFile}
      />
    </div>
  );
}
