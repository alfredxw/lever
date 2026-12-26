import assert from "node:assert/strict";
import { test } from "node:test";
import {
  buildNoteInputDraftBlocks,
  findDraftSectionForTopBlockIndex,
  noteBlocksToComposerContent,
  parseNoteInputDrafts,
  parseNoteInputDraftsFromMarkdown,
  prependDraftEntryToDoc,
  removeDraftEntryFromDoc,
  sortNoteInputDrafts,
} from "../src/features/tasks/noteInputDrafts.ts";
import {
  markdownToNoteDoc,
  noteDocToMarkdown,
} from "../src/features/tasks/noteMarkdownCodec.ts";
import { messagePrompt, serializePrompt } from "../src/features/chat/prompt.ts";

test("noteInputDrafts round-trips rich markdown, references, quotes, and horizontal rules", () => {
  const sessionId = "11111111-1111-4111-8111-111111111111";
  const noteId = "22222222-2222-4222-8222-222222222222";
  const agentId = "agent_1";
  const promptDoc = {
    type: "doc",
    content: [
      {
        type: "paragraph",
        content: [
          { type: "text", text: "Refactor " },
          {
            type: "reference",
            attrs: {
              reference: {
                kind: "file",
                name: "src/auth.ts",
                path: "/repo/src/auth.ts",
              },
            },
          },
          { type: "text", text: " with " },
          {
            type: "reference",
            attrs: {
              reference: {
                kind: "note",
                id: noteId,
                name: "Auth Spec",
                path: "",
              },
            },
          },
          { type: "text", text: " and " },
          {
            type: "reference",
            attrs: {
              reference: {
                kind: "agent",
                id: agentId,
                name: "Reviewer",
                path: "",
              },
            },
          },
        ],
      },
      { type: "horizontalRule" },
      {
        type: "codeBlock",
        attrs: { language: "ts" },
        content: [{ type: "text", text: "retry({ max: 3 });" }],
      },
    ],
  };

  const entryBlocks = buildNoteInputDraftBlocks({
    content: promptDoc,
    quote: {
      runId: "33333333-3333-4333-8333-333333333333",
      role: "assistant",
      text: "Check token refresh race condition.",
    },
    origin: {
      conversation: {
        id: sessionId,
        chatId: "chat_1",
        kind: "topic",
        label: "Auth Refactor",
        agentId,
      },
      date: new Date(2026, 11, 26, 18, 20),
    },
  });

  const md = noteDocToMarkdown(prependDraftEntryToDoc({ type: "doc", content: [] }, entryBlocks));
  // Prompt's inner horizontalRule must NOT split the saved draft into two entries.
  const parsed = parseNoteInputDraftsFromMarkdown(md);
  assert.equal(parsed.length, 1);
  assert.equal(parsed[0]!.sessionId, sessionId);
  assert.equal(parsed[0]!.sessionLabel, "Auth Refactor");
  assert.equal(parsed[0]!.timestampLabel, "2026-12-26 18:20");

  // Recall into a composer where agent_1 is NOT an allowed collaborator degrades
  // @Reviewer safely to plain text while preserving the note reference chip.
  const recalledWithoutAgent = noteBlocksToComposerContent(parsed[0]!.bodyBlocks);
  const serialized = serializePrompt({ type: "doc", content: recalledWithoutAgent });
  assert.ok(serialized.text.includes("Check token refresh race condition."));
  assert.ok(serialized.text.includes("@src/auth.ts"));
  assert.ok(serialized.text.includes("@Auth Spec"));
  assert.ok(serialized.text.includes("@Reviewer"));
  assert.ok(serialized.text.includes("retry({ max: 3 });"));
  assert.deepEqual(
    serialized.references.map((r) => `${r.kind}:${r.id}`),
    [`note:${noteId}`],
  );

  // Recall where agent_1 IS an allowed collaborator restores the agent reference.
  const recalledWithAgent = noteBlocksToComposerContent(parsed[0]!.bodyBlocks, {
    allowedAgentIds: new Set([agentId]),
  });
  const serializedWithAgent = serializePrompt({
    type: "doc",
    content: recalledWithAgent,
  });
  assert.deepEqual(
    serializedWithAgent.references.map((r) => `${r.kind}:${r.id}`),
    [`note:${noteId}`, `agent:${agentId}`],
  );
});

test("noteInputDrafts prepends, parses handwritten sections, removes cleanly, and respects modified fingerprints", () => {
  const s1 = "11111111-1111-4111-8111-111111111111";
  const s2 = "22222222-2222-4222-8222-222222222222";

  const first = buildNoteInputDraftBlocks({
    content: messagePrompt("First deferred idea"),
    origin: {
      conversation: {
        id: s1,
        chatId: "c1",
        kind: "topic",
        label: "Topic One",
        agentId: "a1",
      },
      date: new Date(2026, 11, 25, 10, 0),
    },
  });
  const second = buildNoteInputDraftBlocks({
    content: messagePrompt("Second urgent idea"),
    origin: {
      conversation: {
        id: s2,
        chatId: "c2",
        kind: "chat",
        label: "Main Chat",
        agentId: "a2",
      },
      date: new Date(2026, 11, 26, 9, 30),
    },
  });

  // Start with a handwritten draft inside the note.
  let doc = markdownToNoteDoc("Handwritten reminder from Obsidian");
  doc = markdownToNoteDoc(noteDocToMarkdown(prependDraftEntryToDoc(doc, first)));
  doc = markdownToNoteDoc(noteDocToMarkdown(prependDraftEntryToDoc(doc, second)));

  const parsed = parseNoteInputDrafts(doc);
  assert.equal(parsed.length, 3);
  assert.equal(parsed[0]!.preview, "Second urgent idea");
  assert.equal(parsed[1]!.preview, "First deferred idea");
  assert.equal(parsed[2]!.preview, "Handwritten reminder from Obsidian");

  // Context-aware sorting prioritizes current session, then current agent, then recency.
  const sorted = sortNoteInputDrafts(parsed, {
    sessionId: s1,
    agentId: "a2",
    sessionAgentIds: new Map([
      [s1, "a1"],
      [s2, "a2"],
    ]),
  });
  assert.deepEqual(
    sorted.map((item) => item.preview),
    [
      "First deferred idea",
      "Second urgent idea",
      "Handwritten reminder from Obsidian",
    ],
  );

  // Removing middle entry also removes its adjacent divider without leaving stray ---.
  const removedMiddle = removeDraftEntryFromDoc(doc, parsed[1]!.rawBlocks);
  assert.equal(removedMiddle.removed, true);
  const afterMiddle = parseNoteInputDraftsFromMarkdown(
    noteDocToMarkdown(removedMiddle.doc),
  );
  assert.deepEqual(
    afterMiddle.map((item) => item.preview),
    ["Second urgent idea", "Handwritten reminder from Obsidian"],
  );

  // If the user edited an entry in Notes after recall, consume-on-send stays conservative.
  const editedDoc = markdownToNoteDoc(
    noteDocToMarkdown(removedMiddle.doc).replace(
      "Second urgent idea",
      "Second urgent idea (refined)",
    ),
  );
  const conservative = removeDraftEntryFromDoc(editedDoc, second);
  assert.equal(conservative.removed, false);

  // Removing the last entry leaves a clean empty paragraph.
  const onlyOne = markdownToNoteDoc(noteDocToMarkdown(prependDraftEntryToDoc({ type: "doc", content: [] }, first)));
  const emptied = removeDraftEntryFromDoc(onlyOne, first);
  assert.equal(emptied.removed, true);
  assert.equal(parseNoteInputDrafts(emptied.doc).length, 0);
});

test("findDraftSectionForTopBlockIndex resolves the full multi-block draft section", () => {
  const s1 = "11111111-1111-4111-8111-111111111111";
  const multi = buildNoteInputDraftBlocks({
    content: messagePrompt("Line one\n\nLine two"),
    origin: {
      conversation: {
        id: s1,
        chatId: "c1",
        kind: "topic",
        label: "Multi",
        agentId: "a1",
      },
      date: new Date(2026, 11, 26, 18, 0),
    },
  });
  const second = buildNoteInputDraftBlocks({
    content: messagePrompt("Another draft"),
    origin: { date: new Date(2026, 11, 26, 17, 0) },
  });
  let doc = prependDraftEntryToDoc({ type: "doc", content: [] }, second);
  doc = markdownToNoteDoc(noteDocToMarkdown(prependDraftEntryToDoc(doc, multi)));

  // Top blocks: [0: Line one, 1: Line two, 2: footer, 3: hr, 4: Another draft, 5: footer]
  const sectionFromSecondLine = findDraftSectionForTopBlockIndex(doc, 1);
  assert.ok(sectionFromSecondLine);
  assert.equal(sectionFromSecondLine.bodyBlocks.length, 2);
  assert.equal(sectionFromSecondLine.sessionId, s1);

  assert.equal(findDraftSectionForTopBlockIndex(doc, 3), null);

  const secondSection = findDraftSectionForTopBlockIndex(doc, 4);
  assert.ok(secondSection);
  assert.equal(secondSection.preview, "Another draft");
});
