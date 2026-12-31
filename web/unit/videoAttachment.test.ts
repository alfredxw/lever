import assert from "node:assert/strict";
import { test } from "node:test";
import { APIError } from "../src/api/client.ts";
import {
  formatAttachmentBytes,
  isInlineVideoAttachment,
  isSupportedImageAttachment,
  isVideoAttachment,
  videoMimeType,
} from "../src/features/chat/videoAttachment.ts";
import { uploadAttachmentFile } from "../src/features/chat/attachmentUpload.ts";
import {
  ATTACHMENT_UPLOAD_CHUNK_BYTES,
  MAX_SINGLE_SHOT_ATTACHMENT_BYTES,
} from "../src/features/chat/composerTextPaste.ts";

test("videoAttachment classifies video formats and rejects TypeScript .ts false positives", () => {
  assert.equal(videoMimeType({ name: "clip.mp4", mediaType: "video/mp4" }), "video/mp4");
  assert.equal(videoMimeType({ name: "clip.mov", mediaType: "" }), "video/quicktime");
  assert.equal(videoMimeType({ name: "clip.m4v", mediaType: "application/octet-stream" }), "video/mp4");
  assert.equal(videoMimeType({ name: "clip.mkv", mediaType: "" }), "video/x-matroska");
  assert.equal(videoMimeType({ name: "clip.avi", mediaType: "video/avi" }), "video/x-msvideo");
  assert.equal(videoMimeType({ name: "clip.ogv", mediaType: "application/ogg" }), "video/ogg");
  assert.equal(videoMimeType({ name: "clip.webm", mediaType: "video/webm" }), "video/webm");

  // Audio-only WebM / M4A and TypeScript files must never be treated as video.
  assert.equal(videoMimeType({ name: "voice.m4a", mediaType: "audio/mp4" }), null);
  assert.equal(videoMimeType({ name: "voice.weba", mediaType: "audio/webm" }), null);
  assert.equal(videoMimeType({ name: "index.ts", mediaType: "video/mp2t" }), null);
  assert.equal(videoMimeType({ name: "mod.mts", mediaType: "video/vnd.dlna.mpeg-tts" }), null);
  assert.equal(videoMimeType({ name: "mod.cts", mediaType: "video/mp2t" }), null);
  assert.equal(isVideoAttachment({ name: "index.ts", mediaType: "video/mp2t" }), false);
  assert.equal(isVideoAttachment({ name: "clip.mkv", mediaType: "video/x-matroska" }), true);

  assert.equal(isInlineVideoAttachment({ name: "clip.mp4", mediaType: "video/mp4" }), true);
  assert.equal(isInlineVideoAttachment({ name: "clip.mov", mediaType: "video/quicktime" }), true);
  assert.equal(isInlineVideoAttachment({ name: "clip.webm", mediaType: "video/webm" }), true);
  assert.equal(isInlineVideoAttachment({ name: "clip.ogv", mediaType: "video/ogg" }), true);
  assert.equal(isInlineVideoAttachment({ name: "clip.mkv", mediaType: "video/x-matroska" }), false);

  assert.equal(isSupportedImageAttachment({ name: "a.png", type: "image/png" }), true);
  assert.equal(isSupportedImageAttachment({ name: "a.svg", type: "image/svg+xml" }), false);
  assert.equal(formatAttachmentBytes(1536), "2 KB");
  assert.equal(formatAttachmentBytes(12 * 1024 * 1024), "12.0 MB");
});

function withMockFetch(
  impl: typeof fetch,
  run: () => Promise<void>,
): Promise<void> {
  const prev = globalThis.fetch;
  globalThis.fetch = impl;
  return run().finally(() => {
    globalThis.fetch = prev;
  });
}

test("uploadAttachmentFile uses single-shot for <=1MiB files", async () => {
  const calls: { url: string; method: string; isForm: boolean }[] = [];
  await withMockFetch(
    async (input, init) => {
      calls.push({
        url: String(input),
        method: init?.method ?? "GET",
        isForm: init?.body instanceof FormData,
      });
      return new Response(
        JSON.stringify({ id: "att-small", chatId: "c1", name: "tiny.mp4", mediaType: "video/mp4", size: 5 }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    },
    async () => {
      const file = new File(["hello"], "tiny.mp4", { type: "video/mp4" });
      const res = await uploadAttachmentFile({
        file,
        singleShotPath: "/chats/c1/attachments",
        chunkedPath: "/chats/c1/attachment-uploads",
      });
      assert.equal(res.id, "att-small");
      assert.equal(calls.length, 1);
      assert.equal(calls[0].url, "/api/chats/c1/attachments");
      assert.equal(calls[0].method, "POST");
      assert.equal(calls[0].isForm, true);
    },
  );
});

test("uploadAttachmentFile chunks >1MiB files, retries transient 500, and reports progress", async () => {
  const size = ATTACHMENT_UPLOAD_CHUNK_BYTES + 256 * 1024;
  const bytes = new Uint8Array(size);
  bytes.fill(7);
  const file = new File([bytes], "demo.mp4", { type: "video/mp4" });

  let putAttempts = 0;
  const offsets: number[] = [];
  const progress: number[] = [];

  await withMockFetch(
    async (input, init) => {
      const url = String(input);
      const method = init?.method ?? "GET";
      if (method === "POST" && url === "/api/chats/c1/attachment-uploads") {
        return new Response(
          JSON.stringify({ uploadId: "u1", name: "demo.mp4", size, chunkBytes: ATTACHMENT_UPLOAD_CHUNK_BYTES }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      if (method === "PUT" && url.startsWith("/api/attachment-uploads/u1?offset=")) {
        putAttempts += 1;
        if (putAttempts === 1) {
          return new Response("temporary error", { status: 500 });
        }
        const off = Number(new URL("http://localhost" + url).searchParams.get("offset"));
        offsets.push(off);
        const body = init?.body as Blob;
        return new Response(
          JSON.stringify({ offset: off + body.size }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      if (method === "POST" && url === "/api/attachment-uploads/u1/complete") {
        return new Response(
          JSON.stringify({ id: "att-chunked", chatId: "c1", name: "demo.mp4", mediaType: "video/mp4", size }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      throw new Error(`unexpected request: ${method} ${url}`);
    },
    async () => {
      const res = await uploadAttachmentFile({
        file,
        singleShotPath: "/chats/c1/attachments",
        chunkedPath: "/chats/c1/attachment-uploads",
        onProgress: (loaded) => progress.push(loaded),
      });
      assert.equal(res.id, "att-chunked");
      assert.equal(putAttempts, 3);
      assert.deepEqual(offsets, [0, ATTACHMENT_UPLOAD_CHUNK_BYTES]);
      assert.deepEqual(progress, [0, ATTACHMENT_UPLOAD_CHUNK_BYTES, size]);
    },
  );
});

test("uploadAttachmentFile sends DELETE abort on failure and maps 404/503 fallbacks", async () => {
  const medFile = new File([new Uint8Array(ATTACHMENT_UPLOAD_CHUNK_BYTES + 16)], "med.mp4", { type: "video/mp4" });
  let aborted = false;
  await withMockFetch(
    async (input, init) => {
      const url = String(input);
      const method = init?.method ?? "GET";
      if (method === "POST" && url.endsWith("/attachment-uploads")) {
        return new Response(
          JSON.stringify({ uploadId: "u-abort", name: "med.mp4", size: medFile.size, chunkBytes: ATTACHMENT_UPLOAD_CHUNK_BYTES }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      if (method === "PUT") {
        return new Response("bad offset", { status: 409 });
      }
      if (method === "DELETE" && url === "/api/attachment-uploads/u-abort") {
        aborted = true;
        return new Response(null, { status: 204 });
      }
      throw new Error(`unexpected ${method} ${url}`);
    },
    async () => {
      await assert.rejects(() =>
        uploadAttachmentFile({
          file: medFile,
          singleShotPath: "/chats/c1/attachments",
          chunkedPath: "/chats/c1/attachment-uploads",
        }),
      );
      await new Promise((r) => setTimeout(r, 10));
      assert.equal(aborted, true);
    },
  );

  // 404 fallback to single-shot when <= 20 MiB.
  await withMockFetch(
    async (input) => {
      const url = String(input);
      if (url.endsWith("/attachment-uploads")) {
        return new Response("not found", { status: 404 });
      }
      return new Response(
        JSON.stringify({ id: "att-fallback", name: "med.mp4", mediaType: "video/mp4", size: medFile.size }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    },
    async () => {
      const att = await uploadAttachmentFile({
        file: medFile,
        singleShotPath: "/chats/c1/attachments",
        chunkedPath: "/chats/c1/attachment-uploads",
      });
      assert.equal(att.id, "att-fallback");
    },
  );

  // > 20 MiB stub file for 404 -> upload_upgrade_required and 503 -> upload_offline_too_large.
  const hugeStub = Object.create(File.prototype) as File;
  Object.defineProperty(hugeStub, "name", { value: "huge.mp4" });
  Object.defineProperty(hugeStub, "size", { value: MAX_SINGLE_SHOT_ATTACHMENT_BYTES + 1 });

  await withMockFetch(
    async () => new Response("not found", { status: 404 }),
    async () => {
      await assert.rejects(
        () =>
          uploadAttachmentFile({
            file: hugeStub,
            singleShotPath: "/chats/c1/attachments",
            chunkedPath: "/chats/c1/attachment-uploads",
          }),
        (err: unknown) => err instanceof APIError && err.status === 426 && err.code === "upload_upgrade_required",
      );
    },
  );

  await withMockFetch(
    async () => new Response("offline", { status: 503 }),
    async () => {
      await assert.rejects(
        () =>
          uploadAttachmentFile({
            file: hugeStub,
            singleShotPath: "/chats/c1/attachments",
            chunkedPath: "/chats/c1/attachment-uploads",
          }),
        (err: unknown) => err instanceof APIError && err.status === 503 && err.code === "upload_offline_too_large",
      );
    },
  );
});

test("lost completion responses retry only the receipt, including a manual retry", async () => {
  const file = new File([new Uint8Array(ATTACHMENT_UPLOAD_CHUNK_BYTES + 1)], "clip.mp4");
  const retryState: { pendingUploadId?: string } = {};
  const options = {
    file,
    retryState,
    singleShotPath: "/chats/c/attachments",
    chunkedPath: "/chats/c/attachment-uploads",
  };
  const calls: string[] = [];
  let attempts = 0;
  await withMockFetch(async (input, init) => {
    const path = String(input);
    calls.push(init?.method + " " + path);
    if (path.endsWith("/attachment-uploads")) {
      return Response.json({ uploadId: "u", attachmentId: "u" });
    }
    if (init?.method === "PUT") return Response.json({});
    assert.equal(path, "/api/attachment-uploads/u/complete");
    attempts++;
    if (attempts === 1) return new Response('{"id":');
    if (attempts === 2) return new Response("offline", { status: 503 });
    if (attempts === 3) throw new TypeError("connection lost");
    return Response.json({ id: "u", name: file.name, size: file.size });
  }, async () => {
    await assert.rejects(uploadAttachmentFile(options), /connection lost/);
    assert.equal(retryState.pendingUploadId, "u");
    assert.equal((await uploadAttachmentFile(options)).id, "u");
    assert.equal(retryState.pendingUploadId, undefined);
    assert.deepEqual(calls, [
      "POST /api/chats/c/attachment-uploads",
      "PUT /api/attachment-uploads/u?offset=0",
      "PUT /api/attachment-uploads/u?offset=1048576",
      ...Array(4).fill("POST /api/attachment-uploads/u/complete"),
    ]);
  });
});

test("completion respects old hosts, permission failures and explicit cancel", async () => {
  for (const mode of ["legacy", "denied", "cancel", "recover"]) {
    const controller = new AbortController();
    let completes = 0;
    let deletes = 0;
    const retryState: { pendingUploadId?: string } = {};
    await withMockFetch(async (input, init) => {
      if (String(input).endsWith("/attachment-uploads")) {
        return Response.json({ uploadId: "u", attachmentId: mode === "legacy" ? undefined : "u" });
      }
      if (init?.method === "PUT") return Response.json({});
      if (init?.method === "DELETE") {
        deletes++;
        return Response.json({});
      }
      completes++;
      if (mode === "cancel") {
        controller.abort();
        throw controller.signal.reason;
      }
      if (mode === "recover" && completes > 1) return Response.json({ id: "u" });
      return new Response("error", { status: mode === "denied" ? 403 : 500 });
    }, async () => {
      const upload = uploadAttachmentFile({
        file: new File([new Uint8Array(ATTACHMENT_UPLOAD_CHUNK_BYTES + 1)], "clip.mp4"),
        retryState,
        singleShotPath: "/chats/c/attachments",
        chunkedPath: "/chats/c/attachment-uploads",
        signal: controller.signal,
      });
      if (mode === "recover") assert.equal((await upload).id, "u");
      else await assert.rejects(upload);
      assert.equal(completes, mode === "recover" ? 2 : 1);
      assert.equal(deletes, mode === "recover" ? 0 : 1);
      assert.equal(retryState.pendingUploadId, undefined);
    });
  }
});
