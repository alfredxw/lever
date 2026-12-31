import { useEffect, useRef } from "react";
import type { QueryClient } from "@tanstack/react-query";
import { active } from "@/api/client";
import type { WorkbenchOverview } from "@/components/workbench/workbenchOverview";
import {
  chatDelegationsQuery,
  chatQuery,
  prefetchChat,
  prefetchTopic,
  topicHistoryQuery,
} from "./queries";
import { taskNotesQuery } from "@/features/tasks/noteQueries";
import { preloadNextCommonHighlighter } from "@/lib/highlighter";
import {
  selectLocalPrewarmCandidates,
  type PrewarmCandidate,
} from "./idlePrewarmModel";

export { selectLocalPrewarmCandidates, type PrewarmCandidate };

const USER_IDLE_COOLDOWN_MS = 1200;
const STEP_GAP_MS = 80;

function needsWarm(client: QueryClient, candidate: PrewarmCandidate): boolean {
  if (candidate.kind === "chat") {
    const chatState = client.getQueryState(
      chatQuery(candidate.chatId).queryKey,
    );
    const delState = client.getQueryState(
      chatDelegationsQuery(candidate.chatId).queryKey,
    );
    const chatFresh = Boolean(
      chatState &&
      (chatState.fetchStatus === "fetching" ||
        (chatState.dataUpdatedAt > 0 && !chatState.isInvalidated)),
    );
    const delFresh = Boolean(
      delState &&
      (delState.fetchStatus === "fetching" ||
        (delState.dataUpdatedAt > 0 && !delState.isInvalidated)),
    );
    return !chatFresh || !delFresh;
  }
  const runsState = client.getQueryState(
    topicHistoryQuery(candidate.sessionId).queryKey,
  );
  return !(
    runsState &&
    (runsState.fetchStatus === "fetching" ||
      (runsState.dataUpdatedAt > 0 && !runsState.isInvalidated))
  );
}

/** Warm local history and common grammars between interactions and active runs. */
export function useIdleConversationPrewarm({
  enabled,
  client,
  overview,
  selectedAgentId,
  orderedAgentIds,
  clearedCursors,
}: {
  enabled: boolean;
  client: QueryClient | undefined;
  overview: WorkbenchOverview | undefined;
  selectedAgentId?: string;
  orderedAgentIds: readonly string[];
  clearedCursors?: Readonly<Record<string, number>>;
}) {
  const lastUserActivityRef = useRef<number>(Date.now());
  const latestRef = useRef({
    enabled,
    client,
    overview,
    selectedAgentId,
    orderedAgentIds,
    clearedCursors,
  });
  latestRef.current = {
    enabled,
    client,
    overview,
    selectedAgentId,
    orderedAgentIds,
    clearedCursors,
  };

  useEffect(() => {
    if (!enabled || typeof window === "undefined") return;
    const markActivity = () => {
      lastUserActivityRef.current = Date.now();
    };
    markActivity();
    const opts = { passive: true, capture: true } as const;
    window.addEventListener("pointerdown", markActivity, opts);
    window.addEventListener("keydown", markActivity, opts);
    window.addEventListener("wheel", markActivity, opts);
    return () => {
      window.removeEventListener("pointerdown", markActivity, opts);
      window.removeEventListener("keydown", markActivity, opts);
      window.removeEventListener("wheel", markActivity, opts);
    };
  }, [enabled]);

  useEffect(() => {
    if (!enabled || !client || !overview || typeof window === "undefined")
      return;
    let cancelled = false;
    let timer: number | undefined;
    let idleId: number | undefined;
    let warmedNotes = false;
    let grammarsDone = false;
    // A failed or paused query must not monopolize every subsequent idle slice.
    // Explicit hover/click still retries through the normal query path.
    let queue: PrewarmCandidate[] | undefined;

    const win = window as Window & {
      requestIdleCallback?: (
        cb: () => void,
        opts?: { timeout: number },
      ) => number;
      cancelIdleCallback?: (id: number) => void;
    };

    const schedule = (delayMs: number) => {
      if (cancelled) return;
      timer = window.setTimeout(() => {
        timer = undefined;
        if (cancelled) return;
        const run = () => {
          idleId = undefined;
          void step();
        };
        if (typeof win.requestIdleCallback === "function") {
          idleId = win.requestIdleCallback(run, { timeout: 600 });
        } else {
          run();
        }
      }, delayMs);
    };

    const step = async () => {
      if (cancelled) return;
      const cur = latestRef.current;
      if (!cur.enabled || !cur.client || !cur.overview) return;
      if (
        typeof document !== "undefined" &&
        document.visibilityState === "hidden"
      ) {
        return;
      }
      const idleElapsed = Date.now() - lastUserActivityRef.current;
      if (idleElapsed < USER_IDLE_COOLDOWN_MS) {
        schedule(USER_IDLE_COOLDOWN_MS - idleElapsed + 40);
        return;
      }
      // Do not compete with active streaming runs on the local host.
      if (cur.overview.runs.some((run) => active(run.status))) {
        schedule(1500);
        return;
      }

      // 1. Warm one common syntax grammar per idle slice so code blocks render
      //    highlighted on Frame 1 without color flash.
      if (!grammarsDone) {
        try {
          const more = await preloadNextCommonHighlighter();
          grammarsDone = !more;
        } catch {
          grammarsDone = true;
        }
        if (!cancelled) schedule(STEP_GAP_MS);
        return;
      }

      // 2. Warm shared task notes summary once so linked note pills render on Frame 1.
      if (!warmedNotes) {
        warmedNotes = true;
        const noteState = cur.client.getQueryState(taskNotesQuery.queryKey);
        if (
          !noteState ||
          (noteState.dataUpdatedAt === 0 &&
            noteState.fetchStatus !== "fetching")
        ) {
          void cur.client.prefetchQuery(taskNotesQuery);
          schedule(STEP_GAP_MS);
          return;
        }
      }

      // 3. Warm the next uncached high-priority local conversation.
      queue ??= selectLocalPrewarmCandidates({
        overview: cur.overview,
        selectedAgentId: cur.selectedAgentId,
        orderedAgentIds: cur.orderedAgentIds,
        clearedCursors: cur.clearedCursors,
      });
      let next = queue.shift();
      while (next && !needsWarm(cur.client, next)) next = queue.shift();
      if (!next) return;

      if (next.kind === "chat") {
        prefetchChat(next.chatId, cur.client);
      } else {
        prefetchTopic(next.sessionId, next.chatId, cur.client);
      }
      schedule(STEP_GAP_MS);
    };

    const resume = () => {
      if (
        document.visibilityState === "visible" &&
        timer === undefined &&
        idleId === undefined
      ) {
        schedule(USER_IDLE_COOLDOWN_MS);
      }
    };
    document.addEventListener("visibilitychange", resume);
    schedule(USER_IDLE_COOLDOWN_MS);
    return () => {
      document.removeEventListener("visibilitychange", resume);
      cancelled = true;
      if (timer !== undefined) window.clearTimeout(timer);
      if (idleId !== undefined) win.cancelIdleCallback?.(idleId);
    };
  }, [enabled, client, overview, selectedAgentId]);
}
