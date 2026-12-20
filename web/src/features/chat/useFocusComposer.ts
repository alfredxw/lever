import { useEffect, useRef, type RefObject } from "react";

export function useFocusComposer(
  panel: RefObject<HTMLElement | null>,
  focus: boolean | number,
  onFocused?: (key?: number) => void,
) {
  const handledKey = useRef<number>(0);

  useEffect(() => {
    if (!focus) return;
    const key = typeof focus === "number" ? focus : undefined;
    if (key !== undefined && handledKey.current === key) return;
    let frame2 = 0;
    // Focus after Frame 1 has painted so focusing the contenteditable
    // ProseMirror editor never forces a synchronous layout ahead of paint.
    const frame = requestAnimationFrame(() => {
      frame2 = requestAnimationFrame(() => {
        const active = document.activeElement;
        if (
          active instanceof HTMLElement &&
          active.closest('.conversation-find-bar, [role="dialog"]')
        ) {
          if (key !== undefined) handledKey.current = key;
          onFocused?.(key);
          return;
        }
        const composer = panel.current?.querySelector<HTMLElement>(
          ":scope > .composer-dock-floating .prompt-editor",
        );
        if (composer) {
          if (key !== undefined) handledKey.current = key;
          if (document.activeElement !== composer) {
            composer.focus({ preventScroll: true });
          }
          onFocused?.(key);
        }
      });
    });
    return () => {
      cancelAnimationFrame(frame);
      cancelAnimationFrame(frame2);
    };
  }, [panel, focus, onFocused]);
}
