import type { Run, ScriptNotification } from "@/api/types.gen";
import {
  isLongNotificationBody,
  isMultiCardBatchMode,
} from "./runNotificationsModel.ts";

const MIN_TURN_HEIGHT = 120;
const MAX_TURN_HEIGHT = 3200;

function estimateMarkdownHeight(text: string): number {
  if (!text) return 0;
  let height = 16;
  let inCodeFence = false;
  let codeLines = 0;
  let inTable = false;
  let lineStart = 0;
  const len = text.length;

  for (let i = 0; i <= len; i++) {
    if (i < len && text.charCodeAt(i) !== 10) continue;
    let start = lineStart;
    let end = i;
    lineStart = i + 1;
    while (start < end && (text.charCodeAt(start) === 32 || text.charCodeAt(start) === 9)) {
      start++;
    }
    const lineLen = end - start;
    if (
      lineLen >= 3 &&
      text.charCodeAt(start) === 96 &&
      text.charCodeAt(start + 1) === 96 &&
      text.charCodeAt(start + 2) === 96
    ) {
      if (!inCodeFence) {
        inCodeFence = true;
        codeLines = 0;
        height += 52; // code block header + vertical padding
      } else {
        inCodeFence = false;
        // CodeBlockContent caps height via max-h-80 (320px).
        height += Math.min(320, codeLines * 20);
      }
      inTable = false;
      continue;
    }
    if (inCodeFence) {
      codeLines++;
      continue;
    }
    if (lineLen === 0) {
      height += 12;
      inTable = false;
      continue;
    }
    const first = text.charCodeAt(start);
    if (first === 124 /* '|' */) {
      if (!inTable) {
        inTable = true;
        height += 28; // table frame + border chrome
      }
      height += 36;
      continue;
    }
    inTable = false;
    if (first === 35 /* '#' */) {
      height += 38;
      continue;
    }
    // ~80 chars per wrapped line in the conversation column, 24px line-height.
    height += Math.max(1, Math.ceil(lineLen / 80)) * 24;
  }

  if (inCodeFence) {
    height += Math.min(320, codeLines * 20);
  }
  return height;
}

function estimateNoticeLines(text: string): number {
  let lines = 0;
  for (const line of text.split("\n")) {
    lines += Math.max(1, Math.ceil(line.length / 48));
  }
  return lines;
}

function estimateNoticeHeight(notice: ScriptNotification): number {
  // Card padding, title and the gap between cards.
  let height = 36 + Math.max(1, Math.ceil(notice.title.length / 40)) * 20;
  if (notice.badge || notice.meta?.length) height += 32;
  const body = notice.body?.trim();
  if (body && notice.inline && notice.severity !== "error") {
    height += estimateMarkdownHeight(body);
  } else if (body) {
    const lines = isLongNotificationBody(body) ? 3 : estimateNoticeLines(body);
    height += 6 + lines * 21;
  }
  if (notice.payload) {
    const text = notice.acted?.editedText?.trim() || notice.payload.text;
    height += 60 + estimateNoticeLines(text) * 21;
  }
  if (notice.acted || notice.actions?.length) height += 40;
  return Math.min(MAX_TURN_HEIGHT, height);
}

export function estimateRunHeight(run: Run | undefined): number {
  if (!run) return 260;
  // User prompt bubble + metadata + vertical spacing.
  const inputLen = run.input?.length ?? 0;
  let height = 72 + Math.min(220, Math.max(1, Math.ceil(inputLen / 75)) * 22);
  if (run.attachments?.length) {
    height += 48;
  }
  for (const item of run.items) {
    if (item.kind === "text") {
      height += estimateMarkdownHeight(item.text);
    } else if (item.kind === "reasoning") {
      height += 36;
    } else {
      height += 42;
    }
  }
  height = Math.max(MIN_TURN_HEIGHT, Math.min(MAX_TURN_HEIGHT, height));
  // A stack can span many screens even when the reply itself is one line.
  // Bound each card separately so later cards still reserve their space.
  if (run.notifications?.length) {
    height += 6; // 16px message gap instead of the 10px inter-card gap.
    for (const notice of run.notifications) {
      height += estimateNoticeHeight(notice);
    }
    if (isMultiCardBatchMode(run.notifications)) height += 40;
  }
  return height;
}

export function estimateTopicCardHeight(
  previewRunCount: number,
  folded = false,
  root?: Pick<Run, "input" | "attachments" | "quote">,
  hasRelations = false,
  hasMetaLine = false,
): number {
  // .topic-cleared-compact has a single 24px row, 8px padding and two borders.
  if (folded) return 34;
  let base = 120;
  if (root) {
    const text = root.input ?? "";
    let lines = 0;
    for (const line of text.split("\n")) {
      lines += Math.max(1, Math.ceil(line.length / 68));
    }
    lines = Math.max(1, Math.min(6, lines));
    base += (lines - 1) * 24;
    if (root.attachments?.length) base += 48;
    if (root.quote) base += 56;
  }
  if (hasMetaLine) base += 32;
  if (hasRelations) base += 24;
  return previewRunCount > 0
    ? base + 36 + Math.min(previewRunCount, 3) * 44
    : base;
}
