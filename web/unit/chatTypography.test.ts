import assert from "node:assert/strict";
import test from "node:test";
import {
  chatFontSizes,
  longestLineChars,
  resolveChatContentWidth,
  resolveWideCodeWidthPx,
  WIDE_CODE_MAX_WIDTH_PX,
} from "../src/features/settings/chatTypography.ts";

test("chatFontSizes includes dense 15px reading step in ascending order", () => {
  assert.deepEqual([...chatFontSizes], [13, 14, 15, 16, 18]);
});

test("resolveChatContentWidth scales comfortable measure with chat font size", () => {
  assert.equal(resolveChatContentWidth("comfortable", 13), "682px");
  assert.equal(resolveChatContentWidth("comfortable", 14), "732px");
  assert.equal(resolveChatContentWidth("comfortable", 15), "782px");
  assert.equal(resolveChatContentWidth("comfortable", 16), "832px");
  assert.equal(resolveChatContentWidth("comfortable", 18), "932px");
  assert.equal(resolveChatContentWidth("wide", 14), "1100px");
  assert.equal(resolveChatContentWidth("full", 14), "none");
});

test("resolveWideCodeWidthPx breaks out long lines and respects wrap toggle", () => {
  const shortCode = "const x = 1;\nconsole.log(x);";
  assert.equal(longestLineChars(shortCode), 15);
  assert.equal(resolveWideCodeWidthPx(shortCode, false), undefined);

  const wideLine = "a".repeat(100);
  const width = resolveWideCodeWidthPx(`short\n${wideLine}\nend`, false);
  assert.equal(width, 816);
  assert.equal(resolveWideCodeWidthPx(wideLine, true), undefined);

  const veryWide = "a".repeat(220);
  assert.equal(
    resolveWideCodeWidthPx(veryWide, false),
    WIDE_CODE_MAX_WIDTH_PX,
  );
});
