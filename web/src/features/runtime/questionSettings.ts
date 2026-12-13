import { useMutation, useQuery } from "@tanstack/react-query";
import { clientApi } from "@/api/client";
import { useHost } from "@/api/hostContext";
import type { QuestionSettings } from "@/api/types.gen";

export const defaultQuestionSettings: QuestionSettings = {
  timeoutSeconds: 180,
};

export const questionTimeoutPresets = [0, 60, 180, 300, 600] as const;

export function useQuestionSettings(enabled = true) {
  return useQuery({
    queryKey: ["question-settings"],
    queryFn: ({ client, signal }) =>
      clientApi<QuestionSettings>(
        client,
        "/settings/questions",
        undefined,
        "GET",
        signal,
      ),
    enabled,
  });
}

export function useSaveQuestionSettings() {
  const host = useHost();
  return useMutation({
    mutationFn: (settings: QuestionSettings) =>
      host.api<QuestionSettings>("/settings/questions", settings, "PUT"),
    onSuccess: (saved) => {
      host.client.setQueryData(["question-settings"], saved);
      void host.client.invalidateQueries({ queryKey: ["overview"] });
    },
  });
}
