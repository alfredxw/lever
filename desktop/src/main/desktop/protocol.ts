import type { DesktopDescription } from "../../shared/desktopRTC";
export type DesktopPolicy = {
  mode: "off" | "view" | "control";
  audio: boolean;
  system: boolean;
  lockOnDisconnect: boolean;
  allowPrivacy: boolean;
};
export type Command = DesktopDescription & {
  type: "policy" | "configure" | "offer" | "system" | "stop" | "disconnect" | "stream" | "ice";
  id: string;
  device: string;
  channel?: string;
  frames?: boolean;
  policy?: DesktopPolicy;
  iceServers?: RTCIceServer[];
};
export type Share = Command & {
  zh: boolean;
  input: boolean;
  audio: boolean;
  privacy?: "independent" | "overlay";
  displays: { id: string; source: string; name: string }[];
};
