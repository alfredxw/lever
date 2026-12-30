export type PendingSecretSource = "inline" | "1password";

export type PendingSecret = {
  localId: string;
  name: string;
  source: PendingSecretSource;
  /** Held strictly in component RAM until send; never persisted to drafts or storage. */
  value: string;
  hint: string;
  provider?: string;
  /** Original pasted text, allowing a 1-click "Paste as plain text" undo. */
  originalText?: string;
};

const ONE_PASSWORD_REF_EXACT =
  /^op:\/\/[^/\r\n\x00]+\/[^/\r\n\x00]+(?:\/[^/\r\n\x00]+)+$/;

const PEM_BLOCK_PATTERN =
  /-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----[\s\S]+?-----END [A-Z0-9 ]*PRIVATE KEY-----/g;

type TokenRule = {
  name: string;
  provider: string;
  pattern: RegExp;
  minEntropyChars?: number;
};

// High-confidence credential patterns chosen to minimize false positives on code,
// UUIDs, Git SHAs, or ordinary docs snippets.
const TOKEN_RULES: TokenRule[] = [
  {
    name: "1PASSWORD_SECRET",
    provider: "1Password",
    pattern: /\bop:\/\/[^\s/\x00"'`<>]+\/[^\s/\x00"'`<>]+(?:\/[^\s/\x00"'`<>]+)+/g,
  },
  {
    name: "ANTHROPIC_API_KEY",
    provider: "Anthropic",
    pattern: /\bsk-ant-[A-Za-z0-9_-]{20,}/g,
    minEntropyChars: 6,
  },
  {
    name: "OPENROUTER_API_KEY",
    provider: "OpenRouter",
    pattern: /\bsk-or-v1-[A-Za-z0-9_-]{20,}/g,
    minEntropyChars: 6,
  },
  {
    name: "OPENAI_API_KEY",
    provider: "OpenAI",
    pattern: /\bsk-(?:proj-|svcacct-|admin-)?[A-Za-z0-9_-]{24,}/g,
    minEntropyChars: 7,
  },
  {
    name: "GITHUB_TOKEN",
    provider: "GitHub",
    pattern: /\b(?:github_pat_[A-Za-z0-9_]{22,}|gh[pousr]_[A-Za-z0-9_]{20,})/g,
    minEntropyChars: 6,
  },
  {
    name: "GITLAB_TOKEN",
    provider: "GitLab",
    pattern: /\bglpat-[A-Za-z0-9_-]{18,}/g,
    minEntropyChars: 6,
  },
  {
    name: "SLACK_TOKEN",
    provider: "Slack",
    pattern: /\bxox[baprs]-[A-Za-z0-9-]{16,}/g,
    minEntropyChars: 6,
  },
  {
    name: "AWS_ACCESS_KEY_ID",
    provider: "AWS",
    pattern: /\bAKIA[0-9A-Z]{16}\b/g,
    minEntropyChars: 6,
  },
  {
    name: "GOOGLE_API_KEY",
    provider: "Google",
    pattern: /\bAIza[0-9A-Za-z_-]{30,}/g,
    minEntropyChars: 7,
  },
  {
    name: "STRIPE_API_KEY",
    provider: "Stripe",
    pattern: /\b[sr]k_(?:live|test)_[0-9A-Za-z]{20,}/g,
    minEntropyChars: 6,
  },
];

const PLACEHOLDER_TOKENS =
  /(?:example|placeholder|your[_-]?key|dummy|fake|redacted|changeme|xxxxxx)/i;

function hasEnoughVariety(token: string, minUnique: number): boolean {
  const unique = new Set(token);
  return unique.size >= minUnique;
}

function isLikelyPlaceholder(token: string): boolean {
  if (PLACEHOLDER_TOKENS.test(token)) return true;
  if (/([A-Za-z0-9])\1{6,}/.test(token)) return true;
  return false;
}

export function isOnePasswordRef(raw: string): boolean {
  return ONE_PASSWORD_REF_EXACT.test(raw.trim());
}

export function deriveNameFromOnePasswordRef(ref: string): string {
  const parts = ref.trim().replace(/^op:\/\//, "").split("/").filter(Boolean);
  if (!parts.length) return "1PASSWORD_SECRET";
  let label = parts[parts.length - 1];
  if (
    parts.length >= 2 &&
    /^(?:credential|password|token|secret)$/i.test(label)
  ) {
    label = `${parts[parts.length - 2]}_${label}`;
  }
  const normalized = label
    .toUpperCase()
    .replace(/[^A-Z0-9]+/g, "_")
    .replace(/^_+|_+$/g, "")
    .slice(0, 48);
  return normalized || "1PASSWORD_SECRET";
}

export function inferSecretMeta(value: string): {
  name: string;
  provider?: string;
} {
  const trimmed = value.trim();
  if (isOnePasswordRef(trimmed)) {
    return {
      name: deriveNameFromOnePasswordRef(trimmed),
      provider: "1Password",
    };
  }
  if (
    trimmed.startsWith("-----BEGIN ") &&
    trimmed.includes("PRIVATE KEY-----")
  ) {
    return { name: "PRIVATE_KEY", provider: "Private Key" };
  }
  if (trimmed.startsWith("sk-ant-")) {
    return { name: "ANTHROPIC_API_KEY", provider: "Anthropic" };
  }
  if (trimmed.startsWith("sk-or-v1-")) {
    return { name: "OPENROUTER_API_KEY", provider: "OpenRouter" };
  }
  if (trimmed.startsWith("sk-proj-") || trimmed.startsWith("sk-")) {
    return { name: "OPENAI_API_KEY", provider: "OpenAI" };
  }
  if (/^(?:github_pat_|gh[pousr]_)/.test(trimmed)) {
    return { name: "GITHUB_TOKEN", provider: "GitHub" };
  }
  if (trimmed.startsWith("glpat-")) {
    return { name: "GITLAB_TOKEN", provider: "GitLab" };
  }
  if (/^xox[baprs]-/.test(trimmed)) {
    return { name: "SLACK_TOKEN", provider: "Slack" };
  }
  if (/^AKIA[0-9A-Z]{16}$/.test(trimmed)) {
    return { name: "AWS_ACCESS_KEY_ID", provider: "AWS" };
  }
  if (trimmed.startsWith("AIza")) {
    return { name: "GOOGLE_API_KEY", provider: "Google" };
  }
  if (/^[sr]k_(?:live|test)_/.test(trimmed)) {
    return { name: "STRIPE_API_KEY", provider: "Stripe" };
  }
  return { name: "SECRET" };
}

export function maskSecretHint(
  value: string,
  source: PendingSecretSource = "inline",
): string {
  const trimmed = value.trim();
  if (source === "1password" || isOnePasswordRef(trimmed)) {
    return trimmed.length > 64 ? `${trimmed.slice(0, 61)}…` : trimmed;
  }
  if (trimmed.startsWith("-----BEGIN ")) {
    return "PEM ••••";
  }
  if (trimmed.length < 12) {
    return "••••";
  }
  const tail = trimmed.slice(-4);
  for (const prefix of [
    "sk-ant-",
    "sk-proj-",
    "sk-or-v1-",
    "sk_",
    "rk_",
    "sk-",
    "github_pat_",
    "ghp_",
    "gho_",
    "ghu_",
    "ghs_",
    "ghr_",
    "glpat-",
    "xoxb-",
    "xoxp-",
    "AKIA",
    "AIza",
  ]) {
    if (trimmed.startsWith(prefix) && trimmed.length > prefix.length + 6) {
      return `${prefix}…${tail}`;
    }
  }
  return `••••${tail}`;
}

export function buildPendingSecret(input: {
  name?: string;
  source?: PendingSecretSource;
  value: string;
  originalText?: string;
}): PendingSecret {
  const trimmed = input.value.trim();
  const source: PendingSecretSource =
    input.source ?? (isOnePasswordRef(trimmed) ? "1password" : "inline");
  const inferred = inferSecretMeta(trimmed);
  const name = input.name?.trim() || inferred.name;
  return {
    localId:
      typeof crypto !== "undefined" && typeof crypto.randomUUID === "function"
        ? crypto.randomUUID()
        : `sec-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`,
    name,
    source,
    value: source === "1password" ? trimmed : input.value,
    hint: maskSecretHint(trimmed, source),
    provider: inferred.provider,
    originalText: input.originalText,
  };
}

type DetectedSpan = {
  start: number;
  end: number;
  name: string;
  provider?: string;
  source: PendingSecretSource;
  value: string;
};

/**
 * Inspects pasted text for high-confidence credentials (or 1Password `op://`
 * references). Recognized credentials become PendingSecret chips while all
 * surrounding draft text is preserved intact.
 */
export function detectPastedSecrets(text: string): {
  secrets: PendingSecret[];
  remainingText: string;
} {
  if (!text || text.length < 12 || text.length > 64 * 1024) {
    return { secrets: [], remainingText: text };
  }

  const trimmedWhole = text.trim();
  if (isOnePasswordRef(trimmedWhole)) {
    return {
      secrets: [
        buildPendingSecret({
          source: "1password",
          value: trimmedWhole,
          originalText: text,
        }),
      ],
      remainingText: "",
    };
  }

  const spans: DetectedSpan[] = [];
  const overlaps = (start: number, end: number) =>
    spans.some((s) => start < s.end && end > s.start);

  PEM_BLOCK_PATTERN.lastIndex = 0;
  for (const match of text.matchAll(PEM_BLOCK_PATTERN)) {
    const start = match.index ?? -1;
    if (start < 0) continue;
    const value = match[0];
    const end = start + value.length;
    if (!overlaps(start, end)) {
      spans.push({
        start,
        end,
        name: "PRIVATE_KEY",
        provider: "Private Key",
        source: "inline",
        value,
      });
    }
  }

  for (const rule of TOKEN_RULES) {
    rule.pattern.lastIndex = 0;
    for (const match of text.matchAll(rule.pattern)) {
      const start = match.index ?? -1;
      if (start < 0) continue;
      const value = match[0];
      const end = start + value.length;
      if (overlaps(start, end)) continue;
      if (rule.minEntropyChars) {
        if (isLikelyPlaceholder(value)) continue;
        if (!hasEnoughVariety(value, rule.minEntropyChars)) continue;
      }
      const isOP = rule.provider === "1Password";
      spans.push({
        start,
        end,
        name: isOP ? deriveNameFromOnePasswordRef(value) : rule.name,
        provider: rule.provider,
        source: isOP ? "1password" : "inline",
        value,
      });
    }
  }

  if (!spans.length) {
    return { secrets: [], remainingText: text };
  }

  spans.sort((a, b) => a.start - b.start);

  const secrets: PendingSecret[] = [];
  const seenValues = new Set<string>();
  const parts: string[] = [];
  let cursor = 0;

  for (const span of spans) {
    parts.push(text.slice(cursor, span.start));
    cursor = span.end;
    if (!seenValues.has(span.value)) {
      seenValues.add(span.value);
      secrets.push(
        buildPendingSecret({
          name: span.name,
          source: span.source,
          value: span.value,
          originalText: span.value,
        }),
      );
    }
  }
  parts.push(text.slice(cursor));

  const remainingText = parts
    .join("")
    .replace(/[ \t]{2,}/g, " ")
    .trim();

  return { secrets, remainingText };
}
