import { readFileSync } from "node:fs";
import { expect, test, type APIRequestContext } from "@playwright/test";
import type { Agent, InheritedRuns, Run } from "../src/api/types.gen";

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

test("fork from a historical turn in Chat and chain-fork from a Topic renders inherited turns inline above the fork divider", async ({
  page,
}) => {
  test.setTimeout(90_000);
  const { url, scope } = testFixture();
  await page.goto(url);
  await page.waitForURL((address) => !address.hash);

  const agentRes = await page.request.post("/api/agents", {
    data: {
      name: "Context Fork Agent",
      profile: {
        provider: "codex",
        roots: [{ id: "root", path: scope }],
        primaryRootId: "root",
      },
    },
  });
  expect(agentRes.ok()).toBeTruthy();
  const agent: Agent = await agentRes.json();

  // Seed two completed main turns so we can test historical mid-chat forking.
  const turn1Res = await page.request.post("/api/messages", {
    data: {
      commandId: crypto.randomUUID(),
      agentId: agent.id,
      operation: "main",
      text: "第一轮：确定采用 SQLite 存储方案",
    },
  });
  expect(turn1Res.ok()).toBeTruthy();
  const turn1: Run = await turn1Res.json();
  await waitRunStatus(page.request, turn1.id, "completed");

  const turn2Res = await page.request.post("/api/messages", {
    data: {
      commandId: crypto.randomUUID(),
      chatId: turn1.chatId,
      operation: "main",
      text: "第二轮：临时试一个不打算保留的方案",
    },
  });
  expect(turn2Res.ok()).toBeTruthy();
  const turn2: Run = await turn2Res.json();
  await waitRunStatus(page.request, turn2.id, "completed");

  await page.reload();
  await page
    .getByRole("button", { name: agent.name, exact: true })
    .first()
    .hover();
  await page
    .getByRole("button", { name: `打开 ${agent.name} 的对话`, exact: true })
    .first()
    .click();

  const chatPanel = page.locator(".chat-panel:visible");
  const firstRun = chatPanel
    .locator(`.run-content[data-run-id="${turn1.id}"]`)
    .first();
  const firstAgentMsg = firstRun.locator(".agent-message");
  const firstActions = firstAgentMsg.locator(".message-actions");

  // Hover message and verify unified Fork button sits right next to Copy (and no legacy 转为话题 button).
  await expect(
    firstRun.getByRole("button", { name: "转为话题" }),
  ).toHaveCount(0);
  await firstAgentMsg.hover();
  const copyBtn = firstActions.getByRole("button", {
    name: "复制消息",
    exact: true,
  });
  const forkBtn = firstActions.getByRole("button", {
    name: "从此处开启新话题",
    exact: true,
  });
  await expect(forkBtn).toBeVisible();
  const copyBox = (await copyBtn.boundingBox())!;
  const forkBox = (await forkBtn.boundingBox())!;
  expect(forkBox.x).toBeGreaterThan(copyBox.x);

  // Fork from the FIRST (historical) turn.
  await forkBtn.click();

  const topicPanel = page.locator(".topic-conversation:visible").first();
  await expect(topicPanel).toBeVisible({ timeout: 15_000 });

  // Inherited Turn 1 renders immediately inline (no collapsed card) above the Fork divider, without Turn 2.
  const inheritedRuns = topicPanel.locator('.run-content[data-inherited="true"]');
  await expect(inheritedRuns).toHaveCount(1, { timeout: 15_000 });
  await expect(inheritedRuns.first()).toContainText("第一轮：确定采用 SQLite 存储方案");
  await expect(topicPanel).not.toContainText("第二轮：临时试一个不打算保留的方案");

  const forkDivider = topicPanel.locator('[data-fork-divider="true"]');
  await expect(forkDivider).toBeVisible();
  await expect(forkDivider).toContainText("从此处分叉");

  // Inherited messages are read-only (no edit button on inherited user messages).
  const inheritedUser = inheritedRuns.first().locator(".user-message");
  await inheritedUser.hover();
  await expect(
    inheritedUser.getByRole("button", { name: "从这里编辑" }),
  ).toHaveCount(0);

  // Send a follow-up in the forked Topic using the rich composer textbox.
  const topicInput = topicPanel.locator(".topic-composer-wrap").getByRole("textbox");
  await expect(topicInput).toBeVisible();
  await topicInput.click();
  await page.keyboard.type("分支内探索方案 A");
  await page.keyboard.press("Enter");
  const ownCompleted = topicPanel.locator(
    '.run-content[data-status="completed"]:not([data-inherited="true"])',
  );
  await expect(ownCompleted).toHaveCount(1, { timeout: 15_000 });

  // Fork divider sits strictly between inherited turns and own turns.
  const inheritedBox = (await inheritedRuns.first().boundingBox())!;
  const dividerBox = (await forkDivider.boundingBox())!;
  const ownBox = (await ownCompleted.first().boundingBox())!;
  expect(dividerBox.y).toBeGreaterThan(inheritedBox.y);
  expect(ownBox.y).toBeGreaterThan(dividerBox.y);

  // Fork again from inside the Topic (chained fork).
  const topicAgentMsg = ownCompleted.first().locator(".agent-message");
  await topicAgentMsg.hover();
  await topicAgentMsg
    .getByRole("button", { name: "从此处开启新话题", exact: true })
    .click();

  // New chained Topic shows both inherited turns inline in chronological order above the Fork divider.
  const chainedTopic = page.locator(".topic-conversation:visible").last();
  const chainedInherited = chainedTopic.locator(
    '.run-content[data-inherited="true"]',
  );
  await expect(chainedInherited).toHaveCount(2, { timeout: 15_000 });
  await expect(chainedInherited.nth(0)).toContainText("第一轮：确定采用 SQLite 存储方案");
  await expect(chainedInherited.nth(1)).toContainText("分支内探索方案 A");
  await expect(chainedTopic).not.toContainText("第二轮：临时试一个不打算保留的方案");
  await expect(chainedTopic.locator('[data-fork-divider="true"]')).toBeVisible();
});

test("inherited forked reply renders wide markdown tables without card border overflow", async ({
  page,
}) => {
  test.setTimeout(90_000);
  const { url, scope } = testFixture();
  await page.goto(url);
  await page.waitForURL((address) => !address.hash);

  const agentRes = await page.request.post("/api/agents", {
    data: {
      name: "Fork Table Agent",
      profile: {
        provider: "codex",
        roots: [{ id: "root", path: scope }],
        primaryRootId: "root",
      },
    },
  });
  expect(agentRes.ok()).toBeTruthy();
  const agent: Agent = await agentRes.json();

  const turnRes = await page.request.post("/api/messages", {
    data: {
      commandId: crypto.randomUUID(),
      agentId: agent.id,
      operation: "main",
      text: "请输出部署参数对照表",
    },
  });
  expect(turnRes.ok()).toBeTruthy();
  const turn: Run = await turnRes.json();
  await waitRunStatus(page.request, turn.id, "completed");

  const tableMarkdown = [
    "确认下本次发布参数：",
    "",
    "| 字段 | 配置值 | 说明 |",
    "| --- | --- | --- |",
    "| 需求单 | 无 | 当前模板非必填；如需关联请发链接或 ID |",
    "| 发布流程 / 模板 | 标准数据服务发布流程 - 常规开发任务模板 | 对应现行「标准数据服务-合并发布单模板」 |",
    "| 项目与分支 | `acme.data.sample_service` (prod / us-east) @ `feat/workspace-route-auth` | 仓库 `acme_org/sample_service` |",
    "| 关联发布单 / 副作用 | 暂不主动建单或绑定发布计划（由发布服务端处理）；不自动触发首次自测流水线 | 仅建单，不产生部署授权 |",
    "",
    "没问题的话直接回我「确认」。",
  ].join("\n");

  await page.route(
    "**/api/sessions/*/inherited-runs",
    async (route) => {
      const res = await route.fetch();
      const body = (await res.json()) as InheritedRuns;
      if (body.runs.length > 0) {
        body.runs[0] = {
          ...body.runs[0],
          items: [
            {
              id: "wide-table-item",
              kind: "text",
              text: tableMarkdown,
              status: "completed",
            },
          ],
        };
      }
      await route.fulfill({ response: res, json: body });
    },
  );

  await page.reload();
  await page
    .getByRole("button", { name: agent.name, exact: true })
    .first()
    .hover();
  await page
    .getByRole("button", { name: `打开 ${agent.name} 的对话`, exact: true })
    .first()
    .click();

  const chatRun = page
    .locator(`.chat-panel:visible .run-content[data-run-id="${turn.id}"]`)
    .first();
  await expect(chatRun).toBeVisible({ timeout: 15_000 });
  const chatAgentMsg = chatRun.locator(".agent-message");
  await chatAgentMsg.hover();
  await chatAgentMsg
    .getByRole("button", { name: "从此处开启新话题", exact: true })
    .click();

  const topicPanel = page.locator(".topic-conversation:visible").first();
  const inheritedRun = topicPanel
    .locator('.run-content[data-inherited="true"]')
    .first();
  await expect(inheritedRun).toBeVisible({ timeout: 15_000 });

  // Wait for the wide table from intercepted inherited-runs (force fresh fetch by reloading into the forked topic).
  await page.reload();
  await page
    .locator(".topic-conversation:visible")
    .first()
    .waitFor({ state: "visible", timeout: 15_000 });
  const reloadedTopic = page.locator(".topic-conversation:visible").first();
  const reloadedInherited = reloadedTopic
    .locator('.run-content[data-inherited="true"]')
    .first();
  await expect(reloadedInherited).toBeVisible({ timeout: 15_000 });

  const tableBlock = reloadedInherited.locator(".response-table-block").first();
  await expect(tableBlock).toBeVisible({ timeout: 15_000 });
  await expect(reloadedTopic.locator('[data-fork-divider="true"]')).toBeVisible();

  // Table block renders inside standard .agent-message and stays strictly within the scroll viewport bounds.
  const scrollBox = (await reloadedTopic.locator(".chat-scroll").boundingBox())!;
  const tableBox = (await tableBlock.boundingBox())!;
  expect(tableBox.x).toBeGreaterThanOrEqual(scrollBox.x);
  expect(tableBox.x + tableBox.width).toBeLessThanOrEqual(
    scrollBox.x + scrollBox.width + 1,
  );
  // Table does not overlap the fork divider below it.
  const dividerBox = (await reloadedTopic
    .locator('[data-fork-divider="true"]')
    .boundingBox())!;
  expect(dividerBox.y).toBeGreaterThanOrEqual(tableBox.y + tableBox.height);
});
