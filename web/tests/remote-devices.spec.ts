import { expect, test } from "@playwright/test";
import { readFileSync } from "node:fs";
import { openSettings } from "./openSettings";

test("remote settings omit local-only section, control agent visibility via exposure scope, and hide direct LAN approval toggle", async ({
  page,
}) => {
  const fixture = JSON.parse(
    readFileSync(
      process.env.LEVER_TEST_CONTEXT ?? "../output/e2e/context.json",
      "utf8",
    ),
  ) as { url: string; scope: string };
  const fixtureURL = new URL(fixture.url);
  const token = new URLSearchParams(fixtureURL.hash.slice(1)).get("token");
  const host = async (path: string, body: unknown) => {
    const response = await page.request.post(
      fixtureURL.origin + "/api" + path,
      {
        headers: { Authorization: "Bearer " + token },
        data: body,
      },
    );
    expect(response.ok(), await response.text()).toBeTruthy();
    return response.json();
  };

  const agent = await host("/agents", {
    name: "Exposure Scope Agent",
    profile: {
      provider: "codex",
      permission: "ask",
      roots: [{ id: "test", path: fixture.scope }],
      primaryRootId: "test",
    },
  });
  let directScope: { hubId: string; spaceId: string } | undefined;
  try {
    await page.goto(fixture.url);
    await expect(page.locator(".navigation-settings-compact")).toHaveCount(0);
    await openSettings(page);
    await page
      .getByRole("navigation", { name: "设置分类" })
      .getByRole("button", { name: "远程与设备" })
      .click();
    await expect(
      page.getByRole("heading", { name: "远程与设备" }),
    ).toBeVisible();
    await expect(page.getByText("尚未登录 Lever Cloud")).toBeVisible();
    await expect(page.getByRole("button", { name: "前往登录" })).toBeVisible();

    // Standalone "仅本机可见" group (Agent/Chat dropdowns) must not exist.
    await expect(page.getByText("仅本机可见", { exact: true })).toHaveCount(0);
    await expect(
      page.getByRole("combobox", { name: "选择要设置的对话" }),
    ).toHaveCount(0);

    // Agent visibility is controlled directly under "本机开放与权限" -> "开放的 Agent".
    await expect(page.getByText("本机开放与权限")).toBeVisible();
    await expect(
      page.getByText("开放的 Agent", { exact: true }),
    ).toBeVisible();
    await page.getByRole("radio", { name: "仅选定 Agent" }).click();
    const agentSwitch = page.getByRole("switch", {
      name: "开放 Exposure Scope Agent",
    });
    await expect(agentSwitch).toBeVisible();
    await expect(agentSwitch).not.toBeChecked();
    await agentSwitch.click();
    await expect(agentSwitch).toBeChecked();

    // Issue a direct LAN pairing ticket so directBinding is active.
    const ticket = (await host("/remote", { action: "lan_ticket" })) as {
      scope: { hubId: string; spaceId: string };
    };
    directScope = ticket.scope;
    await page.reload();
    await openSettings(page);
    await page
      .getByRole("navigation", { name: "设置分类" })
      .getByRole("button", { name: "远程与设备" })
      .click();
    await expect(page.getByText("本机开放与权限")).toBeVisible();
    // Direct LAN QR pairing auto-pairs and must not display secondary host confirmation toggle.
    await expect(
      page.getByRole("switch", { name: "新设备接入需本机确认" }),
    ).toHaveCount(0);
    await expect(page.getByText("仅本机可见", { exact: true })).toHaveCount(0);
  } finally {
    if (directScope) {
      await host("/remote", { action: "unpair", scope: directScope }).catch(
        () => {},
      );
    }
    await page.request
      .delete(fixtureURL.origin + "/api/agents/" + agent.id, {
        headers: { Authorization: "Bearer " + token },
      })
      .catch(() => {});
  }
});

test("unified Me popover anchors Settings at bottom and decouples Account from Remote & Devices", async ({
  page,
}) => {
  const fixture = JSON.parse(
    readFileSync(
      process.env.LEVER_TEST_CONTEXT ?? "../output/e2e/context.json",
      "utf8",
    ),
  ) as { url: string; scope: string };

  await page.route("**/api/remote", async (route) => {
    const req = route.request();
    if (req.method() !== "POST") {
      await route.continue();
      return;
    }
    let body: { action?: string } = {};
    try {
      body = req.postDataJSON() as { action?: string };
    } catch {
      await route.continue();
      return;
    }
    if (body.action === "cloud_status") {
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({
          enabled: true,
          signedIn: true,
          controlPlaneUrl: "https://api.lever.wang",
          email: "member@example.com",
          displayName: "alfredxw",
          createdAt: "2026-11-01T00:00:00Z",
          accountId: "acc_01kf9876543219c4d",
          deviceId: "dev_mac_01",
          registered: true,
          isRoot: true,
          endorsed: true,
          online: true,
          transport: "ws",
          relayId: "tokyo-1",
          entitlements: {
            plan: "free",
            status: "active",
            maxOnlineHosts: 2,
            maxDevices: 5,
            monthlyRelayBytes: 5 * 1024 * 1024 * 1024,
            usedBytesIn: 1_900_000,
            usedBytesOut: 1_000_000,
            checkoutEnabled: true,
            portalEnabled: false,
          },
          devices: [
            {
              id: "dev_mac_01",
              name: "MacBook Pro",
              platform: "darwin",
              role: "workstation",
              isRoot: true,
              online: true,
              verifiedEndorsed: true,
              current: true,
            },
            {
              id: "dev_ios_01",
              name: "iPhone 16 Pro",
              platform: "ios",
              role: "controller",
              isRoot: false,
              online: false,
              verifiedEndorsed: true,
              current: false,
            },
          ],
          identities: [
            {
              provider: "email",
              email: "member@example.com",
              createdAt: "2026-11-01T00:00:00Z",
            },
            {
              provider: "github",
              email: "member@example.com",
              createdAt: "2026-11-02T00:00:00Z",
            },
          ],
          sessions: [
            {
              id: "sess_1",
              deviceName: "MacBook Pro",
              devicePlatform: "darwin",
              userAgent: "Lever-Desktop/0.6.0 (darwin)",
              accessExpiresAt: "2026-12-20T00:00:00Z",
              refreshExpiresAt: "2027-01-10T00:00:00Z",
              createdAt: "2026-12-10T00:00:00Z",
              current: true,
            },
            {
              id: "sess_2",
              deviceName: "Chrome Web",
              devicePlatform: "web_ephemeral",
              userAgent: "Mozilla/5.0 Chrome/131.0",
              accessExpiresAt: "2026-12-18T00:00:00Z",
              refreshExpiresAt: "2026-12-21T00:00:00Z",
              ephemeral: true,
              createdAt: "2026-12-14T00:00:00Z",
              current: false,
            },
          ],
        }),
      });
      return;
    }
    if (body.action === "cloud_providers") {
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({
          emailOtp: true,
          oauth: [
            { id: "github", name: "GitHub", webFlow: true },
            { id: "google", name: "Google", webFlow: true },
            { id: "apple", name: "Apple", webFlow: true },
          ],
        }),
      });
      return;
    }
    await route.continue();
  });

  await page.goto(fixture.url);

  const nav = page.getByRole("navigation", { name: "主导航" });
  const meTrigger = nav.locator(".navigation-account-trigger");
  await expect(meTrigger).toBeVisible();
  await expect(meTrigger).toContainText("alfredxw");
  await expect(nav.locator(".navigation-settings-compact")).toHaveCount(0);

  await meTrigger.click();
  const popover = page.locator(".cloud-account-popover");
  await expect(popover).toBeVisible();
  await expect(popover.getByText("根设备")).toHaveCount(0);
  await expect(popover.getByRole("button", { name: "立即同步状态" })).toHaveCount(1);
  // Bottom-most menu item must be Settings.
  const menuItems = popover.locator(".cloud-pop-menu-item");
  await expect(menuItems.last()).toHaveAccessibleName("设置");

  // Jump into Account settings via popover.
  await popover.getByRole("button", { name: "账号与安全" }).click();
  await expect(page.locator("#settings-section-account")).toHaveText("账号");
  await expect(
    page.getByRole("heading", { name: "登录方式", exact: true }),
  ).toBeVisible();
  await expect(page.getByText("邮箱验证码")).toBeVisible();
  await expect(page.getByText("GitHub")).toBeVisible();
  await expect(page.getByText("Google")).toBeVisible();
  await expect(page.getByText("Apple")).toBeVisible();
  // Removed redundant permanent reauth row and sessions-vs-devices apology row.
  await expect(page.getByText("敏感操作二次验证")).toHaveCount(0);
  await expect(page.getByText("会话与设备说明")).toHaveCount(0);
  // Structured 3-column quota card.
  await expect(page.getByText("本月云端中继流量")).toBeVisible();
  await expect(page.getByText("已登记设备")).toBeVisible();
  await expect(page.getByText("同时在线宿主机")).toBeVisible();

  // Jump to Remote & Devices via Account header shortcut.
  await page.getByRole("button", { name: "前往远程与设备" }).click();
  await expect(page.locator("#settings-section-remoteDevices")).toHaveText(
    "远程与设备",
  );
  await expect(page.getByLabel("实时连接通道概览")).toBeVisible();
  await expect(page.getByRole("button", { name: "账号与额度" })).toBeVisible();
  // No duplicate account billing / profile controls on Remote & Devices.
  await expect(page.getByRole("button", { name: "升级 Pro" })).toHaveCount(0);

  // Cloud relay preferences now live inside Advanced Relay collapsible.
  await page.getByRole("button", { name: /高级中继与自托管通道/ }).click();
  await expect(page.getByText("Lever Cloud 中继偏好")).toBeVisible();
  await expect(page.getByLabel("首选区域（可选）")).toBeVisible();
});
