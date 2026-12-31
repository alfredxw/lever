import { expect, test, type Page } from "@playwright/test";
import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { dirname } from "node:path";
import type {
  Agent,
  Chat,
  ChatView,
  Overview,
  Run,
  Session,
  SessionRuns,
  SessionView,
} from "../../src/api/types.gen";

// Comprehensive cold-switch & core-interaction benchmark.
// Measures:
// 1. Pure cold chat switches (same agent hub tab, NO hover prefetch, heavy markdown/code/tables)
// 2. Realistic hover+pointerdown cold chat switches
// 3. Cold cross-agent switches
// 4. Cold standalone topic switches
// 5. Warm same-agent hub chat revisits
// 6. Fast wheel scrolling through heavy markdown/code/tables
// 7. Typing latency in composer while sessions exist

const timestamp = "2026-12-08T10:00:00Z";
const selection = { provider: "codex", model: "gpt-5", effort: "medium", fast: false };

function buildHeavyMarkdown(seed: number) {
  return [
    `## Analysis & Implementation Plan #${seed}`,
    `We traced the cold session switch path across the Electron shell, React workspace tabs, virtualized timeline, and SQLite reader pool for turn **${seed}**.`,
    "",
    "### Key Bottlenecks Found",
    `- Avoid forced layout reflows in \`MessageTimeline\` (\`scrollHeight - clientHeight\`) during commit and scroll.`,
    `- Eliminate eager JSX evaluation inside closed popovers ([design notes](https://example.com/design-${seed})).`,
    `- Cache tokenized code blocks and \`Intl.DateTimeFormat\` instances across session switches.`,
    "",
    "| Metric | Baseline | Target | Notes |",
    "| --- | --- | --- | --- |",
    `| Cold Chat Switch P95 | ${180 + seed}ms | <75ms | Full mount + Markdown + Composer |`,
    `| Same-Agent Revisit P95 | ${60 + seed}ms | <16ms | Retain hub chat DOM |`,
    `| Scroll Frame P95 | ${24 + (seed % 5)}ms | <10ms | Zero layout thrash |`,
    "",
    "```typescript",
    `export function optimizeSwitch_${seed}(items: readonly { id: string; text: string }[]) {`,
    "  const cache = new Map<string, number>();",
    "  let total = 0;",
    "  for (let i = 0; i < items.length; i++) {",
    "    const item = items[i];",
    "    const lines = item.text.split('\\n').length;",
    "    const est = Math.max(120, Math.min(1800, lines * 24 + 96));",
    "    cache.set(item.id, est);",
    "    total += est;",
    "  }",
    "  return { cache, total, ready: total > 0 };",
    "}",
    "```",
    "",
    "```go",
    `func (s *Store) LoadFastPage_${seed}(ctx context.Context, chatID string, limit int) ([]Run, error) {`,
    "    tx, err := s.ReadDB().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})",
    "    if err != nil {",
    "        return nil, err",
    "    }",
    "    defer tx.Rollback()",
    "    return s.queryIndexedRuns(ctx, tx, chatID, limit)",
    "}",
    "```",
    "",
    `Final verification marker ${seed}: all invariants preserved and ready for rollout.`,
  ].join("\n");
}

function fixtureContext() {
  return JSON.parse(
    readFileSync(
      process.env.LEVER_TEST_CONTEXT ?? "../output/e2e/context.json",
      "utf8",
    ),
  ) as { url: string; scope: string };
}

function stats(values: number[]) {
  const sorted = [...values].sort((a, b) => a - b);
  const pick = (q: number) =>
    sorted.length
      ? Math.round(
          sorted[Math.min(sorted.length - 1, Math.floor(q * sorted.length))] *
            10,
        ) / 10
      : 0;
  const avg = sorted.length
    ? Math.round((sorted.reduce((a, b) => a + b, 0) / sorted.length) * 10) / 10
    : 0;
  return {
    count: sorted.length,
    avg,
    p50: pick(0.5),
    p95: pick(0.95),
    max: Math.round((sorted.at(-1) ?? 0) * 10) / 10,
  };
}

declare global {
  interface Window {
    __coldPerf: {
      longTasks: { start: number; duration: number }[];
      frames: { at: number; dt: number }[];
      fetches: { at: number; end: number; duration: number; path: string }[];
      keyLatency: { at: number; latency: number }[];
      actionAt: number;
    };
  }
}

function instrumentColdPerf() {
  const perf: Window["__coldPerf"] = {
    longTasks: [],
    frames: [],
    fetches: [],
    keyLatency: [],
    actionAt: 0,
  };
  window.__coldPerf = perf;
  try {
    new PerformanceObserver((list) => {
      for (const entry of list.getEntries()) {
        perf.longTasks.push({ start: entry.startTime, duration: entry.duration });
      }
    }).observe({ type: "longtask", buffered: true });
  } catch {
    // Not supported in WebKit.
  }
  let lastFrame = performance.now();
  const tick = (now: number) => {
    const dt = now - lastFrame;
    lastFrame = now;
    if (dt > 0 && dt < 10_000) perf.frames.push({ at: now, dt });
    requestAnimationFrame(tick);
  };
  requestAnimationFrame(tick);
  addEventListener(
    "keydown",
    (event) => {
      const at = event.timeStamp;
      requestAnimationFrame(() =>
        setTimeout(() =>
          perf.keyLatency.push({ at, latency: performance.now() - at }),
        ),
      );
    },
    { capture: true },
  );
  const nativeFetch = window.fetch.bind(window);
  window.fetch = async (input: RequestInfo | URL, init?: RequestInit) => {
    const rawUrl =
      typeof input === "string"
        ? input
        : input instanceof URL
          ? input.toString()
          : input.url;
    if (!rawUrl.includes("/api/")) return nativeFetch(input, init);
    const start = performance.now();
    const record = {
      at: start,
      end: start,
      duration: 0,
      path: rawUrl.replace(/^https?:\/\/[^/]+/, ""),
    };
    perf.fetches.push(record);
    try {
      const res = await nativeFetch(input, init);
      record.end = performance.now();
      record.duration = record.end - start;
      return res;
    } catch (err) {
      record.end = performance.now();
      record.duration = record.end - start;
      throw err;
    }
  };
}

test("cold switch and core interaction benchmark", async ({ page, browserName }) => {
  test.skip(browserName !== "chromium", "Electron uses Chromium");
  const { url, scope } = fixtureContext();
  const throttle = Number(process.env.PERF_CPU_THROTTLE ?? 1);
  const apiDelayMs = Number(process.env.PERF_API_DELAY_MS ?? 12);
  const legacySession = process.env.PERF_LEGACY_SESSION === "1";

  await page.addInitScript(instrumentColdPerf);

  // Seed 5 agents, 14 heavy chats on Agent 0 (including 4 topics), and 2 chats each on Agents 1..4.
  const turnsPerChat = 24;
  const agents: Agent[] = Array.from({ length: 5 }, (_, i) => ({
    id: `perf-agent-${i}`,
    name: `Agent ${i + 1}`,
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
  }));

  const chats: Chat[] = [];
  const conversations: Overview["conversations"] = [];
  const topicSessions = new Map<string, { chatId: string; agentId: string; title: string }>();

  for (let i = 0; i < 14; i++) {
    const id = `a0-chat-${i}`;
    chats.push({
      id,
      agentId: agents[0].id,
      title: `Session ${i + 1}`,
      source: "local",
      createdAt: timestamp,
      updatedAt: timestamp,
    });
    conversations.push({
      id: `${id}-main`,
      agentId: agents[0].id,
      chatId: id,
      kind: "main",
      title: `Session ${i + 1}`,
      preview: `Final verification marker ${turnsPerChat}`,
      messageAt: timestamp,
      unreadSequence: turnsPerChat,
      readSequence: turnsPerChat,
    });
  }
  // Add 4 standalone topics under a0-chat-0
  for (let t = 0; t < 4; t++) {
    const sid = `a0-topic-${t}`;
    const title = `Topic Thread ${t + 1}`;
    topicSessions.set(sid, { chatId: "a0-chat-0", agentId: agents[0].id, title });
    conversations.push({
      id: sid,
      agentId: agents[0].id,
      chatId: "a0-chat-0",
      kind: "topic",
      title,
      preview: `Final verification marker ${turnsPerChat}`,
      messageAt: timestamp,
      unreadSequence: turnsPerChat,
      readSequence: turnsPerChat,
    });
  }
  // Cross-agent chats
  const crossAgentChats: { agentId: string; chatId: string; sessionId: string }[] = [];
  for (let a = 1; a < agents.length; a++) {
    const id = `a${a}-chat-0`;
    chats.push({
      id,
      agentId: agents[a].id,
      title: `Agent ${a + 1} Session`,
      source: "local",
      createdAt: timestamp,
      updatedAt: timestamp,
    });
    conversations.push({
      id: `${id}-main`,
      agentId: agents[a].id,
      chatId: id,
      kind: "main",
      title: `Agent ${a + 1} Session`,
      preview: `Final verification marker ${turnsPerChat}`,
      messageAt: timestamp,
      unreadSequence: turnsPerChat,
      readSequence: turnsPerChat,
    });
    crossAgentChats.push({ agentId: agents[a].id, chatId: id, sessionId: `${id}-main` });
  }

  const overview = {
    cursor: 100,
    agents,
    chats,
    conversations,
    runs: [],
    requests: [],
    dataDir: "",
    homeDir: "",
    deviceId: "fixture",
    deviceName: "fixture",
    platform: process.platform,
  } satisfies Partial<Overview>;

  const buildRuns = (chatId: string, sessionId: string, agentId: string, first: number, before: number): Run[] =>
    Array.from({ length: before - first }, (_, idx) => {
      const seq = first + idx;
      return {
        id: `${sessionId}-run-${seq}`,
        chatId,
        sessionId,
        agentId,
        sequence: seq,
        selection,
        input: `Investigate desktop UI latency and optimize turn ${seq}.`,
        attachments: [],
        handoff: false,
        status: "completed",
        stepCount: 4,
        items: [
          {
            id: `${sessionId}-text-${seq}`,
            kind: "text",
            title: "",
            text: buildHeavyMarkdown(seq),
            status: "completed",
          },
        ],
        createdAt: timestamp,
        finishedAt: timestamp,
      };
    });

  const delay = () =>
    apiDelayMs > 0
      ? new Promise((r) => setTimeout(r, apiDelayMs))
      : Promise.resolve();

  await page.route((u) => u.pathname === "/api/overview", (route) =>
    route.fulfill({ json: overview }),
  );
  await page.route(/\/api\/chats\/[^/]+(\?|$)/, async (route) => {
    const u = new URL(route.request().url());
    const chatId = u.pathname.split("/").pop()!;
    const chat = chats.find((c) => c.id === chatId);
    if (!chat) return route.fallback();
    await delay();
    const agent = agents.find((a) => a.id === chat.agentId)!;
    const session: Session = {
      id: `${chat.id}-main`,
      agentId: agent.id,
      chatId: chat.id,
      kind: "main",
      nativeId: "",
      roots: agent.profile.roots,
      primaryRootId: agent.profile.primaryRootId,
      selection,
      createdAt: timestamp,
    };
    const limit = Number(u.searchParams.get("limit") ?? 12);
    const before = Number(u.searchParams.get("before")) || turnsPerChat + 1;
    const first = Math.max(1, before - limit);
    const runs = buildRuns(chat.id, session.id, agent.id, first, before);
    const view: ChatView = {
      chat,
      sessions: [session],
      entries: runs.map((r) => ({
        sessionId: session.id,
        runId: r.id,
        kind: "main",
        sequence: r.sequence,
        replyCount: 0,
      })),
      runs,
      requests: [],
      cursor: 100,
      hasMore: first > 1,
    };
    return route.fulfill({ json: view });
  });
  await page.route(/\/api\/chats\/[^/]+\/delegations/, async (route) => {
    await delay();
    return route.fulfill({ json: { outgoing: {}, sources: {} } });
  });
  function sessionView(conv: (typeof conversations)[number]): SessionView {
    const agent = agents.find((a) => a.id === conv.agentId) ?? agents[0];
    const session: Session = {
      id: conv.id,
      agentId: agent.id,
      chatId: conv.chatId,
      kind: conv.kind,
      title: conv.title,
      nativeId: "",
      roots: agent.profile.roots,
      primaryRootId: agent.profile.primaryRootId,
      selection,
      createdAt: timestamp,
    };
    const root = buildRuns(conv.chatId, conv.id, agent.id, 1, 2)[0];
    return { session, root };
  }
  await page.route(/\/api\/sessions\/[^/]+\/runs/, async (route) => {
    const u = new URL(route.request().url());
    const parts = u.pathname.split("/");
    const sid = parts[parts.length - 2];
    const conv = conversations.find((c) => c.id === sid);
    if (!conv) return route.fallback();
    await delay();
    const limit = Number(u.searchParams.get("limit") ?? 12);
    const before = Number(u.searchParams.get("before")) || turnsPerChat + 1;
    const first = Math.max(1, before - limit);
    const runs = buildRuns(conv.chatId, sid, conv.agentId, first, before);
    const payload: SessionRuns = {
      // Mirror the local API, including the true root outside this page.
      sessionView:
        !legacySession && u.searchParams.get("includeSession") === "1"
          ? sessionView(conv)
          : undefined,
      runs,
      requests: [],
      cursor: 100,
      nextBefore: first > 1 ? first : 0,
    };
    return route.fulfill({ json: payload });
  });
  await page.route(/\/api\/sessions\/[^/]+(\?|$)/, async (route) => {
    const u = new URL(route.request().url());
    const sid = u.pathname.split("/").pop()!;
    const conv = conversations.find((c) => c.id === sid);
    if (!conv) return route.fallback();
    await delay();
    return route.fulfill({ json: sessionView(conv) });
  });
  await page.route("**/api/agents/*/topics*", async (route) => {
    await delay();
    return route.fulfill({ status: 404, json: { error: "not found" } });
  });

  await page.addInitScript(
    ({ agentId }) => {
      localStorage.setItem("lever:agent", agentId);
      localStorage.setItem("lever:agent-view", "all");
    },
    { agentId: agents[0].id },
  );

  await page.goto(url);
  const sidebar = page.locator("#agent-sidebar");
  await expect(sidebar.locator(`[data-agent-id="${agents[0].id}"]`)).toBeVisible();
  // Ensure all agent groups are expanded
  for (const agent of agents) {
    const group = sidebar.locator(`[data-agent-id="${agent.id}"]`);
    if ((await group.getAttribute("aria-expanded")) === "false") {
      await group.getByRole("button").first().click();
    }
  }
  // Wait for initial chat to render
  await expect(
    page.locator(
      `.tab-panel[data-conversation][data-visible="true"] [data-run-id="a0-chat-0-main-run-${turnsPerChat}"]`,
    ),
  ).toBeVisible();

  const cdp = await page.context().newCDPSession(page);
  if (throttle > 1) {
    await cdp.send("Emulation.setCPUThrottlingRate", { rate: throttle });
  }
  const doProfile = Boolean(process.env.PERF_CPU_PROFILE);
  if (doProfile) {
    await cdp.send("Profiler.enable");
    await cdp.send("Profiler.setSamplingInterval", { interval: 200 });
  }
  const profiled = async <T,>(name: string, fn: () => Promise<T>) => {
    if (!doProfile) return fn();
    await cdp.send("Profiler.start");
    const res = await fn();
    const { profile } = await cdp.send("Profiler.stop");
    mkdirSync("test-results-perf", { recursive: true });
    writeFileSync(
      `test-results-perf/cold-${name}.cpuprofile`,
      JSON.stringify(profile),
    );
    return res;
  };

  const row = (sessionId: string) =>
    sidebar.locator(`button[data-session-id="${sessionId}"]`);

  // A main session opens in both Chat and the side pane. Count it only when
  // the latest reply is visible in both. A standalone topic only changes one.
  const switchSession = async (
    sessionId: string,
    latestRunId: string,
    { hoverMs = 0, pointerLeadMs = 0 } = {},
  ) => {
    const button = row(sessionId);
    await button.scrollIntoViewIfNeeded();
    if (hoverMs > 0) {
      await button.hover();
      await page.waitForTimeout(hoverMs);
    }
    const box = await button.boundingBox();
    expect(box).not.toBeNull();
    const cx = box!.x + box!.width / 2;
    const cy = box!.y + box!.height / 2;
    if (hoverMs === 0) {
      // Move pointer away first so hover prefetch doesn't trigger before click
      await page.mouse.move(10, 10);
      await page.waitForTimeout(20);
    }
    const startAt = await page.evaluate(() => {
      const now = performance.now();
      window.__coldPerf.actionAt = now;
      return now;
    });
    if (pointerLeadMs > 0) {
      await page.mouse.move(cx, cy);
      await page.mouse.down();
      await page.waitForTimeout(pointerLeadMs);
      await page.evaluate(() => {
        window.__coldPerf.actionAt = performance.now();
      });
      await page.mouse.up();
    } else {
      await page.mouse.click(cx, cy);
    }
    const handle = await page.waitForFunction(
      ({ runId, expectedPanes }) => {
        // A mounted destination can still be covered by the previous panel.
        if (document.querySelector(".tab-panel[data-holding]")) return false;
        const panels = Array.from(
          document.querySelectorAll<HTMLElement>(
            '.tab-panel[data-conversation][data-visible="true"]',
          ),
        );
        let ready = 0;
        for (const panel of panels) {
          const run = panel.querySelector(`[data-run-id="${runId}"]`);
          const scroller = panel.querySelector(".chat-scroll");
          if (!run || !scroller) continue;
          if (!run.textContent?.includes("Final verification marker")) continue;
          const a = run.getBoundingClientRect();
          const b = scroller.getBoundingClientRect();
          if (a.height === 0 || a.bottom <= b.top || a.top >= b.bottom) continue;
          if (++ready === expectedPanes)
            return performance.now() - window.__coldPerf.actionAt;
        }
        return false;
      },
      { runId: latestRunId, expectedPanes: sessionId.endsWith("-main") ? 2 : 1 },
      { polling: "raf", timeout: 30_000 },
    );
    const ms = (await handle.jsonValue()) as number;
    const endAt = await page.evaluate(() => performance.now());
    return { ms, startAt, endAt };
  };

  const summarizeSpan = async (start: number, end: number) => {
    const perf = await page.evaluate(() => window.__coldPerf);
    const inside = (t: number) => t >= start && t <= end;
    const frames = perf.frames.filter((f) => inside(f.at)).map((f) => f.dt);
    const longTasks = perf.longTasks.filter((t) => inside(t.start));
    const fetches = perf.fetches.filter((f) => inside(f.at));
    const keys = perf.keyLatency.filter((k) => inside(k.at)).map((k) => k.latency);
    const secs = Math.max(0.001, (end - start) / 1000);
    return {
      durationMs: Math.round(end - start),
      longTasks: {
        count: longTasks.length,
        totalMs: Math.round(longTasks.reduce((s, t) => s + t.duration, 0)),
        maxMs: Math.round(Math.max(0, ...longTasks.map((t) => t.duration))),
      },
      frames: {
        ...stats(frames),
        fps: Math.round((frames.length / secs) * 10) / 10,
        over25ms: frames.filter((d) => d > 25).length,
        over50ms: frames.filter((d) => d > 50).length,
        over100ms: frames.filter((d) => d > 100).length,
      },
      fetches: {
        count: fetches.length,
        chatFetches: fetches.filter((f) => f.path.includes("/api/chats/")).length,
        sessionFetches: fetches.filter((f) => f.path.includes("/api/sessions/")).length,
      },
      keyToFrame: stats(keys),
    };
  };

  // Phase 1: Pure COLD same-agent chat switches (sessions 1..6, no hover)
  const coldSameStart = await page.evaluate(() => performance.now());
  const coldSameAgent: number[] = [];
  await profiled("same-agent", async () => {
    for (let i = 1; i <= 6; i++) {
      const sid = `a0-chat-${i}-main`;
      const r = await switchSession(sid, `${sid}-run-${turnsPerChat}`);
      coldSameAgent.push(r.ms);
      await page.waitForTimeout(80);
    }
  });
  const coldSameEnd = await page.evaluate(() => performance.now());

  // Phase 2: Realistic hover/pointerdown COLD same-agent switches (sessions 7..10, 70ms pointerdown lead)
  const coldLeadStart = await page.evaluate(() => performance.now());
  const coldWithLead: number[] = [];
  for (let i = 7; i <= 10; i++) {
    const sid = `a0-chat-${i}-main`;
    const r = await switchSession(sid, `${sid}-run-${turnsPerChat}`, {
      pointerLeadMs: 70,
    });
    coldWithLead.push(r.ms);
    await page.waitForTimeout(80);
  }
  const coldLeadEnd = await page.evaluate(() => performance.now());

  // Phase 3: Pure COLD cross-agent switches (agents 1..4)
  const coldCrossStart = await page.evaluate(() => performance.now());
  const coldCrossAgent: number[] = [];
  await profiled("cross-agent", async () => {
    for (const target of crossAgentChats) {
      const r = await switchSession(
        target.sessionId,
        `${target.sessionId}-run-${turnsPerChat}`,
      );
      coldCrossAgent.push(r.ms);
      await page.waitForTimeout(80);
    }
  });
  const coldCrossEnd = await page.evaluate(() => performance.now());

  // Phase 4: Pure COLD topic switches (topics 0..3)
  const coldTopicStart = await page.evaluate(() => performance.now());
  const coldTopics: number[] = [];
  await profiled("topics", async () => {
    for (let t = 0; t < 4; t++) {
      const sid = `a0-topic-${t}`;
      const r = await switchSession(sid, `${sid}-run-${turnsPerChat}`);
      coldTopics.push(r.ms);
      await page.waitForTimeout(80);
    }
  });
  const coldTopicEnd = await page.evaluate(() => performance.now());

  // Phase 5: WARM same-agent hub revisits (sessions 1..4 x 2 passes)
  // Re-open sessions 1..4 into the default 5-tab pane window before timing,
  // since Phases 2 and 4 open >5 tabs and trigger pane tab trimming.
  for (let i = 1; i <= 4; i++) {
    const sid = `a0-chat-${i}-main`;
    await switchSession(sid, `${sid}-run-${turnsPerChat}`);
  }
  const warmSameStart = await page.evaluate(() => performance.now());
  const warmSameAgent: number[] = [];
  await profiled("warm-same-agent", async () => {
    for (let pass = 0; pass < 2; pass++) {
      for (let i = 1; i <= 4; i++) {
        const sid = `a0-chat-${i}-main`;
        const r = await switchSession(sid, `${sid}-run-${turnsPerChat}`);
        warmSameAgent.push(r.ms);
      }
    }
  });
  const warmSameEnd = await page.evaluate(() => performance.now());

  // Phase 6: Heavy scrolling through session 1
  const scrollStart = await page.evaluate(() => performance.now());
  await profiled("scroll", async () => {
    const scroller = page
      .locator('.tab-panel[data-conversation][data-visible="true"] .chat-scroll')
      .first();
    const box = await scroller.boundingBox();
    if (box) await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2);
    for (let s = 0; s < 16; s++) {
      await page.mouse.wheel(0, -520);
      await page.waitForTimeout(55);
    }
    for (let s = 0; s < 16; s++) {
      await page.mouse.wheel(0, 520);
      await page.waitForTimeout(55);
    }
    await page.waitForTimeout(150);
  });
  const scrollEnd = await page.evaluate(() => performance.now());

  // Phase 7: Fast typing in composer
  const composer = page
    .locator('.tab-panel[data-conversation][data-visible="true"]')
    .first()
    .getByRole("textbox", { name: /^(发送消息|回复话题)$/ });
  await composer.click();
  const typeStart = await page.evaluate(() => performance.now());
  await profiled("typing", async () => {
    await page.keyboard.type(
      "optimizing electron desktop ui responsiveness and cold session switching latency across all conversations",
      { delay: 20 },
    );
    await page.waitForTimeout(150);
  });
  const typeEnd = await page.evaluate(() => performance.now());

  const report = {
    throttle,
    apiDelayMs,
    legacySession,
    coldSameAgent: {
      latency: stats(coldSameAgent),
      samples: coldSameAgent.map((v) => Math.round(v)),
      ...(await summarizeSpan(coldSameStart, coldSameEnd)),
    },
    coldWithPointerLead: {
      latency: stats(coldWithLead),
      samples: coldWithLead.map((v) => Math.round(v)),
      ...(await summarizeSpan(coldLeadStart, coldLeadEnd)),
    },
    coldCrossAgent: {
      latency: stats(coldCrossAgent),
      samples: coldCrossAgent.map((v) => Math.round(v)),
      ...(await summarizeSpan(coldCrossStart, coldCrossEnd)),
    },
    coldTopics: {
      latency: stats(coldTopics),
      samples: coldTopics.map((v) => Math.round(v)),
      ...(await summarizeSpan(coldTopicStart, coldTopicEnd)),
    },
    warmSameAgent: {
      latency: stats(warmSameAgent),
      samples: warmSameAgent.map((v) => Math.round(v)),
      ...(await summarizeSpan(warmSameStart, warmSameEnd)),
    },
    scroll: await summarizeSpan(scrollStart, scrollEnd),
    typing: await summarizeSpan(typeStart, typeEnd),
  };

  const line = JSON.stringify(report, null, 2);
  console.log(`COLD_PERF_RESULT\n${line}`);
  const out = process.env.PERF_OUT || "test-results-perf/cold-perf.json";
  mkdirSync(dirname(out), { recursive: true });
  writeFileSync(out, `${line}\n`);
});
