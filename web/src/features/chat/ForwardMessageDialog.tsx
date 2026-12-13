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
import { Field, FieldDescription, FieldLabel } from "@/components/ui/field";
import { SearchableSelect } from "@/components/ui/searchable-select";
import { Textarea } from "@/components/ui/textarea";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { AgentAvatar } from "@/features/agents/AgentAvatar";
import { displayChatTitle } from "./conversationTitle";
import {
  buildForwardSendInput,
  eligibleForwardChats,
  resolveForwardChatId,
  type ForwardDestinationMode,
} from "./forwardModel";
import { QuotedMessage } from "./QuotedMessage";

export type ForwardMessageResult = {
  hostId: HostId;
  run: Run;
  agentId: string;
  agentName: string;
  mode: ForwardDestinationMode;
  createdNewChat: boolean;
  chatTitle?: string;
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
  sourceChatId,
  overviewsByHost,
  onClose,
  onForwarded,
}: {
  message: MessageQuote;
  sourceHostId: HostId;
  sourceChatId?: string;
  overviewsByHost: ReadonlyMap<HostId, WorkbenchOverview>;
  onClose: () => void;
  onForwarded: (result: ForwardMessageResult) => void;
}) {
  const { t } = useTranslation();
  const registry = useHostRegistry();
  const [selectedKey, setSelectedKey] = useState("");
  const [mode, setMode] = useState<ForwardDestinationMode>("topic");
  const [chatId, setChatId] = useState("");
  const [note, setNote] = useState("");
  const submission = useRef<{
    hostId: HostId;
    input: SendInput;
    createdNewChat: boolean;
    chatTitle?: string;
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
  const sourceOverview = overviewsByHost.get(sourceHostId);
  const sameHostAsSource = targetHost?.id === sourceHostId;
  const resolvedSourceChatId = sameHostAsSource
    ? sourceChatId ||
      sourceOverview?.runs.find((run) => run.id === message.runId)?.chatId
    : undefined;

  const ownedChats = useMemo(
    () =>
      selectedAgent && targetOverview
        ? eligibleForwardChats(targetOverview.chats, selectedAgent.id)
        : [],
    [targetOverview, selectedAgent],
  );
  const effectiveChatId = useMemo(
    () =>
      selectedAgent && targetOverview
        ? resolveForwardChatId(
            targetOverview.chats,
            selectedAgent.id,
            chatId,
            resolvedSourceChatId,
          )
        : "",
    [targetOverview, selectedAgent, chatId, resolvedSourceChatId],
  );
  const targetChat =
    mode === "topic" && effectiveChatId
      ? ownedChats.find((chat) => chat.id === effectiveChatId)
      : undefined;

  const chatOptions = useMemo(() => {
    const currentLabel = t("chat.forwardCurrentChat");
    return ownedChats.map((chat) => {
      const isCurrent = chat.id === resolvedSourceChatId;
      return {
        id: chat.id,
        label: displayChatTitle(chat, t),
        description: isCurrent ? currentLabel : undefined,
        keywords: isCurrent ? [currentLabel] : undefined,
      };
    });
  }, [ownedChats, resolvedSourceChatId, t]);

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
          createdNewChat: mode === "newChat" || !targetChat,
          chatTitle: targetChat ? displayChatTitle(targetChat, t) : undefined,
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
        createdNewChat: staged.createdNewChat,
        chatTitle: staged.chatTitle,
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
              setChatId("");
            }}
          />
        </Field>
        <Field>
          <FieldLabel>{t("chat.forwardDestination")}</FieldLabel>
          <ToggleGroup
            type="single"
            required
            variant="outline"
            size="sm"
            spacing={0}
            value={mode}
            disabled={forward.isPending}
            aria-label={t("chat.forwardDestination")}
            onValueChange={(value) => {
              if (value === "topic" || value === "newChat") {
                clearPendingSubmission();
                setMode(value);
              }
            }}
          >
            <ToggleGroupItem value="topic">
              {t("chat.forwardDestinationTopic")}
            </ToggleGroupItem>
            <ToggleGroupItem value="newChat">
              {t("chat.forwardDestinationNewChat")}
            </ToggleGroupItem>
          </ToggleGroup>
          {mode === "topic" && selectedAgent && ownedChats.length === 0 && (
            <FieldDescription>
              {t("chat.forwardNoExistingChats")}
            </FieldDescription>
          )}
        </Field>
        {mode === "topic" && selectedAgent && ownedChats.length > 0 && (
          <Field>
            <FieldLabel htmlFor="forward-chat">
              {t("chat.forwardTargetChat")}
            </FieldLabel>
            <SearchableSelect
              id="forward-chat"
              label={t("chat.forwardTargetChat")}
              placeholder={t("automations.selectChat")}
              searchLabel={t("conversationSearch.searchChats")}
              emptyLabel={t("tasks.noMatches")}
              align="start"
              className="w-full"
              value={effectiveChatId || undefined}
              disabled={forward.isPending}
              options={chatOptions}
              onChange={(nextChatId) => {
                clearPendingSubmission();
                setChatId(nextChatId);
              }}
            />
          </Field>
        )}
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
