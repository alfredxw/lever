import { useMutation, useQuery } from "@tanstack/react-query";
import { clientApi } from "@/api/client";
import { useHost } from "@/api/hostContext";
import type { PermissionSettings } from "@/api/types.gen";

export type DefaultPermissionPreset = PermissionSettings["defaultMode"];

export const defaultPermissionSettings: PermissionSettings = {
  defaultMode: "auto",
};

export function usePermissionSettings(enabled = true) {
  return useQuery({
    queryKey: ["permission-settings"],
    queryFn: ({ client, signal }) =>
      clientApi<PermissionSettings>(
        client,
        "/settings/permissions",
        undefined,
        "GET",
        signal,
      ),
    enabled,
  });
}

export function useSavePermissionSettings() {
  const host = useHost();
  return useMutation({
    mutationFn: (settings: Pick<PermissionSettings, "defaultMode">) =>
      host.api<PermissionSettings>("/settings/permissions", settings, "PUT"),
    onSuccess: (saved) => {
      host.client.setQueryData(["permission-settings"], saved);
      void host.client.invalidateQueries({ queryKey: ["overview"] });
      void host.client.invalidateQueries({ queryKey: ["models"] });
    },
  });
}
