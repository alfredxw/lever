import { useEffect, useMemo, useState } from "react";
import {
  ChevronLeft,
  ChevronRight,
  Copy,
  Download,
  Film,
  Image as ImageIcon,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { ErrorNotice, Loading } from "@/components/common";
import { ImageViewer, VideoViewer } from "@/components/ImageViewer";
import { ToolbarButton } from "@/components/ui/toolbar-button";
import { usePreviewWorker } from "@/features/files/preview/usePreviewWorker";
import {
  parseMediaPopoutLocation,
  type MediaPopoutItem,
} from "./popoutModel";
import { PopoutShell } from "./PopoutShell";

function needsImageDecodeWorker(item: MediaPopoutItem): boolean {
  return (
    item.kind !== "video" &&
    !item.src.startsWith("data:") &&
    /\.(heic|heif|tiff?)$/i.test(item.name)
  );
}

function DecodedPopoutImage({
  item,
}: {
  item: MediaPopoutItem;
}) {
  const { result, error } = usePreviewWorker<{ blob: Blob }>(
    item.src,
    () =>
      new Worker(
        new URL("../files/preview/imageDecode.worker.ts", import.meta.url),
        { type: "module" },
      ),
    { heif: /\.(heic|heif)$/i.test(item.name) },
  );
  const [url, setUrl] = useState<string>();
  useEffect(() => {
    if (!result) return;
    const objectUrl = URL.createObjectURL(result.blob);
    setUrl(objectUrl);
    return () => URL.revokeObjectURL(objectUrl);
  }, [result]);

  if (error) {
    return (
      <div className="p-6">
        <ErrorNotice error={error} />
      </div>
    );
  }
  if (!url) return <Loading />;
  return (
    <ImageViewer
      key={url}
      src={url}
      name={item.name}
      maxZoom={item.maxZoom}
      standalone
    />
  );
}

async function copyImageSrcToClipboard(src: string, copyFailedLabel: string) {
  const blob = await fetch(src, { credentials: "same-origin" }).then((res) => {
    if (!res.ok) throw new Error(res.statusText || copyFailedLabel);
    return res.blob();
  });
  let pngBlob = blob;
  if (blob.type !== "image/png") {
    const img = new Image();
    const objectUrl = URL.createObjectURL(blob);
    try {
      await new Promise<void>((resolve, reject) => {
        img.onload = () => resolve();
        img.onerror = () => reject(new Error(copyFailedLabel));
        img.src = objectUrl;
      });
      const width = img.naturalWidth || img.width;
      const height = img.naturalHeight || img.height;
      if (!width || !height) throw new Error(copyFailedLabel);
      const canvas = document.createElement("canvas");
      canvas.width = width;
      canvas.height = height;
      canvas.getContext("2d")?.drawImage(img, 0, 0, width, height);
      pngBlob = await new Promise<Blob>((resolve, reject) =>
        canvas.toBlob(
          (out) => (out ? resolve(out) : reject(new Error(copyFailedLabel))),
          "image/png",
        ),
      );
    } finally {
      URL.revokeObjectURL(objectUrl);
    }
  }
  await navigator.clipboard.write([new ClipboardItem({ "image/png": pngBlob })]);
}

export function PopoutMediaApp() {
  const { t } = useTranslation();
  const [search, setSearch] = useState(() => location.search);
  const initial = useMemo(() => parseMediaPopoutLocation(search), [search]);
  const items = initial?.items ?? [];
  const [index, setIndex] = useState(() => initial?.index ?? 0);

  useEffect(() => {
    const onPopState = () => setSearch(location.search);
    window.addEventListener("popstate", onPopState);
    return () => window.removeEventListener("popstate", onPopState);
  }, []);

  useEffect(() => {
    setIndex(initial?.index ?? 0);
  }, [initial]);

  const active = items[index];
  const isVideo = active?.kind === "video";
  const downloadHref = active ? (active.downloadUrl ?? active.src) : undefined;
  const title = active?.name || t("popout.mediaTitle");

  const step = (delta: -1 | 1) => {
    if (items.length <= 1) return;
    setIndex((current) => (current + delta + items.length) % items.length);
  };

  useEffect(() => {
    if (items.length <= 1) return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (
        event.defaultPrevented ||
        event.isComposing ||
        event.metaKey ||
        event.ctrlKey ||
        event.altKey ||
        event.shiftKey
      ) {
        return;
      }
      const target = event.target as HTMLElement | null;
      if (
        target &&
        (target.tagName === "INPUT" ||
          target.tagName === "TEXTAREA" ||
          target.tagName === "SELECT" ||
          target.isContentEditable)
      ) {
        return;
      }
      if (event.key === "ArrowLeft") {
        event.preventDefault();
        step(-1);
      } else if (event.key === "ArrowRight") {
        event.preventDefault();
        step(1);
      }
    };
    window.addEventListener("keydown", onKeyDown, true);
    return () => window.removeEventListener("keydown", onKeyDown, true);
  }, [items.length]);

  async function handleCopyImage() {
    if (!active || isVideo) return;
    try {
      await copyImageSrcToClipboard(active.src, t("chat.copyFailed"));
      toast.success(t("chat.copied"));
    } catch (error) {
      toast.error(error instanceof Error ? error.message : String(error));
    }
  }

  return (
    <PopoutShell
      title={title}
      icon={isVideo ? <Film aria-hidden="true" /> : <ImageIcon aria-hidden="true" />}
      leading={
        items.length > 1 ? (
          <div className="flex shrink-0 items-center gap-0.5">
            <ToolbarButton
              type="button"
              label={t("tasks.previousImage")}
              onClick={() => step(-1)}
            >
              <ChevronLeft />
            </ToolbarButton>
            <span className="px-1 text-xs text-muted-foreground tabular-nums">
              {index + 1} / {items.length}
            </span>
            <ToolbarButton
              type="button"
              label={t("tasks.nextImage")}
              onClick={() => step(1)}
            >
              <ChevronRight />
            </ToolbarButton>
          </div>
        ) : undefined
      }
      actions={
        active ? (
          <>
            {!isVideo && !needsImageDecodeWorker(active) && (
              <ToolbarButton
                type="button"
                label={t("tasks.image.copy")}
                onClick={() => void handleCopyImage()}
              >
                <Copy />
              </ToolbarButton>
            )}
            {downloadHref && (
              <ToolbarButton
                asChild
                label={t("files.download")}
              >
                <a href={downloadHref} download={active.name}>
                  <Download />
                </a>
              </ToolbarButton>
            )}
          </>
        ) : undefined
      }
    >
      {!active ? (
        <div className="p-6">
          <ErrorNotice error={t("chat.imageUnavailable")} />
        </div>
      ) : (
        <div className="popout-media-stage">
          {isVideo ? (
            <VideoViewer
              key={active.src}
              src={active.src}
              name={active.name}
              downloadUrl={active.downloadUrl}
              standalone
            />
          ) : needsImageDecodeWorker(active) ? (
            <DecodedPopoutImage key={active.src} item={active} />
          ) : (
            <ImageViewer
              key={active.src}
              src={active.src}
              name={active.name}
              maxZoom={active.maxZoom}
              standalone
            />
          )}
        </div>
      )}
    </PopoutShell>
  );
}
