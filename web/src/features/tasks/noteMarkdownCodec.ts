import type { JSONContent } from "@tiptap/core";
import type {
  AlignType,
  BlockContent,
  Definition,
  Heading,
  ListItem,
  Paragraph,
  PhrasingContent,
  Root,
  RootContent,
  TableCell,
  TableRow,
} from "mdast";
import remarkGfm from "remark-gfm";
import remarkParse from "remark-parse";
import remarkStringify from "remark-stringify";
import { unified } from "unified";
import {
  formatConversationSessionHref,
  parseConversationSessionHref,
} from "./noteConversationLink.ts";

export const noteAlignments = ["left", "center", "right"] as const;
export type NoteAlignment = (typeof noteAlignments)[number];

export const calloutKinds = [
  "note",
  "tip",
  "important",
  "warning",
  "caution",
] as const;
export type CalloutKind = (typeof calloutKinds)[number];

const uuidPattern =
  /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;
const assetPathPattern = /^\.assets\/[a-f0-9]{64}$/;
const taskCommentExactPattern =
  /^<!--\s*lever:task=([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})\s*-->$/i;
const taskCommentInlinePattern =
  /\s*<!--\s*lever:task=([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})\s*-->/i;
const htmlCommentSplitPattern = /(<!--[\s\S]*?-->)/g;
const brHtmlPattern = /^<br\s*\/?>$/i;
const alertTagStartPattern =
  /^\[!(NOTE|TIP|IMPORTANT|WARNING|CAUTION)\](?:[ \t]*\n|[ \t]*$)/i;

const mdParser = unified()
  .use(remarkParse)
  .use(remarkGfm, { singleTilde: false });

const mdSerializer = unified()
  .use(remarkGfm, { singleTilde: false })
  .use(remarkStringify, {
    bullet: "-",
    emphasis: "*",
    strong: "*",
    fences: true,
    rule: "-",
    listItemIndent: "one",
    incrementListMarker: true,
    handlers: {
      root(node, _parent, state, info) {
        // Refine overly broad unsafe rules for this fresh serialize pass:
        // 1. With singleTilde: false, only consecutive `~~` needs escaping,
        //    never single `~` in ranges (`10~20`) or paths (`iCloud~md~obsidian`).
        // 2. Only escape `&` when it actually forms an HTML character reference
        //    (`&name;` / `&#123;`), never query params (`?run=...&role=assistant`).
        state.unsafe = state.unsafe.map((rule) => {
          if (rule.character === "~" && !rule.after && !rule.before) {
            return { ...rule, after: "~" };
          }
          if (rule.character === "&" && rule.after === "[#A-Za-z]") {
            return {
              ...rule,
              after: "(?:#\\d+|#x[0-9A-Fa-f]+|[A-Za-z][A-Za-z0-9]*);",
            };
          }
          return rule;
        });
        return state.containerFlow(node, info);
      },
    },
  });

export function normalizeCalloutKind(value: unknown): CalloutKind {
  if (typeof value === "string") {
    const lower = value.toLowerCase();
    if ((calloutKinds as readonly string[]).includes(lower)) {
      return lower as CalloutKind;
    }
  }
  return "note";
}

export function parseImageAltLayout(rawAlt: string): {
  name: string;
  width: number | null;
  align: NoteAlignment;
} {
  const parts = rawAlt.split("|");
  let align: NoteAlignment = "left";
  let width: number | null = null;
  let end = parts.length;

  if (end > 1) {
    const last = parts[end - 1].trim().toLowerCase();
    if (last === "left" || last === "center" || last === "right") {
      align = last;
      end--;
    }
  }
  if (end > 1) {
    const maybeWidth = parts[end - 1].trim();
    if (/^\d+$/.test(maybeWidth)) {
      const parsed = Number.parseInt(maybeWidth, 10);
      if (Number.isSafeInteger(parsed) && parsed > 0) {
        width = parsed;
        end--;
      }
    }
  }
  return {
    name: parts.slice(0, end).join("|"),
    width,
    align,
  };
}

export function formatImageAltLayout(
  name: string,
  width?: number | null,
  align?: NoteAlignment | string | null,
): string {
  const safeName = name.replace(/\|/g, "-");
  const normalizedWidth =
    typeof width === "number" && Number.isSafeInteger(width) && width > 0
      ? width
      : null;
  const normalizedAlign: NoteAlignment =
    align === "center" || align === "right" ? align : "left";

  const segments = [safeName];
  if (normalizedWidth !== null) segments.push(String(normalizedWidth));
  if (normalizedAlign !== "left") segments.push(normalizedAlign);
  return segments.join("|");
}

function parseCodeMeta(meta: string | null | undefined): {
  caption?: string;
  wrap: boolean;
} {
  if (!meta) return { wrap: false };
  let remaining = meta.trim();
  let caption: string | undefined;
  const titleMatch = /(?:^|\s)title="((?:\\.|[^"\\])*)"(?=\s|$)/.exec(
    remaining,
  );
  if (titleMatch) {
    caption = titleMatch[1].replace(/\\(["\\])/g, "$1");
    remaining =
      remaining.slice(0, titleMatch.index) +
      remaining.slice(titleMatch.index + titleMatch[0].length);
  }
  const wrap = /(?:^|\s)wrap(?=\s|$)/.test(remaining);
  return { ...(caption ? { caption } : {}), wrap };
}

function formatCodeMeta(attrs?: Record<string, unknown>): string | null {
  const parts: string[] = [];
  const caption =
    typeof attrs?.caption === "string" ? attrs.caption.trim() : "";
  if (caption) {
    const escaped = caption
      .replace(/[\r\n]+/g, " ")
      .replace(/[\\"]/g, "\\$&");
    parts.push(`title="${escaped}"`);
  }
  if (attrs?.wrap === true) {
    parts.push("wrap");
  }
  return parts.length ? parts.join(" ") : null;
}

function normalizeLineEndings(value: string): string {
  return value.includes("\r")
    ? value.replace(/\r\n/g, "\n").replace(/\r/g, "\n")
    : value;
}

type TipTapMark = NonNullable<JSONContent["marks"]>[number];

function appendMark(marks: TipTapMark[], mark: TipTapMark): TipTapMark[] {
  if (marks.some((item) => item.type === mark.type)) return marks;
  return [...marks, mark];
}

function plainTextFromPhrasing(nodes: readonly PhrasingContent[]): string {
  let out = "";
  for (const node of nodes) {
    switch (node.type) {
      case "text":
      case "inlineCode":
        out += node.value;
        break;
      case "break":
        out += " ";
        break;
      case "image":
      case "imageReference":
        out += node.alt ?? "";
        break;
      case "footnoteReference":
        out += `[^${node.label || node.identifier}]`;
        break;
      case "strong":
      case "emphasis":
      case "delete":
      case "link":
      case "linkReference":
        out += plainTextFromPhrasing(node.children);
        break;
      default:
        break;
    }
  }
  return out;
}

interface DefinitionContext {
  definitions: Map<string, Definition>;
  usedDefinitions: Set<string>;
}

function collectDefinitions(
  nodes: readonly RootContent[],
  definitions = new Map<string, Definition>(),
): Map<string, Definition> {
  for (const node of nodes) {
    if (node.type === "definition") {
      const id = node.identifier.toLowerCase();
      if (!definitions.has(id)) {
        definitions.set(id, node);
      }
      continue;
    }
    if ("children" in node && Array.isArray(node.children)) {
      collectDefinitions(node.children as readonly RootContent[], definitions);
    }
  }
  return definitions;
}

function formatReferenceLinkFallback(
  labelText: string,
  refLabel: string,
  referenceType: "shortcut" | "collapsed" | "full",
): string {
  if (referenceType === "shortcut") return `[${labelText}]`;
  if (referenceType === "collapsed") return `[${labelText}][]`;
  return `[${labelText}][${refLabel}]`;
}

function mdastLinkToTipTap(
  href: string,
  title: string | null | undefined,
  children: readonly PhrasingContent[],
  marks: TipTapMark[],
  ctx?: DefinitionContext,
): { content: JSONContent[]; taskId?: string } {
  if (href.startsWith("lever-agent:")) {
    const agentId = href.slice("lever-agent:".length).trim();
    const label = plainTextFromPhrasing(children).replace(/^@/, "").trim();
    if (agentId && label) {
      return {
        content: [{ type: "agentMention", attrs: { agentId, label } }],
      };
    }
  }
  if (href.startsWith("lever-note:")) {
    const id = href.slice("lever-note:".length).trim();
    const label = plainTextFromPhrasing(children).replace(/^@/, "").trim();
    if (uuidPattern.test(id)) {
      return {
        content: [
          {
            type: "noteLink",
            attrs: { id: id.toLowerCase(), label: label || id },
          },
        ],
      };
    }
  }
  const parsedSession = parseConversationSessionHref(href);
  if (parsedSession) {
    const label = plainTextFromPhrasing(children).replace(/^@/, "").trim();
    return {
      content: [
        {
          type: "conversationLink",
          attrs: {
            id: parsedSession.id.toLowerCase(),
            chatId: "",
            kind: "topic",
            label,
            agentId: "",
            ...(parsedSession.runId ? { runId: parsedSession.runId } : {}),
            ...(parsedSession.role ? { role: parsedSession.role } : {}),
          },
        },
      ],
    };
  }
  const linkMarks = appendMark(marks, {
    type: "link",
    attrs: {
      href,
      ...(title ? { title } : {}),
    },
  });
  return mdastPhrasingToTipTap(children, linkMarks, ctx);
}

function sameMarks(
  a: readonly TipTapMark[] | undefined,
  b: readonly TipTapMark[] | undefined,
): boolean {
  const lenA = a?.length ?? 0;
  const lenB = b?.length ?? 0;
  if (lenA !== lenB) return false;
  if (lenA === 0) return true;
  return JSON.stringify(a) === JSON.stringify(b);
}

function mdastPhrasingToTipTap(
  nodes: readonly PhrasingContent[],
  marks: TipTapMark[] = [],
  ctx?: DefinitionContext,
): { content: JSONContent[]; taskId?: string } {
  const content: JSONContent[] = [];
  let taskId: string | undefined;

  const pushText = (text: string, nodeMarks: TipTapMark[]) => {
    if (!text) return;
    const last = content.at(-1);
    if (last?.type === "text" && sameMarks(last.marks, nodeMarks)) {
      last.text = `${last.text ?? ""}${text}`;
      return;
    }
    content.push({
      type: "text",
      text,
      ...(nodeMarks.length ? { marks: nodeMarks } : {}),
    });
  };

  for (let i = 0; i < nodes.length; i++) {
    const node = nodes[i];
    switch (node.type) {
      case "text": {
        let value = node.value;
        if (!taskId) {
          const match = taskCommentInlinePattern.exec(value);
          if (match) {
            taskId = match[1].toLowerCase();
            value =
              value.slice(0, match.index) +
              value.slice(match.index + match[0].length);
          }
        }
        // Preserve soft line breaks inside paragraphs as hardBreak only if explicit;
        // standard Markdown soft line breaks inside a paragraph stay spaces/newlines.
        pushText(value, marks);
        break;
      }
      case "html": {
        const trimmed = node.value.trim();
        const taskMatch = taskCommentExactPattern.exec(trimmed);
        if (taskMatch) {
          if (!taskId) taskId = taskMatch[1].toLowerCase();
          // Trim a single space separating the task text from the trailing comment.
          const last = content.at(-1);
          if (last?.type === "text" && typeof last.text === "string") {
            if (last.text === " ") content.pop();
            else if (last.text.endsWith(" ")) {
              last.text = last.text.slice(0, -1);
            }
          }
          break;
        }
        if (brHtmlPattern.test(trimmed)) {
          content.push({ type: "hardBreak" });
          break;
        }
        // Keep unrecognized inline HTML as literal text rather than dropping it silently.
        if (node.value) {
          pushText(node.value, marks);
        }
        break;
      }
      case "break":
        content.push({ type: "hardBreak" });
        break;
      case "inlineCode":
        pushText(node.value, appendMark(marks, { type: "code" }));
        break;
      case "strong": {
        const inner = mdastPhrasingToTipTap(
          node.children,
          appendMark(marks, { type: "bold" }),
          ctx,
        );
        content.push(...inner.content);
        if (!taskId && inner.taskId) taskId = inner.taskId;
        break;
      }
      case "emphasis": {
        const inner = mdastPhrasingToTipTap(
          node.children,
          appendMark(marks, { type: "italic" }),
          ctx,
        );
        content.push(...inner.content);
        if (!taskId && inner.taskId) taskId = inner.taskId;
        break;
      }
      case "delete": {
        const inner = mdastPhrasingToTipTap(
          node.children,
          appendMark(marks, { type: "strike" }),
          ctx,
        );
        content.push(...inner.content);
        if (!taskId && inner.taskId) taskId = inner.taskId;
        break;
      }
      case "image":
        content.push({
          type: "markdownImage",
          attrs: {
            src: node.url || "",
            alt: node.alt ?? "",
            title: node.title ?? null,
          },
          ...(marks.length ? { marks } : {}),
        });
        break;
      case "imageReference": {
        const id = node.identifier.toLowerCase();
        const def = ctx?.definitions.get(id);
        if (def) {
          ctx?.usedDefinitions.add(id);
          content.push({
            type: "markdownImage",
            attrs: {
              src: def.url || "",
              alt: node.alt ?? "",
              title: def.title ?? null,
            },
            ...(marks.length ? { marks } : {}),
          });
        } else {
          const refLabel = node.label || node.identifier;
          pushText(
            "!" +
              formatReferenceLinkFallback(
                node.alt ?? "",
                refLabel,
                node.referenceType,
              ),
            marks,
          );
        }
        break;
      }
      case "link": {
        const inner = mdastLinkToTipTap(
          node.url || "",
          node.title,
          node.children,
          marks,
          ctx,
        );
        content.push(...inner.content);
        if (!taskId && inner.taskId) taskId = inner.taskId;
        break;
      }
      case "linkReference": {
        const id = node.identifier.toLowerCase();
        const def = ctx?.definitions.get(id);
        if (def) {
          ctx?.usedDefinitions.add(id);
          const inner = mdastLinkToTipTap(
            def.url || "",
            def.title,
            node.children,
            marks,
            ctx,
          );
          content.push(...inner.content);
          if (!taskId && inner.taskId) taskId = inner.taskId;
        } else {
          const labelText = plainTextFromPhrasing(node.children);
          const refLabel = node.label || node.identifier;
          pushText(
            formatReferenceLinkFallback(labelText, refLabel, node.referenceType),
            marks,
          );
        }
        break;
      }
      case "footnoteReference":
        pushText(`[^${node.label || node.identifier}]`, marks);
        break;
      default:
        break;
    }
  }

  return { content, taskId };
}

function tryParagraphAsSpecialBlock(
  paragraph: Paragraph,
  ctx?: DefinitionContext,
): JSONContent | null {
  if (paragraph.children.length !== 1) return null;
  const only = paragraph.children[0];

  if (only.type === "image" && assetPathPattern.test(only.url)) {
    const { name, width, align } = parseImageAltLayout(only.alt ?? "");
    return {
      type: "noteAsset",
      attrs: {
        path: only.url,
        name: name || "image.png",
        image: true,
        width,
        align,
        caption: only.title ?? "",
      },
    };
  }

  if (only.type === "imageReference") {
    const id = only.identifier.toLowerCase();
    const def = ctx?.definitions.get(id);
    if (def && assetPathPattern.test(def.url)) {
      ctx?.usedDefinitions.add(id);
      const { name, width, align } = parseImageAltLayout(only.alt ?? "");
      return {
        type: "noteAsset",
        attrs: {
          path: def.url,
          name: name || "image.png",
          image: true,
          width,
          align,
          caption: def.title ?? "",
        },
      };
    }
  }

  if (only.type === "link" && assetPathPattern.test(only.url)) {
    if (
      only.children.length === 1 &&
      only.children[0].type === "image" &&
      assetPathPattern.test(only.children[0].url)
    ) {
      const preview = only.children[0];
      return {
        type: "noteWhiteboard",
        attrs: {
          engine: "drawnix",
          title: preview.alt || "Whiteboard",
          scenePath: only.url,
          previewPath: preview.url,
        },
      };
    }
    const label = plainTextFromPhrasing(only.children);
    if (label.endsWith(".drawnix")) {
      return {
        type: "noteWhiteboard",
        attrs: {
          engine: "drawnix",
          title: label.slice(0, -".drawnix".length),
          scenePath: only.url,
          previewPath: "",
        },
      };
    }
    return {
      type: "noteAsset",
      attrs: {
        path: only.url,
        name: label || only.url,
        image: false,
        width: null,
        align: "left",
        caption: "",
      },
    };
  }

  return null;
}

function parseAlertPrefix(
  firstChild: RootContent | undefined,
): { kind: CalloutKind; remainingFirstParagraph?: Paragraph } | null {
  if (!firstChild || firstChild.type !== "paragraph" || !firstChild.children.length)
    return null;
  const lead = firstChild.children[0];
  if (lead.type !== "text") return null;

  // Case 1: `[!NOTE]\nRest of text` or `[!NOTE]` as the whole first text node.
  const match = alertTagStartPattern.exec(lead.value);
  if (match) {
    const kind = normalizeCalloutKind(match[1]);
    const restText = lead.value.slice(match[0].length);
    const restChildren: PhrasingContent[] = [];
    if (restText) {
      restChildren.push({ type: "text", value: restText });
    }
    const tail = firstChild.children.slice(1);
    if (!restText && tail[0]?.type === "break") {
      restChildren.push(...tail.slice(1));
    } else {
      restChildren.push(...tail);
    }
    return {
      kind,
      remainingFirstParagraph: restChildren.length
        ? { type: "paragraph", children: restChildren }
        : undefined,
    };
  }
  return null;
}

function mdastBlocksToTipTap(
  nodes: readonly RootContent[],
  ctx?: DefinitionContext,
): JSONContent[] {
  const out: JSONContent[] = [];

  for (const node of nodes) {
    switch (node.type) {
      case "paragraph": {
        const special = tryParagraphAsSpecialBlock(node, ctx);
        if (special) {
          out.push(special);
          break;
        }
        const { content, taskId } = mdastPhrasingToTipTap(
          node.children,
          [],
          ctx,
        );
        const attrs = taskId
          ? { isTask: true, taskId, done: false }
          : undefined;
        out.push({
          type: "paragraph",
          ...(attrs ? { attrs } : {}),
          ...(content.length ? { content } : {}),
        });
        break;
      }
      case "heading": {
        const { content } = mdastPhrasingToTipTap(node.children, [], ctx);
        out.push({
          type: "heading",
          attrs: { level: Math.min(6, Math.max(1, node.depth)) },
          ...(content.length ? { content } : {}),
        });
        break;
      }
      case "blockquote": {
        const alert = parseAlertPrefix(node.children[0]);
        if (alert) {
          const restNodes: RootContent[] = [];
          if (alert.remainingFirstParagraph) {
            restNodes.push(alert.remainingFirstParagraph);
          }
          restNodes.push(...node.children.slice(1));
          const inner = mdastBlocksToTipTap(restNodes, ctx);
          out.push({
            type: "callout",
            attrs: { kind: alert.kind },
            content: inner.length ? inner : [{ type: "paragraph" }],
          });
          break;
        }
        const inner = mdastBlocksToTipTap(node.children, ctx);
        out.push({
          type: "blockquote",
          content: inner.length ? inner : [{ type: "paragraph" }],
        });
        break;
      }
      case "code": {
        const meta = parseCodeMeta(node.meta);
        out.push({
          type: "codeBlock",
          attrs: {
            language: node.lang || null,
            ...(meta.caption ? { caption: meta.caption } : {}),
            ...(meta.wrap ? { wrap: true } : {}),
          },
          ...(node.value ? { content: [{ type: "text", text: node.value }] } : {}),
        });
        break;
      }
      case "thematicBreak":
        out.push({ type: "horizontalRule" });
        break;
      case "list": {
        const items: JSONContent[] = node.children.map((item) => {
          const itemBlocks = mdastBlocksToTipTap(item.children, ctx);
          if (!itemBlocks.length) {
            itemBlocks.push({ type: "paragraph" });
          }
          if (typeof item.checked === "boolean") {
            const first = itemBlocks[0];
            if (first?.type === "paragraph") {
              first.attrs = {
                ...(first.attrs ?? {}),
                isTask: true,
                done: item.checked,
              };
            } else {
              itemBlocks.unshift({
                type: "paragraph",
                attrs: { isTask: true, done: item.checked },
              });
            }
          }
          return { type: "listItem", content: itemBlocks };
        });
        if (node.ordered) {
          out.push({
            type: "orderedList",
            attrs: { start: node.start ?? 1 },
            content: items,
          });
        } else {
          out.push({
            type: "bulletList",
            content: items,
          });
        }
        break;
      }
      case "table": {
        const aligns = node.align ?? [];
        const rows: JSONContent[] = node.children.map((row, rowIndex) => {
          const cellType = rowIndex === 0 ? "tableHeader" : "tableCell";
          const cells: JSONContent[] = row.children.map((cell, colIndex) => {
            const { content } = mdastPhrasingToTipTap(cell.children, [], ctx);
            const align = aligns[colIndex] ?? null;
            return {
              type: cellType,
              attrs: {
                colspan: 1,
                rowspan: 1,
                colwidth: null,
                ...(align ? { align } : {}),
              },
              content: [
                {
                  type: "paragraph",
                  ...(content.length ? { content } : {}),
                },
              ],
            };
          });
          return { type: "tableRow", content: cells };
        });
        if (rows.length) {
          out.push({ type: "table", content: rows });
        }
        break;
      }
      case "html": {
        const trimmed = node.value.trim();
        if (!trimmed) break;
        out.push({
          type: "paragraph",
          content: [{ type: "text", text: node.value }],
        });
        break;
      }
      case "footnoteDefinition": {
        const label = `[^${node.label || node.identifier}]:`;
        const inner = mdastBlocksToTipTap(node.children, ctx);
        if (!inner.length) {
          out.push({
            type: "paragraph",
            content: [{ type: "text", text: label }],
          });
        } else if (inner[0].type === "paragraph") {
          const first = inner[0];
          const existing = [...(first.content ?? [])];
          if (
            existing[0]?.type === "text" &&
            !(existing[0].marks && existing[0].marks.length > 0)
          ) {
            existing[0] = {
              ...existing[0],
              text: `${label} ${existing[0].text ?? ""}`,
            };
          } else {
            existing.unshift({
              type: "text",
              text: existing.length ? `${label} ` : label,
            });
          }
          out.push({
            ...first,
            content: existing,
          });
          out.push(...inner.slice(1));
        } else {
          out.push({
            type: "paragraph",
            content: [{ type: "text", text: label }],
          });
          out.push(...inner);
        }
        break;
      }
      case "definition":
        // Resolved references are inlined into links/images; unreferenced definitions
        // are appended below after full tree traversal so none are silently dropped.
        break;
      default:
        break;
    }
  }

  return out;
}

function appendUnreferencedDefinitions(
  blocks: JSONContent[],
  ctx: DefinitionContext,
) {
  for (const [id, def] of ctx.definitions) {
    if (ctx.usedDefinitions.has(id)) continue;
    const label = def.label || def.identifier;
    if (/^https?:\/\//i.test(def.url)) {
      blocks.push({
        type: "paragraph",
        content: [
          { type: "text", text: `[${label}]: ` },
          {
            type: "text",
            text: def.url,
            marks: [
              {
                type: "link",
                attrs: {
                  href: def.url,
                  ...(def.title ? { title: def.title } : {}),
                },
              },
            ],
          },
        ],
      });
    } else {
      const title = def.title ? ` "${def.title}"` : "";
      blocks.push({
        type: "paragraph",
        content: [{ type: "text", text: `[${label}]: ${def.url}${title}` }],
      });
    }
  }
}

export function markdownToNoteDoc(source: string): JSONContent {
  const normalized = normalizeLineEndings(source);
  if (!normalized.trim()) {
    return { type: "doc", content: [{ type: "paragraph" }] };
  }
  const tree = mdParser.parse(normalized) as Root;
  const ctx: DefinitionContext = {
    definitions: collectDefinitions(tree.children),
    usedDefinitions: new Set<string>(),
  };
  const content = mdastBlocksToTipTap(tree.children, ctx);
  appendUnreferencedDefinitions(content, ctx);
  return {
    type: "doc",
    content: content.length ? content : [{ type: "paragraph" }],
  };
}

function wrapWithMarks(
  leaf: PhrasingContent,
  marks: readonly TipTapMark[] | undefined,
): PhrasingContent {
  if (!marks || !marks.length) return leaf;
  // Apply innermost-to-outermost: code (handled before call) -> delete -> italic -> bold -> link.
  const order = (type: string) => {
    switch (type) {
      case "strike":
        return 1;
      case "italic":
        return 2;
      case "bold":
        return 3;
      case "link":
        return 4;
      default:
        return 0;
    }
  };
  const sorted = [...marks].sort((a, b) => order(a.type) - order(b.type));
  let current: PhrasingContent = leaf;
  for (const mark of sorted) {
    switch (mark.type) {
      case "bold":
        current = { type: "strong", children: [current] };
        break;
      case "italic":
        current = { type: "emphasis", children: [current] };
        break;
      case "strike":
        current = { type: "delete", children: [current] };
        break;
      case "link": {
        const href = String(mark.attrs?.href ?? "");
        const title =
          typeof mark.attrs?.title === "string" ? mark.attrs.title : null;
        if (href) {
          current = { type: "link", url: href, title, children: [current] };
        }
        break;
      }
      default:
        break;
    }
  }
  return current;
}

function tipTapInlineToMdast(
  nodes: readonly JSONContent[] | undefined,
  inTableCell = false,
): PhrasingContent[] {
  if (!nodes || !nodes.length) return [];
  const out: PhrasingContent[] = [];

  for (const node of nodes) {
    switch (node.type) {
      case "text": {
        const text = node.text ?? "";
        if (!text) break;
        const marks = node.marks ?? [];
        const hasCode = marks.some((m) => m.type === "code");
        const restMarks = marks.filter((m) => m.type !== "code");
        if (!hasCode && restMarks.length === 0 && text.includes("<!--")) {
          const parts = text.split(htmlCommentSplitPattern);
          for (const part of parts) {
            if (!part) continue;
            if (
              part.startsWith("<!--") &&
              part.endsWith("-->") &&
              !taskCommentExactPattern.test(part.trim())
            ) {
              out.push({ type: "html", value: part });
            } else {
              out.push({ type: "text", value: part });
            }
          }
          break;
        }
        const leaf: PhrasingContent = hasCode
          ? { type: "inlineCode", value: text }
          : { type: "text", value: text };
        out.push(wrapWithMarks(leaf, restMarks));
        break;
      }
      case "hardBreak":
        out.push(
          inTableCell
            ? { type: "html", value: "<br>" }
            : { type: "break" },
        );
        break;
      case "agentMention": {
        const agentId = String(node.attrs?.agentId ?? "").trim();
        const label = String(node.attrs?.label ?? "").trim();
        if (agentId && label) {
          out.push({
            type: "link",
            url: `lever-agent:${agentId}`,
            title: null,
            children: [{ type: "text", value: `@${label}` }],
          });
        } else if (label) {
          out.push({ type: "text", value: `@${label}` });
        }
        break;
      }
      case "noteLink": {
        const id = String(node.attrs?.id ?? "").trim();
        const label = String(node.attrs?.label ?? "").trim();
        if (id) {
          out.push({
            type: "link",
            url: `lever-note:${id}`,
            title: null,
            children: [{ type: "text", value: `@${label || id}` }],
          });
        }
        break;
      }
      case "conversationLink": {
        const href = formatConversationSessionHref(node.attrs ?? {});
        const label = String(node.attrs?.label ?? "").trim();
        out.push({
          type: "link",
          url: href,
          title: null,
          children: [{ type: "text", value: `@${label}` }],
        });
        break;
      }
      case "markdownImage": {
        const src = String(node.attrs?.src ?? "");
        const alt = String(node.attrs?.alt ?? "");
        const title =
          typeof node.attrs?.title === "string" ? node.attrs.title : null;
        const img: PhrasingContent = { type: "image", url: src, alt, title };
        out.push(wrapWithMarks(img, node.marks));
        break;
      }
      default:
        break;
    }
  }

  return out;
}

function appendTaskComment(
  children: PhrasingContent[],
  taskId: string | null | undefined,
): PhrasingContent[] {
  if (!taskId || !uuidPattern.test(taskId)) return children;
  const out = [...children];
  const last = out.at(-1);
  const needsSpace =
    out.length > 0 &&
    !(last?.type === "text" && /\s$/.test(last.value));
  if (needsSpace) {
    out.push({ type: "text", value: " " });
  }
  out.push({ type: "html", value: `<!-- lever:task=${taskId} -->` });
  return out;
}

function isTaskParagraph(node: JSONContent | undefined): boolean {
  return (
    node?.type === "paragraph" &&
    Boolean(node.attrs?.isTask || node.attrs?.taskId)
  );
}

function paragraphToMdast(
  node: JSONContent,
  includeTaskComment = true,
): Paragraph {
  const inline = tipTapInlineToMdast(node.content);
  const children = includeTaskComment
    ? appendTaskComment(
        inline,
        typeof node.attrs?.taskId === "string" ? node.attrs.taskId : null,
      )
    : inline;
  return { type: "paragraph", children };
}

function tableCellToPhrasing(cell: JSONContent): PhrasingContent[] {
  const out: PhrasingContent[] = [];
  const blocks = cell.content ?? [];
  blocks.forEach((block, index) => {
    if (index > 0 && out.length > 0) {
      out.push({ type: "html", value: "<br>" });
    }
    if (block.type === "paragraph" || block.type === "heading") {
      out.push(...tipTapInlineToMdast(block.content, true));
    } else if (block.type === "codeBlock") {
      const code = (block.content ?? []).map((c) => c.text ?? "").join("");
      if (code) out.push({ type: "inlineCode", value: code.replace(/\n+/g, " ") });
    } else if (block.content) {
      out.push(...tableCellToPhrasing(block));
    }
  });
  return out;
}

function tipTapBlocksToMdast(
  nodes: readonly JSONContent[] | undefined,
): BlockContent[] {
  if (!nodes || !nodes.length) return [];
  const out: BlockContent[] = [];

  for (let i = 0; i < nodes.length; i++) {
    const node = nodes[i];

    // Coalesce consecutive standalone task paragraphs into a single GFM task list.
    if (isTaskParagraph(node)) {
      const taskItems: ListItem[] = [];
      let j = i;
      while (j < nodes.length && isTaskParagraph(nodes[j])) {
        const taskPara = nodes[j];
        taskItems.push({
          type: "listItem",
          spread: false,
          checked: Boolean(taskPara.attrs?.done),
          children: [paragraphToMdast(taskPara, true)],
        });
        j++;
      }
      out.push({
        type: "list",
        ordered: false,
        spread: false,
        children: taskItems,
      });
      i = j - 1;
      continue;
    }

    switch (node.type) {
      case "paragraph": {
        const inline = tipTapInlineToMdast(node.content);
        if (inline.length) {
          out.push({ type: "paragraph", children: inline });
        }
        break;
      }
      case "heading": {
        const depth = Math.min(
          6,
          Math.max(1, Number(node.attrs?.level) || 1),
        ) as Heading["depth"];
        out.push({
          type: "heading",
          depth,
          children: tipTapInlineToMdast(node.content),
        });
        break;
      }
      case "blockquote": {
        const children = tipTapBlocksToMdast(node.content);
        out.push({
          type: "blockquote",
          children: children.length
            ? children
            : [{ type: "paragraph", children: [] }],
        });
        break;
      }
      case "callout": {
        const kind = normalizeCalloutKind(node.attrs?.kind);
        const tag = `[!${kind.toUpperCase()}]`;
        const inner = tipTapBlocksToMdast(node.content);
        let children: BlockContent[];
        if (inner.length === 0) {
          children = [
            { type: "paragraph", children: [{ type: "html", value: tag }] },
          ];
        } else if (inner[0].type === "paragraph") {
          const first = inner[0];
          children = [
            {
              type: "paragraph",
              children: first.children.length
                ? [{ type: "html", value: `${tag}\n` }, ...first.children]
                : [{ type: "html", value: tag }],
            },
            ...inner.slice(1),
          ];
        } else {
          children = [
            { type: "paragraph", children: [{ type: "html", value: tag }] },
            ...inner,
          ];
        }
        out.push({ type: "blockquote", children });
        break;
      }
      case "codeBlock": {
        const value = (node.content ?? []).map((c) => c.text ?? "").join("");
        const lang =
          typeof node.attrs?.language === "string" && node.attrs.language.trim()
            ? node.attrs.language.trim()
            : null;
        out.push({
          type: "code",
          lang,
          meta: formatCodeMeta(node.attrs),
          value,
        });
        break;
      }
      case "horizontalRule":
        out.push({ type: "thematicBreak" });
        break;
      case "bulletList":
      case "orderedList": {
        const ordered = node.type === "orderedList";
        const items: ListItem[] = (node.content ?? []).map((item) => {
          const rawChildren = item.content ?? [];
          const first = rawChildren[0];
          const task = isTaskParagraph(first);
          const mdChildren: BlockContent[] = [];
          if (task) {
            mdChildren.push(paragraphToMdast(first, true));
            mdChildren.push(...tipTapBlocksToMdast(rawChildren.slice(1)));
          } else {
            mdChildren.push(...tipTapBlocksToMdast(rawChildren));
          }
          return {
            type: "listItem",
            spread: false,
            ...(task ? { checked: Boolean(first.attrs?.done) } : {}),
            children: mdChildren.length
              ? mdChildren
              : [{ type: "paragraph", children: [] }],
          };
        });
        out.push({
          type: "list",
          ordered,
          ...(ordered ? { start: Number(node.attrs?.start) || 1 } : {}),
          spread: false,
          children: items,
        });
        break;
      }
      case "table": {
        const rawRows = node.content ?? [];
        if (!rawRows.length) break;
        const colCount = rawRows.reduce(
          (max, row) => Math.max(max, row.content?.length ?? 0),
          0,
        );
        if (colCount === 0) break;
        const align: AlignType[] = Array.from({ length: colCount }, (_, c) => {
          for (const row of rawRows) {
            const a = row.content?.[c]?.attrs?.align;
            if (a === "left" || a === "center" || a === "right") return a;
          }
          return null;
        });
        const rows: TableRow[] = rawRows.map((row) => {
          const cells: TableCell[] = Array.from({ length: colCount }, (_, c) => {
            const cell = row.content?.[c];
            return {
              type: "tableCell",
              children: cell ? tableCellToPhrasing(cell) : [],
            };
          });
          return { type: "tableRow", children: cells };
        });
        out.push({ type: "table", align, children: rows });
        break;
      }
      case "noteAsset": {
        const path = String(node.attrs?.path ?? "");
        const name = String(node.attrs?.name ?? "");
        const isImage = node.attrs?.image === true;
        if (!path) break;
        if (isImage) {
          const alt = formatImageAltLayout(
            name || "image.png",
            typeof node.attrs?.width === "number" ? node.attrs.width : null,
            typeof node.attrs?.align === "string" ? node.attrs.align : "left",
          );
          const title =
            typeof node.attrs?.caption === "string" && node.attrs.caption
              ? node.attrs.caption
              : null;
          out.push({
            type: "paragraph",
            children: [{ type: "image", url: path, alt, title }],
          });
        } else {
          out.push({
            type: "paragraph",
            children: [
              {
                type: "link",
                url: path,
                title: null,
                children: [{ type: "text", value: name || path }],
              },
            ],
          });
        }
        break;
      }
      case "noteWhiteboard": {
        const scenePath = String(node.attrs?.scenePath ?? "");
        const previewPath = String(node.attrs?.previewPath ?? "");
        const title = String(node.attrs?.title ?? "").trim() || "Drawnix";
        if (!scenePath) {
          out.push({
            type: "paragraph",
            children: [{ type: "text", value: title }],
          });
          break;
        }
        if (previewPath) {
          out.push({
            type: "paragraph",
            children: [
              {
                type: "link",
                url: scenePath,
                title: null,
                children: [
                  {
                    type: "image",
                    url: previewPath,
                    alt: title,
                    title: null,
                  },
                ],
              },
            ],
          });
        } else {
          out.push({
            type: "paragraph",
            children: [
              {
                type: "link",
                url: scenePath,
                title: null,
                children: [{ type: "text", value: `${title}.drawnix` }],
              },
            ],
          });
        }
        break;
      }
      default:
        break;
    }
  }

  return out;
}

export function noteDocToMarkdown(doc: JSONContent): string {
  const blocks = tipTapBlocksToMdast(doc.content);
  if (!blocks.length) return "";
  const root: Root = { type: "root", children: blocks };
  const result = String(mdSerializer.stringify(root));
  return result.replace(/\n+$/, "");
}

function hasUnsupportedPasteNode(node: unknown): boolean {
  if (!node || typeof node !== "object") return false;
  const typed = node as { type?: string; value?: string; children?: unknown[] };
  if (typed.type === "image") return true;
  if (typed.type === "html") {
    const trimmed = (typed.value ?? "").trim();
    if (!brHtmlPattern.test(trimmed) && !taskCommentExactPattern.test(trimmed)) {
      return true;
    }
  }
  if (Array.isArray(typed.children)) {
    return typed.children.some(hasUnsupportedPasteNode);
  }
  return false;
}

export function parseMarkdownFragment(
  text: string,
  { allowImages = false } = {},
): JSONContent | null {
  const normalized = normalizeLineEndings(text);
  if (!normalized.trim()) {
    return { type: "doc", content: [{ type: "paragraph" }] };
  }
  const tree = mdParser.parse(normalized) as Root;
  if (!allowImages && hasUnsupportedPasteNode(tree)) {
    return null;
  }
  const ctx: DefinitionContext = {
    definitions: collectDefinitions(tree.children),
    usedDefinitions: new Set<string>(),
  };
  const content = mdastBlocksToTipTap(tree.children, ctx);
  appendUnreferencedDefinitions(content, ctx);
  return {
    type: "doc",
    content: content.length ? content : [{ type: "paragraph" }],
  };
}
