import type { JSONContent } from "@tiptap/core";
import { DOMParser as ProseMirrorDOMParser } from "@tiptap/pm/model";
import type { MessageQuote } from "@/api/types.gen";
import type { ConversationLinkAttrs } from "@/features/tasks/ConversationLinkView";
import {
  formatClipDate,
  MAX_CLIP_CONTEXT_CHARS,
  MAX_CLIP_QUOTE_CHARS,
  type NoteClipPayload,
} from "@/features/tasks/noteConversationLink";
import { parseTaskMarkdown, taskNoteSchema } from "@/features/tasks/taskDocument";
import { extractSelectionAnchor } from "./conversationFindDom";
import {
  formatTableRowsAsLines,
  promptQuoteSchema,
  wrapAsReplyQuote,
  type ExtractedTableRow,
} from "./selectionQuote";

const STRIPPED_SELECTION_SELECTOR = [
  "button",
  ".chat-citation",
  '[data-slot="code-block-header"]',
  '[data-slot="code-block-actions"]',
  '[aria-hidden="true"]',
  "[hidden]",
  ".sr-only",
  "script",
  "style",
  "noscript",
  "svg",
  "iframe",
].join(", ");

function stripTaskAttrs(node: JSONContent): JSONContent {
  const next: JSONContent = { ...node };
  if (next.attrs && typeof next.attrs === "object") {
    const rest = { ...next.attrs };
    delete rest.taskId;
    delete rest.done;
    delete rest.isTask;
    next.attrs = Object.keys(rest).length ? rest : undefined;
  }
  if (Array.isArray(next.content)) {
    next.content = next.content.map(stripTaskAttrs);
  }
  return next;
}

function unwrapNestedBlockquotes(blocks: readonly JSONContent[]): JSONContent[] {
  const out: JSONContent[] = [];
  for (const block of blocks) {
    if (!block || typeof block.type !== "string") continue;
    if (block.type === "blockquote" && Array.isArray(block.content)) {
      out.push(...unwrapNestedBlockquotes(block.content));
      continue;
    }
    out.push(stripTaskAttrs(block));
  }
  return out;
}

function plainTextBlocks(text: string): JSONContent[] {
  const normalized = text.replace(/\r\n?/g, "\n").trim();
  if (!normalized) return [];
  return normalized
    .split(/\n{2,}/)
    .map((paragraph) => paragraph.trim())
    .filter(Boolean)
    .map((paragraph) => {
      const lines = paragraph.split("\n");
      const content: JSONContent[] = [];
      lines.forEach((line, index) => {
        if (index > 0) content.push({ type: "hardBreak" });
        if (line) content.push({ type: "text", text: line });
      });
      return {
        type: "paragraph",
        content: content.length ? content : undefined,
      };
    });
}

function hasVisibleContent(blocks: readonly JSONContent[]): boolean {
  for (const block of blocks) {
    if (typeof block.text === "string" && block.text.trim()) return true;
    if (Array.isArray(block.content) && hasVisibleContent(block.content)) {
      return true;
    }
  }
  return false;
}

function sanitizeForBlockquote(
  blocks: readonly JSONContent[],
  fallbackText: string,
): JSONContent[] {
  const unwrapped = unwrapNestedBlockquotes(blocks);
  if (unwrapped.length && hasVisibleContent(unwrapped)) {
    try {
      const node = taskNoteSchema.nodeFromJSON({
        type: "blockquote",
        content: unwrapped,
      });
      node.check();
      const json = node.toJSON() as JSONContent;
      if (Array.isArray(json.content) && json.content.length) {
        return json.content;
      }
    } catch {
      // Fall through to block-by-block filtering.
    }
    const valid: JSONContent[] = [];
    for (const block of unwrapped) {
      try {
        const node = taskNoteSchema.nodeFromJSON({
          type: "blockquote",
          content: [block],
        });
        node.check();
        const json = node.toJSON() as JSONContent;
        if (Array.isArray(json.content)) valid.push(...json.content);
      } catch {
        // Ignore incompatible block types and fall back below if empty.
      }
    }
    if (valid.length && hasVisibleContent(valid)) return valid;
  }
  return plainTextBlocks(fallbackText);
}

function extractCodeText(el: Element): string {
  const lines = el.querySelectorAll('[data-slot="code-block-line"]');
  if (lines.length > 0) {
    return Array.from(lines, (line) => line.textContent ?? "")
      .join("\n")
      .replace(/\n+$/, "");
  }
  return (el.textContent ?? "").replace(/\r\n?/g, "\n").replace(/\n+$/, "");
}

function detectCodeLanguage(el: Element | null): string | null {
  if (!el) return null;
  const dataLang =
    el.getAttribute("data-language") ??
    el.closest("[data-language]")?.getAttribute("data-language");
  if (dataLang && /^[a-z0-9_+-]+$/i.test(dataLang)) return dataLang.toLowerCase();
  const code = el.matches("code") ? el : el.querySelector("code");
  const match = code?.className.match(/language-([a-z0-9_+-]+)/i);
  return match ? match[1].toLowerCase() : null;
}

function normalizeClonedCodeBlocks(container: HTMLElement, doc: Document) {
  const wrappers = Array.from(
    container.querySelectorAll('[data-slot="code-block"], pre'),
  );
  for (const wrapper of wrappers) {
    if (!container.contains(wrapper)) continue;
    if (
      wrapper.tagName === "PRE" &&
      wrapper.closest('[data-slot="code-block"]')
    ) {
      continue;
    }
    const text = extractCodeText(wrapper);
    const language = detectCodeLanguage(wrapper);
    const pre = doc.createElement("pre");
    const code = doc.createElement("code");
    if (language) code.className = `language-${language}`;
    code.textContent = text;
    pre.appendChild(code);
    wrapper.replaceWith(pre);
  }
}

function wrapOrphanTableFragments(container: HTMLElement, doc: Document) {
  const visit = (parent: Element) => {
    const children = Array.from(parent.children);
    let i = 0;
    while (i < children.length) {
      const child = children[i];
      const tag = child.tagName;
      const parentTag = parent.tagName;
      const isOrphanSection =
        (tag === "THEAD" || tag === "TBODY" || tag === "TFOOT") &&
        parentTag !== "TABLE";
      const isOrphanRow =
        tag === "TR" &&
        parentTag !== "TABLE" &&
        parentTag !== "THEAD" &&
        parentTag !== "TBODY" &&
        parentTag !== "TFOOT";
      const isOrphanCell =
        (tag === "TD" || tag === "TH") && parentTag !== "TR";

      if (isOrphanSection || isOrphanRow || isOrphanCell) {
        const group: Element[] = [child];
        let j = i + 1;
        while (j < children.length) {
          const nextTag = children[j].tagName;
          const sameKind = isOrphanSection
            ? nextTag === "THEAD" || nextTag === "TBODY" || nextTag === "TFOOT"
            : isOrphanRow
              ? nextTag === "TR"
              : nextTag === "TD" || nextTag === "TH";
          if (!sameKind) break;
          group.push(children[j]);
          j++;
        }
        const table = doc.createElement("table");
        parent.insertBefore(table, group[0]);
        if (isOrphanSection) {
          for (const el of group) table.appendChild(el);
        } else if (isOrphanRow) {
          const tbody = doc.createElement("tbody");
          for (const el of group) tbody.appendChild(el);
          table.appendChild(tbody);
        } else {
          const tbody = doc.createElement("tbody");
          const tr = doc.createElement("tr");
          for (const el of group) tr.appendChild(el);
          tbody.appendChild(tr);
          table.appendChild(tbody);
        }
        i = j;
        continue;
      }

      if (tag !== "TABLE") {
        visit(child);
      }
      i++;
    }
  };
  visit(container);
}

function collectTableRows(table: Element): {
  rows: ExtractedTableRow[];
  singleNonEmptyCell: Element | null;
} {
  const rowEls = Array.from(table.querySelectorAll("tr")).filter(
    (tr) => tr.closest("table") === table,
  );
  const rows: ExtractedTableRow[] = [];
  let singleNonEmptyCell: Element | null = null;
  let nonEmptyCellCount = 0;

  for (const tr of rowEls) {
    const cellEls = Array.from(tr.children).filter(
      (el) => el.tagName === "TD" || el.tagName === "TH",
    );
    if (!cellEls.length) continue;
    const cells = cellEls.map((el) => el.textContent ?? "");
    const hasContent = cells.some((text) => text.trim().length > 0);
    if (!hasContent) continue;
    for (const cellEl of cellEls) {
      if ((cellEl.textContent ?? "").trim().length > 0) {
        nonEmptyCellCount += 1;
        singleNonEmptyCell = nonEmptyCellCount === 1 ? cellEl : null;
      }
    }
    const isHeader =
      tr.parentElement?.tagName === "THEAD" ||
      cellEls.every((el) => el.tagName === "TH");
    rows.push({ cells, isHeader });
  }

  return {
    rows,
    singleNonEmptyCell:
      rows.length === 1 && nonEmptyCellCount === 1 ? singleNonEmptyCell : null,
  };
}

function unwrapSingleCellTables(container: HTMLElement, doc: Document) {
  const tables = Array.from(container.querySelectorAll("table"));
  for (const table of tables) {
    if (!container.contains(table)) continue;
    const { rows, singleNonEmptyCell } = collectTableRows(table);
    if (!rows.length) {
      table.remove();
      continue;
    }
    if (singleNonEmptyCell) {
      const p = doc.createElement("p");
      while (singleNonEmptyCell.firstChild) {
        p.appendChild(singleNonEmptyCell.firstChild);
      }
      table.replaceWith(p);
    }
  }
}

function normalizeClonedTablesForPrompt(container: HTMLElement, doc: Document) {
  const tables = Array.from(container.querySelectorAll("table"));
  for (const table of tables) {
    if (!container.contains(table)) continue;
    const { rows, singleNonEmptyCell } = collectTableRows(table);
    if (!rows.length) {
      table.remove();
      continue;
    }
    if (singleNonEmptyCell) {
      const p = doc.createElement("p");
      while (singleNonEmptyCell.firstChild) {
        p.appendChild(singleNonEmptyCell.firstChild);
      }
      table.replaceWith(p);
      continue;
    }
    const lines = formatTableRowsAsLines(rows);
    if (!lines.length) {
      table.remove();
      continue;
    }
    const p = doc.createElement("p");
    lines.forEach((line, index) => {
      if (index > 0) p.appendChild(doc.createElement("br"));
      p.appendChild(doc.createTextNode(line));
    });
    table.replaceWith(p);
  }
}

function extractFallbackText(container: HTMLElement, range: Range): string {
  const clone = container.cloneNode(true) as HTMLElement;
  clone.querySelectorAll("br").forEach((br) => br.replaceWith("\n"));
  return (clone.textContent || range.toString()).replace(/\r\n?/g, "\n").trim();
}

function cloneSelectionContainer(range: Range): {
  doc: Document;
  container: HTMLElement;
  enclosingPre: Element | null;
} {
  const doc = range.commonAncestorContainer.ownerDocument ?? document;
  const ancestorEl =
    range.commonAncestorContainer.nodeType === Node.ELEMENT_NODE
      ? (range.commonAncestorContainer as Element)
      : range.commonAncestorContainer.parentElement;

  const enclosingPre =
    ancestorEl?.closest('pre, [data-slot="code-block"]') ?? null;
  const container = doc.createElement("div");
  const fragment = range.cloneContents();
  if (enclosingPre) {
    container.appendChild(fragment);
    container
      .querySelectorAll(STRIPPED_SELECTION_SELECTOR)
      .forEach((node) => node.remove());
    return { doc, container, enclosingPre };
  }

  const enclosingInlineCode = ancestorEl?.closest("code");
  if (enclosingInlineCode && !enclosingInlineCode.closest("pre")) {
    const code = doc.createElement("code");
    code.appendChild(fragment);
    container.appendChild(code);
  } else {
    container.appendChild(fragment);
  }

  container
    .querySelectorAll(STRIPPED_SELECTION_SELECTOR)
    .forEach((node) => node.remove());
  normalizeClonedCodeBlocks(container, doc);
  wrapOrphanTableFragments(container, doc);
  return { doc, container, enclosingPre: null };
}

export function markdownToClipBlocks(markdown: string): JSONContent[] {
  const trimmed = markdown.trim();
  if (!trimmed) return [];
  const parsed = parseTaskMarkdown(trimmed);
  const blocks = Array.isArray(parsed.content) ? parsed.content : [];
  return sanitizeForBlockquote(blocks, trimmed);
}

export function selectionRangeToClipBlocks(range: Range): {
  blocks: JSONContent[];
  previewText: string;
} {
  const { doc, container, enclosingPre } = cloneSelectionContainer(range);
  if (enclosingPre) {
    const codeText = extractCodeText(container);
    const fallback = range.toString().replace(/\r\n?/g, "\n");
    const text = codeText || fallback;
    if (!text.trim()) return { blocks: [], previewText: "" };
    const language = detectCodeLanguage(enclosingPre);
    return {
      blocks: [
        {
          type: "codeBlock",
          ...(language ? { attrs: { language } } : {}),
          content: [{ type: "text", text }],
        },
      ],
      previewText: text.trim(),
    };
  }

  unwrapSingleCellTables(container, doc);

  const rawText = extractFallbackText(container, range);
  if (!rawText) return { blocks: [], previewText: "" };

  try {
    const parsed = ProseMirrorDOMParser.fromSchema(taskNoteSchema).parse(
      container,
    );
    const json = parsed.toJSON() as JSONContent;
    const blocks = Array.isArray(json.content) ? json.content : [];
    const safeBlocks = sanitizeForBlockquote(blocks, rawText);
    return {
      blocks: safeBlocks,
      previewText: rawText,
    };
  } catch {
    return {
      blocks: plainTextBlocks(rawText),
      previewText: rawText,
    };
  }
}

export function buildSelectionQuoteContent(range: Range): JSONContent[] {
  const { doc, container, enclosingPre } = cloneSelectionContainer(range);
  if (enclosingPre) {
    const codeText = extractCodeText(container);
    const fallback = range.toString().replace(/\r\n?/g, "\n");
    const text = codeText || fallback;
    if (!text.trim()) return [];
    const language = detectCodeLanguage(enclosingPre);
    return wrapAsReplyQuote(
      [
        {
          type: "codeBlock",
          ...(language ? { attrs: { language } } : {}),
          content: [{ type: "text", text }],
        },
      ],
      text,
    );
  }

  normalizeClonedTablesForPrompt(container, doc);

  const rawText = extractFallbackText(container, range);
  if (!rawText) return [];

  try {
    const parsed = ProseMirrorDOMParser.fromSchema(promptQuoteSchema).parse(
      container,
    );
    const json = parsed.toJSON() as JSONContent;
    const blocks = Array.isArray(json.content) ? json.content : [];
    return wrapAsReplyQuote(blocks, rawText);
  } catch {
    return wrapAsReplyQuote([], rawText);
  }
}

export function buildMessageClip(
  conversation: ConversationLinkAttrs,
  message: MessageQuote,
): NoteClipPayload | null {
  const text = message.text.trim();
  if (!text) return null;
  const blocks = markdownToClipBlocks(text);
  if (!blocks.length) return null;
  const role = message.role === "user" ? "user" : "assistant";
  return {
    conversation: {
      ...conversation,
      runId: message.runId,
      role,
    },
    blocks,
    previewText: text,
    dateLabel: formatClipDate(),
  };
}

export function buildSelectionClip(
  conversation: ConversationLinkAttrs,
  messageElement: Element,
  range: Range,
  runId: string,
  role: "user" | "assistant",
): NoteClipPayload | null {
  const { blocks, previewText } = selectionRangeToClipBlocks(range);
  if (!blocks.length || !previewText) return null;
  const anchor = extractSelectionAnchor(
    messageElement,
    range,
    role,
    MAX_CLIP_QUOTE_CHARS,
    MAX_CLIP_CONTEXT_CHARS,
  );
  return {
    conversation: {
      ...conversation,
      runId,
      role,
      ...(anchor?.quote ? { quote: anchor.quote } : {}),
      ...(anchor?.prefix ? { prefix: anchor.prefix } : {}),
      ...(anchor?.suffix ? { suffix: anchor.suffix } : {}),
    },
    blocks,
    previewText: anchor?.quote || previewText,
    dateLabel: formatClipDate(),
  };
}
