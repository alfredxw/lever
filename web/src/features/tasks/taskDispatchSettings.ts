import { useMutation, useQuery, type QueryClient } from "@tanstack/react-query";
import { clientApi } from "@/api/client";
import { useHost } from "@/api/hostContext";
import type {
  TaskChatMode,
  TaskDispatchMode,
  TaskDispatchSettings,
} from "@/api/types.gen";

export const taskChatModes: readonly TaskChatMode[] = [
  "single",
  "bySource",
  "newChat",
];

export const taskDispatchModes: readonly TaskDispatchMode[] = [
  "execute",
  "plan",
  "clarify",
];

export const defaultTaskDispatchSettings: TaskDispatchSettings = {
  chatMode: "single",
  defaultMode: "execute",
  defaultNote: "",
};

export function taskDispatchSettingsQuery(enabled = true) {
  return {
    queryKey: ["task-dispatch-settings"] as const,
    queryFn: ({ client, signal }: { client: QueryClient; signal: AbortSignal }) =>
      clientApi<TaskDispatchSettings>(
        client,
        "/settings/task-dispatch",
        undefined,
        "GET",
        signal,
      ),
    enabled,
    staleTime: 60_000,
  };
}

export function useTaskDispatchSettings(enabled = true) {
  return useQuery(taskDispatchSettingsQuery(enabled));
}

export function useSaveTaskDispatchSettings() {
  const host = useHost();
  return useMutation({
    mutationFn: (settings: TaskDispatchSettings) =>
      host.api<TaskDispatchSettings>("/settings/task-dispatch", settings, "PUT"),
    onSuccess: (saved) => {
      host.client.setQueryData(["task-dispatch-settings"], saved);
    },
  });
}
