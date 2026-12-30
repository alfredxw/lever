import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  LOCAL_HOST_ID,
  type HostId,
  type HostRegistry,
} from "@/api/hostContext";
import type { Conversation, Overview, SharedConversation } from "@/api/types.gen";
import { sharedConversationKey } from "@/features/chat/sharedConversations";
import { loadSessionCursors } from "./useConversationReadState";

export type PinEntry = string | SharedConversation;
type RecentState = {
  pins: PinEntry[];
  cleared: Record<string, number>;
  touched: Record<string, number>;
  clearedMigrated?: boolean;
  pinsMigrated?: boolean;
};
export type HostRecentState = {
  readonly pins: readonly PinEntry[];
  readonly cleared: Record<string, number>;
  readonly touched: Record<string, number>;
  readonly pinnedIds: ReadonlySet<string>;
};
type PendingClearedEntry = {
  sequence: number;
  baseServer: number;
  inFlight: boolean;
  settledAt: number;
  failed: boolean;
};

const localStorageKey = "lever:recent-conversations";
const legacyClearedKey = "lever:dismissed-agent-activity";
const maxTouchedEntries = 500;
const pendingSettledGraceMs = 2500;
const EMPTY_RECORD: Record<string, number> = {};
const EMPTY_PINNED_IDS: ReadonlySet<string> = new Set();
export const EMPTY_HOST_RECENT: HostRecentState = {
  pins: [],
  cleared: EMPTY_RECORD,
  touched: EMPTY_RECORD,
  pinnedIds: EMPTY_PINNED_IDS,
};

export const pinId = (pin: PinEntry) =>
  typeof pin === "string" ? pin : sharedConversationKey(pin);

function recentStorageKey(hostId: HostId): string {
  return hostId === LOCAL_HOST_ID
    ? localStorageKey
    : `lever:node:${hostId}:recent-conversations`;
}

function readRecentState(hostId: HostId): RecentState {
  const storageKey = recentStorageKey(hostId);
  const local = hostId === LOCAL_HOST_ID;
  const hadLegacyCleared = local && localStorage.getItem(legacyClearedKey) !== null;
  const cleared: Record<string, number> = local
    ? loadSessionCursors(legacyClearedKey)
    : {};
  const touched: Record<string, number> = {};
  try {
    const saved = JSON.parse(
      localStorage.getItem(storageKey) ?? "null",
    ) as Partial<RecentState> | null;
    for (const [id, sequence] of Object.entries(saved?.cleared ?? {})) {
      if (Number.isSafeInteger(sequence) && sequence >= 0)
        cleared[id] = Math.max(cleared[id] ?? 0, sequence);
    }
    for (const [id, ts] of Object.entries(saved?.touched ?? {})) {
      if (typeof ts === "number" && Number.isFinite(ts) && ts > 0) {
        touched[id] = ts;
      }
    }
    return {
      pins: saved?.pins ?? [],
      cleared,
      touched,
      clearedMigrated: Boolean(saved?.clearedMigrated) && !hadLegacyCleared,
      pinsMigrated: Boolean(saved?.pinsMigrated),
    };
  } catch {
    return {
      pins: [],
      cleared,
      touched,
      clearedMigrated: false,
      pinsMigrated: false,
    };
  }
}

export function useRecentState(registry: HostRegistry) {
  const [stateByHost, setStateByHost] = useState<Map<HostId, RecentState>>(
    () => {
      const map = new Map<HostId, RecentState>();
      for (const host of registry.hosts) {
        map.set(host.id, readRecentState(host.id));
      }
      return map;
    },
  );
  const stateRef = useRef(stateByHost);
  const registryRef = useRef(registry);
  registryRef.current = registry;

  const unsavedRef = useRef<Map<HostId, RecentState>>(new Map());
  const dirtyPersistHostsRef = useRef<Set<HostId>>(new Set());
  const persistTimerRef = useRef<number | null>(null);
  const serverClearedRef = useRef<Map<HostId, Record<string, number>>>(
    new Map(),
  );
  const pendingClearedRef = useRef<
    Map<HostId, Record<string, PendingClearedEntry>>
  >(new Map());
  const serverPinnedRef = useRef<Map<HostId, Record<string, number>>>(
    new Map(),
  );
  const pushedPinnedRef = useRef<Map<HostId, Record<string, number>>>(
    new Map(),
  );
  const pendingPinnedRef = useRef<Map<HostId, Record<string, number>>>(
    new Map(),
  );
  const lastPinAtRef = useRef<Map<HostId, number>>(new Map());
  const [hostMetaVersion, setHostMetaVersion] = useState(0);

  useEffect(() => {
    const unsubs = registry.hosts.map((host) =>
      host.subscribeMeta(() => setHostMetaVersion((v) => v + 1)),
    );
    return () => {
      for (const unsub of unsubs) unsub();
    };
  }, [registry.hosts]);

  // Load persisted recent state whenever a new host joins the registry.
  useEffect(() => {
    setStateByHost((current) => {
      let next = current;
      for (const host of registry.hosts) {
        if (!next.has(host.id)) {
          if (next === current) next = new Map(current);
          const loaded = readRecentState(host.id);
          next.set(host.id, loaded);
          if (!stateRef.current.has(host.id)) {
            const copy = new Map(stateRef.current);
            copy.set(host.id, loaded);
            stateRef.current = copy;
          }
        }
      }
      return next;
    });
  }, [registry.hosts]);

  // Listen to cross-tab storage updates for any active host.
  useEffect(() => {
    const onStorage = (event: StorageEvent) => {
      for (const host of registryRef.current.hosts) {
        const key = recentStorageKey(host.id);
        if (
          event.key !== null &&
          event.key !== key &&
          !(host.id === LOCAL_HOST_ID && event.key === legacyClearedKey)
        ) {
          continue;
        }
        unsavedRef.current.delete(host.id);
        const refreshed = readRecentState(host.id);
        setStateByHost((current) => {
          const copy = new Map(current);
          copy.set(host.id, refreshed);
          stateRef.current = copy;
          return copy;
        });
      }
    };
    window.addEventListener("storage", onStorage);
    return () => window.removeEventListener("storage", onStorage);
  }, []);

  const nextPinTimestamp = useCallback((hostId: HostId) => {
    const prev = lastPinAtRef.current.get(hostId) ?? 0;
    const next = Math.max(Date.now(), prev + 1);
    lastPinAtRef.current.set(hostId, next);
    return next;
  }, []);

  const flushPersistedHosts = useCallback(() => {
    if (persistTimerRef.current !== null) {
      window.clearTimeout(persistTimerRef.current);
      persistTimerRef.current = null;
    }
    if (dirtyPersistHostsRef.current.size === 0) return;
    const hostIds = Array.from(dirtyPersistHostsRef.current);
    dirtyPersistHostsRef.current.clear();
    for (const hostId of hostIds) {
      const next =
        unsavedRef.current.get(hostId) ?? stateRef.current.get(hostId);
      if (!next) continue;
      const storageKey = recentStorageKey(hostId);
      try {
        localStorage.setItem(storageKey, JSON.stringify(next));
        if (hostId === LOCAL_HOST_ID) localStorage.removeItem(legacyClearedKey);
        unsavedRef.current.delete(hostId);
      } catch {
        unsavedRef.current.set(hostId, next);
      }
    }
  }, []);

  const schedulePersistHost = useCallback(
    (hostId: HostId, next: RecentState) => {
      unsavedRef.current.set(hostId, next);
      dirtyPersistHostsRef.current.add(hostId);
      if (persistTimerRef.current !== null) {
        window.clearTimeout(persistTimerRef.current);
      }
      persistTimerRef.current = window.setTimeout(flushPersistedHosts, 150);
    },
    [flushPersistedHosts],
  );

  useEffect(() => {
    const onHide = () => flushPersistedHosts();
    const onVisibility = () => {
      if (document.visibilityState === "hidden") flushPersistedHosts();
    };
    window.addEventListener("pagehide", onHide);
    window.addEventListener("beforeunload", onHide);
    document.addEventListener("visibilitychange", onVisibility);
    return () => {
      window.removeEventListener("pagehide", onHide);
      window.removeEventListener("beforeunload", onHide);
      document.removeEventListener("visibilitychange", onVisibility);
      flushPersistedHosts();
    };
  }, [flushPersistedHosts]);

  const updateHostState = useCallback(
    (
      hostId: HostId,
      change: (current: RecentState) => RecentState,
      options?: { silent?: boolean },
    ) => {
      const current =
        unsavedRef.current.get(hostId) ??
        stateRef.current.get(hostId) ??
        readRecentState(hostId);
      const next = change(current);
      if (next === current) return;
      schedulePersistHost(hostId, next);
      if (options?.silent) {
        // Update mutable stateRef entry without triggering full App/Sidebar
        // re-renders for background-only touch timestamp updates.
        const copy = new Map(stateRef.current);
        copy.set(hostId, next);
        stateRef.current = copy;
        return;
      }
      setStateByHost((prev) => {
        const copy = new Map(prev);
        copy.set(hostId, next);
        stateRef.current = copy;
        return copy;
      });
    },
    [schedulePersistHost],
  );

  const pushClearedMarks = useCallback(
    (hostId: HostId, items: { sessionId: string; sequence: number }[]) => {
      if (!items.length) return;
      const host = registryRef.current.getHost(hostId);
      const online = Boolean(host?.capabilities.online);
      let pendingMap = pendingClearedRef.current.get(hostId);
      if (!pendingMap) {
        pendingMap = {};
        pendingClearedRef.current.set(hostId, pendingMap);
      }
      const serverCleared = serverClearedRef.current.get(hostId) ?? EMPTY_RECORD;
      // A clear, restore and second clear can all reference the same sequence.
      // Match responses to the actual pending entry, not just its cursor.
      const sent = new Map<string, PendingClearedEntry>();
      for (const item of items) {
        const existing = pendingMap[item.sessionId];
        pendingMap[item.sessionId] = {
          sequence: item.sequence,
          baseServer: existing?.baseServer ?? (serverCleared[item.sessionId] ?? 0),
          inFlight: online,
          settledAt: 0,
          failed: !online,
        };
        sent.set(item.sessionId, pendingMap[item.sessionId]);
      }
      if (!host || !online) return;
      void host
        .api<{ rejected?: { sessionId: string; reason: string }[] } | boolean>(
          "/sessions/cleared",
          { items },
        )
        .then((resp) => {
          const settledAt = Date.now();
          const rejected = new Set(
            resp && typeof resp === "object" && Array.isArray(resp.rejected)
              ? resp.rejected.map((entry) => entry.sessionId)
              : [],
          );
          const rejectedIds: string[] = [];
          const map = pendingClearedRef.current.get(hostId);
          if (map) {
            for (const item of items) {
              const cur = map[item.sessionId];
              if (cur && cur === sent.get(item.sessionId)) {
                if (rejected.has(item.sessionId)) {
                  rejectedIds.push(item.sessionId);
                  delete map[item.sessionId];
                } else {
                  cur.inFlight = false;
                  cur.settledAt = settledAt;
                  cur.failed = false;
                }
              }
            }
          }
          if (rejectedIds.length > 0) {
            const serverCleared =
              serverClearedRef.current.get(hostId) ?? EMPTY_RECORD;
            updateHostState(hostId, (current) => {
              let cleared = current.cleared;
              for (const id of rejectedIds) {
                const srv = serverCleared[id] ?? 0;
                if (srv > 0) {
                  if (cleared[id] !== srv) {
                    if (cleared === current.cleared)
                      cleared = { ...current.cleared };
                    cleared[id] = srv;
                  }
                } else if (Object.hasOwn(cleared, id)) {
                  if (cleared === current.cleared)
                    cleared = { ...current.cleared };
                  delete cleared[id];
                }
              }
              return cleared === current.cleared
                ? current
                : { ...current, cleared };
            });
          }
          void host.client.invalidateQueries({ queryKey: ["overview"] });
        })
        .catch(() => {
          const map = pendingClearedRef.current.get(hostId);
          if (!map) return;
          for (const item of items) {
            const cur = map[item.sessionId];
            if (cur && cur === sent.get(item.sessionId)) {
              cur.inFlight = false;
              cur.settledAt = 0;
              cur.failed = true;
            }
          }
        });
    },
    [updateHostState],
  );

  const pushPinnedMarks = useCallback(
    (hostId: HostId, items: { sessionId: string; pinnedAt: number }[]) => {
      if (!items.length) return;
      const host = registryRef.current.getHost(hostId);
      const online = Boolean(host?.capabilities.online);
      let pushed = pushedPinnedRef.current.get(hostId);
      if (!pushed) {
        pushed = {};
        pushedPinnedRef.current.set(hostId, pushed);
      }
      const prevPushed = new Map<string, number | undefined>();
      for (const item of items) {
        prevPushed.set(item.sessionId, pushed[item.sessionId]);
        pushed[item.sessionId] = item.pinnedAt;
      }
      // Optimistically reflect pin changes in host overview cache.
      if (host) {
        const patchMap = new Map(
          items.map((item) => [item.sessionId, item.pinnedAt]),
        );
        host.client.setQueryData<Overview>(["overview"], (data) =>
          data
            ? {
                ...data,
                conversations: data.conversations.map((conv) => {
                  const pinnedAt = patchMap.get(conv.id);
                  return pinnedAt !== undefined ? { ...conv, pinnedAt } : conv;
                }),
              }
            : data,
        );
      }
      if (!host || !online) {
        let pending = pendingPinnedRef.current.get(hostId);
        if (!pending) {
          pending = {};
          pendingPinnedRef.current.set(hostId, pending);
        }
        for (const item of items) {
          pending[item.sessionId] = item.pinnedAt;
        }
        return;
      }
      const pending = pendingPinnedRef.current.get(hostId);
      if (pending) {
        for (const item of items) {
          if (pending[item.sessionId] === item.pinnedAt) {
            delete pending[item.sessionId];
          }
        }
      }
      void host.api("/sessions/pinned", { items }).catch(() => {
        const currentPushed = pushedPinnedRef.current.get(hostId);
        if (!currentPushed) return;
        for (const item of items) {
          if (currentPushed[item.sessionId] === item.pinnedAt) {
            const previous = prevPushed.get(item.sessionId);
            if (previous === undefined) {
              delete currentPushed[item.sessionId];
            } else {
              currentPushed[item.sessionId] = previous;
            }
          }
        }
      });
    },
    [],
  );

  // Flush queued offline cleared/pinned intents as soon as a host comes online.
  useEffect(() => {
    void hostMetaVersion;
    for (const host of registry.hosts) {
      if (!host.capabilities.online) continue;
      const pendingCleared = pendingClearedRef.current.get(host.id);
      if (pendingCleared) {
        const retryItems: { sessionId: string; sequence: number }[] = [];
        for (const [sessionId, entry] of Object.entries(pendingCleared)) {
          if (entry.failed && !entry.inFlight) {
            retryItems.push({ sessionId, sequence: entry.sequence });
          }
        }
        if (retryItems.length) {
          pushClearedMarks(host.id, retryItems);
        }
      }
      const pendingPinned = pendingPinnedRef.current.get(host.id);
      if (pendingPinned) {
        const retryPins = Object.entries(pendingPinned).map(
          ([sessionId, pinnedAt]) => ({ sessionId, pinnedAt }),
        );
        if (retryPins.length) {
          pushPinnedMarks(host.id, retryPins);
        }
      }
    }
  }, [registry.hosts, hostMetaVersion, pushClearedMarks, pushPinnedMarks]);

  const syncHostCleared = useCallback(
    (hostId: HostId, conversations: Conversation[] | undefined) => {
      if (!conversations) return;
      const isRemote = hostId !== LOCAL_HOST_ID;
      let serverCleared = serverClearedRef.current.get(hostId);
      if (!serverCleared) {
        serverCleared = {};
        serverClearedRef.current.set(hostId, serverCleared);
      }
      let pendingMap = pendingClearedRef.current.get(hostId);
      if (!pendingMap) {
        pendingMap = {};
        pendingClearedRef.current.set(hostId, pendingMap);
      }
      const toPush: { sessionId: string; sequence: number }[] = [];
      updateHostState(hostId, (current) => {
        let cleared = current.cleared;
        let touched = current.touched;
        let clearedMigrated = current.clearedMigrated;
        const now = Date.now();
        const activeIds =
          Object.keys(touched).length > maxTouchedEntries
            ? new Set(conversations.map((item) => item.id))
            : undefined;
        for (const item of conversations) {
          const serverSeq = item.clearedSequence ?? 0;
          const prevServer = serverCleared![item.id] ?? 0;
          serverCleared![item.id] = serverSeq;
          const hasLocal = Object.hasOwn(cleared, item.id);
          const localSeq = hasLocal ? cleared[item.id] : -1;
          const pending = pendingMap![item.id];

          if (pending) {
            if (pending.sequence > 0) {
              if (serverSeq >= pending.sequence) {
                delete pendingMap![item.id];
                if (localSeq !== serverSeq) {
                  if (cleared === current.cleared)
                    cleared = { ...current.cleared };
                  cleared[item.id] = serverSeq;
                }
              } else if (pending.failed) {
                if (pending.sequence >= item.unreadSequence) {
                  toPush.push({
                    sessionId: item.id,
                    sequence: pending.sequence,
                  });
                } else {
                  delete pendingMap![item.id];
                  if (serverSeq > 0) {
                    if (localSeq !== serverSeq) {
                      if (cleared === current.cleared)
                        cleared = { ...current.cleared };
                      cleared[item.id] = serverSeq;
                    }
                  } else if (hasLocal) {
                    if (cleared === current.cleared)
                      cleared = { ...current.cleared };
                    delete cleared[item.id];
                  }
                }
              } else if (
                !pending.inFlight &&
                pending.settledAt > 0 &&
                now - pending.settledAt >= pendingSettledGraceMs
              ) {
                delete pendingMap![item.id];
                if (serverSeq > 0) {
                  if (localSeq !== serverSeq) {
                    if (cleared === current.cleared)
                      cleared = { ...current.cleared };
                    cleared[item.id] = serverSeq;
                  }
                } else if (hasLocal) {
                  if (cleared === current.cleared)
                    cleared = { ...current.cleared };
                  delete cleared[item.id];
                }
              } else if (localSeq !== pending.sequence) {
                if (cleared === current.cleared)
                  cleared = { ...current.cleared };
                cleared[item.id] = pending.sequence;
              }
            } else {
              if (serverSeq === 0) {
                delete pendingMap![item.id];
                if (hasLocal) {
                  if (cleared === current.cleared)
                    cleared = { ...current.cleared };
                  delete cleared[item.id];
                }
              } else if (serverSeq > pending.baseServer) {
                delete pendingMap![item.id];
                if (localSeq !== serverSeq) {
                  if (cleared === current.cleared)
                    cleared = { ...current.cleared };
                  cleared[item.id] = serverSeq;
                }
              } else if (pending.failed) {
                toPush.push({ sessionId: item.id, sequence: 0 });
              } else if (
                !pending.inFlight &&
                pending.settledAt > 0 &&
                now - pending.settledAt >= pendingSettledGraceMs
              ) {
                delete pendingMap![item.id];
                if (localSeq !== serverSeq) {
                  if (cleared === current.cleared)
                    cleared = { ...current.cleared };
                  cleared[item.id] = serverSeq;
                }
              } else if (hasLocal) {
                if (cleared === current.cleared)
                  cleared = { ...current.cleared };
                delete cleared[item.id];
              }
            }
            continue;
          }

          if (
            !isRemote &&
            !current.clearedMigrated &&
            hasLocal &&
            localSeq > serverSeq &&
            localSeq > 0 &&
            localSeq >= item.unreadSequence
          ) {
            toPush.push({ sessionId: item.id, sequence: localSeq });
            continue;
          }

          if (serverSeq > 0) {
            if (localSeq !== serverSeq) {
              if (cleared === current.cleared) cleared = { ...current.cleared };
              cleared[item.id] = serverSeq;
            }
          } else if (hasLocal) {
            if (cleared === current.cleared) cleared = { ...current.cleared };
            delete cleared[item.id];
            if (prevServer > 0) {
              if (touched === current.touched) touched = { ...current.touched };
              touched[item.id] = Math.max(touched[item.id] ?? 0, now);
            }
          }
        }
        if (
          !isRemote &&
          !clearedMigrated &&
          (conversations.length > 0 || Object.keys(current.cleared).length === 0)
        ) {
          clearedMigrated = true;
        }
        if (activeIds) {
          for (const id of Object.keys(touched)) {
            if (!activeIds.has(id)) {
              if (touched === current.touched) touched = { ...current.touched };
              delete touched[id];
            }
          }
        }
        if (
          cleared === current.cleared &&
          touched === current.touched &&
          clearedMigrated === current.clearedMigrated
        )
          return current;
        return { ...current, cleared, touched, clearedMigrated };
      });
      if (toPush.length) pushClearedMarks(hostId, toPush);
    },
    [pushClearedMarks, updateHostState],
  );

  const syncHostPinned = useCallback(
    (hostId: HostId, conversations: Conversation[] | undefined) => {
      if (!conversations) return;
      const isRemote = hostId !== LOCAL_HOST_ID;
      let serverPinnedMap = serverPinnedRef.current.get(hostId);
      if (!serverPinnedMap) {
        serverPinnedMap = {};
        serverPinnedRef.current.set(hostId, serverPinnedMap);
      }
      let pushedMap = pushedPinnedRef.current.get(hostId);
      if (!pushedMap) {
        pushedMap = {};
        pushedPinnedRef.current.set(hostId, pushedMap);
      }
      const toPush: { sessionId: string; pinnedAt: number }[] = [];
      updateHostState(hostId, (current) => {
        const localIndex = new Map<string, number>();
        current.pins.forEach((pin, idx) => {
          if (typeof pin === "string") localIndex.set(pin, idx);
        });
        const remoteAdded: { id: string; pinnedAt: number }[] = [];
        const remoteRemoved = new Set<string>();
        let pinsMigrated = current.pinsMigrated;
        for (const item of conversations) {
          const serverPinned = item.pinnedAt ?? 0;
          const curLast = lastPinAtRef.current.get(hostId) ?? 0;
          if (serverPinned > curLast) {
            lastPinAtRef.current.set(hostId, serverPinned);
          }
          const hadPrev = Object.hasOwn(serverPinnedMap!, item.id);
          const prevServer = hadPrev ? serverPinnedMap![item.id] : undefined;
          const hasLocal = localIndex.has(item.id);
          const pushed = pushedMap![item.id];
          serverPinnedMap![item.id] = serverPinned;

          if (!hadPrev) {
            if (serverPinned > 0) {
              if (!hasLocal && pushed !== 0) {
                remoteAdded.push({ id: item.id, pinnedAt: serverPinned });
              }
              if (pushed === serverPinned) delete pushedMap![item.id];
            } else if (hasLocal && pushed === undefined) {
              if (!isRemote && !current.pinsMigrated) {
                toPush.push({ sessionId: item.id, pinnedAt: 0 });
              } else {
                // Once migrated (or on remote hosts), server pin state is authoritative
                // so reopening a tab never resurrects conversations unpinned on another device.
                remoteRemoved.add(item.id);
              }
            } else if (pushed === 0) {
              delete pushedMap![item.id];
            }
          } else if (serverPinned !== prevServer) {
            if (serverPinned > 0) {
              delete pushedMap![item.id];
              if (!hasLocal) {
                remoteAdded.push({ id: item.id, pinnedAt: serverPinned });
              }
            } else {
              if (pushed === 0) {
                delete pushedMap![item.id];
              } else if (hasLocal && !(pushed !== undefined && pushed > 0)) {
                remoteRemoved.add(item.id);
              }
            }
          }
        }
        if (
          !pinsMigrated &&
          (conversations.length > 0 || localIndex.size === 0)
        ) {
          pinsMigrated = true;
        }
        if (toPush.length > 0) {
          toPush.sort(
            (a, b) =>
              (localIndex.get(a.sessionId) ?? 0) -
              (localIndex.get(b.sessionId) ?? 0),
          );
          const curLast = lastPinAtRef.current.get(hostId) ?? 0;
          const base = Math.max(Date.now(), curLast + toPush.length);
          lastPinAtRef.current.set(hostId, base);
          toPush.forEach((entry, idx) => {
            entry.pinnedAt = base - idx;
          });
        }
        if (
          !remoteAdded.length &&
          !remoteRemoved.size &&
          pinsMigrated === current.pinsMigrated
        ) {
          return current;
        }
        if (!remoteAdded.length && !remoteRemoved.size) {
          return { ...current, pinsMigrated };
        }
        remoteAdded.sort((a, b) => b.pinnedAt - a.pinnedAt);
        const addedIds = new Set(remoteAdded.map((entry) => entry.id));
        const kept = current.pins.filter((pin) => {
          const id = pinId(pin);
          return !remoteRemoved.has(id) && !addedIds.has(id);
        });
        return {
          ...current,
          pinsMigrated,
          pins: [...remoteAdded.map((entry) => entry.id), ...kept],
        };
      });
      if (toPush.length) pushPinnedMarks(hostId, toPush);
    },
    [pushPinnedMarks, updateHostState],
  );

  // Continuously reconcile server cleared & pinned state for EVERY host.
  useEffect(() => {
    for (const host of registry.hosts) {
      const conversations = registry.overviews.get(host.id)?.data?.conversations;
      if (!conversations) continue;
      syncHostCleared(host.id, conversations);
      syncHostPinned(host.id, conversations);
    }
  }, [registry.hosts, registry.overviews, syncHostCleared, syncHostPinned]);

  const setPinned = useCallback(
    (hostId: HostId, entry: PinEntry, pinned: boolean) => {
      const id = pinId(entry);
      let changed = false;
      updateHostState(hostId, (current) => {
        if (current.pins.some((pin) => pinId(pin) === id) === pinned)
          return current;
        changed = true;
        const pin =
          typeof entry === "string"
            ? entry
            : { ...entry, activity: undefined, preview: undefined };
        const touched =
          !pinned && typeof entry === "string"
            ? {
                ...current.touched,
                [entry]: Math.max(current.touched[entry] ?? 0, Date.now()),
              }
            : current.touched;
        return {
          ...current,
          touched,
          pins: pinned
            ? [pin, ...current.pins]
            : current.pins.filter((p) => pinId(p) !== id),
        };
      });
      if (changed && typeof entry === "string") {
        pushPinnedMarks(hostId, [
          {
            sessionId: entry,
            pinnedAt: pinned ? nextPinTimestamp(hostId) : 0,
          },
        ]);
      }
    },
    [nextPinTimestamp, pushPinnedMarks, updateHostState],
  );

  const touchConversations = useCallback(
    (
      hostId: HostId,
      ids: readonly string[],
      {
        at = Date.now(),
        minIntervalMs = 0,
      }: { at?: number; minIntervalMs?: number } = {},
    ) => {
      if (!ids.length || !Number.isFinite(at) || at <= 0) return;
      updateHostState(
        hostId,
        (current) => {
          let touched = current.touched;
          for (const id of ids) {
            if (!id) continue;
            const prev = touched[id] ?? 0;
            if (at <= prev || at - prev <= minIntervalMs) continue;
            if (touched === current.touched) touched = { ...current.touched };
            touched[id] = at;
          }
          return touched === current.touched ? current : { ...current, touched };
        },
        { silent: true },
      );
    },
    [updateHostState],
  );

  const clearConversations = useCallback(
    (hostId: HostId, items: Pick<Conversation, "id" | "unreadSequence">[]) => {
      const syncItems: { sessionId: string; sequence: number }[] = [];
      updateHostState(hostId, (current) => {
        const cleared = { ...current.cleared };
        for (const { id, unreadSequence } of items) {
          const seq = Math.max(cleared[id] ?? 0, unreadSequence, 1);
          cleared[id] = seq;
          syncItems.push({ sessionId: id, sequence: seq });
        }
        return { ...current, cleared };
      });
      if (syncItems.length) pushClearedMarks(hostId, syncItems);
    },
    [pushClearedMarks, updateHostState],
  );

  const restoreConversations = useCallback(
    (hostId: HostId, ids: readonly string[]) => {
      const unique = Array.from(new Set(ids.filter(Boolean)));
      if (!unique.length) return;
      const now = Date.now();
      updateHostState(hostId, (current) => {
        let cleared = current.cleared;
        let touched = current.touched;
        for (const id of unique) {
          if (Object.hasOwn(cleared, id)) {
            if (cleared === current.cleared) cleared = { ...current.cleared };
            delete cleared[id];
          }
          const prev = touched[id] ?? 0;
          if (now > prev) {
            if (touched === current.touched) touched = { ...current.touched };
            touched[id] = now;
          }
        }
        if (cleared === current.cleared && touched === current.touched)
          return current;
        return { ...current, cleared, touched };
      });
      pushClearedMarks(
        hostId,
        unique.map((sessionId) => ({ sessionId, sequence: 0 })),
      );
    },
    [pushClearedMarks, updateHostState],
  );

  const restoreConversation = useCallback(
    (hostId: HostId, id: string) => restoreConversations(hostId, [id]),
    [restoreConversations],
  );

  const byHost = useMemo(() => {
    const map = new Map<HostId, HostRecentState>();
    for (const [hostId, value] of stateByHost) {
      map.set(hostId, {
        pins: value.pins,
        cleared: value.cleared,
        touched: value.touched,
        pinnedIds: new Set(value.pins.map(pinId)),
      });
    }
    return map;
  }, [stateByHost]);

  const forHost = useCallback(
    (hostId: HostId): HostRecentState =>
      byHost.get(hostId) ?? EMPTY_HOST_RECENT,
    [byHost],
  );

  const getTouched = useCallback(
    (hostId: HostId, conversationId: string): number | undefined =>
      (unsavedRef.current.get(hostId) ?? stateRef.current.get(hostId))?.touched[
        conversationId
      ],
    [],
  );

  return useMemo(
    () => ({
      byHost,
      forHost,
      getTouched,
      setPinned,
      touchConversations,
      clearConversations,
      restoreConversation,
      restoreConversations,
    }),
    [
      byHost,
      forHost,
      getTouched,
      setPinned,
      touchConversations,
      clearConversations,
      restoreConversation,
      restoreConversations,
    ],
  );
}

export type MultiHostRecentState = ReturnType<typeof useRecentState>;
