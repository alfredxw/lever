import { useEffect, useState } from "react";
import {
  currentWindow,
  events as desktopEvents,
  isDesktopApp,
  Tray,
  type NotificationTarget,
} from "@/api/desktop";

const NAV_CHANNEL = "lever:popout:nav";
const PRESENCE_CHANNEL = "lever:popout:presence";

type PopoutNavMessage = {
  type: "open-target";
  target: NotificationTarget;
};

type PresenceMessage =
  | { type: "query" }
  | { type: "announce"; senderId: string; key: string }
  | { type: "closed"; senderId: string };

const EMPTY_KEYS: ReadonlySet<string> = new Set();

export async function focusMainWindowTarget(
  target: NotificationTarget,
): Promise<void> {
  if (isDesktopApp()) {
    await Tray.openTarget(target);
    return;
  }
  if (typeof BroadcastChannel !== "undefined") {
    const channel = new BroadcastChannel(NAV_CHANNEL);
    try {
      channel.postMessage({ type: "open-target", target } satisfies PopoutNavMessage);
    } finally {
      channel.close();
    }
  }
  try {
    window.opener?.focus();
  } catch {
    // Ignore cross-context focus restrictions.
  }
}

export function subscribePopoutMainTargets(
  onTarget: (target: NotificationTarget) => void,
): () => void {
  if (isDesktopApp() || typeof BroadcastChannel === "undefined") {
    return () => {};
  }
  const channel = new BroadcastChannel(NAV_CHANNEL);
  const handle = (event: MessageEvent<PopoutNavMessage>) => {
    const data = event.data;
    if (!data || data.type !== "open-target" || !data.target) return;
    try {
      window.focus();
    } catch {
      // Non-fatal.
    }
    onTarget(data.target);
  };
  channel.addEventListener("message", handle);
  return () => {
    channel.removeEventListener("message", handle);
    channel.close();
  };
}

export function useOpenAuxiliaryKeys(enabled = true): ReadonlySet<string> {
  const [keys, setKeys] = useState<ReadonlySet<string>>(EMPTY_KEYS);

  useEffect(() => {
    if (!enabled) {
      setKeys(EMPTY_KEYS);
      return;
    }
    if (isDesktopApp()) {
      let live = true;
      const apply = (next: string[]) => {
        if (!live) return;
        setKeys(next.length ? new Set(next) : EMPTY_KEYS);
      };
      const unsubscribe = desktopEvents.leverAuxWindowsChanged.on(apply);
      void currentWindow
        .listAuxiliaryKeys()
        .then(apply)
        .catch(() => {});
      return () => {
        live = false;
        unsubscribe();
      };
    }

    if (typeof BroadcastChannel === "undefined") return;
    const bySender = new Map<string, string>();
    const publish = () => {
      const unique = new Set(bySender.values());
      setKeys(unique.size ? unique : EMPTY_KEYS);
    };
    const channel = new BroadcastChannel(PRESENCE_CHANNEL);
    const onMessage = (event: MessageEvent<PresenceMessage>) => {
      const msg = event.data;
      if (!msg || typeof msg !== "object") return;
      if (msg.type === "announce" && msg.senderId && msg.key) {
        if (bySender.get(msg.senderId) !== msg.key) {
          bySender.set(msg.senderId, msg.key);
          publish();
        }
      } else if (msg.type === "closed" && msg.senderId) {
        if (bySender.delete(msg.senderId)) publish();
      }
    };
    channel.addEventListener("message", onMessage);
    channel.postMessage({ type: "query" } satisfies PresenceMessage);
    return () => {
      channel.removeEventListener("message", onMessage);
      channel.close();
    };
  }, [enabled]);

  return keys;
}

export function useRegisterPopoutPresence(
  key: string | undefined,
  path?: string,
): void {
  useEffect(() => {
    if (!key) return;
    if (isDesktopApp()) {
      void currentWindow.updateAuxiliaryKey(key, path).catch(() => {});
      return;
    }
    if (typeof BroadcastChannel === "undefined") return;
    const senderId =
      typeof crypto !== "undefined" && typeof crypto.randomUUID === "function"
        ? crypto.randomUUID()
        : `${Date.now()}-${Math.random()}`;
    const channel = new BroadcastChannel(PRESENCE_CHANNEL);
    const announce = () => {
      channel.postMessage({
        type: "announce",
        senderId,
        key,
      } satisfies PresenceMessage);
    };
    const onMessage = (event: MessageEvent<PresenceMessage>) => {
      if (event.data?.type === "query") announce();
    };
    const onUnload = () => {
      channel.postMessage({ type: "closed", senderId } satisfies PresenceMessage);
    };
    channel.addEventListener("message", onMessage);
    window.addEventListener("beforeunload", onUnload);
    announce();
    return () => {
      window.removeEventListener("beforeunload", onUnload);
      channel.removeEventListener("message", onMessage);
      onUnload();
      channel.close();
    };
  }, [key, path]);
}
