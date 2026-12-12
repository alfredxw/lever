import { APIError } from "@/api/client";
import type { ChannelHandlers } from "@/api/realtime";
import type { Device } from "@/api/hub.gen";
import {
  b64Decode,
  b64Encode,
  b64urlDecode,
  b64urlEncode,
  deriveWebE2EEKeys,
  encodeWireFrame,
  generateEphemeralP256,
  openWebE2EEPayload,
  sealWebE2EEPayload,
  signEd25519,
  utf8Bytes,
  verifyEd25519,
  webE2EECloudSignMessage,
  webE2EEGrantSignMessage,
  webE2EEPairSignMessage,
  webE2EEServerSignMessage,
  WireFrameDecoder,
  type BrowserEd25519Identity,
} from "./crypto";

export type WebE2EEStatus = "connecting" | "connected" | "reconnecting" | "error";

export type WebE2EEAuthConfig =
  | {
      mode: "cloud_ephemeral";
      accountId: string;
      deviceName: string;
      getConnectTarget: () => Promise<{ relayEndpoint: string; ticket: string }>;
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
}

interface PendingReq {
  resolve: (res: { status: number; headers: Record<string, string>; body: Uint8Array<ArrayBuffer> }) => void;
  reject: (err: Error) => void;
  timer: ReturnType<typeof setTimeout>;
}

const textDecoder = new TextDecoder();

function toRelayConnectWSUrl(endpoint: string, clientDeviceId: string, targetHostId: string): string {
  const normalized = endpoint.trim().replace(/\/+$/, "");
  const url = new URL(`${normalized}/relay/v1/connect`);
  url.protocol = url.protocol === "http:" ? "ws:" : "wss:";
  url.searchParams.set("deviceId", clientDeviceId);
  url.searchParams.set("targetHostId", targetHostId);
  url.searchParams.set("protocol", "web-e2ee-v1");
  return url.toString();
}

/**
 * End-to-end encrypted WebSocket session (`web-e2ee-v1`) between a browser
 * workbench and a remote Lever Host over a zero-knowledge Blind Relay.
 */
export class WebE2EEHostSession {
  readonly hostId: string;
  private readonly hostPub: Uint8Array<ArrayBuffer>;
  private readonly identity: BrowserEd25519Identity;
  private readonly auth: WebE2EEAuthConfig;
  private readonly onStatus?: (status: WebE2EEStatus, detail?: string) => void;
  private readonly onHostDescriptor?: (device: Device) => void;

  private ws: WebSocket | null = null;
  private c2sKey: CryptoKey | null = null;
  private s2cKey: CryptoKey | null = null;
  private c2sSeq = 0;
  private s2cSeq = 0;
  private sendChain: Promise<void> = Promise.resolve();

  private nextReqId = 1;
  private pending = new Map<number, PendingReq>();
  private subs = new Map<string, Set<ChannelHandlers<unknown>>>();

  private readyPromise: Promise<Device> | null = null;
  private hostDevice: Device | null = null;
  private cachedGrant: string | undefined;
  private disposed = false;
  private everConnected = false;
  private reconnectAttempt = 0;
  private reconnectTimer: ReturnType<typeof setTimeout> | null = null;
  private pingTimer: ReturnType<typeof setInterval> | null = null;

  constructor(opts: WebE2EESessionOptions) {
    this.hostId = opts.hostId;
    this.hostPub = opts.hostPublicKeyRaw;
    this.identity = opts.identity;
    this.auth = opts.auth;
    this.onStatus = opts.onStatus;
    this.onHostDescriptor = opts.onHostDescriptor;
    if (opts.auth.mode === "standalone" && opts.auth.grant) {
      this.cachedGrant = opts.auth.grant;
    }
  }

  connect(): Promise<Device> {
    if (this.hostDevice && this.ws?.readyState === WebSocket.OPEN && this.c2sKey) {
      return Promise.resolve(this.hostDevice);
    }
    if (this.readyPromise) return this.readyPromise;
    this.readyPromise = this.openTransport().finally(() => {
      this.readyPromise = null;
    });
    return this.readyPromise;
  }

  dispose() {
    this.disposed = true;
    if (this.reconnectTimer) {
      clearTimeout(this.reconnectTimer);
      this.reconnectTimer = null;
    }
    this.stopPing();
    this.failAllPending(new Error("session closed"));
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

  private stopPing() {
    if (this.pingTimer) {
      clearInterval(this.pingTimer);
      this.pingTimer = null;
    }
  }

  private failAllPending(err: Error) {
    for (const req of this.pending.values()) {
      clearTimeout(req.timer);
      req.reject(err);
    }
    this.pending.clear();
  }

  private scheduleReconnect() {
    if (this.disposed || this.reconnectTimer) return;
    this.reconnectAttempt++;
    const delayMs = Math.min(12_000, 700 * Math.pow(1.6, Math.min(this.reconnectAttempt - 1, 6)));
    this.onStatus?.("reconnecting");
    this.reconnectTimer = setTimeout(() => {
      this.reconnectTimer = null;
      if (this.disposed) return;
      void this.connect().catch(() => {
        this.scheduleReconnect();
      });
    }, delayMs);
  }

  private async openTransport(): Promise<Device> {
    if (this.disposed) throw new Error("session closed");
    this.onStatus?.(this.everConnected ? "reconnecting" : "connecting");

    let relayEndpoint: string;
    let ticket: string;
    if (this.auth.mode === "cloud_ephemeral") {
      const target = await this.auth.getConnectTarget();
      relayEndpoint = target.relayEndpoint;
      ticket = target.ticket;
    } else {
      relayEndpoint = this.auth.relayEndpoint;
      ticket = this.auth.relaySecret;
    }

    const wsUrl = toRelayConnectWSUrl(relayEndpoint, this.identity.deviceId, this.hostId);
    const eph = await generateEphemeralP256();
    const clientNonce = new Uint8Array(new ArrayBuffer(32));
    crypto.getRandomValues(clientNonce);
    const clientNonceB64 = b64urlEncode(clientNonce);

    let hello: Record<string, unknown>;
    if (this.cachedGrant) {
      const sig = await signEd25519(
        this.identity.privateKey,
        webE2EEGrantSignMessage(this.hostId, eph.publicKeyB64Url, clientNonceB64),
      );
      hello = {
        v: 1,
        clientEphemeralPub: eph.publicKeyB64Url,
        clientNonce: clientNonceB64,
        authMode: "grant",
        grant: this.cachedGrant,
        signature: b64urlEncode(sig),
      };
    } else if (this.auth.mode === "cloud_ephemeral") {
      const ts = Math.floor(Date.now() / 1000);
      const sig = await signEd25519(
        this.identity.privateKey,
        webE2EECloudSignMessage(
          this.auth.accountId,
          this.hostId,
          this.identity.deviceId,
          eph.publicKeyB64Url,
          clientNonceB64,
          ts,
        ),
      );
      hello = {
        v: 1,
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
        throw new Error("需要一次性配对码或有效授权以连接目标主机");
      }
      const sig = await signEd25519(
        this.identity.privateKey,
        webE2EEPairSignMessage(this.hostId, this.identity.deviceId, eph.publicKeyB64Url, clientNonceB64, code),
      );
      hello = {
        v: 1,
        clientEphemeralPub: eph.publicKeyB64Url,
        clientNonce: clientNonceB64,
        authMode: "pair",
        deviceId: this.identity.deviceId,
        name: this.auth.deviceName,
        publicKey: this.identity.publicKeyB64Url,
        code,
        signature: b64urlEncode(sig),
      };
    }

    const ws = new WebSocket(wsUrl, [`lever-ticket.${ticket}`]);
    ws.binaryType = "arraybuffer";

    const decoder = new WireFrameDecoder();
    let handshakeDone = false;
    let inboundChain: Promise<void> = Promise.resolve();

    await new Promise<void>((resolve, reject) => {
      let settled = false;
      const timer = setTimeout(() => {
        if (!settled) {
          settled = true;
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
          try {
            ws.close();
          } catch {
            /* ignore */
          }
          reject(err);
        }
      };

      ws.onopen = () => {
        try {
          ws.send(encodeWireFrame(utf8Bytes(JSON.stringify(hello))));
        } catch (err) {
          fail(err instanceof Error ? err : new Error(String(err)));
        }
      };

      ws.onerror = () => {
        fail(new Error("无法连接到盲中继或目标主机当前离线"));
      };

      ws.onclose = (ev) => {
        if (!settled) {
          fail(new Error(ev.reason || "中继连接已关闭"));
          return;
        }
        if (this.ws === ws) {
          this.ws = null;
          this.c2sKey = null;
          this.s2cKey = null;
          this.stopPing();
          this.failAllPending(new Error("连接已断开，正在重连"));
          if (!this.disposed) {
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
              if (!handshakeDone) {
                const sh = JSON.parse(textDecoder.decode(frame)) as {
                  ok?: boolean;
                  status?: number;
                  error?: string;
                  hostId?: string;
                  hostEphemeralPub?: string;
                  serverNonce?: string;
                  signature?: string;
                };
                if (!sh.ok) {
                  throw new Error(sh.error || `握手被拒绝 (${sh.status ?? 403})`);
                }
                if (
                  sh.hostId !== this.hostId ||
                  !sh.hostEphemeralPub ||
                  !sh.serverNonce ||
                  !sh.signature
                ) {
                  throw new Error("目标主机返回了无效的握手报文");
                }
                const hostEphRaw = b64urlDecode(sh.hostEphemeralPub);
                const serverNonceRaw = b64urlDecode(sh.serverNonce);
                const srvSigRaw = b64urlDecode(sh.signature);
                const verifyMsg = webE2EEServerSignMessage(
                  this.hostId,
                  eph.publicKeyB64Url,
                  clientNonceB64,
                  sh.hostEphemeralPub,
                  sh.serverNonce,
                );
                const valid = await verifyEd25519(this.hostPub, verifyMsg, srvSigRaw);
                if (!valid) {
                  throw new Error("目标主机身份签名校验失败（拒绝连接以防中间人攻击）");
                }
                const keys = await deriveWebE2EEKeys(
                  eph.privateKey,
                  hostEphRaw,
                  clientNonce,
                  serverNonceRaw,
                );
                this.ws = ws;
                this.c2sKey = keys.c2sKey;
                this.s2cKey = keys.s2cKey;
                this.c2sSeq = 0;
                this.s2cSeq = 0;
                this.sendChain = Promise.resolve();
                handshakeDone = true;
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

    // Fetch encrypted GET /host to retrieve NodeDescriptor + any issued grant.
    const hostRes = await this.sendEncryptedRequest("GET", "/host", undefined);
    if (hostRes.status !== 200) {
      throw new APIError(textDecoder.decode(hostRes.body) || "无法读取主机信息", hostRes.status);
    }
    const granted = hostRes.headers["x-lever-grant"];
    if (granted) {
      this.cachedGrant = granted;
      if (this.auth.mode === "standalone") {
        this.auth.onGrantIssued?.(granted);
      }
    }
    const dev = JSON.parse(textDecoder.decode(hostRes.body)) as Device;
    this.hostDevice = dev;
    this.reconnectAttempt = 0;
    const wasReconnecting = this.everConnected;
    this.everConnected = true;
    this.onHostDescriptor?.(dev);
    this.onStatus?.("connected");

    // Start encrypted keepalive ping and re-subscribe active realtime channels.
    this.stopPing();
    this.pingTimer = setInterval(() => {
      void this.sendEncryptedJSON({ type: "ping", ts: Date.now() }).catch(() => {});
    }, 25_000);

    for (const [channel, listeners] of this.subs.entries()) {
      if (listeners.size === 0) continue;
      void this.sendEncryptedJSON({ type: "sub", channel }).then(() => {
        if (wasReconnecting) {
          for (const l of listeners) {
            l.onSubscribed?.({ wasRecovering: true, recovered: false });
            l.onGap?.();
          }
        }
      });
    }

    return dev;
  }

  private async handleEncryptedFrame(frame: Uint8Array<ArrayBuffer>) {
    if (!this.s2cKey) return;
    this.s2cSeq++;
    const plain = await openWebE2EEPayload(this.s2cKey, this.s2cSeq, frame);
    const msg = JSON.parse(textDecoder.decode(plain)) as {
      type: string;
      id?: number;
      status?: number;
      headers?: Record<string, string>;
      bodyB64?: string;
      channel?: string;
      data?: unknown;
    };
    if (msg.type === "res" && typeof msg.id === "number") {
      const pending = this.pending.get(msg.id);
      if (!pending) return;
      this.pending.delete(msg.id);
      clearTimeout(pending.timer);
      const body = msg.bodyB64 ? b64Decode(msg.bodyB64) : new Uint8Array(new ArrayBuffer(0));
      pending.resolve({
        status: msg.status ?? 500,
        headers: msg.headers ?? {},
        body,
      });
    } else if (msg.type === "pub" && msg.channel) {
      const listeners = this.subs.get(msg.channel);
      if (!listeners) return;
      for (const listener of listeners) {
        try {
          listener.onMessage(msg.data);
        } catch {
          /* isolate listener error */
        }
      }
    } else if (msg.type === "sub_ok" && msg.channel) {
      const listeners = this.subs.get(msg.channel);
      if (!listeners) return;
      for (const listener of listeners) {
        listener.onSubscribed?.({ wasRecovering: false, recovered: true });
      }
    }
  }

  private sendEncryptedJSON(payload: unknown): Promise<void> {
    const run = async () => {
      if (!this.ws || this.ws.readyState !== WebSocket.OPEN || !this.c2sKey) {
        throw new Error("E2EE tunnel not connected");
      }
      this.c2sSeq++;
      const sealed = await sealWebE2EEPayload(
        this.c2sKey,
        this.c2sSeq,
        utf8Bytes(JSON.stringify(payload)),
      );
      this.ws.send(encodeWireFrame(sealed));
    };
    const next = this.sendChain.then(run, run);
    this.sendChain = next.catch(() => {});
    return next;
  }

  private async sendEncryptedRequest(
    method: string,
    path: string,
    body: unknown,
  ): Promise<{ status: number; headers: Record<string, string>; body: Uint8Array<ArrayBuffer> }> {
    const id = this.nextReqId++;
    const headers: Record<string, string> = {};
    let bodyB64: string | undefined;

    if (body !== undefined) {
      if (body instanceof FormData) {
        const encoded = new Response(body);
        const ct = encoded.headers.get("content-type");
        if (ct) headers["content-type"] = ct;
        const buf = new Uint8Array(await encoded.arrayBuffer());
        bodyB64 = b64Encode(buf);
      } else if (body instanceof Blob) {
        headers["content-type"] = body.type || "application/octet-stream";
        bodyB64 = b64Encode(new Uint8Array(await body.arrayBuffer()));
      } else if (body instanceof Uint8Array) {
        headers["content-type"] = "application/octet-stream";
        bodyB64 = b64Encode(body);
      } else if (body instanceof ArrayBuffer) {
        headers["content-type"] = "application/octet-stream";
        bodyB64 = b64Encode(new Uint8Array(body));
      } else {
        headers["content-type"] = "application/json";
        bodyB64 = b64Encode(utf8Bytes(JSON.stringify(body)));
      }
    }

    const resultPromise = new Promise<{
      status: number;
      headers: Record<string, string>;
      body: Uint8Array<ArrayBuffer>;
    }>((resolve, reject) => {
      const timer = setTimeout(() => {
        this.pending.delete(id);
        reject(new Error(`请求超时: ${method} ${path}`));
      }, 30_000);
      this.pending.set(id, { resolve, reject, timer });
    });

    try {
      await this.sendEncryptedJSON({
        type: "req",
        id,
        method: method.toUpperCase(),
        path,
        headers,
        ...(bodyB64 !== undefined ? { bodyB64 } : {}),
      });
    } catch (err) {
      const p = this.pending.get(id);
      if (p) {
        this.pending.delete(id);
        clearTimeout(p.timer);
      }
      throw err;
    }

    return resultPromise;
  }

  /**
   * Adapts Lever Web's `/api/nodes/<nodeId>/...` requests into encrypted
   * `/peer/v1/...` requests over the E2EE tunnel.
   */
  async requestNodeApi<T>(fullPath: string, method: string, body?: unknown): Promise<T> {
    await this.connect();
    const prefix = `/api/nodes/${encodeURIComponent(this.hostId)}`;
    let peerPath = fullPath;
    if (fullPath.startsWith(prefix)) {
      peerPath = `/peer/v1${fullPath.slice(prefix.length)}`;
    } else if (fullPath.startsWith("/api/nodes/")) {
      const rest = fullPath.slice("/api/nodes/".length);
      const slash = rest.indexOf("/");
      peerPath = slash >= 0 ? `/peer/v1${rest.slice(slash)}` : "/peer/v1/overview";
    } else if (!fullPath.startsWith("/peer/v1/")) {
      peerPath = `/peer/v1${fullPath.startsWith("/") ? "" : "/"}${fullPath}`;
    }

    const res = await this.sendEncryptedRequest(method, peerPath, body);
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

  async unpair(): Promise<void> {
    try {
      if (this.ws?.readyState === WebSocket.OPEN && this.c2sKey) {
        await this.sendEncryptedRequest("POST", "/unpair", undefined);
      }
    } catch {
      /* best-effort */
    }
  }

  subscribe(channel: string, handlers: ChannelHandlers<unknown>): () => void {
    let set = this.subs.get(channel);
    const isNew = !set;
    if (!set) {
      set = new Set();
      this.subs.set(channel, set);
    }
    set.add(handlers);

    if (isNew && this.ws?.readyState === WebSocket.OPEN && this.c2sKey) {
      void this.sendEncryptedJSON({ type: "sub", channel }).catch(() => {});
    }

    let disposed = false;
    return () => {
      if (disposed) return;
      disposed = true;
      const cur = this.subs.get(channel);
      if (!cur) return;
      cur.delete(handlers);
      if (cur.size === 0) {
        this.subs.delete(channel);
        if (this.ws?.readyState === WebSocket.OPEN && this.c2sKey) {
          void this.sendEncryptedJSON({ type: "unsub", channel }).catch(() => {});
        }
      }
    };
  }
}
