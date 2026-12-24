import { useCallback, useEffect, useRef, useState } from "react";
import {
  ArrowLeft,
  ArrowRight,
  Camera,
  ChevronDown,
  ExternalLink,
  Globe,
  Keyboard,
  Plus,
  RefreshCw,
  RotateCw,
  X,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { createApiWebSocket } from "@/api/client";
import { useHost } from "@/api/hostContext";
import type { BrowserTabInfo } from "@/api/types.gen";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { Input } from "@/components/ui/input";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { useEventCallback } from "@/hooks/useEventCallback";
import { cn } from "@/lib/utils";
import type { BrowserContext } from "./BrowserPanel";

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

function activeModifiers(e: React.KeyboardEvent): string[] {
  const mods: string[] = [];
  if (e.altKey) mods.push("Alt");
  if (e.ctrlKey) mods.push("Control");
  if (e.metaKey) mods.push("Meta");
  if (e.shiftKey) mods.push("Shift");
  return mods;
}

export default function LiveBrowserPanel({
  sessionId,
  visible,
  onLocation,
  onFocus,
  onAdd,
  onSwitchToPreview,
}: {
  sessionId?: string;
  visible: boolean;
  onLocation: (url: string, title: string) => void;
  onFocus: () => void;
  onAdd?: (context: BrowserContext) => void;
  onSwitchToPreview?: () => void;
}) {
  const { t } = useTranslation();
  const host = useHost();
  const [connected, setConnected] = useState(false);
  const [connecting, setConnecting] = useState(true);
  const [backend, setBackend] = useState("");
  const [tabs, setTabs] = useState<BrowserTabInfo[]>([]);
  const [activeTabId, setActiveTabId] = useState("");
  const [url, setUrl] = useState("");
  const [draft, setDraft] = useState<string | null>(null);
  const [mode, setMode] = useState<"control" | "observe">("control");
  const [agentBusy, setAgentBusy] = useState(false);
  const [errorMsg, setErrorMsg] = useState("");
  const [recovery, setRecovery] = useState<string[]>([]);
  const [showTextBar, setShowTextBar] = useState(false);
  const [textDraft, setTextDraft] = useState("");
  const [capturing, setCapturing] = useState(false);
  const [openingChrome, setOpeningChrome] = useState(false);
  const [attempt, setAttempt] = useState(0);
  const [hasShown, setHasShown] = useState(visible);

  const canvasRef = useRef<HTMLCanvasElement>(null);
  const wsRef = useRef<WebSocket | null>(null);
  const viewportRef = useRef({ width: 1280, height: 800 });
  const isDraggingRef = useRef(false);

  const handleLocation = useEventCallback(onLocation);
  const handleAdd = useEventCallback((ctx: BrowserContext) => {
    onAdd?.(ctx);
  });

  useEffect(() => {
    if (visible && !hasShown) {
      setHasShown(true);
    }
  }, [visible, hasShown]);

  const send = useCallback((payload: Record<string, unknown>) => {
    const ws = wsRef.current;
    if (ws && ws.readyState === WebSocket.OPEN) {
      ws.send(JSON.stringify(payload));
    }
  }, []);

  const syncTabsState = useCallback(
    (nextTabs: BrowserTabInfo[], nextActiveId: string) => {
      setTabs(nextTabs);
      setActiveTabId(nextActiveId);
      const current =
        nextTabs.find((item) => item.id === nextActiveId) ??
        nextTabs.find((item) => item.active) ??
        nextTabs[0];
      if (current) {
        setUrl(current.url || "");
        handleLocation(
          current.url || "",
          current.title || current.url || t("browser.live.title"),
        );
      }
    },
    [handleLocation, t],
  );

  useEffect(() => {
    if (!hasShown) return;
    let active = true;
    setConnecting(true);
    setConnected(false);
    setErrorMsg("");
    setRecovery([]);

    const ws = createApiWebSocket(
      toWebSocketURL(host.apiUrl, "/browser/stream", {
        sessionId: sessionId || "",
        ensure: "1",
      }),
    );
    ws.binaryType = "arraybuffer";
    wsRef.current = ws;

    ws.onopen = () => {
      if (!active) return;
      setConnecting(true);
    };

    ws.onmessage = async (event) => {
      if (!active) return;
      if (event.data instanceof ArrayBuffer) {
        const bytes = new Uint8Array(event.data);
        // Binary header: [1B ver=1][2B width BE][2B height BE][4B seq BE][JPEG]
        if (bytes.length > 9 && bytes[0] === 0x01) {
          const view = new DataView(event.data);
          const vw = view.getUint16(1, false);
          const vh = view.getUint16(3, false);
          const seq = view.getUint32(5, false);
          if (vw > 0 && vh > 0) {
            viewportRef.current = { width: vw, height: vh };
          }
          const blob = new Blob([bytes.subarray(9)], { type: "image/jpeg" });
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
            // Drop corrupted frame and keep flow moving.
          }
          if (ws.readyState === WebSocket.OPEN) {
            ws.send(JSON.stringify({ type: "ack", seq }));
          }
        }
        return;
      }

      if (typeof event.data !== "string") return;
      try {
        const msg = JSON.parse(event.data) as {
          type: string;
          backend?: string;
          tabs?: BrowserTabInfo[];
          activeTabId?: string;
          viewport?: { width: number; height: number };
          agentBusy?: boolean;
          message?: string;
          recovery?: string[];
        };
        if (msg.type === "ready") {
          setConnected(true);
          setConnecting(false);
          setErrorMsg("");
          setRecovery([]);
          if (msg.backend) setBackend(msg.backend);
          if (msg.viewport && msg.viewport.width > 0 && msg.viewport.height > 0) {
            viewportRef.current = msg.viewport;
          }
          if (typeof msg.agentBusy === "boolean") setAgentBusy(msg.agentBusy);
          if (Array.isArray(msg.tabs)) {
            syncTabsState(msg.tabs, msg.activeTabId || "");
          }
        } else if (msg.type === "tabs" && Array.isArray(msg.tabs)) {
          syncTabsState(msg.tabs, msg.activeTabId || "");
        } else if (msg.type === "state") {
          if (typeof msg.agentBusy === "boolean") setAgentBusy(msg.agentBusy);
        } else if (msg.type === "error") {
          setConnecting(false);
          setErrorMsg(msg.message || t("browser.live.disconnected"));
          if (Array.isArray(msg.recovery)) setRecovery(msg.recovery);
        }
      } catch {
        // Ignore malformed control frame.
      }
    };

    ws.onerror = () => {
      if (!active) return;
      setConnecting(false);
      setConnected(false);
      setErrorMsg((prev) => prev || t("browser.live.disconnected"));
    };

    ws.onclose = () => {
      if (!active) return;
      setConnecting(false);
      setConnected(false);
    };

    return () => {
      active = false;
      wsRef.current = null;
      try {
        ws.close();
      } catch {}
    };
  }, [attempt, hasShown, host.apiUrl, sessionId, syncTabsState, t]);

  const toViewportPoint = useCallback((clientX: number, clientY: number) => {
    const canvas = canvasRef.current;
    if (!canvas) return null;
    const rect = canvas.getBoundingClientRect();
    if (rect.width <= 0 || rect.height <= 0) return null;
    const x = ((clientX - rect.left) / rect.width) * viewportRef.current.width;
    const y = ((clientY - rect.top) / rect.height) * viewportRef.current.height;
    return {
      x: Math.max(0, Math.min(viewportRef.current.width, x)),
      y: Math.max(0, Math.min(viewportRef.current.height, y)),
    };
  }, []);

  const handleCaptureScreenshot = useCallback(async () => {
    if (capturing) return;
    setCapturing(true);
    try {
      const qs = sessionId ? `?sessionId=${encodeURIComponent(sessionId)}` : "";
      const res = await fetch(host.apiUrl(`/browser/screenshot${qs}`));
      if (!res.ok) throw new Error(await res.text());
      const blob = await res.blob();
      handleAdd({ file: new File([blob], "browser-live.png", { type: "image/png" }) });
      toast.success(t("browser.capture"));
    } catch {
      const canvas = canvasRef.current;
      if (canvas && canvas.width > 0) {
        canvas.toBlob((blob) => {
          if (!blob) return;
          handleAdd({ file: new File([blob], "browser-live.png", { type: "image/png" }) });
          toast.success(t("browser.capture"));
        }, "image/png");
      } else {
        toast.error(t("browser.recordFailed"));
      }
    } finally {
      setCapturing(false);
    }
  }, [capturing, handleAdd, host, sessionId, t]);

  const handleOpenChrome = useCallback(async () => {
    setOpeningChrome(true);
    try {
      await host.api("/automation/open-chrome", {}, "POST");
      setTimeout(() => setAttempt((n) => n + 1), 900);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : t("common.error"));
    } finally {
      setOpeningChrome(false);
    }
  }, [host, t]);

  const handleSendText = useCallback(
    (pressEnter = false) => {
      const value = textDraft;
      if (value) {
        send({ type: "insertText", text: value });
        setTextDraft("");
      }
      if (pressEnter) {
        send({ type: "key", key: "Enter" });
      }
    },
    [send, textDraft],
  );

  const canInteract = connected && mode === "control";

  return (
    <div
      className="browser-panel flex h-full min-h-0 flex-col bg-background"
      onPointerDown={onFocus}
    >
      <div className="browser-toolbar flex flex-wrap items-center gap-1 border-b border-border px-2 py-1.5">
        <Button
          type="button"
          variant="ghost"
          size="icon-xs"
          disabled={!canInteract}
          title={t("browser.back")}
          aria-label={t("browser.back")}
          onClick={() => send({ type: "nav", action: "back" })}
        >
          <ArrowLeft className="size-3.5" />
        </Button>
        <Button
          type="button"
          variant="ghost"
          size="icon-xs"
          disabled={!canInteract}
          title={t("browser.forward")}
          aria-label={t("browser.forward")}
          onClick={() => send({ type: "nav", action: "forward" })}
        >
          <ArrowRight className="size-3.5" />
        </Button>
        <Button
          type="button"
          variant="ghost"
          size="icon-xs"
          title={t("browser.reload")}
          aria-label={t("browser.reload")}
          onClick={() => {
            if (connected) send({ type: "nav", action: "reload" });
            else setAttempt((n) => n + 1);
          }}
        >
          <RotateCw className={cn("size-3.5", connecting && "animate-spin")} />
        </Button>

        <form
          className="min-w-0 flex-1"
          onSubmit={(e) => {
            e.preventDefault();
            const target = (draft ?? url).trim();
            setDraft(null);
            if (!target) return;
            send({ type: "nav", action: "goto", url: target });
          }}
        >
          <Input
            value={draft ?? url}
            disabled={!canInteract}
            onChange={(e) => setDraft(e.target.value)}
            onBlur={() => setDraft(null)}
            placeholder={t("browser.live.addressPlaceholder")}
            aria-label={t("browser.address")}
            className="h-7 text-xs"
          />
        </form>

        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <Button
              type="button"
              variant="ghost"
              size="xs"
              className="gap-1 text-xs tabular-nums"
              disabled={!connected}
            >
              <Globe className="size-3.5" />
              <span>{tabs.length || 1}</span>
              <ChevronDown className="size-3 opacity-60" />
            </Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end" className="w-64">
            {tabs.map((item) => (
              <DropdownMenuItem
                key={item.id}
                className="flex items-center justify-between gap-2"
                onSelect={() => send({ type: "tab", action: "select", tabId: item.id })}
              >
                <span
                  className={cn(
                    "min-w-0 flex-1 truncate text-xs",
                    item.id === activeTabId && "font-medium text-foreground",
                  )}
                >
                  {item.title || item.url || item.id}
                </span>
                {tabs.length > 1 && mode === "control" && (
                  <button
                    type="button"
                    aria-label={t("common.close")}
                    className="rounded p-0.5 text-muted-foreground hover:bg-accent hover:text-foreground"
                    onClick={(e) => {
                      e.stopPropagation();
                      send({ type: "tab", action: "close", tabId: item.id });
                    }}
                  >
                    <X className="size-3" />
                  </button>
                )}
              </DropdownMenuItem>
            ))}
            {mode === "control" && (
              <>
                <DropdownMenuSeparator />
                <DropdownMenuItem
                  onSelect={() => send({ type: "tab", action: "new" })}
                >
                  <Plus className="mr-1.5 size-3.5" />
                  <span className="text-xs">{t("browser.live.newTab")}</span>
                </DropdownMenuItem>
              </>
            )}
          </DropdownMenuContent>
        </DropdownMenu>

        <ToggleGroup
          type="single"
          variant="segmented"
          size="sm"
          value={mode}
          onValueChange={(next) => {
            if (next === "control" || next === "observe") {
              setMode(next);
              send({ type: "mode", mode: next });
            }
          }}
          aria-label={t("browser.live.modeLabel")}
        >
          <ToggleGroupItem value="control" className="h-6 px-2 text-[11px]">
            {t("browser.live.control")}
          </ToggleGroupItem>
          <ToggleGroupItem value="observe" className="h-6 px-2 text-[11px]">
            {t("browser.live.observe")}
          </ToggleGroupItem>
        </ToggleGroup>

        <Button
          type="button"
          variant={showTextBar ? "secondary" : "ghost"}
          size="icon-xs"
          disabled={!canInteract}
          title={t("browser.live.inputText")}
          aria-label={t("browser.live.inputText")}
          onClick={() => setShowTextBar((prev) => !prev)}
        >
          <Keyboard className="size-3.5" />
        </Button>

        {onAdd && (
          <Button
            type="button"
            variant="ghost"
            size="icon-xs"
            disabled={!connected || capturing}
            title={t("browser.capture")}
            aria-label={t("browser.capture")}
            onClick={() => void handleCaptureScreenshot()}
          >
            <Camera className="size-3.5" />
          </Button>
        )}

        {onSwitchToPreview && (
          <Button
            type="button"
            variant="ghost"
            size="xs"
            className="text-xs text-muted-foreground"
            onClick={onSwitchToPreview}
          >
            <ExternalLink className="mr-1 size-3" />
            {t("browser.live.localhostPreview")}
          </Button>
        )}
      </div>

      {agentBusy && connected && (
        <div className="flex items-center justify-between border-b border-border bg-muted/50 px-3 py-1 text-xs text-muted-foreground">
          <span className="flex items-center gap-1.5">
            <span className="size-1.5 rounded-full bg-[var(--status-attention)]" />
            {t("browser.live.agentBusy")}
          </span>
          {backend && <span className="text-[11px] opacity-75">{backend}</span>}
        </div>
      )}

      {showTextBar && canInteract && (
        <form
          className="flex items-center gap-1.5 border-b border-border bg-muted/30 px-2 py-1.5"
          onSubmit={(e) => {
            e.preventDefault();
            handleSendText(true);
          }}
        >
          <Input
            value={textDraft}
            onChange={(e) => setTextDraft(e.target.value)}
            placeholder={t("browser.live.inputPlaceholder")}
            className="h-7 flex-1 text-xs"
          />
          <Button
            type="button"
            size="xs"
            variant="outline"
            onClick={() => handleSendText(false)}
          >
            {t("browser.live.sendText")}
          </Button>
          <Button type="submit" size="xs">
            Enter
          </Button>
          <Button
            type="button"
            size="xs"
            variant="ghost"
            onClick={() => send({ type: "key", key: "Backspace" })}
          >
            ⌫
          </Button>
        </form>
      )}

      <div className="browser-canvas relative flex min-h-0 flex-1 items-center justify-center overflow-auto bg-muted/20 p-2">
        {!connected && (
          <div className="flex max-w-sm flex-col items-center gap-3 rounded-lg border border-border bg-background p-5 text-center shadow-sm">
            {connecting ? (
              <>
                <RefreshCw className="size-5 animate-spin text-muted-foreground" />
                <p className="text-xs text-muted-foreground">
                  {t("browser.live.connecting")}
                </p>
              </>
            ) : (
              <>
                <Globe className="size-5 text-muted-foreground" />
                <p className="text-xs leading-relaxed text-muted-foreground">
                  {errorMsg || t("browser.live.disconnected")}
                </p>
                <div className="flex flex-wrap items-center justify-center gap-2">
                  <Button
                    type="button"
                    size="xs"
                    onClick={() => setAttempt((n) => n + 1)}
                  >
                    {t("browser.live.reconnect")}
                  </Button>
                  {recovery.includes("open_chrome") && (
                    <Button
                      type="button"
                      size="xs"
                      variant="outline"
                      disabled={openingChrome}
                      onClick={() => void handleOpenChrome()}
                    >
                      {t("browser.live.openChrome")}
                    </Button>
                  )}
                  {onSwitchToPreview && (
                    <Button
                      type="button"
                      size="xs"
                      variant="ghost"
                      onClick={onSwitchToPreview}
                    >
                      {t("browser.live.localhostPreview")}
                    </Button>
                  )}
                </div>
              </>
            )}
          </div>
        )}

        <canvas
          ref={canvasRef}
          tabIndex={0}
          className={cn(
            "max-h-full max-w-full rounded border border-border bg-white shadow-xs outline-none",
            !connected && "hidden",
            mode === "control" ? "cursor-pointer" : "cursor-default",
          )}
          onPointerDown={(e) => {
            if (!canInteract) return;
            e.currentTarget.focus();
            const pt = toViewportPoint(e.clientX, e.clientY);
            if (!pt) return;
            isDraggingRef.current = true;
            const button =
              e.button === 2 ? "right" : e.button === 1 ? "middle" : "left";
            send({ type: "mouse", action: "down", x: pt.x, y: pt.y, button });
          }}
          onPointerMove={(e) => {
            if (!canInteract || !isDraggingRef.current) return;
            const pt = toViewportPoint(e.clientX, e.clientY);
            if (!pt) return;
            send({ type: "mouse", action: "move", x: pt.x, y: pt.y });
          }}
          onPointerUp={(e) => {
            if (!canInteract || !isDraggingRef.current) return;
            isDraggingRef.current = false;
            const pt = toViewportPoint(e.clientX, e.clientY);
            if (!pt) return;
            const button =
              e.button === 2 ? "right" : e.button === 1 ? "middle" : "left";
            send({ type: "mouse", action: "up", x: pt.x, y: pt.y, button });
          }}
          onDoubleClick={(e) => {
            if (!canInteract) return;
            const pt = toViewportPoint(e.clientX, e.clientY);
            if (!pt) return;
            send({ type: "mouse", action: "dblclick", x: pt.x, y: pt.y });
          }}
          onContextMenu={(e) => {
            if (canInteract) e.preventDefault();
          }}
          onWheel={(e) => {
            if (!canInteract) return;
            const pt = toViewportPoint(e.clientX, e.clientY);
            send({
              type: "wheel",
              x: pt?.x ?? 0,
              y: pt?.y ?? 0,
              deltaX: e.deltaX,
              deltaY: e.deltaY,
            });
          }}
          onKeyDown={(e) => {
            if (!canInteract) return;
            if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "v") return;
            e.preventDefault();
            if (e.key.length === 1 && !e.ctrlKey && !e.metaKey && !e.altKey) {
              send({ type: "insertText", text: e.key });
              return;
            }
            send({
              type: "key",
              key: e.key,
              modifiers: activeModifiers(e),
            });
          }}
          onPaste={(e) => {
            if (!canInteract) return;
            const pasted = e.clipboardData.getData("text/plain");
            if (pasted) {
              e.preventDefault();
              send({ type: "insertText", text: pasted });
            }
          }}
        />
      </div>
    </div>
  );
}
