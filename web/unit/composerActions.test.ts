import assert from "node:assert/strict";
import { test } from "node:test";
import {
  actionOptions,
  extractSideCommand,
  isSettledHistoryStatus,
  runtimeOptions,
} from "../src/features/chat/composerActions.ts";

test("runtimeOptions filters enabled and disabled skills while keeping core and built-in commands", () => {
  const options = runtimeOptions(
    [
      { name: "grill-me", description: "Interview me to align on a plan." },
      { name: "compact", description: "Summarize the current conversation" },
      { name: "goal", argumentHint: "objective", description: "Work toward a goal" },
      { name: "agy-customizations", description: "Built-in customization guide" },
      { name: "internal-search", description: "Internal search skill" },
      { name: "Project-Skill", description: "Workspace skill" },
      { name: "disabled-skill", description: "Disabled user skill" },
      { name: "plugin:disabled-short", description: "Disabled namespaced skill" },
      { name: "model", description: "Reserved command" },
      { name: "side", description: "Reserved side command" },
      { name: "GRILL-ME", description: "Case duplicate" },
    ],
    {
      skills: ["internal-search", "project-skill", "goal"],
      disabledSkills: ["disabled-skill", "disabled-short", "compact"],
    },
  );

  assert.deepEqual(
    options.map((option) => option.name),
    ["/compact", "/goal", "/grill-me", "/agy-customizations"],
  );
  assert.equal(options[1]?.description, "objective · Work toward a goal");
});

test("extractSideCommand parses leading /side and shifts reference offsets", () => {
  const withRef = extractSideCommand({
    text: "  /side  explain @app.go please",
    references: [
      {
        kind: "file",
        name: "app.go",
        path: "/repo/app.go",
        start: 17,
        end: 24,
      },
    ],
  });
  assert.equal(withRef.matched, true);
  assert.equal(withRef.hasDelimiter, true);
  assert.equal(withRef.text, "explain @app.go please");
  assert.equal(withRef.references[0]?.start, 8);
  assert.equal(withRef.references[0]?.end, 15);
  assert.equal(
    withRef.text.slice(withRef.references[0]!.start, withRef.references[0]!.end),
    "@app.go",
  );

  const multiline = extractSideCommand({
    text: "/SIDE\nwhat about caching?",
    references: [],
  });
  assert.deepEqual(multiline, {
    matched: true,
    hasDelimiter: true,
    text: "what about caching?",
    references: [],
  });

  const bare = extractSideCommand({ text: "/side", references: [] });
  assert.deepEqual(bare, {
    matched: true,
    hasDelimiter: false,
    text: "",
    references: [],
  });

  const trailingSpace = extractSideCommand({ text: "/side ", references: [] });
  assert.deepEqual(trailingSpace, {
    matched: true,
    hasDelimiter: true,
    text: "",
    references: [],
  });

  assert.equal(
    extractSideCommand({ text: "/sidebar question", references: [] }).matched,
    false,
  );
  assert.equal(
    extractSideCommand({ text: "first line\n/side second", references: [] })
      .matched,
    false,
  );
  assert.equal(
    extractSideCommand({
      text: "/side hello",
      references: [{ kind: "file", name: "side", path: "/side", start: 0, end: 5 }],
    }).matched,
    false,
  );
});

test("isSettledHistoryStatus excludes active and pre-execution statuses", () => {
  for (const settled of ["completed", "failed", "interrupted", "paused", "unknown"]) {
    assert.equal(isSettledHistoryStatus(settled), true, settled);
  }
  for (const activeOrPending of [
    "queued",
    "steering",
    "steered",
    "cancelled",
    "starting",
    "running",
    "waiting_user",
    "cancelling",
  ]) {
    assert.equal(isSettledHistoryStatus(activeOrPending), false, activeOrPending);
  }
});

test("actionOptions places contextual draft actions cleanly without crowding", () => {
  const t = ((key: string) => key) as unknown as Parameters<typeof actionOptions>[0];
  const baseCommands = [
    { id: "command:model", name: "/model", description: "Choose model", command: "model" as const },
  ];

  // With typed content: Save as draft appears near top; recall stays at bottom if drafts exist.
  const saving = actionOptions(t, baseCommands, [], [], "", undefined, {
    canSave: true,
    canRecall: true,
    draftCount: 2,
  });
  assert.equal(saving[0]?.id, "attach");
  assert.equal(saving[1]?.id, "saveDraft");
  assert.equal(saving[saving.length - 1]?.id, "drafts");
  assert.equal(saving[saving.length - 1]?.description, "2");

  // Empty composer with existing drafts: Recall draft surfaces right after attach.
  const recalling = actionOptions(t, baseCommands, [], [], "", undefined, {
    canSave: false,
    canRecall: true,
    draftCount: 3,
  });
  assert.equal(recalling[0]?.id, "attach");
  assert.equal(recalling[1]?.id, "drafts");
  assert.equal(recalling[1]?.description, "3");

  // Empty composer with zero drafts: Recall stays unobtrusive at the bottom.
  const emptyZero = actionOptions(t, baseCommands, [], [], "", undefined, {
    canSave: false,
    canRecall: true,
    draftCount: 0,
  });
  assert.equal(emptyZero[0]?.id, "attach");
  assert.notEqual(emptyZero[1]?.id, "drafts");
  assert.equal(emptyZero[emptyZero.length - 1]?.id, "drafts");
});
