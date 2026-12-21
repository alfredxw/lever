import assert from "node:assert/strict";
import test from "node:test";
import { bindNodeBlobFetcher } from "../src/api/client.ts";
import {
  releaseBlobUrl,
  resolveApiBlobUrl,
  resolveRetainedApiBlobUrl,
  retainBlobUrl,
} from "../src/api/mediaUrl.ts";

function fakeBlob(size: number, type = "application/octet-stream"): Blob {
  return { size, type } as unknown as Blob;
}

function withMockObjectUrls() {
  const originalCreate = URL.createObjectURL;
  const originalRevoke = URL.revokeObjectURL;
  let seq = 0;
  const created: string[] = [];
  const revoked: string[] = [];
  URL.createObjectURL = () => {
    const id = `blob:mock-${++seq}`;
    created.push(id);
    return id;
  };
  URL.revokeObjectURL = (url: string) => {
    revoked.push(url);
  };
  return {
    created,
    revoked,
    restore() {
      bindNodeBlobFetcher(undefined);
      URL.createObjectURL = originalCreate;
      URL.revokeObjectURL = originalRevoke;
    },
  };
}

test("blobs larger than 32 MiB are never prematurely revoked and revoke deterministically on release", async () => {
  const mock = withMockObjectUrls();
  const sizes = new Map<string, number>([
    ["/api/nodes/n1/files/avatar.png", 64 * 1024],
    ["/api/nodes/n1/files/video.mp4", 40 * 1024 * 1024],
  ]);
  bindNodeBlobFetcher(async (path) => ({
    blob: fakeBlob(sizes.get(path) ?? 1024),
    contentType: "application/octet-stream",
  }));

  try {
    const avatarUrl = await resolveApiBlobUrl("/api/nodes/n1/files/avatar.png");
    const videoUrl = await resolveApiBlobUrl("/api/nodes/n1/files/video.mp4");

    // Neither the small cached avatar nor the >32 MiB video was revoked.
    assert.deepEqual(mock.revoked, []);
    // Small avatar stays cached across calls.
    assert.equal(
      await resolveApiBlobUrl("/api/nodes/n1/files/avatar.png"),
      avatarUrl,
    );

    // Retaining and releasing the >32 MiB video revokes it only when refcount hits 0.
    retainBlobUrl(videoUrl);
    retainBlobUrl(videoUrl);
    releaseBlobUrl(videoUrl);
    assert.deepEqual(mock.revoked, []);
    releaseBlobUrl(videoUrl);
    assert.deepEqual(mock.revoked, [videoUrl]);
    // Releasing again does not double-revoke.
    releaseBlobUrl(videoUrl);
    assert.deepEqual(mock.revoked, [videoUrl]);
  } finally {
    mock.restore();
  }
});

test("LRU eviction never revokes the newly inserted entry in the same rememberObjectUrl call", async () => {
  const mock = withMockObjectUrls();
  const entrySize = 20 * 1024 * 1024; // 20 MiB each; two entries exceed 32 MiB budget
  bindNodeBlobFetcher(async () => ({
    blob: fakeBlob(entrySize),
    contentType: "application/octet-stream",
  }));

  try {
    const first = await resolveApiBlobUrl("/api/nodes/n1/files/a.bin");
    retainBlobUrl(first);
    const second = await resolveApiBlobUrl("/api/nodes/n1/files/b.bin");

    // `first` is referenced so its revocation is deferred, and `second` (newly inserted)
    // must NOT be revoked even though it is not yet retained by the caller.
    assert.deepEqual(mock.revoked, []);

    // Releasing `first` now triggers its deferred revoke; `second` remains cached & live.
    releaseBlobUrl(first);
    assert.deepEqual(mock.revoked, [first]);
    assert.equal(await resolveApiBlobUrl("/api/nodes/n1/files/b.bin"), second);
  } finally {
    mock.restore();
  }
});

test("aborting an in-flight >32 MiB fetch cleans up without leaving an unrevoked blob URL", async () => {
  const mock = withMockObjectUrls();
  let finishFetch!: (result: { blob: Blob; contentType: string }) => void;
  bindNodeBlobFetcher(
    () =>
      new Promise((resolve) => {
        finishFetch = resolve;
      }),
  );

  try {
    const controller = new AbortController();
    const pending = resolveApiBlobUrl(
      "/api/nodes/n1/files/huge.mp4",
      controller.signal,
    );
    controller.abort();
    finishFetch({
      blob: fakeBlob(50 * 1024 * 1024),
      contentType: "video/mp4",
    });
    await assert.rejects(() => pending, { name: "AbortError" });
    assert.equal(mock.created.length, mock.revoked.length);
  } finally {
    mock.restore();
  }
});

test("aborting a second waiter cannot revoke a >32 MiB blob URL already claimed by a live waiter", async () => {
  const mock = withMockObjectUrls();
  let finishFetch!: (result: { blob: Blob; contentType: string }) => void;
  bindNodeBlobFetcher(
    () =>
      new Promise((resolve) => {
        finishFetch = resolve;
      }),
  );

  try {
    const controllerA = new AbortController();
    const controllerB = new AbortController();

    const waiterA = resolveApiBlobUrl(
      "/api/nodes/n1/files/shared-huge.mp4",
      controllerA.signal,
    );
    const waiterB = resolveApiBlobUrl(
      "/api/nodes/n1/files/shared-huge.mp4",
      controllerB.signal,
    );

    // Resolve the shared fetch, then immediately abort waiter B before microtasks drain.
    finishFetch({
      blob: fakeBlob(48 * 1024 * 1024),
      contentType: "video/mp4",
    });
    controllerB.abort();

    const urlA = await waiterA;
    await assert.rejects(() => waiterB, { name: "AbortError" });

    // Waiter A claimed the blob URL; aborting B must NOT revoke it.
    assert.deepEqual(mock.revoked, []);

    // Waiter A explicitly retains & releases (or caller uses resolveRetainedApiBlobUrl).
    retainBlobUrl(urlA);
    releaseBlobUrl(urlA);
    assert.deepEqual(mock.revoked, [urlA]);
  } finally {
    mock.restore();
  }
});

test("resolveRetainedApiBlobUrl atomically retains >32 MiB blobs and revokes only after final release", async () => {
  const mock = withMockObjectUrls();
  bindNodeBlobFetcher(async () => ({
    blob: fakeBlob(45 * 1024 * 1024),
    contentType: "video/mp4",
  }));

  try {
    const url = await resolveRetainedApiBlobUrl(
      "/api/nodes/n1/files/retained-huge.mp4#t=5",
    );
    assert.ok(url.endsWith("#t=5"));
    assert.deepEqual(mock.revoked, []);

    // A second consumer (e.g. VideoViewer) retains the same blob URL before the first unmounts.
    retainBlobUrl(url);
    releaseBlobUrl(url);
    assert.deepEqual(mock.revoked, []);

    // Final release revokes the underlying blob URL (without fragment).
    releaseBlobUrl(url);
    assert.deepEqual(mock.revoked, [url.slice(0, -4)]);
  } finally {
    mock.restore();
  }
});
