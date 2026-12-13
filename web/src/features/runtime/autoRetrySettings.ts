import { useMutation, useQuery } from "@tanstack/react-query";
import { clientApi } from "@/api/client";
import { useHost } from "@/api/hostContext";
import type { AutoRetrySettings } from "@/api/types.gen";

export const defaultAutoRetrySettings: AutoRetrySettings = {
  enabled: true,
  maxTransientRetries: 5,
  waitForUsageReset: true,
};

export function useAutoRetrySettings(enabled = true) {
  return useQuery({
    queryKey: ["auto-retry-settings"],
    queryFn: ({ client, signal }) =>
      clientApi<AutoRetrySettings>(
        client,
        "/settings/auto-retry",
        undefined,
        "GET",
        signal,
      ),
    enabled,
  });
}

export function useSaveAutoRetrySettings() {
  const host = useHost();
  return useMutation({
    mutationFn: (settings: AutoRetrySettings) =>
      host.api<AutoRetrySettings>("/settings/auto-retry", settings, "PUT"),
    onSuccess: (saved) => {
      host.client.setQueryData(["auto-retry-settings"], saved);
      void host.client.invalidateQueries({ queryKey: ["overview"] });
    },
  });
}
