import type { Rectangle } from "electron";

// Physical DOM codes, macOS virtual key codes, Windows virtual key codes.
const keys = new Map<string, [number, number]>();
function row(names: string[], mac: number[], win: number[]) {
  names.forEach((name, i) => keys.set(name, [mac[i], win[i]]));
}
const range = (start: number, count: number) =>
  Array.from({ length: count }, (_, i) => start + i);
row(
  [..."ABCDEFGHIJKLMNOPQRSTUVWXYZ"].map((c) => "Key" + c),
  [
    0, 11, 8, 2, 14, 3, 5, 4, 34, 38, 40, 37, 46, 45, 31, 35, 12, 15, 1, 17, 32,
    9, 13, 7, 16, 6,
  ],
  range(65, 26),
);
row(
  range(0, 10).map((i) => "Digit" + i),
  [29, 18, 19, 20, 21, 23, 22, 26, 28, 25],
  range(48, 10),
);
row(
  range(1, 12).map((i) => "F" + i),
  [122, 120, 99, 118, 96, 97, 98, 100, 101, 109, 103, 111],
  range(112, 12),
);
row(
  [
    "Enter",
    "Escape",
    "Space",
    "Tab",
    "Backspace",
    "Delete",
    "Home",
    "End",
    "PageUp",
    "PageDown",
    "ArrowLeft",
    "ArrowRight",
    "ArrowUp",
    "ArrowDown",
  ],
  [36, 53, 49, 48, 51, 117, 115, 119, 116, 121, 123, 124, 126, 125],
  [13, 27, 32, 9, 8, 46, 36, 35, 33, 34, 37, 39, 38, 40],
);
row(
  [
    "ShiftLeft",
    "ShiftRight",
    "ControlLeft",
    "ControlRight",
    "AltLeft",
    "AltRight",
    "MetaLeft",
    "MetaRight",
  ],
  [56, 60, 59, 62, 58, 61, 55, 54],
  [160, 161, 162, 163, 164, 165, 91, 92],
);
row(
  [
    "Minus",
    "Equal",
    "BracketLeft",
    "BracketRight",
    "Backslash",
    "Semicolon",
    "Quote",
    "Backquote",
    "Comma",
    "Period",
    "Slash",
  ],
  [27, 24, 33, 30, 42, 41, 39, 50, 43, 47, 44],
  [189, 187, 219, 221, 220, 186, 222, 192, 188, 190, 191],
);

export type NativeEvent = {
  kind: "move" | "button" | "key" | "wheel" | "text" | "lock";
  x?: number;
  y?: number;
  down?: boolean;
  code?: number;
  clicks?: number;
  flags?: number;
  text?: string;
};

const normalized = (n: unknown): n is number =>
  typeof n === "number" && n >= 0 && n <= 1;
const scroll = (n: number) => Math.max(-1200, Math.min(1200, Math.round(n)));

// Only release buttons/keys pressed by this peer. A disconnect, permission
// change, or lost focus must not leave a modifier or drag on the host.
export function inputSession(
  mac: boolean,
  bounds: Rectangle,
  post: (event: NativeEvent) => void,
) {
  const held = new Set<string>();
  const buttons = new Set<number>();
  let point = { x: bounds.x, y: bounds.y };
  let lastClick = { time: 0, button: -1, x: 0, y: 0, clicks: 0 };
  const flags = () => {
    let mask = 0;
    for (const key of held) {
      if (key.startsWith("Shift")) mask |= 1 << 17;
      if (key.startsWith("Control")) mask |= 1 << 18;
      if (key.startsWith("Alt")) mask |= 1 << 19;
      if (key.startsWith("Meta")) mask |= 1 << 20;
    }
    return mask;
  };
  function key(code: string, down: boolean) {
    const pair = keys.get(code);
    if (!pair || (!down && !held.has(code))) return;
    if (down) held.add(code);
    else held.delete(code);
    post({ kind: "key", code: pair[mac ? 0 : 1], down, flags: flags() });
  }
  function button(code: number, down: boolean) {
    if (buttons.has(code) === down) return;
    if (down) {
      buttons.add(code);
      const time = Date.now();
      const multi =
        lastClick.button === code &&
        time - lastClick.time < 450 &&
        Math.hypot(point.x - lastClick.x, point.y - lastClick.y) < 5;
      lastClick = {
        ...point,
        button: code,
        time,
        clicks: multi ? (lastClick.clicks % 3) + 1 : 1,
      };
    } else buttons.delete(code);
    post({
      kind: "button",
      ...point,
      code,
      down,
      clicks: lastClick.clicks,
      flags: flags(),
    });
  }
  function reset() {
    for (const code of buttons) button(code, false);
    for (const code of Array.from(held).reverse()) key(code, false);
  }
  function handle(raw: unknown) {
    if (!raw || typeof raw !== "object") return;
    const m = raw as Record<string, unknown>;
    switch (m.type) {
      case "reset":
        reset();
        break;
      case "key":
        if (typeof m.code === "string" && typeof m.down === "boolean")
          key(m.code, m.down);
        break;
      case "text":
        if (
          typeof m.text === "string" &&
          m.text.length &&
          m.text.length <= 4096 &&
          !m.text.includes("\0")
        )
          post({ kind: "text", text: m.text });
        break;
      case "wheel":
        if (
          typeof m.dx === "number" &&
          typeof m.dy === "number" &&
          Number.isFinite(m.dx) &&
          Number.isFinite(m.dy)
        )
          post({
            kind: "wheel",
            x: scroll(m.dx),
            y: scroll(m.dy),
            flags: flags(),
          });
        break;
      case "move":
      case "button":
        if (!normalized(m.x) || !normalized(m.y)) return;
        point = {
          x: bounds.x + Math.round(m.x * (bounds.width - 1)),
          y: bounds.y + Math.round(m.y * (bounds.height - 1)),
        };
        if (m.type === "move") {
          post({
            kind: "move",
            ...point,
            code: buttons.values().next().value ?? -1,
            flags: flags(),
          });
        } else if (
          (m.button === 0 || m.button === 1 || m.button === 2) &&
          typeof m.down === "boolean"
        ) {
          button(m.button, m.down);
        }
        break;
    }
  }
  // Issued by the local session owner only. Never take a lock request from
  // an incoming event. macOS uses its Control-Command-Q screen shortcut.
  function lock() {
    if (!mac) {
      post({ kind: "lock" });
      return;
    }
    key("ControlLeft", true);
    key("MetaLeft", true);
    key("KeyQ", true);
    reset();
  }
  return { handle, reset, lock };
}
