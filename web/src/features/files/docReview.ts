import type { JSONContent } from "@tiptap/core";
import type { Root } from "@/api/types.gen";
import { absoluteFilePath, type FileSelection } from "./filePaths";
import type { FileSource } from "./fileSource";

export type DocCommentKind = "comment" | "remove";
export type DocQuoteScope = "block" | "selection";

export type DocComment = {
  id: string;
  fileKey: string;
  path: string;
  rootId?: string;
  rootPath?: string;
  isHost?: boolean;
  startLine: number;
  endLine: number;
  section?: string;
  quote: string;
  quoteScope?: DocQuoteScope;
  kind: DocCommentKind;
  body: string;
  createdAt: number;
};

export type DocDraftAnchor = {
  fileKey: string;
  path: string;
  rootId?: string;
  rootPath?: string;
  isHost?: boolean;
  startLine: number;
  endLine: number;
  section?: string;
  quote: string;
  quoteScope?: DocQuoteScope;
  initialKind?: DocCommentKind;
};

type StoredDocReview = {
  comments: DocComment[];
  updatedAt: number;
};

const storageKey = "lever:doc-reviews";
const maxScopes = 20;
const maxAgeMs = 7 * 24 * 60 * 60 * 1000;
const maxQuoteChars = 600;

export function docFileKey(source: FileSource, file: FileSelection): string {
  if (source.kind === "host") {
    return `host:${absoluteFilePath(file)}`;
  }
  return `${file.root.id}:${file.path}`;
}

export function docDisplayPath(source: FileSource, file: FileSelection): string {
  if (source.kind === "host") {
    return absoluteFilePath(file);
  }
  return file.path;
}

export function formatDocLineRange(startLine: number, endLine: number): string {
  if (startLine <= 0) return "";
  return endLine > startLine ? `L${startLine}-L${endLine}` : `L${startLine}`;
}

function readAllDrafts(): Record<string, StoredDocReview> {
  try {
    const raw = localStorage.getItem(storageKey);
    if (!raw) return {};
    const parsed = JSON.parse(raw) as Record<string, StoredDocReview>;
    return parsed && typeof parsed === "object" ? parsed : {};
  } catch {
    return {};
  }
}

export function loadDocReviewComments(scopeKey: string): DocComment[] {
  const entry = readAllDrafts()[scopeKey];
  if (!entry || !Array.isArray(entry.comments)) return [];
  return entry.comments.filter(
    (item): item is DocComment =>
      Boolean(item) &&
      typeof item.id === "string" &&
      typeof item.fileKey === "string" &&
      typeof item.path === "string" &&
      typeof item.startLine === "number" &&
      typeof item.endLine === "number",
  );
}

export function saveDocReviewComments(
  scopeKey: string,
  comments: readonly DocComment[],
) {
  try {
    const all = readAllDrafts();
    const now = Date.now();
    if (comments.length === 0) {
      delete all[scopeKey];
    } else {
      all[scopeKey] = { comments: [...comments], updatedAt: now };
    }
    const entries = Object.entries(all)
      .filter(([, value]) => now - (value.updatedAt ?? 0) <= maxAgeMs)
      .sort((a, b) => (b[1].updatedAt ?? 0) - (a[1].updatedAt ?? 0))
      .slice(0, maxScopes);
    if (entries.length === 0) localStorage.removeItem(storageKey);
    else
      localStorage.setItem(
        storageKey,
        JSON.stringify(Object.fromEntries(entries)),
      );
  } catch {
    // Ignore storage quota or restricted webview errors.
  }
}

export function clipDocQuote(raw: string): string {
  const normalized = raw.replace(/\r\n?/g, "\n").trim();
  if (normalized.length <= maxQuoteChars) return normalized;
  return `${normalized.slice(0, maxQuoteChars).trimEnd()}…`;
}

export function findNearestHeading(
  markdown: string,
  line: number,
): string | undefined {
  if (!markdown || line <= 1) return undefined;
  const lines = markdown.split(/\r?\n/);
  const limit = Math.min(line - 1, lines.length);
  let fence = "";
  let latest: string | undefined;
  for (let i = 0; i < limit; i++) {
    const raw = lines[i] ?? "";
    const trimmed = raw.trimStart();
    const fenceMatch = /^(`{3,}|~{3,})/.exec(trimmed);
    if (fenceMatch) {
      const marker = fenceMatch[1][0];
      if (!fence) fence = marker;
      else if (fence === marker) fence = "";
      continue;
    }
    if (fence) continue;
    const headingMatch = /^(#{1,6})\s+(.+?)\s*#*$/.exec(trimmed);
    if (headingMatch) {
      latest = `${headingMatch[1]} ${headingMatch[2].trim()}`;
    }
  }
  return latest;
}

export function extractBlockExcerpt(
  markdown: string,
  startLine: number,
  endLine: number,
): string {
  if (!markdown || startLine <= 0) return "";
  const lines = markdown.split(/\r?\n/);
  const start = Math.max(0, startLine - 1);
  const end = Math.min(lines.length, Math.max(startLine, endLine));
  return clipDocQuote(lines.slice(start, end).join("\n"));
}

function normalizeForMatch(value: string): string {
  return value
    .replace(/!\[([^\]]*)\]\([^)]*\)/g, "$1")
    .replace(/\[([^\]]+)\]\([^)]*\)/g, "$1")
    .replace(/[`*_~>#]/g, " ")
    .replace(/\s+/g, " ")
    .trim()
    .toLowerCase();
}

export function isDocCommentOutdated(
  comment: DocComment,
  currentMarkdown: string,
): boolean {
  const lines = currentMarkdown.split(/\r?\n/);
  if (comment.startLine > lines.length) return true;
  const needle = normalizeForMatch(comment.quote.replace(/…$/, ""));
  if (!needle) return false;
  const windowStart = Math.max(0, comment.startLine - 16);
  const windowEnd = Math.min(lines.length, comment.endLine + 16);
  const localSlice = normalizeForMatch(
    lines.slice(windowStart, windowEnd).join("\n"),
  );
  if (localSlice.includes(needle)) return false;
  if (needle.length >= 8 && normalizeForMatch(currentMarkdown).includes(needle)) {
    return false;
  }
  return true;
}

export function sortDocComments(
  comments: readonly DocComment[],
  currentFileKey?: string,
): DocComment[] {
  return [...comments].sort((a, b) => {
    if (currentFileKey && a.fileKey !== b.fileKey) {
      if (a.fileKey === currentFileKey) return -1;
      if (b.fileKey === currentFileKey) return 1;
    }
    const pathDiff = a.path.localeCompare(b.path);
    if (pathDiff !== 0) return pathDiff;
    if (a.startLine !== b.startLine) return a.startLine - b.startLine;
    if (a.endLine !== b.endLine) return a.endLine - b.endLine;
    return a.createdAt - b.createdAt;
  });
}

export type DocReviewFormatLabels = {
  header: string;
  removeTag: string;
  removeDefaultBody: string;
  outdatedLabel: string;
};

function commentHeadingText(
  comment: DocComment,
  index: number,
  labels: DocReviewFormatLabels,
  outdated: boolean,
  markdownPath: boolean,
): string {
  const parts = [
    `${index + 1}. ${markdownPath ? `\`${comment.path}\`` : comment.path}`,
  ];
  const lineRange = formatDocLineRange(comment.startLine, comment.endLine);
  if (lineRange) parts.push(lineRange);
  if (comment.section) parts.push(comment.section);
  let heading = parts.join(" · ");
  if (comment.kind === "remove") heading += ` [${labels.removeTag}]`;
  if (outdated) heading += ` (${labels.outdatedLabel})`;
  return heading;
}

function textParagraphs(text: string): JSONContent[] {
  const lines = text.trim().split(/\r?\n/);
  const content: JSONContent[] = [];
  lines.forEach((line, index) => {
    if (index > 0) content.push({ type: "hardBreak" });
    if (line) content.push({ type: "text", text: line });
  });
  return [{ type: "paragraph", content: content.length ? content : undefined }];
}

export function buildDocReviewContent(
  comments: readonly DocComment[],
  labels: DocReviewFormatLabels,
  outdatedIds?: ReadonlySet<string>,
): JSONContent[] {
  const blocks: JSONContent[] = [
    { type: "paragraph", content: [{ type: "text", text: labels.header }] },
  ];
  comments.forEach((comment, index) => {
    const outdated = Boolean(outdatedIds?.has(comment.id));
    blocks.push({
      type: "paragraph",
      content: [
        {
          type: "text",
          text: commentHeadingText(comment, index, labels, outdated, false),
        },
      ],
    });
    if (comment.quote.trim()) {
      blocks.push({
        type: "blockquote",
        content: textParagraphs(comment.quote),
      });
    }
    const body =
      comment.body.trim() ||
      (comment.kind === "remove" ? labels.removeDefaultBody : "");
    if (body) {
      blocks.push(...textParagraphs(body));
    }
  });
  blocks.push({ type: "paragraph" });
  return blocks;
}

export function buildDocReviewMarkdown(
  comments: readonly DocComment[],
  labels: DocReviewFormatLabels,
  outdatedIds?: ReadonlySet<string>,
): string {
  const parts = [labels.header];
  comments.forEach((comment, index) => {
    const outdated = Boolean(outdatedIds?.has(comment.id));
    parts.push(
      "",
      commentHeadingText(comment, index, labels, outdated, true),
    );
    if (comment.quote.trim()) {
      const quoted = comment.quote
        .trim()
        .split(/\r?\n/)
        .map((line) => `> ${line}`)
        .join("\n");
      parts.push(quoted);
    }
    const body =
      comment.body.trim() ||
      (comment.kind === "remove" ? labels.removeDefaultBody : "");
    if (body) parts.push(body);
  });
  return parts.join("\n");
}

export function resolveCommentFileSelection(
  comment: DocComment,
  roots: readonly Root[],
  fallbackRoot?: Root,
): FileSelection | undefined {
  if (comment.isHost) return undefined;
  const matchedRoot =
    roots.find(
      (r) =>
        (comment.rootId && r.id === comment.rootId) ||
        (comment.rootPath && r.path === comment.rootPath),
    ) ?? fallbackRoot;
  if (!matchedRoot) return undefined;
  return { root: matchedRoot, path: comment.path };
}
