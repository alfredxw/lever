import { APIError } from "../api/client.ts";
import type { Device } from "../api/hub.gen.ts";
import { nudgeRealtimeReconnect } from "../api/realtime.ts";
import {
  b64urlDecode,
  b64urlEncode,
  buildWebE2EEClientAuthTranscript,
  buildWebE2EEClientTranscript,
  buildWebE2EEFullTranscript,
  concatBytes,
  decodeWebE2EEMuxFrame,
  decodeWebE2EEWSClose,
  deriveWebE2EEKeys,
  encodeWebE2EEMuxFrame,
  encodeWebE2EEWSClose,
  encodeWireFrame,
  generateEphemeralP256,
  openWebE2EEPayload,
  sealWebE2EEWireFrame,
  signEd25519,
  utf8Bytes,
  verifyEd25519,
  WEB_E2EE_CHUNK_BYTES,
  WEB_E2EE_FLAG_FIN,
  WEB_E2EE_FLAG_WS_BINARY,
  WEB_E2EE_FLAG_WS_TEXT,
  WEB_E2EE_FRAME_GOAWAY,
  WEB_E2EE_FRAME_PING,
  WEB_E2EE_FRAME_PONG,
  WEB_E2EE_FRAME_REQ_BODY,
  WEB_E2EE_FRAME_REQ_HEAD,
  WEB_E2EE_FRAME_RES_BODY,
  WEB_E2EE_FRAME_RES_HEAD,
  WEB_E2EE_FRAME_STREAM_RST,
  WEB_E2EE_FRAME_WS_CLOSE,
  WEB_E2EE_FRAME_WS_FRAME,
  WEB_E2EE_FRAME_WS_OPEN,
  WEB_E2EE_FRAME_WS_OPEN_OK,
  WEB_E2EE_GOAWAY_POLICY_DENIED,
  WEB_E2EE_GOAWAY_REVOKED,
  WEB_E2EE_PROTOCOL_VERSION,
  WireFrameDecoder,
  type BrowserEd25519Identity,
} from "./crypto.ts";

export type WebE2EEStatus = "connecting" | "connected" | "reconnecting" | "error";

export type WebE2EEAuthConfig =
  | {
      mode: "cloud_ephemeral";
      accountId: string;
      deviceName: string;
      getConnectTarget: () => Promise<{
        relayEndpoint: string;
        ticket: string;
        expiresAt?: string;
        reusable?: boolean;
      }>;
    }
  | {
      mode: "standalone";
      relayEndpoint: string;
      relaySecret: string;
      deviceName: string;
      pairCode?: string;
      grant?: string;
      onGrantIssued?: (grant: string) => void;
    };

export interface WebE2EESessionOptions {
  hostId: string;
  hostPublicKeyRaw: Uint8Array<ArrayBuffer>;
  identity: BrowserEd25519Identity;
  auth: WebE2EEAuthConfig;
  onStatus?: (status: WebE2EEStatus, detail?: string) => void;
  onHostDescriptor?: (device: Device) => void;
  onRtt?: (rttMs: number) => void;
}

export interface WebE2EEResponse {
  status: number;
  headers: Record<string, string[]>;
  body: Uint8Array<ArrayBuffer>;
}

interface PendingHTTPStream {
  status: number;
  headers: Record<string, string[]>;
  gotHead: boolean;
  chunks: Uint8Array<ArrayBuffer>[];
  resolve: (res: WebE2EEResponse) => void;
  reject: (err: Error) => void;
  idleTimer: ReturnType<typeof setTimeout>;
  resetIdle: () => void;
  cleanupAbort?: () => void;
}

const textDecoder = new TextDecoder();
const HTTP_IDLE_TIMEOUT_MS = 35_000;
const PING_INTERVAL_MS = 15_000;
const PONG_TIMEOUT_MS = 8_000;
const WAKE_PONG_TIMEOUT_MS = 6_000;
const WS_OPEN_TIMEOUT_MS = 10_000;
const MAX_CONCURRENT_HTTP_STREAMS = 12;
const BULK_BACKPRESSURE_BYTES = 512 * 1024;
const SUPPORTS_GZIP_DECODE = typeof DecompressionStream === "function";

function isTransientLeaseError(err: unknown): boolean {
  const msg = (err instanceof Error ? err.message : String(err)).toLowerCase();
  return (
    msg.includes("401") ||
    msg.includes("403") ||
    msg.includes("unauthorized") ||
    msg.includes("forbidden") ||
    msg.includes("ticket") ||
    msg.includes("expired") ||
    msg.includes("revoked") ||
    msg.includes("jwt")
  );
}

function isRetryableTunnelError(err: unknown): boolean {
  if (!err || err instanceof TerminalE2EEError || err instanceof APIError) return false;
  if (err instanceof DOMException && err.name === "AbortError") return false;
  const msg = err instanceof Error ? err.message : String(err);
  return (
    msg.includes("连接已断开") ||
    msg.includes("E2EE tunnel not connected") ||
    msg.includes("请求超时") ||
    msg.includes("中继连接已关闭")
  );
}

function hasIdempotentCommandId(body: unknown): boolean {
  return (
    typeof body === "object" &&
    body !== null &&
    !Array.isArray(body) &&
    typeof (body as Record<string, unknown>).commandId === "string" &&
    ((body as Record<string, unknown>).commandId as string).length > 0
  );
}

async function gunzipChunks(chunks: Uint8Array<ArrayBuffer>[]): Promise<Uint8Array<ArrayBuffer>> {
  const ds = new DecompressionStream("gzip");
  const stream = new Blob(chunks).stream().pipeThrough(ds);
  return new Uint8Array(await new Response(stream).arrayBuffer());
}

interface OutboundFrameTask {
  plain: Uint8Array<ArrayBuffer>;
  isBulk: boolean;
  resolve: () => void;
  reject: (err: Error) => void;
}

interface HttpSlotWaiter {
  resolve: () => void;
  reject: (err: Error) => void;
  cleanup?: () => void;
}

export class TerminalE2EEError extends Error {
  readonly status: number;
  constructor(message: string, status: number) {
    super(message);
    this.status = status;
  }
}

function isTerminalHandshakeStatus(status: number): boolean {
  return status >= 400 && status < 500 && status !== 408 && status !== 429;
}

function toRelayConnectWSUrl(endpoint: string, clientDeviceId: string, targetHostId: string): string {
  const normalized = endpoint.trim().replace(/\/+$/, "");
  const url = new URL(`${normalized}/relay/v1/connect`);
  url.protocol = url.protocol === "http:" ? "ws:" : "wss:";
  url.searchParams.set("deviceId", clientDeviceId);
  url.searchParams.set("targetHostId", targetHostId);
  // Keep outer Relay routing token "web-e2ee-v1" for Relay/Cloud compatibility;
  // the inner E2EE handshake negotiates v=2.
  url.searchParams.set("protocol", "web-e2ee-v1");
  return url.toString();
}

function firstHeader(headers: Record<string, string[]>, name: string): string | undefined {
  const vals = headers[name.toLowerCase()];
  return vals && vals.length > 0 ? vals[0] : undefined;
}

function makeCloseEvent(code: number, reason: string): CloseEvent {
  if (typeof CloseEvent === "function") {
    return new CloseEvent("close", { code, reason, wasClean: code === 1000 });
  }
  return Object.assign(new Event("close"), {
    code,
    reason,
    wasClean: code === 1000,
  }) as unknown as CloseEvent;
}

function makeMessageEvent(data: unknown): MessageEvent {
  if (typeof MessageEvent === "function") {
    return new MessageEvent("message", { data });
  }
  return Object.assign(new Event("message"), { data }) as unknown as MessageEvent;
}

function normalizePeerPath(fullPath: string, hostId: string): string {
  const prefix = `/api/nodes/${encodeURIComponent(hostId)}`;
  if (fullPath.startsWith(prefix)) {
    return `/peer/v1${fullPath.slice(prefix.length)}`;
  }
  if (fullPath.startsWith("/api/nodes/")) {
    const rest = fullPath.slice("/api/nodes/".length);
    const slash = rest.indexOf("/");
    return slash >= 0 ? `/peer/v1${rest.slice(slash)}` : "/peer/v1/overview";
  }
  if (fullPath.startsWith("/peer/v1/")) {
    return fullPath;
  }
  return `/peer/v1${fullPath.startsWith("/") ? "" : "/"}${fullPath}`;
}

function resolveWebSocketPeerPath(rawUrl: string, hostId: string): string {
  const base = typeof location !== "undefined" ? location.href : "https://web-e2ee.invalid/";
  const parsed = new URL(rawUrl, base);
  const path = parsed.pathname;
  const search = parsed.search;
  if (path === "/api/realtime" || /^\/api\/spaces\/[^/]+\/realtime$/.test(path)) {
    return `/peer/v1/realtime${search}`;
  }
  return `${normalizePeerPath(path, hostId)}${search}`;
}

/**
 * Browser WebSocket-compatible adapter multiplexed over a WebE2EEHostSession
 * virtual stream (`WS_OPEN` / `WS_FRAME` / `WS_CLOSE`). Works directly with
 * Centrifuge JS SDK (`options.websocket`), TerminalPane, RemotePreviewPanel,
 * and noVNC (`RFB`).
 */
export class E2EEWebSocket extends EventTarget {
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
  binaryType: BinaryType = "blob";
  protocol = "";
  readyState: number = E2EEWebSocket.CONNECTING;

  onopen: ((this: WebSocket, ev: Event) => unknown) | null = null;
  onmessage: ((this: WebSocket, ev: MessageEvent) => unknown) | null = null;
  onerror: ((this: WebSocket, ev: Event) => unknown) | null = null;
  onclose: ((this: WebSocket, ev: CloseEvent) => unknown) | null = null;

  private readonly session: WebE2EEHostSession;
  private readonly peerPath: string;
  private readonly protocols: string[];
  private streamId = 0;
  private openTimer: ReturnType<typeof setTimeout> | null = null;

  private clearOpenTimer(): void {
    if (this.openTimer) {
      clearTimeout(this.openTimer);
      this.openTimer = null;
    }
  }

  constructor(session: WebE2EEHostSession, url: string, protocols?: string | string[]) {
    super();
    this.session = session;
    this.url = url;
    this.peerPath = resolveWebSocketPeerPath(url, session.hostId);
    this.protocols = Array.isArray(protocols)
      ? protocols
      : typeof protocols === "string" && protocols.length > 0
        ? [protocols]
        : [];
    queueMicrotask(() => {
      void this.open();
    });
  }

  private async open(): Promise<void> {
    if (this.readyState !== E2EEWebSocket.CONNECTING) return;
    try {
      await this.session.connect();
      if (this.readyState !== E2EEWebSocket.CONNECTING) return;
      this.streamId = this.session._registerVirtualWS(this);
      this.clearOpenTimer();
      this.openTimer = setTimeout(() => {
        this.openTimer = null;
        if (this.readyState === E2EEWebSocket.CONNECTING) {
          this._handleError();
          this._handleRemoteClose(1006, "virtual websocket open timeout");
        }
      }, WS_OPEN_TIMEOUT_MS);
      await this.session._sendMuxFrame(
        WEB_E2EE_FRAME_WS_OPEN,
        0,
        this.streamId,
        utf8Bytes(JSON.stringify({ path: this.peerPath, protocols: this.protocols })),
      );
    } catch (err) {
      this.clearOpenTimer();
      const code = err instanceof TerminalE2EEError ? 3503 : 1006;
      const reason = err instanceof Error ? err.message : String(err);
      this._handleError();
      this._handleRemoteClose(code, reason);
    }
  }

  send(data: string | ArrayBufferLike | Blob | ArrayBufferView): void {
    if (this.readyState !== E2EEWebSocket.OPEN || this.streamId === 0) {
      throw new DOMException("WebSocket is not open", "InvalidStateError");
    }
    if (typeof data === "string") {
      void this.session
        ._sendMuxFrame(WEB_E2EE_FRAME_WS_FRAME, WEB_E2EE_FLAG_WS_TEXT, this.streamId, utf8Bytes(data))
        .catch(() => {
          this._handleError();
          this._handleRemoteClose(1006, "send failed");
        });
      return;
    }
    if (data instanceof Blob) {
      void data
        .arrayBuffer()
        .then((buf) => {
          if (this.readyState !== E2EEWebSocket.OPEN) return;
          return this.session._sendMuxFrame(
            WEB_E2EE_FRAME_WS_FRAME,
            WEB_E2EE_FLAG_WS_BINARY,
            this.streamId,
            new Uint8Array(buf),
          );
        })
        .catch(() => {
          this._handleError();
          this._handleRemoteClose(1006, "send failed");
        });
      return;
    }
    let bytes: Uint8Array;
    if (ArrayBuffer.isView(data)) {
      bytes = new Uint8Array(data.buffer, data.byteOffset, data.byteLength);
    } else {
      bytes = new Uint8Array(data);
    }
    void this.session
      ._sendMuxFrame(WEB_E2EE_FRAME_WS_FRAME, WEB_E2EE_FLAG_WS_BINARY, this.streamId, bytes)
      .catch(() => {
        this._handleError();
        this._handleRemoteClose(1006, "send failed");
      });
  }

  close(code = 1000, reason = ""): void {
    if (this.readyState === E2EEWebSocket.CLOSED || this.readyState === E2EEWebSocket.CLOSING) {
      return;
    }
    this.clearOpenTimer();
    const sid = this.streamId;
    this.readyState = E2EEWebSocket.CLOSING;
    if (sid !== 0) {
      this.session._unregisterVirtualWS(sid);
      this.streamId = 0;
      void this.session
        ._sendMuxFrame(WEB_E2EE_FRAME_WS_CLOSE, 0, sid, encodeWebE2EEWSClose(code, reason))
        .catch(() => {});
    }
    this.readyState = E2EEWebSocket.CLOSED;
    const ev = makeCloseEvent(code, reason);
    this.onclose?.call(this as unknown as WebSocket, ev);
    this.dispatchEvent(ev);
  }

  /** @internal */
  _handleOpenOK(protocol: string): void {
    if (this.readyState !== E2EEWebSocket.CONNECTING) return;
    this.clearOpenTimer();
    this.protocol = protocol;
    this.readyState = E2EEWebSocket.OPEN;
    const ev = new Event("open");
    this.onopen?.call(this as unknown as WebSocket, ev);
    this.dispatchEvent(ev);
  }

  /** @internal */
  _handleFrame(flags: number, payload: Uint8Array<ArrayBuffer>): void {
    if (this.readyState !== E2EEWebSocket.OPEN) return;
    let data: string | ArrayBuffer | Blob;
    if ((flags & WEB_E2EE_FLAG_WS_TEXT) !== 0) {
      data = textDecoder.decode(payload);
    } else if (this.binaryType === "arraybuffer") {
      data = payload.buffer.slice(payload.byteOffset, payload.byteOffset + payload.byteLength);
    } else {
      data = new Blob([payload]);
    }
    const ev = makeMessageEvent(data);
    this.onmessage?.call(this as unknown as WebSocket, ev);
    this.dispatchEvent(ev);
  }

  /** @internal */
  _handleError(): void {
    if (this.readyState === E2EEWebSocket.CLOSED) return;
    const ev = new Event("error");
    this.onerror?.call(this as unknown as WebSocket, ev);
    this.dispatchEvent(ev);
  }

  /** @internal */
  _handleRemoteClose(code: number, reason: string): void {
    if (this.readyState === E2EEWebSocket.CLOSED) return;
    this.clearOpenTimer();
    if (this.streamId !== 0) {
      this.session._unregisterVirtualWS(this.streamId);
      this.streamId = 0;
    }
    this.readyState = E2EEWebSocket.CLOSED;
    const ev = makeCloseEvent(code, reason);
    this.onclose?.call(this as unknown as WebSocket, ev);
    this.dispatchEvent(ev);
  }
}

/**
 * End-to-end encrypted WebSocket session (`web-e2ee` v2) between a browser
 * workbench and a remote Lever Host over a zero-knowledge Blind Relay.
 *
 * Carries both chunked binary HTTP requests/responses and virtual WebSocket
 * streams (Centrifuge realtime, Terminal, Remote Preview, System Login) over a
 * single full-transcript-authenticated AES-256-GCM tunnel.
 */
export class WebE2EEHostSession {
  readonly hostId: string;
  private readonly hostPub: Uint8Array<ArrayBuffer>;
  private readonly identity: BrowserEd25519Identity;
  private readonly auth: WebE2EEAuthConfig;
  private readonly onStatus?: (status: WebE2EEStatus, detail?: string) => void;
  private readonly onHostDescriptor?: (device: Device) => void;
  private readonly onRtt?: (rttMs: number) => void;
  private smoothedRttMs?: number;

  private ws: WebSocket | null = null;
  private connectingWs: WebSocket | null = null;
  private c2sKey: CryptoKey | null = null;
  private s2cKey: CryptoKey | null = null;
  private c2sSeq = 0;
  private s2cSeq = 0;
  private ctrlSendQueue: OutboundFrameTask[] = [];
  private dataSendQueue: OutboundFrameTask[] = [];
  private sendPumping = false;
  private lastInboundAt = 0;

  private nextStreamId = 1;
  private httpStreams = new Map<number, PendingHTTPStream>();
  private wsStreams = new Map<number, E2EEWebSocket>();
  private activeHttpStreams = 0;
  private httpSlotWaiters: HttpSlotWaiter[] = [];

  private readyPromise: Promise<Device> | null = null;
  private hostDevice: Device | null = null;
  private cachedGrant: string | undefined;
  private cachedConnectLease: {
    relayEndpoint: string;
    ticket: string;
    expiresAtMs: number;
  } | null = null;
  private lastDisconnectDetail: string | undefined;
  private disposed = false;
  private terminalError: string | null = null;
  private everConnected = false;
  private reconnectAttempt = 0;
  private reconnectTimer: ReturnType<typeof setTimeout> | null = null;
  private wakeTimer: ReturnType<typeof setTimeout> | null = null;
  private pingTimer: ReturnType<typeof setInterval> | null = null;
  private pongTimer: ReturnType<typeof setTimeout> | null = null;
  private cleanupBrowserEvents: () => void = () => {};

  constructor(opts: WebE2EESessionOptions) {
    this.hostId = opts.hostId;
    this.hostPub = opts.hostPublicKeyRaw;
    this.identity = opts.identity;
    this.auth = opts.auth;
    this.onStatus = opts.onStatus;
    this.onHostDescriptor = opts.onHostDescriptor;
    this.onRtt = opts.onRtt;
    if (opts.auth.mode === "standalone" && opts.auth.grant) {
      this.cachedGrant = opts.auth.grant;
    }

    if (typeof window !== "undefined" && typeof document !== "undefined") {
      const wake = (networkRecovered: boolean) => {
        if (this.disposed || this.terminalError) return;
        if (document.visibilityState === "hidden") return;
        if (this.ws?.readyState === WebSocket.OPEN && this.c2sKey) {
          if (networkRecovered || Date.now() - this.lastInboundAt > PING_INTERVAL_MS * 0.6) {
            this.sendKeepalivePing(true, WAKE_PONG_TIMEOUT_MS);
          }
          return;
        }
        if (networkRecovered && this.connectingWs) {
          // Abort a dial stranded on the previous network interface so a fresh
          // dial immediately runs on the new interface.
          const stuck = this.connectingWs;
          this.connectingWs = null;
          try {
            stuck.close();
          } catch {
            /* ignore */
          }
        }
        if (this.reconnectTimer) {
          clearTimeout(this.reconnectTimer);
          this.reconnectTimer = null;
        }
        if (this.wakeTimer) return;
        // Small random stagger avoids N simultaneous hosts stampeding on wake.
        const jitterMs = 40 + Math.floor(Math.random() * 220);
        this.wakeTimer = setTimeout(() => {
          this.wakeTimer = null;
          if (this.disposed || this.terminalError) return;
          this.reconnectAttempt = 0;
          void this.connect().catch((err) => {
            if (!(err instanceof TerminalE2EEError)) {
              this.scheduleReconnect();
            }
          });
        }, jitterMs);
      };
      const onOnline = () => wake(true);
      const onVisible = () => wake(false);
      const onOffline = () => {
        if (this.disposed || this.terminalError) return;
        if (this.reconnectTimer) {
          clearTimeout(this.reconnectTimer);
          this.reconnectTimer = null;
        }
        this.lastDisconnectDetail = "当前网络已离线，恢复后将自动重连";
        this.onStatus?.("reconnecting", this.lastDisconnectDetail);
      };
      window.addEventListener("online", onOnline);
      window.addEventListener("offline", onOffline);
      document.addEventListener("visibilitychange", onVisible);
      this.cleanupBrowserEvents = () => {
        window.removeEventListener("online", onOnline);
        window.removeEventListener("offline", onOffline);
        document.removeEventListener("visibilitychange", onVisible);
      };
    }
  }

  connect(): Promise<Device> {
    if (this.disposed) {
      return Promise.reject(new Error("session closed"));
    }
    if (this.terminalError) {
      return Promise.reject(new TerminalE2EEError(this.terminalError, 403));
    }
    if (this.hostDevice && this.ws?.readyState === WebSocket.OPEN && this.c2sKey) {
      return Promise.resolve(this.hostDevice);
    }
    if (this.readyPromise) return this.readyPromise;
    this.readyPromise = this.openTransport().finally(() => {
      this.readyPromise = null;
    });
    return this.readyPromise;
  }

  dispose(): void {
    this.disposed = true;
    this.cleanupBrowserEvents();
    if (this.reconnectTimer) {
      clearTimeout(this.reconnectTimer);
      this.reconnectTimer = null;
    }
    if (this.wakeTimer) {
      clearTimeout(this.wakeTimer);
      this.wakeTimer = null;
    }
    this.stopKeepalive();
    const closeErr = new Error("session closed");
    this.failSendQueues(closeErr);
    this.failHttpSlotWaiters(closeErr);
    this.failAllHTTPStreams(closeErr);
    this.closeAllVirtualWS(1000, "session closed");
    if (this.connectingWs && this.connectingWs !== this.ws) {
      try {
        this.connectingWs.close(1000, "client closed");
      } catch {
        /* ignore */
      }
      this.connectingWs = null;
    }
    if (this.ws) {
      try {
        this.ws.close(1000, "client closed");
      } catch {
        /* ignore */
      }
      this.ws = null;
    }
    this.c2sKey = null;
    this.s2cKey = null;
  }

  private stopKeepalive(): void {
    if (this.pingTimer) {
      clearInterval(this.pingTimer);
      this.pingTimer = null;
    }
    this.clearPongTimer();
  }

  private clearPongTimer(): void {
    if (this.pongTimer) {
      clearTimeout(this.pongTimer);
      this.pongTimer = null;
    }
  }

  invalidateConnectLease(): void {
    this.cachedConnectLease = null;
  }

  private sendKeepalivePing(force = false, timeoutMs = PONG_TIMEOUT_MS): void {
    if (!this.ws || this.ws.readyState !== WebSocket.OPEN || !this.c2sKey) return;
    // Browsers aggressively throttle timers in hidden tabs; avoid false 4000
    // ping timeouts while hidden and probe immediately on visibilitychange.
    if (
      !force &&
      typeof document !== "undefined" &&
      document.visibilityState === "hidden"
    ) {
      return;
    }
    if (!force && Date.now() - this.lastInboundAt < PING_INTERVAL_MS * 0.6) {
      return;
    }
    const activeWs = this.ws;
    const ts = new Uint8Array(new ArrayBuffer(8));
    new DataView(ts.buffer).setBigUint64(0, BigInt(Date.now()), false);
    if (!this.pongTimer) {
      this.pongTimer = setTimeout(() => {
        this.pongTimer = null;
        if (this.ws === activeWs) {
          try {
            activeWs.close(4000, "ping timeout");
          } catch {
            /* ignore */
          }
        }
      }, timeoutMs);
    }
    void this._sendMuxFrame(WEB_E2EE_FRAME_PING, 0, 0, ts).catch(() => {});
  }

  private failSendQueues(err: Error): void {
    const ctrl = this.ctrlSendQueue;
    const data = this.dataSendQueue;
    this.ctrlSendQueue = [];
    this.dataSendQueue = [];
    for (const task of ctrl) task.reject(err);
    for (const task of data) task.reject(err);
  }

  private failHttpSlotWaiters(err: Error): void {
    const waiters = this.httpSlotWaiters;
    this.httpSlotWaiters = [];
    for (const waiter of waiters) {
      waiter.cleanup?.();
      waiter.reject(err);
    }
  }

  private acquireHttpSlot(signal?: AbortSignal): Promise<void> {
    if (signal?.aborted) {
      return Promise.reject(new DOMException("The operation was aborted.", "AbortError"));
    }
    if (this.disposed) {
      return Promise.reject(new Error("session closed"));
    }
    if (this.activeHttpStreams < MAX_CONCURRENT_HTTP_STREAMS) {
      this.activeHttpStreams++;
      return Promise.resolve();
    }
    return new Promise<void>((resolve, reject) => {
      const waiter: HttpSlotWaiter = { resolve, reject };
      if (signal) {
        const onAbort = () => {
          const idx = this.httpSlotWaiters.indexOf(waiter);
          if (idx >= 0) this.httpSlotWaiters.splice(idx, 1);
          reject(new DOMException("The operation was aborted.", "AbortError"));
        };
        signal.addEventListener("abort", onAbort, { once: true });
        waiter.cleanup = () => signal.removeEventListener("abort", onAbort);
      }
      this.httpSlotWaiters.push(waiter);
    });
  }

  private releaseHttpSlot(): void {
    this.activeHttpStreams = Math.max(0, this.activeHttpStreams - 1);
    while (
      this.activeHttpStreams < MAX_CONCURRENT_HTTP_STREAMS &&
      this.httpSlotWaiters.length > 0
    ) {
      const next = this.httpSlotWaiters.shift()!;
      next.cleanup?.();
      this.activeHttpStreams++;
      next.resolve();
    }
  }

  private failAllHTTPStreams(err: Error): void {
    for (const stream of this.httpStreams.values()) {
      clearTimeout(stream.idleTimer);
      stream.cleanupAbort?.();
      stream.reject(err);
    }
    this.httpStreams.clear();
  }

  private closeAllVirtualWS(code: number, reason: string): void {
    const list = Array.from(this.wsStreams.values());
    this.wsStreams.clear();
    for (const ws of list) {
      ws._handleRemoteClose(code, reason);
    }
  }

  private markTerminalError(message: string, status: number): void {
    this.terminalError = message;
    if (this.reconnectTimer) {
      clearTimeout(this.reconnectTimer);
      this.reconnectTimer = null;
    }
    if (this.wakeTimer) {
      clearTimeout(this.wakeTimer);
      this.wakeTimer = null;
    }
    this.stopKeepalive();
    const termErr = new TerminalE2EEError(message, status);
    this.failSendQueues(termErr);
    this.failHttpSlotWaiters(termErr);
    this.failAllHTTPStreams(termErr);
    this.closeAllVirtualWS(3503, message);
    this.onStatus?.("error", message);
    const active = this.ws;
    this.ws = null;
    this.c2sKey = null;
    this.s2cKey = null;
    if (active) {
      try {
        active.close(1000, "revoked");
      } catch {
        /* ignore */
      }
    }
  }

  private scheduleReconnect(): void {
    if (this.disposed || this.terminalError || this.reconnectTimer) return;
    if (typeof navigator !== "undefined" && navigator.onLine === false) {
      this.lastDisconnectDetail = "当前网络已离线，恢复后将自动重连";
      this.onStatus?.("reconnecting", this.lastDisconnectDetail);
      return;
    }
    this.reconnectAttempt++;
    const baseMs = Math.min(12_000, 700 * Math.pow(1.6, Math.min(this.reconnectAttempt - 1, 6)));
    // ±25% random jitter prevents synchronized reconnect storms across N hosts.
    const delayMs = Math.round(baseMs * (0.75 + Math.random() * 0.5));
    this.onStatus?.("reconnecting", this.lastDisconnectDetail);
    this.reconnectTimer = setTimeout(() => {
      this.reconnectTimer = null;
      if (this.disposed || this.terminalError) return;
      void this.connect().catch((err) => {
        if (err instanceof TerminalE2EEError) return;
        this.scheduleReconnect();
      });
    }, delayMs);
  }

  private async openTransport(): Promise<Device> {
    if (this.disposed) throw new Error("session closed");
    if (this.terminalError) throw new TerminalE2EEError(this.terminalError, 403);
    this.onStatus?.(
      this.everConnected ? "reconnecting" : "connecting",
      this.everConnected ? this.lastDisconnectDetail : undefined,
    );

    const resolveTarget = async (
      allowCachedLease: boolean,
    ): Promise<{
      relayEndpoint: string;
      ticket: string;
      usedCachedLease: boolean;
      eph: Awaited<ReturnType<typeof generateEphemeralP256>>;
    }> => {
      if (this.auth.mode === "cloud_ephemeral") {
        const lease = allowCachedLease ? this.cachedConnectLease : null;
        if (lease && lease.expiresAtMs - Date.now() > 90_000) {
          const generated = await generateEphemeralP256();
          return {
            relayEndpoint: lease.relayEndpoint,
            ticket: lease.ticket,
            usedCachedLease: true,
            eph: generated,
          };
        }
        try {
          const [target, generated] = await Promise.all([
            this.auth.getConnectTarget(),
            generateEphemeralP256(),
          ]);
          const expMs = target.expiresAt ? Date.parse(target.expiresAt) : NaN;
          if (target.reusable && Number.isFinite(expMs)) {
            this.cachedConnectLease = {
              relayEndpoint: target.relayEndpoint,
              ticket: target.ticket,
              expiresAtMs: expMs,
            };
          } else {
            this.cachedConnectLease = null;
          }
          return {
            relayEndpoint: target.relayEndpoint,
            ticket: target.ticket,
            usedCachedLease: false,
            eph: generated,
          };
        } catch (err) {
          const msg = err instanceof Error ? err.message : String(err);
          this.lastDisconnectDetail = `云端控制面暂时不可达（${msg}）`;
          throw err;
        }
      }
      return {
        relayEndpoint: this.auth.relayEndpoint,
        ticket: this.auth.relaySecret,
        usedCachedLease: false,
        eph: await generateEphemeralP256(),
      };
    };

    let usedCachedLease = false;
    try {
      const firstTarget = await resolveTarget(true);
      usedCachedLease = firstTarget.usedCachedLease;
      return await this.openTransportWithTarget(firstTarget);
    } catch (err) {
      if (
        !(err instanceof TerminalE2EEError) &&
        !this.disposed &&
        this.auth.mode === "cloud_ephemeral" &&
        usedCachedLease &&
        isTransientLeaseError(err)
      ) {
        // Cached connect lease may have been rotated/revoked; evict and retry once immediately.
        this.cachedConnectLease = null;
        try {
          return await this.openTransportWithTarget(await resolveTarget(false));
        } catch (retryErr) {
          if (!(retryErr instanceof TerminalE2EEError) && !this.disposed) {
            this.scheduleReconnect();
          }
          throw retryErr;
        }
      }
      if (!(err instanceof TerminalE2EEError) && !this.disposed) {
        this.scheduleReconnect();
      }
      throw err;
    }
  }

  private async openTransportWithTarget(resolved: {
    relayEndpoint: string;
    ticket: string;
    usedCachedLease: boolean;
    eph: Awaited<ReturnType<typeof generateEphemeralP256>>;
  }): Promise<Device> {
    const { relayEndpoint, ticket, eph } = resolved;

    if (this.disposed) {
      throw new Error("session closed");
    }

    const wsUrl = toRelayConnectWSUrl(relayEndpoint, this.identity.deviceId, this.hostId);
    const clientNonce = new Uint8Array(new ArrayBuffer(32));
    crypto.getRandomValues(clientNonce);
    const clientNonceB64 = b64urlEncode(clientNonce);

    let hello: Record<string, unknown>;
    let clientTranscript: Uint8Array<ArrayBuffer>;
    let pendingPairAuth: { code: string; deviceName: string } | null = null;
    if (this.cachedGrant) {
      clientTranscript = buildWebE2EEClientTranscript({
        authMode: "grant",
        hostId: this.hostId,
        clientEphemeralPub: eph.publicKeyB64Url,
        clientNonce: clientNonceB64,
        grant: this.cachedGrant,
      });
      const sig = await signEd25519(this.identity.privateKey, clientTranscript);
      hello = {
        v: WEB_E2EE_PROTOCOL_VERSION,
        clientEphemeralPub: eph.publicKeyB64Url,
        clientNonce: clientNonceB64,
        authMode: "grant",
        grant: this.cachedGrant,
        signature: b64urlEncode(sig),
      };
    } else if (this.auth.mode === "cloud_ephemeral") {
      const ts = Math.floor(Date.now() / 1000);
      clientTranscript = buildWebE2EEClientTranscript({
        authMode: "cloud_ephemeral",
        hostId: this.hostId,
        clientEphemeralPub: eph.publicKeyB64Url,
        clientNonce: clientNonceB64,
        accountId: this.auth.accountId,
        deviceId: this.identity.deviceId,
        publicKey: this.identity.publicKeyB64Url,
        timestamp: ts,
      });
      const sig = await signEd25519(this.identity.privateKey, clientTranscript);
      hello = {
        v: WEB_E2EE_PROTOCOL_VERSION,
        clientEphemeralPub: eph.publicKeyB64Url,
        clientNonce: clientNonceB64,
        authMode: "cloud_ephemeral",
        accountId: this.auth.accountId,
        deviceId: this.identity.deviceId,
        name: this.auth.deviceName,
        publicKey: this.identity.publicKeyB64Url,
        timestamp: ts,
        signature: b64urlEncode(sig),
      };
    } else {
      const code = this.auth.pairCode?.trim() || "";
      if (!code) {
        const err = new TerminalE2EEError("需要一次性配对码或有效授权以连接目标主机", 403);
        this.markTerminalError(err.message, 403);
        throw err;
      }
      // 2-phase encrypted pairing: never send the pairing code or client identity
      // in plaintext before ECDH key agreement and host signature verification.
      clientTranscript = buildWebE2EEClientTranscript({
        authMode: "pair_e2ee",
        hostId: this.hostId,
        clientEphemeralPub: eph.publicKeyB64Url,
        clientNonce: clientNonceB64,
      });
      hello = {
        v: WEB_E2EE_PROTOCOL_VERSION,
        clientEphemeralPub: eph.publicKeyB64Url,
        clientNonce: clientNonceB64,
        authMode: "pair_e2ee",
      };
      pendingPairAuth = { code, deviceName: this.auth.deviceName };
    }

    if (this.disposed) {
      throw new Error("session closed");
    }

    const ws = new WebSocket(wsUrl, [`lever-ticket.${ticket}`]);
    ws.binaryType = "arraybuffer";
    this.connectingWs = ws;

    const decoder = new WireFrameDecoder();
    let handshakeState: "server_hello" | "server_auth" | "done" = "server_hello";
    let pendingKeys: { c2sKey: CryptoKey; s2cKey: CryptoKey } | null = null;
    let inboundChain: Promise<void> = Promise.resolve();

    await new Promise<void>((resolve, reject) => {
      let settled = false;
      const timer = setTimeout(() => {
        if (!settled) {
          settled = true;
          if (this.connectingWs === ws) this.connectingWs = null;
          try {
            ws.close();
          } catch {
            /* ignore */
          }
          reject(new Error("端到端握手超时，请确认目标电脑在线"));
        }
      }, 12_000);

      const fail = (err: Error) => {
        if (!settled) {
          settled = true;
          clearTimeout(timer);
          if (this.connectingWs === ws) this.connectingWs = null;
          try {
            ws.close();
          } catch {
            /* ignore */
          }
          if (err instanceof TerminalE2EEError) {
            this.markTerminalError(err.message, err.status);
          }
          reject(err);
        }
      };

      ws.onopen = () => {
        if (this.disposed) {
          fail(new Error("session closed"));
          return;
        }
        try {
          ws.send(encodeWireFrame(utf8Bytes(JSON.stringify(hello))));
        } catch (err) {
          fail(err instanceof Error ? err : new Error(String(err)));
        }
      };

      ws.onerror = () => {
        const msg = "本机无法连接到云端中继或目标电脑离线";
        this.lastDisconnectDetail = msg;
        fail(new Error(msg));
      };

      ws.onclose = (ev) => {
        if (this.connectingWs === ws) this.connectingWs = null;
        if (!settled) {
          const reason = ev.reason || "中继连接已关闭";
          this.lastDisconnectDetail = reason;
          fail(new Error(reason));
          return;
        }
        if (this.ws === ws) {
          this.ws = null;
          this.c2sKey = null;
          this.s2cKey = null;
          this.stopKeepalive();
          this.lastDisconnectDetail = ev.reason || "本机与云端中继连接已断开";
          const closeErr = this.terminalError
            ? new TerminalE2EEError(this.terminalError, 403)
            : new Error("连接已断开，正在重连");
          this.failSendQueues(closeErr);
          this.failAllHTTPStreams(closeErr);
          this.closeAllVirtualWS(this.terminalError ? 3503 : 1006, closeErr.message);
          if (!this.disposed && !this.terminalError) {
            this.scheduleReconnect();
          }
        }
      };

      ws.onmessage = (event) => {
        const chunk =
          event.data instanceof ArrayBuffer
            ? new Uint8Array(event.data)
            : typeof event.data === "string"
              ? utf8Bytes(event.data)
              : new Uint8Array(0);

        inboundChain = inboundChain
          .then(async () => {
            const frames = decoder.push(chunk);
            for (const frame of frames) {
              if (handshakeState === "server_hello") {
                const sh = JSON.parse(textDecoder.decode(frame)) as {
                  ok?: boolean;
                  status?: number;
                  error?: string;
                  hostId?: string;
                  spaceId?: string;
                  hostEphemeralPub?: string;
                  serverNonce?: string;
                  signature?: string;
                };
                if (!sh.ok) {
                  const status = sh.status ?? 403;
                  const msg = sh.error || `握手被拒绝 (${status})`;
                  if (isTerminalHandshakeStatus(status)) {
                    throw new TerminalE2EEError(msg, status);
                  }
                  throw new Error(msg);
                }
                if (
                  sh.hostId !== this.hostId ||
                  !sh.spaceId ||
                  !sh.hostEphemeralPub ||
                  !sh.serverNonce ||
                  !sh.signature
                ) {
                  throw new Error("目标主机返回了无效的握手报文");
                }
                const hostEphRaw = b64urlDecode(sh.hostEphemeralPub);
                const srvSigRaw = b64urlDecode(sh.signature);
                const fullTranscript = buildWebE2EEFullTranscript(
                  clientTranscript,
                  sh.spaceId,
                  sh.hostEphemeralPub,
                  sh.serverNonce,
                );
                const valid = await verifyEd25519(this.hostPub, fullTranscript, srvSigRaw);
                if (!valid) {
                  throw new TerminalE2EEError("目标主机身份签名校验失败（拒绝连接以防中间人攻击）", 403);
                }
                const keys = await deriveWebE2EEKeys(eph.privateKey, hostEphRaw, fullTranscript);
                if (this.disposed) {
                  throw new Error("session closed");
                }
                if (pendingPairAuth) {
                  const authTranscript = buildWebE2EEClientAuthTranscript(fullTranscript, {
                    deviceId: this.identity.deviceId,
                    publicKey: this.identity.publicKeyB64Url,
                    code: pendingPairAuth.code,
                  });
                  const authSig = await signEd25519(this.identity.privateKey, authTranscript);
                  const clientAuth = {
                    deviceId: this.identity.deviceId,
                    name: pendingPairAuth.deviceName,
                    publicKey: this.identity.publicKeyB64Url,
                    code: pendingPairAuth.code,
                    signature: b64urlEncode(authSig),
                  };
                  const authWire = await sealWebE2EEWireFrame(
                    keys.c2sKey,
                    1,
                    utf8Bytes(JSON.stringify(clientAuth)),
                  );
                  if (this.disposed || ws.readyState !== WebSocket.OPEN) {
                    throw new Error("session closed");
                  }
                  pendingKeys = keys;
                  handshakeState = "server_auth";
                  ws.send(authWire);
                  continue;
                }
                if (this.connectingWs === ws) this.connectingWs = null;
                this.ws = ws;
                this.c2sKey = keys.c2sKey;
                this.s2cKey = keys.s2cKey;
                this.c2sSeq = 0;
                this.s2cSeq = 0;
                this.lastInboundAt = Date.now();
                handshakeState = "done";
                if (!settled) {
                  settled = true;
                  clearTimeout(timer);
                  resolve();
                }
              } else if (handshakeState === "server_auth") {
                if (!pendingKeys) {
                  throw new Error("missing handshake session keys");
                }
                const plain = await openWebE2EEPayload(pendingKeys.s2cKey, 1, frame);
                const sa = JSON.parse(textDecoder.decode(plain)) as {
                  ok?: boolean;
                  status?: number;
                  error?: string;
                };
                if (!sa.ok) {
                  const status = sa.status ?? 403;
                  const msg = sa.error || `配对被拒绝 (${status})`;
                  if (isTerminalHandshakeStatus(status)) {
                    throw new TerminalE2EEError(msg, status);
                  }
                  throw new Error(msg);
                }
                if (this.disposed) {
                  throw new Error("session closed");
                }
                if (this.connectingWs === ws) this.connectingWs = null;
                this.ws = ws;
                this.c2sKey = pendingKeys.c2sKey;
                this.s2cKey = pendingKeys.s2cKey;
                this.c2sSeq = 1;
                this.s2cSeq = 1;
                this.lastInboundAt = Date.now();
                pendingKeys = null;
                handshakeState = "done";
                if (!settled) {
                  settled = true;
                  clearTimeout(timer);
                  resolve();
                }
              } else {
                await this.handleEncryptedFrame(frame);
              }
            }
          })
          .catch((err) => {
            const e = err instanceof Error ? err : new Error(String(err));
            if (!settled) {
              fail(e);
            } else {
              try {
                ws.close(1008, e.message);
              } catch {
                /* ignore */
              }
            }
          });
      };
    });

    if (this.disposed) {
      throw new Error("session closed");
    }

    const refreshHostDescriptor = async (notify = true): Promise<Device> => {
      const hostRes = await this.sendEncryptedRequest("GET", "/host", undefined);
      if (hostRes.status !== 200) {
        const msg = textDecoder.decode(hostRes.body) || "无法读取主机信息";
        if (hostRes.status === 401 || hostRes.status === 403) {
          this.markTerminalError(msg, hostRes.status);
          throw new TerminalE2EEError(msg, hostRes.status);
        }
        throw new APIError(msg, hostRes.status);
      }
      const granted = firstHeader(hostRes.headers, "x-lever-grant");
      if (granted) {
        this.cachedGrant = granted;
        if (this.auth.mode === "standalone") {
          this.auth.onGrantIssued?.(granted);
        }
      }
      const dev = JSON.parse(textDecoder.decode(hostRes.body)) as Device;
      this.hostDevice = dev;
      if (notify && !this.disposed) {
        this.onHostDescriptor?.(dev);
      }
      return dev;
    };

    const startKeepalive = () => {
      if (this.disposed) return;
      this.stopKeepalive();
      this.pingTimer = setInterval(() => {
        this.sendKeepalivePing();
      }, PING_INTERVAL_MS);
    };

    // Fast reconnect path: when the Host descriptor & grant are already cached,
    // unblock callers & virtual WebSockets immediately after E2EE handshake while
    // refreshing GET /host concurrently (saves 1 full RTT on every reconnect).
    if (this.everConnected && this.hostDevice && this.cachedGrant) {
      this.reconnectAttempt = 0;
      this.lastDisconnectDetail = undefined;
      this.onStatus?.("connected");
      nudgeRealtimeReconnect(this.hostId);
      startKeepalive();
      this.sendKeepalivePing(true, PONG_TIMEOUT_MS);
      void refreshHostDescriptor().catch(() => {
        /* terminal 401/403 already handled in refreshHostDescriptor */
      });
      return this.hostDevice;
    }

    // Initial connect: await encrypted GET /host, then emit descriptor + connected
    // synchronously in the same tick so React batches them into one render.
    const dev = await refreshHostDescriptor(false);
    if (this.disposed) {
      throw new Error("session closed");
    }
    this.reconnectAttempt = 0;
    this.lastDisconnectDetail = undefined;
    this.everConnected = true;
    this.onHostDescriptor?.(dev);
    this.onStatus?.("connected");
    nudgeRealtimeReconnect(this.hostId);
    startKeepalive();
    this.sendKeepalivePing(true, PONG_TIMEOUT_MS);
    return dev;
  }

  private async handleEncryptedFrame(frame: Uint8Array<ArrayBuffer>): Promise<void> {
    if (!this.s2cKey) return;
    this.s2cSeq++;
    const plain = await openWebE2EEPayload(this.s2cKey, this.s2cSeq, frame);
    // Any valid authenticated inbound frame proves liveness.
    this.lastInboundAt = Date.now();
    this.clearPongTimer();

    const mux = decodeWebE2EEMuxFrame(plain);
    switch (mux.type) {
      case WEB_E2EE_FRAME_PING:
        void this._sendMuxFrame(WEB_E2EE_FRAME_PONG, 0, 0, mux.payload).catch(() => {});
        return;

      case WEB_E2EE_FRAME_PONG: {
        if (mux.payload.byteLength >= 8) {
          const sentMs = Number(
            new DataView(
              mux.payload.buffer,
              mux.payload.byteOffset,
              8,
            ).getBigUint64(0, false),
          );
          const sample = Date.now() - sentMs;
          if (Number.isFinite(sample) && sample >= 1 && sample < 60_000) {
            this.smoothedRttMs =
              this.smoothedRttMs === undefined
                ? Math.round(sample)
                : Math.round(this.smoothedRttMs * 0.7 + sample * 0.3);
            this.onRtt?.(this.smoothedRttMs);
          }
        }
        return;
      }

      case WEB_E2EE_FRAME_GOAWAY: {
        let code = 1001;
        let reason = "";
        try {
          const parsed = JSON.parse(textDecoder.decode(mux.payload)) as { code?: number; reason?: string };
          if (typeof parsed.code === "number") code = parsed.code;
          if (typeof parsed.reason === "string") reason = parsed.reason;
        } catch {
          /* ignore */
        }
        if (code === WEB_E2EE_GOAWAY_REVOKED || code === WEB_E2EE_GOAWAY_POLICY_DENIED) {
          this.markTerminalError(reason || "设备授权已被宿主机撤销，请重新配对或登录", 403);
        } else if (this.ws) {
          try {
            this.ws.close(1001, reason || "host goaway");
          } catch {
            /* ignore */
          }
        }
        return;
      }

      case WEB_E2EE_FRAME_RES_HEAD: {
        const st = this.httpStreams.get(mux.streamId);
        if (!st) return;
        st.resetIdle();
        const parsed = JSON.parse(textDecoder.decode(mux.payload)) as {
          status?: number;
          headers?: Record<string, string[]>;
        };
        st.status = parsed.status ?? 500;
        st.headers = parsed.headers ?? {};
        st.gotHead = true;
        if ((mux.flags & WEB_E2EE_FLAG_FIN) !== 0) {
          this.finishHTTPStream(mux.streamId, st);
        }
        return;
      }

      case WEB_E2EE_FRAME_RES_BODY: {
        const st = this.httpStreams.get(mux.streamId);
        if (!st) return;
        st.resetIdle();
        if (mux.payload.byteLength > 0) {
          st.chunks.push(mux.payload);
        }
        if ((mux.flags & WEB_E2EE_FLAG_FIN) !== 0) {
          this.finishHTTPStream(mux.streamId, st);
        }
        return;
      }

      case WEB_E2EE_FRAME_STREAM_RST: {
        const st = this.httpStreams.get(mux.streamId);
        if (!st) return;
        this.httpStreams.delete(mux.streamId);
        clearTimeout(st.idleTimer);
        st.cleanupAbort?.();
        let status = 502;
        let message = "stream reset";
        try {
          const parsed = JSON.parse(textDecoder.decode(mux.payload)) as { status?: number; error?: string };
          if (typeof parsed.status === "number" && parsed.status > 0) status = parsed.status;
          if (typeof parsed.error === "string" && parsed.error) message = parsed.error;
        } catch {
          /* ignore */
        }
        st.reject(new APIError(message, status));
        return;
      }

      case WEB_E2EE_FRAME_WS_OPEN_OK: {
        const vws = this.wsStreams.get(mux.streamId);
        if (!vws) return;
        let protocol = "";
        try {
          const parsed = JSON.parse(textDecoder.decode(mux.payload)) as { protocol?: string };
          if (typeof parsed.protocol === "string") protocol = parsed.protocol;
        } catch {
          /* ignore */
        }
        vws._handleOpenOK(protocol);
        return;
      }

      case WEB_E2EE_FRAME_WS_FRAME: {
        const vws = this.wsStreams.get(mux.streamId);
        if (!vws) return;
        vws._handleFrame(mux.flags, mux.payload);
        return;
      }

      case WEB_E2EE_FRAME_WS_CLOSE: {
        const vws = this.wsStreams.get(mux.streamId);
        if (!vws) return;
        const { code, reason } = decodeWebE2EEWSClose(mux.payload);
        vws._handleRemoteClose(code, reason);
        return;
      }
    }
  }

  private finishHTTPStream(streamId: number, st: PendingHTTPStream): void {
    this.httpStreams.delete(streamId);
    clearTimeout(st.idleTimer);
    st.cleanupAbort?.();
    const encoding = firstHeader(st.headers, "content-encoding")?.toLowerCase();
    const hasBytes = st.chunks.some((c) => c.byteLength > 0);
    if (encoding === "gzip" && hasBytes && SUPPORTS_GZIP_DECODE) {
      // Decompress chunks directly without an intermediate concatBytes copy.
      void gunzipChunks(st.chunks).then(
        (body) =>
          st.resolve({
            status: st.status,
            headers: st.headers,
            body,
          }),
        (err) => st.reject(err instanceof Error ? err : new Error(String(err))),
      );
      return;
    }
    const rawBody = st.chunks.length === 1 ? st.chunks[0] : concatBytes(...st.chunks);
    st.resolve({
      status: st.status,
      headers: st.headers,
      body: rawBody,
    });
  }

  /** @internal */
  _sendMuxFrame(type: number, flags: number, streamId: number, payload?: Uint8Array): Promise<void> {
    const plain = encodeWebE2EEMuxFrame(type, flags, streamId, payload);
    const isBulk = type === WEB_E2EE_FRAME_REQ_BODY;
    return new Promise<void>((resolve, reject) => {
      const task: OutboundFrameTask = { plain, isBulk, resolve, reject };
      if (isBulk) {
        this.dataSendQueue.push(task);
      } else {
        this.ctrlSendQueue.push(task);
      }
      if (!this.sendPumping) {
        void this.pumpSendQueues();
      }
    });
  }

  private async pumpSendQueues(): Promise<void> {
    this.sendPumping = true;
    try {
      while (this.ctrlSendQueue.length > 0 || this.dataSendQueue.length > 0) {
        // Prioritize control / interactive frames ahead of bulk REQ_BODY uploads.
        let task = this.ctrlSendQueue.shift();
        if (!task) {
          if (
            this.ws &&
            this.ws.readyState === WebSocket.OPEN &&
            this.ws.bufferedAmount > BULK_BACKPRESSURE_BYTES
          ) {
            await new Promise<void>((resolve) => setTimeout(resolve, 16));
            continue;
          }
          task = this.dataSendQueue.shift();
        }
        if (!task) break;
        if (!this.ws || this.ws.readyState !== WebSocket.OPEN || !this.c2sKey) {
          task.reject(new Error("E2EE tunnel not connected"));
          continue;
        }
        try {
          const ws = this.ws;
          const key = this.c2sKey;
          const seq = ++this.c2sSeq;
          const wireFrame = await sealWebE2EEWireFrame(key, seq, task.plain);
          if (this.ws !== ws || this.c2sKey !== key || ws.readyState !== WebSocket.OPEN) {
            task.reject(new Error("E2EE tunnel not connected"));
            continue;
          }
          ws.send(wireFrame);
          task.resolve();
        } catch (err) {
          task.reject(err instanceof Error ? err : new Error(String(err)));
        }
      }
    } finally {
      this.sendPumping = false;
    }
  }

  /** @internal */
  _registerVirtualWS(ws: E2EEWebSocket): number {
    const id = this.nextStreamId++;
    this.wsStreams.set(id, ws);
    return id;
  }

  /** @internal */
  _unregisterVirtualWS(streamId: number): void {
    this.wsStreams.delete(streamId);
  }

  createWebSocket(rawUrl: string, protocols?: string | string[]): WebSocket {
    return new E2EEWebSocket(this, rawUrl, protocols) as unknown as WebSocket;
  }

  createWebSocketConstructor(): new (url: string, protocols?: string | string[]) => WebSocket {
    const session = this;
    return class BoundE2EEWebSocket extends E2EEWebSocket {
      constructor(url: string, protocols?: string | string[]) {
        super(session, url, protocols);
      }
    } as unknown as new (url: string, protocols?: string | string[]) => WebSocket;
  }

  private async sendEncryptedRequest(
    method: string,
    path: string,
    body: unknown,
    signal?: AbortSignal,
  ): Promise<WebE2EEResponse> {
    if (signal?.aborted) {
      throw new DOMException("The operation was aborted.", "AbortError");
    }
    await this.acquireHttpSlot(signal);
    try {
      if (signal?.aborted) {
        throw new DOMException("The operation was aborted.", "AbortError");
      }
      const streamId = this.nextStreamId++;
      const headers: Record<string, string> = {};
      if (SUPPORTS_GZIP_DECODE && path.startsWith("/peer/v1/")) {
        headers["accept-encoding"] = "gzip";
      }
      let bodyBytes: Uint8Array | undefined;

      if (body !== undefined) {
        if (body instanceof FormData) {
          const encoded = new Response(body);
          const ct = encoded.headers.get("content-type");
          if (ct) headers["content-type"] = ct;
          bodyBytes = new Uint8Array(await encoded.arrayBuffer());
        } else if (body instanceof Blob) {
          headers["content-type"] = body.type || "application/octet-stream";
          bodyBytes = new Uint8Array(await body.arrayBuffer());
        } else if (body instanceof Uint8Array) {
          headers["content-type"] = "application/octet-stream";
          bodyBytes = body;
        } else if (body instanceof ArrayBuffer) {
          headers["content-type"] = "application/octet-stream";
          bodyBytes = new Uint8Array(body);
        } else {
          headers["content-type"] = "application/json";
          bodyBytes = utf8Bytes(JSON.stringify(body));
        }
      }
      if (signal?.aborted) {
        throw new DOMException("The operation was aborted.", "AbortError");
      }

      const resultPromise = new Promise<WebE2EEResponse>((resolve, reject) => {
        const armTimeout = () =>
          setTimeout(() => {
            const cur = this.httpStreams.get(streamId);
            if (!cur) return;
            this.httpStreams.delete(streamId);
            cur.cleanupAbort?.();
            void this._sendMuxFrame(WEB_E2EE_FRAME_STREAM_RST, 0, streamId).catch(() => {});
            reject(new Error(`请求超时: ${method} ${path}`));
          }, HTTP_IDLE_TIMEOUT_MS);

        const entry: PendingHTTPStream = {
          status: 500,
          headers: {},
          gotHead: false,
          chunks: [],
          resolve,
          reject,
          idleTimer: armTimeout(),
          resetIdle() {
            clearTimeout(this.idleTimer);
            this.idleTimer = armTimeout();
          },
        };

        if (signal) {
          const onAbort = () => {
            const cur = this.httpStreams.get(streamId);
            if (!cur) return;
            this.httpStreams.delete(streamId);
            clearTimeout(cur.idleTimer);
            void this._sendMuxFrame(WEB_E2EE_FRAME_STREAM_RST, 0, streamId).catch(() => {});
            reject(new DOMException("The operation was aborted.", "AbortError"));
          };
          signal.addEventListener("abort", onAbort, { once: true });
          entry.cleanupAbort = () => signal.removeEventListener("abort", onAbort);
        }

        this.httpStreams.set(streamId, entry);
      });

      try {
        const hasBody = Boolean(bodyBytes && bodyBytes.byteLength > 0);
        await this._sendMuxFrame(
          WEB_E2EE_FRAME_REQ_HEAD,
          hasBody ? 0 : WEB_E2EE_FLAG_FIN,
          streamId,
          utf8Bytes(JSON.stringify({ method: method.toUpperCase(), path, headers })),
        );
        if (hasBody && bodyBytes) {
          for (let off = 0; off < bodyBytes.byteLength; off += WEB_E2EE_CHUNK_BYTES) {
            if (signal?.aborted) {
              throw new DOMException("The operation was aborted.", "AbortError");
            }
            const end = Math.min(off + WEB_E2EE_CHUNK_BYTES, bodyBytes.byteLength);
            const isLast = end === bodyBytes.byteLength;
            await this._sendMuxFrame(
              WEB_E2EE_FRAME_REQ_BODY,
              isLast ? WEB_E2EE_FLAG_FIN : 0,
              streamId,
              bodyBytes.subarray(off, end),
            );
          }
        }
      } catch (err) {
        const cur = this.httpStreams.get(streamId);
        if (cur) {
          this.httpStreams.delete(streamId);
          clearTimeout(cur.idleTimer);
          cur.cleanupAbort?.();
        }
        // Attach a noop catch so an unhandled rejection cannot fire if aborted concurrently.
        void resultPromise.catch(() => {});
        throw err;
      }

      return await resultPromise;
    } finally {
      this.releaseHttpSlot();
    }
  }

  /**
   * Adapts Lever Web's `/api/nodes/<nodeId>/...` requests into chunked
   * encrypted `/peer/v1/...` requests over the E2EE tunnel.
   */
  async requestNodeApi<T>(
    fullPath: string,
    method: string,
    body?: unknown,
    signal?: AbortSignal,
  ): Promise<T> {
    const upperMethod = method.toUpperCase();
    const peerPath = normalizePeerPath(fullPath, this.hostId);
    const canRetryOnDrop =
      upperMethod === "GET" ||
      upperMethod === "HEAD" ||
      hasIdempotentCommandId(body);

    const runOnce = async (): Promise<WebE2EEResponse> => {
      await this.connect();
      return await this.sendEncryptedRequest(method, peerPath, body, signal);
    };

    let res: WebE2EEResponse;
    try {
      res = await runOnce();
    } catch (err) {
      if (
        !canRetryOnDrop ||
        signal?.aborted ||
        this.disposed ||
        !isRetryableTunnelError(err)
      ) {
        throw err;
      }
      // Tunnel dropped mid-request: retry once after reconnection completes.
      res = await runOnce();
    }
    const text = textDecoder.decode(res.body);
    if (res.status < 200 || res.status >= 300) {
      let message = text;
      let code: string | undefined;
      try {
        const parsed = JSON.parse(text);
        if (typeof parsed?.error === "string") message = parsed.error;
        if (typeof parsed?.code === "string") code = parsed.code;
      } catch {
        /* plain error text */
      }
      throw new APIError(message || `HTTP ${res.status}`, res.status, code);
    }
    if (!text) return undefined as T;
    return JSON.parse(text) as T;
  }

  /**
   * Fetches binary resources (attachments, avatars, workspace images, downloads)
   * over the chunked encrypted channel without Base64 expansion.
   */
  async fetchNodeBlob(
    fullPath: string,
    signal?: AbortSignal,
  ): Promise<{ blob: Blob; contentType: string }> {
    const fetchOnce = async (): Promise<WebE2EEResponse> => {
      await this.connect();
      let peerPath = normalizePeerPath(fullPath, this.hostId);
      let res = await this.sendEncryptedRequest("GET", peerPath, undefined, signal);
      for (let hops = 0; hops < 3 && res.status >= 300 && res.status < 400; hops += 1) {
        const loc = firstHeader(res.headers, "location");
        if (!loc) break;
        const resolved = new URL(loc, `http://peer.invalid${peerPath}`);
        peerPath = `${resolved.pathname}${resolved.search}`;
        res = await this.sendEncryptedRequest("GET", peerPath, undefined, signal);
      }
      return res;
    };

    let res: WebE2EEResponse;
    try {
      res = await fetchOnce();
    } catch (err) {
      if (signal?.aborted || this.disposed || !isRetryableTunnelError(err)) {
        throw err;
      }
      res = await fetchOnce();
    }
    if (res.status < 200 || res.status >= 300) {
      const text = textDecoder.decode(res.body);
      throw new APIError(text || `HTTP ${res.status}`, res.status);
    }
    const contentType = firstHeader(res.headers, "content-type") || "application/octet-stream";
    return {
      blob: new Blob([res.body], { type: contentType }),
      contentType,
    };
  }

  async unpair(): Promise<void> {
    try {
      if (this.ws?.readyState === WebSocket.OPEN && this.c2sKey) {
        await this.sendEncryptedRequest("POST", "/unpair", undefined);
      }
    } catch {
      /* best-effort */
    }
  }
}
