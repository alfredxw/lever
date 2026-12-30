// Compiling large grammars can block the first conversation switch. Only
// opt in grammars with equivalent tokens. The precompiled modules use the
// ES2024 RegExp v flag, so keep the normal lazy loader on older WebViews.
function precompiled<T>(load: () => Promise<T>, fallback: () => Promise<T>) {
  return "unicodeSets" in RegExp.prototype
    ? () => load().catch(fallback)
    : fallback;
}

export const languages = {
  bash: () => import("shiki/langs/shellscript.mjs"),
  css: () => import("shiki/langs/css.mjs"),
  diff: () => import("shiki/langs/diff.mjs"),
  go: precompiled(
    () => import("@shikijs/langs-precompiled/go"),
    () => import("shiki/langs/go.mjs"),
  ),
  html: () => import("shiki/langs/html.mjs"),
  javascript: precompiled(
    () => import("@shikijs/langs-precompiled/javascript"),
    () => import("shiki/langs/javascript.mjs"),
  ),
  json: () => import("shiki/langs/json.mjs"),
  jsx: precompiled(
    () => import("@shikijs/langs-precompiled/jsx"),
    () => import("shiki/langs/jsx.mjs"),
  ),
  markdown: () => import("shiki/langs/markdown.mjs"),
  python: () => import("shiki/langs/python.mjs"),
  sql: () => import("shiki/langs/sql.mjs"),
  tsx: precompiled(
    () => import("@shikijs/langs-precompiled/tsx"),
    () => import("shiki/langs/tsx.mjs"),
  ),
  typescript: precompiled(
    () => import("@shikijs/langs-precompiled/typescript"),
    () => import("shiki/langs/typescript.mjs"),
  ),
  yaml: () => import("shiki/langs/yaml.mjs"),
};

export const languageAliases: Record<string, keyof typeof languages> = {
  js: "javascript",
  md: "markdown",
  py: "python",
  sh: "bash",
  shell: "bash",
  shellscript: "bash",
  ts: "typescript",
  yml: "yaml",
  zsh: "bash",
};

export function getLanguage(language: string) {
  const name = language.toLowerCase();

  if (name === "ansi") {
    return name;
  }

  if (name in languages) {
    return name as keyof typeof languages;
  }

  return languageAliases[name] ?? null;
}

export const codeLanguages = Object.keys(languages);
