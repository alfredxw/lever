import assert from "node:assert/strict";
import test from "node:test";
import {
  buildCloudNoteUrl,
  buildHtmlPopoutTarget,
  buildMediaPopoutTarget,
  buildNotePopoutTarget,
  htmlPopoutKey,
  isRemoteApiPath,
  isSafeHtmlPopoutSrc,
  isSafeMediaPopoutSrc,
  loadPopoutPayload,
  mediaPopoutKey,
  notePopoutKey,
  parseHtmlPopoutLocation,
  parseMediaPopoutLocation,
  parseNotePopoutLocation,
  savePopoutPayload,
  supportsPreviewInfoApi,
  type StorageLike,
} from "../src/features/popout/popoutModel.ts";

function createMemoryStorage(maxBytes?: number): StorageLike & { keys: () => string[] } {
  const map = new Map<string, string>();
  const totalBytes = () =>
    Array.from(map.entries()).reduce((sum, [k, v]) => sum + k.length + v.length, 0);
  return {
    getItem: (key) => map.get(key) ?? null,
    setItem: (key, value) => {
      const prev = map.get(key);
      const nextBytes =
        totalBytes() - (prev ? key.length + prev.length : 0) + key.length + value.length;
      if (maxBytes !== undefined && nextBytes > maxBytes) {
        throw new Error("QuotaExceededError");
      }
      map.set(key, value);
    },
    removeItem: (key) => {
      map.delete(key);
    },
    keys: () => Array.from(map.keys()),
  };
}

test("isSafeHtmlPopoutSrc accepts local and remote Lever HTML preview endpoints and rejects unsafe inputs", () => {
  const valid = [
    "/api/runs/run-1/preview?kind=html&path=output%2Fproto.html",
    "/api/runs/run-1/preview?kind=visualization&path=chart.html#section",
    "/api/nodes/node-1/runs/run-1/preview?kind=html&path=index.html",
    "/api/attachments/att-1/preview?kind=html&path=demo.html",
    "/api/shared-conversations/codex/c1/preview?kind=html&path=ui.htm",
    "/api/visualizations?path=report.html&run=r1",
    "/api/agents/agent-1/file?root=root&path=output%2Fa.html&preview=html",
    "/api/nodes/node-2/agents/agent-1/file?root=root&path=a.html&preview=html#top",
    "/api/host-file?path=%2Ftmp%2Fdemo.html&preview=html",
  ];
  for (const src of valid) {
    assert.equal(isSafeHtmlPopoutSrc(src), true, `expected valid: ${src}`);
  }

  const invalid = [
    "",
    "https://example.com/proto.html",
    "//evil.test/api/runs/1/preview?kind=html&path=a.html",
    "javascript:alert(1)",
    "/api/runs/1/preview?kind=image&path=a.png",
    "/api/runs/1/preview?kind=html&path=secret.txt",
    "/api/agents/1/file?root=root&path=a.html",
    "/api/overview",
    "/api/runs/1/preview?kind=html&path=a.html\x00",
  ];
  for (const src of invalid) {
    assert.equal(isSafeHtmlPopoutSrc(src), false, `expected invalid: ${src}`);
  }
});

test("supportsPreviewInfoApi distinguishes preview/visualization endpoints from file endpoints", () => {
  assert.equal(
    supportsPreviewInfoApi("/api/runs/1/preview?kind=html&path=a.html"),
    true,
  );
  assert.equal(
    supportsPreviewInfoApi("/api/nodes/n1/visualizations?path=a.html"),
    true,
  );
  assert.equal(
    supportsPreviewInfoApi("/api/agents/a1/file?path=a.html&preview=html"),
    false,
  );
  assert.equal(
    supportsPreviewInfoApi("/api/host-file?path=%2Ftmp%2Fa.html&preview=html"),
    false,
  );
  assert.equal(isRemoteApiPath("/api/nodes/n1/runs/1/preview"), true);
  assert.equal(isRemoteApiPath("/api/runs/1/preview"), false);
});

test("isSafeMediaPopoutSrc accepts API paths, safe image data URLs, and clean HTTP(S) URLs", () => {
  assert.equal(
    isSafeMediaPopoutSrc("/api/runs/1/preview?kind=image&path=shot.png"),
    true,
  );
  assert.equal(
    isSafeMediaPopoutSrc("/api/nodes/n1/attachments/att-1?raw=true"),
    true,
  );
  assert.equal(
    isSafeMediaPopoutSrc("data:image/svg+xml,%3Csvg%3E%3C/svg%3E"),
    true,
  );
  assert.equal(
    isSafeMediaPopoutSrc("data:image/png;base64,iVBORw0KGgo="),
    true,
  );
  assert.equal(isSafeMediaPopoutSrc("https://example.com/pic.webp"), true);

  for (const bad of [
    "",
    "javascript:alert(1)",
    "file:///etc/passwd",
    "data:text/html,<script>alert(1)</script>",
    "https://user:pass@example.com/pic.png",
    "//evil.test/pic.png",
    "/other/path.png",
  ]) {
    assert.equal(isSafeMediaPopoutSrc(bad), false, `expected rejected: ${bad}`);
  }
});

test("htmlPopoutKey normalizes hashes and cache-busting query params for deduplication", () => {
  const a = htmlPopoutKey(
    "/api/agents/a1/file?root=root&path=proto.html&preview=html&revision=1&version=v1#sec1",
  );
  const b = htmlPopoutKey(
    "/api/agents/a1/file?root=root&path=proto.html&preview=html&revision=2&version=v2#sec2",
  );
  const c = htmlPopoutKey(
    "/api/agents/a1/file?root=root&path=proto-b.html&preview=html",
  );
  assert.equal(a, b);
  assert.notEqual(a, c);
});

test("buildHtmlPopoutTarget and parseHtmlPopoutLocation preserve single and grouped HTML prototypes", () => {
  const storage = createMemoryStorage();
  const single = buildHtmlPopoutTarget(
    {
      items: [
        {
          src: "/api/runs/r1/preview?kind=html&path=a.html",
          title: "a.html",
          filePath: "/tmp/a.html",
        },
      ],
      index: 0,
    },
    storage,
    1_000,
  );
  assert.ok(single);
  assert.equal(single.kind, "html");
  assert.equal(storage.keys().length, 0, "single URL item should not write storage");
  const parsedSingle = parseHtmlPopoutLocation(
    new URL(single.path, "http://lever.invalid").search,
    storage,
    1_000,
  );
  assert.deepEqual(parsedSingle, {
    items: [
      {
        src: "/api/runs/r1/preview?kind=html&path=a.html",
        title: "a.html",
        filePath: "/tmp/a.html",
      },
    ],
    index: 0,
  });

  const grouped = buildHtmlPopoutTarget(
    {
      items: [
        { src: "/api/runs/r1/preview?kind=html&path=v1.html", title: "v1.html" },
        { src: "/api/runs/r1/preview?kind=html&path=v2.html", title: "v2.html" },
      ],
      index: 1,
    },
    storage,
    1_000,
  );
  assert.ok(grouped);
  const search = new URL(grouped.path, "http://lever.invalid").search;
  const parsedGroup = parseHtmlPopoutLocation(search, storage, 1_500);
  assert.equal(parsedGroup?.items.length, 2);
  assert.equal(parsedGroup?.index, 1);

  // If storage payload expires, falls back cleanly to the active query src.
  const fallbackAfterExpiry = parseHtmlPopoutLocation(
    search,
    storage,
    1_000 + 25 * 60 * 60 * 1000,
  );
  assert.deepEqual(fallbackAfterExpiry, {
    items: [
      {
        src: "/api/runs/r1/preview?kind=html&path=v2.html",
        title: "v2.html",
      },
    ],
    index: 0,
  });
});

test("buildMediaPopoutTarget handles URL media, multi-image galleries, and inline Mermaid SVGs", () => {
  const storage = createMemoryStorage();
  const svg = "data:image/svg+xml,%3Csvg%20viewBox%3D%220%200%2010%2010%22%3E%3C/svg%3E";
  const diagram = buildMediaPopoutTarget(
    {
      items: [{ src: svg, name: "Flowchart", maxZoom: 8 }],
      index: 0,
    },
    storage,
    2_000,
  );
  assert.ok(diagram);
  assert.equal(
    diagram.key,
    mediaPopoutKey({ src: svg, name: "Flowchart", maxZoom: 8 }),
  );
  const parsedDiagram = parseMediaPopoutLocation(
    new URL(diagram.path, "http://lever.invalid").search,
    storage,
    2_000,
  );
  assert.deepEqual(parsedDiagram, {
    items: [{ src: svg, name: "Flowchart", kind: "image", maxZoom: 8 }],
    index: 0,
  });

  const gallery = buildMediaPopoutTarget(
    {
      items: [
        { src: "/api/tasks/notes/assets/a.png", name: "a.png" },
        { src: "/api/tasks/notes/assets/b.png", name: "b.png" },
      ],
      index: 1,
    },
    storage,
    2_100,
  );
  assert.ok(gallery);
  const parsedGallery = parseMediaPopoutLocation(
    new URL(gallery.path, "http://lever.invalid").search,
    storage,
    2_100,
  );
  assert.equal(parsedGallery?.items.length, 2);
  assert.equal(parsedGallery?.index, 1);
});

test("savePopoutPayload enforces LRU cap and evicts oldest entries under quota pressure", () => {
  const storage = createMemoryStorage();
  const ids: string[] = [];
  for (let i = 0; i < 28; i++) {
    const id = savePopoutPayload(
      {
        kind: "media",
        savedAt: 1_000 + i,
        payload: {
          items: [{ src: `/api/attachments/${i}`, name: `${i}.png` }],
          index: 0,
        },
      },
      storage,
      1_000 + i,
    );
    assert.ok(id);
    ids.push(id);
  }
  assert.equal(loadPopoutPayload("media", ids[0]!, storage, 2_000), null);
  assert.ok(loadPopoutPayload("media", ids[ids.length - 1]!, storage, 2_000));

  // Tight storage quota evicts old payload and still saves the new one.
  const tight = createMemoryStorage(420);
  const first = savePopoutPayload(
    {
      kind: "media",
      savedAt: 10,
      payload: {
        items: [{ src: "data:image/png;base64," + "A".repeat(160), name: "1.png" }],
        index: 0,
      },
    },
    tight,
    10,
  );
  assert.ok(first);
  const second = savePopoutPayload(
    {
      kind: "media",
      savedAt: 20,
      payload: {
        items: [{ src: "data:image/png;base64," + "B".repeat(160), name: "2.png" }],
        index: 0,
      },
    },
    tight,
    20,
  );
  assert.ok(second);
  assert.equal(loadPopoutPayload("media", first, tight, 25), null);
  assert.ok(loadPopoutPayload("media", second, tight, 25));
});

test("buildNotePopoutTarget, parseNotePopoutLocation, and buildCloudNoteUrl handle local and remote notes safely", () => {
  const localTarget = buildNotePopoutTarget({
    noteId: "note-abc",
    title: "Release Checklist",
  });
  assert.deepEqual(localTarget, {
    kind: "note",
    key: "note:local:note-abc",
    path: "/popout/note?id=note-abc&title=Release+Checklist",
    title: "Release Checklist",
  });
  assert.equal(notePopoutKey(undefined, "note-abc"), "note:local:note-abc");
  assert.equal(notePopoutKey("local", "note-abc"), "note:local:note-abc");

  const parsedLocal = parseNotePopoutLocation(
    new URL(localTarget!.path, "http://lever.invalid").search,
  );
  assert.deepEqual(parsedLocal, {
    noteId: "note-abc",
    title: "Release Checklist",
  });

  const remoteTarget = buildNotePopoutTarget({
    noteId: "note-xyz",
    hostId: "node-tokyo-1",
    title: "Infra Notes",
  });
  assert.deepEqual(remoteTarget, {
    kind: "note",
    key: "note:node-tokyo-1:note-xyz",
    path: "/popout/note?id=note-xyz&host=node-tokyo-1&title=Infra+Notes",
    title: "Infra Notes",
  });
  const parsedRemote = parseNotePopoutLocation(
    new URL(remoteTarget!.path, "http://lever.invalid").search,
  );
  assert.deepEqual(parsedRemote, {
    noteId: "note-xyz",
    hostId: "node-tokyo-1",
    title: "Infra Notes",
  });

  assert.equal(
    buildCloudNoteUrl(
      { noteId: "note-xyz", hostId: "node-tokyo-1" },
      { pathname: "/cloud.html", search: "?cp=https%3A%2F%2Fapp.lever.wang" },
    ),
    "/cloud.html?cp=https%3A%2F%2Fapp.lever.wang#/works?note=note-xyz&host=node-tokyo-1",
  );

  // Reject invalid note IDs and sanitize unsafe host IDs.
  assert.equal(buildNotePopoutTarget({ noteId: "" }), null);
  assert.equal(buildNotePopoutTarget({ noteId: "bad\nid" }), null);
  assert.equal(parseNotePopoutLocation("?id="), null);
  assert.equal(parseNotePopoutLocation("?id=ok&host=bad/host")?.hostId, undefined);
});
