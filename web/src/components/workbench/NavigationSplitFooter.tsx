import type { ReactNode } from "react";
import { Cloud } from "lucide-react";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@/components/ui/popover";
import { cn } from "@/lib/utils";
import type { CloudVisualState } from "@/features/cloud/cloudStatusModel";

export interface NavigationSplitFooterProps {
  visualState: CloudVisualState;
  label: string;
  initial: string;
  avatar?: ReactNode;
  plan?: string;
  sublabel?: string;
  accountTitle: string;
  accountAriaLabel: string;
  popoverOpen: boolean;
  onPopoverOpenChange: (open: boolean) => void;
  popoverContent: ReactNode;
  settings: {
    active: boolean;
    alert?: boolean;
    alertLabel?: string;
    label: string;
    title: string;
    ariaKeyShortcuts?: string;
    icon: ReactNode;
    onClick: () => void;
  };
}

export function NavigationSplitFooter({
  visualState,
  label,
  initial,
  avatar,
  plan,
  sublabel,
  accountTitle,
  accountAriaLabel,
  popoverOpen,
  onPopoverOpenChange,
  popoverContent,
  settings,
}: NavigationSplitFooterProps) {
  const signedOut = visualState === "signed-out";

  return (
    <div className="navigation-footer-split">
      <Popover open={popoverOpen} onOpenChange={onPopoverOpenChange}>
        <PopoverTrigger asChild>
          <button
            type="button"
            className={cn(
              "navigation-account-trigger",
              signedOut && "is-signed-out",
            )}
            title={accountTitle}
            aria-label={accountAriaLabel}
            aria-haspopup="dialog"
          >
            {signedOut ? (
              <span
                className="cloud-nav-avatar is-signed-out"
                aria-hidden="true"
              >
                <Cloud className="size-[11px]" strokeWidth={2.1} />
              </span>
            ) : avatar ? (
              avatar
            ) : (
              <span className="cloud-nav-avatar" aria-hidden="true">
                {initial}
                <span
                  className="cloud-nav-avatar-dot"
                  data-state={visualState}
                />
              </span>
            )}
            <span className="navigation-account-meta">
              <span className="navigation-account-name-row">
                <span className="navigation-account-name">{label}</span>
                {!signedOut && plan && (
                  <span className="navigation-account-plan">
                    {plan.toUpperCase()}
                  </span>
                )}
              </span>
              {sublabel && (
                <span
                  className="navigation-account-sub"
                  data-state={visualState}
                >
                  {sublabel}
                </span>
              )}
            </span>
          </button>
        </PopoverTrigger>
        <PopoverContent
          side="top"
          align="start"
          sideOffset={8}
          className="cloud-account-popover"
        >
          {popoverContent}
        </PopoverContent>
      </Popover>

      <button
        type="button"
        className={cn(
          "navigation-settings-compact",
          settings.active && "active",
        )}
        aria-label={settings.label}
        aria-keyshortcuts={settings.ariaKeyShortcuts}
        title={settings.title}
        aria-current={settings.active ? "page" : undefined}
        onClick={settings.onClick}
      >
        {settings.icon}
        {settings.alert && (
          <span
            className="navigation-item-dot"
            aria-label={settings.alertLabel}
          />
        )}
      </button>
    </div>
  );
}
