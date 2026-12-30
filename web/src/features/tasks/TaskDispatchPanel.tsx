import { useEffect, useId, useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { ArrowUpRight, ChevronRight, GitBranch } from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import type { QueryClient } from "@tanstack/react-query";
import { useHost } from "@/api/hostContext";
import { useResolvedApiUrl } from "@/api/mediaUrl";
import type {
  Agent,
  Selection,
  TaskDispatchMode,
} from "@/api/types.gen";
import { ErrorNotice } from "@/components/common";
import { MessageResponse } from "@/components/ai-elements/message-response";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "@/components/ui/collapsible";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Field, FieldGroup, FieldLabel } from "@/components/ui/field";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { AgentAvatar } from "@/features/agents/AgentAvatar";
import { ModelPicker } from "@/features/chat/ModelPicker";
import { useComposerModel } from "@/features/chat/useComposerModel";
import {
  agentProfileSelection,
  selectionForAgentProvider,
  useRuntimePreferences,
} from "@/features/runtime/runtimePreferences";
import { WorkingDirectoryPicker } from "@/features/worktrees/WorkingDirectoryPicker";
import { availableGroup, useWorkingCopies } from "@/features/worktrees/queries";
import { primaryDirectory } from "@/features/worktrees/scope";
import { noteAssetURL } from "./noteAsset";
import { NoteHandoverSheet } from "./NoteHandoverSheet";
import { TaskAgentSelect } from "./TaskAgentSelect";
import type { AgentQueueMetrics } from "./taskBoardModel";
import {
  hasDispatchNotePreset,
  readRecentDispatchAgents,
  rememberDispatchAgent,
  resolveTaskDispatchAgent,
  toggleDispatchNotePreset,
} from "./taskDispatchDefaults";
import {
  defaultTaskDispatchSettings,
  taskDispatchModes,
  useTaskDispatchSettings,
} from "./taskDispatchSettings";
import { TaskGlobalDispatchDialog } from "./TaskGlobalDispatchDialog";
import { resolveConfidentTaskTarget } from "./TaskSafeDispatch";
import { noteHandoverQuery } from "./useTaskDispatch";
import type {
  TaskDispatchOptions,
  TaskDispatchTarget,
} from "./useTaskDispatch";

const dispatchNotePresetKeys = [
  "tasks.dispatchPreset.testsFirst",
  "tasks.dispatchPreset.investigate",
  "tasks.dispatchPreset.noCode",
  "tasks.dispatchPreset.planOnly",
] as const;

export function TaskDispatchPanel({
  task,
  agents,
  initialAgentId,
  agentMetrics,
  onOpenGlobalDefaults,
  onCancel,
  onDispatch,
  dialog,
  noteContext,
}: {
  task: Pick<
    TaskDispatchTarget,
    "title" | "agentId" | "sourceId" | "defaultAgentId" | "images" | "noteId"
  > & {
    id?: string;
    record?: TaskDispatchTarget["record"];
    localNote?: string;
  };
  agents: Agent[];
  initialAgentId?: string;
  agentMetrics?: ReadonlyMap<string, AgentQueueMetrics>;
  onOpenGlobalDefaults?: () => void;
  onCancel: () => void;
  onDispatch: (options: TaskDispatchOptions) => Promise<void>;
  dialog?: { onCloseAutoFocus: (event: Event) => void };
  noteContext?: { title: string; text: string };
}) {
  const { t } = useTranslation();
  const noteFieldId = useId();
  const saveDefaultId = useId();
  const includeGlobalId = useId();
  const worktreeSwitchId = useId();
  const modeGroupId = useId();
  const permGroupId = useId();

  const activeAgents = useMemo(
    () => agents.filter((item) => !item.archived),
    [agents],
  );
  const { data: settingsData } = useTaskDispatchSettings(true);
  const settings = settingsData ?? defaultTaskDispatchSettings;

  const [agentOverride, setAgent] = useState<string | undefined>(
    initialAgentId,
  );
  const host = useHost();
  const queryClient = host.client;
  const [mode, setMode] = useState<TaskDispatchMode>(
    settings.defaultMode || "execute",
  );
  const [includeDefaultNote, setIncludeDefaultNote] = useState(true);
  const [readOnly, setReadOnly] = useState(false);
  const [createWorktree, setCreateWorktree] = useState(false);
  const hostReadOnly = host.isRemote && Boolean(host.node?.readOnlyFs);
  const effectiveReadOnly = hostReadOnly || readOnly;
  const [overridesOpen, setOverridesOpen] = useState(false);
  const [localGlobalOpen, setLocalGlobalOpen] = useState(false);
  const [saveAsSourceDefault, setSaveAsSourceDefault] = useState(false);

  useEffect(() => {
    setMode(settings.defaultMode || "execute");
  }, [settings.defaultMode]);

  const recentAgents = useMemo(() => readRecentDispatchAgents(), []);
  const handover = useQuery({
    ...noteHandoverQuery(task.noteId ?? ""),
    enabled: !!task.noteId && !task.agentId,
  });
  const confidentCheck = resolveConfidentTaskTarget(
    task,
    activeAgents,
    handover.data?.agentId,
  );
  const { agent, reason: agentReason } = resolveTaskDispatchAgent(
    activeAgents,
    {
      overrideAgentId: agentOverride,
      taskAgentId: task.agentId,
      sourceDefaultAgentId: task.defaultAgentId,
      noteHandoverAgentId: handover.data?.agentId,
      recentSourceAgentId: task.sourceId
        ? recentAgents.bySource?.[task.sourceId]
        : undefined,
      recentGlobalAgentId: recentAgents.global,
    },
  );
  const canSaveSourceDefault =
    !!task.sourceId && !!agent && agent.id !== (task.defaultAgentId ?? "");
  const agentReasonLabel =
    agentReason === "assigned" ||
    agentReason === "sourceDefault" ||
    agentReason === "noteDefault" ||
    agentReason === "recent"
      ? t(`tasks.dispatchReason.${agentReason}`)
      : !confidentCheck.confident
        ? t("tasks.dispatchUnassignedHint")
        : undefined;

  const [copyId, setCopy] = useState<string>();
  const [modelOverride, setModelOverride] = useState<Selection>();
  const [modelOpen, setModelOpen] = useState(false);
  const [note, setNote] = useState("");
  const [sending, setSending] = useState(false);
  const [error, setError] = useState<unknown>();

  const copies = useWorkingCopies(agent?.id ?? "", !!agent);
  const copy = copies.data?.find((item) => item.id === copyId);
  const modelCwd = copy
    ? primaryDirectory(copy)
    : agent
      ? primaryDirectory(agent.profile)
      : "";
  const preferences = useRuntimePreferences(agent?.id ?? "");
  const profileSelection: Selection = agent
    ? agentProfileSelection(agent.profile)
    : { provider: "", model: "", effort: "", fast: false };
  const providerDefaultFallback: Selection | undefined =
    !modelOverride && profileSelection.provider && profileSelection.model
      ? {
          provider: profileSelection.provider,
          model: "",
          effort: "",
          fast: false,
        }
      : undefined;
  const {
    providers,
    catalog,
    selection,
    runtimeUnavailable,
    modelUnavailable,
    checkingPreference,
  } = useComposerModel(
    modelOverride ?? profileSelection,
    modelCwd,
    providerDefaultFallback,
  );
  const preferFavorites =
    preferences?.favoriteSelections?.[selection.provider] === selection.model;
  const modelError =
    agent && !checkingPreference
      ? runtimeUnavailable
        ? t("composer.runtimeDisabled")
        : modelUnavailable
          ? t("composer.modelUnavailable")
          : ""
      : "";
  const canDispatch =
    !!agent &&
    !!task.title &&
    (!copyId || availableGroup(copy)) &&
    !modelError;

  const hasGlobalNote = !!settings.defaultNote?.trim();

  const images = !!task.images?.length && (
    <ul
      className="task-dispatch-images"
      role="list"
      aria-label={t("tasks.dispatchImages")}
    >
      {task.images.map(({ path, name }, index) => (
        <li key={index} title={name}>
          <ResolvedDispatchImage path={path} name={name} client={host.client} />
        </li>
      ))}
    </ul>
  );

  const form = (
    <form
      className={noteContext ? "task-handover-form" : "task-dispatch"}
      aria-label={t("tasks.assign")}
      onSubmit={async (event) => {
        event.preventDefault();
        event.stopPropagation();
        if (!agent || !canDispatch || sending) return;
        setSending(true);
        setError(undefined);
        try {
          await onDispatch({
            agentId: agent.id,
            workingCopyId: !hostReadOnly && createWorktree ? undefined : copyId,
            createWorktree: !hostReadOnly && createWorktree ? true : undefined,
            mode,
            includeDefaultNote: hasGlobalNote ? includeDefaultNote : undefined,
            readOnly: effectiveReadOnly || undefined,
            selection: modelOverride
              ? {
                  provider: selection.provider,
                  model: selection.model,
                  effort: selection.effort,
                  fast: selection.fast,
                  ...(selection.speed ? { speed: selection.speed } : {}),
                }
              : undefined,
            note: note.trim() || undefined,
          });
          rememberDispatchAgent(agent.id, task.sourceId);
          if (saveAsSourceDefault && canSaveSourceDefault && task.sourceId) {
            try {
              await host.api(
                `/tasks/sources/${task.sourceId}`,
                { defaultAgentId: agent.id },
                "PUT",
              );
              void Promise.all([
                queryClient.invalidateQueries({ queryKey: ["task-sources"] }),
                queryClient.invalidateQueries({ queryKey: ["issues"] }),
              ]);
            } catch {
              toast.error(t("tasks.sourceDefaultAgentSaveFailed"));
            }
          }
        } catch (failure) {
          setError(failure);
        } finally {
          setSending(false);
        }
      }}
    >
      <div className={noteContext ? "task-handover-body" : "contents"}>
        {noteContext && (
          <blockquote className="task-handover-source">
            <p className="text-xs text-muted-foreground">{noteContext.title}</p>
            <MessageResponse
              mode="static"
              text={noteContext.text}
              className="task-handover-excerpt"
            />
            {images}
          </blockquote>
        )}
        <FieldGroup className="gap-3.5">
          {/* 1. Target Agent & Directory Selection */}
          <div className="grid min-w-0 gap-1.5">
            <span className="flex items-center justify-between gap-2 text-xs font-medium">
              <span>{t("tasks.assignee")}</span>
              {agentReasonLabel && (
                <span className="truncate text-[11px] font-normal text-muted-foreground">
                  {agentReasonLabel}
                </span>
              )}
            </span>

            <TaskAgentSelect
              agents={activeAgents}
              label={t("tasks.selectAgent")}
              value={agent?.id}
              onChange={(id) => {
                setAgent(id);
                setCopy(undefined);
                setCreateWorktree(false);
                setModelOverride(undefined);
                if (id === (task.defaultAgentId ?? "")) {
                  setSaveAsSourceDefault(false);
                }
              }}
              disabled={sending}
              className="w-full"
              capsule={!!noteContext}
            />
            {modelCwd && (
              <div className="flex items-center justify-between gap-2 text-[11px] text-muted-foreground">
                <code className="task-directory-path min-w-0 flex-1 truncate" title={modelCwd}>
                  {modelCwd}
                </code>
                {agent && agentMetrics?.get(agent.id) && (
                  <span className="shrink-0 tabular-nums">
                    {agentMetrics.get(agent.id)!.running > 0
                      ? t("tasks.agentDockRunningCount", {
                          count: agentMetrics.get(agent.id)!.running,
                          defaultValue: `${agentMetrics.get(agent.id)!.running} 运行中`,
                        })
                      : t("tasks.agentDockIdle", { defaultValue: "空闲" })}
                  </span>
                )}
              </div>
            )}

            {!noteContext && activeAgents.length > 1 && (
                <div
                  className="task-dispatch-agent-list"
                  role="radiogroup"
                  aria-label={t("tasks.assignee")}
                >
                  {activeAgents.map((item) => {
                    const selected = agent?.id === item.id;
                    const dir = primaryDirectory(item.profile);
                    const metrics = agentMetrics?.get(item.id);
                    const loadLabel = metrics
                      ? metrics.running > 0
                        ? t("tasks.agentDockRunningCount", {
                            count: metrics.running,
                            defaultValue: `${metrics.running} 运行中`,
                          })
                        : t("tasks.agentDockIdle", { defaultValue: "空闲" })
                      : item.profile.provider;
                    return (
                      <button
                        key={item.id}
                        type="button"
                        role="radio"
                        aria-checked={selected}
                        data-selected={selected || undefined}
                        disabled={sending}
                        className="task-dispatch-agent-option"
                        onClick={() => {
                          setAgent(item.id);
                          setCopy(undefined);
                          setCreateWorktree(false);
                          setModelOverride(undefined);
                          if (item.id === (task.defaultAgentId ?? "")) {
                            setSaveAsSourceDefault(false);
                          }
                        }}
                      >
                        <AgentAvatar agent={item} size="sm" />
                        <span className="min-w-0 flex-1 text-left">
                          <span className="flex items-center gap-1.5">
                            <span className="truncate text-[13px] font-medium text-foreground">
                              {item.name}
                            </span>
                            {item.profile.provider && (
                              <span className="shrink-0 text-[11px] text-muted-foreground">
                                {item.profile.provider}
                              </span>
                            )}
                          </span>
                          {dir && (
                            <code
                              className="block truncate font-mono text-[11px] text-muted-foreground"
                              title={dir}
                            >
                              {dir}
                            </code>
                          )}
                        </span>
                        <span className="shrink-0 text-[11px] text-muted-foreground tabular-nums">
                          {loadLabel}
                        </span>
                      </button>
                    );
                  })}
                </div>
              )}
          </div>

          {canSaveSourceDefault && (
            <div className="flex items-center gap-2">
              <Checkbox
                id={saveDefaultId}
                checked={saveAsSourceDefault}
                disabled={sending}
                onCheckedChange={(checked) =>
                  setSaveAsSourceDefault(checked === true)
                }
              />
              <Label
                htmlFor={saveDefaultId}
                className="cursor-pointer text-xs font-normal text-muted-foreground"
              >
                {t("tasks.dispatchSaveSourceDefault")}
              </Label>
            </div>
          )}

          {/* 2. Execution Mode Override + Global Defaults Shortcut */}
          <div className="grid min-w-0 gap-1.5">
            <div className="flex items-center justify-between gap-2">
              <span id={modeGroupId} className="text-xs font-medium">
                {t("tasks.dispatchMode.label")}
              </span>
              <Button
                type="button"
                variant="ghost"
                size="xs"
                className="h-6 px-1.5 text-[12px] text-muted-foreground"
                onClick={() => {
                  if (onOpenGlobalDefaults) onOpenGlobalDefaults();
                  else setLocalGlobalOpen(true);
                }}
              >
                {t("tasks.dispatchDefaults.editLink")}
              </Button>
            </div>
            <ToggleGroup
              type="single"
              size="sm"
              variant="segmented"
              aria-labelledby={modeGroupId}
              className="w-full flex-wrap"
              value={mode}
              disabled={sending}
              onValueChange={(next) => {
                const found = taskDispatchModes.find((m) => m === next);
                if (found) setMode(found);
              }}
            >
              {taskDispatchModes.map((item) => (
                <ToggleGroupItem key={item} value={item} className="flex-1">
                  {t(`tasks.dispatchMode.${item}`)}
                </ToggleGroupItem>
              ))}
            </ToggleGroup>
            <p className="text-[12px] text-muted-foreground">
              {t(`tasks.dispatchMode.${mode}Desc`)}
            </p>
          </div>

          {!activeAgents.length && <p>{t("tasks.noAgents")}</p>}
          {!!task.agentId && !agent && activeAgents.length > 0 && (
            <p className="text-xs text-muted-foreground">
              {t("tasks.ownerUnavailable")}
            </p>
          )}
          {modelError && (
            <p className="text-xs text-destructive" role="alert">
              {modelError}
            </p>
          )}
          {!noteContext && images && (
            <div className="grid gap-1">
              <span className="text-xs font-medium">
                {t("tasks.dispatchImages")}
              </span>
              {images}
            </div>
          )}

          {/* 3. Shared Global Note Toggle + Per-Dispatch Note & Preset Chips */}
          {hasGlobalNote && (
            <div className="task-dispatch-global-note-box">
              <div className="min-w-0 flex-1">
                <Label
                  htmlFor={includeGlobalId}
                  className="cursor-pointer text-xs font-medium"
                >
                  {t("tasks.dispatchDefaults.includeGlobalNote")}
                </Label>
                <p className="truncate text-[11px] text-muted-foreground">
                  {settings.defaultNote}
                </p>
              </div>
              <Switch
                id={includeGlobalId}
                checked={includeDefaultNote}
                disabled={sending}
                onCheckedChange={setIncludeDefaultNote}
              />
            </div>
          )}

          <Field className="gap-1.5">
            <FieldLabel htmlFor={noteFieldId}>
              {t(noteContext ? "tasks.handoverNote" : "tasks.dispatchNote")}
            </FieldLabel>
            <Textarea
              id={noteFieldId}
              className={noteContext ? "min-h-20 max-h-44" : "min-h-16 max-h-36"}
              placeholder={t("tasks.dispatchNotePlaceholder")}
              value={note}
              onChange={(event) => setNote(event.target.value)}
              disabled={sending}
            />
            <div className="flex flex-wrap gap-1.5 pt-0.5">
              {dispatchNotePresetKeys.map((key) => {
                const phrase = t(key);
                const active = hasDispatchNotePreset(note, phrase);
                return (
                  <Button
                    key={key}
                    type="button"
                    size="xs"
                    variant={active ? "secondary" : "outline"}
                    className="rounded-full font-normal"
                    aria-pressed={active}
                    disabled={sending}
                    onClick={() =>
                      setNote((current) =>
                        toggleDispatchNotePreset(current, phrase),
                      )
                    }
                  >
                    {phrase}
                  </Button>
                );
              })}
            </div>
          </Field>

          {/* 4. Collapsible Directory, Read-Only Permission & Model Overrides */}
          {agent && (
            <Collapsible open={overridesOpen} onOpenChange={setOverridesOpen}>
              <CollapsibleTrigger asChild>
                <Button
                  type="button"
                  variant="ghost"
                  size="xs"
                  className="w-full justify-start gap-1.5 px-1 text-xs text-muted-foreground"
                >
                  <ChevronRight
                    className={`size-3.5 transition-transform ${overridesOpen ? "rotate-90" : ""}`}
                    aria-hidden="true"
                  />
                  <span>{t("tasks.dispatchOverrides")}</span>
                </Button>
              </CollapsibleTrigger>
              <CollapsibleContent className="mt-2 flex flex-col gap-3 rounded-lg border border-border/70 bg-muted/20 p-3">
                <div className="grid min-w-0 gap-1">
                  <span id={permGroupId} className="text-xs text-muted-foreground">
                    {t("tasks.dispatchPermission")}
                  </span>
                  <ToggleGroup
                    type="single"
                    size="sm"
                    variant="segmented"
                    aria-labelledby={permGroupId}
                    className="w-full flex-wrap"
                    value={effectiveReadOnly ? "read_only" : "default"}
                    disabled={sending || hostReadOnly}
                    onValueChange={(val) => {
                      if (val && !hostReadOnly) setReadOnly(val === "read_only");
                    }}
                  >
                    <ToggleGroupItem value="default" className="flex-1">
                      {t("tasks.dispatchPermissionDefault")}
                    </ToggleGroupItem>
                    <ToggleGroupItem value="read_only" className="flex-1">
                      {t("tasks.dispatchPermissionReadOnly")}
                    </ToggleGroupItem>
                  </ToggleGroup>
                </div>

                {!noteContext && !hostReadOnly && (
                  <div className="flex items-center justify-between gap-2">
                    <Label
                      htmlFor={worktreeSwitchId}
                      className="flex cursor-pointer items-center gap-1.5 text-xs font-normal"
                    >
                      <GitBranch className="size-3.5 text-muted-foreground" />
                      <span>{t("tasks.dispatchWorktreeNew")}</span>
                    </Label>
                    <Switch
                      id={worktreeSwitchId}
                      checked={createWorktree}
                      disabled={sending}
                      onCheckedChange={(checked) => {
                        setCreateWorktree(checked);
                        if (checked) setCopy(undefined);
                      }}
                    />
                  </div>
                )}

                {!noteContext &&
                  !createWorktree &&
                  (copyId || copies.data?.some(availableGroup)) && (
                    <div className="grid min-w-0 gap-1">
                      <span className="text-xs text-muted-foreground">
                        {t("worktrees.group")}
                      </span>
                      <WorkingDirectoryPicker
                        key={agent.id}
                        copies={copies.data}
                        originalPath={primaryDirectory(agent.profile)}
                        selected={copyId}
                        onSelect={setCopy}
                        disabled={sending}
                      />
                    </div>
                  )}

                <div className="grid min-w-0 gap-1">
                  <span className="text-xs text-muted-foreground">
                    {t("profile.model")}
                  </span>
                  <ModelPicker
                    key={agent.id}
                    providers={providers}
                    catalog={catalog}
                    cwd={modelCwd}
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
                    onChange={(next) =>
                      setModelOverride({
                        provider: next.provider,
                        model: next.model,
                        effort: next.effort,
                        fast: next.fast,
                        ...(next.speed ? { speed: next.speed } : {}),
                      })
                    }
                    disabled={sending}
                  />
                </div>
              </CollapsibleContent>
            </Collapsible>
          )}
        </FieldGroup>
        {!!error && <ErrorNotice error={error} />}
      </div>
      <div
        className={
          noteContext
            ? "task-handover-actions"
            : "flex flex-wrap justify-end gap-2 pt-1"
        }
      >
        {!noteContext && (
          <Button
            size="sm"
            variant="ghost"
            type="button"
            onClick={onCancel}
            disabled={sending}
          >
            {t("common.cancel")}
          </Button>
        )}
        <Button
          size={noteContext ? "default" : "sm"}
          type="submit"
          disabled={!canDispatch || sending}
        >
          <ArrowUpRight data-icon="inline-start" />
          {t(
            sending
              ? "tasks.dispatching"
              : noteContext
                ? "tasks.handover"
                : "tasks.dispatch",
          )}
        </Button>
      </div>
    </form>
  );

  const fallbackGlobalDialog = !onOpenGlobalDefaults && (
    <TaskGlobalDispatchDialog
      open={localGlobalOpen}
      onOpenChange={setLocalGlobalOpen}
    />
  );

  if (noteContext) {
    return (
      <>
        <NoteHandoverSheet
          title={t("tasks.assign")}
          onClose={() => !sending && onCancel()}
          onCloseAutoFocus={dialog?.onCloseAutoFocus}
        >
          {form}
        </NoteHandoverSheet>
        {fallbackGlobalDialog}
      </>
    );
  }

  if (!dialog) {
    return (
      <>
        {form}
        {fallbackGlobalDialog}
      </>
    );
  }

  return (
    <>
      <Dialog open onOpenChange={(open) => !open && !sending && onCancel()}>
        <DialogContent
          className="task-dispatch-dialog max-h-[calc(100dvh-2rem)] overflow-y-auto sm:max-w-lg"
          showCloseButton={false}
          onCloseAutoFocus={dialog.onCloseAutoFocus}
        >
          <DialogHeader className="min-w-0">
            <DialogTitle>{t("tasks.assign")}</DialogTitle>
            <DialogDescription className="wrap-anywhere">
              {task.title}
            </DialogDescription>
          </DialogHeader>
          {form}
        </DialogContent>
      </Dialog>
      {fallbackGlobalDialog}
    </>
  );
}

function ResolvedDispatchImage({
  path,
  name,
  client,
}: {
  path: string;
  name: string;
  client: QueryClient;
}) {
  const src = useResolvedApiUrl(noteAssetURL(path, name, client));
  if (!src) return null;
  return <img src={src} alt={name} loading="lazy" />;
}
