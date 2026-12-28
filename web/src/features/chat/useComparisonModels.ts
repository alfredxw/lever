import { useQueries, type UseQueryResult } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import type { TFunction } from "i18next";
import type {
  Agent,
  Catalog,
  ComparisonContender,
  ComparisonSelection,
  ProviderCapabilities,
  ProviderInfo,
  Selection,
} from "@/api/types.gen";
import { modelsQuery } from "@/features/runtime/queries";
import {
  agentProfileSelection,
  useAgentRuntimePreferences,
} from "@/features/runtime/runtimePreferences";
import { primaryDirectory } from "@/features/worktrees/scope";
import { selectionSpeed, speedDisplayLabel } from "@/features/runtime/speed";
import type { DraftComparisonSlot } from "./composerDraft";
import { modelSelection, selectedModel } from "./useComposerModel";

export function comparisonModelLabel(
  t: TFunction,
  runtime: string,
  choice: ComparisonSelection,
) {
  const model = [choice.modelName, choice.model].find(
    (value) => value && value.toLowerCase() !== "default",
  );
  const effort = choice.effort
    ? t("comparison.effort", {
        effort: t(`models.effort.${choice.effort}`, {
          defaultValue: choice.effort,
        }),
      })
    : t("comparison.runtimeEffort");
  return [
    runtime,
    model || t("comparison.unreportedModel"),
    effort,
    speedDisplayLabel(t, selectionSpeed(choice)),
  ]
    .filter(Boolean)
    .join(" · ");
}

export type ResolvedComparisonSlot = {
  slot: DraftComparisonSlot;
  agent: Agent;
  available: boolean;
  selection?: ComparisonSelection;
  label: string;
  choice: Selection;
  catalog?: UseQueryResult<Catalog | null, Error>;
  cwd: string;
  selectionForProvider: (provider: string, previous?: Selection) => Selection;
  capabilities?: ProviderCapabilities;
};

export type ResolvedComparisonAgent = {
  agent: Agent;
  available: boolean;
  label: string;
  defaultSelection: Selection;
};

export function useComparisonModels(
  agents: Agent[],
  slots: DraftComparisonSlot[] | undefined,
  ownerId: string,
  ownerSelection: Selection,
  providers?: ProviderInfo[],
  options: {
    submitted?: ComparisonContender[];
    sharedCwd?: string;
  } = {},
) {
  const { t } = useTranslation();
  const active = Boolean(slots);
  const preferences = useAgentRuntimePreferences(
    active ? agents.map((agent) => agent.id) : [],
  );
  const prefByAgent = new Map(
    agents.map((agent, index) => [agent.id, preferences[index]] as const),
  );
  const agentById = new Map(agents.map((agent) => [agent.id, agent] as const));
  const catalogs = new Map<
    string,
    ReturnType<typeof modelsQuery> & { enabled: boolean }
  >();

  const makeSelectorForAgent = (agent: Agent) => {
    const preference = prefByAgent.get(agent.id);
    const profileSelection = agentProfileSelection(agent.profile);
    return (provider: string, previous?: Selection): Selection => {
      if (previous) return previous;
      if (agent.id === ownerId && provider === ownerSelection.provider) {
        return ownerSelection;
      }
      if (provider === agent.profile.provider) return profileSelection;
      return {
        provider,
        model: "",
        effort: "",
        fast: false,
        ...preference?.models[provider],
      };
    };
  };

  const slotCandidates = (slots ?? []).flatMap((slot, index) => {
    const agent = agentById.get(slot.agentId);
    if (!agent) return [];
    const selectionForProvider = makeSelectorForAgent(agent);
    const saved = options.submitted?.[index]?.selection;
    const choice =
      saved ??
      slot.selection ??
      (agent.id === ownerId
        ? ownerSelection
        : selectionForProvider(agent.profile.provider));
    const runtime = providers?.find((item) => item.id === choice.provider);
    const cwd = options.sharedCwd ?? primaryDirectory(agent.profile);
    const key = JSON.stringify([choice.provider, cwd]);
    if (!catalogs.has(key)) {
      catalogs.set(key, {
        ...modelsQuery(choice.provider, cwd),
        enabled: !!runtime?.available && !saved,
      });
    }
    return [{ slot, agent, choice, runtime, key, saved, cwd, selectionForProvider }];
  });

  // Slots sharing a runtime and directory share a single catalog query.
  const queryResults = useQueries({ queries: [...catalogs.values()] });
  const byKey = new Map(
    [...catalogs.keys()].map((key, index) => [key, queryResults[index]]),
  );

  const resolvedSlots: ResolvedComparisonSlot[] = slotCandidates.map(
    ({ slot, agent, choice, runtime, key, saved, cwd, selectionForProvider }) => {
      const query = byKey.get(key);
      const model = selectedModel(choice, query?.data);
      let selection = saved;
      if (!selection && model && !model.requiresVersion) {
        const {
          provider,
          model: id,
          effort,
          fast,
          speed,
          permission,
        } = modelSelection(choice, model);
        selection = {
          provider,
          model: id,
          effort,
          fast,
          ...(speed ? { speed } : {}),
          permission,
          modelName: model.resolvedModel || model.name,
        };
      }
      const available = !agent.archived && !!runtime?.available;
      const runtimeName = runtime?.name ?? choice.provider;
      let label = [runtimeName, choice.model].filter(Boolean).join(" · ");
      if (selection) label = comparisonModelLabel(t, runtimeName, selection);
      else if (
        !available ||
        (query && !query.isPending && !query.data?.provisional)
      ) {
        label += ` · ${t("comparison.agentUnavailable")}`;
      } else if (query) {
        label += ` · ${t("common.loading")}`;
      } else if (choice.model && choice.effort) {
        label = comparisonModelLabel(t, runtimeName, choice);
      }
      return {
        slot,
        agent,
        available,
        selection,
        label,
        choice: selection ?? choice,
        catalog: query,
        cwd,
        selectionForProvider,
        capabilities: query?.data?.capabilities ?? runtime?.capabilities,
      };
    },
  );

  const agentOptions: ResolvedComparisonAgent[] = active
    ? agents.map((agent) => {
        const selector = makeSelectorForAgent(agent);
        const defaultSelection =
          agent.id === ownerId
            ? ownerSelection
            : selector(agent.profile.provider);
        const runtime = providers?.find(
          (item) => item.id === defaultSelection.provider,
        );
        const available = !agent.archived && !!runtime?.available;
        const runtimeName = runtime?.name ?? defaultSelection.provider;
        const label = [runtimeName, defaultSelection.model]
          .filter(Boolean)
          .join(" · ");
        return { agent, available, label, defaultSelection };
      })
    : [];

  return { slots: resolvedSlots, agentOptions, makeSelectorForAgent };
}
