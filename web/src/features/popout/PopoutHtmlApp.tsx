import { useEffect, useMemo, useState } from "react";
import { queryOptions, skipToken, useQuery } from "@tanstack/react-query";
import {
  ChevronLeft,
  ChevronRight,
  Copy,
  Download,
  ExternalLink,
  FolderOpen,
  Globe,
  Monitor,
  RotateCw,
  Smartphone,
  Tablet,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { APIError, clientApi, localQueryClient } from "@/api/client";
import { Dialogs, desktopRuntime, isDesktopApp } from "@/api/desktop";
import { ErrorNotice, Loading } from "@/components/common";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { ToolbarButton } from "@/components/ui/toolbar-button";
import { htmlViewerURL } from "@/features/chat/chatFileLinks";
import { HtmlFrame } from "@/features/files/preview/HtmlFrame";
import { copyTextToClipboard } from "@/lib/clipboard";
import { openHtmlPopout } from "./openPopout";
import {
  isRemoteApiPath,
  parseHtmlPopoutLocation,
  supportsPreviewInfoApi,
  type HtmlPopoutItem,
} from "./popoutModel";
import { PopoutShell } from "./PopoutShell";

type ViewportMode = "full" | "tablet" | "mobile";

function htmlPreviewInfoQuery(src?: string) {
  const canQuery = Boolean(src && supportsPreviewInfoApi(src));
  return queryOptions({
    queryKey: ["popout-html-info", src],
    queryFn:
      canQuery && src
        ? ({ client, signal }) => {
            const url = new URL(src, location.origin);
            url.searchParams.set("info", "true");
            return clientApi<{ path: string; needsImages?: boolean }>(
              client,
              url.pathname.slice("/api".length) + url.search,
              undefined,
              "GET",
              signal,
            );
          }
        : skipToken,
    retry: false,
  });
}

function downloadHtmlAsset(src: string) {
  const url = new URL(src, location.origin);
  url.hash = "";
  url.searchParams.set("download", "true");
  const link = document.createElement("a");
  link.href = url.href;
  link.download = "";
  link.click();
}

export function PopoutHtmlApp() {
  const { t } = useTranslation();
  const [search, setSearch] = useState(() => location.search);
  const initial = useMemo(() => parseHtmlPopoutLocation(search), [search]);
  const [items, setItems] = useState<HtmlPopoutItem[]>(
    () => initial?.items ?? [],
  );
  const [index, setIndex] = useState(() => initial?.index ?? 0);
  const [revision, setRevision] = useState(0);
  const [viewport, setViewport] = useState<ViewportMode>("full");

  useEffect(() => {
    const onPopState = () => setSearch(location.search);
    window.addEventListener("popstate", onPopState);
    return () => window.removeEventListener("popstate", onPopState);
  }, []);

  useEffect(() => {
    setItems(initial?.items ?? []);
    setIndex(initial?.index ?? 0);
    setRevision(0);
  }, [initial]);

  const active = items[index];
  const canQueryInfo = Boolean(active && supportsPreviewInfoApi(active.src));
  const info = useQuery(htmlPreviewInfoQuery(active?.src));
  const resolvedPath = info.data?.path ?? active?.filePath;
  const desktop = isDesktopApp();
  const localDesktop = Boolean(desktop && active && !isRemoteApiPath(active.src));

  const syncUrl = (nextItem: HtmlPopoutItem) => {
    try {
      const params = new URLSearchParams(location.search);
      params.set("src", nextItem.src);
      params.set("title", nextItem.title);
      if (nextItem.filePath) params.set("filePath", nextItem.filePath);
      else params.delete("filePath");
      history.replaceState(null, "", `${location.pathname}?${params.toString()}`);
    } catch {
      // Ignore history sync errors.
    }
  };

  const step = (delta: -1 | 1) => {
    if (items.length <= 1) return;
    const nextIndex = Math.max(0, Math.min(items.length - 1, index + delta));
    if (nextIndex === index) return;
    setIndex(nextIndex);
    setRevision(0);
    const nextItem = items[nextIndex];
    if (nextItem) syncUrl(nextItem);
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
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [items.length, index]);

  const title = active?.title || t("popout.htmlTitle");
  const isError = !active || (canQueryInfo && info.isError);
  const isLoading = Boolean(active && canQueryInfo && info.isPending);

  async function openInSystemBrowser() {
    if (!active) return;
    try {
      if (localDesktop && resolvedPath) {
        const hash = new URL(active.src, location.origin).hash;
        await Dialogs.openPreviewInBrowser(resolvedPath, hash);
      } else if (!desktop) {
        const viewer = supportsPreviewInfoApi(active.src)
          ? htmlViewerURL(active.src)
          : active.src;
        window.open(viewer, "_blank", "noopener,noreferrer");
      }
    } catch (error) {
      toast.error(error instanceof Error ? error.message : String(error));
    }
  }

  async function copyFilePath() {
    if (!resolvedPath) return;
    try {
      await copyTextToClipboard(resolvedPath);
      toast.success(t("chat.copied"));
    } catch (error) {
      toast.error(error instanceof Error ? error.message : String(error));
    }
  }

  async function revealInFolder() {
    if (!resolvedPath) return;
    try {
      await Dialogs.showItemInFolder(resolvedPath);
    } catch (error) {
      toast.error(error instanceof Error ? error.message : String(error));
    }
  }

  return (
    <PopoutShell
      title={title}
      icon={<Globe aria-hidden="true" />}
      leading={
        items.length > 1 ? (
          <div className="flex shrink-0 items-center gap-0.5">
            <ToolbarButton
              type="button"
              label={t("chat.htmlPreviewPrev")}
              disabled={index === 0}
              onClick={() => step(-1)}
            >
              <ChevronLeft />
            </ToolbarButton>
            <span className="px-1 text-xs text-muted-foreground tabular-nums">
              {index + 1} / {items.length}
            </span>
            <ToolbarButton
              type="button"
              label={t("chat.htmlPreviewNext")}
              disabled={index === items.length - 1}
              onClick={() => step(1)}
            >
              <ChevronRight />
            </ToolbarButton>
          </div>
        ) : undefined
      }
      actions={
        active && !isError ? (
          <>
            <ToggleGroup
              type="single"
              variant="segmented"
              size="sm"
              required
              value={viewport}
              onValueChange={(value) => {
                if (value === "full" || value === "tablet" || value === "mobile") {
                  setViewport(value);
                }
              }}
              aria-label={t("popout.viewport")}
              className="mr-1"
            >
              <ToggleGroupItem
                value="full"
                aria-label={t("popout.viewportFull")}
                title={t("popout.viewportFull")}
              >
                <Monitor className="size-3.5" />
              </ToggleGroupItem>
              <ToggleGroupItem
                value="tablet"
                aria-label={t("popout.viewportTablet")}
                title={t("popout.viewportTablet")}
              >
                <Tablet className="size-3.5" />
              </ToggleGroupItem>
              <ToggleGroupItem
                value="mobile"
                aria-label={t("popout.viewportMobile")}
                title={t("popout.viewportMobile")}
              >
                <Smartphone className="size-3.5" />
              </ToggleGroupItem>
            </ToggleGroup>
            <ToolbarButton
              type="button"
              label={t("browser.reload")}
              onClick={() => setRevision((value) => value + 1)}
            >
              <RotateCw />
            </ToolbarButton>
            {localDesktop ? (
              <ToolbarButton
                type="button"
                label={t("browser.external")}
                disabled={!resolvedPath}
                onClick={() => void openInSystemBrowser()}
              >
                <ExternalLink />
              </ToolbarButton>
            ) : !desktop ? (
              <>
                <ToolbarButton
                  type="button"
                  label={t("chat.htmlPreviewOpenTab")}
                  onClick={() => void openInSystemBrowser()}
                >
                  <ExternalLink />
                </ToolbarButton>
                <ToolbarButton
                  type="button"
                  label={t("chat.htmlPreviewDownload")}
                  onClick={() => downloadHtmlAsset(active.src)}
                >
                  <Download />
                </ToolbarButton>
              </>
            ) : (
              <ToolbarButton
                type="button"
                label={t("chat.htmlPreviewDownload")}
                onClick={() => downloadHtmlAsset(active.src)}
              >
                <Download />
              </ToolbarButton>
            )}
            {resolvedPath && (
              <ToolbarButton
                type="button"
                label={t("files.copyPath")}
                onClick={() => void copyFilePath()}
              >
                <Copy />
              </ToolbarButton>
            )}
            {localDesktop && resolvedPath && (
              <ToolbarButton
                type="button"
                label={t(
                  desktopRuntime().platform === "darwin"
                    ? "files.revealInFinder"
                    : "files.revealInFileManager",
                )}
                onClick={() => void revealInFolder()}
              >
                <FolderOpen />
              </ToolbarButton>
            )}
          </>
        ) : undefined
      }
    >
      {isError ? (
        <div className="p-6">
          <ErrorNotice
            error={
              !active ||
              (info.error instanceof APIError && info.error.status === 404)
                ? t("chat.htmlPreviewUnavailable")
                : info.error instanceof APIError && info.error.status === 401
                  ? t("chat.htmlPreviewPairHint")
                  : info.error
            }
            retry={
              active && canQueryInfo
                ? () => void localQueryClient.invalidateQueries({ queryKey: ["popout-html-info", active.src] })
                : undefined
            }
          />
        </div>
      ) : isLoading ? (
        <Loading />
      ) : (
        <div className="popout-html-stage" data-viewport={viewport}>
          <div className="popout-html-frame-wrap">
            {active.src.includes("/attachments/") && info.data?.needsImages && (
              <p
                role="note"
                className="border-b bg-muted px-3 py-1.5 text-xs text-muted-foreground"
              >
                {t("chat.htmlPreviewMissingImages")}
              </p>
            )}
            <HtmlFrame
              key={`${index}:${revision}`}
              src={active.src}
              title={active.title}
              className="chat-visualization-frame min-h-0 w-full flex-1 border-0"
              onNavigate={(next) => {
                if (next.newTab) {
                  void openHtmlPopout({
                    items: [{ src: next.src, title: next.title }],
                    index: 0,
                  });
                  return;
                }
                if (next.src === active.src) {
                  setRevision((value) => value + 1);
                  return;
                }
                const matched = items.findIndex((item) => item.src === next.src);
                if (matched >= 0) {
                  setIndex(matched);
                  syncUrl(items[matched]!);
                  return;
                }
                const updated: HtmlPopoutItem = {
                  src: next.src,
                  title: next.title,
                };
                setItems((prev) =>
                  prev.map((item, i) => (i === index ? updated : item)),
                );
                syncUrl(updated);
              }}
            />
          </div>
        </div>
      )}
    </PopoutShell>
  );
}
