import { useContext, useId, useState } from "react";
import { useTranslation } from "react-i18next";
import { ChevronDown, Plus, X } from "lucide-react";
import type { ProviderInfo, Selection } from "@/api/types.gen";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Field,
  FieldGroup,
  FieldLabel,
  FieldLegend,
  FieldSet,
} from "@/components/ui/field";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@/components/ui/popover";
import { AgentAvatar } from "@/features/agents/AgentAvatar";
import { AgentOrderContext } from "@/features/agents/useAgentOrder";
import type { DraftComparisonSlot } from "./composerDraft";
import { ModelPicker } from "./ModelPicker";
import type {
  ResolvedComparisonAgent,
  ResolvedComparisonSlot,
} from "./useComparisonModels";

export function ComparisonPicker({
  slots,
  agentOptions,
  ownerId,
  maxSlots,
  disabled,
  providers,
  dirtyBaseHead,
  onSlotModelChange,
  onAddSlot,
  onRemoveSlot,
  onReturnToComposer,
}: {
  slots: ResolvedComparisonSlot[];
  agentOptions: ResolvedComparisonAgent[];
  ownerId: string;
  maxSlots: number;
  disabled: boolean;
  providers?: ProviderInfo[];
  dirtyBaseHead?: string;
  onSlotModelChange: (slotId: string, value: Selection) => void;
  onAddSlot: (agentId: string, selection?: Selection) => void;
  onRemoveSlot: (slotId: string) => void;
  onReturnToComposer: () => void;
}) {
  const { t } = useTranslation();
  const order = useContext(AgentOrderContext);
  const positions = new Map(order.map((agent, index) => [agent.id, index]));
  const position = (id: string) => positions.get(id) ?? order.length;
  const [panel, setPanel] = useState<string | null>(null);
  function togglePanel(id: string, open: boolean) {
    setPanel((current) => (open ? id : current === id ? null : current));
  }
  const id = useId();
  const distinctAgentIds = new Set(slots.map((item) => item.agent.id));
  const mixedAgents = distinctAgentIds.size > 1;
  const atLimit = slots.length >= maxSlots;
  const availableProviders = (providers ?? []).filter((p) => p.available);
  const otherAgents = agentOptions
    .filter(({ agent }) => agent.id !== ownerId && !agent.archived)
    .sort((left, right) => position(left.agent.id) - position(right.agent.id));

  // Pick a smart next provider for quick-adding another slot on the current Agent.
  const usedProvidersOnOwner = new Set(
    slots
      .filter((s) => s.agent.id === ownerId)
      .map((s) => s.choice.provider),
  );
  const suggestedProvider =
    availableProviders.find((p) => !usedProvidersOnOwner.has(p.id)) ??
    availableProviders[0];

  return (
    <div className="flex min-w-0 flex-col gap-1.5">
      <div className="flex min-w-0 flex-wrap items-center gap-1.5">
        {slots.map((item, index) => {
          const { slot, agent } = item;
          const slotPanel = `slot:${slot.id}`;
          const name = mixedAgents
            ? agent.name
            : `#${index + 1}`;
          const ariaLabel = t("comparison.chooseModel", {
            name: mixedAgents ? agent.name : `${agent.name} #${index + 1}`,
          });
          const trigger = (
            <Button
              type="button"
              variant="ghost"
              size="sm"
              className="h-auto min-h-6 min-w-0 shrink gap-1.5 rounded-full py-0.5 pl-1.5 pr-1.5 text-left"
              aria-label={ariaLabel}
              title={[ariaLabel, item.label].filter(Boolean).join("\n")}
              disabled={disabled || !item.catalog || agent.archived}
            >
              {mixedAgents && <AgentAvatar agent={agent} size="sm" />}
              <span className="flex min-w-0 flex-wrap items-baseline gap-x-1.5 whitespace-normal">
                <span className="max-w-full truncate font-medium">{name}</span>
                <span className="min-w-0 text-xs font-normal text-muted-foreground [overflow-wrap:anywhere]">
                  {item.label}
                </span>
              </span>
              <ChevronDown className="size-3 text-muted-foreground" />
            </Button>
          );
          return (
            <Badge
              key={slot.id}
              variant="secondary"
              className="h-auto max-w-full gap-0 rounded-full bg-clip-padding p-0.5"
            >
              {item.catalog ? (
                <ModelPicker
                  trigger={trigger}
                  label={ariaLabel}
                  providers={providers}
                  catalog={item.catalog}
                  value={item.choice}
                  cwd={item.cwd}
                  open={panel === slotPanel && !disabled}
                  onOpenChange={(open) => togglePanel(slotPanel, open)}
                  onReturnToComposer={onReturnToComposer}
                  onChange={(value) => onSlotModelChange(slot.id, value)}
                  selectionForProvider={item.selectionForProvider}
                  disabled={disabled || agent.archived}
                />
              ) : (
                trigger
              )}
              <Button
                type="button"
                variant="ghost"
                size="icon-xs"
                className="rounded-full"
                aria-label={t("comparison.removeAgent", { name: agent.name })}
                disabled={disabled}
                onClick={() => onRemoveSlot(slot.id)}
              >
                <X />
              </Button>
            </Badge>
          );
        })}
        <Popover
          open={panel === "add" && !disabled}
          onOpenChange={(open) => togglePanel("add", open)}
        >
          <PopoverTrigger asChild>
            <Button
              type="button"
              variant="secondary"
              size="sm"
              className="rounded-full"
              disabled={disabled || atLimit}
              title={
                atLimit
                  ? t("comparison.maxIsolated", { max: maxSlots })
                  : undefined
              }
            >
              <Plus data-icon="inline-start" />
              {t("comparison.addModel")}
            </Button>
          </PopoverTrigger>
          <PopoverContent
            side="top"
            align="start"
            className="w-72 max-w-[calc(100vw-24px)] p-2"
            aria-label={t("comparison.agents")}
          >
            <div className="flex flex-col gap-2">
              {availableProviders.length > 0 && (
                <FieldSet>
                  <FieldLegend className="px-2" variant="label">
                    {t("comparison.addCurrentAgentModel")}
                  </FieldLegend>
                  <FieldGroup className="max-h-40 gap-0.5 overflow-y-auto px-1">
                    {availableProviders.map((provider) => {
                      const isSuggested = provider.id === suggestedProvider?.id;
                      return (
                        <Button
                          key={provider.id}
                          type="button"
                          variant="ghost"
                          size="sm"
                          disabled={atLimit}
                          className="h-8 justify-between px-2 font-normal"
                          onClick={() => {
                            onAddSlot(ownerId, {
                              provider: provider.id,
                              model: "",
                              effort: "",
                              fast: false,
                            });
                            setPanel(null);
                          }}
                        >
                          <span className="truncate">{provider.name}</span>
                          {isSuggested && (
                            <span className="text-xs text-muted-foreground">
                              +
                            </span>
                          )}
                        </Button>
                      );
                    })}
                  </FieldGroup>
                </FieldSet>
              )}
              {otherAgents.length > 0 && (
                <FieldSet>
                  <FieldLegend className="px-2" variant="label">
                    {t("comparison.otherAgents")}
                  </FieldLegend>
                  <FieldGroup className="max-h-44 gap-0.5 overflow-y-auto px-1 pb-1">
                    {otherAgents.map(({ agent, available, label, defaultSelection }) => {
                      const unavailable = !available || atLimit;
                      const fieldId = `${id}-${agent.id}`;
                      return (
                        <Field
                          key={agent.id}
                          orientation="horizontal"
                          data-disabled={unavailable || undefined}
                          className="min-h-8 shrink-0"
                        >
                          <Button
                            id={fieldId}
                            type="button"
                            variant="ghost"
                            size="sm"
                            disabled={unavailable}
                            className="h-auto w-full justify-start gap-2 px-2 py-1 text-left font-normal"
                            onClick={() => {
                              onAddSlot(agent.id, defaultSelection);
                              setPanel(null);
                            }}
                          >
                            <AgentAvatar agent={agent} size="sm" />
                            <FieldLabel
                              htmlFor={fieldId}
                              className="pointer-events-none min-w-0 flex-1 cursor-pointer flex-col items-start gap-0"
                            >
                              <span
                                className="block max-w-full truncate font-medium"
                                title={agent.name}
                              >
                                {agent.name}
                              </span>
                              <span className="block max-w-full truncate text-xs font-normal text-muted-foreground">
                                {label}
                              </span>
                            </FieldLabel>
                          </Button>
                        </Field>
                      );
                    })}
                  </FieldGroup>
                </FieldSet>
              )}
            </div>
          </PopoverContent>
        </Popover>
      </div>
      {dirtyBaseHead && (
        <p className="text-xs text-muted-foreground">
          {t("comparison.dirtyBaseHint", { head: dirtyBaseHead })}
        </p>
      )}
    </div>
  );
}

export function buildInitialComparisonSlots(
  ownerId: string,
  ownerSelection: Selection,
  providers?: ProviderInfo[],
  ownerUnavailable?: boolean,
): DraftComparisonSlot[] {
  if (ownerUnavailable) return [];
  const availableProviders = (providers ?? []).filter((p) => p.available);
  const secondProvider = availableProviders.find(
    (p) => p.id !== ownerSelection.provider,
  );
  const slots: DraftComparisonSlot[] = [
    {
      id: crypto.randomUUID(),
      agentId: ownerId,
      selection: ownerSelection,
    },
  ];
  if (secondProvider) {
    slots.push({
      id: crypto.randomUUID(),
      agentId: ownerId,
      selection: {
        provider: secondProvider.id,
        model: "",
        effort: "",
        fast: false,
      },
    });
  } else if (availableProviders.length > 0) {
    slots.push({
      id: crypto.randomUUID(),
      agentId: ownerId,
      selection: {
        provider: ownerSelection.provider,
        model: "",
        effort: "",
        fast: false,
      },
    });
  }
  return slots;
}
