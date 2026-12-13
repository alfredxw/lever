import { useCallback, useEffect, useRef, useState, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import {
  ClipboardPaste,
  Eye,
  Maximize2,
  Minimize2,
  Monitor,
  MousePointerClick,
  Plug,
  RefreshCw,
  Unplug,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import type RFB from "@novnc/novnc";
import {
  APIError,
  createApiWebSocket,
  hasApiWebSocketFactory,
} from "@/api/client";
import { useHost } from "@/api/hostContext";
import type { ScreenShareStatus } from "@/api/types.gen";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";

type ConnectionState =
  | "idle"
  | "connecting"
  | "auth"
  | "connected"
  | "disconnected";

function screenWebSocketURL(apiUrl: (path: string) => string, port: number): string {
  const raw = apiUrl(`/ports/${port}/connect`);
  const url = new URL(raw, window.location.origin);
  url.protocol = url.protocol === "https:" ? "wss:" : "ws:";
  return url.toString();
}

export default function ScreenSharePanel({
  visible,
  onFocus,
  headerStart,
}: {
  visible: boolean;
  onFocus: () => void;
  headerStart?: ReactNode;
}) {
  const { t } = useTranslation();
  const host = useHost();
  const peer = host.isRemote;
  const peerNodeId = host.id;

  const [connState, setConnState] = useState<ConnectionState>("idle");
  const [desktopName, setDesktopName] = useState("");
  const [errorMsg, setErrorMsg] = useState("");
  const [viewOnly, setViewOnly] = useState(true);
  const [scaleViewport, setScaleViewport] = useState(true);
  const [credTypes, setCredTypes] = useState<string[] | null>(null);
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [wantConnect, setWantConnect] = useState(peer);
  const [sessionKey, setSessionKey] = useState(0);

  const containerRef = useRef<HTMLDivElement>(null);
  const rfbRef = useRef<RFB | null>(null);
  const viewOnlyRef = useRef(viewOnly);
  const scaleViewportRef = useRef(scaleViewport);
  const securityErrorRef = useRef("");
  viewOnlyRef.current = viewOnly;
  scaleViewportRef.current = scaleViewport;

  useEffect(() => {
    setWantConnect(peer);
    setErrorMsg("");
    setCredTypes(null);
    setPassword("");
    setDesktopName("");
    setConnState("idle");
  }, [peer, peerNodeId]);

  const statusQuery = useQuery({
    queryKey: ["screen-share", peerNodeId],
    queryFn: ({ signal }) => host.api<ScreenShareStatus>("/screen-share", undefined, undefined, signal),
    enabled: visible,
    refetchInterval: visible && connState !== "connected" ? 10_000 : false,
    retry: false,
  });

  const status = statusQuery.data;
  const ready = !!status && status.listening && (!peer || status.enabled);
  const targetPort = status?.port || 5900;

  useEffect(() => {
    const rfb = rfbRef.current;
    if (!rfb) return;
    rfb.viewOnly = viewOnly;
    if (!viewOnly) {
      rfb.focus();
    }
  }, [viewOnly]);

  useEffect(() => {
    const rfb = rfbRef.current;
    if (!rfb) return;
    rfb.scaleViewport = scaleViewport;
    rfb.clipViewport = !scaleViewport;
  }, [scaleViewport]);

  const disconnect = useCallback(() => {
    setWantConnect(false);
    setCredTypes(null);
    setPassword("");
    rfbRef.current?.disconnect();
    rfbRef.current = null;
    setConnState("disconnected");
  }, []);

  const connect = useCallback(() => {
    setErrorMsg("");
    securityErrorRef.current = "";
    setCredTypes(null);
    setPassword("");
    setWantConnect(true);
    setSessionKey((k) => k + 1);
  }, []);

  useEffect(() => {
    if (!visible || !ready || !wantConnect) return;
    const container = containerRef.current;
    if (!container) return;

    let cancelled = false;
    securityErrorRef.current = "";
    setConnState("connecting");
    setErrorMsg("");
    setCredTypes(null);
    setDesktopName("");

    void (async () => {
      try {
        const { default: RFBClient } = await import("@novnc/novnc");
        if (cancelled || !containerRef.current) return;
        const wsUrl = screenWebSocketURL(host.apiUrl, targetPort);
        const rfb = new RFBClient(
          containerRef.current,
          hasApiWebSocketFactory() ? createApiWebSocket(wsUrl) : wsUrl,
          { shared: true },
        );
        rfb.viewOnly = viewOnlyRef.current;
        rfb.scaleViewport = scaleViewportRef.current;
        rfb.clipViewport = !scaleViewportRef.current;
        rfb.focusOnClick = true;
        rfb.showDotCursor = true;
        rfb.background = "";
        rfbRef.current = rfb;

        rfb.addEventListener("connect", () => {
          if (cancelled) return;
          setConnState("connected");
          setCredTypes(null);
          setPassword("");
          setErrorMsg("");
        });

        rfb.addEventListener("desktopname", (event) => {
          if (cancelled) return;
          const name = (event as CustomEvent<{ name?: string }>).detail?.name;
          if (name) setDesktopName(name);
        });

        rfb.addEventListener("credentialsrequired", (event) => {
          if (cancelled) return;
          const types = (event as CustomEvent<{ types?: string[] }>).detail
            ?.types ?? ["password"];
          setConnState("auth");
          setCredTypes(types);
        });

        rfb.addEventListener("securityfailure", (event) => {
          if (cancelled) return;
          const reason =
            (event as CustomEvent<{ reason?: string }>).detail?.reason || "";
          securityErrorRef.current = reason || t("screenShare.authFailed");
          setErrorMsg(securityErrorRef.current);
          setCredTypes(null);
          setPassword("");
        });

        rfb.addEventListener("disconnect", (event) => {
          if (cancelled) return;
          const clean = !!(event as CustomEvent<{ clean?: boolean }>).detail
            ?.clean;
          rfbRef.current = null;
          setCredTypes(null);
          setPassword("");
          setConnState("disconnected");
          if (securityErrorRef.current) {
            setErrorMsg(securityErrorRef.current);
          } else if (!clean) {
            setErrorMsg(t("screenShare.disconnected"));
          }
        });
      } catch (err) {
        if (cancelled) return;
        setConnState("disconnected");
        setErrorMsg(
          err instanceof Error ? err.message : t("screenShare.disconnected"),
        );
      }
    })();

    return () => {
      cancelled = true;
      const rfb = rfbRef.current;
      rfbRef.current = null;
      if (rfb) {
        try {
          rfb.disconnect();
        } catch {
          // Ignore teardown errors on already-closed sockets.
        }
      }
    };
  }, [visible, ready, wantConnect, sessionKey, targetPort, peerNodeId, host, t]);

  const handlePasteClipboard = useCallback(async () => {
    const rfb = rfbRef.current;
    if (!rfb || connState !== "connected") return;
    try {
      const text = await navigator.clipboard.readText();
      if (!text) return;
      rfb.clipboardPasteFrom(text);
      toast.success(t("screenShare.clipboardSent"));
    } catch {
      toast.error(t("screenShare.clipboardFailed"));
    }
  }, [connState, t]);

  const statusDot =
    connState === "connected"
      ? "bg-emerald-500"
      : connState === "connecting" || connState === "auth"
        ? "bg-amber-500"
        : "bg-muted-foreground/40";

  const statusLabel =
    connState === "connected"
      ? desktopName || t("screenShare.connected")
      : connState === "connecting"
        ? t("screenShare.connecting")
        : connState === "auth"
          ? t("screenShare.authRequired")
          : t("screenShare.disconnectedLabel");

  const statusErr = statusQuery.error;
  const setupHint =
    status?.os === "darwin"
      ? t("screenShare.setupMac")
      : t("screenShare.setupOther");

  return (
    <section
      className="browser-panel flex h-full min-h-0 flex-col"
      onMouseDown={onFocus}
    >
      <div className="browser-toolbar flex items-center gap-2 border-b border-border px-2 py-1.5">
        {headerStart}

        <div className="flex min-w-0 flex-1 items-center gap-1.5 text-xs text-muted-foreground">
          <span className={`size-1.5 shrink-0 rounded-full ${statusDot}`} />
          <span className="truncate">{statusLabel}</span>
          {status?.banner && connState !== "connected" && (
            <span className="hidden shrink-0 font-mono text-[11px] text-muted-foreground/70 sm:inline">
              {status.banner}
            </span>
          )}
        </div>

        <ToggleGroup
          type="single"
          variant="outline"
          size="sm"
          spacing={0}
          value={viewOnly ? "view" : "control"}
          onValueChange={(value) => {
            if (value === "view") setViewOnly(true);
            if (value === "control") setViewOnly(false);
          }}
          aria-label={t("screenShare.interactionMode")}
        >
          <ToggleGroupItem
            value="view"
            className="h-7 gap-1 px-2 text-xs"
            title={t("screenShare.viewOnly")}
          >
            <Eye size={13} />
            <span className="hidden sm:inline">{t("screenShare.viewOnly")}</span>
          </ToggleGroupItem>
          <ToggleGroupItem
            value="control"
            className="h-7 gap-1 px-2 text-xs"
            title={t("screenShare.control")}
          >
            <MousePointerClick size={13} />
            <span className="hidden sm:inline">{t("screenShare.control")}</span>
          </ToggleGroupItem>
        </ToggleGroup>

        <Button
          type="button"
          variant={scaleViewport ? "secondary" : "ghost"}
          size="icon-sm"
          title={t(scaleViewport ? "screenShare.actualSize" : "screenShare.fitWindow")}
          aria-label={t(
            scaleViewport ? "screenShare.actualSize" : "screenShare.fitWindow",
          )}
          aria-pressed={scaleViewport}
          onClick={() => setScaleViewport((v) => !v)}
        >
          {scaleViewport ? <Minimize2 size={14} /> : <Maximize2 size={14} />}
        </Button>

        {connState === "connected" && !viewOnly && (
          <Button
            type="button"
            variant="ghost"
            size="icon-sm"
            title={t("screenShare.pasteClipboard")}
            aria-label={t("screenShare.pasteClipboard")}
            onClick={() => void handlePasteClipboard()}
          >
            <ClipboardPaste size={14} />
          </Button>
        )}

        {connState === "connected" || connState === "connecting" || connState === "auth" ? (
          <Button
            type="button"
            variant="ghost"
            size="icon-sm"
            title={t("screenShare.disconnect")}
            aria-label={t("screenShare.disconnect")}
            onClick={disconnect}
          >
            <Unplug size={14} />
          </Button>
        ) : (
          <Button
            type="button"
            variant="ghost"
            size="icon-sm"
            title={t(ready ? "screenShare.connect" : "browser.reload")}
            aria-label={t(ready ? "screenShare.connect" : "browser.reload")}
            onClick={() => {
              if (ready) {
                connect();
              } else {
                void statusQuery.refetch();
              }
            }}
          >
            {ready ? <Plug size={14} /> : <RefreshCw size={14} />}
          </Button>
        )}
      </div>

      <div className="browser-canvas relative flex min-h-0 flex-1 items-center justify-center overflow-hidden bg-muted/20">
        <div
          ref={containerRef}
          className={`h-full w-full ${
            ready && wantConnect && (connState === "connected" || connState === "connecting" || connState === "auth")
              ? "block"
              : "hidden"
          }`}
        />

        {statusQuery.isLoading ? (
          <div className="text-xs text-muted-foreground">
            {t("screenShare.checking")}
          </div>
        ) : statusQuery.isError ? (
          <div className="flex max-w-md flex-col items-center gap-3 px-4 text-center text-sm text-muted-foreground">
            <Monitor size={24} />
            <p className="break-words">
              {statusErr instanceof APIError && statusErr.status === 404
                ? t("screenShare.hostUpgradeRequired")
                : statusErr instanceof Error
                  ? statusErr.message
                  : t("screenShare.statusError")}
            </p>
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={() => void statusQuery.refetch()}
            >
              {t("browser.reload")}
            </Button>
          </div>
        ) : peer && !status?.enabled ? (
          <div className="flex max-w-md flex-col items-center gap-3 px-4 text-center text-sm text-muted-foreground">
            <Monitor size={24} />
            <p>{t("screenShare.disabledOnHost")}</p>
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={() => void statusQuery.refetch()}
            >
              {t("browser.reload")}
            </Button>
          </div>
        ) : !status?.listening ? (
          <div className="flex max-w-md flex-col items-center gap-3 px-4 text-center text-sm text-muted-foreground">
            <Monitor size={24} />
            <p>{setupHint}</p>
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={() => void statusQuery.refetch()}
            >
              {t("browser.reload")}
            </Button>
          </div>
        ) : !wantConnect || connState === "disconnected" ? (
          <div className="flex max-w-md flex-col items-center gap-3 px-4 text-center text-sm text-muted-foreground">
            <Monitor size={24} />
            <p className="break-words">
              {errorMsg ||
                (peer
                  ? t("screenShare.readyRemote")
                  : t("screenShare.readyLocal"))}
            </p>
            {errorMsg && status.os === "darwin" && (
              <p className="text-xs text-muted-foreground/80">
                {t("screenShare.macAuthHint")}
              </p>
            )}
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={connect}
            >
              {t(errorMsg ? "screenShare.reconnect" : "screenShare.connect")}
            </Button>
          </div>
        ) : null}

        {connState === "connecting" && (
          <div className="pointer-events-none absolute inset-0 flex items-center justify-center bg-background/60 text-xs text-muted-foreground">
            {t("screenShare.connecting")}
          </div>
        )}

        {connState === "auth" && credTypes && (
          <div className="absolute inset-0 flex items-center justify-center bg-background/80 p-4 backdrop-blur-xs">
            <form
              className="flex w-full max-w-xs flex-col gap-3 rounded-lg border border-border bg-background p-4 shadow-sm"
              onSubmit={(e) => {
                e.preventDefault();
                const rfb = rfbRef.current;
                if (!rfb) return;
                const creds: { username?: string; password?: string } = {
                  password,
                };
                if (credTypes.includes("username")) {
                  creds.username = username.trim();
                }
                setPassword("");
                setConnState("connecting");
                setCredTypes(null);
                rfb.sendCredentials(creds);
              }}
            >
              <div className="text-sm font-medium text-foreground">
                {t("screenShare.authTitle")}
              </div>
              {status?.os === "darwin" && (
                <p className="text-xs text-muted-foreground">
                  {t("screenShare.macAuthHint")}
                </p>
              )}
              {credTypes.includes("username") && (
                <Input
                  type="text"
                  autoComplete="username"
                  autoFocus
                  placeholder={t("screenShare.username")}
                  value={username}
                  onChange={(e) => setUsername(e.target.value)}
                />
              )}
              {credTypes.includes("password") && (
                <Input
                  type="password"
                  autoComplete="current-password"
                  autoFocus={!credTypes.includes("username")}
                  placeholder={t("screenShare.password")}
                  value={password}
                  onChange={(e) => setPassword(e.target.value)}
                />
              )}
              <div className="flex justify-end gap-2 pt-1">
                <Button
                  type="button"
                  variant="ghost"
                  size="sm"
                  onClick={disconnect}
                >
                  {t("common.cancel")}
                </Button>
                <Button type="submit" size="sm">
                  {t("screenShare.connect")}
                </Button>
              </div>
            </form>
          </div>
        )}
      </div>
    </section>
  );
}
