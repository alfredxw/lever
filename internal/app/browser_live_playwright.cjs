// Live browser screencast and remote control bridge for Playwright-managed
// sessions (both Chrome extension and standalone persistent modes).
//
// Connects to an already-bound Playwright browser server registered in
// ServerRegistry, shares the existing browser connection without taking a
// second debugger lock, streams JPEG frames over NDJSON stdout, and executes
// pointer, wheel, text/IME, keyboard, navigation, and tab actions from stdin.
// On exit it stops screencasting and disconnects without closing the browser.
"use strict";

const readline = require("node:readline");

const pwLib = process.env.LEVER_PW_LIB || "";
const browserName = process.env.LEVER_PW_BROWSER || "chromium";
const endpoint = process.env.LEVER_PW_ENDPOINT || "";
const sessionName = process.env.LEVER_PW_SESSION || "";
const initialTabId = process.env.LEVER_PW_TAB_ID || "";

let maxWidth = clampInt(process.env.LEVER_PW_MAX_WIDTH, 1280, 320, 1920);
let maxHeight = clampInt(process.env.LEVER_PW_MAX_HEIGHT, 800, 320, 1440);
let jpegQuality = clampInt(process.env.LEVER_PW_QUALITY, 72, 25, 95);

function clampInt(raw, fallback, min, max) {
  const n = Number.parseInt(String(raw ?? ""), 10);
  if (!Number.isFinite(n)) return fallback;
  return Math.max(min, Math.min(max, n));
}

function emit(obj) {
  try {
    process.stdout.write(JSON.stringify(obj) + "\n");
  } catch {
    // Broken pipe means host closed the bridge.
  }
}

function normalizeNavURL(raw) {
  const trimmed = String(raw || "").trim();
  if (!trimmed) return null;
  let candidate = trimmed;
  if (!/^[a-zA-Z][a-zA-Z0-9+.-]*:/.test(candidate)) {
    candidate = "https://" + candidate;
  }
  try {
    const parsed = new URL(candidate);
    if (parsed.protocol !== "http:" && parsed.protocol !== "https:") {
      return null;
    }
    return parsed.toString();
  } catch {
    return null;
  }
}

async function main() {
  if (!pwLib || !endpoint) {
    emit({ type: "error", code: "bridge_config", message: "Missing Playwright endpoint configuration" });
    process.exit(2);
  }

  let pw;
  try {
    pw = require(pwLib);
  } catch (err) {
    emit({ type: "error", code: "playwright_load", message: String(err && err.message || err) });
    process.exit(1);
  }

  const browserType = pw[browserName];
  if (!browserType || typeof browserType.connect !== "function") {
    emit({ type: "error", code: "playwright_browser", message: `Unsupported Playwright browser: ${browserName}` });
    process.exit(1);
  }

  let browser;
  try {
    browser = await browserType.connect(endpoint, { timeout: 15000 });
  } catch (err) {
    emit({ type: "error", code: "connect_failed", message: String(err && err.message || err) });
    process.exit(1);
  }

  let closing = false;
  let seq = 0;
  let inFlight = false;
  let inFlightTimer = null;
  let pendingFrame = null;
  let firstFrameSent = false;
  let initialFrameTimer = null;
  let activePage = null;
  let activeCdp = null;
  let screencastMode = "none"; // "native" | "cdp" | "none"
  let viewport = { width: maxWidth, height: maxHeight };

  const pageIds = new Map();
  const idToPage = new Map();
  let nextTabNum = 1;

  function ensurePageId(page) {
    let id = pageIds.get(page);
    if (!id) {
      id = "t" + nextTabNum++;
      pageIds.set(page, id);
      idToPage.set(id, page);
    }
    return id;
  }

  function removePageId(page) {
    const id = pageIds.get(page);
    if (id) {
      pageIds.delete(page);
      idToPage.delete(id);
    }
  }

  let context = browser.contexts()[0];
  if (!context) {
    try {
      context = await browser.newContext();
    } catch (err) {
      emit({ type: "error", code: "no_context", message: String(err && err.message || err) });
      process.exit(1);
    }
  }

  let tabsPushTimer = null;
  function scheduleTabsPush() {
    if (closing || tabsPushTimer) return;
    tabsPushTimer = setTimeout(() => {
      tabsPushTimer = null;
      void pushTabs();
    }, 80);
  }

  async function snapshotTabs() {
    const pages = context.pages().filter((p) => !p.isClosed());
    const out = [];
    for (const p of pages) {
      const id = ensurePageId(p);
      let title = "";
      let url = "";
      try {
        url = p.url() || "";
      } catch {}
      try {
        title = await Promise.race([
          p.title(),
          new Promise((r) => setTimeout(() => r(""), 400)),
        ]);
      } catch {}
      out.push({
        id,
        title: title || url || "Untitled",
        url,
        active: p === activePage,
      });
    }
    return out;
  }

  async function pushTabs() {
    if (closing) return;
    const tabs = await snapshotTabs();
    emit({
      type: "tabs",
      tabs,
      activeTabId: activePage ? pageIds.get(activePage) || "" : "",
    });
  }

  function sendFrameNow(frame) {
    inFlight = true;
    clearTimeout(inFlightTimer);
    inFlightTimer = setTimeout(() => {
      inFlight = false;
      if (pendingFrame) {
        const next = pendingFrame;
        pendingFrame = null;
        sendFrameNow(next);
      }
    }, 2500);
    firstFrameSent = true;
    seq += 1;
    viewport = { width: frame.width, height: frame.height };
    emit({
      type: "frame",
      seq,
      width: frame.width,
      height: frame.height,
      data: frame.data,
    });
  }

  function enqueueFrame(bufOrBase64, vw, vh) {
    if (closing) return;
    const data = Buffer.isBuffer(bufOrBase64)
      ? bufOrBase64.toString("base64")
      : String(bufOrBase64 || "");
    if (!data) return;
    const width = Math.max(1, Math.round(Number(vw) || viewport.width || maxWidth));
    const height = Math.max(1, Math.round(Number(vh) || viewport.height || maxHeight));
    const frame = { data, width, height };
    if (inFlight) {
      pendingFrame = frame;
      return;
    }
    sendFrameNow(frame);
  }

  async function readViewport(page) {
    try {
      const vs = page.viewportSize();
      if (vs && vs.width > 0 && vs.height > 0) {
        return { width: vs.width, height: vs.height };
      }
      const dims = await Promise.race([
        page.evaluate(() => ({ width: window.innerWidth, height: window.innerHeight })),
        new Promise((r) => setTimeout(() => r(null), 500)),
      ]);
      if (dims && dims.width > 0 && dims.height > 0) {
        return dims;
      }
    } catch {}
    return { width: maxWidth, height: maxHeight };
  }

  async function stopScreencast() {
    clearTimeout(initialFrameTimer);
    initialFrameTimer = null;
    if (screencastMode === "native" && activePage && !activePage.isClosed()) {
      await activePage.screencast?.stop?.().catch(() => {});
    }
    if (screencastMode === "cdp" && activeCdp) {
      await activeCdp.send("Page.stopScreencast").catch(() => {});
      await activeCdp.detach().catch(() => {});
    }
    activeCdp = null;
    screencastMode = "none";
  }

  async function captureFallbackFrame(page) {
    if (closing || !page || page.isClosed() || page !== activePage) return;
    try {
      const dims = await readViewport(page);
      const buf = await page.screenshot({ type: "jpeg", quality: jpegQuality, timeout: 4000 });
      if (page === activePage && !closing) {
        enqueueFrame(buf, dims.width, dims.height);
      }
    } catch {}
  }

  async function startScreencast(page) {
    await stopScreencast();
    if (closing || !page || page.isClosed()) return;
    firstFrameSent = false;
    viewport = await readViewport(page);

    if (page.screencast && typeof page.screencast.start === "function") {
      try {
        await page.screencast.start({
          onFrame: ({ data, viewportWidth, viewportHeight }) => {
            if (page !== activePage || closing) return;
            enqueueFrame(data, viewportWidth || viewport.width, viewportHeight || viewport.height);
          },
          size: { width: maxWidth, height: maxHeight },
          quality: jpegQuality,
        });
        screencastMode = "native";
      } catch {
        screencastMode = "none";
      }
    }

    if (screencastMode === "none") {
      try {
        const cdp = await context.newCDPSession(page);
        activeCdp = cdp;
        cdp.on("Page.screencastFrame", async (ev) => {
          cdp.send("Page.screencastFrameAck", { sessionId: ev.sessionId }).catch(() => {});
          if (page !== activePage || closing) return;
          const meta = ev.metadata || {};
          enqueueFrame(ev.data, meta.deviceWidth || viewport.width, meta.deviceHeight || viewport.height);
        });
        await cdp.send("Page.startScreencast", {
          format: "jpeg",
          quality: jpegQuality,
          maxWidth,
          maxHeight,
          everyNthFrame: 1,
        });
        screencastMode = "cdp";
      } catch (err) {
        activeCdp = null;
        screencastMode = "none";
        emit({ type: "error", code: "screencast_failed", message: String(err && err.message || err) });
      }
    }

    // Static pages may not emit an immediate screencast frame until a repaint;
    // push one JPEG snapshot if none arrives quickly.
    initialFrameTimer = setTimeout(() => {
      if (!firstFrameSent && page === activePage && !closing) {
        void captureFallbackFrame(page);
      }
    }, 550);
  }

  function wirePageEvents(page) {
    ensurePageId(page);
    page.on("framenavigated", (frame) => {
      if (frame === page.mainFrame()) scheduleTabsPush();
    });
    page.on("load", () => scheduleTabsPush());
    page.on("close", () => {
      const wasActive = page === activePage;
      removePageId(page);
      if (wasActive && !closing) {
        const remaining = context.pages().filter((p) => !p.isClosed());
        if (remaining.length > 0) {
          void switchActivePage(remaining[remaining.length - 1], false);
        } else {
          activePage = null;
          void stopScreencast();
          scheduleTabsPush();
        }
      } else {
        scheduleTabsPush();
      }
    });
  }

  async function switchActivePage(page, bringFront = true) {
    if (closing || !page || page.isClosed()) return;
    const changed = page !== activePage;
    activePage = page;
    ensurePageId(page);
    if (bringFront) {
      await page.bringToFront().catch(() => {});
    }
    if (changed || screencastMode === "none") {
      await startScreencast(page);
    }
    await pushTabs();
  }

  context.on("page", (page) => {
    wirePageEvents(page);
    if (!activePage || activePage.isClosed()) {
      void switchActivePage(page, false);
    } else {
      scheduleTabsPush();
    }
  });

  browser.on("disconnected", () => {
    if (closing) return;
    closing = true;
    emit({ type: "closed", reason: "browser_disconnected" });
    process.exit(0);
  });

  let existingPages = context.pages().filter((p) => !p.isClosed());
  for (const p of existingPages) wirePageEvents(p);
  if (existingPages.length === 0) {
    try {
      const created = await context.newPage();
      wirePageEvents(created);
      existingPages = [created];
    } catch {}
  }

  let initial = null;
  if (initialTabId && idToPage.has(initialTabId)) {
    initial = idToPage.get(initialTabId);
  }
  if (!initial && existingPages.length > 0) {
    // Prefer the most recent non-blank page when attaching to an active session.
    const nonBlank = existingPages.filter((p) => {
      try {
        const u = p.url();
        return u && u !== "about:blank";
      } catch {
        return false;
      }
    });
    initial = nonBlank.length > 0 ? nonBlank[nonBlank.length - 1] : existingPages[existingPages.length - 1];
  }

  activePage = initial;
  const initialTabs = await snapshotTabs();
  if (activePage) {
    viewport = await readViewport(activePage);
  }
  emit({
    type: "ready",
    backend: "playwright",
    sessionName,
    tabs: initialTabs,
    activeTabId: activePage ? pageIds.get(activePage) || "" : "",
    viewport,
  });

  if (activePage) {
    await startScreencast(activePage);
  }

  let cmdChain = Promise.resolve();
  async function handleCommand(msg) {
    if (!msg || typeof msg !== "object") return;
    switch (msg.type) {
      case "ack": {
        inFlight = false;
        clearTimeout(inFlightTimer);
        if (pendingFrame) {
          const next = pendingFrame;
          pendingFrame = null;
          sendFrameNow(next);
        }
        return;
      }
      case "close": {
        await shutdown();
        return;
      }
      case "quality": {
        maxWidth = clampInt(msg.maxWidth, maxWidth, 320, 1920);
        maxHeight = clampInt(msg.maxHeight, maxHeight, 320, 1440);
        jpegQuality = clampInt(msg.jpegQuality, jpegQuality, 25, 95);
        if (activePage && !activePage.isClosed()) {
          await startScreencast(activePage);
        }
        return;
      }
      case "tab": {
        const action = msg.action || "";
        if (action === "select" && msg.tabId) {
          const target = idToPage.get(String(msg.tabId));
          if (target && !target.isClosed()) {
            await switchActivePage(target, true);
          }
          return;
        }
        if (action === "new") {
          const page = await context.newPage();
          wirePageEvents(page);
          await switchActivePage(page, true);
          const targetURL = normalizeNavURL(msg.url);
          if (targetURL) {
            await page.goto(targetURL, { waitUntil: "domcontentloaded", timeout: 30000 }).catch(() => {});
            scheduleTabsPush();
          }
          return;
        }
        if (action === "close" && msg.tabId) {
          const target = idToPage.get(String(msg.tabId));
          if (target && !target.isClosed()) {
            await target.close().catch(() => {});
          }
          return;
        }
        return;
      }
      case "screenshot": {
        const reqId = String(msg.id || "");
        if (!activePage || activePage.isClosed()) {
          emit({ type: "screenshot", id: reqId, error: "No active page" });
          return;
        }
        try {
          const buf = await activePage.screenshot({ type: "png", timeout: 10000 });
          let title = "";
          let url = "";
          try { url = activePage.url() || ""; } catch {}
          try { title = await activePage.title(); } catch {}
          emit({
            type: "screenshot",
            id: reqId,
            data: buf.toString("base64"),
            url,
            title,
          });
        } catch (err) {
          emit({ type: "screenshot", id: reqId, error: String(err && err.message || err) });
        }
        return;
      }
    }

    const page = activePage;
    if (!page || page.isClosed()) return;

    switch (msg.type) {
      case "mouse": {
        const x = Number(msg.x);
        const y = Number(msg.y);
        if (!Number.isFinite(x) || !Number.isFinite(y)) return;
        const button = msg.button === "right" || msg.button === "middle" ? msg.button : "left";
        const clickCount = clampInt(msg.clickCount, 1, 1, 3);
        switch (msg.action) {
          case "click":
            await page.mouse.click(x, y, { button, clickCount });
            break;
          case "dblclick":
            await page.mouse.dblclick(x, y, { button });
            break;
          case "down":
            await page.mouse.move(x, y);
            await page.mouse.down({ button, clickCount });
            break;
          case "up":
            await page.mouse.move(x, y);
            await page.mouse.up({ button, clickCount });
            break;
          case "move":
            await page.mouse.move(x, y);
            break;
        }
        break;
      }
      case "wheel": {
        const x = Number(msg.x);
        const y = Number(msg.y);
        const dx = Number(msg.deltaX) || 0;
        const dy = Number(msg.deltaY) || 0;
        if (Number.isFinite(x) && Number.isFinite(y)) {
          await page.mouse.move(x, y).catch(() => {});
        }
        await page.mouse.wheel(dx, dy);
        break;
      }
      case "insertText": {
        const text = String(msg.text ?? "");
        if (text) {
          await page.keyboard.insertText(text);
        }
        break;
      }
      case "key": {
        const key = String(msg.key || "");
        if (!key) return;
        const mods = Array.isArray(msg.modifiers)
          ? msg.modifiers.filter((m) => m === "Alt" || m === "Control" || m === "Meta" || m === "Shift")
          : [];
        if (msg.action === "down") {
          await page.keyboard.down(key);
        } else if (msg.action === "up") {
          await page.keyboard.up(key);
        } else if (mods.length > 0) {
          for (const m of mods) await page.keyboard.down(m);
          try {
            await page.keyboard.press(key);
          } finally {
            for (const m of mods.slice().reverse()) await page.keyboard.up(m).catch(() => {});
          }
        } else {
          await page.keyboard.press(key);
        }
        break;
      }
      case "nav": {
        switch (msg.action) {
          case "goto": {
            const targetURL = normalizeNavURL(msg.url);
            if (!targetURL) {
              emit({ type: "error", code: "invalid_url", message: "Only http(s) URLs are allowed" });
              return;
            }
            await page.goto(targetURL, { waitUntil: "domcontentloaded", timeout: 30000 }).catch((err) => {
              emit({ type: "error", code: "nav_failed", message: String(err && err.message || err) });
            });
            scheduleTabsPush();
            break;
          }
          case "back":
            await page.goBack({ timeout: 15000 }).catch(() => {});
            scheduleTabsPush();
            break;
          case "forward":
            await page.goForward({ timeout: 15000 }).catch(() => {});
            scheduleTabsPush();
            break;
          case "reload":
            await page.reload({ timeout: 20000 }).catch(() => {});
            scheduleTabsPush();
            break;
        }
        break;
      }
    }
  }

  async function shutdown() {
    if (closing) return;
    closing = true;
    clearTimeout(inFlightTimer);
    clearTimeout(tabsPushTimer);
    await stopScreencast();
    // Exit without calling browser.close() so the Playwright daemon, Chrome
    // tab group, and any active agent session remain completely intact.
    process.exit(0);
  }

  process.on("SIGTERM", () => { void shutdown(); });
  process.on("SIGINT", () => { void shutdown(); });

  const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });
  rl.on("line", (line) => {
    const trimmed = line.trim();
    if (!trimmed) return;
    let msg;
    try {
      msg = JSON.parse(trimmed);
    } catch {
      return;
    }
    if (msg.type === "ack" || msg.type === "close") {
      void handleCommand(msg).catch(() => {});
      return;
    }
    cmdChain = cmdChain
      .then(() => handleCommand(msg))
      .catch((err) => {
        emit({ type: "error", code: "command_failed", message: String(err && err.message || err) });
      });
  });
  rl.on("close", () => {
    void shutdown();
  });
}

main().catch((err) => {
  emit({ type: "error", code: "bridge_fatal", message: String(err && err.message || err) });
  process.exit(1);
});
