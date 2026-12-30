import { expect, test } from "@playwright/test";
import { readFileSync } from "node:fs";
import type { Agent, Run } from "../src/api/types.gen";

function context() {
  return JSON.parse(
    readFileSync(
      process.env.LEVER_TEST_CONTEXT ?? "../output/e2e/context.json",
      "utf8",
    ),
  ) as { url: string; scope: string };
}

async function waitRunCompleted(
  page: import("@playwright/test").Page,
  runId: string,
) {
  await expect
    .poll(async () => {
      const res = await page.request.get("/api/overview");
      if (!res.ok()) return "";
      const overview = (await res.json()) as { runs?: Run[] };
      const live = overview.runs?.find((r) => r.id === runId);
      return live ? live.status : "settled";
    })
    .toBe("settled");
}

test("unified all-sessions hub merges main and topic sessions, stays in list on send, and opens sessions symmetrically", async ({
  page,
}) => {
  const { url, scope } = context();
  await page.goto(url);
  await page.waitForURL((address) => !address.hash);

  const created = await page.request.post("/api/agents", {
    data: {
      name: "统一会话测试",
      profile: {
        provider: "codex",
        model: "gpt-test",
        effort: "medium",
        permission: "auto",
        instructions: "",
        roots: [{ id: "root", path: scope }],
        primaryRootId: "root",
        skills: [],
        delegations: [],
      },
    },
  });
  expect(created.ok()).toBeTruthy();
  const agent = (await created.json()) as Agent;

  // Seed one legacy continuous chat (main session) and one topic session in the same chat.
  const mainSend = await page.request.post("/api/messages", {
    data: {
      commandId: "cmd-seed-main",
      agentId: agent.id,
      operation: "main",
      text: "历史连续对话任务",
      selection: { provider: "codex", model: "gpt-test", effort: "medium" },
      attachmentIds: [],
    },
  });
  expect(mainSend.ok()).toBeTruthy();
  const mainRun = (await mainSend.json()) as Run;
  await waitRunCompleted(page, mainRun.id);

  const topicSend = await page.request.post("/api/messages", {
    data: {
      commandId: "cmd-seed-topic",
      chatId: mainRun.chatId,
      operation: "topic",
      text: "独立话题排查任务",
      selection: { provider: "codex", model: "gpt-test", effort: "medium" },
      attachmentIds: [],
    },
  });
  expect(topicSend.ok()).toBeTruthy();
  const topicRun = (await topicSend.json()) as Run;
  await waitRunCompleted(page, topicRun.id);

  await page.reload();
  await page.getByRole("button", { name: agent.name, exact: true }).click();

  const mainStrip = page.locator('.tab-strip[data-pane="main"]');
  const sideStrip = page.locator('.tab-strip[data-pane="side"]');

  // 1. Hub tab is titled "全部会话" and hides the redundant scope dropdown/label inside the strip.
  const hubTab = mainStrip.getByRole("tab", { name: "全部会话", exact: true });
  await expect(hubTab).toHaveAttribute("aria-selected", "true");
  await expect(page.locator(".chat-active-strip.is-filters-only")).toBeVisible();
  await expect(page.locator(".chat-scope-trigger")).toHaveCount(0);

  // 2. Both the legacy main session and topic session render together as unified cards.
  const mainCard = page
    .locator(".topic-thread")
    .filter({ hasText: "历史连续对话任务" });
  const topicCard = page
    .locator(".topic-thread")
    .filter({ hasText: "独立话题排查任务" });
  await expect(mainCard).toBeVisible();
  await expect(topicCard).toBeVisible();

  // 3. Bottom composer in "全部会话" has no obsolete Topic/Chat mode toggle and stays in list after sending.
  const hubComposer = page.locator(".chat-composer-wrap:visible .composer");
  await expect(hubComposer.locator(".composer-mode-button")).toHaveCount(0);
  const textbox = hubComposer.getByRole("textbox", { name: "发送消息" });
  await textbox.fill("列表底部新发起的会话");
  await hubComposer.getByRole("button", { name: "发送", exact: true }).click();

  const newCard = page
    .locator(".topic-thread")
    .filter({ hasText: "列表底部新发起的会话" });
  await expect(newCard).toHaveAttribute("data-status", "completed");
  // Stayed in "全部会话" list — no side pane opened automatically.
  await expect(sideStrip).toHaveCount(0);
  await expect(hubTab).toHaveAttribute("aria-selected", "true");

  // The zoom control follows visits, not the newest message. A reply may
  // continue in an empty list, but list-native text never becomes a reply.
  const zoom = page.locator('.tab-panel[data-visible="true"] .composer-topic-zoom');
  await expect(zoom).toBeDisabled();
  await topicCard.getByRole("button", { name: "在当前对话展开话题" }).click();
  const inline = page.locator(".chat-topic-detail:visible");
  const reply = inline.getByRole("textbox", { name: "回复话题" });
  await expect(zoom).toHaveAttribute("aria-expanded", "true");
  await expect(zoom).toHaveText("");
  await page.mouse.move(0, 0);
  await expect(zoom).toHaveCSS("background-color", "rgba(0, 0, 0, 0)");
  await expect(inline.locator(".composer-new-topic-toggle")).toHaveCount(0);
  await reply.fill("继续核对");
  await reply.press("ArrowLeft");
  await zoom.click();
  await expect(textbox).toBeFocused();
  await expect(textbox).toHaveText("继续核对");
  await expect(zoom).toHaveAttribute("title", /独立话题排查任务/);
  await textbox.press("Shift+ArrowLeft");
  expect(await page.evaluate(() => getSelection()?.toString())).toBe("核");
  await textbox.press("Alt+KeyT");
  await expect(reply).toHaveText("继续核对");

  // The Agent shortcut opens the list without moving the reply into a new topic.
  await page.getByRole("button", { name: agent.name, exact: true }).hover();
  await page
    .getByRole("button", { name: `打开 ${agent.name} 的对话`, exact: true })
    .click();
  await expect(hubTab).toHaveAttribute("aria-selected", "true");
  await expect(inline).toBeHidden();
  await expect(textbox).toBeVisible();
  await expect(textbox).toHaveText("");
  await textbox.fill("独立的列表草稿");
  await zoom.click();
  await expect(reply).toHaveText("继续核对");
  await reply.fill("只属于这个话题");
  await zoom.click();
  await expect(textbox).toHaveText("独立的列表草稿");
  await zoom.click();
  await expect(reply).toHaveText("只属于这个话题");
  await zoom.click();

  // 4. Opening the legacy main session card opens it as a unified TopicConversation in the opposite (right) pane.
  await mainCard.locator(".topic-open").click();
  await expect(sideStrip).toBeVisible();
  const openedMainTab = sideStrip.getByRole("tab", { selected: true });
  await expect(openedMainTab).toContainText("历史连续对话任务");
  const topicView = page.locator(".topic-conversation:visible");
  await expect(topicView).toBeVisible();
  await expect(topicView).toContainText("历史连续对话任务");

  // Replying inside the opened main session works seamlessly.
  const replyBox = topicView.getByRole("textbox", { name: "回复话题", exact: true });
  await replyBox.fill("在统一详情里继续追问连续对话");
  await topicView.getByRole("button", { name: "发送", exact: true }).click();
  await expect(
    topicView
      .locator(".run-content")
      .filter({ hasText: "在统一详情里继续追问连续对话" }),
  ).toHaveAttribute("data-status", "completed");

  // 5. Place "全部会话" in the right (side) pane with the opened main session in the left (main) pane, then reload:
  //    - Reload preserves "全部会话" in the right pane and the session tab in the left pane.
  //    - Clicking another session card inside right-pane "全部会话" opens it in the opposite (left / main) pane.
  await page.evaluate((agentId) => {
    const raw = localStorage.getItem("lever:workspaces");
    if (!raw) return;
    const stored = JSON.parse(raw) as Record<
      string,
      {
        tabs?: Array<Record<string, unknown>>;
        selected?: string;
        sideSelected?: string;
        sideVisible?: boolean;
        activePane?: string;
      }
    >;
    const key = Object.keys(stored).find(
      (k) => k === agentId || k.endsWith(`:${agentId}`),
    );
    if (!key || !stored[key]?.tabs) return;
    const hub = stored[key].tabs!.find((tab) => tab.kind === "chats");
    const sessionTab = stored[key].tabs!.find((tab) => tab.kind === "topic");
    if (!hub || !sessionTab) return;
    stored[key] = {
      ...stored[key],
      tabs: [
        { ...sessionTab, pane: "main" },
        { ...hub, pane: "side" },
      ],
      selected: String(sessionTab.id),
      sideSelected: String(hub.id),
      sideVisible: true,
      activePane: "side",
    };
    localStorage.setItem("lever:workspaces", JSON.stringify(stored));
  }, agent.id);

  await page.reload();
  await page.getByRole("button", { name: agent.name, exact: true }).click();

  await expect(
    sideStrip.getByRole("tab", { name: "全部会话", exact: true }),
  ).toHaveAttribute("aria-selected", "true");
  await expect(mainStrip.getByRole("tab", { selected: true })).toContainText(
    "历史连续对话任务",
  );

  // Click a session card inside the right-pane "全部会话" -> opens in the left (main) pane!
  await page
    .locator(".topic-thread")
    .filter({ hasText: "独立话题排查任务" })
    .locator(".topic-open")
    .click();

  await expect(mainStrip.getByRole("tab", { selected: true })).toContainText(
    "独立话题排查任务",
  );
  await expect(
    sideStrip.getByRole("tab", { name: "全部会话", exact: true }),
  ).toBeVisible();
});

test("master defaults to continuous chat, keeps topics inline and can return from all sessions", async ({
  page,
}) => {
  await page.goto(context().url);
  await page.waitForURL((address) => !address.hash);
  const master = page
    .locator(".agent-contact .agent-select")
    .filter({ hasText: /^Lever$/i })
    .first();
  await master.click();
  const composer = page.locator(".workbench .composer:visible").first();
  const mode = composer.locator(".composer-mode-button");
  const send = async (text: string) => {
    await composer.getByRole("textbox", { name: "发送消息" }).fill(text);
    const response = page.waitForResponse(
      (res) =>
        res.url().endsWith("/api/messages") &&
        res.request().method() === "POST",
    );
    await composer.getByRole("button", { name: "发送", exact: true }).click();
    const result = await response;
    expect(result.ok()).toBeTruthy();
    const run = (await result.json()) as Run;
    await waitRunCompleted(page, run.id);
    return run;
  };
  await expect(mode).toHaveAttribute("aria-pressed", "false");
  const first = await send("主对话第一条");
  expect(first.operation).toBe("main");
  await expect(mode).toHaveAttribute("aria-pressed", "false");
  await mode.click();
  const topic = await send("独立的主助手话题");
  expect(topic.operation).toBe("topic");
  expect(topic.chatId).toBe(first.chatId);
  await expect(
    page.locator(".topic-thread").filter({ hasText: "独立的主助手话题" }),
  ).toBeVisible();
  await page.getByRole("button", { name: "返回全部会话" }).click();
  await expect(mode).toHaveCount(0);
  await master.click();
  await expect(mode).toHaveAttribute("aria-pressed", "false");
  const next = await send("继续刚才的主对话");
  expect(next.sessionId).toBe(first.sessionId);
  await mode.click();
  await composer
    .getByRole("textbox", { name: "发送消息" })
    .fill("保留话题草稿");
  await page.reload();
  await master.click();
  await expect(mode).toHaveAttribute("aria-pressed", "true");
  await expect(
    composer.getByRole("textbox", { name: "发送消息" }),
  ).toContainText("保留话题草稿");
});
