// Live browser screencast and remote control bridge for Ego Lite
// (`ego-browser nodejs <script>`).
//
// Operates inside the conversation's dedicated Task Space (`LEVER_EGO_SPACE`),
// streams JPEG frames via CDP `Page.startScreencast` with automatic fallback
// to throttled `page.screenshot()` polling, and dispatches pointer, wheel,
// text/IME, keyboard, navigation, and tab actions over NDJSON stdin/stdout.
// On exit it stops screencasting without finishing or closing the Task Space.
"use strict";

const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");
const readline = require("node:readline");

const spaceName = process.env.LEVER_EGO_SPACE || "lever-remote";
const initialTabId = process.env.LEVER_EGO_TAB_ID || "";

let maxWidth = clampInt(process.env.LEVER_EGO_MAX_WIDTH, 1280, 320, 1920);
let maxHeight = clampInt(process.env.LEVER_EGO_MAX_HEIGHT, 800, 320, 1440);
let jpegQuality = clampInt(process.env.LEVER_EGO_QUALITY, 72, 25, 95);

function clampInt(raw, fallback, min, max) {
  const n = Number.parseInt(String(raw ?? ""), 10);
  if (!Number.isFinite(n)) return fallback;
  return Math.max(min, Math.min(max, n));
}

function emit(obj) {
  try {
    process.stdout.write(JSON.stringify(obj) + "\n");
  } catch {}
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
    if (parsed.protocol !== "http:" && parsed.protocol !== "https:") return null;
    return parsed.toString();
  } catch {
    return null;
  }
}

async function main() {
  if (typeof taskSpace !== "function") {
    emit({ type: "error", code: "ego_runtime", message: "ego-browser runtime globals unavailable" });
    process.exit(2);
  }

  let task;
  try {
    task = await taskSpace(spaceName);
  } catch (err) {
    emit({ type: "error", code: "ego_connect_failed", message: String(err && err.message || err) });
    process.exit(1);
  }

  let closing = false;
  let seq = 0;
  let inFlight = false;
  let inFlightTimer = null;
  let pendingFrame = null;
  let pollTimer = null;
  let viewport = { width: maxWidth, height: maxHeight };
  let tabLabels = ["p1"];
  let activeLabel = initialTabId && tabLabels.includes(initialTabId) ? initialTabId : "p1";
  let activePage = null;

  const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), "lever-ego-live-"));

  function cleanupTmp() {
    try { fs.rmSync(tmpDir, { recursive: true, force: true }); } catch {}
  }

  async function resolvePage(label) {
    return await task.page(label);
  }

  async function readViewport(page) {
    try {
      const dims = await page.evaluate(() => ({
        width: window.innerWidth || 1280,
        height: window.innerHeight || 800,
      }));
      if (dims && dims.width > 0 && dims.height > 0) return dims;
    } catch {}
    return { width: maxWidth, height: maxHeight };
  }

  async function snapshotTabs() {
    const out = [];
    for (const label of tabLabels) {
      let url = "";
      let title = "";
      try {
        const p = label === activeLabel && activePage ? activePage : await resolvePage(label);
        if (typeof p.url === "function") url = (await p.url()) || "";
        if (typeof p.title === "function") title = (await p.title()) || "";
      } catch {}
      out.push({
        id: label,
        title: title || url || label,
        url,
        active: label === activeLabel,
      });
    }
    return out;
  }

  async function pushTabs() {
    if (closing) return;
    emit({ type: "tabs", tabs: await snapshotTabs(), activeTabId: activeLabel });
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
    seq += 1;
    viewport = { width: frame.width, height: frame.height };
    emit({ type: "frame", seq, width: frame.width, height: frame.height, data: frame.data });
  }

  function enqueueFrame(base64, vw, vh) {
    if (closing || !base64) return;
    const frame = {
      data: base64,
      width: Math.max(1, Math.round(Number(vw) || viewport.width || maxWidth)),
      height: Math.max(1, Math.round(Number(vh) || viewport.height || maxHeight)),
    };
    if (inFlight) {
      pendingFrame = frame;
      return;
    }
    sendFrameNow(frame);
  }

  async function captureJpegFrame(page) {
    if (closing || !page) return;
    try {
      const dims = await readViewport(page);
      if (typeof page.cdp === "function") {
        const res = await page.cdp("Page.captureScreenshot", {
          format: "jpeg",
          quality: jpegQuality,
        });
        if (res && res.data) {
          enqueueFrame(res.data, dims.width, dims.height);
          return;
        }
      }
      const shotPath = path.join(tmpDir, "frame.jpg");
      await page.screenshot({ path: shotPath, type: "jpeg", quality: jpegQuality });
      const buf = fs.readFileSync(shotPath);
      enqueueFrame(buf.toString("base64"), dims.width, dims.height);
    } catch (err) {
      const msg = String(err && err.message || err);
      if (msg.includes("EGO_TASK_SPACE_USER_IN_CONTROL")) {
        emit({
          type: "error",
          code: "ego_user_in_control",
          message: "你在 Mac 上的 Ego Lite 窗口正在接管该空间，请先在 Mac 交还控制权。",
        });
      }
    }
  }

  function startPolling() {
    if (pollTimer) clearInterval(pollTimer);
    pollTimer = setInterval(() => {
      if (closing || !activePage || inFlight) return;
      void captureJpegFrame(activePage);
    }, 450);
  }

  activePage = await resolvePage(activeLabel);
  viewport = await readViewport(activePage);
  emit({
    type: "ready",
    backend: "ego-lite",
    sessionName: spaceName,
    tabs: await snapshotTabs(),
    activeTabId: activeLabel,
    viewport,
  });
  await captureJpegFrame(activePage);
  startPolling();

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
        return;
      }
      case "tab": {
        if (msg.action === "select" && msg.tabId) {
          const target = String(msg.tabId);
          if (!tabLabels.includes(target)) tabLabels.push(target);
          activeLabel = target;
          activePage = await resolvePage(activeLabel);
          await pushTabs();
          await captureJpegFrame(activePage);
          return;
        }
        if (msg.action === "new") {
          const nextLabel = "p" + (tabLabels.length + 1);
          tabLabels.push(nextLabel);
          activeLabel = nextLabel;
          activePage = typeof task.newPage === "function"
            ? await task.newPage(nextLabel)
            : await resolvePage(nextLabel);
          const targetURL = normalizeNavURL(msg.url);
          if (targetURL) {
            await activePage.goto(targetURL).catch(() => {});
          }
          await pushTabs();
          await captureJpegFrame(activePage);
          return;
        }
        return;
      }
      case "screenshot": {
        const reqId = String(msg.id || "");
        try {
          const shotPath = path.join(tmpDir, "shot-" + Date.now() + ".png");
          await activePage.screenshot({ path: shotPath });
          const buf = fs.readFileSync(shotPath);
          try { fs.unlinkSync(shotPath); } catch {}
          const url = typeof activePage.url === "function" ? await activePage.url() : "";
          const title = typeof activePage.title === "function" ? await activePage.title() : "";
          emit({ type: "screenshot", id: reqId, data: buf.toString("base64"), url, title });
        } catch (err) {
          emit({ type: "screenshot", id: reqId, error: String(err && err.message || err) });
        }
        return;
      }
    }

    if (!activePage) return;
    switch (msg.type) {
      case "mouse": {
        const x = Number(msg.x);
        const y = Number(msg.y);
        if (!Number.isFinite(x) || !Number.isFinite(y)) return;
        const button = msg.button === "right" || msg.button === "middle" ? msg.button : "left";
        const clickCount = clampInt(msg.clickCount, 1, 1, 3);
        if (msg.action === "click") {
          if (activePage.mouse && typeof activePage.mouse.click === "function") {
            await activePage.mouse.click(x, y, { button, clickCount });
          } else {
            await activePage.cdp("Input.dispatchMouseEvent", { type: "mousePressed", x, y, button, clickCount });
            await activePage.cdp("Input.dispatchMouseEvent", { type: "mouseReleased", x, y, button, clickCount });
          }
        } else if (msg.action === "dblclick") {
          await activePage.cdp("Input.dispatchMouseEvent", { type: "mousePressed", x, y, button, clickCount: 2 });
          await activePage.cdp("Input.dispatchMouseEvent", { type: "mouseReleased", x, y, button, clickCount: 2 });
        } else if (msg.action === "down") {
          await activePage.cdp("Input.dispatchMouseEvent", { type: "mousePressed", x, y, button, clickCount });
        } else if (msg.action === "up") {
          await activePage.cdp("Input.dispatchMouseEvent", { type: "mouseReleased", x, y, button, clickCount });
        } else if (msg.action === "move") {
          await activePage.cdp("Input.dispatchMouseEvent", { type: "mouseMoved", x, y });
        }
        await captureJpegFrame(activePage);
        break;
      }
      case "wheel": {
        const x = Number(msg.x) || 0;
        const y = Number(msg.y) || 0;
        const deltaX = Number(msg.deltaX) || 0;
        const deltaY = Number(msg.deltaY) || 0;
        await activePage.cdp("Input.dispatchMouseEvent", { type: "mouseWheel", x, y, deltaX, deltaY });
        await captureJpegFrame(activePage);
        break;
      }
      case "insertText": {
        const text = String(msg.text ?? "");
        if (text) {
          await activePage.cdp("Input.insertText", { text });
          await captureJpegFrame(activePage);
        }
        break;
      }
      case "key": {
        const key = String(msg.key || "");
        if (!key) return;
        if (typeof activePage.press === "function" && (!msg.action || msg.action === "press")) {
          await activePage.press(key);
        } else {
          await activePage.cdp("Input.dispatchKeyEvent", {
            type: msg.action === "up" ? "keyUp" : "keyDown",
            key,
          });
        }
        await captureJpegFrame(activePage);
        break;
      }
      case "nav": {
        if (msg.action === "goto") {
          const targetURL = normalizeNavURL(msg.url);
          if (!targetURL) {
            emit({ type: "error", code: "invalid_url", message: "Only http(s) URLs are allowed" });
            return;
          }
          await activePage.goto(targetURL).catch((err) => {
            emit({ type: "error", code: "nav_failed", message: String(err && err.message || err) });
          });
        } else if (msg.action === "back") {
          await activePage.cdp("Runtime.evaluate", { expression: "history.back()" }).catch(() => {});
        } else if (msg.action === "forward") {
          await activePage.cdp("Runtime.evaluate", { expression: "history.forward()" }).catch(() => {});
        } else if (msg.action === "reload") {
          await activePage.cdp("Page.reload", {}).catch(() => {});
        }
        await pushTabs();
        await captureJpegFrame(activePage);
        break;
      }
    }
  }

  async function shutdown() {
    if (closing) return;
    closing = true;
    clearTimeout(inFlightTimer);
    if (pollTimer) clearInterval(pollTimer);
    cleanupTmp();
    process.exit(0);
  }

  process.on("SIGTERM", () => { void shutdown(); });
  process.on("SIGINT", () => { void shutdown(); });

  const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });
  rl.on("line", (line) => {
    const trimmed = line.trim();
    if (!trimmed) return;
    let msg;
    try { msg = JSON.parse(trimmed); } catch { return; }
    if (msg.type === "ack" || msg.type === "close") {
      void handleCommand(msg).catch(() => {});
      return;
    }
    cmdChain = cmdChain
      .then(() => handleCommand(msg))
      .catch((err) => emit({ type: "error", code: "command_failed", message: String(err && err.message || err) }));
  });
  rl.on("close", () => { void shutdown(); });
}

main().catch((err) => {
  emit({ type: "error", code: "bridge_fatal", message: String(err && err.message || err) });
  process.exit(1);
});
