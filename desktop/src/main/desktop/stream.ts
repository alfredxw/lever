import type { WebContents } from "electron";
import WebSocket from "ws";

// Only the main process can authenticate to the loopback server. Route this
// media socket to one isolated sharing preload, never the app renderer.
export function desktopStream(wc: WebContents) {
  let active: { key: string; socket: WebSocket } | undefined;
  wc.ipc.on("desktop:stream", (_, key: string, data: string | Uint8Array) => {
    if (!active || active.key !== key) return;
    const { socket } = active;
    if (socket.readyState !== WebSocket.OPEN) return;
    if (socket.bufferedAmount > 1 << 20) socket.terminate();
    else socket.send(data);
  });
  function close() {
    if (!active) return;
    const { key, socket } = active;
    active = undefined;
    // Release held input as soon as the old path is retired, even when
    // the replacement socket takes several seconds to open.
    if (!wc.isDestroyed()) wc.send("desktop:stream", key, null);
    socket.terminate();
  }
  function open(key: string, url: URL, headers: Record<string, string>) {
    close();
    const socket = new WebSocket(url, {
      headers: { ...headers, "X-Lever-Desktop-Stream": key },
      handshakeTimeout: 4000,
      maxPayload: 128 << 10,
      perMessageDeflate: false,
    });
    active = { key, socket };
    const emit = (data?: string | null) => {
      if (active?.socket === socket && !wc.isDestroyed()) wc.send("desktop:stream", key, data);
    };
    socket.on("open", () => emit());
    socket.on("message", (raw) => emit(raw.toString()));
    socket.on("error", () => socket.terminate());
    socket.on("close", () => {
      emit(null);
      if (active?.socket === socket) active = undefined;
    });
  }
  function ice(servers: RTCIceServer[]) {
    if (active && !wc.isDestroyed()) wc.send("desktop:ice", servers);
  }
  return { open, close, ice };
}
