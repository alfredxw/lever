import { useEffect, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { KeyRound, RefreshCw } from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { useHost } from "@/api/hostContext";
import type {
  SecretProvidersConfig,
  SecretProvidersResponse,
} from "@/api/types.gen";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { SettingsGroup, SettingsRow } from "./SettingsControls";

export const secretsSearchFields = [
  "secretsDescription",
  "onePasswordTitle",
  "onePasswordDescription",
  "onePasswordMode",
] as const;

export function useSecretProviders(enabled = true) {
  const host = useHost();
  return useQuery({
    queryKey: ["settings", "secrets", host.id],
    queryFn: () =>
      host.api<SecretProvidersResponse>("/settings/secrets", undefined, "GET"),
    enabled,
    staleTime: 30_000,
    retry: false,
  });
}

export function SecretsSettings({ active }: { active: boolean }) {
  const { t } = useTranslation();
  const host = useHost();
  const queryClient = useQueryClient();
  const query = useSecretProviders(active);

  const [enabled, setEnabled] = useState(false);
  const [mode, setMode] = useState<"desktop" | "service_account" | "connect">(
    "desktop",
  );
  const [account, setAccount] = useState("");
  const [connectHost, setConnectHost] = useState("");
  const [serviceAccountToken, setServiceAccountToken] = useState("");
  const [connectToken, setConnectToken] = useState("");

  useEffect(() => {
    const op = query.data?.config.onePassword;
    if (!op) return;
    setEnabled(Boolean(op.enabled));
    setMode(
      op.mode === "service_account" || op.mode === "connect"
        ? op.mode
        : "desktop",
    );
    setAccount(op.account ?? "");
    setConnectHost(op.connectHost ?? "");
  }, [query.data]);

  const saveMutation = useMutation({
    mutationFn: (payload: SecretProvidersConfig) =>
      host.api<SecretProvidersResponse>("/settings/secrets", payload, "PUT"),
    onSuccess: (next) => {
      queryClient.setQueryData(["settings", "secrets", host.id], next);
      setServiceAccountToken("");
      setConnectToken("");
      toast.success(t("settings.saved"));
    },
    onError: (err: unknown) => {
      toast.error(err instanceof Error ? err.message : String(err));
    },
  });

  const testMutation = useMutation({
    mutationFn: () =>
      host.api<SecretProvidersResponse>(
        "/settings/secrets/1password/test",
        {},
        "POST",
      ),
    onSuccess: (next) => {
      queryClient.setQueryData(["settings", "secrets", host.id], next);
      if (next.onePassword.ready) {
        toast.success(next.onePassword.message || t("secrets.connected"));
      } else {
        toast.error(next.onePassword.message || t("secrets.notConnected"));
      }
    },
    onError: (err: unknown) => {
      toast.error(err instanceof Error ? err.message : String(err));
    },
  });

  const opConfig = query.data?.config.onePassword;
  const opStatus = query.data?.onePassword;
  const busy = saveMutation.isPending || testMutation.isPending;

  function persist(overrides?: Partial<NonNullable<SecretProvidersConfig["onePassword"]>>) {
    saveMutation.mutate({
      onePassword: {
        enabled,
        mode,
        account: account.trim() || undefined,
        connectHost: connectHost.trim() || undefined,
        ...(serviceAccountToken.trim()
          ? { serviceAccountToken: serviceAccountToken.trim() }
          : {}),
        ...(connectToken.trim() ? { connectToken: connectToken.trim() } : {}),
        ...overrides,
      },
    });
  }

  return (
    <>
      <SettingsGroup title={t("secrets.onePasswordTitle")}>
        <SettingsRow
          title={t("secrets.onePasswordEnable")}
          description={t("secrets.onePasswordDescription")}
        >
          <Switch
            checked={enabled}
            disabled={busy || query.isLoading}
            onCheckedChange={(checked) => {
              setEnabled(checked);
              persist({ enabled: checked });
            }}
          />
        </SettingsRow>

        <SettingsRow
          title={t("secrets.cliStatus")}
          description={
            opStatus?.message ||
            (opStatus?.cliInstalled
              ? t("secrets.cliInstalledVersion", {
                  version: opStatus.cliVersion || "op",
                })
              : t("secrets.cliMissing"))
          }
        >
          <div className="flex items-center gap-2">
            <Badge variant="outline" className="font-mono text-[11px]">
              {!opStatus?.cliInstalled
                ? t("secrets.statusMissing")
                : opStatus.locked
                  ? t("secrets.statusLocked")
                  : opStatus.ready
                    ? opStatus.account || t("secrets.statusReady")
                    : t("secrets.statusDisabled")}
            </Badge>
            <Button
              type="button"
              variant="outline"
              size="sm"
              disabled={busy || !opStatus?.cliInstalled}
              onClick={() => testMutation.mutate()}
            >
              <RefreshCw
                className={
                  testMutation.isPending
                    ? "mr-1.5 size-3.5 animate-spin"
                    : "mr-1.5 size-3.5"
                }
                aria-hidden="true"
              />
              {t("secrets.refreshStatus")}
            </Button>
          </div>
        </SettingsRow>

        <SettingsRow
          title={t("secrets.onePasswordMode")}
          description={t("secrets.onePasswordModeDescription")}
        >
          <ToggleGroup
            type="single"
            variant="segmented"
            size="sm"
            value={mode}
            onValueChange={(next) => {
              if (
                next === "desktop" ||
                next === "service_account" ||
                next === "connect"
              ) {
                setMode(next);
              }
            }}
          >
            <ToggleGroupItem value="desktop">
              {t("secrets.modeDesktop")}
            </ToggleGroupItem>
            <ToggleGroupItem value="service_account">
              {t("secrets.modeServiceAccount")}
            </ToggleGroupItem>
            <ToggleGroupItem value="connect">Connect</ToggleGroupItem>
          </ToggleGroup>
        </SettingsRow>

        {mode === "desktop" && (
          <SettingsRow
            title={t("secrets.accountLabel")}
            description={t("secrets.accountDescription")}
          >
            <Input
              className="w-60 font-mono text-xs"
              placeholder="my.1password.com"
              value={account}
              disabled={busy}
              onChange={(e) => setAccount(e.target.value)}
            />
          </SettingsRow>
        )}

        {mode === "service_account" && (
          <SettingsRow
            title={t("secrets.serviceAccountTokenLabel")}
            description={t("secrets.serviceAccountTokenDescription")}
          >
            <div className="flex flex-wrap items-center gap-2">
              <Input
                type="password"
                autoComplete="off"
                className="w-60 font-mono text-xs"
                placeholder={
                  opConfig?.hasServiceAccountToken
                    ? t("secrets.tokenSavedPlaceholder")
                    : "ops_..."
                }
                value={serviceAccountToken}
                disabled={busy}
                onChange={(e) => setServiceAccountToken(e.target.value)}
              />
              {opConfig?.hasServiceAccountToken && (
                <Button
                  type="button"
                  variant="ghost"
                  size="sm"
                  disabled={busy}
                  onClick={() => persist({ clearServiceAccountToken: true })}
                >
                  {t("common.clear")}
                </Button>
              )}
            </div>
          </SettingsRow>
        )}

        {mode === "connect" && (
          <>
            <SettingsRow
              title={t("secrets.connectHostLabel")}
              description={t("secrets.connectHostDescription")}
            >
              <Input
                className="w-60 font-mono text-xs"
                placeholder="https://connect.example.com:8080"
                value={connectHost}
                disabled={busy}
                onChange={(e) => setConnectHost(e.target.value)}
              />
            </SettingsRow>
            <SettingsRow
              title={t("secrets.connectTokenLabel")}
              description={t("secrets.connectTokenDescription")}
            >
              <div className="flex flex-wrap items-center gap-2">
                <Input
                  type="password"
                  autoComplete="off"
                  className="w-60 font-mono text-xs"
                  placeholder={
                    opConfig?.hasConnectToken
                      ? t("secrets.tokenSavedPlaceholder")
                      : "eyJ..."
                  }
                  value={connectToken}
                  disabled={busy}
                  onChange={(e) => setConnectToken(e.target.value)}
                />
                {opConfig?.hasConnectToken && (
                  <Button
                    type="button"
                    variant="ghost"
                    size="sm"
                    disabled={busy}
                    onClick={() => persist({ clearConnectToken: true })}
                  >
                    {t("common.clear")}
                  </Button>
                )}
              </div>
            </SettingsRow>
          </>
        )}

        <div className="flex items-center justify-between gap-3 px-4 py-3">
          <p className="flex items-center gap-1.5 text-xs text-muted-foreground">
            <KeyRound className="size-3.5 shrink-0" aria-hidden="true" />
            <span>{t("secrets.usageHint")}</span>
          </p>
          <Button
            type="button"
            size="sm"
            disabled={busy}
            onClick={() => persist()}
          >
            {t("common.save")}
          </Button>
        </div>
      </SettingsGroup>
    </>
  );
}
