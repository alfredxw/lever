import { createContext, useContext } from "react";
import { useTranslation } from "react-i18next";
import { Download, File } from "lucide-react";
import {
  Empty,
  EmptyDescription,
  EmptyHeader,
  EmptyMedia,
  EmptyTitle,
} from "@/components/ui/empty";
import { hasNodeBlobFetcher } from "@/api/client";
import { downloadApiFile } from "@/api/mediaUrl";
import { Button } from "@/components/ui/button";
import { ErrorNotice } from "@/components/common";
import { PreviewLoadError } from "./fileKind";

export const PreviewDownload = createContext("");

export function PreviewUnavailable() {
  const { t } = useTranslation();
  const download = useContext(PreviewDownload);
  return (
    <Empty className="file-preview-unavailable">
      <EmptyHeader>
        <EmptyMedia className="text-muted-foreground">
          <File className="size-10" strokeWidth={1.5} />
        </EmptyMedia>
        <EmptyTitle>{t("files.unsupportedTitle")}</EmptyTitle>
        <EmptyDescription>{t("files.unsupportedDescription")}</EmptyDescription>
      </EmptyHeader>
      {download && (
        <Button asChild variant="outline" size="sm">
          <a
            href={download}
            download
            onClick={(event) => {
              if (!hasNodeBlobFetcher() || !download.startsWith("/api/nodes/"))
                return;
              event.preventDefault();
              const parsed = new URL(download, location.origin);
              const rawPath = parsed.searchParams.get("path") ?? "";
              const fileName =
                rawPath.split(/[\\/]/).filter(Boolean).at(-1) || "download";
              void downloadApiFile(download, fileName);
            }}
          >
            <Download />
            {t("files.download")}
          </a>
        </Button>
      )}
    </Empty>
  );
}

export function PreviewFailure({ error }: { error: unknown }) {
  return error instanceof PreviewLoadError ? (
    <ErrorNotice error={error} />
  ) : (
    <PreviewUnavailable />
  );
}
