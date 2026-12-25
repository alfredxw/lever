import { useRef } from "react";
import { useTranslation } from "react-i18next";

function clampRatio(value: number) {
  return Math.max(20, Math.min(80, Math.round(value)));
}

export function WorkspaceDivider({
  ratio,
  onChange,
}: {
  ratio: number;
  onChange: (ratio: number) => void;
}) {
  const { t } = useTranslation();
  const dragRef = useRef<{
    pointerId: number;
    parent: HTMLElement;
    rect: DOMRect;
    latest: number;
    frame: number;
  } | null>(null);
  const resize = (value: number) => onChange(clampRatio(value));

  const applyDomRatio = (parent: HTMLElement, next: number) => {
    parent.style.setProperty("--workspace-main", `${next}fr`);
    parent.style.setProperty("--workspace-side", `${100 - next}fr`);
  };

  const finishDrag = (commit: boolean) => {
    const drag = dragRef.current;
    if (!drag) return;
    dragRef.current = null;
    if (drag.frame) cancelAnimationFrame(drag.frame);
    drag.parent.removeAttribute("data-resizing");
    if (commit) {
      onChange(drag.latest);
    } else {
      applyDomRatio(drag.parent, ratio);
    }
  };

  return (
    <div
      className="workspace-divider"
      role="separator"
      tabIndex={0}
      aria-label={t("workspace.resizePanes")}
      aria-orientation="vertical"
      aria-valuemin={20}
      aria-valuemax={80}
      aria-valuenow={ratio}
      onPointerDown={(event) => {
        if (event.button !== 0) return;
        const parent = event.currentTarget.parentElement;
        if (!parent) return;
        event.preventDefault();
        event.currentTarget.setPointerCapture(event.pointerId);
        parent.setAttribute("data-resizing", "true");
        parent.setAttribute("data-animated", "false");
        dragRef.current = {
          pointerId: event.pointerId,
          parent,
          rect: parent.getBoundingClientRect(),
          latest: ratio,
          frame: 0,
        };
      }}
      onPointerMove={(event) => {
        const drag = dragRef.current;
        if (
          !drag ||
          drag.pointerId !== event.pointerId ||
          !event.currentTarget.hasPointerCapture(event.pointerId)
        ) {
          return;
        }
        const next = clampRatio(
          ((event.clientX - drag.rect.left) / Math.max(1, drag.rect.width)) *
            100,
        );
        if (next === drag.latest) return;
        drag.latest = next;
        event.currentTarget.setAttribute("aria-valuenow", String(next));
        if (!drag.frame) {
          drag.frame = requestAnimationFrame(() => {
            if (!dragRef.current) return;
            dragRef.current.frame = 0;
            applyDomRatio(dragRef.current.parent, dragRef.current.latest);
          });
        }
      }}
      onPointerUp={(event) => {
        if (event.currentTarget.hasPointerCapture(event.pointerId)) {
          event.currentTarget.releasePointerCapture(event.pointerId);
        }
        finishDrag(true);
      }}
      onPointerCancel={() => finishDrag(false)}
      onLostPointerCapture={() => finishDrag(true)}
      onDoubleClick={() => onChange(50)}
      onKeyDown={(event) => {
        if (event.key === "ArrowLeft") resize(ratio - 5);
        else if (event.key === "ArrowRight") resize(ratio + 5);
        else if (event.key === "Home") resize(20);
        else if (event.key === "End") resize(80);
        else return;
        event.preventDefault();
      }}
    />
  );
}
