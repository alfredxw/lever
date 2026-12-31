import { readFileSync } from "node:fs";
import { expect, test, type WebSocketRoute } from "@playwright/test";

test("terminal reconnect preserves pending output and retries incomplete snapshots", async ({
  page,
}) => {
  const { url, scope } = JSON.parse(
    readFileSync(
      process.env.LEVER_TEST_CONTEXT ?? "../output/e2e/context.json",
      "utf8",
    ),
  );
  const sockets: WebSocketRoute[] = [];
  const acks = new Map<WebSocketRoute, number>();
  await page.routeWebSocket(/\/terminal\?/, (socket) => {
    sockets.push(socket);
    socket.onMessage((data) => {
      if (typeof data === "string" && JSON.parse(data).type === "ack") {
        acks.set(socket, (acks.get(socket) ?? 0) + 1);
      }
    });
  });
  await page.clock.install();
  await page.goto(url);
  await page
    .getByRole("button", { name: "创建 Agent", exact: true })
    .first()
    .click();
  const dialog = page.getByRole("dialog");
  await dialog.getByLabel("名称", { exact: true }).fill("Terminal reconnect");
  await dialog.getByRole("textbox", { name: "工作范围目录" }).fill(scope);
  await dialog.getByLabel("职责简介", { exact: true }).fill("Test reconnect");
  await dialog.getByRole("button", { name: "创建 Agent", exact: true }).click();
  await page.getByRole("button", { name: "终端", exact: true }).click();
  await expect.poll(() => sockets.length).toBe(1);

  const rows = page.locator(".terminal-pane .xterm-rows");
  const text = async (index: number) =>
    (await rows.nth(index).textContent())?.replace(/\s/g, "");
  const replay = (
    socket: WebSocketRoute,
    seq: number,
    mode: "full" | "incremental" | "resync" = "full",
  ) =>
    socket.send(
      JSON.stringify({
        type: "replay",
        seq,
        generation: "a",
        cols: 80,
        rows: 24,
        trimmed: false,
        incremental: mode === "incremental",
        resync: mode === "resync",
      }),
    );
  const ready = (socket: WebSocketRoute, seq: number) =>
    socket.send(JSON.stringify({ type: "ready", seq, generation: "a" }));
  const params = (index: number) => new URL(sockets[index].url()).searchParams;

  replay(sockets[0], 20);
  sockets[0].send(Buffer.from("LEFT\r\n"));
  ready(sockets[0], 20);
  await expect.poll(() => text(0)).toBe("LEFT");
  await page.getByRole("button", { name: "左右分屏" }).click();
  await expect.poll(() => sockets.length).toBe(2);
  replay(sockets[1], 30);
  sockets[1].send(Buffer.from("RIGHT\r\n"));
  ready(sockets[1], 30);
  await expect.poll(() => text(1)).toBe("RIGHT");

  // No animation frame between the two live chunks and the disconnect.
  await page.clock.pauseAt(new Date(Date.now() + 1000));
  sockets[0].send(Buffer.from("TA"));
  sockets[0].send(Buffer.from("IL\r\n"));
  await sockets[0].close({ code: 1011 });
  await page.clock.resume();
  await expect.poll(() => sockets.length).toBe(3);
  expect(params(2).get("terminalId")).toBe(params(0).get("terminalId"));
  expect(params(2).get("afterSeq")).toBe("22");
  expect(params(2).get("generation")).toBe("a");
  replay(sockets[2], 22, "incremental");
  ready(sockets[2], 22);
  sockets[2].send(Buffer.from("NE"));
  sockets[2].send(Buffer.from("XT"));
  await expect.poll(() => text(0)).toContain("NEXT");
  await expect.poll(() => acks.get(sockets[2])).toBe(2);
  expect.soft(await text(0)).toBe("LEFTTAILNEXT");
  expect(await text(1)).toBe("RIGHT");

  // Snapshot fragments share a single sequence. A partial screen is not a
  // valid baseline even if more live output arrives before we reconnect.
  replay(sockets[1], 40, "resync");
  sockets[1].send(Buffer.from("PARTIAL"));
  await expect.poll(() => text(1)).toBe("PARTIAL");
  await sockets[1].close({ code: 1011 });
  await expect.poll(() => sockets.length).toBe(4);
  expect(params(3).get("terminalId")).toBe(params(1).get("terminalId"));
  expect(params(3).has("afterSeq")).toBe(false);
  replay(sockets[3], 42);
  sockets[3].send(Buffer.from("RESTORED"));
  ready(sockets[3], 42);
  await expect.poll(() => text(1)).toBe("RESTORED");
  expect(await text(0)).toBe("LEFTTAILNEXT");
});
