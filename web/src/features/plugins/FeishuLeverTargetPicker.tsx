import { useMemo, useState } from "react";
import { Check, Search } from "lucide-react";
import { useTranslation } from "react-i18next";
import type { FeishuLeverTarget } from "@/api/types.gen";
import { Input } from "@/components/ui/input";

export function FeishuLeverTargetPicker({
  agentName,
  targets,
  loading,
  selectedSessionId,
  disabled,
  onSelect,
}: {
  agentName?: string;
  targets: FeishuLeverTarget[];
  loading?: boolean;
  selectedSessionId?: string;
  disabled?: boolean;
  onSelect: (target: FeishuLeverTarget) => void;
}) {
  const { t } = useTranslation();
  const [query, setQuery] = useState("");

  const grouped = useMemo(() => {
    const q = query.trim().toLowerCase();
    const map = new Map<
      string,
      { chatId: string; chatTitle: string; items: FeishuLeverTarget[] }
    >();
    for (const item of targets) {
      const chatTitle =
        item.chatTitle?.trim() || t("channels.bot.targetPickerChatUntitled");
      const title =
        item.title?.trim() ||
        (item.kind === "main"
          ? t("channels.bot.targetPickerMain")
          : chatTitle);
      if (
        q &&
        !title.toLowerCase().includes(q) &&
        !chatTitle.toLowerCase().includes(q)
      ) {
        continue;
      }
      let group = map.get(item.chatId);
      if (!group) {
        group = { chatId: item.chatId, chatTitle, items: [] };
        map.set(item.chatId, group);
      }
      group.items.push({ ...item, chatTitle, title });
    }
    return Array.from(map.values());
  }, [query, targets, t]);

  if (!agentName) {
    return (
      <div className="feishu-topic-empty">
        {t("channels.bot.targetPickerNoAgent")}
      </div>
    );
  }

  return (
    <div className="flex flex-col gap-1.5">
      <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
        <span className="font-medium text-foreground">
          {t("channels.bot.targetPickerTitle", { agent: agentName })}
        </span>
        <span className="text-[11px] text-muted-foreground">
          {t("channels.bot.targetPickerHint")}
        </span>
      </div>

      <div className="feishu-topic-picker">
        <div className="feishu-topic-search">
          <Search
            className="size-3.5 shrink-0 text-muted-foreground"
            aria-hidden="true"
          />
          <Input
            value={query}
            disabled={disabled}
            onChange={(e) => setQuery(e.target.value)}
            placeholder={t("channels.bot.targetPickerSearch")}
            className="h-7 border-0 bg-transparent px-0 text-xs shadow-none focus-visible:ring-0"
          />
        </div>

        <div className="feishu-topic-scroll">
          {loading ? (
            <div className="feishu-topic-empty">{t("common.loading")}</div>
          ) : grouped.length === 0 ? (
            <div className="feishu-topic-empty">
              {t("channels.bot.targetPickerEmpty")}
            </div>
          ) : (
            grouped.map((group) => (
              <div key={group.chatId}>
                {grouped.length > 1 && (
                  <div className="feishu-topic-chat-hdr">{group.chatTitle}</div>
                )}
                {group.items.map((item) => {
                  const active = item.sessionId === selectedSessionId;
                  return (
                    <button
                      key={item.sessionId}
                      type="button"
                      disabled={disabled}
                      data-selected={active || undefined}
                      className="feishu-topic-option"
                      onClick={() => onSelect(item)}
                    >
                      <span className="flex min-w-0 items-center gap-1.5">
                        <span className="truncate">{item.title}</span>
                        {item.kind === "main" && (
                          <span className="feishu-topic-kind-tag">
                            {t("channels.bot.targetPickerMain")}
                          </span>
                        )}
                      </span>
                      <span className="flex shrink-0 items-center gap-1 text-[11px] text-muted-foreground">
                        {active ? (
                          <>
                            <Check className="size-3 text-foreground" />
                            <span className="font-medium text-foreground">
                              {t("channels.bot.targetPickerSelected")}
                            </span>
                          </>
                        ) : (
                          item.updatedAt && (
                            <span className="tabular-nums">
                              {item.updatedAt.slice(0, 10)}
                            </span>
                          )
                        )}
                      </span>
                    </button>
                  );
                })}
              </div>
            ))
          )}
        </div>
      </div>
    </div>
  );
}
