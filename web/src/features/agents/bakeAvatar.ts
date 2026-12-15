import { createElement } from "react";
import { flushSync } from "react-dom";
import { createRoot } from "react-dom/client";
import type { LucideIcon } from "lucide-react";
import type { QueryClient } from "@tanstack/react-query";
import {
  clientApi,
  clientApiBaseUrl,
  clientApiUrl,
  hasNodeBlobFetcher,
  localQueryClient,
} from "@/api/client";
import { resolveApiBlobUrl } from "@/api/mediaUrl";
import type { Agent, Avatar, AvatarSource } from "@/api/types.gen";
import { initials } from "@/components/common";
import { avatarImageSrc } from "./AgentAvatar";
import { avatarColorSpecs, type AvatarColorSpec } from "./avatarPalette";
import {
  getLoadedAvatarIcons,
  loadAvatarIcons,
  popularAvatarIconMap,
} from "./popularAvatarIcons";

export const BAKE_AVATAR_SIZE = 256;

const bakedUploadCache = new Map<string, Promise<string>>();

export function avatarSourceOf(avatar?: Avatar): AvatarSource | undefined {
  if (!avatar) return undefined;
  if (avatar.kind === "image") return avatar.source;
  if (
    avatar.kind === "emoji" ||
    avatar.kind === "lucide" ||
    avatar.kind === "monogram"
  ) {
    return { kind: avatar.kind, value: avatar.value, color: avatar.color };
  }
  return undefined;
}

function hexToRgba(hex: string, alpha: number): string {
  const clean = hex.replace("#", "");
  const r = Number.parseInt(clean.slice(0, 2), 16);
  const g = Number.parseInt(clean.slice(2, 4), 16);
  const b = Number.parseInt(clean.slice(4, 6), 16);
  return `rgba(${r}, ${g}, ${b}, ${alpha})`;
}

function seedHue(seed: string): number {
  return (
    Array.from(seed).reduce(
      (hash, char) => (hash * 31 + char.charCodeAt(0)) >>> 0,
      0,
    ) % 360
  );
}

function paintBackground(
  ctx: CanvasRenderingContext2D,
  size: number,
  colorKey: string | undefined,
  agentId: string,
): { fg: string; shadow: boolean } {
  const spec: AvatarColorSpec | undefined =
    colorKey && Object.hasOwn(avatarColorSpecs, colorKey)
      ? avatarColorSpecs[colorKey]
      : undefined;

  if (!spec) {
    const hue = seedHue(agentId || "lever");
    ctx.fillStyle = `hsl(${hue}, 45%, 88%)`;
    ctx.fillRect(0, 0, size, size);
    return { fg: `hsl(${hue}, 42%, 32%)`, shadow: false };
  }

  if (spec.kind === "solid") {
    ctx.fillStyle = spec.bg;
    ctx.fillRect(0, 0, size, size);
    return { fg: spec.fg, shadow: false };
  }

  // Paint linear base layer matching CSS angle convention (0deg = bottom->top, clockwise).
  const rad = (spec.linear.angle * Math.PI) / 180;
  const dx = Math.sin(rad);
  const dy = -Math.cos(rad);
  const halfLen = ((Math.abs(dx) + Math.abs(dy)) * size) / 2;
  const half = size / 2;
  const linear = ctx.createLinearGradient(
    half - dx * halfLen,
    half - dy * halfLen,
    half + dx * halfLen,
    half + dy * halfLen,
  );
  const stopCount = spec.linear.stops.length;
  spec.linear.stops.forEach(([color, pct], idx) => {
    const pos =
      pct !== undefined
        ? pct / 100
        : stopCount <= 1
          ? 0
          : idx / (stopCount - 1);
    linear.addColorStop(Math.min(1, Math.max(0, pos)), color);
  });
  ctx.fillStyle = linear;
  ctx.fillRect(0, 0, size, size);

  // Paint radial glow layers in reverse order so radials[0] sits on top, matching CSS.
  for (let i = spec.radials.length - 1; i >= 0; i--) {
    const [xPct, yPct, color, stopPct] = spec.radials[i];
    const cx = (xPct / 100) * size;
    const cy = (yPct / 100) * size;
    const rx = Math.max(cx, size - cx) * Math.SQRT2;
    const ry = Math.max(cy, size - cy) * Math.SQRT2;
    ctx.save();
    ctx.translate(cx, cy);
    ctx.scale(rx, ry);
    const radial = ctx.createRadialGradient(0, 0, 0, 0, 0, stopPct / 100);
    radial.addColorStop(0, color);
    radial.addColorStop(1, hexToRgba(color, 0));
    ctx.fillStyle = radial;
    ctx.fillRect(-2, -2, 4, 4);
    ctx.restore();
  }

  return { fg: "#ffffff", shadow: true };
}

async function resolveIconComponent(name: string): Promise<LucideIcon> {
  const popular = popularAvatarIconMap[name];
  if (popular) return popular;
  const loaded = getLoadedAvatarIcons() ?? (await loadAvatarIcons());
  return loaded.resolveAvatarIcon(name);
}

async function renderLucideSvgMarkup(
  name: string,
  iconSize: number,
  fg: string,
): Promise<string | null> {
  const Icon = await resolveIconComponent(name);
  // Yield once to guarantee flushSync runs outside any active React render cycle.
  await Promise.resolve();
  const host = document.createElement("div");
  const root = createRoot(host);
  try {
    flushSync(() => {
      root.render(
        createElement(Icon, {
          width: iconSize,
          height: iconSize,
          color: fg,
          strokeWidth: 1.9,
        }),
      );
    });
    const svg = host.querySelector("svg");
    if (!svg) return null;
    svg.setAttribute("xmlns", "http://www.w3.org/2000/svg");
    return svg.outerHTML;
  } finally {
    root.unmount();
  }
}

function loadSvgImage(markup: string): Promise<HTMLImageElement> {
  return new Promise((resolve, reject) => {
    const img = new Image();
    img.onload = () => resolve(img);
    img.onerror = () => reject(new Error("failed to decode avatar icon svg"));
    img.src = `data:image/svg+xml;charset=utf-8,${encodeURIComponent(markup)}`;
  });
}

export async function bakeAvatarFile(
  source: AvatarSource,
  agentName: string,
  agentId: string,
): Promise<File> {
  const size = BAKE_AVATAR_SIZE;
  const canvas = document.createElement("canvas");
  canvas.width = size;
  canvas.height = size;
  const ctx = canvas.getContext("2d");
  if (!ctx) throw new Error("2d canvas unavailable");

  const { fg, shadow } = paintBackground(ctx, size, source.color, agentId);

  if (source.kind === "lucide") {
    const iconSize = Math.round(size * 0.54);
    const markup = await renderLucideSvgMarkup(
      source.value ?? "",
      iconSize,
      fg,
    );
    if (markup) {
      const img = await loadSvgImage(markup);
      ctx.save();
      if (shadow) {
        ctx.shadowColor = "rgba(35, 25, 52, 0.72)";
        ctx.shadowBlur = 5;
        ctx.shadowOffsetY = 2;
      }
      const offset = (size - iconSize) / 2;
      ctx.drawImage(img, offset, offset, iconSize, iconSize);
      ctx.restore();
    }
  } else if (source.kind === "emoji") {
    const glyph = source.value || "🤖";
    const fontSize = Math.round(size * 0.56);
    ctx.save();
    ctx.font = `400 ${fontSize}px "Apple Color Emoji", "Segoe UI Emoji", "Noto Color Emoji", sans-serif`;
    ctx.textAlign = "center";
    ctx.textBaseline = "middle";
    const metrics = ctx.measureText(glyph);
    const ascent = metrics.actualBoundingBoxAscent;
    const descent = metrics.actualBoundingBoxDescent;
    const y =
      Number.isFinite(ascent) && Number.isFinite(descent) && ascent + descent > 0
        ? size / 2 + (ascent - descent) / 2
        : size / 2;
    ctx.fillText(glyph, size / 2, y);
    ctx.restore();
  } else {
    const text = (source.value ?? "").trim() || initials(agentName) || "AG";
    const fontSize = Math.round(size * (text.length <= 1 ? 0.46 : 0.38));
    ctx.save();
    ctx.font = `600 ${fontSize}px -apple-system, BlinkMacSystemFont, "SF Pro Display", "Segoe UI", Roboto, sans-serif`;
    ctx.fillStyle = fg;
    ctx.textAlign = "center";
    ctx.textBaseline = "middle";
    if (shadow) {
      ctx.shadowColor = "rgba(35, 25, 52, 0.75)";
      ctx.shadowBlur = 6;
      ctx.shadowOffsetY = 2;
    }
    const metrics = ctx.measureText(text);
    const ascent = metrics.actualBoundingBoxAscent;
    const descent = metrics.actualBoundingBoxDescent;
    const y =
      Number.isFinite(ascent) && Number.isFinite(descent) && ascent + descent > 0
        ? size / 2 + (ascent - descent) / 2
        : size / 2;
    ctx.fillText(text, size / 2, y);
    ctx.restore();
  }

  const blob = await new Promise<Blob | null>((resolve) =>
    canvas.toBlob(resolve, "image/png"),
  );
  if (!blob || blob.size === 0) {
    throw new Error("failed to encode baked avatar");
  }
  return new File([blob], "avatar.png", { type: "image/png" });
}

async function bakeAndUpload(
  source: AvatarSource,
  agentName: string,
  agentId: string,
  client: QueryClient = localQueryClient,
): Promise<string> {
  const normalized: AvatarSource = {
    kind: source.kind,
    value: (source.value ?? "").trim(),
    color: source.color || undefined,
  };
  const resolvedGlyph =
    normalized.kind === "monogram" && !normalized.value
      ? initials(agentName) || "AG"
      : normalized.value;
  const hueKey = normalized.color ? "" : String(seedHue(agentId || "lever"));
  const cacheKey = JSON.stringify([
    clientApiBaseUrl(client),
    normalized.kind,
    resolvedGlyph,
    normalized.color ?? "",
    hueKey,
  ]);
  const existing = bakedUploadCache.get(cacheKey);
  if (existing) return existing;

  const task = (async () => {
    const file = await bakeAvatarFile(normalized, agentName, agentId);
    const form = new FormData();
    form.append("file", file);
    const uploaded = await clientApi<Avatar>(client, "/avatars", form);
    const serverSrc = avatarImageSrc(uploaded, undefined, false, (p) =>
      clientApiUrl(client, p),
    );
    if (serverSrc) {
      const preloadSrc =
        hasNodeBlobFetcher() && serverSrc.startsWith("/api/nodes/")
          ? await resolveApiBlobUrl(serverSrc).catch(() => undefined)
          : serverSrc;
      if (preloadSrc) {
        const preload = new Image();
        preload.src = preloadSrc;
        await preload.decode().catch(() => {});
      }
    }
    return uploaded.value;
  })();

  if (bakedUploadCache.size >= 64) {
    const oldest = bakedUploadCache.keys().next().value;
    if (oldest !== undefined) bakedUploadCache.delete(oldest);
  }
  bakedUploadCache.set(cacheKey, task);
  try {
    return await task;
  } catch (err) {
    bakedUploadCache.delete(cacheKey);
    throw err;
  }
}

/**
 * Ensures emoji/lucide/monogram avatars (and auto-initial monograms whose
 * Agent name changed) are baked into a 256x256 PNG and saved as kind="image"
 * with the original recipe attached in `avatar.source`.
 */
export async function resolveBakedAvatar(
  agent: Agent,
  previous?: Agent,
  client: QueryClient = localQueryClient,
): Promise<Agent> {
  const { avatar } = agent;
  if (!avatar) return agent;

  let sourceToBake: AvatarSource | undefined;
  if (
    avatar.kind === "emoji" ||
    avatar.kind === "lucide" ||
    avatar.kind === "monogram"
  ) {
    sourceToBake = {
      kind: avatar.kind,
      value: (avatar.value ?? "").trim(),
      color: avatar.color || undefined,
    };
  } else if (
    avatar.kind === "image" &&
    avatar.source?.kind === "monogram" &&
    !(avatar.source.value ?? "").trim()
  ) {
    const nextInitials = initials(agent.name) || "AG";
    const prevInitials = previous ? initials(previous.name) || "AG" : "";
    if (previous && nextInitials !== prevInitials) {
      sourceToBake = {
        kind: "monogram",
        value: "",
        color: avatar.source.color || undefined,
      };
    }
  }

  if (!sourceToBake) return agent;

  try {
    const imageId = await bakeAndUpload(
      sourceToBake,
      agent.name,
      agent.id,
      client,
    );
    return {
      ...agent,
      avatar: {
        kind: "image",
        value: imageId,
        source: sourceToBake,
      },
    };
  } catch {
    // Never block saving the Agent if offscreen baking/upload fails.
    return agent;
  }
}
