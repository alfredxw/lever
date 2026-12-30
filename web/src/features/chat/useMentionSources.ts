import { useCallback, useMemo, useRef } from "react";
import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { clientApi, fetchLocalOverview } from "@/api/client";
import type {
  Overview,
  Reference,
  RemoteAgentTarget,
  ResourceReferenceGroup,
} from "@/api/types.gen";
import {
  compareIsoTimestamps,
  conversationActivityAt,
} from "@/features/agents/topicOrder";
import { cwdBasename } from "@/features/terminal/terminalReference";
import { listTerminals } from "@/features/terminal/terminalSession";
import type { ComposerOption } from "./composerActions";
import { displayChatTitle } from "./conversationTitle";
import { searchComposerOptions } from "./composerSearch";

type MentionOverviewSummary = Pick<
  Overview,
  "agents" | "chats" | "conversations"
>;

export function useMentionSources(
  enabled: boolean,
  query: string,
  agentId?: string,
  sessionId?: string,
  collaboratorIds?: string[],
  remoteCollaborators?: RemoteAgentTarget[],
) {
  const { t } = useTranslation();
  const lastSummariesRef = useRef<MentionOverviewSummary | undefined>(undefined);
  const selectSummaries = useCallback(
    ({ agents, chats, conversations }: Overview): MentionOverviewSummary => {
      const prev = lastSummariesRef.current;
      if (
        prev &&
        prev.agents === agents &&
        prev.chats === chats &&
        prev.conversations === conversations
      ) {
        return prev;
      }
      const next: MentionOverviewSummary = { agents, chats, conversations };
      lastSummariesRef.current = next;
      return next;
    },
    [],
  );
  const overview = useQuery({
    queryKey: ["overview"],
    queryFn: fetchLocalOverview,
    staleTime: Infinity,
    select: selectSummaries,
    enabled,
    subscribed: enabled,
  });
  const notes = useQuery({
    queryKey: ["task-notes", "references"],
    queryFn: ({ client, signal }) =>
      clientApi<Reference[]>(
        client,
        "/tasks/notes/references",
        undefined,
        "GET",
        signal,
      ),
    enabled,
    subscribed: enabled,
    retry: false,
  });
  const board = useQuery({
    queryKey: ["board-references"],
    queryFn: ({ client, signal }) =>
      clientApi<Reference[]>(
        client,
        "/tasks/board/references",
        undefined,
        "GET",
        signal,
      ),
    enabled,
    subscribed: enabled,
    retry: false,
  });
  const terminals = useQuery({
    queryKey: ["mention-terminals", agentId ?? ""],
    queryFn: ({ client }) => listTerminals(agentId!, undefined, client),
    enabled: enabled && Boolean(agentId),
    subscribed: enabled && Boolean(agentId),
    staleTime: 5_000,
    retry: false,
  });
  const trimmedQuery = query.trim();
  const resources = useQuery({
    queryKey: ["resource-references", trimmedQuery],
    queryFn: ({ client, signal }) => {
      const qs = new URLSearchParams({ limit: "25" });
      if (trimmedQuery) qs.set("q", trimmedQuery);
      return clientApi<ResourceReferenceGroup[]>(
        client,
        `/references/resources?${qs.toString()}`,
        undefined,
        "GET",
        signal,
      );
    },
    enabled,
    subscribed: enabled,
    placeholderData: keepPreviousData,
    retry: false,
  });
  const conversationOptions = useMemo<ComposerOption[]>(() => {
    if (!enabled) return [];
    const data = overview.data;
    const agents = new Map(data?.agents.map((agent) => [agent.id, agent.name]));
    const chats = new Map(data?.chats.map((chat) => [chat.id, chat]));
    const topicLabel = t("chat.topic");
    const chatLabel = t("workspace.chat");
    const newChat = t("workspace.newChat");
    return (data?.conversations ?? [])
      .filter((session) => session.id !== sessionId)
      .map((session) => {
        const topic = session.kind === "topic";
        const chat = chats.get(session.chatId);
        const chatTitle = chat ? displayChatTitle(chat, t) : undefined;
        const activityAt = conversationActivityAt(
          session,
          topic ? undefined : chat,
        );
        const name =
          (topic ? session.title : chatTitle) || (topic ? topicLabel : newChat);
        const description = [
          topic ? topicLabel : chatLabel,
          topic && chatTitle,
          agents.get(session.agentId),
        ]
          .filter(Boolean)
          .join(" · ");
        const reference: Reference = {
          id: session.id,
          path: "",
          kind: topic ? "topic" : "chat",
          name,
          description,
        };
        return {
          activityAt,
          activityMs: Date.parse(activityAt),
          option: {
            id: `${reference.kind}:${reference.id}`,
            name,
            description,
            timestamp: activityAt || undefined,
            reference,
          } satisfies ComposerOption,
        };
      })
      .sort(
        (a, b) =>
          // Parse once per conversation. Keep the nanosecond and invalid
          // timestamp ordering for ties, including missing timestamps.
          b.activityMs - a.activityMs ||
          compareIsoTimestamps(b.activityAt, a.activityAt) ||
          a.option.id.localeCompare(b.option.id),
      )
      .map(({ option }) => option);
  }, [enabled, overview.data, sessionId, t]);
  const groups = useMemo(() => {
    if (!enabled) return [];
    const data = overview.data;
    const collaborators: Reference[] = [
      ...(data?.agents ?? [])
        .filter((agent) => !agent.archived && collaboratorIds?.includes(agent.id))
        .map(
          (agent): Reference => ({
            id: agent.id,
            path: "",
            kind: "agent",
            name: agent.name,
            description: agent.profile.description || undefined,
          }),
        ),
      ...(remoteCollaborators ?? []).map(
        (target): Reference => ({
          id: target.agentId,
          deviceId: target.deviceId,
          deviceName: target.deviceName,
          path: "",
          kind: "agent",
          name: target.name,
          description: [target.deviceName, target.description]
            .filter(Boolean)
            .join(" · "),
        }),
      ),
    ];
    function group(label: string, refs: Reference[]) {
      const options = refs.map((reference) => ({
        id: `${reference.kind}:${reference.deviceId ? `${reference.deviceId}:` : ""}${reference.id}`,
        name: reference.name || t("tasks.note"),
        description:
          reference.description ||
          (reference.kind === "automationTask" ? t("automations.title") : ""),
        reference: reference.name
          ? reference
          : { ...reference, name: t("tasks.note") },
      }));
      return { label, options: searchComposerOptions(options, query) };
    }
    const terminalOptions: ComposerOption[] = [...(terminals.data ?? [])]
      .sort((a, b) => {
        const aMatch = sessionId && a.sessionId === sessionId ? 0 : 1;
        const bMatch = sessionId && b.sessionId === sessionId ? 0 : 1;
        if (aMatch !== bMatch) return aMatch - bMatch;
        return b.updatedAt.localeCompare(a.updatedAt);
      })
      .map((item): ComposerOption => {
        const dir = cwdBasename(item.cwd);
        const heading = item.lastCommand || dir || item.id.slice(0, 8);
        const exitTag =
          typeof item.lastExitCode === "number" && item.lastExitCode !== 0
            ? `exit ${item.lastExitCode}`
            : item.status === "exited" && typeof item.exitCode === "number"
              ? `exit ${item.exitCode}`
              : undefined;
        const terminalWord = t("workspace.terminal");
        const name = `${terminalWord} · ${heading}`;
        const descriptionParts = [
          exitTag,
          item.cwd || item.id.slice(0, 8),
          terminalWord.toLowerCase() === "terminal" ? undefined : "terminal",
        ].filter(Boolean);
        return {
          id: `terminal:${item.id}`,
          name,
          description: descriptionParts.join(" · "),
          terminalTarget: {
            agentId: item.agentId || agentId || "",
            terminalId: item.id,
            sessionId: item.sessionId,
            cwd: item.cwd,
          },
        };
      });
    const noteRefs = notes.data ?? [];
    const resourceGroups = (resources.data ?? [])
      .filter((entry) => entry.references?.length > 0)
      .map((entry) => ({
        label: entry.label || t("composer.externalContextGroup"),
        options: entry.references.map((reference) => ({
          id: `${reference.kind}:${reference.id}`,
          name: reference.name || entry.label || t("composer.externalContextTitle"),
          description: reference.description || "",
          reference: reference.name
            ? reference
            : {
                ...reference,
                name: entry.label || t("composer.externalContextTitle"),
              },
        })),
      }));
    return [
      {
        label: t("composer.terminalsGroup"),
        options: searchComposerOptions(terminalOptions, query, {
          preserveOrder: true,
        }),
      },
      {
        label: t("composer.conversationsGroup"),
        options: searchComposerOptions(conversationOptions, query, {
          preserveOrder: true,
        }),
      },
      group(t("composer.workItemsGroup"), [
        ...(board.data ?? []),
        ...noteRefs.filter((ref) => ref.kind === "noteTask"),
      ]),
      group(
        t("composer.notesGroup"),
        noteRefs.filter((ref) => ref.kind === "note"),
      ),
      ...resourceGroups,
      group(t("composer.collaboratorsGroup"), collaborators),
    ];
  }, [
    enabled,
    conversationOptions,
    query,
    agentId,
    sessionId,
    collaboratorIds,
    remoteCollaborators,
    overview.data,
    board.data,
    notes.data,
    resources.data,
    terminals.data,
    t,
  ]);
  return { groups, queries: [overview, board, notes, resources, terminals] };
}
