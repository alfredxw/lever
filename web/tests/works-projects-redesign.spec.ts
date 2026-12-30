import { mkdirSync, readFileSync } from "node:fs";
import { expect, test } from "@playwright/test";
import type { Agent, Issue, Project, TaskNote } from "../src/api/types.gen";

function taskFixture() {
  return JSON.parse(
    readFileSync(
      process.env.LEVER_TEST_CONTEXT ?? "../output/e2e/context.json",
      "utf8",
    ),
  ) as { url: string; scope: string; otherScope: string };
}

test("Works project tree, standalone free notes, Global Review ledger, and Master 3-step triage", async ({
  page,
}) => {
  const { url, scope } = taskFixture();
  await page.goto(url);
  await page.waitForURL((address) => !address.hash);

  // 1. Seed a real Project, an Agent bound to that Project, a standalone Free Note, and triage + todo issues.
  const projectRes = await page.request.post("/api/projects", {
    data: {
      name: "Lever iOS",
      roots: [{ id: "root-ios", path: scope }],
      primaryRootId: "root-ios",
    },
  });
  expect(projectRes.ok()).toBeTruthy();
  const project: Project = await projectRes.json();

  const agentRes = await page.request.post("/api/agents", {
    data: {
      name: "iOS 架构师",
      profile: {
        provider: "codex",
        model: "gpt-test",
        permission: "ask",
        projectId: project.id,
        primaryRootId: "root-ios",
        roots: [{ id: "root-ios", path: scope }],
      },
    },
  });
  expect(agentRes.ok()).toBeTruthy();
  const iosAgent: Agent = await agentRes.json();

  const freeNoteRes = await page.request.post("/api/tasks/notes", {
    data: {
      id: crypto.randomUUID(),
      title: "随手记 · 架构想法",
      markdown: "# 随手记\n\n保持笔记自由独立组织。\n",
    },
  });
  expect(freeNoteRes.ok()).toBeTruthy();
  const freeNote: TaskNote = await freeNoteRes.json();

  const canonicalRes = await page.request.post("/api/tasks/issues", {
    data: {
      sourceKind: "manual",
      title: "统一推送 token 刷新锁",
      body: "确保多并发 401 响应只触发一次 refresh。",
      project: project.name,
      priority: "high",
      assigneeAgentId: iosAgent.id,
      status: "todo",
    },
  });
  expect(canonicalRes.ok()).toBeTruthy();
  const canonicalIssue: Issue = await canonicalRes.json();

  const triageRes = await page.request.post("/api/tasks/issues", {
    data: {
      sourceKind: "manual",
      title: "冷启动白屏偶现排查",
      body: "用户反馈 iOS 18 偶发启动白屏 2 秒。",
      project: project.name,
      priority: "urgent",
      assigneeAgentId: iosAgent.id,
      status: "triage",
    },
  });
  expect(triageRes.ok()).toBeTruthy();
  const triageIssue: Issue = await triageRes.json();

  const cancelTargetRes = await page.request.post("/api/tasks/issues", {
    data: {
      sourceKind: "manual",
      title: "旧版 iPad 横屏兼容补丁",
      project: project.name,
      status: "todo",
    },
  });
  expect(cancelTargetRes.ok()).toBeTruthy();
  const cancelTarget: Issue = await cancelTargetRes.json();

  await page.reload();
  await page.waitForURL((address) => !address.hash);

  // 2. Verify Works page: Project tree has fixed "需求列表" + "看板", while "笔记" keeps standalone free notes.
  const primary = page.getByRole("navigation", { name: "主导航" });
  await primary.getByRole("button", { name: "工作", exact: true }).click();

  const sidebar = page.locator("#task-sidebar");
  await expect(sidebar).toBeVisible();
  await expect(
    sidebar.getByRole("button", { name: "全局回顾", exact: true }),
  ).toBeVisible();
  await expect(
    sidebar.getByRole("button", { name: "正在消费", exact: true }),
  ).toBeVisible();

  const projectNode = sidebar.locator(".task-project-node").filter({
    hasText: project.name,
  });
  await expect(projectNode).toBeVisible();
  await expect(
    projectNode.getByRole("button", { name: "需求列表", exact: true }),
  ).toBeVisible();
  await expect(
    projectNode.getByRole("button", { name: "看板", exact: true }),
  ).toBeVisible();

  // Standalone free note lives independently in the "笔记" section (NOT inside the project tree).
  await expect(
    projectNode.getByRole("button", { name: freeNote.title, exact: true }),
  ).toHaveCount(0);
  await expect(
    sidebar.getByRole("button", { name: freeNote.title, exact: true }),
  ).toBeVisible();

  // Open Project's fixed 需求列表 -> breadcrumb shows "Lever iOS / 需求列表", task is listed.
  await projectNode.getByRole("button", { name: "需求列表", exact: true }).click();
  await expect(page.locator(".task-board-breadcrumb")).toContainText(project.name);
  await expect(page.locator(".task-board-breadcrumb")).toContainText("需求列表");
  await expect(page.locator(".task-list-view")).toContainText(canonicalIssue.title);

  // Open Project's default 看板 -> shows Kanban columns.
  await projectNode.getByRole("button", { name: "看板", exact: true }).click();
  await expect(page.locator(".task-board-breadcrumb")).toContainText("看板");
  await expect(page.locator(".task-board-columns")).toContainText(canonicalIssue.title);

  // 3. Freely create a Project Note and a Custom Board View under the project.
  await projectNode
    .getByRole("button", { name: "添加笔记或视图…", exact: true })
    .click();
  const subDialog = page.getByRole("dialog", { name: `添加到「${project.name}」` });
  await expect(subDialog).toBeVisible();
  await subDialog.getByRole("textbox").fill("发版检查清单");
  await subDialog.getByRole("button", { name: "创建笔记", exact: true }).click();
  await expect(subDialog).toBeHidden();
  await expect(
    projectNode.getByRole("button", { name: "发版检查清单", exact: true }),
  ).toBeVisible();

  await projectNode
    .getByRole("button", { name: "添加笔记或视图…", exact: true })
    .click();
  await subDialog.getByRole("radio", { name: "新看板视图" }).click();
  await subDialog.getByRole("textbox").fill("发版追踪看板");
  await subDialog.getByRole("button", { name: "创建视图", exact: true }).click();
  await expect(subDialog).toBeHidden();
  await expect(
    projectNode.getByRole("button", { name: "发版追踪看板", exact: true }),
  ).toBeVisible();
  await expect(page.locator(".task-board-breadcrumb")).toContainText("发版追踪看板");

  // 3b. Move a standalone Free Note into the Project, then move it back to Free Notes.
  const freeNoteRow = sidebar
    .locator(".task-saved-view-row")
    .filter({ hasText: freeNote.title });
  await freeNoteRow.hover();
  await freeNoteRow.getByRole("button", { name: "文档操作" }).click();
  await page.getByRole("menuitem", { name: "归入项目…" }).hover();
  await page.getByRole("menuitem", { name: project.name, exact: true }).click();
  await expect(
    projectNode.getByRole("button", { name: freeNote.title, exact: true }),
  ).toBeVisible();

  const movedNoteRow = projectNode
    .locator(".task-saved-view-row")
    .filter({ hasText: freeNote.title });
  await movedNoteRow.hover();
  await movedNoteRow.getByRole("button", { name: "文档操作" }).click();
  await page.getByRole("menuitem", { name: "移至自由笔记" }).click();
  await expect(
    projectNode.getByRole("button", { name: freeNote.title, exact: true }),
  ).toHaveCount(0);
  await expect(
    sidebar.getByRole("button", { name: freeNote.title, exact: true }),
  ).toBeVisible();

  // 4. Cancel an issue with reason from BoardTaskDetail, then verify it appears in 全局回顾 and can be reopened.
  await projectNode.getByRole("button", { name: "需求列表", exact: true }).click();
  const cancelRow = page
    .locator(".task-list-row")
    .filter({ hasText: cancelTarget.title });
  await cancelRow.locator(".task-list-row-open").click();
  const detailDialog = page.getByRole("dialog", { name: cancelTarget.title });
  await detailDialog.getByRole("button", { name: "取消", exact: true }).click();
  await detailDialog.getByRole("button", { name: "暂不做", exact: true }).click();
  await detailDialog.getByRole("button", { name: "确认取消", exact: true }).click();
  await expect(detailDialog.locator(".task-detail-decision-banner")).toContainText(
    "暂不做",
  );
  await detailDialog.getByRole("button", { name: "关闭任务详情" }).click();

  // Verify Global Review shows the cancelled item + reason, and capture visual verification screenshots!
  await sidebar.getByRole("button", { name: "全局回顾", exact: true }).click();
  await expect(page.locator(".task-review-page")).toContainText(cancelTarget.title);
  await expect(page.locator(".task-review-page")).toContainText("暂不做");

  mkdirSync("../output/e2e-verify", { recursive: true });
  await page.screenshot({ path: "../output/e2e-verify/works-review-light.png" });

  // Switch back to Project Kanban for settled Light & Dark screenshots.
  await projectNode.getByRole("button", { name: "看板", exact: true }).click();
  await page.screenshot({ path: "../output/e2e-verify/works-project-kanban-light.png" });

  await page.evaluate(() => document.documentElement.classList.add("dark"));
  await page.waitForTimeout(260);
  await page.screenshot({ path: "../output/e2e-verify/works-project-kanban-dark.png" });
  await page.evaluate(() => document.documentElement.classList.remove("dark"));
  await page.waitForTimeout(260);

  // Reopen cancelled item from Global Review.
  await sidebar.getByRole("button", { name: "全局回顾", exact: true }).click();
  const reviewRow = page
    .locator(".task-review-row")
    .filter({ hasText: cancelTarget.title });
  await reviewRow.getByRole("button", { name: "重新打开", exact: true }).click();
  await expect(reviewRow).toHaveCount(0);

  // 5. Verify decoupled header Attention Inbox opens expanded triage controls for work items!
  await primary.getByRole("button", { name: "智能体", exact: true }).click();
  await page.locator(".sidebar-header-inbox").click();
  await page
    .locator(".master-triage-row")
    .filter({ hasText: triageIssue.title })
    .locator(".master-triage-row-line")
    .click();
  const decisionCard = page
    .locator(".decision-card")
    .filter({ hasText: triageIssue.title });
  await expect(decisionCard).toBeVisible();
  await expect(
    decisionCard.getByRole("button", {
      name: `让 ${iosAgent.name} 出方案`,
      exact: true,
    }),
  ).toBeVisible();
  await expect(
    decisionCard.getByRole("button", { name: "延后决定", exact: true }),
  ).toBeVisible();
  await expect(
    decisionCard.getByRole("button", { name: "标重复", exact: true }),
  ).toBeVisible();
  await expect(
    decisionCard.getByRole("button", { name: "取消", exact: true }),
  ).toBeVisible();

  await page.screenshot({ path: "../output/e2e-verify/agents-master-triage-light.png" });
  await page.evaluate(() => document.documentElement.classList.add("dark"));
  await page.waitForTimeout(260);
  await page.screenshot({ path: "../output/e2e-verify/agents-master-triage-dark.png" });
  await page.evaluate(() => document.documentElement.classList.remove("dark"));
  await page.waitForTimeout(260);

  // Verify zero focus rings on decision card buttons.
  const planBtn = decisionCard.getByRole("button", {
    name: `让 ${iosAgent.name} 出方案`,
    exact: true,
  });
  await planBtn.focus();
  const focusStyle = await planBtn.evaluate((el) => {
    const s = getComputedStyle(el);
    return { outlineStyle: s.outlineStyle, boxShadow: s.boxShadow };
  });
  expect(focusStyle.outlineStyle).toBe("none");
  expect(focusStyle.boxShadow).toBe("none");

  // Mark duplicate right from Lever Master floating card!
  await decisionCard.getByRole("button", { name: "标重复", exact: true }).click();
  await decisionCard
    .locator(".decision-dup-option")
    .filter({ hasText: canonicalIssue.title })
    .click();
  await decisionCard.getByRole("button", { name: "确认标重复", exact: true }).click();

  await expect
    .poll(async () => {
      const updated: Issue = await (
        await page.request.get(`/api/tasks/issues/${triageIssue.id}`)
      ).json();
      return `${updated.status}:${updated.resolution}:${updated.duplicateOfIssueId}`;
    })
    .toBe(`cancelled:duplicate:${canonicalIssue.id}`);
});
