import type { TFunction } from "i18next";
import {
  Columns2,
  CornerDownRight,
  InfinityIcon,
  MessageCircle,
  Send,
  SquareKanban,
} from "lucide-react";
import type { ChatSourceBadge } from "./chatHistoryModel";

export function ChatSourceIcon({
  badge,
  size = 14,
  className,
}: {
  badge: ChatSourceBadge;
  size?: number;
  className?: string;
}) {
  switch (badge) {
    case "larkx":
    case "feishu":
    case "telegram":
    case "slack":
    case "discord":
    case "channel":
      return <Send size={size} className={className} aria-hidden="true" />;
    case "automation":
      return (
        <InfinityIcon size={size} className={className} aria-hidden="true" />
      );
    case "task":
      return (
        <SquareKanban size={size} className={className} aria-hidden="true" />
      );
    case "delegation":
      return (
        <CornerDownRight
          size={size}
          className={className}
          aria-hidden="true"
        />
      );
    case "comparison":
      return <Columns2 size={size} className={className} aria-hidden="true" />;
    default:
      return (
        <MessageCircle size={size} className={className} aria-hidden="true" />
      );
  }
}

export function chatSourceBadgeLabel(
  badge: ChatSourceBadge,
  t: TFunction,
): string {
  if (badge === "user") return "";
  return t(`chatHistory.badge.${badge}`);
}
