import assert from "node:assert/strict";
import test from "node:test";
import {
  assertSafeControlPlaneUrl,
  assertSafeHttpUrl,
  resolveControlPlaneBootState,
} from "../src/features/cloud/safeHttpUrl.ts";

test("assertSafeHttpUrl allows https and loopback http URLs and rejects unsafe URLs", () => {
  assert.equal(
    assertSafeHttpUrl("https://api.lever.wang/oauth?code=1"),
    "https://api.lever.wang/oauth?code=1",
  );
  assert.equal(
    assertSafeHttpUrl("http://127.0.0.1:4778/callback"),
    "http://127.0.0.1:4778/callback",
  );
  assert.equal(
    assertSafeHttpUrl("http://localhost:8080/auth"),
    "http://localhost:8080/auth",
  );
  assert.equal(
    assertSafeHttpUrl("http://[::1]:8080/auth"),
    "http://[::1]:8080/auth",
  );

  for (const bad of [
    "",
    "   ",
    "not a url",
    "javascript:alert(1)",
    "data:text/html,<script>alert(1)</script>",
    "file:///etc/passwd",
    "ftp://example.com/file",
    "http://evil.example.com/oauth",
    "http://127.0.0.1.evil.com/oauth",
    "http://localhost.evil.com/oauth",
    "https://user:pass@api.example.com/oauth",
    "https://user@api.example.com/oauth",
  ]) {
    assert.throws(() => assertSafeHttpUrl(bad), `expected rejected: ${bad}`);
  }
});

test("assertSafeControlPlaneUrl normalizes root slash and rejects non-root path/query/hash", () => {
  assert.equal(
    assertSafeControlPlaneUrl("https://api.lever.wang"),
    "https://api.lever.wang",
  );
  assert.equal(
    assertSafeControlPlaneUrl("https://api.lever.wang/"),
    "https://api.lever.wang",
  );
  assert.equal(
    assertSafeControlPlaneUrl("http://127.0.0.1:8787/"),
    "http://127.0.0.1:8787",
  );
  assert.throws(() =>
    assertSafeControlPlaneUrl("https://api.lever.wang///"),
  );
  assert.throws(() =>
    assertSafeControlPlaneUrl("https://cp.example.com/lever/"),
  );
  assert.throws(() =>
    assertSafeControlPlaneUrl("https://cp.example.com/?token=1"),
  );
  assert.throws(() =>
    assertSafeControlPlaneUrl("https://cp.example.com/#frag"),
  );
  assert.throws(() => assertSafeControlPlaneUrl("http://evil.example.com"));
});

test("resolveControlPlaneBootState requires confirmation for unconfirmed ?cp= but keeps standard visits automatic", () => {
  const def = "https://api.lever.wang";

  // Standard visit without ?cp=
  assert.deepEqual(
    resolveControlPlaneBootState({ search: "", defaultControlPlane: def }),
    {
      activeUrl: def,
      pendingUrl: null,
      draftUrl: def,
      expandAdvanced: false,
      invalidQueryCp: false,
    },
  );

  // Visit with previously saved custom server (no ?cp=)
  assert.deepEqual(
    resolveControlPlaneBootState({
      search: "",
      savedControlPlane: "https://selfhosted.example.com/",
      defaultControlPlane: def,
    }),
    {
      activeUrl: "https://selfhosted.example.com",
      pendingUrl: null,
      draftUrl: "https://selfhosted.example.com",
      expandAdvanced: false,
      invalidQueryCp: false,
    },
  );

  // ?cp= matching default or already-saved server activates immediately
  assert.deepEqual(
    resolveControlPlaneBootState({
      search: "?cp=https%3A%2F%2Fapi.lever.wang%2F",
      defaultControlPlane: def,
    }),
    {
      activeUrl: def,
      pendingUrl: null,
      draftUrl: def,
      expandAdvanced: false,
      invalidQueryCp: false,
    },
  );
  assert.deepEqual(
    resolveControlPlaneBootState({
      search: "?cp=https%3A%2F%2Fselfhosted.example.com",
      savedControlPlane: "https://selfhosted.example.com",
      defaultControlPlane: def,
    }),
    {
      activeUrl: "https://selfhosted.example.com",
      pendingUrl: null,
      draftUrl: "https://selfhosted.example.com",
      expandAdvanced: false,
      invalidQueryCp: false,
    },
  );

  // Unconfirmed custom ?cp= must stay pending and NOT replace activeUrl yet
  assert.deepEqual(
    resolveControlPlaneBootState({
      search: "?cp=https%3A%2F%2Fattacker.example.com%2F",
      defaultControlPlane: def,
    }),
    {
      activeUrl: def,
      pendingUrl: "https://attacker.example.com",
      draftUrl: "https://attacker.example.com",
      expandAdvanced: true,
      invalidQueryCp: false,
    },
  );

  // Invalid / non-HTTPS ?cp= is rejected outright
  assert.deepEqual(
    resolveControlPlaneBootState({
      search: "?cp=http%3A%2F%2Fevil.example.com",
      defaultControlPlane: def,
    }),
    {
      activeUrl: def,
      pendingUrl: null,
      draftUrl: def,
      expandAdvanced: false,
      invalidQueryCp: true,
    },
  );
  assert.deepEqual(
    resolveControlPlaneBootState({
      search: "?cp=javascript%3Aalert(1)",
      defaultControlPlane: def,
    }),
    {
      activeUrl: def,
      pendingUrl: null,
      draftUrl: def,
      expandAdvanced: false,
      invalidQueryCp: true,
    },
  );
  assert.deepEqual(
    resolveControlPlaneBootState({
      search: "?cp=https%3A%2F%2Fattacker.example.com%2Fnested",
      defaultControlPlane: def,
    }),
    {
      activeUrl: def,
      pendingUrl: null,
      draftUrl: def,
      expandAdvanced: false,
      invalidQueryCp: true,
    },
  );
});
