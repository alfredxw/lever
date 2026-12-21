import { useEffect, useRef, useState, type ReactNode } from "react";
import { Pin, PinOff } from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { Appearance, currentWindow, isDesktopApp } from "@/api/desktop";
import { ToolbarButton } from "@/components/ui/toolbar-button";
import { TooltipProvider } from "@/components/ui/tooltip";
import { useTheme } from "@/hooks/useTheme";
import "./popout.css";

export function PopoutShell({
  title,
  icon,
  leading,
  actions,
  children,
}: {
  title: string;
  icon?: ReactNode;
  leading?: ReactNode;
  actions?: ReactNode;
  children: ReactNode;
}) {
  const { t } = useTranslation();
  const { dark } = useTheme();
  const desktop = isDesktopApp();
  const [pinned, setPinned] = useState(false);
  const captionUpdate = useRef(Promise.resolve());

  useEffect(() => {
    document.title = title ? `${title} — Lever` : "Lever";
  }, [title]);

  useEffect(() => {
    if (!desktop) return;
    captionUpdate.current = captionUpdate.current
      .then(() => Appearance.setWindowButtonsTheme(dark))
      .catch(() => {});
  }, [dark, desktop]);

  async function togglePin() {
    const next = !pinned;
    try {
      const effective = await currentWindow.setAlwaysOnTop(next);
      setPinned(effective);
    } catch (error) {
      toast.error(error instanceof Error ? error.message : String(error));
    }
  }

  return (
    <TooltipProvider delayDuration={350}>
      <div className="popout-shell">
        <header className="popout-titlebar">
          <div className="popout-titlebar-main">
            {icon && <span className="popout-titlebar-icon">{icon}</span>}
            <h1 className="popout-titlebar-title" title={title}>
              {title}
            </h1>
            {leading}
          </div>
          <div className="popout-titlebar-actions">
            {actions}
            {desktop && (
              <ToolbarButton
                type="button"
                label={t(pinned ? "popout.unpinWindow" : "popout.pinWindow")}
                variant={pinned ? "secondary" : "ghost"}
                aria-pressed={pinned}
                onClick={() => void togglePin()}
              >
                {pinned ? <PinOff /> : <Pin />}
              </ToolbarButton>
            )}
          </div>
        </header>
        <main className="popout-body">{children}</main>
      </div>
    </TooltipProvider>
  );
}
