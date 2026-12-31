import {
  createContext,
  useCallback,
  useContext,
  useLayoutEffect,
  useRef,
  type RefObject,
} from "react";
import type { Pane } from "./useWorkspaces";

const COLD_SWITCH_HOLD_MS = 120;

type Panel = { panelKey: string; owner: string };
type Target = Panel & { ready: boolean };
type ByPane<T> = Partial<Record<Pane, T>>;
type SwitchGateState = ByPane<{ heldPanelKey: string; targetPanelKey: string }>;
const panes = ["main", "side"] as const;

export const SwitchGateReadyContext = createContext<
  ((panelElement: HTMLElement) => () => void) | undefined
>(undefined);

/**
 * Signals to the atomic switch gate that a conversation panel has committed
 * its real content (and measured/pinned its timeline) in `useLayoutEffect`,
 * allowing the gate to hide the outgoing `holding` panel synchronously before
 * paint with zero `<App />` re-render.
 */
export function useConversationContentReady(
  ref: RefObject<HTMLElement | null>,
  ready: boolean,
) {
  const notify = useContext(SwitchGateReadyContext);
  useLayoutEffect(() => {
    if (!ready || !notify) return;
    const panelEl = ref.current?.closest<HTMLElement>(
      ".tab-panel[data-conversation]",
    );
    if (panelEl) return notify(panelEl);
  }, [notify, ready, ref]);
}

// Only consider the last actually displayed pair. During A → B → C, B may
// have committed one pane without ever appearing on screen.
export function resolveSwitchGateState({
  lastReadyByPane,
  targets,
  mountedKeys,
}: {
  lastReadyByPane: ByPane<Panel>;
  targets: ByPane<Target>;
  mountedKeys: ReadonlySet<string>;
}): SwitchGateState {
  const next: SwitchGateState = {};
  for (const pane of panes) {
    const previous = lastReadyByPane[pane];
    const target = targets[pane];
    if (
      !previous ||
      !target ||
      previous.panelKey === target.panelKey ||
      !mountedKeys.has(previous.panelKey)
    )
      continue;
    const other = pane === "main" ? "side" : "main";
    const sibling = targets[other];
    const oldSibling = lastReadyByPane[other];
    const changingSibling = sibling && sibling.panelKey !== oldSibling?.panelKey;
    const canCoverSibling =
      changingSibling && oldSibling && mountedKeys.has(oldSibling.panelKey);
    // A newly opened side pane has no old content to cover it with. Never
    // leave just one pane showing a different Agent in that layout.
    if (changingSibling && !canCoverSibling && previous.owner !== target.owner)
      continue;
    if (!target.ready || (canCoverSibling && !sibling.ready)) {
      next[pane] = {
        heldPanelKey: previous.panelKey,
        targetPanelKey: target.panelKey,
      };
    }
  }
  return next;
}

// When both panes change they share a deadline, even within one Agent.
export function readyToReveal(
  holds: SwitchGateState,
  ready: ReadonlySet<string>,
) {
  return panes.every((pane) => {
    const hold = holds[pane];
    return !hold || ready.has(hold.targetPanelKey);
  });
}

/**
 * Use committed content as the readiness signal. A cached page for a different
 * anchor, or an old error being retried, does not imply a painted timeline.
 * React owns data-visible. The gate owns the temporary cover and loading delay.
 */
export function useConversationSwitchGate(
  owner: string,
  main: string | undefined,
  side: string | undefined,
) {
  const elements = useRef(new Map<string, HTMLElement>());
  const ready = useRef(new Set<string>());
  const displayed = useRef<ByPane<Panel>>({});
  const holds = useRef<SwitchGateState>({});
  const selected = useRef<ByPane<Panel>>({});
  const timer = useRef<number | undefined>(undefined);
  const pendingReads = useRef(new Map<string, (() => void)[]>());

  // A ready pane may still be covered while its sibling loads. If the user
  // switches away first, the covered conversation was never read.
  const whenRevealed = useCallback((pane: Pane, read: () => void) => {
    const key = holds.current[pane]?.targetPanelKey;
    if (!key) return read();
    const queued = pendingReads.current.get(key);
    if (queued) queued.push(read);
    else pendingReads.current.set(key, [read]);
  }, []);
  const flushReads = useCallback(() => {
    for (const [key, reads] of pendingReads.current) {
      if (panes.some((pane) => holds.current[pane]?.targetPanelKey === key))
        continue;
      pendingReads.current.delete(key);
      if (panes.some((pane) => displayed.current[pane]?.panelKey === key)) {
        for (const read of reads) read();
      }
    }
  }, []);

  const registerPanel = useCallback((element: HTMLElement | null) => {
    const key = element?.dataset.panelKey;
    if (!element || !key) return;
    elements.current.set(key, element);
    return () => {
      elements.current.delete(key);
      ready.current.delete(key);
    };
  }, []);

  const reveal = useCallback(() => {
    window.clearTimeout(timer.current);
    timer.current = undefined;
    for (const pane of panes) {
      const hold = holds.current[pane];
      if (hold) {
        elements.current
          .get(hold.heldPanelKey)
          ?.removeAttribute("data-holding");
      }
      const target = selected.current[pane];
      if (target) {
        elements.current
          .get(target.panelKey)
          ?.removeAttribute("data-switch-pending");
      }
      displayed.current[pane] =
        target && ready.current.has(target.panelKey) ? target : undefined;
    }
    holds.current = {};
    flushReads();
  }, [flushReads]);

  const notifyElementReady = useCallback(
    (element: HTMLElement) => {
      const key = element.dataset.panelKey!;
      ready.current.add(key);
      // Child layout effects run before the parent's. On a new selection the
      // parent will consume this signal below, including for immediate cache hits.
      for (const pane of panes) {
        const target = selected.current[pane];
        if (target?.panelKey !== key) continue;
        if (!holds.current[pane]) {
          displayed.current[pane] = target;
          element.removeAttribute("data-switch-pending");
        } else if (readyToReveal(holds.current, ready.current)) reveal();
      }
      return () => {
        ready.current.delete(key);
      };
    },
    [reveal],
  );

  useLayoutEffect(() => {
    const targets: ByPane<Target> = {};
    const mounted = new Set<string>();
    let pending = false;
    for (const pane of panes) {
      const key = pane === "main" ? main : side;
      const lastKey = selected.current[pane]?.panelKey;
      if (lastKey && lastKey !== main && lastKey !== side) {
        elements.current.get(lastKey)?.removeAttribute("data-switch-pending");
      }
      if (key)
        targets[pane] = { panelKey: key, owner, ready: ready.current.has(key) };
      // Suspense, session metadata and inherited history can mount separate
      // loaders. Delay them once per selection, never once per loading stage.
      if (key && !ready.current.has(key)) {
        const incoming = elements.current.get(key);
        if (
          incoming &&
          (key !== lastKey || incoming.hasAttribute("data-switch-pending"))
        ) {
          incoming.setAttribute("data-switch-pending", "");
          pending = true;
        }
      }
      const previous = displayed.current[pane];
      if (!previous) continue;
      const el = elements.current.get(previous.panelKey);
      // A tab may have moved to the other pane or been closed in this commit.
      if (el?.dataset.pane === pane && el.dataset.visible === "false") {
        mounted.add(previous.panelKey);
      }
    }
    const next = resolveSwitchGateState({
      lastReadyByPane: displayed.current,
      targets,
      mountedKeys: mounted,
    });
    selected.current = targets;
    for (const pane of panes) {
      const previous = holds.current[pane];
      const hold = next[pane];
      if (previous && previous.heldPanelKey !== hold?.heldPanelKey) {
        elements.current
          .get(previous.heldPanelKey)
          ?.removeAttribute("data-holding");
      }
      if (hold) {
        const outgoing = elements.current.get(hold.heldPanelKey);
        // Keyboard shortcuts can switch tabs while the old editor has focus.
        // Avoid toggling inert on the entire retained transcript.
        const focused = document.activeElement;
        if (focused instanceof HTMLElement && outgoing?.contains(focused)) {
          focused.blur();
        }
        outgoing?.setAttribute("data-holding", "");
      } else {
        displayed.current[pane] = targets[pane]?.ready
          ? targets[pane]
          : undefined;
      }
    }
    holds.current = next;
    flushReads();
    if (pending || next.main || next.side) {
      timer.current = window.setTimeout(reveal, COLD_SWITCH_HOLD_MS);
    }
    return () => window.clearTimeout(timer.current);
  }, [owner, main, side, reveal, flushReads]);

  return { registerPanel, notifyElementReady, whenRevealed };
}
