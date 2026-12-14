import {
  MaxTerminalCommandBytes,
  MaxTerminalCwdBytes,
  MaxTerminalSnippetBytes,
  type Reference,
  type TerminalSnippet,
} from "../../api/types.gen.ts";

const textEncoder = new TextEncoder();

const SENSITIVE_PATTERNS: readonly RegExp[] = [
  /\bauthorization:\s*(?:bearer|basic)\s+\S{8,}/i,
  /\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{20,}\b/,
  /\bgithub_pat_[A-Za-z0-9_]{20,}\b/,
  /\bsk-(?:ant-|proj-)?[A-Za-z0-9_-]{20,}\b/,
  /\bAKIA[0-9A-Z]{16}\b/,
  /-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----/,
  /\b[A-Z0-9_]*(?:API_KEY|SECRET_KEY|ACCESS_TOKEN|AUTH_TOKEN|PRIVATE_KEY|PASSWORD)\s*=\s*["']?[A-Za-z0-9_./+:-]{12,}["']?/i,
];

export function detectSensitiveTerminalText(text: string): boolean {
  if (!text) return false;
  return SENSITIVE_PATTERNS.some((pattern) => pattern.test(text));
}

export function normalizeTerminalSnippetText(raw: string): string {
  const normalized = raw.replace(/\r\n/g, "\n").replace(/\r/g, "\n");
  const lines = normalized.split("\n").map((line) => line.replace(/[ \t]+$/g, ""));
  let start = 0;
  while (start < lines.length && lines[start] === "") start += 1;
  let end = lines.length;
  while (end > start && lines[end - 1] === "") end -= 1;
  return start < end ? lines.slice(start, end).join("\n") : "";
}

export function countLines(text: string): number {
  if (!text) return 0;
  return text.split("\n").length;
}

function truncateChars(value: string, maxChars: number): string {
  const chars = Array.from(value);
  if (chars.length <= maxChars) return value;
  return `${chars.slice(0, maxChars - 1).join("")}…`;
}

function truncateUtf8(value: string, maxBytes: number): string {
  if (textEncoder.encode(value).byteLength <= maxBytes) return value;
  let out = "";
  let bytes = 0;
  for (const ch of value) {
    const chBytes = textEncoder.encode(ch).byteLength;
    if (bytes + chBytes > maxBytes) break;
    out += ch;
    bytes += chBytes;
  }
  return out;
}

export function cwdBasename(cwd?: string): string {
  if (!cwd) return "";
  const cleaned = cwd.replace(/[\\/]+$/, "");
  if (!cleaned) return "";
  const idx = Math.max(cleaned.lastIndexOf("/"), cleaned.lastIndexOf("\\"));
  return idx >= 0 ? cleaned.slice(idx + 1) : cleaned;
}

export function formatTerminalReferenceName(input: {
  command?: string;
  exitCode?: number;
  cwd?: string;
  lines: number;
  fallbackLabel: string;
  formatLines: (lines: number) => string;
}): string {
  const cmd = input.command?.trim();
  if (cmd) {
    const shortCmd = truncateChars(cmd, 34);
    if (typeof input.exitCode === "number" && input.exitCode !== 0) {
      return `${shortCmd} · exit ${input.exitCode}`;
    }
    return `${shortCmd} · ${input.formatLines(input.lines)}`;
  }
  const dir = cwdBasename(input.cwd);
  const head = dir ? truncateChars(dir, 24) : input.fallbackLabel;
  if (typeof input.exitCode === "number" && input.exitCode !== 0) {
    return `${head} · exit ${input.exitCode}`;
  }
  return `${head} · ${input.formatLines(input.lines)}`;
}

export type TerminalChatContext =
  | { kind: "reference"; reference: Reference; prefillText?: string }
  | { kind: "file"; file: File; prefillText?: string };

export function buildTerminalChatContext(input: {
  terminalId?: string;
  cwd?: string;
  command?: string;
  exitCode?: number;
  text: string;
  lines?: number;
  truncated?: boolean;
  sensitiveHint?: boolean;
  fallbackLabel: string;
  formatLines: (lines: number) => string;
  prefillText?: string;
}): TerminalChatContext | null {
  const cleaned = normalizeTerminalSnippetText(input.text);
  if (!cleaned) return null;

  const bytes = textEncoder.encode(cleaned).byteLength;
  if (bytes > MaxTerminalSnippetBytes) {
    const headerLines: string[] = [];
    if (input.cwd) headerLines.push(`# cwd: ${input.cwd}`);
    if (input.command) headerLines.push(`# command: ${input.command}`);
    if (typeof input.exitCode === "number") {
      headerLines.push(`# exit-code: ${input.exitCode}`);
    }
    const content = headerLines.length
      ? `${headerLines.join("\n")}\n\n${cleaned}\n`
      : `${cleaned}\n`;
    return {
      kind: "file",
      file: new File([content], "terminal-output.txt", { type: "text/plain" }),
      prefillText: input.prefillText,
    };
  }

  const lines = input.lines && input.lines > 0 ? input.lines : countLines(cleaned);
  const command = input.command
    ? truncateUtf8(input.command.replace(/[\r\n\0]+/g, " ").trim(), MaxTerminalCommandBytes)
    : undefined;
  const cwd = input.cwd
    ? truncateUtf8(input.cwd.replace(/[\r\n\0]+/g, "").trim(), MaxTerminalCwdBytes)
    : undefined;
  const sensitiveHint =
    input.sensitiveHint ?? detectSensitiveTerminalText(cleaned);

  const terminal: TerminalSnippet = {
    ...(input.terminalId ? { terminalId: input.terminalId.slice(0, 128) } : {}),
    ...(cwd ? { cwd } : {}),
    ...(command ? { command } : {}),
    ...(typeof input.exitCode === "number" ? { exitCode: input.exitCode } : {}),
    text: cleaned,
    lines,
    ...(input.truncated ? { truncated: true } : {}),
    ...(sensitiveHint ? { sensitiveHint: true } : {}),
  };

  const name = formatTerminalReferenceName({
    command,
    exitCode: input.exitCode,
    cwd,
    lines,
    fallbackLabel: input.fallbackLabel,
    formatLines: input.formatLines,
  });

  return {
    kind: "reference",
    reference: {
      kind: "terminalOutput",
      name,
      path: "",
      terminal,
    },
    prefillText: input.prefillText,
  };
}
