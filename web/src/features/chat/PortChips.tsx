import { Globe } from "lucide-react";
import { memo, useMemo } from "react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";

const LOCAL_URL_RE =
  /https?:\/\/(?:localhost|127\.0\.0\.1|\[::1\]):(\d{2,5})(?:\/[^\s)"'`<>[\]]*)?/gi;
const EMPTY_URLS: string[] = [];

export function extractLocalPreviewURLs(text: string): string[] {
  if (
    !text ||
    (!text.includes("localhost:") &&
      !text.includes("127.0.0.1:") &&
      !text.includes("[::1]:"))
  ) {
    return EMPTY_URLS;
  }
  const seen = new Set<string>();
  const urls: string[] = [];
  for (const match of text.matchAll(LOCAL_URL_RE)) {
    const raw = match[0].replace(/[.,;:!?]+$/, "");
    const port = Number(match[1]);
    if (!Number.isInteger(port) || port < 1 || port > 65535) continue;
    if (!seen.has(raw)) {
      seen.add(raw);
      urls.push(raw);
      if (urls.length >= 4) break;
    }
  }
  return urls;
}

export function openPreviewInBrowser(url: string, agentId: string) {
  window.dispatchEvent(
    new CustomEvent("lever:open-browser", { detail: { url, agentId } }),
  );
}

export const PortChips = memo(function PortChips({
  text,
  agentId,
}: {
  text: string;
  agentId: string;
}) {
  const { t } = useTranslation();
  const urls = useMemo(() => extractLocalPreviewURLs(text), [text]);
  if (urls.length === 0) return null;

  return (
    <div className="mt-1.5 flex flex-wrap items-center gap-1.5">
      {urls.map((url) => {
        let label = url;
        try {
          const u = new URL(url);
          label = `${u.hostname}:${u.port}${u.pathname === "/" ? "" : u.pathname}`;
        } catch {
          // Keep raw URL
        }
        return (
          <Button
            key={url}
            type="button"
            variant="outline"
            size="sm"
            className="h-6 gap-1.5 px-2 text-xs font-normal"
            onClick={() => openPreviewInBrowser(url, agentId)}
            title={t("browser.openPreview", { url })}
          >
            <Globe size={12} className="text-muted-foreground" />
            <span className="max-w-[220px] truncate">{label}</span>
          </Button>
        );
      })}
    </div>
  );
});
