import { defineConfig, normalizePath } from "vite";
import { viteStaticCopy } from "vite-plugin-static-copy";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";
import { fileURLToPath } from "node:url";

export default defineConfig(({ command, mode }) => {
  // Ensure production builds emit production React/JSX runtimes even when the
  // invoking shell exports NODE_ENV=development.
  if (command === "build" && mode !== "development") {
    process.env.NODE_ENV = "production";
  }
  return {
    plugins: [
      react(),
      tailwindcss(),
      mode !== "mobile-note" &&
        mode !== "mobile-terminal" &&
        viteStaticCopy({
          targets: ["cmaps", "standard_fonts", "wasm"].map((directory) => ({
            src: normalizePath(
              fileURLToPath(
                new URL(`./node_modules/pdfjs-dist/${directory}`, import.meta.url),
              ),
            ),
            dest: "pdfjs",
          })),
        }),
    ],
    resolve: { alias: { "@": fileURLToPath(new URL("./src", import.meta.url)) } },
    server: {
      port: 5179,
      strictPort: true,
      watch: {
        // Ignore build outputs, tests, and (in desktop mode) standalone
        // cloud/mobile entrypoints so unrelated edits or sibling builds do not
        // trigger Tailwind/Vite full-reloads in the running desktop window.
        ignored: [
          "**/dist/**",
          "**/dist-cloud/**",
          "**/dist-mobile-note/**",
          "**/tests/**",
          "**/unit/**",
          "**/playwright-report/**",
          "**/*.tsbuildinfo",
          ...(mode === "desktop"
            ? [
                "**/cloud.html",
                "**/mobile-note.html",
                "**/mobile-terminal.html",
                "**/src/mobile-note/**",
                "**/src/mobile-terminal/**",
                /[/\\]src[/\\]cloud[/\\](?!OAuthProviderButtons\.tsx$)/,
              ]
            : []),
        ],
      },
      proxy:
        mode === "desktop"
          ? undefined
          : { "/api": { target: "http://127.0.0.1:4778", ws: true } },
    },
    // Mobile offline WebView bundles load with relative paths.
    base: mode === "mobile-note" || mode === "mobile-terminal" ? "./" : "/",
    publicDir:
      mode === "mobile-note" || mode === "mobile-terminal" ? false : "public",
    build: {
      target: "es2022",
      ...(mode === "cloud"
        ? {
            outDir: "dist-cloud",
            emptyOutDir: true,
            rollupOptions: {
              input: fileURLToPath(new URL("./cloud.html", import.meta.url)),
            },
          }
        : mode === "mobile-note"
          ? {
              outDir: "dist-mobile-note",
              emptyOutDir: true,
              rollupOptions: {
                input: fileURLToPath(
                  new URL("./mobile-note.html", import.meta.url),
                ),
              },
            }
          : mode === "mobile-terminal"
            ? {
                outDir: "../mobile/android/app/src/main/assets/Terminal",
                emptyOutDir: true,
                rollupOptions: {
                  input: fileURLToPath(
                    new URL("./mobile-terminal.html", import.meta.url),
                  ),
                },
              }
            : {
              rollupOptions: {
                output: {
                  manualChunks(id) {
                    if (!id.includes("node_modules")) return;
                    const nm = id.slice(
                      id.lastIndexOf("node_modules/") + "node_modules/".length,
                    );
                    if (
                      nm.startsWith("react/") ||
                      nm.startsWith("react-dom/") ||
                      nm.startsWith("scheduler/")
                    ) {
                      return "vendor-react";
                    }
                    if (
                      nm.startsWith("@tanstack/") ||
                      nm.startsWith("centrifuge/")
                    ) {
                      return "vendor-query";
                    }
                    if (
                      nm.startsWith("@radix-ui/") ||
                      nm.startsWith("radix-ui/") ||
                      nm.startsWith("sonner/") ||
                      nm.startsWith("cmdk/") ||
                      nm.startsWith("vaul/") ||
                      nm.startsWith("class-variance-authority/") ||
                      nm.startsWith("clsx/") ||
                      nm.startsWith("tailwind-merge/")
                    ) {
                      return "vendor-ui";
                    }
                    if (
                      nm.startsWith("motion/") ||
                      nm.startsWith("motion-dom/") ||
                      nm.startsWith("motion-utils/") ||
                      nm.startsWith("framer-motion/")
                    ) {
                      return "vendor-motion";
                    }
                    if (
                      nm.startsWith("i18next/") ||
                      nm.startsWith("react-i18next/")
                    ) {
                      return "vendor-i18n";
                    }
                    if (nm.startsWith("@dnd-kit/")) {
                      return "vendor-dnd";
                    }
                  },
                },
              },
            }),
    },
    worker: { format: "es" },
    // Imports reached through lazy panes or workers can trigger a desktop reload
    // when Vite first discovers them in dev mode.
    optimizeDeps: {
      include: [
        "@pierre/trees",
        "heic-to/csp",
        "tiff",
        "jszip",
        "sql.js",
        "mammoth",
        "read-excel-file/web-worker",
        "entities",
        "fast-xml-parser",
        "saxes",
        "image-size",
        "modern-tar",
      ],
    },
  };
});
