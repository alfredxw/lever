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
  const masterSidebarBtn = page.locator(".sidebar-secretary-row");
  await expect(masterSidebarBtn).toBeVisible();
  await masterSidebarBtn.click();

  const inboxPage = page.locator(".attention-inbox-page");
  await expect(inboxPage).toBeVisible();

  // Verify old permanent split pane is completely gone.
  await expect(page.locator(".secretary-split")).toHaveCount(0);

  // Verify Floating Decision Stack is docked directly above Master's live Composer.
  const focusedDock = inboxPage.locator(".master-dock-focused-wrap");
  await expect(focusedDock).toBeVisible();
  const peekLayer1 = focusedDock.locator(".master-peek-layer.is-layer-1");
  await expect(peekLayer1).toBeVisible();
  await expect(peekLayer1).toContainText(issue1.title);

  const composer = inboxPage.locator(".composer:visible").first();
  await expect(composer).toBeVisible();
  const dockBox = await focusedDock.boundingBox();
  const composerBox = await composer.boundingBox();
  expect(dockBox).not.toBeNull();
  expect(composerBox).not.toBeNull();
  expect(dockBox!.y + dockBox!.height).toBeLessThanOrEqual(composerBox!.y + 2);

  // Click peeking back edge -> unfurl all cards flat in place over blurred chat!
  await peekLayer1.click();
  const expandVeil = inboxPage.locator(".master-expand-veil");
  const expandedWrap = inboxPage.locator(".master-expanded-wrap");
  await expect(expandVeil).toBeVisible();
  await expect(expandedWrap).toBeVisible();

  // Blocker is rendered directly as an actionable card; async items are compact triage rows.
  const blockerCards = expandedWrap.locator(".decision-card[data-surface='flat']");
  const triageRows = expandedWrap.locator(".master-triage-row");
  await expect(blockerCards).toHaveCount(1);
  await expect(triageRows).toHaveCount(2);
  await expect(expandedWrap).toContainText("批准推送分支 feat/markdown-table 到远端仓库");
  await expect(expandedWrap).toContainText(issue1.title);
  await expect(expandedWrap).toContainText(issue2.title);

  // Expanded deck stays cleanly below the single workspace tab strip (no second Master topbar) and above the live composer.
  await expect(inboxPage.locator(".attention-inbox-topbar")).toHaveCount(0);
  const tabStripBox = await page.locator('.tab-strip[data-pane="main"]').boundingBox();
  const expandedBox = await expandedWrap.boundingBox();
  expect(tabStripBox).not.toBeNull();
  expect(expandedBox).not.toBeNull();
  expect(expandedBox!.y).toBeGreaterThanOrEqual(tabStripBox!.y + tabStripBox!.height - 1);
  expect(expandedBox!.y + expandedBox!.height).toBeLessThanOrEqual(composerBox!.y + 2);

  // Resolve the blocking script card directly inside the expanded triage view!
  await expandedWrap.getByRole("button", { name: "批准并继续", exact: true }).click();
  await expect(blockerCards).toHaveCount(0);
  await expect(triageRows).toHaveCount(2);

  // Multi-select async rows, batch clear, and undo restoration.
  await expandedWrap.getByRole("button", { name: /全选非阻塞/ }).click();
  const bulkBar = expandedWrap.locator(".master-bulk-bar");
  await expect(bulkBar).toBeVisible();
  await expect(bulkBar).toContainText("已选 2 项");
  await bulkBar.getByRole("button", { name: "标为已处理" }).click();
  await expect(triageRows).toHaveCount(0);
  await page.getByRole("button", { name: "撤销" }).click();
  // After restore, deck re-opens or shows the 2 restored items in focused mode; expand again to check veil fold.
  await expect(focusedDock).toBeVisible();
  await focusedDock.locator(".master-peek-layer.is-layer-1").click();
  await expect(expandedWrap).toBeVisible();
  await expect(triageRows).toHaveCount(2);

  // Click backdrop veil to fold smoothly back to focused stack!
  await expandVeil.click({ position: { x: 40, y: 60 } });
  await expect(expandedWrap).toHaveCount(0);
  await expect(focusedDock).toBeVisible();

  // Minimize to floating pill and restore!
  await focusedDock.getByRole("button", { name: "收起为浮标" }).click();
  const minPill = inboxPage.locator(".master-min-pill");
  await expect(minPill).toBeVisible();

  await minPill.click();
  await expect(focusedDock).toBeVisible();

  // Click "问 Lever" -> injects quote chip right into Composer without overlapping dock!
  await focusedDock.getByRole("button", { name: `问 ${master.name}` }).click();
  await expect(composer.locator(".composer-quote")).toBeVisible();
  const dockBoxAfterQuote = await focusedDock.boundingBox();
  const composerBoxAfterQuote = await composer.boundingBox();
  expect(dockBoxAfterQuote!.y + dockBoxAfterQuote!.height).toBeLessThanOrEqual(
    composerBoxAfterQuote!.y + 2,
  );

  // Open History & Snoozed slide-over drawer from the compact tab-strip button -> shows resolved script approval!
  await page.locator('.tab-strip[data-pane="main"]').getByRole("button", { name: /延后.*已处理/ }).click();
  const drawer = inboxPage.locator(".master-side-drawer");
  await expect(drawer).toBeVisible();
  await drawer.getByRole("radio", { name: /已处理/ }).click();
  await expect(drawer).toContainText("批准推送分支 feat/markdown-table 到远端仓库");

  expect(pageErrors).toEqual([]);
});
