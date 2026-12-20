import {
  lazy,
  Suspense,
  useEffect,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent,
} from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import {
  ArrowUpRight,
  Check,
  ChevronDown,
  ChevronRight,
  FolderOpen,
  Pencil,
  Play,
  RotateCcw,
  Undo2,
  X,
} from "lucide-react";
import { toast } from "sonner";
import {
  MaxAgentMemoryBytes,
  type AgentMemory,
  type AgentMemoryUpdate,
  type Automation,
  type MemoryAutoUpdateAction,
  type MemoryIgnoredRemove,
  type MemorySuggestion,
  type MemorySuggestionAction,
} from "@/api/types.gen";
import { useHost } from "@/api/hostContext";
import { Dialogs } from "@/api/desktop";
import { Loading } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import {
  automationInputFromPlan,
  automationPath,
  automationsQuery,
  triggerLabel,
} from "@/features/automations/automationsQuery";
import {
  buildMemoryReviewAutomation,
  findAgentMemoryReviewAutomation,
  memoryReviewModeFields,
  nextPromptForMemoryReviewSwitch,
  presetModeFromAutomation,
  type MemoryReviewPresetMode,
} from "./memoryReviewPreset";
import { cn } from "@/lib/utils";

const FileEditor = lazy(() => import("@/features/files/Editor"));

const utf8Encoder = new TextEncoder();

function utf8ByteLength(text: string): number {
  return utf8Encoder.encode(text).length;
}

function formatMemorySize(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  const kb = bytes / 1024;
  return bytes % 1024 === 0 ? `${kb.toFixed(0)} KB` : `${kb.toFixed(1)} KB`;
}

function parentDirectory(filePath: string): string {
  const trimmed = filePath.replace(/[\\/]+$/, "");
  const sep = Math.max(trimmed.lastIndexOf("/"), trimmed.lastIndexOf("\\"));
  if (sep <= 0) return "";
  return trimmed.slice(0, sep);
}

function useDocumentDark(): boolean {
  const [dark, setDark] = useState(
    () =>
      typeof document !== "undefined" &&
      document.documentElement.classList.contains("dark"),
  );
  useEffect(() => {
    const root = document.documentElement;
    const sync = () => setDark(root.classList.contains("dark"));
    sync();
    const observer = new MutationObserver(sync);
    observer.observe(root, { attributes: true, attributeFilter: ["class"] });
    return () => observer.disconnect();
  }, []);
  return dark;
}

function formatShortTimestamp(iso: string | undefined, locale: string): string {
  if (!iso) return "";
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return "";
  return new Intl.DateTimeFormat(locale, {
    month: "short",
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit",
  }).format(date);
}

const REVIEW_MODES: readonly MemoryReviewPresetMode[] = [
  "review",
  "auto",
  "silent",
];

export type AgentMemoryPatch = {
  memoryEnabled?: boolean;
  memoryIsolateExternal?: boolean;
  disableNativeMemory?: boolean;
};

export function AgentMemoryCard({
  agentId,
  agentName,
  nodeId,
  creating = false,
  disabled = false,
  readOnly = false,
  desktop = false,
  memoryEnabled,
  memoryIsolateExternal,
  disableNativeMemory,
  onChange,
  onOpenAutomation,
  onOpenSession,
  fetchMemory,
  saveMemory,
  postMemory,
  className,
}: {
  agentId?: string;
  agentName?: string;
  nodeId?: string;
  creating?: boolean;
  disabled?: boolean;
  readOnly?: boolean;
  desktop?: boolean;
  memoryEnabled: boolean;
  memoryIsolateExternal: boolean;
  disableNativeMemory: boolean;
  onChange: (patch: AgentMemoryPatch) => void;
  onOpenAutomation?: (automationId: string) => void;
  onOpenSession?: (target: {
    chatId: string;
    sessionId: string;
    runId?: string;
    title?: string;
  }) => void;
  fetchMemory?: () => Promise<AgentMemory>;
  saveMemory?: (body: AgentMemoryUpdate) => Promise<AgentMemory>;
  postMemory?: (subpath: string, body: unknown) => Promise<AgentMemory>;
  className?: string;
}) {
  const { t, i18n } = useTranslation();
  const host = useHost();
  const queryClient = host.client;
  const dark = useDocumentDark();
  const [editorOpen, setEditorOpen] = useState(false);
  const [draft, setDraft] = useState("");
  const [baseContent, setBaseContent] = useState("");
  const [remoteUpdated, setRemoteUpdated] = useState(false);
  const [selectedReviewMode, setSelectedReviewMode] =
    useState<MemoryReviewPresetMode>("review");
  const [editingSuggestionId, setEditingSuggestionId] = useState<string | null>(
    null,
  );
  const [editingSuggestionText, setEditingSuggestionText] = useState("");
  const [ignoredOpen, setIgnoredOpen] = useState(false);
  const dirtyRef = useRef(false);
  const queryKey = useMemo(
    () => ["agent-memory", nodeId ?? "", agentId ?? ""] as const,
    [agentId, nodeId],
  );
  const canLoad = !creating && !!agentId;
  const canManageReview = canLoad && !nodeId && !host.isRemote && !!onOpenAutomation;
  const memoryBasePath = agentId
    ? nodeId
      ? `/nodes/${encodeURIComponent(nodeId)}/agents/${encodeURIComponent(agentId)}/memory`
      : `/agents/${encodeURIComponent(agentId)}/memory`
    : "";
  const memoryPost = (subpath: string, body: unknown) =>
    postMemory
      ? postMemory(subpath, body)
      : host.api<AgentMemory>(`${memoryBasePath}${subpath}`, body, "POST");
  const memoryQuery = useQuery({
    queryKey,
    enabled: canLoad,
    queryFn: ({ signal }) =>
      fetchMemory
        ? fetchMemory()
        : host.api<AgentMemory>(memoryBasePath, undefined, undefined, signal),
    retry: false,
  });
  const automationsListQuery = useQuery({
    ...automationsQuery,
    enabled: canManageReview,
    retry: false,
  });
  const reviewPlan = useMemo(
    () => findAgentMemoryReviewAutomation(automationsListQuery.data, agentId),
    [agentId, automationsListQuery.data],
  );
  const activeReviewMode: MemoryReviewPresetMode = reviewPlan
    ? presetModeFromAutomation(reviewPlan)
    : selectedReviewMode;

  const maxBytes = memoryQuery.data?.maxBytes ?? MaxAgentMemoryBytes;
  const storedContent = memoryQuery.data?.content ?? "";
  const storedBytes = memoryQuery.data?.bytes ?? 0;
  const storedTruncated =
    !!memoryQuery.data?.truncated || storedBytes > maxBytes;
  const storedPct = Math.min(100, Math.round((storedBytes / maxBytes) * 100));
  const pendingSuggestions = memoryQuery.data?.pending ?? [];
  const ignoredEntries = memoryQuery.data?.ignored ?? [];
  const lastAutoUpdate = memoryQuery.data?.lastAutoUpdate;
  const lastReviewedLabel = formatShortTimestamp(
    memoryQuery.data?.lastReviewedAt,
    i18n.language,
  );
  const isZh = i18n.language.toLowerCase().startsWith("zh");

  const dirty = draft !== baseContent;
  dirtyRef.current = dirty;
  const draftBytes = useMemo(() => utf8ByteLength(draft), [draft]);
  const draftOverLimit = draftBytes > maxBytes;
  const editorReadOnly = readOnly || disabled;

  useEffect(() => {
    if (!editorOpen || !memoryQuery.data) return;
    if (memoryQuery.data.content === baseContent) {
      setRemoteUpdated(false);
      return;
    }
    if (!dirtyRef.current) {
      setDraft(memoryQuery.data.content);
      setBaseContent(memoryQuery.data.content);
      setRemoteUpdated(false);
    } else {
      setRemoteUpdated(true);
    }
  }, [baseContent, editorOpen, memoryQuery.data]);

  const openEditor = () => {
    const current = memoryQuery.data?.content ?? "";
    setDraft(current);
    setBaseContent(current);
    setRemoteUpdated(false);
    setEditorOpen(true);
    if (canLoad) {
      void memoryQuery.refetch();
    }
  };

  const saveMutation = useMutation({
    mutationFn: (content: string) =>
      saveMemory
        ? saveMemory({ content })
        : host.api<AgentMemory>(
            nodeId
              ? `/nodes/${encodeURIComponent(nodeId)}/agents/${encodeURIComponent(agentId!)}/memory`
              : `/agents/${encodeURIComponent(agentId!)}/memory`,
            { content } satisfies AgentMemoryUpdate,
            "PUT",
          ),
    onSuccess: (saved) => {
      queryClient.setQueryData<AgentMemory>(queryKey, saved);
      setDraft(saved.content);
      setBaseContent(saved.content);
      setRemoteUpdated(false);
      toast.success(t("profile.memorySaved"));
    },
    onError: (error) => {
      toast.error(t("profile.memorySaveError"), {
        description: error.message,
      });
    },
  });

  const openFolderMutation = useMutation({
    mutationFn: (dir: string) => Dialogs.openDirectory(dir),
    onError: (error) => {
      toast.error(t("profile.directoryOpenError"), {
        description: error.message,
      });
    },
  });

  const createReviewMutation = useMutation({
    mutationFn: (mode: MemoryReviewPresetMode) =>
      host.api<Automation>(
        automationPath,
        buildMemoryReviewAutomation(agentId!, agentName, mode, isZh),
        "POST",
      ),
    onSuccess: (created) => {
      queryClient.setQueryData<Automation[]>(
        automationsQuery.queryKey,
        (cached) => (cached ? [created, ...cached] : [created]),
      );
      void queryClient.invalidateQueries({ queryKey: ["automations"] });
      toast.success(t("profile.memoryReviewEnabled"));
    },
    onError: (error) => {
      toast.error(error.message);
    },
  });

  const updateReviewModeMutation = useMutation({
    mutationFn: ({
      plan,
      mode,
    }: {
      plan: Automation;
      mode: MemoryReviewPresetMode;
    }) => {
      const fields = memoryReviewModeFields(mode);
      const prevMode: "review" | "auto" =
        plan.memoryReview === "auto" ? "auto" : "review";
      const input = automationInputFromPlan(plan, {
        ...fields,
        prompt: nextPromptForMemoryReviewSwitch(
          plan.prompt,
          prevMode,
          fields.memoryReview,
          isZh,
        ),
      });
      return host.api<Automation>(`${automationPath}/${plan.id}`, input, "PUT");
    },
    onSuccess: (saved) => {
      queryClient.setQueryData<Automation[]>(
        automationsQuery.queryKey,
        (cached) =>
          cached?.map((item) =>
            item.id === saved.id ? { ...item, ...saved } : item,
          ),
      );
      toast.success(t("profile.memoryReviewUpdated"));
    },
    onError: (error) => {
      toast.error(error.message);
    },
  });

  const runReviewNowMutation = useMutation({
    mutationFn: (planId: string) =>
      host.api(
        `${automationPath}/${encodeURIComponent(planId)}/run`,
        { commandId: crypto.randomUUID() },
        "POST",
      ),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["automations"] });
      toast.success(t("profile.memoryReviewStarted"));
    },
    onError: (error) => {
      toast.error(error.message);
    },
  });

  const resolveSuggestionMutation = useMutation({
    mutationFn: ({
      suggestionId,
      body,
    }: {
      suggestionId: string;
      body: MemorySuggestionAction;
    }) =>
      memoryPost(
        `/suggestions/${encodeURIComponent(suggestionId)}`,
        body,
      ),
    onSuccess: (saved, vars) => {
      queryClient.setQueryData<AgentMemory>(queryKey, saved);
      if (editingSuggestionId === vars.suggestionId) {
        setEditingSuggestionId(null);
        setEditingSuggestionText("");
      }
      toast.success(
        vars.body.action === "accept"
          ? t("profile.memorySuggestionApplied")
          : t("profile.memorySuggestionIgnored"),
      );
    },
    onError: (error) => {
      toast.error(error.message);
    },
  });

  const removeIgnoredMutation = useMutation({
    mutationFn: (text: string) =>
      memoryPost("/ignored/remove", { text } satisfies MemoryIgnoredRemove),
    onSuccess: (saved) => {
      queryClient.setQueryData<AgentMemory>(queryKey, saved);
      toast.success(t("profile.memoryIgnoredRestored"));
    },
    onError: (error) => {
      toast.error(error.message);
    },
  });

  const autoUpdateActionMutation = useMutation({
    mutationFn: (body: MemoryAutoUpdateAction) =>
      memoryPost("/auto-update", body),
    onSuccess: (saved, body) => {
      queryClient.setQueryData<AgentMemory>(queryKey, saved);
      if (body.action === "undo") {
        toast.success(t("profile.memoryAutoUpdateUndone"));
      } else if (body.action === "remove_line") {
        toast.success(t("profile.memoryAutoUpdateLineRemoved"));
      }
    },
    onError: (error) => {
      toast.error(error.message);
    },
  });

  const startEditSuggestion = (sug: MemorySuggestion) => {
    setEditingSuggestionId(sug.id);
    setEditingSuggestionText(sug.text);
  };

  const handleReviewModeChange = (value: string) => {
    if (value !== "review" && value !== "auto" && value !== "silent") return;
    if (reviewPlan) {
      if (value === activeReviewMode || updateReviewModeMutation.isPending) {
        return;
      }
      updateReviewModeMutation.mutate({ plan: reviewPlan, mode: value });
    } else {
      setSelectedReviewMode(value);
    }
  };

  const handleSave = () => {
    if (editorReadOnly || !dirty || draftOverLimit || saveMutation.isPending) {
      return;
    }
    saveMutation.mutate(draft);
  };

  const handleDialogKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    if (
      (event.metaKey || event.ctrlKey) &&
      event.key.toLowerCase() === "s" &&
      !event.altKey &&
      !event.shiftKey
    ) {
      event.preventDefault();
      handleSave();
    }
  };

  const memoryDir =
    desktop && !nodeId && !host.isRemote && memoryQuery.data?.path && storedBytes > 0
      ? parentDirectory(memoryQuery.data.path)
      : "";

  const meterTone =
    storedBytes > maxBytes
      ? "bg-destructive"
      : storedPct >= 85
        ? "bg-(--status-attention)"
        : "bg-foreground/45";

  return (
    <>
      <div className={cn("profile-panel panel-surface", className)}>
        <div className="profile-panel-row is-responsive">
          <div className="profile-row-copy">
            <span className="profile-row-label">{t("profile.memoryTitle")}</span>
            <span className="profile-note">{t("profile.memoryHint")}</span>
          </div>
          <Switch
            checked={memoryEnabled}
            disabled={disabled}
            aria-label={t("profile.memoryTitle")}
            onCheckedChange={(checked) => onChange({ memoryEnabled: checked })}
          />
        </div>

        <div className="profile-panel-block">
          {canLoad ? (
            <div className="flex flex-col gap-2.5">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex items-center gap-2 text-[12.5px]">
                  <span className="font-mono font-medium text-foreground">
                    {t("profile.memoryFileLabel")}
                  </span>
                  <span className="tabular-nums text-muted-foreground">
                    {memoryQuery.isLoading
                      ? "…"
                      : storedBytes === 0
                        ? t("profile.memoryEmpty")
                        : t("profile.memoryUsage", {
                            used: formatMemorySize(storedBytes),
                            limit: formatMemorySize(maxBytes),
                          })}
                  </span>
                </div>
                <div className="flex items-center gap-1.5">
                  {memoryDir && (
                    <Button
                      type="button"
                      variant="ghost"
                      size="xs"
                      className="text-muted-foreground"
                      disabled={openFolderMutation.isPending}
                      onClick={() => openFolderMutation.mutate(memoryDir)}
                    >
                      <FolderOpen className="size-3.5" />
                      {t("profile.memoryOpenFolder")}
                    </Button>
                  )}
                  <Button
                    type="button"
                    variant="outline"
                    size="xs"
                    disabled={memoryQuery.isLoading}
                    onClick={openEditor}
                  >
                    <Pencil className="size-3.5" />
                    {editorReadOnly
                      ? t("profile.memoryView")
                      : t("profile.memoryEdit")}
                  </Button>
                </div>
              </div>
              <div
                className="h-1 w-full overflow-hidden rounded-full bg-muted"
                role="progressbar"
                aria-valuenow={storedBytes}
                aria-valuemin={0}
                aria-valuemax={maxBytes}
                aria-label={t("profile.memoryFileLabel")}
              >
                <div
                  className={cn(
                    "h-full rounded-full transition-[width] duration-150",
                    meterTone,
                  )}
                  style={{ width: `${storedPct}%` }}
                />
              </div>
              {storedTruncated && (
                <p className="text-[12px] text-destructive">
                  {t("profile.memoryTruncatedWarning", {
                    limit: formatMemorySize(maxBytes),
                  })}
                </p>
              )}
              {memoryQuery.isError && (
                <p className="text-[12px] text-muted-foreground">
                  {t("profile.memoryLoadError")}
                  {memoryQuery.error instanceof Error &&
                  memoryQuery.error.message
                    ? `：${memoryQuery.error.message}`
                    : ""}
                </p>
              )}
            </div>
          ) : (
            <p className="text-[12px] text-muted-foreground">
              {t("profile.memoryCreateHint")}
            </p>
          )}
        </div>

        {canManageReview && (
          <div className="profile-panel-block">
            <div className="flex flex-col gap-2.5">
              <div className="flex flex-wrap items-start justify-between gap-2">
                <div className="profile-row-copy">
                  <span className="profile-row-label">
                    {t("profile.memoryReviewTitle")}
                  </span>
                  <span className="profile-note">
                    {reviewPlan
                      ? [
                          triggerLabel(reviewPlan, t),
                          !reviewPlan.enabled
                            ? t("profile.memoryReviewPaused")
                            : "",
                          lastReviewedLabel
                            ? t("profile.memoryReviewLastAt", {
                                time: lastReviewedLabel,
                              })
                            : "",
                        ]
                          .filter(Boolean)
                          .join(" · ")
                      : `${t("profile.memoryReviewScheduleDefault")} · ${t("profile.memoryReviewHint")}`}
                  </span>
                </div>
                <div className="flex items-center gap-1.5">
                  {reviewPlan ? (
                    <>
                      <Button
                        type="button"
                        variant="ghost"
                        size="xs"
                        className="text-muted-foreground"
                        disabled={
                          editorReadOnly ||
                          !memoryEnabled ||
                          runReviewNowMutation.isPending
                        }
                        onClick={() => runReviewNowMutation.mutate(reviewPlan.id)}
                      >
                        <Play className="size-3" />
                        {t("profile.memoryReviewRunNow")}
                      </Button>
                      {onOpenAutomation && (
                        <Button
                          type="button"
                          variant="outline"
                          size="xs"
                          onClick={() => onOpenAutomation(reviewPlan.id)}
                        >
                          {t("profile.memoryReviewManage")}
                          <ArrowUpRight className="size-3" />
                        </Button>
                      )}
                    </>
                  ) : (
                    <Button
                      type="button"
                      variant="outline"
                      size="xs"
                      disabled={
                        editorReadOnly ||
                        !memoryEnabled ||
                        automationsListQuery.isLoading ||
                        createReviewMutation.isPending
                      }
                      onClick={() =>
                        createReviewMutation.mutate(selectedReviewMode)
                      }
                    >
                      {t("profile.memoryReviewEnable")}
                    </Button>
                  )}
                </div>
              </div>
              <ToggleGroup
                type="single"
                variant="segmented"
                size="sm"
                value={activeReviewMode}
                disabled={
                  editorReadOnly ||
                  !memoryEnabled ||
                  createReviewMutation.isPending ||
                  updateReviewModeMutation.isPending
                }
                aria-label={t("profile.memoryReviewTitle")}
                onValueChange={handleReviewModeChange}
                className="w-fit flex-wrap"
              >
                {REVIEW_MODES.map((mode) => (
                  <ToggleGroupItem key={mode} value={mode}>
                    {t(`profile.memoryReviewMode.${mode}`)}
                  </ToggleGroupItem>
                ))}
              </ToggleGroup>
            </div>
          </div>
        )}

        {canLoad && pendingSuggestions.length > 0 && (
          <div className="profile-panel-block">
            <div className="flex flex-col gap-2">
              <span className="text-[12.5px] font-medium text-foreground tabular-nums">
                {t("profile.memoryPendingTitle", {
                  count: pendingSuggestions.length,
                })}
              </span>
              <ul className="flex flex-col gap-1.5">
                {pendingSuggestions.map((sug) => {
                  const isEditing = editingSuggestionId === sug.id;
                  const isRemoval = sug.action === "replace" && !sug.text;
                  const sign =
                    sug.action === "replace" ? (isRemoval ? "−" : "~") : "+";
                  const canJump =
                    !!onOpenSession && !!sug.chatId && !!sug.sessionId;
                  const busyItem = resolveSuggestionMutation.isPending;
                  return (
                    <li
                      key={sug.id}
                      className="flex flex-col gap-1.5 rounded-md border border-border bg-muted/30 px-2.5 py-2 text-[12.5px]"
                    >
                      <div className="flex items-start gap-2">
                        <span
                          aria-hidden="true"
                          className="mt-0.5 w-3 shrink-0 font-mono text-[12px] text-muted-foreground"
                        >
                          {sign}
                        </span>
                        <div className="min-w-0 flex-1 space-y-1">
                          {sug.action === "replace" && sug.oldText && (
                            <p className="break-words text-[12px] text-muted-foreground line-through">
                              {sug.oldText}
                            </p>
                          )}
                          {isEditing ? (
                            <Input
                              value={editingSuggestionText}
                              onChange={(event) =>
                                setEditingSuggestionText(event.target.value)
                              }
                              onKeyDown={(event) => {
                                if (event.key === "Enter") {
                                  event.preventDefault();
                                  resolveSuggestionMutation.mutate({
                                    suggestionId: sug.id,
                                    body: {
                                      action: "accept",
                                      text: editingSuggestionText,
                                    },
                                  });
                                } else if (event.key === "Escape") {
                                  setEditingSuggestionId(null);
                                  setEditingSuggestionText("");
                                }
                              }}
                              className="h-7 text-[12.5px]"
                              autoFocus
                            />
                          ) : (
                            <p className="break-words text-foreground leading-snug">
                              {isRemoval
                                ? t("profile.memorySuggestionRemoveLabel")
                                : sug.text}
                            </p>
                          )}
                          {(sug.reason || canJump) && (
                            <div className="flex flex-wrap items-center gap-x-2 gap-y-0.5 text-[11.5px] text-muted-foreground">
                              {sug.reason && (
                                <span className="break-words">{sug.reason}</span>
                              )}
                              {canJump && (
                                <button
                                  type="button"
                                  className="inline-flex items-center gap-0.5 text-muted-foreground underline-offset-2 outline-none hover:text-foreground hover:underline focus:outline-none focus-visible:text-foreground focus-visible:underline focus-visible:outline-none"
                                  onClick={() =>
                                    onOpenSession!({
                                      chatId: sug.chatId!,
                                      sessionId: sug.sessionId!,
                                      runId: sug.runId,
                                      title: sug.sessionTitle,
                                    })
                                  }
                                >
                                  <span>
                                    {sug.sessionTitle
                                      ? t("profile.memorySuggestionSource", {
                                          title: sug.sessionTitle,
                                        })
                                      : t(
                                          "profile.memorySuggestionSourceFallback",
                                        )}
                                  </span>
                                  <ArrowUpRight className="size-3" />
                                </button>
                              )}
                            </div>
                          )}
                        </div>
                      </div>
                      {!editorReadOnly && (
                        <div className="flex items-center justify-end gap-1">
                          {isEditing ? (
                            <>
                              <Button
                                type="button"
                                variant="ghost"
                                size="xs"
                                disabled={busyItem}
                                onClick={() => {
                                  setEditingSuggestionId(null);
                                  setEditingSuggestionText("");
                                }}
                              >
                                {t("common.cancel")}
                              </Button>
                              <Button
                                type="button"
                                variant="default"
                                size="xs"
                                disabled={
                                  busyItem ||
                                  (sug.action === "add" &&
                                    !editingSuggestionText.trim())
                                }
                                onClick={() =>
                                  resolveSuggestionMutation.mutate({
                                    suggestionId: sug.id,
                                    body: {
                                      action: "accept",
                                      text: editingSuggestionText,
                                    },
                                  })
                                }
                              >
                                {t("profile.memorySuggestionSaveApply")}
                              </Button>
                            </>
                          ) : (
                            <>
                              <Button
                                type="button"
                                variant="ghost"
                                size="xs"
                                className="text-muted-foreground"
                                disabled={busyItem}
                                onClick={() =>
                                  resolveSuggestionMutation.mutate({
                                    suggestionId: sug.id,
                                    body: { action: "dismiss" },
                                  })
                                }
                              >
                                {t("profile.memorySuggestionIgnore")}
                              </Button>
                              {!isRemoval && (
                                <Button
                                  type="button"
                                  variant="ghost"
                                  size="xs"
                                  className="text-muted-foreground"
                                  aria-label={t("profile.memorySuggestionEdit")}
                                  disabled={busyItem || !memoryEnabled}
                                  onClick={() => startEditSuggestion(sug)}
                                >
                                  <Pencil className="size-3" />
                                </Button>
                              )}
                              <Button
                                type="button"
                                variant="outline"
                                size="xs"
                                disabled={busyItem || !memoryEnabled}
                                onClick={() =>
                                  resolveSuggestionMutation.mutate({
                                    suggestionId: sug.id,
                                    body: { action: "accept" },
                                  })
                                }
                              >
                                <Check className="size-3" />
                                {t("profile.memorySuggestionAccept")}
                              </Button>
                            </>
                          )}
                        </div>
                      )}
                    </li>
                  );
                })}
              </ul>
            </div>
          </div>
        )}

        {canLoad && lastAutoUpdate && (
          <div className="profile-panel-block">
            <div className="flex flex-col gap-2">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex flex-wrap items-center gap-2 text-[12.5px]">
                  <span className="font-medium text-foreground">
                    {t("profile.memoryAutoUpdateTitle")}
                  </span>
                  <span className="font-mono text-[11.5px] tabular-nums text-muted-foreground">
                    {t("profile.memoryAutoUpdateStats", {
                      added: lastAutoUpdate.addedLines?.length ?? 0,
                      removed: lastAutoUpdate.removedLines?.length ?? 0,
                    })}
                  </span>
                  {lastAutoUpdate.updatedAt && (
                    <span className="text-[11.5px] text-muted-foreground">
                      {formatShortTimestamp(
                        lastAutoUpdate.updatedAt,
                        i18n.language,
                      )}
                    </span>
                  )}
                </div>
                {!editorReadOnly && (
                  <div className="flex items-center gap-1">
                    <Button
                      type="button"
                      variant="ghost"
                      size="xs"
                      className="text-muted-foreground"
                      disabled={autoUpdateActionMutation.isPending}
                      onClick={() =>
                        autoUpdateActionMutation.mutate({ action: "undo" })
                      }
                    >
                      <Undo2 className="size-3" />
                      {t("profile.memoryAutoUpdateUndo")}
                    </Button>
                    <Button
                      type="button"
                      variant="ghost"
                      size="xs"
                      className="text-muted-foreground"
                      disabled={autoUpdateActionMutation.isPending}
                      onClick={() =>
                        autoUpdateActionMutation.mutate({ action: "dismiss" })
                      }
                    >
                      {t("profile.memoryAutoUpdateDismiss")}
                    </Button>
                  </div>
                )}
              </div>
              {!!lastAutoUpdate.addedLines?.length && (
                <ul className="flex flex-col gap-1">
                  {lastAutoUpdate.addedLines.map((line) => (
                    <li
                      key={`add:${line}`}
                      className="flex items-center justify-between gap-2 rounded-md border border-border/70 bg-muted/25 px-2.5 py-1.5 text-[12px]"
                    >
                      <span className="min-w-0 flex-1 break-words text-foreground">
                        <span
                          aria-hidden="true"
                          className="mr-1.5 font-mono text-muted-foreground"
                        >
                          +
                        </span>
                        {line}
                      </span>
                      {!editorReadOnly && (
                        <Button
                          type="button"
                          variant="ghost"
                          size="xs"
                          className="shrink-0 text-muted-foreground"
                          disabled={autoUpdateActionMutation.isPending}
                          onClick={() =>
                            autoUpdateActionMutation.mutate({
                              action: "remove_line",
                              line,
                              ignore: true,
                            })
                          }
                        >
                          {t("profile.memoryAutoUpdateRemoveIgnore")}
                        </Button>
                      )}
                    </li>
                  ))}
                </ul>
              )}
              {!!lastAutoUpdate.removedLines?.length && (
                <ul className="flex flex-col gap-1">
                  {lastAutoUpdate.removedLines.map((line) => (
                    <li
                      key={`rm:${line}`}
                      className="break-words px-2.5 py-0.5 text-[12px] text-muted-foreground line-through"
                    >
                      <span aria-hidden="true" className="mr-1.5 font-mono">
                        −
                      </span>
                      {line}
                    </li>
                  ))}
                </ul>
              )}
            </div>
          </div>
        )}

        {canLoad && ignoredEntries.length > 0 && (
          <div className="profile-panel-block">
            <div className="flex flex-col gap-2">
              <button
                type="button"
                aria-expanded={ignoredOpen}
                className="flex w-full items-center justify-between gap-2 text-left text-[12.5px] text-muted-foreground outline-none hover:text-foreground focus:outline-none focus-visible:text-foreground focus-visible:outline-none"
                onClick={() => setIgnoredOpen((open) => !open)}
              >
                <span className="inline-flex items-center gap-1.5 font-medium tabular-nums">
                  {ignoredOpen ? (
                    <ChevronDown className="size-3.5" />
                  ) : (
                    <ChevronRight className="size-3.5" />
                  )}
                  {t("profile.memoryIgnoredTitle", {
                    count: ignoredEntries.length,
                  })}
                </span>
              </button>
              {ignoredOpen && (
                <div className="flex flex-col gap-1.5">
                  <p className="text-[11.5px] text-muted-foreground">
                    {t("profile.memoryIgnoredHint")}
                  </p>
                  <ul className="flex flex-col gap-1">
                    {ignoredEntries.map((item) => (
                      <li
                        key={item}
                        className="flex items-center justify-between gap-2 rounded-md border border-border/70 px-2.5 py-1.5 text-[12px] text-muted-foreground"
                      >
                        <span className="min-w-0 flex-1 break-words">
                          {item}
                        </span>
                        {!editorReadOnly && (
                          <Button
                            type="button"
                            variant="ghost"
                            size="xs"
                            className="shrink-0 text-muted-foreground"
                            aria-label={t("profile.memoryIgnoredRestore")}
                            disabled={removeIgnoredMutation.isPending}
                            onClick={() => removeIgnoredMutation.mutate(item)}
                          >
                            <X className="size-3" />
                          </Button>
                        )}
                      </li>
                    ))}
                  </ul>
                </div>
              )}
            </div>
          </div>
        )}

        <div className="profile-panel-row is-responsive">
          <div className="profile-row-copy">
            <span className="profile-row-label">
              {t("profile.memoryIsolateExternal")}
            </span>
            <span className="profile-note">
              {t("profile.memoryIsolateExternalHint")}
            </span>
          </div>
          <Switch
            checked={memoryIsolateExternal}
            disabled={disabled || !memoryEnabled}
            aria-label={t("profile.memoryIsolateExternal")}
            onCheckedChange={(checked) =>
              onChange({ memoryIsolateExternal: checked })
            }
          />
        </div>

        <div className="profile-panel-row is-responsive">
          <div className="profile-row-copy">
            <span className="profile-row-label">
              {t("profile.memoryDisableNative")}
            </span>
            <span className="profile-note">
              {t("profile.memoryDisableNativeHint")}
            </span>
          </div>
          <Switch
            checked={disableNativeMemory}
            disabled={disabled}
            aria-label={t("profile.memoryDisableNative")}
            onCheckedChange={(checked) =>
              onChange({ disableNativeMemory: checked })
            }
          />
        </div>
      </div>

      <Dialog open={editorOpen} onOpenChange={setEditorOpen}>
        <DialogContent
          className="sm:max-w-2xl"
          onKeyDown={handleDialogKeyDown}
        >
          <DialogHeader>
            <div className="flex flex-wrap items-center justify-between gap-2 pr-6">
              <DialogTitle className="font-mono text-[15px]">
                {t("profile.memoryFileLabel")}
              </DialogTitle>
              <div className="flex items-center gap-2">
                {!editorReadOnly && draft.trim() === "" && (
                  <Button
                    type="button"
                    variant="ghost"
                    size="xs"
                    className="text-muted-foreground"
                    onClick={() => setDraft(t("profile.memoryTemplate"))}
                  >
                    {t("profile.memoryInsertTemplate")}
                  </Button>
                )}
                <span
                  className={cn(
                    "text-[12px] tabular-nums",
                    draftOverLimit
                      ? "font-medium text-destructive"
                      : "text-muted-foreground",
                  )}
                >
                  {t("profile.memoryUsage", {
                    used: formatMemorySize(draftBytes),
                    limit: formatMemorySize(maxBytes),
                  })}
                </span>
              </div>
            </div>
            <DialogDescription className="text-[12.5px]">
              {t("profile.memoryEditorNote")}
            </DialogDescription>
          </DialogHeader>

          {remoteUpdated && (
            <div className="flex items-center justify-between gap-2 rounded-md border border-border bg-muted/50 px-3 py-1.5 text-[12px] text-muted-foreground">
              <span>{t("profile.memoryRemoteUpdated")}</span>
              <Button
                type="button"
                variant="ghost"
                size="xs"
                onClick={() => {
                  setDraft(storedContent);
                  setBaseContent(storedContent);
                  setRemoteUpdated(false);
                }}
              >
                <RotateCcw className="size-3" />
                {t("profile.memoryReload")}
              </Button>
            </div>
          )}

          {editorReadOnly && (
            <p className="text-[12px] text-muted-foreground">
              {t("profile.memoryReadOnlyOffline")}
            </p>
          )}

          <div className="h-[380px] max-h-[58vh] overflow-hidden rounded-md border border-border">
            <Suspense fallback={<Loading />}>
              <FileEditor
                path="MEMORY.md"
                content={draft}
                dark={dark}
                readOnly={editorReadOnly}
                wordWrap
                active={editorOpen}
                onChange={setDraft}
              />
            </Suspense>
          </div>

          {draftOverLimit && (
            <p className="text-[12px] text-destructive">
              {t("profile.memoryOverLimit", {
                used: formatMemorySize(draftBytes),
                limit: formatMemorySize(maxBytes),
              })}
            </p>
          )}

          <DialogFooter className="flex-row items-center justify-between gap-2 sm:justify-between">
            <div>
              {memoryDir && (
                <Button
                  type="button"
                  variant="ghost"
                  size="sm"
                  className="text-muted-foreground"
                  disabled={openFolderMutation.isPending}
                  onClick={() => openFolderMutation.mutate(memoryDir)}
                >
                  <FolderOpen className="size-3.5" />
                  {t("profile.memoryOpenFolder")}
                </Button>
              )}
            </div>
            <div className="flex items-center gap-2">
              <Button
                type="button"
                variant="ghost"
                size="sm"
                onClick={() => setEditorOpen(false)}
              >
                {t("common.cancel")}
              </Button>
              {!editorReadOnly && (
                <Button
                  type="button"
                  size="sm"
                  disabled={!dirty || draftOverLimit || saveMutation.isPending}
                  onClick={handleSave}
                >
                  {t("common.save")}
                </Button>
              )}
            </div>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  );
}
