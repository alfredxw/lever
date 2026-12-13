import { useMutation, useQuery } from "@tanstack/react-query";
import { clientApi } from "@/api/client";
import { useHost } from "@/api/hostContext";
import type { GuardrailSettings } from "@/api/types.gen";

export const defaultGuardrailSettings: GuardrailSettings = {
  enabled: true,
};

export function useGuardrailSettings(enabled = true) {
  return useQuery({
    queryKey: ["guardrail-settings"],
    queryFn: ({ client, signal }) =>
      clientApi<GuardrailSettings>(
        client,
        "/settings/guardrails",
        undefined,
        "GET",
        signal,
      ),
    enabled,
  });
}

export function useSaveGuardrailSettings() {
  const host = useHost();
  return useMutation({
    mutationFn: (settings: GuardrailSettings) =>
      host.api<GuardrailSettings>("/settings/guardrails", settings, "PUT"),
    onSuccess: (saved) => {
      host.client.setQueryData(["guardrail-settings"], saved);
      void host.client.invalidateQueries({ queryKey: ["overview"] });
    },
  });
}
