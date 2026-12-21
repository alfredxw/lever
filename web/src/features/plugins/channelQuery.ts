import { useQuery } from "@tanstack/react-query";
import { api } from "@/api/client";
import { useHost } from "@/api/hostContext";
import type {
  BotChannelView,
  BotKnownChat,
  ChannelRegistration,
  ChannelSummary,
  ChannelView,
  FeishuBotView,
  FeishuKnownChat,
  FeishuLeverTarget,
} from "@/api/types.gen";
import {
  feishuBotDmAccessBlocked,
  feishuBotGroupWhitelistEmpty,
} from "./feishuBotHelpers";

export const feishuPath = "/channels/feishu";
export const feishuQueryKey = ["channel", "feishu"] as const;

export function registrationInProgress(registration?: ChannelRegistration) {
  return (
    !!registration &&
    ["starting", "waiting", "cancelling"].includes(registration.phase)
  );
}

export function feishuBotStatus(
  bot: FeishuBotView,
  pluginEnabled: boolean,
):
  | "offline"
  | "connecting"
  | "error"
  | "credentials_missing"
  | "paused"
  | "unpaired"
  | "needs_access"
  | "online"
  | undefined {
  if (!pluginEnabled) return;
  if (!bot.enabled) return "paused";
  if (bot.connection !== "online") {
    return bot.connection as
      | "offline"
      | "connecting"
      | "error"
      | "credentials_missing";
  }
  if (!bot.settings.agentId && !bot.paired) return "unpaired";
  if (
    feishuBotDmAccessBlocked(bot) &&
    (!bot.settings.groupEnabled || feishuBotGroupWhitelistEmpty(bot))
  ) {
    return "needs_access";
  }
  return "online";
}

export function feishuStatus(channel: ChannelView) {
  if (!channel.enabled) return;
  const bots = channel.bots ?? [];
  if (bots.length === 0) {
    if (!channel.configured) return "notConfigured";
    if (channel.connection !== "online") return channel.connection;
    if (!channel.agentId) return "unpaired";
    if (channel.paused) return "paused";
    return "online";
  }
  const statuses = bots.map((b) => feishuBotStatus(b, channel.enabled));
  if (statuses.includes("online")) return "online";
  if (statuses.includes("connecting")) return "connecting";
  if (statuses.includes("credentials_missing")) return "credentials_missing";
  if (statuses.includes("error")) return "error";
  if (statuses.includes("unpaired")) return "unpaired";
  if (statuses.includes("needs_access")) return "needs_access";
  if (statuses.includes("paused")) return "paused";
  return "offline";
}

export function feishuBotForChat(
  channel: ChannelView | undefined,
  chatId: string,
) {
  if (!channel) return undefined;
  const bots = channel.bots ?? [];
  if (bots.length > 0) {
    return bots.find((b) => b.chatId === chatId);
  }
  return channel.chatId === chatId ? channel : undefined;
}

export function useFeishuChannel(enabled: boolean, poll = false) {
  return useQuery({
    queryKey: feishuQueryKey,
    enabled,
    queryFn: ({ signal }) =>
      api<ChannelView>(feishuPath, undefined, "GET", signal),
    refetchInterval: (query) => {
      const channel = query.state.data;
      if (!poll || !channel?.enabled) return false;
      if (registrationInProgress(channel.registration)) return 1000;
      const bots = channel.bots ?? [];
      if (bots.length === 0 && !channel.configured) return false;
      const pairing =
        bots.some((b) => !!b.pairCode || !!b.pairCandidate) ||
        (!bots.length && !channel.agentId);
      return pairing ? 1500 : 5000;
    },
  });
}

export function useFeishuBotChats(botId: string | undefined, enabled: boolean) {
  return useQuery({
    queryKey: ["channel", "feishu", "chats", botId],
    enabled: !!botId && enabled,
    queryFn: ({ signal }) =>
      api<FeishuKnownChat[]>(
        `${feishuPath}/bots/${botId}/chats`,
        undefined,
        "GET",
        signal,
      ),
    staleTime: 30_000,
  });
}

export function useFeishuBotTargets(
  botId: string | undefined,
  agentId: string | undefined,
  enabled: boolean,
) {
  return useQuery({
    queryKey: ["channel", "feishu", "targets", botId, agentId ?? ""],
    enabled: !!botId && !!agentId && enabled,
    queryFn: ({ signal }) => {
      const qs = agentId ? `?agentId=${encodeURIComponent(agentId)}` : "";
      return api<FeishuLeverTarget[]>(
        `${feishuPath}/bots/${botId}/targets${qs}`,
        undefined,
        "GET",
        signal,
      );
    },
    staleTime: 15_000,
  });
}

export const channelSummariesQueryKey = ["channels", "summary"] as const;

export function useChannelSummaries(enabled = true) {
  const host = useHost();
  return useQuery({
    queryKey: [...channelSummariesQueryKey, host.id],
    enabled,
    queryFn: ({ signal }) =>
      host.api<ChannelSummary[]>("/channels/summary", undefined, "GET", signal),
    staleTime: 15_000,
  });
}

export function channelSummaryByChannel(
  channel: string | undefined,
  summaries: readonly ChannelSummary[] | undefined,
): ChannelSummary | undefined {
  if (!channel || !summaries?.length) return undefined;
  return summaries.find(
    (s) =>
      s.channel === channel ||
      s.pluginId === channel ||
      (channel === "feishu" && s.pluginId === "lever.feishu"),
  );
}

const KNOWN_READONLY_BOT_CHANNELS = new Set([
  "feishu",
  "lever.feishu",
  "lever.telegram",
  "lever.slack",
  "lever.discord",
]);

export function isReadOnlyBotChannel(
  channel: string | undefined,
  summaries?: readonly ChannelSummary[],
): boolean {
  if (!channel) return false;
  if (KNOWN_READONLY_BOT_CHANNELS.has(channel)) return true;
  const found = channelSummaryByChannel(channel, summaries);
  return Boolean(found?.readOnly);
}

export function botChannelPath(pluginId: string) {
  return `/plugins/${encodeURIComponent(pluginId)}/bot-channel`;
}

export function botChannelQueryKey(pluginId: string) {
  return ["channel", "bot", pluginId] as const;
}

export function useBotChannel(
  pluginId: string,
  enabled: boolean,
  poll = false,
) {
  return useQuery({
    queryKey: botChannelQueryKey(pluginId),
    enabled: !!pluginId && enabled,
    queryFn: ({ signal }) =>
      api<BotChannelView>(botChannelPath(pluginId), undefined, "GET", signal),
    refetchInterval: (query) => {
      const view = query.state.data;
      if (!poll || !view?.enabled) return false;
      const bots = view.bots ?? [];
      if (bots.length === 0) return false;
      const pairing = bots.some((b) => !!b.pairCode || !!b.pairCandidate);
      return pairing ? 1500 : 5000;
    },
  });
}

export function useBotChannelChats(
  pluginId: string,
  botId: string | undefined,
  enabled: boolean,
) {
  return useQuery({
    queryKey: ["channel", "bot", pluginId, "chats", botId],
    enabled: !!pluginId && !!botId && enabled,
    queryFn: ({ signal }) =>
      api<BotKnownChat[]>(
        `${botChannelPath(pluginId)}/bots/${encodeURIComponent(botId!)}/chats`,
        undefined,
        "GET",
        signal,
      ),
    staleTime: 30_000,
  });
}

export function useBotChannelTargets(
  pluginId: string,
  botId: string | undefined,
  agentId: string | undefined,
  enabled: boolean,
) {
  return useQuery({
    queryKey: ["channel", "bot", pluginId, "targets", botId, agentId ?? ""],
    enabled: !!pluginId && !!botId && !!agentId && enabled,
    queryFn: ({ signal }) => {
      const qs = agentId ? `?agentId=${encodeURIComponent(agentId)}` : "";
      return api<FeishuLeverTarget[]>(
        `${botChannelPath(pluginId)}/bots/${encodeURIComponent(botId!)}/targets${qs}`,
        undefined,
        "GET",
        signal,
      );
    },
    staleTime: 15_000,
  });
}

export function channelSummarySignalState(
  summary: ChannelSummary,
):
  | "online"
  | "connecting"
  | "error"
  | "notConfigured"
  | "offline"
  | undefined {
  if (!summary.enabled) return undefined;
  if (!summary.configured) return "notConfigured";
  if (summary.connection === "online") return "online";
  if (summary.connection === "connecting") return "connecting";
  if (
    summary.connection === "error" ||
    summary.connection === "auth_failed" ||
    summary.connection === "conflict" ||
    summary.connection === "expired"
  ) {
    return "error";
  }
  return "offline";
}
