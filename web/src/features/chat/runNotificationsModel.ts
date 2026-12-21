import type {
  NotificationActItem,
  ScriptNotification,
} from "../../api/types.gen.ts";

export interface StagedNotificationChoice {
  actionId: string;
  label: string;
}

// Keep the assistant copy/forward text complete without exposing action instructions.
export function inlineNotificationText(notices?: ScriptNotification[]): string {
  return (notices ?? [])
    .filter((notice) => notice.inline)
    .map(({ badge, meta, title, body, payload, acted }) =>
      [
        [badge, ...(meta ?? [])].filter(Boolean).join(" · "),
        title,
        body,
        payload?.label,
        acted?.editedText?.trim() || payload?.text,
        acted?.label,
      ]
        .filter(Boolean)
        .join("\n\n"),
    )
    .join("\n\n");
}

export function isLongNotificationBody(body: string): boolean {
  return body.length > 240 || body.split("\n", 5).length > 4;
}

export function isNotificationPayloadEditable(
  notice: ScriptNotification,
): boolean {
  if (!notice.payload) return false;
  return notice.payload.editable !== false;
}

export function isNotificationPayloadModified(
  notice: ScriptNotification,
  editedText: string | undefined,
): boolean {
  if (!notice.payload || editedText === undefined) return false;
  return editedText.trim() !== notice.payload.text.trim();
}

/**
 * Determines whether a run's notification stack should operate in multi-card
 * batch staging mode (select capsules -> commit once via unified bottom bar)
 * vs. immediate single-click mode.
 */
export function isMultiCardBatchMode(
  notifications: readonly ScriptNotification[],
): boolean {
  let pendingInteractive = 0;
  for (const n of notifications) {
    if (n.acted) continue;
    if ((n.actions?.length ?? 0) > 0 || n.payload != null) {
      pendingInteractive++;
    }
  }
  return pendingInteractive >= 2;
}

export function countPendingWithActions(
  notifications: readonly ScriptNotification[],
): number {
  let count = 0;
  for (const n of notifications) {
    if (!n.acted && (n.actions?.length ?? 0) > 0) count++;
  }
  return count;
}

export function isSilentDismissNotificationChoice(params: {
  notice: ScriptNotification;
  actionId: string;
  editedPayload?: string;
  note?: string;
}): boolean {
  const { notice, actionId, editedPayload, note } = params;
  const chosen = notice.actions?.find((a) => a.id === actionId);
  if (!chosen || chosen.style !== "subtle") return false;
  if ((note?.trim() ?? "") !== "") return false;
  if (isNotificationPayloadModified(notice, editedPayload)) return false;
  return true;
}

export function isNotificationBatchSilentDismiss(params: {
  entries: ReadonlyArray<{
    notice: ScriptNotification;
    choice: StagedNotificationChoice;
  }>;
  editedPayloads: Readonly<Record<string, string | undefined>>;
  cardNotes: Readonly<Record<string, string | undefined>>;
  globalNote?: string;
}): boolean {
  const { entries, editedPayloads, cardNotes, globalNote } = params;
  if (entries.length === 0) return false;
  if ((globalNote?.trim() ?? "") !== "") return false;
  return entries.every(({ notice, choice }) =>
    isSilentDismissNotificationChoice({
      notice,
      actionId: choice.actionId,
      editedPayload: editedPayloads[notice.id],
      note: cardNotes[notice.id],
    }),
  );
}

export function buildNotificationActItem(params: {
  notice: ScriptNotification;
  actionId: string;
  editedPayload?: string;
  note?: string;
}): NotificationActItem {
  const { notice, actionId, editedPayload, note } = params;
  const trimmedNote = note?.trim() ?? "";
  const chosenAction = notice.actions?.find((a) => a.id === actionId);
  const isFirstAction = Boolean(
    notice.actions?.length &&
      notice.actions[0].id === actionId &&
      chosenAction?.style !== "subtle",
  );
  const modified = isNotificationPayloadModified(notice, editedPayload);

  let finalEditedText = "";
  if (notice.payload) {
    if (modified) {
      finalEditedText = (editedPayload ?? "").trim();
    } else if (isFirstAction) {
      finalEditedText = notice.payload.text.trim();
    }
  }

  return {
    noticeId: notice.id,
    ...(actionId ? { actionId } : {}),
    ...(finalEditedText ? { editedText: finalEditedText } : {}),
    ...(trimmedNote ? { note: trimmedNote } : {}),
  };
}

export function buildDefaultStagedMap(
  notifications: readonly ScriptNotification[],
): Record<string, StagedNotificationChoice> {
  const next: Record<string, StagedNotificationChoice> = {};
  for (const n of notifications) {
    if (n.acted || !n.actions?.length) continue;
    const preferred =
      n.actions.find((a) => a.style === "primary") ?? n.actions[0];
    next[n.id] = { actionId: preferred.id, label: preferred.label };
  }
  return next;
}

export function formatReceiptTime(iso?: string): string {
  if (!iso) return "";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return "";
  return `${String(d.getHours()).padStart(2, "0")}:${String(d.getMinutes()).padStart(2, "0")}`;
}
