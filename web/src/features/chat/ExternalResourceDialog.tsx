import { useEffect, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { ExternalLink } from "lucide-react";
import { useTranslation } from "react-i18next";
import { useHost } from "@/api/hostContext";
import type { Reference, ResourceDocument } from "@/api/types.gen";
import { ErrorNotice, Loading } from "@/components/common";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";

function isSafeExternalURL(raw?: string) {
  if (!raw) return false;
  try {
    const parsed = new URL(raw);
    return parsed.protocol === "https:" || parsed.protocol === "http:";
  } catch {
    return false;
  }
}

export function ExternalResourceDialog({
  reference,
  onClose,
}: {
  reference: Reference | null;
  onClose: () => void;
}) {
  const { t } = useTranslation();
  const host = useHost();
  const [chunks, setChunks] = useState<string[]>([]);
  const [nextOffset, setNextOffset] = useState(0);
  const [loadingMore, setLoadingMore] = useState(false);

  const id = reference?.id ?? "";
  const query = useQuery({
    queryKey: ["resource-document", id],
    queryFn: ({ signal }) =>
      host.api<ResourceDocument>(
        `/references/resources/read?${new URLSearchParams({ id, offset: "0", limit: "32768" }).toString()}`,
        undefined,
        "GET",
        signal,
      ),
    enabled: !!id,
    retry: false,
  });

  useEffect(() => {
    if (query.data) {
      setChunks([query.data.text]);
      setNextOffset(query.data.nextOffset ?? 0);
    } else {
      setChunks([]);
      setNextOffset(0);
    }
  }, [query.data, id]);

  async function loadMore() {
    if (!id || !nextOffset || loadingMore) return;
    setLoadingMore(true);
    try {
      const page = await host.api<ResourceDocument>(
        `/references/resources/read?${new URLSearchParams({
          id,
          offset: String(nextOffset),
          limit: "32768",
        }).toString()}`,
        undefined,
        "GET",
      );
      setChunks((prev) => [...prev, page.text]);
      setNextOffset(page.nextOffset ?? 0);
    } finally {
      setLoadingMore(false);
    }
  }

  const doc = query.data;
  const openURL = isSafeExternalURL(doc?.url) ? doc?.url : undefined;

  return (
    <Dialog open={!!reference} onOpenChange={(open) => !open && onClose()}>
      <DialogContent className="flex max-h-[80vh] max-w-2xl flex-col gap-3">
        <DialogHeader>
          <DialogTitle className="pr-6">
            {doc?.title || reference?.name || t("composer.externalContextTitle")}
          </DialogTitle>
          {reference?.description && (
            <DialogDescription>{reference.description}</DialogDescription>
          )}
        </DialogHeader>
        {query.isLoading ? (
          <Loading />
        ) : query.error ? (
          <ErrorNotice error={query.error} retry={() => void query.refetch()} />
        ) : (
          <>
            {doc?.untrusted && (
              <p className="rounded-md border border-border bg-muted/40 px-3 py-2 text-xs text-muted-foreground">
                {t("composer.untrustedNotice")}
              </p>
            )}
            <div className="min-h-0 flex-1 overflow-y-auto rounded-md border border-border bg-background p-3">
              <pre className="whitespace-pre-wrap break-words font-sans text-sm leading-relaxed text-foreground">
                {chunks.join("")}
              </pre>
            </div>
            <div className="flex items-center justify-between gap-2">
              {openURL ? (
                <a
                  href={openURL}
                  target="_blank"
                  rel="noreferrer noopener"
                  className="inline-flex items-center gap-1.5 text-xs text-muted-foreground hover:text-foreground"
                >
                  <ExternalLink className="size-3.5" />
                  {t("composer.openExternalLink")}
                </a>
              ) : (
                <span />
              )}
              {nextOffset > 0 && (
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  disabled={loadingMore}
                  onClick={() => void loadMore()}
                >
                  {t("composer.loadMore")}
                </Button>
              )}
            </div>
          </>
        )}
      </DialogContent>
    </Dialog>
  );
}
