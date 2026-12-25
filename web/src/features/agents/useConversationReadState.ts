import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  LOCAL_HOST_ID,
  type HostId,
  type HostRegistry,
} from "@/api/hostContext";
import type { Conversation, Overview } from "@/api/types.gen";

export function isConversationUnread(
  conversation: Pick<
    Conversation,
    "unreadSequence" | "readSequence" | "manualUnreadSequence"
  >,
  localReadCursor = 0,
): boolean {
  const effectiveRead = Math.max(
    conversation.readSequence ?? 0,
    localReadCursor,
  );
  if (conversation.unreadSequence > effectiveRead) return true;
  const manual = conversation.manualUnreadSequence ?? 0;
  return manual > 0 && manual >= conversation.unreadSequence;
}

const EMPTY_CURSORS: Record<string, number> = {};
const DESKTOP_PRESENCE_HEARTBEAT_MS = 15_000;
const DESKTOP_IDLE_CHECK_MS = 2 * 60 * 1000;
const DESKTOP_ACTIVITY_THROTTLE_MS = 2_000;

export function loadSessionCursors(key: string): Record<string, number> {
  try {
    const value: unknown = JSON.parse(localStorage.getItem(key) ?? "{}");
    if (!value || typeof value !== "object" || Array.isArray(value)) return {};
    return Object.fromEntries(
      Object.entries(value).filter(
        ([, cursor]) => Number.isSafeInteger(cursor) && cursor >= 0,
      ),
    );
  } catch {
    return {};
  }
}

function readStorageKey(hostId: HostId): string {
  return hostId === LOCAL_HOST_ID
    ? "lever:read-sessions"
    : `lever:node:${hostId}:read-sessions`;
}

function saveHostCursors(hostId: HostId, cursors: Record<string, number>) {
  try {
    localStorage.setItem(readStorageKey(hostId), JSON.stringify(cursors));
  } catch {
    // Viewing a result still acknowledges it for this open window.
  }
}

export function useConversationReadState(
  registry: HostRegistry,
  onSessionsRead?: (hostId: HostId, ids: string[]) => void,
  getLocalOpenSessionIds?: () => ReadonlySet<string> | undefined,
) {
  const [cursorsByHost, setCursorsByHost] = useState<
    Map<HostId, Record<string, number>>
  >(() => {
    const map = new Map<HostId, Record<string, number>>();
    for (const host of registry.hosts) {
      map.set(host.id, loadSessionCursors(readStorageKey(host.id)));
    }
    return map;
  });
  const [legacyLocal] = useState<Record<string, number>>(() =>
    loadSessionCursors("lever:read-chats"),
  );
  const cursorsRef = useRef(cursorsByHost);
  cursorsRef.current = cursorsByHost;
  const registryRef = useRef(registry);
  registryRef.current = registry;
  const syncedRef = useRef<Map<HostId, Record<string, number>>>(new Map());
  const pendingManualUnreadRef = useRef<Map<HostId, Set<string>>>(new Map());
  const hadKnownStateRef = useRef<Map<HostId, boolean>>(new Map());
  const [hostMetaVersion, setHostMetaVersion] = useState(0);
  const onSessionsReadRef = useRef(onSessionsRead);
  onSessionsReadRef.current = onSessionsRead;
  const getLocalOpenSessionIdsRef = useRef(getLocalOpenSessionIds);
  getLocalOpenSessionIdsRef.current = getLocalOpenSessionIds;

  useEffect(() => {
    const unsubs = registry.hosts.map((host) =>
      host.subscribeMeta(() => setHostMetaVersion((v) => v + 1)),
    );
    return () => {
      for (const unsub of unsubs) unsub();
    };
  }, [registry.hosts]);

  // Ensure newly connected hosts have their persisted read cursors loaded.
  useEffect(() => {
    setCursorsByHost((current) => {
      let next = current;
      for (const host of registry.hosts) {
        if (!next.has(host.id)) {
          if (next === current) next = new Map(current);
          const loaded = loadSessionCursors(readStorageKey(host.id));
          next.set(host.id, loaded);
          hadKnownStateRef.current.set(
            host.id,
            Object.keys(loaded).length > 0 ||
              (host.id === LOCAL_HOST_ID &&
                Object.keys(legacyLocal).length > 0),
          );
        }
      }
      return next;
    });
  }, [registry.hosts, legacyLocal]);

  const pushReadMarks = useCallback(
    (
      hostId: HostId,
      items: { sessionId: string; sequence: number; force?: boolean }[],
    ) => {
      const host = registryRef.current.getHost(hostId);
      if (!host || !host.capabilities.online) return;
      let synced = syncedRef.current.get(hostId);
      if (!synced) {
        synced = {};
        syncedRef.current.set(hostId, synced);
      }
      const pending: { sessionId: string; sequence: number }[] = [];
      for (const item of items) {
        if (!item.force && item.sequence <= (synced[item.sessionId] ?? 0)) continue;
        synced[item.sessionId] = Math.max(synced[item.sessionId] ?? 0, item.sequence);
        pending.push({ sessionId: item.sessionId, sequence: item.sequence });
      }
      if (!pending.length) return;
      void host.api("/sessions/read", { items: pending }).catch(() => {
        const currentSynced = syncedRef.current.get(hostId);
        if (!currentSynced) return;
        for (const item of pending) {
          if (currentSynced[item.sessionId] === item.sequence) {
            delete currentSynced[item.sessionId];
          }
        }
      });
    },
    [],
  );

  // Reconcile server readSequence across all hosts in the registry.
  useEffect(() => {
    for (const host of registry.hosts) {
      const conversations = registry.overviews.get(host.id)?.data?.conversations;
      if (!conversations) continue;
      const hostCursors = cursorsRef.current.get(host.id) ?? EMPTY_CURSORS;
      const legacy = host.id === LOCAL_HOST_ID ? legacyLocal : EMPTY_CURSORS;
      if (!hadKnownStateRef.current.has(host.id)) {
        hadKnownStateRef.current.set(
          host.id,
          Object.keys(hostCursors).length > 0 || Object.keys(legacy).length > 0,
        );
      }
      const hadKnownState = hadKnownStateRef.current.get(host.id) ?? false;
      const newlyReadFromServer: string[] = [];
      let nextHostCursors = hostCursors;

      for (const item of conversations) {
        const prev =
          hostCursors[item.id] ??
          (hostCursors[item.id] === undefined ? (legacy[item.chatId] ?? 0) : 0);
        const merged = Math.max(prev, item.readSequence ?? 0);
        if (
          hadKnownState &&
          item.unreadSequence > 0 &&
          prev < item.unreadSequence &&
          merged >= item.unreadSequence
        ) {
          newlyReadFromServer.push(item.id);
        }
        if (merged > (nextHostCursors[item.id] ?? 0)) {
          if (nextHostCursors === hostCursors) {
            nextHostCursors = { ...hostCursors };
          }
          nextHostCursors[item.id] = merged;
        }
      }

      if (nextHostCursors !== hostCursors) {
        saveHostCursors(host.id, nextHostCursors);
        setCursorsByHost((current) => {
          const copy = new Map(current);
          copy.set(host.id, nextHostCursors);
          return copy;
        });
      }
      if (conversations.length > 0) {
        hadKnownStateRef.current.set(host.id, true);
      }
      if (newlyReadFromServer.length) {
        onSessionsReadRef.current?.(host.id, newlyReadFromServer);
      }

      let synced = syncedRef.current.get(host.id);
      if (!synced) {
        synced = {};
        syncedRef.current.set(host.id, synced);
      }
      const toSync: { sessionId: string; sequence: number }[] = [];
      for (const item of conversations) {
        const serverSeq = item.readSequence ?? 0;
        if (serverSeq > (synced[item.id] ?? 0)) {
          synced[item.id] = serverSeq;
        }
        const localSeq = nextHostCursors[item.id] ?? legacy[item.chatId] ?? 0;
        const target = Math.min(localSeq, item.unreadSequence);
        if (target > serverSeq && target > (synced[item.id] ?? 0)) {
          toSync.push({ sessionId: item.id, sequence: target });
        }
      }
      if (toSync.length) pushReadMarks(host.id, toSync);
    }
  }, [registry.hosts, registry.overviews, hostMetaVersion, legacyLocal, pushReadMarks]);

  const [windowFocused, setWindowFocused] = useState(
    () => document.visibilityState === "visible" && document.hasFocus(),
  );
  useEffect(() => {
    const update = () =>
      setWindowFocused(
        document.visibilityState === "visible" && document.hasFocus(),
      );
    document.addEventListener("visibilitychange", update);
    window.addEventListener("focus", update);
    window.addEventListener("blur", update);
    return () => {
      document.removeEventListener("visibilitychange", update);
      window.removeEventListener("focus", update);
      window.removeEventListener("blur", update);
    };
  }, []);

  // Desktop presence heartbeat stays continuously active whenever Desktop is open,
  // regardless of whether the user is viewing a local or remote Agent.
  const hasLocalDesktopHost = registry.localHost !== null;
  const [hostActive, setHostActive] = useState(true);
  const [localIdle, setLocalIdle] = useState(false);
  useEffect(() => {
    if (!hasLocalDesktopHost) {
      setHostActive(true);
      setLocalIdle(false);
      return;
    }
    let disposed = false;
    let hostActiveLatest = true;
    let lastWakeSyncAt = 0;
    let lastActivityResetAt = 0;
    let idleTimer: number | undefined;

    const reportPresence = (active: boolean, keepalive = false) => {
      if (!active && !disposed) {
        hostActiveLatest = false;
        setHostActive(false);
      }
      void fetch("/api/desktop/presence", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          active,
          openSessionIds: active
            ? Array.from(getLocalOpenSessionIdsRef.current?.() ?? [])
            : undefined,
        }),
        keepalive,
      })
        .then((res) => (keepalive || !res.ok ? null : res.json()))
        .then((data: { active?: boolean } | null) => {
          if (disposed || typeof data?.active !== "boolean") return;
          hostActiveLatest = data.active;
          setHostActive(data.active);
        })
        .catch(() => undefined);
    };

    const armIdleTimer = () => {
      if (idleTimer !== undefined) window.clearTimeout(idleTimer);
      idleTimer = window.setTimeout(() => {
        if (disposed) return;
        setLocalIdle(true);
        if (document.visibilityState === "visible") {
          reportPresence(true);
        }
      }, DESKTOP_IDLE_CHECK_MS);
    };

    const onLocalInteraction = () => {
      const now = Date.now();
      if (now - lastActivityResetAt >= DESKTOP_ACTIVITY_THROTTLE_MS) {
        lastActivityResetAt = now;
        setLocalIdle(false);
        armIdleTimer();
      }
      if (
        !hostActiveLatest &&
        document.visibilityState === "visible" &&
        now - lastWakeSyncAt >= DESKTOP_ACTIVITY_THROTTLE_MS
      ) {
        lastWakeSyncAt = now;
        reportPresence(true);
      }
    };

    const syncVisibility = () => {
      const visible = document.visibilityState === "visible";
      if (visible) {
        setLocalIdle(false);
        armIdleTimer();
      } else if (idleTimer !== undefined) {
        window.clearTimeout(idleTimer);
        idleTimer = undefined;
      }
      reportPresence(visible);
    };
    const onHide = () => reportPresence(false, true);

    syncVisibility();
    const timer = window.setInterval(() => {
      if (document.visibilityState === "visible") {
        reportPresence(true);
      }
    }, DESKTOP_PRESENCE_HEARTBEAT_MS);
    document.addEventListener("visibilitychange", syncVisibility);
    window.addEventListener("pagehide", onHide);
    window.addEventListener("focus", onLocalInteraction);
    window.addEventListener("pointerdown", onLocalInteraction, {
      passive: true,
    });
    window.addEventListener("pointermove", onLocalInteraction, {
      passive: true,
    });
    window.addEventListener("keydown", onLocalInteraction, { passive: true });
    window.addEventListener("wheel", onLocalInteraction, { passive: true });
    return () => {
      disposed = true;
      if (idleTimer !== undefined) window.clearTimeout(idleTimer);
      window.clearInterval(timer);
      document.removeEventListener("visibilitychange", syncVisibility);
      window.removeEventListener("pagehide", onHide);
      window.removeEventListener("focus", onLocalInteraction);
      window.removeEventListener("pointerdown", onLocalInteraction);
      window.removeEventListener("pointermove", onLocalInteraction);
      window.removeEventListener("keydown", onLocalInteraction);
      window.removeEventListener("wheel", onLocalInteraction);
      onHide();
    };
  }, [hasLocalDesktopHost]);

  const focused =
    windowFocused && (!hasLocalDesktopHost || hostActive || !localIdle);

  const markConversationsRead = useCallback(
    (
      hostId: HostId,
      items: Pick<Conversation, "id" | "unreadSequence" | "manualUnreadSequence">[],
    ) => {
      const currentCursors = cursorsRef.current.get(hostId) ?? EMPTY_CURSORS;
      const host = registryRef.current.getHost(hostId);
      const overviewConvs =
        registryRef.current.overviews.get(hostId)?.data?.conversations;
      const convById = overviewConvs
        ? new Map(overviewConvs.map((c) => [c.id, c]))
        : undefined;
      const syncItems: { sessionId: string; sequence: number; force?: boolean }[] = [];
      const newlyRead: string[] = [];
      const clearedManualIds = new Set<string>();
      const readAtNow = Date.now();
      const pendingUnread = pendingManualUnreadRef.current.get(hostId);
      for (const item of items) {
        pendingUnread?.delete(item.id);
        const liveConv = convById?.get(item.id);
        const manualSeq =
          item.manualUnreadSequence ?? liveConv?.manualUnreadSequence ?? 0;
        const hasManualUnread =
          manualSeq > 0 && manualSeq >= item.unreadSequence;
        const hasUnreadMainForTopic =
          liveConv?.kind === "topic" &&
          Boolean(
            overviewConvs?.some(
              (conv) =>
                conv.chatId === liveConv.chatId &&
                conv.kind === "main" &&
                conv.unreadSequence > (conv.readSequence ?? 0),
            ),
          );
        const targetSeq = Math.max(item.unreadSequence, hasManualUnread ? 1 : 0);
        if (targetSeq > 0) {
          syncItems.push({
            sessionId: item.id,
            sequence: targetSeq,
            force: hasManualUnread || hasUnreadMainForTopic,
          });
        }
        if (item.unreadSequence > (currentCursors[item.id] ?? 0) || hasManualUnread) {
          newlyRead.push(item.id);
        }
        if (hasManualUnread) {
          clearedManualIds.add(item.id);
        }
      }
      setCursorsByHost((current) => {
        const hostCurrent = current.get(hostId) ?? EMPTY_CURSORS;
        let nextHost = hostCurrent;
        for (const { id, unreadSequence } of items) {
          if (unreadSequence <= (nextHost[id] ?? 0)) continue;
          if (nextHost === hostCurrent) nextHost = { ...hostCurrent };
          nextHost[id] = unreadSequence;
        }
        if (nextHost === hostCurrent) return current;
        saveHostCursors(hostId, nextHost);
        const copy = new Map(current);
        copy.set(hostId, nextHost);
        return copy;
      });
      if (host && (clearedManualIds.size > 0 || newlyRead.length > 0)) {
        const patchSeq = new Map(
          items.map((item) => [item.id, item.unreadSequence]),
        );
        host.client.setQueryData<Overview>(["overview"], (data) =>
          data
            ? {
                ...data,
                conversations: data.conversations.map((conv) => {
                  const seq = patchSeq.get(conv.id);
                  if (seq === undefined) return conv;
                  return {
                    ...conv,
                    readSequence: Math.max(conv.readSequence ?? 0, seq),
                    readAt: Math.max(conv.readAt ?? 0, readAtNow),
                    manualUnreadSequence: undefined,
                  };
                }),
              }
            : data,
        );
      }
      if (newlyRead.length) onSessionsReadRef.current?.(hostId, newlyRead);
      if (syncItems.length) pushReadMarks(hostId, syncItems);
    },
    [pushReadMarks],
  );

  const markRead = useCallback(
    (hostId: HostId, id: string, unreadSequence: number) =>
      markConversationsRead(hostId, [{ id, unreadSequence }]),
    [markConversationsRead],
  );

  const flushPendingManualUnread = useCallback((hostId: HostId) => {
    const host = registryRef.current.getHost(hostId);
    if (!host || !host.capabilities.online) return;
    const queued = pendingManualUnreadRef.current.get(hostId);
    if (!queued || queued.size === 0) return;
    const sessionIds = Array.from(queued);
    queued.clear();
    void host
      .api("/sessions/read", {
        items: sessionIds.map((sessionId) => ({
          sessionId,
          sequence: 0,
          unread: true,
        })),
      })
      .catch(() => {
        if (!host.capabilities.online) {
          let retrySet = pendingManualUnreadRef.current.get(hostId);
          if (!retrySet) {
            retrySet = new Set();
            pendingManualUnreadRef.current.set(hostId, retrySet);
          }
          for (const id of sessionIds) retrySet.add(id);
          return;
        }
        void host.client.invalidateQueries({ queryKey: ["overview"] });
      });
  }, []);

  useEffect(() => {
    void hostMetaVersion;
    for (const host of registry.hosts) {
      if (host.capabilities.online) {
        flushPendingManualUnread(host.id);
      }
    }
  }, [registry.hosts, hostMetaVersion, flushPendingManualUnread]);

  const markConversationsUnread = useCallback(
    (hostId: HostId, items: Pick<Conversation, "id" | "unreadSequence">[]) => {
      if (!items.length) return;
      const host = registryRef.current.getHost(hostId);
      const unreadMap = new Map(
        items.map((item) => [item.id, Math.max(item.unreadSequence, 1)]),
      );
      if (host) {
        host.client.setQueryData<Overview>(["overview"], (data) =>
          data
            ? {
                ...data,
                conversations: data.conversations.map((conv) => {
                  const manualSeq = unreadMap.get(conv.id);
                  if (manualSeq === undefined) return conv;
                  return {
                    ...conv,
                    manualUnreadSequence: manualSeq,
                    clearedSequence: undefined,
                    clearedAt: undefined,
                  };
                }),
              }
            : data,
        );
      }
      if (!host || !host.capabilities.online) {
        let queued = pendingManualUnreadRef.current.get(hostId);
        if (!queued) {
          queued = new Set();
          pendingManualUnreadRef.current.set(hostId, queued);
        }
        for (const item of items) queued.add(item.id);
        return;
      }
      void host
        .api("/sessions/read", {
          items: items.map((item) => ({
            sessionId: item.id,
            sequence: 0,
            unread: true,
          })),
        })
        .catch(() => {
          if (!host.capabilities.online) {
            let queued = pendingManualUnreadRef.current.get(hostId);
            if (!queued) {
              queued = new Set();
              pendingManualUnreadRef.current.set(hostId, queued);
            }
            for (const item of items) queued.add(item.id);
            return;
          }
          void host.client.invalidateQueries({ queryKey: ["overview"] });
        });
    },
    [],
  );

  const markUnread = useCallback(
    (hostId: HostId, id: string, unreadSequence: number) =>
      markConversationsUnread(hostId, [{ id, unreadSequence }]),
    [markConversationsUnread],
  );

  const prevMergedRef = useRef<Map<HostId, Record<string, number>>>(new Map());
  const mergedByHost = useMemo(() => {
    const prevMap = prevMergedRef.current;
    const result = new Map<HostId, Record<string, number>>();
    let allSame = prevMap.size === registry.hosts.length;
    for (const host of registry.hosts) {
      const list = registry.overviews.get(host.id)?.data?.conversations ?? [];
      const local = cursorsByHost.get(host.id) ?? EMPTY_CURSORS;
      const legacy = host.id === LOCAL_HOST_ID ? legacyLocal : EMPTY_CURSORS;
      const next: Record<string, number> = {};
      for (const item of list) {
        next[item.id] = Math.max(
          item.readSequence ?? 0,
          local[item.id] ?? legacy[item.chatId] ?? 0,
        );
      }
      const prev = prevMap.get(host.id);
      if (
        prev &&
        Object.keys(prev).length === Object.keys(next).length &&
        Object.keys(next).every((id) => prev[id] === next[id])
      ) {
        result.set(host.id, prev);
      } else {
        allSame = false;
        result.set(host.id, next);
      }
    }
    if (allSame) return prevMap;
    prevMergedRef.current = result;
    return result;
  }, [registry.hosts, registry.overviews, cursorsByHost, legacyLocal]);

  const getCursors = useCallback(
    (hostId: HostId) => mergedByHost.get(hostId) ?? EMPTY_CURSORS,
    [mergedByHost],
  );

  return useMemo(
    () => ({
      cursorsByHost: mergedByHost,
      getCursors,
      focused,
      markRead,
      markConversationsRead,
      markUnread,
      markConversationsUnread,
    }),
    [
      mergedByHost,
      getCursors,
      focused,
      markRead,
      markConversationsRead,
      markUnread,
      markConversationsUnread,
    ],
  );
}
