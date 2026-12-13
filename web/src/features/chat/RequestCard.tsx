import { useContext, useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import {
  Check,
  CircleHelp,
  LoaderCircle,
  MessageCircleQuestion,
  Send,
  ShieldCheck,
  X,
} from "lucide-react";
import { localQueryClient } from "@/api/client";
import { useHost } from "@/api/hostContext";
import type { Answer, Overview, Request } from "@/api/types.gen";
import { CodeSnippet } from "@/components/ai-elements/code-block";
import { KeepConversationOpen } from "./ComposerContext";
import { QuestionPrompt } from "./QuestionPrompt";
import { ErrorNotice } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  Item,
  ItemActions,
  ItemContent,
  ItemDescription,
  ItemFooter,
  ItemHeader,
  ItemMedia,
  ItemTitle,
} from "@/components/ui/item";

export function RequestCard({
  request,
  title = request.title,
  source,
  disabled = false,
  onSubmit,
  onClarify,
  onCancelTimeout,
  onAnswered,
}: {
  request: Request;
  title?: string;
  source?: string;
  disabled?: boolean;
  onSubmit?: (value: Answer | "allow-run") => Promise<unknown>;
  onClarify?: (question: string) => Promise<Request>;
  onCancelTimeout?: () => Promise<unknown>;
  onAnswered?: (value: Answer | "allow-run") => void;
}) {
  const { t } = useTranslation();
  const host = useHost();
  const keepOpen = useContext(KeepConversationOpen);
  const [clarifyOpen, setClarifyOpen] = useState(false);
  const [clarifyDraft, setClarifyDraft] = useState("");
  const answer = useMutation({
    onMutate: () => keepOpen?.(),
    mutationFn: (value: Answer | "allow-run") =>
      onSubmit
        ? onSubmit(value)
        : value === "allow-run"
          ? host.api(`/runs/${request.runId}/approvals`, { allow: true })
          : host.api(`/requests/${request.id}/answer`, value),
    onSuccess: (_data, value) => {
      onAnswered?.(value);
      void host.client.invalidateQueries({ queryKey: ["overview"] });
      void localQueryClient.invalidateQueries({ queryKey: ["nodes"] });
      if (onSubmit) {
        void host.client.invalidateQueries({ queryKey: ["delegations"] });
      }
    },
  });
  const clarify = useMutation({
    onMutate: () => keepOpen?.(),
    mutationFn: (question: string) =>
      onClarify
        ? onClarify(question)
        : host.api<Request>(`/requests/${request.id}/clarify`, { question }),
    onSuccess: (updated) => {
      setClarifyDraft("");
      host.client.setQueryData<Overview>(["overview"], (old) =>
        old
          ? {
              ...old,
              requests: old.requests.map((r) =>
                r.id === updated.id ? updated : r,
              ),
            }
          : old,
      );
      void host.client.invalidateQueries({ queryKey: ["overview"] });
      void localQueryClient.invalidateQueries({ queryKey: ["nodes"] });
      void host.client.invalidateQueries({ queryKey: ["chat", request.chatId] });
      void host.client.invalidateQueries({
        queryKey: ["session", request.sessionId],
      });
      void host.client.invalidateQueries({ queryKey: ["comparison"] });
    },
  });

  if (request.kind === "question" && request.questions.length > 0) {
    return (
      <QuestionPrompt
        request={request}
        title={title}
        source={source}
        variant="card"
        onSubmit={
          disabled
            ? async () => undefined
            : onSubmit
              ? async (value) => {
                  const res = await onSubmit(value);
                  onAnswered?.(value);
                  return res;
                }
              : onAnswered
                ? async (value) => {
                    const res = await host.api(`/requests/${request.id}/answer`, value);
                    onAnswered(value);
                    return res;
                  }
                : undefined
        }
        onCancelTimeout={onCancelTimeout}
      />
    );
  }

  const approval = request.kind === "approval";
  const canClarify = !disabled && (!onSubmit || Boolean(onClarify));
  const actionDisabled = disabled || answer.isPending;
  return (
    <Item
      id={`hub-record-${request.id}`}
      variant="outline"
      className="request-card bg-(--panel-background)"
      data-kind={request.kind}
      role="group"
      aria-label={source ? `${title} · ${source}` : title}
      aria-busy={answer.isPending}
    >
      <ItemHeader>
        <ItemMedia variant="icon">
          {approval ? <ShieldCheck /> : <CircleHelp />}
        </ItemMedia>
        <ItemContent className="min-w-0">
          <ItemTitle>{title}</ItemTitle>
          <ItemDescription>
            {source && <span className="block font-medium">{source}</span>}
            {t(
              approval
                ? "chat.approvalDescription"
                : "chat.questionDescription",
            )}
          </ItemDescription>
        </ItemContent>
      </ItemHeader>
      <ItemContent className="min-w-0 basis-full">
        {request.delegationAgentId ? (
          <p className="text-sm whitespace-pre-wrap wrap-break-word">
            {request.detail}
          </p>
        ) : (
          request.detail && (
            <CodeSnippet
              code={request.detail}
              title={t("chat.requestDetails")}
            />
          )
        )}
        {request.clarifications && request.clarifications.length > 0 && (
          <div className="mt-2 flex flex-col gap-2 rounded-md border border-border/60 bg-muted/40 p-2.5 text-xs">
            {request.clarifications.map((item) => (
              <div key={item.id} className="flex flex-col gap-1">
                <div className="font-medium text-foreground">
                  {t("chat.clarifyQuestionPrefix")}
                  {item.question}
                </div>
                {item.status === "pending" ? (
                  <div className="flex items-center gap-1.5 text-muted-foreground">
                    <LoaderCircle className="size-3 animate-spin motion-reduce:animate-none" />
                    <span>{t("chat.clarifyPending")}</span>
                  </div>
                ) : item.status === "failed" ? (
                  <div className="text-destructive">
                    {item.error || t("chat.clarifyFailed")}
                  </div>
                ) : (
                  <div className="whitespace-pre-wrap break-words text-muted-foreground">
                    {item.answer}
                  </div>
                )}
              </div>
            ))}
          </div>
        )}
        {clarifyOpen && canClarify && (
          <form
            className="mt-2 flex items-center gap-1.5"
            onSubmit={(event) => {
              event.preventDefault();
              const trimmed = clarifyDraft.trim();
              if (!trimmed || clarify.isPending) return;
              clarify.mutate(trimmed);
            }}
          >
            <Input
              value={clarifyDraft}
              onChange={(event) => setClarifyDraft(event.target.value)}
              placeholder={t("chat.clarifyPlaceholder")}
              disabled={clarify.isPending}
              className="h-8 text-xs"
              autoFocus
            />
            <Button
              type="submit"
              size="sm"
              variant="secondary"
              disabled={!clarifyDraft.trim() || clarify.isPending}
            >
              {clarify.isPending ? (
                <LoaderCircle className="size-3.5 animate-spin motion-reduce:animate-none" />
              ) : (
                <Send className="size-3.5" />
              )}
              {t("chat.clarifySend")}
            </Button>
          </form>
        )}
        {clarify.error && <ErrorNotice error={clarify.error} />}
        {answer.error && <ErrorNotice error={answer.error} />}
      </ItemContent>
      <ItemFooter className="justify-between gap-2">
        {canClarify ? (
          <Button
            type="button"
            variant="ghost"
            size="sm"
            disabled={actionDisabled}
            onClick={() => setClarifyOpen((prev) => !prev)}
          >
            <MessageCircleQuestion data-icon="inline-start" />
            {t("chat.clarifyButton")}
          </Button>
        ) : (
          <span />
        )}
        <ItemActions className="flex-wrap justify-end">
          {request.options?.map((option) => (
            <Button
              key={option.id}
              variant={option.allow ? "default" : "outline"}
              size="sm"
              disabled={actionDisabled}
              onClick={() =>
                answer.mutate({
                  allow: option.allow,
                  optionId: option.id,
                  answers: {},
                })
              }
            >
              {option.name}
            </Button>
          ))}
          {!request.options?.some((option) => !option.allow) && (
            <Button
              variant="outline"
              size="sm"
              disabled={actionDisabled}
              onClick={() => answer.mutate({ allow: false, answers: {} })}
            >
              <X data-icon="inline-start" />
              {t("chat.deny")}
            </Button>
          )}
          {approval && request.allowOnce && (
            <Button
              variant="outline"
              size="sm"
              disabled={actionDisabled}
              title={t("permissions.allowRunHint")}
              onClick={() => answer.mutate("allow-run")}
            >
              {t("permissions.allowRun")}
            </Button>
          )}
          {!request.options?.length && (
            <Button
              size="sm"
              disabled={actionDisabled}
              onClick={() => answer.mutate({ allow: true, answers: {} })}
            >
              {answer.isPending ? (
                <LoaderCircle
                  className="animate-spin motion-reduce:animate-none"
                  data-icon="inline-start"
                />
              ) : (
                <Check data-icon="inline-start" />
              )}
              {t(approval ? "chat.allow" : "chat.answer")}
            </Button>
          )}
        </ItemActions>
      </ItemFooter>
    </Item>
  );
}
