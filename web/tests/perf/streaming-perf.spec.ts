import { randomUUID } from "node:crypto";
import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { dirname } from "node:path";
import { expect, test, type Page } from "@playwright/test";
import type { Agent, Overview, Run } from "../../src/api/types.gen";

// Streaming responsiveness benchmark. Run with `pnpm test:perf`.
// Runs N concurrent "[stream-load]" background chats from fakeruntime while the
// page visits seeded conversations, types into a separate chat's composer,
// switches between retained conversations, and watches/scrolls a live stream.

const loadStreams = Math.max(1, Number(process.env.PERF_LOAD_STREAMS ?? 8));
const streamSeconds = Math.max(30, Number(process.env.PERF_STREAM_SECONDS ?? 90));
const seedTurns = 4;
const seedSeconds = 4;
const switches = 10;
const typed =
  "the quick brown fox jumps over the lazy dog while the agents keep streaming long answers, " +
  "tool output and code blocks into the background chats right now ok";

type Span = { start: number; end: number };

type FetchRecord = {
  at: number;
  end: number;
  duration: number;
  path: string;
  overview: boolean;
  bytes: number;
  aborted: boolean;
  error: boolean;
  inFlight: number;
};

type RealtimeRecord = {
  at: number;
  chars: number;
  liveProgress: boolean;
};

declare global {
  interface Window {
    __perf: {
      longTasks: { start: number; duration: number }[];
      events: { name: string; start: number; duration: number }[];
      frames: { at: number; dt: number }[];
      realtime: RealtimeRecord[];
      fetches: FetchRecord[];
      keyLatency: { at: number; latency: number }[];
      clickAt: number;
    };
  }
}

function fixtureContext() {
  return JSON.parse(
    readFileSync(
      process.env.LEVER_TEST_CONTEXT ?? "../output/e2e/context.json",
      "utf8",
    ),
  ) as { url: string; scope: string };
}

// Collects long tasks, slow events, rAF frame intervals, keystroke-to-frame
// latency, Centrifuge WebSocket traffic, and /api/overview fetch activity.
function instrument() {
  const perf: Window["__perf"] = {
    longTasks: [],
    events: [],
    frames: [],
    realtime: [],
    fetches: [],
    keyLatency: [],
    clickAt: 0,
  };
  window.__perf = perf;

  try {
    new PerformanceObserver((list) => {
      for (const entry of list.getEntries()) {
        perf.longTasks.push({ start: entry.startTime, duration: entry.duration });
      }
    }).observe({ type: "longtask", buffered: true });
  } catch {
    // WebKit does not implement longtask observer.
  }

  try {
    new PerformanceObserver((list) => {
      for (const entry of list.getEntries()) {
        perf.events.push({
          name: entry.name,
          start: entry.startTime,
          duration: entry.duration,
        });
      }
    }).observe({
      type: "event",
      buffered: true,
      durationThreshold: 16,
    } as PerformanceObserverInit);
  } catch {
    // WebKit may not support Event Timing durationThreshold.
  }

  let lastFrame = performance.now();
  const tick = (now: number) => {
    const dt = now - lastFrame;
    lastFrame = now;
    if (dt > 0 && dt < 10_000) {
      perf.frames.push({ at: now, dt });
    }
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
  addEventListener(
    "pointerdown",
    (event) => {
      perf.clickAt = event.timeStamp;
    },
    { capture: true },
  );

  const NativeWS = window.WebSocket;
  window.WebSocket = class extends NativeWS {
    constructor(url: string | URL, protocols?: string | string[]) {
      super(url, protocols);
      if (!String(url).includes("/api/realtime")) return;
      this.addEventListener("message", (event: MessageEvent) => {
        const at = performance.now();
        if (typeof event.data === "string") {
          perf.realtime.push({
            at,
            chars: event.data.length,
            liveProgress: event.data.includes('"run-progress"'),
          });
        } else if (event.data instanceof ArrayBuffer) {
          perf.realtime.push({
            at,
            chars: event.data.byteLength,
            liveProgress: false,
          });
        } else if (event.data instanceof Blob) {
          perf.realtime.push({
            at,
            chars: event.data.size,
            liveProgress: false,
          });
        }
      });
    }
  };

  const nativeFetch = window.fetch.bind(window);
  let overviewInFlight = 0;
  window.fetch = async (input: RequestInfo | URL, init?: RequestInit) => {
    const rawUrl =
      typeof input === "string"
        ? input
        : input instanceof URL
          ? input.toString()
          : input.url;
    const isApi = rawUrl.includes("/api/");
    if (!isApi) return nativeFetch(input, init);
    const overview = rawUrl.includes("/api/overview");
    const start = performance.now();
    let inFlight = 0;
    if (overview) {
      overviewInFlight++;
      inFlight = overviewInFlight;
    }
    const record: FetchRecord = {
      at: start,
      end: start,
      duration: 0,
      path: rawUrl.replace(/^https?:\/\/[^/]+/, ""),
      overview,
      bytes: 0,
      aborted: false,
      error: false,
      inFlight,
    };
    perf.fetches.push(record);
    try {
      const response = await nativeFetch(input, init);
      const lenHeader = response.headers.get("content-length");
      if (lenHeader) {
        record.bytes = Number(lenHeader) || 0;
      } else if (overview) {
        try {
          const clone = response.clone();
          const text = await clone.text();
          record.bytes = text.length;
        } catch {
          // Ignore clone failures on aborted streams.
        }
      }
      record.end = performance.now();
      record.duration = record.end - start;
      return response;
    } catch (err) {
      record.end = performance.now();
      record.duration = record.end - start;
      if (err instanceof DOMException && err.name === "AbortError") {
        record.aborted = true;
      } else {
        record.error = true;
      }
      throw err;
    } finally {
      if (overview) overviewInFlight--;
    }
  };
}

function stats(values: number[]) {
  const sorted = [...values].sort((a, b) => a - b);
  const pick = (q: number) =>
    sorted.length
      ? Math.round(
          sorted[Math.min(sorted.length - 1, Math.floor(q * sorted.length))],
        )
      : 0;
  return {
    count: sorted.length,
    p50: pick(0.5),
    p95: pick(0.95),
    max: Math.round(sorted.at(-1) ?? 0),
  };
}

async function summarize(page: Page, span: Span) {
  const perf = await page.evaluate(() => window.__perf);
  const inside = (at: number) => at >= span.start && at <= span.end;
  const longTasks = perf.longTasks.filter((task) => inside(task.start));
  const keyEvents = perf.events.filter(
    (event) =>
      inside(event.start) &&
      ["keydown", "keypress", "input", "keyup", "beforeinput"].includes(
        event.name,
      ),
  );
  const frames = perf.frames.filter((f) => inside(f.at)).map((f) => f.dt);
  const realtime = perf.realtime.filter((message) => inside(message.at));
  const liveProgress = realtime.filter((message) => message.liveProgress);
  const fetches = perf.fetches.filter((f) => inside(f.at));
  const overviewFetches = fetches.filter((f) => f.overview);
  const seconds = Math.max(0.001, (span.end - span.start) / 1000);
  const realtimeChars = realtime.reduce((sum, m) => sum + m.chars, 0);
  const liveChars = liveProgress.reduce((sum, m) => sum + m.chars, 0);
  return {
    durationMs: Math.round(span.end - span.start),
    longTasks: {
      count: longTasks.length,
      totalMs: Math.round(longTasks.reduce((sum, t) => sum + t.duration, 0)),
      maxMs: Math.round(Math.max(0, ...longTasks.map((t) => t.duration))),
    },
    frames: {
      ...stats(frames),
      fps: Math.round((frames.length / seconds) * 10) / 10,
      over25ms: frames.filter((dt) => dt > 25).length,
      over50ms: frames.filter((dt) => dt > 50).length,
      over100ms: frames.filter((dt) => dt > 100).length,
    },
    // Event Timing only reports events of at least 16ms (Chromium).
    slowKeyEvents: stats(keyEvents.map((event) => event.duration)),
    keyToFrame: stats(
      perf.keyLatency
        .filter((entry) => inside(entry.at))
        .map((entry) => entry.latency),
    ),
    realtime: {
      messages: realtime.length,
      chars: realtimeChars,
      charsPerSecond: Math.round(realtimeChars / seconds),
      liveProgressMessages: liveProgress.length,
      liveProgressChars: liveChars,
      liveProgressCharsPerSecond: Math.round(liveChars / seconds),
    },
    http: {
      apiRequests: fetches.length,
      overviewStarted: overviewFetches.length,
      overviewPerSecond:
        Math.round((overviewFetches.length / seconds) * 100) / 100,
      overviewAborted: overviewFetches.filter((f) => f.aborted).length,
      overviewErrors: overviewFetches.filter((f) => f.error).length,
      overviewMaxInFlight: Math.max(
        0,
        ...overviewFetches.map((f) => f.inFlight),
      ),
      overviewBytes: overviewFetches.reduce((sum, f) => sum + f.bytes, 0),
      overviewBytesPerSecond: Math.round(
        overviewFetches.reduce((sum, f) => sum + f.bytes, 0) / seconds,
      ),
      overviewDurationMs: stats(
        overviewFetches
          .filter((f) => !f.aborted && !f.error && f.duration > 0)
          .map((f) => f.duration),
      ),
    },
  };
}

test("streaming responsiveness benchmark", async ({ page, browserName }) => {
  const { url, scope } = fixtureContext();
  await page.addInitScript(instrument);
  // Navigation may complete before the app exchanges the fixture pairing token.
  await Promise.all([
    page.waitForResponse((res) => res.url().endsWith("/api/pair") && res.ok()),
    page.goto(url),
  ]);

  const agentResponse = await page.request.post("/api/agents", {
    data: {
      name: `Perf Agent ${browserName}`,
      profile: {
        provider: "codex",
        roots: [{ id: "root", path: scope }],
        primaryRootId: "root",
        permission: "ask",
        instructions: "",
        skills: [],
        delegations: [],
      },
    },
  });
  expect(agentResponse.ok()).toBe(true);
  const agent = (await agentResponse.json()) as Agent;
  const createChat = async (title: string) => {
    const res = await page.request.post("/api/chats", {
      data: { agentId: agent.id, title },
    });
    expect(res.ok()).toBe(true);
    return ((await res.json()) as { id: string }).id;
  };
  const send = async (chatId: string, text: string, sessionId?: string) => {
    const res = await page.request.post("/api/messages", {
      data: {
        chatId,
        sessionId,
        commandId: randomUUID(),
        operation: "main",
        text,
      },
    });
    expect(res.ok()).toBe(true);
    return (await res.json()) as Run;
  };
  const completed = async (run: Run) => {
    await expect
      .poll(
        async () => {
          const data = (await (
            await page.request.get(`/api/sessions/${run.sessionId}/runs`)
          ).json()) as { runs: Run[] };
          return data.runs.find((item) => item.id === run.id)?.status;
        },
        { intervals: [250], timeout: 60_000 },
      )
      .toBe("completed");
    return run;
  };

  // Seed history: several long turns per chat, plus a short one for typing.
  const history = await Promise.all(
    Array.from({ length: 4 }, async (_, index) => {
      const chatId = await createChat(`History ${index + 1}`);
      let last: Run | undefined;
      for (let turn = 1; turn <= seedTurns; turn++) {
        last = await completed(
          await send(
            chatId,
            `[stream-load:${seedSeconds}] Seed turn ${turn}`,
            last?.sessionId,
          ),
        );
      }
      return { chatId, sessionId: last!.sessionId, lastRunId: last!.id };
    }),
  );
  const typingChat = await createChat("Typing");
  const typingRun = await completed(await send(typingChat, "Hello"));

  // Mark everything read so opening a chat lands on its latest message.
  const overview = (await (
    await page.request.get("/api/overview")
  ).json()) as Overview;
  const readRes = await page.request.post("/api/sessions/read", {
    data: {
      items: overview.conversations.map((item) => ({
        sessionId: item.id,
        sequence: item.unreadSequence,
      })),
    },
  });
  expect(readRes.ok()).toBe(true);

  await page.reload();
  const sidebar = page.locator("#agent-sidebar");
  const agentGroup = sidebar.locator(`[data-agent-id="${agent.id}"]`);
  await expect(agentGroup).toBeVisible();
  if ((await agentGroup.getAttribute("aria-expanded")) === "false") {
    await agentGroup.getByRole("button").first().click();
  }
  const row = (sessionId: string) =>
    sidebar.locator(`button[data-session-id="${sessionId}"]`);

  const switchTo = async (target: (typeof history)[number]) => {
    const button = row(target.sessionId);
    await button.scrollIntoViewIfNeeded();
    await button.click();
    const handle = await page.waitForFunction(
      ({ runId }) => {
        if (document.querySelector(".tab-panel[data-holding]")) return false;
        const panels = Array.from(
          document.querySelectorAll<HTMLElement>(
            '.tab-panel[data-conversation][data-visible="true"]',
          ),
        );
        for (const panel of panels) {
          const run = panel.querySelector(`[data-run-id="${runId}"]`);
          const scroller = panel.querySelector(".chat-scroll");
          if (!run || !scroller) continue;
          if (!run.textContent?.includes("Stream load finished")) continue;
          const a = run.getBoundingClientRect();
          const b = scroller.getBoundingClientRect();
          if (a.height === 0 || a.bottom <= b.top || a.top >= b.bottom)
            continue;
          return performance.now() - window.__perf.clickAt;
        }
        return false;
      },
      { runId: target.lastRunId },
      { polling: "raf", timeout: 30_000 },
    );
    return (await handle.jsonValue()) as number;
  };
  const now = () => page.evaluate(() => performance.now());

  const throttle = Number(process.env.PERF_CPU_THROTTLE ?? 1);
  if (throttle > 1 && browserName === "chromium") {
    await (await page.context().newCDPSession(page)).send(
      "Emulation.setCPUThrottlingRate",
      { rate: throttle },
    );
  }
  const cdp =
    process.env.PERF_CPU_PROFILE && browserName === "chromium"
      ? await page.context().newCDPSession(page)
      : undefined;
  if (cdp) {
    await cdp.send("Profiler.enable");
    await cdp.send("Profiler.setSamplingInterval", { interval: 200 });
  }
  const profiled = async <T,>(name: string, phase: () => Promise<T>) => {
    if (!cdp) return phase();
    await cdp.send("Profiler.start");
    const result = await phase();
    const { profile } = await cdp.send("Profiler.stop");
    mkdirSync("test-results-perf", { recursive: true });
    writeFileSync(
      `test-results-perf/${name}-${browserName}.cpuprofile`,
      JSON.stringify(profile),
    );
    return result;
  };

  // Start concurrent long runs across N background chats.
  const loadChats: { chatId: string; run: Run }[] = [];
  await Promise.all(
    Array.from({ length: loadStreams }, async (_, index) => {
      const chatId = await createChat(`Load ${index + 1}`);
      const run = await send(
        chatId,
        `[stream-load:${streamSeconds}] Load ${index + 1}`,
      );
      loadChats.push({ chatId, run });
    }),
  );
  await page.waitForTimeout(3_000);
  const loadStart = await now();

  // Phase 1: First visit of each seeded chat under load.
  const firstVisit: number[] = [];
  for (const target of history) firstVisit.push(await switchTo(target));

  // Phase 2: Type into the composer of a quiet chat while N background chats stream.
  const typingBtn = row(typingRun.sessionId);
  await typingBtn.scrollIntoViewIfNeeded();
  await typingBtn.click();
  const visiblePanel = page.locator(
    '.tab-panel[data-conversation][data-visible="true"]',
  );
  const composer = visiblePanel.getByRole("textbox", {
    name: /^(发送消息|回复话题)$/,
  });
  await expect(composer).toBeVisible();
  await composer.click();
  const typingStart = await now();
  await profiled("typing", async () => {
    await page.keyboard.type(typed, { delay: 30 });
    await page.waitForTimeout(250);
  });
  const typingEnd = await now();
  await expect(composer).toContainText(typed.slice(-20));

  // Phase 3: Switch between already-visited retained conversations under load.
  const switchStart = await now();
  const switchLatency: number[] = [];
  await profiled("switching", async () => {
    for (let index = 0; index < switches; index++) {
      switchLatency.push(await switchTo(history[index % history.length]));
    }
  });
  const switchEnd = await now();

  // Phase 4: Open one live streaming chat, let it stream, and scroll it.
  const liveTarget = loadChats[0];
  const liveBtn = row(liveTarget.run.sessionId);
  await liveBtn.scrollIntoViewIfNeeded();
  await liveBtn.click();
  await expect(
    visiblePanel.locator(`[data-run-id="${liveTarget.run.id}"]`),
  ).toBeVisible({ timeout: 15_000 });
  const liveStart = await now();
  await profiled("live-scroll", async () => {
    const scroller = visiblePanel.locator(".chat-scroll").first();
    const box = await scroller.boundingBox();
    if (box) {
      await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2);
    }
    for (let step = 0; step < 8; step++) {
      await page.mouse.wheel(0, step % 2 === 0 ? -420 : 420);
      await page.waitForTimeout(180);
    }
    await page.waitForTimeout(2_500);
  });
  const liveEnd = await now();

  const runs = await Promise.all(
    loadChats.map(async ({ run }) => {
      const data = (await (
        await page.request.get(`/api/sessions/${run.sessionId}/runs`)
      ).json()) as { runs: Run[] };
      return data.runs.find((item) => item.id === run.id)?.status;
    }),
  );
  expect(runs.every((status) => status === "running")).toBe(true);

  const result = {
    browser: browserName,
    loadStreams,
    throttle,
    typing: await summarize(page, { start: typingStart, end: typingEnd }),
    switching: {
      firstVisit: stats(firstVisit),
      revisit: stats(switchLatency),
      samples: switchLatency.map(Math.round),
      ...(await summarize(page, { start: switchStart, end: switchEnd })),
    },
    liveScroll: await summarize(page, { start: liveStart, end: liveEnd }),
    underLoad: await summarize(page, { start: loadStart, end: liveEnd }),
  };
  const line = JSON.stringify(result);
  console.log(`PERF_RESULT ${line}`);
  const outPath =
    process.env.PERF_OUT || `test-results-perf/result-${browserName}.json`;
  mkdirSync(dirname(outPath), { recursive: true });
  writeFileSync(outPath, `${line}\n`);
});
