import { expect, test } from "@playwright/test";
import { readFileSync } from "node:fs";
import type { Agent, Overview } from "../src/api/types.gen";

function context() {
  return JSON.parse(
    readFileSync(
      process.env.LEVER_TEST_CONTEXT ?? "../output/e2e/context.json",
      "utf8",
    ),
  ) as { url: string; scope: string };
}

test("Master single-chat + floating tasks pad + native Files/Browser split pane + context reset", async ({
  page,
}) => {
  await page.setViewportSize({ width: 1380, height: 860 });
  const { url, scope } = context();
  const pageErrors: string[] = [];
  page.on("pageerror", (err) => pageErrors.push(err.message));

  await page.goto(url);
  await page.waitForURL((address) => !address.hash);

  // Ensure starter Lever (Master) agent exists.
  const overviewRes = await page.request.get("/api/overview");
  expect(overviewRes.ok()).toBeTruthy();
  const overview = (await overviewRes.json()) as Overview;
  let master = overview.agents.find(
    (a) =>
      !a.archived &&
      ((a.avatar?.kind === "preset" && a.avatar.value === "lever") ||
        a.name.trim().toLowerCase() === "lever"),
  );
  if (!master) {
    const createMaster = await page.request.post("/api/agents", {
      data: {
        name: "Lever",
        avatar: { kind: "preset", value: "lever" },
        profile: {
          provider: "codex",
          model: "gpt-test",
          effort: "medium",
          permission: "auto_review",
          instructions: "",
          roots: [{ id: "root", path: scope }],
          primaryRootId: "root",
          skills: [],
          delegations: [],
        },
      },
    });
    expect(createMaster.ok()).toBeTruthy();
    master = (await createMaster.json()) as Agent;
  }

  // Open Master via the pinned sidebar row.
  await page.reload();
  const masterRow = page.locator(".sidebar-secretary-chat").first();
  await expect(masterRow).toBeVisible();
  await masterRow.click();

  const inboxPage = page.locator(".attention-inbox-page");
  await expect(inboxPage).toBeVisible();

  // Embedded Master merges its controls directly into the single 36px tab strip
  // (no redundant second topbar or standalone offline-host banner row).
  await expect(inboxPage.locator(".attention-inbox-topbar")).toHaveCount(0);
  await expect(inboxPage.locator(".attention-offline-strip")).toHaveCount(0);

  // The tab-strip 在办 trigger is permanently visible even at 0 tasks (with no
  // count or attention dot), and the floating card stays collapsed until clicked.
  const tabStrip = page.locator('.tab-strip[data-pane="main"]');
  const padTrigger = tabStrip.locator(".master-pad-trigger");
  const padCard = inboxPage.locator(".master-pad-float .master-pad-card");
  await expect(padTrigger).toBeVisible();
  await expect(padTrigger).not.toContainText("0");
  await expect(
    padTrigger.locator(".master-pad-attention, .master-pad-unread"),
  ).toHaveCount(0);
  await expect(padCard).toHaveCount(0);
  await expect(inboxPage.locator(".master-pad-float")).toBeHidden();

  await padTrigger.click();
  await expect(padCard).toBeVisible();
  await expect(padCard.locator(".master-pad-empty")).toBeVisible();
  await padTrigger.click();
  await expect(padCard).toHaveCount(0);

  // Send a main chat message to Master.
  const editor = inboxPage.locator(".prompt-editor").first();
  await expect(editor).toBeVisible();
  await editor.click();
  await page.keyboard.type("整理一下今天发版的核心事项");
  await page.keyboard.press("Enter");

  // Wait for Master's reply to settle.
  await expect(
    inboxPage.getByRole("log").getByText("整理一下今天发版的核心事项").first(),
  ).toBeVisible({
    timeout: 15_000,
  });

  // Switch Composer to Topic mode, send one Topic, and verify it appears in the V2 embedded Tasks pad
  // AND Composer remembers the explicit Topic mode without auto-snapping back.
  const topicToggle = inboxPage.locator(".composer-mode-button").first();
  await expect(topicToggle).toBeVisible();
  await topicToggle.click();
  await expect(topicToggle).toHaveAttribute("aria-pressed", "true");
  await editor.click();
  await page.keyboard.type("排查 OAuth 并发刷新锁");
  await page.keyboard.press("Enter");

  // Mode toggle stays on Topic (no forced auto-snap back).
  await expect(topicToggle).toHaveAttribute("aria-pressed", "true");
  await topicToggle.click();
  await expect(topicToggle).toHaveAttribute("aria-pressed", "false");

  // 1. Old ChatActiveStrip second bar must NOT appear inside Master.
  await expect(inboxPage.locator(".chat-active-strip")).toHaveCount(0);

  // 2. Floating 在办 card is expanded by default and lists the created topic;
  // once finished, it settles as a finished result (never stuck in progress).
  await expect(padCard).toBeVisible({ timeout: 10_000 });
  const firstPadRow = padCard.locator(".master-pad-row").first();
  await expect(firstPadRow).toBeVisible({
    timeout: 10_000,
  });
  await expect(firstPadRow.locator("svg.lucide-message-circle")).toHaveCount(1);
  await expect(firstPadRow.locator("svg.lucide-message-square")).toHaveCount(0);
  await expect(
    padCard
      .locator(".master-pad-row")
      .filter({ has: page.locator(".master-pad-unread, .master-pad-status.is-done") })
      .first(),
  ).toBeVisible({ timeout: 15_000 });
  await expect(padCard.locator(".master-pad-title")).toContainText("0");

  // The card floats over the chat column, while readable content moves aside.
  const conversationBox = await inboxPage
    .locator(".chat-scroll .conversation")
    .first()
    .boundingBox();
  const cardBox = await padCard.boundingBox();
  expect(
    conversationBox &&
      cardBox &&
      conversationBox.x + conversationBox.width <= cardBox.x,
  ).toBeTruthy();

  // The top-bar trigger collapses and expands the card; the choice is remembered.
  await padTrigger.click();
  await expect(padCard).toHaveCount(0);
  await expect(inboxPage.locator(".master-pad-float")).toBeHidden();
  await padTrigger.click();
  await expect(padCard).toBeVisible();

  // 3. Native Lever right split pane (Files / Browser / Terminal via PanelRight) is 100% preserved!
  // Open Files directly in the right split pane via the PanelRight menu button.
  const panelRightTrigger = page
    .locator(".workspace-panel-controls button")
    .filter({ has: page.locator("svg.lucide-panel-right") })
    .first();
  await expect(panelRightTrigger).toBeVisible();
  await panelRightTrigger.click();
  await page.getByRole("menuitem", { name: /文件|Files/ }).click();

  // With the split pane open the card yields to the top-bar trigger.
  await expect(page.locator('.workspace-layout[data-view="split"]')).toBeVisible({
    timeout: 10_000,
  });
  await expect(padCard).toHaveCount(0);

  // The trigger opens the same list as a popover without closing Files.
  await padTrigger.click();
  const popoverPad = page.locator(".master-pad-card.is-popover");
  await expect(popoverPad).toBeVisible();
  await expect(page.locator('.workspace-layout[data-view="split"]')).toBeVisible();

  // Close popover & collapse the split pane back to the expanded floating card.
  await page.keyboard.press("Escape");
  await panelRightTrigger.click();
  await expect(padCard).toBeVisible({ timeout: 10_000 });

  // 4. Main chat composer stays clean without the ContextMeter button, while
  // /new Context Reset from Composer -> quiet ContextResetDivider -> expand -> Undo still works.
  await expect(
    inboxPage
      .locator(".chat-composer-wrap")
      .getByRole("button", { name: /上下文窗口|Context window/ }),
  ).toHaveCount(0);

  // Wait for any active run to finish before resetting.
  await expect(inboxPage.locator(".composer-stop-button")).toHaveCount(0, {
    timeout: 15_000,
  });
  await editor.click();
  await page.keyboard.type("/new");
  await page.keyboard.press("Enter");

  const divider = inboxPage.locator(".context-reset-divider").last();
  await expect(divider).toBeVisible({ timeout: 10_000 });

  // Expand carryover summary bullets.
  await divider.locator("button").first().click();
  await expect(divider.locator("ul li").first()).toBeVisible();

  // Click Undo and confirm divider disappears cleanly.
  await divider.getByRole("button", { name: /撤销|Undo/ }).click();
  await expect(inboxPage.locator(".context-reset-divider")).toHaveCount(0, {
    timeout: 10_000,
  });

  expect(pageErrors).toEqual([]);
});
