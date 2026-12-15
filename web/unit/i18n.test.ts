import assert from "node:assert/strict";
import { test } from "node:test";
import { enUS } from "../src/i18n/en-US.ts";
import { zhCN } from "../src/i18n/zh-CN.ts";

test("zh-CN and en-US translation keys have full parity and non-empty values", () => {
  const zhKeys = Object.keys(zhCN).sort();
  const enKeys = Object.keys(enUS).sort();

  assert.deepEqual(zhKeys, enKeys);

  const cloudWebKeys = zhKeys.filter((k) => k.startsWith("cloudWeb."));
  assert.ok(
    cloudWebKeys.length >= 90,
    `expected >=90 cloudWeb.* keys, got ${cloudWebKeys.length}`,
  );

  for (const prefix of ["hub.", "cloudNav.", "cloudWeb.", "cloudAccount."]) {
    for (const key of zhKeys.filter((k) => k.startsWith(prefix))) {
      const zhVal = zhCN[key as keyof typeof zhCN];
      const enVal = enUS[key as keyof typeof enUS];
      assert.ok(zhVal.trim().length > 0, `empty zh-CN value for ${key}`);
      assert.ok(enVal.trim().length > 0, `empty en-US value for ${key}`);
    }
  }
});
