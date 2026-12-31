import { expect, test, type Locator, type Page } from "@playwright/test";
import { readFileSync } from "node:fs";
import type {
  Agent,
  Chat,
  ChatView,
  Overview,
  Run,
  Session,
} from "../src/api/types.gen";
import { retainedConversationCount } from "../src/components/workbench/useRecentConversations";

const standardTurns = 52;
const timestamp = "2026-01-15T12:00:00Z";
const selection = { provider: "codex", model: "", effort: "", fast: false };
const reply = [
  "### Implementation",
  "Keep the response ordered so each step has a visible result.",
  "- Read the [configuration](https://example.com/configuration).",
  "- Run the checks and review the output.",
  "",
  "| Check | Result |",
  "| --- | --- |",
  "| Types | Passed |",
  "| Tests | Passed |",
  "",
  "```text",
  "build completed",
  "checks passed",
  "```",
  "",
  "The workspace is ready.",
].join("\n");

async function seedChats(
  page: Page,
  chatCount = 6,
  turnsPerChat = standardTurns,
  {
    sidebar,
    mixedHistory,
    pageSize,
    hasCanonicalChat = true,
    includeSession = false,
    secondAgentAt,
    lastReply = reply,
  }: {
    sidebar?: "all" | "recent";
    mixedHistory?: boolean;
    pageSize?: number;
    hasCanonicalChat?: boolean;
    includeSession?: boolean;
    secondAgentAt?: number;
    lastReply?: string;
  } = {},
) {
  const { url, scope } = JSON.parse(
    readFileSync(
      process.env.LEVER_TEST_CONTEXT ?? "../output/e2e/context.json",
      "utf8",
    ),
  ) as { url: string; scope: string };
  const agent: Agent = {
    id: "benchmark-agent",
    name: "Benchmark Agent",
    profile: {
      provider: selection.provider,
      model: selection.model,
      roots: [{ id: "root", path: scope }],
      primaryRootId: "root",
      permission: "ask",
      instructions: "",
      skills: [],
      delegations: [],
    },
    archived: false,
    createdAt: timestamp,
    updatedAt: timestamp,
  };
  // The canonical main chat opens in the hub and has no sidebar preview row.
  const count = sidebar && hasCanonicalChat ? chatCount + 1 : chatCount;
  const second = { ...agent, id: "second-agent", name: "Second Agent" };
  const chats: Chat[] = Array.from({ length: count }, (_, index) => ({
    id: `benchmark-chat-${index}`,
    agentId: secondAgentAt && index >= secondAgentAt ? second.id : agent.id,
    title: `Chat ${index + 1}`,
    source:
      sidebar && hasCanonicalChat && (index === 0 || index === secondAgentAt)
        ? "user"
        : "local",
    createdAt: timestamp,
    updatedAt: timestamp,
  }));
  const overview = {
    cursor: sidebar ? 1 : 0,
    agents: secondAgentAt ? [agent, second] : [agent],
    chats,
    conversations: sidebar
      ? chats.map((chat) => ({
          id: `${chat.id}-main`,
          agentId: chat.agentId,
          chatId: chat.id,
          kind: "main",
          title: chat.title,
          preview: "The workspace is ready.",
          messageAt: timestamp,
          unreadSequence: 1,
          readSequence: hasCanonicalChat ? 0 : 1,
        }))
      : [],
    runs: [],
    requests: [],
    dataDir: "",
    homeDir: "",
    deviceId: "fixture",
    deviceName: "fixture",
    platform: process.platform,
  } satisfies Partial<Overview>;
  await page.route(
    (url) => url.pathname === "/api/overview",
    (route) => route.fulfill({ json: overview }),
  );
  // Sidebar previews open the session in a second pane alongside the main chat.
  const historyRoute =
    /\/api\/(?:chats\/benchmark-chat-\d+|sessions\/benchmark-chat-\d+-main(?:\/runs)?)(?:\?|$)/;
  await page.route(historyRoute, (route) => {
    const url = new URL(route.request().url());
    const [, , resource, id, subpath] = url.pathname.split("/");
    const sessionRequest = resource === "sessions";
    const chatId = id.replace(/-main$/, "");
    const chat = chats.find((item) => item.id === chatId)!;
    const session: Session = {
      id: `${chat.id}-main`,
      agentId: chat.agentId,
      chatId: chat.id,
      kind: "main",
      nativeId: "",
      roots: agent.profile.roots,
      primaryRootId: agent.profile.primaryRootId,
      selection,
      createdAt: timestamp,
    };
    const limit = pageSize ?? Number(url.searchParams.get("limit") ?? 40);
    const before =
      sessionRequest && !subpath
        ? 2
        : Number(url.searchParams.get("before")) || turnsPerChat + 1;
    const first = Math.max(1, before - limit);
    const makeRun = (sequence: number): Run => {
      return {
        id: `${chat.id}-${sequence}`,
        chatId: chat.id,
        sessionId:
          mixedHistory && sequence % 3
            ? `${chat.id}-topic-${sequence}`
            : session.id,
        agentId: chat.agentId,
        sequence,
        selection,
        input: `Review the workspace and summarize check ${sequence}.`,
        attachments: [],
        handoff: false,
        status: "completed",
        items: [
          {
            id: `answer-${sequence}`,
            kind: "text",
            title: "",
            text:
              mixedHistory && sequence % 3
                ? `Topic preview ${sequence}`
                : sequence === turnsPerChat
                  ? lastReply
                  : reply,
            status: "completed",
          },
        ],
        createdAt: timestamp,
        finishedAt: timestamp,
      };
    };
    const runs = Array.from({ length: before - first }, (_, index) =>
      makeRun(first + index),
    );
    if (sessionRequest) {
      return route.fulfill({
        json: subpath
          ? {
              runs,
              requests: [],
              cursor: overview.cursor,
              nextBefore: first > 1 ? first : 0,
              sessionView:
                includeSession && url.searchParams.has("includeSession")
                  ? { session, root: first === 1 ? runs[0] : makeRun(1) }
                  : undefined,
            }
          : { session, root: runs[0] },
      });
    }
    const view: ChatView = {
      chat,
      sessions: [
        session,
        ...runs
          .filter((run) => run.sessionId !== session.id)
          .map(
            (run): Session => ({
              ...session,
              id: run.sessionId,
              kind: "topic",
            }),
          ),
      ],
      entries: runs.map(({ id, sequence, sessionId }) => ({
        sessionId,
        runId: id,
        kind: sessionId === session.id ? "main" : "topic",
        sequence,
        replyCount: 0,
      })),
      runs,
      requests: [],
      cursor: overview.cursor,
      hasMore: first > 1,
    };
    return route.fulfill({ json: view });
  });
  await page.route("**/api/chats/benchmark-chat-*/delegations", (route) =>
    route.fulfill({ json: { outgoing: {} } }),
  );
  await page.addInitScript(
    ({ agentId, chats, sidebar }) => {
      localStorage.setItem("lever:agent", agentId);
      localStorage.setItem(
        "lever:preferences",
        JSON.stringify({ maxWorkspaceTabs: null }),
      );
      if (sidebar) {
        localStorage.setItem("lever:agent-view", sidebar);
        return;
      }
      localStorage.setItem(
        "lever:workspaces",
        JSON.stringify({
          [agentId]: {
            tabs: [
              {
                id: `chats:${agentId}`,
                title: "对话",
                kind: "chats",
                chatMode: "chat",
                chatId: chats[0].id,
              },
              ...chats.map(({ id, title }) => ({ id, title, kind: "chat" })),
            ],
            selected: chats[0].id,
          },
        }),
      );
    },
    { agentId: agent.id, chats, sidebar },
  );
  await page.goto(url);
  return chats;
}

const previewTabId = (chat: Chat) => encodeURIComponent(`topic:${chat.id}-main`);

async function switchChat(
  page: Page,
  chat: Chat,
  turnsPerChat = standardTurns,
  trigger?: Locator,
) {
  const button = trigger ?? page.locator(`#tab-${chat.id}`);
  const measurement = await button.evaluateHandle(
    (button, { id, newest }) => {
      const duration = new Promise<number>((resolve, reject) => {
        button.addEventListener(
          "click",
          () => {
            const started = performance.now();
            const ready = () => {
              const viewport = document
                .getElementById(`panel-${id}`)
                ?.querySelector(".chat-scroll");
              const answer = Array.from(
                viewport?.querySelectorAll(
                  `[data-run-id="${newest}"] .chat-response p`,
                ) ?? [],
              ).at(-1);
              if (
                document
                  .getElementById(`tab-${id}`)
                  ?.getAttribute("aria-selected") === "true" &&
                viewport &&
                answer &&
                !document.querySelector(".tab-panel[data-holding]") &&
                getComputedStyle(viewport).visibility === "visible"
              ) {
                const view = viewport.getBoundingClientRect();
                const text = answer.getBoundingClientRect();
                if (
                  text.height > 0 &&
                  text.top >= view.top &&
                  text.bottom <= view.bottom
                ) {
                  // Wait one frame after the destination can be painted.
                  requestAnimationFrame(() =>
                    resolve(performance.now() - started),
                  );
                  return;
                }
              }
              if (performance.now() - started > 4_000)
                reject(new Error(`Latest message was not visible in ${id}`));
              else requestAnimationFrame(ready);
            };
            requestAnimationFrame(ready);
          },
          { once: true },
        );
      });
      return { duration };
    },
    {
      id: trigger ? previewTabId(chat) : chat.id,
      newest: `${chat.id}-${turnsPerChat}`,
    },
  );
  try {
    await button.click();
    return await measurement.evaluate(({ duration }) => duration);
  } finally {
    await measurement.dispose();
  }
}

function p90(samples: number[]) {
  return [...samples].sort((a, b) => a - b)[
    Math.ceil(samples.length * 0.9) - 1
  ];
}

async function readMiddleReply(panel: Locator) {
  const viewport = panel.locator(".chat-scroll");
  const id = await viewport.evaluate(async (node) => {
    node.scrollTop = node.scrollHeight / 2;
    await new Promise((resolve) =>
      requestAnimationFrame(() => requestAnimationFrame(resolve)),
    );
    const middle = node.getBoundingClientRect().top + node.clientHeight / 2;
    return Array.from(node.querySelectorAll<HTMLElement>("[data-run-id]")).find(
      (item) => item.getBoundingClientRect().bottom >= middle,
    )!.dataset.runId;
  });
  const turn = panel.locator(`[data-run-id="${id}"]`);
  await turn.scrollIntoViewIfNeeded();
  const line = turn.getByText("The workspace is ready.");
  await line.scrollIntoViewIfNeeded();
  const offset = () =>
    line.evaluate(
      (element) =>
        element.getBoundingClientRect().top -
        element.closest(".chat-scroll")!.getBoundingClientRect().top,
    );
  const initialOffset = await offset();
  // Measuring earlier turns can change scrollTop while the text stays put.
  return async function expectReadingPosition() {
    await expect(line).toBeInViewport();
    await expect
      .poll(async () => Math.abs((await offset()) - initialOffset))
      .toBeLessThan(2);
  };
}

async function loadHistory(panel: Locator, chat: Chat, turns: number) {
  const viewport = panel.locator(".chat-scroll");
  for (let loaded = 12; loaded < turns; loaded += 40) {
    const anchor = panel.locator(
      `[data-run-id="${chat.id}-${turns - loaded + 1}"]`,
    );
    await viewport.evaluate((node) => {
      node.dispatchEvent(new WheelEvent("wheel", { deltaY: -500, bubbles: true }));
      node.scrollTop = 0;
    });
    await expect(anchor).toHaveAttribute(
      "data-index",
      String(Math.min(40, turns - loaded)),
    );
    await expect(anchor).toBeInViewport();
  }
  await panel.getByRole("button", { name: "回到最新消息" }).click();
  await expect
    .poll(() =>
      viewport.evaluate(
        (node) => node.scrollHeight - node.clientHeight - node.scrollTop,
      ),
    )
    .toBeLessThanOrEqual(1);
}

test.use({ trace: "off" });
test.skip(
  !!process.env.LEVER_TEST_DEV_ORIGIN,
  "Timing budgets use the production build.",
);

test("sidebars animate the actual widths of two long Chats and keep the latest replies visible", async ({
  page,
}) => {
  await page.emulateMedia({ reducedMotion: "no-preference" });
  await page.setViewportSize({ width: 1130, height: 900 });
  const turns = 92;
  const chats = await seedChats(page, 2, turns, { pageSize: turns });
  await page
    .getByRole("tab", { name: chats[1].title, exact: true })
    .click({ button: "right" });
  await page.getByRole("menuitem", { name: "移动到右侧面板" }).click();
  await page.locator(".workspace-layout").evaluate(async (node) => {
    await Promise.all(
      node.getAnimations().map((animation) => animation.finished),
    );
  });
  for (const chat of chats) {
    const panel = page.locator(`#panel-${chat.id}`);
    await expect(panel.locator(".run-content").first()).toBeVisible();
    await panel.locator(".chat-scroll").evaluate((scroll) => {
      scroll.scrollTop = scroll.scrollHeight;
    });
    const latest = panel.locator(`[data-run-id="${chat.id}-${turns}"]`);
    await expect(latest).toHaveAttribute("data-index", String(turns - 1));
    await expect(latest).toBeInViewport();
  }

  const toggle = (button: Locator, reduced = false) =>
    button.evaluate(
      async (element, { reduced, runId }) => {
        const layout =
          document.querySelector<HTMLElement>(".workspace-layout")!;
        const sidebar = document.getElementById("agent-sidebar")!;
        const target =
          element.getAttribute("aria-controls") === sidebar.id
            ? sidebar
            : layout;
        const panes = Array.from(
          layout.querySelectorAll<HTMLElement>(".tab-strip[data-pane]"),
        );
        const measure = () => ({
          list: sidebar.offsetWidth,
          workspace: layout.clientWidth,
          headers: panes.map((header) => header.offsetWidth),
          chats: panes.map(
            (header) =>
              layout.querySelector<HTMLElement>(
                `.tab-panel[data-pane="${header.dataset.pane}"][data-visible="true"] .chat-scroll`,
              )?.offsetWidth ?? 0,
          ),
          lineHeight:
            layout.querySelector<HTMLElement>(
              `[data-run-id="${runId}"] .chat-response p`,
            )?.offsetHeight ?? 0,
        });
        const before = measure();
        (element as HTMLButtonElement).click();
        await Promise.resolve();
        const transition = target
          .getAnimations()
          .find(
            (animation) =>
              (animation as CSSTransition).transitionProperty ===
              "grid-template-columns",
          );
        if (reduced && transition)
          throw new Error("Unexpected width animation with reduced motion");
        if (!reduced && !transition) throw new Error("Missing width animation");
        const during = [];
        if (transition) {
          transition.pause();
          const duration = Number(transition.effect!.getTiming().duration);
          for (const progress of [0.12, 0.35, 0.65]) {
            transition.currentTime = duration * progress;
            during.push(measure());
          }
          transition.finish();
        }
        return { before, during, after: measure() };
      },
      { reduced, runId: `${chats[0].id}-${turns}` },
    );

  const sidebar = page.locator('button[aria-controls="agent-sidebar"]');
  const { before: split, during, after: wider } = await toggle(sidebar);
  expect(wider.list).toBe(0);
  expect(wider.workspace).toBe(split.workspace + split.list);
  for (const frame of during) {
    expect(frame.chats).toEqual(frame.headers);
    for (const [index, width] of frame.chats.entries()) {
      expect(width).toBeGreaterThan(split.chats[index]);
      expect(width).toBeLessThan(wider.chats[index]);
    }
  }
  expect((await toggle(sidebar)).after.chats).toEqual(split.chats);

  const close = page.getByRole("button", { name: "收起侧边分栏", exact: true });
  const open = page.getByRole("button", { name: "展开侧边分栏", exact: true });
  const { during: closing, after: single } = await toggle(close);
  expect(single.chats).toEqual([split.workspace, 0]);
  expect(
    closing.some(
      (frame) =>
        frame.chats[0] > split.chats[0] &&
        frame.chats[0] < single.chats[0] &&
        frame.lineHeight > 0 &&
        frame.lineHeight < split.lineHeight,
    ),
  ).toBe(true);
  expect((await toggle(open)).after.chats).toEqual(split.chats);
  const maximize = await toggle(
    page.getByRole("button", { name: "最大化面板" }),
  );
  expect(maximize.after.chats).toEqual([0, split.workspace]);
  expect(
    (await toggle(page.getByRole("button", { name: "还原面板大小" }))).after
      .chats,
  ).toEqual(split.chats);
  await page.emulateMedia({ reducedMotion: "reduce" });
  expect((await toggle(sidebar, true)).after.list).toBe(0);
  expect((await toggle(sidebar, true)).after.chats).toEqual(split.chats);
  expect((await toggle(close, true)).after.chats).toEqual(single.chats);
  expect((await toggle(open, true)).after.chats).toEqual(split.chats);
  for (const chat of chats)
    await expect(
      page.locator(`[data-run-id="${chat.id}-${turns}"]`),
    ).toBeInViewport();
});

test("a mixed-height timeline prepends in place and jumps to the measured end in one click", async ({
  page,
}) => {
  const turns = 92;
  const [chat] = await seedChats(page, 1, turns, { mixedHistory: true });
  const panel = page.locator(`#panel-${chat.id}`);
  const viewport = panel.locator(".chat-scroll");
  const latest = panel.locator(`[data-message-id="${chat.id}-${turns}"]`);
  const jump = panel.getByRole("button", { name: "回到最新消息" });
  const gap = () =>
    viewport.evaluate(
      (node) => node.scrollHeight - node.clientHeight - node.scrollTop,
    );
  const requests: number[] = [];
  let release: () => void;
  let gate = new Promise<void>((resolve) => {
    release = resolve;
  });
  await page.route(
    /\/api\/chats\/benchmark-chat-0\?before=[1-9]/,
    async (route) => {
      requests.push(
        Number(new URL(route.request().url()).searchParams.get("before")),
      );
      await gate;
      await route.fallback();
    },
  );
  await expect(latest).toBeInViewport();
  await expect.poll(gap).toBeLessThanOrEqual(1);
  await viewport.evaluate((node) => {
    node.scrollTop = 80;
  });
  await expect.poll(() => requests).toEqual([81]);
  const anchor = panel.locator(`[data-message-id="${chat.id}-81"]`);
  const offset = () =>
    anchor.evaluate(
      (row) =>
        row.getBoundingClientRect().top -
        row.closest(".chat-scroll")!.getBoundingClientRect().top,
    );
  const before = await offset();
  release!();
  await expect(anchor).toHaveAttribute("data-index", "40");
  await expect
    .poll(async () => Math.abs((await offset()) - before))
    .toBeLessThan(2);
  for (const fraction of [0.2, 0.85, 0.32, 0.95, 0.25]) {
    const coverage = await viewport.evaluate(async (node, fraction) => {
      node.scrollTop = fraction * (node.scrollHeight - node.clientHeight);
      await new Promise((resolve) =>
        requestAnimationFrame(() => requestAnimationFrame(resolve)),
      );
      const view = node.getBoundingClientRect();
      const rows = Array.from(
        node.querySelectorAll<HTMLElement>("[data-message-id]"),
      );
      const painted = rows.reduce((sum, row) => {
        if (!row.innerText.trim()) return sum;
        const rect = row.getBoundingClientRect();
        return (
          sum +
          Math.max(
            0,
            Math.min(rect.bottom, view.bottom) - Math.max(rect.top, view.top),
          )
        );
      }, 0);
      return { rows: rows.length, fraction: painted / view.height };
    }, fraction);
    expect(coverage.rows).toBeLessThan(20);
    expect(coverage.fraction).toBeGreaterThan(0.5);
  }
  gate = new Promise<void>((resolve) => {
    release = resolve;
  });
  await viewport.evaluate((node) => {
    node.scrollTop = 0;
  });
  await expect.poll(() => requests).toEqual([81, 41]);
  await jump.click();
  await expect(latest).toBeInViewport();
  await expect.poll(gap).toBeLessThanOrEqual(1);
  release!();
  await expect(latest).toHaveAttribute("data-index", String(turns - 1));
  const height = await viewport.evaluate((node) => node.scrollHeight);
  await latest.locator(".user-message").evaluate((node) => {
    node.style.paddingBottom = "360px";
  });
  await expect
    .poll(() => viewport.evaluate((node) => node.scrollHeight))
    .toBeGreaterThan(height + 300);
  await expect.poll(gap).toBeLessThanOrEqual(1);
  await expect(jump).toBeHidden();
  expect(requests).toEqual([81, 41]);
});

test("keeps first-open and retained Chat switches within the latency budget", async ({
  browserName,
  page,
}, testInfo) => {
  const chats = await seedChats(page);
  const panel = (chat: Chat) => page.locator(`#panel-${chat.id}`);
  await expect(
    panel(chats[0]).getByText("The workspace is ready.").last(),
  ).toBeVisible();
  await loadHistory(panel(chats[0]), chats[0], standardTurns);

  const cold: number[] = [];
  const warm: number[] = [];
  for (const chat of chats.slice(1)) {
    cold.push(await switchChat(page, chat));
    await loadHistory(panel(chat), chat, standardTurns);
  }
  for (let pass = 0; pass < 4; pass++) {
    for (const chat of chats) warm.push(await switchChat(page, chat));
  }
  const result = { cold, warm, coldP90: p90(cold), warmP90: p90(warm) };
  await testInfo.attach("chat-switch", {
    body: JSON.stringify(result),
    contentType: "application/json",
  });
  console.log(
    `Chat switch P90: first open ${result.coldP90.toFixed(1)} ms, retained ${result.warmP90.toFixed(1)} ms`,
  );
  const budget =
    browserName === "webkit"
      ? { cold: 200, warm: 140 }
      : { cold: 180, warm: 100 };
  expect
    .soft(result.coldP90, "First-open P90 (ms)")
    .toBeLessThanOrEqual(budget.cold);
  expect
    .soft(result.warmP90, "Retained P90 (ms)")
    .toBeLessThanOrEqual(budget.warm);

  const lastChat = chats.at(-1)!;
  const expectReadingPosition = await readMiddleReply(panel(lastChat));
  await page.locator(`#tab-${chats[0].id}`).click();
  await page.locator(`#tab-${lastChat.id}`).click();
  await expectReadingPosition();
});

test("reopens long histories beyond the retained tabs without rebuilding every reply", async ({
  page,
  browserName,
}, testInfo) => {
  test.setTimeout(120_000);
  const turns = 132;
  const retained = retainedConversationCount;
  const chats = await seedChats(page, retained + 4, turns);
  const first: number[] = [];
  const warm: number[] = [];
  const reopened: number[] = [];
  for (const [index, chat] of chats.entries()) {
    const panel = page.locator(`#panel-${chat.id}`);
    if (index) first.push(await switchChat(page, chat, turns));
    await loadHistory(panel, chat, turns);
  }
  for (const chat of chats.slice(-retained))
    warm.push(await switchChat(page, chat, turns));
  const nodes = await page.locator("body *").count();
  for (const chat of chats.slice(0, 4))
    reopened.push(await switchChat(page, chat, turns));
  const timings = {
    first: p90(first),
    retained: p90(warm),
    reopened: p90(reopened),
    nodes,
  };
  await testInfo.attach("long-chat-switch", {
    body: JSON.stringify(timings),
    contentType: "application/json",
  });
  console.log("Long Chat switch P90 (ms)", timings);
  expect(timings.reopened).toBeLessThanOrEqual(
    browserName === "webkit" ? 220 : 180,
  );
  const panel = page.locator(`#panel-${chats[3].id}`);
  expect(await panel.locator(".run-content").count()).toBeLessThan(turns / 2);
  expect(await panel.locator(".chat-response").count()).toBeLessThan(turns / 2);
  await panel.locator(".chat-scroll").evaluate((node) => {
    node.scrollTop = 0;
  });
  const oldest = panel.locator('[data-index="0"]');
  await expect(oldest.getByText("The workspace is ready.")).toBeVisible();

  const expectReadingPosition = await readMiddleReply(panel);
  for (const chat of chats.slice(-retained)) {
    await page.locator(`#tab-${chat.id}`).click();
  }
  await expect(panel.locator(".run-content")).toHaveCount(0);
  await page.locator(`#tab-${chats[3].id}`).click();
  await expectReadingPosition();
});

test("Recent reuses its scan and refreshes after returning to stale data", async ({
  page,
}) => {
  await page.clock.install();
  let scans = 0;
  await page.route("**/api/shared-conversations", (route) => {
    scans++;
    return route.fulfill({
      json: {
        conversations: [
          {
            id: "scan-result",
            provider: "codex",
            runtime: "codex",
            title: "扫描结果",
            cwd: "/example",
            updatedAt: timestamp,
          },
        ],
        unavailable: [],
      },
    });
  });
  await seedChats(page, 3, 1, { sidebar: "all" });
  const views = page.locator("#agent-sidebar").getByRole("tablist");
  const recent = views.getByRole("tab", { name: "最近", exact: true });
  const all = views.getByRole("tab", { name: "全部", exact: true });
  await expect(all).toHaveAttribute("aria-selected", "true");
  expect(scans).toBe(0);
  await recent.click();
  await expect(
    page.locator(
      '#agent-sidebar button[data-session-id="shared:codex:scan-result"]',
    ),
  ).toBeVisible();
  const initialScans = scans;
  await all.click();
  await recent.click();
  expect(scans).toBe(initialScans);
  await all.click();
  await page.clock.fastForward(10_000);
  expect(scans).toBe(initialScans);
  await recent.click();
  await expect.poll(() => scans).toBe(initialScans + 1);
});

test("a main-session preview does not rewind the companion Chat to the first loaded turn", async ({
  page,
}) => {
  const [previous, chat] = await seedChats(page, 3, 24, {
    sidebar: "all",
    hasCanonicalChat: false,
    pageSize: 12,
  });
  const row = page.locator(
    `#agent-sidebar button[data-session-id="${chat.id}-main"]`,
  );
  await expect(
    page.locator(`[data-run-id="${previous.id}-24"]`),
  ).toBeInViewport();
  const history = Promise.withResolvers<void>();
  await page.route(`**/chats/${chat.id}?*`, async (route) => {
    await history.promise;
    await route.fallback();
  });
  const keptMain = await row.evaluate(async (button: HTMLElement, id) => {
    button.click();
    await new Promise(requestAnimationFrame);
    return Boolean(
      document.querySelector(
        `.tab-panel[data-pane="main"][data-holding] [data-run-id="${id}-24"]`,
      ),
    );
  }, previous.id);
  history.resolve();
  expect(keptMain).toBe(true);
  const parent = page.locator('.tab-panel[data-visible="true"] .chat-panel');
  const preview = page.locator(`[id="panel-${previewTabId(chat)}"]`);
  const last = `[data-run-id="${chat.id}-24"]`;
  await expect(preview.locator(last)).toBeInViewport();
  await expect(parent.locator(last)).toBeInViewport();
  // The companion reveal runs after the first paint and can realign for 450 ms.
  await page.waitForTimeout(550);
  await expect(parent.locator(last)).toBeInViewport();
  await expect(preview.locator(last)).toBeInViewport();
});

for (const turns of [3, 24]) {
  test(`a cached Chat with ${turns} turns supplies only a known session root`, async ({
    page,
  }) => {
    const [chat] = await seedChats(page, 2, turns, {
      sidebar: "all",
      hasCanonicalChat: false,
      includeSession: true,
      pageSize: 12,
    });
    const row = page.locator(
      `#agent-sidebar button[data-session-id="${chat.id}-main"]`,
    );
    const last = `[data-run-id="${chat.id}-${turns}"]`;
    await expect(page.locator(last)).toBeInViewport();
    const reads: string[] = [];
    page.on("request", (request) => {
      const url = new URL(request.url());
      if (url.pathname === `/api/sessions/${chat.id}-main/runs`)
        reads.push(url.searchParams.get("includeSession") ?? "history only");
      if (url.pathname === `/api/sessions/${chat.id}-main`)
        reads.push("separate metadata");
    });
    await row.evaluate((el: HTMLElement) => el.click());
    await expect(
      page
        .locator('.tab-panel[data-pane="side"][data-visible="true"]')
        .locator(last),
    ).toBeInViewport();
    expect(reads).toEqual([turns > 12 ? "1" : "history only"]);
  });
}

for (const hasCanonicalChat of [true, false]) {
  test(`pressing a preview ${hasCanonicalChat ? "keeps the current main Chat" : "starts the companion Chat before release"}`, async ({
    page,
  }) => {
    const [first, next] = await seedChats(page, 3, 12, {
      sidebar: "all",
      hasCanonicalChat,
      includeSession: true,
    });
    const main = page.locator(
      '.tab-panel[data-visible="true"][data-pane="main"]',
    );
    await expect(
      main.locator(`[data-run-id="${first.id}-12"]`),
    ).toBeInViewport();
    const row = page.locator(
      `#agent-sidebar button[data-session-id="${next.id}-main"]`,
    );
    let chatReads = 0;
    let historyReads = 0;
    page.on("request", (request) => {
      const path = new URL(request.url()).pathname;
      if (path === `/api/chats/${next.id}`) chatReads++;
      if (path === `/api/sessions/${next.id}-main/runs`) historyReads++;
    });
    await row.hover();
    await expect.poll(() => historyReads).toBe(1);
    expect(chatReads).toBe(0);
    await page.mouse.down();
    if (!hasCanonicalChat) await expect.poll(() => chatReads).toBe(1);
    await expect(
      main.locator(`[data-run-id="${first.id}-12"]`),
    ).toBeInViewport();
    await page.mouse.up();
    const side = page.locator(
      '.tab-panel[data-visible="true"][data-pane="side"]',
    );
    await expect(
      side.locator(`[data-run-id="${next.id}-12"]`),
    ).toBeInViewport();
    const companion = hasCanonicalChat ? first : next;
    await expect(
      main.locator(`[data-run-id="${companion.id}-12"]`),
    ).toBeInViewport();
    expect(chatReads).toBe(hasCanonicalChat ? 0 : 1);
    expect(historyReads).toBe(1);
  });
}

test("older hosts can omit bundled session data without delaying later previews", async ({
  page,
}) => {
  const [, first, second] = await seedChats(page, 3, 12, { sidebar: "all" });
  const open = (chat: Chat) =>
    page
      .locator(`#agent-sidebar button[data-session-id="${chat.id}-main"]`)
      .evaluate((el: HTMLElement) => el.click());
  const reads: string[] = [];
  page.on("request", (request) => {
    const url = new URL(request.url());
    if (!url.pathname.startsWith("/api/sessions/benchmark-chat-")) return;
    const path = url.pathname.slice("/api/sessions/".length);
    reads.push(url.searchParams.has("includeSession") ? `${path}+info` : path);
  });
  await open(first);
  const side = page.locator(
    '.tab-panel[data-pane="side"][data-visible="true"]',
  );
  await expect(side.locator(`[data-run-id="${first.id}-12"]`)).toBeInViewport();
  expect(reads).toEqual([`${first.id}-main/runs+info`, `${first.id}-main`]);
  const hold = Promise.withResolvers<void>();
  await page.route(`**/sessions/${second.id}-main/runs?*`, async (route) => {
    await hold.promise;
    await route.fallback();
  });
  try {
    await open(second);
    // The standalone info request must not wait on a second failed probe.
    await expect
      .poll(() => reads.slice(2).sort())
      .toEqual([`${second.id}-main`, `${second.id}-main/runs`]);
  } finally {
    hold.resolve();
  }
  await expect(
    side.locator(`[data-run-id="${second.id}-12"]`),
  ).toBeInViewport();
});

test("sidebar restores its original order when two preview drafts are cleared", async ({
  page,
}) => {
  const [, first, second] = await seedChats(page, 4, 3, { sidebar: "all" });
  const row = (chat: Chat) =>
    page.locator(`#agent-sidebar button[data-session-id="${chat.id}-main"]`);
  const editor = (chat: Chat) =>
    page.locator(`[id="panel-${previewTabId(chat)}"] .prompt-editor`);
  const order = () =>
    page.locator("#agent-sidebar [data-session-id]").evaluateAll((nodes) =>
      nodes.map((node) => node.getAttribute("data-session-id")),
    );
  await expect(row(first)).toBeVisible();
  const original = await order();
  for (const chat of [first, second]) {
    await row(chat).click();
    await editor(chat).fill(`草稿 ${chat.title}`);
    await expect(row(chat)).toHaveAttribute("data-draft", "true");
  }
  await expect(row(first)).toHaveAttribute("data-draft", "true");
  for (const chat of [first, second]) {
    await row(chat).click();
    await expect(editor(chat)).toContainText(`草稿 ${chat.title}`);
    await editor(chat).fill("");
    await expect(row(chat)).not.toHaveAttribute("data-draft", "true");
  }
  await expect.poll(order).toEqual(original);
});

test("switches populated sidebar views without losing the reading position", async ({
  page,
  browserName,
}, testInfo) => {
  const chats = await seedChats(page, 600, 12, { sidebar: "all" });
  const sidebar = page.locator("#agent-sidebar");
  const all = sidebar.getByRole("tab", { name: "全部", exact: true });
  const recent = sidebar.getByRole("tab", { name: "最近", exact: true });
  const list = sidebar.getByRole("tabpanel");
  await expect(list.locator("[data-session-id]")).toHaveCount(600);
  const position = await list.evaluate((panel) => {
    panel.scrollTop = 450;
    return panel.scrollTop;
  });
  expect(position).toBeGreaterThan(0);
  await recent.click();
  // Recent includes the main conversation as well as the 600 preview rows.
  await expect(list.locator("[data-session-id]")).toHaveCount(chats.length);
  const timings: number[] = [];
  for (let pass = 0; pass < 4; pass++) {
    for (const tab of [all, recent]) {
      const measurement = await tab.evaluateHandle((button) => ({
        duration: new Promise<number>((resolve, reject) => {
          button.addEventListener(
            "pointerdown",
            () => {
              const start = performance.now();
              const ready = () => {
                const panel = document.getElementById(
                  button.getAttribute("aria-controls")!,
                );
                if (
                  button.getAttribute("aria-selected") === "true" &&
                  panel?.offsetHeight
                ) {
                  requestAnimationFrame(() =>
                    resolve(performance.now() - start),
                  );
                } else if (performance.now() - start > 4_000) {
                  reject(
                    new Error(`Sidebar did not show ${button.textContent}`),
                  );
                } else requestAnimationFrame(ready);
              };
              requestAnimationFrame(ready);
            },
            { once: true },
          );
        }),
      }));
      try {
        await tab.click();
        timings.push(await measurement.evaluate(({ duration }) => duration));
      } finally {
        await measurement.dispose();
      }
      await expect(tab).toHaveAttribute("aria-selected", "true");
      await expect(list).toHaveAttribute(
        "aria-labelledby",
        (await tab.getAttribute("id"))!,
      );
    }
  }
  console.log(
    `600-conversation sidebar view switch P90: ${p90(timings).toFixed(1)} ms`,
  );
  await testInfo.attach("sidebar-view-switch", {
    body: JSON.stringify(timings),
    contentType: "application/json",
  });
  await all.click();
  await expect
    .poll(() => list.evaluate((panel) => panel.scrollTop))
    .toBe(position);
  expect(p90(timings)).toBeLessThanOrEqual(browserName === "webkit" ? 130 : 85);
  const toggle = list.locator(".agent-activity-toggle");
  await toggle.click();
  await recent.click();
  await all.click();
  await expect(toggle).toHaveAttribute("aria-expanded", "false");
  await recent.click();
  const oldest = list.locator(
    `button[data-session-id="${chats.at(-1)!.id}-main"]`,
  );
  await expect(oldest).toHaveAccessibleName(/The workspace is ready/);
  await list.evaluate((panel) => panel.scrollTo(0, panel.scrollHeight));
  await expect(oldest.locator(".conversation-origin")).toBeInViewport();
  await expect(oldest.locator(".contact-name svg")).toBeVisible();
});

for (const sidebar of ["all", "recent"] as const) {
  test(`switches long previews from a populated ${sidebar} sidebar`, async ({
    page,
    browserName,
  }) => {
    test.setTimeout(90_000);
    const turns = 132;
    const chats = await seedChats(page, 600, turns, { sidebar });
    const row = (chat: Chat) =>
      page.locator(`#agent-sidebar button[data-session-id="${chat.id}-main"]`);
    const panel = (chat: Chat) =>
      page.locator(`[id="panel-${previewTabId(chat)}"]`);
    const recent = chats.slice(
      retainedConversationCount - 2,
      retainedConversationCount + 2,
    );
    for (const chat of chats.slice(1, retainedConversationCount + 2)) {
      await switchChat(page, chat, turns, row(chat));
      if (!recent.includes(chat)) continue;
      await loadHistory(panel(chat), chat, turns);
    }
    await expect(page.locator(".tab-strip [role=tab]")).toHaveCount(2);
    await expect(page.locator(".chat-panel")).toHaveCount(1);
    await expect(page.locator(".topic-conversation")).toHaveCount(
      retainedConversationCount - 1,
    );
    await expect(panel(chats[0])).toHaveCount(0);
    const warm: number[] = [];
    for (let pass = 0; pass < 3; pass++) {
      for (const chat of recent)
        warm.push(await switchChat(page, chat, turns, row(chat)));
    }
    console.log(
      `600-conversation ${sidebar} sidebar P90: ${p90(warm).toFixed(1)} ms`,
    );
    expect(p90(warm)).toBeLessThanOrEqual(browserName === "webkit" ? 140 : 100);
    const current = recent.at(-1)!;
    await expect(row(current)).toHaveAttribute("aria-current", "true");
    const expectReadingPosition = await readMiddleReply(panel(current));
    await row(recent[0]).click();
    await row(current).click();
    await expectReadingPosition();
    await page.locator(`[id="tab-${previewTabId(current)}"]`).hover();
    await page.getByRole("button", { name: `关闭 ${current.title}`, exact: true }).click();
    await expect(panel(current)).toHaveCount(0);
    await expect(page.locator('.tab-panel[data-visible="true"] .topic-conversation')).toHaveCount(0);
    await expect(page.locator('.tab-panel[data-visible="true"] .chat-panel')).toHaveCount(1);
    const oldest = chats.at(-1)!;
    await row(oldest).focus();
    await row(oldest).press("Enter");
    await expect(
      panel(oldest).locator(`[data-run-id="${oldest.id}-${turns}"]`),
    ).toBeInViewport();
  });
}

test("cold mixed history paints topic cards alongside the first main reply", async ({
  page,
}) => {
  await page.addInitScript(() => {
    const observer = new MutationObserver(() => {
      const panel = document.querySelector("#panel-benchmark-chat-0");
      if (!panel?.querySelector('[data-run-id="benchmark-chat-0-3"]')) return;
      document.documentElement.dataset.firstTopics = String(
        panel.querySelectorAll(".topic-open").length,
      );
      observer.disconnect();
    });
    observer.observe(document, { childList: true, subtree: true });
  });
  await seedChats(page, 1, 3, { mixedHistory: true });
  await expect(page.locator("html")).toHaveAttribute("data-first-topics", "2");
});

test("idle prewarm skips a failing topic but still allows a manual retry", async ({
  page,
}) => {
  let attempts = 0;
  let nextLoaded = false;
  let markedRead = false;
  const [, chat] = await seedChats(page, 3, 2, { sidebar: "all" });
  const row = page.locator(
    `#agent-sidebar button[data-session-id="${chat.id}-main"]`,
  );
  await expect(row).toBeVisible();
  const history = `**/sessions/${chat.id}-main/runs?*`;
  await page.route(history, (route) => {
    attempts++;
    return route.fulfill({ status: 404, json: { error: "missing" } });
  });
  page.on("request", (request) => {
    if (request.url().includes("/sessions/benchmark-chat-2-main/runs?"))
      nextLoaded = true;
    if (request.url().endsWith("/api/sessions/read")) {
      const { items } = request.postDataJSON();
      if (
        items.some(
          (item: { sessionId: string }) => item.sessionId === `${chat.id}-main`,
        )
      )
        markedRead = true;
    }
  });
  await expect.poll(() => nextLoaded, { timeout: 10000 }).toBe(true);
  // Allow the query client's built-in retry and the next idle slices to finish.
  await page.waitForTimeout(3500);
  expect(attempts).toBeGreaterThan(0);
  expect(attempts).toBeLessThanOrEqual(2);

  await row.click();
  const panel = page.locator(`[id="panel-${previewTabId(chat)}"]`);
  const retry = panel.getByRole("button", { name: "重试", exact: true });
  await expect(retry).toBeVisible();
  expect(
    markedRead,
    "a failed history load must not consume unread replies",
  ).toBe(false);
  await page.unroute(history);
  await retry.click();
  await expect(panel.locator(`[data-run-id="${chat.id}-2"]`)).toBeInViewport();
  await expect(panel.getByRole("alert")).toHaveCount(0);
  await expect.poll(() => markedRead).toBe(true);
});

test("rapid topic switches ignore late responses and coalesce cold metadata", async ({
  page,
}) => {
  const chats = await seedChats(page, 4, 3, {
    sidebar: "all",
    includeSession: true,
  });
  const row = (i: number) =>
    page.locator(
      `#agent-sidebar button[data-session-id="${chats[i].id}-main"]`,
    );
  const active = page.locator(
    '.tab-panel[data-pane="side"][data-visible="true"]',
  );
  const requests: string[] = [];
  page.on("request", (req) => {
    const url = new URL(req.url());
    if (
      /^\/api\/sessions\/benchmark-chat-[123]-main(\/runs)?$/.test(url.pathname)
    ) {
      requests.push(url.pathname);
    }
  });
  await row(1).click();
  await expect(
    active.locator('[data-run-id="benchmark-chat-1-3"]'),
  ).toBeInViewport();

  const slow = Promise.withResolvers<void>();
  await page.route(
    "**/sessions/benchmark-chat-2-main/runs?*",
    async (route) => {
      await slow.promise;
      await route.fallback();
    },
  );
  const requested = page.waitForRequest(
    "**/sessions/benchmark-chat-2-main/runs?*",
  );
  await row(2).evaluate((el: HTMLElement) => el.click());
  const pending = await requested;
  await row(3).evaluate((el: HTMLElement) => el.click());
  await expect(
    active.locator('[data-run-id="benchmark-chat-3-3"]'),
  ).toBeInViewport();
  slow.resolve();
  await (await pending.response())?.finished();
  await expect(page.locator("[data-holding]")).toHaveCount(0);
  await expect(row(3)).toHaveAttribute("aria-current", "true");
  await expect(
    active.locator('[data-run-id="benchmark-chat-3-3"]'),
  ).toBeInViewport();
  expect(requests.filter((url) => !url.endsWith("/runs"))).toEqual([]);
});

async function prepareSplitSwitch(page: Page) {
  await page.addInitScript(() => {
    localStorage.setItem(
      "lever:workspaces",
      JSON.stringify({
        "second-agent": {
          tabs: [
            {
              id: "chats:second-agent",
              kind: "chats",
              title: "Chat 3",
              chatId: "benchmark-chat-2",
              chatMode: "chat",
              pane: "main",
            },
            {
              id: "topic:benchmark-chat-3-main",
              kind: "topic",
              title: "Chat 4",
              pane: "side",
              topic: {
                chatId: "benchmark-chat-3",
                sessionId: "benchmark-chat-3-main",
              },
            },
          ],
          selected: "chats:second-agent",
          sideSelected: "topic:benchmark-chat-3-main",
          sideVisible: true,
        },
      }),
    );
  });
  const chats = await seedChats(page, 3, 3, {
    sidebar: "all",
    includeSession: true,
    secondAgentAt: 2,
  });
  const row = (i: number) =>
    page.locator(
      `#agent-sidebar button[data-session-id="${chats[i].id}-main"]`,
    );
  await row(1).click();
  const active = page.locator('.tab-panel[data-visible="true"]');
  await expect(
    active.locator('[data-run-id="benchmark-chat-1-3"]'),
  ).toBeInViewport();
  await expect(
    active.locator('[data-run-id="benchmark-chat-0-3"]'),
  ).toBeInViewport();
  await page.route(
    "**/sessions/benchmark-chat-3-main/runs?*",
    async (route) => {
      await new Promise((resolve) => setTimeout(resolve, 85));
      await route.fallback();
    },
  );
  await page.evaluate(() => {
    const fetch = window.fetch;
    window.fetch = (input, init) => {
      if (
        String(input).endsWith("/api/sessions/read") &&
        String(init?.body).includes("benchmark-chat-2-main") &&
        !document.documentElement.dataset.firstRead
      ) {
        document.documentElement.dataset.firstRead = document.querySelector(
          "[data-holding]",
        )
          ? "covered"
          : "revealed";
      }
      return fetch(input, init);
    };
  });
  return {
    active,
    second: page.getByRole("button", { name: "Second Agent", exact: true }),
  };
}

test("cross-agent split never uncovers one pane while the other is still held", async ({
  page,
}) => {
  const { active, second } = await prepareSplitSwitch(page);
  await second.evaluate((el: HTMLElement) => {
    const frames: number[] = [];
    const sample = () => {
      frames.push(
        Array.from(
          document.querySelectorAll(
            '.tab-panel[aria-hidden="true"][data-conversation]',
          ),
        ).filter((panel) => getComputedStyle(panel).zIndex === "2").length,
      );
      document.documentElement.dataset.heldFrames = frames.join(",");
      if (frames.length < 30) requestAnimationFrame(sample);
    };
    el.click();
    requestAnimationFrame(sample);
  });
  await expect(
    active.locator('[data-run-id="benchmark-chat-3-3"]'),
  ).toBeInViewport();
  await expect(
    active.locator('[data-run-id="benchmark-chat-2-3"]'),
  ).toBeInViewport();
  await expect(page.locator("[data-holding]")).toHaveCount(0);
  const frames = (
    await page.locator("html").getAttribute("data-held-frames")
  )?.split(",");
  expect(frames).toContain("2");
  expect(frames).not.toContain("1");
  await expect(page.locator("html")).toHaveAttribute(
    "data-first-read",
    "revealed",
  );
});

test("leaving a covered split preserves unread messages in the faster pane", async ({
  page,
}) => {
  const { active, second } = await prepareSplitSwitch(page);
  const first = await page
    .getByRole("button", { name: "Benchmark Agent", exact: true })
    .elementHandle();
  const slow = page.waitForRequest("**/sessions/benchmark-chat-3-main/runs?*");
  const interrupted = await second.evaluate(
    async (button: HTMLElement, back) => {
      button.click();
      for (let i = 0; i < 12; i++) {
        await new Promise(requestAnimationFrame);
        if (!document.querySelector("[data-holding]")) return false;
        if (
          document.querySelector(
            '[data-visible="true"] [data-run-id="benchmark-chat-2-3"]',
          )
        ) {
          (back as HTMLElement).click();
          return true;
        }
      }
      return false;
    },
    first,
  );
  await (await (await slow).response())?.finished();
  expect(interrupted).toBe(true);
  await expect(
    active.locator('[data-run-id="benchmark-chat-0-3"]'),
  ).toBeInViewport();
  await expect(page.locator("[data-holding]")).toHaveCount(0);
  expect(await page.locator("html").getAttribute("data-first-read")).toBeNull();
});

for (const evicted of [false, true]) {
  test(`returning to a tall draft keeps its last reply steady ${evicted ? "after eviction" : "across frames"}`, async ({
    page,
  }) => {
    const [first, ...others] = await seedChats(
      page,
      evicted ? retainedConversationCount + 1 : 2,
      12,
    );
    const panel = page.locator(`#panel-${first.id}`);
    const editor = panel.locator(".prompt-editor").first();
    const answer = panel.locator(`[data-run-id="${first.id}-12"]`);
    await expect(answer).toBeInViewport();
    await editor.fill(
      "draft one\ndraft two\ndraft three\ndraft four\ndraft five",
    );
    await expect(editor).toContainText("draft five");
    await expect
      .poll(() => editor.evaluate((el) => el.clientHeight))
      .toBeGreaterThan(75);
    for (const other of others) await switchChat(page, other, 12);
    if (evicted) await expect(answer).toHaveCount(0);
    const tops = await page
      .locator(`#tab-${first.id}`)
      .evaluate(async (tab, id) => {
        (tab as HTMLElement).click();
        const positions: number[] = [];
        for (let i = 0; i < 15; i++) {
          await new Promise(requestAnimationFrame);
          const answer = document.querySelector(
            `#panel-${id}[data-visible="true"] [data-run-id="${id}-12"]`,
          );
          if (answer) positions.push(answer.getBoundingClientRect().top);
        }
        return positions;
      }, first.id);
    await expect(editor).toContainText("draft five");
    await expect(answer).toBeInViewport();
    expect(tops.length).toBeGreaterThan(4);
    expect(
      Math.max(...tops) - Math.min(...tops),
      JSON.stringify(tops),
    ).toBeLessThanOrEqual(2);
  });
}

test("a slow cold chat releases the old panel and shows loading until the reply arrives", async ({
  page,
}) => {
  const [first, other] = await seedChats(page, 2, 3);
  await expect(
    page.locator(`#panel-${first.id} [data-run-id="${first.id}-3"]`),
  ).toBeInViewport();
  const slow = Promise.withResolvers<void>();
  await page.route(`**/chats/${other.id}?*`, async (route) => {
    await slow.promise;
    await route.fallback();
  });
  // Simulate a keyboard tab switch, which does not move focus to the tab.
  const editor = page.locator(`#panel-${first.id} .prompt-editor`).first();
  await editor.focus();
  const focusStayed = await page
    .locator(`#tab-${other.id}`)
    .evaluate(async (el: HTMLElement) => {
      const previous = document.activeElement;
      el.click();
      await new Promise(requestAnimationFrame);
      return previous === document.activeElement;
    });
  const panel = page.locator(`#panel-${other.id}`);
  try {
    expect(focusStayed).toBe(false);
    await expect(panel.locator(".loading")).toHaveCSS("opacity", "1", {
      timeout: 1500,
    });
    await expect(page.locator("[data-holding]")).toHaveCount(0);
    await expect(page.locator(`#panel-${first.id}`)).toHaveCSS(
      "content-visibility",
      "hidden",
    );
  } finally {
    slow.resolve();
  }
  await expect(panel.locator(`[data-run-id="${other.id}-3"]`)).toBeInViewport();
  await expect(panel.locator(".loading")).toHaveCount(0);
});

test("a slow fork keeps its loader visible while inherited messages arrive", async ({
  page,
}) => {
  const [parent, fork] = await seedChats(page, 2, 3, {
    sidebar: "all",
    includeSession: true,
  });
  const id = `${fork.id}-main`;
  const metadata = Promise.withResolvers<void>();
  const inherited = Promise.withResolvers<void>();
  await page.route(`**/sessions/${id}/runs?*`, async (route) => {
    await metadata.promise;
    await route.fulfill({
      json: {
        runs: [],
        requests: [],
        cursor: 1,
        sessionView: {
          session: {
            id,
            chatId: fork.id,
            agentId: fork.agentId,
            kind: "topic",
            nativeId: "",
            roots: [],
            primaryRootId: "",
            selection,
            createdAt: timestamp,
            handoffFrom: {
              sessionId: `${parent.id}-main`,
              kind: "main",
              upToSequence: 1,
            },
          } satisfies Session,
        },
      },
    });
  });
  await page.route(`**/sessions/${id}/inherited-runs`, async (route) => {
    await inherited.promise;
    await route.fulfill({ json: { runs: [], total: 0 } });
  });
  const active = page.locator(
    '.tab-panel[data-pane="side"][data-visible="true"]',
  );
  try {
    await page
      .locator(`#agent-sidebar button[data-session-id="${id}"]`)
      .click();
    await expect(active.locator(".loading")).toHaveCSS("opacity", "1");
    const request = page.waitForRequest(`**/sessions/${id}/inherited-runs`);
    metadata.resolve();
    await request;
    const visible = await active.evaluate(
      async (panel) => {
        for (let i = 0; i < 8; i++) {
          await new Promise(requestAnimationFrame);
          const loader = panel.querySelector(".loading");
          if (!loader || getComputedStyle(loader).opacity !== "1") return false;
        }
        return true;
      },
      undefined,
      { timeout: 3000 },
    );
    expect(visible).toBe(true);
  } finally {
    metadata.resolve();
    inherited.resolve();
  }
  await expect(active.locator(".loading")).toHaveCount(0);
  await expect(active.locator("[data-fork-divider]")).toBeVisible();
});

test("opening an inline topic in a detached Chat keeps the list until the first reply", async ({
  page,
}) => {
  const history = page.waitForResponse("**/api/chats/benchmark-chat-0?*");
  const [chat] = await seedChats(page, 1, 3, { mixedHistory: true });
  const view = (await (await history).json()) as ChatView;
  const session = view.sessions.find((s) => s.kind === "topic")!;
  const root = view.runs.find((r) => r.sessionId === session.id)!;
  const panel = page.locator(`#panel-${chat.id}`);
  const expand = panel
    .locator(`.topic-thread[data-session-id="${session.id}"]`)
    .getByRole("button", { name: "在当前对话展开话题" });
  await expect(expand).toBeVisible();
  const reply = Promise.withResolvers<void>();
  await page.route(`**/sessions/${session.id}/runs?*`, async (route) => {
    await reply.promise;
    await route.fulfill({
      json: {
        runs: [root],
        requests: [],
        cursor: 1,
        sessionView: { session, root },
      },
    });
  });
  const firstFrame = await expand.evaluate(async (button: HTMLElement) => {
    const list = button.closest(".tab-panel")!;
    const selector = `#${CSS.escape(list.id)}`;
    button.click();
    await new Promise(requestAnimationFrame);
    const loader = document.querySelector(`${selector} .loading`);
    return {
      loader: loader ? getComputedStyle(loader).opacity : null,
      list: list.hasAttribute("data-holding") && list.contains(button),
      uniqueId: document.querySelectorAll(selector).length,
    };
  });
  reply.resolve();
  await expect(
    panel.locator(`.topic-conversation [data-run-id="${root.id}"]`),
  ).toBeInViewport();
  expect(firstFrame).toEqual({ loader: "0", list: true, uniqueId: 1 });
  await panel.getByRole("button", { name: "收起并返回消息列表" }).click();
  await expect(expand).toBeFocused();
  await expect(panel).toHaveCount(1);
});

for (const tall of [true, false]) {
  test(`first paint covers the viewport with ${tall ? "an oversized" : "an overestimated"} last reply`, async ({
    page,
  }) => {
    // Markdown collapses consecutive empty lines. Both replies have large
    // estimates, but only one of them actually fills the conversation.
    const lastReply = [
      tall ? "Paragraph.\n\n".repeat(60) : "\n".repeat(150),
      reply,
    ].join("\n");
    const [first, other] = await seedChats(page, 2, 12, { lastReply });
    await expect(
      page.locator(`#panel-${first.id} [data-message-id="${first.id}-12"]`),
    ).toBeInViewport();
    const snapshot = await page
      .locator(`#tab-${other.id}`)
      .evaluate(async (tab, id) => {
        (tab as HTMLElement).click();
        for (let i = 0; i < 60; i++) {
          await new Promise(requestAnimationFrame);
          if (document.querySelector("[data-holding]")) continue;
          const viewport = document.querySelector<HTMLElement>(
            `#panel-${id} .chat-scroll`,
          );
          const last = viewport?.querySelector<HTMLElement>(
            `[data-message-id="${id}-12"]`,
          );
          if (!viewport || !last) continue;
          const bounds = viewport.getBoundingClientRect();
          const rows = viewport.querySelectorAll("[data-message-id]");
          const gap = rows[0].getBoundingClientRect().top - bounds.top;
          const end =
            viewport.scrollHeight - viewport.clientHeight - viewport.scrollTop;
          // Simulate an immediate upward scroll before idle overscan runs.
          const deltaY = last.getBoundingClientRect().top - bounds.top - 180;
          if (deltaY < 0) {
            viewport.dispatchEvent(
              new WheelEvent("wheel", { bubbles: true, deltaY }),
            );
            viewport.scrollTop += deltaY;
          }
          return { gap, end, rows: rows.length };
        }
        throw new Error("The destination never became visible");
      }, other.id);
    expect(snapshot.gap).toBeLessThanOrEqual(24);
    expect(Math.abs(snapshot.end)).toBeLessThanOrEqual(2);
    if (tall) expect(snapshot.rows).toBe(1);
    else expect(snapshot.rows).toBeGreaterThan(1);
    await expect(
      page.locator(`#panel-${other.id} [data-message-id="${other.id}-11"]`),
    ).toBeInViewport();
  });
}
