import { useQuery, type QueryClient } from "@tanstack/react-query";
import { clientApi } from "@/api/client";
import type { TaskView } from "@/api/types.gen";
import { getActiveNoteClient } from "./noteAsset";

const queryKey = ["task-views"] as const;

export function useTaskViews(visible: boolean) {
  return useQuery({
    queryKey,
    queryFn: ({ client, signal }) =>
      clientApi<TaskView[]>(client, "/tasks/views", undefined, "GET", signal),
    enabled: visible,
  });
}

export async function saveTaskView(
  view: TaskView,
  client: QueryClient = getActiveNoteClient(),
) {
  const saved = await clientApi<TaskView>(
    client,
    "/tasks/views/" + view.id,
    view,
    "PUT",
  );
  client.setQueryData<TaskView[]>(queryKey, (views = []) =>
    views.some((item) => item.id === saved.id)
      ? views.map((item) =>
          item.id === saved.id && item.revision < saved.revision ? saved : item,
        )
      : [...views, saved],
  );
  void client.invalidateQueries({ queryKey });
  return saved;
}

export async function removeTaskView(
  { id, revision }: TaskView,
  client: QueryClient = getActiveNoteClient(),
) {
  await clientApi<null>(client, "/tasks/views/" + id, { revision }, "DELETE");
  client.setQueryData<TaskView[]>(queryKey, (views) =>
    views?.filter((view) => view.id !== id),
  );
  void client.invalidateQueries({ queryKey });
}
