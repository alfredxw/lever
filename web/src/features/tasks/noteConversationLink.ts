import type { JSONContent } from "@tiptap/core";
import type { Conversation, TaskNoteSummary } from "@/api/types.gen";
import { formatTopicPreviewText } from "../chat/topicPreview.ts";
import type { ConversationLinkAttrs } from "./ConversationLinkView";

const recentStorageKey = "lever:recent-conversations";
const legacyClearedKey = "lever:dismissed-agent-activity";

export type LocalRecentSnapshot = {
  cleared: Record<string, number>;
  pinnedIds: ReadonlySet<string>;
  pinOrder: ReadonlyMap<string, number>;
};

export function readLocalRecentSnapshot(): LocalRecentSnapshot {
  const cleared: Record<string, number> = {};
  const pinnedIds = new Set<string>();
  const pinOrder = new Map<string, number>();
  if (typeof localStorage === "undefined") {
    return { cleared, pinnedIds, pinOrder };
  }
  try {
    const legacy = JSON.parse(
      localStorage.getItem(legacyClearedKey) ?? "null",
    ) as Record<string, unknown> | null;
    if (legacy && typeof legacy === "object") {
      for (const [id, seq] of Object.entries(legacy)) {
        if (typeof seq === "number" && Number.isSafeInteger(seq) && seq >= 0) {
          cleared[id] = Math.max(cleared[id] ?? 0, seq);
        }
      }
    }
  } catch {
    // Ignore malformed local storage.
  }
  try {
    const saved = JSON.parse(
      localStorage.getItem(recentStorageKey) ?? "null",
    ) as { pins?: unknown[]; cleared?: Record<string, unknown> } | null;
    if (saved?.cleared && typeof saved.cleared === "object") {
      for (const [id, seq] of Object.entries(saved.cleared)) {
        if (typeof seq === "number" && Number.isSafeInteger(seq) && seq >= 0) {
          cleared[id] = Math.max(cleared[id] ?? 0, seq);
        }
      }
    }
    if (Array.isArray(saved?.pins)) {
      saved.pins.forEach((pin, index) => {
        if (typeof pin === "string" && pin) {
          pinnedIds.add(pin);
          if (!pinOrder.has(pin)) pinOrder.set(pin, index);
        }
      });
    }
  } catch {
    // Ignore malformed local storage.
  }
  return { cleared, pinnedIds, pinOrder };
}

export function isConversationPinned(
  session: Pick<Conversation, "id" | "pinnedAt">,
  local?: Pick<LocalRecentSnapshot, "pinnedIds">,
): boolean {
  return (session.pinnedAt ?? 0) > 0 || Boolean(local?.pinnedIds.has(session.id));
}

export function isConversationCleared(
  session: Pick<
    Conversation,
    "id" | "unreadSequence" | "clearedSequence" | "pinnedAt"
  >,
  options: {
    local?: Pick<LocalRecentSnapshot, "cleared" | "pinnedIds">;
    active?: boolean;
  } = {},
): boolean {
  if (options.active || isConversationPinned(session, options.local)) {
    return false;
  }
  const serverSeq = session.clearedSequence ?? 0;
  const localMap = options.local?.cleared;
  const hasLocal = Boolean(localMap && Object.hasOwn(localMap, session.id));
  const localSeq = hasLocal ? localMap![session.id] : -1;
  const effectiveCleared = Math.max(serverSeq > 0 ? serverSeq : -1, localSeq);
  return effectiveCleared >= 0 && session.unreadSequence <= effectiveCleared;
}

export type SortableMentionConversation = {
  pinned: boolean;
  pinnedOrder: number;
  pinnedAt: number;
  cleared: boolean;
  backgroundOnly: boolean;
  archivedAgent: boolean;
  lastActivityMs: number;
};

function mentionConversationTier(item: SortableMentionConversation): number {
  if (item.archivedAgent) return 2;
  if (item.cleared || item.backgroundOnly) return 1;
  return 0;
}

export function compareMentionConversations(
  a: SortableMentionConversation,
  b: SortableMentionConversation,
): number {
  const tierDiff = mentionConversationTier(a) - mentionConversationTier(b);
  if (tierDiff !== 0) return tierDiff;
  if (a.pinned !== b.pinned) return a.pinned ? -1 : 1;
  if (a.pinned && b.pinned) {
    if (a.pinnedOrder !== b.pinnedOrder) return a.pinnedOrder - b.pinnedOrder;
    if (a.pinnedAt !== b.pinnedAt) return b.pinnedAt - a.pinnedAt;
  }
  return b.lastActivityMs - a.lastActivityMs;
}

export function conversationActivityMs(
  session: Pick<Conversation, "messageAt" | "finishedAt">,
  chatUpdatedAt?: string,
): number {
  const parse = (ts?: string) => {
    if (!ts) return 0;
    const ms = Date.parse(ts);
    return Number.isFinite(ms) ? ms : 0;
  };
  return Math.max(
    parse(session.finishedAt),
    parse(session.messageAt),
    parse(chatUpdatedAt),
  );
}

export function isConversationUnread(
  session: Pick<Conversation, "unreadSequence" | "readSequence">,
): boolean {
  return (
    session.unreadSequence > 0 &&
    session.unreadSequence > (session.readSequence ?? 0)
  );
}

/**
 * Reuse topic preview formatting (Markdown, citation, and visualize markers)
 * plus cleanup for single-line whitespace-collapsed and 160-rune truncated
 * Conversation.preview strings.
 */
export function plainConversationPreview(text: string | undefined): string {
  if (!text || !text.trim()) return "";

  const normalized = text
    .replace(/```[a-zA-Z0-9_+#.-]*\s*/g, " ")
    .replace(/(?:^|\s)\|(?:\s*:?-{2,}:?\s*\|)+(?=\s|$)/g, " ")
    .replace(/(^|\s)\|(?=\s|$)/g, "$1 ")
    .replace(/([ \t])#{2,6}[ \t]+/g, "$1")
    .replace(/\[([^\]]+)\]\([^\s)]*…$/g, "$1…")
    .replace(/\[([^\]]+)\]\[[^\]]*\]/g, "$1");

  return formatTopicPreviewText(normalized)
    .replace(/(^|[\s(（[【])`([^`]+)…$/g, "$1$2…")
    .replace(/(^|[\s(（[【])(?:\*\*|~~)([^\s].*…)$/g, "$1$2")
    .replace(/\s+/g, " ")
    .trim();
}

export function formatConversationPreviewTime(
  timestampMs: number,
  locale: string,
  nowMs = Date.now(),
): { text: string; full: string; iso: string } | undefined {
  if (!Number.isFinite(timestampMs) || timestampMs <= 0) return undefined;
  const date = new Date(timestampMs);
  if (Number.isNaN(date.getTime())) return undefined;
  const now = new Date(nowMs);
  const text =
    date.toDateString() === now.toDateString()
      ? date.toLocaleTimeString(locale, { hour: "numeric", minute: "2-digit" })
      : date.toLocaleDateString(locale, {
          month: "short",
          day: "numeric",
          year:
            date.getFullYear() !== now.getFullYear() ? "numeric" : undefined,
        });
  const full = date.toLocaleString(locale, {
    dateStyle: "medium",
    timeStyle: "short",
  });
  return { text, full, iso: date.toISOString() };
}

export type AppendConversationOptions = {
  remark?: string;
  taskId?: string;
};

export type NoteClipPayload = {
  conversation: ConversationLinkAttrs;
  blocks: JSONContent[];
  previewText: string;
  dateLabel?: string;
};

export type ClipEntryOptions = {
  remark?: string;
  taskId?: string;
  dateLabel?: string;
};

const uuidPattern =
  /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;
const recentClipNotesKey = "lever:recent-clip-notes";
const maxRecentClipNotes = 10;
export const MAX_CLIP_QUOTE_CHARS = 1200;
export const MAX_CLIP_CONTEXT_CHARS = 60;

function trimChars(value: string | undefined, maxChars: number): string {
  if (!value) return "";
  const chars = Array.from(value);
  return chars.length > maxChars ? chars.slice(0, maxChars).join("") : value;
}

export function normalizeConversationLinkAttrs(
  target: ConversationLinkAttrs,
): ConversationLinkAttrs {
  const attrs: ConversationLinkAttrs = {
    id: target.id,
    chatId: target.chatId,
    kind: target.kind === "chat" ? "chat" : "topic",
    label: target.label,
    agentId: target.agentId,
  };
  if (target.runId && uuidPattern.test(target.runId)) {
    attrs.runId = target.runId;
  }
  if (target.role === "user" || target.role === "assistant") {
    attrs.role = target.role;
  }
  if (target.itemId) {
    attrs.itemId = trimChars(target.itemId.trim(), 128);
  }
  const quote = trimChars(target.quote?.trim(), MAX_CLIP_QUOTE_CHARS);
  if (quote) {
    attrs.quote = quote;
    const prefix = trimChars(target.prefix, MAX_CLIP_CONTEXT_CHARS);
    if (prefix) attrs.prefix = prefix;
    const suffix = trimChars(target.suffix, MAX_CLIP_CONTEXT_CHARS);
    if (suffix) attrs.suffix = suffix;
  }
  return attrs;
}

export function formatConversationSessionHref(
  attrs: Partial<ConversationLinkAttrs>,
): string {
  const id = String(attrs.id ?? "");
  const params = new URLSearchParams();
  if (attrs.runId && uuidPattern.test(attrs.runId)) {
    params.set("run", attrs.runId);
  }
  if (attrs.role === "user" || attrs.role === "assistant") {
    params.set("role", attrs.role);
  }
  const query = params.toString();
  return `lever-session:${id}${query ? `?${query}` : ""}`;
}

export function parseConversationSessionHref(href: string): {
  id: string;
  runId?: string;
  role?: "user" | "assistant";
} | null {
  if (!href.startsWith("lever-session:")) return null;
  const body = href.slice("lever-session:".length);
  const qIndex = body.indexOf("?");
  const id = qIndex >= 0 ? body.slice(0, qIndex) : body;
  if (!uuidPattern.test(id)) return null;
  if (qIndex < 0) return { id };
  const params = new URLSearchParams(body.slice(qIndex + 1));
  const rawRun = params.get("run") ?? "";
  const rawRole = params.get("role") ?? "";
  return {
    id,
    ...(uuidPattern.test(rawRun) ? { runId: rawRun } : {}),
    ...(rawRole === "user" || rawRole === "assistant"
      ? { role: rawRole }
      : {}),
  };
}

export function formatClipDate(now: Date = new Date()): string {
  const year = now.getFullYear();
  const month = String(now.getMonth() + 1).padStart(2, "0");
  const day = String(now.getDate()).padStart(2, "0");
  return `${year}-${month}-${day}`;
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

function flattenBlockquoteChildren(blocks: readonly JSONContent[]): JSONContent[] {
  const out: JSONContent[] = [];
  for (const block of blocks) {
    if (!block || typeof block.type !== "string") continue;
    if (block.type === "blockquote" && Array.isArray(block.content)) {
      out.push(...flattenBlockquoteChildren(block.content));
      continue;
    }
    out.push(block);
  }
  return out;
}

function fallbackClipBlocks(previewText: string): JSONContent[] {
  const lines = previewText
    .replace(/\r\n?/g, "\n")
    .split(/\n{2,}/)
    .map((line) => line.trim())
    .filter(Boolean);
  if (!lines.length) return [{ type: "paragraph" }];
  return lines.map((line) => {
    const parts = line.split("\n");
    const content: JSONContent[] = [];
    parts.forEach((part, index) => {
      if (index > 0) content.push({ type: "hardBreak" });
      if (part) content.push({ type: "text", text: part });
    });
    return {
      type: "paragraph",
      content: content.length ? content : undefined,
    };
  });
}

function compactTaskSummary(text: string, maxChars = 80): string {
  const collapsed = text.replace(/\s+/g, " ").trim();
  if (!collapsed) return "";
  const chars = Array.from(collapsed);
  if (chars.length <= maxChars) return collapsed;
  return chars.slice(0, maxChars - 1).join("").trimEnd() + "…";
}

export function conversationLinkParagraph(
  target: ConversationLinkAttrs,
  options: AppendConversationOptions = {},
): JSONContent {
  const remark = options.remark?.trim() ?? "";
  const content: JSONContent[] = [
    {
      type: "conversationLink",
      attrs: normalizeConversationLinkAttrs(target),
    },
    ...(remark ? [{ type: "text", text: " " + remark }] : []),
  ];
  return {
    type: "paragraph",
    ...(options.taskId
      ? { attrs: { isTask: true, taskId: options.taskId, done: false } }
      : {}),
    content,
  };
}

export function clipEntryBlocks(
  clip: NoteClipPayload,
  options: ClipEntryOptions = {},
): JSONContent[] {
  const attrs = normalizeConversationLinkAttrs(clip.conversation);
  const remark = options.remark?.trim() ?? "";
  const dateLabel = options.dateLabel ?? clip.dateLabel ?? formatClipDate();
  const normalized = flattenBlockquoteChildren(clip.blocks);
  const quoteContent = normalized.length
    ? normalized
    : fallbackClipBlocks(clip.previewText);
  const quoteBlock: JSONContent = {
    type: "blockquote",
    content: quoteContent,
  };

  if (options.taskId) {
    const summary = remark || compactTaskSummary(clip.previewText);
    const taskContent: JSONContent[] = [
      { type: "conversationLink", attrs },
      ...(summary ? [{ type: "text", text: " " + summary }] : []),
    ];
    return [
      {
        type: "bulletList",
        content: [
          {
            type: "listItem",
            content: [
              {
                type: "paragraph",
                attrs: { isTask: true, taskId: options.taskId, done: false },
                content: taskContent,
              },
              quoteBlock,
            ],
          },
        ],
      },
    ];
  }

  const metaParts: string[] = [];
  if (dateLabel) metaParts.push(dateLabel);
  const metaSuffix =
    (metaParts.length ? ` · ${metaParts.join(" · ")}` : "") +
    (remark ? ` — ${remark}` : "");
  const sourceParagraph: JSONContent = {
    type: "paragraph",
    content: [
      { type: "conversationLink", attrs },
      ...(metaSuffix ? [{ type: "text", text: metaSuffix }] : []),
    ],
  };
  return [quoteBlock, sourceParagraph];
}

export function appendBlocksToDoc(
  doc: unknown,
  blocks: readonly JSONContent[],
): JSONContent {
  const existing = existingDocBlocks(doc);
  const last = existing.at(-1);
  const trimmed = isEmptyParagraph(last) ? existing.slice(0, -1) : existing;
  const content = [...trimmed, ...blocks];
  return {
    type: "doc",
    content: content.length ? content : [{ type: "paragraph" }],
  };
}

export function prependBlocksToDoc(
  doc: unknown,
  blocks: readonly JSONContent[],
): JSONContent {
  const existing = existingDocBlocks(doc);
  const onlyEmpty = existing.length === 1 && isEmptyParagraph(existing[0]);
  const rest = onlyEmpty ? [] : existing;
  const content = [...blocks, ...rest];
  return {
    type: "doc",
    content: content.length ? content : [{ type: "paragraph" }],
  };
}

function normalizeConversationLinkForKey(
  record: Record<string, unknown>,
): Record<string, unknown> {
  const attrs =
    record.attrs && typeof record.attrs === "object"
      ? (record.attrs as Record<string, unknown>)
      : {};
  const persistedAttrs: Record<string, unknown> = {
    id: typeof attrs.id === "string" ? attrs.id.trim().toLowerCase() : "",
    label: typeof attrs.label === "string" ? attrs.label.trim() : "",
    ...(typeof attrs.runId === "string" && attrs.runId.trim()
      ? { runId: attrs.runId.trim().toLowerCase() }
      : {}),
    ...(typeof attrs.role === "string" && attrs.role.trim()
      ? { role: attrs.role.trim() }
      : {}),
  };
  return { type: "conversationLink", attrs: persistedAttrs };
}

function stableNodeKey(node: unknown): string {
  if (node === null || typeof node !== "object") return JSON.stringify(node);
  if (Array.isArray(node)) {
    return "[" + node.map((item) => stableNodeKey(item)).join(",") + "]";
  }
  const rawRecord = node as Record<string, unknown>;
  const record =
    rawRecord.type === "conversationLink"
      ? normalizeConversationLinkForKey(rawRecord)
      : rawRecord;
  const serializedEntries: string[] = [];
  const entries = Object.entries(record).sort(([a], [b]) =>
    a < b ? -1 : a > b ? 1 : 0,
  );
  for (const [key, value] of entries) {
    if (value === undefined || value === null || value === "") continue;
    const serialized = stableNodeKey(value);
    if (key === "attrs" && serialized === "{}") continue;
    if (key === "marks" && serialized === "[]") continue;
    serializedEntries.push(`${JSON.stringify(key)}:${serialized}`);
  }
  return "{" + serializedEntries.join(",") + "}";
}

export function removeBlocksFromDoc(
  doc: unknown,
  targetBlocks: readonly JSONContent[],
): { doc: JSONContent; removed: boolean } {
  const existing = existingDocBlocks(doc);
  if (!targetBlocks.length || existing.length < targetBlocks.length) {
    return {
      doc: {
        type: "doc",
        content: existing.length ? existing : [{ type: "paragraph" }],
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
    if (match) {
      const next = [
        ...existing.slice(0, i),
        ...existing.slice(i + needle.length),
      ];
      return {
        doc: {
          type: "doc",
          content: next.length ? next : [{ type: "paragraph" }],
        },
        removed: true,
      };
    }
  }
  return {
    doc: {
      type: "doc",
      content: existing.length ? existing : [{ type: "paragraph" }],
    },
    removed: false,
  };
}

export function readRecentClipNotes(): string[] {
  if (typeof localStorage === "undefined") return [];
  try {
    const parsed = JSON.parse(
      localStorage.getItem(recentClipNotesKey) ?? "[]",
    ) as unknown;
    if (!Array.isArray(parsed)) return [];
    return parsed.filter(
      (item): item is string => typeof item === "string" && item.length > 0,
    );
  } catch {
    return [];
  }
}

export function rememberRecentClipNote(noteId: string): string[] {
  if (!noteId) return readRecentClipNotes();
  const next = [
    noteId,
    ...readRecentClipNotes().filter((item) => item !== noteId),
  ].slice(0, maxRecentClipNotes);
  if (typeof localStorage !== "undefined") {
    try {
      localStorage.setItem(recentClipNotesKey, JSON.stringify(next));
    } catch {
      // Ignore storage quota or sandbox errors.
    }
  }
  return next;
}

export function appendConversationBlock(
  doc: unknown,
  target: ConversationLinkAttrs,
  options: AppendConversationOptions = {},
): JSONContent {
  return appendBlocksToDoc(doc, [conversationLinkParagraph(target, options)]);
}

export function withSessionLink(
  summary: TaskNoteSummary,
  sessionId: string,
): TaskNoteSummary {
  const previous = summary.sessionLinks ?? [];
  if (previous.includes(sessionId)) return summary;
  return { ...summary, sessionLinks: [...previous, sessionId] };
}

export function notesLinkingSession(
  notes: readonly TaskNoteSummary[] | undefined,
  sessionId: string | undefined,
): TaskNoteSummary[] {
  if (!notes?.length || !sessionId) return [];
  return notes.filter(
    (note) =>
      note.state !== "deleted" && note.sessionLinks?.includes(sessionId),
  );
}
