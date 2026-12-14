import type { PeerUsageOverview } from "@/api/hub.gen";

const STORAGE_KEY = "lever:peer-usage-cache:v1";
const MAX_ENTRIES = 32;
const MAX_AGE_MS = 7 * 24 * 60 * 60 * 1000;

interface CachedPeerUsageRecord {
  pubKey: string;
  overview: PeerUsageOverview;
  savedAt: number;
}

type CacheStore = Record<string, CachedPeerUsageRecord>;

interface StorageLike {
  getItem(key: string): string | null;
  setItem(key: string, value: string): void;
  removeItem(key: string): void;
}

function defaultStorage(): StorageLike | null {
  try {
    return typeof localStorage !== "undefined" ? localStorage : null;
  } catch {
    return null;
  }
}

function pubKeyTag(publicKey?: string): string {
  const trimmed = publicKey?.trim() ?? "";
  return trimmed.slice(0, 32);
}

function readStore(storage: StorageLike | null): CacheStore {
  if (!storage) return {};
  try {
    const raw = storage.getItem(STORAGE_KEY);
    if (!raw) return {};
    const parsed = JSON.parse(raw);
    if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
      return {};
    }
    return parsed as CacheStore;
  } catch {
    return {};
  }
}

function writeStore(storage: StorageLike | null, store: CacheStore): void {
  if (!storage) return;
  try {
    const keys = Object.keys(store);
    if (keys.length === 0) {
      storage.removeItem(STORAGE_KEY);
      return;
    }
    storage.setItem(STORAGE_KEY, JSON.stringify(store));
  } catch {
    // Ignore storage quota or private-mode failures.
  }
}

export function readCachedPeerUsage(
  nodeId: string,
  publicKey?: string,
  now = Date.now(),
  storage: StorageLike | null = defaultStorage(),
): PeerUsageOverview | undefined {
  if (!nodeId) return undefined;
  const store = readStore(storage);
  const entry = store[nodeId];
  if (!entry || !entry.overview) return undefined;
  if (now - entry.savedAt > MAX_AGE_MS) {
    delete store[nodeId];
    writeStore(storage, store);
    return undefined;
  }
  const expectedTag = pubKeyTag(publicKey);
  if (expectedTag && entry.pubKey && entry.pubKey !== expectedTag) {
    delete store[nodeId];
    writeStore(storage, store);
    return undefined;
  }
  return entry.overview;
}

export function writeCachedPeerUsage(
  nodeId: string,
  publicKey: string | undefined,
  overview: PeerUsageOverview,
  now = Date.now(),
  storage: StorageLike | null = defaultStorage(),
): void {
  if (!nodeId || !overview) return;
  const store = readStore(storage);
  store[nodeId] = {
    pubKey: pubKeyTag(publicKey),
    overview,
    savedAt: now,
  };
  const entries = Object.entries(store).filter(
    ([, item]) => item && now - item.savedAt <= MAX_AGE_MS,
  );
  if (entries.length > MAX_ENTRIES) {
    entries.sort((a, b) => b[1].savedAt - a[1].savedAt);
    entries.length = MAX_ENTRIES;
  }
  const trimmed: CacheStore = {};
  for (const [id, item] of entries) {
    trimmed[id] = item;
  }
  writeStore(storage, trimmed);
}

export function pruneCachedPeerUsage(
  activeNodeIds: ReadonlySet<string>,
  storage: StorageLike | null = defaultStorage(),
): void {
  const store = readStore(storage);
  let changed = false;
  for (const id of Object.keys(store)) {
    if (!activeNodeIds.has(id)) {
      delete store[id];
      changed = true;
    }
  }
  if (changed) writeStore(storage, store);
}
