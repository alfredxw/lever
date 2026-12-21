export type ForgeKind = "github" | "gitlab";

export function resolveForgeKind(
  provider?: string,
  providerKind?: string,
): ForgeKind {
  if (providerKind === "github" || providerKind === "gitlab") {
    return providerKind;
  }
  const normalized = provider?.trim().toLowerCase() ?? "";
  if (normalized === "github") return "github";
  if (normalized === "gitlab") return "gitlab";
  if (normalized.includes("/")) return "gitlab";
  return "github";
}

export function resolveForgePlatformName(
  provider?: string,
  providerKind?: string,
  providerName?: string,
): string {
  const explicit = providerName?.trim();
  if (explicit) return explicit;
  const normalized = provider?.trim() ?? "";
  if (normalized.toLowerCase() === "github") return "GitHub";
  if (normalized.toLowerCase() === "gitlab") return "GitLab";
  if (normalized.includes("/")) {
    const contrib = normalized.split("/").pop()?.trim();
    if (contrib) {
      return contrib.charAt(0).toUpperCase() + contrib.slice(1);
    }
  }
  return resolveForgeKind(provider, providerKind) === "gitlab"
    ? "GitLab"
    : "GitHub";
}

export function formatChangeRequestRef(
  number: number,
  provider?: string,
  providerKind?: string,
): string {
  return resolveForgeKind(provider, providerKind) === "gitlab"
    ? `MR !${number}`
    : `PR #${number}`;
}

export function formatForgeSourceLabel(
  provider?: string,
  providerKind?: string,
  providerName?: string,
): string {
  const platform = resolveForgePlatformName(provider, providerKind, providerName);
  const shortKind =
    resolveForgeKind(provider, providerKind) === "gitlab" ? "MR" : "PR";
  return `${platform} ${shortKind}`;
}

export function formatForgeBadge(
  provider?: string,
  providerKind?: string,
  providerName?: string,
  number?: number,
): string {
  if (!provider) return "";
  const platform = resolveForgePlatformName(provider, providerKind, providerName);
  if (number && number > 0) {
    return `${platform} ${formatChangeRequestRef(number, provider, providerKind)}`;
  }
  return platform;
}
