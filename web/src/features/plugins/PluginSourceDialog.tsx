import { useId, useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import type { TFunction } from "i18next";
import { ChevronRight, Plus, Check } from "lucide-react";
import { api } from "@/api/client";
import type {
  PluginSource,
  PluginSourceInput,
  PluginSourceUpdateInput,
} from "@/api/types.gen";
import { ErrorNotice } from "@/components/common";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Field, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";

export type SniffedSpec = {
  kind: "git" | "https" | "github-topic" | "invalid";
  typeKey: string;
  authKey: string;
  defaultName: string;
};

export function pluginSourceDisplayName(
  source: Pick<PluginSource, "id" | "kind" | "name">,
  t: TFunction,
) {
  if (source.id === "official" || source.kind === "official") {
    return t("plugins.market.sourceOfficial");
  }
  if (source.id === "github-topic") {
    return t("plugins.market.sourceGitHubCommunity");
  }
  return source.name;
}

export function sniffSourceSpec(raw: string): SniffedSpec | null {
  const val = raw.trim();
  if (!val) return null;
  if (/\s/.test(val)) {
    return {
      kind: "invalid",
      typeKey: "plugins.sources.detectInvalid",
      authKey: "plugins.sources.detectInvalidHint",
      defaultName: "",
    };
  }
  if (/^topic:/i.test(val)) {
    const topic = val.slice(6).trim().toLowerCase();
    if (!/^[a-z0-9][a-z0-9-]{0,49}$/.test(topic)) {
      return {
        kind: "invalid",
        typeKey: "plugins.sources.detectInvalid",
        authKey: "plugins.sources.detectInvalidHint",
        defaultName: "",
      };
    }
    return {
      kind: "github-topic",
      typeKey: "plugins.sources.detectTopic",
      authKey: "plugins.sources.detectTopicAuth",
      defaultName: `GitHub · ${topic}`,
    };
  }
  if (/^github:/i.test(val)) {
    const slug = val
      .slice(7)
      .trim()
      .replace(/^\/+|\/+$/g, "")
      .replace(/\.git$/i, "");
    if (!/^[A-Za-z0-9][A-Za-z0-9._-]*\/[A-Za-z0-9][A-Za-z0-9._-]*$/.test(slug)) {
      return {
        kind: "invalid",
        typeKey: "plugins.sources.detectInvalid",
        authKey: "plugins.sources.detectInvalidHint",
        defaultName: "",
      };
    }
    return {
      kind: "git",
      typeKey: "plugins.sources.detectGit",
      authKey: "plugins.sources.detectGitAuth",
      defaultName: slug,
    };
  }
  const gitCandidate =
    /^git:/i.test(val) && !/^git@/i.test(val) ? val.slice(4).trim() : val;
  if (
    /^git:/i.test(val) ||
    /^[a-zA-Z0-9._-]+@[a-zA-Z0-9.-]+:.+$/.test(gitCandidate) ||
    /^ssh:\/\//i.test(gitCandidate) ||
    /^https:\/\/.+\.git$/i.test(gitCandidate)
  ) {
    const tail = gitCandidate
      .replace(/\.git$/i, "")
      .split(/[/:]/)
      .filter(Boolean)
      .pop();
    return {
      kind: "git",
      typeKey: "plugins.sources.detectGit",
      authKey: "plugins.sources.detectGitAuth",
      defaultName: tail || gitCandidate,
    };
  }
  if (/^https?:\/\//i.test(val)) {
    try {
      const u = new URL(val);
      const cleanPath = u.pathname.replace(/\/+$/, "");
      const segments = cleanPath.replace(/^\/+/, "").split("/").filter(Boolean);
      const isGitHubRepo =
        u.hostname.toLowerCase() === "github.com" &&
        segments.length === 2 &&
        !cleanPath.toLowerCase().endsWith(".json");
      if (isGitHubRepo) {
        return {
          kind: "git",
          typeKey: "plugins.sources.detectGit",
          authKey: "plugins.sources.detectGitAuth",
          defaultName: `${segments[0]}/${segments[1].replace(/\.git$/i, "")}`,
        };
      }
      if (!cleanPath) {
        return {
          kind: "invalid",
          typeKey: "plugins.sources.detectInvalid",
          authKey: "plugins.sources.detectInvalidHint",
          defaultName: "",
        };
      }
      return {
        kind: "https",
        typeKey: "plugins.sources.detectHttps",
        authKey: "plugins.sources.detectHttpsAuth",
        defaultName: u.hostname,
      };
    } catch {
      return {
        kind: "invalid",
        typeKey: "plugins.sources.detectInvalid",
        authKey: "plugins.sources.detectInvalidHint",
        defaultName: "",
      };
    }
  }
  return {
    kind: "invalid",
    typeKey: "plugins.sources.detectInvalid",
    authKey: "plugins.sources.detectInvalidHint",
    defaultName: "",
  };
}

export function AddPluginSourceDialog({
  onClose,
  onAdded,
}: {
  onClose: () => void;
  onAdded: (source: PluginSource) => void;
}) {
  const { t } = useTranslation();
  const id = useId();
  const [spec, setSpec] = useState("");
  const [name, setName] = useState("");
  const [ref, setRef] = useState("");
  const [token, setToken] = useState("");
  const [publicKey, setPublicKey] = useState("");
  const [showAdvanced, setShowAdvanced] = useState(false);

  const sniff = sniffSourceSpec(spec);
  const canSubmit = !!sniff && sniff.kind !== "invalid";

  const add = useMutation({
    mutationFn: (payload: PluginSourceInput) =>
      api<PluginSource>("/plugin-sources", payload, "POST"),
    onSuccess: (created) => {
      onAdded(created);
    },
  });

  function submit() {
    if (!canSubmit || add.isPending) return;
    add.mutate({
      spec: spec.trim(),
      name: name.trim() || undefined,
      ref: sniff.kind === "git" ? ref.trim() || undefined : undefined,
      token: sniff.kind !== "git" ? token.trim() || undefined : undefined,
      publicKey:
        sniff.kind === "https" ? publicKey.trim() || undefined : undefined,
    });
  }

  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !add.isPending) onClose();
      }}
    >
      <DialogContent className="max-h-[86dvh] overflow-x-hidden overflow-y-auto sm:max-w-[520px]">
        <DialogHeader>
          <DialogTitle>{t("plugins.sources.addTitle")}</DialogTitle>
          <DialogDescription>{t("plugins.sources.addHint")}</DialogDescription>
        </DialogHeader>

        <form
          className="grid min-w-0 grid-cols-1 gap-4"
          onSubmit={(e) => {
            e.preventDefault();
            submit();
          }}
        >
          <Field>
            <FieldLabel htmlFor={id + "-spec"}>
              {t("plugins.sources.addressLabel")}
            </FieldLabel>
            <Input
              id={id + "-spec"}
              autoFocus
              autoCapitalize="off"
              autoCorrect="off"
              spellCheck={false}
              className="font-mono text-xs"
              placeholder={t("plugins.sources.addressPlaceholder")}
              value={spec}
              disabled={add.isPending}
              onChange={(e) => {
                setSpec(e.target.value);
                if (add.isError) add.reset();
              }}
            />
          </Field>

          {sniff && (
            <div className="plugin-detect-box">
              <div className="plugin-detect-box-head">
                <span className="flex items-center gap-1.5">
                  <span
                    className="plugins-status-dot"
                    data-tone={sniff.kind === "invalid" ? "error" : "positive"}
                    aria-hidden="true"
                  />
                  <span>{t(sniff.typeKey)}</span>
                </span>
                {sniff.kind !== "invalid" && (
                  <span className="plugin-origin-pill">
                    {t("plugins.sources.autoDetected")}
                  </span>
                )}
              </div>
              <p className="text-xs text-muted-foreground">
                {t(sniff.authKey)}
              </p>
            </div>
          )}

          <Field>
            <FieldLabel htmlFor={id + "-name"}>
              {t("plugins.sources.nameLabel")}
            </FieldLabel>
            <Input
              id={id + "-name"}
              placeholder={
                sniff?.defaultName || t("plugins.sources.namePlaceholder")
              }
              value={name}
              disabled={add.isPending}
              onChange={(e) => setName(e.target.value)}
            />
          </Field>

          <button
            type="button"
            className="plugin-advanced-toggle"
            aria-expanded={showAdvanced}
            onClick={() => setShowAdvanced((v) => !v)}
          >
            <ChevronRight
              className={
                showAdvanced
                  ? "size-3.5 rotate-90 transition-transform"
                  : "size-3.5 transition-transform"
              }
              aria-hidden="true"
            />
            <span>{t("plugins.sources.advancedOptions")}</span>
          </button>

          {showAdvanced && (
            <div className="grid gap-3 rounded-lg border border-border/70 bg-muted/30 p-3">
              {sniff?.kind === "git" ? (
                <Field>
                  <FieldLabel htmlFor={id + "-ref"}>
                    {t("plugins.sources.branchLabel")}
                  </FieldLabel>
                  <Input
                    id={id + "-ref"}
                    className="font-mono text-xs"
                    placeholder={t("plugins.defaultBranch")}
                    value={ref}
                    disabled={add.isPending}
                    onChange={(e) => setRef(e.target.value)}
                  />
                </Field>
              ) : (
                <Field>
                  <FieldLabel htmlFor={id + "-token"}>
                    {t("plugins.sources.tokenLabel")}
                  </FieldLabel>
                  <Input
                    id={id + "-token"}
                    type="password"
                    autoComplete="new-password"
                    className="font-mono text-xs"
                    placeholder={t("plugins.sources.tokenPlaceholder")}
                    value={token}
                    disabled={add.isPending}
                    onChange={(e) => setToken(e.target.value)}
                  />
                  <p className="text-[11.5px] text-muted-foreground">
                    {t("plugins.sources.tokenWriteOnlyHint")}
                  </p>
                </Field>
              )}

              {sniff?.kind !== "git" && sniff?.kind !== "github-topic" && (
                <Field>
                  <FieldLabel htmlFor={id + "-key"}>
                    {t("plugins.sources.publicKeyLabel")}
                  </FieldLabel>
                  <Input
                    id={id + "-key"}
                    className="font-mono text-xs"
                    placeholder="ed25519:…"
                    value={publicKey}
                    disabled={add.isPending}
                    onChange={(e) => setPublicKey(e.target.value)}
                  />
                  <p className="text-[11.5px] text-muted-foreground">
                    {t("plugins.sources.publicKeyHint")}
                  </p>
                </Field>
              )}
            </div>
          )}

          {add.error && <ErrorNotice error={add.error} />}

          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              disabled={add.isPending}
              onClick={onClose}
            >
              {t("common.cancel")}
            </Button>
            <Button type="submit" disabled={!canSubmit || add.isPending}>
              <Plus data-icon="inline-start" />
              {add.isPending
                ? t("plugins.sources.syncing")
                : t("plugins.sources.addAndSync")}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

export function PluginSourceTokenDialog({
  source,
  onClose,
  onSaved,
}: {
  source: PluginSource;
  onClose: () => void;
  onSaved: (source: PluginSource) => void;
}) {
  const { t } = useTranslation();
  const id = useId();
  const [token, setToken] = useState("");

  const save = useMutation({
    mutationFn: (payload: PluginSourceUpdateInput) =>
      api<PluginSource>(`/plugin-sources/${source.id}`, payload, "PUT"),
    onSuccess: (updated) => {
      onSaved(updated);
    },
  });

  const displayName = pluginSourceDisplayName(source, t);

  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !save.isPending) onClose();
      }}
    >
      <DialogContent className="sm:max-w-[460px]">
        <DialogHeader>
          <DialogTitle>
            {t("plugins.sources.tokenDialogTitle", { name: displayName })}
          </DialogTitle>
          <DialogDescription>
            {source.kind === "github-topic"
              ? t("plugins.sources.tokenGitHubHint")
              : t("plugins.sources.tokenHttpsHint")}
          </DialogDescription>
        </DialogHeader>

        <form
          className="grid gap-4"
          onSubmit={(e) => {
            e.preventDefault();
            save.mutate({ token: token.trim() });
          }}
        >
          <Field>
            <FieldLabel htmlFor={id + "-tok"}>
              {t("plugins.sources.tokenFieldLabel")}
            </FieldLabel>
            <Input
              id={id + "-tok"}
              type="password"
              autoFocus
              autoComplete="new-password"
              className="font-mono text-xs"
              placeholder={
                source.kind === "github-topic"
                  ? "github_pat_…"
                  : t("plugins.sources.tokenPlaceholder")
              }
              value={token}
              disabled={save.isPending}
              onChange={(e) => setToken(e.target.value)}
            />
            <p className="text-[11.5px] text-muted-foreground">
              {source.hasToken
                ? t("plugins.sources.tokenClearHint")
                : t("plugins.sources.tokenWriteOnlyHint")}
            </p>
          </Field>

          {save.error && <ErrorNotice error={save.error} />}

          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              disabled={save.isPending}
              onClick={onClose}
            >
              {t("common.cancel")}
            </Button>
            <Button type="submit" disabled={save.isPending}>
              <Check data-icon="inline-start" />
              {save.isPending
                ? t("plugins.sources.syncing")
                : t("plugins.sources.saveAndSync")}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
