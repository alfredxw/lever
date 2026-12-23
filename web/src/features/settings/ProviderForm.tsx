import {
  useEffect,
  useId,
  useLayoutEffect,
  useRef,
  useState,
  type KeyboardEvent,
  type ReactNode,
} from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { FolderOpen, Plus, Trash2 } from "lucide-react";
import { isDesktopApp } from "@/api/desktop";
import { api, queryClient } from "@/api/client";
import { Dialogs } from "@/api/desktop";
import type {
  Plugin,
  Provider,
  ProviderContribution,
  ProviderInfo,
  ProviderType,
} from "@/api/types.gen";
import { ErrorNotice } from "@/components/common";
import { Button } from "@/components/ui/button";
import {
  Field,
  FieldContent,
  FieldDescription,
  FieldError,
  FieldTitle,
} from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Skeleton } from "@/components/ui/skeleton";
import { Switch } from "@/components/ui/switch";
import { providerConfiguration } from "@/features/runtime/connections";
import { connectionsQuery, providersQuery } from "@/features/runtime/queries";
import { useAutoSave } from "@/hooks/useAutoSave";
import type { AutoSaveMode } from "@/lib/autoSave";
import {
  applyEnvPaste,
  canonicalEnvSignature,
  createEmptyEnvRow,
  MAX_ENV_VARS,
  parseEnvPaste,
  parseEnvRows,
  toEnvRows,
  type EnvRow,
  type EnvValidationError,
} from "./providerEnv";
import {
  SettingsChoiceRow,
  SettingsGroup,
  SettingsRow,
} from "./SettingsControls";

const providerTypesQuery = {
  queryKey: ["provider-types"],
  queryFn: () => api<ProviderType[]>("/provider-types"),
  staleTime: Infinity,
};

type FormProps = {
  plugin: Plugin;
  item: ProviderContribution;
  defaultName: string;
  existing?: ProviderInfo;
  customExecutable?: boolean;
  localAction?: ReactNode;
  onSaved: (p: Provider, login: boolean) => void;
  onClose?: () => void;
};

type MutablePatch = {
  name: string;
  env?: Record<string, string>;
  autoCompactWindow?: number;
  idleCompaction?: string;
  chrome?: boolean;
  nativeTitles?: boolean;
};

function parseAutoCompact(raw: string): { value?: number; valid: boolean } {
  const text = raw.trim();
  if (!text) return { value: undefined, valid: true };
  if (!/^\d+$/.test(text)) return { valid: false };
  const value = Number(text);
  if (value < 100000 || value > 1000000) return { valid: false };
  return { value, valid: true };
}

function mutableSignature(patch: MutablePatch) {
  return JSON.stringify([
    patch.name.trim(),
    canonicalEnvSignature(patch.env),
    patch.autoCompactWindow ?? 0,
    patch.idleCompaction ?? "",
    patch.chrome === true,
    patch.nativeTitles !== false,
  ]);
}

function existingLaunch(
  existing: ProviderInfo | undefined,
  antigravity: boolean,
  customExecutable?: boolean,
) {
  if (existing && antigravity) {
    return existing.command === "agy"
      ? "cli"
      : existing.command
        ? "custom"
        : "managed";
  }
  return customExecutable ? "custom" : "cli";
}

export function ProviderForm(props: FormProps) {
  const types = useQuery(providerTypesQuery);
  if (types.isPending) return <Skeleton className="h-32" />;
  if (types.error)
    return (
      <ErrorNotice error={types.error} retry={() => void types.refetch()} />
    );
  return (
    <ConnectionForm
      {...props}
      definition={types.data.find((type) => type.id === props.item.driver)}
    />
  );
}

function ConnectionForm({
  plugin,
  item,
  existing,
  definition,
  defaultName,
  customExecutable,
  localAction,
  onSaved,
  onClose,
}: FormProps & { definition?: ProviderType }) {
  const { t } = useTranslation();
  const id = useId();
  const profiles = !!definition?.configEnv;
  const nativeLogin = profiles && plugin.builtin;
  const antigravity = item.driver === "antigravity";
  const [profile, setProfile] = useState(customExecutable ? "local" : "new");
  const [shareConfig, setShareConfig] = useState(true);
  const newProfile = !existing && nativeLogin && profile === "new";
  const useDirectory =
    profiles && (!!existing || !nativeLogin || profile === "directory");
  const [name, setName] = useState(existing?.name ?? defaultName);
  const [directory, setDirectory] = useState(existing?.configDir ?? "");
  const [shadow, setShadow] = useState(existing?.shadowHome ?? "");
  const [compact, setCompact] = useState(
    existing?.autoCompactWindow?.toString() ?? "",
  );
  const [idle, setIdle] = useState(existing?.idleCompaction || "default");
  const [chrome, setChrome] = useState(existing?.chrome === true);
  const [nativeTitles, setNativeTitles] = useState(
    existing?.nativeTitles !== false,
  );
  const [command, setCommand] = useState(
    existing?.command ?? item.command ?? "",
  );
  const [args, setArgs] = useState(existing?.args ?? item.args ?? []);
  const [envRows, setEnvRows] = useState<EnvRow[]>(() =>
    toEnvRows(existing?.env),
  );
  const envInputRefs = useRef<Map<number, HTMLInputElement>>(new Map());
  const [launch, setLaunch] = useState(() =>
    existingLaunch(existing, antigravity, customExecutable),
  );
  const [method, setMethod] = useState(
    existing?.authMethod || "oauth-personal",
  );
  const [project, setProject] = useState(existing?.gcpProject ?? "");
  const [location, setLocation] = useState(existing?.gcpLocation ?? "");
  const [apiKey, setApiKey] = useState("");
  const browse = useMutation({
    mutationFn: () => Dialogs.pickDirectories(directory.trim(), false),
    onSuccess: ([path]) => {
      if (path) setDirectory(path);
    },
  });

  const executable =
    antigravity && launch !== "custom"
      ? launch === "cli"
        ? "agy"
        : ""
      : command.trim();
  const authMethods = definition?.authMethods ?? [];
  const managedAuth =
    authMethods.length > 0 &&
    (launch === "managed" ||
      (launch === "custom" &&
        executable !== "" &&
        !/(^|[\\/])(agy|antigravity)(\.exe)?$/i.test(executable)));
  const gcp =
    managedAuth && (method === "oauth-business" || method === "agent-platform");
  const configDir = useDirectory ? directory.trim() : "";
  const shadowHome = definition?.shadowHome && !newProfile ? shadow.trim() : "";
  const authMethod =
    managedAuth &&
    (method !== "oauth-personal" || existing?.authMethod === method)
      ? method
      : "";
  const gcpProject = gcp ? project.trim() : "";
  const gcpLocation = gcp ? location.trim() : "";
  const copy =
    !!existing &&
    (executable !== existing.command ||
      configDir !== (existing.configDir ?? "") ||
      shadowHome !== (existing.shadowHome ?? "") ||
      authMethod !== (existing.authMethod ?? "") ||
      gcpProject !== (existing.gcpProject ?? "") ||
      gcpLocation !== (existing.gcpLocation ?? "") ||
      args.length !== (existing.args?.length ?? 0) ||
      args.some((arg, i) => arg !== existing.args?.[i]));
  const initialKey =
    (!existing || copy) &&
    managedAuth &&
    (method === "gemini-api-key" || method === "agent-platform");

  const existingRef = useRef(existing);
  useLayoutEffect(() => {
    existingRef.current = existing;
  });
  const existingMutableSig = existing
    ? mutableSignature({
        name: existing.name,
        env: existing.env,
        autoCompactWindow: existing.autoCompactWindow,
        idleCompaction: existing.idleCompaction,
        chrome: existing.chrome,
        nativeTitles: existing.nativeTitles,
      })
    : undefined;
  const prevExistingSig = useRef(existingMutableSig);
  const pendingOwnEchoes = useRef<string[]>([]);

  const autoSave = useAutoSave<MutablePatch, Provider>({
    initialSignature: existingMutableSig,
    save: (patch) =>
      api<Provider>("/providers", {
        ...providerConfiguration(existingRef.current!),
        ...patch,
      }),
    onSaved: (saved) => {
      const prevEnvSig = canonicalEnvSignature(existingRef.current?.env);
      const nextEnvSig = canonicalEnvSignature(saved.env);
      const sig = mutableSignature({
        name: saved.name,
        env: saved.env,
        autoCompactWindow: saved.autoCompactWindow,
        idleCompaction: saved.idleCompaction,
        chrome: saved.chrome,
        nativeTitles: saved.nativeTitles,
      });
      if (sig !== prevExistingSig.current) pendingOwnEchoes.current.push(sig);
      const updateRows = (rows: ProviderInfo[] | undefined) =>
        rows?.map((row) =>
          row.id === saved.id
            ? {
                ...row,
                name: saved.name,
                env: saved.env,
                autoCompactWindow: saved.autoCompactWindow,
                idleCompaction: saved.idleCompaction,
                chrome: saved.chrome,
                nativeTitles: saved.nativeTitles,
              }
            : row,
        );
      queryClient.setQueryData<ProviderInfo[]>(
        providersQuery.queryKey,
        updateRows,
      );
      queryClient.setQueryData<ProviderInfo[]>(
        connectionsQuery.queryKey,
        updateRows,
      );
      void queryClient.invalidateQueries({ queryKey: providersQuery.queryKey });
      if (prevEnvSig !== nextEnvSig) {
        void queryClient.invalidateQueries({ queryKey: ["models", saved.id] });
      }
    },
  });

  useEffect(() => {
    if (!existing || !existingMutableSig) return;
    if (existingMutableSig === prevExistingSig.current) return;
    prevExistingSig.current = existingMutableSig;
    const echoIndex = pendingOwnEchoes.current.indexOf(existingMutableSig);
    if (echoIndex !== -1) {
      pendingOwnEchoes.current.splice(0, echoIndex + 1);
      return;
    }
    pendingOwnEchoes.current = [];
    autoSave.syncSaved(existingMutableSig);
    if (!copy && !autoSave.saving && !autoSave.pending && !autoSave.error) {
      setName(existing.name);
      setEnvRows(toEnvRows(existing.env));
      setCompact(existing.autoCompactWindow?.toString() ?? "");
      setIdle(existing.idleCompaction || "default");
      setChrome(existing.chrome === true);
      setNativeTitles(existing.nativeTitles !== false);
    }
  }, [
    existing,
    existingMutableSig,
    copy,
    autoSave.saving,
    autoSave.pending,
    autoSave.error,
    autoSave.syncSaved,
  ]);

  const prevCopy = useRef(copy);
  useEffect(() => {
    if (copy) {
      autoSave.cancelPending();
    } else if (prevCopy.current) {
      scheduleMutable(
        { name, envRows, compact, idle, chrome, nativeTitles },
        "debounced",
      );
    }
    prevCopy.current = copy;
  });

  const parsedCompact = definition?.autoCompactWindow
    ? parseAutoCompact(compact)
    : { value: undefined, valid: true };
  const parsedEnv = parseEnvRows(envRows, definition?.configEnv);
  const nameInvalid = !!existing && !copy && !name.trim();
  const compactInvalid = !!existing && !copy && !parsedCompact.valid;

  function formatEnvError(error: EnvValidationError): string {
    switch (error.kind) {
      case "nameRequired":
        return t("providers.envNameRequired");
      case "invalidName":
        return t("providers.envInvalidName");
      case "duplicate":
        return t("providers.envDuplicate", { name: error.name });
      case "reserved":
        return t("providers.envReserved", { variable: error.variable });
      case "invalidValue":
        return t("providers.envInvalidValue");
      case "tooMany":
        return t("providers.envTooMany", { max: error.max });
    }
  }

  function scheduleMutable(
    next: {
      name: string;
      envRows: readonly EnvRow[];
      compact: string;
      idle: string;
      chrome: boolean;
      nativeTitles: boolean;
    },
    mode: AutoSaveMode,
  ) {
    if (!existing || copy) return;
    const trimmedName = next.name.trim();
    const compactResult = definition?.autoCompactWindow
      ? parseAutoCompact(next.compact)
      : { value: undefined, valid: true };
    const envResult = parseEnvRows(next.envRows, definition?.configEnv);
    if (
      !trimmedName ||
      trimmedName.length > 100 ||
      !compactResult.valid ||
      !envResult.valid
    ) {
      autoSave.cancelPending();
      return;
    }
    const patch: MutablePatch = {
      name: trimmedName,
      env: envResult.env,
      autoCompactWindow: compactResult.value,
      idleCompaction: next.idle === "default" ? undefined : next.idle,
      ...(definition?.chrome
        ? { chrome: next.chrome || undefined }
        : {}),
      ...(definition?.nativeTitles
        ? { nativeTitles: next.nativeTitles ? undefined : false }
        : {}),
    };
    autoSave.schedule(patch, mutableSignature(patch), mode);
  }

  function flushOnEnter(event: KeyboardEvent<HTMLInputElement>) {
    if (event.key === "Enter" && existing && !copy) {
      event.preventDefault();
      autoSave.flush();
    }
  }

  function resetIdentity() {
    if (!existing) return;
    setCommand(existing.command ?? item.command ?? "");
    setArgs(existing.args ?? item.args ?? []);
    setEnvRows(toEnvRows(existing.env));
    setLaunch(existingLaunch(existing, antigravity, customExecutable));
    setDirectory(existing.configDir ?? "");
    setShadow(existing.shadowHome ?? "");
    setMethod(existing.authMethod || "oauth-personal");
    setProject(existing.gcpProject ?? "");
    setLocation(existing.gcpLocation ?? "");
    setApiKey("");
    setName(existing.name);
    setCompact(existing.autoCompactWindow?.toString() ?? "");
    setIdle(existing.idleCompaction || "default");
    setChrome(existing.chrome === true);
    setNativeTitles(existing.nativeTitles !== false);
    save.reset();
    autoSave.cancelPending();
  }

  function addEnvRow() {
    const row = createEmptyEnvRow();
    setEnvRows((prev) => [...prev, row]);
    requestAnimationFrame(() => {
      envInputRefs.current.get(row.id)?.focus();
    });
  }

  function updateEnvRow(
    rowId: number,
    field: "key" | "value",
    nextValue: string,
  ) {
    const nextRows = envRows.map((row) =>
      row.id === rowId ? { ...row, [field]: nextValue } : row,
    );
    setEnvRows(nextRows);
    scheduleMutable(
      { name, envRows: nextRows, compact, idle, chrome, nativeTitles },
      "debounced",
    );
  }

  function removeEnvRow(rowId: number) {
    const nextRows = envRows.filter((row) => row.id !== rowId);
    setEnvRows(nextRows);
    scheduleMutable(
      { name, envRows: nextRows, compact, idle, chrome, nativeTitles },
      "immediate",
    );
  }

  const save = useMutation({
    mutationFn: () =>
      api<Provider>("/providers", {
        id: copy ? "" : (existing?.id ?? ""),
        pluginId: plugin.id,
        contributionId: item.id,
        type: item.driver,
        name: name.trim(),
        enabled: copy || (existing?.enabled ?? true),
        command: executable,
        args,
        env: parsedEnv.env,
        configDir: configDir || undefined,
        newProfile: newProfile || undefined,
        shareConfig:
          newProfile && definition?.shadowHome ? shareConfig : undefined,
        shadowHome: shadowHome || undefined,
        autoCompactWindow: Number(compact) || undefined,
        idleCompaction: idle === "default" ? undefined : idle,
        chrome: definition?.chrome && chrome ? true : undefined,
        nativeTitles:
          definition?.nativeTitles && !nativeTitles ? false : undefined,
        authMethod: authMethod || undefined,
        apiKey: initialKey ? apiKey.trim() || undefined : undefined,
        gcpProject: gcpProject || undefined,
        gcpLocation: gcpLocation || undefined,
      }),
    onSuccess: (provider) => onSaved(provider, newProfile),
  });
  const manualSubmit = !existing || copy;
  const disabled = save.isPending;
  const choice = (
    title: string,
    value: string,
    onChange: (value: string) => void,
    options: [string, string][],
  ) => (
    <SettingsChoiceRow
      title={t(title)}
      value={value}
      onChange={onChange}
      disabled={disabled}
      options={options.map(([v, key]) => ({ value: v, label: t(key) }))}
    />
  );

  return (
    <form
      className="provider-form"
      onSubmit={(event) => {
        event.preventDefault();
        if (!manualSubmit) {
          autoSave.flush();
          return;
        }
        if (name.trim() && parsedEnv.valid && !disabled) save.mutate();
      }}
    >
      <SettingsGroup title={t("providers.configuration")}>
        <SettingsRow id={id + "-name"} title={t("connections.name")}>
          <div className="flex w-full flex-col gap-1">
            <Input
              id={id + "-name"}
              required
              maxLength={100}
              value={name}
              placeholder={t("connections.nameExample")}
              disabled={disabled}
              aria-invalid={nameInvalid || undefined}
              aria-describedby={nameInvalid ? id + "-name-error" : undefined}
              onChange={(e) => {
                const nextName = e.target.value;
                setName(nextName);
                scheduleMutable(
                  { name: nextName, envRows, compact, idle, chrome, nativeTitles },
                  "debounced",
                );
              }}
              onBlur={() => autoSave.flush()}
              onKeyDown={flushOnEnter}
            />
            {nameInvalid && (
              <FieldError id={id + "-name-error"} className="text-xs">
                {t("providers.nameRequired")}
              </FieldError>
            )}
          </div>
        </SettingsRow>
        {antigravity &&
          choice("providers.launchSource", launch, setLaunch, [
            ["cli", "connections.localCLI"],
            ["managed", "antigravity.managed"],
            ["custom", "providers.source.custom"],
          ])}
        {(!antigravity || launch === "custom") && (
          <SettingsRow
            id={id + "-command"}
            title={t("settings.executable")}
            description={
              existing?.path && existing.path !== executable
                ? existing.path
                : undefined
            }
          >
            <Input
              id={id + "-command"}
              value={command}
              disabled={disabled}
              readOnly={!plugin.builtin}
              required={item.driver === "acp" || launch === "custom"}
              placeholder={
                item.command ||
                (antigravity
                  ? "agy"
                  : item.driver === "acp"
                    ? "/path/to/acp-agent"
                    : item.driver)
              }
              spellCheck={false}
              onChange={(e) => setCommand(e.target.value)}
            />
          </SettingsRow>
        )}
        {antigravity &&
          launch !== "custom" &&
          existing?.path &&
          executable === existing.command && (
            <SettingsRow title={t("settings.executable")}>
              <code>{existing.path}</code>
            </SettingsRow>
          )}
        {!existing &&
          nativeLogin &&
          choice("settings.authentication", profile, setProfile, [
            ["local", "connections.localDefault"],
            [
              "new",
              item.driver === "pi"
                ? "connections.newDirectory"
                : "connections.newLogin",
            ],
            ["directory", "connections.useDirectory"],
          ])}
        {newProfile && definition?.shadowHome && (
          <SettingsRow
            id={id + "-share-config"}
            title={t("providers.shareCodexConfig")}
            description={t("providers.shareCodexConfigHint")}
          >
            <Switch
              id={id + "-share-config"}
              aria-describedby={id + "-share-config-description"}
              checked={shareConfig}
              disabled={disabled}
              onCheckedChange={setShareConfig}
            />
          </SettingsRow>
        )}
        {useDirectory && (
          <SettingsRow
            id={id + "-directory"}
            title={t("providers.configDir")}
            description={t("providers.configDirHint", {
              variable: definition?.configEnv,
            })}
          >
            <Input
              id={id + "-directory"}
              className="min-w-0 flex-1"
              required={!existing && nativeLogin}
              value={directory}
              spellCheck={false}
              disabled={disabled}
              placeholder={
                existing && !existing.shadowHome
                  ? existing.configPath || t("providers.configDirDefault")
                  : t("providers.configDirDefault")
              }
              onChange={(e) => setDirectory(e.target.value)}
            />
            {isDesktopApp() && (
              <Button
                type="button"
                size="icon-sm"
                variant="outline"
                aria-label={t("connections.pickDirectory")}
                disabled={disabled || browse.isPending}
                onClick={() => browse.mutate()}
              >
                <FolderOpen />
              </Button>
            )}
          </SettingsRow>
        )}
        {definition?.shadowHome && !newProfile && (
          <SettingsRow
            id={id + "-shadow"}
            title={t("providers.shadowHome")}
            description={t("providers.shadowHomeHint")}
          >
            <Input
              id={id + "-shadow"}
              value={shadow}
              placeholder="~/…"
              spellCheck={false}
              disabled={disabled}
              onChange={(e) => setShadow(e.target.value)}
            />
          </SettingsRow>
        )}
        {definition?.autoCompactWindow && (
          <SettingsRow
            id={id + "-compact"}
            title={t("providers.autoCompact")}
            description={t("providers.autoCompactHint")}
          >
            <div className="flex w-full flex-col gap-1">
              <Input
                id={id + "-compact"}
                type="number"
                min={100000}
                max={1000000}
                step={1}
                value={compact}
                placeholder={t("common.default")}
                disabled={disabled}
                aria-invalid={compactInvalid || undefined}
                aria-describedby={
                  compactInvalid
                    ? `${id}-compact-description ${id}-compact-error`
                    : `${id}-compact-description`
                }
                onChange={(e) => {
                  const nextCompact = e.target.value;
                  setCompact(nextCompact);
                  scheduleMutable(
                    { name, envRows, compact: nextCompact, idle, chrome, nativeTitles },
                    "debounced",
                  );
                }}
                onBlur={() => autoSave.flush()}
                onKeyDown={flushOnEnter}
              />
              {compactInvalid && (
                <FieldError id={id + "-compact-error"} className="text-xs">
                  {t("providers.invalidAutoCompact")}
                </FieldError>
              )}
            </div>
          </SettingsRow>
        )}
        {definition?.idleCompactionModes && (
          <SettingsChoiceRow
            title={t("providers.idleCompaction")}
            description={t("providers.idleCompactionHint")}
            value={idle}
            onChange={(nextIdle) => {
              setIdle(nextIdle);
              scheduleMutable(
                { name, envRows, compact, idle: nextIdle, chrome, nativeTitles },
                "immediate",
              );
            }}
            disabled={disabled}
            options={["default", ...definition.idleCompactionModes].map(
              (value) => ({ value, label: t("providers.idle." + value) }),
            )}
          />
        )}
        {definition?.chrome && (
          <SettingsRow
            id={id + "-chrome"}
            title={t("providers.chrome")}
            description={t("providers.chromeHint")}
          >
            <Switch
              id={id + "-chrome"}
              aria-describedby={id + "-chrome-description"}
              checked={chrome}
              disabled={disabled}
              onCheckedChange={(nextChrome) => {
                setChrome(nextChrome);
                scheduleMutable(
                  { name, envRows, compact, idle, chrome: nextChrome, nativeTitles },
                  "immediate",
                );
              }}
            />
          </SettingsRow>
        )}
        {definition?.nativeTitles && (
          <SettingsRow
            id={id + "-native-titles"}
            title={t("providers.nativeTitles")}
            description={t("providers.nativeTitlesHint")}
          >
            <Switch
              id={id + "-native-titles"}
              aria-describedby={id + "-native-titles-description"}
              checked={nativeTitles}
              disabled={disabled}
              onCheckedChange={(nextNativeTitles) => {
                setNativeTitles(nextNativeTitles);
                scheduleMutable(
                  {
                    name,
                    envRows,
                    compact,
                    idle,
                    chrome,
                    nativeTitles: nextNativeTitles,
                  },
                  "immediate",
                );
              }}
            />
          </SettingsRow>
        )}
        {managedAuth &&
          choice(
            "settings.authentication",
            method,
            (next) => {
              setMethod(next);
              setApiKey("");
            },
            authMethods.map((m) => [m, "providers.auth." + m]),
          )}
        {initialKey && (
          <SettingsRow
            id={id + "-api-key"}
            title={t("providers.apiKey")}
            description={t("providers.apiKeyHint")}
          >
            <Input
              id={id + "-api-key"}
              type="password"
              autoComplete="new-password"
              spellCheck={false}
              value={apiKey}
              disabled={disabled}
              onChange={(event) => setApiKey(event.target.value)}
            />
          </SettingsRow>
        )}
        {gcp && (
          <SettingsRow id={id + "-project"} title={t("providers.gcpProject")}>
            <Input
              id={id + "-project"}
              required={method === "oauth-business"}
              value={project}
              spellCheck={false}
              placeholder="my-project-id"
              disabled={disabled}
              onChange={(e) => setProject(e.target.value)}
            />
          </SettingsRow>
        )}
        {gcp && (
          <SettingsRow id={id + "-location"} title={t("providers.gcpLocation")}>
            <Input
              id={id + "-location"}
              required={method === "oauth-business"}
              value={location}
              spellCheck={false}
              placeholder="us-central1"
              disabled={disabled}
              onChange={(e) => setLocation(e.target.value)}
            />
          </SettingsRow>
        )}
        {definition?.arguments && (
          <SettingsRow title={t("providers.arguments")}>
            <div className="flex w-full flex-col items-start gap-2">
              {args.map((arg, i) => (
                <div key={i} className="flex w-full items-center gap-2">
                  <Input
                    aria-label={t("providers.argument", { index: i + 1 })}
                    value={arg}
                    disabled={disabled}
                    readOnly={!plugin.builtin}
                    spellCheck={false}
                    onChange={(e) =>
                      setArgs(
                        args.map((a, j) => (j === i ? e.target.value : a)),
                      )
                    }
                  />
                  {plugin.builtin && (
                    <Button
                      type="button"
                      size="icon-sm"
                      variant="ghost"
                      disabled={disabled}
                      aria-label={t("providers.removeArgument", {
                        index: i + 1,
                      })}
                      onClick={() => setArgs(args.filter((_, j) => i !== j))}
                    >
                      <Trash2 />
                    </Button>
                  )}
                </div>
              ))}
              {plugin.builtin && (
                <Button
                  type="button"
                  size="sm"
                  variant="ghost"
                  disabled={disabled}
                  onClick={() => setArgs([...args, ""])}
                >
                  <Plus data-icon="inline-start" />
                  {t("providers.addArgument")}
                </Button>
              )}
            </div>
          </SettingsRow>
        )}
        <Field
          className="settings-row provider-env-field"
          orientation="responsive"
        >
          <FieldContent>
            <FieldTitle id={id + "-env"}>{t("providers.env")}</FieldTitle>
            <FieldDescription id={id + "-env-description"}>
              {t("providers.envHint")}
            </FieldDescription>
          </FieldContent>
          <div className="settings-control">
            <Button
              type="button"
              size="sm"
              variant="outline"
              disabled={disabled || envRows.length >= MAX_ENV_VARS}
              onClick={addEnvRow}
            >
              <Plus data-icon="inline-start" />
              {t("providers.addEnv")}
            </Button>
          </div>
          {(envRows.length > 0 || parsedEnv.listError) && (
            <div
              className="provider-env-list"
              role="group"
              aria-labelledby={id + "-env"}
            >
              {envRows.map((row, index) => {
                const rowError = parsedEnv.rowErrors[row.id];
                const errorId = `${id}-env-error-${row.id}`;
                const keyInvalid =
                  !!rowError && rowError.kind !== "invalidValue";
                const valueInvalid = rowError?.kind === "invalidValue";
                return (
                  <div key={row.id} className="provider-env-row">
                    <Input
                      ref={(el) => {
                        if (el) envInputRefs.current.set(row.id, el);
                        else envInputRefs.current.delete(row.id);
                      }}
                      className="font-mono text-xs"
                      aria-label={t("providers.envName", { index: index + 1 })}
                      aria-invalid={keyInvalid || undefined}
                      aria-describedby={keyInvalid ? errorId : undefined}
                      value={row.key}
                      placeholder="HTTPS_PROXY"
                      disabled={disabled}
                      autoComplete="off"
                      spellCheck={false}
                      onChange={(event) =>
                        updateEnvRow(row.id, "key", event.target.value)
                      }
                      onPaste={(event) => {
                        const pasted = parseEnvPaste(
                          event.clipboardData.getData("text"),
                        );
                        if (!pasted) return;
                        event.preventDefault();
                        const nextRows = applyEnvPaste(envRows, row.id, pasted);
                        setEnvRows(nextRows);
                        scheduleMutable(
                          {
                            name,
                            envRows: nextRows,
                            compact,
                            idle,
                            chrome,
                            nativeTitles,
                          },
                          "immediate",
                        );
                      }}
                      onBlur={() => autoSave.flush()}
                      onKeyDown={flushOnEnter}
                    />
                    <Input
                      className="provider-env-value font-mono text-xs"
                      aria-label={t("providers.envValue", { index: index + 1 })}
                      aria-invalid={valueInvalid || undefined}
                      aria-describedby={valueInvalid ? errorId : undefined}
                      value={row.value}
                      placeholder={t("providers.envValuePlaceholder")}
                      disabled={disabled}
                      autoComplete="off"
                      spellCheck={false}
                      onChange={(event) =>
                        updateEnvRow(row.id, "value", event.target.value)
                      }
                      onBlur={() => autoSave.flush()}
                      onKeyDown={flushOnEnter}
                    />
                    <Button
                      type="button"
                      size="icon-sm"
                      variant="ghost"
                      className="provider-env-remove"
                      disabled={disabled}
                      aria-label={t("providers.removeEnv", {
                        index: index + 1,
                      })}
                      onClick={() => removeEnvRow(row.id)}
                    >
                      <Trash2 />
                    </Button>
                    {rowError && (
                      <FieldError
                        id={errorId}
                        className="provider-env-row-error text-xs"
                      >
                        {formatEnvError(rowError)}
                      </FieldError>
                    )}
                  </div>
                );
              })}
              {parsedEnv.listError && (
                <FieldError className="text-xs">
                  {formatEnvError(parsedEnv.listError)}
                </FieldError>
              )}
            </div>
          )}
        </Field>
      </SettingsGroup>
      {browse.error && <ErrorNotice error={browse.error} />}
      {save.error && <ErrorNotice error={save.error} />}
      {!manualSubmit && !!autoSave.error && (
        <ErrorNotice error={autoSave.error} retry={autoSave.retry} />
      )}
      {!manualSubmit && autoSave.saving && (
        <p role="status" className="text-xs text-muted-foreground">
          {t("common.saving")}
        </p>
      )}
      {manualSubmit && (
        <div className="provider-form-footer">
          {localAction}
          {copy && <p>{t("providers.identity")}</p>}
          <div className="flex flex-wrap justify-end gap-2">
            {(onClose || copy) && (
              <Button
                type="button"
                size="sm"
                variant="ghost"
                disabled={disabled}
                onClick={copy ? resetIdentity : onClose}
              >
                {t("common.cancel")}
              </Button>
            )}
            <Button
              type="submit"
              size="sm"
              disabled={!name.trim() || !parsedEnv.valid || disabled}
            >
              {t(
                copy
                  ? "providers.saveAsNew"
                  : newProfile
                    ? "connections.addAndLogin"
                    : "providers.saveAndDetect",
              )}
            </Button>
          </div>
        </div>
      )}
    </form>
  );
}
