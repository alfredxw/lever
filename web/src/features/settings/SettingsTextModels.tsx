import { useCallback, useMemo, useRef, useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import {
  ChevronDown,
  Loader2,
  Lock,
  Monitor,
  Pencil,
  Plus,
  Trash2,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { useHost } from "@/api/hostContext";
import type {
  TextGenerationSettings,
  TextGenerator,
  TextGeneratorModel,
} from "@/api/types.gen";
import { ErrorNotice, Loading } from "@/components/common";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "@/components/ui/collapsible";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Switch } from "@/components/ui/switch";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { cn } from "@/lib/utils";
import { SettingsGroup, SettingsRow } from "./SettingsControls";
import { TextGeneratorDialog } from "./TextGeneratorDialog";
import { TextModelCombobox, type TextModelPick } from "./TextModelCombobox";
import {
  DEFAULT_TEXT_GENERATION_SETTINGS,
  generatorBadgeShort,
  hostLabel,
  referencedRouteKeys,
  TEXT_GENERATOR_PRESETS,
  type TextGeneratorPresetId,
} from "./textGenerationPresets";
import {
  deleteTextGenerator,
  fetchTextGeneratorModels,
  saveTextGenerationSettings,
  setTextGeneratorEnabled,
  testTextGenerator,
  textGenerationSettingsQuery,
  textGeneratorsQuery,
} from "./textGenerationQuery";

export const textModelsSearchFields = [
  "textModelsDescription",
  "textModelsRouting",
  "textModelsConnections",
  "textModelsFallback",
  "textModelsNativePriority",
  "textModelsTitleOverride",
] as const;

function dotToneClass(generator?: TextGenerator): string {
  if (!generator || !generator.enabled) {
    return "border-[1.5px] border-muted-foreground/60 bg-transparent";
  }
  if (generator.probe?.ok) return "bg-[var(--status-positive)]";
  if (generator.probe && !generator.probe.ok) return "bg-destructive";
  return "bg-[var(--status-attention)]";
}

export function SettingsTextModels({
  visible,
  deviceName,
  headingId,
}: {
  visible: boolean;
  deviceName?: string;
  headingId?: string;
}) {
  const { t } = useTranslation();
  const host = useHost();
  const peer = host.isRemote;
  const peerNode = host.peer;
  const queryClient = host.client;
  const canEditRoutes = !peer || peerNode?.node.accessLevel === "admin";
  const canManageConnections = !peer;

  const generatorsQuery = useQuery({
    ...textGeneratorsQuery,
    enabled: visible,
  });
  const settingsQuery = useQuery({
    ...textGenerationSettingsQuery,
    enabled: visible,
  });

  const generators = generatorsQuery.data ?? [];
  const enabledGenerators = useMemo(
    () => generators.filter((item) => item.enabled),
    [generators],
  );
  const settings = settingsQuery.data ?? DEFAULT_TEXT_GENERATION_SETTINGS;
  const nativePriority = settings.nativeTitlePriority ?? "generator_first";

  const [overridesOpen, setOverridesOpen] = useState(false);
  const [dialogOpen, setDialogOpen] = useState(false);
  const [editing, setEditing] = useState<TextGenerator | undefined>(undefined);
  const [initialPreset, setInitialPreset] =
    useState<TextGeneratorPresetId>("openrouter");
  const [deleting, setDeleting] = useState<TextGenerator | null>(null);
  const [testingTarget, setTestingTarget] = useState<string | null>(null);
  const [modelsByGenerator, setModelsByGenerator] = useState<
    Record<string, TextGeneratorModel[]>
  >({});
  const [refreshingModels, setRefreshingModels] = useState<Set<string>>(
    () => new Set(),
  );
  const autoLoadedModelsRef = useRef<Set<string>>(new Set());

  const saveSettings = useMutation({
    mutationFn: (next: TextGenerationSettings) =>
      saveTextGenerationSettings(next, queryClient),
    onSuccess: (saved) => {
      queryClient.setQueryData(textGenerationSettingsQuery.queryKey, saved);
    },
    onError: (err) => {
      toast.error(err instanceof Error ? err.message : String(err));
    },
  });

  const toggleEnabled = useMutation({
    mutationFn: ({ id, enabled }: { id: string; enabled: boolean }) =>
      setTextGeneratorEnabled(id, enabled, queryClient),
    onSuccess: (updated) => {
      void queryClient.invalidateQueries({
        queryKey: textGeneratorsQuery.queryKey,
      });
      void queryClient.invalidateQueries({
        queryKey: textGenerationSettingsQuery.queryKey,
      });
      toast.success(
        updated.enabled
          ? t("textModels.toast.enabled", { name: updated.name })
          : t("textModels.toast.disabled", { name: updated.name }),
      );
    },
    onError: (err) => {
      toast.error(err instanceof Error ? err.message : String(err));
    },
  });

  const removeGenerator = useMutation({
    mutationFn: (id: string) => deleteTextGenerator(id, queryClient),
    onSuccess: (_, id) => {
      const removed = generators.find((item) => item.id === id);
      setDeleting(null);
      setModelsByGenerator((prev) => {
        if (!(id in prev)) return prev;
        const next = { ...prev };
        delete next[id];
        return next;
      });
      autoLoadedModelsRef.current.delete(id);
      void queryClient.invalidateQueries({
        queryKey: textGeneratorsQuery.queryKey,
      });
      void queryClient.invalidateQueries({
        queryKey: textGenerationSettingsQuery.queryKey,
      });
      toast.success(
        t("textModels.toast.deleted", { name: removed?.name ?? id }),
      );
    },
    onError: (err) => {
      toast.error(err instanceof Error ? err.message : String(err));
    },
  });

  const handleRefreshModels = useCallback(
    async (generatorId: string) => {
      if (!canManageConnections) return;
      autoLoadedModelsRef.current.add(generatorId);
      setRefreshingModels((prev) => new Set(prev).add(generatorId));
      try {
        const list = await fetchTextGeneratorModels(generatorId, true);
        setModelsByGenerator((prev) => ({ ...prev, [generatorId]: list }));
        if (list.length > 0) {
          toast.success(t("textModels.modelsLoaded", { count: list.length }));
        } else {
          toast.info(t("textModels.modelsEmptyHint"));
        }
      } catch (err) {
        toast.error(err instanceof Error ? err.message : String(err));
      } finally {
        setRefreshingModels((prev) => {
          const next = new Set(prev);
          next.delete(generatorId);
          return next;
        });
      }
    },
    [canManageConnections, t],
  );

  const handleEnsureModelsLoaded = useCallback(
    (open: boolean) => {
      if (!open || !canManageConnections) return;
      for (const generator of enabledGenerators) {
        if (
          modelsByGenerator[generator.id]?.length ||
          autoLoadedModelsRef.current.has(generator.id) ||
          refreshingModels.has(generator.id)
        ) {
          continue;
        }
        autoLoadedModelsRef.current.add(generator.id);
        setRefreshingModels((prev) => new Set(prev).add(generator.id));
        void fetchTextGeneratorModels(generator.id, false)
          .then((list) => {
            if (list.length > 0) {
              setModelsByGenerator((prev) => ({
                ...prev,
                [generator.id]: list,
              }));
            }
          })
          .catch(() => {
            // Silent on background auto-load; users can still retry explicitly or enter a model ID.
          })
          .finally(() => {
            setRefreshingModels((prev) => {
              const next = new Set(prev);
              next.delete(generator.id);
              return next;
            });
          });
      }
    },
    [canManageConnections, enabledGenerators, modelsByGenerator, refreshingModels],
  );

  async function handleTestSaved(
    generator: TextGenerator,
    targetKey: string,
    modelOverride?: string,
  ) {
    if (!canManageConnections) return;
    setTestingTarget(targetKey);
    try {
      const result = await testTextGenerator({
        id: generator.id,
        model: modelOverride || generator.defaultModel || undefined,
      });
      void queryClient.invalidateQueries({
        queryKey: textGeneratorsQuery.queryKey,
      });
      if (result.probe.ok) {
        toast.success(
          t("textModels.testPassed", {
            ms: result.probe.latencyMs ?? 1,
            model:
              result.probe.testedModel ??
              modelOverride ??
              generator.defaultModel ??
              "",
          }),
        );
      } else {
        toast.error(result.probe.error || t("textModels.testFailed"));
      }
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err));
    } finally {
      setTestingTarget(null);
    }
  }

  function updateSettings(
    next: TextGenerationSettings,
    successMessage?: string,
  ) {
    saveSettings.mutate(next, {
      onSuccess: () => {
        if (successMessage) toast.success(successMessage);
      },
    });
  }

  function handleModeChange(mode: "auto" | "generator" | "off") {
    if (mode === settings.default.mode) return;
    if (mode === "generator") {
      const current = enabledGenerators.find(
        (item) => item.id === settings.default.generatorId,
      );
      const chosen = current ?? enabledGenerators[0];
      if (!chosen) return;
      const model =
        (current ? settings.default.model : undefined) || chosen.defaultModel;
      if (!model) {
        setEditing(chosen);
        setDialogOpen(true);
        toast.info(t("textModels.error.modelRequired"));
        return;
      }
      updateSettings(
        {
          ...settings,
          default: { mode: "generator", generatorId: chosen.id, model },
        },
        t("textModels.toast.modeGenerator"),
      );
      return;
    }
    updateSettings(
      { ...settings, default: { mode } },
      mode === "auto"
        ? t("textModels.toast.modeAuto")
        : t("textModels.toast.modeOff"),
    );
  }

  function handleDefaultModelPick(pick: TextModelPick) {
    if (pick.kind !== "generator") return;
    updateSettings(
      {
        ...settings,
        default: {
          mode: "generator",
          generatorId: pick.generatorId,
          model: pick.model,
        },
      },
      t("textModels.toast.modelUpdated", { model: pick.model }),
    );
  }

  function handleTitleOverridePick(pick: TextModelPick) {
    if (pick.kind === "inherit") {
      updateSettings(
        { ...settings, title: undefined },
        t("textModels.toast.overrideUpdated"),
      );
      return;
    }
    if (pick.kind === "off") {
      updateSettings(
        { ...settings, title: { mode: "off" } },
        t("textModels.toast.overrideUpdated"),
      );
      return;
    }
    updateSettings(
      {
        ...settings,
        title: {
          mode: "generator",
          generatorId: pick.generatorId,
          model: pick.model,
        },
      },
      t("textModels.toast.overrideUpdated"),
    );
  }

  function handleRecapOverridePick(pick: TextModelPick) {
    if (pick.kind === "inherit") {
      updateSettings(
        { ...settings, recap: undefined },
        t("textModels.toast.overrideUpdated"),
      );
      return;
    }
    if (pick.kind === "off") {
      updateSettings(
        { ...settings, recap: { mode: "off" } },
        t("textModels.toast.overrideUpdated"),
      );
      return;
    }
    updateSettings(
      {
        ...settings,
        recap: {
          mode: "generator",
          generatorId: pick.generatorId,
          model: pick.model,
        },
      },
      t("textModels.toast.overrideUpdated"),
    );
  }

  function openAddDialog(preset: TextGeneratorPresetId = "openrouter") {
    setEditing(undefined);
    setInitialPreset(preset);
    setDialogOpen(true);
  }

  function openEditDialog(generator: TextGenerator) {
    setEditing(generator);
    setDialogOpen(true);
  }

  function handleDialogSaved(
    saved: TextGenerator,
    isNew: boolean,
    loadedModels?: TextGeneratorModel[],
  ) {
    if (loadedModels && loadedModels.length > 0) {
      autoLoadedModelsRef.current.add(saved.id);
      setModelsByGenerator((prev) => ({ ...prev, [saved.id]: loadedModels }));
    } else if (!isNew) {
      autoLoadedModelsRef.current.delete(saved.id);
      setModelsByGenerator((prev) => {
        if (!(saved.id in prev)) return prev;
        const next = { ...prev };
        delete next[saved.id];
        return next;
      });
    }
    void queryClient.invalidateQueries({
      queryKey: textGeneratorsQuery.queryKey,
    });
    if (
      isNew &&
      generators.length === 0 &&
      settings.default.mode === "auto" &&
      saved.enabled &&
      saved.defaultModel
    ) {
      updateSettings(
        {
          ...settings,
          default: {
            mode: "generator",
            generatorId: saved.id,
            model: saved.defaultModel,
          },
        },
        t("textModels.toast.createdAndActivated", { name: saved.name }),
      );
      return;
    }
    toast.success(
      isNew
        ? t("textModels.toast.created", { name: saved.name })
        : t("textModels.toast.updated", { name: saved.name }),
    );
  }

  const activeDefaultGenerator =
    settings.default.mode === "generator"
      ? generators.find((item) => item.id === settings.default.generatorId)
      : undefined;
  const activeDefaultModel =
    settings.default.model || activeDefaultGenerator?.defaultModel || "";

  const hostDisplay = peer
    ? t("textModels.host.remote", {
        name: peerNode?.node.name || deviceName || t("textModels.host.unnamed"),
      })
    : t("textModels.host.local", {
        name: deviceName || t("settings.thisDevice"),
      });

  const recapOverridePick: TextModelPick = (() => {
    if (!settings.recap) return { kind: "inherit" };
    if (settings.recap.mode === "off") return { kind: "off" };
    if (settings.recap.mode === "generator" && settings.recap.generatorId) {
      return {
        kind: "generator",
        generatorId: settings.recap.generatorId,
        model: settings.recap.model ?? "",
      };
    }
    return { kind: "inherit" };
  })();

  const titleOverridePick: TextModelPick = (() => {
    if (!settings.title) return { kind: "inherit" };
    if (settings.title.mode === "off") return { kind: "off" };
    if (settings.title.mode === "generator" && settings.title.generatorId) {
      return {
        kind: "generator",
        generatorId: settings.title.generatorId,
        model: settings.title.model ?? "",
      };
    }
    return { kind: "inherit" };
  })();

  const overrideSummary = (() => {
    if (!settings.title) return t("textModels.overrideSummary.allDefault");
    if (settings.title.mode === "off") {
      return t("textModels.overrideSummary.titleOff");
    }
    const targetGen = generators.find(
      (item) => item.id === settings.title?.generatorId,
    );
    return t("textModels.overrideSummary.titleGenerator", {
      target: targetGen?.name ?? settings.title.generatorId ?? "",
    });
  })();

  const statusIsError =
    settings.default.mode === "generator" &&
    Boolean(activeDefaultGenerator?.probe && !activeDefaultGenerator.probe.ok);

  const deletingRefs = deleting
    ? referencedRouteKeys(settings, deleting.id).map((key) =>
        key === "default"
          ? t("textModels.ref.default")
          : t("textModels.task.title.name"),
      )
    : [];

  if (
    (generatorsQuery.isPending && !generatorsQuery.data) ||
    (settingsQuery.isPending && !settingsQuery.data)
  ) {
    return (
      <div className="flex flex-col gap-6">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <h2 id={headingId}>{t("settings.textModels")}</h2>
        </div>
        <Loading />
      </div>
    );
  }

  return (
    <div className="flex flex-col gap-6">
      <header className="flex flex-col gap-2">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <h2 id={headingId}>{t("settings.textModels")}</h2>
          <span className="inline-flex h-[26px] items-center gap-1.5 rounded-full border border-[var(--surface-border)] bg-[var(--panel-background)] px-2.5 text-xs text-muted-foreground">
            <Monitor className="size-3.5 shrink-0" aria-hidden="true" />
            <span className="truncate">{hostDisplay}</span>
          </span>
        </div>
        <p className="text-[13px] leading-relaxed text-muted-foreground">
          {t("settings.textModelsDescription")}
        </p>
      </header>

      {(generatorsQuery.error || settingsQuery.error) && (
        <ErrorNotice
          error={generatorsQuery.error ?? settingsQuery.error}
          retry={() => {
            void generatorsQuery.refetch();
            void settingsQuery.refetch();
          }}
        />
      )}

      {peer && (
        <div className="flex items-start gap-2.5 rounded-xl border border-[var(--surface-border)] bg-[var(--sidebar)] px-3.5 py-2.5 text-xs leading-relaxed text-muted-foreground">
          <Lock className="mt-0.5 size-3.5 shrink-0" aria-hidden="true" />
          <span>
            {canEditRoutes
              ? t("textModels.remoteAdminNotice", {
                  name: peerNode?.node.name || deviceName || "",
                })
              : t("textModels.remoteReadOnlyNotice", {
                  name: peerNode?.node.name || deviceName || "",
                })}
          </span>
        </div>
      )}

      {/* Quiet Live Status Strip */}
      <div
        className={cn(
          "panel-surface flex flex-wrap items-center justify-between gap-3 px-4 py-3",
          statusIsError &&
            "border-destructive/35 bg-destructive/[0.05] shadow-none",
        )}
      >
        <div className="flex min-w-0 flex-1 items-center gap-3">
          <span
            className={cn(
              "size-2 shrink-0 rounded-full",
              settings.default.mode === "off"
                ? "border-[1.5px] border-muted-foreground/60 bg-transparent"
                : settings.default.mode === "auto"
                  ? "bg-[var(--status-positive)]"
                  : dotToneClass(activeDefaultGenerator),
            )}
            aria-hidden="true"
          />
          <div className="flex min-w-0 flex-col gap-0.5">
            <div className="flex flex-wrap items-center gap-2 text-[14px] font-semibold">
              {settings.default.mode === "auto" ? (
                <>
                  <span>{t("textModels.strip.autoTitle")}</span>
                  <span className="inline-flex h-5 items-center rounded-full bg-control-selected px-2 text-[11px] font-medium text-muted-foreground">
                    {t("textModels.strip.zeroConfig")}
                  </span>
                </>
              ) : settings.default.mode === "off" ? (
                <>
                  <span>{t("textModels.strip.offTitle")}</span>
                  <span className="inline-flex h-5 items-center rounded-full bg-control-selected px-2 text-[11px] font-medium text-muted-foreground">
                    {t("textModels.mode.off")}
                  </span>
                </>
              ) : statusIsError ? (
                <>
                  <span>
                    {t("textModels.strip.errorTitle", {
                      name: activeDefaultGenerator?.name ?? "",
                    })}
                  </span>
                  <span className="inline-flex h-5 items-center rounded-full bg-destructive/12 px-2 text-[11px] font-medium text-destructive">
                    {t("textModels.status.unreachable")}
                  </span>
                </>
              ) : (
                <>
                  <span className="truncate">
                    {activeDefaultGenerator?.name ??
                      settings.default.generatorId}
                  </span>
                  {activeDefaultGenerator?.probe?.ok ? (
                    <span className="inline-flex h-5 items-center rounded-full bg-[color-mix(in_srgb,var(--status-positive)_12%,transparent)] px-2 text-[11px] font-medium tabular-nums text-[var(--status-positive)]">
                      {t("textModels.strip.readyLatency", {
                        ms: activeDefaultGenerator.probe.latencyMs ?? 1,
                      })}
                    </span>
                  ) : (
                    <span className="inline-flex h-5 items-center rounded-full bg-control-selected px-2 text-[11px] font-medium text-muted-foreground">
                      {t("textModels.status.untested")}
                    </span>
                  )}
                </>
              )}
            </div>
            <p className="text-xs leading-normal text-muted-foreground">
              {settings.default.mode === "auto" ? (
                t("textModels.strip.autoSub")
              ) : settings.default.mode === "off" ? (
                t("textModels.strip.offSub")
              ) : statusIsError ? (
                <>
                  {activeDefaultGenerator?.probe?.error}
                  {!settings.fallbackToRuntime &&
                    ` ${t("textModels.strip.errorNoFallback")}`}
                </>
              ) : (
                <>
                  {t("textModels.strip.activeSubPrefix")}{" "}
                  <span className="font-mono text-[12px]">
                    {activeDefaultModel}
                  </span>{" "}
                  · {t("textModels.strip.activeSubSuffix")}
                </>
              )}
            </p>
          </div>
        </div>
        {settings.default.mode === "auto" && canManageConnections && (
          <Button
            type="button"
            size="sm"
            onClick={() => openAddDialog("openrouter")}
          >
            {t("textModels.addConnection")}
          </Button>
        )}
        {settings.default.mode === "off" && canEditRoutes && (
          <Button
            type="button"
            variant="outline"
            size="sm"
            disabled={saveSettings.isPending}
            onClick={() => handleModeChange("auto")}
          >
            {t("textModels.strip.restoreAuto")}
          </Button>
        )}
        {settings.default.mode === "generator" &&
          activeDefaultGenerator &&
          canManageConnections && (
            <Button
              type="button"
              variant="outline"
              size="sm"
              disabled={testingTarget === "hero"}
              onClick={() =>
                void handleTestSaved(
                  activeDefaultGenerator,
                  "hero",
                  activeDefaultModel,
                )
              }
            >
              {testingTarget === "hero" && (
                <Loader2 data-icon="inline-start" className="animate-spin" />
              )}
              {testingTarget === "hero"
                ? t("textModels.testing")
                : statusIsError
                  ? t("textModels.retryTest")
                  : t("textModels.testLatency")}
            </Button>
          )}
      </div>

      {/* Empty Onboarding Quick Presets */}
      {generators.length === 0 && canManageConnections && (
        <section className="settings-section">
          <h3>{t("textModels.quickStart.title")}</h3>
          <div className="panel-surface flex flex-col items-center gap-3 px-5 py-7 text-center">
            <h4 className="text-sm font-semibold">
              {t("textModels.quickStart.heading")}
            </h4>
            <p className="max-w-md text-xs leading-relaxed text-muted-foreground">
              {t("textModels.quickStart.description")}
            </p>
            <div className="mt-1 flex flex-wrap justify-center gap-2">
              {TEXT_GENERATOR_PRESETS.map((item) => (
                <Button
                  key={item.id}
                  type="button"
                  variant="outline"
                  size="sm"
                  className="h-9 gap-1.5 bg-[var(--card)] px-3"
                  onClick={() => openAddDialog(item.id)}
                >
                  <span>{item.labelKey ? t(item.labelKey) : item.label}</span>
                  <span className="text-[11px] font-normal text-muted-foreground">
                    {t(item.hintKey)}
                  </span>
                </Button>
              ))}
            </div>
          </div>
        </section>
      )}

      {/* Group 1: Default Model & Policy */}
      <SettingsGroup title={t("settings.textModelsRouting")}>
        <SettingsRow
          title={t("textModels.mode.label")}
          description={t("textModels.mode.description")}
        >
          <ToggleGroup
            type="single"
            variant="segmented"
            value={settings.default.mode}
            disabled={!canEditRoutes || saveSettings.isPending}
            onValueChange={(next) => {
              if (next === "auto" || next === "generator" || next === "off") {
                handleModeChange(next);
              }
            }}
          >
            <ToggleGroupItem value="auto">
              {t("textModels.mode.auto")}
            </ToggleGroupItem>
            <ToggleGroupItem
              value="generator"
              disabled={enabledGenerators.length === 0}
            >
              {t("textModels.mode.generator")}
            </ToggleGroupItem>
            <ToggleGroupItem value="off">
              {t("textModels.mode.off")}
            </ToggleGroupItem>
          </ToggleGroup>
        </SettingsRow>

        {settings.default.mode === "generator" && (
          <SettingsRow
            title={t("textModels.defaultModel.label")}
            description={t("textModels.defaultModel.description")}
          >
            <TextModelCombobox
              label={t("textModels.defaultModel.label")}
              generators={generators}
              modelsByGenerator={modelsByGenerator}
              value={{
                kind: "generator",
                generatorId: settings.default.generatorId ?? "",
                model: activeDefaultModel,
              }}
              disabled={!canEditRoutes || saveSettings.isPending}
              canRefresh={canManageConnections}
              refreshingIds={refreshingModels}
              onOpenChange={handleEnsureModelsLoaded}
              onRefreshModels={(id) => void handleRefreshModels(id)}
              onChange={handleDefaultModelPick}
              className="w-full min-w-[15rem] sm:w-auto sm:max-w-[20rem]"
            />
          </SettingsRow>
        )}

        <SettingsRow
          title={t("settings.textModelsNativePriority")}
          description={t("textModels.nativePriority.description")}
        >
          <ToggleGroup
            type="single"
            variant="segmented"
            value={nativePriority}
            disabled={!canEditRoutes || saveSettings.isPending}
            onValueChange={(next) => {
              if (next === "generator_first" || next === "native_first") {
                updateSettings(
                  { ...settings, nativeTitlePriority: next },
                  next === "generator_first"
                    ? t("textModels.toast.priorityGenerator")
                    : t("textModels.toast.priorityNative"),
                );
              }
            }}
          >
            <ToggleGroupItem value="generator_first">
              {t("textModels.nativePriority.generatorFirst")}
            </ToggleGroupItem>
            <ToggleGroupItem value="native_first">
              {t("textModels.nativePriority.nativeFirst")}
            </ToggleGroupItem>
          </ToggleGroup>
        </SettingsRow>

        <SettingsRow
          id="text-models-fallback"
          title={t("settings.textModelsFallback")}
          description={t("textModels.fallback.description")}
        >
          <Switch
            id="text-models-fallback"
            checked={Boolean(settings.fallbackToRuntime)}
            disabled={!canEditRoutes || saveSettings.isPending}
            onCheckedChange={(checked) =>
              updateSettings(
                { ...settings, fallbackToRuntime: checked },
                checked
                  ? t("textModels.toast.fallbackOn")
                  : t("textModels.toast.fallbackOff"),
              )
            }
          />
        </SettingsRow>
      </SettingsGroup>

      {/* Group 2: Per-Scenario Overrides (Phase 1: Conversation Title only) */}
      <section className="settings-section">
        <div className="settings-section-heading">
          <h3>{t("settings.textModelsTitleOverride")}</h3>
          <span className="text-xs text-muted-foreground">
            {t("textModels.overrides.optional")}
          </span>
        </div>
        <Collapsible
          open={overridesOpen}
          onOpenChange={setOverridesOpen}
          className="panel-surface overflow-hidden"
        >
          <CollapsibleTrigger asChild>
            <button
              type="button"
              className="flex w-full items-center justify-between gap-4 px-5 py-3.5 text-left transition-colors hover:bg-control-hover focus-visible:bg-control-focus focus-visible:outline-none"
            >
              <span className="flex min-w-0 flex-col gap-0.5">
                <span className="text-[14px] font-medium text-foreground">
                  {t("textModels.overrides.triggerTitle")}
                </span>
                <span className="truncate text-xs text-muted-foreground">
                  {overrideSummary}
                </span>
              </span>
              <ChevronDown
                className={cn(
                  "size-4 shrink-0 text-muted-foreground transition-transform duration-150",
                  overridesOpen && "rotate-180",
                )}
                aria-hidden="true"
              />
            </button>
          </CollapsibleTrigger>
          <CollapsibleContent className="border-t border-[var(--surface-border)] px-5">
            <SettingsRow
              title={t("textModels.task.title.name")}
              description={t("textModels.task.title.description")}
            >
              <TextModelCombobox
                label={t("textModels.task.title.name")}
                generators={generators}
                modelsByGenerator={modelsByGenerator}
                value={titleOverridePick}
                includeInherit
                disabled={!canEditRoutes || saveSettings.isPending}
                canRefresh={canManageConnections}
                refreshingIds={refreshingModels}
                onOpenChange={handleEnsureModelsLoaded}
                onRefreshModels={(id) => void handleRefreshModels(id)}
                onChange={handleTitleOverridePick}
                className="w-full min-w-[13rem] sm:w-auto sm:max-w-[18rem]"
              />
            </SettingsRow>
            <SettingsRow
              title={t("textModels.task.recap.name")}
              description={t("textModels.task.recap.description")}
            >
              <TextModelCombobox
                label={t("textModels.task.recap.name")}
                generators={generators}
                modelsByGenerator={modelsByGenerator}
                value={recapOverridePick}
                includeInherit
                disabled={!canEditRoutes || saveSettings.isPending}
                canRefresh={canManageConnections}
                refreshingIds={refreshingModels}
                onOpenChange={handleEnsureModelsLoaded}
                onRefreshModels={(id) => void handleRefreshModels(id)}
                onChange={handleRecapOverridePick}
                className="w-full min-w-[13rem] sm:w-auto sm:max-w-[18rem]"
              />
            </SettingsRow>
          </CollapsibleContent>
        </Collapsible>
      </section>

      {/* Group 3: Connections */}
      <section className="settings-section">
        <div className="settings-section-heading">
          <h3 className="flex items-center gap-1.5">
            <span>{t("settings.textModelsConnections")}</span>
            <span className="text-xs font-normal tabular-nums text-muted-foreground">
              {generators.length}
            </span>
          </h3>
          {canManageConnections ? (
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={() => openAddDialog("openrouter")}
            >
              <Plus data-icon="inline-start" />
              {t("textModels.addConnection")}
            </Button>
          ) : (
            <span className="text-xs text-muted-foreground">
              {t("textModels.hostOnlyManage")}
            </span>
          )}
        </div>

        {generators.length === 0 ? (
          <div className="panel-surface px-5 py-5 text-center text-xs text-muted-foreground">
            {t("textModels.connectionsEmpty")}
          </div>
        ) : (
          <div className="panel-surface settings-group">
            {generators.map((generator) => {
              const isDefault =
                settings.default.mode === "generator" &&
                settings.default.generatorId === generator.id;
              const busyTesting = testingTarget === generator.id;
              const isProbeErr = Boolean(
                generator.probe && !generator.probe.ok,
              );
              return (
                <div
                  key={generator.id}
                  className="flex min-h-[64px] flex-wrap items-center justify-between gap-3 border-t border-[var(--surface-border)] py-3 first:border-t-0"
                >
                  <div className="flex min-w-0 flex-1 basis-[14rem] items-center gap-3">
                    <span className="grid size-[34px] shrink-0 place-items-center rounded-lg border border-[var(--surface-border)] bg-[var(--card)] text-[11px] font-semibold text-foreground">
                      {generatorBadgeShort(generator)}
                    </span>
                    <div className="flex min-w-0 flex-col gap-0.5">
                      <div className="flex flex-wrap items-center gap-1.5 text-[14px] font-medium">
                        <span
                          className={cn(
                            "size-[7px] shrink-0 rounded-full",
                            dotToneClass(generator),
                          )}
                          aria-hidden="true"
                        />
                        <span className="truncate">{generator.name}</span>
                        {isDefault && (
                          <Badge
                            variant="secondary"
                            className="h-[18px] px-1.5 text-[11px] font-medium"
                          >
                            {t("textModels.badge.default")}
                          </Badge>
                        )}
                        {isProbeErr && (
                          <Badge
                            variant="outline"
                            className="h-[18px] border-destructive/30 bg-destructive/10 px-1.5 text-[11px] font-medium text-destructive"
                          >
                            {t("textModels.status.errorShort")}
                          </Badge>
                        )}
                        <Badge
                          variant="outline"
                          className="h-[18px] px-1.5 text-[11px] font-normal text-muted-foreground"
                        >
                          {generator.hasApiKey
                            ? t("textModels.badge.hasKey")
                            : t("textModels.badge.noKey")}
                        </Badge>
                      </div>
                      <div className="flex flex-wrap items-center gap-1.5 text-xs text-muted-foreground">
                        {generator.defaultModel && (
                          <>
                            <span className="truncate font-mono text-[12px]">
                              {generator.defaultModel}
                            </span>
                            <span aria-hidden="true">·</span>
                          </>
                        )}
                        <span className="truncate">
                          {hostLabel(generator.baseUrl)}
                        </span>
                        {generator.enabled && generator.probe?.ok && (
                          <>
                            <span aria-hidden="true">·</span>
                            <span className="tabular-nums text-foreground/80">
                              {generator.probe.latencyMs ?? 1} ms
                            </span>
                          </>
                        )}
                      </div>
                    </div>
                  </div>
                  <div className="flex shrink-0 items-center gap-1.5">
                    {canManageConnections && (
                      <>
                        <Button
                          type="button"
                          variant="ghost"
                          size="sm"
                          disabled={!generator.enabled || busyTesting}
                          onClick={() =>
                            void handleTestSaved(generator, generator.id)
                          }
                        >
                          {busyTesting
                            ? t("textModels.testing")
                            : t("textModels.test")}
                        </Button>
                        <Button
                          type="button"
                          variant="ghost"
                          size="icon-sm"
                          aria-label={t("textModels.editAction", {
                            name: generator.name,
                          })}
                          title={t("textModels.editAction", {
                            name: generator.name,
                          })}
                          onClick={() => openEditDialog(generator)}
                        >
                          <Pencil className="size-3.5" />
                        </Button>
                        <Button
                          type="button"
                          variant="ghost"
                          size="icon-sm"
                          className="text-muted-foreground hover:bg-destructive/10 hover:text-destructive"
                          aria-label={t("textModels.deleteAction", {
                            name: generator.name,
                          })}
                          title={t("textModels.deleteAction", {
                            name: generator.name,
                          })}
                          onClick={() => setDeleting(generator)}
                        >
                          <Trash2 className="size-3.5" />
                        </Button>
                      </>
                    )}
                    <Switch
                      checked={generator.enabled}
                      disabled={
                        !canManageConnections || toggleEnabled.isPending
                      }
                      aria-label={t("textModels.toggleAction", {
                        name: generator.name,
                      })}
                      onCheckedChange={(checked) =>
                        toggleEnabled.mutate({
                          id: generator.id,
                          enabled: checked,
                        })
                      }
                    />
                  </div>
                </div>
              );
            })}
          </div>
        )}
      </section>

      <p className="flex items-start gap-2 text-xs leading-relaxed text-muted-foreground">
        <Lock className="mt-0.5 size-3.5 shrink-0" aria-hidden="true" />
        <span>{t("textModels.securityFootnote")}</span>
      </p>

      {canManageConnections && (
        <TextGeneratorDialog
          open={dialogOpen}
          editing={editing}
          initialPreset={initialPreset}
          cachedModels={editing ? modelsByGenerator[editing.id] : undefined}
          onOpenChange={setDialogOpen}
          onModelsLoaded={(id, list) => {
            autoLoadedModelsRef.current.add(id);
            setModelsByGenerator((prev) => ({ ...prev, [id]: list }));
          }}
          onSaved={handleDialogSaved}
        />
      )}

      <Dialog
        open={Boolean(deleting)}
        onOpenChange={(next) => {
          if (!next) setDeleting(null);
        }}
      >
        <DialogContent className="sm:max-w-[25rem]">
          <DialogHeader>
            <DialogTitle>
              {t("textModels.deleteDialog.title", {
                name: deleting?.name ?? "",
              })}
            </DialogTitle>
            <DialogDescription>
              {deletingRefs.length > 0
                ? t("textModels.deleteDialog.descriptionReferenced", {
                    routes: deletingRefs.join(t("textModels.listSeparator")),
                  })
                : t("textModels.deleteDialog.description")}
            </DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              size="sm"
              disabled={removeGenerator.isPending}
              onClick={() => setDeleting(null)}
            >
              {t("common.cancel")}
            </Button>
            <Button
              type="button"
              variant="destructive"
              size="sm"
              disabled={removeGenerator.isPending || !deleting}
              onClick={() => {
                if (deleting) removeGenerator.mutate(deleting.id);
              }}
            >
              {removeGenerator.isPending && (
                <Loader2 data-icon="inline-start" className="animate-spin" />
              )}
              {t("textModels.deleteDialog.confirm")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}
