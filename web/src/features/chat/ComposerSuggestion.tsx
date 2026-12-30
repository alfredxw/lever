import {
  AtSign,
  ChevronRight,
  Clock,
  Columns2,
  CornerDownLeft,
  Eraser,
  GitBranch,
  Lock,
  MessageCircle,
  NotebookPen,
  Paperclip,
  RotateCcw,
  ShieldCheck,
  Slash,
  SlidersHorizontal,
  Sparkles,
  Target,
  Terminal,
  Trash2,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { useLocalDayKey } from "@/hooks/useLocalDayKey";
import type { ComposerOption } from "./composerActions";
import { formatMessageTime } from "./messageTime";
import { ReferenceIcon } from "./References";

const icons = {
  attach: Paperclip,
  secret: Lock,
  runApprovals: ShieldCheck,
  mention: AtSign,
  command: Slash,
  goal: Target,
  saveDraft: NotebookPen,
  draft: NotebookPen,
  compare: Columns2,
  after: Clock,
  chat: MessageCircle,
  topic: MessageCircle,
  side: GitBranch,
  new: RotateCcw,
  clear: Eraser,
  model: SlidersHorizontal,
};

export function ComposerSuggestion({
  option,
  home,
  id,
  selected,
  onHighlight,
  onChoose,
  onDelete,
  deleteLabel,
}: {
  option: ComposerOption;
  home: boolean;
  id: string;
  selected: boolean;
  onHighlight: () => void;
  onChoose: () => void;
  onDelete?: () => void;
  deleteLabel?: string;
}) {
  const { t, i18n } = useTranslation();
  useLocalDayKey();
  const {
    name,
    description,
    timestamp,
    timestampLabel,
    badge,
    action,
    command,
    native,
    reference,
    draftEntry,
  } = option;
  const goal = native && (name === "/goal" || name.startsWith("/goal "));
  const icon = command ?? action;
  const Icon = icon
    ? icons[icon]
    : draftEntry
      ? NotebookPen
      : goal
        ? Target
        : reference?.kind === "skill"
          ? Sparkles
          : Terminal;
  const featured = home && (command || goal);
  const shortcut = featured
    ? name
    : action === "command" ||
        action === "mention" ||
        action === "saveDraft" ||
        (action === "draft" && description)
      ? description
      : undefined;
  const detail = shortcut ? undefined : description;
  const formattedTime = formatMessageTime(timestamp, i18n.language, {
    formatYesterday: (time) => t("chat.yesterdayTime", { time }),
  });
  const displayTime = formattedTime?.displayed ?? timestampLabel;
  const button = (
    <Button
      type="button"
      variant="ghost"
      tabIndex={-1}
      role="option"
      id={id}
      aria-selected={selected}
      aria-label={reference?.kind === "file" ? reference.name : undefined}
      className="composer-suggestion"
      title={
        reference?.path ||
        [name, description, formattedTime?.full ?? timestampLabel]
          .filter(Boolean)
          .join(" · ")
      }
      onPointerMove={onHighlight}
      onMouseDown={(event) => event.preventDefault()}
      onClick={onChoose}
    >
      {reference && reference.kind !== "skill" ? (
        <ReferenceIcon kind={reference.kind} size={16} />
      ) : (
        <Icon size={16} />
      )}
      <span className="suggestion-copy">
        <span className="suggestion-name">{featured ? description : name}</span>
        {badge && <span className="suggestion-badge">{badge}</span>}
        {detail && <span className="suggestion-description">{detail}</span>}
        {shortcut && <kbd className="suggestion-shortcut">{shortcut}</kbd>}
      </span>
      {displayTime && (
        <time
          className="suggestion-time"
          dateTime={timestamp}
          title={formattedTime?.full ?? timestampLabel}
        >
          {displayTime}
        </time>
      )}
      {action === "command" ||
      action === "mention" ||
      action === "goal" ||
      action === "draft" ? (
        <ChevronRight className="size-3.5" aria-hidden="true" />
      ) : (
        <CornerDownLeft className="suggestion-enter" aria-hidden="true" />
      )}
    </Button>
  );
  if (!onDelete) return button;
  return (
    <div
      className="composer-suggestion-row"
      data-selected={selected || undefined}
      onPointerMove={onHighlight}
    >
      {button}
      <Button
        type="button"
        variant="ghost"
        size="icon-xs"
        tabIndex={-1}
        className="composer-suggestion-delete"
        aria-label={deleteLabel ?? t("common.delete")}
        title={deleteLabel ?? t("common.delete")}
        onMouseDown={(event) => event.preventDefault()}
        onClick={(event) => {
          event.stopPropagation();
          onDelete();
        }}
      >
        <Trash2 className="size-3.5" aria-hidden="true" />
      </Button>
    </div>
  );
}
