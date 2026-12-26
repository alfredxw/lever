import { memo, useMemo, useState, type CSSProperties } from "react";
import { WrapText } from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import {
  CodeBlock,
  CodeBlockActions,
  CodeBlockContent,
  CodeBlockCopyButton,
  CodeBlockHeader,
  CodeBlockLine,
  CodeBlockTitle,
} from "@/components/ui/code-block";
import { Toggle } from "@/components/ui/toggle";
import { resolveWideCodeWidthPx } from "@/features/settings/chatTypography";
import { useHighlightedCode } from "@/hooks/use-highlighted-code";

// Shared by fenced replies, tool output, and approval details.
export const CodeSnippet = memo(function CodeSnippet({
  code,
  language = "text",
  title,
  failed = false,
}: {
  code: string;
  language?: string;
  title?: string;
  failed?: boolean;
}) {
  const { t } = useTranslation();
  const [wrap, setWrap] = useState(false);
  const lines = useHighlightedCode(code, language);
  const wideWidthPx = useMemo(
    () => resolveWideCodeWidthPx(code, wrap),
    [code, wrap],
  );
  const wide = wideWidthPx !== undefined;
  const blockStyle = useMemo<CSSProperties | undefined>(
    () =>
      wideWidthPx !== undefined
        ? ({ "--code-pref-width": `${wideWidthPx}px` } as CSSProperties)
        : undefined,
    [wideWidthPx],
  );
  return (
    <CodeBlock
      size="sm"
      variant={failed ? "destructive" : "default"}
      data-wide={wide ? "true" : undefined}
      style={blockStyle}
    >
      <CodeBlockHeader>
        <CodeBlockTitle>{title ?? language}</CodeBlockTitle>
        <CodeBlockActions>
          <Toggle
            data-slot="code-block-wrap-button"
            pressed={wrap}
            onPressedChange={setWrap}
            aria-label={t("chat.wrapCode")}
            title={t(wrap ? "chat.disableWrapCode" : "chat.enableWrapCode")}
            className="size-6 min-w-0 shrink-0 rounded-md p-0 motion-reduce:transition-none data-[state=on]:text-foreground group-data-[variant=destructive]/code-block:data-[state=on]:text-destructive"
          >
            <WrapText className="size-3" aria-hidden="true" />
          </Toggle>
          <CodeBlockCopyButton
            value={code}
            copyLabel={t("chat.copyCode")}
            copiedLabel={t("chat.copied")}
            onCopyError={() => toast.error(t("chat.copyFailed"))}
          />
        </CodeBlockActions>
      </CodeBlockHeader>
      <CodeBlockContent lineNumbers wrap={wrap} className="max-h-80">
        {lines.map((line, index) => (
          <CodeBlockLine key={index}>{line}</CodeBlockLine>
        ))}
      </CodeBlockContent>
    </CodeBlock>
  );
});
