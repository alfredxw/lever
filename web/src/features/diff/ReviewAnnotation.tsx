import { Pencil, Trash2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import {
  ReviewCommentForm,
  ReviewSummaryControls,
  type ReviewSummaryItem,
} from "@/components/workbench/ReviewControls";
import {
  formatLineRange,
  type DraftAnchor,
  type ReviewComment,
  type ReviewSide,
} from "./reviewDraft";

export type ReviewAnnotationMetadata = {
  comments: ReviewComment[];
  draft?: DraftAnchor;
};

function sideText(side: ReviewSide, t: (key: string) => string) {
  return t(side === "deletions" ? "diff.oldSide" : "diff.newSide");
}

function stopDiffEvent(event: React.SyntheticEvent) {
  event.stopPropagation();
}

export function ReviewAnnotationSlot({
  metadata,
  editingId,
  onStartEdit,
  onCancelEdit,
  onSaveEdit,
  onDelete,
  onSaveDraft,
  onCancelDraft,
}: {
  metadata: ReviewAnnotationMetadata;
  editingId?: string;
  onStartEdit: (id: string) => void;
  onCancelEdit: () => void;
  onSaveEdit: (id: string, body: string) => void;
  onDelete: (id: string) => void;
  onSaveDraft: (draft: DraftAnchor, body: string) => void;
  onCancelDraft: () => void;
}) {
  const { t } = useTranslation();
  return (
    <div
      className="diff-annotation-slot"
      onPointerDown={stopDiffEvent}
      onMouseDown={stopDiffEvent}
      onClick={stopDiffEvent}
      onKeyDown={stopDiffEvent}
    >
      {metadata.comments.map((comment) => {
        const rangeLabel = `${sideText(comment.side, t)} ${formatLineRange(comment.startLine, comment.endLine)}`;
        if (editingId === comment.id) {
          return (
            <ReviewCommentForm
              key={comment.id}
              anchorLabel={rangeLabel}
              initialBody={comment.body}
              submitLabel={t("common.save")}
              onSubmit={(body) => onSaveEdit(comment.id, body)}
              onCancel={onCancelEdit}
            />
          );
        }
        return (
          <div
            key={comment.id}
            className="diff-annotation-card"
            data-comment-id={comment.id}
          >
            <div className="diff-annotation-meta">
              <span className="diff-annotation-range">{rangeLabel}</span>
              <div className="diff-annotation-tools">
                <Button
                  type="button"
                  variant="ghost"
                  size="icon-xs"
                  aria-label={t("diff.editComment")}
                  title={t("diff.editComment")}
                  onClick={() => onStartEdit(comment.id)}
                >
                  <Pencil />
                </Button>
                <Button
                  type="button"
                  variant="ghost"
                  size="icon-xs"
                  aria-label={t("diff.deleteComment")}
                  title={t("diff.deleteComment")}
                  onClick={() => onDelete(comment.id)}
                >
                  <Trash2 />
                </Button>
              </div>
            </div>
            <p className="diff-annotation-body">{comment.body}</p>
          </div>
        );
      })}
      {metadata.draft && (
        <ReviewCommentForm
          key={`draft:${metadata.draft.path}:${metadata.draft.side}:${metadata.draft.startLine}:${metadata.draft.endLine}`}
          anchorLabel={`${sideText(metadata.draft.side, t)} ${formatLineRange(metadata.draft.startLine, metadata.draft.endLine)}`}
          submitLabel={t("diff.saveComment")}
          onSubmit={(body) => onSaveDraft(metadata.draft!, body)}
          onCancel={onCancelDraft}
        />
      )}
    </div>
  );
}

export function ReviewControls({
  comments,
  outdatedIds,
  submitting,
  canSubmit,
  onJump,
  onDelete,
  onClearAll,
  onCopy,
  onSubmit,
}: {
  comments: readonly ReviewComment[];
  outdatedIds: ReadonlySet<string>;
  submitting: boolean;
  canSubmit: boolean;
  onJump: (comment: ReviewComment) => void;
  onDelete: (id: string) => void;
  onClearAll: () => void;
  onCopy: () => void;
  onSubmit: () => void;
}) {
  const { t } = useTranslation();
  const byId = new Map(comments.map((comment) => [comment.id, comment]));
  const items: ReviewSummaryItem[] = comments.map((comment) => ({
    id: comment.id,
    group: comment.path,
    meta: `${sideText(comment.side, t)} ${formatLineRange(comment.startLine, comment.endLine)}`,
    outdated: outdatedIds.has(comment.id),
    body: comment.body,
  }));

  return (
    <ReviewSummaryControls
      items={items}
      countLabel={t("diff.reviewComments", { count: comments.length })}
      submitLabel={t("diff.submitReview", { count: comments.length })}
      copyLabel={t("diff.copyReview")}
      clearLabel={t("diff.clearComments")}
      outdatedLabel={t("diff.commentOutdated")}
      deleteLabel={t("diff.deleteComment")}
      submitting={submitting}
      canSubmit={canSubmit}
      onJump={(id) => {
        const target = byId.get(id);
        if (target) onJump(target);
      }}
      onDelete={onDelete}
      onClearAll={onClearAll}
      onCopy={onCopy}
      onSubmit={onSubmit}
    />
  );
}
