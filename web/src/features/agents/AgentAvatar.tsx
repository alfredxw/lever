import { lazy, Suspense, useState, type CSSProperties } from "react";
import { apiUrl } from "@/api/client";
import { useResolvedApiUrl } from "@/api/mediaUrl";
import { StarterAvatarPreset, type Agent, type Avatar } from "@/api/types.gen";
import { initials } from "@/components/common";
import leverIcon from "../../../../mobile/icon.png";
import { avatarColors } from "./avatarPalette";
import {
  getLoadedAvatarIcons,
  loadAvatarIcons,
  popularAvatarIconMap,
} from "./popularAvatarIcons";

const AvatarIcon = lazy(() =>
  loadAvatarIcons().then((module) => ({ default: module.AvatarIcon })),
);

const avatarImageIdPattern = /^[a-f0-9]{64}$/;

export function avatarImageSrc(
  avatar?: Avatar,
  nodeId?: string,
  local = false,
) {
  if (!avatar) return undefined;
  if (avatar.kind === "image" && avatarImageIdPattern.test(avatar.value)) {
    if (local) {
      return `/api/avatars/${avatar.value}`;
    }
    if (nodeId) {
      return `/api/nodes/${encodeURIComponent(nodeId)}/avatars/${avatar.value}`;
    }
    return apiUrl(`/avatars/${avatar.value}`);
  }
  if (avatar.kind === "preset" && avatar.value === StarterAvatarPreset)
    return leverIcon;
  return undefined;
}

export function AgentAvatar({
  agent,
  nodeId,
  local = false,
  size = "default",
}: {
  agent: Pick<Agent, "id" | "name" | "avatar">;
  nodeId?: string;
  local?: boolean;
  size?: "default" | "sm" | "xs";
}) {
  const { avatar } = agent;
  const imageSrc = useResolvedApiUrl(avatarImageSrc(avatar, nodeId, local));
  const [failedSrc, setFailedSrc] = useState<string>();
  const showImage = !!imageSrc && failedSrc !== imageSrc;
  const effectiveAvatar =
    !showImage && avatar?.kind === "image" && avatar.source
      ? {
          kind: avatar.source.kind,
          value: avatar.source.value ?? "",
          color: avatar.source.color,
        }
      : avatar;
  const color = effectiveAvatar?.color;
  const preset =
    !showImage && color && Object.hasOwn(avatarColors, color)
      ? avatarColors[color as keyof typeof avatarColors]
      : undefined;
  const style = showImage
    ? undefined
    : (preset ?? {
        "--avatar-hue":
          Array.from(agent.id).reduce(
            (hash, char) => (hash * 31 + char.charCodeAt(0)) >>> 0,
            0,
          ) % 360,
      });
  const DirectIcon =
    !showImage && effectiveAvatar?.kind === "lucide"
      ? (popularAvatarIconMap[effectiveAvatar.value] ??
        getLoadedAvatarIcons()?.resolveAvatarIcon(effectiveAvatar.value))
      : undefined;
  const isTextGlyph =
    effectiveAvatar?.kind === "emoji" || effectiveAvatar?.kind === "monogram";
  const fallback = showImage || DirectIcon ? "" : initials(agent.name) || "AG";
  const displayKind = showImage
    ? avatar?.kind
    : effectiveAvatar?.kind === "image" || effectiveAvatar?.kind === "preset"
      ? undefined
      : effectiveAvatar?.kind;
  return (
    <span
      className="agent-avatar"
      data-size={size}
      data-kind={displayKind}
      data-avatar-color={preset ? color : undefined}
      style={style as CSSProperties | undefined}
      aria-hidden="true"
    >
      {showImage ? (
        <img
          src={imageSrc}
          alt=""
          draggable={false}
          className="agent-avatar-image"
          onError={() => setFailedSrc(imageSrc)}
        />
      ) : DirectIcon ? (
        <DirectIcon strokeWidth={1.9} />
      ) : effectiveAvatar?.kind === "lucide" ? (
        <Suspense fallback={fallback}>
          <AvatarIcon name={effectiveAvatar.value} strokeWidth={1.9} />
        </Suspense>
      ) : (
        (isTextGlyph && effectiveAvatar?.value) || fallback
      )}
    </span>
  );
}
