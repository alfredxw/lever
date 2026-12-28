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

test("Master merges controls into single 36px tab strip and surfaces actionable offline devices popover", async ({
  page,
}) => {
  await page.setViewportSize({ width: 1320, height: 840 });
  const { url, scope } = context();
  const pageErrors: string[] = [];
  page.on("pageerror", (err) => pageErrors.push(err.message));

  const remoteActions: Array<{ action: string; id: string }> = [];
  await page.route("**/api/nodes", async (route) => {
    if (route.request().method() !== "GET") {
      await route.continue();
      return;
    }
    await route.fulfill({
      json: [
        {
          node: {
            nodeId: "node-win-1",
            name: "WIN-H73AERKLPCJ",
            platform: "windows",
            online: false,
            draining: false,
            accessLevel: "admin",
            features: ["peer_v1"],
          },
          agents: [],
          chats: [],
          conversations: [],
          cursor: 1,
          accessMode: "cloud",
          lastRoute: "relay",
          disconnectStage: "host_offline",
          lastSyncedAt: new Date(Date.now() - 45 * 60_000).toISOString(),
        },
        {
          node: {
            nodeId: "node-linux-2",
            name: "gpu-dev-box",
            platform: "linux",
            online: false,
            draining: false,
            accessLevel: "admin",
            features: ["peer_v1"],
          },
          agents: [],
          chats: [],
          conversations: [],
          cursor: 1,
          accessMode: "lan",
          lastRoute: "lan",
          canWakeSsh: true,
          disconnectStage: "host_offline",
          lastSyncedAt: new Date(Date.now() - 12 * 60_000).toISOString(),
        },
      ],
    });
  });

  await page.route("**/api/remote", async (route) => {
    if (route.request().method() === "POST") {
      const payload = route.request().postDataJSON() as {
        action?: string;
        id?: string;
      };
      if (
        payload?.action === "peer_reconnect" ||
        payload?.action === "ssh_wake"
      ) {
        remoteActions.push({
          action: payload.action,
          id: String(payload.id ?? ""),
        });
        await route.fulfill({ json: { ok: true } });
        return;
      }
    }
    await route.continue();
  });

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

  await page.reload();
  const masterRow = page.locator(".sidebar-secretary-chat").first();
  await expect(masterRow).toBeVisible();
  await masterRow.click();

  const inboxPage = page.locator(".attention-inbox-page");
  await expect(inboxPage).toBeVisible();

  // Single 36px tab strip: no second Master topbar and no standalone offline strip.
  await expect(inboxPage.locator(".attention-inbox-topbar")).toHaveCount(0);
  await expect(inboxPage.locator(".attention-offline-strip")).toHaveCount(0);
  const tabStrip = page.locator('.tab-strip[data-pane="main"]');
  const tabStripBox = await tabStrip.boundingBox();
  expect(tabStripBox).not.toBeNull();
  expect(tabStripBox!.height).toBeLessThanOrEqual(38);

  // Compact offline devices trigger lives directly inside the tab strip.
  const offlineTrigger = tabStrip.getByRole("button", {
    name: /2.*离线|2 remote device/i,
  });
  await expect(offlineTrigger).toBeVisible();
  await offlineTrigger.click();

  const popover = page.locator(".master-offline-popover");
  await expect(popover).toBeVisible();
  await expect(popover).toContainText("WIN-H73AERKLPCJ");
  await expect(popover).toContainText("gpu-dev-box");
  await expect(popover).toContainText(/云端中继|Cloud Relay/);
  await expect(popover).toContainText(/内网直连|LAN/);

  const screenshotDir = process.env.LEVER_VISUAL_DIR;
  if (screenshotDir) {
    await page.screenshot({ path: `${screenshotDir}/light-popover.png` });
  }

  // Reconnect + SSH Wake call backend remote actions cleanly.
  const winRow = popover
    .locator(".master-offline-item")
    .filter({ hasText: "WIN-H73AERKLPCJ" });
  const linuxRow = popover
    .locator(".master-offline-item")
    .filter({ hasText: "gpu-dev-box" });
  await winRow.getByRole("button", { name: /重连|Reconnect/ }).click();
  await linuxRow.getByRole("button", { name: /唤醒|Wake/ }).click();
  expect(remoteActions).toEqual([
    { action: "peer_reconnect", id: "node-win-1" },
    { action: "ssh_wake", id: "node-linux-2" },
  ]);

  // Verify Dark theme and narrow/split compactness if screenshot dir requested.
  if (screenshotDir) {
    await page.evaluate(() => {
      document.documentElement.classList.add("dark");
    });
    await page.waitForTimeout(250);
    await page.screenshot({ path: `${screenshotDir}/dark-popover.png` });
    await page.keyboard.press("Escape");
    await page.setViewportSize({ width: 920, height: 760 });
    await page.waitForTimeout(100);
    await page.screenshot({ path: `${screenshotDir}/dark-narrow.png` });
    await page.evaluate(() => {
      document.documentElement.classList.remove("dark");
    });
    await page.setViewportSize({ width: 1320, height: 840 });
    await page.waitForTimeout(250);
    await offlineTrigger.click();
    await expect(popover).toBeVisible();
  }

  // Ignore hides the device from the trigger count, and Undo restores it.
  await winRow.getByRole("button", { name: /忽略|Ignore/ }).click();
  await expect(
    tabStrip.getByRole("button", { name: /1.*离线|1 remote device/i }),
  ).toBeVisible();
  await expect(popover).toContainText(/已忽略 1|Hidden 1/);

  await page.getByRole("button", { name: /撤销|Undo/ }).click();
  await expect(
    tabStrip.getByRole("button", { name: /2.*离线|2 remote device/i }),
  ).toBeVisible();

  // Clicking Undo outside the popover closes it; re-open and jump to Settings -> Remote devices.
  await offlineTrigger.click();
  await expect(popover).toBeVisible();
  await popover.getByRole("button", { name: /管理远程设备|Manage remote/ }).click();
  await expect(
    page.getByRole("heading", { name: /远程与设备|Remote devices/ }),
  ).toBeVisible();

  expect(pageErrors).toEqual([]);
});
