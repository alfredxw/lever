export type CloudRouteSection =
  | "agents"
  | "works"
  | "automations"
  | "inbox"
  | "devices"
  | "settings"
  | "admin";

export type CloudPrimaryPage =
  | "agents"
  | "tasks"
  | "automations"
  | "devices"
  | "settings"
  | "admin";

export interface CloudDeepLinkTarget {
  hostId?: string;
  agentId?: string;
  chatId?: string;
  topicId?: string;
  runId?: string;
  requestId?: string;
  noteId?: string;
  openInbox?: boolean;
}

export interface ParsedCloudRoute {
  section: CloudRouteSection;
  page: CloudPrimaryPage;
  target?: CloudDeepLinkTarget;
  hasDeepLinkQuery: boolean;
}

export interface LocationLike {
  pathname: string;
  search: string;
  hash: string;
}

function cleanParam(value: string | null | undefined): string | undefined {
  if (typeof value !== "string") return undefined;
  const trimmed = value.trim();
  return trimmed ? trimmed : undefined;
}

export function parsePairLinkIntoFields(raw: string) {
  try {
    const link = new URL(raw.trim());
    if (link.protocol !== "leverdevice:") return null;
    const param = (key: string) => cleanParam(link.searchParams.get(key));
    // DirectPairLink writes "node". Older relay links used "host" or "id".
    const hostId = param("node") ?? param("host") ?? param("id");
    const hostPub = param("pub");
    const code = param("code");
    if (!hostId && !hostPub && !code) return null;
    return { hostId, hostPub, code };
  } catch {
    return null;
  }
}

function decodeSegment(segment: string | undefined): string | undefined {
  if (!segment) return undefined;
  try {
    return cleanParam(decodeURIComponent(segment));
  } catch {
    return cleanParam(segment);
  }
}

export function cloudSectionToPage(
  section: CloudRouteSection,
): CloudPrimaryPage {
  if (section === "works") return "tasks";
  if (section === "inbox") return "agents";
  return section;
}

export function cloudPageToSection(
  page: CloudPrimaryPage,
  inboxOpen = false,
): CloudRouteSection {
  if (page === "agents" && inboxOpen) return "inbox";
  if (page === "tasks") return "works";
  return page;
}

export function cloudSectionToHash(section: CloudRouteSection): string {
  return `#/${section}`;
}

export function buildCloudSectionUrl(
  section: CloudRouteSection,
  currentLocation: Pick<LocationLike, "pathname" | "search">,
): string {
  return `${currentLocation.pathname}${currentLocation.search}${cloudSectionToHash(section)}`;
}

function parseDeepLinkFromParams(
  params: URLSearchParams,
): CloudDeepLinkTarget | undefined {
  const hostId = cleanParam(params.get("host") ?? params.get("device"));
  const agentId = cleanParam(params.get("agent"));
  const chatId = cleanParam(params.get("chat"));
  const topicId = cleanParam(params.get("topic") ?? params.get("session"));
  const runId = cleanParam(params.get("run"));
  const requestId = cleanParam(params.get("request"));
  const noteId = cleanParam(params.get("note"));
  if (!hostId && !agentId && !chatId && !topicId && !runId && !requestId && !noteId) {
    return undefined;
  }
  return {
    ...(hostId ? { hostId } : {}),
    ...(agentId ? { agentId } : {}),
    ...(chatId ? { chatId } : {}),
    ...(topicId ? { topicId } : {}),
    ...(runId ? { runId } : {}),
    ...(requestId ? { requestId } : {}),
    ...(noteId ? { noteId } : {}),
  };
}

function parseDevicePathTarget(
  segments: string[],
): CloudDeepLinkTarget | undefined {
  // Supports:
  //   /devices/{hostId}/chats/{chatId}[/topics/{topicId}][/requests/{reqId}|/runs/{runId}]
  //   /devices/{hostId}/agents/{agentId}
  //   /s/{spaceId}/devices/{hostId}/...
  let offset = 0;
  if (segments[0] === "s" && segments.length >= 3) {
    offset = 2;
  }
  if (segments[offset] !== "devices" || segments.length < offset + 4) {
    return undefined;
  }
  const hostId = decodeSegment(segments[offset + 1]);
  const kind = segments[offset + 2];
  const entityId = decodeSegment(segments[offset + 3]);
  if (!hostId || !entityId) return undefined;

  const target: CloudDeepLinkTarget = { hostId };
  if (kind === "chats" || kind === "private") {
    target.chatId = entityId;
  } else if (kind === "agents") {
    target.agentId = entityId;
  } else {
    return undefined;
  }
  if (segments[offset + 4] === "topics") {
    const topicId = decodeSegment(segments[offset + 5]);
    if (topicId) target.topicId = topicId;
  }
  const tailKind = segments.at(-2);
  const tailId = decodeSegment(segments.at(-1));
  if (tailKind === "requests" && tailId) {
    target.requestId = tailId;
  } else if (tailKind === "runs" && tailId) {
    target.runId = tailId;
  }
  return target;
}

function parseSectionSlug(slug: string | undefined): CloudRouteSection | null {
  switch ((slug ?? "").toLowerCase()) {
    case "agents":
      return "agents";
    case "works":
    case "tasks":
      return "works";
    case "automations":
      return "automations";
    case "inbox":
      return "inbox";
    case "devices":
      return "devices";
    case "settings":
    case "me":
      return "settings";
    case "admin":
      return "admin";
    default:
      return null;
  }
}

export function parseCloudLocation(loc: LocationLike): ParsedCloudRoute {
  const rawHash = loc.hash.startsWith("#") ? loc.hash.slice(1) : loc.hash;
  const hasHashRoute = rawHash.startsWith("/");

  let routePath: string;
  let routeQuery: string;
  if (hasHashRoute) {
    const qIndex = rawHash.indexOf("?");
    routePath = qIndex >= 0 ? rawHash.slice(0, qIndex) : rawHash;
    routeQuery = qIndex >= 0 ? rawHash.slice(qIndex + 1) : "";
  } else {
    routePath = loc.pathname;
    routeQuery = loc.search.startsWith("?") ? loc.search.slice(1) : loc.search;
  }

  const segments = routePath.split("/").filter(Boolean);
  // Ignore static entrypoint filenames like /cloud.html or /index.html.
  const normalizedSegments =
    segments.length > 0 && /\.html?$/i.test(segments[0])
      ? segments.slice(1)
      : segments;

  const params = new URLSearchParams(routeQuery);
  const topSearchParams = hasHashRoute
    ? new URLSearchParams(
        loc.search.startsWith("?") ? loc.search.slice(1) : loc.search,
      )
    : undefined;

  const queryTarget =
    parseDeepLinkFromParams(params) ??
    (topSearchParams ? parseDeepLinkFromParams(topSearchParams) : undefined);

  const pathTarget = parseDevicePathTarget(normalizedSegments);
  if (pathTarget) {
    const merged: CloudDeepLinkTarget = { ...queryTarget, ...pathTarget };
    return {
      section: "agents",
      page: "agents",
      target: merged,
      hasDeepLinkQuery: true,
    };
  }

  const slug =
    normalizedSegments[0] === "s" && normalizedSegments.length >= 3
      ? normalizedSegments[2]
      : normalizedSegments[0];
  const section = parseSectionSlug(slug) ?? "agents";
  const page = cloudSectionToPage(section);

  if (section === "inbox") {
    return {
      section,
      page,
      target: { ...(queryTarget ?? {}), openInbox: true },
      hasDeepLinkQuery: Boolean(queryTarget),
    };
  }

  if (section === "works" && queryTarget?.noteId) {
    return {
      section: "works",
      page: "tasks",
      target: queryTarget,
      hasDeepLinkQuery: true,
    };
  }

  if (queryTarget) {
    return {
      section: "agents",
      page: "agents",
      target: queryTarget,
      hasDeepLinkQuery: true,
    };
  }

  return {
    section,
    page,
    hasDeepLinkQuery: false,
  };
}

export function parsePushNavigateMessage(
  data: unknown,
  origin = "https://app.lever.wang",
): ParsedCloudRoute | null {
  if (!data || typeof data !== "object") return null;
  const record = data as {
    type?: unknown;
    url?: unknown;
    target?: unknown;
  };
  if (record.type !== "lever:push-navigate") return null;

  if (record.target && typeof record.target === "object") {
    const raw = record.target as Record<string, unknown>;
    const hostId = cleanParam(
      typeof raw.hostId === "string"
        ? raw.hostId
        : typeof raw.deviceId === "string"
          ? raw.deviceId
          : undefined,
    );
    const agentId = cleanParam(
      typeof raw.agentId === "string" ? raw.agentId : undefined,
    );
    const chatId = cleanParam(
      typeof raw.chatId === "string" ? raw.chatId : undefined,
    );
    const topicId = cleanParam(
      typeof raw.topicId === "string"
        ? raw.topicId
        : typeof raw.sessionId === "string"
          ? raw.sessionId
          : undefined,
    );
    const runId = cleanParam(
      typeof raw.runId === "string" ? raw.runId : undefined,
    );
    const requestId = cleanParam(
      typeof raw.requestId === "string" ? raw.requestId : undefined,
    );
    const openInbox = raw.openInbox === true;
    if (
      hostId ||
      agentId ||
      chatId ||
      topicId ||
      runId ||
      requestId ||
      openInbox
    ) {
      const target: CloudDeepLinkTarget = {
        ...(hostId ? { hostId } : {}),
        ...(agentId ? { agentId } : {}),
        ...(chatId ? { chatId } : {}),
        ...(topicId ? { topicId } : {}),
        ...(runId ? { runId } : {}),
        ...(requestId ? { requestId } : {}),
        ...(openInbox ? { openInbox: true } : {}),
      };
      return {
        section: openInbox ? "inbox" : "agents",
        page: "agents",
        target,
        hasDeepLinkQuery: false,
      };
    }
  }

  if (typeof record.url === "string" && record.url.trim()) {
    try {
      const parsedUrl = new URL(record.url, origin);
      return parseCloudLocation({
        pathname: parsedUrl.pathname,
        search: parsedUrl.search,
        hash: parsedUrl.hash,
      });
    } catch {
      return null;
    }
  }

  return null;
}
