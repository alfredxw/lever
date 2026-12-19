import type { DesktopStatus } from "./session.ts";

export type DesktopAccess = {
  admin: boolean;
  paired?: boolean;
  channel: boolean;
  readOnly: boolean;
};

function connectionBlocker(status: DesktopStatus, access: DesktopAccess) {
  if (status.mode === "off") return "off";
  if (status.busy) return "busy";
  if (!status.online) return "offline";
  if (access.paired === undefined) return "unknown";
  if (!access.paired) return "pair";
  if (!access.admin) return "admin";
  if (!access.channel) return "channel";
  return null;
}

function sharingState(status: DesktopStatus, readOnly: boolean) {
  if (status.locked) return "locked";
  if (!status.capture) return "capture";
  if (status.screens === 0) return "display";
  if (status.mode === "view") return "view";
  if (readOnly) return "readOnly";
  return status.input ? "control" : "input";
}

// Sign-in doesn't depend on screen recording or input. The host deliberately
// skips the service probe during a session, so never label a busy service missing.
export function desktopSetup(status: DesktopStatus, access: DesktopAccess) {
  const blocker = connectionBlocker(status, access);
  const control = status.mode === "control";
  const login = control && status.system && !blocker && !access.readOnly;
  return {
    desktop: blocker ?? sharingState(status, access.readOnly),
    login: login ? (status.systemReady ? "detected" : "missing") : "off",
    lockWarning:
      control &&
      status.lockOnDisconnect &&
      !blocker &&
      !access.readOnly &&
      (!status.system || !status.systemReady),
  } as const;
}
