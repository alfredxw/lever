import { expect, test } from "@playwright/test";
import { openSettings } from "./openSettings";
import { readFileSync } from "node:fs";

test("Settings configures per-provider execution environment variables with paste, validation, and persistence", async ({
  page,
}) => {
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
  await page.getByRole("button", { name: "运行时", exact: true }).click();

  // Select Antigravity and add an environment variable via inputs.
  await page
    .getByRole("navigation", { name: "我的连接" })
    .getByRole("button", { name: /Antigravity/ })
    .first()
    .click();

  const envGroup = () => page.getByRole("group", { name: "环境变量" });
  const addEnv = page.getByRole("button", { name: "添加变量", exact: true });
  await expect(addEnv).toBeVisible();
  await addEnv.click();

  const key1 = envGroup().getByLabel("环境变量名 1");
  const val1 = envGroup().getByLabel("环境变量值 1");
  await key1.fill("HTTP_PROXY");
  await val1.fill("http://proxy.example:8118");
  await val1.blur();

  // Wait for auto-save to persist HTTP_PROXY.
  await expect
    .poll(async () => {
      const providers = await page.request
        .get("/api/providers")
        .then((r) => r.json());
      const agy = providers.find((p: { id: string }) => p.id === "antigravity");
      return agy?.env?.HTTP_PROXY;
    })
    .toBe("http://proxy.example:8118");

  // Add another row and paste a multi-line export snippet into the key input.
  await addEnv.click();
  const key2 = envGroup().getByLabel("环境变量名 2");
  await key2.evaluate((node) => {
    const dt = new DataTransfer();
    dt.setData(
      "text/plain",
      "export HTTPS_PROXY='http://proxy.example:8118'\nNO_PROXY=localhost,127.0.0.1,::1",
    );
    node.dispatchEvent(
      new ClipboardEvent("paste", {
        clipboardData: dt,
        bubbles: true,
        cancelable: true,
      }),
    );
  });

  await expect
    .poll(async () => {
      const providers = await page.request
        .get("/api/providers")
        .then((r) => r.json());
      const agy = providers.find((p: { id: string }) => p.id === "antigravity");
      return agy?.env;
    })
    .toEqual({
      HTTP_PROXY: "http://proxy.example:8118",
      HTTPS_PROXY: "http://proxy.example:8118",
      NO_PROXY: "localhost,127.0.0.1,::1",
    });

  // Reload and verify all 3 variables are rendered back from the backend.
  await page.reload();
  await openSettings(page);
  await page.getByRole("button", { name: "运行时", exact: true }).click();
  await page
    .getByRole("navigation", { name: "我的连接" })
    .getByRole("button", { name: /Antigravity/ })
    .first()
    .click();

  await expect(envGroup().getByLabel("环境变量名 1")).toHaveValue(
    "HTTPS_PROXY",
  );
  await expect(envGroup().getByLabel("环境变量值 1")).toHaveValue(
    "http://proxy.example:8118",
  );
  await expect(envGroup().getByLabel("环境变量名 2")).toHaveValue("HTTP_PROXY");
  await expect(envGroup().getByLabel("环境变量名 3")).toHaveValue("NO_PROXY");
  await expect(envGroup().getByLabel("环境变量值 3")).toHaveValue(
    "localhost,127.0.0.1,::1",
  );

  // Verify reserved config directory variable validation on Codex.
  await page
    .getByRole("navigation", { name: "我的连接" })
    .getByRole("button", { name: /Codex/ })
    .first()
    .click();
  await addEnv.click();
  await envGroup().getByLabel("环境变量名 1").fill("CODEX_HOME");
  await expect(
    page.getByText("请通过「配置目录」设置 CODEX_HOME。"),
  ).toBeVisible();
  await envGroup().getByRole("button", { name: "移除变量 1" }).click();

  // Clean up Antigravity env vars so other tests see a clean default provider.
  await page
    .getByRole("navigation", { name: "我的连接" })
    .getByRole("button", { name: /Antigravity/ })
    .first()
    .click();
  for (let i = 0; i < 3; i++) {
    await envGroup().getByRole("button", { name: "移除变量 1" }).click();
  }
  await expect
    .poll(async () => {
      const providers = await page.request
        .get("/api/providers")
        .then((r) => r.json());
      const agy = providers.find((p: { id: string }) => p.id === "antigravity");
      return agy?.env ?? null;
    })
    .toBeNull();
});
