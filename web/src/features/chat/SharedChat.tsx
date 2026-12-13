import { useMutation, useQuery } from "@tanstack/react-query";
import { ArrowUp, LoaderCircle } from "lucide-react";
import { useCallback, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { APIError } from "@/api/client";
import { useHost } from "@/api/hostContext";
import type { SharedHistory } from "@/api/types.gen";
import { ErrorNotice, Loading } from "@/components/common";
import {
  InputGroup,
  InputGroupAddon,
  InputGroupButton,
} from "@/components/ui/input-group";
import {
  MessageScrollerProvider,
  MessageTimeline,
  useFloatingDockHeight,
  useMessageScroller,
} from "@/components/ui/message-scroller";
import { ComposerInput, type ComposerInputHandle } from "./ComposerInput";
import {
  ImagePreview,
  ImagePreviewProvider,
  useImagePreview,
} from "./ImagePreview";
import { hostFileSource } from "@/features/files/fileSource";
import { resolveChatFile } from "./chatFileLinks";
import type { ChatFileSelection, ChatFiles } from "./ChatResponse";
import { sharedExchanges, SharedTurn } from "./SharedTranscript";
import { useComposerDraft, useDraftScope } from "./composerDraft";
import { isLeverReference, serializePrompt, textPrompt } from "./prompt";
import {
  sharedConversationKey,
  sharedConversationPath,
  sharedRuntimeName,
  type SharedConversationRef,
} from "./sharedConversations";
import {
  ConversationFindBar,
  useConversationFind,
} from "./ConversationFindBar";
import {
  countLocalSharedTurnMatches,
  type FindEntryHit,
} from "./conversationFindModel";

export function SharedChat({
  conversation,
  onOpenFile,
  active = true,
  focusedPane = active,
  findRequestKey = 0,
  onFindHandled,
}: {
  conversation: SharedConversationRef;
  onOpenFile?: (file: ChatFileSelection) => void;
  active?: boolean;
  focusedPane?: boolean;
  findRequestKey?: number;
  onFindHandled?: (key: number) => void;
}) {
  return (
    <MessageScrollerProvider
      key={sharedConversationKey(conversation)}
      active={active}
    >
      <ImagePreviewProvider>
        <SharedChatContent
          conversation={conversation}
          onOpenFile={onOpenFile}
          active={active}
          focusedPane={focusedPane}
          findRequestKey={findRequestKey}
          onFindHandled={onFindHandled}
        />
      </ImagePreviewProvider>
    </MessageScrollerProvider>
  );
}

const pageSize = 100;
const historyLimit = 1200;
const turnKey = (turn: { id: string }) => turn.id;

function SharedChatContent({
  conversation,
  onOpenFile,
  active,
  focusedPane,
  findRequestKey,
  onFindHandled,
}: {
  conversation: SharedConversationRef;
  onOpenFile?: (file: ChatFileSelection) => void;
  active: boolean;
  focusedPane: boolean;
  findRequestKey: number;
  onFindHandled?: (key: number) => void;
}) {
  const { t } = useTranslation();
  const host = useHost();
  const preview = useImagePreview();
  const scroller = useMessageScroller();
  const [composerDockRef, composerDockHeight] =
    useFloatingDockHeight<HTMLDivElement>();
  const [limit, setLimit] = useState(pageSize);
  const pageAnchors = useRef(new Set<string>());
  const path = sharedConversationPath(conversation);
  const key = sharedConversationKey(conversation);
  const runtime = sharedRuntimeName(conversation.runtime);
  const queryKey = ["shared-history", key];
  const history = useQuery({
    queryKey: [...queryKey, limit],
    queryFn: ({ signal }) =>
      host.api<SharedHistory>(`${path}?limit=${limit}`, undefined, "GET", signal),
    initialData: () =>
      host.client.getQueryData<SharedHistory>([...queryKey, limit - pageSize]),
    staleTime: 0,
    refetchInterval: 2000,
    refetchOnWindowFocus: true,
    retry: false,
  });
  const scope = useDraftScope();
  const [draft, setDraft] = useComposerDraft(scope + key);
  const textbox = useRef<ComposerInputHandle>(null);
  const prompt = serializePrompt(draft.content);
  const input = prompt.text.trim();
  const hasLeverReferences = prompt.references.some(isLeverReference);
  const data = history.data;
  const activity =
    data?.conversation.activity ??
    (data?.busy ? { status: "running" } : undefined);
  const blocked =
    hasLeverReferences ||
    !data?.canSend ||
    (conversation.runtime === "codex" && !!activity);
  const cwd = data?.conversation.cwd;
  const files = useMemo<ChatFiles | undefined>(
    () =>
      onOpenFile
        ? {
            resolve: (href) => {
              const resolved = resolveChatFile(
                href,
                undefined,
                [],
                window.location.origin,
                cwd,
              );
              return resolved
                ? { ...resolved.file, source: hostFileSource }
                : null;
            },
            open: onOpenFile,
          }
        : undefined,
    [cwd, onOpenFile],
  );
  const turns = useMemo(
    () => sharedExchanges(data?.messages ?? [], pageAnchors.current, activity),
    [data?.messages, activity],
  );
  const findScope = useMemo(
    () => ({ kind: "shared" as const, id: key }),
    [key],
  );
  const loadedOrder = useMemo(() => turns.map(turnKey), [turns]);
  const computeLocalHits = useCallback(
    (q: string): FindEntryHit[] => {
      const out: FindEntryHit[] = [];
      for (const turn of turns) {
        const count = countLocalSharedTurnMatches(turn.prompt, turn.reply, q);
        if (count > 0) out.push({ entryId: turn.id, count });
      }
      return out;
    },
    [turns],
  );
  const find = useConversationFind({
    scope: findScope,
    active: active && !preview.file,
    focused: focusedPane,
    findRequestKey,
    onFindHandled,
    loadedOrder,
    computeLocalHits,
    hasNewer: false,
  });
  const send = useMutation({
    mutationFn: (text: string) => host.api(path, { text }),
    onSuccess: (_, text) => {
      if (preview.file) preview.close({ restoreFocus: false });
      setDraft((current) =>
        serializePrompt(current.content).text.trim() === text
          ? { ...current, content: textPrompt("") }
          : current,
      );
      void host.client.invalidateQueries({ queryKey });
      void host.client.invalidateQueries({
        queryKey: ["shared-conversations"],
      });
      scroller.current?.scrollToEnd();
    },
    onError: () => void history.refetch(),
  });
  const submit = () => {
    if (input && !blocked && !send.isPending && !history.isError)
      send.mutate(input);
  };
  const sendError =
    send.error instanceof APIError
      ? ({
          409: t("shared.busy"),
          502: t("shared.unconfirmed"),
          503: t("shared.openOriginal"),
        }[send.error.status] ?? send.error.message)
      : send.error?.message;

  if (!data) {
    return history.error ? (
      <ErrorNotice error={history.error} retry={() => void history.refetch()} />
    ) : (
      <Loading />
    );
  }

  return (
    <div className="chat-panel">
      <div className="relative flex min-h-0 flex-1 flex-col overflow-hidden">
        {!preview.file && (
          <ConversationFindBar
            open={find.open}
            query={find.query}
            current={find.current}
            total={find.total}
            searching={find.searching}
            placeholder={t("conversationFind.placeholderChat")}
            inputRef={find.inputRef}
            onQueryChange={find.onQueryChange}
            onNext={find.onNext}
            onPrevious={find.onPrevious}
            onClose={find.onClose}
          />
        )}
        <MessageTimeline
          items={turns}
          itemKey={turnKey}
          busy={activity?.status === "running"}
          inert={!!preview.file}
          bottomInset={composerDockHeight}
          overlay={<ImagePreview />}
          onLoadEarlier={
            data.more &&
            limit < historyLimit &&
            !history.isFetching &&
            !history.error
              ? () => {
                  const first = turns[0];
                  if (first && !first.prompt) pageAnchors.current.add(first.id);
                  setLimit(Math.min(limit + pageSize, historyLimit));
                }
              : undefined
          }
          notice={
            history.error && (
              <ErrorNotice
                error={history.error}
                retry={() => void history.refetch()}
              />
            )
          }
        >
          {(turn, index) => (
            <SharedTurn
              turn={turn}
              path={path}
              runtime={runtime}
              activity={index === turns.length - 1 ? activity : undefined}
              files={files}
            />
          )}
        </MessageTimeline>
      </div>
      <div
        ref={composerDockRef}
        className="chat-composer-wrap composer-dock-floating"
      >
        <InputGroup className="composer">
          {(hasLeverReferences || sendError) && (
            <InputGroupAddon align="block-start">
              <p role="alert" className="reference-error">
                {hasLeverReferences
                  ? t("composer.sharedReferences")
                  : sendError}
              </p>
            </InputGroupAddon>
          )}
          <ComposerInput
            chatId={key}
            provider={conversation.provider}
            scopeKey={key}
            fixedDestination
            suggestions={false}
            canStartComparison={false}
            value={draft.content}
            empty={!input}
            onChange={(content) =>
              setDraft((current) => ({ ...current, content }))
            }
            onCommand={() => {}}
            textbox={textbox}
            onSubmit={submit}
            label={t("chat.message")}
            placeholder={t("shared.reply", { runtime })}
            disabled={send.isPending}
          />
          <InputGroupAddon align="block-end" className="justify-between">
            <span
              role="status"
              className="min-w-0 truncate text-xs font-normal"
            >
              {!data.canSend ? t("shared.openOriginal") : ""}
            </span>
            <InputGroupButton
              variant="default"
              size="icon-sm"
              className="send-button rounded-full"
              aria-label={t("chat.send")}
              disabled={!input || blocked || send.isPending || history.isError}
              onClick={submit}
            >
              {send.isPending ? (
                <LoaderCircle className="animate-spin" />
              ) : (
                <ArrowUp />
              )}
            </InputGroupButton>
          </InputGroupAddon>
        </InputGroup>
      </div>
    </div>
  );
}
