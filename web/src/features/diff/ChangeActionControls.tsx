import {
  BellOff,
  ChevronDown,
  CornerDownLeft,
  GitCommitHorizontal,
  GitPullRequest,
  MessageSquarePlus,
  MoreHorizontal,
  SlidersHorizontal,
  TextCursorInput,
  Upload,
  Zap,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import type { ChangeAction, ChangeActionMode } from "@/api/types.gen";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { cn } from "@/lib/utils";
import type { DiffFeedbackTarget } from "./reviewDraft";
import {
  changeActionModes,
  useEffectiveChangeActions,
  type ChangeActionPromptContext,
  type ResolvedChangeAction,
} from "./changeActions";

const panelVisibleActionCount = 6;

export function ChangeActionModeIcon({
  mode,
  showFill = false,
  className = "size-3 shrink-0 text-muted-foreground",
}: {
  mode: ChangeActionMode;
  showFill?: boolean;
  className?: string;
}) {
  switch (mode) {
    case "send":
      return <CornerDownLeft className={className} aria-hidden="true" />;
    case "topic":
      return <MessageSquarePlus className={className} aria-hidden="true" />;
    case "silent_topic":
      return <BellOff className={className} aria-hidden="true" />;
    case "fill":
      return showFill ? (
        <TextCursorInput className={className} aria-hidden="true" />
      ) : null;
  }
}

export function changeActionModeKey(mode: ChangeActionMode): string {
  return mode === "silent_topic" ? "silentTopic" : mode;
}

function actionTooltip(
  action: ResolvedChangeAction,
  t: (key: string) => string,
) {
  const hint = t(`changeActions.mode.${changeActionModeKey(action.mode)}Hint`);
  return `${hint}\n${action.prompt}`;
}

function ManageMenuItem({
  agentId,
  hasPreceding,
  onOpenManager,
  onAfterSelect,
}: {
  agentId: string;
  hasPreceding: boolean;
  onOpenManager?: (agentId?: string) => void;
  onAfterSelect?: () => void;
}) {
  const { t } = useTranslation();
  if (!onOpenManager) return null;
  return (
    <>
      {hasPreceding && <DropdownMenuSeparator />}
      <DropdownMenuGroup>
        <DropdownMenuItem
          onSelect={() => {
            onAfterSelect?.();
            onOpenManager(agentId);
          }}
        >
          <SlidersHorizontal
            className="size-3.5 text-muted-foreground"
            aria-hidden="true"
          />
          <span>{t("changeActions.manage")}</span>
        </DropdownMenuItem>
      </DropdownMenuGroup>
    </>
  );
}

export function ChangeActionFooterActions({
  scopedActions,
  target,
  promptContext,
  maxVisible = 4,
}: {
  scopedActions?: readonly ChangeAction[];
  target: DiffFeedbackTarget;
  promptContext?: ChangeActionPromptContext;
  maxVisible?: number;
}) {
  const { t } = useTranslation();
  const { actions, trigger, context } = useEffectiveChangeActions(scopedActions);
  if (!context) return null;
  const canManage = Boolean(context.openManager);
  if (actions.length === 0 && !canManage) return null;

  const visible = actions.slice(0, Math.max(0, maxVisible));
  const overflow = actions.slice(visible.length);
  const hasMixedScopes =
    actions.some((item) => item.scope === "scoped") &&
    actions.some((item) => item.scope === "global");
  const showTrailing = overflow.length > 0 || canManage;

  return (
    <div
      className="turn-changes-footer-actions"
      role="group"
      aria-label={t("changeActions.title")}
    >
      {visible.map((action) => (
        <Button
          key={action.key}
          type="button"
          variant="ghost"
          size="sm"
          className="change-action-ghost"
          title={actionTooltip(action, t)}
          onClick={() => trigger(action, target, promptContext)}
        >
          {hasMixedScopes && action.scope === "scoped" && (
            <span
              className="change-action-scope-dot"
              aria-hidden="true"
            />
          )}
          <span className="truncate">{action.label}</span>
          <ChangeActionModeIcon mode={action.mode} />
        </Button>
      ))}
      {visible.length > 0 && showTrailing && (
        <span className="turn-changes-footer-sep" aria-hidden="true" />
      )}
      {overflow.length > 0 ? (
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <Button
              type="button"
              variant="ghost"
              size="icon-sm"
              className="change-action-footer-icon"
              aria-label={t("changeActions.more")}
              title={t("changeActions.more")}
            >
              <MoreHorizontal className="size-3.5" aria-hidden="true" />
            </Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end" className="min-w-48">
            <DropdownMenuGroup>
              {overflow.map((action) => (
                <DropdownMenuItem
                  key={action.key}
                  title={actionTooltip(action, t)}
                  onSelect={() => trigger(action, target, promptContext)}
                >
                  <span className="min-w-0 flex-1 truncate">{action.label}</span>
                  {hasMixedScopes && action.scope === "scoped" && (
                    <span className="text-[11px] text-muted-foreground">
                      {t("changeActions.scopedBadge")}
                    </span>
                  )}
                  <ChangeActionModeIcon mode={action.mode} />
                </DropdownMenuItem>
              ))}
            </DropdownMenuGroup>
            <ManageMenuItem
              agentId={target.agentId}
              hasPreceding
              onOpenManager={context.openManager}
            />
          </DropdownMenuContent>
        </DropdownMenu>
      ) : canManage ? (
        <Button
          type="button"
          variant="ghost"
          size="icon-sm"
          className="change-action-footer-icon"
          aria-label={t("changeActions.dialogTitle")}
          title={t("changeActions.dialogTitle")}
          onClick={() => context.openManager?.(target.agentId)}
        >
          <SlidersHorizontal className="size-3.5" aria-hidden="true" />
        </Button>
      ) : null}
    </div>
  );
}

function ChangeActionGlyph({
  actionId,
  className = "size-3.5 shrink-0 text-muted-foreground",
}: {
  actionId: string;
  className?: string;
}) {
  switch (actionId) {
    case "builtin-commit":
      return <GitCommitHorizontal className={className} aria-hidden="true" />;
    case "builtin-push":
      return <Upload className={className} aria-hidden="true" />;
    case "builtin-create-pr":
      return <GitPullRequest className={className} aria-hidden="true" />;
    default:
      return <Zap className={className} aria-hidden="true" />;
  }
}

export function ChangeActionPanelSection({
  scopedActions,
  target,
  promptContext,
  onAfterTrigger,
}: {
  scopedActions?: readonly ChangeAction[];
  target: DiffFeedbackTarget;
  promptContext?: ChangeActionPromptContext;
  onAfterTrigger?: () => void;
}) {
  const { t } = useTranslation();
  const { actions, trigger, context } = useEffectiveChangeActions(scopedActions);
  if (!context) return null;
  const canManage = Boolean(context.openManager);
  if (actions.length === 0 && !canManage) return null;

  const visible = actions.slice(0, panelVisibleActionCount);
  const overflow = actions.slice(panelVisibleActionCount);
  const hasMixedScopes =
    actions.some((item) => item.scope === "scoped") &&
    actions.some((item) => item.scope === "global");

  return (
    <div className="git-status-quick-actions">
      <div className="git-status-quick-actions-header">
        <span className="git-status-quick-actions-heading truncate">
          <span className="font-semibold">{t("changeActions.title")}</span>
          {visible.length > 0 && (
            <span className="git-status-quick-actions-hint">
              {" · "}
              {t("changeActions.overrideHint")}
            </span>
          )}
        </span>
        {canManage && (
          <Button
            type="button"
            variant="ghost"
            size="icon-sm"
            className="size-6 shrink-0 text-muted-foreground"
            aria-label={t("changeActions.dialogTitle")}
            title={t("changeActions.dialogTitle")}
            onClick={() => {
              onAfterTrigger?.();
              context.openManager?.(target.agentId);
            }}
          >
            <SlidersHorizontal className="size-3" aria-hidden="true" />
          </Button>
        )}
      </div>
      {visible.length > 0 && (
        <div
          className="git-status-quick-actions-list"
          role="group"
          aria-label={t("changeActions.title")}
        >
          {visible.map((action) => {
            const modeKey = changeActionModeKey(action.mode);
            return (
              <div key={action.key} className="change-action-split">
                <button
                  type="button"
                  className="change-action-split-main"
                  title={actionTooltip(action, t)}
                  onClick={() => {
                    onAfterTrigger?.();
                    trigger(action, target, promptContext);
                  }}
                >
                  <span className="flex min-w-0 flex-1 items-center gap-2">
                    <ChangeActionGlyph
                      actionId={action.id}
                      className="size-3.5 shrink-0 text-muted-foreground"
                    />
                    <span className="truncate text-[13px] font-medium text-foreground">
                      {action.label}
                    </span>
                    {hasMixedScopes && action.scope === "scoped" && (
                      <span
                        className="change-action-scope-dot"
                        title={t("changeActions.scopedBadge")}
                        aria-hidden="true"
                      />
                    )}
                  </span>
                  <span
                    className={cn(
                      "change-action-split-mode",
                      action.mode !== "fill" && "is-active",
                    )}
                  >
                    <ChangeActionModeIcon
                      mode={action.mode}
                      showFill
                      className="size-2.5 shrink-0 opacity-80"
                    />
                    <span>{t(`changeActions.mode.${modeKey}Short`)}</span>
                  </span>
                </button>
                <span className="change-action-split-div" aria-hidden="true" />
                <DropdownMenu>
                  <DropdownMenuTrigger asChild>
                    <button
                      type="button"
                      className="change-action-split-pick"
                      aria-label={t("changeActions.overrideAria", {
                        label: action.label,
                      })}
                      title={t("changeActions.overrideTitle")}
                    >
                      <ChevronDown className="size-3" aria-hidden="true" />
                    </button>
                  </DropdownMenuTrigger>
                  <DropdownMenuContent align="end" className="w-52">
                    <DropdownMenuLabel className="text-[11px] font-medium text-muted-foreground">
                      {t("changeActions.overrideTitle")}
                    </DropdownMenuLabel>
                    <DropdownMenuGroup>
                      {changeActionModes.map((option) => {
                        const optKey = changeActionModeKey(option);
                        return (
                          <DropdownMenuItem
                            key={option}
                            className="gap-2 text-[12px]"
                            onSelect={() => {
                              onAfterTrigger?.();
                              trigger(action, target, promptContext, option);
                            }}
                          >
                            <ChangeActionModeIcon
                              mode={option}
                              showFill
                              className="size-3.5 shrink-0 text-muted-foreground"
                            />
                            <span className="min-w-0 flex-1 truncate">
                              {t(`changeActions.mode.${optKey}`)}
                            </span>
                            {option === action.mode && (
                              <span className="text-[11px] text-muted-foreground">
                                {t("changeActions.defaultTag")}
                              </span>
                            )}
                          </DropdownMenuItem>
                        );
                      })}
                    </DropdownMenuGroup>
                  </DropdownMenuContent>
                </DropdownMenu>
              </div>
            );
          })}
          {overflow.length > 0 && (
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <button
                  type="button"
                  className="change-action-split-more"
                  aria-label={t("changeActions.more")}
                  title={t("changeActions.more")}
                >
                  <span className="inline-flex items-center gap-1.5">
                    <MoreHorizontal className="size-3.5" aria-hidden="true" />
                    <span>
                      {t("changeActions.moreCount", { count: overflow.length })}
                    </span>
                  </span>
                  <ChevronDown className="size-3 opacity-70" aria-hidden="true" />
                </button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end" className="min-w-52">
                <DropdownMenuGroup>
                  {overflow.map((action) => (
                    <DropdownMenuItem
                      key={action.key}
                      title={actionTooltip(action, t)}
                      onSelect={() => {
                        onAfterTrigger?.();
                        trigger(action, target, promptContext);
                      }}
                    >
                      <span className="min-w-0 flex-1 truncate">
                        {action.label}
                      </span>
                      {hasMixedScopes && action.scope === "scoped" && (
                        <span className="text-[11px] text-muted-foreground">
                          {t("changeActions.scopedBadge")}
                        </span>
                      )}
                      <ChangeActionModeIcon mode={action.mode} />
                    </DropdownMenuItem>
                  ))}
                </DropdownMenuGroup>
              </DropdownMenuContent>
            </DropdownMenu>
          )}
        </div>
      )}
    </div>
  );
}

export function ChangeActionMenu({
  scopedActions,
  target,
  promptContext,
  disabled,
}: {
  scopedActions?: readonly ChangeAction[];
  target: DiffFeedbackTarget;
  promptContext?: ChangeActionPromptContext;
  disabled?: boolean;
}) {
  const { t } = useTranslation();
  const { actions, trigger, context } = useEffectiveChangeActions(scopedActions);
  if (!context) return null;
  const canManage = Boolean(context.openManager);
  if (actions.length === 0 && !canManage) return null;

  const hasMixedScopes =
    actions.some((item) => item.scope === "scoped") &&
    actions.some((item) => item.scope === "global");

  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button
          type="button"
          variant="ghost"
          size="sm"
          disabled={disabled}
          aria-label={t("changeActions.title")}
          title={t("changeActions.title")}
        >
          <Zap className="size-3.5" aria-hidden="true" />
          <span className="diff-quick-actions-label">
            {t("changeActions.title")}
          </span>
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="min-w-52">
        {actions.length > 0 && (
          <DropdownMenuGroup>
            {actions.map((action) => (
              <DropdownMenuItem
                key={action.key}
                title={actionTooltip(action, t)}
                onSelect={() => trigger(action, target, promptContext)}
              >
                <span className="min-w-0 flex-1 truncate">{action.label}</span>
                {hasMixedScopes && action.scope === "scoped" && (
                  <span className="text-[11px] text-muted-foreground">
                    {t("changeActions.scopedBadge")}
                  </span>
                )}
                <ChangeActionModeIcon mode={action.mode} />
              </DropdownMenuItem>
            ))}
          </DropdownMenuGroup>
        )}
        <ManageMenuItem
          agentId={target.agentId}
          hasPreceding={actions.length > 0}
          onOpenManager={context.openManager}
        />
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
