import { expect, test, type Page } from "@playwright/test";
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

function context() {
  return JSON.parse(
    readFileSync(
      process.env.LEVER_TEST_CONTEXT ?? "../output/e2e/context.json",
      "utf8",
    ),
  ) as {
    url: string;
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

test("supports Markdown inline comments, selection mark-remove, cross-file summary, stale detection, and composer submission", async ({
  page,
}) => {
  const temp = mkdtempSync(join(tmpdir(), "lever-doc-review-"));
  const workspace = join(temp, "docs-repo");
  try {
    mkdirSync(join(workspace, "docs"), { recursive: true });
    writeFileSync(
      join(workspace, "PLAN.md"),
      [
        "# 插件市场与安全更新方案",
        "",
        "## 1. 索引缓存策略",
        "",
        "索引默认在启动后异步刷新，并在本地缓存 15 分钟以减少匿名限流触发。",
        "",
        "## 2. 权限声明",
        "",
        "- 安装前强制展示权限增量。",
        "- 默认开启静默后台自动升级所有本地可执行插件。",
        "",
      ].join("\n"),
    );
    writeFileSync(
      join(workspace, "docs", "notes.md"),
      [
        "# 接口约定",
        "",
        "所有接口默认返回 UTF-8 编码的 JSON 响应。",
        "",
      ].join("\n"),
    );

    await createAgent(page, "文档批注测试", workspace);
    await page.getByRole("button", { name: "文档批注测试", exact: true }).click();
    await expect(
      page.getByRole("heading", { name: "和 文档批注测试 开始协作" }),
    ).toBeVisible();

    // Open Files tab and select PLAN.md
    await page.getByRole("button", { name: "文件", exact: true }).first().click();
    const tree = page.locator(".file-sidebar");
    const planItem = tree.getByRole("treeitem", { name: "PLAN.md", exact: true });
    await expect(planItem).toBeVisible();
    await planItem.click();

    const markdown = page.locator("article.file-markdown");
    await expect(markdown).toContainText("插件市场与安全更新方案");

    // 1. Hover paragraph and click '+' gutter button to add an inline comment
    const cacheBlock = markdown
      .locator(".doc-review-block")
      .filter({ hasText: "本地缓存 15 分钟" });
    await expect(cacheBlock).toBeVisible();
    await cacheBlock.hover();
    const gutterBtn = cacheBlock.locator(".doc-review-gutter-btn");
    // Unobtrusive hover: block background stays transparent and trigger uses plain '+' icon
    await expect
      .poll(() =>
        gutterBtn.evaluate((el) => Number(getComputedStyle(el).opacity)),
      )
      .toBeCloseTo(0.6, 2);
    const hoverState = await cacheBlock.evaluate((el) => {
      const btn = el.querySelector<HTMLButtonElement>(".doc-review-gutter-btn");
      const svg = btn?.querySelector("svg");
      return {
        blockBg: getComputedStyle(el).backgroundColor,
        svgClass: svg?.getAttribute("class") ?? "",
      };
    });
    expect(hoverState.blockBg).toBe("rgba(0, 0, 0, 0)");
    expect(hoverState.svgClass).toContain("lucide-plus");

    await gutterBtn.hover();
    await expect
      .poll(() =>
        gutterBtn.evaluate((el) => Number(getComputedStyle(el).opacity)),
      )
      .toBe(1);
    await gutterBtn.click();

    const editor = cacheBlock.locator(".diff-annotation-editor textarea");
    await expect(editor).toBeVisible();
    await expect(editor).toBeFocused();
    // Block-level comment omits raw markdown quote and avoids tinted outer box / left rail
    await expect(cacheBlock.locator(".doc-annotation-quote")).toHaveCount(0);
    const composingBlockStyle = await cacheBlock.evaluate((el) => {
      const s = getComputedStyle(el);
      return {
        bg: s.backgroundColor,
        borderLeftWidth: s.borderLeftWidth,
      };
    });
    expect(composingBlockStyle.bg).toBe("rgba(0, 0, 0, 0)");
    expect(composingBlockStyle.borderLeftWidth).toBe("0px");
    await editor.fill("手动点击检查更新时应明确说明会绕过 15 分钟缓存");
    await editor.press("ControlOrMeta+Enter");
    await expect(editor).toHaveCount(0);
    await expect(cacheBlock.locator(".doc-annotation-quote")).toHaveCount(0);
    await expect(cacheBlock.locator(".diff-annotation-body")).toHaveText(
      "手动点击检查更新时应明确说明会绕过 15 分钟缓存",
    );

    // 2. Select text inside list item to trigger floating selection toolbar -> 1-click "标记删除"
    const silentLi = markdown
      .locator("li.doc-review-block")
      .filter({ hasText: "静默后台自动升级" });
    await expect(silentLi).toBeVisible();
    await silentLi.evaluate((el) => {
      const walker = document.createTreeWalker(el, NodeFilter.SHOW_TEXT);
      let node = walker.nextNode();
      while (node) {
        const text = node.nodeValue ?? "";
        const idx = text.indexOf("静默后台自动升级");
        if (idx >= 0) {
          const range = document.createRange();
          range.setStart(node, idx);
          range.setEnd(node, idx + "静默后台自动升级".length);
          const sel = window.getSelection();
          sel?.removeAllRanges();
          sel?.addRange(range);
          break;
        }
        node = walker.nextNode();
      }
    });
    await silentLi.dispatchEvent("mouseup");
    const selectionToolbar = page.locator(".doc-selection-toolbar");
    await expect(selectionToolbar).toBeVisible();
    await expect(
      selectionToolbar
        .getByRole("button", { name: "添加批注", exact: true })
        .locator("svg"),
    ).toHaveClass(/lucide-plus/);
    await selectionToolbar
      .getByRole("button", { name: "标记删除", exact: true })
      .click();
    await expect(silentLi.locator(".doc-review-badge-remove")).toHaveText("删除");
    await expect(silentLi.locator(".doc-annotation-quote")).toHaveText(
      "静默后台自动升级",
    );

    // 3. Switch to docs/notes.md and add a 3rd comment (cross-file review accumulation)
    await tree.getByRole("treeitem", { name: "docs", exact: true }).click();
    const notesItem = tree.getByRole("treeitem", {
      name: "notes.md",
      exact: true,
    });
    await expect(notesItem).toBeVisible();
    await notesItem.click();
    await expect(markdown).toContainText("所有接口默认返回 UTF-8");
    const notesBlock = markdown
      .locator(".doc-review-block")
      .filter({ hasText: "UTF-8 编码" });
    await notesBlock.hover();
    await notesBlock.locator(".doc-review-gutter-btn").click();
    const notesEditor = notesBlock.locator(".diff-annotation-editor textarea");
    await notesEditor.fill("补充说明错误响应的统一字段结构");
    await notesEditor.press("ControlOrMeta+Enter");

    const submitBtn = page.getByRole("button", {
      name: "提交审阅 (3)",
      exact: true,
    });
    await expect(submitBtn).toBeVisible();

    // Verify no focus ring/glow on submit button
    await submitBtn.focus();
    const focusStyle = await submitBtn.evaluate((el) => {
      const s = getComputedStyle(el);
      return { outlineStyle: s.outlineStyle, boxShadow: s.boxShadow };
    });
    expect(focusStyle.outlineStyle).toBe("none");
    expect(focusStyle.boxShadow).toBe("none");

    // 4. Open summary popover, verify cross-file grouping, jump back to PLAN.md
    await page
      .getByRole("button", { name: "3 条文档批注", exact: true })
      .click();
    const popover = page.locator(".diff-review-popover");
    await expect(popover).toBeVisible();
    await expect(popover).toContainText("PLAN.md");
    await expect(popover).toContainText("docs/notes.md");
    await popover
      .getByRole("button", { name: /手动点击检查更新/ })
      .click();
    await expect(markdown).toContainText("插件市场与安全更新方案");

    // Capture Light & Dark visual verification screenshots
    await page.screenshot({ path: "../output/e2e/doc-review-light.png" });
    await page.evaluate(() => document.documentElement.classList.add("dark"));
    await page.screenshot({ path: "../output/e2e/doc-review-dark.png" });
    await page.evaluate(() =>
      document.documentElement.classList.remove("dark"),
    );

    // 5. Modify PLAN.md on disk and refresh -> stale comment gets flagged as "已变更"
    writeFileSync(
      join(workspace, "PLAN.md"),
      [
        "# 插件市场与安全更新方案",
        "",
        "## 1. 索引缓存策略",
        "",
        "索引改为按需即时拉取，不再启用本地 15 分钟缓存。",
        "",
        "## 2. 权限声明",
        "",
        "- 安装前强制展示权限增量。",
        "- 默认开启静默后台自动升级所有本地可执行插件。",
        "",
      ].join("\n"),
    );
    await page.getByRole("button", { name: "文件操作", exact: true }).click();
    await page.getByRole("menuitem", { name: "刷新文件", exact: true }).click();
    await page
      .getByRole("button", { name: "3 条文档批注", exact: true })
      .click();
    await expect(page.locator(".diff-review-popover")).toContainText("已变更");
    await page.keyboard.press("Escape");

    // 6. Submit all 3 accumulated comments into Composer and verify Undo toast
    await submitBtn.click();
    const composer = page.getByRole("textbox", {
      name: "发送消息",
      exact: true,
    });
    await expect(composer).toContainText("文档批注（3 条）");
    await expect(composer).toContainText("PLAN.md");
    await expect(composer).toContainText("## 1. 索引缓存策略");
    await expect(composer).toContainText("手动点击检查更新时应明确说明会绕过 15 分钟缓存");
    await expect(composer).toContainText("[删除]");
    await expect(composer).toContainText("docs/notes.md");
    await expect(composer).toContainText("补充说明错误响应的统一字段结构");
    await expect(submitBtn).toHaveCount(0);

    const undoBtn = page.getByRole("button", { name: "撤销", exact: true });
    await expect(undoBtn).toBeVisible();
    await undoBtn.click();
    await page.getByRole("tab", { name: "文件", exact: true }).click();
    await expect(submitBtn).toBeVisible();
  } finally {
    rmSync(temp, { recursive: true, force: true });
  }
});
