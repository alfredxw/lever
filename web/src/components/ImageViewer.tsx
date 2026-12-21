import "./ImageViewer.css";
import {
  useEffect,
  useRef,
  useState,
  type KeyboardEvent,
  type MouseEvent,
} from "react";
import { AppWindow, Download, Loader2, X, ZoomIn, ZoomOut } from "lucide-react";
import { useReducedMotion } from "motion/react";
import { useTranslation } from "react-i18next";
import {
  TransformComponent,
  TransformWrapper,
  type ReactZoomPanPinchRef,
} from "react-zoom-pan-pinch";
import { hasNodeBlobFetcher } from "@/api/client";
import { downloadApiFile, useResolvedApiUrl } from "@/api/mediaUrl";
import { Button } from "@/components/ui/button";
const MIN_ZOOM = 0.25;
const MAX_ZOOM = 5;
const ZOOM_STEP = Math.log(1.25);
export function ImageViewer({
  src,
  name,
  onClose,
  onPopOut,
  standalone = false,
  label,
  maxZoom = MAX_ZOOM,
}: {
  src: string;
  name: string;
  onClose?: () => void;
  onPopOut?: () => void;
  standalone?: boolean;
  label?: string;
  maxZoom?: number;
}) {
  const { t } = useTranslation();
  const reduceMotion = useReducedMotion();
  const transform = useRef<ReactZoomPanPinchRef>(null);
  const viewport = useRef<HTMLDivElement>(null);
  const [zoom, setZoom] = useState(1);
  const [failedSrc, setFailedSrc] = useState<string>();
  const resolvedSrc = useResolvedApiUrl(src);
  const pendingE2EE =
    hasNodeBlobFetcher() && src.startsWith("/api/nodes/") && !resolvedSrc;
  const displaySrc = pendingE2EE ? undefined : (resolvedSrc ?? src);
  const unavailable = !pendingE2EE && failedSrc === src;

  useEffect(() => {
    if (unavailable) return;
    const element = viewport.current!;
    function wheel(event: WheelEvent) {
      const view = transform.current;
      const content = view?.instance.contentComponent;
      if (!view || !content) return;
      event.preventDefault();
      event.stopPropagation();
      const { scale, positionX, positionY } = view.state;
      const delta =
        event.deltaY *
        (event.deltaMode === 1
          ? 16
          : event.deltaMode === 2
            ? element.clientHeight
            : 1);
      // Keep exponential zoom reversible and anchored to the pointer.
      const next = clamp(scale * Math.exp(-delta * 0.004), MIN_ZOOM, maxZoom);
      const rect = content.getBoundingClientRect();
      view.setTransform(
        positionX - ((event.clientX - rect.left) / scale) * (next - scale),
        positionY - ((event.clientY - rect.top) / scale) * (next - scale),
        next,
        0,
      );
    }
    element.addEventListener("wheel", wheel, { passive: false });
    return () => element.removeEventListener("wheel", wheel);
  }, [unavailable, maxZoom]);

  useEffect(() => {
    if (unavailable || typeof ResizeObserver === "undefined") return;
    const element = viewport.current;
    if (!element) return;
    const observer = new ResizeObserver(() => {
      const view = transform.current;
      const wrapper = view?.instance.wrapperComponent;
      if (!view || !wrapper) return;
      const width = wrapper.offsetWidth;
      const height = wrapper.offsetHeight;
      if (width <= 0 || height <= 0) return;
      const { scale, positionX, positionY } = view.state;
      if (scale < 1) {
        view.centerView(scale, 0);
        return;
      }
      if (scale === 1) {
        if (positionX !== 0 || positionY !== 0) {
          view.resetTransform(0);
        }
        return;
      }
      const nextX = clamp(positionX, width * (1 - scale), 0);
      const nextY = clamp(positionY, height * (1 - scale), 0);
      if (nextX !== positionX || nextY !== positionY) {
        view.setTransform(nextX, nextY, scale, 0);
      }
    });
    observer.observe(element);
    return () => observer.disconnect();
  }, [unavailable]);

  function onKeyDown(event: KeyboardEvent<HTMLElement>) {
    if (
      unavailable ||
      event.altKey ||
      event.ctrlKey ||
      event.metaKey ||
      event.nativeEvent.isComposing
    )
      return;
    const view = transform.current;
    if (!view) return;
    const { positionX, positionY, scale } = view.state;
    const bounds = view.instance.bounds;
    switch (event.key) {
      case "+":
      case "=":
        view.zoomIn(ZOOM_STEP, 0);
        break;
      case "-":
        view.zoomOut(ZOOM_STEP, 0);
        break;
      case "0":
        view.resetTransform(0);
        break;
      case "ArrowLeft":
      case "ArrowRight":
      case "ArrowUp":
      case "ArrowDown":
        if (!bounds) return;
        view.setTransform(
          clamp(
            positionX +
              (event.key === "ArrowLeft"
                ? 80
                : event.key === "ArrowRight"
                  ? -80
                  : 0),
            bounds.minPositionX,
            bounds.maxPositionX,
          ),
          clamp(
            positionY +
              (event.key === "ArrowUp"
                ? 80
                : event.key === "ArrowDown"
                  ? -80
                  : 0),
            bounds.minPositionY,
            bounds.maxPositionY,
          ),
          scale,
          0,
        );
        break;
      default:
        return;
    }
    event.preventDefault();
    event.stopPropagation();
  }

  return (
    <section
      className="attachment-preview"
      data-standalone={standalone || undefined}
      aria-label={label || t("attachments.preview")}
      onKeyDown={onKeyDown}
    >
      <TransformWrapper
        ref={transform}
        minScale={MIN_ZOOM}
        maxScale={maxZoom}
        centerOnInit
        centerZoomedOut
        wheel={{ disabled: true }}
        pinch={{ allowPanning: true }}
        panning={{
          allowLeftClickPan: true,
          allowMiddleClickPan: false,
          allowRightClickPan: false,
        }}
        doubleClick={{ mode: "toggle", step: Math.log(2), animationTime: 0 }}
        zoomAnimation={{ disabled: true }}
        velocityAnimation={{ disabled: !!reduceMotion }}
        onTransform={(_, state) => setZoom(Math.round(state.scale * 100) / 100)}
      >
        {({ zoomIn, zoomOut, resetTransform }) => (
          <>
            <div className="attachment-preview-toolbar">
              <Button
                variant="ghost"
                size="icon-sm"
                disabled={unavailable || zoom <= MIN_ZOOM}
                aria-label={t("attachments.zoomOut")}
                title={t("attachments.zoomOut")}
                onClick={() => zoomOut(ZOOM_STEP, 0)}
              >
                <ZoomOut />
              </Button>
              <Button
                variant="ghost"
                size="sm"
                className="attachment-preview-zoom"
                disabled={unavailable}
                aria-label={t("attachments.resetZoom")}
                title={t("attachments.resetZoom")}
                onClick={() => resetTransform(0)}
              >
                {Math.round(zoom * 100)}%
              </Button>
              <Button
                variant="ghost"
                size="icon-sm"
                disabled={unavailable || zoom >= maxZoom}
                aria-label={t("attachments.zoomIn")}
                title={t("attachments.zoomIn")}
                onClick={() => zoomIn(ZOOM_STEP, 0)}
              >
                <ZoomIn />
              </Button>
              {onPopOut && !standalone && (
                <Button
                  variant="ghost"
                  size="icon-sm"
                  disabled={unavailable}
                  aria-label={t("popout.openInNewWindow")}
                  title={t("popout.openInNewWindow")}
                  onClick={onPopOut}
                >
                  <AppWindow />
                </Button>
              )}
              {onClose && (
                <Button
                  variant="ghost"
                  size="icon-sm"
                  aria-label={t("common.close")}
                  title={t("common.close")}
                  onClick={onClose}
                >
                  <X />
                </Button>
              )}
            </div>
            <div
              ref={viewport}
              className="attachment-preview-viewport"
              data-unavailable={unavailable || undefined}
              tabIndex={unavailable ? undefined : 0}
              role="region"
              aria-label={t("attachments.viewerControls")}
              onPointerDownCapture={(event) =>
                event.currentTarget.focus({ preventScroll: true })
              }
            >
              {unavailable ? (
                <p
                  role="status"
                  className="rounded-md bg-popover px-3 py-2 text-sm text-popover-foreground"
                >
                  {t("chat.imageUnavailable")}
                </p>
              ) : !displaySrc ? (
                <Loader2
                  className="size-6 animate-spin text-muted-foreground"
                  aria-label={t("common.loading")}
                />
              ) : (
                <TransformComponent
                  wrapperStyle={{ width: "100%", height: "100%" }}
                  contentStyle={{
                    width: "100%",
                    height: "100%",
                    alignItems: "center",
                    justifyContent: "center",
                  }}
                >
                  <img
                    src={displaySrc}
                    alt={name}
                    draggable={false}
                    referrerPolicy="no-referrer"
                    onError={() => setFailedSrc(src)}
                  />
                </TransformComponent>
              )}
            </div>
          </>
        )}
      </TransformWrapper>
    </section>
  );
}

export function VideoViewer({
  src,
  name,
  downloadUrl,
  onClose,
  onPopOut,
  standalone = false,
}: {
  src: string;
  name: string;
  downloadUrl?: string;
  onClose?: () => void;
  onPopOut?: () => void;
  standalone?: boolean;
}) {
  const { t } = useTranslation();
  const rootRef = useRef<HTMLElement>(null);
  const [failedSrc, setFailedSrc] = useState<string>();
  const resolvedSrc = useResolvedApiUrl(src);
  const pendingE2EE =
    hasNodeBlobFetcher() && src.startsWith("/api/nodes/") && !resolvedSrc;
  const displaySrc = pendingE2EE ? undefined : (resolvedSrc ?? src);
  const unavailable = !pendingE2EE && failedSrc === src;
  const rawDownload = downloadUrl ?? src;
  const isE2EEDownload =
    hasNodeBlobFetcher() && rawDownload.startsWith("/api/nodes/");
  const href = isE2EEDownload ? (displaySrc ?? rawDownload) : rawDownload;
  const handleDownloadClick = (event: MouseEvent<HTMLAnchorElement>) => {
    if (!isE2EEDownload) return;
    event.preventDefault();
    void downloadApiFile(rawDownload, name);
  };

  useEffect(() => {
    rootRef.current?.focus({ preventScroll: true });
  }, [src]);

  return (
    <section
      ref={rootRef}
      tabIndex={-1}
      className="attachment-preview outline-none"
      data-standalone={standalone || undefined}
      aria-label={t("attachments.videoPreview")}
    >
      {!standalone && (
        <div className="attachment-preview-toolbar">
          <span className="attachment-preview-title" title={name}>
            {name}
          </span>
          <Button
            variant="ghost"
            size="icon-sm"
            asChild
            aria-label={t("files.download")}
            title={t("files.download")}
          >
            <a href={href} download={name} onClick={handleDownloadClick}>
              <Download />
            </a>
          </Button>
          {onPopOut && (
            <Button
              variant="ghost"
              size="icon-sm"
              disabled={unavailable}
              aria-label={t("popout.openInNewWindow")}
              title={t("popout.openInNewWindow")}
              onClick={onPopOut}
            >
              <AppWindow />
            </Button>
          )}
          {onClose && (
            <Button
              variant="ghost"
              size="icon-sm"
              aria-label={t("common.close")}
              title={t("common.close")}
              onClick={onClose}
            >
              <X />
            </Button>
          )}
        </div>
      )}
      <div
        className="attachment-preview-video-viewport"
        onClick={(event) => {
          if (event.target === event.currentTarget) onClose?.();
        }}
      >
        {unavailable ? (
          <div
            role="status"
            className="flex flex-col items-center gap-3 rounded-lg border bg-popover px-4 py-3 text-sm text-popover-foreground"
          >
            <p>{t("attachments.videoUnavailable")}</p>
            <Button variant="outline" size="sm" asChild>
              <a href={href} download={name} onClick={handleDownloadClick}>
                <Download data-icon="inline-start" />
                {t("files.download")}
              </a>
            </Button>
          </div>
        ) : !displaySrc ? (
          <Loader2
            className="size-6 animate-spin text-muted-foreground"
            aria-label={t("common.loading")}
          />
        ) : (
          <video
            src={displaySrc}
            controls
            playsInline
            preload="metadata"
            aria-label={name}
            onError={() => setFailedSrc(src)}
          />
        )}
      </div>
    </section>
  );
}

function clamp(value: number, min: number, max: number) {
  return Math.min(max, Math.max(min, value));
}
