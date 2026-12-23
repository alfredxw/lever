import assert from "node:assert/strict";
import { describe, it } from "node:test";
import {
  classifySaveAck,
  coalescePendingRemoteUpdate,
  mergeMobileNoteProject,
  mergeMobileNoteTitle,
  normalizeMobileNoteProject,
  normalizeMobileNoteTitle,
  reconcileRemoteMetaField,
} from "../src/mobile-note/syncState.ts";

describe("mobile-note sync state (anti self-conflict)", () => {
  it("treats unmerged save ACK while user keeps typing as advance-only (never self-conflict)", () => {
    const action = classifySaveAck({
      seq: 2,
      lastAckSeq: 1,
      merged: false,
      dirtyContent: true,
      dirtyMeta: false,
      ackClientEditGen: 1,
      ackSessionId: "sess-a",
      currentEditGen: 2,
      currentSessionId: "sess-a",
      docMatchesSent: false,
      metaMatchesSent: true,
    });
    assert.equal(action, "advance-only");
  });

  it("ignores stale/out-of-order save ACK sequences", () => {
    const action = classifySaveAck({
      seq: 3,
      lastAckSeq: 4,
      merged: true,
      dirtyContent: false,
      dirtyMeta: false,
      ackClientEditGen: 1,
      ackSessionId: "sess-a",
      currentEditGen: 1,
      currentSessionId: "sess-a",
      docMatchesSent: true,
      metaMatchesSent: true,
    });
    assert.equal(action, "ignore");
  });

  it("applies server-merged ACK directly when no newer local edits happened during RTT", () => {
    const action = classifySaveAck({
      seq: 5,
      lastAckSeq: 4,
      merged: true,
      dirtyContent: false,
      dirtyMeta: false,
      ackClientEditGen: 3,
      ackSessionId: "sess-a",
      currentEditGen: 3,
      currentSessionId: "sess-a",
      docMatchesSent: true,
      metaMatchesSent: true,
    });
    assert.equal(action, "apply-merged-clean");
  });

  it("rebases server-merged ACK when user typed during RTT even across remounted editor sessions", () => {
    const action = classifySaveAck({
      seq: 6,
      lastAckSeq: 5,
      merged: true,
      dirtyContent: false,
      dirtyMeta: false,
      ackClientEditGen: 50, // larger number from a different session must NOT mask doc divergence
      ackSessionId: "sess-old",
      currentEditGen: 2,
      currentSessionId: "sess-new",
      docMatchesSent: false,
      metaMatchesSent: true,
    });
    assert.equal(action, "rebase-merged");
  });

  it("avoids false title/project conflicts for trailing whitespace and blank-note placeholder", () => {
    assert.equal(normalizeMobileNoteTitle("   "), "未命名笔记");
    // Blank note edited on phone vs server returning normalized "未命名笔记"
    assert.equal(mergeMobileNoteTitle("", "", "未命名笔记"), "");
    // User typing with trailing space vs server returning trimmed title
    assert.equal(mergeMobileNoteTitle("Old", "Plan ", "Plan"), "Plan ");
    // Project trailing space vs server trimmed project
    assert.equal(mergeMobileNoteProject("", "lever ", "lever"), "lever ");
    // Remote rename while local untouched takes remote
    assert.equal(mergeMobileNoteTitle("Old", "Old", "New"), "New");
    // True divergent renames still surface conflict
    assert.equal(mergeMobileNoteTitle("Old", "Phone", "Desktop"), null);
    assert.equal(mergeMobileNoteProject("a", "b", "c"), null);
  });

  it("keeps focused title/project DOM and lastSynced baseline in sync without desyncing", () => {
    // Focused input with no uncommitted local edits updates BOTH DOM and lastSynced baseline.
    const focusedClean = reconcileRemoteMetaField({
      incoming: "Renamed on Desktop",
      currentValue: "Old Title",
      lastSynced: "Old Title",
      dirtyMeta: false,
      composing: false,
      normalize: normalizeMobileNoteTitle,
    });
    assert.deepEqual(focusedClean, {
      value: "Renamed on Desktop",
      lastSynced: "Renamed on Desktop",
      changedDom: true,
    });

    // Active IME composition defers BOTH DOM and lastSynced (never advances baseline while skipping DOM!).
    const duringIme = reconcileRemoteMetaField({
      incoming: "Renamed on Desktop",
      currentValue: "Old Title",
      lastSynced: "Old Title",
      dirtyMeta: false,
      composing: true,
      normalize: normalizeMobileNoteTitle,
    });
    assert.deepEqual(duringIme, {
      value: "Old Title",
      lastSynced: "Old Title",
      changedDom: false,
      deferred: "Renamed on Desktop",
    });

    // Uncommitted local edit preserves DOM and leaves lastSynced untouched so real conflicts are detected.
    const localEdited = reconcileRemoteMetaField({
      incoming: "Desktop Project",
      currentValue: "Phone Project",
      lastSynced: "Old Project",
      dirtyMeta: true,
      composing: false,
      normalize: normalizeMobileNoteProject,
    });
    assert.deepEqual(localEdited, {
      value: "Phone Project",
      lastSynced: "Old Project",
      changedDom: false,
    });

    // External window.leverNote.sync({ title, project }) advances baseline alongside DOM.
    const syncedProject = reconcileRemoteMetaField({
      incoming: "ops",
      currentValue: "core",
      lastSynced: "core",
      dirtyMeta: false,
      composing: false,
      normalize: normalizeMobileNoteProject,
    });
    assert.deepEqual(syncedProject, {
      value: "ops",
      lastSynced: "ops",
      changedDom: true,
    });
  });

  it("preserves earliest baseMarkdown/baseTitle/baseProject when coalescing remote updates during CJK IME composition", () => {
    const first = coalescePendingRemoteUpdate(null, {
      version: "v2",
      title: "Title v2",
      project: "proj-v2",
      markdown: "line 1\nremote 1",
      baseMarkdown: "line 1",
      baseTitle: "Title v1",
      baseProject: "proj-v1",
    });
    const second = coalescePendingRemoteUpdate(first, {
      version: "v3",
      title: "Title v3",
      markdown: "line 1\nremote 1\nremote 2",
      baseMarkdown: "line 1\nremote 1",
      baseTitle: "Title v2",
      baseProject: "proj-v2",
    });
    assert.deepEqual(second, {
      version: "v3",
      title: "Title v3",
      project: "proj-v2",
      markdown: "line 1\nremote 1\nremote 2",
      baseMarkdown: "line 1",
      baseTitle: "Title v1",
      baseProject: "proj-v1",
    });
  });
});
