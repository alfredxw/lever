import { expect, test } from "@playwright/test";
import { readFileSync } from "node:fs";
import { deflateSync } from "node:zlib";
import type { Agent, Catalog } from "../src/api/types.gen";

function makeFramedPng(width: number, height: number): Buffer {
  const stride = 1 + width * 4;
  const raw = Buffer.alloc(stride * height);
  for (let y = 0; y < height; y++) {
    const row = y * stride;
    raw[row] = 0;
    const isBorder = y < 14 || y >= height - 14;
    const isFooterBand = y >= height - 64 && y < height - 14;
    for (let x = 0; x < width; x++) {
      const i = row + 1 + x * 4;
      const edge = isBorder || x < 14 || x >= width - 14;
      if (edge) {
        raw[i] = 220;
        raw[i + 1] = 68;
        raw[i + 2] = 68;
        raw[i + 3] = 255;
      } else if (isFooterBand) {
        raw[i] = 56;
        raw[i + 1] = 132;
        raw[i + 2] = 244;
        raw[i + 3] = 255;
      } else {
        raw[i] = 248;
        raw[i + 1] = 249;
        raw[i + 2] = 250;
        raw[i + 3] = 255;
      }
    }
  }
  function crc32(buf: Buffer) {
    let crc = 0xffffffff;
    for (let i = 0; i < buf.length; i++) {
      crc ^= buf[i];
      for (let j = 0; j < 8; j++) {
        crc = (crc >>> 1) ^ (crc & 1 ? 0xedb88320 : 0);
      }
    }
    return (crc ^ 0xffffffff) >>> 0;
  }
  function chunk(type: string, data: Buffer) {
    const len = Buffer.alloc(4);
    len.writeUInt32BE(data.length, 0);
    const kind = Buffer.from(type, "ascii");
    const crc = Buffer.alloc(4);
    crc.writeUInt32BE(crc32(Buffer.concat([kind, data])), 0);
    return Buffer.concat([len, kind, data, crc]);
  }
  const ihdr = Buffer.alloc(13);
  ihdr.writeUInt32BE(width, 0);
  ihdr.writeUInt32BE(height, 4);
  ihdr[8] = 8;
  ihdr[9] = 6;
  return Buffer.concat([
    Buffer.from([137, 80, 78, 71, 13, 10, 26, 10]),
    chunk("IHDR", ihdr),
    chunk("IDAT", deflateSync(raw)),
    chunk("IEND", Buffer.alloc(0)),
  ]);
}

function context() {
  return JSON.parse(
    readFileSync(
      process.env.LEVER_TEST_CONTEXT ?? "../output/e2e/context.json",
      "utf8",
    ),
  ) as { url: string; scope: string };
}

test("floating glass composer keeps narrow labels visible longer, avoids obscuring messages, and collapses queued messages", async ({
  page,
}) => {
  const { url, scope } = context();
  await page.route("**/api/providers/codex/models*", async (route) => {
    const response = await route.fetch();
    const catalog = (await response.json()) as Catalog;
    await route.fulfill({
      response,
      json: {
        ...catalog,
        models: catalog.models.map((m) =>
          m.id === "gpt-test" ? { ...m, name: "GPT-6.2 Sol" } : m,
        ),
      },
    });
  });

  await page.goto(url);
  await page.waitForURL((address) => !address.hash);

  const created = await page.request.post("/api/agents", {
    data: {
      name: "Floating Composer Agent",
      profile: {
        provider: "codex",
        model: "gpt-test",
        effort: "xhigh",
        permission: "auto_review",
        instructions: "",
        roots: [{ id: "root", path: scope }],
        primaryRootId: "root",
        skills: [],
        delegations: [],
      },
    },
  });
  expect(created.ok()).toBeTruthy();
  const agent = (await created.json()) as Agent;

  await page.reload();
  await page.getByRole("button", { name: agent.name, exact: true }).click();

  const dock = page.locator(".chat-composer-wrap:visible");
  const composer = dock.locator(".composer");
  const mode = composer.getByRole("button", { name: "话题", exact: true });
  const trigger = composer.getByRole("button", { name: "选择模型和运行时" });
  const modelName = trigger.locator(".model-trigger-name");
  const textbox = composer.getByRole("textbox", { name: "发送消息" });

  await expect(modelName).toHaveText("6.2 Sol");
  await expect(mode).toHaveAttribute("aria-pressed", "false");
  await mode.click();
  await expect(mode).toHaveAttribute("aria-pressed", "true");

  // 1. Lowered narrow-pane threshold: at 340px (previously icon-only under 25rem/400px),
  //    both compact model name ("6.2 Sol") and mode label ("话题") remain visible in one row.
  await composer.evaluate((el) => {
    el.style.width = "340px";
  });
  await expect(modelName).toBeVisible();
  await expect(mode.getByText("话题", { exact: true })).toBeVisible();
  const singleRowAt340 = await composer
    .locator(".composer-actions")
    .evaluate((el) => el.scrollWidth <= el.clientWidth);
  expect(singleRowAt340).toBe(true);
  await composer.screenshot({ path: "../output/e2e/composer-narrow-340.png" });

  // Below 19rem (304px), labels collapse cleanly into a single icon row.
  await composer.evaluate((el) => {
    el.style.width = "280px";
  });
  await expect(modelName).toBeHidden();
  await expect(mode.getByText("话题", { exact: true })).toBeHidden();
  await composer.screenshot({ path: "../output/e2e/composer-narrow-280.png" });
  await composer.evaluate((el) => {
    el.style.width = "";
  });

  // 2. Switch to Chat mode and send enough messages to scroll behind the floating composer.
  await mode.click();
  await expect(mode).toHaveAttribute("aria-pressed", "false");
  for (let i = 1; i <= 6; i++) {
    await textbox.fill(
      `第 ${i} 条消息：检查 floating glass 输入框在长对话滚动时的毛玻璃模糊透明度与底部留白效果，确认文字平滑过渡且最后一条不被遮挡。`,
    );
    await composer.getByRole("button", { name: "发送", exact: true }).click();
    await expect(
      page
        .locator(".chat-panel .conversation > .run-content")
        .filter({ hasText: `第 ${i} 条消息：` }),
    ).toHaveAttribute("data-status", "completed");
  }

  // Also ensure the bottom of the last message clears the floating composer when at the end.
  const scroll = page.locator(".chat-panel .chat-scroll");
  await scroll.evaluate((el) => {
    el.scrollTop = el.scrollHeight;
  });
  await expect
    .poll(() =>
      page.evaluate(() => {
        const runs = document.querySelectorAll(
          ".chat-panel .conversation > .run-content",
        );
        const last = runs[runs.length - 1]?.getBoundingClientRect();
        const card = document
          .querySelector(".chat-composer-wrap .composer")
          ?.getBoundingClientRect();
        if (!last || !card) return -999;
        return Math.round(card.top - last.bottom);
      }),
    )
    .toBeGreaterThanOrEqual(8);

  // Scroll up mid-conversation so content visibly flows behind the floating composer & jump button floats above dock.
  await scroll.evaluate((el) => {
    el.scrollTop = Math.max(0, Math.round(el.scrollHeight * 0.18));
  });
  const latestBtn = page.getByRole("button", { name: "最新消息" });
  await expect(latestBtn).toBeVisible();
  const jumpGap = await page.evaluate(() => {
    const btn = document
      .querySelector(".timeline-scroll-latest")
      ?.getBoundingClientRect();
    const card = document
      .querySelector(".chat-composer-wrap .composer")
      ?.getBoundingClientRect();
    if (!btn || !card) return -999;
    return Math.round(card.top - btn.bottom);
  });
  expect(jumpGap).toBeGreaterThanOrEqual(4);

  // Capture floating glass composer over scrolling content (Light & Dark).
  await page.screenshot({
    path: "../output/e2e/composer-floating-light.png",
    animations: "disabled",
  });
  await page.emulateMedia({ colorScheme: "dark" });
  await expect(page.locator("html")).toHaveClass(/\bdark\b/);
  await page.waitForTimeout(220);
  await page.screenshot({
    path: "../output/e2e/composer-floating-dark.png",
    animations: "disabled",
  });
  await page.emulateMedia({ colorScheme: "light" });
  await expect(page.locator("html")).not.toHaveClass(/\bdark\b/);
  await page.waitForTimeout(220);

  // 3. Test collapsible glass QueuedMessages tray while a turn is running.
  await textbox.fill("[hang] 长任务运行中，测试排队玻璃卡片");
  await composer.getByRole("button", { name: "发送", exact: true }).click();
  await expect(
    page.locator(".chat-panel .conversation > .run-content").last(),
  ).toHaveAttribute("data-status", "running");

  const queue = dock.getByRole("region", { name: "消息队列" });
  await textbox.fill("排队消息 1：补充浅色与深色模式下的毛玻璃对比度检查");
  await textbox.press("ControlOrMeta+Enter");
  await expect(queue.locator("[data-queued-id]")).toHaveCount(1);
  await textbox.fill("排队消息 2：验证收起后只占单行并保留首条预览");
  await textbox.press("ControlOrMeta+Enter");
  await expect(queue.locator("[data-queued-id]")).toHaveCount(2);

  // Scroll slightly up so messages sit behind both composer and queue tray.
  await scroll.evaluate((el) => {
    el.scrollTop = Math.max(0, Math.round(el.scrollHeight * 0.28));
  });
  await expect(latestBtn).toBeVisible();
  await expect
    .poll(() =>
      page.evaluate(() => {
        const btn = document
          .querySelector(".timeline-scroll-latest")
          ?.getBoundingClientRect();
        const q = document
          .querySelector(".chat-composer-wrap .queued-messages")
          ?.getBoundingClientRect();
        if (!btn || !q) return -999;
        return Math.round(q.top - btn.bottom);
      }),
    )
    .toBeGreaterThanOrEqual(4);

  await page.screenshot({
    path: "../output/e2e/composer-queue-expanded-light.png",
    animations: "disabled",
  });
  await page.emulateMedia({ colorScheme: "dark" });
  await page.waitForTimeout(220);
  await page.screenshot({
    path: "../output/e2e/composer-queue-expanded-dark.png",
    animations: "disabled",
  });
  await page.emulateMedia({ colorScheme: "light" });
  await page.waitForTimeout(220);

  // Collapse queue into compact single-line frosted bar with preview.
  const expandedHeight = await queue.evaluate(
    (el) => el.getBoundingClientRect().height,
  );
  await queue.getByRole("button", { name: "收起排队消息", exact: true }).click();
  await expect(queue.locator("[data-queued-id]")).toHaveCount(0);
  await expect(queue).toContainText("队列");
  await expect(queue).toContainText("2");
  await expect(queue).toContainText("排队消息 1");
  const collapsedHeight = await queue.evaluate(
    (el) => el.getBoundingClientRect().height,
  );
  expect(collapsedHeight).toBeLessThan(expandedHeight - 40);

  await page.screenshot({
    path: "../output/e2e/composer-queue-collapsed-light.png",
    animations: "disabled",
  });
  await page.emulateMedia({ colorScheme: "dark" });
  await page.waitForTimeout(220);
  await page.screenshot({
    path: "../output/e2e/composer-queue-collapsed-dark.png",
    animations: "disabled",
  });
  await page.emulateMedia({ colorScheme: "light" });
  await page.waitForTimeout(220);

  // Expand back cleanly.
  await queue.getByRole("button", { name: "展开排队消息", exact: true }).click();
  await expect(queue.locator("[data-queued-id]")).toHaveCount(2);

  // A new topic is created from the Agent's main composer. Switching back
  // from the topic must not add a redundant send-target capsule.
  await dock.getByRole("button", { name: "暂停回复", exact: true }).click();
  await mode.click();
  await expect(mode).toHaveAttribute("aria-pressed", "true");
  await textbox.fill("每日仓库技术债检查");
  await composer.getByRole("button", { name: "发送", exact: true }).click();
  await expect(
    page.locator(".topic-thread").filter({ hasText: "每日仓库技术债检查" }),
  ).toHaveAttribute("data-status", "completed");

  await page.getByRole("button", { name: "在当前对话展开话题" }).click();
  await page.getByRole("button", { name: "收起并返回消息列表" }).click();
  await expect(textbox).toBeVisible();
  await expect(dock.locator(".chat-send-target")).toHaveCount(0);
  await page.screenshot({
    path: "../output/e2e/composer-send-target-light.png",
    animations: "disabled",
  });
  await page.emulateMedia({ colorScheme: "dark" });
  await page.waitForTimeout(220);
  await page.screenshot({
    path: "../output/e2e/composer-send-target-dark.png",
    animations: "disabled",
  });
  await page.emulateMedia({ colorScheme: "light" });
});

test("image preview stays unobstructed above the floating composer and adapts as composer grows", async ({
  page,
}) => {
  const { url, scope } = context();
  await page.goto(url);
  await page.waitForURL((address) => !address.hash);

  const created = await page.request.post("/api/agents", {
    data: {
      name: "Preview Inset Agent",
      profile: {
        provider: "codex",
        model: "gpt-test",
        effort: "xhigh",
        permission: "auto_review",
        instructions: "",
        roots: [{ id: "root", path: scope }],
        primaryRootId: "root",
        skills: [],
        delegations: [],
      },
    },
  });
  expect(created.ok()).toBeTruthy();
  const agent = (await created.json()) as Agent;

  await page.reload();
  await page.getByRole("button", { name: agent.name, exact: true }).click();

  const dock = page.locator(".chat-composer-wrap:visible");
  const composer = dock.locator(".composer");
  const mode = composer.getByRole("button", { name: "话题", exact: true });
  const textbox = composer.getByRole("textbox", { name: "发送消息" });

  // Send one message first so the chat timeline is active with a floating composer dock.
  await expect(mode).toHaveAttribute("aria-pressed", "false");
  await textbox.fill("先发送一条普通消息用于验证预览背景。");
  await composer.getByRole("button", { name: "发送", exact: true }).click();
  await expect(
    page
      .locator(".chat-panel .conversation > .run-content")
      .filter({ hasText: "先发送一条普通消息" }),
  ).toHaveAttribute("data-status", "completed");

  // Attach a tall portrait image that would extend behind the floating composer without inset clearance.
  const tallPng = makeFramedPng(720, 1000);
  await dock.getByLabel("选择附件", { exact: true }).setInputFiles([
    { name: "tall-dialog.png", mimeType: "image/png", buffer: tallPng },
  ]);
  await expect(composer.locator(".attachment-chip")).toHaveCount(1);

  await textbox.fill("我觉得设备放在这里很奇怪，应该和其他配置项一样放下面");
  await composer
    .getByRole("button", { name: "tall-dialog.png", exact: true })
    .click();

  const previewImg = page.locator(".chat-panel .attachment-preview img");
  await expect(previewImg).toBeVisible();

  const measureClearance = () =>
    page.evaluate(() => {
      const img = document
        .querySelector(".chat-panel .attachment-preview img")
        ?.getBoundingClientRect();
      const viewport = document
        .querySelector(".chat-panel .attachment-preview-viewport")
        ?.getBoundingClientRect();
      const dockEl = document.querySelector(
        ".chat-panel .chat-composer-wrap.composer-dock-floating",
      );
      const card = dockEl?.querySelector(".composer")?.getBoundingClientRect();
      const scrimContent = dockEl
        ? getComputedStyle(dockEl, "::before").content
        : "";
      if (!img || !viewport || !card) return null;
      return {
        imgGapAboveCard: Math.round(card.top - img.bottom),
        viewportBottomDelta: Math.round(card.top - viewport.bottom),
        imgWidth: Math.round(img.width),
        imgHeight: Math.round(img.height),
        cardTop: Math.round(card.top),
        scrimContent,
      };
    });

  await expect
    .poll(async () => (await measureClearance())?.imgGapAboveCard ?? -999)
    .toBeGreaterThanOrEqual(16);

  const initial = (await measureClearance())!;
  expect(initial.viewportBottomDelta).toBeGreaterThanOrEqual(0);
  expect(initial.scrimContent).toBe("none");

  await page.screenshot({
    path: "../output/e2e/composer-image-preview-light.png",
    animations: "disabled",
  });
  await page.emulateMedia({ colorScheme: "dark" });
  await expect(page.locator("html")).toHaveClass(/\bdark\b/);
  await page.waitForTimeout(220);
  await page.screenshot({
    path: "../output/e2e/composer-image-preview-dark.png",
    animations: "disabled",
  });
  await page.emulateMedia({ colorScheme: "light" });
  await expect(page.locator("html")).not.toHaveClass(/\bdark\b/);

  // Typing several lines while the preview is open grows the floating composer;
  // the previewed image must shrink/reposition dynamically and stay completely above it.
  await textbox.focus();
  await page.keyboard.insertText(
    "\n第二行补充说明\n第三行补充说明\n第四行补充说明\n第五行补充说明",
  );
  await expect
    .poll(async () => (await measureClearance())?.cardTop ?? 9999)
    .toBeLessThan(initial.cardTop - 40);
  await expect
    .poll(async () => (await measureClearance())?.imgGapAboveCard ?? -999)
    .toBeGreaterThanOrEqual(16);

  const grown = (await measureClearance())!;
  expect(grown.viewportBottomDelta).toBeGreaterThanOrEqual(0);
  expect(grown.imgHeight).toBeLessThan(initial.imgHeight);

  // Zooming out and typing another line keeps the preview centered above the dock.
  await page.getByRole("button", { name: "缩小", exact: true }).click();
  await expect(
    page.locator(".chat-panel .attachment-preview-zoom"),
  ).not.toHaveText("100%");
  await textbox.focus();
  await page.keyboard.insertText("\n第六行补充说明");
  await expect
    .poll(async () => (await measureClearance())?.imgGapAboveCard ?? -999)
    .toBeGreaterThanOrEqual(16);

  // Closing preview restores normal floating scrim.
  await page.keyboard.press("Escape");
  await expect(previewImg).toHaveCount(0);
  const restoredScrim = await dock.evaluate(
    (el) => getComputedStyle(el, "::before").content,
  );
  expect(restoredScrim).not.toBe("none");

  // Also verify Topic view floating composer keeps image preview unobstructed.
  await mode.click();
  await textbox.fill("测试话题视图里的悬浮输入框图片预览");
  await composer.getByRole("button", { name: "发送", exact: true }).click();
  const topicCard = page
    .locator(".topic-thread")
    .filter({ hasText: "测试话题视图里的悬浮输入框图片预览" });
  await expect(topicCard).toHaveAttribute("data-status", "completed");
  await topicCard.locator(".topic-open").click();

  const topicDock = page.locator(".topic-composer-wrap:visible");
  const topicComposer = topicDock.locator(".composer");
  await expect(topicComposer).toBeVisible();
  await topicDock.getByLabel("选择附件", { exact: true }).setInputFiles([
    { name: "topic-tall.png", mimeType: "image/png", buffer: tallPng },
  ]);
  await topicComposer
    .getByRole("button", { name: "topic-tall.png", exact: true })
    .click();

  const topicPreviewImg = page.locator(
    ".topic-conversation .attachment-preview img",
  );
  await expect(topicPreviewImg).toBeVisible();
  await expect
    .poll(() =>
      page.evaluate(() => {
        const img = document
          .querySelector(".topic-conversation .attachment-preview img")
          ?.getBoundingClientRect();
        const card = document
          .querySelector(".topic-composer-wrap .composer")
          ?.getBoundingClientRect();
        if (!img || !card) return -999;
        return Math.round(card.top - img.bottom);
      }),
    )
    .toBeGreaterThanOrEqual(16);
});
