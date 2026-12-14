import assert from "node:assert/strict";
import { test } from "node:test";
import type { JSONContent } from "@tiptap/core";
import { serializePrompt } from "../src/features/chat/prompt.ts";
import {
  clampToolbarX,
  formatTableRowsAsLines,
  plainTextQuoteBlocks,
  resolveSelectionToolbarActions,
  sanitizePromptBlockquoteBlocks,
  wrapAsReplyQuote,
} from "../src/features/chat/selectionQuote.ts";

test("wrapAsReplyQuote builds blockquote plus trailing empty paragraph and serializes cleanly", () => {
  const content = wrapAsReplyQuote(
    [
      {
        type: "paragraph",
        content: [
          { type: "text", text: "Hello " },
          { type: "text", text: "world", marks: [{ type: "bold" }] },
        ],
      },
    ],
    "Hello world",
  );
  assert.equal(content.length, 2);
  assert.equal(content[0].type, "blockquote");
  assert.deepEqual(content[1], { type: "paragraph" });

  const serialized = serializePrompt({
    type: "doc",
    content: [
      content[0],
      { type: "paragraph", content: [{ type: "text", text: "请展开说明" }] },
    ],
  });
  assert.equal(serialized.text, "> Hello **world**\n\n请展开说明");
});

test("sanitizePromptBlockquoteBlocks unwraps nested blockquotes and strips task attrs", () => {
  const blocks: JSONContent[] = [
    {
      type: "blockquote",
      content: [
        {
          type: "paragraph",
          attrs: { isTask: true, taskId: "t-1", done: false },
          content: [{ type: "text", text: "Nested quote item" }],
        },
      ],
    },
    {
      type: "codeBlock",
      attrs: { language: "ts" },
      content: [{ type: "text", text: "const x = 1;" }],
    },
  ];
  const safe = sanitizePromptBlockquoteBlocks(blocks, "fallback");
  assert.deepEqual(
    safe.map((node) => node.type),
    ["paragraph", "codeBlock"],
  );
  assert.equal(safe[0].attrs, undefined);

  const serialized = serializePrompt({
    type: "doc",
    content: wrapAsReplyQuote(safe, "fallback"),
  });
  assert.equal(
    serialized.text.trim(),
    "> Nested quote item\n>\n> ```ts\n> const x = 1;\n> ```",
  );
});

test("sanitizePromptBlockquoteBlocks falls back safely when unsupported note nodes are passed", () => {
  const safe = sanitizePromptBlockquoteBlocks(
    [{ type: "table", content: [] }],
    "Cell A | Cell B\nRow 2A | Row 2B",
  );
  assert.deepEqual(safe, plainTextQuoteBlocks("Cell A | Cell B\nRow 2A | Row 2B"));
  const serialized = serializePrompt({
    type: "doc",
    content: [{ type: "blockquote", content: safe }],
  });
  assert.equal(
    serialized.text,
    "> Cell A | Cell B  \n> Row 2A | Row 2B",
  );
});

test("wrapAsReplyQuote returns empty array for blank content", () => {
  assert.deepEqual(wrapAsReplyQuote([], "   \n  "), []);
});

test("formatTableRowsAsLines formats header and body rows as GFM table lines", () => {
  const lines = formatTableRowsAsLines([
    { cells: ["生命周期阶段", "高频、高价值 Goal", "Agent 干什么"], isHeader: true },
    {
      cells: ["1. 需求与反馈", "跨渠道反馈聚类与去重", "把一周内零散吐槽\n聚成根因"],
      isHeader: false,
    },
    {
      cells: ["", "A | B 合并"],
      isHeader: false,
    },
  ]);
  assert.deepEqual(lines, [
    "| 生命周期阶段 | 高频、高价值 Goal | Agent 干什么 |",
    "| --- | --- | --- |",
    "| 1. 需求与反馈 | 跨渠道反馈聚类与去重 | 把一周内零散吐槽 聚成根因 |",
    "|  | A \\| B 合并 |  |",
  ]);
});

test("formatTableRowsAsLines keeps single-cell and empty-spill selections free of pipes", () => {
  assert.deepEqual(
    formatTableRowsAsLines([{ cells: ["跨渠道反馈聚类与去重"], isHeader: false }]),
    ["跨渠道反馈聚类与去重"],
  );
  assert.deepEqual(
    formatTableRowsAsLines([
      { cells: ["A | B", "   "], isHeader: false },
      { cells: ["", ""], isHeader: false },
    ]),
    ["A | B"],
  );
});

test("formatTableRowsAsLines formats body-only multi-row table selections without synthetic header divider", () => {
  const lines = formatTableRowsAsLines([
    { cells: ["PR 腐化与 CI 卡点收口", "GitHub PRs"], isHeader: false },
    { cells: ["安全漏洞守护", "Dependabot"], isHeader: false },
  ]);
  assert.deepEqual(lines, [
    "| PR 腐化与 CI 卡点收口 | GitHub PRs |",
    "| 安全漏洞守护 | Dependabot |",
  ]);
});

test("resolveSelectionToolbarActions gates quote and note actions independently", () => {
  assert.deepEqual(
    resolveSelectionToolbarActions({
      hasClipTarget: true,
      canWriteNotes: true,
      hasComposerTarget: true,
      canReply: true,
    }),
    { canQuote: true, canClip: true },
  );
  assert.deepEqual(
    resolveSelectionToolbarActions({
      hasClipTarget: true,
      canWriteNotes: true,
      hasComposerTarget: false,
      canReply: true,
    }),
    { canQuote: false, canClip: true },
  );
  assert.deepEqual(
    resolveSelectionToolbarActions({
      hasClipTarget: true,
      canWriteNotes: false,
      hasComposerTarget: true,
      canReply: true,
    }),
    { canQuote: true, canClip: false },
  );
  assert.deepEqual(
    resolveSelectionToolbarActions({
      hasClipTarget: false,
      canWriteNotes: true,
      hasComposerTarget: true,
      canReply: true,
    }),
    { canQuote: true, canClip: false },
  );
  assert.deepEqual(
    resolveSelectionToolbarActions({
      hasClipTarget: true,
      canWriteNotes: false,
      hasComposerTarget: false,
      canReply: true,
    }),
    { canQuote: false, canClip: false },
  );
});

test("clampToolbarX keeps toolbar inside viewport bounds", () => {
  assert.equal(clampToolbarX(500, 140, 1000, 12), 500);
  assert.equal(clampToolbarX(40, 140, 1000, 12), 152);
  assert.equal(clampToolbarX(980, 140, 1000, 12), 848);
  assert.equal(clampToolbarX(40, 200, 300, 12), 150);
});
