import type { KeepAwakeSettings } from "../../api/types.gen.ts";

export type KeepAwakeModeValue = NonNullable<KeepAwakeSettings["mode"]>;

export const defaultKeepAwakeSettings: KeepAwakeSettings = {
  enabled: true,
  mode: "remote_ac",
};

export function resolveKeepAwakeMode(
  settings?: KeepAwakeSettings | null,
): KeepAwakeModeValue {
  const mode = settings?.mode;
  if (
    mode === "off" ||
    mode === "active" ||
    mode === "remote_ac" ||
    mode === "always"
  ) {
    return mode;
  }
  return settings?.enabled === false ? "off" : "remote_ac";
}

export function nextTrayKeepAwakeMode(
  settings?: KeepAwakeSettings | null,
): KeepAwakeModeValue {
  const mode = resolveKeepAwakeMode(settings);
  if (mode === "always") {
    return "remote_ac";
  }
  if (settings?.active) {
    return mode === "remote_ac" ? "active" : "off";
  }
  return "always";
}
