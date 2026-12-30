import { readFileSync } from "node:fs";
import { expect, test, type APIRequestContext, type Page } from "@playwright/test";
import type { Agent, Run } from "../src/api/types.gen";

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

test("sending a multi-line topic appears immediately without downward bounce or estimate clipping", async ({
  page,
}) => {
  await checkTopicSend(page, false);
});

test("a topic arriving before send confirmation clears the editor without replaying its initial state", async ({
  page,
}) => {
  await checkTopicSend(page, true);
});

async function checkTopicSend(page: Page, delayConfirmation: boolean) {
  test.setTimeout(60_000);
  const { url, scope } = testFixture();
  await page.goto(url);
  await page.waitForURL((address) => !address.hash);

  const agentRes = await page.request.post("/api/agents", {
    data: {
      name: delayConfirmation ? "Delayed Topic Agent" : "Smooth Topic Agent",
      profile: {
        provider: "codex",
        roots: [{ id: "root", path: scope }],
        primaryRootId: "root",
      },
    },
  });
  expect(agentRes.ok()).toBeTruthy();
  const agent: Agent = await agentRes.json();

  let chatId = "";
  for (let i = 1; i <= 5; i++) {
    const res = await page.request.post("/api/messages", {
      data: {
        commandId: crypto.randomUUID(),
        ...(chatId ? { chatId } : { agentId: agent.id }),
        operation: "main",
        text: `Main history #${i}\nLine 2\nLine 3`,
      },
    });
    expect(res.ok()).toBeTruthy();
    const run: Run = await res.json();
    chatId = run.chatId;
    await waitRunStatus(page.request, run.id, "completed");
  }

  await page.reload();
  await page
    .getByRole("button", { name: agent.name, exact: true })
    .first()
    .hover();
  await page
    .getByRole("button", { name: `打开 ${agent.name} 的对话`, exact: true })
    .first()
    .click();

  const panel = page.locator('.tab-panel[data-visible="true"]').first();
  await expect(panel.locator(".chat-scroll .conversation")).toBeVisible();
  // The five new replies open at the first unread turn. Use the real control
  // so the unread anchor cannot move the viewport back while the dock grows.
  await panel.getByRole("button", { name: "回到最新消息", exact: true }).click();
  await expect
    .poll(() =>
      panel.locator(".chat-scroll").evaluate(
        (node) => node.scrollHeight - node.clientHeight - node.scrollTop,
      ),
    )
    .toBeLessThanOrEqual(2);

  // Switch Composer to Topic mode and type a 3-line draft so clearing shrinks the dock.
  const modeButton = panel.locator(".composer-mode-button").first();
  await modeButton.click();
  await expect(modeButton).toHaveAttribute("aria-pressed", "true");

  const editor = panel.locator(".prompt-editor").first();
  await editor.click();
  await page.keyboard.type("Smooth topic line 1");
  await page.keyboard.press("Shift+Enter");
  await page.keyboard.type("Smooth topic line 2");
  await page.keyboard.press("Shift+Enter");
  await page.keyboard.type("Smooth topic line 3");

  // Delay GET /api/chats refetches by 200ms to prove the created topic appears
  // from the send response/SSE in the same commit as composer clearing rather
  // than waiting for a second GET /chats round-trip.
  await page.route(`**/api/chats/${chatId}**`, async (route) => {
    if (route.request().method() === "GET") {
      await new Promise((r) => setTimeout(r, 200));
    }
    await route.continue();
  });

  // Let the server run normally, holding just the HTTP acknowledgement so
  // the stream delivers a complete reply first.
  const createdTopic = panel.locator(".topic-thread").last();
  if (delayConfirmation) {
    await page.route("**/api/messages", async (route) => {
      const response = await route.fetch();
      await expect(createdTopic).toHaveAttribute("data-status", "completed");
      await route.fulfill({ response });
    });
  }

  // Record every animation frame before and during the topic send.
  const baseline = await page.evaluate(() => {
    const root = document.querySelector('.tab-panel[data-visible="true"]');
    const scroll = root?.querySelector(".chat-scroll");
    const conv = scroll?.querySelector(".conversation");
    const dock = root?.querySelector(".chat-composer-wrap");
    const rows = Array.from(conv?.querySelectorAll(":scope > [data-index]") ?? []);
    const last = rows.at(-1);
    const prevId = last?.getAttribute("data-message-id") ?? "";
    const prevTop = last ? Math.round(last.getBoundingClientRect().top) : 0;
    const initialDockH = dock ? Math.round(dock.getBoundingClientRect().height) : 0;

    type Frame = {
      t: number;
      dockH: number;
      dockTop: number;
      prevTop: number | null;
      topicFound: boolean;
      topicStatus: string | null;
      topicTop: number | null;
      topicBottom: number | null;
    };
    const frames: Frame[] = [];
    const start = performance.now();
    (window as unknown as Record<string, unknown>).__smoothFrames = frames;
    (window as unknown as Record<string, unknown>).__smoothActive = true;

    const record = () => {
      const r = document.querySelector('.tab-panel[data-visible="true"]');
      const c = r?.querySelector(".chat-scroll .conversation");
      const d = r?.querySelector(".chat-composer-wrap");
      const dockRect = d?.getBoundingClientRect();
      const prevEl = prevId
        ? c?.querySelector(`[data-message-id="${CSS.escape(prevId)}"]`)
        : null;
      const topicEl = c?.querySelector(".topic-thread:last-of-type");
      const topicRect = topicEl?.getBoundingClientRect();
      frames.push({
        t: performance.now() - start,
        dockH: dockRect ? Math.round(dockRect.height) : 0,
        dockTop: dockRect ? Math.round(dockRect.top) : 0,
        prevTop: prevEl ? Math.round(prevEl.getBoundingClientRect().top) : null,
        topicFound: Boolean(topicEl),
        topicStatus: topicEl?.getAttribute("data-status") ?? null,
        topicTop: topicRect ? Math.round(topicRect.top) : null,
        topicBottom: topicRect ? Math.round(topicRect.bottom) : null,
      });
      if ((window as unknown as Record<string, unknown>).__smoothActive) {
        requestAnimationFrame(record);
      }
    };
    requestAnimationFrame(record);
    return { prevId, prevTop, initialDockH };
  });

  expect(baseline.initialDockH).toBeGreaterThan(140);
  const confirmation = page.waitForResponse("**/api/messages");
  await page.keyboard.press("Enter");

  // Topic card appears immediately (well before the 200ms delayed GET /chats).
  await expect(createdTopic).toBeVisible({ timeout: 5_000 });
  await expect(createdTopic).toContainText("Smooth topic line 1");
  expect((await confirmation).ok()).toBe(true);
  await page.waitForTimeout(300);

  const frames = await page.evaluate(() => {
    (window as unknown as Record<string, unknown>).__smoothActive = false;
    return (
      window as unknown as {
        __smoothFrames: Array<{
          t: number;
          dockH: number;
          dockTop: number;
          prevTop: number | null;
          topicFound: boolean;
          topicStatus: string | null;
          topicTop: number | null;
          topicBottom: number | null;
        }>;
      }
    ).__smoothFrames;
  });

  await page.unrouteAll({ behavior: "wait" });

  const firstTopicFrame = frames.find((f) => f.topicFound);
  expect(firstTopicFrame).toBeDefined();
  // Appeared before the 200ms delayed GET /chats refetch could finish.
  expect(firstTopicFrame!.t).toBeLessThan(180);
  // Never flashed a transient "queued" status.
  expect(firstTopicFrame!.topicStatus).not.toBe("queued");
  // Composer cleared & shrunk in the same frame the topic appeared, and the
  // topic was never clipped behind the floating composer dock.
  expect(firstTopicFrame!.dockH).toBeLessThan(baseline.initialDockH);
  expect(firstTopicFrame!.topicBottom!).toBeLessThanOrEqual(
    firstTopicFrame!.dockTop,
  );
  if (delayConfirmation) {
    let running = false;
    let completed = false;
    for (const { topicStatus } of frames) {
      if (running) expect(topicStatus).not.toBe("starting");
      if (completed) expect(topicStatus).toBe("completed");
      if (topicStatus === "running") running = true;
      if (topicStatus === "completed") completed = true;
    }
    expect(completed).toBe(true);
  }

  // Previous tail message must never bounce downward before the topic appears.
  for (const frame of frames) {
    if (frame.prevTop !== null) {
      expect(frame.prevTop).toBeLessThanOrEqual(baseline.prevTop + 2);
    }
  }
}
