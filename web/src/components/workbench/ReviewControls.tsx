import { useEffect, useRef, useState, type ReactNode } from "react";
import { Copy, MessageSquareText, Send, Trash2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@/components/ui/popover";
import { Textarea } from "@/components/ui/textarea";

export type ReviewSummaryItem = {
  id: string;
  group: string;
  meta: string;
  badge?: string;
  badgeTone?: "destructive" | "neutral";
  outdated?: boolean;
  body: string;
};

export function ReviewCommentForm({
  anchorLabel,
  quote,
  headerExtra,
  initialBody = "",
  placeholder,
  submitLabel,
  allowEmpty = false,
  onSubmit,
  onCancel,
}: {
  anchorLabel: string;
  quote?: string;
  headerExtra?: ReactNode;
  initialBody?: string;
  placeholder?: string;
  submitLabel: string;
  allowEmpty?: boolean;
  onSubmit: (body: string) => void;
  onCancel: () => void;
}) {
  const { t } = useTranslation();
  const [body, setBody] = useState(initialBody);
  const inputRef = useRef<HTMLTextAreaElement>(null);

  useEffect(() => {
    const el = inputRef.current;
    if (!el) return;
    el.focus();
    el.setSelectionRange(el.value.length, el.value.length);
  }, []);

  const trimmed = body.trim();
  const canSave = allowEmpty || trimmed.length > 0;
  const effectivePlaceholder = placeholder ?? t("diff.commentPlaceholder");

  const save = () => {
    if (!canSave) return;
    onSubmit(trimmed);
  };

  return (
    <div className="diff-annotation-card diff-annotation-editor">
      <div className="diff-annotation-meta">
        <span className="diff-annotation-range truncate">{anchorLabel}</span>
        {headerExtra}
      </div>
      {quote && (
        <div className="doc-annotation-quote" title={quote}>
          {quote}
        </div>
      )}
      <Textarea
        ref={inputRef}
        className="diff-annotation-input"
        aria-label={effectivePlaceholder}
        placeholder={effectivePlaceholder}
        rows={2}
        value={body}
        onChange={(event) => setBody(event.target.value)}
        onKeyDown={(event) => {
          event.stopPropagation();
          if (event.key === "Escape") {
            event.preventDefault();
            onCancel();
            return;
          }
          if (
            event.key === "Enter" &&
            (event.metaKey || event.ctrlKey) &&
            !event.nativeEvent.isComposing
          ) {
            event.preventDefault();
            save();
          }
        }}
      />
      <div className="diff-annotation-actions">
        <Button type="button" variant="ghost" size="sm" onClick={onCancel}>
          {t("common.cancel")}
        </Button>
        <Button type="button" size="sm" disabled={!canSave} onClick={save}>
          {submitLabel}
        </Button>
      </div>
    </div>
  );
}

export function ReviewSummaryControls({
  items,
  countLabel,
  submitLabel,
  copyLabel,
  clearLabel,
  outdatedLabel,
  deleteLabel,
  submitting = false,
  canSubmit,
  onJump,
  onDelete,
  onClearAll,
  onCopy,
  onSubmit,
}: {
  items: readonly ReviewSummaryItem[];
  countLabel: string;
  submitLabel: string;
  copyLabel: string;
  clearLabel: string;
  outdatedLabel: string;
  deleteLabel: string;
  submitting?: boolean;
  canSubmit: boolean;
  onJump: (id: string) => void;
  onDelete: (id: string) => void;
  onClearAll: () => void;
  onCopy: () => void;
  onSubmit: () => void;
}) {
  const [open, setOpen] = useState(false);

  if (items.length === 0) return null;

  const grouped = new Map<string, ReviewSummaryItem[]>();
  for (const item of items) {
    const list = grouped.get(item.group);
    if (list) list.push(item);
    else grouped.set(item.group, [item]);
  }

  return (
    <div className="diff-review-pill">
      <Popover open={open} onOpenChange={setOpen}>
        <PopoverTrigger asChild>
          <Button
            type="button"
            variant="ghost"
            size="sm"
            className="diff-review-count"
            aria-label={countLabel}
            title={countLabel}
          >
            <MessageSquareText />
            <span className="tabular-nums">{items.length}</span>
          </Button>
        </PopoverTrigger>
        <PopoverContent
          align="end"
          sideOffset={6}
          className="diff-review-popover"
          aria-label={countLabel}
        >
          <div className="diff-review-popover-header">
            <span className="text-[13px] font-medium text-foreground">
              {countLabel}
            </span>
            <div className="flex items-center gap-1">
              <Button
                type="button"
                variant="ghost"
                size="icon-xs"
                aria-label={copyLabel}
                title={copyLabel}
                onClick={() => {
                  onCopy();
                  setOpen(false);
                }}
              >
                <Copy />
              </Button>
              <Button
                type="button"
                variant="ghost"
                size="icon-xs"
                aria-label={clearLabel}
                title={clearLabel}
                onClick={() => {
                  onClearAll();
                  setOpen(false);
                }}
              >
                <Trash2 />
              </Button>
            </div>
          </div>
          <div className="diff-review-list">
            {[...grouped].map(([group, groupItems]) => (
              <div key={group} className="diff-review-group">
                <div className="diff-review-group-path truncate" title={group}>
                  {group}
                </div>
                {groupItems.map((item) => (
                  <div key={item.id} className="diff-review-item">
                    <button
                      type="button"
                      className="diff-review-item-trigger"
                      onClick={() => {
                        setOpen(false);
                        onJump(item.id);
                      }}
                    >
                      <span className="diff-review-item-meta">
                        <span className="truncate tabular-nums">
                          {item.meta}
                        </span>
                        {item.badge && (
                          <span
                            className={
                              item.badgeTone === "destructive"
                                ? "doc-review-badge-remove"
                                : "diff-review-outdated"
                            }
                          >
                            {item.badge}
                          </span>
                        )}
                        {item.outdated && (
                          <span className="diff-review-outdated">
                            {outdatedLabel}
                          </span>
                        )}
                      </span>
                      <span className="diff-review-item-body">{item.body}</span>
                    </button>
                    <Button
                      type="button"
                      variant="ghost"
                      size="icon-xs"
                      className="diff-review-item-delete"
                      aria-label={deleteLabel}
                      title={deleteLabel}
                      onClick={() => onDelete(item.id)}
                    >
                      <Trash2 />
                    </Button>
                  </div>
                ))}
              </div>
            ))}
          </div>
        </PopoverContent>
      </Popover>
      {canSubmit ? (
        <Button
          type="button"
          size="sm"
          className="diff-review-submit"
          disabled={submitting}
          onClick={onSubmit}
        >
          <Send />
          {submitLabel}
        </Button>
      ) : (
        <Button
          type="button"
          size="sm"
          variant="outline"
          className="diff-review-submit"
          onClick={onCopy}
        >
          <Copy />
          {copyLabel}
        </Button>
      )}
    </div>
  );
}
