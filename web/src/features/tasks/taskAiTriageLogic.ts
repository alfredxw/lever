export const DEFAULT_AI_TRIAGE_BATCH = 20;
export const MAX_AI_TRIAGE_BATCH = 30;

export type AiTriageAction = "enqueue" | "review" | "clarify" | "defer";

export type AiTriageParsedItem = {
  taskId: string;
  action: AiTriageAction;
  reason: string;
  recommendedAgentId?: string;
  verifyHint?: string;
  questions?: string[];
  duplicateOf?: string;
};

export type AiTriageParseResult = {
  items: AiTriageParsedItem[];
  unclassifiedIds: string[];
  fallback: boolean;
};

export type AiTriageScope = "selected" | "unconfirmed" | "todo";

export type AgentMatchReason =
  | "assigned"
  | "project"
  | "recent"
  | "last"
  | "single";

export type InferredTriageAgent = {
  agentId?: string;
  reason?: AgentMatchReason;
  matchedLabel?: string;
};

type FencedBlock = {
  lang: string;
  body: string;
};

function collapseWhitespace(value: string, limit: number): string {
  const collapsed = value.trim().replace(/\s+/g, " ");
  const chars = Array.from(collapsed);
  if (chars.length <= limit) return collapsed;
  return chars.slice(0, Math.max(0, limit - 1)).join("") + "…";
}

function extractFencedBlocks(markdown: string): FencedBlock[] {
  const lines = markdown.replace(/\r\n/g, "\n").split("\n");
  const blocks: FencedBlock[] = [];
  let inFence = false;
  let fenceLen = 0;
  let lang = "";
  let bodyLines: string[] = [];

  for (const line of lines) {
    const trimmed = line.trim();
    if (!inFence) {
      if (trimmed.startsWith("```")) {
        let n = 0;
        while (n < trimmed.length && trimmed[n] === "`") n += 1;
        const rest = trimmed.slice(n).trim();
        if (rest.includes("`")) continue;
        inFence = true;
        fenceLen = n;
        lang = (rest.split(/\s+/)[0] ?? "").toLowerCase();
        bodyLines = [];
      }
      continue;
    }
    if (trimmed.startsWith("```")) {
      let n = 0;
      while (n < trimmed.length && trimmed[n] === "`") n += 1;
      if (n >= fenceLen && trimmed.slice(n).trim() === "") {
        blocks.push({ lang, body: bodyLines.join("\n").trim() });
        inFence = false;
        fenceLen = 0;
        lang = "";
        bodyLines = [];
        continue;
      }
    }
    bodyLines.push(line);
  }
  return blocks;
}

function normalizeAction(raw: unknown): AiTriageAction | undefined {
  if (typeof raw !== "string") return undefined;
  switch (raw.trim().toLowerCase()) {
    case "enqueue":
      return "enqueue";
    case "review":
      return "review";
    case "clarify":
      return "clarify";
    case "defer":
      return "defer";
    default:
      return undefined;
  }
}

function decodeBlock(
  body: string,
  expected: ReadonlySet<string>,
  validAgents: ReadonlySet<string>,
  fallbackAgentId: string,
): AiTriageParsedItem[] | undefined {
  let parsed: unknown;
  try {
    parsed = JSON.parse(body);
  } catch {
    return undefined;
  }
  if (!parsed || typeof parsed !== "object" || !Array.isArray((parsed as { items?: unknown }).items)) {
    return undefined;
  }
  const rawItems = (parsed as { items: unknown[] }).items;
  if (rawItems.length === 0) return undefined;

  const seen = new Set<string>();
  const items: AiTriageParsedItem[] = [];
  for (const entry of rawItems) {
    if (!entry || typeof entry !== "object") continue;
    const obj = entry as Record<string, unknown>;
    const taskId = typeof obj.taskId === "string" ? obj.taskId.trim() : "";
    if (!taskId || seen.has(taskId)) continue;
    if (expected.size > 0 && !expected.has(taskId)) continue;
    const action = normalizeAction(obj.action);
    if (!action) continue;

    seen.add(taskId);
    const rawAgent =
      typeof obj.recommendedAgentId === "string"
        ? obj.recommendedAgentId.trim()
        : "";
    const recommendedAgentId =
      rawAgent && (validAgents.size === 0 || validAgents.has(rawAgent))
        ? rawAgent
        : fallbackAgentId || undefined;
    const reason =
      typeof obj.reason === "string" ? collapseWhitespace(obj.reason, 400) : "";
    const verifyHint =
      typeof obj.verifyHint === "string"
        ? collapseWhitespace(obj.verifyHint, 200)
        : "";
    const duplicateOf =
      typeof obj.duplicateOf === "string"
        ? collapseWhitespace(obj.duplicateOf, 100)
        : "";
    const questions: string[] = [];
    if (Array.isArray(obj.questions)) {
      for (const q of obj.questions) {
        if (typeof q !== "string") continue;
        const clean = collapseWhitespace(q, 240);
        if (clean) questions.push(clean);
        if (questions.length >= 4) break;
      }
    }
    items.push({
      taskId,
      action,
      reason,
      ...(recommendedAgentId ? { recommendedAgentId } : {}),
      ...(verifyHint ? { verifyHint } : {}),
      ...(questions.length ? { questions } : {}),
      ...(duplicateOf ? { duplicateOf } : {}),
    });
  }
  return items.length > 0 ? items : undefined;
}

/**
 * Three-tier tolerant parser mirroring internal/app.ParseTaskTriageReport:
 * 1. Prefer the last valid ```lever-triage block.
 * 2. Fall back to the last valid ```json (or untagged) block.
 * 3. Otherwise degrade cleanly to `{ items: [], unclassifiedIds: [], fallback: true }`.
 */
export function parseTaskTriageReport(
  markdown: string,
  expectedTaskIds: readonly string[],
  validAgentIds: ReadonlySet<string>,
  fallbackAgentId: string,
): AiTriageParseResult {
  const expected = new Set(expectedTaskIds);
  const blocks = extractFencedBlocks(markdown);

  let items: AiTriageParsedItem[] | undefined;
  for (let i = blocks.length - 1; i >= 0; i -= 1) {
    if (blocks[i].lang === "lever-triage") {
      items = decodeBlock(blocks[i].body, expected, validAgentIds, fallbackAgentId);
      if (items) break;
    }
  }
  if (!items) {
    for (let i = blocks.length - 1; i >= 0; i -= 1) {
      if (blocks[i].lang === "json" || blocks[i].lang === "") {
        items = decodeBlock(blocks[i].body, expected, validAgentIds, fallbackAgentId);
        if (items) break;
      }
    }
  }
  if (!items || items.length === 0) {
    return { items: [], unclassifiedIds: [], fallback: true };
  }
  const classified = new Set(items.map((item) => item.taskId));
  const unclassifiedIds = expectedTaskIds.filter((id) => !classified.has(id));
  return { items, unclassifiedIds, fallback: false };
}

function pathBasename(path: string): string {
  const trimmed = path.trim().replace(/[\\/]+$/, "");
  if (!trimmed) return "";
  const idx = Math.max(trimmed.lastIndexOf("/"), trimmed.lastIndexOf("\\"));
  return (idx >= 0 ? trimmed.slice(idx + 1) : trimmed).toLowerCase();
}

function projectTokens(project: string): string[] {
  const clean = project.trim().toLowerCase();
  if (!clean) return [];
  const parts = clean.split("/").filter(Boolean);
  const repo = parts[parts.length - 1];
  return repo && repo !== clean ? [clean, repo] : [clean];
}

function topCount(counts: Map<string, number>): string | undefined {
  let bestKey: string | undefined;
  let bestCount = 0;
  for (const [key, count] of counts) {
    if (count > bestCount) {
      bestKey = key;
      bestCount = count;
    }
  }
  return bestKey;
}

export function inferDefaultTriageAgent({
  tasks,
  agents,
  executions,
  projects,
  lastAgentId,
}: {
  tasks: readonly { agentId?: string; project?: string }[];
  agents: readonly {
    id: string;
    name: string;
    archived?: boolean;
    profile: {
      projectId?: string;
      roots?: readonly { path: string }[];
    };
  }[];
  executions?: readonly { agentId: string; taskId: string; activityAt?: string }[];
  taskProjectById?: ReadonlyMap<string, string>;
  projects?: readonly { id: string; name: string }[];
  lastAgentId?: string;
}): InferredTriageAgent {
  const active = agents.filter((agent) => !agent.archived);
  if (active.length === 0) return {};
  const activeIds = new Set(active.map((agent) => agent.id));

  // 1. Majority already-assigned active agent in the batch.
  const assignedCounts = new Map<string, number>();
  for (const task of tasks) {
    if (task.agentId && activeIds.has(task.agentId)) {
      assignedCounts.set(task.agentId, (assignedCounts.get(task.agentId) ?? 0) + 1);
    }
  }
  const topAssigned = topCount(assignedCounts);
  if (topAssigned) {
    return { agentId: topAssigned, reason: "assigned" };
  }

  // 2. Match majority project/repo name against Project.name or Agent scope root basename.
  const projectCounts = new Map<string, number>();
  for (const task of tasks) {
    const p = task.project?.trim();
    if (p) projectCounts.set(p, (projectCounts.get(p) ?? 0) + 1);
  }
  const primaryProject = topCount(projectCounts);
  if (primaryProject) {
    const tokens = new Set(projectTokens(primaryProject));
    const projectNameById = new Map(
      (projects ?? []).map((p) => [p.id, p.name.trim().toLowerCase()]),
    );
    for (const agent of active) {
      const boundProject = agent.profile.projectId
        ? projectNameById.get(agent.profile.projectId)
        : undefined;
      if (boundProject && tokens.has(boundProject)) {
        return { agentId: agent.id, reason: "project", matchedLabel: primaryProject };
      }
      for (const root of agent.profile.roots ?? []) {
        const base = pathBasename(root.path);
        if (base && tokens.has(base)) {
          return { agentId: agent.id, reason: "project", matchedLabel: base };
        }
      }
    }
  }

  // 3. Most recent active execution on any active agent.
  if (executions && executions.length > 0 && primaryProject) {
    // Callers can pre-filter executions to the matching project when available.
    const sorted = [...executions]
      .filter((item) => activeIds.has(item.agentId))
      .sort((a, b) => (b.activityAt ?? "").localeCompare(a.activityAt ?? ""));
    if (sorted[0]) {
      return { agentId: sorted[0].agentId, reason: "recent", matchedLabel: primaryProject };
    }
  }

  // 4. Remembered choice in this browser.
  if (lastAgentId && activeIds.has(lastAgentId)) {
    return { agentId: lastAgentId, reason: "last" };
  }

  // 5. Sole active agent.
  if (active.length === 1) {
    return { agentId: active[0].id, reason: "single" };
  }
  return { agentId: active[0].id };
}

export function isTriageEligibleTask(task: {
  record: string;
  status: string;
}): boolean {
  if (task.record === "automation") return false;
  return task.status !== "done" && task.status !== "closed";
}

export function selectTriageBatch<
  T extends { id: string; record: string; status: string },
>(
  candidates: readonly T[],
  limit = DEFAULT_AI_TRIAGE_BATCH,
): {
  batch: T[];
  totalCandidates: number;
  truncatedCount: number;
} {
  const capped = Math.max(1, Math.min(limit, MAX_AI_TRIAGE_BATCH));
  const seen = new Set<string>();
  const eligible: T[] = [];
  for (const task of candidates) {
    if (!task.id || seen.has(task.id) || !isTriageEligibleTask(task)) continue;
    seen.add(task.id);
    eligible.push(task);
  }
  const batch = eligible.slice(0, capped);
  return {
    batch,
    totalCandidates: eligible.length,
    truncatedCount: Math.max(0, eligible.length - batch.length),
  };
}

export function buildClarifyDraftText(
  task: { title: string; project?: string; reference?: string; body?: string },
  questions: readonly string[],
  language: string,
): string {
  const zh = language.toLowerCase().startsWith("zh");
  const label = [task.project, task.reference].filter(Boolean).join(" ");
  const header = label ? `${task.title} (${label})` : task.title;
  const lines: string[] = [];
  if (zh) {
    lines.push(`我们先讨论并澄清一下这个待办任务（暂不修改代码或任务状态）：`);
    lines.push(`**${header}**`);
    if (questions.length > 0) {
      lines.push("", "AI 分诊指出的关键待澄清问题：");
      for (const q of questions) lines.push(`- ${q}`);
    }
    lines.push("", "请结合当前仓库上下文帮我分析可选方案，并补充还有哪些需要确认的边界条件。");
  } else {
    lines.push(
      "Let's discuss and clarify this task before dispatching it (do not edit files yet):",
    );
    lines.push(`**${header}**`);
    if (questions.length > 0) {
      lines.push("", "Key open questions raised during AI triage:");
      for (const q of questions) lines.push(`- ${q}`);
    }
    lines.push(
      "",
      "Please outline concrete options grounded in the repository and flag any other missing constraints.",
    );
  }
  return lines.join("\n");
}

export function triageTierTone(
  tier: string | undefined,
): "positive" | "attention" | "danger" {
  switch (tier) {
    case "sandbox_readonly":
    case "plan_readonly":
      return "positive";
    case "ask_fallback":
      return "attention";
    default:
      return "danger";
  }
}
