import { useEffect, useState } from "react";
import {
  fetchApiBlob,
  hasNodeBlobFetcher,
  onNodeBlobFetcherChange,
} from "./client";

const MAX_CACHED_OBJECT_URLS = 64;

const objectUrlCache = new Map<string, string>();
const inflightFetches = new Map<string, Promise<string>>();

function clearObjectUrlCache() {
  for (const blobUrl of objectUrlCache.values()) {
    URL.revokeObjectURL(blobUrl);
  }
  objectUrlCache.clear();
  inflightFetches.clear();
}

onNodeBlobFetcherChange(clearObjectUrlCache);

function splitFragment(url: string): { base: string; fragment: string } {
  const idx = url.indexOf("#");
  if (idx < 0) return { base: url, fragment: "" };
  return { base: url.slice(0, idx), fragment: url.slice(idx) };
}

function rememberObjectUrl(key: string, blobUrl: string) {
  if (objectUrlCache.has(key)) {
    objectUrlCache.delete(key);
  } else if (objectUrlCache.size >= MAX_CACHED_OBJECT_URLS) {
    const oldest = objectUrlCache.entries().next().value;
    if (oldest) {
      objectUrlCache.delete(oldest[0]);
      URL.revokeObjectURL(oldest[1]);
    }
  }
  objectUrlCache.set(key, blobUrl);
}

export async function resolveApiBlobUrl(url: string): Promise<string> {
  if (!hasNodeBlobFetcher() || !url.startsWith("/api/nodes/")) {
    return url;
  }
  const { base, fragment } = splitFragment(url);
  const cached = objectUrlCache.get(base);
  if (cached) {
    return cached + fragment;
  }
  let promise = inflightFetches.get(base);
  if (!promise) {
    promise = fetchApiBlob(base)
      .then(({ blob }) => {
        const blobUrl = URL.createObjectURL(blob);
        rememberObjectUrl(base, blobUrl);
        return blobUrl;
      })
      .finally(() => {
        inflightFetches.delete(base);
      });
    inflightFetches.set(base, promise);
  }
  const resolved = await promise;
  return resolved + fragment;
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
  const baseKey = needsE2EE ? splitFragment(url!).base : "";
  const fragment = needsE2EE ? splitFragment(url!).fragment : "";
  const cached = needsE2EE ? objectUrlCache.get(baseKey) : undefined;

  const [resolved, setResolved] = useState<{ key: string; blobUrl: string }>();

  useEffect(() => {
    if (!needsE2EE || !url) return;
    if (objectUrlCache.has(baseKey)) return;
    let active = true;
    void resolveApiBlobUrl(url)
      .then((blobUrl) => {
        if (active) {
          setResolved({ key: baseKey, blobUrl });
        }
      })
      .catch(() => {
        /* Leave undefined so fallback UI (e.g. avatar initials) renders cleanly. */
      });
    return () => {
      active = false;
    };
  }, [needsE2EE, url, baseKey]);

  if (!url) return undefined;
  if (!needsE2EE) return url;
  if (cached) return cached + fragment;
  return resolved?.key === baseKey ? resolved.blobUrl : undefined;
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
