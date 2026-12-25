import { useState } from "react";
import { useQuery, type QueryClient } from "@tanstack/react-query";
import { AlertTriangle, RotateCcw } from "lucide-react";
import { useTranslation } from "react-i18next";
import { fetchLocalOverview, localQueryClient } from "@/api/client";
import { useHost } from "@/api/hostContext";
import type {
  Agent,
  Catalog,
  Overview,
  Selection,
} from "@/api/types.gen";
import { Button } from "@/components/ui/button";
import { ModelPicker } from "@/features/chat/ModelPicker";
import {
  modelSelection,
  selectedModel,
  useComposerModel,
} from "@/features/chat/useComposerModel";
import {
  isAgentPermissionSupported,
  isAskPermission,
  recommendedUnattendedPermission,
  resolveAgentPermissionForCatalog,
  resolveAgentPermissionResolution,
} from "@/features/runtime/permissionMapping";
import {
  PermissionMenu,
  permissionLabel,
  permissionResolutionNotice,
} from "@/features/runtime/Permissions";
import { modelsQuery } from "@/features/runtime/queries";
import {
  agentProfileSelection,
  selectionForAgentProvider,
  useRuntimePreferences,
} from "@/features/runtime/runtimePreferences";
import { selectionSpeed, withSpeed } from "@/features/runtime/speed";
import { primaryDirectory } from "@/features/worktrees/scope";

function resolveCandidate(agent: Agent, value?: Selection): Selection {
  const base = agentProfileSelection(agent.profile);
  if (!value) return { ...base, permission: "" };
  const provider = value.provider || base.provider;
  const sameProvider = provider === base.provider;
  const model = value.model || (sameProvider ? base.model : "");
  const sameModel = sameProvider && (!value.model || value.model === base.model);
  const speed =
    value.speed !== undefined || value.fast !== undefined
      ? selectionSpeed(value)
      : sameModel
        ? selectionSpeed(base)
        : "";
  return withSpeed(
    {
      provider,
      model,
      permission: value.permission || "",
      effort: value.effort || (sameModel ? base.effort : ""),
      fast: false,
    },
    speed,
  );
}

export function snapshotAgentSelection(
  agent: Agent,
  cwdOverride?: string,
  client: QueryClient = localQueryClient,
): Selection {
  const cwd = cwdOverride ?? primaryDirectory(agent.profile);
  const base = agentProfileSelection(agent.profile);
  const catalog = base.provider
    ? client.getQueryData<Catalog | null>(
        modelsQuery(base.provider, cwd).queryKey,
      )
    : undefined;
  const model = selectedModel(base, catalog);
  const resolved =
    model && (!base.model || !catalog?.provisional)
      ? modelSelection(base, model)
      : base;
  const permission = resolveAgentPermissionForCatalog(
    agent.profile.permission,
    catalog,
  );
  return withSpeed(
    {
      provider: resolved.provider,
      model: resolved.model,
      effort: resolved.effort,
      fast: false,
      permission,
    },
    selectionSpeed(resolved),
  );
}

export function lockAutomationSelection(
  agent: Agent | undefined,
  value?: Selection,
  cwdOverride?: string,
  client: QueryClient = localQueryClient,
): Selection | undefined {
  if (!agent) return value;
  const cwd = cwdOverride ?? primaryDirectory(agent.profile);
  const candidate = resolveCandidate(agent, value);
  const catalog = candidate.provider
    ? client.getQueryData<Catalog | null>(
        modelsQuery(candidate.provider, cwd).queryKey,
      )
    : undefined;
  const model = selectedModel(candidate, catalog);
  const resolved =
    model && (!candidate.model || !catalog?.provisional)
      ? modelSelection(candidate, model)
      : candidate;
  const permission =
    candidate.permission ||
    resolveAgentPermissionForCatalog(agent.profile.permission, catalog);
  return withSpeed(
    {
      provider: resolved.provider,
      model: resolved.model,
      effort: resolved.effort,
      fast: false,
      permission,
    },
    selectionSpeed(resolved),
  );
}

export function hasSelectionOverride(value?: Selection): boolean {
  if (!value) return false;
  return Boolean(
    value.provider ||
      value.model ||
      value.permission ||
      value.effort ||
      selectionSpeed(value),
  );
}

const selectDefaultPermissionMode = (overview: Overview) =>
  overview.permissionSettings?.defaultMode;

export function useAutomationRuntime(
  agent: Agent | undefined,
  value?: Selection,
  cwdOverride?: string,
) {
  const overview = useQuery({
    queryKey: ["overview"],
    queryFn: fetchLocalOverview,
    staleTime: Infinity,
    enabled: !!agent,
    select: selectDefaultPermissionMode,
  });
  const defaultPermissionMode = overview.data ?? "auto";
  const cwd = cwdOverride ?? (agent ? primaryDirectory(agent.profile) : "");
  const candidate: Selection = agent
    ? resolveCandidate(agent, value)
    : { provider: "", model: "", permission: "", effort: "", fast: false };
  const modelState = useComposerModel(candidate, cwd);
  const effectivePermission =
    candidate.permission ||
    (agent
      ? resolveAgentPermissionForCatalog(
          agent.profile.permission,
          modelState.catalog.data,
        )
      : "");
  const askMode = Boolean(
    effectivePermission && isAskPermission(modelState.catalog.data, effectivePermission),
  );
  const recommended = recommendedUnattendedPermission(
    modelState.catalog.data,
    defaultPermissionMode,
  );
  return {
    ...modelState,
    cwd,
    candidate,
    effectivePermission,
    askMode,
    recommended,
  };
}

export function AutomationAskWarning({
  providerType,
  recommendedLabel,
  onSwitch,
  disabled,
  compact,
}: {
  providerType?: string;
  recommendedLabel?: string;
  onSwitch?: () => void;
  disabled?: boolean;
  compact?: boolean;
}) {
  const { t } = useTranslation();
  return (
    <div
      className="automation-ask-warning"
      data-compact={compact || undefined}
      role="status"
      data-provider-type={providerType}
    >
      <AlertTriangle className="size-3.5 shrink-0" aria-hidden="true" />
      <span className="min-w-0 flex-1">
        {t(
          compact
            ? "automations.askPermissionShort"
            : "automations.askPermissionWarning",
        )}
      </span>
      {recommendedLabel && onSwitch && (
        <Button
          type="button"
          size="xs"
          variant="outline"
          disabled={disabled}
          className="automation-ask-switch-btn shrink-0"
          onClick={onSwitch}
        >
          {t("automations.switchPermissionTo", { mode: recommendedLabel })}
        </Button>
      )}
    </div>
  );
}

export function AutomationRuntimeControls({
  agent,
  cwd: cwdOverride,
  value,
  onChange,
  disabled,
  compact,
  showWarning = true,
  showReset = true,
  lockOnReset = false,
  idPrefix,
}: {
  agent?: Agent;
  cwd?: string;
  value?: Selection;
  onChange: (next?: Selection) => void;
  disabled?: boolean;
  compact?: boolean;
  showWarning?: boolean;
  showReset?: boolean;
  lockOnReset?: boolean;
  idPrefix?: string;
}) {
  const { t } = useTranslation();
  const host = useHost();
  const [modelOpen, setModelOpen] = useState(false);
  const preferences = useRuntimePreferences(agent?.id ?? "");
  const {
    providers,
    runtime,
    catalog,
    selection,
    cwd,
    candidate,
    effectivePermission,
    askMode,
    recommended,
    runtimeUnavailable,
    modelUnavailable,
  } = useAutomationRuntime(agent, value, cwdOverride);

  if (!agent) return null;

  const preferFavorites =
    preferences?.favoriteSelections?.[selection.provider] === selection.model;
  const agentLatest = snapshotAgentSelection(agent, cwd, host.client);
  const differsFromAgent =
    selection.provider !== agentLatest.provider ||
    selection.model !== agentLatest.model ||
    selection.effort !== agentLatest.effort ||
    selectionSpeed(selection) !== selectionSpeed(agentLatest) ||
    effectivePermission !== agentLatest.permission;
  const showSyncButton =
    showReset && (lockOnReset ? differsFromAgent : hasSelectionOverride(value));
  const recommendedLabel = recommended
    ? permissionLabel(t, runtime?.type, recommended.id, recommended.name)
    : undefined;

  function applyModel(next: Selection) {
    const providerChanged = next.provider !== candidate.provider;
    let nextPermission = value?.permission || effectivePermission;
    if (providerChanged) {
      const nextCatalog = host.client.getQueryData<Catalog | null>(
        modelsQuery(next.provider, cwd).queryKey,
      );
      nextPermission = resolveAgentPermissionForCatalog(
        agent!.profile.permission,
        nextCatalog,
      );
    }
    onChange(
      withSpeed(
        {
          provider: next.provider,
          model: next.model,
          effort: next.effort,
          fast: false,
          permission: nextPermission,
        },
        selectionSpeed(next),
      ),
    );
  }

  function applyPermission(nextPermission: string) {
    onChange(
      withSpeed(
        {
          provider: selection.provider,
          model: selection.model,
          effort: selection.effort,
          fast: false,
          permission: nextPermission,
        },
        selectionSpeed(selection),
      ),
    );
  }

  const hasPermissionOptions = Boolean(catalog.data?.permissions.length);
  const policyResolution = resolveAgentPermissionResolution(
    agent.profile.permission,
    catalog.data,
  );
  const runtimeError = runtimeUnavailable
    ? t("composer.runtimeDisabled")
    : modelUnavailable
      ? t("composer.modelUnavailable")
      : !candidate.permission &&
          !isAgentPermissionSupported(agent.profile.permission, catalog.data)
        ? t(
            hasPermissionOptions
              ? "permissions.policyUnavailable"
              : "permissions.policyUnavailableNoModes",
          )
        : "";
  const permissionNotice =
    !candidate.permission && !catalog.data?.provisional
      ? permissionResolutionNotice(
          t,
          agent.profile.permission,
          policyResolution,
        )
      : undefined;

  return (
    <>
      <div
        className="automation-runtime-controls"
        data-compact={compact || undefined}
      >
        <ModelPicker
          key={`${agent.id}:${selection.provider}`}
          providers={providers}
          catalog={catalog}
          cwd={cwd}
          open={modelOpen}
          onOpenChange={setModelOpen}
          value={selection}
          preferFavorites={preferFavorites}
          effortHabit={preferences?.effortHabit}
          selectionForProvider={(provider, previous) =>
            selectionForAgentProvider(
              agent.profile,
              provider,
              preferences,
              previous,
            )
          }
          onChange={applyModel}
          disabled={disabled}
        />
        <PermissionMenu
          id={idPrefix ? `${idPrefix}-permission` : undefined}
          providerType={runtime?.type}
          permissions={catalog.data?.permissions}
          legacyPermissions={catalog.data?.legacyPermissions}
          value={effectivePermission}
          onChange={applyPermission}
          disabled={disabled}
          nextTurn={false}
          notice={permissionNotice}
          showLabel
          compact={compact}
          side="bottom"
          align="end"
          className="automation-permission-trigger"
        />
        {showSyncButton && (
          <Button
            type="button"
            size="icon-xs"
            variant="ghost"
            disabled={disabled}
            aria-label={t("automations.resetRuntime")}
            title={t("automations.resetRuntime")}
            onClick={() =>
              onChange(
                lockOnReset ? snapshotAgentSelection(agent, cwd) : undefined,
              )
            }
          >
            <RotateCcw className="size-3.5" aria-hidden="true" />
          </Button>
        )}
      </div>
      {runtimeError && (
        <p className="automation-runtime-full text-xs text-destructive" role="alert">
          {runtimeError}
        </p>
      )}
      {showWarning && askMode && (
        <div className="automation-runtime-full">
          <AutomationAskWarning
            providerType={runtime?.type}
            recommendedLabel={recommendedLabel}
            disabled={disabled}
            compact={compact}
            onSwitch={
              recommended ? () => applyPermission(recommended.id) : undefined
            }
          />
        </div>
      )}
    </>
  );
}
