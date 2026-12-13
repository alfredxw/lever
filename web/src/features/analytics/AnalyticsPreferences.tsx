import { useEffect, useId } from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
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
import { Switch } from "@/components/ui/switch";
import {
  SettingsGroup,
  SettingsRow,
} from "@/features/settings/SettingsControls";
import {
  ANALYTICS_QUERY_KEY,
  fetchAnalyticsPreferences,
  trackAppOpened,
  useAnalyticsPreferences,
  useSaveAnalyticsPreferences,
} from "./api";
import { localQueryClient } from "@/api/client";
import { useHost } from "@/api/hostContext";

export const analyticsSearchFields = [
  "privacy",
  "analyticsEnabled",
  "analyticsDescription",
  "analyticsPrivacyNote",
] as const;

export function AnalyticsNoticeDialog({ blocked }: { blocked: boolean }) {
  const { t } = useTranslation();
  const host = useHost();
  const titleId = useId();
  const descriptionId = useId();
  const query = useAnalyticsPreferences(!host.isRemote);
  const save = useSaveAnalyticsPreferences();
  const prefs = query.data;

  useEffect(() => {
    if (prefs?.available && prefs.enabled && prefs.noticeSeen) {
      trackAppOpened();
    }
  }, [prefs?.available, prefs?.enabled, prefs?.noticeSeen]);

  function commit(enabled: boolean) {
    if (save.isPending) return;
    save.mutate(enabled, {
      onError: () => {
        toast.error(t("settings.analyticsSaveFailed"));
        void fetchAnalyticsPreferences()
          .then((current) =>
            localQueryClient.setQueryData(ANALYTICS_QUERY_KEY, current),
          )
          .catch(() => {});
      },
    });
  }

  const open = !blocked && Boolean(prefs?.available && !prefs.noticeSeen);

  return (
    <Dialog open={open}>
      <DialogContent
        className="sm:max-w-lg"
        showCloseButton={false}
        aria-labelledby={titleId}
        aria-describedby={descriptionId}
        onEscapeKeyDown={(event) => event.preventDefault()}
        onPointerDownOutside={(event) => event.preventDefault()}
      >
        <DialogHeader>
          <DialogTitle id={titleId}>{t("analyticsNotice.title")}</DialogTitle>
          <DialogDescription id={descriptionId}>
            {t("analyticsNotice.description")}
          </DialogDescription>
        </DialogHeader>
        <p className="text-xs leading-relaxed text-muted-foreground">
          {t("settings.analyticsPrivacyNote")}
        </p>
        {save.error && (
          <ErrorNotice error={t("settings.analyticsSaveFailed")} />
        )}
        <DialogFooter>
          <Button
            type="button"
            variant="outline"
            disabled={save.isPending}
            onClick={() => commit(false)}
          >
            {t("analyticsNotice.disable")}
          </Button>
          <Button
            type="button"
            autoFocus
            disabled={save.isPending}
            onClick={() => commit(true)}
          >
            {t("analyticsNotice.acknowledge")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export function AnalyticsSettings({ visible }: { visible: boolean }) {
  const { t } = useTranslation();
  const host = useHost();
  const switchId = "settings-analytics-enabled";
  const query = useAnalyticsPreferences(visible && !host.isRemote);
  const save = useSaveAnalyticsPreferences();
  const prefs = query.data;

  if (host.isRemote) return null;

  const available = prefs?.available === true;
  const checked = available && prefs?.enabled === true;

  function handleChange(enabled: boolean) {
    if (save.isPending || !available) return;
    save.mutate(enabled, {
      onError: () => {
        toast.error(t("settings.analyticsSaveFailed"));
        void fetchAnalyticsPreferences()
          .then((current) =>
            localQueryClient.setQueryData(ANALYTICS_QUERY_KEY, current),
          )
          .catch(() => {});
      },
    });
  }

  const description = (
    <span className="flex flex-col gap-1">
      <span>{t("settings.analyticsDescription")}</span>
      <span>{t("settings.analyticsPrivacyNote")}</span>
      {prefs && !available && (
        <span>{t("settings.analyticsDevelopmentDisabled")}</span>
      )}
    </span>
  );

  return (
    <SettingsGroup title={t("settings.privacy")}>
      <SettingsRow
        id={switchId}
        title={t("settings.analyticsEnabled")}
        description={description}
      >
        <Switch
          id={switchId}
          aria-label={t("settings.analyticsEnabled")}
          checked={checked}
          disabled={!prefs || save.isPending || !available}
          onCheckedChange={handleChange}
        />
      </SettingsRow>
      {save.error && <ErrorNotice error={t("settings.analyticsSaveFailed")} />}
    </SettingsGroup>
  );
}
