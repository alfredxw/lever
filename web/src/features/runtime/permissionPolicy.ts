import type {
  Catalog,
  PermissionInfo,
  PermissionResolution,
  PermissionSettings,
} from "@/api/types.gen";

export const AGENT_PERMISSION_POLICIES = [
  "",
  "ask",
  "auto",
  "full_access",
] as const;

export function findPermission(
  catalog: Catalog | null | undefined,
  id?: string,
) {
  return (
    catalog?.permissions.find((option) => option.id === id) ??
    catalog?.legacyPermissions?.find((option) => option.id === id)
  );
}

export function normalizePermissionKey(text: string): string {
  return text
    .trim()
    .replace(/([a-z0-9])([A-Z])/g, "$1_$2")
    .replace(/([A-Z]+)([A-Z][a-z])/g, "$1_$2")
    .toLowerCase()
    .replace(/[\s-]+/g, "_")
    .replace(/_+/g, "_")
    .replace(/^_|_$/g, "");
}

export function canonicalPolicyForMode(
  mode: string | undefined,
): "" | "read_only" | "ask" | "auto" | "full_access" {
  switch (normalizePermissionKey(mode ?? "")) {
    case "read_only":
    case "readonly":
    case "plan":
    case "plan_mode":
      return "read_only";
    case "ask":
    case "request_review":
    case "default":
    case "dont_ask":
    case "supervised":
    case "manual":
    case "approval_required":
    case "ask_for_approval":
    case "confirm":
      return "ask";
    case "auto":
    case "auto_review":
    case "auto_approve":
    case "accept_edits":
    case "auto_edit":
    case "auto_edits":
    case "auto_accept_edits":
    case "workspace_edit":
    case "workspace_write":
      return "auto";
    case "full_access":
    case "bypass_permissions":
    case "danger_full_access":
    case "yolo":
    case "turbo":
    case "unrestricted":
    case "allow_all":
      return "full_access";
    default:
      return "";
  }
}

export function resolveAgentPermissionResolution(
  policy: string | undefined,
  catalog: Catalog | null | undefined,
): PermissionResolution | undefined {
  if (!catalog) return undefined;
  const key = policy ?? "";
  if (
    catalog.policyResolutions &&
    Object.hasOwn(catalog.policyResolutions, key)
  ) {
    return catalog.policyResolutions[key];
  }
  // Compatibility fallback for older hosts that only emit policyPermissions.
  if (!key) {
    const hasModes =
      (catalog.permissions?.length ?? 0) > 0 ||
      (catalog.legacyPermissions?.length ?? 0) > 0;
    return {
      permission: catalog.defaultPermission ?? "",
      status: hasModes ? "exact" : "runtime_managed",
    };
  }
  if (
    catalog.policyPermissions &&
    Object.hasOwn(catalog.policyPermissions, key)
  ) {
    const id = catalog.policyPermissions[key] ?? "";
    return {
      permission: id,
      status: id ? "exact" : "runtime_managed",
    };
  }
  return { status: "unsupported" };
}

export function resolveAgentPermissionForCatalog(
  policy: string | undefined,
  catalog: Catalog | null | undefined,
): string {
  const res = resolveAgentPermissionResolution(policy, catalog);
  if (res) return res.permission ?? "";
  if (!policy) return catalog?.defaultPermission ?? "";
  return catalog?.policyPermissions?.[policy] ?? "";
}

export function isAgentPermissionSupported(
  policy: string | undefined,
  catalog: Catalog | null | undefined,
): boolean {
  if (!catalog || catalog.provisional) return true;
  const res = resolveAgentPermissionResolution(policy, catalog);
  return !res || res.status !== "unsupported";
}

export function mapPermissionAcrossCatalogs(
  from: Catalog | null | undefined,
  sourcePermission: string | undefined,
  to: Catalog | null | undefined,
  sameProvider: boolean,
): string | undefined {
  const id = sourcePermission || from?.defaultPermission;
  if (sameProvider) {
    return findPermission(to, id)?.id;
  }
  if (!to || !id) return undefined;
  const sourceOption = findPermission(from, id);
  const mode = sourceOption?.mode;
  if (mode) {
    const exact = to.permissions.find(
      (option) =>
        option.mode &&
        normalizePermissionKey(option.mode) === normalizePermissionKey(mode),
    );
    if (exact) return exact.id;
  }
  const sourcePolicy =
    canonicalPolicyForMode(mode) ||
    canonicalPolicyForMode(sourceOption?.id ?? id) ||
    canonicalPolicyForMode(sourceOption?.name);
  if (!sourcePolicy) return undefined;
  const resolution = resolveAgentPermissionResolution(sourcePolicy, to);
  if (
    resolution &&
    resolution.status !== "unsupported" &&
    resolution.permission
  ) {
    return resolution.permission;
  }
  return undefined;
}

function isAskKey(key: string): boolean {
  switch (normalizePermissionKey(key)) {
    case "ask":
    case "request_review":
    case "supervised":
    case "manual":
    case "approval_required":
    case "ask_for_approval":
    case "confirm":
      return true;
    default:
      return false;
  }
}

export function isAskPermission(
  catalog: Catalog | null | undefined,
  permission?: string,
): boolean {
  const id = permission || catalog?.defaultPermission || "";
  if (!id) return false;
  const option = findPermission(catalog, id);
  if (option?.mode) {
    return isAskKey(option.mode);
  }
  if (option) {
    return isAskKey(option.id) || isAskKey(option.name);
  }
  return isAskKey(id);
}

const autoUnattendedPermissionModes = [
  "auto",
  "accept_edits",
  "workspace_edit",
  "workspace_write",
  "full_access",
  "bypass_permissions",
  "danger_full_access",
];

const yoloUnattendedPermissionModes = [
  "full_access",
  "bypass_permissions",
  "danger_full_access",
  "auto",
  "accept_edits",
  "workspace_edit",
  "workspace_write",
];

export function recommendedUnattendedPermission(
  catalog: Catalog | null | undefined,
  defaultMode: PermissionSettings["defaultMode"] = "auto",
): PermissionInfo | undefined {
  const options = catalog?.permissions ?? [];
  const modes =
    defaultMode === "yolo"
      ? yoloUnattendedPermissionModes
      : autoUnattendedPermissionModes;
  for (const mode of modes) {
    const match = options.find((option) => {
      if (option.mode) return normalizePermissionKey(option.mode) === mode;
      return (
        normalizePermissionKey(option.id) === mode ||
        normalizePermissionKey(option.name) === mode
      );
    });
    if (match) return match;
  }
  return options.find((option) => !isAskPermission(catalog, option.id));
}
