import { useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { useMutation } from "@tanstack/react-query";
import { Forward, LoaderCircle } from "lucide-react";
import {
  agentAddressKey,
  HostProvider,
  useHostRegistry,
  type HostId,
  type HostRuntime,
} from "@/api/hostContext";
import type { Agent, MessageQuote, Run, SendInput } from "@/api/types.gen";
import type { WorkbenchOverview } from "@/components/workbench/workbenchOverview";
import { ErrorNotice } from "@/components/common";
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
import { SearchableSelect } from "@/components/ui/searchable-select";
import { Textarea } from "@/components/ui/textarea";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { AgentAvatar } from "@/features/agents/AgentAvatar";
import {
  buildForwardSendInput,
  resolveForwardChat,
  type ForwardDestinationMode,
} from "./forwardModel";
import { QuotedMessage } from "./QuotedMessage";

export type ForwardMessageResult = {
  hostId: HostId;
  run: Run;
  agentId: string;
  agentName: string;
  mode: ForwardDestinationMode;
};

type ForwardAgentEntry = {
  key: string;
  host: HostRuntime;
  agent: Agent;
  deviceName?: string;
};

export function ForwardMessageDialog({
  message,
  sourceHostId,
  overviewsByHost,
  onClose,
  onForwarded,
}: {
  message: MessageQuote;
  sourceHostId: HostId;
  overviewsByHost: ReadonlyMap<HostId, WorkbenchOverview>;
  onClose: () => void;
  onForwarded: (result: ForwardMessageResult) => void;
}) {
  const { t } = useTranslation();
  const registry = useHostRegistry();
  const [selectedKey, setSelectedKey] = useState("");
  const [mode, setMode] = useState<ForwardDestinationMode>("topic");
  const [note, setNote] = useState("");
  const submission = useRef<{
    hostId: HostId;
    input: SendInput;
  }>(undefined);
  const clearPendingSubmission = () => {
    submission.current = undefined;
  };

  const agentEntries = useMemo<ForwardAgentEntry[]>(() => {
    const out: ForwardAgentEntry[] = [];
    for (const host of registry.hosts) {
      if (
        !host.capabilities.online ||
        !host.capabilities.canControl ||
        host.capabilities.draining
      ) {
        continue;
      }
      const overview = overviewsByHost.get(host.id);
      if (!overview) continue;
      const deviceName = host.isRemote ? host.node?.name : undefined;
      for (const agent of overview.agents) {
        if (agent.archived) continue;
        out.push({
          key: agentAddressKey(host.id, agent.id),
          host,
          agent,
          deviceName,
        });
      }
    }
    return out;
  }, [registry.hosts, overviewsByHost]);

  const agentOptions = useMemo(
    () =>
      agentEntries.map((entry) => ({
        id: entry.key,
        label: entry.agent.name,
        description: entry.deviceName,
        keywords: entry.deviceName ? [entry.deviceName] : undefined,
        icon: (
          <HostProvider host={entry.host}>
            <AgentAvatar agent={entry.agent} size="sm" />
          </HostProvider>
        ),
      })),
    [agentEntries],
  );

  const selectedEntry = agentEntries.find((entry) => entry.key === selectedKey);
  const selectedAgent = selectedEntry?.agent;
  const targetHost = selectedEntry?.host;
  const targetOverview = targetHost
    ? overviewsByHost.get(targetHost.id)
    : undefined;
  const targetChat = useMemo(
    () =>
      selectedAgent
        ? resolveForwardChat(targetOverview, selectedAgent.id)
        : undefined,
    [targetOverview, selectedAgent],
  );

  const forward = useMutation({
    mutationFn: async (): Promise<ForwardMessageResult> => {
      if (!selectedEntry || !targetHost || !selectedAgent) {
        throw new Error(t("chat.chooseAgent"));
      }
      // Retrying a lost send response must replay the exact same commandId and
      // payload even if live sync has already added the newly created Chat to
      // overview; only explicit user edits clear the staged submission.
      if (!submission.current) {
        submission.current = {
          hostId: targetHost.id,
          input: buildForwardSendInput({
            commandId: crypto.randomUUID(),
            agentId: selectedAgent.id,
            mode,
            chatId: targetChat?.id,
            text: note,
            quote: message,
          }),
        };
      }
      const staged = submission.current;
      const run = await targetHost.api<Run>("/messages", staged.input);
      return {
        hostId: targetHost.id,
        run,
        agentId: selectedAgent.id,
        agentName: selectedEntry.deviceName
          ? `${selectedAgent.name} · ${selectedEntry.deviceName}`
          : selectedAgent.name,
        mode,
      };
    },
    onSuccess: (result) => {
      const host = registry.getHost(result.hostId);
      if (host) {
        void host.client.invalidateQueries({ queryKey: ["overview"] });
        void host.client.invalidateQueries({
          queryKey: ["agent-topics", result.agentId],
        });
        if (result.run.chatId) {
          void host.client.invalidateQueries({
            queryKey: ["chat", result.run.chatId],
          });
        }
      }
      onForwarded(result);
    },
    onSettled: () => {
      const host = targetHost ?? registry.getHost(sourceHostId);
      void host?.client.invalidateQueries({ queryKey: ["overview"] });
    },
  });

  const canSubmit = Boolean(selectedEntry) && !forward.isPending;

  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !forward.isPending) onClose();
      }}
    >
      <DialogContent
        className="sm:max-w-md"
        showCloseButton={!forward.isPending}
      >
        <DialogHeader>
          <DialogTitle>{t("chat.forward")}</DialogTitle>
          <DialogDescription>{t("chat.forwardDescription")}</DialogDescription>
        </DialogHeader>
        <div className="rounded-lg bg-muted p-3">
          <QuotedMessage quote={message} />
        </div>
        <Field>
          <FieldLabel htmlFor="forward-agent">
            {t("chat.forwardAgent")}
          </FieldLabel>
          <SearchableSelect
            id="forward-agent"
            label={t("chat.forwardAgent")}
            placeholder={t("chat.chooseAgent")}
            searchLabel={t("tasks.searchAgents")}
            emptyLabel={t("tasks.noAgents")}
            options={agentOptions}
            value={selectedEntry?.key}
            className="w-full"
            disabled={forward.isPending || !agentOptions.length}
            onChange={(nextKey) => {
              clearPendingSubmission();
              setSelectedKey(nextKey);
            }}
          />
        </Field>
        <Field>
          <FieldLabel>{t("chat.forwardDestination")}</FieldLabel>
          <ToggleGroup
            type="single"
            required
            variant="segmented"
            size="sm"
            className="w-full"
            value={mode}
            disabled={forward.isPending}
            aria-label={t("chat.forwardDestination")}
            onValueChange={(value) => {
              if (value === "topic" || value === "main") {
                clearPendingSubmission();
                setMode(value);
              }
            }}
          >
            <ToggleGroupItem value="topic" className="flex-1">
              {t("chat.forwardDestinationTopic")}
            </ToggleGroupItem>
            <ToggleGroupItem value="main" className="flex-1">
              {t("chat.forwardDestinationMain")}
            </ToggleGroupItem>
          </ToggleGroup>
        </Field>
        <Field>
          <FieldLabel htmlFor="forward-note">
            {t("chat.forwardNote")}
          </FieldLabel>
          <Textarea
            id="forward-note"
            value={note}
            onChange={(event) => {
              clearPendingSubmission();
              setNote(event.target.value);
            }}
            onKeyDown={(event) => {
              if (
                (event.metaKey || event.ctrlKey) &&
                event.key === "Enter" &&
                !event.nativeEvent.isComposing &&
                canSubmit
              ) {
                event.preventDefault();
                forward.mutate();
              }
            }}
            placeholder={t("chat.forwardNotePlaceholder")}
            disabled={forward.isPending}
          />
        </Field>
        {forward.error && <ErrorNotice error={forward.error} />}
        <DialogFooter>
          <Button
            variant="outline"
            disabled={forward.isPending}
            onClick={onClose}
          >
            {t("common.close")}
          </Button>
          <Button disabled={!canSubmit} onClick={() => forward.mutate()}>
            {forward.isPending ? (
              <LoaderCircle className="animate-spin" />
            ) : (
              <Forward />
            )}
            {t("chat.forwardSend")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
