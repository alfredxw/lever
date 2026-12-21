import { type RefObject, useLayoutEffect, useState } from "react";

export function useCompactPanel(
  panel: RefObject<HTMLElement | null>,
  maxSize = 520,
  dimension: "width" | "height" = "width",
) {
  const [compact, setCompact] = useState(false);
  useLayoutEffect(() => {
    const element = panel.current;
    if (!element) return;
    const apply = (size: number) => {
      if (size > 0) setCompact(size <= maxSize);
    };
    if (typeof ResizeObserver === "undefined") {
      apply(element.getBoundingClientRect()[dimension]);
      return;
    }
    const observer = new ResizeObserver((entries) => {
      const entry = entries[0];
      if (!entry) return;
      const box = entry.borderBoxSize?.[0];
      const size = box
        ? dimension === "width"
          ? box.inlineSize
          : box.blockSize
        : entry.contentRect[dimension];
      apply(size);
    });
    observer.observe(element);
    return () => observer.disconnect();
  }, [panel, maxSize, dimension]);
  return compact;
}
