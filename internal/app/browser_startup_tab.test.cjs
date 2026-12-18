const assert = require("node:assert/strict");
const { EventEmitter } = require("node:events");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");
const test = require("node:test");
const { setTimeout: delay } = require("node:timers/promises");
const vm = require("node:vm");

test("only the untouched startup page closes when its turn ends", { timeout: 3000 }, async t => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "lever-startup-"));
  t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
  const marker = path.join(dir, "turn");
  fs.writeFileSync(marker, "");
  process.env.LEVER_BROWSER_TURN = marker;

  const closed = [];
  function connect(name, options = {}) {
    // Each Playwright daemon loads the hook once. Use the real file watcher
    // with a fake Page so no test can attach to a local browser.
    delete require.cache[require.resolve("./browser_startup_tab.cjs")];
    const init = require("./browser_startup_tab.cjs").default;
    const pages = options.shared ? [{}] : [];
    function add(label) {
      const page = new EventEmitter();
      pages.push(page);
      page.context = () => ({ pages: () => pages });
      page.url = () => options.url || "about:blank";
      page.close = () => { closed.push(label); page.emit("close"); };
      page.evaluate = async (fn, since) => {
        if (options.race) page.emit("request");
        const empty = { hasChildNodes: () => false };
        return vm.runInNewContext(`(${fn})(since)`, {
          since, performance: { timeOrigin: options.old ? 0 : Date.now() },
          window: { opener: options.popup },
          document: { head: empty, body: { hasChildNodes: () => !!options.content } },
        });
      };
      init({ page });
      return page;
    }
    const page = add(name);
    if (options.event) page.emit(options.event);
    add(name + " sibling");
    return page;
  }

  const pages = [
    connect("unused"), connect("started", { event: "request" }),
    connect("navigated back", { event: "framenavigated" }),
    connect("already closed", { event: "close" }),
    connect("user page", { url: "https://example.org/" }),
    connect("old blank", { old: true }), connect("popup", { popup: true }),
    connect("written", { content: true }), connect("race", { race: true }),
    connect("existing group", { shared: true }),
  ];
  const otherMarker = path.join(dir, "other-turn");
  fs.writeFileSync(otherMarker, "");
  process.env.LEVER_BROWSER_TURN = otherMarker;
  const other = connect("other session");
  assert.deepEqual(closed, []);
  fs.unlinkSync(marker);
  for (let i = 0; i < 100 && pages.some(page => page.listenerCount("close")); i++) await delay(10);
  assert.deepEqual(pages.map(p => p.listenerCount("close")), Array(pages.length).fill(0));
  assert.deepEqual(closed, ["unused"]);
  assert.equal(other.listenerCount("close"), 1);
  other.emit("close");
});
