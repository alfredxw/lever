import { useEffect, useMemo, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  ArrowLeft,
  Check,
  ChevronDown,
  ChevronRight,
  CircleCheck,
  ExternalLink,
  Inbox,
  Laptop,
  LoaderCircle,
  Lock,
  Terminal,
  X,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { api } from "@/api/client";
import type {
  Answer,
  Request,
  Run,
  ScriptDecision,
  ScriptDecisionAnswer,
  ScriptDecisionOption,
  SessionRuns,
} from "@/api/types.gen";
import { ErrorNotice } from "@/components/common";
import { Button } from "@/components/ui/button";
import {
  Empty,
  EmptyDescription,
  EmptyMedia,
  EmptyTitle,
} from "@/components/ui/empty";
import {
  Item,
  ItemActions,
  ItemContent,
  ItemDescription,
  ItemFooter,
  ItemHeader,
  ItemMedia,
  ItemTitle,
} from "@/components/ui/item";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { AgentAvatar } from "@/features/agents/AgentAvatar";
import { hasQuestionDraft } from "@/features/chat/questionDraft";
import { RequestCard } from "@/features/chat/RequestCard";
import {
  formatWaitDuration,
  type AttentionItem,
  type AttentionItemKind,
  type ResolvedAttentionEntry,
} from "./attentionModel";
import "./attentionInbox.css";

type InboxViewTab = "pending" | "done";
type KindFilter = "all" | AttentionItemKind;

function isEditableTarget(target: EventTarget | null): boolean {
  if (!(target instanceof HTMLElement)) return false;
  if (target.isContentEditable) return true;
  const tag = target.tagName;
  return tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT";
}

function summarizeAnswer(
  value: Answer | "allow-run",
  t: (key: string) => string,
): string {
  if (value === "allow-run") return t("attentionInbox.receiptAllowRun");
  if (!value.allow) return t("attentionInbox.receiptDenied");
  const answers = value.answers ? Object.values(value.answers).flat() : [];
  if (answers.length > 0) {
    return `${t("attentionInbox.receiptAnswered")} ${answers.join(" · ")}`;
  }
  return t("attentionInbox.receiptAllowed");
}

function extractRecentContextMessages(
  runs: readonly Run[] | undefined,
  agentName: string,
  userLabel: string,
): Array<{ role: "user" | "assistant"; author: string; text: string }> {
  if (!runs?.length) return [];
  const out: Array<{ role: "user" | "assistant"; author: string; text: string }> =
    [];
  const recent = runs.filter((r) => !r.superseded).slice(-3);
  for (const run of recent) {
    const prompt = run.input?.trim();
    if (prompt) {
      out.push({
        role: "user",
        author: userLabel,
        text: prompt.length > 360 ? `${prompt.slice(0, 360)}…` : prompt,
      });
    }
    const assistantText = (run.items ?? [])
      .filter((it) => it.kind === "text" && it.text?.trim())
      .map((it) => it.text.trim())
      .join("\n")
      .trim();
    if (assistantText) {
      out.push({
        role: "assistant",
        author: agentName,
        text:
          assistantText.length > 420
            ? `${assistantText.slice(0, 420)}…`
            : assistantText,
      });
    }
  }
  return out.slice(-4);
}

function ConversationContextDrawer({
  item,
  open,
  onToggle,
}: {
  item: AttentionItem;
  open: boolean;
  onToggle: () => void;
}) {
  const { t } = useTranslation();
  const canLoad = Boolean(item.sessionId && item.online);
  const runsQuery = useQuery({
    queryKey: [
      "attention-context",
      item.nodeId ?? "active",
      item.sessionId ?? "",
    ],
    queryFn: () => {
      const base = item.nodeId
        ? `/nodes/${encodeURIComponent(item.nodeId)}`
        : "";
      return api<SessionRuns>(
        `${base}/sessions/${encodeURIComponent(item.sessionId!)}/runs?limit=4&toolOutput=lazy`,
      );
    },
    enabled: open && canLoad,
    staleTime: 15_000,
    retry: false,
  });

  if (!item.sessionId) return null;

  const messages = extractRecentContextMessages(
    runsQuery.data?.runs,
    item.agentName,
    t("attentionInbox.you"),
  );

  return (
    <div className="attention-context-box">
      <button
        type="button"
        className="attention-context-trigger"
        aria-expanded={open}
        onClick={onToggle}
      >
        {open ? <ChevronDown className="size-3.5" /> : <ChevronRight className="size-3.5" />}
        <span>{t("attentionInbox.recentContext")}</span>
      </button>
      {open && (
        <div className="attention-context-thread">
          {runsQuery.isPending ? (
            <div className="flex items-center gap-2 text-xs text-muted-foreground">
              <LoaderCircle className="size-3.5 animate-spin motion-reduce:animate-none" />
              <span>{t("common.loading")}</span>
            </div>
          ) : runsQuery.error ? (
            <ErrorNotice error={runsQuery.error} />
          ) : messages.length === 0 ? (
            <span className="text-xs text-muted-foreground">
              {t("attentionInbox.noContext")}
            </span>
          ) : (
            messages.map((msg, idx) => (
              <div
                key={`${msg.role}-${idx}`}
                className="attention-context-msg"
                data-role={msg.role}
              >
                <span className="attention-context-role">{msg.author}</span>
                <span className="whitespace-pre-wrap break-words">
                  {msg.text}
                </span>
              </div>
            ))
          )}
        </div>
      )}
    </div>
  );
}

function ScriptDecisionDetailCard({
  decision,
  disabled,
  onResolved,
}: {
  decision: ScriptDecision;
  disabled: boolean;
  onResolved: (summary: string) => void;
}) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const [confirmOpt, setConfirmOpt] = useState<ScriptDecisionOption | null>(
    null,
  );

  const answer = useMutation({
    mutationFn: ({ body }: { body: ScriptDecisionAnswer; summary: string }) =>
      api<ScriptDecision>(
        `/script/decisions/${encodeURIComponent(decision.id)}/answer`,
        body,
        "POST",
      ),
    onSuccess: (_data, vars) => {
      setConfirmOpt(null);
      void qc.invalidateQueries({ queryKey: ["script-decisions"] });
      onResolved(vars.summary);
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const withdraw = useMutation({
    mutationFn: () =>
      api<ScriptDecision>(
        `/script/decisions/${encodeURIComponent(decision.id)}/withdraw`,
        {},
        "POST",
      ),
    onSuccess: () => {
      setConfirmOpt(null);
      void qc.invalidateQueries({ queryKey: ["script-decisions"] });
      onResolved(t("attentionInbox.receiptDismissed"));
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const busy = disabled || answer.isPending || withdraw.isPending;

  return (
    <Item
      variant="outline"
      className="request-card bg-(--panel-background)"
      data-kind="script"
      role="group"
      aria-label={decision.title}
    >
      <ItemHeader>
        <ItemMedia variant="icon">
          <Terminal />
        </ItemMedia>
        <ItemContent className="min-w-0">
          <ItemTitle>{decision.title}</ItemTitle>
          <ItemDescription>
            {decision.source || t("script.cliRequest")}
            {decision.ref ? ` · ${decision.ref}` : ""}
          </ItemDescription>
        </ItemContent>
      </ItemHeader>
      <ItemContent className="min-w-0 basis-full">
        {decision.body && (
          <div className="whitespace-pre-wrap break-words rounded-md border border-border bg-background p-3 text-xs leading-relaxed text-foreground">
            {decision.body}
          </div>
        )}
        {confirmOpt && (
          <div className="attention-confirm-bar mt-2">
            <span>
              <strong>{t("attentionInbox.dangerConfirmPrefix")}</strong>{" "}
              {confirmOpt.label}
            </span>
            <div className="flex items-center gap-1.5">
              <Button
                type="button"
                variant="ghost"
                size="xs"
                disabled={busy}
                onClick={() => setConfirmOpt(null)}
              >
                {t("common.cancel")}
              </Button>
              <Button
                type="button"
                variant="destructive"
                size="xs"
                disabled={busy}
                onClick={() =>
                  answer.mutate({
                    body: { allow: true, selected: confirmOpt.id },
                    summary: confirmOpt.label,
                  })
                }
              >
                <Check data-icon="inline-start" />
                {t("attentionInbox.confirmExecute")}
              </Button>
            </div>
          </div>
        )}
      </ItemContent>
      {!confirmOpt && (
        <ItemFooter className="justify-between gap-2">
          <Button
            type="button"
            variant="ghost"
            size="sm"
            disabled={busy}
            onClick={() => withdraw.mutate()}
          >
            {t("script.dismiss")}
          </Button>
          <ItemActions className="flex-wrap justify-end">
            {decision.options && decision.options.length > 0 ? (
              decision.options.map((opt) => (
                <Button
                  key={opt.id}
                  type="button"
                  size="sm"
                  variant={
                    opt.style === "danger"
                      ? "destructive"
                      : opt.style === "primary"
                        ? "default"
                        : "outline"
                  }
                  disabled={busy}
                  onClick={() => {
                    if (opt.style === "danger") {
                      setConfirmOpt(opt);
                      return;
                    }
                    answer.mutate({
                      body: { allow: true, selected: opt.id },
                      summary: opt.label,
                    });
                  }}
                >
                  {opt.label}
                </Button>
              ))
            ) : (
              <>
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  disabled={busy}
                  onClick={() =>
                    answer.mutate({
                      body: { allow: false },
                      summary: t("attentionInbox.receiptDenied"),
                    })
                  }
                >
                  <X data-icon="inline-start" />
                  {t("chat.deny")}
                </Button>
                <Button
                  type="button"
                  size="sm"
                  disabled={busy}
                  onClick={() =>
                    answer.mutate({
                      body: { allow: true },
                      summary: t("attentionInbox.receiptAllowed"),
                    })
                  }
                >
                  <Check data-icon="inline-start" />
                  {t("script.approve")}
                </Button>
              </>
            )}
          </ItemActions>
        </ItemFooter>
      )}
    </Item>
  );
}

export function AttentionInbox({
  items,
  resolved,
  focusRequestId,
  focusAgentId,
  focusNonce = 0,
  onRecordResolved,
  onClose,
  onOpenConversation,
}: {
  items: AttentionItem[];
  resolved: ResolvedAttentionEntry[];
  focusRequestId?: string;
  focusAgentId?: string;
  focusNonce?: number;
  onRecordResolved: (entry: ResolvedAttentionEntry) => void;
  onClose: () => void;
  onOpenConversation: (item: {
    nodeId?: string;
    agentId?: string;
    chatId?: string;
    topicId?: string;
  }) => void;
}) {
  const { t, i18n } = useTranslation();
  const zh = i18n.language.toLowerCase().startsWith("zh");
  const [tab, setTab] = useState<InboxViewTab>("pending");
  const [kindFilter, setKindFilter] = useState<KindFilter>("all");
  const [selectedId, setSelectedId] = useState<string>();
  const [openContexts, setOpenContexts] = useState<Set<string>>(
    () => new Set(),
  );
  const [nowMs, setNowMs] = useState(Date.now);

  useEffect(() => {
    const timer = window.setInterval(() => setNowMs(Date.now()), 30_000);
    return () => window.clearInterval(timer);
  }, []);

  // Respond to explicit external focus requests (clicking Agent `|| N` or desktop notification)
  useEffect(() => {
    if (!focusNonce) return;
    if (focusRequestId) {
      const match = items.find((it) => it.request?.id === focusRequestId);
      if (match) {
        setTab("pending");
        setKindFilter("all");
        setSelectedId(match.id);
        return;
      }
    }
    if (focusAgentId) {
      const match = items.find((it) => it.agentId === focusAgentId);
      if (match) {
        setTab("pending");
        setKindFilter("all");
        setSelectedId(match.id);
      }
    }
  }, [focusNonce, focusRequestId, focusAgentId, items]);

  const filteredPending = useMemo(() => {
    if (kindFilter === "all") return items;
    return items.filter((item) => item.kind === kindFilter);
  }, [items, kindFilter]);

  // If the current kind filter empties while other pending items remain, smoothly reset to all.
  useEffect(() => {
    if (tab === "pending" && kindFilter !== "all" && filteredPending.length === 0 && items.length > 0) {
      setKindFilter("all");
    }
  }, [tab, kindFilter, filteredPending.length, items.length]);

  const activePending =
    filteredPending.find((item) => item.id === selectedId) ?? filteredPending[0];
  const activeResolved =
    resolved.find((entry) => entry.id === selectedId) ?? resolved[0];

  const activeListLength =
    tab === "pending" ? filteredPending.length : resolved.length;

  // Keyboard navigation: J/K or Up/Down to step items, Esc to return to workbench
  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.defaultPrevented || event.isComposing) return;
      if (event.metaKey || event.ctrlKey || event.altKey) return;
      if (
        document.querySelector(
          '[role="dialog"][data-state="open"], [role="alertdialog"][data-state="open"], [role="menu"][data-state="open"]',
        )
      ) {
        return;
      }
      if (event.key === "Escape") {
        if (isEditableTarget(event.target)) {
          (event.target as HTMLElement).blur();
          return;
        }
        event.preventDefault();
        onClose();
        return;
      }
      if (isEditableTarget(event.target)) return;
      const list = tab === "pending" ? filteredPending : resolved;
      if (!list.length) return;
      if (event.key === "j" || event.key === "ArrowDown") {
        event.preventDefault();
        const cur = list.findIndex((x) => x.id === (tab === "pending" ? activePending?.id : activeResolved?.id));
        const next = list[(cur + 1) % list.length];
        if (next) setSelectedId(next.id);
      } else if (event.key === "k" || event.key === "ArrowUp") {
        event.preventDefault();
        const cur = list.findIndex((x) => x.id === (tab === "pending" ? activePending?.id : activeResolved?.id));
        const prev = list[(cur - 1 + list.length) % list.length];
        if (prev) setSelectedId(prev.id);
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [tab, filteredPending, resolved, activePending?.id, activeResolved?.id, onClose]);

  const kindLabel = (kind: AttentionItemKind) => {
    if (kind === "approval") return t("attentionInbox.kind.approval");
    if (kind === "question") return t("attentionInbox.kind.question");
    return t("attentionInbox.kind.script");
  };

  const handleResolvedItem = (item: AttentionItem, summary: string) => {
    const idx = filteredPending.findIndex((x) => x.id === item.id);
    const next = filteredPending[idx + 1] ?? filteredPending[idx - 1];
    if (next) setSelectedId(next.id);
    onRecordResolved({
      id: `${item.id}:${Date.now()}`,
      kind: item.kind,
      title: item.title,
      agent: item.agent,
      agentId: item.agentId,
      agentName: item.agentName,
      topicTitle: item.topicTitle,
      nodeId: item.nodeId,
      nodeName: item.nodeName,
      isRemote: item.isRemote,
      summary,
      resolvedAtMs: Date.now(),
      chatId: item.chatId,
      topicId: item.topicId,
    });
  };

  const renderRemoteHandlers = (item: AttentionItem) => {
    const req = item.request;
    if (!req || !item.isRemote || !item.nodeId) return {};
    const nodePrefix = `/nodes/${encodeURIComponent(item.nodeId)}`;
    return {
      onSubmit: (value: Answer | "allow-run") =>
        value === "allow-run"
          ? api(`${nodePrefix}/runs/${encodeURIComponent(req.runId)}/approvals`, {
              allow: true,
            })
          : api(
              `${nodePrefix}/requests/${encodeURIComponent(req.id)}/answer`,
              value,
            ),
      onClarify: (question: string) =>
        api<Request>(
          `${nodePrefix}/requests/${encodeURIComponent(req.id)}/clarify`,
          { question },
        ),
      onCancelTimeout: () =>
        api(
          `${nodePrefix}/requests/${encodeURIComponent(req.id)}/cancel-timeout`,
          {},
        ),
    };
  };

  const filterOptions: Array<{ id: KindFilter; label: string; count: number }> = [
    { id: "all", label: t("attentionInbox.filter.all"), count: items.length },
    {
      id: "approval",
      label: t("attentionInbox.filter.approval"),
      count: items.filter((i) => i.kind === "approval").length,
    },
    {
      id: "question",
      label: t("attentionInbox.filter.question"),
      count: items.filter((i) => i.kind === "question").length,
    },
    {
      id: "script",
      label: t("attentionInbox.filter.script"),
      count: items.filter((i) => i.kind === "script").length,
    },
  ];

  return (
    <section
      className="attention-inbox-page"
      aria-label={t("attentionInbox.title")}
    >
      <header className="attention-inbox-topbar">
        <div className="attention-inbox-topbar-left">
          <h2 className="attention-inbox-heading">
            <Inbox className="size-4" aria-hidden="true" />
            <span>{t("attentionInbox.title")}</span>
          </h2>
          <ToggleGroup
            type="single"
            variant="segmented"
            size="sm"
            value={tab}
            aria-label={t("attentionInbox.viewToggle")}
            onValueChange={(value) => {
              if (value === "pending" || value === "done") {
                setTab(value);
              }
            }}
          >
            <ToggleGroupItem value="pending">
              {t("attentionInbox.tab.pending")}
              <span className="ml-1 text-[11px] opacity-70 tabular-nums">
                {items.length}
              </span>
            </ToggleGroupItem>
            <ToggleGroupItem value="done">
              {t("attentionInbox.tab.done")}
              <span className="ml-1 text-[11px] opacity-70 tabular-nums">
                {resolved.length}
              </span>
            </ToggleGroupItem>
          </ToggleGroup>
        </div>

        <div className="attention-inbox-topbar-right">
          {tab === "pending" && items.length > 0 && (
            <div
              className="attention-inbox-filters"
              role="group"
              aria-label={t("attentionInbox.filterLabel")}
            >
              {filterOptions.map(
                (opt) =>
                  (opt.id === "all" || opt.count > 0) && (
                    <button
                      key={opt.id}
                      type="button"
                      className="attention-inbox-filter-btn"
                      aria-pressed={kindFilter === opt.id}
                      onClick={() => setKindFilter(opt.id)}
                    >
                      {opt.label}
                    </button>
                  ),
              )}
            </div>
          )}
          <Button
            type="button"
            variant="outline"
            size="sm"
            onClick={onClose}
            title={t("attentionInbox.backHint")}
          >
            <ArrowLeft data-icon="inline-start" />
            {t("attentionInbox.backToWorkbench")}
          </Button>
        </div>
      </header>

      <div className="attention-inbox-split">
        <div className="attention-inbox-list-pane">
          <div className="attention-inbox-list-meta tabular-nums">
            <span>
              {t("attentionInbox.listCount", { count: activeListLength })}
            </span>
            <span>
              {tab === "pending"
                ? t("attentionInbox.sortedByWait")
                : t("attentionInbox.sessionHistoryHint")}
            </span>
          </div>

          {tab === "pending" ? (
            filteredPending.length === 0 ? (
              <div className="flex flex-1 items-center justify-center p-6">
                <Empty>
                  <EmptyMedia variant="icon">
                    <CircleCheck />
                  </EmptyMedia>
                  <EmptyTitle>{t("attentionInbox.emptyTitle")}</EmptyTitle>
                  <EmptyDescription>
                    {t("attentionInbox.emptyDescription")}
                  </EmptyDescription>
                </Empty>
              </div>
            ) : (
              <ul
                className="attention-inbox-items"
                role="listbox"
                aria-label={t("attentionInbox.pendingList")}
              >
                {filteredPending.map((item) => {
                  const isCurrent = item.id === activePending?.id;
                  const draft = item.request
                    ? hasQuestionDraft(item.request.id)
                    : false;
                  const waitText = formatWaitDuration(
                    item.createdAtMs,
                    nowMs,
                    zh,
                  );
                  return (
                    <li key={item.id}>
                      <button
                        type="button"
                        className="attention-inbox-row"
                        role="option"
                        aria-selected={isCurrent}
                        data-current={isCurrent || undefined}
                        onClick={() => setSelectedId(item.id)}
                      >
                        <div className="attention-inbox-row-top">
                          <span className="attention-inbox-row-origin truncate">
                            <span
                              className={`topic-meta-tag ${
                                item.kind === "script"
                                  ? "is-danger"
                                  : "is-attention"
                              }`}
                            >
                              {kindLabel(item.kind)}
                            </span>
                            <span className="truncate">
                              {item.agentName}
                              {item.isRemote && item.nodeName
                                ? ` · ${item.nodeName}`
                                : ""}
                            </span>
                          </span>
                          {item.agent ? (
                            <AgentAvatar
                              agent={item.agent}
                              nodeId={item.nodeId}
                              local={!item.isRemote}
                              size="sm"
                            />
                          ) : (
                            <span className="inline-flex size-5 shrink-0 items-center justify-center rounded-full bg-muted text-muted-foreground">
                              <Terminal className="size-3" />
                            </span>
                          )}
                        </div>
                        <div className="attention-inbox-row-title line-clamp-2">
                          {item.title}
                        </div>
                        <div className="attention-inbox-row-sub">
                          <span className="truncate">{item.topicTitle}</span>
                          <span className="shrink-0 tabular-nums">
                            {draft && (
                              <span className="attention-inbox-draft-tag">
                                {t("agents.draft")} ·{" "}
                              </span>
                            )}
                            {waitText}
                          </span>
                        </div>
                      </button>
                    </li>
                  );
                })}
              </ul>
            )
          ) : resolved.length === 0 ? (
            <div className="flex flex-1 items-center justify-center p-6">
              <Empty>
                <EmptyMedia variant="icon">
                  <Inbox />
                </EmptyMedia>
                <EmptyTitle>{t("attentionInbox.doneEmptyTitle")}</EmptyTitle>
                <EmptyDescription>
                  {t("attentionInbox.doneEmptyDescription")}
                </EmptyDescription>
              </Empty>
            </div>
          ) : (
            <ul
              className="attention-inbox-items"
              role="listbox"
              aria-label={t("attentionInbox.doneList")}
            >
              {resolved.map((entry) => {
                const isCurrent = entry.id === activeResolved?.id;
                return (
                  <li key={entry.id}>
                    <button
                      type="button"
                      className="attention-inbox-row"
                      role="option"
                      aria-selected={isCurrent}
                      data-current={isCurrent || undefined}
                      onClick={() => setSelectedId(entry.id)}
                    >
                      <div className="attention-inbox-row-top">
                        <span className="attention-inbox-row-origin truncate">
                          <span className="topic-meta-tag is-positive">
                            {t("attentionInbox.tab.done")}
                          </span>
                          <span className="truncate">
                            {entry.agentName}
                            {entry.isRemote && entry.nodeName
                              ? ` · ${entry.nodeName}`
                              : ""}
                          </span>
                        </span>
                        {entry.agent ? (
                          <AgentAvatar
                            agent={entry.agent}
                            nodeId={entry.nodeId}
                            local={!entry.isRemote}
                            size="sm"
                          />
                        ) : (
                          <span className="inline-flex size-5 shrink-0 items-center justify-center rounded-full bg-muted text-muted-foreground">
                            <Terminal className="size-3" />
                          </span>
                        )}
                      </div>
                      <div className="attention-inbox-row-title line-clamp-2">
                        {entry.title}
                      </div>
                      <div className="attention-inbox-row-sub">
                        <span className="truncate">{entry.summary}</span>
                        <span className="shrink-0 tabular-nums">
                          {formatWaitDuration(entry.resolvedAtMs, nowMs, zh)}
                        </span>
                      </div>
                    </button>
                  </li>
                );
              })}
            </ul>
          )}

          <div className="attention-inbox-kbd-foot" aria-hidden="true">
            <span>
              <kbd>J</kbd> <kbd>K</kbd> {t("attentionInbox.kbdNavigate")}
            </span>
            <span>
              <kbd>Esc</kbd> {t("attentionInbox.kbdBack")}
            </span>
          </div>
        </div>

        <div className="attention-inbox-detail-pane">
          {tab === "pending" ? (
            activePending ? (
              <div className="attention-inbox-detail-inner">
                <div className="attention-inbox-identity">
                  <div className="attention-inbox-identity-left">
                    {activePending.agent ? (
                      <AgentAvatar
                        agent={activePending.agent}
                        nodeId={activePending.nodeId}
                        local={!activePending.isRemote}
                      />
                    ) : (
                      <span className="inline-flex size-9 shrink-0 items-center justify-center rounded-full bg-muted text-muted-foreground">
                        <Terminal className="size-4" />
                      </span>
                    )}
                    <div className="attention-inbox-identity-text">
                      <div className="attention-inbox-identity-title">
                        <span>{activePending.agentName}</span>
                        <span className="font-normal text-muted-foreground">
                          /
                        </span>
                        <span className="font-medium">
                          {activePending.topicTitle}
                        </span>
                        {(!activePending.online || !activePending.canControl) && (
                          <span className="topic-meta-tag is-attention">
                            <Lock className="size-3" />
                            {!activePending.online
                              ? t("hub.device.status.offline")
                              : t("attentionInbox.readOnlyBadge")}
                          </span>
                        )}
                      </div>
                      <div className="attention-inbox-identity-sub">
                        {activePending.isRemote && activePending.nodeName && (
                          <>
                            <span className="inline-flex items-center gap-1">
                              <Laptop className="size-3" />
                              {activePending.nodeName}
                            </span>
                            <span>·</span>
                          </>
                        )}
                        <span>{kindLabel(activePending.kind)}</span>
                        {activePending.createdAtMs > 0 && (
                          <>
                            <span>·</span>
                            <span>
                              {formatWaitDuration(
                                activePending.createdAtMs,
                                nowMs,
                                zh,
                              )}
                            </span>
                          </>
                        )}
                      </div>
                    </div>
                  </div>

                  {activePending.chatId && (
                    <Button
                      type="button"
                      variant="ghost"
                      size="xs"
                      onClick={() =>
                        onOpenConversation({
                          nodeId: activePending.nodeId,
                          agentId: activePending.agentId,
                          chatId: activePending.chatId,
                          topicId: activePending.topicId,
                        })
                      }
                    >
                      <span>{t("attentionInbox.openConversation")}</span>
                      <ExternalLink data-icon="inline-end" />
                    </Button>
                  )}
                </div>

                {(!activePending.online || !activePending.canControl) && (
                  <div className="attention-readonly-notice">
                    <Lock className="size-3.5 shrink-0" />
                    <span>
                      {!activePending.online
                        ? t("attentionInbox.offlineNotice")
                        : t("attentionInbox.readOnlyNotice")}
                    </span>
                  </div>
                )}

                <ConversationContextDrawer
                  item={activePending}
                  open={openContexts.has(activePending.id)}
                  onToggle={() =>
                    setOpenContexts((prev) => {
                      const next = new Set(prev);
                      if (next.has(activePending.id))
                        next.delete(activePending.id);
                      else next.add(activePending.id);
                      return next;
                    })
                  }
                />

                {activePending.request && (
                  <RequestCard
                    key={activePending.id}
                    request={activePending.request}
                    disabled={
                      !activePending.online || !activePending.canControl
                    }
                    {...renderRemoteHandlers(activePending)}
                    onAnswered={(val) =>
                      handleResolvedItem(activePending, summarizeAnswer(val, t))
                    }
                  />
                )}

                {activePending.scriptDecision && (
                  <ScriptDecisionDetailCard
                    key={activePending.id}
                    decision={activePending.scriptDecision}
                    disabled={
                      !activePending.online || !activePending.canControl
                    }
                    onResolved={(summary) =>
                      handleResolvedItem(activePending, summary)
                    }
                  />
                )}
              </div>
            ) : (
              <div className="flex h-full items-center justify-center">
                <Empty>
                  <EmptyMedia variant="icon">
                    <CircleCheck />
                  </EmptyMedia>
                  <EmptyTitle>{t("attentionInbox.emptyTitle")}</EmptyTitle>
                  <EmptyDescription>
                    {t("attentionInbox.emptyDescription")}
                  </EmptyDescription>
                  <Button
                    type="button"
                    size="sm"
                    className="mt-2"
                    onClick={onClose}
                  >
                    {t("attentionInbox.backToWorkbench")}
                  </Button>
                </Empty>
              </div>
            )
          ) : activeResolved ? (
            <div className="attention-inbox-detail-inner">
              <div className="attention-inbox-identity">
                <div className="attention-inbox-identity-left">
                  {activeResolved.agent ? (
                    <AgentAvatar
                      agent={activeResolved.agent}
                      nodeId={activeResolved.nodeId}
                      local={!activeResolved.isRemote}
                    />
                  ) : (
                    <span className="inline-flex size-9 shrink-0 items-center justify-center rounded-full bg-muted text-muted-foreground">
                      <Terminal className="size-4" />
                    </span>
                  )}
                  <div className="attention-inbox-identity-text">
                    <div className="attention-inbox-identity-title">
                      <span>{activeResolved.agentName}</span>
                      <span className="font-normal text-muted-foreground">/</span>
                      <span className="font-medium">
                        {activeResolved.topicTitle}
                      </span>
                    </div>
                    <div className="attention-inbox-identity-sub">
                      <span>{activeResolved.title}</span>
                    </div>
                  </div>
                </div>
                {activeResolved.chatId && (
                  <Button
                    type="button"
                    variant="ghost"
                    size="xs"
                    onClick={() =>
                      onOpenConversation({
                        nodeId: activeResolved.nodeId,
                        agentId: activeResolved.agentId,
                        chatId: activeResolved.chatId,
                        topicId: activeResolved.topicId,
                      })
                    }
                  >
                    <span>{t("attentionInbox.openConversation")}</span>
                    <ExternalLink data-icon="inline-end" />
                  </Button>
                )}
              </div>
              <div className="attention-receipt">
                <span className="inline-flex items-center gap-2">
                  <Check className="size-4 text-(--status-positive)" />
                  <span>{activeResolved.summary}</span>
                </span>
                <span className="text-xs text-muted-foreground tabular-nums">
                  {formatWaitDuration(activeResolved.resolvedAtMs, nowMs, zh)}
                </span>
              </div>
            </div>
          ) : (
            <div className="flex h-full items-center justify-center">
              <Empty>
                <EmptyMedia variant="icon">
                  <Inbox />
                </EmptyMedia>
                <EmptyTitle>{t("attentionInbox.doneEmptyTitle")}</EmptyTitle>
                <EmptyDescription>
                  {t("attentionInbox.doneEmptyDescription")}
                </EmptyDescription>
              </Empty>
            </div>
          )}
        </div>
      </div>
    </section>
  );
}
