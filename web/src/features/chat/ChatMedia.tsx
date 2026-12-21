import {
  createContext,
  isValidElement,
  useContext,
  useState,
  type ComponentProps,
  type ComponentType,
  type MouseEvent,
  type ReactNode,
} from "react";
import { Globe, Maximize2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import { hasNodeBlobFetcher } from "@/api/client";
import { isDesktopApp } from "@/api/desktop";
import { resolveApiBlobUrl, useResolvedApiUrl } from "@/api/mediaUrl";
import { toast } from "sonner";
import {
  defaultComponents,
  type Components,
  type ExtraProps,
} from "streamdown";
import { ResponseTable } from "@/components/ai-elements/response-table";
import { rowMenuHandlers } from "@/components/ui/action-context-menu";
import {
  ChatPreviewEndpoint,
  HtmlPreviewContext,
  openOriginalHtml,
} from "./HtmlPreview";
import {
  findBlockHtmlPreview,
  findStandaloneHtmlPreview,
  htmlViewerURL,
  type HtmlPreview,
  type HtmlPreviewNode,
} from "./chatFileLinks";
import { useImagePreview } from "./ImagePreview";
import { InlineHtmlPreview, useInlineHtmlPreview } from "./InlineHtmlPreview";

// A linked thumbnail follows its authored link. Standalone images (including a
// whole <picture>) open the image actually selected by the browser.
export const InsideChatLink = createContext(false);
const StandaloneHtmlLink = createContext(false);

function followInChat(event: MouseEvent<HTMLAnchorElement>) {
  if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey)
    return false;
  event.preventDefault();
  return true;
}

export function ChatImageLink({
  src,
  name,
  children,
  displayedImage,
}: {
  src: string;
  name: string;
  children: ReactNode;
  displayedImage?: boolean;
}) {
  const preview = useImagePreview();
  const resolvedUrl = useResolvedApiUrl(src);
  const isUnresolvedE2EE =
    hasNodeBlobFetcher() && src.startsWith("/api/nodes/") && !resolvedUrl;
  const resolvedSrc = isUnresolvedE2EE ? undefined : (resolvedUrl ?? src);
  return (
    <a
      href={resolvedSrc}
      aria-label={displayedImage ? name : undefined}
      className={displayedImage ? "chat-image-link" : undefined}
      onClick={(event) => {
        if (isUnresolvedE2EE) {
          event.preventDefault();
          void resolveApiBlobUrl(src)
            .then((blobUrl) =>
              preview.open({ id: src, name, src: blobUrl, originSrc: src }),
            )
            .catch(() => {});
          return;
        }
        if (!followInChat(event)) return;
        const url =
          (displayedImage &&
            event.currentTarget.querySelector("img")?.currentSrc) ||
          resolvedSrc;
        if (!url) return;
        preview.open({ id: url, name, src: url, originSrc: src });
      }}
    >
      <InsideChatLink.Provider value>{children}</InsideChatLink.Provider>
    </a>
  );
}

function imagePreviewName(src: string, alt?: string, title?: string): string {
  const label = alt?.trim() || title?.trim();
  if (label) return label;
  try {
    const url = new URL(
      src,
      typeof location !== "undefined" ? location.origin : "http://localhost",
    );
    const path = url.searchParams.get("path") ?? url.pathname;
    const base = path.split(/[\\/]/).filter(Boolean).at(-1);
    if (base) return base;
  } catch {
    // Fall back to localized generic preview label.
  }
  return "";
}

export function ChatImage({
  src,
  alt,
  title,
  width,
  height,
}: ComponentProps<"img">) {
  const { t } = useTranslation();
  const linked = useContext(InsideChatLink);
  const resolvedSrc = useResolvedApiUrl(src);
  const [failed, setFailed] = useState<string>();
  if (!src || failed === src) {
    return (
      <span className="text-muted-foreground">
        {alt || t("chat.imageUnavailable")}
      </span>
    );
  }
  const name = imagePreviewName(src, alt, title) || t("attachments.preview");
  const image = resolvedSrc ? (
    <img
      src={resolvedSrc}
      alt={alt ?? ""}
      title={title}
      width={width}
      height={height}
      className="chat-inline-image"
      loading="lazy"
      decoding="async"
      referrerPolicy="no-referrer"
      onError={() => setFailed(src)}
    />
  ) : (
    <span className="inline-block h-24 w-32 animate-pulse rounded-md bg-muted/60" />
  );
  if (linked) return image;
  return (
    <ChatImageLink src={src} name={name} displayedImage>
      {image}
    </ChatImageLink>
  );
}

export function ChatPicture({
  src,
  name,
  children,
}: {
  src?: string;
  name?: string;
  children: ReactNode;
}) {
  const { t } = useTranslation();
  const linked = useContext(InsideChatLink);
  const picture = <picture>{children}</picture>;
  return src && !linked ? (
    <ChatImageLink
      src={src}
      name={name || t("attachments.preview")}
      displayedImage
    >
      {picture}
    </ChatImageLink>
  ) : (
    picture
  );
}

const listNestedBlocks = new Set([
  "ul",
  "ol",
  "p",
  "blockquote",
  "table",
  "pre",
  "hr",
  "h1",
  "h2",
  "h3",
  "h4",
  "h5",
  "h6",
]);

function childAstNode(child: ReactNode): HtmlPreviewNode | undefined {
  return isValidElement<{ node?: HtmlPreviewNode }>(child)
    ? child.props.node
    : undefined;
}

function childTagName(child: ReactNode): string | undefined {
  if (!isValidElement<{ node?: HtmlPreviewNode }>(child)) return undefined;
  return typeof child.type === "string"
    ? child.type
    : child.props.node?.tagName;
}

export function ChatHtmlParagraph({
  node,
  ...props
}: ComponentProps<"p"> & ExtraProps) {
  const endpoint = useContext(ChatPreviewEndpoint);
  const paragraph = <defaultComponents.p node={node} {...props} />;
  const preview = findBlockHtmlPreview(node, endpoint, location.origin);
  if (!preview) return paragraph;
  const standalone = Boolean(
    findStandaloneHtmlPreview(node, endpoint, location.origin),
  );
  return (
    <InlineHtmlPreview key={preview.src} replaceChildren={standalone}>
      <StandaloneHtmlLink.Provider value={standalone}>
        {paragraph}
      </StandaloneHtmlLink.Provider>
    </InlineHtmlPreview>
  );
}

function ChatHtmlListItem({
  node,
  children,
  ...props
}: ComponentProps<"li"> & ExtraProps) {
  const endpoint = useContext(ChatPreviewEndpoint);
  const preview = findBlockHtmlPreview(node, endpoint, location.origin);
  if (!preview) {
    return (
      <defaultComponents.li node={node} {...props}>
        {children}
      </defaultComponents.li>
    );
  }
  let before: ReactNode = children;
  let after: ReactNode;
  let beforeNodes = node?.children;
  if (Array.isArray(children)) {
    const splitAt = children.findIndex((child) => {
      const tag = childTagName(child);
      return tag !== undefined && listNestedBlocks.has(tag);
    });
    if (splitAt > 0) {
      const tail = children.slice(splitAt);
      const tailNodes = tail
        .map(childAstNode)
        .filter((item): item is HtmlPreviewNode => item !== undefined);
      if (
        !findBlockHtmlPreview({ children: tailNodes }, endpoint, location.origin)
      ) {
        before = children.slice(0, splitAt);
        after = tail;
        const astSplitAt = node?.children.findIndex(
          (child) =>
            child.type === "element" &&
            child.tagName !== undefined &&
            listNestedBlocks.has(child.tagName),
        );
        if (astSplitAt !== undefined && astSplitAt > 0) {
          beforeNodes = node?.children.slice(0, astSplitAt);
        }
      }
    }
  }
  const standalone = Boolean(
    findStandaloneHtmlPreview(
      { children: beforeNodes },
      endpoint,
      location.origin,
    ),
  );
  return (
    <defaultComponents.li node={node} {...props}>
      <InlineHtmlPreview
        key={preview.src}
        replaceChildren={standalone}
        after={after}
      >
        {before}
      </InlineHtmlPreview>
    </defaultComponents.li>
  );
}

function createChatHtmlBlock<P extends ExtraProps>(
  Component: ComponentType<P>,
) {
  return function ChatHtmlBlock(props: P) {
    const endpoint = useContext(ChatPreviewEndpoint);
    const element = <Component {...props} />;
    const preview = findBlockHtmlPreview(props.node, endpoint, location.origin);
    if (!preview) return element;
    return <InlineHtmlPreview key={preview.src}>{element}</InlineHtmlPreview>;
  };
}

export const chatHtmlBlockComponents: Components = {
  p: ChatHtmlParagraph,
  li: ChatHtmlListItem,
  h1: createChatHtmlBlock(defaultComponents.h1),
  h2: createChatHtmlBlock(defaultComponents.h2),
  h3: createChatHtmlBlock(defaultComponents.h3),
  h4: createChatHtmlBlock(defaultComponents.h4),
  h5: createChatHtmlBlock(defaultComponents.h5),
  h6: createChatHtmlBlock(defaultComponents.h6),
  blockquote: createChatHtmlBlock(defaultComponents.blockquote),
  table: createChatHtmlBlock(ResponseTable),
};

export function ChatHtmlLink({
  preview,
  children,
}: {
  preview: HtmlPreview;
  children: ReactNode;
}) {
  const actions = useContext(HtmlPreviewContext);
  const inline = useInlineHtmlPreview();
  const standalone = useContext(StandaloneHtmlLink);
  const expanded = inline?.src === preview.src;
  const e2eeOnly =
    hasNodeBlobFetcher() && preview.src.startsWith("/api/nodes/");
  const openFile = (event: MouseEvent<HTMLAnchorElement>) => {
    if (e2eeOnly) {
      event.preventDefault();
      if (actions) actions.quick(preview, event.currentTarget);
      else inline?.toggle(preview, event.currentTarget);
      return;
    }
    if (!isDesktopApp()) return;
    event.preventDefault();
    void openOriginalHtml(preview.src).catch((error) =>
      toast.error(String(error)),
    );
  };
  return (
    <a
      href={e2eeOnly ? undefined : htmlViewerURL(preview.src)}
      target={e2eeOnly ? undefined : "_blank"}
      rel={e2eeOnly ? undefined : "noopener noreferrer"}
      role={e2eeOnly ? "button" : undefined}
      tabIndex={e2eeOnly ? 0 : undefined}
      title={preview.title}
      className={standalone ? "chat-html-card group/html-card" : undefined}
      data-html-preview-src={preview.src}
      data-html-preview-title={preview.title}
      data-html-preview-trigger={inline?.id}
      aria-haspopup={actions ? "dialog" : undefined}
      aria-expanded={inline ? expanded : undefined}
      aria-controls={expanded ? inline?.id : undefined}
      {...(actions &&
        rowMenuHandlers((anchor) =>
          actions.menu(
            preview,
            anchor,
            inline && !expanded
              ? () => inline.toggle(preview, anchor.trigger)
              : undefined,
          ),
        ))}
      onKeyDown={
        e2eeOnly
          ? (event) => {
              if (event.key !== "Enter" && event.key !== " ") return;
              event.preventDefault();
              if (actions) actions.quick(preview, event.currentTarget);
              else inline?.toggle(preview, event.currentTarget);
            }
          : undefined
      }
      onClick={(event) => {
        if ((actions || inline) && followInChat(event)) {
          if (actions) actions.quick(preview, event.currentTarget);
          else inline?.toggle(preview, event.currentTarget);
        } else {
          openFile(event);
        }
      }}
      onAuxClick={(event) => {
        if (event.button === 1) openFile(event);
      }}
    >
      <InsideChatLink.Provider value>
        {standalone ? (
          <>
            <Globe
              className="size-3.5 shrink-0 text-muted-foreground"
              aria-hidden="true"
            />
            <span className="min-w-0 truncate">{children}</span>
            <Maximize2
              className="ml-0.5 size-3 shrink-0 text-muted-foreground/70 transition-colors group-hover/html-card:text-foreground"
              aria-hidden="true"
            />
          </>
        ) : (
          children
        )}
      </InsideChatLink.Provider>
    </a>
  );
}
