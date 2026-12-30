import assert from "node:assert/strict";
import test from "node:test";
import { createHighlighterCore, type HighlighterCore } from "shiki/core";
import { createJavaScriptRegexEngine } from "shiki/engine/javascript";
import { languages } from "../src/lib/codeLanguages.ts";

test("fast grammars preserve light and dark tokens across streaming line breaks", async (t) => {
  const create = () =>
    createHighlighterCore({
      themes: [
        import("shiki/themes/github-light.mjs"),
        import("shiki/themes/github-dark.mjs"),
      ],
      langs: [],
      engine: createJavaScriptRegexEngine({ forgiving: true }),
    });
  const [original, current] = await Promise.all([create(), create()]);
  t.after(() => {
    original.dispose();
    current.dispose();
  });

  const examples = {
    go: ["func hello() { /* 你好", " */ fmt.Println(`text`) }"],
    javascript: ["const labels = `hello", "${name}`; // text"],
    jsx: ["const view = <span>", "{name} 😀</span>"],
    tsx: ["const view = <Box<string>", " value={name} />"],
    typescript: ["type Entry<T> = { /*", " */ value: T | null };"],
  };
  for (const lang of Object.keys(examples) as (keyof typeof examples)[]) {
    await original.loadLanguage(await import(`shiki/langs/${lang}.mjs`));
    await current.loadLanguage(languages[lang]);
    const [head, tail] = examples[lang];
    const compare = (highlighter: HighlighterCore) => {
      const options = {
        lang,
        themes: { light: "github-light", dark: "github-dark" },
        defaultColor: false as const,
      };
      const first = highlighter.codeToTokens(head, options).tokens;
      const grammarState = highlighter.getLastGrammarState(first);
      return [
        first,
        highlighter.codeToTokens(tail, { ...options, grammarState }).tokens,
        highlighter.codeToTokens(head + "\n" + tail, options).tokens,
      ];
    };
    assert.deepEqual(compare(current), compare(original), lang);
  }
});
