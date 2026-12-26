import type { TFunction } from "i18next";
import { toast } from "sonner";
import type { Agent, Automation } from "@/api/types.gen";
import { api, queryClient } from "@/api/client";
import {
  automationPath,
  automationRunsFeedQuery,
  automationsQuery,
  triggerLabel,
} from "@/features/automations/automationsQuery";
import type { PluginViewDescriptor } from "@/features/plugins/views/pluginViewsModel";
import { permissionDetail, permissionLabel } from "@/features/runtime/Permissions";
import type { SpeedTier } from "@/features/runtime/speed";
import {
  chatFontSizes,
  chatWidths,
  type WorkspaceTool,
} from "@/features/settings/Preferences";
import {
  binding,
  formatShortcut,
  isDesktop,
  isMac,
  type ShortcutOverrides,
  type ShortcutWhenOverrides,
  type WorkspaceShortcut,
} from "@/features/settings/shortcuts";
import type { Theme } from "@/hooks/useTheme";
import type {
  ComposerCommandHandle,
  TerminalCommandHandle,
} from "./commandBridge";
import type { BuiltinPrimaryPage } from "./PrimaryNavigation";
import type { PaletteCommand, PaletteSubItem } from "./WorkspaceSearch";

export type WorkbenchCommandInput = {
  t: TFunction;
  page: string;
  isHub: boolean;
  agent?: Agent;
  agents: readonly Agent[];
  hasWorkspace: boolean;
  canOpenDiff: boolean;
  allowedTools?: readonly WorkspaceTool[];
  sidebarOpen: boolean;
  split: boolean;
  hasSideTab: boolean;
  maximized: boolean;
  hasActiveTab: boolean;
  canReopenTab: boolean;
  pluginWorkspaceTabs: readonly PluginViewDescriptor[];
  pluginPrimaryViews: readonly PluginViewDescriptor[];
  attentionCount?: number;
  automations?: readonly Automation[];
  automationsLoading?: boolean;
  composer?: ComposerCommandHandle;
  terminal?: TerminalCommandHandle;
  theme: Theme;
  dark: boolean;
  chatWidth: (typeof chatWidths)[number];
  chatFontSize: (typeof chatFontSizes)[number];
  showContextUsage: boolean;
  sendShortcut: "enter" | "mod-enter";
  followUpBehavior: "queue" | "steer";
  shortcutOverrides: ShortcutOverrides;
  shortcutWhenOverrides: ShortcutWhenOverrides;
  actions: {
    setPage: (page: BuiltinPrimaryPage) => void;
    openAttentionInbox?: () => void;
    openPluginPrimary: (item: PluginViewDescriptor) => void;
    openPluginWorkspace: (item: PluginViewDescriptor) => void;
    openSettings: () => void;
    openShortcutSettings: () => void;
    openTool: (tool: WorkspaceTool, focus?: boolean) => void;
    openNewTerminal: () => void;
    openDiff: () => void;
    newChat: () => void;
    find: () => void;
    toggleSidebar: () => void;
    toggleSidePane: () => void;
    toggleMaximizeSidePane: () => void;
    focusOtherPane: () => void;
    closeTab: () => void;
    reopenTab: () => void;
    previousTab: () => void;
    nextTab: () => void;
    setTheme: (theme: Theme) => void;
    setChatWidth: (width: (typeof chatWidths)[number]) => void;
    setChatFontSize: (size: (typeof chatFontSizes)[number]) => void;
    setShowContextUsage: (value: boolean) => void;
    setSendShortcut: (value: "enter" | "mod-enter") => void;
    setFollowUpBehavior: (value: "queue" | "steer") => void;
  };
};

function effortText(t: TFunction, effort: string) {
  return t(`models.effort.${effort}`, { defaultValue: effort });
}

function speedText(t: TFunction, speed: SpeedTier) {
  if (speed === "fast") return t("models.fast");
  if (speed === "ultrafast") return t("models.ultrafast");
  return t("models.standard");
}

export function cycleComposerEffort(
  composer: ComposerCommandHandle,
  t: TFunction,
) {
  const snap = composer.snapshot();
  if (snap.comparisonMode || snap.sending) return;
  if (!snap.efforts.length) {
    toast.info(t("commands.effortUnsupported", { model: snap.modelName }));
    return;
  }
  const index = snap.efforts.indexOf(snap.effort);
  const next = snap.efforts[(index + 1) % snap.efforts.length];
  composer.setEffort(next);
  toast.success(
    t("commands.effortChanged", { value: effortText(t, next) }),
  );
}

export function cycleComposerPermission(
  composer: ComposerCommandHandle,
  t: TFunction,
) {
  const snap = composer.snapshot();
  if (snap.comparisonMode || snap.sending || snap.archived || snap.permissionPending)
    return;
  if (!snap.permissions.length) {
    toast.info(t("commands.permissionUnsupported"));
    return;
  }
  const index = snap.permissions.findIndex((item) => item.id === snap.permission);
  const next = snap.permissions[(index + 1) % snap.permissions.length];
  composer.setPermission(next.id);
  const label = permissionLabel(t, snap.providerType, next.id, next.name);
  const deferred =
    snap.running && (!snap.permissionMutable || snap.permissionNextTurnOnly(next.id));
  toast.success(
    t(deferred ? "commands.permissionChangedNextTurn" : "commands.permissionChanged", {
      value: label,
    }),
  );
}

export function buildWorkbenchCommands(
  input: WorkbenchCommandInput,
): PaletteCommand[] {
  const {
    t,
    page,
    isHub,
    agent,
    agents,
    hasWorkspace,
    canOpenDiff,
    allowedTools,
    sidebarOpen,
    split,
    hasSideTab,
    maximized,
    hasActiveTab,
    canReopenTab,
    pluginWorkspaceTabs,
    pluginPrimaryViews,
    automations,
    automationsLoading,
    composer,
    terminal,
    theme,
    dark,
    chatWidth,
    chatFontSize,
    showContextUsage,
    sendShortcut,
    followUpBehavior,
    shortcutOverrides,
    shortcutWhenOverrides,
    actions,
  } = input;

  const keyHint = (command: WorkspaceShortcut) => {
    const bound = binding(shortcutOverrides, command, shortcutWhenOverrides);
    return bound ? formatShortcut(bound) : undefined;
  };
  const allowTool = (tool: WorkspaceTool) =>
    !allowedTools || allowedTools.includes(tool);

  const commands: PaletteCommand[] = [];
  const groups = {
    composer: t("commands.group.composer"),
    workspace: t("commands.group.workspace"),
    terminal: t("commands.group.terminal"),
    layout: t("commands.group.layout"),
    plugins: t("commands.group.plugins"),
    automations: t("commands.group.automations"),
    preferences: t("commands.group.preferences"),
    navigation: t("commands.group.navigation"),
  };

  // Composer / conversation commands
  if (composer && page === "agents") {
    const snap = composer.snapshot();
    if (!snap.comparisonMode) {
      commands.push({
        id: "pickModel",
        title: t("settings.shortcut.pickModel"),
        group: groups.composer,
        keywords: "model provider runtime claude codex gemini antigravity pi acp",
        icon: "spark",
        badge: snap.modelName,
        shortcut: keyHint("pickModel"),
        disabled: snap.sending || snap.permissionPending,
        disabledReason: t("commands.busy"),
        run: () => composer.openModelPicker(false),
      });
      if (snap.efforts.length > 0) {
        commands.push({
          id: "pickEffort",
          title: t("settings.shortcut.pickEffort"),
          group: groups.composer,
          keywords: "effort reasoning think depth",
          icon: "spark",
          badge: snap.effort ? effortText(t, snap.effort) : undefined,
          shortcut: keyHint("pickEffort"),
          disabled: snap.sending,
          disabledReason: t("commands.busy"),
          subView: {
            id: "pickEffort",
            title: t("settings.shortcut.pickEffort"),
            description: t("commands.currentModel", { model: snap.modelName }),
            items: () =>
              snap.efforts.map((effort) => ({
                id: `effort:${effort}`,
                title: effortText(t, effort),
                subtitle: effort,
                active: snap.effort === effort,
                restoreFocus: true,
                run: () => {
                  composer.setEffort(effort);
                  toast.success(
                    t("commands.effortChanged", {
                      value: effortText(t, effort),
                    }),
                  );
                },
              })),
          },
        });
        if (snap.efforts.length > 1) {
          commands.push({
            id: "cycleEffort",
            title: t("settings.shortcut.cycleEffort"),
            group: groups.composer,
            keywords: "effort reasoning next cycle",
            icon: "spark",
            badge: snap.effort ? effortText(t, snap.effort) : undefined,
            shortcut: keyHint("cycleEffort"),
            disabled: snap.sending,
            disabledReason: t("commands.busy"),
            restoreFocus: true,
            run: () => cycleComposerEffort(composer, t),
          });
        }
      }
      if (snap.speeds.length > 0) {
        const tiers: SpeedTier[] = ["", ...snap.speeds];
        commands.push({
          id: "pickSpeed",
          title: t("settings.shortcut.pickSpeed"),
          group: groups.composer,
          keywords: "speed fast ultrafast standard",
          icon: "spark",
          badge: speedText(t, snap.speed),
          shortcut: keyHint("pickSpeed"),
          disabled: snap.sending,
          disabledReason: t("commands.busy"),
          subView: {
            id: "pickSpeed",
            title: t("settings.shortcut.pickSpeed"),
            description: t("commands.currentModel", { model: snap.modelName }),
            items: () =>
              tiers.map((tier) => ({
                id: `speed:${tier || "standard"}`,
                title: speedText(t, tier),
                subtitle: tier || "standard",
                active: snap.speed === tier,
                restoreFocus: true,
                run: () => {
                  composer.setSpeed(tier);
                  toast.success(
                    t("commands.speedChanged", { value: speedText(t, tier) }),
                  );
                },
              })),
          },
        });
      }
      if (snap.permissions.length > 0) {
        const selectedOption =
          snap.permissions.find((item) => item.id === snap.permission) ??
          snap.legacyPermissions.find((item) => item.id === snap.permission);
        const currentLabel = permissionLabel(
          t,
          snap.providerType,
          snap.permission,
          selectedOption?.name,
        );
        commands.push({
          id: "pickPermission",
          title: t("settings.shortcut.pickPermission"),
          group: groups.composer,
          keywords: "permission approval sandbox mode ask auto yolo",
          icon: "shield",
          badge: snap.permissionNextTurn
            ? `${currentLabel} · ${t("commands.nextTurnShort")}`
            : currentLabel,
          badgeTone: snap.permissionNextTurn ? "attention" : "default",
          shortcut: keyHint("pickPermission"),
          disabled: snap.sending || snap.archived || snap.permissionPending,
          disabledReason: snap.archived ? t("common.archived") : t("commands.busy"),
          subView: {
            id: "pickPermission",
            title: t("settings.shortcut.pickPermission"),
            description: snap.running
              ? t("commands.permissionRunningHint")
              : t("commands.permissionImmediateHint"),
            items: () =>
              snap.permissions.map((option) => {
                const label = permissionLabel(
                  t,
                  snap.providerType,
                  option.id,
                  option.name,
                );
                const detail = permissionDetail(t, snap.providerType, option);
                const deferred =
                  snap.running &&
                  (!snap.permissionMutable ||
                    snap.permissionNextTurnOnly(option.id));
                return {
                  id: `permission:${option.id}`,
                  title: label,
                  subtitle: detail,
                  badge: deferred ? t("commands.nextTurnShort") : undefined,
                  badgeTone: deferred ? "attention" : "default",
                  active: snap.permission === option.id,
                  restoreFocus: true,
                  run: () => {
                    composer.setPermission(option.id);
                    toast.success(
                      t(
                        deferred
                          ? "commands.permissionChangedNextTurn"
                          : "commands.permissionChanged",
                        { value: label },
                      ),
                    );
                  },
                };
              }),
          },
        });
        if (snap.permissions.length > 1) {
          commands.push({
            id: "cyclePermission",
            title: t("settings.shortcut.cyclePermission"),
            group: groups.composer,
            keywords: "permission next cycle mode",
            icon: "shield",
            badge: currentLabel,
            shortcut: keyHint("cyclePermission"),
            disabled: snap.sending || snap.archived || snap.permissionPending,
            disabledReason: snap.archived ? t("common.archived") : t("commands.busy"),
            restoreFocus: true,
            run: () => cycleComposerPermission(composer, t),
          });
        }
      }
    }
    if (snap.canPickDirectory && snap.directories.length > 0) {
      const currentDir = snap.directories.find((item) => item.selected);
      commands.push({
        id: "pickDirectory",
        title: t("settings.shortcut.pickDirectory"),
        group: groups.composer,
        keywords: "worktree directory branch working copy folder",
        icon: "folder",
        badge: currentDir?.label,
        shortcut: keyHint("pickDirectory"),
        disabled: snap.sending,
        disabledReason: t("commands.busy"),
        subView: {
          id: "pickDirectory",
          title: t("settings.shortcut.pickDirectory"),
          description: t("commands.directoryHint"),
          items: () =>
            snap.directories.map((dir) => ({
              id: `dir:${dir.id ?? "default"}`,
              title: dir.label,
              subtitle: dir.detail,
              active: dir.selected,
              restoreFocus: true,
              run: () => {
                composer.setDirectory(dir.id);
                toast.success(
                  t("commands.directoryChanged", { value: dir.label }),
                );
              },
            })),
        },
      });
    }
    if (snap.canCompare) {
      commands.push({
        id: "toggleComparison",
        title: t("settings.shortcut.toggleComparison"),
        group: groups.composer,
        keywords: "compare comparison multi model",
        icon: "comparison",
        badge: snap.comparisonMode ? t("commands.enabled") : undefined,
        shortcut: keyHint("toggleComparison"),
        disabled: snap.sending || snap.archived,
        run: () => composer.toggleComparison(),
      });
    }
    commands.push({
      id: "saveInputDraft",
      title: t("composer.saveDraftToNote"),
      group: groups.composer,
      keywords: "draft stash save note prompt 草稿 暂存 笔记",
      icon: "note",
      disabled: !snap.canSaveDraft || snap.sending || snap.archived,
      disabledReason: snap.archived
        ? t("common.archived")
        : snap.empty
          ? t("composer.draftEmptyHint")
          : t("composer.notesReadOnlyHint"),
      run: () => composer.saveDraft(),
    });
    if (snap.canRecallDraft) {
      commands.push({
        id: "recallInputDraft",
        title: t("composer.recallDraftFromNote"),
        group: groups.composer,
        keywords: "draft load recall restore note prompt 草稿 调出 恢复 笔记",
        icon: "note",
        disabled: snap.sending || snap.archived,
        disabledReason: snap.archived ? t("common.archived") : t("commands.busy"),
        run: () => composer.openDrafts(),
      });
    }
    commands.push({
      id: "stopRun",
      title: snap.running ? snap.interruptLabel : t("settings.shortcut.stopRun"),
      group: groups.composer,
      keywords: "stop pause interrupt cancel abort run",
      icon: snap.canPause ? "pause" : "stop",
      badge: snap.running ? t("commands.running") : t("commands.idle"),
      shortcut: keyHint("stopRun"),
      disabled: !snap.running || snap.cancelling,
      disabledReason: t("commands.noActiveRun"),
      restoreFocus: true,
      run: () => composer.stopRun(),
    });
    commands.push({
      id: "focusComposer",
      title: t("settings.shortcut.focusComposer"),
      group: groups.composer,
      keywords: "focus input composer textbox reply",
      icon: "chat",
      shortcut: keyHint("focusComposer"),
      run: () => composer.focusInput(),
    });
  }

  if (page === "agents" && agent) {
    commands.push({
      id: "newChat",
      title: t("settings.shortcut.newChat"),
      group: groups.composer,
      keywords: "new chat conversation draft",
      icon: "plus",
      badge: agent.archived ? t("common.archived") : undefined,
      shortcut: isDesktop ? keyHint("newChat") : undefined,
      disabled: agent.archived,
      disabledReason: t("common.archived"),
      run: actions.newChat,
    });
  }

  // Workspace tools
  if (page === "agents" && hasWorkspace) {
    commands.push({
      id: "find",
      title: t("settings.shortcut.find"),
      group: groups.workspace,
      keywords: "find search message conversation",
      icon: "message",
      shortcut: keyHint("find"),
      run: actions.find,
    });
    if (allowTool("terminal")) {
      commands.push({
        id: "openTerminal",
        title: t("settings.shortcut.openTerminal"),
        group: groups.workspace,
        keywords: "terminal shell console xterm pty",
        icon: "command",
        shortcut: keyHint("openTerminal"),
        run: () => actions.openTool("terminal", true),
      });
    }
    if (canOpenDiff && allowTool("diff")) {
      commands.push({
        id: "openDiff",
        title: t("settings.shortcut.openDiff"),
        group: groups.workspace,
        keywords: "diff git changes source control",
        icon: "diff",
        shortcut: keyHint("openDiff"),
        run: actions.openDiff,
      });
    }
    if (allowTool("files")) {
      commands.push({
        id: "openFiles",
        title: t("settings.shortcut.openFiles"),
        group: groups.workspace,
        keywords: "files explorer tree code",
        icon: "file",
        shortcut: keyHint("openFiles"),
        run: () => actions.openTool("files"),
      });
    }
    if (allowedTools?.includes("desktop")) {
      commands.push({
        id: "openDesktop",
        title: t("workspace.desktop"),
        group: groups.workspace,
        keywords: "remote desktop screen 远程桌面",
        icon: "globe",
        run: () => actions.openTool("desktop"),
      });
    }
    if (allowTool("browser")) {
      commands.push({
        id: "openBrowser",
        title: t("settings.shortcut.openBrowser"),
        group: groups.workspace,
        keywords: "browser preview web localhost",
        icon: "globe",
        shortcut: keyHint("openBrowser"),
        run: () => actions.openTool("browser"),
      });
    }
    if (allowTool("notes")) {
      commands.push({
        id: "openNotes",
        title: t("settings.shortcut.openNotes"),
        group: groups.workspace,
        keywords: "notes markdown doc",
        icon: "note",
        shortcut: keyHint("openNotes"),
        run: () => actions.openTool("notes"),
      });
    }
    if (allowTool("profile")) {
      commands.push({
        id: "openProfile",
        title: t("settings.shortcut.openProfile"),
        group: groups.workspace,
        keywords: "profile agent settings directories instructions",
        icon: "agent",
        shortcut: keyHint("openProfile"),
        run: () => actions.openTool("profile"),
      });
    }

    // Terminal split / management
    if (allowTool("terminal")) {
      commands.push({
        id: "newTerminal",
        title: t("settings.shortcut.newTerminal"),
        group: groups.terminal,
        keywords: "terminal new tab shell",
        icon: "command",
        shortcut: keyHint("newTerminal"),
        run: actions.openNewTerminal,
      });
      if (terminal) {
        const canSplit = terminal.canSplit();
        commands.push(
          {
            id: "terminalSplitRight",
            title: t("settings.shortcut.terminalSplitRight"),
            group: groups.terminal,
            keywords: "terminal split right horizontal",
            icon: "layout",
            shortcut: keyHint("terminalSplitRight"),
            disabled: !canSplit,
            disabledReason: t("terminal.splitLimit", { count: 4 }),
            run: () => terminal.splitRight(),
          },
          {
            id: "terminalSplitDown",
            title: t("settings.shortcut.terminalSplitDown"),
            group: groups.terminal,
            keywords: "terminal split down vertical",
            icon: "layout",
            shortcut: keyHint("terminalSplitDown"),
            disabled: !canSplit,
            disabledReason: t("terminal.splitLimit", { count: 4 }),
            run: () => terminal.splitDown(),
          },
          {
            id: "terminalClosePane",
            title: t("settings.shortcut.terminalClosePane"),
            group: groups.terminal,
            keywords: "terminal close pane kill",
            icon: "stop",
            shortcut: keyHint("terminalClosePane"),
            disabled: !terminal.canClose(),
            run: () => terminal.closePane(),
          },
        );
      }
    }

    // Plugin workspace tab views
    for (const item of pluginWorkspaceTabs) {
      commands.push({
        id: `plugin-tab:${item.key}`,
        title: t("commands.openPluginTab", { title: item.view.title }),
        group: groups.plugins,
        keywords: `plugin workspace tab ${item.pluginId} ${item.view.id} ${item.view.title}`,
        icon: "plugin",
        badge: t("nav.plugins"),
        run: () => actions.openPluginWorkspace(item),
      });
    }
  }

  // Tabs & layout
  if (page === "agents") {
    commands.push({
      id: "toggleSidebar",
      title: sidebarOpen
        ? t("commands.collapseSidebar")
        : t("commands.expandSidebar"),
      group: groups.layout,
      keywords: "sidebar toggle collapse expand agents",
      icon: "layout",
      shortcut: keyHint("toggleSidebar"),
      restoreFocus: true,
      run: actions.toggleSidebar,
    });
    if (hasWorkspace) {
      commands.push({
        id: "toggleSidePane",
        title: split ? t("workspace.hideSidePane") : t("workspace.showSidePane"),
        group: groups.layout,
        keywords: "side pane split toggle panel",
        icon: "layout",
        shortcut: keyHint("toggleSidePane"),
        disabled: !hasSideTab,
        disabledReason: t("commands.noSideTabs"),
        restoreFocus: true,
        run: actions.toggleSidePane,
      });
      if (split) {
        commands.push({
          id: "toggleMaximizeSidePane",
          title: maximized
            ? t("workspace.restorePanel")
            : t("workspace.maximizePanel"),
          group: groups.layout,
          keywords: "maximize restore side pane panel",
          icon: "layout",
          shortcut: keyHint("toggleMaximizeSidePane"),
          restoreFocus: true,
          run: actions.toggleMaximizeSidePane,
        });
        if (!maximized) {
          commands.push({
            id: "focusOtherPane",
            title: t("settings.shortcut.focusOtherPane"),
            group: groups.layout,
            keywords: "focus switch pane main side",
            icon: "layout",
            shortcut: keyHint("focusOtherPane"),
            run: actions.focusOtherPane,
          });
        }
      }
      if (isDesktop) {
        if (hasActiveTab) {
          commands.push(
            {
              id: "closeTab",
              title: t("settings.shortcut.closeTab"),
              group: groups.layout,
              keywords: "close tab",
              icon: "layout",
              shortcut: keyHint("closeTab"),
              run: actions.closeTab,
            },
            {
              id: "previousTab",
              title: t("settings.shortcut.previousTab"),
              group: groups.layout,
              keywords: "previous tab switch",
              icon: "layout",
              shortcut: keyHint("previousTab"),
              run: actions.previousTab,
            },
            {
              id: "nextTab",
              title: t("settings.shortcut.nextTab"),
              group: groups.layout,
              keywords: "next tab switch",
              icon: "layout",
              shortcut: keyHint("nextTab"),
              run: actions.nextTab,
            },
          );
        }
        if (canReopenTab) {
          commands.push({
            id: "reopenTab",
            title: t("settings.shortcut.reopenTab"),
            group: groups.layout,
            keywords: "reopen closed tab undo",
            icon: "layout",
            shortcut: keyHint("reopenTab"),
            run: actions.reopenTab,
          });
        }
      }
    }
  }

  // Scheduled automations (manual run)
  if ((automations ?? []).length > 0 || !isHub) {
    const scheduled = (automations ?? []).filter(
      (plan) => plan.trigger.kind === "schedule",
    );
    const agentNames = new Map(agents.map((item) => [item.id, item.name]));
    commands.push({
      id: "runAutomation",
      title: t("settings.shortcut.runAutomation"),
      group: groups.automations,
      keywords: "automation cron schedule run trigger",
      icon: "clock",
      badge: automationsLoading
        ? t("common.loading")
        : scheduled.length
          ? t("commands.planCount", { count: scheduled.length })
          : undefined,
      shortcut: keyHint("runAutomation"),
      subView: {
        id: "runAutomation",
        title: t("settings.shortcut.runAutomation"),
        description: t("commands.runAutomationHint"),
        emptyText: automationsLoading
          ? t("common.loading")
          : t("commands.noScheduledAutomations"),
        items: (): PaletteSubItem[] =>
          scheduled.map((plan) => {
            const owner = plan.destination.agentId
              ? agentNames.get(plan.destination.agentId)
              : undefined;
            const timing = triggerLabel(plan, t);
            return {
              id: `automation:${plan.id}`,
              title: plan.name,
              subtitle: [owner, timing].filter(Boolean).join(" · "),
              badge: plan.enabled ? undefined : t("automations.paused"),
              restoreFocus: true,
              run: () => {
                void api(
                  `${automationPath}/${plan.id}/run`,
                  { commandId: crypto.randomUUID() },
                  "POST",
                )
                  .then(() => {
                    void queryClient.invalidateQueries({
                      queryKey: automationsQuery.queryKey,
                    });
                    void queryClient.invalidateQueries({
                      queryKey: automationRunsFeedQuery.queryKey,
                    });
                    void queryClient.invalidateQueries({
                      queryKey: ["automation-runs", plan.id],
                    });
                    toast.success(
                      t("commands.automationTriggered", { name: plan.name }),
                    );
                  })
                  .catch((error: unknown) => {
                    toast.error(
                      error instanceof Error ? error.message : String(error),
                    );
                  });
              },
            };
          }),
      },
    });
  }

  // Preferences & appearance
  const themeLabels: Record<Theme, string> = {
    system: t("settings.system"),
    light: t("settings.light"),
    dark: t("settings.dark"),
  };
  const widthLabels: Record<(typeof chatWidths)[number], string> = {
    comfortable: t("settings.width.comfortable"),
    wide: t("settings.width.wide"),
    full: t("settings.width.full"),
  };
  commands.push(
    {
      id: "pickTheme",
      title: t("settings.shortcut.pickTheme"),
      group: groups.preferences,
      keywords: "theme dark light system appearance color",
      icon: "theme",
      badge: themeLabels[theme],
      shortcut: keyHint("pickTheme"),
      subView: {
        id: "pickTheme",
        title: t("settings.shortcut.pickTheme"),
        description: t("settings.themeDescription"),
        items: () =>
          (["system", "light", "dark"] as const).map((mode) => ({
            id: `theme:${mode}`,
            title: themeLabels[mode],
            active: theme === mode,
            restoreFocus: true,
            run: () => {
              actions.setTheme(mode);
              toast.success(
                t("commands.themeChanged", { value: themeLabels[mode] }),
              );
            },
          })),
      },
    },
    {
      id: "toggleTheme",
      title: dark ? t("commands.switchToLight") : t("commands.switchToDark"),
      group: groups.preferences,
      keywords: "theme toggle dark light appearance",
      icon: "theme",
      shortcut: keyHint("toggleTheme"),
      restoreFocus: true,
      run: () => {
        const next: Theme = dark ? "light" : "dark";
        actions.setTheme(next);
        toast.success(t("commands.themeChanged", { value: themeLabels[next] }));
      },
    },
    {
      id: "pickChatWidth",
      title: t("settings.shortcut.pickChatWidth"),
      group: groups.preferences,
      keywords: "width chat comfortable wide full reading",
      icon: "sliders",
      badge: widthLabels[chatWidth],
      shortcut: keyHint("pickChatWidth"),
      subView: {
        id: "pickChatWidth",
        title: t("settings.shortcut.pickChatWidth"),
        items: () =>
          chatWidths.map((value) => ({
            id: `width:${value}`,
            title: widthLabels[value],
            active: chatWidth === value,
            restoreFocus: true,
            run: () => {
              actions.setChatWidth(value);
              toast.success(
                t("commands.chatWidthChanged", { value: widthLabels[value] }),
              );
            },
          })),
      },
    },
    {
      id: "pickChatFontSize",
      title: t("settings.shortcut.pickChatFontSize"),
      group: groups.preferences,
      keywords: "font size text chat",
      icon: "sliders",
      badge: `${chatFontSize}px`,
      shortcut: keyHint("pickChatFontSize"),
      subView: {
        id: "pickChatFontSize",
        title: t("settings.shortcut.pickChatFontSize"),
        items: () =>
          chatFontSizes.map((size) => ({
            id: `font:${size}`,
            title: `${size}px`,
            active: chatFontSize === size,
            restoreFocus: true,
            run: () => {
              actions.setChatFontSize(size);
              toast.success(t("commands.fontSizeChanged", { value: `${size}px` }));
            },
          })),
      },
    },
    {
      id: "toggleContextUsage",
      title: showContextUsage
        ? t("commands.hideContextUsage")
        : t("commands.showContextUsage"),
      group: groups.preferences,
      keywords: "context usage token meter",
      icon: "sliders",
      badge: showContextUsage ? t("commands.enabled") : t("commands.disabled"),
      shortcut: keyHint("toggleContextUsage"),
      restoreFocus: true,
      run: () => actions.setShowContextUsage(!showContextUsage),
    },
    {
      id: "toggleSendShortcut",
      title: t("settings.shortcut.toggleSendShortcut"),
      group: groups.preferences,
      keywords: "send shortcut enter cmd ctrl",
      icon: "keyboard",
      badge:
        sendShortcut === "enter"
          ? "Enter"
          : formatShortcut(isMac ? "meta+enter" : "ctrl+enter").replace(
              /ENTER/i,
              "Enter",
            ),
      shortcut: keyHint("toggleSendShortcut"),
      restoreFocus: true,
      run: () => {
        const next = sendShortcut === "enter" ? "mod-enter" : "enter";
        actions.setSendShortcut(next);
      },
    },
    {
      id: "toggleFollowUpBehavior",
      title: t("settings.shortcut.toggleFollowUpBehavior"),
      group: groups.preferences,
      keywords: "followup queue steer running message",
      icon: "sliders",
      badge:
        followUpBehavior === "steer"
          ? t("settings.steerMessage")
          : t("settings.queueMessage"),
      shortcut: keyHint("toggleFollowUpBehavior"),
      restoreFocus: true,
      run: () => {
        const next = followUpBehavior === "steer" ? "queue" : "steer";
        actions.setFollowUpBehavior(next);
      },
    },
  );

  // Navigation
  if (actions.openAttentionInbox) {
    commands.push({
      id: "openAttentionInbox",
      title: t("settings.shortcut.openAttentionInbox"),
      group: groups.navigation,
      keywords: "inbox attention pending approval question decision queue",
      icon: "nav",
      badge:
        input.attentionCount && input.attentionCount > 0
          ? String(input.attentionCount)
          : undefined,
      shortcut: keyHint("openAttentionInbox"),
      run: actions.openAttentionInbox,
    });
  }
  commands.push({
    id: "goAgents",
    title: t("settings.shortcut.goAgents"),
    group: groups.navigation,
    keywords: "go nav agents chat workspace",
    icon: "nav",
    badge: page === "agents" ? t("commands.current") : undefined,
    shortcut: keyHint("goAgents"),
    run: () => actions.setPage("agents"),
  });
  commands.push(
    {
      id: "goTasks",
      title: t("settings.shortcut.goTasks"),
      group: groups.navigation,
      keywords: "go nav tasks board notes works",
      icon: "nav",
      badge: page === "tasks" ? t("commands.current") : undefined,
      shortcut: keyHint("goTasks"),
      run: () => actions.setPage("tasks"),
    },
    {
      id: "goAutomations",
      title: t("settings.shortcut.goAutomations"),
      group: groups.navigation,
      keywords: "go nav automations schedule cron",
      icon: "nav",
      badge: page === "automations" ? t("commands.current") : undefined,
      shortcut: keyHint("goAutomations"),
      run: () => actions.setPage("automations"),
    },
  );
  if (!isHub) {
    commands.push(
      {
        id: "goSkills",
        title: t("settings.shortcut.goSkills"),
        group: groups.navigation,
        keywords: "go nav skills prompts",
        icon: "nav",
        badge: page === "skills" ? t("commands.current") : undefined,
        shortcut: keyHint("goSkills"),
        run: () => actions.setPage("skills"),
      },
      {
        id: "goPlugins",
        title: t("settings.shortcut.goPlugins"),
        group: groups.navigation,
        keywords: "go nav plugins extensions",
        icon: "nav",
        badge: page === "plugins" ? t("commands.current") : undefined,
        shortcut: keyHint("goPlugins"),
        run: () => actions.setPage("plugins"),
      },
    );
    for (const item of pluginPrimaryViews) {
      commands.push({
        id: `plugin-page:${item.key}`,
        title: t("commands.openPluginPage", { title: item.view.title }),
        group: groups.navigation,
        keywords: `plugin page nav ${item.pluginId} ${item.view.id} ${item.view.title}`,
        icon: "plugin",
        badge: t("nav.plugins"),
        run: () => actions.openPluginPrimary(item),
      });
    }
  }
  commands.push(
    {
      id: "openSettings",
      title: t("settings.shortcut.openSettings"),
      group: groups.navigation,
      keywords: "settings preferences config",
      icon: "settings",
      shortcut: keyHint("openSettings"),
      run: actions.openSettings,
    },
    {
      id: "openShortcutSettings",
      title: t("settings.shortcut.openShortcutSettings"),
      group: groups.navigation,
      keywords: "shortcuts keybindings hotkeys keyboard settings",
      icon: "keyboard",
      shortcut: keyHint("openShortcutSettings"),
      run: actions.openShortcutSettings,
    },
  );

  return commands;
}
