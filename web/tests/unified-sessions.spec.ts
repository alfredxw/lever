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

test("legacy all-sessions workspaces restore the main Chat, keep drafts separate and open Topics in the opposite pane", async ({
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

  // Older workspaces saved the aggregate tab. On restore the main Chat
  // must show both its continuous messages and its independent Topic cards.
  await page.evaluate(
    ({ agentId, chatId }) => {
      const workspaces = JSON.parse(
        localStorage.getItem("lever:workspaces") ?? "{}",
      );
      const id = `chats:${agentId}`;
      workspaces[agentId] = {
        tabs: [
          { id, kind: "chats", chatMode: "all", chatId, title: "全部会话" },
        ],
        selected: id,
      };
      localStorage.setItem("lever:workspaces", JSON.stringify(workspaces));
    },
    { agentId: agent.id, chatId: mainRun.chatId },
  );
  await page.reload();
  const agentButton = page.getByRole("button", {
    name: agent.name,
    exact: true,
  });
  await agentButton.click();

  const mainStrip = page.locator('.tab-strip[data-pane="main"]');
  const sideStrip = page.locator('.tab-strip[data-pane="side"]');
  const hubTab = mainStrip.getByRole("tab", { name: "对话", exact: true });
  const chat = page.locator(
    '.tab-panel[data-visible="true"][data-pane="main"]',
  );
  await expect(hubTab).toHaveAttribute("aria-selected", "true");
  await expect(chat.locator(".chat-scope-trigger")).toHaveCount(0);
  await expect(
    chat.locator(".run-content").filter({ hasText: "历史连续对话任务" }),
  ).toBeVisible();
  const topicCard = chat.locator(
    `.topic-thread[data-session-id="${topicRun.sessionId}"]`,
  );
  await expect(topicCard).toContainText("独立话题排查任务");

  const composer = chat.locator(".chat-composer-wrap .composer");
  const textbox = composer.getByRole("textbox", { name: "发送消息" });
  const mode = composer.getByRole("button", { name: "话题", exact: true });
  await expect(mode).toHaveAttribute("aria-pressed", "false");
  await mode.click();
  await textbox.fill("列表底部新发起的会话");
  await composer.getByRole("button", { name: "发送", exact: true }).click();
  const newCard = chat
    .locator(".topic-thread")
    .filter({ hasText: "列表底部新发起的会话" });
  await expect(newCard).toHaveAttribute("data-status", "completed");
  await expect(sideStrip).toHaveCount(0);
  await expect(hubTab).toHaveAttribute("aria-selected", "true");

  // Toggling the inline composer preserves the Topic reply and caret.
  const expand = topicCard.getByRole("button", { name: "在当前对话展开话题" });
  await expand.click();
  const reply = chat.getByRole("textbox", { name: "回复话题", exact: true });
  const create = chat.getByRole("textbox", { name: "新话题", exact: true });
  await reply.fill("继续核对");
  await reply.press("ArrowLeft");
  await reply.press("Alt+KeyT");
  await expect(create).toBeFocused();
  await expect(create).toHaveText("");
  await create.press("Alt+KeyT");
  await expect(reply).toBeFocused();
  await expect(reply).toHaveText("继续核对");
  await reply.press("Shift+ArrowLeft");
  expect(await page.evaluate(() => getSelection()?.toString())).toBe("核");

  // The Agent shortcut returns to the main Chat without moving the reply.
  await reply.press("Alt+KeyT");
  await expect(create).toBeFocused();
  await agentButton.hover();
  await page
    .getByRole("button", { name: `打开 ${agent.name} 的对话`, exact: true })
    .click();
  await expect(hubTab).toHaveAttribute("aria-selected", "true");
  await expect(reply).toHaveCount(0);
  await expect(textbox).toHaveText("");
  await textbox.fill("独立的列表草稿");
  await expand.click();
  await expect(reply).toHaveText("继续核对");
  await reply.fill("只属于这个话题");
  const collapse = chat.getByRole("button", { name: "收起并返回消息列表" });
  await collapse.click();
  await expect(textbox).toHaveText("独立的列表草稿");
  await expand.click();
  await expect(reply).toHaveText("只属于这个话题");
  await collapse.click();

  // Open a different card beside the main Chat and continue in its own session.
  await newCard.locator(".topic-open").click();
  await expect(sideStrip.getByRole("tab", { selected: true })).toContainText(
    "列表底部新发起的会话",
  );
  const topicView = page.locator(
    '.tab-panel[data-visible="true"][data-pane="side"] .topic-conversation',
  );
  await expect(topicView).toContainText("列表底部新发起的会话");
  await topicView
    .getByRole("textbox", { name: "回复话题", exact: true })
    .fill("在详情里继续追问");
  await topicView.getByRole("button", { name: "发送", exact: true }).click();
  await expect(
    topicView.locator(".run-content").filter({ hasText: "在详情里继续追问" }),
  ).toHaveAttribute("data-status", "completed");

  // Reload with the Chat on the right. Its cards should now open on the left.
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
    sideStrip.getByRole("tab", { name: "对话", exact: true }),
  ).toHaveAttribute("aria-selected", "true");
  await expect(mainStrip.getByRole("tab", { selected: true })).toContainText(
    "列表底部新发起的会话",
  );

  await page
    .locator(".topic-thread")
    .filter({ hasText: "独立话题排查任务" })
    .locator(".topic-open")
    .click();

  await expect(mainStrip.getByRole("tab", { selected: true })).toContainText(
    "独立话题排查任务",
  );
  await expect(
    sideStrip.getByRole("tab", { name: "对话", exact: true }),
  ).toBeVisible();
});

test("master resumes its main session after visiting a Topic and restores an unsent topic draft", async ({
  page,
}) => {
  await page.goto(context().url);
  await page.waitForURL((address) => !address.hash);
  const master = page
    .locator(".agent-contact .agent-select")
    .filter({ hasText: /^Lever$/i })
    .first();
  await master.click();
  const chat = page.locator(
    '.tab-panel[data-visible="true"][data-pane="main"]',
  );
  const composer = chat.locator(".chat-composer-wrap .composer");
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
  const card = chat.locator(
    `.topic-thread[data-session-id="${topic.sessionId}"]`,
  );
  await expect(card).toContainText("独立的主助手话题");
  await card.getByRole("button", { name: "在当前对话展开话题" }).click();
  await expect(chat.getByRole("textbox", { name: "回复话题" })).toBeFocused();
  await master.hover();
  await page
    .getByRole("button", { name: "打开 Lever 的对话", exact: true })
    .click();
  await expect(mode).toHaveAttribute("aria-pressed", "true");
  await mode.click();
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
