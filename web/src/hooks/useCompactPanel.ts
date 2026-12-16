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
    const measure = () => {
      const size = element.getBoundingClientRect()[dimension];
      if (size > 0) setCompact(size <= maxSize);
    };
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(element);
    return () => observer.disconnect();
  }, [panel, maxSize, dimension]);
  return compact;
}
