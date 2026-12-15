import assert from "node:assert/strict";
import test from "node:test";
import {
  chatFileTarget,
  chatHtmlPreview,
  chatPreviewURL,
  disambiguateHtmlPreviews,
  findBlockHtmlPreview,
  findStandaloneHtmlPreview,
  htmlPreviewTitle,
  htmlViewerURL,
  parseHtmlPreviewURL,
  resolveChatFile,
  resolveChatFileLink,
  type HtmlPreviewNode,
} from "../src/features/chat/chatFileLinks.ts";
import {
  absoluteFilePath,
  hostFileSelection,
  selectionTitle,
} from "../src/features/files/filePaths.ts";

const origin = "http://localhost:4789";

test("pasted HTML preview and viewer links preserve their own scope and anchor", () => {
  for (const endpoint of [
    "/api/runs/original/preview",
    "/api/shared-conversations/claude/native%20chat/preview",
  ]) {
    const src = chatPreviewURL(
      endpoint,
      "html",
      "/work/report #1.HTM",
      "#notes",
    );
    const viewer = htmlViewerURL(src);
    for (const href of [src, origin + src, viewer, origin + viewer]) {
      assert.deepEqual(parseHtmlPreviewURL(href, origin), {
        src,
        title: "report #1.HTM",
      });
    }
  }
  for (const href of [
    "https://other.test/api/runs/id/preview?kind=html&path=a.html",
    "http://name@localhost:4789/api/runs/id/preview?kind=html&path=a.html",
    "/api/other/preview?kind=html&path=a.html",
    "/api/runs/id/preview?kind=image&path=a.html",
    "/view/runs/id/preview?kind=html&path=a.svg",
    "/view/other/runs/id/preview?kind=html&path=a.html",
  ])
    assert.equal(parseHtmlPreviewURL(href, origin), null);
});

test("HTML attachments use their own filename and download identity", () => {
  const endpoint = "/api/attachments/upload/preview";
  const title = "Report #1.html";
  const src = chatPreviewURL(endpoint, "html", title);
  assert.deepEqual(parseHtmlPreviewURL(htmlViewerURL(src), origin), {
    src,
    title,
  });
  assert.equal(
    parseHtmlPreviewURL(
      chatPreviewURL(endpoint, "html", "/work/report.html"),
      origin,
    ),
    null,
  );
  assert.equal(
    parseHtmlPreviewURL(
      chatPreviewURL(endpoint, "visualization", title),
      origin,
    ),
    null,
  );
});

test("Codex preview URLs keep the file path separate from its fragment", () => {
  for (const href of [
    "file:///work/design%20%231.svg#diagram",
    "sandbox:/work/design%20%231.svg#diagram",
    "/work/design%20%231.svg#diagram",
  ]) {
    const target = chatFileTarget(href, origin)!;
    const url = new URL(
      chatPreviewURL(
        "/api/runs/1/preview",
        "image",
        target.path,
        target.fragment,
      ),
      origin,
    );
    assert.equal(url.searchParams.get("path"), "/work/design #1.svg");
    assert.equal(url.hash, "#diagram");
  }
  assert.equal(
    chatFileTarget("file:///C:/Work/diagram.png", origin)?.path,
    "C:/Work/diagram.png",
  );
  for (const href of [
    "file://other/work/a.png",
    "sandbox://other/work/a.html",
    "https://example.com/design.png",
    "../bad%ZZ.svg",
    "#here",
  ]) {
    assert.equal(chatFileTarget(href, origin), null);
  }
});

test("local HTML needs a preview scope; pasted preview links keep their own", () => {
  const endpoint = "/api/runs/1/preview";
  assert.equal(
    chatHtmlPreview("https://other.test/report.html", endpoint, origin),
    null,
  );
  assert.equal(chatHtmlPreview("report.html", undefined, origin), null);
  const src = chatPreviewURL(endpoint, "html", "report #1.html", "#notes");
  const expected = { src, title: "report #1.html" };
  assert.deepEqual(
    chatHtmlPreview("report%20%231.html#notes", endpoint, origin),
    expected,
  );
  assert.deepEqual(chatHtmlPreview(origin + src, undefined, origin), expected);
});

test("line references into HTML still resolve to an editor location", () => {
  assert.equal(
    chatHtmlPreview("report.html:12:3", "/api/runs/1/preview", origin),
    null,
  );
  assert.equal(
    chatHtmlPreview("report.html#L12-L20", "/api/runs/1/preview", origin),
    null,
  );
  const root = { id: "root", path: "/work" };
  assert.deepEqual(
    resolveChatFileLink(
      "report.html:12:3",
      { roots: [root], primaryRootId: root.id },
      [root],
      origin,
    ),
    {
      root,
      path: "report.html",
      location: { line: 12, column: 3, endColumn: 3 },
    },
  );
  assert.deepEqual(
    chatFileTarget("file:///work/src/App.tsx#L731-L777", origin),
    {
      path: "/work/src/App.tsx",
      fragment: "",
      location: { line: 731, column: 1, endColumn: 1 },
    },
  );
  assert.deepEqual(chatFileTarget("/work/src/App.tsx#L12C4-L15C8", origin), {
    path: "/work/src/App.tsx",
    fragment: "",
    location: { line: 12, column: 4, endColumn: 4 },
  });
});

test("resolveChatFile distinguishes workspace files from read-only host files", () => {
  const root = { id: "root", path: "/work/lever" };
  const scope = { roots: [root], primaryRootId: root.id };

  assert.deepEqual(
    resolveChatFile(
      "file:///work/lever/web/src/App.tsx#L10-L20",
      scope,
      [root],
      origin,
    ),
    {
      host: false,
      file: {
        root,
        path: "web/src/App.tsx",
        location: { line: 10, column: 1, endColumn: 1 },
      },
    },
  );

  const rootDir = resolveChatFile(
    "http://localhost:4789/work/lever",
    scope,
    [root],
    origin,
  );
  assert.deepEqual(rootDir, {
    host: false,
    file: {
      root,
      path: ".",
      location: undefined,
    },
  });
  assert.equal(selectionTitle(rootDir!.file), "lever");
  assert.equal(absoluteFilePath(rootDir!.file), "/work/lever");

  const brainPath =
    "file:///fixtures/.gemini/antigravity-cli/brain/abc/design.md";
  const brain = resolveChatFile(brainPath, scope, [root], origin);
  assert.deepEqual(brain, {
    host: true,
    file: {
      root: { id: "host", path: "/fixtures/.gemini/antigravity-cli/brain/abc" },
      path: "design.md",
    },
  });
  assert.equal(
    absoluteFilePath(brain!.file),
    "/fixtures/.gemini/antigravity-cli/brain/abc/design.md",
  );
  assert.equal(resolveChatFileLink(brainPath, scope, [root], origin), null);

  const plan = resolveChatFile(
    "~/.claude/plans/spec.md",
    scope,
    [root],
    origin,
  );
  assert.deepEqual(plan, {
    host: true,
    file: {
      root: { id: "host", path: "~/.claude/plans" },
      path: "spec.md",
    },
  });
  assert.equal(absoluteFilePath(plan!.file), "~/.claude/plans/spec.md");
  assert.equal(
    resolveChatFile("~/../secret.md", scope, [root], origin),
    null,
  );

  const win = resolveChatFile("file:///C:/fixtures/plan.md", scope, [root], origin);
  assert.deepEqual(win, {
    host: true,
    file: {
      root: { id: "host", path: "C:/fixtures" },
      path: "plan.md",
    },
  });
  assert.equal(absoluteFilePath(win!.file), "C:/fixtures/plan.md");

  const winRoot = hostFileSelection("C:/plan.md");
  assert.deepEqual(winRoot, {
    root: { id: "host", path: "C:/" },
    path: "plan.md",
  });
  assert.equal(absoluteFilePath(winRoot!), "C:/plan.md");

  const unixRoot = hostFileSelection("/notes.md");
  assert.deepEqual(unixRoot, {
    root: { id: "host", path: "/" },
    path: "notes.md",
  });
  assert.equal(absoluteFilePath(unixRoot!), "/notes.md");

  for (const invalid of ["/", "~", "C:/", "//server/share/a.md", "relative.md"]) {
    assert.equal(hostFileSelection(invalid), null);
  }

  assert.deepEqual(
    resolveChatFile("README.md", undefined, [], origin, "/work/repo"),
    {
      host: true,
      file: {
        root: { id: "host", path: "/work/repo" },
        path: "README.md",
      },
    },
  );
});

const element = (
  tagName: string,
  children: HtmlPreviewNode[] = [],
  properties?: Record<string, unknown>,
): HtmlPreviewNode => ({
  type: "element",
  tagName,
  properties,
  children,
});

const linkNode = (href: string): HtmlPreviewNode =>
  element("a", [{ type: "text" }], { href });

test("findBlockHtmlPreview finds inline HTML links inside paragraphs, lists, headings, tables, and stops at nested preview blocks", () => {
  const endpoint = "/api/runs/1/preview";
  const singleRow = {
    src: chatPreviewURL(
      endpoint,
      "html",
      "output/agent-sidebar-variants/single-row.html",
    ),
    title: "single-row.html",
  };
  const nestedRow = {
    src: chatPreviewURL(endpoint, "html", "output/nested.html"),
    title: "nested.html",
  };

  assert.deepEqual(
    findBlockHtmlPreview(
      element("li", [
        { type: "text" },
        linkNode("output/agent-sidebar-variants/single-row.html"),
      ]),
      endpoint,
      origin,
    ),
    singleRow,
  );

  assert.deepEqual(
    findBlockHtmlPreview(
      element("p", [
        element("strong", [
          element("em", [
            linkNode("output/agent-sidebar-variants/single-row.html"),
          ]),
        ]),
      ]),
      endpoint,
      origin,
    ),
    singleRow,
  );

  assert.deepEqual(
    findBlockHtmlPreview(
      element("h3", [
        { type: "text" },
        linkNode("output/agent-sidebar-variants/single-row.html"),
      ]),
      endpoint,
      origin,
    ),
    singleRow,
  );

  assert.deepEqual(
    findBlockHtmlPreview(
      element("table", [
        element("tbody", [
          element("tr", [
            element("td", [
              linkNode("https://example.test/ignored.html"),
              linkNode("output/agent-sidebar-variants/single-row.html"),
            ]),
          ]),
        ]),
      ]),
      endpoint,
      origin,
    ),
    singleRow,
  );

  // Loose list items and nested lists delegate ownership to their inner blocks.
  assert.equal(
    findBlockHtmlPreview(
      element("li", [
        element("p", [linkNode("output/nested.html")]),
      ]),
      endpoint,
      origin,
    ),
    null,
  );
  assert.equal(
    findBlockHtmlPreview(
      element("li", [
        { type: "text" },
        element("ul", [element("li", [linkNode("output/nested.html")])]),
      ]),
      endpoint,
      origin,
    ),
    null,
  );
  assert.deepEqual(
    findBlockHtmlPreview(
      element("li", [
        linkNode("output/agent-sidebar-variants/single-row.html"),
        element("ul", [element("li", [linkNode("output/nested.html")])]),
      ]),
      endpoint,
      origin,
    ),
    singleRow,
  );
  assert.equal(
    findBlockHtmlPreview(
      element("blockquote", [element("p", [linkNode("output/nested.html")])]),
      endpoint,
      origin,
    ),
    null,
  );
  assert.deepEqual(
    findBlockHtmlPreview(
      element("blockquote", [linkNode("output/nested.html")]),
      endpoint,
      origin,
    ),
    nestedRow,
  );
  assert.equal(
    findBlockHtmlPreview(
      element("li", [
        linkNode("https://example.test/foreign.html"),
        linkNode("report.html:12:3"),
        linkNode("notes.md"),
      ]),
      endpoint,
      origin,
    ),
    null,
  );

  // excludeFragment skips section-jump anchor links when picking default previews.
  assert.deepEqual(
    findBlockHtmlPreview(
      element("p", [linkNode("output/nested.html#notes")]),
      endpoint,
      origin,
    ),
    {
      src: chatPreviewURL(endpoint, "html", "output/nested.html", "#notes"),
      title: "nested.html",
    },
  );
  assert.equal(
    findBlockHtmlPreview(
      element("p", [linkNode("output/nested.html#notes")]),
      endpoint,
      origin,
      { excludeFragment: true },
    ),
    null,
  );
  assert.deepEqual(
    findBlockHtmlPreview(
      element("p", [
        linkNode("output/nested.html#notes"),
        linkNode("output/agent-sidebar-variants/single-row.html"),
      ]),
      endpoint,
      origin,
      { excludeFragment: true },
    ),
    singleRow,
  );
});

test("findStandaloneHtmlPreview distinguishes bare/formatted HTML links from prose or multi-link blocks", () => {
  const endpoint = "/api/runs/1/preview";
  const expected = {
    src: chatPreviewURL(endpoint, "html", "option-2-living-atlas.html"),
    title: "option-2-living-atlas.html",
  };

  assert.deepEqual(
    findStandaloneHtmlPreview(
      element("p", [linkNode("option-2-living-atlas.html")]),
      endpoint,
      origin,
    ),
    expected,
  );

  assert.deepEqual(
    findStandaloneHtmlPreview(
      element("p", [
        { type: "text", value: "  " },
        element("strong", [
          element("em", [linkNode("option-2-living-atlas.html")]),
        ]),
        { type: "text", value: "\n" },
      ]),
      endpoint,
      origin,
    ),
    expected,
  );

  assert.equal(
    findStandaloneHtmlPreview(
      element("p", [
        { type: "text", value: "请查看 " },
        linkNode("option-2-living-atlas.html"),
      ]),
      endpoint,
      origin,
    ),
    null,
  );

  assert.equal(
    findStandaloneHtmlPreview(
      element("p", [
        linkNode("option-2-living-atlas.html"),
        { type: "text", value: " " },
        linkNode("other.html"),
      ]),
      endpoint,
      origin,
    ),
    null,
  );

  assert.equal(
    findStandaloneHtmlPreview(
      element("p", [linkNode("https://example.test/foreign.html")]),
      endpoint,
      origin,
    ),
    null,
  );
});

test("htmlPreviewTitle includes the parent folder for index.html files only when meaningful", () => {
  assert.equal(
    htmlPreviewTitle("git-status-panel/index.html"),
    "git-status-panel/index.html",
  );
  assert.equal(
    htmlPreviewTitle("/work/docs/topic-composer-toggle/index.html"),
    "topic-composer-toggle/index.html",
  );
  assert.equal(htmlPreviewTitle("C:\\work\\demo\\INDEX.HTM"), "demo/INDEX.HTM");
  assert.equal(htmlPreviewTitle("index.html"), "index.html");
  assert.equal(htmlPreviewTitle("/index.html"), "index.html");
  assert.equal(htmlPreviewTitle("./index.html"), "index.html");
  assert.equal(htmlPreviewTitle("../index.html"), "index.html");
  assert.equal(htmlPreviewTitle("C:/index.html"), "index.html");
  assert.equal(htmlPreviewTitle("docs/mockups/option-1.html"), "option-1.html");

  const endpoint = "/api/runs/1/preview";
  assert.equal(
    chatHtmlPreview("topic-composer-toggle/index.html", endpoint, origin)
      ?.title,
    "topic-composer-toggle/index.html",
  );
  assert.equal(
    parseHtmlPreviewURL(
      chatPreviewURL(endpoint, "html", "git-status-panel/index.html"),
      origin,
    )?.title,
    "git-status-panel/index.html",
  );
});

test("disambiguateHtmlPreviews deduplicates by src and expands colliding sibling titles", () => {
  const endpoint = "/api/runs/1/preview";
  const v1 = chatHtmlPreview("v1/report.html", endpoint, origin)!;
  const v2 = chatHtmlPreview("v2/report.html", endpoint, origin)!;
  const other = chatHtmlPreview("summary.html", endpoint, origin)!;
  assert.deepEqual(disambiguateHtmlPreviews([v1, v1, v2, other]), [
    { ...v1, title: "v1/report.html" },
    { ...v2, title: "v2/report.html" },
    other,
  ]);

  // Nested index.html files with the same immediate parent expand to a deeper segment.
  const nestedA = chatHtmlPreview("a/app/index.html", endpoint, origin)!;
  const nestedB = chatHtmlPreview("b/app/index.html", endpoint, origin)!;
  assert.deepEqual(disambiguateHtmlPreviews([nestedA, nestedB]), [
    { ...nestedA, title: "a/app/index.html" },
    { ...nestedB, title: "b/app/index.html" },
  ]);

  // Same file referenced with a fragment or relative + absolute suffix stays simple.
  const rel = chatHtmlPreview("Preview%20%231.html", endpoint, origin)!;
  const abs = chatHtmlPreview(
    "/work/scope/Preview%20%231.html",
    endpoint,
    origin,
  )!;
  const hash = chatHtmlPreview(
    "/work/scope/Preview%20%231.html#notes",
    endpoint,
    origin,
  )!;
  assert.deepEqual(disambiguateHtmlPreviews([rel, abs, hash]), [
    rel,
    abs,
    hash,
  ]);
});

test("parseHtmlPreviewURL accepts node prefixes and visualization endpoints", () => {
  for (const endpoint of [
    "/api/nodes/node-1/runs/run-1/preview",
    "/api/nodes/node-1/shared-conversations/claude/conv-1/preview",
  ]) {
    const src = chatPreviewURL(endpoint, "html", "prototypes/index.html", "#top");
    const viewer = htmlViewerURL(src);
    assert.equal(viewer.startsWith("/view/"), true);
    for (const href of [src, origin + src, viewer, origin + viewer]) {
      assert.deepEqual(parseHtmlPreviewURL(href, origin), {
        src,
        title: "prototypes/index.html",
      });
    }
  }

  // Node-scoped attachment preview keeps basename restriction.
  const attSrc = chatPreviewURL(
    "/api/nodes/node-1/attachments/att-1/preview",
    "html",
    "mockup.html",
  );
  assert.deepEqual(parseHtmlPreviewURL(htmlViewerURL(attSrc), origin), {
    src: attSrc,
    title: "mockup.html",
  });
  assert.equal(
    parseHtmlPreviewURL(
      "/view/nodes/node-1/attachments/att-1/preview?kind=html&path=sub/mockup.html",
      origin,
    ),
    null,
  );

  // Standalone visualization URLs (local and node-scoped).
  for (const base of [
    "/api/visualizations",
    "/api/nodes/node-1/visualizations",
  ]) {
    const src = `${base}?path=chart.html&run=run-1#sec`;
    const viewer = htmlViewerURL(src);
    assert.deepEqual(parseHtmlPreviewURL(viewer, origin), {
      src,
      title: "chart.html",
    });
  }

  // Invalid visualization or retired space prefix variants are rejected.
  for (const href of [
    "/view/nodes/node-1/visualizations?kind=html&path=chart.html",
    "/view/nodes/node-1/visualizations?path=chart.png",
    "/view/spaces/space-1/runs/run-1/preview?kind=html&path=a.html",
    "/view/spaces/space-1/nodes/node-1/runs/run-1/preview?kind=html&path=a.html",
    "/view/spaces/space-1/nodes/node-1/visualizations?path=chart.html",
  ]) {
    assert.equal(parseHtmlPreviewURL(href, origin), null);
  }
});
