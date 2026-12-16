import type { ReactNode } from "react";
import { ChevronsUpDown, User } from "lucide-react";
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
  sublabel?: string;
  active?: boolean;
  alert?: boolean;
  alertLabel?: string;
  accountTitle: string;
  accountAriaLabel: string;
  popoverOpen: boolean;
  onPopoverOpenChange: (open: boolean) => void;
  popoverContent: ReactNode;
}

export function NavigationSplitFooter({
  visualState,
  label,
  initial,
  avatar,
  sublabel,
  active = false,
  alert = false,
  alertLabel,
  accountTitle,
  accountAriaLabel,
  popoverOpen,
  onPopoverOpenChange,
  popoverContent,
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
              active && "active",
            )}
            title={accountTitle}
            aria-label={accountAriaLabel}
            aria-haspopup="dialog"
            data-alert={alert ? "true" : undefined}
          >
            {signedOut ? (
              <span
                className="cloud-nav-avatar is-signed-out"
                aria-hidden="true"
              >
                <User className="size-[12px]" strokeWidth={2} />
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
              <span className="navigation-account-name">{label}</span>
              {sublabel && (
                <span
                  className="navigation-account-sub"
                  data-state={visualState}
                >
                  {sublabel}
                </span>
              )}
            </span>
            <span className="navigation-account-trailing">
              {alert && (
                <span
                  className="navigation-account-alert-dot"
                  aria-label={alertLabel}
                  title={alertLabel}
                />
              )}
              <ChevronsUpDown
                className="navigation-account-chevron size-[13px]"
                aria-hidden="true"
              />
            </span>
            {alert && (
              <span
                className="navigation-account-rail-dot"
                aria-label={alertLabel}
                title={alertLabel}
              />
            )}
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
    </div>
  );
}
