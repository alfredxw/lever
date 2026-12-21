/**
 * Validates an external URL requested by a sandboxed plugin view.
 * Allows only `http:` and `https:` URLs with a non-empty hostname and no
 * embedded credentials.
 */
export function assertPluginExternalUrl(raw: string): string {
  const trimmed = typeof raw === "string" ? raw.trim() : "";
  if (!trimmed) {
    throw new Error("Only http and https URLs are allowed");
  }
  let parsed: URL;
  try {
    parsed = new URL(trimmed);
  } catch {
    throw new Error("Only http and https URLs are allowed");
  }
  if (
    (parsed.protocol !== "https:" && parsed.protocol !== "http:") ||
    !parsed.hostname ||
    parsed.username !== "" ||
    parsed.password !== ""
  ) {
    throw new Error("Only http and https URLs are allowed");
  }
  return parsed.href;
}

export interface PluginExternalOpenLimiterOptions {
  maxOpens?: number;
  windowMs?: number;
  now?: () => number;
}

export function createPluginExternalOpenLimiter(
  opts: PluginExternalOpenLimiterOptions = {},
): () => boolean {
  const maxOpens = opts.maxOpens ?? 12;
  const windowMs = opts.windowMs ?? 5_000;
  const now = opts.now ?? (() => Date.now());
  const timestamps: number[] = [];

  return () => {
    const current = now();
    while (timestamps.length > 0 && current - timestamps[0]! >= windowMs) {
      timestamps.shift();
    }
    if (timestamps.length >= maxOpens) {
      return false;
    }
    timestamps.push(current);
    return true;
  };
}
