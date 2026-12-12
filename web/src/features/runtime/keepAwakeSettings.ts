import { useMutation, useQuery } from "@tanstack/react-query";
import { api, queryClient } from "@/api/client";
import type { KeepAwakeSettings } from "@/api/types.gen";
export {
  defaultKeepAwakeSettings,
  nextTrayKeepAwakeMode,
  resolveKeepAwakeMode,
} from "./keepAwakeModel";

export function useKeepAwakeSettings(enabled = true) {
  return useQuery({
    queryKey: ["keep-awake-settings"],
    queryFn: () => api<KeepAwakeSettings>("/settings/keep-awake"),
    enabled,
  });
}

export function useSaveKeepAwakeSettings() {
  return useMutation({
    mutationFn: (settings: KeepAwakeSettings) =>
      api<KeepAwakeSettings>("/settings/keep-awake", settings, "PUT"),
    onSuccess: (saved) => {
      queryClient.setQueryData(["keep-awake-settings"], saved);
      void queryClient.invalidateQueries({ queryKey: ["overview"] });
    },
  });
}
