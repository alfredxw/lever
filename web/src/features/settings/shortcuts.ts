import { useEffect, useEffectEvent } from "react";
import { isDesktopApp, desktopRuntime } from "@/api/desktop";
import {
  availableShortcutsForEnv,
  defaultShortcutForEnv,
  effectiveWhenExpression,
  effectiveWhenPreset,
  findShortcutConflictsForEnv,
  resolveBindingForEnv,
  resolveMatchingCommandForEnv,
  shortcutCatalog,
  shortcutGroupOrder,
  shortcutSpecMap,
  tabShortcuts,
  webMayInterceptShortcut,
  type ShortcutCommandSpec,
  type ShortcutContextTag,
  type ShortcutEnv,
  type ShortcutGroupId,
  type ShortcutOverrides,
  type ShortcutWhenOverrides,
  type WorkspaceShortcut,
} from "./shortcutCatalog";
import {
  isCustomWhenPreset,
  isPlainCtrlShortcut,
  whenPresets,
  type CustomWhenPreset,
  type ShortcutContext,
  type WhenPreset,
} from "./shortcutWhen";

export {
  isCustomWhenPreset,
  isPlainCtrlShortcut,
  shortcutCatalog,
  shortcutGroupOrder,
  shortcutSpecMap,
  tabShortcuts,
  whenPresets,
  type CustomWhenPreset,
  type ShortcutCommandSpec,
  type ShortcutContext,
  type ShortcutContextTag,
  type ShortcutGroupId,
  type ShortcutOverrides,
  type ShortcutWhenOverrides,
  type WhenPreset,
  type WorkspaceShortcut,
};

export const isDesktop = isDesktopApp();
export const isMac = isDesktop
  ? desktopRuntime().platform === "darwin"
  : navigator.platform.includes("Mac");

export const shortcutEnv: ShortcutEnv = { isDesktop, isMac };

const mod = isMac ? "meta" : "ctrl";
const shiftedMod = isMac ? "shift+meta" : "ctrl+shift";
const modifierOrder = ["ctrl", "alt", "shift", "meta"] as const;

export const availableShortcuts: WorkspaceShortcut[] =
  availableShortcutsForEnv(shortcutEnv);

export const fileSaveShortcut = `${mod}+s`;
export const fileFindShortcut = `${mod}+f`;
export const pasteAsTextShortcut = `${shiftedMod}+v`;
export const closeWindowShortcut = isMac ? `${shiftedMod}+w` : "alt+f4";
export const quitShortcut = "meta+q";

export function defaultShortcut(command: WorkspaceShortcut) {
  return defaultShortcutForEnv(command, shortcutEnv);
}

export function binding(
  overrides: ShortcutOverrides,
  command: WorkspaceShortcut,
  whenOverrides?: ShortcutWhenOverrides,
) {
  return resolveBindingForEnv(overrides, command, shortcutEnv, whenOverrides);
}

export function shortcutWhenPreset(
  whenOverrides: ShortcutWhenOverrides | undefined,
  command: WorkspaceShortcut,
): WhenPreset {
  return effectiveWhenPreset(whenOverrides, command);
}

export function shortcutWhen(
  command: WorkspaceShortcut,
  whenOverrides?: ShortcutWhenOverrides,
  presetOverride?: WhenPreset,
): string {
  return effectiveWhenExpression(command, whenOverrides, presetOverride);
}

export function shortcutConflicts(
  command: WorkspaceShortcut,
  shortcut: string,
  whenExpr: string,
  overrides: ShortcutOverrides,
  whenOverrides?: ShortcutWhenOverrides,
) {
  return findShortcutConflictsForEnv(
    command,
    shortcut,
    whenExpr,
    overrides,
    whenOverrides,
    shortcutEnv,
  );
}

export function matchShortcutCommand(
  shortcut: string,
  overrides: ShortcutOverrides,
  whenOverrides: ShortcutWhenOverrides | undefined,
  ctx: ShortcutContext,
) {
  return resolveMatchingCommandForEnv(
    shortcut,
    overrides,
    whenOverrides,
    ctx,
    shortcutEnv,
  );
}

export function webInterceptWarning(shortcut: string | undefined): boolean {
  return webMayInterceptShortcut(shortcut, shortcutEnv);
}

export function readDomFocusContext(
  target: EventTarget | null,
): Pick<
  ShortcutContext,
  | "terminalFocus"
  | "composerFocus"
  | "editorFocus"
  | "editableFocus"
  | "browserFocus"
> {
  const el =
    target instanceof Element
      ? target
      : document.activeElement instanceof Element
        ? document.activeElement
        : null;
  const terminalFocus = Boolean(el?.closest(".xterm"));
  const editorFocus = !terminalFocus && Boolean(el?.closest(".monaco-editor"));
  const composerFocus =
    !terminalFocus &&
    !editorFocus &&
    Boolean(
      el?.closest(".composer") &&
        el.closest('input, textarea, [contenteditable="true"], .ProseMirror'),
    );
  const browserFocus =
    !terminalFocus &&
    !editorFocus &&
    !composerFocus &&
    Boolean(
      el?.closest(
        ".browser-panel, .browser-frame, .hosted-browser-panel, .remote-preview-panel",
      ),
    );
  const editableFocus =
    !terminalFocus &&
    (editorFocus ||
      composerFocus ||
      Boolean(
        el?.closest(
          'input, textarea, [contenteditable="true"], .ProseMirror',
        ),
      ));
  return {
    terminalFocus,
    composerFocus,
    editorFocus,
    editableFocus,
    browserFocus,
  };
}

const modifierLabels: Record<string, string> = isMac
  ? { ctrl: "⌃", alt: "⌥", shift: "⇧", meta: "⌘" }
  : { ctrl: "Ctrl", alt: "Alt", shift: "Shift", meta: "Meta" };
const keyLabels: Record<string, string> = {
  pageup: "Page Up",
  pagedown: "Page Down",
  arrowleft: "←",
  arrowright: "→",
  arrowup: "↑",
  arrowdown: "↓",
};

export function formatShortcut(shortcut: string) {
  return shortcut
    .split("+")
    .map((key) => modifierLabels[key] ?? keyLabels[key] ?? key.toUpperCase())
    .join(isMac ? "" : " + ");
}

export function ariaShortcut(shortcut: string | undefined) {
  return shortcut
    ?.replace(/\bctrl\b/g, "Control")
    .replace(/\balt\b/g, "Alt")
    .replace(/\bshift\b/g, "Shift")
    .replace(/\bmeta\b/g, "Meta");
}

export function pressedShortcut(event: KeyboardEvent) {
  if (
    event.isComposing ||
    event.repeat ||
    event.getModifierState("AltGraph") ||
    !(event.metaKey || event.ctrlKey || event.altKey)
  )
    return;
  const modifiers = modifierOrder.filter((modifier) => event[`${modifier}Key`]);
  let key = event.key.toLowerCase();
  // Shift changes the produced character on layouts with braces above brackets.
  if (event.shiftKey && key === "{") key = "[";
  if (event.shiftKey && key === "}") key = "]";
  if (event.shiftKey && key === "+") key = "=";
  if (event.shiftKey && key === "|") key = "\\";
  if (isMac && event.altKey && !/^[a-z0-9]$/.test(key)) {
    const letter = /^(?:Key|Digit)([A-Z0-9])$/.exec(event.code);
    if (letter) key = letter[1].toLowerCase();
  }
  if (
    !/^[a-z0-9]$|^f(?:[1-9]|1[0-2])$/.test(key) &&
    !Object.hasOwn(keyLabels, key) &&
    !["[", "]", ",", ".", ";", "/", "'", "\\", "`", "=", "-"].includes(key)
  )
    return;
  return [...modifiers, key].join("+");
}

export function tabNumber(shortcut: string) {
  if (!shortcut.startsWith(`${mod}+`)) return;
  const key = shortcut.slice(mod.length + 1);
  if (/^[1-9]$/.test(key)) return Number(key);
}

export const tabNumberRange = `${formatShortcut(`${mod}+1`)}–${formatShortcut(`${mod}+9`)}`;

const previousTabDefault = defaultShortcutForEnv("previousTab", shortcutEnv)!;
const nextTabDefault = defaultShortcutForEnv("nextTab", shortcutEnv)!;

const reservedKeys = new Set([
  fileSaveShortcut,
  closeWindowShortcut,
  ...["a", "c", "v", "x", "z", "y", "r", "0", "-", "="].map(
    (key) => `${mod}+${key}`,
  ),
  `${shiftedMod}+z`,
  pasteAsTextShortcut,
  isMac ? "ctrl+meta+f" : "ctrl+shift+r",
  ...(isMac
    ? [
        quitShortcut,
        "meta+h",
        "alt+meta+h",
        "meta+m",
        "alt+meta+i",
        "shift+meta+r",
      ]
    : []),
  ...(isDesktop
    ? []
    : ["w", "n", "t", "l", "p", "o"].map((key) => `${mod}+${key}`)),
  ...(isDesktop
    ? []
    : [`${shiftedMod}+t`, previousTabDefault, nextTabDefault]),
]);

export function reservedShortcut(
  shortcut: string,
  command: WorkspaceShortcut,
) {
  return (
    !!tabNumber(shortcut) ||
    reservedKeys.has(shortcut) ||
    (shortcut === fileFindShortcut && command !== "find")
  );
}

export function isModalDialogOpen() {
  return Boolean(
    document.querySelector(
      ':is([role="dialog"], [role="alertdialog"])[data-state="open"]',
    ),
  );
}

export function isCommandPaletteOpen() {
  return Boolean(
    document.querySelector('[data-workspace-search="open"][data-state="open"]'),
  );
}

export function useShortcutListener(
  run: (shortcut: string, event: KeyboardEvent) => boolean | void,
  enabled = true,
  options?: { allowWhenPaletteOpen?: boolean },
) {
  const dispatch = useEffectEvent(run);
  const allowWhenPaletteOpen = options?.allowWhenPaletteOpen === true;
  useEffect(() => {
    if (!enabled) return;
    function onKeyDown(event: KeyboardEvent) {
      // A capturing shortcut must not consume half of a remote key chord.
      if (event.target instanceof Element && event.target.closest("[data-remote-keyboard]")) return;
      const shortcut = pressedShortcut(event);
      if (!shortcut || event.defaultPrevented) return;
      const openDialog = document.querySelector(
        ':is([role="dialog"], [role="alertdialog"])[data-state="open"]',
      );
      if (openDialog) {
        const onlyPalette =
          allowWhenPaletteOpen &&
          openDialog.getAttribute("data-workspace-search") === "open" &&
          document.querySelectorAll(
            ':is([role="dialog"], [role="alertdialog"])[data-state="open"]',
          ).length === 1;
        if (!onlyPalette) return;
      } else if (
        event.target instanceof Element &&
        event.target.closest(
          '[role="menu"]:not([data-state="closed"]), [role="listbox"]:not([data-state="closed"])',
        )
      ) {
        return;
      }
      if (dispatch(shortcut, event)) {
        event.preventDefault();
        event.stopPropagation();
      }
    }
    window.addEventListener("keydown", onKeyDown, true);
    return () => window.removeEventListener("keydown", onKeyDown, true);
  }, [enabled, allowWhenPaletteOpen]);
}
