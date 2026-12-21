export function isLoopbackHost(hostname: string): boolean {
  const lower = hostname.toLowerCase();
  return (
    lower === "127.0.0.1" ||
    lower === "localhost" ||
    lower === "[::1]" ||
    lower === "::1"
  );
}

/**
 * Validates that `raw` is an `https:` URL (or an `http:` URL targeting a
 * loopback host) with no embedded credentials, returning the canonical URL.
 */
export function assertSafeHttpUrl(raw: string): string {
  const trimmed = typeof raw === "string" ? raw.trim() : "";
  if (!trimmed) {
    throw new Error("URL is required");
  }
  let parsed: URL;
  try {
    parsed = new URL(trimmed);
  } catch {
    throw new Error("Invalid URL");
  }
  if (!parsed.hostname || parsed.username !== "" || parsed.password !== "") {
    throw new Error("Invalid URL");
  }
  if (parsed.protocol === "https:") {
    return parsed.toString();
  }
  if (parsed.protocol === "http:" && isLoopbackHost(parsed.hostname)) {
    return parsed.toString();
  }
  throw new Error("Only HTTPS URLs (or loopback HTTP URLs) are allowed");
}

/**
 * Validates and normalizes a Lever Cloud control-plane base URL.
 */
export function assertSafeControlPlaneUrl(raw: string): string {
  const safe = assertSafeHttpUrl(raw);
  const parsed = new URL(safe);
  if (
    (parsed.pathname && parsed.pathname !== "/") ||
    parsed.search ||
    parsed.hash
  ) {
    throw new Error(
      "Control plane URL must not include path, query, or fragment",
    );
  }
  return parsed.origin;
}

export function openSafeExternalUrl(raw: string): string {
  const safe = assertSafeHttpUrl(raw);
  window.open(safe, "_blank", "noopener,noreferrer");
  return safe;
}

export interface ControlPlaneBootState {
  activeUrl: string;
  pendingUrl: string | null;
  draftUrl: string;
  expandAdvanced: boolean;
  invalidQueryCp: boolean;
}

/**
 * Resolves the initial Cloud Web control-plane state without silently adopting
 * an unconfirmed `?cp=` query parameter. Standard visits without `?cp=`, visits
 * matching the default server, or visits matching a previously user-saved custom
 * server activate immediately; any other valid `?cp=` stays pending until the
 * user explicitly confirms it.
 */
export function resolveControlPlaneBootState(opts: {
  search: string;
  savedControlPlane?: string | null;
  defaultControlPlane: string;
}): ControlPlaneBootState {
  const defaultUrl = assertSafeControlPlaneUrl(opts.defaultControlPlane);
  let trustedSaved: string | null = null;
  if (opts.savedControlPlane?.trim()) {
    try {
      const normalized = assertSafeControlPlaneUrl(opts.savedControlPlane);
      if (normalized !== defaultUrl) {
        trustedSaved = normalized;
      }
    } catch {
      trustedSaved = null;
    }
  }
  const fallbackActive = trustedSaved ?? defaultUrl;
  const rawCp = new URLSearchParams(opts.search).get("cp")?.trim() ?? "";
  if (!rawCp) {
    return {
      activeUrl: fallbackActive,
      pendingUrl: null,
      draftUrl: fallbackActive,
      expandAdvanced: false,
      invalidQueryCp: false,
    };
  }
  let requested: string;
  try {
    requested = assertSafeControlPlaneUrl(rawCp);
  } catch {
    return {
      activeUrl: fallbackActive,
      pendingUrl: null,
      draftUrl: fallbackActive,
      expandAdvanced: false,
      invalidQueryCp: true,
    };
  }
  if (requested === defaultUrl || (trustedSaved !== null && requested === trustedSaved)) {
    return {
      activeUrl: requested,
      pendingUrl: null,
      draftUrl: requested,
      expandAdvanced: false,
      invalidQueryCp: false,
    };
  }
  return {
    activeUrl: fallbackActive,
    pendingUrl: requested,
    draftUrl: requested,
    expandAdvanced: true,
    invalidQueryCp: false,
  };
}
