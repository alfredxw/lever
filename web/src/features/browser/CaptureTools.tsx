import { useEffect, useRef, useState } from "react";
import { Scan, Video, Square, Undo2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogTitle,
  DialogDescription,
  DialogFooter,
} from "@/components/ui/dialog";
import { useEventCallback } from "@/hooks/useEventCallback";

type Box = { x: number; y: number; w: number; h: number };
type Props = {
  frame: () => Promise<CanvasImageSource & { width: number; height: number }>;
  add: (file: File) => void;
  disabled: boolean;
  overlay?: (open: boolean) => void;
};

export function CaptureTools({ frame, add, disabled, overlay }: Props) {
  const { t } = useTranslation();
  const [shot, setShot] = useState<Awaited<ReturnType<Props["frame"]>>>();
  const [boxes, setBoxes] = useState<Box[]>([]);
  const [live, setLive] = useState(false);
  const canvas = useRef<HTMLCanvasElement>(null);
  const start = useRef<Box | null>(null);
  const recorder = useRef<MediaRecorder | null>(null);
  const mounted = useRef(false);
  const deliver = useEventCallback(add);
  const releaseOverlay = useEventCallback(() => overlay?.(false));
  const starting = useRef(false);
  const close = () => {
    setShot(undefined);
    overlay?.(false);
    setBoxes([]);
    start.current = null;
  };
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
      starting.current = false;
      if (recorder.current?.state === "recording") recorder.current.stop();
      releaseOverlay();
    };
  }, [releaseOverlay]);
  useEffect(() => {
    if (disabled && recorder.current?.state === "recording")
      recorder.current.stop();
  }, [disabled]);
  function draw(rects: Box[]) {
    const c = canvas.current,
      ctx = c?.getContext("2d");
    if (!ctx || !shot || !c) return;
    ctx.drawImage(shot, 0, 0, c.width, c.height);
    const unit = Math.max(1, c.width / 1100);
    rects.forEach(({ x, y, w, h }, i) => {
      ctx.strokeStyle = "#fff";
      ctx.lineWidth = 5 * unit;
      ctx.strokeRect(x, y, w, h);
      ctx.strokeStyle = ctx.fillStyle = "#d92648";
      ctx.lineWidth = 3 * unit;
      ctx.strokeRect(x, y, w, h);
      const r = 12 * unit,
        cx = Math.min(c.width - r, x + r),
        cy = Math.min(c.height - r, y + r);
      ctx.beginPath();
      ctx.arc(cx, cy, r, 0, Math.PI * 2);
      ctx.fill();
      ctx.fillStyle = "white";
      ctx.font = "bold " + 14 * unit + "px sans-serif";
      ctx.textAlign = "center";
      ctx.textBaseline = "middle";
      ctx.fillText(String(i + 1), cx, cy);
    });
  }
  function point(e: React.PointerEvent<HTMLCanvasElement>) {
    const c = e.currentTarget,
      r = c.getBoundingClientRect();
    const x = Math.min(
        c.width,
        Math.max(0, ((e.clientX - r.left) * c.width) / r.width),
      ),
      y = Math.min(
        c.height,
        Math.max(0, ((e.clientY - r.top) * c.height) / r.height),
      );
    const a = start.current ?? { x, y };
    return {
      x: Math.min(x, a.x),
      y: Math.min(y, a.y),
      w: Math.abs(x - a.x),
      h: Math.abs(y - a.y),
    };
  }
  async function snapshot() {
    try {
      const src = await frame();
      if (!mounted.current) return;
      const copy = document.createElement("canvas");
      const scale = Math.min(1, 1800 / src.width, 1800 / src.height);
      copy.width = src.width * scale;
      copy.height = src.height * scale;
      copy.getContext("2d")!.drawImage(src, 0, 0, copy.width, copy.height);
      setShot(copy);
      overlay?.(true);
    } catch (err) {
      toast.error(String(err));
    }
  }
  async function record() {
    if (live) {
      if (recorder.current?.state === "recording") recorder.current.stop();
      else if (starting.current) {
        starting.current = false;
        setLive(false);
      }
      return;
    }
    starting.current = true;
    setLive(true);
    let stream: MediaStream | undefined;
    try {
      const first = await frame();
      if (!mounted.current || !starting.current) return;
      starting.current = false;
      const c = document.createElement("canvas"),
        ctx = c.getContext("2d")!;
      const scale = Math.min(1, 1440 / first.width, 1440 / first.height);
      c.width = 2 * Math.ceil((first.width * scale) / 2);
      c.height = 2 * Math.ceil((first.height * scale) / 2);
      stream = c.captureStream(10);
      const mimeType = MediaRecorder.isTypeSupported("video/webm")
        ? "video/webm"
        : "video/mp4";
      const rec = new MediaRecorder(stream, {
        mimeType,
        videoBitsPerSecond: 3000000,
      });
      recorder.current = rec;
      const chunks: Blob[] = [];
      rec.ondataavailable = (e) => {
        if (e.data.size) chunks.push(e.data);
      };
      let failed = false;
      rec.onerror = () => {
        failed = true;
        toast.error(t("browser.recordFailed"));
      };
      const timer = window.setTimeout(() => {
        if (rec.state === "recording") rec.stop();
      }, 60000);
      rec.onstop = () => {
        clearTimeout(timer);
        stream?.getTracks().forEach((track) => track.stop());
        recorder.current = null;
        if (!mounted.current) return;
        setLive(false);
        if (chunks.length && !failed)
          deliver(
            new File(chunks, ["browser", mimeType.split("/")[1]].join("."), {
              type: mimeType,
            }),
          );
      };
      rec.start(1000);
      let src = first;
      while (rec.state === "recording") {
        ctx.drawImage(src, 0, 0, c.width, c.height);
        await new Promise((resolve) => setTimeout(resolve, 100));
        if (rec.state !== "recording") break;
        src = await frame();
      }
    } catch (err) {
      if (recorder.current?.state === "recording") recorder.current.stop();
      else {
        stream?.getTracks().forEach((track) => track.stop());
        setLive(false);
      }
      toast.error(String(err));
    }
  }
  const label = t(live ? "browser.stopRecording" : "browser.record");
  return (
    <>
      <Button
        type="button"
        size="icon-sm"
        variant="ghost"
        disabled={disabled || live}
        title={t("browser.annotate")}
        aria-label={t("browser.annotate")}
        onClick={snapshot}
      >
        <Scan />
      </Button>
      {typeof MediaRecorder !== "undefined" &&
        typeof HTMLCanvasElement.prototype.captureStream === "function" && (
          <Button
            type="button"
            size="icon-sm"
            variant="ghost"
            disabled={disabled && !live}
            title={label}
            aria-label={label}
            aria-pressed={live}
            onClick={record}
          >
            {live ? (
              <Square className="fill-destructive text-destructive" />
            ) : (
              <Video />
            )}
          </Button>
        )}
      <Dialog
        open={!!shot}
        onOpenChange={(v) => {
          if (!v) close();
        }}
      >
        <DialogContent className="sm:max-w-[88vw]">
          <DialogTitle>{t("browser.annotate")}</DialogTitle>
          <DialogDescription>{t("browser.draw")}</DialogDescription>
          {shot && (
            <canvas
              ref={(c) => {
                canvas.current = c;
                if (c) draw(boxes);
              }}
              width={shot.width}
              height={shot.height}
              className="mx-auto max-h-[60vh] max-w-full touch-none cursor-crosshair"
              onPointerDown={(e) => {
                if (!e.isPrimary || e.button !== 0) return;
                start.current = point(e);
                e.currentTarget.setPointerCapture(e.pointerId);
              }}
              onPointerMove={(e) => {
                if (start.current && e.isPrimary) draw([...boxes, point(e)]);
              }}
              onPointerCancel={() => {
                start.current = null;
                draw(boxes);
              }}
              onPointerUp={(e) => {
                if (!start.current || !e.isPrimary) return;
                const b = point(e);
                start.current = null;
                if (b.w > 5 && b.h > 5) setBoxes([...boxes, b]);
                else draw(boxes);
              }}
            />
          )}
          <DialogFooter>
            <Button
              type="button"
              variant="ghost"
              disabled={!boxes.length}
              onClick={() => setBoxes(boxes.slice(0, -1))}
            >
              <Undo2 />
              {t("browser.undoMark")}
            </Button>
            <Button
              type="button"
              disabled={!boxes.length}
              onClick={() =>
                canvas.current?.toBlob(
                  (blob) => {
                    if (blob && mounted.current) {
                      deliver(
                        new File([blob], "annotation.jpg", { type: blob.type }),
                      );
                      close();
                    }
                  },
                  "image/jpeg",
                  0.92,
                )
              }
            >
              {t("files.addToChat")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  );
}
