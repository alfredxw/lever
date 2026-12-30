import { expect, test } from "@playwright/test";
import { readFileSync } from "node:fs";
import type { Agent, Issue, ScriptDecision } from "../src/api/types.gen";

function context() {
  return JSON.parse(
    readFileSync(
      process.env.LEVER_TEST_CONTEXT ?? "../output/e2e/context.json",
      "utf8",
    ),
  ) as { url: string; scope: string };
}

test("Master floating decision stack hovers cleanly above composer, unfurls flat in place, and resolves smoothly", async ({
  page,
}) => {
  const { url, scope } = context();
  const pageErrors: string[] = [];
  page.on("pageerror", (err) => pageErrors.push(err.message));

  // Serve one live blocking script decision so we exercise blocker + work stack together.
  let activeDecisions: ScriptDecision[] = [
    {
      id: "dec-push-1",
      kind: "decision",
      status: "pending",
      title: "批准推送分支 feat/markdown-table 到远端仓库",
      body: "$ git push -u origin feat/markdown-table\n3 commits · +142 / -28 · 全部单测通过",
      source: "lever · 终端命令",
      ref: "feat/markdown-table",
      createdAt: new Date(Date.now() - 120_000).toISOString(),
      options: [
        { id: "allow", label: "批准并继续", style: "primary" },
        { id: "deny", label: "拒绝", style: "default" },
      ],
    },
  ];

  await page.route(/\/api\/script\/decisions(\/|$|\?)/, async (route) => {
    const req = route.request();
    const reqUrl = req.url();
    if (req.method() === "POST" && reqUrl.includes("/answer")) {
      const answered = activeDecisions[0];
      activeDecisions = [];
      await route.fulfill({
        json: answered
          ? { ...answered, status: "answered" }
          : { id: "dec-push-1", status: "answered" },
      });
      return;
    }
    await route.fulfill({ json: activeDecisions });
  });

  await page.goto(url);
  await page.waitForURL((address) => !address.hash);

  // Locate the starter Lever secretary agent (or create one if absent) + a worker agent.
  const overviewRes = await page.request.get("/api/overview");
  expect(overviewRes.ok()).toBeTruthy();
  const overview = (await overviewRes.json()) as { agents: Agent[] };
  let master = overview.agents.find(
    (a) =>
      !a.archived &&
      ((a.avatar?.kind === "preset" && a.avatar.value === "lever") ||
        a.name.trim().toLowerCase() === "lever"),
  );
  if (!master) {
    const createMaster = await page.request.post("/api/agents", {
      data: {
        name: "Lever",
        avatar: { kind: "preset", value: "lever" },
        profile: {
          provider: "codex",
          model: "gpt-test",
          effort: "medium",
          permission: "auto_review",
          instructions: "",
          roots: [{ id: "root", path: scope }],
          primaryRootId: "root",
          skills: [],
          delegations: [],
        },
      },
    });
    expect(createMaster.ok()).toBeTruthy();
    master = (await createMaster.json()) as Agent;
  }

  const createWorker = await page.request.post("/api/agents", {
    data: {
      name: "denova",
      profile: {
        provider: "codex",
        model: "gpt-test",
        effort: "medium",
        permission: "auto_review",
        instructions: "",
        roots: [{ id: "root", path: scope }],
        primaryRootId: "root",
        skills: [],
        delegations: [],
      },
    },
  });
  expect(createWorker.ok()).toBeTruthy();
  const worker = (await createWorker.json()) as Agent;

  // Create two pending work items (one deadline, one triage) to get a 3-card stack.
  const issue1Res = await page.request.post("/api/tasks/issues", {
    data: {
      sourceKind: "manual",
      status: "triage",
      title: "清理 2 处废弃的状态机分支并归档旧适配层",
      body: "扫描确认 legacyLoop.ts 与 v1Adapter.ts 超过 45 天无引用，删除可减少 310 行代码。",
      assigneeAgentId: worker.id,
      priority: "high",
      deadline: { dueAt: Date.now() + 2 * 3_600_000 },
    },
  });
  expect(issue1Res.ok()).toBeTruthy();
  const issue1 = (await issue1Res.json()) as Issue;

  const issue2Res = await page.request.post("/api/tasks/issues", {
    data: {
      sourceKind: "manual",
      status: "triage",
      title: "远程桌面弱网断线重连心跳策略评估",
      body: "候选方案为指数退避 + 静默重连，待确认是否纳入本周迭代。",
      assigneeAgentId: worker.id,
      priority: "medium",
    },
  });
  expect(issue2Res.ok()).toBeTruthy();
  const issue2 = (await issue2Res.json()) as Issue;

  // Create a Master chat message so the main single-column conversation is populated.
  const msgRes = await page.request.post("/api/messages", {
    data: {
      commandId: `master-seed-${Date.now()}`,
      agentId: master.id,
      text: "帮我检查一下各仓库最近的待处理阻塞和巡检提案",
      operation: "main",
      delivery: "queue",
    },
  });
  expect(msgRes.ok()).toBeTruthy();

  await page.reload();
  // Master lives in the unified Agent list and the header inbox trigger shows pending count.
  const headerInboxBtn = page.locator(".sidebar-header-inbox");
  await expect(headerInboxBtn).toBeVisible();
  await expect(headerInboxBtn).toContainText("3");
  await headerInboxBtn.click();

  const inboxPage = page.locator(".attention-inbox-page");
  await expect(inboxPage).toBeVisible();

  // Verify Variant C layout: topbar + left jump-index rail + right expanded native card stream.
  await expect(inboxPage.locator(".attention-inbox-topbar")).toBeVisible();
  const rail = inboxPage.locator(".inbox-index-rail");
  const stream = inboxPage.locator(".inbox-stream-scroll");
  await expect(rail).toBeVisible();
  await expect(stream).toBeVisible();
  await expect(rail.locator(".inbox-rail-item")).toHaveCount(3);

  // Blocker is rendered directly as an actionable native card; async items are compact triage rows.
  const blockerCards = stream.locator(".decision-card[data-surface='flat']");
  const triageRows = stream.locator(".master-triage-row");
  await expect(blockerCards).toHaveCount(1);
  await expect(triageRows).toHaveCount(2);
  await expect(stream).toContainText("批准推送分支 feat/markdown-table 到远端仓库");
  await expect(stream).toContainText(issue1.title);
  await expect(stream).toContainText(issue2.title);

  // Resolve the blocking script card directly inside the expanded stream!
  await stream.getByRole("button", { name: "批准并继续", exact: true }).click();
  await expect(blockerCards).toHaveCount(0);
  await expect(triageRows).toHaveCount(2);
  await expect(headerInboxBtn).toContainText("2");

  // Multi-select async rows from topbar, batch clear via sticky monochrome bulk bar, and undo.
  await inboxPage.getByRole("button", { name: /全选非阻塞/ }).click();
  const bulkBar = stream.locator(".master-bulk-bar");
  await expect(bulkBar).toBeVisible();
  await expect(bulkBar).toContainText("已选 2 项");
  await bulkBar.getByRole("button", { name: "标为已处理" }).click();
  await expect(triageRows).toHaveCount(0);
  await page.getByRole("button", { name: "撤销" }).click();
  await expect(triageRows).toHaveCount(2);

  // Click an async item in the left jump-index rail -> expands its native card in stream!
  await rail.locator(".inbox-rail-item").filter({ hasText: issue1.title }).click();
  const expandedAsyncCard = triageRows
    .filter({ hasText: issue1.title })
    .locator(".decision-card[data-surface='flat']");
  await expect(expandedAsyncCard).toBeVisible();

  // Click "问 Lever" -> closes Inbox, switches to Master in the unified list, and injects quote chip!
  await expandedAsyncCard.getByRole("button", { name: `问 ${master.name}` }).click();
  await expect(page.locator(".composer:visible .composer-quote").first()).toBeVisible();

  // Re-open Inbox from header button and check History drawer shows resolved script approval.
  await headerInboxBtn.click();
  await expect(inboxPage).toBeVisible();
  await inboxPage.locator(".attention-inbox-topbar").getByRole("button", { name: /延后.*已处理|记录|History/ }).click();
  const drawer = inboxPage.locator(".master-side-drawer");
  await expect(drawer).toBeVisible();
  await drawer.getByRole("radio", { name: /已处理/ }).click();
  await expect(drawer).toContainText("批准推送分支 feat/markdown-table 到远端仓库");

  // Hide Master from the unified Agent sidebar list -> header inbox still works, "问 Lever" hides cleanly,
  // and restoring Master brings it back immediately.
  const masterSidebarItem = page
    .locator(".agent-contact")
    .filter({ hasText: master.name })
    .first();
  await expect(masterSidebarItem).toBeVisible();
  await masterSidebarItem.click({ button: "right" });
  await page.getByRole("menuitem", { name: "在本设备侧栏隐藏" }).click();
  await expect(
    page.locator(".agent-contact").filter({ hasText: master.name }),
  ).toHaveCount(0);
  await expect(headerInboxBtn).toBeVisible();
  await expect(headerInboxBtn).toContainText("2");

  // Close drawer, expand an async card -> "问 Lever" is cleanly omitted while Master is hidden.
  await page.keyboard.press("Escape");
  await rail.locator(".inbox-rail-item").filter({ hasText: issue2.title }).click();
  const expandedIssue2 = triageRows
    .filter({ hasText: issue2.title })
    .locator(".decision-card[data-surface='flat']");
  await expect(expandedIssue2).toBeVisible();
  await expect(
    expandedIssue2.getByRole("button", { name: `问 ${master.name}` }),
  ).toHaveCount(0);

  // Restore Master from the hidden Agents footer button.
  await page.getByRole("button", { name: /已隐藏/ }).click();
  await page.getByRole("button", { name: "恢复到侧栏" }).first().click();
  await expect(
    page.locator(".agent-contact").filter({ hasText: master.name }).first(),
  ).toBeVisible();
  await expect(
    expandedIssue2.getByRole("button", { name: `问 ${master.name}` }),
  ).toBeVisible();

  // Even in manual sort where worker precedes master in saved manual order,
  // pinned Master stays first, and pinning worker moves worker to the very top.
  await page.evaluate(
    ([workerId, masterId]) => {
      localStorage.setItem("lever:agent-sort", "manual");
      localStorage.setItem(
        "lever:agent-order",
        JSON.stringify([workerId, masterId]),
      );
    },
    [worker.id, master.id] as const,
  );
  await page.reload();
  await expect(
    page.locator(".agent-contact .agent-select").first(),
  ).toContainText(master.name);
  await page
    .locator(".agent-contact")
    .filter({ hasText: worker.name })
    .first()
    .click({ button: "right" });
  await page.getByRole("menuitem", { name: "置顶智能体" }).click();
  await expect(
    page.locator(".agent-contact .agent-select").first(),
  ).toContainText(worker.name);

  expect(pageErrors).toEqual([]);
});
