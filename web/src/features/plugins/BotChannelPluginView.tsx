import { useEffect, useMemo, useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import {
  Check,
  Copy,
  KeyRound,
  MessageSquare,
  Plus,
  RefreshCw,
  Send,
  Trash2,
  UserCheck,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { api } from "@/api/client";
import type {
  Agent,
  BotAccessRequest,
  BotChannelView,
  BotChatOverride,
  BotInstanceSettings,
  BotInstanceView,
  Plugin,
} from "@/api/types.gen";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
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
import {
  botChannelPath,
  botChannelQueryKey,
  channelSummariesQueryKey,
  useBotChannel,
  useBotChannelChats,
  useBotChannelTargets,
} from "./channelQuery";
import { FeishuLeverTargetPicker } from "./FeishuLeverTargetPicker";

const PRESETS = ["personal", "dev", "oncall"] as const;

function splitList(raw: string): string[] {
  return raw
    .split(/[\n,;]+/)
    .map((s) => s.trim())
    .filter(Boolean);
}

function connectionTone(
  state: string,
): "positive" | "running" | "error" | "attention" | "muted" {
  switch (state) {
    case "online":
      return "positive";
    case "connecting":
      return "running";
    case "auth_failed":
    case "conflict":
    case "error":
      return "error";
    case "credentials_missing":
      return "attention";
    default:
      return "muted";
  }
}

export function BotChannelPluginView({
  plugin,
  agents,
  onOpenChat,
  onOpenTopic,
}: {
  plugin: Plugin;
  agents: Agent[];
  onOpenChat?: (chatId: string, agentId: string, title: string) => void;
  onOpenTopic?: (
    chatId: string,
    sessionId: string,
    agentId: string,
    title: string,
    kind: "main" | "topic",
  ) => void;
}) {
  const { t } = useTranslation();
  const queryClient = useQueryClient();
  const activeAgents = useMemo(
    () => agents.filter((a) => !a.archived),
    [agents],
  );
  const channelQuery = useBotChannel(plugin.id, true, plugin.enabled);
  const view = channelQuery.data;
  const bots = view?.bots ?? [];

  const [selectedBotId, setSelectedBotId] = useState<string>("");
  const [createOpen, setCreateOpen] = useState(false);
  const [credsOpen, setCredsOpen] = useState(false);
  const [guideOpen, setGuideOpen] = useState(false);
  const [overrideOpen, setOverrideOpen] = useState(false);
  const [guideCopied, setGuideCopied] = useState(false);

  useEffect(() => {
    if (!bots.length) {
      setSelectedBotId("");
      return;
    }
    if (!selectedBotId || !bots.some((b) => b.id === selectedBotId)) {
      setSelectedBotId(bots[0].id);
    }
  }, [bots, selectedBotId]);

  const bot = bots.find((b) => b.id === selectedBotId) ?? bots[0];
  const basePath = botChannelPath(plugin.id);

  const syncView = (next?: BotChannelView) => {
    if (next) {
      queryClient.setQueryData(botChannelQueryKey(plugin.id), next);
    } else {
      void queryClient.invalidateQueries({
        queryKey: botChannelQueryKey(plugin.id),
      });
    }
    void queryClient.invalidateQueries({ queryKey: channelSummariesQueryKey });
  };

  const enablePlugin = useMutation({
    mutationFn: () =>
      api(`/plugins/${encodeURIComponent(plugin.id)}`, { enabled: true }, "PUT"),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["plugins"] });
      syncView();
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const createBot = useMutation({
    mutationFn: (payload: {
      displayName: string;
      agentId: string;
      preset: string;
      credentials: Record<string, string>;
    }) => api<BotChannelView>(`${basePath}/bots`, payload, "POST"),
    onSuccess: (next) => {
      syncView(next);
      const created = next.bots?.[next.bots.length - 1];
      if (created) setSelectedBotId(created.id);
      setCreateOpen(false);
      toast.success(t("channels.generic.botAdded"));
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const updateCreds = useMutation({
    mutationFn: (payload: {
      botId: string;
      credentials: Record<string, string>;
    }) =>
      api<BotChannelView>(
        `${basePath}/bots/${encodeURIComponent(payload.botId)}/credentials`,
        { credentials: payload.credentials },
        "PUT",
      ),
    onSuccess: (next) => {
      syncView(next);
      setCredsOpen(false);
      toast.success(t("channels.generic.credentialsSaved"));
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const deleteBot = useMutation({
    mutationFn: (botId: string) =>
      api<BotChannelView>(
        `${basePath}/bots/${encodeURIComponent(botId)}`,
        undefined,
        "DELETE",
      ),
    onSuccess: (next) => {
      syncView(next);
      toast.success(t("channels.generic.botRemoved"));
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const toggleBot = useMutation({
    mutationFn: (payload: { botId: string; enabled: boolean }) =>
      api<BotChannelView>(
        `${basePath}/bots/${encodeURIComponent(payload.botId)}/enabled`,
        { enabled: payload.enabled },
        "PUT",
      ),
    onSuccess: (next) => syncView(next),
    onError: (err: Error) => toast.error(err.message),
  });

  const saveSettings = useMutation({
    mutationFn: (payload: { botId: string; settings: BotInstanceSettings }) =>
      api<BotChannelView>(
        `${basePath}/bots/${encodeURIComponent(payload.botId)}/settings`,
        payload.settings,
        "PUT",
      ),
    onSuccess: (next) => syncView(next),
    onError: (err: Error) => toast.error(err.message),
  });

  const reconnectBot = useMutation({
    mutationFn: (botId: string) =>
      api(`${basePath}/bots/${encodeURIComponent(botId)}/reconnect`, {}, "POST"),
    onSuccess: () => {
      syncView();
      toast.success(t("channels.generic.reconnecting"));
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const testBot = useMutation({
    mutationFn: (botId: string) =>
      api(`${basePath}/bots/${encodeURIComponent(botId)}/test`, {}, "POST"),
    onSuccess: () => toast.success(t("channels.generic.testSent")),
    onError: (err: Error) => toast.error(err.message),
  });

  const startPair = useMutation({
    mutationFn: (botId: string) =>
      api<BotChannelView>(
        `${basePath}/bots/${encodeURIComponent(botId)}/pair`,
        {},
        "POST",
      ),
    onSuccess: (next) => syncView(next),
    onError: (err: Error) => toast.error(err.message),
  });

  const confirmPair = useMutation({
    mutationFn: (payload: {
      botId: string;
      candidate: string;
      agentId?: string;
    }) =>
      api<BotChannelView>(
        `${basePath}/bots/${encodeURIComponent(payload.botId)}/binding`,
        { candidate: payload.candidate, agentId: payload.agentId },
        "POST",
      ),
    onSuccess: (next) => {
      syncView(next);
      toast.success(t("channels.generic.paired"));
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const unbindPair = useMutation({
    mutationFn: (botId: string) =>
      api<BotChannelView>(
        `${basePath}/bots/${encodeURIComponent(botId)}/binding`,
        undefined,
        "DELETE",
      ),
    onSuccess: (next) => syncView(next),
    onError: (err: Error) => toast.error(err.message),
  });

  const resolveAccessRequest = useMutation({
    mutationFn: (payload: {
      botId: string;
      req: BotAccessRequest;
      action: "allow_dm" | "grant_admin" | "block" | "dismiss";
    }) =>
      api<BotChannelView>(
        `${basePath}/bots/${encodeURIComponent(payload.botId)}/access-requests`,
        {
          userId: payload.req.userId,
          action: payload.action,
          name: payload.req.name,
        },
        "POST",
      ),
    onSuccess: (next) => syncView(next),
    onError: (err: Error) => toast.error(err.message),
  });

  const patchSettings = (patch: Partial<BotInstanceSettings>) => {
    if (!bot) return;
    saveSettings.mutate({
      botId: bot.id,
      settings: { ...bot.settings, ...patch },
    });
  };

  const chatsQuery = useBotChannelChats(
    plugin.id,
    bot?.id,
    Boolean(bot && view?.capabilities?.listChats && overrideOpen),
  );
  const targetsQuery = useBotChannelTargets(
    plugin.id,
    bot?.id,
    bot?.settings.agentId,
    Boolean(bot && bot.settings.agentId && overrideOpen),
  );

  if (channelQuery.isPending) {
    return (
      <div className="plugins-panel panel-surface p-4 text-xs text-muted-foreground">
        {t("common.loading")}
      </div>
    );
  }

  if (channelQuery.error) {
    return (
      <div className="plugins-panel panel-surface p-4 text-xs text-destructive">
        {channelQuery.error.message}
      </div>
    );
  }

  const fields = view?.fields ?? [];
  const caps = view?.capabilities;
  const boundAgent = activeAgents.find((a) => a.id === bot?.settings.agentId);

  const copyGuide = async () => {
    if (!view?.setupGuide) return;
    try {
      await navigator.clipboard.writeText(view.setupGuide);
      setGuideCopied(true);
      toast.success(t("channels.generic.guideCopied"));
      setTimeout(() => setGuideCopied(false), 1800);
    } catch {
      toast.error(t("common.copyFailed"));
    }
  };

  return (
    <div className="flex flex-col gap-4">
      {!plugin.enabled && (
        <div className="plugins-info-banner">
          <div className="plugins-info-banner-copy">
            <span>{t("channels.generic.disabledBanner")}</span>
          </div>
          <Button
            type="button"
            variant="outline"
            size="xs"
            disabled={enablePlugin.isPending}
            onClick={() => enablePlugin.mutate()}
          >
            {t("channels.generic.enableNow")}
          </Button>
        </div>
      )}

      <section className="plugins-panel panel-surface">
        <div className="plugins-panel-head">
          <div className="flex items-center gap-2">
            <h3>{t("channels.generic.botsHeading")}</h3>
            <Badge variant="outline" className="text-[11px]">
              {bots.length}
            </Badge>
          </div>
          <div className="flex items-center gap-2">
            {view?.setupGuide && (
              <Button
                type="button"
                variant="outline"
                size="xs"
                onClick={() => setGuideOpen(true)}
              >
                <Copy data-icon="inline-start" />
                {t("channels.generic.setupGuide")}
              </Button>
            )}
            <Button
              type="button"
              variant="default"
              size="xs"
              disabled={!plugin.enabled}
              onClick={() => setCreateOpen(true)}
            >
              <Plus data-icon="inline-start" />
              {t("channels.generic.addBot")}
            </Button>
          </div>
        </div>

        {bots.length === 0 ? (
          <div className="p-5 text-center">
            <p className="text-sm font-medium text-foreground">
              {t("channels.generic.emptyTitle", {
                name: view?.name ?? plugin.manifest.name,
              })}
            </p>
            <p className="mt-1 text-xs text-muted-foreground">
              {t("channels.generic.emptyHint")}
            </p>
            <div className="mt-4 flex flex-wrap justify-center gap-2">
              {view?.setupGuide && (
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  onClick={() => setGuideOpen(true)}
                >
                  <Copy data-icon="inline-start" />
                  {t("channels.generic.setupGuide")}
                </Button>
              )}
              <Button
                type="button"
                size="sm"
                disabled={!plugin.enabled}
                onClick={() => setCreateOpen(true)}
              >
                <Plus data-icon="inline-start" />
                {t("channels.generic.addBot")}
              </Button>
            </div>
          </div>
        ) : (
          <div className="divide-y divide-border/60">
            {bots.map((item) => {
              const activeItem = item.id === bot?.id;
              const title =
                item.settings.displayName ||
                item.botName ||
                item.botUsername ||
                item.id;
              return (
                <div
                  key={item.id}
                  className={`flex items-center justify-between gap-3 px-4 py-2.5 transition-colors ${
                    activeItem ? "bg-muted/50" : "hover:bg-muted/25"
                  }`}
                >
                  <button
                    type="button"
                    className="flex min-w-0 flex-1 items-center gap-2.5 text-left"
                    onClick={() => setSelectedBotId(item.id)}
                  >
                    <span
                      className="plugins-status-dot shrink-0"
                      data-tone={connectionTone(item.connection)}
                      aria-hidden="true"
                    />
                    <span className="min-w-0 flex-1">
                      <span className="block truncate text-[13px] font-medium text-foreground">
                        {title}
                      </span>
                      <span className="block truncate text-[11px] text-muted-foreground">
                        {item.botUsername ? `@${item.botUsername} · ` : ""}
                        {t(`channels.generic.state.${item.connection}`, {
                          defaultValue: item.connection,
                        })}
                        {item.ownerName ? ` · ${item.ownerName}` : ""}
                      </span>
                    </span>
                  </button>
                  <Switch
                    size="sm"
                    checked={item.enabled}
                    disabled={!plugin.enabled || toggleBot.isPending}
                    onCheckedChange={(enabled) =>
                      toggleBot.mutate({ botId: item.id, enabled })
                    }
                    aria-label={title}
                  />
                </div>
              );
            })}
          </div>
        )}
      </section>

      {bot && (
        <BotDetailSection
          plugin={plugin}
          bot={bot}
          agents={activeAgents}
          boundAgent={boundAgent}
          caps={caps}
          saving={saveSettings.isPending}
          reconnecting={reconnectBot.isPending}
          testing={testBot.isPending}
          onPatch={patchSettings}
          onReconnect={() => reconnectBot.mutate(bot.id)}
          onTest={() => testBot.mutate(bot.id)}
          onOpenCreds={() => setCredsOpen(true)}
          onDelete={() => deleteBot.mutate(bot.id)}
          onStartPair={() => startPair.mutate(bot.id)}
          onUnbindPair={() => unbindPair.mutate(bot.id)}
          onConfirmPair={() =>
            confirmPair.mutate({
              botId: bot.id,
              candidate: bot.pairCandidate ?? "",
              agentId: bot.settings.agentId || activeAgents[0]?.id,
            })
          }
          onResolveAccess={(req, action) =>
            resolveAccessRequest.mutate({ botId: bot.id, req, action })
          }
          onAddOverride={() => setOverrideOpen(true)}
          onRemoveOverride={(overrideId) => {
            patchSettings({
              chatOverrides: (bot.settings.chatOverrides ?? []).filter(
                (o) => o.id !== overrideId,
              ),
            });
          }}
          onOpenChat={onOpenChat}
          onOpenTopic={onOpenTopic}
        />
      )}

      <CreateBotDialog
        open={createOpen}
        onOpenChange={setCreateOpen}
        channelName={view?.name ?? plugin.manifest.name}
        fields={fields}
        agents={activeAgents}
        pending={createBot.isPending}
        onSubmit={(payload) => createBot.mutate(payload)}
      />

      {bot && (
        <CredentialsDialog
          open={credsOpen}
          onOpenChange={setCredsOpen}
          fields={fields}
          configuredFields={bot.configuredFields}
          pending={updateCreds.isPending}
          onSubmit={(credentials) =>
            updateCreds.mutate({ botId: bot.id, credentials })
          }
        />
      )}

      {view?.setupGuide && (
        <Dialog open={guideOpen} onOpenChange={setGuideOpen}>
          <DialogContent className="max-w-xl">
            <DialogHeader>
              <DialogTitle>{t("channels.generic.setupGuide")}</DialogTitle>
              <DialogDescription>
                {t("channels.generic.setupGuideDesc")}
              </DialogDescription>
            </DialogHeader>
            <Textarea
              readOnly
              value={view.setupGuide}
              className="min-h-[260px] font-mono text-xs"
            />
            <DialogFooter>
              <Button
                type="button"
                variant="outline"
                onClick={() => setGuideOpen(false)}
              >
                {t("common.close")}
              </Button>
              <Button type="button" onClick={() => void copyGuide()}>
                {guideCopied ? (
                  <Check data-icon="inline-start" />
                ) : (
                  <Copy data-icon="inline-start" />
                )}
                {guideCopied
                  ? t("common.copied")
                  : t("channels.generic.copyGuide")}
              </Button>
            </DialogFooter>
          </DialogContent>
        </Dialog>
      )}

      {bot && (
        <AddOverrideDialog
          open={overrideOpen}
          onOpenChange={setOverrideOpen}
          agentName={boundAgent?.name}
          knownChats={chatsQuery.data ?? []}
          targets={targetsQuery.data ?? []}
          targetsLoading={targetsQuery.isPending}
          onSave={(ov) => {
            const next = [...(bot.settings.chatOverrides ?? []), ov];
            patchSettings({ chatOverrides: next });
            setOverrideOpen(false);
          }}
        />
      )}
    </div>
  );
}

function BotDetailSection({
  plugin,
  bot,
  agents,
  boundAgent,
  caps,
  saving,
  reconnecting,
  testing,
  onPatch,
  onReconnect,
  onTest,
  onOpenCreds,
  onDelete,
  onStartPair,
  onUnbindPair,
  onConfirmPair,
  onResolveAccess,
  onAddOverride,
  onRemoveOverride,
  onOpenChat,
  onOpenTopic,
}: {
  plugin: Plugin;
  bot: BotInstanceView;
  agents: Agent[];
  boundAgent?: Agent;
  caps?: BotChannelView["capabilities"];
  saving: boolean;
  reconnecting: boolean;
  testing: boolean;
  onPatch: (patch: Partial<BotInstanceSettings>) => void;
  onReconnect: () => void;
  onTest: () => void;
  onOpenCreds: () => void;
  onDelete: () => void;
  onStartPair: () => void;
  onUnbindPair: () => void;
  onConfirmPair: () => void;
  onResolveAccess: (
    req: BotAccessRequest,
    action: "allow_dm" | "grant_admin" | "block" | "dismiss",
  ) => void;
  onAddOverride: () => void;
  onRemoveOverride: (id: string) => void;
  onOpenChat?: (chatId: string, agentId: string, title: string) => void;
  onOpenTopic?: (
    chatId: string,
    sessionId: string,
    agentId: string,
    title: string,
    kind: "main" | "topic",
  ) => void;
}) {
  const { t } = useTranslation();
  const [adminsDraft, setAdminsDraft] = useState(
    (bot.settings.admins ?? []).join(", "),
  );
  const [allowedDraft, setAllowedDraft] = useState(
    (bot.settings.dmWhitelist ?? []).join(", "),
  );
  const [reactionDraft, setReactionDraft] = useState(bot.settings.reaction ?? "");
  const [reactionDoneDraft, setReactionDoneDraft] = useState(
    bot.settings.reactionDone ?? "",
  );
  const [promptDraft, setPromptDraft] = useState(
    bot.settings.defaultPrompt ?? "",
  );

  useEffect(() => {
    setAdminsDraft((bot.settings.admins ?? []).join(", "));
    setAllowedDraft((bot.settings.dmWhitelist ?? []).join(", "));
    setReactionDraft(bot.settings.reaction ?? "");
    setReactionDoneDraft(bot.settings.reactionDone ?? "");
    setPromptDraft(bot.settings.defaultPrompt ?? "");
  }, [bot.id, bot.settings]);

  const accessRequests = bot.pendingRequests ?? [];
  const overrides = bot.settings.chatOverrides ?? [];
  const botAgentId = bot.settings.agentId ?? "";

  return (
    <div className="flex flex-col gap-4">
      <section className="plugins-panel panel-surface">
        <div className="plugins-panel-head">
          <div className="flex items-center gap-2">
            <span
              className="plugins-status-dot"
              data-tone={connectionTone(bot.connection)}
              aria-hidden="true"
            />
            <h3>{bot.settings.displayName || bot.botName || bot.id}</h3>
            <Badge variant="outline" className="text-[11px]">
              {t(`channels.generic.state.${bot.connection}`, {
                defaultValue: bot.connection,
              })}
            </Badge>
          </div>
          <div className="flex flex-wrap items-center gap-1.5">
            <Button
              type="button"
              variant="outline"
              size="xs"
              disabled={!plugin.enabled || !bot.enabled || reconnecting}
              onClick={onReconnect}
            >
              <RefreshCw data-icon="inline-start" />
              {t("channels.generic.reconnect")}
            </Button>
            {bot.paired && (
              <Button
                type="button"
                variant="outline"
                size="xs"
                disabled={!plugin.enabled || !bot.enabled || testing}
                onClick={onTest}
              >
                <Send data-icon="inline-start" />
                {t("channels.generic.test")}
              </Button>
            )}
            {bot.chatId && botAgentId && (onOpenChat || onOpenTopic) && (
              <Button
                type="button"
                variant="outline"
                size="xs"
                onClick={() => {
                  const title =
                    bot.settings.displayName || bot.botName || bot.id;
                  if (bot.dmSessionId && onOpenTopic) {
                    onOpenTopic(
                      bot.chatId!,
                      bot.dmSessionId,
                      botAgentId,
                      title,
                      "topic",
                    );
                  } else if (onOpenChat) {
                    onOpenChat(bot.chatId!, botAgentId, title);
                  }
                }}
              >
                <MessageSquare data-icon="inline-start" />
                {t("channels.openChat")}
              </Button>
            )}
            <Button
              type="button"
              variant="ghost"
              size="xs"
              onClick={onOpenCreds}
            >
              <KeyRound data-icon="inline-start" />
              {t("channels.generic.credentials")}
            </Button>
            <Button
              type="button"
              variant="ghost"
              size="xs"
              className="text-destructive hover:text-destructive"
              onClick={onDelete}
            >
              <Trash2 data-icon="inline-start" />
              {t("common.delete")}
            </Button>
          </div>
        </div>

        {bot.error && (
          <div className="border-b border-border/60 bg-destructive/5 px-4 py-2.5 text-xs text-destructive">
            {bot.error}
          </div>
        )}

        <div className="divide-y divide-border/60">
          <div className="plugins-panel-row">
            <div className="min-w-0 flex-1">
              <div className="text-[13px] font-medium">
                {t("channels.generic.defaultAgent")}
              </div>
            </div>
            <Select
              value={botAgentId || "__none__"}
              onValueChange={(value) =>
                onPatch({ agentId: value === "__none__" ? "" : value })
              }
            >
              <SelectTrigger className="w-[220px]" size="sm">
                <SelectValue placeholder={t("channels.generic.selectAgent")} />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="__none__">{t("common.none")}</SelectItem>
                {agents.map((a) => (
                  <SelectItem key={a.id} value={a.id}>
                    {a.name}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </div>

          <div className="plugins-panel-row">
            <div className="min-w-0 flex-1">
              <div className="text-[13px] font-medium">
                {t("channels.generic.dmPairing")}
              </div>
              <p className="mt-0.5 text-xs text-muted-foreground">
                {bot.paired
                  ? t("channels.generic.pairedAs", {
                      owner:
                        bot.ownerName ||
                        bot.chatId ||
                        t("channels.generic.paired"),
                    })
                  : t("channels.generic.unpairedHint")}
              </p>
            </div>
            <div className="flex items-center gap-2">
              {bot.pairCode ? (
                <Badge
                  variant="secondary"
                  className="font-mono text-xs tracking-wide"
                >
                  /pair {bot.pairCode}
                </Badge>
              ) : null}
              <Button
                type="button"
                variant="outline"
                size="xs"
                disabled={!plugin.enabled || !bot.enabled}
                onClick={onStartPair}
              >
                {bot.paired
                  ? t("channels.generic.rePair")
                  : t("channels.generic.pairNow")}
              </Button>
              {bot.paired && (
                <Button
                  type="button"
                  variant="ghost"
                  size="xs"
                  onClick={onUnbindPair}
                >
                  {t("channels.unbind")}
                </Button>
              )}
            </div>
          </div>

          {bot.pairCandidate && (
            <div className="plugins-panel-row bg-muted/40">
              <div className="min-w-0 flex-1">
                <div className="text-[13px] font-medium">
                  {t("channels.generic.pairCandidateTitle", {
                    user: bot.pairCandidate,
                  })}
                </div>
              </div>
              <div className="flex items-center gap-1.5">
                <Button type="button" size="xs" onClick={onConfirmPair}>
                  <Check data-icon="inline-start" />
                  {t("common.confirm")}
                </Button>
              </div>
            </div>
          )}

          <div className="plugins-panel-row">
            <div className="min-w-0 flex-1">
              <div className="text-[13px] font-medium">
                {t("channels.generic.dmAccess")}
              </div>
            </div>
            <ToggleGroup
              type="single"
              variant="segmented"
              size="sm"
              required
              value={bot.settings.dmAccess || "admin"}
              onValueChange={(value) => {
                if (value) onPatch({ dmAccess: value });
              }}
            >
              <ToggleGroupItem value="admin">
                {t("channels.generic.dmAccess.admin")}
              </ToggleGroupItem>
              <ToggleGroupItem value="whitelist">
                {t("channels.generic.dmAccess.whitelist")}
              </ToggleGroupItem>
              <ToggleGroupItem value="all">
                {t("channels.generic.dmAccess.open")}
              </ToggleGroupItem>
            </ToggleGroup>
          </div>

          {(bot.settings.dmAccess === "admin" ||
            bot.settings.dmAccess === "whitelist") && (
            <div className="grid gap-3 px-4 py-3 sm:grid-cols-2">
              <div className="flex flex-col gap-1.5">
                <Label className="text-xs">
                  {t("channels.generic.adminIds")}
                </Label>
                <Input
                  value={adminsDraft}
                  onChange={(e) => setAdminsDraft(e.target.value)}
                  onBlur={() => onPatch({ admins: splitList(adminsDraft) })}
                  placeholder="user_id_1, user_id_2"
                  className="h-8 text-xs"
                />
              </div>
              {bot.settings.dmAccess === "whitelist" && (
                <div className="flex flex-col gap-1.5">
                  <Label className="text-xs">
                    {t("channels.generic.allowedUserIds")}
                  </Label>
                  <Input
                    value={allowedDraft}
                    onChange={(e) => setAllowedDraft(e.target.value)}
                    onBlur={() =>
                      onPatch({ dmWhitelist: splitList(allowedDraft) })
                    }
                    placeholder="user_id_1, user_id_2"
                    className="h-8 text-xs"
                  />
                </div>
              )}
            </div>
          )}

          {caps?.group !== false && (
            <>
              <div className="plugins-panel-row">
                <div className="min-w-0 flex-1">
                  <div className="text-[13px] font-medium">
                    {t("channels.generic.groupEnabled")}
                  </div>
                </div>
                <Switch
                  checked={bot.settings.groupEnabled}
                  disabled={saving}
                  onCheckedChange={(groupEnabled) => onPatch({ groupEnabled })}
                />
              </div>

              {bot.settings.groupEnabled && (
                <>
                  <div className="plugins-panel-row">
                    <div className="min-w-0 flex-1">
                      <div className="text-[13px] font-medium">
                        {t("channels.generic.groupAccess")}
                      </div>
                    </div>
                    <ToggleGroup
                      type="single"
                      variant="segmented"
                      size="sm"
                      required
                      value={bot.settings.groupAccess || "whitelist"}
                      onValueChange={(value) => {
                        if (value) onPatch({ groupAccess: value });
                      }}
                    >
                      <ToggleGroupItem value="whitelist">
                        {t("channels.generic.groupAccess.whitelist")}
                      </ToggleGroupItem>
                      <ToggleGroupItem value="any">
                        {t("channels.generic.groupAccess.all")}
                      </ToggleGroupItem>
                    </ToggleGroup>
                  </div>

                  <div className="plugins-panel-row">
                    <div className="min-w-0 flex-1">
                      <div className="text-[13px] font-medium">
                        {t("channels.generic.groupMention")}
                      </div>
                    </div>
                    <ToggleGroup
                      type="single"
                      variant="segmented"
                      size="sm"
                      required
                      value={bot.settings.groupMention || "at_only"}
                      onValueChange={(value) => {
                        if (value) onPatch({ groupMention: value });
                      }}
                    >
                      <ToggleGroupItem value="at_only">
                        {t("channels.generic.groupMention.atOnly")}
                      </ToggleGroupItem>
                      <ToggleGroupItem value="thread_free">
                        {t("channels.generic.groupMention.threadFree")}
                      </ToggleGroupItem>
                      <ToggleGroupItem value="yield">
                        {t("channels.generic.groupMention.yield")}
                      </ToggleGroupItem>
                      <ToggleGroupItem value="free">
                        {t("channels.generic.groupMention.all")}
                      </ToggleGroupItem>
                    </ToggleGroup>
                  </div>
                </>
              )}
            </>
          )}

          {caps?.threads !== false && (
            <div className="plugins-panel-row">
              <div className="min-w-0 flex-1">
                <div className="text-[13px] font-medium">
                  {t("channels.generic.replyTarget")}
                </div>
              </div>
              <ToggleGroup
                type="single"
                variant="segmented"
                size="sm"
                required
                value={bot.settings.groupReplyTarget || "quote"}
                onValueChange={(value) => {
                  if (value) onPatch({ groupReplyTarget: value });
                }}
              >
                <ToggleGroupItem value="quote">
                  {t("channels.generic.replyTarget.reply")}
                </ToggleGroupItem>
                <ToggleGroupItem value="topic">
                  {t("channels.generic.replyTarget.topic")}
                </ToggleGroupItem>
                <ToggleGroupItem value="main">
                  {t("channels.generic.replyTarget.main")}
                </ToggleGroupItem>
              </ToggleGroup>
            </div>
          )}

          {caps?.editMessage && (
            <div className="plugins-panel-row">
              <div className="min-w-0 flex-1">
                <div className="text-[13px] font-medium">
                  {t("channels.generic.streaming")}
                </div>
              </div>
              <Switch
                checked={bot.settings.streaming}
                disabled={saving}
                onCheckedChange={(streaming) => onPatch({ streaming })}
              />
            </div>
          )}

          {caps?.reactions && (
            <div className="grid gap-3 px-4 py-3 sm:grid-cols-2">
              <div className="flex flex-col gap-1.5">
                <Label className="text-xs">
                  {t("channels.generic.reactionAck")}
                </Label>
                <Input
                  value={reactionDraft}
                  onChange={(e) => setReactionDraft(e.target.value)}
                  onBlur={() => onPatch({ reaction: reactionDraft.trim() })}
                  placeholder="eyes"
                  className="h-8 text-xs"
                />
              </div>
              <div className="flex flex-col gap-1.5">
                <Label className="text-xs">
                  {t("channels.generic.reactionDone")}
                </Label>
                <Input
                  value={reactionDoneDraft}
                  onChange={(e) => setReactionDoneDraft(e.target.value)}
                  onBlur={() =>
                    onPatch({ reactionDone: reactionDoneDraft.trim() })
                  }
                  placeholder="done"
                  className="h-8 text-xs"
                />
              </div>
            </div>
          )}

          <div className="flex flex-col gap-1.5 px-4 py-3">
            <Label className="text-xs">
              {t("channels.generic.customPrompt")}
            </Label>
            <Textarea
              value={promptDraft}
              onChange={(e) => setPromptDraft(e.target.value)}
              onBlur={() => onPatch({ defaultPrompt: promptDraft })}
              placeholder={t("channels.generic.customPromptPlaceholder")}
              className="min-h-[68px] text-xs"
            />
          </div>
        </div>
      </section>

      {accessRequests.length > 0 && (
        <section className="plugins-panel panel-surface">
          <div className="plugins-panel-head">
            <div className="flex items-center gap-2">
              <UserCheck className="size-3.5 text-muted-foreground" />
              <h3>{t("channels.generic.accessRequests")}</h3>
              <Badge variant="outline" className="text-[11px]">
                {accessRequests.length}
              </Badge>
            </div>
          </div>
          <div className="divide-y divide-border/60">
            {accessRequests.map((req) => (
              <div key={req.userId} className="plugins-panel-row">
                <div className="min-w-0 flex-1">
                  <div className="text-[13px] font-medium">
                    {req.name || req.userId}
                  </div>
                  {req.preview && (
                    <p className="mt-0.5 truncate text-xs text-muted-foreground">
                      {req.preview}
                    </p>
                  )}
                </div>
                <div className="flex items-center gap-1.5">
                  <Button
                    type="button"
                    size="xs"
                    onClick={() => onResolveAccess(req, "allow_dm")}
                  >
                    {t("common.approve")}
                  </Button>
                  <Button
                    type="button"
                    variant="ghost"
                    size="xs"
                    onClick={() => onResolveAccess(req, "dismiss")}
                  >
                    {t("common.dismiss")}
                  </Button>
                </div>
              </div>
            ))}
          </div>
        </section>
      )}

      <section className="plugins-panel panel-surface">
        <div className="plugins-panel-head">
          <div className="flex items-center gap-2">
            <h3>{t("channels.generic.chatOverrides")}</h3>
            <Badge variant="outline" className="text-[11px]">
              {overrides.length}
            </Badge>
          </div>
          <Button
            type="button"
            variant="outline"
            size="xs"
            onClick={onAddOverride}
          >
            <Plus data-icon="inline-start" />
            {t("channels.generic.addOverride")}
          </Button>
        </div>
        {overrides.length === 0 ? (
          <div className="px-4 py-3 text-xs text-muted-foreground">
            {t("channels.generic.noOverrides")}
          </div>
        ) : (
          <div className="divide-y divide-border/60">
            {overrides.map((ov) => (
              <div key={ov.id} className="plugins-panel-row">
                <div className="min-w-0 flex-1">
                  <div className="text-[13px] font-medium">
                    {ov.chatName || ov.chatId}
                  </div>
                  <p className="mt-0.5 text-xs text-muted-foreground">
                    {[ov.chatId, boundAgent?.name, ov.targetTitle]
                      .filter(Boolean)
                      .join(" · ")}
                  </p>
                </div>
                <Button
                  type="button"
                  variant="ghost"
                  size="xs"
                  onClick={() => onRemoveOverride(ov.id)}
                  aria-label={t("common.delete")}
                >
                  <Trash2 className="size-3.5" />
                </Button>
              </div>
            ))}
          </div>
        )}
      </section>
    </div>
  );
}

function CreateBotDialog({
  open,
  onOpenChange,
  channelName,
  fields,
  agents,
  pending,
  onSubmit,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  channelName: string;
  fields: BotChannelView["fields"];
  agents: Agent[];
  pending: boolean;
  onSubmit: (payload: {
    displayName: string;
    agentId: string;
    preset: string;
    credentials: Record<string, string>;
  }) => void;
}) {
  const { t } = useTranslation();
  const [displayName, setDisplayName] = useState("");
  const [agentId, setAgentId] = useState(agents[0]?.id ?? "");
  const [preset, setPreset] = useState<string>("personal");
  const [creds, setCreds] = useState<Record<string, string>>({});

  useEffect(() => {
    if (open) {
      setDisplayName("");
      setAgentId(agents[0]?.id ?? "");
      setPreset("personal");
      setCreds({});
    }
  }, [open, agents]);

  const requiredMissing = (fields ?? []).some(
    (f) => f.required && !(creds[f.id] ?? "").trim(),
  );

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="max-w-md">
        <DialogHeader>
          <DialogTitle>
            {t("channels.generic.addBotTitle", { name: channelName })}
          </DialogTitle>
          <DialogDescription>
            {t("channels.generic.addBotDesc")}
          </DialogDescription>
        </DialogHeader>
        <div className="flex flex-col gap-3">
          <div className="flex flex-col gap-1.5">
            <Label className="text-xs">
              {t("channels.generic.displayName")}
            </Label>
            <Input
              value={displayName}
              onChange={(e) => setDisplayName(e.target.value)}
              placeholder={channelName}
              className="h-8 text-xs"
            />
          </div>

          <div className="flex flex-col gap-1.5">
            <Label className="text-xs">{t("channels.generic.preset")}</Label>
            <ToggleGroup
              type="single"
              variant="segmented"
              size="sm"
              required
              value={preset}
              onValueChange={(v) => {
                if (v) setPreset(v);
              }}
            >
              {PRESETS.map((p) => (
                <ToggleGroupItem key={p} value={p}>
                  {t(`channels.generic.preset.${p}`)}
                </ToggleGroupItem>
              ))}
            </ToggleGroup>
          </div>

          <div className="flex flex-col gap-1.5">
            <Label className="text-xs">
              {t("channels.generic.defaultAgent")}
            </Label>
            <Select
              value={agentId || "__none__"}
              onValueChange={(v) => setAgentId(v === "__none__" ? "" : v)}
            >
              <SelectTrigger size="sm">
                <SelectValue placeholder={t("channels.generic.selectAgent")} />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="__none__">{t("common.none")}</SelectItem>
                {agents.map((a) => (
                  <SelectItem key={a.id} value={a.id}>
                    {a.name}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </div>

          {(fields ?? []).map((field) => (
            <div key={field.id} className="flex flex-col gap-1.5">
              <Label className="text-xs">
                {field.label}
                {field.required ? " *" : ""}
              </Label>
              <Input
                type={field.kind === "secret" ? "password" : "text"}
                value={creds[field.id] ?? ""}
                onChange={(e) =>
                  setCreds((prev) => ({ ...prev, [field.id]: e.target.value }))
                }
                placeholder={field.placeholder}
                className="h-8 font-mono text-xs"
              />
            </div>
          ))}
        </div>
        <DialogFooter>
          <Button
            type="button"
            variant="outline"
            onClick={() => onOpenChange(false)}
          >
            {t("common.cancel")}
          </Button>
          <Button
            type="button"
            disabled={pending || requiredMissing}
            onClick={() =>
              onSubmit({
                displayName: displayName.trim(),
                agentId,
                preset,
                credentials: creds,
              })
            }
          >
            {t("channels.generic.verifyAndAdd")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function CredentialsDialog({
  open,
  onOpenChange,
  fields,
  configuredFields,
  pending,
  onSubmit,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  fields: BotChannelView["fields"];
  configuredFields?: Record<string, string>;
  pending: boolean;
  onSubmit: (credentials: Record<string, string>) => void;
}) {
  const { t } = useTranslation();
  const [creds, setCreds] = useState<Record<string, string>>({});

  useEffect(() => {
    if (open) {
      setCreds({ ...(configuredFields ?? {}) });
    }
  }, [open, configuredFields]);

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="max-w-md">
        <DialogHeader>
          <DialogTitle>{t("channels.generic.updateCredentials")}</DialogTitle>
          <DialogDescription>
            {t("channels.generic.updateCredentialsDesc")}
          </DialogDescription>
        </DialogHeader>
        <div className="flex flex-col gap-3">
          {(fields ?? []).map((field) => (
            <div key={field.id} className="flex flex-col gap-1.5">
              <Label className="text-xs">
                {field.label}
                {field.required ? " *" : ""}
              </Label>
              <Input
                type={field.kind === "secret" ? "password" : "text"}
                value={creds[field.id] ?? ""}
                onChange={(e) =>
                  setCreds((prev) => ({ ...prev, [field.id]: e.target.value }))
                }
                placeholder={field.placeholder}
                className="h-8 font-mono text-xs"
              />
            </div>
          ))}
        </div>
        <DialogFooter>
          <Button
            type="button"
            variant="outline"
            onClick={() => onOpenChange(false)}
          >
            {t("common.cancel")}
          </Button>
          <Button
            type="button"
            disabled={pending}
            onClick={() => onSubmit(creds)}
          >
            {t("common.save")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function AddOverrideDialog({
  open,
  onOpenChange,
  agentName,
  knownChats,
  targets,
  targetsLoading,
  onSave,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  agentName?: string;
  knownChats: { chatId: string; name: string }[];
  targets: Parameters<typeof FeishuLeverTargetPicker>[0]["targets"];
  targetsLoading: boolean;
  onSave: (override: BotChatOverride) => void;
}) {
  const { t } = useTranslation();
  const [chatId, setChatId] = useState("");
  const [chatName, setChatName] = useState("");
  const [targetChatId, setTargetChatId] = useState("");
  const [targetSessionId, setTargetSessionId] = useState("");
  const [targetTitle, setTargetTitle] = useState("");

  useEffect(() => {
    if (open) {
      setChatId("");
      setChatName("");
      setTargetChatId("");
      setTargetSessionId("");
      setTargetTitle("");
    }
  }, [open]);

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="max-w-lg">
        <DialogHeader>
          <DialogTitle>{t("channels.generic.addOverride")}</DialogTitle>
        </DialogHeader>
        <div className="flex flex-col gap-3">
          {knownChats.length > 0 && (
            <div className="flex flex-col gap-1.5">
              <Label className="text-xs">
                {t("channels.generic.pickKnownChat")}
              </Label>
              <Select
                value={chatId || "__custom__"}
                onValueChange={(v) => {
                  if (v === "__custom__") return;
                  const found = knownChats.find((c) => c.chatId === v);
                  setChatId(v);
                  if (found) setChatName(found.name);
                }}
              >
                <SelectTrigger size="sm">
                  <SelectValue
                    placeholder={t("channels.generic.pickKnownChat")}
                  />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="__custom__">
                    {t("channels.generic.manualChatId")}
                  </SelectItem>
                  {knownChats.map((c) => (
                    <SelectItem key={c.chatId} value={c.chatId}>
                      {c.name} ({c.chatId})
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
          )}

          <div className="grid gap-3 sm:grid-cols-2">
            <div className="flex flex-col gap-1.5">
              <Label className="text-xs">{t("channels.generic.chatId")} *</Label>
              <Input
                value={chatId}
                onChange={(e) => setChatId(e.target.value)}
                placeholder="C012345678 / -100123456"
                className="h-8 font-mono text-xs"
              />
            </div>
            <div className="flex flex-col gap-1.5">
              <Label className="text-xs">
                {t("channels.generic.chatName")}
              </Label>
              <Input
                value={chatName}
                onChange={(e) => setChatName(e.target.value)}
                placeholder="#eng"
                className="h-8 text-xs"
              />
            </div>
          </div>

          <FeishuLeverTargetPicker
            agentName={agentName}
            targets={targets}
            loading={targetsLoading}
            selectedSessionId={targetSessionId}
            onSelect={(target) => {
              setTargetChatId(target.chatId);
              setTargetSessionId(target.sessionId);
              setTargetTitle(target.title || target.chatTitle || "");
            }}
          />
        </div>
        <DialogFooter>
          <Button
            type="button"
            variant="outline"
            onClick={() => onOpenChange(false)}
          >
            {t("common.cancel")}
          </Button>
          <Button
            type="button"
            disabled={!chatId.trim()}
            onClick={() =>
              onSave({
                id: crypto.randomUUID(),
                chatId: chatId.trim(),
                chatName: chatName.trim() || undefined,
                enabled: true,
                sessionMode: targetSessionId ? "pinned" : undefined,
                targetChatId: targetChatId || undefined,
                targetSessionId: targetSessionId || undefined,
                targetTitle: targetTitle || undefined,
              })
            }
          >
            {t("common.save")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
