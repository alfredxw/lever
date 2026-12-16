import { createServer } from "node:http";
import { readFileSync } from "node:fs";
import type { AddressInfo } from "node:net";
import { expect, test } from "@playwright/test";
import { openSettings } from "./openSettings";

function startMockTextGenServer() {
  const state = {
    requireKey: true,
    modelsStatus: 200,
    modelsRequests: 0,
    lastAuth: "",
  };
  const server = createServer((req, res) => {
    const auth = req.headers.authorization ?? "";
    state.lastAuth = auth;
    res.setHeader("Content-Type", "application/json");
    if (req.url === "/v1/models") {
      state.modelsRequests += 1;
      if (state.modelsStatus !== 200) {
        res.statusCode = state.modelsStatus;
        res.end(JSON.stringify({ error: { message: "models endpoint disabled" } }));
        return;
      }
      if (state.requireKey && auth !== "Bearer sk-magpie-test") {
        res.statusCode = 401;
        res.end(JSON.stringify({ error: { message: "invalid api key" } }));
        return;
      }
      res.statusCode = 200;
      res.end(
        JSON.stringify({
          data: [
            { id: "anthropic/claude-sonnet-4", name: "Claude Sonnet 4" },
            { id: "deepseek/deepseek-flash", name: "DeepSeek Flash" },
            { id: "openai/gpt-4.1-mini", name: "GPT-4.1 mini" },
          ],
        }),
      );
      return;
    }
    if (req.url === "/v1/chat/completions") {
      if (state.requireKey && auth !== "Bearer sk-magpie-test") {
        res.statusCode = 401;
        res.end(JSON.stringify({ error: { message: "invalid api key" } }));
        return;
      }
      res.statusCode = 200;
      res.end(
        JSON.stringify({
          choices: [
            { finish_reason: "stop", message: { content: "OK" } },
          ],
        }),
      );
      return;
    }
    res.statusCode = 404;
    res.end(JSON.stringify({ error: { message: "not found" } }));
  });

  return new Promise<{
    baseUrl: string;
    state: typeof state;
    close: () => Promise<void>;
  }>((resolve, reject) => {
    server.once("error", reject);
    server.listen(0, "127.0.0.1", () => {
      const { port } = server.address() as AddressInfo;
      resolve({
        baseUrl: `http://127.0.0.1:${port}/v1`,
        state,
        close: () =>
          new Promise<void>((done) => {
            server.close(() => done());
          }),
      });
    });
  });
}

test("Add text model connection auto-fetches models, lets user pick or type custom model, and handles /models fallback", async ({
  page,
}) => {
  const mock = await startMockTextGenServer();
  const createdIds: string[] = [];
  try {
    const { url } = JSON.parse(
      readFileSync(
        process.env.LEVER_TEST_CONTEXT ?? "../output/e2e/context.json",
        "utf8",
      ),
    );
    await page.goto(url);

    const nav = page.getByRole("navigation", { name: "主导航" });
    await expect(nav).toBeVisible();
    await openSettings(page);
    await page.getByRole("button", { name: "辅助模型", exact: true }).click();

    // Open "Add text model connection" dialog and select Custom preset.
    await page
      .getByRole("button", { name: "添加连接", exact: true })
      .first()
      .click();
    const dialog = page.getByRole("dialog", { name: "添加辅助模型连接" });
    await expect(dialog).toBeVisible();

    await dialog.getByRole("radio", { name: "自定义" }).click();
    await dialog.getByLabel("名称").fill("magpie");
    await dialog.getByLabel("Base URL").fill(mock.baseUrl);

    // Auto-fetch fires without API key -> mock returns 401 -> quiet inline fallback, not blocking.
    await expect(dialog.getByText("未能自动拉取，可直接输入")).toBeVisible();
    expect(mock.state.modelsRequests).toBeGreaterThanOrEqual(1);

    // Entering API key triggers auto-fetch again -> loads 3 models and picks fast model automatically.
    await dialog.getByLabel("API 密钥").fill("sk-magpie-test");
    await expect(dialog.getByText("已拉取 3 个模型")).toBeVisible();
    const modelTrigger = dialog.getByRole("button", { name: "默认模型" });
    await expect(modelTrigger).toContainText("deepseek/deepseek-flash");

    // Open the combobox popover, verify all fetched models are visible, and Escape only closes popover.
    await modelTrigger.click();
    const popover = page.getByRole("dialog", { name: "默认模型" });
    await expect(popover).toBeVisible();
    await expect(popover.getByText("可用模型 · 3")).toBeVisible();
    await expect(popover.getByText("openai/gpt-4.1-mini")).toBeVisible();
    await expect(popover.getByText("anthropic/claude-sonnet-4")).toBeVisible();

    // Escape closes popover while keeping the outer Dialog open.
    await page.keyboard.press("Escape");
    await expect(popover).toBeHidden();
    await expect(dialog).toBeVisible();

    // Reopen, search for a model, and select it.
    await modelTrigger.click();
    const searchInput = page.getByPlaceholder("搜索或直接输入 Model ID…");
    await searchInput.fill("4.1");
    await expect(page.getByText("openai/gpt-4.1-mini")).toBeVisible();
    await page.getByText("openai/gpt-4.1-mini").click();
    await expect(modelTrigger).toContainText("openai/gpt-4.1-mini");

    // Also verify custom manual entry via Enter does NOT prematurely submit the form.
    await modelTrigger.click();
    await searchInput.fill("custom/alias-fast");
    await expect(page.getByText("使用 custom/alias-fast")).toBeVisible();
    await page.keyboard.press("Enter");
    await expect(dialog).toBeVisible();
    await expect(modelTrigger).toContainText("custom/alias-fast");

    // Switch back to a fetched model, test connection, and save.
    await modelTrigger.click();
    await page.getByText("deepseek/deepseek-flash").click();
    await expect(modelTrigger).toContainText("deepseek/deepseek-flash");

    await dialog.getByRole("button", { name: "测试连接" }).click();
    await expect(dialog.getByText(/ms · OK/)).toBeVisible();

    await dialog.getByRole("button", { name: "添加连接" }).click();
    await expect(dialog).toBeHidden();

    // Remember created ID for cleanup.
    const generators = await page.request
      .get("/api/text-generators")
      .then((r) => r.json());
    const saved = generators.find((g: { name: string }) => g.name === "magpie");
    expect(saved).toBeTruthy();
    createdIds.push(saved.id);

    // Main page Default model combobox should already have the fetched models loaded.
    const defaultRouteTrigger = page.getByRole("button", { name: "默认模型" });
    await expect(defaultRouteTrigger).toContainText("deepseek/deepseek-flash");
    await defaultRouteTrigger.click();
    await expect(page.getByText("openai/gpt-4.1-mini")).toBeVisible();
    await page.keyboard.press("Escape");

    // Re-open saved connection in Edit mode: cached models appear immediately, and changing Base URL blocks reusing saved key.
    await page.getByRole("button", { name: "编辑 magpie" }).click();
    const editDialog = page.getByRole("dialog", { name: "编辑 · magpie" });
    await expect(editDialog).toBeVisible();
    await expect(editDialog.getByText("已拉取 3 个模型")).toBeVisible();
    await editDialog.getByLabel("Base URL").fill("http://127.0.0.1:1/v1");
    await expect(
      editDialog.getByText("安全保护：Base URL 已变更，测试与保存不会复用旧密钥，请重新填写。"),
    ).toBeVisible();
    await expect(
      editDialog.getByRole("button", { name: "拉取", exact: true }),
    ).toBeDisabled();
    await editDialog.getByRole("button", { name: "取消", exact: true }).click();
    await expect(editDialog).toBeHidden();

    // Verify graceful fallback when a gateway does NOT expose /models (404).
    mock.state.modelsStatus = 404;
    await page
      .getByRole("button", { name: "添加连接", exact: true })
      .first()
      .click();
    await expect(dialog).toBeVisible();
    await dialog.getByRole("radio", { name: "自定义" }).click();
    await dialog.getByLabel("名称").fill("no-models-gw");
    await dialog.getByLabel("Base URL").fill(mock.baseUrl);
    await dialog.getByLabel("API 密钥").fill("sk-magpie-test");
    await expect(dialog.getByText("未能自动拉取，可直接输入")).toBeVisible();

    // User can still enter a model ID directly and test/save.
    await dialog.getByRole("button", { name: "默认模型" }).click();
    await page
      .getByPlaceholder("搜索或直接输入 Model ID…")
      .fill("manual/model-1");
    await page.keyboard.press("Enter");
    await expect(dialog.getByRole("button", { name: "默认模型" })).toContainText(
      "manual/model-1",
    );
    await dialog.getByRole("button", { name: "测试连接" }).click();
    await expect(dialog.getByText(/ms · OK/)).toBeVisible();
    await dialog.getByRole("button", { name: "添加连接" }).click();
    await expect(dialog).toBeHidden();

    const after = await page.request
      .get("/api/text-generators")
      .then((r) => r.json());
    const second = after.find(
      (g: { name: string }) => g.name === "no-models-gw",
    );
    expect(second).toBeTruthy();
    createdIds.push(second.id);
  } finally {
    for (const id of createdIds) {
      await page.request.delete(`/api/text-generators/${id}`).catch(() => {});
    }
    await mock.close();
  }
});
