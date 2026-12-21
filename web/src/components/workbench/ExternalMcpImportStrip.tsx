import { useMemo, useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { KeyRound, LoaderCircle, Plug, X } from "lucide-react";
import { localQueryClient } from "@/api/client";
import type { DiscoveredMCPServer } from "@/api/types.gen";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Switch } from "@/components/ui/switch";
import {
  isSystemCapabilityMcpId,
  mcpEndpointSummary,
} from "@/features/plugins/mcpPresets";
import {
  discoveredMcpServersQuery,
  importDiscoveredMcpServer,
  mcpServersQuery,
} from "@/features/plugins/mcpQuery";

const DISMISSED_STORAGE_KEY = "lever:onboarding:dismissedMcpKeys";

function discoveredKey(item: Pick<DiscoveredMCPServer, "source" | "key">) {
  return `${item.source}:${item.key}`;
}

function readDismissedKeys(): Set<string> {
  try {
    const raw = localStorage.getItem(DISMISSED_STORAGE_KEY);
    if (!raw) return new Set();
    const parsed = JSON.parse(raw);
    return Array.isArray(parsed)
      ? new Set(parsed.filter((v): v is string => typeof v === "string"))
      : new Set();
  } catch {
    return new Set();
  }
}

function writeDismissedKeys(keys: Set<string>) {
  try {
    localStorage.setItem(DISMISSED_STORAGE_KEY, JSON.stringify([...keys]));
  } catch {
    /* Ignore storage quota failures. */
  }
}

export function ExternalMcpImportStrip({ visible }: { visible: boolean }) {
  const { t } = useTranslation();
  const [dismissed, setDismissed] = useState<Set<string>>(readDismissedKeys);
  const [open, setOpen] = useState(false);
  const [selectedKeys, setSelectedKeys] = useState<Set<string>>(new Set());
  const [applyAll, setApplyAll] = useState(true);

  const serversQuery = useQuery({
    ...mcpServersQuery,
    enabled: visible,
  });
  const discoveredQuery = useQuery(discoveredMcpServersQuery(visible, "local"));

  const importable = useMemo(() => {
    const existingIds = new Set((serversQuery.data ?? []).map((s) => s.id));
    const seenSuggested = new Set<string>();
    const out: DiscoveredMCPServer[] = [];
    for (const item of discoveredQuery.data ?? []) {
      if (
        item.alreadyManaged ||
        existingIds.has(item.suggestedId) ||
        isSystemCapabilityMcpId(item.suggestedId) ||
        seenSuggested.has(item.suggestedId)
      ) {
        continue;
      }
      seenSuggested.add(item.suggestedId);
      out.push(item);
    }
    return out;
  }, [discoveredQuery.data, serversQuery.data]);

  const unacknowledged = useMemo(
    () => importable.filter((item) => !dismissed.has(discoveredKey(item))),
    [dismissed, importable],
  );

  const importBatch = useMutation({
    mutationFn: async (items: DiscoveredMCPServer[]) => {
      const imported: string[] = [];
      const failed: string[] = [];
      for (const item of items) {
        try {
          await importDiscoveredMcpServer(
            {
              source: item.source,
              key: item.key,
              id: item.suggestedId,
              name: item.name,
              agentScope: applyAll ? "all" : "selected",
            },
            localQueryClient,
          );
          imported.push(item.name);
        } catch {
          failed.push(item.name);
        }
      }
      return { imported, failed };
    },
    onSuccess: ({ imported, failed }) => {
      void localQueryClient.invalidateQueries({
        queryKey: mcpServersQuery.queryKey,
      });
      void localQueryClient.invalidateQueries({
        queryKey: ["mcp-servers-discover"],
      });
      void localQueryClient.invalidateQueries({ queryKey: ["overview"] });
      if (imported.length > 0 && failed.length === 0) {
        toast.success(
          t("onboarding.mcp.importedToast", { count: imported.length }),
        );
        setOpen(false);
      } else if (imported.length > 0) {
        toast.warning(
          t("onboarding.mcp.partialToast", {
            imported: imported.length,
            failed: failed.length,
          }),
        );
        setOpen(false);
      } else {
        toast.error(t("onboarding.mcp.importFailed"));
      }
    },
  });

  if (!visible || unacknowledged.length === 0) return null;

  const sources = [...new Set(unacknowledged.map((item) => item.sourceLabel))];
  const sourceSummary = sources.join(" / ");

  function openDialog() {
    setSelectedKeys(new Set(unacknowledged.map(discoveredKey)));
    setApplyAll(true);
    setOpen(true);
  }

  function dismissStrip() {
    const next = new Set(dismissed);
    for (const item of importable) {
      next.add(discoveredKey(item));
    }
    setDismissed(next);
    writeDismissedKeys(next);
  }

  function toggleSelection(key: string) {
    setSelectedKeys((prev) => {
      const next = new Set(prev);
      if (next.has(key)) next.delete(key);
      else next.add(key);
      return next;
    });
  }

  const chosenItems = unacknowledged.filter((item) =>
    selectedKeys.has(discoveredKey(item)),
  );

  return (
    <>
      <div
        role="region"
        aria-label={t("onboarding.mcp.stripAria")}
        className="mt-5 flex items-center justify-between gap-3 rounded-xl border border-(--surface-border) bg-(--panel-background) px-3 py-2.5"
      >
        <div className="flex min-w-0 items-center gap-2.5">
          <span
            className="grid size-6 shrink-0 place-items-center rounded-md border border-(--surface-border) bg-background text-muted-foreground"
            aria-hidden="true"
          >
            <Plug className="size-3.5" />
          </span>
          <div className="min-w-0">
            <p className="truncate text-[12.5px] font-medium text-foreground">
              {t("onboarding.mcp.stripTitle", {
                count: unacknowledged.length,
                sources: sourceSummary,
              })}
            </p>
            <p className="truncate text-[11.5px] text-muted-foreground">
              {t("onboarding.mcp.stripDesc")}
            </p>
          </div>
        </div>
        <div className="flex shrink-0 items-center gap-1">
          <Button
            type="button"
            size="xs"
            variant="outline"
            onClick={openDialog}
          >
            {t("onboarding.mcp.reviewAndImport")}
          </Button>
          <Button
            type="button"
            size="icon-xs"
            variant="ghost"
            className="text-muted-foreground"
            aria-label={t("common.dismiss")}
            title={t("common.dismiss")}
            onClick={dismissStrip}
          >
            <X className="size-3.5" aria-hidden="true" />
          </Button>
        </div>
      </div>

      <Dialog
        open={open}
        onOpenChange={(next) => {
          if (!importBatch.isPending) setOpen(next);
        }}
      >
        <DialogContent className="sm:max-w-lg">
          <DialogHeader>
            <DialogTitle>{t("onboarding.mcp.dialogTitle")}</DialogTitle>
            <DialogDescription>
              {t("onboarding.mcp.dialogDesc")}
            </DialogDescription>
          </DialogHeader>

          <div className="max-h-72 divide-y divide-(--surface-border) overflow-y-auto rounded-xl border border-(--surface-border) bg-(--panel-background)">
            {unacknowledged.map((item) => {
              const key = discoveredKey(item);
              const checked = selectedKeys.has(key);
              const secretCount =
                (item.secretEnvKeys?.length ?? 0) +
                (item.secretHeaderKeys?.length ?? 0);
              const endpoint = mcpEndpointSummary(item);
              return (
                <label
                  key={key}
                  className="flex cursor-pointer items-start gap-3 px-3 py-2.5 transition-colors hover:bg-control-hover"
                >
                  <Checkbox
                    className="mt-0.5"
                    checked={checked}
                    disabled={importBatch.isPending}
                    onCheckedChange={() => toggleSelection(key)}
                  />
                  <div className="min-w-0 flex-1">
                    <div className="flex flex-wrap items-center gap-1.5">
                      <span className="truncate text-[13px] font-medium text-foreground">
                        {item.name}
                      </span>
                      <Badge
                        variant="outline"
                        className="h-4.5 px-1.5 text-[10.5px] font-normal text-muted-foreground"
                      >
                        {item.transport}
                      </Badge>
                      <Badge
                        variant="outline"
                        className="h-4.5 px-1.5 text-[10.5px] font-normal text-muted-foreground"
                      >
                        {item.sourceLabel}
                      </Badge>
                      {secretCount > 0 && (
                        <Badge
                          variant="outline"
                          className="h-4.5 gap-1 px-1.5 text-[10.5px] font-normal text-muted-foreground"
                          title={t("mcp.discoveredSecretsTitle")}
                        >
                          <KeyRound className="size-2.5" aria-hidden="true" />
                          {t("onboarding.mcp.secretCount", {
                            count: secretCount,
                          })}
                        </Badge>
                      )}
                    </div>
                    <p
                      className="mt-0.5 truncate font-mono text-[11px] text-muted-foreground"
                      title={endpoint}
                    >
                      {endpoint}
                    </p>
                  </div>
                </label>
              );
            })}
          </div>

          <div className="flex items-center justify-between gap-3 rounded-xl border border-(--surface-border) bg-(--panel-background) px-3 py-2.5">
            <div className="min-w-0">
              <p className="text-[12.5px] font-medium text-foreground">
                {t("onboarding.mcp.applyAllTitle")}
              </p>
              <p className="text-[11.5px] text-muted-foreground">
                {t("onboarding.mcp.applyAllDesc")}
              </p>
            </div>
            <Switch
              checked={applyAll}
              disabled={importBatch.isPending}
              aria-label={t("onboarding.mcp.applyAllTitle")}
              onCheckedChange={setApplyAll}
            />
          </div>

          <DialogFooter className="sm:items-center sm:justify-between">
            <span className="text-xs text-muted-foreground tabular-nums">
              {t("onboarding.mcp.selectedCount", {
                selected: chosenItems.length,
                total: unacknowledged.length,
              })}
            </span>
            <div className="flex items-center gap-2">
              <Button
                type="button"
                variant="outline"
                disabled={importBatch.isPending}
                onClick={() => setOpen(false)}
              >
                {t("common.cancel")}
              </Button>
              <Button
                type="button"
                disabled={chosenItems.length === 0 || importBatch.isPending}
                onClick={() => importBatch.mutate(chosenItems)}
              >
                {importBatch.isPending && (
                  <LoaderCircle className="size-3.5 animate-spin" aria-hidden="true" />
                )}
                {t("onboarding.mcp.importSelected", {
                  count: chosenItems.length,
                })}
              </Button>
            </div>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  );
}
