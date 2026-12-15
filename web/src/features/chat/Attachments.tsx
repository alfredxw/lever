import { Download, FileText, Film, Play, RotateCw, X } from "lucide-react";
import { useContext, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { hasNodeBlobFetcher } from "@/api/client";
import { useHost } from "@/api/hostContext";
import {
  downloadApiFile,
  resolveApiBlobUrl,
  useResolvedApiUrl,
} from "@/api/mediaUrl";
import type { Attachment as FileAttachment } from "@/api/types.gen";
import {
  Attachment,
  AttachmentAction,
  AttachmentActions,
  AttachmentContent,
  AttachmentDescription,
  AttachmentGroup,
  AttachmentMedia,
  AttachmentTitle,
  AttachmentTrigger,
} from "@/components/ui/attachment";
import { useImagePreview, type PreviewImage } from "./ImagePreview";
import { HtmlPreviewContext, HtmlPreviewHost } from "./HtmlPreview";
import { InlineHtmlPreview, useInlineHtmlPreview } from "./InlineHtmlPreview";
import { rowMenuHandlers } from "@/components/ui/action-context-menu";
import { chatPreviewURL, type HtmlPreview } from "./chatFileLinks";
import { fileKind } from "@/features/files/preview/fileKind";
import {
  formatAttachmentBytes,
  isInlineVideoAttachment,
  isVideoAttachment,
  prepareVideoFirstFrame,
} from "./videoAttachment";

export interface PendingAttachmentUpload {
  id: string;
  name: string;
  size: number;
  isImage: boolean;
  isVideo: boolean;
  previewUrl?: string;
  loaded: number;
  total: number;
  status: "queued" | "uploading" | "error";
  error?: string;
}

const imageTypes = new Set([
  "image/png",
  "image/jpeg",
  "image/webp",
  "image/gif",
]);

function VideoAttachment({
  file,
  src,
  downloadUrl,
  title,
  onRemove,
}: {
  file: FileAttachment;
  src: string;
  downloadUrl: string;
  title?: string;
  onRemove?: (file: FileAttachment) => void;
}) {
  const { t } = useTranslation();
  const preview = useImagePreview();
  const resolvedSrc = useResolvedApiUrl(src);
  const isUnresolvedE2EE =
    hasNodeBlobFetcher() && src.startsWith("/api/nodes/") && !resolvedSrc;
  const [thumbFailed, setThumbFailed] = useState(
    () => !isInlineVideoAttachment(file),
  );
  const sizeLabel = formatAttachmentBytes(file.size);
  const tooltip = title ? `${file.name} (${sizeLabel})\n${title}` : `${file.name} (${sizeLabel})`;
  return (
    <Attachment
      size="sm"
      className="attachment-chip attachment-image attachment-video max-w-64"
    >
      <AttachmentMedia variant="image" className="attachment-video-media">
        {thumbFailed || !resolvedSrc ? (
          <Film className="size-6 text-muted-foreground" aria-hidden="true" />
        ) : (
          <video
            src={resolvedSrc}
            muted
            playsInline
            preload="metadata"
            aria-hidden="true"
            onLoadedMetadata={(event) =>
              prepareVideoFirstFrame(event.currentTarget)
            }
            onError={() => setThumbFailed(true)}
            className="pointer-events-none size-full object-cover"
          />
        )}
        <span className="attachment-video-badge" aria-hidden="true">
          <Play className="size-3.5 fill-current translate-x-[0.5px]" />
        </span>
        <span className="attachment-video-size tabular-nums" aria-hidden="true">
          {sizeLabel}
        </span>
      </AttachmentMedia>
      <AttachmentTrigger
        className="attachment-open"
        aria-label={t("attachments.previewVideo", {
          name: file.name,
          size: sizeLabel,
        })}
        title={tooltip}
        aria-expanded={preview.file?.id === file.id}
        onClick={() => {
          if (isUnresolvedE2EE) {
            void resolveApiBlobUrl(src)
              .then((blobUrl) =>
                preview.open({
                  id: file.id,
                  name: file.name,
                  src: blobUrl,
                  kind: "video",
                  downloadUrl,
                }),
              )
              .catch(() => {});
            return;
          }
          preview.open({
            id: file.id,
            name: file.name,
            src: resolvedSrc ?? src,
            kind: "video",
            downloadUrl,
          });
        }}
      />
      <AttachmentActions>
        {!onRemove && (
          <AttachmentAction asChild>
            <a
              href={downloadUrl}
              download={file.name}
              aria-label={t("files.download")}
              title={t("files.download")}
              onClick={(event) => {
                if (!hasNodeBlobFetcher()) return;
                event.preventDefault();
                void downloadApiFile(downloadUrl, file.name);
              }}
            >
              <Download />
            </a>
          </AttachmentAction>
        )}
        {onRemove && (
          <AttachmentAction
            aria-label={t("attachments.remove", { name: file.name })}
            onClick={() => onRemove(file)}
          >
            <X />
          </AttachmentAction>
        )}
      </AttachmentActions>
    </Attachment>
  );
}

function PendingAttachmentTile({
  item,
  onCancel,
  onRetry,
}: {
  item: PendingAttachmentUpload;
  onCancel?: (id: string) => void;
  onRetry?: (id: string) => void;
}) {
  const { t } = useTranslation();
  const ratio =
    item.total > 0 ? Math.min(1, Math.max(0, item.loaded / item.total)) : 0;
  const percent = Math.round(ratio * 100);
  const state = item.status === "error" ? "error" : "uploading";
  const statusText =
    item.status === "error"
      ? item.error || t("attachments.uploadFailed")
      : item.status === "queued"
        ? t("attachments.uploadQueued")
        : `${percent}% · ${formatAttachmentBytes(item.size)}`;
  return (
    <Attachment
      size="sm"
      state={state}
      className="attachment-chip attachment-pending max-w-64"
      title={item.status === "error" ? `${item.name}: ${statusText}` : item.name}
    >
      <AttachmentMedia variant={item.previewUrl ? "image" : "icon"}>
        {item.previewUrl && item.isImage ? (
          <img src={item.previewUrl} alt="" />
        ) : item.previewUrl && item.isVideo ? (
          <video
            src={item.previewUrl}
            muted
            playsInline
            preload="metadata"
            aria-hidden="true"
            onLoadedMetadata={(event) =>
              prepareVideoFirstFrame(event.currentTarget)
            }
            className="pointer-events-none size-full object-cover"
          />
        ) : item.isVideo ? (
          <Film />
        ) : (
          <FileText />
        )}
      </AttachmentMedia>
      <AttachmentContent>
        <AttachmentTitle title={item.name}>{item.name}</AttachmentTitle>
        <AttachmentDescription className="tabular-nums">
          {statusText}
        </AttachmentDescription>
        {item.status !== "error" && (
          <span className="attachment-progress" aria-hidden="true">
            <span
              className="attachment-progress-bar"
              style={{ width: `${item.status === "queued" ? 8 : Math.max(4, percent)}%` }}
            />
          </span>
        )}
      </AttachmentContent>
      <AttachmentActions>
        {item.status === "error" && onRetry && (
          <AttachmentAction
            aria-label={t("attachments.retryUpload", { name: item.name })}
            title={t("attachments.retryUpload", { name: item.name })}
            onClick={() => onRetry(item.id)}
          >
            <RotateCw />
          </AttachmentAction>
        )}
        {onCancel && (
          <AttachmentAction
            aria-label={
              item.status === "error"
                ? t("attachments.remove", { name: item.name })
                : t("attachments.cancelUpload", { name: item.name })
            }
            title={
              item.status === "error"
                ? t("attachments.remove", { name: item.name })
                : t("attachments.cancelUpload", { name: item.name })
            }
            onClick={() => onCancel(item.id)}
          >
            <X />
          </AttachmentAction>
        )}
      </AttachmentActions>
    </Attachment>
  );
}

export function ImageAttachment({
  image,
  children,
}: {
  image: PreviewImage;
  children?: ReactNode;
}) {
  const preview = useImagePreview();
  const resolvedSrc = useResolvedApiUrl(image.src);
  const isUnresolvedE2EE =
    hasNodeBlobFetcher() &&
    image.src.startsWith("/api/nodes/") &&
    !resolvedSrc;
  return (
    <Attachment size="sm" className="attachment-chip attachment-image max-w-64">
      <AttachmentMedia variant="image">
        {resolvedSrc ? (
          <img src={resolvedSrc} alt="" loading="lazy" decoding="async" />
        ) : null}
      </AttachmentMedia>
      <AttachmentTrigger
        className="attachment-open"
        aria-label={image.name}
        aria-expanded={preview.file?.id === image.id}
        onClick={() => {
          if (isUnresolvedE2EE) {
            void resolveApiBlobUrl(image.src)
              .then((blobUrl) => preview.open({ ...image, src: blobUrl }))
              .catch(() => {});
            return;
          }
          preview.open({ ...image, src: resolvedSrc ?? image.src });
        }}
      />
      {children}
    </Attachment>
  );
}

export function Attachments({
  files,
  pending,
  apiBase,
  previewHTML = true,
  onRemove,
  onCancelPending,
  onRetryPending,
  fileLinksOnly,
  videoHint,
}: {
  files: FileAttachment[];
  pending?: PendingAttachmentUpload[];
  apiBase?: string;
  previewHTML?: boolean;
  onRemove?: (file: FileAttachment) => void;
  onCancelPending?: (id: string) => void;
  onRetryPending?: (id: string) => void;
  fileLinksOnly?: boolean;
  videoHint?: string;
}) {
  const { t } = useTranslation();
  const hostRuntime = useHost();
  const resolvedApiBase = apiBase ?? hostRuntime.apiBaseUrl();
  const host = useContext(HtmlPreviewContext);
  if (!files.length && !pending?.length) return null;
  const group = (
    <AttachmentGroup className="attachment-strip max-w-full items-center">
      {files.map((file) => {
        const url = `${resolvedApiBase}/attachments/${encodeURIComponent(file.id)}`;
        const remove = onRemove && (
          <AttachmentActions>
            <AttachmentAction
              aria-label={t("attachments.remove", { name: file.name })}
              onClick={() => onRemove(file)}
            >
              <X />
            </AttachmentAction>
          </AttachmentActions>
        );
        if (imageTypes.has(file.mediaType)) {
          return (
            <ImageAttachment
              key={file.id}
              image={{ id: file.id, name: file.name, src: url }}
            >
              {remove}
            </ImageAttachment>
          );
        }
        if (isVideoAttachment(file)) {
          return (
            <VideoAttachment
              key={file.id}
              file={file}
              src={url}
              downloadUrl={`${url}?download=true`}
              title={videoHint}
              onRemove={onRemove}
            />
          );
        }
        return (
          <Attachment
            key={file.id}
            size="sm"
            className="attachment-chip max-w-64"
          >
            <AttachmentMedia variant="icon">
              <FileText />
            </AttachmentMedia>
            <AttachmentContent>
              <AttachmentTitle title={file.name}>{file.name}</AttachmentTitle>
              <AttachmentDescription>
                {formatAttachmentBytes(file.size)}
              </AttachmentDescription>
            </AttachmentContent>
            {previewHTML && fileKind(file.name) === "html" ? (
              <>
                <HtmlAttachmentTrigger
                  preview={attachmentPreview(file, resolvedApiBase)}
                  title={
                    fileLinksOnly
                      ? t("composer.fileLinkOnly", { name: file.name })
                      : t("chat.htmlPreviewQuick")
                  }
                />
                <AttachmentActions>
                  <AttachmentAction asChild>
                    <a
                      href={url}
                      download={file.name}
                      aria-label={t("files.download")}
                      title={t("files.download")}
                      onClick={(event) => {
                        if (!hasNodeBlobFetcher()) return;
                        event.preventDefault();
                        void downloadApiFile(url, file.name);
                      }}
                    >
                      <Download />
                    </a>
                  </AttachmentAction>
                </AttachmentActions>
              </>
            ) : (
              <AttachmentTrigger asChild>
                <a
                  className="attachment-open"
                  href={url}
                  download={file.name}
                  aria-label={file.name}
                  title={
                    fileLinksOnly
                      ? t("composer.fileLinkOnly", { name: file.name })
                      : file.name
                  }
                  onClick={(event) => {
                    if (!hasNodeBlobFetcher()) return;
                    event.preventDefault();
                    void downloadApiFile(url, file.name);
                  }}
                />
              </AttachmentTrigger>
            )}
            {remove}
          </Attachment>
        );
      })}
      {pending?.map((item) => (
        <PendingAttachmentTile
          key={item.id}
          item={item}
          onCancel={onCancelPending}
          onRetry={onRetryPending}
        />
      ))}
    </AttachmentGroup>
  );
  if (!previewHTML || !files.some((file) => fileKind(file.name) === "html"))
    return group;
  const content = <InlineHtmlPreview>{group}</InlineHtmlPreview>;
  return host ? content : <HtmlPreviewHost>{content}</HtmlPreviewHost>;
}

function attachmentPreview(file: FileAttachment, apiBase: string): HtmlPreview {
  return {
    src: chatPreviewURL(
      `${apiBase}/attachments/${encodeURIComponent(file.id)}/preview`,
      "html",
      file.name,
    ),
    title: file.name,
  };
}

function HtmlAttachmentTrigger({
  preview,
  title,
}: {
  preview: HtmlPreview;
  title: string;
}) {
  const actions = useContext(HtmlPreviewContext);
  const inline = useInlineHtmlPreview();
  const expanded = inline?.src === preview.src;
  return (
    <AttachmentTrigger
      className="attachment-open"
      aria-label={preview.title}
      title={title}
      data-html-preview-src={preview.src}
      data-html-preview-title={preview.title}
      data-html-preview-trigger={inline?.id}
      aria-haspopup={actions ? "dialog" : undefined}
      aria-expanded={expanded}
      aria-controls={expanded ? inline?.id : undefined}
      onClick={({ currentTarget }) => {
        if (actions) actions.quick(preview, currentTarget);
        else inline?.toggle(preview, currentTarget);
      }}
      {...rowMenuHandlers((anchor) =>
        actions?.menu(
          preview,
          anchor,
          inline && !expanded
            ? () => inline.toggle(preview, anchor.trigger)
            : undefined,
        ),
      )}
    />
  );
}
