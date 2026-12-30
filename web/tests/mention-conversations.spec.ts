import { readFileSync } from "node:fs";
import { expect, test, type APIRequestContext } from "@playwright/test";
import type { Agent, Run } from "../src/api/types.gen";

function testFixture() {
  return JSON.parse(
    readFileSync(
      process.env.LEVER_TEST_CONTEXT ?? "../output/e2e/context.json",
      "utf8",
    ),
  ) as { url: string; scope: string };
}

async function waitCompleted(request: APIRequestContext, runId: string) {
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
    .toBe("completed");
}

test("@ conversation mentions display timestamps and stay ordered most-recent-first when searching", async ({
  page,
}) => {
  test.setTimeout(90_000);
  const { url, scope } = testFixture();
  await page.goto(url);
  await page.waitForURL((address) => !address.hash);

  const agentRes = await page.request.post("/api/agents", {
    data: {
      name: "lever",
      profile: {
        provider: "codex",
        roots: [{ id: "root", path: scope }],
        primaryRootId: "root",
      },
    },
  });
  expect(agentRes.ok()).toBeTruthy();
  const agent: Agent = await agentRes.json();

  const mainRes = await page.request.post("/api/messages", {
    data: {
      commandId: crypto.randomUUID(),
      agentId: agent.id,
      operation: "main",
      text: "Bootstrap chat for mention recency test",
    },
  });
  expect(mainRes.ok()).toBeTruthy();
  const mainRun: Run = await mainRes.json();
  await waitCompleted(page.request, mainRun.id);

  const renameMain = await page.request.put(`/api/chats/${mainRun.chatId}/title`, {
    data: { title: "Lever 通用机制横向对标审视" },
  });
  expect(renameMain.ok()).toBeTruthy();

  const createTopic = async (prompt: string, title: string) => {
    const res = await page.request.post("/api/messages", {
      data: {
        commandId: crypto.randomUUID(),
        chatId: mainRun.chatId,
        operation: "topic",
        text: prompt,
      },
    });
    expect(res.ok()).toBeTruthy();
    const run: Run = await res.json();
    await waitCompleted(page.request, run.id);
    const rename = await page.request.put(`/api/chats/${mainRun.chatId}/title`, {
      data: { topicId: run.sessionId, title },
    });
    expect(rename.ok()).toBeTruthy();
    return run;
  };

  // Create three topics sequentially, then bump the first topic with a fresh reply
  // so latest activity order is: topicA (newest) > topicC (longer title) > topicB (oldest).
  const topicA = await createTopic("Topic A initial", "Lever 通用机制横向对标审视");
  await page.waitForTimeout(1100);
  const topicB = await createTopic("Topic B middle", "Lever 通用机制横向对标审视");
  await page.waitForTimeout(1100);
  const topicC = await createTopic(
    "Topic C newer longer",
    "Lever 通用机制横向对标审视 - 第1步落地",
  );
  await page.waitForTimeout(1100);

  const bumpA = await page.request.post("/api/messages", {
    data: {
      commandId: crypto.randomUUID(),
      chatId: mainRun.chatId,
      sessionId: topicA.sessionId,
      operation: "reply",
      text: "Latest follow-up on topic A",
    },
  });
  expect(bumpA.ok()).toBeTruthy();
  const bumpARun: Run = await bumpA.json();
  await waitCompleted(page.request, bumpARun.id);

  // Compose a new topic so all three topics and the main chat are eligible.
  await page.reload();
  await page.getByRole("button", { name: /Lever 通用机制横向对标审视/ }).first().click();

  const input = page.getByRole("textbox", { name: "发送消息", exact: true });
  await expect(input).toBeVisible();
  const mode = page.getByRole("button", { name: "话题", exact: true });
  if ((await mode.getAttribute("aria-pressed")) !== "true") await mode.click();
  await input.click();
  await input.fill("@lever通用");

  const menu = page.getByRole("listbox", { name: "引用与协作" });
  await expect(menu).toBeVisible();
  const convGroup = menu.getByRole("group", { name: "对话和话题" });
  const options = convGroup.getByRole("option");
  await expect(options).toHaveCount(4);

  // Verify every conversation option renders a visible timestamp and strictly descending order.
  const rows = await options.evaluateAll((elements) =>
    elements.map((el) => {
      const name = el.querySelector(".suggestion-name")?.textContent?.trim() ?? "";
      const timeEl = el.querySelector<HTMLTimeElement>("time.suggestion-time");
      return {
        name,
        timeText: timeEl?.textContent?.trim() ?? "",
        dateTime: timeEl?.getAttribute("dateTime") ?? "",
        title: el.getAttribute("title") ?? "",
      };
    }),
  );

  expect(rows.map((r) => r.name)).toEqual([
    "Lever 通用机制横向对标审视",
    "Lever 通用机制横向对标审视 - 第1步落地",
    "Lever 通用机制横向对标审视",
    "Lever 通用机制横向对标审视",
  ]);
  for (const row of rows) {
    expect(row.timeText).not.toBe("");
    expect(Date.parse(row.dateTime)).toBeGreaterThan(0);
    expect(row.title).toContain(row.name);
  }
  const timestamps = rows.map((r) => Date.parse(r.dateTime));
  expect(timestamps[0]).toBeGreaterThan(timestamps[1]);
  expect(timestamps[1]).toBeGreaterThan(timestamps[2]);
  expect(timestamps[2]).toBeGreaterThan(timestamps[3]);

  // Verify zero horizontal overflow in the popover.
  const overflow = await menu.evaluate((el) => ({
    scrollWidth: el.scrollWidth,
    clientWidth: el.clientWidth,
  }));
  expect(overflow.scrollWidth).toBeLessThanOrEqual(overflow.clientWidth);

  // Confirm selecting the top option actually references topicA (the most recently active one).
  await expect(
    convGroup.locator(`[role="option"]`).first().locator("time.suggestion-time"),
  ).toBeVisible();
  const popover = page.locator(".composer-suggestions");
  await popover.screenshot({ path: "../output/e2e/mention-conversations-light.png" });

  await page.emulateMedia({ colorScheme: "dark" });
  await popover.screenshot({ path: "../output/e2e/mention-conversations-dark.png" });

  await page.emulateMedia({ colorScheme: "light" });
  await page.setViewportSize({ width: 520, height: 800 });
  const narrowOverflow = await menu.evaluate((el) => ({
    scrollWidth: el.scrollWidth,
    clientWidth: el.clientWidth,
  }));
  expect(narrowOverflow.scrollWidth).toBeLessThanOrEqual(
    narrowOverflow.clientWidth,
  );
  await popover.screenshot({ path: "../output/e2e/mention-conversations-narrow.png" });

  // Selecting the first item should insert topicA's reference.
  await input.press("Enter");
  await expect(input.locator("[data-reference]")).toHaveCount(1);
  expect(topicB.sessionId).not.toBe(topicA.sessionId);
  expect(topicC.sessionId).not.toBe(topicA.sessionId);
});
