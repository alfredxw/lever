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

async function mockMacDesktop(page: Page) {
  await page.addInitScript(() => {
    Object.defineProperty(globalThis, "__leverDesktop", {
      value: {
        platform: "darwin",
        locale: "zh-CN",
        version: "0.0.0",
        isPackaged: false,
        invoke: async () => undefined,
        on: () => () => {},
      },
    });
  });
}

async function createAgent(page: Page, name: string) {
  await page.goto(context().url);
  await page
    .getByRole("button", { name: "创建 Agent", exact: true })
    .first()
    .click();
  const dialog = page.getByRole("dialog");
  await dialog.getByLabel("名称", { exact: true }).fill(name);
  await dialog.getByRole("textbox", { name: "工作范围目录" }).fill(context().scope);
  await dialog.getByRole("button", { name: "创建 Agent", exact: true }).click();
  await expect(dialog).not.toBeVisible();
  await expect(
    page.getByRole("textbox", { name: "发送消息", exact: true }),
  ).toBeVisible();
}

test("command palette supports > prefix, Cmd+K toggle, breadcrumb sub-views, and MRU", async ({
  page,
}) => {
  await mockMacDesktop(page);
  await createAgent(page, "命令面板 Agent");

  // Cmd+K opens palette with Commands tab & quick commands, pressing Cmd+K again closes it.
  await page.keyboard.press("Meta+k");
  const palette = page.getByRole("dialog", { name: "搜索 Lever" });
  const input = palette.getByRole("combobox", { name: "搜索 Lever" });
  const allTab = palette.getByRole("radio", { name: "全部", exact: true });
  const cmdTab = palette.getByRole("radio", { name: "命令", exact: true });
  await expect(palette).toBeVisible();
  await expect(allTab).toBeChecked();
  await expect(cmdTab).toBeVisible();

  await page.keyboard.press("Meta+k");
  await expect(palette).toHaveCount(0);

  // Cmd+Shift+P opens directly in command mode with clean empty input.
  await page.keyboard.press("Meta+Shift+p");
  await expect(palette).toBeVisible();
  await expect(cmdTab).toBeChecked();
  await expect(input).toHaveValue("");

  // Filter and enter theme sub-view, navigate back with Backspace, then enter and pick dark theme.
  await input.fill("切换主题外观");
  const themeOption = palette.getByRole("option", { name: /切换主题外观/ });
  await expect(themeOption).toBeVisible();
  await themeOption.click();

  // Sub-view shows breadcrumb back button and hides tabs.
  const backButton = palette.getByRole("button", { name: "返回", exact: true });
  await expect(backButton).toBeVisible();
  await expect(cmdTab).toHaveCount(0);

  // Backspace on empty query returns to command list.
  await input.press("Backspace");
  await expect(cmdTab).toBeChecked();
  await expect(input).toHaveValue("切换主题外观");

  // Enter sub-view via keyboard and switch to Dark theme.
  await input.press("Enter");
  await expect(backButton).toBeVisible();
  const darkOption = palette.getByRole("option", { name: "深色" });
  await darkOption.click();
  await expect(palette).toHaveCount(0);
  await expect
    .poll(() =>
      page.evaluate(() => document.documentElement.classList.contains("dark")),
    )
    .toBe(true);

  // Re-open command mode and verify MRU records pickTheme.
  await page.keyboard.press("Meta+Shift+p");
  await expect(palette.getByText("最近使用", { exact: true })).toBeVisible();
  await expect(
    palette.locator("[cmdk-group]").first().getByRole("option", { name: /切换主题外观/ }),
  ).toBeVisible();
  await page.keyboard.press("Escape");

  // Typing > from `all` switches into command mode; clicking another tab strips >.
  await page.keyboard.press("Meta+k");
  await input.fill(">终端");
  await expect(cmdTab).toBeChecked();
  await allTab.click();
  await expect(allTab).toBeChecked();
  await expect(input).toHaveValue("终端");
  await page.keyboard.press("Escape");
});

test("contextual composer shortcuts and terminal protection work without hijacking Ctrl+B", async ({
  page,
}) => {
  await mockMacDesktop(page);
  await createAgent(page, "上下文快捷键 Agent");

  // Shift+Cmd+M opens ModelPicker.
  await page.keyboard.press("Meta+Shift+m");
  const modelPicker = page.locator(".model-picker");
  await expect(modelPicker).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(modelPicker).toHaveCount(0);

  // Shift+Cmd+E opens ModelPicker focused directly inside the reasoning effort group.
  await page.keyboard.press("Meta+Shift+e");
  await expect(modelPicker).toBeVisible();
  await expect(
    modelPicker.locator(".model-efforts button:focus"),
  ).toHaveCount(1);
  await page.keyboard.press("Escape");
  await expect(modelPicker).toHaveCount(0);

  // Shift+Cmd+A opens PermissionMenu.
  await page.keyboard.press("Meta+Shift+a");
  const permMenu = page.getByRole("menu", { name: "权限" });
  await expect(permMenu).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(permMenu).toHaveCount(0);

  // Shift+Cmd+D outside terminal opens Git Diff (disjoint from terminalSplitDown).
  await page.keyboard.press("Meta+Shift+d");
  const sideTabs = page.locator('.tab-strip[data-pane="side"]');
  await expect(sideTabs.getByRole("tab", { name: /变更|Diff|差异/ })).toBeVisible();

  // Cmd+J opens terminal in side pane; Ctrl+B inside terminal does not collapse sidebar.
  const sidebar = page.locator("#agent-sidebar");
  await expect(sidebar).toBeVisible();
  await page.keyboard.press("Meta+j");
  const xterm = page.locator(".xterm").first();
  await expect(xterm).toBeVisible({ timeout: 10_000 });
  const xtermInput = xterm.locator("textarea");
  await xtermInput.focus();
  await page.keyboard.press("Control+b");
  await expect(sidebar).toBeVisible();

  // Shift+Cmd+D inside terminal splits terminal down instead of switching to Diff.
  await expect(page.locator(".terminal-panes .xterm")).toHaveCount(1);
  await page.keyboard.press("Meta+Shift+d");
  await expect(page.locator(".terminal-panes .xterm")).toHaveCount(2);
});

test("shortcut settings support search, filter, unassign persistence, and disjoint when reuse", async ({
  page,
}) => {
  await mockMacDesktop(page);
  await createAgent(page, "快捷键设置 Agent");

  // Jump straight to shortcut settings via command palette.
  await page.keyboard.press("Meta+Shift+p");
  const palette = page.getByRole("dialog", { name: "搜索 Lever" });
  const input = palette.getByRole("combobox", { name: "搜索 Lever" });
  await input.fill("打开快捷键设置");
  await input.press("Enter");

  const filterSearch = page.getByRole("textbox", {
    name: "搜索命令名称、按键或上下文…",
  });
  await expect(filterSearch).toBeVisible();

  // Verify default disjoint sharing badge on terminalSplitDown (⇧⌘D).
  await filterSearch.fill("向下分屏");
  const splitDownBtn = page.getByRole("button", {
    name: /修改「终端：向下分屏」/,
  });
  await expect(splitDownBtn).toContainText("⇧⌘D");
  await expect(page.getByText("同键互斥共存").first()).toBeVisible();

  // Open modal and confirm disjoint coexistence status message.
  await splitDownBtn.click();
  const modal = page.getByRole("dialog", { name: "终端：向下分屏" });
  await expect(modal.getByRole("status")).toContainText("打开 Git Diff");

  // Unassign and verify persistence after reload.
  await modal.getByRole("button", { name: "取消绑定", exact: true }).click();
  await modal.getByRole("button", { name: "保存", exact: true }).click();
  await expect(splitDownBtn).toContainText("未设置");

  await page.reload();
  await page.keyboard.press("Meta+,");
  await page.getByRole("button", { name: "键盘快捷键", exact: true }).click();
  await page.getByRole("radio", { name: "已修改", exact: true }).click();
  await expect(
    page.getByRole("button", { name: /修改「终端：向下分屏」/ }),
  ).toContainText("未设置");

  // Reset all restores defaults cleanly.
  await page.getByRole("button", { name: /全部恢复默认/ }).click();
  await expect(
    page.getByText("没有匹配的快捷键命令", { exact: true }),
  ).toBeVisible();
});

test("Cmd+K search orders results newest-first across topics, chats, messages, and agents", async ({
  page,
}) => {
  await mockMacDesktop(page);
  await page.goto(context().url);

  const createViaApi = async (name: string) => {
    const res = await page.request.post("/api/agents", {
      data: { name, profile: { roots: [{ path: context().scope }] } },
    });
    expect(res.ok(), await res.text()).toBeTruthy();
    return (await res.json()) as {
      id: string;
      name: string;
      profile: unknown;
      updatedAt: string;
    };
  };
  const createChatViaApi = async (agentId: string, title: string) => {
    const res = await page.request.post("/api/chats", {
      data: { agentId, title },
    });
    expect(res.ok(), await res.text()).toBeTruthy();
    return (await res.json()) as { id: string };
  };
  const sendViaApi = async (
    chatId: string,
    operation: "main" | "topic",
    text: string,
  ) => {
    const res = await page.request.post("/api/messages", {
      data: {
        commandId: `cmd-${Date.now()}-${Math.random()}`,
        chatId,
        operation,
        text,
      },
    });
    expect(res.ok(), await res.text()).toBeTruthy();
    const run = (await res.json()) as { id: string; sessionId: string };
    await expect
      .poll(async () => {
        const overviewRes = await page.request.get("/api/overview");
        const overview = (await overviewRes.json()) as {
          runs: { id: string; status: string }[];
        };
        return overview.runs.some((r) => r.id === run.id);
      })
      .toBe(false);
    return run;
  };

  const agentA = await createViaApi("时序排序 Agent A");
  const agentB = await createViaApi("时序排序 Agent B");
  const chatA = await createChatViaApi(agentA.id, "旧对话");
  const chatB = await createChatViaApi(agentB.id, "普通主对话");

  // 1. Older Topic whose title contains the search keyword.
  await sendViaApi(chatA.id, "topic", "chrono_order_kw 旧话题标题");
  // 2. Newer Chat created later whose title matches the keyword.
  const newerChat = await createChatViaApi(
    agentB.id,
    "chrono_order_kw 新对话标题",
  );
  // 3. Newest Message inside an unrelatedly titled Chat mentioning the keyword.
  const newestRun = await sendViaApi(
    chatB.id,
    "main",
    "这里是最新消息正文 chrono_order_kw 命中",
  );
  // 4. Editing Agent A's settings without chatting must NOT push Agent A above Agent B.
  const saveRes = await page.request.put(`/api/agents/${agentA.id}`, {
    data: agentA,
  });
  expect(saveRes.ok(), await saveRes.text()).toBeTruthy();

  await page.reload();
  await expect(page.locator("#agent-sidebar")).toBeVisible();

  await page.keyboard.press("Meta+k");
  const palette = page.getByRole("dialog", { name: "搜索 Lever" });
  const input = palette.getByRole("combobox", { name: "搜索 Lever" });
  await expect(palette).toBeVisible();

  // Search in `全部` tab: newest message must appear ABOVE the older chat and oldest topic.
  await input.fill("chrono_order_kw");
  const options = palette.getByRole("option");
  await expect(
    palette.locator(`[role="option"][data-value$=":${newestRun.id}"]`),
  ).toBeVisible();
  const values = await options.evaluateAll((els) =>
    els.map((el) => el.getAttribute("data-value") ?? ""),
  );
  const msgIdx = values.findIndex((v) => v.endsWith(`:${newestRun.id}`));
  const newerChatIdx = values.findIndex((v) => v.endsWith(`:${newerChat.id}`));
  const oldTopicIdx = values.findIndex((v) => v.startsWith("topic:"));
  expect(msgIdx).toBe(0);
  expect(newerChatIdx).toBeGreaterThan(msgIdx);
  expect(oldTopicIdx).toBeGreaterThan(newerChatIdx);
  await expect(options.first().locator("time")).toBeVisible();

  // Switching to Agent tab: Agent B (latest conversation activity) must precede Agent A (edited settings only).
  await palette.getByRole("radio", { name: "Agent", exact: true }).click();
  await input.fill("时序排序 Agent");
  await expect(options).toHaveCount(2);
  await expect(options.nth(0)).toContainText("时序排序 Agent B");
  await expect(options.nth(1)).toContainText("时序排序 Agent A");
});
