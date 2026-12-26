import { mkdirSync, readFileSync } from "node:fs";
import path from "node:path";
import { expect, test } from "@playwright/test";
import type { TaskNote, TaskNoteSummary } from "../src/api/types.gen";

function testFixture() {
  return JSON.parse(
    readFileSync(
      process.env.LEVER_TEST_CONTEXT ?? "../output/e2e/context.json",
      "utf8",
    ),
  ) as { url: string; scope: string };
}

test("workspace Notes empty state shows balanced actions, recovery footer, and imports Markdown", async ({
  page,
}) => {
  test.setTimeout(60_000);
  const { url, scope } = testFixture();
  const shotDir = process.env.CAPTURE_NOTES_SCREENSHOTS;
  if (shotDir) mkdirSync(shotDir, { recursive: true });

  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto(url);
  await page.waitForURL((address) => !address.hash);

  // Create a clean agent workspace.
  const agentRes = await page.request.post("/api/agents", {
    data: {
      name: "空笔记验证",
      profile: {
        provider: "codex",
        roots: [{ id: "root", path: scope }],
        primaryRootId: "root",
      },
    },
  });
  expect(agentRes.ok()).toBeTruthy();

  // Ensure no active notes exist initially by moving any existing active note to deleted.
  const initialNotes: TaskNoteSummary[] = await (
    await page.request.get("/api/tasks/notes")
  ).json();
  for (const note of initialNotes) {
    if (note.state !== "deleted") {
      const patch = await page.request.patch(`/api/tasks/notes/${note.id}`, {
        data: { state: "deleted", directory: note.directory },
      });
      expect(patch.ok()).toBeTruthy();
    }
  }

  await page.reload();
  await page.getByRole("button", { name: "空笔记验证", exact: true }).click();

  // Open Notes tab directly in the main pane (same layout as the workbench tab).
  await page.getByRole("button", { name: "笔记", exact: true }).click();

  const notes = page.locator(".workspace-notes");
  const list = notes.getByRole("complementary", { name: "笔记" });
  const empty = notes.locator(".task-notes-empty");
  await expect(empty).toBeVisible();

  // Verify there is no nested .task-notes-empty and primary/import actions sit side-by-side.
  await expect(empty.locator(".task-notes-empty")).toHaveCount(0);
  const newBtn = notes.getByRole("button", { name: "新建笔记", exact: true });
  const importBtn = notes.getByRole("button", {
    name: "导入笔记",
    exact: true,
  });
  await expect(newBtn).toHaveCount(1);
  await expect(importBtn).toHaveCount(1);
  await expect(list.getByRole("button", { name: "新建笔记" })).toHaveCount(0);

  const newBox = (await newBtn.boundingBox())!;
  const importBox = (await importBtn.boundingBox())!;
  expect(
    Math.abs(newBox.y + newBox.height / 2 - (importBox.y + importBox.height / 2)),
  ).toBeLessThan(2);

  if (shotDir) {
    await page.screenshot({
      path: path.join(shotDir, "01-empty-light.png"),
      animations: "disabled",
    });
  }

  // Seed one deleted note and one archived note so we match the user's exact scenario.
  const deletedRes = await page.request.post("/api/tasks/notes", {
    data: { id: crypto.randomUUID(), title: "旧会议纪要" },
  });
  expect(deletedRes.ok()).toBeTruthy();
  const deletedNote: TaskNote = await deletedRes.json();
  expect(
    (
      await page.request.patch(`/api/tasks/notes/${deletedNote.id}`, {
        data: { state: "deleted", directory: deletedNote.directory },
      })
    ).ok(),
  ).toBeTruthy();

  const archivedRes = await page.request.post("/api/tasks/notes", {
    data: { id: crypto.randomUUID(), title: "上季度复盘" },
  });
  expect(archivedRes.ok()).toBeTruthy();
  const archivedNote: TaskNote = await archivedRes.json();
  expect(
    (
      await page.request.patch(`/api/tasks/notes/${archivedNote.id}`, {
        data: { state: "archived", directory: archivedNote.directory },
      })
    ).ok(),
  ).toBeTruthy();

  await page.reload();
  await page.getByRole("button", { name: "空笔记验证", exact: true }).click();
  await page.getByRole("tab", { name: "笔记", exact: true }).click();
  await expect(empty).toBeVisible();

  // Sidebar shows muted empty active label and bottom-docked utility footer with counts.
  await expect(list.getByText("暂无活跃笔记", { exact: true })).toBeVisible();
  const deletedTrigger = list.getByRole("button", {
    name: "最近删除",
    exact: true,
  });
  const archivedTrigger = list.getByRole("button", {
    name: "已归档",
    exact: true,
  });
  await expect(deletedTrigger).toBeVisible();
  await expect(archivedTrigger).toBeVisible();

  // Verify the utility footer sits at the bottom of the sidebar, below the empty-list cue.
  const emptyListBox = (await list
    .getByText("暂无活跃笔记", { exact: true })
    .boundingBox())!;
  const deletedTriggerBox = (await deletedTrigger.boundingBox())!;
  expect(deletedTriggerBox.y).toBeGreaterThan(emptyListBox.y + 300);

  if (shotDir) {
    await page.screenshot({
      path: path.join(shotDir, "02-empty-with-deleted-light.png"),
      animations: "disabled",
    });
  }

  // Collapse the sidebar and click the recovery button in the empty state:
  // it should re-open the sidebar and expand "最近删除".
  await notes.getByRole("button", { name: "收起笔记列表" }).click();
  await expect(list).toBeHidden();
  await empty
    .getByRole("button", { name: /查看最近删除/ })
    .click();
  await expect(list).toBeVisible();
  await expect(deletedTrigger).toHaveAttribute("aria-expanded", "true");
  await expect(list.getByText("旧会议纪要", { exact: true })).toBeVisible();
  // Wait for sidebar open animation to settle before capturing.
  await expect
    .poll(() => list.evaluate((node) => node.clientWidth))
    .toBeGreaterThanOrEqual(176);

  if (shotDir) {
    await page.screenshot({
      path: path.join(shotDir, "03-empty-recovery-expanded-light.png"),
      animations: "disabled",
    });
  }

  // Dark mode visual capture
  await page.evaluate(() => {
    document.documentElement.classList.add("dark");
  });
  if (shotDir) {
    await page.screenshot({
      path: path.join(shotDir, "04-empty-dark.png"),
      animations: "disabled",
    });
  }

  // Narrow / compact visual capture (list starts closed in compact mode)
  await page.evaluate(() => {
    document.documentElement.classList.remove("dark");
  });
  await page.setViewportSize({ width: 520, height: 800 });
  await expect(notes).toHaveAttribute("data-compact", "true");
  await expect(list).toBeHidden();
  if (shotDir) {
    await page.screenshot({
      path: path.join(shotDir, "05-empty-compact-light.png"),
      animations: "disabled",
    });
  }

  // Import a Markdown file directly from the empty state.
  await page.setViewportSize({ width: 1440, height: 900 });
  const fileChooserPromise = page.waitForEvent("filechooser");
  await importBtn.click();
  const fileChooser = await fileChooserPromise;
  await fileChooser.setFiles({
    name: "imported-idea.md",
    mimeType: "text/markdown",
    buffer: Buffer.from("# 导入测试\n\n从空状态直接导入成功。\n", "utf8"),
  });

  await expect(notes.getByRole("textbox", { name: "笔记名称" })).toHaveValue(
    "imported-idea",
  );
  await expect(
    notes.getByRole("textbox", { name: "工作笔记", exact: true }),
  ).toContainText("从空状态直接导入成功。");
});
