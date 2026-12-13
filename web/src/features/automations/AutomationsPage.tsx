import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import {
  Activity,
  Bell,
  BellOff,
  CheckCheck,
  Inbox,
  InfinityIcon,
  Plus,
  Search,
  Sparkles,
} from "lucide-react";
import { motion } from "motion/react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { active } from "@/api/client";
import {
  HostProvider,
  useHost,
  useHostRegistry,
  type HostId,
  type HostRuntime,
} from "@/api/hostContext";
import type {
  Agent,
  Automation,
  AutomationRun,
  Chat,
  Issue,
  MessageQuote,
  Request,
  TaskExecution,
} from "@/api/types.gen";
import { ErrorNotice, Loading } from "@/components/common";
import { Button } from "@/components/ui/button";
import {
  Empty,
  EmptyDescription,
  EmptyMedia,
  EmptyTitle,
} from "@/components/ui/empty";
import {
  InputGroup,
  InputGroupAddon,
  InputGroupInput,
} from "@/components/ui/input-group";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Skeleton } from "@/components/ui/skeleton";
import { Tabs, TabsContent } from "@/components/ui/tabs";
import {
  SecondarySidebar,
  useSecondarySidebarState,
} from "@/components/workbench/SecondarySidebar";
import { AgentAvatar } from "@/features/agents/AgentAvatar";
import type { OpenChatFile } from "@/features/chat/ChatResponse";
import type { OpenRun } from "@/features/chat/DelegatedTasks";
import {
  HostBadge,
  HostIcon,
  HostScopeFilterControl,
} from "@/features/nodes/HostScopeMenu";
import { hostDisplayName, useHostScope } from "@/features/nodes/useHostScope";
import { useCompactPanel } from "@/hooks/useCompactPanel";
import { usePrefersReducedMotion } from "@/hooks/usePrefersReducedMotion";
import { TaskDispatchPanel } from "@/features/tasks/TaskDispatchPanel";
import type { TaskWorkflow } from "@/features/tasks/taskWorkflow";
import { useTaskDispatch } from "@/features/tasks/useTaskDispatch";
import { primaryDirectory } from "@/features/worktrees/scope";
import { AutomationConfigView } from "./AutomationConfigView";
import { AutomationEditor } from "./AutomationEditor";
import { FormRow } from "./AutomationFormControls";
import { AutomationMemoryView } from "./AutomationMemoryView";
import {
  AutomationMonitor,
  type MonitorPlanRow,
  type MonitorRunItem,
} from "./AutomationMonitor";
import { AutomationPlanHeader } from "./AutomationPlanHeader";
import { AutomationPlanIcon } from "./AutomationPlanIcon";
import { AutomationRunCard } from "./AutomationRunCard";
import {
  createFindingWorkItem,
  type AutomationDispatchTarget,
} from "./AutomationRunOutput";
import { AutomationRunReader } from "./AutomationRunReader";
import { AutomationSparkline } from "./AutomationSparkline";
import {
  AutomationSummaryStrip,
  usePlanConfigAttention,
} from "./AutomationSummaryStrip";
import {
  automationHistoryQuery,
  automationMemorySupported,
  automationPath,
  automationRunsFeedQuery,
  automationsQuery,
  canEditHostAutomations,
  dayGroupLabel,
  eventSourceKey,
  isAutomationRunDismissible,
  isSilentOutcome,
  nextLabel,
  notifyPolicyOf,
  planTargets,
  runNeedsAttention,
  triggerLabel,
  type AutomationConfigSection,
  type AutomationPlanTab,
  type EventSourceOption,
} from "./automationsQuery";
import {
  MultiHostAutomationBridges,
  useMultiHostAutomationStore,
} from "./useMultiHostAutomations";
import "./automations.css";

type WorkbenchView = "inbox" | "attention" | "monitor";

export type AutomationSelection = { hostId: HostId; id: string };

const emptyAgents: Agent[] = [];
const emptyChats: Chat[] = [];
const emptyRequests: Request[] = [];

function planAddress(hostId: HostId, planId: string) {
  return `${hostId}:${planId}`;
}

function runAddress(hostId: HostId, runId: string) {
  return `${hostId}:${runId}`;
}

function runTimestampMs(run: AutomationRun): number {
  if (run.plannedAt) return run.plannedAt * 1000;
  return Date.parse(run.createdAt) || 0;
}

function resolveRunAgent(
  run: AutomationRun,
  plan: Automation | undefined,
  agents: readonly Agent[],
  chats: readonly Chat[],
) {
  const explicitId = run.agentId || run.execution?.agentId;
  if (explicitId) {
    const found = agents.find((a) => a.id === explicitId);
    if (found) return found;
  }
  if (plan) {
    if (run.targetId) {
      const target = planTargets(plan).find((t) => t.id === run.targetId);
      if (target?.agentId) {
        const found = agents.find((a) => a.id === target.agentId);
        if (found) return found;
      }
    }
    const chat = chats.find(
      (c) => c.id === (plan.destination.chatId || plan.boundChatId),
    );
    const fallbackId = plan.destination.agentId || chat?.agentId;
    if (fallbackId) return agents.find((a) => a.id === fallbackId);
  }
  return undefined;
}

type PlanRow = Omit<MonitorPlanRow, "agents"> & {
  agent?: Agent;
  agents: Agent[];
  chats: Chat[];
  requests: Request[];
  eventSources: EventSourceOption[];
  workItemsById: ReadonlyMap<string, Issue>;
  executions: ReadonlyMap<string, TaskExecution>;
  workflows: ReadonlyMap<string, TaskWorkflow>;
};

type FeedRunItem = {
  key: string;
  planKey: string;
  host: HostRuntime;
  run: AutomationRun;
  plan?: Automation;
  agents: Agent[];
  chats: Chat[];
  requests: Request[];
  workItemsById: ReadonlyMap<string, Issue>;
  executions: ReadonlyMap<string, TaskExecution>;
  workflows: ReadonlyMap<string, TaskWorkflow>;
};

export default function AutomationsPage({
  defaultHostId,
  defaultAgentId,
  selectedTarget,
  onSelect,
  onOpenChat,
  onOpenFile,
  onOpenRun,
  onOpenAgent,
  onForward,
}: {
  defaultHostId?: HostId;
  defaultAgentId?: string;
  selectedTarget?: AutomationSelection;
  onSelect: (target?: AutomationSelection) => void;
  onOpenChat: (hostId: HostId, run: TaskExecution, title: string) => void;
  onOpenFile: (hostId: HostId, ...args: Parameters<OpenChatFile>) => void;
  onOpenRun: (hostId: HostId, ...args: Parameters<OpenRun>) => void;
  onOpenAgent: (hostId: HostId, id: string) => void;
  onForward: (hostId: HostId, message: MessageQuote) => void;
}) {
  const { t, i18n } = useTranslation();
  const registry = useHostRegistry();
  const isHub = registry.localHost === null;
  const eligibleHosts = useMemo(
    () => registry.hosts.filter((host) => host.capabilities.automations),
    [registry.hosts],
  );
  const hostScope = useHostScope(
    isHub ? "lever:hub:scope:automations" : "lever:scope:automations",
    eligibleHosts,
  );
  const { store, dataByHost } = useMultiHostAutomationStore(
    hostScope.activeHosts,
  );

  // If caller jumps directly to an automation on an excluded device, include it.
  useEffect(() => {
    if (
      selectedTarget &&
      eligibleHosts.some((host) => host.id === selectedTarget.hostId) &&
      !hostScope.isIncluded(selectedTarget.hostId)
    ) {
      hostScope.toggleHost(selectedTarget.hostId);
    }
  }, [selectedTarget, eligibleHosts, hostScope]);

  const { compact, sidebar, setSidebar } = useSecondarySidebarState();
  const [view, setView] = useState<WorkbenchView>("inbox");
  const [search, setSearch] = useState("");
  const [showSessionWatches, setShowSessionWatches] = useState(false);
  const [creating, setCreating] = useState(false);
  const [createHostId, setCreateHostId] = useState<HostId | undefined>();
  const [showSilentInInbox, setShowSilentInInbox] = useState(false);
  const [selectedRunKey, setSelectedRunKey] = useState<string>();
  const [readerClosed, setReaderClosed] = useState(false);
  const stage = useRef<HTMLElement>(null);
  const narrowStage = useCompactPanel(stage, 760);
  const [scopeFilter, setScopeFilter] = useState<string>("all");
  const [planTab, setPlanTab] = useState<AutomationPlanTab>("runs");
  const [tabSwitchCount, setTabSwitchCount] = useState(0);
  const [configJump, setConfigJump] = useState<{
    section: AutomationConfigSection;
    seq: number;
  }>();
  const [dispatchState, setDispatchState] = useState<{
    host: HostRuntime;
    agents: Agent[];
    target: AutomationDispatchTarget;
  }>();
  const [pendingDoneKeys, setPendingDoneKeys] = useState<string[]>([]);
  const dispatchTrigger = useRef<HTMLButtonElement | null>(null);
  const [now, setNow] = useState(Date.now);

  function openDispatch(
    host: HostRuntime,
    hostAgents: Agent[],
    target: AutomationDispatchTarget,
    trigger: HTMLButtonElement,
  ) {
    dispatchTrigger.current = trigger;
    setDispatchState({ host, agents: hostAgents, target });
  }

  useEffect(() => {
    if (compact) setSidebar(false);
  }, [compact, setSidebar]);

  useEffect(() => {
    const timer = window.setInterval(() => setNow(Date.now()), 30_000);
    return () => window.clearInterval(timer);
  }, []);

  const showHostBadge = hostScope.activeHosts.length > 1;
  const creatableHosts = useMemo(() => {
    const scoped = hostScope.activeHosts.filter(canEditHostAutomations);
    return scoped.length ? scoped : eligibleHosts.filter(canEditHostAutomations);
  }, [hostScope.activeHosts, eligibleHosts]);

  function openCreateDialog() {
    if (!creatableHosts.length) return;
    const preferred =
      (hostScope.singleActiveHost &&
      canEditHostAutomations(hostScope.singleActiveHost)
        ? hostScope.singleActiveHost
        : undefined) ??
      (defaultHostId
        ? creatableHosts.find((host) => host.id === defaultHostId)
        : undefined) ??
      creatableHosts.find((host) => !host.isRemote) ??
      creatableHosts[0];
    setCreateHostId(preferred?.id);
    setCreating(true);
  }

  const runNow = useMutation({
    mutationFn: ({
      host,
      planId,
      targetId,
    }: {
      host: HostRuntime;
      planId: string;
      targetId?: string;
    }) =>
      host.api(
        `${automationPath}/${planId}/run`,
        {
          commandId: crypto.randomUUID(),
          ...(targetId ? { targetId } : {}),
        },
        "POST",
      ),
    onSuccess: (_result, { host, planId }) => {
      void host.client.invalidateQueries({
        queryKey: automationsQuery.queryKey,
      });
      void host.client.invalidateQueries({
        queryKey: automationRunsFeedQuery.queryKey,
      });
      void host.client.invalidateQueries({
        queryKey: ["automation-runs", planId],
      });
    },
    onError: (error) => toast.error(error.message),
  });

  function updateRunsDoneCache(
    host: HostRuntime,
    ids: readonly string[],
    done: boolean,
  ) {
    const idSet = new Set(ids);
    host.client.setQueriesData<AutomationRun[]>(
      { queryKey: automationRunsFeedQuery.queryKey },
      (cached) =>
        cached?.map((item) =>
          idSet.has(item.id)
            ? {
                ...item,
                done,
                execution: item.execution
                  ? { ...item.execution, done }
                  : undefined,
              }
            : item,
        ),
    );
    void host.client.invalidateQueries({
      queryKey: automationRunsFeedQuery.queryKey,
    });
    void host.client.invalidateQueries({
      queryKey: automationsQuery.queryKey,
    });
    void host.client.invalidateQueries({ queryKey: ["issues"] });
  }

  const setRunDone = useMutation({
    mutationFn: async ({
      host,
      id,
      done,
    }: {
      host: HostRuntime;
      id: string;
      done: boolean;
    }) => {
      const key = runAddress(host.id, id);
      setPendingDoneKeys((old) => (old.includes(key) ? old : [...old, key]));
      try {
        await host.api(`/tasks/automation-runs/${id}`, { done }, "PATCH");
      } finally {
        setPendingDoneKeys((old) => old.filter((item) => item !== key));
      }
    },
    onSuccess: (_result, { host, id, done }) => {
      updateRunsDoneCache(host, [id], done);
      if (done) {
        toast.success(t("automations.runMarkedHandled"), {
          action: {
            label: t("common.undo"),
            onClick: () => setRunDone.mutate({ host, id, done: false }),
          },
        });
      } else {
        toast.success(t("automations.runReopened"));
      }
    },
    onError: (error) => toast.error(error.message),
  });

  const markAllHandled = useMutation({
    mutationFn: async (items: { host: HostRuntime; id: string }[]) => {
      const keys = items.map((item) => runAddress(item.host.id, item.id));
      setPendingDoneKeys((old) => [...new Set([...old, ...keys])]);
      try {
        await Promise.all(
          items.map(({ host, id }) =>
            host.api(`/tasks/automation-runs/${id}`, { done: true }, "PATCH"),
          ),
        );
      } finally {
        const keySet = new Set(keys);
        setPendingDoneKeys((old) => old.filter((item) => !keySet.has(item)));
      }
      return items;
    },
    onSuccess: (items) => {
      const byHost = new Map<HostId, { host: HostRuntime; ids: string[] }>();
      for (const item of items) {
        const existing = byHost.get(item.host.id);
        if (existing) existing.ids.push(item.id);
        else byHost.set(item.host.id, { host: item.host, ids: [item.id] });
      }
      for (const { host, ids } of byHost.values()) {
        updateRunsDoneCache(host, ids, true);
      }
      toast.success(
        t("automations.runsMarkedHandled", { count: items.length }),
        {
          action: {
            label: t("common.undo"),
            onClick: () => {
              void Promise.all(
                items.map(({ host, id }) =>
                  host.api(
                    `/tasks/automation-runs/${id}`,
                    { done: false },
                    "PATCH",
                  ),
                ),
              )
                .then(() => {
                  for (const { host, ids } of byHost.values()) {
                    updateRunsDoneCache(host, ids, false);
                  }
                })
                .catch((error: Error) => toast.error(error.message));
            },
          },
        },
      );
    },
    onError: (error) => {
      for (const host of hostScope.activeHosts) {
        void host.client.invalidateQueries({
          queryKey: automationRunsFeedQuery.queryKey,
        });
      }
      toast.error(error.message);
    },
  });

  // Assemble merged rows & runs across all active scoped hosts.
  const { rows, allFeedItems, plansPending, firstPlansError, runsPending, firstRunsError } =
    useMemo(() => {
      const nextRows: PlanRow[] = [];
      const nextRuns: FeedRunItem[] = [];
      let anyPlansPending = false;
      let anyRunsPending = false;
      let firstPlanErr: { host: HostRuntime; error: Error; refetch: () => Promise<unknown> } | undefined;
      let firstRunErr: { host: HostRuntime; error: Error; refetch: () => Promise<unknown> } | undefined;

      for (const host of hostScope.activeHosts) {
        const entry = dataByHost.get(host.id);
        const overview = registry.overviews.get(host.id)?.data;
        const agents = overview?.agents ?? emptyAgents;
        const chats = overview?.chats ?? emptyChats;
        const requests = overview?.requests ?? emptyRequests;
        if (entry?.plansPending) anyPlansPending = true;
        if (entry?.runsPending) anyRunsPending = true;
        if (entry?.plansError && !firstPlanErr) {
          firstPlanErr = {
            host,
            error: entry.plansError,
            refetch: entry.refetchPlans,
          };
        }
        if (entry?.runsError && !firstRunErr) {
          firstRunErr = {
            host,
            error: entry.runsError,
            refetch: entry.refetchRuns,
          };
        }

        const hostSources: EventSourceOption[] = (
          entry?.eventSources ?? []
        ).map((item) => ({
          ...item,
          label: t(
            "plugins.eventType." + item.pluginId + "/" + item.contribution.id,
            { defaultValue: item.label || item.contribution.name },
          ),
        }));
        const workItemsById = new Map<string, Issue>(
          (entry?.workItems ?? []).map((item) => [item.id, item]),
        );
        const executions = entry?.executions ?? new Map<string, TaskExecution>();
        const workflows = entry?.workflows ?? new Map<string, TaskWorkflow>();
        const hostPlansById = new Map<string, Automation>();

        for (const plan of entry?.plans ?? []) {
          hostPlansById.set(plan.id, plan);
          const chat = chats.find(
            (item) => item.id === (plan.destination.chatId || plan.boundChatId),
          );
          const agent = agents.find(
            (item) => item.id === (plan.destination.agentId || chat?.agentId),
          );
          const source = plan.trigger.source;
          const kind =
            plan.trigger.kind === "schedule"
              ? t("automations.schedule")
              : source
                ? (hostSources.find(
                    ({ pluginId, contribution }) =>
                      pluginId + "/" + contribution.id ===
                      eventSourceKey(source),
                  )?.label ?? source.contributionId)
                : t("automations.webhook");
          const timing = triggerLabel(plan, t);
          const next = nextLabel(plan, t, i18n.language, now);
          nextRows.push({
            key: planAddress(host.id, plan.id),
            host,
            plan,
            agent,
            agents,
            chats,
            requests,
            eventSources: hostSources,
            workItemsById,
            executions,
            workflows,
            kind,
            timing,
            next,
          });
        }

        for (const run of entry?.runs ?? []) {
          nextRuns.push({
            key: runAddress(host.id, run.id),
            planKey: planAddress(host.id, run.automationId),
            host,
            run,
            plan: hostPlansById.get(run.automationId),
            agents,
            chats,
            requests,
            workItemsById,
            executions,
            workflows,
          });
        }
      }

      nextRuns.sort((a, b) => runTimestampMs(b.run) - runTimestampMs(a.run));

      return {
        rows: nextRows,
        allFeedItems: nextRuns,
        plansPending: anyPlansPending && nextRows.length === 0,
        firstPlansError: firstPlanErr,
        runsPending: anyRunsPending && nextRuns.length === 0,
        firstRunsError: firstRunErr,
      };
    }, [hostScope.activeHosts, dataByHost, registry.overviews, t, i18n.language, now]);

  const attentionItems = useMemo(
    () =>
      allFeedItems.filter((item) =>
        runNeedsAttention(
          item.run,
          item.requests,
          item.workItemsById,
          item.workflows,
          item.executions,
        ),
      ),
    [allFeedItems],
  );

  const attentionPlanKeys = useMemo(() => {
    const keys = new Set<string>();
    for (const item of attentionItems) {
      if (item.run.automationId) keys.add(item.planKey);
    }
    for (const row of rows) {
      if (row.plan.error || row.plan.sourceError || row.plan.sourceDisabled) {
        keys.add(row.key);
      }
    }
    return keys;
  }, [attentionItems, rows]);

  const nonSilentItems = useMemo(
    () =>
      allFeedItems.filter(
        (item) => !isSilentOutcome(item.run, item.plan),
      ),
    [allFeedItems],
  );
  const silentRunsCount = allFeedItems.length - nonSilentItems.length;

  const firstRow =
    rows.find(({ plan }) => plan.enabled) ?? rows[0];
  const selectedKey = selectedTarget
    ? planAddress(selectedTarget.hostId, selectedTarget.id)
    : undefined;
  const selectedRow = selectedKey
    ? rows.find((row) => row.key === selectedKey)
    : undefined;

  const term = search.trim().toLocaleLowerCase();
  const metadataRows = rows.filter((row) =>
    [
      row.plan.name,
      hostDisplayName(row.host, t),
      row.agent?.name,
      ...planTargets(row.plan).map(
        (target) => row.agents.find((a) => a.id === target.agentId)?.name,
      ),
      t("automations." + row.plan.trigger.kind),
      row.kind,
      row.timing,
    ]
      .join(" ")
      .toLocaleLowerCase()
      .includes(term),
  );

  function selectPlan(
    hostId: HostId,
    id: string,
    tab: AutomationPlanTab = "runs",
    section?: AutomationConfigSection,
  ) {
    setScopeFilter("all");
    setPlanTab(tab);
    setTabSwitchCount(0);
    setConfigJump(section ? { section, seq: Date.now() } : undefined);
    setSelectedRunKey(undefined);
    onSelect({ hostId, id });
    if (compact) setSidebar(false);
  }

  function switchPlanTab(
    nextTab: AutomationPlanTab,
    section?: AutomationConfigSection,
  ) {
    if (nextTab !== planTab) {
      setPlanTab(nextTab);
      setTabSwitchCount((n) => n + 1);
    }
    if (section) {
      setConfigJump((prev) => ({ section, seq: (prev?.seq ?? 0) + 1 }));
    } else if (nextTab === "runs") {
      setConfigJump(undefined);
    }
  }

  function selectWorkbench(nextView: WorkbenchView) {
    setView(nextView);
    setSelectedRunKey(undefined);
    onSelect(undefined);
    if (compact) setSidebar(false);
  }

  const matchedPlanKeys = new Set(metadataRows.map((row) => row.key));
  function matchesOutput(item: FeedRunItem) {
    return (
      !term ||
      matchedPlanKeys.has(item.planKey) ||
      [
        item.run.name,
        hostDisplayName(item.host, t),
        item.run.summary,
        item.run.error,
        item.run.scopePath,
        resolveRunAgent(item.run, item.plan, item.agents, item.chats)?.name,
        ...(item.run.reportItems ?? []),
        ...(item.run.pullRequests ?? []).map(
          (pr) =>
            `${pr.repository}#${pr.number} PR #${pr.number} ${pr.label ?? ""}`,
        ),
        ...(item.run.workItemIds ?? []).map(
          (id) => item.workItemsById.get(id)?.title,
        ),
      ].some((value) => value?.toLocaleLowerCase().includes(term))
    );
  }

  const searchedFeedItems = term
    ? allFeedItems.filter(matchesOutput)
    : allFeedItems;

  const workbenchFeedItems = useMemo(() => {
    if (view === "attention") return attentionItems;
    if (view === "inbox") {
      return showSilentInInbox ? allFeedItems : nonSilentItems;
    }
    return [];
  }, [view, attentionItems, showSilentInInbox, allFeedItems, nonSilentItems]);

  const visibleWorkbenchItems = term
    ? workbenchFeedItems.filter(matchesOutput)
    : workbenchFeedItems;

  const dismissibleAttentionItems = useMemo(
    () =>
      !selectedRow && view === "attention"
        ? visibleWorkbenchItems.filter((item) =>
            isAutomationRunDismissible(item.run, item.workflows),
          )
        : [],
    [selectedRow, view, visibleWorkbenchItems],
  );

  const outputPlanKeys = new Set(
    [...searchedFeedItems, ...visibleWorkbenchItems].map(
      (item) => item.planKey,
    ),
  );
  const shownRows = term
    ? rows.filter(
        (row) => matchedPlanKeys.has(row.key) || outputPlanKeys.has(row.key),
      )
    : rows;

  const standingRows = shownRows.filter(({ plan }) => !plan.sessionBound);
  const watchRows = shownRows.filter(({ plan }) => Boolean(plan.sessionBound));
  const includeWatches =
    showSessionWatches || Boolean(term) || Boolean(selectedRow?.plan.sessionBound);

  const activeWorkbenchRun = useMemo(() => {
    if (readerClosed || visibleWorkbenchItems.length === 0) return undefined;
    if (selectedRunKey) {
      const exact = visibleWorkbenchItems.find(
        (item) => item.key === selectedRunKey,
      );
      if (exact) return exact;
    }
    return narrowStage ? undefined : visibleWorkbenchItems[0];
  }, [readerClosed, visibleWorkbenchItems, selectedRunKey, narrowStage]);

  const groupedWorkbenchRuns = useMemo(() => {
    if (selectedRow || view === "monitor") return [];
    const groups: { label: string; items: FeedRunItem[] }[] = [];
    const byLabel = new Map<string, FeedRunItem[]>();
    for (const item of visibleWorkbenchItems) {
      const ts = item.run.plannedAt
        ? new Date(item.run.plannedAt * 1000).toISOString()
        : item.run.createdAt;
      const label = dayGroupLabel(ts, i18n.language);
      let list = byLabel.get(label);
      if (!list) {
        list = [];
        byLabel.set(label, list);
        groups.push({ label, items: list });
      }
      list.push(item);
    }
    return groups;
  }, [selectedRow, view, visibleWorkbenchItems, i18n.language]);

  function openRunItem(key: string) {
    setSelectedRunKey(key);
    setReaderClosed(false);
  }

  function renderRunCardItem(
    item: FeedRunItem,
    isSelected: boolean,
    onSelectRun: () => void,
    showBadge: boolean,
  ) {
    const agent = resolveRunAgent(item.run, item.plan, item.agents, item.chats);
    const runPendingRequests = item.run.execution?.runId
      ? item.requests.filter((req) => req.runId === item.run.execution?.runId)
      : [];
    const runWorkItems = (item.run.workItemIds ?? [])
      .map((id) => item.workItemsById.get(id))
      .filter((wi): wi is Issue => !!wi);
    return (
      <HostProvider key={item.key} host={item.host}>
        <AutomationRunCard
          run={item.run}
          plan={item.plan}
          agent={agent}
          hostBadge={showBadge ? <HostBadge host={item.host} /> : undefined}
          selected={isSelected}
          pendingRequests={runPendingRequests}
          workItems={runWorkItems}
          workflows={item.workflows}
          executions={item.executions}
          donePending={pendingDoneKeys.includes(item.key)}
          onSelect={onSelectRun}
          onEditRule={
            item.plan
              ? () => {
                  if (selectedKey !== item.planKey) {
                    selectPlan(item.host.id, item.plan!.id, "config", "prompt");
                  } else {
                    switchPlanTab("config", "prompt");
                  }
                  setSelectedRunKey(item.key);
                }
              : undefined
          }
          onSetDone={(done) =>
            setRunDone.mutate({ host: item.host, id: item.run.id, done })
          }
          onOpenChat={(exec, title) => onOpenChat(item.host.id, exec, title)}
          onDispatchWorkItem={(target, trigger) =>
            openDispatch(item.host, item.agents, target, trigger)
          }
        />
      </HostProvider>
    );
  }

  const monitorRuns = useMemo<MonitorRunItem[]>(
    () =>
      searchedFeedItems.map((item) => ({
        hostId: item.host.id,
        planKey: item.planKey,
        run: item.run,
      })),
    [searchedFeedItems],
  );

  const createHost =
    (createHostId
      ? creatableHosts.find((host) => host.id === createHostId)
      : undefined) ?? creatableHosts[0];
  const createHostOverview = createHost
    ? registry.overviews.get(createHost.id)?.data
    : undefined;
  const createHostData = createHost ? dataByHost.get(createHost.id) : undefined;
  const createHostEventSources: EventSourceOption[] = useMemo(
    () =>
      (createHostData?.eventSources ?? []).map((item) => ({
        ...item,
        label: t(
          "plugins.eventType." + item.pluginId + "/" + item.contribution.id,
          { defaultValue: item.label || item.contribution.name },
        ),
      })),
    [createHostData?.eventSources, t],
  );

  if (!eligibleHosts.length) {
    return (
      <section
        className="workspace-frame automations-page items-center justify-center"
        aria-label={t("nav.automations")}
      >
        <Empty>
          <EmptyMedia variant="icon">
            <InfinityIcon />
          </EmptyMedia>
          <EmptyTitle>{t("nav.automations")}</EmptyTitle>
          <EmptyDescription>
            {t("hub.devices.noAutomationsAccess")}
          </EmptyDescription>
        </Empty>
      </section>
    );
  }

  return (
    <section
      className="workspace-frame automations-page"
      data-sidebar={sidebar}
      aria-label={t("nav.automations")}
    >
      <MultiHostAutomationBridges
        hosts={hostScope.activeHosts}
        store={store}
        enabled
      />
      <SecondarySidebar
        id="automation-sidebar"
        open={sidebar}
        onOpenChange={setSidebar}
        label={t(sidebar ? "nav.hideMenu" : "nav.showMenu")}
      >
        <header className="sidebar-heading">
          <h1>{t("nav.automations")}</h1>
          {creatableHosts.length > 0 && (
            <Button
              variant="ghost"
              size="icon-sm"
              aria-label={t("automations.create")}
              title={t("automations.create")}
              onClick={openCreateDialog}
            >
              <Plus />
            </Button>
          )}
        </header>
        <div className="automation-search">
          <InputGroup className="sidebar-search-control">
            <InputGroupAddon>
              <Search aria-hidden="true" />
            </InputGroupAddon>
            <InputGroupInput
              type="search"
              value={search}
              aria-label={t("automations.search")}
              placeholder={t("automations.search")}
              onChange={(event) => setSearch(event.target.value)}
            />
          </InputGroup>
        </div>
        {hostScope.hasMultipleHosts && (
          <HostScopeFilterControl
            scope={hostScope}
            className="px-(--sidebar-gutter) pb-2"
          />
        )}
        <nav className="automation-nav" aria-label={t("automations.plans")}>
          <div className="automation-workbench-nav">
            <Button
              variant="ghost"
              className="sidebar-nav-item automation-wb-item"
              aria-current={
                !selectedTarget && view === "inbox" ? "page" : undefined
              }
              onClick={() => selectWorkbench("inbox")}
            >
              <Inbox className="automation-wb-icon" aria-hidden="true" />
              <span className="min-w-0 flex-1 truncate">
                {t("automations.inbox")}
              </span>
              <span className="automation-nav-badge tabular-nums">
                {nonSilentItems.length}
              </span>
            </Button>
            <Button
              variant="ghost"
              className="sidebar-nav-item automation-wb-item"
              aria-current={
                !selectedTarget && view === "attention" ? "page" : undefined
              }
              onClick={() => selectWorkbench("attention")}
            >
              <Bell
                className="automation-wb-icon automation-wb-bell"
                aria-hidden="true"
              />
              <span className="min-w-0 flex-1 truncate">
                {t("automations.attention")}
              </span>
              {attentionItems.length > 0 && (
                <span
                  className="automation-nav-badge tabular-nums"
                  data-tone="attention"
                >
                  {attentionItems.length}
                </span>
              )}
            </Button>
            <Button
              variant="ghost"
              className="sidebar-nav-item automation-wb-item"
              aria-current={
                !selectedTarget && view === "monitor" ? "page" : undefined
              }
              onClick={() => selectWorkbench("monitor")}
            >
              <Activity className="automation-wb-icon" aria-hidden="true" />
              <span className="min-w-0 flex-1 truncate">
                {t("automations.monitor")}
              </span>
              <span className="automation-nav-badge tabular-nums">
                {rows.length}
              </span>
            </Button>
          </div>

          {plansPending ? (
            <div className="grid gap-3 px-2 py-3" aria-hidden="true">
              <Skeleton className="h-4 w-20" />
              <Skeleton className="h-8 w-full" />
              <Skeleton className="h-8 w-3/4" />
            </div>
          ) : (
            <>
              {(["deliveryGroup", "silentGroup", "paused"] as const).map(
                (groupKey) => {
                  const group = standingRows.filter(
                    ({ plan }) =>
                      groupKey ===
                      (!plan.enabled
                        ? "paused"
                        : notifyPolicyOf(plan) === "silent"
                          ? "silentGroup"
                          : "deliveryGroup"),
                  );
                  if (!group.length) return null;
                  const label = t(`automations.${groupKey}`);
                  return (
                    <section className="automation-nav-group" key={groupKey}>
                      <h2>
                        <span>{label}</span>
                        <span className="tabular-nums">{group.length}</span>
                      </h2>
                      <ul aria-label={label}>
                        {group.map((row) => {
                          const targets = planTargets(row.plan);
                          const ownerLabel =
                            targets.length > 1
                              ? t("automations.targetCount", {
                                  count: targets.length,
                                })
                              : (row.agent?.name ?? row.kind);
                          const when =
                            row.plan.trigger.kind === "schedule"
                              ? row.timing
                              : row.kind;
                          const devicePrefix = showHostBadge
                            ? `${hostDisplayName(row.host, t)} · `
                            : "";
                          const offlineSuffix =
                            row.host.isRemote && !row.host.capabilities.online
                              ? ` · ${t("hub.device.status.offline")}`
                              : "";
                          const sub = `${devicePrefix}${ownerLabel} · ${when}${offlineSuffix}`;
                          return (
                            <AutomationNavItem
                              key={row.key}
                              plan={row.plan}
                              subtitle={sub}
                              selected={selectedRow?.key === row.key}
                              hasAttention={attentionPlanKeys.has(row.key)}
                              onSelect={() =>
                                selectPlan(row.host.id, row.plan.id, "runs")
                              }
                            />
                          );
                        })}
                      </ul>
                    </section>
                  );
                },
              )}
              {watchRows.length > 0 && (
                <section className="automation-nav-group">
                  <button
                    type="button"
                    className="flex w-full items-center justify-between px-2 py-1 text-[11px] font-medium text-muted-foreground hover:text-foreground"
                    aria-expanded={includeWatches}
                    onClick={() => setShowSessionWatches((prev) => !prev)}
                  >
                    <span>{t("automations.sessionWatches")}</span>
                    <span className="tabular-nums">{watchRows.length}</span>
                  </button>
                  {includeWatches && (
                    <ul aria-label={t("automations.sessionWatches")}>
                      {watchRows.map((row) => {
                        const devicePrefix = showHostBadge
                          ? `${hostDisplayName(row.host, t)} · `
                          : "";
                        const sub = `${devicePrefix}${row.agent?.name ?? row.kind} · ${row.timing}`;
                        return (
                          <AutomationNavItem
                            key={row.key}
                            plan={row.plan}
                            subtitle={sub}
                            selected={selectedRow?.key === row.key}
                            hasAttention={attentionPlanKeys.has(row.key)}
                            onSelect={() =>
                              selectPlan(row.host.id, row.plan.id, "runs")
                            }
                          />
                        );
                      })}
                    </ul>
                  )}
                </section>
              )}
            </>
          )}
          {term && !plansPending && !shownRows.length && (
            <p className="automation-no-matches">{t("tasks.noMatches")}</p>
          )}
        </nav>
      </SecondarySidebar>

      <main
        ref={stage}
        className="automation-content"
        inert={compact && sidebar}
      >
        {hostScope.activeHosts.length === 0 ? (
          <Empty>
            <EmptyMedia variant="icon">
              <InfinityIcon />
            </EmptyMedia>
            <EmptyTitle>{t("agents.noDevicesSelected")}</EmptyTitle>
            <Button variant="outline" size="sm" onClick={hostScope.selectAll}>
              {t("hub.devices.showAll")}
            </Button>
          </Empty>
        ) : plansPending ? (
          <Loading />
        ) : firstPlansError && rows.length === 0 ? (
          <ErrorNotice
            error={firstPlansError.error}
            retry={() => void firstPlansError.refetch()}
          />
        ) : selectedTarget && !selectedRow ? (
          <Empty>
            <EmptyMedia variant="icon">
              <InfinityIcon />
            </EmptyMedia>
            <EmptyTitle>{t("automations.unavailable")}</EmptyTitle>
            {firstRow ? (
              <Button
                variant="outline"
                size="sm"
                onClick={() => selectPlan(firstRow.host.id, firstRow.plan.id)}
              >
                {t("automations.otherPlans")}
              </Button>
            ) : (
              creatableHosts.length > 0 && (
                <Button variant="outline" size="sm" onClick={openCreateDialog}>
                  <Plus data-icon="inline-start" />
                  {t("automations.create")}
                </Button>
              )
            )}
          </Empty>
        ) : selectedRow ? (
          <HostProvider key={selectedRow.key} host={selectedRow.host}>
            <SelectedPlanView
              row={selectedRow}
              fallbackRuns={allFeedItems
                .filter((item) => item.planKey === selectedRow.key)
                .map((item) => item.run)}
              showHostBadge={hostScope.hasMultipleHosts}
              term={term}
              narrowStage={narrowStage}
              scopeFilter={scopeFilter}
              onScopeFilterChange={setScopeFilter}
              planTab={planTab}
              tabSwitchCount={tabSwitchCount}
              configJump={configJump}
              selectedRunKey={selectedRunKey}
              readerClosed={readerClosed}
              pendingDoneKeys={pendingDoneKeys}
              busy={runNow.isPending}
              onTabChange={switchPlanTab}
              onSelectRun={openRunItem}
              onCloseReader={() => setReaderClosed(true)}
              onSetRunDone={(id, done) =>
                setRunDone.mutate({ host: selectedRow.host, id, done })
              }
              onRunNow={(targetId) => {
                runNow.mutate({
                  host: selectedRow.host,
                  planId: selectedRow.plan.id,
                  targetId,
                });
                if (planTab !== "runs") switchPlanTab("runs");
              }}
              onArchived={() => {
                selectedRow.host.client.setQueryData<Automation[]>(
                  automationsQuery.queryKey,
                  (cached) =>
                    cached?.filter(({ id }) => id !== selectedRow.plan.id),
                );
                void selectedRow.host.client.invalidateQueries({
                  queryKey: automationRunsFeedQuery.queryKey,
                });
                onSelect(undefined);
              }}
              onOpenChat={(exec, title) =>
                onOpenChat(selectedRow.host.id, exec, title)
              }
              onOpenFile={(...args) => onOpenFile(selectedRow.host.id, ...args)}
              onOpenRun={(...args) => onOpenRun(selectedRow.host.id, ...args)}
              onOpenAgent={(id) => onOpenAgent(selectedRow.host.id, id)}
              onForward={(msg) => onForward(selectedRow.host.id, msg)}
              onDispatchWorkItem={(target, trigger) =>
                openDispatch(selectedRow.host, selectedRow.agents, target, trigger)
              }
            />
          </HostProvider>
        ) : rows.length === 0 ? (
          <Empty>
            <EmptyMedia variant="icon">
              <InfinityIcon />
            </EmptyMedia>
            <EmptyTitle>{t("automations.empty")}</EmptyTitle>
            {creatableHosts.length > 0 && (
              <Button variant="outline" size="sm" onClick={openCreateDialog}>
                <Plus data-icon="inline-start" />
                {t("automations.create")}
              </Button>
            )}
          </Empty>
        ) : view === "monitor" ? (
          <AutomationMonitor
            rows={shownRows}
            allRuns={monitorRuns}
            attentionPlanKeys={attentionPlanKeys}
            showHostBadge={showHostBadge}
            canCreate={creatableHosts.length > 0}
            onOpenPlan={(hostId, id) => selectPlan(hostId, id, "runs")}
            onOpenRun={(hostId, planId, runId) => {
              setScopeFilter("all");
              setPlanTab("runs");
              setTabSwitchCount(0);
              setConfigJump(undefined);
              setSelectedRunKey(runAddress(hostId, runId));
              setReaderClosed(false);
              onSelect({ hostId, id: planId });
            }}
            onRunNow={(host, planId) => runNow.mutate({ host, planId })}
            onCreate={openCreateDialog}
          />
        ) : (
          <div className="automation-feed-stage">
            <header className="automation-stage-header">
              <div className="automation-stage-title min-w-0">
                {view === "attention" ? (
                  <Bell
                    className="size-4 shrink-0 text-muted-foreground"
                    aria-hidden="true"
                  />
                ) : (
                  <Inbox
                    className="size-4 shrink-0 text-muted-foreground"
                    aria-hidden="true"
                  />
                )}
                <h2 className="truncate">
                  {t(
                    view === "attention"
                      ? "automations.attention"
                      : "automations.inbox",
                  )}
                </h2>
                <span className="automation-stage-sub truncate">
                  {t(
                    view === "attention"
                      ? "automations.attentionHint"
                      : "automations.inboxHint",
                  )}
                </span>
              </div>
              <div className="automation-stage-actions">
                {view === "attention" &&
                  dismissibleAttentionItems.length > 1 && (
                    <Button
                      size="xs"
                      variant="ghost"
                      disabled={markAllHandled.isPending}
                      onClick={() =>
                        markAllHandled.mutate(
                          dismissibleAttentionItems.map((item) => ({
                            host: item.host,
                            id: item.run.id,
                          })),
                        )
                      }
                    >
                      <CheckCheck data-icon="inline-start" />
                      {dismissibleAttentionItems.length ===
                      visibleWorkbenchItems.length
                        ? t("automations.markAllHandled")
                        : t("automations.markFailedHandled", {
                            count: dismissibleAttentionItems.length,
                          })}
                    </Button>
                  )}
                {view === "inbox" && silentRunsCount > 0 && (
                  <Button
                    size="xs"
                    variant="ghost"
                    aria-pressed={showSilentInInbox}
                    onClick={() => setShowSilentInInbox((old) => !old)}
                  >
                    <BellOff data-icon="inline-start" />
                    {showSilentInInbox
                      ? t("automations.hideSilent")
                      : t("automations.showSilentCount", {
                          count: silentRunsCount,
                        })}
                  </Button>
                )}
              </div>
            </header>

            <div className="automation-workbench">
              <div
                className="automation-feed-pane"
                inert={narrowStage && !!activeWorkbenchRun}
              >
                {runsPending && !allFeedItems.length ? (
                  <Loading />
                ) : firstRunsError && !allFeedItems.length ? (
                  <ErrorNotice
                    error={firstRunsError.error}
                    retry={() => void firstRunsError.refetch()}
                  />
                ) : !visibleWorkbenchItems.length && term ? (
                  <Empty className="automation-feed-empty">
                    <EmptyTitle>{t("tasks.noMatches")}</EmptyTitle>
                    <Button
                      variant="outline"
                      size="sm"
                      onClick={() => setSearch("")}
                    >
                      {t("automations.clearSearch")}
                    </Button>
                  </Empty>
                ) : visibleWorkbenchItems.length === 0 ? (
                  <Empty className="automation-feed-empty">
                    <EmptyMedia variant="icon">
                      {view === "attention" ? <Bell /> : <Inbox />}
                    </EmptyMedia>
                    <EmptyTitle>
                      {t(
                        view === "attention"
                          ? "automations.attentionEmpty"
                          : "automations.inboxEmpty",
                      )}
                    </EmptyTitle>
                    {view === "inbox" && silentRunsCount > 0 && (
                      <EmptyDescription>
                        {t("automations.kpiSilentSub", {
                          count: silentRunsCount,
                        })}
                      </EmptyDescription>
                    )}
                    <div className="flex items-center gap-2">
                      {view === "inbox" && silentRunsCount > 0 && (
                        <Button
                          variant="outline"
                          size="sm"
                          onClick={() => setShowSilentInInbox(true)}
                        >
                          <BellOff data-icon="inline-start" />
                          {t("automations.showSilentCount", {
                            count: silentRunsCount,
                          })}
                        </Button>
                      )}
                      <Button
                        variant="outline"
                        size="sm"
                        onClick={() => selectWorkbench("monitor")}
                      >
                        <Activity data-icon="inline-start" />
                        {t("automations.monitor")}
                      </Button>
                    </div>
                  </Empty>
                ) : (
                  <div className="automation-feed-inner">
                    {groupedWorkbenchRuns.map((group) => (
                      <div key={group.label} className="automation-day-group">
                        {group.label && (
                          <div className="automation-day-label">
                            {t("automations.dayRuns", {
                              day: group.label,
                              count: group.items.length,
                            })}
                          </div>
                        )}
                        {group.items.map((item) =>
                          renderRunCardItem(
                            item,
                            activeWorkbenchRun?.key === item.key,
                            () => openRunItem(item.key),
                            showHostBadge,
                          ),
                        )}
                      </div>
                    ))}
                  </div>
                )}
              </div>

              {activeWorkbenchRun && (
                <HostProvider
                  key={activeWorkbenchRun.key}
                  host={activeWorkbenchRun.host}
                >
                  <AutomationRunReader
                    key={activeWorkbenchRun.key}
                    run={activeWorkbenchRun.run}
                    plan={activeWorkbenchRun.plan}
                    agent={resolveRunAgent(
                      activeWorkbenchRun.run,
                      activeWorkbenchRun.plan,
                      activeWorkbenchRun.agents,
                      activeWorkbenchRun.chats,
                    )}
                    hostBadge={
                      showHostBadge ? (
                        <HostBadge host={activeWorkbenchRun.host} />
                      ) : undefined
                    }
                    agents={activeWorkbenchRun.agents}
                    requests={activeWorkbenchRun.requests}
                    workItems={(activeWorkbenchRun.run.workItemIds ?? [])
                      .map((id) => activeWorkbenchRun.workItemsById.get(id))
                      .filter((wi): wi is Issue => !!wi)}
                    workflows={activeWorkbenchRun.workflows}
                    executions={activeWorkbenchRun.executions}
                    donePending={pendingDoneKeys.includes(
                      activeWorkbenchRun.key,
                    )}
                    onClose={() => setReaderClosed(true)}
                    onSetDone={(done) =>
                      setRunDone.mutate({
                        host: activeWorkbenchRun.host,
                        id: activeWorkbenchRun.run.id,
                        done,
                      })
                    }
                    onOpenChat={(exec, title) =>
                      onOpenChat(activeWorkbenchRun.host.id, exec, title)
                    }
                    onOpenFile={(...args) =>
                      onOpenFile(activeWorkbenchRun.host.id, ...args)
                    }
                    onOpenRun={(...args) =>
                      onOpenRun(activeWorkbenchRun.host.id, ...args)
                    }
                    onOpenAgent={(id) =>
                      onOpenAgent(activeWorkbenchRun.host.id, id)
                    }
                    onForward={(msg) =>
                      onForward(activeWorkbenchRun.host.id, msg)
                    }
                    onDispatchWorkItem={(target, trigger) =>
                      openDispatch(
                        activeWorkbenchRun.host,
                        activeWorkbenchRun.agents,
                        target,
                        trigger,
                      )
                    }
                  />
                </HostProvider>
              )}
            </div>
          </div>
        )}
      </main>

      {creating && createHost && (
        <HostProvider key={createHost.id} host={createHost}>
          <AutomationEditor
            key={createHost.id}
            agents={(createHostOverview?.agents ?? emptyAgents).filter(
              (agent) => !agent.archived,
            )}
            defaultAgentId={
              createHost.id === defaultHostId ? defaultAgentId : undefined
            }
            chats={(createHostOverview?.chats ?? emptyChats).filter(
              (chat) => !chat.channel,
            )}
            eventSources={createHostEventSources}
            hostPicker={
              creatableHosts.length > 1 ? (
                <FormRow
                  id="automation-target-host"
                  label={t("hub.devices.targetDevice")}
                >
                  <Select
                    value={createHost.id}
                    onValueChange={(value) => setCreateHostId(value as HostId)}
                  >
                    <SelectTrigger id="automation-target-host">
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent position="popper">
                      {creatableHosts.map((host) => (
                        <SelectItem key={host.id} value={host.id}>
                          <span className="inline-flex items-center gap-1.5">
                            <HostIcon host={host} className="size-3.5" />
                            <span>{hostDisplayName(host, t)}</span>
                          </span>
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                </FormRow>
              ) : undefined
            }
            onClose={() => setCreating(false)}
            onSaved={(plan) => {
              createHost.client.setQueryData<Automation[]>(
                automationsQuery.queryKey,
                (cached) =>
                  cached?.some(({ id }) => id === plan.id)
                    ? cached.map((item) =>
                        item.id === plan.id ? { ...item, ...plan } : item,
                      )
                    : [plan, ...(cached ?? [])],
              );
              void createHost.client.invalidateQueries({
                queryKey: automationsQuery.queryKey,
              });
              setSearch("");
              selectPlan(createHost.id, plan.id, "runs");
              setCreating(false);
            }}
          />
        </HostProvider>
      )}

      {dispatchState && (
        <HostProvider host={dispatchState.host}>
          <AutomationHostDispatchDialog
            target={dispatchState.target}
            agents={dispatchState.agents}
            triggerRef={dispatchTrigger}
            onClose={() => setDispatchState(undefined)}
          />
        </HostProvider>
      )}
    </section>
  );
}

function AutomationHostDispatchDialog({
  target,
  agents,
  triggerRef,
  onClose,
}: {
  target: AutomationDispatchTarget;
  agents: Agent[];
  triggerRef: React.RefObject<HTMLButtonElement | null>;
  onClose: () => void;
}) {
  const host = useHost();
  const dispatch = useTaskDispatch();
  return (
    <TaskDispatchPanel
      key={
        "originRunId" in target ? target.originRunId + target.body : target.id
      }
      task={target}
      agents={agents.filter((agent) => !agent.archived)}
      dialog={{
        onCloseAutoFocus: (event) => {
          event.preventDefault();
          triggerRef.current?.focus({ preventScroll: true });
          triggerRef.current = null;
        },
      }}
      onCancel={onClose}
      onDispatch={async (options) => {
        if ("originRunId" in target) {
          const item = await createFindingWorkItem(target, host);
          await dispatch({ id: item.id, record: "workItem" }, options);
        } else {
          await dispatch(target, options);
        }
        onClose();
      }}
    />
  );
}

function SelectedPlanView({
  row,
  fallbackRuns,
  showHostBadge,
  term,
  narrowStage,
  scopeFilter,
  onScopeFilterChange,
  planTab,
  tabSwitchCount,
  configJump,
  selectedRunKey,
  readerClosed,
  pendingDoneKeys,
  busy,
  onTabChange,
  onSelectRun,
  onCloseReader,
  onSetRunDone,
  onRunNow,
  onArchived,
  onOpenChat,
  onOpenFile,
  onOpenRun,
  onOpenAgent,
  onForward,
  onDispatchWorkItem,
}: {
  row: PlanRow;
  fallbackRuns: AutomationRun[];
  showHostBadge: boolean;
  term: string;
  narrowStage: boolean;
  scopeFilter: string;
  onScopeFilterChange: (next: string) => void;
  planTab: AutomationPlanTab;
  tabSwitchCount: number;
  configJump?: { section: AutomationConfigSection; seq: number };
  selectedRunKey?: string;
  readerClosed: boolean;
  pendingDoneKeys: readonly string[];
  busy: boolean;
  onTabChange: (
    nextTab: AutomationPlanTab,
    section?: AutomationConfigSection,
  ) => void;
  onSelectRun: (runKey: string) => void;
  onCloseReader: () => void;
  onSetRunDone: (id: string, done: boolean) => void;
  onRunNow: (targetId?: string) => void;
  onArchived: () => void;
  onOpenChat: (run: TaskExecution, title: string) => void;
  onOpenFile: OpenChatFile;
  onOpenRun: OpenRun;
  onOpenAgent: (id: string) => void;
  onForward: (message: MessageQuote) => void;
  onDispatchWorkItem: (
    target: AutomationDispatchTarget,
    trigger: HTMLButtonElement,
  ) => void;
}) {
  const { t, i18n } = useTranslation();
  const { host, plan, agents, chats, requests, workItemsById, executions, workflows } =
    row;
  const online = !host.isRemote || host.capabilities.online;
  const planHistory = useQuery({
    ...automationHistoryQuery(plan.id),
    enabled: online,
    refetchOnWindowFocus: true,
    refetchInterval: (query) => {
      const items = query.state.data;
      if (items?.some((run) => run.status === "queued" || active(run.status))) {
        return 2000;
      }
      return false;
    },
  });

  const selectedPlanTargets = useMemo(() => planTargets(plan), [plan]);
  const rawPlanRuns = planHistory.data ?? fallbackRuns;
  const scopedRuns = useMemo(() => {
    if (scopeFilter === "all" || selectedPlanTargets.length <= 1)
      return rawPlanRuns;
    return rawPlanRuns.filter((run) => {
      if (run.targetId) return run.targetId === scopeFilter;
      const target = selectedPlanTargets.find(
        (item) => (item.id || item.agentId) === scopeFilter,
      );
      return target ? run.agentId === target.agentId : false;
    });
  }, [rawPlanRuns, scopeFilter, selectedPlanTargets]);

  const visibleRuns = useMemo(() => {
    if (!term) return scopedRuns;
    return scopedRuns.filter((run) =>
      [
        run.name,
        run.summary,
        run.error,
        run.scopePath,
        resolveRunAgent(run, plan, agents, chats)?.name,
        ...(run.reportItems ?? []),
        ...(run.pullRequests ?? []).map(
          (pr) =>
            `${pr.repository}#${pr.number} PR #${pr.number} ${pr.label ?? ""}`,
        ),
        ...(run.workItemIds ?? []).map((id) => workItemsById.get(id)?.title),
      ].some((value) => value?.toLocaleLowerCase().includes(term)),
    );
  }, [scopedRuns, term, plan, agents, chats, workItemsById]);

  const activeRun = useMemo(() => {
    if (readerClosed || visibleRuns.length === 0) return undefined;
    if (selectedRunKey) {
      const exact = visibleRuns.find(
        (run) => runAddress(host.id, run.id) === selectedRunKey,
      );
      if (exact) return exact;
    }
    return narrowStage ? undefined : visibleRuns[0];
  }, [readerClosed, visibleRuns, selectedRunKey, host.id, narrowStage]);

  const groupedVisibleRuns = useMemo(() => {
    const groups: { label: string; runs: AutomationRun[] }[] = [];
    const byLabel = new Map<string, AutomationRun[]>();
    for (const run of visibleRuns) {
      const ts = run.plannedAt
        ? new Date(run.plannedAt * 1000).toISOString()
        : run.createdAt;
      const label = dayGroupLabel(ts, i18n.language);
      let list = byLabel.get(label);
      if (!list) {
        list = [];
        byLabel.set(label, list);
        groups.push({ label, runs: list });
      }
      list.push(run);
    }
    return groups;
  }, [visibleRuns, i18n.language]);

  return (
    <AutomationPlanArticle
      key={row.key}
      plan={plan}
      agents={agents}
      chats={chats}
      eventSources={row.eventSources}
      kind={row.kind}
      timing={row.timing}
      next={row.next}
      showHostBadge={showHostBadge}
      tab={planTab}
      tabSwitchCount={tabSwitchCount}
      configJump={configJump}
      runCount={rawPlanRuns.length}
      busy={busy}
      onTabChange={(nextTab) => onTabChange(nextTab)}
      onOpenSection={(section) => onTabChange("config", section)}
      onRunNow={onRunNow}
      onArchived={onArchived}
    >
      {selectedPlanTargets.length > 1 && (
        <div className="automation-scope-bar">
          <span className="automation-scope-label">
            {t("automations.scopeFilterLabel")}
          </span>
          <button
            type="button"
            className="automation-scope-chip"
            aria-pressed={scopeFilter === "all"}
            onClick={() => onScopeFilterChange("all")}
          >
            {t("automations.allScopes")}
            <span className="tabular-nums">({rawPlanRuns.length})</span>
          </button>
          {selectedPlanTargets.map((target) => {
            const key = target.id || target.agentId;
            const targetAgent = agents.find((a) => a.id === target.agentId);
            const dir = targetAgent ? primaryDirectory(targetAgent.profile) : "";
            return (
              <button
                key={key}
                type="button"
                className="automation-scope-chip"
                title={dir || targetAgent?.name}
                aria-pressed={scopeFilter === key}
                onClick={() => onScopeFilterChange(key)}
              >
                {targetAgent && <AgentAvatar agent={targetAgent} size="xs" />}
                <span className="truncate">
                  {targetAgent?.name ?? t("tasks.unassigned")}
                </span>
              </button>
            );
          })}
        </div>
      )}

      <div className="automation-workbench">
        <section
          className="automation-feed-pane"
          inert={narrowStage && !!activeRun}
          aria-label={t("automations.history")}
        >
          {planHistory.isPending && !rawPlanRuns.length ? (
            <Loading />
          ) : planHistory.error && !rawPlanRuns.length ? (
            <ErrorNotice
              error={planHistory.error}
              retry={() => void planHistory.refetch()}
            />
          ) : visibleRuns.length === 0 ? (
            <div className="automation-feed-inner">
              <div className="automation-no-runs">
                <Sparkles aria-hidden="true" />
                <span>{t(term ? "tasks.noMatches" : "automations.noRuns")}</span>
              </div>
            </div>
          ) : (
            <div className="automation-feed-inner">
              {groupedVisibleRuns.map((group) => (
                <div key={group.label} className="automation-day-group">
                  {group.label && (
                    <div className="automation-day-label">
                      {t("automations.dayRuns", {
                        day: group.label,
                        count: group.runs.length,
                      })}
                    </div>
                  )}
                  {group.runs.map((run) => {
                    const key = runAddress(host.id, run.id);
                    const agent = resolveRunAgent(run, plan, agents, chats);
                    const runPendingRequests = run.execution?.runId
                      ? requests.filter(
                          (req) => req.runId === run.execution?.runId,
                        )
                      : [];
                    const runWorkItems = (run.workItemIds ?? [])
                      .map((id) => workItemsById.get(id))
                      .filter((wi): wi is Issue => !!wi);
                    return (
                      <AutomationRunCard
                        key={key}
                        run={run}
                        plan={plan}
                        agent={agent}
                        selected={activeRun?.id === run.id}
                        pendingRequests={runPendingRequests}
                        workItems={runWorkItems}
                        workflows={workflows}
                        executions={executions}
                        donePending={pendingDoneKeys.includes(key)}
                        onSelect={() => onSelectRun(key)}
                        onEditRule={() => {
                          onTabChange("config", "prompt");
                          onSelectRun(key);
                        }}
                        onSetDone={(done) => onSetRunDone(run.id, done)}
                        onOpenChat={onOpenChat}
                        onDispatchWorkItem={onDispatchWorkItem}
                      />
                    );
                  })}
                </div>
              ))}
            </div>
          )}
        </section>

        {activeRun && (
          <AutomationRunReader
            key={runAddress(host.id, activeRun.id)}
            run={activeRun}
            plan={plan}
            agent={resolveRunAgent(activeRun, plan, agents, chats)}
            agents={agents}
            requests={requests}
            workItems={(activeRun.workItemIds ?? [])
              .map((id) => workItemsById.get(id))
              .filter((wi): wi is Issue => !!wi)}
            workflows={workflows}
            executions={executions}
            donePending={pendingDoneKeys.includes(
              runAddress(host.id, activeRun.id),
            )}
            onClose={onCloseReader}
            onSetDone={(done) => onSetRunDone(activeRun.id, done)}
            onOpenChat={onOpenChat}
            onOpenFile={onOpenFile}
            onOpenRun={onOpenRun}
            onOpenAgent={onOpenAgent}
            onForward={onForward}
            onDispatchWorkItem={onDispatchWorkItem}
          />
        )}
      </div>
    </AutomationPlanArticle>
  );
}

function AutomationPlanArticle({
  plan,
  agents,
  chats,
  eventSources,
  kind,
  timing,
  next,
  showHostBadge,
  tab,
  tabSwitchCount,
  configJump,
  runCount,
  busy,
  onTabChange,
  onOpenSection,
  onRunNow,
  onArchived,
  children,
}: {
  plan: Automation;
  agents: Agent[];
  chats: Chat[];
  eventSources: EventSourceOption[];
  kind: string;
  timing: string;
  next: string;
  showHostBadge: boolean;
  tab: AutomationPlanTab;
  tabSwitchCount: number;
  configJump?: { section: AutomationConfigSection; seq: number };
  runCount: number;
  busy: boolean;
  onTabChange: (tab: AutomationPlanTab) => void;
  onOpenSection: (section: AutomationConfigSection) => void;
  onRunNow: (targetId?: string) => void;
  onArchived: () => void;
  children: ReactNode;
}) {
  const reducedMotion = usePrefersReducedMotion();
  const { hasConfigAttention } = usePlanConfigAttention(plan, agents);
  const [savedNotice, setSavedNotice] = useState(false);
  const savedTimer = useRef<number | undefined>(undefined);

  useEffect(() => () => window.clearTimeout(savedTimer.current), []);

  function notifySaved() {
    setSavedNotice(true);
    window.clearTimeout(savedTimer.current);
    savedTimer.current = window.setTimeout(() => setSavedNotice(false), 2400);
  }

  const panelTransition = reducedMotion
    ? { duration: 0 }
    : { duration: 0.18, ease: [0.23, 1, 0.32, 1] as const };
  const panelInitial =
    tabSwitchCount > 0 && !reducedMotion ? { opacity: 0, y: 6 } : false;

  const effectiveTab: AutomationPlanTab =
    tab === "memory" && !automationMemorySupported(plan) ? "runs" : tab;

  return (
    <article className="automation-plan-article">
      <Tabs
        value={effectiveTab}
        onValueChange={(value) => {
          if (value === "runs" || value === "memory" || value === "config") {
            onTabChange(value);
          }
        }}
        className="automation-plan-tabs-root"
      >
        <AutomationPlanHeader
          plan={plan}
          tab={effectiveTab}
          runCount={runCount}
          hasConfigAttention={hasConfigAttention}
          busy={busy}
          savedNotice={savedNotice}
          showHostBadge={showHostBadge}
          onRunNow={() => onRunNow()}
          onArchived={onArchived}
        />

        <TabsContent value="runs" asChild>
          <motion.div
            key={`runs-${tabSwitchCount}`}
            className="automation-plan-panel"
            initial={panelInitial}
            animate={{ opacity: 1, y: 0 }}
            transition={panelTransition}
          >
            <AutomationSummaryStrip
              plan={plan}
              agents={agents}
              kind={kind}
              timing={timing}
              next={next}
              onOpenSection={onOpenSection}
              onSaved={notifySaved}
            />
            {children}
          </motion.div>
        </TabsContent>

        {automationMemorySupported(plan) && (
          <TabsContent value="memory" asChild>
            <motion.div
              key={`memory-${tabSwitchCount}`}
              className="automation-plan-panel"
              initial={panelInitial}
              animate={{ opacity: 1, y: 0 }}
              transition={panelTransition}
            >
              <AutomationMemoryView
                plan={plan}
                active={effectiveTab === "memory"}
                onSaved={notifySaved}
              />
            </motion.div>
          </TabsContent>
        )}

        <TabsContent value="config" asChild>
          <motion.div
            key={`config-${tabSwitchCount}`}
            className="automation-plan-panel"
            initial={panelInitial}
            animate={{ opacity: 1, y: 0 }}
            transition={panelTransition}
          >
            <AutomationConfigView
              plan={plan}
              agents={agents}
              chats={chats}
              eventSources={eventSources}
              busy={busy}
              jumpTarget={configJump}
              onRunNow={onRunNow}
              onSaved={notifySaved}
            />
          </motion.div>
        </TabsContent>
      </Tabs>
    </article>
  );
}

function AutomationNavItem({
  plan,
  subtitle,
  selected,
  hasAttention,
  onSelect,
}: {
  plan: Automation;
  subtitle: string;
  selected: boolean;
  hasAttention: boolean;
  onSelect: () => void;
}) {
  const { t } = useTranslation();
  const silent = notifyPolicyOf(plan) === "silent";
  const latest = plan.recentRuns?.[0];
  const latestStatus =
    latest &&
    ((latest.status === "failed" && !latest.done) ||
      latest.status === "waiting_user")
      ? latest.status
      : undefined;
  const issue =
    plan.error ||
    plan.sourceError ||
    (plan.sourceDisabled && t("automations.sourceDisabled")) ||
    (latestStatus && t("status." + latestStatus)) ||
    (hasAttention && t("automations.attention"));
  const issueTone =
    latestStatus === "failed" || plan.error || plan.sourceError || silent
      ? "danger"
      : "attention";

  return (
    <li>
      <Button
        variant="ghost"
        className="sidebar-nav-item automation-nav-row"
        aria-current={selected ? "page" : undefined}
        onClick={onSelect}
        title={plan.name}
      >
        <AutomationPlanIcon plan={plan} className="automation-nav-icon" />
        <span className="min-w-0 flex-1">
          <span className="automation-nav-top">
            <span className="block min-w-0 flex-1 truncate">{plan.name}</span>
            {issue ? (
              <span
                className="automation-dot"
                data-tone={issueTone}
                title={issue}
              >
                <span className="sr-only">{issue}</span>
              </span>
            ) : (
              silent && (
                <BellOff
                  className="size-3 shrink-0 text-muted-foreground opacity-60"
                  aria-hidden="true"
                />
              )
            )}
          </span>
          <span className="automation-nav-meta">
            <span className="automation-nav-timing truncate">{subtitle}</span>
            <AutomationSparkline
              runs={plan.recentRuns}
              variant="dots"
              silentPlan={silent}
              count={7}
            />
          </span>
        </span>
      </Button>
    </li>
  );
}
