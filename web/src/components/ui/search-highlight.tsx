import type { ReactNode } from "react";

const WORD_CHAR = /[\p{L}\p{N}_]/u;

function isWordBoundary(text: string, start: number, end: number): boolean {
  if (start > 0) {
    const prev = Array.from(text.slice(0, start)).at(-1);
    if (prev && WORD_CHAR.test(prev)) return false;
  }
  if (end < text.length) {
    const next = Array.from(text.slice(end))[0];
    if (next && WORD_CHAR.test(next)) return false;
  }
  return true;
}

export function SearchHighlight({
  text,
  query,
  caseSensitive = false,
  wholeWord = false,
  regex = false,
}: {
  text: string;
  query: string;
  caseSensitive?: boolean;
  wholeWord?: boolean;
  regex?: boolean;
}) {
  if (!query) return text;
  const source = regex ? query : query.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  let re: RegExp;
  try {
    re = new RegExp(source, `gu${caseSensitive ? "" : "i"}`);
  } catch {
    return text;
  }
  const parts: ReactNode[] = [];
  let last = 0;
  let match: RegExpExecArray | null;
  while ((match = re.exec(text)) !== null) {
    const start = match.index;
    const end = start + match[0].length;
    if (match[0].length === 0) {
      re.lastIndex += 1;
      continue;
    }
    if (wholeWord && !isWordBoundary(text, start, end)) {
      re.lastIndex = start + 1;
      continue;
    }
    if (start > last) parts.push(text.slice(last, start));
    parts.push(<mark key={start}>{match[0]}</mark>);
    last = end;
  }
  if (parts.length === 0) return text;
  if (last < text.length) parts.push(text.slice(last));
  return <>{parts}</>;
}
