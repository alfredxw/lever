import { Node } from "@tiptap/core";
import type { QueryClient } from "@tanstack/react-query";
import { hasNodeBlobFetcher, localQueryClient } from "@/api/client";
import { releaseBlobUrl, resolveRetainedApiBlobUrl } from "@/api/mediaUrl";
import { markdownTitle, noteAssetURL } from "./noteAsset";

export const MarkdownImage = Node.create<{ client: QueryClient }>({
  name: "markdownImage",
  inline: true,
  group: "inline",
  atom: true,
  markdownTokenName: "image",
  addOptions: () => ({ client: localQueryClient }),
  addAttributes: () => ({
    src: { default: "" },
    alt: { default: "" },
    title: { default: null },
  }),
  parseMarkdown: (token) => ({
    type: "markdownImage",
    attrs: { src: token.href, alt: token.text, title: token.title },
  }),
  renderMarkdown: (node) =>
    `![${String(node.attrs?.alt || "").replace(/[\\[\]]/g, "\\$&")}](<${String(node.attrs?.src || "").replace(/>/g, "%3E")}>${markdownTitle(node.attrs?.title)})`,
  parseHTML: () => [
    {
      tag: "img[data-markdown-src]",
      getAttrs: (el) => ({
        src: el.dataset.markdownSrc,
        alt: el.getAttribute("alt"),
        title: el.getAttribute("title"),
      }),
    },
  ],
  renderHTML({ node }) {
    const { src, alt, title } = node.attrs;
    const url =
      noteAssetURL(src, alt, this.options.client) ??
      (/^https?:\/\//i.test(src) ? src : undefined);
    return [
      "img",
      {
        "data-markdown-src": src,
        src: url,
        alt: alt || src,
        title,
        loading: "lazy",
      },
    ];
  },
  addNodeView() {
    const client = this.options.client;
    return ({ node, view }) => {
      const img = view.dom.ownerDocument.createElement("img");
      img.loading = "lazy";
      let abort: AbortController | undefined;
      let retainedBlobUrl: string | undefined;

      const releaseCurrent = () => {
        abort?.abort();
        abort = undefined;
        if (retainedBlobUrl) {
          releaseBlobUrl(retainedBlobUrl);
          retainedBlobUrl = undefined;
        }
      };

      const syncAttrs = (attrs: Record<string, unknown>) => {
        const rawSrc = String(attrs.src ?? "");
        const alt = String(attrs.alt ?? "");
        const title = typeof attrs.title === "string" ? attrs.title : null;
        img.dataset.markdownSrc = rawSrc;
        img.alt = alt || rawSrc;
        if (title !== null) img.title = title;
        else img.removeAttribute("title");

        releaseCurrent();
        const url =
          noteAssetURL(rawSrc, alt, client) ??
          (/^https?:\/\//i.test(rawSrc) ? rawSrc : undefined);
        if (!url) {
          img.removeAttribute("src");
          return;
        }
        if (hasNodeBlobFetcher() && url.startsWith("/api/nodes/")) {
          img.removeAttribute("src");
          const controller = new AbortController();
          abort = controller;
          void resolveRetainedApiBlobUrl(url, controller.signal)
            .then((blobUrl) => {
              if (controller.signal.aborted) {
                releaseBlobUrl(blobUrl);
                return;
              }
              retainedBlobUrl = blobUrl;
              img.src = blobUrl;
            })
            .catch(() => {
              /* Ignore abort or offline host errors. */
            });
        } else {
          img.src = url;
        }
      };

      let currentSrc = String(node.attrs.src ?? "");
      let currentAlt = String(node.attrs.alt ?? "");
      let currentTitle = node.attrs.title ?? null;
      syncAttrs(node.attrs);

      return {
        dom: img,
        update(next) {
          if (next.type !== node.type) return false;
          const nextSrc = String(next.attrs.src ?? "");
          const nextAlt = String(next.attrs.alt ?? "");
          const nextTitle = next.attrs.title ?? null;
          if (
            nextSrc !== currentSrc ||
            nextAlt !== currentAlt ||
            nextTitle !== currentTitle
          ) {
            currentSrc = nextSrc;
            currentAlt = nextAlt;
            currentTitle = nextTitle;
            syncAttrs(next.attrs);
          }
          return true;
        },
        destroy() {
          releaseCurrent();
        },
      };
    };
  },
});

export const NoteLink = Node.create({
  name: "noteLink",
  group: "inline",
  inline: true,
  atom: true,
  addAttributes: () => ({
    id: { default: "", rendered: false },
    label: { default: "", rendered: false },
  }),
  parseHTML: () => [
    {
      tag: "button[data-note-link]",
      getAttrs: (el) => ({
        id: el.dataset.noteLink,
        label: el.textContent?.slice(1),
      }),
    },
  ],
  renderHTML: ({ node }) => [
    "button",
    {
      type: "button",
      "data-note-link": node.attrs.id,
      contenteditable: "false",
    },
    "@" + node.attrs.label,
  ],
  renderText: ({ node }) => "@" + node.attrs.label,
  renderMarkdown: (node) =>
    `[@${String(node.attrs?.label).replace(/[\\[\]]/g, "\\$&")}](lever-note:${node.attrs?.id})`,
});
