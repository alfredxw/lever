import { useEffect, useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import {
  Camera,
  ClipboardPaste,
  Copy,
  Ellipsis,
  Eye,
  EyeOff,
  Maximize,
  Monitor,
  MousePointer2,
  Unplug,
  Volume2,
  VolumeX,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { APIError, createApiWebSocket, hasApiWebSocketFactory, localApi } from "@/api/client";
import { useHost } from "@/api/hostContext";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { virtualScreen } from "../../../../desktop/src/shared/desktopRTC";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@/components/ui/popover";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { MAX_IMAGE_ATTACHMENT_BYTES } from "@/features/chat/composerTextPaste";
import { linkDetails, type LinkStats } from "./diagnostics";
import MacLoginPanel from "./MacLoginPanel";
import {
  desktopSession,
  isReleaseShortcut,
  screenshot,
  videoPoint,
  videoRect,
  type DesktopSession,
  type DesktopStatus,
  type Quality,
  type Ready,
} from "./session";

type Forward = { id: string; localPort: number };
type Props = {
  visible: boolean;
  onFocus: () => void;
  onAdd?: (file: File) => void;
};
export default function DesktopPanel(props: Props) {
  const host = useHost();
  return <DesktopView key={host.id} {...props} />;
}
function DesktopView({ visible: selected, onFocus, onAdd }: Props) {
  const host = useHost();
  const { t } = useTranslation();
  const [foreground, setForeground] = useState(() => !document.hidden);
  const visible = selected && foreground;
  useEffect(() => {
    const update = () => setForeground(!document.hidden);
    document.addEventListener("visibilitychange", update);
    update();
    return () => document.removeEventListener("visibilitychange", update);
  }, []);
  const panel = useRef<HTMLElement>(null);
  const viewButton = useRef<HTMLButtonElement>(null);
  const video = useRef<HTMLVideoElement>(null);
  const picture = useRef<HTMLCanvasElement>(null);
  const session = useRef<DesktopSession | null>(null);
  const [ready, setReady] = useState<Ready>();
  const [showLogin, setShowLogin] = useState(false);
  const [quality, setQuality] = useState<Quality>("balanced");
  const [control, setControl] = useState(false);
  const [muted, setMuted] = useState(true);
  const [text, setText] = useState("");
  const [link, setLink] = useState<LinkStats>();
  const [recovering, setRecovering] = useState(false);
  const [error, setError] = useState("");
  const [attempt, setAttempt] = useState(0);
  const [forward, setForward] = useState<Forward>();
  const [opening, setOpening] = useState(false);
  const forwardRef = useRef<Forward | undefined>(undefined);
  const loginRefreshUntil = useRef(0);
  const query = useQuery({
    queryKey: ["remote-desktop", host.id],
    enabled: visible && !showLogin && host.isRemote && !ready,
    queryFn: ({ signal }) =>
      host.api<DesktopStatus>("/remote-desktop", undefined, undefined, signal),
    refetchInterval: ({ state }) => {
      if (!visible || ready) return false;
      // Closing the system viewer and receiving the OS unlock event are
      // asynchronous. Briefly recheck the handoff, then resume idle polling.
      if ((state.data?.locked || state.data?.busy) && Date.now() < loginRefreshUntil.current)
        return 650;
      return 8000;
    },
    retry: false,
  });
  const status = query.data;
  const forwards = useQuery({
    queryKey: ["remote-desktop-forward", forward?.id],
    queryFn: () => localApi<Forward[]>("/remote-desktop/forward"),
    enabled: visible && !!forward,
    refetchInterval: 5000,
    retry: false,
  });
  useEffect(() => {
    if (forward && forwards.data && !forwards.data.some((f) => f.id === forward.id)) {
      forwardRef.current = undefined;
      setForward(undefined);
      setError("desktop_forward_expired");
    }
  }, [forward, forwards.data]);
  const mac = status?.os === "darwin";
  const canLogin = status?.system && !status.busy && status.systemReady &&
    (mac || !hasApiWebSocketFactory());
  const loginFirst = canLogin && status?.locked;
  const loginAction = canLogin && (
    <Button size="sm" variant={loginFirst ? "default" : "outline"} disabled={opening} onClick={system}>
      {t("desktop.systemOpen")}
    </Button>
  );
  const eligible = !!(
    status &&
    status.mode !== "off" &&
    status.online &&
    !status.locked &&
    status.capture
  );
  const [started, setStarted] = useState(false);
  useEffect(() => {
    if (
      visible &&
      eligible &&
      !query.isFetching &&
      !query.error &&
      !status?.busy &&
      !error &&
      !showLogin &&
      !forward &&
      !opening
    )
      setStarted(true);
  }, [visible, eligible, query.isFetching, query.error, status?.busy, error, showLogin, forward, opening]);
  useEffect(() => {
    if (!started || !video.current || !picture.current) return;
    const connection = desktopSession(
      video.current,
      picture.current,
      (action, body, signal) =>
        host.api("/remote-desktop/" + action, body, "POST", signal),
      async () => {
        const url = new URL(host.apiUrl("/remote-desktop/stream"), window.location.origin);
        url.protocol = url.protocol === "https:" ? "wss:" : "ws:";
        return createApiWebSocket(url);
      },
      {
        ready: setReady,
        notice: (reason) => {
          if (reason === "privacy") setControl(false);
          toast.error(t(`desktop.${reason}Failed`));
        },
        recovering: setRecovering,
        failed: (reason) => {
          setError(reason);
          setStarted(false);
        },
        stats: setLink,
      },
    );
    session.current = connection;
    const blur = () => connection.reset();
    const leave = () => {
      connection.close();
      setStarted(false);
      setError("desktop_stopped");
    };
    window.addEventListener("blur", blur);
    window.addEventListener("pagehide", leave);
    return () => {
      window.removeEventListener("blur", blur);
      window.removeEventListener("pagehide", leave);
      connection.close();
      session.current = null;
      setControl(false);
      setReady(undefined);
      setText("");
      setLink(undefined);
      setRecovering(false);
      setMuted(true);
    };
  }, [started, attempt, host]);
  useEffect(() => {
    session.current?.setQuality(quality);
  }, [quality, started]);
  useEffect(() => {
    if (!control || !visible) return;
    const target = video.current;
    target?.focus();
    return () => target?.blur();
  }, [control, visible]);
  useEffect(() => {
    if (!started) return;
    session.current?.pause(!visible);
    if (visible) return;
    if (!ready) {
      setStarted(false);
      return;
    }
    const timer = setTimeout(() => setStarted(false), 60000);
    return () => clearTimeout(timer);
  }, [visible, started, ready]);
  function closeForward() {
    const current = forwardRef.current;
    forwardRef.current = undefined;
    if (current)
      void localApi(
        "/remote-desktop/forward/" + current.id,
        undefined,
        "DELETE",
      ).catch(() => {});
  }
  useEffect(() => closeForward, []);
  const mounted = useRef(true);
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);
  async function system() {
    if (mac) {
      setShowLogin(true);
      return;
    }
    setOpening(true);
    try {
      const next = await localApi<Forward>(
        "/remote-desktop/forward",
        { node: host.id, port: 3389 },
        "POST",
      );
      forwardRef.current = next;
      if (!mounted.current) {
        closeForward();
        return;
      }
      setForward(next);
    } catch {
      toast.error(t("desktop.network"));
    } finally {
      setOpening(false);
    }
  }
  function disconnect() {
    setStarted(false);
    setError("desktop_stopped");
    setForward(undefined);
    closeForward();
  }
  function retry() {
    void query.refetch().then(() => {
      setAttempt((n) => n + 1);
      setError("");
    });
  }
  function shot() {
    if (!video.current || !onAdd) return;
    try {
      const canvas = screenshot(video.current, picture.current ?? undefined);
      const attach = (blob: Blob | null) => {
        if (!mounted.current) return;
        if (!blob || blob.size > MAX_IMAGE_ATTACHMENT_BYTES) {
          toast.error(t("desktop.shotError"));
          return;
        }
        const suffix = blob.type === "image/png" ? ".png" : ".jpg";
        onAdd(new File([blob], "desktop-" + Date.now() + suffix, { type: blob.type }));
      };
      canvas.toBlob((blob) => {
        if (blob && blob.size > MAX_IMAGE_ATTACHMENT_BYTES)
          canvas.toBlob(attach, "image/jpeg", 0.86);
        else attach(blob);
      });
    } catch {
      toast.error(t("desktop.shotError"));
    }
  }
  function hint() {
    if (query.error instanceof APIError) {
      if (query.error.status === 403) return t("desktop.admin");
      if (query.error.status === 404) return t("desktop.hostUpgradeRequired");
    }
    if (query.error) return t("desktop.statusError");
    if (!status) return t("desktop.checking");
    if (status.mode === "off") return t("desktop.disabled");
    if (!status.online) return t("desktop.offline");
    if (error === "desktop_forward_expired") return t("desktop.forwardExpired");
    if (status.busy || error === "desktop_busy") return t("desktop.busy");
    if (status.locked || error === "desktop_locked")
      return t(canLogin ? "desktop.locked" : status.system ? "desktop.loginUnavailable" : "desktop.loginOff");
    if (!status.capture) return t(mac ? "desktop.capture" : "desktop.captureFailed");
    if (error === "desktop_capture") return t("desktop.captureFailed");
    if (error === "desktop_stopped") return t("desktop.disconnectedLabel");
    if (error === "desktop_timeout") return t("desktop.timeout");
    if (error === "desktop_network") return t("desktop.network");
    if (error === "desktop_display") return t("desktop.displayError");
    if (error === "desktop_input") return t("desktop.inputError");
    return t(error ? "desktop.disconnectedLabel" : "desktop.connecting");
  }
  if (showLogin)
    return (
      <MacLoginPanel
        visible={visible}
        onFocus={onFocus}
        onBack={() => {
          loginRefreshUntil.current = Date.now() + 4000;
          setError("");
          setShowLogin(false);
        }}
      />
    );
  const modifier = mac ? "MetaLeft" : "ControlLeft";
  const point = (e: React.PointerEvent<HTMLVideoElement>) =>
    videoPoint(
      videoRect(e.currentTarget, picture.current ?? undefined),
      e.clientX,
      e.clientY,
      e.type !== "pointerdown" &&
        e.currentTarget.hasPointerCapture(e.pointerId),
    );
  return (
    <section
      ref={panel}
      className="@container/desktop flex h-full min-h-0 flex-col bg-background"
      onMouseDown={onFocus}
    >
      <div className="flex flex-wrap items-center gap-1 border-b px-2 py-1.5">
        <div className="mr-auto flex min-w-0 items-center gap-1.5 px-1 text-xs text-muted-foreground">
          <span
            className={`size-1.5 rounded-full ${ready && !recovering ? "bg-emerald-500" : started ? "bg-amber-500" : "bg-muted-foreground/40"}`}
          />
          <span className="truncate">
            {recovering ? t("desktop.recovering") : ready
              ? link
                ? t(`desktop.${link.route}`)
                : t("desktop.connected")
              : t("workspace.desktop")}
          </span>
          {ready?.privacy && !recovering && (
            <span className="flex shrink-0 items-center gap-1 text-foreground">
              <EyeOff className="size-3.5" />{t("desktop.privacy")}
            </span>
          )}
          {ready && link && !recovering && link.ms > 0 && (
            <span className="hidden tabular-nums @min-[440px]/desktop:inline">
              {link.ms} ms
            </span>
          )}
        </div>
        {ready && (
          <>
            <ToggleGroup
              type="single"
              variant="segmented"
              size="sm"
              aria-label={t("desktop.interactionMode")}
              value={control ? "control" : "view"}
              onValueChange={(value) => {
                if (!value) return;
                const next = value === "control";
                setControl(next);
                session.current?.control(next);
              }}
            >
              <ToggleGroupItem
                ref={viewButton}
                value="view"
                aria-label={t("desktop.viewOnly")}
                aria-keyshortcuts="Control+Alt+Escape"
                title={t("desktop.release")}
              >
                <Eye />
                <span className="hidden @min-[405px]/desktop:inline">
                  {t("desktop.viewOnly")}
                </span>
              </ToggleGroupItem>
              <ToggleGroupItem
                value="control"
                aria-label={t("desktop.control")}
                disabled={!ready.control || recovering}
                title={t("desktop.control")}
              >
                <MousePointer2 />
                <span className="hidden @min-[405px]/desktop:inline">
                  {t("desktop.control")}
                </span>
              </ToggleGroupItem>
            </ToggleGroup>
            {onAdd && (
              <Button
                size="icon-sm"
                variant="ghost"
                title={t("desktop.shot")}
                aria-label={t("desktop.shot")}
                disabled={recovering}
                onClick={shot}
              >
                <Camera />
              </Button>
            )}
            {ready.audio && (
              <Button
                size="icon-sm"
                variant="ghost"
                title={t("desktop.audio")}
                aria-label={t("desktop.audio")}
                aria-pressed={!muted}
                onClick={() => setMuted(!muted)}
              >
                {muted ? <VolumeX /> : <Volume2 />}
              </Button>
            )}
            <Button
              size="icon-sm"
              variant="ghost"
              title={t("desktop.fullscreen")}
              aria-label={t("desktop.fullscreen")}
              onClick={() => {
                void (document.fullscreenElement
                  ? document.exitFullscreen()
                  : panel.current?.requestFullscreen());
              }}
            >
              <Maximize />
            </Button>
            <Popover>
              <PopoverTrigger asChild>
                <Button
                  size="icon-sm"
                  variant="ghost"
                  title={t("desktop.options")}
                  aria-label={t("desktop.options")}
                  disabled={recovering}
                >
                  <Ellipsis />
                </Button>
              </PopoverTrigger>
              <PopoverContent
                align="end"
                portalContainer={panel.current ?? undefined}
                className="flex max-h-[var(--radix-popover-content-available-height)] w-72 max-w-[min(90vw,95cqw)] flex-col gap-3 overflow-y-auto p-3 text-xs"
              >
                {ready.displays.length > 1 && (
                  <>
                    <span>{t("desktop.display")}</span>
                    <ToggleGroup
                      type="single"
                      size="sm"
                      variant="segmented"
                      className="flex-wrap"
                      value={ready.display}
                      onValueChange={(id) => {
                        if (id) session.current?.select(id);
                      }}
                    >
                      {ready.displays.map((d, i) => (
                        <ToggleGroupItem
                          key={d.id}
                          value={d.id}
                          className="max-w-full"
                        >
                          <span className="truncate">
                            {i + 1} · {d.name}
                          </span>
                        </ToggleGroupItem>
                      ))}
                    </ToggleGroup>
                  </>
                )}
                {ready.privacy !== undefined && (control || ready.privacy) && (
                  <label className="flex items-center justify-between gap-3">
                    <span>
                      {t("desktop.privacy")}
                      <span className="mt-1 block text-muted-foreground">
                        {t(ready.privacy
                          ? mac ? "desktop.privacyActiveMac" : "desktop.privacyActive"
                          : mac ? "desktop.privacyDetail" : "desktop.privacyWindows")}
                      </span>
                    </span>
                    <Switch
                      checked={ready.privacy}
                      disabled={recovering}
                      onCheckedChange={(value) => session.current?.privacy(value)}
                    />
                  </label>
                )}
                {control && ready.privacy && ready.display === virtualScreen && (
                  <Button size="sm" variant="outline" disabled={recovering} onClick={() => session.current?.moveWindow()}>
                    {t("desktop.moveWindow")}
                  </Button>
                )}
                {link && (
                  <div className="space-y-1 border-b pb-3 tabular-nums text-muted-foreground">
                    <p className="text-foreground">{t(`desktop.${link.route}`)}{link.ms > 0 && ` · ${link.ms} ms`}</p>
                    <p>{linkDetails(link)}</p>
                    {link.loss != null && <p>{t("desktop.loss", { value: (100 * link.loss).toFixed(1) })}</p>}
                    {link.route === "pictures" && <p>{t("desktop.picturesHint")}</p>}
                  </div>
                )}
                <span>{t("desktop.quality")}</span>
                <ToggleGroup
                  type="single"
                  variant="segmented"
                  size="sm"
                  value={quality}
                  onValueChange={(v) => {
                    if (v) setQuality(v as Quality);
                  }}
                >
                  {(["low", "balanced", "high"] as const).map((v) => (
                    <ToggleGroupItem key={v} value={v}>
                      {t(`desktop.${v}`)}
                    </ToggleGroupItem>
                  ))}
                </ToggleGroup>
              </PopoverContent>
            </Popover>
          </>
        )}
        {started && (
          <Button
            variant="ghost"
            size="icon-sm"
            aria-label={t("desktop.disconnect")}
            title={t("desktop.disconnect")}
            onClick={disconnect}
          >
            <Unplug />
          </Button>
        )}
      </div>
      <div className="relative min-h-0 flex-1">
        <video
          ref={video}
          autoPlay
          muted={muted}
          playsInline
          tabIndex={control ? 0 : -1}
          data-remote-keyboard={control && visible ? "" : undefined}
          className={`h-full w-full object-contain outline-none ${control ? "touch-none cursor-crosshair" : ""} ${ready ? "bg-black" : "invisible"}`}
          onPointerMove={(e) => {
            if (!control || recovering) return;
            const p = point(e);
            if (p) session.current?.move(p);
          }}
          onPointerDown={(e) => {
            if (!control || recovering) return;
            const p = point(e);
            if (!p) return;
            e.currentTarget.focus();
            e.currentTarget.setPointerCapture(e.pointerId);
            session.current?.button(p, e.button, true);
          }}
          onPointerUp={(e) => {
            const p = point(e);
            if (p) session.current?.button(p, e.button, false);
            else session.current?.reset();
          }}
          onPointerCancel={() => session.current?.reset()}
          onContextMenu={(e) => {
            if (control) e.preventDefault();
          }}
          onWheel={(e) => session.current?.wheel(e.deltaX, e.deltaY)}
          onBlur={() => session.current?.reset()}
          onKeyDown={(e) => {
            if (control && !e.nativeEvent.isComposing) {
              e.preventDefault();
              e.stopPropagation();
              if (isReleaseShortcut(e)) {
                viewButton.current?.focus();
                session.current?.control(false);
                setControl(false);
                return;
              }
              session.current?.key(e.code, true);
            }
          }}
          onKeyUp={(e) => {
            if (control) {
              e.preventDefault();
              e.stopPropagation();
              session.current?.key(e.code, false);
            }
          }}
        />
        <canvas ref={picture} hidden aria-hidden="true"
          className="pointer-events-none absolute inset-0 h-full w-full bg-black object-contain" />
        {ready && recovering && (
          <div role="status" className="absolute inset-0 grid place-items-center bg-black/65 p-3 text-center text-xs text-white">
            {t("desktop.inputPaused")}
          </div>
        )}
        {!ready && (
          <div className="absolute inset-0 flex flex-col items-center justify-center gap-3 overflow-auto p-4 text-center">
            <Monitor className="size-8 text-muted-foreground" />
            <strong className="text-sm">
              {host.node?.name || t("workspace.desktop")}
            </strong>
            {forward ? (
              <>
                <p className="max-w-sm text-xs text-muted-foreground">
                  {t("desktop.systemHelp", { client: "RDP" })}
                </p>
                <Button
                  variant="outline"
                  onClick={() =>
                    void navigator.clipboard.writeText(
                      "127.0.0.1:" + forward.localPort,
                    )
                  }
                  title={t("desktop.copy")}
                >
                  <Copy />
                  127.0.0.1:{forward.localPort}
                </Button>
                <Button size="sm" variant="ghost" onClick={disconnect}>
                  {t("desktop.disconnect")}
                </Button>
              </>
            ) : (
              <>
                <p
                  role="status"
                  className="max-w-sm text-xs leading-relaxed text-muted-foreground"
                >
                  {recovering ? t("desktop.recovering") : started ? t("desktop.connecting") : hint()}
                </p>
                {!started && !query.isLoading && (
                  <div className="flex flex-wrap justify-center gap-2">
                    {loginFirst && loginAction}
                    <Button
                      size="sm"
                      variant={loginFirst ? "outline" : "default"}
                      disabled={query.isFetching || opening}
                      onClick={retry}
                    >
                      {t(eligible ? "desktop.reconnect" : "browser.reload")}
                    </Button>
                    {!loginFirst && loginAction}
                  </div>
                )}
                {!started &&
                  status?.system &&
                  !status.busy &&
                  (!status.systemReady ||
                    (!mac && hasApiWebSocketFactory())) && (
                    <p className="text-xs text-muted-foreground">
                      {t(
                        status.systemReady
                          ? "desktop.rdpBrowser"
                          : mac ? "desktop.macSetup" : "desktop.winSetup",
                      )}
                    </p>
                  )}
              </>
            )}
          </div>
        )}
      </div>
      {ready && !ready.control && status?.mode === "control" && (
        <p className="p-2 text-center text-xs text-muted-foreground">
          {t("desktop.accessibility")}
        </p>
      )}
      {control && !recovering && (
        <form
          className="flex flex-wrap items-center gap-1 border-t p-2"
          onSubmit={(e) => {
            e.preventDefault();
            session.current?.text(text);
            setText("");
          }}
        >
          {["Escape", "Tab", "KeyC", "KeyV", "KeyZ"].map((code) => (
            <Button
              key={code}
              type="button"
              size="xs"
              variant="secondary"
              onClick={() =>
                session.current?.shortcut(
                  code.startsWith("Key") ? [modifier, code] : [code],
                )
              }
            >
              {code.startsWith("Key")
                ? (mac ? "⌘" : "Ctrl+") + code.slice(3)
                : code}
            </Button>
          ))}
          <Input
            value={text}
            onChange={(e) => setText(e.target.value)}
            className="h-7 min-w-28 flex-1"
            maxLength={16384}
            placeholder={t("desktop.type")}
          />
          <Button size="sm" type="submit" disabled={!text}>
            {t("desktop.send")}
          </Button>
          <Button
            size="icon-sm"
            variant="ghost"
            type="button"
            title={t("desktop.pasteClipboard")}
            aria-label={t("desktop.pasteClipboard")}
            onClick={async () => {
              const current = session.current;
              try {
                const value = await navigator.clipboard.readText();
                if (value.length > 65536) throw new Error();
                current?.text(value);
              } catch {
                toast.error(t("desktop.clipboardFailed"));
              }
            }}
          >
            <ClipboardPaste />
          </Button>
        </form>
      )}
    </section>
  );
}
