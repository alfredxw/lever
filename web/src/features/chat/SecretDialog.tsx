import { useEffect, useState } from "react";
import { Eye, EyeOff, KeyRound, Lock, Undo2, X } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import {
  buildPendingSecret,
  inferSecretMeta,
  isOnePasswordRef,
  type PendingSecret,
  type PendingSecretSource,
} from "./secretDetection";

export function SecretDialog({
  open,
  onOpenChange,
  onePasswordEnabled,
  onAdd,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onePasswordEnabled: boolean;
  onAdd: (secret: PendingSecret) => void;
}) {
  const { t } = useTranslation();
  const [source, setSource] = useState<PendingSecretSource>("inline");
  const [name, setName] = useState("");
  const [value, setValue] = useState("");
  const [showValue, setShowValue] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    if (!open) {
      setSource("inline");
      setName("");
      setValue("");
      setShowValue(false);
      setError("");
    }
  }, [open]);

  const inferredName = value.trim() ? inferSecretMeta(value).name : "SECRET";

  function handleSubmit(event?: React.FormEvent) {
    event?.preventDefault();
    const trimmed = value.trim();
    if (!trimmed) {
      setError(t("secrets.valueRequired"));
      return;
    }
    const effectiveSource: PendingSecretSource =
      source === "1password" || isOnePasswordRef(trimmed)
        ? "1password"
        : "inline";
    if (effectiveSource === "1password" && !isOnePasswordRef(trimmed)) {
      setError(t("secrets.invalidOnePasswordRef"));
      return;
    }
    if (effectiveSource === "1password" && !onePasswordEnabled) {
      setError(t("secrets.onePasswordDisabledHint"));
      return;
    }
    onAdd(
      buildPendingSecret({
        name: name.trim() || undefined,
        source: effectiveSource,
        value: effectiveSource === "1password" ? trimmed : value,
      }),
    );
    onOpenChange(false);
  }

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-[440px]">
        <form onSubmit={handleSubmit} className="space-y-4">
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2">
              <Lock className="size-4 text-muted-foreground" aria-hidden="true" />
              {t("secrets.addTitle")}
            </DialogTitle>
            <DialogDescription>{t("secrets.addDescription")}</DialogDescription>
          </DialogHeader>

          {onePasswordEnabled && (
            <ToggleGroup
              type="single"
              variant="segmented"
              value={source}
              onValueChange={(next) => {
                if (next === "inline" || next === "1password") {
                  setSource(next);
                  setError("");
                }
              }}
              className="w-full"
            >
              <ToggleGroupItem value="inline" className="flex-1">
                {t("secrets.sourceInline")}
              </ToggleGroupItem>
              <ToggleGroupItem value="1password" className="flex-1">
                1Password
              </ToggleGroupItem>
            </ToggleGroup>
          )}

          <div className="space-y-3">
            <div className="space-y-1.5">
              <label
                htmlFor="composer-secret-value"
                className="text-xs font-medium text-foreground"
              >
                {source === "1password"
                  ? t("secrets.onePasswordRefLabel")
                  : t("secrets.valueLabel")}
              </label>
              <div className="relative flex items-center">
                <Input
                  id="composer-secret-value"
                  type={
                    source === "1password" || showValue ? "text" : "password"
                  }
                  autoComplete="off"
                  spellCheck={false}
                  autoFocus
                  className={source === "1password" ? "font-mono text-xs" : "pr-9 font-mono text-xs"}
                  placeholder={
                    source === "1password"
                      ? "op://Vault/Item/field"
                      : t("secrets.valuePlaceholder")
                  }
                  value={value}
                  onChange={(e) => {
                    setValue(e.target.value);
                    if (error) setError("");
                  }}
                />
                {source === "inline" && (
                  <Button
                    type="button"
                    variant="ghost"
                    size="icon-xs"
                    className="absolute right-1.5 text-muted-foreground hover:text-foreground"
                    aria-pressed={showValue}
                    aria-label={
                      showValue
                        ? t("chat.questionHideSecret")
                        : t("chat.questionShowSecret")
                    }
                    onClick={() => setShowValue((prev) => !prev)}
                  >
                    {showValue ? (
                      <EyeOff className="size-3.5" aria-hidden="true" />
                    ) : (
                      <Eye className="size-3.5" aria-hidden="true" />
                    )}
                  </Button>
                )}
              </div>
              {error && (
                <p className="text-xs text-destructive" role="alert">
                  {error}
                </p>
              )}
            </div>

            <div className="space-y-1.5">
              <label
                htmlFor="composer-secret-name"
                className="text-xs font-medium text-foreground"
              >
                {t("secrets.nameLabel")}
              </label>
              <Input
                id="composer-secret-name"
                autoComplete="off"
                spellCheck={false}
                className="font-mono text-xs"
                placeholder={inferredName}
                value={name}
                onChange={(e) => setName(e.target.value)}
              />
            </div>
          </div>

          <DialogFooter>
            <Button
              type="button"
              variant="ghost"
              onClick={() => onOpenChange(false)}
            >
              {t("common.cancel")}
            </Button>
            <Button type="submit" disabled={!value.trim()}>
              {t("secrets.attach")}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

export function PendingSecretsBar({
  secrets,
  disabled,
  onRemove,
  onRestorePlainText,
}: {
  secrets: readonly PendingSecret[];
  disabled?: boolean;
  onRemove: (localId: string) => void;
  onRestorePlainText?: (secret: PendingSecret) => void;
}) {
  const { t } = useTranslation();
  if (!secrets.length) return null;
  return (
    <div
      className="flex flex-wrap items-center gap-1.5"
      aria-label={t("secrets.pendingList")}
    >
      {secrets.map((secret) => (
        <span
          key={secret.localId}
          className="inline-flex max-w-full items-center gap-1.5 rounded-md border border-border/80 bg-muted/50 px-2 py-1 text-xs text-foreground"
        >
          {secret.source === "1password" ? (
            <KeyRound
              className="size-3.5 shrink-0 text-muted-foreground"
              aria-hidden="true"
            />
          ) : (
            <Lock
              className="size-3.5 shrink-0 text-muted-foreground"
              aria-hidden="true"
            />
          )}
          <span className="truncate font-mono font-medium">{secret.name}</span>
          <span className="truncate font-mono text-[11px] text-muted-foreground">
            {secret.hint}
          </span>
          {secret.originalText && onRestorePlainText && !disabled && (
            <Button
              type="button"
              variant="ghost"
              size="icon-xs"
              className="size-4 text-muted-foreground hover:text-foreground"
              title={t("secrets.pasteAsPlainText")}
              aria-label={t("secrets.pasteAsPlainText")}
              onClick={() => onRestorePlainText(secret)}
            >
              <Undo2 className="size-3" aria-hidden="true" />
            </Button>
          )}
          {!disabled && (
            <Button
              type="button"
              variant="ghost"
              size="icon-xs"
              className="size-4 text-muted-foreground hover:text-foreground"
              aria-label={t("common.remove")}
              onClick={() => onRemove(secret.localId)}
            >
              <X className="size-3" aria-hidden="true" />
            </Button>
          )}
        </span>
      ))}
    </div>
  );
}
