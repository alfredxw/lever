import { useState } from "react";
import { useQueries } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import type { ModelInfo, ProviderInfo, ModelTarget } from "@/api/types.gen";
import { RuntimeIcon } from "@/components/RuntimeIcon";
import { SearchableSelect } from "@/components/ui/searchable-select";
import { nodeApi } from "@/features/nodes/nodes";
import {
  modelDescription,
  modelSearchAliases,
} from "@/features/runtime/modelLabels";
import { connectionName } from "@/features/runtime/connections";
import {
  modelsQuery,
  useRuntimeProbesEnabled,
} from "@/features/runtime/queries";

type RemoteChoice = {
  id: string;
  name: string;
  available?: boolean;
  type?: string;
  capabilities?: { mcp: boolean };
};

export function ModelTargetRow(
  props: {
    purpose: "backgroundTopic" | "subagent";
    mainProvider: string;
    value?: ModelTarget;
    onChange: (model?: ModelTarget) => void;
  } & (
    | { providers: ProviderInfo[]; cwd: string }
    | { providers: RemoteChoice[]; nodeId: string }
  ),
) {
  const { value, onChange } = props;
  const { t } = useTranslation();
  const [open, setOpen] = useState(false);
  const probes = useRuntimeProbesEnabled();
  const enabled = (provider: string) =>
    probes && (open || value?.provider === provider);
  const local =
    "cwd" in props
      ? props.providers.filter((p) => p.available && p.installed && !p.error)
      : [];
  const remote =
    "nodeId" in props ? props.providers.filter((p) => p.available) : [];
  const localCatalogs = useQueries({
    queries: local.map(({ id }) => ({
      ...modelsQuery(id, "cwd" in props ? props.cwd : ""),
      enabled: enabled(id),
    })),
  });
  const nodeId = "nodeId" in props ? props.nodeId : "";
  const remoteCatalogs = useQueries({
    queries: remote.map(({ id }) => ({
      queryKey: ["node", nodeId, "models", id],
      queryFn: () =>
        nodeApi<ModelInfo[]>(
          nodeId,
          `/providers/${encodeURIComponent(id)}/models`,
        ),
      enabled: enabled(id),
      retry: false,
    })),
  });
  const ready = [...local, ...remote];
  const catalogs = [...localCatalogs, ...remoteCatalogs];
  const options = ready.flatMap((p, i) => {
    const name = local[i] ? connectionName(local[i], local, t) : p.name;
    const hidden = local[i]?.hiddenModels;
    const models =
      localCatalogs[i]?.data?.models ?? remoteCatalogs[i]?.data ?? [];
    return models
      .filter((m) => m.id && !hidden?.includes(m.id))
      .map((m) => ({
        id: JSON.stringify([p.id, m.id]),
        label: `${name} · ${m.name || m.id}`,
        icon: <RuntimeIcon provider={local[i] ?? p.id} size={14} />,
        description: m.requiresVersion
          ? modelDescription(t, m, name)
          : undefined,
        keywords: modelSearchAliases(m),
        disabled: Boolean(m.requiresVersion),
        target: { provider: p.id, model: m.id },
      }));
  });
  const main = props.providers.find((p) => p.id === props.mainProvider);
  const selected = ready.findIndex((p) => p.id === value?.provider);
  const unavailable =
    value &&
    props.providers.length > 0 &&
    (selected === -1 ||
      (catalogs[selected].isSuccess &&
        !catalogs[selected].isFetching &&
        !options.some(
          (o) =>
            o.target.provider === value.provider &&
            o.target.model === value.model &&
            !o.disabled,
        )));
  const topic = props.purpose === "backgroundTopic";
  const label = t(
    topic ? "profile.backgroundTopicModel" : "profile.subagentModel",
  );
  const hint = topic
    ? unavailable
      ? "profile.backgroundTopicUnavailable"
      : "profile.backgroundTopicModelHint"
    : unavailable
      ? "profile.subagentUnavailable"
      : value && main?.capabilities?.mcp === false
        ? "profile.subagentNoTools"
        : value && main?.type !== "codex" && main?.type !== "claude"
          ? "profile.subagentLimited"
          : "profile.subagentModelHint";
  return (
    <div className="profile-panel-row is-responsive">
      <div className="profile-row-copy">
        <span className="profile-row-label">{label}</span>
        <span className="profile-note">{t(hint)}</span>
      </div>
      <SearchableSelect
        label={label}
        searchLabel={t("models.search")}
        emptyLabel={t("models.noMatches")}
        className="w-64 max-w-full"
        value={
          value ? JSON.stringify([value.provider, value.model]) : "default"
        }
        currentLabel={
          value &&
          `${props.providers.find((p) => p.id === value.provider)?.name ?? value.provider} · ${value.model}`
        }
        options={[
          {
            id: "default",
            label: t(
              topic
                ? "profile.backgroundTopicDefault"
                : "profile.subagentDefault",
            ),
          },
          ...options,
          ...catalogs.flatMap((q, i) =>
            q.isFetching || q.isError
              ? [
                  {
                    id: `status:${ready[i].id}`,
                    disabled: true,
                    label: `${ready[i].name} · ${t(q.isFetching ? "common.loading" : "providers.noModels")}`,
                  },
                ]
              : [],
          ),
        ]}
        onOpenChange={setOpen}
        onChange={(id) => onChange(options.find((o) => o.id === id)?.target)}
      />
    </div>
  );
}
