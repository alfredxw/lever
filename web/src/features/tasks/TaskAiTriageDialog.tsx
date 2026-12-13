import { useEffect, useMemo, useRef, useState } from "react";
import { AlertTriangle, Info, Search, Sparkles } from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { useHost } from "@/api/hostContext";
import type {
  Agent,
  Project,
  TaskExecution,
  TaskTriageAgentCapability,
  TaskTriageSnapshot,
} from "@/api/types.gen";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import {
  InputGroup,
  InputGroupAddon,
  InputGroupInput,
} from "@/components/ui/input-group";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { AgentAvatar } from "@/features/agents/AgentAvatar";
import type { BoardTask } from "./taskBoardModel";
import {
  DEFAULT_AI_TRIAGE_BATCH,
  inferDefaultTriageAgent,
  selectTriageBatch,
  triageTierTone,
  type AiTriageScope,
} from "./taskAiTriageLogic";
import {
  LAST_TRIAGE_AGENT_STORAGE_KEY,
  startTaskTriage,
  useTaskTriageCapabilities,
} from "./useTaskAiTriage";

export type TriageScopeCandidates = {
  selected: BoardTask[];
  unconfirmed: BoardTask[];
  todo: BoardTask[];
};

function shortScopePath(agent: Agent): string {
  const primary =
    agent.profile.roots?.find((r) => r.id === agent.profile.primaryRootId) ??
    agent.profile.roots?.[0];
  if (!primary?.path) return "";
  const parts = primary.path.split(/[\\/]/).filter(Boolean);
  return parts.length > 2 ? `…/${parts.slice(-2).join("/")}` : primary.path;
}

export function TaskAiTriageDialog({
  open,
  initialScope,
  candidates,
  agents,
  executions,
  projects,
  allTasks,
  onOpenChange,
  onStarted,
}: {
  open: boolean;
  initialScope: AiTriageScope;
  candidates: TriageScopeCandidates;
  agents: Agent[];
  executions: Map<string, TaskExecution>;
  projects?: Project[];
  allTasks: BoardTask[];
  onOpenChange: (open: boolean) => void;
  onStarted: (snapshot: TaskTriageSnapshot) => void;
}) {
  const { t, i18n } = useTranslation();
  const host = useHost();
  const [scope, setScope] = useState<AiTriageScope>(initialScope);
  const [agentId, setAgentId] = useState("");
  const [agentQuery, setAgentQuery] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const userPickedAgentRef = useRef(false);

  const capabilitiesQuery = useTaskTriageCapabilities(open);
  const capByAgent = useMemo(
    () =>
      new Map<string, TaskTriageAgentCapability>(
        (capabilitiesQuery.data ?? []).map((cap) => [cap.agentId, cap]),
      ),
    [capabilitiesQuery.data],
  );

  const activeAgents = useMemo(
    () => agents.filter((agent) => !agent.archived),
    [agents],
  );

  const scopeBatches = useMemo(
    () => ({
      selected: selectTriageBatch(candidates.selected, DEFAULT_AI_TRIAGE_BATCH),
      unconfirmed: selectTriageBatch(
        candidates.unconfirmed,
        DEFAULT_AI_TRIAGE_BATCH,
      ),
      todo: selectTriageBatch(candidates.todo, DEFAULT_AI_TRIAGE_BATCH),
    }),
    [candidates],
  );

  useEffect(() => {
    if (!open) return;
    userPickedAgentRef.current = false;
    setAgentQuery("");
    if (scopeBatches[initialScope].totalCandidates > 0) {
      setScope(initialScope);
    } else if (scopeBatches.selected.totalCandidates > 0) {
      setScope("selected");
    } else if (scopeBatches.unconfirmed.totalCandidates > 0) {
      setScope("unconfirmed");
    } else {
      setScope("todo");
    }
  }, [open, initialScope]); // eslint-disable-line react-hooks/exhaustive-deps

  const currentBatch = scopeBatches[scope];

  const matchingExecutions = useMemo(() => {
    const projectCounts = new Map<string, number>();
    for (const task of currentBatch.batch) {
      const p = task.project.trim();
      if (p) projectCounts.set(p, (projectCounts.get(p) ?? 0) + 1);
    }
    let primaryProject = "";
    let maxCount = 0;
    for (const [p, count] of projectCounts) {
      if (count > maxCount) {
        primaryProject = p;
        maxCount = count;
      }
    }
    if (!primaryProject) return [];
    const taskProjectById = new Map(allTasks.map((task) => [task.id, task.project]));
    const list: TaskExecution[] = [];
    for (const exec of executions.values()) {
      if (taskProjectById.get(exec.taskId) === primaryProject) {
        list.push(exec);
      }
    }
    return list;
  }, [allTasks, currentBatch.batch, executions]);

  const inferred = useMemo(() => {
    const lastAgentId =
      typeof localStorage !== "undefined"
        ? (localStorage.getItem(LAST_TRIAGE_AGENT_STORAGE_KEY) ?? undefined)
        : undefined;
    return inferDefaultTriageAgent({
      tasks: currentBatch.batch,
      agents: activeAgents,
      executions: matchingExecutions,
      projects,
      lastAgentId,
    });
  }, [activeAgents, currentBatch.batch, matchingExecutions, projects]);

  useEffect(() => {
    if (!open || userPickedAgentRef.current) return;
    setAgentId(inferred.agentId ?? activeAgents[0]?.id ?? "");
  }, [open, inferred.agentId, activeAgents]);

  const filteredAgents = useMemo(() => {
    const term = agentQuery.trim().toLowerCase();
    if (!term) return activeAgents;
    return activeAgents.filter((agent) => {
      const cap = capByAgent.get(agent.id);
      return [
        agent.name,
        cap?.providerName,
        agent.profile.provider,
        ...(agent.profile.roots?.map((r) => r.path) ?? []),
      ].some((value) => value?.toLowerCase().includes(term));
    });
  }, [activeAgents, agentQuery, capByAgent]);

  const selectedAgent = activeAgents.find((a) => a.id === agentId);
  const selectedCap = selectedAgent ? capByAgent.get(selectedAgent.id) : undefined;
  const selectedTier = selectedCap?.permissionTier;
  const isUnverified = selectedTier === "unverified";
  const isAskFallback = selectedTier === "ask_fallback";
  const canSubmit =
    !submitting &&
    !!selectedAgent &&
    currentBatch.batch.length > 0 &&
    !capabilitiesQuery.isPending;

  async function handleStart() {
    if (!selectedAgent || currentBatch.batch.length === 0 || submitting) return;
    setSubmitting(true);
    try {
      try {
        localStorage.setItem(LAST_TRIAGE_AGENT_STORAGE_KEY, selectedAgent.id);
      } catch {
        // Ignore storage quota errors.
      }
      const snapshot = await startTaskTriage(
        {
          commandId: crypto.randomUUID(),
          agentId: selectedAgent.id,
          scopeLabel: scope,
          tasks: currentBatch.batch.map((task) => ({
            id: task.id,
            record: task.record,
            noteId: task.noteId,
          })),
          totalCandidates: currentBatch.totalCandidates,
          confirmUnverified: isUnverified,
          language: i18n.language,
        },
        host.client,
      );
      onOpenChange(false);
      onStarted(snapshot);
    } catch (error) {
      toast.error(error instanceof Error ? error.message : String(error));
    } finally {
      setSubmitting(false);
    }
  }

  function matchBadgeLabel(targetId: string): string | undefined {
    if (inferred.agentId !== targetId || !inferred.reason) return undefined;
    switch (inferred.reason) {
      case "project":
        return t("tasks.aiTriage.matchProject", {
          label: inferred.matchedLabel ?? "",
        });
      case "assigned":
        return t("tasks.aiTriage.matchAssigned");
      case "recent":
        return t("tasks.aiTriage.matchRecent");
      default:
        return undefined;
    }
  }

  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!submitting) onOpenChange(next);
      }}
    >
      <DialogContent className="task-ai-triage-dialog sm:max-w-[480px]">
        <DialogHeader>
          <DialogTitle>{t("tasks.aiTriage.launchTitle")}</DialogTitle>
          <DialogDescription>
            {t("tasks.aiTriage.launchDescription")}
          </DialogDescription>
        </DialogHeader>

        <div className="task-ai-triage-form">
          <div className="task-ai-triage-field">
            <span className="task-ai-triage-label">
              {t("tasks.aiTriage.scopeLabel")}
            </span>
            <ToggleGroup
              type="single"
              variant="outline"
              size="sm"
              spacing={0}
              className="task-segmented-toggle task-ai-triage-scope-toggle"
              aria-label={t("tasks.aiTriage.scopeLabel")}
              value={scope}
              onValueChange={(value) => {
                if (
                  value === "selected" ||
                  value === "unconfirmed" ||
                  value === "todo"
                ) {
                  setScope(value);
                }
              }}
            >
              <ToggleGroupItem
                value="selected"
                disabled={scopeBatches.selected.totalCandidates === 0}
              >
                <span>{t("tasks.aiTriage.scope.selected")}</span>
                <span className="ml-1 text-[11px] opacity-70 tabular-nums">
                  {scopeBatches.selected.totalCandidates}
                </span>
              </ToggleGroupItem>
              <ToggleGroupItem
                value="unconfirmed"
                disabled={scopeBatches.unconfirmed.totalCandidates === 0}
              >
                <span>{t("tasks.aiTriage.scope.unconfirmed")}</span>
                <span className="ml-1 text-[11px] opacity-70 tabular-nums">
                  {scopeBatches.unconfirmed.totalCandidates}
                </span>
              </ToggleGroupItem>
              <ToggleGroupItem
                value="todo"
                disabled={scopeBatches.todo.totalCandidates === 0}
              >
                <span>{t("tasks.aiTriage.scope.todo")}</span>
                <span className="ml-1 text-[11px] opacity-70 tabular-nums">
                  {scopeBatches.todo.totalCandidates}
                </span>
              </ToggleGroupItem>
            </ToggleGroup>

            {currentBatch.truncatedCount > 0 ? (
              <Alert className="task-ai-triage-notice">
                <Info aria-hidden="true" />
                <AlertDescription>
                  {t("tasks.aiTriage.batchTruncatedHint", {
                    total: currentBatch.totalCandidates,
                    limit: DEFAULT_AI_TRIAGE_BATCH,
                  })}
                </AlertDescription>
              </Alert>
            ) : currentBatch.totalCandidates === 0 ? (
              <span className="task-ai-triage-hint">
                {t("tasks.aiTriage.noEligibleTasks")}
              </span>
            ) : (
              <span className="task-ai-triage-hint">
                {t("tasks.aiTriage.batchBudgetHint", {
                  limit: DEFAULT_AI_TRIAGE_BATCH,
                })}
              </span>
            )}
          </div>

          <div className="task-ai-triage-field">
            <span className="task-ai-triage-label">
              {t("tasks.aiTriage.agentLabel")}
            </span>
            {activeAgents.length > 6 && (
              <InputGroup className="h-8">
                <InputGroupAddon>
                  <Search className="size-3.5" aria-hidden="true" />
                </InputGroupAddon>
                <InputGroupInput
                  value={agentQuery}
                  onChange={(event) => setAgentQuery(event.target.value)}
                  placeholder={t("tasks.aiTriage.searchAgents")}
                  aria-label={t("tasks.aiTriage.searchAgents")}
                />
              </InputGroup>
            )}
            {activeAgents.length === 0 ? (
              <span className="task-ai-triage-hint">
                {t("tasks.aiTriage.noAgents")}
              </span>
            ) : (
              <div
                className="task-ai-triage-agent-list"
                role="radiogroup"
                aria-label={t("tasks.aiTriage.agentLabel")}
              >
                {filteredAgents.map((agent) => {
                  const cap = capByAgent.get(agent.id);
                  const tier = cap?.permissionTier;
                  const tone = tier ? triageTierTone(tier) : undefined;
                  const selected = agent.id === agentId;
                  const matchHint = matchBadgeLabel(agent.id);
                  const scopePath = shortScopePath(agent);
                  return (
                    <button
                      key={agent.id}
                      type="button"
                      role="radio"
                      aria-checked={selected}
                      className="task-ai-triage-agent-option"
                      data-selected={selected || undefined}
                      onClick={() => {
                        userPickedAgentRef.current = true;
                        setAgentId(agent.id);
                      }}
                    >
                      <AgentAvatar agent={agent} size="sm" />
                      <div className="task-ai-triage-agent-info">
                        <div className="task-ai-triage-agent-name">
                          <span className="truncate">{agent.name}</span>
                          {matchHint && (
                            <span className="task-ai-triage-chip">
                              {matchHint}
                            </span>
                          )}
                        </div>
                        <div className="task-ai-triage-agent-sub truncate">
                          {cap?.providerName || agent.profile.provider}
                          {scopePath ? ` · ${scopePath}` : ""}
                        </div>
                      </div>
                      {tier && (
                        <span
                          className="task-ai-triage-chip"
                          data-tone={tone}
                        >
                          {t("tasks.aiTriage.tier." + tier)}
                        </span>
                      )}
                    </button>
                  );
                })}
                {filteredAgents.length === 0 && (
                  <div className="task-ai-triage-agent-empty">
                    {t("tasks.noMatches")}
                  </div>
                )}
              </div>
            )}

            {isAskFallback && (
              <Alert className="task-ai-triage-notice" data-tone="attention">
                <AlertTriangle aria-hidden="true" />
                <AlertDescription>
                  {t("tasks.aiTriage.askFallbackWarning", {
                    provider:
                      selectedCap?.providerName ||
                      selectedAgent?.profile.provider ||
                      "",
                    mode: selectedCap?.effectivePermission || "ask",
                  })}
                </AlertDescription>
              </Alert>
            )}
            {isUnverified && (
              <Alert className="task-ai-triage-notice" data-tone="danger">
                <AlertTriangle aria-hidden="true" />
                <AlertDescription>
                  {t("tasks.aiTriage.unverifiedWarning", {
                    provider:
                      selectedCap?.providerName ||
                      selectedAgent?.profile.provider ||
                      "",
                  })}
                </AlertDescription>
              </Alert>
            )}
          </div>
        </div>

        <DialogFooter>
          <Button
            type="button"
            variant="outline"
            disabled={submitting}
            onClick={() => onOpenChange(false)}
          >
            {t("common.cancel")}
          </Button>
          <Button
            type="button"
            disabled={!canSubmit}
            onClick={() => void handleStart()}
          >
            <Sparkles data-icon="inline-start" />
            {submitting
              ? t("tasks.aiTriage.starting")
              : isUnverified
                ? t("tasks.aiTriage.startUnverified")
                : t("tasks.aiTriage.start", {
                    count: currentBatch.batch.length,
                  })}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
