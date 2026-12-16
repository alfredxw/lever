import { expect, test, type Page } from "@playwright/test";
import {
  mkdtempSync,
  readFileSync,
  realpathSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { join } from "node:path";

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
  const input = page.getByRole("textbox", { name: "发送消息", exact: true });
  await input.click();
  await input.fill(text);
  await page.getByRole("button", { name: "发送", exact: true }).click();
  await page.getByRole("button", { name: "在当前对话展开话题" }).click();
  await expect(page.locator(".run-content").last()).toHaveAttribute(
    "data-status",
    "completed",
    { timeout: 15_000 },
  );
}

const PORTFOLIO_HEADERS = [
  "排序",
  "标的（代码）",
  "建议仓位",
  "当前股价 (2026-12-02)",
  "未来3年 PE (26E/27E/28E)",
  "保守合理估值(回报空间)/绝对低估价(到低估变化)",
  "决策",
  "下次财报时间",
  "核心依据与关联趋势信号",
];

const PORTFOLIO_ROW = [
  "1",
  "腾讯控股 `00700.HK`",
  "18%",
  "`341.20` HKD (-2.51%)",
  "`10.2x` / `9.8x` / `8.8x` (26-28E CAGR ~8%)",
  "**543 HKD (+59%) / 300 HKD (-12%)** 另含 ~1.5%/年分红及 5054亿上市投资垫",
  "**重仓买入**",
  "2027年3月中下旬 (2026年报)",
  "**【信号 2/4/5】**现价距52周高点跌46%，FCFE DCF基准 449 HKD（未计5054亿上市投资组合！），保守DCF 297 HKD。Q3广告+19%（AI AdBrain驱动），Q3 FCF转负系算力预付款一次性冲击，剔除后为正；10x PE已定价零增长，赔率极佳。",
];

const WIDE_TABLE = [
  "### A. 推荐持仓组合（8只，按仓位从高到低排序，合计 100%）",
  "",
  `| ${PORTFOLIO_HEADERS.join(" | ")} |`,
  `| ${PORTFOLIO_HEADERS.map(() => "---").join(" | ")} |`,
  `| ${PORTFOLIO_ROW.join(" | ")} |`,
  "",
].join("\n");

const PORTFOLIO_MARKDOWN = [
  WIDE_TABLE,
  "### B. 三列对比（窄栏不应多余横滚）",
  "",
  "| 方案 | 优点 | 缺点 |",
  "| --- | --- | --- |",
  "| 纯 CSS | 实现简洁，无需额外计算，对流式输出天然零开销。 | 所有列共享相同底宽，短列浪费空间而长说明列仍会被挤压。 |",
  "| 内容感知列宽 | 短列紧凑、长说明列保持可读下限，超宽再横滚。 | 需要维护轻量估算逻辑，对合并单元格回退到 CSS 基准。 |",
  "",
  "### C. 简表",
  "",
  "| 参数 | 默认值 |",
  "| --- | --- |",
  "| timeout | `5000ms` |",
].join("\n");

test("wide Markdown tables keep readable column widths, break out cleanly, and place expand button above header", async ({
  page,
}, testInfo) => {
  await page.setViewportSize({ width: 1520, height: 920 });
  const { scope } = context();
  const hostDir = realpathSync(mkdtempSync(join(scope, "lever-table-")));
  const docPath = join(hostDir, "portfolio.md");
  writeFileSync(docPath, PORTFOLIO_MARKDOWN);

  try {
    await createAgent(page, "表格排版 Agent", scope);
    const chatPayload = `${PORTFOLIO_MARKDOWN}\n\n完整报告：[portfolio.md](${docPath})`;

    await page.route(
      "**/api/messages",
      async (route) => {
        const response = await route.fetch({
          postData: {
            ...route.request().postDataJSON(),
            text: chatPayload,
          },
        });
        await route.fulfill({ response });
      },
      { times: 1 },
    );

    await send(page, "输出持仓表格");

    const response = page
      .locator(".run-content")
      .last()
      .locator(".chat-response");
    const blocks = response.locator(".response-table-block");
    await expect(blocks).toHaveCount(3);

    const wideBlock = blocks.nth(0);
    const mediumBlock = blocks.nth(1);
    const smallBlock = blocks.nth(2);

    // 1. In wide Chat pane, 9-column table breaks out beyond reading width while 2-column table stays compact.
    const chatWideMetrics = await wideBlock.evaluate((el) => {
      const heading = el.previousElementSibling as HTMLElement;
      const frame = el.querySelector(".response-table-frame") as HTMLElement;
      const scroller = el.querySelector(".response-table-scroll") as HTMLElement;
      const ths = Array.from(el.querySelectorAll("thead th"));
      const blockRect = el.getBoundingClientRect();
      const headingRect = heading.getBoundingClientRect();
      const frameRect = frame.getBoundingClientRect();
      return {
        blockWidth: blockRect.width,
        headingWidth: headingRect.width,
        headingToTableGap: frameRect.top - headingRect.bottom,
        firstColWidth: ths[0].getBoundingClientRect().width,
        lastColWidth: ths[8].getBoundingClientRect().width,
        scrollerClientWidth: scroller.clientWidth,
        scrollerScrollWidth: scroller.scrollWidth,
      };
    });

    expect(chatWideMetrics.scrollerScrollWidth).toBeGreaterThan(
      chatWideMetrics.scrollerClientWidth,
    );
    expect(chatWideMetrics.blockWidth).toBeGreaterThan(
      chatWideMetrics.headingWidth + 100,
    );
    expect(chatWideMetrics.firstColWidth).toBeLessThanOrEqual(110);
    expect(chatWideMetrics.lastColWidth).toBeGreaterThanOrEqual(220);
    // Moving the expand trigger above the table must not bloat the gap below the heading.
    expect(chatWideMetrics.headingToTableGap).toBeLessThanOrEqual(28);

    // 2. Small 2-column table stays aligned with prose width; 3-column comparison does not force scroll.
    const smallWidth = await smallBlock.evaluate(
      (el) => el.getBoundingClientRect().width,
    );
    expect(smallWidth).toBeLessThanOrEqual(chatWideMetrics.headingWidth + 2);
    const mediumScroll = await mediumBlock
      .locator(".response-table-scroll")
      .evaluate((el) => el.scrollWidth - el.clientWidth);
    expect(mediumScroll).toBeLessThanOrEqual(2);

    // 3. Hovering reveals the expand button strictly ABOVE the table header (no overlap).
    await wideBlock.hover();
    const expandButton = wideBlock.getByRole("button", { name: "放大表格" });
    await expect(expandButton).toBeVisible();
    const overlapMetrics = await Promise.all([
      expandButton.boundingBox(),
      wideBlock.locator(".response-table-frame").boundingBox(),
      wideBlock.locator("thead th").last().boundingBox(),
    ]);
    expect(overlapMetrics[0]!.y + overlapMetrics[0]!.height).toBeLessThanOrEqual(
      overlapMetrics[1]!.y + 1,
    );
    expect(overlapMetrics[0]!.y + overlapMetrics[0]!.height).toBeLessThanOrEqual(
      overlapMetrics[2]!.y,
    );

    // 4. Open Markdown file preview (which also narrows the workspace into split panes).
    await response.getByRole("link", { name: "portfolio.md" }).click();
    const preview = page.getByRole("tabpanel", {
      name: "portfolio.md",
      exact: true,
    });
    await expect(preview).toBeVisible();
    await expect(preview.locator(".response-table-block")).toHaveCount(3);

    const previewWideBlock = preview.locator(".response-table-block").nth(0);
    const previewScroll = previewWideBlock.locator(".response-table-scroll");
    const previewFrame = previewWideBlock.locator(".response-table-frame");

    const previewMetrics = await preview.evaluate((root) => {
      const pane = root.querySelector(".file-markdown") as HTMLElement;
      const block = root.querySelectorAll(".response-table-block")[0] as HTMLElement;
      const heading = block.previousElementSibling as HTMLElement;
      const frame = block.querySelector(".response-table-frame") as HTMLElement;
      const scroller = block.querySelector(".response-table-scroll") as HTMLElement;
      const ths = Array.from(block.querySelectorAll("thead th"));
      return {
        paneOverflows: pane.scrollWidth > pane.clientWidth + 1,
        scrollerOverflows: scroller.scrollWidth > scroller.clientWidth + 2,
        firstColWidth: ths[0].getBoundingClientRect().width,
        lastColWidth: ths[8].getBoundingClientRect().width,
        headingToTableGap:
          frame.getBoundingClientRect().top - heading.getBoundingClientRect().bottom,
      };
    });

    expect(previewMetrics.paneOverflows).toBe(false);
    expect(previewMetrics.scrollerOverflows).toBe(true);
    expect(previewMetrics.firstColWidth).toBeLessThanOrEqual(110);
    expect(previewMetrics.lastColWidth).toBeGreaterThanOrEqual(220);
    expect(previewMetrics.headingToTableGap).toBeLessThanOrEqual(28);

    // Scroll edge affordances update accurately as the user scrolls horizontally.
    await expect(previewFrame).toHaveAttribute("data-scroll-right", "");
    await expect(previewFrame).not.toHaveAttribute("data-scroll-left", "");

    await previewWideBlock.hover();
    await page.screenshot({
      path: testInfo.outputPath("markdown-table-light-split.png"),
    });

    await previewScroll.evaluate((el) => {
      el.scrollLeft = 220;
    });
    await expect(previewFrame).toHaveAttribute("data-scroll-left", "");

    // Expand dialog renders the full table cleanly.
    await previewWideBlock.hover();
    await previewWideBlock.getByRole("button", { name: "放大表格" }).click();
    const dialog = page.getByRole("dialog");
    await expect(dialog).toBeVisible();
    await expect(dialog.locator(".response-table-preview table")).toBeVisible();
    await page.keyboard.press("Escape");
    await expect(dialog).not.toBeVisible();

    // Capture dark theme screenshot for visual verification.
    await page.evaluate(() => document.documentElement.classList.add("dark"));
    await previewScroll.evaluate((el) => {
      el.scrollLeft = 0;
    });
    await previewWideBlock.hover();
    await page.screenshot({
      path: testInfo.outputPath("markdown-table-dark-split.png"),
    });
  } finally {
    rmSync(hostDir, { recursive: true, force: true });
  }
});

test("Notes TipTap editor gives multi-column Markdown tables readable widths and horizontal scroll", async ({
  page,
}, testInfo) => {
  await page.setViewportSize({ width: 1360, height: 900 });
  await page.goto(context().url);

  const title = "Wide Note Table Fixture";
  const created = await page.request.post("/api/tasks/notes", {
    data: { id: crypto.randomUUID(), title, markdown: WIDE_TABLE },
  });
  expect(created.ok()).toBeTruthy();

  await page.reload();
  await page.getByRole("button", { name: "工作", exact: true }).click();
  await page.getByRole("button", { name: title, exact: true }).click();

  const note = page.getByRole("textbox", { name: "工作笔记", exact: true });
  const table = note.locator("table");
  await expect(table).toBeVisible();

  const noteMetrics = await table.evaluate((el) => {
    const wrapper = el.closest(".tableWrapper") as HTMLElement;
    const ths = Array.from(el.querySelectorAll("tr:first-child th"));
    return {
      wrapperOverflows: wrapper.scrollWidth > wrapper.clientWidth + 2,
      tableWidth: el.getBoundingClientRect().width,
      firstColWidth: ths[0].getBoundingClientRect().width,
      lastColWidth: ths[8].getBoundingClientRect().width,
    };
  });

  expect(noteMetrics.wrapperOverflows).toBe(true);
  expect(noteMetrics.firstColWidth).toBeLessThanOrEqual(110);
  expect(noteMetrics.lastColWidth).toBeGreaterThanOrEqual(220);

  // Typing inside a cell must keep column widths stable instead of jumping mid-edit.
  await table.locator("tr:nth-child(2) td").first().click();
  await page.keyboard.type("0");
  const afterType = await table
    .locator("tr:first-child th")
    .last()
    .evaluate((el) => el.getBoundingClientRect().width);
  expect(Math.abs(afterType - noteMetrics.lastColWidth)).toBeLessThanOrEqual(2);

  await page.screenshot({
    path: testInfo.outputPath("note-table-wide.png"),
  });
});
