import type { Root, Scope } from "@/api/types.gen";
import {
  hostFileSelection,
  resolveWorkspaceFile,
  workspaceFilePath,
  type FileLocation,
  type FileSelection,
} from "../files/filePaths.ts";
import { htmlPreviewTitle } from "../files/preview/htmlPreviewNavigation.ts";

export { htmlPreviewTitle };

const lineFragment = /^#L(\d+)(?:C(\d+))?(?:-L?\d+(?:C\d+)?)?$/i;

type ChatFileTarget = {
  path: string;
  fragment: string;
  location?: FileLocation;
};

export type HtmlPreview = { src: string; title: string };

export type HtmlPreviewNode = {
  type?: string;
  value?: string;
  tagName?: string;
  properties?: Record<string, unknown>;
  children?: HtmlPreviewNode[];
};

// Block elements that host their own InlineHtmlPreview (plus list containers
// whose items host their own previews). Scanning a parent block stops at these
// so nested blocks own their previews independently.
const nestedHtmlPreviewBlocks = new Set([
  "p",
  "li",
  "ul",
  "ol",
  "blockquote",
  "table",
  "h1",
  "h2",
  "h3",
  "h4",
  "h5",
  "h6",
]);

// Inline formatting wrappers that do not add visible prose around a standalone
// HTML link (for example `**[report.html](report.html)**`).
const standaloneHtmlLinkWrappers = new Set([
  "strong",
  "em",
  "b",
  "i",
  "del",
  "s",
  "u",
  "mark",
  "span",
  "small",
]);

export function findBlockHtmlPreview(
  node: HtmlPreviewNode | undefined,
  endpoint: string | undefined,
  origin: string,
  options?: { excludeFragment?: boolean },
): HtmlPreview | null {
  function visit(children: HtmlPreviewNode[] | undefined): HtmlPreview | null {
    for (const child of children ?? []) {
      if (child.type !== "element") continue;
      if (child.tagName === "a") {
        const href = child.properties?.href;
        const preview =
          typeof href === "string" && chatHtmlPreview(href, endpoint, origin);
        if (preview && (!options?.excludeFragment || !preview.src.includes("#")))
          return preview;
        continue;
      }
      if (child.tagName && nestedHtmlPreviewBlocks.has(child.tagName)) continue;
      const nested = visit(child.children);
      if (nested) return nested;
    }
    return null;
  }
  return visit(node?.children);
}

export function findStandaloneHtmlPreview(
  node: HtmlPreviewNode | undefined,
  endpoint: string | undefined,
  origin: string,
): HtmlPreview | null {
  function unwrap(children: HtmlPreviewNode[] | undefined): HtmlPreview | null {
    const meaningful = (children ?? []).filter((child) => {
      if (child.type === "comment") return false;
      if (child.type === "text") {
        return typeof child.value === "string" && child.value.trim().length > 0;
      }
      return true;
    });
    if (meaningful.length !== 1) return null;
    const only = meaningful[0];
    if (only.type !== "element") return null;
    if (only.tagName === "a") {
      const href = only.properties?.href;
      return typeof href === "string"
        ? chatHtmlPreview(href, endpoint, origin)
        : null;
    }
    if (only.tagName && standaloneHtmlLinkWrappers.has(only.tagName)) {
      return unwrap(only.children);
    }
    return null;
  }
  return unwrap(node?.children);
}

export function chatPreviewURL(
  endpoint: string,
  kind: "image" | "html" | "visualization",
  path: string,
  fragment = "",
) {
  return `${endpoint}?${new URLSearchParams({ kind, path })}${fragment}`;
}

export function htmlViewerURL(src: string) {
  return src.replace(/^\/api\//, "/view/");
}

export function parseHtmlPreviewURL(
  href: string,
  origin: string,
): HtmlPreview | null {
  if (!/^(?:https?:\/\/|\/(?:api|view)\/)/i.test(href)) return null;
  try {
    const url = new URL(href, origin);
    const endpoint = url.pathname.replace(/^\/view\//, "/api/");
    if (
      url.origin !== origin ||
      url.username ||
      url.password ||
      !/^\/api\/(?:nodes\/[^/]+\/)?(?:(?:(?:runs|attachments)\/[^/]+|shared-conversations\/[^/]+\/[^/]+)\/preview|visualizations)$/.test(
        endpoint,
      )
    )
      return null;
    const isVisualizationEndpoint = endpoint.endsWith("/visualizations");
    const path = url.searchParams.get("path");
    if (!path || path.length > 4096 || !/\.html?$/i.test(path)) return null;
    if (isVisualizationEndpoint) {
      const kind = url.searchParams.get("kind");
      if (kind !== null && kind !== "visualization") return null;
      const params = new URLSearchParams({ path });
      const run = url.searchParams.get("run");
      if (run) params.set("run", run);
      return {
        src: `${endpoint}?${params}${url.hash}`,
        title: htmlPreviewTitle(path),
      };
    }
    const kind = url.searchParams.get("kind");
    if (
      (kind !== "html" && kind !== "visualization") ||
      (/^\/api\/(?:nodes\/[^/]+\/)?attachments\//.test(endpoint) &&
        (kind !== "html" || /[\\/]/.test(path)))
    )
      return null;
    return {
      src: chatPreviewURL(endpoint, kind, path, url.hash),
      title: htmlPreviewTitle(path),
    };
  } catch {
    return null;
  }
}

export function chatHtmlPreview(
  href: string,
  endpoint: string | undefined,
  origin: string,
) {
  const explicit = parseHtmlPreviewURL(href, origin);
  if (explicit || !endpoint) return explicit;
  const target = chatFileTarget(href, origin);
  if (!target || target.location || !/\.html?$/i.test(target.path)) return null;
  return {
    src: chatPreviewURL(endpoint, "html", target.path, target.fragment),
    title: htmlPreviewTitle(target.path),
  };
}

function previewPathInfo(src: string): {
  absolute: boolean;
  segments: string[];
  joined: string;
} {
  try {
    const raw =
      new URL(src, "http://preview.invalid").searchParams.get("path") ?? "";
    const absolute = /^(?:[a-z]:[\\/]|[\\/])/i.test(raw);
    const segments = raw
      .split(/[\\/]/)
      .filter(
        (segment) =>
          segment !== "" &&
          segment !== "." &&
          segment !== ".." &&
          !/^[a-z]:$/i.test(segment),
      );
    return { absolute, segments, joined: segments.join("/") };
  } catch {
    return { absolute: false, segments: [], joined: "" };
  }
}

export function disambiguateHtmlPreviews(
  items: readonly HtmlPreview[],
): HtmlPreview[] {
  const unique: HtmlPreview[] = [];
  const seen = new Set<string>();
  for (const item of items) {
    if (seen.has(item.src)) continue;
    seen.add(item.src);
    unique.push(item);
  }
  if (unique.length <= 1) return unique;

  const groups = new Map<string, number[]>();
  unique.forEach((item, index) => {
    const key = item.title.toLowerCase();
    const list = groups.get(key);
    if (list) list.push(index);
    else groups.set(key, [index]);
  });

  const result = unique.slice();
  for (const indices of groups.values()) {
    if (indices.length <= 1) continue;
    const infos = indices.map((index) => previewPathInfo(unique[index].src));
    const hasDistinctFiles = infos.some((a, i) =>
      infos.slice(i + 1).some((b) => {
        if (!a.joined || !b.joined) return false;
        if (a.joined.toLowerCase() === b.joined.toLowerCase()) return false;
        if (a.absolute !== b.absolute) {
          const abs = (a.absolute ? a.joined : b.joined).toLowerCase();
          const rel = (a.absolute ? b.joined : a.joined).toLowerCase();
          if (abs.endsWith(`/${rel}`)) return false;
        }
        return true;
      }),
    );
    if (!hasDistinctFiles) continue;

    const maxDepth = Math.max(...infos.map((info) => info.segments.length));
    const labels = infos.map((info, i) => {
      const start = unique[indices[i]].title.includes("/") ? 2 : 1;
      for (let depth = start; depth <= maxDepth; depth += 1) {
        const candidate = info.segments.slice(-depth).join("/");
        if (!candidate) break;
        const collides = infos.some(
          (other, j) =>
            j !== i &&
            other.joined.toLowerCase() !== info.joined.toLowerCase() &&
            other.segments.slice(-depth).join("/").toLowerCase() ===
              candidate.toLowerCase(),
        );
        if (!collides) return candidate;
      }
      return info.joined || unique[indices[i]].title;
    });
    indices.forEach((index, i) => {
      if (labels[i]) result[index] = { ...unique[index], title: labels[i] };
    });
  }
  return result;
}

export function chatFileTarget(
  target: string | undefined,
  origin: string,
): ChatFileTarget | null {
  let value = target?.trim() ?? "";
  if (!value || /^[?#]/.test(value) || value.startsWith("//")) return null;
  const fragment = value.match(/#.*$/)?.[0] ?? "";
  const scheme = /^([a-z][a-z\d+.-]*):/i.exec(value)?.[1].toLowerCase();
  const isURL =
    scheme === "file" ||
    scheme === "sandbox" ||
    scheme === "http" ||
    scheme === "https";
  if (isURL) {
    try {
      const url = new URL(value);
      if (url.protocol === "sandbox:") {
        if (url.host || !url.pathname.startsWith("/")) return null;
      } else if (url.protocol === "file:") {
        if (url.hostname && url.hostname !== "localhost") return null;
      } else if (url.origin !== origin) return null;
      value = url.pathname;
    } catch {
      return null;
    }
  }
  try {
    value = decodeURIComponent(value.split(/[?#]/, 1)[0]);
  } catch {
    return null;
  }
  if (isURL) value = value.replace(/^\/([a-z]:\/)/i, "$1");
  const suffix = /:(\d+)(?::(\d+))?(?:-\d+(?::\d+)?)?$/.exec(value);
  if (suffix) value = value.slice(0, suffix.index);
  if (!value || /^[\\/]{2}/.test(value) || /[\u0000-\u001f\u007f]/.test(value))
    return null;
  const absolute = /^(?:[a-z]:[\\/]|[\\/])/i.test(value);
  // Check the scheme after removing the line suffix in links like main.go:20.
  if (!absolute && scheme && value.includes(":")) return null;
  const hashLine = !suffix ? lineFragment.exec(fragment) : null;
  const line = Number(suffix?.[1] ?? hashLine?.[1]);
  const column = Number(suffix?.[2] ?? hashLine?.[2]) || 1;
  const location =
    Number.isSafeInteger(line) && line > 0 && Number.isSafeInteger(column)
      ? { line, column, endColumn: column }
      : undefined;
  return {
    path: value.replaceAll("\\", "/"),
    fragment: hashLine && location ? "" : fragment,
    location,
  };
}

export type ResolvedChatFile = {
  file: FileSelection;
  host: boolean;
};

// Relative links start in the session's working directory. Files inside a root
// available to the Files panel open in workspace mode; other host files open
// in read-only host preview mode.
export function resolveChatFile(
  href: string | undefined,
  scope: Scope | undefined,
  roots: Root[],
  origin: string,
  cwd?: string,
): ResolvedChatFile | null {
  const target = chatFileTarget(href, origin);
  if (!target) return null;
  const primary =
    cwd ?? scope?.roots.find((root) => root.id === scope.primaryRootId)?.path;
  const workspace = resolveWorkspaceFile(target.path, primary, roots);
  if (workspace) {
    return {
      file: { ...workspace, location: target.location },
      host: false,
    };
  }
  const resolved = workspaceFilePath(target.path, primary);
  const host = resolved ? hostFileSelection(resolved, target.location) : null;
  return host ? { file: host, host: true } : null;
}

// Relative links start in the session's working directory. Every editor link
// must resolve inside a root available to the Files panel.
export function resolveChatFileLink(
  href: string | undefined,
  scope: Scope,
  roots: Root[],
  origin: string,
): FileSelection | null {
  const resolved = resolveChatFile(href, scope, roots, origin);
  return resolved && !resolved.host ? resolved.file : null;
}
