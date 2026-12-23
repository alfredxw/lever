import { useEffect, useId, useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import type { TFunction } from "i18next";
import { FolderOpen } from "lucide-react";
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

export type PackageAction =
  | { kind: "install" }
  | { kind: "market-install"; item: PluginCatalogItem }
  | { kind: "market-update"; plugin: Plugin; item: PluginCatalogItem }
  | { kind: "update"; plugin: Plugin; commit: string }
  | { kind: "select" | "rollback"; plugin: Plugin };

export function releaseLabel(release: PluginRelease) {
  return release.version + " · " + release.commit.slice(0, 8);
}

function entries(t: TFunction, manifest?: PluginManifest) {
  const items = new Map<string, string>();
  for (const item of manifest?.contributes.providers ?? []) {
    items.set(
      t("plugins.kind.providers") + " / " + item.id,
      [
        item.name,
        item.driver,
        item.command,
        ...(item.args ?? []).map((arg) => JSON.stringify(arg)),
      ]
        .filter(Boolean)
        .join(" · "),
    );
  }
  for (const item of manifest?.contributes.channels ?? []) {
    items.set(
      t("plugins.kind.channels") + " / " + item.id,
      [item.name, item.driver, item.command].filter(Boolean).join(" · "),
    );
  }
  for (const item of manifest?.contributes.eventSources ?? []) {
    items.set(
      t("plugins.kind.eventSources") + " / " + item.id,
      [item.name, item.driver, item.command].filter(Boolean).join(" · "),
    );
  }
  for (const item of manifest?.contributes.taskSources ?? []) {
    items.set(
      t("plugins.kind.taskSources") + " / " + item.id,
      [item.name, item.driver, item.command].filter(Boolean).join(" · "),
    );
  }
  for (const item of manifest?.contributes.resourceSources ?? []) {
    items.set(
      t("plugins.kind.resourceSources") + " / " + item.id,
      [item.name, item.driver, item.command].filter(Boolean).join(" · "),
    );
  }
  for (const item of manifest?.contributes.gitForges ?? []) {
    items.set(
      t("plugins.kind.gitForges") + " / " + item.id,
      [
        item.name,
        item.kind || "gitlab",
        item.driver,
        item.command,
        item.hosts?.length ? `hosts(${item.hosts.join(", ")})` : "",
      ]
        .filter(Boolean)
        .join(" · "),
    );
  }
  for (const item of manifest?.contributes.views ?? []) {
    items.set(
      t("plugins.kind.views") + " / " + item.id,
      [
        item.title,
        item.surface,
        item.entry,
        item.backend ? `${item.backend.driver}: ${item.backend.command}` : "",
        item.permissions?.length
          ? `permissions(${item.permissions.join(", ")})`
          : "",
        item.connectOrigins?.length
          ? `connect(${item.connectOrigins.join(", ")})`
          : "",
      ]
        .filter(Boolean)
        .join(" · "),
    );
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
  const before = entries(t, installed?.manifest);
  const after = entries(t, preview.manifest);
  const keys = [...new Set([...before.keys(), ...after.keys()])];
  const changes = keys.filter((key) => before.get(key) !== after.get(key));
  const runsLocalCommands = hasLocalExecutable(preview.manifest);
  const { source } = preview.release;
  return (
    <div className="grid gap-3 text-sm">
      <div>
        <div className="flex flex-wrap items-center gap-2">
          <strong>{preview.manifest.name}</strong>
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
        <div className="break-all text-muted-foreground">
          {preview.manifest.id}
        </div>
        {preview.manifest.description && <p>{preview.manifest.description}</p>}
      </div>
      {marketItem?.trust === "community" && (
        <p className="rounded-md border border-[color-mix(in_srgb,var(--status-attention)_28%,transparent)] bg-[color-mix(in_srgb,var(--status-attention)_8%,transparent)] px-3 py-2 text-xs text-foreground">
          {t("plugins.market.communityUnreviewedNotice")}
        </p>
      )}
      <div className="grid gap-1">
        <div className="break-all">
          {source.url}
          {source.path && " · " + source.path}
        </div>
        <div className="break-all text-muted-foreground">
          {source.ref} ·{" "}
          {installed?.current && releaseLabel(installed.current) + " → "}
          {releaseLabel(preview.release)}
        </div>
      </div>
      {changes.length ? (
        <ul className="grid gap-2">
          {changes.map((key) => (
            <li key={key} className="grid gap-0.5 break-words">
              <span>
                {t(
                  !after.has(key)
                    ? "plugins.removed"
                    : before.has(key)
                      ? "plugins.changed"
                      : "plugins.added",
                )}{" "}
                · {key}
              </span>
              {before.has(key) && (
                <del className="break-all text-xs text-muted-foreground">
                  {before.get(key)}
                </del>
              )}
              {after.has(key) && (
                <code className="break-all text-xs">{after.get(key)}</code>
              )}
            </li>
          ))}
        </ul>
      ) : (
        <p className="text-muted-foreground">{t("plugins.sameEntries")}</p>
      )}
      {runsLocalCommands && (
        <p className="rounded-md border border-border bg-muted/40 px-3 py-2 text-xs text-muted-foreground">
          {t("plugins.localExecutableNotice")}
        </p>
      )}
      {preview.blockers.length > 0 && (
        <ErrorNotice
          error={t("plugins.incompatible", {
            names: preview.blockers.join(", "),
          })}
        />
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
      <DialogContent className="max-h-[85dvh] overflow-y-auto">
        <DialogHeader>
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
          className="grid gap-4"
          onSubmit={(e) => {
            e.preventDefault();
            submit();
          }}
        >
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
              <ToggleGroupItem value="git">{t("plugins.git")}</ToggleGroupItem>
              <ToggleGroupItem value="local">
                {t("plugins.directory")}
              </ToggleGroupItem>
            </ToggleGroup>
          )}
          {rollback && installed?.current && installed.previous && (
            <p>
              {releaseLabel(installed.current)} →{" "}
              {releaseLabel(installed.previous)}
            </p>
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
            <p role="status">{t("plugins.preparingPreview")}</p>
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
          <DialogFooter>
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
