import { readFileSync } from "node:fs";
import {
  expect,
  test,
  type APIRequestContext,
  type WebSocketRoute,
} from "@playwright/test";
import type { Agent, Event, Run } from "../src/api/types.gen";
import { openSettings } from "./openSettings";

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

const RICH_RELEASE_MARKDOWN = [
  "**acme.log.collector** CN 发布 Run #2 单机房验证全部绿灯，已按授权自动通过 `【发布】质量检查` (`3785318984`, PASS) 和 `人工确认-单机房` (`3785318986`)，**`全流量部署-cn` (`3785318987`) 已于 17:03:41 启动**。",
  "",
  "### 单机房验证 & 性能对比（🟢 绿灯）",
  "",
  "| 维度 | 发布前基线 (30m) | 单机房完成后 | 变化 |",
  "| :--- | :--- | :--- | :--- |",
  "| 机房 A CPU（已全量升级） | **16.90%** | **4.40%** | **-74%** 🎉 |",
  "| `MessageHandler` P99 耗时 | 242 ms | 均 **197 ms**（最新 **153 ms**） | 明显下降 |",
  "| `MessageHandler` 成功率 | 100% | **100%** | 🟢 稳定 |",
  "| Error 日志（单机房稳态 5m） | 14 条 (30m) | **1 条**（存量 `handle_log_msg.go:166`） | 🟢 无新增异常 |",
  "",
  "- **流水线**: https://ci.example.com/devops/10001/pipeline/detail/4519464?activeTab=RUN_SEQ__2",
  "- **单机房质量检查**: https://checks.example.com/release/static/content/check/CHK-20261222-001/1?stage=single_dc",
  "",
  "将继续盯盘全流量部署与全流量质量检查，全量后观察满 15 分钟无异常再汇报收尾。",
].join("\n");

test("script-notification and standard toasts render cleanly with markdown, bounded layout, close button, and open navigation", async ({
  page,
}) => {
  test.setTimeout(90_000);
  const { url, scope } = testFixture();
  const pageErrors: string[] = [];
  page.on("pageerror", (err) => pageErrors.push(err.message));

  let realtimeClient: WebSocketRoute | null = null;
  let subscribedOverview = false;
  let nextOffset = 900_000;

  await page.routeWebSocket(/\/api\/realtime/, (ws) => {
    realtimeClient = ws;
    const server = ws.connectToServer();
    ws.onMessage((message) => {
      server.send(message);
    });
    server.onMessage((message) => {
      if (typeof message === "string" && message.includes('"subscribe"')) {
        subscribedOverview = true;
      }
      ws.send(message);
    });
  });

  const pushOverviewEvent = (event: Event) => {
    if (!realtimeClient) throw new Error("realtime websocket not connected");
    nextOffset += 1;
    realtimeClient.send(
      JSON.stringify({
        push: {
          channel: "local:overview",
          pub: {
            data: event,
            offset: nextOffset,
          },
        },
      }),
    );
  };

  await page.goto(url);
  await page.waitForURL((address) => !address.hash);

  // Create an agent and a topic that is NOT currently focused so "查看" appears.
  const agentRes = await page.request.post("/api/agents", {
    data: {
      name: "Release Watch",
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
      text: "CN 发布 Run #2 盯盘",
    },
  });
  expect(topicRes.ok()).toBeTruthy();
  const topicRun: Run = await topicRes.json();
  await waitRunStatus(page.request, topicRun.id, "completed");

  // Reload to hydrate overview with our agent and topic, then wait for realtime subscription.
  subscribedOverview = false;
  await page.reload();
  await expect
    .poll(() => Boolean(realtimeClient && subscribedOverview), {
      timeout: 15_000,
    })
    .toBe(true);

  // Navigate to Settings so the target topic is not currently visible.
  await openSettings(page);

  // 1. Push a rich Markdown script-notification matching a real release report.
  pushOverviewEvent({
    sequence: nextOffset,
    type: "script-notification",
    agentId: agent.id,
    chatId: topicRun.chatId,
    sessionId: topicRun.sessionId,
    runId: topicRun.id,
    scriptNotification: {
      id: "notice-release-rich",
      title: "单机房绿灯通过，已自动推进至全流量部署",
      body: RICH_RELEASE_MARKDOWN,
      severity: "info",
      createdAt: new Date().toISOString(),
    },
  });

  const richToast = page
    .locator('[data-sonner-toast] [data-slot="script-notification-toast"]')
    .first();
  await expect(richToast).toBeVisible();
  await richToast.hover();

  // Verify Markdown rendered as structured DOM (no raw markdown markers leaked).
  await expect(richToast).toContainText("单机房绿灯通过，已自动推进至全流量部署");
  await expect(richToast.locator("table")).toHaveCount(1);
  await expect(richToast.locator("tbody tr")).toHaveCount(4);
  await expect(
    richToast.locator("strong", { hasText: "acme.log.collector" }),
  ).toBeVisible();
  await expect(
    richToast.locator("code", { hasText: "【发布】质量检查" }),
  ).toBeVisible();
  await expect(
    richToast.locator("h4", { hasText: "单机房验证 & 性能对比" }),
  ).toBeVisible();
  const links = richToast.locator('a[target="_blank"]');
  await expect(links).toHaveCount(2);
  await expect(links.first()).toHaveAttribute(
    "href",
    "https://ci.example.com/devops/10001/pipeline/detail/4519464?activeTab=RUN_SEQ__2",
  );
  const renderedText = await richToast.innerText();
  expect(renderedText).not.toContain("**");
  expect(renderedText).not.toContain("###");
  expect(renderedText).not.toContain(":---");

  // Verify bounded layout, table column fit, header close button, mark-read button, and bottom-right Open button.
  const closeButton = richToast.getByRole("button", { name: "关闭", exact: true });
  const markReadButton = richToast.getByRole("button", { name: "标为已读", exact: true });
  const openButton = richToast.getByRole("button", { name: "查看", exact: true });
  await expect(closeButton).toBeVisible();
  await expect(markReadButton).toBeVisible();
  await expect(openButton).toBeVisible();

  const metrics = await richToast.evaluate((el) => {
    const rect = el.getBoundingClientRect();
    const body = el.querySelector<HTMLElement>(".notification-toast-body");
    const tableWrap = el.querySelector<HTMLElement>("table")?.parentElement;
    const closeBtn = el.querySelector<HTMLElement>('button[aria-label="关闭"]');
    const openBtn = Array.from(el.querySelectorAll<HTMLElement>("button")).find(
      (b) => b.textContent?.trim() === "查看",
    );
    return {
      width: rect.width,
      height: rect.height,
      right: rect.right,
      viewportWidth: window.innerWidth,
      viewportHeight: window.innerHeight,
      bodyOverflowY: body ? getComputedStyle(body).overflowY : "",
      tableScrollWidth: tableWrap?.scrollWidth ?? 0,
      tableClientWidth: tableWrap?.clientWidth ?? 0,
      closeTop: closeBtn ? closeBtn.getBoundingClientRect().top - rect.top : -1,
      openTop: openBtn ? openBtn.getBoundingClientRect().top - rect.top : -1,
      openBottomDist: openBtn
        ? rect.bottom - openBtn.getBoundingClientRect().bottom
        : -1,
    };
  });
  expect(metrics.width).toBeGreaterThanOrEqual(440);
  expect(metrics.width).toBeLessThanOrEqual(464);
  expect(metrics.right).toBeLessThanOrEqual(metrics.viewportWidth);
  expect(metrics.height).toBeLessThan(metrics.viewportHeight * 0.65);
  expect(metrics.bodyOverflowY).toBe("auto");
  expect(metrics.tableScrollWidth).toBeLessThanOrEqual(
    metrics.tableClientWidth + 2,
  );
  expect(metrics.closeTop).toBeGreaterThanOrEqual(0);
  expect(metrics.closeTop).toBeLessThan(24);
  expect(metrics.openTop).toBeGreaterThan(metrics.closeTop + 60);
  expect(metrics.openBottomDist).toBeLessThan(24);

  // Close button immediately dismisses the toast, and keyboard focus never shows an outer ring.
  await closeButton.focus();
  const closeShadow = await closeButton.evaluate(
    (el) => getComputedStyle(el).boxShadow,
  );
  expect(closeShadow).toBe("none");
  await closeButton.click();
  await expect(richToast).toHaveCount(0);

  // 2. Push a compact error notification with badge & meta chips and verify "查看" navigates to the topic.
  pushOverviewEvent({
    sequence: nextOffset,
    type: "script-notification",
    agentId: agent.id,
    chatId: topicRun.chatId,
    sessionId: topicRun.sessionId,
    runId: topicRun.id,
    scriptNotification: {
      id: "notice-release-error",
      title: "全流量部署异常，已暂停推进",
      body: "检测到 `Error` 日志突增，请确认是否回滚。",
      severity: "error",
      badge: "告警",
      meta: ["Run #2", "CN"],
      createdAt: new Date().toISOString(),
    },
  });

  const errorToast = page
    .locator(
      '[data-sonner-toast] [data-slot="script-notification-toast"][data-severity="error"]',
    )
    .first();
  await expect(errorToast).toBeVisible();
  await errorToast.hover();
  await expect(errorToast.locator("code", { hasText: "Error" })).toBeVisible();
  const errorBox = await errorToast.boundingBox();
  expect(errorBox).not.toBeNull();
  expect(errorBox!.width).toBeLessThanOrEqual(372);
  await errorToast.getByRole("button", { name: "查看", exact: true }).click();
  await expect(errorToast).toHaveCount(0);
  await expect(page.locator(".topic-conversation:visible")).toBeVisible();

  // 3. Verify standard Sonner toast also exposes an inline close button inside its bounds.
  pushOverviewEvent({
    sequence: nextOffset,
    type: "task-reminder",
    taskReminder: {
      id: "reminder-toast-close-check",
      taskId: "task-toast-close-check",
      title: "核对全流量监控指标",
      dueAt: Date.now() + 60_000,
    },
  });
  const standardToast = page
    .locator('[data-sonner-toast][data-styled="true"]')
    .filter({ hasText: "核对全流量监控指标" })
    .first();
  await expect(standardToast).toBeVisible();
  await standardToast.hover();
  const stdCloseBtn = standardToast.getByRole("button", {
    name: "关闭",
    exact: true,
  });
  await expect(stdCloseBtn).toBeVisible();
  const stdMetrics = await standardToast.evaluate((el) => {
    const rect = el.getBoundingClientRect();
    const closeBtn = el.querySelector<HTMLElement>("[data-close-button]");
    const closeRect = closeBtn?.getBoundingClientRect();
    return {
      inside:
        Boolean(closeRect) &&
        closeRect!.left >= rect.left &&
        closeRect!.right <= rect.right &&
        closeRect!.top >= rect.top &&
        closeRect!.bottom <= rect.bottom,
    };
  });
  expect(stdMetrics.inside).toBe(true);
  await stdCloseBtn.click();
  await expect(standardToast).toHaveCount(0);

  // 4. Verify narrow mobile-width viewport keeps rich toast within bounds.
  await openSettings(page);
  await page.setViewportSize({ width: 420, height: 800 });
  pushOverviewEvent({
    sequence: nextOffset,
    type: "script-notification",
    agentId: agent.id,
    chatId: topicRun.chatId,
    sessionId: topicRun.sessionId,
    runId: topicRun.id,
    scriptNotification: {
      id: "notice-release-narrow",
      title: "单机房绿灯通过，已自动推进至全流量部署",
      body: RICH_RELEASE_MARKDOWN,
      severity: "info",
      createdAt: new Date().toISOString(),
    },
  });
  const narrowToast = page
    .locator('[data-sonner-toast] [data-slot="script-notification-toast"]')
    .first();
  await expect(narrowToast).toBeVisible();
  await narrowToast.hover();
  const narrowBox = await narrowToast.boundingBox();
  expect(narrowBox).not.toBeNull();
  expect(narrowBox!.x).toBeGreaterThanOrEqual(0);
  expect(narrowBox!.x + narrowBox!.width).toBeLessThanOrEqual(420);
  await narrowToast.getByRole("button", { name: "关闭", exact: true }).click();
  await expect(narrowToast).toHaveCount(0);

  expect(pageErrors).toEqual([]);
});

test("script-notification toast supports one-click mark-read, actions with payload & danger confirm, and cross-device auto-dismiss", async ({
  page,
}) => {
  test.setTimeout(90_000);
  const { url, scope } = testFixture();
  const pageErrors: string[] = [];
  page.on("pageerror", (err) => pageErrors.push(err.message));

  let realtimeClient: WebSocketRoute | null = null;
  let subscribedOverview = false;
  let nextOffset = 950_000;

  await page.routeWebSocket(/\/api\/realtime/, (ws) => {
    realtimeClient = ws;
    const server = ws.connectToServer();
    ws.onMessage((message) => {
      server.send(message);
    });
    server.onMessage((message) => {
      if (typeof message === "string" && message.includes('"subscribe"')) {
        subscribedOverview = true;
      }
      ws.send(message);
    });
  });

  const pushOverviewEvent = (event: Event) => {
    if (!realtimeClient) throw new Error("realtime websocket not connected");
    nextOffset += 1;
    realtimeClient.send(
      JSON.stringify({
        push: {
          channel: "local:overview",
          pub: {
            data: event,
            offset: nextOffset,
          },
        },
      }),
    );
  };

  await page.goto(url);
  await page.waitForURL((address) => !address.hash);

  const agentRes = await page.request.post("/api/agents", {
    data: {
      name: "Oncall Watcher",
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
      text: "监控 Oncall 群",
    },
  });
  expect(topicRes.ok()).toBeTruthy();
  const topicRun: Run = await topicRes.json();
  await waitRunStatus(page.request, topicRun.id, "completed");

  subscribedOverview = false;
  await page.reload();
  await expect
    .poll(() => Boolean(realtimeClient && subscribedOverview), {
      timeout: 15_000,
    })
    .toBe(true);

  await openSettings(page);

  const actRequests: Array<{
    runId: string;
    items: Array<{ noticeId: string; actionId?: string; editedText?: string }>;
  }> = [];

  await page.route(/\/api\/runs\/[^/]+\/notifications\/act$/, async (route) => {
    const reqUrl = new URL(route.request().url());
    const match = reqUrl.pathname.match(/\/api\/runs\/([^/]+)\/notifications\/act$/);
    const body = route.request().postDataJSON() as {
      items: Array<{ noticeId: string; actionId?: string; editedText?: string }>;
    };
    actRequests.push({ runId: match?.[1] ?? "", items: body.items });
    const isSilent = body.items.every(
      (item) => item.actionId === "ack" || item.actionId === "ignore",
    );
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({
        run: topicRun,
        sourceRun: topicRun,
        dismissed: isSilent,
      }),
    });
  });

  // 1. Plain info notification -> clicking "标为已读" sends ack and stays on Settings.
  pushOverviewEvent({
    sequence: nextOffset,
    type: "script-notification",
    agentId: agent.id,
    chatId: topicRun.chatId,
    sessionId: topicRun.sessionId,
    runId: topicRun.id,
    scriptNotification: {
      id: "notice-plain-ack",
      title: "走查文档核对结论",
      body: "确认 3 项小问题，今晚对齐即可。",
      badge: "私聊 · 测试成员",
      meta: ["12-24 16:42"],
      severity: "info",
      createdAt: new Date().toISOString(),
    },
  });

  const plainToast = page
    .locator(
      '[data-sonner-toast] [data-slot="script-notification-toast"][data-notice-id="notice-plain-ack"]',
    )
    .first();
  await expect(plainToast).toBeVisible();
  await plainToast.hover();
  await plainToast.getByRole("button", { name: "标为已读", exact: true }).click();
  await expect(plainToast).toHaveCount(0);
  expect(actRequests.at(-1)).toEqual({
    runId: topicRun.id,
    items: [{ noticeId: "notice-plain-ack", actionId: "ack" }],
  });
  // Still on Settings (did not switch away).
  await expect(page.locator(".topic-conversation:visible")).toHaveCount(0);

  // 2. Actionable notification with payload + primary / danger / subtle actions.
  pushOverviewEvent({
    sequence: nextOffset,
    type: "script-notification",
    agentId: agent.id,
    chatId: topicRun.chatId,
    sessionId: topicRun.sessionId,
    runId: topicRun.id,
    scriptNotification: {
      id: "notice-action-draft",
      title: "同事询问密钥环境变量",
      body: "本地排查确认有 3 处读取 `API_KEY`。",
      badge: "消息巡检",
      severity: "info",
      inline: true,
      payload: {
        label: "建议回复草稿",
        text: "查了代码，这 3 处都读 API_KEY，可以直接切换。",
      },
      actions: [
        { id: "send", label: "确认代发", style: "primary" },
        { id: "rollback", label: "立即回滚", style: "danger" },
        { id: "ignore", label: "暂不回复", style: "subtle" },
      ],
      createdAt: new Date().toISOString(),
    },
  });

  const actionToast = page
    .locator(
      '[data-sonner-toast] [data-slot="script-notification-toast"][data-notice-id="notice-action-draft"]',
    )
    .first();
  await expect(actionToast).toBeVisible();
  await actionToast.hover();
  await expect(
    actionToast.locator('[data-slot="script-notification-payload"]'),
  ).toContainText("可以直接切换");
  // Actionable card should NOT show a redundant "标为已读" button.
  await expect(
    actionToast.locator('[data-toast-action="mark-read"]'),
  ).toHaveCount(0);

  // Clicking danger action opens inline confirmation instead of firing immediately.
  const countBeforeDanger = actRequests.length;
  await actionToast.locator('[data-action-id="rollback"]').click();
  const confirmBar = actionToast.locator(
    '[data-slot="script-notification-confirm"]',
  );
  await expect(confirmBar).toBeVisible();
  await expect(confirmBar).toContainText("立即回滚");
  expect(actRequests.length).toBe(countBeforeDanger);

  // Cancel returns to normal action strip, then click primary "确认代发".
  await confirmBar.getByRole("button", { name: "取消", exact: true }).click();
  await expect(
    actionToast.locator('[data-slot="script-notification-actions"]'),
  ).toBeVisible();
  await actionToast.locator('[data-action-id="send"]').click();
  await expect(actionToast).toHaveCount(0);
  expect(actRequests.at(-1)).toEqual({
    runId: topicRun.id,
    items: [
      {
        noticeId: "notice-action-draft",
        actionId: "send",
        editedText: "查了代码，这 3 处都读 API_KEY，可以直接切换。",
      },
    ],
  });

  // 3. Error notification without actions -> shows "已知晓" button and acks cleanly.
  pushOverviewEvent({
    sequence: nextOffset,
    type: "script-notification",
    agentId: agent.id,
    chatId: topicRun.chatId,
    sessionId: topicRun.sessionId,
    runId: topicRun.id,
    scriptNotification: {
      id: "notice-error-ack",
      title: "单次巡检拉取超时",
      body: "稍后将自动重试。",
      severity: "error",
      createdAt: new Date().toISOString(),
    },
  });
  const errToast = page
    .locator(
      '[data-sonner-toast] [data-slot="script-notification-toast"][data-notice-id="notice-error-ack"]',
    )
    .first();
  await expect(errToast).toBeVisible();
  await errToast.hover();
  await errToast.getByRole("button", { name: "已知晓", exact: true }).click();
  await expect(errToast).toHaveCount(0);
  expect(actRequests.at(-1)).toEqual({
    runId: topicRun.id,
    items: [{ noticeId: "notice-error-ack", actionId: "ack" }],
  });

  // 4. Cross-device sync: receiving a run event with acted receipt auto-dismisses the toast.
  pushOverviewEvent({
    sequence: nextOffset,
    type: "script-notification",
    agentId: agent.id,
    chatId: topicRun.chatId,
    sessionId: topicRun.sessionId,
    runId: topicRun.id,
    scriptNotification: {
      id: "notice-remote-acted",
      title: "另一台设备待处理项",
      body: "等待确认",
      severity: "info",
      actions: [{ id: "ok", label: "确认", style: "primary" }],
      createdAt: new Date().toISOString(),
    },
  });
  const syncedToast = page
    .locator(
      '[data-sonner-toast] [data-slot="script-notification-toast"][data-notice-id="notice-remote-acted"]',
    )
    .first();
  await expect(syncedToast).toBeVisible();
  pushOverviewEvent({
    sequence: nextOffset,
    type: "run",
    agentId: agent.id,
    chatId: topicRun.chatId,
    sessionId: topicRun.sessionId,
    runId: topicRun.id,
    run: {
      ...topicRun,
      notifications: [
        {
          id: "notice-remote-acted",
          title: "另一台设备待处理项",
          body: "等待确认",
          severity: "info",
          createdAt: new Date().toISOString(),
          acted: {
            actionId: "ok",
            label: "确认",
            runId: "follow-run-1",
            actedAt: new Date().toISOString(),
          },
        },
      ],
    },
  });
  await expect(syncedToast).toHaveCount(0);

  expect(pageErrors).toEqual([]);
});

test("in-chat run notification cards render Markdown in both collapsed and expanded states", async ({
  page,
}) => {
  test.setTimeout(90_000);
  const { url, scope } = testFixture();
  const pageErrors: string[] = [];
  page.on("pageerror", (err) => pageErrors.push(err.message));

  const releaseBody = [
    "Denova **v0.10.0**（commit `19918d7f`）已通过全量 CI（#52467648000）、Windows 迁移回归（#52467595594）及发布流水线（#52467607258），远端附件核验齐全：",
    "",
    "- **主 Release（Latest）**：https://github.com/alfredxw/denova/releases/tag/v0.10.0（2 个桌面安装包 + 5 个 WebUI 包 + `checksums.txt`，共 8 个附件）",
    "- **桌面自动更新通道**：https://github.com/alfredxw/denova/releases/tag/desktop-updates-v0.10.0（macOS / Windows 更新归档与签名 manifest，共 4 个附件）",
  ].join("\n");

  let injectedNoticeRunId = "";

  await page.goto(url);
  await page.waitForURL((address) => !address.hash);

  const agentRes = await page.request.post("/api/agents", {
    data: {
      name: "Notice Markdown",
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
      text: "发布结果汇总",
    },
  });
  expect(topicRes.ok()).toBeTruthy();
  const topicRun: Run = await topicRes.json();
  await waitRunStatus(page.request, topicRun.id, "completed");
  injectedNoticeRunId = topicRun.id;

  const sampleNotice = {
    id: "notice-card-md-1",
    badge: "Release",
    meta: ["v0.10.0 · Latest", "8 Download Assets", "4 Desktop Update Assets"],
    title: "Denova v0.10.0 已正式发布",
    body: releaseBody,
    severity: "info" as const,
    createdAt: new Date().toISOString(),
  };

  await page.route("**/api/sessions/*/runs*", async (route) => {
    const response = await route.fetch();
    const json = (await response.json()) as { runs?: Run[] };
    if (Array.isArray(json.runs)) {
      json.runs = json.runs.map((run) =>
        run.id === injectedNoticeRunId
          ? { ...run, notifications: [sampleNotice] }
          : run,
      );
    }
    await route.fulfill({ response, json });
  });

  await page.reload();
  await page.getByText("发布结果汇总").first().click();

  const card = page.locator('[data-notice-id="notice-card-md-1"]').first();
  await expect(card).toBeVisible();

  const bodyWrap = card.locator('[data-notice-body="markdown"]');
  await expect(bodyWrap).toBeVisible();
  await expect(bodyWrap).toHaveClass(/notification-card-body-clamped/);

  // Markdown should already be rendered while collapsed (no leaked syntax).
  await expect(
    bodyWrap.locator("strong", { hasText: "v0.10.0" }),
  ).toBeVisible();
  await expect(
    bodyWrap.locator("code", { hasText: "19918d7f" }),
  ).toBeVisible();
  const collapsedHeight = await bodyWrap.evaluate(
    (el) => el.getBoundingClientRect().height,
  );
  expect(collapsedHeight).toBeLessThanOrEqual(80);

  // Expand to verify full Markdown structure (CJK bold, list, inline code, links).
  await card.getByRole("button", { name: "展开全文" }).click();
  await expect(bodyWrap).not.toHaveClass(/notification-card-body-clamped/);
  const expandedHeight = await bodyWrap.evaluate(
    (el) => el.getBoundingClientRect().height,
  );
  expect(expandedHeight).toBeGreaterThan(collapsedHeight + 20);

  await expect(
    bodyWrap.locator("strong", { hasText: "主 Release（Latest）" }),
  ).toBeVisible();
  await expect(
    bodyWrap.locator("strong", { hasText: "桌面自动更新通道" }),
  ).toBeVisible();
  await expect(
    bodyWrap.locator("code", { hasText: "checksums.txt" }),
  ).toBeVisible();
  await expect(bodyWrap.locator("ul > li")).toHaveCount(2);

  const links = bodyWrap.locator('a[target="_blank"]');
  await expect(links).toHaveCount(2);
  await expect(links.nth(0)).toHaveAttribute(
    "href",
    "https://github.com/alfredxw/denova/releases/tag/v0.10.0",
  );
  await expect(links.nth(1)).toHaveAttribute(
    "href",
    "https://github.com/alfredxw/denova/releases/tag/desktop-updates-v0.10.0",
  );

  const renderedText = await bodyWrap.innerText();
  expect(renderedText).not.toContain("**");
  expect(renderedText).not.toContain("`");

  // Collapse restores the clamped preview.
  await card.getByRole("button", { name: "收起" }).click();
  await expect(bodyWrap).toHaveClass(/notification-card-body-clamped/);

  expect(pageErrors).toEqual([]);
});
