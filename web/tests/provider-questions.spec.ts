import { readFileSync } from "node:fs";
import { expect, test, type APIRequestContext } from "@playwright/test";
import type { Agent, Run } from "../src/api/types.gen";
import { openSettings } from "./openSettings";

function testFixture() {
  return JSON.parse(
    readFileSync(
      process.env.LEVER_TEST_CONTEXT ?? "../output/e2e/context.json",
      "utf8",
    ),
  ) as { url: string; scope: string };
}

async function createAgent(
  request: APIRequestContext,
  name: string,
  provider: string,
  scope: string,
): Promise<Agent> {
  const res = await request.post("/api/agents", {
    data: {
      name,
      profile: {
        provider,
        roots: [{ id: "root", path: scope }],
        primaryRootId: "root",
      },
    },
  });
  expect(res.ok()).toBeTruthy();
  return res.json();
}

async function sendMain(
  request: APIRequestContext,
  agentId: string,
  text: string,
  chatId?: string,
): Promise<Run> {
  const res = await request.post("/api/messages", {
    data: {
      commandId: crypto.randomUUID(),
      ...(chatId ? { chatId } : { agentId }),
      operation: "main",
      text,
    },
  });
  expect(res.ok()).toBeTruthy();
  return res.json();
}

async function waitRunStatus(
  request: APIRequestContext,
  runId: string,
  status: string,
): Promise<Run> {
  let latest: Run | undefined;
  await expect
    .poll(
      async () => {
        const res = await request.get(`/api/runs/${runId}`);
        expect(res.ok()).toBeTruthy();
        latest = (await res.json()) as Run;
        return latest.status;
      },
      { timeout: 15_000 },
    )
    .toBe(status);
  return latest!;
}

function runText(run: Run) {
  return run.items
    .filter((item) => item.kind === "text")
    .map((item) => item.text)
    .join("\n");
}

test("docked provider question component works across Antigravity/ACP, Claude, Codex, and Pi", async ({
  page,
}) => {
  test.setTimeout(120_000);
  const { url, scope } = testFixture();
  await page.goto(url);
  await page.waitForURL((address) => !address.hash);

  // 1. Antigravity ask_question (ACP elicitation/create) + interaction_*
  const agAgent = await createAgent(
    page.request,
    "Question Antigravity",
    "antigravity",
    scope,
  );
  const agRun = await sendMain(
    page.request,
    agAgent.id,
    "[agy-ask-question]",
  );
  await waitRunStatus(page.request, agRun.id, "waiting_user");

  await page.reload();
  await page
    .getByRole("button", { name: agAgent.name, exact: true })
    .first()
    .click();

  const panel = page.locator('[data-question-panel="docked"]:visible');
  await expect(panel).toBeVisible();
  // Question is docked above composer and not duplicated inline inside the timeline.
  await expect(
    page.locator('.run-content [data-kind="question"]:visible'),
  ).toHaveCount(0);

  await expect(panel).toContainText("Which database should we use?");
  await expect(panel.locator("[data-question-step]")).toHaveText("1/2");
  // Choice-only question omits custom text input.
  await expect(panel.locator("textarea, input")).toHaveCount(0);

  // Selecting single-select option on Q1 auto-advances to Q2.
  await panel.getByRole("radio", { name: /Postgres/ }).click();
  await expect(panel.locator("[data-question-step]")).toHaveText("2/2");
  await expect(panel).toContainText("Deploy to staging first?");
  await expect(panel).toContainText("可选");

  // Companion _other field allows typing custom text and submitting with Enter.
  const agInput = panel.locator("textarea");
  await expect(agInput).toBeVisible();
  await agInput.fill("Only on Fridays");
  await agInput.press("Enter");
  await expect(panel).toHaveCount(0);

  const agDone = await waitRunStatus(page.request, agRun.id, "completed");
  expect(runText(agDone)).toContain('"q1":"Postgres"');
  expect(runText(agDone)).toContain('"q2_other":"Only on Fridays"');

  // Legacy interaction_* renders as a choice-only docked question.
  const interRun = await sendMain(
    page.request,
    agAgent.id,
    "[agy-interaction]",
    agRun.chatId,
  );
  await waitRunStatus(page.request, interRun.id, "waiting_user");
  await expect(panel).toBeVisible();
  await expect(panel).toContainText("Pick a deployment target");
  await expect(panel.locator("textarea, input")).toHaveCount(0);
  await panel.getByRole("radio", { name: /Staging/ }).click();
  await panel.getByRole("button", { name: "提交回答", exact: true }).click();
  await expect(panel).toHaveCount(0);
  const interDone = await waitRunStatus(page.request, interRun.id, "completed");
  expect(runText(interDone)).toContain('"optionId":"target:staging"');

  // 2. Claude AskUserQuestion (header, markdown preview, digit shortcut, multi-select, Previous/Next)
  const claudeAgent = await createAgent(
    page.request,
    "Question Claude",
    "claude",
    scope,
  );
  const claudeRun = await sendMain(
    page.request,
    claudeAgent.id,
    "[claude-question]",
  );
  await waitRunStatus(page.request, claudeRun.id, "waiting_user");

  await page
    .getByRole("button", { name: claudeAgent.name, exact: true })
    .first()
    .click();
  await expect(panel).toBeVisible();
  await expect(panel).toContainText("Auth");
  await expect(panel).toContainText("useOAuth()");
  await expect(panel.locator("[data-question-step]")).toHaveText("1/2");

  // Digit key shortcut selects option 1 and auto-advances to Q2.
  await page.locator("body").click({ position: { x: 2, y: 2 } });
  await page.keyboard.press("1");
  await expect(panel.locator("[data-question-step]")).toHaveText("2/2");
  await expect(panel).toContainText("Scopes");

  await panel.getByRole("checkbox", { name: /read/ }).click();
  await panel.getByRole("checkbox", { name: /write/ }).click();

  // Navigate back to verify Q1 selection persisted, then return and submit.
  await panel.getByRole("button", { name: "上一题", exact: true }).click();
  await expect(panel.getByRole("radio", { name: /OAuth/ })).toBeChecked();
  await panel.getByRole("button", { name: "下一题", exact: true }).click();
  await expect(panel.getByRole("checkbox", { name: /read/ })).toBeChecked();
  await expect(panel.getByRole("checkbox", { name: /write/ })).toBeChecked();
  await panel.getByRole("button", { name: "提交回答", exact: true }).click();
  await expect(panel).toHaveCount(0);

  const claudeDone = await waitRunStatus(
    page.request,
    claudeRun.id,
    "completed",
  );
  expect(runText(claudeDone)).toContain('"Which auth method?":"OAuth"');
  expect(runText(claudeDone)).toContain('"Select scopes":"read, write"');

  // 3. Codex multi-question with collapse/expand and isSecret password input
  const codexAgent = await createAgent(
    page.request,
    "Question Codex",
    "codex",
    scope,
  );
  const codexRun = await sendMain(
    page.request,
    codexAgent.id,
    "[question-multi]",
  );
  await waitRunStatus(page.request, codexRun.id, "waiting_user");

  await page
    .getByRole("button", { name: codexAgent.name, exact: true })
    .first()
    .click();
  await expect(panel).toBeVisible();
  await expect(panel).toContainText("Rollout");

  // Collapse and expand header cleanly.
  await panel.getByRole("button", { name: "收起提问" }).first().click();
  await expect(panel.getByRole("radio", { name: /Canary/ })).toHaveCount(0);
  await panel.getByRole("button", { name: "展开提问" }).first().click();
  await expect(panel.getByRole("radio", { name: /Canary/ })).toBeVisible();

  await panel.getByRole("radio", { name: /Canary/ }).click();
  await expect(panel.locator("[data-question-step]")).toHaveText("2/2");
  const secretInput = panel.locator('input[type="password"]');
  await expect(secretInput).toBeVisible();
  await secretInput.fill("s3cr3t");
  await secretInput.press("Enter");
  await expect(panel).toHaveCount(0);

  const codexDone = await waitRunStatus(page.request, codexRun.id, "completed");
  expect(runText(codexDone)).toContain("Canary");
  expect(runText(codexDone)).toContain("[REDACTED]");
  expect(runText(codexDone)).not.toContain("s3cr3t");

  const codexAnsweredCard = page.locator(
    `[data-run-id="${codexRun.id}"] [data-answered-question][data-outcome="answered"]`,
  );
  await expect(codexAnsweredCard).toBeVisible();
  await expect(codexAnsweredCard).toContainText("Canary");
  await expect(codexAnsweredCard).toContainText("••••••");
  await expect(codexAnsweredCard).not.toContainText("s3cr3t");

  // 4. Pi select (choice-only) and editor (initialAnswer prefill + dismiss)
  const piAgent = await createAgent(page.request, "Question Pi", "pi", scope);
  const piSelectRun = await sendMain(page.request, piAgent.id, "[pi-select]");
  await waitRunStatus(page.request, piSelectRun.id, "waiting_user");

  await page
    .getByRole("button", { name: piAgent.name, exact: true })
    .first()
    .click();
  await expect(panel).toBeVisible();
  await expect(panel).toContainText("Choose a release channel");
  await expect(panel.locator("textarea, input")).toHaveCount(0);
  await panel.getByRole("radio", { name: /Beta/ }).click();
  await panel.getByRole("button", { name: "提交回答", exact: true }).click();
  await expect(panel).toHaveCount(0);

  const piSelectDone = await waitRunStatus(
    page.request,
    piSelectRun.id,
    "completed",
  );
  expect(runText(piSelectDone)).toContain('"value":"Beta"');

  const piEditorRun = await sendMain(
    page.request,
    piAgent.id,
    "[pi-editor]",
    piSelectRun.chatId,
  );
  await waitRunStatus(page.request, piEditorRun.id, "waiting_user");
  await expect(panel).toBeVisible();
  await expect(panel.locator("textarea")).toHaveValue("Initial notes");
  await panel.getByRole("button", { name: "忽略此提问", exact: true }).click();
  await expect(panel).toHaveCount(0);

  const piEditorDone = await waitRunStatus(
    page.request,
    piEditorRun.id,
    "completed",
  );
  expect(runText(piEditorDone)).toContain('"cancelled":true');
  await expect(
    page.locator(
      `[data-run-id="${piEditorRun.id}"] [data-answered-question][data-outcome="dismissed"]`,
    ),
  ).toBeVisible();
});

test("question timeout setting persists and auto-proceeds with recommendation on expiry", async ({
  page,
}) => {
  test.setTimeout(90_000);
  const { url, scope } = testFixture();
  await page.goto(url);
  await page.waitForURL((address) => !address.hash);

  // 1. Open Settings -> verify default 3m timeout and adjust in UI.
  await openSettings(page);
  const timeoutGroup = page.getByRole("radiogroup", { name: "提问超时自动继续" });
  await expect(timeoutGroup).toBeVisible();
  await expect(
    timeoutGroup.getByRole("radio", { name: "3 分钟", exact: true }),
  ).toHaveAttribute("aria-checked", "true");

  await timeoutGroup.getByRole("radio", { name: "5 分钟", exact: true }).click();
  await expect(
    timeoutGroup.getByRole("radio", { name: "5 分钟", exact: true }),
  ).toHaveAttribute("aria-checked", "true");

  // Reload and verify persisted setting.
  await page.reload();
  await openSettings(page);
  await expect(
    page
      .getByRole("radiogroup", { name: "提问超时自动继续" })
      .getByRole("radio", { name: "5 分钟", exact: true }),
  ).toHaveAttribute("aria-checked", "true");

  // 2. Verify clicking countdown pauses timeout on a pending question.
  const agAgent = await createAgent(
    page.request,
    "Timeout Pause Agent",
    "antigravity",
    scope,
  );
  const pauseRun = await sendMain(
    page.request,
    agAgent.id,
    "[agy-interaction]",
  );
  await waitRunStatus(page.request, pauseRun.id, "waiting_user");

  await page.getByRole("button", { name: "智能体" }).click();
  await page
    .getByRole("button", { name: agAgent.name, exact: true })
    .first()
    .click();

  const panel = page.locator('[data-question-panel="docked"]:visible');
  await expect(panel).toBeVisible();
  const countdown = panel.locator("[data-question-countdown]");
  await expect(countdown).toBeVisible();
  await countdown.click();
  await expect(countdown).toHaveCount(0);

  // Answer manually after pausing.
  await panel.getByRole("radio", { name: /Staging/ }).click();
  await panel.getByRole("button", { name: "提交回答", exact: true }).click();
  await expect(panel).toHaveCount(0);
  await waitRunStatus(page.request, pauseRun.id, "completed");

  // 3. Configure a short 2s timeout via API and verify auto-proceed resolves the question and completes the run.
  const putShort = await page.request.put("/api/settings/questions", {
    data: { timeoutSeconds: 2 },
  });
  expect(putShort.ok()).toBeTruthy();

  try {
    const autoRun = await sendMain(
      page.request,
      agAgent.id,
      "[agy-interaction]",
      pauseRun.chatId,
    );
    await waitRunStatus(page.request, autoRun.id, "waiting_user");
    await expect(panel).toBeVisible();
    await expect(panel.locator("[data-question-countdown]")).toBeVisible();

    // Do not interact; wait for auto-proceed to resolve and complete the run.
    await expect(panel).toHaveCount(0, { timeout: 10_000 });
    const autoDone = await waitRunStatus(page.request, autoRun.id, "completed");
    expect(runText(autoDone)).toContain('"optionId":"target:staging"');

    // Compact auto-answered card appears inline showing the selected option label (not raw option ID).
    const autoCard = page.locator(
      `[data-run-id="${autoRun.id}"] [data-answered-question][data-outcome="auto_answered"]`,
    );
    await expect(autoCard).toBeVisible();
    await expect(autoCard).toContainText("已超时按推荐继续");
    await expect(autoCard).toContainText("Staging");
    await expect(autoCard).not.toContainText("target:staging");
    const autoToggle = autoCard.locator("button").first();
    await expect(autoToggle).toHaveAttribute("aria-expanded", "false");

    // Expanding reveals the original question and full options list.
    await autoToggle.click();
    await expect(autoToggle).toHaveAttribute("aria-expanded", "true");
    await expect(autoCard).toContainText("Pick a deployment target");

    // Persists after page reload.
    await page.reload();
    await page
      .getByRole("button", { name: agAgent.name, exact: true })
      .first()
      .click();
    const reloadedCard = page.locator(
      `[data-run-id="${autoRun.id}"] [data-answered-question][data-outcome="auto_answered"]`,
    );
    await expect(reloadedCard).toBeVisible();
    await expect(reloadedCard).toContainText("已超时按推荐继续");
    await expect(reloadedCard).toContainText("Staging");
  } finally {
    await page.request.put("/api/settings/questions", {
      data: { timeoutSeconds: 180 },
    });
  }
});

test("resolved question card stays anchored at question time rather than pinned below later replies and steered messages", async ({
  page,
}) => {
  test.setTimeout(90_000);
  const { url, scope } = testFixture();
  await page.goto(url);
  await page.waitForURL((address) => !address.hash);

  const codexAgent = await createAgent(
    page.request,
    "Anchored Question Codex",
    "codex",
    scope,
  );
  const run = await sendMain(
    page.request,
    codexAgent.id,
    "[question-then-steer]",
  );
  await waitRunStatus(page.request, run.id, "waiting_user");

  await page.reload();
  await page
    .getByRole("button", { name: codexAgent.name, exact: true })
    .first()
    .click();

  const runLocator = page.locator(`[data-run-id="${run.id}"]`);
  const panel = page.locator('[data-question-panel="docked"]:visible');
  await expect(panel).toBeVisible();
  await expect(runLocator).toContainText("Pre-question intro.");

  // Answer the question; the agent emits a post-question update and stays active for steering.
  await panel.getByRole("radio", { name: /Green/ }).click();
  await panel.getByRole("button", { name: "提交回答", exact: true }).click();
  await expect(panel).toHaveCount(0);

  const answeredCard = runLocator.locator("[data-answered-question]");
  await expect(answeredCard).toBeVisible();
  await expect(runLocator).toContainText("Post-question update:");

  const assertBefore = async (
    earlier: ReturnType<typeof runLocator.locator>,
    later: ReturnType<typeof runLocator.locator>,
    description: string,
  ) => {
    const [a, b] = await Promise.all([
      earlier.boundingBox(),
      later.boundingBox(),
    ]);
    expect(a, `${description}: earlier bounding box`).not.toBeNull();
    expect(b, `${description}: later bounding box`).not.toBeNull();
    expect(a!.y + a!.height, description).toBeLessThanOrEqual(b!.y + 1);
  };

  // While the run is still active, the card sits between pre-question text and post-question text.
  const preText = runLocator.getByText("Pre-question intro.");
  const postText = runLocator.getByText(/Post-question update:/);
  await assertBefore(preText, answeredCard, "pre-question text before card");
  await assertBefore(answeredCard, postText, "card before post-question text");

  // Send a steered follow-up message into the same run.
  const steerRes = await page.request.post("/api/messages", {
    data: {
      commandId: crypto.randomUUID(),
      chatId: run.chatId,
      operation: "main",
      text: "Check git history too",
      delivery: "steer",
      steerRunId: run.id,
    },
  });
  expect(steerRes.ok()).toBeTruthy();

  await waitRunStatus(page.request, run.id, "completed");

  const steerMessage = runLocator.getByText("Check git history too", {
    exact: true,
  });
  const steeredReply = runLocator
    .locator(".chat-response")
    .filter({ hasText: /^Steered:[\s\S]*Check git history too/ });
  await expect(steerMessage).toBeVisible();
  await expect(steeredReply).toBeVisible();

  // After steering and completion, the card stays at its original position above the post-question
  // reply, steered user message, and final steered reply.
  await assertBefore(preText, answeredCard, "completed: pre-question text before card");
  await assertBefore(answeredCard, postText, "completed: card before post-question text");
  await assertBefore(postText, steerMessage, "completed: post-question text before steer message");
  await assertBefore(steerMessage, steeredReply, "completed: steer message before steered reply");

  // Reload and verify the exact same anchored order persists from lazy history.
  await page.reload();
  await page
    .getByRole("button", { name: codexAgent.name, exact: true })
    .first()
    .click();
  await expect(answeredCard).toBeVisible();
  await expect(steeredReply).toBeVisible();
  await assertBefore(preText, answeredCard, "reloaded: pre-question text before card");
  await assertBefore(answeredCard, postText, "reloaded: card before post-question text");
  await assertBefore(postText, steerMessage, "reloaded: post-question text before steer message");
  await assertBefore(steerMessage, steeredReply, "reloaded: steer message before steered reply");
});
