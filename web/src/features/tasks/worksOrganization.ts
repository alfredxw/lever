import { queryOptions, type QueryClient } from "@tanstack/react-query";
import { clientApi, localQueryClient } from "@/api/client";
import type { WorksOrganizationSettings } from "@/api/types.gen";

export {
  mergeSubsequenceOrder,
  reorderTieredItems,
  sortByPinnedAndOrder,
  togglePinnedId,
} from "./worksOrganizationModel";

export const worksOrganizationPath = "/tasks/organization";

export const emptyWorksOrganization: WorksOrganizationSettings = {};

export const worksOrganizationQuery = queryOptions({
  queryKey: ["works-organization"] as const,
  staleTime: 60_000,
  retry: false,
  queryFn: ({ client, signal }) =>
    clientApi<WorksOrganizationSettings>(
      client,
      worksOrganizationPath,
      undefined,
      "GET",
      signal,
    ),
});

export async function saveWorksOrganization(
  next: WorksOrganizationSettings,
  client: QueryClient = localQueryClient,
): Promise<WorksOrganizationSettings> {
  const prev = client.getQueryData<WorksOrganizationSettings>(
    worksOrganizationQuery.queryKey,
  );
  client.setQueryData(worksOrganizationQuery.queryKey, next);
  try {
    const saved = await clientApi<WorksOrganizationSettings>(
      client,
      worksOrganizationPath,
      next,
      "PUT",
    );
    client.setQueryData(worksOrganizationQuery.queryKey, saved);
    return saved;
  } catch (err) {
    if (prev !== undefined) {
      client.setQueryData(worksOrganizationQuery.queryKey, prev);
    }
    throw err;
  }
}
