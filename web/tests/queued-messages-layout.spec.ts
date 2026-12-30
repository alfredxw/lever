import { mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { expect, test } from "@playwright/test";
import type { Agent, Run } from "../src/api/types.gen";

function testFixture() {
  return JSON.parse(
    readFileSync(
      process.env.LEVER_TEST_CONTEXT ?? "../output/e2e/context.json",
      "utf8",
    ),
  ) as { url: string; scope: string };
}

const LONG_MARKDOWN_QUEUE_MESSAGE = [
  "【二、排查流程】",
  "1. 群消息或值班工单处理：",
  "   - 检查最近上下文与历史工单，确认是否已有结论。",
  "   - 若已被值班人或相关同事明确接手/回复，或仅为礼貌结束语/结单，直接 --ack 标记 ignored/resolved。",
  "   - 若仍需跟进，先梳理复现路径与影响面，再汇总给对应负责人。",
  '2. category == "dm"（真人私聊）：',
  "   - 拉取最近 15 条消息（务必用 --sort desc 拉最新消息）：",
  "   - `CHAT_CLI_NO_UPDATE_NOTIFIER=1 CHAT_CLI_NO_SKILLS_NOTIFIER=1 chat-cli im messages-list --as user --chat-id <chat_id> --page-size 15 --sort desc --no-reactions`",
  "   - 若仅为寒暄/闲聊/礼貌结束语（如“好的谢谢”“收到”）、本人正在实时沟通中或机器人通知，直接 --ack 标记 ignored，不打扰本人。",
  "",
  "【三、只读工具与数据源】",
  "- 代码与 IDL 只读检索：/workspace/go/src（service_idl、service_admin、policy_center、common_admin 等）；核心服务 acme.gateway.admin、acme.policy.center。",
  "- 文档与历史决策：使用 internal-search、docs-reader、wiki-reader、lever resources query。",
  "- 日志/监控/配置（只读）：必要时用 log-query（勿只看 trace-tree，串行查询不并发）、metrics-apm、config-center。",
  "",
  "【四、严禁与兜底规范】",
  "只读排查，不做写操作。",
].join("\n");

test("B1 queue sheet clamps long messages, expands markdown without overlap, and keeps collapsed pill single-line", async ({
  page,
}) => {
  const { url, scope } = testFixture();
  await page.goto(url);
  await page.waitForURL((address) => !address.hash);

  const agentRes = await page.request.post("/api/agents", {
    data: {
      name: "Queue Layout Agent",
      profile: {
        provider: "codex",
        roots: [{ id: "root", path: scope }],
        primaryRootId: "root",
      },
    },
  });
  expect(agentRes.ok()).toBeTruthy();
  const agent: Agent = await agentRes.json();

  // Start a hanging Topic so follow-up replies stay queued.
  const topicRes = await page.request.post("/api/messages", {
    data: {
      commandId: crypto.randomUUID(),
      agentId: agent.id,
      operation: "topic",
      text: "[hang] Queue layout topic",
    },
  });
  expect(topicRes.ok()).toBeTruthy();
  const topicRun: Run = await topicRes.json();

  // Queue a long markdown reply containing an ordered list followed by a bullet list and paragraph.
  const queued1Res = await page.request.post("/api/messages", {
    data: {
      commandId: crypto.randomUUID(),
      chatId: topicRun.chatId,
      sessionId: topicRun.sessionId,
      operation: "reply",
      delivery: "queue",
      text: LONG_MARKDOWN_QUEUE_MESSAGE,
    },
  });
  expect(queued1Res.ok(), await queued1Res.text()).toBeTruthy();

  const queued2Res = await page.request.post("/api/messages", {
    data: {
      commandId: crypto.randomUUID(),
      chatId: topicRun.chatId,
      sessionId: topicRun.sessionId,
      operation: "reply",
      delivery: "queue",
      text: "第二条排队消息：确认默认即可直接看到且不会与第一条重叠。",
    },
  });
  expect(queued2Res.ok(), await queued2Res.text()).toBeTruthy();

  await page.reload();
  await page
    .getByRole("button", { name: agent.name, exact: true })
    .first()
    .hover();
  await page
    .getByRole("button", { name: `打开 ${agent.name} 的对话`, exact: true })
    .first()
    .click();

  const topicThread = page
    .locator(".topic-thread")
    .filter({ hasText: "Queue layout topic" })
    .first();
  await expect(topicThread).toBeVisible();
  await topicThread.getByRole("button", { name: "回复", exact: true }).click();

  const topicQueue = page
    .locator(".topic-composer-wrap:visible .queued-messages")
    .first();
  await expect(topicQueue).toBeVisible();
  await expect(topicQueue).toContainText("队列");
  await expect(topicQueue.locator("[data-queued-id]")).toHaveCount(2);

  // Default B1 state clamps the long head message so row #2 is immediately visible.
  const expandItemBtn = topicQueue.getByRole("button", {
    name: "展开全文",
    exact: true,
  });
  await expect(expandItemBtn).toBeVisible();
  await expect(topicQueue.locator("[data-queued-id]").nth(1)).toBeVisible();

  // Expand the long Markdown item and verify zero clipping or overlap across blocks and rows.
  await expandItemBtn.click();
  await expect(
    topicQueue.getByRole("button", { name: "收起全文", exact: true }),
  ).toBeVisible();

  const metrics = await topicQueue.evaluate((section) => {
    const queueList = section.querySelector<HTMLOListElement>("ol.queue-list");
    const rows = Array.from(
      section.querySelectorAll<HTMLLIElement>("ol.queue-list > li"),
    );
    const firstMarkdown = rows[0]?.querySelector<HTMLElement>(
      ".queued-message-content .user-message-text",
    );
    const mdOl = firstMarkdown?.querySelector<HTMLOListElement>("ol");
    const mdBlocks = firstMarkdown
      ? Array.from(firstMarkdown.children).map((el) => {
          const r = el.getBoundingClientRect();
          return {
            tag: el.tagName.toLowerCase(),
            text: (el.textContent ?? "").slice(0, 32),
            top: Math.round(r.top),
            bottom: Math.round(r.bottom),
            height: Math.round(r.height),
            scrollHeight: Math.round(el.scrollHeight),
          };
        })
      : [];
    const rowRects = rows.map((row) => {
      const r = row.getBoundingClientRect();
      return {
        top: Math.round(r.top),
        bottom: Math.round(r.bottom),
        height: Math.round(r.height),
      };
    });
    return {
      queueListClientHeight: queueList ? Math.round(queueList.clientHeight) : 0,
      queueListScrollHeight: queueList ? Math.round(queueList.scrollHeight) : 0,
      mdOlMaxHeight: mdOl ? getComputedStyle(mdOl).maxHeight : null,
      mdOlClientHeight: mdOl ? Math.round(mdOl.clientHeight) : 0,
      mdOlScrollHeight: mdOl ? Math.round(mdOl.scrollHeight) : 0,
      mdBlocks,
      rowRects,
    };
  });

  // Queue list container itself stays bounded & scrollable.
  expect(metrics.queueListClientHeight).toBeLessThanOrEqual(182);
  expect(metrics.queueListScrollHeight).toBeGreaterThan(
    metrics.queueListClientHeight,
  );

  // Nested Markdown <ol> must never inherit the queue container's max-height cap.
  expect(metrics.mdOlMaxHeight).toBe("none");
  expect(metrics.mdOlScrollHeight).toBeLessThanOrEqual(
    metrics.mdOlClientHeight + 2,
  );

  // Consecutive Markdown blocks inside the queued message must never vertically overlap.
  for (let i = 1; i < metrics.mdBlocks.length; i++) {
    const prev = metrics.mdBlocks[i - 1];
    const curr = metrics.mdBlocks[i];
    expect(
      curr.top,
      `Block ${i} (${curr.tag}: ${curr.text}) overlapped previous block (${prev.tag}: ${prev.text})`,
    ).toBeGreaterThanOrEqual(prev.bottom - 1);
  }

  // Consecutive queued rows must never vertically overlap.
  expect(metrics.rowRects[1].top).toBeGreaterThanOrEqual(
    metrics.rowRects[0].bottom - 1,
  );

  // Collapse the entire queue and confirm the pill stays strictly single-line
  // (label "队列" and count never wrap onto two lines even with a long preview).
  await topicQueue
    .getByRole("button", { name: "收起排队消息", exact: true })
    .click();
  await expect(topicQueue.locator("[data-queued-id]")).toHaveCount(0);

  const pillMetrics = await topicQueue.evaluate((section) => {
    const pill = section.querySelector<HTMLElement>(".queue-pill")!;
    const label = section.querySelector<HTMLElement>(".queue-pill-label")!;
    const count = section.querySelector<HTMLElement>(".queue-pill-count")!;
    const pillRect = pill.getBoundingClientRect();
    const labelRect = label.getBoundingClientRect();
    const countRect = count.getBoundingClientRect();
    return {
      pillHeight: Math.round(pillRect.height),
      labelHeight: Math.round(labelRect.height),
      countHeight: Math.round(countRect.height),
      labelText: label.textContent?.trim(),
      countText: count.textContent?.trim(),
    };
  });

  expect(pillMetrics.labelText).toBe("队列");
  expect(pillMetrics.countText).toBe("2");
  expect(pillMetrics.pillHeight).toBeLessThanOrEqual(32);
  expect(pillMetrics.labelHeight).toBeLessThanOrEqual(22);
  expect(pillMetrics.countHeight).toBeLessThanOrEqual(22);
});

test("direct steer enters the active conversation without flashing the queued tray", async ({
  page,
}) => {
  const { url, scope } = testFixture();
  await page.goto(url);
  await page.waitForURL((address) => !address.hash);

  const agentRes = await page.request.post("/api/agents", {
    data: {
      name: "Direct Steer Agent",
      profile: {
        provider: "codex",
        roots: [{ id: "root", path: scope }],
        primaryRootId: "root",
      },
    },
  });
  expect(agentRes.ok()).toBeTruthy();
  const agent: Agent = await agentRes.json();

  const topicRes = await page.request.post("/api/messages", {
    data: {
      commandId: crypto.randomUUID(),
      agentId: agent.id,
      operation: "topic",
      text: "[hang] direct steer base",
    },
  });
  expect(topicRes.ok()).toBeTruthy();

  await page.reload();
  await page
    .getByRole("button", { name: agent.name, exact: true })
    .first()
    .hover();
  await page
    .getByRole("button", { name: `打开 ${agent.name} 的对话`, exact: true })
    .first()
    .click();

  const topicThread = page
    .locator(".topic-thread")
    .filter({ hasText: "direct steer base" })
    .first();
  await expect(topicThread).toBeVisible();
  await topicThread.getByRole("button", { name: "回复", exact: true }).click();

  const topicPane = page.locator(".topic-conversation:visible").first();
  await expect(topicPane.locator(".run-content").last()).toHaveAttribute(
    "data-status",
    "running",
  );

  // Install a DOM MutationObserver to detect ANY transient mount of .queued-messages.
  await page.evaluate(() => {
    const win = window as unknown as {
      __queueFlashCount: number;
      __queueObserver?: MutationObserver;
    };
    win.__queueFlashCount = 0;
    win.__queueObserver = new MutationObserver(() => {
      if (
        document.querySelector(
          ".topic-composer-wrap:visible .queued-messages",
        )
      ) {
        win.__queueFlashCount += 1;
      }
    });
    win.__queueObserver.observe(document.body, {
      childList: true,
      subtree: true,
    });
  });

  const replyInput = page.getByRole("textbox", { name: "回复话题", exact: true });
  await replyInput.fill("direct steer without queue flash");
  await page
    .locator(".topic-composer-wrap:visible")
    .getByRole("button", { name: "发送到当前执行", exact: true })
    .click();

  // Steered message must render and complete directly inside the active turn.
  await expect(topicPane).toContainText("direct steer without queue flash");
  await expect(topicPane.locator(".run-content").last()).toHaveAttribute(
    "data-status",
    "completed",
  );

  const flashCount = await page.evaluate(() => {
    const win = window as unknown as {
      __queueFlashCount: number;
      __queueObserver?: MutationObserver;
    };
    win.__queueObserver?.disconnect();
    return win.__queueFlashCount;
  });
  expect(flashCount).toBe(0);
});

test("startup steerPending renders directly in the active turn without flashing the queued tray", async ({
  page,
}) => {
  const { url, scope } = testFixture();
  const agyScope = mkdtempSync(join(scope, "pending-steer-"));
  try {
    await page.goto(url);
    await page.waitForURL((address) => !address.hash);

    const agentRes = await page.request.post("/api/agents", {
      data: {
        name: "Pending Steer Agent",
        profile: {
          provider: "antigravity",
          roots: [{ id: "root", path: agyScope }],
          primaryRootId: "root",
        },
      },
    });
    expect(agentRes.ok()).toBeTruthy();
    const agent: Agent = await agentRes.json();

    const topicRes = await page.request.post("/api/messages", {
      data: {
        commandId: crypto.randomUUID(),
        agentId: agent.id,
        operation: "topic",
        text: "[defer-steer] [steer-open]",
      },
    });
    expect(topicRes.ok()).toBeTruthy();

    await page.reload();
    await page
      .getByRole("button", { name: agent.name, exact: true })
      .first()
      .hover();
    await page
      .getByRole("button", { name: `打开 ${agent.name} 的对话`, exact: true })
      .first()
      .click();

    const topicThread = page
      .locator(".topic-thread")
      .filter({ hasText: "[defer-steer] [steer-open]" })
      .first();
    await expect(topicThread).toBeVisible();
    await topicThread.getByRole("button", { name: "回复", exact: true }).click();

    const topicPane = page.locator(".topic-conversation:visible").first();
    const composerWrap = page.locator(".topic-composer-wrap:visible").first();

    // Monitor DOM for any transient mount of .queued-messages.
    await page.evaluate(() => {
      const win = window as unknown as {
        __queueFlashCount: number;
        __queueObserver?: MutationObserver;
      };
      win.__queueFlashCount = 0;
      win.__queueObserver = new MutationObserver(() => {
        if (
          document.querySelector(
            ".topic-composer-wrap:visible .queued-messages",
          )
        ) {
          win.__queueFlashCount += 1;
        }
      });
      win.__queueObserver.observe(document.body, {
        childList: true,
        subtree: true,
      });
    });

    const replyInput = page.getByRole("textbox", {
      name: "回复话题",
      exact: true,
    });
    await replyInput.fill("follow before ready");
    await composerWrap
      .getByRole("button", { name: "当前执行就绪后追加", exact: true })
      .click();

    const pendingSteer = topicPane.locator("[data-steer-run-id]", {
      hasText: "follow before ready",
    });
    await expect(pendingSteer.getByRole("status")).toHaveText(
      "当前执行就绪后追加",
    );
    await expect(composerWrap.locator("[data-queued-id]")).toHaveCount(0);

    // Release startup gate -> steer delivers seamlessly and completes in place.
    writeFileSync(join(agyScope, "allow-steer"), "");
    await expect(topicPane.locator(".run-content").last()).toHaveAttribute(
      "data-status",
      "completed",
    );
    await expect(topicPane).toContainText("after: follow before ready");

    const flashCount = await page.evaluate(() => {
      const win = window as unknown as {
        __queueFlashCount: number;
        __queueObserver?: MutationObserver;
      };
      win.__queueObserver?.disconnect();
      return win.__queueFlashCount;
    });
    expect(flashCount).toBe(0);
  } finally {
    rmSync(agyScope, { force: true, recursive: true });
  }
});
