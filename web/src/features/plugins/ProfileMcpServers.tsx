import { useMemo } from "react";
import { useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { Compass, Globe, Monitor, Terminal } from "lucide-react";
import type { MCPServer, ProviderInfo } from "@/api/types.gen";
import { Badge } from "@/components/ui/badge";
import {
  Card,
  CardAction,
  CardContent,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { Switch } from "@/components/ui/switch";
import {
  CUA_DRIVER_MCP_ID,
  effectiveMcpServerStats,
  formatTokenCount,
  isBrowserCapabilityMcpId,
  isRemoteMcpTransport,
  isSystemCapabilityMcpId,
  mcpEndpointSummary,
  mcpFallbackDescriptionKey,
  mcpTransportBadge,
  planAgentMcpFootprint,
} from "./mcpPresets";
import { mcpServersQuery } from "./mcpQuery";

function runtimeHintKey(provider?: ProviderInfo): string | null {
  if (!provider) return null;
  if (!provider.capabilities.mcp) return "mcp.profile.hintUnsupported";
  switch (provider.type) {
    case "codex":
      return "mcp.profile.hintCodex";
    case "claude":
      return "mcp.profile.hintClaude";
    case "antigravity":
      return "mcp.profile.hintAntigravity";
    case "pi":
      return "mcp.profile.hintPi";
    default:
      return "mcp.profile.hintAcp";
  }
}

export function ProfileMcpServers({
  selectedIds,
  provider,
  disabled,
  variant = "card",
  sectionId,
  onChange,
}: {
  selectedIds: string[];
  provider?: ProviderInfo;
  disabled?: boolean;
  variant?: "card" | "sheet";
  sectionId?: string;
  onChange: (nextIds: string[]) => void;
}) {
  const { t } = useTranslation();
  const query = useQuery(mcpServersQuery);
  const servers = query.data ?? [];
  const selectedSet = useMemo(() => new Set(selectedIds), [selectedIds]);
  const mcpSupported = !provider || provider.capabilities.mcp;

  const systemServers = useMemo(
    () => servers.filter((srv) => isSystemCapabilityMcpId(srv.id)),
    [servers],
  );
  const externalServers = useMemo(
    () => servers.filter((srv) => !isSystemCapabilityMcpId(srv.id)),
    [servers],
  );

  const footprint = useMemo(
    () =>
      planAgentMcpFootprint(servers, selectedSet, {
        skills: provider?.capabilities.skills,
        nativeToolSearch: Boolean(provider?.capabilities?.mcpToolSearch),
      }),
    [servers, selectedSet, provider?.capabilities],
  );
  const estimatedTotalTokens = footprint.initialTokens;

  const hintKey = runtimeHintKey(provider);

  function toggleServer(serverId: string, enabled: boolean) {
    const next = enabled
      ? selectedSet.has(serverId)
        ? selectedIds
        : [...selectedIds, serverId]
      : selectedIds.filter((item) => item !== serverId);
    onChange(next);
  }

  function loadingBadge(srv: MCPServer) {
    if (srv.cuaCliPreferred && provider?.capabilities.skills) {
      return t("mcp.toolLoading.cliPreferred");
    }
    return footprint.deferredIds.has(srv.id)
      ? t("mcp.toolLoading.badgeOnDemand")
      : "";
  }

  function serverIcon(srv: MCPServer) {
    if (isBrowserCapabilityMcpId(srv.id)) {
      return <Compass className="size-3.5" />;
    }
    if (srv.id === CUA_DRIVER_MCP_ID) {
      return <Monitor className="size-3.5" />;
    }
    return isRemoteMcpTransport(srv.transport) ? (
      <Globe className="size-3.5" />
    ) : (
      <Terminal className="size-3.5" />
    );
  }

  function serverSubline(srv: MCPServer): { text: string; mono: boolean } {
    if (srv.description?.trim()) {
      return { text: srv.description.trim(), mono: false };
    }
    const fallbackKey = mcpFallbackDescriptionKey(srv.id);
    if (fallbackKey) {
      return { text: t(fallbackKey), mono: false };
    }
    return { text: mcpEndpointSummary(srv), mono: true };
  }

  const hasHostCapabilities = systemServers.length > 0;

  if (variant === "sheet") {
    const renderSheetServerRow = (srv: MCPServer, isHost: boolean) => {
      const isAllScope = srv.agentScope === "all";
      const checked = isAllScope
        ? srv.enabled && mcpSupported
        : selectedSet.has(srv.id);
      const stats = effectiveMcpServerStats(srv);
      const loading = checked && loadingBadge(srv);
      const sub = serverSubline(srv);
      return (
        <div key={srv.id} className="profile-mcp-row">
          <div className="profile-mcp-left">
            <span className="profile-mcp-icon">{serverIcon(srv)}</span>
            <div className="min-w-0 flex-1">
              <div className="flex flex-wrap items-center gap-1.5">
                <span className="text-[13px] font-medium">{srv.name}</span>
                <Badge
                  variant="secondary"
                  className="h-[18px] px-1.5 text-[10px]"
                >
                  {isHost
                    ? t("plugins.hostCapabilityPill")
                    : mcpTransportBadge(srv.transport)}
                </Badge>
                {isAllScope && srv.enabled && (
                  <Badge
                    variant="outline"
                    className="h-[18px] px-1.5 text-[10px] text-muted-foreground"
                  >
                    {t("mcp.profile.allAgentsBadge")}
                  </Badge>
                )}
                {loading && (
                  <Badge
                    variant="outline"
                    className="h-[18px] px-1.5 text-[10px] text-muted-foreground"
                  >
                    {loading}
                  </Badge>
                )}
                {!srv.enabled && (
                  <Badge
                    variant="outline"
                    className="h-[18px] px-1.5 text-[10px] text-muted-foreground"
                  >
                    {t("mcp.profile.globallyOff")}
                  </Badge>
                )}
              </div>
              <p
                className={
                  sub.mono
                    ? "mt-0.5 truncate font-mono text-[11px] text-muted-foreground"
                    : "mt-0.5 truncate text-[11.5px] text-muted-foreground"
                }
              >
                {sub.text}
              </p>
            </div>
          </div>
          <div className="flex shrink-0 items-center gap-3">
            {stats.known && (
              <span className="font-mono text-[11px] text-muted-foreground tabular-nums">
                {t("mcp.toolCountTokens", {
                  count: stats.enabledTools,
                  tokens: formatTokenCount(stats.effectiveTokens),
                })}
              </span>
            )}
            <Switch
              size="sm"
              aria-label={t("mcp.toggleServer", { name: srv.name })}
              title={
                isAllScope
                  ? t(
                      isHost
                        ? "mcp.profile.allAgentsHostHint"
                        : "mcp.profile.allAgentsMcpHint",
                    )
                  : undefined
              }
              checked={checked}
              disabled={disabled || !mcpSupported || isAllScope}
              onCheckedChange={(enabled) => toggleServer(srv.id, enabled)}
            />
          </div>
        </div>
      );
    };

    return (
      <section
        id={sectionId}
        className="profile-section"
        aria-labelledby={sectionId ? `${sectionId}-heading` : undefined}
      >
        <div className="profile-section-head">
          <div className="profile-section-title-group">
            <h3
              id={sectionId ? `${sectionId}-heading` : undefined}
              className="profile-section-title"
            >
              {t("profile.toolsAndMcp")}
            </h3>
            <span className="profile-section-sub">
              {t("profile.mcpSheetSub")}
            </span>
          </div>
          {footprint.rawTokens > 0 && (
            <span className="font-mono text-[11.5px] text-muted-foreground tabular-nums">
              {footprint.savedTokens > 0
                ? t("mcp.profile.totalTokensFolded", {
                    initial: formatTokenCount(footprint.initialTokens),
                    saved: formatTokenCount(footprint.savedTokens),
                  })
                : t("profile.mcpTokensEstimate", {
                    tokens: formatTokenCount(estimatedTotalTokens),
                  })}
            </span>
          )}
        </div>
        <div className="profile-panel panel-surface">
          {hasHostCapabilities && (
            <>
              <div className="border-b border-border/60 bg-muted/25 px-3.5 py-1.5 text-[11px] font-medium text-muted-foreground">
                {t("mcp.profile.groupHost")}
              </div>
              {systemServers.map((srv) => renderSheetServerRow(srv, true))}
            </>
          )}
          <div className="border-b border-border/60 bg-muted/25 px-3.5 py-1.5 text-[11px] font-medium text-muted-foreground">
            {t("mcp.profile.groupExternal")}
          </div>
          {query.isPending ? (
            <div className="profile-panel-block">
              <p className="text-xs text-muted-foreground">
                {t("common.loading")}
              </p>
            </div>
          ) : externalServers.length === 0 ? (
            <div className="profile-panel-block">
              <p className="text-xs text-muted-foreground">
                {t("mcp.profile.empty")}
              </p>
            </div>
          ) : (
            externalServers.map((srv) => renderSheetServerRow(srv, false))
          )}
          {hintKey && (
            <div className="profile-panel-foot">
              <p className="profile-note">{t(hintKey)}</p>
            </div>
          )}
        </div>
      </section>
    );
  }

  const renderCardServerRow = (srv: MCPServer, isHost: boolean) => {
    const isAllScope = srv.agentScope === "all";
    const checked = isAllScope
      ? srv.enabled && mcpSupported
      : selectedSet.has(srv.id);
    const stats = effectiveMcpServerStats(srv);
    const loading = checked && loadingBadge(srv);
    const sub = serverSubline(srv);
    return (
      <div
        key={srv.id}
        className="flex items-center justify-between gap-3 px-3 py-2.5"
      >
        <div className="flex min-w-0 flex-1 items-start gap-2.5">
          <span className="mt-0.5 shrink-0 text-muted-foreground">
            {serverIcon(srv)}
          </span>
          <div className="min-w-0 flex-1">
            <div className="flex flex-wrap items-center gap-1.5">
              <span className="text-[13px] font-medium">{srv.name}</span>
              <Badge variant="secondary" className="text-[10px]">
                {isHost
                  ? t("plugins.hostCapabilityPill")
                  : mcpTransportBadge(srv.transport)}
              </Badge>
              {isAllScope && srv.enabled && (
                <Badge
                  variant="outline"
                  className="text-[10px] text-muted-foreground"
                >
                  {t("mcp.profile.allAgentsBadge")}
                </Badge>
              )}
              {loading && (
                <Badge
                  variant="outline"
                  className="text-[10px] text-muted-foreground"
                >
                  {loading}
                </Badge>
              )}
              {!srv.enabled && (
                <Badge
                  variant="outline"
                  className="text-[10px] text-muted-foreground"
                >
                  {t("mcp.profile.globallyOff")}
                </Badge>
              )}
              {stats.known && (
                <span className="font-mono text-[11px] text-muted-foreground tabular-nums">
                  {t("mcp.toolCountTokens", {
                    count: stats.enabledTools,
                    tokens: formatTokenCount(stats.effectiveTokens),
                  })}
                </span>
              )}
            </div>
            <p
              className={
                sub.mono
                  ? "mt-0.5 truncate font-mono text-[11px] text-muted-foreground"
                  : "mt-0.5 truncate text-xs text-muted-foreground"
              }
            >
              {sub.text}
            </p>
          </div>
        </div>
        <Switch
          size="sm"
          aria-label={t("mcp.toggleServer", { name: srv.name })}
          title={
            isAllScope
              ? t(
                  isHost
                    ? "mcp.profile.allAgentsHostHint"
                    : "mcp.profile.allAgentsMcpHint",
                )
              : undefined
          }
          checked={checked}
          disabled={disabled || !mcpSupported || isAllScope}
          onCheckedChange={(enabled) => toggleServer(srv.id, enabled)}
        />
      </div>
    );
  };

  return (
    <Card className="profile-card profile-wide">
      <CardHeader>
        <CardTitle>{t("mcp.profile.title")}</CardTitle>
        {footprint.rawTokens > 0 && (
          <CardAction>
            <span className="font-mono text-xs text-muted-foreground tabular-nums">
              {footprint.savedTokens > 0
                ? t("mcp.profile.totalTokensFolded", {
                    initial: formatTokenCount(footprint.initialTokens),
                    saved: formatTokenCount(footprint.savedTokens),
                  })
                : t("mcp.profile.totalTokens", {
                    tokens: formatTokenCount(estimatedTotalTokens),
                  })}
            </span>
          </CardAction>
        )}
      </CardHeader>
      <CardContent className="flex flex-col gap-3">
        {hasHostCapabilities && (
          <div className="flex flex-col gap-1.5">
            <span className="text-[11px] font-medium text-muted-foreground">
              {t("mcp.profile.groupHost")}
            </span>
            <div className="divide-y divide-border overflow-hidden rounded-lg border border-border/70">
              {systemServers.map((srv) => renderCardServerRow(srv, true))}
            </div>
          </div>
        )}
        <div className="flex flex-col gap-1.5">
          <span className="text-[11px] font-medium text-muted-foreground">
            {t("mcp.profile.groupExternal")}
          </span>
          {query.isPending ? (
            <p className="text-xs text-muted-foreground">
              {t("common.loading")}
            </p>
          ) : externalServers.length === 0 ? (
            <p className="text-xs text-muted-foreground">
              {t("mcp.profile.empty")}
            </p>
          ) : (
            <div className="divide-y divide-border overflow-hidden rounded-lg border border-border/70">
              {externalServers.map((srv) => renderCardServerRow(srv, false))}
            </div>
          )}
        </div>
        {hintKey && (
          <p className="text-xs text-muted-foreground">{t(hintKey)}</p>
        )}
      </CardContent>
    </Card>
  );
}
