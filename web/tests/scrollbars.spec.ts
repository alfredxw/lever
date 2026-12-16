import { expect, test, type Page } from "@playwright/test";
import { readFileSync } from "node:fs";
import { openSettings } from "./openSettings";

// Keep real desktop scrollbars rendered in headless Chromium so custom
// ::-webkit-scrollbar dimensions are verified accurately.
test.use({
  launchOptions: {
    ignoreDefaultArgs: ["--hide-scrollbars"],
  },
});

function context() {
  return JSON.parse(
    readFileSync(
      process.env.LEVER_TEST_CONTEXT ?? "../output/e2e/context.json",
      "utf8",
    ),
  ) as {
    url: string;
    scope: string;
  };
}

async function createAgent(page: Page, name: string, scope: string) {
  await page.goto(context().url);
  await page
    .getByRole("button", { name: "创建 Agent", exact: true })
    .first()
    .click();
  const dialog = page.getByRole("dialog");
  await dialog.getByLabel("名称", { exact: true }).fill(name);
  await dialog.getByRole("textbox", { name: "工作范围目录" }).fill(scope);
  await dialog.getByRole("button", { name: "创建 Agent", exact: true }).click();
  await expect(dialog).not.toBeVisible();
  await expect(
    page.getByRole("textbox", { name: "发送消息", exact: true }),
  ).toBeVisible();
}

test("desktop scrollbars and color-scheme adapt consistently in light and dark themes", async ({
  page,
}) => {
  const { scope } = context();
  await createAgent(page, "滚动条验证 Agent", scope);

  // Send a long message containing a wide + tall code block to trigger vertical & horizontal scrollbars.
  const longLine = "const scrollbarTestLine = '" + "x".repeat(160) + "';";
  const payload = [
    "这是一条用于测试聊天主区域与代码块滚动条的长消息。",
    "",
    "```ts",
    ...Array.from({ length: 24 }, (_, i) => `${longLine} // line ${i + 1}`),
    "```",
    "",
    ...Array.from(
      { length: 20 },
      (_, i) => `第 ${i + 1} 段正文内容，确保聊天容器纵向超出视口并出现滚动条。`,
    ),
  ].join("\n\n");

  await page.route(
    "**/api/messages",
    async (route) => {
      const response = await route.fetch({
        postData: {
          ...route.request().postDataJSON(),
          text: payload,
        },
      });
      await route.fulfill({ response });
    },
    { times: 1 },
  );

  // Use continuous chat mode so the response renders directly inside the main chat scroller.
  const mode = page.getByRole("button", { name: "话题", exact: true });
  if ((await mode.getAttribute("aria-pressed")) === "true") await mode.click();
  const input = page.getByRole("textbox", { name: "发送消息", exact: true });
  await input.click();
  await input.fill("展示长内容");
  await page.getByRole("button", { name: "发送", exact: true }).click();
  await expect(page.locator(".run-content").last()).toHaveAttribute(
    "data-status",
    "completed",
    { timeout: 15_000 },
  );

  // Verify custom scrollbar dimensions on primary chat, compact code block, and agent sidebar.
  const metrics = await page.evaluate(() => {
    const rootStyle = getComputedStyle(document.documentElement);
    const chat = document.querySelector(".chat-scroll") as HTMLElement | null;
    const code = document.querySelector(
      '.run-content .chat-response [data-slot="code-block-content"]',
    ) as HTMLElement | null;
    const agentList = document.querySelector(
      ".agent-list:not([hidden])",
    ) as HTMLElement | null;
    return {
      colorScheme: rootStyle.colorScheme,
      thumb: rootStyle.getPropertyValue("--scrollbar-thumb").trim(),
      chatScrollbarWidth: chat ? chat.offsetWidth - chat.clientWidth : -1,
      chatGutter: chat ? getComputedStyle(chat).scrollbarGutter : "",
      chatCssScrollbarWidth: chat ? getComputedStyle(chat).scrollbarWidth : "",
      codeScrollbarWidth: code ? code.offsetWidth - code.clientWidth : -1,
      codeScrollbarHeight: code ? code.offsetHeight - code.clientHeight : -1,
      codeCssScrollbarWidth: code ? getComputedStyle(code).scrollbarWidth : "",
      agentListScrollbarWidth: agentList
        ? agentList.offsetWidth - agentList.clientWidth
        : -1,
    };
  });

  expect(metrics.thumb).not.toBe("");
  expect(metrics.chatScrollbarWidth).toBe(10);
  expect(metrics.chatGutter).toBe("stable");
  expect(metrics.chatCssScrollbarWidth).toBe("auto");
  expect(metrics.codeCssScrollbarWidth).toBe("auto");
  expect(metrics.codeScrollbarWidth).toBe(8);
  expect(metrics.codeScrollbarHeight).toBe(8);
  expect(metrics.agentListScrollbarWidth).toBe(12);

  // Verify scrollbar-none utility hides overflow scrollbars cleanly (0px footprint).
  const hiddenMetrics = await page.evaluate(() => {
    const el = document.createElement("div");
    el.className = "scrollbar-none";
    el.style.cssText =
      "position:fixed;top:0;left:0;width:120px;height:60px;overflow:auto;";
    el.innerHTML = '<div style="width:400px;height:300px"></div>';
    document.body.appendChild(el);
    const result = {
      width: el.offsetWidth - el.clientWidth,
      height: el.offsetHeight - el.clientHeight,
    };
    el.remove();
    return result;
  });
  expect(hiddenMetrics).toEqual({ width: 0, height: 0 });

  // Open Settings, verify settings-scroll width, and verify theme toggles sync color-scheme.
  await openSettings(page);
  await expect(page.locator(".settings-scroll")).toBeVisible();
  const settingsScrollbarWidth = await page
    .locator(".settings-scroll")
    .evaluate((el: HTMLElement) => el.offsetWidth - el.clientWidth);
  expect(settingsScrollbarWidth).toBe(10);

  await page.getByRole("radio", { name: "深色" }).click();
  await expect
    .poll(() =>
      page.evaluate(() => ({
        dark: document.documentElement.classList.contains("dark"),
        colorScheme: getComputedStyle(document.documentElement).colorScheme,
      })),
    )
    .toEqual({ dark: true, colorScheme: "dark" });

  await page.getByRole("radio", { name: "浅色" }).click();
  await expect
    .poll(() =>
      page.evaluate(() => ({
        dark: document.documentElement.classList.contains("dark"),
        colorScheme: getComputedStyle(document.documentElement).colorScheme,
      })),
    )
    .toEqual({ dark: false, colorScheme: "light" });
});
