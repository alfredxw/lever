import { readFileSync } from "node:fs";
import { expect, test, type APIRequestContext } from "@playwright/test";
import type {
  Agent,
  BookmarkNoteSettings,
  Run,
  TaskNote,
  TaskNoteSummary,
} from "../src/api/types.gen";

function testFixture() {
  return JSON.parse(
    readFileSync(
      process.env.LEVER_TEST_CONTEXT ?? "../output/e2e/context.json",
      "utf8",
    ),
  ) as { url: string; scope: string };
}

async function waitCompleted(request: APIRequestContext, runId: string) {
  await expect
    .poll(
      async () => {
        const res = await request.get(`/api/runs/${runId}`);
        expect(res.ok()).toBeTruthy();
        const run: Run = await res.json();
        return run.status;
      },
      { timeout: 15_000 },
    )
    .toBe("completed");
}

test("selection toolbar bookmarks to default note newest-first, moves clips via toast, and jumps back with highlight", async ({
  page,
}) => {
  test.setTimeout(90_000);
  const { url, scope } = testFixture();
  await page.goto(url);
  await page.waitForURL((address) => !address.hash);

  // Reset bookmark default so the test verifies auto-creation cleanly.
  await page.request.put("/api/tasks/notes/bookmark", { data: { noteId: "" } });

  const agentRes = await page.request.post("/api/agents", {
    data: {
      name: "Bookmark E2E Agent",
      profile: {
        provider: "codex",
        roots: [{ id: "root", path: scope }],
        primaryRootId: "root",
      },
    },
  });
  expect(agentRes.ok()).toBeTruthy();
  const agent: Agent = await agentRes.json();

  const firstPrompt =
    "Keep local-first XML notes authoritative and defer billing migration until v2.";
  const firstRes = await page.request.post("/api/messages", {
    data: {
      commandId: crypto.randomUUID(),
      agentId: agent.id,
      operation: "main",
      text: firstPrompt,
    },
  });
  expect(firstRes.ok()).toBeTruthy();
  const firstRun: Run = await firstRes.json();
  await waitCompleted(page.request, firstRun.id);

  const secondPrompt =
    "Second architectural note about offline mailbox replay ordering. 改前：聊出值得记下来的分析或暂缓的想法时，只能手动复制粘贴到笔记（丢格式、丢出处），或者把整条对话挂进笔记（每次都要弹窗选笔记，点回去也只落在对话底部，还得自己往上翻）；把笔记引用给 Agent 时也无法顺着摘录继续回看原讨论上下文。";
  const secondRes = await page.request.post("/api/messages", {
    data: {
      commandId: crypto.randomUUID(),
      chatId: firstRun.chatId,
      operation: "main",
      text: secondPrompt,
    },
  });
  expect(secondRes.ok()).toBeTruthy();
  const secondRun: Run = await secondRes.json();
  await waitCompleted(page.request, secondRun.id);

  // Give the chat an extra-long title to ensure AddToNoteDialog truncates without overflowing.
  await page.request.put(`/api/chats/${firstRun.chatId}/title`, {
    data: {
      title:
        "我们日常在和Agent的交互过程中，有的时候我们会需要Agent去分析一些问题，然后或者是探讨一些想法，有的内容想要直接收藏沉淀起来并保留原始上下文锚点",
    },
  });

  // Open the agent's main chat from the sidebar.
  await page
    .getByRole("button", { name: "Bookmark E2E Agent", exact: true })
    .hover();
  await page
    .getByRole("button", { name: "打开 Bookmark E2E Agent 的对话" })
    .click();
  const firstUserMsg = page.locator(
    `[data-clip-run="${firstRun.id}"][data-clip-role="user"]`,
  );
  await expect(firstUserMsg).toBeVisible();

  // Select a phrase inside the first user message to trigger the floating toolbar.
  await firstUserMsg.evaluate((el) => {
    const textRoot = el.querySelector(".user-message-text");
    if (!textRoot) throw new Error("missing .user-message-text");
    const walker = document.createTreeWalker(textRoot, NodeFilter.SHOW_TEXT);
    let node: Node | null = null;
    while ((node = walker.nextNode())) {
      const idx = (node.textContent ?? "").indexOf("defer billing migration");
      if (idx >= 0) {
        const range = document.createRange();
        range.setStart(node, idx);
        range.setEnd(node, idx + "defer billing migration".length);
        const sel = window.getSelection()!;
        sel.removeAllRanges();
        sel.addRange(range);
        document.dispatchEvent(new Event("selectionchange"));
        return;
      }
    }
    throw new Error("target phrase not found");
  });

  const toolbar = page.getByRole("toolbar", { name: "收藏选中内容" });
  await expect(toolbar).toBeVisible();

  // Right-click must not block native contextmenu, must hide the floating pill without
  // clearing the selection, and must not leave draggingRef stuck when pointerup is swallowed.
  const rightClickResult = await firstUserMsg.evaluate((el) => {
    const textRoot = el.querySelector(".user-message-text")!;
    textRoot.dispatchEvent(
      new PointerEvent("pointerdown", { bubbles: true, button: 2, buttons: 2 }),
    );
    const ctx = new MouseEvent("contextmenu", {
      bubbles: true,
      cancelable: true,
      button: 2,
    });
    const notCanceled = textRoot.dispatchEvent(ctx);
    return {
      notCanceled,
      selected: window.getSelection()?.toString() ?? "",
    };
  });
  expect(rightClickResult.notCanceled).toBe(true);
  expect(rightClickResult.selected).toBe("defer billing migration");
  await expect(toolbar).toBeHidden();

  // Even without a matching right-button pointerup (as on macOS when NSMenu consumes mouseup),
  // a subsequent keyboard/selectionchange update still restores the toolbar.
  await page.evaluate(() => {
    document.dispatchEvent(new Event("selectionchange"));
  });
  await expect(toolbar).toBeVisible();

  // Right-button pointerup (as on Windows/Linux) must not reopen the toolbar over the menu.
  await firstUserMsg.evaluate((el) => {
    const textRoot = el.querySelector(".user-message-text")!;
    textRoot.dispatchEvent(
      new PointerEvent("pointerdown", { bubbles: true, button: 2, buttons: 2 }),
    );
    textRoot.dispatchEvent(
      new PointerEvent("pointerup", { bubbles: true, button: 2, buttons: 0 }),
    );
  });
  await expect(toolbar).toBeHidden();
  await page.evaluate(() => {
    document.dispatchEvent(new Event("selectionchange"));
  });
  await expect(toolbar).toBeVisible();

  await toolbar.getByRole("button", { name: "收藏", exact: true }).click();

  // Verify default bookmark note was auto-created and configured on the server.
  let bookmarkId = "";
  await expect
    .poll(async () => {
      const res = await page.request.get("/api/tasks/notes/bookmark");
      const data: BookmarkNoteSettings = await res.json();
      bookmarkId = data.noteId ?? "";
      return bookmarkId;
    })
    .not.toBe("");

  await expect(page.getByText(/已收藏到「收藏」/)).toBeVisible();

  // Bookmark the entire second user message using MessageActions icon button -> prepends at index 0.
  const secondUserMsg = page.locator(
    `[data-clip-run="${secondRun.id}"][data-clip-role="user"]`,
  );
  await secondUserMsg.hover();
  await secondUserMsg
    .getByRole("button", { name: "收藏", exact: true })
    .click();

  await expect
    .poll(async () => {
      const res = await page.request.get(`/api/tasks/notes/${bookmarkId}`);
      const note: TaskNote = await res.json();
      return (
        note.markdown.includes("offline mailbox replay") &&
        note.markdown.includes("defer billing migration")
      );
    })
    .toBe(true);

  const noteAfterTwoRes = await page.request.get(`/api/tasks/notes/${bookmarkId}`);
  const noteAfterTwo: TaskNote = await noteAfterTwoRes.json();
  expect(noteAfterTwo.markdown.indexOf("offline mailbox replay")).toBeLessThan(
    noteAfterTwo.markdown.indexOf("defer billing migration"),
  );

  // Move the second clip to a new topic note using the frontmost toast's "换一篇…" button.
  await page
    .locator('[data-sonner-toast][data-front="true"]')
    .getByRole("button", { name: "换一篇…" })
    .click();
  const moveDialog = page.getByRole("dialog");
  await expect(moveDialog.getByText("移动到其他笔记")).toBeVisible();
  const dialogMetrics = await moveDialog.evaluate((el) => {
    const dialogRect = el.getBoundingClientRect();
    const parts = Array.from(
      el.querySelectorAll("header, [data-slot='dialog-header'], blockquote, form, input, [role='listbox']"),
    );
    const maxChildRight = Math.max(
      ...parts.map((part) => part.getBoundingClientRect().right),
    );
    return {
      dialogWidth: dialogRect.width,
      scrollWidth: el.scrollWidth,
      clientWidth: el.clientWidth,
      maxChildRight,
      dialogRight: dialogRect.right,
    };
  });
  expect(dialogMetrics.scrollWidth).toBeLessThanOrEqual(
    dialogMetrics.clientWidth + 1,
  );
  expect(dialogMetrics.maxChildRight).toBeLessThanOrEqual(
    dialogMetrics.dialogRight + 1,
  );
  expect(dialogMetrics.dialogWidth).toBeLessThanOrEqual(460);
  await moveDialog
    .getByPlaceholder("搜索笔记，或输入标题新建…")
    .fill("Sync Ideas");
  await moveDialog.getByRole("button", { name: "移动", exact: true }).click();
  await expect(moveDialog).toBeHidden();

  // Verify the moved clip now lives in "Sync Ideas" and was removed from the default bookmark note.
  await expect
    .poll(async () => {
      const res = await page.request.get(`/api/tasks/notes/${bookmarkId}`);
      const note: TaskNote = await res.json();
      return (
        !note.markdown.includes("offline mailbox replay") &&
        note.markdown.includes("defer billing migration")
      );
    })
    .toBe(true);

  const notesRes = await page.request.get("/api/tasks/notes");
  const allNotes: TaskNoteSummary[] = await notesRes.json();
  const syncIdeas = allNotes.find((n) => n.title === "Sync Ideas");
  expect(syncIdeas).toBeTruthy();

  // Open the default bookmark note in Works, verify conversationLink anchor attrs, and click to jump back.
  await page.getByRole("button", { name: "工作", exact: true }).click();
  await page.getByRole("button", { name: "收藏", exact: true }).first().click();

  const sourceLink = page
    .locator(`[data-conversation-link="${firstRun.sessionId}"][data-conversation-run="${firstRun.id}"]`)
    .first();
  await expect(sourceLink).toBeVisible();
  await expect(sourceLink).toHaveAttribute("data-conversation-role", "user");
  await expect(page.locator("blockquote").first()).toContainText(
    "defer billing migration",
  );

  // Switch away, then verify clicking the source chip returns to the exact message and flashes highlight.
  await sourceLink.locator("button.task-conversation-link").click();
  await expect(firstUserMsg).toBeVisible();
  await expect
    .poll(async () => {
      return page.evaluate((runId) => {
        const hasCssHighlight =
          typeof CSS !== "undefined" &&
          "highlights" in CSS &&
          CSS.highlights.has("conversation-clip-reveal");
        const hasFlashAttr = Boolean(
          document.querySelector(`[data-clip-run="${runId}"][data-clip-flash="true"]`),
        );
        return hasCssHighlight || hasFlashAttr;
      }, firstRun.id);
    })
    .toBe(true);
});

test("selection toolbar quotes text and table rows directly into the active composer", async ({
  page,
}) => {
  test.setTimeout(90_000);
  const { url, scope } = testFixture();
  await page.goto(url);
  await page.waitForURL((address) => !address.hash);

  const agentRes = await page.request.post("/api/agents", {
    data: {
      name: "Quote Selection E2E Agent",
      profile: {
        provider: "codex",
        roots: [{ id: "root", path: scope }],
        primaryRootId: "root",
      },
    },
  });
  expect(agentRes.ok()).toBeTruthy();
  const agent: Agent = await agentRes.json();

  const markdownPrompt = [
    "Keep local-first notes authoritative and defer migration until v2.",
    "",
    "| 阶段 | 高频 Goal | Agent 干什么 |",
    "| --- | --- | --- |",
    "| 1. 需求与反馈 | 跨渠道反馈聚类与去重 | 统计频次并给 ROI 排序 |",
    "| 2. 研发与质量 | PR 腐化与 CI 卡点收口 | 自动识别超 24h 未审 PR |",
  ].join("\n");
  const runRes = await page.request.post("/api/messages", {
    data: {
      commandId: crypto.randomUUID(),
      agentId: agent.id,
      operation: "main",
      text: markdownPrompt,
    },
  });
  expect(runRes.ok()).toBeTruthy();
  const run: Run = await runRes.json();
  await waitCompleted(page.request, run.id);

  await page
    .getByRole("button", { name: "Quote Selection E2E Agent", exact: true })
    .hover();
  await page
    .getByRole("button", { name: "打开 Quote Selection E2E Agent 的对话" })
    .click();

  const userMsg = page.locator(
    `[data-clip-run="${run.id}"][data-clip-role="user"]`,
  );
  await expect(userMsg).toBeVisible();
  await expect(userMsg).toHaveAttribute("data-clip-host", "local");

  // 1) Select a plain text phrase and click "引用".
  await userMsg.evaluate((el) => {
    const textRoot = el.querySelector(".user-message-text");
    if (!textRoot) throw new Error("missing .user-message-text");
    const walker = document.createTreeWalker(textRoot, NodeFilter.SHOW_TEXT);
    let node: Node | null = null;
    while ((node = walker.nextNode())) {
      const idx = (node.textContent ?? "").indexOf("defer migration until v2");
      if (idx >= 0) {
        const range = document.createRange();
        range.setStart(node, idx);
        range.setEnd(node, idx + "defer migration until v2".length);
        const sel = window.getSelection()!;
        sel.removeAllRanges();
        sel.addRange(range);
        document.dispatchEvent(new Event("selectionchange"));
        return;
      }
    }
    throw new Error("target phrase not found");
  });

  const toolbar = page.getByRole("toolbar", { name: "收藏选中内容" });
  await expect(toolbar).toBeVisible();
  await toolbar.getByRole("button", { name: "引用", exact: true }).click();
  await expect(toolbar).toBeHidden();

  const editor = page.locator(".prompt-editor").first();
  await expect(editor.locator("blockquote")).toHaveCount(1);
  await expect(editor.locator("blockquote").first()).toContainText(
    "defer migration until v2",
  );
  // First child must be the blockquote (no stray leading blank paragraph).
  const firstChildTag = await editor.evaluate(
    (el) => el.firstElementChild?.tagName ?? "",
  );
  expect(firstChildTag).toBe("BLOCKQUOTE");

  // 2) Select table header + body rows and click "引用" again -> appends cleanly as second blockquote.
  await userMsg.evaluate((el) => {
    const table = el.querySelector("table");
    if (!table) throw new Error("missing table in user message");
    const range = document.createRange();
    range.selectNodeContents(table);
    const sel = window.getSelection()!;
    sel.removeAllRanges();
    sel.addRange(range);
    document.dispatchEvent(new Event("selectionchange"));
  });

  await expect(toolbar).toBeVisible();
  await toolbar.getByRole("button", { name: "引用", exact: true }).click();
  await expect(toolbar).toBeHidden();

  await expect(editor.locator("blockquote")).toHaveCount(2);
  const secondQuoteText = await editor.locator("blockquote").nth(1).innerText();
  expect(secondQuoteText).toContain("| 阶段 | 高频 Goal | Agent 干什么 |");
  expect(secondQuoteText).toContain("| --- | --- | --- |");
  expect(secondQuoteText).toContain(
    "| 1. 需求与反馈 | 跨渠道反馈聚类与去重 | 统计频次并给 ROI 排序 |",
  );
});

test("remote device selection bookmark, add-to-note, and selection quote route to the remote host", async ({
  page,
}) => {
  test.setTimeout(90_000);
  const { url } = testFixture();

  const nodeId = "node-remote-clip-1";
  const remoteAgentId = "aaaaaaaa-1111-4111-8111-111111111111";
  const remoteChatId = "bbbbbbbb-2222-4222-8222-222222222222";
  const remoteSessionId = "cccccccc-3333-4333-8333-333333333333";
  const remoteRunId = "dddddddd-4444-4444-8444-444444444444";
  const existingRemoteNoteId = "eeeeeeee-5555-4555-8555-555555555555";
  const nowIso = new Date().toISOString();

  const remoteNotes = new Map<string, TaskNote>([
    [
      existingRemoteNoteId,
      {
        id: existingRemoteNoteId,
        title: "Remote Sprint Notes",
        state: "active",
        version: "v1",
        path: "/remote/notes/sprint.md",
        markdown: "# Remote Sprint Notes\n",
      },
    ],
  ]);
  let remoteBookmarkNoteId = "";
  let localNoteWriteCount = 0;

  const remoteRun: Run = {
    id: remoteRunId,
    chatId: remoteChatId,
    sessionId: remoteSessionId,
    agentId: remoteAgentId,
    sequence: 1,
    operation: "main",
    input: "Summarize the multi-host caching decision",
    status: "completed",
    selection: { provider: "codex", model: "gpt-5" },
    items: [
      {
        id: "item-remote-text-1",
        kind: "text",
        text: "Remote architecture decision: isolate per-host QueryClient caches so bookmarks write to the owning host.",
      },
    ],
    createdAt: nowIso,
    startedAt: nowIso,
    finishedAt: nowIso,
  };

  const remoteSession = {
    id: remoteSessionId,
    chatId: remoteChatId,
    agentId: remoteAgentId,
    kind: "main",
    title: "Remote Cache Review",
    selection: { provider: "codex", model: "gpt-5" },
    preview:
      "Remote architecture decision: isolate per-host QueryClient caches.",
    previewRole: "assistant",
    unreadSequence: 1,
    readSequence: 1,
    messageAt: nowIso,
    finishedAt: nowIso,
  };

  const remoteChat = {
    id: remoteChatId,
    agentId: remoteAgentId,
    title: "Remote Cache Review",
    titleIsCustom: true,
    createdAt: nowIso,
    updatedAt: nowIso,
  };

  const remoteNode = {
    nodeId,
    name: "Remote Dev Box",
    platform: "darwin",
    online: true,
    draining: false,
    accessLevel: "workspace",
    canControl: true,
    readOnlyFs: false,
    features: ["fs_v1"],
  };

  const remoteOverview = {
    node: remoteNode,
    route: "ssh",
    rttMs: 12,
    cursor: 1,
    syncCursor: { epoch: "ep-1", seq: 1 },
    agents: [
      {
        id: remoteAgentId,
        name: "Remote Clip Agent",
        archived: false,
        profile: {
          provider: "codex",
          model: "gpt-5",
          roots: [{ id: "root-1", path: "/remote/repo" }],
          primaryRootId: "root-1",
        },
      },
    ],
    chats: [remoteChat],
    conversations: [remoteSession],
    runs: [remoteRun],
    requests: [],
  };

  await page.route("**/api/tasks/notes", async (route) => {
    if (route.request().method() !== "GET") {
      localNoteWriteCount += 1;
    }
    await route.continue();
  });

  await page.route("**/api/nodes", async (route) => {
    if (route.request().method() === "GET") {
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify([remoteOverview]),
      });
      return;
    }
    await route.continue();
  });

  await page.route(`**/api/nodes/${nodeId}/**`, async (route) => {
    const req = route.request();
    const urlObj = new URL(req.url());
    const subPath = urlObj.pathname.slice(`/api/nodes/${nodeId}`.length);
    const method = req.method();

    if (method === "GET" && subPath === "/overview") {
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify(remoteOverview),
      });
      return;
    }
    if (method === "GET" && subPath === `/chats/${remoteChatId}`) {
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({
          chat: remoteChat,
          entries: [
            {
              kind: "main",
              sessionId: remoteSessionId,
              runId: remoteRunId,
              sequence: 1,
            },
          ],
          sessions: [remoteSession],
          runs: [remoteRun],
          hasEarlier: false,
          hasNewer: false,
        }),
      });
      return;
    }
    if (method === "GET" && subPath === `/chats/${remoteChatId}/delegations`) {
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({ outgoing: {}, sources: {} }),
      });
      return;
    }
    if (method === "GET" && subPath === "/tasks/notes/bookmark") {
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({ noteId: remoteBookmarkNoteId }),
      });
      return;
    }
    if (method === "PUT" && subPath === "/tasks/notes/bookmark") {
      const body = req.postDataJSON() as { noteId?: string };
      remoteBookmarkNoteId = body.noteId ?? "";
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({ noteId: remoteBookmarkNoteId }),
      });
      return;
    }
    if (method === "GET" && subPath === "/tasks/notes") {
      const summaries = Array.from(remoteNotes.values()).map((note) => ({
        id: note.id,
        title: note.title,
        state: note.state,
        version: note.version,
        updatedAt: Date.now(),
      }));
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify(summaries),
      });
      return;
    }
    if (method === "POST" && subPath === "/tasks/notes") {
      const body = req.postDataJSON() as Partial<TaskNote>;
      const created: TaskNote = {
        id: body.id || crypto.randomUUID(),
        title: body.title || "收藏",
        state: "active",
        version: "v1",
        path: `/remote/notes/${body.id}.md`,
        markdown: body.markdown ?? "",
      };
      remoteNotes.set(created.id, created);
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify(created),
      });
      return;
    }
    if (method === "GET" && subPath.startsWith("/tasks/notes/")) {
      const noteId = subPath.slice("/tasks/notes/".length);
      const found = remoteNotes.get(noteId);
      await route.fulfill({
        status: found ? 200 : 404,
        contentType: "application/json",
        body: JSON.stringify(found ?? { error: "not found" }),
      });
      return;
    }
    if (method === "PUT" && subPath.startsWith("/tasks/notes/")) {
      const noteId = subPath.slice("/tasks/notes/".length);
      const body = req.postDataJSON() as Partial<TaskNote>;
      const existing = remoteNotes.get(noteId);
      const saved: TaskNote = {
        id: noteId,
        title: body.title ?? existing?.title ?? "收藏",
        state: "active",
        version: "v2",
        path: existing?.path ?? `/remote/notes/${noteId}.md`,
        markdown: body.markdown ?? existing?.markdown ?? "",
      };
      remoteNotes.set(noteId, saved);
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify(saved),
      });
      return;
    }

    if (method === "GET" && subPath === `/agents/${remoteAgentId}/composer`) {
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({
          providers: [
            {
              id: "codex",
              name: "Codex",
              models: [{ id: "gpt-5", name: "GPT-5" }],
              permissions: [],
              defaultPermission: "",
              capabilities: {
                steering: true,
                images: true,
                files: true,
                mcp: false,
                skills: false,
                resume: true,
                fork: false,
                forkTurn: false,
              },
            },
          ],
          starredModels: {},
          skills: [],
        }),
      });
      return;
    }
    // Safe empty fallback for auxiliary endpoints (composer meta, git status, etc.)
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({}),
    });
  });

  await page.goto(url);
  await page.waitForURL((address) => !address.hash);

  // Open the remote device's conversation from the sidebar.
  await page.getByRole("button", { name: "Remote Cache Review" }).click();

  const assistantMsg = page.locator(
    `[data-clip-host="${nodeId}"][data-clip-run="${remoteRunId}"][data-clip-role="assistant"]`,
  );
  await expect(assistantMsg).toBeVisible();

  const selectRemotePhrase = async () => {
    await assistantMsg.evaluate((el) => {
      const textRoot = el.querySelector(".chat-response");
      if (!textRoot) throw new Error("missing .chat-response");
      const walker = document.createTreeWalker(textRoot, NodeFilter.SHOW_TEXT);
      let node: Node | null = null;
      while ((node = walker.nextNode())) {
        const idx = (node.textContent ?? "").indexOf(
          "isolate per-host QueryClient caches",
        );
        if (idx >= 0) {
          const range = document.createRange();
          range.setStart(node, idx);
          range.setEnd(
            node,
            idx + "isolate per-host QueryClient caches".length,
          );
          const sel = window.getSelection()!;
          sel.removeAllRanges();
          sel.addRange(range);
          document.dispatchEvent(new Event("selectionchange"));
          return;
        }
      }
      throw new Error("remote phrase not found");
    });
  };

  const toolbar = page.getByRole("toolbar", { name: "收藏选中内容" });

  // 1) Quote selection directly into the remote chat composer.
  await selectRemotePhrase();
  await expect(toolbar).toBeVisible();
  await toolbar.getByRole("button", { name: "引用", exact: true }).click();
  await expect(toolbar).toBeHidden();
  await expect(
    page.locator(`[data-clip-host="${nodeId}"] .prompt-editor blockquote`).first(),
  ).toContainText("isolate per-host QueryClient caches");

  // 2) Bookmark selection on the remote device -> writes to remote device's own Notes, NOT local.
  await selectRemotePhrase();
  await expect(toolbar).toBeVisible();
  await toolbar.getByRole("button", { name: "收藏", exact: true }).click();

  await expect(page.getByText(/已收藏到「收藏」/)).toBeVisible();
  await expect(page.getByText("引用的来源已不可用。")).toHaveCount(0);
  expect(remoteBookmarkNoteId).not.toBe("");
  expect(
    remoteNotes.get(remoteBookmarkNoteId)?.markdown ?? "",
  ).toContain("isolate per-host QueryClient caches");
  expect(localNoteWriteCount).toBe(0);

  // 3) Opening "添加到笔记…" on the remote message lists the remote device's own notes.
  await assistantMsg.hover();
  await assistantMsg
    .getByRole("button", { name: "添加到笔记", exact: true })
    .click();
  const dialog = page.getByRole("dialog");
  await expect(dialog.getByText("Remote Sprint Notes")).toBeVisible();
});
