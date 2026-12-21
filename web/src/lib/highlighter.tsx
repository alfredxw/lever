import * as React from "react";
import {
  createHighlighterCore,
  type GrammarState,
  type HighlighterCore,
} from "shiki/core";
import { createJavaScriptRegexEngine } from "shiki/engine/javascript";

import { languages, getLanguage } from "./codeLanguages";

let highlighter: Promise<HighlighterCore> | undefined;
let resolvedHighlighter: HighlighterCore | undefined;
const loadedLanguages = new Set<string>(["ansi"]);

type LoadedLang = NonNullable<ReturnType<typeof getLanguage>>;

export type CodeHighlighter = {
  highlight: (
    code: string,
    state?: GrammarState,
  ) => {
    lines: React.ReactNode[];
    state?: GrammarState;
  };
  getCached: (code: string) => React.ReactNode[] | undefined;
  highlightCached: (code: string) => React.ReactNode[];
};

const codeHighlighterCache = new Map<LoadedLang, CodeHighlighter>();
const MAX_TOKEN_CACHE = 250;
const MAX_CACHED_CODE_LENGTH = 24_000;
const tokenLinesCache = new Map<string, React.ReactNode[]>();

function getCachedTokenLines(key: string): React.ReactNode[] | undefined {
  const hit = tokenLinesCache.get(key);
  if (!hit) return undefined;
  // Refresh LRU order.
  tokenLinesCache.delete(key);
  tokenLinesCache.set(key, hit);
  return hit;
}

function setCachedTokenLines(key: string, lines: React.ReactNode[]) {
  if (tokenLinesCache.size >= MAX_TOKEN_CACHE) {
    const oldest = tokenLinesCache.keys().next().value;
    if (oldest !== undefined) tokenLinesCache.delete(oldest);
  }
  tokenLinesCache.set(key, lines);
}

function buildCodeHighlighter(
  shiki: HighlighterCore,
  lang: LoadedLang,
): CodeHighlighter {
  const existing = codeHighlighterCache.get(lang);
  if (existing) return existing;

  const instance: CodeHighlighter = {
    // Returns one React node per line, and the grammar state after the last
    // line. Pass that state back to continue where the code left off.
    highlight(code: string, state?: GrammarState) {
      const tokenize = (text: string) =>
        shiki.codeToTokens(text, {
          lang,
          themes: { light: "github-light", dark: "github-dark" },
          defaultColor: false,
          grammarState: state,
        }).tokens;

      // ANSI has no grammar state, so each line is tokenized on its own and
      // gets the same colors whether it arrives in one piece or streams.
      const tokens =
        lang === "ansi"
          ? code.split("\n").flatMap((line) => tokenize(line))
          : tokenize(code);

      return {
        lines: tokens.map((line) =>
          line.map((token, index) => (
            <span
              key={index}
              style={token.htmlStyle as React.CSSProperties}
              className="text-(--shiki-light) dark:text-(--shiki-dark)"
            >
              {token.content}
            </span>
          )),
        ),
        state: shiki.getLastGrammarState(tokens),
      };
    },
    getCached(code: string) {
      if (code.length <= MAX_CACHED_CODE_LENGTH) {
        return getCachedTokenLines(`${lang}\0${code}`);
      }
      return undefined;
    },
    highlightCached(code: string) {
      if (code.length <= MAX_CACHED_CODE_LENGTH) {
        const cacheKey = `${lang}\0${code}`;
        const cached = getCachedTokenLines(cacheKey);
        if (cached) return cached;
        const lines = instance.highlight(code).lines;
        setCachedTokenLines(cacheKey, lines);
        return lines;
      }
      return instance.highlight(code).lines;
    },
  };
  codeHighlighterCache.set(lang, instance);
  return instance;
}

function getHighlighter() {
  highlighter ??= createHighlighterCore({
    themes: [
      import("shiki/themes/github-light.mjs"),
      import("shiki/themes/github-dark.mjs"),
    ],
    langs: [],
    engine: createJavaScriptRegexEngine({ forgiving: true }),
  }).then((instance) => {
    resolvedHighlighter = instance;
    return instance;
  });

  return highlighter;
}

async function highlighterFor(lang: LoadedLang) {
  const shiki = await getHighlighter();
  if (lang !== "ansi" && !loadedLanguages.has(lang)) {
    if (!shiki.getLoadedLanguages().includes(lang)) {
      await shiki.loadLanguage(languages[lang]);
    }
    loadedLanguages.add(lang);
  }
  return shiki;
}

export function getLoadedHighlighterSync(
  language: string,
): CodeHighlighter | null {
  const lang = getLanguage(language);
  if (!lang || !resolvedHighlighter || !loadedLanguages.has(lang)) return null;
  return buildCodeHighlighter(resolvedHighlighter, lang);
}

// Loads a language and returns a highlighter for it, or null for a language
// that is not listed.
export async function loadHighlighter(
  language: string,
): Promise<CodeHighlighter | null> {
  const lang = getLanguage(language);
  if (!lang) return null;
  const sync = getLoadedHighlighterSync(language);
  if (sync) return sync;
  const shiki = await highlighterFor(lang);
  return buildCodeHighlighter(shiki, lang);
}

// Returns one React node per line, or null for a language that is not listed.
export async function highlightCode(code: string, language: string) {
  const highlighter = await loadHighlighter(language);

  return highlighter ? highlighter.highlight(code).lines : null;
}

// Offsets refer to the editable source, including newlines between token rows.
export async function codeTokenStyles(code: string, language: string) {
  const lang = getLanguage(language);
  if (!lang) return [];
  const shiki = await highlighterFor(lang);
  const { tokens } = shiki.codeToTokens(code, {
    lang,
    themes: { light: "github-light", dark: "github-dark" },
    defaultColor: false,
  });
  return tokens.flatMap((line) =>
    line
      .filter((token) => token.content && token.htmlStyle)
      .map((token) => ({
        from: token.offset,
        to: token.offset + token.content.length,
        style: Object.entries(token.htmlStyle!)
          .map(([k, v]) => k + ":" + v)
          .join(";"),
      })),
  );
}
