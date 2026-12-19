import {
  localDescription,
  addDesktopCandidates,
  type DesktopDescription,
} from "../../../../desktop/src/shared/desktopRTC.ts";
import type { Ready } from "./session.ts";
import { videoHealth } from "./diagnostics.ts";

// Only show the privacy switch to viewers that understand the return target.
export const viewerFeatures = { privacyScreen: true };
const hello = JSON.stringify({ type: "hello", ...viewerFeatures });

// One native peer per attempt. Its event handlers cannot outlive it, even
// when candidate gathering or decoding completes after a network change.
export function videoReceiver(
  video: HTMLVideoElement,
  iceServers: RTCIceServer[],
  screens: number,
  onReady: (ready: Ready) => void,
  message: (value: string) => void,
  lost: () => void,
  interrupted: () => void,
) {
  const peer = new RTCPeerConnection({ bundlePolicy: "max-bundle", iceServers });
  let media = new MediaStream();
  let mid: string | null | undefined;
  let closed = false;
  let pending: Ready | undefined;
  let frame: number | undefined;
  let disconnected: ReturnType<typeof setTimeout> | undefined;
  let health = videoHealth();

  // The channel may open before the first decodable frame. On a monitor
  // switch also wait for a new presentation, not the old video's readyState.
  function show() {
    if (closed || !pending || frame !== undefined || video.readyState < 2 || !video.videoWidth) return;
    const state = pending;
    pending = undefined;
    onReady(state);
  }
  video.addEventListener("loadeddata", show);
  video.addEventListener("playing", show);
  video.addEventListener("resize", show);
  peer.ontrack = ({ track }) => {
    if (track.kind === "video")
      track.onended = () => {
        if (!closed && media.getTracks().includes(track)) lost();
      };
  };
  peer.onconnectionstatechange = () => {
    if (closed) return;
    if (peer.connectionState === "failed") return lost();
    if (peer.connectionState === "disconnected" && !disconnected) {
      interrupted();
      disconnected = setTimeout(lost, 2000);
    } else if (peer.connectionState === "connected" && disconnected) {
      clearTimeout(disconnected);
      disconnected = undefined;
      send('{"type":"reset"}');
      send(hello);
    }
  };
  for (let i = 0; i < Math.max(1, Math.min(8, screens)); i++)
    peer.addTransceiver("video", { direction: "recvonly" });
  peer.addTransceiver("audio", { direction: "recvonly" });
  const control = peer.createDataChannel("control");
  const pointer = peer.createDataChannel("pointer", { ordered: false, maxRetransmits: 0 });

  function send(raw: string, fast = false) {
    const channel = fast ? pointer : control;
    if (closed || channel.readyState !== "open" || peer.connectionState === "disconnected") return;
    if (fast && channel.bufferedAmount > 8192) return;
    if (channel.bufferedAmount > 256 * 1024) return lost();
    try {
      channel.send(raw);
    } catch {
      lost();
    }
  }
  control.onopen = () => send(hello);
  control.onclose = () => {
    if (!closed) lost();
  };
  control.onmessage = (e) => {
    if (!closed) message(e.data);
  };

  let offer: DesktopDescription;
  return {
    async offer() {
      offer = await localDescription(peer, await peer.createOffer());
      return offer;
    },
    async answer(answer: DesktopDescription) {
      await peer.setRemoteDescription({ type: "answer", sdp: answer.sdp });
      if (!closed) await addDesktopCandidates(peer, offer, answer);
    },
    ready(state: Ready, switching: boolean) {
      health = videoHealth();
      const receivers = peer.getTransceivers();
      const source = receivers.find(
        (t) => t.receiver.track.kind === "video" && (!state.mid || t.mid === state.mid),
      );
      if (!source) return lost();
      if (!video.srcObject || mid !== source.mid) {
        mid = source.mid;
        const audio = receivers.filter(
          (t) => t.receiver.track.kind === "audio" && t.currentDirection === "recvonly",
        );
        media = new MediaStream([source.receiver.track, ...audio.map((t) => t.receiver.track)]);
        video.srcObject = media;
        void video.play().catch(() => {});
      }
      pending = state;
      if (switching && video.requestVideoFrameCallback && frame === undefined) {
        frame = video.requestVideoFrameCallback(() => {
          frame = undefined;
          show();
        });
      }
      show();
    },
    send,
    async stats(pong: { time: number; encoded?: number; muted?: boolean }) {
      const now = performance.now();
      const report = await peer.getStats();
      const playback = video.getVideoPlaybackQuality?.();
      const presented = playback && playback.totalVideoFrames - playback.droppedVideoFrames;
      return health(report, pong, presented, now, mid);
    },
    close() {
      closed = true;
      clearTimeout(disconnected);
      video.removeEventListener("loadeddata", show);
      video.removeEventListener("playing", show);
      video.removeEventListener("resize", show);
      if (frame !== undefined) video.cancelVideoFrameCallback(frame);
      peer.close();
      media.getTracks().forEach((t) => t.stop());
      if (video.srcObject === media) video.srcObject = null;
    },
  };
}
