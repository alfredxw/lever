import { readFileSync } from "node:fs";
import { expect, test } from "@playwright/test";
import type {
  Agent,
  ChatView,
  Issue,
  TaskExecution,
  TaskNote,
  TaskSource,
  TaskView,
} from "../src/api/types.gen";

function taskFixture() {
  return JSON.parse(
    readFileSync(
      process.env.LEVER_TEST_CONTEXT ?? "../output/e2e/context.json",
      "utf8",
    ),
  ) as { url: string; scope: string; otherScope: string };
}

test("dispatch choices stay evenly spaced and keyboard accessible on narrow screens", async ({
  page,
}) => {
  await page.goto(taskFixture().url);
  await page.waitForURL((address) => !address.hash);
  await page
    .getByRole("navigation", { name: "主导航" })
    .getByRole("button", { name: "工作", exact: true })
    .click();
  await page
    .locator("#task-sidebar")
    .getByRole("button", { name: "全部", exact: true })
    .click();
  await page.getByRole("button", { name: /派发默认：/ }).click();
  const modes = page
    .getByRole("dialog", { name: "默认派发偏好" })
    .getByRole("radiogroup", { name: "执行方式" });
  await expect(modes).toHaveAttribute("data-variant", "segmented");
  await page.setViewportSize({ width: 320, height: 800 });
  const plan = modes.getByRole("radio", { name: "先出方案" });
  await modes.getByRole("radio", { name: "直接执行" }).press("ArrowRight");
  await expect(plan).toBeFocused();
  await plan.press("Space");
  await expect(plan).toBeChecked();
  await expect(modes).toBeInViewport({ ratio: 1 });
  const sizes = await modes.getByRole("radio").evaluateAll((items) =>
    items.map((item) => item.getBoundingClientRect().width),
  );
  expect(sizes).toHaveLength(3);
  expect(Math.max(...sizes) - Math.min(...sizes)).toBeLessThan(1);
});

test("unified Works preserves layout isolation, custom views, brand source icons, safe 5s undo dispatch, localNote, and on-demand note promotion", async ({
  page,
}) => {
  const { url, scope, otherScope } = taskFixture();
  await page.goto(url);
  await page.waitForURL((address) => !address.hash);

  const createAgent = async (name: string, rootPath: string): Promise<Agent> => {
    const res = await page.request.post("/api/agents", {
      data: {
        name,
        profile: {
          provider: "codex",
          model: "gpt-test",
          permission: "ask",
          primaryRootId: "root",
          roots: [{ id: "root", path: rootPath }],
        },
      },
    });
    expect(res.ok()).toBeTruthy();
    return res.json();
  };

  const backendAgent = await createAgent("Backend Fixer", scope);
  const docsAgent = await createAgent("Docs Helper", otherScope);

  // Seed a custom saved board view (task_views) and two external sources (GitHub + Lark Todos).
  const customViewId = crypto.randomUUID();
  const savedViewRes = await page.request.put(
    `/api/tasks/views/${customViewId}`,
    {
      data: {
        id: customViewId,
        name: "核心冲刺看板",
        group: "status",
        sort: "priority",
        filters: {},
        revision: 0,
      },
    },
  );
  expect(savedViewRes.ok()).toBeTruthy();
  const savedView: TaskView = await savedViewRes.json();

  let mockSources: TaskSource[] = [
    {
      id: "src-github",
      pluginId: "lever.github",
      contributionId: "github",
      name: "alfredxw/denova",
      syncKind: "both",
      intakeMode: "triage",
      autoQueue: false,
      safePlanOnly: true,
      enabled: true,
      pluginEnabled: true,
      syncPending: false,
    },
    {
      id: "src-lark",
      pluginId: "lever.lark-todos",
      contributionId: "lark-todos",
      name: "Lark Todos",
      intakeMode: "todo",
      autoQueue: false,
      safePlanOnly: true,
      enabled: true,
      pluginEnabled: true,
      syncPending: false,
    },
  ];
  await page.route("**/api/tasks/sources", async (route) => {
    await route.fulfill({ json: mockSources });
  });
  await page.route("**/api/tasks/sources/*", async (route) => {
    const id = route.request().url().split("/").pop()!;
    const patch = route.request().postDataJSON() as Partial<TaskSource>;
    mockSources = mockSources.map((s) =>
      s.id === id ? { ...s, ...patch } : s,
    );
    await route.fulfill({
      json: mockSources.find((s) => s.id === id) ?? null,
    });
  });

  // Create one unassigned issue and one assigned issue.
  const unassignedRes = await page.request.post("/api/tasks/issues", {
    data: {
      sourceKind: "manual",
      title: "Clarify ambiguous billing retry",
      body: "Verify webhook idempotency.",
      priority: "high",
    },
  });
  expect(unassignedRes.ok()).toBeTruthy();
  const unassigned: Issue = await unassignedRes.json();

  const assignedRes = await page.request.post("/api/tasks/issues", {
    data: {
      sourceKind: "manual",
      title: "Fix token refresh race",
      body: "Race under concurrent 401 responses.",
      assigneeAgentId: backendAgent.id,
      priority: "urgent",
    },
  });
  expect(assignedRes.ok()).toBeTruthy();
  const assigned: Issue = await assignedRes.json();

  const primary = page.getByRole("navigation", { name: "主导航" });
  await primary.getByRole("button", { name: "工作", exact: true }).click();

  const tasksFrame = page.locator(".tasks-frame");
  await expect(tasksFrame).toBeVisible();

  // 1. Switching primary tabs MUST completely hide Works (no permanent split-pane bleed!).
  await primary.getByRole("button", { name: "智能体", exact: true }).click();
  await expect(tasksFrame).toBeHidden();
  await primary.getByRole("button", { name: "工作", exact: true }).click();
  await expect(tasksFrame).toBeVisible();

  // 2. Sidebar preserves custom saved views AND renders real GitHub + Lark brand icons.
  const sidebar = page.locator("#task-sidebar");
  await expect(
    sidebar.getByRole("button", { name: savedView.name, exact: true }),
  ).toBeVisible();

  const ghNavBtn = sidebar.getByRole("button", {
    name: "alfredxw/denova",
    exact: true,
  });
  const larkNavBtn = sidebar.getByRole("button", {
    name: "Lark Todos",
    exact: true,
  });
  await expect(ghNavBtn.locator('[data-source-icon="github"]')).toBeVisible();
  await expect(larkNavBtn.locator('img[data-source-icon="lark"]')).toBeVisible();

  // Verify zero focus rings on Works sidebar & toolbar buttons.
  await ghNavBtn.focus();
  const focusStyles = await ghNavBtn.evaluate((el) => {
    const style = getComputedStyle(el);
    return { outlineStyle: style.outlineStyle, boxShadow: style.boxShadow };
  });
  expect(focusStyles.outlineStyle).toBe("none");
  expect(focusStyles.boxShadow).toBe("none");

  // Verify 3-way external source intake guardrails in Source Detail.
  await ghNavBtn.click();
  await expect(
    page.getByRole("radio", { name: "自动指派 Agent" }),
  ).toBeVisible();
  await page.getByRole("button", { name: "默认 Agent" }).click();
  await page.getByRole("option", { name: backendAgent.name, exact: true }).click();
  await page.getByRole("radio", { name: "自动指派 Agent" }).click();
  const autoQueueSwitch = page.getByRole("switch", { name: "新工单自动入队" });
  await expect(autoQueueSwitch).toBeVisible();
  await autoQueueSwitch.click();
  await expect(
    page.getByRole("switch", { name: "自动入队安全护栏（先只读出方案）" }),
  ).toBeChecked();

  // 3. Open Board and configure Global Default Dispatch Preferences from toolbar.
  await sidebar.getByRole("button", { name: "全部", exact: true }).click();
  const defaultsBtn = page.getByRole("button", {
    name: /派发默认：/,
  });
  await expect(defaultsBtn).toContainText("派发默认：直接执行");
  await defaultsBtn.click();

  const defaultsDialog = page.getByRole("dialog", {
    name: "默认派发偏好",
  });
  await defaultsDialog.getByRole("radio", { name: "先出方案" }).click();
  await defaultsDialog
    .getByRole("button", { name: "＋ 先查风险 + 不自动 commit", exact: true })
    .click();
  await defaultsDialog.getByRole("button", { name: "保存", exact: true }).click();
  await expect(defaultsDialog).toBeHidden();
  await expect(defaultsBtn).toContainText("派发默认：先出方案");

  // 4. Unassigned issue across 2 Agents NEVER blind-fires: opens confirmation modal with repo path & load.
  const unassignedCard = page
    .locator(".task-board-card")
    .filter({ hasText: unassigned.title });
  await unassignedCard
    .locator(".task-board-card-open")
    .click();
  const unassignedDetail = page.getByRole("dialog", { name: unassigned.title });
  const chooseAgentBtn = unassignedDetail.getByRole("button", {
    name: "选择 Agent 派发…",
  });
  await expect(chooseAgentBtn).toBeVisible();
  await chooseAgentBtn.click();

  const dispatchModal = page.getByRole("dialog", { name: "交给 Agent" });
  await expect(dispatchModal).toContainText(scope);
  await expect(dispatchModal).toContainText(otherScope);
  await expect(dispatchModal).toContainText("负载 0/1");
  await expect(
    dispatchModal.getByRole("radio", { name: "先出方案" }),
  ).toHaveAttribute("data-state", "on");
  await dispatchModal.getByRole("button", { name: "取消", exact: true }).click();
  await expect(dispatchModal).toBeHidden();
  await unassignedDetail.getByRole("button", { name: "关闭任务详情" }).click();

  // 5. Assigned issue: save sync-safe localNote, trigger 5s Undo card, test Z undo, then Send Now!
  const assignedCard = page
    .locator(".task-board-card")
    .filter({ hasText: assigned.title });
  await assignedCard.locator(".task-board-card-open").click();
  const assignedDetail = page.getByRole("dialog", { name: assigned.title });

  const localNoteBox = assignedDetail.getByRole("textbox", {
    name: "本地补充说明",
  });
  await localNoteBox.fill("Check refresh mutex in auth/client.ts");
  await localNoteBox.blur();
  await expect
    .poll(async () => {
      const updated: Issue = await (
        await page.request.get(`/api/tasks/issues/${assigned.id}`)
      ).json();
      return updated.localNote;
    })
    .toBe("Check refresh mutex in auth/client.ts");

  const splitMainBtn = assignedDetail.getByRole("button", {
    name: `派给 ${backendAgent.name}`,
    exact: true,
  });
  await expect(splitMainBtn).toBeVisible();
  await splitMainBtn.click();

  // Floating 5-second Undo card appears; NO backend execution has started yet!
  const pendingTray = page.getByRole("complementary", {
    name: "即将派发（可撤回）",
  });
  await expect(pendingTray).toContainText(`即将派给 ${backendAgent.name}`);
  await expect(pendingTray).toContainText("先出方案");
  await expect(pendingTray).toContainText(scope);
  await expect(pendingTray).toContainText(
    "Check refresh mutex in auth/client.ts",
  );

  const execBeforeUndo: TaskExecution[] = await (
    await page.request.get("/api/tasks/executions")
  ).json();
  expect(execBeforeUndo.some((e) => e.taskId === assigned.id)).toBe(false);

  // Press 'Z' to cancel pending dispatch!
  await page.keyboard.press("z");
  await expect(pendingTray).toBeHidden();

  // Click again and commit immediately via "立即发送".
  await splitMainBtn.click();
  await expect(pendingTray).toBeVisible();
  await pendingTray.getByRole("button", { name: "立即发送", exact: true }).click();
  await expect(pendingTray).toBeHidden();

  await expect
    .poll(async () => {
      const list: TaskExecution[] = await (
        await page.request.get("/api/tasks/executions")
      ).json();
      return list.find((e) => e.taskId === assigned.id)?.chatId ?? "";
    })
    .not.toBe("");

  const execList: TaskExecution[] = await (
    await page.request.get("/api/tasks/executions")
  ).json();
  const dispatchedExec = execList.find((e) => e.taskId === assigned.id)!;
  const chatView: ChatView = await (
    await page.request.get(`/api/chats/${dispatchedExec.chatId}`)
  ).json();
  const promptInput = chatView.runs[0]?.input ?? "";
  expect(promptInput).toContain("Check refresh mutex in auth/client.ts");
  expect(promptInput).toContain("执行偏好（先出方案）");
  expect(promptInput).toContain("commit");
  await assignedDetail.getByRole("button", { name: "关闭任务详情" }).click();

  // 6. Decoupled Notes: checkbox stays local until explicitly promoted via "加入看板".
  const noteTaskId = crypto.randomUUID();
  const noteTaskTitle = "Audit rate-limiter metrics";
  const noteRes = await page.request.post("/api/tasks/notes", {
    data: {
      id: crypto.randomUUID(),
      title: "Sprint scratchpad",
      content: {
        type: "doc",
        content: [
          {
            type: "paragraph",
            attrs: { taskId: noteTaskId, done: false },
            content: [{ type: "text", text: noteTaskTitle }],
          },
        ],
      },
    },
  });
  expect(noteRes.ok()).toBeTruthy();
  const createdNote: TaskNote = await noteRes.json();

  // Unpromoted note checkbox does NOT appear on Board automatically.
  const issuesBeforePromote: Issue[] = await (
    await page.request.get("/api/tasks/issues")
  ).json();
  expect(issuesBeforePromote.some((i) => i.id === noteTaskId)).toBe(false);

  // Open the Note and click "加入看板".
  await sidebar
    .getByRole("button", { name: createdNote.title, exact: true })
    .click();
  const taskLine = page
    .locator("p[data-task-id]")
    .filter({ hasText: noteTaskTitle });
  await taskLine.hover();
  await taskLine.getByRole("button", { name: "加入看板", exact: true }).click();
  await expect(
    taskLine.getByRole("button", { name: "已在看板", exact: true }),
  ).toBeVisible();

  // Now it appears on the Board!
  await sidebar.getByRole("button", { name: "全部", exact: true }).click();
  await expect(
    page.locator(".task-board-card").filter({ hasText: noteTaskTitle }),
  ).toBeVisible();
});
