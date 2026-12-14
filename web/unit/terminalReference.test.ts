import assert from "node:assert/strict";
import test from "node:test";
import { MaxTerminalSnippetBytes } from "../src/api/types.gen.ts";
import {
  buildTerminalChatContext,
  detectSensitiveTerminalText,
  normalizeTerminalSnippetText,
} from "../src/features/terminal/terminalReference.ts";

test("normalizeTerminalSnippetText strips outer blank lines and trailing spaces", () => {
  assert.equal(
    normalizeTerminalSnippetText("\r\n  \r\nerror: boom   \r\n  at line 2\t\r\n\r\n"),
    "error: boom\n  at line 2",
  );
  assert.equal(normalizeTerminalSnippetText("   \n\t\n"), "");
});

test("buildTerminalChatContext creates compact terminalOutput reference", () => {
  const result = buildTerminalChatContext({
    terminalId: "term-1",
    cwd: "/workspace/lever",
    command: "go test ./...",
    exitCode: 1,
    text: "--- FAIL: TestFoo\n  boom\n",
    fallbackLabel: "Terminal",
    formatLines: (n) => `${n} lines`,
    prefillText: "Please fix this error",
  });
  assert.ok(result && result.kind === "reference");
  assert.equal(result.reference.kind, "terminalOutput");
  assert.equal(result.reference.name, "go test ./... · exit 1");
  assert.equal(result.reference.terminal?.lines, 2);
  assert.equal(result.reference.terminal?.exitCode, 1);
  assert.equal(result.reference.terminal?.sensitiveHint, undefined);
  assert.equal(result.prefillText, "Please fix this error");
});

test("buildTerminalChatContext flags high-confidence secrets without mutating text", () => {
  const secretText = "Authorization: Bearer " + "x".repeat(24);
  assert.equal(detectSensitiveTerminalText(secretText), true);
  const result = buildTerminalChatContext({
    cwd: "/repo/api",
    text: secretText,
    fallbackLabel: "Terminal",
    formatLines: (n) => `${n} lines`,
  });
  assert.ok(result && result.kind === "reference");
  assert.equal(result.reference.terminal?.sensitiveHint, true);
  assert.equal(result.reference.terminal?.text, secretText);
});

test("buildTerminalChatContext converts oversized selections to a text file attachment", () => {
  const huge = "x".repeat(MaxTerminalSnippetBytes + 1024);
  const result = buildTerminalChatContext({
    cwd: "/repo/app",
    command: "pnpm build",
    exitCode: 2,
    text: huge,
    fallbackLabel: "Terminal",
    formatLines: (n) => `${n} lines`,
  });
  assert.ok(result && result.kind === "file");
  assert.equal(result.file.name, "terminal-output.txt");
  assert.equal(result.file.type, "text/plain");
});
