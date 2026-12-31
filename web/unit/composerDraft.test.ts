import assert from "node:assert/strict";
import { beforeEach, test } from "node:test";
import {
  clearComposerDraft,
  migrateDeviceDrafts,
  deviceDraftPrefix,
  draftChatId,
  returnTopicReply,
  clearSubmission,
  conversationDraftKey,
  finishFirstSendDraft,
  formatDraftPreview,
  getComposerDraftActivitySnapshot,
  hasStoredComposerInput,
  isComparisonInput,
  readComposerDraftSummary,
  readComposerDraftUpdatedAt,
  saveComposerDraft,
  saveSubmission,
  syncAllComposerDrafts,
  transferComposerDraft,
  type Draft,
} from "../src/features/chat/composerDraft.ts";
import { textPrompt } from "../src/features/chat/prompt.ts";

class MemoryStorage implements Storage {
  private entries = new Map<string, string>();
  get length() {
    return this.entries.size;
  }
  clear() {
    this.entries.clear();
  }
  getItem(key: string) {
    return this.entries.get(key) ?? null;
  }
  key(index: number) {
    return Array.from(this.entries.keys())[index] ?? null;
  }
  removeItem(key: string) {
    this.entries.delete(key);
  }
  setItem(key: string, value: string) {
    this.entries.set(key, String(value));
  }
}

const storage = new MemoryStorage();
Object.defineProperty(globalThis, "localStorage", {
  value: storage,
  configurable: true,
});

function emptyDraft(overrides: Partial<Draft> = {}): Draft {
  return {
    content: textPrompt(""),
    topic: false,
    files: [],
    quote: null,
    ...overrides,
  };
}

beforeEach(() => {
  storage.clear();
  syncAllComposerDrafts();
});

test("first-send confirmation carries a newer draft to the new Chat", () => {
  const sent = emptyDraft({ content: textPrompt("first") });
  saveComposerDraft("draft:a", emptyDraft({ content: textPrompt("next") }));
  finishFirstSendDraft("draft:a", "chat", sent, emptyDraft());
  assert.equal(readComposerDraftSummary("draft:a"), null);
  assert.equal(readComposerDraftSummary("chat")?.text, "next");
});

test("first-send confirmation does not overwrite another Chat draft", () => {
  const sent = emptyDraft({ content: textPrompt("first") });
  saveComposerDraft("draft:a", sent);
  saveComposerDraft("chat", emptyDraft({ content: textPrompt("other") }));
  finishFirstSendDraft("draft:a", "chat", sent, emptyDraft());
  assert.equal(readComposerDraftSummary("draft:a"), null);
  assert.equal(readComposerDraftSummary("chat")?.text, "other");

  saveComposerDraft("draft:a", emptyDraft({ content: textPrompt("next") }));
  finishFirstSendDraft("draft:a", "chat", sent, emptyDraft());
  assert.equal(readComposerDraftSummary("draft:a")?.text, "next");
  assert.equal(readComposerDraftSummary("chat")?.text, "other");
});

test("legacy drafts move only to an unambiguous device without replacing newer input", () => {
  const prefix = deviceDraftPrefix("mac");
  const directory = (...ids: string[]) => ({
    agents: [], chats: ids.map((id) => ({ id })), conversations: [],
  }) as Parameters<typeof migrateDeviceDrafts>[1];
  for (const id of ["local", "remote", "both", "existing", prefix + "existing"]) {
    saveComposerDraft(id, emptyDraft({ content: textPrompt(id) }));
  }
  const previous = readComposerDraftSummary("remote");
  const existing = readComposerDraftSummary(prefix + "existing");
  migrateDeviceDrafts("mac", directory("remote", "both", "existing"), [
    directory("local", "both"),
  ]);
  assert.deepEqual(readComposerDraftSummary(prefix + "remote"), previous);
  assert.deepEqual(readComposerDraftSummary(prefix + "existing"), existing);
  assert.equal(hasStoredComposerInput("remote"), false);
  assert.equal(hasStoredComposerInput("local"), true);
  assert.equal(hasStoredComposerInput("both"), true);
  assert.equal(hasStoredComposerInput(prefix + "both"), false);
});

test("conversationDraftKey maps main conversations to chatId and topics to session id", () => {
  assert.equal(
    conversationDraftKey({ id: "sess-main", chatId: "chat-1", kind: "main" }),
    "chat-1",
  );
  assert.equal(
    conversationDraftKey({ id: "sess-topic", chatId: "chat-1", kind: "topic" }),
    "sess-topic",
  );
});

test("empty and metadata-only drafts are ignored while real input is summarized", () => {
  saveComposerDraft(
    "chat-empty",
    emptyDraft({
      content: textPrompt("   \n\t  "),
      topic: true,
      sessionSelection: {
        provider: "codex",
        model: "gpt-5",
        effort: "high",
        fast: false,
      },
    }),
  );
  assert.equal(hasStoredComposerInput("chat-empty"), false);
  assert.equal(readComposerDraftSummary("chat-empty"), null);

  saveComposerDraft(
    "chat-text",
    emptyDraft({ content: textPrompt("继续排查\n  内存泄漏问题") }),
  );
  assert.equal(hasStoredComposerInput("chat-text"), true);
  const first = readComposerDraftSummary("chat-text");
  assert.deepEqual(first, {
    text: "继续排查 内存泄漏问题",
    fileCount: 0,
    firstFileName: undefined,
    hasQuote: false,
    quoteText: undefined,
    editing: false,
    pending: false,
  });

  // Changing model metadata without changing draft content preserves summary reference.
  saveComposerDraft(
    "chat-text",
    emptyDraft({
      content: textPrompt("继续排查\n  内存泄漏问题"),
      sessionSelection: {
        provider: "claude",
        model: "sonnet",
        effort: "",
        fast: false,
      },
    }),
  );
  assert.equal(readComposerDraftSummary("chat-text"), first);
});

test("detects references, attachments, quotes, edits, legacy drafts, and pending submissions", () => {
  saveComposerDraft(
    "ref-only",
    emptyDraft({
      content: textPrompt("", [
        { kind: "file", name: "src/App.tsx", path: "/repo/src/App.tsx" },
      ]),
    }),
  );
  assert.equal(readComposerDraftSummary("ref-only")?.text, "@src/App.tsx");

  saveComposerDraft(
    "files-only",
    emptyDraft({
      files: [
        {
          id: "att-1",
          name: "screenshot.png",
          mediaType: "image/png",
          size: 1200,
        },
      ],
    }),
  );
  assert.equal(readComposerDraftSummary("files-only")?.fileCount, 1);
  assert.equal(
    readComposerDraftSummary("files-only")?.firstFileName,
    "screenshot.png",
  );

  saveComposerDraft(
    "quote-only",
    emptyDraft({
      quote: {
        role: "assistant",
        text: "Earlier explanation",
        sessionId: "sess-1",
        runId: "run-1",
      },
    }),
  );
  assert.equal(readComposerDraftSummary("quote-only")?.hasQuote, true);
  assert.equal(
    readComposerDraftSummary("quote-only")?.quoteText,
    "Earlier explanation",
  );

  saveComposerDraft(
    "edit-only",
    emptyDraft({
      editing: { runId: "run-2", previous: emptyDraft(), sent: true },
    }),
  );
  assert.equal(readComposerDraftSummary("edit-only")?.editing, true);

  storage.setItem("lever:draft:legacy-1", "旧草稿");
  assert.equal(readComposerDraftSummary("legacy-1")?.text, "旧草稿");

  saveSubmission("pending-1", {
    commandId: "cmd-1",
    chatId: "pending-1",
    operation: "main",
    text: "待重试消息",
    attachmentIds: [],
    selection: { provider: "codex", model: "gpt-5", effort: "", fast: false },
  });
  assert.equal(readComposerDraftSummary("pending-1")?.pending, true);
  assert.equal(readComposerDraftSummary("pending-1")?.text, "待重试消息");
  clearSubmission("pending-1");
  assert.equal(readComposerDraftSummary("pending-1"), null);
});

test("clearComposerDraft clears unsent input and preserves explicit model selections", () => {
  const selection = {
    provider: "codex",
    model: "gpt-5",
    effort: "medium",
    fast: false,
  };
  saveComposerDraft(
    "chat-sel",
    emptyDraft({
      content: textPrompt("半截草稿"),
      sessionSelection: selection,
      editing: {
        runId: "run-1",
        previous: emptyDraft({ content: textPrompt("old") }),
      },
    }),
  );
  saveSubmission("chat-sel", {
    commandId: "cmd-2",
    chatId: "chat-sel",
    operation: "main",
    text: "半截草稿",
    attachmentIds: [],
    selection,
  });
  assert.equal(hasStoredComposerInput("chat-sel"), true);

  clearComposerDraft("chat-sel");
  assert.equal(hasStoredComposerInput("chat-sel"), false);
  assert.equal(storage.getItem("lever:submission:chat-sel"), null);
  const kept = JSON.parse(storage.getItem("lever:composer:chat-sel") ?? "null");
  assert.deepEqual(kept?.sessionSelection, selection);
  assert.equal(kept?.editing, undefined);

  saveComposerDraft(
    "draft:agent-1",
    emptyDraft({ content: textPrompt("新对话草稿") }),
  );
  clearComposerDraft("draft:agent-1");
  assert.equal(hasStoredComposerInput("draft:agent-1"), false);
  assert.equal(storage.getItem("lever:composer:draft:agent-1"), null);

  saveComposerDraft(
    "chat-topic-mode",
    emptyDraft({ content: textPrompt("话题模式草稿"), topic: true }),
  );
  clearComposerDraft("chat-topic-mode");
  assert.equal(hasStoredComposerInput("chat-topic-mode"), false);
  const keptMode = JSON.parse(
    storage.getItem("lever:composer:chat-topic-mode") ?? "null",
  );
  assert.equal(keptMode?.topic, true);
});

test("formatDraftPreview falls back cleanly across draft content kinds", () => {
  const t = (key: string, options?: Record<string, unknown>) =>
    `${key}:${JSON.stringify(options ?? {})}`;
  assert.equal(
    formatDraftPreview(
      {
        text: "实际正文",
        fileCount: 2,
        firstFileName: "a.png",
        hasQuote: true,
        quoteText: "引用",
        editing: true,
        pending: false,
      },
      t,
    ),
    "实际正文",
  );
  assert.equal(
    formatDraftPreview(
      {
        text: "",
        fileCount: 1,
        firstFileName: "a.png",
        hasQuote: false,
        editing: false,
        pending: false,
      },
      t,
    ),
    'agents.draftAttachment:{"name":"a.png"}',
  );
  assert.equal(
    formatDraftPreview(
      {
        text: "",
        fileCount: 3,
        firstFileName: "a.png",
        hasQuote: false,
        editing: false,
        pending: false,
      },
      t,
    ),
    'agents.draftAttachments:{"count":3}',
  );
  assert.equal(
    formatDraftPreview(
      {
        text: "",
        fileCount: 0,
        hasQuote: true,
        quoteText: "被引用内容",
        editing: false,
        pending: false,
      },
      t,
    ),
    "被引用内容",
  );
  assert.equal(
    formatDraftPreview(
      {
        text: "",
        fileCount: 0,
        hasQuote: false,
        editing: true,
        pending: false,
      },
      t,
    ),
    "agents.draftEditing:{}",
  );
});

test("tracks draft updatedAt on input changes, preserves it on metadata-only updates, and clears on discard", () => {
  const realNow = Date.now;
  let now = 1_700_000_000_000;
  Date.now = () => now;
  try {
    saveComposerDraft("chat-a", emptyDraft({ content: textPrompt("") }));
    assert.equal(readComposerDraftUpdatedAt("chat-a"), undefined);
    assert.equal(getComposerDraftActivitySnapshot().has("chat-a"), false);

    now = 1_700_000_001_000;
    saveComposerDraft("chat-a", emptyDraft({ content: textPrompt("第一条草稿") }));
    assert.equal(readComposerDraftUpdatedAt("chat-a"), 1_700_000_001_000);
    assert.equal(
      getComposerDraftActivitySnapshot().get("chat-a"),
      1_700_000_001_000,
    );

    // Changing only selection metadata keeps the draft's original activity timestamp.
    now = 1_700_000_005_000;
    saveComposerDraft(
      "chat-a",
      emptyDraft({
        content: textPrompt("第一条草稿"),
        sessionSelection: {
          provider: "claude",
          model: "sonnet",
          effort: "high",
          fast: false,
        },
      }),
    );
    assert.equal(readComposerDraftUpdatedAt("chat-a"), 1_700_000_001_000);

    // Editing text advances updatedAt.
    now = 1_700_000_009_000;
    saveComposerDraft(
      "chat-a",
      emptyDraft({ content: textPrompt("第一条草稿（已更新）") }),
    );
    assert.equal(readComposerDraftUpdatedAt("chat-a"), 1_700_000_009_000);
    assert.equal(
      getComposerDraftActivitySnapshot().get("chat-a"),
      1_700_000_009_000,
    );

    // Clearing the draft removes its activity timestamp.
    clearComposerDraft("chat-a");
    assert.equal(readComposerDraftUpdatedAt("chat-a"), undefined);
    assert.equal(getComposerDraftActivitySnapshot().has("chat-a"), false);
  } finally {
    Date.now = realNow;
  }
});

test("transferComposerDraft moves plain unsent input without clobbering target drafts or chat-scoped state", () => {
  const srcSel = {
    provider: "codex",
    model: "gpt-5.4",
    effort: "high",
    fast: false,
  };
  const dstSel = {
    provider: "claude",
    model: "sonnet",
    effort: "",
    fast: false,
  };
  saveComposerDraft(
    "c1",
    emptyDraft({
      content: textPrompt("发到另一个对话"),
      topic: false,
      sessionSelection: srcSel,
    }),
  );
  saveComposerDraft(
    "c2",
    emptyDraft({
      content: textPrompt(""),
      topic: true,
      sessionSelection: dstSel,
    }),
  );

  assert.equal(transferComposerDraft("c1", "c2"), true);
  assert.equal(hasStoredComposerInput("c1"), false);
  assert.equal(readComposerDraftSummary("c2")?.text, "发到另一个对话");
  const movedDst = JSON.parse(storage.getItem("lever:composer:c2") ?? "null");
  assert.deepEqual(movedDst?.sessionSelection, dstSel);
  assert.equal(movedDst?.topic, false);
  const keptSrc = JSON.parse(storage.getItem("lever:composer:c1") ?? "null");
  assert.deepEqual(keptSrc?.sessionSelection, srcSel);

  // Never overwrites an existing non-empty destination draft.
  saveComposerDraft("c1", emptyDraft({ content: textPrompt("源草稿") }));
  assert.equal(transferComposerDraft("c1", "c2"), false);
  assert.equal(readComposerDraftSummary("c1")?.text, "源草稿");
  assert.equal(readComposerDraftSummary("c2")?.text, "发到另一个对话");

  // Skips chat-scoped attachments, quotes, edits, and pending submissions.
  saveComposerDraft(
    "c-att",
    emptyDraft({
      content: textPrompt("带附件"),
      files: [
        { id: "att-1", name: "a.png", mediaType: "image/png", size: 100 },
      ],
    }),
  );
  assert.equal(transferComposerDraft("c-att", "c-empty"), false);
  assert.equal(hasStoredComposerInput("c-empty"), false);

  saveComposerDraft(
    "c-quote",
    emptyDraft({
      content: textPrompt("带引用"),
      quote: { role: "assistant", text: "q", sessionId: "s1", runId: "r1" },
    }),
  );
  assert.equal(transferComposerDraft("c-quote", "c-empty"), false);

  saveComposerDraft(
    "c-edit",
    emptyDraft({
      content: textPrompt("编辑中"),
      editing: { runId: "r1", previous: emptyDraft() },
    }),
  );
  assert.equal(transferComposerDraft("c-edit", "c-empty"), false);

  saveComposerDraft("c-pending", emptyDraft({ content: textPrompt("发送中") }));
  saveSubmission("c-pending", {
    commandId: "cmd-1",
    chatId: "c-pending",
    operation: "topic",
    text: "发送中",
    attachmentIds: [],
    selection: srcSel,
  });
  assert.equal(transferComposerDraft("c-pending", "c-empty"), false);
});

test("All can borrow an unfinished reply and return it only to its original topic", () => {
  const scope = deviceDraftPrefix("mac");
  const list = scope + draftChatId("agent");
  const topic = scope + "one";
  const sessions = [
    { id: "two", agentId: "agent" },
    { id: "one", agentId: "agent" },
  ];
  saveComposerDraft(topic, emptyDraft({ content: textPrompt("first") }));
  assert.equal(transferComposerDraft(topic, list, "one"), true);
  assert.equal(hasStoredComposerInput(topic), false);
  assert.equal(readComposerDraftSummary(list)?.text, "first");
  const borrowed: Draft = JSON.parse(
    storage.getItem("lever:composer:" + list)!,
  );
  saveComposerDraft(list, { ...borrowed, content: textPrompt("continued") });
  syncAllComposerDrafts();
  returnTopicReply(scope, "agent", [{ id: "one", agentId: "other" }]);
  assert.equal(hasStoredComposerInput(topic), false);
  returnTopicReply(scope, "agent", sessions);
  assert.equal(readComposerDraftSummary(topic)?.text, "continued");
  assert.equal(hasStoredComposerInput(scope + "two"), false);
  assert.equal(hasStoredComposerInput(list), false);
  assert.equal(hasStoredComposerInput("one"), false);

  saveComposerDraft(list, emptyDraft({ content: textPrompt("separate") }));
  assert.equal(transferComposerDraft(topic, list, "one"), false);
  returnTopicReply(scope, "agent", sessions);
  assert.equal(readComposerDraftSummary(topic)?.text, "continued");
  assert.equal(readComposerDraftSummary(list)?.text, "separate");
});

test("cleared, sent and conflicting replies cannot redirect later list input", () => {
  const list = draftChatId("agent");
  const sessions = [{ id: "one", agentId: "agent" }];
  for (const reset of ["erase", "send", "conflict"]) {
    clearComposerDraft(list);
    saveComposerDraft("one", emptyDraft({ content: textPrompt("reply") }));
    assert.equal(transferComposerDraft("one", list, "one"), true);
    const read = (): Draft =>
      JSON.parse(storage.getItem("lever:composer:" + list)!);
    if (reset === "conflict") {
      saveComposerDraft(
        "one",
        emptyDraft({ content: textPrompt("other editor") }),
      );
      returnTopicReply("", "agent", sessions);
      assert.equal(readComposerDraftSummary("one")?.text, "other editor");
      assert.equal(readComposerDraftSummary(list)?.text, "reply");
      clearComposerDraft("one");
    } else if (reset === "send") {
      clearComposerDraft(list);
    } else {
      saveComposerDraft(list, { ...read(), content: textPrompt("") });
    }
    saveComposerDraft(list, {
      ...emptyDraft(),
      ...read(),
      content: textPrompt("new"),
    });
    returnTopicReply("", "agent", sessions);
    assert.equal(hasStoredComposerInput("one"), false);
    assert.equal(readComposerDraftSummary(list)?.text, "new");
  }
});

test("isComparisonInput identifies contenders-based and legacy agentIds-based comparisons", () => {
  assert.equal(
    isComparisonInput({
      commandId: "cmd-cmp-new",
      chatId: "chat-1",
      mode: "chat",
      text: "compare",
      contenders: [
        {
          agentId: "agent-1",
          selection: {
            provider: "codex",
            model: "gpt-5",
            effort: "high",
            fast: false,
          },
        },
      ],
    }),
    true,
  );
  assert.equal(
    isComparisonInput({
      commandId: "cmd-cmp-legacy",
      chatId: "chat-1",
      agentIds: ["agent-1", "agent-2"],
      text: "compare",
    }),
    true,
  );
  assert.equal(
    isComparisonInput({
      commandId: "cmd-msg",
      chatId: "chat-1",
      operation: "main",
      text: "hello",
    }),
    false,
  );
  assert.equal(isComparisonInput(null), false);
  assert.equal(isComparisonInput(undefined), false);
});
