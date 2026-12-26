import { expect, test } from "@playwright/test";
import { readFileSync } from "node:fs";
import http from "node:http";
import path from "node:path";

function readContext() {
  return JSON.parse(
    readFileSync(
      process.env.LEVER_TEST_CONTEXT ?? "../output/e2e/context.json",
      "utf8",
    ),
  ) as { url: string; token?: string };
}

test("API Studio plugin supports isolated primary nav, real action-stdio-v1 HTTP requests, storage, sanitized chat compose, workspace tab, and pin/uninstall lifecycle", async ({
  page,
}) => {
  const { url } = readContext();
  const exampleDir = path.resolve(
    process.cwd(),
    "../examples/plugins/api-studio",
  );
  let installedId = "";

  // Start a local test HTTP server to exercise zero-CORS action-stdio-v1 requests.
  const targetServer = http.createServer((req, res) => {
    res.setHeader("Content-Type", "application/json");
    if (req.url === "/fail") {
      res.statusCode = 500;
      res.end(
        JSON.stringify({
          error: { code: "ORDER_PANIC", message: "coupon rule nil pointer" },
        }),
      );
      return;
    }
    res.statusCode = 200;
    res.end(JSON.stringify({ ok: true, path: req.url }));
  });
  await new Promise<void>((resolve) =>
    targetServer.listen(0, "127.0.0.1", () => resolve()),
  );
  const addr = targetServer.address();
  const port = typeof addr === "object" && addr ? addr.port : 0;
  const baseTarget = `http://127.0.0.1:${port}`;

  await page.goto(url);
  const nav = page.getByRole("navigation", { name: "主导航" });

  // Clean up any leftover installation if a previous run was aborted.
  const existingPlugins = await page.evaluate(async () => {
    const res = await fetch("/api/plugins");
    return res.json();
  });
  for (const item of existingPlugins) {
    if (item.manifest?.id === "example.api-studio") {
      await page.evaluate(
        (id) => fetch(`/api/plugins/${id}`, { method: "DELETE" }),
        item.id,
      );
    }
  }

  try {
    // Install API Studio from local directory through the UI.
    await nav.getByRole("button", { name: "插件", exact: true }).click();
    const pluginsMain = page.getByRole("main", { name: "插件" });
    await pluginsMain.getByRole("button", { name: "安装插件" }).first().click();
    const dialog = page.getByRole("dialog");
    await dialog.getByRole("radio", { name: "插件目录" }).click();
    await dialog.getByLabel("插件目录").fill(exampleDir);

    const installResponse = page.waitForResponse(
      (res) =>
        res.request().method() === "POST" &&
        res.url().endsWith("/api/plugins") &&
        res.ok(),
    );
    await dialog.getByRole("button", { name: "安装插件" }).click();
    const installed = await (await installResponse).json();
    installedId = installed.id;

    // Newly installed primary view is automatically pinned in left navigation.
    const primaryNavBtn = nav.getByRole("button", {
      name: /^API Studio(?:\s+\(\d+\))?$/,
    });
    await expect(primaryNavBtn).toBeVisible();

    // Open the primary plugin view and verify origin isolation + bridge handshake.
    await primaryNavBtn.click();
    const viewMain = page.getByRole("main", { name: "API Studio" });
    await expect(viewMain).toBeVisible();
    const iframe = viewMain.locator("iframe.plugin-view-frame");
    await expect(iframe).toBeVisible();
    const iframeSrc = await iframe.getAttribute("src");
    expect(iframeSrc).toBeTruthy();
    expect(new URL(iframeSrc!).origin).not.toBe(new URL(page.url()).origin);

    const frame = viewMain.frameLocator("iframe.plugin-view-frame");
    await expect(frame.locator("#urlInput")).toBeVisible();

    // Add a sensitive Authorization header and fire a real 500 request via action-stdio-v1.
    await frame.locator("#urlInput").fill(`${baseTarget}/fail`);
    await frame.locator('[data-act="req-tab"][data-val="headers"]').click();
    await frame.locator('[data-act="add-kv"][data-kv="headers"]').click();
    const headerKeyInputs = frame.locator(
      'input[data-kv="headers"][data-field="key"]',
    );
    const headerValInputs = frame.locator(
      'input[data-kv="headers"][data-field="value"]',
    );
    await headerKeyInputs.last().fill("Authorization");
    await headerValInputs.last().fill("Bearer super-secret-token");

    await frame.locator("#btnSend").click();
    await expect(frame.locator("#responseStatus")).toContainText("500");
    await expect(frame.locator("#responseBody")).toContainText("ORDER_PANIC");
    // Failing request surfaces a live danger badge on the left primary nav button.
    await expect(
      nav.getByRole("button", { name: "API Studio (1)", exact: true }),
    ).toBeVisible();

    // Verify creating a new request persists in storage:plugin.
    await frame.locator("#btnNewReq").click();
    await frame.locator("#reqNameInput").fill("测试健康检查");
    await frame.locator("#urlInput").fill(`${baseTarget}/ok`);
    await frame.locator("#btnSend").click();
    await expect(frame.locator("#responseStatus")).toContainText("200");
    await expect(frame.locator("#sidebarList")).toContainText("测试健康检查");

    // Switch to Agents and back: keep-alive retains response in DOM.
    await nav.getByRole("button", { name: "智能体", exact: true }).click();
    await primaryNavBtn.click();
    await expect(frame.locator("#responseStatus")).toContainText("200");

    // Select the failing request and verify chat:compose prefills sanitized trace without leaking secret.
    await frame
      .locator('#sidebarList [data-ep-id="saved:starter-health"]')
      .click();
    await frame.locator("#btnSendAgentBanner").click();
    const composer = page.getByRole("textbox", {
      name: "发送消息",
      exact: true,
    });
    await expect(composer).toContainText("ORDER_PANIC");
    await expect(composer).toContainText("<REDACTED>");
    await expect(composer).not.toContainText("super-secret-token");

    // Open the workspaceTab view from the Agent workspace overflow menu.
    await page.getByRole("button", { name: "更多工具" }).click();
    await page.getByRole("menuitem", { name: "API 调试" }).click();
    const tabFrame = page
      .locator('.tab-panel[data-visible="true"] iframe.plugin-view-frame')
      .contentFrame();
    await expect(tabFrame.locator("#urlInput")).toBeVisible();
    await expect(tabFrame.locator("#btnSend")).toBeVisible();

    // Verify unpinning & re-pinning from Plugin detail Switch.
    await nav.getByRole("button", { name: "插件", exact: true }).click();
    await pluginsMain
      .getByRole("group", { name: "API Studio", exact: true })
      .getByRole("button")
      .click();
    const pinSwitch = page.getByRole("switch", {
      name: "将「API Studio」固定到左侧导航",
    });
    await expect(pinSwitch).toBeChecked();
    await pinSwitch.click();
    await expect(pinSwitch).not.toBeChecked();
    await expect(primaryNavBtn).toHaveCount(0);

    await pinSwitch.click();
    await expect(pinSwitch).toBeChecked();
    await expect(primaryNavBtn).toBeVisible();
  } finally {
    targetServer.close();
    if (installedId) {
      await page.evaluate(
        (id) => fetch(`/api/plugins/${id}`, { method: "DELETE" }),
        installedId,
      );
    }
  }

  // Verify uninstall removes the primary navigation button.
  await expect(
    nav.getByRole("button", { name: /^API Studio(?:\s+\(\d+\))?$/ }),
  ).toHaveCount(0);
});
