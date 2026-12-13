import type { QueryClient } from "@tanstack/react-query";
import { APIError, clientApi, localQueryClient } from "../../api/client.ts";
import type { Attachment, AttachmentUploadSession } from "../../api/types.gen.ts";
import {
  ATTACHMENT_UPLOAD_CHUNK_BYTES,
  MAX_SINGLE_SHOT_ATTACHMENT_BYTES,
} from "./composerTextPaste.ts";

export interface UploadAttachmentOptions {
  file: File;
  /** Single-shot multipart endpoint, e.g. `/chats/{id}/attachments`. */
  singleShotPath: string;
  /** Chunked session endpoint, e.g. `/chats/{id}/attachment-uploads`. */
  chunkedPath: string;
  signal?: AbortSignal;
  onProgress?: (loaded: number, total: number) => void;
  client?: QueryClient;
}

const CHUNK_RETRY_DELAYS_MS = [300, 900];

function sleepAbortable(ms: number, signal?: AbortSignal): Promise<void> {
  return new Promise((resolve, reject) => {
    if (signal?.aborted) {
      reject(signal.reason ?? new DOMException("Aborted", "AbortError"));
      return;
    }
    const timer = globalThis.setTimeout(() => {
      signal?.removeEventListener("abort", onAbort);
      resolve();
    }, ms);
    const onAbort = () => {
      globalThis.clearTimeout(timer);
      reject(signal?.reason ?? new DOMException("Aborted", "AbortError"));
    };
    signal?.addEventListener("abort", onAbort, { once: true });
  });
}

export function isAbortError(error: unknown): boolean {
  return (
    (error instanceof DOMException && error.name === "AbortError") ||
    (error instanceof Error && error.name === "AbortError")
  );
}

async function uploadSingleShot(
  client: QueryClient,
  file: File,
  path: string,
  signal?: AbortSignal,
  onProgress?: (loaded: number, total: number) => void,
): Promise<Attachment> {
  onProgress?.(0, file.size);
  const body = new FormData();
  body.append("file", file);
  const saved = await clientApi<Attachment>(client, path, body, "POST", signal);
  onProgress?.(file.size, file.size);
  return saved;
}

async function putChunkWithRetry(
  client: QueryClient,
  uploadId: string,
  offset: number,
  chunk: Blob,
  signal?: AbortSignal,
): Promise<void> {
  const path = `/attachment-uploads/${encodeURIComponent(uploadId)}?offset=${offset}`;
  let lastError: unknown;
  for (let attempt = 0; attempt <= CHUNK_RETRY_DELAYS_MS.length; attempt += 1) {
    if (signal?.aborted) {
      throw signal.reason ?? new DOMException("Aborted", "AbortError");
    }
    try {
      await clientApi<{ offset: number }>(client, path, chunk, "PUT", signal);
      return;
    } catch (error) {
      if (isAbortError(error)) throw error;
      lastError = error;
      if (error instanceof APIError && error.status < 500) {
        throw error;
      }
      const delay = CHUNK_RETRY_DELAYS_MS[attempt];
      if (delay !== undefined) {
        await sleepAbortable(delay, signal);
      }
    }
  }
  throw lastError;
}

/**
 * Uploads an attachment using single-shot multipart for tiny files (<= 1 MiB)
 * and bounded 1 MiB raw chunked requests for larger files (including videos),
 * providing live progress, cancellation cleanup, per-chunk retry, and fallback
 * to single-shot on older peers for files <= 20 MiB.
 */
export async function uploadAttachmentFile({
  file,
  singleShotPath,
  chunkedPath,
  signal,
  onProgress,
  client = localQueryClient,
}: UploadAttachmentOptions): Promise<Attachment> {
  if (file.size <= ATTACHMENT_UPLOAD_CHUNK_BYTES) {
    return uploadSingleShot(client, file, singleShotPath, signal, onProgress);
  }
  let session: AttachmentUploadSession;
  try {
    session = await clientApi<AttachmentUploadSession>(
      client,
      chunkedPath,
      { name: file.name, size: file.size },
      "POST",
      signal,
    );
  } catch (error) {
    if (error instanceof APIError) {
      if (error.status === 404 || error.status === 405) {
        if (file.size <= MAX_SINGLE_SHOT_ATTACHMENT_BYTES) {
          return uploadSingleShot(
            client,
            file,
            singleShotPath,
            signal,
            onProgress,
          );
        }
        throw new APIError(
          error.message,
          426,
          "upload_upgrade_required",
        );
      }
      if (
        error.status === 503 &&
        file.size > MAX_SINGLE_SHOT_ATTACHMENT_BYTES
      ) {
        throw new APIError(
          error.message,
          503,
          "upload_offline_too_large",
        );
      }
    }
    throw error;
  }

  const chunkBytes =
    session.chunkBytes > 0 && session.chunkBytes <= ATTACHMENT_UPLOAD_CHUNK_BYTES
      ? session.chunkBytes
      : ATTACHMENT_UPLOAD_CHUNK_BYTES;
  let committed = false;
  try {
    onProgress?.(0, file.size);
    let offset = 0;
    while (offset < file.size) {
      const end = Math.min(offset + chunkBytes, file.size);
      const chunk = file.slice(offset, end);
      await putChunkWithRetry(client, session.uploadId, offset, chunk, signal);
      offset = end;
      onProgress?.(offset, file.size);
    }
    const saved = await clientApi<Attachment>(
      client,
      `/attachment-uploads/${encodeURIComponent(session.uploadId)}/complete`,
      {},
      "POST",
      signal,
    );
    committed = true;
    return saved;
  } finally {
    if (!committed) {
      void clientApi(
        client,
        `/attachment-uploads/${encodeURIComponent(session.uploadId)}`,
        undefined,
        "DELETE",
      ).catch(() => {});
    }
  }
}
