import { readFileSync } from "node:fs";
import { expect, test, type APIRequestContext } from "@playwright/test";
import type { Agent, Automation, Run } from "../src/api/types.gen";

function testFixture() {
  return JSON.parse(
    readFileSync(
      process.env.LEVER_TEST_CONTEXT ?? "../output/e2e/context.json",
      "utf8",
    ),
  ) as { url: string; scope: string };
}

async function waitRunStatus(
  request: APIRequestContext,
  runId: string,
  status: string,
) {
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
    .toBe(status);
}

test("session watch shows indicator in Agents sidebar and jumps to Automations from watch bar and menu", async ({
  page,
}) => {
  test.setTimeout(90_000);
  const { url, scope } = testFixture();
  await page.goto(url);
  await page.waitForURL((address) => !address.hash);

  const agentRes = await page.request.post("/api/agents", {
    data: {
      name: "Watch Indicator Agent",
      profile: {
        provider: "codex",
        roots: [{ id: "root", path: scope }],
        primaryRootId: "root",
      },
    },
  });
  expect(agentRes.ok()).toBeTruthy();
  const agent: Agent = await agentRes.json();

  // Seed a topic conversation.
  const topicRes = await page.request.post("/api/messages", {
    data: {
      commandId: crypto.randomUUID(),
      agentId: agent.id,
      operation: "topic",
      text: "Oncall watch topic check",
    },
  });
  expect(topicRes.ok()).toBeTruthy();
  const topicRun: Run = await topicRes.json();
  await waitRunStatus(page.request, topicRun.id, "completed");

  // Attach an active session-bound watch to this topic session.
  const watchName = "线上告警 Oncall 巡检";
  const watchRes = await page.request.post("/api/tasks/automations", {
    data: {
      name: watchName,
      prompt: "检查 Oncall 告警并汇报异常",
      trigger: {
        kind: "schedule",
        schedule: {
          intervalMinutes: 30,
          expiresAt: Math.floor(Date.now() / 1000) + 7 * 24 * 3600,
        },
      },
      destination: {
        mode: "session",
        agentId: agent.id,
        chatId: topicRun.chatId,
        sessionId: topicRun.sessionId,
      },
      sessionBound: true,
      notifyPolicy: "actionable",
      workItem: false,
    },
  });
  expect(watchRes.ok()).toBeTruthy();
  const watch: Automation = await watchRes.json();

  await page.reload();

  // 1. Expand the Agent group if needed and verify the topic sub-row shows the active watch indicator.
  const agentGroup = page.locator(`[data-agent-id="${agent.id}"]`);
  await expect(agentGroup).toBeVisible();
  const topicRow = agentGroup.locator(
    `.agent-activity-item[data-session-id="${topicRun.sessionId}"]`,
  );
  if (!(await topicRow.isVisible())) {
    await agentGroup.locator(".agent-activity-toggle").click();
  }
  await expect(topicRow).toBeVisible();
  await expect(topicRow).toHaveAttribute("data-watch", "active");
  await expect(
    topicRow.getByRole("img", { name: `盯盘中：${watchName}` }),
  ).toBeVisible();

  // Collapsed Agent header shows the active watch count badge.
  await agentGroup.locator(".agent-activity-toggle").click();
  await expect(
    agentGroup.locator(".agent-contact-status .agent-watch-count"),
  ).toBeVisible();

  // Re-expand and open the topic.
  await agentGroup.locator(".agent-activity-toggle").click();
  await topicRow.click();

  // 2. Unified capsule + action bar shows the watch capsule alongside Promote to work item on one row.
  const topicPanel = page.locator(".topic-conversation:visible");
  const contextBar = topicPanel.locator(".topic-context-bar");
  await expect(contextBar).toBeVisible();
  await expect(topicPanel.locator(".topic-promote-bar")).toHaveCount(0);
  const jumpButton = contextBar.getByRole("button", {
    name: `在自动化中查看「${watchName}」`,
  });
  const promoteButton = contextBar.getByRole("button", {
    name: "转为工作项",
    exact: true,
  });
  await expect(jumpButton).toBeVisible();
  await expect(promoteButton).toBeVisible();
  await expect(jumpButton).toContainText(watchName);
  await expect(jumpButton).toContainText("每 30 分钟");
  const jumpBox = await jumpButton.boundingBox();
  const promoteBox = await promoteButton.boundingBox();
  expect(jumpBox).not.toBeNull();
  expect(promoteBox).not.toBeNull();
  expect(
    Math.abs(
      jumpBox!.y + jumpBox!.height / 2 - (promoteBox!.y + promoteBox!.height / 2),
    ),
  ).toBeLessThanOrEqual(6);
  expect(promoteBox!.x).toBeGreaterThan(jumpBox!.x + jumpBox!.width);

  // Click jump -> navigates to Automations, expands Session watches, and selects this watch.
  await jumpButton.click();
  const planSidebar = page.locator("#automation-sidebar");
  await expect(planSidebar).toBeVisible();
  const watchNavBtn = planSidebar.getByTitle(watchName);
  await expect(watchNavBtn).toBeVisible();
  await expect(watchNavBtn).toHaveAttribute("aria-current", "page");
  const detail = page.getByRole("article");
  await expect(
    detail.getByRole("heading", { name: watchName }),
  ).toBeVisible();

  // 3. Return to Agents, verify Recent tab also shows the watch indicator, and context menu jumps too.
  const nav = page.getByRole("navigation", { name: "主导航" });
  await nav.getByRole("button", { name: "智能体", exact: true }).click();
  await expect(topicRow).toHaveAttribute("data-watch", "active");

  await page.getByRole("tab", { name: "最近", exact: true }).click();
  const recentRow = page.locator(
    `.recent-conversation[data-session-id="${topicRun.sessionId}"]`,
  );
  await expect(recentRow).toBeVisible();
  await expect(recentRow).toHaveAttribute("data-watch", "active");
  await page.getByRole("tab", { name: "全部", exact: true }).click();

  // Context menu on watched conversation jumps directly to Automations.
  await topicRow.click({ button: "right" });
  await page.getByRole("menuitem", { name: "前往自动化查看盯盘" }).click();
  await expect(planSidebar.getByTitle(watchName)).toHaveAttribute(
    "aria-current",
    "page",
  );

  // 4. Pause watch -> Agents sub-list indicator switches from active to paused; deleting removes it.
  await nav.getByRole("button", { name: "智能体", exact: true }).click();
  await page.getByRole("button", { name: "暂停盯盘" }).click();
  await expect(topicRow).toHaveAttribute("data-watch", "paused");

  await page.getByRole("button", { name: "停止并移除盯盘" }).click();
  await expect(topicRow).not.toHaveAttribute("data-watch");
  await expect(jumpButton).toHaveCount(0);
  await expect(contextBar).toHaveCount(0);

  // Without watches or toolbar, Promote to work item stays accessible as a quiet floating corner button.
  const floatingPromote = topicPanel
    .locator(".topic-floating-actions")
    .getByRole("button", { name: "转为工作项", exact: true });
  await expect(floatingPromote).toBeVisible();
  await floatingPromote.click();
  await expect(
    page.getByRole("button", { name: "创建工作项", exact: true }),
  ).toBeVisible();
});
