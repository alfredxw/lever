import { execFileSync } from "node:child_process";
import { copyFileSync, existsSync, mkdirSync, realpathSync } from "node:fs";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { build } from "esbuild";

const desktopDir = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const outMain = resolve(desktopDir, "out/main");
const outPreload = resolve(desktopDir, "out/preload");
mkdirSync(outMain, { recursive: true });
mkdirSync(outPreload, { recursive: true });

copyFileSync(resolve(desktopDir, "src/main/desktop/share.html"), resolve(outMain, "share.html"));
await Promise.all([
  build({
    entryPoints: [resolve(desktopDir, "src/main/desktop/share.ts")],
    outfile: resolve(outMain, "share.cjs"),
    bundle: true,
    platform: "browser",
    format: "iife",
    target: "chrome134",
    external: ["electron"],
  }),
  build({
    entryPoints: [resolve(desktopDir, "src/main/index.ts")],
    outfile: resolve(outMain, "index.cjs"),
    bundle: true,
    platform: "node",
    format: "cjs",
    target: "node22",
    sourcemap: true,
    external: ["electron", "electron-updater", "node:sqlite", "./input_darwin.node", "./display_darwin.node"],
  }),
  build({
    entryPoints: [resolve(desktopDir, "src/preload/index.ts")],
    outfile: resolve(outPreload, "index.cjs"),
    bundle: true,
    platform: "node",
    format: "cjs",
    target: "node22",
    sourcemap: true,
    external: ["electron"],
  }),
]);

copyFileSync(
  resolve(desktopDir, "src/main/browser-picker.js"),
  resolve(outMain, "browser-picker.js"),
);

function findNodeIncludeDir() {
  const candidates = [
    resolve(dirname(process.execPath), "../include/node"),
    resolve(dirname(realpathSync(process.execPath)), "../include/node"),
  ];
  return candidates.find((dir) => existsSync(resolve(dir, "node_api.h")));
}

if (process.platform === "darwin") {
  const includeDir = findNodeIncludeDir();
  if (!includeDir) {
    throw new Error(
      `Unable to locate node_api.h near ${process.execPath} for darwin native addons`,
    );
  }
  const rawArch = process.env.LEVER_MAC_ARCH || process.arch;
  const arch = rawArch === "x64" ? "x86_64" : rawArch;
  const darwinAddons = [
    {
      source: "src/main/desktop/display_darwin.m",
      output: "display_darwin.node",
      frameworks: ["ApplicationServices", "AppKit"],
    },
    {
      source: "src/main/desktop/input_darwin.m",
      output: "input_darwin.node",
      frameworks: ["ApplicationServices", "Foundation", "IOKit"],
    },
    {
      source: "src/main/tray_appearance_darwin.m",
      output: "tray_appearance_darwin.node",
      frameworks: ["AppKit", "Foundation"],
    },
    {
      source: "src/main/keychain_darwin.m",
      output: "keychain_darwin.node",
      frameworks: ["Security", "Foundation"],
    },
  ];
  for (const addon of darwinAddons) {
    execFileSync(
      "clang",
      [
        "-arch",
        arch,
        "-mmacosx-version-min=12.0",
        "-fobjc-arc",
        "-Wall",
        "-Wextra",
        "-Werror",
        "-O2",
        "-bundle",
        "-undefined",
        "dynamic_lookup",
        ...addon.frameworks.flatMap((fw) => ["-framework", fw]),
        "-I",
        includeDir,
        resolve(desktopDir, addon.source),
        "-o",
        resolve(outMain, addon.output),
      ],
      { stdio: "inherit" },
    );
  }
}
