import { useEffect, useId, useRef, useState } from "react";
import { FileText, Kanban, List } from "lucide-react";
import { useTranslation } from "react-i18next";
import { ErrorNotice } from "@/components/common";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Field, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";

export type ProjectSubItemKind = "note" | "board" | "list";
export type ProjectSubItemScope = "active" | "all" | "cancelled";

export interface ProjectSubItemCreateInput {
  kind: ProjectSubItemKind;
  name: string;
  group: "status" | "agent";
  scope: ProjectSubItemScope;
}

export function ProjectSubItemDialog({
  open,
  projectName,
  initialKind = "note",
  onClose,
  onCloseAutoFocus,
  onCreate,
}: {
  open: boolean;
  projectName: string;
  initialKind?: ProjectSubItemKind;
  onClose: () => void;
  onCloseAutoFocus?: (event: Event) => void;
  onCreate: (input: ProjectSubItemCreateInput) => Promise<void>;
}) {
  const { t } = useTranslation();
  const fieldId = useId();
  const inputRef = useRef<HTMLInputElement>(null);
  const [kind, setKind] = useState<ProjectSubItemKind>(initialKind);
  const [name, setName] = useState("");
  const [group, setGroup] = useState<"status" | "agent">("status");
  const [scope, setScope] = useState<ProjectSubItemScope>("active");
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<unknown>();

  useEffect(() => {
    if (!open) return;
    setKind(initialKind);
    setName("");
    setGroup("status");
    setScope("active");
    setError(undefined);
  }, [open, initialKind]);

  async function handleSubmit() {
    const trimmed = name.trim();
    if (!trimmed || saving) return;
    setSaving(true);
    setError(undefined);
    try {
      await onCreate({ kind, name: trimmed, group, scope });
      onClose();
    } catch (err) {
      setError(err);
    } finally {
      setSaving(false);
    }
  }

  return (
    <Dialog open={open} onOpenChange={(next) => !next && !saving && onClose()}>
      <DialogContent
        className="dialog-surface sm:max-w-md"
        onOpenAutoFocus={(event) => {
          event.preventDefault();
          inputRef.current?.focus();
        }}
        onCloseAutoFocus={onCloseAutoFocus}
      >
        <DialogHeader>
          <DialogTitle>
            {t("tasks.projectTree.addSubItemTitle", { project: projectName })}
          </DialogTitle>
        </DialogHeader>

        <form
          className="grid gap-4 py-1"
          onSubmit={(event) => {
            event.preventDefault();
            void handleSubmit();
          }}
        >
          <Field className="gap-1.5">
            <FieldLabel>{t("tasks.projectTree.subItemKind")}</FieldLabel>
            <ToggleGroup
              type="single"
              variant="segmented"
              size="sm"
              className="w-full"
              value={kind}
              onValueChange={(value) => {
                if (value === "note" || value === "board" || value === "list") {
                  setKind(value);
                }
              }}
            >
              <ToggleGroupItem value="note" className="flex-1">
                <FileText className="size-3.5" aria-hidden="true" />
                <span>{t("tasks.projectTree.kindNote")}</span>
              </ToggleGroupItem>
              <ToggleGroupItem value="board" className="flex-1">
                <Kanban className="size-3.5" aria-hidden="true" />
                <span>{t("tasks.projectTree.kindBoard")}</span>
              </ToggleGroupItem>
              <ToggleGroupItem value="list" className="flex-1">
                <List className="size-3.5" aria-hidden="true" />
                <span>{t("tasks.projectTree.kindList")}</span>
              </ToggleGroupItem>
            </ToggleGroup>
          </Field>

          <Field className="gap-1.5">
            <FieldLabel htmlFor={fieldId}>
              {kind === "note" ? t("tasks.noteTitle") : t("tasks.viewName")}
            </FieldLabel>
            <Input
              ref={inputRef}
              id={fieldId}
              maxLength={100}
              disabled={saving}
              placeholder={
                kind === "note"
                  ? t("tasks.projectTree.notePlaceholder")
                  : kind === "board"
                    ? t("tasks.projectTree.boardPlaceholder")
                    : t("tasks.projectTree.listPlaceholder")
              }
              value={name}
              onChange={(event) => setName(event.target.value)}
            />
          </Field>

          {kind !== "note" && (
            <>
              <Field className="gap-1.5">
                <FieldLabel>{t("tasks.group")}</FieldLabel>
                <ToggleGroup
                  type="single"
                  variant="segmented"
                  size="sm"
                  className="w-full"
                  value={group}
                  onValueChange={(value) => {
                    if (value === "status" || value === "agent") {
                      setGroup(value);
                    }
                  }}
                >
                  <ToggleGroupItem value="status" className="flex-1">
                    {t("tasks.group.status")}
                  </ToggleGroupItem>
                  <ToggleGroupItem value="agent" className="flex-1">
                    {t("tasks.group.agent")}
                  </ToggleGroupItem>
                </ToggleGroup>
              </Field>

              <Field className="gap-1.5">
                <FieldLabel>{t("tasks.projectTree.viewScope")}</FieldLabel>
                <ToggleGroup
                  type="single"
                  variant="segmented"
                  size="sm"
                  className="w-full"
                  value={scope}
                  onValueChange={(value) => {
                    if (
                      value === "active" ||
                      value === "all" ||
                      value === "cancelled"
                    ) {
                      setScope(value);
                    }
                  }}
                >
                  <ToggleGroupItem value="active" className="flex-1">
                    {t("tasks.projectTree.scopeActive")}
                  </ToggleGroupItem>
                  <ToggleGroupItem value="all" className="flex-1">
                    {t("tasks.projectTree.scopeAll")}
                  </ToggleGroupItem>
                  <ToggleGroupItem value="cancelled" className="flex-1">
                    {t("tasks.projectTree.scopeCancelled")}
                  </ToggleGroupItem>
                </ToggleGroup>
              </Field>
            </>
          )}

          {!!error && <ErrorNotice error={error} />}

          <DialogFooter>
            <Button
              type="button"
              variant="ghost"
              disabled={saving}
              onClick={onClose}
            >
              {t("common.cancel")}
            </Button>
            <Button type="submit" disabled={saving || !name.trim()}>
              {kind === "note" ? t("tasks.create") : t("tasks.createView")}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
