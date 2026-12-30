import type { ChangeEvent, KeyboardEvent } from "react";
import { ChevronDown, RotateCcw } from "lucide-react";
import { useTranslation } from "react-i18next";
import type {
  PersonalChannelReplyMode,
  PersonalChannelRoute,
  PersonalChannelSettings,
} from "@/api/types.gen";
import { Button } from "@/components/ui/button";
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "@/components/ui/collapsible";
import { FieldError, FieldGroup } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { SearchableSelect } from "@/components/ui/searchable-select";
import { Textarea } from "@/components/ui/textarea";
import {
  SettingsChoiceRow,
  SettingsRow,
} from "@/features/settings/SettingsControls";
import type { AutoSaveMode } from "@/lib/autoSave";
import {
  CUSTOM_REACTION_OPTION as customReactionOption,
  FEISHU_REACTION_ICONS as reactionIcons,
  feishuReactionOption as reactionOption,
} from "./feishuReactions";
import {
  effectiveChannelReplyMode,
  PERSONAL_REPLY_MODES,
  summarizeRouteOverrides,
} from "./larkxArchiveModel";

export type RouteDraft = PersonalChannelRoute & {
  key: string;
  input: string;
  customReaction: boolean;
  contextLimitText: string;
};

const INHERIT_OPTION = "__inherit__";

export function PersonalRouteOverrides({
  idPrefix,
  route,
  globalSettings,
  builtinLarkx,
  supportsChannelModel,
  open,
  onOpenChange,
  emojiInvalid,
  emojiEmpty,
  touchedEmoji,
  onTouchEmoji,
  onResetTouchEmoji,
  limitInvalid,
  onChange,
  onFlush,
  onKeyDown,
}: {
  idPrefix: string;
  route: RouteDraft;
  globalSettings: PersonalChannelSettings;
  builtinLarkx: boolean;
  supportsChannelModel: boolean;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  emojiInvalid: boolean;
  emojiEmpty: boolean;
  touchedEmoji: boolean;
  onTouchEmoji: () => void;
  onResetTouchEmoji: () => void;
  limitInvalid: boolean;
  onChange: (patch: Partial<RouteDraft>, mode: AutoSaveMode) => void;
  onFlush: () => void;
  onKeyDown: (event: KeyboardEvent<HTMLInputElement>) => void;
}) {
  const { t } = useTranslation();
  const globalReplyMode = effectiveChannelReplyMode(globalSettings);
  const activeReplyMode = route.replyMode || globalReplyMode;

  const globalReactionKey = globalSettings.reaction.trim();
  const globalReactionEmoji = globalReactionKey
    ? reactionIcons.get(globalReactionKey)
    : undefined;
  const globalReactionOpt = globalReactionKey
    ? reactionOption(globalReactionKey, t)
    : undefined;
  const globalReactionDisplay = globalReactionOpt
    ? `${globalReactionEmoji ? `${globalReactionEmoji} ` : ""}${globalReactionOpt.label}`.trim()
    : t("personal.receipt.off");

  const routeReactionOpt =
    route.reaction && route.reaction.trim()
      ? reactionOption(route.reaction.trim(), t)
      : undefined;
  const { count: overrideCount, summary: overrideSummary } =
    summarizeRouteOverrides(
      route,
      builtinLarkx,
      supportsChannelModel,
      t,
      routeReactionOpt?.label,
    );

  const showEmojiError = emojiInvalid && (!emojiEmpty || touchedEmoji);
  const reactionSelectValue = route.customReaction
    ? customReactionOption
    : route.reaction === undefined
      ? INHERIT_OPTION
      : route.reaction;

  const contextChoiceValue =
    route.contextLimit === undefined
      ? "inherit"
      : route.contextLimit > 0
        ? "recent"
        : "quoted";

  const suffixField = {
    id: `${idPrefix}-signature`,
    value: route.signature ?? "",
    onChange: (event: ChangeEvent<HTMLInputElement | HTMLTextAreaElement>) =>
      onChange({ signature: event.target.value }, "debounced"),
    onBlur: onFlush,
  };

  return (
    <Collapsible
      open={open}
      onOpenChange={onOpenChange}
      className="larkx-route-overrides"
    >
      <CollapsibleTrigger asChild>
        <button
          type="button"
          className="larkx-route-overrides-trigger"
          data-customized={overrideCount > 0 ? "true" : undefined}
        >
          <span className="larkx-route-overrides-title">
            <span>{t("personal.routeOverrides.title")}</span>
            {overrideCount > 0 && (
              <span className="larkx-route-overrides-count tabular-nums">
                {overrideCount}
              </span>
            )}
          </span>
          <span
            className="larkx-route-overrides-summary"
            title={overrideSummary}
          >
            {overrideSummary}
          </span>
          <ChevronDown
            className={`larkx-route-overrides-chevron size-4 shrink-0 transition-transform duration-150 ${open ? "rotate-180" : ""}`}
            aria-hidden="true"
          />
        </button>
      </CollapsibleTrigger>
      <CollapsibleContent>
        <FieldGroup className="larkx-route-overrides-body">
          <SettingsChoiceRow
            title={t("personal.replyMode")}
            description={
              route.replyMode
                ? t(`personal.replyModeHint.${route.replyMode}`)
                : t("personal.routeFollowsDefault", {
                    value: t(`personal.replyMode.${globalReplyMode}`),
                  })
            }
            value={route.replyMode || "inherit"}
            options={[
              { value: "inherit", label: t("personal.routeInherit") },
              ...PERSONAL_REPLY_MODES.map((mode) => ({
                value: mode,
                label: t(`personal.replyMode.${mode}`),
              })),
            ]}
            onChange={(value) =>
              onChange(
                {
                  replyMode:
                    value === "inherit"
                      ? ""
                      : (value as PersonalChannelReplyMode),
                },
                "immediate",
              )
            }
          />

          <SettingsRow
            id={`${idPrefix}-reaction`}
            title={t("personal.ack")}
            description={
              route.reaction === undefined && !route.customReaction
                ? t("personal.routeFollowsDefault", {
                    value: globalReactionDisplay,
                  })
                : t("personal.ackHint")
            }
          >
            <SearchableSelect
              id={`${idPrefix}-reaction`}
              label={t("personal.ack")}
              placeholder={t("personal.routeInherit")}
              searchLabel={t("personal.searchReactions")}
              emptyLabel={t("personal.noReactions")}
              className="w-52 max-w-full"
              value={reactionSelectValue}
              options={[
                {
                  id: INHERIT_OPTION,
                  label: t("personal.routeOverrides.inheritWithCurrent", {
                    value: globalReactionDisplay,
                  }),
                },
                { id: "", label: t("personal.receipt.off") },
                ...Array.from(reactionIcons.keys(), (id) =>
                  reactionOption(id, t),
                ),
                {
                  id: customReactionOption,
                  label: t("personal.customReaction"),
                },
              ]}
              onChange={(choice) => {
                onResetTouchEmoji();
                if (choice === INHERIT_OPTION) {
                  onChange(
                    { customReaction: false, reaction: undefined },
                    "immediate",
                  );
                  return;
                }
                const custom = choice === customReactionOption;
                onChange(
                  { customReaction: custom, reaction: custom ? "" : choice },
                  "immediate",
                );
              }}
            />
          </SettingsRow>
          {route.customReaction && (
            <SettingsRow
              title={t("personal.emoji")}
              description={t("personal.emojiHint")}
              id={`${idPrefix}-emoji`}
            >
              <div className="flex w-full flex-col gap-1">
                <Input
                  id={`${idPrefix}-emoji`}
                  required
                  maxLength={64}
                  pattern="[A-Za-z0-9_+\-]{1,64}"
                  placeholder="FINGERHEART"
                  value={route.reaction ?? ""}
                  aria-invalid={showEmojiError || undefined}
                  aria-describedby={
                    showEmojiError
                      ? `${idPrefix}-emoji-description ${idPrefix}-emoji-error`
                      : `${idPrefix}-emoji-description`
                  }
                  onChange={(event) =>
                    onChange({ reaction: event.target.value }, "debounced")
                  }
                  onBlur={() => {
                    onTouchEmoji();
                    onFlush();
                  }}
                  onKeyDown={onKeyDown}
                />
                {showEmojiError && (
                  <FieldError
                    id={`${idPrefix}-emoji-error`}
                    className="text-xs"
                  >
                    {t("personal.invalidEmoji")}
                  </FieldError>
                )}
              </div>
            </SettingsRow>
          )}

          <SettingsChoiceRow
            title={t(
              builtinLarkx ? "personal.replySuffix" : "personal.signature",
            )}
            description={
              activeReplyMode === "lever"
                ? t("personal.routeOverrides.leverSuffixHint")
                : route.signature === undefined
                  ? t("personal.routeFollowsDefault", {
                      value: globalSettings.signature.trim()
                        ? t(
                            builtinLarkx
                              ? "personal.advanced.hasSuffix"
                              : "personal.advanced.hasSignature",
                          )
                        : t(
                            builtinLarkx
                              ? "personal.advanced.noSuffix"
                              : "personal.advanced.noSignature",
                          ),
                    })
                  : builtinLarkx
                    ? t("personal.replySuffixHint")
                    : undefined
            }
            value={route.signature === undefined ? "inherit" : "custom"}
            options={[
              { value: "inherit", label: t("personal.routeInherit") },
              { value: "custom", label: t("personal.routeCustom") },
            ]}
            onChange={(value) =>
              onChange(
                { signature: value === "custom" ? "" : undefined },
                "immediate",
              )
            }
          />
          {route.signature !== undefined && (
            <SettingsRow
              title={t("personal.routeOverrides.customSuffix")}
              id={suffixField.id}
            >
              {builtinLarkx ? (
                <Textarea
                  {...suffixField}
                  rows={2}
                  maxLength={4000}
                  className="w-full sm:w-72"
                  placeholder={t(
                    "personal.routeOverrides.suffixEmptyPlaceholder",
                  )}
                />
              ) : (
                <Input
                  {...suffixField}
                  maxLength={120}
                  placeholder={t(
                    "personal.routeOverrides.suffixEmptyPlaceholder",
                  )}
                  onKeyDown={onKeyDown}
                />
              )}
            </SettingsRow>
          )}

          {supportsChannelModel && (
            <>
              <SettingsChoiceRow
                title={t("personal.prompt")}
                description={
                  route.prompt === undefined
                    ? t("personal.routeFollowsDefault", {
                        value: globalSettings.prompt?.trim()
                          ? t("personal.advanced.hasPrompt")
                          : t("personal.advanced.noPrompt"),
                      })
                    : t("personal.promptHint")
                }
                value={route.prompt === undefined ? "inherit" : "custom"}
                options={[
                  { value: "inherit", label: t("personal.routeInherit") },
                  { value: "custom", label: t("personal.routeCustom") },
                ]}
                onChange={(value) =>
                  onChange(
                    { prompt: value === "custom" ? "" : undefined },
                    "immediate",
                  )
                }
              />
              {route.prompt !== undefined && (
                <SettingsRow
                  title={t("personal.routeOverrides.customPrompt")}
                  id={`${idPrefix}-prompt`}
                >
                  <Textarea
                    id={`${idPrefix}-prompt`}
                    rows={3}
                    maxLength={4000}
                    className="w-full sm:w-72"
                    placeholder={t(
                      "personal.routeOverrides.promptEmptyPlaceholder",
                    )}
                    value={route.prompt}
                    onChange={(event) =>
                      onChange({ prompt: event.target.value }, "debounced")
                    }
                    onBlur={onFlush}
                  />
                </SettingsRow>
              )}
            </>
          )}

          <SettingsChoiceRow
            title={t("personal.context")}
            description={
              route.contextLimit === undefined
                ? t("personal.routeFollowsDefault", {
                    value: globalSettings.contextLimit
                      ? t("personal.advanced.contextRecent", {
                          count: globalSettings.contextLimit,
                        })
                      : t("personal.quoted"),
                  })
                : undefined
            }
            value={contextChoiceValue}
            options={[
              { value: "inherit", label: t("personal.routeInherit") },
              { value: "quoted", label: t("personal.quoted") },
              { value: "recent", label: t("personal.recent") },
            ]}
            onChange={(value) => {
              if (value === "inherit") {
                onChange({ contextLimit: undefined }, "immediate");
                return;
              }
              if (value === "quoted") {
                onChange({ contextLimit: 0 }, "immediate");
                return;
              }
              const trimmed = route.contextLimitText.trim();
              const parsed = /^\d+$/.test(trimmed) ? Number(trimmed) : NaN;
              const validNum =
                Number.isInteger(parsed) && parsed >= 1 && parsed <= 50
                  ? parsed
                  : 20;
              onChange(
                {
                  contextLimit: validNum,
                  contextLimitText: String(validNum),
                },
                "immediate",
              );
            }}
          />
          {route.contextLimit !== undefined && route.contextLimit > 0 && (
            <SettingsRow title={t("personal.limit")} id={`${idPrefix}-limit`}>
              <div className="flex flex-col gap-1">
                <Input
                  id={`${idPrefix}-limit`}
                  type="number"
                  className="w-20"
                  min={1}
                  max={50}
                  required
                  value={route.contextLimitText}
                  aria-invalid={limitInvalid || undefined}
                  aria-describedby={
                    limitInvalid ? `${idPrefix}-limit-error` : undefined
                  }
                  onChange={(event) => {
                    const raw = event.target.value;
                    const trimmed = raw.trim();
                    const parsed = /^\d+$/.test(trimmed)
                      ? Number(trimmed)
                      : NaN;
                    onChange(
                      Number.isInteger(parsed) && parsed >= 1 && parsed <= 50
                        ? { contextLimitText: raw, contextLimit: parsed }
                        : { contextLimitText: raw },
                      "debounced",
                    );
                  }}
                  onBlur={onFlush}
                  onKeyDown={onKeyDown}
                />
                {limitInvalid && (
                  <FieldError
                    id={`${idPrefix}-limit-error`}
                    className="text-xs"
                  >
                    {t("personal.invalidContextLimit")}
                  </FieldError>
                )}
              </div>
            </SettingsRow>
          )}

          {overrideCount > 0 && (
            <div className="larkx-route-overrides-actions">
              <Button
                type="button"
                variant="ghost"
                size="xs"
                className="text-muted-foreground hover:text-foreground"
                onClick={() => {
                  onResetTouchEmoji();
                  onChange(
                    {
                      replyMode: "",
                      chatMode: "",
                      reaction: undefined,
                      customReaction: false,
                      signature: undefined,
                      prompt: undefined,
                      contextLimit: undefined,
                    },
                    "immediate",
                  );
                }}
              >
                <RotateCcw data-icon="inline-start" />
                {t("personal.routeOverrides.reset")}
              </Button>
            </div>
          )}
        </FieldGroup>
      </CollapsibleContent>
    </Collapsible>
  );
}
