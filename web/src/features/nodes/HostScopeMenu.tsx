import { Laptop, Monitor, Server } from "lucide-react";
import { useTranslation } from "react-i18next";
import { LOCAL_HOST_ID, type HostRuntime } from "@/api/hostContext";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuCheckboxItem,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { cn } from "@/lib/utils";
import { hostDisplayName, type HostScopeController } from "./useHostScope";

export function HostIcon({
  host,
  className = "size-3 shrink-0",
}: {
  host: Pick<HostRuntime, "id" | "isRemote" | "node">;
  className?: string;
}) {
  if (!host.isRemote || host.id === LOCAL_HOST_ID) {
    return <Monitor className={className} aria-hidden="true" />;
  }
  const platform = (host.node?.platform ?? "").toLowerCase();
  if (platform === "linux") {
    return <Server className={className} aria-hidden="true" />;
  }
  return <Laptop className={className} aria-hidden="true" />;
}

export function HostBadge({
  host,
  className,
  showOffline = true,
}: {
  host: Pick<HostRuntime, "id" | "isRemote" | "node" | "capabilities"> &
    Partial<Pick<HostRuntime, "reconnecting" | "rttMs">>;
  className?: string;
  showOffline?: boolean;
}) {
  const { t } = useTranslation();
  const label = hostDisplayName(host, t);
  const reconnecting =
    host.isRemote && !host.capabilities.online && Boolean(host.reconnecting);
  const offline = host.isRemote && !host.capabilities.online && !reconnecting;
  const rttMs =
    host.isRemote && host.capabilities.online && typeof host.rttMs === "number" && host.rttMs > 0
      ? Math.round(host.rttMs)
      : undefined;
  const title = reconnecting
    ? `${label} · ${t("mcp.reconnecting")}`
    : offline
      ? `${label} · ${t("hub.device.status.offline")}`
      : rttMs !== undefined
        ? `${label} · ${rttMs}ms`
        : label;
  return (
    <span
      className={cn(
        "inline-flex max-w-44 shrink-0 items-center gap-1 rounded px-1.5 py-0.5 text-[11px] leading-none font-normal text-muted-foreground bg-muted/65",
        className,
      )}
      title={title}
    >
      <HostIcon host={host} className="size-3 shrink-0" />
      <span className="truncate">{label}</span>
      {showOffline && reconnecting && (
        <span className="shrink-0 opacity-75">· {t("mcp.reconnecting")}</span>
      )}
      {showOffline && offline && (
        <span className="shrink-0 opacity-75">
          · {t("hub.device.status.offline")}
        </span>
      )}
      {rttMs !== undefined && rttMs >= 500 && (
        <span className="shrink-0 tabular-nums opacity-75">· {rttMs}ms</span>
      )}
    </span>
  );
}

/**
 * Multi-select device scope section designed to live inside an existing
 * DropdownMenuContent (e.g. Agents sidebar sort/filter menu or standalone filter).
 */
export function HostScopeMenuItems({
  scope,
}: {
  scope: HostScopeController;
}) {
  const { t } = useTranslation();
  if (!scope.hasMultipleHosts) return null;
  const localHost = scope.hosts.find((host) => !host.isRemote);
  const localOnlyActive =
    localHost !== undefined &&
    scope.activeHosts.length === 1 &&
    scope.activeHosts[0].id === localHost.id;

  return (
    <>
      <DropdownMenuLabel className="flex items-center justify-between gap-2">
        <span>{t("hub.nav.devices")}</span>
        {scope.isFiltered && (
          <button
            type="button"
            className="text-[11px] font-normal text-muted-foreground hover:text-foreground"
            onClick={(event) => {
              event.preventDefault();
              event.stopPropagation();
              scope.selectAll();
            }}
          >
            {t("hub.devices.showAll")}
          </button>
        )}
      </DropdownMenuLabel>
      {scope.hosts.map((host) => {
        const name = hostDisplayName(host, t);
        const offline = host.isRemote && !host.capabilities.online;
        const checked = scope.isIncluded(host.id);
        return (
          <DropdownMenuCheckboxItem
            key={host.id}
            checked={checked}
            onSelect={(event) => event.preventDefault()}
            onCheckedChange={() => scope.toggleHost(host.id)}
          >
            <HostIcon host={host} className="size-3.5 shrink-0 text-muted-foreground" />
            <span className="max-w-44 truncate" title={name}>
              {name}
            </span>
            {offline && (
              <span className="ml-auto text-[11px] text-muted-foreground">
                {t("hub.device.status.offline")}
              </span>
            )}
          </DropdownMenuCheckboxItem>
        );
      })}
      {localHost && !localOnlyActive && (
        <>
          <DropdownMenuSeparator />
          <DropdownMenuItem
            onSelect={() => scope.selectOnly(localHost.id)}
          >
            <Monitor className="size-3.5 text-muted-foreground" />
            <span>{t("hub.devices.localOnly")}</span>
          </DropdownMenuItem>
        </>
      )}
    </>
  );
}

/**
 * Compact standalone icon-only multi-select device filter trigger,
 * reused in Works and Automations sidebar headers.
 */
export function HostScopeFilterControl({
  scope,
  className,
  align = "end",
}: {
  scope: HostScopeController;
  className?: string;
  align?: "start" | "center" | "end";
}) {
  const { t } = useTranslation();
  if (!scope.hasMultipleHosts) return null;

  const statusLabel = !scope.isFiltered
    ? t("hub.devices.filterAll")
    : scope.singleActiveHost
      ? hostDisplayName(scope.singleActiveHost, t)
      : scope.activeHosts.length === 0
        ? t("hub.devices.noneSelected")
        : t("hub.devices.selectedCount", {
            selected: scope.activeHosts.length,
            total: scope.hosts.length,
          });
  const filterLabel = t("hub.devices.filterAria");

  return (
    <DropdownMenu modal={false}>
      <DropdownMenuTrigger asChild>
        <Button
          type="button"
          variant="ghost"
          size="icon-sm"
          className={cn(
            "relative text-muted-foreground data-[filtered=true]:text-foreground",
            className,
          )}
          aria-label={filterLabel}
          aria-description={scope.isFiltered ? statusLabel : undefined}
          title={`${filterLabel} · ${statusLabel}`}
          data-filtered={scope.isFiltered}
        >
          <Laptop aria-hidden="true" />
          {scope.isFiltered && (
            <span
              aria-hidden="true"
              className="absolute end-0.5 top-0.5 size-1.5 rounded-full bg-foreground"
            />
          )}
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align={align} className="min-w-48">
        <HostScopeMenuItems scope={scope} />
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
