import { expect, test } from "@playwright/test";
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

test("personal channel saves owner-only routes and reply preferences", async ({
  page,
}) => {
  const { url } = JSON.parse(
    readFileSync(
      process.env.LEVER_TEST_CONTEXT ?? "../output/e2e/context.json",
      "utf8",
    ),
  );
  const directory = mkdtempSync(join(tmpdir(), "personal-channel-ui-"));
  const name = "Personal channel fixture";
  writeFileSync(
    join(directory, "lever-plugin.json"),
    JSON.stringify({
      manifestVersion: 1,
      id: "example.personal-ui",
      name,
      version: "1",
      contributes: {
        channels: [
          {
            id: "personal",
            name,
            driver: "personal-stdio-v1",
            command: "bridge",
          },
        ],
      },
    }),
  );
  writeFileSync(join(directory, "bridge"), "#!/bin/sh\nexit 1\n", {
    mode: 0o700,
  });
  let id: string | undefined;
  try {
    await page.goto(url);
    await expect(
      page.getByRole("navigation", { name: "主导航" }),
    ).toBeVisible();
    const installed = await page.request.post("/api/plugins", {
      data: { directory },
    });
    expect(installed.ok()).toBe(true);
    id = (await installed.json()).id;
    await page
      .getByRole("navigation", { name: "主导航" })
      .getByRole("button", { name: "插件", exact: true })
      .click();
    const card = page.getByRole("group", { name, exact: true });
    const cardIcon = card.locator(".plugin-card-mark > img");
    await expect(cardIcon).toBeVisible();
    expect(
      await cardIcon.evaluate(
        (image: HTMLImageElement) => image.naturalWidth > 0,
      ),
    ).toBe(true);
    await card.getByRole("button").click();
    const detailIcon = page.locator(
      ".plugins-detail-identity .plugin-icon > img",
    );
    await expect(detailIcon).toBeVisible();
    expect(
      await detailIcon.evaluate(
        (image: HTMLImageElement) => image.naturalWidth > 0,
      ),
    ).toBe(true);
    await expect(page.getByText("仅本人可唤起", { exact: true })).toBeVisible();
    await expect(page.getByRole("button", { name: "扫码连接" })).toBeVisible();
    await expect(
      page.getByRole("button", { name: "保存", exact: true }),
    ).toHaveCount(0);
    const waitChannelSave = (
      match?: (body: Record<string, unknown>) => boolean,
    ) =>
      page.waitForResponse((response) => {
        if (
          !response.url().endsWith(`/api/plugins/${id}/channel`) ||
          response.request().method() !== "PUT" ||
          !response.ok()
        )
          return false;
        return !match || match(response.request().postDataJSON());
      });
    const routesSection = page.getByRole("region", { name: "指令与 Agent" });
    await expect(routesSection.getByText(/尚未绑定 Agent/)).toBeVisible();
    const picker = routesSection.getByRole("button", { name: "添加 Agent" });
    await picker.click();
    const firstOption = page.getByRole("option").first();
    await expect(firstOption).toBeVisible();
    const firstAgentName = (await firstOption.getAttribute("aria-label")) ?? "";
    expect(firstAgentName).not.toBe("");
    await firstOption.click();
    const firstInput = routesSection.getByPlaceholder("/agent /ai").first();
    await expect(firstInput).toBeFocused();
    await firstInput.fill("/审查 /agent /abc");
    await expect(
      page.getByRole("radio", { name: "单 Chat（话题分组）" }),
    ).toBeChecked();
    await expect(
      page.getByText(/每个 Agent 共用 1 个主 Chat/),
    ).toBeVisible();
    await page.getByRole("radio", { name: "多 Chat（按飞书会话）" }).click();
    await expect(
      page.getByText(/每个飞书私聊或群聊各自对应 1 个独立 Chat/),
    ).toBeVisible();

    // Bind the same Agent a second time with a different command and independent model.
    await picker.click();
    const sameAgentOption = page.getByRole("option", {
      name: firstAgentName,
      exact: true,
    });
    await expect(sameAgentOption).toBeVisible();
    await expect(sameAgentOption).toContainText("已绑定 /审查 /agent /abc");
    await sameAgentOption.click();
    const routeInputs = routesSection.getByPlaceholder("/agent /ai");
    await expect(routeInputs).toHaveCount(2);
    const secondInput = routeInputs.nth(1);
    await expect(secondInput).toBeFocused();
    const autoSecondCommand = await secondInput.inputValue();
    expect(autoSecondCommand).toMatch(/^\/.+/);
    expect(autoSecondCommand.toLowerCase()).not.toBe("/agent");

    // Duplicate commands across two bindings of the same Agent show inline errors on both.
    await secondInput.fill("/AGENT");
    await expect(routesSection.getByRole("alert")).toHaveCount(2);
    await expect(routesSection.getByRole("alert").first()).toContainText(
      "重复",
    );
    await secondInput.fill("/fast");
    await expect(routesSection.getByRole("alert")).toHaveCount(0);

    const firstRouteCard = routesSection.getByRole("group", {
      name: `${firstAgentName} /审查`,
    });
    const secondRouteCard = routesSection.getByRole("group", {
      name: `${firstAgentName} /fast`,
    });
    await expect(
      firstRouteCard.getByRole("radio", { name: "跟随 Agent" }),
    ).toBeChecked();
    await expect(
      secondRouteCard.getByRole("radio", { name: "跟随 Agent" }),
    ).toBeChecked();
    await firstRouteCard.getByRole("radio", { name: "指定模型" }).click();
    await firstRouteCard
      .getByRole("button", { name: "选择模型和运行时" })
      .click();
    const models = page.getByRole("dialog", { name: "选择模型和运行时" });
    await models.getByRole("radio", { name: "Codex", exact: true }).click();
    await models
      .getByRole("button", { name: "GPT Review", exact: true })
      .click();
    await models.getByRole("radio", { name: "高", exact: true }).click();

    // Per-route reply mode and overrides live inside the collapsible "更多回复设置" drawer.
    const firstOverridesBtn = firstRouteCard.getByRole("button", {
      name: /更多回复设置/,
    });
    const secondOverridesBtn = secondRouteCard.getByRole("button", {
      name: /更多回复设置/,
    });
    await expect(firstOverridesBtn).toHaveAttribute("aria-expanded", "false");
    await expect(firstOverridesBtn).toContainText("全部跟随全局");
    await firstOverridesBtn.click();
    await expect(firstOverridesBtn).toHaveAttribute("aria-expanded", "true");
    await expect(
      firstRouteCard.getByRole("radio", { name: "跟随全局" }).first(),
    ).toBeChecked();
    await firstRouteCard.getByRole("radio", { name: "直接发送" }).click();
    await firstRouteCard.getByRole("radio", { name: "单 Chat" }).click();
    await firstRouteCard.getByRole("button", { name: "原消息表情" }).click();
    await page.getByRole("option", { name: "关闭", exact: true }).click();
    await firstRouteCard.getByRole("radio", { name: "单独指定" }).first().click();
    await firstRouteCard.getByRole("radio", { name: "单独指定" }).nth(1).click();
    await firstRouteCard
      .getByLabel("自定义提示词", { exact: true })
      .fill("直接输出正文。");
    await firstRouteCard
      .getByRole("radio", { name: "带相关前文" })
      .click();
    await firstRouteCard
      .getByLabel("最多带入的前文条数", { exact: true })
      .fill("8");
    await expect(firstOverridesBtn).toContainText("6");
    await expect(firstOverridesBtn).toContainText("直接发送");
    await firstOverridesBtn.click();

    await secondOverridesBtn.click();
    await secondRouteCard.getByRole("radio", { name: "仅在 Lever" }).click();
    await expect(secondOverridesBtn).toContainText("仅在 Lever");
    await secondOverridesBtn.click();

    const replyRegion = page.getByRole("region", { name: "回复与上下文" });
    await replyRegion.getByRole("radio", { name: "引用回复" }).click();
    const receipts = page.getByRole("region", { name: "消息回执" });
    const reaction = receipts.getByRole("button", { name: "原消息表情" });
    const search = page.getByRole("combobox", { name: "搜索表情" });
    await expect(reaction).toHaveAccessibleDescription("关闭");
    await reaction.click();
    await expect(page.getByRole("option", { name: "收到" })).toBeVisible();
    await search.fill("处理");
    await expect(page.getByRole("option", { name: "处理中" })).toBeVisible();
    await search.press("Enter");
    await expect(reaction).toHaveAccessibleDescription("处理中");
    await replyRegion.getByLabel("渠道提示词", { exact: true }).fill("先给结论。");
    await replyRegion.getByRole("radio", { name: "仅本条和引用" }).click();
    await page.getByRole("radio", { name: "指定会话", exact: true }).click();
    const savedChatIds = waitChannelSave(
      (body) =>
        Array.isArray(body.chatIds) &&
        body.chatIds.length === 2 &&
        body.chatIds[0] === "111" &&
        body.chatIds[1] === "222",
    );
    await page.getByLabel("会话数字 ID（空格分隔）").fill("111 222");
    await savedChatIds;
    const view = await (
      await page.request.get(`/api/plugins/${id}/channel`)
    ).json();
    expect(view.state).toBe("signedOut");
    expect(view.settings).toMatchObject({
      chatIds: ["111", "222"],
      chatMode: "byChat",
      replyMode: "quote",
      reaction: "OnIt",
      threadReply: false,
      contextLimit: 0,
      prompt: "先给结论。",
      routes: [
        {
          enabled: true,
          commands: ["/审查", "/agent", "/abc"],
          selection: { provider: "codex", model: "gpt-review", effort: "high" },
          replyMode: "plain",
          chatMode: "single",
          reaction: "",
          signature: "",
          prompt: "直接输出正文。",
          contextLimit: 8,
        },
        {
          enabled: true,
          commands: ["/fast"],
          replyMode: "lever",
        },
      ],
    });
    expect(view.settings.routes[1].agentId).toBe(
      view.settings.routes[0].agentId,
    );
    expect(view.settings.routes[1].selection).toBeUndefined();
    const reopenSettings = async () => {
      await page.reload();
      await page
        .getByRole("navigation", { name: "主导航" })
        .getByRole("button", { name: "插件", exact: true })
        .click();
      if (!(await receipts.isVisible())) await card.getByRole("button").click();
    };
    await reopenSettings();
    await expect(reaction).toHaveAccessibleDescription("处理中");
    await expect(receipts.getByRole("textbox")).toHaveCount(0);
    await reaction.click();
    await page.getByRole("option", { name: "自定义表情" }).click();
    // Choosing custom reaction with an empty key does not overwrite the saved value.
    const unchanged = await (
      await page.request.get(`/api/plugins/${id}/channel`)
    ).json();
    expect(unchanged.settings.reaction).toBe("OnIt");
    const savedCustomEmoji = waitChannelSave(
      (body) => body.reaction === "YouAreTheBest",
    );
    await receipts
      .getByLabel("表情标识", { exact: true })
      .fill("YouAreTheBest");
    await savedCustomEmoji;
    await reopenSettings();
    await expect(
      page.getByRole("radio", { name: "多 Chat（按飞书会话）" }),
    ).toBeChecked();
    const savedSingle = waitChannelSave((body) => body.chatMode === "single");
    await page.getByRole("radio", { name: "单 Chat（话题分组）" }).click();
    await savedSingle;
    await expect(
      firstRouteCard.getByRole("button", { name: "选择模型和运行时" }),
    ).toContainText("Review");
    await expect(
      firstRouteCard.getByRole("button", { name: /更多回复设置/ }),
    ).toContainText("直接发送");
    await expect(
      secondRouteCard.getByRole("button", { name: /更多回复设置/ }),
    ).toContainText("仅在 Lever");
    await expect(
      secondRouteCard.getByRole("radio", { name: "跟随 Agent" }),
    ).toBeChecked();
    await expect(
      replyRegion.getByLabel("渠道提示词", { exact: true }),
    ).toHaveValue("先给结论。");
    await expect(receipts.getByLabel("表情标识", { exact: true })).toHaveValue(
      "YouAreTheBest",
    );
    // Reset all reply overrides on firstRouteCard back to inherit defaults.
    await firstRouteCard.getByRole("button", { name: /更多回复设置/ }).click();
    await expect(
      firstRouteCard.getByRole("radio", { name: "直接发送" }),
    ).toBeChecked();
    const savedResetOverrides = waitChannelSave(
      (body) =>
        Array.isArray(body.routes) &&
        body.routes[0]?.replyMode === undefined &&
        body.routes[0]?.chatMode === undefined &&
        body.routes[0]?.reaction === undefined &&
        body.routes[0]?.prompt === undefined,
    );
    await firstRouteCard
      .getByRole("button", { name: "恢复跟随全局", exact: true })
      .click();
    await savedResetOverrides;
    await firstRouteCard.getByRole("button", { name: /更多回复设置/ }).click();
    const savedInherit = waitChannelSave();
    await firstRouteCard.getByRole("radio", { name: "跟随 Agent" }).click();
    await savedInherit;
    const savedRemovedSecond = waitChannelSave(
      (body) => Array.isArray(body.routes) && body.routes.length === 1,
    );
    await secondRouteCard
      .getByRole("button", { name: `移除 ${firstAgentName} /fast 的指令` })
      .click();
    await savedRemovedSecond;
    const restored = await (
      await page.request.get(`/api/plugins/${id}/channel`)
    ).json();
    expect(restored.settings.routes).toHaveLength(1);
    expect(restored.settings.routes[0].selection).toBeUndefined();
    expect(restored.settings.reaction).toBe("YouAreTheBest");
    await reaction.click();
    const savedCleared = waitChannelSave();
    await page.getByRole("option", { name: "关闭", exact: true }).click();
    await savedCleared;
    const cleared = await (
      await page.request.get(`/api/plugins/${id}/channel`)
    ).json();
    expect(cleared.settings.reaction).toBe("");
    let legacy = false;
    let state = "preparing";
    await page.route(`**/api/plugins/${id}/channel`, async (route) => {
      const settings = { ...cleared.settings };
      if (legacy) {
        delete settings.prompt;
        delete settings.chatMode;
        delete settings.replyMode;
      }
      await route.fulfill({
        json: {
          ...cleared,
          state,
          settings,
          last: {
            command: "/agent",
            agentId: settings.routes[0].agentId,
            chatId: "fixture",
            sessionId: "fixture-topic",
            runId: "fixture-run",
            topic: true,
            chatName: "研发群",
            status: "sent",
            runStatus: "failed",
            contextReady: true,
            selection: { provider: "claude", model: "claude-review" },
            reaction: "DONE",
            reactionStatus: "ok",
          },
        },
      });
    });
    await expect(page.getByText(/正在准备插件运行环境/)).toBeVisible();
    await expect(
      page.getByRole("button", { name: "取消", exact: true }),
    ).toBeEnabled();
    state = "dependency";
    await expect(page.getByText(/运行环境准备失败/)).toBeVisible();
    await expect(page.getByRole("button", { name: "扫码连接" })).toBeEnabled();
    const last = page.getByRole("region", { name: "最近受理" });
    await expect(last).toContainText("研发群");
    await expect(last).toContainText("执行失败");
    await expect(last).toContainText("claude-review");
    await expect(last).toContainText("完成 · 飞书已确认");
    await expect(last).toContainText("失败通知已送达");
    await page.setViewportSize({ width: 390, height: 840 });
    const sidebar = page.getByRole("button", { name: "收起二级菜单" });
    if (await sidebar.isVisible()) await sidebar.click();
    await page
      .getByRole("heading", { name: "回复与上下文" })
      .scrollIntoViewIfNeeded();
    await expect(
      replyRegion.getByRole("radio", { name: "引用回复" }),
    ).toBeChecked();
    const scroll = page.locator(".plugins-scroll");
    expect(
      await scroll.evaluate((item) => item.scrollWidth <= item.clientWidth + 1),
    ).toBe(true);
    legacy = true;
    await expect(page.getByText(/当前后端使用旧版本/)).toBeVisible();
    await expect(page.getByRole("radio", { name: "指定模型" })).toHaveCount(0);
    await expect(
      page.getByRole("radio", { name: "单 Chat（话题分组）" }),
    ).toHaveCount(0);
    await expect(page.getByRole("radio", { name: "仅在 Lever" })).toHaveCount(
      0,
    );
  } finally {
    if (id) await page.request.delete(`/api/plugins/${id}`).catch(() => {});
    rmSync(directory, { force: true, recursive: true });
  }
});

test("builtin Larkx organizes slash commands first, live message listening second, and package third", async ({
  page,
}) => {
  const { url } = JSON.parse(
    readFileSync(
      process.env.LEVER_TEST_CONTEXT ?? "../output/e2e/context.json",
      "utf8",
    ),
  );
  await page.goto(url);
  await expect(page.getByRole("navigation", { name: "主导航" })).toBeVisible();
  const overview = (await (
    await page.request.get("/api/overview")
  ).json()) as {
    agents: Array<{
      id: string;
      name: string;
      archived?: boolean;
    }>;
  };
  const firstAgent =
    overview.agents.find((a) => !a.archived) ?? overview.agents[0];
  expect(firstAgent).toBeTruthy();
  const plugins = (await (await page.request.get("/api/plugins")).json()) as Array<{
    id: string;
    builtin?: boolean;
    manifest: { id: string };
  }>;
  const larkx = plugins.find(
    (p) => p.builtin && p.manifest.id === "lever.larkx",
  );
  expect(larkx).toBeTruthy();
  const larkxId = larkx!.id;

  await page
    .getByRole("navigation", { name: "主导航" })
    .getByRole("button", { name: "插件", exact: true })
    .click();
  const pluginNav = page.getByRole("navigation", { name: "插件" });
  await pluginNav.getByRole("button", { name: "Larkx", exact: true }).click();

  // 1. Signed-out onboarding view
  const signedOutTabs = page.getByRole("tab");
  await expect(signedOutTabs).toHaveCount(2);
  await expect(signedOutTabs.nth(0)).toContainText("开始连接");
  await expect(signedOutTabs.nth(0)).toHaveAttribute("aria-selected", "true");
  await expect(signedOutTabs.nth(1)).toContainText("插件包与能力");
  await expect(
    page.getByText("连接你的飞书个人号，解锁两项能力"),
  ).toBeVisible();
  await expect(page.getByRole("button", { name: "扫码连接" })).toBeVisible();
  // Verify dual-capability preview puts /commands first and message listening second.
  const capabilityTitles = page.locator(".larkx-use-card-title");
  await expect(capabilityTitles).toHaveCount(2);
  await expect(capabilityTitles.nth(0)).toContainText("/指令");
  await expect(capabilityTitles.nth(1)).toContainText("消息");

  // 2. Switch to mocked signed-in state with live messages & synced automations
  const nowSec = Math.floor(Date.now() / 1000);
  let channelSettings: Record<string, unknown> = {
    platform: "feishu",
    routes: [
      {
        agentId: firstAgent.id,
        commands: ["/agent"],
        enabled: true,
      },
    ],
    signature: "[Lever](https://alfredxw.github.io/lever/)",
    reaction: "OnIt",
    chatMode: "single",
    replyMode: "thread",
    threadReply: true,
    contextLimit: 20,
    chatIds: [],
    prompt: "",
    archive: {
      enabled: true,
      mentions: true,
      includeAll: false,
      directMessages: true,
      myReplies: true,
      retentionDays: 30,
      watchedChats: [],
      excludedChats: [],
    },
  };
  let automations: Array<Record<string, unknown>> = [
    {
      id: "auto-todos-1",
      name: "飞书待办与承诺整理",
      prompt:
        "检查 lever.larkx/messages --trigger mention,dm,my_reply 并调用 lever work-items create",
      enabled: true,
      trigger: {
        kind: "schedule",
        schedule: { intervalMinutes: 120 },
      },
      destination: { mode: "topic", agentId: firstAgent.id },
      notifyPolicy: "actionable",
      deliveryMode: "propose",
      workItem: false,
      pendingEvents: 0,
      nextAt: nowSec + 3600,
    },
    {
      id: "auto-custom-1",
      name: "线上告警跟进",
      prompt: "检查 lever.larkx/messages 中的告警讨论",
      enabled: true,
      sourceReady: true,
      pendingEvents: 0,
      trigger: {
        kind: "event",
        batchSize: 1,
        source: {
          pluginId: "lever.larkx",
          contributionId: "messages",
          config: { triggers: "watched_chat" },
        },
      },
      destination: { mode: "topic", agentId: firstAgent.id },
      notifyPolicy: "actionable",
      deliveryMode: "deliver",
      workItem: false,
    },
  ];
  const feedItems = [
    {
      id: "lever.larkx/messages/thread:7001:101",
      itemId: "thread:7001:101",
      source: "lever.larkx/messages",
      title: "产品需求评审群",
      description: "Group · 李华 · 6 msgs",
      summary: "@Alex 下午三点灰度方案可以帮忙确认一下字段吗？",
      updatedAt: nowSec - 180,
      meta: {
        chatId: "7001",
        chatName: "产品需求评审群",
        chatType: "group",
        triggers: ["mention"],
        messageCount: 6,
        lastSender: "李华",
        lastSenderIsMe: false,
        myLastReplyAt: nowSec - 900,
        otherLastMsgAt: nowSec - 180,
      },
    },
    {
      id: "lever.larkx/messages/dm:7002",
      itemId: "dm:7002",
      source: "lever.larkx/messages",
      title: "王敏",
      description: "DM · 我 · 3 msgs",
      summary: "我晚点把接口文档发给你，明天上午一起过一遍",
      updatedAt: nowSec - 1200,
      meta: {
        chatId: "7002",
        chatName: "王敏",
        chatType: "dm",
        triggers: ["dm", "my_reply"],
        messageCount: 3,
        lastSender: "Alex",
        lastSenderIsMe: true,
        myLastReplyAt: nowSec - 1200,
        otherLastMsgAt: nowSec - 2400,
      },
    },
    {
      id: "lever.larkx/messages/chat:7003",
      itemId: "chat:7003",
      source: "lever.larkx/messages",
      title: "告警播报群",
      description: "Group · Bot · 12 msgs",
      summary: "[P2] 测试环境队列积压恢复正常",
      updatedAt: nowSec - 2400,
      meta: {
        chatId: "7003",
        chatName: "告警播报群",
        chatType: "group",
        triggers: ["mention_all"],
        messageCount: 12,
        lastSender: "Bot",
        lastSenderIsMe: false,
        myLastReplyAt: 0,
        otherLastMsgAt: nowSec - 2400,
      },
    },
  ];
  const savedExcludedHistory: string[][] = [];
  const queryPayloads: Array<Record<string, unknown>> = [];
  const patchedAutomations: Array<{ id: string; enabled: boolean }> = [];
  const createdAutomations: Array<Record<string, unknown>> = [];

  await page.route(`**/api/plugins/${larkxId}/channel`, async (route) => {
    const req = route.request();
    if (req.method() === "PUT") {
      const next = req.postDataJSON() as Record<string, unknown>;
      channelSettings = next;
      const arch = (next.archive ?? {}) as { excludedChats?: string[] };
      savedExcludedHistory.push([...(arch.excludedChats ?? [])]);
    }
    await route.fulfill({
      json: {
        state: "online",
        region: "feishu",
        account: "Alex Chen",
        settings: channelSettings,
        last: {
          command: "/agent",
          agentId: firstAgent.id,
          chatId: "7001",
          chatName: "研发群",
          status: "sent",
          runStatus: "completed",
          contextReady: true,
          selection: { provider: "codex", model: "gpt-5" },
          reaction: "OnIt",
          reactionStatus: "ok",
        },
        archiveStats: {
          messages: 18,
          threads: 3,
          watchedThreads: 1,
          sizeBytes: 42 * 1024,
          latestMessageAt: nowSec - 180,
        },
      },
    });
  });

  await page.route("**/api/resources/query", async (route) => {
    const body = route.request().postDataJSON() as {
      source?: string;
      query?: string;
      params?: Record<string, string>;
    };
    queryPayloads.push(body);
    let filtered = [...feedItems];
    if (body.params?.trigger === "mention") {
      filtered = filtered.filter((item) =>
        item.meta.triggers.includes("mention"),
      );
    } else if (body.params?.trigger === "dm") {
      filtered = filtered.filter((item) => item.meta.triggers.includes("dm"));
    } else if (body.params?.state === "awaiting_me") {
      filtered = filtered.filter((item) => !item.meta.lastSenderIsMe);
    } else if (body.params?.state === "waiting_on") {
      filtered = filtered.filter((item) => item.meta.lastSenderIsMe);
    }
    if (body.query) {
      const q = body.query.toLowerCase();
      filtered = filtered.filter(
        (item) =>
          item.title.toLowerCase().includes(q) ||
          item.summary.toLowerCase().includes(q),
      );
    }
    await route.fulfill({
      json: {
        source: body.source ?? "lever.larkx/messages",
        items: filtered,
        total: filtered.length,
        hasMore: false,
        untrusted: true,
      },
    });
  });

  await page.route("**/api/references/resources/read**", async (route) => {
    await route.fulfill({
      json: {
        id: "lever.larkx/messages/thread:7001:101",
        title: "产品需求评审群",
        text: "李华: @Alex 下午三点灰度方案可以帮忙确认一下字段吗？\nAlex: 好的，我先看一下字段变更。",
        untrusted: true,
        nextOffset: 0,
      },
    });
  });

  await page.route("**/api/tasks/automations", async (route) => {
    if (route.request().method() === "POST") {
      const input = route.request().postDataJSON() as Record<string, unknown>;
      createdAutomations.push(input);
      const created = {
        ...input,
        id: `auto-created-${createdAutomations.length}`,
        enabled: true,
        sourceReady: true,
        pendingEvents: 0,
      };
      automations = [...automations, created];
      await route.fulfill({ status: 201, json: created });
      return;
    }
    await route.fulfill({ json: automations });
  });

  await page.route("**/api/tasks/automations/*", async (route) => {
    if (route.request().method() === "PATCH") {
      const patch = route.request().postDataJSON() as { enabled?: boolean };
      const id = route.request().url().split("/").pop() ?? "";
      if (typeof patch.enabled === "boolean") {
        patchedAutomations.push({ id, enabled: patch.enabled });
        automations = automations.map((plan) =>
          plan.id === id ? { ...plan, enabled: patch.enabled } : plan,
        );
      }
      const updated = automations.find((plan) => plan.id === id) ?? {};
      await route.fulfill({ json: updated });
      return;
    }
    await route.continue();
  });

  // Reload cleanly so React Query picks up mocked channel + automations without stale cache
  await page.reload();
  await page
    .getByRole("navigation", { name: "主导航" })
    .getByRole("button", { name: "插件", exact: true })
    .click();
  await page
    .getByRole("navigation", { name: "插件" })
    .getByRole("button", { name: "Larkx", exact: true })
    .click();

  // Verify compact connection strip
  await expect(page.getByText("飞书 · Alex Chen", { exact: true })).toBeVisible();
  await expect(page.getByText("仅本人可唤起", { exact: true })).toBeVisible();
  await expect(page.getByRole("button", { name: "暂停接收" })).toBeVisible();

  // Verify exact tab order: 指令唤起 (default) -> 消息监听 -> 插件包与能力
  const tabs = page.getByRole("tab");
  await expect(tabs).toHaveCount(3);
  await expect(tabs.nth(0)).toContainText("指令唤起");
  await expect(tabs.nth(0)).toHaveAttribute("aria-selected", "true");
  await expect(tabs.nth(1)).toContainText("消息监听");
  await expect(tabs.nth(1)).toHaveAttribute("aria-selected", "false");
  await expect(tabs.nth(2)).toContainText("插件包与能力");

  // Tab 1 (指令唤起): compact receipt, routes, unified messaging suffix, merged reply & scope, collapsed advanced settings
  const lastReceipt = page.getByRole("region", { name: "最近受理" });
  await expect(lastReceipt).toContainText("研发群");
  await expect(lastReceipt).toContainText("处理中 · 飞书已确认");
  await expect(lastReceipt).not.toContainText("[object Object]");
  await expect(page.getByRole("region", { name: "指令与 Agent" })).toBeVisible();
  const larkxRouteCard = page
    .getByRole("region", { name: "指令与 Agent" })
    .getByRole("group", { name: `${firstAgent.name} /agent` });
  const larkxOverridesBtn = larkxRouteCard.getByRole("button", {
    name: /更多回复设置/,
  });
  await expect(larkxOverridesBtn).toHaveAttribute("aria-expanded", "false");
  await expect(larkxOverridesBtn).toContainText("全部跟随全局");

  // Unified messaging suffix & outbound send suffix override are directly visible without opening advanced settings
  const suffixRegion = page.getByRole("region", { name: "发消息与统一后缀" });
  await expect(suffixRegion).toBeVisible();
  const unifiedSuffixInput = suffixRegion.getByLabel("统一发消息后缀", {
    exact: true,
  });
  await expect(unifiedSuffixInput).toHaveValue(
    "[Lever](https://alfredxw.github.io/lever/)",
  );
  const sendSuffixGroup = suffixRegion.locator(
    '[data-slot="toggle-group"][data-variant="segmented"]',
  );
  await expect(
    sendSuffixGroup.getByRole("radio", { name: "跟随统一后缀" }),
  ).toHaveAttribute("data-state", "on");
  await sendSuffixGroup.getByRole("radio", { name: "单独指定" }).click();
  const customSendSuffixInput = suffixRegion.getByLabel("自定义主动发消息后缀", {
    exact: true,
  });
  await expect(customSendSuffixInput).toBeVisible();
  await expect
    .poll(() => channelSettings.sendSignature)
    .toBe("");
  await customSendSuffixInput.fill("[官网](https://alfredxw.github.io/lever/)");
  await customSendSuffixInput.blur();
  await expect
    .poll(() => channelSettings.sendSignature)
    .toBe("[官网](https://alfredxw.github.io/lever/)");
  await sendSuffixGroup.getByRole("radio", { name: "跟随统一后缀" }).click();
  await expect(customSendSuffixInput).toHaveCount(0);
  await expect
    .poll(() => "sendSignature" in channelSettings)
    .toBe(false);

  await expect(page.getByText("回复方式与生效范围")).toBeVisible();
  // Verify segmented ToggleGroup uses concentric radii, symmetric inset, and pure-CSS active state.
  const replyModeGroup = page
    .getByRole("region", { name: "回复方式与生效范围" })
    .locator('[data-slot="toggle-group"][data-variant="segmented"]')
    .nth(1);
  await expect(
    replyModeGroup.locator('[data-slot="toggle-group-indicator"]'),
  ).toHaveCount(0);
  const initialGeometry = await replyModeGroup.evaluate((group) => {
    const active = group.querySelector<HTMLElement>(
      '[data-slot="toggle-group-item"][data-state="on"]',
    )!;
    const gs = getComputedStyle(group);
    const as = getComputedStyle(active);
    const gr = group.getBoundingClientRect();
    const ar = active.getBoundingClientRect();
    const border = parseFloat(gs.borderLeftWidth);
    return {
      outerRadius: parseFloat(gs.borderTopLeftRadius),
      innerRadius: parseFloat(as.borderTopLeftRadius),
      border,
      topGap: Math.round((ar.top - (gr.top + border)) * 10) / 10,
      bottomGap: Math.round((gr.bottom - border - ar.bottom) * 10) / 10,
      leftGap: Math.round((ar.left - (gr.left + border)) * 10) / 10,
    };
  });
  expect(initialGeometry.topGap).toBe(2);
  expect(initialGeometry.bottomGap).toBe(2);
  expect(initialGeometry.leftGap).toBe(2);
  expect(
    initialGeometry.outerRadius -
      initialGeometry.border -
      initialGeometry.topGap,
  ).toBe(initialGeometry.innerRadius);
  const leverOnlyRadio = replyModeGroup.getByRole("radio", {
    name: "仅在 Lever",
  });
  await leverOnlyRadio.click();
  await expect(leverOnlyRadio).toHaveAttribute("data-state", "on");
  const rightGap = await replyModeGroup.evaluate((group) => {
    const active = group.querySelector<HTMLElement>(
      '[data-slot="toggle-group-item"][data-state="on"]',
    )!;
    const gs = getComputedStyle(group);
    const gr = group.getBoundingClientRect();
    const ar = active.getBoundingClientRect();
    const border = parseFloat(gs.borderRightWidth);
    return Math.round((gr.right - border - ar.right) * 10) / 10;
  });
  expect(rightGap).toBe(2);
  await replyModeGroup.getByRole("radio", { name: "话题回复" }).click();
  const advancedTrigger = page.getByRole("button", { name: /高级回复调优/ });
  await expect(advancedTrigger).toHaveAttribute("aria-expanded", "false");
  await expect(page.getByLabel("渠道提示词", { exact: true })).toHaveCount(0);
  await advancedTrigger.click();
  await expect(advancedTrigger).toHaveAttribute("aria-expanded", "true");
  await expect(page.getByLabel("渠道提示词", { exact: true })).toBeVisible();

  // Raw event source schema should NOT be on Tab 1
  await expect(page.getByText("开发者参考：事件源字段定义")).toHaveCount(0);

  // Tab 2 (消息监听)
  await tabs.nth(1).click();
  await expect(tabs.nth(1)).toHaveAttribute("aria-selected", "true");
  await expect(page.getByText("最近收到", { exact: true })).toBeVisible();
  await expect(page.getByText("3 个", { exact: true })).toBeVisible();
  await expect(page.getByText("18 条", { exact: true })).toBeVisible();

  // Live message verification feed
  await expect(page.getByText("最近收到的消息")).toBeVisible();
  await expect(page.getByText("产品需求评审群")).toBeVisible();
  await expect(page.getByText("王敏")).toBeVisible();

  // Clicking a message row opens ExternalResourceDialog with full thread text
  await page.locator(".larkx-msg-main", { hasText: "产品需求评审群" }).click();
  const dialog = page.getByRole("dialog");
  await expect(dialog).toBeVisible();
  await expect(dialog).toContainText("灰度方案可以帮忙确认一下字段吗");
  await page.keyboard.press("Escape");
  await expect(dialog).toHaveCount(0);

  // Filter ToggleGroup queries backend with state=awaiting_me
  await page.getByRole("radio", { name: "待我回复" }).click();
  await expect
    .poll(() =>
      queryPayloads.some((p) => (p.params as Record<string, string>)?.state === "awaiting_me"),
    )
    .toBe(true);
  await expect(page.getByText("王敏")).toHaveCount(0);
  await page.getByRole("radio", { name: "全部" }).click();
  await expect(page.getByText("告警播报群")).toBeVisible();

  // One-click exclude chat + Undo toast
  await page
    .getByRole("button", { name: "排除会话 告警播报群" })
    .click({ force: true });
  await expect
    .poll(() => savedExcludedHistory.at(-1))
    .toEqual(["7003"]);
  await expect(
    page.locator(".larkx-msg-main", { hasText: "告警播报群" }),
  ).toHaveCount(0);
  await page.getByRole("button", { name: "撤销", exact: true }).click();
  await expect
    .poll(() => savedExcludedHistory.at(-1))
    .toEqual([]);
  await expect(
    page.locator(".larkx-msg-main", { hasText: "告警播报群" }),
  ).toBeVisible();

  // Synced automations: instant use cards + existing toggle + create preset + custom plan
  await expect(page.getByText("聊天输入框 @ 引用")).toBeVisible();
  await expect(page.getByText("对话里直接让 Agent 查飞书")).toBeVisible();
  await expect(page.getByText("线上告警跟进")).toBeVisible();
  await expect(page.getByText("自定义", { exact: true })).toHaveCount(2);

  // Toggle existing preset automation off via PATCH
  const todosSwitch = page.getByRole("switch", {
    name: "切换自动化 飞书待办与承诺整理",
  });
  await expect(todosSwitch).toBeChecked();
  await todosSwitch.click();
  await expect
    .poll(() => patchedAutomations.at(-1))
    .toEqual({ id: "auto-todos-1", enabled: false });

  // Enable an uncreated preset (消息助手) via POST
  const investigateRow = page
    .locator(".larkx-auto-row")
    .filter({ hasText: "消息助手" });
  await investigateRow.getByRole("button", { name: "启用场景" }).click();
  await expect.poll(() => createdAutomations.length).toBe(1);
  expect(createdAutomations[0]).toMatchObject({
    name: "消息助手",
    preRunHook: { kind: "larkx_assistant" },
  });
  expect(createdAutomations[0].trigger).toEqual({
    kind: "schedule", schedule: { intervalMinutes: 30 },
  });
  await expect(
    investigateRow.getByRole("switch", {
      name: "切换自动化 消息助手",
    }),
  ).toBeChecked();

  const digestRow = page.locator(".larkx-auto-row").filter({ hasText: "工作总结" });
  await digestRow.getByRole("button", { name: "启用场景" }).click();
  await expect(digestRow.getByRole("switch")).toBeChecked();
  expect(createdAutomations[1]).toMatchObject({
    name: "工作总结",
    preRunHook: { kind: "larkx_digest" },
    trigger: { kind: "schedule", schedule: { time: "19:00", weekdays: [1, 2, 3, 4, 5] } },
  });
  await expect(page.getByRole("button", { name: "启用场景" })).toHaveCount(0);

  // Collapsible collection rules & retention is collapsed by default
  const rulesTrigger = page.getByRole("button", { name: /收集范围与保留策略/ });
  await expect(rulesTrigger).toHaveAttribute("aria-expanded", "false");
  await rulesTrigger.click();
  await expect(rulesTrigger).toHaveAttribute("aria-expanded", "true");
  await expect(page.getByRole("button", { name: "清空归档" })).toBeVisible();

  // Tab 3 (插件包与能力): package info + collapsed event source developer schema
  await tabs.nth(2).click();
  await expect(tabs.nth(2)).toHaveAttribute("aria-selected", "true");
  const schemaBtn = page.getByRole("button", { name: /开发者参考：事件源字段定义/ });
  await expect(schemaBtn).toHaveAttribute("aria-expanded", "false");
  await schemaBtn.click();
  await expect(schemaBtn).toHaveAttribute("aria-expanded", "true");
  await expect(page.getByText("quietSeconds")).toBeVisible();

  // Responsive check at 390px viewport on both 指令唤起 and 消息监听
  await page.setViewportSize({ width: 390, height: 840 });
  const collapseBtn = page.getByRole("button", { name: "收起二级菜单" });
  if (await collapseBtn.isVisible()) await collapseBtn.click();
  const scroll = page.locator(".plugins-scroll");
  await tabs.nth(0).click();
  expect(
    await scroll.evaluate((item) => item.scrollWidth <= item.clientWidth + 1),
  ).toBe(true);
  await tabs.nth(1).click();
  expect(
    await scroll.evaluate((item) => item.scrollWidth <= item.clientWidth + 1),
  ).toBe(true);
});
