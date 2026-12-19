import RFB from "@novnc/novnc";
import { native, post } from "./mobileBridge";

// This document only speaks the system screen-sharing protocol. It never
// receives the pairing grant or a bridge to the host's HTTP API.
let client: RFB | undefined;
let waiting = false;

function close(error?: string) {
  const current = client;
  client = undefined;
  waiting = false;
  current?.disconnect();
  if (error) post({ type: "error", error });
}

function connect(endpoint: string) {
  const url = new URL(endpoint);
  if (client || url.protocol !== "ws:" || url.hostname !== "127.0.0.1" ||
      url.pathname !== "/screen" || !url.port || !url.searchParams.has("token")) {
    throw new Error("desktop_network");
  }
  const rfb = new RFB(document.querySelector("#screen")!, endpoint, {
    shared: true, wsProtocols: ["binary"],
  });
  client = rfb;
  rfb.viewOnly = true;
  rfb.scaleViewport = true;
  rfb.showDotCursor = true;
  rfb.addEventListener("credentialsrequired", (event) => {
    if (client !== rfb || waiting) return;
    const types = (event as CustomEvent<{ types: string[] }>).detail.types;
    waiting = true;
    post({ type: "credentials", username: types.includes("username") });
  });
  rfb.addEventListener("securityfailure", () => {
    if (client === rfb) close("desktop_auth");
  });
  rfb.addEventListener("disconnect", () => {
    if (client === rfb) close("desktop_stopped");
  });
  rfb.addEventListener("connect", () => {
    if (client === rfb) post({ type: "ready", control: true, system: true });
  });
}

const keys: Record<string, number> = {
  Escape: 0xff1b, Tab: 0xff09, Enter: 0xff0d, Backspace: 0xff08, MetaLeft: 0xffeb,
  KeyC: 0x63, KeyV: 0x76, KeyZ: 0x7a,
};

native.desktopAction = (action, value) => {
  try {
    if (action === "connect") return connect(String(value));
    if (!client) return;
    if (action === "close") return close();
    if (action === "credentials" && waiting && value && typeof value === "object") {
      waiting = false;
      client.sendCredentials(value);
    } else if (action === "control") {
      client.viewOnly = value !== true;
    } else if (action === "text" && typeof value === "string") {
      for (const ch of value) {
        const code = ch.codePointAt(0)!;
        client.sendKey(ch === "\n" ? keys.Enter : code < 256 ? code : 0x01000000 + code, null);
      }
    } else if (action === "shortcut" && Array.isArray(value)) {
      const codes = value.filter((code) => Object.hasOwn(keys, code));
      for (const code of codes) client.sendKey(keys[code], code, true);
      for (const code of codes.reverse()) client.sendKey(keys[code], code, false);
    }
  } catch {
    close("desktop_network");
  }
};
window.onpagehide = () => close();
post({ type: "screen" });
