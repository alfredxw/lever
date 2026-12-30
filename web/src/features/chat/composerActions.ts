import type { TFunction } from "i18next";
import type { NativeCommand, Reference } from "@/api/types.gen";
import type { ParsedNoteInputDraft } from "@/features/tasks/noteInputDrafts";
import { searchComposerOptions } from "./composerSearch.ts";

export type ComposerCommand =
  | "chat"
  | "topic"
  | "side"
  | "new"
  | "clear"
  | "model"
  | "compare"
  | "after"
  | "draft"
  | "secret";
export type ComposerPage = "actions" | "command" | "mention" | "goal" | "draft";
export type ComposerBrowser = { page: ComposerPage; query: string };
export type ComposerTerminalTarget = {
  agentId: string;
  terminalId: string;
  sessionId?: string;
  cwd?: string;
};
export type ComposerOption = {
  id: string;
  name: string;
  description: string;
  timestamp?: string;
  timestampLabel?: string;
  badge?: string;
  reference?: Reference;
  terminalTarget?: ComposerTerminalTarget;
  draftEntry?: ParsedNoteInputDraft;
  command?: ComposerCommand;
  native?: boolean;
  action?:
    | "attach"
    | "runApprovals"
    | "command"
    | "mention"
    | "goal"
    | "saveDraft"
    | "draft";
};

export type SideCommandMatch = {
  matched: boolean;
  hasDelimiter: boolean;
  text: string;
  references: Reference[];
};

const sideCommandPattern = /^[ \t]*\/side(?:([ \t\r\n]+)|$)/i;

const nonSettledRunStatuses = new Set([
  "queued",
  "steering",
  "steered",
  "cancelled",
  "starting",
  "running",
  "waiting_user",
  "cancelling",
]);

export function isSettledHistoryStatus(status: string): boolean {
  return !nonSettledRunStatuses.has(status);
}

export function extractSideCommand(prompt: {
  text: string;
  references: Reference[];
}): SideCommandMatch {
  const match = sideCommandPattern.exec(prompt.text);
  if (!match) {
    return {
      matched: false,
      hasDelimiter: false,
      text: prompt.text,
      references: prompt.references,
    };
  }
  const prefixLength = match[0].length;
  const overlapsReference = prompt.references.some(
    (ref) => ref.start !== undefined && ref.start < prefixLength,
  );
  if (overlapsReference) {
    return {
      matched: false,
      hasDelimiter: false,
      text: prompt.text,
      references: prompt.references,
    };
  }
  return {
    matched: true,
    hasDelimiter: Boolean(match[1]),
    text: prompt.text.slice(prefixLength),
    references: prompt.references.map((ref) =>
      ref.start !== undefined && ref.end !== undefined
        ? {
            ...ref,
            start: ref.start - prefixLength,
            end: ref.end - prefixLength,
          }
        : ref,
    ),
  };
}

const reserved = new Set([
  "chat",
  "topic",
  "side",
  "model",
  "compare",
  "after",
  "draft",
  "secret",
  "clear",
  "effort",
  "fast",
  "permissions",
]);
const commonNative = new Set(["remember", "goal", "loop", "compact", "context"]);

export function runtimeOptions(
  commands: NativeCommand[],
  options?: {
    skills?: Iterable<string>;
    disabledSkills?: Iterable<string>;
  },
): ComposerOption[] {
  const seen = new Set(reserved);
  const skillNames = new Set<string>();
  for (const name of options?.skills ?? []) {
    const normalized = name.trim().toLowerCase();
    if (normalized) skillNames.add(normalized);
  }
  const disabledNames = new Set<string>();
  for (const name of options?.disabledSkills ?? []) {
    const normalized = name.trim().toLowerCase();
    if (normalized) disabledNames.add(normalized);
  }
  return commands
    .filter(({ name }) => {
      const trimmed = name.trim();
      const lower = trimmed.toLowerCase();
      if (!trimmed || seen.has(lower)) return false;
      if (!commonNative.has(lower)) {
        if (skillNames.has(lower)) return false;
        const short = lower.slice(lower.lastIndexOf(":") + 1);
        if (disabledNames.has(lower) || disabledNames.has(short)) return false;
      }
      seen.add(lower);
      return true;
    })
    .sort(
      (a, b) =>
        Number(commonNative.has(b.name.trim().toLowerCase())) -
        Number(commonNative.has(a.name.trim().toLowerCase())),
    )
    .map(({ name, argumentHint, description }) => {
      const trimmed = name.trim();
      return {
        id: `native:${trimmed}`,
        name: `/${trimmed}`,
        description: [argumentHint, description].filter(Boolean).join(" · "),
        native: true,
      };
    });
}

export type ComposerDraftActionState = {
  canSave: boolean;
  canRecall: boolean;
  draftCount: number;
};

export function actionOptions(
  t: TFunction,
  commands: ComposerOption[],
  native: ComposerOption[],
  skills: ComposerOption[],
  query: string,
  runApprovals?: boolean,
  draftState?: ComposerDraftActionState,
): ComposerOption[] {
  const candidates = [...commands, ...native];
  const featured = [
    "/compare",
    "/after",
    "/chat",
    "/topic",
    "/side",
    "/goal",
    "/model",
    "/secret",
  ].flatMap((name) => candidates.find((option) => option.name === name) ?? []);
  const remaining = native.filter((option) => option.name !== "/goal");
  const options: ComposerOption[] = [
    {
      id: "attach",
      name: t("attachments.add"),
      description: "",
      action: "attach",
    },
  ];
  if (runApprovals !== undefined) {
    options.push({
      id: "runApprovals",
      name: t(
        runApprovals ? "permissions.resumeAsking" : "permissions.allowRun",
      ),
      description: runApprovals ? "" : t("permissions.allowRunHint"),
      action: "runApprovals",
    });
  }
  const showDraftRecallAtTop =
    !draftState?.canSave &&
    Boolean(draftState?.canRecall && draftState.draftCount > 0);
  if (draftState?.canSave) {
    options.push({
      id: "saveDraft",
      name: t("composer.saveDraft"),
      description: "/draft",
      action: "saveDraft",
    });
  } else if (showDraftRecallAtTop) {
    options.push({
      id: "drafts",
      name: t("composer.recallDraft"),
      description: String(draftState!.draftCount),
      action: "draft",
    });
  }
  options.push(
    ...featured,
    ...(query ? remaining : remaining.slice(0, 3)),
    ...(query ? skills : []),
    {
      id: "commands",
      name: t("composer.browseCommands"),
      description: "/",
      action: "command",
    },
    {
      id: "references",
      name: t("composer.browseReferences"),
      description: "@",
      action: "mention",
    },
  );
  if (draftState?.canRecall && !showDraftRecallAtTop) {
    options.push({
      id: "drafts",
      name: t("composer.recallDraft"),
      description:
        draftState.draftCount > 0 ? String(draftState.draftCount) : "",
      action: "draft",
    });
  }
  return searchComposerOptions(options, query);
}

export function goalOptions(
  t: TFunction,
  status: string,
  runtimeType?: string,
): ComposerOption[] {
  const controls = [
    { name: "/goal status", description: t("composer.goalShow") },
    ...(runtimeType === "codex" && status === "active"
      ? [{ name: "/goal pause", description: t("composer.goalPause") }]
      : []),
    ...(runtimeType === "codex" && status === "paused"
      ? [{ name: "/goal resume", description: t("composer.goalResume") }]
      : []),
    { name: "/goal", description: t("composer.goalSet") },
    { name: "/goal clear", description: t("composer.goalClear") },
  ];
  return controls.map((option) => ({
    ...option,
    id: option.name,
    native: true,
  }));
}
