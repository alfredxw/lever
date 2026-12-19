import {
  BrowserWindow,
  Menu,
  webContents,
  type Input,
  type MenuItemConstructorOptions,
  type WebContents,
} from "electron";
import { nativeText } from "./locale";

export type ZoomAction = "in" | "out" | "reset";

export interface ViewShortcutHandlers {
  onReload: (target: WebContents, ignoreCache: boolean) => void;
  onZoom: (target: WebContents, action: ZoomAction) => void;
  onToggleDevTools: (target: WebContents) => void;
}

function resolveFocusedTarget(): WebContents | null {
  const focused = webContents.getFocusedWebContents();
  if (focused && !focused.isDestroyed()) return focused;
  const win = BrowserWindow.getFocusedWindow();
  if (win && !win.isDestroyed() && !win.webContents.isDestroyed()) {
    return win.webContents;
  }
  return null;
}

export function attachNonDarwinShortcuts(
  wc: WebContents,
  handlers: ViewShortcutHandlers,
  remoteKeyboard?: () => boolean,
): void {
  if (process.platform === "darwin") return;
  wc.on("before-input-event", (event, input: Input) => {
    if (input.type !== "keyDown" || wc.isDestroyed() || remoteKeyboard?.()) return;
    const ctrlOnly = input.control && !input.alt && !input.meta;
    const key = input.key.toLowerCase();

    if (input.key === "F11" && !input.control && !input.alt && !input.meta) {
      const win = BrowserWindow.fromWebContents(wc);
      if (win && !win.isDestroyed()) {
        event.preventDefault();
        win.setFullScreen(!win.isFullScreen());
      }
      return;
    }
    if (input.key === "F5" && !input.alt && !input.meta) {
      event.preventDefault();
      handlers.onReload(wc, input.control || input.shift);
      return;
    }
    if (ctrlOnly && key === "r") {
      event.preventDefault();
      handlers.onReload(wc, input.shift);
      return;
    }
    if (
      (input.key === "F12" && !input.control && !input.alt && !input.meta) ||
      (ctrlOnly && input.shift && key === "i")
    ) {
      event.preventDefault();
      handlers.onToggleDevTools(wc);
      return;
    }
    if (ctrlOnly && !input.shift && (input.key === "=" || input.key === "+")) {
      event.preventDefault();
      handlers.onZoom(wc, "in");
      return;
    }
    if (ctrlOnly && input.key === "+") {
      event.preventDefault();
      handlers.onZoom(wc, "in");
      return;
    }
    if (ctrlOnly && !input.shift && input.key === "-") {
      event.preventDefault();
      handlers.onZoom(wc, "out");
      return;
    }
    if (ctrlOnly && !input.shift && input.key === "0") {
      event.preventDefault();
      handlers.onZoom(wc, "reset");
    }
  });
}

export function applyAppMenu(opts: {
  locale: string;
  onCheckForUpdates: () => void;
  viewShortcuts: ViewShortcutHandlers;
}): void {
  if (process.platform !== "darwin") {
    Menu.setApplicationMenu(null);
    return;
  }
  const text = nativeText(opts.locale, process.platform);
  const { viewShortcuts } = opts;

  const template: MenuItemConstructorOptions[] = [
    {
      label: "Lever",
      submenu: [
        { role: "about", label: text.menuAbout },
        {
          label: text.checkForUpdates,
          click: () => opts.onCheckForUpdates(),
        },
        { type: "separator" },
        { role: "services", label: text.menuServices },
        { type: "separator" },
        { role: "hide", label: text.menuHide },
        { role: "hideOthers", label: text.menuHideOthers },
        { role: "unhide", label: text.menuShowAll },
        { type: "separator" },
        { role: "quit", label: text.menuQuit },
      ],
    },
    {
      label: text.menuFile,
      submenu: [
        {
          role: "close",
          label: text.menuCloseWindow,
          accelerator: "Cmd+Shift+W",
        },
      ],
    },
    {
      label: text.menuEdit,
      submenu: [
        { role: "undo", label: text.menuUndo },
        { role: "redo", label: text.menuRedo },
        { type: "separator" },
        { role: "cut", label: text.menuCut },
        { role: "copy", label: text.menuCopy },
        { role: "paste", label: text.menuPaste },
        { role: "delete", label: text.menuDelete },
        { role: "selectAll", label: text.menuSelectAll },
      ],
    },
    {
      label: text.menuView,
      submenu: [
        {
          label: text.menuReload,
          accelerator: "Cmd+R",
          click: () => {
            const target = resolveFocusedTarget();
            if (target) viewShortcuts.onReload(target, false);
          },
        },
        {
          label: text.menuForceReload,
          accelerator: "Cmd+Shift+R",
          click: () => {
            const target = resolveFocusedTarget();
            if (target) viewShortcuts.onReload(target, true);
          },
        },
        {
          label: text.menuDevTools,
          accelerator: "Alt+Cmd+I",
          click: () => {
            const target = resolveFocusedTarget();
            if (target) viewShortcuts.onToggleDevTools(target);
          },
        },
        { type: "separator" },
        {
          label: text.menuResetZoom,
          accelerator: "Cmd+0",
          click: () => {
            const target = resolveFocusedTarget();
            if (target) viewShortcuts.onZoom(target, "reset");
          },
        },
        {
          label: text.menuZoomIn,
          accelerator: "Cmd+Plus",
          click: () => {
            const target = resolveFocusedTarget();
            if (target) viewShortcuts.onZoom(target, "in");
          },
        },
        {
          label: text.menuZoomOut,
          accelerator: "Cmd+-",
          click: () => {
            const target = resolveFocusedTarget();
            if (target) viewShortcuts.onZoom(target, "out");
          },
        },
        { type: "separator" },
        { role: "togglefullscreen", label: text.menuFullScreen },
      ],
    },
    {
      label: text.menuWindow,
      role: "windowMenu",
      submenu: [
        { role: "minimize", label: text.menuMinimize },
        { role: "zoom", label: text.menuZoom },
        { type: "separator" },
        { role: "front", label: text.menuBringAllToFront },
      ],
    },
  ];
  Menu.setApplicationMenu(Menu.buildFromTemplate(template));
}
