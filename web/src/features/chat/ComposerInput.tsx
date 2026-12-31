import {
  memo,
  useContext,
  useEffect,
  useLayoutEffect,
  useImperativeHandle,
  useId,
  useMemo,
  useRef,
  useState,
  type RefObject,
} from "react";
import { useQuery } from "@tanstack/react-query";
import { ArrowLeft } from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { clientApi, fetchLocalOverview } from "@/api/client";
import { Dialogs } from "@/api/desktop";
import { useHost } from "@/api/hostContext";
import type {
  NativeCommand,
  Overview,
  Reference,
  RemoteAgentTarget,
  SessionGoal,
} from "@/api/types.gen";
import { EditorContent, useEditor, type Editor } from "@tiptap/react";
import type { JSONContent } from "@tiptap/core";
import { closeHistory } from "@tiptap/pm/history";
import { Fragment, Slice } from "@tiptap/pm/model";
import type { EditorView } from "@tiptap/pm/view";
import { ReferenceNode } from "./ReferenceNode";
import { ComposerSuggestion } from "./ComposerSuggestion";
import { useMentionSources } from "./useMentionSources";
import {
  markdownPrompt,
  promptExtensions,
  serializePrompt,
  textPrompt,
} from "./prompt";
import {
  matchComposerTrigger,
  rankMentionGroups,
  searchComposerOptions,
  type ComposerTrigger,
} from "./composerSearch";
import { composerCompositionEvents } from "./composerComposition";
import { hasDraggedFiles } from "./composerFiles";
import {
  hasLeverReferenceHtml,
  isPasteAsTextShortcut,
  MAX_MESSAGE_TEXT_BYTES,
  PASTE_AS_TEXT_WINDOW_MS,
  pastedTextDisposition,
  utf8ByteLength,
  wouldTextPasteExceedLimit,
} from "./composerTextPaste";
import {
  actionOptions,
  goalOptions,
  runtimeOptions,
  type ComposerBrowser,
  type ComposerCommand,
  type ComposerOption as Option,
} from "./composerActions";
import {
  Popover,
  PopoverAnchor,
  PopoverContent,
} from "@/components/ui/popover";
import { Button } from "@/components/ui/button";
import { Empty } from "@/components/ui/empty";
import { Input } from "@/components/ui/input";
import { useComposerShortcuts } from "@/features/settings/Preferences";
import { isDesktop, isMac } from "@/features/settings/shortcuts";
import { buildTerminalChatContext } from "@/features/terminal/terminalReference";
import { fetchTerminalSnapshot } from "@/features/terminal/terminalSession";
import {
  draftNoteQuery,
  taskNoteQuery,
  taskNotesQuery,
} from "@/features/tasks/noteQueries";
import {
  noteBlocksToComposerContent,
  parseNoteInputDraftsFromMarkdown,
  sortNoteInputDrafts,
  type NoteDraftAsset,
  type ParsedNoteInputDraft,
  type SourceNoteDraftRef,
} from "@/features/tasks/noteInputDrafts";
import {
  removeInputDraftFromNote,
  restoreInputDraftToNote,
  useTaskDraftSummaries,
} from "@/features/tasks/useTaskNote";
import {
  detectPastedSecrets,
  type PendingSecret,
} from "./secretDetection";
import { ComposerContext, ReferenceScopeContext } from "./ComposerContext";

const extensions = [...promptExtensions, ReferenceNode];

// A moved prompt keeps its JSON object across the two retained editors.
// Keep selection local to that object, out of persisted draft data.
const movedSelections = new WeakMap<JSONContent, { from: number; to: number }>();

export type ComposerInputHandle = {
  focus: (position?: "end") => void;
  rememberSelection: () => void;
  getContent: () => JSONContent | null;
  flush: () => void;
};

type Trigger = ComposerTrigger & { passive?: boolean };
type DismissedTrigger = { prefix: string; start: number };
type Actions = {
  id: string;
  browser: ComposerBrowser | null;
  navigate: (browser: ComposerBrowser | null) => void;
  attach: () => void;
  saveDraft?: () => void;
  runApprovals?: { allowed: boolean; toggle: () => void };
};

export const ComposerInput = memo(function ComposerInput({
  agentId,
  chatId,
  draftAgentId,
  sessionId,
  workingCopyId,
  provider,
  nativeCommands,
  disabledSkills,
  commandText,
  goal,
  runtimeType,
  actions,
  scopeKey,
  reply,
  fixedDestination,
  suggestions = true,
  useAgentProfiles,
  canStartComparison,
  canStartAfter,
  waitingForRuns,
  canStartSide,
  sideActive,
  canResetContext,
  canSaveDraft,
  canReadDrafts,
  canWriteDrafts,
  hasExtraDraftContent,
  collaboratorIds,
  remoteCollaborators,
  value,
  empty,
  onChange,
  onCommand,
  onSaveDraft,
  onTrackSourceNoteDraft,
  onRestoreDraftAssets,
  textbox,
  onSubmit,
  onFiles,
  onPasteLargeText,
  onPasteSecrets,
  onEscape,
  label,
  placeholder,
  disabled,
  visible: isVisible,
  autoFocus,
}: {
  agentId?: string;
  chatId: string;
  draftAgentId?: string;
  sessionId?: string;
  workingCopyId?: string;
  provider: string;
  nativeCommands?: { session?: NativeCommand[]; catalog?: NativeCommand[] };
  disabledSkills?: string[];
  commandText?: string;
  goal?: SessionGoal;
  runtimeType?: string;
  actions?: Actions;
  scopeKey: string;
  reply?: boolean;
  fixedDestination?: boolean;
  suggestions?: boolean;
  useAgentProfiles?: boolean;
  canStartComparison: boolean;
  canStartAfter?: boolean;
  waitingForRuns?: boolean;
  canStartSide?: boolean;
  sideActive?: boolean;
  canResetContext?: boolean;
  canSaveDraft?: boolean;
  canReadDrafts?: boolean;
  canWriteDrafts?: boolean;
  hasExtraDraftContent?: boolean;
  collaboratorIds?: string[];
  remoteCollaborators?: RemoteAgentTarget[];
  value: JSONContent;
  empty: boolean;
  onChange: (content: JSONContent) => void;
  onCommand: (command: ComposerCommand) => void;
  onSaveDraft?: (content?: JSONContent) => void;
  onTrackSourceNoteDraft?: (source?: SourceNoteDraftRef) => void;
  onRestoreDraftAssets?: (assets: readonly NoteDraftAsset[]) => void;
  textbox: RefObject<ComposerInputHandle | null>;
  onSubmit: (alternate: boolean) => void;
  onFiles?: (files: File[]) => void;
  onPasteLargeText?: (
    text: string,
    options: { wouldExceedInputLimit: boolean },
  ) => boolean;
  onPasteSecrets?: (secrets: PendingSecret[]) => void;
  onEscape?: () => void;
  label: string;
  placeholder: string;
  disabled?: boolean;
  visible?: boolean;
  autoFocus?: boolean;
}) {
  const { t } = useTranslation();
  const host = useHost();
  const composer = useContext(ComposerContext);
  const referenceScope = useMemo(
    () => ({ sessionId, workingCopyId }),
    [sessionId, workingCopyId],
  );
  const inserted = useRef<string>(undefined);
  const pasteAsTextUntil = useRef(0);
  const compositionEvents = useMemo(composerCompositionEvents, []);
  const shortcuts = useComposerShortcuts();
  const listId = useId();
  const menu = useRef<HTMLDivElement>(null);
  const searchInput = useRef<HTMLInputElement>(null);
  const [trigger, setTrigger] = useState<Trigger | null>(null);
  const dismissed = useRef<DismissedTrigger[]>([]);
  const [highlight, setHighlight] = useState<{
    search: string;
    id: string;
  } | null>(null);
  const [fileQuery, setFileQuery] = useState("");
  const browser = actions?.browser;
  const kind = browser?.page ?? trigger?.kind;
  const commandList =
    kind === "command" || kind === "actions" || kind === "goal";
  const lookupKind = commandList ? "slash" : "file";
  const query = (browser ?? trigger)?.query ?? "";
  const mentions = useMentionSources(
    kind === "mention",
    query,
    agentId ?? draftAgentId,
    sessionId,
    collaboratorIds,
    remoteCollaborators,
  );
  const draftFeatureEnabled =
    Boolean(canReadDrafts) && !disabled && isVisible !== false;
  const draftSettingQuery = useQuery({
    ...draftNoteQuery,
    enabled: draftFeatureEnabled,
    staleTime: Infinity,
    retry: false,
  });
  const configuredDraftNoteId = draftSettingQuery.data?.noteId ?? "";
  const draftNotesListQuery = useQuery({
    ...taskNotesQuery,
    enabled: draftFeatureEnabled && Boolean(configuredDraftNoteId),
    retry: false,
  });
  const activeDraftNoteId = useMemo(() => {
    if (!configuredDraftNoteId) return "";
    const list = draftNotesListQuery.data;
    if (!list) return configuredDraftNoteId;
    const found = list.find(
      (item) =>
        item.id === configuredDraftNoteId &&
        item.state === "active" &&
        !item.conflict,
    );
    return found?.id ?? "";
  }, [configuredDraftNoteId, draftNotesListQuery.data]);
  const draftNoteQueryResult = useQuery({
    ...taskNoteQuery(activeDraftNoteId),
    enabled: draftFeatureEnabled && Boolean(activeDraftNoteId),
    retry: false,
  });
  const liveNoteDrafts = useTaskDraftSummaries(host.client);
  const liveDraftNoteMarkdown = activeDraftNoteId
    ? (liveNoteDrafts.get(activeDraftNoteId)?.note.markdown ??
      draftNoteQueryResult.data?.markdown)
    : undefined;
  const draftOverview = useQuery({
    queryKey: ["overview"],
    queryFn: fetchLocalOverview,
    staleTime: Infinity,
    enabled: kind === "draft",
    subscribed: kind === "draft",
  });
  const showDrafts = kind === "draft" || kind === "actions";
  const noteDrafts = useMemo(
    () =>
      showDrafts && activeDraftNoteId && liveDraftNoteMarkdown
        ? parseNoteInputDraftsFromMarkdown(liveDraftNoteMarkdown)
        : [],
    [showDrafts, activeDraftNoteId, liveDraftNoteMarkdown],
  );
  const parsedNoteDrafts = useMemo(() => {
    if (kind !== "draft" || !noteDrafts.length) return [];
    const overviewData =
      draftOverview.data ?? host.client.getQueryData<Overview>(["overview"]);
    const sessionAgentIds = new Map<string, string>();
    for (const conv of overviewData?.conversations ?? []) {
      sessionAgentIds.set(conv.id, conv.agentId);
    }
    return sortNoteInputDrafts(noteDrafts, {
      sessionId,
      agentId: agentId ?? draftAgentId,
      sessionAgentIds,
    });
  }, [
    agentId,
    draftAgentId,
    draftOverview.data,
    host.client,
    kind,
    noteDrafts,
    sessionId,
  ]);
  const draftTriggerCanSave = useMemo(() => {
    if (!canWriteDrafts) return false;
    if (browser) return Boolean(canSaveDraft);
    if (!trigger) return Boolean(canSaveDraft);
    if (hasExtraDraftContent) return true;
    const serialized = serializePrompt(value);
    if (serialized.references.length > 0) return true;
    const triggerToken = `${trigger.prefix}${trigger.query}`;
    const trimmed = serialized.text.trim();
    if (!trimmed) return false;
    if (trimmed === triggerToken) return false;
    if (trimmed.endsWith(triggerToken)) {
      return trimmed.slice(0, trimmed.length - triggerToken.length).trim().length > 0;
    }
    return true;
  }, [browser, canSaveDraft, canWriteDrafts, hasExtraDraftContent, trigger, value]);
  const draftOptions: Option[] = useMemo(() => {
    if (kind !== "draft") return [];
    const search = query.trim().toLowerCase();
    const tokens = search ? search.split(/\s+/).filter(Boolean) : [];
    const filtered = tokens.length
      ? parsedNoteDrafts.filter((entry) => {
          const hay = entry.searchText.toLowerCase();
          return tokens.every((token) => hay.includes(token));
        })
      : parsedNoteDrafts;
    return filtered.map((entry) => {
      const isCurrentSession = Boolean(sessionId && entry.sessionId === sessionId);
      const sourceLabel = isCurrentSession
        ? ""
        : entry.sessionLabel || entry.agentLabel || "";
      return {
        id: entry.id,
        name: entry.preview,
        description: sourceLabel,
        badge: isCurrentSession ? t("composer.draftCurrentChat") : undefined,
        timestampLabel: entry.timestampLabel,
        draftEntry: entry,
      };
    });
  }, [kind, parsedNoteDrafts, query, sessionId, t]);
  const searchKey = JSON.stringify([
    chatId,
    sessionId,
    workingCopyId,
    scopeKey,
    provider,
    kind,
    !!browser,
    query,
  ]);
  useEffect(() => {
    const timer = setTimeout(() => setFileQuery(query), 150);
    return () => clearTimeout(timer);
  }, [query]);
  const lookup = useQuery({
    queryKey: [
      "composer-suggestions",
      chatId,
      draftAgentId,
      sessionId,
      workingCopyId,
      scopeKey,
      provider,
      lookupKind,
      kind === "mention" ? fileQuery : "",
    ],
    queryFn: ({ client, signal }) => {
      const params = new URLSearchParams({ kind: lookupKind, provider });
      if (sessionId) params.set("sessionId", sessionId);
      if (workingCopyId) params.set("workingCopyId", workingCopyId);
      if (kind === "mention") params.set("query", fileQuery);
      return clientApi<Reference[]>(
        client,
        `${draftAgentId ? `/agents/${draftAgentId}` : `/chats/${chatId}`}/suggestions?${params}`,
        undefined,
        "GET",
        signal,
      );
    },
    enabled: commandList || (kind === "mention" && query === fileQuery),
    subscribed: commandList || kind === "mention",
    staleTime: kind === "mention" ? 10_000 : 60_000,
    retry: false,
  });
  const commands: Option[] = commandList
    ? (
        [
          ...(reply || fixedDestination ? [] : ["chat", "topic"]),
          ...(canStartSide || sideActive ? ["side"] : []),
          ...(canResetContext ? ["new", "clear"] : []),
          ...(useAgentProfiles ? [] : ["model"]),
          ...(canStartComparison || useAgentProfiles ? ["compare"] : []),
          ...(canStartAfter || waitingForRuns ? ["after"] : []),
          ...(canWriteDrafts || canReadDrafts ? ["draft"] : []),
          "secret",
        ] as ComposerCommand[]
      ).map((command) => ({
        id: `command:${command}`,
        name: `/${command}`,
        description:
          command === "compare" && useAgentProfiles
            ? t("comparison.cancel")
            : command === "after" && waitingForRuns
              ? t("after.cancel")
              : command === "side" && sideActive
                ? t("side.cancel")
                : command === "draft"
                  ? t(
                      draftTriggerCanSave
                        ? "composer.command.draftSave"
                        : "composer.command.draftRecall",
                    )
                  : t(`composer.command.${command}`),
        command,
      }))
    : [];
  const suggestionsData = commandList || kind === "mention" ? lookup.data ?? [] : [];
  const plainDraft =
    browser &&
    value.content?.every(
      (block) =>
        block.type === "paragraph" &&
        (block.content ?? []).every(
          (node) => node.type === "text" && !node.marks?.length,
        ),
    );
  const draftAsGoal =
    !!commandText &&
    !/^(?:\/|(?:status|show|pause|resume|clear|edit)$)/i.test(commandText);
  const explicitCommands = suggestionsData.filter(
    (entry) => entry.kind === "command",
  );
  const explicitCommandNames = new Set(
    explicitCommands.map((entry) => entry.name.trim().toLowerCase()),
  );
  const skillNames = suggestionsData
    .filter((entry) => entry.kind === "skill")
    .map((entry) => entry.name)
    .filter((name) => !explicitCommandNames.has(name.trim().toLowerCase()));
  const acpRuntime = runtimeType === "antigravity" || runtimeType === "acp";
  const native =
    commandList &&
    commandText !== undefined &&
    !useAgentProfiles &&
    (browser ? plainDraft : trigger?.start === 1)
      ? runtimeOptions(
          [
            {
              name: "remember",
              argumentHint: t("composer.rememberHint"),
              description: t("composer.rememberDescription"),
            },
            ...(nativeCommands?.session ?? [
              ...(nativeCommands?.catalog ?? []),
              ...explicitCommands,
            ]),
          ],
          {
            skills: skillNames,
            disabledSkills: acpRuntime ? disabledSkills : undefined,
          },
        )
          .filter(
            (option) =>
              !browser || empty || (option.name === "/goal" && draftAsGoal),
          )
          .map((option): Option => {
            if (!browser || option.name !== "/goal") return option;
            if (draftAsGoal)
              return { ...option, description: t("composer.goalFromDraft") };
            if (goal)
              return {
                ...option,
                description: t("composer.goalManage"),
                action: "goal",
              };
            return { ...option, description: t("composer.goalSet") };
          })
      : [];
  const references: Option[] = suggestionsData
    .filter((reference) => reference.kind !== "command")
    .map((reference) => {
      const separator = reference.name.lastIndexOf("/");
      const root = reference.description
        ?.replace(/[\\/]+$/, "")
        .split(/[\\/]/)
        .pop();
      return {
        id: `${reference.kind}:${reference.provider}:${reference.path}:${reference.name}`,
        name:
          reference.kind === "file"
            ? reference.name.slice(separator + 1)
            : `/${reference.name}`,
        description:
          reference.kind === "file"
            ? [root, reference.name.slice(0, Math.max(0, separator))]
                .filter(Boolean)
                .join("/")
            : (reference.description ?? ""),
        reference,
      };
    });
  const filesPending = kind === "mention" && query !== fileQuery;
  const lookups =
    kind === "mention"
      ? [lookup, ...mentions.queries]
      : kind === "draft"
        ? [draftSettingQuery, draftNoteQueryResult]
        : commandList
          ? [lookup]
          : [];
  const loading = filesPending || lookups.some((item) => item.isLoading);
  const failed = lookups.filter((item) => item.isError);
  function sections() {
    switch (kind) {
      case "actions":
        return [
          {
            label: "",
            options: actionOptions(
              t,
              commands,
              native,
              references,
              query,
              actions?.runApprovals?.allowed,
              canWriteDrafts || canReadDrafts
                ? {
                    canSave: Boolean(canSaveDraft),
                    canRecall: Boolean(canReadDrafts),
                    draftCount: noteDrafts.length,
                  }
                : undefined,
            ),
          },
        ];
      case "draft":
        return [
          {
            label: t("composer.draftsGroup"),
            options: draftOptions,
          },
        ];
      case "goal":
        return [
          {
            label: goal?.objective ?? "",
            options:
              goal && empty && native.some((option) => option.name === "/goal")
                ? searchComposerOptions(
                    goalOptions(t, goal.status, runtimeType),
                    query,
                  )
                : [],
          },
        ];
      case "command":
        return [
          {
            label: t("composer.commandsGroup"),
            options: searchComposerOptions(commands, query),
          },
          {
            label: t("composer.nativeCommands"),
            options: searchComposerOptions(native, query).slice(
              0,
              references.length ? 20 : 40,
            ),
          },
          {
            label: t("composer.skillsGroup"),
            options: searchComposerOptions(
              references,
              runtimeType === "pi" ? query.replace(/^\/?skill:/i, "") : query,
            ),
          },
        ];
      case "mention":
        return [
          {
            label: t("composer.file"),
            options: filesPending ? [] : references,
          },
          ...mentions.groups,
        ];
      default:
        return [];
    }
  }
  const matched = sections().filter((section) => section.options.length);
  const nonempty =
    kind === "mention" ? rankMentionGroups(matched, query) : matched;
  const perGroup =
    kind === "mention" && nonempty.length > 1 ? (query ? 6 : 2) : 40;
  const visible: Option[] = [];
  const groups = nonempty.map(({ label, options }) => {
    const start = visible.length;
    visible.push(...options.slice(0, Math.min(perGroup, 40 - start)));
    return { label, start, end: visible.length };
  });
  const selectedIndex = Math.max(
    0,
    highlight?.search === searchKey
      ? visible.findIndex((option) => option.id === highlight.id)
      : 0,
  );
  const selected = visible[selectedIndex];
  const hideEmptyTrigger =
    !browser &&
    !!trigger &&
    !visible.length &&
    (trigger.passive ||
      (trigger.kind === "mention" && trigger.query.includes(" ")));
  const menuOpen = !disabled && !!(browser || (trigger && !hideEmptyTrigger));
  function highlightOption(index: number) {
    const option = visible[index];
    if (
      option &&
      (highlight?.search !== searchKey || highlight.id !== option.id)
    )
      setHighlight({ search: searchKey, id: option.id });
  }
  function rememberDismissed(target: Trigger | null) {
    if (!target) return;
    const { prefix, start } = target;
    if (
      !dismissed.current.some(
        (entry) => entry.prefix === prefix && entry.start === start,
      )
    )
      dismissed.current.push({ prefix, start });
  }
  function dismiss(rememberTrigger = true) {
    if (rememberTrigger) rememberDismissed(trigger);
    setTrigger(null);
    if (browser) actions?.navigate(null);
  }
  const browsePage = browser?.page;
  useLayoutEffect(() => {
    if (browsePage) {
      setHighlight(null);
      searchInput.current?.focus();
      if (trigger) {
        rememberDismissed(trigger);
        setTrigger(null);
      }
    }
  }, [browsePage, trigger]);
  useEffect(() => {
    menu.current
      ?.querySelector('[aria-selected="true"]')
      ?.scrollIntoView({ block: "nearest" });
  }, [selectedIndex, selected?.id]);

  function locate(target: Editor, edited: boolean) {
    if (!suggestions) return;
    const { selection } = target.state;
    const { $from } = selection;
    if (target.isActive("codeBlock") || target.isActive("code")) {
      setTrigger(null);
      return;
    }
    const before = $from.parent.textBetween(
      0,
      $from.parentOffset,
      "",
      "\ufffc",
    );
    const candidate = selection.empty
      ? matchComposerTrigger(before, selection.from)
      : null;
    if (
      candidate &&
      dismissed.current.some(
        (entry) =>
          entry.prefix === candidate.prefix && entry.start === candidate.start,
      )
    ) {
      setTrigger(null);
      return;
    }
    setTrigger((current) => {
      if (!candidate) return null;
      const passive = edited
        ? false
        : current &&
            current.prefix === candidate.prefix &&
            current.start === candidate.start
          ? current.passive
          : true;
      return { ...candidate, passive };
    });
  }

  function handleMenuKey(event: KeyboardEvent) {
    if (event.key === "Escape") {
      event.preventDefault();
      event.stopPropagation();
      dismiss();
      if (browser) editor?.commands.focus();
      return true;
    }
    if (
      (event.key === "ArrowDown" || event.key === "ArrowUp") &&
      !event.metaKey &&
      !event.ctrlKey &&
      !event.altKey
    ) {
      event.preventDefault();
      if (visible.length)
        highlightOption(
          (selectedIndex +
            (event.key === "ArrowDown" ? 1 : -1) +
            visible.length) %
            visible.length,
        );
      return true;
    }
    if (
      !event.shiftKey &&
      !event.metaKey &&
      !event.ctrlKey &&
      !event.altKey &&
      (event.key === "Enter" || (event.key === "Tab" && selected))
    ) {
      event.preventDefault();
      if (selected) choose(selected);
      return true;
    }
    if (event.key === "Tab" && !browser) dismiss();
    return false;
  }

  function consumePasteAsTextShortcut() {
    const active = Date.now() <= pasteAsTextUntil.current;
    pasteAsTextUntil.current = 0;
    return active;
  }

  function insertPlainText(view: EditorView, inCode: boolean, text: string) {
    if (inCode) {
      const { from, to } = view.state.selection;
      view.dispatch(
        closeHistory(view.state.tr)
          .insertText(text, from, to)
          .scrollIntoView()
          .setMeta("preventAutolink", true)
          .setMeta("paste", true)
          .setMeta("uiEvent", "paste"),
      );
      return;
    }
    const content = Fragment.fromJSON(
      view.state.schema,
      textPrompt(text).content,
    );
    view.dispatch(
      closeHistory(view.state.tr)
        .replaceSelection(Slice.maxOpen(content))
        .scrollIntoView()
        .setMeta("preventAutolink", true)
        .setMeta("paste", true)
        .setMeta("uiEvent", "paste"),
    );
  }

  function handleKeyDown(event: KeyboardEvent) {
    if (event.isComposing || event.keyCode === 229 || editor?.view.composing)
      return false;
    if (!disabled && isPasteAsTextShortcut(event, isMac)) {
      if (isDesktop && isMac && !event.altKey) {
        pasteAsTextUntil.current = 0;
        event.preventDefault();
        void Dialogs.readClipboardText()
          .then((text) => {
            if (
              text &&
              editor &&
              !editor.isDestroyed &&
              editor.isEditable &&
              editor.isFocused
            ) {
              insertPlainText(
                editor.view,
                editor.isActive("codeBlock") || editor.isActive("code"),
                text,
              );
            }
          })
          .catch(() => {});
        return true;
      }
      pasteAsTextUntil.current = Date.now() + PASTE_AS_TEXT_WINDOW_MS;
      return false;
    }
    if (menuOpen && handleMenuKey(event)) return true;
    if (event.key === "Escape" && onEscape) {
      event.preventDefault();
      event.stopPropagation();
      onEscape();
      return true;
    }
    if (
      event.key === "Enter" &&
      shortcuts.modified &&
      (event.metaKey || event.ctrlKey)
    ) {
      event.preventDefault();
      onSubmit(event.shiftKey);
      return true;
    }
    if (
      event.key === "Enter" &&
      (event.shiftKey || shortcuts.modified) &&
      editor
    ) {
      event.preventDefault();
      const { $from, empty } = editor.state.selection;
      const fence = /^(`{3,}|~{3,})([\w+-]*)$/.exec($from.parent.textContent);
      if (
        empty &&
        $from.parent.type.name === "paragraph" &&
        $from.parentOffset === $from.parent.content.size &&
        fence &&
        editor.can().setCodeBlock()
      ) {
        editor
          .chain()
          .setCodeBlock({ language: fence[2] })
          .deleteRange({ from: $from.start(), to: $from.end() })
          .run();
        return true;
      }
      // Preserve paragraph, list, and fenced-code editing for either shortcut.
      editor.commands.first(({ commands }) => [
        () => commands.splitListItem("listItem"),
        () =>
          editor.isActive("codeBlock") &&
          editor.state.selection.$from.parentOffset ===
            editor.state.selection.$from.parent.content.size &&
          editor.state.selection.$from.parent.textContent.endsWith("\n\n") &&
          commands.exitCode(),
        () => commands.newlineInCode(),
        () => commands.createParagraphNear(),
        () => commands.liftEmptyBlock(),
        () => commands.splitBlock(),
      ]);
      return true;
    }
    if (event.key === "Enter" && !event.shiftKey) {
      event.preventDefault();
      onSubmit(event.metaKey || event.ctrlKey);
      return true;
    }
    return false;
  }

  const initialContentRef = useRef(value);
  const initialDisabledRef = useRef(disabled);
  const initialAutoFocusRef = useRef(autoFocus);
  const handlersRef = useRef({
    handleKeyDown,
    onFiles,
    onPasteLargeText,
    onPasteSecrets,
    onChange,
    locate,
    compositionEvents,
  });
  handlersRef.current = {
    handleKeyDown,
    onFiles,
    onPasteLargeText,
    onPasteSecrets,
    onChange,
    locate,
    compositionEvents,
  };
  const editorRef = useRef<Editor | null>(null);
  const pendingEmitTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const dirtyDocRef = useRef(false);
  const lastWasEmptyRef = useRef(empty);
  lastWasEmptyRef.current = empty;

  const emitNow = (ed: Editor | null) => {
    if (pendingEmitTimerRef.current !== null) {
      clearTimeout(pendingEmitTimerRef.current);
      pendingEmitTimerRef.current = null;
    }
    if (!ed || !dirtyDocRef.current) return;
    dirtyDocRef.current = false;
    const next = ed.getJSON();
    lastEmittedValue.current = next;
    handlersRef.current.onChange(next);
  };

  // Memoize editorProps so TipTap's useEditor never sees changed options and
  // avoids calling view.setProps() + view.updateState() on every keystroke.
  const stableEditorProps = useMemo(
    () => ({
      attributes: {
        role: "textbox",
        "aria-multiline": "true",
        class: "prompt-editor",
        "data-slot": "input-group-control",
      },
      handleKeyDown: (_view: EditorView, event: KeyboardEvent) => {
        if (event.key === "Enter" && !event.shiftKey) {
          emitNow(editorRef.current);
        }
        return handlersRef.current.handleKeyDown(event);
      },
      handleClick: (view: EditorView, _pos: number, event: MouseEvent) => {
        if (event.button !== 0 || event.altKey || !view.editable) return false;
        const element =
          event.target instanceof Element
            ? event.target
            : event.target instanceof globalThis.Node
              ? event.target.parentElement
              : null;
        if (!element || element.closest("button, [data-reference]"))
          return false;
        const link = element.closest("a");
        if (!link || !view.dom.contains(link)) return false;
        if (!link.getAttribute("href")?.trim()) return false;
        window.open(link.href, link.target || "_blank", "noopener,noreferrer");
        return true;
      },
      handleDOMEvents: {
        compositionstart: (view: EditorView, event: Event) =>
          handlersRef.current.compositionEvents.compositionstart?.(
            view,
            event as CompositionEvent,
          ) ?? false,
        compositionend: (view: EditorView, event: Event) =>
          handlersRef.current.compositionEvents.compositionend?.(
            view,
            event as CompositionEvent,
          ) ?? false,
        keydown: (view: EditorView, event: Event) =>
          handlersRef.current.compositionEvents.keydown?.(
            view,
            event as KeyboardEvent,
          ) ?? false,
      },
      clipboardTextSerializer: (slice: Slice) =>
        serializePrompt({ type: "doc", content: slice.content.toJSON() }).text,
      handleDrop: (
        _view: EditorView,
        event: DragEvent,
        _slice: Slice,
        moved: boolean,
      ) => {
        const currentOnFiles = handlersRef.current.onFiles;
        if (moved || !currentOnFiles || !hasDraggedFiles(event.dataTransfer))
          return false;
        event.preventDefault();
        return true;
      },
      handlePaste: (view: EditorView, event: ClipboardEvent) => {
        const bypassAutoAttachment = consumePasteAsTextShortcut();
        const data = event.clipboardData;
        if (!data) return false;
        const text = data.getData("text/plain");
        const currentOnFiles = handlersRef.current.onFiles;
        const currentOnPasteLargeText = handlersRef.current.onPasteLargeText;
        if (data.files.length && !(bypassAutoAttachment && text)) {
          event.preventDefault();
          currentOnFiles?.(Array.from(data.files));
          return true;
        }
        const html = data.getData("text/html");
        if (
          !bypassAutoAttachment &&
          text &&
          currentOnPasteLargeText &&
          !hasLeverReferenceHtml(html)
        ) {
          const pastedBytes = utf8ByteLength(text);
          let wouldExceedInputLimit = pastedBytes > MAX_MESSAGE_TEXT_BYTES;
          if (
            !wouldExceedInputLimit &&
            !(
              view.state.doc.content.size <= 2 &&
              view.state.doc.textContent.length === 0
            )
          ) {
            const currentBytes = utf8ByteLength(
              serializePrompt(view.state.doc.toJSON()).text,
            );
            const selectedBytes = view.state.selection.empty
              ? 0
              : utf8ByteLength(
                  serializePrompt({
                    type: "doc",
                    content: view.state.selection.content().content.toJSON(),
                  }).text,
                );
            wouldExceedInputLimit = wouldTextPasteExceedLimit({
              currentBytes,
              selectedBytes,
              pastedBytes,
            });
          }
          if (
            pastedTextDisposition({
              text,
              canAttach: true,
              bypassAutoAttachment,
              wouldExceedInputLimit,
            }) === "attachment" &&
            currentOnPasteLargeText(text, { wouldExceedInputLimit })
          ) {
            event.preventDefault();
            return true;
          }
        }
        const ed = editorRef.current;
        const inCode =
          ed?.isActive("codeBlock") || ed?.isActive("code") || false;
        if (bypassAutoAttachment && text) {
          event.preventDefault();
          insertPlainText(view, inCode, text);
          return true;
        }
        const currentOnPasteSecrets = handlersRef.current.onPasteSecrets;
        if (
          !bypassAutoAttachment &&
          !inCode &&
          text &&
          currentOnPasteSecrets &&
          !hasLeverReferenceHtml(html)
        ) {
          const detected = detectPastedSecrets(text);
          if (detected.secrets.length > 0) {
            event.preventDefault();
            currentOnPasteSecrets(detected.secrets);
            if (detected.remainingText) {
              insertPlainText(view, false, detected.remainingText);
            }
            return true;
          }
        }
        // Native HTML paste preserves copied reference identity and formatting.
        // Code stays literal, including Markdown and shell $variables.
        if (html || inCode) return false;
        if (!text) return false;
        event.preventDefault();
        const content = Fragment.fromJSON(
          view.state.schema,
          markdownPrompt(text).content,
        );
        view.dispatch(
          closeHistory(view.state.tr)
            .replaceSelection(Slice.maxOpen(content))
            .scrollIntoView()
            .setMeta("preventAutolink", true)
            .setMeta("paste", true)
            .setMeta("uiEvent", "paste"),
        );
        return true;
      },
    }),
    [],
  );

  const editor: Editor | null = useEditor(
    {
      extensions,
      content: initialContentRef.current,
      editable: !initialDisabledRef.current,
      autofocus: initialAutoFocusRef.current ? "end" : false,
      editorProps: stableEditorProps,
      onBlur: ({ editor: ed }) => {
        pasteAsTextUntil.current = 0;
        emitNow(ed);
      },
      onTransaction: ({ editor: ed, transaction }) => {
        if (!transaction.docChanged || !dismissed.current.length) return;
        const { doc } = ed.state;
        dismissed.current = dismissed.current.flatMap((entry) => {
          const mapped = transaction.mapping.mapResult(entry.start, 1);
          if (mapped.deleted) return [];
          return doc.textBetween(
            mapped.pos,
            Math.min(mapped.pos + 1, doc.content.size),
            "",
            "\ufffc",
          ) === entry.prefix
            ? [{ ...entry, start: mapped.pos }]
            : [];
        });
      },
      onUpdate: ({ editor: ed, transaction }) => {
        dirtyDocRef.current = true;
        handlersRef.current.locate(ed, true);
        const doc = ed.state.doc;
        const docText = doc.textContent;
        let hasInlineAtom = false;
        if (docText.length === 0) {
          doc.descendants((node) => {
            if (node.isAtom && !node.isText) {
              hasInlineAtom = true;
              return false;
            }
            return true;
          });
        }
        const isEmpty = !hasInlineAtom && docText.trim().length === 0;
        const immediate =
          isEmpty !== lastWasEmptyRef.current ||
          docText.startsWith("/") ||
          Boolean(transaction.getMeta("paste")) ||
          docText.length >= MAX_MESSAGE_TEXT_BYTES - 1024;
        if (immediate) {
          lastWasEmptyRef.current = isEmpty;
          emitNow(ed);
          return;
        }
        if (pendingEmitTimerRef.current !== null) {
          clearTimeout(pendingEmitTimerRef.current);
        }
        pendingEmitTimerRef.current = setTimeout(() => {
          pendingEmitTimerRef.current = null;
          emitNow(editorRef.current);
        }, 180);
      },
      onSelectionUpdate: ({ editor: ed, transaction }) => {
        if (!transaction.docChanged) handlersRef.current.locate(ed, false);
      },
    },
    [],
  );
  editorRef.current = editor;

  // Sync dynamic ARIA attributes directly onto ProseMirror's root DOM element
  // instead of passing fresh editorProps to useEditor() on every render.
  const ariaControls = menuOpen && !browser ? listId : "";
  const ariaActiveDescendant =
    menuOpen && !browser && selected ? `${listId}-${selectedIndex}` : "";
  useEffect(() => {
    // A fast panel switch can unmount the view before this passive effect.
    // Tiptap's detached view proxy throws on DOM access.
    if (!editor || editor.isDestroyed) return;
    const dom = editor.view.dom;
    dom.setAttribute("aria-label", label);
    dom.setAttribute("aria-autocomplete", suggestions ? "list" : "none");
    dom.setAttribute("aria-haspopup", suggestions ? "listbox" : "false");
    dom.setAttribute("aria-controls", ariaControls);
    dom.setAttribute("aria-activedescendant", ariaActiveDescendant);
    dom.setAttribute("aria-disabled", String(!!disabled));
  }, [
    editor,
    label,
    suggestions,
    ariaControls,
    ariaActiveDescendant,
    disabled,
  ]);

  useEffect(() => {
    if (isVisible === false) {
      emitNow(editorRef.current);
    }
  }, [isVisible]);

  useEffect(
    () => () => {
      emitNow(editorRef.current);
    },
    [],
  );

  useImperativeHandle(
    textbox,
    () => ({
      focus: (position) => {
        editor?.commands.focus(position);
      },
      rememberSelection: () => {
        emitNow(editor);
        if (!editor || !lastEmittedValue.current) return;
        const { from, to } = editor.state.selection;
        movedSelections.set(lastEmittedValue.current, { from, to });
      },
      getContent: () => {
        if (!editor) return null;
        if (dirtyDocRef.current) {
          emitNow(editor);
        }
        return lastEmittedValue.current ?? editor.getJSON();
      },
      flush: () => {
        emitNow(editor);
      },
    }),
    [editor],
  );
  useEffect(() => {
    if (editor && editor.isEditable !== !disabled) {
      editor.setEditable(!disabled, false);
    }
  }, [editor, disabled]);
  const lastEmittedValue = useRef<JSONContent | undefined>(value);
  useLayoutEffect(() => {
    if (!editor) return;
    if (value !== lastEmittedValue.current) {
      if (pendingEmitTimerRef.current !== null) {
        clearTimeout(pendingEmitTimerRef.current);
        pendingEmitTimerRef.current = null;
      }
      dirtyDocRef.current = false;
      if (JSON.stringify(editor.getJSON()) !== JSON.stringify(value)) {
        editor.commands.setContent(value, { emitUpdate: false });
        dismissed.current = [];
        setTrigger(null);
      }
      lastEmittedValue.current = value;
    }
    const selection = movedSelections.get(value);
    if (selection && isVisible !== false) {
      movedSelections.delete(value);
      editor.commands.setTextSelection(selection);
    }
  }, [editor, value, isVisible]);

  function applyDraftContent(
    blocks: JSONContent[],
    sourceNoteDraft?: SourceNoteDraftRef,
    assets?: readonly NoteDraftAsset[],
  ) {
    if (!editor || editor.isDestroyed) return;
    const doc = editor.state.doc;
    const isEmpty =
      doc.childCount === 1 &&
      doc.firstChild?.type.name === "paragraph" &&
      doc.firstChild.content.size === 0;
    const endsWithEmptyParagraph =
      !isEmpty &&
      doc.lastChild?.type.name === "paragraph" &&
      doc.lastChild.content.size === 0;
    const chain = editor.chain().command(({ tr }) => {
      closeHistory(tr);
      return true;
    });
    if (isEmpty) {
      chain.insertContentAt({ from: 0, to: doc.content.size }, blocks);
    } else if (endsWithEmptyParagraph && doc.lastChild) {
      chain.insertContentAt(
        {
          from: doc.content.size - doc.lastChild.nodeSize,
          to: doc.content.size,
        },
        blocks,
      );
    } else {
      chain.insertContentAt(doc.content.size, blocks);
    }
    chain.focus("end").run();
    editor.view.dispatch(closeHistory(editor.state.tr));
    emitNow(editor);
    if (sourceNoteDraft) {
      onTrackSourceNoteDraft?.(sourceNoteDraft);
    }
    if (assets?.length) {
      onRestoreDraftAssets?.(assets);
    }
  }

  useEffect(() => {
    if (isVisible === false) return;
    const key = reply ? sessionId! : chatId;
    const insertion = composer?.getInsertion
      ? composer.getInsertion(host.id, key)
      : composer?.insertions.get(key);
    if (
      !composer ||
      !editor ||
      disabled ||
      !insertion ||
      (insertion.kind !== "reply" &&
        insertion.kind !== "draft" &&
        insertion.kind !== "reference" &&
        !(insertion.kind === "quickAction" && insertion.mode === "fill")) ||
      inserted.current === insertion.id
    )
      return;
    inserted.current = insertion.id;
    const doc = editor.state.doc;
    if (insertion.kind === "draft") {
      applyDraftContent(
        insertion.content,
        insertion.sourceNoteDraft,
        insertion.assets,
      );
      composer.inserted(key, insertion.id, host.id);
      return;
    }
    if (insertion.kind === "quickAction" && insertion.mode === "fill") {
      const nodes = textPrompt(insertion.text).content ?? [];
      const isEmpty =
        doc.childCount === 1 &&
        doc.firstChild?.type.name === "paragraph" &&
        doc.firstChild.content.size === 0;
      const chain = editor.chain();
      if (isEmpty) {
        chain.insertContentAt({ from: 0, to: doc.content.size }, nodes);
      } else {
        chain.insertContentAt(doc.content.size, nodes);
      }
      chain.focus("end").run();
      onCommand("chat");
      composer.inserted(key, insertion.id, host.id);
      return;
    }
    if (insertion.kind === "reply") {
      const isEmpty =
        doc.childCount === 1 &&
        doc.firstChild?.type.name === "paragraph" &&
        doc.firstChild.content.size === 0;
      const endsWithEmptyParagraph =
        !isEmpty &&
        doc.lastChild?.type.name === "paragraph" &&
        doc.lastChild.content.size === 0;
      const chain = editor.chain();
      if (isEmpty) {
        chain.insertContentAt({ from: 0, to: doc.content.size }, insertion.content);
      } else if (endsWithEmptyParagraph && doc.lastChild) {
        chain.insertContentAt(
          {
            from: doc.content.size - doc.lastChild.nodeSize,
            to: doc.content.size,
          },
          insertion.content,
        );
      } else {
        chain.insertContentAt(doc.content.size, insertion.content);
      }
      chain.focus("end").run();
      onCommand("chat");
      composer.inserted(key, insertion.id, host.id);
      return;
    }
    if (insertion.kind !== "reference") return;
    const inline: JSONContent[] = [
      ...(doc.lastChild?.content.size ? [{ type: "text", text: " " }] : []),
      { type: "reference", attrs: { reference: insertion.reference } },
      {
        type: "text",
        text: insertion.prefillText ? ` ${insertion.prefillText}` : " ",
      },
    ];
    const paragraph = doc.lastChild?.type.name === "paragraph";
    editor
      .chain()
      .focus("end")
      .insertContentAt(
        doc.content.size - (paragraph ? 1 : 0),
        paragraph ? inline : { type: "paragraph", content: inline },
      )
      .run();
    composer.inserted(key, insertion.id, host.id);
  }, [editor, disabled, isVisible, composer, host.id, chatId, sessionId, reply, onCommand]);

  function handleDeleteDraft(entry: ParsedNoteInputDraft) {
    if (!activeDraftNoteId || !canWriteDrafts) return;
    void removeInputDraftFromNote(activeDraftNoteId, entry.rawBlocks, host.client)
      .then((removed) => {
        if (!removed) return;
        toast.success(t("composer.draftDeleted"), {
          action: {
            label: t("tasks.undo"),
            onClick: () => {
              void restoreInputDraftToNote(
                activeDraftNoteId,
                entry.rawBlocks,
                entry.sessionId,
                host.client,
              ).catch((err) =>
                toast.error(err instanceof Error ? err.message : String(err)),
              );
            },
          },
        });
      })
      .catch((error) => {
        toast.error(error instanceof Error ? error.message : String(error));
      });
  }

  function choose(option: Option) {
    if (!editor || disabled) return;
    if (option.draftEntry) {
      const entry = option.draftEntry;
      dismiss(false);
      const allowedAgentIds = new Set(collaboratorIds ?? []);
      const blocks = noteBlocksToComposerContent(entry.bodyBlocks, {
        allowedAgentIds,
      });
      applyDraftContent(
        blocks,
        activeDraftNoteId
          ? { noteId: activeDraftNoteId, blocks: entry.rawBlocks }
          : undefined,
        entry.assets.filter((asset) => asset.image),
      );
      return;
    }
    if (option.action) {
      if (
        option.action === "attach" ||
        option.action === "runApprovals" ||
        option.action === "saveDraft"
      ) {
        dismiss();
        editor.commands.focus();
        if (option.action === "attach") actions?.attach();
        else if (option.action === "saveDraft") {
          emitNow(editor);
          actions?.saveDraft?.();
        } else actions?.runApprovals?.toggle();
      } else {
        setHighlight(null);
        actions?.navigate({ page: option.action, query: "" });
      }
      return;
    }
    if (browser && option.command) {
      if (option.command === "draft") {
        if (draftTriggerCanSave) {
          dismiss(false);
          emitNow(editor);
          onSaveDraft?.(editor.getJSON());
          editor.commands.focus();
        } else {
          setHighlight(null);
          actions?.navigate({ page: "draft", query: "" });
        }
        return;
      }
      dismiss(false);
      // Opening the model, secret dialog, or Agent picker hands keyboard focus to that picker.
      if (
        option.command !== "model" &&
        option.command !== "secret" &&
        (option.command !== "compare" || useAgentProfiles)
      )
        editor.commands.focus();
      onCommand(option.command);
      return;
    }
    const { selection, doc } = editor.state;
    // Browsing never replaces the editor selection. Native commands start the
    // message; references go immediately after the saved selection.
    const position = option.native ? 1 : selection.to;
    let range = { from: position, to: position };
    if (!browser) {
      if (
        !trigger ||
        !selection.empty ||
        selection.from !== trigger.end ||
        doc.textBetween(trigger.start, trigger.end, "", "\ufffc") !==
          `${trigger.prefix}${trigger.query}`
      )
        return;
      const next = doc.textBetween(
        trigger.end,
        Math.min(trigger.end + 1, doc.content.size),
        "",
        "\ufffc",
      );
      range = {
        from: trigger.start,
        to:
          trigger.end +
          (next === " " && (option.reference || option.native) ? 1 : 0),
      };
    }
    if (option.terminalTarget) {
      const target = option.terminalTarget;
      const deleteChain = editor
        .chain()
        .focus()
        .command(({ tr }) => {
          closeHistory(tr);
          return true;
        });
      if (!browser) deleteChain.deleteRange(range);
      deleteChain.run();
      editor.view.dispatch(closeHistory(editor.state.tr));
      dismiss(false);
      void fetchTerminalSnapshot(
        target.agentId,
        target.terminalId,
        target.sessionId,
        80,
        host.client,
      )
        .then((snap) => {
          if (!snap.text.trim()) {
            toast.info(
              t(
                snap.altScreen
                  ? "terminal.altScreenHint"
                  : "terminal.noOutput",
              ),
            );
            return;
          }
          const ctx = buildTerminalChatContext({
            terminalId: snap.terminalId || target.terminalId,
            cwd: snap.cwd || target.cwd,
            command: snap.command,
            exitCode: snap.exitCode,
            text: snap.text,
            lines: snap.lines,
            truncated: snap.truncated,
            sensitiveHint: snap.sensitiveHint,
            fallbackLabel: t("workspace.terminal"),
            formatLines: (count) => t("terminal.linesCount", { count }),
          });
          if (!ctx || editor.isDestroyed) return;
          if (ctx.kind === "file") {
            onFiles?.([ctx.file]);
            return;
          }
          const insertPos = editor.state.selection.to;
          const content = [
            { type: "reference", attrs: { reference: ctx.reference } },
            { type: "text", text: " " },
          ];
          const insertChain = editor
            .chain()
            .focus()
            .command(({ tr }) => {
              closeHistory(tr);
              return true;
            });
          if (editor.state.selection.$to.parent.type.spec.code) {
            insertChain.insertContentAt(editor.state.selection.$to.after(), {
              type: "paragraph",
              content,
            });
          } else {
            insertChain.insertContentAt(insertPos, content);
          }
          insertChain.run();
          editor.view.dispatch(closeHistory(editor.state.tr));
        })
        .catch((error) => {
          toast.error(error instanceof Error ? error.message : String(error));
        });
      return;
    }
    const chain = editor
      .chain()
      .focus()
      .command(({ tr }) => {
        closeHistory(tr);
        return true;
      });
    if (option.native) {
      chain.insertContentAt(range, { type: "text", text: option.name + " " });
      if (browser && !empty) chain.focus("end");
    } else if (option.reference) {
      const { description: _description, ...reference } = option.reference;
      const content = [
        { type: "reference", attrs: { reference } },
        { type: "text", text: " " },
      ];
      if (browser && selection.$to.parent.type.spec.code) {
        chain.insertContentAt(selection.$to.after(), {
          type: "paragraph",
          content,
        });
      } else {
        chain.insertContentAt(range, content);
      }
    } else if (!browser) chain.deleteRange(range);
    chain.run();
    editor.view.dispatch(closeHistory(editor.state.tr));
    emitNow(editor);
    dismiss(false);
    if (option.command === "draft") {
      if (draftTriggerCanSave) {
        onSaveDraft?.(editor.getJSON());
      } else {
        setHighlight(null);
        actions?.navigate({ page: "draft", query: "" });
      }
      return;
    }
    if (option.command) onCommand(option.command);
  }

  const searchLabel = t(
    kind === "mention"
      ? "composer.mentions"
      : kind === "goal"
        ? "composer.goalManage"
        : kind === "draft"
          ? "composer.searchDrafts"
          : "composer.searchActions",
  );
  return (
    <Popover
      open={menuOpen}
      onOpenChange={(open) => {
        if (!open) dismiss();
      }}
    >
      <PopoverAnchor asChild>
        <div className="prompt-root">
          {empty && (
            <span className="prompt-placeholder" aria-hidden="true">
              {placeholder}
            </span>
          )}
          <ReferenceScopeContext.Provider value={referenceScope}>
            <EditorContent className="prompt-clip" editor={editor} />
          </ReferenceScopeContext.Provider>
        </div>
      </PopoverAnchor>
      {menuOpen && (
        <PopoverContent
          id={browser && actions ? `${actions.id}-panel` : undefined}
          aria-label={browser ? t("composer.actions") : undefined}
          side="top"
          align="start"
          className="composer-suggestions"
        onOpenAutoFocus={(event) => {
          event.preventDefault();
          if (browser) searchInput.current?.focus();
        }}
        onCloseAutoFocus={(event) => event.preventDefault()}
        onEscapeKeyDown={(event) => {
          if (event.isComposing || event.keyCode === 229)
            event.preventDefault();
          else if (browser) handleMenuKey(event);
        }}
        onInteractOutside={(event) => {
          if (
            event.target instanceof globalThis.Node &&
            ((!browser &&
              editor &&
              !editor.isDestroyed &&
              editor.view.dom.contains(event.target)) ||
              (actions &&
                document.getElementById(actions.id)?.contains(event.target)))
          )
            event.preventDefault();
        }}
      >
        {browser && (
          <div className="composer-action-search">
            {browser.page !== "actions" && (
              <Button
                type="button"
                variant="ghost"
                size="icon-sm"
                aria-label={t("composer.backToActions")}
                onClick={() =>
                  actions?.navigate({ page: "actions", query: "" })
                }
              >
                <ArrowLeft />
              </Button>
            )}
            <Input
              ref={searchInput}
              role="combobox"
              autoComplete="off"
              aria-autocomplete="list"
              aria-expanded={true}
              aria-controls={listId}
              aria-activedescendant={
                selected ? `${listId}-${selectedIndex}` : undefined
              }
              aria-label={searchLabel}
              placeholder={searchLabel}
              value={query}
              onChange={(event) =>
                actions?.navigate({
                  page: browser.page,
                  query: event.target.value,
                })
              }
              onKeyDown={(event) => {
                if (
                  !event.nativeEvent.isComposing &&
                  event.nativeEvent.keyCode !== 229
                )
                  handleMenuKey(event.nativeEvent);
              }}
            />
          </div>
        )}
        <div
          id={listId}
          role="listbox"
          aria-label={t(
            kind === "mention"
              ? "composer.mentions"
              : kind === "command"
                ? "composer.command"
                : kind === "draft"
                  ? "composer.draftsGroup"
                  : "composer.actions",
          )}
          aria-busy={loading}
          ref={menu}
        >
          {groups.map((group, groupIndex) => {
            const items = visible.slice(group.start, group.end);
            if (!items.length) return null;
            const headingId = `${listId}-group-${groupIndex}`;
            return (
              <div
                key={group.label}
                role="group"
                aria-labelledby={group.label ? headingId : undefined}
                className="suggestion-group"
              >
                {group.label && (
                  <div id={headingId} className="suggestion-group-heading">
                    {group.label}
                  </div>
                )}
                {items.map((option, offset) => {
                  const index = group.start + offset;
                  return (
                    <ComposerSuggestion
                      key={option.id}
                      option={option}
                      home={kind === "actions"}
                      id={`${listId}-${index}`}
                      selected={index === selectedIndex}
                      onHighlight={() => highlightOption(index)}
                      onChoose={() => choose(option)}
                      onDelete={
                        option.draftEntry && canWriteDrafts
                          ? () => handleDeleteDraft(option.draftEntry!)
                          : undefined
                      }
                      deleteLabel={t("composer.deleteDraft")}
                    />
                  );
                })}
              </div>
            );
          })}
          {loading && !visible.length && !failed.length ? (
            <div className="suggestion-state" role="status">
              {t("common.loading")}
            </div>
          ) : failed.length ? (
            <div className="suggestion-state" role="alert">
              {t("composer.loadFailed")}{" "}
              <Button
                variant="ghost"
                size="sm"
                onMouseDown={(event) => event.preventDefault()}
                onClick={() => failed.forEach((item) => void item.refetch())}
              >
                {t("common.retry")}
              </Button>
            </div>
          ) : !visible.length ? (
            <Empty className="suggestion-state" role="status">
              {t(
                kind === "mention"
                  ? "composer.noMentions"
                  : kind === "draft"
                    ? query.trim()
                      ? "composer.noMatchingDrafts"
                      : "composer.noSavedDrafts"
                    : "composer.empty",
              )}
            </Empty>
          ) : null}
        </div>
        <div className="suggestion-footer" aria-hidden="true">
          <span>
            <kbd>↑</kbd>
            <kbd>↓</kbd> {t("composer.navigate")}
          </span>
          <span>
            <kbd>↵</kbd>
            <kbd>Tab</kbd> {t("composer.select")}
          </span>
          <span>
            <kbd>Esc</kbd> {t("composer.dismiss")}
          </span>
        </div>
        </PopoverContent>
      )}
    </Popover>
  );
});
