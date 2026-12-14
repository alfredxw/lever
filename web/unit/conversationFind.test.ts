import assert from "node:assert/strict";
import { test } from "node:test";
import type { Run, SharedMessage, TopicSource } from "../src/api/types.gen.ts";
import {
  findTextOffsets,
  matchInlineRuns,
  pickBestQuoteOffset,
} from "../src/features/chat/conversationFindDom.ts";
import {
  countLocalRunMatches,
  countLocalSharedTurnMatches,
  countLocalTopicCardMatches,
  countLocalTopicSourceMatches,
  locateAnchorOccurrence,
  mergeFindHits,
  pickInitialFindIndex,
  resolveFindOccurrence,
  stepFindIndex,
  totalFindOccurrences,
} from "../src/features/chat/conversationFindModel.ts";

function makeRun(
  id: string,
  sequence: number,
  input: string,
  items: Run["items"] = [],
  overrides: Partial<Run> = {},
): Run {
  return {
    id,
    chatId: "chat-1",
    sessionId: "sess-1",
    agentId: "agent-1",
    sequence,
    status: "completed",
    input,
    attachments: [],
    items,
    createdAt: "2026-12-02T00:00:00Z",
    ...overrides,
  } as Run;
}

test("findTextOffsets handles case-insensitive ASCII, CJK, and non-overlapping matches", () => {
  assert.deepEqual(findTextOffsets("Alpha alpha ALPHA", "alpha"), [
    { start: 0, end: 5 },
    { start: 6, end: 11 },
    { start: 12, end: 17 },
  ]);
  assert.deepEqual(findTextOffsets("aaaa", "aa"), [
    { start: 0, end: 2 },
    { start: 2, end: 4 },
  ]);
  assert.deepEqual(findTextOffsets("会话内搜索：支持搜索中文", "搜索"), [
    { start: 3, end: 5 },
    { start: 8, end: 10 },
  ]);
});

test("matchInlineRuns matches across adjacent styled spans and collapses HTML whitespace", () => {
  const runs = [
    { text: "Hello  \n  ", preserveWhitespace: false },
    { text: "world", preserveWhitespace: false },
    { text: " again", preserveWhitespace: false },
  ];
  const matches = matchInlineRuns(runs, "hello world");
  assert.equal(matches.length, 1);
  assert.deepEqual(matches[0], {
    startRun: 0,
    startOffset: 0,
    endRun: 1,
    endOffset: 5,
  });
});

test("matchInlineRuns preserves exact spacing inside code/pre runs", () => {
  const runs = [
    { text: "const ", preserveWhitespace: true },
    { text: "foo", preserveWhitespace: true },
    { text: " = 1", preserveWhitespace: true },
  ];
  const matches = matchInlineRuns(runs, "const foo");
  assert.deepEqual(matches, [
    { startRun: 0, startOffset: 0, endRun: 1, endOffset: 3 },
  ]);
});

test("countLocalRunMatches skips collapsed pre-tool text and counts visible user + final text", () => {
  const run = makeRun("r1", 1, "check alpha", [
    { id: "t1", kind: "text", text: "hidden pre-tool alpha", status: "completed" },
    { id: "tool1", kind: "tool", title: "Read", text: "tool alpha", status: "completed" },
    { id: "t2", kind: "text", text: "final alpha answer", status: "completed" },
  ]);
  assert.equal(countLocalRunMatches(run, "alpha"), 2);
});

test("countLocalRunMatches retains earlier phase=final replies alongside terminal reply", () => {
  const run = makeRun("r2", 2, "check alpha", [
    { id: "c1", kind: "text", phase: "commentary", text: "hidden commentary alpha", status: "completed" },
    { id: "tool1", kind: "tool", title: "Read", text: "tool alpha", status: "completed" },
    { id: "f1", kind: "text", phase: "final", text: "checklist alpha", status: "completed" },
    { id: "tool2", kind: "tool", title: "Background scan", text: "scan alpha", status: "completed" },
    { id: "f2", kind: "text", phase: "final", text: "closing alpha", status: "completed" },
  ]);
  assert.equal(countLocalRunMatches(run, "alpha"), 3);
});

test("countLocalRunMatches retains substantive non-final reply before trailing tools and short sign-off", () => {
  const run = makeRun("r3", 3, "check alpha", [
    { id: "n1", kind: "text", text: "short hidden alpha note", status: "completed" },
    { id: "tool1", kind: "tool", title: "Read", text: "tool alpha", status: "completed" },
    {
      id: "report",
      kind: "text",
      text: "### Alpha Report\n\nDetailed alpha findings.",
      status: "completed",
    },
    { id: "tool2", kind: "tool", title: "Write daily.md", text: "ok", status: "completed" },
    { id: "closing", kind: "text", phase: "final", text: "All steps done.", status: "completed" },
  ]);
  // user prompt (1) + report heading & body (2); short pre-tool narration stays collapsed.
  assert.equal(countLocalRunMatches(run, "alpha"), 3);
});

test("countLocalTopicSourceMatches and countLocalTopicCardMatches count visible text only", () => {
  const source: TopicSource = {
    message: {
      id: "src-1",
      input: "origin beta",
      attachments: [],
      createdAt: "2026-12-02T00:00:00Z",
    },
    items: [
      { id: "i1", kind: "text", text: "reply beta beta", status: "completed" },
    ],
    finishedAt: "2026-12-02T00:00:01Z",
  };
  assert.equal(countLocalTopicSourceMatches(source, "beta"), 3);

  const root = makeRun("root", 1, "topic beta", [
    { id: "rt", kind: "text", text: "root answer", status: "completed" },
  ]);
  const replies = [
    makeRun("r2", 2, "old buried beta", [
      { id: "a2", kind: "text", text: "old reply", status: "completed" },
    ]),
    makeRun("r3", 3, "filler 1", [{ id: "a3", kind: "text", text: "ok", status: "completed" }]),
    makeRun("r4", 4, "filler 2", [{ id: "a4", kind: "text", text: "ok", status: "completed" }]),
    makeRun("r5", 5, "filler 3", [{ id: "a5", kind: "text", text: "recent beta", status: "completed" }]),
  ];
  // root input (1) + recent beta preview (1); old buried beta fell out of the 5-item preview.
  assert.equal(countLocalTopicCardMatches(root, replies, 4, "beta"), 2);
});

test("countLocalSharedTurnMatches skips tool and reasoning items", () => {
  const prompt: SharedMessage = {
    id: "u1",
    role: "user",
    kind: "message",
    text: "find needle",
    createdAt: "2026-12-02T00:00:00Z",
  };
  const reply: SharedMessage[] = [
    { id: "r1", role: "assistant", kind: "reasoning", text: "thinking needle", createdAt: "" },
    { id: "r2", role: "assistant", kind: "tool", text: "tool needle", createdAt: "" },
    { id: "r3", role: "assistant", kind: "final", text: "answer needle needle", createdAt: "" },
  ];
  assert.equal(countLocalSharedTurnMatches(prompt, reply, "needle"), 3);
});

test("mergeFindHits preserves chronological order, merges live local hits, and trusts DOM counts", () => {
  const hits = mergeFindHits({
    backendHits: [
      { entryId: "old-1", count: 2 },
      { entryId: "cur-2", count: 1 },
    ],
    backendReady: true,
    localHits: [
      { entryId: "cur-2", count: 1 },
      { entryId: "live-3", count: 2 },
    ],
    loadedOrder: ["cur-1", "cur-2", "live-3"],
    domCounts: new Map([
      ["cur-2", 3],
      ["live-3", 2],
    ]),
  });

  assert.deepEqual(hits, [
    { entryId: "old-1", count: 2 },
    { entryId: "cur-2", count: 3 },
    { entryId: "live-3", count: 2 },
  ]);
  assert.equal(totalFindOccurrences(hits), 7);
  assert.deepEqual(resolveFindOccurrence(hits, 4), {
    entryId: "cur-2",
    anchorId: undefined,
    subSessionId: undefined,
    occurrenceIndex: 2,
    globalIndex: 4,
  });
  assert.equal(
    locateAnchorOccurrence(hits, { entryId: "live-3", occurrenceIndex: 1 }),
    6,
  );
  assert.equal(stepFindIndex(6, 7, 1), 0);
  assert.equal(stepFindIndex(0, 7, -1), 6);
});

test("pickInitialFindIndex prefers visible match, else nearest preceding match, else first match", () => {
  const hits = [
    { entryId: "old-1", count: 2 },
    { entryId: "cur-1", count: 1 },
    { entryId: "cur-3", count: 2 },
  ];
  const loadedOrder = ["cur-1", "cur-2", "cur-3", "cur-4"];

  // 1. Visible match wins immediately.
  assert.equal(
    pickInitialFindIndex({
      hits,
      visibleFirstMatch: { entryId: "cur-3", occurrenceIndex: 0 },
      loadedOrder,
      firstVisibleLoadedIndex: 2,
      hasNewer: false,
    }),
    3,
  );

  // 2. Scrolled to bottom (cur-4 visible), no visible match -> picks nearest preceding (last occurrence of cur-3 = index 4).
  assert.equal(
    pickInitialFindIndex({
      hits,
      visibleFirstMatch: null,
      loadedOrder,
      firstVisibleLoadedIndex: 3,
      hasNewer: false,
    }),
    4,
  );

  // 3. Only unloaded earlier history matches when scrolled to latest -> picks last occurrence of old-1.
  assert.equal(
    pickInitialFindIndex({
      hits: [{ entryId: "old-1", count: 2 }],
      visibleFirstMatch: null,
      loadedOrder,
      firstVisibleLoadedIndex: 2,
      hasNewer: false,
    }),
    1,
  );

  // 4. Scrolled to top of loaded window and all matches are below -> picks index 0.
  assert.equal(
    pickInitialFindIndex({
      hits: [{ entryId: "cur-3", count: 2 }],
      visibleFirstMatch: null,
      loadedOrder,
      firstVisibleLoadedIndex: 0,
      hasNewer: true,
    }),
    0,
  );
});

test("pickBestQuoteOffset disambiguates repeated text and falls back on long drifted quotes", () => {
  const haystack =
    "First alpha option: keep it simple for beta release. Second gamma option: keep it simple for delta release.";
  const second = pickBestQuoteOffset(
    haystack,
    "keep   it\nsimple",
    "gamma option:",
    "for delta",
  );
  assert.ok(second);
  assert.equal(haystack.slice(second.start, second.end), "keep it simple");
  assert.ok(second.start > 50);

  const first = pickBestQuoteOffset(
    haystack,
    "keep it simple",
    "alpha option:",
    "for beta",
  );
  assert.ok(first);
  assert.ok(first.start < 50);

  const longLead =
    "This is a deliberately long architectural paragraph explaining why local-first XML notes remain authoritative across concurrent edits";
  const longHaystack = `Intro sentence. ${longLead} with slightly revised ending.`;
  const fallback = pickBestQuoteOffset(
    longHaystack,
    `${longLead} with original ending that changed later.`,
  );
  assert.ok(fallback);
  assert.ok(
    longHaystack
      .slice(fallback.start, fallback.end)
      .startsWith("This is a deliberately long architectural"),
  );

  assert.equal(pickBestQuoteOffset(haystack, "nonexistent snippet"), null);
});
