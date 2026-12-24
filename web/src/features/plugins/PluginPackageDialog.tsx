import { useEffect, useId, useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import type { TFunction } from "i18next";
import { cn } from "cn";
import {
  AlertTriangle,
  ArrowRight,
  Check,
  Folder,
  FolderGit2,
  FolderOpen,
  GitBranch,
  Loader2,
  Terminal,
} from "lucide-react";
import { isDesktopApp } from "@/api/desktop";
import { api } from "@/api/client";
import { Dialogs } from "@/api/desktop";
import type {
  Plugin,
  PluginCatalogItem,
  PluginManifest,
  PluginPreview,
  PluginPreviewInput,
  PluginRelease,
} from "@/api/types.gen";
import { ErrorNotice } from "@/components/common";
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
import { Field, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import {
  InputGroup,
  InputGroupAddon,
  InputGroupButton,
  InputGroupInput,
} from "@/components/ui/input-group";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { PLUGIN_KIND_META } from "./pluginGroups";
import { PLUGIN_KIND_ORDER, type PluginKindId } from "./pluginGroupsModel";

export type PackageAction =
  | { kind: "install" }
  | { kind: "market-install"; item: PluginCatalogItem }
  | { kind: "market-update"; plugin: Plugin; item: PluginCatalogItem }
  | { kind: "update"; plugin: Plugin; commit: string }
  | { kind: "select" | "rollback"; plugin: Plugin };

export function releaseLabel(release: PluginRelease) {
  return release.version + " · " + release.commit.slice(0, 8);
}

type CapabilityEntry = {
  key: string;
  kind: PluginKindId;
  id: string;
  name: string;
  subBadge?: string;
  driver?: string;
  command?: string;
  entry?: string;
  hosts: string[];
  permissions: string[];
  connectOrigins: string[];
  signature: string;
};

function collectCapabilities(t: TFunction, manifest?: PluginManifest) {
  const items = new Map<string, CapabilityEntry>();
  const add = (entry: Omit<CapabilityEntry, "key" | "signature"> & { rawSubBadge?: string }) => {
    const key = `${entry.kind}/${entry.id}`;
    const signature = [
      entry.name,
      entry.rawSubBadge ?? entry.subBadge ?? "",
      entry.entry ?? "",
      entry.driver ?? "",
      entry.command ?? "",
      entry.hosts.length ? `hosts(${entry.hosts.join(", ")})` : "",
      entry.permissions.length
        ? `permissions(${entry.permissions.join(", ")})`
        : "",
      entry.connectOrigins.length
        ? `connect(${entry.connectOrigins.join(", ")})`
        : "",
    ]
      .filter(Boolean)
      .join(" · ");
    items.set(key, {
      key,
      kind: entry.kind,
      id: entry.id,
      name: entry.name,
      subBadge: entry.subBadge,
      driver: entry.driver,
      command: entry.command,
      entry: entry.entry,
      hosts: entry.hosts,
      permissions: entry.permissions,
      connectOrigins: entry.connectOrigins,
      signature,
    });
  };

  for (const item of manifest?.contributes.channels ?? []) {
    add({
      kind: "channels",
      id: item.id,
      name: item.name,
      driver: item.driver,
      command: item.command,
      hosts: [],
      permissions: [],
      connectOrigins: [],
    });
  }
  for (const item of manifest?.contributes.views ?? []) {
    add({
      kind: "views",
      id: item.id,
      name: item.title,
      rawSubBadge: item.surface,
      subBadge: t(
        item.surface === "primary"
          ? "plugins.views.surface.primary"
          : "plugins.views.surface.workspaceTab",
      ),
      entry: item.entry,
      driver: item.backend?.driver,
      command: item.backend?.command,
      hosts: [],
      permissions: item.permissions ?? [],
      connectOrigins: item.connectOrigins ?? [],
    });
  }
  for (const item of manifest?.contributes.taskSources ?? []) {
    add({
      kind: "taskSources",
      id: item.id,
      name: item.name,
      driver: item.driver,
      command: item.command,
      hosts: [],
      permissions: [],
      connectOrigins: [],
    });
  }
  for (const item of manifest?.contributes.eventSources ?? []) {
    add({
      kind: "eventSources",
      id: item.id,
      name: item.name,
      driver: item.driver,
      command: item.command,
      hosts: [],
      permissions: [],
      connectOrigins: [],
    });
  }
  for (const item of manifest?.contributes.resourceSources ?? []) {
    add({
      kind: "resourceSources",
      id: item.id,
      name: item.name,
      driver: item.driver,
      command: item.command,
      hosts: [],
      permissions: [],
      connectOrigins: [],
    });
  }
  for (const item of manifest?.contributes.gitForges ?? []) {
    const forgeKind = item.kind || "gitlab";
    add({
      kind: "gitForges",
      id: item.id,
      name: item.name,
      rawSubBadge: forgeKind,
      subBadge: forgeKind,
      driver: item.driver,
      command: item.command,
      hosts: item.hosts ?? [],
      permissions: [],
      connectOrigins: [],
    });
  }
  for (const item of manifest?.contributes.providers ?? []) {
    const command = [
      item.command,
      ...(item.args ?? []).map((arg) => JSON.stringify(arg)),
    ]
      .filter(Boolean)
      .join(" ");
    add({
      kind: "providers",
      id: item.id,
      name: item.name,
      driver: item.driver,
      command,
      hosts: [],
      permissions: [],
      connectOrigins: [],
    });
  }
  return items;
}

function hasLocalExecutable(manifest?: PluginManifest) {
  const c = manifest?.contributes;
  if (!c) return false;
  return Boolean(
    c.providers?.some((item) => Boolean(item.command)) ||
      c.channels?.length ||
      c.eventSources?.length ||
      c.taskSources?.length ||
      c.resourceSources?.length ||
      c.gitForges?.length ||
      c.views?.some((item) => Boolean(item.backend?.command)),
  );
}

function MetaChipRow({ label, items }: { label: string; items: string[] }) {
  if (!items.length) return null;
  return (
    <div className="flex flex-wrap items-center gap-1 pt-0.5">
      <span className="mr-0.5 text-[11px] text-muted-foreground">{label}</span>
      {items.map((value) => (
        <code
          key={value}
          title={value}
          className="max-w-full truncate rounded border border-border/70 bg-muted/35 px-1.5 py-0.5 font-mono text-[10.5px] leading-tight text-foreground/85"
        >
          {value}
        </code>
      ))}
    </div>
  );
}

function CapabilityDetails({
  entry,
  muted,
}: {
  entry: CapabilityEntry;
  muted?: boolean;
}) {
  const { t } = useTranslation();
  const hasExecMeta = Boolean(entry.entry || entry.command || entry.driver);
  return (
    <div className={cn("flex min-w-0 flex-col gap-1.5", muted && "opacity-70")}>
      {hasExecMeta && (
        <div className="flex flex-wrap items-center gap-1.5">
          {entry.entry && (
            <code
              title={entry.entry}
              className="max-w-full truncate rounded bg-muted/65 px-1.5 py-0.5 font-mono text-[11px] text-foreground/85"
            >
              {entry.entry}
            </code>
          )}
          {entry.command && (
            <code
              title={entry.command}
              className="inline-flex max-w-full items-center gap-1 rounded bg-muted/65 px-1.5 py-0.5 font-mono text-[11px] text-foreground/85"
            >
              <Terminal
                className="size-3 shrink-0 text-muted-foreground"
                aria-hidden="true"
              />
              <span className="truncate">{entry.command}</span>
            </code>
          )}
          {entry.driver && (
            <span className="whitespace-nowrap font-mono text-[11px] text-muted-foreground/85">
              {entry.driver}
            </span>
          )}
        </div>
      )}
      <MetaChipRow label={t("plugins.review.hosts")} items={entry.hosts} />
      <MetaChipRow
        label={t("plugins.review.permissions")}
        items={entry.permissions}
      />
      <MetaChipRow
        label={t("plugins.review.connectOrigins")}
        items={entry.connectOrigins}
      />
    </div>
  );
}

function DiffBadge({ kind }: { kind: "added" | "changed" | "removed" }) {
  const { t } = useTranslation();
  return (
    <span
      className={cn(
        "inline-flex shrink-0 items-center rounded-full px-2 py-0.5 text-[10.5px] font-medium whitespace-nowrap",
        kind === "added" &&
          "bg-[color-mix(in_srgb,var(--status-positive)_12%,transparent)] text-[var(--status-positive)]",
        kind === "changed" &&
          "bg-[color-mix(in_srgb,var(--status-attention)_14%,transparent)] text-[var(--status-attention)]",
        kind === "removed" && "bg-destructive/10 text-destructive",
      )}
    >
      {t(
        kind === "added"
          ? "plugins.added"
          : kind === "changed"
            ? "plugins.changed"
            : "plugins.removed",
      )}
    </span>
  );
}

function PackageReview({
  preview,
  installed,
  marketItem,
}: {
  preview: PluginPreview;
  installed?: Plugin;
  marketItem?: PluginCatalogItem;
}) {
  const { t } = useTranslation();
  const isUpdate = Boolean(installed);
  const before = collectCapabilities(t, installed?.manifest);
  const after = collectCapabilities(t, preview.manifest);
  const runsLocalCommands = hasLocalExecutable(preview.manifest);
  const { source } = preview.release;

  const groupedCapabilities = PLUGIN_KIND_ORDER.map((kind) => ({
    kind,
    meta: PLUGIN_KIND_META[kind],
    items: [...after.values()].filter((item) => item.kind === kind),
  })).filter((group) => group.items.length > 0);

  const allKeys = [...new Set([...before.keys(), ...after.keys()])];
  const changes = allKeys
    .filter((key) => before.get(key)?.signature !== after.get(key)?.signature)
    .map((key) => {
      const prev = before.get(key);
      const next = after.get(key);
      const refEntry = (next ?? prev)!;
      const diffKind: "added" | "changed" | "removed" = !next
        ? "removed"
        : prev
          ? "changed"
          : "added";
      return { key, diffKind, prev, next, entry: refEntry };
    })
    .sort(
      (a, b) =>
        PLUGIN_KIND_ORDER.indexOf(a.entry.kind) -
        PLUGIN_KIND_ORDER.indexOf(b.entry.kind),
    );

  const totalCapabilities = after.size;

  return (
    <div className="grid min-w-0 gap-3 text-sm">
      <section className="overflow-hidden rounded-xl border border-border/80 bg-muted/25">
        <div className="px-3.5 py-3">
          <div className="flex items-start justify-between gap-3">
            <div className="min-w-0">
              <div className="flex flex-wrap items-center gap-1.5">
                <strong className="text-[15px] leading-snug font-semibold text-foreground">
                  {preview.manifest.name}
                </strong>
                {marketItem && (
                  <span className="plugin-origin-pill">
                    {marketItem.trust === "official"
                      ? t("plugins.market.trustOfficial")
                      : marketItem.trust === "community"
                        ? t("plugins.market.trustCommunity")
                        : marketItem.sourceName}
                  </span>
                )}
              </div>
              <div
                title={preview.manifest.id}
                className="mt-0.5 truncate font-mono text-[11.5px] text-muted-foreground"
              >
                {preview.manifest.id}
              </div>
            </div>
            <span className="shrink-0 rounded-md border border-border/75 bg-background px-2 py-0.5 font-mono text-[11px] font-medium text-foreground/85 tabular-nums whitespace-nowrap">
              {releaseLabel(preview.release)}
            </span>
          </div>
          {preview.manifest.description && (
            <p className="mt-2 text-xs leading-relaxed text-foreground/80">
              {preview.manifest.description}
            </p>
          )}
        </div>

        <div className="flex flex-col gap-1.5 border-t border-border/60 bg-background/60 px-3.5 py-2 text-[11.5px] text-muted-foreground">
          <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1">
            <span className="flex min-w-0 flex-1 items-center gap-1.5">
              <FolderGit2
                className="size-3.5 shrink-0 text-muted-foreground/80"
                aria-hidden="true"
              />
              <span
                title={source.url}
                className="min-w-0 truncate font-mono text-foreground/85"
              >
                {source.url}
              </span>
            </span>
            <div className="flex shrink-0 flex-wrap items-center gap-1.5">
              {source.ref && (
                <span className="inline-flex items-center gap-1 rounded border border-border/70 bg-muted/40 px-1.5 py-0.5 font-mono text-[10.5px] text-foreground/80 whitespace-nowrap">
                  <GitBranch className="size-2.5 shrink-0" aria-hidden="true" />
                  {source.ref}
                </span>
              )}
              {source.path && (
                <span className="inline-flex items-center gap-1 rounded border border-border/70 bg-muted/40 px-1.5 py-0.5 font-mono text-[10.5px] text-foreground/80 whitespace-nowrap">
                  <Folder className="size-2.5 shrink-0" aria-hidden="true" />
                  {source.path}
                </span>
              )}
            </div>
          </div>
          {installed?.current && (
            <div className="flex flex-wrap items-center gap-1.5 font-mono text-[11px] text-muted-foreground tabular-nums">
              <span>{releaseLabel(installed.current)}</span>
              <ArrowRight className="size-3 shrink-0" aria-hidden="true" />
              <span className="font-medium text-foreground">
                {releaseLabel(preview.release)}
              </span>
            </div>
          )}
        </div>
      </section>

      {preview.blockers.length > 0 && (
        <ErrorNotice
          error={t("plugins.incompatible", {
            names: preview.blockers.join(", "),
          })}
        />
      )}

      {marketItem?.trust === "community" && (
        <div className="flex items-start gap-2 rounded-lg border border-[color-mix(in_srgb,var(--status-attention)_28%,transparent)] bg-[color-mix(in_srgb,var(--status-attention)_8%,transparent)] px-3 py-2.5 text-xs leading-relaxed text-foreground">
          <AlertTriangle
            className="mt-0.5 size-3.5 shrink-0 text-[var(--status-attention)]"
            aria-hidden="true"
          />
          <span>{t("plugins.market.communityUnreviewedNotice")}</span>
        </div>
      )}

      <section className="overflow-hidden rounded-xl border border-border/80 bg-background">
        <div className="flex items-center justify-between gap-2 border-b border-border/70 bg-muted/30 px-3.5 py-2">
          <span className="text-xs font-medium text-foreground">
            {t(
              isUpdate
                ? "plugins.review.changes"
                : "plugins.review.capabilities",
            )}
          </span>
          {(isUpdate ? changes.length : totalCapabilities) > 0 && (
            <span className="text-[11px] font-medium text-muted-foreground tabular-nums">
              {t("plugins.review.itemCount", {
                count: isUpdate ? changes.length : totalCapabilities,
              })}
            </span>
          )}
        </div>

        {isUpdate ? (
          changes.length > 0 ? (
            <ul className="divide-y divide-border/60">
              {changes.map(({ key, diffKind, prev, next, entry }) => {
                const KindIcon = PLUGIN_KIND_META[entry.kind].icon;
                return (
                  <li key={key} className="flex flex-col gap-2 px-3.5 py-2.5">
                    <div className="flex flex-wrap items-center justify-between gap-x-2 gap-y-1">
                      <div className="flex min-w-0 flex-wrap items-center gap-1.5">
                        <KindIcon
                          className="size-3.5 shrink-0 text-muted-foreground"
                          aria-hidden="true"
                        />
                        <span
                          className={cn(
                            "text-[13px] font-medium text-foreground",
                            diffKind === "removed" &&
                              "line-through text-muted-foreground",
                          )}
                        >
                          {entry.name}
                        </span>
                        {entry.subBadge && (
                          <Badge
                            variant="secondary"
                            className="h-[18px] px-1.5 text-[10.5px] font-normal"
                          >
                            {entry.subBadge}
                          </Badge>
                        )}
                        <span className="text-[11px] text-muted-foreground">
                          {t(PLUGIN_KIND_META[entry.kind].label)}
                        </span>
                      </div>
                      <div className="flex shrink-0 items-center gap-1.5">
                        <code className="font-mono text-[11px] text-muted-foreground">
                          {entry.id}
                        </code>
                        <DiffBadge kind={diffKind} />
                      </div>
                    </div>
                    {next && <CapabilityDetails entry={next} />}
                    {!next && prev && <CapabilityDetails entry={prev} muted />}
                    {prev && next && (
                      <div className="rounded-md bg-muted/40 px-2.5 py-1.5 text-[11px] leading-relaxed text-muted-foreground">
                        <span className="mr-1.5 font-medium">
                          {t("plugins.review.previous")}:
                        </span>
                        <del className="break-words font-mono text-[10.5px]">
                          {prev.signature}
                        </del>
                      </div>
                    )}
                  </li>
                );
              })}
            </ul>
          ) : (
            <div className="flex items-center gap-2 px-3.5 py-3 text-xs text-muted-foreground">
              <Check
                className="size-3.5 shrink-0 text-[var(--status-positive)]"
                aria-hidden="true"
              />
              <span>{t("plugins.sameEntries")}</span>
            </div>
          )
        ) : groupedCapabilities.length > 0 ? (
          <div>
            {groupedCapabilities.map((group, groupIndex) => {
              const GroupIcon = group.meta.icon;
              return (
                <div
                  key={group.kind}
                  className={cn(groupIndex > 0 && "border-t border-border/70")}
                >
                  <div className="flex items-center justify-between gap-2 border-b border-border/50 bg-muted/15 px-3.5 py-1.5">
                    <span className="flex items-center gap-1.5 text-[11px] font-medium text-muted-foreground">
                      <GroupIcon
                        className="size-3.5 shrink-0 text-muted-foreground/85"
                        aria-hidden="true"
                      />
                      {t(group.meta.label)}
                    </span>
                    {group.items.length > 1 && (
                      <span className="text-[11px] text-muted-foreground/75 tabular-nums">
                        {group.items.length}
                      </span>
                    )}
                  </div>
                  <ul className="divide-y divide-border/50">
                    {group.items.map((item) => (
                      <li
                        key={item.key}
                        className="flex flex-col gap-1.5 px-3.5 py-2.5"
                      >
                        <div className="flex flex-wrap items-center justify-between gap-x-2 gap-y-1">
                          <div className="flex min-w-0 flex-wrap items-center gap-1.5">
                            <span className="text-[13px] font-medium text-foreground">
                              {item.name}
                            </span>
                            {item.subBadge && (
                              <Badge
                                variant="secondary"
                                className="h-[18px] px-1.5 text-[10.5px] font-normal"
                              >
                                {item.subBadge}
                              </Badge>
                            )}
                          </div>
                          <code className="shrink-0 font-mono text-[11px] text-muted-foreground">
                            {item.id}
                          </code>
                        </div>
                        <CapabilityDetails entry={item} />
                      </li>
                    ))}
                  </ul>
                </div>
              );
            })}
          </div>
        ) : (
          <p className="px-3.5 py-3 text-xs text-muted-foreground">
            {t("plugins.review.noCapabilities")}
          </p>
        )}
      </section>

      {runsLocalCommands && (
        <div className="flex items-start gap-2 rounded-lg border border-border/75 bg-muted/35 px-3 py-2.5 text-xs leading-relaxed text-muted-foreground">
          <Terminal
            className="mt-0.5 size-3.5 shrink-0 text-muted-foreground/85"
            aria-hidden="true"
          />
          <span>{t("plugins.localExecutableNotice")}</span>
        </div>
      )}
    </div>
  );
}

export function PluginPackageDialog({
  action,
  onClose,
  onSaved,
  onAddSource,
}: {
  action: PackageAction;
  onClose: () => void;
  onSaved: (p: Plugin) => void;
  onAddSource?: () => void;
}) {
  const { t } = useTranslation();
  const instance = useId();
  const installed =
    action.kind === "install" || action.kind === "market-install"
      ? undefined
      : action.plugin;
  const marketItem =
    action.kind === "market-install" || action.kind === "market-update"
      ? action.item
      : undefined;
  const [origin, setOrigin] = useState("git");
  const [url, setURL] = useState(
    marketItem?.repoUrl ?? installed?.current?.source.url ?? "",
  );
  const [ref, setRef] = useState(
    marketItem?.ref ?? installed?.current?.source.ref ?? "",
  );
  const [path, setPath] = useState(
    marketItem?.path ?? installed?.current?.source.path ?? "",
  );
  const [directory, setDirectory] = useState("");
  const [request, setRequest] = useState<PluginPreviewInput | null>(() => {
    if (action.kind === "update") {
      return { commit: action.commit, revision: action.plugin.revision };
    }
    if (action.kind === "market-install") {
      return {
        url: action.item.repoUrl,
        ref: action.item.ref || undefined,
        path: action.item.path || undefined,
      };
    }
    if (action.kind === "market-update") {
      return action.item.commit &&
        action.plugin.current?.source.kind === "branch"
        ? { commit: action.item.commit, revision: action.plugin.revision }
        : {
            ref: action.item.ref || action.plugin.current?.source.ref || "",
            revision: action.plugin.revision,
          };
    }
    return null;
  });
  const preview = useQuery({
    queryKey: ["plugin-preview", instance, installed?.id, request],
    enabled: !!request,
    queryFn: ({ signal }) =>
      api<PluginPreview>(
        installed
          ? "/plugins/" + installed.id + "/preview"
          : "/plugins/preview",
        request,
        "POST",
        signal,
      ),
    gcTime: 0,
    staleTime: "static",
    retry: false,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
  });
  const previewID = preview.data?.id;
  useEffect(
    () => () => {
      if (previewID)
        void api("/plugin-previews/" + previewID, {}, "DELETE").catch(() => {});
    },
    [previewID],
  );

  const save = useMutation({
    mutationFn: () => {
      if (action.kind === "rollback")
        return api<Plugin>("/plugins/" + action.plugin.id + "/rollback", {
          revision: action.plugin.revision,
        });
      if (origin === "local")
        return api<Plugin>("/plugins", { directory: directory.trim() });
      return api<Plugin>("/plugin-previews/" + previewID + "/apply", {});
    },
    onSuccess: onSaved,
  });
  const pick = useMutation({
    mutationFn: () => Dialogs.pickDirectories(directory, false),
    onSuccess: (paths) => {
      if (paths[0]) setDirectory(paths[0]);
    },
  });
  const rollback = action.kind === "rollback";
  const local = origin === "local";
  const reviewing = !!request;
  const submit = () => {
    if (rollback || local || preview.data) {
      save.mutate();
      return;
    }
    if (preview.isError && request) {
      void preview.refetch();
      return;
    }
    setRequest(
      installed
        ? { ref: ref.trim(), revision: installed.revision }
        : { url: url.trim(), ref: ref.trim(), path: path.trim() },
    );
  };
  const title = rollback
    ? "plugins.rollback"
    : action.kind === "install" || action.kind === "market-install"
      ? "plugins.install"
      : "plugins.reviewUpdate";
  const unavailable = reviewing
    ? preview.isFetching ||
      (!preview.data && !preview.isError) ||
      !!preview.data?.blockers.length
    : local
      ? !directory.trim()
      : !url.trim();
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !save.isPending) onClose();
      }}
    >
      <DialogContent
        className={cn(
          "flex max-h-[min(86dvh,760px)] flex-col gap-0 overflow-hidden p-4",
          reviewing && preview.data ? "sm:max-w-[580px]" : "sm:max-w-[520px]",
        )}
      >
        <DialogHeader className="shrink-0 pr-8 pb-3.5">
          <DialogTitle>{t(title)}</DialogTitle>
          <DialogDescription>
            {t(
              rollback
                ? "plugins.rollbackHint"
                : local
                  ? "plugins.installHint"
                  : "plugins.gitHint",
            )}
          </DialogDescription>
        </DialogHeader>
        <form
          className="flex min-h-0 flex-1 flex-col"
          onSubmit={(e) => {
            e.preventDefault();
            submit();
          }}
        >
          <div
            className={cn(
              "min-h-0 min-w-0 flex-1 overflow-x-hidden overflow-y-auto",
              reviewing && preview.data
                ? "-mx-4 border-t border-border/60 px-4 pt-3.5"
                : "-mx-1 px-1 py-0.5",
            )}
          >
            <div className="grid min-w-0 grid-cols-1 gap-3.5 pb-4">
              {action.kind === "install" && !reviewing && (
                <ToggleGroup
                  type="single"
                  variant="segmented"
                  value={origin}
                  aria-label={t("plugins.filterOrigin")}
                  onValueChange={(v) => {
                    if (v) {
                      setOrigin(v);
                      save.reset();
                    }
                  }}
                >
                  <ToggleGroupItem value="git">
                    {t("plugins.git")}
                  </ToggleGroupItem>
                  <ToggleGroupItem value="local">
                    {t("plugins.directory")}
                  </ToggleGroupItem>
                </ToggleGroup>
              )}
              {rollback && installed?.current && installed.previous && (
                <div className="flex flex-wrap items-center gap-2 rounded-xl border border-border/80 bg-muted/25 px-3.5 py-2.5 font-mono text-xs text-muted-foreground tabular-nums">
                  <span>{releaseLabel(installed.current)}</span>
                  <ArrowRight className="size-3.5 shrink-0" aria-hidden="true" />
                  <span className="font-medium text-foreground">
                    {releaseLabel(installed.previous)}
                  </span>
                </div>
              )}
              {local && (
                <Field>
                  <FieldLabel htmlFor={instance + "dir"}>
                    {t("plugins.directory")}
                  </FieldLabel>
                  <InputGroup>
                    <InputGroupInput
                      id={instance + "dir"}
                      required
                      value={directory}
                      disabled={save.isPending}
                      onChange={(e) => setDirectory(e.target.value)}
                    />
                    {isDesktopApp() && (
                      <InputGroupAddon align="inline-end">
                        <InputGroupButton
                          type="button"
                          size="icon-sm"
                          aria-label={t("plugins.chooseDirectory")}
                          onClick={() => pick.mutate()}
                          disabled={pick.isPending || save.isPending}
                        >
                          <FolderOpen />
                        </InputGroupButton>
                      </InputGroupAddon>
                    )}
                  </InputGroup>
                </Field>
              )}
              {!local && !rollback && !reviewing && (
                <>
                  <Field>
                    <FieldLabel htmlFor={instance + "url"}>
                      {t("plugins.repository")}
                    </FieldLabel>
                    <Input
                      id={instance + "url"}
                      required
                      readOnly={!!installed}
                      placeholder="https://… / git@…"
                      value={url}
                      onChange={(e) => setURL(e.target.value)}
                    />
                  </Field>
                  {(!installed || path) && (
                    <Field>
                      <FieldLabel htmlFor={instance + "path"}>
                        {t("plugins.subdir")}
                      </FieldLabel>
                      <Input
                        id={instance + "path"}
                        readOnly={!!installed}
                        placeholder={t("plugins.repoRoot")}
                        value={path}
                        onChange={(e) => setPath(e.target.value)}
                      />
                    </Field>
                  )}
                  <Field>
                    <FieldLabel htmlFor={instance + "ref"}>
                      {t("plugins.ref")}
                    </FieldLabel>
                    <Input
                      id={instance + "ref"}
                      required={!!installed}
                      placeholder={t("plugins.defaultBranch")}
                      value={ref}
                      onChange={(e) => setRef(e.target.value)}
                    />
                  </Field>
                </>
              )}
              {reviewing && preview.isFetching && (
                <div
                  role="status"
                  className="flex items-center gap-2 rounded-xl border border-border/75 bg-muted/25 px-3.5 py-4 text-xs text-muted-foreground"
                >
                  <Loader2
                    className="size-3.5 shrink-0 animate-spin"
                    aria-hidden="true"
                  />
                  <span>{t("plugins.preparingPreview")}</span>
                </div>
              )}
              {preview.data && (
                <PackageReview
                  preview={preview.data}
                  installed={installed}
                  marketItem={marketItem}
                />
              )}
              {(preview.error || save.error || pick.error) && (
                <ErrorNotice
                  error={save.error ?? preview.error ?? pick.error}
                  retry={
                    save.isError && previewID
                      ? () => {
                          save.reset();
                          void preview.refetch();
                        }
                      : undefined
                  }
                />
              )}
            </div>
          </div>
          <DialogFooter className="mt-0 shrink-0 sm:flex-wrap sm:items-center">
            {action.kind === "install" && !reviewing && onAddSource && (
              <Button
                type="button"
                variant="ghost"
                className="sm:me-auto"
                disabled={save.isPending}
                onClick={onAddSource}
              >
                {t("plugins.sources.switchToAddSource")}
              </Button>
            )}
            <Button
              type="button"
              variant="outline"
              disabled={save.isPending}
              onClick={onClose}
            >
              {t("common.cancel")}
            </Button>
            {reviewing &&
              action.kind !== "update" &&
              action.kind !== "market-install" &&
              action.kind !== "market-update" && (
                <Button
                  type="button"
                  variant="outline"
                  disabled={save.isPending}
                  onClick={() => {
                    setRequest(null);
                    save.reset();
                  }}
                >
                  {t("plugins.editSource")}
                </Button>
              )}
            <Button
              type="submit"
              disabled={save.isPending || (!rollback && unavailable)}
            >
              {t(
                rollback
                  ? "plugins.rollback"
                  : preview.data
                    ? installed
                      ? "plugins.applyUpdate"
                      : "plugins.install"
                    : local
                      ? "plugins.install"
                      : "plugins.preview",
              )}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
