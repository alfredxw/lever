import { pictureSize, type Quality } from "../../shared/desktopQuality";
import { desktopTiming } from "../../shared/desktopRTC";

// Lazily tap the same authorized track as the video sender. No second
// capture, filesystem access or base64 roundtrip through the native bridge.
export function pictureSource(track: MediaStreamTrack) {
  const video = document.createElement("video");
  video.muted = true;
  video.srcObject = new MediaStream([track]);
  const playing = video.play();
  const canvas = new OffscreenCanvas(1, 1);
  const context = canvas.getContext("2d", { alpha: false })!;
  let busy = false;
  let closed = false;
  let last = 0;
  let previous = 0;
  let previousFrame = 0;
  let frame = 0;
  let previousImage: Uint8Array | undefined;
  let previousQuality: Quality | undefined;
  let sourceFrames = -1;
  async function capture(quality: Quality, serial: number, base: number, send: (data: Uint8Array) => void) {
    if (busy || closed || !Number.isSafeInteger(serial) || serial <= frame || serial > 0xffffffff) return;
    busy = true;
    try {
      await playing;
      if (closed || !video.videoWidth || track.muted || !track.enabled) return;
      const frames = video.getVideoPlaybackQuality().totalVideoFrames;
      const cached = previousImage;
      const reuse = cached && base === frame && quality === previousQuality;
      let image = cached;
      if (!reuse || frames !== sourceFrames || !frames) {
        image = await encode(quality);
        if (closed || !track.enabled || track.muted || image.byteLength > (1 << 20) - 4) return;
      }
      if (!image) return;
      // A four-byte acknowledgement renews freshness without transmitting
      // the same desktop again. Only reference a frame the viewer painted.
      const same =
        reuse &&
        (image === cached ||
          (image.length === cached.length && image.every((byte, i) => byte === cached[i])));
      const data = new Uint8Array(same ? 4 : image.length + 4);
      new DataView(data.buffer).setUint32(0, serial);
      if (!same) data.set(image, 4);
      previousImage = image;
      previousQuality = quality;
      sourceFrames = frames;
      previous = last;
      previousFrame = frame;
      last = performance.now();
      frame = serial;
      send(data);
    } finally {
      busy = false;
    }
  }
  async function encode(quality: Quality) {
    const { width, height, jpeg } = pictureSize(quality, video.videoWidth, video.videoHeight);
    if (canvas.width !== width) canvas.width = width;
    if (canvas.height !== height) canvas.height = height;
    context.drawImage(video, 0, 0, width, height);
    let blob = await canvas.convertToBlob({ type: "image/jpeg", quality: jpeg });
    if (blob.size > 768 * 1024) {
      canvas.width = Math.ceil(width / 2);
      canvas.height = Math.ceil(height / 2);
      context.drawImage(video, 0, 0, canvas.width, canvas.height);
      blob = await canvas.convertToBlob({ type: "image/jpeg", quality: 0.65 });
    }
    return new Uint8Array(await blob.arrayBuffer());
  }
  return {
    capture,
    // Allow a click on the previous picture while the next is in flight.
    fresh(serial: number) {
      const at = serial === frame ? last : serial === previousFrame ? previous : 0;
      return at > 0 && performance.now() - at < desktopTiming.pictureRetry;
    },
    close() {
      closed = true;
      video.srcObject = null;
    },
  };
}
