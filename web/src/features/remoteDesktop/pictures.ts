import { pictureInterval, type Quality } from "../../../../desktop/src/shared/desktopQuality.ts";
import { desktopTiming } from "../../../../desktop/src/shared/desktopRTC.ts";
import { rates, type LinkStats } from "./diagnostics.ts";
import type { Ready } from "./session.ts";

// The binary prefix echoes the pull sequence. Late decodes from a previous
// monitor or from before a pause must never turn input back on.
export function pictureReceiver(
  canvas: HTMLCanvasElement,
  quality: () => Quality,
  pull: (serial: number, base: number) => void,
  painted: (ready: Ready) => void,
  failed: () => void,
) {
  let serial = 0;
  let displayed = 0;
  let pending: number | undefined;
  let captured = 0;
  let timeout: ReturnType<typeof setTimeout> | undefined;
  let monitor: Ready | undefined;
  let bytes = 0,
    count = 0;
  const sample = () => ({
    id: "jpeg",
    timestamp: performance.now(),
    bytesReceived: bytes,
    framesDecoded: count,
  });
  let previous = sample();
  function reset() {
    clearTimeout(timeout);
    pending = undefined;
    displayed = 0;
    monitor = undefined;
  }
  function request() {
    if (!monitor) return;
    pending = performance.now();
    pull(++serial, displayed);
    // A dropped grab or a suspended WebView must not strand the pull loop.
    timeout = setTimeout(request, desktopTiming.pictureRetry);
  }
  async function decode(data: ArrayBuffer) {
    if (!monitor || pending === undefined || data.byteLength < 4) return;
    const n = new DataView(data).getUint32(0);
    if (n !== serial) return;
    if (data.byteLength === 4 && !displayed) return;
    const bitmap =
      data.byteLength === 4
        ? undefined
        : await createImageBitmap(new Blob([new Uint8Array(data, 4)], { type: "image/jpeg" }));
    try {
      if (!monitor || pending === undefined || n !== serial) return;
      const now = performance.now();
      const age = now - pending;
      clearTimeout(timeout);
      pending = undefined;
      bytes += data.byteLength;
      if (age < desktopTiming.pictureFresh) {
        captured = now - age;
        if (bitmap) {
          if (canvas.width !== bitmap.width) canvas.width = bitmap.width;
          if (canvas.height !== bitmap.height) canvas.height = bitmap.height;
          canvas.getContext("2d", { alpha: false })!.drawImage(bitmap, 0, 0);
          canvas.hidden = false;
          count++;
        }
        displayed = n;
        painted(monitor);
      }
      timeout = setTimeout(request, Math.max(0, pictureInterval(quality(), data.byteLength) - age));
    } finally {
      bitmap?.close();
    }
  }
  return {
    start(state: Ready) {
      reset();
      previous = sample();
      monitor = state;
      request();
    },
    reset,
    receive(data: ArrayBuffer) {
      const request = serial;
      void decode(data).catch(() => {
        if (monitor && request === serial) failed();
      });
    },
    current() {
      return displayed && performance.now() - captured < desktopTiming.pictureFresh ? displayed : 0;
    },
    stats(ms: number): LinkStats {
      const current = sample();
      const delta = rates(current, previous);
      previous = current;
      return { ...delta, ms, route: "pictures", codec: "JPEG", width: canvas.width, height: canvas.height };
    },
  };
}
