import { addDesktopCandidates, localDescription, type DesktopDescription } from "../../shared/desktopRTC.ts";
import { videoLimits, type Quality } from "../../shared/desktopQuality.ts";

export function desktopSender(
  iceServers: RTCIceServer[] | undefined,
  receive: (raw: unknown, fast: boolean) => void,
  lost: () => void,
  reset: () => void,
) {
  const pc = new RTCPeerConnection({ bundlePolicy: "max-bundle", iceServers });
  let command: RTCDataChannel | undefined;
  let pointer: RTCDataChannel | undefined;
  let slots: RTCRtpTransceiver[] = [];
  let sender: RTCRtpSender | undefined;
  let source: MediaStreamTrack;
  let paused = false;
  let closed = false;
  let updates = Promise.resolve();

  // Track changes and getParameters / setParameters transactions must not
  // overlap. Run each change against the monitor selected by its predecessor.
  function update(change: () => Promise<void>) {
    updates = updates
      .then(() => {
        if (!closed) return change();
      })
      .catch(() => {
        if (!closed) lost();
      });
    return updates;
  }

  pc.ondatachannel = ({ channel }) => {
    const fast = channel.label === "pointer";
    if (fast ? pointer : channel.label !== "control" || command) {
      channel.close();
      return;
    }
    if (fast) pointer = channel;
    else {
      command = channel;
      channel.onclose = () => {
        if (!closed) lost();
      };
    }
    channel.onmessage = (event) => {
      if (!closed) receive(event.data, fast);
    };
  };
  pc.onconnectionstatechange = () => {
    if (closed) return;
    if (pc.connectionState === "disconnected") reset();
    if (["failed", "closed"].includes(pc.connectionState)) lost();
  };

  return {
    get connected() {
      return command?.readyState === "open" && pc.connectionState === "connected";
    },
    get mid() {
      return slots.find((slot) => slot.sender === sender)?.mid;
    },
    async answer(
      offer: DesktopDescription,
      video: MediaStreamTrack,
      index: number,
      audio?: MediaStreamTrack,
    ) {
      await pc.setRemoteDescription({ type: "offer", sdp: offer.sdp });
      // Reserve a distinct receiving track per monitor. Only one sender
      // actually has a capture track, even when several are negotiated.
      slots = pc.getTransceivers().filter((t) => t.receiver.track.kind === "video");
      for (const slot of slots) slot.direction = "sendonly";
      sender = (slots[index] ?? slots[0]).sender;
      source = video;
      await sender.replaceTrack(video);
      if (audio) pc.addTrack(audio, new MediaStream([audio]));
      const answer = await localDescription(pc, await pc.createAnswer());
      await addDesktopCandidates(pc, answer, offer);
      return answer;
    },
    send(message: object) {
      if (closed || command?.readyState !== "open") return;
      try {
        command.send(JSON.stringify(message));
      } catch {
        lost();
      }
    },
    replace(track: MediaStreamTrack, index: number) {
      return update(async () => {
        const target = slots[index]?.sender ?? slots.find((slot) => slot.sender !== sender)?.sender ?? sender;
        if (target !== sender && sender?.track) await sender.replaceTrack(null);
        sender = target;
        source = track;
        if (!paused) await sender?.replaceTrack(source);
      });
    },
    async encoded() {
      const report = await sender?.getStats();
      let count: number | undefined;
      report?.forEach((stat) => {
        if (stat.type === "outbound-rtp" && typeof stat.framesEncoded === "number")
          count = stat.framesEncoded;
      });
      return count;
    },
    tune(quality: Quality, relay: boolean, weak: boolean, pause: boolean) {
      return update(async () => {
        paused = pause;
        if (!sender) return;
        // A disabled track still publishes black frames. Detach it while
        // paused so a stale black frame cannot be presented on resume.
        const track = paused ? null : source;
        if (sender.track !== track) await sender.replaceTrack(track);
        if (!track || closed) return;
        const params = sender.getParameters();
        if (!params.encodings?.length) return;
        const { width = 0, height = 0 } = track.getSettings();
        Object.assign(params.encodings[0], videoLimits(quality, relay, weak, width, height));
        params.degradationPreference = "maintain-resolution";
        // An unsupported encoder preference must not end a working stream.
        await sender.setParameters(params).catch(() => {});
      });
    },
    close() {
      closed = true;
      pc.close();
    },
  };
}
