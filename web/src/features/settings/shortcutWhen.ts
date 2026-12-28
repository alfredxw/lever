export type ShortcutContext = {
  // Focus
  terminalFocus: boolean;
  composerFocus: boolean;
  editorFocus: boolean;
  editableFocus: boolean;
  browserFocus: boolean;
  // Page / layout
  onAgentsPage: boolean;
  hasWorkspace: boolean;
  sidePaneOpen: boolean;
  terminalOpen: boolean;
  canOpenDiff: boolean;
  // Composer
  hasActiveComposer: boolean;
  composerEmpty: boolean;
  turnRunning: boolean;
  canPickDirectory: boolean;
  comparisonMode: boolean;
  // Platform
  isDesktop: boolean;
  isWeb: boolean;
  isMac: boolean;
};

export const whenPresets = [
  "default",
  "global",
  "notTerminal",
  "notEditable",
  "terminalOnly",
] as const;

export type WhenPreset = (typeof whenPresets)[number];
export type CustomWhenPreset = Exclude<WhenPreset, "default">;

const presetExpressions: Record<CustomWhenPreset, string> = {
  global: "true",
  notTerminal: "!terminalFocus",
  notEditable: "!editableFocus && !terminalFocus",
  terminalOnly: "terminalFocus",
};

export function isCustomWhenPreset(value: unknown): value is CustomWhenPreset {
  return (
    typeof value === "string" &&
    value !== "default" &&
    (whenPresets as readonly string[]).includes(value)
  );
}

export function whenPresetExpression(preset: CustomWhenPreset): string {
  return presetExpressions[preset];
}

const TOKEN_RE = /&&|\|\||!|\(|\)|[A-Za-z_][A-Za-z0-9_]*/g;
const WHITESPACE_RE = /^\s*$/;

function tokenize(expr: string): string[] | null {
  const tokens: string[] = [];
  let cursor = 0;
  TOKEN_RE.lastIndex = 0;
  for (let match = TOKEN_RE.exec(expr); match; match = TOKEN_RE.exec(expr)) {
    if (!WHITESPACE_RE.test(expr.slice(cursor, match.index))) return null;
    tokens.push(match[0]);
    cursor = match.index + match[0].length;
  }
  if (!WHITESPACE_RE.test(expr.slice(cursor))) return null;
  return tokens;
}

type AstNode =
  | { kind: "lit"; value: boolean }
  | { kind: "var"; name: string }
  | { kind: "not"; child: AstNode }
  | { kind: "and"; left: AstNode; right: AstNode }
  | { kind: "or"; left: AstNode; right: AstNode };

function parseWhen(expr: string): AstNode | null {
  const tokens = tokenize(expr);
  if (!tokens || tokens.length === 0) return null;
  let index = 0;

  function parseOr(): AstNode | null {
    let node = parseAnd();
    if (!node) return null;
    while (tokens![index] === "||") {
      index += 1;
      const right = parseAnd();
      if (!right) return null;
      node = { kind: "or", left: node, right };
    }
    return node;
  }

  function parseAnd(): AstNode | null {
    let node = parseNot();
    if (!node) return null;
    while (tokens![index] === "&&") {
      index += 1;
      const right = parseNot();
      if (!right) return null;
      node = { kind: "and", left: node, right };
    }
    return node;
  }

  function parseNot(): AstNode | null {
    if (tokens![index] === "!") {
      index += 1;
      const child = parseNot();
      return child ? { kind: "not", child } : null;
    }
    if (tokens![index] === "(") {
      index += 1;
      const inner = parseOr();
      if (!inner || tokens![index] !== ")") return null;
      index += 1;
      return inner;
    }
    const token = tokens![index];
    if (!token || !/^[A-Za-z_][A-Za-z0-9_]*$/.test(token)) return null;
    index += 1;
    if (token === "true") return { kind: "lit", value: true };
    if (token === "false") return { kind: "lit", value: false };
    return { kind: "var", name: token };
  }

  const root = parseOr();
  return root && index === tokens.length ? root : null;
}

const astCache = new Map<string, AstNode | null>();

function cachedAst(expr: string): AstNode | null {
  const key = expr.trim();
  if (!astCache.has(key)) {
    astCache.set(key, parseWhen(key));
  }
  return astCache.get(key) ?? null;
}

function evalNode(node: AstNode, ctx: Partial<Record<string, boolean>>): boolean {
  switch (node.kind) {
    case "lit":
      return node.value;
    case "var":
      return ctx[node.name] === true;
    case "not":
      return !evalNode(node.child, ctx);
    case "and":
      return evalNode(node.left, ctx) && evalNode(node.right, ctx);
    case "or":
      return evalNode(node.left, ctx) || evalNode(node.right, ctx);
  }
}

export function evalWhen(
  expr: string,
  ctx: Partial<ShortcutContext>,
): boolean {
  const ast = cachedAst(expr);
  if (!ast) return false;
  return evalNode(ast, ctx);
}

const FOCUS_KEYS = new Set([
  "terminalFocus",
  "composerFocus",
  "editorFocus",
  "browserFocus",
]);

function collectVars(node: AstNode, out: Set<string>, negated = false, positiveFocus?: Set<string>) {
  switch (node.kind) {
    case "lit":
      return;
    case "var":
      out.add(node.name);
      if (!negated && FOCUS_KEYS.has(node.name)) positiveFocus?.add(node.name);
      return;
    case "not":
      collectVars(node.child, out, !negated, positiveFocus);
      return;
    case "and":
    case "or":
      collectVars(node.left, out, negated, positiveFocus);
      collectVars(node.right, out, negated, positiveFocus);
      return;
  }
}

export function whenSpecificity(expr: string): number {
  const ast = cachedAst(expr);
  if (!ast || (ast.kind === "lit" && ast.value)) return 0;
  const vars = new Set<string>();
  const positiveFocus = new Set<string>();
  collectVars(ast, vars, false, positiveFocus);
  return positiveFocus.size * 100 + vars.size;
}

const MAX_SAT_VARS = 10;

function satisfiesDomainInvariants(
  ctx: Partial<Record<string, boolean>>,
  present: Set<string>,
): boolean {
  let activeFocusZones = 0;
  if (ctx.terminalFocus) activeFocusZones += 1;
  if (ctx.composerFocus) activeFocusZones += 1;
  if (ctx.editorFocus) activeFocusZones += 1;
  if (ctx.browserFocus) activeFocusZones += 1;
  if (activeFocusZones > 1) return false;

  if (present.has("editableFocus")) {
    if ((ctx.composerFocus || ctx.editorFocus) && !ctx.editableFocus)
      return false;
  }
  if (present.has("terminalOpen") && ctx.terminalFocus && !ctx.terminalOpen)
    return false;
  if (present.has("hasWorkspace") && ctx.terminalFocus && !ctx.hasWorkspace)
    return false;
  if (present.has("onAgentsPage") && ctx.hasWorkspace && !ctx.onAgentsPage)
    return false;
  if (
    present.has("hasWorkspace") &&
    ctx.hasActiveComposer &&
    !ctx.hasWorkspace
  )
    return false;
  return true;
}

/**
 * Checks whether two `when` expressions can never both evaluate to true at the
 * same time (given fixed platform booleans and DOM focus mutual exclusion).
 */
export function areWhenExpressionsDisjoint(
  a: string,
  b: string,
  fixedVars: Partial<ShortcutContext> = {},
): boolean {
  const astA = cachedAst(a);
  const astB = cachedAst(b);
  if (!astA || !astB) return false;

  const allVars = new Set<string>();
  collectVars(astA, allVars);
  collectVars(astB, allVars);

  const freeVars = Array.from(allVars).filter(
    (name) => !(name in fixedVars),
  );
  if (freeVars.length > MAX_SAT_VARS) return false;

  const total = 1 << freeVars.length;
  const ctx: Partial<Record<string, boolean>> = { ...fixedVars };
  for (let mask = 0; mask < total; mask += 1) {
    for (let bit = 0; bit < freeVars.length; bit += 1) {
      ctx[freeVars[bit]] = (mask & (1 << bit)) !== 0;
    }
    if (!satisfiesDomainInvariants(ctx, allVars)) continue;
    if (evalNode(astA, ctx) && evalNode(astB, ctx)) return false;
  }
  return true;
}

const PLAIN_CTRL_RE = /^ctrl\+(?:[a-z0-9]|[\[\],.;/'\\`=-])$/;

/**
 * Plain Ctrl+<single-key> combinations map directly to POSIX TTY / tmux
 * control sequences (e.g. ^B, ^C, ^D, ^J, ^\) and are passed through when the
 * terminal owns focus unless explicitly bound to `terminalOnly`.
 */
export function isPlainCtrlShortcut(shortcut: string): boolean {
  return PLAIN_CTRL_RE.test(shortcut);
}
