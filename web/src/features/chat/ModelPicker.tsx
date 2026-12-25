import {
  memo,
  type ReactElement,
  useEffect,
  useEffectEvent,
  useId,
  useRef,
  useState,
} from "react";
import {
  useQueries,
  useQueryClient,
  type UseQueryResult,
} from "@tanstack/react-query";
import { RadioGroup, Toolbar } from "radix-ui";
import {
  Check,
  ChevronDown,
  RefreshCw,
  Search,
  Settings2,
  Star,
  Zap,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import type {
  Catalog,
  ModelInfo,
  ProviderInfo,
  Selection,
} from "@/api/types.gen";
import { Button } from "@/components/ui/button";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import {
  Tooltip,
  TooltipContent,
  TooltipProvider,
  TooltipTrigger,
} from "@/components/ui/tooltip";
import {
  InputGroup,
  InputGroupAddon,
  InputGroupButton,
  InputGroupInput,
} from "@/components/ui/input-group";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@/components/ui/popover";
import { ErrorNotice, Loading } from "@/components/common";
import { RuntimeIcon } from "@/components/RuntimeIcon";
import {
  isMeaningfulEffortSource,
  type EffortSource,
} from "@/features/runtime/effortMapping";
import {
  compactModelDisplayName,
  modelDescription,
  modelSearchAliases,
} from "@/features/runtime/modelLabels";
import { modelsQuery, refreshModels } from "@/features/runtime/queries";
import {
  toggleModelStar,
  useStarredModelsByProvider,
} from "@/features/runtime/runtimePreferences";
import {
  modelSpeeds,
  resolveModelSpeed,
  selectionSpeed,
  withSpeed,
  type SpeedTier,
} from "@/features/runtime/speed";
import { modelSelection, selectedModel } from "./useComposerModel";
import {
  connectionName,
  hasConnectionLabel,
} from "@/features/runtime/connections";
import {
  formatSubscriptionMeta,
  subscriptionRemainingPercent,
} from "@/features/runtime/subscriptionUsageModel";
import { useCachedProviderUsages } from "@/features/usage/queries";
import "./composer.css";

function normalizedLabel(label: string) {
  return label.toLowerCase().replace(/[\s._-]+/g, "");
}

function revealCurrent(item: HTMLButtonElement | null) {
  item?.scrollIntoView({ block: "nearest", inline: "nearest" });
}

function UltrafastIcon({
  size = 14,
  className,
  "data-speed": dataSpeed,
}: {
  size?: number;
  className?: string;
  "data-speed"?: string;
}) {
  return (
    <svg
      viewBox="0 0 24 24"
      width={size}
      height={size}
      fill="currentColor"
      aria-hidden="true"
      data-speed={dataSpeed}
      className={className}
    >
      <path d="m17 2-10 12h7l-1 8 10-12h-7l1-8Z" opacity="0.4" />
      <path d="m11 2-10 12h7l-1 8 10-12h-7l1-8Z" />
    </svg>
  );
}

type ModelEntry = {
  model: ModelInfo;
  provider: string;
  runtimeName: string;
  starred: boolean;
};

function isCurrent(entry: ModelEntry, value: Selection) {
  return entry.provider === value.provider && entry.model.id === value.model;
}

function ModelList({
  models,
  value,
  effortListId,
  favorites,
  disabled,
  onActivate,
  onRemoveFavorite,
}: {
  models: ModelEntry[];
  value: Selection;
  effortListId?: string;
  favorites: boolean;
  disabled?: boolean;
  onActivate: (entry: ModelEntry, focusEffort?: boolean) => void;
  onRemoveFavorite: () => void;
}) {
  const { t } = useTranslation();
  const queryClient = useQueryClient();
  const [focusedModel, setFocusedModel] = useState<string>();
  return (
    <Toolbar.Root
      className="model-list"
      orientation="vertical"
      aria-label={t("models.list")}
    >
      {models.map((entry) => {
        const { model, provider, runtimeName, starred } = entry;
        const key = JSON.stringify([provider, model.id]);
        const detail =
          model.id === "default" && !model.requiresVersion
            ? model.resolvedModel
            : modelDescription(t, model, runtimeName);
        const description =
          detail && normalizedLabel(detail) !== normalizedLabel(model.name)
            ? detail
            : undefined;
        const subtitle = favorites
          ? [runtimeName, description].filter(Boolean).join(" · ")
          : description;
        const name = favorites ? `${model.name} · ${runtimeName}` : model.name;
        const hasEfforts = model.efforts.length > 0 && !model.requiresVersion;
        const current = isCurrent(entry, value);
        // Version-gated rows have no focusable model button.
        const starTabStop =
          !!model.requiresVersion ||
          (focusedModel ? focusedModel === key : current);
        const starLabel = t("models.star", { model: name });
        return (
          <div className="model-row" key={key}>
            <Toolbar.Button
              ref={current ? revealCurrent : undefined}
              className="model-choice"
              disabled={disabled || !!model.requiresVersion}
              aria-label={name}
              aria-current={current || undefined}
              aria-controls={current ? effortListId : undefined}
              aria-keyshortcuts={hasEfforts ? "ArrowRight" : undefined}
              onClick={(event) => onActivate(entry, event.detail === 0)}
              onKeyDown={(event) => {
                if (event.key === "ArrowRight" && hasEfforts) {
                  event.preventDefault();
                  onActivate(entry, true);
                }
              }}
              onFocus={() => setFocusedModel(key)}
              title={subtitle ? `${model.name} · ${subtitle}` : model.name}
            >
              <span className="min-w-0 flex-1">
                <span className="block truncate">{model.name}</span>
                {subtitle && (
                  <small className="block truncate text-muted-foreground">
                    {subtitle}
                  </small>
                )}
              </span>
              {current && <Check size={14} aria-hidden="true" />}
            </Toolbar.Button>
            <Button
              type="button"
              variant="ghost"
              size="icon-xs"
              className="model-star"
              aria-label={starLabel}
              aria-pressed={starred}
              tabIndex={starTabStop ? 0 : -1}
              title={starred ? t("models.unstar", { model: name }) : starLabel}
              disabled={disabled}
              onClick={(event) => {
                const button = event.currentTarget;
                toggleModelStar(provider, model.id, queryClient);
                if (favorites) {
                  setFocusedModel(undefined);
                  onRemoveFavorite();
                  return;
                }
                // Reordering a focused row can return keyboard focus to the document.
                if (event.detail === 0)
                  requestAnimationFrame(() => button.focus());
              }}
            >
              <Star className={starred ? "fill-current" : undefined} />
            </Button>
          </div>
        );
      })}
    </Toolbar.Root>
  );
}

export type ModelPickerChangeMeta = {
  effortSource?: EffortSource;
  modelEfforts?: readonly string[];
};

export const ModelPicker = memo(function ModelPicker({
  providers,
  catalog,
  value,
  preferFavorites = false,
  effortHabit,
  onChange,
  open,
  onOpenChange,
  initialFocus = "search",
  onReturnToComposer,
  onConfigureRuntime,
  disabled,
  cwd,
  selectionForProvider,
  trigger,
  label,
}: {
  providers?: ProviderInfo[];
  catalog: UseQueryResult<Catalog | null>;
  value: Selection;
  preferFavorites?: boolean;
  effortHabit?: EffortSource;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  initialFocus?: "search" | "effort";
  onReturnToComposer?: () => void;
  onConfigureRuntime?: () => void;
  onChange: (
    value: Selection,
    fromFavorites?: boolean,
    meta?: ModelPickerChangeMeta,
  ) => void;
  disabled?: boolean;
  cwd?: string;
  selectionForProvider: (provider: string, previous?: Selection) => Selection;
  trigger?: ReactElement;
  label?: string;
}) {
  const { t } = useTranslation();
  const queryClient = useQueryClient();
  const [search, setSearch] = useState("");
  const [favorites, setFavorites] = useState<boolean>();
  const effortList = useRef<HTMLDivElement>(null);
  const effortListId = useId();
  const input = useRef<HTMLInputElement>(null);
  const previous = useRef<Record<string, Selection>>({});
  const pendingEffort = useRef<
    { provider: string; source: EffortSource } | undefined
  >(undefined);
  const runtime = providers?.find((item) => item.id === value.provider);
  const readyProviders =
    providers?.filter(
      (item) => item.available && item.installed && !item.error,
    ) ?? [];
  const runtimeUnavailable =
    !!providers && !readyProviders.some((item) => item.id === value.provider);
  const models = catalog.data?.models ?? [];
  const selected = selectedModel(value, catalog.data);
  const starred = useStarredModelsByProvider(
    providers?.map(({ id }) => id) ?? [value.provider],
  );
  const browsingFavorites =
    (favorites ??
      (preferFavorites &&
        !runtimeUnavailable &&
        !runtime?.hiddenModels?.includes(value.model) &&
        starred.get(value.provider)?.has(value.model) === true)) &&
    readyProviders.length > 0;
  const favoriteProviders =
    open && browsingFavorites
      ? readyProviders.filter(({ id }) => starred.get(id)?.size)
      : [];
  const favoriteCatalogs = useQueries({
    queries: favoriteProviders.map(({ id }) => ({
      ...modelsQuery(id, cwd),
      enabled: open,
    })),
  });
  const sources = !open
    ? []
    : browsingFavorites
      ? favoriteProviders.map((runtime, index) => ({
          provider: runtime.id,
          runtime,
          catalog: favoriteCatalogs[index],
        }))
      : runtimeUnavailable
        ? []
        : [{ provider: value.provider, runtime, catalog }];
  const query = search.trim().toLocaleLowerCase();
  const visible = sources.flatMap(({ provider, runtime, catalog }) => {
    const runtimeName = runtime
      ? connectionName(runtime, providers ?? [], t)
      : provider;
    const hidden = new Set(runtime?.hiddenModels);
    return (catalog.data?.models ?? [])
      .filter((model) => !hidden.has(model.id))
      .map((model) => ({
        model,
        provider,
        runtimeName,
        starred: starred.get(provider)?.has(model.id) ?? false,
      }))
      .filter(
        (entry) =>
          (!browsingFavorites || entry.starred) &&
          [
            entry.model.name,
            ...modelSearchAliases(entry.model),
            ...(browsingFavorites ? [runtimeName] : []),
          ]
            .join(" ")
            .toLocaleLowerCase()
            .includes(query),
      )
      .sort((a, b) => Number(b.starred) - Number(a.starred));
  });
  const refresh = (provider: string) => {
    void refreshModels(provider, cwd, queryClient).catch(() => {}); // The query error is rendered in the picker.
  };
  const changeOpen = (next: boolean) => {
    onOpenChange(next);
    // A saved comparison can be retried without discovery. Load its catalog only for editing.
    if (next && !catalog.isEnabled && !runtimeUnavailable)
      void catalog.refetch();
    if (!next) setSearch("");
  };
  function returnToComposer() {
    changeOpen(false);
    onReturnToComposer?.();
  }
  function currentEffortSource(): EffortSource | undefined {
    const effectiveEffort =
      value.effort || (selected ? modelSelection(value, selected).effort : "");
    if (
      effectiveEffort &&
      isMeaningfulEffortSource(effectiveEffort, selected?.efforts)
    ) {
      return {
        effort: effectiveEffort,
        ...(selected?.efforts.length ? { efforts: selected.efforts } : {}),
      };
    }
    if (pendingEffort.current?.provider === value.provider) {
      return pendingEffort.current.source;
    }
    return effortHabit;
  }
  const commitResolvedPendingEffort = useEffectEvent(
    (resolved: Selection, modelEfforts: readonly string[]) => {
      onChange(resolved, false, { modelEfforts });
    },
  );
  useEffect(() => {
    const pending = pendingEffort.current;
    if (
      !pending ||
      pending.provider !== value.provider ||
      catalog.isPending ||
      catalog.data?.provider !== value.provider
    ) {
      return;
    }
    const target = selectedModel(value, catalog.data);
    if (!target || target.requiresVersion) return;
    pendingEffort.current = undefined;
    if (!target.efforts.length || value.effort) return;
    const resolved = modelSelection(value, target, pending.source);
    if (resolved.effort !== value.effort || resolved.model !== value.model) {
      commitResolvedPendingEffort(resolved, target.efforts);
    }
  }, [catalog.data, catalog.isPending, value]);
  function selectProvider(provider: string) {
    if (provider === value.provider) return value;
    previous.current[value.provider] = value;
    return selectionForProvider(provider, previous.current[provider]);
  }
  function activateModel(
    { model, provider }: ModelEntry,
    focusEffort?: boolean,
  ) {
    const sameProvider = provider === value.provider;
    const base = selectProvider(provider);
    let next: Selection;
    if (sameProvider && model.id === value.model) {
      next = modelSelection(base, model);
    } else if (!sameProvider && base.model === model.id && base.effort) {
      next = modelSelection(base, model);
    } else {
      const targetModels = sources.find((entry) => entry.provider === provider)
        ?.catalog.data?.models;
      const baseModel = base.model
        ? targetModels?.find((item) => item.id === base.model)
        : undefined;
      const source =
        currentEffortSource() ??
        (base.effort
          ? {
              effort: base.effort,
              ...(baseModel?.efforts.length
                ? { efforts: baseModel.efforts }
                : {}),
            }
          : undefined);
      next = modelSelection(base, model, source);
    }
    pendingEffort.current = undefined;
    onChange(next, browsingFavorites, { modelEfforts: model.efforts });
    if (!model.efforts.length && !modelSpeeds(model).length) returnToComposer();
    else if (focusEffort)
      requestAnimationFrame(() => effortList.current?.focus());
  }
  const effortLabel = (effort: string) =>
    t(`models.effort.${effort}`, { defaultValue: effort });
  const runtimeName = runtime
    ? connectionName(runtime, providers ?? [], t)
    : value.provider;
  const namedConnections = readyProviders.some((p) =>
    hasConnectionLabel(p, providers ?? []),
  );
  const usageByProviderId = useCachedProviderUsages(readyProviders);
  const readyCountByType = new Map<string, number>();
  for (const p of readyProviders) {
    readyCountByType.set(p.type, (readyCountByType.get(p.type) ?? 0) + 1);
  }
  const runtimeChoices = [
    {
      id: "favorites",
      name: t("models.favorites"),
      tooltip: t("models.favorites"),
      icon: <Star size={17} fill="currentColor" aria-hidden="true" />,
      remainingPercent: null as number | null,
      stale: false,
    },
    ...readyProviders.map((provider) => {
      const name = connectionName(provider, providers ?? [], t);
      const hasMultiOfType = (readyCountByType.get(provider.type) ?? 0) >= 2;
      const usage = usageByProviderId.get(provider.id);
      const remaining =
        hasMultiOfType && usage
          ? subscriptionRemainingPercent(usage.windows, provider.type)
          : null;
      const meta =
        hasMultiOfType && usage ? formatSubscriptionMeta(usage, name) : "";
      const tooltipParts = [name];
      if (meta) tooltipParts.push(meta);
      if (remaining !== null) {
        tooltipParts.push(
          t("usage.remaining", { percent: `${remaining}%` }),
        );
      }
      return {
        id: `provider:${provider.id}`,
        name,
        tooltip: tooltipParts.join(" · "),
        icon: <RuntimeIcon provider={provider} size={17} />,
        remainingPercent: remaining,
        stale: Boolean(usage?.stale),
      };
    }),
  ];
  const rawModelName = (selected?.name || value.model).trim();
  const modelName = rawModelName || t("composer.command.model");
  const compactModelName = rawModelName
    ? compactModelDisplayName(rawModelName)
    : modelName;
  const current = visible.find((entry) => isCurrent(entry, value));
  const effortModel =
    current?.model.efforts.length && !current.model.requiresVersion
      ? current.model
      : undefined;
  const currentEffort = effortModel
    ? modelSelection(
        value,
        effortModel,
        !value.effort && pendingEffort.current?.provider === value.provider
          ? pendingEffort.current.source
          : undefined,
      ).effort
    : "";
  const setupMessage = runtimeUnavailable
    ? readyProviders.length
      ? t("models.runtimeNeedsSetup", { runtime: runtimeName })
      : t("models.noRuntimes")
    : catalog.data === null
      ? t("models.runtimeNotFound")
      : catalog.data && !models.length
        ? t("providers.noModels")
        : "";
  const needsSetup = !!setupMessage || (!!catalog.error && !models.length);
  const listNeedsSetup = needsSetup && !browsingFavorites;
  const loading = sources.some(({ catalog }) => catalog.isPending);
  const errors = sources.filter(({ catalog }) => catalog.error);
  function configure(action: () => void) {
    changeOpen(false);
    action();
  }
  const availableSpeeds = modelSpeeds(selected);
  const currentSpeed = selected
    ? resolveModelSpeed(value, selected)
    : selectionSpeed(value);
  const triggerSpeed =
    selected && !catalog.data?.provisional
      ? resolveModelSpeed(value, selected)
      : selectionSpeed(value);
  const showFooter =
    !needsSetup && (availableSpeeds.length > 0 || !!catalog.data);
  return (
    <Popover open={open} onOpenChange={changeOpen}>
      <PopoverTrigger asChild>
        {trigger ?? (
          <InputGroupButton
            variant="ghost"
            size="sm"
            className="model-trigger"
            disabled={disabled}
            aria-label={t("models.choose")}
            title={`${runtimeName} · ${modelName}`}
          >
            <RuntimeIcon provider={value.provider} />
            <span className="model-trigger-name composer-action-detail">
              {runtime && hasConnectionLabel(runtime, providers ?? [])
                ? `${runtimeName} · ${compactModelName}`
                : compactModelName}
            </span>
            {value.effort && (
              <span className="model-trigger-effort composer-action-detail">
                {effortLabel(value.effort)}
              </span>
            )}
            {triggerSpeed === "fast" && (
              <Zap
                size={14}
                aria-hidden="true"
                data-speed="fast"
                className="fast-icon composer-action-detail"
              />
            )}
            {triggerSpeed === "ultrafast" && (
              <UltrafastIcon
                size={14}
                data-speed="ultrafast"
                className="fast-icon ultrafast-icon composer-action-detail"
              />
            )}
            <ChevronDown size={12} className="composer-action-detail" />
          </InputGroupButton>
        )}
      </PopoverTrigger>
      {open && (
        <PopoverContent
          className="model-picker"
          side="top"
          align="end"
          aria-label={label ?? t("models.choose")}
        onOpenAutoFocus={(event) => {
          if (initialFocus === "effort" && effortList.current) {
            event.preventDefault();
            const target =
              effortList.current.querySelector<HTMLButtonElement>(
                '[data-state="on"], [aria-checked="true"]',
              ) ?? effortList.current.querySelector<HTMLButtonElement>("button");
            (target ?? effortList.current).focus();
            return;
          }
          if (input.current) {
            event.preventDefault();
            input.current.focus();
          }
        }}
        onEscapeKeyDown={(event) => {
          event.preventDefault();
          returnToComposer();
        }}
        onCloseAutoFocus={(event) => {
          if (onReturnToComposer) event.preventDefault();
        }}
      >
        <div className="model-picker-body">
          {!!readyProviders.length && (
            <TooltipProvider delayDuration={300}>
              <RadioGroup.Root
                className="runtime-rail"
                data-named={namedConnections || undefined}
                aria-label={t("models.runtime")}
                orientation="vertical"
                disabled={disabled}
                value={
                  browsingFavorites ? "favorites" : `provider:${value.provider}`
                }
                onValueChange={(next) => {
                  setSearch("");
                  setFavorites(next === "favorites");
                  if (next === "favorites") return;
                  const provider = next.slice("provider:".length);
                  if (provider !== value.provider) {
                    const nextSelection = selectProvider(provider);
                    const effortSource = !nextSelection.effort
                      ? currentEffortSource()
                      : undefined;
                    pendingEffort.current = effortSource
                      ? { provider, source: effortSource }
                      : undefined;
                    onChange(nextSelection, false, { effortSource });
                  }
                }}
              >
                {runtimeChoices.map(
                  ({ id, name, tooltip, icon, remainingPercent, stale }) => (
                    <Tooltip key={id}>
                      <TooltipTrigger asChild>
                        <RadioGroup.Item
                          value={id}
                          className="runtime-choice"
                          aria-label={tooltip}
                        >
                          {icon}
                          {namedConnections && (
                            <span className="min-w-0 flex-1 truncate">
                              {name}
                            </span>
                          )}
                          {namedConnections && remainingPercent !== null && (
                            <span
                              className="runtime-choice-quota tabular-nums"
                              data-tone={
                                stale
                                  ? "stale"
                                  : remainingPercent <= 10
                                    ? "critical"
                                    : remainingPercent <= 25
                                      ? "warn"
                                      : "normal"
                              }
                            >
                              {remainingPercent}%
                            </span>
                          )}
                        </RadioGroup.Item>
                      </TooltipTrigger>
                      <TooltipContent side="left" sideOffset={8}>
                        {tooltip}
                      </TooltipContent>
                    </Tooltip>
                  ),
                )}
              </RadioGroup.Root>
            </TooltipProvider>
          )}
          <div className="model-catalog">
            {(browsingFavorites || !runtimeUnavailable) && (
              <InputGroup className="model-search">
                <InputGroupAddon>
                  <Search />
                </InputGroupAddon>
                <InputGroupInput
                  ref={input}
                  aria-label={t("models.search")}
                  placeholder={t("models.search")}
                  value={search}
                  onChange={(event) => setSearch(event.target.value)}
                  onKeyDown={(event) => {
                    if (event.key === "ArrowDown") {
                      event.preventDefault();
                      event.currentTarget
                        .closest(".model-catalog")
                        ?.querySelector<HTMLButtonElement>(
                          ".model-choice:not(:disabled)",
                        )
                        ?.focus();
                    }
                  }}
                />
                {!browsingFavorites && (
                  <InputGroupAddon align="inline-end">
                    {onConfigureRuntime && !needsSetup && (
                      <InputGroupButton
                        variant="ghost"
                        size="icon-xs"
                        aria-label={t("models.configureRuntime")}
                        title={t("models.configureRuntime")}
                        onClick={() => configure(onConfigureRuntime)}
                      >
                        <Settings2 />
                      </InputGroupButton>
                    )}
                    <InputGroupButton
                      variant="ghost"
                      size="icon-xs"
                      aria-label={t("models.refresh")}
                      title={t("models.refresh")}
                      disabled={catalog.isFetching}
                      onClick={() => refresh(value.provider)}
                    >
                      <RefreshCw
                        className={
                          catalog.isFetching ? "animate-spin" : undefined
                        }
                      />
                    </InputGroupButton>
                  </InputGroupAddon>
                )}
              </InputGroup>
            )}
            <div className="model-catalog-lists">
              <div className="model-list-scroll">
                {errors.map(({ provider, catalog }) => (
                  <ErrorNotice
                    key={provider}
                    error={catalog.error}
                    retry={() => refresh(provider)}
                  />
                ))}
                {listNeedsSetup ? (
                  <div className="model-catalog-state flex flex-col items-start gap-2">
                    {setupMessage && <span role="status">{setupMessage}</span>}
                    {onConfigureRuntime && (
                      <Button
                        type="button"
                        variant="outline"
                        size="sm"
                        onClick={() => configure(onConfigureRuntime)}
                      >
                        {t("connections.manage")}
                      </Button>
                    )}
                  </div>
                ) : (
                  <>
                    {(!loading || visible.length > 0) && (
                      <ModelList
                        key={
                          browsingFavorites
                            ? "favorites"
                            : `provider:${value.provider}`
                        }
                        models={visible}
                        value={value}
                        effortListId={effortModel ? effortListId : undefined}
                        favorites={browsingFavorites}
                        disabled={disabled}
                        onActivate={activateModel}
                        onRemoveFavorite={() => {
                          setFavorites(true);
                          input.current?.focus();
                        }}
                      />
                    )}
                    {loading && <Loading />}
                    {!loading &&
                      visible.length === 0 &&
                      errors.length === 0 && (
                        <div className="model-catalog-state">
                          {t(
                            browsingFavorites && !query
                              ? "models.noFavorites"
                              : "models.noMatches",
                          )}
                        </div>
                      )}
                  </>
                )}
              </div>
              {effortModel && !listNeedsSetup && (
                <div className="model-efforts" id={effortListId}>
                  <span className="model-option-label">
                    {t("models.reasoning")}
                  </span>
                  <ToggleGroup
                    key={JSON.stringify([value.provider, effortModel.id])}
                    ref={effortList}
                    type="single"
                    role="radiogroup"
                    orientation="vertical"
                    aria-label={t("models.reasoning")}
                    aria-description={effortModel.name}
                    size="sm"
                    spacing={1}
                    className="w-full"
                    value={currentEffort}
                    disabled={disabled}
                    onKeyDown={(event) => {
                      if (event.key === "ArrowLeft") {
                        event.preventDefault();
                        event.currentTarget
                          .closest(".model-catalog")
                          ?.querySelector<HTMLButtonElement>(
                            '.model-choice[aria-current="true"]',
                          )
                          ?.focus();
                      }
                    }}
                  >
                    {effortModel.efforts.map((effort) => (
                      <ToggleGroupItem
                        key={effort}
                        ref={
                          effort === currentEffort ? revealCurrent : undefined
                        }
                        value={effort}
                        className="justify-between"
                        onClick={() => {
                          pendingEffort.current = undefined;
                          onChange(
                            {
                              ...modelSelection(value, effortModel),
                              effort,
                            },
                            undefined,
                            { modelEfforts: effortModel.efforts },
                          );
                          returnToComposer();
                        }}
                      >
                        <span className="truncate" title={effortLabel(effort)}>
                          {effortLabel(effort)}
                        </span>
                        {effort === currentEffort && (
                          <Check aria-hidden="true" />
                        )}
                      </ToggleGroupItem>
                    ))}
                  </ToggleGroup>
                </div>
              )}
            </div>
          </div>
        </div>
        {showFooter && (
          <div className="model-picker-footer">
            {availableSpeeds.length > 0 && (
              <>
                <span className="model-option-label">{t("models.speed")}</span>
                <RadioGroup.Root
                  className="model-options"
                  aria-label={t("models.speed")}
                  orientation="horizontal"
                  disabled={disabled}
                  value={currentSpeed || "standard"}
                  onValueChange={(next) => {
                    const speed: SpeedTier =
                      next === "fast" || next === "ultrafast" ? next : "";
                    onChange(withSpeed(value, speed));
                  }}
                >
                  <RadioGroup.Item value="standard">
                    {t("models.standard")}
                  </RadioGroup.Item>
                  {availableSpeeds.includes("fast") && (
                    <RadioGroup.Item value="fast" title={t("models.fastCost")}>
                      <Zap size={14} aria-hidden="true" />
                      {t("models.fast")}
                    </RadioGroup.Item>
                  )}
                  {availableSpeeds.includes("ultrafast") && (
                    <RadioGroup.Item
                      value="ultrafast"
                      title={t("models.ultrafastCost")}
                    >
                      <UltrafastIcon size={14} />
                      {t("models.ultrafast")}
                    </RadioGroup.Item>
                  )}
                </RadioGroup.Root>
              </>
            )}
            {catalog.data && (
              <span className="model-runtime-name" title={runtimeName}>
                {runtimeName}
              </span>
            )}
          </div>
        )}
        </PopoverContent>
      )}
    </Popover>
  );
});
