import assert from "node:assert/strict";
import { describe, it } from "node:test";
import {
  buildPendingSecret,
  detectPastedSecrets,
  isOnePasswordRef,
  maskSecretHint,
} from "../src/features/chat/secretDetection.ts";

describe("secretDetection", () => {
  it("extracts standalone high-confidence API keys and clears remaining text", () => {
    const key = ["sk", "proj", "AbCdEf1234567890GhIjKlMnOpQrStUv"].join("-");
    const result = detectPastedSecrets(key);
    assert.equal(result.secrets.length, 1);
    assert.equal(result.secrets[0].name, "OPENAI_API_KEY");
    assert.equal(result.secrets[0].provider, "OpenAI");
    assert.equal(result.secrets[0].source, "inline");
    assert.equal(result.secrets[0].hint, "sk-proj-…StUv");
    assert.equal(result.remainingText, "");
  });

  it("extracts inline secrets while keeping surrounding draft text", () => {
    const token = ["ghp", "9aBcDeFgHiJkLmNoPqRsTuVwXyZ123456"].join("_");
    const result = detectPastedSecrets(`Use ${token} to inspect PR #42`);
    assert.equal(result.secrets.length, 1);
    assert.equal(result.secrets[0].name, "GITHUB_TOKEN");
    assert.equal(result.remainingText, "Use to inspect PR #42");
  });

  it("detects 1Password op:// references cleanly", () => {
    assert.equal(isOnePasswordRef("op://Engineering/Stripe Staging/api_key"), true);
    assert.equal(isOnePasswordRef("op://only-one"), false);

    const res = detectPastedSecrets("Run with op://Engineering/Stripe/credential please");
    assert.equal(res.secrets.length, 1);
    assert.equal(res.secrets[0].source, "1password");
    assert.equal(res.secrets[0].name, "STRIPE_CREDENTIAL");
    assert.equal(res.secrets[0].hint, "op://Engineering/Stripe/credential");
    assert.equal(res.remainingText, "Run with please");
  });

  it("does not falsely hijack UUIDs, git SHAs, or placeholder examples", () => {
    const samples = [
      "550e8400-e29b-41d4-a716-446655440000",
      "commit 935a74d58563b5566025f2aa6c8da1d6c426f526",
      `OPENAI_API_KEY=${["sk", "example", "placeholder", "key", "1234567890"].join("-")}`,
      ["sk", "xxxxxxxxxxxxxxxxxxxxxxxxxxxx"].join("-"),
      "const token = process.env.GITHUB_TOKEN;",
    ];
    for (const sample of samples) {
      const res = detectPastedSecrets(sample);
      assert.equal(res.secrets.length, 0, `unexpected match for: ${sample}`);
      assert.equal(res.remainingText, sample);
    }
  });

  it("masks short values without leaking characters", () => {
    assert.equal(maskSecretHint("short"), "••••");
    const built = buildPendingSecret({ value: "my-custom-password-9988" });
    assert.equal(built.hint, "••••9988");
  });
});
