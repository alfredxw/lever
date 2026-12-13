import { createContext, useContext, useMemo } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { clientApi } from "@/api/client";
import { useHost } from "@/api/hostContext";
import type {
  ChangeAction,
  ChangeActionMode,
  ChangeActionSettings,
  Overview,
} from "@/api/types.gen";
import type { DiffFeedbackTarget } from "./reviewDraft";
import {
  defaultChangeActionSettings,
  formatChangeActionPrompt,
  resolveEffectiveChangeActions,
  resolveGlobalChangeActions,
  type ChangeActionPromptContext,
  type ResolvedChangeAction,
} from "./changeActionsLogic";

export {
  changeActionModes,
  defaultChangeActionSettings,
  effectiveChangeActionMode,
  findLatestChangeRunId,
  formatChangeActionPrompt,
  isBackgroundTopicMode,
  resolveEffectiveChangeActions,
  resolveGlobalChangeActions,
  runHasVisibleChanges,
  type ChangeActionPromptContext,
  type ChangeActionRepoTarget,
  type ResolvedChangeAction,
} from "./changeActionsLogic";

export interface ChangeActionDispatch {
  target: DiffFeedbackTarget;
  text: string;
  mode: ChangeActionMode;
  label?: string;
}

export interface ChangeActionsContextValue {
  settings: ChangeActionSettings;
  runAction: (dispatch: ChangeActionDispatch) => void;
  openManager?: (agentId?: string) => void;
}

export const ChangeActionsContext =
  createContext<ChangeActionsContextValue | null>(null);

export function buildDefaultChangeActions(
  t: (key: string) => string,
): ChangeAction[] {
  return [
    {
      id: "builtin-commit",
      label: t("changeActions.default.commit.label"),
      prompt: t("changeActions.default.commit.prompt"),
      mode: "fill",
      enabled: true,
    },
    {
      id: "builtin-push",
      label: t("changeActions.default.push.label"),
      prompt: t("changeActions.default.push.prompt"),
      mode: "fill",
      enabled: true,
    },
    {
      id: "builtin-commit-push",
      label: t("changeActions.default.commitPush.label"),
      prompt: t("changeActions.default.commitPush.prompt"),
      mode: "fill",
      enabled: true,
    },
    {
      id: "builtin-create-pr",
      label: t("changeActions.default.createPr.label"),
      prompt: t("changeActions.default.createPr.prompt"),
      mode: "fill",
      enabled: true,
    },
  ];
}

export function useDefaultChangeActions(): ChangeAction[] {
  const { t, i18n } = useTranslation();
  return useMemo(
    () => buildDefaultChangeActions(t),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [t, i18n.language],
  );
}

export function useChangeActionSettings(enabled = true) {
  return useQuery({
    queryKey: ["change-actions-settings"],
    queryFn: ({ client, signal }) =>
      clientApi<ChangeActionSettings>(
        client,
        "/settings/change-actions",
        undefined,
        undefined,
        signal,
      ),
    enabled,
  });
}

export function useSaveChangeActionSettings() {
  const host = useHost();
  return useMutation({
    mutationFn: (settings: ChangeActionSettings) =>
      host.api<ChangeActionSettings>("/settings/change-actions", settings, "PUT"),
    onSuccess: (saved) => {
      host.client.setQueryData(["change-actions-settings"], saved);
      host.client.setQueryData<Overview>(["overview"], (current) =>
        current ? { ...current, changeActionSettings: saved } : current,
      );
    },
  });
}

export function useResolvedGlobalChangeActions(
  settings: ChangeActionSettings | undefined,
): ChangeAction[] {
  const defaults = useDefaultChangeActions();
  return useMemo(
    () => resolveGlobalChangeActions(settings, defaults),
    [settings, defaults],
  );
}

export function useEffectiveChangeActions(
  scopedActions: readonly ChangeAction[] | undefined,
  settingsOverride?: ChangeActionSettings,
): {
  actions: ResolvedChangeAction[];
  trigger: (
    action: ResolvedChangeAction,
    target: DiffFeedbackTarget,
    context?: ChangeActionPromptContext,
    modeOverride?: ChangeActionMode,
  ) => void;
  context: ChangeActionsContextValue | null;
} {
  const ctx = useContext(ChangeActionsContext);
  const defaults = useDefaultChangeActions();
  const settings =
    settingsOverride ?? ctx?.settings ?? defaultChangeActionSettings;
  const actions = useMemo(
    () => resolveEffectiveChangeActions(settings, scopedActions, defaults),
    [settings, scopedActions, defaults],
  );
  return {
    actions,
    context: ctx,
    trigger: (action, target, promptContext, modeOverride) => {
      if (!ctx) return;
      const text = formatChangeActionPrompt(action.prompt, promptContext);
      if (!text) return;
      ctx.runAction({
        target,
        text,
        mode: modeOverride ?? action.mode,
        label: action.label,
      });
    },
  };
}
