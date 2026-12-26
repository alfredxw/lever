import type { JSONContent } from "@tiptap/core";
import type { MessageQuote, Reference } from "@/api/types.gen";
import { referenceText } from "../chat/prompt.ts";
import type { ConversationLinkAttrs } from "./ConversationLinkView";
import {
  normalizeConversationLinkAttrs,
} from "./noteConversationLink.ts";
import { markdownToNoteDoc, noteDocToMarkdown } from "./noteMarkdownCodec.ts";

export type NoteDraftOrigin = {
  conversation?: ConversationLinkAttrs;
  agent?: { id: string; name: string };
  date?: Date;
};

export type NoteDraftAsset = {
  path: string;
  name: string;
  image: boolean;
};

export type ParsedNoteInputDraft = {
  id: string;
  index: number;
  rawBlocks: JSONContent[];
  bodyBlocks: JSONContent[];
  preview: string;
  searchText: string;
  sessionId?: string;
  sessionLabel?: string;
  agentId?: string;
  agentLabel?: string;
  timestampLabel?: string;
  assets: NoteDraftAsset[];
};

export type SourceNoteDraftRef = {
  noteId: string;
  blocks: JSONContent[];
};

const composerSupportedMarks = new Set([
  "bold",
  "italic",
  "strike",
  "code",
  "link",
]);

const footerTimestampWithSepPattern =
  /^\s*·\s*(\d{4}-\d{2}-\d{2}(?:\s+\d{2}:\d{2})?)\s*$/;
const footerTimestampOnlyPattern =
  /^\s*(\d{4}-\d{2}-\d{2}\s+\d{2}:\d{2})\s*$/;

export function formatDraftTimestamp(now: Date = new Date()): string {
  const year = now.getFullYear();
  const month = String(now.getMonth() + 1).padStart(2, "0");
  const day = String(now.getDate()).padStart(2, "0");
  const hours = String(now.getHours()).padStart(2, "0");
  const minutes = String(now.getMinutes()).padStart(2, "0");
  return `${year}-${month}-${day} ${hours}:${minutes}`;
}

function isEmptyParagraph(node: JSONContent | undefined): boolean {
  return (
    node?.type === "paragraph" &&
    !node.attrs?.taskId &&
    !node.attrs?.isTask &&
    (!node.content || node.content.length === 0)
  );
}

function existingDocBlocks(doc: unknown): JSONContent[] {
  return typeof doc === "object" &&
    doc !== null &&
    Array.isArray((doc as JSONContent).content)
    ? ((doc as JSONContent).content as JSONContent[])
    : [];
}

function filterMarks(
  marks: JSONContent["marks"],
): JSONContent["marks"] | undefined {
  if (!Array.isArray(marks) || !marks.length) return undefined;
  const kept = marks.filter(
    (mark) => mark && typeof mark.type === "string" && composerSupportedMarks.has(mark.type),
  );
  return kept.length ? kept : undefined;
}

function composerInlineToNote(nodes: readonly JSONContent[] | undefined): JSONContent[] {
  if (!nodes?.length) return [];
  const out: JSONContent[] = [];
  for (const node of nodes) {
    if (!node || typeof node.type !== "string") continue;
    if (node.type === "text") {
      if (!node.text) continue;
      const marks = filterMarks(node.marks);
      out.push(marks ? { type: "text", text: node.text, marks } : { type: "text", text: node.text });
      continue;
    }
    if (node.type === "hardBreak") {
      out.push({ type: "hardBreak" });
      continue;
    }
    if (node.type === "reference" && node.attrs?.reference) {
      const ref = node.attrs.reference as Reference;
      if ((ref.kind === "chat" || ref.kind === "topic") && ref.id) {
        out.push({
          type: "conversationLink",
          attrs: {
            id: ref.id,
            chatId: "",
            kind: ref.kind,
            label: ref.name || ref.id,
            agentId: "",
          },
        });
        continue;
      }
      if (ref.kind === "note" && ref.id) {
        out.push({
          type: "noteLink",
          attrs: {
            id: ref.id,
            label: ref.name || ref.id,
          },
        });
        continue;
      }
      if (ref.kind === "agent" && ref.id && !ref.deviceId) {
        out.push({
          type: "agentMention",
          attrs: {
            agentId: ref.id,
            label: ref.name || ref.id,
          },
        });
        continue;
      }
      const fallback = referenceText(ref);
      if (fallback) out.push({ type: "text", text: fallback });
    }
  }
  return out;
}

function composerBlockToNote(node: JSONContent): JSONContent[] {
  if (!node || typeof node.type !== "string") return [];
  switch (node.type) {
    case "paragraph": {
      const content = composerInlineToNote(node.content);
      return [content.length ? { type: "paragraph", content } : { type: "paragraph" }];
    }
    case "heading": {
      const level =
        typeof node.attrs?.level === "number" &&
        node.attrs.level >= 1 &&
        node.attrs.level <= 6
          ? node.attrs.level
          : 2;
      const content = composerInlineToNote(node.content);
      return [
        {
          type: "heading",
          attrs: { level },
          ...(content.length ? { content } : {}),
        },
      ];
    }
    case "codeBlock": {
      const language =
        typeof node.attrs?.language === "string" && node.attrs.language
          ? node.attrs.language
          : null;
      const text = (node.content ?? [])
        .map((child) => (child.type === "text" ? child.text ?? "" : ""))
        .join("");
      return [
        {
          type: "codeBlock",
          ...(language ? { attrs: { language } } : {}),
          ...(text ? { content: [{ type: "text", text }] } : {}),
        },
      ];
    }
    case "blockquote": {
      const inner = (node.content ?? []).flatMap(composerBlockToNote);
      return inner.length ? [{ type: "blockquote", content: inner }] : [];
    }
    case "bulletList":
    case "orderedList": {
      const items = (node.content ?? [])
        .filter((child) => child.type === "listItem")
        .map((item) => {
          const inner = (item.content ?? []).flatMap(composerBlockToNote);
          return {
            type: "listItem",
            content: inner.length ? inner : [{ type: "paragraph" }],
          };
        });
      if (!items.length) return [];
      const start =
        node.type === "orderedList" &&
        typeof node.attrs?.start === "number" &&
        node.attrs.start !== 1
          ? node.attrs.start
          : undefined;
      return [
        {
          type: node.type,
          ...(start !== undefined ? { attrs: { start } } : {}),
          content: items,
        },
      ];
    }
    case "horizontalRule":
      // Preserve visual separator inside a prompt without colliding with the
      // top-level `---` delimiter between separate draft entries.
      return [{ type: "paragraph", content: [{ type: "text", text: "---" }] }];
    default: {
      if (Array.isArray(node.content)) {
        return node.content.flatMap(composerBlockToNote);
      }
      return [];
    }
  }
}

function quoteToNoteBlockquote(quote: MessageQuote): JSONContent | null {
  const trimmed = quote.text.replace(/\r\n?/g, "\n").trim();
  if (!trimmed) return null;
  const paragraphs: JSONContent[] = trimmed
    .split(/\n{2,}/)
    .map((part) => part.trim())
    .filter(Boolean)
    .map((part) => {
      const lines = part.split("\n");
      const content: JSONContent[] = [];
      lines.forEach((line, index) => {
        if (index > 0) content.push({ type: "hardBreak" });
        if (line) content.push({ type: "text", text: line });
      });
      return {
        type: "paragraph",
        ...(content.length ? { content } : {}),
      };
    });
  if (!paragraphs.length) return null;
  return { type: "blockquote", content: paragraphs };
}

function trimEmptyEdgeParagraphs(blocks: readonly JSONContent[]): JSONContent[] {
  let start = 0;
  let end = blocks.length;
  while (start < end && isEmptyParagraph(blocks[start])) start++;
  while (end > start && isEmptyParagraph(blocks[end - 1])) end--;
  return blocks.slice(start, end);
}

export function buildDraftFooterBlock(origin: NoteDraftOrigin = {}): JSONContent {
  const ts = formatDraftTimestamp(origin.date);
  if (origin.conversation) {
    return {
      type: "paragraph",
      content: [
        {
          type: "conversationLink",
          attrs: normalizeConversationLinkAttrs(origin.conversation),
        },
        { type: "text", text: ` · ${ts}` },
      ],
    };
  }
  if (origin.agent?.id && origin.agent.name) {
    return {
      type: "paragraph",
      content: [
        {
          type: "agentMention",
          attrs: { agentId: origin.agent.id, label: origin.agent.name },
        },
        { type: "text", text: ` · ${ts}` },
      ],
    };
  }
  return {
    type: "paragraph",
    content: [{ type: "text", text: ts }],
  };
}

export function buildNoteInputDraftBlocks(input: {
  content: JSONContent;
  quote?: MessageQuote | null;
  assets?: readonly NoteDraftAsset[];
  origin?: NoteDraftOrigin;
}): JSONContent[] {
  const blocks: JSONContent[] = [];
  if (input.quote) {
    const quoteBlock = quoteToNoteBlockquote(input.quote);
    if (quoteBlock) blocks.push(quoteBlock);
  }
  const bodyBlocks = trimEmptyEdgeParagraphs(
    (input.content.content ?? []).flatMap(composerBlockToNote),
  );
  blocks.push(...bodyBlocks);
  for (const asset of input.assets ?? []) {
    blocks.push({
      type: "noteAsset",
      attrs: {
        path: asset.path,
        name: asset.name,
        image: asset.image,
        width: null,
        align: "left",
        caption: "",
      },
    });
  }
  if (!blocks.length) return [];
  blocks.push(buildDraftFooterBlock(input.origin));
  return blocks;
}

export function prependDraftEntryToDoc(
  doc: unknown,
  entryBlocks: readonly JSONContent[],
): JSONContent {
  if (!entryBlocks.length) {
    const existing = existingDocBlocks(doc);
    return {
      type: "doc",
      content: existing.length ? existing : [{ type: "paragraph" }],
    };
  }
  const existing = trimEmptyEdgeParagraphs(existingDocBlocks(doc));
  const content = existing.length
    ? [...entryBlocks, { type: "horizontalRule" }, ...existing]
    : [...entryBlocks];
  return {
    type: "doc",
    content: content.length ? content : [{ type: "paragraph" }],
  };
}

function normalizeNodeForKey(node: unknown): unknown {
  if (node === null || typeof node !== "object") return node;
  if (Array.isArray(node)) return node.map(normalizeNodeForKey);
  const record = node as Record<string, unknown>;
  if (record.type === "conversationLink") {
    const attrs =
      record.attrs && typeof record.attrs === "object"
        ? (record.attrs as Record<string, unknown>)
        : {};
    return {
      type: "conversationLink",
      attrs: {
        id: typeof attrs.id === "string" ? attrs.id.trim().toLowerCase() : "",
        label: typeof attrs.label === "string" ? attrs.label.trim() : "",
        ...(typeof attrs.runId === "string" && attrs.runId.trim()
          ? { runId: attrs.runId.trim().toLowerCase() }
          : {}),
        ...(typeof attrs.role === "string" && attrs.role.trim()
          ? { role: attrs.role.trim() }
          : {}),
      },
    };
  }
  if (record.type === "noteLink") {
    const attrs =
      record.attrs && typeof record.attrs === "object"
        ? (record.attrs as Record<string, unknown>)
        : {};
    return {
      type: "noteLink",
      attrs: {
        id: typeof attrs.id === "string" ? attrs.id.trim().toLowerCase() : "",
        label: typeof attrs.label === "string" ? attrs.label.trim() : "",
      },
    };
  }
  if (record.type === "agentMention") {
    const attrs =
      record.attrs && typeof record.attrs === "object"
        ? (record.attrs as Record<string, unknown>)
        : {};
    return {
      type: "agentMention",
      attrs: {
        agentId: typeof attrs.agentId === "string" ? attrs.agentId.trim() : "",
        label: typeof attrs.label === "string" ? attrs.label.trim() : "",
      },
    };
  }
  return record;
}

function stableNodeKey(node: unknown): string {
  const normalized = normalizeNodeForKey(node);
  if (normalized === null || typeof normalized !== "object") {
    return JSON.stringify(normalized);
  }
  if (Array.isArray(normalized)) {
    return "[" + normalized.map(stableNodeKey).join(",") + "]";
  }
  const entries = Object.entries(normalized as Record<string, unknown>).sort(
    ([a], [b]) => (a < b ? -1 : a > b ? 1 : 0),
  );
  const parts: string[] = [];
  for (const [key, value] of entries) {
    if (value === undefined || value === null || value === "") continue;
    const serialized = stableNodeKey(value);
    if (key === "attrs" && serialized === "{}") continue;
    if (key === "marks" && serialized === "[]") continue;
    parts.push(`${JSON.stringify(key)}:${serialized}`);
  }
  return "{" + parts.join(",") + "}";
}

function removeContiguousDraftBlocks(
  existing: readonly JSONContent[],
  targetBlocks: readonly JSONContent[],
): { doc: JSONContent; removed: boolean } {
  if (!targetBlocks.length || existing.length < targetBlocks.length) {
    return {
      doc: {
        type: "doc",
        content: existing.length ? [...existing] : [{ type: "paragraph" }],
      },
      removed: false,
    };
  }
  const needle = targetBlocks.map(stableNodeKey);
  for (let i = 0; i <= existing.length - needle.length; i++) {
    let match = true;
    for (let j = 0; j < needle.length; j++) {
      if (stableNodeKey(existing[i + j]) !== needle[j]) {
        match = false;
        break;
      }
    }
    if (!match) continue;

    let start = i;
    let end = i + needle.length;
    if (existing[end]?.type === "horizontalRule") {
      end += 1;
    } else if (start > 0 && existing[start - 1]?.type === "horizontalRule") {
      start -= 1;
    }
    const next = [...existing.slice(0, start), ...existing.slice(end)];
    return {
      doc: {
        type: "doc",
        content: next.length ? next : [{ type: "paragraph" }],
      },
      removed: true,
    };
  }
  return {
    doc: {
      type: "doc",
      content: existing.length ? [...existing] : [{ type: "paragraph" }],
    },
    removed: false,
  };
}

export function removeDraftEntryFromDoc(
  doc: unknown,
  targetBlocks: readonly JSONContent[],
): { doc: JSONContent; removed: boolean } {
  const existing = existingDocBlocks(doc);
  const direct = removeContiguousDraftBlocks(existing, targetBlocks);
  if (direct.removed) return direct;
  if (!targetBlocks.length) return direct;

  const normalizedTargets =
    markdownToNoteDoc(
      noteDocToMarkdown({ type: "doc", content: [...targetBlocks] }),
    ).content ?? [];
  if (!normalizedTargets.length) return direct;
  return removeContiguousDraftBlocks(existing, normalizedTargets);
}

type ParsedDraftFooter = {
  sessionId?: string;
  sessionLabel?: string;
  agentId?: string;
  agentLabel?: string;
  timestampLabel: string;
};

function parseDraftFooter(node: JSONContent | undefined): ParsedDraftFooter | null {
  if (
    !node ||
    node.type !== "paragraph" ||
    node.attrs?.taskId ||
    node.attrs?.isTask
  ) {
    return null;
  }
  const content = node.content ?? [];
  if (content.length === 1 && content[0]?.type === "text") {
    const match = footerTimestampOnlyPattern.exec(content[0].text ?? "");
    if (match) return { timestampLabel: match[1] };
    return null;
  }
  if (content.length === 2 && content[1]?.type === "text") {
    const match = footerTimestampWithSepPattern.exec(content[1].text ?? "");
    if (!match) return null;
    const first = content[0];
    if (first?.type === "conversationLink" && typeof first.attrs?.id === "string" && first.attrs.id) {
      return {
        sessionId: first.attrs.id,
        sessionLabel:
          typeof first.attrs.label === "string" ? first.attrs.label.trim() : "",
        timestampLabel: match[1],
      };
    }
    if (first?.type === "agentMention" && typeof first.attrs?.agentId === "string" && first.attrs.agentId) {
      return {
        agentId: first.attrs.agentId,
        agentLabel:
          typeof first.attrs.label === "string" ? first.attrs.label.trim() : "",
        timestampLabel: match[1],
      };
    }
  }
  return null;
}

function collectPlainTextAndAssets(
  blocks: readonly JSONContent[],
): { lines: string[]; assets: NoteDraftAsset[] } {
  const lines: string[] = [];
  const assets: NoteDraftAsset[] = [];

  function inlineText(nodes: readonly JSONContent[] | undefined): string {
    if (!nodes?.length) return "";
    const parts: string[] = [];
    for (const node of nodes) {
      if (!node) continue;
      if (node.type === "text" && node.text) {
        parts.push(node.text);
      } else if (node.type === "hardBreak") {
        parts.push("\n");
      } else if (
        (node.type === "conversationLink" ||
          node.type === "noteLink" ||
          node.type === "agentMention") &&
        typeof node.attrs?.label === "string"
      ) {
        const label = node.attrs.label.trim();
        if (label) parts.push(`@${label}`);
      } else if (node.type === "markdownImage") {
        const alt = typeof node.attrs?.alt === "string" ? node.attrs.alt.trim() : "";
        parts.push(alt ? `[${alt}]` : "[image]");
      }
    }
    return parts.join("");
  }

  function visitBlock(node: JSONContent) {
    if (!node || typeof node.type !== "string") return;
    if (node.type === "noteAsset") {
      const path = typeof node.attrs?.path === "string" ? node.attrs.path : "";
      const name = typeof node.attrs?.name === "string" ? node.attrs.name : "";
      const image = node.attrs?.image === true;
      if (path) assets.push({ path, name: name || "asset", image });
      if (name) lines.push(`[${name}]`);
      return;
    }
    if (node.type === "noteWhiteboard") {
      const title =
        typeof node.attrs?.title === "string" && node.attrs.title.trim()
          ? node.attrs.title.trim()
          : "Whiteboard";
      lines.push(`[${title}]`);
      return;
    }
    if (
      node.type === "paragraph" ||
      node.type === "heading" ||
      node.type === "codeBlock"
    ) {
      const text = inlineText(node.content);
      if (text.trim()) lines.push(text);
      return;
    }
    if (Array.isArray(node.content)) {
      for (const child of node.content) visitBlock(child);
    }
  }

  for (const block of blocks) visitBlock(block);
  return { lines, assets };
}

function buildPreview(lines: readonly string[], limit = 140): string {
  const firstNonEmpty = lines
    .flatMap((line) => line.split("\n"))
    .map((line) => line.replace(/\s+/g, " ").trim())
    .find(Boolean);
  if (!firstNonEmpty) return "";
  const chars = Array.from(firstNonEmpty);
  if (chars.length <= limit) return firstNonEmpty;
  return chars.slice(0, limit - 1).join("").trimEnd() + "…";
}

function sectionToParsedDraft(
  rawSection: readonly JSONContent[],
  index: number,
): ParsedNoteInputDraft | null {
  const rawBlocks = trimEmptyEdgeParagraphs(rawSection);
  if (!rawBlocks.length) return null;

  let bodyBlocks = rawBlocks;
  let footer: ParsedDraftFooter | null = null;
  if (rawBlocks.length > 1) {
    const candidate = parseDraftFooter(rawBlocks[rawBlocks.length - 1]);
    if (candidate) {
      footer = candidate;
      bodyBlocks = trimEmptyEdgeParagraphs(rawBlocks.slice(0, -1));
    }
  }
  if (!bodyBlocks.length) return null;

  const { lines, assets } = collectPlainTextAndAssets(bodyBlocks);
  const preview = buildPreview(lines);
  if (!preview && !assets.length) return null;

  const fullText = lines.join("\n").trim();
  const sourceText = [footer?.sessionLabel, footer?.agentLabel, footer?.timestampLabel]
    .filter(Boolean)
    .join(" ");
  const fingerprint = rawBlocks.map(stableNodeKey).join("|").slice(0, 64);

  return {
    id: `draft:${index}:${fingerprint}`,
    index,
    rawBlocks,
    bodyBlocks,
    preview: preview || assets[0]?.name || "",
    searchText: [fullText, sourceText].filter(Boolean).join("\n"),
    sessionId: footer?.sessionId,
    sessionLabel: footer?.sessionLabel,
    agentId: footer?.agentId,
    agentLabel: footer?.agentLabel,
    timestampLabel: footer?.timestampLabel,
    assets,
  };
}

export function parseNoteInputDrafts(doc: unknown): ParsedNoteInputDraft[] {
  const blocks = existingDocBlocks(doc);
  if (!blocks.length) return [];

  const sections: JSONContent[][] = [];
  let current: JSONContent[] = [];
  for (const block of blocks) {
    if (block.type === "horizontalRule") {
      sections.push(current);
      current = [];
    } else {
      current.push(block);
    }
  }
  sections.push(current);

  const out: ParsedNoteInputDraft[] = [];
  sections.forEach((section, index) => {
    const parsed = sectionToParsedDraft(section, index);
    if (parsed) out.push(parsed);
  });
  return out;
}

export function parseNoteInputDraftsFromMarkdown(
  markdown: string | undefined,
): ParsedNoteInputDraft[] {
  if (!markdown || !markdown.trim()) return [];
  return parseNoteInputDrafts(markdownToNoteDoc(markdown));
}

export function findDraftSectionForTopBlockIndex(
  doc: unknown,
  topBlockIndex: number,
): ParsedNoteInputDraft | null {
  const blocks = existingDocBlocks(doc);
  if (topBlockIndex < 0 || topBlockIndex >= blocks.length) return null;
  if (blocks[topBlockIndex]?.type === "horizontalRule") return null;

  let start = topBlockIndex;
  while (start > 0 && blocks[start - 1]?.type !== "horizontalRule") start--;
  let end = topBlockIndex + 1;
  while (end < blocks.length && blocks[end]?.type !== "horizontalRule") end++;
  return sectionToParsedDraft(blocks.slice(start, end), start);
}

export function sortNoteInputDrafts(
  drafts: readonly ParsedNoteInputDraft[],
  context: {
    sessionId?: string;
    agentId?: string;
    sessionAgentIds?: ReadonlyMap<string, string>;
  },
): ParsedNoteInputDraft[] {
  const rank = (entry: ParsedNoteInputDraft): number => {
    if (context.sessionId && entry.sessionId === context.sessionId) return 0;
    const entryAgentId =
      entry.agentId ||
      (entry.sessionId ? context.sessionAgentIds?.get(entry.sessionId) : undefined);
    if (context.agentId && entryAgentId === context.agentId) return 1;
    return 2;
  };
  return [...drafts].sort((a, b) => rank(a) - rank(b) || a.index - b.index);
}

function noteInlineToComposer(
  nodes: readonly JSONContent[] | undefined,
  allowedAgentIds?: ReadonlySet<string>,
): JSONContent[] {
  if (!nodes?.length) return [];
  const out: JSONContent[] = [];
  for (const node of nodes) {
    if (!node || typeof node.type !== "string") continue;
    if (node.type === "text") {
      if (!node.text) continue;
      const marks = filterMarks(node.marks);
      out.push(marks ? { type: "text", text: node.text, marks } : { type: "text", text: node.text });
      continue;
    }
    if (node.type === "hardBreak") {
      out.push({ type: "hardBreak" });
      continue;
    }
    if (node.type === "conversationLink" && typeof node.attrs?.id === "string" && node.attrs.id) {
      const ref: Reference = {
        id: node.attrs.id,
        kind: node.attrs.kind === "chat" ? "chat" : "topic",
        name:
          (typeof node.attrs.label === "string" && node.attrs.label.trim()) ||
          node.attrs.id,
        path: "",
      };
      out.push({ type: "reference", attrs: { reference: ref } });
      continue;
    }
    if (node.type === "noteLink" && typeof node.attrs?.id === "string" && node.attrs.id) {
      const ref: Reference = {
        id: node.attrs.id,
        kind: "note",
        name:
          (typeof node.attrs.label === "string" && node.attrs.label.trim()) ||
          node.attrs.id,
        path: "",
      };
      out.push({ type: "reference", attrs: { reference: ref } });
      continue;
    }
    if (node.type === "agentMention" && typeof node.attrs?.agentId === "string" && node.attrs.agentId) {
      const label =
        (typeof node.attrs.label === "string" && node.attrs.label.trim()) ||
        node.attrs.agentId;
      if (allowedAgentIds?.has(node.attrs.agentId)) {
        const ref: Reference = {
          id: node.attrs.agentId,
          kind: "agent",
          name: label,
          path: "",
        };
        out.push({ type: "reference", attrs: { reference: ref } });
      } else {
        out.push({ type: "text", text: `@${label}` });
      }
      continue;
    }
    if (node.type === "markdownImage") {
      const alt = typeof node.attrs?.alt === "string" ? node.attrs.alt.trim() : "";
      const src = typeof node.attrs?.src === "string" ? node.attrs.src.trim() : "";
      const label = alt ? `![${alt}](${src})` : src;
      if (label) out.push({ type: "text", text: label });
    }
  }
  return out;
}

function tableBlockToComposerParagraphs(table: JSONContent): JSONContent[] {
  const lines: string[] = [];
  for (const row of table.content ?? []) {
    if (row.type !== "tableRow") continue;
    const cells = (row.content ?? []).map((cell) => {
      const { lines: cellLines } = collectPlainTextAndAssets(cell.content ?? []);
      return cellLines.join(" ").replace(/\s+/g, " ").trim();
    });
    if (cells.some(Boolean)) lines.push(cells.join(" | "));
  }
  if (!lines.length) return [];
  const content: JSONContent[] = [];
  lines.forEach((line, index) => {
    if (index > 0) content.push({ type: "hardBreak" });
    content.push({ type: "text", text: line });
  });
  return [{ type: "paragraph", content }];
}

function noteBlockToComposer(
  node: JSONContent,
  allowedAgentIds?: ReadonlySet<string>,
): JSONContent[] {
  if (!node || typeof node.type !== "string") return [];
  switch (node.type) {
    case "paragraph": {
      const content = noteInlineToComposer(node.content, allowedAgentIds);
      return [content.length ? { type: "paragraph", content } : { type: "paragraph" }];
    }
    case "heading": {
      const level =
        typeof node.attrs?.level === "number" &&
        node.attrs.level >= 1 &&
        node.attrs.level <= 6
          ? node.attrs.level
          : 2;
      const content = noteInlineToComposer(node.content, allowedAgentIds);
      return [
        {
          type: "heading",
          attrs: { level },
          ...(content.length ? { content } : {}),
        },
      ];
    }
    case "codeBlock": {
      const language =
        typeof node.attrs?.language === "string" && node.attrs.language
          ? node.attrs.language
          : null;
      const text = (node.content ?? [])
        .map((child) => (child.type === "text" ? child.text ?? "" : ""))
        .join("");
      return [
        {
          type: "codeBlock",
          ...(language ? { attrs: { language } } : {}),
          ...(text ? { content: [{ type: "text", text }] } : {}),
        },
      ];
    }
    case "blockquote": {
      const inner = (node.content ?? []).flatMap((child) =>
        noteBlockToComposer(child, allowedAgentIds),
      );
      return inner.length ? [{ type: "blockquote", content: inner }] : [];
    }
    case "callout": {
      return (node.content ?? []).flatMap((child) =>
        noteBlockToComposer(child, allowedAgentIds),
      );
    }
    case "bulletList":
    case "orderedList": {
      const items = (node.content ?? [])
        .filter((child) => child.type === "listItem")
        .map((item) => {
          const inner = (item.content ?? []).flatMap((child) =>
            noteBlockToComposer(child, allowedAgentIds),
          );
          return {
            type: "listItem",
            content: inner.length ? inner : [{ type: "paragraph" }],
          };
        });
      if (!items.length) return [];
      const start =
        node.type === "orderedList" &&
        typeof node.attrs?.start === "number" &&
        node.attrs.start !== 1
          ? node.attrs.start
          : undefined;
      return [
        {
          type: node.type,
          ...(start !== undefined ? { attrs: { start } } : {}),
          content: items,
        },
      ];
    }
    case "table":
      return tableBlockToComposerParagraphs(node);
    case "horizontalRule":
      return [{ type: "paragraph", content: [{ type: "text", text: "---" }] }];
    case "noteAsset": {
      // Image assets are re-attached by the caller when possible; keep non-image
      // asset names readable so nothing silently disappears.
      if (node.attrs?.image === true) return [];
      const name = typeof node.attrs?.name === "string" ? node.attrs.name.trim() : "";
      return name
        ? [{ type: "paragraph", content: [{ type: "text", text: `[${name}]` }] }]
        : [];
    }
    case "noteWhiteboard": {
      const title =
        typeof node.attrs?.title === "string" && node.attrs.title.trim()
          ? node.attrs.title.trim()
          : "Whiteboard";
      return [
        { type: "paragraph", content: [{ type: "text", text: `[${title}]` }] },
      ];
    }
    default:
      if (Array.isArray(node.content)) {
        return node.content.flatMap((child) =>
          noteBlockToComposer(child, allowedAgentIds),
        );
      }
      return [];
  }
}

export function noteBlocksToComposerContent(
  blocks: readonly JSONContent[],
  options: { allowedAgentIds?: ReadonlySet<string> } = {},
): JSONContent[] {
  const converted = trimEmptyEdgeParagraphs(
    blocks.flatMap((block) =>
      noteBlockToComposer(block, options.allowedAgentIds),
    ),
  );
  return converted.length ? converted : [{ type: "paragraph" }];
}
