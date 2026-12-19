// Reserved for privacy transitions. Never an item in the monitor picker.
export const virtualScreen = "virtual";

export type DesktopNotice = "privacy" | "restore" | "window";

// Capture the WebRTC engine's own SDP intact. Candidates travel with the same
// authenticated request, but can be installed in stages without rewriting SDP.
export type DesktopDescription = {
  sdp: string;
  candidates?: RTCIceCandidateInit[];
};

// The viewer suspends input before the host drops the lease. The extra
// half second on the host covers delivery of an in-flight button release.
export const desktopTiming = {
  heartbeat: 2000,
  silent: 6000,
  pictureFresh: 3500,
  pictureRetry: 4000,
  recovery: 14000,
  hostDisconnect: 16000,
};

export async function localDescription(
  pc: RTCPeerConnection,
  description: RTCSessionDescriptionInit,
): Promise<DesktopDescription> {
  const candidates: RTCIceCandidateInit[] = [];
  const hasTURN = pc
    .getConfiguration()
    .iceServers?.some((s) =>
      [s.urls].flat().some((url) => /^turns?:/.test(url)),
    );
  let quiet: ReturnType<typeof setTimeout> | undefined;
  let deadline: ReturnType<typeof setTimeout> | undefined;
  let complete: () => void;
  const gathered = new Promise<void>((resolve) => {
    complete = resolve;
    deadline = setTimeout(resolve, 4000);
  });
  pc.onicecandidate = ({ candidate }) => {
    if (!candidate) return complete();
    if (!candidate.candidate) return;
    // A loopback STUN mapping only ever points back at the receiver. It
    // can stall otherwise viable LAN checks when a relay is on the same host.
    if (
      candidate.type === "srflx" &&
      (candidate.address?.startsWith("127.") || candidate.address === "::1")
    ) return;
    candidates.push(candidate.toJSON());
    // A disconnected VPN adapter can take seconds to finish probing. Once
    // both the direct and fallback paths have had time to respond, stop waiting.
    if (!hasTURN || candidate.type === "relay") {
      clearTimeout(quiet);
      quiet = setTimeout(complete, 250);
    }
  };
  try {
    await pc.setLocalDescription(description);
    if (pc.iceGatheringState !== "complete") await gathered;
    if (!description.sdp) throw new Error("desktop_network");
    return { sdp: description.sdp, candidates };
  } finally {
    pc.onicecandidate = null;
    clearTimeout(quiet);
    clearTimeout(deadline);
  }
}

export async function addDesktopCandidates(
  pc: RTCPeerConnection,
  local: DesktopDescription,
  remote: DesktopDescription,
) {
  const isRelay = (c: RTCIceCandidateInit) => /\btyp relay\b/.test(c.candidate ?? "");
  const relay = remote.candidates?.filter(isRelay) ?? [];
  const direct = remote.candidates?.filter((c) => !isRelay(c)) ?? [];
  async function add(list: RTCIceCandidateInit[]) {
    // An individual address may belong to an unsupported network interface.
    await Promise.allSettled(
      list.map((candidate) => pc.addIceCandidate(candidate)),
    );
  }
  // Relay allocations are isolated to the two endpoints. Checking a relay
  // against host addresses alone can fail ICE before the fallback timer fires.
  if (relay.length && (!direct.length || !local.candidates?.some((c) => !isRelay(c)))) {
    return add(relay);
  }
  await add(direct);
  if (!relay.length) return;
  // Give LAN and public direct candidates the first connectivity checks.
  // Keep the relay available if direct connectivity subsequently drops.
  const fallback = () => {
    if (pc.signalingState === "closed") return;
    if (["connected", "completed"].includes(pc.iceConnectionState)) {
      pc.addEventListener("iceconnectionstatechange", fallback, { once: true });
      return;
    }
    void add(relay);
  };
  // The other endpoint may be resolving our mDNS hostname. Both sides
  // need the same grace period or the faster side can nominate TURN early.
  const needsResolution = [...direct, ...(local.candidates ?? [])].some(
    (c) => c.candidate?.includes(".local "),
  );
  setTimeout(fallback, needsResolution ? 2000 : 900);
}
