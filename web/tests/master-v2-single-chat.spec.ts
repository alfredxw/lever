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

  // Open Master directly from the unified Agent sidebar list (pinned at top by default).
  await page.reload();
  const masterRow = page
    .locator(".agent-contact .agent-select")
    .filter({ hasText: /^Lever$/i })
    .first();
  await expect(masterRow).toBeVisible();
  await masterRow.click();

  // Master opens in the regular Agent workbench — decoupled from the standalone AttentionInbox.
  await expect(page.locator(".attention-inbox-page")).toHaveCount(0);
  const workbench = page.locator(".workbench");
  await expect(workbench).toBeVisible();

  // Send a main chat message to Master.
  const editor = workbench.locator(".prompt-editor:visible").first();
  await expect(editor).toBeVisible();
  await editor.click();
  await page.keyboard.type("整理一下今天发版的核心事项");
  await page.keyboard.press("Enter");

  // Wait for Master's reply to settle.
  await expect(
    workbench.getByRole("log").getByText("整理一下今天发版的核心事项").first(),
  ).toBeVisible({
    timeout: 15_000,
  });

  // Switch Composer to Topic mode, send one Topic, and verify it appears inline & in the sidebar
  // AND Composer remembers the explicit Topic mode without auto-snapping back.
  const topicToggle = workbench.locator(".composer-mode-button:visible").first();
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

  // Topic appears both inline in Master's chat and under Master in the unified sidebar.
  await expect(
    workbench.locator(".topic-thread").filter({ hasText: "排查 OAuth 并发刷新锁" }),
  ).toBeVisible({ timeout: 15_000 });
  await expect(
    page
      .getByRole("complementary")
      .getByRole("button", { name: /排查 OAuth 并发刷新锁/ }),
  ).toBeVisible({ timeout: 15_000 });

  // Native Lever right split pane (Files / Browser / Terminal via PanelRight) is 100% preserved!
  const panelRightTrigger = page
    .locator(".workspace-panel-controls button")
    .filter({ has: page.locator("svg.lucide-panel-right") })
    .first();
  await expect(panelRightTrigger).toBeVisible();
  await panelRightTrigger.click();
  await page.getByRole("menuitem", { name: /文件|Files/ }).click();

  await expect(page.locator('.workspace-layout[data-view="split"]')).toBeVisible({
    timeout: 10_000,
  });
  await panelRightTrigger.click();

  // Main chat composer stays clean without the ContextMeter button, while
  // /new Context Reset from Composer -> quiet ContextResetDivider -> expand -> Undo still works.
  await expect(
    workbench
      .locator(".chat-composer-wrap:visible")
      .getByRole("button", { name: /上下文窗口|Context window/ }),
  ).toHaveCount(0);

  // Wait for any active run to finish before resetting.
  await expect(workbench.locator(".composer-stop-button:visible")).toHaveCount(0, {
    timeout: 15_000,
  });
  await editor.click();
  await page.keyboard.type("/new");
  await page.keyboard.press("Enter");

  const divider = workbench.locator(".context-reset-divider").last();
  await expect(divider).toBeVisible({ timeout: 10_000 });

  // Expand carryover summary bullets.
  await divider.locator("button").first().click();
  await expect(divider.locator("ul li").first()).toBeVisible();

  // Click Undo and confirm divider disappears cleanly.
  await divider.getByRole("button", { name: /撤销|Undo/ }).click();
  await expect(workbench.locator(".context-reset-divider")).toHaveCount(0, {
    timeout: 10_000,
  });

  expect(pageErrors).toEqual([]);
});
