export const chatFontSizes = [13, 14, 15, 16, 18] as const;
export type ChatFontSize = (typeof chatFontSizes)[number];

export const chatWidths = ["comfortable", "wide", "full"] as const;
export type ChatWidth = (typeof chatWidths)[number];

export const WIDE_CODE_MIN_CHARS = 86;
export const WIDE_CODE_MAX_WIDTH_PX = 1040;

export function resolveChatContentWidth(
  width: ChatWidth,
  fontSize: ChatFontSize,
): string {
  if (width === "wide") return "1100px";
  if (width === "full") return "none";
  // Scale comfortable reading measure (~50em prose + 32px gutters) with
  // the active chat font size so characters per line stay balanced.
  const px = Math.min(940, Math.max(680, Math.round(fontSize * 50 + 32)));
  return `${px}px`;
}

export function longestLineChars(text: string): number {
  let max = 0;
  let start = 0;
  for (let i = 0; i <= text.length; i++) {
    if (i === text.length || text.charCodeAt(i) === 10) {
      const len = i - start;
      if (len > max) max = len;
      start = i + 1;
    }
  }
  return max;
}

export function resolveWideCodeWidthPx(
  code: string,
  wrap: boolean,
): number | undefined {
  if (wrap) return undefined;
  const maxChars = longestLineChars(code);
  if (maxChars < WIDE_CODE_MIN_CHARS) return undefined;
  return Math.min(WIDE_CODE_MAX_WIDTH_PX, Math.round(maxChars * 7.4 + 76));
}
