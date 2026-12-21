import {
  Extension,
  getSchema,
  InputRule,
  Node,
  type Editor,
  type Extensions,
  type JSONContent,
} from "@tiptap/core";
import {
  Fragment,
  Slice,
  type Node as ProseMirrorNode,
} from "@tiptap/pm/model";
import { wrapRangeInList } from "@tiptap/pm/schema-list";
import { Plugin, PluginKey, type Transaction } from "@tiptap/pm/state";
import { CellSelection, TableMap } from "@tiptap/pm/tables";
import { Mapping, ReplaceStep } from "@tiptap/pm/transform";
import { DecorationSet, type EditorView } from "@tiptap/pm/view";
import { TableKit, TableView } from "@tiptap/extension-table";
import { ReactNodeViewRenderer } from "@tiptap/react";
import type {
  Agent,
  NoteHandover,
  TaskExecution,
} from "@/api/types.gen";
import type { TaskWorkflow } from "./taskWorkflow";
import {
  computeTableLayout,
  measurePlainCellText,
  type TableCellMetric,
  type TableLayoutMetrics,
} from "@/components/ai-elements/table-layout";
import { promptStarter, textPrompt } from "@/features/chat/prompt";
import { AgentMentionView } from "./AgentMentionView";
import {
  ConversationLinkView,
  type ConversationLinkAttrs,
} from "./ConversationLinkView";
import {
  MAX_CLIP_CONTEXT_CHARS,
  MAX_CLIP_QUOTE_CHARS,
  normalizeConversationLinkAttrs,
} from "./noteConversationLink";
import {
  emptyTaskAttrs,
  hasTaskCheckbox,
  isolateNoteEdit,
  noteTableDepth,
  protectBlockInput,
  TaskNoteEditing,
} from "./taskEditing";
import { CalloutView } from "./NoteLayoutBlocks";
import { localQueryClient } from "@/api/client";
import type { QueryClient } from "@tanstack/react-query";
import { NoteLink, MarkdownImage } from "./noteMarkdown";
import { NoteAssetBlock, noteImage, type NoteAsset } from "./noteAsset";
import {
  markdownToNoteDoc,
  normalizeCalloutKind,
  noteDocToMarkdown,
  parseMarkdownFragment,
  type NoteAlignment,
} from "./noteMarkdownCodec";

const taskIdPattern = /^[a-f0-9]{8}(?:-[a-f0-9]{4}){3}-[a-f0-9]{12}$/;
type TaskMention = { pos: number; agentId: string; label: string };

declare module "@tiptap/core" {
  interface Commands<ReturnType> {
    noteTableColumnAlign: {
      setTableColumnAlignment: (alignment: NoteAlignment) => ReturnType;
    };
  }
}

export function changesNoteStructure(tr: Transaction) {
  return tr.steps.some((step, index) => {
    if (
      !(step instanceof ReplaceStep) ||
      step.slice.openStart ||
      step.slice.openEnd ||
      (step.slice.size && !step.slice.content.firstChild?.isInline)
    )
      return true;
    const doc = tr.docs[index],
      from = doc.resolve(step.from);
    return !from.parent.isTextblock || !from.sameParent(doc.resolve(step.to));
  });
}

export function changesNoteHeadings(tr: Transaction) {
  return (
    changesNoteStructure(tr) ||
    tr.steps.some(
      (step, i) =>
        step instanceof ReplaceStep &&
        tr.docs[i].resolve(step.from).parent.type.name === "heading",
    )
  );
}

export function agentMentionContent(
  agent: Pick<Agent, "id" | "name">,
): JSONContent[] {
  return [
    { type: "agentMention", attrs: { agentId: agent.id, label: agent.name } },
    { type: "text", text: " " },
  ];
}

export function conversationLinkContent(
  target: ConversationLinkAttrs,
): JSONContent[] {
  return [
    {
      type: "conversationLink",
      attrs: normalizeConversationLinkAttrs(target),
    },
    { type: "text", text: " " },
  ];
}

function paragraphTitle(node: ProseMirrorNode) {
  return node
    .textBetween(0, node.content.size, " ", (child) => {
      if (child.type.name === "hardBreak") return " ";
      if (child.type.name === "conversationLink") {
        const label = String(child.attrs.label ?? "").trim();
        return label ? `@${label}` : "";
      }
      return "";
    })
    .replace(/\s+/g, " ")
    .trim();
}

export type TaskBlock = {
  pos: number;
  paragraph: ProseMirrorNode;
  listItem?: ProseMirrorNode;
  inTable: boolean;
  id?: string;
  checkbox: boolean;
  done: boolean;
  title: string;
  agentId?: string;
  mention?: TaskMention;
  headingAgentId?: string;
};

export type TaskStatus =
  | "todo"
  | "unconfirmed"
  | "running"
  | "attention"
  | "review"
  | "done"
  | "cancelled"
  | "closed";

export function taskStatus(
  block: { done: boolean },
  execution?: TaskExecution,
  workflow?: TaskWorkflow,
  proposed = false,
): TaskStatus {
  if (workflow?.closed) return "closed";
  if (workflow?.disposition === "todo") {
    return block.done ? "done" : "todo";
  }
  switch (execution?.status) {
    case "queued":
    case "starting":
    case "running":
    case "cancelling":
      return "running";
    case "waiting_user":
    case "unknown":
      return "attention";
  }
  if (block.done) return "done";
  if (execution)
    return execution.status === "completed" ? "review" : "attention";
  return proposed && !workflow?.accepted ? "unconfirmed" : "todo";
}

function lastMention(
  node: ProseMirrorNode,
  pos: number,
): TaskMention | undefined {
  let at = pos + 1 + node.content.size;
  for (let index = node.childCount - 1; index >= 0; index--) {
    const child = node.child(index);
    at -= child.nodeSize;
    if (child.type.name === "agentMention")
      return {
        pos: at,
        agentId: child.attrs.agentId,
        label: child.attrs.label,
      };
  }
}

export function taskBlocks(
  doc: ProseMirrorNode,
  { includeListItems = false } = {},
): TaskBlock[] {
  const blocks: TaskBlock[] = [];
  const headings: { level: number; owner?: string }[] = [];
  doc.descendants((node, pos, parent, index) => {
    if (node.type.name === "heading" && parent === doc) {
      while (headings.length && headings.at(-1)!.level >= node.attrs.level)
        headings.pop();
      headings.push({
        level: node.attrs.level,
        owner: lastMention(node, pos)?.agentId ?? headings.at(-1)?.owner,
      });
      return false;
    }
    if (node.type.name !== "paragraph") return;
    const id = node.attrs.taskId || undefined;
    const checkbox = hasTaskCheckbox(node);
    if (!id && !checkbox && !includeListItems) return false;
    const listItem =
      index === 0 && parent?.type.name === "listItem" ? parent : undefined;
    if (!id && !checkbox && !listItem) return false;
    const mention = lastMention(node, pos);
    const inTable =
      parent !== doc &&
      (parent?.type.spec.tableRole === "cell" ||
        parent?.type.spec.tableRole === "header_cell" ||
        noteTableDepth(doc.resolve(pos)) !== undefined);
    blocks.push({
      pos,
      paragraph: node,
      listItem,
      inTable,
      id,
      checkbox,
      done: Boolean(node.attrs.done),
      title: paragraphTitle(node),
      headingAgentId: headings.at(-1)?.owner,
      agentId: mention?.agentId ?? headings.at(-1)?.owner,
      mention,
    });
    return false;
  });
  return blocks;
}

export function taskImages(block: TaskBlock) {
  const images: NoteAsset[] = [];
  block.listItem?.forEach((child) => {
    const image =
      child.type.name === "noteWhiteboard" && child.attrs.previewPath
        ? {
            path: child.attrs.previewPath,
            name: child.attrs.title + ".png",
            image: true,
          }
        : noteImage(child);
    if (image) images.push(image);
  });
  return images;
}

// Describe a document change using ProseMirror positions, including marks and
// block attributes. The common prefix and suffix can overlap in repeated text.
export function taskDocumentChange(
  before: ProseMirrorNode,
  after: ProseMirrorNode,
) {
  if (before.content === after.content) return;
  const from = before.content.findDiffStart(after.content);
  if (from === null) return;
  const end = before.content.findDiffEnd(after.content)!;
  const overlap = Math.max(0, from - Math.min(end.a, end.b));
  return new ReplaceStep(
    from,
    end.a + overlap,
    after.slice(from, end.b + overlap),
  );
}

export const taskWidgets = new PluginKey<DecorationSet>("task-widgets");

type TaskIndex = { blocks: TaskBlock[]; revision: object; structure: object };
export const noteTaskIndex = new PluginKey<TaskIndex>("note-task-index");
function indexTasks(doc: ProseMirrorNode): TaskIndex {
  return {
    blocks: taskBlocks(doc, { includeListItems: true }),
    revision: {},
    structure: {},
  };
}

const indexedTasks = new Plugin<TaskIndex>({
  key: noteTaskIndex,
  state: {
    init: (_, state) => indexTasks(state.doc),
    apply(tr, index) {
      if (!tr.docChanged) return index;
      if (changesNoteHeadings(tr)) return indexTasks(tr.doc);
      let changed = false;
      const blocks = index.blocks.map((block) => {
        const pos = tr.mapping.map(block.pos);
        const $pos = tr.doc.resolve(pos);
        const paragraph = $pos.nodeAfter!;
        const listItem = block.listItem ? $pos.parent : undefined;
        if (
          paragraph === block.paragraph &&
          listItem === block.listItem &&
          pos === block.pos
        )
          return block;
        const mention =
          paragraph === block.paragraph
            ? block.mention && {
                ...block.mention,
                pos: pos + (block.mention.pos - block.pos),
              }
            : lastMention(paragraph, pos);
        changed ||=
          paragraph !== block.paragraph || listItem !== block.listItem;
        return {
          ...block,
          pos,
          paragraph,
          listItem,
          mention,
          agentId: mention?.agentId ?? block.headingAgentId,
          title:
            paragraph === block.paragraph
              ? block.title
              : paragraphTitle(paragraph),
        };
      });
      return {
        blocks,
        revision: changed ? {} : index.revision,
        structure: index.structure,
      };
    },
  },
});

export const AgentMention = Node.create({
  name: "agentMention",
  group: "inline",
  inline: true,
  atom: true,
  addAttributes() {
    return {
      agentId: { default: "", rendered: false },
      label: { default: "", rendered: false },
    };
  },
  parseHTML() {
    return [
      {
        tag: "span[data-agent-mention]",
        getAttrs: (element) => {
          const agentId = element.getAttribute("data-agent-mention")?.trim();
          const label =
            element.getAttribute("data-agent-label") ??
            element.textContent?.slice(1);
          return agentId && label ? { agentId, label } : false;
        },
      },
    ];
  },
  renderHTML({ node }) {
    return [
      "span",
      { "data-agent-mention": node.attrs.agentId },
      "@" + node.attrs.label,
    ];
  },
  renderText({ node }) {
    return "@" + node.attrs.label;
  },
  addNodeView() {
    return ReactNodeViewRenderer(AgentMentionView, {
      // This view also depends on the task decoration when the text is unchanged.
      update: ({
        oldNode,
        newNode,
        oldDecorations,
        newDecorations,
        updateProps,
      }) => {
        if (
          oldNode !== newNode ||
          oldDecorations[0]?.spec.key !== newDecorations[0]?.spec.key
        )
          updateProps();
        return true;
      },
      stopEvent: ({ event }) =>
        event.target instanceof Element &&
        !!event.target.closest("button.task-agent-mention"),
    });
  },
});

export const ConversationLink = Node.create({
  name: "conversationLink",
  group: "inline",
  inline: true,
  atom: true,
  addAttributes() {
    return {
      id: { default: "", rendered: false },
      chatId: { default: "", rendered: false },
      kind: { default: "topic", rendered: false },
      label: { default: "", rendered: false },
      agentId: { default: "", rendered: false },
      runId: { default: null, rendered: false },
      role: { default: null, rendered: false },
      itemId: { default: null, rendered: false },
      quote: { default: null, rendered: false },
      prefix: { default: null, rendered: false },
      suffix: { default: null, rendered: false },
    };
  },
  parseHTML() {
    return [
      {
        tag: "button[data-conversation-link], span[data-conversation-link]",
        getAttrs: (element) => {
          const id = element.getAttribute("data-conversation-link") ?? "";
          const label =
            element.getAttribute("data-conversation-label") ??
            element.textContent?.replace(/^@/, "") ??
            "";
          if (!taskIdPattern.test(id) || !label) return false;
          const chatId = element.getAttribute("data-conversation-chat") ?? "";
          const agentId = element.getAttribute("data-conversation-agent") ?? "";
          const kind =
            element.getAttribute("data-conversation-kind") === "chat"
              ? "chat"
              : "topic";
          const runId = element.getAttribute("data-conversation-run") ?? "";
          const rawRole = element.getAttribute("data-conversation-role") ?? "";
          const itemId = element.getAttribute("data-conversation-item") ?? "";
          const quote = element.getAttribute("data-conversation-quote") ?? "";
          const prefix = element.getAttribute("data-conversation-prefix") ?? "";
          const suffix = element.getAttribute("data-conversation-suffix") ?? "";
          const trimmedQuote = Array.from(quote.trim())
            .slice(0, MAX_CLIP_QUOTE_CHARS)
            .join("");
          return {
            id,
            chatId: taskIdPattern.test(chatId) ? chatId : "",
            kind,
            label,
            agentId: taskIdPattern.test(agentId) ? agentId : "",
            runId: taskIdPattern.test(runId) ? runId : null,
            role:
              rawRole === "user" || rawRole === "assistant" ? rawRole : null,
            itemId: itemId.trim() ? itemId.trim().slice(0, 128) : null,
            quote: trimmedQuote || null,
            prefix:
              trimmedQuote && prefix
                ? Array.from(prefix).slice(0, MAX_CLIP_CONTEXT_CHARS).join("")
                : null,
            suffix:
              trimmedQuote && suffix
                ? Array.from(suffix).slice(0, MAX_CLIP_CONTEXT_CHARS).join("")
                : null,
          };
        },
      },
    ];
  },
  renderHTML({ node }) {
    const attrs: Record<string, string> = {
      type: "button",
      "data-conversation-link": node.attrs.id,
      "data-conversation-kind": node.attrs.kind === "chat" ? "chat" : "topic",
      "data-conversation-label": node.attrs.label,
      contenteditable: "false",
    };
    if (node.attrs.chatId) attrs["data-conversation-chat"] = node.attrs.chatId;
    if (node.attrs.agentId)
      attrs["data-conversation-agent"] = node.attrs.agentId;
    if (node.attrs.runId) attrs["data-conversation-run"] = node.attrs.runId;
    if (node.attrs.role === "user" || node.attrs.role === "assistant") {
      attrs["data-conversation-role"] = node.attrs.role;
    }
    if (node.attrs.itemId) attrs["data-conversation-item"] = node.attrs.itemId;
    if (node.attrs.quote) {
      attrs["data-conversation-quote"] = node.attrs.quote;
      if (node.attrs.prefix)
        attrs["data-conversation-prefix"] = node.attrs.prefix;
      if (node.attrs.suffix)
        attrs["data-conversation-suffix"] = node.attrs.suffix;
    }
    return ["button", attrs, "@" + node.attrs.label];
  },
  renderText({ node }) {
    return "@" + node.attrs.label;
  },
  addNodeView() {
    return ReactNodeViewRenderer(ConversationLinkView, {
      stopEvent: ({ event }) =>
        event.target instanceof Element &&
        !!event.target.closest("button.task-conversation-link"),
    });
  },
});

export const TaskMarkers = Extension.create<{ noteId: string }>({
  name: "taskMarkers",
  addOptions: () => ({ noteId: "" }),
  addGlobalAttributes() {
    const noteId = this.options.noteId;
    const sameNote = (element: HTMLElement) =>
      element.getAttribute("data-task-note") === noteId;
    return [
      {
        types: ["paragraph"],
        attributes: {
          isTask: {
            default: false,
            keepOnSplit: false,
            parseHTML: (element) =>
              element.getAttribute("data-task-checkbox") === "true" ||
              taskIdPattern.test(element.getAttribute("data-task-id") ?? ""),
            renderHTML: ({ isTask, taskId }) =>
              isTask || taskId
                ? {
                    ...(taskId
                      ? { "data-task-id": taskId, "data-task-note": noteId }
                      : {}),
                    "data-task-checkbox": "true",
                    class: "task-line task-line-marked",
                  }
                : {},
          },
          taskId: {
            default: null,
            keepOnSplit: false,
            rendered: false,
            parseHTML: (element) => {
              const id = element.getAttribute("data-task-id");
              if (!id || !taskIdPattern.test(id)) return null;
              return sameNote(element) ? id : null;
            },
          },
          done: {
            default: false,
            keepOnSplit: false,
            parseHTML: (element) =>
              (element.getAttribute("data-task-checkbox") === "true" ||
                sameNote(element)) &&
              element.hasAttribute("data-task-done"),
            renderHTML: ({ done, isTask, taskId }) =>
              done && (isTask || taskId) ? { "data-task-done": "" } : {},
          },
        },
      },
    ];
  },
  addInputRules() {
    return [
      new InputRule({
        find: /^(?:\[([ xX]?)\]|【】)\s$/,
        handler: ({ state, range, match }) => {
          const { $from } = state.selection;
          const paragraph = $from.parent;
          if (
            paragraph.type.name !== "paragraph" ||
            hasTaskCheckbox(paragraph) ||
            noteTableDepth($from) !== undefined
          )
            return null;
          const done = match[1]?.toLowerCase() === "x";
          state.tr
            .delete(range.from, range.to)
            .setNodeMarkup($from.before(), undefined, {
              ...paragraph.attrs,
              isTask: true,
              done,
            });
          const $after = state.tr.selection.$from;
          if ($after.node(-1)?.type.name !== "listItem") {
            const bulletList = state.schema.nodes.bulletList;
            const blockRange = $after.blockRange();
            if (bulletList && blockRange) {
              wrapRangeInList(state.tr, blockRange, bulletList);
            }
          }
        },
      }),
    ];
  },
  addProseMirrorPlugins() {
    return [
      indexedTasks,
      new Plugin({
        key: taskWidgets,
        state: {
          init: () => DecorationSet.empty,
          apply: (tr, decorations) =>
            tr.getMeta(taskWidgets) ?? decorations.map(tr.mapping, tr.doc),
        },
        props: {
          decorations: (state) => taskWidgets.getState(state),
          transformPasted: (slice, view) => {
            const ids = new Set(
              taskBlocks(view.state.doc)
                .map((block) => block.id)
                .filter((id): id is string => !!id),
            );
            function copy(fragment: Fragment): Fragment {
              const nodes: ProseMirrorNode[] = [];
              fragment.forEach((node) => {
                const content = node.content.size
                  ? copy(node.content)
                  : node.content;
                if (node.attrs.taskId && ids.has(node.attrs.taskId)) {
                  nodes.push(
                    node.type.create(
                      {
                        ...node.attrs,
                        isTask: true,
                        taskId: null,
                        done: false,
                      },
                      content,
                      node.marks,
                    ),
                  );
                } else nodes.push(node.copy(content));
              });
              return Fragment.fromArray(nodes);
            }
            return new Slice(
              copy(slice.content),
              slice.openStart,
              slice.openEnd,
            );
          },
        },
        appendTransaction: (transactions, previous, state) => {
          // An edit inside one textblock cannot create a second task marker.
          if (!transactions.some(changesNoteStructure)) return null;
          const byId = new Map<string, TaskBlock[]>();
          for (const block of taskBlocks(state.doc)) {
            if (!block.id) continue;
            const matches = byId.get(block.id);
            if (matches) matches.push(block);
            else byId.set(block.id, [block]);
          }
          const duplicate = [...byId.values()].filter(
            (blocks) => blocks.length > 1,
          );
          if (!duplicate.length) return null;
          const mapping = new Mapping();
          for (const tr of transactions) mapping.appendMapping(tr.mapping);
          const originals = new Map(
            taskBlocks(previous.doc)
              .filter((block) => !!block.id)
              .map((block) => [block.id, block]),
          );
          const tr = state.tr;
          for (const blocks of duplicate) {
            // A split at the start keeps the task on the paragraph with its text.
            const original = originals.get(blocks[0].id);
            const anchor = original && mapping.map(original.pos + 1);
            const keep =
              blocks.find(
                (block) =>
                  block.title &&
                  anchor !== undefined &&
                  anchor > block.pos &&
                  anchor < block.pos + block.paragraph.nodeSize,
              ) ??
              blocks.find((block) => block.title) ??
              blocks[0];
            for (const block of blocks) {
              if (block !== keep)
                tr.setNodeMarkup(block.pos, undefined, {
                  ...block.paragraph.attrs,
                  ...emptyTaskAttrs,
                });
            }
          }
          return tr;
        },
      }),
    ];
  },
});

export const noteStarter = promptStarter
  .configure({ link: { openOnClick: true }, underline: false })
  .extend({
    addExtensions() {
      return (this.parent?.() ?? []).map((extension) => {
        if (extension.name === "heading" || extension.name === "horizontalRule")
          return extension.extend(protectBlockInput);
        return extension;
      });
    },
  });

export const Callout = Node.create({
  name: "callout",
  group: "block",
  content: "block+",
  defining: true,
  parseHTML: () => [{ tag: "aside[data-note-callout]" }],
  addAttributes: () => ({
    kind: {
      default: "note",
      parseHTML: (el) => normalizeCalloutKind(el.dataset.calloutKind),
      renderHTML: (attrs) => ({
        "data-callout-kind": normalizeCalloutKind(attrs.kind),
      }),
    },
  }),
  addNodeView: () => ReactNodeViewRenderer(CalloutView),
  renderHTML: ({ HTMLAttributes }) => [
    "aside",
    { "data-note-callout": "", ...HTMLAttributes },
    0,
  ],
});

export const NoteTableColumnAlign = Extension.create({
  name: "noteTableColumnAlign",
  addGlobalAttributes() {
    return [
      {
        types: ["tableCell", "tableHeader"],
        attributes: {
          align: {
            default: null,
            parseHTML: (element) => {
              const raw =
                element.getAttribute("data-align") ||
                element.style.textAlign ||
                element.getAttribute("align");
              return raw === "left" || raw === "center" || raw === "right"
                ? raw
                : null;
            },
            renderHTML: ({ align }) =>
              align === "left" || align === "center" || align === "right"
                ? { "data-align": align, style: `text-align: ${align}` }
                : {},
          },
        },
      },
    ];
  },
  addCommands() {
    return {
      setTableColumnAlignment:
        (alignment) =>
        ({ tr, dispatch }) => {
          const { selection } = tr;
          const $pos =
            selection instanceof CellSelection
              ? selection.$anchorCell
              : selection.$from;
          const depth = noteTableDepth($pos);
          if (depth === undefined) return false;
          const tablePos = $pos.before(depth);
          const table = tr.doc.nodeAt(tablePos);
          if (!table || table.type.name !== "table") return false;
          const map = TableMap.get(table);
          const tableStart = tablePos + 1;

          const columns = new Set<number>();
          if (selection instanceof CellSelection) {
            const rect = map.rectBetween(
              selection.$anchorCell.pos - tableStart,
              selection.$headCell.pos - tableStart,
            );
            for (let col = rect.left; col < rect.right; col++) columns.add(col);
          } else {
            const cellPos = $pos.before(depth + 2) - tableStart;
            const rect = map.findCell(cellPos);
            for (let col = rect.left; col < rect.right; col++) columns.add(col);
          }
          if (!columns.size) return false;

          const nextAlign = alignment === "left" ? null : alignment;
          if (dispatch) {
            const visited = new Set<number>();
            for (let row = 0; row < map.height; row++) {
              for (const col of columns) {
                const offset = map.map[row * map.width + col];
                if (visited.has(offset)) continue;
                visited.add(offset);
                const cellPos = tableStart + offset;
                const cell = tr.doc.nodeAt(cellPos);
                if (cell && cell.attrs.align !== nextAlign) {
                  tr.setNodeAttribute(cellPos, "align", nextAlign);
                }
              }
            }
            if (tr.docChanged) isolateNoteEdit(tr);
          }
          return true;
        },
    };
  },
});

export const NOTE_CELL_MIN_WIDTH = 72;
const NOTE_DEFAULT_COLUMN_MIN_WIDTH = 96;
const NOTE_TABLE_SAMPLE_ROWS = 48;

function tableColumnCount(node: ProseMirrorNode): number {
  const row = node.firstChild;
  if (!row) return 0;
  return row.childCount;
}

function analyzeNoteTable(node: ProseMirrorNode): TableLayoutMetrics | null {
  const rowLimit = Math.min(node.childCount, NOTE_TABLE_SAMPLE_ROWS);
  if (rowLimit === 0) return null;

  let headerRow: TableCellMetric[] = [];
  const bodyRows: TableCellMetric[][] = [];

  for (let r = 0; r < rowLimit; r++) {
    const row = node.child(r);
    const metrics: TableCellMetric[] = [];
    let allHeader = row.childCount > 0;

    for (let c = 0; c < row.childCount; c++) {
      const cell = row.child(c);
      if (cell.type.name !== "tableHeader") allHeader = false;
      const text = cell.textBetween(0, cell.content.size, "\n", " ");
      metrics.push(measurePlainCellText(text));
    }

    if (r === 0 && allHeader) {
      headerRow = metrics;
    } else {
      bodyRows.push(metrics);
    }
  }

  return computeTableLayout(headerRow, bodyRows);
}

export class NoteTableView extends TableView {
  private autoLayout: TableLayoutMetrics | null = null;
  private lastColumnCount = 0;

  constructor(
    node: ProseMirrorNode,
    cellMinWidth: number,
    view?: EditorView,
    HTMLAttributes?: Record<string, unknown>,
  ) {
    super(node, cellMinWidth, view, HTMLAttributes);
    this.syncAdaptiveLayout(node, true);
  }

  override update(node: ProseMirrorNode): boolean {
    const updated = super.update(node);
    if (!updated) return false;
    this.syncAdaptiveLayout(node, false);
    return true;
  }

  private syncAdaptiveLayout(node: ProseMirrorNode, initial: boolean) {
    const colCount = tableColumnCount(node);
    const structureChanged = colCount !== this.lastColumnCount;
    if (initial || structureChanged) {
      this.autoLayout = analyzeNoteTable(node);
    }
    this.lastColumnCount = colCount;

    if (this.autoLayout && this.autoLayout.columns.length === colCount) {
      const cols = this.colgroup.children;
      for (let i = 0; i < cols.length; i++) {
        const col = cols[i] as HTMLTableColElement;
        col.style.minWidth = "";
        col.style.width = `${this.autoLayout.columns[i].weight}%`;
      }
      this.table.style.width = "";
      this.table.style.minWidth = `${this.autoLayout.minWidthEm}em`;
      return;
    }

    if (colCount > 0) {
      const floorPx = colCount * NOTE_DEFAULT_COLUMN_MIN_WIDTH;
      const currentMin = Number.parseFloat(this.table.style.minWidth) || 0;
      if (floorPx > currentMin) {
        this.table.style.minWidth = `${floorPx}px`;
      }
    }
  }
}

export function noteBaseExtensions(
  noteId = "",
  client: QueryClient = localQueryClient,
): Extensions {
  return [
    noteStarter,
    AgentMention,
    ConversationLink,
    NoteLink,
    MarkdownImage.configure({ client }),
    TaskMarkers.configure({ noteId }),
    TaskNoteEditing,
    Callout,
    NoteAssetBlock.configure({ client }),
    NoteTableColumnAlign,
    TableKit.configure({
      table: {
        resizable: false,
        renderWrapper: true,
        allowTableNodeSelection: true,
        cellMinWidth: NOTE_CELL_MIN_WIDTH,
        View: NoteTableView,
      },
    }),
  ];
}

export function createNoteMarkdownHelpers(extensions: Extensions) {
  const schema = getSchema(extensions);

  function taskPrompt(block: TaskBlock) {
    let imageNumber = 0;
    function promptBlocks(node: JSONContent, direct = false): JSONContent[] {
      if (node.type === "agentMention") return [];
      if (
        node.type === "paragraph" &&
        (node.attrs?.taskId || node.attrs?.isTask)
      ) {
        node = {
          ...node,
          attrs: { ...node.attrs, isTask: false, taskId: null, done: false },
        };
      }
      if (node.type === "noteWhiteboard")
        return textPrompt(
          direct && node.attrs?.previewPath
            ? `[Image ${++imageNumber}: ${node.attrs.title || "Whiteboard"}]`
            : `[Whiteboard: ${node.attrs?.title || ""}]`,
        ).content!;
      if (node.type === "noteAsset" && node.attrs?.image === true) {
        // The runtime receives image attachments in this same order.
        return direct
          ? textPrompt(`[Image ${++imageNumber}: ${node.attrs.name}]`).content!
          : [];
      }
      return [
        node.content
          ? {
              ...node,
              content: node.content.flatMap((child) => promptBlocks(child)),
            }
          : node,
      ];
    }
    const body = block.listItem?.toJSON().content ?? [block.paragraph.toJSON()];
    return noteDocToMarkdown({
      type: "doc",
      content: (body as JSONContent[]).flatMap((node) =>
        promptBlocks(node, true),
      ),
    }).trim();
  }

  function parseNoteFile(source: string): JSONContent {
    const result = markdownToNoteDoc(source);
    schema.nodeFromJSON(result).check();
    return result;
  }

  function serializeNoteMarkdown(doc: JSONContent) {
    const md = noteDocToMarkdown(doc);
    return md ? md + "\n" : "";
  }

  function parseTaskMarkdown(text: string): JSONContent {
    try {
      const parsed = parseMarkdownFragment(text);
      if (parsed) {
        schema.nodeFromJSON(parsed).check();
        return parsed;
      }
    } catch {
      // Keep unsupported Markdown editable as text.
    }
    return textPrompt(text);
  }

  return {
    schema,
    taskPrompt,
    parseNoteFile,
    serializeNoteMarkdown,
    parseTaskMarkdown,
  };
}

export function taskDispatchAgent(
  agents: Agent[],
  agentId?: string,
  settings?: NoteHandover,
) {
  const id = agentId ?? settings?.agentId;
  if (id) return agents.find((agent) => agent.id === id);
  return agents.length === 1 ? agents[0] : undefined;
}

export function toggleTaskDone(
  editor: Editor,
  block: TaskBlock,
  done: boolean,
  addToHistory = true,
) {
  editor.view.dispatch(
    editor.state.tr
      .setNodeMarkup(block.pos, undefined, {
        ...block.paragraph.attrs,
        isTask: true,
        done,
      })
      .setMeta("addToHistory", addToHistory),
  );
}

export function setTaskMarker(
  editor: Editor,
  block: TaskBlock,
  done: boolean,
  addToHistory = true,
) {
  const id = block.id ?? crypto.randomUUID();
  editor.view.dispatch(
    editor.state.tr
      .setNodeMarkup(block.pos, undefined, {
        ...block.paragraph.attrs,
        isTask: true,
        taskId: id,
        done,
      })
      .setMeta("addToHistory", addToHistory),
  );
  return id;
}
