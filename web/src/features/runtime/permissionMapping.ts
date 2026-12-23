import type { Catalog, Selection } from "@/api/types.gen";
import { mapPermissionAcrossCatalogs } from "./permissionPolicy";
import { useModels } from "./queries";

export {
  canonicalPolicyForMode,
  findPermission,
  isAgentPermissionSupported,
  isAskPermission,
  mapPermissionAcrossCatalogs,
  normalizePermissionKey,
  recommendedUnattendedPermission,
  resolveAgentPermissionForCatalog,
  resolveAgentPermissionResolution,
} from "./permissionPolicy";

export type PermissionSource = Pick<Selection, "provider" | "permission">;

export function usePermissionMapping(
  source: PermissionSource | undefined,
  provider: string,
  cwd: string,
  catalog: Catalog | null | undefined,
) {
  const sameProvider = source?.provider === provider;
  const original = useModels(
    source?.provider ?? "",
    cwd,
    !!source && !sameProvider,
  );
  const from = sameProvider ? catalog : original.data;
  const id = source?.permission || from?.defaultPermission;
  const permission = mapPermissionAcrossCatalogs(
    from,
    source?.permission,
    catalog,
    sameProvider,
  );
  return {
    permission,
    pending:
      !!source &&
      ((!sameProvider && original.isPending) || (!catalog && !!id)),
  };
}
