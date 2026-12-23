import assert from "node:assert/strict";
import test from "node:test";
import type { Catalog } from "../src/api/types.gen.ts";
import {
  AGENT_PERMISSION_POLICIES,
  canonicalPolicyForMode,
  isAgentPermissionSupported,
  normalizePermissionKey,
  resolveAgentPermissionForCatalog,
  resolveAgentPermissionResolution,
} from "../src/features/runtime/permissionPolicy.ts";

test("Profile offers inheritance and three explicit policies", () => {
  assert.deepEqual(AGENT_PERMISSION_POLICIES, ["", "ask", "auto", "full_access"]);
});

test("normalizePermissionKey splits camelCase, separators, and acronyms", () => {
  assert.equal(normalizePermissionKey("acceptEdits"), "accept_edits");
  assert.equal(normalizePermissionKey("bypassPermissions"), "bypass_permissions");
  assert.equal(normalizePermissionKey("dontAsk"), "dont_ask");
  assert.equal(normalizePermissionKey("YOLO"), "yolo");
  assert.equal(normalizePermissionKey("ACPMode"), "acp_mode");
  assert.equal(normalizePermissionKey("danger-full-access"), "danger_full_access");
  assert.equal(normalizePermissionKey("Workspace Write"), "workspace_write");

  assert.equal(canonicalPolicyForMode("acceptEdits"), "auto");
  assert.equal(canonicalPolicyForMode("bypassPermissions"), "full_access");
  assert.equal(canonicalPolicyForMode("workspace-write"), "auto");
  assert.equal(canonicalPolicyForMode("supervised"), "ask");
  assert.equal(canonicalPolicyForMode("plan"), "read_only");
});

test("permission previews consume structured policyResolutions and keep legacy fallback", () => {
  const structured = {
    defaultPermission: "build-mode",
    permissions: [
      { id: "review-mode", name: "Ask" },
      { id: "build-mode", name: "Auto" },
    ],
    policyPermissions: {
      ask: "review-mode",
      auto: "build-mode",
      full_access: "build-mode",
      read_only: "review-mode",
    },
    policyResolutions: {
      "": { permission: "build-mode", status: "stepped_down" },
      ask: { permission: "review-mode", status: "exact" },
      auto: { permission: "build-mode", status: "exact" },
      full_access: { permission: "build-mode", status: "stepped_down" },
      read_only: { permission: "review-mode", status: "stepped_down" },
    },
  } as unknown as Catalog;
  assert.equal(resolveAgentPermissionForCatalog("full_access", structured), "build-mode");
  assert.deepEqual(resolveAgentPermissionResolution("full_access", structured), {
    permission: "build-mode",
    status: "stepped_down",
  });
  assert.equal(isAgentPermissionSupported("full_access", structured), true);
  assert.equal(isAgentPermissionSupported("", structured), true);

  // YOLO-only runtime rejects ask/auto/inherit(auto).
  const yoloOnly = {
    defaultPermission: "",
    permissions: [{ id: "full-mode", name: "Full Access" }],
    policyPermissions: { full_access: "full-mode" },
    policyResolutions: {
      "": { status: "unsupported" },
      ask: { status: "unsupported" },
      auto: { status: "unsupported" },
      full_access: { permission: "full-mode", status: "exact" },
      read_only: { status: "unsupported" },
    },
  } as unknown as Catalog;
  assert.equal(isAgentPermissionSupported("full_access", yoloOnly), true);
  assert.equal(isAgentPermissionSupported("ask", yoloOnly), false);
  assert.equal(isAgentPermissionSupported("", yoloOnly), false);

  // Older host sending only policyPermissions (no policyResolutions).
  const legacyCatalog = {
    defaultPermission: "default-native",
    permissions: [{ id: "manual-42", name: "Ask" }],
    policyPermissions: { ask: "manual-42", full_access: "turbo" },
  } as unknown as Catalog;
  assert.equal(resolveAgentPermissionForCatalog("", legacyCatalog), "default-native");
  assert.equal(resolveAgentPermissionForCatalog("ask", legacyCatalog), "manual-42");
  assert.equal(resolveAgentPermissionForCatalog("full_access", legacyCatalog), "turbo");
  assert.equal(resolveAgentPermissionForCatalog("auto", legacyCatalog), "");
  assert.equal(resolveAgentPermissionForCatalog("ask", undefined), "");

  assert.equal(isAgentPermissionSupported("", legacyCatalog), true);
  assert.equal(isAgentPermissionSupported("ask", legacyCatalog), true);
  assert.equal(isAgentPermissionSupported("full_access", legacyCatalog), true);
  assert.equal(isAgentPermissionSupported("auto", legacyCatalog), false);
  assert.equal(isAgentPermissionSupported("ask", undefined), true);
});

test("mode-less runtimes advertise runtime_managed for supported policies", () => {
  const modeLess = {
    defaultPermission: "",
    permissions: [],
    policyPermissions: { ask: "", auto: "", full_access: "" },
    policyResolutions: {
      "": { status: "runtime_managed" },
      ask: { status: "runtime_managed" },
      auto: { status: "runtime_managed" },
      full_access: { status: "runtime_managed" },
      read_only: { status: "unsupported" },
    },
  } as unknown as Catalog;
  assert.equal(resolveAgentPermissionForCatalog("full_access", modeLess), "");
  assert.equal(isAgentPermissionSupported("", modeLess), true);
  assert.equal(isAgentPermissionSupported("ask", modeLess), true);
  assert.equal(isAgentPermissionSupported("auto", modeLess), true);
  assert.equal(isAgentPermissionSupported("full_access", modeLess), true);
  assert.equal(isAgentPermissionSupported("read_only", modeLess), false);

  const provisional = { ...modeLess, provisional: true } as Catalog;
  assert.equal(isAgentPermissionSupported("read_only", provisional), true);
});
