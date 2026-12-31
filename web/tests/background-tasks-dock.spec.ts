import { expect, test, type Page } from "@playwright/test";
import { readFileSync } from "node:fs";
import type {
  Agent,
  BackgroundTask,
  Chat,
  ChatView,
  Overview,
  Run,
  Session,
} from "../src/api/types.gen";

const selection = { provider: "codex", model: "", effort: "", fast: false };

function fixtureContext() {
  return JSON.parse(
    readFileSync(
      process.env.LEVER_TEST_CONTEXT ?? "../output/e2e/context.json",
      "utf8",
    ),
  ) as { url: string; scope: string };
}

async function seedBackgroundTasksChat(
  page: Page,
  {
    tasks,
    theme = "light",
    language = "en-US",
  }: {
    tasks: BackgroundTask[];
    theme?: "light" | "dark";
    language?: "en-US" | "zh-CN";
  },
) {
  const { url, scope } = fixtureContext();
  await page.addInitScript(
    ({ preferredTheme, preferredLang }) => {
      localStorage.setItem("lever:language", preferredLang);
      localStorage.setItem("lever:theme", preferredTheme);
    },
    { preferredTheme: theme, preferredLang: language },
  );

  const created = "2026-12-31T08:00:00.000Z";
  const agent: Agent = {
    id: "agent-bg-tasks",
    name: "Background Tasks Agent",
    profile: {
      provider: selection.provider,
      model: selection.model,
      roots: [{ id: "root", path: scope }],
      primaryRootId: "root",
      permission: "ask",
      instructions: "",
      skills: [],
      delegations: [],
    },
    archived: false,
    createdAt: created,
    updatedAt: created,
  };

  const chat: Chat = {
    id: "chat-bg-tasks",
    agentId: agent.id,
    title: "Background Tasks Verification",
    source: "user",
    createdAt: created,
    updatedAt: created,
  };

  const mainSession: Session = {
    id: "session-bg-tasks-main",
    agentId: agent.id,
    chatId: chat.id,
    kind: "main",
    nativeId: "",
    roots: agent.profile.roots,
    primaryRootId: agent.profile.primaryRootId,
    selection,
    createdAt: created,
  };

  const longChatBody = Array.from(
    { length: 18 },
    (_, i) =>
      `第 ${i + 1} 段排查记录：定位到一个可复现的开销。鼠标停在会话区滚动时，部分悬停样式会让浏览器重算整条消息的样式，隔离实验把同一段滚动的累计重算量从约 2.46 万个元素降到 1.23 万个。`,
  ).join("\n\n");

  const activeRun: Run = {
    id: "run-bg-active",
    chatId: chat.id,
    sessionId: mainSession.id,
    agentId: agent.id,
    sequence: 1,
    selection,
    input: "并行跑一下 runtime 和 web 回归，同时检查多端状态。",
    attachments: [],
    handoff: false,
    status: "running",
    items: [{ id: "i1", kind: "text", text: longChatBody, status: "running" }],
    backgroundTasks: tasks,
    canFinishWaiting: false,
    createdAt: created,
    startedAt: created,
  };

  const overview: Overview = {
    cursor: 1,
    agents: [agent],
    chats: [chat],
    conversations: [
      {
        id: mainSession.id,
        agentId: agent.id,
        chatId: chat.id,
        kind: "main",
        title: chat.title,
        preview: "并行跑一下 runtime 和 web 回归",
        messageAt: created,
        unreadSequence: 1,
      },
    ],
    runs: [activeRun],
    requests: [],
    dataDir: "",
    homeDir: "",
    deviceId: "fixture",
    deviceName: "fixture",
    platform: process.platform,
  };

  const view: ChatView = {
    chat,
    sessions: [mainSession],
    entries: [
      {
        kind: "main",
        sessionId: mainSession.id,
        runId: activeRun.id,
        replyCount: 0,
      },
    ],
    runs: [activeRun],
    hasMore: false,
    cursor: 1,
  };

  await page.route(
    (reqUrl) => reqUrl.pathname === "/api/overview",
    (route) => route.fulfill({ json: overview }),
  );
  await page.route(/\/api\/chats\/chat-bg-tasks(\?|$)/, (route) =>
    route.fulfill({ json: view }),
  );
  await page.route(/\/api\/chats\/chat-bg-tasks\/delegations/, (route) =>
    route.fulfill({ json: { outgoing: {} } }),
  );
  await page.route(/\/api\/chats\/chat-bg-tasks\/search/, (route) =>
    route.fulfill({ json: { matches: [] } }),
  );

  await page.goto(url);
  await expect(
    page.locator('section[aria-label="Background tasks"]'),
  ).toBeVisible();
}

test("expanded background tasks never clip cards and scroll cleanly when overflowing", async ({
  page,
}) => {
  const startedAt = new Date(Date.now() - 5 * 60_000).toISOString();
  const tasks: BackgroundTask[] = [
    {
      id: "task-runtime",
      kind: "subagent",
      title: "runtime",
      status: "running",
      startedAt,
      autoCallback: true,
      outputPreview:
        "离线回归通过。用户选择“留下”后，笔记窗仍可编辑，也能重新打开主窗。另有一条 Windows 更新风险已复现，安装器在用户能取消退出之前就已启动，此时自动恢复任务可能与安装冲突，我会保留现有安装流程并单列说明。",
    },
    {
      id: "task-web",
      kind: "subagent",
      title: "web",
      status: "running",
      startedAt: new Date(Date.now() - 23 * 60_000).toISOString(),
      autoCallback: true,
      outputPreview:
        "Android 最终复跑 110 项全部通过。新增用例用实际的历史合并逻辑复现了旧页面把待审批改成已处理的情况，也验证了恢复后会丢失这次已读取，iOS 模拟器构建还在进行。",
    },
    {
      id: "task-ios",
      kind: "subagent",
      title: "ios",
      status: "running",
      startedAt,
      autoCallback: true,
      outputPreview: Array.from(
        { length: 22 },
        (_, i) =>
          `[ios-sim step ${String(i + 1).padStart(2, "0")}] Running XCTest suite case for background task dock scrolling and live output preview`,
      ).join("\n"),
    },
    {
      id: "task-android",
      kind: "command",
      title: "android gradle test",
      command: "./gradlew :app:testDebugUnitTest --tests '*BackgroundTasks*'",
      status: "running",
      startedAt,
      autoCallback: true,
      outputPreview:
        "Gradle task :app:testDebugUnitTest UP-TO-DATE\nAll 42 unit tests passed.\nTAIL_MARKER_ANDROID_OK",
    },
  ];

  await seedBackgroundTasksChat(page, { tasks, theme: "light", language: "en-US" });

  const dock = page.locator('section[aria-label="Background tasks"]');
  await dock.getByRole("button", { name: "View", exact: true }).click();

  const scrollBox = dock.locator("[data-background-tasks-scroll]");
  await expect(scrollBox).toBeVisible();

  // Open output for every task card.
  const outputButtons = scrollBox.getByRole("button", {
    name: "Output",
    exact: true,
  });
  const count = await outputButtons.count();
  expect(count).toBe(4);
  for (let i = 0; i < count; i++) {
    await outputButtons.first().click();
  }

  // Wait for expand animation to settle.
  await page.waitForTimeout(260);

  // Verify no task card is squished/clipped by flex shrinking, and outer scroll box overflows.
  const layout = await scrollBox.evaluate((el) => {
    const cards = Array.from(
      el.querySelectorAll<HTMLElement>("[data-background-task-card]"),
    );
    const cardMetrics = cards.map((card) => {
      const pre = card.querySelector("pre");
      return {
        id: card.dataset.backgroundTaskCard,
        cardClientHeight: card.clientHeight,
        cardScrollHeight: card.scrollHeight,
        preClientHeight: pre ? pre.clientHeight : 0,
        preScrollHeight: pre ? pre.scrollHeight : 0,
      };
    });
    return {
      containerClientHeight: el.clientHeight,
      containerScrollHeight: el.scrollHeight,
      overflowY: getComputedStyle(el).overflowY,
      cards: cardMetrics,
    };
  });

  expect(layout.overflowY).toBe("auto");
  expect(layout.containerScrollHeight).toBeGreaterThan(
    layout.containerClientHeight + 40,
  );
  for (const card of layout.cards) {
    expect(
      card.cardScrollHeight,
      `card ${card.id} must not be clipped by flex shrink`,
    ).toBeLessThanOrEqual(card.cardClientHeight + 1);
  }
  const runtimeCard = layout.cards.find((c) => c.id === "task-runtime")!;
  expect(runtimeCard.preScrollHeight).toBeLessThanOrEqual(
    runtimeCard.preClientHeight + 1,
  );
  const iosCard = layout.cards.find((c) => c.id === "task-ios")!;
  expect(iosCard.preScrollHeight).toBeGreaterThan(iosCard.preClientHeight + 40);

  // Verify status dots actually keep their background color (not stripped by tailwind-merge).
  const dotBg = await dock.locator(".background-task-dot-pulse").first().evaluate(
    (el) => getComputedStyle(el).backgroundColor,
  );
  expect(dotBg).not.toBe("rgba(0, 0, 0, 0)");
  expect(dotBg).not.toBe("transparent");

  // Capture light screenshot from the top of the list (directly mirroring 2+ open cards).
  await scrollBox.evaluate((el) => {
    el.scrollTop = 0;
  });
  await dock.screenshot({
    path: "../output/e2e/background-tasks-dock-light.png",
    animations: "disabled",
  });

  // Verify real wheel scrolling works on the expanded container and reaches the bottom task.
  const box = (await scrollBox.boundingBox())!;
  await page.mouse.move(box.x + box.width / 2, box.y + 30);
  await page.mouse.wheel(0, 600);
  await expect
    .poll(() => scrollBox.evaluate((el) => el.scrollTop))
    .toBeGreaterThan(100);

  await scrollBox.evaluate((el) => {
    el.scrollTop = el.scrollHeight;
  });
  await expect(scrollBox.getByText("TAIL_MARKER_ANDROID_OK")).toBeVisible();
  await expect(
    scrollBox.getByText(
      "Receives native completion callback; you can keep chatting",
    ),
  ).toBeVisible();

  // Check dark mode screenshot as well.
  await page.evaluate(() => {
    document.documentElement.classList.add("dark");
  });
  await scrollBox.evaluate((el) => {
    el.scrollTop = 0;
  });
  await page.waitForTimeout(100);
  await dock.screenshot({
    path: "../output/e2e/background-tasks-dock-dark.png",
    animations: "disabled",
  });
});
