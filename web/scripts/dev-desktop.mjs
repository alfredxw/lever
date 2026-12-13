import { spawn } from "node:child_process";
import { once } from "node:events";
import { createServer } from "node:http";
import { createRequire } from "node:module";
import { join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { createServer as createViteServer } from "vite";

const root = fileURLToPath(new URL("../../", import.meta.url));
const desktopDir = join(root, "desktop");
const windows = process.platform === "win32";
const args = process.argv.slice(2);
const prebuilt = args[0]?.match(/^--prebuilt(?:=(.+))?$/);
if (prebuilt) args.shift();
const frontendRestart =
  process.platform === "darwin" && args[0] === "--reload-on-sighup";

async function runCommand(cmd, cmdArgs, cwd, label) {
  const proc = spawn(cmd, cmdArgs, {
    cwd,
    stdio: "inherit",
    shell: windows && cmd.endsWith(".cmd"),
  });
  const [code] = await once(proc, "exit");
  if (code !== 0) throw new Error(`${label} failed with exit code ${code}`);
}

function resolveElectronBinary() {
  const req = createRequire(join(desktopDir, "package.json"));
  const binary = req("electron");
  if (typeof binary !== "string" || !binary) {
    throw new Error(
      "Electron binary not installed. Run `pnpm --dir desktop install`.",
    );
  }
  return binary;
}

let vite;
const listener = createServer((request, response) => {
  if (vite) vite.middlewares(request, response);
  else response.writeHead(503).end();
});
await once(listener.listen(0, "127.0.0.1"), "listening");

try {
  const { port } = listener.address();
  vite = await createViteServer({
    root: fileURLToPath(new URL("../", import.meta.url)),
    mode: "desktop",
    cacheDir: "node_modules/.vite-desktop",
    server: {
      host: "127.0.0.1",
      port,
      middlewareMode: true,
      hmr: { server: listener },
    },
  });
  const origin = `http://127.0.0.1:${port}`;
  console.log(
    `Desktop frontend: ${origin} (proxied through the desktop backend)`,
  );
  const sidecar = prebuilt?.[1]
    ? resolve(root, prebuilt[1])
    : join(root, "bin/desktop", windows ? "lever.exe" : "lever");
  if (!prebuilt) {
    await runCommand(
      "go",
      ["build", "-tags", "dev", "-o", sidecar, "./cmd/lever"],
      root,
      "Go sidecar build",
    );
    await runCommand(
      windows ? "pnpm.cmd" : "pnpm",
      ["--dir", "desktop", "build"],
      root,
      "Electron build",
    );
  }
  const electronBin = resolveElectronBinary();
  // Keep the Vite URL inside its option for Electron's Windows argument parser.
  const child = spawn(
    electronBin,
    [desktopDir, "--sidecar", sidecar, `--dev-origin=${origin}`, ...args],
    {
      cwd: root,
      stdio: "inherit",
      detached: !windows,
    },
  );
  let restarting;
  const restartFrontend = () => {
    // Keep the proxy origin stable and reload even if the HMR client never ran.
    restarting ??= vite
      .restart()
      .then(() => child.kill("SIGHUP"))
      .catch((error) => console.error("Unable to restart the frontend:", error))
      .finally(() => {
        restarting = undefined;
      });
  };
  // Signal the desktop window's process group. Its backend runs independently.
  // Vite stays up until the window quits.
  const stop = () => {
    try {
      process.kill(-child.pid, "SIGINT");
    } catch (error) {
      if (error.code !== "ESRCH") throw error;
    }
  };
  if (!windows) {
    process.on("SIGINT", stop);
    process.on("SIGTERM", stop);
  }
  if (frontendRestart) process.on("SIGUSR2", restartFrontend);
  try {
    const [code] = await once(child, "exit");
    process.exitCode = code ?? 1;
  } finally {
    process.off("SIGINT", stop);
    process.off("SIGTERM", stop);
    if (frontendRestart) process.off("SIGUSR2", restartFrontend);
    await restarting;
  }
} finally {
  try {
    await vite?.close();
  } finally {
    listener.closeAllConnections();
    await new Promise((resolveClose) => listener.close(resolveClose));
  }
}
