import { useEffect, useId, useRef, useState, type ReactNode } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { RefreshCw } from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { APIError, clientApi } from "@/api/client";
import { useHost } from "@/api/hostContext";
import {
  TaskSourceIntakeModeAutoAssign,
  TaskSourceIntakeModeTodo,
  TaskSourceIntakeModeTriage,
  TaskSourceKindBoth,
  TaskSourceKindIssue,
  TaskSourceKindPR,
  type Agent,
  type Project,
  type TaskSource,
  type TaskSourceCreate,
  type TaskSourceIntakeMode,
  type TaskSourceKind,
  type TaskSourceUpdate,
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
  DialogTrigger,
} from "@/components/ui/dialog";
import {
  Field,
  FieldGroup,
  FieldLabel,
  FieldTitle,
} from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { pluginsQuery } from "@/features/plugins/pluginsQuery";
import { HostBadge } from "@/features/nodes/HostScopeMenu";
import { Switch } from "@/components/ui/switch";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import {
  SettingsGroup,
  SettingsRow,
} from "@/features/settings/SettingsControls";
import { ExternalSourceScope } from "./ExternalSourceScope";
import { LarkSourceScope } from "./LarkSourceScope";
import { TaskAgentSelect } from "./TaskAgentSelect";
import { TaskSourceIcon } from "./TaskSourceIcon";

const scopeDialog = "max-h-[calc(100dvh-2rem)] overflow-y-auto sm:max-w-lg";
const externalScopeDialog =
  "flex max-h-[calc(100dvh-2rem)] flex-col overflow-hidden p-0 sm:max-w-2xl";
const taskSourcesKey = ["task-sources"] as const;
const syncKinds = [
  TaskSourceKindIssue,
  TaskSourceKindPR,
  TaskSourceKindBoth,
] as const;
const intakeModes = [
  TaskSourceIntakeModeTriage,
  TaskSourceIntakeModeTodo,
  TaskSourceIntakeModeAutoAssign,
] as const;

const sourceTypeKey = (
  source: Pick<TaskSource, "pluginId" | "contributionId">,
) => source.pluginId + "/" + source.contributionId;

export function useTaskSources(visible: boolean) {
  return useQuery({
    queryKey: taskSourcesKey,
    queryFn: ({ client, signal }) =>
      clientApi<TaskSource[]>(client, "/tasks/sources", undefined, "GET", signal),
    enabled: visible,
    refetchOnWindowFocus: true,
  });
}

export function TaskSourceDetail({
  source,
  agents = [],
  projects = [],
  visible,
  embedded = false,
  showHostBadge = false,
}: {
  source: TaskSource;
  agents?: Agent[];
  projects?: Project[];
  visible: boolean;
  embedded?: boolean;
  showHostBadge?: boolean;
}) {
  const { t } = useTranslation();
  const host = useHost();
  const queryClient = host.client;
  const canEdit =
    !host.isRemote ||
    (host.capabilities.online && host.node?.accessLevel === "admin");
  const refreshTaskSources = () =>
    queryClient.invalidateQueries({ queryKey: taskSourcesKey });
  const refreshSourceFeed = () =>
    Promise.all([
      refreshTaskSources(),
      queryClient.invalidateQueries({ queryKey: ["issues"] }),
    ]);
  const activeAgents = agents.filter((agent) => !agent.archived);
  const projectLinkedAgents = source.projectId
    ? activeAgents.filter((agent) => agent.profile.projectId === source.projectId)
    : [];
  const inheritedProjectAgent =
    projectLinkedAgents.length === 1 ? projectLinkedAgents[0] : undefined;
  const orderedAgents =
    projectLinkedAgents.length > 0
      ? [
          ...projectLinkedAgents,
          ...activeAgents.filter((agent) => agent.profile.projectId !== source.projectId),
        ]
      : activeAgents;
  const defaultAgentId = source.defaultAgentId ?? "";
  const defaultAgent = activeAgents.find((agent) => agent.id === defaultAgentId);
  const archivedDefault = !!defaultAgentId && !defaultAgent;
  const titleId = useId();
  const heading = useRef<HTMLHeadingElement>(null);
  useEffect(() => {
    if (visible && !embedded) heading.current?.focus({ preventScroll: true });
  }, [source.id, visible, embedded]);
  const plugins = useQuery({ ...pluginsQuery, enabled: visible });
  const contribution = plugins.data
    ?.find((plugin) => plugin.id === source.pluginId)
    ?.manifest.contributes.taskSources?.find(
      (type) => type.id === source.contributionId,
    );
  const externalStdio = contribution?.driver === "task-stdio-v1";
  const allowCustomName =
    source.contributionId === "lark-todos" || !!contribution?.customName;
  const typeName =
    contribution?.name ??
    t("tasks.source." + source.contributionId, {
      defaultValue: source.contributionId,
    });
  const [accountLabel, setAccountLabel] = useState("");
  const change = useMutation({
    mutationFn: (update: TaskSourceUpdate) =>
      host.api("/tasks/sources/" + source.id, update, "PUT"),
    onSuccess: (_result, update) =>
      update.syncKind ||
      update.intakeMode ||
      update.defaultAgentId !== undefined ||
      update.projectId !== undefined ||
      update.larkScope ||
      update.config ||
      update.name
        ? refreshSourceFeed()
        : refreshTaskSources(),
    onError: (error) => toast.error(error.message),
  });
  const sync = useMutation({
    mutationFn: () => host.api("/tasks/sources/" + source.id + "/sync", {}),
    onSuccess: refreshTaskSources,
    onError: (error) =>
      toast.error(
        error instanceof APIError && error.code === "task_source_rateLimit"
          ? t("tasks.sourceError.rateLimit")
          : error.message,
      ),
  });
  const syncEnabled = source.enabled && source.pluginEnabled;
  const syncId = useId();
  const kindId = useId();
  const intakeId = useId();
  const projectFieldId = useId();
  const defaultAgentFieldId = useId();
  const [removeOpen, setRemoveOpen] = useState(false);
  const remove = useMutation({
    mutationFn: () => host.api("/tasks/sources/" + source.id, {}, "DELETE"),
    onSuccess: () => {
      queryClient.setQueryData<TaskSource[]>(taskSourcesKey, (items) =>
        items?.filter((item) => item.id !== source.id),
      );
      return refreshSourceFeed();
    },
  });

  return (
    <section
      className={embedded ? "flex flex-col gap-4" : "task-source-view"}
      aria-labelledby={embedded ? undefined : titleId}
    >
      <div className={embedded ? "flex flex-col gap-4" : "task-source-inner"}>
        {!embedded && (
          <header className="task-source-heading">
            <h2
              ref={heading}
              id={titleId}
              tabIndex={-1}
              className="flex items-center gap-2"
            >
              <TaskSourceIcon
                pluginId={source.pluginId}
                contributionId={source.contributionId}
                size={18}
              />
              <span className="truncate">{source.name}</span>
              {showHostBadge && <HostBadge host={host} />}
            </h2>
            <p className="text-xs text-muted-foreground">
              {accountLabel ? `${typeName} · ${accountLabel}` : typeName}
            </p>
            {!canEdit && (
              <p className="mt-1 text-xs text-muted-foreground">
                {t(
                  host.isRemote && !host.capabilities.online
                    ? "hub.device.status.offline"
                    : "hub.devices.readOnly",
                )}
              </p>
            )}
          </header>
        )}
        <fieldset
          disabled={!canEdit}
          className="flex flex-col gap-5 border-0 p-0 m-0 min-w-0"
        >
          {allowCustomName && (
            <SettingsGroup title={t("tasks.sourceGeneral")}>
              <SourceNameRow
                key={source.id}
                name={source.name}
                disabled={change.isPending}
                onChange={(name) => change.mutate({ name })}
              />
            </SettingsGroup>
          )}
          <SettingsGroup title={t("tasks.sourceSyncSettings")}>
            <SettingsRow title={t("tasks.sourceSyncStatus")}>
              <TaskSourceStatus source={source} />
              <Button
                variant="outline"
                size="sm"
                aria-label={t("tasks.syncSource", { name: source.name })}
                disabled={!syncEnabled || source.syncPending || sync.isPending}
                onClick={() => sync.mutate()}
              >
                <RefreshCw
                  data-icon="inline-start"
                  className={
                    syncEnabled && source.syncPending
                      ? "motion-safe:animate-spin"
                      : undefined
                  }
                />
                {t("tasks.syncNow")}
              </Button>
            </SettingsRow>
            <SettingsRow id={syncId} title={t("tasks.sourceAutoSync")}>
              <Switch
                id={syncId}
                checked={source.enabled}
                disabled={change.isPending}
                onCheckedChange={(enabled) => change.mutate({ enabled })}
              />
            </SettingsRow>
            <SettingsRow
              labelId={intakeId}
              title={t("tasks.intakeMode")}
              description={t("tasks.intakeModeHint")}
            >
              <IntakeModePicker
                labelId={intakeId}
                value={source.intakeMode ?? TaskSourceIntakeModeTriage}
                disabled={change.isPending}
                onChange={(intakeMode) => change.mutate({ intakeMode })}
              />
            </SettingsRow>
            {projects.length > 0 && (
              <SettingsRow
                id={projectFieldId}
                title={t("tasks.sourceProject")}
                description={t("tasks.sourceProjectHint")}
              >
                <div className="flex min-w-0 flex-wrap items-center gap-2">
                  <Select
                    value={source.projectId || "__none__"}
                    disabled={change.isPending}
                    onValueChange={(value) => {
                      const nextId = value === "__none__" ? "" : value;
                      if (nextId !== (source.projectId ?? "")) {
                        change.mutate({ projectId: nextId });
                      }
                    }}
                  >
                    <SelectTrigger id={projectFieldId} className="w-56 max-w-full">
                      <SelectValue placeholder={t("tasks.noProject")} />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectGroup>
                        <SelectItem value="__none__">
                          {t("tasks.noProject")}
                        </SelectItem>
                        {projects.map((proj) => (
                          <SelectItem key={proj.id} value={proj.id}>
                            {proj.name}
                          </SelectItem>
                        ))}
                      </SelectGroup>
                    </SelectContent>
                  </Select>
                </div>
              </SettingsRow>
            )}
            <SettingsRow
              id={defaultAgentFieldId}
              title={t("tasks.sourceDefaultAgent")}
              description={
                archivedDefault
                  ? t("tasks.sourceDefaultAgentArchived")
                  : !defaultAgentId && inheritedProjectAgent
                    ? t("tasks.sourceDefaultAgentAutoFromProject", {
                        agent: inheritedProjectAgent.name,
                      })
                    : !defaultAgentId && projectLinkedAgents.length > 1
                      ? t("tasks.sourceDefaultAgentMultiProject", {
                          count: projectLinkedAgents.length,
                        })
                      : t("tasks.sourceDefaultAgentHint")
              }
            >
              <div className="flex min-w-0 flex-wrap items-center gap-2">
                <TaskAgentSelect
                  id={defaultAgentFieldId}
                  agents={orderedAgents}
                  label={t("tasks.sourceDefaultAgent")}
                  placeholder={
                    inheritedProjectAgent
                      ? t("tasks.sourceDefaultAgentFollowProject", {
                          agent: inheritedProjectAgent.name,
                        })
                      : t("tasks.sourceDefaultAgentPlaceholder")
                  }
                  value={defaultAgent?.id}
                  disabled={change.isPending}
                  className="w-56 max-w-full"
                  onChange={(id) => {
                    if (id !== defaultAgentId) {
                      change.mutate({ defaultAgentId: id });
                    }
                  }}
                />
                {defaultAgentId && (
                  <Button
                    type="button"
                    variant="ghost"
                    size="sm"
                    disabled={change.isPending}
                    onClick={() => change.mutate({ defaultAgentId: "" })}
                  >
                    {t("tasks.handoverClearAgent")}
                  </Button>
                )}
              </div>
            </SettingsRow>
            {source.contributionId === "github" && (
              <SettingsRow labelId={kindId} title={t("tasks.syncKind")}>
                <SyncKindPicker
                  labelId={kindId}
                  value={source.syncKind}
                  disabled={change.isPending}
                  onChange={(syncKind) => change.mutate({ syncKind })}
                />
              </SettingsRow>
            )}
          </SettingsGroup>
          {source.contributionId === "lark-todos" && (
            <LarkSourceScope
              source={source}
              visible={visible}
              pending={change.isPending}
              onSave={(_, larkScope) => change.mutate({ larkScope })}
            />
          )}
          {externalStdio && (
            <ExternalSourceScope
              key={source.id}
              pluginId={source.pluginId}
              contributionId={source.contributionId}
              source={source}
              visible={visible}
              pending={change.isPending}
              onAccountChange={setAccountLabel}
              onSave={(config) => change.mutate({ config })}
            />
          )}
          <Dialog
            open={visible && removeOpen}
            onOpenChange={(open) => {
              if (remove.isPending) return;
              if (open) remove.reset();
              setRemoveOpen(open);
            }}
          >
            <DialogTrigger asChild>
              <Button
                variant="destructive"
                size="sm"
                className="self-start"
                disabled={change.isPending}
              >
                {t("tasks.removeSource")}
              </Button>
            </DialogTrigger>
            <DialogContent>
              <DialogHeader>
                <DialogTitle>{t("tasks.removeSource")}</DialogTitle>
                <DialogDescription>
                  {t("tasks.removeSourceConfirm", { name: source.name })}
                </DialogDescription>
              </DialogHeader>
              {remove.error && <ErrorNotice error={remove.error} />}
              <DialogFooter>
                <Button
                  variant="ghost"
                  disabled={remove.isPending}
                  onClick={() => setRemoveOpen(false)}
                >
                  {t("common.cancel")}
                </Button>
                <Button
                  variant="destructive"
                  disabled={remove.isPending || !canEdit}
                  onClick={() => remove.mutate()}
                >
                  {t("tasks.removeSource")}
                </Button>
              </DialogFooter>
            </DialogContent>
          </Dialog>
        </fieldset>
      </div>
    </section>
  );
}

function SourceNameRow({
  name,
  disabled,
  onChange,
}: {
  name: string;
  disabled: boolean;
  onChange: (name: string) => void;
}) {
  const { t } = useTranslation();
  const id = useId();
  // Keep the typed name until the saved name changes, so a rename does not flash back.
  const [edit, setEdit] = useState<{ saved: string; draft: string }>();
  const draft = edit?.saved === name ? edit.draft : undefined;
  return (
    <SettingsRow id={id} title={t("tasks.sourceName")}>
      <Input
        id={id}
        className="w-56 max-w-full"
        maxLength={100}
        value={draft ?? name}
        disabled={disabled}
        onChange={(event) =>
          setEdit({ saved: name, draft: event.target.value })
        }
        onKeyDown={(event) => {
          if (event.key === "Enter") event.currentTarget.blur();
          if (event.key === "Escape") {
            setEdit(undefined);
            event.currentTarget.blur();
          }
        }}
        onBlur={() => {
          const next = draft?.trim();
          if (next && next !== name) onChange(next);
          else setEdit(undefined);
        }}
      />
    </SettingsRow>
  );
}

function TaskSourceStatus({ source }: { source: TaskSource }) {
  const { t, i18n } = useTranslation();
  const lastSynced = source.lastSyncedAt
    ? new Date(source.lastSyncedAt * 1000)
    : undefined;
  const active = source.enabled && source.pluginEnabled;
  const pending = active && source.syncPending;
  const error = active && !pending && source.error;
  const status = !source.pluginEnabled
    ? "tasks.sourcePluginOff"
    : !source.enabled
      ? "tasks.sourcePaused"
      : pending
        ? "tasks.sourceSyncing"
        : !lastSynced && !error
          ? "tasks.sourceWaiting"
          : undefined;
  return (
    <div className="min-w-0 text-xs text-muted-foreground tabular-nums">
      {status && <p role={pending ? "status" : undefined}>{t(status)}</p>}
      {error && (
        <p className="task-source-error" role="status">
          {t("tasks.sourceError." + error, { defaultValue: error })}
        </p>
      )}
      {lastSynced && (
        <time className="block" dateTime={lastSynced.toISOString()}>
          {t("tasks.syncedAt", {
            time: new Intl.DateTimeFormat(i18n.language, {
              dateStyle: "medium",
              timeStyle: "short",
            }).format(lastSynced),
          })}
        </time>
      )}
    </div>
  );
}

function SyncKindPicker({
  labelId,
  value,
  disabled,
  onChange,
}: {
  labelId: string;
  value: TaskSourceKind;
  disabled: boolean;
  onChange: (value: TaskSourceKind) => void;
}) {
  const { t } = useTranslation();
  return (
    <ToggleGroup
      type="single"
      size="sm"
      variant="segmented"
      className="max-w-full flex-wrap"
      aria-labelledby={labelId}
      value={value}
      disabled={disabled}
      onValueChange={(next) => {
        const kind = syncKinds.find((kind) => kind === next);
        if (kind && kind !== value) onChange(kind);
      }}
    >
      {syncKinds.map((kind) => (
        <ToggleGroupItem key={kind} value={kind}>
          {t("tasks.syncKind." + kind)}
        </ToggleGroupItem>
      ))}
    </ToggleGroup>
  );
}

function IntakeModePicker({
  labelId,
  value,
  disabled,
  onChange,
}: {
  labelId: string;
  value: TaskSourceIntakeMode;
  disabled: boolean;
  onChange: (value: TaskSourceIntakeMode) => void;
}) {
  const { t } = useTranslation();
  return (
    <ToggleGroup
      type="single"
      size="sm"
      variant="segmented"
      className="max-w-full flex-wrap"
      aria-labelledby={labelId}
      value={value}
      disabled={disabled}
      onValueChange={(next) => {
        const mode = intakeModes.find((item) => item === next);
        if (mode && mode !== value) onChange(mode);
      }}
    >
      {intakeModes.map((mode) => (
        <ToggleGroupItem key={mode} value={mode}>
          {t("tasks.intakeMode." + mode)}
        </ToggleGroupItem>
      ))}
    </ToggleGroup>
  );
}

export function AddTaskSourceDialog({
  pluginId,
  agents = [],
  projects = [],
  hostPicker,
  onAdded,
  onClose,
  onCloseAutoFocus,
}: {
  pluginId?: string;
  agents?: Agent[];
  projects?: Project[];
  hostPicker?: ReactNode;
  onAdded: (source: TaskSource) => void;
  onClose: () => void;
  onCloseAutoFocus: (event: Event) => void;
}) {
  const { t } = useTranslation();
  const host = useHost();
  const queryClient = host.client;
  const refreshSourceFeed = () =>
    Promise.all([
      queryClient.invalidateQueries({ queryKey: taskSourcesKey }),
      queryClient.invalidateQueries({ queryKey: ["issues"] }),
    ]);
  const activeAgents = agents.filter((agent) => !agent.archived);
  const plugins = useQuery(pluginsQuery);
  const types = (plugins.data ?? [])
    .filter((plugin) => plugin.enabled && (!pluginId || plugin.id === pluginId))
    .flatMap((plugin) =>
      (plugin.manifest.contributes.taskSources ?? []).map((type) => ({
        pluginId: plugin.id,
        contributionId: type.id,
        name: type.name,
        driver: type.driver,
        customName: !!type.customName,
      })),
    );
  const [selection, setSelection] = useState("");
  const [target, setTarget] = useState("");
  const [name, setName] = useState<string>();
  const [suggestedName, setSuggestedName] = useState<string>();
  const [syncKind, setSyncKind] = useState<TaskSourceKind>(TaskSourceKindBoth);
  const [intakeMode, setIntakeMode] = useState<TaskSourceIntakeMode>(
    TaskSourceIntakeModeTriage,
  );
  const [projectId, setProjectId] = useState("");
  const [defaultAgentId, setDefaultAgentId] = useState("");
  const dialogLinkedAgents = projectId
    ? activeAgents.filter((agent) => agent.profile.projectId === projectId)
    : [];
  const dialogInheritedAgent =
    dialogLinkedAgents.length === 1 ? dialogLinkedAgents[0] : undefined;
  const dialogOrderedAgents =
    dialogLinkedAgents.length > 0
      ? [
          ...dialogLinkedAgents,
          ...activeAgents.filter((agent) => agent.profile.projectId !== projectId),
        ]
      : activeAgents;
  const type =
    types.find((item) => sourceTypeKey(item) === selection) ?? types[0];
  const github = type?.contributionId === "github";
  const lark = type?.contributionId === "lark-todos";
  const externalStdio = type?.driver === "task-stdio-v1";
  const add = useMutation({
    mutationFn: (input: TaskSourceCreate) =>
      host.api<TaskSource>("/tasks/sources", input),
    onSuccess: (source) => {
      queryClient.setQueryData<TaskSource[]>(taskSourcesKey, (items = []) => [
        ...items.filter((item) => item.id !== source.id),
        source,
      ]);
      void refreshSourceFeed();
      onAdded(source);
      onClose();
    },
  });
  const canAdd =
    type && !lark && !externalStdio && target.trim() && !add.isPending;
  const addError = add.error;
  const errorNotice = (plugins.error || addError) && (
    <ErrorNotice
      error={
        addError instanceof APIError &&
        addError.code?.startsWith("task_source_")
          ? t(
              "tasks.sourceError." +
                addError.code.slice("task_source_".length),
              { defaultValue: addError.message },
            )
          : (addError ?? plugins.error)
      }
    />
  );

  const typeAndNameFields = type && (
    <FieldGroup
      className={
        externalStdio && types.length > 1 && type.customName
          ? "grid gap-3 sm:grid-cols-[10rem_minmax(0,1fr)]"
          : "gap-4"
      }
    >
      {types.length > 1 && (
        <Field>
          <FieldLabel htmlFor="task-source-type">
            {t("tasks.filterSource")}
          </FieldLabel>
          <Select
            value={sourceTypeKey(type)}
            onValueChange={(value) => {
              setSelection(value);
              setTarget("");
              setName(undefined);
              setSuggestedName(undefined);
              setSyncKind(TaskSourceKindBoth);
              setIntakeMode(TaskSourceIntakeModeTriage);
              setDefaultAgentId("");
              add.reset();
            }}
            disabled={add.isPending}
          >
            <SelectTrigger id="task-source-type" className="w-full">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectGroup>
                {types.map((item) => (
                  <SelectItem
                    key={sourceTypeKey(item)}
                    value={sourceTypeKey(item)}
                  >
                    <span className="flex items-center gap-2">
                      <TaskSourceIcon
                        pluginId={item.pluginId}
                        contributionId={item.contributionId}
                        size={14}
                      />
                      <span>{item.name}</span>
                    </span>
                  </SelectItem>
                ))}
              </SelectGroup>
            </SelectContent>
          </Select>
        </Field>
      )}
      {!lark && !externalStdio && (
        <Field>
          <FieldLabel htmlFor="task-source-target">
            {t(github ? "tasks.githubRepository" : "tasks.sourceTarget")}
          </FieldLabel>
          <Input
            id="task-source-target"
            placeholder={github ? "owner/repo" : undefined}
            autoFocus
            required
            value={target}
            disabled={add.isPending}
            onChange={(event) => {
              setTarget(event.target.value);
              add.reset();
            }}
          />
        </Field>
      )}
      {(lark || (externalStdio && type.customName)) && (
        <Field>
          <FieldLabel htmlFor="task-source-name">
            {t("tasks.sourceName")}
          </FieldLabel>
          <Input
            id="task-source-name"
            maxLength={100}
            placeholder={suggestedName || type.name}
            value={name ?? (externalStdio ? (suggestedName ?? type.name) : type.name)}
            disabled={add.isPending}
            onChange={(event) => {
              setName(event.target.value);
              add.reset();
            }}
          />
        </Field>
      )}
      {github && (
        <Field data-disabled={add.isPending || undefined}>
          <FieldTitle id="task-source-sync-kind">
            {t("tasks.syncKind")}
          </FieldTitle>
          <SyncKindPicker
            labelId="task-source-sync-kind"
            value={syncKind}
            disabled={add.isPending}
            onChange={setSyncKind}
          />
        </Field>
      )}
      <Field data-disabled={add.isPending || undefined}>
        <FieldTitle id="task-source-intake-mode">
          {t("tasks.intakeMode")}
        </FieldTitle>
        <IntakeModePicker
          labelId="task-source-intake-mode"
          value={intakeMode}
          disabled={add.isPending}
          onChange={setIntakeMode}
        />
      </Field>
      {projects.length > 0 && (
        <Field data-disabled={add.isPending || undefined}>
          <FieldLabel htmlFor="task-source-project">
            {t("tasks.sourceProject")}
          </FieldLabel>
          <Select
            value={projectId || "__none__"}
            disabled={add.isPending}
            onValueChange={(value) => setProjectId(value === "__none__" ? "" : value)}
          >
            <SelectTrigger id="task-source-project" className="w-full">
              <SelectValue placeholder={t("tasks.noProject")} />
            </SelectTrigger>
            <SelectContent>
              <SelectGroup>
                <SelectItem value="__none__">{t("tasks.noProject")}</SelectItem>
                {projects.map((proj) => (
                  <SelectItem key={proj.id} value={proj.id}>
                    {proj.name}
                  </SelectItem>
                ))}
              </SelectGroup>
            </SelectContent>
          </Select>
        </Field>
      )}
      {activeAgents.length > 0 && (
        <Field data-disabled={add.isPending || undefined}>
          <FieldLabel htmlFor="task-source-default-agent">
            {t("tasks.sourceDefaultAgent")}
          </FieldLabel>
          <div className="flex min-w-0 items-center gap-2">
            <TaskAgentSelect
              id="task-source-default-agent"
              agents={dialogOrderedAgents}
              label={t("tasks.sourceDefaultAgent")}
              placeholder={
                dialogInheritedAgent
                  ? t("tasks.sourceDefaultAgentFollowProject", {
                      agent: dialogInheritedAgent.name,
                    })
                  : t("tasks.sourceDefaultAgentPlaceholder")
              }
              value={defaultAgentId || undefined}
              disabled={add.isPending}
              className="flex-1"
              onChange={setDefaultAgentId}
            />
            {defaultAgentId && (
              <Button
                type="button"
                variant="ghost"
                size="sm"
                disabled={add.isPending}
                onClick={() => setDefaultAgentId("")}
              >
                {t("tasks.handoverClearAgent")}
              </Button>
            )}
          </div>
        </Field>
      )}
    </FieldGroup>
  );

  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !add.isPending) onClose();
      }}
    >
      <DialogContent
        className={
          externalStdio
            ? externalScopeDialog
            : lark
              ? scopeDialog
              : undefined
        }
        onCloseAutoFocus={onCloseAutoFocus}
      >
        <DialogHeader
          className={
            externalStdio ? "shrink-0 border-b border-border/60 px-6 py-4" : undefined
          }
        >
          <DialogTitle>{t("tasks.addSource")}</DialogTitle>
          <DialogDescription>
            {t(
              github
                ? "tasks.githubSourceHint"
                : lark
                  ? "tasks.larkSourceHint"
                  : externalStdio
                    ? "tasks.externalSourceHint"
                    : type
                      ? "tasks.sourceTargetHint"
                      : plugins.isPending
                        ? "common.loading"
                        : "tasks.noSourcePlugins",
            )}
          </DialogDescription>
        </DialogHeader>
        {externalStdio && type ? (
          <div className="flex min-h-0 flex-1 flex-col">
            <div className="shrink-0 space-y-3 px-6 pt-4">
              {hostPicker}
              {typeAndNameFields}
              {errorNotice}
            </div>
            <ExternalSourceScope
              key={sourceTypeKey(type)}
              pluginId={type.pluginId}
              contributionId={type.contributionId}
              pending={add.isPending}
              inDialog
              onSuggestedName={setSuggestedName}
              onCancel={onClose}
              onSave={(config) =>
                add.mutate({
                  pluginId: type.pluginId,
                  contributionId: type.contributionId,
                  name: (name ?? suggestedName)?.trim() || undefined,
                  intakeMode,
                  ...(projectId ? { projectId } : {}),
                  ...(defaultAgentId ? { defaultAgentId } : {}),
                  config,
                })
              }
            />
          </div>
        ) : (
          <form
            className="grid gap-4"
            onSubmit={(event) => {
              event.preventDefault();
              if (canAdd)
                add.mutate({
                  pluginId: type.pluginId,
                  contributionId: type.contributionId,
                  target: target.trim(),
                  intakeMode,
                  ...(projectId ? { projectId } : {}),
                  ...(defaultAgentId ? { defaultAgentId } : {}),
                  ...(github && { syncKind }),
                });
            }}
          >
            {hostPicker}
            {typeAndNameFields}
            {errorNotice}
            {lark ? (
              <LarkSourceScope
                pending={add.isPending}
                onCancel={onClose}
                onSave={(target, larkScope) =>
                  add.mutate({
                    pluginId: type.pluginId,
                    contributionId: type.contributionId,
                    target,
                    name: name?.trim() || undefined,
                    intakeMode,
                    ...(projectId ? { projectId } : {}),
                    ...(defaultAgentId ? { defaultAgentId } : {}),
                    larkScope,
                  })
                }
              />
            ) : (
              <DialogFooter>
                <Button
                  type="button"
                  variant="ghost"
                  disabled={add.isPending}
                  onClick={onClose}
                >
                  {t("common.cancel")}
                </Button>
                <Button type="submit" disabled={!canAdd}>
                  {t(add.isPending ? "tasks.addingSource" : "tasks.addSource")}
                </Button>
              </DialogFooter>
            )}
          </form>
        )}
      </DialogContent>
    </Dialog>
  );
}
