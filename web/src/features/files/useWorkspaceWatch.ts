import { useEffect, useRef } from "react";
import { useHost } from "@/api/hostContext";
import { workspaceWatchSpec } from "@/api/peerTransport";
import { subscribeChannel } from "@/api/realtime";
import {
  FOCUS_REVALIDATE_DEBOUNCE_MS,
  type WorkspaceChangeEvent,
} from "./workspaceWatchModel";

export {
  classifyWorkspaceChangeEvent,
  createMinGapThrottle,
  FOCUS_REVALIDATE_DEBOUNCE_MS,
  GIT_WATCH_MIN_GAP_MS,
  REMOVED_FILE_RECHECK_MS,
  runOrDeferTreeInvalidation,
  setFileTreeEditing,
  type ThrottledAction,
  type WorkspaceChangeClassification,
  type WorkspaceChangeEvent,
} from "./workspaceWatchModel";

export function useWorkspaceWatch(options: {
  agentId?: string;
  sessionId?: string;
  workingCopyId?: string;
  enabled: boolean;
  onEvent: (event: WorkspaceChangeEvent) => void;
  onFocusRevalidate?: (degraded: boolean) => void;
}) {
  const host = useHost();
  const { agentId, sessionId, workingCopyId, enabled } = options;
  const onEventRef = useRef(options.onEvent);
  const onFocusRef = useRef(options.onFocusRevalidate);
  onEventRef.current = options.onEvent;
  onFocusRef.current = options.onFocusRevalidate;

  const canWatch = Boolean(
    enabled &&
      agentId &&
      host.capabilities.online &&
      host.capabilities.files,
  );
  const spec = agentId
    ? workspaceWatchSpec(agentId, sessionId, workingCopyId)
    : "";
  const rt = host.realtimeConfig();
  const wsPath = rt.wsPath;
  const channel = spec ? rt.workspaceChannel(spec) : "";

  useEffect(() => {
    if (!canWatch || !channel) return;
    let degraded = false;
    let subscribedOnce = false;
    let focusTimer: ReturnType<typeof setTimeout> | undefined;

    const emitOverflowCatchup = () => {
      onEventRef.current({
        type: "workspace-changed",
        overflow: true,
        degraded,
        gitStatus: true,
        gitRefs: true,
      });
    };

    const unsubscribe = subscribeChannel<WorkspaceChangeEvent>(wsPath, channel, {
      onMessage: (ev) => {
        if (!ev || ev.type !== "workspace-changed") return;
        if (ev.degraded) degraded = true;
        onEventRef.current(ev);
      },
      onGap: () => {
        emitOverflowCatchup();
      },
      onSubscribed: () => {
        if (subscribedOnce) {
          emitOverflowCatchup();
        }
        subscribedOnce = true;
      },
    });

    const scheduleFocusRevalidate = () => {
      if (
        typeof document !== "undefined" &&
        document.visibilityState === "hidden"
      ) {
        return;
      }
      if (focusTimer !== undefined) clearTimeout(focusTimer);
      focusTimer = setTimeout(() => {
        focusTimer = undefined;
        onFocusRef.current?.(degraded);
      }, FOCUS_REVALIDATE_DEBOUNCE_MS);
    };

    if (typeof window !== "undefined") {
      window.addEventListener("focus", scheduleFocusRevalidate);
      document.addEventListener("visibilitychange", scheduleFocusRevalidate);
    }

    return () => {
      unsubscribe();
      if (focusTimer !== undefined) clearTimeout(focusTimer);
      if (typeof window !== "undefined") {
        window.removeEventListener("focus", scheduleFocusRevalidate);
        document.removeEventListener("visibilitychange", scheduleFocusRevalidate);
      }
    };
  }, [canWatch, wsPath, channel]);
}
