import { useEffect, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Brain, LoaderCircle, Save } from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { useHost } from "@/api/hostContext";
import type { Agent, AgentMemory, AgentMemoryUpdate } from "@/api/types.gen";
import { ErrorNotice } from "@/components/common";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Textarea } from "@/components/ui/textarea";
import { AgentAvatar } from "@/features/agents/AgentAvatar";

const DEFAULT_MAX_MEMORY_BYTES = 16_384;

function utf8Bytes(value: string): number {
  return new TextEncoder().encode(value).length;
}

export function AgentMemoryModal({
  open,
  onOpenChange,
  agent,
  agentName,
  readOnly = false,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  agent?: Agent;
  agentName: string;
  readOnly?: boolean;
}) {
  const { t } = useTranslation();
  const host = useHost();
  const queryClient = useQueryClient();
  const agentId = agent?.id;
  const queryKey = ["agent-memory", host.id, agentId ?? ""] as const;

  const memoryQuery = useQuery({
    queryKey,
    enabled: open && Boolean(agentId),
    queryFn: ({ signal }) =>
      host.api<AgentMemory>(
        `/agents/${encodeURIComponent(agentId!)}/memory`,
        undefined,
        undefined,
        signal,
      ),
    retry: false,
  });

  const [draft, setDraft] = useState("");
  const [baseContent, setBaseContent] = useState("");

  useEffect(() => {
    if (!open) return;
    if (memoryQuery.data) {
      setDraft(memoryQuery.data.content);
      setBaseContent(memoryQuery.data.content);
    }
  }, [open, memoryQuery.data]);

  const maxBytes = memoryQuery.data?.maxBytes ?? DEFAULT_MAX_MEMORY_BYTES;
  const draftBytes = utf8Bytes(draft);
  const overLimit = draftBytes > maxBytes;
  const dirty = draft !== baseContent;

  const saveMutation = useMutation({
    mutationFn: (content: string) =>
      host.api<AgentMemory>(
        `/agents/${encodeURIComponent(agentId!)}/memory`,
        { content } satisfies AgentMemoryUpdate,
        "PUT",
      ),
    onSuccess: (saved) => {
      queryClient.setQueryData<AgentMemory>(queryKey, saved);
      setDraft(saved.content);
      setBaseContent(saved.content);
      toast.success(t("profile.memorySaved"));
    },
    onError: (err: Error) => {
      toast.error(t("profile.memorySaveError"), {
        description: err.message,
      });
    },
  });

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-xl">
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2 text-sm">
            {agent ? (
              <AgentAvatar agent={agent} size="sm" />
            ) : (
              <Brain className="size-4 text-muted-foreground" />
            )}
            <span>
              {t("attentionInbox.memoryModalTitle", { name: agentName })}
            </span>
          </DialogTitle>
          <DialogDescription className="text-xs leading-relaxed">
            {t("attentionInbox.memoryModalHint")}
          </DialogDescription>
        </DialogHeader>

        {memoryQuery.isPending ? (
          <div className="flex items-center gap-2 py-8 text-xs text-muted-foreground">
            <LoaderCircle className="size-4 animate-spin motion-reduce:animate-none" />
            <span>{t("common.loading")}</span>
          </div>
        ) : memoryQuery.error ? (
          <ErrorNotice error={memoryQuery.error} />
        ) : (
          <div className="flex flex-col gap-2">
            <Textarea
              value={draft}
              onChange={(event) => setDraft(event.target.value)}
              readOnly={readOnly}
              placeholder={t("attentionInbox.memoryEmptyPlaceholder")}
              className="min-h-[240px] max-h-[420px] resize-y font-mono text-xs leading-relaxed"
            />
            <div className="flex items-center justify-between gap-2 text-[11px] text-muted-foreground">
              <span className="truncate font-mono">
                {memoryQuery.data?.path || "MEMORY.md"}
              </span>
              <span
                className={
                  overLimit
                    ? "font-medium text-destructive tabular-nums"
                    : "tabular-nums"
                }
              >
                {draftBytes.toLocaleString()} / {maxBytes.toLocaleString()} B
              </span>
            </div>
          </div>
        )}

        <DialogFooter>
          <Button
            type="button"
            variant="outline"
            size="sm"
            onClick={() => onOpenChange(false)}
          >
            {t("common.close")}
          </Button>
          {!readOnly && agentId && (
            <Button
              type="button"
              size="sm"
              disabled={!dirty || overLimit || saveMutation.isPending}
              onClick={() => saveMutation.mutate(draft)}
            >
              {saveMutation.isPending ? (
                <LoaderCircle className="size-3.5 animate-spin motion-reduce:animate-none" />
              ) : (
                <Save className="size-3.5" />
              )}
              <span>{t("common.save")}</span>
            </Button>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
