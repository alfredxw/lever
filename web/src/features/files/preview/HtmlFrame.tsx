import {
  useEffect,
  useRef,
  useState,
  type ComponentProps,
  type Ref,
} from "react";
import { fetchApiBlob, hasNodeBlobFetcher } from "@/api/client";
import { useEventCallback } from "@/hooks/useEventCallback";
import {
  mapIsolatedPreviewNavigation,
  parseIsolatedPreviewLocation,
  type HtmlPreviewNavigation,
  type StaticPreviewAnchor,
} from "./htmlPreviewNavigation";

const HTML_PREVIEW_SANDBOX =
  "allow-scripts allow-same-origin allow-forms allow-popups allow-downloads allow-modals allow-popups-to-escape-sandbox";
// In Cloud Web E2EE mode, HTML is rendered via srcDoc without allow-same-origin
// so untrusted documents execute in an isolated opaque origin and cannot access
// Cloud Web's sessionStorage/localStorage E2EE credentials.
const E2EE_HTML_PREVIEW_SANDBOX =
  "allow-scripts allow-forms allow-popups allow-downloads allow-modals allow-popups-to-escape-sandbox";

function assignRef<T>(ref: Ref<T> | undefined, value: T | null) {
  if (typeof ref === "function") ref(value);
  else if (ref) ref.current = value;
}

function sameLogicalPreviewTarget(a: string, b: string, origin: string): boolean {
  if (a === b) return true;
  try {
    const ua = new URL(a, origin);
    const ub = new URL(b, origin);
    return (
      ua.origin === ub.origin &&
      ua.pathname === ub.pathname &&
      (ua.searchParams.get("path") ?? "") === (ub.searchParams.get("path") ?? "") &&
      ua.hash === ub.hash
    );
  } catch {
    return false;
  }
}

export function HtmlFrame({
  ref,
  src,
  onNavigate,
  navigationBasePath: _navigationBasePath,
  ...props
}: Pick<
  ComponentProps<"iframe">,
  "ref" | "className" | "style" | "loading"
> & {
  src: string;
  title: string;
  navigationBasePath?: string;
  onNavigate?: (target: HtmlPreviewNavigation) => void;
}) {
  const frame = useRef<HTMLIFrameElement | null>(null);
  const [rendered, setRendered] = useState({ src, gen: 0 });
  const [e2eeDoc, setE2eeDoc] = useState<{ src: string; html: string }>();
  const syncedSrcRef = useRef<string | null>(null);
  const lastPropSrcRef = useRef(src);
  const anchorRef = useRef<StaticPreviewAnchor | null>(null);
  const useE2EESrcDoc =
    hasNodeBlobFetcher() && rendered.src.startsWith("/api/nodes/");

  useEffect(() => {
    if (!useE2EESrcDoc) return;
    const controller = new AbortController();
    let active = true;
    const fetchUrl = rendered.src.split("#", 1)[0];
    void fetchApiBlob(fetchUrl, controller.signal)
      .then(({ blob }) => blob.text())
      .then((html) => {
        if (active) setE2eeDoc({ src: rendered.src, html });
      })
      .catch(() => {
        /* Leave empty if aborted or host disconnected. */
      });
    return () => {
      active = false;
      controller.abort();
    };
  }, [useE2EESrcDoc, rendered.src, rendered.gen]);

  // Sync the underlying iframe when the parent selects a different document
  // (e.g. prev/next preview or link click), while skipping redundant reloads when
  // the src change was reported from inside the iframe itself.
  useEffect(() => {
    if (src === lastPropSrcRef.current) return;
    lastPropSrcRef.current = src;
    if (
      syncedSrcRef.current !== null &&
      sameLogicalPreviewTarget(syncedSrcRef.current, src, location.origin)
    ) {
      syncedSrcRef.current = null;
      return;
    }
    syncedSrcRef.current = null;
    anchorRef.current = null;
    setRendered((prev) => ({
      src,
      gen: prev.src === src ? prev.gen + 1 : prev.gen,
    }));
  }, [src]);

  const handleMessage = useEventCallback((event: MessageEvent) => {
    if (event.source !== frame.current?.contentWindow) return;
    const data = event.data;
    if (!data || typeof data !== "object") return;
    const { type, prefix, path, hash, newTab } = data as {
      type?: unknown;
      prefix?: unknown;
      path?: unknown;
      hash?: unknown;
      newTab?: unknown;
    };
    if (
      (type !== "lever:preview-location" && type !== "lever:preview-navigate") ||
      typeof prefix !== "string" ||
      typeof path !== "string" ||
      typeof hash !== "string"
    ) {
      return;
    }
    const parsed = parseIsolatedPreviewLocation(prefix, path, hash);
    if (!parsed) return;

    if (type === "lever:preview-location") {
      if (
        !anchorRef.current ||
        anchorRef.current.staticPrefix !== parsed.prefix
      ) {
        anchorRef.current = {
          logicalSrc: lastPropSrcRef.current,
          staticPrefix: parsed.prefix,
          initialRel: parsed.relativePath,
        };
        return;
      }
      if (!onNavigate) return;
      const mapped = mapIsolatedPreviewNavigation(
        anchorRef.current,
        parsed,
        location.origin,
      );
      if (
        !mapped ||
        sameLogicalPreviewTarget(mapped.src, lastPropSrcRef.current, location.origin)
      ) {
        return;
      }
      syncedSrcRef.current = mapped.src;
      onNavigate(mapped);
      return;
    }

    if (!anchorRef.current || !onNavigate) return;
    const mapped = mapIsolatedPreviewNavigation(
      anchorRef.current,
      parsed,
      location.origin,
    );
    if (!mapped) return;
    onNavigate(newTab === true ? { ...mapped, newTab: true } : mapped);
  });

  useEffect(() => {
    window.addEventListener("message", handleMessage);
    return () => window.removeEventListener("message", handleMessage);
  }, [handleMessage]);

  if (useE2EESrcDoc) {
    const html = e2eeDoc?.src === rendered.src ? e2eeDoc.html : undefined;
    return (
      <iframe
        {...props}
        key={`${rendered.gen}:${rendered.src}`}
        ref={(node) => {
          frame.current = node;
          assignRef(ref, node);
        }}
        srcDoc={html ?? ""}
        sandbox={E2EE_HTML_PREVIEW_SANDBOX}
        referrerPolicy="no-referrer"
      />
    );
  }

  return (
    <iframe
      {...props}
      key={rendered.gen}
      ref={(node) => {
        frame.current = node;
        assignRef(ref, node);
      }}
      src={rendered.src}
      sandbox={HTML_PREVIEW_SANDBOX}
      referrerPolicy="no-referrer"
    />
  );
}
