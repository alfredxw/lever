import assert from "node:assert/strict";
import test from "node:test";
import {
  QuestionTimeoutFallbackAnswer,
  type Question,
  type Request,
} from "../src/api/types.gen.ts";
import {
  QUESTION_TIMEOUT_FALLBACK_ANSWER,
  buildQuestionAnswers,
  deriveQuestionProgress,
  formatQuestionCountdown,
  groupResolvedQuestionsByRun,
  optionHasRecommendationText,
  remainingQuestionTimeoutSeconds,
  resolveQuestionAnswer,
  resolveQuestionSummary,
  safeQuestionActionUrl,
  setQuestionCustomAnswer,
  toggleQuestionOption,
  type QuestionDraftAnswer,
} from "../src/features/chat/questionState.ts";

const singleChoice: Question = {
  id: "auth",
  header: "Auth",
  text: "Choose authentication method",
  multiple: false,
  options: [
    { id: "oauth", label: "OAuth", description: "Browser sign-in" },
    { id: "token", label: "Token", description: "Static API key" },
  ],
};

const choiceOnly: Question = {
  ...singleChoice,
  id: "mode",
  allowCustom: false,
};

const multiOptional: Question = {
  id: "areas",
  header: "Areas",
  text: "Select optional areas",
  multiple: true,
  allowCustom: false,
  required: false,
  options: [
    { id: "ui", label: "UI" },
    { id: "api", label: "API" },
  ],
};

const prefilledText: Question = {
  id: "notes",
  header: "Notes",
  text: "Edit release notes",
  multiple: false,
  required: false,
  initialAnswer: "Initial text",
  options: [],
};

test("single-select toggles cleanly and replaces custom answer", () => {
  let draft: QuestionDraftAnswer = {};
  draft = setQuestionCustomAnswer(singleChoice, draft, "Custom SSO");
  assert.deepEqual(resolveQuestionAnswer(singleChoice, draft), ["Custom SSO"]);

  draft = toggleQuestionOption(singleChoice, draft, "oauth");
  assert.deepEqual(resolveQuestionAnswer(singleChoice, draft), ["oauth"]);
  assert.equal(draft.customAnswer, "");

  draft = toggleQuestionOption(singleChoice, draft, "token");
  assert.deepEqual(resolveQuestionAnswer(singleChoice, draft), ["token"]);
});

test("typing custom answer clears selection only when non-empty and respects allowCustom=false", () => {
  let draft = toggleQuestionOption(singleChoice, undefined, "oauth");
  draft = setQuestionCustomAnswer(singleChoice, draft, "   ");
  assert.deepEqual(resolveQuestionAnswer(singleChoice, draft), ["oauth"]);

  draft = setQuestionCustomAnswer(singleChoice, draft, "mTLS");
  assert.deepEqual(resolveQuestionAnswer(singleChoice, draft), ["mTLS"]);
  assert.equal(draft.selectedOptionIds, undefined);

  const blocked = setQuestionCustomAnswer(choiceOnly, undefined, "ignored");
  assert.equal(resolveQuestionAnswer(choiceOnly, blocked), null);
});

test("multi-select preserves selection order and optional multi-select allows empty selection", () => {
  assert.deepEqual(resolveQuestionAnswer(multiOptional, undefined), []);
  let draft = toggleQuestionOption(multiOptional, undefined, "api");
  draft = toggleQuestionOption(multiOptional, draft, "ui");
  assert.deepEqual(resolveQuestionAnswer(multiOptional, draft), ["api", "ui"]);
  draft = toggleQuestionOption(multiOptional, draft, "api");
  assert.deepEqual(resolveQuestionAnswer(multiOptional, draft), ["ui"]);
  draft = toggleQuestionOption(multiOptional, draft, "ui");
  assert.deepEqual(resolveQuestionAnswer(multiOptional, draft), []);
});

test("initialAnswer seeds untouched draft and stays empty once cleared", () => {
  assert.deepEqual(resolveQuestionAnswer(prefilledText, undefined), [
    "Initial text",
  ]);
  const cleared = setQuestionCustomAnswer(prefilledText, undefined, "");
  assert.deepEqual(resolveQuestionAnswer(prefilledText, cleared), []);
  assert.deepEqual(
    buildQuestionAnswers([prefilledText], { notes: cleared }),
    {},
  );
});

test("buildQuestionAnswers skips optional questions and rejects missing required ones", () => {
  const optionalSingle: Question = {
    ...choiceOnly,
    id: "optional-single",
    required: false,
  };
  const questions = [choiceOnly, multiOptional, optionalSingle, prefilledText];
  assert.equal(buildQuestionAnswers(questions, {}), null);

  const answers = buildQuestionAnswers(questions, {
    mode: { selectedOptionIds: ["oauth"], touched: true },
  });
  assert.deepEqual(answers, {
    mode: ["oauth"],
    areas: [],
    notes: ["Initial text"],
  });
});

test("deriveQuestionProgress clamps index and computes advance/completion flags", () => {
  const questions = [singleChoice, multiOptional];
  const initial = deriveQuestionProgress(questions, {}, 0);
  assert.equal(initial.questionIndex, 0);
  assert.equal(initial.canAdvance, false);
  assert.equal(initial.isLastQuestion, false);
  assert.equal(initial.isComplete, false);

  const answeredFirst = deriveQuestionProgress(
    questions,
    { auth: { selectedOptionIds: ["oauth"], touched: true } },
    0,
  );
  assert.equal(answeredFirst.canAdvance, true);
  assert.equal(answeredFirst.isComplete, true);

  const clamped = deriveQuestionProgress(
    questions,
    { auth: { selectedOptionIds: ["oauth"], touched: true } },
    99,
  );
  assert.equal(clamped.questionIndex, 1);
  assert.equal(clamped.isLastQuestion, true);
  assert.equal(clamped.canAdvance, true);
});

test("question countdown helpers compute and format remaining time", () => {
  assert.equal(remainingQuestionTimeoutSeconds(undefined, 1000), null);
  assert.equal(remainingQuestionTimeoutSeconds("invalid", 1000), null);
  assert.equal(
    remainingQuestionTimeoutSeconds(
      "2026-11-28T00:01:00.000Z",
      Date.parse("2026-11-28T00:00:00.200Z"),
    ),
    60,
  );
  assert.equal(
    remainingQuestionTimeoutSeconds(
      "2026-11-28T00:00:00.000Z",
      Date.parse("2026-11-28T00:00:05.000Z"),
    ),
    0,
  );
  assert.equal(formatQuestionCountdown(0), "0:00");
  assert.equal(formatQuestionCountdown(7), "0:07");
  assert.equal(formatQuestionCountdown(180), "3:00");
  assert.equal(formatQuestionCountdown(3661), "1:01:01");
});

test("resolveQuestionSummary preserves question order, maps option labels, masks secrets, and recognizes timeout fallback", () => {
  assert.equal(QUESTION_TIMEOUT_FALLBACK_ANSWER, QuestionTimeoutFallbackAnswer);

  const summary = resolveQuestionSummary({
    status: "answered",
    autoAnswered: true,
    questions: [
      {
        id: "mode",
        header: "Deploy",
        text: "Choose deployment mode",
        options: [
          { id: "canary", label: "Canary rollout", recommended: true },
          { id: "full", label: "Full rollout" },
        ],
      },
      {
        id: "token",
        header: "Token",
        text: "API token",
        secret: true,
        options: [],
      },
      {
        id: "notes",
        header: "Notes",
        text: "Additional notes",
        options: [],
      },
      {
        id: "optional",
        header: "Optional",
        text: "Optional choice",
        options: [{ id: "a", name: "Option A" }],
      },
    ],
    answer: {
      allow: true,
      // Deliberately out of question order to verify ordering comes from questions[].
      answers: {
        notes: [QUESTION_TIMEOUT_FALLBACK_ANSWER],
        token: ["super-secret-value"],
        mode: ["canary"],
      },
    },
  });

  assert.equal(summary.outcome, "auto_answered");
  assert.deepEqual(
    summary.items.map((item) => item.question.id),
    ["mode", "token", "notes", "optional"],
  );
  assert.deepEqual(summary.items[0].selectedOptionIds, ["canary"]);
  assert.deepEqual(summary.items[0].selectedOptionLabels, ["Canary rollout"]);
  assert.equal(summary.items[1].maskedSecret, true);
  assert.deepEqual(summary.items[1].customValues, []);
  assert.equal(summary.items[2].usedRecommendationFallback, true);
  assert.deepEqual(summary.items[2].customValues, []);
  assert.equal(summary.items[3].skipped, true);
});

test("resolveQuestionSummary distinguishes dismissed and expired outcomes", () => {
  const dismissed = resolveQuestionSummary({
    status: "answered",
    questions: [singleChoice],
    answer: { allow: false, answers: {} },
  });
  assert.equal(dismissed.outcome, "dismissed");
  assert.deepEqual(dismissed.items[0].selectedOptionIds, []);

  const expired = resolveQuestionSummary({
    status: "expired",
    questions: [singleChoice],
  });
  assert.equal(expired.outcome, "expired");
});

test("optionHasRecommendationText avoids duplicate recommendation badges", () => {
  assert.equal(optionHasRecommendationText("Canary (Recommended)"), true);
  assert.equal(optionHasRecommendationText("灰度发布（推荐）"), true);
  assert.equal(optionHasRecommendationText("Canary rollout"), false);
});

test("groupResolvedQuestionsByRun deduplicates pages newest-first and keeps only resolved non-delegation questions", () => {
  const base: Request = {
    id: "q1",
    runId: "run-1",
    chatId: "chat-1",
    sessionId: "sess-1",
    kind: "question",
    title: "Input",
    detail: "",
    questions: [singleChoice],
    status: "pending",
  };
  const resolved: Request = {
    ...base,
    status: "answered",
    autoAnswered: true,
    answer: { allow: true, answers: { auth: ["oauth"] } },
  };
  const approval: Request = {
    ...base,
    id: "a1",
    kind: "approval",
    questions: [],
    status: "answered",
    answer: { allow: true, answers: {} },
  };
  const pending: Request = {
    ...base,
    id: "q2",
    status: "pending",
  };
  const grouped = groupResolvedQuestionsByRun([
    { requests: [resolved, approval, pending] },
    { requests: [base] },
  ]);
  assert.deepEqual(
    grouped.get("run-1")?.map((item) => item.id),
    ["q1"],
  );
  assert.equal(grouped.get("run-1")?.[0].autoAnswered, true);
});

test("safeQuestionActionUrl allows only http(s) URLs without credentials or control chars", () => {
  assert.deepEqual(
    safeQuestionActionUrl(
      "https://accounts.google.com/o/oauth2/v2/auth?scope=openid",
    ),
    {
      href: "https://accounts.google.com/o/oauth2/v2/auth?scope=openid",
      host: "accounts.google.com",
    },
  );
  assert.deepEqual(safeQuestionActionUrl("http://127.0.0.1:8080/callback"), {
    href: "http://127.0.0.1:8080/callback",
    host: "127.0.0.1:8080",
  });
  assert.equal(safeQuestionActionUrl(""), null);
  assert.equal(safeQuestionActionUrl("javascript:alert(1)"), null);
  assert.equal(safeQuestionActionUrl("file:///etc/passwd"), null);
  assert.equal(
    safeQuestionActionUrl("https://user:pass@example.com/auth"),
    null,
  );
  assert.equal(safeQuestionActionUrl("https://example.com/a b"), null);
});

test("question files count as answers only on enabled questions and survive changes", () => {
  const q = { ...singleChoice, allowAttachments: true };
  const files = [new File(["data"], "answer.txt")];
  const draft = { files };
  assert.equal(
    deriveQuestionProgress([q], { [q.id]: draft }, 0).isComplete,
    true,
  );
  assert.equal(resolveQuestionAnswer(singleChoice, draft), null);
  assert.deepEqual(setQuestionCustomAnswer(q, draft, "hello").files, files);
  assert.deepEqual(toggleQuestionOption(q, draft, "oauth").files, files);
});

test("question attachments keep selected choices and show in resolved summaries", () => {
  const q = { ...singleChoice, allowAttachments: true };
  const files = [new File(["data"], "answer.txt")];
  assert.deepEqual(
    resolveQuestionAnswer(q, { files, selectedOptionIds: ["oauth"] }),
    ["oauth"],
  );
  const summary = resolveQuestionSummary({
    questions: [q],
    answer: { allow: true, answers: {}, attachmentIds: { [q.id]: ["file"] } },
  });
  assert.equal(summary.items[0].skipped, false);
  assert.equal(summary.items[0].attachmentCount, 1);
});
