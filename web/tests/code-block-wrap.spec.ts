import { expect, test, type Page } from "@playwright/test";
import { readFileSync } from "node:fs";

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

async function send(page: Page, text: string) {
  const mode = page.getByRole("button", { name: "话题", exact: true });
  if ((await mode.getAttribute("aria-pressed")) === "true") await mode.click();
  const input = page.getByRole("textbox", { name: "发送消息", exact: true });
  await input.click();
  await input.fill(text);
  await page.getByRole("button", { name: "发送", exact: true }).click();
  await expect(page.locator(".run-content").last()).toHaveAttribute(
    "data-status",
    "completed",
    { timeout: 15_000 },
  );
}

test("message code blocks toggle word wrap independently without focus rings", async ({
  page,
}) => {
  const { scope } = context();
  await createAgent(page, "代码块换行 Agent", scope);

  const longToken = "https://example.com/" + "segment".repeat(30);
  const payload = [
    "```text",
    "## 背景与目标",
    "在 Lever 中，Notes 很适合从「原型视角」承载一个发散的 idea：写下背景、假设和取舍结论，并在文内通过 `@` 关联多个探索用的 Topic，用来验证长中文行在开启自动换行后的排版与行号对齐效果。",
    longToken,
    "1. 行内链接的轻预览（悬停 / 聚焦浮层）：鼠标悬停（带合理延迟，不误触）展示该会话的 Agent、状态、最近回复 preview（截断几行）。",
    "2. 可选的「摘要卡片/展开态」切换：当用户希望把 3 个原型 Topic 竖排或放进表格/列表里直接常驻对比时，需要清晰且不破坏阅读流。",
    "3. 短行",
    "4. 追加行用于测试垂直滚动与淡出效果",
    "5. 追加行用于测试垂直滚动与淡出效果",
    "6. 追加行用于测试垂直滚动与淡出效果",
    "7. 追加行用于测试垂直滚动与淡出效果",
    "8. 追加行用于测试垂直滚动与淡出效果",
    "9. 追加行用于测试垂直滚动与淡出效果",
    "10. 追加行用于测试垂直滚动与淡出效果",
    "11. 追加行用于测试垂直滚动与淡出效果",
    "12. 追加行用于测试垂直滚动与淡出效果",
    "13. 追加行用于测试垂直滚动与淡出效果",
    "14. 追加行用于测试垂直滚动与淡出效果",
    "15. 追加行用于测试垂直滚动与淡出效果",
    "```",
    "",
    "```ts",
    `const anotherVeryLongLine = "${"abcdefghij".repeat(20)}";`,
    "```",
  ].join("\n");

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

  await send(page, "展示代码块");

  const response = page
    .locator(".run-content")
    .last()
    .locator(".chat-response");
  const blocks = response.locator('[data-slot="code-block"]');
  await expect(blocks).toHaveCount(2);

  const firstBlock = blocks.nth(0);
  const secondBlock = blocks.nth(1);
  const firstPre = firstBlock.locator('[data-slot="code-block-content"]');
  const secondPre = secondBlock.locator('[data-slot="code-block-content"]');
  const wrapBtn = firstBlock.getByRole("button", {
    name: "自动换行",
    exact: true,
  });
  const copyBtn = firstBlock.getByRole("button", {
    name: "复制代码",
    exact: true,
  });
  const secondWrapBtn = secondBlock.getByRole("button", {
    name: "自动换行",
    exact: true,
  });

  // Positioned directly to the left of the copy button with identical icon-xs dimensions.
  const [wrapBox, copyBox] = await Promise.all([
    wrapBtn.boundingBox(),
    copyBtn.boundingBox(),
  ]);
  expect(wrapBox).not.toBeNull();
  expect(copyBox).not.toBeNull();
  expect(wrapBox!.width).toBeCloseTo(copyBox!.width, 0);
  expect(wrapBox!.height).toBeCloseTo(copyBox!.height, 0);
  expect(wrapBox!.x + wrapBox!.width).toBeLessThanOrEqual(copyBox!.x);
  expect(Math.abs(wrapBox!.y - copyBox!.y)).toBeLessThanOrEqual(1);

  // Default state: unwrapped, horizontally overflowing.
  await expect(wrapBtn).toHaveAttribute("aria-pressed", "false");
  await expect(wrapBtn).toHaveAttribute("title", "开启自动换行");
  await expect(firstPre).not.toHaveAttribute("data-wrap");

  const secondLine = firstBlock.locator('[data-slot="code-block-line"]').nth(1);
  const lineNumber = (line: Element) =>
    getComputedStyle(line, "::before").content.split(" / ")[0];
  expect(await secondLine.evaluate(lineNumber)).toBe('"2"');
  const nextFirstLine = secondBlock.locator('[data-slot="code-block-line"]').first();
  expect(await nextFirstLine.evaluate(lineNumber)).toBe('"1"');
  const initialMetrics = await firstPre.evaluate((el) => ({
    scrollWidth: el.scrollWidth,
    clientWidth: el.clientWidth,
  }));
  const initialLineHeight = (await secondLine.boundingBox())!.height;
  expect(initialMetrics.scrollWidth).toBeGreaterThan(
    initialMetrics.clientWidth + 20,
  );

  // Enable word wrap on the first block only.
  await wrapBtn.click();
  await expect(wrapBtn).toHaveAttribute("aria-pressed", "true");
  await expect(wrapBtn).toHaveAttribute("title", "关闭自动换行");
  await expect(firstPre).toHaveAttribute("data-wrap", "true");

  // Second block remains unwrapped.
  await expect(secondWrapBtn).toHaveAttribute("aria-pressed", "false");
  await expect(secondPre).not.toHaveAttribute("data-wrap");

  const wrappedMetrics = await firstPre.evaluate((el) => ({
    scrollWidth: el.scrollWidth,
    clientWidth: el.clientWidth,
  }));
  const wrappedLineHeight = (await secondLine.boundingBox())!.height;
  expect(wrappedMetrics.scrollWidth).toBeLessThanOrEqual(
    wrappedMetrics.clientWidth + 1,
  );
  expect(wrappedLineHeight).toBeGreaterThan(initialLineHeight * 1.5);
  // Soft wraps keep the same line number, outside the selectable source.
  expect(await secondLine.evaluate(lineNumber)).toBe('"2"');
  const selected = await secondLine.evaluate((line) => {
    const range = document.createRange();
    range.selectNodeContents(line);
    const selection = window.getSelection()!;
    selection.removeAllRanges();
    selection.addRange(range);
    const text = selection.toString();
    selection.removeAllRanges();
    return text;
  });
  expect(selected).toBe(payload.split("\n")[2]);

  // Dark theme keeps active wrap icon in foreground color matching the header title.
  const lightTitleColor = await firstBlock
    .locator('[data-slot="code-block-title"]')
    .evaluate((el) => getComputedStyle(el).color);
  await page.evaluate(() => document.documentElement.classList.add("dark"));
  await expect
    .poll(() =>
      firstBlock.evaluate((root) => {
        const title = root.querySelector('[data-slot="code-block-title"]')!;
        const btn = root.querySelector('[data-slot="code-block-wrap-button"]')!;
        return getComputedStyle(btn).color === getComputedStyle(title).color;
      }),
    )
    .toBe(true);
  await page.evaluate(() => document.documentElement.classList.remove("dark"));
  await expect
    .poll(() => wrapBtn.evaluate((el) => getComputedStyle(el).color))
    .toBe(lightTitleColor);

  // Move pointer away so hover cannot mask selected vs keyboard focus backgrounds.
  await page.mouse.move(0, 0);
  await copyBtn.focus();
  await expect
    .poll(() => wrapBtn.evaluate((el) => getComputedStyle(el).backgroundColor))
    .not.toBe("rgba(0, 0, 0, 0)");
  const pressedBg = await wrapBtn.evaluate(
    (el) => getComputedStyle(el).backgroundColor,
  );

  // Verify keyboard focus-visible uses background emphasis with no focus ring or box-shadow.
  await page.keyboard.press("Shift+Tab");
  await expect(wrapBtn).toBeFocused();
  await expect
    .poll(() =>
      wrapBtn.evaluate((el, baseline) => {
        const style = getComputedStyle(el);
        return {
          outlineStyle: style.outlineStyle,
          boxShadow: style.boxShadow,
          hasDistinctBg:
            style.backgroundColor !== "rgba(0, 0, 0, 0)" &&
            style.backgroundColor !== baseline,
        };
      }, pressedBg),
    )
    .toEqual({
      outlineStyle: "none",
      boxShadow: "none",
      hasDistinctBg: true,
    });

  // Toggle back off via keyboard Space.
  await page.keyboard.press("Space");
  await expect(wrapBtn).toHaveAttribute("aria-pressed", "false");
  await expect(wrapBtn).toHaveAttribute("title", "开启自动换行");
  await expect(firstPre).not.toHaveAttribute("data-wrap");

  const unwrappedAgain = await firstPre.evaluate((el) => ({
    scrollWidth: el.scrollWidth,
    clientWidth: el.clientWidth,
  }));
  expect(unwrappedAgain.scrollWidth).toBeGreaterThan(
    unwrappedAgain.clientWidth + 20,
  );
});
