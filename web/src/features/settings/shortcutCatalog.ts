import {
  areWhenExpressionsDisjoint,
  evalWhen,
  isPlainCtrlShortcut,
  whenPresetExpression,
  whenSpecificity,
  type CustomWhenPreset,
  type ShortcutContext,
  type WhenPreset,
} from "./shortcutWhen.ts";

export type ShortcutEnv = {
  isDesktop: boolean;
  isMac: boolean;
};

export type ShortcutGroupId =
  | "search"
  | "composer"
  | "workspace"
  | "tabs"
  | "navigation";

export type ShortcutContextTag =
  | "global"
  | "desktop"
  | "notTerminal"
  | "notEditable"
  | "terminalSafe"
  | "terminalOnly"
  | "composer"
  | "running"
  | "workspace"
  | "sidePane"
  | "directory";

type RawShortcutCommandSpec = {
  readonly id: string;
  readonly group: ShortcutGroupId;
  readonly defaultWhen: string;
  readonly contextTag: ShortcutContextTag;
  readonly desktopOnly?: boolean;
  readonly macOnly?: boolean;
  readonly terminalRelated?: boolean;
  readonly descriptionKey?: string;
  readonly defaultBinding: (env: ShortcutEnv) => string | undefined;
};

export type ShortcutCommandSpec = Omit<RawShortcutCommandSpec, "id"> & {
  readonly id: WorkspaceShortcut;
};

const modOf = ({ isMac }: ShortcutEnv) => (isMac ? "meta" : "ctrl");
const shiftedModOf = ({ isMac }: ShortcutEnv) =>
  isMac ? "shift+meta" : "ctrl+shift";

export const shortcutCatalog = [
  // Search & command palette
  {
    id: "search",
    group: "search",
    defaultWhen: "true",
    contextTag: "global",
    descriptionKey: "settings.shortcutDesc.search",
    defaultBinding: (env) => `${modOf(env)}+k`,
  },
  {
    id: "commandPalette",
    group: "search",
    defaultWhen: "true",
    contextTag: "global",
    defaultBinding: (env) => `${shiftedModOf(env)}+p`,
  },
  {
    id: "quickSearch",
    group: "search",
    defaultWhen: "isDesktop && isMac",
    contextTag: "desktop",
    desktopOnly: true,
    macOnly: true,
    defaultBinding: () => "meta+p",
  },
  {
    id: "find",
    group: "search",
    defaultWhen: "hasWorkspace && !terminalFocus",
    contextTag: "notTerminal",
    terminalRelated: true,
    defaultBinding: (env) => `${modOf(env)}+f`,
  },

  // Composer / conversation
  {
    id: "pickModel",
    group: "composer",
    defaultWhen: "hasActiveComposer && !comparisonMode",
    contextTag: "composer",
    defaultBinding: (env) => `${shiftedModOf(env)}+m`,
  },
  {
    id: "pickEffort",
    group: "composer",
    defaultWhen: "hasActiveComposer && !comparisonMode",
    contextTag: "composer",
    descriptionKey: "settings.shortcutDesc.pickEffort",
    defaultBinding: (env) => `${shiftedModOf(env)}+e`,
  },
  {
    id: "cycleEffort",
    group: "composer",
    defaultWhen: "hasActiveComposer && !comparisonMode",
    contextTag: "composer",
    defaultBinding: () => undefined,
  },
  {
    id: "pickSpeed",
    group: "composer",
    defaultWhen: "hasActiveComposer && !comparisonMode",
    contextTag: "composer",
    defaultBinding: () => undefined,
  },
  {
    id: "pickPermission",
    group: "composer",
    defaultWhen: "hasActiveComposer && !comparisonMode",
    contextTag: "composer",
    defaultBinding: (env) => `${shiftedModOf(env)}+a`,
  },
  {
    id: "cyclePermission",
    group: "composer",
    defaultWhen: "hasActiveComposer && !comparisonMode",
    contextTag: "composer",
    defaultBinding: () => undefined,
  },
  {
    id: "pickDirectory",
    group: "composer",
    defaultWhen: "hasActiveComposer && canPickDirectory",
    contextTag: "directory",
    defaultBinding: () => undefined,
  },
  {
    id: "toggleComparison",
    group: "composer",
    defaultWhen: "hasActiveComposer",
    contextTag: "composer",
    defaultBinding: () => undefined,
  },
  {
    id: "stopRun",
    group: "composer",
    defaultWhen: "hasActiveComposer && turnRunning",
    contextTag: "running",
    descriptionKey: "settings.shortcutDesc.stopRun",
    defaultBinding: () => undefined,
  },
  {
    id: "focusComposer",
    group: "composer",
    defaultWhen: "hasActiveComposer",
    contextTag: "composer",
    defaultBinding: () => undefined,
  },
  {
    id: "newChat",
    group: "composer",
    defaultWhen: "hasWorkspace && isDesktop",
    contextTag: "desktop",
    desktopOnly: true,
    defaultBinding: (env) => `${modOf(env)}+n`,
  },

  // Workspace tools & terminal
  {
    id: "openTerminal",
    group: "workspace",
    defaultWhen: "hasWorkspace && (isMac || !terminalFocus)",
    contextTag: "terminalSafe",
    terminalRelated: true,
    descriptionKey: "settings.shortcutDesc.openTerminal",
    defaultBinding: (env) => `${modOf(env)}+j`,
  },
  {
    id: "openDiff",
    group: "workspace",
    defaultWhen: "hasWorkspace && canOpenDiff && !terminalFocus",
    contextTag: "notTerminal",
    terminalRelated: true,
    defaultBinding: (env) => `${shiftedModOf(env)}+d`,
  },
  {
    id: "openFiles",
    group: "workspace",
    defaultWhen: "hasWorkspace",
    contextTag: "workspace",
    defaultBinding: () => undefined,
  },
  {
    id: "openBrowser",
    group: "workspace",
    defaultWhen: "hasWorkspace",
    contextTag: "workspace",
    defaultBinding: () => undefined,
  },
  {
    id: "openNotes",
    group: "workspace",
    defaultWhen: "hasWorkspace",
    contextTag: "workspace",
    defaultBinding: () => undefined,
  },
  {
    id: "openProfile",
    group: "workspace",
    defaultWhen: "hasWorkspace",
    contextTag: "workspace",
    defaultBinding: () => undefined,
  },
  {
    id: "newTerminal",
    group: "workspace",
    defaultWhen: "hasWorkspace",
    contextTag: "workspace",
    terminalRelated: true,
    defaultBinding: () => undefined,
  },
  {
    id: "terminalSplitRight",
    group: "workspace",
    defaultWhen: "terminalFocus",
    contextTag: "terminalOnly",
    terminalRelated: true,
    descriptionKey: "settings.shortcutDesc.terminalSplitRight",
    defaultBinding: ({ isMac }) => (isMac ? "meta+d" : undefined),
  },
  {
    id: "terminalSplitDown",
    group: "workspace",
    defaultWhen: "terminalFocus",
    contextTag: "terminalOnly",
    terminalRelated: true,
    descriptionKey: "settings.shortcutDesc.terminalSplitDown",
    defaultBinding: ({ isMac }) => (isMac ? "shift+meta+d" : undefined),
  },
  {
    id: "terminalClosePane",
    group: "workspace",
    defaultWhen: "terminalFocus",
    contextTag: "terminalOnly",
    terminalRelated: true,
    defaultBinding: () => undefined,
  },

  // Tabs & layout
  {
    id: "toggleSidebar",
    group: "tabs",
    defaultWhen: "onAgentsPage && !editableFocus && (isMac || !terminalFocus)",
    contextTag: "notEditable",
    terminalRelated: true,
    descriptionKey: "settings.shortcutDesc.toggleSidebar",
    defaultBinding: (env) => `${modOf(env)}+b`,
  },
  {
    id: "toggleSidePane",
    group: "tabs",
    defaultWhen: "hasWorkspace && (isMac || !terminalFocus)",
    contextTag: "terminalSafe",
    terminalRelated: true,
    descriptionKey: "settings.shortcutDesc.toggleSidePane",
    defaultBinding: (env) => `${modOf(env)}+\\`,
  },
  {
    id: "toggleMaximizeSidePane",
    group: "tabs",
    defaultWhen: "hasWorkspace && sidePaneOpen",
    contextTag: "sidePane",
    defaultBinding: () => undefined,
  },
  {
    id: "focusOtherPane",
    group: "tabs",
    defaultWhen: "hasWorkspace && sidePaneOpen",
    contextTag: "sidePane",
    defaultBinding: () => undefined,
  },
  {
    id: "closeTab",
    group: "tabs",
    defaultWhen: "hasWorkspace && isDesktop",
    contextTag: "desktop",
    desktopOnly: true,
    defaultBinding: ({ isMac }) => (isMac ? "meta+w" : "ctrl+f4"),
  },
  {
    id: "reopenTab",
    group: "tabs",
    defaultWhen: "onAgentsPage && isDesktop",
    contextTag: "desktop",
    desktopOnly: true,
    defaultBinding: (env) => `${shiftedModOf(env)}+t`,
  },
  {
    id: "previousTab",
    group: "tabs",
    defaultWhen: "hasWorkspace && isDesktop",
    contextTag: "desktop",
    desktopOnly: true,
    defaultBinding: (env) =>
      env.isMac ? `${shiftedModOf(env)}+[` : "ctrl+pageup",
  },
  {
    id: "nextTab",
    group: "tabs",
    defaultWhen: "hasWorkspace && isDesktop",
    contextTag: "desktop",
    desktopOnly: true,
    defaultBinding: (env) =>
      env.isMac ? `${shiftedModOf(env)}+]`: "ctrl+pagedown",
  },

  // Navigation & preferences
  {
    id: "openAttentionInbox",
    group: "navigation",
    defaultWhen: "true",
    contextTag: "global",
    defaultBinding: (env) => `${modOf(env)}+.`,
  },
  {
    id: "openSettings",
    group: "navigation",
    defaultWhen: "true",
    contextTag: "global",
    defaultBinding: (env) => `${modOf(env)}+,`,
  },
  {
    id: "openShortcutSettings",
    group: "navigation",
    defaultWhen: "true",
    contextTag: "global",
    defaultBinding: () => undefined,
  },
  {
    id: "goAgents",
    group: "navigation",
    defaultWhen: "true",
    contextTag: "global",
    defaultBinding: () => undefined,
  },
  {
    id: "goTasks",
    group: "navigation",
    defaultWhen: "true",
    contextTag: "global",
    defaultBinding: () => undefined,
  },
  {
    id: "goAutomations",
    group: "navigation",
    defaultWhen: "true",
    contextTag: "global",
    defaultBinding: () => undefined,
  },
  {
    id: "goSkills",
    group: "navigation",
    defaultWhen: "true",
    contextTag: "global",
    defaultBinding: () => undefined,
  },
  {
    id: "goPlugins",
    group: "navigation",
    defaultWhen: "true",
    contextTag: "global",
    defaultBinding: () => undefined,
  },
  {
    id: "runAutomation",
    group: "navigation",
    defaultWhen: "true",
    contextTag: "global",
    defaultBinding: () => undefined,
  },
  {
    id: "pickTheme",
    group: "navigation",
    defaultWhen: "true",
    contextTag: "global",
    defaultBinding: () => undefined,
  },
  {
    id: "toggleTheme",
    group: "navigation",
    defaultWhen: "true",
    contextTag: "global",
    defaultBinding: () => undefined,
  },
  {
    id: "pickChatWidth",
    group: "navigation",
    defaultWhen: "true",
    contextTag: "global",
    defaultBinding: () => undefined,
  },
  {
    id: "pickChatFontSize",
    group: "navigation",
    defaultWhen: "true",
    contextTag: "global",
    defaultBinding: () => undefined,
  },
  {
    id: "toggleContextUsage",
    group: "navigation",
    defaultWhen: "true",
    contextTag: "global",
    defaultBinding: () => undefined,
  },
  {
    id: "toggleSendShortcut",
    group: "navigation",
    defaultWhen: "true",
    contextTag: "global",
    defaultBinding: () => undefined,
  },
  {
    id: "toggleFollowUpBehavior",
    group: "navigation",
    defaultWhen: "true",
    contextTag: "global",
    defaultBinding: () => undefined,
  },
] as const satisfies readonly RawShortcutCommandSpec[];

export type WorkspaceShortcut = (typeof shortcutCatalog)[number]["id"];
export type ShortcutOverrides = Partial<
  Record<WorkspaceShortcut, string | null>
>;
export type ShortcutWhenOverrides = Partial<
  Record<WorkspaceShortcut, CustomWhenPreset>
>;

export const shortcutGroupOrder: readonly ShortcutGroupId[] = [
  "search",
  "composer",
  "workspace",
  "tabs",
  "navigation",
];

export const shortcutSpecMap: Record<WorkspaceShortcut, ShortcutCommandSpec> =
  Object.fromEntries(
    shortcutCatalog.map((spec) => [spec.id, spec]),
  ) as Record<WorkspaceShortcut, ShortcutCommandSpec>;

export const tabShortcuts = [
  "closeTab",
  "reopenTab",
  "previousTab",
  "nextTab",
] as const satisfies readonly WorkspaceShortcut[];

export function availableShortcutsForEnv(
  env: ShortcutEnv,
): WorkspaceShortcut[] {
  return shortcutCatalog
    .filter((spec) => {
      if ("macOnly" in spec && spec.macOnly && !env.isMac) return false;
      if ("desktopOnly" in spec && spec.desktopOnly && !env.isDesktop)
        return false;
      return true;
    })
    .map((spec) => spec.id);
}

export function defaultShortcutForEnv(
  command: WorkspaceShortcut,
  env: ShortcutEnv,
): string | undefined {
  return shortcutSpecMap[command].defaultBinding(env);
}

export function effectiveWhenPreset(
  whenOverrides: ShortcutWhenOverrides | undefined,
  command: WorkspaceShortcut,
): WhenPreset {
  return whenOverrides?.[command] ?? "default";
}

export function effectiveWhenExpression(
  command: WorkspaceShortcut,
  whenOverrides?: ShortcutWhenOverrides,
  presetOverride?: WhenPreset,
): string {
  const preset = presetOverride ?? effectiveWhenPreset(whenOverrides, command);
  if (preset === "default") return shortcutSpecMap[command].defaultWhen;
  return whenPresetExpression(preset);
}

export function fixedPlatformVars(env: ShortcutEnv): Partial<ShortcutContext> {
  return {
    isDesktop: env.isDesktop,
    isWeb: !env.isDesktop,
    isMac: env.isMac,
  };
}

export function resolveBindingForEnv(
  overrides: ShortcutOverrides,
  command: WorkspaceShortcut,
  env: ShortcutEnv,
  whenOverrides?: ShortcutWhenOverrides,
): string | undefined {
  if (Object.hasOwn(overrides, command)) {
    const value = overrides[command];
    return typeof value === "string" && value ? value : undefined;
  }
  const shortcut = defaultShortcutForEnv(command, env);
  if (!shortcut) return undefined;
  const myWhen = effectiveWhenExpression(command, whenOverrides);
  const fixed = fixedPlatformVars(env);
  // Existing custom assignments take precedence over newly introduced defaults
  // when their active `when` contexts can overlap.
  const shadowed = availableShortcutsForEnv(env).some((other) => {
    if (other === command) return false;
    if (overrides[other] !== shortcut) return false;
    return !areWhenExpressionsDisjoint(
      myWhen,
      effectiveWhenExpression(other, whenOverrides),
      fixed,
    );
  });
  return shadowed ? undefined : shortcut;
}

export function findShortcutConflictsForEnv(
  command: WorkspaceShortcut,
  shortcut: string,
  whenExpr: string,
  overrides: ShortcutOverrides,
  whenOverrides: ShortcutWhenOverrides | undefined,
  env: ShortcutEnv,
): { blocking: WorkspaceShortcut[]; disjoint: WorkspaceShortcut[] } {
  const blocking: WorkspaceShortcut[] = [];
  const disjoint: WorkspaceShortcut[] = [];
  const fixed = fixedPlatformVars(env);
  for (const other of availableShortcutsForEnv(env)) {
    if (other === command) continue;
    if (resolveBindingForEnv(overrides, other, env, whenOverrides) !== shortcut)
      continue;
    const otherWhen = effectiveWhenExpression(other, whenOverrides);
    if (areWhenExpressionsDisjoint(whenExpr, otherWhen, fixed)) {
      disjoint.push(other);
    } else {
      blocking.push(other);
    }
  }
  return { blocking, disjoint };
}

export function resolveMatchingCommandForEnv(
  shortcut: string,
  overrides: ShortcutOverrides,
  whenOverrides: ShortcutWhenOverrides | undefined,
  ctx: ShortcutContext,
  env: ShortcutEnv,
): WorkspaceShortcut | undefined {
  const plainCtrlInTerminal =
    ctx.terminalFocus && isPlainCtrlShortcut(shortcut);
  const candidates: {
    command: WorkspaceShortcut;
    specificity: number;
    customized: boolean;
    order: number;
  }[] = [];
  const available = availableShortcutsForEnv(env);
  for (let order = 0; order < available.length; order += 1) {
    const command = available[order];
    const active = resolveBindingForEnv(overrides, command, env, whenOverrides);
    if (active !== shortcut) continue;
    if (plainCtrlInTerminal) {
      // Never intercept plain Ctrl+<key> inside terminals unless the user
      // explicitly chose both the binding and the `terminalOnly` scope.
      const explicitlyTerminal =
        Object.hasOwn(overrides, command) &&
        whenOverrides?.[command] === "terminalOnly";
      if (!explicitlyTerminal) continue;
    }
    const when = effectiveWhenExpression(command, whenOverrides);
    if (!evalWhen(when, ctx)) continue;
    candidates.push({
      command,
      specificity: whenSpecificity(when),
      customized:
        Object.hasOwn(overrides, command) ||
        Boolean(whenOverrides?.[command]),
      order,
    });
  }
  if (!candidates.length) return undefined;
  candidates.sort(
    (a, b) =>
      b.specificity - a.specificity ||
      Number(b.customized) - Number(a.customized) ||
      a.order - b.order,
  );
  return candidates[0].command;
}

export function webMayInterceptShortcut(
  shortcut: string | undefined,
  env: ShortcutEnv,
): boolean {
  if (!shortcut || env.isDesktop) return false;
  const shifted = shiftedModOf(env);
  return [
    `${shifted}+m`,
    `${shifted}+a`,
    `${shifted}+d`,
    `${shifted}+p`,
    `${shifted}+b`,
    `${shifted}+c`,
    `${shifted}+i`,
    `${shifted}+j`,
  ].includes(shortcut);
}
