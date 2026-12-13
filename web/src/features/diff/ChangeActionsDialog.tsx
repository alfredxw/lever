import { useEffect, useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { useHost } from "@/api/hostContext";
import type {
  Agent,
  ChangeAction,
  ChangeActionSettings,
  Overview,
  Project,
} from "@/api/types.gen";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import {
  useResolvedGlobalChangeActions,
  useSaveChangeActionSettings,
} from "./changeActions";
import { ChangeActionsEditor } from "./ChangeActionsEditor";

type DialogScope = "scoped" | "global";

export function ChangeActionsDialog({
  open,
  onOpenChange,
  agent,
  project,
  settings,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  agent?: Agent;
  project?: Project;
  settings: ChangeActionSettings;
}) {
  const { t } = useTranslation();
  const host = useHost();
  const isProjectScoped = Boolean(agent?.profile.projectId && project);
  const canEditScoped = Boolean(
    agent && !agent.archived && (!agent.profile.projectId || project),
  );
  const scopedActions = isProjectScoped
    ? (project?.changeActions ?? [])
    : (agent?.profile.changeActions ?? []);

  const globalActions = useResolvedGlobalChangeActions(settings);
  const saveGlobal = useSaveChangeActionSettings();

  const saveProjectActions = useMutation({
    mutationFn: (next: ChangeAction[]) => {
      if (!project) throw new Error(t("common.error"));
      const payload: Project = {
        ...project,
        changeActions: next.length ? next : undefined,
      };
      return host.api<Project>(`/projects/${project.id}`, payload, "PUT");
    },
    onSuccess: (saved) => {
      host.client.setQueryData<Overview>(["overview"], (current) =>
        current
          ? {
              ...current,
              projects: (current.projects ?? []).map((item) =>
                item.id === saved.id ? saved : item,
              ),
              agents: (current.agents ?? []).map((item) =>
                item.profile.projectId === saved.id
                  ? {
                      ...item,
                      profile: {
                        ...item.profile,
                        changeActions: saved.changeActions
                          ? saved.changeActions.map((a) => ({ ...a }))
                          : undefined,
                      },
                    }
                  : item,
              ),
            }
          : current,
      );
      void host.client.invalidateQueries({ queryKey: ["overview"] });
    },
    onError: (error) => {
      toast.error(error.message);
      void host.client.invalidateQueries({ queryKey: ["overview"] });
    },
  });

  const saveAgentActions = useMutation({
    mutationFn: (next: ChangeAction[]) => {
      if (!agent) throw new Error(t("common.error"));
      const payload: Agent = {
        ...agent,
        profile: {
          ...agent.profile,
          changeActions: next.length ? next : undefined,
        },
      };
      return host.api<Agent>(`/agents/${agent.id}`, payload, "PUT");
    },
    onSuccess: (saved) => {
      host.client.setQueryData<Overview>(["overview"], (current) =>
        current
          ? {
              ...current,
              agents: (current.agents ?? []).map((item) =>
                item.id === saved.id ? saved : item,
              ),
            }
          : current,
      );
      void host.client.invalidateQueries({ queryKey: ["overview"] });
    },
    onError: (error) => {
      toast.error(error.message);
      void host.client.invalidateQueries({ queryKey: ["overview"] });
    },
  });

  const [scope, setScope] = useState<DialogScope>("global");

  useEffect(() => {
    if (!open) return;
    setScope(canEditScoped && scopedActions.length > 0 ? "scoped" : "global");
    // Only reset initial tab when opening or switching target agent.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, agent?.id, project?.id]);

  const activeScope: DialogScope = canEditScoped ? scope : "global";
  const savingScoped =
    saveProjectActions.isPending || saveAgentActions.isPending;

  const scopedTabLabel = isProjectScoped
    ? t("changeActions.tabProject", {
        name: project!.name,
        count: scopedActions.length,
      })
    : t("changeActions.tabAgent", { count: scopedActions.length });

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="change-actions-dialog sm:max-w-[580px]">
        <DialogHeader>
          <DialogTitle>{t("changeActions.dialogTitle")}</DialogTitle>
          <DialogDescription className="sr-only">
            {t("settings.changeActionsDescription")}
          </DialogDescription>
        </DialogHeader>

        {canEditScoped && (
          <div className="change-actions-dialog-scope">
            <ToggleGroup
              type="single"
              variant="outline"
              spacing={0}
              value={activeScope}
              aria-label={t("changeActions.dialogTitle")}
              onValueChange={(value) => {
                if (value === "scoped" || value === "global") setScope(value);
              }}
            >
              <ToggleGroupItem value="scoped" className="max-w-[240px]">
                <span className="truncate">{scopedTabLabel}</span>
              </ToggleGroupItem>
              <ToggleGroupItem value="global">
                <span className="tabular-nums">
                  {t("changeActions.tabGlobal", {
                    count: globalActions.length,
                  })}
                </span>
              </ToggleGroupItem>
            </ToggleGroup>
            <span className="text-xs text-muted-foreground">
              {activeScope === "scoped"
                ? t("changeActions.scopeNoteScoped")
                : t("changeActions.scopeNoteGlobal")}
            </span>
          </div>
        )}

        <div className="change-actions-dialog-body">
          {activeScope === "scoped" ? (
            <ChangeActionsEditor
              key={`scoped:${isProjectScoped ? project!.id : agent!.id}`}
              scope={isProjectScoped ? "project" : "agent"}
              actions={scopedActions}
              disabled={savingScoped}
              onChange={(next) => {
                if (isProjectScoped) saveProjectActions.mutate(next);
                else saveAgentActions.mutate(next);
              }}
            />
          ) : (
            <ChangeActionsEditor
              key="global"
              scope="global"
              actions={globalActions}
              customized={settings.customized}
              disabled={saveGlobal.isPending}
              onChange={(actions) =>
                saveGlobal.mutate(
                  { customized: true, actions },
                  { onError: (error) => toast.error(error.message) },
                )
              }
              onReset={() =>
                saveGlobal.mutate(
                  { customized: false, actions: [] },
                  { onError: (error) => toast.error(error.message) },
                )
              }
            />
          )}
        </div>

        <DialogFooter className="items-center sm:justify-between">
          <span className="text-xs text-muted-foreground">
            {t("settings.autoSave")}
          </span>
          <DialogClose asChild>
            <Button type="button" size="sm">
              {t("changeActions.done")}
            </Button>
          </DialogClose>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
