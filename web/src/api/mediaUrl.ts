import { useEffect, useState } from "react";
import {
  fetchApiBlob,
  hasNodeBlobFetcher,
  onNodeBlobFetcherChange,
} from "./client.ts";

const MAX_CACHED_OBJECT_URLS = 192;
const MAX_CACHED_BYTES = 32 * 1024 * 1024;

interface CachedObjectUrl {
  blobUrl: string;
  size: number;
}

interface InflightBlobFetch {
  promise: Promise<string>;
  controller: AbortController;
  waiters: number;
  claimed: boolean;
}

const objectUrlCache = new Map<string, CachedObjectUrl>();
const uncachedBlobUrls = new Set<string>();
const activeBlobRefs = new Map<string, number>();
const pendingRevokeUrls = new Set<string>();
const inflightFetches = new Map<string, InflightBlobFetch>();
let cachedBytesTotal = 0;

export function retainBlobUrl(rawBlobUrl: string) {
  const blobUrl = splitFragment(rawBlobUrl).base;
  activeBlobRefs.set(blobUrl, (activeBlobRefs.get(blobUrl) ?? 0) + 1);
}

export function releaseBlobUrl(rawBlobUrl: string) {
  const blobUrl = splitFragment(rawBlobUrl).base;
  const next = (activeBlobRefs.get(blobUrl) ?? 0) - 1;
  if (next > 0) {
    activeBlobRefs.set(blobUrl, next);
    return;
  }
  activeBlobRefs.delete(blobUrl);
  const shouldRevoke =
    pendingRevokeUrls.delete(blobUrl) || uncachedBlobUrls.delete(blobUrl);
  if (shouldRevoke) {
    URL.revokeObjectURL(blobUrl);
  }
}

function revokeOrDefer(blobUrl: string) {
  if ((activeBlobRefs.get(blobUrl) ?? 0) > 0) {
    pendingRevokeUrls.add(blobUrl);
  } else {
    uncachedBlobUrls.delete(blobUrl);
    URL.revokeObjectURL(blobUrl);
  }
}

function isManagedBlobUrl(rawUrl: string): boolean {
  if (!rawUrl.startsWith("blob:")) return false;
  const base = splitFragment(rawUrl).base;
  if (
    uncachedBlobUrls.has(base) ||
    activeBlobRefs.has(base) ||
    pendingRevokeUrls.has(base)
  ) {
    return true;
  }
  for (const entry of objectUrlCache.values()) {
    if (entry.blobUrl === base) return true;
  }
  return false;
}

function clearObjectUrlCache() {
  for (const entry of objectUrlCache.values()) {
    revokeOrDefer(entry.blobUrl);
  }
  objectUrlCache.clear();
  cachedBytesTotal = 0;
  for (const blobUrl of [...uncachedBlobUrls]) {
    revokeOrDefer(blobUrl);
  }
  uncachedBlobUrls.clear();
  for (const inflight of inflightFetches.values()) {
    inflight.controller.abort();
  }
  inflightFetches.clear();
}

onNodeBlobFetcherChange(clearObjectUrlCache);

function splitFragment(url: string): { base: string; fragment: string } {
  const idx = url.indexOf("#");
  if (idx < 0) return { base: url, fragment: "" };
  return { base: url.slice(0, idx), fragment: url.slice(idx) };
}

function touchObjectUrl(key: string): string | undefined {
  const entry = objectUrlCache.get(key);
  if (!entry) return undefined;
  // Refresh LRU recency so active sidebar avatars across hosts stay warm.
  objectUrlCache.delete(key);
  objectUrlCache.set(key, entry);
  return entry.blobUrl;
}

function evictIfNeeded(protectedKey?: string) {
  if (
    objectUrlCache.size <= MAX_CACHED_OBJECT_URLS &&
    cachedBytesTotal <= MAX_CACHED_BYTES
  ) {
    return;
  }
  // Prefer evicting unreferenced oldest entries first so mounted <img> elements never break.
  for (const [key, entry] of objectUrlCache) {
    if (
      objectUrlCache.size <= MAX_CACHED_OBJECT_URLS &&
      cachedBytesTotal <= MAX_CACHED_BYTES
    ) {
      return;
    }
    if (key === protectedKey) continue;
    if ((activeBlobRefs.get(entry.blobUrl) ?? 0) > 0) continue;
    objectUrlCache.delete(key);
    cachedBytesTotal = Math.max(0, cachedBytesTotal - entry.size);
    URL.revokeObjectURL(entry.blobUrl);
  }
  // If still over budget (all entries referenced), evict oldest from index and defer revoke until unmount.
  for (const [key, entry] of objectUrlCache) {
    if (
      objectUrlCache.size <= MAX_CACHED_OBJECT_URLS &&
      cachedBytesTotal <= MAX_CACHED_BYTES
    ) {
      return;
    }
    if (key === protectedKey) continue;
    objectUrlCache.delete(key);
    cachedBytesTotal = Math.max(0, cachedBytesTotal - entry.size);
    revokeOrDefer(entry.blobUrl);
  }
}

function rememberObjectUrl(key: string, blobUrl: string, size: number) {
  const existing = objectUrlCache.get(key);
  if (existing) {
    objectUrlCache.delete(key);
    cachedBytesTotal = Math.max(0, cachedBytesTotal - existing.size);
    if (existing.blobUrl !== blobUrl) {
      revokeOrDefer(existing.blobUrl);
    }
  }
  if (size > MAX_CACHED_BYTES) {
    uncachedBlobUrls.add(blobUrl);
    return;
  }
  objectUrlCache.set(key, { blobUrl, size });
  cachedBytesTotal += size;
  evictIfNeeded(key);
}

async function resolveApiBlobUrlInternal(
  url: string,
  signal: AbortSignal | undefined,
  retainForCaller: boolean,
): Promise<string> {
  if (!hasNodeBlobFetcher() || !url.startsWith("/api/nodes/")) {
    return url;
  }
  const { base, fragment } = splitFragment(url);
  const cached = touchObjectUrl(base);
  if (cached) {
    if (retainForCaller) retainBlobUrl(cached);
    return cached + fragment;
  }
  if (signal?.aborted) {
    throw new DOMException("The operation was aborted.", "AbortError");
  }
  let inflight = inflightFetches.get(base);
  if (!inflight) {
    const controller = new AbortController();
    const entry: InflightBlobFetch = {
      promise: undefined as unknown as Promise<string>,
      controller,
      waiters: 0,
      claimed: false,
    };
    entry.promise = fetchApiBlob(base, controller.signal)
      .then(({ blob }) => {
        if (entry.waiters <= 0) {
          throw new DOMException("The operation was aborted.", "AbortError");
        }
        const blobUrl = URL.createObjectURL(blob);
        rememberObjectUrl(base, blobUrl, blob.size);
        return blobUrl;
      })
      .finally(() => {
        if (inflightFetches.get(base) === entry) {
          inflightFetches.delete(base);
        }
      });
    inflight = entry;
    inflightFetches.set(base, inflight);
  }
  inflight.waiters += 1;
  let waiterReleased = false;
  const releaseWaiter = () => {
    if (waiterReleased) return;
    waiterReleased = true;
    inflight!.waiters = Math.max(0, inflight!.waiters - 1);
    if (inflight!.waiters <= 0 && inflightFetches.get(base) === inflight) {
      inflight!.controller.abort();
      inflightFetches.delete(base);
    }
  };
  const onAbort = () => {
    releaseWaiter();
  };
  signal?.addEventListener("abort", onAbort, { once: true });
  try {
    const resolved = await inflight.promise;
    if (signal?.aborted) {
      if (
        !inflight.claimed &&
        inflight.waiters <= 0 &&
        (activeBlobRefs.get(resolved) ?? 0) === 0 &&
        uncachedBlobUrls.delete(resolved)
      ) {
        URL.revokeObjectURL(resolved);
      }
      throw new DOMException("The operation was aborted.", "AbortError");
    }
    inflight.claimed = true;
    if (retainForCaller) {
      retainBlobUrl(resolved);
    }
    return resolved + fragment;
  } finally {
    signal?.removeEventListener("abort", onAbort);
    releaseWaiter();
  }
}

export async function resolveApiBlobUrl(
  url: string,
  signal?: AbortSignal,
): Promise<string> {
  return resolveApiBlobUrlInternal(url, signal, false);
}

export async function resolveRetainedApiBlobUrl(
  url: string,
  signal?: AbortSignal,
): Promise<string> {
  return resolveApiBlobUrlInternal(url, signal, true);
}

/**
 * Resolves a Lever API resource URL for `<img>`, `<video>`, `<object>`, or file
 * previews. In Local Desktop and Hub modes this returns `url` synchronously with
 * zero overhead; in Cloud Web E2EE mode it fetches binary data over the encrypted
 * tunnel and returns a cached `blob:` ObjectURL.
 */
export function useResolvedApiUrl(url?: string): string | undefined {
  const needsE2EE =
    Boolean(url) && hasNodeBlobFetcher() && url!.startsWith("/api/nodes/");
  const managedBlob =
    !needsE2EE && Boolean(url) && isManagedBlobUrl(url!)
      ? splitFragment(url!).base
      : undefined;
  const baseKey = needsE2EE ? splitFragment(url!).base : "";
  const fragment = needsE2EE ? splitFragment(url!).fragment : "";
  const cached = needsE2EE ? objectUrlCache.get(baseKey)?.blobUrl : undefined;

  const [resolved, setResolved] = useState<{ key: string; blobUrl: string }>();

  const activeBlobUrl = needsE2EE
    ? (cached ?? (resolved?.key === baseKey ? resolved.blobUrl : undefined))
    : managedBlob;

  useEffect(() => {
    if (!activeBlobUrl) return;
    retainBlobUrl(activeBlobUrl);
    return () => {
      releaseBlobUrl(activeBlobUrl);
    };
  }, [activeBlobUrl]);

  useEffect(() => {
    if (!needsE2EE || !baseKey) return;
    if (touchObjectUrl(baseKey)) return;
    const controller = new AbortController();
    let active = true;
    let ownedBlobUrl: string | undefined;
    void resolveApiBlobUrlInternal(baseKey, controller.signal, true)
      .then((blobUrl) => {
        if (active) {
          ownedBlobUrl = blobUrl;
          setResolved({ key: baseKey, blobUrl });
        } else {
          releaseBlobUrl(blobUrl);
        }
      })
      .catch(() => {
        /* Leave undefined so fallback UI (e.g. avatar initials) renders cleanly. */
      });
    return () => {
      active = false;
      controller.abort();
      if (ownedBlobUrl) {
        const toRelease = ownedBlobUrl;
        ownedBlobUrl = undefined;
        releaseBlobUrl(toRelease);
      }
    };
  }, [needsE2EE, baseKey]);

  if (!url) return undefined;
  if (!needsE2EE) return url;
  if (cached) return cached + fragment;
  return resolved?.key === baseKey ? resolved.blobUrl + fragment : undefined;
}

/**
 * Triggers a browser file download over the E2EE channel when in Cloud Web mode.
 * Returns `true` if handled via E2EE fetch, `false` if the browser's native
 * `<a download>` navigation should proceed.
 */
export async function downloadApiFile(
  url: string,
  filename: string,
): Promise<boolean> {
  if (!hasNodeBlobFetcher() || !url.startsWith("/api/nodes/")) {
    return false;
  }
  const { blob } = await fetchApiBlob(url);
  const blobUrl = URL.createObjectURL(blob);
  const link = document.createElement("a");
  link.href = blobUrl;
  link.download = filename;
  link.click();
  setTimeout(() => URL.revokeObjectURL(blobUrl), 1000);
  return true;
}
