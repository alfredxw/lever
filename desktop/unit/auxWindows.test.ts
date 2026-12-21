import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import test from "node:test";
import {
  AUXILIARY_WINDOW_DEFAULTS,
  auxiliaryWindowURL,
  computeAuxiliaryWindowBounds,
  validateAuxiliaryWindowRequest,
} from "../src/shared/validation.ts";

test("validateAuxiliaryWindowRequest accepts valid html, media, and note requests and normalizes fields", () => {
  const htmlReq = validateAuxiliaryWindowRequest({
    kind: "html",
    key: "html:/api/runs/r1/preview?kind=html&path=proto.html",
    title: "  Prototype\tA\nPreview  ",
    path: "/popout/html?src=%2Fapi%2Fruns%2Fr1%2Fpreview%3Fkind%3Dhtml%26path%3Dproto.html",
    width: 1200.4,
    height: 820.6,
  });
  assert.equal(htmlReq.kind, "html");
  assert.equal(htmlReq.title, "Prototype A Preview");
  assert.equal(htmlReq.width, 1200);
  assert.equal(htmlReq.height, 821);
  assert.equal(htmlReq.alwaysOnTop, false);

  const mediaReq = validateAuxiliaryWindowRequest({
    kind: "media",
    key: "media:image:/api/attachments/a1",
    title: "x".repeat(300),
    path: "/popout/media?kind=image&src=%2Fapi%2Fattachments%2Fa1",
    width: 100,
    height: 99999,
    alwaysOnTop: true,
  });
  assert.equal(mediaReq.title.length, 160);
  assert.equal(mediaReq.width, AUXILIARY_WINDOW_DEFAULTS.media.minWidth);
  assert.equal(mediaReq.height, 4096);
  assert.equal(mediaReq.alwaysOnTop, true);

  const noteReq = validateAuxiliaryWindowRequest({
    kind: "note",
    key: "note:local:note-123",
    title: "Architecture Plan",
    path: "/popout/note?id=note-123",
  });
  assert.equal(noteReq.kind, "note");
  assert.equal(noteReq.key, "note:local:note-123");
  assert.equal(noteReq.title, "Architecture Plan");
  assert.equal(noteReq.path, "/popout/note?id=note-123");
  assert.equal(noteReq.alwaysOnTop, false);
});

test("validateAuxiliaryWindowRequest rejects unsafe kinds, keys, and non-popout paths", () => {
  const invalid = [
    null,
    {},
    { kind: "unknown", key: "k", path: "/popout/html?src=a" },
    { kind: "html", key: "", path: "/popout/html?src=a" },
    { kind: "html", key: "bad\nkey", path: "/popout/html?src=a" },
    { kind: "html", key: "k".repeat(600), path: "/popout/html?src=a" },
    { kind: "html", key: "k", path: "/" },
    { kind: "html", key: "k", path: "/view/runs/1" },
    { kind: "html", key: "k", path: "//evil.test/popout/html" },
    { kind: "html", key: "k", path: "https://evil.test/popout/html" },
    { kind: "html", key: "k", path: "/popout/../api/overview" },
    { kind: "html", key: "k", path: "/popout/html\\..\\secret" },
    { kind: "html", key: "k", path: "/popout/html?a=1\x00" },
  ];
  for (const input of invalid) {
    assert.throws(
      () => validateAuxiliaryWindowRequest(input),
      `expected rejection for ${JSON.stringify(input)}`,
    );
  }
});

test("auxiliaryWindowURL binds trusted origin and forwards pair token", () => {
  assert.equal(
    auxiliaryWindowURL(
      "http://127.0.0.1:4778",
      "/popout/html?src=%2Fapi%2Fruns%2F1%2Fpreview",
      "http://127.0.0.1:4778/#token=secret123",
    ),
    "http://127.0.0.1:4778/popout/html?src=%2Fapi%2Fruns%2F1%2Fpreview#token=secret123",
  );
  assert.equal(
    auxiliaryWindowURL(
      "http://127.0.0.1:4778/",
      "/popout/media?kind=image&src=%2Fapi%2Fattachments%2F1",
      "http://127.0.0.1:4778/",
    ),
    "http://127.0.0.1:4778/popout/media?kind=image&src=%2Fapi%2Fattachments%2F1",
  );
});

test("computeAuxiliaryWindowBounds cascades and clamps windows inside visible display workArea", () => {
  const wa = { x: 0, y: 25, width: 1440, height: 875 };
  const first = computeAuxiliaryWindowBounds({
    width: 960,
    height: 720,
    minWidth: 400,
    minHeight: 320,
    workArea: wa,
    cascadeIndex: 0,
  });
  const second = computeAuxiliaryWindowBounds({
    width: 960,
    height: 720,
    minWidth: 400,
    minHeight: 320,
    workArea: wa,
    cascadeIndex: 1,
  });
  assert.equal(first.width, 960);
  assert.equal(first.height, 720);
  assert.equal(second.x, first.x + 28);
  assert.equal(second.y, first.y + 28);

  // Small secondary display clamps dimensions and keeps window strictly inside workArea.
  const small = computeAuxiliaryWindowBounds({
    width: 1400,
    height: 1000,
    minWidth: 440,
    minHeight: 360,
    workArea: { x: 1920, y: 0, width: 800, height: 600 },
    cascadeIndex: 5,
  });
  assert.equal(small.width, 800);
  assert.equal(small.height, 600);
  assert.equal(small.x, 1920);
  assert.equal(small.y, 0);
});

test("auxWindows.ts enforces trusted session guards, URL validation before rate limit, safe always-on-top level, and reconnect reload", () => {
  const src = readFileSync(
    resolve(import.meta.dirname, "../src/main/auxWindows.ts"),
    "utf8",
  );
  const parseIdx = src.indexOf("parseBrowserURL(url)");
  const allowIdx = src.indexOf("allowExternalWindowOpen({");
  assert.ok(parseIdx > 0, "auxWindows.ts must validate external URLs with parseBrowserURL");
  assert.ok(
    allowIdx > parseIdx,
    "auxWindows.ts must validate URL before consuming windowOpenGuard quota",
  );
  assert.match(src, /installTrustedSessionGuards\(wc\.session/);
  assert.match(src, /openExternalGuarded\(url\)/);
  assert.match(src, /win\.setAlwaysOnTop\(pinned,\s*pinned \? "floating" : "normal"\)/);
  assert.match(src, /isSameDocumentURL\(wc\.getURL\(\),\s*targetUrl\)/);
  assert.match(src, /wc\.reloadIgnoringCache\(\)/);
  assert.match(src, /win\.close\(\)/);
  assert.match(src, /wc\.on\("will-prevent-unload"/);
  assert.match(src, /listKeys\(\): string\[\]/);
  assert.match(src, /updateKey\(/);
});
