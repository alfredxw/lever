import { BrowserWindow, ipcMain, shell, type WebContents } from "electron";
import {
  ALLOWED_METHODS,
  IPC_INVOKE_CHANNEL,
  type BrowserClearScope,
  type BrowserImportInput,
  type BrowserImportSourceId,
  type BrowserViewport,
  type ContextMenuItem,
  type NotificationInlineApproval,
  type NotificationTarget,
  type TrayAttentionSnapshot,
  type TrayPreferences,
  type UpdatePreferences,
} from "../shared/contract";
import { isTrustedOriginURL, macAppBundlePath } from "../shared/validation";
import type { AuxiliaryWindowManager } from "./auxWindows";
import type { BrowserService } from "./browser";
import type { DialogsService } from "./dialogs";
import type { NotificationsService } from "./notifications";
import type { TrayService } from "./tray";
import type { UpdatesService } from "./updater";

export interface IpcHandlersDeps {
  getTrustedOrigin: () => string;
  isTrustedSender: (sender: WebContents) => boolean;
  setLanguage: (language: string) => void;
  setWindowButtonsTheme: (sender: WebContents, dark: boolean) => void;
  dialogs: DialogsService;
  notifications: NotificationsService;
  browser: BrowserService;
  updates: UpdatesService;
  tray: TrayService;
  auxWindows: AuxiliaryWindowManager;
}

export function registerDesktopIpc(deps: IpcHandlersDeps): void {
  ipcMain.removeHandler(IPC_INVOKE_CHANNEL);
  ipcMain.handle(
    IPC_INVOKE_CHANNEL,
    async (event, method: unknown, rawArgs: unknown) => {
      if (typeof method !== "string" || !ALLOWED_METHODS.has(method)) {
        throw new Error(`Disallowed desktop IPC method: ${String(method)}`);
      }
      if (!deps.isTrustedSender(event.sender)) {
        throw new Error("Untrusted desktop IPC sender");
      }
      const frame = event.senderFrame;
      if (
        !frame ||
        frame !== event.sender.mainFrame ||
        !isTrustedOriginURL(frame.url, deps.getTrustedOrigin())
      ) {
        throw new Error(
          `Untrusted desktop IPC origin: ${frame?.url ?? "<missing>"}`,
        );
      }
      const args = Array.isArray(rawArgs) ? rawArgs : [];

      switch (method) {
        case "Window.ListAuxiliaryKeys":
          return deps.auxWindows.listKeys();
        case "Window.OpenAuxiliary":
          deps.auxWindows.open(args[0]);
          return undefined;
        case "Window.SetAlwaysOnTop":
          return deps.auxWindows.setAlwaysOnTop(event.sender, Boolean(args[0]));
        case "Window.ToggleFullScreen": {
          const win = BrowserWindow.fromWebContents(event.sender);
          if (win && !win.isDestroyed()) {
            win.setFullScreen(!win.isFullScreen());
          }
          return undefined;
        }
        case "Window.UpdateAuxiliaryKey":
          deps.auxWindows.updateKey(
            event.sender,
            args[0],
            typeof args[1] === "string" ? args[1] : undefined,
          );
          return undefined;
        case "Appearance.SetLanguage":
          deps.setLanguage(String(args[0] ?? ""));
          return undefined;
        case "Appearance.SetWindowButtonsTheme":
          deps.setWindowButtonsTheme(event.sender, Boolean(args[0]));
          return undefined;

        case "Dialogs.NotePDF":
          return deps.dialogs.notePDF(event.sender);
        case "Dialogs.OpenDirectory":
          return deps.dialogs.openDirectory(String(args[0] ?? ""));
        case "Dialogs.OpenPath":
          return deps.dialogs.openPath(String(args[0] ?? ""));
        case "Dialogs.OpenPreviewInBrowser":
          return deps.dialogs.openPreviewInBrowser(
            String(args[0] ?? ""),
            String(args[1] ?? ""),
          );
        case "Dialogs.PickDirectories":
          return deps.dialogs.pickDirectories(
            event.sender,
            String(args[0] ?? ""),
            Boolean(args[1]),
          );
        case "Dialogs.ReadClipboardText":
          return deps.dialogs.readClipboardText();
        case "Dialogs.ShowAbout":
          deps.dialogs.showAbout();
          return undefined;
        case "Dialogs.ShowContextMenu":
          return deps.dialogs.showContextMenu(
            event.sender,
            (args[0] as ContextMenuItem[]) ?? [],
            Number(args[1]),
            Number(args[2]),
          );
        case "Dialogs.OpenSharingSettings":
          if (process.platform === "darwin")
            return shell.openExternal("x-apple.systempreferences:com.apple.Sharing-Settings.extension");
          if (process.platform === "win32")
            return shell.openExternal("ms-settings:remotedesktop");
          throw new Error("Unsupported platform");
        case "Dialogs.MacAppBundlePath":
          return process.platform === "darwin" ? macAppBundlePath(process.execPath) : null;
        case "Dialogs.ShowItemInFolder":
          deps.dialogs.showItemInFolder(String(args[0] ?? ""));
          return undefined;
        case "Dialogs.WriteClipboard":
          deps.dialogs.writeClipboard(
            String(args[0] ?? ""),
            String(args[1] ?? ""),
          );
          return undefined;

        case "Notifications.Dismiss":
          deps.notifications.dismiss(String(args[0] ?? ""));
          return undefined;
        case "Notifications.Show":
          deps.notifications.show(
            event.sender,
            String(args[0] ?? ""),
            (args[1] as NotificationTarget) ?? {},
            String(args[2] ?? ""),
            String(args[3] ?? ""),
            args[4] && typeof args[4] === "object"
              ? (args[4] as NotificationInlineApproval)
              : undefined,
          );
          return undefined;
        case "Notifications.Supported":
          return deps.notifications.supported();
        case "Notifications.TakeClick":
          return deps.notifications.takeClick();

        case "Browser.Open":
          return deps.browser.open(
            String(args[0] ?? ""),
            String(args[1] ?? ""),
            String(args[2] ?? ""),
            typeof args[3] === "string" && args[3] ? args[3] : undefined,
          );
        case "Browser.Close":
          deps.browser.close(String(args[0] ?? ""));
          return undefined;
        case "Browser.ClearProfileData":
          return deps.browser.clearProfileData(
            String(args[0] ?? ""),
            String(args[1] ?? "") as BrowserClearScope,
          );
        case "Browser.ListImportSources":
          return deps.browser.listImportSources();
        case "Browser.ListImportDomains":
          return deps.browser.listImportDomains(
            String(args[0] ?? "") as BrowserImportSourceId,
            String(args[1] ?? ""),
          );
        case "Browser.ImportCookies": {
          const raw =
            args[0] && typeof args[0] === "object"
              ? (args[0] as Record<string, unknown>)
              : {};
          const domains = Array.isArray(raw.domains)
            ? raw.domains.filter((item): item is string => typeof item === "string")
            : undefined;
          const input: BrowserImportInput = {
            sourceId: String(raw.sourceId ?? "") as BrowserImportSourceId,
            sourceProfileDirectory: String(raw.sourceProfileDirectory ?? ""),
            targetProfileId: String(raw.targetProfileId ?? ""),
            ...(domains ? { domains } : {}),
          };
          return deps.browser.importCookies(input);
        }
        case "Browser.Place":
          deps.browser.place(
            String(args[0] ?? ""),
            (args[1] as BrowserViewport) ?? { x: 0, y: 0, width: 0, height: 0 },
          );
          return undefined;
        case "Browser.Command":
          return deps.browser.command(
            String(args[0] ?? ""),
            String(args[1] ?? ""),
            String(args[2] ?? ""),
          );
        case "Browser.Screenshot":
          return deps.browser.screenshot(String(args[0] ?? ""));
        case "Browser.Pick":
          return deps.browser.pick(String(args[0] ?? ""));
        case "Browser.CancelPick":
          deps.browser.cancelPick(String(args[0] ?? ""));
          return undefined;

        case "Updates.State":
          return deps.updates.state();
        case "Updates.Check":
          return deps.updates.check();
        case "Updates.Download":
          return deps.updates.download();
        case "Updates.CancelDownload":
          return deps.updates.cancelDownload();
        case "Updates.SkipVersion":
          return deps.updates.skipVersion(String(args[0] ?? ""));
        case "Updates.SetPreferences":
          return deps.updates.setPreferences(
            (args[0] as UpdatePreferences) ?? {
              automaticChecks: true,
              automaticDownloads: false,
              prereleases: false,
            },
          );
        case "Updates.RestartToUpdate":
          return deps.updates.restartToUpdate();
        case "Updates.TakeOpenRequest":
          return deps.updates.takeOpenRequest();

        case "Tray.State":
          return deps.tray.state();
        case "Tray.GetSnapshot":
          return deps.tray.getSnapshot();
        case "Tray.PublishSnapshot":
          deps.tray.publishSnapshot(args[0] as TrayAttentionSnapshot);
          return undefined;
        case "Tray.SetPreferences":
          return deps.tray.setPreferences(args[0] as TrayPreferences);
        case "Tray.SetOpenAtLogin":
          return deps.tray.setOpenAtLogin(Boolean(args[0]));
        case "Tray.SetKeepAwake":
          return deps.tray.setKeepAwake(Boolean(args[0]));
        case "Tray.SetDesktopNotifications":
          deps.tray.setDesktopNotifications(Boolean(args[0]));
          return undefined;
        case "Tray.ShowMainWindow":
          deps.tray.showMainWindow();
          return undefined;
        case "Tray.TogglePanel":
          deps.tray.togglePanel();
          return undefined;
        case "Tray.HidePanel":
          deps.tray.hidePanel();
          return undefined;
        case "Tray.OpenTarget":
          deps.tray.openTarget((args[0] as NotificationTarget) ?? {});
          return undefined;
        case "Tray.Quit":
          deps.tray.quit();
          return undefined;

        default:
          throw new Error(`Unhandled desktop IPC method: ${method}`);
      }
    },
  );
}
