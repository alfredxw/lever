import { readFileSync } from "node:fs";
import { expect, test, type APIRequestContext, type Page } from "@playwright/test";
import type { Agent, Overview, Run, SessionView } from "../src/api/types.gen";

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

async function fetchOverview(page: Page) {
  const res = await page.request.get("/api/overview");
  expect(res.ok()).toBeTruthy();
  return (await res.json()) as Overview;
}

test("/side hides without history, branches in parallel from active Chat, and chains from a Topic", async ({
  page,
}) => {
  test.setTimeout(90_000);
  const { url, scope } = testFixture();
  await page.goto(url);
  await page.waitForURL((address) => !address.hash);

  // Create a dedicated Agent with no history yet.
  const agentRes = await page.request.post("/api/agents", {
    data: {
      name: "Side Branch Agent",
      profile: {
        provider: "codex",
        roots: [{ id: "root", path: scope }],
        primaryRootId: "root",
      },
    },
  });
  expect(agentRes.ok()).toBeTruthy();
  const agent: Agent = await agentRes.json();

  await page.reload();
  await page
    .getByRole("button", { name: agent.name, exact: true })
    .first()
    .click();

  // 1. Empty draft chat must not advertise /side.
  const chatComposer = page.locator(".chat-composer-wrap:visible");
  const draftInput = chatComposer.getByRole("textbox");
  await expect(draftInput).toBeVisible();
  await draftInput.click();
  await page.keyboard.type("/si");
  await expect(page.getByRole("option", { name: /\/side/ })).toHaveCount(0);
  await page.keyboard.press("Escape");

  // 2. Seed one completed main turn and one currently running main turn.
  const firstRes = await page.request.post("/api/messages", {
    data: {
      commandId: crypto.randomUUID(),
      agentId: agent.id,
      operation: "main",
      text: "primary design: keep SQLite WAL enabled",
    },
  });
  expect(firstRes.ok()).toBeTruthy();
  const firstRun: Run = await firstRes.json();
  await waitRunStatus(page.request, firstRun.id, "completed");

  const activeRes = await page.request.post("/api/messages", {
    data: {
      commandId: crypto.randomUUID(),
      chatId: firstRun.chatId,
      operation: "main",
      text: "[hang] long running main work",
    },
  });
  expect(activeRes.ok()).toBeTruthy();
  const activeRun: Run = await activeRes.json();
  await waitRunStatus(page.request, activeRun.id, "running");

  await page.reload();
  await page
    .getByRole("button", { name: `打开 ${agent.name} 的对话`, exact: true })
    .first()
    .click();

  // 3. In Chat with settled history, /side appears in slash menu, toggles banner, and Escape cancels.
  const mainComposer = page.locator(".chat-composer-wrap:visible");
  const mainInput = mainComposer.getByRole("textbox");
  await expect(mainInput).toBeVisible();
  await mainInput.click();
  await page.keyboard.type("/side");
  const sideOption = page.getByRole("option", { name: /\/side/ });
  await expect(sideOption).toBeVisible();
  await sideOption.click();
  await expect(mainComposer).toContainText("基于当前对话分支新话题");
  await page.keyboard.press("Escape");
  await expect(mainComposer).not.toContainText("基于当前对话分支新话题");

  // 4. Direct `/side <question>` works even while main is running, strips `/side`, and opens the new side Topic.
  await mainInput.click();
  await page.keyboard.type("/side what about checkpoint tuning?");
  await expect(mainComposer).toContainText("基于当前对话分支新话题");
  await page.keyboard.press("Enter");

  const topicComposer = page.locator(".topic-composer-wrap:visible");
  await expect(topicComposer).toBeVisible({ timeout: 15_000 });
  const topicPanel = page.locator(".topic-conversation:visible");
  await expect(topicPanel).toContainText("what about checkpoint tuning?");
  await expect(topicPanel).not.toContainText("/side what about checkpoint tuning?");
  await expect(
    topicPanel.getByRole("button", { name: /承接自 / }),
  ).toBeVisible();

  // Confirm backend recorded handoffFrom pointing to the settled main turn (not the active turn).
  let sideSessionId = "";
  await expect
    .poll(async () => {
      const overview = await fetchOverview(page);
      const created = overview.conversations.find(
        (item) =>
          item.chatId === firstRun.chatId &&
          item.kind === "topic" &&
          item.id !== firstRun.sessionId,
      );
      if (!created) return "";
      sideSessionId = created.id;
      const viewRes = await page.request.get(`/api/sessions/${created.id}`);
      if (!viewRes.ok()) return "";
      const view: SessionView = await viewRes.json();
      const runsRes = await page.request.get(
        `/api/sessions/${created.id}/runs?limit=5`,
      );
      if (!runsRes.ok()) return "";
      const runsPayload = (await runsRes.json()) as { runs: Run[] };
      const done = runsPayload.runs.some((r) => r.status === "completed");
      return done && view.session.handoffFrom?.upToRunId === firstRun.id
        ? created.id
        : "";
    })
    .toBeTruthy();

  // 5. Inside the side Topic, use /side from slash menu to chain a second side Topic.
  const topicInput = topicComposer.getByRole("textbox");
  await topicInput.click();
  await page.keyboard.type("/side");
  const topicSideOption = page.getByRole("option", { name: /\/side/ });
  await expect(topicSideOption).toBeVisible();
  await topicSideOption.click();
  await expect(topicComposer).toContainText("基于当前话题分支新话题");
  await page.keyboard.type("follow up on WAL size limits");
  await page.keyboard.press("Enter");

  await expect(topicPanel).toContainText("follow up on WAL size limits", {
    timeout: 15_000,
  });

  await expect
    .poll(async () => {
      const overview = await fetchOverview(page);
      const chained = overview.conversations.find(
        (item) =>
          item.chatId === firstRun.chatId &&
          item.kind === "topic" &&
          item.id !== sideSessionId,
      );
      if (!chained) return false;
      const viewRes = await page.request.get(`/api/sessions/${chained.id}`);
      if (!viewRes.ok()) return false;
      const view: SessionView = await viewRes.json();
      return (
        view.session.handoffFrom?.sessionId === sideSessionId &&
        view.session.handoffFrom?.kind === "topic"
      );
    })
    .toBe(true);

  // Clean up the hanging main run.
  await page.request.post(`/api/runs/${activeRun.id}/stop`, { data: {} });
  await waitRunStatus(page.request, activeRun.id, "interrupted");
});
