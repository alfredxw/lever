import { useMemo, useState, type FormEvent, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import {
  ArrowUpRight,
  BookmarkPlus,
  Check,
  Clock,
  FileCode2,
  LoaderCircle,
  Plus,
  RefreshCw,
  Trash2,
  Wrench,
  X,
} from "lucide-react";
import { toast } from "sonner";
import type { QueryClient } from "@tanstack/react-query";
import { clientApi, localQueryClient } from "@/api/client";
import { useHost } from "@/api/hostContext";
import type { SessionEvidence, SessionEvidenceInput } from "@/api/types.gen";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@/components/ui/popover";
import { Textarea } from "@/components/ui/textarea";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { cn } from "@/lib/utils";

type EvidenceStatus = NonNullable<SessionEvidence["status"]>;

const EDITABLE_STATUSES = ["info", "running", "passed", "failed"] as const;

const STATUS_RANK: Record<string, number> = {
  failed: 0,
  running: 1,
  pending: 2,
  passed: 3,
  info: 4,
};

export function sortSessionEvidences(
  items: readonly SessionEvidence[] | undefined,
): SessionEvidence[] {
  if (!items?.length) return [];
  return [...items].sort((a, b) => {
    const staleDiff = Number(Boolean(a.stale)) - Number(Boolean(b.stale));
    if (staleDiff !== 0) return staleDiff;
    const ra = STATUS_RANK[a.status ?? "info"] ?? 4;
    const rb = STATUS_RANK[b.status ?? "info"] ?? 4;
    if (ra !== rb) return ra - rb;
    return (b.updatedAt ?? "").localeCompare(a.updatedAt ?? "");
  });
}

export function isHttpEvidenceUrl(raw?: string): boolean {
  if (!raw) return false;
  return /^https?:\/\/.+/i.test(raw.trim());
}

export function isLocalhostEvidenceUrl(raw?: string): boolean {
  if (!isHttpEvidenceUrl(raw)) return false;
  try {
    const host = new URL(raw!.trim()).hostname.toLowerCase();
    return (
      host === "localhost" ||
      host === "127.0.0.1" ||
      host === "::1" ||
      host === "[::1]"
    );
  } catch {
    return false;
  }
}

function truncateLabel(value: string, max = 36): string {
  const chars = Array.from(value);
  if (chars.length <= max) return value;
  return `${chars.slice(0, max - 1).join("")}…`;
}

export function deriveEvidenceLabel(raw?: string): string {
  const v = (raw ?? "").trim();
  if (!v) return "";
  if (isHttpEvidenceUrl(v)) {
    try {
      const parsed = new URL(v);
      const mr = parsed.pathname.match(/\/merge_requests\/(\d+)(?:\/|$)/i);
      if (mr) return `MR !${mr[1]}`;
      const pr = parsed.pathname.match(/\/(?:pull|pulls)\/(\d+)(?:\/|$)/i);
      if (pr) return `PR #${pr[1]}`;
      const issue = parsed.pathname.match(/\/issues\/(\d+)(?:\/|$)/i);
      if (issue) return `Issue #${issue[1]}`;
      const run = parsed.pathname.match(/\/actions\/runs\/(\d+)(?:\/|$)/i);
      if (run) {
        const id = run[1].length > 4 ? run[1].slice(-4) : run[1];
        return `CI #${id}`;
      }
      const rawHost = parsed.hostname.toLowerCase().replace(/^www\./, "");
      const isIpOrLocal =
        rawHost === "localhost" ||
        /^(\d{1,3}\.){3}\d{1,3}$/.test(rawHost) ||
        rawHost.includes(":");
      const host = parsed.port && isIpOrLocal ? `${rawHost}:${parsed.port}` : rawHost;
      const lastRaw = parsed.pathname.split("/").filter(Boolean).pop() ?? "";
      let lastSeg = lastRaw;
      try {
        const decoded = decodeURIComponent(lastRaw);
        if (!/[\r\n\0]/.test(decoded)) lastSeg = decoded;
      } catch {
        // Keep raw segment if percent-decoding fails.
      }
      if (lastSeg && Array.from(lastSeg).length <= 20) {
        const shortHost =
          !isIpOrLocal && host.includes(".") ? host.slice(0, host.indexOf(".")) : host;
        return truncateLabel(`${shortHost} / ${lastSeg}`);
      }
      return truncateLabel(host || v);
    } catch {
      return truncateLabel(v);
    }
  }
  const normalized = v.replace(/\\/g, "/").replace(/\/+$/, "");
  const base = normalized.split("/").pop() ?? normalized;
  return truncateLabel(base === "." ? normalized : base);
}

async function invalidateSessionEvidenceQueries(
  sessionId: string,
  chatId?: string,
  client: QueryClient = localQueryClient,
) {
  const tasks: Promise<unknown>[] = [
    client.invalidateQueries({ queryKey: ["overview"] }),
    client.invalidateQueries({ queryKey: ["agent-topics"] }),
    client.invalidateQueries({ queryKey: ["session", sessionId] }),
  ];
  if (chatId) {
    tasks.push(client.invalidateQueries({ queryKey: ["chat", chatId] }));
  }
  await Promise.all(tasks);
}

export async function upsertSessionEvidence(
  sessionId: string,
  chatId: string | undefined,
  input: SessionEvidenceInput,
  client: QueryClient = localQueryClient,
): Promise<SessionEvidence[]> {
  const result = await clientApi<SessionEvidence[]>(
    client,
    `/sessions/${encodeURIComponent(sessionId)}/evidences`,
    input,
    "PUT",
  );
  await invalidateSessionEvidenceQueries(sessionId, chatId, client);
  return result;
}

export async function removeSessionEvidence(
  sessionId: string,
  chatId: string | undefined,
  key: string,
  client: QueryClient = localQueryClient,
): Promise<SessionEvidence[]> {
  const result = await clientApi<SessionEvidence[]>(
    client,
    `/sessions/${encodeURIComponent(sessionId)}/evidences?key=${encodeURIComponent(key)}`,
    undefined,
    "DELETE",
  );
  await invalidateSessionEvidenceQueries(sessionId, chatId, client);
  return result;
}

function statusClass(status?: string, stale?: boolean): string {
  if (stale) return "is-stale";
  switch (status) {
    case "failed":
      return "is-danger";
    case "running":
    case "pending":
      return "is-attention";
    case "passed":
      return "is-positive";
    default:
      return "";
  }
}

function EvidenceIcon({
  status,
  kind,
  url,
  compact,
  stale,
}: {
  status?: string;
  kind?: string;
  url?: string;
  compact?: boolean;
  stale?: boolean;
}) {
  const iconCls = compact ? "size-2.5 shrink-0" : "size-3 shrink-0";
  if (stale) {
    return <Clock className={iconCls} strokeWidth={2} aria-hidden="true" />;
  }
  if (status === "failed") {
    return <X className={iconCls} strokeWidth={2.25} aria-hidden="true" />;
  }
  if (status === "running") {
    return (
      <LoaderCircle
        className={cn(iconCls, "animate-spin motion-reduce:animate-none")}
        strokeWidth={2}
        aria-hidden="true"
      />
    );
  }
  if (status === "pending") {
    return <Clock className={iconCls} strokeWidth={2} aria-hidden="true" />;
  }
  if (status === "passed" && kind === "preview") {
    return (
      <ArrowUpRight className={iconCls} strokeWidth={2.1} aria-hidden="true" />
    );
  }
  if (status === "passed") {
    return <Check className={iconCls} strokeWidth={2.3} aria-hidden="true" />;
  }
  if (kind === "artifact" || (url && !isHttpEvidenceUrl(url))) {
    return <FileCode2 className={iconCls} strokeWidth={1.9} aria-hidden="true" />;
  }
  if (url && isHttpEvidenceUrl(url)) {
    return (
      <ArrowUpRight className={iconCls} strokeWidth={2} aria-hidden="true" />
    );
  }
  if (kind === "preview") {
    return (
      <ArrowUpRight className={iconCls} strokeWidth={2} aria-hidden="true" />
    );
  }
  return <span className="evidence-status-dot" aria-hidden="true" />;
}

function formatUpdatedAt(raw: string | undefined, justNow: string): string {
  if (!raw) return "";
  const ms = Date.parse(raw);
  if (!Number.isFinite(ms)) return "";
  const diffSec = Math.max(0, Math.round((Date.now() - ms) / 1000));
  if (diffSec < 60) return justNow;
  if (diffSec < 3600) return `${Math.floor(diffSec / 60)}m`;
  if (diffSec < 86400) return `${Math.floor(diffSec / 3600)}h`;
  return `${Math.floor(diffSec / 86400)}d`;
}

function EvidenceDetailBody({
  item,
  sessionId,
  chatId,
  readOnly,
  onFillPrompt,
  onOpenPath,
  onClose,
}: {
  item: SessionEvidence;
  sessionId: string;
  chatId?: string;
  readOnly?: boolean;
  onFillPrompt?: (text: string) => void;
  onOpenPath?: (path: string) => void;
  onClose: () => void;
}) {
  const { t } = useTranslation();
  const host = useHost();
  const [removing, setRemoving] = useState(false);
  const [updatingStatus, setUpdatingStatus] = useState(false);
  const [sendingFix, setSendingFix] = useState(false);
  const status = item.status ?? "info";
  const isStale = Boolean(item.stale);
  const httpUrl = isHttpEvidenceUrl(item.url);
  const remoteLocalhost = host.isRemote && isLocalhostEvidenceUrl(item.url);
  const age = formatUpdatedAt(item.updatedAt, t("chat.evidence.justNow"));
  const shortSha = item.headSha ? item.headSha.slice(0, 7) : "";
  const shortSuperseded = item.supersededBySha
    ? item.supersededBySha.slice(0, 7)
    : "";
  const forgeBadge = item.provider
    ? item.provider === "gitlab"
      ? item.prNumber
        ? `GitLab MR !${item.prNumber}`
        : "GitLab"
      : item.prNumber
        ? `GitHub PR #${item.prNumber}`
        : "GitHub"
    : "";

  const handleStatusChange = async (next: string) => {
    if (!next || next === status || updatingStatus) return;
    setUpdatingStatus(true);
    try {
      await upsertSessionEvidence(
        sessionId,
        chatId,
        {
          key: item.key,
          kind: item.kind,
          label: item.label,
          status: next as EvidenceStatus,
          summary: item.summary,
          url: item.url,
          source: item.source,
          provider: item.provider,
          host: item.host,
          repo: item.repo,
          prNumber: item.prNumber,
          headSha: item.headSha,
        },
        host.client,
      );
    } catch (error) {
      toast.error(error instanceof Error ? error.message : String(error));
    } finally {
      setUpdatingStatus(false);
    }
  };

  const handleRemove = async () => {
    setRemoving(true);
    try {
      await removeSessionEvidence(sessionId, chatId, item.key, host.client);
      onClose();
    } catch (error) {
      toast.error(error instanceof Error ? error.message : String(error));
    } finally {
      setRemoving(false);
    }
  };

  const canSendPrWatchFix =
    item.source === "pr_watch" &&
    host.capabilities.online &&
    host.capabilities.canControl;

  const handleFix = async () => {
    if (item.source === "pr_watch") {
      if (sendingFix || !canSendPrWatchFix) return;
      setSendingFix(true);
      try {
        await host.api(
          `/sessions/${encodeURIComponent(sessionId)}/pr/send-fix`,
          {},
          "POST",
        );
        void host.client.invalidateQueries({ queryKey: ["pr-alerts"] });
        void host.client.invalidateQueries({
          queryKey: ["session-pr", sessionId],
        });
        toast.success(
          t("prWatch.sentFixToast", {
            defaultValue: "已携带日志与评论送回原会话修复（不自动 push / merge）",
          }),
        );
        onClose();
        return;
      } catch (error) {
        toast.error(error instanceof Error ? error.message : String(error));
        return;
      } finally {
        setSendingFix(false);
      }
    }
    const lines = [
      t("chat.evidence.fixPromptHead", { label: item.label }),
      ...(item.summary ? [`- ${item.summary}`] : []),
      ...(item.url ? [`- ${item.url}`] : []),
    ];
    onFillPrompt?.(lines.join("\n"));
    onClose();
  };

  const showFixButton =
    status === "failed" &&
    !isStale &&
    !readOnly &&
    (item.source === "pr_watch" ? canSendPrWatchFix : Boolean(onFillPrompt));
  const showOpenLink = Boolean(httpUrl && item.url);
  const showOpenFile = Boolean(!httpUrl && item.url && onOpenPath);
  const showRecheck = Boolean(!readOnly && onFillPrompt);
  const showFooter = showFixButton || showOpenLink || showOpenFile || showRecheck;

  const handleRecheck = () => {
    const lines = [
      t("chat.evidence.recheckPrompt", { label: item.label, key: item.key }),
      ...(item.url ? [`- ${item.url}`] : []),
    ];
    onFillPrompt?.(lines.join("\n"));
    onClose();
  };

  return (
    <div className="flex flex-col gap-2.5 text-xs">
      <div className="flex items-center justify-between gap-2">
        <span
          className={cn("evidence-pill max-w-48", statusClass(status, isStale))}
        >
          <EvidenceIcon
            status={status}
            kind={item.kind}
            url={item.url}
            stale={isStale}
          />
          <span className="truncate">{item.label}</span>
        </span>
        <span className="shrink-0 text-[11px] text-muted-foreground tabular-nums">
          {isStale
            ? t("chat.evidence.staleLabel", { defaultValue: "旧提交（已过期）" })
            : t(`chat.evidence.status.${status}`, { defaultValue: status })}
          {age ? ` · ${age}` : ""}
        </span>
      </div>

      {(forgeBadge || shortSha) && (
        <div className="flex flex-wrap items-center gap-1.5 text-[11px] text-muted-foreground">
          {forgeBadge && (
            <span className="rounded bg-muted px-1.5 py-0.5 font-medium text-foreground">
              {forgeBadge}
            </span>
          )}
          {item.repo && <span className="truncate">{item.repo}</span>}
          {shortSha && (
            <span className="font-mono text-[10.5px] tabular-nums">
              @{shortSha}
            </span>
          )}
        </div>
      )}

      {isStale && (
        <div className="rounded-md border border-dashed border-border bg-muted/40 px-2.5 py-1.5 text-[11px] leading-snug text-muted-foreground">
          {shortSuperseded
            ? t("chat.evidence.staleSuperseded", {
                sha: shortSha || "—",
                newSha: shortSuperseded,
                defaultValue:
                  "旧提交（已过期）：属于提交 {{sha}}，已被新提交 {{newSha}} 取代，不再代表当前代码状态。",
              })
            : t("chat.evidence.staleNotice", {
                defaultValue:
                  "旧提交（已过期）：代码已有新提交推送，此结果不再代表当前 HEAD 状态。",
              })}
        </div>
      )}

      {item.url && (
        <div
          className="truncate font-mono text-[10.5px] text-muted-foreground"
          title={item.url}
        >
          {item.url}
        </div>
      )}

      {item.summary && (
        <div className="max-h-36 overflow-y-auto whitespace-pre-wrap break-words rounded-md border border-border bg-muted/50 px-2.5 py-2 text-[11.5px] leading-relaxed text-foreground">
          {item.summary}
        </div>
      )}

      {remoteLocalhost && (
        <div className="rounded-md border border-(--status-attention)/30 bg-(--status-attention)/10 px-2.5 py-1.5 text-[11px] leading-snug text-(--status-attention)">
          {t("chat.evidence.remoteLocalhostNotice")}
        </div>
      )}

      {!readOnly && !isStale && (
        <ToggleGroup
          type="single"
          size="sm"
          variant="outline"
          value={status === "pending" ? "running" : status}
          onValueChange={(next) => void handleStatusChange(next)}
          disabled={updatingStatus || removing}
          className="w-full"
          aria-label={t("chat.evidence.statusLabel")}
        >
          {EDITABLE_STATUSES.map((entry) => (
            <ToggleGroupItem
              key={entry}
              value={entry}
              className={cn(
                "evidence-status-toggle h-6 flex-1 gap-1 px-1.5 text-[11px]",
                statusClass(entry),
              )}
            >
              <span
                className={cn("evidence-status-dot", statusClass(entry))}
                aria-hidden="true"
              />
              <span>{t(`chat.evidence.status.${entry}`)}</span>
            </ToggleGroupItem>
          ))}
        </ToggleGroup>
      )}

      <div className="flex items-center justify-between gap-2 text-[11px] text-muted-foreground">
        <span className="min-w-0 truncate">
          {item.source ? (
            <span className="mr-1.5 rounded bg-muted px-1 py-0.5 font-mono text-[10px]">
              {item.source}
            </span>
          ) : null}
          <span className="font-mono text-[10.5px] opacity-80">{item.key}</span>
        </span>
        {!readOnly && (
          <Button
            type="button"
            variant="ghost"
            size="xs"
            disabled={removing || updatingStatus}
            className="h-5 px-1.5 text-[11px] text-muted-foreground hover:text-destructive"
            onClick={() => void handleRemove()}
          >
            <Trash2 className="size-3" />
            <span>{t("chat.evidence.unpin")}</span>
          </Button>
        )}
      </div>

      {showFooter && (
        <div className="flex flex-wrap items-center gap-1.5 border-t border-border pt-2">
          {showFixButton && (
            <Button
              type="button"
              size="xs"
              className="h-6 px-2 text-[11px]"
              disabled={sendingFix}
              onClick={() => void handleFix()}
            >
              {sendingFix ? (
                <LoaderCircle className="size-3 animate-spin motion-reduce:animate-none" />
              ) : (
                <Wrench className="size-3" />
              )}
              <span>{t("chat.evidence.sendFix")}</span>
            </Button>
          )}
          {showOpenLink && item.url && (
            <Button
              asChild
              variant="outline"
              size="xs"
              className="h-6 px-2 text-[11px]"
            >
              <a
                href={item.url}
                target="_blank"
                rel="noopener noreferrer"
                onClick={onClose}
              >
                <ArrowUpRight className="size-3" />
                <span>{t("chat.evidence.openLink")}</span>
              </a>
            </Button>
          )}
          {showOpenFile && item.url && onOpenPath && (
            <Button
              type="button"
              variant="outline"
              size="xs"
              className="h-6 px-2 text-[11px]"
              onClick={() => {
                onOpenPath(item.url!);
                onClose();
              }}
            >
              <FileCode2 className="size-3" />
              <span>{t("chat.evidence.openFile")}</span>
            </Button>
          )}
          {showRecheck && (
            <Button
              type="button"
              variant="ghost"
              size="xs"
              className="h-6 px-2 text-[11px] text-muted-foreground"
              onClick={handleRecheck}
            >
              <RefreshCw className="size-3" />
              <span>{t("chat.evidence.recheck")}</span>
            </Button>
          )}
        </div>
      )}
    </div>
  );
}

function EvidencePill({
  item,
  sessionId,
  chatId,
  compact,
  readOnly,
  onFillPrompt,
  onOpenPath,
}: {
  item: SessionEvidence;
  sessionId: string;
  chatId?: string;
  compact?: boolean;
  readOnly?: boolean;
  onFillPrompt?: (text: string) => void;
  onOpenPath?: (path: string) => void;
}) {
  const { t } = useTranslation();
  const [open, setOpen] = useState(false);
  const isStale = Boolean(item.stale);
  const staleTag = t("chat.evidence.staleShort", { defaultValue: "旧提交" });
  const titleText = [
    item.label,
    isStale
      ? t("chat.evidence.staleLabel", { defaultValue: "旧提交（已过期）" })
      : "",
    item.headSha ? `@${item.headSha.slice(0, 7)}` : "",
    item.summary ?? "",
  ]
    .filter(Boolean)
    .join(" · ");
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        <button
          type="button"
          className={cn(
            "evidence-pill is-interactive",
            compact && "is-compact",
            statusClass(item.status, isStale),
          )}
          title={titleText}
          onClick={(e) => e.stopPropagation()}
        >
          <EvidenceIcon
            status={item.status}
            kind={item.kind}
            url={item.url}
            compact={compact}
            stale={isStale}
          />
          <span className={cn("truncate", compact ? "max-w-28" : "max-w-36")}>
            {item.label}
          </span>
          {isStale && (
            <span className="shrink-0 text-[10px] opacity-80">{staleTag}</span>
          )}
        </button>
      </PopoverTrigger>
      <PopoverContent
        align="start"
        sideOffset={6}
        className="w-76 p-3"
        onClick={(e) => e.stopPropagation()}
      >
        <EvidenceDetailBody
          item={item}
          sessionId={sessionId}
          chatId={chatId}
          readOnly={readOnly}
          onFillPrompt={onFillPrompt}
          onOpenPath={onOpenPath}
          onClose={() => setOpen(false)}
        />
      </PopoverContent>
    </Popover>
  );
}

export function SessionEvidencePills({
  evidences,
  sessionId,
  chatId,
  maxVisible = 3,
  compact = false,
  readOnly,
  onFillPrompt,
  onOpenPath,
}: {
  evidences?: readonly SessionEvidence[];
  sessionId: string;
  chatId?: string;
  maxVisible?: number;
  compact?: boolean;
  readOnly?: boolean;
  onFillPrompt?: (text: string) => void;
  onOpenPath?: (path: string) => void;
}) {
  const { t } = useTranslation();
  const [overflowOpen, setOverflowOpen] = useState(false);
  const [selectedKey, setSelectedKey] = useState<string>();
  const sorted = useMemo(() => sortSessionEvidences(evidences), [evidences]);
  if (sorted.length === 0) return null;

  const visible = maxVisible > 0 ? sorted.slice(0, maxVisible) : sorted;
  const hiddenCount = sorted.length - visible.length;
  const selectedItem =
    sorted.find((item) => item.key === selectedKey) ?? sorted[visible.length];

  return (
    <>
      {visible.map((item) => (
        <EvidencePill
          key={item.key}
          item={item}
          sessionId={sessionId}
          chatId={chatId}
          compact={compact}
          readOnly={readOnly}
          onFillPrompt={onFillPrompt}
          onOpenPath={onOpenPath}
        />
      ))}
      {hiddenCount > 0 && (
        <Popover
          open={overflowOpen}
          onOpenChange={(next) => {
            setOverflowOpen(next);
            if (!next) setSelectedKey(undefined);
          }}
        >
          <PopoverTrigger asChild>
            <button
              type="button"
              className={cn(
                "evidence-pill is-interactive tabular-nums",
                compact && "is-compact",
              )}
              title={t("chat.evidence.more", { count: hiddenCount })}
              onClick={(e) => e.stopPropagation()}
            >
              +{hiddenCount}
            </button>
          </PopoverTrigger>
          <PopoverContent
            align="start"
            sideOffset={6}
            className="w-80 p-3"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="mb-2.5 flex flex-wrap gap-1.5 border-b border-border pb-2">
              {sorted.map((item) => (
                <button
                  key={item.key}
                  type="button"
                  className={cn(
                    "evidence-pill is-interactive is-compact",
                    statusClass(item.status, item.stale),
                    selectedItem?.key === item.key && "is-selected",
                  )}
                  onClick={() => setSelectedKey(item.key)}
                >
                  <EvidenceIcon
                    status={item.status}
                    kind={item.kind}
                    url={item.url}
                    compact
                    stale={item.stale}
                  />
                  <span className="max-w-32 truncate">{item.label}</span>
                </button>
              ))}
            </div>
            {selectedItem && (
              <EvidenceDetailBody
                item={selectedItem}
                sessionId={sessionId}
                chatId={chatId}
                readOnly={readOnly}
                onFillPrompt={onFillPrompt}
                onOpenPath={onOpenPath}
                onClose={() => setOverflowOpen(false)}
              />
            )}
          </PopoverContent>
        </Popover>
      )}
    </>
  );
}

export function PinEvidencePopover({
  sessionId,
  chatId,
  trigger,
  align = "start",
}: {
  sessionId: string;
  chatId?: string;
  trigger?: ReactNode;
  align?: "start" | "center" | "end";
}) {
  const { t } = useTranslation();
  const host = useHost();
  const [open, setOpen] = useState(false);
  const [url, setUrl] = useState("");
  const [label, setLabel] = useState("");
  const [status, setStatus] = useState<EvidenceStatus>("info");
  const [summary, setSummary] = useState("");
  const [showSummary, setShowSummary] = useState(false);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");

  const derivedLabel = useMemo(() => deriveEvidenceLabel(url), [url]);
  const summaryVisible =
    showSummary || status === "failed" || summary.trim().length > 0;
  const canSubmit = Boolean(label.trim() || url.trim());

  const reset = () => {
    setUrl("");
    setLabel("");
    setStatus("info");
    setSummary("");
    setShowSummary(false);
    setError("");
  };

  const handleSubmit = async (event: FormEvent) => {
    event.preventDefault();
    const trimmedLabel = label.trim();
    const trimmedUrl = url.trim();
    if (!trimmedLabel && !trimmedUrl) {
      setError(t("chat.evidence.labelRequired"));
      return;
    }
    setSaving(true);
    setError("");
    try {
      await upsertSessionEvidence(
        sessionId,
        chatId,
        {
          label: trimmedLabel,
          url: trimmedUrl || undefined,
          status,
          summary: summary.trim() || undefined,
        },
        host.client,
      );
      reset();
      setOpen(false);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setSaving(false);
    }
  };

  return (
    <Popover
      open={open}
      onOpenChange={(next) => {
        setOpen(next);
        if (!next) setError("");
      }}
    >
      <PopoverTrigger asChild>
        {trigger ?? (
          <button
            type="button"
            className="evidence-pill-add"
            title={t("chat.evidence.pinTitle")}
            aria-label={t("chat.evidence.pinTitle")}
          >
            <Plus className="size-3.5 shrink-0" aria-hidden="true" />
          </button>
        )}
      </PopoverTrigger>
      <PopoverContent align={align} sideOffset={6} className="w-80 p-3">
        <form
          onSubmit={(e) => void handleSubmit(e)}
          className="flex flex-col gap-2.5"
        >
          <div className="flex items-center justify-between gap-2">
            <span className="flex items-center gap-1.5 text-xs font-medium text-foreground">
              <BookmarkPlus className="size-3.5 text-muted-foreground" />
              <span>{t("chat.evidence.pinButton")}</span>
            </span>
            <span className="text-[11px] text-muted-foreground">
              {t("chat.evidence.eitherRequiredHint")}
            </span>
          </div>

          <Input
            value={url}
            onChange={(e) => setUrl(e.target.value)}
            placeholder={t("chat.evidence.urlPlaceholder")}
            autoFocus
            className="h-8 font-mono text-xs"
          />

          <Input
            value={label}
            onChange={(e) => setLabel(e.target.value)}
            placeholder={
              derivedLabel
                ? t("chat.evidence.labelAutoPlaceholder", {
                    label: derivedLabel,
                  })
                : t("chat.evidence.labelPlaceholder")
            }
            maxLength={80}
            className="h-8 text-xs"
          />

          <ToggleGroup
            type="single"
            size="sm"
            variant="outline"
            value={status}
            onValueChange={(next) => {
              if (next) setStatus(next as EvidenceStatus);
            }}
            className="w-full"
            aria-label={t("chat.evidence.statusLabel")}
          >
            {EDITABLE_STATUSES.map((entry) => (
              <ToggleGroupItem
                key={entry}
                value={entry}
                className={cn(
                  "evidence-status-toggle h-6.5 flex-1 gap-1 px-1.5 text-[11px]",
                  statusClass(entry),
                )}
              >
                <span
                  className={cn("evidence-status-dot", statusClass(entry))}
                  aria-hidden="true"
                />
                <span>{t(`chat.evidence.status.${entry}`)}</span>
              </ToggleGroupItem>
            ))}
          </ToggleGroup>

          {summaryVisible ? (
            <Textarea
              value={summary}
              onChange={(e) => setSummary(e.target.value)}
              placeholder={
                status === "failed"
                  ? t("chat.evidence.failedSummaryPlaceholder")
                  : t("chat.evidence.summaryPlaceholder")
              }
              rows={2}
              maxLength={1000}
              className="min-h-14 resize-none text-xs"
            />
          ) : (
            <button
              type="button"
              className="inline-flex w-fit items-center gap-1 rounded px-1 py-0.5 text-[11px] text-muted-foreground transition-colors hover:bg-(--control-hover) hover:text-foreground focus-visible:bg-(--control-focus) focus-visible:text-foreground"
              onClick={() => setShowSummary(true)}
            >
              <Plus className="size-3" aria-hidden="true" />
              <span>{t("chat.evidence.addSummary")}</span>
            </button>
          )}

          {error && (
            <p className="text-[11px] text-destructive" role="alert">
              {error}
            </p>
          )}

          <div className="flex items-center justify-end gap-1.5 pt-0.5">
            <Button
              type="button"
              variant="ghost"
              size="xs"
              onClick={() => setOpen(false)}
            >
              {t("common.cancel")}
            </Button>
            <Button type="submit" size="xs" disabled={saving || !canSubmit}>
              {saving ? t("common.saving") : t("chat.evidence.save")}
            </Button>
          </div>
        </form>
      </PopoverContent>
    </Popover>
  );
}
