import type { AutomationEnvironment, MCPServer } from "@/api/types.gen";
import {
  CHROME_DEVTOOLS_MCP_ID,
  CHROME_REMOTE_DEBUGGING_URL,
  CUA_DRIVER_MCP_ID,
  cuaExistingProfileEnabled,
} from "../plugins/mcpPresets.ts";

export type ReadinessItemStatus = "ok" | "pending" | "waiting" | "error";

export type ReadinessItemId =
  | "chrome_tcc"
  | "chrome_remote_debugging"
  | "cua_accessibility"
  | "cua_screen_recording"
  | "cua_direct_capture";

export interface ReadinessItem {
  id: ReadinessItemId;
  status: ReadinessItemStatus;
  targetLabel?: string;
  targetIsDev?: boolean;
  port?: number;
  errorDetail?: string;
}

export interface ChromeReadinessModel {
  tcc: ReadinessItem | null;
  remoteDebugging: ReadinessItem;
  mcpConnected: boolean;
  blocked: boolean;
  allReady: boolean;
  readyCount: number;
  totalCount: number;
}

export interface CuaReadinessModel {
  driverAvailable: boolean;
  mcpConnected: boolean;
  macApp: string;
  macPermissions: ReadinessItem[];
  macPermissionsReadyCount: number;
  macPermissionsAllOk: boolean;
  macPermissionsError?: string;
  existingProfileEnabled: boolean;
  blocked: boolean;
  allReady: boolean;
  readyCount: number;
  totalCount: number;
}

export interface AutomationReadinessModel {
  chrome: ChromeReadinessModel | null;
  cua: CuaReadinessModel | null;
  /** Total count of required readiness checks across active capabilities. */
  totalCount: number;
  /** Count of passing required readiness checks across active capabilities. */
  readyCount: number;
  /** Count of non-passing required readiness checks across active capabilities. */
  requiredPendingCount: number;
  /** True when at least one capability is active and all required checks pass. */
  allReady: boolean;
  chromeBlocked: boolean;
  cuaBlocked: boolean;
}

export function isCuaDirectCaptureRequired(status?: string): boolean {
  return Boolean(status && status !== "unavailable");
}

export function isCuaDirectCaptureReady(status?: string): boolean {
  return !status || status === "ready" || status === "unavailable";
}

export function buildAutomationReadiness(
  servers: readonly MCPServer[] | undefined,
  env: AutomationEnvironment | undefined,
  options?: {
    chromeGuideActive?: boolean;
    cuaGuideActive?: boolean;
  },
): AutomationReadinessModel {
  const chromeServer = servers?.find((s) => s.id === CHROME_DEVTOOLS_MCP_ID);
  const cuaServer = servers?.find((s) => s.id === CUA_DRIVER_MCP_ID);
  const chromeActive =
    chromeServer?.enabled === true || options?.chromeGuideActive === true;
  const cuaActive =
    cuaServer?.enabled === true || options?.cuaGuideActive === true;

  const isMac = env?.os === "darwin";
  const cuaInstalled = env?.cuaDriverAvailable === true;
  const chromeCheck = env?.chrome;
  const cuaPerms = env?.cuaPermissions;
  const macHostApp = env?.macHostApp?.trim() ?? "";
  const macHostAppIsDev = Boolean(env?.macHostAppIsDev);

  let chrome: ChromeReadinessModel | null = null;
  if (chromeActive) {
    const probeOk = chromeServer?.probe?.ok === true;
    const probeMacPermErr =
      chromeServer?.probe?.ok === false &&
      chromeServer.probe.errorCode === "chrome_macos_permission";
    const probeDebugOffErr =
      chromeServer?.probe?.ok === false &&
      chromeServer.probe.errorCode === "chrome_remote_debugging_off";

    let tcc: ReadinessItem | null = null;
    if (isMac && (chromeCheck || probeMacPermErr)) {
      const tccStatus: ReadinessItemStatus =
        chromeCheck?.status === "macos_permission" || probeMacPermErr
          ? "pending"
          : chromeCheck?.status === "error"
            ? "error"
            : "ok";
      tcc = {
        id: "chrome_tcc",
        status: tccStatus,
        targetLabel: macHostApp,
        targetIsDev: macHostAppIsDev,
        errorDetail:
          tccStatus === "error" ? chromeCheck?.message : undefined,
      };
    }

    const debugStatus: ReadinessItemStatus =
      tcc?.status === "pending"
        ? "waiting"
        : chromeCheck?.status === "ready" || (!chromeCheck && probeOk)
          ? "ok"
          : chromeCheck?.status === "remote_debugging_off" || probeDebugOffErr
            ? "pending"
            : chromeCheck?.status === "error"
              ? "error"
              : "pending";

    const remoteDebugging: ReadinessItem = {
      id: "chrome_remote_debugging",
      status: debugStatus,
      targetLabel: CHROME_REMOTE_DEBUGGING_URL,
      port: chromeCheck?.port,
      errorDetail:
        debugStatus === "error" ? chromeCheck?.message : undefined,
    };

    const items: ReadinessItem[] = [
      ...(tcc ? [tcc] : []),
      remoteDebugging,
    ];
    const readyChecks = items.filter((item) => item.status === "ok").length;
    const blocked = items.some((item) => item.status !== "ok");

    chrome = {
      tcc,
      remoteDebugging,
      mcpConnected: probeOk,
      blocked,
      allReady: !blocked && probeOk,
      readyCount: readyChecks + (probeOk ? 1 : 0),
      totalCount: items.length + 1,
    };
  }

  let cua: CuaReadinessModel | null = null;
  if (cuaActive) {
    const probeOk = cuaServer?.probe?.ok === true;
    const macApp = cuaPerms?.responsibleApp?.trim() || "CuaDriver";
    const macPermissions: ReadinessItem[] = [];
    let macPermissionsError: string | undefined;

    if (isMac) {
      if (!cuaInstalled) {
        macPermissions.push(
          {
            id: "cua_accessibility",
            status: "waiting",
            targetLabel: macApp,
          },
          {
            id: "cua_screen_recording",
            status: "waiting",
            targetLabel: macApp,
          },
          {
            id: "cua_direct_capture",
            status: "waiting",
            targetLabel: macApp,
          },
        );
      } else if (cuaPerms?.status === "ok") {
        macPermissions.push(
          {
            id: "cua_accessibility",
            status: cuaPerms.accessibility ? "ok" : "pending",
            targetLabel: macApp,
          },
          {
            id: "cua_screen_recording",
            status: cuaPerms.screenRecording ? "ok" : "pending",
            targetLabel: macApp,
          },
        );
        if (isCuaDirectCaptureRequired(cuaPerms.directCaptureStatus)) {
          const dcStatus: ReadinessItemStatus =
            cuaPerms.directCaptureStatus === "ready" && cuaPerms.screenRecording
              ? "ok"
              : !cuaPerms.screenRecording ||
                  cuaPerms.directCaptureStatus === "blocked_by_screen_recording"
                ? "waiting"
                : "pending";
          macPermissions.push({
            id: "cua_direct_capture",
            status: dcStatus,
            targetLabel: macApp,
          });
        }
      } else if (cuaPerms?.status === "error") {
        macPermissionsError = cuaPerms.message;
        macPermissions.push(
          {
            id: "cua_accessibility",
            status: "error",
            targetLabel: macApp,
            errorDetail: cuaPerms.message,
          },
          {
            id: "cua_screen_recording",
            status: "error",
            targetLabel: macApp,
            errorDetail: cuaPerms.message,
          },
        );
      }
    }

    const macPermissionsReadyCount = macPermissions.filter(
      (item) => item.status === "ok",
    ).length;
    const macPermissionsAllOk = macPermissions.every(
      (item) => item.status === "ok",
    );
    const driverStepReady = cuaInstalled && probeOk;
    const blocked = !cuaInstalled || !macPermissionsAllOk;

    cua = {
      driverAvailable: cuaInstalled,
      mcpConnected: probeOk,
      macApp,
      macPermissions,
      macPermissionsReadyCount,
      macPermissionsAllOk,
      macPermissionsError,
      existingProfileEnabled: cuaExistingProfileEnabled(cuaServer),
      blocked,
      allReady: driverStepReady && macPermissionsAllOk,
      readyCount: (driverStepReady ? 1 : 0) + macPermissionsReadyCount,
      totalCount: 1 + macPermissions.length,
    };
  }

  const totalCount = (chrome?.totalCount ?? 0) + (cua?.totalCount ?? 0);
  const readyCount = (chrome?.readyCount ?? 0) + (cua?.readyCount ?? 0);
  const requiredPendingCount = Math.max(0, totalCount - readyCount);

  return {
    chrome,
    cua,
    totalCount,
    readyCount,
    requiredPendingCount,
    allReady: totalCount > 0 && requiredPendingCount === 0,
    chromeBlocked: chrome ? !chrome.allReady : false,
    cuaBlocked: cua ? !cua.allReady : false,
  };
}
