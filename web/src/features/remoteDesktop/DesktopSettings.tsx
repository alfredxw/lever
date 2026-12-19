import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { CircleAlert, CircleCheck, ExternalLink } from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { localApi } from "@/api/client";
import { Dialogs, desktopRuntime, isDesktopApp } from "@/api/desktop";
import { Button } from "@/components/ui/button";
import { Switch } from "@/components/ui/switch";
import { openMacPrivacySettings } from "@/features/plugins/mcpQuery";
import {
  SettingsChoiceRow,
  SettingsGroup,
  SettingsRow,
} from "@/features/settings/SettingsControls";
import type { DesktopStatus } from "./session";
import { desktopSetup, type DesktopAccess } from "./setup";

export function DesktopSettings({
  visible,
  onPair,
  ...access
}: DesktopAccess & { visible: boolean; onPair: () => void }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const queryKey = ["remote-desktop", "local"];
  const query = useQuery({
    queryKey,
    queryFn: ({ signal }) =>
      localApi<DesktopStatus>("/remote-desktop", undefined, undefined, signal),
    enabled: visible,
    refetchOnWindowFocus: "always",
    refetchInterval: visible ? 5000 : false,
    retry: false,
  });
  const data = query.data;
  const bundle = useQuery({
    queryKey: ["desktop", "macAppBundlePath"],
    queryFn: Dialogs.macAppBundlePath,
    enabled:
      visible &&
      desktopRuntime().platform === "darwin" &&
      data?.online === true &&
      (!data.capture || !data.input),
    staleTime: Infinity,
    retry: false,
  });
  const app =
    bundle.data
      ?.split("/")
      .pop()
      ?.replace(/\.app$/, "") || "Lever";
  const save = useMutation({
    mutationFn: (next: Partial<DesktopStatus>) => {
      const mode = next.mode ?? data!.mode;
      return localApi<DesktopStatus>(
        "/remote-desktop",
        {
          mode,
          system: mode === "control" && (next.system ?? data!.system),
          allowPrivacy: mode === "control" && (next.allowPrivacy ?? data!.allowPrivacy ?? false),
          lockOnDisconnect:
            mode === "control" &&
            (next.lockOnDisconnect ?? data!.lockOnDisconnect),
          audio: mode !== "off" && (next.audio ?? data!.audio),
        },
        "PUT",
      );
    },
    onMutate: () => qc.cancelQueries({ queryKey }),
    onSuccess: (status) => qc.setQueryData(queryKey, status),
    onError: () => toast.error(t("desktop.saveError")),
  });
  const stop = useMutation({
    mutationFn: () => localApi("/remote-desktop/stop", {}),
    onSuccess: () => qc.invalidateQueries({ queryKey }),
    onError: () => toast.error(t("desktop.saveError")),
  });
  const open = useMutation({
    mutationFn: async (
      pane: "sharing" | "screenRecording" | "accessibility",
    ) => {
      if (pane === "sharing") await Dialogs.openSharingSettings();
      else await openMacPrivacySettings(pane);
    },
    onError: () => toast.error(t("desktop.openFailed")),
  });
  if (data && !["darwin", "windows"].includes(data.os)) return null;
  if (query.isError)
    return (
      <SettingsGroup title={t("workspace.desktop")}>
        <SettingsRow title={t("desktop.statusError")}>
          <Button
            variant="outline"
            size="sm"
            disabled={query.isFetching}
            onClick={() => void query.refetch()}
          >
            {t("common.retry")}
          </Button>
        </SettingsRow>
      </SettingsGroup>
    );
  if (!data) return null;

  const mac = data.os === "darwin";
  const { desktop, login, lockWarning } = desktopSetup(data, access);
  const ready = desktop === "control" || desktop === "view";
  const details = {
    off: "",
    busy: data.device,
    offline: t("desktop.offline"),
    admin: t("desktop.setAdmin"),
    pair: t("desktop.pairDevice"),
    display: t("desktop.displayError"),
    channel: t("desktop.checkChannels"),
    unknown: t("desktop.checkPairing"),
    locked: t("desktop.localLocked"),
    capture: mac
      ? t("desktop.allowCapture", { app })
      : t("desktop.captureFailed"),
    input: mac ? t("desktop.allowInput", { app }) : t("desktop.inputError"),
    readOnly: t("desktop.readOnly"),
    control: t("desktop.tryControl"),
    view: t("desktop.tryView"),
  };
  function openSettings(pane: "sharing" | "screenRecording" | "accessibility") {
    if (pane === "sharing" && !isDesktopApp()) return null;
    return (
      <Button
        variant="outline"
        size="sm"
        disabled={open.isPending}
        onClick={() => open.mutate(pane)}
      >
        {t(
          pane === "sharing" && mac
            ? "desktop.openSharing"
            : "desktop.openSettings",
        )}
        <ExternalLink />
      </Button>
    );
  }
  function statusTitle(title: string, ok: boolean) {
    const Icon = ok ? CircleCheck : CircleAlert;
    return (
      <span className="inline-flex items-center gap-2" role="status">
        <Icon
          aria-hidden
          className={
            ok
              ? "size-4 text-[var(--status-positive)]"
              : "size-4 text-[var(--status-attention)]"
          }
        />
        {title}
      </span>
    );
  }
  return (
    <SettingsGroup title={t("workspace.desktop")}>
      <SettingsChoiceRow
        title={t("desktop.shareMode")}
        value={data.mode}
        description={t("desktop.policy")}
        disabled={save.isPending}
        onChange={(mode) =>
          save.mutate({ mode: mode as DesktopStatus["mode"] })
        }
        options={[
          { value: "off", label: t("desktop.off") },
          { value: "view", label: t("desktop.viewOnly") },
          { value: "control", label: t("desktop.control") },
        ]}
      />
      {data.busy ? (
        <SettingsRow title={t("desktop.connected")} description={data.device}>
          <Button
            variant="outline"
            size="sm"
            disabled={stop.isPending}
            onClick={() => stop.mutate()}
          >
            {t("desktop.disconnect")}
          </Button>
        </SettingsRow>
      ) : (
        desktop !== "off" && (
          <SettingsRow
            title={statusTitle(
              t(
                ready
                  ? "desktop.localReady"
                  : desktop === "input" || desktop === "readOnly"
                    ? "desktop.onlyView"
                    : "desktop.needsSetup",
              ),
              ready,
            )}
            description={details[desktop]}
          >
            {desktop === "pair" && (
              <Button size="sm" onClick={onPair}>
                {t("desktop.pair")}
              </Button>
            )}
            {(desktop === "admin" ||
              desktop === "readOnly" ||
              desktop === "channel") && (
              <Button
                variant="outline"
                size="sm"
                onClick={() =>
                  document
                    .getElementById(
                      desktop === "channel"
                        ? "remote-channels-heading"
                        : "remote-permissions-heading",
                    )
                    ?.scrollIntoView({ block: "start" })
                }
              >
                {t(
                  desktop === "channel"
                    ? "desktop.channelsLink"
                    : "desktop.permissionsLink",
                )}
              </Button>
            )}
            {mac &&
              (desktop === "capture" || desktop === "input") &&
              openSettings(
                desktop === "capture" ? "screenRecording" : "accessibility",
              )}
          </SettingsRow>
        )
      )}
      {data.mode === "control" && (
        <>
          {(data.privacySupported || data.allowPrivacy) && (
            <SettingsRow
              title={t("desktop.allowPrivacy")}
              description={t(mac ? "desktop.allowPrivacyDetail" : "desktop.allowPrivacyWindows")}
            >
              <Switch
                checked={!!data.allowPrivacy}
                disabled={save.isPending}
                aria-label={t("desktop.allowPrivacy")}
                onCheckedChange={(allowPrivacy) => save.mutate({ allowPrivacy })}
              />
            </SettingsRow>
          )}
          <SettingsRow
            title={t("desktop.system")}
            description={t(
              data.system && access.readOnly
                ? "desktop.loginPaused"
                : "desktop.optionalLogin",
            )}
          >
            <Switch
              checked={data.system}
              disabled={save.isPending}
              aria-label={t("desktop.system")}
              onCheckedChange={(system) => save.mutate({ system })}
            />
          </SettingsRow>
          {login !== "off" && (
            <SettingsRow
              title={statusTitle(
                t(
                  login === "detected"
                    ? "desktop.serviceReady"
                    : "desktop.loginUnavailable",
                ),
                login === "detected",
              )}
              description={t(
                login === "detected"
                  ? "desktop.tryLogin"
                  : mac
                    ? "desktop.macSetup"
                    : "desktop.winSetup",
              )}
            >
              {login === "missing" && openSettings("sharing")}
            </SettingsRow>
          )}
          <SettingsRow
            title={t("desktop.autoLock")}
            description={
              <>
                {t("desktop.autoLockDetail")}
                {lockWarning && (
                  <strong className="block text-foreground">
                    {t("desktop.lockWarning")}
                  </strong>
                )}
              </>
            }
          >
            <Switch
              checked={data.lockOnDisconnect}
              disabled={save.isPending}
              aria-label={t("desktop.autoLock")}
              onCheckedChange={(lockOnDisconnect) =>
                save.mutate({ lockOnDisconnect })
              }
            />
          </SettingsRow>
        </>
      )}
      {data.mode !== "off" && !mac && (
        <SettingsRow
          title={t("desktop.audio")}
          description={t("desktop.soundDetail")}
        >
          <Switch
            checked={data.audio}
            aria-label={t("desktop.audio")}
            disabled={save.isPending}
            onCheckedChange={(audio) => save.mutate({ audio })}
          />
        </SettingsRow>
      )}
    </SettingsGroup>
  );
}
