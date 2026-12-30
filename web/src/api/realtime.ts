import { Centrifuge, State, SubscriptionState, type Subscription } from "centrifuge";

export interface ChannelHandlers<T = unknown> {
  onMessage: (data: T) => void;
  onGap?: () => void;
  onSubscribed?: (info: { wasRecovering: boolean; recovered: boolean }) => void;
}

interface PoolEntry {
  client: Centrifuge;
  subs: Map<
    string,
    {
      sub: Subscription;
      listeners: Set<ChannelHandlers<unknown>>;
    }
  >;
  refCount: number;
  cleanupWindow: () => void;
  disposed: boolean;
  terminalDisconnect: boolean;
}

const pool = new Map<string, PoolEntry>();

export type RealtimeWebSocketCtor = new (
  url: string,
  protocols?: string | string[],
) => WebSocket;

let wsFactory: RealtimeWebSocketCtor | null = null;

function teardownPoolEntry(entry: PoolEntry) {
  if (entry.disposed) return;
  entry.disposed = true;
  entry.cleanupWindow();
  for (const { sub } of entry.subs.values()) {
    sub.unsubscribe();
    entry.client.removeSubscription(sub);
  }
  entry.subs.clear();
  entry.client.disconnect();
}

/**
 * Overrides the WebSocket constructor used by Centrifuge (e.g. Cloud Web
 * `E2EEWebSocket` over the zero-knowledge Blind Relay). Changing the factory
 * disconnects any pooled clients so a new host session never reuses an old
 * transport.
 */
export function setRealtimeWebSocketFactory(
  factory: RealtimeWebSocketCtor | null,
) {
  if (wsFactory === factory) return;
  wsFactory = factory;
  for (const entry of pool.values()) {
    teardownPoolEntry(entry);
  }
  pool.clear();
}

/**
 * Disconnects and removes a single pooled Centrifuge connection by its HTTP
 * realtime path (e.g. `/api/spaces/<hostId>/realtime`) without affecting other
 * pooled host connections.
 */
export function disconnectRealtimePath(wsPath: string) {
  const wsUrl = toWebSocketUrl(wsPath);
  const entry = pool.get(wsUrl);
  if (!entry) return;
  pool.delete(wsUrl);
  teardownPoolEntry(entry);
}

export function toWebSocketUrl(httpPath: string): string {
  const base =
    typeof window !== "undefined"
      ? window.location.href
      : "https://lever.invalid/";
  const url = new URL(httpPath, base);
  url.protocol = url.protocol === "https:" ? "wss:" : "ws:";
  return url.toString();
}

function acquirePool(wsPath: string): PoolEntry {
  const wsUrl = toWebSocketUrl(wsPath);
  const existing = pool.get(wsUrl);
  if (existing) {
    existing.refCount++;
    return existing;
  }

  const client = new Centrifuge(wsUrl, {
    minReconnectDelay: 500,
    maxReconnectDelay: 15_000,
    maxServerPingDelay: 5_000,
    ...(wsFactory ? { websocket: wsFactory } : {}),
  });

  const entry: PoolEntry = {
    client,
    subs: new Map(),
    refCount: 1,
    cleanupWindow: () => {},
    disposed: false,
    terminalDisconnect: false,
  };

  let stateInvalidated = false;
  let hadDisconnected = false;

  client.on("connecting", (ctx) => {
    if (ctx.code === 3014) {
      stateInvalidated = true;
    }
  });
  client.on("connected", () => {
    entry.terminalDisconnect = false;
    const triggerGap = stateInvalidated || hadDisconnected;
    stateInvalidated = false;
    hadDisconnected = false;
    if (triggerGap) {
      for (const { listeners } of entry.subs.values()) {
        for (const listener of listeners) {
          listener.onGap?.();
        }
      }
    }
  });
  client.on("disconnected", (ctx) => {
    hadDisconnected = true;
    if (ctx.code >= 3500 && ctx.code < 4000) {
      entry.terminalDisconnect = true;
    }
  });

  const wake = (resetBackoff: boolean) => {
    if (entry.terminalDisconnect || entry.disposed) {
      return;
    }
    if (typeof document !== "undefined" && document.visibilityState === "hidden") {
      return;
    }
    if (client.state === State.Disconnected) {
      client.connect();
    } else if (resetBackoff && client.state === State.Connecting) {
      // Cancel pending Centrifuge reconnect backoff timer immediately when the
      // underlying network or E2EE tunnel comes back online.
      client.disconnect();
      client.connect();
    }
  };

  const onOnline = () => wake(true);
  const onVisible = () => wake(true);

  if (typeof window !== "undefined") {
    window.addEventListener("online", onOnline);
    document.addEventListener("visibilitychange", onVisible);
    entry.cleanupWindow = () => {
      window.removeEventListener("online", onOnline);
      document.removeEventListener("visibilitychange", onVisible);
    };
  }

  pool.set(wsUrl, entry);
  client.connect();
  return entry;
}

function matchesRealtimeHost(wsUrl: string, hostId: string): boolean {
  const encoded = encodeURIComponent(hostId);
  return (
    wsUrl.includes(`/api/spaces/${encoded}/realtime`) ||
    wsUrl.includes(`/nodes/${encoded}/`)
  );
}

export function nudgeRealtimeReconnect(hostId?: string) {
  for (const [wsUrl, entry] of pool.entries()) {
    if (entry.disposed || entry.terminalDisconnect) continue;
    if (hostId && !matchesRealtimeHost(wsUrl, hostId)) continue;
    if (entry.client.state === State.Connected) continue;
    if (entry.client.state === State.Connecting) {
      entry.client.disconnect();
    }
    entry.client.connect();
  }
}

function releasePool(wsPath: string, entry: PoolEntry) {
  entry.refCount--;
  if (entry.refCount > 0) return;
  const wsUrl = toWebSocketUrl(wsPath);
  if (pool.get(wsUrl) === entry) {
    pool.delete(wsUrl);
  }
  teardownPoolEntry(entry);
}

/**
 * Subscribes to a Centrifuge channel over a shared, ref-counted WebSocket
 * connection for `wsPath`. Persisted channels automatically enable `(offset,
 * epoch)` recovery; ephemeral `:live:` channels skip history.
 *
 * When a reconnect cannot recover missed publications (`wasRecovering &&
 * !recovered`), `onGap` is invoked so callers deterministically re-snapshot.
 */
export type SubscribeOverride = (
  wsPath: string,
  channel: string,
  handlers: ChannelHandlers<unknown>,
) => () => void;

let subscribeOverride: SubscribeOverride | null = null;

export function setRealtimeSubscribeOverride(fn: SubscribeOverride | null) {
  subscribeOverride = fn;
}

export function subscribeChannel<T = unknown>(
  wsPath: string,
  channel: string,
  handlers: ChannelHandlers<T>,
): () => void {
  if (subscribeOverride) {
    return subscribeOverride(wsPath, channel, handlers as ChannelHandlers<unknown>);
  }
  const entry = acquirePool(wsPath);
  let subEntry = entry.subs.get(channel);
  const isNew = !subEntry;
  const typedHandlers = handlers as ChannelHandlers<unknown>;

  if (!subEntry) {
    const ephemeral = channel.includes(":live:") || channel.includes(":ws:");
    const sub = entry.client.newSubscription(channel, {
      recoverable: !ephemeral,
      positioned: !ephemeral,
    });
    subEntry = {
      sub,
      listeners: new Set(),
    };
    const current = subEntry;
    sub.on("publication", (ctx) => {
      for (const listener of current.listeners) {
        listener.onMessage(ctx.data);
      }
    });
    sub.on("subscribed", (ctx) => {
      const info = {
        wasRecovering: Boolean(ctx.wasRecovering),
        recovered: Boolean(ctx.recovered),
      };
      for (const listener of current.listeners) {
        listener.onSubscribed?.(info);
        if (info.wasRecovering && !info.recovered) {
          listener.onGap?.();
        }
      }
    });
    entry.subs.set(channel, subEntry);
    sub.subscribe();
  }

  subEntry.listeners.add(typedHandlers);

  let disposed = false;
  if (!isNew && subEntry.sub.state === SubscriptionState.Subscribed) {
    const current = subEntry;
    queueMicrotask(() => {
      if (
        disposed ||
        entry.disposed ||
        !current.listeners.has(typedHandlers) ||
        current.sub.state !== SubscriptionState.Subscribed
      ) {
        return;
      }
      typedHandlers.onSubscribed?.({ wasRecovering: false, recovered: true });
    });
  }
  return () => {
    if (disposed) return;
    disposed = true;
    const current = entry.subs.get(channel);
    if (current) {
      current.listeners.delete(typedHandlers);
      if (current.listeners.size === 0) {
        entry.subs.delete(channel);
        current.sub.unsubscribe();
        entry.client.removeSubscription(current.sub);
      }
    }
    releasePool(wsPath, entry);
  };
}
