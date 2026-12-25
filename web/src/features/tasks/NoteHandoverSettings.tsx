import { useEffect, useId, useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { useHost } from "@/api/hostContext";
import type { Agent, NoteHandover, TaskNote } from "@/api/types.gen";
import { ErrorNotice } from "@/components/common";
import { Button } from "@/components/ui/button";
import {
  Field,
  FieldContent,
  FieldDescription,
  FieldGroup,
  FieldLabel,
  FieldTitle,
} from "@/components/ui/field";
import { Skeleton } from "@/components/ui/skeleton";
import { Switch } from "@/components/ui/switch";
import { useAutoSave } from "@/hooks/useAutoSave";
import { NoteHandoverSheet } from "./NoteHandoverSheet";
import { TaskAgentSelect } from "./TaskAgentSelect";
import { noteHandoverQuery } from "./useTaskDispatch";

type SettingsProps = {
  note: TaskNote;
  agents: Agent[];
  onClose: () => void;
  onCloseAutoFocus: (event: Event) => void;
};

function handoverSignature(settings: NoteHandover) {
  return JSON.stringify([settings.agentId ?? "", !!settings.oneClick]);
}

export function NoteHandoverSettings(props: SettingsProps) {
  const { t } = useTranslation();
  const query = useQuery(noteHandoverQuery(props.note.id));
  return (
    <NoteHandoverSheet
      title={t("tasks.handoverSettings")}
      onClose={props.onClose}
      onCloseAutoFocus={props.onCloseAutoFocus}
    >
      {query.data ? (
        <SettingsForm
          key={props.note.id}
          noteId={props.note.id}
          agents={props.agents}
          initial={query.data}
        />
      ) : (
        <div className="task-handover-body">
          {query.error ? (
            <ErrorNotice
              error={query.error}
              retry={() => void query.refetch()}
            />
          ) : (
            <Skeleton className="h-20" />
          )}
        </div>
      )}
    </NoteHandoverSheet>
  );
}

function SettingsForm({
  noteId,
  agents,
  initial,
}: Pick<SettingsProps, "agents"> & {
  noteId: string;
  initial: NoteHandover;
}) {
  const { t } = useTranslation();
  const host = useHost();
  const queryClient = host.client;
  const [agentId, setAgent] = useState(initial.agentId ?? "");
  const [oneClick, setOneClick] = useState(initial.oneClick ?? false);
  const oneClickId = useId();
  const initialSig = handoverSignature(initial);
  const prevInitialSig = useRef(initialSig);
  const pendingOwnEchoes = useRef<string[]>([]);

  const autoSave = useAutoSave<NoteHandover, NoteHandover>({
    initialSignature: initialSig,
    save: (settings) =>
      host.api<NoteHandover>(`/tasks/notes/${noteId}/handover`, settings, "PUT"),
    onSaved: (settings) => {
      const sig = handoverSignature(settings);
      if (sig !== prevInitialSig.current) pendingOwnEchoes.current.push(sig);
      queryClient.setQueryData(noteHandoverQuery(noteId).queryKey, settings);
    },
  });

  useEffect(() => {
    if (initialSig === prevInitialSig.current) return;
    prevInitialSig.current = initialSig;
    const echoIndex = pendingOwnEchoes.current.indexOf(initialSig);
    if (echoIndex !== -1) {
      pendingOwnEchoes.current.splice(0, echoIndex + 1);
      return;
    }
    pendingOwnEchoes.current = [];
    autoSave.syncSaved(initialSig);
    if (!autoSave.saving && !autoSave.pending && !autoSave.error) {
      setAgent(initial.agentId ?? "");
      setOneClick(initial.oneClick ?? false);
    }
  }, [
    initial.agentId,
    initial.oneClick,
    initialSig,
    autoSave.saving,
    autoSave.pending,
    autoSave.error,
    autoSave.syncSaved,
  ]);

  const agent = agents.find((item) => item.id === agentId);

  function apply(next: { agentId: string; oneClick: boolean }) {
    setAgent(next.agentId);
    setOneClick(next.oneClick);
    const nextAgent = agents.find((item) => item.id === next.agentId);
    const valid = !next.agentId || !!nextAgent;
    if (!valid) {
      autoSave.cancelPending();
      return;
    }
    const payload: NoteHandover = {
      agentId: nextAgent?.id,
      oneClick: next.oneClick,
    };
    autoSave.schedule(payload, handoverSignature(payload), "immediate");
  }

  return (
    <div className="task-handover-body">
      <FieldGroup>
        <Field>
          <FieldTitle>{t("tasks.handoverDefaultAgent")}</FieldTitle>
          <div className="flex min-w-0 items-center gap-2">
            <TaskAgentSelect
              agents={agents}
              label={t("tasks.handoverDefaultAgent")}
              value={agent?.id}
              className="flex-1"
              onChange={(id) => {
                if (agentId === id) return;
                apply({ agentId: id, oneClick });
              }}
            />
            {agentId && (
              <Button
                type="button"
                variant="ghost"
                onClick={() => apply({ agentId: "", oneClick })}
              >
                {t("tasks.handoverClearAgent")}
              </Button>
            )}
          </div>
          <FieldDescription>
            {t("tasks.handoverDefaultAgentHelp")}
          </FieldDescription>
        </Field>
        <Field orientation="horizontal">
          <FieldContent>
            <FieldLabel htmlFor={oneClickId}>
              {t("tasks.oneClickHandover")}
            </FieldLabel>
            <FieldDescription id={oneClickId + "-help"}>
              {t("tasks.oneClickHandoverHelp")}
            </FieldDescription>
          </FieldContent>
          <Switch
            id={oneClickId}
            aria-describedby={oneClickId + "-help"}
            checked={oneClick}
            onCheckedChange={(checked) =>
              apply({ agentId, oneClick: checked })
            }
          />
        </Field>
      </FieldGroup>
      {autoSave.saving && (
        <p role="status" className="text-xs text-muted-foreground">
          {t("common.saving")}
        </p>
      )}
      {!!autoSave.error && (
        <ErrorNotice error={autoSave.error} retry={autoSave.retry} />
      )}
    </div>
  );
}
