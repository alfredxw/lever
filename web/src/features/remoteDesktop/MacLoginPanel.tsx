import { useCallback, useEffect, useRef, useState } from "react";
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
import { isReleaseShortcut, type DesktopStatus } from "./session";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";

type ConnectionState =
  | "idle"
  | "connecting"
  | "auth"
  | "connected"
  | "disconnected";

function systemWebSocketURL(apiUrl: (path: string) => string): string {
  const url = new URL(apiUrl("/remote-desktop/system"), window.location.origin);
  url.protocol = url.protocol === "https:" ? "wss:" : "ws:";
  return url.toString();
}

export default function MacLoginPanel({
  visible,
  onFocus,
  onBack,
}: {
  visible: boolean;
  onFocus: () => void;
  onBack: () => void;
}) {
  const { t } = useTranslation();
  const host = useHost();

  const [connState, setConnState] = useState<ConnectionState>("idle");
  const [desktopName, setDesktopName] = useState("");
  const [errorMsg, setErrorMsg] = useState("");
  const [viewOnly, setViewOnly] = useState(true);
  const [scaleViewport, setScaleViewport] = useState(true);
  const [credTypes, setCredTypes] = useState<string[] | null>(null);
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [wantConnect, setWantConnect] = useState(true);
  const [sessionKey, setSessionKey] = useState(0);

  const containerRef = useRef<HTMLDivElement>(null);
  const viewButton = useRef<HTMLButtonElement>(null);
  const rfbRef = useRef<RFB | null>(null);
  const connectedAt = useRef(0);
  const viewOnlyRef = useRef(viewOnly);
  const scaleViewportRef = useRef(scaleViewport);
  const securityErrorRef = useRef("");
  viewOnlyRef.current = viewOnly;
  scaleViewportRef.current = scaleViewport;

  const statusQuery = useQuery({
    queryKey: ["desktop-system", host.id],
    queryFn: ({ signal }) =>
      host.api<DesktopStatus>("/remote-desktop", undefined, undefined, signal),
    enabled: visible,
    refetchInterval: !visible ? false : connState === "connected" ? 2_000 : 10_000,
    retry: false,
  });

  const status = statusQuery.data;
  const enabled = status?.os === "darwin" && status.online && status.system;
  const ready = enabled && status.systemReady;

  useEffect(() => {
    if (visible && connState === "connected" && status?.resumeDesktop &&
        statusQuery.dataUpdatedAt > connectedAt.current && rfbRef.current)
      onBack();
  }, [visible, connState, status?.resumeDesktop, statusQuery.dataUpdatedAt, onBack]);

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
    setViewOnly(true);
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
    if (!visible || !ready || !wantConnect) {
      setViewOnly(true);
      setCredTypes(null);
      setPassword("");
      return;
    }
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
        const wsUrl = systemWebSocketURL(host.apiUrl);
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
          connectedAt.current = Date.now();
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
          securityErrorRef.current = reason || t("desktop.authFailed");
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
          setViewOnly(true);
          setConnState("disconnected");
          if (securityErrorRef.current) {
            setErrorMsg(securityErrorRef.current);
          } else if (!clean) {
            setErrorMsg(t("desktop.disconnected"));
          }
        });
      } catch (err) {
        if (cancelled) return;
        setConnState("disconnected");
        setErrorMsg(
          err instanceof Error ? err.message : t("desktop.disconnected"),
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
  }, [visible, ready, wantConnect, sessionKey, host, t]);

  const handlePasteClipboard = useCallback(async () => {
    const rfb = rfbRef.current;
    if (!rfb || connState !== "connected") return;
    try {
      const text = await navigator.clipboard.readText();
      if (!text) return;
      rfb.clipboardPasteFrom(text);
      toast.success(t("desktop.clipboardSent"));
    } catch {
      toast.error(t("desktop.clipboardFailed"));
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
      ? desktopName || t("desktop.connected")
      : connState === "connecting"
        ? t("desktop.connecting")
        : connState === "auth"
          ? t("desktop.authRequired")
          : t("desktop.disconnectedLabel");

  const statusErr = statusQuery.error;
  return (
    <section
      className="browser-panel flex h-full min-h-0 flex-col"
      onMouseDown={onFocus}
    >
      <div className="browser-toolbar flex items-center gap-2 border-b border-border px-2 py-1.5">
        <Button variant="ghost" size="sm" onClick={onBack}>
          {t("desktop.back")}
        </Button>

        <div className="flex min-w-0 flex-1 items-center gap-1.5 text-xs text-muted-foreground">
          <span className={`size-1.5 shrink-0 rounded-full ${statusDot}`} />
          <span className="truncate">{statusLabel}</span>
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
          aria-label={t("desktop.interactionMode")}
        >
          <ToggleGroupItem
            ref={viewButton}
            value="view"
            className="h-7 gap-1 px-2 text-xs"
            aria-label={t("desktop.viewOnly")}
            aria-keyshortcuts="Control+Alt+Escape"
            title={t("desktop.release")}
          >
            <Eye size={13} />
            <span className="hidden sm:inline">{t("desktop.viewOnly")}</span>
          </ToggleGroupItem>
          <ToggleGroupItem
            value="control"
            className="h-7 gap-1 px-2 text-xs"
            title={t("desktop.control")}
          >
            <MousePointerClick size={13} />
            <span className="hidden sm:inline">{t("desktop.control")}</span>
          </ToggleGroupItem>
        </ToggleGroup>

        <Button
          type="button"
          variant={scaleViewport ? "secondary" : "ghost"}
          size="icon-sm"
          title={t(scaleViewport ? "desktop.actualSize" : "desktop.fitWindow")}
          aria-label={t(
            scaleViewport ? "desktop.actualSize" : "desktop.fitWindow",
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
            title={t("desktop.pasteClipboard")}
            aria-label={t("desktop.pasteClipboard")}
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
            title={t("desktop.disconnect")}
            aria-label={t("desktop.disconnect")}
            onClick={disconnect}
          >
            <Unplug size={14} />
          </Button>
        ) : (
          <Button
            type="button"
            variant="ghost"
            size="icon-sm"
            title={t(ready ? "desktop.connect" : "browser.reload")}
            aria-label={t(ready ? "desktop.connect" : "browser.reload")}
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
          onKeyDownCapture={(e) => {
            if (viewOnly || !isReleaseShortcut(e)) return;
            e.preventDefault();
            e.stopPropagation();
            viewButton.current?.focus();
            setViewOnly(true);
          }}
          data-remote-keyboard={visible && !viewOnly && connState === "connected" ? "" : undefined}
          className={`h-full w-full ${
            ready && wantConnect && (connState === "connected" || connState === "connecting" || connState === "auth")
              ? "block"
              : "hidden"
          }`}
        />

        {statusQuery.isLoading ? (
          <div className="text-xs text-muted-foreground">
            {t("desktop.checking")}
          </div>
        ) : statusQuery.isError ? (
          <div className="flex max-w-md flex-col items-center gap-3 px-4 text-center text-sm text-muted-foreground">
            <Monitor size={24} />
            <p className="break-words">
              {statusErr instanceof APIError && statusErr.status === 404
                ? t("desktop.hostUpgradeRequired")
                : statusErr instanceof Error
                  ? statusErr.message
                  : t("desktop.statusError")}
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
        ) : !ready ? (
          <div className="flex max-w-md flex-col items-center gap-3 px-4 text-center text-sm text-muted-foreground">
            <Monitor size={24} />
            <p>{t(enabled ? "desktop.setupMac" : "desktop.loginOff")}</p>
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
            <p className="break-words">{errorMsg || t("desktop.readyRemote")}</p>
            {errorMsg && (
              <p className="text-xs text-muted-foreground/80">
                {t("desktop.macAuthHint")}
              </p>
            )}
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={connect}
            >
              {t(errorMsg ? "desktop.reconnect" : "desktop.connect")}
            </Button>
          </div>
        ) : null}

        {connState === "connecting" && (
          <div className="pointer-events-none absolute inset-0 flex items-center justify-center bg-background/60 text-xs text-muted-foreground">
            {t("desktop.connecting")}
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
                {t("desktop.authTitle")}
              </div>
              <p className="text-xs text-muted-foreground">
                {t(credTypes.includes("username") ? "desktop.macAuthHint" : "desktop.vncAuthHint")}
              </p>
              {credTypes.includes("username") && (
                <Input
                  type="text"
                  autoComplete="username"
                  autoFocus
                  placeholder={t("desktop.username")}
                  value={username}
                  onChange={(e) => setUsername(e.target.value)}
                />
              )}
              {credTypes.includes("password") && (
                <Input
                  type="password"
                  autoComplete="current-password"
                  autoFocus={!credTypes.includes("username")}
                  placeholder={t("desktop.password")}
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
                  {t("desktop.connect")}
                </Button>
              </div>
            </form>
          </div>
        )}
      </div>
    </section>
  );
}
