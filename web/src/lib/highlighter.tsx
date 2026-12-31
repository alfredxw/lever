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

type HighlightedBlock = {
  lines: React.ReactNode[];
  stateBeforeTail?: GrammarState;
};

export type CodeHighlighter = {
  highlight: (
    code: string,
    state?: GrammarState,
  ) => {
    lines: React.ReactNode[];
    state?: GrammarState;
  };
  getCached: (code: string) => HighlightedBlock | undefined;
  highlightCached: (code: string, tailStart?: number) => HighlightedBlock;
};

const codeHighlighterCache = new Map<LoadedLang, CodeHighlighter>();
const MAX_TOKEN_CACHE = 250;
const MAX_CACHED_CODE_LENGTH = 24_000;
// Multiline snippets can retain thousands of token elements each.
const MAX_TOTAL_CODE_LENGTH = 256_000;
const tokenLinesCache = new Map<string, HighlightedBlock>();
let cachedCodeLength = 0;

function getCachedTokenLines(key: string): HighlightedBlock | undefined {
  const hit = tokenLinesCache.get(key);
  if (!hit) return undefined;
  // Refresh LRU order.
  tokenLinesCache.delete(key);
  tokenLinesCache.set(key, hit);
  return hit;
}

function setCachedTokenLines(key: string, block: HighlightedBlock) {
  while (
    tokenLinesCache.size >= MAX_TOKEN_CACHE ||
    cachedCodeLength + key.length > MAX_TOTAL_CODE_LENGTH
  ) {
    const oldest = tokenLinesCache.keys().next().value;
    if (oldest === undefined) break;
    cachedCodeLength -= oldest.length;
    tokenLinesCache.delete(oldest);
  }
  cachedCodeLength += key.length;
  tokenLinesCache.set(key, block);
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
    highlightCached(code, tailStart = 0) {
      const cached = instance.getCached(code);
      if (cached) return cached;
      let block: HighlightedBlock;
      if (tailStart > 0) {
        const completed = instance.highlight(code.slice(0, tailStart - 1));
        const tail = instance.highlight(code.slice(tailStart), completed.state);
        block = {
          lines: [...completed.lines, tail.lines[0]],
          stateBeforeTail: completed.state,
        };
      } else {
        block = { lines: instance.highlight(code).lines };
      }
      if (code.length <= MAX_CACHED_CODE_LENGTH) {
        setCachedTokenLines(`${lang}\0${code}`, block);
      }
      return block;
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

const commonLanguages: readonly LoadedLang[] = [
  "typescript",
  "javascript",
  "tsx",
  "json",
  "bash",
  "go",
  "python",
  "css",
  "html",
  "markdown",
  "yaml",
  "diff",
  "sql",
];

let commonPreloadIndex = 0;

/**
 * Loads the next unloaded common syntax grammar (at most one per call) so an
 * idle scheduler can warm Shiki grammars across frames without blocking startup
 * or causing code blocks to flash uncolored on first conversation switch.
 * Returns true if more common languages remain to be warmed.
 */
export async function preloadNextCommonHighlighter(): Promise<boolean> {
  while (commonPreloadIndex < commonLanguages.length) {
    const lang = commonLanguages[commonPreloadIndex++];
    if (!loadedLanguages.has(lang)) {
      await highlighterFor(lang);
      return commonPreloadIndex < commonLanguages.length;
    }
  }
  return false;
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
