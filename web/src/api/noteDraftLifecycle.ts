import type { QueryClient } from "@tanstack/react-query";

type NoteDraftLifecycleHandlers = {
  flushDirty: (client?: QueryClient) => void;
  clearClient: (client: QueryClient) => void;
};

let handlers: NoteDraftLifecycleHandlers | null = null;

/**
 * Registers note draft lifecycle hooks once `@/features/tasks/useTaskNote` is
 * loaded, keeping the Tiptap/ProseMirror note editor stack out of the startup
 * chunk graph until the user actually opens Tasks/Notes or clips a message.
 */
export function registerNoteDraftLifecycle(
  next: NoteDraftLifecycleHandlers,
): void {
  handlers = next;
}

export function flushDirtyClientNoteDrafts(client?: QueryClient): void {
  handlers?.flushDirty(client);
}

export function clearClientNoteDrafts(client: QueryClient): void {
  handlers?.clearClient(client);
}
