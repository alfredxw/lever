import type {
  NotificationAction,
  NotificationActionReceipt,
  ScriptNotification,
} from "../../api/types.gen.ts";

const SAFE_NOTIFICATION_URL_RE = /^(?:https?:|mailto:|tel:)/i;
const MARKDOWN_BLOCK_OR_URL_RE =
  /(?:^|\n)\s*(?:#{1,6}\s+|[-*+]\s+|\d+\.\s+|>\s+|```|~~~|\|.+\|)|https?:\/\//m;
const TABLE_SEPARATOR_ROW_RE =
  /^\s*\|?(?:\s*:?-{2,}:?\s*\|)+\s*:?-{2,}:?\s*\|?\s*$/;

export const MAX_VISIBLE_TOAST_ACTIONS = 3;

export function isNoticeAckReceipt(
  acted?: Pick<NotificationActionReceipt, "actionId" | "muted">,
): boolean {
  return Boolean(acted && acted.muted && acted.actionId === "ack");
}

export function hasPendingHydratedPayload(
  notice: Pick<ScriptNotification, "payload">,
): boolean {
  return Boolean(notice.payload && !notice.payload.text.trim());
}

export function isPossiblyOverviewClippedBody(body?: string): boolean {
  const trimmed = body?.trim() ?? "";
  if (!trimmed.endsWith("…")) return false;
  return Array.from(trimmed).length >= 395;
}

export function shouldHydrateToastNotice(
  notice: Pick<ScriptNotification, "body" | "payload" | "acted">,
  runId?: string,
): boolean {
  if (!runId || notice.acted) return false;
  return (
    hasPendingHydratedPayload(notice) ||
    isPossiblyOverviewClippedBody(notice.body)
  );
}

export function shouldDisableToastActionUntilHydrated(
  notice: Pick<ScriptNotification, "actions" | "payload">,
  action: Pick<NotificationAction, "id" | "style">,
): boolean {
  if (!hasPendingHydratedPayload(notice)) return false;
  if (action.style === "subtle") return false;
  return notice.actions?.[0]?.id === action.id;
}

export function resolveToastMarkReadMode(
  notice: Pick<ScriptNotification, "actions" | "severity" | "acted">,
): "read" | "acknowledge" | null {
  if (notice.acted) return null;
  if ((notice.actions?.length ?? 0) > 0) return null;
  return notice.severity === "error" ? "acknowledge" : "read";
}

export function partitionToastActions(
  actions: readonly NotificationAction[] | undefined,
  maxVisible = MAX_VISIBLE_TOAST_ACTIONS,
): { visible: NotificationAction[]; overflow: NotificationAction[] } {
  if (!actions?.length) return { visible: [], overflow: [] };
  if (actions.length <= maxVisible) {
    return { visible: [...actions], overflow: [] };
  }
  const limit = Math.max(1, maxVisible);
  const visible = actions.slice(0, limit);
  const hasSubtleVisible = visible.some((a) => a.style === "subtle");
  if (!hasSubtleVisible && limit >= 2) {
    const subtleIdx = actions.findIndex(
      (a, idx) => idx >= limit && a.style === "subtle",
    );
    if (subtleIdx !== -1) {
      const visibleIds = new Set<string>([
        ...actions.slice(0, limit - 1).map((a) => a.id),
        actions[subtleIdx].id,
      ]);
      return {
        visible: actions.filter((a) => visibleIds.has(a.id)),
        overflow: actions.filter((a) => !visibleIds.has(a.id)),
      };
    }
  }
  return {
    visible,
    overflow: actions.slice(limit),
  };
}

export function safeNotificationHref(href?: string): string | undefined {
  const trimmed = href?.trim();
  if (!trimmed) return undefined;
  if (trimmed.startsWith("//")) return `https:${trimmed}`;
  return SAFE_NOTIFICATION_URL_RE.test(trimmed) ? trimmed : undefined;
}

export function isRichNotificationBody(body?: string): boolean {
  const trimmed = body?.trim() ?? "";
  if (!trimmed) return false;
  if (trimmed.includes("\n") || trimmed.length > 110) return true;
  return MARKDOWN_BLOCK_OR_URL_RE.test(trimmed);
}

export function resolveScriptNotificationDuration(
  notice: Pick<ScriptNotification, "body" | "severity" | "actions" | "payload">,
): number {
  if (
    notice.severity === "error" ||
    (notice.actions?.length ?? 0) > 0 ||
    isRichNotificationBody(notice.body)
  ) {
    return 12_000;
  }
  if (notice.body?.trim() || notice.payload?.text?.trim()) {
    return 8_000;
  }
  return 6_000;
}

export function resolveScriptNotificationSourceLabel(params: {
  agentName?: string;
  deviceLabel?: string;
  sessionTitle?: string;
  title?: string;
}): string | undefined {
  const agentName = params.agentName?.trim() || undefined;
  const deviceLabel = params.deviceLabel?.trim() || undefined;
  const title = params.title?.trim() || undefined;
  const rawSessionTitle = params.sessionTitle?.trim() || undefined;
  const sessionTitle =
    rawSessionTitle &&
    rawSessionTitle !== agentName &&
    rawSessionTitle !== title
      ? rawSessionTitle
      : undefined;
  const parts = [agentName, deviceLabel, sessionTitle].filter(
    (part): part is string => Boolean(part),
  );
  return parts.length > 0 ? parts.join(" · ") : undefined;
}

export function formatNotificationPlainPreview(
  body?: string,
  maxLength = 280,
): string {
  const trimmed = body?.trim() ?? "";
  if (!trimmed) return "";

  const lines: string[] = [];
  for (const rawLine of trimmed.split(/\r?\n/)) {
    const line = rawLine.trim();
    if (!line) continue;
    if (/^(?:`{3,}|~{3,})/.test(line)) continue;
    if (/^(?:[-*_]\s*){3,}$/.test(line)) continue;
    if (TABLE_SEPARATOR_ROW_RE.test(line)) continue;

    if (line.includes("|") && (line.startsWith("|") || line.endsWith("|"))) {
      const cells = line
        .replace(/^\|/, "")
        .replace(/\|$/, "")
        .split("|")
        .map((cell) => cell.trim())
        .filter(Boolean);
      if (cells.length > 0) lines.push(cells.join(" · "));
      continue;
    }

    const cleaned = line
      .replace(/^(?:>\s*)+/, "")
      .replace(/^#{1,6}\s+/, "")
      .replace(/^[-*+]\s+(?:\[[ xX]\]\s+)?/, "")
      .replace(/^\d+\.\s+/, "");
    if (cleaned) lines.push(cleaned);
  }

  let text = lines
    .join(" ")
    .replace(/!\[([^\]\n]*)\]\((?:<[^>\n]+>|[^)\s]+(?:\s+"[^"\n]*")?)\)/g, "$1")
    .replace(/\[([^\]\n]+)\]\((?:<[^>\n]+>|[^)\s]+(?:\s+"[^"\n]*")?)\)/g, "$1")
    .replace(/``([^`\n]+?)``/g, "$1")
    .replace(/`([^`\n]+?)`/g, "$1")
    .replace(/\*\*([^*\n]+?)\*\*/g, "$1")
    .replace(/~~([^~\n]+?)~~/g, "$1")
    .replace(/(^|[^\w])__([^_\n]+?)__(?=$|[^\w])/g, "$1$2")
    .replace(/(?<!\*)\*([^\s*](?:[^*\n]*?[^\s*])?)\*(?!\*)/g, "$1")
    .replace(/(^|[^\w])_([^\s_](?:[^_\n]*?[^\s_])?)_(?=$|[^\w])/g, "$1$2")
    .replace(/\s+/g, " ")
    .trim();

  if (maxLength > 0 && text.length > maxLength) {
    let end = maxLength - 1;
    if (end > 0) {
      const code = text.charCodeAt(end - 1);
      if (code >= 0xd800 && code <= 0xdbff) end -= 1;
    }
    text = `${text.slice(0, Math.max(1, end)).trimEnd()}…`;
  }
  return text;
}
