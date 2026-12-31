import { useLayoutEffect, useRef } from "react";
import { useQueryClient, type UseInfiniteQueryResult } from "@tanstack/react-query";
import type { Overview, Run } from "@/api/types.gen";
import { useMessageScroller } from "@/components/ui/message-scroller";
import { pickFirstUnreadRun } from "./unreadStart";

const maxUnreadPages = 5;

type PendingUnread = {
  readCursor: number;
  unreadSequence: number;
  pagesFetched: number;
  scrolledId?: string;
};

export function useUnreadStart({
  active,
  ready,
  suppressed,
  sessionKey = "",
  readCursor,
  unreadSequence,
  latestCursor,
  oldestPagedRunId,
  runs,
  view,
}: {
  active: boolean;
  ready: boolean;
  suppressed: boolean;
  sessionKey?: string;
  readCursor: number;
  unreadSequence: number;
  latestCursor: number | undefined;
  oldestPagedRunId?: string;
  runs: readonly Run[];
  view: UseInfiniteQueryResult;
}) {
  const queryClient = useQueryClient();
  const scroller = useMessageScroller();
  const wasActive = useRef(false);
  const lastSessionKey = useRef(sessionKey);
  const pendingRef = useRef<PendingUnread | null>(null);
  const {
    data,
    error,
    isFetching,
    isStale,
    hasNextPage,
    isFetchNextPageError,
    fetchNextPage,
  } = view;

  useLayoutEffect(() => {
    if (!active) {
      wasActive.current = false;
      lastSessionKey.current = sessionKey;
      pendingRef.current = null;
      return;
    }
    if (!wasActive.current || lastSessionKey.current !== sessionKey) {
      wasActive.current = true;
      lastSessionKey.current = sessionKey;
      pendingRef.current =
        !suppressed && unreadSequence > readCursor
          ? { readCursor, unreadSequence, pagesFetched: 0 }
          : null;
    }
    if (suppressed) {
      pendingRef.current = null;
      return;
    }
    const pending = pendingRef.current;
    if (!pending || !ready || !data || latestCursor === undefined) return;
    if (
      pending.scrolledId &&
      !runs.some((run) => run.id === pending.scrolledId)
    ) {
      pending.scrolledId = undefined;
    }

    const { run: target, matched } = pickFirstUnreadRun(
      runs,
      pending.readCursor,
      queryClient.getQueryData<Overview>(["overview"])?.conversations
        .find((conversation) => conversation.id === sessionKey)?.readAhead,
    );
    const stale =
      latestCursor < pending.unreadSequence &&
      (isFetching || isStale) &&
      !error;
    if (stale) {
      // Pre-align when SSE already updated the run in cache so retained tabs do
      // not flash the bottom while the page cursor refreshes.
      if (
        matched &&
        target &&
        pending.scrolledId !== target.id &&
        scroller.current?.scrollToMessage(target.id, "start", {
          rememberPosition: true,
        })
      ) {
        pending.scrolledId = target.id;
      }
      return;
    }

    const needsEarlierPage =
      (pending.readCursor > 0 || !target) &&
      hasNextPage &&
      pending.pagesFetched < maxUnreadPages &&
      !isFetchNextPageError &&
      ((matched && target?.id === (oldestPagedRunId ?? runs[0]?.id)) ||
        !target);
    if (needsEarlierPage) {
      if (!isFetching) {
        pending.pagesFetched += 1;
        pending.scrolledId = undefined;
        void fetchNextPage({ cancelRefetch: false });
      }
      return;
    }

    if (!target) {
      pendingRef.current = null;
      return;
    }
    if (!scroller.current) return;
    if (
      pending.scrolledId === target.id ||
      scroller.current.scrollToMessage(target.id, "start", {
        rememberPosition: true,
      })
    ) {
      pendingRef.current = null;
    }
  }, [
    active,
    ready,
    suppressed,
    sessionKey,
    readCursor,
    unreadSequence,
    latestCursor,
    oldestPagedRunId,
    runs,
    data,
    error,
    isFetching,
    isStale,
    hasNextPage,
    isFetchNextPageError,
    fetchNextPage,
    scroller,
    queryClient,
  ]);
}
