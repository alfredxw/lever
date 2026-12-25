import { useMutation, useQuery } from "@tanstack/react-query";
import { clientApi } from "@/api/client";
import { useHost } from "@/api/hostContext";
import type { TerminalSettings } from "@/api/types.gen";

export const defaultTerminalSettings: TerminalSettings = {
  shell: "",
  available: [],
};

export function useTerminalSettings(enabled = true) {
  return useQuery({
    queryKey: ["terminal-settings"],
    queryFn: ({ client, signal }) =>
      clientApi<TerminalSettings>(
        client,
        "/settings/terminal",
        undefined,
        "GET",
        signal,
      ),
    enabled,
  });
}

export function useSaveTerminalSettings() {
  const host = useHost();
  return useMutation({
    mutationFn: (settings: Pick<TerminalSettings, "shell">) =>
      host.api<TerminalSettings>("/settings/terminal", settings, "PUT"),
    onSuccess: (saved) => {
      host.client.setQueryData(["terminal-settings"], saved);
    },
  });
}
