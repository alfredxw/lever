import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useState,
  type ReactNode,
} from "react";
import type { BrowserProfile } from "@/api/desktop";
import {
  DEFAULT_BROWSER_PROFILE_ID,
  resolveDefaultBrowserProfileId,
  sanitizeUserBrowserProfiles,
} from "@/features/browser/browserProfiles";
import {
  availableShortcuts,
  isCustomWhenPreset,
  isMac,
  reservedShortcut,
  type ShortcutOverrides,
  type ShortcutWhenOverrides,
} from "./shortcuts";
import {
  defaultSidebarAutoClearDays,
  defaultSidebarAutoClearNoticeHours,
  isSidebarAutoClearDays,
  isSidebarAutoClearNoticeHours,
  type SidebarAutoClearDays,
  type SidebarAutoClearNoticeHours,
} from "@/features/agents/autoClear";

import {
  chatFontSizes,
  chatWidths,
  resolveChatContentWidth,
} from "./chatTypography";

export { chatFontSizes, chatWidths, resolveChatContentWidth };
export const sendShortcuts = ["enter", "mod-enter"] as const;
export const followUpBehaviors = ["queue", "steer"] as const;
export const agentSidebarLayouts = ["single", "two-line"] as const;
export type AgentSidebarLayout = (typeof agentSidebarLayouts)[number];
export const agentTopicSorts = [
  "created-asc",
  "created-desc",
  "recent",
] as const;
export type AgentTopicSort = (typeof agentTopicSorts)[number];
export const workspaceTools = [
  "files",
  "diff",
  "terminal",
  "browser",
  "desktop",
  "notes",
  "profile",
] as const;
export type WorkspaceTool = (typeof workspaceTools)[number];
export const toolbarTools = [
  "files",
  "terminal",
  "browser",
  "desktop",
  "notes",
  "profile",
] as const;
export type ToolbarTool = (typeof toolbarTools)[number];

type Preferences = {
  chatFontSize: (typeof chatFontSizes)[number];
  chatWidth: (typeof chatWidths)[number];
  sendShortcut: (typeof sendShortcuts)[number];
  followUpBehavior: (typeof followUpBehaviors)[number];
  showContextUsage: boolean;
  openNewTopicOnCreate: boolean;
  desktopNotifications: boolean;
  agentSidebarLayout: AgentSidebarLayout;
  agentTopicSort: AgentTopicSort;
  expandAgentActivity: boolean;
  sidebarAutoClearDays: SidebarAutoClearDays;
  sidebarAutoClearNoticeHours: SidebarAutoClearNoticeHours;
  secondarySidebarWidth: number | null;
  maxWorkspaceTabs: number | null;
  shortcutOverrides: ShortcutOverrides;
  shortcutWhenOverrides: ShortcutWhenOverrides;
  // Tools kept in the workspace overflow menu instead of the toolbar.
  hiddenWorkspaceTools: ToolbarTool[];
  // WorkspaceTab plugin views explicitly pinned to the workspace toolbar (`<pluginId>:<viewId>`).
  pinnedToolbarPluginViews: string[];
  // User-defined ordering for pinned plugin primary navigation views (`<pluginId>:<viewId>`).
  pluginViewOrder: string[];
  // Plugin primary navigation views explicitly unpinned by the user.
  unpinnedPluginViews: string[];
  // Desktop-local shared built-in browser profiles (never synced across devices).
  browserProfiles: BrowserProfile[];
  browserDefaultProfileId: string;
};

const defaults: Preferences = {
  chatFontSize: 14,
  chatWidth: "comfortable",
  sendShortcut: "enter",
  followUpBehavior: "steer",
  showContextUsage: false,
  openNewTopicOnCreate: true,
  desktopNotifications: false,
  agentSidebarLayout: "single",
  agentTopicSort: "created-asc",
  expandAgentActivity: true,
  sidebarAutoClearDays: defaultSidebarAutoClearDays,
  sidebarAutoClearNoticeHours: defaultSidebarAutoClearNoticeHours,
  secondarySidebarWidth: null,
  maxWorkspaceTabs: 5,
  shortcutOverrides: {},
  shortcutWhenOverrides: {},
  hiddenWorkspaceTools: ["browser", "profile"],
  pinnedToolbarPluginViews: [],
  pluginViewOrder: [],
  unpinnedPluginViews: [],
  browserProfiles: [],
  browserDefaultProfileId: DEFAULT_BROWSER_PROFILE_ID,
};
const storageKey = "lever:preferences";

export function isWorkspaceTabLimit(value: unknown): value is number {
  return typeof value === "number" && Number.isSafeInteger(value) && value > 0;
}

function readPreferences(): Preferences {
  try {
    const saved = JSON.parse(localStorage.getItem(storageKey) ?? "null");
    const shortcutOverrides: ShortcutOverrides = {};
    const shortcutWhenOverrides: ShortcutWhenOverrides = {};
    for (const command of availableShortcuts) {
      const value = saved?.shortcutOverrides?.[command];
      if (value === null) {
        shortcutOverrides[command] = null;
      } else if (
        typeof value === "string" &&
        value &&
        !reservedShortcut(value, command)
      ) {
        shortcutOverrides[command] = value;
      }
      const preset = saved?.shortcutWhenOverrides?.[command];
      if (isCustomWhenPreset(preset)) {
        shortcutWhenOverrides[command] = preset;
      }
    }
    return {
      chatFontSize: chatFontSizes.includes(saved?.chatFontSize)
        ? saved.chatFontSize
        : defaults.chatFontSize,
      chatWidth: chatWidths.includes(saved?.chatWidth)
        ? saved.chatWidth
        : defaults.chatWidth,
      sendShortcut: sendShortcuts.includes(saved?.sendShortcut)
        ? saved.sendShortcut
        : defaults.sendShortcut,
      followUpBehavior: followUpBehaviors.includes(saved?.followUpBehavior)
        ? saved.followUpBehavior
        : defaults.followUpBehavior,
      showContextUsage: saved?.showContextUsage === true,
      openNewTopicOnCreate:
        typeof saved?.openNewTopicOnCreate === "boolean"
          ? saved.openNewTopicOnCreate
          : defaults.openNewTopicOnCreate,
      desktopNotifications: saved?.desktopNotifications === true,
      agentSidebarLayout: agentSidebarLayouts.includes(saved?.agentSidebarLayout)
        ? saved.agentSidebarLayout
        : defaults.agentSidebarLayout,
      agentTopicSort: agentTopicSorts.includes(saved?.agentTopicSort)
        ? saved.agentTopicSort
        : defaults.agentTopicSort,
      expandAgentActivity:
        saved?.expandAgentActivity ?? defaults.expandAgentActivity,
      sidebarAutoClearDays:
        saved?.sidebarAutoClearDays === null
          ? null
          : isSidebarAutoClearDays(saved?.sidebarAutoClearDays)
            ? saved.sidebarAutoClearDays
            : defaults.sidebarAutoClearDays,
      sidebarAutoClearNoticeHours:
        saved?.sidebarAutoClearNoticeHours === null
          ? null
          : isSidebarAutoClearNoticeHours(saved?.sidebarAutoClearNoticeHours)
            ? saved.sidebarAutoClearNoticeHours
            : defaults.sidebarAutoClearNoticeHours,
      secondarySidebarWidth:
        Number.isFinite(saved?.secondarySidebarWidth) &&
        saved.secondarySidebarWidth > 0
          ? saved.secondarySidebarWidth
          : defaults.secondarySidebarWidth,
      maxWorkspaceTabs:
        saved?.maxWorkspaceTabs === null
          ? null
          : isWorkspaceTabLimit(saved?.maxWorkspaceTabs)
            ? saved.maxWorkspaceTabs
            : defaults.maxWorkspaceTabs,
      shortcutOverrides,
      shortcutWhenOverrides,
      hiddenWorkspaceTools: Array.isArray(saved?.hiddenWorkspaceTools)
        ? toolbarTools.filter((tool) =>
            saved.hiddenWorkspaceTools.includes(tool),
          )
        : defaults.hiddenWorkspaceTools,
      pinnedToolbarPluginViews: Array.isArray(saved?.pinnedToolbarPluginViews)
        ? Array.from(
            new Set(
              (saved.pinnedToolbarPluginViews as unknown[]).filter(
                (v): v is string => typeof v === "string" && v.length > 0,
              ),
            ),
          )
        : defaults.pinnedToolbarPluginViews,
      pluginViewOrder: Array.isArray(saved?.pluginViewOrder)
        ? Array.from(
            new Set(
              (saved.pluginViewOrder as unknown[]).filter(
                (v): v is string => typeof v === "string" && v.length > 0,
              ),
            ),
          )
        : defaults.pluginViewOrder,
      unpinnedPluginViews: Array.isArray(saved?.unpinnedPluginViews)
        ? Array.from(
            new Set(
              (saved.unpinnedPluginViews as unknown[]).filter(
                (v): v is string => typeof v === "string" && v.length > 0,
              ),
            ),
          )
        : defaults.unpinnedPluginViews,
      browserProfiles: sanitizeUserBrowserProfiles(saved?.browserProfiles),
      browserDefaultProfileId: resolveDefaultBrowserProfileId(
        sanitizeUserBrowserProfiles(saved?.browserProfiles),
        typeof saved?.browserDefaultProfileId === "string"
          ? saved.browserDefaultProfileId
          : undefined,
      ),
    };
  } catch {
    return defaults;
  }
}

const PreferencesContext = createContext<{
  preferences: Preferences;
  updatePreferences: (patch: Partial<Preferences>) => void;
} | null>(null);

export function PreferencesProvider({ children }: { children: ReactNode }) {
  const [preferences, setPreferences] = useState(readPreferences);
  useEffect(() => {
    document.documentElement.style.setProperty(
      "--chat-font-size",
      `${preferences.chatFontSize}px`,
    );
    document.documentElement.style.setProperty(
      "--chat-content-width",
      resolveChatContentWidth(preferences.chatWidth, preferences.chatFontSize),
    );
  }, [preferences.chatFontSize, preferences.chatWidth]);

  useEffect(() => {
    const sync = (event: StorageEvent) => {
      if (
        event.storageArea === localStorage &&
        (event.key === storageKey || event.key === null)
      )
        setPreferences(readPreferences());
    };
    window.addEventListener("storage", sync);
    return () => window.removeEventListener("storage", sync);
  }, []);

  const updatePreferences = useCallback((patch: Partial<Preferences>) => {
    setPreferences((current) => {
      const next = { ...current, ...patch };
      // Persist before updating the UI so a failed write cannot appear saved.
      localStorage.setItem(storageKey, JSON.stringify(next));
      return next;
    });
  }, []);

  const contextValue = useMemo(
    () => ({ preferences, updatePreferences }),
    [preferences, updatePreferences],
  );

  return (
    <PreferencesContext value={contextValue}>
      {children}
    </PreferencesContext>
  );
}

export function usePreferences() {
  const context = useContext(PreferencesContext);
  if (!context) throw new Error("PreferencesProvider is missing");
  return context;
}

export function useComposerShortcuts() {
  const { preferences } = usePreferences();
  const modifier = isMac ? "⌘" : "Ctrl";
  const modified = preferences.sendShortcut === "mod-enter";
  return {
    modified,
    send: modified ? `${modifier} + Enter` : "Enter",
    alternate: `${modifier} + ${modified ? "Shift + " : ""}Enter`,
    newline: modified ? "Enter / Shift + Enter" : "Shift + Enter",
    followUp: {
      primary: preferences.followUpBehavior,
      alternate: preferences.followUpBehavior === "queue" ? "steer" : "queue",
    },
  } as const;
}
