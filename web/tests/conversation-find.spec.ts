import { expect, test, type Page } from "@playwright/test";
import { mkdtempSync, readFileSync, realpathSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

function context() {
  return JSON.parse(
    readFileSync(
      process.env.LEVER_TEST_CONTEXT ?? "../output/e2e/context.json",
      "utf8",
    ),
  ) as {
    url: string;
    scope: string;
  };
}

async function createAgent(page: Page, name: string, scope: string) {
  await page.goto(context().url);
  await page
    .getByRole("button", { name: "创建 Agent", exact: true })
    .first()
    .click();
  const dialog = page.getByRole("dialog");
  await dialog.getByLabel("名称", { exact: true }).fill(name);
  await dialog.getByRole("textbox", { name: "工作范围目录" }).fill(scope);
  await dialog.getByRole("button", { name: "创建 Agent", exact: true }).click();
  await expect(dialog).not.toBeVisible();
  await expect(
    page.getByRole("textbox", { name: "发送消息", exact: true }),
  ).toBeVisible();
}

async function sendMainMessage(page: Page, text: string) {
  const mode = page.getByRole("button", { name: "话题", exact: true });
  if ((await mode.getAttribute("aria-pressed")) === "true") await mode.click();
  const input = page.getByRole("textbox", { name: "发送消息", exact: true });
  await input.click();
  await input.fill(text);
  await page.getByRole("button", { name: "发送", exact: true }).click();
  await expect(page.locator(".run-content").last()).toHaveAttribute(
    "data-status",
    "completed",
    { timeout: 15_000 },
  );
}

async function sendTopicMessage(page: Page, text: string) {
  const mode = page.getByRole("button", { name: "话题", exact: true });
  if ((await mode.getAttribute("aria-pressed")) !== "true") await mode.click();
  const input = page.getByRole("textbox", { name: "发送消息", exact: true });
  await input.click();
  await input.fill(text);
  await page.getByRole("button", { name: "发送", exact: true }).click();
  await expect(page.locator(".topic-thread").last()).toHaveAttribute(
    "data-status",
    "completed",
    { timeout: 15_000 },
  );
}

async function sendApiMessage(
  page: Page,
  chatId: string,
  operation: "main" | "topic" | "reply",
  sessionId: string,
  text: string,
) {
  const run = await page.evaluate(
    async ({ chatId, operation, sessionId, text }) => {
      const response = await fetch("/api/messages", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          commandId: crypto.randomUUID(),
          chatId,
          operation,
          sessionId: sessionId || undefined,
          text,
        }),
      });
      if (!response.ok) throw new Error(`HTTP ${response.status}`);
      return (await response.json()) as { id: string; sessionId: string };
    },
    { chatId, operation, sessionId, text },
  );
  await expect
    .poll(
      async () =>
        page.evaluate(async (runId) => {
          const response = await fetch(`/api/runs/${runId}`);
          if (!response.ok) return "";
          const data = (await response.json()) as { status: string };
          return data.status;
        }, run.id),
      { timeout: 15_000 },
    )
    .toBe("completed");
  return run;
}

async function highlightCounts(page: Page) {
  return page.evaluate(() => {
    const highlights = (CSS as unknown as { highlights?: Map<string, Set<Range>> })
      .highlights;
    if (!highlights) return { all: 0, current: 0 };
    return {
      all: highlights.get("conversation-find")?.size ?? 0,
      current: highlights.get("conversation-find-current")?.size ?? 0,
    };
  });
}

test("Cmd/Ctrl+F searches inline in Chat and Topic while Cmd/Ctrl+K opens global search", async ({
  page,
}) => {
  const scope = realpathSync(mkdtempSync(join(tmpdir(), "lever-find-e2e-")));
  try {
    await createAgent(page, "Find Tester", scope);
    const isMac = await page.evaluate(() => navigator.platform.includes("Mac"));
    const findShortcut = isMac ? "Meta+f" : "Control+f";
    const globalShortcut = isMac ? "Meta+k" : "Control+k";

    await sendMainMessage(page, "main-only-token alpha first");
    await sendMainMessage(page, "alpha second ALPHA third");
    await sendTopicMessage(page, "topic starter topic-only-token");

    // 1. Cmd/Ctrl+F opens inline top-right find bar (not global dialog).
    await page.keyboard.press(findShortcut);
    await expect(page.getByRole("dialog", { name: "搜索 Lever" })).toHaveCount(
      0,
    );
    const chatFind = page.getByRole("searchbox", {
      name: "搜索当前对话…",
      exact: true,
    });
    await expect(chatFind).toBeVisible();
    await expect(chatFind).toBeFocused();

    // 2. Typing highlights matches in place and steps through occurrences.
    await chatFind.fill("alpha");
    const findRegion = page.getByRole("search", { name: "在当前会话中查找" });
    await expect(findRegion).toContainText(/\d+\s*\/\s*\d+/);
    await expect
      .poll(async () => (await highlightCounts(page)).all)
      .toBeGreaterThanOrEqual(3);
    await expect
      .poll(async () => (await highlightCounts(page)).current)
      .toBe(1);

    const counter = findRegion.locator("span.tabular-nums");
    const beforeStep = (await counter.innerText()).trim();
    await chatFind.press("Enter");
    await expect
      .poll(async () => (await counter.innerText()).trim())
      .not.toBe(beforeStep);
    await chatFind.press("Shift+Enter");
    await expect
      .poll(async () => (await counter.innerText()).trim())
      .toBe(beforeStep);

    // 3. Pressing Cmd/Ctrl+F again re-focuses and selects existing query.
    await page.locator(".chat-scroll").click();
    await page.keyboard.press(findShortcut);
    await expect(chatFind).toBeFocused();
    const selectedLength = await chatFind.evaluate(
      (el: HTMLInputElement) =>
        (el.selectionEnd ?? 0) - (el.selectionStart ?? 0),
    );
    expect(selectedLength).toBe("alpha".length);

    // 4. Esc closes find bar and clears highlights.
    await page.keyboard.press("Escape");
    await expect(chatFind).toHaveCount(0);
    await expect.poll(async () => (await highlightCounts(page)).all).toBe(0);

    // 5. Cmd/Ctrl+K still opens global Search Lever dialog.
    await page.keyboard.press(globalShortcut);
    await expect(
      page.getByRole("dialog", { name: "搜索 Lever" }),
    ).toBeVisible();
    await page.keyboard.press("Escape");
    await expect(page.getByRole("dialog", { name: "搜索 Lever" })).toHaveCount(
      0,
    );

    // 6. Expand inline Topic inside Chat and verify Cmd/Ctrl+F searches ONLY inside that topic.
    await page.locator(".topic-thread .topic-expand").first().click();
    await expect(page.locator(".chat-topic-view .topic-conversation")).toBeVisible();

    await page.keyboard.press(findShortcut);
    const inlineTopicFind = page.getByRole("searchbox", {
      name: "搜索当前话题…",
      exact: true,
    });
    await expect(inlineTopicFind).toBeVisible();
    await expect(inlineTopicFind).toBeFocused();
    await inlineTopicFind.fill("main-only-token");
    await expect(
      page.getByRole("search", { name: "在当前会话中查找" }),
    ).toContainText("0 / 0");
    await inlineTopicFind.fill("topic-only-token");
    await expect(
      page.getByRole("search", { name: "在当前会话中查找" }),
    ).toContainText(/1 \/ \d+/);
    await page.keyboard.press("Escape");
    await expect(inlineTopicFind).toHaveCount(0);
    await page.locator(".topic-collapse").first().click();
    await expect(page.locator(".chat-topic-view:visible")).toHaveCount(0);

    // 7. Open standalone Topic tab and verify Cmd/Ctrl+F searches ONLY inside that topic.
    await page.locator(".topic-thread .topic-reply-button").first().click();
    await expect(page.locator(".topic-conversation:visible")).toBeVisible();

    await page.keyboard.press(findShortcut);
    const topicFind = page.getByRole("searchbox", {
      name: "搜索当前话题…",
      exact: true,
    });
    await expect(topicFind).toBeVisible();
    await expect(topicFind).toBeFocused();

    // Parent chat keyword must NOT match inside topic.
    await topicFind.fill("main-only-token");
    const topicFindRegion = page.getByRole("search", {
      name: "在当前会话中查找",
    });
    await expect(topicFindRegion).toContainText("0 / 0");

    // Topic keyword DOES match inside topic.
    await topicFind.fill("topic-only-token");
    await expect(topicFindRegion).toContainText(/1 \/ \d+/);
    await expect
      .poll(async () => (await highlightCounts(page)).current)
      .toBe(1);

    await page.keyboard.press("Escape");
    await expect(topicFind).toHaveCount(0);
  } finally {
    rmSync(scope, { recursive: true, force: true });
  }
});

test("Inline find jumps to unloaded earlier history page without losing input focus", async ({
  page,
}) => {
  const scope = realpathSync(mkdtempSync(join(tmpdir(), "lever-find-page-")));
  try {
    await createAgent(page, "Paged Find Agent", scope);
    const isMac = await page.evaluate(() => navigator.platform.includes("Mac"));
    const findShortcut = isMac ? "Meta+f" : "Control+f";

    // Create first turn via UI so the chat is created and active.
    await sendMainMessage(page, "ancient-needle turn one");

    // Find active chatId from overview API.
    const chatId = await page.evaluate(async () => {
      const response = await fetch("/api/overview");
      const data = (await response.json()) as {
        agents: Array<{ id: string; name: string }>;
        chats: Array<{ id: string; agentId: string }>;
      };
      const agent = data.agents.find((a) => a.name === "Paged Find Agent");
      return data.chats.find((c) => c.agentId === agent?.id)?.id ?? "";
    });
    expect(chatId).toBeTruthy();

    // Send 15 more turns via API so turn #1 falls outside the initial 12-item page.
    for (let i = 2; i <= 16; i++) {
      await sendApiMessage(page, chatId, "main", "", `filler turn number ${i}`);
    }

    // Reload so the chat starts on the latest 12-item window (turn #1 is unloaded).
    await page.reload();
    const timeline = page.locator(".chat-scroll");
    await expect(timeline.getByText("filler turn number 16").first()).toBeVisible({
      timeout: 15_000,
    });
    await expect(timeline.getByText("ancient-needle turn one")).toHaveCount(0);

    // Press Cmd/Ctrl+F and search for the unloaded turn #1 keyword.
    await page.keyboard.press(findShortcut);
    const chatFind = page.getByRole("searchbox", {
      name: "搜索当前对话…",
      exact: true,
    });
    await expect(chatFind).toBeFocused();
    await chatFind.fill("ancient-needle");

    // Earlier history page loads automatically, reveals turn #1, highlights it, AND keeps focus in input!
    await expect(
      timeline.getByText("ancient-needle turn one").first(),
    ).toBeVisible({ timeout: 15_000 });
    await expect(chatFind).toBeFocused();
    await expect
      .poll(async () => (await highlightCounts(page)).current)
      .toBe(1);
  } finally {
    rmSync(scope, { recursive: true, force: true });
  }
});
