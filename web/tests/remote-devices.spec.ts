import { expect, test } from "@playwright/test";
import { readFileSync } from "node:fs";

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
    await page.getByRole("button", { name: "设置", exact: true }).click();
    await page
      .getByRole("navigation", { name: "设置分类" })
      .getByRole("button", { name: "远程与设备" })
      .click();
    await expect(
      page.getByRole("heading", { name: "远程与设备" }),
    ).toBeVisible();

    // Standalone "仅本机可见" group (Agent/Chat dropdowns) must not exist.
    await expect(page.getByText("仅本机可见", { exact: true })).toHaveCount(0);
    await expect(
      page.getByRole("combobox", { name: "选择要设置的对话" }),
    ).toHaveCount(0);

    // Agent visibility is controlled directly under "本机开放与权限" -> "开放的 Agent".
    await expect(page.getByText("本机开放与权限")).toBeVisible();
    await expect(page.getByText("开放的 Agent")).toBeVisible();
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
    await page.getByRole("button", { name: "设置", exact: true }).click();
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
