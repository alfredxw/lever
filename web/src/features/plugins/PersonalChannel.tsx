import {
  useEffect,
  useId,
  useRef,
  useState,
  type ChangeEvent,
  type KeyboardEvent,
  type ReactNode,
} from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import {
  ArrowUpRight,
  ChevronDown,
  Ellipsis,
  GitBranch,
  Inbox,
  LogOut,
  Plus,
  Terminal,
  Trash2,
} from "lucide-react";
import { AnimatePresence, motion } from "motion/react";
import { QRCodeSVG } from "qrcode.react";
import { useTranslation } from "react-i18next";
import { api, queryClient } from "@/api/client";
import type {
  Agent,
  PersonalChannelArchiveSettings,
  PersonalChannelArchiveStats,
  PersonalChannelChatMode,
  PersonalChannelReceipt,
  PersonalChannelReplyMode,
  PersonalChannelRoute,
  PersonalChannelSettings,
  PersonalChannelView,
  Plugin,
  Selection,
} from "@/api/types.gen";
import { ErrorNotice, Loading } from "@/components/common";
import { Button } from "@/components/ui/button";
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "@/components/ui/collapsible";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { FieldError, FieldGroup } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { SearchableSelect } from "@/components/ui/searchable-select";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { AgentAvatar } from "@/features/agents/AgentAvatar";
import { ModelPicker } from "@/features/chat/ModelPicker";
import { connectionName } from "@/features/runtime/connections";
import { useModels, useProviders } from "@/features/runtime/queries";
import {
  SettingsChoiceRow,
  SettingsGroup,
  SettingsRow,
} from "@/features/settings/SettingsControls";
import { useAutoSave } from "@/hooks/useAutoSave";
import { usePrefersReducedMotion } from "@/hooks/usePrefersReducedMotion";
import type { AutoSaveMode } from "@/lib/autoSave";
import {
  CUSTOM_REACTION_OPTION as customReactionOption,
  FEISHU_REACTION_ICONS as reactionIcons,
  FEISHU_REACTION_PATTERN as reactionPattern,
  feishuReactionOption as reactionOption,
} from "./feishuReactions";
import {
  effectiveChannelReplyMode,
  formatRelativeUnixTime,
  PERSONAL_REPLY_MODES,
  summarizeAdvancedReply,
} from "./larkxArchiveModel";
import { LarkxArchiveSection } from "./LarkxArchiveSection";
import {
  PersonalRouteOverrides,
  type RouteDraft,
} from "./PersonalRouteOverrides";

const commandPattern = /^\/[\p{L}\p{N}_-]{1,48}$/u;
const chatIdPattern = /^[1-9][0-9]{0,30}$/;
const maxPersonalRoutes = 64;
const personalChatModes: readonly PersonalChannelChatMode[] = [
  "single",
  "byChat",
];

type LarkxTab = "commands" | "messages" | "package";

function words(value: string) {
  return value.split(/[\s,，]+/u).filter(Boolean);
}

let nextRouteDraftKey = 0;
function newRouteDraftKey() {
  nextRouteDraftKey += 1;
  return `route-${nextRouteDraftKey}`;
}

type RouteIssue =
  | { kind: "syntax" }
  | { kind: "duplicate"; commands: string[] };

type PersonalChannelPayload = Omit<
  PersonalChannelSettings,
  "prompt" | "chatMode" | "replyMode"
> & {
  prompt?: string;
  chatMode?: PersonalChannelChatMode;
  replyMode?: PersonalChannelReplyMode;
};

type PersonalDraft = {
  settings: PersonalChannelSettings;
  routes: RouteDraft[];
  restricted: boolean;
  chats: string;
  contextLimit: string;
  customReaction: boolean;
  archiveWatched: string;
  archiveExcluded: string;
};

function defaultArchiveSettings(): PersonalChannelArchiveSettings {
  return {
    enabled: false,
    mentions: true,
    includeAll: false,
    directMessages: true,
    myReplies: true,
    watchedChats: [],
    excludedChats: [],
    retentionDays: 30,
    contextBefore: 12,
    contextAfter: 6,
  };
}

function normalizeArchivePayload(
  archive?: PersonalChannelArchiveSettings,
): PersonalChannelArchiveSettings | undefined {
  if (!archive) return undefined;
  return {
    enabled: !!archive.enabled,
    mentions: !!archive.mentions,
    includeAll: !!archive.includeAll,
    directMessages: !!archive.directMessages,
    myReplies: !!archive.myReplies,
    watchedChats: archive.watchedChats ?? [],
    excludedChats: archive.excludedChats ?? [],
    retentionDays: archive.retentionDays || 30,
    contextBefore: archive.contextBefore ?? 12,
    contextAfter: archive.contextAfter ?? 6,
  };
}

function draftFromSettings(initial: PersonalChannelSettings): PersonalDraft {
  return {
    settings: initial,
    routes: (initial.routes ?? []).map((route) => ({
      ...route,
      key: newRouteDraftKey(),
      input: route.commands.join(" "),
      customReaction:
        !!route.reaction && !reactionIcons.has(route.reaction),
      contextLimitText: String(
        route.contextLimit && route.contextLimit > 0 ? route.contextLimit : 20,
      ),
    })),
    restricted: !!initial.chatIds?.length,
    chats: initial.chatIds?.join(" ") ?? "",
    contextLimit: String(initial.contextLimit || 20),
    customReaction: !!initial.reaction && !reactionIcons.has(initial.reaction),
    archiveWatched: initial.archive?.watchedChats?.join(" ") ?? "",
    archiveExcluded: initial.archive?.excludedChats?.join(" ") ?? "",
  };
}

function normalizePayload(
  settings: PersonalChannelPayload,
  supportsChannelModel: boolean,
  supportsChatMode: boolean,
  supportsReplyMode: boolean,
  supportsArchive: boolean,
): PersonalChannelPayload {
  const { prompt, chatMode, replyMode, sendSignature, archive, ...rest } =
    settings;
  const resolvedReplyMode = effectiveChannelReplyMode({
    replyMode: replyMode ?? "",
    threadReply: !!rest.threadReply,
  });
  return {
    threadReply: supportsReplyMode
      ? resolvedReplyMode === "thread"
      : !!rest.threadReply,
    signature: rest.signature ?? "",
    ...(sendSignature !== undefined ? { sendSignature } : {}),
    contextLimit: rest.contextLimit || 0,
    reaction: (rest.reaction ?? "").trim(),
    chatIds: rest.chatIds ?? [],
    routes: (rest.routes ?? []).map(
      ({
        agentId,
        enabled,
        commands,
        selection,
        replyMode: routeReplyMode,
        chatMode: routeChatMode,
        reaction: routeReaction,
        signature: routeSignature,
        prompt: routePrompt,
        contextLimit: routeContextLimit,
      }) => ({
        agentId,
        enabled,
        commands,
        ...(supportsChannelModel && selection ? { selection } : {}),
        ...(supportsReplyMode && routeReplyMode
          ? { replyMode: routeReplyMode }
          : {}),
        ...(supportsReplyMode && supportsChatMode && routeChatMode
          ? { chatMode: routeChatMode }
          : {}),
        ...(supportsReplyMode && routeReaction !== undefined
          ? { reaction: routeReaction.trim() }
          : {}),
        ...(supportsReplyMode && routeSignature !== undefined
          ? { signature: routeSignature }
          : {}),
        ...(supportsReplyMode &&
        supportsChannelModel &&
        routePrompt !== undefined
          ? { prompt: routePrompt.trim() }
          : {}),
        ...(supportsReplyMode && routeContextLimit !== undefined
          ? { contextLimit: routeContextLimit }
          : {}),
      }),
    ),
    ...(supportsChannelModel ? { prompt: (prompt ?? "").trim() } : {}),
    ...(supportsChatMode ? { chatMode: chatMode || "single" } : {}),
    ...(supportsReplyMode ? { replyMode: resolvedReplyMode } : {}),
    ...(supportsArchive && archive
      ? { archive: normalizeArchivePayload(archive) }
      : {}),
  };
}

function settingsSignature(
  settings: PersonalChannelPayload,
  supportsChannelModel: boolean,
  supportsChatMode: boolean,
  supportsReplyMode: boolean,
  supportsArchive: boolean,
) {
  return JSON.stringify(
    normalizePayload(
      settings,
      supportsChannelModel,
      supportsChatMode,
      supportsReplyMode,
      supportsArchive,
    ),
  );
}

function validateDraft(draft: PersonalDraft) {
  const routeIssues = new Map<string, RouteIssue>();
  const routeEmojiIssues = new Map<
    string,
    { invalid: boolean; empty: boolean }
  >();
  const routeLimitInvalid = new Set<string>();
  const seenCommands = new Map<string, { routeKey: string; command: string }>();
  const markDuplicate = (routeKey: string, command: string) => {
    const existing = routeIssues.get(routeKey);
    if (existing?.kind === "syntax") return;
    if (existing?.kind === "duplicate") {
      if (
        !existing.commands.some(
          (item) => item.toLowerCase() === command.toLowerCase(),
        )
      ) {
        existing.commands.push(command);
      }
      return;
    }
    routeIssues.set(routeKey, { kind: "duplicate", commands: [command] });
  };
  for (const route of draft.routes) {
    const routeReaction = (route.reaction ?? "").trim();
    const rEmojiEmpty = route.customReaction && !routeReaction;
    const rEmojiInvalid =
      route.customReaction && !reactionPattern.test(routeReaction);
    if (rEmojiInvalid || rEmojiEmpty) {
      routeEmojiIssues.set(route.key, {
        invalid: rEmojiInvalid,
        empty: rEmojiEmpty,
      });
    }
    const rLimitText = route.contextLimitText.trim();
    const rLimitNum = Number(rLimitText);
    if (
      route.contextLimit !== undefined &&
      route.contextLimit > 0 &&
      (!/^\d+$/.test(rLimitText) || rLimitNum < 1 || rLimitNum > 50)
    ) {
      routeLimitInvalid.add(route.key);
    }
    const commands = words(route.input);
    if (
      commands.length === 0 ||
      commands.length > 24 ||
      commands.some((cmd) => !commandPattern.test(cmd))
    ) {
      routeIssues.set(route.key, { kind: "syntax" });
      continue;
    }
    for (const cmd of commands) {
      const lower = cmd.toLowerCase();
      const existingOwner = seenCommands.get(lower);
      if (existingOwner !== undefined) {
        markDuplicate(existingOwner.routeKey, existingOwner.command);
        markDuplicate(route.key, cmd);
      } else {
        seenCommands.set(lower, { routeKey: route.key, command: cmd });
      }
    }
  }
  const hasRouteEmojiInvalid = Array.from(routeEmojiIssues.values()).some(
    (item) => item.invalid,
  );
  const reaction = draft.settings.reaction.trim();
  const emojiEmpty = draft.customReaction && !reaction;
  const emojiInvalid = draft.customReaction && !reactionPattern.test(reaction);
  const chatIds = words(draft.chats);
  const chatsEmpty = draft.restricted && chatIds.length === 0;
  const chatsInvalid =
    draft.restricted &&
    (chatIds.length === 0 ||
      chatIds.length > 256 ||
      chatIds.some((id) => !chatIdPattern.test(id)));
  const limitText = draft.contextLimit.trim();
  const limitNum = Number(limitText);
  const limitInvalid =
    !!draft.settings.contextLimit &&
    (!/^\d+$/.test(limitText) || limitNum < 1 || limitNum > 50);
  const watchedIds = words(draft.archiveWatched);
  const archiveWatchedInvalid =
    watchedIds.length > 256 || watchedIds.some((id) => !chatIdPattern.test(id));
  const excludedIds = words(draft.archiveExcluded);
  const archiveExcludedInvalid =
    excludedIds.length > 256 ||
    excludedIds.some((id) => !chatIdPattern.test(id));
  const valid =
    routeIssues.size === 0 &&
    !hasRouteEmojiInvalid &&
    routeLimitInvalid.size === 0 &&
    !emojiInvalid &&
    !chatsInvalid &&
    !limitInvalid &&
    !archiveWatchedInvalid &&
    !archiveExcludedInvalid;
  return {
    valid,
    routeIssues,
    routeEmojiIssues,
    routeLimitInvalid,
    emojiEmpty,
    emojiInvalid,
    chatsEmpty,
    chatsInvalid,
    limitInvalid,
    archiveWatchedInvalid,
    archiveExcludedInvalid,
  };
}

function buildPayload(
  draft: PersonalDraft,
  supportsChannelModel: boolean,
  supportsChatMode: boolean,
  supportsReplyMode: boolean,
  supportsArchive: boolean,
): PersonalChannelPayload {
  const { prompt, chatMode, replyMode, archive, ...replySettings } =
    draft.settings;
  return normalizePayload(
    {
      ...replySettings,
      ...(supportsChannelModel ? { prompt } : {}),
      ...(supportsChatMode ? { chatMode } : {}),
      ...(supportsReplyMode ? { replyMode } : {}),
      ...(supportsArchive
        ? {
            archive: {
              ...(archive ?? defaultArchiveSettings()),
              watchedChats: words(draft.archiveWatched),
              excludedChats: words(draft.archiveExcluded),
            },
          }
        : {}),
      chatIds: draft.restricted ? words(draft.chats) : [],
      contextLimit: draft.settings.contextLimit
        ? Number(draft.contextLimit.trim())
        : 0,
      reaction: draft.settings.reaction.trim(),
      routes: draft.routes.map(
        ({
          agentId,
          enabled,
          input,
          selection,
          replyMode: routeReplyMode,
          chatMode: routeChatMode,
          reaction: routeReaction,
          signature: routeSignature,
          prompt: routePrompt,
          contextLimit: routeContextLimit,
          contextLimitText,
        }) => ({
          agentId,
          enabled,
          ...(supportsChannelModel && selection ? { selection } : {}),
          ...(supportsReplyMode && routeReplyMode
            ? { replyMode: routeReplyMode }
            : {}),
          ...(supportsReplyMode && supportsChatMode && routeChatMode
            ? { chatMode: routeChatMode }
            : {}),
          ...(supportsReplyMode && routeReaction !== undefined
            ? { reaction: routeReaction.trim() }
            : {}),
          ...(supportsReplyMode && routeSignature !== undefined
            ? { signature: routeSignature }
            : {}),
          ...(supportsReplyMode &&
          supportsChannelModel &&
          routePrompt !== undefined
            ? { prompt: routePrompt.trim() }
            : {}),
          ...(supportsReplyMode && routeContextLimit !== undefined
            ? {
                contextLimit:
                  routeContextLimit > 0 ? Number(contextLimitText.trim()) : 0,
              }
            : {}),
          commands: words(input),
        }),
      ),
    },
    supportsChannelModel,
    supportsChatMode,
    supportsReplyMode,
    supportsArchive,
  );
}

function uniqueRouteCommand(name: string, routes: RouteDraft[]) {
  const base =
    name
      .trim()
      .replace(/[^\p{L}\p{N}_-]+/gu, "-")
      .replace(/^-+|-+$/g, "")
      .slice(0, 48) || "agent";
  const taken = new Set(
    routes.flatMap((route) =>
      words(route.input).map((cmd) => cmd.toLowerCase()),
    ),
  );
  if (!taken.has(`/${base.toLowerCase()}`)) return `/${base}`;
  for (let i = 2; i < 1000; i++) {
    const suffix = `-${i}`;
    const candidate = `/${base.slice(0, 48 - suffix.length)}${suffix}`;
    if (!taken.has(candidate.toLowerCase())) return candidate;
  }
  return `/${base}`;
}

function connectionTone(
  enabled: boolean,
  state: string,
): "positive" | "attention" | "error" | "muted" {
  if (!enabled) return "muted";
  if (state === "online") return "positive";
  if (state === "error" || state === "dependency" || state === "unsupported")
    return "error";
  return "attention";
}

function RouteModel({
  agent,
  choice,
  change,
}: {
  agent: Agent;
  choice?: Selection;
  change: (choice?: Selection) => void;
}) {
  const { t } = useTranslation();
  const [open, setOpen] = useState(false);
  const providers = useProviders();
  const profile = agent.profile;
  const base: Selection = {
    provider: profile.provider,
    model: profile.model,
    effort: profile.effort ?? "",
    fast: Boolean(profile.fast),
    ...(profile.speed ? { speed: profile.speed } : {}),
  };
  const selected = choice ?? base;
  const cwd =
    profile.roots.find(({ id }) => id === profile.primaryRootId)?.path ?? "";
  const catalog = useModels(
    selected.provider,
    cwd,
    !!choice && !!selected.provider,
  );
  const runtime = providers.data?.find(({ id }) => id === selected.provider);
  const name = runtime
    ? connectionName(runtime, providers.data ?? [], t)
    : selected.provider;
  return (
    <>
      <SettingsChoiceRow
        title={t("personal.routeModel")}
        description={
          choice
            ? undefined
            : [name, profile.model || t("profile.defaultModel")]
                .filter(Boolean)
                .join(" · ")
        }
        value={choice ? "override" : "inherit"}
        onChange={(value) => change(value === "override" ? base : undefined)}
        options={[
          { value: "inherit", label: t("personal.inheritModel") },
          { value: "override", label: t("personal.overrideModel") },
        ]}
      />
      {choice && (
        <SettingsRow title={t("profile.model")} description={name}>
          <ModelPicker
            providers={providers.data}
            catalog={catalog}
            value={choice}
            cwd={cwd}
            open={open}
            onOpenChange={setOpen}
            onChange={change}
            selectionForProvider={(provider, previous) =>
              previous ?? {
                provider,
                model: provider === base.provider ? base.model : "",
                effort: "",
                fast: false,
              }
            }
          />
        </SettingsRow>
      )}
    </>
  );
}

export function PersonalChannel({
  plugin,
  agents,
  onOpenChat,
  onOpenReceipt,
  onOpenAutomations,
  packagePanel,
}: {
  plugin: Plugin;
  agents: Agent[];
  onOpenChat: (chat: string, agent: string, title: string) => void;
  onOpenReceipt?: (receipt: PersonalChannelReceipt, title: string) => void;
  onOpenAutomations?: (automationId?: string) => void;
  packagePanel?: ReactNode;
}) {
  const { t, i18n } = useTranslation();
  const path = `/plugins/${plugin.id}/channel`;
  const providers = useProviders();
  const query = useQuery({
    queryKey: ["channel", plugin.id],
    queryFn: ({ signal }) =>
      api<PersonalChannelView>(path, undefined, "GET", signal),
    refetchInterval: plugin.enabled ? 1500 : false,
  });
  const [region, setRegion] = useState("feishu");
  const [signedOutTab, setSignedOutTab] = useState<"connect" | "package">(
    "connect",
  );
  const action = useMutation({
    mutationFn: (name: string) => api(path + "/" + name, { region }),
    onSuccess: () => query.refetch(),
  });
  const view = query.data;
  if (!view)
    return query.error ? <ErrorNotice error={query.error} /> : <Loading />;

  const builtinLarkx = plugin.builtin && plugin.manifest.id === "lever.larkx";
  const unsupported = builtinLarkx && view.state === "unsupported";
  const busy = action.isPending || !plugin.enabled || unsupported;
  const connecting = view.state === "preparing" || view.state === "connecting";
  const pairing = !view.account && (view.state === "pairing" || connecting);
  const last = view.last;
  const lastReaction = last?.reaction && reactionOption(last.reaction, t);
  const lastRuntime = providers.data?.find(
    ({ id }) => id === last?.selection?.provider,
  );
  const openLastReceipt = () => {
    if (!last) return;
    const title = last.chatName
      ? `${plugin.manifest.name} · ${last.chatName}`
      : plugin.manifest.name;
    if (onOpenReceipt) onOpenReceipt(last, title);
    else onOpenChat(last.chatId, last.agentId, title);
  };

  // Built-in Larkx uses the redesigned Option A layout:
  // - Signed-out: clean onboarding card + capability overview (+ optional package tab)
  // - Signed-in: compact connection strip + single tab bar (Slash commands | Message listening | Package & capabilities)
  if (builtinLarkx) {
    const tone = connectionTone(plugin.enabled, view.state);
    const stateLabel = t(
      `personal.state.${plugin.enabled ? view.state : "disabled"}`,
    );

    if (!view.account) {
      return (
        <div className="flex min-w-0 flex-col gap-5">
          {packagePanel && (
            <div
              className="plugins-sub-tabs"
              role="tablist"
              aria-label={t("personal.tabs.aria")}
            >
              <button
                type="button"
                role="tab"
                className="plugins-sub-tab"
                aria-selected={signedOutTab === "connect"}
                onClick={() => setSignedOutTab("connect")}
              >
                <Terminal className="size-3.5" aria-hidden="true" />
                {t("personal.tabs.connect")}
              </button>
              <button
                type="button"
                role="tab"
                className="plugins-sub-tab"
                aria-selected={signedOutTab === "package"}
                onClick={() => setSignedOutTab("package")}
              >
                <GitBranch className="size-3.5" aria-hidden="true" />
                {t("personal.tabs.package")}
              </button>
            </div>
          )}

          {signedOutTab === "package" && packagePanel ? (
            packagePanel
          ) : (
            <div className="larkx-onboard-box panel-surface">
              <div className="flex flex-wrap items-start justify-between gap-5">
                <div className="min-w-0 flex-1">
                  <div className="flex flex-wrap items-center gap-2">
                    <h3 className="text-[15px] font-semibold tracking-tight text-foreground">
                      {t("personal.onboard.title")}
                    </h3>
                    <span className="plugins-pill" data-tone={tone}>
                      <span
                        className="plugins-status-dot"
                        data-tone={tone}
                        aria-hidden="true"
                      />
                      <span role="status">{stateLabel}</span>
                    </span>
                  </div>
                  <p className="mt-1.5 text-xs leading-relaxed text-muted-foreground">
                    {t("personal.larkxConsent")}
                  </p>

                  {!unsupported && (
                    <div className="mt-4 flex flex-wrap items-center gap-2.5">
                      {!pairing && (
                        <ToggleGroup
                          type="single"
                          variant="segmented"
                          size="sm"
                          aria-label={t("channels.platform")}
                          value={region}
                          onValueChange={(value) => value && setRegion(value)}
                        >
                          <ToggleGroupItem value="feishu">
                            {t("channels.platformFeishu")}
                          </ToggleGroupItem>
                          <ToggleGroupItem value="lark">Lark</ToggleGroupItem>
                        </ToggleGroup>
                      )}
                      <Button
                        type="button"
                        size="sm"
                        variant={pairing ? "outline" : "default"}
                        disabled={busy}
                        onClick={() =>
                          action.mutate(pairing ? "logout" : "login")
                        }
                      >
                        {t(pairing ? "common.cancel" : "personal.scan")}
                      </Button>
                    </div>
                  )}
                  {action.error && (
                    <div className="mt-3">
                      <ErrorNotice error={action.error} />
                    </div>
                  )}
                </div>

                {view.qr && plugin.enabled && (
                  <div className="flex shrink-0 flex-col items-center gap-1.5">
                    <div className="feishu-qr-box">
                      <QRCodeSVG
                        value={view.qr}
                        size={152}
                        marginSize={2}
                        title={t("personal.scan")}
                      />
                    </div>
                    <span className="text-[11.5px] text-muted-foreground">
                      {t("personal.state.pairing")}
                    </span>
                  </div>
                )}
              </div>

              <div className="larkx-uses-grid">
                <div className="larkx-use-card">
                  <div className="larkx-use-card-title">
                    <Terminal className="size-3.5 shrink-0" aria-hidden="true" />
                    <span>{t("personal.onboard.commandsTitle")}</span>
                  </div>
                  <p className="larkx-use-card-desc">
                    {t("personal.onboard.commandsDesc")}
                  </p>
                </div>
                <div className="larkx-use-card">
                  <div className="larkx-use-card-title">
                    <Inbox className="size-3.5 shrink-0" aria-hidden="true" />
                    <span>{t("personal.onboard.messagesTitle")}</span>
                  </div>
                  <p className="larkx-use-card-desc">
                    {t("personal.onboard.messagesDesc")}
                  </p>
                </div>
              </div>
            </div>
          )}
        </div>
      );
    }

    const platformLabel =
      view.region === "lark" ? "Lark" : t("channels.platformFeishu");
    const monogram = view.account.trim().slice(0, 1).toUpperCase() || "L";
    const latestMessageTime = view.archiveStats?.latestMessageAt
      ? formatRelativeUnixTime(
          view.archiveStats.latestMessageAt,
          i18n.language,
          t,
        )
      : "";

    return (
      <div className="flex min-w-0 flex-col gap-5">
        {!plugin.enabled && (
          <p className="plugins-disabled-note" role="status">
            {t("plugins.disabledHint")}
          </p>
        )}

        {/* Compact top connection strip shared by both Command & Listening tabs */}
        <div className="larkx-conn-strip panel-surface">
          <div className="flex min-w-0 flex-1 items-center gap-3">
            <div className="feishu-bot-monogram" aria-hidden="true">
              {monogram}
            </div>
            <div className="flex min-w-0 flex-col gap-0.5">
              <div className="flex flex-wrap items-center gap-2">
                <span className="truncate text-sm font-semibold text-foreground">
                  {platformLabel} · {view.account}
                </span>
                <span className="feishu-status-pill" data-tone={tone}>
                  <span
                    className="feishu-status-dot"
                    data-tone={tone}
                    aria-hidden="true"
                  />
                  <span role="status">{stateLabel}</span>
                </span>
              </div>
              <div className="flex flex-wrap items-center gap-x-2 gap-y-0.5 text-xs text-muted-foreground tabular-nums">
                <span>{t("personal.ownerOnly")}</span>
                {latestMessageTime && (
                  <>
                    <span aria-hidden="true">·</span>
                    <span>
                      {t("personal.conn.latestMessage", {
                        time: latestMessageTime,
                      })}
                    </span>
                  </>
                )}
              </div>
            </div>
          </div>

          <div className="flex shrink-0 items-center gap-2">
            <Button
              type="button"
              variant="outline"
              size="sm"
              disabled={busy}
              onClick={() =>
                action.mutate(
                  view.state === "online" || connecting ? "pause" : "connect",
                )
              }
            >
              {t(
                view.state === "online" || connecting
                  ? "channels.pause"
                  : "channels.reconnect",
              )}
            </Button>
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button
                  type="button"
                  variant="ghost"
                  size="icon-sm"
                  aria-label={t("personal.conn.moreActions")}
                  disabled={action.isPending}
                >
                  <Ellipsis />
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end">
                <DropdownMenuItem
                  variant="destructive"
                  onSelect={() => action.mutate("logout")}
                >
                  <LogOut className="size-3.5" aria-hidden="true" />
                  {t("personal.logout")}
                </DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>
          </div>
          {action.error && (
            <div className="w-full pt-1">
              <ErrorNotice error={action.error} />
            </div>
          )}
        </div>

        <PersonalSettings
          key={plugin.id}
          pluginId={plugin.id}
          builtinLarkx
          channelState={plugin.enabled ? view.state : "disabled"}
          initial={view.settings}
          archiveStats={view.archiveStats}
          last={last}
          lastReaction={lastReaction}
          lastRuntime={lastRuntime}
          onOpenLast={openLastReceipt}
          onReconnect={() => action.mutate("connect")}
          onOpenAutomations={onOpenAutomations}
          packagePanel={packagePanel}
          path={path}
          agents={agents}
          refresh={() => query.refetch()}
        />
      </div>
    );
  }

  // Generic (non-builtin) personal-stdio-v1 channel plugins retain their existing single-page UI.
  return (
    <div className="flex min-w-0 flex-col gap-6">
      <SettingsGroup title={t("personal.account")}>
        <SettingsRow
          title={
            view.account
              ? `${view.region === "lark" ? "Lark" : t("channels.platformFeishu")} · ${view.account}`
              : t("personal.ownerOnly")
          }
          description={t("personal.consent")}
        >
          <span role="status" className="text-control text-muted-foreground">
            {t(`personal.state.${plugin.enabled ? view.state : "disabled"}`)}
          </span>
        </SettingsRow>
        {!view.account && !pairing && !unsupported && (
          <SettingsChoiceRow
            title={t("channels.platform")}
            value={region}
            onChange={setRegion}
            options={[
              { value: "feishu", label: t("channels.platformFeishu") },
              { value: "lark", label: "Lark" },
            ]}
          />
        )}
        <div className="flex flex-wrap items-center gap-2 p-3">
          {view.qr && plugin.enabled && (
            <QRCodeSVG
              value={view.qr}
              size={176}
              marginSize={4}
              title={t("personal.scan")}
            />
          )}
          {!view.account ? (
            <Button
              variant="outline"
              disabled={busy}
              onClick={() => action.mutate(pairing ? "logout" : "login")}
            >
              {t(pairing ? "common.cancel" : "personal.scan")}
            </Button>
          ) : (
            <>
              <Button
                variant="outline"
                disabled={busy}
                onClick={() =>
                  action.mutate(
                    view.state === "online" || connecting ? "pause" : "connect",
                  )
                }
              >
                {t(
                  view.state === "online" || connecting
                    ? "channels.pause"
                    : "channels.reconnect",
                )}
              </Button>
              <Button
                variant="ghost"
                disabled={action.isPending}
                onClick={() => action.mutate("logout")}
              >
                {t("personal.logout")}
              </Button>
            </>
          )}
          {action.error && <ErrorNotice error={action.error} />}
        </div>
      </SettingsGroup>
      {last && (
        <SettingsGroup title={t("personal.last")}>
          <SettingsRow
            title={
              <>
                <code>{last.command}</code> →{" "}
                {agents.find((agent) => agent.id === last.agentId)?.name ??
                  t("channels.targetAgent")}
              </>
            }
            description={[
              last.chatName,
              last.contextReady === false && last.runStatus === "queued"
                ? t("personal.preparing")
                : last.runStatus && t(`status.${last.runStatus}`),
              lastRuntime
                ? connectionName(lastRuntime, providers.data ?? [], t)
                : last.selection?.provider,
              last.selection &&
                (last.selection.model || t("profile.defaultModel")),
            ]
              .filter(Boolean)
              .join(" · ")}
          >
            <Button variant="outline" onClick={openLastReceipt}>
              {t("channels.openChat")}
            </Button>
          </SettingsRow>
          <SettingsRow title={t("personal.ack")}>
            <span role="status" className="text-control">
              {lastReaction && (
                <>
                  {lastReaction.icon} {lastReaction.label} ·{" "}
                </>
              )}
              {t(`personal.receipt.${last.reactionStatus || "unrecorded"}`)}
            </span>
          </SettingsRow>
          <SettingsRow title={t("personal.delivery")}>
            <span className="text-control">
              {t(
                last.runStatus === "failed" && last.status === "sent"
                  ? "personal.failureDelivered"
                  : `channels.reply.${last.status}`,
              )}
            </span>
          </SettingsRow>
        </SettingsGroup>
      )}
      <PersonalSettings
        key={plugin.id}
        pluginId={plugin.id}
        builtinLarkx={false}
        channelState={plugin.enabled ? view.state : "disabled"}
        initial={view.settings}
        archiveStats={view.archiveStats}
        path={path}
        agents={agents}
        refresh={() => query.refetch()}
      />
    </div>
  );
}

function PersonalSettings({
  pluginId,
  builtinLarkx,
  channelState,
  initial,
  archiveStats,
  last,
  lastReaction,
  lastRuntime,
  onOpenLast,
  onReconnect,
  onOpenAutomations,
  packagePanel,
  path,
  agents,
  refresh,
}: {
  pluginId: string;
  builtinLarkx: boolean;
  channelState: string;
  initial: PersonalChannelSettings;
  archiveStats?: PersonalChannelArchiveStats;
  last?: PersonalChannelReceipt;
  lastReaction?: ReturnType<typeof reactionOption> | "";
  lastRuntime?: ReturnType<typeof useProviders>["data"] extends (infer T)[] | undefined
    ? T
    : never;
  onOpenLast?: () => void;
  onReconnect?: () => void;
  onOpenAutomations?: (automationId?: string) => void;
  packagePanel?: ReactNode;
  path: string;
  agents: Agent[];
  refresh: () => Promise<unknown>;
}) {
  const { t } = useTranslation();
  const key = useId();
  const routesHeadingId = useId();
  const reducedMotion = usePrefersReducedMotion();
  const providers = useProviders();
  const pendingFocusRouteKey = useRef<string | null>(null);
  // A new desktop window can reattach to an older backend that owns active runs.
  const supportsChannelModel = typeof initial.prompt === "string";
  const supportsChatMode =
    typeof initial.chatMode === "string" && initial.chatMode !== "";
  const supportsReplyMode =
    typeof initial.replyMode === "string" && initial.replyMode !== "";
  const supportsArchive = builtinLarkx && initial.archive !== undefined;
  const [draft, setDraft] = useState<PersonalDraft>(() =>
    draftFromSettings(initial),
  );
  const [activeTab, setActiveTab] = useState<LarkxTab>("commands");
  const [advancedReplyOpen, setAdvancedReplyOpen] = useState(false);
  const [openRouteOverrides, setOpenRouteOverrides] = useState<
    Record<string, boolean>
  >({});
  const [touchedRouteEmojis, setTouchedRouteEmojis] = useState<
    Record<string, boolean>
  >({});
  const [touchedEmoji, setTouchedEmoji] = useState(false);
  const [touchedChats, setTouchedChats] = useState(false);
  const initialSig = settingsSignature(
    initial,
    supportsChannelModel,
    supportsChatMode,
    supportsReplyMode,
    supportsArchive,
  );
  const prevInitialSig = useRef(initialSig);
  const pendingOwnEchoes = useRef<string[]>([]);

  const autoSave = useAutoSave<PersonalChannelPayload, unknown>({
    initialSignature: initialSig,
    save: (payload) => api(path, payload, "PUT"),
    onSaved: (_result, sent, sentSig) => {
      if (sentSig !== prevInitialSig.current)
        pendingOwnEchoes.current.push(sentSig);
      queryClient.setQueryData<PersonalChannelView>(
        ["channel", pluginId],
        (current) =>
          current
            ? {
                ...current,
                settings: {
                  ...current.settings,
                  ...sent,
                  sendSignature: sent.sendSignature,
                },
              }
            : current,
      );
      void refresh();
    },
  });

  useEffect(() => {
    if (initialSig === prevInitialSig.current) return;
    prevInitialSig.current = initialSig;
    const echoIndex = pendingOwnEchoes.current.indexOf(initialSig);
    if (echoIndex !== -1) {
      pendingOwnEchoes.current.splice(0, echoIndex + 1);
      return;
    }
    pendingOwnEchoes.current = [];
    autoSave.syncSaved(initialSig);
    if (
      !autoSave.saving &&
      !autoSave.pending &&
      !autoSave.error &&
      validateDraft(draft).valid
    ) {
      setDraft(draftFromSettings(initial));
    }
  }, [
    initial,
    initialSig,
    draft,
    autoSave.saving,
    autoSave.pending,
    autoSave.error,
    autoSave.syncSaved,
  ]);

  function updateDraft(next: PersonalDraft, mode: AutoSaveMode) {
    setDraft(next);
    const check = validateDraft(next);
    if (!check.valid) {
      autoSave.cancelPending();
      return;
    }
    const payload = buildPayload(
      next,
      supportsChannelModel,
      supportsChatMode,
      supportsReplyMode,
      supportsArchive,
    );
    autoSave.schedule(payload, JSON.stringify(payload), mode);
  }

  const set = (change: Partial<PersonalChannelSettings>, mode: AutoSaveMode) =>
    updateDraft({ ...draft, settings: { ...draft.settings, ...change } }, mode);

  const routeChange = (
    routeKey: string,
    patch: Partial<RouteDraft>,
    mode: AutoSaveMode,
  ) =>
    updateDraft(
      {
        ...draft,
        routes: draft.routes.map((route) =>
          route.key === routeKey ? { ...route, ...patch } : route,
        ),
      },
      mode,
    );

  function focusRouteInput(routeKey: string) {
    const input = document.getElementById(
      key + routeKey,
    ) as HTMLInputElement | null;
    if (!input) return false;
    input.focus();
    input.select();
    return true;
  }

  function flushOnEnter(event: KeyboardEvent<HTMLInputElement>) {
    if (event.key === "Enter") {
      event.preventDefault();
      autoSave.flush();
    }
  }

  const { settings, routes, restricted, chats, contextLimit, customReaction } =
    draft;
  const signatureField = {
    id: key + "sign",
    value: settings.signature,
    onChange: (event: ChangeEvent<HTMLInputElement | HTMLTextAreaElement>) =>
      set({ signature: event.target.value }, "debounced"),
    onBlur: () => autoSave.flush(),
  };
  const sendSignatureField = {
    id: key + "send-sign",
    value: settings.sendSignature ?? "",
    onChange: (event: ChangeEvent<HTMLTextAreaElement>) =>
      set({ sendSignature: event.target.value }, "debounced"),
    onBlur: () => autoSave.flush(),
  };
  const validation = validateDraft(draft);

  useEffect(() => {
    if (validation.limitInvalid) setAdvancedReplyOpen(true);
  }, [validation.limitInvalid]);

  useEffect(() => {
    if (validation.routeLimitInvalid.size === 0) return;
    setOpenRouteOverrides((prev) => {
      let changed = false;
      const next = { ...prev };
      for (const routeKey of validation.routeLimitInvalid) {
        if (!next[routeKey]) {
          next[routeKey] = true;
          changed = true;
        }
      }
      return changed ? next : prev;
    });
  }, [validation.routeLimitInvalid]);

  const showEmojiError =
    validation.emojiInvalid && (!validation.emojiEmpty || touchedEmoji);
  const showChatsError =
    validation.chatsInvalid && (!validation.chatsEmpty || touchedChats);

  const available = agents.filter((agent) => !agent.archived);
  const canAddRoute = available.length > 0 && routes.length < maxPersonalRoutes;
  const routeCommandsByAgent = new Map<string, string[]>();
  for (const route of routes) {
    const commands = words(route.input);
    if (commands.length === 0) continue;
    const existing = routeCommandsByAgent.get(route.agentId);
    if (existing) existing.push(...commands);
    else routeCommandsByAgent.set(route.agentId, [...commands]);
  }

  const routesSection = (
    <section className="settings-section" aria-labelledby={routesHeadingId}>
      <div className="flex min-w-0 flex-col gap-1">
        <div className="settings-section-heading">
          <h3 id={routesHeadingId}>{t("personal.routes")}</h3>
          <SearchableSelect
            label={t("personal.add")}
            searchLabel={t("skills.agentFilter")}
            emptyLabel={t("personal.noAgents")}
            disabled={!canAddRoute}
            trigger={
              <Button
                type="button"
                variant="outline"
                size="sm"
                className="shrink-0"
                disabled={!canAddRoute}
              >
                <Plus data-icon="inline-start" />
                {t("personal.add")}
              </Button>
            }
            options={available.map((agent) => {
              const bound = routeCommandsByAgent.get(agent.id);
              return {
                id: agent.id,
                label: agent.name,
                icon: <AgentAvatar agent={agent} size="xs" />,
                description: bound?.length
                  ? t("personal.boundCommands", {
                      commands:
                        bound.length > 3
                          ? `${bound.slice(0, 3).join(" ")} …`
                          : bound.join(" "),
                    })
                  : agent.profile.model || t("profile.defaultModel"),
                keywords: bound,
              };
            })}
            onCloseAutoFocus={(event) => {
              const targetKey = pendingFocusRouteKey.current;
              if (!targetKey) return;
              pendingFocusRouteKey.current = null;
              event.preventDefault();
              if (!focusRouteInput(targetKey)) {
                requestAnimationFrame(() => focusRouteInput(targetKey));
              }
            }}
            onChange={(agentId) => {
              const agent = available.find((item) => item.id === agentId);
              if (!agent) return;
              const routeKey = newRouteDraftKey();
              const command = uniqueRouteCommand(agent.name, routes);
              pendingFocusRouteKey.current = routeKey;
              updateDraft(
                {
                  ...draft,
                  routes: [
                    ...routes,
                    {
                      key: routeKey,
                      agentId,
                      commands: [],
                      input: command,
                      enabled: true,
                      customReaction: false,
                      contextLimitText: "20",
                    },
                  ],
                },
                "immediate",
              );
            }}
          />
        </div>
        <p className="text-xs leading-relaxed text-muted-foreground">
          {t("personal.commandsHint")}
        </p>
      </div>
      {routes.length === 0 ? (
        <div className="settings-group panel-surface flex min-h-16 items-center py-4 text-xs text-muted-foreground">
          {available.length > 0
            ? t("personal.emptyRoutes")
            : t("personal.noAgents")}
        </div>
      ) : (
        <div className="flex min-w-0 flex-col gap-3">
          <AnimatePresence initial={false}>
            {routes.map((route) => {
              const agent = agents.find((item) => item.id === route.agentId);
              const name = agent?.name ?? t("channels.unavailableAgent");
              const primaryCommand = words(route.input)[0];
              const routeTarget = primaryCommand
                ? `${name} ${primaryCommand}`
                : name;
              const routeIssue = validation.routeIssues.get(route.key);
              const routeInvalid = !!routeIssue;
              const routeErrorMessage =
                routeIssue?.kind === "duplicate"
                  ? t("personal.duplicateCommands", {
                      commands: routeIssue.commands.join(" "),
                    })
                  : t("personal.invalidCommands");
              return (
                <motion.div
                  key={route.key}
                  initial={reducedMotion ? false : { opacity: 0, y: -4 }}
                  animate={{ opacity: 1, y: 0 }}
                  exit={reducedMotion ? undefined : { opacity: 0, y: -4 }}
                  transition={{ duration: reducedMotion ? 0 : 0.15 }}
                >
                  <FieldGroup
                    role="group"
                    aria-label={routeTarget}
                    className="settings-group panel-surface"
                  >
                    <SettingsRow
                      id={key + route.key}
                      title={
                        agent ? (
                          <span className="flex min-w-0 max-w-full items-center gap-2">
                            <AgentAvatar agent={agent} size="xs" />
                            <span className="truncate" title={name}>
                              {name}
                            </span>
                          </span>
                        ) : (
                          name
                        )
                      }
                      description={
                        agent?.archived
                          ? t("channels.unavailableAgent")
                          : undefined
                      }
                    >
                      <div className="flex min-w-0 flex-1 flex-col gap-1">
                        <div className="flex min-w-0 items-center gap-2">
                          <Input
                            id={key + route.key}
                            className="min-w-0 font-mono"
                            required
                            placeholder="/agent /ai"
                            value={route.input}
                            aria-invalid={routeInvalid || undefined}
                            aria-describedby={
                              routeInvalid
                                ? `${key}${route.key}-error`
                                : undefined
                            }
                            onChange={(event) =>
                              routeChange(
                                route.key,
                                { input: event.target.value },
                                "debounced",
                              )
                            }
                            onBlur={() => autoSave.flush()}
                            onKeyDown={flushOnEnter}
                          />
                          <Switch
                            aria-label={t("plugins.enabled", {
                              name: routeTarget,
                            })}
                            checked={route.enabled}
                            onCheckedChange={(enabled) =>
                              routeChange(route.key, { enabled }, "immediate")
                            }
                          />
                          <Button
                            type="button"
                            size="icon-sm"
                            variant="ghost"
                            aria-label={t("personal.remove", {
                              name: routeTarget,
                            })}
                            onClick={() =>
                              updateDraft(
                                {
                                  ...draft,
                                  routes: routes.filter(
                                    (item) => item.key !== route.key,
                                  ),
                                },
                                "immediate",
                              )
                            }
                          >
                            <Trash2 />
                          </Button>
                        </div>
                        {routeInvalid && (
                          <FieldError
                            id={`${key}${route.key}-error`}
                            className="text-xs"
                          >
                            {routeErrorMessage}
                          </FieldError>
                        )}
                      </div>
                    </SettingsRow>
                    {agent && supportsChannelModel && (
                      <RouteModel
                        agent={agent}
                        choice={route.selection}
                        change={(selection) =>
                          routeChange(route.key, { selection }, "immediate")
                        }
                      />
                    )}
                    {supportsReplyMode && (
                      <PersonalRouteOverrides
                        idPrefix={`${key}${route.key}`}
                        route={route}
                        globalSettings={settings}
                        builtinLarkx={builtinLarkx}
                        supportsChannelModel={supportsChannelModel}
                        supportsChatMode={supportsChatMode}
                        open={!!openRouteOverrides[route.key]}
                        onOpenChange={(open) =>
                          setOpenRouteOverrides((prev) => ({
                            ...prev,
                            [route.key]: open,
                          }))
                        }
                        emojiInvalid={
                          !!validation.routeEmojiIssues.get(route.key)?.invalid
                        }
                        emojiEmpty={
                          !!validation.routeEmojiIssues.get(route.key)?.empty
                        }
                        touchedEmoji={!!touchedRouteEmojis[route.key]}
                        onTouchEmoji={() =>
                          setTouchedRouteEmojis((prev) => ({
                            ...prev,
                            [route.key]: true,
                          }))
                        }
                        onResetTouchEmoji={() =>
                          setTouchedRouteEmojis((prev) =>
                            prev[route.key]
                              ? { ...prev, [route.key]: false }
                              : prev,
                          )
                        }
                        limitInvalid={validation.routeLimitInvalid.has(
                          route.key,
                        )}
                        onChange={(patch, mode) =>
                          routeChange(route.key, patch, mode)
                        }
                        onFlush={() => autoSave.flush()}
                        onKeyDown={flushOnEnter}
                      />
                    )}
                  </FieldGroup>
                </motion.div>
              );
            })}
          </AnimatePresence>
        </div>
      )}
    </section>
  );

  const reactionRows = (
    <>
      <SettingsRow
        id={key + "reaction"}
        title={t("personal.ack")}
        description={t("personal.ackHint")}
      >
        <SearchableSelect
          id={key + "reaction"}
          label={t("personal.ack")}
          placeholder={t("personal.receipt.off")}
          searchLabel={t("personal.searchReactions")}
          emptyLabel={t("personal.noReactions")}
          className="w-44 max-w-full"
          value={customReaction ? customReactionOption : settings.reaction}
          options={[
            { id: "", label: t("personal.receipt.off") },
            ...Array.from(reactionIcons.keys(), (id) => reactionOption(id, t)),
            {
              id: customReactionOption,
              label: t("personal.customReaction"),
            },
          ]}
          onChange={(choice) => {
            const custom = choice === customReactionOption;
            setTouchedEmoji(false);
            updateDraft(
              {
                ...draft,
                customReaction: custom,
                settings: { ...settings, reaction: custom ? "" : choice },
              },
              "immediate",
            );
          }}
        />
      </SettingsRow>
      {customReaction && (
        <SettingsRow
          title={t("personal.emoji")}
          description={t("personal.emojiHint")}
          id={key + "emoji"}
        >
          <div className="flex w-full flex-col gap-1">
            <Input
              id={key + "emoji"}
              required
              maxLength={64}
              pattern="[A-Za-z0-9_+\-]{1,64}"
              placeholder="FINGERHEART"
              value={settings.reaction}
              aria-invalid={showEmojiError || undefined}
              aria-describedby={
                showEmojiError
                  ? `${key}emoji-description ${key}emoji-error`
                  : `${key}emoji-description`
              }
              onChange={(event) =>
                set({ reaction: event.target.value }, "debounced")
              }
              onBlur={() => {
                setTouchedEmoji(true);
                autoSave.flush();
              }}
              onKeyDown={flushOnEnter}
            />
            {showEmojiError && (
              <FieldError id={key + "emoji-error"} className="text-xs">
                {t("personal.invalidEmoji")}
              </FieldError>
            )}
          </div>
        </SettingsRow>
      )}
    </>
  );

  const scopeRows = (
    <>
      <SettingsChoiceRow
        title={t("personal.chats")}
        value={restricted ? "some" : "all"}
        options={[
          { value: "all", label: t("personal.all") },
          { value: "some", label: t("personal.selected") },
        ]}
        onChange={(value) => {
          const nextRestricted = value === "some";
          setTouchedChats(false);
          updateDraft({ ...draft, restricted: nextRestricted }, "immediate");
        }}
      />
      {restricted && (
        <SettingsRow title={t("personal.chatIds")} id={key + "chats"}>
          <div className="flex w-full flex-col gap-1">
            <Input
              id={key + "chats"}
              required
              value={chats}
              aria-invalid={showChatsError || undefined}
              aria-describedby={
                showChatsError ? `${key}chats-error` : undefined
              }
              onChange={(event) =>
                updateDraft({ ...draft, chats: event.target.value }, "debounced")
              }
              onBlur={() => {
                setTouchedChats(true);
                autoSave.flush();
              }}
              onKeyDown={flushOnEnter}
            />
            {showChatsError && (
              <FieldError id={key + "chats-error"} className="text-xs">
                {t("personal.invalidChatIds")}
              </FieldError>
            )}
          </div>
        </SettingsRow>
      )}
    </>
  );

  const messagingSuffixGroup = builtinLarkx ? (
    <SettingsGroup title={t("personal.messagingAndSuffix")}>
      <SettingsRow
        title={t("personal.unifiedSuffix")}
        description={t("personal.unifiedSuffixHint")}
        id={signatureField.id}
      >
        <Textarea
          {...signatureField}
          aria-describedby={signatureField.id + "-description"}
          placeholder={t("personal.unifiedSuffixEmptyPlaceholder")}
          rows={2}
          maxLength={4000}
          className="w-full sm:w-72"
        />
      </SettingsRow>
      <SettingsChoiceRow
        title={t("personal.sendSuffix")}
        description={
          settings.sendSignature === undefined
            ? t("personal.sendSuffixFollowsDefault", {
                value: settings.signature.trim()
                  ? t("personal.advanced.hasSuffix")
                  : t("personal.advanced.noSuffix"),
              })
            : t("personal.sendSuffixCustomHint")
        }
        value={settings.sendSignature === undefined ? "inherit" : "custom"}
        options={[
          { value: "inherit", label: t("personal.sendSuffixInherit") },
          { value: "custom", label: t("personal.routeCustom") },
        ]}
        onChange={(value) =>
          set(
            { sendSignature: value === "custom" ? "" : undefined },
            "immediate",
          )
        }
      />
      {settings.sendSignature !== undefined && (
        <SettingsRow
          title={t("personal.sendSuffixCustomLabel")}
          id={sendSignatureField.id}
        >
          <Textarea
            {...sendSignatureField}
            placeholder={t("personal.sendSuffixEmptyPlaceholder")}
            rows={2}
            maxLength={4000}
            className="w-full sm:w-72"
          />
        </SettingsRow>
      )}
    </SettingsGroup>
  ) : null;

  const advancedReplyRows = (
    <>
      {!builtinLarkx && (
        <SettingsRow
          title={t("personal.signature")}
          id={signatureField.id}
        >
          <Input
            {...signatureField}
            placeholder="AI · {agent}"
            maxLength={120}
            onKeyDown={flushOnEnter}
          />
        </SettingsRow>
      )}
      {supportsChannelModel && (
        <SettingsRow
          title={t("personal.prompt")}
          description={t("personal.promptHint")}
          id={key + "prompt"}
        >
          <Textarea
            id={key + "prompt"}
            rows={3}
            maxLength={4000}
            className="w-full sm:w-72"
            placeholder={t("personal.promptExample")}
            value={settings.prompt ?? ""}
            onChange={(event) =>
              set({ prompt: event.target.value }, "debounced")
            }
            onBlur={() => autoSave.flush()}
          />
        </SettingsRow>
      )}
      <SettingsChoiceRow
        title={t("personal.context")}
        value={settings.contextLimit ? "recent" : "quoted"}
        options={[
          { value: "quoted", label: t("personal.quoted") },
          { value: "recent", label: t("personal.recent") },
        ]}
        onChange={(value) => {
          const limit = value === "recent" ? 20 : 0;
          const nextLimitText =
            limit && validation.limitInvalid ? "20" : contextLimit;
          updateDraft(
            {
              ...draft,
              contextLimit: nextLimitText,
              settings: { ...settings, contextLimit: limit },
            },
            "immediate",
          );
        }}
      />
      {!!settings.contextLimit && (
        <SettingsRow title={t("personal.limit")} id={key + "limit"}>
          <div className="flex flex-col gap-1">
            <Input
              id={key + "limit"}
              type="number"
              className="w-20"
              min={1}
              max={50}
              required
              value={contextLimit}
              aria-invalid={validation.limitInvalid || undefined}
              aria-describedby={
                validation.limitInvalid ? `${key}limit-error` : undefined
              }
              onChange={(event) =>
                updateDraft(
                  { ...draft, contextLimit: event.target.value },
                  "debounced",
                )
              }
              onBlur={() => autoSave.flush()}
              onKeyDown={flushOnEnter}
            />
            {validation.limitInvalid && (
              <FieldError id={key + "limit-error"} className="text-xs">
                {t("personal.invalidContextLimit")}
              </FieldError>
            )}
          </div>
        </SettingsRow>
      )}
    </>
  );

  const globalReplyMode = effectiveChannelReplyMode(settings);
  const replyModeRow = supportsReplyMode ? (
    <SettingsChoiceRow
      title={t("personal.replyMode")}
      description={t(`personal.replyModeHint.${globalReplyMode}`)}
      value={globalReplyMode}
      options={PERSONAL_REPLY_MODES.map((mode) => ({
        value: mode,
        label: t(`personal.replyMode.${mode}`),
      }))}
      onChange={(value) =>
        set(
          {
            replyMode: value as PersonalChannelReplyMode,
            threadReply: value === "thread",
          },
          "immediate",
        )
      }
    />
  ) : (
    <SettingsChoiceRow
      title={t("personal.where")}
      description={t("personal.threadHint")}
      value={settings.threadReply ? "thread" : "direct"}
      options={[
        { value: "thread", label: t("personal.thread") },
        { value: "direct", label: t("personal.direct") },
      ]}
      onChange={(value) =>
        set({ threadReply: value === "thread" }, "immediate")
      }
    />
  );

  // Built-in Larkx Option A tabbed layout: Slash commands (1st) | Message listening (2nd) | Package & capabilities (3rd)
  if (builtinLarkx) {
    const archiveState = settings.archive ?? defaultArchiveSettings();
    const advancedSummary = summarizeAdvancedReply(
      settings,
      true,
      supportsChannelModel,
      t,
    );
    const lastTone =
      last?.runStatus === "failed"
        ? "error"
        : last?.status === "sent" ||
            (last?.status === "local" && last?.runStatus === "completed")
          ? "positive"
          : "attention";

    return (
      <div className="flex min-w-0 flex-col gap-5">
        <div
          className="plugins-sub-tabs"
          role="tablist"
          aria-label={t("personal.tabs.aria")}
        >
          <button
            type="button"
            role="tab"
            className="plugins-sub-tab"
            aria-selected={activeTab === "commands"}
            onClick={() => setActiveTab("commands")}
          >
            <Terminal className="size-3.5" aria-hidden="true" />
            <span>{t("personal.tabs.commands")}</span>
            <span className="larkx-tab-count tabular-nums">{routes.length}</span>
          </button>
          {supportsArchive && (
            <button
              type="button"
              role="tab"
              className="plugins-sub-tab"
              aria-selected={activeTab === "messages"}
              onClick={() => setActiveTab("messages")}
            >
              <Inbox className="size-3.5" aria-hidden="true" />
              <span>{t("personal.tabs.messages")}</span>
              {archiveState.enabled ? (
                <span
                  className="plugins-status-dot"
                  data-tone="positive"
                  aria-hidden="true"
                />
              ) : (
                <span className="larkx-tab-count">
                  {t("personal.tabs.offBadge")}
                </span>
              )}
            </button>
          )}
          {packagePanel && (
            <button
              type="button"
              role="tab"
              className="plugins-sub-tab"
              aria-selected={activeTab === "package"}
              onClick={() => setActiveTab("package")}
            >
              <GitBranch className="size-3.5" aria-hidden="true" />
              <span>{t("personal.tabs.package")}</span>
            </button>
          )}
        </div>

        {activeTab === "commands" && (
          <div className="flex min-w-0 flex-col gap-5">
            {(!supportsChannelModel ||
              !supportsChatMode ||
              !supportsReplyMode) && (
              <p role="status" className="text-control text-muted-foreground">
                {t("personal.restartForModel")}
              </p>
            )}

            {last && (
              <section
                className="larkx-receipt-strip panel-surface"
                aria-label={t("personal.last")}
              >
                <div className="flex min-w-0 flex-1 flex-wrap items-center gap-x-2 gap-y-1 text-xs">
                  <span
                    className="plugins-status-dot"
                    data-tone={lastTone}
                    aria-hidden="true"
                  />
                  <span className="text-muted-foreground">
                    {t("personal.last")}
                  </span>
                  <code className="rounded border border-border/60 bg-background px-1.5 py-0.5 font-mono text-[11.5px] text-foreground">
                    {last.command}
                  </code>
                  <span className="font-medium text-foreground">
                    →{" "}
                    {agents.find((agent) => agent.id === last.agentId)?.name ??
                      t("channels.targetAgent")}
                  </span>
                  <span className="inline-flex flex-wrap items-center gap-x-1.5 gap-y-0.5 text-muted-foreground">
                    <span>
                      {[
                        last.chatName,
                        last.contextReady === false && last.runStatus === "queued"
                          ? t("personal.preparing")
                          : last.runStatus && t(`status.${last.runStatus}`),
                        lastRuntime
                          ? connectionName(lastRuntime, providers.data ?? [], t)
                          : last.selection?.provider,
                        last.selection &&
                          (last.selection.model || t("profile.defaultModel")),
                      ]
                        .filter(Boolean)
                        .join(" · ")}
                    </span>
                    {lastReaction && (
                      <span className="inline-flex items-center gap-1">
                        <span aria-hidden="true">·</span>
                        {lastReaction.icon}
                        <span>
                          {lastReaction.label} ·{" "}
                          {t(
                            `personal.receipt.${last.reactionStatus || "unrecorded"}`,
                          )}
                        </span>
                      </span>
                    )}
                    <span>
                      ·{" "}
                      {t(
                        last.runStatus === "failed" && last.status === "sent"
                          ? "personal.failureDelivered"
                          : `channels.reply.${last.status}`,
                      )}
                    </span>
                  </span>
                </div>
                {onOpenLast && (
                  <Button
                    type="button"
                    variant="outline"
                    size="xs"
                    className="shrink-0"
                    onClick={onOpenLast}
                  >
                    {t("channels.openChat")}
                    <ArrowUpRight data-icon="inline-end" />
                  </Button>
                )}
              </section>
            )}

            {routesSection}

            {messagingSuffixGroup}

            <SettingsGroup title={t("personal.replyAndScope")}>
              {supportsChatMode && (
                <SettingsChoiceRow
                  title={t("personal.chatMode")}
                  description={t(
                    settings.chatMode === "byChat"
                      ? "personal.chatModeHint.byChat"
                      : "personal.chatModeHint.single",
                  )}
                  value={settings.chatMode === "byChat" ? "byChat" : "single"}
                  options={personalChatModes.map((value) => ({
                    value,
                    label: t(`personal.chatMode.${value}`),
                  }))}
                  onChange={(value) => set({ chatMode: value }, "immediate")}
                />
              )}
              {replyModeRow}
              {reactionRows}
              {scopeRows}
            </SettingsGroup>

            <Collapsible
              open={advancedReplyOpen}
              onOpenChange={setAdvancedReplyOpen}
              className="panel-surface overflow-hidden rounded-xl border border-[var(--surface-border)]"
            >
              <CollapsibleTrigger asChild>
                <button type="button" className="feishu-advanced-trigger">
                  <div className="flex min-w-0 flex-col gap-0.5 text-left">
                    <span className="text-sm font-semibold text-foreground">
                      {t("personal.advanced.title")}
                    </span>
                    <span className="truncate text-xs text-muted-foreground">
                      {advancedSummary}
                    </span>
                  </div>
                  <ChevronDown
                    className={`size-4 shrink-0 text-muted-foreground transition-transform ${advancedReplyOpen ? "rotate-180" : ""}`}
                    aria-hidden="true"
                  />
                </button>
              </CollapsibleTrigger>
              <CollapsibleContent className="border-t border-[var(--surface-border)]">
                <div className="settings-group">{advancedReplyRows}</div>
              </CollapsibleContent>
            </Collapsible>
          </div>
        )}

        {activeTab === "messages" && supportsArchive && (
          <LarkxArchiveSection
            pluginId={pluginId}
            channelState={channelState}
            archive={archiveState}
            stats={archiveStats}
            watchedText={draft.archiveWatched}
            excludedText={draft.archiveExcluded}
            watchedInvalid={validation.archiveWatchedInvalid}
            excludedInvalid={validation.archiveExcludedInvalid}
            agents={agents}
            onChangeArchive={(patch, mode) =>
              set(
                {
                  archive: {
                    ...archiveState,
                    ...patch,
                  },
                },
                mode,
              )
            }
            onChangeWatched={(archiveWatched, mode = "debounced") =>
              updateDraft({ ...draft, archiveWatched }, mode)
            }
            onChangeExcluded={(archiveExcluded, mode = "debounced") =>
              updateDraft({ ...draft, archiveExcluded }, mode)
            }
            onFlush={() => autoSave.flush()}
            onKeyDown={flushOnEnter}
            onCleared={refresh}
            onReconnect={onReconnect}
            onOpenAutomations={onOpenAutomations}
          />
        )}

        {activeTab === "package" && packagePanel}

        {autoSave.saving && (
          <p role="status" className="text-xs text-muted-foreground">
            {t("common.saving")}
          </p>
        )}
        {!!autoSave.error && (
          <ErrorNotice error={autoSave.error} retry={autoSave.retry} />
        )}
      </div>
    );
  }

  // Non-builtin personal-stdio-v1 plugins retain the original single-page form.
  return (
    <div className="flex min-w-0 flex-col gap-6">
      {(!supportsChannelModel || !supportsChatMode || !supportsReplyMode) && (
        <p role="status" className="text-control text-muted-foreground">
          {t("personal.restartForModel")}
        </p>
      )}
      {routesSection}
      <SettingsGroup title={t("personal.receipts")}>
        {reactionRows}
      </SettingsGroup>
      <SettingsGroup title={t("personal.scope")}>{scopeRows}</SettingsGroup>
      <SettingsGroup title={t("personal.reply")}>
        {supportsChatMode && (
          <SettingsChoiceRow
            title={t("personal.chatMode")}
            description={t(
              settings.chatMode === "byChat"
                ? "personal.chatModeHint.byChat"
                : "personal.chatModeHint.single",
            )}
            value={settings.chatMode === "byChat" ? "byChat" : "single"}
            options={personalChatModes.map((value) => ({
              value,
              label: t(`personal.chatMode.${value}`),
            }))}
            onChange={(value) => set({ chatMode: value }, "immediate")}
          />
        )}
        {replyModeRow}
        {advancedReplyRows}
      </SettingsGroup>
      {autoSave.saving && (
        <p role="status" className="text-xs text-muted-foreground">
          {t("common.saving")}
        </p>
      )}
      {!!autoSave.error && (
        <ErrorNotice error={autoSave.error} retry={autoSave.retry} />
      )}
    </div>
  );
}
