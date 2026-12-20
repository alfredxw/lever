import {
  useEffect,
  useId,
  useRef,
  useState,
  type CSSProperties,
  type SyntheticEvent,
} from "react";
import {
  closestCenter,
  DndContext,
  useSensor,
  useSensors,
  type DragEndEvent,
} from "@dnd-kit/core";
import {
  arrayMove,
  SortableContext,
  useSortable,
  verticalListSortingStrategy,
} from "@dnd-kit/sortable";
import { CSS } from "@dnd-kit/utilities";
import {
  Check,
  ChevronDown,
  Pencil,
  Plus,
  RotateCcw,
  Trash2,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import {
  MaxChangeActionLabel,
  MaxChangeActionPrompt,
  MaxChangeActions,
  type ChangeAction,
  type ChangeActionMode,
} from "@/api/types.gen";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { Field, FieldError, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { PointerSensor } from "@/lib/dndSensors";
import { cn } from "@/lib/utils";
import {
  ChangeActionModeIcon,
  changeActionModeKey,
} from "./ChangeActionControls";
import {
  changeActionModes,
  effectiveChangeActionMode,
} from "./changeActionsLogic";

interface ActionDraft {
  id: string | null;
  label: string;
  prompt: string;
  mode: ChangeActionMode;
  enabled: boolean;
}

function stopDragStart(event: SyntheticEvent) {
  event.stopPropagation();
}

function ActionDraftForm({
  draft,
  disabled,
  onChange,
  onSave,
  onCancel,
}: {
  draft: ActionDraft;
  disabled?: boolean;
  onChange: (next: ActionDraft) => void;
  onSave: () => void;
  onCancel: () => void;
}) {
  const { t } = useTranslation();
  const id = useId();
  const promptRef = useRef<HTMLTextAreaElement>(null);
  const [attempted, setAttempted] = useState(false);

  function insertVariable(token: string) {
    const el = promptRef.current;
    if (!el) {
      onChange({ ...draft, prompt: draft.prompt + token });
      return;
    }
    const start = el.selectionStart ?? draft.prompt.length;
    const end = el.selectionEnd ?? start;
    const next =
      draft.prompt.slice(0, start) + token + draft.prompt.slice(end);
    onChange({ ...draft, prompt: next });
    requestAnimationFrame(() => {
      el.focus();
      const caret = start + token.length;
      el.setSelectionRange(caret, caret);
    });
  }

  const labelTrimmed = draft.label.trim();
  const labelInvalid =
    !labelTrimmed ||
    Array.from(labelTrimmed).length > MaxChangeActionLabel ||
    /[\r\n\0]/.test(labelTrimmed);
  const promptTrimmed = draft.prompt.trim();
  const promptBytes = new TextEncoder().encode(promptTrimmed).length;
  const promptInvalid =
    !promptTrimmed ||
    promptBytes > MaxChangeActionPrompt ||
    promptTrimmed.includes("\0");

  function trySave() {
    setAttempted(true);
    if (labelInvalid || promptInvalid) return;
    onSave();
  }

  return (
    <div
      className="change-action-form"
      onPointerDown={stopDragStart}
      onMouseDown={stopDragStart}
    >
      <Field>
        <FieldLabel htmlFor={`${id}-label`}>
          {t("changeActions.label")}
        </FieldLabel>
        <Input
          id={`${id}-label`}
          autoFocus
          disabled={disabled}
          maxLength={MaxChangeActionLabel}
          value={draft.label}
          placeholder={t("changeActions.labelPlaceholder")}
          onChange={(event) =>
            onChange({ ...draft, label: event.target.value })
          }
          onKeyDown={(event) => {
            if (event.key === "Enter") {
              event.preventDefault();
              trySave();
            } else if (event.key === "Escape") {
              event.preventDefault();
              onCancel();
            }
          }}
        />
        {attempted && labelInvalid && (
          <FieldError>
            {t("changeActions.validationLabel", {
              count: MaxChangeActionLabel,
            })}
          </FieldError>
        )}
      </Field>
      <Field>
        <FieldLabel>{t("changeActions.mode")}</FieldLabel>
        <ToggleGroup
          type="single"
          variant="segmented"
          value={draft.mode}
          className="flex-wrap"
          aria-label={t("changeActions.mode")}
          onValueChange={(value) => {
            if (!changeActionModes.includes(value as ChangeActionMode)) return;
            onChange({ ...draft, mode: value as ChangeActionMode });
          }}
        >
          {changeActionModes.map((option) => (
            <ToggleGroupItem
              key={option}
              value={option}
              disabled={disabled}
              className="gap-1.5"
            >
              <ChangeActionModeIcon
                mode={option}
                showFill
                className="size-3.5 shrink-0 opacity-75"
              />
              <span>
                {t(`changeActions.mode.${changeActionModeKey(option)}`)}
              </span>
            </ToggleGroupItem>
          ))}
        </ToggleGroup>
        <p className="text-[11.5px] leading-snug text-muted-foreground">
          {t(`changeActions.mode.${changeActionModeKey(draft.mode)}Desc`)}
        </p>
      </Field>
      <Field>
        <FieldLabel htmlFor={`${id}-prompt`}>
          {t("changeActions.prompt")}
        </FieldLabel>
        <Textarea
          ref={promptRef}
          id={`${id}-prompt`}
          rows={3}
          disabled={disabled}
          value={draft.prompt}
          placeholder={t("changeActions.promptPlaceholder")}
          onChange={(event) =>
            onChange({ ...draft, prompt: event.target.value })
          }
          onKeyDown={(event) => {
            if (
              event.key === "Enter" &&
              (event.metaKey || event.ctrlKey) &&
              !event.nativeEvent.isComposing
            ) {
              event.preventDefault();
              trySave();
            } else if (event.key === "Escape") {
              event.preventDefault();
              onCancel();
            }
          }}
        />
        {attempted && promptInvalid && (
          <FieldError>{t("changeActions.validationPrompt")}</FieldError>
        )}
      </Field>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="change-action-vars">
          <span className="text-[11.5px] text-muted-foreground">
            {t("changeActions.insertVar")}
          </span>
          {["{{repo}}", "{{branch}}", "{{path}}"].map((token) => (
            <button
              key={token}
              type="button"
              disabled={disabled}
              className="change-action-var-chip"
              onClick={() => insertVariable(token)}
            >
              {token}
            </button>
          ))}
        </div>
        <div className="flex items-center gap-2">
          <Button
            type="button"
            variant="ghost"
            size="sm"
            disabled={disabled}
            onClick={onCancel}
          >
            {t("common.cancel")}
          </Button>
          <Button type="button" size="sm" disabled={disabled} onClick={trySave}>
            {t("changeActions.save")}
          </Button>
        </div>
      </div>
    </div>
  );
}

export interface ChangeActionTemplate {
  label: string;
  prompt: string;
  mode: ChangeActionMode;
}

function SortableActionRow({
  action,
  variant,
  dragDisabled,
  disabled,
  canClickToEdit,
  onToggle,
  onChangeMode,
  onEdit,
  onDelete,
}: {
  action: ChangeAction;
  variant: "default" | "sheet";
  dragDisabled: boolean;
  disabled?: boolean;
  canClickToEdit: () => boolean;
  onToggle: (enabled: boolean) => void;
  onChangeMode: (mode: ChangeActionMode) => void;
  onEdit: () => void;
  onDelete: () => void;
}) {
  const { t } = useTranslation();
  const {
    attributes,
    listeners,
    setNodeRef,
    transform,
    transition,
    isDragging,
  } = useSortable({ id: action.id, disabled: dragDisabled });

  const constrained = transform ? { ...transform, x: 0 } : null;
  const style: CSSProperties = {
    transform: CSS.Transform.toString(constrained),
    transition,
  };
  const mode = effectiveChangeActionMode(action.mode);
  const isSheet = variant === "sheet";

  return (
    <div
      ref={setNodeRef}
      style={style}
      className={cn(
        "change-action-row",
        isSheet && "change-action-row-sheet",
        !action.enabled && "change-action-row-disabled",
        isDragging && "change-action-row-dragging",
      )}
      onClick={
        isSheet && !disabled
          ? () => {
              if (canClickToEdit()) onEdit();
            }
          : undefined
      }
      {...attributes}
      {...listeners}
    >
      <div className="min-w-0 flex-1">
        <div className="flex items-center gap-1.5">
          <span className="truncate text-[13px] font-medium text-foreground">
            {action.label}
          </span>
        </div>
        <p
          className="mt-0.5 truncate text-xs text-muted-foreground"
          title={action.prompt}
        >
          {action.prompt}
        </p>
      </div>
      <div
        className="flex shrink-0 items-center gap-1.5"
        onPointerDown={stopDragStart}
        onMouseDown={stopDragStart}
        onClick={stopDragStart}
      >
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <button
              type="button"
              disabled={disabled}
              title={t("changeActions.toggleModeHint")}
              aria-label={`${t("changeActions.mode")}: ${t(`changeActions.mode.${changeActionModeKey(mode)}`)}`}
              className={cn(
                "change-action-mode-btn",
                mode !== "fill" && "is-active",
              )}
            >
              <ChangeActionModeIcon
                mode={mode}
                className="size-3 shrink-0 opacity-80"
              />
              <span>
                {t(`changeActions.mode.${changeActionModeKey(mode)}Short`)}
              </span>
              <ChevronDown
                className="size-2.5 shrink-0 opacity-55"
                aria-hidden="true"
              />
            </button>
          </DropdownMenuTrigger>
          <DropdownMenuContent
            align="end"
            className="w-60"
            onPointerDown={stopDragStart}
            onMouseDown={stopDragStart}
            onClick={stopDragStart}
          >
            {changeActionModes.map((option) => {
              const key = changeActionModeKey(option);
              const selected = option === mode;
              return (
                <DropdownMenuItem
                  key={option}
                  className="items-start gap-2 py-2"
                  onSelect={() => {
                    if (option !== mode) onChangeMode(option);
                  }}
                >
                  <ChangeActionModeIcon
                    mode={option}
                    showFill
                    className="mt-0.5 size-3.5 shrink-0 text-muted-foreground"
                  />
                  <span className="min-w-0 flex-1">
                    <span className="block text-[12.5px] font-medium text-foreground">
                      {t(`changeActions.mode.${key}`)}
                    </span>
                    <span className="block text-[11px] leading-snug text-muted-foreground">
                      {t(`changeActions.mode.${key}Desc`)}
                    </span>
                  </span>
                  <Check
                    className={cn(
                      "mt-0.5 size-3.5 shrink-0",
                      selected ? "opacity-100" : "opacity-0",
                    )}
                    aria-hidden="true"
                  />
                </DropdownMenuItem>
              );
            })}
          </DropdownMenuContent>
        </DropdownMenu>
        <Switch
          size={isSheet ? "sm" : "default"}
          checked={action.enabled}
          disabled={disabled}
          aria-label={t("changeActions.enabled", { label: action.label })}
          onCheckedChange={onToggle}
        />
        {!isSheet && (
          <Button
            type="button"
            variant="ghost"
            size="icon-sm"
            disabled={disabled}
            aria-label={t("changeActions.edit")}
            title={t("changeActions.edit")}
            onClick={onEdit}
          >
            <Pencil className="size-3.5" aria-hidden="true" />
          </Button>
        )}
        <Button
          type="button"
          variant="ghost"
          size="icon-sm"
          disabled={disabled}
          className={isSheet ? "text-muted-foreground hover:text-destructive" : undefined}
          aria-label={t("changeActions.delete")}
          title={t("changeActions.delete")}
          onClick={onDelete}
        >
          <Trash2 className="size-3.5" aria-hidden="true" />
        </Button>
      </div>
    </div>
  );
}

export function ChangeActionsEditor({
  actions,
  scope,
  variant = "default",
  customized,
  disabled,
  addRequestKey,
  templates,
  onChange,
  onReset,
}: {
  actions: ChangeAction[];
  scope: "global" | "project" | "agent";
  variant?: "default" | "sheet";
  customized?: boolean;
  disabled?: boolean;
  addRequestKey?: number;
  templates?: readonly ChangeActionTemplate[];
  onChange: (next: ChangeAction[]) => void;
  onReset?: () => void;
}) {
  const { t } = useTranslation();
  const [draft, setDraft] = useState<ActionDraft | null>(null);
  const lastDragEndAtRef = useRef(0);
  const handledAddKeyRef = useRef(addRequestKey ?? 0);
  const sensors = useSensors(
    useSensor(PointerSensor, { activationConstraint: { distance: 6 } }),
  );

  const isSheet = variant === "sheet";
  const atLimit = actions.length >= MaxChangeActions;
  const dragDisabled = Boolean(disabled || draft !== null || actions.length < 2);

  useEffect(() => {
    if (!addRequestKey || addRequestKey === handledAddKeyRef.current) return;
    handledAddKeyRef.current = addRequestKey;
    if (atLimit || disabled) return;
    setDraft({
      id: null,
      label: "",
      prompt: "",
      mode: "fill",
      enabled: true,
    });
  }, [addRequestKey, atLimit, disabled]);

  function handleDragEnd(event: DragEndEvent) {
    lastDragEndAtRef.current = Date.now();
    const { active, over } = event;
    if (!over || active.id === over.id) return;
    const oldIndex = actions.findIndex((item) => item.id === active.id);
    const newIndex = actions.findIndex((item) => item.id === over.id);
    if (oldIndex < 0 || newIndex < 0) return;
    onChange(arrayMove(actions, oldIndex, newIndex));
  }

  function handleDragCancel() {
    lastDragEndAtRef.current = Date.now();
  }

  function startAdd() {
    if (atLimit || disabled) return;
    setDraft({
      id: null,
      label: "",
      prompt: "",
      mode: "fill",
      enabled: true,
    });
  }

  function startEdit(action: ChangeAction) {
    if (disabled) return;
    setDraft({
      id: action.id,
      label: action.label,
      prompt: action.prompt,
      mode: effectiveChangeActionMode(action.mode),
      enabled: action.enabled,
    });
  }

  function commitDraft() {
    if (!draft) return;
    const item: ChangeAction = {
      id: draft.id ?? crypto.randomUUID(),
      label: draft.label.trim(),
      prompt: draft.prompt.trim(),
      mode: draft.mode,
      enabled: draft.enabled,
    };
    const next = draft.id
      ? actions.map((existing) => (existing.id === draft.id ? item : existing))
      : [...actions, item];
    setDraft(null);
    onChange(next);
  }

  function toggleAction(id: string, enabled: boolean) {
    onChange(
      actions.map((item) => (item.id === id ? { ...item, enabled } : item)),
    );
  }

  function setActionMode(id: string, mode: ChangeActionMode) {
    onChange(
      actions.map((item) => (item.id === id ? { ...item, mode } : item)),
    );
  }

  function deleteAction(id: string) {
    if (draft?.id === id) setDraft(null);
    onChange(actions.filter((item) => item.id !== id));
  }

  function addTemplate(tpl: ChangeActionTemplate) {
    if (atLimit || disabled) return;
    onChange([
      ...actions,
      {
        id: crypto.randomUUID(),
        label: tpl.label,
        prompt: tpl.prompt,
        mode: tpl.mode,
        enabled: true,
      },
    ]);
  }

  const existingLabels = new Set(
    actions.map((item) => item.label.trim().toLowerCase()),
  );
  const availableTemplates = (templates ?? []).filter(
    (tpl) => !existingLabels.has(tpl.label.trim().toLowerCase()),
  );

  return (
    <div
      className={cn(
        "change-actions-editor",
        isSheet && "change-actions-editor-sheet",
      )}
    >
      {actions.length === 0 && !draft ? (
        <p
          className={cn(
            isSheet
              ? "change-actions-empty-sheet"
              : "change-actions-empty",
            "text-xs text-muted-foreground",
          )}
        >
          {scope === "global"
            ? t("changeActions.emptyGlobal")
            : t("changeActions.emptyScoped")}
        </p>
      ) : (
        <DndContext
          sensors={sensors}
          collisionDetection={closestCenter}
          onDragEnd={handleDragEnd}
          onDragCancel={handleDragCancel}
        >
          <SortableContext
            items={actions.map((item) => item.id)}
            strategy={verticalListSortingStrategy}
          >
            <div
              className={cn(
                "change-actions-list",
                isSheet && "change-actions-list-sheet",
              )}
            >
              {actions.map((action) =>
                draft?.id === action.id ? (
                  <ActionDraftForm
                    key={action.id}
                    draft={draft}
                    disabled={disabled}
                    onChange={setDraft}
                    onSave={commitDraft}
                    onCancel={() => setDraft(null)}
                  />
                ) : (
                  <SortableActionRow
                    key={action.id}
                    action={action}
                    variant={variant}
                    dragDisabled={dragDisabled}
                    disabled={disabled}
                    canClickToEdit={() =>
                      Date.now() - lastDragEndAtRef.current > 250
                    }
                    onToggle={(enabled) => toggleAction(action.id, enabled)}
                    onChangeMode={(nextMode) =>
                      setActionMode(action.id, nextMode)
                    }
                    onEdit={() => startEdit(action)}
                    onDelete={() => deleteAction(action.id)}
                  />
                ),
              )}
              {draft && draft.id === null && (
                <ActionDraftForm
                  draft={draft}
                  disabled={disabled}
                  onChange={setDraft}
                  onSave={commitDraft}
                  onCancel={() => setDraft(null)}
                />
              )}
            </div>
          </SortableContext>
        </DndContext>
      )}

      {isSheet ? (
        <div className="change-actions-sheet-foot">
          <div className="flex flex-wrap items-center gap-1.5">
            {!atLimit && availableTemplates.length > 0 ? (
              <>
                <span className="text-[11px] text-muted-foreground">
                  {t("changeActions.templatesLabel")}
                </span>
                {availableTemplates.map((tpl) => (
                  <button
                    key={tpl.label}
                    type="button"
                    disabled={disabled}
                    className="change-action-tpl-chip"
                    onClick={() => addTemplate(tpl)}
                  >
                    + {tpl.label}
                  </button>
                ))}
              </>
            ) : atLimit ? (
              <span className="text-xs text-muted-foreground">
                {t("changeActions.limitReached", { count: MaxChangeActions })}
              </span>
            ) : (
              <span className="change-actions-hint text-[11px] text-muted-foreground">
                <code className="font-mono text-[11px]">{"{{repo}}"}</code>{" "}
                <code className="font-mono text-[11px]">{"{{branch}}"}</code>{" "}
                <code className="font-mono text-[11px]">{"{{path}}"}</code>
              </span>
            )}
          </div>
          <span className="text-[11px] text-muted-foreground">
            {t("changeActions.dragEditHint")}
          </span>
        </div>
      ) : (
        <div className="change-actions-footer">
          <div className="flex flex-wrap items-center gap-2">
            <Button
              type="button"
              variant="outline"
              size="sm"
              disabled={disabled || atLimit || draft !== null}
              onClick={startAdd}
            >
              <Plus className="size-3.5" aria-hidden="true" />
              {t("changeActions.add")}
            </Button>
            {scope === "global" && customized && onReset && (
              <Button
                type="button"
                variant="ghost"
                size="sm"
                disabled={disabled}
                onClick={() => {
                  setDraft(null);
                  onReset();
                }}
              >
                <RotateCcw className="size-3.5" aria-hidden="true" />
                {t("changeActions.reset")}
              </Button>
            )}
            {atLimit && (
              <span className="text-xs text-muted-foreground">
                {t("changeActions.limitReached", { count: MaxChangeActions })}
              </span>
            )}
          </div>
          <p className="change-actions-hint text-xs text-muted-foreground">
            {scope === "global"
              ? t("changeActions.globalHint")
              : t("changeActions.scopedHint")}{" "}
            <code className="font-mono text-[11px]">{"{{repo}}"}</code>{" "}
            <code className="font-mono text-[11px]">{"{{branch}}"}</code>{" "}
            <code className="font-mono text-[11px]">{"{{path}}"}</code>
          </p>
        </div>
      )}
    </div>
  );
}
