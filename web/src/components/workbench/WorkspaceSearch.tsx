import { displayChatTitle } from "@/features/chat/conversationTitle";
import type { WorkbenchOverview } from "@/components/workbench/workbenchOverview";
import {
  buildHostActivityIndex,
  compareNewestTimestamp,
  conversationTimestamp,
  mergeTimedSearchEntries,
  sortByNewestTimestamp,
  sortMessageMatchesNewestFirst,
  type HostActivityIndex,
} from "@/components/workbench/workspaceSearchModel";
import {
  Fragment,
  useEffect,
  useRef,
  useState,
  type KeyboardEvent,
  type ReactNode,
} from "react";
import { useQuery } from "@tanstack/react-query";
import { Command } from "cmdk";
import {
  ArrowRight,
  Check,
  ChevronDown,
  ChevronLeft,
  ChevronRight,
  Clock,
  Columns2,
  FileCode,
  Folder,
  GitBranch,
  Globe,
  Keyboard,
  MessageCircle,
  PanelRight,
  Pause,
  Plus,
  Puzzle,
  Search,
  Settings,
  Shield,
  SlidersHorizontal,
  Sparkles,
  Square,
  StickyNote,
  SunMoon,
  Terminal as TerminalIcon,
  TextSearch,
  UsersRound,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import type {
  Conversation,
  MessageMatch,
  MessageMatchPart,
  Root,
} from "@/api/types.gen";
import {
  agentAddressKey,
  HostProvider,
  LOCAL_HOST_ID,
  parseAgentAddress,
  useHostRegistry,
  type HostId,
  type HostRuntime,
} from "@/api/hostContext";
import { ErrorNotice } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogTitle } from "@/components/ui/dialog";
import {
  Empty,
  EmptyContent,
  EmptyDescription,
  EmptyHeader,
  EmptyTitle,
} from "@/components/ui/empty";
import {
  InputGroup,
  InputGroupAddon,
  InputGroupInput,
} from "@/components/ui/input-group";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@/components/ui/popover";
import { SearchHighlight } from "@/components/ui/search-highlight";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { sessionQuery } from "@/features/chat/queries";
import { RunStatus } from "@/features/chat/RunStatus";
import { rootName } from "@/features/files/filePaths";
import {
  fileSearchQuery,
  type AgentFileSource,
} from "@/features/files/fileSource";
import { availableGroup, useWorkingCopies } from "@/features/worktrees/queries";

type ScopeOption = { value: string; label: string };
export type SearchScope = `agent:${string}` | `chat:${string}`;
const resultTypes = [
  "all",
  "command",
  "agent",
  "chat",
  "topic",
  "message",
  "unread",
  "file",
] as const;
export type SearchType = (typeof resultTypes)[number];
const messageKinds = ["all", "main", "comparison", "topic"] as const;
type MessageKind = (typeof messageKinds)[number];
type ConcreteMessageKind = Exclude<MessageKind, "all">;
const optionStyle =
  "cursor-default rounded-lg outline-none aria-selected:bg-accent aria-selected:text-accent-foreground";

function conversationMessageKind(
  conversation: Conversation,
): ConcreteMessageKind {
  if (conversation.kind === "main") return "main";
  return conversation.comparison ? "comparison" : "topic";
}

function formatSearchTime(timestamp: string | undefined, locale: string) {
  if (!timestamp) return undefined;
  const date = new Date(timestamp);
  if (Number.isNaN(date.getTime())) return undefined;
  const now = new Date();
  const text =
    date.toDateString() === now.toDateString()
      ? date.toLocaleTimeString(locale, { hour: "numeric", minute: "2-digit" })
      : date.toLocaleDateString(locale, {
          month: "short",
          day: "numeric",
          year:
            date.getFullYear() !== now.getFullYear() ? "numeric" : undefined,
        });
  const title = date.toLocaleString(locale, {
    dateStyle: "medium",
    timeStyle: "short",
  });
  return { text, title };
}

function ScopePicker({
  value,
  all,
  agents,
  chats,
  onChange,
}: {
  value: string;
  all: ScopeOption;
  agents: ScopeOption[];
  chats: ScopeOption[];
  onChange: (value: string) => void;
}) {
  const { t } = useTranslation();
  const [open, setOpen] = useState(false);
  const groups = [
    { options: [all] },
    { label: t("conversationSearch.agents"), options: agents },
    { label: t("conversationSearch.chats"), options: chats },
  ];
  const selected = [...agents, ...chats].find(
    (option) => option.value === value,
  );
  const label = selected?.label ?? all.label;
  const scopeLabel = t("conversationSearch.scope");
  const queryLabel = t("conversationSearch.scopeQuery");
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        <Button
          variant="outline"
          size="sm"
          aria-label={scopeLabel}
          aria-description={label}
          title={label}
          className="max-w-full min-w-0 justify-between"
        >
          <span className="truncate">{label}</span>
          <ChevronDown data-icon="inline-end" />
        </Button>
      </PopoverTrigger>
      <PopoverContent
        align="start"
        aria-label={scopeLabel}
        className="w-72 max-w-[calc(100vw-24px)] p-2"
      >
        <Command label={queryLabel} defaultValue={value}>
          <InputGroup>
            <InputGroupAddon>
              <Search />
            </InputGroupAddon>
            <Command.Input asChild>
              <InputGroupInput
                aria-label={queryLabel}
                placeholder={queryLabel}
              />
            </Command.Input>
          </InputGroup>
          <Command.List className="mt-1 max-h-60 overflow-auto">
            <Command.Empty className="px-2 py-3 text-sm text-muted-foreground">
              {t("conversationSearch.empty")}
            </Command.Empty>
            {groups.map(
              ({ label, options }) =>
                options.length > 0 && (
                  <Command.Group
                    key={label ?? all.value}
                    heading={label}
                    className="[&_[cmdk-group-heading]]:px-2 [&_[cmdk-group-heading]]:pt-2 [&_[cmdk-group-heading]]:text-xs [&_[cmdk-group-heading]]:text-muted-foreground"
                  >
                    {options.map((option) => (
                      <Command.Item
                        key={option.value}
                        value={option.value}
                        keywords={[option.label]}
                        className={
                          optionStyle +
                          " flex items-center justify-between gap-2 px-2 py-1.5 text-sm"
                        }
                        onSelect={() => {
                          onChange(option.value);
                          setOpen(false);
                        }}
                      >
                        <span className="truncate">{option.label}</span>
                        {value === option.value && (
                          <Check className="size-4 shrink-0" />
                        )}
                      </Command.Item>
                    ))}
                  </Command.Group>
                ),
            )}
          </Command.List>
        </Command>
      </PopoverContent>
    </Popover>
  );
}

function FileScopePicker({
  roots,
  selected,
  onChange,
}: {
  roots: Root[];
  selected: Root | undefined;
  onChange: (rootId: string | undefined) => void;
}) {
  const { t } = useTranslation();
  const root = roots[0];
  if (!root) return null;
  if (roots.length === 1)
    return (
      <span
        className="ml-auto flex min-w-0 items-center gap-1.5 px-2 text-sm text-muted-foreground"
        title={root.path}
      >
        <Folder className="size-4 shrink-0" aria-hidden />
        <span className="truncate">{rootName(root)}</span>
      </span>
    );
  return (
    <Select
      value={selected ? `root:${selected.id}` : "all"}
      onValueChange={(value) =>
        onChange(value === "all" ? undefined : value.slice(5))
      }
    >
      <SelectTrigger
        aria-label={t("files.scopeRoot")}
        title={selected?.path}
        size="sm"
        className="ml-auto max-w-full min-w-0"
      >
        <Folder aria-hidden />
        <SelectValue />
      </SelectTrigger>
      <SelectContent align="end" position="popper">
        <SelectItem value="all">
          {t("conversationSearch.allDirectories")}
        </SelectItem>
        {roots.map((root) => (
          <SelectItem key={root.id} value={`root:${root.id}`} title={root.path}>
            {rootName(root)}
          </SelectItem>
        ))}
      </SelectContent>
    </Select>
  );
}

export type PaletteSubItem = {
  id: string;
  title: string;
  subtitle?: string;
  badge?: string;
  badgeTone?: "default" | "attention";
  active?: boolean;
  disabled?: boolean;
  disabledReason?: string;
  restoreFocus?: boolean;
  run: () => void;
};

export type PaletteSubView = {
  id: string;
  title: string;
  description?: string;
  emptyText?: string;
  items: () => readonly PaletteSubItem[];
};

export type PaletteCommand = {
  id: string;
  title: string;
  group: string;
  keywords?: string;
  icon: EntryIcon;
  badge?: string;
  badgeTone?: "default" | "attention";
  shortcut?: string;
  disabled?: boolean;
  disabledReason?: string;
  restoreFocus?: boolean;
  subView?: PaletteSubView;
  run?: () => void;
};

type SearchEntry = {
  id: string;
  hostId?: HostId;
  title: string;
  icon?: EntryIcon;
  badge?: string;
  badgeTone?: "default" | "attention";
  path?: string;
  timestamp?: string;
  preview?: string | MessageMatchPart[];
  activity?: Conversation;
  shortcut?: string;
  hasSub?: boolean;
  active?: boolean;
  disabled?: boolean;
  disabledReason?: string;
  restoreFocus?: boolean;
  keepOpen?: boolean;
  open: () => void;
};

type ParsedSearchScope =
  | { kind: "all" }
  | { kind: "agent"; hostId: HostId; agentId: string }
  | { kind: "chat"; hostId: HostId; chatId: string };

function parseSearchScope(scope: string): ParsedSearchScope {
  if (scope.startsWith("agent:")) {
    const { hostId, agentId } = parseAgentAddress(scope.slice(6));
    return { kind: "agent", hostId, agentId };
  }
  if (scope.startsWith("chat:")) {
    const rest = scope.slice(5);
    if (rest.startsWith("node/")) {
      const slash = rest.indexOf("/", 5);
      if (slash > 5) {
        return {
          kind: "chat",
          hostId: decodeURIComponent(rest.slice(5, slash)),
          chatId: rest.slice(slash + 1),
        };
      }
    }
    return { kind: "chat", hostId: LOCAL_HOST_ID, chatId: rest };
  }
  return { kind: "all" };
}

function chatScopeValue(hostId: HostId, chatId: string): string {
  return hostId === LOCAL_HOST_ID
    ? `chat:${chatId}`
    : `chat:node/${encodeURIComponent(hostId)}/${chatId}`;
}

type ScopedMessageMatch = MessageMatch & { hostId: HostId };

function MessageSearchPreview({ parts }: { parts: MessageMatchPart[] }) {
  return parts.map(({ text, tags, highlight }, index) => {
    const content =
      tags?.reduceRight<ReactNode>((child, tag) => {
        switch (tag) {
          case "strong":
            return <strong className="font-semibold">{child}</strong>;
          case "em":
            return <em>{child}</em>;
          case "del":
            return <del>{child}</del>;
          case "code":
            return <code className="font-mono">{child}</code>;
          case "a":
            return (
              <span className="underline decoration-muted-foreground/50 underline-offset-2">
                {child}
              </span>
            );
          default:
            return child;
        }
      }, text) ?? text;
    return highlight ? (
      <mark key={index}>{content}</mark>
    ) : (
      <Fragment key={index}>{content}</Fragment>
    );
  });
}

const icons = {
  agent: UsersRound,
  chat: MessageCircle,
  topic: MessageCircle,
  comparison: Columns2,
  message: TextSearch,
  file: FileCode,
  command: TerminalIcon,
  spark: Sparkles,
  shield: Shield,
  layout: PanelRight,
  diff: GitBranch,
  theme: SunMoon,
  clock: Clock,
  stop: Square,
  pause: Pause,
  nav: ArrowRight,
  folder: Folder,
  globe: Globe,
  note: StickyNote,
  settings: Settings,
  keyboard: Keyboard,
  plugin: Puzzle,
  sliders: SlidersHorizontal,
  plus: Plus,
};
export type EntryIcon = keyof typeof icons;

function scoreCommand(command: PaletteCommand, needle: string): number {
  const title = command.title.toLocaleLowerCase();
  if (title === needle) return 400;
  if (title.startsWith(needle)) return 300;
  if (title.includes(needle)) return 200;
  if (command.group.toLocaleLowerCase().includes(needle)) return 120;
  if (command.id.toLocaleLowerCase().includes(needle)) return 100;
  if (command.keywords?.toLocaleLowerCase().includes(needle)) return 80;
  return 0;
}

export type WorkspaceSearchProps = {
  initialScope?: SearchScope | "all";
  initialType: SearchType;
  initialQuery?: string;
  initialSubViewId?: string;
  commands?: readonly PaletteCommand[];
  recentCommandIds?: readonly string[];
  fileSource?: AgentFileSource;
  fileHostId?: HostId;
  overviewsByHost: ReadonlyMap<HostId, WorkbenchOverview>;
  readCursorsByHost: ReadonlyMap<HostId, Record<string, number>>;
  returnFocus: HTMLElement | null;
  onClose: () => void;
  onCommandRun?: (id: string) => void;
  onSelect: (
    hostId: HostId,
    chatId: string,
    topicId?: string,
    runId?: string,
  ) => void;
  onAgent: (hostId: HostId, agentId: string) => void;
  onFile: (
    hostId: HostId,
    root: Root,
    path: string,
    source: AgentFileSource,
  ) => void;
};

export function WorkspaceSearch(props: WorkspaceSearchProps) {
  const registry = useHostRegistry();
  const fileHost =
    (props.fileHostId ? registry.getHost(props.fileHostId) : undefined) ??
    registry.defaultHost;
  return (
    <HostProvider host={fileHost}>
      <WorkspaceSearchInner {...props} fileHost={fileHost} />
    </HostProvider>
  );
}

function WorkspaceSearchInner({
  initialScope = "all",
  initialType,
  initialQuery = "",
  initialSubViewId,
  commands = [],
  recentCommandIds = [],
  fileSource,
  fileHost,
  overviewsByHost,
  readCursorsByHost,
  returnFocus,
  onClose,
  onCommandRun,
  onSelect,
  onAgent,
  onFile,
}: WorkspaceSearchProps & { fileHost: HostRuntime }) {
  const { t, i18n } = useTranslation();
  const registry = useHostRegistry();
  const [scope, setScope] = useState<string>(initialScope);
  const [type, setType] = useState<string>(initialType);
  const [messageKind, setMessageKind] = useState<MessageKind>("all");
  const [rootId, setRootId] = useState<string>();
  const [query, setQuery] = useState(initialQuery);
  const [subViewId, setSubViewId] = useState<string | undefined>(
    initialSubViewId,
  );
  const [parentQuery, setParentQuery] = useState(initialQuery);
  const [selected, setSelected] = useState("");
  const [debounced, setDebounced] = useState("");
  const inputRef = useRef<HTMLInputElement>(null);
  const opened = useRef(false);
  const hasCommands = commands.length > 0;
  const activeSubView = subViewId
    ? commands.find((item) => item.subView?.id === subViewId)?.subView
    : undefined;
  const isPrefixCommand =
    hasCommands && !activeSubView && query.startsWith(">");
  const effectiveType = isPrefixCommand ? "command" : type;
  const term = (isPrefixCommand ? query.slice(1) : query).trim();
  const parsedScope = parseSearchScope(scope);
  useEffect(() => {
    const timer = window.setTimeout(() => setDebounced(term), 180);
    return () => window.clearTimeout(timer);
  }, [term]);
  const searchMessages =
    !activeSubView &&
    !!term &&
    (effectiveType === "all" || effectiveType === "message");
  const kind =
    effectiveType === "message" && messageKind !== "all" ? messageKind : "";
  const onlineHostSignature = registry.hosts
    .filter((h) => h.capabilities.online)
    .map((h) => h.id)
    .join(",");
  const messages = useQuery({
    queryKey: ["message-search", scope, kind, debounced, onlineHostSignature],
    queryFn: async ({ signal }): Promise<ScopedMessageMatch[]> => {
      if (parsedScope.kind === "agent" || parsedScope.kind === "chat") {
        const targetHost = registry.getHost(parsedScope.hostId);
        if (!targetHost || !targetHost.capabilities.online) return [];
        const params = new URLSearchParams({ query: debounced });
        if (parsedScope.kind === "agent") {
          params.set("agentId", parsedScope.agentId);
        } else {
          params.set("chatId", parsedScope.chatId);
        }
        if (kind) params.set("kind", kind);
        const list = await targetHost.api<MessageMatch[]>(
          `/search/messages?${params}`,
          undefined,
          "GET",
          signal,
        );
        return list.map((match) => ({
          ...match,
          hostId: targetHost.id,
          nodeId: targetHost.isRemote ? targetHost.id : match.nodeId,
          nodeName: targetHost.isRemote
            ? targetHost.node?.name || targetHost.id
            : match.nodeName,
        }));
      }
      if (registry.localHost) {
        const params = new URLSearchParams({
          query: debounced,
          includeNodes: "true",
        });
        if (kind) params.set("kind", kind);
        const list = await registry.localHost.api<MessageMatch[]>(
          `/search/messages?${params}`,
          undefined,
          "GET",
          signal,
        );
        return list.map((match) => ({
          ...match,
          hostId: match.nodeId || LOCAL_HOST_ID,
        }));
      }
      // Hub Web / Cloud Web: fan out across all connected online hosts.
      const onlineHosts = registry.hosts.filter((h) => h.capabilities.online);
      const settled = await Promise.allSettled(
        onlineHosts.map(async (host) => {
          const params = new URLSearchParams({ query: debounced });
          if (kind) params.set("kind", kind);
          const list = await host.api<MessageMatch[]>(
            `/search/messages?${params}`,
            undefined,
            "GET",
            signal,
          );
          return list.map((match) => ({
            ...match,
            hostId: host.id,
            nodeId: host.isRemote ? host.id : undefined,
            nodeName: host.isRemote ? host.node?.name || host.id : undefined,
          }));
        }),
      );
      const merged: ScopedMessageMatch[] = [];
      for (const result of settled) {
        if (result.status === "fulfilled") merged.push(...result.value);
      }
      return sortMessageMatchesNewestFirst(merged);
    },
    enabled: searchMessages && term === debounced,
    staleTime: 0,
    retry: false,
  });
  const matches =
    searchMessages && term === debounced ? messages.data : undefined;
  const showFiles =
    !activeSubView &&
    !!fileSource &&
    fileHost.capabilities.files &&
    (effectiveType === "file" || (effectiveType === "all" && scope === "all"));
  const session = useQuery({
    ...sessionQuery(fileSource?.sessionId ?? ""),
    enabled: showFiles && !!fileSource?.sessionId,
  });
  const workingCopyId = fileSource?.sessionId
    ? undefined
    : fileSource?.workingCopyId;
  const copies = useWorkingCopies(
    fileSource?.id ?? "",
    showFiles && !!workingCopyId,
  );
  const scopeQuery = workingCopyId ? copies : session;
  const fileOverview = overviewsByHost.get(fileHost.id);
  const fileScope = fileSource?.sessionId
    ? session.data?.session
    : workingCopyId
      ? copies.data?.find(
          (copy) => copy.id === workingCopyId && availableGroup(copy),
        )
      : fileOverview?.agents.find((agent) => agent.id === fileSource?.id)
          ?.profile;
  const roots = fileScope?.roots ?? [];
  const root = roots.find((item) => item.id === rootId);
  const searchFiles = showFiles && !!term && roots.length > 0;
  const files = useQuery({
    ...fileSearchQuery(
      searchFiles ? fileSource : undefined,
      fileScope?.roots,
      "path",
      debounced,
      root?.id,
    ),
    enabled: searchFiles && term === debounced,
    retry: false,
  });
  const fileResults =
    searchFiles && term === debounced ? files.data : undefined;
  const scopeError = showFiles && !fileScope ? scopeQuery.error : null;
  const fileError = searchFiles && term === debounced ? files.error : null;
  const loading =
    (searchMessages && (term !== debounced || messages.isFetching)) ||
    (showFiles &&
      !!(fileSource?.sessionId || workingCopyId) &&
      scopeQuery.isPending) ||
    (searchFiles && (term !== debounced || files.isFetching));

  type HostSearchSlice = {
    hostId: HostId;
    deviceName?: string;
    overview: WorkbenchOverview;
    activity: HostActivityIndex;
    agents: Map<string, WorkbenchOverview["agents"][number]>;
    chats: Map<string, WorkbenchOverview["chats"][number]>;
    main: Map<string, Conversation>;
    topics: Map<string, Conversation>;
    statuses: Map<string, string>;
    readCursors: Record<string, number>;
  };

  const hostSlices: HostSearchSlice[] = [];
  const sliceByHost = new Map<HostId, HostSearchSlice>();
  for (const host of registry.hosts) {
    const overview = overviewsByHost.get(host.id);
    if (!overview) continue;
    const activity = buildHostActivityIndex(overview);
    const agents = new Map(overview.agents.map((agent) => [agent.id, agent]));
    const chats = new Map(overview.chats.map((chat) => [chat.id, chat]));
    const main = new Map<string, Conversation>();
    const topics = new Map<string, Conversation>();
    for (const conversation of overview.conversations) {
      if (conversation.kind === "main")
        main.set(conversation.chatId, conversation);
      if (conversation.kind === "topic")
        topics.set(conversation.id, conversation);
    }
    const statuses = new Map<string, string>();
    for (const run of overview.runs) {
      if (run.status !== "queued" || !statuses.has(run.sessionId))
        statuses.set(run.sessionId, run.status);
      if (
        run.operation === "topic" &&
        run.status === "queued" &&
        !topics.get(run.sessionId)?.messageAt
      ) {
        topics.set(run.sessionId, {
          id: run.sessionId,
          agentId: run.agentId,
          chatId: run.chatId,
          kind: "topic",
          title: run.title,
          messageAt: run.createdAt,
          preview: "",
          unreadSequence: 0,
        });
      }
    }
    for (const request of overview.requests)
      statuses.set(request.sessionId, "waiting_user");
    const slice: HostSearchSlice = {
      hostId: host.id,
      deviceName: host.isRemote ? host.node?.name : undefined,
      overview,
      activity,
      agents,
      chats,
      main,
      topics,
      statuses,
      readCursors: readCursorsByHost.get(host.id) ?? {},
    };
    hostSlices.push(slice);
    sliceByHost.set(host.id, slice);
  }

  const needle = term.toLocaleLowerCase();
  const matchesTitle = (value: string) =>
    value.toLocaleLowerCase().includes(needle);
  const isUnread = (hostId: HostId | undefined, activity?: Conversation) => {
    if (!activity || !hostId) return false;
    const cursors = sliceByHost.get(hostId)?.readCursors;
    return activity.unreadSequence > (cursors?.[activity.id] ?? 0);
  };
  const matchesConversation = (
    slice: HostSearchSlice,
    title: string,
    chatId: string,
    activity?: Conversation,
  ) => {
    if (effectiveType !== "unread") return matchesTitle(title);
    const chat = slice.chats.get(chatId);
    return (
      isUnread(slice.hostId, activity) &&
      [
        title,
        activity?.preview,
        chat?.title,
        chat && slice.agents.get(chat.agentId)?.name,
        slice.deviceName,
      ].some((value) => value && matchesTitle(value))
    );
  };
  const inScope = (hostId: HostId, chatId: string, agentId: string) => {
    if (parsedScope.kind === "all") return true;
    if (parsedScope.kind === "agent")
      return parsedScope.hostId === hostId && parsedScope.agentId === agentId;
    return parsedScope.hostId === hostId && parsedScope.chatId === chatId;
  };

  const showUnifiedSearch =
    !activeSubView && effectiveType === "all" && Boolean(term);
  const showKindBadge = showUnifiedSearch || effectiveType === "unread";

  const agentEntries = sortByNewestTimestamp(
    hostSlices.flatMap((slice) =>
      slice.overview.agents
        .filter(
          (agent) =>
            (parsedScope.kind === "all" ||
              (parsedScope.kind === "agent" &&
                parsedScope.hostId === slice.hostId &&
                parsedScope.agentId === agent.id)) &&
            (matchesTitle(agent.name) ||
              (slice.deviceName ? matchesTitle(slice.deviceName) : false)),
        )
        .map(
          (agent): SearchEntry => ({
            id: `agent:${agentAddressKey(slice.hostId, agent.id)}`,
            hostId: slice.hostId,
            title: agent.name,
            icon: "agent",
            badge: showUnifiedSearch
              ? t("conversationSearch.kind.agent")
              : undefined,
            path:
              [
                slice.deviceName,
                agent.archived ? t("common.archived") : undefined,
              ]
                .filter(Boolean)
                .join(" · ") || undefined,
            timestamp: slice.activity.agentActivity.get(agent.id) || undefined,
            open: () => onAgent(slice.hostId, agent.id),
          }),
        ),
    ),
  );

  const chatEntries = sortByNewestTimestamp(
    hostSlices.flatMap((slice) =>
      slice.overview.chats
        .filter(
          (chat) =>
            inScope(slice.hostId, chat.id, chat.agentId) &&
            matchesConversation(
              slice,
              displayChatTitle(chat, t),
              chat.id,
              slice.main.get(chat.id),
            ),
        )
        .map((chat): SearchEntry => {
          const mainConversation = slice.main.get(chat.id);
          const agentName = slice.agents.get(chat.agentId)?.name;
          const timestamp =
            effectiveType === "unread" && mainConversation
              ? conversationTimestamp(
                  mainConversation,
                  slice.activity.sessionActivity,
                  chat,
                )
              : slice.activity.chatActivity.get(chat.id) ||
                chat.updatedAt ||
                chat.createdAt ||
                undefined;
          return {
            id: `chat:${slice.hostId}:${chat.id}`,
            hostId: slice.hostId,
            title: displayChatTitle(chat, t),
            icon: "chat",
            badge: showKindBadge
              ? t("conversationSearch.kind.chat")
              : undefined,
            path:
              [agentName, slice.deviceName].filter(Boolean).join(" · ") ||
              undefined,
            timestamp: timestamp || undefined,
            preview:
              effectiveType === "unread"
                ? mainConversation?.preview
                : undefined,
            activity: mainConversation,
            open: () => onSelect(slice.hostId, chat.id),
          };
        }),
    ),
  );

  const topicEntries = sortByNewestTimestamp(
    hostSlices.flatMap((slice) =>
      Array.from(slice.topics.values())
        .filter(
          (topic) =>
            inScope(slice.hostId, topic.chatId, topic.agentId) &&
            matchesConversation(
              slice,
              topic.title || t("chat.topic"),
              topic.chatId,
              topic,
            ),
        )
        .flatMap((topic): SearchEntry[] => {
          const chat = slice.chats.get(topic.chatId);
          if (!chat) return [];
          const isChatScoped =
            parsedScope.kind === "chat" &&
            parsedScope.hostId === slice.hostId &&
            parsedScope.chatId === chat.id;
          const agentLabel = [
            slice.agents.get(chat.agentId)?.name,
            slice.deviceName,
          ]
            .filter(Boolean)
            .join(" · ");
          const timestamp = conversationTimestamp(
            topic,
            slice.activity.sessionActivity,
            chat,
          );
          return [
            {
              id: `topic:${slice.hostId}:${topic.id}`,
              hostId: slice.hostId,
              title: topic.title || t("chat.topic"),
              icon: topic.comparison ? "comparison" : "topic",
              badge: showKindBadge
                ? t(
                    topic.comparison
                      ? "conversationSearch.kind.comparison"
                      : "conversationSearch.kind.topic",
                  )
                : undefined,
              path: isChatScoped
                ? undefined
                : `${agentLabel} › ${displayChatTitle(chat, t)}`,
              timestamp: timestamp || undefined,
              preview:
                (isChatScoped || effectiveType === "unread") &&
                topic.preview !== topic.title
                  ? topic.preview
                  : undefined,
              activity: topic,
              open: () => onSelect(slice.hostId, chat.id, topic.id),
            },
          ];
        }),
    ),
  );

  const inMessageScope = (hostId: HostId, conversation: Conversation) => {
    if (parsedScope.kind === "all") return true;
    if (parsedScope.kind === "agent") {
      return (
        parsedScope.hostId === hostId &&
        conversation.agentId === parsedScope.agentId
      );
    }
    return (
      parsedScope.hostId === hostId &&
      (conversation.chatId === parsedScope.chatId ||
        conversation.comparison?.chatId === parsedScope.chatId)
    );
  };

  const recentMessageEntries =
    !activeSubView && effectiveType === "message" && !term
      ? hostSlices
          .flatMap((slice) =>
            [...slice.main.values(), ...slice.topics.values()]
              .filter(
                (conversation) =>
                  Boolean(conversation.messageAt) &&
                  inMessageScope(slice.hostId, conversation) &&
                  (messageKind === "all" ||
                    conversationMessageKind(conversation) === messageKind),
              )
              .map((conversation) => ({
                slice,
                conversation,
                timestamp: conversationTimestamp(
                  conversation,
                  slice.activity.sessionActivity,
                  slice.chats.get(conversation.chatId),
                ),
              })),
          )
          .sort((a, b) => compareNewestTimestamp(a.timestamp, b.timestamp))
          .slice(0, 15)
          .flatMap(({ slice, conversation, timestamp }): SearchEntry[] => {
            const chat = slice.chats.get(conversation.chatId);
            if (!chat) return [];
            const lane = conversationMessageKind(conversation);
            const agentName = slice.agents.get(conversation.agentId)?.name;
            const agentLabel = [agentName, slice.deviceName]
              .filter(Boolean)
              .join(" · ");
            const chatTitle = displayChatTitle(chat, t);
            const title =
              lane === "main"
                ? chatTitle
                : conversation.title || t("chat.topic");
            const scopedChat = parsedScope.kind === "chat";
            const path =
              lane === "comparison"
                ? scopedChat
                  ? [agentName, conversation.comparison?.modelName]
                      .filter(Boolean)
                      .join(" · ") || undefined
                  : [agentLabel, chatTitle].filter(Boolean).join(" › ") ||
                    undefined
                : scopedChat
                  ? undefined
                  : lane === "main"
                    ? agentLabel || undefined
                    : [agentLabel, chatTitle].filter(Boolean).join(" › ") ||
                      undefined;
            return [
              {
                id: `recent-message:${slice.hostId}:${conversation.id}`,
                hostId: slice.hostId,
                title,
                icon: lane === "main" ? "chat" : lane,
                badge:
                  messageKind === "all"
                    ? t(`conversationSearch.messageKind.${lane}`)
                    : undefined,
                path,
                timestamp: timestamp || conversation.messageAt,
                preview:
                  conversation.preview && conversation.preview !== title
                    ? conversation.preview
                    : undefined,
                activity: conversation,
                open: () =>
                  lane === "main"
                    ? onSelect(slice.hostId, chat.id)
                    : onSelect(slice.hostId, chat.id, conversation.id),
              },
            ];
          })
      : [];

  const sortedMatches = sortMessageMatchesNewestFirst(
    matches ?? [],
    (match) => {
      const matchHostId = match.hostId || match.nodeId || LOCAL_HOST_ID;
      const slice = sliceByHost.get(matchHostId);
      if (!slice) return undefined;
      if (match.topicId) {
        const topic = slice.topics.get(match.topicId);
        if (topic) {
          return conversationTimestamp(
            topic,
            slice.activity.sessionActivity,
            slice.chats.get(match.chatId),
          );
        }
      }
      return slice.activity.chatActivity.get(match.chatId);
    },
  );

  const messageEntries = sortedMatches.flatMap((match): SearchEntry[] => {
    const matchHostId = match.hostId || match.nodeId || LOCAL_HOST_ID;
    const slice = sliceByHost.get(matchHostId);
    const chat = slice?.chats.get(match.chatId);
    const topic =
      match.topicId && slice ? slice.topics.get(match.topicId) : undefined;
    const deviceLabel =
      slice?.deviceName ||
      (match.nodeId ? match.nodeName || match.nodeId : undefined);
    const timestamp =
      match.createdAt ||
      (topic && slice
        ? conversationTimestamp(topic, slice.activity.sessionActivity, chat)
        : slice?.activity.chatActivity.get(match.chatId)) ||
      undefined;
    if (!chat) {
      if (!match.nodeId) return [];
      const agentName = match.agentId
        ? slice?.agents.get(match.agentId)?.name
        : undefined;
      return [
        {
          id: `message:${matchHostId}:${match.runId}`,
          hostId: matchHostId,
          title:
            topic?.title ||
            (match.topicId
              ? t("chat.topic")
              : t("conversationSearch.remoteMatch")),
          icon: match.topicId ? "topic" : "chat",
          badge: showUnifiedSearch
            ? t("conversationSearch.kind.message")
            : undefined,
          path:
            [agentName, deviceLabel].filter(Boolean).join(" · ") || undefined,
          timestamp,
          preview: match.preview ?? match.text,
          open: () =>
            onSelect(matchHostId, match.chatId, match.topicId, match.runId),
        },
      ];
    }
    const lane: ConcreteMessageKind = !match.topicId
      ? "main"
      : topic?.comparison
        ? "comparison"
        : "topic";
    const agentName = slice!.agents.get(chat.agentId)?.name;
    const agentLabel = [agentName, deviceLabel].filter(Boolean).join(" · ");
    const chatTitle = displayChatTitle(chat, t);
    const scopedChat = parsedScope.kind === "chat";
    const path =
      lane === "comparison"
        ? scopedChat
          ? [agentName, topic?.comparison?.modelName]
              .filter(Boolean)
              .join(" · ") || undefined
          : [agentLabel, chatTitle].filter(Boolean).join(" › ") || undefined
        : scopedChat
          ? undefined
          : match.topicId
            ? [agentLabel, chatTitle].filter(Boolean).join(" › ") || undefined
            : agentLabel || undefined;
    return [
      {
        id: `message:${matchHostId}:${match.runId}`,
        hostId: matchHostId,
        title: match.topicId ? topic?.title || t("chat.topic") : chatTitle,
        icon: lane === "main" ? "chat" : lane,
        badge: showUnifiedSearch
          ? t("conversationSearch.kind.message")
          : effectiveType === "message" && messageKind === "all"
            ? t(`conversationSearch.messageKind.${lane}`)
            : undefined,
        path,
        timestamp,
        preview: match.preview ?? match.text,
        open: () => onSelect(matchHostId, chat.id, match.topicId, match.runId),
      },
    ];
  });
  const fileEntries = fileSource
    ? (fileResults?.matches ?? []).flatMap((match): SearchEntry[] => {
        const root = roots.find((item) => item.id === match.rootId);
        if (!root) return [];
        const slash = match.path.lastIndexOf("/");
        return [
          {
            id: `file:${JSON.stringify([root.id, match.path])}`,
            title: match.path.slice(slash + 1),
            path:
              slash < 0
                ? rootName(root)
                : `${rootName(root)} / ${match.path.slice(0, slash)}`,
            open: () => onFile(fileHost.id, root, match.path, fileSource),
          },
        ];
      })
    : [];
  const enterSubView = (nextSubView: PaletteSubView) => {
    setParentQuery(query);
    setSubViewId(nextSubView.id);
    setQuery("");
    setSelected("");
    requestAnimationFrame(() => inputRef.current?.focus());
  };
  const exitSubView = () => {
    setSubViewId(undefined);
    setQuery(parentQuery);
    setSelected("");
    requestAnimationFrame(() => inputRef.current?.focus());
  };
  const commandEntry = (
    command: PaletteCommand,
    idPrefix = "cmd",
  ): SearchEntry => ({
    id: `${idPrefix}:${command.id}`,
    title: command.title,
    icon: command.icon,
    badge: command.badge,
    badgeTone: command.badgeTone,
    shortcut: command.shortcut,
    hasSub: Boolean(command.subView),
    disabled: command.disabled,
    disabledReason: command.disabledReason,
    restoreFocus: command.restoreFocus,
    keepOpen: Boolean(command.subView),
    open: () => {
      if (command.subView) {
        enterSubView(command.subView);
        return;
      }
      onCommandRun?.(command.id);
      if (command.restoreFocus) {
        command.run?.();
      } else {
        requestAnimationFrame(() => command.run?.());
      }
    },
  });
  const commandById = new Map(commands.map((item) => [item.id, item]));
  const recentCommands = recentCommandIds
    .map((id) => commandById.get(id))
    .filter((item): item is PaletteCommand => Boolean(item));
  const matchedCommands = needle
    ? commands
        .map((command, index) => ({
          command,
          score: scoreCommand(command, needle),
          index,
        }))
        .filter((item) => item.score > 0)
        .sort((a, b) => b.score - a.score || a.index - b.index)
        .map((item) => item.command)
    : commands;
  const featuredIds = [
    "pickModel",
    "pickEffort",
    "openTerminal",
    "openDiff",
    "pickPermission",
    "pickTheme",
  ];
  const featuredCommands = featuredIds
    .map((id) => commandById.get(id))
    .filter((item): item is PaletteCommand => Boolean(item && !item.disabled));
  const quickCommands: PaletteCommand[] = [];
  for (const item of [
    ...recentCommands,
    ...featuredCommands,
    ...commands.filter((c) => !c.disabled),
  ]) {
    if (quickCommands.length >= 4) break;
    if (!quickCommands.some((existing) => existing.id === item.id)) {
      quickCommands.push(item);
    }
  }

  const prioritizeChats = !term && scope.startsWith("agent:");
  const groups = (
    prioritizeChats
      ? [
          { kind: "chat", entries: chatEntries },
          { kind: "topic", entries: topicEntries },
          { kind: "agent", entries: agentEntries },
          { kind: "file", entries: fileEntries },
          { kind: "message", entries: messageEntries },
        ]
      : [
          { kind: "topic", entries: topicEntries },
          { kind: "chat", entries: chatEntries },
          { kind: "agent", entries: agentEntries },
          { kind: "file", entries: fileEntries },
          { kind: "message", entries: messageEntries },
        ]
  ) as readonly {
    kind: "topic" | "chat" | "agent" | "file" | "message";
    entries: SearchEntry[];
  }[];
  const showRecent = effectiveType === "all" && scope === "all" && !term;
  const showRecentMessages = !activeSubView && effectiveType === "message" && !term;
  type VisibleGroup = {
    key: string;
    defaultIcon: EntryIcon;
    heading: ReactNode;
    rows: SearchEntry[];
  };
  const visibleGroups: VisibleGroup[] = (() => {
    if (activeSubView) {
      const subRows = activeSubView
        .items()
        .filter(
          (item) =>
            !needle ||
            [item.title, item.subtitle, item.badge].some(
              (value) => value && value.toLocaleLowerCase().includes(needle),
            ),
        )
        .map(
          (item): SearchEntry => ({
            id: `sub:${activeSubView.id}:${item.id}`,
            title: item.title,
            path: item.subtitle,
            badge: item.badge,
            badgeTone: item.badgeTone,
            active: item.active,
            disabled: item.disabled,
            disabledReason: item.disabledReason,
            restoreFocus: item.restoreFocus,
            open: () => {
              onCommandRun?.(activeSubView.id);
              if (item.restoreFocus) {
                item.run();
              } else {
                requestAnimationFrame(() => item.run());
              }
            },
          }),
        );
      return subRows.length
        ? [
            {
              key: `sub:${activeSubView.id}`,
              defaultIcon: "command",
              heading: activeSubView.title,
              rows: subRows,
            },
          ]
        : [];
    }
    if (effectiveType === "command") {
      if (!hasCommands) return [];
      if (needle) {
        return matchedCommands.length
          ? [
              {
                key: "command:matched",
                defaultIcon: "command",
                heading: (
                  <span className="flex items-center gap-1.5">
                    <span>{t("conversationSearch.group.command")}</span>
                    <span className="tabular-nums opacity-70">
                      {matchedCommands.length}
                    </span>
                  </span>
                ),
                rows: matchedCommands.map((item) => commandEntry(item)),
              },
            ]
          : [];
      }
      const out: VisibleGroup[] = [];
      if (recentCommands.length) {
        out.push({
          key: "command:recent",
          defaultIcon: "command",
          heading: t("commands.recentGroup"),
          rows: recentCommands
            .slice(0, 5)
            .map((item) => commandEntry(item, "recent-cmd")),
        });
      }
      const byGroup = new Map<string, PaletteCommand[]>();
      for (const item of commands) {
        const list = byGroup.get(item.group) ?? [];
        list.push(item);
        byGroup.set(item.group, list);
      }
      for (const [groupName, items] of byGroup) {
        out.push({
          key: `command:group:${groupName}`,
          defaultIcon: "command",
          heading: groupName,
          rows: items.map((item) => commandEntry(item)),
        });
      }
      return out;
    }
    if (showRecentMessages) {
      return recentMessageEntries.length
        ? [
            {
              key: `recent-message:${messageKind}`,
              defaultIcon: "message",
              heading: (
                <>
                  <span className="flex items-center gap-1.5">
                    <span>{t(`conversationSearch.recent.${messageKind}`)}</span>
                    <span className="tabular-nums opacity-70">
                      {recentMessageEntries.length}
                    </span>
                  </span>
                  <span className="truncate font-normal opacity-80">
                    {t(`conversationSearch.recentHint.${messageKind}`)}
                  </span>
                </>
              ),
              rows: recentMessageEntries,
            },
          ]
        : [];
    }
    if (effectiveType === "unread") {
      const unreadRows = mergeTimedSearchEntries([
        { kind: "topic", entries: topicEntries },
        { kind: "chat", entries: chatEntries },
      ]);
      return unreadRows.length
        ? [
            {
              key: "unread",
              defaultIcon: "chat",
              heading: (
                <span className="flex items-center gap-1.5">
                  <span>{t("conversationSearch.group.unread")}</span>
                  <span className="tabular-nums opacity-70">
                    {unreadRows.length}
                  </span>
                </span>
              ),
              rows: unreadRows,
            },
          ]
        : [];
    }
    if (showUnifiedSearch) {
      const out: VisibleGroup[] = [];
      const timedRows = mergeTimedSearchEntries([
        { kind: "message", entries: messageEntries },
        { kind: "topic", entries: topicEntries },
        { kind: "chat", entries: chatEntries },
        { kind: "agent", entries: agentEntries },
      ]);
      if (timedRows.length) {
        out.push({
          key: "results:timed",
          defaultIcon: "message",
          heading: (
            <>
              <span className="flex items-center gap-1.5">
                <span>{t("conversationSearch.group.results")}</span>
                <span className="tabular-nums opacity-70">
                  {timedRows.length}
                </span>
              </span>
              {searchMessages && (term !== debounced || messages.isFetching) && (
                <span className="truncate font-normal opacity-80">
                  {t("common.loading")}
                </span>
              )}
            </>
          ),
          rows: timedRows,
        });
      }
      if (hasCommands && matchedCommands.length) {
        out.push({
          key: "command:search",
          defaultIcon: "command",
          heading: t("conversationSearch.group.command"),
          rows: matchedCommands.slice(0, 6).map((item) => commandEntry(item)),
        });
      }
      if (fileEntries.length) {
        out.push({
          key: "file",
          defaultIcon: "file",
          heading: t("conversationSearch.group.file"),
          rows: fileEntries,
        });
      }
      return out;
    }
    const baseGroups = groups.flatMap(({ kind, entries }): VisibleGroup[] => {
      const visible = effectiveType === "all" || effectiveType === kind;
      if (!visible || !entries.length) return [];
      return [
        {
          key: kind,
          defaultIcon: kind,
          heading: t(`conversationSearch.group.${kind}`),
          rows: showRecent ? entries.slice(0, 5) : entries,
        },
      ];
    });
    if (effectiveType === "all" && hasCommands) {
      if (!term && scope === "all" && quickCommands.length) {
        baseGroups.push({
          key: "command:quick",
          defaultIcon: "command",
          heading: (
            <>
              <span>{t("commands.quickGroup")}</span>
              <span className="truncate font-normal opacity-80">
                {t("commands.prefixHintLong")}
              </span>
            </>
          ),
          rows: quickCommands.map((item) => commandEntry(item, "quick-cmd")),
        });
      }
    }
    return baseGroups;
  })();
  const activeResult = visibleGroups.some(({ rows }) =>
    rows.some(({ id }) => id === selected),
  )
    ? selected
    : (visibleGroups[0]?.rows[0]?.id ?? "");
  const messageError =
    searchMessages && term === debounced ? messages.error : null;
  const searchLabel = t("conversationSearch.title");
  const placeholder = activeSubView
    ? t("commands.filterSubView", { title: activeSubView.title })
    : effectiveType === "command"
      ? t("conversationSearch.searchCommands")
      : effectiveType === "message"
        ? t(`conversationSearch.searchMessages.${messageKind}`)
        : ({
            file: t("conversationSearch.searchFiles"),
            chat: t("conversationSearch.searchChats"),
            topic: t("conversationSearch.searchTopics"),
          }[effectiveType] ??
          (hasCommands ? t("conversationSearch.placeholderWithCommands") : searchLabel));
  const scopeAgentOptions = hostSlices
    .flatMap((slice) =>
      slice.overview.agents.map((agent) => ({
        value: `agent:${agentAddressKey(slice.hostId, agent.id)}`,
        label: slice.deviceName
          ? `${agent.name} · ${slice.deviceName}`
          : agent.name,
        timestamp: slice.activity.agentActivity.get(agent.id),
      })),
    )
    .sort((a, b) => compareNewestTimestamp(a.timestamp, b.timestamp))
    .map(({ value, label }): ScopeOption => ({ value, label }));
  const scopeChatOptions = hostSlices
    .flatMap((slice) => {
      const chatCountsByAgent = new Map<string, number>();
      for (const chat of slice.overview.chats) {
        chatCountsByAgent.set(
          chat.agentId,
          (chatCountsByAgent.get(chat.agentId) ?? 0) + 1,
        );
      }
      return slice.overview.chats
        .filter((chat) => (chatCountsByAgent.get(chat.agentId) ?? 0) > 1)
        .map((chat) => {
          const agentLabel = [
            slice.agents.get(chat.agentId)?.name,
            slice.deviceName,
          ]
            .filter(Boolean)
            .join(" · ");
          return {
            value: chatScopeValue(slice.hostId, chat.id),
            label: `${agentLabel} › ${displayChatTitle(chat, t)}`,
            timestamp: slice.activity.chatActivity.get(chat.id),
          };
        });
    })
    .sort((a, b) => compareNewestTimestamp(a.timestamp, b.timestamp))
    .map(({ value, label }): ScopeOption => ({ value, label }));
  const currentScopeLabel =
    [...scopeAgentOptions, ...scopeChatOptions].find(
      (option) => option.value === scope,
    )?.label ?? t("conversationSearch.allScopes");
  const isEmptyRecentMessages = showRecentMessages && !loading;
  const emptyText = activeSubView
    ? (activeSubView.emptyText ?? t("conversationSearch.empty"))
    : t(
        loading
          ? "common.loading"
          : effectiveType === "file" && !roots.length
            ? "conversationSearch.noDirectories"
            : effectiveType === "file" && !term
              ? "conversationSearch.enterFileQuery"
              : isEmptyRecentMessages
                ? `conversationSearch.emptyRecent.${messageKind}`
                : "conversationSearch.empty",
      );
  const stopNavKeys = (event: KeyboardEvent) => {
    if (event.key !== "Escape") event.stopPropagation();
  };

  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent
        data-workspace-search="open"
        aria-describedby={undefined}
        className="top-[min(14dvh,8rem)] translate-y-0 gap-0 overflow-hidden rounded-2xl p-0 sm:max-w-[42rem]"
        onEscapeKeyDown={(event) => {
          if (activeSubView && !initialSubViewId) {
            event.preventDefault();
            exitSubView();
          }
        }}
        onCloseAutoFocus={(event) => {
          event.preventDefault();
          if (!opened.current) returnFocus?.focus();
        }}
      >
        <DialogTitle className="sr-only">
          {t("conversationSearch.title")}
        </DialogTitle>
        <Command
          label={searchLabel}
          shouldFilter={false}
          value={activeResult}
          onValueChange={setSelected}
          loop
          className="min-w-0"
        >
          <div className="flex items-center gap-2.5 px-4 pr-12">
            {activeSubView ? (
              <button
                type="button"
                className="inline-flex h-6 shrink-0 items-center gap-1 rounded-md bg-control-hover px-2 pl-1.5 text-xs font-medium text-foreground transition-colors hover:bg-control-selected focus:outline-none focus-visible:bg-control-focus"
                onClick={() => {
                  if (initialSubViewId) onClose();
                  else exitSubView();
                }}
                aria-label={t("commands.back")}
              >
                <ChevronLeft className="size-3.5" aria-hidden />
                <span className="max-w-44 truncate">{activeSubView.title}</span>
              </button>
            ) : effectiveType === "command" ? (
              <ChevronRight
                className="size-4 shrink-0 text-foreground"
                aria-hidden
              />
            ) : (
              <Search
                className="size-4 shrink-0 text-muted-foreground"
                aria-hidden
              />
            )}
            <Command.Input
              ref={inputRef}
              className="h-12 w-full min-w-0 bg-transparent text-base outline-none placeholder:text-muted-foreground"
              placeholder={placeholder}
              value={query}
              maxLength={256}
              onKeyDown={(event) => {
                if (
                  event.key === "Backspace" &&
                  !query &&
                  activeSubView &&
                  !initialSubViewId
                ) {
                  event.preventDefault();
                  exitSubView();
                }
              }}
              onValueChange={(value) => {
                setQuery(value);
                setSelected("");
              }}
            />
          </div>
          {activeSubView ? (
            <div className="flex items-center justify-between gap-3 border-y bg-(--panel-background) px-4 py-1.5 text-xs text-muted-foreground">
              <span className="truncate">
                {activeSubView.description ?? t("commands.selectToApply")}
              </span>
              {!initialSubViewId && (
                <span className="hidden shrink-0 items-center gap-1 sm:inline-flex">
                  <kbd className="inline-flex h-4.5 min-w-4.5 items-center justify-center rounded border bg-background px-1 font-sans text-[10.5px] text-muted-foreground">
                    Backspace
                  </kbd>
                  <span>{t("commands.back")}</span>
                </span>
              )}
            </div>
          ) : (
            <div className="border-b px-4" onKeyDown={stopNavKeys}>
              <ToggleGroup
                type="single"
                value={effectiveType}
                onValueChange={(value) => {
                  if (!value) return;
                  setType(value);
                  if (value !== "command" && query.startsWith(">")) {
                    setQuery(query.slice(1).trimStart());
                  }
                  setSelected("");
                  requestAnimationFrame(() => inputRef.current?.focus());
                }}
                spacing={1}
                className="workspace-search-tabs"
                aria-label={t("conversationSearch.type")}
              >
                {resultTypes
                  .filter(
                    (item) =>
                      (item !== "file" || fileSource) &&
                      (item !== "command" || hasCommands),
                  )
                  .map((item) => (
                    <ToggleGroupItem key={item} value={item}>
                      {t(`conversationSearch.type.${item}`)}
                    </ToggleGroupItem>
                  ))}
              </ToggleGroup>
            </div>
          )}
          <Command.List className="min-h-44 max-h-[min(26rem,55dvh)] overflow-auto p-2">
            {!visibleGroups.length &&
              !messageError &&
              !scopeError &&
              !fileError && (
                <Empty className="gap-3 py-8" aria-live="polite">
                  <EmptyHeader>
                    <EmptyTitle>{emptyText}</EmptyTitle>
                    {isEmptyRecentMessages && scope !== "all" && (
                      <EmptyDescription>
                        {t("conversationSearch.emptyRecentScope", {
                          scope: currentScopeLabel,
                        })}
                      </EmptyDescription>
                    )}
                  </EmptyHeader>
                  {isEmptyRecentMessages &&
                    (scope !== "all" || messageKind !== "all") && (
                      <EmptyContent
                        className="flex-row flex-wrap justify-center gap-2"
                        onKeyDown={stopNavKeys}
                      >
                        {scope !== "all" && (
                          <Button
                            type="button"
                            variant="outline"
                            size="xs"
                            onClick={() => setScope("all")}
                          >
                            {t("conversationSearch.resetScope")}
                          </Button>
                        )}
                        {messageKind !== "all" && (
                          <Button
                            type="button"
                            variant="outline"
                            size="xs"
                            onClick={() => setMessageKind("all")}
                          >
                            {t("conversationSearch.resetMessageKind")}
                          </Button>
                        )}
                      </EmptyContent>
                    )}
                </Empty>
              )}
            {visibleGroups.map(({ key, defaultIcon, heading, rows }) => (
              <Command.Group
                key={key}
                heading={heading}
                className="[&_[cmdk-group-heading]]:flex [&_[cmdk-group-heading]]:items-center [&_[cmdk-group-heading]]:justify-between [&_[cmdk-group-heading]]:gap-3 [&_[cmdk-group-heading]]:px-2.5 [&_[cmdk-group-heading]]:pt-1.5 [&_[cmdk-group-heading]]:pb-1.5 [&_[cmdk-group-heading]]:text-xs [&_[cmdk-group-heading]]:font-medium [&_[cmdk-group-heading]]:text-muted-foreground"
              >
                {rows.map(
                  ({
                    id,
                    hostId,
                    title,
                    icon,
                    badge,
                    badgeTone,
                    path,
                    timestamp,
                    preview,
                    activity,
                    shortcut,
                    hasSub,
                    active,
                    disabled,
                    disabledReason,
                    restoreFocus,
                    keepOpen,
                    open,
                  }) => {
                    const Icon = icons[icon ?? defaultIcon];
                    const status =
                      activity && hostId
                        ? sliceByHost.get(hostId)?.statuses.get(activity.id)
                        : undefined;
                    const unread = isUnread(hostId, activity);
                    const time = formatSearchTime(timestamp, i18n.language);
                    return (
                      <Command.Item
                        key={id}
                        value={id}
                        aria-disabled={disabled || undefined}
                        className={
                          optionStyle +
                          " flex min-w-0 items-start gap-2.5 px-2.5 py-2 [&_mark]:rounded-[3px] [&_mark]:bg-foreground/10 [&_mark]:px-0.5 [&_mark]:font-medium [&_mark]:text-foreground dark:[&_mark]:bg-foreground/15" +
                          (disabled ? " opacity-45" : "")
                        }
                        onSelect={() => {
                          if (disabled) {
                            if (disabledReason) toast.info(disabledReason);
                            return;
                          }
                          if (keepOpen) {
                            open();
                            return;
                          }
                          opened.current = !restoreFocus;
                          onClose();
                          open();
                        }}
                      >
                        {!activeSubView && (
                          <Icon
                            className="mt-0.5 size-4 shrink-0 text-muted-foreground"
                            aria-hidden
                          />
                        )}
                        <div className="min-w-0 flex-1">
                          <div className="flex min-w-0 items-center gap-2">
                            <span className="truncate font-medium">
                              <SearchHighlight text={title} query={term} />
                            </span>
                            {badge && (
                              <span
                                className={
                                  badgeTone === "attention"
                                    ? "inline-flex h-4.5 shrink-0 items-center rounded-[5px] bg-(--status-attention)/12 px-1.5 text-[11px] font-medium text-(--status-attention)"
                                    : "inline-flex h-4.5 shrink-0 items-center rounded-[5px] bg-control-hover px-1.5 text-[11px] font-medium text-muted-foreground"
                                }
                              >
                                {badge}
                              </span>
                            )}
                            {unread && (
                              <span
                                role="img"
                                aria-label={t("agents.unread")}
                                className="agent-unread shrink-0"
                              />
                            )}
                            {status && <RunStatus status={status} />}
                            {(path || time || shortcut || hasSub || active) && (
                              <span className="ml-auto flex min-w-0 max-w-[48%] shrink-0 items-center gap-2 text-xs text-muted-foreground">
                                {path && (
                                  <span className="truncate" title={path}>
                                    {path}
                                  </span>
                                )}
                                {time && (
                                  <time
                                    dateTime={timestamp}
                                    title={time.title}
                                    className="shrink-0 whitespace-nowrap tabular-nums opacity-85"
                                  >
                                    {time.text}
                                  </time>
                                )}
                                {shortcut && (
                                  <kbd className="inline-flex h-4.5 min-w-4.5 shrink-0 items-center justify-center rounded border bg-background px-1 font-sans text-[10.5px] font-medium text-muted-foreground">
                                    {shortcut}
                                  </kbd>
                                )}
                                {hasSub && (
                                  <ChevronRight
                                    className="size-3.5 shrink-0 opacity-60"
                                    aria-hidden
                                  />
                                )}
                                {active && (
                                  <Check
                                    className="size-3.5 shrink-0 text-foreground"
                                    aria-hidden
                                  />
                                )}
                              </span>
                            )}
                          </div>
                          {preview && (
                            <div className="mt-0.5 line-clamp-2 text-xs wrap-anywhere text-muted-foreground">
                              {typeof preview === "string" ? (
                                <SearchHighlight text={preview} query={term} />
                              ) : (
                                <MessageSearchPreview parts={preview} />
                              )}
                            </div>
                          )}
                        </div>
                      </Command.Item>
                    );
                  },
                )}
              </Command.Group>
            ))}
            {messageError && (
              <ErrorNotice
                error={messageError}
                retry={() => void messages.refetch()}
              />
            )}
            {(scopeError || fileError) && (
              <ErrorNotice
                error={scopeError || fileError}
                retry={() =>
                  void (scopeError ? scopeQuery.refetch() : files.refetch())
                }
              />
            )}
            {fileResults?.truncated && (
              <p
                className="px-2.5 py-2 text-xs text-muted-foreground"
                role="status"
              >
                {t("files.resultsLimited")}
              </p>
            )}
          </Command.List>
          <div
            className="flex min-h-11 flex-wrap items-center justify-between gap-2 border-t bg-(--panel-background) px-3 py-1.5"
            onKeyDown={stopNavKeys}
          >
            {!activeSubView && effectiveType === "message" ? (
              <ToggleGroup
                type="single"
                variant="segmented"
                size="sm"
                value={messageKind}
                onValueChange={(value) =>
                  value && setMessageKind(value as MessageKind)
                }
                aria-label={t("conversationSearch.messageKind")}
              >
                {messageKinds.map((item) => (
                  <ToggleGroupItem key={item} value={item}>
                    {t(`conversationSearch.messageKind.${item}`)}
                  </ToggleGroupItem>
                ))}
              </ToggleGroup>
            ) : (
              <div
                className="hidden items-center gap-3 text-xs text-muted-foreground sm:flex"
                aria-hidden
              >
                <span className="inline-flex items-center gap-1">
                  <kbd className="inline-flex h-4.5 min-w-4.5 items-center justify-center rounded border bg-background px-1 font-sans text-[10.5px] text-muted-foreground">
                    ↑↓
                  </kbd>
                  <span>{t("conversationSearch.shortcutSelect")}</span>
                </span>
                <span className="inline-flex items-center gap-1">
                  <kbd className="inline-flex h-4.5 min-w-4.5 items-center justify-center rounded border bg-background px-1 font-sans text-[10.5px] text-muted-foreground">
                    ↵
                  </kbd>
                  <span>
                    {hasCommands
                      ? t("conversationSearch.shortcutOpenOrRun")
                      : t("conversationSearch.shortcutOpen")}
                  </span>
                </span>
                {hasCommands && !activeSubView && effectiveType !== "command" && (
                  <span className="inline-flex items-center gap-1">
                    <kbd className="inline-flex h-4.5 min-w-4.5 items-center justify-center rounded border bg-background px-1 font-sans text-[10.5px] text-muted-foreground">
                      &gt;
                    </kbd>
                    <span>{t("commands.prefixHintShort")}</span>
                  </span>
                )}
                {activeSubView && !initialSubViewId && (
                  <span className="inline-flex items-center gap-1">
                    <kbd className="inline-flex h-4.5 min-w-4.5 items-center justify-center rounded border bg-background px-1 font-sans text-[10.5px] text-muted-foreground">
                      Esc
                    </kbd>
                    <span>{t("commands.back")}</span>
                  </span>
                )}
              </div>
            )}
            {!activeSubView && effectiveType !== "command" && (
              <div className="ml-auto flex min-w-0 items-center">
                {effectiveType === "file" ? (
                  <FileScopePicker
                    roots={roots}
                    selected={root}
                    onChange={setRootId}
                  />
                ) : (
                  <ScopePicker
                    value={scope}
                    all={{
                      value: "all",
                      label: t("conversationSearch.allScopes"),
                    }}
                    agents={scopeAgentOptions}
                    chats={scopeChatOptions}
                    onChange={setScope}
                  />
                )}
              </div>
            )}
          </div>
        </Command>
      </DialogContent>
    </Dialog>
  );
}
