import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ComponentPropsWithoutRef,
  type ReactNode,
} from "react";
import { createPortal } from "react-dom";
import { Pencil, Plus, Trash2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { ReviewCommentForm } from "@/components/workbench/ReviewControls";
import { clampToolbarX } from "@/features/chat/selectionQuote";
import { cn } from "@/lib/utils";
import {
  clipDocQuote,
  extractBlockExcerpt,
  findNearestHeading,
  formatDocLineRange,
  type DocComment,
  type DocCommentKind,
  type DocDraftAnchor,
  type DocQuoteScope,
} from "./docReview";

export type DocReviewRuntime = {
  comments: readonly DocComment[];
  outdatedIds: ReadonlySet<string>;
  draft?: DocDraftAnchor;
  editingId?: string;
  onStartBlockDraft: (
    startLine: number,
    endLine: number,
    quote?: string,
    initialKind?: DocCommentKind,
    quoteScope?: DocQuoteScope,
  ) => void;
  onQuickRemove: (
    startLine: number,
    endLine: number,
    quote: string,
    quoteScope?: DocQuoteScope,
  ) => void;
  onSaveDraft: (
    anchor: DocDraftAnchor,
    kind: DocCommentKind,
    body: string,
  ) => void;
  onCancelDraft: () => void;
  onStartEdit: (id: string) => void;
  onCancelEdit: () => void;
  onSaveEdit: (id: string, kind: DocCommentKind, body: string) => void;
  onDelete: (id: string) => void;
};

const DocReviewContext = createContext<DocReviewRuntime | null>(null);
const InsideDocBlockContext = createContext(false);

export function useDocReviewContext() {
  return useContext(DocReviewContext);
}

const EXCLUDED_SELECTION = [
  "input",
  "textarea",
  "button",
  '[contenteditable="true"]',
  ".doc-annotation-slot",
  ".doc-selection-toolbar",
  '[data-slot="code-block-header"]',
  '[data-slot="code-block-actions"]',
].join(", ");

function elementOf(node: Node | null): Element | null {
  if (!node) return null;
  return node.nodeType === Node.ELEMENT_NODE
    ? (node as Element)
    : node.parentElement;
}

function readBlockRange(el: HTMLElement): { start: number; end: number } | null {
  const start = Number(el.dataset.sourceStart);
  const end = Number(el.dataset.sourceEnd || el.dataset.sourceStart);
  if (!Number.isFinite(start) || start <= 0) return null;
  return { start, end: Number.isFinite(end) && end >= start ? end : start };
}

function readBlockContentText(container: HTMLElement): string {
  const walker = document.createTreeWalker(container, NodeFilter.SHOW_TEXT, {
    acceptNode(node) {
      const parent = node.parentElement;
      if (parent?.closest(".doc-annotation-slot, .doc-review-gutter-btn")) {
        return NodeFilter.FILTER_REJECT;
      }
      return NodeFilter.FILTER_ACCEPT;
    },
  });
  let combined = "";
  let current = walker.nextNode() as Text | null;
  while (current) {
    combined += current.nodeValue ?? "";
    current = walker.nextNode() as Text | null;
  }
  return combined.replace(/\s+/g, " ").trim();
}

function findQuoteRangeInElement(
  container: HTMLElement,
  rawQuote: string,
): Range | null {
  const quote = rawQuote.replace(/…$/, "").trim();
  if (quote.length < 2) return null;
  const walker = document.createTreeWalker(container, NodeFilter.SHOW_TEXT, {
    acceptNode(node) {
      const parent = node.parentElement;
      if (parent?.closest(".doc-annotation-slot, .doc-review-gutter-btn")) {
        return NodeFilter.FILTER_REJECT;
      }
      return NodeFilter.FILTER_ACCEPT;
    },
  });
  const nodes: { node: Text; start: number; end: number }[] = [];
  let combined = "";
  let current = walker.nextNode() as Text | null;
  while (current) {
    const val = current.nodeValue ?? "";
    if (val.length > 0) {
      nodes.push({ node: current, start: combined.length, end: combined.length + val.length });
      combined += val;
    }
    current = walker.nextNode() as Text | null;
  }
  if (!combined) return null;

  let matchStart = combined.indexOf(quote);
  let matchLen = quote.length;
  // Skip inline highlight when the quote covers virtually the entire block
  // (the block itself already carries the left rail and subtle tint).
  if (
    combined.trim().length > 0 &&
    quote.length >= combined.trim().length * 0.92
  ) {
    return null;
  }
  if (matchStart < 0) {
    // Fallback: whitespace-collapsed search (single line vs wrapped lines).
    const compactQuote = quote.replace(/\s+/g, " ");
    const indexMap: number[] = [];
    let compactCombined = "";
    let prevSpace = false;
    for (let i = 0; i < combined.length; i++) {
      const ch = combined[i];
      if (/\s/.test(ch)) {
        if (!prevSpace) {
          compactCombined += " ";
          indexMap.push(i);
          prevSpace = true;
        }
      } else {
        compactCombined += ch;
        indexMap.push(i);
        prevSpace = false;
      }
    }
    const idx = compactCombined.indexOf(compactQuote);
    if (idx < 0) return null;
    matchStart = indexMap[idx];
    const lastMapped = indexMap[idx + compactQuote.length - 1];
    matchLen = lastMapped - matchStart + 1;
  }

  const matchEnd = matchStart + matchLen;
  let startNode: Text | null = null;
  let startOffset = 0;
  let endNode: Text | null = null;
  let endOffset = 0;
  for (const item of nodes) {
    if (!startNode && matchStart >= item.start && matchStart < item.end) {
      startNode = item.node;
      startOffset = matchStart - item.start;
    }
    if (matchEnd > item.start && matchEnd <= item.end) {
      endNode = item.node;
      endOffset = matchEnd - item.start;
      break;
    }
  }
  if (!startNode || !endNode) return null;
  try {
    const range = document.createRange();
    range.setStart(startNode, startOffset);
    range.setEnd(endNode, endOffset);
    return range;
  } catch {
    return null;
  }
}

function DocCommentFormWithKind({
  anchorLabel,
  quote,
  initialKind = "comment",
  initialBody = "",
  submitLabel,
  onSubmit,
  onCancel,
}: {
  anchorLabel: string;
  quote?: string;
  initialKind?: DocCommentKind;
  initialBody?: string;
  submitLabel: string;
  onSubmit: (kind: DocCommentKind, body: string) => void;
  onCancel: () => void;
}) {
  const { t } = useTranslation();
  const [kind, setKind] = useState<DocCommentKind>(initialKind);
  return (
    <ReviewCommentForm
      anchorLabel={anchorLabel}
      quote={quote}
      initialBody={initialBody}
      placeholder={t(
        kind === "remove"
          ? "files.reviewRemovePlaceholder"
          : "files.reviewCommentPlaceholder",
      )}
      submitLabel={submitLabel}
      allowEmpty={kind === "remove"}
      headerExtra={
        <ToggleGroup
          type="single"
          variant="segmented"
          size="sm"
          required
          value={kind}
          onValueChange={(value) => {
            if (value === "comment" || value === "remove") setKind(value);
          }}
          aria-label={t("files.reviewKindLabel")}
        >
          <ToggleGroupItem value="comment">
            {t("files.reviewKindComment")}
          </ToggleGroupItem>
          <ToggleGroupItem value="remove">
            {t("files.reviewKindRemove")}
          </ToggleGroupItem>
        </ToggleGroup>
      }
      onSubmit={(body) => onSubmit(kind, body)}
      onCancel={onCancel}
    />
  );
}

function DocBlockAnnotations({
  comments,
  draft,
  runtime,
}: {
  comments: readonly DocComment[];
  draft?: DocDraftAnchor;
  runtime: DocReviewRuntime;
}) {
  const { t } = useTranslation();
  if (comments.length === 0 && !draft) return null;

  const stop = (event: React.SyntheticEvent) => {
    event.stopPropagation();
  };

  return (
    <div
      className="doc-annotation-slot"
      onPointerDown={stop}
      onMouseDown={stop}
      onClick={stop}
      onKeyDown={stop}
    >
      {comments.map((comment) => {
        const rangeLabel = formatDocLineRange(comment.startLine, comment.endLine);
        const outdated = runtime.outdatedIds.has(comment.id);
        const visibleQuote =
          comment.quoteScope === "selection" ? comment.quote : undefined;
        if (runtime.editingId === comment.id) {
          return (
            <DocCommentFormWithKind
              key={comment.id}
              anchorLabel={rangeLabel}
              quote={visibleQuote}
              initialKind={comment.kind}
              initialBody={comment.body}
              submitLabel={t("common.save")}
              onSubmit={(kind, body) => runtime.onSaveEdit(comment.id, kind, body)}
              onCancel={runtime.onCancelEdit}
            />
          );
        }
        return (
          <div
            key={comment.id}
            className="diff-annotation-card doc-annotation-card"
            data-comment-id={comment.id}
            data-kind={comment.kind}
          >
            <div className="diff-annotation-meta">
              <span className="diff-annotation-range flex items-center gap-1.5">
                <span>{rangeLabel}</span>
                {comment.kind === "remove" && (
                  <span className="doc-review-badge-remove">
                    {t("files.reviewKindRemove")}
                  </span>
                )}
                {outdated && (
                  <span className="diff-review-outdated">
                    {t("diff.commentOutdated")}
                  </span>
                )}
              </span>
              <div className="diff-annotation-tools">
                <Button
                  type="button"
                  variant="ghost"
                  size="icon-xs"
                  aria-label={t("diff.editComment")}
                  title={t("diff.editComment")}
                  onClick={() => runtime.onStartEdit(comment.id)}
                >
                  <Pencil />
                </Button>
                <Button
                  type="button"
                  variant="ghost"
                  size="icon-xs"
                  aria-label={t("diff.deleteComment")}
                  title={t("diff.deleteComment")}
                  onClick={() => runtime.onDelete(comment.id)}
                >
                  <Trash2 />
                </Button>
              </div>
            </div>
            {visibleQuote && (
              <div className="doc-annotation-quote" title={visibleQuote}>
                {visibleQuote}
              </div>
            )}
            <p className="diff-annotation-body">
              {comment.body ||
                (comment.kind === "remove" ? t("files.reviewRemoveDefault") : "")}
            </p>
          </div>
        );
      })}
      {draft && (
        <DocCommentFormWithKind
          key={`draft:${draft.fileKey}:${draft.startLine}:${draft.endLine}:${draft.quote}`}
          anchorLabel={formatDocLineRange(draft.startLine, draft.endLine)}
          quote={draft.quoteScope === "selection" ? draft.quote : undefined}
          initialKind={draft.initialKind}
          submitLabel={t("diff.saveComment")}
          onSubmit={(kind, body) => runtime.onSaveDraft(draft, kind, body)}
          onCancel={runtime.onCancelDraft}
        />
      )}
    </div>
  );
}

export function DocReviewBlock({
  as = "div",
  startLine,
  endLine,
  className,
  children,
  ...rest
}: {
  as?: "div" | "li";
  startLine?: number;
  endLine?: number;
  children: ReactNode;
} & ComponentPropsWithoutRef<"div">) {
  const { t } = useTranslation();
  const runtime = useDocReviewContext();
  const insideBlock = useContext(InsideDocBlockContext);

  if (!runtime || insideBlock || !startLine || startLine <= 0) {
    if (as === "li") {
      return (
        <li
          className={className}
          {...(rest as ComponentPropsWithoutRef<"li">)}
        >
          {children}
        </li>
      );
    }
    return <>{children}</>;
  }

  const end = endLine && endLine >= startLine ? endLine : startLine;
  const blockComments = runtime.comments.filter(
    (comment) =>
      !runtime.outdatedIds.has(comment.id) &&
      comment.endLine >= startLine &&
      comment.endLine <= end,
  );
  const blockDraft =
    runtime.draft &&
    runtime.draft.endLine >= startLine &&
    runtime.draft.endLine <= end
      ? runtime.draft
      : undefined;
  const hasRemove = blockComments.some((c) => c.kind === "remove");
  const hasComment = blockComments.length > 0 || Boolean(blockDraft);

  const gutterButton = (
    <button
      type="button"
      className="doc-review-gutter-btn"
      aria-label={t("files.addComment")}
      title={t("files.addComment")}
      onClick={(event) => {
        event.stopPropagation();
        runtime.onStartBlockDraft(startLine, end);
      }}
    >
      <Plus size={14} aria-hidden="true" />
    </button>
  );

  const content = (
    <InsideDocBlockContext.Provider value={true}>
      {children}
      {gutterButton}
      <DocBlockAnnotations
        comments={blockComments}
        draft={blockDraft}
        runtime={runtime}
      />
    </InsideDocBlockContext.Provider>
  );

  const sharedClass = cn(
    className,
    "doc-review-block",
    hasComment && "is-annotated",
    hasRemove && "has-remove",
    blockDraft && "is-composing",
  );

  if (as === "li") {
    return (
      <li
        {...(rest as ComponentPropsWithoutRef<"li">)}
        className={sharedClass}
        data-source-start={startLine}
        data-source-end={end}
      >
        {content}
      </li>
    );
  }

  return (
    <div
      {...rest}
      className={sharedClass}
      data-source-start={startLine}
      data-source-end={end}
    >
      {content}
    </div>
  );
}

type SelectionPopup = {
  x: number;
  y: number;
  startLine: number;
  endLine: number;
  quote: string;
  quoteScope: DocQuoteScope;
};

export function MarkdownReviewLayer({
  fileKey,
  path,
  rootId,
  rootPath,
  isHost,
  sourceText,
  comments,
  outdatedIds,
  focusCommentId,
  onFocusHandled,
  onAddComment,
  onEditComment,
  onDeleteComment,
  children,
}: {
  fileKey: string;
  path: string;
  rootId?: string;
  rootPath?: string;
  isHost?: boolean;
  sourceText: string;
  comments: readonly DocComment[];
  outdatedIds: ReadonlySet<string>;
  focusCommentId?: string;
  onFocusHandled?: () => void;
  onAddComment: (comment: DocComment) => void;
  onEditComment: (id: string, kind: DocCommentKind, body: string) => void;
  onDeleteComment: (id: string) => void;
  children: ReactNode;
}) {
  const { t } = useTranslation();
  const containerRef = useRef<HTMLDivElement>(null);
  const [draft, setDraft] = useState<DocDraftAnchor>();
  const [editingId, setEditingId] = useState<string>();
  const [popup, setPopup] = useState<SelectionPopup | null>(null);

  useEffect(() => {
    setDraft(undefined);
    setEditingId(undefined);
    setPopup(null);
  }, [fileKey]);

  const startBlockDraft = useCallback(
    (
      startLine: number,
      endLine: number,
      explicitQuote?: string,
      initialKind: DocCommentKind = "comment",
      quoteScope: DocQuoteScope = explicitQuote !== undefined
        ? "selection"
        : "block",
    ) => {
      const quote =
        explicitQuote !== undefined
          ? clipDocQuote(explicitQuote)
          : extractBlockExcerpt(sourceText, startLine, endLine);
      setEditingId(undefined);
      setPopup(null);
      setDraft({
        fileKey,
        path,
        rootId,
        rootPath,
        isHost,
        startLine,
        endLine,
        section: findNearestHeading(sourceText, startLine),
        quote,
        quoteScope,
        initialKind,
      });
    },
    [fileKey, path, rootId, rootPath, isHost, sourceText],
  );

  const quickRemove = useCallback(
    (
      startLine: number,
      endLine: number,
      quote: string,
      quoteScope: DocQuoteScope = "selection",
    ) => {
      setPopup(null);
      setDraft(undefined);
      onAddComment({
        id: crypto.randomUUID(),
        fileKey,
        path,
        rootId,
        rootPath,
        isHost,
        startLine,
        endLine,
        section: findNearestHeading(sourceText, startLine),
        quote: clipDocQuote(quote),
        quoteScope,
        kind: "remove",
        body: "",
        createdAt: Date.now(),
      });
    },
    [fileKey, path, rootId, rootPath, isHost, sourceText, onAddComment],
  );

  const saveDraft = useCallback(
    (anchor: DocDraftAnchor, kind: DocCommentKind, body: string) => {
      onAddComment({
        id: crypto.randomUUID(),
        fileKey: anchor.fileKey,
        path: anchor.path,
        rootId: anchor.rootId,
        rootPath: anchor.rootPath,
        isHost: anchor.isHost,
        startLine: anchor.startLine,
        endLine: anchor.endLine,
        section: anchor.section,
        quote: anchor.quote,
        quoteScope: anchor.quoteScope,
        kind,
        body,
        createdAt: Date.now(),
      });
      setDraft(undefined);
    },
    [onAddComment],
  );

  const saveEdit = useCallback(
    (id: string, kind: DocCommentKind, body: string) => {
      onEditComment(id, kind, body);
      setEditingId(undefined);
    },
    [onEditComment],
  );

  const deleteComment = useCallback(
    (id: string) => {
      onDeleteComment(id);
      setEditingId((current) => (current === id ? undefined : current));
    },
    [onDeleteComment],
  );

  // Scroll into view when jumping from the toolbar ReviewControls popover.
  useEffect(() => {
    if (!focusCommentId) return;
    const root = containerRef.current;
    if (!root) return;
    const card = root.querySelector<HTMLElement>(
      `[data-comment-id="${CSS.escape(focusCommentId)}"]`,
    );
    const comment = comments.find((c) => c.id === focusCommentId);
    const target =
      card ??
      (comment
        ? root.querySelector<HTMLElement>(
            `[data-source-start="${comment.startLine}"]`,
          )
        : null);
    if (target) {
      target.scrollIntoView({ behavior: "smooth", block: "center" });
      target.classList.add("doc-review-flash");
      const timer = window.setTimeout(
        () => target.classList.remove("doc-review-flash"),
        900,
      );
      onFocusHandled?.();
      return () => window.clearTimeout(timer);
    }
    onFocusHandled?.();
  }, [focusCommentId, comments, onFocusHandled]);

  // Selection floating toolbar inside the markdown container.
  useEffect(() => {
    const updateSelection = () => {
      const root = containerRef.current;
      if (!root) return;
      const sel = window.getSelection();
      if (!sel || sel.isCollapsed || sel.rangeCount === 0) {
        setPopup(null);
        return;
      }
      const range = sel.getRangeAt(0);
      const selectedText = range.toString().trim();
      if (!selectedText) {
        setPopup(null);
        return;
      }
      const startEl = elementOf(range.startContainer);
      const endEl = elementOf(range.endContainer);
      if (
        !startEl ||
        !endEl ||
        !root.contains(startEl) ||
        !root.contains(endEl)
      ) {
        setPopup(null);
        return;
      }
      if (
        startEl.closest(EXCLUDED_SELECTION) ||
        endEl.closest(EXCLUDED_SELECTION)
      ) {
        setPopup(null);
        return;
      }
      const startBlock = startEl.closest<HTMLElement>("[data-source-start]");
      const endBlock = endEl.closest<HTMLElement>("[data-source-start]");
      if (!startBlock || !endBlock) {
        setPopup(null);
        return;
      }
      const startRange = readBlockRange(startBlock);
      const endRange = readBlockRange(endBlock);
      if (!startRange || !endRange) {
        setPopup(null);
        return;
      }
      const rect = range.getBoundingClientRect();
      if (rect.width === 0 && rect.height === 0) {
        setPopup(null);
        return;
      }
      const compactSelected = selectedText.replace(/\s+/g, " ").trim();
      const isWholeSingleBlock =
        startBlock === endBlock &&
        (() => {
          const blockText = readBlockContentText(startBlock);
          return (
            blockText.length > 0 &&
            compactSelected.length >= blockText.length * 0.9
          );
        })();
      setPopup({
        x: clampToolbarX(rect.left + rect.width / 2, 92, window.innerWidth),
        y: Math.max(12, rect.top - 42),
        startLine: Math.min(startRange.start, endRange.start),
        endLine: Math.max(startRange.end, endRange.end),
        quote: selectedText,
        quoteScope: isWholeSingleBlock ? "block" : "selection",
      });
    };

    const onPointerUp = () => requestAnimationFrame(updateSelection);
    const onScroll = () => setPopup(null);
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") setPopup(null);
    };
    const root = containerRef.current;
    root?.addEventListener("mouseup", onPointerUp);
    root?.addEventListener("touchend", onPointerUp);
    root?.addEventListener("keyup", onPointerUp);
    document.addEventListener("scroll", onScroll, true);
    document.addEventListener("keydown", onKeyDown);
    return () => {
      root?.removeEventListener("mouseup", onPointerUp);
      root?.removeEventListener("touchend", onPointerUp);
      root?.removeEventListener("keyup", onPointerUp);
      document.removeEventListener("scroll", onScroll, true);
      document.removeEventListener("keydown", onKeyDown);
    };
  }, []);

  // Zero-DOM-mutation text highlighting via CSS Custom Highlight API when supported.
  useEffect(() => {
    const cssAny = typeof CSS !== "undefined" ? (CSS as unknown as { highlights?: Map<string, unknown> }) : undefined;
    const HighlightCtor =
      typeof window !== "undefined"
        ? (window as unknown as { Highlight?: new (...ranges: Range[]) => unknown }).Highlight
        : undefined;
    if (!cssAny?.highlights || !HighlightCtor) return;
    const root = containerRef.current;
    if (!root) return;

    const commentRanges: Range[] = [];
    const removeRanges: Range[] = [];
    const blocks = Array.from(
      root.querySelectorAll<HTMLElement>("[data-source-start]"),
    );

    const findRange = (startLine: number, endLine: number, quote: string) => {
      for (const block of blocks) {
        const br = readBlockRange(block);
        if (!br) continue;
        if (br.end < startLine || br.start > endLine) continue;
        const found = findQuoteRangeInElement(block, quote);
        if (found) return found;
      }
      return null;
    };

    for (const comment of comments) {
      if (
        outdatedIds.has(comment.id) ||
        !comment.quote ||
        comment.quoteScope === "block"
      )
        continue;
      const found = findRange(comment.startLine, comment.endLine, comment.quote);
      if (!found) continue;
      if (comment.kind === "remove") removeRanges.push(found);
      else commentRanges.push(found);
    }
    if (draft?.quote && draft.quoteScope !== "block") {
      const found = findRange(draft.startLine, draft.endLine, draft.quote);
      if (found) commentRanges.push(found);
    }

    if (commentRanges.length) {
      cssAny.highlights.set("lever-doc-comment", new HighlightCtor(...commentRanges));
    } else {
      cssAny.highlights.delete("lever-doc-comment");
    }
    if (removeRanges.length) {
      cssAny.highlights.set("lever-doc-remove", new HighlightCtor(...removeRanges));
    } else {
      cssAny.highlights.delete("lever-doc-remove");
    }

    return () => {
      cssAny.highlights?.delete("lever-doc-comment");
      cssAny.highlights?.delete("lever-doc-remove");
    };
  }, [comments, outdatedIds, draft, sourceText]);

  const runtime = useMemo<DocReviewRuntime>(
    () => ({
      comments,
      outdatedIds,
      draft,
      editingId,
      onStartBlockDraft: startBlockDraft,
      onQuickRemove: quickRemove,
      onSaveDraft: saveDraft,
      onCancelDraft: () => setDraft(undefined),
      onStartEdit: (id) => {
        setDraft(undefined);
        setEditingId(id);
      },
      onCancelEdit: () => setEditingId(undefined),
      onSaveEdit: saveEdit,
      onDelete: deleteComment,
    }),
    [
      comments,
      outdatedIds,
      draft,
      editingId,
      startBlockDraft,
      quickRemove,
      saveDraft,
      saveEdit,
      deleteComment,
    ],
  );

  return (
    <DocReviewContext.Provider value={runtime}>
      <div ref={containerRef} className="doc-review-surface">
        {children}
      </div>
      {popup &&
        createPortal(
          <div
            className="doc-selection-toolbar floating-surface"
            role="toolbar"
            aria-label={t("files.reviewSelectionActions")}
            style={{
              left: `${popup.x}px`,
              top: `${popup.y}px`,
            }}
            onMouseDown={(event) => event.preventDefault()}
          >
            <Button
              type="button"
              variant="ghost"
              size="sm"
              className="h-7 gap-1.5 px-2.5 text-xs"
              onClick={() => {
                window.getSelection()?.removeAllRanges();
                startBlockDraft(
                  popup.startLine,
                  popup.endLine,
                  popup.quote,
                  "comment",
                  popup.quoteScope,
                );
              }}
            >
              <Plus className="size-3.5" aria-hidden="true" />
              {t("files.addComment")}
            </Button>
            <Button
              type="button"
              variant="ghost"
              size="sm"
              className="h-7 gap-1.5 px-2.5 text-xs text-destructive hover:text-destructive"
              onClick={() => {
                window.getSelection()?.removeAllRanges();
                quickRemove(
                  popup.startLine,
                  popup.endLine,
                  popup.quote,
                  popup.quoteScope,
                );
              }}
            >
              <Trash2 className="size-3.5" />
              {t("files.markRemove")}
            </Button>
          </div>,
          document.body,
        )}
    </DocReviewContext.Provider>
  );
}
