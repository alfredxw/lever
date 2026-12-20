import { useEffect, useId, useState } from "react";
import { ChevronDown, SlidersHorizontal } from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import type { TaskChatMode, TaskDispatchMode } from "@/api/types.gen";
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
import { Textarea } from "@/components/ui/textarea";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import {
  defaultTaskDispatchSettings,
  taskChatModes,
  taskDispatchModes,
  useSaveTaskDispatchSettings,
  useTaskDispatchSettings,
} from "./taskDispatchSettings";

const defaultPresetKeys = [
  [
    "tasks.dispatchDefaults.presetRestrained",
    "tasks.dispatchDefaults.presetRestrainedValue",
  ],
  [
    "tasks.dispatchDefaults.presetNoCommit",
    "tasks.dispatchDefaults.presetNoCommitValue",
  ],
  [
    "tasks.dispatchDefaults.presetRestate",
    "tasks.dispatchDefaults.presetRestateValue",
  ],
] as const;

export function TaskGlobalDispatchTrigger({
  onClick,
}: {
  onClick: () => void;
}) {
  const { t } = useTranslation();
  const { data } = useTaskDispatchSettings(true);
  const settings = data ?? defaultTaskDispatchSettings;
  const mode = settings.defaultMode || "execute";
  const modeLabel = t(`tasks.dispatchMode.${mode}`);
  const hasNote = !!settings.defaultNote?.trim();

  return (
    <Button
      type="button"
      variant="outline"
      size="sm"
      className="task-dispatch-defaults-btn"
      title={
        hasNote
          ? `${modeLabel} · ${settings.defaultNote?.trim()}`
          : t("tasks.dispatchDefaults.description")
      }
      onClick={onClick}
    >
      <SlidersHorizontal data-icon="inline-start" />
      <span className="truncate">
        {hasNote
          ? t("tasks.dispatchDefaults.buttonWithNote", { mode: modeLabel })
          : t("tasks.dispatchDefaults.button", { mode: modeLabel })}
      </span>
      <ChevronDown className="size-3 shrink-0 opacity-65" aria-hidden="true" />
    </Button>
  );
}

export function TaskGlobalDispatchDialog({
  open,
  onOpenChange,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const { t } = useTranslation();
  const noteId = useId();
  const modeLabelId = useId();
  const chatModeLabelId = useId();
  const { data } = useTaskDispatchSettings(open);
  const current = data ?? defaultTaskDispatchSettings;
  const save = useSaveTaskDispatchSettings();

  const [mode, setMode] = useState<TaskDispatchMode>(
    current.defaultMode || "execute",
  );
  const [note, setNote] = useState(current.defaultNote ?? "");
  const [chatMode, setChatMode] = useState<TaskChatMode>(
    current.chatMode || "single",
  );

  useEffect(() => {
    if (!open) return;
    setMode(current.defaultMode || "execute");
    setNote(current.defaultNote ?? "");
    setChatMode(current.chatMode || "single");
  }, [open, current.defaultMode, current.defaultNote, current.chatMode]);

  function appendPhrase(phrase: string) {
    setNote((prev) => {
      const clean = prev.trim();
      if (clean.includes(phrase)) return prev;
      return clean ? `${clean}；${phrase}` : phrase;
    });
  }

  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!save.isPending) onOpenChange(next);
      }}
    >
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle>{t("tasks.dispatchDefaults.title")}</DialogTitle>
          <DialogDescription>
            {t("tasks.dispatchDefaults.description")}
          </DialogDescription>
        </DialogHeader>

        <div className="flex flex-col gap-4 py-1">
          <div className="flex flex-col gap-1.5">
            <span
              id={modeLabelId}
              className="text-xs font-medium text-foreground"
            >
              {t("tasks.dispatchMode.label")}
            </span>
            <ToggleGroup
              type="single"
              size="sm"
              variant="segmented"
              aria-labelledby={modeLabelId}
              className="w-full flex-wrap"
              value={mode}
              disabled={save.isPending}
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
            <p className="text-xs text-muted-foreground">
              {t(`tasks.dispatchMode.${mode}Desc`)}
            </p>
          </div>

          <Field className="gap-1.5">
            <div className="flex items-center justify-between gap-2">
              <FieldLabel htmlFor={noteId}>
                {t("tasks.dispatchDefaults.noteLabel")}
              </FieldLabel>
              {note.trim() && (
                <Button
                  type="button"
                  variant="ghost"
                  size="xs"
                  disabled={save.isPending}
                  onClick={() => setNote("")}
                >
                  {t("tasks.clearSelection", { defaultValue: "清空" })}
                </Button>
              )}
            </div>
            <Textarea
              id={noteId}
              maxLength={500}
              className="min-h-20 max-h-36"
              placeholder={t("tasks.dispatchDefaults.notePlaceholder")}
              value={note}
              disabled={save.isPending}
              onChange={(event) => setNote(event.target.value)}
            />
            <div className="flex flex-wrap gap-1.5 pt-0.5">
              {defaultPresetKeys.map(([labelKey, valueKey]) => {
                const phrase = t(valueKey);
                const active = note.includes(phrase);
                return (
                  <Button
                    key={labelKey}
                    type="button"
                    size="xs"
                    variant={active ? "secondary" : "outline"}
                    className="rounded-full font-normal"
                    disabled={save.isPending}
                    onClick={() => appendPhrase(phrase)}
                  >
                    {t(labelKey)}
                  </Button>
                );
              })}
            </div>
          </Field>

          <div className="flex flex-col gap-1.5">
            <span
              id={chatModeLabelId}
              className="text-xs font-medium text-foreground"
            >
              {t("settings.taskChatMode")}
            </span>
            <ToggleGroup
              type="single"
              size="sm"
              variant="segmented"
              aria-labelledby={chatModeLabelId}
              className="w-full flex-wrap"
              value={chatMode}
              disabled={save.isPending}
              onValueChange={(next) => {
                const found = taskChatModes.find((m) => m === next);
                if (found) setChatMode(found);
              }}
            >
              {taskChatModes.map((item) => (
                <ToggleGroupItem key={item} value={item} className="flex-1">
                  {t(`settings.taskChatMode.${item}`)}
                </ToggleGroupItem>
              ))}
            </ToggleGroup>
          </div>
        </div>

        <DialogFooter>
          <Button
            type="button"
            variant="ghost"
            disabled={save.isPending}
            onClick={() => onOpenChange(false)}
          >
            {t("common.cancel")}
          </Button>
          <Button
            type="button"
            disabled={save.isPending}
            onClick={() => {
              save.mutate(
                {
                  chatMode,
                  defaultMode: mode,
                  defaultNote: note.trim(),
                },
                {
                  onSuccess: () => {
                    toast.success(t("tasks.dispatchDefaults.saved"));
                    onOpenChange(false);
                  },
                  onError: (err) => toast.error(err.message),
                },
              );
            }}
          >
            {t("common.save")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
