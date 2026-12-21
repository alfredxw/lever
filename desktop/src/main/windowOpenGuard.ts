const ALLOWED_DISPOSITIONS = new Set([
  "default",
  "foreground-tab",
  "background-tab",
  "new-window",
]);

export interface WindowOpenGuardOptions {
  maxOpens?: number;
  windowMs?: number;
  now?: () => number;
}

/**
 * Guards `setWindowOpenHandler` against hidden-window pop-unders and rapid
 * script-driven tab spam while preserving normal user clicks and OAuth flows.
 */
export function createWindowOpenGuard(opts: WindowOpenGuardOptions = {}) {
  const maxOpens = opts.maxOpens ?? 15;
  const windowMs = opts.windowMs ?? 5_000;
  const now = opts.now ?? (() => Date.now());
  const timestamps: number[] = [];

  return function allowExternalWindowOpen(details: {
    disposition?: string;
    windowVisible: boolean;
  }): boolean {
    if (!details.windowVisible) return false;
    if (
      details.disposition &&
      !ALLOWED_DISPOSITIONS.has(details.disposition)
    ) {
      return false;
    }
    const current = now();
    while (timestamps.length > 0 && current - timestamps[0]! >= windowMs) {
      timestamps.shift();
    }
    if (timestamps.length >= maxOpens) {
      return false;
    }
    timestamps.push(current);
    return true;
  };
}
