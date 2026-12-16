import { test, expect } from "@playwright/test";
import { readFileSync } from "node:fs";
import type { Agent, DelegationSettings } from "../src/api/types.gen";
import { openSettings } from "./openSettings";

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

test("Agent delegation policy defaults to off, supports global default and per-Agent all/selected modes without default confirmation", async ({
  page,
}) => {
  test.setTimeout(90_000);
  const { url, scope } = context();
  await page.goto(url);

  const createViaAPI = async (
    name: string,
    extra: Partial<Agent["profile"]> = {},
  ): Promise<Agent> => {
    const res = await page.request.post("/api/agents", {
      data: {
        name,
        profile: {
          provider: "codex",
          model: "",
          permission: "ask",
          instructions: "",
          roots: [{ id: "root", path: scope }],
          primaryRootId: "root",
          skills: [],
          delegations: [],
          ...extra,
        },
      },
    });
    expect(res.ok()).toBeTruthy();
    return (await res.json()) as Agent;
  };

  try {
    const lead = await createViaAPI("委派主控测试");
    const helper = await createViaAPI("委派助手测试", {
      description: "负责排查与验证",
    });

    await page.reload();
    const sidebar = page.locator("#agent-sidebar");
    await sidebar
      .getByRole("button", { name: `打开 ${lead.name} 的配置` })
      .click();

    const policyGroup = page.getByRole("radiogroup", { name: "委派模式" });
    // 1. Newly created Agent defaults to 关闭 (none).
    await expect(
      policyGroup.getByRole("radio", { name: "关闭", exact: true }),
    ).toBeChecked();

    // 2. Switching to 仅选定 Agent and checking a collaborator defaults confirm to OFF (unchecked).
    await policyGroup.getByRole("radio", { name: "仅选定 Agent" }).click();
    const helperCheckbox = page.getByRole("checkbox", { name: helper.name });
    await expect(helperCheckbox).toBeVisible();
    await helperCheckbox.click();
    await expect(helperCheckbox).toBeChecked();

    const confirmSwitch = page
      .locator(".profile-delegation", { hasText: helper.name })
      .getByRole("switch");
    await expect(confirmSwitch).toBeVisible();
    await expect(confirmSwitch).not.toBeChecked();

    // 3. Switching to 全部 Agent（含新增）automatically includes newly created Agents and respects acceptDelegations.
    await policyGroup
      .getByRole("radio", { name: "全部 Agent（含新增）" })
      .click();
    const waitModeGroup = page.getByRole("radiogroup", {
      name: "委派等待方式",
    });
    await expect(
      waitModeGroup.getByRole("radio", { name: "跟随全局", exact: true }),
    ).toBeChecked();
    const savedWaitMode = page.waitForResponse(
      (resp) =>
        resp.url().endsWith(`/api/agents/${lead.id}`) &&
        resp.request().method() === "PUT",
    );
    await waitModeGroup.getByRole("radio", { name: "按需等待", exact: true }).click();
    expect((await savedWaitMode).ok()).toBeTruthy();
    await expect(
      waitModeGroup.getByRole("radio", { name: "按需等待", exact: true }),
    ).toBeChecked();
    const profileForm = page.locator(".profile-form");
    await expect(
      profileForm.getByText(helper.name, { exact: true }),
    ).toBeVisible();

    const late = await createViaAPI("后建协作测试");
    await expect(
      profileForm.getByText(late.name, { exact: true }),
    ).toBeVisible();

    // Disable acceptDelegations on helper -> removed from lead's eligible chips.
    await sidebar
      .getByRole("button", { name: `打开 ${helper.name} 的配置` })
      .click();
    const acceptSwitch = page.getByRole("switch", {
      name: "允许被其他 Agent 委派",
    });
    await expect(acceptSwitch).toBeChecked();
    const savedHelper = page.waitForResponse(
      (resp) =>
        resp.url().endsWith(`/api/agents/${helper.id}`) &&
        resp.request().method() === "PUT",
    );
    await acceptSwitch.click();
    await expect(acceptSwitch).not.toBeChecked();
    expect((await savedHelper).ok()).toBeTruthy();

    await sidebar
      .getByRole("button", { name: `打开 ${lead.name} 的配置` })
      .click();
    await expect(
      profileForm.getByText(late.name, { exact: true }),
    ).toBeVisible();
    await expect(
      profileForm.getByText(helper.name, { exact: true }),
    ).toHaveCount(0);

    // 4. Global setting: 新建 Agent 默认委派协作 -> 全部 Agent（含新增）applies to unconfigured Agents.
    await openSettings(page);
    const globalPolicy = page.getByRole("radiogroup", {
      name: "新建 Agent 默认委派协作",
    });
    await expect(
      globalPolicy.getByRole("radio", { name: "默认关闭" }),
    ).toBeChecked();
    const savedSettings = page.waitForResponse(
      (resp) =>
        resp.url().endsWith("/api/settings/delegation") &&
        resp.request().method() === "PUT",
    );
    await globalPolicy
      .getByRole("radio", { name: "全部 Agent（含新增）" })
      .click();
    const settingsResp = await savedSettings;
    expect(settingsResp.ok()).toBeTruthy();
    const savedBody = (await settingsResp.json()) as DelegationSettings;
    expect(savedBody.defaultPolicy).toBe("all");
  } finally {
    await page.request.put("/api/settings/delegation", {
      data: {
        defaultPolicy: "none",
        visibility: "silent",
        chatMode: "single",
        waitMode: "async",
      },
    });
  }
});

test("Delegation defaults to quiet sidebar and unified Topic chat, and supports 3-tier visibility and organization settings", async ({
  page,
}) => {
  test.setTimeout(90_000);
  const { url, scope } = context();
  await page.goto(url);

  const createViaAPI = async (
    name: string,
    extra: Partial<Agent["profile"]> = {},
  ): Promise<Agent> => {
    const res = await page.request.post("/api/agents", {
      data: {
        name,
        profile: {
          provider: "codex",
          model: "",
          permission: "ask",
          instructions: "",
          roots: [{ id: "root", path: scope }],
          primaryRootId: "root",
          skills: [],
          delegations: [],
          ...extra,
        },
      },
    });
    expect(res.ok()).toBeTruthy();
    return (await res.json()) as Agent;
  };

  try {
    await page.request.put("/api/settings/delegation", {
      data: {
        defaultPolicy: "none",
        visibility: "silent",
        chatMode: "single",
        waitMode: "async",
      },
    });

    const helper = await createViaAPI("静默协作者");
    const lead = await createViaAPI("静默主控", {
      delegationPolicy: "selected",
      delegations: [{ agentId: helper.id, confirm: false }],
    });

    // 1. Verify settings UI defaults (静默 + 统一对话) and 3-tier controls.
    await page.reload();
    await openSettings(page);
    const visibilityGroup = page.getByRole("radiogroup", {
      name: "委派会话侧栏显示",
    });
    await expect(
      visibilityGroup.getByRole("radio", { name: "静默", exact: true }),
    ).toBeChecked();
    const chatModeGroup = page.getByRole("radiogroup", {
      name: "委派对话组织方式",
    });
    await expect(
      chatModeGroup.getByRole("radio", { name: "统一对话", exact: true }),
    ).toBeChecked();
    const globalWaitGroup = page.getByRole("radiogroup", {
      name: "委派等待方式",
    });
    await expect(
      globalWaitGroup.getByRole("radio", { name: "后台异步", exact: true }),
    ).toBeChecked();

    // 2. Under default silent + single mode, delegate from lead -> helper stays quiet in sidebar,
    //    and clicking the delegation card opens the Topic side-by-side with back navigation.
    await page.getByRole("button", { name: "智能体", exact: true }).click();
    const sidebar = page.locator("#agent-sidebar");
    const helperGroup = sidebar.locator(`[data-agent-id="${helper.id}"]`);
    await sidebar.locator(`[data-agent-id="${lead.id}"] .agent-select`).click();
    const composer = page.locator(".chat-composer-wrap");
    const topicToggle = composer.getByRole("button", {
      name: "话题",
      exact: true,
    });
    if ((await topicToggle.getAttribute("aria-pressed")) === "true") {
      await topicToggle.click();
    }
    await composer
      .getByRole("textbox", { name: "发送消息", exact: true })
      .fill(`[delegate:${helper.id}] 审查默认静默委派`);
    await composer.getByRole("button", { name: "发送", exact: true }).click();

    const handoff = page
      .locator(".chat-panel:visible")
      .getByRole("button", { name: /静默协作者.*已完成.*打开会话/ });
    await expect(handoff).toBeVisible();

    // Helper must have NO sidebar activity sub-rows or unread indicator in silent mode.
    await expect(helperGroup.locator(".agent-activity-item")).toHaveCount(0);

    // Clicking the delegation card opens the Topic side-by-side with a back button.
    await handoff.click();
    const sideTopic = page
      .locator(".topic-conversation:visible")
      .filter({
        has: page.getByRole("button", {
          name: `返回 ${lead.name} 的委派消息`,
        }),
      });
    await expect(sideTopic).toBeVisible();

    // Switching to helper and opening Chat History discloses the quiet unified "委派" chat.
    await sidebar
      .locator(`[data-agent-id="${helper.id}"] .agent-select`)
      .click();
    await page.getByRole("button", { name: "最近对话", exact: true }).click();
    const showQuietBtn = page.getByRole("button", {
      name: "显示 1 个静默后台对话",
    });
    await expect(showQuietBtn).toBeVisible();
    await showQuietBtn.click();
    await expect(
      page.getByRole("dialog").getByText("委派", { exact: true }).first(),
    ).toBeVisible();
    await page.keyboard.press("Escape");

    // 3. Switch visibility to 仅运行中 (running) and chatMode to 按发起方 (bySender),
    //    verify active delegation appears in sidebar while running and vanishes cleanly after completion.
    await openSettings(page);
    const savedVis = page.waitForResponse(
      (resp) =>
        resp.url().endsWith("/api/settings/delegation") &&
        resp.request().method() === "PUT",
    );
    await page
      .getByRole("radiogroup", { name: "委派会话侧栏显示" })
      .getByRole("radio", { name: "仅运行中", exact: true })
      .click();
    expect((await savedVis).ok()).toBeTruthy();

    const savedMode = page.waitForResponse(
      (resp) =>
        resp.url().endsWith("/api/settings/delegation") &&
        resp.request().method() === "PUT",
    );
    await page
      .getByRole("radiogroup", { name: "委派对话组织方式" })
      .getByRole("radio", { name: "按发起方", exact: true })
      .click();
    expect((await savedMode).ok()).toBeTruthy();

    await page.getByRole("button", { name: "智能体", exact: true }).click();
    await sidebar.locator(`[data-agent-id="${lead.id}"] .agent-select`).click();
    const leadChatRes = await page.request.get("/api/overview");
    const ov = (await leadChatRes.json()) as {
      chats: { id: string; agentId: string; source: string }[];
    };
    const leadChat = ov.chats.find(
      (c) => c.agentId === lead.id && (!c.source || c.source === "user"),
    )!;

    // 3a. Verify a genuinely running delegation ([hang]) surfaces under helper in 仅运行中 mode,
    //     and disappears cleanly with no unread dot once stopped.
    const hangCalls = JSON.stringify([
      {
        name: "delegate_start",
        arguments: {
          agentId: helper.id,
          requestKey: "running-only-hang",
          task: "[hang] 仅运行中可见的长任务",
          autoWake: false,
        },
      },
    ]);
    await page.request.post("/api/messages", {
      data: {
        commandId: crypto.randomUUID(),
        chatId: leadChat.id,
        operation: "main",
        text: `[chat-context] ${hangCalls}`,
      },
    });
    await expect(helperGroup.locator(".agent-activity-item")).toHaveCount(1);
    const activeBar = page.getByRole("region", { name: "后台委派任务" });
    await expect(activeBar).toBeVisible();
    await activeBar.getByRole("button").first().click();
    await activeBar.getByRole("button", { name: "停止后台任务" }).click();
    await expect(helperGroup.locator(".agent-activity-item")).toHaveCount(0);

    // 3b. Verify an approval delegation surfaces while waiting and vanishes after inline approval.
    const approvalCalls = JSON.stringify([
      {
        name: "delegate_start",
        arguments: {
          agentId: helper.id,
          requestKey: "running-only-approval",
          task: "[approval] 审批后不留红点",
          autoWake: false,
        },
      },
    ]);
    await page.request.post("/api/messages", {
      data: {
        commandId: crypto.randomUUID(),
        chatId: leadChat.id,
        operation: "main",
        text: `[chat-context] ${approvalCalls}`,
      },
    });
    await expect(helperGroup.locator(".agent-activity-item")).toHaveCount(1);
    const approveBtn = page
      .locator(".chat-panel:visible")
      .getByRole("button", { name: "仅允许此操作" })
      .first();
    await expect(approveBtn).toBeVisible();
    await approveBtn.click();
    await expect(helperGroup.locator(".agent-activity-item")).toHaveCount(0);
  } finally {
    await page.request.put("/api/settings/delegation", {
      data: {
        defaultPolicy: "none",
        visibility: "silent",
        chatMode: "single",
        waitMode: "async",
      },
    });
  }
});
