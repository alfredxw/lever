import type { TFunction } from "i18next";
import type {
  DelegatedRun,
  ImageFile,
  Item,
  Request,
  Run,
} from "../../api/types.gen.ts";

function nativeSubagentTitle(item?: Item) {
  return item?.title || item?.subagent?.prompt?.split("\n", 1)[0];
}

export type SubagentOrigin = "native" | "managed";

export type UnifiedSubagent = {
  id: string;
  origin: SubagentOrigin;
  title: string;
  shortTitle: string;
  status: string;
  provider?: string;
  model?: string;
  prompt?: string;
  progress?: string;
  result?: string;
  imageFiles?: ImageFile[];
  startedAt?: string;
  finishedAt?: string;
  requests: Request[];
  canStop: boolean;
  canOpenThread: boolean;
  nativeItem?: Item;
  delegatedRun?: DelegatedRun;
};

const ACTIVE_SUBAGENT_STATUSES = new Set([
  "queued",
  "starting",
  "running",
  "waiting_user",
  "cancelling",
]);

export function isSubagentActive(status: string): boolean {
  return ACTIVE_SUBAGENT_STATUSES.has(status);
}

export function splitDelegatedRuns(delegatedRuns?: DelegatedRun[]): {
  managedSubagents: DelegatedRun[];
  peerDelegations: DelegatedRun[];
} {
  if (!delegatedRuns?.length) {
    return { managedSubagents: [], peerDelegations: [] };
  }
  const managedSubagents: DelegatedRun[] = [];
  const peerDelegations: DelegatedRun[] = [];
  for (const run of delegatedRuns) {
    if (run.subagent) managedSubagents.push(run);
    else peerDelegations.push(run);
  }
  return { managedSubagents, peerDelegations };
}

export function subagentShortLabel(title: string, fallback: string): string {
  const cleaned = title.replace(/\s+/g, " ").trim();
  if (!cleaned) return fallback;
  const runes = Array.from(cleaned);
  return runes.length > 10 ? `${runes.slice(0, 10).join("")}…` : cleaned;
}

export function buildUnifiedSubagents({
  run,
  nativeItems,
  managedRuns,
  requests,
  allRequests,
  t,
}: {
  run: Pick<Run, "id" | "selection">;
  nativeItems: Item[];
  managedRuns: DelegatedRun[];
  requests: Request[];
  allRequests?: Request[];
  t: TFunction;
}): UnifiedSubagent[] {
  const fallbackName = t("chat.subagent");
  const list: UnifiedSubagent[] = [];

  for (const item of nativeItems) {
    const linkedRequests = requests.filter(
      (req) => req.subagentId === item.id,
    );
    const status = linkedRequests.length > 0 ? "waiting_user" : item.status;
    const title = nativeSubagentTitle(item) || fallbackName;
    const activity = item.subagent;
    list.push({
      id: item.id,
      origin: "native",
      title,
      shortTitle: subagentShortLabel(title, fallbackName),
      status,
      provider: run.selection.provider,
      model: activity?.model || undefined,
      prompt: activity?.prompt || undefined,
      progress: activity?.progress || undefined,
      result: item.text || undefined,
      imageFiles: item.imageFiles,
      startedAt: activity?.startedAt || undefined,
      finishedAt: activity?.finishedAt || undefined,
      requests: linkedRequests,
      canStop: false,
      canOpenThread: false,
      nativeItem: item,
    });
  }

  const requestPool = allRequests ?? requests;
  for (const dRun of managedRuns) {
    const isRemote = Boolean(dRun.deviceId);
    const childRequests = isRemote
      ? (dRun.remoteRequests ?? [])
      : requestPool.filter((req) => req.runId === dRun.runId);
    const status = childRequests.length > 0 ? "waiting_user" : dRun.status;
    const id =
      dRun.delegationId ||
      dRun.remoteRowId ||
      dRun.runId ||
      `managed:${dRun.sessionId}`;
    const title = dRun.title?.trim() || dRun.model?.trim() || fallbackName;
    const active = isSubagentActive(status);
    list.push({
      id,
      origin: "managed",
      title,
      shortTitle: subagentShortLabel(title, fallbackName),
      status,
      provider: dRun.provider || undefined,
      model: dRun.model || undefined,
      progress: dRun.summary?.trim() || undefined,
      requests: childRequests,
      canStop: active && status !== "cancelling",
      canOpenThread: Boolean(dRun.sessionId && dRun.chatId),
      delegatedRun: dRun,
    });
  }

  return list;
}

export type SubagentTally = {
  total: number;
  waiting: number;
  running: number;
  failed: number;
  completed: number;
  active: number;
};

export function tallySubagents(list: readonly UnifiedSubagent[]): SubagentTally {
  let waiting = 0;
  let running = 0;
  let failed = 0;
  let completed = 0;
  for (const item of list) {
    if (item.status === "waiting_user") waiting++;
    else if (isSubagentActive(item.status)) running++;
    else if (item.status === "failed") failed++;
    else if (item.status === "completed") completed++;
  }
  return {
    total: list.length,
    waiting,
    running,
    failed,
    completed,
    active: waiting + running,
  };
}

export function subagentSummaryPhrase(
  list: readonly UnifiedSubagent[],
  t: TFunction,
): string {
  const counts = tallySubagents(list);
  if (counts.total === 0) return "";
  if (counts.active === 0 && counts.failed === 0 && counts.completed === counts.total) {
    return t("chat.subagentsAllCompleted", { count: counts.total });
  }
  const parts: string[] = [t("chat.subagentCount", { count: counts.total })];
  if (counts.waiting > 0) {
    parts.push(t("chat.subagentsWaiting", { count: counts.waiting }));
  }
  if (counts.running > 0) {
    parts.push(t("chat.subagentsRunning", { count: counts.running }));
  }
  if (counts.failed > 0 && counts.active === 0) {
    parts.push(t("chat.subagentsFailed", { count: counts.failed }));
  }
  return parts.join(" · ");
}
