import assert from "node:assert/strict";
import test from "node:test";
import {
  companionPane,
  defaultOpenPane,
  locateChatPane,
  moveWorkspaceTab,
  primaryTabPane,
  resolveOpenTopicTab,
  resolveTopicPanes,
  type PaneTab,
  type TopicHostTab,
} from "../src/components/workbench/workspacePanes.ts";

test("defaultOpenPane fills an empty main pane even when activePane is side", () => {
  const onlySide: PaneTab[] = [{ id: "topic:t1", pane: "side" }];
  assert.equal(defaultOpenPane(onlySide, "side", "chat-1"), "main");
  assert.equal(defaultOpenPane(onlySide, "side", "files"), "main");
  // Existing side tab stays in side; explicit side requests stay in side.
  assert.equal(defaultOpenPane(onlySide, "side", "topic:t1"), "side");
  assert.equal(defaultOpenPane(onlySide, "side", "draft", "side"), "side");

  // Once main has tabs, unspecified opens still follow activePane.
  const split: PaneTab[] = [
    { id: "chat-1", pane: "main" },
    { id: "files", pane: "side" },
  ];
  assert.equal(defaultOpenPane(split, "side", "files:a"), "side");
  assert.equal(defaultOpenPane(split, "main", "files:a"), "main");
  assert.equal(defaultOpenPane(split, "side", "chat-1"), "main");
});

test("primaryTabPane keeps open Chats in place and opens new Chats in main", () => {
  const split: PaneTab[] = [
    { id: "chat-1", pane: "main" },
    { id: "topic:t1", pane: "side" },
  ];
  assert.equal(primaryTabPane(split, "chat-2"), "main");
  assert.equal(primaryTabPane(split, "chat-2", "side"), "side");

  const movedChat: PaneTab[] = [{ id: "chat-1", pane: "side" }];
  assert.equal(primaryTabPane(movedChat, "chat-1"), "side");
  assert.equal(primaryTabPane(movedChat, "chat-2"), "main");
});

test("companionPane opens opposite the originating pane or fills an empty main pane", () => {
  const split: PaneTab[] = [
    { id: "chat-1", pane: "main" },
    { id: "topic:t1", pane: "side" },
  ];
  assert.equal(companionPane(split, "main"), "side");
  assert.equal(companionPane(split, "side"), "main");
  assert.equal(companionPane(split), "side");
  assert.equal(companionPane([{ id: "topic:t1", pane: "side" }]), "main");
  assert.equal(companionPane([]), "main");
});

test("resolveTopicPanes separates colliding Chat and Topic tabs when revealing in Chat", () => {
  // Canonical closed or normal split cases.
  assert.deepEqual(
    resolveTopicPanes({
      tabs: [],
      chatId: "chat-1",
      topicTabId: "topic:t1",
      revealInChat: true,
    }),
    { chatPane: "main", topicPane: "side" },
  );
  assert.deepEqual(
    resolveTopicPanes({
      tabs: [{ id: "chat-1", pane: "main" }],
      chatId: "chat-1",
      topicTabId: "topic:t1",
      revealInChat: true,
    }),
    { chatPane: "main", topicPane: "side" },
  );

  // Colliding in side or main keeps the hub/chat in place and moves the session opposite it.
  assert.deepEqual(
    resolveTopicPanes({
      tabs: [
        { id: "chat-1", pane: "side" },
        { id: "topic:t1", pane: "side" },
      ],
      chatId: "chat-1",
      topicTabId: "topic:t1",
      revealInChat: true,
    }),
    { chatPane: "side", topicPane: "main" },
  );
  assert.deepEqual(
    resolveTopicPanes({
      tabs: [
        { id: "chat-1", pane: "main" },
        { id: "topic:t1", pane: "main" },
      ],
      chatId: "chat-1",
      topicTabId: "topic:t1",
      revealInChat: true,
    }),
    { chatPane: "main", topicPane: "side" },
  );

  // Already in opposite panes preserves their homes.
  assert.deepEqual(
    resolveTopicPanes({
      tabs: [
        { id: "chat-1", pane: "side" },
        { id: "topic:t1", pane: "main" },
      ],
      chatId: "chat-1",
      topicTabId: "topic:t1",
      revealInChat: true,
    }),
    { chatPane: "side", topicPane: "main" },
  );

  // Without revealInChat, clicking an already-moved Topic keeps its pane.
  assert.deepEqual(
    resolveTopicPanes({
      tabs: [
        { id: "chat-1", pane: "main" },
        { id: "topic:t1", pane: "main" },
      ],
      chatId: "chat-1",
      topicTabId: "topic:t1",
      revealInChat: false,
    }),
    { chatPane: undefined, topicPane: "main" },
  );

  // Symmetric hub placement: hub on left opens session on right; hub on right opens session on left.
  assert.deepEqual(
    resolveTopicPanes({
      tabs: [{ id: "chats:a1", pane: "main" }],
      chatId: "chats:a1",
      topicTabId: "topic:s1",
      revealInChat: false,
    }),
    { chatPane: undefined, topicPane: "side" },
  );
  assert.deepEqual(
    resolveTopicPanes({
      tabs: [{ id: "chats:a1", pane: "side" }],
      chatId: "chats:a1",
      topicTabId: "topic:s1",
      revealInChat: false,
    }),
    { chatPane: undefined, topicPane: "main" },
  );
  // When hub is closed, sessions respect activePane (or fill empty main).
  assert.deepEqual(
    resolveTopicPanes({
      tabs: [
        { id: "topic:s0", pane: "main" },
        { id: "files", pane: "side" },
      ],
      chatId: "chats:a1",
      topicTabId: "topic:s1",
      activePane: "side",
      revealInChat: false,
    }),
    { chatPane: undefined, topicPane: "side" },
  );
});

test("locateChatPane opens parent Chat opposite an open source Topic or in main", () => {
  assert.equal(
    locateChatPane({
      tabs: [{ id: "topic:t1", pane: "side" }],
      chatId: "chat-1",
      sourceTopicTabId: "topic:t1",
    }),
    "main",
  );
  assert.equal(
    locateChatPane({
      tabs: [{ id: "topic:t1", pane: "main" }],
      chatId: "chat-1",
      sourceTopicTabId: "topic:t1",
    }),
    "side",
  );
  // Colliding parent Chat in the same pane moves to the opposite pane.
  assert.equal(
    locateChatPane({
      tabs: [
        { id: "topic:t1", pane: "side" },
        { id: "chat-1", pane: "side" },
      ],
      chatId: "chat-1",
      sourceTopicTabId: "topic:t1",
    }),
    "main",
  );
  // Without an open source Topic, default to main even if another side tab exists.
  assert.equal(
    locateChatPane({
      tabs: [{ id: "topic:other", pane: "side" }],
      chatId: "chat-1",
      sourceTopicTabId: "topic:t1",
    }),
    "main",
  );
});

test("moveWorkspaceTab reorders within a pane and inserts before targetId across panes", () => {
  const paneIds = (tabs: readonly PaneTab[] | undefined, pane: "main" | "side") =>
    tabs?.filter((tab) => (tab.pane ?? "main") === pane).map((tab) => tab.id);

  const split: PaneTab[] = [
    { id: "m1", pane: "main" },
    { id: "m2", pane: "main" },
    { id: "s1", pane: "side" },
    { id: "s2", pane: "side" },
  ];

  // Cross-pane from earlier array index (main -> side) inserts BEFORE the target tab.
  const toSideFirst = moveWorkspaceTab(split, "m1", "side", "s1");
  assert.deepEqual(paneIds(toSideFirst, "main"), ["m2"]);
  assert.deepEqual(paneIds(toSideFirst, "side"), ["m1", "s1", "s2"]);

  const toSideMiddle = moveWorkspaceTab(split, "m1", "side", "s2");
  assert.deepEqual(paneIds(toSideMiddle, "main"), ["m2"]);
  assert.deepEqual(paneIds(toSideMiddle, "side"), ["s1", "m1", "s2"]);

  const toSideEnd = moveWorkspaceTab(split, "m1", "side");
  assert.deepEqual(paneIds(toSideEnd, "main"), ["m2"]);
  assert.deepEqual(paneIds(toSideEnd, "side"), ["s1", "s2", "m1"]);

  // Interleaved array order does not affect cross-pane insertion before targetId.
  const interleaved: PaneTab[] = [
    { id: "m1", pane: "main" },
    { id: "s1", pane: "side" },
    { id: "m2", pane: "main" },
    { id: "m3", pane: "main" },
  ];
  assert.deepEqual(
    paneIds(moveWorkspaceTab(interleaved, "s1", "main", "m1"), "main"),
    ["s1", "m1", "m2", "m3"],
  );
  assert.deepEqual(
    paneIds(moveWorkspaceTab(interleaved, "s1", "main", "m3"), "main"),
    ["m1", "m2", "s1", "m3"],
  );
  assert.deepEqual(
    paneIds(moveWorkspaceTab(interleaved, "s1", "main"), "main"),
    ["m1", "m2", "m3", "s1"],
  );

  // Same-pane reordering preserves sortable swap semantics in both directions.
  const threeMain: PaneTab[] = [
    { id: "a", pane: "main" },
    { id: "b", pane: "main" },
    { id: "c", pane: "main" },
  ];
  assert.deepEqual(
    paneIds(moveWorkspaceTab(threeMain, "a", "main", "b"), "main"),
    ["b", "a", "c"],
  );
  assert.deepEqual(
    paneIds(moveWorkspaceTab(threeMain, "c", "main", "a"), "main"),
    ["c", "a", "b"],
  );

  // No-op and invalid target guards return undefined.
  assert.equal(moveWorkspaceTab(threeMain, "a", "main", "a"), undefined);
  assert.equal(moveWorkspaceTab(split, "m1", "side", "m2"), undefined);
  assert.equal(moveWorkspaceTab(split, "missing", "side"), undefined);
});

test("resolveOpenTopicTab reuses active, visible, and background inline Topic views", () => {
  const hubInline: TopicHostTab = {
    id: "chats:agent-1",
    kind: "chats",
    pane: "main",
    chatMode: "chat",
    expandedTopicId: "topic-1",
  };
  const detachedInline: TopicHostTab = {
    id: "chat-2",
    kind: "chat",
    pane: "side",
    expandedTopicId: "topic-1",
  };
  const standalone: TopicHostTab = {
    id: "topic:topic-1",
    kind: "topic",
    pane: "side",
    topic: { sessionId: "topic-1" },
  };
  const diffSide: TopicHostTab = {
    id: "diff:topic-1",
    kind: "diff",
    pane: "side",
  };
  const filesMain: TopicHostTab = {
    id: "files",
    kind: "files",
    pane: "main",
  };

  // Active inline Topic view in main stays in place instead of opening a side Topic tab.
  assert.equal(
    resolveOpenTopicTab({
      tabs: [hubInline],
      sessionId: "topic-1",
      activeTab: hubInline,
      mainTab: hubInline,
    })?.id,
    "chats:agent-1",
  );

  // Active Diff in side reuses visible inline Topic in main (keeping Diff open).
  assert.equal(
    resolveOpenTopicTab({
      tabs: [hubInline, diffSide],
      sessionId: "topic-1",
      activeTab: diffSide,
      mainTab: hubInline,
      sideTab: diffSide,
      split: true,
      maximized: false,
    })?.id,
    "chats:agent-1",
  );

  // Detached inline Topic in visible side pane is reused when main holds a tool tab.
  assert.equal(
    resolveOpenTopicTab({
      tabs: [filesMain, detachedInline],
      sessionId: "topic-1",
      activeTab: filesMain,
      mainTab: filesMain,
      sideTab: detachedInline,
      split: true,
    })?.id,
    "chat-2",
  );

  // When both inline and standalone Topic tabs are open, keep whichever pane is active.
  assert.equal(
    resolveOpenTopicTab({
      tabs: [hubInline, standalone],
      sessionId: "topic-1",
      activeTab: hubInline,
      mainTab: hubInline,
      sideTab: standalone,
      split: true,
    })?.id,
    "chats:agent-1",
  );
  assert.equal(
    resolveOpenTopicTab({
      tabs: [hubInline, standalone],
      sessionId: "topic-1",
      activeTab: standalone,
      mainTab: hubInline,
      sideTab: standalone,
      split: true,
    })?.id,
    "topic:topic-1",
  );

  // Hidden inline Topic tab (e.g. behind maximized side pane) is still reused if no standalone tab exists.
  assert.equal(
    resolveOpenTopicTab({
      tabs: [hubInline, diffSide],
      sessionId: "topic-1",
      activeTab: diffSide,
      mainTab: hubInline,
      sideTab: diffSide,
      split: true,
      maximized: true,
    })?.id,
    "chats:agent-1",
  );

  // When neither is visible, prefer an already-open standalone Topic tab over a background inline tab.
  assert.equal(
    resolveOpenTopicTab({
      tabs: [hubInline, standalone, filesMain],
      sessionId: "topic-1",
      activeTab: filesMain,
      mainTab: filesMain,
    })?.id,
    "topic:topic-1",
  );

  // Ignore draft chat hub, empty agent chats, and mismatched/cleared expandedTopicId.
  const draftHub: TopicHostTab = { ...hubInline, chatMode: "draft" };
  assert.equal(
    resolveOpenTopicTab({
      tabs: [draftHub],
      sessionId: "topic-1",
      activeTab: draftHub,
      mainTab: draftHub,
    }),
    undefined,
  );
  assert.equal(
    resolveOpenTopicTab({
      tabs: [hubInline],
      sessionId: "topic-1",
      activeTab: hubInline,
      mainTab: hubInline,
      hasAgentChats: false,
    }),
    undefined,
  );
  assert.equal(
    resolveOpenTopicTab({
      tabs: [hubInline],
      sessionId: "topic-2",
      activeTab: hubInline,
      mainTab: hubInline,
    }),
    undefined,
  );
  const listHub: TopicHostTab = {
    id: "chats:agent-1",
    kind: "chats",
    pane: "main",
    chatMode: "all",
  };
  assert.equal(
    resolveOpenTopicTab({
      tabs: [listHub],
      sessionId: "topic-1",
      activeTab: listHub,
      mainTab: listHub,
    }),
    undefined,
  );
});
