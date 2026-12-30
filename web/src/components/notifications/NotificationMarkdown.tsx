import { memo } from "react";
import { defaultRehypePlugins, type Components } from "streamdown";
import { MessageResponse } from "@/components/ai-elements/message-response";
import { cn } from "@/lib/utils";
import { safeNotificationHref } from "./scriptNotificationToastModel";

const notificationRehypePlugins = [defaultRehypePlugins.sanitize];

const notificationMarkdownComponents: Components = {
  h1: ({ children }) => (
    <h3 className="mt-2.5 mb-1 first:mt-0 last:mb-0 text-[13px] font-semibold leading-snug tracking-[-0.01em] text-foreground">
      {children}
    </h3>
  ),
  h2: ({ children }) => (
    <h3 className="mt-2.5 mb-1 first:mt-0 last:mb-0 text-[13px] font-semibold leading-snug tracking-[-0.01em] text-foreground">
      {children}
    </h3>
  ),
  h3: ({ children }) => (
    <h4 className="mt-2.5 mb-1 first:mt-0 last:mb-0 text-[13px] font-semibold leading-snug tracking-[-0.01em] text-foreground">
      {children}
    </h4>
  ),
  h4: ({ children }) => (
    <h5 className="mt-2 mb-1 first:mt-0 last:mb-0 text-[12px] font-semibold leading-snug text-foreground">
      {children}
    </h5>
  ),
  h5: ({ children }) => (
    <h6 className="mt-2 mb-1 first:mt-0 last:mb-0 text-[12px] font-semibold leading-snug text-foreground">
      {children}
    </h6>
  ),
  h6: ({ children }) => (
    <h6 className="mt-2 mb-1 first:mt-0 last:mb-0 text-[12px] font-medium leading-snug text-foreground">
      {children}
    </h6>
  ),
  p: ({ children }) => (
    <p className="my-2 first:mt-0 last:mb-0 whitespace-pre-line break-words text-[13px] leading-[1.55] text-muted-foreground">
      {children}
    </p>
  ),
  strong: ({ children }) => (
    <strong className="font-semibold text-foreground">{children}</strong>
  ),
  del: ({ children }) => (
    <del className="text-muted-foreground/80 line-through">{children}</del>
  ),
  ul: ({ children }) => (
    <ul className="my-2 first:mt-0 last:mb-0 list-disc space-y-1 pl-4 text-[13px] leading-[1.55] text-muted-foreground">
      {children}
    </ul>
  ),
  ol: ({ children }) => (
    <ol className="my-2 first:mt-0 last:mb-0 list-decimal space-y-1 pl-4 text-[13px] leading-[1.55] text-muted-foreground">
      {children}
    </ol>
  ),
  li: ({ children }) => (
    <li className="whitespace-pre-line break-words [&>p]:my-0 [&>ul]:mt-1 [&>ol]:mt-1">
      {children}
    </li>
  ),
  blockquote: ({ children }) => (
    <blockquote className="my-2 first:mt-0 last:mb-0 border-l-2 border-border pl-2.5 text-[13px] leading-[1.55] text-muted-foreground">
      {children}
    </blockquote>
  ),
  hr: () => <hr className="my-2 border-border/60" />,
  inlineCode: ({ children }) => (
    <code className="rounded bg-foreground/[0.065] px-1 py-px font-mono text-[12px] text-foreground break-words dark:bg-foreground/[0.1]">
      {children}
    </code>
  ),
  code: ({ children }) => (
    <pre className="my-2 first:mt-0 last:mb-0 max-h-36 overflow-auto rounded-md border border-border/60 bg-background/70 px-2.5 py-2 font-mono text-[12px] leading-[1.45] text-foreground dark:bg-muted/60">
      <code>{String(children ?? "").replace(/\n$/, "")}</code>
    </pre>
  ),
  table: ({ children }) => (
    <div className="my-2 first:mt-0 last:mb-0 overflow-x-auto rounded-lg border border-border/70 bg-background/60">
      <table className="w-full border-collapse text-left text-[11px] leading-[1.45] tabular-nums">
        {children}
      </table>
    </div>
  ),
  thead: ({ children }) => <thead className="bg-muted/65">{children}</thead>,
  tbody: ({ children }) => <tbody>{children}</tbody>,
  tr: ({ children }) => (
    <tr className="border-b border-border/45 last:border-b-0">{children}</tr>
  ),
  th: ({ children }) => (
    <th className="border-b border-border/70 px-2 py-1.5 font-medium leading-tight text-foreground">
      {children}
    </th>
  ),
  td: ({ children }) => (
    <td className="px-2 py-1.5 align-top text-muted-foreground break-words [&_code]:wrap-anywhere [&_code]:text-[11px]">
      {children}
    </td>
  ),
  a: ({ href, children }) => {
    const safeHref = safeNotificationHref(href);
    if (!safeHref) return <span>{children}</span>;
    return (
      <a
        href={safeHref}
        target="_blank"
        rel="noreferrer noopener"
        title={safeHref}
        className="text-foreground/90 underline decoration-foreground/25 underline-offset-2 wrap-anywhere transition-colors hover:text-foreground hover:decoration-foreground/65"
      >
        {children}
      </a>
    );
  },
};

export const NotificationMarkdown = memo(function NotificationMarkdown({
  text,
  className,
}: {
  text: string;
  className?: string;
}) {
  return (
    <MessageResponse
      text={text}
      mode="static"
      className={cn("space-y-0", className)}
      components={notificationMarkdownComponents}
      rehypePlugins={notificationRehypePlugins}
    />
  );
});
