import { spawn } from "node:child_process";
import { mkdirSync, mkdtempSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { openSettings } from "./openSettings";
import { delimiter, join } from "node:path";
import { expect, test } from "@playwright/test";
import type { Agent, Catalog } from "../src/api/types.gen";

function context() {
  return JSON.parse(
    readFileSync(
      process.env.LEVER_TEST_CONTEXT ?? "../output/e2e/context.json",
      "utf8",
    ),
  ) as {
    url: string;
    bin: string;
    leverBinary: string;
    scope: string;
  };
}

async function startFreshServer() {
  const { bin, leverBinary } = context();
  const temp = mkdtempSync(join(tmpdir(), "lever-first-launch-"));
  const dataDir = join(temp, "data");
  const homeDir = join(temp, "home");
  mkdirSync(homeDir, { recursive: true });
  const ext = process.platform === "win32" ? ".exe" : "";
  const child = spawn(
    leverBinary,
    ["--data-dir", dataDir, "--listen", "127.0.0.1:0"],
    {
      env: {
        ...process.env,
        HOME: homeDir,
        USERPROFILE: homeDir,
        CODEX_HOME: join(homeDir, ".codex"),
        CLAUDE_CONFIG_DIR: join(homeDir, ".claude"),
        PATH: `${bin}${delimiter}${process.env.PATH}`,
        LEVER_CODEX_PATH: join(bin, `codex${ext}`),
        LEVER_CLAUDE_PATH: join(bin, `claude${ext}`),
        LEVER_ANTIGRAVITY_PATH: join(bin, `agy${ext}`),
        LEVER_PI_PATH: join(bin, `pi${ext}`),
        LEVER_DSH_PATH: join(bin, `dsh${ext}`),
      },
      stdio: ["ignore", "pipe", "pipe"],
    },
  );
  const url = await new Promise<string>((resolveUrl, reject) => {
    let stdout = "";
    let stderr = "";
    const timer = setTimeout(() => {
      reject(new Error(`Fresh lever server timed out: ${stderr}`));
    }, 30_000);
    child.stdout.on("data", (chunk) => {
      stdout += chunk.toString();
      const match = stdout.match(/Lever: (http[^\s]+)/);
      if (match) {
        clearTimeout(timer);
        resolveUrl(match[1]);
      }
    });
    child.stderr.on("data", (chunk) => {
      stderr += chunk.toString();
    });
    child.once("exit", (code) => {
      clearTimeout(timer);
      reject(new Error(`Fresh lever server exited early (${code}): ${stderr}`));
    });
  });
  return {
    url,
    close: async () => {
      child.kill("SIGTERM");
      await new Promise<void>((resolveClose) => {
        const timer = setTimeout(() => {
          child.kill("SIGKILL");
          resolveClose();
        }, 5_000);
        child.once("exit", () => {
          clearTimeout(timer);
          resolveClose();
        });
      });
      rmSync(temp, { recursive: true, force: true });
    },
  };
}

test("first launch offers Auto vs YOLO, applies across runtimes, and can be adjusted in Settings", async ({
  page,
}) => {
  test.setTimeout(90_000);
  const fresh = await startFreshServer();
  try {
    const earlyProviderRequests: string[] = [];
    const trackProviderRequest = (req: { url(): string }) => {
      const { pathname } = new URL(req.url());
      if (pathname === "/api/providers" || pathname.startsWith("/api/providers/")) {
        earlyProviderRequests.push(pathname);
      }
    };
    page.on("request", trackProviderRequest);

    await page.goto(fresh.url);
    const setupDialog = page.getByRole("dialog", { name: "选择默认权限模式" });
    await expect(setupDialog).toBeVisible();

    const radioGroup = setupDialog.getByRole("radiogroup", {
      name: "选择默认权限模式",
    });
    await expect(
      radioGroup.getByRole("radio", { name: /Auto/ }),
    ).toBeChecked();

    await page.waitForTimeout(200);
    await page.screenshot({
      path: "../output/e2e/permission-setup-light.png",
    });
    await page.emulateMedia({ colorScheme: "dark" });
    await expect(page.locator("html")).toHaveClass(/\bdark\b/);
    await page.waitForTimeout(250);
    await page.screenshot({
      path: "../output/e2e/permission-setup-dark.png",
    });
    await page.emulateMedia({ colorScheme: "light" });
    await expect(page.locator("html")).not.toHaveClass(/\bdark\b/);
    await page.waitForTimeout(200);

    // No external runtime probes (version/usage/models) may fire before first-run setup is confirmed.
    expect(earlyProviderRequests).toEqual([]);
    page.off("request", trackProviderRequest);

    // Choose YOLO on first launch.
    await radioGroup.getByRole("radio", { name: /YOLO/ }).click();
    await expect(
      radioGroup.getByRole("radio", { name: /YOLO/ }),
    ).toBeChecked();
    const saveSetup = page.waitForResponse(
      (res) =>
        res.url().endsWith("/api/settings/permissions") &&
        res.request().method() === "PUT",
    );
    await setupDialog.getByRole("button", { name: "开始使用" }).click();
    expect((await saveSetup).ok()).toBeTruthy();
    await expect(setupDialog).toBeHidden();

    // Starter Agent ("Lever") immediately reflects YOLO full access, and reload does not re-prompt.
    const composer = page.locator(".chat-composer-wrap:visible");
    await expect(
      composer.getByRole("button", { name: /^权限 · 完全访问/ }),
    ).toBeVisible();
    await page.reload();
    await expect(setupDialog).toHaveCount(0);
    await expect(
      composer.getByRole("button", { name: /^权限 · 完全访问/ }),
    ).toBeVisible();

    // Switching runtimes in Composer adopts each runtime's YOLO equivalent.
    const modelTrigger = composer.getByRole("button", {
      name: "选择模型和运行时",
    });
    const picker = page.getByRole("dialog", { name: "选择模型和运行时" });
    const rail = picker.getByRole("radiogroup", { name: "运行时", exact: true });

    await modelTrigger.click();
    await rail.getByRole("radio", { name: "Antigravity", exact: true }).click();
    await expect(
      composer.getByRole("button", { name: /^权限 · 极速/ }),
    ).toBeVisible();

    await rail.getByRole("radio", { name: "Claude Code", exact: true }).click();
    await expect(
      composer.getByRole("button", { name: /^权限 · 完全访问/ }),
    ).toBeVisible();

    await rail.getByRole("radio", { name: "Pi", exact: true }).click();
    await expect(
      composer.getByRole("button", { name: /^权限 · 完全访问/ }),
    ).toBeVisible();
    await page.keyboard.press("Escape");

    // Settings -> General shows YOLO and lets the user switch to Auto.
    await openSettings(page);
    const settingsPerm = page.getByRole("radiogroup", {
      name: "默认权限模式",
    });
    await expect(
      settingsPerm.getByRole("radio", { name: "YOLO", exact: true }),
    ).toBeChecked();
    await settingsPerm.scrollIntoViewIfNeeded();
    await page.screenshot({
      path: "../output/e2e/settings-permissions.png",
    });
    await page.emulateMedia({ colorScheme: "dark" });
    await expect(page.locator("html")).toHaveClass(/\bdark\b/);
    await page.waitForTimeout(250);
    await page.screenshot({
      path: "../output/e2e/settings-permissions-dark.png",
    });
    await page.emulateMedia({ colorScheme: "light" });
    await expect(page.locator("html")).not.toHaveClass(/\bdark\b/);

    const saveAuto = page.waitForResponse(
      (res) =>
        res.url().endsWith("/api/settings/permissions") &&
        res.request().method() === "PUT",
    );
    await settingsPerm.getByRole("radio", { name: "Auto", exact: true }).click();
    expect((await saveAuto).ok()).toBeTruthy();
    await expect(
      settingsPerm.getByRole("radio", { name: "Auto", exact: true }),
    ).toBeChecked();

    // After switching to Auto, Composer reflects Auto equivalents across runtimes.
    await page.getByRole("button", { name: "智能体", exact: true }).click();
    await expect(
      composer.getByRole("button", { name: /^权限 · 自动接受编辑/ }),
    ).toBeVisible();

    await modelTrigger.click();
    await rail.getByRole("radio", { name: "Codex", exact: true }).click();
    await expect(
      composer.getByRole("button", { name: /^权限 · 代我审批/ }),
    ).toBeVisible();

    await rail.getByRole("radio", { name: "Claude Code", exact: true }).click();
    await expect(
      composer.getByRole("button", { name: /^权限 · 自动/ }),
    ).toBeVisible();

    await rail.getByRole("radio", { name: "Antigravity", exact: true }).click();
    await expect(
      composer.getByRole("button", { name: /^权限 · 自动/ }),
    ).toBeVisible();
  } finally {
    await fresh.close();
  }
});

test("model switching maps effort by user habit (Carbon high / Neon xhigh -> GPT max, ultra separate)", async ({
  page,
}) => {
  test.setTimeout(60_000);
  const { url, scope } = context();

  const agyCatalog: Catalog = {
    provider: "antigravity",
    defaultPermission: "auto",
    permissions: [
      { id: "request-review", name: "", mode: "request_review" },
      { id: "default", name: "", mode: "ask" },
      { id: "auto", name: "", mode: "auto" },
      { id: "turbo", name: "", mode: "full_access" },
    ],
    capabilities: {
      steering: false,
      images: true,
      files: true,
      multiRoot: true,
      mcp: true,
      skills: true,
      resume: true,
    },
    models: [
      {
        id: "gemini-carbon",
        name: "Gemini Carbon",
        default: true,
        efforts: ["low", "medium", "high"],
        defaultEffort: "medium",
        fast: false,
      },
      {
        id: "gemini-neon",
        name: "Gemini Neon",
        default: false,
        efforts: ["low", "medium", "high", "xhigh"],
        defaultEffort: "medium",
        fast: false,
      },
    ],
  };

  const codexCatalog: Catalog = {
    provider: "codex",
    defaultPermission: "auto_review",
    permissions: [
      { id: "ask", name: "", mode: "ask" },
      { id: "auto_review", name: "", mode: "auto" },
      { id: "full_access", name: "", mode: "full_access" },
    ],
    capabilities: {
      steering: true,
      images: true,
      files: true,
      multiRoot: true,
      mcp: true,
      skills: true,
      resume: true,
    },
    models: [
      {
        id: "gpt-6",
        name: "GPT-6",
        default: true,
        efforts: ["low", "medium", "high", "xhigh", "max", "ultra"],
        defaultEffort: "medium",
        fast: true,
      },
      {
        id: "gpt-6-pro",
        name: "GPT-6 Pro",
        default: false,
        efforts: ["low", "medium", "high", "xhigh", "max", "ultra"],
        defaultEffort: "medium",
        fast: true,
      },
    ],
  };

  await page.route("**/api/providers/antigravity/models*", (route) =>
    route.fulfill({ json: agyCatalog }),
  );
  await page.route("**/api/providers/codex/models*", (route) =>
    route.fulfill({ json: codexCatalog }),
  );

  await page.goto(url);
  await page.waitForURL((address) => !address.hash);

  const created = await page.request.post("/api/agents", {
    data: {
      name: "Effort Habit Agent",
      profile: {
        provider: "antigravity",
        model: "gemini-carbon",
        permission: "auto",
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

  const composer = page.locator(".chat-composer-wrap:visible");
  const trigger = composer.getByRole("button", { name: "选择模型和运行时" });
  const picker = page.getByRole("dialog", { name: "选择模型和运行时" });
  const efforts = picker.getByRole("radiogroup", { name: "推理强度" });
  const rail = picker.getByRole("radiogroup", { name: "运行时", exact: true });

  // 1. Start on Carbon -> choose Carbon's top effort (high).
  await trigger.click();
  await efforts.getByRole("radio", { name: "高", exact: true }).click();
  await expect(trigger).toContainText("Carbon高");
  await expect(trigger).toHaveAttribute("title", "Antigravity · Gemini Carbon");

  // 2. Same provider: Carbon (high, top) -> Neon (top=xhigh) => xhigh!
  await trigger.click();
  await picker.getByRole("button", { name: "Gemini Neon", exact: true }).click();
  await expect(
    efforts.getByRole("radio", { name: "更高", exact: true }),
  ).toBeChecked();
  await expect(trigger).toContainText("Neon更高");
  await expect(trigger).toHaveAttribute("title", "Antigravity · Gemini Neon");

  // 3. Same provider: Neon (xhigh, top) -> Carbon (top=high) => high!
  await picker
    .getByRole("button", { name: "Gemini Carbon", exact: true })
    .click();
  await expect(
    efforts.getByRole("radio", { name: "高", exact: true }),
  ).toBeChecked();
  await expect(trigger).toContainText("Carbon高");

  // 4. Cross-provider: Carbon (high, top) -> Codex GPT-6 (max + ultra) => max (NOT high, NOT ultra)!
  await rail.getByRole("radio", { name: "Codex", exact: true }).click();
  await expect(
    efforts.getByRole("radio", { name: "最大", exact: true }),
  ).toBeChecked();
  await expect(trigger).toContainText("6最大");
  await expect(trigger).toHaveAttribute("title", "Codex · GPT-6");

  // 5. Explicit ultra stays ultra on another model with ultra, and steps down to xhigh on Neon.
  await efforts.getByRole("radio", { name: "极高", exact: true }).click();
  await expect(trigger).toContainText("6极高");
  await trigger.click();
  await picker.getByRole("button", { name: "GPT-6 Pro", exact: true }).click();
  await expect(
    efforts.getByRole("radio", { name: "极高", exact: true }),
  ).toBeChecked();

  // Switch back to Antigravity Neon via Favorites -> ultra steps down to Neon's ceiling (xhigh).
  await page.evaluate(() => {
    localStorage.setItem("lever:starred-models:antigravity", '["gemini-neon"]');
  });
  await page.keyboard.press("Escape");
  await trigger.click();
  await rail.getByRole("radio", { name: "收藏", exact: true }).click();
  await picker
    .getByRole("button", { name: "Gemini Neon · Antigravity", exact: true })
    .click();
  await expect(
    efforts.getByRole("radio", { name: "更高", exact: true }),
  ).toBeChecked();
  await expect(trigger).toContainText("Neon更高");
});

test("model picker adapts speed controls per provider, model, and subscription", async ({
  page,
}) => {
  const { url, scope } = context();

  const codexCatalog: Catalog = {
    provider: "codex",
    defaultPermission: "auto_review",
    permissions: [
      { id: "ask", name: "", mode: "ask" },
      { id: "auto_review", name: "", mode: "auto" },
      { id: "full_access", name: "", mode: "full_access" },
    ],
    capabilities: {
      steering: true,
      images: true,
      files: true,
      multiRoot: true,
      mcp: true,
      skills: true,
      resume: true,
    },
    models: [
      {
        id: "gpt-6.2-sol",
        name: "GPT-6.2 Sol",
        default: true,
        efforts: ["low", "medium", "high", "xhigh"],
        defaultEffort: "high",
        fast: true,
        speeds: ["fast", "ultrafast"],
      },
      {
        id: "gpt-6-astra",
        name: "GPT-6 Astra",
        default: false,
        efforts: ["low", "medium", "high"],
        defaultEffort: "medium",
        fast: true,
        speeds: ["fast"],
      },
      {
        id: "gpt-standard",
        name: "GPT Standard",
        default: false,
        efforts: ["low", "medium"],
        defaultEffort: "low",
        fast: false,
      },
    ],
  };

  let claudeHasFastSubscription = true;
  const makeClaudeCatalog = (): Catalog => ({
    provider: "claude",
    defaultPermission: "auto",
    fastUnavailable: claudeHasFastSubscription ? undefined : "subscription",
    permissions: [
      { id: "ask", name: "", mode: "ask" },
      { id: "auto", name: "", mode: "auto" },
      { id: "full_access", name: "", mode: "full_access" },
    ],
    capabilities: {
      steering: true,
      images: true,
      files: true,
      multiRoot: true,
      mcp: true,
      skills: true,
      resume: true,
    },
    models: [
      {
        id: "claude-opus-5-5",
        name: "Claude Opus 5.5",
        default: true,
        efforts: ["low", "medium", "high", "max"],
        defaultEffort: "high",
        fast: claudeHasFastSubscription,
        speeds: claudeHasFastSubscription ? ["fast"] : undefined,
      },
      {
        id: "claude-sonnet-5-5",
        name: "Claude Sonnet 5.5",
        default: false,
        efforts: ["low", "medium", "high"],
        defaultEffort: "medium",
        fast: false,
      },
    ],
  });

  const agyCatalog: Catalog = {
    provider: "antigravity",
    defaultPermission: "auto",
    permissions: [
      { id: "ask", name: "", mode: "ask" },
      { id: "auto", name: "", mode: "auto" },
    ],
    capabilities: {
      steering: true,
      images: true,
      files: true,
      multiRoot: true,
      mcp: true,
      skills: true,
      resume: true,
    },
    models: [
      {
        id: "gemini-4-neon",
        name: "Gemini 4 Neon",
        default: true,
        efforts: ["low", "medium", "high"],
        defaultEffort: "medium",
        fast: false,
      },
    ],
  };

  await page.route("**/api/providers/codex/models*", (route) =>
    route.fulfill({ json: codexCatalog }),
  );
  await page.route("**/api/providers/claude/models*", (route) =>
    route.fulfill({ json: makeClaudeCatalog() }),
  );
  await page.route("**/api/providers/antigravity/models*", (route) =>
    route.fulfill({ json: agyCatalog }),
  );

  await page.goto(url);
  await page.waitForURL((address) => !address.hash);

  const created = await page.request.post("/api/agents", {
    data: {
      name: "Speed Tier Agent",
      profile: {
        provider: "codex",
        model: "gpt-6.2-sol",
        permission: "auto",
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

  const composer = page.locator(".chat-composer-wrap:visible");
  const trigger = composer.getByRole("button", { name: "选择模型和运行时" });
  const picker = page.getByRole("dialog", { name: "选择模型和运行时" });
  const speedGroup = picker.getByRole("radiogroup", { name: "速度", exact: true });
  const rail = picker.getByRole("radiogroup", { name: "运行时", exact: true });

  // 1. Codex GPT-6.2 Sol with fast + ultrafast shows Standard / Fast / Ultrafast.
  await expect(trigger.locator(".model-trigger-name")).toHaveText("6.2 Sol");
  await expect(trigger).toHaveAttribute("title", "Codex · GPT-6.2 Sol");
  await trigger.click();
  await expect(speedGroup).toBeVisible();
  await expect(speedGroup.getByRole("radio")).toHaveCount(3);
  await expect(speedGroup.getByRole("radio", { name: "标准", exact: true })).toBeChecked();
  await expect(speedGroup.getByRole("radio", { name: "快速", exact: true })).toBeVisible();
  await expect(speedGroup.getByRole("radio", { name: "极速", exact: true })).toBeVisible();

  const saveUltrafast = page.waitForRequest(
    (req) =>
      req.method() === "PUT" &&
      req.url().endsWith(`/api/agents/${agent.id}/selection`),
  );
  await speedGroup.getByRole("radio", { name: "极速", exact: true }).click();
  const savedPayload = (await saveUltrafast).postDataJSON() as {
    speed?: string;
    fast?: boolean;
  };
  expect(savedPayload.speed).toBe("ultrafast");
  expect(savedPayload.fast).toBe(false);
  await expect(composer.locator('.ultrafast-icon[data-speed="ultrafast"]')).toBeVisible();

  // Capture light & dark visual inspection screenshots of the 3-tier speed picker.
  await page.screenshot({ path: "../output/e2e/model-picker-ultrafast-light.png" });
  await page.emulateMedia({ colorScheme: "dark" });
  await page.screenshot({ path: "../output/e2e/model-picker-ultrafast-dark.png" });
  await page.emulateMedia({ colorScheme: "light" });

  // Persists across reload.
  await page.reload();
  await page.getByRole("button", { name: agent.name, exact: true }).click();
  await expect(composer.locator('.ultrafast-icon[data-speed="ultrafast"]')).toBeVisible();

  // 2. Switching to Fast-only model hides Ultrafast and clears unsupported speed.
  await trigger.click();
  await picker.getByRole("button", { name: "GPT-6 Astra", exact: true }).click();
  await expect(speedGroup.getByRole("radio")).toHaveCount(2);
  await expect(speedGroup.getByRole("radio", { name: "极速", exact: true })).toHaveCount(0);
  await expect(speedGroup.getByRole("radio", { name: "标准", exact: true })).toBeChecked();
  await expect(composer.locator(".fast-icon")).toHaveCount(0);

  // 3. Switching to a model with no speed tiers hides the speed control completely.
  await picker.getByRole("button", { name: "GPT Standard", exact: true }).click();
  await expect(speedGroup).toHaveCount(0);

  // 4. Claude Code with Fast subscription: Opus shows Standard/Fast only, Sonnet hides speed.
  await rail.getByRole("radio", { name: "Claude Code", exact: true }).click();
  await expect(trigger.locator(".model-trigger-name")).toHaveText("Opus 5.5");
  await expect(trigger).toHaveAttribute("title", "Claude Code · Claude Opus 5.5");
  await expect(speedGroup.getByRole("radio")).toHaveCount(2);
  await expect(speedGroup.getByRole("radio", { name: "极速", exact: true })).toHaveCount(0);
  await picker.getByRole("button", { name: "Claude Sonnet 5.5", exact: true }).click();
  await expect(trigger.locator(".model-trigger-name")).toHaveText("Sonnet 5.5");
  await expect(speedGroup).toHaveCount(0);

  // 5. Claude Code without Fast subscription hides speed even on Opus.
  claudeHasFastSubscription = false;
  await picker.getByRole("button", { name: "Claude Opus 5.5", exact: true }).click();
  await picker.getByRole("button", { name: "刷新模型列表", exact: true }).click();
  await expect(speedGroup).toHaveCount(0);

  // 6. Antigravity hides speed control completely.
  await rail.getByRole("radio", { name: "Antigravity", exact: true }).click();
  await expect(trigger.locator(".model-trigger-name")).toHaveText("4 Neon");
  await expect(trigger).toHaveAttribute("title", "Antigravity · Gemini 4 Neon");
  await expect(speedGroup).toHaveCount(0);
  await page.screenshot({ path: "../output/e2e/model-picker-no-speed.png" });
});
