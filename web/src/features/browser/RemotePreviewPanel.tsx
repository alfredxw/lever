import { CaptureTools } from "./CaptureTools";
import { useCallback, useEffect, useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import {
  ArrowLeft,
  ArrowRight,
  Camera,
  Globe,
  Monitor,
  MousePointer2,
  RefreshCw,
  RotateCw,
  Smartphone,
  X,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { createApiWebSocket } from "@/api/client";
import { useHost } from "@/api/hostContext";
import type { BrowserElement } from "@/api/desktop";
import type { DiscoveredPort } from "@/api/types.gen";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { useEventCallback } from "@/hooks/useEventCallback";
import { browserAddress } from "./browserAddress";
import type { BrowserContext } from "./BrowserPanel";
import ScreenSharePanel from "./ScreenSharePanel";

function toWebSocketURL(
  apiUrl: (path: string) => string,
  path: string,
  params: Record<string, string>,
) {
  const raw = apiUrl(path);
  const url = new URL(raw, window.location.origin);
  url.protocol = url.protocol === "https:" ? "wss:" : "ws:";
  for (const [k, v] of Object.entries(params)) {
    if (v) url.searchParams.set(k, v);
  }
  return url.toString();
}

function decodeDataUrlToFile(dataUrl: string, filename: string): File {
  const commaIdx = dataUrl.indexOf(",");
  const b64 = commaIdx >= 0 ? dataUrl.slice(commaIdx + 1) : dataUrl;
  const bin = atob(b64);
  const bytes = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) {
    bytes[i] = bin.charCodeAt(i);
  }
  return new File([bytes], filename, { type: "image/png" });
}

export default function RemotePreviewPanel({
  initialUrl,
  visible,
  onLocation,
  onFocus,
  onAdd,
}: {
  initialUrl: string;
  visible: boolean;
  onLocation: (url: string, title: string) => void;
  onFocus: () => void;
  onAdd?: (context: BrowserContext) => void;
}) {
  const { t } = useTranslation();
  const host = useHost();
  const peerNodeId = host.id;
  const [url, setUrl] = useState(initialUrl);
  const [draft, setDraft] = useState<string | null>(null);
  const [mobile, setMobile] = useState(false);
  const [connected, setConnected] = useState(false);
  const [connecting, setConnecting] = useState(false);
  const [errorMsg, setErrorMsg] = useState("");
  const [picking, setPicking] = useState(false);
  const [picked, setPicked] = useState<BrowserElement | null>(null);
  const [sessionKey, setSessionKey] = useState(0);
  const [hasShown, setHasShown] = useState(visible);
  const [mode, setMode] = useState<"preview" | "screen">("preview");

  const canvasRef = useRef<HTMLCanvasElement>(null);
  const wsRef = useRef<WebSocket | null>(null);
  const viewportRef = useRef({ width: 1280, height: 800 });
  const titleRef = useRef("");
  const urlRef = useRef(url);
  urlRef.current = url;

  const handleLocation = useEventCallback(onLocation);
  const handleAdd = useEventCallback((ctx: BrowserContext) => {
    onAdd?.(ctx);
  });

  useEffect(() => {
    if (visible && !hasShown) {
      setHasShown(true);
    }
  }, [visible, hasShown]);

  // Follow external URL updates (e.g. clicking a new PortChip into an open Browser tab).
  useEffect(() => {
    if (initialUrl && initialUrl !== urlRef.current) {
      const normalized = browserAddress(initialUrl);
      if (!normalized) return;
      setMode("preview");
      setUrl(normalized);
      setErrorMsg("");
      const ws = wsRef.current;
      if (ws && ws.readyState === WebSocket.OPEN) {
        ws.send(JSON.stringify({ type: "navigate", url: normalized }));
      } else {
        setSessionKey((k) => k + 1);
      }
    }
  }, [initialUrl]);

  const ports = useQuery({
    queryKey: ["discovered-ports", peerNodeId],
    queryFn: ({ signal }) => host.api<DiscoveredPort[]>("/ports", undefined, undefined, signal),
    enabled: visible && mode === "preview",
    refetchInterval: visible && mode === "preview" ? 15_000 : false,
    retry: false,
  });

  const send = useCallback((payload: Record<string, unknown>) => {
    const ws = wsRef.current;
    if (ws && ws.readyState === WebSocket.OPEN) {
      ws.send(JSON.stringify(payload));
    }
  }, []);

  const connectTo = useCallback(
    (targetUrl: string) => {
      const normalized = browserAddress(targetUrl);
      if (!normalized) {
        toast.error(t("browser.invalid"));
        return;
      }
      setUrl(normalized);
      setDraft(null);
      setErrorMsg("");
      if (wsRef.current && wsRef.current.readyState === WebSocket.OPEN) {
        send({ type: "navigate", url: normalized });
      } else {
        setSessionKey((k) => k + 1);
      }
    },
    [send, t],
  );

  // Keep the headless preview session alive across transient tab switches until
  // this Browser tab itself unmounts or explicitly reconnects.
  useEffect(() => {
    const targetUrl = urlRef.current;
    if (!hasShown || !targetUrl || mode !== "preview") return;
    let active = true;
    const width = mobile ? 390 : 1280;
    const height = mobile ? 844 : 800;
    viewportRef.current = { width, height };
    setConnecting(true);
    setConnected(false);
    setErrorMsg("");

    // Note: apiUrl("/preview/connect") automatically produces "/api/preview/connect"
    // locally and "/api/nodes/{nodeId}/preview/connect" in Peer / Hub mode.
    const ws = createApiWebSocket(
      toWebSocketURL(host.apiUrl, "/preview/connect", {
        url: targetUrl,
        width: String(width),
        height: String(height),
      }),
    );
    ws.binaryType = "arraybuffer";
    wsRef.current = ws;

    ws.onopen = () => {
      if (!active) return;
      setConnected(true);
      setConnecting(false);
    };

    ws.onmessage = async (event) => {
      if (!active) return;
      if (event.data instanceof ArrayBuffer) {
        const bytes = new Uint8Array(event.data);
        if (bytes.length > 1 && bytes[0] === 0x01) {
          const blob = new Blob([bytes.subarray(1)], { type: "image/jpeg" });
          try {
            const bitmap = await createImageBitmap(blob);
            const canvas = canvasRef.current;
            if (canvas && active) {
              if (
                canvas.width !== bitmap.width ||
                canvas.height !== bitmap.height
              ) {
                canvas.width = bitmap.width;
                canvas.height = bitmap.height;
              }
              const ctx = canvas.getContext("2d");
              ctx?.drawImage(bitmap, 0, 0);
            }
            bitmap.close();
          } catch {
            // Drop corrupted frame
          }
        }
        return;
      }
      if (typeof event.data === "string") {
        try {
          const msg = JSON.parse(event.data) as {
            type: string;
            url?: string;
            title?: string;
            error?: string;
            dataUrl?: string;
            element?: BrowserElement;
          };
          if (msg.type === "state" || msg.type === "ready") {
            if (msg.url) {
              setUrl(msg.url);
              const nextTitle = msg.title || titleRef.current || msg.url;
              titleRef.current = nextTitle;
              handleLocation(msg.url, nextTitle);
            }
          } else if (msg.type === "error" && msg.error) {
            setErrorMsg(msg.error);
          } else if (msg.type === "picked" && msg.element) {
            setPicking(false);
            setPicked(msg.element);
          } else if (msg.type === "screenshot" && msg.dataUrl) {
            handleAdd({
              file: decodeDataUrlToFile(msg.dataUrl, "preview-screenshot.png"),
            });
            toast.success(t("browser.capture"));
          }
        } catch {
          // Ignore malformed JSON
        }
      }
    };

    ws.onerror = () => {
      if (!active) return;
      setConnecting(false);
      setConnected(false);
      setErrorMsg(t("browser.remoteDisconnected"));
    };

    ws.onclose = () => {
      if (!active) return;
      setConnecting(false);
      setConnected(false);
    };

    return () => {
      active = false;
      wsRef.current = null;
      ws.close();
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [hasShown, sessionKey, peerNodeId, mode]);

  useEffect(() => {
    const width = mobile ? 390 : 1280;
    const height = mobile ? 844 : 800;
    viewportRef.current = { width, height };
    send({ type: "resize", width, height, mobile });
  }, [mobile, send]);

  function mapCoords(e: React.MouseEvent<HTMLCanvasElement>) {
    const canvas = canvasRef.current;
    if (!canvas) return { x: 0, y: 0 };
    const rect = canvas.getBoundingClientRect();
    const scaleX = viewportRef.current.width / Math.max(1, rect.width);
    const scaleY = viewportRef.current.height / Math.max(1, rect.height);
    return {
      x: Math.round((e.clientX - rect.left) * scaleX),
      y: Math.round((e.clientY - rect.top) * scaleY),
    };
  }

  const buttonName = (b: number) =>
    b === 2 ? "right" : b === 1 ? "middle" : "left";

  const modeToggle = (
    <ToggleGroup
      type="single"
      variant="outline"
      size="sm"
      spacing={0}
      value={mode}
      onValueChange={(value) => {
        if (value === "preview" || value === "screen") {
          setMode(value);
        }
      }}
      aria-label={t("browser.mode")}
    >
      <ToggleGroupItem
        value="preview"
        className="h-7 gap-1 px-2 text-xs"
        title={t("browser.modePreview")}
      >
        <Globe size={13} />
        <span className="hidden sm:inline">{t("browser.modePreview")}</span>
      </ToggleGroupItem>
      <ToggleGroupItem
        value="screen"
        className="h-7 gap-1 px-2 text-xs"
        title={t("browser.modeScreen")}
      >
        <Monitor size={13} />
        <span className="hidden sm:inline">{t("browser.modeScreen")}</span>
      </ToggleGroupItem>
    </ToggleGroup>
  );

  if (mode === "screen") {
    return (
      <ScreenSharePanel
        visible={visible}
        onFocus={onFocus}
        headerStart={modeToggle}
      />
    );
  }

  return (
    <section
      className="browser-panel flex h-full min-h-0 flex-col"
      onMouseDown={onFocus}
    >
      <div className="browser-toolbar flex items-center gap-1 border-b border-border px-2 py-1.5">
        {modeToggle}
        <Button
          type="button"
          variant="ghost"
          size="icon-sm"
          title={t("browser.back")}
          aria-label={t("browser.back")}
          disabled={!connected}
          onClick={() => send({ type: "back" })}
        >
          <ArrowLeft size={14} />
        </Button>
        <Button
          type="button"
          variant="ghost"
          size="icon-sm"
          title={t("browser.forward")}
          aria-label={t("browser.forward")}
          disabled={!connected}
          onClick={() => send({ type: "forward" })}
        >
          <ArrowRight size={14} />
        </Button>
        <Button
          type="button"
          variant="ghost"
          size="icon-sm"
          title={t("browser.reload")}
          aria-label={t("browser.reload")}
          onClick={() =>
            connected ? send({ type: "reload" }) : setSessionKey((k) => k + 1)
          }
        >
          <RotateCw size={14} />
        </Button>

        <form
          className="flex min-w-0 flex-1 items-center gap-1"
          onSubmit={(e) => {
            e.preventDefault();
            connectTo(draft ?? url);
          }}
        >
          <Input
            className="h-7 min-w-0 flex-1 text-xs"
            value={draft ?? url}
            aria-label={t("browser.address")}
            placeholder={t("browser.address")}
            onChange={(e) => setDraft(e.target.value)}
            onBlur={() => setDraft(null)}
          />
        </form>

        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <Button
              type="button"
              variant="outline"
              size="sm"
              className="h-7 gap-1 px-2 text-xs"
              onClick={() => void ports.refetch()}
            >
              <Globe size={13} />
              <span>{t("browser.ports")}</span>
              {ports.data && ports.data.length > 0 && (
                <span className="text-muted-foreground">
                  ({ports.data.length})
                </span>
              )}
            </Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end" className="w-64">
            <DropdownMenuLabel className="flex items-center justify-between text-xs">
              <span>{t("browser.discoveredPorts")}</span>
              <Button
                type="button"
                variant="ghost"
                size="icon-xs"
                aria-label={t("browser.reload")}
                onClick={() => void ports.refetch()}
              >
                <RefreshCw size={12} />
              </Button>
            </DropdownMenuLabel>
            <DropdownMenuSeparator />
            {!ports.data?.length ? (
              <div className="px-2 py-3 text-center text-xs text-muted-foreground">
                {t("browser.noPorts")}
              </div>
            ) : (
              ports.data.map((p) => (
                <DropdownMenuItem
                  key={p.port}
                  onSelect={() => connectTo(p.url)}
                  className="flex items-center justify-between gap-2 text-xs"
                >
                  <span className="truncate font-medium">
                    :{p.port} {p.title || p.process || "HTTP"}
                  </span>
                  <span className="shrink-0 text-[11px] text-muted-foreground">
                    {p.http ? "HTTP" : "TCP"}
                  </span>
                </DropdownMenuItem>
              ))
            )}
          </DropdownMenuContent>
        </DropdownMenu>

        <Button
          type="button"
          variant={mobile ? "secondary" : "ghost"}
          size="icon-sm"
          title={t("browser.phone")}
          aria-label={t("browser.phone")}
          aria-pressed={mobile}
          onClick={() => setMobile((v) => !v)}
        >
          <Smartphone size={14} />
        </Button>

        {onAdd && (
          <>
            <Button
              type="button"
              variant={picking ? "secondary" : "ghost"}
              size="icon-sm"
              title={t(picking ? "browser.cancelPick" : "browser.pick")}
              aria-label={t(picking ? "browser.cancelPick" : "browser.pick")}
              aria-pressed={picking}
              disabled={!connected}
              onClick={() => {
                if (picking) {
                  setPicking(false);
                  send({ type: "cancelPick" });
                } else {
                  setPicking(true);
                  send({ type: "pick" });
                }
              }}
            >
              <MousePointer2 size={14} />
            </Button>
            {visible && (
              <CaptureTools
                disabled={!connected || picking}
                frame={async () => {
                  const c = canvasRef.current;
                  if (!c?.width) throw new Error(t("browser.recordFailed"));
                  return c;
                }}
                add={(file) => handleAdd({ file })}
              />
            )}
            <Button
              type="button"
              variant="ghost"
              size="icon-sm"
              title={t("browser.capture")}
              aria-label={t("browser.capture")}
              disabled={!connected}
              onClick={() => send({ type: "screenshot" })}
            >
              <Camera size={14} />
            </Button>
          </>
        )}
      </div>

      {picked && (
        <div className="browser-selection flex items-center gap-2 border-b border-border bg-muted/40 px-3 py-1.5 text-xs">
          <MousePointer2 size={14} />
          <span className="min-w-0 flex-1 truncate" title={picked.selector}>
            {picked.tag} {picked.text}
          </span>
          <Button
            size="sm"
            disabled={!onAdd}
            onClick={() => {
              handleAdd({ element: picked });
              setPicked(null);
            }}
          >
            {t("files.addToChat")}
          </Button>
          <Button
            type="button"
            variant="ghost"
            size="icon-sm"
            title={t("common.cancel")}
            aria-label={t("common.cancel")}
            onClick={() => setPicked(null)}
          >
            <X size={14} />
          </Button>
        </div>
      )}

      <div className="browser-canvas relative flex min-h-0 flex-1 items-center justify-center overflow-auto bg-muted/20 p-2">
        {!url ? (
          <div className="flex max-w-sm flex-col items-center gap-3 text-center text-sm text-muted-foreground">
            <Globe size={24} />
            <p>{t("browser.remoteEmpty")}</p>
            {ports.data && ports.data.length > 0 && (
              <div className="flex flex-wrap justify-center gap-1.5">
                {ports.data
                  .filter((p) => p.http)
                  .slice(0, 6)
                  .map((p) => (
                    <Button
                      key={p.port}
                      type="button"
                      variant="outline"
                      size="sm"
                      onClick={() => connectTo(p.url)}
                    >
                      localhost:{p.port}
                      {p.title ? ` · ${p.title.slice(0, 18)}` : ""}
                    </Button>
                  ))}
              </div>
            )}
          </div>
        ) : errorMsg ? (
          <div className="flex max-w-md flex-col items-center gap-2.5 text-center text-sm text-muted-foreground">
            <Globe size={24} />
            <p className="break-words">{errorMsg}</p>
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={() => setSessionKey((k) => k + 1)}
            >
              {t("browser.reload")}
            </Button>
          </div>
        ) : (
          <canvas
            ref={canvasRef}
            tabIndex={0}
            className="max-h-full max-w-full cursor-default rounded border border-border bg-background shadow-sm outline-none"
            style={mobile ? { maxWidth: 390 } : undefined}
            onMouseMove={(e) => {
              const { x, y } = mapCoords(e);
              send({ type: "mouse", action: "mouseMoved", x, y });
            }}
            onMouseDown={(e) => {
              e.currentTarget.focus();
              const { x, y } = mapCoords(e);
              send({
                type: "mouse",
                action: "mousePressed",
                x,
                y,
                button: buttonName(e.button),
                clickCount: e.detail || 1,
              });
            }}
            onMouseUp={(e) => {
              const { x, y } = mapCoords(e);
              send({
                type: "mouse",
                action: "mouseReleased",
                x,
                y,
                button: buttonName(e.button),
                clickCount: e.detail || 1,
              });
            }}
            onWheel={(e) => {
              const { x, y } = mapCoords(e);
              send({
                type: "mouse",
                action: "mouseWheel",
                x,
                y,
                deltaX: e.deltaX,
                deltaY: e.deltaY,
              });
            }}
            onKeyDown={(e) => {
              // Let global app shortcuts (Cmd/Ctrl/Alt) and Tab focus navigation pass through.
              if (e.metaKey || e.ctrlKey || e.altKey || e.key === "Tab") {
                return;
              }
              e.preventDefault();
              send({
                type: "key",
                action: "keyDown",
                key: e.key,
                code: e.code,
                keyCode: e.keyCode,
                text: e.key.length === 1 ? e.key : "",
              });
            }}
            onKeyUp={(e) => {
              if (e.metaKey || e.ctrlKey || e.altKey || e.key === "Tab") {
                return;
              }
              e.preventDefault();
              send({
                type: "key",
                action: "keyUp",
                key: e.key,
                code: e.code,
                keyCode: e.keyCode,
              });
            }}
          />
        )}
        {connecting && url && !errorMsg && (
          <div className="pointer-events-none absolute inset-0 flex items-center justify-center bg-background/60 text-xs text-muted-foreground">
            {t("browser.remoteConnecting")}
          </div>
        )}
      </div>
    </section>
  );
}
