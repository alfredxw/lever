import { lazy, Suspense, useState, type CSSProperties } from "react";
import { apiUrl } from "@/api/client";
import { useHost, useOptionalHostRegistry } from "@/api/hostContext";
import { useResolvedApiUrl } from "@/api/mediaUrl";
import { StarterAvatarPreset, type Agent, type Avatar } from "@/api/types.gen";
import { initials } from "@/components/common";
import leverIcon from "@/assets/lever-avatar-ui.png";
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
  resolveApiUrl: (path: string) => string = apiUrl,
) {
  if (!avatar) return undefined;
  if (avatar.kind === "image" && avatarImageIdPattern.test(avatar.value)) {
    if (local) {
      return `/api/avatars/${avatar.value}`;
    }
    if (nodeId) {
      return `/api/nodes/${encodeURIComponent(nodeId)}/avatars/${avatar.value}`;
    }
    return resolveApiUrl(`/avatars/${avatar.value}`);
  }
  if (avatar.kind === "preset" && avatar.value === StarterAvatarPreset)
    return leverIcon;
  return undefined;
}

function AgentImageAvatar({
  agent,
  nodeId,
  local,
  size,
}: {
  agent: Pick<Agent, "id" | "name" | "avatar">;
  nodeId?: string;
  local: boolean;
  size: "default" | "sm" | "xs";
}) {
  const host = useHost();
  const registry = useOptionalHostRegistry();
  const { avatar } = agent;
  const targetHost = !local && nodeId ? registry?.getHost(nodeId) : undefined;
  const rawSrc = targetHost
    ? avatarImageSrc(avatar, undefined, false, targetHost.apiUrl)
    : avatarImageSrc(avatar, nodeId, local, host.apiUrl);
  const imageSrc = useResolvedApiUrl(rawSrc);
  const [failedSrc, setFailedSrc] = useState<string>();
  const showImage = !!imageSrc && failedSrc !== imageSrc;
  return renderAvatarBody(agent, size, showImage ? imageSrc : undefined, () =>
    setFailedSrc(imageSrc),
  );
}

function renderAvatarBody(
  agent: Pick<Agent, "id" | "name" | "avatar">,
  size: "default" | "sm" | "xs",
  imageSrc?: string,
  onImageError?: () => void,
) {
  const { avatar } = agent;
  const showImage = Boolean(imageSrc);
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
          onError={onImageError}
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
  if (avatar?.kind === "image" && avatarImageIdPattern.test(avatar.value)) {
    return (
      <AgentImageAvatar agent={agent} nodeId={nodeId} local={local} size={size} />
    );
  }
  const presetSrc =
    avatar?.kind === "preset" && avatar.value === StarterAvatarPreset
      ? leverIcon
      : undefined;
  return renderAvatarBody(agent, size, presetSrc);
}
