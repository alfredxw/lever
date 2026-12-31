import { expect, test, type Page } from "@playwright/test";
import { mkdirSync, readFileSync, realpathSync, writeFileSync } from "node:fs";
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

test("HTML links stay collapsed by default, open quick preview on click, and support explicit inline preview across Markdown blocks", async ({
  page,
}) => {
  const { scope } = context();
  const realScope = realpathSync(scope);
  const variantsDir = join(realScope, "output", "agent-sidebar-variants");
  const gitStatusDir = join(realScope, "output", "git-status-panel");
  const topicToggleDir = join(realScope, "output", "topic-composer-toggle");
  mkdirSync(variantsDir, { recursive: true });
  mkdirSync(gitStatusDir, { recursive: true });
  mkdirSync(topicToggleDir, { recursive: true });
  writeFileSync(
    join(variantsDir, "standalone.html"),
    "<!doctype html><h1>独立原型预览</h1>",
  );
  writeFileSync(
    join(variantsDir, "bold-standalone.html"),
    "<!doctype html><h1>加粗独立原型预览</h1>",
  );
  writeFileSync(
    join(variantsDir, "single-row.html"),
    "<!doctype html><h1>单行视图对比页</h1>",
  );
  writeFileSync(
    join(variantsDir, "nested.html"),
    "<!doctype html><h1>嵌套子项预览</h1>",
  );
  writeFileSync(
    join(variantsDir, "emphasized.html"),
    "<!doctype html><h1>强调链接预览</h1>",
  );
  writeFileSync(
    join(variantsDir, "heading.html"),
    "<!doctype html><h1>标题链接预览</h1>",
  );
  writeFileSync(
    join(variantsDir, "table.html"),
    "<!doctype html><h1>表格链接预览</h1>",
  );
  writeFileSync(
    join(variantsDir, "quote.html"),
    "<!doctype html><h1>引用链接预览</h1>",
  );
  writeFileSync(
    join(gitStatusDir, "index.html"),
    "<!doctype html><h1>Git 状态面板原型</h1>",
  );
  writeFileSync(
    join(topicToggleDir, "index.html"),
    "<!doctype html><h1>单输入框切换原型</h1>",
  );

  await createAgent(page, "原地预览 Agent", scope);
  const replyMarkdown = [
    "专门做了一份聚焦单行视图的深化对比页：",
    "",
    "[standalone.html](output/agent-sidebar-variants/standalone.html)",
    "",
    "**[bold-standalone.html](output/agent-sidebar-variants/bold-standalone.html)**",
    "",
    "- `55dca1c9` — Add HTML prototypes ([git-status-panel/index.html](output/git-status-panel/index.html)、[topic-composer-toggle/index.html](output/topic-composer-toggle/index.html))",
    "- 预览文件：[output/agent-sidebar-variants/single-row.html](output/agent-sidebar-variants/single-row.html)",
    "  - 子说明：保留单行布局细节",
    "  - 子预览：[nested.html](output/agent-sidebar-variants/nested.html)",
    "- 后续列表项",
    "",
    "重点参考：**[强调对照](output/agent-sidebar-variants/emphasized.html)**。",
    "",
    "### 标题入口：[heading.html](output/agent-sidebar-variants/heading.html)",
    "",
    "> 引用入口：[quote.html](output/agent-sidebar-variants/quote.html)",
    "",
    "| 方案 | 文件 |",
    "| --- | --- |",
    "| 表格项 | [table.html](output/agent-sidebar-variants/table.html) |",
    "",
    "末尾总结段落：这份总结位于整条回复的最底部。",
  ].join("\n");

  await page.route(
    "**/api/messages",
    async (route) => {
      const response = await route.fetch({
        postData: {
          ...route.request().postDataJSON(),
          text: replyMarkdown,
        },
      });
      await route.fulfill({ response });
    },
    { times: 1 },
  );

  await send(page, "查看深化对比页");

  const turn = page.locator(".run-content").last();
  const response = turn.locator(".chat-response");
  const trailingParagraph = response.getByText(
    "末尾总结段落：这份总结位于整条回复的最底部。",
  );

  // Nothing auto-expands inline by default in either the prompt or response.
  await expect(turn.locator("iframe")).toHaveCount(0);
  await expect(page.getByRole("dialog")).toHaveCount(0);

  // 0. Standalone and bold-standalone paragraph HTML links render as compact cards.
  const standaloneLink = response.getByRole("link", {
    name: "standalone.html",
    exact: true,
  });
  const boldStandaloneLink = response.getByRole("link", {
    name: "bold-standalone.html",
    exact: true,
  });
  await expect(standaloneLink).toHaveClass(/chat-html-card/);
  await expect(boldStandaloneLink).toHaveClass(/chat-html-card/);
  await expect(standaloneLink).toHaveAttribute("aria-expanded", "false");
  // The named hover group should highlight only this card's expand icon.
  const expandIcon = standaloneLink.locator("svg").last();
  const foreground = await standaloneLink.evaluate((el) => getComputedStyle(el).color);
  await standaloneLink.hover();
  await expect(expandIcon).toHaveCSS("color", foreground);
  await boldStandaloneLink.hover();
  await expect(expandIcon).not.toHaveCSS("color", foreground);
  await expect(boldStandaloneLink.locator("svg").last()).toHaveCSS("color", foreground);

  // Multi-link commit item links stay inline text links, open Quick Preview with disambiguated
  // index.html titles, reload control, and sibling prev/next switching.
  const gitStatusLink = response.getByRole("link", {
    name: "git-status-panel/index.html",
  });
  await expect(gitStatusLink).not.toHaveClass(/chat-html-card/);
  await gitStatusLink.click();
  const dialog = page.getByRole("dialog");
  await expect(dialog).toBeVisible();
  await expect(
    dialog.getByRole("heading", { name: "git-status-panel/index.html" }),
  ).toBeVisible();
  await expect(dialog.getByRole("button", { name: "刷新" })).toBeVisible();
  await expect(dialog.getByText("3 / 10")).toBeVisible();
  await expect(
    dialog
      .frameLocator("iframe")
      .getByRole("heading", { name: "Git 状态面板原型" }),
  ).toBeVisible();
  await dialog.getByRole("button", { name: "下一个预览" }).click();
  await expect(
    dialog.getByRole("heading", { name: "topic-composer-toggle/index.html" }),
  ).toBeVisible();
  await expect(dialog.getByText("4 / 10")).toBeVisible();
  await expect(
    dialog
      .frameLocator("iframe")
      .getByRole("heading", { name: "单输入框切换原型" }),
  ).toBeVisible();
  await dialog.getByRole("heading", {
    name: "topic-composer-toggle/index.html",
  }).focus();
  await page.keyboard.press("ArrowLeft");
  await expect(
    dialog.getByRole("heading", { name: "git-status-panel/index.html" }),
  ).toBeVisible();
  await dialog.press("Escape");
  await expect(dialog).toHaveCount(0);
  await expect(gitStatusLink).toBeFocused();

  // Explicit right-click "在聊天中预览" still works on standalone links and hides the card while expanded.
  const standalonePreview = response.getByRole("region", {
    name: "standalone.html",
    exact: true,
  });
  await standaloneLink.click({ button: "right" });
  await page.getByRole("menuitem", { name: "在聊天中预览" }).click();
  await expect(standalonePreview).toBeVisible();
  await expect(standaloneLink).toHaveCount(0);
  await expect(
    standalonePreview
      .frameLocator("iframe")
      .getByRole("heading", { name: "独立原型预览" }),
  ).toBeVisible();
  await standalonePreview.getByRole("button", { name: "收起预览" }).click();
  await expect(standalonePreview).toHaveCount(0);
  await expect(standaloneLink).toBeVisible();
  await expect(standaloneLink).toBeFocused();
  await expect(standaloneLink).toHaveAttribute("aria-expanded", "false");

  const boldStandalonePreview = response.getByRole("region", {
    name: "bold-standalone.html",
    exact: true,
  });
  await boldStandaloneLink.click({ button: "right" });
  await page.getByRole("menuitem", { name: "在聊天中预览" }).click();
  await expect(boldStandalonePreview).toBeVisible();
  await expect(boldStandaloneLink).toHaveCount(0);
  await expect(
    boldStandalonePreview
      .frameLocator("iframe")
      .getByRole("heading", { name: "加粗独立原型预览" }),
  ).toBeVisible();
  await boldStandalonePreview.getByRole("button", { name: "收起预览" }).click();
  await expect(boldStandalonePreview).toHaveCount(0);
  await expect(boldStandaloneLink).toBeVisible();
  await expect(boldStandaloneLink).toBeFocused();

  // 1. Tight bullet list item expands inside its own <li> and above its nested <ul> when explicitly requested.
  const singleRowLink = response.getByRole("link", {
    name: "output/agent-sidebar-variants/single-row.html",
  });
  await expect(singleRowLink).not.toHaveClass(/chat-html-card/);
  await singleRowLink.click({ button: "right" });
  await page.getByRole("menuitem", { name: "在聊天中预览" }).click();
  await expect(singleRowLink).toHaveAttribute("aria-expanded", "true");

  const singleRowPreviewId = await singleRowLink.getAttribute("aria-controls");
  expect(singleRowPreviewId).toBeTruthy();
  const singleRowPreview = response.locator(`[id="${singleRowPreviewId}"]`);
  await singleRowPreview.scrollIntoViewIfNeeded();
  await expect(
    singleRowPreview
      .frameLocator("iframe")
      .getByRole("heading", { name: "单行视图对比页" }),
  ).toBeVisible();

  const listPlacement = await singleRowPreview.evaluate((preview) => {
    const li = preview.closest("li");
    const nestedList = li?.querySelector("ul");
    const nextItem = li?.nextElementSibling;
    return {
      insideLi: Boolean(li),
      beforeNestedList: Boolean(
        nestedList &&
          preview.compareDocumentPosition(nestedList) &
            Node.DOCUMENT_POSITION_FOLLOWING,
      ),
      beforeNextItem: Boolean(
        nextItem &&
          preview.compareDocumentPosition(nextItem) &
            Node.DOCUMENT_POSITION_FOLLOWING,
      ),
    };
  });
  expect(listPlacement).toEqual({
    insideLi: true,
    beforeNestedList: true,
    beforeNextItem: true,
  });

  // 2. Nested list item owns its own independent inline preview inside the nested <li>.
  const nestedLink = response.getByRole("link", { name: "nested.html" });
  await nestedLink.click({ button: "right" });
  await page.getByRole("menuitem", { name: "在聊天中预览" }).click();
  await expect(nestedLink).toHaveAttribute("aria-expanded", "true");
  const nestedPreviewId = await nestedLink.getAttribute("aria-controls");
  expect(nestedPreviewId).toBeTruthy();
  expect(nestedPreviewId).not.toBe(singleRowPreviewId);
  const nestedPreview = response.locator(`[id="${nestedPreviewId}"]`);
  await nestedPreview.scrollIntoViewIfNeeded();
  await expect(
    nestedPreview
      .frameLocator("iframe")
      .getByRole("heading", { name: "嵌套子项预览" }),
  ).toBeVisible();
  expect(
    await nestedPreview.evaluate((preview) => {
      const innerLi = preview.closest("li");
      const outerLi = innerLi?.parentElement?.closest("li");
      return Boolean(innerLi && outerLi);
    }),
  ).toBe(true);

  await singleRowPreview.getByRole("button", { name: "收起预览" }).click();
  await expect(singleRowLink).toBeFocused();
  await expect(singleRowPreview).toHaveCount(0);
  await nestedPreview.getByRole("button", { name: "收起预览" }).click();
  await expect(nestedLink).toBeFocused();
  await expect(nestedPreview).toHaveCount(0);

  // 3. Link inside <strong> within <p> expands right below that <p>, above the heading.
  const emphasizedLink = response.getByRole("link", { name: "强调对照" });
  await expect(emphasizedLink).not.toHaveClass(/chat-html-card/);
  await emphasizedLink.click({ button: "right" });
  await page.getByRole("menuitem", { name: "在聊天中预览" }).click();
  await expect(emphasizedLink).toHaveAttribute("aria-expanded", "true");
  const emphasizedPreviewId =
    await emphasizedLink.getAttribute("aria-controls");
  const emphasizedPreview = response.locator(`[id="${emphasizedPreviewId}"]`);
  await emphasizedPreview.scrollIntoViewIfNeeded();
  await expect(
    emphasizedPreview
      .frameLocator("iframe")
      .getByRole("heading", { name: "强调链接预览" }),
  ).toBeVisible();
  expect(
    await emphasizedPreview.evaluate((preview) => {
      const prev = preview.previousElementSibling;
      const next = preview.nextElementSibling;
      return prev?.tagName === "P" && next?.tagName === "H3";
    }),
  ).toBe(true);
  await emphasizedPreview.getByRole("button", { name: "收起预览" }).click();
  await expect(emphasizedPreview).toHaveCount(0);

  // 4. Link inside heading expands right below the <h3>, above the blockquote.
  const headingLink = response.getByRole("link", { name: "heading.html" });
  await headingLink.click({ button: "right" });
  await page.getByRole("menuitem", { name: "在聊天中预览" }).click();
  await expect(headingLink).toHaveAttribute("aria-expanded", "true");
  const headingPreviewId = await headingLink.getAttribute("aria-controls");
  const headingPreview = response.locator(`[id="${headingPreviewId}"]`);
  await headingPreview.scrollIntoViewIfNeeded();
  await expect(
    headingPreview
      .frameLocator("iframe")
      .getByRole("heading", { name: "标题链接预览" }),
  ).toBeVisible();
  expect(
    await headingPreview.evaluate((preview) => {
      const prev = preview.previousElementSibling;
      const next = preview.nextElementSibling;
      return prev?.tagName === "H3" && next?.tagName === "BLOCKQUOTE";
    }),
  ).toBe(true);
  await headingPreview.getByRole("button", { name: "收起预览" }).click();
  await expect(headingPreview).toHaveCount(0);

  // 5. Link inside blockquote expands in place without inheriting italic header text.
  const quoteLink = response.getByRole("link", { name: "quote.html" });
  await quoteLink.click({ button: "right" });
  await page.getByRole("menuitem", { name: "在聊天中预览" }).click();
  await expect(quoteLink).toHaveAttribute("aria-expanded", "true");
  const quotePreviewId = await quoteLink.getAttribute("aria-controls");
  const quotePreview = response.locator(`[id="${quotePreviewId}"]`);
  await quotePreview.scrollIntoViewIfNeeded();
  await expect(
    quotePreview
      .frameLocator("iframe")
      .getByRole("heading", { name: "引用链接预览" }),
  ).toBeVisible();
  expect(
    await quotePreview.evaluate((preview) => ({
      insideBlockquote: Boolean(preview.closest("blockquote")),
      fontStyle: getComputedStyle(preview).fontStyle,
    })),
  ).toEqual({
    insideBlockquote: true,
    fontStyle: "normal",
  });
  await quotePreview.getByRole("button", { name: "收起预览" }).click();
  await expect(quotePreview).toHaveCount(0);

  // 6. Link inside table expands right below the table, above the trailing paragraph.
  const tableLink = response.getByRole("link", { name: "table.html" });
  await tableLink.click({ button: "right" });
  await page.getByRole("menuitem", { name: "在聊天中预览" }).click();
  await expect(tableLink).toHaveAttribute("aria-expanded", "true");
  const tablePreviewId = await tableLink.getAttribute("aria-controls");
  const tablePreview = response.locator(`[id="${tablePreviewId}"]`);
  await tablePreview.scrollIntoViewIfNeeded();
  await expect(
    tablePreview
      .frameLocator("iframe")
      .getByRole("heading", { name: "表格链接预览" }),
  ).toBeVisible();
  const tablePlacement = await Promise.all([
    tablePreview.evaluate((preview) =>
      Boolean(
        preview.previousElementSibling?.classList.contains(
          "response-table-block",
        ),
      ),
    ),
    tablePreview.boundingBox(),
    trailingParagraph.boundingBox(),
  ]);
  expect(tablePlacement[0]).toBe(true);
  expect(tablePlacement[1]!.y + tablePlacement[1]!.height).toBeLessThanOrEqual(
    tablePlacement[2]!.y + 2,
  );
  await tablePreview.getByRole("button", { name: "收起预览" }).click();
  await expect(tablePreview).toHaveCount(0);

  // 7. User prompt bullet list also stays collapsed by default and supports explicit inline preview.
  const userPrompt = turn.locator(".user-message");
  const userLink = userPrompt.getByRole("link", {
    name: "output/agent-sidebar-variants/single-row.html",
  });
  await expect(userLink).toHaveAttribute("aria-expanded", "false");
  await userLink.click({ button: "right" });
  await page.getByRole("menuitem", { name: "在聊天中预览" }).click();
  await expect(userLink).toHaveAttribute("aria-expanded", "true");
  const userPreviewId = await userLink.getAttribute("aria-controls");
  const userPreview = userPrompt.locator(`[id="${userPreviewId}"]`);
  await userPreview.scrollIntoViewIfNeeded();
  await expect(
    userPreview
      .frameLocator("iframe")
      .getByRole("heading", { name: "单行视图对比页" }),
  ).toBeVisible();
  expect(
    await userPreview.evaluate((preview) => {
      const li = preview.closest("li");
      const nestedList = li?.querySelector("ul");
      const nextItem = li?.nextElementSibling;
      return Boolean(
        li &&
          nestedList &&
          preview.compareDocumentPosition(nestedList) &
            Node.DOCUMENT_POSITION_FOLLOWING &&
          nextItem &&
          preview.compareDocumentPosition(nextItem) &
            Node.DOCUMENT_POSITION_FOLLOWING,
      );
    }),
  ).toBe(true);
});

test("relative HTML links switch options cleanly including the active option without 404", async ({
  page,
}) => {
  const { scope } = context();
  const realScope = realpathSync(scope);
  const protoDir = join(realScope, "docs", "mockups", "agent-profile");
  mkdirSync(protoDir, { recursive: true });
  const nav = [
    `<a href="option-1-linear-sheet.html">方案一 · 单栏清单流</a>`,
    `<a href="option-2-layered-blueprint.html">方案二 · 双栏所有权蓝图</a>`,
    `<a href="./option-3-workbench-tabs.html#tab=2">方案三 · 分页工作台</a>`,
  ].join("");
  writeFileSync(
    join(protoDir, "option-1-linear-sheet.html"),
    `<!doctype html><html><body><nav>${nav}</nav><h1>方案一内容</h1></body></html>`,
  );
  writeFileSync(
    join(protoDir, "option-2-layered-blueprint.html"),
    `<!doctype html><html><body><nav>${nav}</nav><h1>方案二内容</h1></body></html>`,
  );
  writeFileSync(
    join(protoDir, "option-3-workbench-tabs.html"),
    `<!doctype html><html><body><nav>${nav}</nav><h1>方案三内容</h1><div id="tab=2">分区二</div></body></html>`,
  );

  await createAgent(page, "原型切换 Agent", scope);
  const replyMarkdown =
    "[option-1-linear-sheet.html](docs/mockups/agent-profile/option-1-linear-sheet.html)";
  await page.route(
    "**/api/messages",
    async (route) => {
      const response = await route.fetch({
        postData: {
          ...route.request().postDataJSON(),
          text: replyMarkdown,
        },
      });
      await route.fulfill({ response });
    },
    { times: 1 },
  );

  await send(page, "查看原型方案");

  const response = page.locator(".run-content").last().locator(".chat-response");
  const optionLink = response.getByRole("link", {
    name: "option-1-linear-sheet.html",
    exact: true,
  });
  await expect(optionLink).toBeVisible();
  await expect(optionLink).toHaveClass(/chat-html-card/);
  await expect(response.locator("iframe")).toHaveCount(0);

  // Explicit inline preview via context menu supports switching options cleanly.
  await optionLink.click({ button: "right" });
  await page.getByRole("menuitem", { name: "在聊天中预览" }).click();
  const inlineRegion = response.getByRole("region", {
    name: "option-1-linear-sheet.html",
    exact: true,
  });
  await expect(inlineRegion).toBeVisible();
  const inlineFrame = inlineRegion.frameLocator("iframe");
  await expect(
    inlineFrame.getByRole("heading", { name: "方案一内容" }),
  ).toBeVisible();

  // Clicking the current option reloads cleanly without 404.
  await inlineFrame
    .getByRole("link", { name: "方案一 · 单栏清单流" })
    .click();
  await expect(
    inlineFrame.getByRole("heading", { name: "方案一内容" }),
  ).toBeVisible();

  // Clicking another option switches content and updates the inline preview title.
  await inlineFrame
    .getByRole("link", { name: "方案二 · 双栏所有权蓝图" })
    .click();
  const switchedInline = response.getByRole("region", {
    name: "option-2-layered-blueprint.html",
    exact: true,
  });
  await expect(switchedInline).toBeVisible();
  await expect(
    switchedInline
      .frameLocator("iframe")
      .getByRole("heading", { name: "方案二内容" }),
  ).toBeVisible();

  // Opening Quick Preview inherits the active option and supports switching & self-click.
  await switchedInline.getByRole("button", { name: "快速预览" }).click();
  const dialog = page.getByRole("dialog");
  await expect(
    dialog.getByRole("heading", { name: "option-2-layered-blueprint.html" }),
  ).toBeVisible();
  const dialogFrame = dialog.frameLocator("iframe");
  await expect(
    dialogFrame.getByRole("heading", { name: "方案二内容" }),
  ).toBeVisible();

  await dialogFrame
    .getByRole("link", { name: "方案二 · 双栏所有权蓝图" })
    .click();
  await expect(
    dialogFrame.getByRole("heading", { name: "方案二内容" }),
  ).toBeVisible();

  await dialogFrame
    .getByRole("link", { name: "方案三 · 分页工作台" })
    .click();
  await expect(
    dialog.getByRole("heading", { name: "option-3-workbench-tabs.html" }),
  ).toBeVisible();
  await expect(
    dialogFrame.getByRole("heading", { name: "方案三内容" }),
  ).toBeVisible();
  await expect(dialog.locator("iframe")).toHaveAttribute("src", /#tab=2$/);
  await dialog.locator('[data-slot="dialog-close"]').click();
  await expect(dialog).not.toBeVisible();

  // Opening in a side tab switches content and updates the side tab title.
  await switchedInline.getByRole("button", { name: "在网页标签中打开" }).click();
  const sideTab = page.getByRole("tab", {
    name: "option-2-layered-blueprint.html",
  });
  await expect(sideTab).toBeVisible();
  const sideRegion = page
    .getByRole("tabpanel", { name: "option-2-layered-blueprint.html" })
    .getByRole("region", { name: "option-2-layered-blueprint.html", exact: true });
  await sideRegion
    .frameLocator("iframe")
    .getByRole("link", { name: "方案三 · 分页工作台" })
    .click();
  await expect(
    page.getByRole("tab", { name: "option-3-workbench-tabs.html" }),
  ).toBeVisible();
  await expect(
    page
      .getByRole("tabpanel", { name: "option-3-workbench-tabs.html" })
      .frameLocator("iframe")
      .getByRole("heading", { name: "方案三内容" }),
  ).toBeVisible();

  // Standalone /view/* route also updates URL/title and navigates cleanly.
  const frameSrc = await switchedInline.locator("iframe").getAttribute("src");
  expect(frameSrc).toBeTruthy();
  await page.goto(frameSrc!.replace(/^\/api\//, "/view/"));
  await expect(page).toHaveTitle("option-2-layered-blueprint.html");
  const standaloneFrame = page.frameLocator("iframe");
  await standaloneFrame
    .getByRole("link", { name: "方案一 · 单栏清单流" })
    .click();
  await expect(page).toHaveTitle("option-1-linear-sheet.html");
  await expect(page).toHaveURL(/option-1-linear-sheet\.html/);
  await expect(
    standaloneFrame.getByRole("heading", { name: "方案一内容" }),
  ).toBeVisible();
});

test("nested relative HTML iframes render statically, switch dynamically, nest cleanly, and open target=_blank in a tab", async ({
  page,
}) => {
  const { scope } = context();
  const realScope = realpathSync(scope);
  const protoDir = join(realScope, "docs", "mockups", "nested-demo");
  const subDir = join(protoDir, "sub");
  mkdirSync(subDir, { recursive: true });

  writeFileSync(
    join(protoDir, "option-a.html"),
    `<!doctype html><html><body>
      <h1 id="title">方案 A 初始</h1>
      <button id="bump" type="button" onclick="document.getElementById('title').textContent='方案 A 已交互'">交互</button>
      <a href="sub/option-c.html#sec-2">进入子页 C</a>
    </body></html>`,
  );
  writeFileSync(
    join(protoDir, "option-b.html"),
    `<!doctype html><html><body>
      <h1>方案 B 卡片视图</h1>
      <a href="option-a.html" target="_top">顶层切到方案 A</a>
    </body></html>`,
  );
  writeFileSync(
    join(subDir, "option-c.html"),
    `<!doctype html><html><body>
      <h1>方案 C 嵌套容器</h1>
      <iframe id="inner" src="detail.html" title="细节"></iframe>
      <div id="sec-2" style="margin-top:900px">定位区块</div>
    </body></html>`,
  );
  writeFileSync(
    join(subDir, "detail.html"),
    `<!doctype html><html><body><h2>二级嵌套详情</h2></body></html>`,
  );
  writeFileSync(
    join(protoDir, "cycle.html"),
    `<!doctype html><html><body><p>循环页</p><iframe src="cycle.html"></iframe></body></html>`,
  );
  writeFileSync(
    join(protoDir, "index.html"),
    `<!doctype html><html><body>
      <h1>总览页</h1>
      <button id="tab-a" type="button" onclick="load('option-a.html')">方案 A</button>
      <button id="tab-b" type="button" onclick="load('option-b.html')">方案 B</button>
      <button id="tab-missing" type="button" onclick="load('missing.html')">缺失页</button>
      <button id="tab-cycle" type="button" onclick="load('cycle.html')">循环页</button>
      <a href="option-a.html" target="previewFrame">命名目标回 A</a>
      <a id="open-current" href="option-a.html" target="_blank">在新标签页打开</a>
      <iframe id="frame" name="previewFrame" src="option-a.html" title="原型预览"></iframe>
      <script>
        function load(src) {
          document.getElementById("frame").src = src;
          document.getElementById("open-current").href = src;
        }
      </script>
    </body></html>`,
  );

  const consoleErrors: string[] = [];
  page.on("console", (msg) => {
    if (msg.type() === "error") consoleErrors.push(msg.text());
  });

  await createAgent(page, "嵌套预览 Agent", scope);
  const replyMarkdown = "[nested-demo/index.html](docs/mockups/nested-demo/index.html)";
  await page.route(
    "**/api/messages",
    async (route) => {
      const response = await route.fetch({
        postData: {
          ...route.request().postDataJSON(),
          text: replyMarkdown,
        },
      });
      await route.fulfill({ response });
    },
    { times: 1 },
  );

  await send(page, "查看嵌套原型");
  const indexLink = page
    .locator(".run-content")
    .last()
    .locator(".chat-response")
    .getByRole("link", { name: "nested-demo/index.html", exact: true });
  await indexLink.click();

  const dialog = page.getByRole("dialog");
  await expect(dialog).toBeVisible();
  const outer = dialog.frameLocator("iframe");
  const child = outer.frameLocator("#frame");

  // 1. Static nested iframe loads and stays interactive inside the sandbox.
  await expect(child.getByRole("heading", { name: "方案 A 初始" })).toBeVisible();
  await child.getByRole("button", { name: "交互" }).click();
  await expect(child.getByRole("heading", { name: "方案 A 已交互" })).toBeVisible();

  // 2. Link inside child iframe navigates within that child iframe, including multi-level nesting.
  await child.getByRole("link", { name: "进入子页 C" }).click();
  await expect(
    dialog.getByRole("heading", { name: "nested-demo/index.html" }),
  ).toBeVisible();
  await expect(
    child.getByRole("heading", { name: "方案 C 嵌套容器" }),
  ).toBeVisible();
  await expect(
    child.frameLocator("#inner").getByRole("heading", { name: "二级嵌套详情" }),
  ).toBeVisible();

  // 3. Named link target="previewFrame" updates the named iframe.
  await outer.getByRole("link", { name: "命名目标回 A" }).click();
  await expect(child.getByRole("heading", { name: "方案 A 初始" })).toBeVisible();

  // 4. Dynamic JS frame.src & open-current.href assignment switches preview cleanly.
  await outer.getByRole("button", { name: "方案 B" }).click();
  await expect(
    child.getByRole("heading", { name: "方案 B 卡片视图" }),
  ).toBeVisible();

  // 5. Missing frame shows graceful fallback; cyclic frame does not hang the browser.
  await outer.getByRole("button", { name: "缺失页" }).click();
  await expect(child.getByRole("alert")).toBeVisible();

  await outer.getByRole("button", { name: "循环页" }).click();
  await expect(child.getByText("循环页")).toBeVisible();

  // 6. Dynamic target="_blank" link opens the currently selected option in a workspace tab.
  await outer.getByRole("button", { name: "方案 B" }).click();
  await expect(
    child.getByRole("heading", { name: "方案 B 卡片视图" }),
  ).toBeVisible();
  expect(
    consoleErrors.filter((line) => line.includes("Content Security Policy")),
  ).toEqual([]);
  await outer.getByRole("link", { name: "在新标签页打开" }).click();
  await expect(dialog).toHaveCount(0);
  await expect(
    page.getByRole("tab", { name: "option-b.html" }),
  ).toBeVisible();
  await expect(
    page
      .getByRole("tabpanel", { name: "option-b.html" })
      .frameLocator("iframe")
      .getByRole("heading", { name: "方案 B 卡片视图" }),
  ).toBeVisible();
});

test("multi-file HTML prototypes load external relative CSS/JS, support localStorage, and navigate JS-rendered links like a browser", async ({
  page,
}) => {
  const { scope } = context();
  const realScope = realpathSync(scope);
  const protoDir = join(realScope, "prototypes", "multi-file-demo");
  mkdirSync(protoDir, { recursive: true });

  writeFileSync(
    join(protoDir, "shared.css"),
    `:root { --brand: rgb(22, 163, 74); }
     body { margin: 0; font-family: sans-serif; }
     .banner { color: var(--brand); font-weight: 700; }`,
  );
  writeFileSync(
    join(protoDir, "shared.js"),
    `window.DemoProto = {
       mount(active, heading) {
         const saved = localStorage.getItem("demo_proto_mode") || "default";
         document.getElementById("nav").innerHTML =
           '<a href="./index.html">总览</a>' +
           '<a href="./option-a.html">方案 A</a>';
         document.getElementById("app").innerHTML =
           '<h1 class="banner">' + heading + '</h1>' +
           '<p id="mode">mode:' + saved + '</p>' +
           '<button id="toggle-mode" type="button">切换模式</button>';
         document.getElementById("toggle-mode").addEventListener("click", () => {
           localStorage.setItem("demo_proto_mode", "dark");
           document.getElementById("mode").textContent = "mode:dark";
         });
       },
     };`,
  );
  writeFileSync(
    join(protoDir, "index.html"),
    `<!doctype html><html><head><link rel="stylesheet" href="./shared.css"></head>
     <body><nav id="nav"></nav><main id="app"></main>
     <script src="./shared.js"></script>
     <script>window.DemoProto.mount("index", "对比总览页面");</script></body></html>`,
  );
  writeFileSync(
    join(protoDir, "option-a.html"),
    `<!doctype html><html><head><link rel="stylesheet" href="./shared.css"></head>
     <body><nav id="nav"></nav><main id="app"></main>
     <script src="./shared.js"></script>
     <script>window.DemoProto.mount("a", "方案 A 交互原型");</script></body></html>`,
  );

  const pageErrors: string[] = [];
  const consoleErrors: string[] = [];
  page.on("pageerror", (err) => pageErrors.push(err.message));
  page.on("console", (msg) => {
    if (msg.type() === "error") consoleErrors.push(msg.text());
  });

  await createAgent(page, "多文件原型 Agent", scope);
  const replyMarkdown = [
    "- 对比总览入口：[index.html](prototypes/multi-file-demo/index.html)",
    "- 方案 A：[option-a.html](prototypes/multi-file-demo/option-a.html)",
  ].join("\n");
  await page.route(
    "**/api/messages",
    async (route) => {
      const response = await route.fetch({
        postData: {
          ...route.request().postDataJSON(),
          text: replyMarkdown,
        },
      });
      await route.fulfill({ response });
    },
    { times: 1 },
  );

  await send(page, "查看多文件原型");
  const response = page.locator(".run-content").last().locator(".chat-response");
  await response.getByRole("link", { name: "index.html", exact: true }).click();

  const dialog = page.getByRole("dialog");
  await expect(dialog).toBeVisible();
  const frame = dialog.frameLocator("iframe");

  // External shared.js rendered #app and shared.css applied CSS custom properties.
  const heading = frame.getByRole("heading", { name: "对比总览页面" });
  await expect(heading).toBeVisible();
  await expect(heading).toHaveCSS("color", "rgb(22, 163, 74)");

  // localStorage works natively and persists across navigation to sibling HTML pages.
  await frame.getByRole("button", { name: "切换模式" }).click();
  await expect(frame.locator("#mode")).toHaveText("mode:dark");

  // JS-rendered relative HTML link switches cleanly and updates the dialog title.
  await frame.getByRole("link", { name: "方案 A" }).click();
  await expect(
    dialog.getByRole("heading", { name: "option-a.html" }),
  ).toBeVisible();
  await expect(
    frame.getByRole("heading", { name: "方案 A 交互原型" }),
  ).toBeVisible();
  await expect(frame.locator("#mode")).toHaveText("mode:dark");

  // Switching back via JS-rendered link inside option-a.html works too.
  await frame.getByRole("link", { name: "总览" }).click();
  await expect(
    dialog.getByRole("heading", { name: "multi-file-demo/index.html" }),
  ).toBeVisible();
  await expect(
    frame.getByRole("heading", { name: "对比总览页面" }),
  ).toBeVisible();

  expect(pageErrors).toEqual([]);
  expect(consoleErrors).toEqual([]);
});

test("HTML preview runs on an isolated origin and cannot reach Lever DOM, APIs, or terminal", async ({
  page,
}) => {
  const { scope } = context();
  const realScope = realpathSync(scope);
  const probeDir = join(realScope, "prototypes", "isolation-probe");
  mkdirSync(probeDir, { recursive: true });
  writeFileSync(
    join(probeDir, "probe.html"),
    `<!doctype html><html><body><h1>Isolation Probe</h1></body></html>`,
  );

  await createAgent(page, "隔离探测 Agent", scope);
  await page.getByRole("button", { name: "隔离探测 Agent", exact: true }).click();
  const replyMarkdown = "[probe.html](prototypes/isolation-probe/probe.html)";
  await page.route(
    "**/api/messages",
    async (route) => {
      const response = await route.fetch({
        postData: {
          ...route.request().postDataJSON(),
          text: replyMarkdown,
        },
      });
      await route.fulfill({ response });
    },
    { times: 1 },
  );

  await send(page, "打开隔离探测页");
  const response = page.locator(".run-content").last().locator(".chat-response");
  await response.getByRole("link", { name: "probe.html", exact: true }).click();

  const dialog = page.getByRole("dialog");
  await expect(dialog).toBeVisible();
  const iframeLocator = dialog.locator("iframe");
  await expect(
    dialog.frameLocator("iframe").getByRole("heading", { name: "Isolation Probe" }),
  ).toBeVisible();

  const mainURL = new URL(page.url());
  const overview = await page.request.get("/api/overview").then((r) => r.json());
  const targetAgentId: string = overview.agents[0]?.id ?? "missing";

  const frameHandle = await iframeLocator.elementHandle();
  const contentFrame = await frameHandle!.contentFrame();
  expect(contentFrame).toBeTruthy();

  const probe = await contentFrame!.evaluate(
    async ({ mainOrigin, mainHost, agentId }) => {
      const previewOrigin = location.origin;
      const previewPath = location.pathname;

      localStorage.setItem("lever-isolation-test", "ok");
      const storageWorks = localStorage.getItem("lever-isolation-test") === "ok";

      let parentBlocked = false;
      try {
        void window.parent.document.title;
      } catch {
        parentBlocked = true;
      }

      let apiBlocked = false;
      try {
        const res = await fetch(`${mainOrigin}/api/overview`, {
          credentials: "include",
        });
        apiBlocked = !res.ok;
      } catch {
        apiBlocked = true;
      }

      const terminalBlocked = await new Promise<boolean>((resolve) => {
        const ws = new WebSocket(
          `ws://${mainHost}/api/agents/${encodeURIComponent(agentId)}/terminal`,
        );
        const timer = setTimeout(() => {
          ws.close();
          resolve(true);
        }, 2500);
        ws.onopen = () => {
          clearTimeout(timer);
          ws.close();
          resolve(false);
        };
        ws.onerror = () => {
          clearTimeout(timer);
          resolve(true);
        };
        ws.onclose = () => {
          clearTimeout(timer);
          resolve(true);
        };
      });

      return {
        previewOrigin,
        previewPath,
        storageWorks,
        parentBlocked,
        apiBlocked,
        terminalBlocked,
      };
    },
    {
      mainOrigin: mainURL.origin,
      mainHost: mainURL.host,
      agentId: targetAgentId,
    },
  );

  expect(probe.previewOrigin).not.toBe(mainURL.origin);
  expect(probe.previewPath.startsWith("/p/")).toBe(true);
  expect(probe.storageWorks).toBe(true);
  expect(probe.parentBlocked).toBe(true);
  expect(probe.apiBlocked).toBe(true);
  expect(probe.terminalBlocked).toBe(true);
});
