import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { useHost } from "@/api/hostContext";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import {
  defaultTerminalSettings,
  useSaveTerminalSettings,
  useTerminalSettings,
} from "@/features/runtime/terminalSettings";
import { SettingsRow } from "./SettingsControls";

const AUTO_VALUE = "__auto__";
const CUSTOM_VALUE = "__custom__";

export function TerminalShellSetting({ visible }: { visible: boolean }) {
  const { t } = useTranslation();
  const host = useHost();
  const query = useTerminalSettings(visible);
  const save = useSaveTerminalSettings();
  const settings = query.data ?? defaultTerminalSettings;
  const available = settings.available ?? [];
  const savedShell = settings.shell ?? "";
  const isPreset =
    savedShell === "" || available.some((item) => item.id === savedShell);

  const [customOpen, setCustomOpen] = useState(false);
  const [customDraft, setCustomDraft] = useState("");

  useEffect(() => {
    setCustomOpen(false);
    setCustomDraft("");
  }, [host.id]);

  useEffect(() => {
    if (!isPreset && savedShell) {
      setCustomOpen(true);
      setCustomDraft(savedShell);
    } else if (isPreset && !customOpen) {
      setCustomDraft("");
    }
  }, [isPreset, savedShell, customOpen]);

  // Hide gracefully when connecting to an older host that does not expose terminal shell settings.
  if (query.isSuccess && available.length === 0 && !settings.resolved) {
    return null;
  }

  const readOnly = host.isRemote && !host.capabilities.canManage;
  const disabled = readOnly || save.isPending || query.isLoading;
  const selectValue =
    customOpen || !isPreset
      ? CUSTOM_VALUE
      : savedShell === ""
        ? AUTO_VALUE
        : savedShell;
  const autoLabel = settings.resolved
    ? t("settings.terminalShellAutoWithDefault", { shell: settings.resolved })
    : t("settings.terminalShellAuto");

  const saveShell = (shell: string) => {
    save.mutate(
      { shell },
      {
        onSuccess: (updated) => {
          const next = updated.shell ?? "";
          if (
            next === "" ||
            (updated.available ?? []).some((item) => item.id === next)
          ) {
            setCustomOpen(false);
          }
        },
        onError: (error) => toast.error(error.message),
      },
    );
  };

  const trimmedDraft = customDraft.trim();
  const customDirty = trimmedDraft !== "" && trimmedDraft !== savedShell;

  return (
    <>
      <SettingsRow
        id="settings-terminal-shell"
        title={t("settings.terminalShell")}
        description={t("settings.terminalShellDescription")}
      >
        <Select
          value={selectValue}
          disabled={disabled}
          onValueChange={(next) => {
            if (next === CUSTOM_VALUE) {
              setCustomOpen(true);
              setCustomDraft(isPreset ? "" : savedShell);
              return;
            }
            setCustomOpen(false);
            const target = next === AUTO_VALUE ? "" : next;
            if (target !== savedShell) saveShell(target);
          }}
        >
          <SelectTrigger
            id="settings-terminal-shell"
            aria-describedby="settings-terminal-shell-description"
            className="min-w-44 max-w-[260px]"
          >
            <SelectValue />
          </SelectTrigger>
          <SelectContent position="popper" align="end">
            <SelectItem value={AUTO_VALUE}>{autoLabel}</SelectItem>
            {available.map((option) => (
              <SelectItem key={option.id} value={option.id}>
                {option.name}
              </SelectItem>
            ))}
            <SelectItem value={CUSTOM_VALUE}>
              {t("settings.terminalShellCustom")}
            </SelectItem>
          </SelectContent>
        </Select>
      </SettingsRow>
      {(customOpen || !isPreset) && (
        <SettingsRow
          id="settings-terminal-shell-path"
          title={t("settings.terminalShellCustomPath")}
          description={t("settings.terminalShellCustomPathDescription")}
        >
          <div className="flex items-center gap-2">
            <Input
              id="settings-terminal-shell-path"
              className="w-60 font-mono text-xs"
              disabled={disabled}
              placeholder={t("settings.terminalShellCustomPlaceholder")}
              value={customDraft}
              onChange={(event) => setCustomDraft(event.target.value)}
              onKeyDown={(event) => {
                if (event.key === "Enter" && customDirty) {
                  event.preventDefault();
                  saveShell(trimmedDraft);
                }
              }}
            />
            <Button
              type="button"
              size="sm"
              variant="outline"
              disabled={disabled || !customDirty}
              onClick={() => saveShell(trimmedDraft)}
            >
              {t("common.save")}
            </Button>
          </div>
        </SettingsRow>
      )}
    </>
  );
}
