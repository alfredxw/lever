import { useRef, useState, type ChangeEvent } from "react";
import { FileInput, Loader2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { useHost } from "@/api/hostContext";
import { Button, type buttonVariants } from "@/components/ui/button";
import type { VariantProps } from "class-variance-authority";
import { importNoteFile } from "./noteFiles";

export const NOTE_IMPORT_ACCEPT = ".md,.markdown,.zip,.pdf";

export function isSupportedNoteImportFile(file: File): boolean {
  return /\.(md|markdown|zip|pdf)$/i.test(file.name);
}

export function useNoteImport(onOpen: (id: string) => void) {
  const { t } = useTranslation();
  const host = useHost();
  const inputRef = useRef<HTMLInputElement>(null);
  const [busy, setBusy] = useState(false);

  const importFile = async (file: File) => {
    if (busy) return;
    if (!isSupportedNoteImportFile(file)) {
      toast.error(t("tasks.importUnsupportedType"));
      return;
    }
    setBusy(true);
    try {
      onOpen((await importNoteFile(file, host.client)).id);
    } catch (e) {
      toast.error(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const onInputChange = (event: ChangeEvent<HTMLInputElement>) => {
    const file = event.currentTarget.files?.[0];
    event.currentTarget.value = "";
    if (!file) return;
    void importFile(file);
  };

  const pickFile = () => {
    if (!busy) inputRef.current?.click();
  };

  return {
    inputRef,
    busy,
    pickFile,
    importFile,
    onInputChange,
  };
}

export function NoteImport({
  onOpen,
  label,
  variant,
  size,
  disabled,
  className,
}: {
  onOpen: (id: string) => void;
  label?: string;
  variant?: VariantProps<typeof buttonVariants>["variant"];
  size?: VariantProps<typeof buttonVariants>["size"];
  disabled?: boolean;
  className?: string;
}) {
  const { t } = useTranslation();
  const { inputRef, busy, pickFile, onInputChange } = useNoteImport(onOpen);
  const resolvedVariant = variant ?? (label ? "outline" : "ghost");
  const resolvedSize = size ?? (label ? "default" : "icon-sm");
  const icon = busy ? (
    <Loader2
      className="animate-spin"
      data-icon={label ? "inline-start" : undefined}
      aria-hidden="true"
    />
  ) : (
    <FileInput
      data-icon={label ? "inline-start" : undefined}
      aria-hidden="true"
    />
  );

  return (
    <>
      <Button
        type="button"
        size={resolvedSize}
        variant={resolvedVariant}
        className={className}
        title={t("tasks.importFile")}
        aria-label={label ? undefined : t("tasks.importFile")}
        disabled={disabled || busy}
        onClick={pickFile}
      >
        {icon}
        {label}
      </Button>
      <input
        type="file"
        ref={inputRef}
        hidden
        accept={NOTE_IMPORT_ACCEPT}
        onChange={onInputChange}
      />
    </>
  );
}
