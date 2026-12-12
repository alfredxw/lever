import assert from "node:assert/strict";
import { describe, it } from "node:test";
import {
  formatImageAltLayout,
  markdownToNoteDoc,
  noteDocToMarkdown,
  parseImageAltLayout,
  parseMarkdownFragment,
} from "../src/features/tasks/noteMarkdownCodec.ts";

const hashA = "a".repeat(64);
const hashB = "b".repeat(64);
const taskUUID = "11111111-2222-4333-8444-555555555555";
const noteUUID = "22222222-3333-4444-8555-666666666666";
const sessionUUID = "33333333-4444-4555-8666-777777777777";
const runUUID = "44444444-5555-4666-8777-888888888888";

function assertIdempotent(md: string) {
  const doc1 = markdownToNoteDoc(md);
  const out1 = noteDocToMarkdown(doc1);
  const doc2 = markdownToNoteDoc(out1);
  const out2 = noteDocToMarkdown(doc2);
  assert.equal(out2, out1, "second round-trip must be byte-identical");
  assert.deepEqual(doc2, doc1, "AST must stabilize after first round-trip");
  return { doc: doc1, md: out1 };
}

describe("noteMarkdownCodec", () => {
  it("parses and formats Obsidian-style image alt layout", () => {
    assert.deepEqual(parseImageAltLayout("photo.png"), {
      name: "photo.png",
      width: null,
      align: "left",
    });
    assert.deepEqual(parseImageAltLayout("photo.png|480"), {
      name: "photo.png",
      width: 480,
      align: "left",
    });
    assert.deepEqual(parseImageAltLayout("photo.png|480|center"), {
      name: "photo.png",
      width: 480,
      align: "center",
    });
    assert.deepEqual(parseImageAltLayout("photo.png|right"), {
      name: "photo.png",
      width: null,
      align: "right",
    });

    assert.equal(formatImageAltLayout("photo.png", null, "left"), "photo.png");
    assert.equal(formatImageAltLayout("photo.png", 480, "left"), "photo.png|480");
    assert.equal(
      formatImageAltLayout("photo.png", 480, "center"),
      "photo.png|480|center",
    );
    assert.equal(
      formatImageAltLayout("photo.png", null, "right"),
      "photo.png|right",
    );
  });

  it("handles empty markdown cleanly", () => {
    const doc = markdownToNoteDoc("");
    assert.deepEqual(doc, { type: "doc", content: [{ type: "paragraph" }] });
    assert.equal(noteDocToMarkdown(doc), "");
  });

  it("preserves single tilde without parsing strikethrough", () => {
    const { md, doc } = assertIdempotent("Price range 10~20 and iCloud~md~obsidian, plus ~~deleted~~.");
    assert.ok(md.includes("10~20"));
    assert.ok(md.includes("iCloud~md~obsidian"));
    assert.ok(md.includes("~~deleted~~"));
    const para = doc.content?.[0];
    assert.equal(para?.type, "paragraph");
    const hasStrikeOnRange = para?.content?.some(
      (n) =>
        n.text?.includes("10~20") &&
        n.marks?.some((m) => m.type === "strike"),
    );
    assert.equal(hasStrikeOnRange, false);
  });

  it("round-trips untracked GFM tasks cleanly without comment pollution", () => {
    const source = "- [ ] Buy milk\n- [x] Ship release";
    const { doc, md } = assertIdempotent(source);
    assert.equal(md, source);
    const items = doc.content?.[0]?.content ?? [];
    assert.equal(items[0]?.content?.[0]?.attrs?.isTask, true);
    assert.equal(items[0]?.content?.[0]?.attrs?.done, false);
    assert.equal(items[0]?.content?.[0]?.attrs?.taskId, undefined);
    assert.equal(items[1]?.content?.[0]?.attrs?.done, true);
  });

  it("round-trips tracked tasks with lever:task HTML comments and nested subtasks", () => {
    const source = [
      `- [ ] Parent task <!-- lever:task=${taskUUID} -->`,
      `  - [x] Child checkbox`,
      `  - Regular note`,
    ].join("\n");
    const { doc, md } = assertIdempotent(source);
    assert.ok(md.includes(`<!-- lever:task=${taskUUID} -->`));
    assert.ok(!md.includes(`  <!-- lever:task=${taskUUID} -->`));
    assert.ok(md.includes("- [x] Child checkbox"));
    const parentPara = doc.content?.[0]?.content?.[0]?.content?.[0];
    assert.equal(parentPara?.attrs?.taskId, taskUUID);
    assert.equal(parentPara?.attrs?.isTask, true);
    assert.equal(parentPara?.attrs?.done, false);
    assert.equal(parentPara?.content?.[0]?.text, "Parent task");
  });

  it("round-trips Drawnix whiteboard and asset images with width, align, and caption", () => {
    const source = [
      `![diagram.png|480|center](.assets/${hashA} "System overview")`,
      "",
      `[![Architecture](.assets/${hashA})](.assets/${hashB})`,
      "",
      `[spec.pdf](.assets/${hashB})`,
    ].join("\n");
    const { doc, md } = assertIdempotent(source);
    assert.equal(md, source);
    assert.equal(doc.content?.[0]?.type, "noteAsset");
    assert.deepEqual(doc.content?.[0]?.attrs, {
      path: `.assets/${hashA}`,
      name: "diagram.png",
      image: true,
      width: 480,
      align: "center",
      caption: "System overview",
    });
    assert.equal(doc.content?.[1]?.type, "noteWhiteboard");
    assert.deepEqual(doc.content?.[1]?.attrs, {
      engine: "drawnix",
      title: "Architecture",
      scenePath: `.assets/${hashB}`,
      previewPath: `.assets/${hashA}`,
    });
    assert.equal(doc.content?.[2]?.type, "noteAsset");
    assert.equal(doc.content?.[2]?.attrs?.image, false);
  });

  it("round-trips GFM/Obsidian alert callouts without escaping", () => {
    const source = [
      "> [!WARNING]",
      "> Watch out for breaking changes.",
      ">",
      "> Second paragraph inside warning.",
    ].join("\n");
    const { doc, md } = assertIdempotent(source);
    assert.equal(doc.content?.[0]?.type, "callout");
    assert.equal(doc.content?.[0]?.attrs?.kind, "warning");
    assert.equal(doc.content?.[0]?.content?.length, 2);
    assert.ok(md.startsWith("> [!WARNING]\n> Watch out"));
    assert.ok(!md.includes("\\[!WARNING]"));
  });

  it("round-trips GFM tables with column alignment and consecutive tables", () => {
    const source = [
      "| Name | Count | Status |",
      "| :--- | :---: | ---: |",
      "| Alpha | 12 | OK |",
      "",
      "| Key | Val |",
      "| --- | --- |",
      "| foo | bar |",
    ].join("\n");
    const { doc, md } = assertIdempotent(source);
    assert.equal(doc.content?.length, 2);
    assert.equal(doc.content?.[0]?.type, "table");
    assert.equal(doc.content?.[1]?.type, "table");
    const headerCells = doc.content?.[0]?.content?.[0]?.content ?? [];
    assert.equal(headerCells[0]?.attrs?.align, "left");
    assert.equal(headerCells[1]?.attrs?.align, "center");
    assert.equal(headerCells[2]?.attrs?.align, "right");
    assert.ok(md.includes(":---:"));
    assert.ok(md.includes("---:"));
  });

  it("round-trips inline code containing backticks and fenced code containing triple backticks", () => {
    const source = [
      "Use `` `foo` `` inline.",
      "",
      '````markdown title="Example" wrap',
      "```ts",
      "const x = 1;",
      "```",
      "````",
    ].join("\n");
    const { doc, md } = assertIdempotent(source);
    assert.ok(md.includes("`` `foo` ``"));
    assert.ok(md.includes('title="Example" wrap'));
    assert.equal(doc.content?.[1]?.type, "codeBlock");
    assert.equal(doc.content?.[1]?.attrs?.language, "markdown");
    assert.equal(doc.content?.[1]?.attrs?.caption, "Example");
    assert.equal(doc.content?.[1]?.attrs?.wrap, true);
  });

  it("round-trips Lever mentions, note links, and conversation links", () => {
    const source = `Ask [@Coder](lever-agent:agent-1) about [@Design](lever-note:${noteUUID}) and [@Topic A](lever-session:${sessionUUID}?run=${runUUID}&role=assistant).`;
    const { doc, md } = assertIdempotent(source);
    assert.equal(md, source);
    const inline = doc.content?.[0]?.content ?? [];
    assert.ok(
      inline.some(
        (n) =>
          n.type === "agentMention" &&
          n.attrs?.agentId === "agent-1" &&
          n.attrs?.label === "Coder",
      ),
    );
    assert.ok(
      inline.some(
        (n) =>
          n.type === "noteLink" &&
          n.attrs?.id === noteUUID &&
          n.attrs?.label === "Design",
      ),
    );
    assert.ok(
      inline.some(
        (n) =>
          n.type === "conversationLink" &&
          n.attrs?.id === sessionUUID &&
          n.attrs?.runId === runUUID &&
          n.attrs?.role === "assistant" &&
          n.attrs?.label === "Topic A",
      ),
    );
  });

  it("does not accumulate escape characters across repeated round-trips", () => {
    const source = "Special chars: *literal* and [brackets] and a_b_c and 1.2.3";
    const { md } = assertIdempotent(source);
    assert.ok(md.includes("a_b_c"));
  });

  it("rejects raw HTML tags in parseMarkdownFragment paste helper", () => {
    assert.equal(parseMarkdownFragment("<div>raw</div>"), null);
    assert.ok(parseMarkdownFragment("hello **world**"));
  });

  it("round-trips query URLs, literal double tildes, and table cell line breaks", () => {
    const queryLink = "[Search](https://example.com/?a=1&b=2) and R&D";
    const { md: md1 } = assertIdempotent(queryLink);
    assert.equal(md1, queryLink);

    const literalDoubleTilde = noteDocToMarkdown({
      type: "doc",
      content: [
        {
          type: "paragraph",
          content: [{ type: "text", text: "literal ~~text~~ and &amp;" }],
        },
      ],
    });
    const parsedBack = markdownToNoteDoc(literalDoubleTilde);
    assert.equal(
      parsedBack.content?.[0]?.content?.[0]?.text,
      "literal ~~text~~ and &amp;",
    );
    assert.equal(parsedBack.content?.[0]?.content?.[0]?.marks, undefined);

    const tableWithBr = [
      "| Col A | Col B |",
      "| --- | --- |",
      "| line1<br>line2 | single |",
    ].join("\n");
    const { doc: tableDoc, md: tableMd } = assertIdempotent(tableWithBr);
    assert.ok(tableMd.includes("line1<br>line2"));
    const firstDataCell = tableDoc.content?.[0]?.content?.[1]?.content?.[0];
    const hasHardBreak = firstDataCell?.content?.[0]?.content?.some(
      (n) => n.type === "hardBreak",
    );
    assert.equal(hasHardBreak, true);
  });

  it("coalesces standalone task paragraphs into a clean GFM task list", () => {
    const md = noteDocToMarkdown({
      type: "doc",
      content: [
        {
          type: "paragraph",
          attrs: { isTask: true, done: false },
          content: [{ type: "text", text: "First" }],
        },
        {
          type: "paragraph",
          attrs: { isTask: true, taskId: taskUUID, done: true },
          content: [{ type: "text", text: "Second" }],
        },
      ],
    });
    assert.equal(
      md,
      `- [ ] First\n- [x] Second <!-- lever:task=${taskUUID} -->`,
    );
  });

  it("resolves reference links and image references without dropping content", () => {
    const source = [
      "Read the [Architecture Spec][spec] and see ![Diagram][img].",
      "",
      "[spec]: https://example.com/spec \"Spec Title\"",
      "[img]: https://example.com/diagram.png \"Diagram\"",
      "[unused]: https://example.com/unused",
    ].join("\n");
    const { doc, md } = assertIdempotent(source);
    assert.ok(md.includes('[Architecture Spec](https://example.com/spec "Spec Title")'));
    assert.ok(md.includes('![Diagram](https://example.com/diagram.png "Diagram")'));
    assert.ok(md.includes("https://example.com/unused"));
    const firstPara = doc.content?.[0]?.content ?? [];
    assert.ok(
      firstPara.some(
        (n) =>
          n.text === "Architecture Spec" &&
          n.marks?.some(
            (m) => m.type === "link" && m.attrs?.href === "https://example.com/spec",
          ),
      ),
    );
    assert.ok(
      firstPara.some(
        (n) =>
          n.type === "markdownImage" &&
          n.attrs?.src === "https://example.com/diagram.png",
      ),
    );
  });

  it("preserves footnotes and standard HTML comments losslessly across round-trips", () => {
    const source = [
      "<!-- block author comment -->",
      "",
      "Statement with footnote[^1] and <!-- inline note --> text.",
      "",
      "[^1]: Footnote explanation with **emphasis**.",
    ].join("\n");
    const { md } = assertIdempotent(source);
    assert.ok(md.includes("<!-- block author comment -->"));
    assert.ok(!md.includes("\\<!-- block author comment -->"));
    assert.ok(md.includes("<!-- inline note -->"));
    assert.ok(!md.includes("\\<!-- inline note -->"));
    assert.ok(md.includes("[^1]"));
    assert.ok(md.includes("Footnote explanation with **emphasis**."));
  });
});
