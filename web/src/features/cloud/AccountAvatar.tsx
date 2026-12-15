import type { CSSProperties } from "react";
import { Pencil } from "lucide-react";
import { cn } from "@/lib/utils";
import {
  accountInitial,
  getAccountAvatarColor,
  type CloudAccountAvatar,
  type CloudVisualState,
} from "./cloudStatusModel";

export type AccountAvatarSize = "xs" | "sm" | "md" | "lg" | "xl";

const SIZE_CLASSES: Record<AccountAvatarSize, string> = {
  xs: "size-[21px] text-[10.5px]",
  sm: "size-7 text-[12px]",
  md: "size-[34px] text-[14px]",
  lg: "size-[52px] text-[20px]",
  xl: "size-14 text-[22px]",
};

const EMOJI_SIZE_CLASSES: Record<AccountAvatarSize, string> = {
  xs: "text-[12px] leading-none",
  sm: "text-[15px] leading-none",
  md: "text-[17px] leading-none",
  lg: "text-[25px] leading-none",
  xl: "text-[28px] leading-none",
};

export function AccountAvatar({
  displayName,
  email,
  avatar,
  size = "md",
  statusState,
  editable = false,
  className,
}: {
  displayName?: string;
  email?: string;
  avatar?: CloudAccountAvatar;
  size?: AccountAvatarSize;
  statusState?: CloudVisualState;
  editable?: boolean;
  className?: string;
}) {
  const color = getAccountAvatarColor(avatar?.color);
  const isEmoji = avatar?.kind === "emoji" && Boolean(avatar.value?.trim());
  const glyph = isEmoji
    ? avatar!.value!.trim()
    : accountInitial(displayName, email);

  const style: CSSProperties = {
    background: color.background,
    color: color.foreground,
  };

  return (
    <span
      className={cn(
        "relative inline-flex shrink-0 select-none items-center justify-center rounded-full font-semibold tracking-tight",
        "shadow-[inset_0_0_0_1px_color-mix(in_srgb,var(--foreground)_8%,transparent)]",
        SIZE_CLASSES[size],
        className,
      )}
      style={style}
      aria-hidden="true"
    >
      <span className={cn(isEmoji ? EMOJI_SIZE_CLASSES[size] : undefined)}>
        {glyph}
      </span>
      {statusState && !editable && (
        <span className="cloud-nav-avatar-dot" data-state={statusState} />
      )}
      {editable && (
        <span className="absolute -right-0.5 -bottom-0.5 inline-flex size-5 items-center justify-center rounded-full border-2 border-card bg-foreground text-background shadow-xs">
          <Pencil className="size-2.5" strokeWidth={2.2} />
        </span>
      )}
    </span>
  );
}
