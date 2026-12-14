import { useContext, useMemo } from "react";
import {
  AlertTriangle,
  Box,
  FileText,
  MousePointer2,
  ListTodo,
  MessageCircle,
  MessageSquareText,
  MessagesCircle,
  NotebookPen,
  Terminal,
  UsersRound,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import {
  defaultRehypePlugins,
  type AllowElement,
  type Components,
  type StreamdownProps,
} from "streamdown";
import type { Reference, TerminalSnippet } from "@/api/types.gen";
import { defaultMarkdownRemarkPlugins } from "@/components/ai-elements/markdown-plugins";
import { MessageResponse } from "@/components/ai-elements/message-response";
import { Button } from "@/components/ui/button";
import { CodeBlockCopyButton } from "@/components/ui/code-block";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@/components/ui/popover";
import type { ReferenceScope } from "@/features/files/fileSource";
import { ComposerContext, ReferenceScopeContext } from "./ComposerContext";
import { chatHtmlBlockComponents, ChatHtmlLink } from "./ChatMedia";
import { InlineHtmlPreview } from "./InlineHtmlPreview";
import {
  chatHtmlPreview,
  htmlViewerURL,
  parseHtmlPreviewURL,
} from "./chatFileLinks";
import {
  isLeverReference,
  markPromptReferences,
  preservePromptWhitespace,
  referenceLabel,
  referenceText,
} from "./prompt";

const promptRemarkPlugins = [
  ...defaultMarkdownRemarkPlugins,
  preservePromptWhitespace,
];

export function ReferenceIcon({
  kind,
  size = 15,
}: {
  kind: string;
  size?: number;
}) {
  const Icon =
    {
      file: FileText,
      skill: Box,
      chat: MessageCircle,
      topic: MessagesCircle,
      externalContext: MessageSquareText,
      note: NotebookPen,
      agent: UsersRound,
      browserElement: MousePointer2,
      terminalOutput: Terminal,
    }[kind] ?? ListTodo;
  return <Icon size={size} />;
}

function TerminalReferencePill({
  reference,
  snippet,
}: {
  reference: Reference;
  snippet: TerminalSnippet;
}) {
  const { t } = useTranslation();
  const hasFailedExit =
    typeof snippet.exitCode === "number" && snippet.exitCode !== 0;
  const lineCount = snippet.lines || snippet.text.split("\n").length;
  return (
    <Popover>
      <PopoverTrigger asChild>
        <Button
          type="button"
          variant="ghost"
          size="xs"
          className="inline-reference"
          title={
            snippet.sensitiveHint
              ? `${reference.name} · ${t("terminal.sensitiveShortHint")}`
              : snippet.cwd
                ? `${reference.name}\n${snippet.cwd}`
                : reference.name
          }
          onClick={(event) => event.stopPropagation()}
        >
          <Terminal size={15} />
          <span>{referenceLabel(reference)}</span>
          {snippet.sensitiveHint && (
            <AlertTriangle
              size={12}
              className="shrink-0 text-(--status-attention)"
              aria-label={t("terminal.sensitiveShortHint")}
            />
          )}
        </Button>
      </PopoverTrigger>
      <PopoverContent
        side="top"
        align="start"
        className="terminal-reference-popover"
        onClick={(event) => event.stopPropagation()}
      >
        <div className="terminal-reference-head">
          <div className="min-w-0 flex-1">
            <div className="flex items-center gap-1.5">
              <Terminal size={13} className="shrink-0 text-muted-foreground" />
              <span className="truncate font-mono text-xs font-medium text-foreground">
                {snippet.command || t("workspace.terminal")}
              </span>
              {typeof snippet.exitCode === "number" && (
                <span
                  className={
                    hasFailedExit
                      ? "terminal-reference-exit terminal-reference-exit-error"
                      : "terminal-reference-exit"
                  }
                >
                  exit {snippet.exitCode}
                </span>
              )}
            </div>
            <div className="mt-0.5 flex items-center gap-2 text-[11px] text-muted-foreground">
              {snippet.cwd && (
                <span className="truncate font-mono" title={snippet.cwd}>
                  {snippet.cwd}
                </span>
              )}
              <span className="shrink-0 tabular-nums">
                {t("terminal.linesCount", { count: lineCount })}
                {snippet.truncated ? ` · ${t("terminal.tailTruncated")}` : ""}
              </span>
            </div>
          </div>
          <CodeBlockCopyButton
            value={snippet.text}
            size="icon-xs"
            copyLabel={t("chat.copy")}
            copiedLabel={t("chat.copied")}
            onCopyError={() => toast.error(t("chat.copyFailed"))}
          />
        </div>
        {snippet.sensitiveHint && (
          <div className="terminal-reference-warning" role="status">
            <AlertTriangle size={13} className="mt-0.5 shrink-0" />
            <span>{t("terminal.sensitiveHint")}</span>
          </div>
        )}
        <pre className="terminal-reference-body">
          <code>{snippet.text}</code>
        </pre>
      </PopoverContent>
    </Popover>
  );
}

export function InlineReference({
  reference,
  scope,
}: {
  reference: Reference;
  scope?: ReferenceScope;
}) {
  const composer = useContext(ComposerContext);
  const editorScope = useContext(ReferenceScopeContext);
  if (reference.kind === "terminalOutput" && reference.terminal) {
    return (
      <TerminalReferencePill
        reference={reference}
        snippet={reference.terminal}
      />
    );
  }
  const isRemoteAgent = reference.kind === "agent" && !!reference.deviceId;
  const openReference =
    reference.kind === "file" && reference.path
      ? composer?.openFileReference
      : !isRemoteAgent &&
          (reference.kind === "skill" || isLeverReference(reference))
        ? composer?.openReference
        : undefined;
  const title =
    reference.kind === "browserElement" && reference.element
      ? `${reference.element.url}\n${reference.element.selector}`
      : isRemoteAgent
        ? `${reference.deviceName || reference.deviceId} · ${reference.name}`
        : reference.path || reference.name;
  const content = (
    <>
      <ReferenceIcon kind={reference.kind} />
      <span>
        {referenceLabel(reference)}
        {isRemoteAgent && reference.deviceName && (
          <span className="ml-1 text-muted-foreground">
            ({reference.deviceName})
          </span>
        )}
      </span>
    </>
  );
  return openReference ? (
    <Button
      type="button"
      variant="ghost"
      size="xs"
      className="inline-reference"
      title={title}
      onClick={(event) => {
        event.stopPropagation();
        void openReference(reference, scope ?? editorScope);
      }}
    >
      {content}
    </Button>
  ) : (
    <span className="inline-reference" title={title}>
      {content}
    </span>
  );
}

type MarkdownNode = NonNullable<
  Parameters<AllowElement>[2]
>["children"][number];
type MarkdownParent = { children: MarkdownNode[] };

function promptHtmlLinks({ endpoint }: { endpoint?: string }) {
  function visit(node: MarkdownParent) {
    for (const child of node.children) {
      if (child.type !== "element") continue;
      if (child.tagName === "a" && typeof child.properties.href === "string") {
        const preview = chatHtmlPreview(
          child.properties.href,
          endpoint,
          location.origin,
        );
        if (preview)
          child.properties.href = location.origin + htmlViewerURL(preview.src);
      } else visit(child);
    }
  }
  return visit;
}

const promptLink: Components["a"] = ({ href, children }) => {
  const preview = href && parseHtmlPreviewURL(href, location.origin);
  return preview ? (
    <ChatHtmlLink preview={preview}>{children}</ChatHtmlLink>
  ) : (
    <a href={href} target="_blank" rel="noreferrer noopener">
      {children}
    </a>
  );
};

function restorePromptReferences({
  markerPattern,
  referenceTexts,
}: {
  markerPattern: string;
  referenceTexts: string[];
}) {
  const pattern = new RegExp(markerPattern, "g");
  // Restore references after parsing so they can sit inside headings, lists,
  // or emphasis without splitting the Markdown around them.
  function restore(node: MarkdownParent, literal = false) {
    node.children = node.children.flatMap((child): MarkdownNode[] => {
      if (child.type === "element") {
        restore(
          child,
          literal || child.tagName === "code" || child.tagName === "a",
        );
      }
      if (child.type !== "text") return [child];
      if (literal) {
        child.value = child.value.replace(
          pattern,
          (match, index: string) => referenceTexts[Number(index)] ?? match,
        );
        return [child];
      }
      const parts: MarkdownNode[] = [];
      let offset = 0;
      for (const match of child.value.matchAll(pattern)) {
        const index = Number(match[1]);
        if (referenceTexts[index] === undefined) continue;
        if (match.index > offset) {
          parts.push({
            type: "text",
            value: child.value.slice(offset, match.index),
          });
        }
        parts.push({
          type: "element",
          tagName: "lever-reference",
          properties: { index },
          children: [],
        });
        offset = match.index + match[0].length;
      }
      if (!parts.length) return [child];
      if (offset < child.value.length) {
        parts.push({ type: "text", value: child.value.slice(offset) });
      }
      return parts;
    });
  }
  return (node: MarkdownParent) => restore(node);
}

function renderReferences(
  text: string,
  references: Reference[],
  scope: ReferenceScope,
) {
  const { source, pattern, positioned, trailing } = markPromptReferences(
    text,
    references,
  );
  // Streamdown caches Markdown processors by plugin name and serialized options.
  const rehypePlugins: StreamdownProps["rehypePlugins"] = [
    [
      restorePromptReferences,
      {
        markerPattern: pattern.source,
        referenceTexts: positioned.map(referenceText),
      },
    ],
  ];
  const components: Components = {
    "lever-reference": ({ node }) => (
      <InlineReference
        reference={positioned[Number(node?.properties.index)]}
        scope={scope}
      />
    ),
  };
  return { source, trailing, components, rehypePlugins };
}

export function MessageInput({
  text,
  references,
  sessionId,
  previewEndpoint,
}: {
  text: string;
  references?: Reference[];
  sessionId?: string;
  previewEndpoint?: string;
}) {
  const rendering = useMemo(
    () =>
      references?.length
        ? renderReferences(text, references, { sessionId })
        : undefined,
    [text, references, sessionId],
  );
  const components = useMemo(
    () => ({
      a: promptLink,
      ...(previewEndpoint && chatHtmlBlockComponents),
      ...rendering?.components,
    }),
    [previewEndpoint, rendering],
  );
  const plugins = useMemo<StreamdownProps["rehypePlugins"]>(
    () => [
      defaultRehypePlugins.raw,
      [promptHtmlLinks, { endpoint: previewEndpoint }],
      defaultRehypePlugins.sanitize,
      defaultRehypePlugins.harden,
      ...(rendering?.rehypePlugins ?? []),
    ],
    [previewEndpoint, rendering],
  );
  const source = rendering?.source ?? text;
  return (
    <>
      {source && (
        <InlineHtmlPreview>
          <MessageResponse
            text={source}
            mode="static"
            className="user-message-text space-y-2 wrap-anywhere [&_a]:underline [&_a]:underline-offset-3 [&_p]:whitespace-pre-wrap"
            components={components}
            remarkPlugins={promptRemarkPlugins}
            rehypePlugins={plugins}
          />
        </InlineHtmlPreview>
      )}
      {!!rendering?.trailing.length && (
        <div className="flex flex-wrap items-baseline gap-x-1">
          {rendering.trailing.map((reference, index) => (
            <InlineReference
              key={index}
              reference={reference}
              scope={{ sessionId }}
            />
          ))}
        </div>
      )}
    </>
  );
}
