import assert from "node:assert/strict";
import test from "node:test";
import {
  formatNotificationPlainPreview,
  hasPendingHydratedPayload,
  isNoticeAckReceipt,
  isPossiblyOverviewClippedBody,
  isRichNotificationBody,
  partitionToastActions,
  resolveScriptNotificationDuration,
  resolveScriptNotificationSourceLabel,
  resolveToastMarkReadMode,
  safeNotificationHref,
  shouldDisableToastActionUntilHydrated,
  shouldHydrateToastNotice,
} from "../src/components/notifications/scriptNotificationToastModel.ts";

test("safeNotificationHref allows safe web/contact URLs and blocks unsafe schemes", () => {
  assert.equal(
    safeNotificationHref("https://ci.example.com/devops/123"),
    "https://ci.example.com/devops/123",
  );
  assert.equal(
    safeNotificationHref("http://localhost:3000"),
    "http://localhost:3000",
  );
  assert.equal(
    safeNotificationHref("//example.com/path"),
    "https://example.com/path",
  );
  assert.equal(
    safeNotificationHref("mailto:ops@example.com"),
    "mailto:ops@example.com",
  );
  assert.equal(safeNotificationHref("javascript:alert(1)"), undefined);
  assert.equal(safeNotificationHref("data:text/html,hi"), undefined);
  assert.equal(safeNotificationHref("   "), undefined);
});

test("isRichNotificationBody distinguishes multi-line/block/long bodies from compact one-liners", () => {
  assert.equal(isRichNotificationBody(undefined), false);
  assert.equal(isRichNotificationBody(""), false);
  assert.equal(isRichNotificationBody("单机房验证已通过"), false);
  assert.equal(isRichNotificationBody("已通过 **质量检查**"), false);
  assert.equal(isRichNotificationBody("检测到 `Error` 日志突增"), false);
  assert.equal(isRichNotificationBody("第一行\n第二行"), true);
  assert.equal(isRichNotificationBody("### 性能对比"), true);
  assert.equal(isRichNotificationBody("- 流水线已通过"), true);
  assert.equal(
    isRichNotificationBody("流水线 https://ci.example.com/devops/123"),
    true,
  );
  assert.equal(isRichNotificationBody("x".repeat(120)), true);
});

test("resolveScriptNotificationDuration scales dwell time by content richness and severity", () => {
  assert.equal(
    resolveScriptNotificationDuration({ severity: "info" }),
    6_000,
  );
  assert.equal(
    resolveScriptNotificationDuration({ severity: "info", body: "部署完成" }),
    8_000,
  );
  assert.equal(
    resolveScriptNotificationDuration({
      severity: "info",
      body: "### 对比\n| 指标 | 值 |\n| --- | --- |\n| CPU | **4.4%** |",
    }),
    12_000,
  );
  assert.equal(
    resolveScriptNotificationDuration({ severity: "error" }),
    12_000,
  );
  assert.equal(
    resolveScriptNotificationDuration({
      severity: "info",
      actions: [{ id: "ok", label: "确认", style: "primary" }],
    }),
    12_000,
  );
});

test("resolveScriptNotificationSourceLabel formats unique agent, device, and topic parts", () => {
  assert.equal(
    resolveScriptNotificationSourceLabel({
      agentName: "Release Watch",
      deviceLabel: "Mac Studio",
      sessionTitle: "CN 发布 Run #2",
      title: "单机房绿灯通过",
    }),
    "Release Watch · Mac Studio · CN 发布 Run #2",
  );
  assert.equal(
    resolveScriptNotificationSourceLabel({
      agentName: "Release Watch",
      sessionTitle: "Release Watch",
    }),
    "Release Watch",
  );
  assert.equal(
    resolveScriptNotificationSourceLabel({
      sessionTitle: "单机房绿灯通过",
      title: "单机房绿灯通过",
    }),
    undefined,
  );
});

test("formatNotificationPlainPreview strips markdown tables, headings, and syntax for OS banners", () => {
  const markdown = [
    "**acme.log.collector** CN 发布 Run #2 单机房验证全部绿灯，通过 `【发布】质量检查`。",
    "### 单机房验证 & 性能对比（🟢 绿灯）",
    "| 维度 | 发布前基线 (30m) | 单机房完成后 | 变化 |",
    "| :--- | :--- | :--- | :--- |",
    "| 机房 A CPU | **16.90%** | **4.40%** | **-74%** 🎉 |",
    "- **流水线**: [Run #2](https://ci.example.com/devops/1)",
  ].join("\n");

  const preview = formatNotificationPlainPreview(markdown, 280);
  assert.doesNotMatch(preview, /\*\*/);
  assert.doesNotMatch(preview, /`+/);
  assert.doesNotMatch(preview, /###/);
  assert.doesNotMatch(preview, /:---/);
  assert.doesNotMatch(preview, /\|/);
  assert.match(preview, /acme\.log\.collector/);
  assert.match(preview, /机房 A CPU · 16\.90% · 4\.40% · -74% 🎉/);
  assert.match(preview, /流水线: Run #2/);

  const clipped = formatNotificationPlainPreview(markdown, 32);
  assert.equal(clipped.endsWith("…"), true);
  assert.ok(clipped.length <= 32);
});

test("resolveToastMarkReadMode distinguishes plain info, error, acted, and actionable notices", () => {
  assert.equal(resolveToastMarkReadMode({ severity: "info" }), "read");
  assert.equal(resolveToastMarkReadMode({ severity: "error" }), "acknowledge");
  assert.equal(
    resolveToastMarkReadMode({
      severity: "info",
      actions: [{ id: "send", label: "发送", style: "primary" }],
    }),
    null,
  );
  assert.equal(
    resolveToastMarkReadMode({
      severity: "info",
      acted: { actionId: "ack", label: "", runId: "", actedAt: "2026-12-24T00:00:00Z", muted: true },
    }),
    null,
  );
  assert.equal(isNoticeAckReceipt({ actionId: "ack", muted: true }), true);
  assert.equal(isNoticeAckReceipt({ actionId: "ignore", muted: true }), false);
});

test("hydration helpers detect clipped overview bodies and unhydrated payloads safely", () => {
  const shortNotice = { body: "简短通知", payload: { label: "草稿", text: "好的" } };
  assert.equal(hasPendingHydratedPayload(shortNotice), false);
  assert.equal(shouldHydrateToastNotice(shortNotice, "run-1"), false);

  const pendingPayloadNotice = {
    body: "摘要",
    payload: { label: "草稿", text: "" },
    actions: [
      { id: "send", label: "发送", style: "primary" as const },
      { id: "ignore", label: "暂不回复", style: "subtle" as const },
    ],
  };
  assert.equal(hasPendingHydratedPayload(pendingPayloadNotice), true);
  assert.equal(shouldHydrateToastNotice(pendingPayloadNotice, "run-1"), true);
  assert.equal(shouldHydrateToastNotice(pendingPayloadNotice, undefined), false);
  assert.equal(
    shouldDisableToastActionUntilHydrated(
      pendingPayloadNotice,
      pendingPayloadNotice.actions[0],
    ),
    true,
  );
  assert.equal(
    shouldDisableToastActionUntilHydrated(
      pendingPayloadNotice,
      pendingPayloadNotice.actions[1],
    ),
    false,
  );

  const clippedBody = `${"a".repeat(399)}…`;
  assert.equal(isPossiblyOverviewClippedBody(clippedBody), true);
  assert.equal(isPossiblyOverviewClippedBody("短文…"), false);
  assert.equal(shouldHydrateToastNotice({ body: clippedBody }, "run-1"), true);
});

test("partitionToastActions caps inline buttons and keeps a subtle dismiss action visible", () => {
  const actions = [
    { id: "a1", label: "确认代发", style: "primary" as const },
    { id: "a2", label: "仅回复收到", style: "default" as const },
    { id: "a3", label: "回滚", style: "danger" as const },
    { id: "a4", label: "暂不回复", style: "subtle" as const },
  ];
  const { visible, overflow } = partitionToastActions(actions, 3);
  assert.deepEqual(
    visible.map((a) => a.id),
    ["a1", "a2", "a4"],
  );
  assert.deepEqual(
    overflow.map((a) => a.id),
    ["a3"],
  );

  const three = partitionToastActions(actions.slice(0, 3), 3);
  assert.equal(three.visible.length, 3);
  assert.equal(three.overflow.length, 0);
});
