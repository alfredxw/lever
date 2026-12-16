import type { Message, Run } from "@/api/types.gen";
import { stripCitationMarkers } from "./chatCitations.ts";

export const TOPIC_PREVIEW_MAX_ITEMS = 5;
export const TOPIC_PREVIEW_RUN_LIMIT = 5;
const TOPIC_PREVIEW_TEXT_CAP = 480;
const TOPIC_PREVIEW_RAW_CAP = 1200;

function sliceRawForPreview(raw: string, maxRaw: number): string {
  if (raw.length <= maxRaw) return raw;
  let end = maxRaw;
  // Avoid cutting inside an opaque citation/visualize marker (\uE200...\uE201).
  const openMarker = raw.lastIndexOf("\uE200", end);
  if (openMarker >= 0) {
    const closeMarker = raw.indexOf("\uE201", openMarker);
    if (closeMarker === -1 || closeMarker >= end) {
      end = openMarker;
    }
  }
  // Avoid splitting a UTF-16 surrogate pair.
  if (end > 0) {
    const code = raw.charCodeAt(end - 1);
    if (code >= 0xd800 && code <= 0xdbff) end -= 1;
  }
  return raw.slice(0, end);
}

export type TopicPreviewItem = {
  id: string;
  user: boolean;
  text: string;
};

export type TopicPreviewSummary = {
  items: TopicPreviewItem[];
  hasEarlier: boolean;
  hiddenCount?: number;
};

const VISUALIZE_MARKER_RE = /\uE200visualize\uE202([^\r\n]+)\uE201/gu;

function extractVisualizeTitle(rawJSON: string): string {
  try {
    const parsed = JSON.parse(rawJSON) as { title?: unknown };
    return typeof parsed?.title === "string" ? parsed.title.trim() : "";
  } catch {
    return "";
  }
}

export function formatTopicPreviewText(
  raw: string,
  streaming = false,
  maxLength?: number,
): string {
  if (!raw) return "";
  const bounded =
    maxLength && maxLength > 0
      ? sliceRawForPreview(raw, Math.max(TOPIC_PREVIEW_RAW_CAP, maxLength * 2))
      : raw;
  let text = stripCitationMarkers(bounded, streaming);
  text = text.replace(VISUALIZE_MARKER_RE, (_, payload: string) => {
    const title = extractVisualizeTitle(payload);
    return title ? ` ${title} ` : " ";
  });

  // Strip block-level markdown syntax line by line before collapsing whitespace.
  text = text
    .split(/\r?\n/)
    .map((line) => {
      if (/^ {0,3}(?:`{3,}|~{3,})/.test(line)) return "";
      if (/^ {0,3}(?:[-*_]\s*){3,}$/.test(line)) return "";
      return line
        .replace(/^ {0,3}(?:>\s*)+/, "")
        .replace(/^ {0,3}#{1,6}\s+/, "")
        .replace(/^ {0,3}[-*+]\s+(?:\[[ xX]\]\s+)?/, "");
    })
    .join(" ");

  // Strip inline markdown while preserving identifiers like snake_case and plain URLs.
  text = text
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

  if (maxLength && text.length > maxLength) {
    return text.slice(0, maxLength);
  }
  return text;
}

function userMessagePreviewText(message: Pick<Message, "input" | "quote" | "attachments" | "references">): string {
  const raw =
    message.input ||
    message.quote?.text ||
    message.attachments.map((file) => file.name).join(", ") ||
    message.references?.map((ref) => ref.name).join(", ") ||
    "";
  return formatTopicPreviewText(raw, false, TOPIC_PREVIEW_TEXT_CAP);
}

function isCountedReplyRun(run: Run, rootId: string): boolean {
  return (
    run.id !== rootId &&
    run.status !== "queued" &&
    run.status !== "steering" &&
    run.status !== "steered" &&
    run.status !== "cancelled"
  );
}

export function buildTopicPreview({
  root,
  runs,
  replyCount,
  previewLoaded,
}: {
  root: Run;
  runs: Run[];
  replyCount: number;
  previewLoaded: boolean;
}): TopicPreviewSummary {
  const fetchedReplyRuns = runs.filter((run) =>
    isCountedReplyRun(run, root.id),
  ).length;
  const hasUnfetchedRuns = previewLoaded && replyCount > fetchedReplyRuns;

  // When earlier runs are outside the preview window, skip root so we never
  // stitch root's reply directly above non-adjacent later turns.
  const sourceRuns = hasUnfetchedRuns
    ? runs.filter((run) => run.id !== root.id)
    : runs;

  const allItems = sourceRuns.flatMap((run) => {
    const streaming =
      run.status === "starting" ||
      run.status === "running" ||
      run.status === "waiting_approval" ||
      run.status === "waiting_user";
    const output: TopicPreviewItem[] = [];
    for (const item of run.items) {
      if (item.kind === "user" && item.message) {
        const text = userMessagePreviewText(item.message);
        if (text) {
          output.push({
            id: `${run.id}:${item.id}`,
            user: true,
            text,
          });
        }
      } else if (item.kind === "text" && item.text.trim()) {
        const previous = output.at(-1);
        if (previous && !previous.user && previous.text.length >= TOPIC_PREVIEW_TEXT_CAP) {
          continue;
        }
        const remaining =
          previous && !previous.user
            ? Math.max(1, TOPIC_PREVIEW_TEXT_CAP - previous.text.length)
            : TOPIC_PREVIEW_TEXT_CAP;
        const formatted = formatTopicPreviewText(
          item.text,
          streaming,
          remaining,
        );
        if (!formatted) continue;
        if (previous && !previous.user) previous.text += " " + formatted;
        else
          output.push({
            id: `${run.id}:${item.id}`,
            user: false,
            text: formatted,
          });
      }
    }

    const inputText = run.id === root.id ? "" : userMessagePreviewText(run);
    return [
      ...(inputText
        ? [
            {
              id: `${run.id}-input`,
              user: true,
              text: inputText,
            },
          ]
        : []),
      ...output,
    ];
  });

  const items = allItems.slice(-TOPIC_PREVIEW_MAX_ITEMS);
  const exactHiddenCount = Math.max(0, allItems.length - items.length);
  const hasEarlier = hasUnfetchedRuns || exactHiddenCount > 0;

  return {
    items,
    hasEarlier,
    hiddenCount: hasUnfetchedRuns ? undefined : exactHiddenCount,
  };
}
