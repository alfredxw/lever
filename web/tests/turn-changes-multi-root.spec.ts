import { expect, test, type Page } from "@playwright/test";
import { execFileSync } from "node:child_process";
import {
  mkdirSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import type { Overview } from "../src/api/types.gen";

function context() {
  return JSON.parse(
    readFileSync(
      process.env.LEVER_TEST_CONTEXT ?? "../output/e2e/context.json",
      "utf8",
    ),
  ) as {
    url: string;
    scope: string;
    otherScope: string;
  };
}

function runGit(cwd: string, args: string[]) {
  return execFileSync("git", args, {
    cwd,
    encoding: "utf8",
    env: {
      ...process.env,
      GIT_CONFIG_GLOBAL: "/dev/null",
      GIT_CONFIG_NOSYSTEM: "1",
    },
  }).trim();
}

function initTempRepo(dir: string) {
  runGit(dir, ["init", "-q", "-b", "main"]);
  runGit(dir, ["config", "user.name", "Fixture"]);
  runGit(dir, ["config", "user.email", "fixture@example.invalid"]);
}

function commitFile(dir: string, relPath: string, content: string, msg: string) {
  const full = join(dir, relPath);
  mkdirSync(join(full, ".."), { recursive: true });
  writeFileSync(full, content);
  runGit(dir, ["add", relPath]);
  runGit(dir, ["commit", "-qm", msg]);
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
  await page
    .getByRole("button", { name: `打开 ${name} 的对话`, exact: true })
    .click();
  await expect(
    page.getByRole("textbox", { name: "发送消息", exact: true }),
  ).toBeVisible();
  const topicToggle = page.getByRole("button", { name: "话题", exact: true });
  if ((await topicToggle.getAttribute("aria-pressed")) !== "false") {
    await topicToggle.click();
    await expect(topicToggle).toHaveAttribute("aria-pressed", "false");
  }
}

test("merges multi-root turn changes into one directory-first card with footer scope selector", async ({
  page,
}) => {
  const { otherScope } = context();
  const temp = mkdtempSync(join(tmpdir(), "lever-multi-root-card-"));
  const repoA = join(temp, "alpha-core");
  const repoB = join(temp, "beta-cloud");

  try {
    mkdirSync(repoA, { recursive: true });
    mkdirSync(repoB, { recursive: true });

    initTempRepo(repoA);
    for (let i = 1; i <= 6; i++) {
      commitFile(
        repoA,
        `internal/mod_${i}.go`,
        `package internal\n\nconst Mod${i} = ${i}\n`,
        `init mod ${i}`,
      );
    }

    initTempRepo(repoB);
    commitFile(repoB, "api/relay.go", "package api\n\nvar Relay = 1\n", "init relay");
    commitFile(repoB, "store/store.go", "package store\n\nvar Store = 1\n", "init store");

    await createAgent(page, "多目录变更测试", otherScope);

    // Attach both Git repos to the Agent's Scope
    const overview = (await (
      await page.request.get("/api/overview")
    ).json()) as Overview;
    const agent = overview.agents.find((item) => item.name === "多目录变更测试")!;
    const updated = await page.request.put(`/api/agents/${agent.id}`, {
      data: {
        ...agent,
        profile: {
          ...agent.profile,
          provider: "claude",
          model: "",
          primaryRootId: "alpha",
          roots: [
            { id: "alpha", path: repoA },
            { id: "beta", path: repoB },
          ],
        },
      },
    });
    expect(updated.ok(), await updated.text()).toBeTruthy();

    // Start a real Claude run and pause at approval so backend captures before/after across both roots
    const composer = page.getByRole("textbox", { name: "发送消息", exact: true });
    await composer.fill("[claude-approval]");
    await page.getByRole("button", { name: "发送", exact: true }).click();
    const approveBtn = page.getByRole("button", {
      name: "仅允许此操作",
      exact: true,
    });
    await expect(approveBtn).toBeVisible();

    // Modify 6 files in repoA and 2 files in repoB while the turn is running
    for (let i = 1; i <= 6; i++) {
      writeFileSync(
        join(repoA, `internal/mod_${i}.go`),
        `package internal\n\nconst Mod${i} = ${i * 10}\nconst Updated${i} = true\n`,
      );
    }
    writeFileSync(
      join(repoB, "api/relay.go"),
      "package api\n\nvar Relay = 2\nvar RelayV2 = true\n",
    );
    writeFileSync(
      join(repoB, "store/store.go"),
      "package store\n\nvar Store = 2\n",
    );

    await approveBtn.click();
    await expect(page.locator(".run-content").last()).toHaveAttribute(
      "data-status",
      "completed",
    );

    // 1. Merged into ONE single .turn-changes card (not 2 stacked cards)
    const cards = page.locator(".run-content").last().locator(".turn-changes");
    await expect(cards).toHaveCount(1);
    const card = cards.first();
    await expect(card).toContainText("已修改 8 个文件");
    await expect(card).toContainText("2 个目录");

    // 2. Directory-first rows without checkboxes; collapsed by default with file hint
    const repoItems = card.locator(".turn-changes-repo-item");
    await expect(repoItems).toHaveCount(2);
    await expect(card.locator('[role="checkbox"]')).toHaveCount(0);
    await expect(repoItems.nth(0)).toContainText("alpha-core");
    await expect(repoItems.nth(0)).toContainText("6 文件");
    await expect(repoItems.nth(0)).toContainText("mod_1.go");
    await expect(repoItems.nth(1)).toContainText("beta-cloud");
    await expect(repoItems.nth(1)).toContainText("2 文件");
    await expect(repoItems.nth(1)).toContainText("relay.go, store.go");

    // 3. Expand alpha-core inline drawer: shows 5 preview files + "其余 1 个文件"
    const alphaTrigger = card.getByRole("button", {
      name: "展开 alpha-core 文件列表",
    });
    await alphaTrigger.click();
    const alphaDrawer = repoItems.nth(0).locator(".turn-changes-drawer");
    await expect(alphaDrawer).toBeVisible();
    await expect(alphaDrawer.locator(".turn-changes-file")).toHaveCount(5);
    await alphaDrawer.getByRole("button", { name: "其余 1 个文件" }).click();
    await expect(alphaDrawer.locator(".turn-changes-file")).toHaveCount(6);
    await alphaDrawer.getByRole("button", { name: "收起" }).click();
    await expect(alphaDrawer.locator(".turn-changes-file")).toHaveCount(5);

    // 4. Footer scope selector defaults to "全部 (2)" and formats multi-repo prompt
    const scopeTrigger = card.getByRole("button", { name: "快捷指令作用目录" });
    await expect(scopeTrigger).toContainText("全部 (2)");
    await scopeTrigger.focus();
    const triggerFocusStyle = await scopeTrigger.evaluate((el) => {
      const s = getComputedStyle(el);
      return { outlineStyle: s.outlineStyle, boxShadow: s.boxShadow };
    });
    expect(triggerFocusStyle.outlineStyle).toBe("none");
    expect(triggerFocusStyle.boxShadow).toBe("none");

    await card.getByRole("button", { name: "Commit", exact: true }).click();
    await expect(composer).toContainText("[alpha-core, beta-cloud]");

    // 5. Switch footer scope to "仅 beta-cloud": dims alpha-core, targets beta-cloud, formats single-repo prompt
    await scopeTrigger.click();
    await page.getByRole("menuitemradio", { name: /仅 beta-cloud/ }).click();
    await expect(scopeTrigger).toContainText("仅 beta-cloud");
    await expect(repoItems.nth(0)).toHaveClass(/is-dimmed/);
    await expect(repoItems.nth(1)).toHaveClass(/is-targeted/);

    await composer.fill("");
    await card.getByRole("button", { name: "Commit", exact: true }).click();
    await expect(composer).toContainText("[beta-cloud]");
    await expect(composer).not.toContainText("alpha-core");

    // 6. Expand beta-cloud and click api/relay.go -> opens Diff for beta root
    await card.getByRole("button", { name: "展开 beta-cloud 文件列表" }).click();
    const betaDrawer = repoItems.nth(1).locator(".turn-changes-drawer");
    await expect(betaDrawer.locator(".turn-changes-file")).toHaveCount(2);
    await betaDrawer.getByRole("button", { name: /relay\.go/ }).click();
    await expect(
      page.locator('header.diff-file-header[data-path="api/relay.go"]'),
    ).toBeVisible();
  } finally {
    try {
      rmSync(temp, { recursive: true, force: true, maxRetries: 3, retryDelay: 100 });
    } catch {
      // Ignore transient Windows handle locks held by the fixture backend
    }
  }
});
