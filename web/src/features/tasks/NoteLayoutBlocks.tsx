import {
  NodeViewContent,
  NodeViewWrapper,
  type NodeViewProps,
} from "@tiptap/react";
import {
  AlertTriangle,
  Info,
  Lightbulb,
  MessageSquareWarning,
  OctagonAlert,
  type LucideIcon,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@/components/ui/popover";
import {
  calloutKinds,
  normalizeCalloutKind,
  type CalloutKind,
} from "./noteMarkdownCodec";

const calloutIcons: Record<CalloutKind, LucideIcon> = {
  note: Info,
  tip: Lightbulb,
  important: MessageSquareWarning,
  warning: AlertTriangle,
  caution: OctagonAlert,
};

const calloutLabels: Record<CalloutKind, string> = {
  note: "Note",
  tip: "Tip",
  important: "Important",
  warning: "Warning",
  caution: "Caution",
};

export function CalloutView({ editor, node, updateAttributes }: NodeViewProps) {
  const { t } = useTranslation();
  const kind = normalizeCalloutKind(node.attrs.kind);
  const Icon = calloutIcons[kind];

  return (
    <NodeViewWrapper
      as="aside"
      data-note-callout=""
      data-callout-kind={kind}
    >
      <div contentEditable={false} className="note-callout-control">
        <Popover>
          <PopoverTrigger asChild>
            <Button
              variant="ghost"
              size="icon-xs"
              disabled={!editor.isEditable}
              aria-label={t("tasks.calloutStyle")}
              title={calloutLabels[kind]}
            >
              <Icon aria-hidden="true" />
            </Button>
          </PopoverTrigger>
          <PopoverContent className="w-auto p-1.5">
            <ToggleGroup
              type="single"
              variant="segmented"
              size="sm"
              value={kind}
              onValueChange={(next) =>
                next && updateAttributes({ kind: normalizeCalloutKind(next) })
              }
            >
              {calloutKinds.map((item) => {
                const ItemIcon = calloutIcons[item];
                return (
                  <ToggleGroupItem
                    key={item}
                    value={item}
                    aria-label={calloutLabels[item]}
                    title={calloutLabels[item]}
                  >
                    <ItemIcon className="size-3.5" aria-hidden="true" />
                  </ToggleGroupItem>
                );
              })}
            </ToggleGroup>
          </PopoverContent>
        </Popover>
      </div>
      <NodeViewContent />
    </NodeViewWrapper>
  );
}
