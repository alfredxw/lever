// Playwright calls initPage for every Page in this daemon. Only the first
// one can be the extension's startup tab. Never look it up again by index.
const fs = require("node:fs");
let first = true;

exports.default = ({ page }) => {
  if (!first) return;
  first = false;
  const marker = process.env.LEVER_BROWSER_TURN;
  if (!marker || page.url() !== "about:blank" || page.context().pages().length !== 1) return;

  let active = true;
  const stop = () => {
    active = false;
    fs.unwatchFile(marker, finish);
    page.off("request", stop);
    page.off("framenavigated", stop);
    page.off("close", stop);
  };

  let start;
  const finish = async stat => {
    if (!active || stat.nlink !== 0) return;
    fs.unwatchFile(marker, finish);
    try {
      if (page.url() !== "about:blank") return;
      const unused = await page.evaluate(since =>
        performance.timeOrigin >= since && !window.opener &&
        !document.head.hasChildNodes() && !document.body.hasChildNodes(),
        start);
      if (active && unused && page.url() === "about:blank") await page.close();
    } catch {
      // A detached or changing page is no longer safe to close.
    } finally {
      stop();
    }
  };
  try {
    start = Math.floor(fs.statSync(marker).mtimeMs);
    fs.watchFile(marker, { persistent: false, interval: 250 }, finish);
    page.once("request", stop);
    page.once("framenavigated", stop);
    page.once("close", stop);
  } catch {
    // Unsupported file watching must not interrupt the user's browser task.
    stop();
  }
};
