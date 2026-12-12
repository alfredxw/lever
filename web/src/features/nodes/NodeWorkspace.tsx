import {
  lazy,
  Suspense,
  useEffect,
  useMemo,
  useRef,
  useState,
  type CSSProperties,
  type ReactNode,
} from "react";
import {
  type InfiniteData,
  useInfiniteQuery,
  useMutation,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import {
  ArrowLeft,
  ArrowUp,
  Check,
  ChevronDown,
  FileDiff,
  Folders,
  GitCompare,
  Hash,
  History,
  ListPlus,
  MessageCircle,
  MessagesCircle,
  Paperclip,
  Plus,
  RefreshCw,
  Search,
  TerminalSquare,
  User,
  WifiOff,
  X,
} from "lucide-react";
import type { ComposerMeta, NodeDescriptor, Receipt } from "@/api/hub.gen";
import type {
  ChatView,
  Event as LeverEvent,
  Request,
  SessionRuns,
  Attachment,
  Run,
  TurnReview,
} from "@/api/types.gen";
import { APIError, updateHistoryRun } from "@/api/client";
import { subscribeChannel } from "@/api/realtime";
import { progressHistory } from "@/api/runProgress";
import { ErrorNotice, Loading } from "@/components/common";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Empty,
  EmptyDescription,
  EmptyHeader,
  EmptyMedia,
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
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Textarea } from "@/components/ui/textarea";
import { useFloatingDockHeight } from "@/components/ui/message-scroller";
import { AgentAvatar } from "@/features/agents/AgentAvatar";
import { responseParts } from "@/features/chat/runActivityLogic";
import { RunActivity } from "@/features/chat/RunActivity";
import { RunWorkDetails } from "@/features/chat/RunWork";
import {
  initialHistoryPageSize,
  historyPageSize,
} from "@/features/chat/queries";
import { compactModelDisplayName } from "@/features/runtime/modelLabels";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { queryClient } from "@/api/client";
import {
  ChangeActionsContext,
  defaultChangeActionSettings,
  isBackgroundTopicMode,
  type ChangeActionDispatch,
} from "@/features/diff/changeActions";
import { ChatMarkdown } from "@/features/chat/ChatResponse";
import {
  ImagePreview,
  ImagePreviewProvider,
  useImagePreview,
} from "@/features/chat/ImagePreview";
import { UserMessage } from "@/features/chat/UserMessage";
import { AnsweredQuestionCard } from "@/features/chat/AnsweredQuestionCard";
import { RequestCard } from "@/features/chat/RequestCard";
import { usePreferences } from "@/features/settings/Preferences";
import { cn } from "@/lib/utils";
import { canUseFiles, nodeApi, nodePath, type NodeOverview } from "./nodes";
import { canManage, NodeAgentForm } from "./NodeAgentForm";
import { NodeMetricsBadge } from "./NodeMetricsBadge";
import "./node-workspace.css";

const TerminalPane = lazy(() => import("@/features/terminal/TerminalPane"));
const Diff = lazy(() => import("@/features/diff/Diff"));
const Files = lazy(() =>
  import("@/features/files/Files").then((m) => ({ default: m.Files })),
);

export function NodeWorkspace({
  node,
  agentId,
  openWorkspace,
  onAgentCreated,
  onCreateTask,
  onSelectChat,
  onBack,
  hideTopicsSidebar = false,
  targetRecord,
  initialChat,
  initialTopic,
  dark,
  index,
}: {
  node: NodeDescriptor;
  agentId: string;
  openWorkspace?: () => void;
  onAgentCreated?: (id: string) => void;
  onCreateTask?: (chat: string, title: string, topic?: string) => void;
  onSelectChat?: (chatId: string, topicId?: string) => void;
  onBack?: () => void;
  hideTopicsSidebar?: boolean;
  targetRecord?: string;
  initialChat?: string;
  initialTopic?: string;
  dark: boolean;
  index?: NodeOverview;
}) {
  const id = node.nodeId;
  const [chat, setChat] = useState(initialChat);
  const [topic, setTopic] = useState(initialTopic ?? "");
  useEffect(() => {
    setChat(initialChat);
  }, [initialChat]);
  useEffect(() => {
    setTopic(initialTopic ?? "");
  }, [initialTopic]);
  const [tab, setTab] = useState("chat");
  const [historyOpen, setHistoryOpen] = useState(false);
  const [historyQuery, setHistoryQuery] = useState("");
  const [terminalID, setTerminalID] = useState(() => crypto.randomUUID());
  const terminalAvailable =
    node.online &&
    node.accessLevel === "admin" &&
    !node.draining &&
    !node.readOnlyFs &&
    node.features?.includes("terminal_v1");
  const [creating, setCreating] = useState(false);
  const qc = useQueryClient();
  const overview = useQuery({
    queryKey: ["node", id, "overview"],
    queryFn: ({ signal }) =>
      nodeApi<NodeOverview>(id, "/overview", undefined, "GET", signal),
    enabled: node.online,
    initialData: index,
    initialDataUpdatedAt: 0,
  });
  const view = overview.data ?? index;
  const agent = view?.agents?.find((a) => a.id === agentId);
  const chats = useMemo(() => {
    const raw = view?.chats?.filter((c) => c.agentId === agentId) ?? [];
    return [...raw].sort(
      (a, b) =>
        (Date.parse(b.updatedAt || b.createdAt || "") || 0) -
        (Date.parse(a.updatedAt || a.createdAt || "") || 0),
    );
  }, [view?.chats, agentId]);
  const selected = chat === undefined ? (chats[0]?.id ?? "") : chat;
  const currentChat = chats.find((c) => c.id === selected);
  const conversations =
    view?.conversations?.filter((c) => c.chatId === selected) ?? [];
  const topics = conversations.filter((c) => c.kind === "topic");
  const current = conversations.find((c) =>
    topic ? c.id === topic : c.kind === "main",
  );
  const filteredChats = useMemo(() => {
    const q = historyQuery.trim().toLowerCase();
    if (!q) return chats;
    return chats.filter((c) => (c.title || "").toLowerCase().includes(q));
  }, [chats, historyQuery]);

  const chooseChat = (nextChat: string, nextTopic = "") => {
    setChat(nextChat);
    setTopic(nextTopic);
    setTab("chat");
    onSelectChat?.(nextChat, nextTopic || undefined);
  };

  useEffect(() => {
    if (openWorkspace || !node.online || !selected) return;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const refresh = () => {
      if (timer) return;
      timer = setTimeout(() => {
        timer = undefined;
        void qc.invalidateQueries({ queryKey: ["node", id, "chat", selected] });
        void qc.invalidateQueries({ queryKey: ["node", id, "overview"] });
      }, 180);
    };
    const stopChat = subscribeChannel<LeverEvent>(
      "/api/realtime",
      `node:${id}:chat:${selected}`,
      {
        onGap: refresh,
        onMessage: (event) => {
          if (!event || typeof event !== "object") return;
          if (event.type === "reset") {
            refresh();
            return;
          }
          if (event.run && event.chatId === selected) {
            const run = event.run;
            let matched = false;
            qc.setQueriesData<InfiniteData<HistoryPage>>(
              { queryKey: ["node", id, "chat", selected] },
              (data) => {
                const next = updateHistoryRun(data, run);
                if (next) matched = true;
                return next;
              },
            );
            if (matched && run.status === "running" && !event.request) return;
            void qc.invalidateQueries({ queryKey: ["node", id, "run", run.id] });
            void qc.invalidateQueries({
              queryKey: [
                "activity-detail",
                nodePath(id, `/runs/${encodeURIComponent(run.id)}`),
              ],
            });
          }
          if (
            event.type === "conversation-read" ||
            event.type === "conversation-cleared"
          )
            void qc.invalidateQueries({ queryKey: ["node", id, "overview"] });
          else refresh();
        },
      },
    );
    const stopLive = subscribeChannel<LeverEvent>(
      "/api/realtime",
      `node:${id}:live:${selected}`,
      {
        onMessage: (event) => {
          if (!event || typeof event !== "object") return;
          qc.setQueriesData<InfiniteData<HistoryPage>>(
            { queryKey: ["node", id, "chat", selected] },
            (history) => progressHistory(history, event),
          );
        },
      },
    );
    return () => {
      stopChat();
      stopLive();
      clearTimeout(timer);
    };
  }, [id, selected, node.online, qc, openWorkspace]);

  if (
    overview.isError &&
    ((overview.error instanceof APIError &&
      [401, 403, 404].includes(overview.error.status)) ||
      !agent)
  )
    return (
      <div className="p-6">
        <ErrorNotice error={overview.error} />
      </div>
    );

  if (creating && canManage(node) && onAgentCreated)
    return (
      <div className="flex h-full min-h-0 flex-col">
        <div className="node-ws-strip">
          <div className="tab-leading" aria-hidden="true" />
          <Button
            type="button"
            variant="ghost"
            size="sm"
            className="h-7 px-2 text-xs"
            onClick={() => setCreating(false)}
          >
            <ArrowLeft className="size-3.5" />
            返回
          </Button>
          <span className="text-xs font-semibold text-foreground">
            在 {node.name} 上新建 Agent
          </span>
        </div>
        <div className="settings-scroll">
          <div className="settings-content">
            <NodeAgentForm
              node={node}
              done={(a) => {
                setCreating(false);
                onAgentCreated(a.id);
              }}
            />
          </div>
        </div>
      </div>
    );

  if (!agent && view)
    return (
      <div className="flex h-full items-center justify-center p-6">
        <Empty>
          <EmptyHeader>
            <EmptyTitle>此设备尚未开放这个 Agent</EmptyTitle>
            <EmptyDescription>
              请在设备「设置 → 远程与设备」中检查 Agent 开放范围。
            </EmptyDescription>
          </EmptyHeader>
          {onAgentCreated && canManage(node) && (
            <Button
              size="sm"
              variant="outline"
              onClick={() => setCreating(true)}
            >
              <Plus data-icon="inline-start" />
              新建 Agent
            </Button>
          )}
        </Empty>
      </div>
    );

  if (!agent)
    return node.online ? (
      <div className="flex h-full items-center justify-center">
        <Loading />
      </div>
    ) : (
      <div className="flex h-full items-center justify-center p-6">
        <Empty>
          <EmptyHeader>
            <EmptyMedia variant="icon">
              <WifiOff />
            </EmptyMedia>
            <EmptyTitle>设备离线</EmptyTitle>
            <EmptyDescription>
              {node.name} 当前未连接到 Hub，上线后将自动恢复访问。
            </EmptyDescription>
          </EmptyHeader>
        </Empty>
      </div>
    );

  const canDiff =
    node.features.includes("git_v1") ||
    node.features.includes("chat_controls_v1");
  const canFiles = node.features.includes("peer_v1");
  const canProfile = canManage(node);

  return (
    <section className="flex h-full min-h-0 w-full flex-col">
      {/* Unified Desktop-aligned 36px Tab Strip */}
      <header className="node-ws-strip">
        <div className="tab-leading" aria-hidden="true" />
        {onBack && (
          <Button
            type="button"
            variant="ghost"
            size="icon-sm"
            className="hub-mobile-only size-7 shrink-0"
            aria-label="返回列表"
            onClick={onBack}
          >
            <ArrowLeft className="size-4" />
          </Button>
        )}
        <div className="node-ws-identity">
          <AgentAvatar agent={agent} nodeId={id} size="sm" />
          <strong className="truncate text-[13px] font-semibold tracking-[-0.01em] text-foreground">
            {agent.name}
          </strong>
          <span className="hidden items-center gap-1 text-[11.5px] text-muted-foreground sm:inline-flex">
            <span
              className={cn(
                "size-1.5 shrink-0 rounded-full",
                node.online ? "bg-emerald-500" : "bg-muted-foreground/45",
              )}
            />
            <span className="max-w-28 truncate">{node.name}</span>
            {!node.online && <span>· 离线</span>}
          </span>
          <NodeMetricsBadge nodeId={node.nodeId} online={node.online} />
        </div>

        <span className="tab-action-divider" aria-hidden="true" />

        <div className="node-ws-tabs" role="tablist" aria-label="工作区视图">
          <button
            type="button"
            role="tab"
            aria-selected={tab === "chat"}
            data-active={tab === "chat" || undefined}
            className="node-ws-tab"
            onClick={() => setTab("chat")}
          >
            <MessageCircle aria-hidden="true" />
            <span>对话</span>
          </button>
          {canDiff && (
            <button
              type="button"
              role="tab"
              aria-selected={tab === "diff"}
              data-active={tab === "diff" || undefined}
              disabled={!node.online}
              className="node-ws-tab"
              onClick={() => setTab("diff")}
            >
              <GitCompare aria-hidden="true" />
              <span>变更</span>
            </button>
          )}
          {canFiles && (
            <button
              type="button"
              role="tab"
              aria-selected={tab === "files"}
              data-active={tab === "files" || undefined}
              className="node-ws-tab"
              onClick={() => {
                if (openWorkspace) openWorkspace();
                else setTab("files");
              }}
            >
              <Folders aria-hidden="true" />
              <span>文件</span>
            </button>
          )}
          {!openWorkspace && terminalAvailable && (
            <button
              type="button"
              role="tab"
              aria-selected={tab === "terminal"}
              data-active={tab === "terminal" || undefined}
              className="node-ws-tab"
              onClick={() => setTab("terminal")}
            >
              <TerminalSquare aria-hidden="true" />
              <span>终端</span>
            </button>
          )}
          {canProfile && (
            <button
              type="button"
              role="tab"
              aria-selected={tab === "profile"}
              data-active={tab === "profile" || undefined}
              className="node-ws-tab"
              onClick={() => setTab("profile")}
            >
              <User aria-hidden="true" />
              <span>配置</span>
            </button>
          )}
        </div>

        <div className="tab-shortcuts ml-auto">
          {tab === "chat" && (
            <>
              <Popover
                open={historyOpen}
                onOpenChange={(next) => {
                  setHistoryOpen(next);
                  if (!next) setHistoryQuery("");
                }}
              >
                <PopoverTrigger asChild>
                  <Button
                    type="button"
                    size="sm"
                    variant="ghost"
                    className="h-7 max-w-44 gap-1.5 px-2 text-xs font-normal text-muted-foreground hover:text-foreground"
                    aria-label="选择对话"
                    title={currentChat?.title || "新对话"}
                  >
                    <History className="size-3.5 shrink-0" />
                    <span className="hidden truncate sm:inline">
                      {selected ? currentChat?.title || "未命名对话" : "新对话"}
                    </span>
                    <ChevronDown className="size-3 shrink-0 opacity-70" />
                  </Button>
                </PopoverTrigger>
                <PopoverContent
                  align="end"
                  className="floating-surface w-72 p-2"
                >
                  <div className="mb-1.5 flex items-center justify-between gap-2 px-1">
                    <span className="text-xs font-semibold text-foreground">
                      对话历史
                    </span>
                    <Button
                      type="button"
                      size="xs"
                      variant="ghost"
                      onClick={() => {
                        chooseChat("", "");
                        setHistoryOpen(false);
                      }}
                    >
                      <Plus className="size-3.5" />
                      新对话
                    </Button>
                  </div>
                  {chats.length > 5 && (
                    <div className="mb-1.5">
                      <InputGroup className="h-7 text-xs">
                        <InputGroupAddon>
                          <Search className="size-3.5" />
                        </InputGroupAddon>
                        <InputGroupInput
                          placeholder="搜索对话…"
                          value={historyQuery}
                          onChange={(e) => setHistoryQuery(e.target.value)}
                        />
                      </InputGroup>
                    </div>
                  )}
                  <div className="flex max-h-64 flex-col gap-0.5 overflow-y-auto">
                    {filteredChats.length === 0 ? (
                      <p className="py-6 text-center text-xs text-muted-foreground">
                        暂无历史对话
                      </p>
                    ) : (
                      filteredChats.map((c) => {
                        const isSelected = c.id === selected && !topic;
                        const chatTopics = (view?.conversations ?? []).filter(
                          (cv) => cv.chatId === c.id && cv.kind === "topic",
                        );
                        return (
                          <div key={c.id} className="flex flex-col gap-0.5">
                            <button
                              type="button"
                              className={cn(
                                "flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left text-xs transition-colors hover:bg-control-hover focus-visible:bg-control-focus",
                                isSelected &&
                                  "bg-control-selected font-medium text-foreground",
                              )}
                              onClick={() => {
                                chooseChat(c.id, "");
                                setHistoryOpen(false);
                              }}
                            >
                              <MessageCircle className="size-3.5 shrink-0 text-muted-foreground" />
                              <span className="min-w-0 flex-1 truncate">
                                {c.title || "未命名对话"}
                              </span>
                              {isSelected && (
                                <Check className="size-3.5 shrink-0 text-foreground" />
                              )}
                            </button>
                            {chatTopics.map((tp) => {
                              const tpSelected =
                                c.id === selected && topic === tp.id;
                              return (
                                <button
                                  key={tp.id}
                                  type="button"
                                  className={cn(
                                    "flex w-full items-center gap-1.5 rounded-md py-1 pr-2 pl-6 text-left text-[11.5px] text-muted-foreground transition-colors hover:bg-control-hover hover:text-foreground focus-visible:bg-control-focus",
                                    tpSelected &&
                                      "bg-control-selected font-medium text-foreground",
                                  )}
                                  onClick={() => {
                                    chooseChat(c.id, tp.id);
                                    setHistoryOpen(false);
                                  }}
                                >
                                  <Hash className="size-3 shrink-0 opacity-70" />
                                  <span className="min-w-0 flex-1 truncate">
                                    {tp.title || "话题"}
                                  </span>
                                  {tpSelected && (
                                    <Check className="size-3 shrink-0 text-foreground" />
                                  )}
                                </button>
                              );
                            })}
                          </div>
                        );
                      })
                    )}
                  </div>
                </PopoverContent>
              </Popover>

              {selected && onCreateTask && (
                <Button
                  type="button"
                  size="sm"
                  variant="ghost"
                  className="h-7 gap-1 px-2 text-xs text-muted-foreground hover:text-foreground"
                  onMouseDown={(e) => e.preventDefault()}
                  onClick={() =>
                    onCreateTask(
                      selected,
                      currentChat?.title ?? "",
                      topic || undefined,
                    )
                  }
                >
                  <ListPlus className="size-3.5 shrink-0" />
                  <span className="hidden lg:inline">从对话创建任务</span>
                  <span className="sr-only lg:hidden">从对话创建任务</span>
                </Button>
              )}
            </>
          )}

          {openWorkspace && (
            <Button
              type="button"
              size="sm"
              variant="ghost"
              className="h-7 px-2 text-xs"
              onClick={openWorkspace}
            >
              打开工作区
            </Button>
          )}

          {onAgentCreated && canManage(node) && (
            <Button
              type="button"
              size="icon-sm"
              variant="ghost"
              className="size-7 text-muted-foreground hover:text-foreground"
              aria-label="新建 Agent"
              title="新建 Agent"
              onClick={() => setCreating(true)}
            >
              <Plus className="size-4" />
            </Button>
          )}
        </div>
      </header>

      {tab === "terminal" && terminalAvailable ? (
        <Suspense fallback={<Loading />}>
          <TerminalPane
            key={terminalID}
            path={nodePath(
              id,
              `/agents/${encodeURIComponent(agent.id)}/terminal`,
            )}
            terminalId={terminalID}
            started={false}
            closing={false}
            onRestart={async () => {
              await nodeApi(
                id,
                `/agents/${encodeURIComponent(agent.id)}/terminal`,
                { ids: [terminalID] },
                "DELETE",
              ).catch(() => {});
              setTerminalID(crypto.randomUUID());
            }}
            style={{ flex: 1, minHeight: 0 }}
            selected
            dark={dark}
          />
        </Suspense>
      ) : tab === "profile" && canProfile ? (
        <div className="settings-scroll">
          <div className="settings-content">
            <section className="settings-category">
              <h2>Agent 配置</h2>
              <NodeAgentForm
                node={node}
                agent={agent}
                done={() => setTab("chat")}
              />
            </section>
          </div>
        </div>
      ) : tab === "diff" &&
        node.online &&
        node.features.includes("chat_controls_v1") &&
        (!canUseFiles(node) || !node.features.includes("git_v1")) ? (
        <NodeChanges node={node} agentId={agentId} sessionId={current?.id} />
      ) : tab === "diff" && node.online && canUseFiles(node) ? (
        <ChangeActionsContext.Provider
          value={{
            settings:
              view?.changeActionSettings ?? defaultChangeActionSettings,
            runAction: ({
              text: actionText,
              mode,
              label,
            }: ChangeActionDispatch) => {
              const fillRemoteDraft = () => {
                const key = `lever:node:${id}:${agentId}:${selected}:${topic}:draft`;
                const existing = sessionStorage.getItem(key) ?? "";
                const next = existing.trim()
                  ? `${existing}\n${actionText}`
                  : actionText;
                sessionStorage.setItem(key, next);
                setTab("chat");
              };
              const backgroundTopic = isBackgroundTopicMode(mode);
              const quiet = mode === "silent_topic";
              if (
                (mode === "send" || backgroundTopic) &&
                node.online &&
                !node.draining
              ) {
                void nodeApi<Receipt>(id, "/messages", {
                  commandId: crypto.randomUUID(),
                  agentId,
                  chatId: selected,
                  sessionId: !backgroundTopic && topic ? topic : undefined,
                  operation: backgroundTopic
                    ? "topic"
                    : topic
                      ? "reply"
                      : "main",
                  ...(quiet ? { quiet: true } : {}),
                  text: actionText,
                  attachmentIds: [],
                })
                  .then((receipt) => {
                    void queryClient.invalidateQueries({
                      queryKey: ["node", id],
                    });
                    if (backgroundTopic) {
                      const nextChatId = receipt.chatId || selected;
                      const nextTopicId = receipt.sessionId || "";
                      toast(
                        quiet
                          ? label
                            ? `已在后台静默执行「${label}」`
                            : "已静默创建后台话题执行"
                          : label
                            ? `已在后台话题执行「${label}」`
                            : "已创建后台话题执行",
                        {
                          description: quiet
                            ? "不产生未读与完成提醒，仅在失败或需要审批时提示。"
                            : undefined,
                          duration: quiet ? 4000 : 5000,
                          action:
                            nextChatId && nextTopicId
                              ? {
                                  label: "查看话题",
                                  onClick: () => {
                                    chooseChat(nextChatId, nextTopicId);
                                    setTab("chat");
                                  },
                                }
                              : undefined,
                        },
                      );
                      return;
                    }
                    if (!selected && receipt.chatId) {
                      chooseChat(receipt.chatId, "");
                    }
                    setTab("chat");
                  })
                  .catch((error: unknown) => {
                    toast.error(
                      error instanceof Error ? error.message : String(error),
                    );
                    if (!backgroundTopic) fillRemoteDraft();
                  });
                return;
              }
              if (mode !== "fill") {
                toast("当前无法直接执行，已填入输入框。");
              }
              fillRemoteDraft();
            },
          }}
        >
          <Suspense fallback={<Loading />}>
            <Diff
              nodeId={id}
              agent={agent}
              dark={dark}
              canReview={false}
              openFile={() => setTab("files")}
              onFeedback={async () => {
                throw new Error("请在对话中发送反馈");
              }}
            />
          </Suspense>
        </ChangeActionsContext.Provider>
      ) : tab === "files" && node.online && canUseFiles(node) ? (
        <Suspense fallback={<Loading />}>
          <Files
            source={{
              kind: "agent",
              id: agent.id,
              nodeId: id,
              readOnly: node.readOnlyFs,
            }}
            scope={agent.profile}
            dark={dark}
            active
          />
        </Suspense>
      ) : tab !== "chat" ? (
        <div className="flex flex-1 items-center justify-center p-6">
          <Empty role="status">
            <EmptyHeader>
              <EmptyTitle>
                {!node.online
                  ? "目标设备离线"
                  : tab === "files" && !node.features.includes("fs_v1")
                    ? "需要升级目标设备"
                    : "未开放此工作区权限"}
              </EmptyTitle>
              <EmptyDescription>
                {!node.online
                  ? "目标设备离线，上线后可继续访问。"
                  : tab === "files" && !node.features.includes("fs_v1")
                    ? "请升级目标设备的 Lever 以使用文件工作区。"
                    : "目标设备尚未开放此权限，可在其「远程与设备」设置中调整。"}
              </EmptyDescription>
            </EmptyHeader>
          </Empty>
        </div>
      ) : (
        <>
          {/* Compact topic selector strip on narrow screens when topics exist */}
          {selected && topics.length > 0 && (
            <div
              className="hub-topic-bar"
              data-mobile-only="true"
              role="navigation"
              aria-label="话题"
            >
              {[{ id: "", title: "主对话" }, ...topics].map((item) => {
                const active = topic === item.id;
                return (
                  <button
                    key={item.id || "main"}
                    type="button"
                    className={cn(
                      "node-ws-tab h-6 px-2 text-xs",
                      active && "bg-control-selected text-foreground",
                    )}
                    data-active={active || undefined}
                    onClick={() => chooseChat(selected, item.id)}
                  >
                    {item.id ? (
                      <Hash className="size-3 opacity-70" />
                    ) : (
                      <MessageCircle className="size-3 opacity-70" />
                    )}
                    <span className="max-w-32 truncate">{item.title}</span>
                  </button>
                );
              })}
            </div>
          )}

          <div className="flex min-h-0 flex-1">
            {topics.length > 0 && !hideTopicsSidebar && (
              <nav aria-label="话题" className="node-ws-topics">
                <div className="node-ws-topics-heading">
                  话题 ({topics.length})
                </div>
                {[{ id: "", title: "主对话" }, ...topics].map((item) => (
                  <button
                    key={item.id || "main"}
                    type="button"
                    className={cn(
                      "agent-activity-item",
                      topic === item.id && "selected",
                    )}
                    aria-current={topic === item.id ? "page" : undefined}
                    onClick={() => chooseChat(selected, item.id)}
                  >
                    {item.id ? (
                      <Hash className="size-3.5 shrink-0 text-muted-foreground" />
                    ) : (
                      <MessageCircle className="size-3.5 shrink-0 text-muted-foreground" />
                    )}
                    <span className="truncate">{item.title}</span>
                  </button>
                ))}
              </nav>
            )}
            <div className="relative flex min-w-0 flex-1 flex-col">
              <ImagePreviewProvider>
                <NodeChat
                  key={[id, agentId, selected, topic].join("/")}
                  targetRecord={targetRecord}
                  node={node}
                  agent={agent}
                  chat={selected}
                  topic={topic}
                  onSent={(chatID, topicID) => {
                    chooseChat(chatID, topicID ?? "");
                  }}
                  onOpenTool={(nextTab) => {
                    if (nextTab === "files" && openWorkspace) openWorkspace();
                    else setTab(nextTab);
                  }}
                  canOpenFiles={canFiles && node.online && canUseFiles(node)}
                  canOpenDiff={canDiff && node.online}
                  canOpenTerminal={!openWorkspace && terminalAvailable}
                  canOpenProfile={canProfile}
                  binaryWorkspace={openWorkspace}
                  sessionId={current?.id}
                  unread={current?.unreadSequence}
                  read={current?.readSequence}
                />
              </ImagePreviewProvider>
            </div>
          </div>
        </>
      )}
    </section>
  );
}

function NodeChat({
  targetRecord,
  node,
  agent,
  chat,
  topic,
  onSent,
  onOpenTool,
  canOpenFiles,
  canOpenDiff,
  canOpenTerminal,
  canOpenProfile,
  binaryWorkspace,
  sessionId,
  unread = 0,
  read = 0,
}: {
  targetRecord?: string;
  node: NodeDescriptor;
  agent: NodeOverview["agents"][number];
  chat: string;
  topic: string;
  onSent: (id: string, topic?: string) => void;
  onOpenTool: (tab: string) => void;
  canOpenFiles: boolean;
  canOpenDiff: boolean;
  canOpenTerminal: boolean;
  canOpenProfile: boolean;
  binaryWorkspace?: () => void;
  sessionId?: string;
  unread?: number;
  read?: number;
}) {
  const id = node.nodeId;
  const agentId = agent.id;
  const { preferences } = usePreferences();
  const qc = useQueryClient();
  const apiBase = `/api${nodePath(id, "")}`;
  const showAttachments =
    !!canUseFiles(node) && node.online && !binaryWorkspace;
  const previewFiles =
    showAttachments && node.features.includes("workspace_assets_v1");
  const draftKey = `lever:node:${id}:${agentId}:${chat}:${topic}:draft`;
  const [text, setText] = useState(
    () => sessionStorage.getItem(draftKey) ?? "",
  );
  const [pending, setPending] = useState(
    () => sessionStorage.getItem(draftKey + ":command") ?? "",
  );
  const [newTopic, setNewTopic] = useState(false);
  const [modelChoice, setModelChoice] = useState("");
  const preview = useImagePreview();
  const [composerDockRef, composerDockHeight] =
    useFloatingDockHeight<HTMLFormElement>();
  const composer = useQuery({
    queryKey: ["node", id, "composer", agentId],
    enabled: node.online && node.features.includes("chat_controls_v1"),
    queryFn: () => nodeApi<ComposerMeta>(id, `/agents/${agentId}/composer`),
  });
  const supportsModelRefresh = node.features.includes("model_refresh_v1");
  const refreshModels = useMutation({
    mutationFn: () =>
      nodeApi<ComposerMeta>(
        id,
        `/agents/${encodeURIComponent(agentId)}/composer?refresh=true`,
      ),
    onSuccess: (fresh) => {
      qc.setQueryData(["node", id, "composer", agentId], fresh);
      const errEntries = Object.entries(fresh.providerErrors ?? {});
      if (errEntries.length > 0) {
        toast.error(errEntries.map(([, msg]) => msg).join("；"));
      } else {
        toast.success("已刷新模型列表");
      }
    },
    onError: (err) => {
      toast.error(
        err instanceof Error ? err.message : "刷新模型列表失败",
      );
    },
  });
  const models = (composer.data?.providers ?? []).flatMap((p) =>
    (p.models ?? []).map((m) => {
      const fullModel = m.name || m.id;
      return {
        value: JSON.stringify([p.id, m.id]),
        name: `${p.name} · ${fullModel}`,
        compactName: `${p.name} · ${compactModelDisplayName(fullModel)}`,
        selection: {
          provider: p.id,
          model: m.id,
          effort: m.defaultEffort ?? "",
          fast: false,
        },
      };
    }),
  );
  const selectedModel = models.find((m) => m.value === modelChoice);
  const selection = selectedModel?.selection;
  const attachmentKey = draftKey + ":attachments";
  const [attachments, setAttachments] = useState<Attachment[]>(() => {
    try {
      return JSON.parse(sessionStorage.getItem(attachmentKey) ?? "[]");
    } catch {
      return [];
    }
  });
  const rememberAttachments = (files: Attachment[]) => {
    setAttachments(files);
    sessionStorage.setItem(attachmentKey, JSON.stringify(files));
  };
  const upload = useMutation({
    mutationFn: async (file: File) => {
      const body = new FormData();
      body.append("file", file);
      const attachment = await nodeApi<Attachment>(
        id,
        chat ? `/chats/${chat}/attachments` : `/agents/${agentId}/attachments`,
        body,
      );
      rememberAttachments([...attachments, attachment]);
    },
  });
  const [unconfirmed, setUnconfirmed] = useState(false);
  const applying = useRef(false);
  const firstPageSize = targetRecord ? historyPageSize : initialHistoryPageSize;
  const key = ["node", id, "chat", chat, topic, firstPageSize];
  const pages = useInfiniteQuery({
    queryKey: key,
    enabled: !!chat && node.online,
    initialPageParam: 0,
    queryFn: async ({ pageParam, signal }) => {
      const before = `?limit=${pageParam ? historyPageSize : firstPageSize}&before=${pageParam}&steps=collapsed&toolOutput=lazy`;
      if (topic) {
        const page = await nodeApi<
          SessionRuns & { requests: ChatView["requests"] }
        >(id, `/sessions/${topic}/runs${before}`, undefined, "GET", signal);
        return {
          runs: (page.runs ?? []).slice().reverse(),
          requests: page.requests ?? [],
          next: page.nextBefore,
        };
      }
      const page = await nodeApi<ChatView>(
        id,
        `/chats/${chat}${before}`,
        undefined,
        "GET",
        signal,
      );
      return {
        runs: page.runs ?? [],
        requests: page.requests ?? [],
        queue: page.sessions?.find((s) => s.queuePaused)?.id,
        next: page.hasMore ? page.entries[0]?.sequence : undefined,
      };
    },
    getNextPageParam: (p) => p.next,
  });
  useEffect(() => {
    if (!node.online || !pages.isSuccess || !sessionId || unread <= read)
      return;
    void nodeApi(id, "/sessions/read", {
      items: [{ sessionId, sequence: unread }],
    }).catch(() => {});
  }, [id, node.online, pages.isSuccess, sessionId, unread, read]);
  const change = (value: string) => {
    setText(value);
    sessionStorage.setItem(draftKey, value);
  };
  const clearPending = () => {
    setUnconfirmed(false);
    setPending("");
    sessionStorage.removeItem(draftKey + ":command");
  };
  const sent = (receipt: Receipt) => {
    clearPending();
    change("");
    rememberAttachments([]);
    void qc.invalidateQueries({ queryKey: ["node", id] });
    if (receipt.chatId)
      onSent(receipt.chatId, newTopic ? receipt.sessionId : undefined);
    setNewTopic(false);
  };
  const send = useMutation({
    mutationFn: async () => {
      if (applying.current) return;
      applying.current = true;
      try {
        if (pending && !unconfirmed) {
          const receipt = await nodeApi<Receipt>(
            id,
            "/commands/" + pending,
          ).catch((e) => {
            if (e instanceof APIError && e.status === 404) {
              setUnconfirmed(true);
              throw new Error("设备没有此消息的回执，可用原编号重新提交。");
            }
            throw e;
          });
          sent(receipt);
          return;
        }
        const commandId = pending || crypto.randomUUID();
        setUnconfirmed(false);
        setPending(commandId);
        sessionStorage.setItem(draftKey + ":command", commandId);
        try {
          sent(
            await nodeApi<Receipt>(id, "/messages", {
              commandId,
              agentId,
              chatId: chat,
              sessionId: newTopic ? undefined : topic,
              operation: newTopic ? "topic" : topic ? "reply" : "main",
              selection,
              text,
              attachmentIds: attachments.map((f) => f.id),
            }),
          );
        } catch (e) {
          if (e instanceof APIError && e.status >= 400 && e.status < 500)
            clearPending();
          throw e;
        }
      } finally {
        applying.current = false;
      }
    },
  });
  const canSubmit =
    !send.isPending &&
    node.online &&
    !node.draining &&
    !upload.isPending &&
    (!!pending || !!text.trim() || attachments.length > 0);
  const triggerSend = () => {
    if (canSubmit) send.mutate();
  };

  const accessWithdrawn =
    pages.error instanceof APIError &&
    [401, 403, 404].includes(pages.error.status);
  useEffect(() => {
    if (accessWithdrawn) {
      sessionStorage.removeItem(draftKey);
      sessionStorage.removeItem(draftKey + ":command");
      sessionStorage.removeItem(attachmentKey);
    }
  }, [accessWithdrawn, draftKey, attachmentKey]);
  const focusedRecord = useRef("");
  useEffect(() => {
    if (
      !targetRecord ||
      !pages.isSuccess ||
      focusedRecord.current === targetRecord
    )
      return;
    const el = document.getElementById("hub-record-" + targetRecord);
    if (el) {
      el.scrollIntoView({ block: "center" });
      focusedRecord.current = targetRecord;
    }
  }, [targetRecord, pages.dataUpdatedAt, pages.isSuccess]);
  if (accessWithdrawn)
    return (
      <div className="p-6">
        <ErrorNotice error={pages.error!} />
      </div>
    );
  const history = (pages.data?.pages ?? []).slice().reverse();
  const runs = history.flatMap((p) => p.runs);
  const runIds = new Set(runs.map((run) => run.id));
  const requests = new Map(
    history.flatMap((p) => p.requests).map((r) => [r.id, r]),
  );
  const requestsByRun = new Map<string, Request[]>();
  const orphanRequests: Request[] = [];
  for (const request of requests.values()) {
    if (runIds.has(request.runId)) {
      const list = requestsByRun.get(request.runId);
      if (list) list.push(request);
      else requestsByRun.set(request.runId, [request]);
    } else {
      orphanRequests.push(request);
    }
  }
  const renderNodeRequest = (request: Request) =>
    request.status !== "pending" ? (
      request.kind === "question" && (request.questions?.length ?? 0) > 0 ? (
        <AnsweredQuestionCard
          key={request.id}
          id={"hub-record-" + request.id}
          request={request}
        />
      ) : (
        <p
          key={request.id}
          id={"hub-record-" + request.id}
          className="text-xs text-muted-foreground"
        >
          {request.title} ·{" "}
          {request.answer
            ? request.answer.allow
              ? "已允许"
              : "已拒绝"
            : "已处理"}
        </p>
      )
    ) : (
      <div key={request.id} id={"hub-record-" + request.id}>
        <RequestCard
          request={{ ...request, questions: request.questions ?? [] }}
          onSubmit={async (answer) => {
            if (!node.online) throw new Error("设备离线");
            await confirmedAction(
              id,
              answer === "allow-run"
                ? `/runs/${request.runId}/approvals`
                : `/requests/${request.id}/answer`,
              answer === "allow-run" ? {} : answer,
            );
            void qc.invalidateQueries({ queryKey: key });
          }}
          onCancelTimeout={async () => {
            if (!node.online) throw new Error("设备离线");
            await confirmedAction(
              id,
              `/requests/${request.id}/cancel-timeout`,
              {},
            );
            void qc.invalidateQueries({ queryKey: key });
          }}
        />
      </div>
    );

  return (
    <>
      <div
        className="relative flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden"
        style={
          composerDockHeight > 0
            ? ({
                "--timeline-bottom-inset": `${composerDockHeight}px`,
              } as CSSProperties)
            : undefined
        }
      >
        <div
          className="chat-scroll px-(--conversation-gutter) py-5"
          inert={!!preview.file}
          style={
            composerDockHeight > 0
              ? { paddingBottom: composerDockHeight + 20 }
              : undefined
          }
        >
        <div className="conversation flex flex-col gap-6">
          {pages.hasNextPage && (
            <div className="flex justify-center">
              <Button
                variant="ghost"
                size="sm"
                className="text-xs text-muted-foreground"
                disabled={pages.isFetchingNextPage}
                onClick={() => void pages.fetchNextPage()}
              >
                加载更早对话
              </Button>
            </div>
          )}
          {pages.isError && <ErrorNotice error={pages.error} />}
          {pages.isLoading && <Loading />}
          {!pages.isLoading && runs.length === 0 && (
            <div className="mx-auto my-12 flex w-full max-w-[36rem] flex-col gap-4">
              <header className="flex items-center gap-3">
                <AgentAvatar agent={agent} nodeId={id} />
                <div className="min-w-0">
                  <h2 className="truncate text-lg leading-tight font-semibold tracking-tight">
                    {agent.name}
                  </h2>
                  <p className="text-xs text-muted-foreground">
                    {[
                      node.name,
                      agent.profile.model || agent.profile.provider,
                    ]
                      .filter(Boolean)
                      .join(" · ")}
                  </p>
                </div>
              </header>
              {agent.profile.description && (
                <p className="text-sm leading-relaxed text-muted-foreground">
                  {agent.profile.description}
                </p>
              )}
              <div className="flex flex-wrap gap-2">
                {canOpenFiles && (
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    onClick={() => onOpenTool("files")}
                  >
                    <Folders data-icon="inline-start" />
                    文件
                  </Button>
                )}
                {canOpenDiff && (
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    onClick={() => onOpenTool("diff")}
                  >
                    <GitCompare data-icon="inline-start" />
                    变更
                  </Button>
                )}
                {canOpenTerminal && (
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    onClick={() => onOpenTool("terminal")}
                  >
                    <TerminalSquare data-icon="inline-start" />
                    终端
                  </Button>
                )}
                {canOpenProfile && (
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    onClick={() => onOpenTool("profile")}
                  >
                    <User data-icon="inline-start" />
                    配置
                  </Button>
                )}
              </div>
            </div>
          )}
          {runs.map((run) => {
            const runRequests = requestsByRun.get(run.id) ?? [];
            const hasAssistant =
              (run.items?.length ?? 0) > 0 ||
              (run.stepCount ?? 0) > 0 ||
              runRequests.length > 0 ||
              !!run.error ||
              ["starting", "running", "waiting_user", "unverifiable", "unknown"].includes(
                run.status,
              );
            return (
              <article
                id={"hub-record-" + run.id}
                key={run.id}
                className="run-content"
              >
                <UserMessage
                  message={run}
                  apiBase={apiBase}
                  showAttachments={showAttachments}
                  previewFiles={previewFiles}
                />
                {hasAssistant && (
                  <div className="flex min-w-0 flex-col gap-2.5">
                    <div className="agent-author flex items-center gap-2 text-xs text-muted-foreground">
                      <AgentAvatar agent={agent} nodeId={id} size="xs" />
                      <span className="font-medium text-foreground">
                        {agent.name}
                      </span>
                      {run.status === "running" && (
                        <Badge variant="secondary" className="h-4 px-1.5 text-[10px]">
                          运行中
                        </Badge>
                      )}
                      {run.status === "waiting_user" && (
                        <Badge variant="outline" className="h-4 px-1.5 text-[10px] text-[var(--status-attention)]">
                          等待处理
                        </Badge>
                      )}
                    </div>
                    <div className="message-body">
                      <NodeRunResponse
                        nodeId={id}
                        online={node.online}
                        run={run}
                        requests={runRequests}
                        renderRequest={renderNodeRequest}
                        apiBase={apiBase}
                        showAttachments={showAttachments}
                        previewFiles={previewFiles}
                      />
                    </div>
                    {run.status === "unverifiable" && (
                      <p role="status" className="text-xs text-muted-foreground">
                        连接中断，运行结果待确认
                      </p>
                    )}
                    {run.error && (
                      <p
                        role="alert"
                        className="rounded-lg border border-destructive/25 bg-destructive/10 px-3 py-2 text-xs text-destructive"
                      >
                        {run.error}
                      </p>
                    )}
                    <RunActions node={node} run={run} />
                  </div>
                )}
              </article>
            );
          })}
          {history[history.length - 1]?.queue && (
            <NodeAction
              node={node}
              path={`/sessions/${history[history.length - 1].queue}/queue/resume`}
              label="恢复队列"
            />
          )}
          {orphanRequests
            .filter((r) => r.status !== "pending")
            .map(renderNodeRequest)}
          {orphanRequests
            .filter((r) => r.status === "pending")
            .map(renderNodeRequest)}
        </div>
      </div>
        <ImagePreview />
      </div>

      {/* Desktop-aligned Composer */}
      <form
        ref={composerDockRef}
        className="hub-composer-dock composer-dock-floating"
        onSubmit={(e) => {
          e.preventDefault();
          triggerSend();
        }}
      >
        <div className="mx-auto flex w-full max-w-(--chat-content-width,850px) flex-col gap-1.5">
          {upload.error && <ErrorNotice error={upload.error} />}
          {send.isError && <ErrorNotice error={send.error} />}
          {!node.online && (
            <p
              role="status"
              className="composer-dock-pill mx-0 w-fit text-xs text-muted-foreground"
            >
              设备离线。草稿已保留，上线后可加载更早历史。
            </p>
          )}
          <div className="hub-composer-box">
            {attachments.length > 0 && (
              <div className="flex flex-wrap items-center gap-1.5 px-3 pt-2.5">
                {attachments.map((f) => (
                  <span
                    key={f.id}
                    className="inline-flex items-center gap-1.5 rounded-md border border-(--surface-border) bg-(--panel-background) px-2 py-0.5 text-xs text-foreground"
                  >
                    <Paperclip className="size-3 text-muted-foreground" />
                    <span className="max-w-44 truncate">{f.name}</span>
                    <button
                      type="button"
                      aria-label={`移除 ${f.name}`}
                      disabled={!!pending || upload.isPending}
                      className="text-muted-foreground hover:text-foreground"
                      onClick={() =>
                        rememberAttachments(
                          attachments.filter((a) => a.id !== f.id),
                        )
                      }
                    >
                      <X className="size-3" />
                    </button>
                  </span>
                ))}
              </div>
            )}
            <Textarea
              value={text}
              aria-label="消息"
              rows={1}
              className="hub-composer-input"
              placeholder={
                node.online
                  ? newTopic
                    ? `在 ${agent.name} 开启新话题…`
                    : `给 ${agent.name} 发消息…`
                  : "设备离线，草稿将自动保留…"
              }
              readOnly={!!pending}
              onChange={(e) => change(e.target.value)}
              onKeyDown={(e) => {
                if (e.nativeEvent.isComposing || e.key !== "Enter") return;
                const wantMod = preferences.sendShortcut === "mod-enter";
                if (wantMod ? e.metaKey || e.ctrlKey : !e.shiftKey && !e.altKey) {
                  e.preventDefault();
                  triggerSend();
                }
              }}
            />
            <div className="hub-composer-bar">
              <div className="hub-composer-tools">
                {canUseFiles(node) && !binaryWorkspace && (
                  <label
                    className={cn(
                      "inline-flex h-7 cursor-pointer items-center gap-1 rounded-md px-2 text-xs text-muted-foreground transition-colors hover:bg-control-hover hover:text-foreground",
                      (!node.online ||
                        !!pending ||
                        upload.isPending ||
                        attachments.length >= 8) &&
                        "pointer-events-none opacity-45",
                    )}
                    title="添加附件"
                  >
                    <Paperclip className="size-3.5" />
                    <span className="hidden sm:inline">添加附件</span>
                    <input
                      aria-label="添加附件"
                      type="file"
                      className="sr-only"
                      disabled={
                        !node.online ||
                        !!pending ||
                        upload.isPending ||
                        attachments.length >= 8
                      }
                      onChange={(e) => {
                        const file = e.target.files?.[0];
                        e.target.value = "";
                        if (file) upload.mutate(file);
                      }}
                    />
                  </label>
                )}
                {chat && !topic && (
                  <Button
                    type="button"
                    variant={newTopic ? "secondary" : "ghost"}
                    aria-pressed={newTopic}
                    size="sm"
                    className="h-7 gap-1 px-2 text-xs font-normal"
                    disabled={!!pending}
                    onClick={() => setNewTopic((v) => !v)}
                  >
                    <MessagesCircle className="size-3.5" />
                    发起话题
                  </Button>
                )}
                {binaryWorkspace && canUseFiles(node) && (
                  <Button
                    type="button"
                    size="sm"
                    variant="ghost"
                    className="h-7 gap-1 px-2 text-xs font-normal text-muted-foreground"
                    onClick={binaryWorkspace}
                  >
                    <Paperclip className="size-3.5" />
                    附件与文件
                  </Button>
                )}
                {(models.length > 0 ||
                  (composer.data?.providers?.length ?? 0) > 0) && (
                  <div className="flex items-center gap-0.5">
                    {!!models.length && (
                      <Select
                        value={modelChoice || "default"}
                        disabled={!!pending || !node.online}
                        onValueChange={(v) =>
                          setModelChoice(v === "default" ? "" : v)
                        }
                      >
                        <SelectTrigger
                          size="sm"
                          aria-label="运行模型"
                          className="node-ws-model-trigger"
                          title={selectedModel?.name}
                        >
                          <SelectValue>
                            {selectedModel?.compactName ?? "沿用当前模型"}
                          </SelectValue>
                        </SelectTrigger>
                        <SelectContent>
                          <SelectItem value="default">沿用当前模型</SelectItem>
                          {models.map((m) => (
                            <SelectItem key={m.value} value={m.value}>
                              {m.name}
                            </SelectItem>
                          ))}
                        </SelectContent>
                      </Select>
                    )}
                    <Button
                      type="button"
                      variant="ghost"
                      size="icon-xs"
                      aria-label="刷新模型列表"
                      title={
                        !node.online
                          ? "电脑离线，无法刷新模型列表"
                          : !supportsModelRefresh
                            ? "请升级桌面端 Lever 以支持远程刷新模型列表"
                            : "刷新模型列表"
                      }
                      disabled={
                        !node.online ||
                        !supportsModelRefresh ||
                        refreshModels.isPending
                      }
                      onClick={() => refreshModels.mutate()}
                    >
                      <RefreshCw
                        className={cn(
                          "size-3.5",
                          refreshModels.isPending && "animate-spin",
                        )}
                      />
                    </Button>
                  </div>
                )}
              </div>

              {pending ? (
                <Button type="submit" size="sm" disabled={!canSubmit}>
                  {unconfirmed ? "重新提交" : "查询发送结果"}
                </Button>
              ) : (
                <Button
                  type="submit"
                  size="icon-sm"
                  className="hub-composer-send"
                  aria-label="发送"
                  title="发送"
                  disabled={!canSubmit}
                >
                  <ArrowUp className="size-4" />
                </Button>
              )}
            </div>
          </div>
        </div>
      </form>
    </>
  );
}

function NodeRunResponse({
  nodeId,
  online,
  run,
  requests,
  renderRequest,
  apiBase,
  showAttachments,
  previewFiles,
}: {
  nodeId: string;
  online: boolean;
  run: Run;
  requests: Request[];
  renderRequest: (request: Request) => ReactNode;
  apiBase: string;
  showAttachments: boolean;
  previewFiles: boolean;
}) {
  const { t } = useTranslation();
  const [open, setOpen] = useState(false);
  const hasSteps = (run.stepCount ?? 0) > 0;
  const path = `/runs/${encodeURIComponent(run.id)}`;
  const previewEndpoint = previewFiles
    ? `${apiBase}${path}/preview`
    : undefined;
  const detail = useQuery({
    queryKey: ["node", nodeId, "run", run.id, run.status],
    queryFn: ({ signal }) =>
      nodeApi<Run>(
        nodeId,
        `${path}?toolOutput=lazy`,
        undefined,
        "GET",
        signal,
      ),
    enabled: open && hasSteps,
    staleTime: 60_000,
  });
  const full = hasSteps && open ? detail.data : undefined;
  const requestById = new Map(requests.map((request) => [request.id, request]));
  const visibleItems = full?.items ?? run.items ?? [];
  const anchoredQuestionIds = new Set<string>();
  for (const item of visibleItems) {
    if (item.kind === "question" && requestById.has(item.id)) {
      anchoredQuestionIds.add(item.id);
    }
  }
  const unanchoredRequests = requests.filter(
    (request) => !anchoredQuestionIds.has(request.id),
  );
  const isResolvedQuestion = (request: Request) =>
    request.status !== "pending" &&
    request.kind === "question" &&
    (request.questions?.length ?? 0) > 0;
  const unanchoredResolvedQuestions =
    unanchoredRequests.filter(isResolvedQuestion);
  const unanchoredTrailingRequests = unanchoredRequests.filter(
    (request) => !isResolvedQuestion(request),
  );
  const render = (items: Run["items"]) =>
    responseParts(
      items.filter(
        (item) => item.kind !== "question" || requestById.has(item.id),
      ),
    ).map((part) =>
      Array.isArray(part) ? (
        <RunActivity
          key={part[0].id}
          items={part}
          detailPath={nodePath(nodeId, path)}
          runStatus={run.status}
          live={online && run.status === "running"}
          autoExpandThinking={run.selection?.provider === "antigravity"}
          previewEndpoint={previewEndpoint}
        />
      ) : part.kind === "question" ? (
        (() => {
          const request = requestById.get(part.id);
          return request ? renderRequest(request) : null;
        })()
      ) : part.kind === "user" ? (
        part.message && (
          <UserMessage
            key={part.id}
            message={part.message}
            apiBase={apiBase}
            showAttachments={showAttachments}
            previewFiles={previewFiles}
          />
        )
      ) : (
        <ChatMarkdown
          key={part.id}
          text={part.text}
          citations={part.citations}
          fallbackItems={full?.items ?? run.items}
          running={
            online && run.status === "running" && part.status === "running"
          }
          endpoint={previewEndpoint}
        />
      ),
    );
  const body = !hasSteps ? (
    render(run.items ?? [])
  ) : (
    <>
      <RunWorkDetails
        label={t("chat.activity")}
        expandable
        onOpenChange={setOpen}
      >
        {full ? (
          render(
            full.items.at(-1)?.kind === "text"
              ? full.items.slice(0, -1)
              : full.items,
          )
        ) : detail.error ? (
          <ErrorNotice
            error={detail.error}
            retry={() => void detail.refetch()}
          />
        ) : (
          <Loading />
        )}
      </RunWorkDetails>
      {full
        ? full.items.at(-1)?.kind === "text" && render([full.items.at(-1)!])
        : render(run.items ?? [])}
    </>
  );
  return (
    <>
      {unanchoredResolvedQuestions.map(renderRequest)}
      {body}
      {unanchoredTrailingRequests.map(renderRequest)}
    </>
  );
}

type HistoryPage = {
  runs: Run[];
  requests: ChatView["requests"];
  next?: number;
  queue?: string;
};

async function confirmedAction(id: string, path: string, body: unknown = {}) {
  const key = `lever:node:${id}:action:${path}`;
  const previous = sessionStorage.getItem(key);
  if (previous) {
    try {
      const receipt = await nodeApi<Receipt>(id, "/commands/" + previous);
      sessionStorage.removeItem(key);
      return receipt;
    } catch (e) {
      if (!(e instanceof APIError && e.status === 404)) throw e;
    }
  }
  const commandId = previous || crypto.randomUUID();
  sessionStorage.setItem(key, commandId);
  try {
    const result = await nodeApi<Receipt>(id, path, {
      ...(body as object),
      commandId,
    });
    sessionStorage.removeItem(key);
    return result;
  } catch (e) {
    if (e instanceof APIError && e.status >= 400 && e.status < 500)
      sessionStorage.removeItem(key);
    throw e;
  }
}
function NodeAction({
  node,
  path,
  label,
}: {
  node: NodeDescriptor;
  path: string;
  label: string;
}) {
  const qc = useQueryClient();
  const action = useMutation({
    mutationFn: () => confirmedAction(node.nodeId, path),
    onSuccess: () => qc.invalidateQueries({ queryKey: ["node", node.nodeId] }),
  });
  return (
    <div>
      <Button
        size="sm"
        variant="outline"
        disabled={!node.online || action.isPending}
        onClick={() => action.mutate()}
      >
        {label}
      </Button>
      {action.error && <ErrorNotice error={action.error} />}
    </div>
  );
}
function RunActions({ node, run }: { node: NodeDescriptor; run: Run }) {
  if (!node.online || run.superseded) return null;
  let op: string, label: string;
  switch (run.status) {
    case "paused":
      op = "resume";
      label = "继续";
      break;
    case "interrupted":
    case "failed":
      op = "retry";
      label = run.items?.length ? "继续或重试" : "重试";
      break;
    case "unknown":
      op = "resolve";
      label = "确认执行已结束";
      break;
    case "starting":
    case "running":
    case "waiting_user":
      op = run.canPause ? "pause" : "stop";
      label = run.canPause ? "暂停" : "停止";
      break;
    default:
      return null;
  }
  return (
    <NodeAction node={node} path={`/runs/${run.id}/${op}`} label={label} />
  );
}
function NodeChanges({
  node,
  agentId,
  sessionId,
}: {
  node: NodeDescriptor;
  agentId: string;
  sessionId?: string;
}) {
  const review = useQuery({
    queryKey: ["node", node.nodeId, "changes", agentId, sessionId],
    queryFn: () =>
      nodeApi<TurnReview>(
        node.nodeId,
        `/agents/${agentId}/changes?sessionId=${encodeURIComponent(sessionId ?? "")}`,
      ),
  });
  if (review.error)
    return (
      <div className="p-6">
        <ErrorNotice error={review.error} />
      </div>
    );
  if (!review.data) return <Loading />;
  const files = (review.data.changes ?? []).flatMap((c) =>
    (c.files ?? []).map((f) => ({ ...f, root: c.root.id })),
  );
  return (
    <div className="settings-scroll">
      <div className="settings-content">
        <section className="settings-section">
          <h3>本轮文件变更摘要</h3>
          <p className="settings-note">
            当前显示变更摘要。完整 Diff 需要目标设备开放工作区权限。
          </p>
          {files.length === 0 ? (
            <Empty className="panel-surface py-10">
              <EmptyHeader>
                <EmptyTitle>本轮没有文件变更</EmptyTitle>
              </EmptyHeader>
            </Empty>
          ) : (
            <div className="panel-surface divide-y divide-(--surface-border) overflow-hidden">
              {files.map((f) => (
                <div
                  className="flex items-center justify-between gap-3 px-4 py-2.5 text-[13px]"
                  key={f.root + "/" + f.path}
                >
                  <span className="flex min-w-0 items-center gap-2 font-mono text-xs">
                    <FileDiff className="size-3.5 shrink-0 text-muted-foreground" />
                    <span className="truncate">{f.path}</span>
                  </span>
                  <span className="flex shrink-0 items-center gap-2 font-mono text-xs tabular-nums">
                    <span className="text-[var(--diff-added)]">
                      +{f.additions}
                    </span>
                    <span className="text-[var(--diff-removed)]">
                      −{f.deletions}
                    </span>
                  </span>
                </div>
              ))}
            </div>
          )}
        </section>
      </div>
    </div>
  );
}
