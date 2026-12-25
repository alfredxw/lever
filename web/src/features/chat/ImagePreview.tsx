import {
  createContext,
  lazy,
  Suspense,
  useContext,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { toast } from "sonner";
import { canOpenPopoutForSrc, openMediaPopout } from "@/features/popout/openPopout";

const ImageViewer = lazy(() =>
  import("@/components/ImageViewer").then((m) => ({ default: m.ImageViewer })),
);
const VideoViewer = lazy(() =>
  import("@/components/ImageViewer").then((m) => ({ default: m.VideoViewer })),
);

export type PreviewImage = {
  id: string;
  name: string;
  src: string;
  originSrc?: string;
  kind?: "image" | "video";
  downloadUrl?: string;
};

const ImagePreviewContext = createContext<{
  file: PreviewImage | null;
  open: (file: PreviewImage) => void;
  close: (options?: { restoreFocus?: boolean }) => void;
} | null>(null);

// Each conversation owns its preview. The composer stays mounted and editable
// while the viewer covers only the message history above it.
export function ImagePreviewProvider({ children }: { children: ReactNode }) {
  const [file, setFile] = useState<PreviewImage | null>(null);
  const root = useRef<HTMLDivElement>(null);
  const preview = useMemo(() => {
    function focusComposer() {
      const scope = root.current;
      if (!scope) return;
      Array.from(
        scope.querySelectorAll<HTMLElement>('.composer [role="textbox"]'),
      )
        .find((editor) => editor.closest(".image-preview-scope") === scope)
        ?.focus({ preventScroll: true });
    }
    return {
      file,
      open(next: PreviewImage) {
        setFile(next);
        if (next.kind !== "video") focusComposer();
      },
      close({ restoreFocus = true } = {}) {
        setFile(null);
        if (restoreFocus) focusComposer();
      },
    };
  }, [file]);
  return (
    <ImagePreviewContext.Provider value={preview}>
      <div
        ref={root}
        className="image-preview-scope"
        data-preview-open={file ? "" : undefined}
        onKeyDown={(event) => {
          if (
            file &&
            event.key === "Escape" &&
            !event.defaultPrevented &&
            !event.nativeEvent.isComposing
          ) {
            event.preventDefault();
            event.stopPropagation();
            preview.close();
          }
        }}
      >
        {children}
      </div>
    </ImagePreviewContext.Provider>
  );
}

export function useImagePreview() {
  const context = useContext(ImagePreviewContext);
  if (!context) throw new Error("ImagePreviewProvider is required");
  return context;
}

export function ImagePreview() {
  const { file, close } = useImagePreview();
  if (!file) return null;
  const popoutSrc = file.originSrc ?? file.src;
  const popOut = canOpenPopoutForSrc(popoutSrc)
    ? () => {
        void openMediaPopout({
          items: [
            {
              id: file.id,
              src: popoutSrc,
              name: file.name,
              kind: file.kind,
              downloadUrl: file.downloadUrl,
            },
          ],
          index: 0,
        })
          .then((opened) => {
            if (opened) close({ restoreFocus: false });
          })
          .catch((error) => {
            toast.error(error instanceof Error ? error.message : String(error));
          });
      }
    : undefined;
  if (file.kind === "video") {
    return (
      <Suspense fallback={null}>
        <VideoViewer
          key={file.id}
          src={file.src}
          name={file.name}
          downloadUrl={file.downloadUrl}
          onPopOut={popOut}
          onClose={close}
        />
      </Suspense>
    );
  }
  return (
    <Suspense fallback={null}>
      <ImageViewer
        key={file.id}
        src={file.src}
        name={file.name}
        onPopOut={popOut}
        onClose={close}
      />
    </Suspense>
  );
}
