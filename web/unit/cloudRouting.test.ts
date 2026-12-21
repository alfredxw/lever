import assert from "node:assert/strict";
import test from "node:test";
import {
  buildCloudSectionUrl,
  cloudPageToSection,
  cloudSectionToHash,
  cloudSectionToPage,
  parseCloudLocation,
  parsePairLinkIntoFields,
  parsePushNavigateMessage,
} from "../src/cloud/cloudRouting.ts";

test("relay login recognizes the desktop node ID and earlier pairing links", () => {
  for (const id of ["node", "host", "id"]) {
    const link = `leverdevice://pair?lan=127.0.0.1%3A1234&${id}=lab&pub=key&code=test`;
    assert.deepEqual(parsePairLinkIntoFields(link), {
      hostId: "lab", hostPub: "key", code: "test",
    });
  }
  assert.equal(parsePairLinkIntoFields("https://example.test/?node=lab"), null);
  assert.equal(parsePairLinkIntoFields("leverdevice://pair?node= "), null);
});

test("parseCloudLocation handles primary hash sections on static SPA hosts", () => {
  for (const [hash, section, page] of [
    ["#/agents", "agents", "agents"],
    ["#/works", "works", "tasks"],
    ["#/tasks", "works", "tasks"],
    ["#/automations", "automations", "automations"],
    ["#/devices", "devices", "devices"],
    ["#/settings", "settings", "settings"],
    ["#/admin", "admin", "admin"],
  ] as const) {
    assert.deepEqual(
      parseCloudLocation({ pathname: "/cloud.html", search: "", hash }),
      { section, page, hasDeepLinkQuery: false },
    );
  }

  assert.deepEqual(
    parseCloudLocation({ pathname: "/", search: "", hash: "#/inbox" }),
    {
      section: "inbox",
      page: "agents",
      target: { openInbox: true },
      hasDeepLinkQuery: false,
    },
  );
});

test("parseCloudLocation parses push deep-link query and structured device paths", () => {
  assert.deepEqual(
    parseCloudLocation({
      pathname: "/",
      search: "?cp=https%3A%2F%2Fapi.lever.wang",
      hash: "#/agents?host=host-1&chat=chat-2&topic=topic-3&run=run-4&request=req-5&agent=agent-6",
    }),
    {
      section: "agents",
      page: "agents",
      target: {
        hostId: "host-1",
        agentId: "agent-6",
        chatId: "chat-2",
        topicId: "topic-3",
        runId: "run-4",
        requestId: "req-5",
      },
      hasDeepLinkQuery: true,
    },
  );

  assert.deepEqual(
    parseCloudLocation({
      pathname: "/devices/host-9/chats/chat-8/topics/top-7/requests/req-6",
      search: "",
      hash: "",
    }),
    {
      section: "agents",
      page: "agents",
      target: {
        hostId: "host-9",
        chatId: "chat-8",
        topicId: "top-7",
        requestId: "req-6",
      },
      hasDeepLinkQuery: true,
    },
  );

  assert.deepEqual(
    parseCloudLocation({
      pathname: "/works",
      search: "",
      hash: "",
    }),
    {
      section: "works",
      page: "tasks",
      hasDeepLinkQuery: false,
    },
  );

  assert.deepEqual(
    parseCloudLocation({
      pathname: "/cloud.html",
      search: "",
      hash: "#/works?note=note-42&host=host-9",
    }),
    {
      section: "works",
      page: "tasks",
      target: {
        hostId: "host-9",
        noteId: "note-42",
      },
      hasDeepLinkQuery: true,
    },
  );
});

test("buildCloudSectionUrl preserves pathname and search query", () => {
  assert.equal(cloudSectionToHash("works"), "#/works");
  assert.equal(cloudSectionToPage("works"), "tasks");
  assert.equal(cloudPageToSection("tasks"), "works");
  assert.equal(cloudPageToSection("agents", true), "inbox");
  assert.equal(
    buildCloudSectionUrl("devices", {
      pathname: "/cloud.html",
      search: "?cp=https%3A%2F%2Fstaging.example.com",
    }),
    "/cloud.html?cp=https%3A%2F%2Fstaging.example.com#/devices",
  );
});

test("parsePushNavigateMessage supports structured targets and URL fallback", () => {
  assert.deepEqual(
    parsePushNavigateMessage({
      type: "lever:push-navigate",
      target: {
        hostId: "host-1",
        chatId: "chat-2",
        topicId: "topic-3",
        requestId: "req-9",
      },
    }),
    {
      section: "agents",
      page: "agents",
      target: {
        hostId: "host-1",
        chatId: "chat-2",
        topicId: "topic-3",
        requestId: "req-9",
      },
      hasDeepLinkQuery: false,
    },
  );

  assert.deepEqual(
    parsePushNavigateMessage({
      type: "lever:push-navigate",
      url: "https://app.lever.wang/#/agents?host=host-a&chat=chat-b&run=run-c",
    }),
    {
      section: "agents",
      page: "agents",
      target: {
        hostId: "host-a",
        chatId: "chat-b",
        runId: "run-c",
      },
      hasDeepLinkQuery: true,
    },
  );

  assert.equal(parsePushNavigateMessage({ type: "other" }), null);
});
