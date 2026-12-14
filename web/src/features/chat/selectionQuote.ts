import { getSchema, type JSONContent } from "@tiptap/core";
import { promptExtensions } from "./prompt.ts";

export const promptQuoteSchema = getSchema(promptExtensions);

export type ExtractedTableRow = {
  cells: readonly string[];
  isHeader: boolean;
};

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

function hasVisibleContent(blocks: readonly JSONContent[]): boolean {
  for (const block of blocks) {
    if (typeof block.text === "string" && block.text.trim()) return true;
    if (Array.isArray(block.content) && hasVisibleContent(block.content)) {
      return true;
    }
  }
  return false;
}

export function plainTextQuoteBlocks(text: string): JSONContent[] {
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

function normalizeTableCellText(cell: string): string {
  return cell.replace(/\s+/g, " ").trim().replace(/\|/g, "\\|");
}

export function formatTableRowsAsLines(
  rawRows: readonly ExtractedTableRow[],
): string[] {
  const rows = rawRows
    .map((row) => ({
      isHeader: row.isHeader,
      cells: row.cells.map(normalizeTableCellText),
    }))
    .filter((row) => row.cells.some((cell) => cell.length > 0));

  if (!rows.length) return [];

  if (rows.length === 1) {
    const nonEmpty = rows[0].cells.filter((cell) => cell.length > 0);
    if (nonEmpty.length === 1) {
      return [nonEmpty[0].replace(/\\\|/g, "|")];
    }
  }

  const maxCols = rows.reduce((max, row) => Math.max(max, row.cells.length), 0);
  if (maxCols <= 1) {
    return rows
      .map((row) => (row.cells[0] ?? "").replace(/\\\|/g, "|"))
      .filter(Boolean);
  }

  const formatRow = (cells: readonly string[]) => {
    const padded = Array.from({ length: maxCols }, (_, i) => cells[i] ?? "");
    return `| ${padded.join(" | ")} |`;
  };

  const lines: string[] = [];
  rows.forEach((row, index) => {
    lines.push(formatRow(row.cells));
    if (index === 0 && row.isHeader && rows.length > 1) {
      lines.push(`| ${Array.from({ length: maxCols }, () => "---").join(" | ")} |`);
    }
  });
  return lines;
}

export function sanitizePromptBlockquoteBlocks(
  blocks: readonly JSONContent[],
  fallbackText: string,
): JSONContent[] {
  const unwrapped = unwrapNestedBlockquotes(blocks);
  if (unwrapped.length && hasVisibleContent(unwrapped)) {
    try {
      const node = promptQuoteSchema.nodeFromJSON({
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
        const node = promptQuoteSchema.nodeFromJSON({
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
  return plainTextQuoteBlocks(fallbackText);
}

export function wrapAsReplyQuote(
  blocks: readonly JSONContent[],
  fallbackText: string,
): JSONContent[] {
  const safeBlocks = sanitizePromptBlockquoteBlocks(blocks, fallbackText);
  if (!safeBlocks.length) return [];
  return [{ type: "blockquote", content: safeBlocks }, { type: "paragraph" }];
}

export function resolveSelectionToolbarActions(options: {
  hasClipTarget: boolean;
  canWriteNotes: boolean;
  hasComposerTarget: boolean;
  canReply: boolean;
}): { canQuote: boolean; canClip: boolean } {
  return {
    canQuote: Boolean(options.hasComposerTarget && options.canReply),
    canClip: Boolean(options.hasClipTarget && options.canWriteNotes),
  };
}

export function clampToolbarX(
  centerX: number,
  halfWidth: number,
  viewportW: number,
  margin = 12,
): number {
  const minX = margin + halfWidth;
  const maxX = viewportW - margin - halfWidth;
  if (minX > maxX) return viewportW / 2;
  return Math.max(minX, Math.min(maxX, centerX));
}
