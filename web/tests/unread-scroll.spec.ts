import { randomUUID } from "node:crypto";
import { readFileSync } from "node:fs";
import { expect, test, type Locator, type Page } from "@playwright/test";
import type { Agent, Overview, Run } from "../src/api/types.gen";

function fixtureContext() {
  return JSON.parse(
    readFileSync(
      process.env.LEVER_TEST_CONTEXT ?? "../output/e2e/context.json",
      "utf8",
    ),
  ) as {
    url: string;
    scope: string;
  };
}

// A canonical main conversation is opened from its Agent, while other
// sessions open as previews. Use two Agents to switch the actual main pane.
async function seedMainChats(page: Page, agent: Agent) {
  const response = await page.request.post("/api/agents", {
    data: { name: `${agent.name} B`, profile: agent.profile },
  });
  expect(response.ok()).toBe(true);
  const agentB = (await response.json()) as Agent;
  const createChat = async (owner: Agent) => {
    const res = await page.request.post("/api/chats", {
      data: { agentId: owner.id, title: owner.name },
    });
    expect(res.ok()).toBe(true);
    return (await res.json()) as { id: string };
  };
  const row = (owner: Agent) =>
    page.locator(`#agent-sidebar [data-agent-id="${owner.id}"] .agent-select`);
  return {
    chatA: await createChat(agent),
    chatB: await createChat(agentB),
    chatARow: row(agent),
    chatBRow: row(agentB),
  };
}

async function waitRunCompleted(
  page: Page,
  sessionId: string,
  runId: string,
): Promise<Run> {
  let completed: Run | undefined;
  await expect
    .poll(
      async () => {
        const data = (await (
          await page.request.get(`/api/sessions/${sessionId}/runs`)
        ).json()) as { runs: Run[] };
        const found = data.runs.find((item) => item.id === runId);
        if (found?.status === "completed") completed = found;
        return found?.status;
      },
      { intervals: [50, 100] },
    )
    .toBe("completed");
  return completed!;
}

async function expectAlignedAtStartOfRun(panel: Locator, runId: string) {
  const viewport = panel.locator(".chat-scroll");
  const run = panel.locator(`[data-run-id="${runId}"]`);
  await expect(run).toBeVisible();
  // Search and unread reveals address the server run even if the virtual
  // row keeps its optimistic command key through confirmation.
  await expect(panel.locator(`[data-message-id="${runId}"]`)).toBeVisible();
  await expect(
    panel.getByRole("button", { name: "回到最新消息", exact: true }),
  ).toBeVisible();
  await expect
    .poll(async () =>
      viewport.evaluate((node, id) => {
        const item = node.querySelector<HTMLElement>(`[data-run-id="${id}"]`);
        if (!item) return null;
        const view = node.getBoundingClientRect();
        const rect = item.getBoundingClientRect();
        return {
          topOffset: Math.round(rect.top - view.top),
          bottomBeyondView: Math.round(rect.bottom - view.bottom),
          distanceFromBottom: Math.round(
            node.scrollHeight - node.clientHeight - node.scrollTop,
          ),
        };
      }, runId),
    )
    .toEqual(
      expect.objectContaining({
        // Row starts near the top edge (with 24-32px breathing room) while its
        // long reply continues well below the viewport.
        topOffset: expect.any(Number),
        bottomBeyondView: expect.any(Number),
        distanceFromBottom: expect.any(Number),
      }),
    );

  const metrics = await viewport.evaluate((node, id) => {
    const item = node.querySelector<HTMLElement>(`[data-run-id="${id}"]`)!;
    const view = node.getBoundingClientRect();
    const rect = item.getBoundingClientRect();
    return {
      topOffset: rect.top - view.top,
      bottomBeyondView: rect.bottom - view.bottom,
      distanceFromBottom:
        node.scrollHeight - node.clientHeight - node.scrollTop,
    };
  }, runId);
  expect(metrics.topOffset).toBeGreaterThanOrEqual(-4);
  expect(metrics.topOffset).toBeLessThanOrEqual(48);
  expect(metrics.bottomBeyondView).toBeGreaterThan(200);
  expect(metrics.distanceFromBottom).toBeGreaterThan(200);
}

test("opening unread Chats and Topics lands at the start of the first unread message", async ({
  page,
}) => {
  test.setTimeout(90_000);
  const { url, scope } = fixtureContext();
  await page.setViewportSize({ width: 1360, height: 760 });
  await page.goto(url);
  await page.waitForURL((location) => !location.hash);

  // Long agent instructions make fakeruntime echo a tall (~2400px) reply for
  // even a one-line user prompt.
  const longInstructions = Array.from(
    { length: 40 },
    (_, i) =>
      `第 ${i + 1} 节详细分析：这是用于验证超长回复滚动定位的正文段落，确保整条回复显著超出视口高度。`,
  ).join("\n\n");

  const agentResponse = await page.request.post("/api/agents", {
    data: {
      name: "长回复未读定位",
      profile: {
        provider: "codex",
        roots: [{ id: "root", path: scope }],
        primaryRootId: "root",
        permission: "ask",
        instructions: longInstructions,
        skills: [],
        delegations: [],
      },
    },
  });
  expect(agentResponse.ok()).toBe(true);
  const agent = (await agentResponse.json()) as Agent;

  const { chatA, chatB, chatARow, chatBRow } = await seedMainChats(page, agent);

  const postAndWait = async (
    chatId: string,
    operation: "main" | "topic" | "reply",
    text: string,
    sessionId?: string,
  ): Promise<Run> => {
    const res = await page.request.post("/api/messages", {
      data: {
        chatId,
        sessionId,
        commandId: randomUUID(),
        operation,
        text,
      },
    });
    expect(res.ok()).toBe(true);
    const run = (await res.json()) as Run;
    return waitRunCompleted(page, run.sessionId, run.id);
  };

  // Seed initial read turns in both chats so both appear in the sidebar.
  const turn1 = await postAndWait(chatA.id, "main", "第一轮已读问题");
  await postAndWait(chatB.id, "main", "中转占位问题");

  await page.reload();
  const sidebar = page.locator("#agent-sidebar");
  const agentGroup = sidebar.locator(`[data-agent-id="${agent.id}"]`);
  await expect(agentGroup).toBeVisible();
  if ((await agentGroup.getAttribute("aria-expanded")) === "false") {
    await agentGroup.getByRole("button").first().click();
  }

  // Open Chat A once so turn 1 is marked read, then switch to Chat B.
  await chatARow.click();
  const chatAPanel = page.locator(
    `[id="panel-${encodeURIComponent(`chats:${agent.id}`)}"]`,
  );
  await expect(
    chatAPanel.locator(`[data-run-id="${turn1.id}"]`),
  ).toBeVisible();
  await expect(chatARow.locator(".agent-unread")).toHaveCount(0);

  await chatBRow.click();
  await expect(chatAPanel.locator(`[data-run-id="${turn1.id}"]`)).toBeHidden();

  // 1. Single long unread reply arrives in background retained Chat A.
  const turn2 = await postAndWait(chatA.id, "main", "第二轮超长未读问题");
  expect(turn2.unreadSequence ?? 0).toBeGreaterThan(0);
  await expect(chatARow.locator(".agent-unread")).toBeVisible();

  await chatARow.click();
  await expect(chatARow.locator(".agent-unread")).toHaveCount(0);
  await expectAlignedAtStartOfRun(chatAPanel, turn2.id);
  // Wait past the reveal settle window and confirm position remains stable.
  await page.waitForTimeout(550);
  await expectAlignedAtStartOfRun(chatAPanel, turn2.id);

  // 2. Multiple unread replies arrive while away -> lands at the FIRST unread one.
  await chatBRow.click();
  const turn3 = await postAndWait(chatA.id, "main", "第三轮首条未读");
  const turn4 = await postAndWait(chatA.id, "main", "第四轮后续未读");
  await expect(chatARow.locator(".agent-unread")).toBeVisible();

  await chatARow.click();
  await expect(chatARow.locator(".agent-unread")).toHaveCount(0);
  await expectAlignedAtStartOfRun(chatAPanel, turn3.id);
  // Confirm turn 4 is below the viewport (we landed on turn 3, not turn 4).
  const turn4Below = await chatAPanel
    .locator(".chat-scroll")
    .evaluate((node, id) => {
      const item = node.querySelector<HTMLElement>(`[data-run-id="${id}"]`);
      if (!item) return true;
      return item.getBoundingClientRect().top > node.getBoundingClientRect().bottom;
    }, turn4.id);
  expect(turn4Below).toBe(true);

  // 3. Unread Topic opened fresh lands at the start of its first unread message.
  await chatBRow.click();
  const topicRoot = await postAndWait(chatA.id, "topic", "未读长回复话题");
  const topicRow = sidebar.locator(`[data-session-id="${topicRoot.sessionId}"]`);
  if ((await agentGroup.getAttribute("aria-expanded")) === "false") {
    await agentGroup.locator(".agent-activity-toggle").click();
  }
  await expect(topicRow.locator(".agent-unread")).toBeVisible();

  await topicRow.click();
  const topicPanel = page.locator(
    `[id="panel-${encodeURIComponent(`topic:${topicRoot.sessionId}`)}"]`,
  );
  await expect(topicRow.locator(".agent-unread")).toHaveCount(0);
  await expectAlignedAtStartOfRun(topicPanel, topicRoot.id);
  await page.waitForTimeout(550);
  await expectAlignedAtStartOfRun(topicPanel, topicRoot.id);

  // 4. Follow-up unread reply in the same Topic (while side pane is hidden)
  // jumps to the follow-up turn instead of staying on the first turn.
  const nav = page.getByRole("navigation", { name: "主导航" });
  await nav.getByRole("button", { name: "工作", exact: true }).click();
  await expect(topicPanel).toHaveAttribute("data-visible", "false");

  const topicReply = await postAndWait(
    chatA.id,
    "reply",
    "话题第二轮未读追问",
    topicRoot.sessionId,
  );
  // The pinned, already-read root is outside the newest page. The first
  // unread reply must be located in the earlier page, even across that gap.
  for (let i = 0; i < 12; i++) {
    await postAndWait(chatA.id, "reply", `后续未读追问 ${i + 1}`, topicRoot.sessionId);
  }
  await nav.getByRole("button", { name: "智能体", exact: true }).click();
  // Returning to Agents with the Topic already visible in the side pane opens
  // it while unread and jumps directly to the start of the follow-up turn.
  await expect(topicRow.locator(".agent-unread")).toHaveCount(0);
  await expectAlignedAtStartOfRun(topicPanel, topicReply.id);
  await page.waitForTimeout(550);
  await expectAlignedAtStartOfRun(topicPanel, topicReply.id);

  // 5. Already-read Topic preserves manual reading position and bottom scroll.
  const topicScroll = topicPanel.locator(".chat-scroll");
  const savedTop = await topicScroll.evaluate((node) => {
    node.dispatchEvent(new WheelEvent("wheel", { deltaY: 120, bubbles: true }));
    node.scrollTop += 400;
    return node.scrollTop;
  });
  await nav.getByRole("button", { name: "工作", exact: true }).click();
  await expect(topicPanel).toHaveAttribute("data-visible", "false");
  await nav.getByRole("button", { name: "智能体", exact: true }).click();
  await expect
    .poll(() =>
      topicScroll.evaluate(
        (node, target) => Math.abs(node.scrollTop - target),
        savedTop,
      ),
    )
    .toBeLessThan(8);

  await topicPanel
    .getByRole("button", { name: "回到最新消息", exact: true })
    .click();
  await expect
    .poll(() =>
      topicScroll.evaluate(
        (node) => node.scrollHeight - node.clientHeight - node.scrollTop,
      ),
    )
    .toBeLessThanOrEqual(2);
  await nav.getByRole("button", { name: "工作", exact: true }).click();
  await nav.getByRole("button", { name: "智能体", exact: true }).click();
  await expect
    .poll(() =>
      topicScroll.evaluate(
        (node) => node.scrollHeight - node.clientHeight - node.scrollTop,
      ),
    )
    .toBeLessThanOrEqual(2);

  // 6. Expanding an unread Topic inline inside Chat also lands at its start.
  const inlineTopic = await postAndWait(chatA.id, "topic", "内联未读长话题");
  await chatARow.click();
  const latestBtn = chatAPanel.getByRole("button", {
    name: "回到最新消息",
    exact: true,
  });
  if (await latestBtn.isVisible()) await latestBtn.click();
  const inlineCard = chatAPanel.locator(
    `.topic-thread[data-session-id="${inlineTopic.sessionId}"]`,
  );
  await expect(inlineCard).toBeVisible();
  await inlineCard.locator(".topic-expand").click();
  await expectAlignedAtStartOfRun(chatAPanel, inlineTopic.id);
});

test("opening an unread conversation with a short reply keeps the bottom naturally visible", async ({
  page,
}) => {
  test.setTimeout(60_000);
  const { url, scope } = fixtureContext();
  await page.setViewportSize({ width: 1360, height: 760 });
  await page.goto(url);
  await page.waitForURL((location) => !location.hash);

  const agentResponse = await page.request.post("/api/agents", {
    data: {
      name: "短回复未读定位",
      profile: {
        provider: "codex",
        roots: [{ id: "root", path: scope }],
        primaryRootId: "root",
        permission: "ask",
        instructions: "简短回复即可。",
        skills: [],
        delegations: [],
      },
    },
  });
  expect(agentResponse.ok()).toBe(true);
  const agent = (await agentResponse.json()) as Agent;

  const { chatA, chatB, chatARow, chatBRow } = await seedMainChats(page, agent);

  const postAndWait = async (chatId: string, text: string): Promise<Run> => {
    const res = await page.request.post("/api/messages", {
      data: {
        chatId,
        commandId: randomUUID(),
        operation: "main",
        text,
      },
    });
    expect(res.ok()).toBe(true);
    const run = (await res.json()) as Run;
    return waitRunCompleted(page, run.sessionId, run.id);
  };

  // Seed enough earlier messages so the chat scrolls, then read them.
  const filler = Array.from({ length: 10 }, (_, i) => `历史段落 ${i + 1}`).join(
    "\n\n",
  );
  for (let i = 1; i <= 4; i++) {
    await postAndWait(chatA.id, `历史消息 ${i}\n\n${filler}`);
  }
  await postAndWait(chatB.id, "中转消息");

  await page.reload();
  await chatARow.click();
  const chatAPanel = page.locator(
    `[id="panel-${encodeURIComponent(`chats:${agent.id}`)}"]`,
  );
  await expect(chatARow.locator(".agent-unread")).toHaveCount(0);

  await chatBRow.click();
  const shortUnread = await postAndWait(chatA.id, "收到一条简短未读消息");
  await expect(chatARow.locator(".agent-unread")).toBeVisible();

  await chatARow.click();
  await expect(chatARow.locator(".agent-unread")).toHaveCount(0);
  const unreadItem = chatAPanel.locator(`[data-run-id="${shortUnread.id}"]`);
  await expect(unreadItem).toBeVisible();
  // Short unread reply clamps cleanly to the bottom of the conversation.
  await expect
    .poll(() =>
      chatAPanel
        .locator(".chat-scroll")
        .evaluate(
          (node) => node.scrollHeight - node.clientHeight - node.scrollTop,
        ),
    )
    .toBeLessThanOrEqual(2);
  await expect(
    chatAPanel.getByRole("button", { name: "回到最新消息", exact: true }),
  ).toHaveCount(0);
});

test("reopening a Topic whose newly completed reply was already read elsewhere discards stale scroll position and lands at the bottom", async ({
  page,
}) => {
  test.setTimeout(90_000);
  const { url, scope } = fixtureContext();
  await page.setViewportSize({ width: 1360, height: 760 });
  await page.goto(url);
  await page.waitForURL((location) => !location.hash);

  const longInstructions = Array.from(
    { length: 40 },
    (_, i) =>
      `第 ${i + 1} 节详细分析：这是用于验证跨端同步已读后话题滚到底部的长回复段落。`,
  ).join("\n\n");

  const agentResponse = await page.request.post("/api/agents", {
    data: {
      name: "跨端已读滚动恢复",
      profile: {
        provider: "codex",
        roots: [{ id: "root", path: scope }],
        primaryRootId: "root",
        permission: "ask",
        instructions: longInstructions,
        skills: [],
        delegations: [],
      },
    },
  });
  expect(agentResponse.ok()).toBe(true);
  const agent = (await agentResponse.json()) as Agent;

  const chatRes = await page.request.post("/api/chats", {
    data: { agentId: agent.id, title: "跨端同步主会话" },
  });
  expect(chatRes.ok()).toBe(true);
  const chat = (await chatRes.json()) as { id: string };

  const postAndWait = async (
    operation: "main" | "topic" | "reply",
    text: string,
    sessionId?: string,
  ): Promise<Run> => {
    const res = await page.request.post("/api/messages", {
      data: {
        chatId: chat.id,
        sessionId,
        commandId: randomUUID(),
        operation,
        text,
      },
    });
    expect(res.ok()).toBe(true);
    const run = (await res.json()) as Run;
    return waitRunCompleted(page, run.sessionId, run.id);
  };

  const topicRoot = await postAndWait("topic", "第一轮长回复任务");
  await page.reload();

  const sidebar = page.locator("#agent-sidebar");
  const agentGroup = sidebar.locator(`[data-agent-id="${agent.id}"]`);
  await expect(agentGroup).toBeVisible();
  if ((await agentGroup.getAttribute("aria-expanded")) === "false") {
    await agentGroup.getByRole("button").first().click();
  }

  // 1. Open unread Topic -> lands at start of topicRoot (non-bottom, saving a
  // reading position in messagePositions).
  const topicRow = sidebar.locator(`[data-session-id="${topicRoot.sessionId}"]`);
  await expect(topicRow.locator(".agent-unread")).toBeVisible();
  await topicRow.click();

  const topicPanel = page.locator(
    `[id="panel-${encodeURIComponent(`topic:${topicRoot.sessionId}`)}"]`,
  );
  await expect(topicRow.locator(".agent-unread")).toHaveCount(0);
  await expectAlignedAtStartOfRun(topicPanel, topicRoot.id);

  // 2. Switch away so the Topic becomes a retained hidden panel.
  const nav = page.getByRole("navigation", { name: "主导航" });
  await nav.getByRole("button", { name: "工作", exact: true }).click();
  await expect(topicPanel).toHaveAttribute("data-visible", "false");

  // 3. A new long task runs and completes while hidden, then another device
  // (e.g. mobile) marks the session read before the user returns on desktop.
  const turn2 = await postAndWait("reply", "第二轮已完成的长任务", topicRoot.sessionId);
  expect(turn2.unreadSequence ?? 0).toBeGreaterThan(0);
  const readRes = await page.request.post("/api/sessions/read", {
    data: {
      items: [
        { sessionId: topicRoot.sessionId, sequence: turn2.unreadSequence },
      ],
    },
  });
  expect(readRes.ok()).toBe(true);
  await expect(topicRow.locator(".agent-unread")).toHaveCount(0);

  // 4. Return to the retained Topic -> must NOT jump back to stale topicRoot;
  // it must land at the bottom showing the newly completed turn2.
  await nav.getByRole("button", { name: "智能体", exact: true }).click();
  await expect(topicPanel).toHaveAttribute("data-visible", "true");
  await expect(topicPanel.locator(`[data-run-id="${turn2.id}"]`)).toBeVisible();
  const topicScroll = topicPanel.locator(".chat-scroll");
  await expect
    .poll(() =>
      topicScroll.evaluate(
        (node) => node.scrollHeight - node.clientHeight - node.scrollTop,
      ),
    )
    .toBeLessThanOrEqual(4);
  await expect(
    topicPanel.getByRole("button", { name: "回到最新消息", exact: true }),
  ).toHaveCount(0);

  // 5. Scroll up again to save a non-bottom reading position, close the Topic
  // tab completely, complete turn3 + mark read remotely, then reopen fresh ->
  // must also discard the stale saved position and land at the bottom of turn3.
  await topicScroll.evaluate((node) => {
    node.dispatchEvent(new WheelEvent("wheel", { deltaY: -400, bubbles: true }));
    node.scrollTop = 0;
  });
  await expect(
    topicPanel.getByRole("button", { name: "回到最新消息", exact: true }),
  ).toBeVisible();
  const topicTab = page.locator(
    `[id="tab-${encodeURIComponent(`topic:${topicRoot.sessionId}`)}"]`,
  );
  await topicTab.hover();
  await page
    .getByRole("button", { name: "关闭 第一轮长回复任务", exact: true })
    .click();
  await expect(topicPanel).toHaveCount(0);

  const turn3 = await postAndWait("reply", "第三轮重新打开的长任务", topicRoot.sessionId);
  expect(turn3.unreadSequence ?? 0).toBeGreaterThan(turn2.unreadSequence ?? 0);
  const readRes3 = await page.request.post("/api/sessions/read", {
    data: {
      items: [
        { sessionId: topicRoot.sessionId, sequence: turn3.unreadSequence },
      ],
    },
  });
  expect(readRes3.ok()).toBe(true);
  await expect(topicRow.locator(".agent-unread")).toHaveCount(0);

  await topicRow.click();
  await expect(topicPanel).toHaveAttribute("data-visible", "true");
  await expect(topicPanel.locator(`[data-run-id="${turn3.id}"]`)).toBeVisible();
  await expect
    .poll(() =>
      topicPanel
        .locator(".chat-scroll")
        .evaluate(
          (node) => node.scrollHeight - node.clientHeight - node.scrollTop,
        ),
    )
    .toBeLessThanOrEqual(4);
});

test("switching back to an already-read Topic lands at the bottom after untouched unread-start, delayed header growth, and hidden viewport resize", async ({
  page,
}) => {
  test.setTimeout(90_000);
  const { url, scope } = fixtureContext();
  await page.setViewportSize({ width: 1360, height: 760 });
  await page.goto(url);
  await page.waitForURL((location) => !location.hash);

  const longInstructions = Array.from(
    { length: 34 },
    (_, i) =>
      `第 ${i + 1} 节长回复内容：用于验证切回已读话题时不会被旧的未读起点、延迟头部栏或隐藏期间的视口尺寸变化卡在上方位置。`,
  ).join("\n\n");

  const agentResponse = await page.request.post("/api/agents", {
    data: {
      name: "已读话题切回定位",
      profile: {
        provider: "codex",
        roots: [{ id: "root", path: scope }],
        primaryRootId: "root",
        permission: "ask",
        instructions: longInstructions,
        skills: [],
        delegations: [],
      },
    },
  });
  expect(agentResponse.ok()).toBe(true);
  const agent = (await agentResponse.json()) as Agent;

  const chatRes = await page.request.post("/api/chats", {
    data: { agentId: agent.id, title: "已读切换主会话 A" },
  });
  expect(chatRes.ok()).toBe(true);
  const chat = (await chatRes.json()) as { id: string };
  const chatBRes = await page.request.post("/api/chats", {
    data: { agentId: agent.id, title: "已读切换主会话 B" },
  });
  expect(chatBRes.ok()).toBe(true);
  const chatB = (await chatBRes.json()) as { id: string };

  const postAndWait = async (
    chatId: string,
    operation: "main" | "topic" | "reply",
    text: string,
    sessionId?: string,
  ): Promise<Run> => {
    const res = await page.request.post("/api/messages", {
      data: {
        chatId,
        sessionId,
        commandId: randomUUID(),
        operation,
        text,
      },
    });
    expect(res.ok()).toBe(true);
    const run = (await res.json()) as Run;
    return waitRunCompleted(page, run.sessionId, run.id);
  };

  // Seed Topic A (3 unread long turns) and Topic B (1 already-read turn in chatB).
  await postAndWait(chat.id, "main", "主会话初始化");
  const topicARoot = await postAndWait(chat.id, "topic", "话题A-第1轮");
  await postAndWait(chat.id, "reply", "话题A-第2轮", topicARoot.sessionId);
  const topicALast = await postAndWait(chat.id, "reply", "话题A-第3轮", topicARoot.sessionId);

  const topicBRoot = await postAndWait(chatB.id, "topic", "话题B-第1轮");
  const ov = (await (await page.request.get("/api/overview")).json()) as Overview;
  const convB = ov.conversations.find((c) => c.id === topicBRoot.sessionId)!;
  const readB = await page.request.post("/api/sessions/read", {
    data: { items: [{ sessionId: convB.id, sequence: convB.unreadSequence }] },
  });
  expect(readB.ok()).toBe(true);

  // Inject a delayed delegation banner on Topic B's chat so viewport
  // height shrinks after MessageTimeline mounts at the bottom.
  await page.route(`**/api/chats/${chatB.id}/delegations`, async (route) => {
    await new Promise((resolve) => setTimeout(resolve, 180));
    await route.fulfill({
      json: {
        outgoing: {},
        sources: {
          [convB.id]: {
            chatId: chat.id,
            sessionId: ov.conversations.find(
              (c) => c.chatId === chat.id && c.kind === "main",
            )!.id,
            runId: topicBRoot.id,
            agentId: agent.id,
            title: "延迟挂载头部栏",
          },
        },
      },
    });
  });

  await page.reload();
  const sidebar = page.locator("#agent-sidebar");
  const agentGroup = sidebar.locator(`[data-agent-id="${agent.id}"]`);
  await expect(agentGroup).toBeVisible();
  if ((await agentGroup.getAttribute("aria-expanded")) === "false") {
    await agentGroup.getByRole("button").first().click();
  }

  const rowA = sidebar.locator(`[data-session-id="${topicARoot.sessionId}"]`);
  const rowB = sidebar.locator(`[data-session-id="${topicBRoot.sessionId}"]`);
  const panelA = page.locator(
    `[id="panel-${encodeURIComponent(`topic:${topicARoot.sessionId}`)}"]`,
  );
  const panelB = page.locator(
    `[id="panel-${encodeURIComponent(`topic:${topicBRoot.sessionId}`)}"]`,
  );

  // 1. Open unread Topic A -> unread-start aligns to Topic A turn 1 and marks it read.
  await expect(rowA.locator(".agent-unread")).toBeVisible();
  await rowA.click();
  await expect(rowA.locator(".agent-unread")).toHaveCount(0);
  await expectAlignedAtStartOfRun(panelA, topicARoot.id);

  // 2. Without manually scrolling Topic A, switch to already-read Topic B
  //    (whose delayed delegation banner shrinks viewport height after mount).
  await rowB.click();
  await expect(panelB).toHaveAttribute("data-visible", "true");
  await expect(panelB.getByRole("button", { name: /委派/ })).toBeVisible();
  await expect
    .poll(() =>
      panelB
        .locator(".chat-scroll")
        .evaluate(
          (node) => node.scrollHeight - node.clientHeight - node.scrollTop,
        ),
    )
    .toBeLessThanOrEqual(4);
  await expect(
    panelB.getByRole("button", { name: "回到最新消息", exact: true }),
  ).toHaveCount(0);

  // 3. Switch back to Topic A (marked read on first click, left unfinished at turn 1)
  //    -> resumes where the user left off with a subtle jump-to-bottom pill;
  //    closing and reopening the tab also restores the saved position until
  //    the user clicks "跳到底部", which clears the saved position cleanly.
  await rowA.click();
  await expect(panelA).toHaveAttribute("data-visible", "true");
  await expectAlignedAtStartOfRun(panelA, topicARoot.id);
  await expect(panelA.getByText("已回到上次读到的位置")).toBeVisible();
  const tabA = page.locator(
    `[id="tab-${encodeURIComponent(`topic:${topicARoot.sessionId}`)}"]`,
  );
  await tabA.hover();
  await page.getByRole("button", { name: "关闭 话题A-第1轮", exact: true }).click();
  await expect(panelA).toHaveCount(0);
  await rowA.click();
  await expect(panelA).toHaveAttribute("data-visible", "true");
  await expectAlignedAtStartOfRun(panelA, topicARoot.id);
  await expect(panelA.getByText("已回到上次读到的位置")).toBeVisible();
  await panelA.getByRole("button", { name: "跳到底部", exact: true }).click();
  await expect(panelA.locator(`[data-run-id="${topicALast.id}"]`)).toBeVisible();
  await expect
    .poll(() =>
      panelA
        .locator(".chat-scroll")
        .evaluate(
          (node) => node.scrollHeight - node.clientHeight - node.scrollTop,
        ),
    )
    .toBeLessThanOrEqual(4);
  await expect(
    panelA.getByRole("button", { name: "回到最新消息", exact: true }),
  ).toHaveCount(0);

  // 4. Switch to Topic B, shrink viewport height while Topic A is hidden, then
  //    switch back to Topic A -> must re-anchor to the bottom.
  await rowB.click();
  await expect(panelA).toHaveAttribute("data-visible", "false");
  await page.setViewportSize({ width: 1200, height: 580 });
  await page.waitForTimeout(150);
  await rowA.click();
  await expect(panelA).toHaveAttribute("data-visible", "true");
  await expect
    .poll(() =>
      panelA
        .locator(".chat-scroll")
        .evaluate(
          (node) => node.scrollHeight - node.clientHeight - node.scrollTop,
        ),
    )
    .toBeLessThanOrEqual(4);
  await expect(
    panelA.getByRole("button", { name: "回到最新消息", exact: true }),
  ).toHaveCount(0);

  // 5. If container inline height ever falls behind the tail row (trapping the
  //    tail message behind the floating composer while scrollTop is stuck at
  //    the bottom), wheeling downward reconciles the height without a reload.
  const measureTail = () =>
    panelA.evaluate((root) => {
      const vp = root.querySelector<HTMLElement>(".chat-scroll")!;
      const conv = vp.querySelector<HTMLElement>(".conversation")!;
      const rows = Array.from(
        conv.querySelectorAll<HTMLElement>(":scope > [data-index]"),
      );
      const last = rows.at(-1);
      const dock = root.querySelector<HTMLElement>(
        ".topic-composer-wrap .composer",
      );
      if (!last || !dock) return null;
      return {
        convHeight: Number.parseFloat(conv.style.height) || 0,
        tailGapAboveComposer: Math.round(
          dock.getBoundingClientRect().top - last.getBoundingClientRect().bottom,
        ),
      };
    });

  await expect
    .poll(async () => (await measureTail())?.tailGapAboveComposer ?? -999)
    .toBeGreaterThanOrEqual(8);
  const healthyTail = (await measureTail())!;

  await panelA.evaluate((root) => {
    const vp = root.querySelector<HTMLElement>(".chat-scroll")!;
    const conv = vp.querySelector<HTMLElement>(".conversation")!;
    const current = Number.parseFloat(conv.style.height) || 0;
    conv.style.height = `${Math.max(0, current - 260)}px`;
    vp.scrollTop = vp.scrollHeight;
  });
  expect((await measureTail())!.tailGapAboveComposer).toBeLessThan(0);

  const vpBox = await panelA.locator(".chat-scroll").boundingBox();
  expect(vpBox).not.toBeNull();
  await page.mouse.move(vpBox!.x + vpBox!.width / 2, vpBox!.y + vpBox!.height / 2);
  await page.mouse.wheel(0, 240);

  await expect
    .poll(async () => (await measureTail())?.convHeight ?? 0)
    .toBeGreaterThanOrEqual(healthyTail.convHeight - 2);

  await panelA.locator(".chat-scroll").evaluate((el) => {
    el.scrollTop = el.scrollHeight;
  });
  await expect
    .poll(async () => (await measureTail())?.tailGapAboveComposer ?? -999)
    .toBeGreaterThanOrEqual(8);

  // 6. Switching away to another retained tab and back also reconciles any
  //    stale container height automatically on reactivation.
  await rowB.click();
  await expect(panelA).toHaveAttribute("data-visible", "false");
  await panelA.evaluate((root) => {
    const conv = root.querySelector<HTMLElement>(".chat-scroll .conversation")!;
    const current = Number.parseFloat(conv.style.height) || 0;
    conv.style.height = `${Math.max(0, current - 260)}px`;
  });
  await rowA.click();
  await expect(panelA).toHaveAttribute("data-visible", "true");
  await expect
    .poll(async () => (await measureTail())?.convHeight ?? 0)
    .toBeGreaterThanOrEqual(healthyTail.convHeight - 2);
  await expect
    .poll(async () => (await measureTail())?.tailGapAboveComposer ?? -999)
    .toBeGreaterThanOrEqual(8);
});
