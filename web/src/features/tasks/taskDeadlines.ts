import { useMutation, useQuery, type QueryClient } from "@tanstack/react-query";
import { clientApi } from "@/api/client";
import { useHost, useHostRegistry, type HostId } from "@/api/hostContext";
import type {
  Issue,
  IssueUpdate,
  TaskDeadlineInput,
  TaskReminderSettings,
} from "@/api/types.gen";

export * from "./taskDeadlineLogic";

export function taskReminderSettingsQuery(enabled = true) {
  return {
    queryKey: ["task-reminder-settings"] as const,
    queryFn: ({ client, signal }: { client: QueryClient; signal: AbortSignal }) =>
      clientApi<TaskReminderSettings>(
        client,
        "/settings/task-reminders",
        undefined,
        "GET",
        signal,
      ),
    enabled,
    staleTime: 60_000,
  };
}

export function useTaskReminderSettings(enabled = true) {
  return useQuery(taskReminderSettingsQuery(enabled));
}

export function useSaveTaskDeadline() {
  const host = useHost();
  const registry = useHostRegistry();
  return useMutation({
    mutationFn: ({
      taskId,
      input,
      hostId,
    }: {
      taskId: string;
      input: TaskDeadlineInput;
      hostId?: HostId;
    }) => {
      const targetHost = (hostId && registry.getHost(hostId)) || host;
      return targetHost.api<Issue>(
        `/tasks/issues/${taskId}`,
        { deadline: input } satisfies IssueUpdate,
        "PATCH",
      );
    },
    onSuccess: (_saved, { taskId, hostId }) => {
      const targetHost = (hostId && registry.getHost(hostId)) || host;
      void targetHost.client.invalidateQueries({ queryKey: ["issues"] });
      void targetHost.client.invalidateQueries({ queryKey: ["issues", taskId] });
    },
  });
}

export function useClearTaskDeadline() {
  const host = useHost();
  const registry = useHostRegistry();
  return useMutation({
    mutationFn: (arg: string | { taskId: string; hostId?: HostId }) => {
      const taskId = typeof arg === "string" ? arg : arg.taskId;
      const hostId = typeof arg === "string" ? undefined : arg.hostId;
      const targetHost = (hostId && registry.getHost(hostId)) || host;
      return targetHost.api<Issue>(
        `/tasks/issues/${taskId}`,
        { clearDeadline: true } satisfies IssueUpdate,
        "PATCH",
      );
    },
    onSuccess: (_saved, arg) => {
      const taskId = typeof arg === "string" ? arg : arg.taskId;
      const hostId = typeof arg === "string" ? undefined : arg.hostId;
      const targetHost = (hostId && registry.getHost(hostId)) || host;
      void targetHost.client.invalidateQueries({ queryKey: ["issues"] });
      void targetHost.client.invalidateQueries({ queryKey: ["issues", taskId] });
    },
  });
}

export function useSnoozeTaskDeadline() {
  const host = useHost();
  return useMutation({
    mutationFn: ({ taskId, minutes }: { taskId: string; minutes: number }) =>
      host.api<Issue>(
        `/tasks/issues/${taskId}/remind-snooze`,
        { minutes },
        "POST",
      ),
    onSuccess: (_saved, { taskId }) => {
      void host.client.invalidateQueries({ queryKey: ["issues"] });
      void host.client.invalidateQueries({ queryKey: ["issues", taskId] });
    },
  });
}

export function useSaveTaskReminderSettings() {
  const host = useHost();
  return useMutation({
    mutationFn: (settings: TaskReminderSettings) =>
      host.api<TaskReminderSettings>(
        "/settings/task-reminders",
        settings,
        "PUT",
      ),
    onSuccess: (saved) => {
      host.client.setQueryData(["task-reminder-settings"], saved);
    },
  });
}
