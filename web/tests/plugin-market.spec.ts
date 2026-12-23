import { expect, test } from "@playwright/test";
import { createServer } from "node:http";
import { readFileSync } from "node:fs";

function serverUrl() {
  return (
    JSON.parse(
      readFileSync(
        process.env.LEVER_TEST_CONTEXT ?? "../output/e2e/context.json",
        "utf8",
      ),
    ) as { url: string }
  ).url;
}

test("Plugin Marketplace supports browsing official items, adding custom source, filtering, detail view, and sources drawer", async ({
  page,
}) => {
  // Start a local private index server to verify real end-to-end source discovery.
  const indexServer = createServer((req, res) => {
    if (req.url === "/team-index.json") {
      res.writeHead(200, { "Content-Type": "application/json" });
      res.end(
        JSON.stringify({
          schemaVersion: 1,
          name: "Team Internal Index",
          plugins: [
            {
              id: "team.release-radar",
              name: "Release Radar",
              version: "1.3.0",
              description: "Monitor team releases and CI checks from Lever.",
              author: "Release Team",
              capabilities: ["views", "eventSources"],
              primaryKind: "views",
              repoUrl: "https://git.example.test/team/release-radar.git",
              ref: "main",
              updatedAt: "2026-12-20",
              permissions: ["storage:plugin", "chat:compose"],
              hasLocalExec: true,
              readmeSummary:
                "Tracks rollout milestones and streams failure logs straight into chat.",
            },
          ],
        }),
      );
      return;
    }
    res.writeHead(404);
    res.end("not found");
  });
  await new Promise<void>((resolve) =>
    indexServer.listen(0, "127.0.0.1", () => resolve()),
  );
  const address = indexServer.address();
  const port = typeof address === "object" && address ? address.port : 0;
  const indexURL = `http://127.0.0.1:${port}/team-index.json`;

  try {
    await page.setViewportSize({ width: 1400, height: 860 });
    await page.goto(serverUrl());
    await page
      .getByRole("navigation", { name: "主导航" })
      .getByRole("button", { name: "插件", exact: true })
      .click();

    const plugins = page.getByRole("main", { name: "插件" });
    const nav = plugins.getByRole("navigation", { name: "插件" });

    // Open Marketplace from SecondarySidebar (Scheme A).
    await nav.getByRole("button", { name: /插件市场/ }).click();
    await expect(
      plugins.getByRole("heading", { name: "插件市场", exact: true }),
    ).toBeVisible();
    await expect(plugins.getByText("Workbench Desk")).toBeVisible();

    // Add custom source via smart single-input dialog.
    await plugins
      .getByRole("button", { name: "添加插件源", exact: true })
      .click();
    const addDialog = page.getByRole("dialog", { name: "添加插件源" });
    await addDialog.getByLabel("插件源地址").fill(indexURL);
    await expect(
      addDialog.getByText("HTTPS / HTTP 静态索引源（JSON）"),
    ).toBeVisible();
    await addDialog.getByRole("button", { name: "添加并同步" }).click();
    await expect(addDialog).toBeHidden();

    // Custom source chip and discovered plugin appear immediately.
    await expect(
      plugins.getByRole("button", { name: /Team Internal Index/ }),
    ).toBeVisible();
    await expect(plugins.getByText("Release Radar")).toBeVisible();

    // Filter to custom source and open in-canvas detail page.
    await plugins.getByRole("button", { name: /Team Internal Index/ }).click();
    await expect(plugins.getByText("Workbench Desk")).toBeHidden();
    await plugins.getByRole("button", { name: "Release Radar" }).click();
    await expect(
      plugins.getByRole("heading", { name: "Release Radar" }),
    ).toBeVisible();
    await expect(
      plugins.getByText(
        "Tracks rollout milestones and streams failure logs straight into chat.",
      ),
    ).toBeVisible();
    await plugins.getByRole("button", { name: "返回插件市场" }).click();

    // Open Sources slide-over drawer, toggle mirror preference, and remove custom source.
    await plugins.getByRole("button", { name: /插件源 \(/ }).click();
    const drawer = page.getByRole("dialog", { name: "管理插件源" });
    await expect(drawer).toBeVisible();
    await expect(drawer.getByText("Team Internal Index")).toBeVisible();

    const mirrorSwitch = drawer.getByRole("switch", { name: "国内镜像加速" });
    await mirrorSwitch.click();
    await expect(mirrorSwitch).toBeChecked();

    await drawer
      .getByRole("button", { name: "移除 Team Internal Index" })
      .click();
    await drawer.getByRole("button", { name: "确认移除" }).click();
    await expect(drawer.getByText("Team Internal Index")).toBeHidden();
    await drawer.getByRole("button", { name: "关闭" }).click();
    await expect(drawer).toBeHidden();
  } finally {
    await new Promise<void>((resolve) => indexServer.close(() => resolve()));
  }
});
