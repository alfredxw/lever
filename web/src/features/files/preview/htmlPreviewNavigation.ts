export type HtmlPreviewNavigation = {
  src: string;
  path: string;
  hash: string;
  title: string;
  newTab?: boolean;
};

export type StaticPreviewLocation = {
  prefix: string;
  relativePath: string;
  hash: string;
};

export type StaticPreviewAnchor = {
  logicalSrc: string;
  staticPrefix: string;
  initialRel: string;
};

const windowsDrivePattern = /^[a-z]:/i;

// Matches path-based static HTML preview URLs across isolated /p/{token}/
// routes as well as legacy local, remote-node, and Hub prefixes.
const staticPreviewPathPattern =
  /^(\/p\/[^/]+\/|\/api\/(?:spaces\/[^/]+\/)?(?:nodes\/[^/]+\/)?(?:(?:runs\/[^/]+|shared-conversations\/[^/]+\/[^/]+)\/preview\/(?:fs|viz)\/[^/]+|visualizations\/fs\/[^/]+|(?:agents|skills)\/[^/]+\/file-preview\/[^/]+|host-file-preview\/[^/]+|attachments\/[^/]+\/preview\/fs)\/)(.+)$/;

const isolatedPreviewPrefixPattern = /^\/p\/[^/]+\/$/;

export function htmlPreviewTitle(path: string): string {
  const segments = path.split(/[\\/]/).filter(Boolean);
  const base = segments.at(-1) ?? "";
  if (!base) return "";
  if (/^index\.html?$/i.test(base) && segments.length >= 2) {
    const parent = segments.at(-2)!;
    if (parent !== "." && parent !== ".." && !windowsDrivePattern.test(parent)) {
      return `${parent}/${base}`;
    }
  }
  return base;
}

function decodeRelativeSegments(rawPath: string): string | null {
  const trailingSlash = rawPath.endsWith("/");
  const trimmed = trailingSlash ? rawPath.slice(0, -1) : rawPath;
  const parts = trimmed ? trimmed.split("/") : [];
  const decoded: string[] = [];
  for (const part of parts) {
    let seg: string;
    try {
      seg = decodeURIComponent(part);
    } catch {
      return null;
    }
    if (!seg || seg === "." || seg === ".." || seg.includes("/") || seg.includes("\\")) {
      return null;
    }
    decoded.push(seg);
  }
  if (trailingSlash) {
    decoded.push("index.html");
  }
  return decoded.length > 0 ? decoded.join("/") : null;
}

export function parseStaticPreviewURL(
  href: string,
  origin: string,
): StaticPreviewLocation | null {
  let parsed: URL;
  try {
    parsed = new URL(href, origin);
  } catch {
    return null;
  }
  if (parsed.origin !== origin) return null;
  const match = staticPreviewPathPattern.exec(parsed.pathname);
  if (!match) return null;
  const relativePath = decodeRelativeSegments(match[2]);
  if (!relativePath) return null;
  return {
    prefix: match[1],
    relativePath,
    hash: parsed.hash,
  };
}

function rebaseLogicalPreviewPath(
  anchorLogicalPath: string,
  initialRel: string,
  nextRel: string,
): string {
  const slashLogical = anchorLogicalPath.replaceAll("\\", "/");
  if (!slashLogical || slashLogical === initialRel) {
    return nextRel;
  }
  if (slashLogical.endsWith("/" + initialRel)) {
    return (
      slashLogical.slice(0, slashLogical.length - initialRel.length) + nextRel
    );
  }

  // Fallback when anchorLogicalPath uses a different prefix (e.g. symlinked dir
  // or multi-root relative path): apply the directory delta from initialRel to nextRel.
  let prefix = "";
  let rest = slashLogical;
  if (slashLogical.startsWith("~/")) {
    prefix = "~/";
    rest = slashLogical.slice(2);
  } else if (/^[a-z]:\//i.test(slashLogical)) {
    prefix = slashLogical.slice(0, 3);
    rest = slashLogical.slice(3);
  } else if (slashLogical.startsWith("/")) {
    prefix = "/";
    rest = slashLogical.slice(1);
  }
  const logicalSegs = rest.split("/").filter((s) => s !== "" && s !== ".");
  const initialSegs = initialRel.split("/").filter(Boolean);
  const nextSegs = nextRel.split("/").filter(Boolean);
  const initDir = initialSegs.slice(0, -1);
  const nextDir = nextSegs.slice(0, -1);
  let common = 0;
  while (
    common < initDir.length &&
    common < nextDir.length &&
    initDir[common] === nextDir[common]
  ) {
    common += 1;
  }
  const up = initDir.length - common;
  const baseDir = logicalSegs.slice(0, -1);
  if (up > baseDir.length) {
    return nextRel;
  }
  const combined = [
    ...baseDir.slice(0, baseDir.length - up),
    ...nextDir.slice(common),
    nextSegs[nextSegs.length - 1],
  ];
  return prefix + combined.join("/");
}

export function parseIsolatedPreviewLocation(
  prefix: string,
  rawPath: string,
  hash = "",
): StaticPreviewLocation | null {
  if (!isolatedPreviewPrefixPattern.test(prefix)) return null;
  if (hash && !hash.startsWith("#")) return null;
  const relativePath = decodeRelativeSegments(rawPath || "/");
  if (!relativePath) return null;
  return {
    prefix,
    relativePath,
    hash,
  };
}

export function mapIsolatedPreviewNavigation(
  anchor: StaticPreviewAnchor,
  parsed: StaticPreviewLocation,
  origin: string,
): HtmlPreviewNavigation | null {
  if (parsed.prefix !== anchor.staticPrefix) {
    return null;
  }
  if (!/\.html?$/i.test(parsed.relativePath)) {
    return null;
  }
  let logicalURL: URL;
  try {
    logicalURL = new URL(anchor.logicalSrc, origin);
  } catch {
    return null;
  }
  if (logicalURL.origin !== origin) return null;

  const anchorLogicalPath = logicalURL.searchParams.get("path") ?? "";
  const nextPath = rebaseLogicalPreviewPath(
    anchorLogicalPath,
    anchor.initialRel,
    parsed.relativePath,
  );
  if (!nextPath) return null;

  const next = new URL(logicalURL.pathname + logicalURL.search, logicalURL.origin);
  next.searchParams.set("path", nextPath);
  for (const key of [
    "download",
    "info",
    "raw",
    "asset",
    "revision",
    "version",
  ]) {
    next.searchParams.delete(key);
  }
  next.hash = parsed.hash;

  const title = htmlPreviewTitle(nextPath);
  if (!title) return null;

  return {
    src: anchor.logicalSrc.startsWith("/")
      ? next.pathname + next.search + next.hash
      : next.href,
    path: nextPath,
    hash: next.hash,
    title,
  };
}

/**
 * Maps a static preview URL (e.g. /api/runs/{run}/preview/fs/w0/a/b.html#sec)
 * back to the parent's logical preview endpoint URL (e.g. /api/runs/{run}/preview?kind=html&path=a/b.html#sec).
 */
export function mapStaticPreviewNavigation(
  anchor: StaticPreviewAnchor,
  targetHref: string,
  origin: string,
): HtmlPreviewNavigation | null {
  const parsed = parseStaticPreviewURL(targetHref, origin);
  if (!parsed) {
    return null;
  }
  return mapIsolatedPreviewNavigation(anchor, parsed, origin);
}
