import { useId } from "react";
import { Laptop, Server, Smartphone } from "lucide-react";
import i18n from "@/i18n";
import type { AvatarSpec } from "@/api/hub.gen";
import type { Avatar } from "@/api/types.gen";
import { AgentAvatar } from "@/features/agents/AgentAvatar";
import leverAppIcon from "../../../mobile/icon.png";

export function toDesktopAvatar(
  avatarSpec?: AvatarSpec,
  avatarText?: string,
): Avatar | undefined {
  if (avatarSpec && avatarSpec.kind) {
    return {
      kind: avatarSpec.kind,
      value: avatarSpec.value ?? "",
      color: avatarSpec.color,
      source: avatarSpec.source,
    };
  }
  const trimmed = avatarText?.trim();
  if (trimmed) {
    return {
      kind: "monogram",
      value: trimmed,
    };
  }
  return undefined;
}

export function HubAgentAvatar({
  id,
  name,
  nodeId,
  avatar,
  avatarSpec,
  size = "default",
}: {
  id: string;
  name?: string;
  nodeId?: string;
  avatar?: string;
  avatarSpec?: AvatarSpec;
  size?: "xs" | "sm" | "default";
}) {
  return (
    <AgentAvatar
      agent={{
        id: id || name || "lever",
        name: name || "Agent",
        avatar: toDesktopAvatar(avatarSpec, avatar),
      }}
      nodeId={nodeId}
      size={size}
    />
  );
}

export function HubNavIcon({
  name,
  size = 19,
}: {
  name: "agents" | "tasks" | "automations" | "devices" | "settings";
  size?: number;
}) {
  const maskId = useId();
  switch (name) {
    case "agents":
      return (
        <svg
          width={size}
          height={size}
          viewBox="0 0 24 24"
          aria-hidden="true"
        >
          <defs>
            <mask id={maskId}>
              <rect width="24" height="24" fill="white" />
              <path
                d="M2.696 12.708a1 1 0 0 0-.058-.785 7 7 0 1 1 3.518 3.473 1 1 0 0 0-.744-.061l-2.155.63a1 1 0 0 1-1.236-1.167z"
                fill="black"
                stroke="black"
                strokeWidth="3.2"
                strokeLinejoin="round"
              />
            </mask>
          </defs>
          <path
            d="M21.304 18.708a1 1 0 0 1 .058-.785 7 7 0 1 0-3.518 3.473 1 1 0 0 1 .744-.061l2.155.63a1 1 0 0 0 1.236-1.167z"
            fill="currentColor"
            mask={`url(#${maskId})`}
          />
          <path
            d="M2.696 12.708a1 1 0 0 0-.058-.785 7 7 0 1 1 3.518 3.473 1 1 0 0 0-.744-.061l-2.155.63a1 1 0 0 1-1.236-1.167z"
            fill="currentColor"
          />
        </svg>
      );
    case "tasks":
      return (
        <svg
          width={size}
          height={size}
          viewBox="0 0 24 24"
          fill="currentColor"
          fillRule="evenodd"
          aria-hidden="true"
        >
          <path d="M6 2.5h12A3.5 3.5 0 0 1 21.5 6v12a3.5 3.5 0 0 1-3.5 3.5H6A3.5 3.5 0 0 1 2.5 18V6A3.5 3.5 0 0 1 6 2.5Zm1.5 4a1 1 0 0 0-1 1v6a1 1 0 1 0 2 0v-6a1 1 0 0 0-1-1Zm4.5 0a1 1 0 0 0-1 1v3a1 1 0 1 0 2 0v-3a1 1 0 0 0-1-1Zm4.5 0a1 1 0 0 0-1 1v8.5a1 1 0 1 0 2 0V7.5a1 1 0 0 0-1-1Z" />
        </svg>
      );
    case "automations":
      return (
        <svg
          width={size}
          height={size}
          viewBox="0 0 24 24"
          aria-hidden="true"
        >
          <defs>
            <mask id={maskId}>
              <rect width="24" height="24" fill="white" />
              <path
                d="M7.8 14.8c3.5 0 4.9-5.6 8.4-5.6a2.8 2.8 0 0 1 0 5.6c-3.5 0-4.9-5.6-8.4-5.6a2.8 2.8 0 1 0 0 5.6"
                fill="none"
                stroke="black"
                strokeWidth="2"
                strokeLinecap="round"
                strokeLinejoin="round"
              />
            </mask>
          </defs>
          <circle
            cx="12"
            cy="12"
            r="9.5"
            fill="currentColor"
            mask={`url(#${maskId})`}
          />
        </svg>
      );
    case "devices":
      return (
        <svg
          width={size}
          height={size}
          viewBox="0 0 24 24"
          fill="currentColor"
          aria-hidden="true"
        >
          <path d="M4.5 4A2.5 2.5 0 0 0 2 6.5v8A2.5 2.5 0 0 0 4.5 17h6.25a.75.75 0 0 0 .75-.75V9.5A2.5 2.5 0 0 1 14 7h6.5a.5.5 0 0 0 .5-.5A2.5 2.5 0 0 0 18.5 4h-14Z" />
          <path d="M2.25 18.5a.75.75 0 0 0 0 1.5h8.5a.75.75 0 0 0 0-1.5h-8.5Z" />
          <rect x="13" y="8.5" width="9" height="12" rx="2.25" />
        </svg>
      );
    case "settings":
      return (
        <svg
          width={size}
          height={size}
          viewBox="0 0 24 24"
          fill="currentColor"
          fillRule="evenodd"
          aria-hidden="true"
        >
          <path d="M9.671 4.136a2.34 2.34 0 0 1 4.659 0 2.34 2.34 0 0 0 3.319 1.915 2.34 2.34 0 0 1 2.33 4.033 2.34 2.34 0 0 0 0 3.831 2.34 2.34 0 0 1-2.33 4.033 2.34 2.34 0 0 0-3.319 1.915 2.34 2.34 0 0 1-4.659 0 2.34 2.34 0 0 0-3.32-1.915 2.34 2.34 0 0 1-2.33-4.033 2.34 2.34 0 0 0 0-3.831A2.34 2.34 0 0 1 6.35 6.051a2.34 2.34 0 0 0 3.319-1.915ZM12 8.6a3.4 3.4 0 1 0 0 6.8 3.4 3.4 0 0 0 0-6.8Z" />
        </svg>
      );
  }
}

export function HubDeviceIcon({
  platform,
  role,
  className = "size-4",
}: {
  platform?: string;
  role?: string;
  className?: string;
}) {
  const p = (platform ?? "").toLowerCase();
  if (p === "ios" || p === "android" || role === "controller") {
    return <Smartphone className={className} />;
  }
  if (p === "linux" && role === "executor") {
    return <Server className={className} />;
  }
  return <Laptop className={className} />;
}

export function LeverMark({ size = 56 }: { size?: number }) {
  const radius = Math.round(size * 0.225);
  return (
    <img
      src={leverAppIcon}
      alt="Lever"
      width={size}
      height={size}
      draggable={false}
      style={{ borderRadius: radius }}
      className="shrink-0 object-cover shadow-sm select-none"
    />
  );
}

export function roleLabel(role?: string) {
  switch (role) {
    case "workstation":
      return i18n.t("hub.device.role.workstation");
    case "executor":
      return i18n.t("hub.device.role.executor");
    case "controller":
      return i18n.t("hub.device.role.controller");
    default:
      return role ?? "";
  }
}

export function formatChatTime(iso?: string) {
  if (!iso) return "";
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return "";
  const now = new Date();
  const hh = String(date.getHours()).padStart(2, "0");
  const mm = String(date.getMinutes()).padStart(2, "0");
  const sameDay =
    date.getFullYear() === now.getFullYear() &&
    date.getMonth() === now.getMonth() &&
    date.getDate() === now.getDate();
  if (sameDay) return `${hh}:${mm}`;
  const yesterday = new Date(now);
  yesterday.setDate(now.getDate() - 1);
  if (
    date.getFullYear() === yesterday.getFullYear() &&
    date.getMonth() === yesterday.getMonth() &&
    date.getDate() === yesterday.getDate()
  ) {
    return i18n.t("hub.time.yesterday", { time: `${hh}:${mm}` });
  }
  if (date.getFullYear() === now.getFullYear()) {
    return `${date.getMonth() + 1}/${date.getDate()}`;
  }
  return `${date.getFullYear()}/${date.getMonth() + 1}/${date.getDate()}`;
}
