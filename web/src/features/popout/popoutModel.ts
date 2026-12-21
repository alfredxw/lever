import { htmlPreviewTitle } from "../files/preview/htmlPreviewNavigation.ts";

export interface HtmlPopoutItem {
  src: string;
  title: string;
  filePath?: string;
}

export interface HtmlPopoutPayload {
  items: HtmlPopoutItem[];
  index: number;
}

export interface MediaPopoutItem {
  id?: string;
  src: string;
  name: string;
  kind?: "image" | "video";
  downloadUrl?: string;
  maxZoom?: number;
}

export interface MediaPopoutPayload {
  items: MediaPopoutItem[];
  index: number;
}

export interface NotePopoutPayload {
  noteId: string;
  hostId?: string;
  title?: string;
}

export interface PopoutTarget {
  kind: "html" | "media" | "note";
  key: string;
  path: string;
  title: string;
}

export interface StorageLike {
  getItem(key: string): string | null;
  setItem(key: string, value: string): void;
  removeItem(key: string): void;
}

const PAYLOAD_PREFIX = "lever:popout:v1:";
const PAYLOAD_INDEX_KEY = "lever:popout:v1:index";
const MAX_PAYLOAD_ENTRIES = 24;
const PAYLOAD_TTL_MS = 24 * 60 * 60 * 1000;
const MAX_URL_PARAM_LENGTH = 2048;

const CONTROL_CHAR_RE = /[\u0000-\u001f\u007f]/;
const SAFE_DATA_IMAGE_RE =
  /^data:image\/(?:svg\+xml|png|jpeg|jpg|webp|gif|avif|bmp|x-icon)(?:;[^,]*)?,/i;
const CHAT_PREVIEW_ENDPOINT_RE =
  /^\/api\/(?:nodes\/[^/]+\/)?(?:(?:(?:runs|attachments)\/[^/]+|shared-conversations\/[^/]+\/[^/]+)\/preview|visualizations)$/;
const FILE_PREVIEW_ENDPOINT_RE =
  /^\/api\/(?:nodes\/[^/]+\/)?(?:(?:agents|skills)\/[^/]+\/file|host-file)$/;

interface PopoutPayloadMap {
  html: HtmlPopoutPayload;
  media: MediaPopoutPayload;
}

type StoredPayloadEnvelope =
  | { kind: "html"; savedAt: number; payload: HtmlPopoutPayload }
  | { kind: "media"; savedAt: number; payload: MediaPopoutPayload };

interface PayloadIndexEntry {
  id: string;
  savedAt: number;
}

function fnv1aHex(input: string): string {
  let hash = 0x811c9dc5;
  for (let i = 0; i < input.length; i++) {
    hash ^= input.charCodeAt(i);
    hash = Math.imul(hash, 0x01000193) >>> 0;
  }
  return hash.toString(16).padStart(8, "0");
}

function defaultStorage(): StorageLike | undefined {
  return typeof localStorage !== "undefined" ? localStorage : undefined;
}

function isSafeApiRelativePath(raw: string): boolean {
  if (
    !raw ||
    raw.length > 8192 ||
    !raw.startsWith("/api/") ||
    raw.startsWith("//") ||
    raw.includes("\\") ||
    CONTROL_CHAR_RE.test(raw)
  ) {
    return false;
  }
  try {
    const parsed = new URL(raw, "http://lever.invalid");
    return (
      parsed.origin === "http://lever.invalid" &&
      parsed.pathname.startsWith("/api/")
    );
  } catch {
    return false;
  }
}

export function isRemoteApiPath(src: string): boolean {
  return src.startsWith("/api/nodes/");
}

export function supportsPreviewInfoApi(src: string): boolean {
  if (!isSafeApiRelativePath(src)) return false;
  try {
    const parsed = new URL(src, "http://lever.invalid");
    return CHAT_PREVIEW_ENDPOINT_RE.test(parsed.pathname);
  } catch {
    return false;
  }
}

export function isSafeHtmlPopoutSrc(src: string): boolean {
  if (!isSafeApiRelativePath(src)) return false;
  try {
    const parsed = new URL(src, "http://lever.invalid");
    if (CHAT_PREVIEW_ENDPOINT_RE.test(parsed.pathname)) {
      const path = parsed.searchParams.get("path");
      if (!path || path.length > 4096 || !/\.html?$/i.test(path)) return false;
      if (parsed.pathname.endsWith("/visualizations")) {
        const kind = parsed.searchParams.get("kind");
        return kind === null || kind === "visualization";
      }
      const kind = parsed.searchParams.get("kind");
      return kind === "html" || kind === "visualization";
    }
    if (FILE_PREVIEW_ENDPOINT_RE.test(parsed.pathname)) {
      return parsed.searchParams.get("preview") === "html";
    }
    return false;
  } catch {
    return false;
  }
}

export function isSafeMediaPopoutSrc(src: string): boolean {
  if (!src || CONTROL_CHAR_RE.test(src)) return false;
  if (src.startsWith("/api/")) {
    return isSafeApiRelativePath(src);
  }
  if (SAFE_DATA_IMAGE_RE.test(src)) {
    return true;
  }
  if (/^https?:\/\//i.test(src)) {
    if (src.length > 8192) return false;
    try {
      const parsed = new URL(src);
      return (
        (parsed.protocol === "http:" || parsed.protocol === "https:") &&
        Boolean(parsed.hostname) &&
        parsed.username === "" &&
        parsed.password === ""
      );
    } catch {
      return false;
    }
  }
  return false;
}

export function htmlPopoutKey(src: string): string {
  try {
    const parsed = new URL(src, "http://lever.invalid");
    parsed.hash = "";
    parsed.searchParams.delete("revision");
    parsed.searchParams.delete("version");
    const canonical = `${parsed.pathname}${parsed.search}`;
    return canonical.length <= 420
      ? `html:${canonical}`
      : `html:h:${fnv1aHex(canonical)}`;
  } catch {
    return `html:h:${fnv1aHex(src)}`;
  }
}

export function mediaPopoutKey(item: MediaPopoutItem): string {
  const kind = item.kind === "video" ? "video" : "image";
  if (item.src.startsWith("data:")) {
    return `media:${kind}:inline:${fnv1aHex(item.src)}`;
  }
  const canonical = `${kind}:${item.src}`;
  return canonical.length <= 420
    ? `media:${canonical}`
    : `media:${kind}:h:${fnv1aHex(item.src)}`;
}

function readIndex(storage: StorageLike): PayloadIndexEntry[] {
  try {
    const raw = storage.getItem(PAYLOAD_INDEX_KEY);
    if (!raw) return [];
    const parsed = JSON.parse(raw);
    if (!Array.isArray(parsed)) return [];
    return parsed.filter(
      (entry): entry is PayloadIndexEntry =>
        Boolean(entry) &&
        typeof entry.id === "string" &&
        typeof entry.savedAt === "number",
    );
  } catch {
    return [];
  }
}

function writeIndex(storage: StorageLike, entries: PayloadIndexEntry[]): void {
  try {
    storage.setItem(PAYLOAD_INDEX_KEY, JSON.stringify(entries));
  } catch {
    // Non-fatal storage index write failure.
  }
}

function pruneExpired(
  storage: StorageLike,
  entries: PayloadIndexEntry[],
  now: number,
): PayloadIndexEntry[] {
  const fresh: PayloadIndexEntry[] = [];
  for (const entry of entries) {
    if (now - entry.savedAt > PAYLOAD_TTL_MS) {
      try {
        storage.removeItem(PAYLOAD_PREFIX + entry.id);
      } catch {
        // Ignore cleanup errors.
      }
    } else {
      fresh.push(entry);
    }
  }
  return fresh;
}

export function savePopoutPayload(
  envelope: StoredPayloadEnvelope,
  storage: StorageLike | undefined = defaultStorage(),
  now = Date.now(),
): string | null {
  if (!storage) return null;
  const id =
    typeof crypto !== "undefined" && typeof crypto.randomUUID === "function"
      ? crypto.randomUUID()
      : `${now.toString(36)}-${Math.random().toString(36).slice(2, 10)}`;
  const serialized = JSON.stringify({ ...envelope, savedAt: now });
  let index = pruneExpired(storage, readIndex(storage), now);

  while (index.length >= MAX_PAYLOAD_ENTRIES) {
    const oldest = index.shift();
    if (oldest) {
      try {
        storage.removeItem(PAYLOAD_PREFIX + oldest.id);
      } catch {
        // Ignore.
      }
    }
  }

  while (true) {
    try {
      storage.setItem(PAYLOAD_PREFIX + id, serialized);
      index.push({ id, savedAt: now });
      writeIndex(storage, index);
      return id;
    } catch {
      const oldest = index.shift();
      if (!oldest) return null;
      try {
        storage.removeItem(PAYLOAD_PREFIX + oldest.id);
      } catch {
        // Ignore.
      }
    }
  }
}

export function loadPopoutPayload<K extends keyof PopoutPayloadMap>(
  kind: K,
  id: string,
  storage: StorageLike | undefined = defaultStorage(),
  now = Date.now(),
): PopoutPayloadMap[K] | null {
  if (!storage || !id || CONTROL_CHAR_RE.test(id)) return null;
  try {
    const raw = storage.getItem(PAYLOAD_PREFIX + id);
    if (!raw) return null;
    const parsed = JSON.parse(raw) as Partial<StoredPayloadEnvelope>;
    if (parsed.kind !== kind || !parsed.payload) return null;
    if (typeof parsed.savedAt === "number" && now - parsed.savedAt > PAYLOAD_TTL_MS) {
      storage.removeItem(PAYLOAD_PREFIX + id);
      return null;
    }
    return parsed.payload as PopoutPayloadMap[K];
  } catch {
    return null;
  }
}

function sanitizeHtmlItems(items: readonly HtmlPopoutItem[]): HtmlPopoutItem[] {
  const out: HtmlPopoutItem[] = [];
  for (const item of items) {
    if (!item || typeof item.src !== "string" || !isSafeHtmlPopoutSrc(item.src)) {
      continue;
    }
    const fallbackTitle = htmlPreviewTitle(
      new URL(item.src, "http://lever.invalid").searchParams.get("path") ?? "",
    );
    out.push({
      src: item.src,
      title: (item.title || fallbackTitle || "HTML Preview").trim(),
      ...(item.filePath && !CONTROL_CHAR_RE.test(item.filePath)
        ? { filePath: item.filePath }
        : {}),
    });
  }
  return out;
}

function sanitizeMediaItems(items: readonly MediaPopoutItem[]): MediaPopoutItem[] {
  const out: MediaPopoutItem[] = [];
  for (const item of items) {
    if (!item || typeof item.src !== "string" || !isSafeMediaPopoutSrc(item.src)) {
      continue;
    }
    const kind = item.kind === "video" ? "video" : "image";
    const downloadUrl =
      item.downloadUrl && isSafeMediaPopoutSrc(item.downloadUrl)
        ? item.downloadUrl
        : undefined;
    const maxZoom =
      typeof item.maxZoom === "number" &&
      Number.isFinite(item.maxZoom) &&
      item.maxZoom >= 1 &&
      item.maxZoom <= 16
        ? item.maxZoom
        : undefined;
    out.push({
      ...(item.id ? { id: item.id } : {}),
      src: item.src,
      name: (item.name || (kind === "video" ? "Video" : "Image")).trim(),
      kind,
      ...(downloadUrl ? { downloadUrl } : {}),
      ...(maxZoom ? { maxZoom } : {}),
    });
  }
  return out;
}

export function buildHtmlPopoutTarget(
  input: HtmlPopoutPayload,
  storage: StorageLike | undefined = defaultStorage(),
  now = Date.now(),
): PopoutTarget | null {
  const items = sanitizeHtmlItems(input.items);
  if (items.length === 0) return null;
  const index = Math.min(Math.max(0, Math.floor(input.index)), items.length - 1);
  const active = items[index]!;
  const params = new URLSearchParams();

  if (active.src.length <= MAX_URL_PARAM_LENGTH) {
    params.set("src", active.src);
    params.set("title", active.title);
    if (active.filePath && active.filePath.length <= 1024) {
      params.set("filePath", active.filePath);
    }
  }
  if (items.length > 1 || active.src.length > MAX_URL_PARAM_LENGTH) {
    const payloadId = savePopoutPayload(
      { kind: "html", savedAt: now, payload: { items, index } },
      storage,
      now,
    );
    if (payloadId) params.set("p", payloadId);
  }
  return {
    kind: "html",
    key: htmlPopoutKey(active.src),
    path: `/popout/html?${params.toString()}`,
    title: active.title,
  };
}

export function parseHtmlPopoutLocation(
  search: string,
  storage: StorageLike | undefined = defaultStorage(),
  now = Date.now(),
): HtmlPopoutPayload | null {
  const params = new URLSearchParams(search);
  const payloadId = params.get("p");
  const querySrc = params.get("src") ?? "";
  const queryTitle = params.get("title") ?? "";
  const queryFilePath = params.get("filePath") ?? undefined;

  if (payloadId) {
    const stored = loadPopoutPayload("html", payloadId, storage, now);
    if (stored && Array.isArray(stored.items)) {
      const items = sanitizeHtmlItems(stored.items);
      if (items.length > 0) {
        let index = Math.min(
          Math.max(0, Math.floor(stored.index ?? 0)),
          items.length - 1,
        );
        if (querySrc && isSafeHtmlPopoutSrc(querySrc)) {
          const matched = items.findIndex((item) => item.src === querySrc);
          if (matched >= 0) index = matched;
        }
        return { items, index };
      }
    }
  }

  if (!isSafeHtmlPopoutSrc(querySrc)) return null;
  const items = sanitizeHtmlItems([
    { src: querySrc, title: queryTitle, filePath: queryFilePath },
  ]);
  if (items.length === 0) return null;
  return { items, index: 0 };
}

export function buildMediaPopoutTarget(
  input: MediaPopoutPayload,
  storage: StorageLike | undefined = defaultStorage(),
  now = Date.now(),
): PopoutTarget | null {
  const items = sanitizeMediaItems(input.items);
  if (items.length === 0) return null;
  const index = Math.min(Math.max(0, Math.floor(input.index)), items.length - 1);
  const active = items[index]!;
  const params = new URLSearchParams();
  const inlineOnly = active.src.startsWith("data:") || active.src.length > MAX_URL_PARAM_LENGTH;

  if (!inlineOnly) {
    params.set("kind", active.kind === "video" ? "video" : "image");
    params.set("src", active.src);
    params.set("name", active.name);
    if (active.downloadUrl && active.downloadUrl.length <= MAX_URL_PARAM_LENGTH) {
      params.set("downloadUrl", active.downloadUrl);
    }
    if (active.maxZoom) {
      params.set("maxZoom", String(active.maxZoom));
    }
  } else {
    params.set("name", active.name);
  }

  if (inlineOnly || items.length > 1) {
    const payloadId = savePopoutPayload(
      { kind: "media", savedAt: now, payload: { items, index } },
      storage,
      now,
    );
    if (!payloadId && inlineOnly) return null;
    if (payloadId) params.set("p", payloadId);
  }

  return {
    kind: "media",
    key: mediaPopoutKey(active),
    path: `/popout/media?${params.toString()}`,
    title: active.name,
  };
}

export function parseMediaPopoutLocation(
  search: string,
  storage: StorageLike | undefined = defaultStorage(),
  now = Date.now(),
): MediaPopoutPayload | null {
  const params = new URLSearchParams(search);
  const payloadId = params.get("p");
  if (payloadId) {
    const stored = loadPopoutPayload("media", payloadId, storage, now);
    if (stored && Array.isArray(stored.items)) {
      const items = sanitizeMediaItems(stored.items);
      if (items.length > 0) {
        const index = Math.min(
          Math.max(0, Math.floor(stored.index ?? 0)),
          items.length - 1,
        );
        return { items, index };
      }
    }
  }

  const src = params.get("src") ?? "";
  if (!isSafeMediaPopoutSrc(src)) return null;
  const kind = params.get("kind") === "video" ? "video" : "image";
  const name = params.get("name") ?? "";
  const downloadUrl = params.get("downloadUrl") ?? undefined;
  const rawMaxZoom = Number(params.get("maxZoom"));
  const maxZoom =
    Number.isFinite(rawMaxZoom) && rawMaxZoom >= 1 && rawMaxZoom <= 16
      ? rawMaxZoom
      : undefined;
  const items = sanitizeMediaItems([
    { src, name, kind, downloadUrl, maxZoom },
  ]);
  if (items.length === 0) return null;
  return { items, index: 0 };
}

export function popoutBrowserWindowName(key: string): string {
  return `lever-popout-${fnv1aHex(key)}`;
}

export function isSafeNoteId(id: string | undefined): id is string {
  return (
    typeof id === "string" &&
    id.trim().length > 0 &&
    id.length <= 256 &&
    !CONTROL_CHAR_RE.test(id)
  );
}

export function isSafeHostId(id: string | undefined): id is string {
  return (
    typeof id === "string" &&
    id.trim().length > 0 &&
    id.length <= 160 &&
    !id.includes("/") &&
    !id.includes("\\") &&
    !CONTROL_CHAR_RE.test(id)
  );
}

export function notePopoutKey(
  hostId: string | undefined,
  noteId: string,
): string {
  const normalizedHost =
    hostId && hostId !== "local" && isSafeHostId(hostId)
      ? hostId.trim()
      : "local";
  return `note:${normalizedHost}:${noteId.trim()}`;
}

export function buildNotePopoutTarget(
  input: NotePopoutPayload,
): PopoutTarget | null {
  if (!isSafeNoteId(input.noteId)) return null;
  const noteId = input.noteId.trim();
  const hostId =
    input.hostId && input.hostId !== "local" && isSafeHostId(input.hostId)
      ? input.hostId.trim()
      : undefined;
  const title = (input.title ?? "").replace(/[\u0000-\u001f\u007f]+/g, " ").trim();
  const params = new URLSearchParams({ id: noteId });
  if (hostId) params.set("host", hostId);
  if (title) params.set("title", title.slice(0, 160));
  return {
    kind: "note",
    key: notePopoutKey(hostId, noteId),
    path: `/popout/note?${params.toString()}`,
    title: title || "Note",
  };
}

export function parseNotePopoutLocation(search: string): NotePopoutPayload | null {
  const params = new URLSearchParams(search);
  const noteId = params.get("id")?.trim() ?? "";
  if (!isSafeNoteId(noteId)) return null;
  const rawHost = params.get("host")?.trim();
  const hostId =
    rawHost && rawHost !== "local" && isSafeHostId(rawHost)
      ? rawHost
      : undefined;
  const title = params.get("title")?.trim() || undefined;
  return {
    noteId,
    ...(hostId ? { hostId } : {}),
    ...(title ? { title } : {}),
  };
}

export function buildCloudNoteUrl(
  input: NotePopoutPayload,
  currentLocation?: { pathname: string; search: string },
): string | null {
  if (!isSafeNoteId(input.noteId)) return null;
  const params = new URLSearchParams({ note: input.noteId.trim() });
  if (input.hostId && input.hostId !== "local" && isSafeHostId(input.hostId)) {
    params.set("host", input.hostId.trim());
  }
  const basePath = currentLocation?.pathname ?? "/";
  const baseSearch = currentLocation?.search ?? "";
  return `${basePath}${baseSearch}#/works?${params.toString()}`;
}
