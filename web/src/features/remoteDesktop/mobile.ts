import {
  desktopSession,
  videoRect,
  videoPoint,
  screenshot,
  type Point,
  surfaceSize,
} from "./session";

import { virtualScreen } from "../../../../desktop/src/shared/desktopRTC";
import { linkDetails } from "./diagnostics";
import { native, post } from "./mobileBridge";

let sequence = 0;
const requests = new Map<
  number,
  { resolve: (value: unknown) => void; reject: (reason: Error) => void }
>();
native.desktopReply = (id, result, error) => {
  const next = requests.get(id);
  requests.delete(id);
  if (error) next?.reject(new Error(error));
  else next?.resolve(result);
};
const signal = <T>(action: string, body: object, abort?: AbortSignal) =>
  new Promise<T>((resolve, reject) => {
    const id = ++sequence;
    requests.set(id, { resolve: (value) => resolve(value as T), reject });
    abort?.addEventListener(
      "abort",
      () => {
        requests.delete(id);
        reject(new Error("desktop_stopped"));
      },
      { once: true },
    );
    post({ type: "request", id, action, body });
  });

const video = document.querySelector("video")!;
const picture = document.querySelector("canvas")!;
let blocked = false;
let display = "";
const pad = document.querySelector<HTMLElement>("#pad")!;
const cursor = document.querySelector<HTMLElement>("#cursor")!;
let point: Point = { x: 0.5, y: 0.5 },
  enabled = false;
let active:
  | {
      id: number;
      pad: boolean;
      startX: number;
      startY: number;
      x: number;
      y: number;
      drag: boolean;
      moved: boolean;
    }
  | undefined;
let hold: ReturnType<typeof setTimeout> | undefined;
const stage = document.querySelector<HTMLElement>("#stage")!;
const touches = new Map<number, Point>();
let zoom = 1;
let pan: Point = { x: 0, y: 0 };
let pinch:
  | {
      distance: number;
      scale: number;
      anchor: Point;
      center: Point;
      zooming: boolean;
    }
  | undefined;

function transform() {
  const rect = stage.getBoundingClientRect();
  const size = surfaceSize(video, picture);
  const fit = Math.min(
    rect.width / size.width,
    rect.height / size.height,
  );
  if (!Number.isFinite(fit)) return;
  const limit = (v: number, size: number, viewport: number) => {
    const edge = Math.max(0, (size * fit * zoom - viewport) / 2);
    return Math.max(-edge, Math.min(edge, v));
  };
  pan.x = limit(pan.x, size.width, rect.width);
  pan.y = limit(pan.y, size.height, rect.height);
  picture.style.transform = video.style.transform = `translate3d(${pan.x}px,${pan.y}px,0) scale(${zoom})`;
}
function fitScreen() {
  zoom = 1;
  pan = { x: 0, y: 0 };
  transform();
  showCursor();
}
function showCursor(follow = false) {
  const bounds = stage.getBoundingClientRect();
  const rect = videoRect(video, picture);
  let x = rect.left - bounds.left + point.x * rect.width;
  let y = rect.top - bounds.top + point.y * rect.height;
  if (follow && zoom > 1) {
    const before = { ...pan };
    pan.x += Math.max(12, Math.min(bounds.width - 12, x)) - x;
    pan.y += Math.max(12, Math.min(bounds.height - 12, y)) - y;
    transform();
    x += pan.x - before.x;
    y += pan.y - before.y;
  }
  cursor.style.transform = `translate3d(${x}px,${y}px,0)`;
  cursor.hidden = !enabled || blocked || !surfaceSize(video, picture).width;
}
function cancelDrag() {
  clearTimeout(hold);
  if (active?.drag) session.button(point, 0, false);
  active = undefined;
}
function reset() {
  cancelDrag();
  touches.clear();
  pinch = undefined;
  session.reset();
}
function geometry() {
  const [a, b] = Array.from(touches.values());
  const bounds = stage.getBoundingClientRect();
  return {
    distance: Math.max(1, Math.hypot(a.x - b.x, a.y - b.y)),
    center: {
      x: (a.x + b.x - bounds.width) / 2 - bounds.left,
      y: (a.y + b.y - bounds.height) / 2 - bounds.top,
    },
  };
}
function down(e: PointerEvent) {
  if (blocked || touches.size >= 2) return;
  const target = e.currentTarget as HTMLElement;
  const touchpad = target === pad;
  target.setPointerCapture(e.pointerId);
  touches.set(e.pointerId, { x: e.clientX, y: e.clientY });
  if (touches.size === 2) {
    cancelDrag();
    const { distance, center } = geometry();
    pinch = {
      distance,
      scale: zoom,
      center,
      zooming: false,
      anchor: { x: (center.x - pan.x) / zoom, y: (center.y - pan.y) / zoom },
    };
    return;
  }
  if (!enabled) return;
  if (!touchpad) {
    const p = videoPoint(videoRect(video, picture), e.clientX, e.clientY);
    if (!p) return;
    point = p;
    showCursor();
  }
  active = {
    id: e.pointerId,
    pad: touchpad,
    startX: e.clientX,
    startY: e.clientY,
    x: e.clientX,
    y: e.clientY,
    drag: false,
    moved: false,
  };
  hold = setTimeout(() => {
    if (active && !active.moved) {
      active.drag = true;
      session.button(point, 0, true);
      post({ type: "drag" });
    }
  }, 350);
}
function move(e: PointerEvent) {
  const last = touches.get(e.pointerId);
  if (!last) return;
  touches.set(e.pointerId, { x: e.clientX, y: e.clientY });
  if (pinch && touches.size === 2) {
    const { distance, center } = geometry();
    const onStage = e.currentTarget === stage;
    if (onStage && Math.abs(distance - pinch.distance) > 8)
      pinch.zooming = true;
    if (onStage && (pinch.zooming || zoom > 1 || !enabled)) {
      zoom = Math.max(
        1,
        Math.min(5, (pinch.scale * distance) / pinch.distance),
      );
      pan = {
        x: center.x - pinch.anchor.x * zoom,
        y: center.y - pinch.anchor.y * zoom,
      };
      transform();
      showCursor();
    } else if (enabled) {
      session.wheel(
        (pinch.center.x - center.x) * 2,
        (pinch.center.y - center.y) * 2,
      );
    }
    pinch.center = center;
    return;
  }
  if (!enabled && zoom > 1) {
    pan.x += e.clientX - last.x;
    pan.y += e.clientY - last.y;
    transform();
    return;
  }
  if (!active || e.pointerId !== active.id) return;
  if (
    !active.moved &&
    Math.hypot(e.clientX - active.startX, e.clientY - active.startY) < 4
  )
    return;
  active.moved = true;
  clearTimeout(hold);
  if (active.pad) {
    const dx = e.clientX - active.x,
      dy = e.clientY - active.y;
    const size = surfaceSize(video, picture);
    const speed =
      (0.65 + Math.min(1.35, Math.hypot(dx, dy) / 10)) / pad.clientWidth / zoom;
    point = {
      x: Math.max(0, Math.min(1, point.x + dx * speed)),
      y: Math.max(
        0,
        Math.min(
          1,
          point.y + dy * speed * (size.width / size.height || 1),
        ),
      ),
    };
  } else {
    point = videoPoint(videoRect(video, picture), e.clientX, e.clientY, true) ?? point;
  }
  active.x = e.clientX;
  active.y = e.clientY;
  showCursor(active.pad);
  session.move(point);
}
function up(e: PointerEvent) {
  if (!touches.delete(e.pointerId)) return;
  pinch = undefined;
  if (!active || e.pointerId !== active.id) return;
  clearTimeout(hold);
  if (!active.moved && !active.drag) session.button(point, 0, true);
  if (!active.moved || active.drag) session.button(point, 0, false);
  active = undefined;
}

for (const area of [pad, stage] as HTMLElement[]) {
  area.onpointerdown = down;
  area.onpointermove = move;
  area.onpointerup = up;
  area.onpointercancel = reset;
  area.oncontextmenu = (e) => e.preventDefault();
}
async function openStream() {
  const url = new URL(await signal<string>("stream", {}));
  if (url.protocol !== "ws:" || url.hostname !== "127.0.0.1" || !url.port ||
      url.pathname !== "/desktop" || !url.searchParams.has("token"))
    throw new Error("desktop_network");
  return new WebSocket(url);
}
const session = desktopSession(video, picture, signal, openStream, {
  viewport: () => document.body.getBoundingClientRect(),
  notice: (reason) => {
    if (reason === "privacy") {
      enabled = false;
      document.body.classList.remove("control");
    }
    post({ type: "notice", reason });
  },
  ready: (state) => {
    document.body.classList.toggle("virtual", state.display === virtualScreen);
    post({ ...state, type: "ready" });
    if (state.display !== display) {
      display = state.display;
      fitScreen();
      return;
    }
    transform();
    showCursor();
  },
  recovering: (value) => {
    blocked = value;
    if (blocked) reset();
    showCursor();
    post({ type: "recovering", value });
  },
  stats: (link) => post({
    type: "stats",
    ...link,
    details: linkDetails(link),
    lossPercent: link.loss == null ? undefined : (link.loss * 100).toFixed(1),
  }),
  failed: (error) => post({ type: "error", error }),
});
let appPaused = false;
function syncVisibility() {
  session.pause(appPaused || document.hidden);
}
native.desktopAction = (action, value) => {
  switch (action) {
    case "control":
      reset();
      enabled = value === true;
      document.body.classList.toggle("control", enabled);
      session.control(enabled);
      showCursor();
      break;
    case "pause":
      reset();
      appPaused = value === true;
      syncVisibility();
      break;
    case "close":
      session.close();
      break;
    case "audio":
      video.muted = !value;
      void video.play().catch(() => {});
      break;
    case "quality":
      if (value === "high" || value === "low" || value === "balanced")
        session.setQuality(value);
      break;
    case "display":
      reset();
      session.select(String(value));
      break;
    case "privacy":
      reset();
      session.privacy(value === true);
      break;
    case "move-window":
      reset();
      session.moveWindow();
      break;
    case "pad":
      reset();
      document.body.classList.toggle("show-pad", value === true);
      fitScreen();
      break;
    case "shortcut":
      if (Array.isArray(value)) session.shortcut(value);
      break;
    case "right":
      session.button(point, 2, true);
      session.button(point, 2, false);
      break;
    case "text":
      if (typeof value === "string") session.text(value);
      break;
    case "shot":
      try {
        post({
          type: "shot",
          data: screenshot(video, picture).toDataURL("image/jpeg", 0.9).split(",")[1],
        });
      } catch {
        post({ type: "shotError" });
      }
      break;
    case "hint":
      pad.textContent = String(value);
      break;
  }
};
video.onresize = () => {
  if (picture.hidden && video.videoWidth) {
    transform();
    showCursor();
  }
};
new ResizeObserver(() => {
  transform();
  showCursor(true);
}).observe(stage);
window.onresize = fitScreen;
window.onpagehide = () => session.close();
window.onblur = reset;
document.onvisibilitychange = syncVisibility;
syncVisibility();
