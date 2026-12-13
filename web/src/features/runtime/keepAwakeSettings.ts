import { useMutation, useQuery } from "@tanstack/react-query";
import { clientApi } from "@/api/client";
import { useHost } from "@/api/hostContext";
import type { KeepAwakeSettings } from "@/api/types.gen";
export {
  defaultKeepAwakeSettings,
  nextTrayKeepAwakeMode,
  resolveKeepAwakeMode,
} from "./keepAwakeModel";

export function useKeepAwakeSettings(enabled = true) {
  return useQuery({
    queryKey: ["keep-awake-settings"],
    queryFn: ({ client, signal }) =>
      clientApi<KeepAwakeSettings>(
        client,
        "/settings/keep-awake",
        undefined,
        "GET",
        signal,
      ),
    enabled,
  });
}

export function useSaveKeepAwakeSettings() {
  const host = useHost();
  return useMutation({
    mutationFn: (settings: KeepAwakeSettings) =>
      host.api<KeepAwakeSettings>("/settings/keep-awake", settings, "PUT"),
    onSuccess: (saved) => {
      host.client.setQueryData(["keep-awake-settings"], saved);
      void host.client.invalidateQueries({ queryKey: ["overview"] });
    },
  });
}
