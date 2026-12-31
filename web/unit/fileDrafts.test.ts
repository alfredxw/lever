import assert from "node:assert/strict";
import { registerHooks } from "node:module";
import test, { type TestContext } from "node:test";
import { setImmediate } from "node:timers/promises";
import type { FileContent, FileWrite } from "../src/api/types.gen.ts";

// Read the hook's shared store directly, without mounting a browser editor.
const stubs: Record<string, string> = {
  react:
    "export function useEffect() {} export const useSyncExternalStore = (_, read) => read();",
  "@/api/hostContext": `
    import { QueryClient } from "${import.meta.resolve("@tanstack/react-query")}";
    const client = new QueryClient();
    export const useHost = () => ({ id: "test", client });`,
  "@/i18n": "export default { t: key => key };",
  sonner: "export const toast = { error() {} };",
};
const hooks = registerHooks({
  resolve(name, context, next) {
    if (context.parentURL?.endsWith("/fileDrafts.ts") && stubs[name]) {
      return {
        url: `data:text/javascript,${encodeURIComponent(stubs[name])}`,
        shortCircuit: true,
      };
    }
    if (name.startsWith("@/")) {
      return next(
        new URL(`../src/${name.slice(2)}.ts`, import.meta.url).href,
        context,
      );
    }
    if (name === "./filePaths" || name === "./fileSource")
      return next(name + ".ts", context);
    return next(name, context);
  },
});
const { useFileDraft, markFileExternallyChanged } =
  await import("../src/features/files/fileDrafts.ts");
hooks.deregister();

function editor(t: TestContext) {
  const target = {
    source: { kind: "agent", id: "agent" } as const,
    root: { id: "root", path: "/repo" },
    path: t.name + ".txt",
  };
  const base: FileContent = {
    path: target.path,
    content: "disk",
    version: "v1",
    truncated: false,
  };
  const writes: FileWrite[] = [];
  const api = {
    read: async () => Response.json(base),
    write: async (input: FileWrite) =>
      Response.json({ ...base, content: input.content, version: "v2" }),
  };
  t.mock.timers.enable({ apis: ["setTimeout"] });
  t.mock.method(
    globalThis,
    "fetch",
    async (_url: string, init: RequestInit) => {
      if (init.method === "GET") return api.read();
      assert.equal(init.method, "PUT");
      const input = JSON.parse(String(init.body));
      writes.push(input);
      return api.write(input);
    },
  );
  async function advance(ms = 500) {
    t.mock.timers.tick(ms);
    await setImmediate();
  }
  return {
    view: () => useFileDraft(target, base),
    target,
    base,
    api,
    writes,
    advance,
  };
}

test("a failed discard read never retries an earlier failed write", async (t) => {
  const { view, api, writes, advance } = editor(t);
  const { read, write } = api;
  api.write = async () => new Response("save failed", { status: 503 });
  view().change("discard");
  await advance();
  const failed = view().draft?.error;
  assert.match(String(failed), /save failed/);
  api.write = write;
  api.read = async () => new Response("read failed", { status: 503 });
  await assert.rejects(view().reload(), /read failed/);
  await advance();
  assert.equal(writes.length, 1);
  assert.equal(view().draft?.content, "discard");
  assert.equal(view().draft?.error, failed);
  assert.equal(view().draft?.reloading, false);
  api.read = read;
  await view().reload();
  await advance();
  assert.equal(view().draft, undefined);
  assert.equal(writes.length, 1);
});

test("a cancelled read leaves the draft unsaved until a new edit", async (t) => {
  const { view, api, writes, advance } = editor(t);
  view().change("discard");
  api.read = async () => {
    throw new DOMException("cancelled", "AbortError");
  };
  await assert.rejects(view().reload(), { name: "AbortError" });
  await advance();
  assert.equal(writes.length, 0);
  assert.equal(view().draft?.content, "discard");
  view().change("later");
  await advance(499);
  assert.equal(writes.length, 0);
  await advance(1);
  assert.deepEqual(writes, [
    { content: "later", version: "v1", rootPath: "/repo" },
  ]);
  assert.equal(view().draft, undefined);
});

test("truncated reload keeps the external change guard and the draft", async (t) => {
  const { view, target, base, api, writes, advance } = editor(t);
  view().change("discard");
  markFileExternallyChanged("test", target, "removed");
  api.read = async () => Response.json({ ...base, truncated: true });
  await assert.rejects(view().reload(), /files.truncated/);
  assert.equal(view().draft?.externalChange, "removed");
  view().change("later");
  view().save();
  await advance();
  assert.equal(writes.length, 0);
  assert.equal(view().draft?.content, "later");
});

test("a second editor can still autosave newer text during a reload", async (t) => {
  const { view, writes, advance } = editor(t);
  view().change("discard");
  const reload = view().reload();
  view().change("newer");
  await reload;
  await advance();
  assert.deepEqual(
    writes.map((input) => input.content),
    ["newer"],
  );
  assert.equal(view().draft, undefined);
});

test("a repeat disk change during a read still blocks saving", async (t) => {
  const { view, target, writes, advance } = editor(t);
  view().change("discard");
  markFileExternallyChanged("test", target, "modified");
  const reload = view().reload();
  markFileExternallyChanged("test", target, "modified");
  await reload;
  assert.equal(view().draft?.externalChange, "modified");
  await advance();
  assert.equal(writes.length, 0);
});

test("a failed read keeps edits and newer disk warnings from other views", async (t) => {
  const { view, target, api, writes, advance } = editor(t);
  view().change("discard");
  markFileExternallyChanged("test", target, "modified");
  api.read = async () => new Response("missing", { status: 404 });
  const reload = view().reload();
  view().change("newer");
  markFileExternallyChanged("test", target, "removed");
  await assert.rejects(reload, /missing/);
  await advance();
  assert.equal(view().draft?.content, "newer");
  assert.equal(view().draft?.externalChange, "removed");
  assert.equal(writes.length, 0);
});

test("ordinary edits still debounce a single write of the latest text", async (t) => {
  const { view, writes, advance } = editor(t);
  view().change("first");
  await advance(250);
  view().change("last");
  await advance(499);
  assert.equal(writes.length, 0);
  await advance(1);
  assert.deepEqual(
    writes.map((input) => input.content),
    ["last"],
  );
  assert.equal(view().draft, undefined);
});
