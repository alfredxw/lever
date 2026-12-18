import type { Question, Request } from "@/api/types.gen";

export const QUESTION_TIMEOUT_FALLBACK_ANSWER =
  "No user response before timeout. Please proceed with your recommended option.";

export type QuestionLikeOption = {
  id: string;
  label?: string;
  name?: string;
  description?: string;
  preview?: string;
  recommended?: boolean;
};

export type QuestionLike = {
  id: string;
  header?: string;
  text: string;
  actionUrl?: string;
  actionLabel?: string;
  multiple?: boolean;
  secret?: boolean;
  options?: readonly QuestionLikeOption[];
};

export function safeQuestionActionUrl(
  raw?: string,
): { href: string; host: string } | null {
  const trimmed = raw?.trim();
  if (!trimmed || trimmed.length > 8192) return null;
  if (/[\s\x00-\x1f\x7f]/.test(trimmed)) return null;
  try {
    const parsed = new URL(trimmed);
    if (
      (parsed.protocol !== "http:" && parsed.protocol !== "https:") ||
      !parsed.host ||
      parsed.username ||
      parsed.password
    ) {
      return null;
    }
    return { href: parsed.toString(), host: parsed.host };
  } catch {
    return null;
  }
}

export type QuestionRequestLike = {
  status?: string;
  autoAnswered?: boolean;
  questions?: readonly QuestionLike[];
  answer?: {
    allow?: boolean;
    answers?: Record<string, string[]>;
    attachmentIds?: Record<string, string[]>;
  };
};

export type ResolvedQuestionOutcome =
  | "auto_answered"
  | "answered"
  | "dismissed"
  | "expired";

export type ResolvedQuestionItem = {
  question: QuestionLike;
  label: string;
  selectedOptionIds: string[];
  selectedOptionLabels: string[];
  customValues: string[];
  attachmentCount?: number;
  usedRecommendationFallback: boolean;
  maskedSecret: boolean;
  skipped: boolean;
};

export type ResolvedQuestionSummary = {
  outcome: ResolvedQuestionOutcome;
  items: ResolvedQuestionItem[];
};

const recommendationMarkerPattern =
  /(?:^|[\s([（【—\-:：])recommended(?:$|[\s)\]）】—\-:：,.!])|(?:^|[\s([（【—\-:：])推荐(?:$|[\s)\]）】—\-:：，。！使选])/i;

export function optionHasRecommendationText(label: string): boolean {
  return recommendationMarkerPattern.test(label.trim());
}

export function optionDisplayLabel(option: QuestionLikeOption): string {
  return option.label?.trim() || option.name?.trim() || option.id;
}

export function resolveQuestionSummary(
  request: QuestionRequestLike,
): ResolvedQuestionSummary {
  let outcome: ResolvedQuestionOutcome = "answered";
  if (request.status === "expired") {
    outcome = "expired";
  } else if (request.answer?.allow === false) {
    outcome = "dismissed";
  } else if (request.autoAnswered) {
    outcome = "auto_answered";
  }

  const answeredMap =
    outcome === "dismissed" || outcome === "expired"
      ? undefined
      : request.answer?.answers;

  const items: ResolvedQuestionItem[] = (request.questions ?? []).map(
    (question) => {
      const header = question.header?.trim();
      const label = header || question.text;
      const rawValues = (answeredMap?.[question.id] ?? []).filter(
        (value) => value.trim().length > 0,
      );

      if (question.secret) {
        return {
          question,
          label,
          selectedOptionIds: [],
          selectedOptionLabels: [],
          customValues: [],
          usedRecommendationFallback: false,
          maskedSecret: rawValues.length > 0,
          skipped: rawValues.length === 0,
        };
      }

      const attachmentCount =
        answeredMap && request.answer?.attachmentIds?.[question.id]?.length;
      const optionById = new Map<string, QuestionLikeOption>();
      for (const option of question.options ?? []) {
        optionById.set(option.id, option);
      }

      const selectedOptionIds: string[] = [];
      const selectedOptionLabels: string[] = [];
      const customValues: string[] = [];
      let usedRecommendationFallback = false;

      for (const raw of rawValues) {
        if (raw === QUESTION_TIMEOUT_FALLBACK_ANSWER) {
          usedRecommendationFallback = true;
          continue;
        }
        const matched = optionById.get(raw);
        if (matched) {
          if (!selectedOptionIds.includes(matched.id)) {
            selectedOptionIds.push(matched.id);
            selectedOptionLabels.push(optionDisplayLabel(matched));
          }
        } else {
          customValues.push(raw);
        }
      }

      return {
        question,
        label,
        selectedOptionIds,
        selectedOptionLabels,
        customValues,
        usedRecommendationFallback,
        maskedSecret: false,
        ...(attachmentCount ? { attachmentCount } : {}),
        skipped: rawValues.length === 0 && !attachmentCount,
      };
    },
  );

  return { outcome, items };
}

export function isResolvedQuestionRequest(request: Request): boolean {
  return (
    request.status !== "pending" &&
    request.kind === "question" &&
    !request.delegationAgentId &&
    request.questions.length > 0
  );
}

export function groupResolvedQuestionsByRun(
  pages: readonly { requests?: Request[] }[] | undefined,
): Map<string, Request[]> {
  const byId = new Map<string, Request>();
  if (pages) {
    // Pages are ordered newest-first; apply older pages first so newer status wins.
    for (let i = pages.length - 1; i >= 0; i--) {
      for (const request of pages[i].requests ?? []) {
        byId.set(request.id, request);
      }
    }
  }
  const byRun = new Map<string, Request[]>();
  for (const request of byId.values()) {
    if (!isResolvedQuestionRequest(request)) continue;
    const list = byRun.get(request.runId);
    if (list) list.push(request);
    else byRun.set(request.runId, [request]);
  }
  return byRun;
}

export type QuestionDraftAnswer = {
  files?: File[];
  selectedOptionIds?: string[];
  customAnswer?: string;
  touched?: boolean;
};

export type QuestionRequestDraft = {
  answers: Record<string, QuestionDraftAnswer>;
  questionIndex: number;
};

export type QuestionProgress = {
  questionIndex: number;
  activeQuestion: Question | null;
  activeDraft: QuestionDraftAnswer | undefined;
  selectedOptionIds: string[];
  customAnswer: string;
  usingCustomAnswer: boolean;
  resolvedAnswer: string[] | null;
  answeredCount: number;
  isLastQuestion: boolean;
  canAdvance: boolean;
  isComplete: boolean;
};

export function allowsCustomAnswer(question: Question): boolean {
  return question.allowCustom !== false;
}

export function isQuestionRequired(question: Question): boolean {
  return question.required !== false;
}

export function remainingQuestionTimeoutSeconds(
  expiresAt: string | undefined,
  nowMs = Date.now(),
): number | null {
  if (!expiresAt) return null;
  const deadlineMs = Date.parse(expiresAt);
  if (!Number.isFinite(deadlineMs)) return null;
  return Math.max(0, Math.ceil((deadlineMs - nowMs) / 1000));
}

export function formatQuestionCountdown(seconds: number): string {
  const clamped = Math.max(0, Math.ceil(seconds));
  const hours = Math.floor(clamped / 3600);
  const minutes = Math.floor((clamped % 3600) / 60);
  const secs = clamped % 60;
  const pad = (n: number) => String(n).padStart(2, "0");
  if (hours > 0) {
    return `${hours}:${pad(minutes)}:${pad(secs)}`;
  }
  return `${minutes}:${pad(secs)}`;
}

export function normalizeSelectedOptionIds(
  question: Question,
  values: readonly string[] | undefined,
): string[] {
  if (!Array.isArray(values) || values.length === 0) return [];
  const valid = new Set(question.options.map((option) => option.id));
  const out: string[] = [];
  for (const value of values) {
    if (valid.has(value) && !out.includes(value)) {
      out.push(value);
    }
  }
  return out;
}

export function effectiveCustomAnswer(
  question: Question,
  draft: QuestionDraftAnswer | undefined,
): string {
  if (!allowsCustomAnswer(question)) return "";
  if (draft?.touched || draft?.customAnswer !== undefined) {
    return draft.customAnswer ?? "";
  }
  return question.initialAnswer ?? "";
}

export function hasCustomAnswerValue(
  question: Question,
  draft: QuestionDraftAnswer | undefined,
): boolean {
  const custom = effectiveCustomAnswer(question, draft);
  return question.initialAnswer !== undefined
    ? custom.length > 0
    : custom.trim().length > 0;
}

export function resolveQuestionAnswer(
  question: Question,
  draft: QuestionDraftAnswer | undefined,
): string[] | null {
  if (allowsCustomAnswer(question)) {
    const custom = effectiveCustomAnswer(question, draft);
    if (question.initialAnswer !== undefined) {
      if (custom.length > 0) return [custom];
    } else if (custom.trim().length > 0) {
      return [custom.trim()];
    }
  }

  const attached =
    question.allowAttachments &&
    !question.secret &&
    allowsCustomAnswer(question) &&
    draft?.files?.length;
  if (question.options.length === 0) {
    return isQuestionRequired(question) && !attached ? null : [];
  }

  const selected = normalizeSelectedOptionIds(
    question,
    draft?.selectedOptionIds,
  );
  if (selected.length > 0) {
    return selected;
  }
  if (attached || (question.multiple && !isQuestionRequired(question))) {
    return [];
  }
  return null;
}

export function toggleQuestionOption(
  question: Question,
  draft: QuestionDraftAnswer | undefined,
  optionId: string,
): QuestionDraftAnswer {
  if (!question.options.some((option) => option.id === optionId)) {
    return draft ?? {};
  }
  if (question.multiple) {
    const current = normalizeSelectedOptionIds(
      question,
      draft?.selectedOptionIds,
    );
    const next = current.includes(optionId)
      ? current.filter((id) => id !== optionId)
      : [...current, optionId];
    return {
      ...(draft?.files ? { files: draft.files } : {}),
      touched: true,
      customAnswer: "",
      ...(next.length > 0 ? { selectedOptionIds: next } : {}),
    };
  }
  return {
    ...(draft?.files ? { files: draft.files } : {}),
    touched: true,
    customAnswer: "",
    selectedOptionIds: [optionId],
  };
}

export function setQuestionCustomAnswer(
  question: Question,
  draft: QuestionDraftAnswer | undefined,
  value: string,
): QuestionDraftAnswer {
  if (!allowsCustomAnswer(question)) {
    return draft ?? {};
  }
  const keepSelected =
    question.initialAnswer === undefined && value.trim().length === 0;
  const selected = keepSelected
    ? normalizeSelectedOptionIds(question, draft?.selectedOptionIds)
    : [];
  return {
    ...(draft?.files ? { files: draft.files } : {}),
    touched: true,
    customAnswer: value,
    ...(selected.length > 0 ? { selectedOptionIds: selected } : {}),
  };
}

export function buildQuestionAnswers(
  questions: readonly Question[],
  draftAnswers: Record<string, QuestionDraftAnswer>,
): Record<string, string[]> | null {
  const result: Record<string, string[]> = {};
  for (const question of questions) {
    const resolved = resolveQuestionAnswer(question, draftAnswers[question.id]);
    if (resolved === null) {
      if (!isQuestionRequired(question)) continue;
      return null;
    }
    if (resolved.length > 0) {
      result[question.id] = resolved;
    } else if (question.multiple && !isQuestionRequired(question)) {
      result[question.id] = [];
    }
  }
  return result;
}

export function deriveQuestionProgress(
  questions: readonly Question[],
  draftAnswers: Record<string, QuestionDraftAnswer>,
  questionIndex: number,
): QuestionProgress {
  const normalizedIndex =
    questions.length === 0
      ? 0
      : Math.max(0, Math.min(questionIndex, questions.length - 1));
  const activeQuestion = questions[normalizedIndex] ?? null;
  const activeDraft = activeQuestion
    ? draftAnswers[activeQuestion.id]
    : undefined;
  const customAnswer = activeQuestion
    ? effectiveCustomAnswer(activeQuestion, activeDraft)
    : "";
  const usingCustomAnswer = activeQuestion
    ? hasCustomAnswerValue(activeQuestion, activeDraft)
    : false;
  const selectedOptionIds =
    activeQuestion && !usingCustomAnswer
      ? normalizeSelectedOptionIds(
          activeQuestion,
          activeDraft?.selectedOptionIds,
        )
      : [];
  const resolvedAnswer = activeQuestion
    ? resolveQuestionAnswer(activeQuestion, activeDraft)
    : null;
  const answeredCount = questions.reduce(
    (count, question) =>
      resolveQuestionAnswer(question, draftAnswers[question.id]) !== null
        ? count + 1
        : count,
    0,
  );
  const isLastQuestion =
    questions.length === 0 || normalizedIndex >= questions.length - 1;
  const canAdvance =
    activeQuestion !== null &&
    (resolvedAnswer !== null || !isQuestionRequired(activeQuestion));
  return {
    questionIndex: normalizedIndex,
    activeQuestion,
    activeDraft,
    selectedOptionIds,
    customAnswer,
    usingCustomAnswer,
    resolvedAnswer,
    answeredCount,
    isLastQuestion,
    canAdvance,
    isComplete: buildQuestionAnswers(questions, draftAnswers) !== null,
  };
}
