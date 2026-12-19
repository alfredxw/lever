import type { Display, DesktopCapturerSource } from "electron";

export type VirtualDriver = {
  available: boolean;
  create(width: number, height: number): number;
  independent(id: number): boolean;
  release(id: number): void;
  setPrivacy(id: number, message: string): boolean;
  covered(id: number): boolean;
  moveFocused(id: number): boolean;
};

// The peer specifies an aspect ratio, never the host's pixel budget. A
// 720-point short edge keeps text readable at 2x on narrow phone screens.
export function virtualSize(width: number, height: number) {
  if (![width, height].every((n) => Number.isFinite(n) && n > 0 && n <= 32768)) return;
  const aspect = Math.max(width, height) / Math.min(width, height);
  const even = (n: number) => Math.round(n / 2) * 2;
  const short = Math.max(540, Math.min(720, even(1600 / aspect)));
  const long = Math.min(1600, even(short * aspect));
  return width > height ? { width: long, height: short } : { width: short, height: long };
}

type Monitor = Pick<Display, "id" | "bounds">;
type Source = Pick<DesktopCapturerSource, "id" | "display_id">;

// The display and the local covers have one lifetime. Discover the capture
// source before covering the host, then release both on return or disconnect.
export function virtualDisplay(
  driver: VirtualDriver,
  monitors: () => Monitor[],
  sources: () => Promise<Source[]>,
) {
  let id = 0;
  let closed = false;
  let registered: Monitor | undefined;
  let size: ReturnType<typeof virtualSize>;
  function target() {
    if (!id || !size || !driver.independent(id)) return;
    const monitor = monitors().find((d) => d.id >>> 0 === id);
    if (!monitor || monitor.bounds.width !== size.width || monitor.bounds.height !== size.height)
      return;
    if (registered && (registered.bounds.x !== monitor.bounds.x || registered.bounds.y !== monitor.bounds.y))
      return;
    return monitor;
  }
  function discard() {
    const old = id;
    id = 0;
    size = undefined;
    registered = undefined;
    if (old) driver.release(old);
  }
  function valid() {
    return !!registered && !!target() && driver.covered(id);
  }
  return {
    valid,
    get activeId() {
      return registered?.id;
    },
    activate(message: string) {
      if (closed || registered) return;
      const display = target();
      if (!display || !driver.setPrivacy(id, message) || !driver.covered(id)) {
        discard();
        return;
      }
      registered = { id: display.id, bounds: { ...display.bounds } };
      return display;
    },
    moveFocused() {
      return valid() && driver.moveFocused(id);
    },
    async open(width: number, height: number) {
      if (closed || id) return;
      const request = virtualSize(width, height);
      if (!request) return;
      id = driver.create(request.width, request.height);
      if (!id) return;
      size = request;
      // WindowServer, Electron's screen list and the capturer update separately.
      // Never substitute the main screen when one of them has not caught up.
      const deadline = Date.now() + 4000;
      while (size === request && Date.now() < deadline) {
        const monitor = target();
        if (monitor) {
          const list = await sources();
          if (size !== request) return;
          const source = list.find(
            (s) => s.display_id === String(monitor.id) || s.display_id === String(id),
          );
          if (source && target()) return source.id;
        }
        await new Promise((resolve) => setTimeout(resolve, 100));
      }
    },
    restore() {
      // A local Stop or a missing cover wins even between watchdog ticks.
      if (!valid()) return false;
      discard();
      return true;
    },
    cancel() {
      if (!registered) discard();
    },
    close() {
      closed = true;
      discard();
    },
  };
}
