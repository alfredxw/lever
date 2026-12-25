import { readFileSync } from "node:fs";
import { expect, test } from "@playwright/test";
import type { Agent, Chat, ChatView, Overview } from "../src/api/types.gen";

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

test("forward message targets the chosen agent's canonical main chat for new topics or main thread and navigates via toast", async ({
  page,
}) => {
  const { url } = context();
  await page.goto(url);
  const baseOverview = (await (
    await page.request.get(`/api/overview`)
  ).json()) as Overview;
  const templateProfile = baseOverview.agents[0].profile;

  const createAgentApi = async (name: string) => {
    const res = await page.request.post(`/api/agents`, {
      data: { name, profile: templateProfile },
    });
    expect(res.ok()).toBeTruthy();
    return (await res.json()) as Agent;
  };

  const sourceAgent = await createAgentApi("转发来源");
  const targetAgent = await createAgentApi("转发接收者");

  // Seed one completed message in sourceAgent's chat so we have a message to forward.
  const sourceChatRes = await page.request.post(`/api/chats`, {
    data: { agentId: sourceAgent.id, title: "来源对话" },
  });
  expect(sourceChatRes.ok()).toBeTruthy();
  const sourceChat = (await sourceChatRes.json()) as Chat;

  await page.goto(url);
  await page
    .getByRole("button", { name: sourceAgent.name, exact: true })
    .first()
    .click();
  const composer = page.locator(".chat-composer-wrap");
  const topicToggle = composer.getByRole("button", { name: "话题", exact: true });
  if ((await topicToggle.getAttribute("aria-pressed")) === "true") {
    await topicToggle.click();
  }
  await composer
    .getByRole("textbox", { name: "发送消息", exact: true })
    .fill("请检查这段 **原始内容**。");
  await composer.getByRole("button", { name: "发送", exact: true }).click();
  const sourceRunEl = page.locator(".run-content").first();
  await expect(sourceRunEl).toHaveAttribute("data-status", "completed");
  const sourceRunId = await sourceRunEl.getAttribute("data-run-id");
  expect(sourceRunId).toBeTruthy();

  const sourceView = (await (
    await page.request.get(`/api/chats/${sourceChat.id}`)
  ).json()) as ChatView;
  const sourceRun = sourceView.runs.find((item) => item.id === sourceRunId)!;
  const sourceOutput = sourceRun.items
    .filter((item) => item.kind === "text")
    .map((item) => item.text)
    .join("\n\n");

  const answer = sourceRunEl.locator(".agent-message");

  // 1. Forward to targetAgent (no existing chats yet) -> default "新建话题" mode, no target-chat picker, retry-safe, stays in source chat.
  await answer.getByRole("button", { name: "转发消息", exact: true }).click();
  const dialog = page.getByRole("dialog", { name: "转发消息", exact: true });
  await expect(
    dialog.getByRole("button", { name: "转发", exact: true }),
  ).toBeDisabled();
  await expect(
    dialog.getByRole("radio", { name: "新建话题", exact: true }),
  ).toHaveAttribute("aria-checked", "true");
  await expect(
    dialog.getByRole("radio", { name: "主对话", exact: true }),
  ).toBeVisible();
  await expect(
    dialog.getByRole("button", { name: "目标对话", exact: true }),
  ).toHaveCount(0);

  await dialog.getByRole("button", { name: "转发给", exact: true }).click();
  await page.getByRole("option", { name: targetAgent.name, exact: true }).click();
  await expect(
    dialog.getByRole("button", { name: "目标对话", exact: true }),
  ).toHaveCount(0);
  await dialog
    .getByRole("textbox", { name: "留言（可选）", exact: true })
    .fill("请从维护成本的角度复核。\n保留原文上下文。");

  // Drop the first response after the server processes it; retrying must be idempotent.
  await page.route("**/api/messages", async (route) => {
    await route.fetch();
    await route.abort("failed");
  });
  await dialog.getByRole("button", { name: "转发", exact: true }).click();
  await expect(dialog.getByRole("alert")).toBeVisible();
  await page.unroute("**/api/messages");
  await dialog.getByRole("button", { name: "转发", exact: true }).click();
  await expect(dialog).not.toBeVisible();

  // User stays on the source conversation and gets a toast with action.
  await expect(answer).toBeVisible();
  await expect(
    page.getByText(`已转发到 ${targetAgent.name} 的新话题`),
  ).toBeVisible();

  const overview1 = (await (
    await page.request.get(`/api/overview`)
  ).json()) as Overview;
  const targetChats1 = overview1.chats.filter(
    (chat) => chat.agentId === targetAgent.id,
  );
  expect(targetChats1).toHaveLength(1);
  expect(targetChats1[0].title).not.toBe("转发消息");
  const canonicalTargetChat = targetChats1[0];
  const targetView1 = (await (
    await page.request.get(`/api/chats/${canonicalTargetChat.id}`)
  ).json()) as ChatView;
  expect(targetView1.sessions.filter((s) => s.kind === "topic")).toHaveLength(1);
  expect(targetView1.runs).toHaveLength(1);
  expect(targetView1.runs[0].operation).toBe("topic");
  expect(targetView1.runs[0].quote).toEqual({
    runId: sourceRun.id,
    role: "assistant",
    author: sourceAgent.name,
    text: sourceOutput,
  });

  // 2. Forwarding a second time to targetAgent opens another Topic on its canonical main Chat without showing any Target Chat picker.
  await answer.getByRole("button", { name: "转发消息", exact: true }).click();
  const dialog2 = page.getByRole("dialog", { name: "转发消息", exact: true });
  await dialog2.getByRole("button", { name: "转发给", exact: true }).click();
  await page.getByRole("option", { name: targetAgent.name, exact: true }).click();
  await expect(
    dialog2.getByRole("button", { name: "目标对话", exact: true }),
  ).toHaveCount(0);
  await dialog2
    .getByRole("textbox", { name: "留言（可选）", exact: true })
    .fill("按安全视角再核查一次。");
  await dialog2.screenshot({
    path: "../output/e2e/forward-dialog-light.png",
    animations: "disabled",
  });

  // Capture dark mode screenshot too for visual review.
  await page.evaluate(() => document.documentElement.classList.add("dark"));
  await dialog2.screenshot({
    path: "../output/e2e/forward-dialog-dark.png",
    animations: "disabled",
  });
  await page.evaluate(() => document.documentElement.classList.remove("dark"));

  await dialog2.getByRole("button", { name: "转发", exact: true }).click();
  await expect(dialog2).not.toBeVisible();

  const targetView2 = (await (
    await page.request.get(`/api/chats/${canonicalTargetChat.id}`)
  ).json()) as ChatView;
  expect(targetView2.sessions.filter((s) => s.kind === "topic")).toHaveLength(
    2,
  );
  expect(
    targetView2.runs.some((run) => run.input === "按安全视角再核查一次。"),
  ).toBe(true);

  // Clicking "查看话题" in the frontmost toast opens that newly created topic directly.
  await page
    .locator('[data-sonner-toast][data-front="true"]')
    .getByRole("button", { name: "查看话题", exact: true })
    .click();
  const openedTopicRun = page.locator(".run-content:visible");
  await expect(openedTopicRun).toHaveCount(1);
  await expect(openedTopicRun).toHaveAttribute("data-status", "completed");
  await expect(
    openedTopicRun.locator(".user-message .message-quote"),
  ).toContainText(`回复 ${sourceAgent.name}`);

  // 3. Switch to "主对话" mode -> lands directly in targetAgent's canonical main Chat (no duplicate Chat created).
  await openedTopicRun
    .getByRole("button", { name: "转发消息", exact: true })
    .first()
    .click();
  const dialog3 = page.getByRole("dialog", { name: "转发消息", exact: true });
  await dialog3.getByRole("button", { name: "转发给", exact: true }).click();
  await page.getByRole("option", { name: targetAgent.name, exact: true }).click();
  await dialog3.getByRole("radio", { name: "主对话", exact: true }).click();
  await expect(
    dialog3.getByRole("button", { name: "目标对话", exact: true }),
  ).toHaveCount(0);
  await dialog3
    .getByRole("textbox", { name: "留言（可选）", exact: true })
    .fill("在主对话里排查边界条件。");
  await dialog3.getByRole("button", { name: "转发", exact: true }).click();
  await expect(dialog3).not.toBeVisible();
  await expect(
    page.getByText(`已转发到 ${targetAgent.name} 的主对话`),
  ).toBeVisible();

  const overview3 = (await (
    await page.request.get(`/api/overview`)
  ).json()) as Overview;
  const targetChats3 = overview3.chats.filter(
    (chat) => chat.agentId === targetAgent.id,
  );
  expect(targetChats3).toHaveLength(1);
  expect(targetChats3[0].id).toBe(canonicalTargetChat.id);
  const targetView3 = (await (
    await page.request.get(`/api/chats/${canonicalTargetChat.id}`)
  ).json()) as ChatView;
  expect(
    targetView3.runs.some(
      (run) =>
        run.operation === "main" && run.input === "在主对话里排查边界条件。",
    ),
  ).toBe(true);

  // Clicking "查看对话" in the frontmost toast opens the target Agent's canonical main Chat.
  await page
    .locator('[data-sonner-toast][data-front="true"]')
    .getByRole("button", { name: "查看对话", exact: true })
    .click();
  await expect(
    page.locator(".run-content:visible", {
      hasText: "在主对话里排查边界条件。",
    }),
  ).toBeVisible();
});
