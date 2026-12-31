import {
  createContext,
  useCallback,
  useContext,
  useMemo,
  useSyncExternalStore,
  type Context,
} from "react";
import type { JSONContent } from "@tiptap/core";
import type {
  Attachment,
  ComparisonInput,
  Conversation,
  MessageQuote,
  Overview,
  Reference,
  Selection,
  SendInput,
} from "@/api/types.gen";
import type { EffortSource } from "@/features/runtime/effortMapping";
import type { PermissionSource } from "@/features/runtime/permissionMapping";
import type { SourceNoteDraftRef } from "@/features/tasks/noteInputDrafts";
import { referenceText, textPrompt } from "./prompt.ts";

export type DraftSelection = Selection & {
  permissionSource?: PermissionSource;
  effortSource?: EffortSource;
};

export type DraftComparisonSlot = {
  id: string;
  agentId: string;
  selection?: Selection;
};

export type ComparisonModeChoice = "chat" | "worktree";

const comparisonModeStorageKey = "lever:comparison-mode";

export function readSavedComparisonMode(): ComparisonModeChoice | undefined {
  try {
    const raw = localStorage.getItem(comparisonModeStorageKey);
    return raw === "chat" || raw === "worktree" ? raw : undefined;
  } catch {
    return undefined;
  }
}

export function saveComparisonMode(mode: ComparisonModeChoice) {
  try {
    localStorage.setItem(comparisonModeStorageKey, mode);
  } catch {
    // Ignore storage quota errors.
  }
}

export type Draft = {
  content: JSONContent;
  // Only set while the All view is holding a reply from an expanded topic.
  replyOriginId?: string;
  topic: boolean;
  side?: boolean;
  comparisonSlots?: DraftComparisonSlot[];
  comparisonMode?: ComparisonModeChoice;
  comparisonAgents?: string[];
  comparisonSelection?: Selection;
  comparisonModels?: Record<string, Selection>;
  comparisonSharedScope?: boolean;
  afterRunIds?: string[];
  sessionSelection?: DraftSelection;
  topicSelection?: DraftSelection;
  files: Attachment[];
  quote: MessageQuote | null;
  workingCopyId?: string;
  sourceNoteDraft?: SourceNoteDraftRef;
  editing?: { runId: string; previous: Draft; sent?: boolean };
};

export type ComposerDraftSummary = {
  text: string;
  fileCount: number;
  firstFileName?: string;
  hasQuote: boolean;
  quoteText?: string;
  editing: boolean;
  pending: boolean;
};

type SavedDraft = Omit<Partial<Draft>, "editing"> & {
  selection?: Selection;
  text?: string;
  references?: Reference[];
  updatedAt?: number;
  editing?: Omit<NonNullable<Draft["editing"]>, "previous"> & {
    previous: SavedDraft;
  };
};

export const defaultComposerTopic = false;

const draftScopeHotData = import.meta.hot?.data as
  | { DraftScope?: Context<string> }
  | undefined;
export const DraftScope = draftScopeHotData?.DraftScope ?? createContext("");
if (draftScopeHotData) {
  draftScopeHotData.DraftScope = DraftScope;
}
export const deviceDraftPrefix = (id: string) => `node/${encodeURIComponent(id)}/`;
export const useDraftScope = () => useContext(DraftScope);

const composerPrefix = "lever:composer:";
const submissionPrefix = "lever:submission:";
const legacyDraftPrefix = "lever:draft:";
const draftEvents = new EventTarget();
const draftKeyListeners = new Set<() => void>();
const draftActivityListeners = new Set<() => void>();
const summaryCache = new Map<
  string,
  {
    rawComposer: string | null;
    rawSubmission: string | null;
    rawLegacy: string | null;
    summary: ComposerDraftSummary | null;
    updatedAt: number | undefined;
  }
>();
const draftCache = new Map<
  string,
  { raw: string; draft: Draft; updatedAt?: number }
>();
const rawStorageCache = new Map<string, string | null>();
const submissionCache = new Map<
  string,
  { raw: string | null; value: SendInput | ComparisonInput | null }
>();
const submissionUpdatedAt = new Map<string, number>();
let draftKeysCache: Set<string> | null = null;
let draftKeysSnapshot: ReadonlySet<string> | null = null;
let draftActivityCache: Map<string, number> | null = null;
let draftActivitySnapshot: ReadonlyMap<string, number> | null = null;
let draftActivityTimer: ReturnType<typeof setTimeout> | null = null;
let storageListenerAttached = false;

const storageKey = (key: string) => `${composerPrefix}${key}`;
const submissionStorageKey = (key: string) => `${submissionPrefix}${key}`;
const legacyDraftStorageKey = (key: string) => `${legacyDraftPrefix}${key}`;

export const draftChatId = (agentId: string) => `draft:${agentId}`;

export function conversationDraftKey(
  conversation: Pick<Conversation, "id" | "chatId" | "kind">,
): string {
  return conversation.kind === "main" ? conversation.chatId : conversation.id;
}

/**
 * Checks whether a conversation has a local draft under its unified session ID
 * or (for legacy main-chat composers) its parent Chat ID.
 */
export function hasConversationDraft(
  drafts: ReadonlySet<string> | ReadonlyMap<string, unknown> | undefined,
  conversation: Pick<Conversation, "id" | "chatId" | "kind">,
): boolean {
  if (!drafts) return false;
  if (drafts.has(conversation.id)) return true;
  return conversation.kind === "main" && drafts.has(conversation.chatId);
}

function keyFromStorageKey(name: string): string | null {
  if (name.startsWith(composerPrefix)) return name.slice(composerPrefix.length);
  if (name.startsWith(submissionPrefix))
    return name.slice(submissionPrefix.length);
  if (name.startsWith(legacyDraftPrefix))
    return name.slice(legacyDraftPrefix.length);
  return null;
}

function getStoredRaw(fullKey: string): string | null {
  attachStorageListener();
  if (rawStorageCache.has(fullKey)) return rawStorageCache.get(fullKey) ?? null;
  const value = localStorage.getItem(fullKey);
  rawStorageCache.set(fullKey, value);
  return value;
}

function setStoredRaw(fullKey: string, value: string) {
  attachStorageListener();
  if (rawStorageCache.get(fullKey) === value) return;
  rawStorageCache.set(fullKey, value);
  localStorage.setItem(fullKey, value);
}

function removeStoredRaw(fullKey: string) {
  attachStorageListener();
  if (rawStorageCache.has(fullKey) && rawStorageCache.get(fullKey) === null) {
    return;
  }
  rawStorageCache.set(fullKey, null);
  localStorage.removeItem(fullKey);
}

function parse<T>(raw: string | null): T | null {
  try {
    return raw === null ? null : JSON.parse(raw);
  } catch {
    return null;
  }
}

export function readSubmission(key: string) {
  const raw = getStoredRaw(submissionStorageKey(key));
  const cached = submissionCache.get(key);
  if (cached && cached.raw === raw) return cached.value;
  const value = parse<SendInput | ComparisonInput>(raw);
  submissionCache.set(key, { raw, value });
  return value;
}

function truncatePreview(text: string, limit = 120) {
  const normalized = text
    .replace(/^(?:&#32;|&#9;)/gm, " ")
    .replace(/\s+/g, " ")
    .trim();
  const chars = Array.from(normalized);
  if (chars.length <= limit) return normalized;
  return chars.slice(0, limit).join("") + "…";
}

function extractPromptText(doc: JSONContent) {
  const parts: string[] = [];
  let hasReference = false;
  function visit(node: JSONContent) {
    if (node.type === "text" && node.text) {
      parts.push(node.text);
      return;
    }
    if (node.type === "reference" && node.attrs?.reference) {
      hasReference = true;
      parts.push(referenceText(node.attrs.reference as Reference));
      return;
    }
    if (node.type === "hardBreak") {
      parts.push(" ");
      return;
    }
    if (node.content) {
      const before = parts.length;
      for (const child of node.content) visit(child);
      if (parts.length > before) parts.push(" ");
    }
  }
  visit(doc);
  return { text: parts.join(""), hasReference };
}

function sameDraftSummary(
  a: ComposerDraftSummary | null,
  b: ComposerDraftSummary | null,
) {
  if (a === b) return true;
  if (!a || !b) return false;
  return (
    a.text === b.text &&
    a.fileCount === b.fileCount &&
    a.firstFileName === b.firstFileName &&
    a.hasQuote === b.hasQuote &&
    a.quoteText === b.quoteText &&
    a.editing === b.editing &&
    a.pending === b.pending
  );
}

export function hasInput(draft: Draft) {
  if (draft.editing || draft.files.length || draft.quote) return true;
  const { text, hasReference } = extractPromptText(draft.content);
  return !!(text.trim() || hasReference);
}

export function sameDraftInput(a: Draft, b: Draft) {
  if (a === b) return true;
  if (
    a.files !== b.files &&
    (a.files.length !== b.files.length ||
      JSON.stringify(a.files) !== JSON.stringify(b.files))
  ) {
    return false;
  }
  if (
    a.quote !== b.quote &&
    JSON.stringify(a.quote) !== JSON.stringify(b.quote)
  ) {
    return false;
  }
  if (
    (a.editing ?? null) !== (b.editing ?? null) &&
    JSON.stringify(a.editing ?? null) !== JSON.stringify(b.editing ?? null)
  ) {
    return false;
  }
  return (
    a.content === b.content ||
    JSON.stringify(a.content) === JSON.stringify(b.content)
  );
}

function validUpdatedAt(value: unknown): number | undefined {
  return typeof value === "number" && Number.isFinite(value) && value > 0
    ? value
    : undefined;
}

export function draftUpdatedAtIso(updatedAt?: number): string | undefined {
  const valid = validUpdatedAt(updatedAt);
  return valid !== undefined ? new Date(valid).toISOString() : undefined;
}

function restoreComparisonSlots(
  saved: SavedDraft | null,
  comparison?: ComparisonInput,
): DraftComparisonSlot[] | undefined {
  if (saved?.content) {
    if (saved.comparisonSlots) return saved.comparisonSlots;
    if (saved.comparisonAgents) {
      return saved.comparisonAgents.map((agentId, index) => ({
        id: `legacy-${index}-${agentId}`,
        agentId,
        selection: saved.comparisonModels?.[agentId],
      }));
    }
    return undefined;
  }
  if (comparison?.contenders?.length) {
    return comparison.contenders.map((contender, index) => ({
      id: `pending-${index}-${contender.agentId}`,
      agentId: contender.agentId,
      selection: contender.selection,
    }));
  }
  if (comparison?.agentIds?.length) {
    return comparison.agentIds.map((agentId, index) => ({
      id: `pending-${index}-${agentId}`,
      agentId,
      selection: comparison.selections?.[agentId],
    }));
  }
  return undefined;
}

export function isComparisonInput(
  input: SendInput | ComparisonInput | null | undefined,
): input is ComparisonInput {
  return Boolean(input && ("contenders" in input || "agentIds" in input));
}

function restoreDraft(
  saved: SavedDraft | null,
  pending?: SendInput | ComparisonInput | null,
  legacyText = "",
  defaultTopic = defaultComposerTopic,
): Draft {
  const comparison = isComparisonInput(pending) ? pending : undefined;
  const send = pending && "operation" in pending ? pending : undefined;
  const comparisonSlots = restoreComparisonSlots(saved, comparison);
  const draft: Draft = {
    replyOriginId: saved?.replyOriginId,
    editing: saved?.editing && {
      ...saved.editing,
      previous: restoreDraft(saved.editing.previous),
    },
    workingCopyId: saved?.content
      ? saved.workingCopyId
      : (saved?.workingCopyId ?? send?.workingCopyId),
    comparisonSlots,
    comparisonMode: saved?.content
      ? saved.comparisonMode
      : comparison?.mode === "worktree" || comparison?.mode === "chat"
        ? comparison.mode
        : undefined,
    comparisonAgents: undefined,
    comparisonSelection: saved?.comparisonSelection,
    comparisonModels: undefined,
    comparisonSharedScope: saved?.content
      ? saved.comparisonSharedScope
      : comparison?.sharedScope,
    afterRunIds: saved?.content ? saved.afterRunIds : send?.afterRunIds,
    content:
      saved?.content ??
      textPrompt(
        saved?.text ?? legacyText,
        saved?.references ?? pending?.references,
      ),
    topic:
      saved?.topic ??
      (send ? send.operation === "topic" : defaultTopic),
    side: saved?.content
      ? saved.side
      : (saved?.side ?? Boolean(send?.handoffFromSessionId)),
    sessionSelection: saved?.sessionSelection,
    topicSelection: saved?.topicSelection,
    files: saved?.files ?? [],
    quote: saved?.quote === undefined ? (pending?.quote ?? null) : saved.quote,
    sourceNoteDraft: saved?.sourceNoteDraft,
  };
  // Old composers also saved implicit selections in their empty drafts.
  if (saved?.selection && (pending || hasInput(draft))) {
    const field =
      draft.topic && !draft.editing ? "topicSelection" : "sessionSelection";
    draft[field] ??= saved.selection;
  }
  return draft;
}

function readDraft(
  key: string,
  raw: string | null,
  pending = readSubmission(key),
  defaultTopic = defaultComposerTopic,
) {
  const legacyText = getStoredRaw(legacyDraftStorageKey(key)) ?? "";
  if (raw !== null && !pending && !legacyText) {
    const cached = draftCache.get(key);
    if (cached && cached.raw === raw) return cached.draft;
    const restored = restoreDraft(parse<SavedDraft>(raw), null, "", defaultTopic);
    draftCache.set(key, { raw, draft: restored });
    return restored;
  }
  return restoreDraft(parse<SavedDraft>(raw), pending, legacyText, defaultTopic);
}

function computeDraftSummary(
  key: string,
  rawComposer: string | null,
  rawSubmission: string | null,
  rawLegacy: string | null,
): ComposerDraftSummary | null {
  const pending = parse<SendInput | ComparisonInput>(rawSubmission);
  if (!rawComposer && !pending && !rawLegacy?.trim()) return null;
  const cached =
    rawComposer !== null && !pending && !rawLegacy
      ? draftCache.get(key)
      : undefined;
  const draft =
    cached && cached.raw === rawComposer
      ? cached.draft
      : restoreDraft(parse<SavedDraft>(rawComposer), pending, rawLegacy ?? "");
  const extracted = extractPromptText(draft.content);
  const text = truncatePreview(extracted.text || pending?.text || "");
  const fileCount = draft.files.length || pending?.attachmentIds?.length || 0;
  const firstFileName = draft.files[0]?.name;
  const quote = draft.quote ?? pending?.quote ?? null;
  const hasQuote = !!quote;
  const quoteText = quote?.text ? truncatePreview(quote.text, 80) : undefined;
  const editing = !!draft.editing;
  const hasPending = !!pending;
  if (
    !text &&
    !extracted.hasReference &&
    !fileCount &&
    !hasQuote &&
    !editing &&
    !hasPending
  ) {
    return null;
  }
  return {
    text,
    fileCount,
    firstFileName,
    hasQuote,
    quoteText,
    editing,
    pending: hasPending,
  };
}

function readComposerDraftEntry(key: string) {
  const rawComposer = getStoredRaw(storageKey(key));
  const rawSubmission = getStoredRaw(submissionStorageKey(key));
  const rawLegacy = getStoredRaw(legacyDraftStorageKey(key));
  const cached = summaryCache.get(key);
  if (
    cached &&
    cached.rawComposer === rawComposer &&
    cached.rawSubmission === rawSubmission &&
    cached.rawLegacy === rawLegacy
  ) {
    return cached;
  }
  if (rawComposer === null && rawSubmission === null && rawLegacy === null) {
    summaryCache.delete(key);
    draftCache.delete(key);
    return null;
  }
  const summary = computeDraftSummary(
    key,
    rawComposer,
    rawSubmission,
    rawLegacy,
  );
  const stableSummary =
    cached && sameDraftSummary(cached.summary, summary)
      ? cached.summary
      : summary;
  const cachedDraft =
    rawComposer !== null ? draftCache.get(key) : undefined;
  const updatedAt = stableSummary
    ? cachedDraft && cachedDraft.raw === rawComposer
      ? cachedDraft.updatedAt
      : validUpdatedAt(rawComposer ? parse<SavedDraft>(rawComposer)?.updatedAt : undefined)
    : undefined;
  const entry = {
    rawComposer,
    rawSubmission,
    rawLegacy,
    summary: stableSummary,
    updatedAt,
  };
  summaryCache.set(key, entry);
  return entry;
}

export function readComposerDraftSummary(
  key: string,
): ComposerDraftSummary | null {
  return readComposerDraftEntry(key)?.summary ?? null;
}

export function readComposerDraftUpdatedAt(key: string): number | undefined {
  const entry = readComposerDraftEntry(key);
  if (!entry?.summary) return undefined;
  const composerTime = entry.updatedAt ?? 0;
  const pendingTime = submissionUpdatedAt.get(key) ?? 0;
  const latest = Math.max(composerTime, pendingTime);
  return latest > 0 ? latest : undefined;
}

export function formatDraftPreview(
  summary: ComposerDraftSummary | null,
  t: (key: string, options?: Record<string, unknown>) => string,
): string {
  if (!summary) return "";
  if (summary.text) return summary.text;
  if (summary.fileCount > 0) {
    return summary.fileCount === 1 && summary.firstFileName
      ? t("agents.draftAttachment", { name: summary.firstFileName })
      : t("agents.draftAttachments", { count: summary.fileCount });
  }
  if (summary.hasQuote) {
    return summary.quoteText || t("agents.draftQuote");
  }
  if (summary.editing) {
    return t("agents.draftEditing");
  }
  return "";
}

export function hasStoredComposerInput(key: string) {
  return readComposerDraftSummary(key) !== null;
}

function scanDraftActivity(): Map<string, number> {
  const candidates = new Set<string>();
  for (let index = 0; index < localStorage.length; index++) {
    const name = localStorage.key(index);
    if (!name) continue;
    const key = keyFromStorageKey(name);
    if (key) candidates.add(key);
  }
  const active = new Map<string, number>();
  for (const key of candidates) {
    if (hasStoredComposerInput(key)) {
      active.set(key, readComposerDraftUpdatedAt(key) ?? 0);
    }
  }
  return active;
}

function sameKeySet(a: ReadonlySet<string>, b: ReadonlySet<string>) {
  if (a.size !== b.size) return false;
  for (const key of a) {
    if (!b.has(key)) return false;
  }
  return true;
}

function sameActivityMap(
  a: ReadonlyMap<string, number>,
  b: ReadonlyMap<string, number>,
) {
  if (a.size !== b.size) return false;
  for (const [key, value] of a) {
    if (b.get(key) !== value) return false;
  }
  return true;
}

function notifyDraftKeyListeners() {
  for (const listener of draftKeyListeners) listener();
}

function notifyDraftActivityListeners() {
  for (const listener of draftActivityListeners) listener();
}

function clearDraftActivityTimer() {
  if (draftActivityTimer !== null) {
    clearTimeout(draftActivityTimer);
    draftActivityTimer = null;
  }
}

function flushDraftActivitySnapshot() {
  clearDraftActivityTimer();
  if (!draftActivityCache) return;
  draftActivitySnapshot = new Map(draftActivityCache);
  notifyDraftActivityListeners();
}

function isLatestDraftKey(map: ReadonlyMap<string, number>, key: string) {
  const target = map.get(key);
  if (target === undefined) return false;
  for (const [otherKey, otherTime] of map) {
    if (otherKey !== key && otherTime >= target) return false;
  }
  return true;
}

function ensureDraftKeys(): ReadonlySet<string> {
  if (!draftKeysCache || !draftKeysSnapshot) {
    const active = draftActivityCache ?? scanDraftActivity();
    draftKeysCache = new Set(active.keys());
    draftKeysSnapshot = new Set(draftKeysCache);
  }
  return draftKeysSnapshot;
}

export function getComposerDraftActivitySnapshot(): ReadonlyMap<
  string,
  number
> {
  if (!draftActivityCache || !draftActivitySnapshot) {
    draftActivityCache = scanDraftActivity();
    draftActivitySnapshot = new Map(draftActivityCache);
  }
  return draftActivitySnapshot;
}

function syncDraftKey(key: string) {
  const present = hasStoredComposerInput(key);
  if (draftKeysCache && present !== draftKeysCache.has(key)) {
    if (present) draftKeysCache.add(key);
    else draftKeysCache.delete(key);
    draftKeysSnapshot = new Set(draftKeysCache);
    notifyDraftKeyListeners();
  }
  if (draftActivityCache) {
    const prevPresent = draftActivityCache.has(key);
    const prevTime = draftActivityCache.get(key);
    const nextTime = present ? (readComposerDraftUpdatedAt(key) ?? 0) : undefined;
    if (present !== prevPresent) {
      if (present) draftActivityCache.set(key, nextTime ?? 0);
      else draftActivityCache.delete(key);
      flushDraftActivitySnapshot();
    } else if (present && nextTime !== prevTime) {
      const wasLatest = isLatestDraftKey(draftActivityCache, key);
      draftActivityCache.set(key, nextTime ?? 0);
      if (!wasLatest || draftActivityListeners.size === 0) {
        flushDraftActivitySnapshot();
      } else if (
        prevTime !== undefined &&
        nextTime !== undefined &&
        nextTime - prevTime >= 15_000
      ) {
        clearDraftActivityTimer();
        draftActivityTimer = setTimeout(flushDraftActivitySnapshot, 1_000);
      }
    }
  }
}

export function syncAllComposerDrafts() {
  clearDraftActivityTimer();
  const previousKeys = new Set<string>(summaryCache.keys());
  if (draftKeysCache) {
    for (const key of draftKeysCache) previousKeys.add(key);
  }
  if (draftActivityCache) {
    for (const key of draftActivityCache.keys()) previousKeys.add(key);
  }
  summaryCache.clear();
  draftCache.clear();
  rawStorageCache.clear();
  submissionCache.clear();
  submissionUpdatedAt.clear();
  const nextActivity = scanDraftActivity();
  const nextKeys = new Set(nextActivity.keys());
  const keysChanged = !draftKeysCache || !sameKeySet(draftKeysCache, nextKeys);
  draftKeysCache = nextKeys;
  if (keysChanged || !draftKeysSnapshot) {
    draftKeysSnapshot = new Set(nextKeys);
    notifyDraftKeyListeners();
  }
  const activityChanged =
    !draftActivityCache || !sameActivityMap(draftActivityCache, nextActivity);
  draftActivityCache = nextActivity;
  if (activityChanged || !draftActivitySnapshot) {
    draftActivitySnapshot = new Map(nextActivity);
    notifyDraftActivityListeners();
  }
  const affected = new Set<string>(previousKeys);
  for (const key of nextKeys) affected.add(key);
  for (const key of affected) draftEvents.dispatchEvent(new Event(key));
}

function attachStorageListener() {
  if (storageListenerAttached || typeof window === "undefined") return;
  storageListenerAttached = true;
  window.addEventListener("storage", (event) => {
    if (event.storageArea && event.storageArea !== localStorage) return;
    if (event.key === null) {
      syncAllComposerDrafts();
      return;
    }
    const key = keyFromStorageKey(event.key);
    if (!key) return;
    rawStorageCache.delete(event.key);
    submissionCache.delete(key);
    draftCache.delete(key);
    syncDraftKey(key);
    draftEvents.dispatchEvent(new Event(key));
  });
}

export function saveSubmission(
  key: string,
  input: SendInput | ComparisonInput,
) {
  submissionUpdatedAt.set(key, Date.now());
  const raw = JSON.stringify(input);
  setStoredRaw(submissionStorageKey(key), raw);
  submissionCache.set(key, { raw, value: input });
  syncDraftKey(key);
  draftEvents.dispatchEvent(new Event(key));
}

export function clearSubmission(key: string) {
  submissionUpdatedAt.delete(key);
  if (getStoredRaw(submissionStorageKey(key)) === null) return;
  removeStoredRaw(submissionStorageKey(key));
  submissionCache.set(key, { raw: null, value: null });
  syncDraftKey(key);
  draftEvents.dispatchEvent(new Event(key));
}

export function saveComposerDraft(key: string, draft: Draft) {
  const hasContent = hasInput(draft);
  if (draft.replyOriginId && (!hasContent || !canMovePrompt(draft))) {
    draft = { ...draft, replyOriginId: undefined };
  }
  const previousRaw = getStoredRaw(storageKey(key));
  const cached =
    previousRaw !== null ? draftCache.get(key) : undefined;
  const cachedHit = cached && cached.raw === previousRaw ? cached : undefined;
  const previousDraft = cachedHit
    ? cachedHit.draft
    : previousRaw
      ? readDraft(key, previousRaw, null)
      : null;
  let updatedAt: number | undefined;
  if (hasContent) {
    const existingUpdatedAt = cachedHit
      ? cachedHit.updatedAt
      : validUpdatedAt(
          previousRaw ? parse<SavedDraft>(previousRaw)?.updatedAt : undefined,
        );
    if (
      previousDraft &&
      hasInput(previousDraft) &&
      sameDraftInput(previousDraft, draft) &&
      existingUpdatedAt !== undefined
    ) {
      updatedAt = existingUpdatedAt;
    } else {
      updatedAt = Date.now();
    }
  }
  const saved: SavedDraft =
    updatedAt !== undefined ? { ...draft, updatedAt } : draft;
  const raw = JSON.stringify(saved);
  draftCache.set(key, { raw, draft, updatedAt });
  setStoredRaw(storageKey(key), raw);
  removeStoredRaw(legacyDraftStorageKey(key));
  syncDraftKey(key);
  draftEvents.dispatchEvent(new Event(key));
}

// A second window may edit the draft or the new Chat while the POST is in
// flight. Move the follow-up only if the destination is still free.
export function finishFirstSendDraft(
  fromKey: string,
  toKey: string,
  sent: Draft,
  cleared: Draft,
) {
  const raw = getStoredRaw(storageKey(fromKey));
  const current = raw ? readDraft(fromKey, raw, null) : null;
  const followUp = current && !sameDraftInput(sent, current) && hasInput(current);
  const occupied = hasStoredComposerInput(toKey);
  if (!occupied) saveComposerDraft(toKey, followUp ? current : cleared);
  if (!followUp || !occupied) {
    saveComposerDraft(fromKey, { ...cleared, sessionSelection: undefined });
  }
}

export function clearComposerDraft(key: string) {
  const raw = getStoredRaw(storageKey(key));
  const current = raw ? readDraft(key, raw, null) : null;
  submissionUpdatedAt.delete(key);
  removeStoredRaw(submissionStorageKey(key));
  submissionCache.set(key, { raw: null, value: null });
  removeStoredRaw(legacyDraftStorageKey(key));
  if (
    current &&
    (current.sessionSelection ||
      current.topicSelection ||
      current.topic !== defaultComposerTopic)
  ) {
    const cleared: Draft = {
      content: textPrompt(""),
      topic: current.topic,
      sessionSelection: current.sessionSelection,
      topicSelection: current.topicSelection,
      files: [],
      quote: null,
    };
    const nextRaw = JSON.stringify(cleared);
    draftCache.set(key, { raw: nextRaw, draft: cleared });
    setStoredRaw(storageKey(key), nextRaw);
  } else {
    draftCache.delete(key);
    removeStoredRaw(storageKey(key));
  }
  syncDraftKey(key);
  draftEvents.dispatchEvent(new Event(key));
}

// Older versions kept a second draft under the expanded Chat. Keep both when
// they contain text: the older launcher draft can be recovered once Chat clears.
export function recoverTopicLauncherDraft(id: string, scope = "") {
  const chatId = scope + id;
  const old = `${scope}new-topic:${id}`;
  if (!hasStoredComposerInput(old) || hasStoredComposerInput(chatId)) return;
  const pending = readSubmission(old);
  const draft = readDraft(old, getStoredRaw(storageKey(old)), pending);
  if (pending) saveSubmission(chatId, pending);
  saveComposerDraft(chatId, { ...draft, topic: true });
  draftCache.delete(old);
  removeStoredRaw(storageKey(old));
  removeStoredRaw(submissionStorageKey(old));
  submissionCache.set(old, { raw: null, value: null });
  removeStoredRaw(legacyDraftStorageKey(old));
  syncDraftKey(old);
  draftEvents.dispatchEvent(new Event(old));
}

function canMovePrompt(draft: Draft) {
  return (
    !draft.editing &&
    !draft.files.length &&
    !draft.quote &&
    !draft.side &&
    !draft.comparisonSlots &&
    !draft.comparisonAgents &&
    !draft.afterRunIds &&
    !draft.workingCopyId
  );
}

// Moves plain unsent text/references when switching the destination Chat in
// place. Never overwrites an existing target draft or moves chat-scoped edits,
// quotes, uploaded attachments, or pending submissions.
export function transferComposerDraft(
  fromKey: string,
  toKey: string,
  replyOriginId?: string,
): boolean {
  if (fromKey === toKey) return false;
  if (readSubmission(fromKey)) return false;
  if (!hasStoredComposerInput(fromKey) || hasStoredComposerInput(toKey)) {
    return false;
  }
  const from = readDraft(fromKey, getStoredRaw(storageKey(fromKey)), null);
  if (!canMovePrompt(from)) return false;
  const to = readDraft(toKey, getStoredRaw(storageKey(toKey)), null);
  if (!canMovePrompt(to)) return false;
  saveComposerDraft(toKey, {
    ...to,
    content: from.content,
    sourceNoteDraft: from.sourceNoteDraft,
    replyOriginId,
    topic: replyOriginId ? true : from.topic,
  });
  clearComposerDraft(fromKey);
  return true;
}

// A list-native draft never follows the user into a topic. Return a borrowed
// reply to its owner even when the user opens a different topic next.
export function returnTopicReply(
  scope: string,
  agentId: string,
  conversations: readonly Pick<Conversation, "id" | "agentId">[],
) {
  const key = scope + draftChatId(agentId);
  if (readSubmission(key)) return;
  const raw = getStoredRaw(storageKey(key));
  if (!raw) return;
  const draft = readDraft(key, raw, null);
  const id = draft.replyOriginId;
  if (!id || !conversations.some((c) => c.id === id && c.agentId === agentId))
    return;
  if (!transferComposerDraft(key, scope + id)) {
    // Another editor already has input there. Keep both drafts independent.
    saveComposerDraft(key, { ...draft, replyOriginId: undefined });
  }
}

type DraftDirectory = Pick<Overview, "agents" | "chats" | "conversations">;

// Older desktop versions stored all devices under bare conversation IDs.
// Only move drafts when the directory identifies exactly one owner.
export function migrateDeviceDrafts(
  nodeId: string,
  target: DraftDirectory,
  others: DraftDirectory[],
) {
  const pending = new Set([...ensureDraftKeys()].filter((key) => !key.startsWith("node/")));
  if (!pending.size) return;
  function visit(source: DraftDirectory, accept: (key: string) => void) {
    for (const agent of source.agents ?? []) accept(draftChatId(agent.id));
    for (const chat of source.chats ?? []) {
      accept(chat.id);
      accept(`new-topic:${chat.id}`);
    }
    for (const item of source.conversations ?? []) {
      accept(item.id);
      accept(conversationDraftKey(item));
    }
  }
  for (const other of others) visit(other, (key) => pending.delete(key));
  if (!pending.size) return;
  const scope = deviceDraftPrefix(nodeId);
  visit(target, (key) => {
    if (!pending.delete(key)) return;
    const next = scope + key;
    const prefixes = [composerPrefix, submissionPrefix, legacyDraftPrefix];
    if (prefixes.some((prefix) => getStoredRaw(prefix + next) !== null)) return;
    for (const prefix of prefixes) {
      const raw = getStoredRaw(prefix + key);
      if (raw !== null) setStoredRaw(prefix + next, raw);
    }
    for (const prefix of prefixes) removeStoredRaw(prefix + key);
    syncDraftKey(key);
    syncDraftKey(next);
    draftEvents.dispatchEvent(new Event(key));
    draftEvents.dispatchEvent(new Event(next));
  });
}

export function useComposerDraft(key: string, defaultToMain = false) {
  const defaultTopic = defaultToMain ? false : defaultComposerTopic;
  const subscribe = useCallback(
    (notify: () => void) => {
      attachStorageListener();
      draftEvents.addEventListener(key, notify);
      return () => draftEvents.removeEventListener(key, notify);
    },
    [key],
  );
  const getSnapshot = useCallback(() => getStoredRaw(storageKey(key)), [key]);
  const raw = useSyncExternalStore(subscribe, getSnapshot);
  const draft = useMemo(
    () => readDraft(key, raw, undefined, defaultTopic),
    [key, raw, defaultTopic],
  );

  function currentDraft() {
    // Enter can flush the editor before React has rendered the final keystroke.
    const latest = getSnapshot();
    return latest === raw ? draft : readDraft(key, latest, undefined, defaultTopic);
  }

  function updateDraft(change: Draft | ((current: Draft) => Draft)) {
    // An upload or send can finish after the original composer has unmounted.
    const current = currentDraft();
    const next = typeof change === "function" ? change(current) : change;
    if (next !== current) saveComposerDraft(key, next);
  }

  return [draft, updateDraft, currentDraft] as const;
}

function subscribeDraftKeys(notify: () => void) {
  attachStorageListener();
  draftKeyListeners.add(notify);
  return () => {
    draftKeyListeners.delete(notify);
  };
}

export function useAllComposerDraftKeys(): ReadonlySet<string> {
  return useSyncExternalStore(subscribeDraftKeys, ensureDraftKeys);
}

export function scopeDraftKeys(
  keys: ReadonlySet<string>,
  scope: string,
): ReadonlySet<string> {
  if (scope) {
    const out = new Set<string>();
    for (const key of keys) {
      if (key.startsWith(scope)) out.add(key.slice(scope.length));
    }
    return out;
  }
  const out = new Set<string>();
  for (const key of keys) {
    if (!key.startsWith("node/")) out.add(key);
  }
  return out;
}

function subscribeDraftActivity(notify: () => void) {
  attachStorageListener();
  draftActivityListeners.add(notify);
  return () => {
    draftActivityListeners.delete(notify);
  };
}

const emptyDraftActivity: ReadonlyMap<string, number> = new Map();
const emptyDraftActivitySnapshot = () => emptyDraftActivity;

export function useAllComposerDraftActivity(
  enabled = true,
): ReadonlyMap<string, number> {
  return useSyncExternalStore(
    enabled ? subscribeDraftActivity : noopSubscribe,
    enabled ? getComposerDraftActivitySnapshot : emptyDraftActivitySnapshot,
  );
}

export function scopeDraftActivity(
  activity: ReadonlyMap<string, number>,
  scope: string,
): ReadonlyMap<string, number> {
  const scoped = new Map<string, number>();
  if (scope) {
    for (const [key, time] of activity) {
      if (key.startsWith(scope)) scoped.set(key.slice(scope.length), time);
    }
    return scoped;
  }
  for (const [key, time] of activity) {
    if (!key.startsWith("node/")) scoped.set(key, time);
  }
  return scoped;
}

export function useComposerDraftActivity(
  enabled = true,
): ReadonlyMap<string, number> {
  const scope = useDraftScope();
  const activity = useAllComposerDraftActivity(enabled);
  return useMemo(() => scopeDraftActivity(activity, scope), [activity, scope]);
}

const noopSubscribe = () => () => {};
const nullSnapshot = () => null;

export function useComposerDraftSummary(
  id?: string,
  scopeOverride?: string,
): ComposerDraftSummary | null {
  const scope = useDraftScope();
  const key = id && (scopeOverride ?? scope) + id;
  const subscribe = useCallback(
    (notify: () => void) => {
      if (!key) return () => {};
      attachStorageListener();
      draftEvents.addEventListener(key, notify);
      return () => draftEvents.removeEventListener(key, notify);
    },
    [key],
  );
  const getSnapshot = useCallback(
    () => (key ? readComposerDraftSummary(key) : null),
    [key],
  );
  return useSyncExternalStore(
    key ? subscribe : noopSubscribe,
    key ? getSnapshot : nullSnapshot,
  );
}
