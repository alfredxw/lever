import { PreviewFailure, PreviewUnavailable } from "./PreviewUnavailable";
import { useEffect, useState } from "react";
import { toast } from "sonner";
import { Loading } from "@/components/common";
import { ImageViewer } from "@/components/ImageViewer";
import { canOpenPopoutForSrc, openMediaPopout } from "@/features/popout/openPopout";
import { usePreviewWorker } from "./usePreviewWorker";

export default function ImageFilePreview({
  src,
  popoutSrc,
  name,
}: {
  src: string;
  popoutSrc?: string;
  name: string;
}) {
  const effectivePopoutSrc = popoutSrc ?? src;
  return /\.(heic|heif|tiff?)$/i.test(name) ? (
    <DecodedImage src={src} popoutSrc={effectivePopoutSrc} name={name} />
  ) : (
    <LoadedImage src={src} popoutSrc={effectivePopoutSrc} name={name} />
  );
}
function DecodedImage({
  src,
  popoutSrc,
  name,
}: {
  src: string;
  popoutSrc: string;
  name: string;
}) {
  const { result, error } = usePreviewWorker<{ blob: Blob }>(
    src,
    () =>
      new Worker(new URL("./imageDecode.worker.ts", import.meta.url), {
        type: "module",
      }),
    { heif: /\.(heic|heif)$/i.test(name) },
  );
  const [url, setUrl] = useState<string>();
  useEffect(() => {
    if (!result) return;
    const url = URL.createObjectURL(result.blob);
    setUrl(url);
    return () => URL.revokeObjectURL(url);
  }, [result]);
  if (error) return <PreviewFailure error={error} />;
  return url ? (
    <LoadedImage src={url} popoutSrc={popoutSrc} name={name} />
  ) : (
    <Loading />
  );
}
function LoadedImage({
  src,
  popoutSrc,
  name,
}: {
  src: string;
  popoutSrc: string;
  name: string;
}) {
  const [state, setState] = useState<"loading" | "ready" | "error">("loading");
  useEffect(() => {
    const image = new Image();
    image.onload = () => setState("ready");
    image.onerror = () => setState("error");
    image.src = src;
    return () => {
      image.onload = null;
      image.onerror = null;
      image.src = "";
    };
  }, [src]);
  if (state === "error") return <PreviewUnavailable />;
  const displayName = name.split(/[\\/]/).filter(Boolean).at(-1) || name;
  const onPopOut = canOpenPopoutForSrc(popoutSrc)
    ? () => {
        void openMediaPopout({
          items: [{ src: popoutSrc, name: displayName, kind: "image" }],
          index: 0,
        }).catch((error) => {
          toast.error(error instanceof Error ? error.message : String(error));
        });
      }
    : undefined;
  return state === "ready" ? (
    <div className="file-image-viewer">
      <ImageViewer src={src} name={name} onPopOut={onPopOut} />
    </div>
  ) : (
    <Loading />
  );
}
