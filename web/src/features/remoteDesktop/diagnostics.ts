import { linkPressure } from "../../../../desktop/src/shared/desktopQuality.ts";

export type LinkStats = {
  route: "direct" | "relay" | "pictures" | "connected";
  ms: number;
  width?: number;
  height?: number;
  fps?: number;
  kbps?: number;
  codec?: string;
  loss?: number;
};

export function linkDetails(s: LinkStats) {
  return [
    s.width && s.height ? `${s.width}×${s.height}` : "",
    s.fps != null ? `${s.fps} fps` : "",
    s.kbps != null ? `${s.kbps} kbps` : "",
    s.codec,
  ]
    .filter(Boolean)
    .join(" · ");
}

type Sample = {
  id: string;
  timestamp: number;
  bytesReceived: number;
  framesDecoded: number;
  packetsReceived?: number;
  packetsLost?: number;
};

export function rates(current: Sample, last?: Sample) {
  if (
    !last ||
    current.id !== last.id ||
    current.timestamp <= last.timestamp ||
    current.bytesReceived < last.bytesReceived ||
    current.framesDecoded < last.framesDecoded
  )
    return {};
  const elapsed = current.timestamp - last.timestamp;
  const received = (current.packetsReceived ?? 0) - (last.packetsReceived ?? 0);
  const lost = Math.max(0, (current.packetsLost ?? 0) - (last.packetsLost ?? 0));
  return {
    kbps: Math.round(((current.bytesReceived - last.bytesReceived) * 8) / elapsed),
    fps: Math.round(((current.framesDecoded - last.framesDecoded) * 1000) / elapsed),
    loss:
      current.packetsLost != null && last.packetsLost != null && received + lost >= 20
        ? lost / (received + lost)
        : undefined,
  };
}

// Screen sharing can legitimately produce no new frame for a long time.
// Require evidence from both ends before calling an idle desktop frozen.
export function videoHealth() {
  let previous: Sample | undefined;
  let encoded: number | undefined;
  let presented: number | undefined;
  let failures = 0;
  const pressure = linkPressure();
  return (
    report: RTCStatsReport,
    pong: { time: number; encoded?: number; muted?: boolean },
    shown: number | undefined,
    now: number,
    mid?: string | null,
  ) => {
    let pair: RTCIceCandidatePairStats | undefined;
    let video: (RTCInboundRtpStreamStats & Sample) | undefined;
    report.forEach((item) => {
      if (item.type === "transport" && item.selectedCandidatePairId)
        pair = report.get(item.selectedCandidatePairId) ?? pair;
      if (!pair && item.type === "candidate-pair" && item.nominated && item.state === "succeeded")
        pair = item;
      if (
        item.type === "inbound-rtp" &&
        (!mid || !item.mid || item.mid === mid) &&
        (item.kind ?? item.mediaType) === "video" &&
        item.framesDecoded != null
      )
        video = item;
    });
    const types = pair
      ? [pair.localCandidateId, pair.remoteCandidateId].map((id) => report.get(id)?.candidateType)
      : [];
    const link: LinkStats = {
      route: types.includes("relay")
        ? "relay"
        : types.length && types.every(Boolean)
          ? "direct"
          : "connected",
      ms: Math.max(
        0,
        Math.round(pair?.currentRoundTripTime != null ? pair.currentRoundTripTime * 1000 : now - pong.time),
      ),
    };
    let stalled = !!pong.muted;
    if (video) {
      const sample = video;
      Object.assign(link, rates(sample, previous), {
        width: sample.frameWidth,
        height: sample.frameHeight,
        codec: sample.codecId && report.get(sample.codecId)?.mimeType?.split("/")[1],
      });
      if (previous?.id === sample.id) {
        const sending = encoded != null && pong.encoded != null && pong.encoded > encoded;
        const decoding = sample.framesDecoded > previous.framesDecoded;
        stalled ||= (sending && !decoding) || (decoding && shown != null && shown === presented);
      }
      previous = sample;
    }
    presented = shown;
    encoded = pong.encoded;
    failures = stalled ? failures + 1 : 0;
    return { link, weak: pressure(link.loss), frozen: failures >= 3 };
  };
}
