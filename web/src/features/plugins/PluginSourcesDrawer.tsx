import { useId, useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { Dialog as DialogPrimitive } from "radix-ui";
import {
  GitBranch,
  Globe,
  KeyRound,
  Lock,
  Plus,
  RefreshCw,
  ShieldCheck,
  Trash2,
  X,
} from "lucide-react";
import { toast } from "sonner";
import { api } from "@/api/client";
import type {
  PluginMarketSettings,
  PluginSource,
  PluginSourceUpdateInput,
} from "@/api/types.gen";
import { Button } from "@/components/ui/button";
import { Switch } from "@/components/ui/switch";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { pluginSourceDisplayName } from "./PluginSourceDialog";

const syncIntervals: PluginMarketSettings["syncInterval"][] = [
  "1h",
  "6h",
  "24h",
  "manual",
];

function formatRelativeTime(iso: string | undefined, locale: string, t: ReturnType<typeof useTranslation>["t"]) {
  if (!iso) return t("plugins.sources.neverSynced");
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return t("plugins.sources.neverSynced");
  const diffSec = Math.max(0, Math.round((Date.now() - date.getTime()) / 1000));
  if (diffSec < 60) return t("plugins.sources.syncedJustNow");
  const rtf = new Intl.RelativeTimeFormat(locale, { numeric: "auto" });
  if (diffSec < 3600) return rtf.format(-Math.round(diffSec / 60), "minute");
  if (diffSec < 86400) return rtf.format(-Math.round(diffSec / 3600), "hour");
  return rtf.format(-Math.round(diffSec / 86400), "day");
}

export function SourceKindIcon({
  kind,
  className = "size-4",
}: {
  kind: PluginSource["kind"];
  className?: string;
}) {
  if (kind === "official") return <ShieldCheck className={className} aria-hidden="true" />;
  if (kind === "git") return <GitBranch className={className} aria-hidden="true" />;
  return <Globe className={className} aria-hidden="true" />;
}

export function sourceStatusTone(
  source: PluginSource,
): "positive" | "attention" | "error" | "muted" {
  if (!source.enabled) return "muted";
  if (source.lastError) {
    if (
      source.errorKind === "rate_limit" ||
      (source.builtin && source.errorKind !== "invalid")
    ) {
      return "attention";
    }
    return "error";
  }
  return "positive";
}

export function PluginSourcesDrawer({
  open,
  sources,
  settings,
  onClose,
  onChanged,
  onAddSource,
  onConfigureToken,
}: {
  open: boolean;
  sources: PluginSource[];
  settings: PluginMarketSettings;
  onClose: () => void;
  onChanged: () => void;
  onAddSource: () => void;
  onConfigureToken: (source: PluginSource) => void;
}) {
  const { t, i18n } = useTranslation();
  const mirrorLabel = useId();
  const intervalLabel = useId();
  const [confirmRemoveId, setConfirmRemoveId] = useState<string | null>(null);

  const toggleSource = useMutation({
    mutationFn: ({
      id,
      payload,
    }: {
      id: string;
      payload: PluginSourceUpdateInput;
    }) => api<PluginSource>(`/plugin-sources/${id}`, payload, "PUT"),
    onSuccess: () => onChanged(),
    onError: (err) => toast.error(err.message),
  });

  const refreshSource = useMutation({
    mutationFn: (id: string) =>
      api<PluginSource>(`/plugin-sources/${id}/refresh`, {}, "POST"),
    onSuccess: (updated) => {
      onChanged();
      const name = pluginSourceDisplayName(updated, t);
      if (updated.lastError) {
        toast.warning(
          t("plugins.sources.refreshCached", {
            name,
            error: updated.lastError,
          }),
        );
      } else {
        toast.success(t("plugins.sources.refreshed", { name }));
      }
    },
    onError: (err) => toast.error(err.message),
  });

  const removeSource = useMutation({
    mutationFn: (id: string) =>
      api<{ deleted: boolean }>(`/plugin-sources/${id}`, {}, "DELETE"),
    onSuccess: () => {
      setConfirmRemoveId(null);
      onChanged();
      toast.success(t("plugins.sources.removed"));
    },
    onError: (err) => toast.error(err.message),
  });

  const saveSettings = useMutation({
    mutationFn: (next: PluginMarketSettings) =>
      api<PluginMarketSettings>("/plugin-market-settings", next, "PUT"),
    onSuccess: () => onChanged(),
    onError: (err) => toast.error(err.message),
  });

  const customSources = sources.filter((s) => !s.builtin);
  const builtinSources = sources.filter((s) => s.builtin);

  const renderSourceRow = (source: PluginSource) => {
    const tone = sourceStatusTone(source);
    const displayName = pluginSourceDisplayName(source, t);
    const isRefreshing =
      refreshSource.isPending && refreshSource.variables === source.id;
    const authText =
      source.authMode === "git"
        ? t("plugins.sources.authGit")
        : source.hasToken
          ? t("plugins.sources.authTokenConfigured")
          : source.authMode === "optional-token"
            ? t("plugins.sources.authOptionalToken")
            : t("plugins.sources.authPublic");

    return (
      <div
        key={source.id}
        className="plugin-source-row"
        data-enabled={source.enabled}
      >
        <div className="plugin-source-row-top">
          <span className="plugin-source-icon" data-tone={tone}>
            <SourceKindIcon kind={source.kind} />
          </span>
          <div className="min-w-0 flex-1">
            <div className="flex flex-wrap items-center gap-1.5">
              <span className="text-[13.5px] font-semibold text-foreground">
                {displayName}
              </span>
              <span className="plugin-origin-pill">
                {t(`plugins.sources.kind.${source.kind}`)}
              </span>
              {source.signedState === "verified" && (
                <span className="plugins-pill" data-tone="positive">
                  <ShieldCheck className="size-2.5" aria-hidden="true" />
                  {t("plugins.sources.verified")}
                </span>
              )}
              {source.hasToken && (
                <span className="plugin-origin-pill">
                  <Lock className="size-2.5" aria-hidden="true" />
                  Token
                </span>
              )}
            </div>
            <p className="plugin-source-spec">
              {source.spec}
              {source.ref ? ` · ${source.ref}` : ""}
            </p>
            <div className="mt-1 flex flex-wrap items-center gap-x-2 gap-y-0.5 text-[11.5px] text-muted-foreground tabular-nums">
              <span className="inline-flex items-center gap-1.5">
                <span
                  className="plugins-status-dot"
                  data-tone={tone}
                  aria-hidden="true"
                />
                {!source.enabled
                  ? t("plugins.off")
                  : source.lastError
                    ? t(
                        source.errorKind === "rate_limit"
                          ? "plugins.sources.statusRateLimited"
                          : "plugins.sources.statusCachedError",
                      )
                    : t("plugins.sources.statusOk")}
              </span>
              <span aria-hidden="true">·</span>
              <span>
                {t("plugins.sources.pluginCount", {
                  count: source.pluginCount,
                })}
              </span>
              <span aria-hidden="true">·</span>
              <span>
                {formatRelativeTime(
                  source.lastSyncedAt,
                  i18n.resolvedLanguage ?? i18n.language,
                  t,
                )}
              </span>
              <span aria-hidden="true">·</span>
              <span>{authText}</span>
            </div>
          </div>

          <div className="flex shrink-0 items-center gap-1">
            <Button
              variant="ghost"
              size="icon-sm"
              aria-label={t("plugins.sources.refreshOne", {
                name: displayName,
              })}
              title={t("plugins.sources.refreshOne", { name: displayName })}
              disabled={isRefreshing}
              onClick={() => refreshSource.mutate(source.id)}
            >
              <RefreshCw className={isRefreshing ? "animate-spin" : undefined} />
            </Button>
            {(source.kind === "https" || source.kind === "github-topic") && (
              <Button
                variant="ghost"
                size="xs"
                onClick={() => onConfigureToken(source)}
              >
                <KeyRound data-icon="inline-start" />
                {source.hasToken
                  ? t("plugins.sources.updateToken")
                  : t("plugins.sources.setToken")}
              </Button>
            )}
            {!source.builtin &&
              (confirmRemoveId === source.id ? (
                <Button
                  variant="destructive"
                  size="xs"
                  disabled={removeSource.isPending}
                  onClick={() => removeSource.mutate(source.id)}
                >
                  {t("plugins.sources.confirmRemove")}
                </Button>
              ) : (
                <Button
                  variant="ghost"
                  size="icon-sm"
                  className="text-muted-foreground hover:text-destructive"
                  aria-label={t("plugins.sources.removeOne", {
                    name: displayName,
                  })}
                  title={t("plugins.sources.removeOne", { name: displayName })}
                  onClick={() => setConfirmRemoveId(source.id)}
                >
                  <Trash2 />
                </Button>
              ))}
            <Switch
              size="sm"
              aria-label={t("plugins.sources.toggleSource", {
                name: displayName,
              })}
              checked={source.enabled}
              disabled={toggleSource.isPending}
              onCheckedChange={(enabled) =>
                toggleSource.mutate({ id: source.id, payload: { enabled } })
              }
            />
          </div>
        </div>

        {source.enabled && source.lastError && (
          <div
            className="plugin-source-alert"
            data-tone={tone === "error" ? "error" : "attention"}
          >
            <span className="min-w-0 flex-1 break-words">
              {source.lastError}
            </span>
            {source.errorKind === "rate_limit" ||
            source.errorKind === "auth" ? (
              <Button
                variant="outline"
                size="xs"
                onClick={() => onConfigureToken(source)}
              >
                <KeyRound data-icon="inline-start" />
                {t("plugins.sources.setToken")}
              </Button>
            ) : (
              <Button
                variant="outline"
                size="xs"
                disabled={isRefreshing}
                onClick={() => refreshSource.mutate(source.id)}
              >
                {t("common.retry")}
              </Button>
            )}
          </div>
        )}
      </div>
    );
  };

  return (
    <DialogPrimitive.Root
      open={open}
      onOpenChange={(next) => {
        if (!next) {
          setConfirmRemoveId(null);
          onClose();
        }
      }}
    >
      <DialogPrimitive.Portal>
        <DialogPrimitive.Overlay
          data-slot="dialog-overlay"
          className="fixed inset-0 isolate z-50 duration-150 data-open:animate-in data-open:fade-in-0 data-closed:animate-out data-closed:fade-out-0"
        />
        <DialogPrimitive.Content
          className="plugin-sources-drawer"
          aria-describedby={undefined}
        >
          <div className="plugin-sources-drawer-head">
            <div className="min-w-0">
              <DialogPrimitive.Title className="text-[15px] font-semibold tracking-tight text-foreground">
                {t("plugins.sources.manageTitle")}
              </DialogPrimitive.Title>
              <p className="mt-0.5 text-xs text-muted-foreground">
                {t("plugins.sources.manageSubtitle")}
              </p>
            </div>
            <DialogPrimitive.Close asChild>
              <Button
                variant="ghost"
                size="icon-sm"
                aria-label={t("common.close")}
              >
                <X />
              </Button>
            </DialogPrimitive.Close>
          </div>

          <div className="plugin-sources-drawer-body">
            <section className="plugins-panel panel-surface">
              <div className="plugins-panel-head">
                <h3>{t("plugins.sources.customGroup")}</h3>
                <Button size="xs" onClick={onAddSource}>
                  <Plus data-icon="inline-start" />
                  {t("plugins.sources.add")}
                </Button>
              </div>
              {customSources.length > 0 ? (
                <div className="divide-y divide-border/60">
                  {customSources.map(renderSourceRow)}
                </div>
              ) : (
                <div className="px-4 py-4 text-xs leading-relaxed text-muted-foreground">
                  {t("plugins.sources.customEmpty")}
                </div>
              )}
            </section>

            <section className="plugins-panel panel-surface">
              <div className="plugins-panel-head">
                <h3>{t("plugins.sources.builtinGroup")}</h3>
                <span className="text-[11px] text-muted-foreground">
                  {t("plugins.sources.builtinHint")}
                </span>
              </div>
              <div className="divide-y divide-border/60">
                {builtinSources.map(renderSourceRow)}
              </div>
            </section>

            <section className="plugins-panel panel-surface">
              <div className="plugins-panel-head">
                <h3>{t("plugins.sources.networkPrefs")}</h3>
              </div>
              <div className="divide-y divide-border/60">
                <div className="plugins-panel-row">
                  <div className="min-w-0 flex-1">
                    <div id={mirrorLabel} className="text-[13px] font-medium">
                      {t("plugins.sources.chinaMirror")}
                    </div>
                    <p className="mt-0.5 text-xs text-muted-foreground">
                      {t("plugins.sources.chinaMirrorHint")}
                    </p>
                  </div>
                  <Switch
                    aria-labelledby={mirrorLabel}
                    checked={settings.chinaMirror}
                    disabled={saveSettings.isPending}
                    onCheckedChange={(chinaMirror) =>
                      saveSettings.mutate({ ...settings, chinaMirror })
                    }
                  />
                </div>
                <div className="plugins-panel-row flex-wrap">
                  <div className="min-w-0 flex-1">
                    <div
                      id={intervalLabel}
                      className="text-[13px] font-medium"
                    >
                      {t("plugins.sources.syncInterval")}
                    </div>
                    <p className="mt-0.5 text-xs text-muted-foreground">
                      {t("plugins.sources.syncIntervalHint")}
                    </p>
                  </div>
                  <ToggleGroup
                    type="single"
                    variant="segmented"
                    size="sm"
                    aria-labelledby={intervalLabel}
                    disabled={saveSettings.isPending}
                    value={settings.syncInterval}
                    onValueChange={(value) => {
                      if (value && value !== settings.syncInterval) {
                        saveSettings.mutate({
                          ...settings,
                          syncInterval:
                            value as PluginMarketSettings["syncInterval"],
                        });
                      }
                    }}
                  >
                    {syncIntervals.map((iv) => (
                      <ToggleGroupItem key={iv} value={iv}>
                        {iv === "manual"
                          ? t("plugins.sources.syncManual")
                          : iv}
                      </ToggleGroupItem>
                    ))}
                  </ToggleGroup>
                </div>
              </div>
            </section>
          </div>
        </DialogPrimitive.Content>
      </DialogPrimitive.Portal>
    </DialogPrimitive.Root>
  );
}
