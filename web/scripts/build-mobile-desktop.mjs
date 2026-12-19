import { build } from "vite";
import { readFile, mkdir, writeFile } from "node:fs/promises";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";

// One self-contained document works in both native WebViews, without
// requiring file-origin module imports or a loopback HTTP server.
const root = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const target = process.argv[2];
if (!target) throw new Error("Expected the output directory");
await mkdir(target, { recursive: true });
for (const [name, entry] of [["desktop", "mobile"], ["login", "mobileLogin"]]) {
  const result = await build({
    configFile: false,
    root,
    publicDir: false,
    build: {
      write: false,
      target: "es2022",
      lib: {
        entry: resolve(root, "src/features/remoteDesktop/" + entry + ".ts"),
        name: "LeverReceiver",
        formats: [name === "login" ? "es" : "iife"],
      },
    },
  });
  const script = (Array.isArray(result) ? result[0] : result).output[0].code;
  const template = await readFile(resolve(root, "mobile-" + name + ".html"), "utf8");
  await writeFile(
    resolve(target, name + ".html"),
    template.replace("/* DESKTOP_RECEIVER */", () =>
      script.replace(/<\/script/gi, "<\\/script"),
    ),
  );
}
