import { APIError } from "../api/client.ts";
import type { RealtimeWebSocketCtor } from "../api/realtime.ts";

export interface WebE2EEHostSessionLike {
  requestNodeApi<T>(
    fullPath: string,
    method: string,
    body?: unknown,
    signal?: AbortSignal,
  ): Promise<T>;
  fetchNodeBlob(
    fullPath: string,
    signal?: AbortSignal,
  ): Promise<{ blob: Blob; contentType: string }>;
  createWebSocket(rawUrl: string, protocols?: string | string[]): WebSocket;
}

function safeDecodeURIComponent(value: string): string {
  try {
    return decodeURIComponent(value);
  } catch {
    return value;
  }
}

/**
 * Extracts the target Cloud host ID embedded in Lever Web's transport paths:
 * - HTTP JSON / Blob / feature WebSockets: `/api/nodes/<hostId>/...`
 * - Centrifuge realtime WebSockets: `/api/spaces/<hostId>/realtime`
 */
export function extractHostIdFromCloudUrl(rawUrl: string): string | null {
  if (!rawUrl) return null;
  let pathname: string;
  try {
    const base =
      typeof location !== "undefined"
        ? location.href
        : "https://web-e2ee.invalid/";
    pathname = new URL(rawUrl, base).pathname;
  } catch {
    return null;
  }

  const nodeMatch = /^\/api\/nodes\/([^/]+)(?:\/|$)/.exec(pathname);
  if (nodeMatch?.[1]) {
    return safeDecodeURIComponent(nodeMatch[1]);
  }

  const realtimeMatch = /^\/api\/spaces\/([^/]+)\/realtime(?:\/|$)/.exec(
    pathname,
  );
  if (realtimeMatch?.[1]) {
    return safeDecodeURIComponent(realtimeMatch[1]);
  }

  return null;
}

function makeCloseEvent(code: number, reason: string): CloseEvent {
  if (typeof CloseEvent === "function") {
    return new CloseEvent("close", { code, reason, wasClean: false });
  }
  return Object.assign(new Event("close"), {
    code,
    reason,
    wasClean: false,
  }) as unknown as CloseEvent;
}

/**
 * Minimal closed WebSocket stand-in returned when a virtual WebSocket targets
 * a host whose E2EE tunnel is unavailable. Emits an async error + transient
 * close (`1006`) so Centrifuge backs off transiently and `nudgeRealtimeReconnect`
 * can immediately reconnect once the E2EE tunnel comes up.
 */
class DisconnectedE2EEWebSocket extends EventTarget {
  static readonly CONNECTING = 0;
  static readonly OPEN = 1;
  static readonly CLOSING = 2;
  static readonly CLOSED = 3;

  readonly CONNECTING = 0;
  readonly OPEN = 1;
  readonly CLOSING = 2;
  readonly CLOSED = 3;

  readonly url: string;
  readonly extensions = "";
  readonly bufferedAmount = 0;
  readonly protocol = "";
  binaryType: BinaryType = "blob";
  readyState: number = DisconnectedE2EEWebSocket.CONNECTING;

  onopen: ((this: WebSocket, ev: Event) => unknown) | null = null;
  onmessage: ((this: WebSocket, ev: MessageEvent) => unknown) | null = null;
  onerror: ((this: WebSocket, ev: Event) => unknown) | null = null;
  onclose: ((this: WebSocket, ev: CloseEvent) => unknown) | null = null;

  private closed = false;

  constructor(url: string, reason: string) {
    super();
    this.url = url;
    queueMicrotask(() => {
      if (this.closed) return;
      this.closed = true;
      this.readyState = DisconnectedE2EEWebSocket.CLOSED;
      const errEv = new Event("error");
      this.onerror?.call(this as unknown as WebSocket, errEv);
      this.dispatchEvent(errEv);
      const closeEv = makeCloseEvent(1006, reason);
      this.onclose?.call(this as unknown as WebSocket, closeEv);
      this.dispatchEvent(closeEv);
    });
  }

  send(_data: string | ArrayBufferLike | Blob | ArrayBufferView): void {
    // Disconnected stand-in drops writes silently.
  }

  close(code = 1000, reason = ""): void {
    if (this.closed) return;
    this.closed = true;
    this.readyState = DisconnectedE2EEWebSocket.CLOSED;
    const closeEv = makeCloseEvent(code, reason);
    this.onclose?.call(this as unknown as WebSocket, closeEv);
    this.dispatchEvent(closeEv);
  }
}

/**
 * Routes Cloud Web's 4 transport bindings (JSON API, binary blobs, feature
 * WebSockets, and Centrifuge realtime WebSockets) across multiple concurrent
 * `WebE2EEHostSession` tunnels keyed by `hostId`.
 */
export class WebE2EERouter {
  private readonly sessions = new Map<string, WebE2EEHostSessionLike>();
  private realtimeCtor: RealtimeWebSocketCtor | null = null;

  get size(): number {
    return this.sessions.size;
  }

  setSession(hostId: string, session: WebE2EEHostSessionLike): void {
    this.sessions.set(hostId, session);
  }

  getSession(hostId: string): WebE2EEHostSessionLike | undefined {
    return this.sessions.get(hostId);
  }

  deleteSession(hostId: string, expected?: WebE2EEHostSessionLike): boolean {
    if (expected && this.sessions.get(hostId) !== expected) {
      return false;
    }
    return this.sessions.delete(hostId);
  }

  clear(): void {
    this.sessions.clear();
  }

  private requireSession(rawUrl: string): WebE2EEHostSessionLike {
    const hostId = extractHostIdFromCloudUrl(rawUrl);
    if (!hostId) {
      throw new APIError("无法识别目标远端设备", 400);
    }
    const session = this.sessions.get(hostId);
    if (!session) {
      throw new APIError("目标远端设备当前未连接", 503);
    }
    return session;
  }

  requestNodeApi<T>(
    fullPath: string,
    method: string,
    body?: unknown,
    signal?: AbortSignal,
  ): Promise<T> {
    try {
      const session = this.requireSession(fullPath);
      return session.requestNodeApi<T>(fullPath, method, body, signal);
    } catch (err) {
      return Promise.reject(err);
    }
  }

  fetchNodeBlob(
    fullPath: string,
    signal?: AbortSignal,
  ): Promise<{ blob: Blob; contentType: string }> {
    try {
      const session = this.requireSession(fullPath);
      return session.fetchNodeBlob(fullPath, signal);
    } catch (err) {
      return Promise.reject(err);
    }
  }

  createWebSocket(rawUrl: string, protocols?: string | string[]): WebSocket {
    const hostId = extractHostIdFromCloudUrl(rawUrl);
    const session = hostId ? this.sessions.get(hostId) : undefined;
    if (!session) {
      const reason = hostId
        ? "目标远端设备当前未连接"
        : "无法识别目标远端设备";
      return new DisconnectedE2EEWebSocket(rawUrl, reason) as unknown as WebSocket;
    }
    return session.createWebSocket(rawUrl, protocols);
  }

  /**
   * Returns a single stable WebSocket constructor for Centrifuge's realtime
   * pool so individual hosts can join or leave without resetting other hosts'
   * pooled Centrifuge connections.
   */
  createRealtimeWebSocketConstructor(): RealtimeWebSocketCtor {
    if (!this.realtimeCtor) {
      const router = this;
      class RoutedE2EEWebSocket {
        static readonly CONNECTING = 0;
        static readonly OPEN = 1;
        static readonly CLOSING = 2;
        static readonly CLOSED = 3;

        constructor(url: string, protocols?: string | string[]) {
          return router.createWebSocket(
            url,
            protocols,
          ) as unknown as RoutedE2EEWebSocket;
        }
      }
      this.realtimeCtor =
        RoutedE2EEWebSocket as unknown as RealtimeWebSocketCtor;
    }
    return this.realtimeCtor;
  }
}
