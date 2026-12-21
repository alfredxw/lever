import assert from "node:assert/strict";
import test from "node:test";
import type { ScriptNotification } from "../src/api/types.gen.ts";
import {
  buildDefaultStagedMap,
  buildNotificationActItem,
  countPendingWithActions,
  inlineNotificationText,
  isMultiCardBatchMode,
  isNotificationBatchSilentDismiss,
  isNotificationPayloadEditable,
  isNotificationPayloadModified,
  isSilentDismissNotificationChoice,
} from "../src/features/chat/runNotificationsModel.ts";

function makeNotice(
  overrides: Partial<ScriptNotification> & { id: string },
): ScriptNotification {
  return {
    title: "Notification",
    severity: "info",
    createdAt: "2026-12-15T03:00:00Z",
    ...overrides,
  };
}

test("isMultiCardBatchMode switches cleanly between single-card direct and multi-card staging", () => {
  const n1 = makeNotice({
    id: "n1",
    actions: [{ id: "a1", label: "代发", style: "primary" }],
  });
  const n2 = makeNotice({
    id: "n2",
    actions: [{ id: "b1", label: "推进至 50%", style: "primary" }],
  });
  const actedN2 = makeNotice({
    ...n2,
    acted: {
      actionId: "b1",
      label: "推进至 50%",
      runId: "r-next",
      actedAt: "2026-12-15T03:05:00Z",
    },
  });

  assert.equal(isMultiCardBatchMode([n1]), false);
  assert.equal(isMultiCardBatchMode([n1, n2]), true);
  assert.equal(isMultiCardBatchMode([n1, actedN2]), false);
  assert.equal(countPendingWithActions([n1, n2]), 2);
  assert.equal(countPendingWithActions([n1, actedN2]), 1);
});

test("buildDefaultStagedMap selects primary action (falling back to first) for unacted cards", () => {
  const n1 = makeNotice({
    id: "n1",
    actions: [
      { id: "skip", label: "忽略", style: "subtle" },
      { id: "send", label: "代发", style: "primary" },
    ],
  });
  const n2 = makeNotice({
    id: "n2",
    actions: [{ id: "rerun", label: "重跑" }],
  });
  const n3 = makeNotice({
    id: "n3",
    actions: [{ id: "done", label: "已完成" }],
    acted: {
      actionId: "done",
      label: "已完成",
      runId: "r1",
      actedAt: "2026-12-15T03:01:00Z",
    },
  });

  const defaults = buildDefaultStagedMap([n1, n2, n3]);
  assert.deepEqual(defaults, {
    n1: { actionId: "send", label: "代发" },
    n2: { actionId: "rerun", label: "重跑" },
  });
});

test("buildNotificationActItem includes payload on first action or when locally modified", () => {
  const notice = makeNotice({
    id: "n1",
    payload: { label: "建议回复", text: "原始草稿", editable: true },
    actions: [
      { id: "send", label: "代发", style: "primary" },
      { id: "ignore", label: "暂不回复", style: "subtle" },
    ],
  });

  assert.equal(isNotificationPayloadEditable(notice), true);
  assert.equal(isNotificationPayloadModified(notice, "原始草稿"), false);
  assert.equal(isNotificationPayloadModified(notice, "修改后草稿"), true);

  assert.deepEqual(
    buildNotificationActItem({
      notice,
      actionId: "send",
      editedPayload: undefined,
      note: "  ",
    }),
    { noticeId: "n1", actionId: "send", editedText: "原始草稿" },
  );

  assert.deepEqual(
    buildNotificationActItem({
      notice,
      actionId: "ignore",
      editedPayload: undefined,
      note: "先不发",
    }),
    { noticeId: "n1", actionId: "ignore", note: "先不发" },
  );

  assert.deepEqual(
    buildNotificationActItem({
      notice,
      actionId: "send",
      editedPayload: "修改后草稿",
      note: "抄送测试",
    }),
    {
      noticeId: "n1",
      actionId: "send",
      editedText: "修改后草稿",
      note: "抄送测试",
    },
  );
});

test("assistant text includes only inline reports and the submitted draft", () => {
  const notice = makeNotice({
    id: "draft",
    inline: true,
    title: "问题",
    body: "**结论**",
    payload: { label: "草稿", text: "原稿" },
    actions: [{ id: "send", label: "确认", reply: "内部指令" }],
  });
  assert.equal(
    inlineNotificationText([notice]),
    "问题\n\n**结论**\n\n草稿\n\n原稿",
  );
  assert.equal(
    inlineNotificationText([
      makeNotice({ id: "legacy" }),
      {
        ...notice,
        acted: {
          actionId: "send",
          label: "确认",
          editedText: "修改稿",
          runId: "r",
          actedAt: notice.createdAt,
        },
      },
    ]),
    "问题\n\n**结论**\n\n草稿\n\n修改稿\n\n确认",
  );
});

test("subtle actions without notes or payload edits are classified as silent dismiss", () => {
  const notice = makeNotice({
    id: "n1",
    payload: { label: "建议回复草稿", text: "原稿", editable: true },
    actions: [
      { id: "ignore", label: "暂不回复", style: "subtle" },
      { id: "send", label: "确认代发", style: "primary" },
    ],
  });

  // Even when a subtle action is first, unmodified payload is not force-attached.
  assert.deepEqual(
    buildNotificationActItem({ notice, actionId: "ignore" }),
    { noticeId: "n1", actionId: "ignore" },
  );

  assert.equal(
    isSilentDismissNotificationChoice({ notice, actionId: "ignore" }),
    true,
  );
  assert.equal(
    isSilentDismissNotificationChoice({
      notice,
      actionId: "ignore",
      editedPayload: "原稿",
    }),
    true,
  );
  assert.equal(
    isSilentDismissNotificationChoice({
      notice,
      actionId: "ignore",
      note: "帮我记下",
    }),
    false,
  );
  assert.equal(
    isSilentDismissNotificationChoice({
      notice,
      actionId: "ignore",
      editedPayload: "修改后草稿",
    }),
    false,
  );
  assert.equal(
    isSilentDismissNotificationChoice({ notice, actionId: "send" }),
    false,
  );

  assert.equal(
    isNotificationBatchSilentDismiss({
      entries: [{ notice, choice: { actionId: "ignore", label: "暂不回复" } }],
      editedPayloads: {},
      cardNotes: {},
      globalNote: "",
    }),
    true,
  );
  assert.equal(
    isNotificationBatchSilentDismiss({
      entries: [{ notice, choice: { actionId: "ignore", label: "暂不回复" } }],
      editedPayloads: {},
      cardNotes: {},
      globalNote: "补充说明",
    }),
    false,
  );
});
