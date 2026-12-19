import { contextBridge, ipcRenderer, type IpcRendererEvent } from "electron";
import {
  ALLOWED_EVENTS,
  ALLOWED_METHODS,
  IPC_INVOKE_CHANNEL,
} from "../shared/contract";
import { stripIpcErrorPrefix } from "../shared/validation";

function readArg(prefix: string, fallback: string): string {
  const entry = process.argv.find((arg) => arg.startsWith(prefix));
  return entry ? entry.slice(prefix.length) : fallback;
}

const platform = process.platform;
const locale = readArg("--lever-locale=", "en-US");
const systemLocale = readArg("--lever-system-locale=", locale);
const version = readArg("--lever-version=", "");
const isPackaged = readArg("--lever-packaged=", "0") === "1";

// Only hand off app shortcuts while the trusted workbench has actually
// focused a remote input surface. Embedded websites have no such bridge.
let remoteKeyboard = false;
function updateKeyboard() {
  const active = document.hasFocus() && !!document.activeElement?.closest("[data-remote-keyboard]");
  if (remoteKeyboard === active) return;
  remoteKeyboard = active;
  ipcRenderer.send("desktop:remote-keyboard", active);
}
window.addEventListener("focus", updateKeyboard, true);
window.addEventListener("blur", updateKeyboard, true);

contextBridge.exposeInMainWorld("__leverDesktop", {
  platform,
  locale,
  systemLocale,
  version,
  isPackaged,
  invoke(method: string, ...args: unknown[]): Promise<unknown> {
    if (typeof method !== "string" || !ALLOWED_METHODS.has(method)) {
      return Promise.reject(new Error(`Unknown desktop IPC method: ${method}`));
    }
    return ipcRenderer
      .invoke(IPC_INVOKE_CHANNEL, method, args)
      .catch((err: unknown) => {
        if (err instanceof Error) {
          throw new Error(stripIpcErrorPrefix(err.message));
        }
        throw err;
      });
  },
  on(channel: string, listener: (payload: unknown) => void): () => void {
    if (
      typeof channel !== "string" ||
      !ALLOWED_EVENTS.has(channel) ||
      typeof listener !== "function"
    ) {
      return () => {};
    }
    const wrapped = (_event: IpcRendererEvent, payload: unknown) => {
      listener(payload);
    };
    ipcRenderer.on(channel, wrapped);
    return () => {
      ipcRenderer.removeListener(channel, wrapped);
    };
  },
});
