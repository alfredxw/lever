import { useRef, type CSSProperties, type ReactNode } from "react";
import { usePrefersReducedMotion } from "@/hooks/usePrefersReducedMotion";

export function WorkspaceLayout({
  scope,
  split,
  maximized,
  ratio,
  children,
}: {
  scope: string;
  split: boolean;
  maximized: boolean;
  ratio: number;
  children: ReactNode;
}) {
  const view = maximized ? "side" : split ? "split" : "main";
  const main = maximized ? 0 : split ? ratio : 100;
  const reduceMotion = usePrefersReducedMotion();
  const prevRef = useRef({ scope, view, ratio, animated: false });
  let animated = prevRef.current.animated;
  if (
    prevRef.current.scope !== scope ||
    prevRef.current.view !== view ||
    prevRef.current.ratio !== ratio
  ) {
    // Animate panel controls, but keep resizing and Agent switches immediate.
    animated = prevRef.current.scope === scope && prevRef.current.view !== view;
    prevRef.current = { scope, view, ratio, animated };
  }
  return (
    <div
      className="workspace-layout"
      data-view={view}
      data-animated={animated && !reduceMotion}
      style={
        {
          "--workspace-main": `${main}fr`,
          "--workspace-side": `${100 - main}fr`,
          "--workspace-divider": view === "split" ? "1px" : "0px",
          "--workspace-main-header": view === "side" ? "0px" : "36px",
          "--workspace-side-header": view === "main" ? "0px" : "36px",
        } as CSSProperties
      }
    >
      {children}
    </div>
  );
}
