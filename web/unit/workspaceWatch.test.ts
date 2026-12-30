import assert from "node:assert/strict";
import { describe, it } from "node:test";
import {
  peerRealtimeConfig,
  workspaceWatchSpec,
} from "../src/api/peerTransport.ts";
import {
  classifyWorkspaceChangeEvent,
  createMinGapThrottle,
  runOrDeferTreeInvalidation,
  setFileTreeEditing,
} from "../src/features/files/workspaceWatchModel.ts";

describe("workspaceWatchSpec and realtime channels", () => {
  it("encodes agent, session, and workingCopy scopes consistently", () => {
    assert.equal(workspaceWatchSpec("agent-1"), "agent-1");
    assert.equal(workspaceWatchSpec("agent-1", "sess-2"), "agent-1:s:sess-2");
    assert.equal(
      workspaceWatchSpec("agent-1", undefined, "wc-3"),
      "agent-1:w:wc-3",
    );
    assert.equal(
      workspaceWatchSpec("agent-1", "sess-2", "wc-3"),
      "agent-1:s:sess-2",
    );
    assert.equal(workspaceWatchSpec("   "), "");

    const localRt = peerRealtimeConfig(null);
    assert.equal(localRt.workspaceChannel("agent-1"), "local:ws:agent-1");

    const peerRt = peerRealtimeConfig({
      nodeId: "node-9",
      spaceId: "space-1",
      node: {
        nodeId: "node-9",
        name: "Mac",
        platform: "darwin",
        online: true,
        draining: false,
        accessLevel: "workspace",
        canControl: true,
        readOnlyFs: false,
        features: ["fs_v1"],
      },
    });
    assert.equal(
      peerRt.workspaceChannel("agent-1:s:sess-2"),
      "node:node-9:ws:agent-1:s:sess-2",
    );
  });
});

describe("classifyWorkspaceChangeEvent", () => {
  it("targets affected dirs and matches open file modified vs removed", () => {
    const mod = classifyWorkspaceChangeEvent(
      {
        type: "workspace-changed",
        rootId: "root-1",
        dirs: ["src/app"],
        paths: ["src/app/main.ts"],
        gitStatus: true,
      },
      { rootId: "root-1", path: "src/app/main.ts" },
    );
    assert.deepEqual(mod.refreshDirs, ["src/app"]);
    assert.equal(mod.refreshSearch, true);
    assert.equal(mod.refreshGitStatus, true);
    assert.equal(mod.refreshGitRefs, false);
    assert.equal(mod.openFileAction, "modified");

    const rem = classifyWorkspaceChangeEvent(
      {
        type: "workspace-changed",
        rootId: "root-1",
        dirs: ["src/app"],
        removed: ["src/app/main.ts"],
        gitStatus: true,
      },
      { rootId: "root-1", path: "src/app/main.ts" },
    );
    assert.equal(rem.openFileAction, "removed");

    const otherRoot = classifyWorkspaceChangeEvent(
      {
        type: "workspace-changed",
        rootId: "root-2",
        dirs: ["src/app"],
        paths: ["src/app/main.ts"],
      },
      { rootId: "root-1", path: "src/app/main.ts" },
    );
    assert.equal(otherRoot.openFileAction, "none");
  });

  it("handles overflow and git-ref-only updates cleanly", () => {
    const ov = classifyWorkspaceChangeEvent(
      { type: "workspace-changed", overflow: true },
      { rootId: "root-1", path: "README.md" },
    );
    assert.equal(ov.refreshDirs, "all");
    assert.equal(ov.refreshSearch, true);
    assert.equal(ov.refreshGitStatus, true);
    assert.equal(ov.refreshGitRefs, true);
    assert.equal(ov.openFileAction, "modified");

    const refsOnly = classifyWorkspaceChangeEvent(
      { type: "workspace-changed", gitRefs: true, gitStatus: true },
      { rootId: "root-1", path: "README.md" },
    );
    assert.equal(refsOnly.refreshDirs, null);
    assert.equal(refsOnly.refreshSearch, false);
    assert.equal(refsOnly.refreshGitStatus, true);
    assert.equal(refsOnly.refreshGitRefs, true);
    assert.equal(refsOnly.openFileAction, "none");
  });
});

describe("createMinGapThrottle", () => {
  it("enforces leading+trailing min gap and defers while hidden", async () => {
    let calls = 0;
    let hidden = false;
    const throttle = createMinGapThrottle(() => {
      calls++;
    }, 50, { isPaused: () => hidden });

    // Leading call fires immediately.
    throttle.trigger();
    assert.equal(calls, 1);

    // Burst within 50ms collapses to 1 trailing call.
    throttle.trigger();
    throttle.trigger();
    assert.equal(calls, 1);
    await new Promise((r) => setTimeout(r, 70));
    assert.equal(calls, 2);

    // While hidden, triggers defer until flushIfPending on reveal.
    hidden = true;
    await new Promise((r) => setTimeout(r, 60));
    throttle.trigger();
    assert.equal(calls, 2);

    hidden = false;
    throttle.flushIfPending();
    assert.equal(calls, 3);
    throttle.cancel();
  });
});

describe("FileTree inline-edit invalidation deferral", () => {
  it("defers invalidations while editing and replays once editing ends", () => {
    let flushed = 0;
    setFileTreeEditing("/agents/a1", true);
    runOrDeferTreeInvalidation("/agents/a1", () => {
      flushed++;
    });
    assert.equal(flushed, 0);

    // Unrelated tree is unaffected.
    let otherFlushed = 0;
    runOrDeferTreeInvalidation("/agents/a2", () => {
      otherFlushed++;
    });
    assert.equal(otherFlushed, 1);

    setFileTreeEditing("/agents/a1", false);
    assert.equal(flushed, 1);
  });
});
