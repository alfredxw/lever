import { expect, test, type Page } from "@playwright/test";
import { readFileSync } from "node:fs";
import type {
  Agent,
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

const LONG_PROMPT = [
  "我是深圳一所民办高中的高一英语老师，并且是一名青年教师。因为你带的实验班和重点班每次月考成绩都很好，你的领导让你在全校教职工大会上分享一下你管理学生、管理课堂提分的经验。",
  "帮我写一份结构清晰、接地气、有真实课堂细节的分享稿，大概 10 分钟左右。",
  "第一部分：刚接手实验班和重点班时遇到的实际挑战，包括词汇基础差异、晚自习效率以及早读开口率。",
  "第二部分：平时抓常规落地的具体做法，比如默写闭环、错题二次过关、分组结对督学和分层作业设计。",
  "第三部分：期中期末及月考前的冲刺节奏安排，怎样帮学生稳住阅读理解与七选五的得分率。",
  "第四部分：作为青年教师如何平衡严格要求与情绪价值，避免说教感，多给学生可感知的正反馈。",
  "第五部分：结尾需要致谢备课组与年级组同事，并附上隐藏在文末的检索标记 TAIL_KEYWORD_9876。",
].join("\n\n");

const SHORT_PROMPT = "这是一条两行以内的简短用户消息，不需要折叠。";

async function seedCollapseChat(
  page: Page,
  { theme = "light" }: { theme?: "light" | "dark" } = {},
) {
  const { url, scope } = fixtureContext();
  await page.addInitScript((preferredTheme) => {
    localStorage.setItem("lever:language", "zh-CN");
    localStorage.setItem("lever:theme", preferredTheme);
  }, theme);

  const created = "2026-12-13T09:00:00.000Z";
  const finished = "2026-12-13T09:01:00.000Z";

  const agent: Agent = {
    id: "agent-collapse",
    name: "长消息测试",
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
    updatedAt: finished,
  };

  const chat: Chat = {
    id: "chat-collapse",
    agentId: agent.id,
    title: "长消息折叠测试",
    source: "user",
    createdAt: created,
    updatedAt: finished,
  };

  const mainSession: Session = {
    id: "session-collapse-main",
    agentId: agent.id,
    chatId: chat.id,
    kind: "main",
    nativeId: "",
    roots: agent.profile.roots,
    primaryRootId: agent.profile.primaryRootId,
    selection,
    createdAt: created,
  };

  const topicSession: Session = {
    id: "session-collapse-topic",
    agentId: agent.id,
    chatId: chat.id,
    kind: "topic",
    title: "长问题话题",
    nativeId: "",
    roots: agent.profile.roots,
    primaryRootId: agent.profile.primaryRootId,
    selection,
    createdAt: created,
  };

  const runs: Run[] = [
    {
      id: "run-short",
      chatId: chat.id,
      sessionId: mainSession.id,
      agentId: agent.id,
      sequence: 1,
      selection,
      input: SHORT_PROMPT,
      attachments: [],
      handoff: false,
      status: "completed",
      items: [{ id: "i1", kind: "text", text: "收到，简短回复。", status: "completed" }],
      createdAt: created,
      finishedAt: finished,
    },
    {
      id: "run-long-topic",
      chatId: chat.id,
      sessionId: topicSession.id,
      agentId: agent.id,
      sequence: 1,
      selection,
      input: LONG_PROMPT,
      attachments: [],
      handoff: false,
      status: "completed",
      items: [{ id: "i2", kind: "text", text: "话题里的回复。", status: "completed" }],
      createdAt: created,
      finishedAt: finished,
    },
    {
      id: "run-long",
      chatId: chat.id,
      sessionId: mainSession.id,
      agentId: agent.id,
      sequence: 2,
      selection,
      input: LONG_PROMPT,
      attachments: [],
      handoff: false,
      status: "completed",
      items: [
        {
          id: "i3",
          kind: "text",
          text: "好的，这是一份 10 分钟全校教职工大会经验分享稿大纲。",
          status: "completed",
        },
      ],
      createdAt: created,
      finishedAt: finished,
    },
  ];

  const overview: Overview = {
    cursor: 3,
    agents: [agent],
    chats: [chat],
    conversations: [
      {
        id: mainSession.id,
        agentId: agent.id,
        chatId: chat.id,
        kind: "main",
        title: chat.title,
        preview: "好的，这是一份 10 分钟全校教职工大会经验分享稿大纲。",
        messageAt: finished,
        unreadSequence: 2,
      },
    ],
    runs: [],
    requests: [],
    dataDir: "",
    homeDir: "",
    deviceId: "fixture",
    deviceName: "fixture",
    platform: process.platform,
  };

  const view: ChatView = {
    chat,
    sessions: [mainSession, topicSession],
    entries: [
      { kind: "main", sessionId: mainSession.id, runId: "run-short", replyCount: 0 },
      { kind: "topic", sessionId: topicSession.id, runId: "run-long-topic", replyCount: 0 },
      { kind: "main", sessionId: mainSession.id, runId: "run-long", replyCount: 0 },
    ],
    runs,
    hasMore: false,
    cursor: 3,
  };

  await page.route(
    (reqUrl) => reqUrl.pathname === "/api/overview",
    (route) => route.fulfill({ json: overview }),
  );
  await page.route(/\/api\/chats\/chat-collapse(\?|$)/, (route) =>
    route.fulfill({ json: view }),
  );
  await page.route(/\/api\/chats\/chat-collapse\/delegations/, (route) =>
    route.fulfill({ json: { outgoing: {} } }),
  );
  await page.route(/\/api\/chats\/chat-collapse\/search/, (route) =>
    route.fulfill({ json: { matches: [] } }),
  );

  await page.goto(url);
  await expect(page.locator('[data-run-id="run-long"]')).toBeVisible();
}

test("virtual topic rows never measure the full prompt before folding", async ({
  page,
}) => {
  // Sample at mount, before ResizeObserver can change the virtual scroll
  // range and evict the card. Checking only the settled height misses the loop.
  await page.addInitScript(() => {
    const observer = new MutationObserver(() => {
      const viewport = document.querySelector<HTMLElement>(
        '[data-session-id="session-collapse-topic"] .user-message-body-viewport',
      );
      if (!viewport?.clientHeight) return;
      viewport.dataset.mountHeight = String(viewport.clientHeight);
      observer.disconnect();
    });
    observer.observe(document, { childList: true, subtree: true });
  });
  await seedCollapseChat(page);
  const viewport = page.locator(
    '[data-session-id="session-collapse-topic"] [data-collapsed="true"] .user-message-body-viewport',
  );
  await expect(viewport).toBeVisible();
  const metrics = await viewport.evaluate((el) => ({
    initial: Number(el.dataset.mountHeight),
    folded: el.clientHeight,
    full: el.scrollHeight,
  }));
  expect(metrics.full).toBeGreaterThan(metrics.folded);
  expect(metrics.initial).toBe(metrics.folded);
});

test("long user messages collapse with bottom fade, expand cleanly, and preserve topic chrome", async ({
  page,
}) => {
  await seedCollapseChat(page, { theme: "dark" });

  // 1. Short user message must NOT collapse.
  const shortRun = page.locator('[data-run-id="run-short"]');
  await expect(shortRun.locator(".user-message-body")).not.toHaveAttribute(
    "data-collapsed",
    "true",
  );
  await expect(shortRun.locator(".user-message-toggle")).toHaveCount(0);

  // 2. Long user message auto-collapses with fade mask & bottom-right expand toggle.
  const longRun = page.locator('[data-run-id="run-long"]');
  const longBody = longRun.locator(".user-message-body");
  const longViewport = longRun.locator(".user-message-body-viewport");
  const toggle = longRun.locator(".user-message-toggle");

  await expect(longBody).toHaveAttribute("data-collapsed", "true");
  await expect(toggle).toBeVisible();
  await expect(toggle).toHaveAttribute("aria-expanded", "false");
  await expect(toggle).toHaveAttribute("aria-label", "展开完整消息");

  const collapsedMetrics = await longViewport.evaluate((el) => {
    const cs = getComputedStyle(el);
    return {
      height: el.getBoundingClientRect().height,
      maskImage: cs.maskImage || cs.webkitMaskImage,
      overflow: cs.overflow,
    };
  });
  expect(collapsedMetrics.height).toBeGreaterThan(100);
  expect(collapsedMetrics.height).toBeLessThan(165);
  expect(collapsedMetrics.maskImage).toContain("linear-gradient");

  // 3. Topic card also collapses long root prompt while keeping topic controls visible.
  const topicCard = page.locator('[data-session-id="session-collapse-topic"]');
  await expect(topicCard.locator(".user-message-body")).toHaveAttribute(
    "data-collapsed",
    "true",
  );
  await expect(topicCard.locator(".topic-expand")).toBeVisible();

  // 4. Focus-visible must not show a focus ring/outline.
  await toggle.focus();
  const focusStyles = await toggle.evaluate((el) => {
    const cs = getComputedStyle(el);
    return { outlineStyle: cs.outlineStyle, outlineWidth: cs.outlineWidth };
  });
  expect(
    focusStyles.outlineStyle === "none" || focusStyles.outlineWidth === "0px",
  ).toBe(true);

  // 5. Clicking expand shows the full text and moves the collapse button below the text.
  await toggle.click();
  await expect(longBody).not.toHaveAttribute("data-collapsed", "true");
  await expect(toggle).toHaveAttribute("aria-expanded", "true");
  await expect(toggle).toHaveAttribute("aria-label", "收起消息");

  // Wait for height animation to settle.
  await page.waitForTimeout(300);
  const expandedLayout = await longBody.evaluate((body) => {
    const viewport = body.querySelector(".user-message-body-viewport")!;
    const button = body.querySelector(".user-message-toggle")!;
    return {
      viewportBottom: viewport.getBoundingClientRect().bottom,
      viewportHeight: viewport.getBoundingClientRect().height,
      buttonTop: button.getBoundingClientRect().top,
    };
  });
  expect(expandedLayout.viewportHeight).toBeGreaterThan(
    collapsedMetrics.height + 80,
  );
  // Collapse pill sits cleanly below the last line of text (no overlap).
  expect(expandedLayout.buttonTop).toBeGreaterThanOrEqual(
    expandedLayout.viewportBottom - 1,
  );

  // 6. Clicking collapse folds it back to collapsed height with fade.
  await toggle.click();
  await expect(longBody).toHaveAttribute("data-collapsed", "true");
  await expect(toggle).toHaveAttribute("aria-expanded", "false");
  await page.waitForTimeout(300);
  const recollapsedHeight = await longViewport.evaluate(
    (el) => el.getBoundingClientRect().height,
  );
  expect(recollapsedHeight).toBeLessThan(165);
});

test("conversation find auto-expands a collapsed user message when jumping to a hidden match", async ({
  page,
}) => {
  await seedCollapseChat(page, { theme: "light" });

  const topicCard = page.locator('[data-session-id="session-collapse-topic"]');
  const topicBody = topicCard.locator(".user-message-body");
  const longRun = page.locator('[data-run-id="run-long"]');
  const longBody = longRun.locator(".user-message-body");
  await expect(topicBody).toHaveAttribute("data-collapsed", "true");
  await expect(longBody).toHaveAttribute("data-collapsed", "true");

  // Open Conversation Find (Cmd/Ctrl+F) and search for the hidden tail keyword.
  await page.keyboard.press(
    process.platform === "darwin" ? "Meta+f" : "Control+f",
  );
  const findInput = page.locator(".conversation-find-input");
  await expect(findInput).toBeVisible();
  await findInput.fill("TAIL_KEYWORD_9876");

  // Initial match (1 / 2) in the topic card auto-expands it.
  await expect(topicBody).not.toHaveAttribute("data-collapsed", "true", {
    timeout: 5000,
  });

  // Stepping to match 2 / 2 in the main turn auto-expands that collapsed user message too.
  await findInput.press("Enter");
  await expect(longBody).not.toHaveAttribute("data-collapsed", "true", {
    timeout: 5000,
  });
});
