import {
  lazy,
  Suspense,
  useEffect,
  useMemo,
  useState,
  type KeyboardEvent,
} from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { FolderOpen, RotateCcw, Trash2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { Dialogs, isDesktopApp } from "@/api/desktop";
import { useHost } from "@/api/hostContext";
import {
  MaxAutomationMemoryBytes,
  type Automation,
  type AutomationMemory,
  type AutomationMemoryUpdate,
} from "@/api/types.gen";
import { ErrorNotice, Loading } from "@/components/common";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Switch } from "@/components/ui/switch";
import { cn } from "@/lib/utils";
import {
  automationMemoryEnabledOf,
  automationMemoryQuery,
  automationPath,
  automationsQuery,
  canEditHostAutomations,
} from "./automationsQuery";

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

export function AutomationMemoryView({
  plan,
  active,
  onSaved,
}: {
  plan: Automation;
  active: boolean;
  onSaved: () => void;
}) {
  const { t } = useTranslation();
  const host = useHost();
  const canEdit = canEditHostAutomations(host);
  const dark = useDocumentDark();
  const desktop = isDesktopApp() && !host.isRemote;
  const memoryEnabled = automationMemoryEnabledOf(plan);
  const query = useMemo(() => automationMemoryQuery(plan.id), [plan.id]);
  const memoryQuery = useQuery({
    ...query,
    enabled: active,
  });

  const storedContent = memoryQuery.data?.content ?? "";
  const maxBytes = memoryQuery.data?.maxBytes ?? MaxAutomationMemoryBytes;
  const memoryDir =
    desktop && memoryQuery.data?.path
      ? parentDirectory(memoryQuery.data.path)
      : "";

  const [draft, setDraft] = useState("");
  const [baseContent, setBaseContent] = useState("");
  const [initialized, setInitialized] = useState(false);
  const [remoteUpdated, setRemoteUpdated] = useState(false);
  const [clearing, setClearing] = useState(false);

  useEffect(() => {
    setInitialized(false);
    setRemoteUpdated(false);
    setDraft("");
    setBaseContent("");
    setClearing(false);
  }, [host.id, plan.id]);

  useEffect(() => {
    if (!memoryQuery.isSuccess) return;
    if (!initialized) {
      setDraft(storedContent);
      setBaseContent(storedContent);
      setInitialized(true);
      setRemoteUpdated(false);
      return;
    }
    if (storedContent === baseContent) return;
    if (draft === baseContent) {
      setDraft(storedContent);
      setBaseContent(storedContent);
      setRemoteUpdated(false);
    } else {
      setRemoteUpdated(true);
    }
  }, [memoryQuery.isSuccess, storedContent, baseContent, draft, initialized]);

  const draftBytes = useMemo(() => utf8ByteLength(draft), [draft]);
  const draftOverLimit = draftBytes > maxBytes;
  const dirty = initialized && draft !== baseContent;

  const toggleMemory = useMutation({
    mutationFn: (enabled: boolean) =>
      host.api(
        `${automationPath}/${plan.id}`,
        { memoryEnabled: enabled },
        "PATCH",
      ),
    onSuccess: (_, enabled) => {
      host.client.setQueryData<Automation[]>(
        automationsQuery.queryKey,
        (cached) =>
          cached?.map((item) =>
            item.id === plan.id ? { ...item, memoryEnabled: enabled } : item,
          ),
      );
      void host.client.invalidateQueries({
        queryKey: automationsQuery.queryKey,
      });
      onSaved();
    },
    onError: (error) => toast.error(error.message),
  });

  const saveMemory = useMutation({
    mutationFn: (content: string) =>
      host.api<AutomationMemory>(
        `${automationPath}/${plan.id}/memory`,
        { content } satisfies AutomationMemoryUpdate,
        "PUT",
      ),
    onSuccess: (saved) => {
      host.client.setQueryData<AutomationMemory>(query.queryKey, saved);
      setDraft(saved.content);
      setBaseContent(saved.content);
      setInitialized(true);
      setRemoteUpdated(false);
      setClearing(false);
      onSaved();
    },
    onError: (error) => toast.error(error.message),
  });

  const openFolder = useMutation({
    mutationFn: (dir: string) => Dialogs.openPath(dir),
    onError: (error) => toast.error(error.message),
  });

  function handleKeyDown(event: KeyboardEvent<HTMLDivElement>) {
    if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === "s") {
      event.preventDefault();
      if (canEdit && dirty && !draftOverLimit && !saveMemory.isPending) {
        saveMemory.mutate(draft);
      }
    }
  }

  return (
    <div className="automation-cfg-scroll" onKeyDown={handleKeyDown}>
      <div className="automation-cfg-inner">
        <section className="automation-cfg-section">
          <div className="automation-cfg-section-head">
            <h3>{t("automations.memoryTitle")}</h3>
          </div>
          <div className="automation-cfg-card">
            <div className="automation-cfg-row">
              <div className="min-w-0">
                <div className="automation-cfg-label">
                  {t("automations.memoryEnabled")}
                </div>
                <div className="automation-cfg-desc">
                  {t("automations.memoryHint")}
                </div>
              </div>
              <Switch
                size="sm"
                checked={memoryEnabled}
                disabled={!canEdit || toggleMemory.isPending}
                aria-label={t("automations.memoryEnabled")}
                onCheckedChange={(checked) => toggleMemory.mutate(checked)}
              />
            </div>
          </div>
        </section>

        <section className="automation-cfg-section">
          <div className="automation-cfg-card">
            <div className="automation-cfg-row">
              <div className="flex min-w-0 flex-wrap items-center gap-2">
                <span className="font-mono text-[13px] font-medium text-foreground">
                  {t("profile.memoryFileLabel")}
                </span>
                <span
                  className={cn(
                    "text-[12px] tabular-nums",
                    draftOverLimit
                      ? "font-medium text-destructive"
                      : "text-muted-foreground",
                  )}
                >
                  {memoryQuery.isLoading
                    ? "…"
                    : draftBytes === 0
                      ? t("profile.memoryEmpty")
                      : t("profile.memoryUsage", {
                          used: formatMemorySize(draftBytes),
                          limit: formatMemorySize(maxBytes),
                        })}
                </span>
              </div>
              <div className="flex flex-wrap items-center gap-1.5">
                {canEdit && !memoryQuery.isLoading && draft.trim() === "" && (
                  <Button
                    type="button"
                    variant="ghost"
                    size="xs"
                    className="text-muted-foreground"
                    onClick={() => setDraft(t("automations.memoryTemplate"))}
                  >
                    {t("profile.memoryInsertTemplate")}
                  </Button>
                )}
                {memoryDir && (
                  <Button
                    type="button"
                    variant="ghost"
                    size="xs"
                    className="text-muted-foreground"
                    disabled={openFolder.isPending}
                    onClick={() => openFolder.mutate(memoryDir)}
                  >
                    <FolderOpen className="size-3.5" />
                    {t("profile.memoryOpenFolder")}
                  </Button>
                )}
                {canEdit && storedContent.trim() !== "" && (
                  <Button
                    type="button"
                    variant="ghost"
                    size="xs"
                    className="text-muted-foreground"
                    disabled={saveMemory.isPending}
                    onClick={() => setClearing(true)}
                  >
                    <Trash2 className="size-3.5" />
                    {t("automations.memoryClear")}
                  </Button>
                )}
                {canEdit && (
                  <Button
                    type="button"
                    size="xs"
                    disabled={!dirty || draftOverLimit || saveMemory.isPending}
                    onClick={() => saveMemory.mutate(draft)}
                  >
                    {saveMemory.isPending
                      ? t("automations.saving")
                      : t("common.save")}
                  </Button>
                )}
              </div>
            </div>

            {!memoryEnabled && (
              <div className="border-t border-border/60 px-3.5 py-2 text-[12px] text-muted-foreground">
                {t("automations.memoryDisabledNotice")}
              </div>
            )}

            {remoteUpdated && (
              <div className="flex items-center justify-between gap-2 border-t border-border/60 bg-muted/40 px-3.5 py-2 text-[12px] text-muted-foreground">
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

            {draftOverLimit && (
              <div className="border-t border-border/60 px-3.5 py-2 text-[12px] text-destructive">
                {t("profile.memoryOverLimit", {
                  used: formatMemorySize(draftBytes),
                  limit: formatMemorySize(maxBytes),
                })}
              </div>
            )}

            {memoryQuery.error ? (
              <div className="border-t border-border/60 p-3.5">
                <ErrorNotice
                  error={memoryQuery.error}
                  retry={() => void memoryQuery.refetch()}
                />
              </div>
            ) : memoryQuery.isLoading ? (
              <div className="border-t border-border/60 p-4">
                <Loading />
              </div>
            ) : (
              <div className="h-[380px] min-h-[260px] overflow-hidden border-t border-border/60">
                <Suspense fallback={<Loading />}>
                  <FileEditor
                    path="MEMORY.md"
                    content={draft}
                    dark={dark}
                    readOnly={!canEdit}
                    wordWrap
                    active={active}
                    onChange={setDraft}
                  />
                </Suspense>
              </div>
            )}
          </div>
        </section>
      </div>

      {clearing && (
        <Dialog
          open
          onOpenChange={(open) => !open && !saveMemory.isPending && setClearing(false)}
        >
          <DialogContent>
            <DialogHeader>
              <DialogTitle>{t("automations.memoryClear")}</DialogTitle>
              <DialogDescription>
                {t("automations.memoryClearConfirm", { name: plan.name })}
              </DialogDescription>
            </DialogHeader>
            <DialogFooter>
              <Button
                type="button"
                variant="outline"
                disabled={saveMemory.isPending}
                onClick={() => setClearing(false)}
              >
                {t("common.cancel")}
              </Button>
              <Button
                type="button"
                variant="destructive"
                disabled={saveMemory.isPending}
                onClick={() => saveMemory.mutate("")}
              >
                {t("automations.memoryClear")}
              </Button>
            </DialogFooter>
          </DialogContent>
        </Dialog>
      )}
    </div>
  );
}
