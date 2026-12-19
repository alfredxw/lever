export type Quality = "balanced" | "low" | "high";

const presets = {
  low: { bitrate: 900_000, fps: 20, width: 1280, picture: 1024, jpeg: 0.65 },
  balanced: { bitrate: 5_000_000, fps: 30, width: 2560, picture: 1600, jpeg: 0.78 },
  high: { bitrate: 12_000_000, fps: 60, width: 3840, picture: 2240, jpeg: 0.86 },
};

export function videoLimits(
  quality: Quality,
  relay: boolean,
  weak: boolean,
  width: number,
  height = 0,
) {
  const preset = presets[quality];
  // At 900 kbps a tall HiDPI screen can otherwise encode several megapixels
  // per frame. Keep the existing text resolution for balanced and high.
  const span = quality === "low" ? Math.max(width, height) : width;
  return {
    maxBitrate: relay ? Math.min(preset.bitrate, 2_500_000) : preset.bitrate,
    maxFramerate: weak ? 12 : preset.fps,
    scaleResolutionDownBy: Math.max(1, span / preset.width),
  };
}

// Do not interpret a still desktop, a distant relay or a single lost packet
// as congestion. Recover more slowly than we back off.
export function linkPressure() {
  let weak = false,
    streak = 0;
  return (loss: number | undefined) => {
    if (loss === undefined) return weak;
    const change = weak ? loss < 0.02 : loss >= 0.06;
    streak = change ? streak + 1 : 0;
    if (streak >= (weak ? 3 : 2)) {
      weak = !weak;
      streak = 0;
    }
    return weak;
  };
}

export function pictureSize(quality: Quality, width: number, height: number) {
  const { picture, jpeg } = presets[quality];
  const scale = Math.min(1, picture / Math.max(width, height));
  return {
    width: Math.max(1, Math.round(width * scale)),
    height: Math.max(1, Math.round(height * scale)),
    jpeg,
  };
}

// Pull only after decoding the previous image. This bounds the queued data
// to one frame even over slow encrypted tunnels.
export function pictureInterval(quality: Quality, bytes: number) {
  const bps = quality === "low" ? 700_000 : quality === "high" ? 3_000_000 : 1_800_000;
  return Math.max(250, Math.min(2000, (bytes * 8000) / bps));
}
