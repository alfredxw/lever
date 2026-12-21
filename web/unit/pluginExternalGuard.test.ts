import assert from "node:assert/strict";
import test from "node:test";
import {
  assertPluginExternalUrl,
  createPluginExternalOpenLimiter,
} from "../src/features/plugins/views/pluginExternalGuard.ts";

test("assertPluginExternalUrl accepts clean http/https URLs and rejects unsafe schemes or credentials", () => {
  assert.equal(
    assertPluginExternalUrl("https://example.com/docs?q=1"),
    "https://example.com/docs?q=1",
  );
  assert.equal(
    assertPluginExternalUrl("http://127.0.0.1:3000/"),
    "http://127.0.0.1:3000/",
  );
  for (const bad of [
    "",
    "javascript:alert(1)",
    "data:text/html,hi",
    "file:///etc/passwd",
    "mailto:test@example.com",
    "https://user:pass@example.com/",
    "https://user@example.com/",
    "not-a-url",
  ]) {
    assert.throws(() => assertPluginExternalUrl(bad), `expected rejected: ${bad}`);
  }
});

test("createPluginExternalOpenLimiter enforces sliding window rate limit", () => {
  let now = 10_000;
  const allow = createPluginExternalOpenLimiter({
    maxOpens: 3,
    windowMs: 5_000,
    now: () => now,
  });
  assert.equal(allow(), true);
  assert.equal(allow(), true);
  assert.equal(allow(), true);
  assert.equal(allow(), false);
  now += 5_000;
  assert.equal(allow(), true);
});

test("createPluginExternalOpenLimiter defaults to 12 opens per 5s for fast clicking", () => {
  let now = 20_000;
  const allow = createPluginExternalOpenLimiter({ now: () => now });
  for (let i = 0; i < 12; i++) {
    assert.equal(allow(), true, `expected click ${i + 1} allowed`);
  }
  assert.equal(allow(), false);
});
