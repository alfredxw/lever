import {
  createContext,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react";
import {
  queryOptions,
  skipToken,
  useQuery,
  type QueryClient,
} from "@tanstack/react-query";
import { cn } from "cn";
import {
  AppWindow,
  ChevronLeft,
  ChevronRight,
  ChevronUp,
  Copy,
  Download,
  ExternalLink,
  Eye,
  FolderOpen,
  Globe,
  Maximize2,
  RotateCw,
  type LucideIcon,
} from "lucide-react";
import { isDesktopApp, desktopRuntime } from "@/api/desktop";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { APIError, clientApi, hasNodeBlobFetcher, localQueryClient } from "@/api/client";
import { downloadApiFile } from "@/api/mediaUrl";
import { useHost } from "@/api/hostContext";
import { Dialogs } from "@/api/desktop";
import { ErrorNotice, Loading } from "@/components/common";
import {
  ActionContextMenu,
  type MenuAction,
  type MenuAnchor,
} from "@/components/ui/action-context-menu";
import { Dialog, DialogContent, DialogTitle } from "@/components/ui/dialog";
import { ToolbarButton } from "@/components/ui/toolbar-button";
import { TooltipProvider } from "@/components/ui/tooltip";
import { HtmlFrame } from "@/features/files/preview/HtmlFrame";
import { canOpenPopoutForSrc, openHtmlPopout } from "@/features/popout/openPopout";
import { copyTextToClipboard } from "@/lib/clipboard";
import type { HtmlPreviewNavigation } from "@/features/files/preview/htmlPreviewNavigation";
import { useEventCallback } from "@/hooks/useEventCallback";
import {
  disambiguateHtmlPreviews,
  htmlViewerURL,
  parseHtmlPreviewURL,
  type HtmlPreview,
} from "./chatFileLinks";

function previewFile(
  src: string,
  client: QueryClient = localQueryClient,
  signal?: AbortSignal,
) {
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

function previewFileQuery(src?: string) {
  return queryOptions({
    queryKey: ["html-preview-file", src],
    queryFn: src
      ? ({ client, signal }) => previewFile(src, client, signal)
      : skipToken,
    retry: false,
  });
}

export async function openOriginalHtml(
  src: string,
  client: QueryClient = localQueryClient,
) {
  const { path } = await previewFile(src, client);
  await Dialogs.openPreviewInBrowser(path, new URL(src, location.origin).hash);
}

function downloadOriginalHtml(src: string, fallbackName = "preview.html") {
  const url = new URL(src, location.origin);
  url.hash = "";
  url.searchParams.set("download", "true");
  const apiPath = `${url.pathname}${url.search}`;
  if (hasNodeBlobFetcher() && apiPath.startsWith("/api/nodes/")) {
    const rawPath = url.searchParams.get("path") ?? "";
    const fileName = rawPath.split(/[\\/]/).filter(Boolean).at(-1) || fallbackName;
    void downloadApiFile(apiPath, fileName);
    return;
  }
  const link = document.createElement("a");
  link.href = url.href;
  link.download = "";
  link.click();
}

function AttachmentImagesNotice({ src }: { src: string }) {
  const { t } = useTranslation();
  const { data } = useQuery(previewFileQuery(src));
  return data?.needsImages ? (
    <p
      role="note"
      className="border-b bg-muted px-3 py-1.5 text-xs text-muted-foreground"
    >
      {t("chat.htmlPreviewMissingImages")}
    </p>
  ) : null;
}

function PreviewFrame({
  src,
  title,
  className,
  loading,
  onNavigate,
}: HtmlPreview & {
  className: string;
  loading?: "lazy";
  onNavigate?: (target: HtmlPreviewNavigation) => void;
}) {
  return (
    <>
      {src.includes("/attachments/") && (
        <AttachmentImagesNotice src={src} />
      )}
      <HtmlFrame
        src={src}
        title={title}
        className={className}
        loading={loading}
        onNavigate={onNavigate}
      />
    </>
  );
}

type PreviewMenu = {
  anchor: MenuAnchor;
  inline?: () => void;
};
type PreviewAction = Omit<MenuAction, "icon" | "run"> & {
  icon: LucideIcon;
  run: (trigger: HTMLElement) => void | Promise<unknown>;
};
function collectSiblingHtmlPreviews(
  trigger: HTMLElement,
  fallback: HtmlPreview,
): HtmlPreview[] {
  if (!trigger.hasAttribute("data-html-preview-src")) return [fallback];
  const scope = trigger.closest(
    ".chat-response, .user-message-text, .attachment-strip",
  );
  if (!scope) return [fallback];
  const items: HtmlPreview[] = [];
  for (const node of scope.querySelectorAll<HTMLElement>(
    "[data-html-preview-src]",
  )) {
    const src = node.dataset.htmlPreviewSrc;
    const title = node.dataset.htmlPreviewTitle;
    if (src && title) items.push({ src, title });
  }
  if (!items.some((item) => item.src === fallback.src)) items.unshift(fallback);
  return items;
}

export const ChatPreviewEndpoint = createContext<string | undefined>(undefined);
export const HtmlPreviewContext = createContext<{
  menu: (preview: HtmlPreview, anchor: MenuAnchor, inline?: () => void) => void;
  quick: (
    preview: HtmlPreview,
    trigger: HTMLElement,
    group?: readonly HtmlPreview[],
  ) => void;
  openTab?: (preview: HtmlPreview) => void;
} | null>(null);

export function HtmlPreviewHeader({
  children,
  className,
}: {
  children: ReactNode;
  className: string;
}) {
  return (
    <TooltipProvider delayDuration={350}>
      <header
        className={cn("flex min-w-0 flex-wrap items-center gap-1", className)}
      >
        {children}
      </header>
    </TooltipProvider>
  );
}

export function HtmlPreviewActions({
  preview,
  expanded = false,
  group,
  onPopOutComplete,
  menu,
}: {
  preview: HtmlPreview;
  expanded?: boolean;
  group?: readonly HtmlPreview[];
  onPopOutComplete?: () => void;
  menu?: PreviewMenu & { close: (restoreFocus: boolean) => void };
}) {
  const host = useContext(HtmlPreviewContext);
  const hostRuntime = useHost();
  const { t } = useTranslation();
  const desktop = isDesktopApp() && !hostRuntime.isRemote;
  const { src } = preview;
  const file = useQuery(previewFileQuery(host ? src : undefined));
  if (!host || (menu && desktop && file.isLoading)) return null;
  const items: PreviewAction[] = [];
  if (menu?.inline)
    items.push({
      id: "inline",
      label: t("chat.htmlPreviewInline"),
      icon: Eye,
      run: menu.inline,
    });
  if (!expanded)
    items.push({
      id: "quick",
      label: t("chat.htmlPreviewQuick"),
      icon: Maximize2,
      restoreFocus: false,
      run: (trigger) => host.quick(preview, trigger),
    });
  if (canOpenPopoutForSrc(src))
    items.push({
      id: "popout",
      label: t("popout.openInNewWindow"),
      icon: AppWindow,
      restoreFocus: false,
      run: async (trigger) => {
        const list = group?.length
          ? group
          : disambiguateHtmlPreviews(collectSiblingHtmlPreviews(trigger, preview));
        const activeIndex = Math.max(
          0,
          list.findIndex((item) => item.src === preview.src),
        );
        const opened = await openHtmlPopout({
          items: list.map((item) => ({
            src: item.src,
            title: item.title,
            ...(item.src === preview.src && file.data?.path
              ? { filePath: file.data.path }
              : {}),
          })),
          index: activeIndex,
        });
        if (opened) onPopOutComplete?.();
      },
    });
  if (host.openTab)
    items.push({
      id: "tab",
      label: t("chat.htmlPreviewTab"),
      icon: Globe,
      restoreFocus: false,
      run: () => host.openTab?.(preview),
    });
  if (desktop) {
    items.push({
      id: "external",
      label: t("browser.external"),
      icon: ExternalLink,
      disabled: !file.isSuccess,
      run: () => openOriginalHtml(src, hostRuntime.client),
    });
  } else {
    if (!hasNodeBlobFetcher()) {
      items.push({
        id: "open-browser-tab",
        label: t("chat.htmlPreviewOpenTab"),
        icon: ExternalLink,
        disabled: !file.isSuccess,
        run: () => {
          window.open(htmlViewerURL(src), "_blank", "noopener,noreferrer");
        },
      });
    }
    items.push({
      id: "download",
      label: t("chat.htmlPreviewDownload"),
      icon: Download,
      disabled: !file.isSuccess,
      run: () => downloadOriginalHtml(src, preview.title || "preview.html"),
    });
  }
  items.push({
    id: "copy-path",
    label: t("files.copyPath"),
    icon: Copy,
    disabled: !file.isSuccess,
    run: async () => {
      if (!file.data) return;
      await copyTextToClipboard(file.data.path);
      toast.success(t("chat.copied"));
    },
  });
  if (desktop)
    items.push({
      id: "reveal",
      label: t(
        desktopRuntime().platform === "darwin"
          ? "files.revealInFinder"
          : "files.revealInFileManager",
      ),
      icon: FolderOpen,
      disabled: !file.isSuccess,
      run: async () =>
        Dialogs.showItemInFolder(
          (await previewFile(src, hostRuntime.client)).path,
        ),
    });
  if (menu)
    return (
      <ActionContextMenu
        point={menu.anchor}
        label={t("chat.htmlPreviewMenu")}
        actions={items.map((item) => ({
          ...item,
          run: () => item.run(menu.anchor.trigger),
        }))}
        onClose={menu.close}
      />
    );
  return items.map(({ id, label, icon: Icon, disabled, run }) => (
    <ToolbarButton
      key={id}
      type="button"
      label={label}
      disabled={disabled}
      onClick={async ({ currentTarget }) => {
        try {
          await run(currentTarget);
        } catch (error) {
          toast.error(error instanceof Error ? error.message : String(error));
        }
      }}
    >
      <Icon />
    </ToolbarButton>
  ));
}

export function HtmlPreviewHost({
  children,
  onOpenTab,
}: {
  children: ReactNode;
  onOpenTab?: (preview: HtmlPreview, file: string) => void;
}) {
  const { t } = useTranslation();
  const hostRuntime = useHost();
  const [menu, setMenu] = useState<PreviewMenu & { preview: HtmlPreview }>();
  const [quick, setQuick] = useState<{
    preview: HtmlPreview;
    items: HtmlPreview[];
  }>();
  const [quickRevision, setQuickRevision] = useState(0);
  const quickTitle = useRef<HTMLHeadingElement>(null);
  const returnFocus = useRef<HTMLElement | null>(null);
  const open = useEventCallback(async (preview: HtmlPreview) => {
    try {
      const { path } = await previewFile(preview.src, hostRuntime.client);
      returnFocus.current = null;
      setQuick(undefined);
      onOpenTab?.(preview, path);
    } catch (error) {
      toast.error(
        error instanceof APIError && error.status === 404
          ? t("chat.htmlPreviewUnavailable")
          : String(error),
      );
    }
  });
  const openTab = onOpenTab ? open : undefined;
  const actions = useMemo(
    () => ({
      menu: (preview: HtmlPreview, anchor: MenuAnchor, inline?: () => void) =>
        setMenu({ preview, anchor, inline }),
      quick: (
        preview: HtmlPreview,
        trigger: HTMLElement,
        group?: readonly HtmlPreview[],
      ) => {
        returnFocus.current = trigger;
        const items = disambiguateHtmlPreviews(
          group?.length ? group : collectSiblingHtmlPreviews(trigger, preview),
        );
        const active =
          items.find((item) => item.src === preview.src) ?? preview;
        setQuickRevision(0);
        setQuick({ preview: active, items });
      },
      openTab,
    }),
    [openTab],
  );
  const quickIndex = quick
    ? quick.items.findIndex((item) => item.src === quick.preview.src)
    : -1;
  const stepQuick = (delta: -1 | 1) => {
    if (!quick || quickIndex < 0) return;
    const nextIndex = Math.max(
      0,
      Math.min(quick.items.length - 1, quickIndex + delta),
    );
    if (nextIndex === quickIndex) return;
    setQuickRevision(0);
    setQuick({ ...quick, preview: quick.items[nextIndex] });
  };
  const popup = menu && (
    <HtmlPreviewActions
      preview={menu.preview}
      expanded={!!quick}
      group={quick?.items}
      onPopOutComplete={
        quick
          ? () => {
              returnFocus.current = null;
              setQuick(undefined);
            }
          : undefined
      }
      menu={{
        ...menu,
        close: (restore) => {
          setMenu(undefined);
          if (restore) menu.anchor.trigger.focus({ preventScroll: true });
        },
      }}
    />
  );
  return (
    <HtmlPreviewContext.Provider value={actions}>
      {children}
      {quick ? (
        <Dialog
          open
          onOpenChange={(value) => {
            if (!value) setQuick(undefined);
          }}
        >
          <DialogContent
            className="flex h-[calc(100dvh-2rem)] flex-col gap-2 pt-3 sm:max-w-[calc(100%-2rem)]"
            aria-describedby={undefined}
            onOpenAutoFocus={(event) => {
              event.preventDefault();
              quickTitle.current?.focus();
            }}
            onCloseAutoFocus={(event) => {
              event.preventDefault();
              returnFocus.current?.focus({ preventScroll: true });
            }}
            onKeyDown={(event) => {
              if (
                quick.items.length <= 1 ||
                quickIndex < 0 ||
                event.defaultPrevented ||
                event.nativeEvent.isComposing ||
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
                stepQuick(-1);
              } else if (event.key === "ArrowRight") {
                event.preventDefault();
                stepQuick(1);
              }
            }}
          >
            <HtmlPreviewHeader className="pr-8">
              <DialogTitle
                ref={quickTitle}
                tabIndex={-1}
                title={quick.preview.title}
                className="min-w-0 flex-[1_1_6ch] truncate outline-none"
              >
                {quick.preview.title}
              </DialogTitle>
              {quick.items.length > 1 && quickIndex >= 0 && (
                <div className="flex shrink-0 items-center gap-0.5">
                  <ToolbarButton
                    type="button"
                    label={t("chat.htmlPreviewPrev")}
                    disabled={quickIndex === 0}
                    onClick={() => stepQuick(-1)}
                  >
                    <ChevronLeft />
                  </ToolbarButton>
                  <span className="px-1 text-xs text-muted-foreground tabular-nums">
                    {quickIndex + 1} / {quick.items.length}
                  </span>
                  <ToolbarButton
                    type="button"
                    label={t("chat.htmlPreviewNext")}
                    disabled={quickIndex === quick.items.length - 1}
                    onClick={() => stepQuick(1)}
                  >
                    <ChevronRight />
                  </ToolbarButton>
                </div>
              )}
              <ToolbarButton
                type="button"
                label={t("browser.reload")}
                onClick={() => setQuickRevision((value) => value + 1)}
              >
                <RotateCw />
              </ToolbarButton>
              <HtmlPreviewActions
                preview={quick.preview}
                expanded
                group={quick.items}
                onPopOutComplete={() => {
                  returnFocus.current = null;
                  setQuick(undefined);
                }}
              />
            </HtmlPreviewHeader>
            <PreviewFrame
              key={quickRevision}
              className="chat-visualization-frame min-h-0 w-full flex-1 rounded-md border"
              {...quick.preview}
              onNavigate={(next) => {
                if (next.newTab && openTab) {
                  void openTab({ src: next.src, title: next.title });
                  return;
                }
                if (next.src === quick.preview.src) {
                  setQuickRevision((value) => value + 1);
                  return;
                }
                const matched = quick.items.find(
                  (item) => item.src === next.src,
                );
                setQuick({
                  items: quick.items,
                  preview: matched ?? { src: next.src, title: next.title },
                });
              }}
            />
            {popup}
          </DialogContent>
        </Dialog>
      ) : (
        popup
      )}
    </HtmlPreviewContext.Provider>
  );
}

export function HtmlPreviewPanel({
  preview,
  onCollapse,
  onNavigate,
}: {
  preview: HtmlPreview;
  onCollapse?: () => void;
  onNavigate?: (preview: HtmlPreview) => void;
}) {
  const host = useContext(HtmlPreviewContext);
  const { t } = useTranslation();
  const [revision, setRevision] = useState(0);
  const [navigated, setNavigated] = useState<{
    base: string;
    preview: HtmlPreview;
  }>();
  const active = navigated?.base === preview.src ? navigated.preview : preview;
  return (
    <section
      className="flex h-full min-h-0 flex-col"
      aria-label={active.title}
    >
      <HtmlPreviewHeader className="border-b py-1 pr-2 pl-3">
        <span
          className="min-w-0 flex-[1_1_6ch] truncate text-sm"
          title={active.title}
        >
          {active.title}
        </span>
        <ToolbarButton
          type="button"
          label={t("browser.reload")}
          onClick={() => setRevision((value) => value + 1)}
        >
          <RotateCw />
        </ToolbarButton>
        <HtmlPreviewActions preview={active} />
        {onCollapse && (
          <ToolbarButton
            type="button"
            label={t("chat.htmlPreviewCollapse")}
            onClick={onCollapse}
          >
            <ChevronUp />
          </ToolbarButton>
        )}
      </HtmlPreviewHeader>
      <PreviewFrame
        key={revision}
        loading={onCollapse ? "lazy" : undefined}
        className="chat-visualization-frame min-h-0 w-full flex-1 border-0"
        {...active}
        onNavigate={(next) => {
          if (next.newTab && host?.openTab) {
            host.openTab({ src: next.src, title: next.title });
            return;
          }
          if (next.src === active.src) {
            setRevision((value) => value + 1);
            return;
          }
          const updated = { src: next.src, title: next.title };
          setNavigated({ base: preview.src, preview: updated });
          onNavigate?.(updated);
        }}
      />
    </section>
  );
}

export function StandaloneHtmlPreview() {
  const { t } = useTranslation();
  const [href, setHref] = useState(() => location.href);
  const [revision, setRevision] = useState(0);
  useEffect(() => {
    const onPopState = () => setHref(location.href);
    window.addEventListener("popstate", onPopState);
    return () => window.removeEventListener("popstate", onPopState);
  }, []);
  const preview = useMemo(
    () => parseHtmlPreviewURL(href, location.origin),
    [href],
  );
  const title = preview?.title;
  useEffect(() => {
    if (title) document.title = title;
  }, [title]);
  const file = useQuery(previewFileQuery(preview?.src));
  if (!preview || file.isError)
    return (
      <main className="p-6">
        <ErrorNotice
          error={
            !preview ||
            (file.error instanceof APIError && file.error.status === 404)
              ? t("chat.htmlPreviewUnavailable")
              : file.error instanceof APIError && file.error.status === 401
                ? t("chat.htmlPreviewPairHint")
                : file.error
          }
          retry={preview ? () => void file.refetch() : undefined}
        />
      </main>
    );
  if (!file.isSuccess) return <Loading />;
  return (
    <main className="flex h-dvh flex-col">
      <PreviewFrame
        key={revision}
        className="chat-visualization-frame min-h-0 w-full flex-1 border-0"
        {...preview}
        onNavigate={(next) => {
          const viewer = htmlViewerURL(next.src);
          if (
            next.newTab &&
            window.open(viewer, "_blank", "noopener,noreferrer")
          ) {
            return;
          }
          if (next.src === preview.src) {
            setRevision((value) => value + 1);
            return;
          }
          history.pushState(null, "", viewer);
          setHref(new URL(viewer, location.origin).href);
        }}
      />
    </main>
  );
}
