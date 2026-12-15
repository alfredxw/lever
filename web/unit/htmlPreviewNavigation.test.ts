import assert from "node:assert/strict";
import test from "node:test";
import {
  htmlPreviewTitle,
  mapIsolatedPreviewNavigation,
  mapStaticPreviewNavigation,
  parseIsolatedPreviewLocation,
  parseStaticPreviewURL,
} from "../src/features/files/preview/htmlPreviewNavigation.ts";

const origin = "http://127.0.0.1:4123";

test("parseStaticPreviewURL parses local, node, file, host, visualization, and attachment preview paths", () => {
  assert.deepEqual(
    parseStaticPreviewURL(
      `${origin}/api/runs/run-1/preview/fs/w0/prototypes/larkx/option%20%231.html#tab=2`,
      origin,
    ),
    {
      prefix: "/api/runs/run-1/preview/fs/w0/",
      relativePath: "prototypes/larkx/option #1.html",
      hash: "#tab=2",
    },
  );
  assert.deepEqual(
    parseStaticPreviewURL(
      `${origin}/api/nodes/n-1/runs/run-1/preview/fs/w0/docs/sub/`,
      origin,
    ),
    {
      prefix: "/api/nodes/n-1/runs/run-1/preview/fs/w0/",
      relativePath: "docs/sub/index.html",
      hash: "",
    },
  );
  assert.equal(
    parseStaticPreviewURL(
      `${origin}/api/spaces/sp-1/nodes/n-1/runs/run-1/preview/fs/w0/docs/sub/`,
      origin,
    ),
    null,
  );
  assert.deepEqual(
    parseStaticPreviewURL(
      `${origin}/api/agents/a1/file-preview/eyJyIjoicjEifQ/docs/index.html`,
      origin,
    ),
    {
      prefix: "/api/agents/a1/file-preview/eyJyIjoicjEifQ/",
      relativePath: "docs/index.html",
      hash: "",
    },
  );
  assert.deepEqual(
    parseStaticPreviewURL(
      `${origin}/api/host-file-preview/L3RtcC9tb2NrdXBz/option-a.html`,
      origin,
    ),
    {
      prefix: "/api/host-file-preview/L3RtcC9tb2NrdXBz/",
      relativePath: "option-a.html",
      hash: "",
    },
  );
  assert.deepEqual(
    parseStaticPreviewURL(
      `${origin}/api/visualizations/fs/eyJrIjoidjAifQ/chart.html`,
      origin,
    ),
    {
      prefix: "/api/visualizations/fs/eyJrIjoidjAifQ/",
      relativePath: "chart.html",
      hash: "",
    },
  );
  assert.deepEqual(
    parseStaticPreviewURL(
      `${origin}/api/attachments/att-1/preview/fs/report.html#s1`,
      origin,
    ),
    {
      prefix: "/api/attachments/att-1/preview/fs/",
      relativePath: "report.html",
      hash: "#s1",
    },
  );
  assert.equal(parseStaticPreviewURL("https://example.com/a.html", origin), null);
  assert.equal(parseStaticPreviewURL(`${origin}/api/other/file.html`, origin), null);
});

test("mapStaticPreviewNavigation maps sibling HTML navigation back to logical preview URLs", () => {
  const runAnchor = {
    logicalSrc: "/api/runs/run-1/preview?kind=html&path=prototypes%2Flarkx%2Findex.html",
    staticPrefix: "/api/runs/run-1/preview/fs/w0/",
    initialRel: "prototypes/larkx/index.html",
  };
  assert.deepEqual(
    mapStaticPreviewNavigation(
      runAnchor,
      `${origin}/api/runs/run-1/preview/fs/w0/prototypes/larkx/option-a-tabs.html#tab=2`,
      origin,
    ),
    {
      src: "/api/runs/run-1/preview?kind=html&path=prototypes%2Flarkx%2Foption-a-tabs.html#tab=2",
      path: "prototypes/larkx/option-a-tabs.html",
      hash: "#tab=2",
      title: "option-a-tabs.html",
    },
  );
  assert.deepEqual(
    mapStaticPreviewNavigation(
      runAnchor,
      `${origin}/api/runs/run-1/preview/fs/w0/prototypes/larkx/index.html`,
      origin,
    ),
    {
      src: "/api/runs/run-1/preview?kind=html&path=prototypes%2Flarkx%2Findex.html",
      path: "prototypes/larkx/index.html",
      hash: "",
      title: "larkx/index.html",
    },
  );
  // Non-HTML assets or different preview scopes are ignored.
  assert.equal(
    mapStaticPreviewNavigation(
      runAnchor,
      `${origin}/api/runs/run-1/preview/fs/w0/prototypes/larkx/shared.css`,
      origin,
    ),
    null,
  );
  assert.equal(
    mapStaticPreviewNavigation(
      runAnchor,
      `${origin}/api/runs/run-2/preview/fs/w0/prototypes/larkx/option-a.html`,
      origin,
    ),
    null,
  );
});

test("mapStaticPreviewNavigation preserves absolute, home-relative, and scoped file params", () => {
  const fileAnchor = {
    logicalSrc:
      "/api/agents/agent-1/file?root=root-1&rootPath=%2Frepo&path=docs%2Foption-1.html&preview=html&revision=3&version=v9",
    staticPrefix: "/api/agents/agent-1/file-preview/eyJyIjoicm9vdC0xIn0/",
    initialRel: "docs/option-1.html",
  };
  assert.deepEqual(
    mapStaticPreviewNavigation(
      fileAnchor,
      `${origin}/api/agents/agent-1/file-preview/eyJyIjoicm9vdC0xIn0/docs/option-2.html`,
      origin,
    ),
    {
      src: "/api/agents/agent-1/file?root=root-1&rootPath=%2Frepo&path=docs%2Foption-2.html&preview=html",
      path: "docs/option-2.html",
      hash: "",
      title: "option-2.html",
    },
  );

  const absAnchor = {
    logicalSrc:
      "/api/runs/run-1/preview?kind=html&path=%2Fvar%2Fdata%2Fbrain%2Fsess%2Fscratch%2Findex.html",
    staticPrefix: "/api/runs/run-1/preview/fs/a0/",
    initialRel: "scratch/index.html",
  };
  assert.deepEqual(
    mapStaticPreviewNavigation(
      absAnchor,
      `${origin}/api/runs/run-1/preview/fs/a0/scratch/detail.html#s1`,
      origin,
    ),
    {
      src: "/api/runs/run-1/preview?kind=html&path=%2Fvar%2Fdata%2Fbrain%2Fsess%2Fscratch%2Fdetail.html#s1",
      path: "/var/data/brain/sess/scratch/detail.html",
      hash: "#s1",
      title: "detail.html",
    },
  );

  const hostAnchor = {
    logicalSrc: "/api/host-file?path=%2Ftmp%2Fmockups%2Findex.html&preview=html",
    staticPrefix: "/api/host-file-preview/L3RtcC9tb2NrdXBz/",
    initialRel: "index.html",
  };
  assert.deepEqual(
    mapStaticPreviewNavigation(
      hostAnchor,
      `${origin}/api/host-file-preview/L3RtcC9tb2NrdXBz/sub/option-b.html`,
      origin,
    ),
    {
      src: "/api/host-file?path=%2Ftmp%2Fmockups%2Fsub%2Foption-b.html&preview=html",
      path: "/tmp/mockups/sub/option-b.html",
      hash: "",
      title: "option-b.html",
    },
  );

  assert.equal(htmlPreviewTitle("prototypes/larkx/index.html"), "larkx/index.html");
  assert.equal(htmlPreviewTitle("prototypes/larkx/option-a-tabs.html"), "option-a-tabs.html");
});

test("parseIsolatedPreviewLocation and mapIsolatedPreviewNavigation map /p/{token}/ bridge messages", () => {
  const loc = parseIsolatedPreviewLocation(
    "/p/tok-abc123/",
    "prototypes/larkx/option%20%232.html",
    "#tab=2",
  );
  assert.deepEqual(loc, {
    prefix: "/p/tok-abc123/",
    relativePath: "prototypes/larkx/option #2.html",
    hash: "#tab=2",
  });
  assert.equal(parseIsolatedPreviewLocation("/api/runs/r1/", "a.html"), null);
  assert.equal(parseIsolatedPreviewLocation("/p/tok-abc123/", "../secret.html"), null);

  const anchor = {
    logicalSrc: "/api/runs/run-1/preview?kind=html&path=prototypes%2Flarkx%2Findex.html",
    staticPrefix: "/p/tok-abc123/",
    initialRel: "prototypes/larkx/index.html",
  };
  assert.deepEqual(
    mapIsolatedPreviewNavigation(anchor, loc!, origin),
    {
      src: "/api/runs/run-1/preview?kind=html&path=prototypes%2Flarkx%2Foption+%232.html#tab=2",
      path: "prototypes/larkx/option #2.html",
      hash: "#tab=2",
      title: "option #2.html",
    },
  );
});
