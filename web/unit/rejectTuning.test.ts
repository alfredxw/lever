import assert from "node:assert/strict";
import test from "node:test";
import type { HostRuntime } from "../src/api/hostContext.tsx";
import type { SendInput } from "../src/api/types.gen.ts";
import type { AttentionItem } from "../src/features/inbox/attentionModel.ts";
import { dispatchRejectTuningTurn } from "../src/features/inbox/rejectTuning.ts";

async function dispatch(
  target: Partial<AttentionItem>,
  feedback = "less often",
  failure?: Error,
) {
  const requests: SendInput[] = [];
  const host = {
    async api(path: string, input: SendInput, method: string) {
      assert.equal(path, "/messages");
      assert.equal(method, "POST");
      requests.push(input);
      if (failure) throw failure;
    },
  } as unknown as HostRuntime;
  const result = await dispatchRejectTuningTurn({
    host,
    item: { title: "Report", ...target } as AttentionItem,
    feedback,
    fallbackAgentId: "secretary",
    zh: false,
  });
  return { requests, result };
}

test("existing chats never include a new-chat agent, even with a fallback", async () => {
  for (const agentId of ["owner", undefined]) {
    const { requests, result } = await dispatch({ chatId: "c", agentId });
    assert.equal(result.sent, true);
    assert.equal(requests.length, 1);
    const [input] = requests;
    assert.equal(input.chatId, "c");
    assert.equal(input.operation, "main");
    assert.equal(input.agentId, undefined);
    assert.equal(input.sessionId, undefined);
  }
});

test("topic feedback replies in the original session", async () => {
  const { requests, result } = await dispatch({
    chatId: "c",
    agentId: "owner",
    sessionId: "s",
    topicId: "s",
  });
  assert.equal(result.sent, true);
  const [input] = requests;
  assert.equal(input.chatId, "c");
  assert.equal(input.operation, "reply");
  assert.equal(input.sessionId, "s");
  assert.equal(input.agentId, undefined);
});

test("without a chat, start a main message with the owner or fallback", async () => {
  for (const agentId of ["owner", undefined]) {
    const { requests, result } = await dispatch({ agentId });
    assert.equal(result.sent, true);
    const [input] = requests;
    assert.equal(input.chatId, "");
    assert.equal(input.agentId, agentId ?? "secretary");
    assert.equal(input.operation, "main");
    assert.equal(input.sessionId, undefined);
  }
});

test("blank feedback skips dispatch", async () => {
  assert.deepEqual(await dispatch({ chatId: "c" }, "  "), {
    requests: [],
    result: { sent: false },
  });
});

test("report delivery failure separately without retrying the rejection", async () => {
  const { requests, result } = await dispatch(
    { chatId: "c" },
    "note",
    new Error("offline"),
  );
  assert.equal(requests.length, 1);
  assert.deepEqual(result, { sent: false, error: "offline" });
});
