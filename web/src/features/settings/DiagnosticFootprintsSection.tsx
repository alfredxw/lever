import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Copy, Download, Eye, Trash2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { useHost } from "@/api/hostContext";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { SettingsRow } from "./SettingsControls";

interface FootprintEntry {
  id: string;
  at: string;
  chain: string;
  mark: string;
  line: string;
}

interface FootprintSnapshot {
  total: number;
  counts: {
    ok: number;
    unknown: number;
    fail: number;
  };
  recent: FootprintEntry[];
  exportText: string;
}

export const diagnosticFootprintsSearchFields = [
  "diagnosticFootprintsTitle",
  "diagnosticFootprintsDescription",
] as const;

export function DiagnosticFootprintsSection({ visible }: { visible: boolean }) {
  const { t } = useTranslation();
  const host = useHost();
  const queryClient = useQueryClient();
  const [dialogOpen, setDialogOpen] = useState(false);

  const query = useQuery({
    queryKey: ["diagnostics", "footprints", host.id],
    queryFn: () =>
      host.api<FootprintSnapshot>("/diagnostics/footprints?limit=200"),
    enabled: visible && !host.isRemote,
    staleTime: 15_000,
  });

  const clearMutation = useMutation({
    mutationFn: () => host.api<{ ok: boolean }>("/diagnostics/footprints/clear", {}),
    onSuccess: () => {
      void queryClient.invalidateQueries({
        queryKey: ["diagnostics", "footprints", host.id],
      });
      toast.success(t("settings.diagnosticFootprintsCleared"));
    },
    onError: () => {
      toast.error(t("settings.diagnosticFootprintsClearFailed"));
    },
  });

  if (host.isRemote) return null;

  const snap = query.data;
  const total = snap?.total ?? 0;
  const recentFive = snap?.recent?.slice(0, 5) ?? [];
  const exportText = snap?.exportText ?? "";

  async function handleCopy() {
    if (!exportText) return;
    try {
      await navigator.clipboard.writeText(exportText);
      toast.success(t("settings.diagnosticFootprintsCopied"));
    } catch {
      toast.error(t("settings.diagnosticFootprintsCopyFailed"));
    }
  }

  function handleDownload() {
    if (!exportText) return;
    const blob = new Blob([exportText + "\n"], {
      type: "text/plain;charset=utf-8",
    });
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url;
    a.download = `lever-footprints-${new Date().toISOString().slice(0, 10)}.txt`;
    document.body.appendChild(a);
    a.click();
    a.remove();
    URL.revokeObjectURL(url);
  }

  return (
    <>
      <SettingsRow
        title={t("settings.diagnosticFootprintsTitle")}
        description={
          <span className="flex flex-col gap-1.5">
            <span>{t("settings.diagnosticFootprintsDescription")}</span>
            {snap && (
              <span className="font-mono text-xs tabular-nums text-muted-foreground">
                {t("settings.diagnosticFootprintsSummary", {
                  total: snap.total,
                  ok: snap.counts.ok,
                  unknown: snap.counts.unknown,
                  fail: snap.counts.fail,
                })}
              </span>
            )}
            {recentFive.length > 0 && (
              <pre className="mt-1 max-w-full overflow-x-auto rounded-md border border-border/60 bg-muted/40 px-2.5 py-2 font-mono text-[11px] leading-relaxed tabular-nums text-foreground/85">
                {recentFive.map((item) => item.line).join("\n")}
              </pre>
            )}
          </span>
        }
      >
        <div className="flex shrink-0 items-center gap-2">
          <Button
            type="button"
            size="sm"
            variant="outline"
            disabled={total === 0}
            onClick={() => setDialogOpen(true)}
          >
            <Eye className="mr-1.5 h-3.5 w-3.5" />
            {t("settings.diagnosticFootprintsInspect")}
          </Button>
          {total > 0 && (
            <Button
              type="button"
              size="sm"
              variant="ghost"
              disabled={clearMutation.isPending}
              onClick={() => clearMutation.mutate()}
              aria-label={t("settings.diagnosticFootprintsClear")}
            >
              <Trash2 className="h-3.5 w-3.5" />
            </Button>
          )}
        </div>
      </SettingsRow>

      <Dialog open={dialogOpen} onOpenChange={setDialogOpen}>
        <DialogContent className="max-w-2xl">
          <DialogHeader>
            <DialogTitle>{t("settings.diagnosticFootprintsModalTitle")}</DialogTitle>
            <DialogDescription>
              {t("settings.diagnosticFootprintsModalDesc")}
            </DialogDescription>
          </DialogHeader>
          <pre className="max-h-[52vh] overflow-auto rounded-md border border-border bg-muted/40 p-3 font-mono text-xs leading-relaxed tabular-nums text-foreground">
            {exportText || t("settings.diagnosticFootprintsEmpty")}
          </pre>
          <DialogFooter className="gap-2 sm:justify-end">
            <Button
              type="button"
              size="sm"
              variant="outline"
              disabled={!exportText}
              onClick={handleDownload}
            >
              <Download className="mr-1.5 h-3.5 w-3.5" />
              {t("settings.diagnosticFootprintsDownload")}
            </Button>
            <Button
              type="button"
              size="sm"
              disabled={!exportText}
              onClick={() => void handleCopy()}
            >
              <Copy className="mr-1.5 h-3.5 w-3.5" />
              {t("settings.diagnosticFootprintsCopy")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  );
}
