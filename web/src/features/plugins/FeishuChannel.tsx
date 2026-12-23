import { type ReactNode, useEffect, useId, useMemo, useRef, useState } from "react";
import { useMutation } from "@tanstack/react-query";
import {
  AlertTriangle,
  ArrowUpRight,
  ChevronDown,
  Ellipsis,
  MessageSquare,
  Plus,
  RefreshCw,
  Send,
  Settings2,
  Shield,
  SlidersHorizontal,
  X,
} from "lucide-react";
import { AnimatePresence, motion } from "motion/react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { api, queryClient } from "@/api/client";
import type {
  Agent,
  ChannelView,
  FeishuAccessRequestInput,
  FeishuBotAdvanced,
  FeishuBotSettings,
  FeishuChatOverride,
  FeishuLeverTarget,
  Selection,
} from "@/api/types.gen";
import { ErrorNotice, Loading } from "@/components/common";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import {
  Empty,
  EmptyContent,
  EmptyDescription,
  EmptyHeader,
  EmptyMedia,
  EmptyTitle,
} from "@/components/ui/empty";
import { SearchableSelect } from "@/components/ui/searchable-select";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { AgentAvatar } from "@/features/agents/AgentAvatar";
import { ModelPicker } from "@/features/chat/ModelPicker";
import { useModels, useProviders } from "@/features/runtime/queries";
import { usePrefersReducedMotion } from "@/hooks/usePrefersReducedMotion";
import {
  feishuBotStatus,
  feishuPath,
  feishuQueryKey,
  useFeishuBotTargets,
  useFeishuChannel,
} from "./channelQuery";
import {
  FeishuContactPicker,
  FeishuUserAvatar,
} from "./FeishuContactPicker";
import {
  FeishuAddBotDialog,
  FeishuCredsDialog,
  FeishuGroupRuleDialog,
  FeishuScopesDialog,
} from "./FeishuDialogs";
import { FeishuLeverTargetPicker } from "./FeishuLeverTargetPicker";
import {
  baseSelectionForAgent,
  botDisplayName,
  buildRuleDiffChips,
  effectiveFeishuMissingScopes,
  effectiveGroupSessionMode,
  feishuBotDmAccessBlocked,
  feishuBotEffectiveReaction,
  feishuBotWaitingFirstDmBind,
  feishuScopeApplyUrl,
  formatSelectionLabel,
  primaryWorkspaceForAgent,
  shortId,
} from "./feishuBotHelpers";
import { FeishuReactionSetting } from "./feishuReactions";

type FeishuSection = "common" | "groups" | "access" | "advanced";

const HISTORY_LIMIT_OPTIONS = ["0", "10", "20", "50"] as const;
const IDLE_RESET_OPTIONS = ["0", "24", "72", "168"] as const;

function statusTone(
  status: ReturnType<typeof feishuBotStatus>,
  hasMissingScopes: boolean,
): "positive" | "attention" | "error" | "muted" {
  if (status === "paused" || status === "offline" || !status) return "muted";
  if (status === "error" || status === "credentials_missing") return "error";
  if (
    hasMissingScopes ||
    status === "connecting" ||
    status === "unpaired" ||
    status === "needs_access"
  ) {
    return "attention";
  }
  return "positive";
}

function updateChannelCache(next: ChannelView) {
  queryClient.setQueryData(feishuQueryKey, next);
  void queryClient.invalidateQueries({ queryKey: ["overview"] });
}

export function FeishuChannel({
  agents,
  onOpenChat,
  onOpenTopic,
}: {
  agents: Agent[];
  onOpenChat: (chatId: string, agentId: string, title: string) => void;
  onOpenTopic?: (
    chatId: string,
    sessionId: string,
    agentId: string,
    title: string,
    kind: "main" | "topic",
  ) => void;
}) {
  const { t } = useTranslation();
  const reducedMotion = usePrefersReducedMotion();
  const query = useFeishuChannel(true, true);
  const providers = useProviders();
  const channel = query.data;
  const bots = channel?.bots ?? [];
  const availableAgents = agents.filter((a) => !a.archived);

  const [selectedBotId, setSelectedBotId] = useState("");
  const [activeSection, setActiveSection] = useState<FeishuSection>("common");
  const [expandedRuleId, setExpandedRuleId] = useState<string | null>(null);
  const [addOpen, setAddOpen] = useState(false);
  const [credsOpen, setCredsOpen] = useState(false);
  const [scopesOpen, setScopesOpen] = useState(false);
  const [adminPickerOpen, setAdminPickerOpen] = useState(false);
  const [whitelistPickerOpen, setWhitelistPickerOpen] = useState(false);
  const [unbindOpen, setUnbindOpen] = useState(false);
  const [editingRule, setEditingRule] = useState<{
    open: boolean;
    rule: FeishuChatOverride | null;
  }>({ open: false, rule: null });

  const contentRef = useRef<HTMLDivElement>(null);
  const prevBotCount = useRef(bots.length);
  useEffect(() => {
    if (bots.length > prevBotCount.current) {
      setSelectedBotId(bots[bots.length - 1].id);
      setAddOpen(false);
    } else if (
      bots.length > 0 &&
      !bots.some((b) => b.id === selectedBotId)
    ) {
      setSelectedBotId(bots[0].id);
    }
    prevBotCount.current = bots.length;
  }, [bots, selectedBotId]);

  const bot =
    bots.find((b) => b.id === selectedBotId) ?? bots[0] ?? undefined;

  useEffect(() => {
    setExpandedRuleId(null);
  }, [bot?.id]);

  useEffect(() => {
    contentRef.current?.scrollTo({ top: 0 });
  }, [activeSection, bot?.id]);

  const targetsQuery = useFeishuBotTargets(
    bot?.id,
    bot?.settings.agentId,
    !!bot &&
      (activeSection === "groups" ||
        (bot.settings.chatOverrides ?? []).some(
          (r) => r.sessionMode === "pinned",
        )),
  );
  const targetsBySessionId = useMemo(() => {
    const map = new Map<string, FeishuLeverTarget>();
    for (const item of targetsQuery.data ?? []) {
      map.set(item.sessionId, item);
    }
    return map;
  }, [targetsQuery.data]);

  const saveSettings = useMutation({
    mutationFn: ({
      botId,
      settings,
    }: {
      botId: string;
      settings: FeishuBotSettings;
    }) =>
      api<ChannelView>(
        `${feishuPath}/bots/${botId}/settings`,
        settings,
        "PUT",
      ),
    onSuccess: (next) => updateChannelCache(next),
    onError: (error) => toast.error(error.message),
  });

  const setEnabled = useMutation({
    mutationFn: ({ botId, enabled }: { botId: string; enabled: boolean }) =>
      api<ChannelView>(
        `${feishuPath}/bots/${botId}/enabled`,
        { enabled },
        "PUT",
      ),
    onSuccess: (next, vars) => {
      updateChannelCache(next);
      const updated = next.bots?.find((b) => b.id === vars.botId);
      const name = updated
        ? botDisplayName(updated, t("channels.feishu"))
        : t("channels.feishu");
      toast.success(
        t(
          vars.enabled
            ? "channels.bot.enabledToast"
            : "channels.bot.pausedToast",
          { name },
        ),
      );
    },
    onError: (error) => toast.error(error.message),
  });

  const reconnect = useMutation({
    mutationFn: (botId: string) =>
      api<ChannelView>(`${feishuPath}/bots/${botId}/reconnect`, {}, "POST"),
    onSuccess: updateChannelCache,
    onError: (error) => toast.error(error.message),
  });

  const testBot = useMutation({
    mutationFn: (botId: string) =>
      api(`${feishuPath}/bots/${botId}/test`, {}, "POST"),
    onSuccess: () => toast.success(t("channels.testSent")),
    onError: (error) => toast.error(error.message),
  });

  const resolveAccessRequest = useMutation({
    mutationFn: ({
      botId,
      input,
    }: {
      botId: string;
      input: FeishuAccessRequestInput;
    }) =>
      api<ChannelView>(
        `${feishuPath}/bots/${botId}/access-requests`,
        input,
        "POST",
      ),
    onSuccess: (next, vars) => {
      updateChannelCache(next);
      if (vars.input.action === "grant_admin") {
        toast.success(t("channels.bot.requestGrantedAdminToast"));
      } else if (vars.input.action === "allow_dm") {
        toast.success(t("channels.bot.requestAllowedDmToast"));
      }
    },
    onError: (error) => toast.error(error.message),
  });

  const unbindDm = useMutation({
    mutationFn: (botId: string) =>
      api<ChannelView>(`${feishuPath}/bots/${botId}/binding`, {}, "DELETE"),
    onSuccess: (next) => {
      updateChannelCache(next);
      toast.success(t("channels.bot.unpairedDmToast"));
    },
    onError: (error) => toast.error(error.message),
  });

  const deleteBot = useMutation({
    mutationFn: (botId: string) =>
      api<ChannelView>(`${feishuPath}/bots/${botId}`, {}, "DELETE"),
    onSuccess: (next) => {
      const removedName = bot
        ? botDisplayName(bot, t("channels.feishu"))
        : t("channels.feishu");
      updateChannelCache(next);
      setUnbindOpen(false);
      toast.success(t("channels.bot.unboundToast", { name: removedName }));
    },
    onError: (error) => toast.error(error.message),
  });

  const [promptDraft, setPromptDraft] = useState(
    bot?.settings.defaultPrompt ?? "",
  );
  const promptTimer = useRef<ReturnType<typeof setTimeout> | null>(null);
  const promptBotId = useRef(bot?.id);

  useEffect(() => {
    if (bot?.id !== promptBotId.current) {
      promptBotId.current = bot?.id;
      setPromptDraft(bot?.settings.defaultPrompt ?? "");
      if (promptTimer.current) {
        clearTimeout(promptTimer.current);
        promptTimer.current = null;
      }
    }
  }, [bot?.id, bot?.settings.defaultPrompt]);

  useEffect(() => {
    return () => {
      if (promptTimer.current) clearTimeout(promptTimer.current);
    };
  }, []);

  if (!channel) {
    return query.error ? (
      <ErrorNotice error={query.error} retry={() => void query.refetch()} />
    ) : (
      <Loading />
    );
  }

  const pluginDisabled = !channel.enabled;

  const patchSettings = (patch: Partial<FeishuBotSettings>) => {
    if (!bot || pluginDisabled) return;
    const next: FeishuBotSettings = {
      ...bot.settings,
      ...patch,
      advanced: {
        ...bot.settings.advanced,
        ...(patch.advanced ?? {}),
      },
    };
    saveSettings.mutate({ botId: bot.id, settings: next });
  };

  const patchAdvanced = (patch: Partial<FeishuBotAdvanced>) => {
    if (!bot || pluginDisabled) return;
    patchSettings({
      advanced: { ...bot.settings.advanced, ...patch },
    });
  };

  const updateRule = (
    ruleId: string,
    updater: (rule: FeishuChatOverride) => FeishuChatOverride,
  ) => {
    if (!bot || pluginDisabled) return;
    const nextRules = (bot.settings.chatOverrides ?? []).map((item) =>
      item.id === ruleId ? updater(item) : item,
    );
    patchSettings({ chatOverrides: nextRules });
  };

  const deleteRule = (ruleId: string) => {
    if (!bot || pluginDisabled) return;
    const nextRules = (bot.settings.chatOverrides ?? []).filter(
      (r) => r.id !== ruleId,
    );
    patchSettings({ chatOverrides: nextRules });
    if (expandedRuleId === ruleId) setExpandedRuleId(null);
    toast.success(t("channels.bot.ruleDeletedToast"));
  };

  const flushPrompt = (value: string) => {
    if (promptTimer.current) {
      clearTimeout(promptTimer.current);
      promptTimer.current = null;
    }
    if (!bot || pluginDisabled) return;
    const trimmed = value.trim();
    if (trimmed === (bot.settings.defaultPrompt ?? "").trim()) return;
    patchSettings({ defaultPrompt: trimmed });
  };

  const schedulePromptSave = (value: string) => {
    setPromptDraft(value);
    if (promptTimer.current) clearTimeout(promptTimer.current);
    promptTimer.current = setTimeout(() => flushPrompt(value), 650);
  };

  const agent = agents.find((a) => a.id === bot?.settings.agentId);
  const botStatus = bot ? feishuBotStatus(bot, channel.enabled) : undefined;
  const missingScopes = bot ? effectiveFeishuMissingScopes(bot) : [];
  const rules = bot?.settings.chatOverrides ?? [];
  const activeGroupRulesCount = rules.filter((r) => r.enabled).length;
  const waitingFirstDmBind = bot ? feishuBotWaitingFirstDmBind(bot) : false;
  const dmAccessBlocked = bot ? feishuBotDmAccessBlocked(bot) : false;
  const pendingRequests = bot?.pendingRequests ?? [];
  const effectiveReaction = bot
    ? feishuBotEffectiveReaction(bot.settings)
    : { reaction: "", reactionDone: "" };
  const tone = statusTone(botStatus, missingScopes.length > 0);
  const groupSessionMode = bot
    ? effectiveGroupSessionMode(bot.settings)
    : "per_group";
  const groupIdleHours = bot?.settings.groupIdleResetHours ?? 0;
  const groupReplyTarget = bot?.settings.groupReplyTarget || "quote";
  const busy =
    pluginDisabled ||
    setEnabled.isPending ||
    reconnect.isPending ||
    resolveAccessRequest.isPending ||
    unbindDm.isPending ||
    deleteBot.isPending;

  const effectSummary =
    groupSessionMode === "per_group"
      ? groupIdleHours > 0
        ? t("channels.bot.effectPerGroupIdle", {
            reply: t(`channels.bot.groupReplyTarget.${groupReplyTarget}`),
            days: Math.max(1, Math.round(groupIdleHours / 24)),
          })
        : t("channels.bot.effectPerGroupOff", {
            reply: t(`channels.bot.groupReplyTarget.${groupReplyTarget}`),
          })
      : t("channels.bot.effectPerThread", {
          reply: t(`channels.bot.groupReplyTarget.${groupReplyTarget}`),
        });

  const navItems: {
    id: FeishuSection;
    label: string;
    icon: typeof SlidersHorizontal;
    badge?: number;
    badgeTone?: "default" | "attention";
  }[] = [
    {
      id: "common",
      label: t("channels.bot.nav.common"),
      icon: SlidersHorizontal,
    },
    {
      id: "groups",
      label: t("channels.bot.nav.groups"),
      icon: MessageSquare,
      badge: rules.length > 0 ? rules.length : undefined,
      badgeTone: "default",
    },
    {
      id: "access",
      label: t("channels.bot.nav.access"),
      icon: Shield,
      badge: pendingRequests.length > 0 ? pendingRequests.length : undefined,
      badgeTone: "attention",
    },
    {
      id: "advanced",
      label: t("channels.bot.nav.advanced"),
      icon: Settings2,
    },
  ];

  const openPinnedRule = (rule: FeishuChatOverride) => {
    if (!bot?.settings.agentId || !rule.targetSessionId) return;
    const live = targetsBySessionId.get(rule.targetSessionId);
    const chatId = live?.chatId || rule.targetChatId;
    if (!chatId) return;
    const title = live?.title || rule.targetTitle || rule.chatName || chatId;
    const kind: "main" | "topic" = live?.kind === "main" ? "main" : "topic";
    if (onOpenTopic) {
      onOpenTopic(chatId, rule.targetSessionId, bot.settings.agentId, title, kind);
    } else {
      onOpenChat(chatId, bot.settings.agentId, title);
    }
  };

  const selectedBotIndex = bots.findIndex((item) => item.id === bot?.id);
  const feishuLiveName = bot?.botName?.trim() || "";
  const customDisplayName = bot?.settings.displayName?.trim() || "";
  const nameDiverged = Boolean(
    feishuLiveName && customDisplayName && customDisplayName !== feishuLiveName,
  );

  return (
    <section
      className="feishu-workspace"
      aria-label={t("channels.settings")}
    >
      {query.error && (
        <ErrorNotice error={query.error} retry={() => void query.refetch()} />
      )}

      {/* B2-1 Attached Bot Tab Strip (Bot Name lives here once — never repeated below) */}
      {bots.length > 0 && (
        <div className="feishu-switcher-row">
          <div
            className="feishu-bot-strip"
            role="tablist"
            aria-label={t("channels.feishu")}
          >
            {bots.map((item) => {
              const itemStatus = feishuBotStatus(item, channel.enabled);
              const itemTone = statusTone(
                itemStatus,
                effectiveFeishuMissingScopes(item).length > 0,
              );
              const selected = item.id === bot?.id;
              return (
                <button
                  key={item.id}
                  type="button"
                  role="tab"
                  aria-selected={selected}
                  data-active={selected}
                  className="feishu-bot-tab"
                  onClick={() => setSelectedBotId(item.id)}
                >
                  <span
                    className="feishu-status-dot"
                    data-tone={itemTone}
                    aria-hidden="true"
                  />
                  <span className="truncate">
                    {botDisplayName(item, t("channels.feishu"))}
                  </span>
                  {(item.pendingRequests?.length ?? 0) > 0 && (
                    <span
                      className="feishu-pill-badge"
                      data-tone="attention"
                    >
                      {item.pendingRequests?.length}
                    </span>
                  )}
                </button>
              );
            })}
          </div>

          <Button
            type="button"
            size="sm"
            disabled={pluginDisabled}
            onClick={() => setAddOpen(true)}
            className="feishu-bind-btn shrink-0"
          >
            <Plus data-icon="inline-start" />
            {t("channels.bot.bind")}
          </Button>
        </div>
      )}

      {/* Empty State when no bots configured yet */}
      {!bot ? (
        <div className="panel-surface rounded-xl border border-[var(--surface-border)] py-8">
          <Empty>
            <EmptyHeader>
              <EmptyMedia variant="icon">
                <Send />
              </EmptyMedia>
              <EmptyTitle>{t("channels.bot.emptyTitle")}</EmptyTitle>
              <EmptyDescription>{t("channels.bot.emptyDesc")}</EmptyDescription>
            </EmptyHeader>
            <EmptyContent>
              <Button
                type="button"
                disabled={pluginDisabled}
                onClick={() => setAddOpen(true)}
              >
                <Plus data-icon="inline-start" />
                {t("channels.bot.bindFirst")}
              </Button>
            </EmptyContent>
          </Empty>
        </div>
      ) : (
        <>
          {/* B2-1 Attached Workspace Sheet + B2-2 Fixed Left Icon-Pill Rail + Internal Scroll Pane */}
          <div
            key={bot.id}
            className="feishu-bot-sheet"
            data-first-active={selectedBotIndex === 0 || undefined}
          >
            {/* Compact Toolbar: Status + Target Agent + Platform/AppID + Actions (No duplicated Bot Name) */}
            <div className="feishu-sheet-header">
              <div className="flex min-w-0 flex-wrap items-center gap-x-2.5 gap-y-1.5 text-xs text-muted-foreground">
                {botStatus && (
                  <span className="feishu-status-pill" data-tone={tone}>
                    <span
                      className="feishu-status-dot"
                      data-tone={tone}
                      aria-hidden="true"
                    />
                    {missingScopes.length > 0 && botStatus === "online"
                      ? t("channels.bot.missingScopesBadge")
                      : t(`channels.status.${botStatus}`)}
                  </span>
                )}

                {agent ? (
                  <span className="feishu-toolbar-agent">
                    <AgentAvatar agent={agent} size="xs" />
                    <span className="truncate font-medium text-foreground">
                      {agent.name}
                    </span>
                  </span>
                ) : (
                  <span className="text-xs text-muted-foreground">
                    {t("channels.bot.agentUnbound")}
                  </span>
                )}

                <span aria-hidden="true">·</span>
                <span>
                  {bot.brand === "lark"
                    ? "Lark"
                    : t("channels.platformFeishu")}
                </span>
                <span aria-hidden="true">·</span>
                <span className="font-mono">{shortId(bot.appId)}</span>
                <span aria-hidden="true">·</span>
                <span>
                  {bot.settings.groupEnabled
                    ? bot.settings.groupAccess === "any"
                      ? t("channels.bot.groupAccess.any")
                      : t("channels.bot.groupRulesCount", {
                          count: activeGroupRulesCount,
                        })
                    : t("channels.bot.dmOnly")}
                </span>

                {nameDiverged && (
                  <button
                    type="button"
                    className="feishu-sync-name-btn"
                    disabled={busy}
                    onClick={() => {
                      patchSettings({ displayName: "" });
                      toast.success(
                        t("channels.bot.syncedFeishuNameToast", {
                          name: feishuLiveName,
                        }),
                      );
                    }}
                  >
                    <RefreshCw className="size-3 shrink-0" aria-hidden="true" />
                    <span className="truncate">
                      {t("channels.bot.syncFeishuNameInline", {
                        name: feishuLiveName,
                      })}
                    </span>
                  </button>
                )}
              </div>

              <div className="flex shrink-0 flex-wrap items-center gap-2">
                {bot.chatId && bot.settings.agentId && (
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    onClick={() => {
                      const title = `${bot.brand === "lark" ? "Lark" : "Feishu"} · ${botDisplayName(bot, t("channels.feishu"))}`;
                      if (bot.dmSessionId && onOpenTopic) {
                        onOpenTopic(
                          bot.chatId!,
                          bot.dmSessionId,
                          bot.settings.agentId!,
                          title,
                          "topic",
                        );
                      } else {
                        onOpenChat(bot.chatId!, bot.settings.agentId!, title);
                      }
                    }}
                  >
                    {t("channels.openChat")}
                    <ArrowUpRight data-icon="inline-end" />
                  </Button>
                )}

                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  disabled={busy || testBot.isPending}
                  onClick={() => {
                    if (!bot.enabled) {
                      toast.info(t("channels.bot.testPaused"));
                      return;
                    }
                    testBot.mutate(bot.id);
                  }}
                >
                  {t("channels.bot.testBtn")}
                </Button>

                <Switch
                  aria-label={t("channels.bot.enableAria")}
                  checked={bot.enabled}
                  disabled={busy}
                  onCheckedChange={(checked) =>
                    setEnabled.mutate({ botId: bot.id, enabled: checked })
                  }
                />

                <DropdownMenu>
                  <DropdownMenuTrigger asChild>
                    <Button
                      type="button"
                      variant="ghost"
                      size="icon-sm"
                      aria-label={t("channels.actions")}
                      disabled={pluginDisabled}
                    >
                      <Ellipsis />
                    </Button>
                  </DropdownMenuTrigger>
                  <DropdownMenuContent align="end">
                    <DropdownMenuItem onSelect={() => setCredsOpen(true)}>
                      {t("channels.bot.editCreds")}
                    </DropdownMenuItem>
                    <DropdownMenuItem onSelect={() => setScopesOpen(true)}>
                      {t("channels.bot.viewScopes")}
                    </DropdownMenuItem>
                    {bot.paired && (
                      <DropdownMenuItem
                        onSelect={() => unbindDm.mutate(bot.id)}
                      >
                        {t("channels.bot.unpairDm")}
                      </DropdownMenuItem>
                    )}
                    <DropdownMenuItem onSelect={() => reconnect.mutate(bot.id)}>
                      {t("channels.reconnect")}
                    </DropdownMenuItem>
                    <DropdownMenuSeparator />
                    <DropdownMenuItem
                      variant="destructive"
                      onSelect={() => setUnbindOpen(true)}
                    >
                      {t("channels.bot.unbindBot")}
                    </DropdownMenuItem>
                  </DropdownMenuContent>
                </DropdownMenu>
              </div>
            </div>

            {/* Slim Integrated Status Strips (Flush, Zero Nested Boxes) */}
            {bot.enabled &&
              (waitingFirstDmBind ||
                dmAccessBlocked ||
                missingScopes.length > 0) && (
                <div className="feishu-sheet-alerts">
                  {waitingFirstDmBind && (
                    <div
                      className="feishu-alert-strip"
                      data-tone="info"
                      role="status"
                    >
                      <div className="flex min-w-0 items-center gap-2">
                        <MessageSquare
                          className="size-3.5 shrink-0 text-muted-foreground"
                          aria-hidden="true"
                        />
                        <span className="text-xs leading-relaxed text-foreground">
                          {t("channels.bot.directBindHint")}
                        </span>
                      </div>
                      <div className="flex shrink-0 flex-wrap items-center gap-1.5">
                        <Button
                          type="button"
                          variant="outline"
                          size="xs"
                          disabled={busy}
                          onClick={() => {
                            setActiveSection("access");
                            setAdminPickerOpen(true);
                          }}
                        >
                          {t("channels.bot.authorizeAdminAction")}
                        </Button>
                        <Button
                          type="button"
                          variant="ghost"
                          size="xs"
                          disabled={busy}
                          onClick={() => patchSettings({ dmAccess: "all" })}
                        >
                          {t("channels.bot.allowAllDmAction")}
                        </Button>
                      </div>
                    </div>
                  )}

                  {dmAccessBlocked && (
                    <div
                      className="feishu-alert-strip"
                      data-tone="attention"
                      role="status"
                    >
                      <div className="flex min-w-0 items-center gap-2">
                        <AlertTriangle
                          className="size-3.5 shrink-0 text-[var(--status-attention)]"
                          aria-hidden="true"
                        />
                        <span className="text-xs leading-relaxed">
                          {t("channels.bot.dmWhitelistEmptyWarning")}
                        </span>
                      </div>
                      <div className="flex shrink-0 flex-wrap items-center gap-1.5">
                        <Button
                          type="button"
                          variant="outline"
                          size="xs"
                          disabled={busy}
                          onClick={() => {
                            setActiveSection("access");
                            setWhitelistPickerOpen(true);
                          }}
                        >
                          {t("channels.bot.authorizeContactAction")}
                        </Button>
                        <Button
                          type="button"
                          variant="ghost"
                          size="xs"
                          disabled={busy}
                          onClick={() => patchSettings({ dmAccess: "all" })}
                        >
                          {t("channels.bot.allowAllDmAction")}
                        </Button>
                      </div>
                    </div>
                  )}

                  {missingScopes.length > 0 && (
                    <div
                      className="feishu-alert-strip"
                      data-tone="attention"
                      role="status"
                    >
                      <div className="flex min-w-0 items-center gap-2">
                        <AlertTriangle
                          className="size-3.5 shrink-0 text-[var(--status-attention)]"
                          aria-hidden="true"
                        />
                        <span className="text-xs leading-relaxed">
                          {t("channels.bot.scopeWarning", {
                            scopes: missingScopes.join(", "),
                          })}
                        </span>
                      </div>
                      <div className="flex shrink-0 flex-wrap items-center gap-1.5">
                        {bot.appId.trim() && (
                          <Button asChild variant="outline" size="xs">
                            <a
                              href={feishuScopeApplyUrl(
                                bot.brand,
                                bot.appId,
                                missingScopes,
                              )}
                              target="_blank"
                              rel="noreferrer"
                            >
                              {t("channels.bot.applyScopes")}
                              <ArrowUpRight data-icon="inline-end" />
                            </a>
                          </Button>
                        )}
                        <Button
                          type="button"
                          variant="ghost"
                          size="xs"
                          onClick={() => setScopesOpen(true)}
                        >
                          {t("channels.bot.checkScopes")}
                        </Button>
                      </div>
                    </div>
                  )}
                </div>
              )}

            {/* B2-2 Inner Split: Fixed Left Icon-Pill Rail + Internal Scroll Right Pane */}
            <div className="feishu-sheet-body">
              <aside
                className="feishu-pill-rail"
                aria-label={t("channels.settings")}
              >
                <div className="feishu-pill-nav" role="tablist">
                  {navItems.map((item) => {
                    const Icon = item.icon;
                    const active = activeSection === item.id;
                    return (
                      <button
                        key={item.id}
                        type="button"
                        role="tab"
                        aria-selected={active}
                        data-active={active || undefined}
                        className="feishu-pill-link"
                        onClick={() => setActiveSection(item.id)}
                      >
                        <Icon className="size-4 shrink-0" aria-hidden="true" />
                        <span className="truncate">{item.label}</span>
                        {item.badge !== undefined && (
                          <span
                            className="feishu-pill-badge ml-auto"
                            data-tone={item.badgeTone}
                          >
                            {item.badge}
                          </span>
                        )}
                      </button>
                    );
                  })}
                </div>

                <div className="feishu-pill-rail-footer">
                  <button
                    type="button"
                    className="feishu-rail-scope-btn"
                    onClick={() => setScopesOpen(true)}
                  >
                    <span className="truncate font-mono text-[11px] text-muted-foreground">
                      {shortId(bot.appId)}
                    </span>
                    <span
                      className="shrink-0 text-[11px] font-medium"
                      data-tone={
                        missingScopes.length > 0 ? "attention" : "positive"
                      }
                    >
                      {missingScopes.length > 0
                        ? t("channels.bot.scopeMissingCount", {
                            count: missingScopes.length,
                          })
                        : t("channels.bot.scopeHealthy")}
                    </span>
                  </button>
                </div>
              </aside>

              <div
                ref={contentRef}
                className="feishu-sheet-content"
                role="tabpanel"
              >
                <div className="feishu-sheet-inner">
                  {/* ========================================================= */}
                  {/* TAB 1: 常用配置                                           */}
                  {/* ========================================================= */}
                  {activeSection === "common" && (
                    <>
                      {pendingRequests.length > 0 && (
                        <div className="feishu-scope-alert" role="status">
                          <span className="text-xs leading-relaxed">
                            {t("channels.bot.pendingBannerSummary", {
                              count: pendingRequests.length,
                            })}
                          </span>
                          <Button
                            type="button"
                            variant="outline"
                            size="xs"
                            onClick={() => setActiveSection("access")}
                          >
                            {t("channels.bot.pendingBannerAction")}
                          </Button>
                        </div>
                      )}

                      {/* 1. 绑定与身份 (2-Column Agent + Unified Model Picker) */}
                      <FeishuSection title={t("channels.bot.sectionBinding")}>
                        <div className="feishu-identity-grid">
                          <div className="feishu-identity-cell">
                            <span className="feishu-cfg-label">
                              {t("channels.bot.agentLabel")}
                            </span>
                            <SearchableSelect
                              label={t("channels.chooseAgent")}
                              placeholder={t("channels.chooseAgent")}
                              searchLabel={t("skills.agentFilter")}
                              emptyLabel={t("personal.noAgents")}
                              className="w-full"
                              value={bot.settings.agentId ?? ""}
                              currentLabel={
                                agent?.archived
                                  ? `${agent.name} (${t("channels.unavailableAgent")})`
                                  : undefined
                              }
                              disabled={busy}
                              options={availableAgents.map((item) => ({
                                id: item.id,
                                label: item.name,
                                icon: <AgentAvatar agent={item} size="xs" />,
                                description:
                                  item.profile.model ||
                                  t("profile.defaultModel"),
                              }))}
                              onChange={(agentId) =>
                                patchSettings({ agentId })
                              }
                            />
                            <span className="truncate font-mono text-[11.5px] text-muted-foreground">
                              {agent
                                ? primaryWorkspaceForAgent(agent) || "~"
                                : t("channels.bot.agentUnbound")}
                            </span>
                          </div>

                          <div className="feishu-identity-cell">
                            <BotModelCell
                              agent={agent}
                              selection={bot.settings.selection}
                              disabled={busy || !agent}
                              onChange={(selection) =>
                                patchSettings({ selection })
                              }
                            />
                          </div>
                        </div>

                        <div className="feishu-cfg-block">
                          <div className="flex flex-wrap items-baseline justify-between gap-2">
                            <label
                              htmlFor={`feishu-default-prompt-${bot.id}`}
                              className="feishu-cfg-label"
                            >
                              {t("channels.bot.defaultPrompt")}
                            </label>
                            <span className="feishu-cfg-desc">
                              {t("channels.bot.defaultPromptDesc", {
                                agent:
                                  agent?.name || t("channels.chooseAgent"),
                              })}
                            </span>
                          </div>
                          <Textarea
                            id={`feishu-default-prompt-${bot.id}`}
                            rows={2}
                            maxLength={4000}
                            disabled={busy}
                            className="bg-background text-xs leading-relaxed"
                            placeholder={t(
                              "channels.bot.defaultPromptPlaceholder",
                            )}
                            value={promptDraft}
                            onChange={(e) => schedulePromptSave(e.target.value)}
                            onBlur={(e) => flushPrompt(e.target.value)}
                          />
                        </div>
                      </FeishuSection>

                      {/* 2. 会话与上下文 (Visual 2-Card Mode Selector + Single-Line Recessed Segments) */}
                      <FeishuSection
                        title={t("channels.bot.sectionConversation")}
                      >
                        <FeishuChoiceRow
                          title={t("channels.bot.dmMode")}
                          description={t(
                            `channels.bot.dmMode.${bot.settings.dmMode || "continuous"}Desc`,
                          )}
                          value={bot.settings.dmMode || "continuous"}
                          disabled={busy}
                          options={[
                            {
                              value: "continuous",
                              label: t("channels.bot.dmMode.continuous"),
                            },
                            {
                              value: "topic",
                              label: t("channels.bot.dmMode.topic"),
                            },
                          ]}
                          onChange={(dmMode) => patchSettings({ dmMode })}
                        />

                        <FeishuRow
                          title={t("channels.bot.groupEnabled")}
                          description={t(
                            bot.settings.groupEnabled
                              ? "channels.bot.groupEnabledOn"
                              : "channels.bot.groupEnabledOff",
                          )}
                        >
                          <Switch
                            checked={bot.settings.groupEnabled}
                            disabled={busy}
                            aria-label={t("channels.bot.groupEnabled")}
                            onCheckedChange={(groupEnabled) =>
                              patchSettings({ groupEnabled })
                            }
                          />
                        </FeishuRow>

                        <AnimatePresence initial={false}>
                          {bot.settings.groupEnabled && (
                            <motion.div
                              key="feishu-common-group-defaults"
                              initial={
                                reducedMotion
                                  ? false
                                  : { height: 0, opacity: 0 }
                              }
                              animate={{ height: "auto", opacity: 1 }}
                              exit={
                                reducedMotion
                                  ? undefined
                                  : { height: 0, opacity: 0 }
                              }
                              transition={{
                                duration: reducedMotion ? 0 : 0.16,
                              }}
                              className="feishu-group-motion overflow-hidden"
                            >
                              {/* Visual 2-Card Group Session Mode Selector */}
                              <div className="feishu-cfg-block">
                                <div className="flex flex-wrap items-baseline justify-between gap-2">
                                  <span className="feishu-cfg-label">
                                    {t("channels.bot.groupSessionMode")}
                                  </span>
                                </div>
                                <div
                                  className="feishu-mode-cards"
                                  role="radiogroup"
                                  aria-label={t(
                                    "channels.bot.groupSessionMode",
                                  )}
                                >
                                  {(["per_group", "per_thread"] as const).map(
                                    (mode) => {
                                      const active = groupSessionMode === mode;
                                      return (
                                        <button
                                          key={mode}
                                          type="button"
                                          role="radio"
                                          aria-checked={active}
                                          disabled={busy}
                                          data-active={active || undefined}
                                          className="feishu-mode-card"
                                          onClick={() =>
                                            patchSettings({
                                              groupSessionMode: mode,
                                            })
                                          }
                                        >
                                          <div className="feishu-mode-card-top">
                                            <span className="feishu-mode-card-title">
                                              {t(
                                                `channels.bot.groupSessionMode.${mode}`,
                                              )}
                                            </span>
                                            <span
                                              className="feishu-mode-radio"
                                              aria-hidden="true"
                                            />
                                          </div>
                                          <span className="feishu-mode-card-desc">
                                            {t(
                                              `channels.bot.groupSessionMode.${mode}Desc`,
                                            )}
                                          </span>
                                          <span className="feishu-mode-diagram">
                                            <span>
                                              {t(
                                                `channels.bot.groupSessionMode.${mode}DiagramFrom`,
                                              )}
                                            </span>
                                            <em aria-hidden="true">→</em>
                                            <span>
                                              {t(
                                                `channels.bot.groupSessionMode.${mode}DiagramTo`,
                                              )}
                                            </span>
                                          </span>
                                        </button>
                                      );
                                    },
                                  )}
                                </div>
                              </div>

                              {groupSessionMode === "per_group" && (
                                <FeishuChoiceRow
                                  title={t("channels.bot.idleReset")}
                                  description={t("channels.bot.idleResetDesc")}
                                  value={String(groupIdleHours)}
                                  disabled={busy}
                                  options={IDLE_RESET_OPTIONS.map((v) => ({
                                    value: v,
                                    label:
                                      v === "0"
                                        ? t("channels.bot.idleReset.off")
                                        : t("channels.bot.idleReset.days", {
                                            days: Number(v) / 24,
                                          }),
                                  }))}
                                  onChange={(v) =>
                                    patchSettings({
                                      groupIdleResetHours: Number(v),
                                    })
                                  }
                                />
                              )}

                              <FeishuChoiceRow
                                title={t("channels.bot.groupMention")}
                                description={t(
                                  `channels.bot.groupMention.${bot.settings.groupMention || "thread_free"}Desc`,
                                )}
                                value={
                                  bot.settings.groupMention || "thread_free"
                                }
                                disabled={busy}
                                options={(
                                  [
                                    "at_only",
                                    "thread_free",
                                    "yield",
                                    "free",
                                  ] as const
                                ).map((k) => ({
                                  value: k,
                                  label: t(`channels.bot.groupMention.${k}`),
                                }))}
                                onChange={(groupMention) =>
                                  patchSettings({ groupMention })
                                }
                              />

                              <FeishuChoiceRow
                                title={t("channels.bot.historyLimit")}
                                description={t("channels.bot.historyLimitDesc")}
                                value={String(
                                  bot.settings.advanced.historyLimit ?? 0,
                                )}
                                disabled={busy}
                                options={HISTORY_LIMIT_OPTIONS.map((v) => ({
                                  value: v,
                                  label:
                                    v === "0"
                                      ? t("channels.bot.historyLimitOff")
                                      : t("channels.bot.historyLimitCount", {
                                          count: Number(v),
                                        }),
                                }))}
                                onChange={(v) =>
                                  patchAdvanced({ historyLimit: Number(v) })
                                }
                              />

                              {/* Subtle Integrated Card Footer Summary */}
                              <div className="feishu-card-footer">
                                <span aria-hidden="true">↳</span>
                                <span>{effectSummary}</span>
                              </div>
                            </motion.div>
                          )}
                        </AnimatePresence>
                      </FeishuSection>

                      {/* 3. 飞书回复外观 */}
                      <FeishuSection
                        title={t("channels.bot.sectionReplyStyle")}
                      >
                        <FeishuChoiceRow
                          title={t("channels.bot.replyStyle")}
                          description={t(
                            `channels.bot.replyStyle.${bot.settings.replyStyle || "card"}Desc`,
                          )}
                          value={bot.settings.replyStyle || "card"}
                          disabled={busy}
                          options={[
                            {
                              value: "card",
                              label: t("channels.bot.replyStyle.card"),
                            },
                            {
                              value: "text",
                              label: t("channels.bot.replyStyle.text"),
                            },
                          ]}
                          onChange={(replyStyle) =>
                            patchSettings({ replyStyle })
                          }
                        />

                        <FeishuRow
                          title={t("channels.bot.showThinking")}
                          description={t(
                            (bot.settings.replyStyle || "card") === "card"
                              ? "channels.bot.showThinkingDesc"
                              : "channels.bot.showThinkingCardOnlyDesc",
                          )}
                        >
                          <Switch
                            checked={Boolean(bot.settings.showThinking)}
                            disabled={
                              busy ||
                              (bot.settings.replyStyle || "card") !== "card"
                            }
                            aria-label={t("channels.bot.showThinking")}
                            onCheckedChange={(showThinking) =>
                              patchSettings({ showThinking })
                            }
                          />
                        </FeishuRow>

                        {bot.settings.groupEnabled && (
                          <>
                            <FeishuChoiceRow
                              title={t("channels.bot.groupReplyTarget")}
                              description={t(
                                `channels.bot.groupReplyTarget.${groupReplyTarget}Desc`,
                              )}
                              value={groupReplyTarget}
                              disabled={busy}
                              options={(
                                ["quote", "topic", "main"] as const
                              ).map((k) => ({
                                value: k,
                                label: t(`channels.bot.groupReplyTarget.${k}`),
                              }))}
                              onChange={(v) =>
                                patchSettings({ groupReplyTarget: v })
                              }
                            />

                            <FeishuChoiceRow
                              title={t("channels.bot.replyMention")}
                              description={t(
                                `channels.bot.replyMention.${bot.settings.replyMention || "requester"}Desc`,
                              )}
                              value={bot.settings.replyMention || "requester"}
                              disabled={busy}
                              options={(
                                ["none", "requester", "members"] as const
                              ).map((k) => ({
                                value: k,
                                label: t(`channels.bot.replyMention.${k}`),
                              }))}
                              onChange={(replyMention) =>
                                patchSettings({ replyMention })
                              }
                            />
                          </>
                        )}
                      </FeishuSection>

                      {/* Quick Bridge to Groups & Topics */}
                      {bot.settings.groupEnabled && (
                        <button
                          type="button"
                          className="feishu-group-bridge"
                          onClick={() => setActiveSection("groups")}
                        >
                          <div className="flex min-w-0 flex-col gap-1 text-left">
                            <span className="feishu-cfg-label">
                              {rules.length > 0
                                ? t("channels.bot.groupBridgeTitle", {
                                    count: rules.length,
                                  })
                                : t("channels.bot.groupBridgeEmpty")}
                            </span>
                            {rules.length > 0 && (
                              <div className="flex flex-wrap gap-1.5">
                                {rules.slice(0, 4).map((r) => (
                                  <span
                                    key={r.id}
                                    className="feishu-override-chip"
                                    data-strong={
                                      r.sessionMode === "pinned" || undefined
                                    }
                                  >
                                    {r.chatName || shortId(r.chatId)}
                                    {" · "}
                                    {r.sessionMode === "pinned"
                                      ? r.targetTitle ||
                                        t("channels.bot.rulePinnedUnset")
                                      : r.sessionMode === "per_group"
                                        ? t("channels.bot.rulePerGroupBadge")
                                        : r.sessionMode === "per_thread"
                                          ? t("channels.bot.rulePerThreadBadge")
                                          : t("channels.bot.ruleInheritBadge")}
                                  </span>
                                ))}
                              </div>
                            )}
                          </div>
                          <span className="shrink-0 text-xs font-medium text-muted-foreground">
                            {t("channels.bot.groupBridgeAction")} →
                          </span>
                        </button>
                      )}
                    </>
                  )}

                  {/* ========================================================= */}
                  {/* TAB 2: 群聊与话题 (2-Col Expanded Cards + Select Overrides)*/}
                  {/* ========================================================= */}
                  {activeSection === "groups" && (
                    <>
                      {!bot.settings.groupEnabled ? (
                        <FeishuSection title={t("channels.bot.sectionGroup")}>
                          <FeishuRow
                            title={t("channels.bot.groupEnabled")}
                            description={t("channels.bot.groupDisabledNotice")}
                          >
                            <Switch
                              checked={false}
                              disabled={busy}
                              aria-label={t("channels.bot.groupEnabled")}
                              onCheckedChange={(groupEnabled) =>
                                patchSettings({ groupEnabled })
                              }
                            />
                          </FeishuRow>
                        </FeishuSection>
                      ) : (
                        <>
                          <div className="feishu-groups-top-bar">
                            <div className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-2">
                              <span className="feishu-cfg-label">
                                {t("channels.bot.groupAccess")}
                              </span>
                              <FeishuSegmentControl
                                size="sm"
                                ariaLabel={t("channels.bot.groupAccess")}
                                value={bot.settings.groupAccess || "whitelist"}
                                disabled={busy}
                                options={(["whitelist", "any"] as const).map(
                                  (k) => ({
                                    value: k,
                                    label: t(`channels.bot.groupAccess.${k}`),
                                  }),
                                )}
                                onChange={(groupAccess) =>
                                  patchSettings({ groupAccess })
                                }
                              />
                              <span className="feishu-cfg-desc">
                                {t(
                                  `channels.bot.groupAccess.${bot.settings.groupAccess || "whitelist"}Desc`,
                                )}
                              </span>
                            </div>
                            <Button
                              type="button"
                              size="sm"
                              className="shrink-0"
                              disabled={busy}
                              onClick={() =>
                                setEditingRule({ open: true, rule: null })
                              }
                            >
                              <Plus data-icon="inline-start" />
                              {t("channels.bot.addGroupRule")}
                            </Button>
                          </div>

                          <div className="flex flex-col gap-2.5">
                            <div className="feishu-group-rules-header">
                              <div className="flex min-w-0 flex-col gap-0.5">
                                <span className="feishu-section-title">
                                  {t("channels.bot.groupRulesTitle")}
                                </span>
                                <span className="feishu-cfg-desc">
                                  {t("channels.bot.groupRulesDesc")}
                                </span>
                              </div>
                            </div>

                            {rules.length === 0 ? (
                              <div className="feishu-group-rules-list flex flex-col items-center gap-2.5 px-4 py-8 text-center text-xs text-muted-foreground">
                                <span>
                                  {t(
                                    bot.settings.groupAccess === "whitelist"
                                      ? "channels.bot.groupEmptyWhitelist"
                                      : "channels.bot.groupEmptyAny",
                                  )}
                                </span>
                                <Button
                                  type="button"
                                  variant="outline"
                                  size="sm"
                                  disabled={busy}
                                  onClick={() =>
                                    setEditingRule({ open: true, rule: null })
                                  }
                                >
                                  <Plus data-icon="inline-start" />
                                  {t("channels.bot.addFirstGroupRule")}
                                </Button>
                              </div>
                            ) : (
                              <div className="flex flex-col gap-2.5">
                                {rules.map((rule) => {
                                  const expanded = expandedRuleId === rule.id;
                                  const chips = buildRuleDiffChips(
                                    rule,
                                    agent,
                                    providers.data,
                                    t,
                                  );
                                  const pinnedTarget = rule.targetSessionId
                                    ? targetsBySessionId.get(
                                        rule.targetSessionId,
                                      )
                                    : undefined;
                                  const pinnedMissing =
                                    rule.sessionMode === "pinned" &&
                                    !!rule.targetSessionId &&
                                    !targetsQuery.isLoading &&
                                    targetsQuery.isSuccess &&
                                    !pinnedTarget;
                                  const effectiveRuleMode =
                                    rule.sessionMode || groupSessionMode;

                                  const routeBadgeLabel =
                                    rule.sessionMode === "pinned"
                                      ? t("channels.bot.rulePinnedBadge", {
                                          title:
                                            pinnedTarget?.title ||
                                            rule.targetTitle ||
                                            t("channels.bot.rulePinnedUnset"),
                                        })
                                      : rule.sessionMode === "per_group"
                                        ? t("channels.bot.rulePerGroupBadge")
                                        : rule.sessionMode === "per_thread"
                                          ? t("channels.bot.rulePerThreadBadge")
                                          : t("channels.bot.ruleInheritBadge");

                                  const defaultReplyLabel = t(
                                    `channels.bot.groupReplyTarget.${groupReplyTarget}`,
                                  );
                                  const defaultMentionLabel = t(
                                    `channels.bot.groupMention.${bot.settings.groupMention || "thread_free"}`,
                                  );
                                  const defaultHistoryLabel =
                                    (bot.settings.advanced.historyLimit ?? 0) ===
                                    0
                                      ? t("channels.bot.historyLimitOff")
                                      : t("channels.bot.historyLimitCount", {
                                          count:
                                            bot.settings.advanced.historyLimit,
                                        });
                                  const defaultIdleLabel =
                                    groupIdleHours === 0
                                      ? t("channels.bot.idleReset.off")
                                      : t("channels.bot.idleReset.days", {
                                          days: Math.max(
                                            1,
                                            Math.round(groupIdleHours / 24),
                                          ),
                                        });

                                  return (
                                    <div
                                      key={rule.id}
                                      className="feishu-group-card"
                                      data-disabled={!rule.enabled || undefined}
                                      data-expanded={expanded || undefined}
                                    >
                                      <div className="feishu-group-card-head">
                                        <button
                                          type="button"
                                          className="feishu-group-rule-main"
                                          disabled={busy}
                                          onClick={() =>
                                            setExpandedRuleId(
                                              expanded ? null : rule.id,
                                            )
                                          }
                                        >
                                          <div className="flex flex-wrap items-center gap-2">
                                            <span className="feishu-cfg-label">
                                              {rule.chatName ||
                                                shortId(rule.chatId)}
                                            </span>
                                            <span className="font-mono text-xs text-muted-foreground">
                                              {shortId(rule.chatId)}
                                            </span>
                                            <span
                                              className="feishu-override-chip"
                                              data-strong={
                                                rule.sessionMode === "pinned" ||
                                                undefined
                                              }
                                            >
                                              {routeBadgeLabel}
                                            </span>
                                            {pinnedMissing && (
                                              <span
                                                className="feishu-override-chip"
                                                data-tone="attention"
                                              >
                                                {t(
                                                  "channels.bot.rulePinnedMissing",
                                                )}
                                              </span>
                                            )}
                                          </div>
                                          {rule.prompt?.trim() && (
                                            <span className="feishu-group-rule-prompt">
                                              “{rule.prompt}”
                                            </span>
                                          )}
                                          {chips.length > 0 && (
                                            <div className="flex flex-wrap items-center gap-1.5">
                                              {chips.map((chip) => (
                                                <span
                                                  key={chip}
                                                  className="feishu-override-chip"
                                                >
                                                  {chip}
                                                </span>
                                              ))}
                                            </div>
                                          )}
                                        </button>

                                        <div className="flex shrink-0 items-center gap-1.5">
                                          {rule.sessionMode === "pinned" &&
                                            rule.targetSessionId &&
                                            !pinnedMissing && (
                                              <Button
                                                type="button"
                                                variant="ghost"
                                                size="xs"
                                                disabled={busy}
                                                onClick={() =>
                                                  openPinnedRule(rule)
                                                }
                                              >
                                                {t(
                                                  "channels.bot.openBoundTopic",
                                                )}
                                                <ArrowUpRight className="size-3" />
                                              </Button>
                                            )}
                                          <Button
                                            type="button"
                                            variant="ghost"
                                            size="xs"
                                            disabled={busy}
                                            onClick={() =>
                                              setExpandedRuleId(
                                                expanded ? null : rule.id,
                                              )
                                            }
                                          >
                                            {t(
                                              expanded
                                                ? "channels.bot.collapseRule"
                                                : "channels.bot.expandRule",
                                            )}
                                            <ChevronDown
                                              className={`size-3.5 transition-transform ${expanded ? "rotate-180" : ""}`}
                                              aria-hidden="true"
                                            />
                                          </Button>
                                          <Switch
                                            checked={rule.enabled}
                                            disabled={busy}
                                            aria-label={
                                              rule.chatName || rule.chatId
                                            }
                                            onCheckedChange={(enabled) =>
                                              updateRule(rule.id, (item) => ({
                                                ...item,
                                                enabled,
                                              }))
                                            }
                                          />
                                        </div>
                                      </div>

                                      {expanded && (
                                        <div className="feishu-group-card-body">
                                          {/* Left Column: Primary Lever Topic Routing & Topic Tree Picker */}
                                          <div className="feishu-group-col">
                                            <div className="flex flex-wrap items-center justify-between gap-2">
                                              <span className="text-xs font-medium text-foreground">
                                                {t(
                                                  "channels.bot.ruleSessionMode",
                                                )}
                                              </span>
                                              <FeishuSegmentControl
                                                size="sm"
                                                ariaLabel={t(
                                                  "channels.bot.ruleSessionMode",
                                                )}
                                                disabled={busy}
                                                value={
                                                  rule.sessionMode || "inherit"
                                                }
                                                options={[
                                                  {
                                                    value: "inherit",
                                                    label: t(
                                                      "channels.bot.ruleFollowDefault",
                                                    ),
                                                  },
                                                  {
                                                    value: "per_group",
                                                    label: t(
                                                      "channels.bot.ruleModeShort.per_group",
                                                    ),
                                                  },
                                                  {
                                                    value: "pinned",
                                                    label: t(
                                                      "channels.bot.ruleModeShort.pinned",
                                                    ),
                                                  },
                                                  {
                                                    value: "per_thread",
                                                    label: t(
                                                      "channels.bot.ruleModeShort.per_thread",
                                                    ),
                                                  },
                                                ]}
                                                onChange={(v) => {
                                                  const nextMode =
                                                    v === "inherit" ? "" : v;
                                                  if (
                                                    nextMode === "pinned" &&
                                                    !rule.targetSessionId
                                                  ) {
                                                    updateRule(
                                                      rule.id,
                                                      (item) => ({
                                                        ...item,
                                                        sessionMode: "pinned",
                                                      }),
                                                    );
                                                    return;
                                                  }
                                                  updateRule(
                                                    rule.id,
                                                    (item) => ({
                                                      ...item,
                                                      sessionMode: nextMode,
                                                      ...(nextMode !== "pinned"
                                                        ? {
                                                            targetChatId: "",
                                                            targetSessionId: "",
                                                            targetTitle: "",
                                                          }
                                                        : {}),
                                                    }),
                                                  );
                                                }}
                                              />
                                            </div>

                                            {rule.sessionMode === "pinned" ? (
                                              <FeishuLeverTargetPicker
                                                agentName={agent?.name}
                                                targets={
                                                  targetsQuery.data ?? []
                                                }
                                                loading={targetsQuery.isLoading}
                                                selectedSessionId={
                                                  rule.targetSessionId
                                                }
                                                disabled={busy}
                                                onSelect={(target) => {
                                                  updateRule(
                                                    rule.id,
                                                    (item) => ({
                                                      ...item,
                                                      sessionMode: "pinned",
                                                      targetChatId:
                                                        target.chatId,
                                                      targetSessionId:
                                                        target.sessionId,
                                                      targetTitle:
                                                        target.title ||
                                                        target.chatTitle,
                                                    }),
                                                  );
                                                  toast.success(
                                                    t(
                                                      "channels.bot.ruleSavedToast",
                                                      {
                                                        name:
                                                          rule.chatName ||
                                                          shortId(rule.chatId),
                                                      },
                                                    ),
                                                  );
                                                }}
                                              />
                                            ) : (
                                              <p className="feishu-cfg-desc">
                                                {t(
                                                  `channels.bot.groupSessionMode.${effectiveRuleMode}Desc`,
                                                )}
                                              </p>
                                            )}
                                          </div>

                                          {/* Right Column: Compact Select Overrides + Advanced Prompt/Model Button */}
                                          <div className="feishu-group-col feishu-group-col-right">
                                            <div className="flex flex-col gap-2.5">
                                              <div className="feishu-sub-field">
                                                <span className="feishu-sub-field-label">
                                                  {t(
                                                    "channels.bot.groupReplyTarget",
                                                  )}
                                                </span>
                                                <Select
                                                  disabled={busy}
                                                  value={
                                                    rule.groupReplyTarget ||
                                                    "inherit"
                                                  }
                                                  onValueChange={(v) =>
                                                    updateRule(
                                                      rule.id,
                                                      (item) => ({
                                                        ...item,
                                                        groupReplyTarget:
                                                          v === "inherit"
                                                            ? ""
                                                            : v,
                                                      }),
                                                    )
                                                  }
                                                >
                                                  <SelectTrigger
                                                    size="sm"
                                                    className="w-44"
                                                  >
                                                    <SelectValue />
                                                  </SelectTrigger>
                                                  <SelectContent position="popper">
                                                    <SelectItem value="inherit">
                                                      {t(
                                                        "channels.bot.ruleFollowDefaultValue",
                                                        {
                                                          value:
                                                            defaultReplyLabel,
                                                        },
                                                      )}
                                                    </SelectItem>
                                                    {(
                                                      [
                                                        "quote",
                                                        "topic",
                                                        "main",
                                                        "dm_first",
                                                      ] as const
                                                    ).map((k) => (
                                                      <SelectItem
                                                        key={k}
                                                        value={k}
                                                      >
                                                        {t(
                                                          `channels.bot.groupReplyTarget.${k}`,
                                                        )}
                                                      </SelectItem>
                                                    ))}
                                                  </SelectContent>
                                                </Select>
                                              </div>

                                              <div className="feishu-sub-field">
                                                <span className="feishu-sub-field-label">
                                                  {t(
                                                    "channels.bot.groupMention",
                                                  )}
                                                </span>
                                                <Select
                                                  disabled={busy}
                                                  value={
                                                    rule.groupMention ||
                                                    "inherit"
                                                  }
                                                  onValueChange={(v) =>
                                                    updateRule(
                                                      rule.id,
                                                      (item) => ({
                                                        ...item,
                                                        groupMention:
                                                          v === "inherit"
                                                            ? ""
                                                            : v,
                                                      }),
                                                    )
                                                  }
                                                >
                                                  <SelectTrigger
                                                    size="sm"
                                                    className="w-44"
                                                  >
                                                    <SelectValue />
                                                  </SelectTrigger>
                                                  <SelectContent position="popper">
                                                    <SelectItem value="inherit">
                                                      {t(
                                                        "channels.bot.ruleFollowDefaultValue",
                                                        {
                                                          value:
                                                            defaultMentionLabel,
                                                        },
                                                      )}
                                                    </SelectItem>
                                                    {(
                                                      [
                                                        "at_only",
                                                        "thread_free",
                                                        "yield",
                                                        "free",
                                                      ] as const
                                                    ).map((k) => (
                                                      <SelectItem
                                                        key={k}
                                                        value={k}
                                                      >
                                                        {t(
                                                          `channels.bot.groupMention.${k}`,
                                                        )}
                                                      </SelectItem>
                                                    ))}
                                                  </SelectContent>
                                                </Select>
                                              </div>

                                              <div className="feishu-sub-field">
                                                <span className="feishu-sub-field-label">
                                                  {t(
                                                    "channels.bot.ruleHistoryLimit",
                                                  )}
                                                </span>
                                                <Select
                                                  disabled={busy}
                                                  value={
                                                    rule.historyLimit ===
                                                    undefined
                                                      ? "inherit"
                                                      : String(
                                                          rule.historyLimit,
                                                        )
                                                  }
                                                  onValueChange={(v) =>
                                                    updateRule(
                                                      rule.id,
                                                      (item) => ({
                                                        ...item,
                                                        historyLimit:
                                                          v === "inherit"
                                                            ? undefined
                                                            : Number(v),
                                                      }),
                                                    )
                                                  }
                                                >
                                                  <SelectTrigger
                                                    size="sm"
                                                    className="w-44"
                                                  >
                                                    <SelectValue />
                                                  </SelectTrigger>
                                                  <SelectContent position="popper">
                                                    <SelectItem value="inherit">
                                                      {t(
                                                        "channels.bot.ruleFollowDefaultValue",
                                                        {
                                                          value:
                                                            defaultHistoryLabel,
                                                        },
                                                      )}
                                                    </SelectItem>
                                                    {HISTORY_LIMIT_OPTIONS.map(
                                                      (v) => (
                                                        <SelectItem
                                                          key={v}
                                                          value={v}
                                                        >
                                                          {v === "0"
                                                            ? t(
                                                                "channels.bot.historyLimitOff",
                                                              )
                                                            : t(
                                                                "channels.bot.historyLimitCount",
                                                                {
                                                                  count:
                                                                    Number(v),
                                                                },
                                                              )}
                                                        </SelectItem>
                                                      ),
                                                    )}
                                                  </SelectContent>
                                                </Select>
                                              </div>

                                              {effectiveRuleMode ===
                                                "per_group" &&
                                                rule.sessionMode !==
                                                  "pinned" && (
                                                  <div className="feishu-sub-field">
                                                    <span className="feishu-sub-field-label">
                                                      {t(
                                                        "channels.bot.ruleIdleReset",
                                                      )}
                                                    </span>
                                                    <Select
                                                      disabled={busy}
                                                      value={
                                                        rule.idleResetHours ===
                                                        undefined
                                                          ? "inherit"
                                                          : String(
                                                              rule.idleResetHours,
                                                            )
                                                      }
                                                      onValueChange={(v) =>
                                                        updateRule(
                                                          rule.id,
                                                          (item) => ({
                                                            ...item,
                                                            idleResetHours:
                                                              v === "inherit"
                                                                ? undefined
                                                                : Number(v),
                                                          }),
                                                        )
                                                      }
                                                    >
                                                      <SelectTrigger
                                                        size="sm"
                                                        className="w-44"
                                                      >
                                                        <SelectValue />
                                                      </SelectTrigger>
                                                      <SelectContent position="popper">
                                                        <SelectItem value="inherit">
                                                          {t(
                                                            "channels.bot.ruleFollowDefaultValue",
                                                            {
                                                              value:
                                                                defaultIdleLabel,
                                                            },
                                                          )}
                                                        </SelectItem>
                                                        {IDLE_RESET_OPTIONS.map(
                                                          (v) => (
                                                            <SelectItem
                                                              key={v}
                                                              value={v}
                                                            >
                                                              {v === "0"
                                                                ? t(
                                                                    "channels.bot.idleReset.off",
                                                                  )
                                                                : t(
                                                                    "channels.bot.idleReset.days",
                                                                    {
                                                                      days:
                                                                        Number(
                                                                          v,
                                                                        ) / 24,
                                                                    },
                                                                  )}
                                                            </SelectItem>
                                                          ),
                                                        )}
                                                      </SelectContent>
                                                    </Select>
                                                  </div>
                                                )}
                                            </div>

                                            <div className="flex flex-wrap items-center justify-between gap-2 border-t border-[var(--surface-border)] pt-2.5">
                                              <Button
                                                type="button"
                                                variant="ghost"
                                                size="xs"
                                                className="text-destructive hover:text-destructive"
                                                disabled={busy}
                                                onClick={() =>
                                                  deleteRule(rule.id)
                                                }
                                              >
                                                {t("channels.bot.ruleDelete")}
                                              </Button>
                                              <Button
                                                type="button"
                                                variant="outline"
                                                size="xs"
                                                disabled={busy}
                                                onClick={() =>
                                                  setEditingRule({
                                                    open: true,
                                                    rule,
                                                  })
                                                }
                                              >
                                                {t(
                                                  "channels.bot.ruleAdvancedOverrides",
                                                )}
                                              </Button>
                                            </div>
                                          </div>
                                        </div>
                                      )}
                                    </div>
                                  );
                                })}
                              </div>
                            )}
                          </div>
                        </>
                      )}
                    </>
                  )}

                  {/* ========================================================= */}
                  {/* TAB 3: 访问与安全                                         */}
                  {/* ========================================================= */}
                  {activeSection === "access" && (
                    <>
                      {pendingRequests.length > 0 && (
                        <FeishuSection
                          title={t("channels.bot.pendingRequestsTitle", {
                            count: pendingRequests.length,
                          })}
                        >
                          <div className="feishu-cfg-block">
                            <span className="feishu-cfg-desc">
                              {t("channels.bot.pendingRequestsDesc")}
                            </span>
                            <div className="feishu-pending-requests-list">
                              {pendingRequests.map((req) => (
                                <div
                                  key={req.openId}
                                  className="feishu-pending-request-row"
                                >
                                  <div className="flex min-w-0 flex-1 items-center gap-2.5">
                                    <FeishuUserAvatar
                                      name={req.name}
                                      avatarUrl={req.avatarUrl}
                                      openId={req.openId}
                                      size="sm"
                                    />
                                    <div className="flex min-w-0 flex-1 flex-col gap-0.5">
                                      <div className="flex items-center gap-2">
                                        <span className="truncate text-xs font-medium text-foreground">
                                          {req.name || shortId(req.openId)}
                                        </span>
                                        {req.name && (
                                          <span className="shrink-0 font-mono text-[11px] text-muted-foreground">
                                            {shortId(req.openId)}
                                          </span>
                                        )}
                                      </div>
                                      {req.preview && (
                                        <span className="truncate text-xs text-muted-foreground">
                                          “{req.preview}”
                                        </span>
                                      )}
                                    </div>
                                  </div>
                                  <div className="flex shrink-0 flex-wrap items-center gap-1.5">
                                    <Button
                                      type="button"
                                      variant="outline"
                                      size="xs"
                                      disabled={busy}
                                      onClick={() =>
                                        resolveAccessRequest.mutate({
                                          botId: bot.id,
                                          input: {
                                            openId: req.openId,
                                            action: "allow_dm",
                                            name: req.name,
                                            avatarUrl: req.avatarUrl,
                                          },
                                        })
                                      }
                                    >
                                      {t("channels.bot.requestAllowDm")}
                                    </Button>
                                    <Button
                                      type="button"
                                      variant="ghost"
                                      size="xs"
                                      disabled={busy}
                                      onClick={() =>
                                        resolveAccessRequest.mutate({
                                          botId: bot.id,
                                          input: {
                                            openId: req.openId,
                                            action: "grant_admin",
                                            name: req.name,
                                            avatarUrl: req.avatarUrl,
                                          },
                                        })
                                      }
                                    >
                                      {t("channels.bot.requestGrantAdmin")}
                                    </Button>
                                    <Button
                                      type="button"
                                      variant="ghost"
                                      size="icon-xs"
                                      disabled={busy}
                                      aria-label={t(
                                        "channels.bot.requestDismiss",
                                      )}
                                      onClick={() =>
                                        resolveAccessRequest.mutate({
                                          botId: bot.id,
                                          input: {
                                            openId: req.openId,
                                            action: "dismiss",
                                          },
                                        })
                                      }
                                    >
                                      <X className="size-3.5" />
                                    </Button>
                                  </div>
                                </div>
                              ))}
                            </div>
                          </div>
                        </FeishuSection>
                      )}

                      <FeishuSection
                        title={t("channels.bot.sectionAccessMembers")}
                      >
                        <FeishuRow
                          title={t("channels.bot.admins")}
                          description={t("channels.bot.adminsDesc")}
                        >
                          <FeishuContactPicker
                            botId={bot.id}
                            appId={bot.appId}
                            brand={bot.brand}
                            items={bot.settings.admins ?? []}
                            knownUsers={bot.knownUsers}
                            staticChips={
                              bot.paired &&
                              (bot.settings.admins?.length ?? 0) === 0
                                ? [
                                    t("channels.bot.pairedOwnerChip", {
                                      name: bot.ownerName || "DM",
                                    }),
                                  ]
                                : undefined
                            }
                            triggerLabel={t(
                              "channels.bot.searchAuthorizeAdmin",
                            )}
                            searchPlaceholder={t(
                              "channels.bot.contactSearchPlaceholder",
                            )}
                            disabled={busy}
                            open={adminPickerOpen}
                            onOpenChange={setAdminPickerOpen}
                            onChange={(admins) => patchSettings({ admins })}
                          />
                        </FeishuRow>

                        <FeishuChoiceRow
                          title={t("channels.bot.dmAccess")}
                          description={t(
                            `channels.bot.dmAccess.${bot.settings.dmAccess || "admin"}Desc`,
                          )}
                          value={bot.settings.dmAccess || "admin"}
                          disabled={busy}
                          options={(["admin", "whitelist", "all"] as const).map(
                            (k) => ({
                              value: k,
                              label: t(`channels.bot.dmAccess.${k}`),
                            }),
                          )}
                          onChange={(dmAccess) => patchSettings({ dmAccess })}
                        />

                        {bot.settings.dmAccess === "whitelist" && (
                          <FeishuRow
                            title={t("channels.bot.whitelistLabel")}
                            description={t("channels.bot.whitelistDesc")}
                          >
                            <FeishuContactPicker
                              botId={bot.id}
                              appId={bot.appId}
                              brand={bot.brand}
                              items={bot.settings.dmWhitelist ?? []}
                              knownUsers={bot.knownUsers}
                              triggerLabel={t(
                                "channels.bot.searchAuthorizeContact",
                              )}
                              searchPlaceholder={t(
                                "channels.bot.contactSearchPlaceholder",
                              )}
                              disabled={busy}
                              open={whitelistPickerOpen}
                              onOpenChange={setWhitelistPickerOpen}
                              onChange={(dmWhitelist) =>
                                patchSettings({ dmWhitelist })
                              }
                            />
                          </FeishuRow>
                        )}

                        <FeishuRow
                          title={t("channels.bot.blockedUsers")}
                          description={t("channels.bot.blockedUsersDesc")}
                        >
                          <FeishuContactPicker
                            botId={bot.id}
                            appId={bot.appId}
                            brand={bot.brand}
                            items={bot.settings.advanced.blockedUsers ?? []}
                            knownUsers={bot.knownUsers}
                            triggerLabel={t("channels.bot.searchBlockContact")}
                            searchPlaceholder={t(
                              "channels.bot.contactSearchPlaceholder",
                            )}
                            disabled={busy}
                            onChange={(blockedUsers) =>
                              patchAdvanced({ blockedUsers })
                            }
                          />
                        </FeishuRow>
                      </FeishuSection>

                      <FeishuSection
                        title={t("channels.bot.sectionAccessSafety")}
                      >
                        <FeishuChoiceRow
                          title={t("channels.bot.approvalMode")}
                          description={t("channels.bot.approvalModeDesc")}
                          value={bot.settings.advanced.approvalMode || "lever"}
                          disabled={busy}
                          options={[
                            {
                              value: "lever",
                              label: t("channels.bot.approvalMode.lever"),
                            },
                            {
                              value: "feishu_card",
                              label: t("channels.bot.approvalMode.feishu_card"),
                            },
                          ]}
                          onChange={(approvalMode) =>
                            patchAdvanced({ approvalMode })
                          }
                        />

                        <FeishuRow
                          title={t("channels.bot.hideLocalAddresses")}
                          description={t("channels.bot.hideLocalAddressesDesc")}
                        >
                          <Switch
                            checked={bot.settings.advanced.hideLocalAddresses}
                            disabled={busy}
                            aria-label={t("channels.bot.hideLocalAddresses")}
                            onCheckedChange={(hideLocalAddresses) =>
                              patchAdvanced({ hideLocalAddresses })
                            }
                          />
                        </FeishuRow>

                        <FeishuRow
                          title={t("channels.bot.trustSameOwnerBots")}
                          description={t("channels.bot.trustSameOwnerBotsDesc")}
                        >
                          <Switch
                            checked={bot.settings.advanced.trustSameOwnerBots}
                            disabled={busy}
                            aria-label={t("channels.bot.trustSameOwnerBots")}
                            onCheckedChange={(trustSameOwnerBots) =>
                              patchAdvanced({ trustSameOwnerBots })
                            }
                          />
                        </FeishuRow>
                      </FeishuSection>
                    </>
                  )}

                  {/* ========================================================= */}
                  {/* TAB 4: 高级与维护                                         */}
                  {/* ========================================================= */}
                  {activeSection === "advanced" && (
                    <>
                      <FeishuSection title={t("channels.bot.advancedTitle")}>
                        <FeishuReactionSetting
                          key={`${bot.id}-reaction`}
                          title={t("channels.bot.reactionAck")}
                          description={t("channels.bot.reactionAckSelectDesc")}
                          emptyLabel={t("personal.receipt.off")}
                          value={effectiveReaction.reaction}
                          disabled={busy}
                          onChange={(nextReaction) => {
                            if (!nextReaction) {
                              patchSettings({
                                reaction: "",
                                reactionDone: "",
                                advanced: {
                                  ...bot.settings.advanced,
                                  reactionAck: false,
                                },
                              });
                              return;
                            }
                            const nextDone = effectiveReaction.reaction
                              ? effectiveReaction.reactionDone
                              : nextReaction === "OnIt"
                                ? "DONE"
                                : "";
                            patchSettings({
                              reaction: nextReaction,
                              reactionDone: nextDone,
                              advanced: {
                                ...bot.settings.advanced,
                                reactionAck: true,
                              },
                            });
                          }}
                        />

                        {effectiveReaction.reaction && (
                          <FeishuReactionSetting
                            key={`${bot.id}-reaction-done`}
                            title={t("channels.bot.reactionDone")}
                            description={t("channels.bot.reactionDoneDesc")}
                            emptyLabel={t("channels.bot.reactionDoneKeep")}
                            value={effectiveReaction.reactionDone}
                            disabled={busy}
                            onChange={(nextDone) =>
                              patchSettings({
                                reaction: effectiveReaction.reaction,
                                reactionDone: nextDone,
                                advanced: {
                                  ...bot.settings.advanced,
                                  reactionAck: true,
                                },
                              })
                            }
                          />
                        )}

                        <FeishuRow
                          title={t("channels.bot.senderTag")}
                          description={t("channels.bot.senderTagDesc")}
                        >
                          <Switch
                            checked={bot.settings.advanced.senderTag}
                            disabled={busy}
                            aria-label={t("channels.bot.senderTag")}
                            onCheckedChange={(senderTag) =>
                              patchAdvanced({ senderTag })
                            }
                          />
                        </FeishuRow>
                      </FeishuSection>

                      <FeishuSection
                        title={t("channels.bot.sectionMaintenance")}
                      >
                        <FeishuRow
                          title={t("channels.bot.maintenanceCreds")}
                          description={`${bot.brand === "lark" ? "Lark" : t("channels.platformFeishu")} · ${shortId(bot.appId)}`}
                        >
                          <div className="flex flex-wrap items-center gap-2">
                            <Button
                              type="button"
                              variant="outline"
                              size="sm"
                              disabled={busy}
                              onClick={() => setCredsOpen(true)}
                            >
                              {t("channels.bot.editCreds")}
                            </Button>
                            <Button
                              type="button"
                              variant="outline"
                              size="sm"
                              disabled={busy}
                              onClick={() => setScopesOpen(true)}
                            >
                              {t("channels.bot.viewScopes")}
                            </Button>
                            <Button
                              type="button"
                              variant="outline"
                              size="sm"
                              disabled={busy}
                              onClick={() => reconnect.mutate(bot.id)}
                            >
                              {t("channels.reconnect")}
                            </Button>
                            {bot.paired && (
                              <Button
                                type="button"
                                variant="ghost"
                                size="sm"
                                disabled={busy}
                                onClick={() => unbindDm.mutate(bot.id)}
                              >
                                {t("channels.bot.unpairDm")}
                              </Button>
                            )}
                          </div>
                        </FeishuRow>

                        <FeishuRow
                          title={t("channels.bot.maintenanceDanger")}
                          description={t("channels.bot.maintenanceDangerDesc")}
                        >
                          <Button
                            type="button"
                            variant="outline"
                            size="sm"
                            className="text-destructive hover:text-destructive"
                            disabled={busy}
                            onClick={() => setUnbindOpen(true)}
                          >
                            {t("channels.bot.unbindBot")}
                          </Button>
                        </FeishuRow>
                      </FeishuSection>
                    </>
                  )}
                </div>
              </div>
            </div>
          </div>

          {/* Dialogs scoped to the selected bot */}
          <FeishuGroupRuleDialog
            open={editingRule.open}
            onOpenChange={(open) =>
              setEditingRule((cur) => ({ ...cur, open }))
            }
            bot={bot}
            agent={agent}
            rule={editingRule.rule}
            onSave={(savedRule) => {
              const current = bot.settings.chatOverrides ?? [];
              const exists = current.some((r) => r.id === savedRule.id);
              const nextRules = exists
                ? current.map((r) => (r.id === savedRule.id ? savedRule : r))
                : [...current, savedRule];
              patchSettings({ chatOverrides: nextRules });
              setExpandedRuleId(savedRule.id);
              toast.success(
                t("channels.bot.ruleSavedToast", {
                  name: savedRule.chatName || shortId(savedRule.chatId),
                }),
              );
            }}
            onDelete={deleteRule}
          />

          <FeishuCredsDialog
            open={credsOpen}
            onOpenChange={setCredsOpen}
            bot={bot}
          />

          <FeishuScopesDialog
            open={scopesOpen}
            onOpenChange={setScopesOpen}
            bot={bot}
          />

          <Dialog open={unbindOpen} onOpenChange={setUnbindOpen}>
            <DialogContent className="sm:max-w-[420px]">
              <DialogHeader>
                <DialogTitle>
                  {t("channels.bot.unbindBotTitle", {
                    name: botDisplayName(bot, t("channels.feishu")),
                  })}
                </DialogTitle>
                <DialogDescription>
                  {t("channels.bot.unbindBotDesc")}
                </DialogDescription>
              </DialogHeader>
              <DialogFooter>
                <Button
                  type="button"
                  variant="outline"
                  disabled={deleteBot.isPending}
                  onClick={() => setUnbindOpen(false)}
                >
                  {t("common.cancel")}
                </Button>
                <Button
                  type="button"
                  variant="destructive"
                  disabled={deleteBot.isPending}
                  onClick={() => deleteBot.mutate(bot.id)}
                >
                  {t("channels.bot.unbindBotConfirm")}
                </Button>
              </DialogFooter>
            </DialogContent>
          </Dialog>
        </>
      )}

      {/* Global Add Bot Dialog */}
      <FeishuAddBotDialog
        open={addOpen}
        onOpenChange={setAddOpen}
        agents={agents}
        registration={channel.registration}
        onBotCreated={(next) => {
          const added = next.bots?.[next.bots.length - 1];
          if (added) {
            setSelectedBotId(added.id);
            setActiveSection("common");
          }
        }}
      />
    </section>
  );
}

// =========================================================================
// Shared Compact Layout Primitives (v3 Recessed Segments, Zero Box-in-Box)
// =========================================================================
function FeishuSection({
  title,
  children,
}: {
  title: string;
  children: ReactNode;
}) {
  const id = useId();
  return (
    <section className="feishu-cfg-section" aria-labelledby={id}>
      <h3 id={id} className="feishu-section-title">
        {title}
      </h3>
      <div className="feishu-cfg-card">{children}</div>
    </section>
  );
}

function FeishuRow({
  title,
  description,
  children,
}: {
  title: ReactNode;
  description?: ReactNode;
  children: ReactNode;
}) {
  return (
    <div className="feishu-cfg-row">
      <div className="feishu-cfg-copy">
        <span className="feishu-cfg-label">{title}</span>
        {description && <span className="feishu-cfg-desc">{description}</span>}
      </div>
      <div className="feishu-cfg-ctl">{children}</div>
    </div>
  );
}

function FeishuSegmentControl({
  value,
  onChange,
  options,
  disabled,
  ariaLabel,
  size = "default",
}: {
  value: string;
  onChange: (value: string) => void;
  options: readonly { value: string; label: string }[];
  disabled?: boolean;
  ariaLabel?: string;
  size?: "default" | "sm";
}) {
  return (
    <ToggleGroup
      type="single"
      variant="segmented"
      size={size}
      aria-label={ariaLabel}
      value={value}
      disabled={disabled}
      onValueChange={(next) => {
        if (next) onChange(next);
      }}
    >
      {options.map((opt) => (
        <ToggleGroupItem key={opt.value} value={opt.value}>
          {opt.label}
        </ToggleGroupItem>
      ))}
    </ToggleGroup>
  );
}

function FeishuChoiceRow({
  title,
  description,
  value,
  onChange,
  options,
  disabled,
}: {
  title: string;
  description?: string;
  value: string;
  onChange: (value: string) => void;
  options: readonly { value: string; label: string }[];
  disabled?: boolean;
}) {
  return (
    <FeishuRow title={title} description={description}>
      <FeishuSegmentControl
        ariaLabel={title}
        value={value}
        onChange={onChange}
        options={options}
        disabled={disabled}
      />
    </FeishuRow>
  );
}

// =========================================================================
// Unified Bot Model Cell (Single Control: Follow Agent vs Direct Override)
// =========================================================================
function BotModelCell({
  agent,
  selection,
  disabled,
  onChange,
}: {
  agent?: Agent;
  selection?: Selection;
  disabled: boolean;
  onChange: (selection?: Selection) => void;
}) {
  const { t } = useTranslation();
  const [open, setOpen] = useState(false);
  const providers = useProviders();
  const base = baseSelectionForAgent(agent);
  const effective = selection ?? base;
  const cwd = primaryWorkspaceForAgent(agent);
  const catalog = useModels(
    effective.provider,
    cwd,
    (!!selection || open) && !!effective.provider,
  );
  const defaultLabel = formatSelectionLabel(undefined, agent, providers.data, t);
  const overrideLabel = formatSelectionLabel(selection, agent, providers.data, t);

  return (
    <>
      <div className="flex items-center justify-between gap-2">
        <span className="feishu-cfg-label">{t("channels.bot.modelLabel")}</span>
        {selection && (
          <Button
            type="button"
            variant="ghost"
            size="xs"
            disabled={disabled}
            onClick={() => {
              setOpen(false);
              onChange(undefined);
            }}
          >
            {t("channels.bot.modelResetFollow")}
          </Button>
        )}
      </div>

      {selection ? (
        <div className="feishu-model-picker-host">
          <ModelPicker
            providers={providers.data}
            catalog={catalog}
            value={selection}
            cwd={cwd}
            open={open}
            onOpenChange={setOpen}
            onChange={onChange}
            selectionForProvider={(provider, previous) =>
              previous ?? {
                provider,
                model: provider === base.provider ? base.model : "",
                effort: "",
                fast: false,
              }
            }
          />
        </div>
      ) : (
        <Button
          type="button"
          variant="outline"
          size="sm"
          disabled={disabled}
          className="h-8 w-full justify-between font-normal"
          onClick={() => {
            onChange(base);
            setOpen(true);
          }}
        >
          <span className="truncate">
            {t("channels.bot.modelFollowButton", { model: defaultLabel })}
          </span>
          <ChevronDown
            className="size-3.5 shrink-0 text-muted-foreground"
            aria-hidden="true"
          />
        </Button>
      )}

      <span className="truncate text-[11.5px] text-muted-foreground">
        {selection
          ? t("channels.bot.modelOverrideDesc", { model: overrideLabel })
          : t("channels.bot.modelInheritDesc", { model: defaultLabel })}
      </span>
    </>
  );
}
