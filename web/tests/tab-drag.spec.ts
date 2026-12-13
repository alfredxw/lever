import { readFileSync } from "node:fs";
import { expect, test, type Locator, type Page } from "@playwright/test";

function testFixture() {
  return JSON.parse(
    readFileSync(
      process.env.LEVER_TEST_CONTEXT ?? "../output/e2e/context.json",
      "utf8",
    ),
  ) as { url: string; scope: string };
}

async function tabTitles(strip: Locator) {
  return strip
    .locator(".workspace-tab [role=tab]")
    .evaluateAll((nodes) => nodes.map((node) => node.textContent?.trim() ?? ""));
}

async function visibleTabBox(strip: Locator, title: string) {
  const tab = strip.locator(".workspace-tab", { hasText: title });
  await tab.scrollIntoViewIfNeeded();
  return (await tab.boundingBox())!;
}

async function moveToTabMenu(strip: Locator, title: string, itemLabel: string, page: Page) {
  await strip.getByRole("tab", { name: title, exact: true }).click({ button: "right" });
  await page.getByRole("menuitem", { name: itemLabel, exact: true }).click();
}

test("workspace tabs follow the pointer in both panes and drag accurately across left and right panes", async ({
  page,
}) => {
  await page.setViewportSize({ width: 1360, height: 900 });
  const { url, scope } = testFixture();
  await page.goto(url);
  await page.waitForURL((address) => !address.hash);

  const response = await page.request.post("/api/agents", {
    data: {
      name: "页签拖拽验证",
      profile: {
        provider: "codex",
        roots: [{ id: "root", path: scope }],
        primaryRootId: "root",
      },
    },
  });
  expect(response.ok()).toBeTruthy();

  await page.reload();
  const agentItem = page.locator("#agent-sidebar .agent-select", {
    hasText: "页签拖拽验证",
  });
  await agentItem.click();
  await expect(agentItem).toHaveAttribute("aria-current", "true");

  const mainStrip = page.locator('.tab-strip[data-pane="main"]');
  const sideStrip = page.locator('.tab-strip[data-pane="side"]');

  // Open four distinct tool tabs so both panes have two reorderable tabs.
  await mainStrip.getByRole("button", { name: "文件", exact: true }).click();
  await expect(mainStrip.getByRole("tab", { name: "文件", exact: true })).toBeVisible();
  await mainStrip.getByRole("button", { name: "笔记", exact: true }).click();
  await expect(mainStrip.getByRole("tab", { name: "笔记", exact: true })).toBeVisible();
  await mainStrip.getByRole("button", { name: "终端", exact: true }).click();
  await expect(mainStrip.getByRole("tab", { name: "终端", exact: true })).toBeVisible();
  await mainStrip.getByRole("button", { name: "更多工具", exact: true }).click();
  await page.getByRole("menuitem", { name: "配置", exact: true }).click();
  await expect(mainStrip.getByRole("tab", { name: "配置", exact: true })).toBeVisible();

  await moveToTabMenu(mainStrip, "终端", "移动到右侧面板", page);
  await moveToTabMenu(mainStrip, "配置", "移动到右侧面板", page);

  await expect.poll(() => tabTitles(mainStrip)).toEqual(["文件", "笔记"]);
  await expect.poll(() => tabTitles(sideStrip)).toEqual(["终端", "配置"]);
  // Wait for the split-pane open transition before measuring starting tab bounds.
  await page.evaluate(async () => {
    const layout = document.querySelector(".workspace-layout");
    if (!layout) return;
    await Promise.all(layout.getAnimations().map((animation) => animation.finished));
  });

  // 1. Right-pane drag must anchor to .workspace-layout and track the mouse 1:1.
  const terminalTab = sideStrip.locator(".workspace-tab", { hasText: "终端" });
  const configTab = sideStrip.locator(".workspace-tab", { hasText: "配置" });
  const terminalBefore = (await terminalTab.boundingBox())!;
  const configBefore = (await configTab.boundingBox())!;
  const startX = terminalBefore.x + terminalBefore.width / 2;
  const startY = terminalBefore.y + terminalBefore.height / 2;
  const sideDeltaX = 42;

  await page.mouse.move(startX, startY);
  await page.mouse.down();
  await page.mouse.move(startX + sideDeltaX, startY, { steps: 8 });

  const draggingSide = page.locator(".workspace-tab.dragging");
  await expect(draggingSide).toHaveCount(1);

  const sideDragInfo = await draggingSide.evaluate((el) => {
    const html = el as HTMLElement;
    const strip = html.closest(".tab-strip")!;
    const layout = html.closest(".workspace-layout")!;
    return {
      rect: html.getBoundingClientRect(),
      offsetParentIsLayout: html.offsetParent === layout,
      stripContain: getComputedStyle(strip).contain,
      zIndex: Number(getComputedStyle(html).zIndex),
    };
  });
  expect(sideDragInfo.offsetParentIsLayout).toBe(true);
  expect(sideDragInfo.stripContain).toBe("none");
  expect(sideDragInfo.zIndex).toBeGreaterThanOrEqual(5);
  expect(Math.abs(sideDragInfo.rect.left - (terminalBefore.x + sideDeltaX))).toBeLessThanOrEqual(2);
  expect(Math.abs(sideDragInfo.rect.top - terminalBefore.y)).toBeLessThanOrEqual(2);

  // Move across right-pane sibling and drop to reorder side pane.
  await page.mouse.move(configBefore.x + configBefore.width * 0.75, startY, {
    steps: 8,
  });
  await page.mouse.up();
  await expect(page.locator(".workspace-tab.dragging")).toHaveCount(0);
  await expect.poll(() => tabTitles(sideStrip)).toEqual(["配置", "终端"]);

  // Strict containment restores when idle.
  const idleContain = await sideStrip.evaluate(
    (el) => getComputedStyle(el).contain,
  );
  expect(idleContain).toBe("strict");

  // 2. Drag from main pane across divider to BEFORE the first tab of side pane.
  const filesTab = mainStrip.locator(".workspace-tab", { hasText: "文件" });
  const sideFirstBox = (await sideStrip
    .locator(".workspace-tab")
    .first()
    .boundingBox())!;
  const filesBox = (await filesTab.boundingBox())!;
  const filesStartX = filesBox.x + filesBox.width / 2;
  const filesStartY = filesBox.y + filesBox.height / 2;
  const dropBeforeFirstSideX = sideFirstBox.x + sideFirstBox.width * 0.25;

  await page.mouse.move(filesStartX, filesStartY);
  await page.mouse.down();
  await page.mouse.move(dropBeforeFirstSideX, filesStartY, { steps: 12 });

  const draggingAcross = page.locator(".workspace-tab.dragging");
  await expect(draggingAcross).toHaveCount(1);
  const acrossState = await page.evaluate(() => {
    const dragging = document.querySelector<HTMLElement>(".workspace-tab.dragging")!;
    const layout = document.querySelector<HTMLElement>(".workspace-layout")!;
    const notesSlot = document
      .querySelector('.tab-strip[data-pane="main"] .workspace-tab')
      ?.parentElement as HTMLElement | null;
    const allMainSlots = Array.from(
      document.querySelectorAll<HTMLElement>(
        '.tab-strip[data-pane="main"] .workspace-tab-slot',
      ),
    );
    const secondMainSlot = allMainSlots[1];
    return {
      left: dragging.getBoundingClientRect().left,
      width: dragging.getBoundingClientRect().width,
      offsetParentIsLayout: dragging.offsetParent === layout,
      notesTransform: secondMainSlot ? secondMainSlot.style.transform : notesSlot?.style.transform,
    };
  });
  expect(acrossState.offsetParentIsLayout).toBe(true);
  expect(
    Math.abs(
      acrossState.left + acrossState.width / 2 - dropBeforeFirstSideX,
    ),
  ).toBeLessThanOrEqual(2);
  // Remaining tab in main closes the vacated gap while hovering side pane.
  expect(acrossState.notesTransform).toMatch(/^translateX\(-/);

  await page.mouse.up();
  await expect.poll(() => tabTitles(mainStrip)).toEqual(["笔记"]);
  await expect.poll(() => tabTitles(sideStrip)).toEqual(["文件", "配置", "终端"]);

  // 3. Drag the last remaining tab in main onto side's right-side controls area
  //    (no dead zone) to append to the end of side pane.
  const notesBox = (await mainStrip
    .locator(".workspace-tab", { hasText: "笔记" })
    .boundingBox())!;
  const sideStripBox = (await sideStrip.boundingBox())!;
  await page.mouse.move(notesBox.x + notesBox.width / 2, notesBox.y + notesBox.height / 2);
  await page.mouse.down();
  await page.mouse.move(sideStripBox.x + sideStripBox.width - 24, notesBox.y + notesBox.height / 2, {
    steps: 14,
  });
  await page.mouse.up();
  await expect.poll(() => tabTitles(mainStrip)).toEqual([]);
  await expect
    .poll(() => tabTitles(sideStrip))
    .toEqual(["文件", "配置", "终端", "笔记"]);

  // 4. Drag from side into the now-empty main pane.
  const movedConfigBox = await visibleTabBox(sideStrip, "配置");
  const mainStripBox = (await mainStrip.boundingBox())!;
  await page.mouse.move(
    movedConfigBox.x + movedConfigBox.width / 2,
    movedConfigBox.y + movedConfigBox.height / 2,
  );
  await page.mouse.down();
  await page.mouse.move(
    mainStripBox.x + mainStripBox.width / 2,
    movedConfigBox.y + movedConfigBox.height / 2,
    { steps: 12 },
  );
  await page.mouse.up();
  await expect.poll(() => tabTitles(mainStrip)).toEqual(["配置"]);
  await expect.poll(() => tabTitles(sideStrip)).toEqual(["文件", "终端", "笔记"]);

  // 5. Drag from side onto main's toolbar shortcut zone to append after main's tab,
  //    then drag into the middle before main's second tab.
  const movedNotesBox = await visibleTabBox(sideStrip, "笔记");
  await page.mouse.move(
    movedNotesBox.x + movedNotesBox.width / 2,
    movedNotesBox.y + movedNotesBox.height / 2,
  );
  await page.mouse.down();
  await page.mouse.move(
    mainStripBox.x + mainStripBox.width - 12,
    movedNotesBox.y + movedNotesBox.height / 2,
    { steps: 12 },
  );
  await page.mouse.up();
  await expect.poll(() => tabTitles(mainStrip)).toEqual(["配置", "笔记"]);
  await expect.poll(() => tabTitles(sideStrip)).toEqual(["文件", "终端"]);

  const movedTerminalBox = await visibleTabBox(sideStrip, "终端");
  const mainSecondBox = await visibleTabBox(mainStrip, "笔记");
  await page.mouse.move(
    movedTerminalBox.x + movedTerminalBox.width / 2,
    movedTerminalBox.y + movedTerminalBox.height / 2,
  );
  await page.mouse.down();
  await page.mouse.move(
    mainSecondBox.x + mainSecondBox.width * 0.25,
    movedTerminalBox.y + movedTerminalBox.height / 2,
    { steps: 12 },
  );
  await page.mouse.up();
  await expect.poll(() => tabTitles(mainStrip)).toEqual(["配置", "终端", "笔记"]);
  await expect.poll(() => tabTitles(sideStrip)).toEqual(["文件"]);

  // 6. Drag from side across into main and cancel with Escape restores order.
  const lastSideBox = await visibleTabBox(sideStrip, "文件");
  await page.mouse.move(
    lastSideBox.x + lastSideBox.width / 2,
    lastSideBox.y + lastSideBox.height / 2,
  );
  await page.mouse.down();
  await page.mouse.move(
    mainStripBox.x + 80,
    lastSideBox.y + lastSideBox.height / 2,
    { steps: 10 },
  );
  await expect(page.locator(".workspace-tab.dragging")).toHaveCount(1);
  await page.keyboard.press("Escape");
  await page.mouse.up();
  await expect(page.locator(".workspace-tab.dragging")).toHaveCount(0);
  await expect.poll(() => tabTitles(mainStrip)).toEqual(["配置", "终端", "笔记"]);
  await expect.poll(() => tabTitles(sideStrip)).toEqual(["文件"]);
});
