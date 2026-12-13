import type { NotificationInlineApproval } from "./contract";

const MAX_INLINE_DETAIL_CHARS = 180;
const MAX_INLINE_DETAIL_LINES = 3;

const HIGH_RISK_PATTERNS: readonly RegExp[] = [
  /(?:^|[\s;&|`(])rm\s+-[^\n]*(?:r|f)/i,
  /(?:^|[\s;&|`(])rmdir\b/i,
  /(?:^|[\s;&|`(])(?:sudo|doas|su)\s+/i,
  /(?:^|[\s;&|`(])(?:mkfs|fdisk|dd\s+if=|diskutil\s+erase)/i,
  />\s*\/dev\/(?:sd|nvme|disk|rdisk)/i,
  /(?:^|[\s;&|`(])chmod\s+-R\s+777\b/i,
  /(?:^|[\s;&|`(])chown\s+-R\b/i,
  /\b(?:drop\s+(?:table|database|schema)|truncate\s+table)\b/i,
  /\bdelete\s+from\s+\S+\s*(?:;|$)/i,
  /\bgit\s+(?:push\s+[^\n]*(?:--force(?:-with-lease)?\b|-f\b)|reset\s+--hard\b|clean\s+-[^\n]*f)/i,
  /\b(?:kubectl|helm)\s+delete\b/i,
  /\bterraform\s+destroy\b/i,
  /\bdocker\s+(?:system\s+prune|rm\s+-f)\b/i,
  /(?:--target(?:=|\s+)(?:prod|production)\b|--prod(?:uction)?\b)/i,
  /\b(?:curl|wget)\b[^\n]*\|\s*(?:sh|bash|zsh|python\d*|node)\b/i,
  /(?:^|[\s;&|`(])(?:shutdown|reboot|halt|poweroff|kill\s+-9|killall|pkill)\b/i,
];

/**
 * Determines whether a pending approval request is safe to expose direct
 * OS-level "Allow / Deny" buttons on a desktop notification.
 * High-risk commands, long/multiline payloads, custom multi-option prompts,
 * and read-only remote nodes are intentionally excluded so the user opens the
 * in-app Option D Attention Inbox to inspect context first.
 */
export function isSafeForInlineDesktopApproval(
  input: NotificationInlineApproval | undefined,
): input is NotificationInlineApproval {
  if (!input || typeof input.requestId !== "string" || !input.requestId.trim()) {
    return false;
  }
  if (input.canControl === false || input.hasCustomOptions === true) {
    return false;
  }
  const detail = (input.detail ?? "").trim();
  if (detail.length > MAX_INLINE_DETAIL_CHARS) {
    return false;
  }
  if (detail && detail.split(/\r?\n/).length > MAX_INLINE_DETAIL_LINES) {
    return false;
  }
  for (const pattern of HIGH_RISK_PATTERNS) {
    if (pattern.test(detail)) {
      return false;
    }
  }
  return true;
}

export function escapeXml(raw: string): string {
  return raw
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&quot;")
    .replace(/'/g, "&apos;");
}

export function buildWindowsApprovalToastXml(params: {
  title: string;
  body: string;
  allowLabel: string;
  denyLabel: string;
}): string {
  const title = escapeXml(params.title);
  const body = escapeXml(params.body);
  const allow = escapeXml(params.allowLabel);
  const deny = escapeXml(params.denyLabel);
  return [
    `<toast>`,
    `  <visual>`,
    `    <binding template="ToastGeneric">`,
    `      <text>${title}</text>`,
    `      <text>${body}</text>`,
    `    </binding>`,
    `  </visual>`,
    `  <actions>`,
    `    <action content="${allow}" arguments="lever-action:allow" activationType="foreground" />`,
    `    <action content="${deny}" arguments="lever-action:deny" activationType="foreground" />`,
    `  </actions>`,
    `</toast>`,
  ].join("");
}
