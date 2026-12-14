import { useEffect, useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { QRCodeSVG } from "qrcode.react";
import { toast } from "sonner";
import {
  Check,
  Copy,
  Laptop,
  LogOut,
  Monitor,
  Moon,
  QrCode,
  RefreshCw,
  Server,
  Smartphone,
  Sun,
  Terminal,
  Trash2,
} from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { copyTextToClipboard } from "@/lib/clipboard";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import {
  Empty,
  EmptyDescription,
  EmptyHeader,
  EmptyTitle,
} from "@/components/ui/empty";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import {
  SettingsChoiceRow,
  SettingsGroup,
  SettingsRow,
} from "@/features/settings/SettingsControls";
import {
  chatFontSizes,
  chatWidths,
  sendShortcuts,
  usePreferences,
} from "@/features/settings/Preferences";
import { isMac } from "@/features/settings/shortcuts";
import type { Device } from "@/api/hub.gen";
import type { Theme } from "@/hooks/useTheme";
import {
  changeLanguage,
  languages,
  useLanguagePreference,
} from "@/i18n";
import { deviceLink } from "./client";
import { deviceStatus, type Workspace } from "./HubApp";
import { HubDeviceIcon, LeverMark, roleLabel } from "./ui";
import {
  disableBrowserWebPush,
  enableBrowserWebPush,
  isWebPushSupported,
} from "./webPush";

export type DeviceFilterKind =
  | "all"
  | "online"
  | "offline"
  | "executors"
  | "controllers";

export type HubSettingsSection =
  | "all"
  | "general"
  | "notifications"
  | "sessions"
  | "account";

export function DevicesPanel({
  ws,
  devices,
  ownDevice,
  spaceName,
  filter = "all",
  search = "",
  pairOpen,
  onPairOpenChange,
}: {
  ws: Workspace;
  devices: Device[];
  ownDevice: string;
  spaceName: string;
  filter?: DeviceFilterKind;
  search?: string;
  pairOpen: boolean;
  onPairOpenChange: (open: boolean) => void;
}) {
  const { t, i18n } = useTranslation();
  const [role, setRole] = useState("workstation");
  const [ticket, setTicket] = useState<{
    code: string;
    expires: number;
    tlsPin?: string;
  }>();
  const [copiedKey, setCopiedKey] = useState("");
  const [editingId, setEditingId] = useState<string>();
  const [confirmRevokeId, setConfirmRevokeId] = useState<string>();
  const [nowSec, setNowSec] = useState(() => Math.floor(Date.now() / 1000));

  useEffect(() => {
    if (!pairOpen) return;
    setNowSec(Math.floor(Date.now() / 1000));
    const timer = setInterval(
      () => setNowSec(Math.floor(Date.now() / 1000)),
      1000,
    );
    return () => clearInterval(timer);
  }, [pairOpen]);

  const copy = async (
    text: string,
    key: string,
    message = t("hub.devices.copiedClipboard"),
  ) => {
    try {
      await copyTextToClipboard(text);
      setCopiedKey(key);
      toast.success(message);
      setTimeout(() => setCopiedKey(""), 1800);
    } catch {
      toast.error(t("hub.devices.copyFailed"));
    }
  };

  const generateTicket = (nextRole: string) => {
    void ws.act(async () =>
      setTicket(
        await ws.transport.request(ws.path + "/tickets", "POST", {
          role: nextRole,
        }),
      ),
    );
  };

  useEffect(() => {
    if (pairOpen && !ticket) {
      generateTicket(role);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [pairOpen]);

  const onlineCount = devices.filter((d) => d.online && !d.revoked).length;
  const nonRevokedCount = devices.filter((d) => !d.revoked).length;

  const visibleDevices = useMemo(() => {
    const q = search.trim().toLowerCase();
    return [...devices]
      .filter((d) => {
        if (filter === "online" && (d.revoked || !d.online)) return false;
        if (filter === "offline" && (d.revoked || d.online)) return false;
        if (filter === "executors" && (d.revoked || d.role === "controller"))
          return false;
        if (filter === "controllers" && (d.revoked || d.role !== "controller"))
          return false;
        if (
          q &&
          !d.name.toLowerCase().includes(q) &&
          !(d.platform || "").toLowerCase().includes(q) &&
          !d.id.toLowerCase().includes(q)
        ) {
          return false;
        }
        return true;
      })
      .sort((a, b) => {
        if (a.id === ownDevice) return -1;
        if (b.id === ownDevice) return 1;
        if (a.revoked !== b.revoked) return a.revoked ? 1 : -1;
        if (a.online !== b.online) return a.online ? -1 : 1;
        return a.name.localeCompare(b.name);
      });
  }, [devices, filter, search, ownDevice]);

  const link = ticket ? deviceLink(ws.origin, ticket.code, ticket.tlsPin) : "";
  const cliCommand = ticket
    ? `lever remote pair --hub ${ws.origin}${ticket.tlsPin ? ` --tls-pin ${ticket.tlsPin}` : ""} --code-stdin${role === "executor" ? " --no-control" : ""} --access admin --expose-all`
    : "";
  const ticketExpired = !!ticket && ticket.expires <= nowSec;

  const filterHeading: Record<DeviceFilterKind, string> = {
    all: t("hub.devices.title"),
    online: t("hub.devices.onlineTitle"),
    offline: t("hub.devices.offlineTitle"),
    executors: t("hub.devices.executorsTitle"),
    controllers: t("hub.devices.controllersTitle"),
  };
  const accessLabels: Record<string, string> = {
    chat: t("hub.device.access.chat"),
    workspace: t("hub.device.access.workspace"),
    admin: t("hub.device.access.admin"),
  };

  return (
    <div className="settings-scroll">
      <div className="settings-content">
        <section className="settings-category">
          {/* Header aligned with Desktop RemoteDevices.tsx */}
          <div className="hub-heading-clearance flex flex-wrap items-start justify-between gap-4">
            <div className="min-w-0 flex-1">
              <h1 className="text-[length:var(--page-title-size)] leading-[1.4] font-semibold tracking-[-0.025em]">
                {filterHeading[filter]}
              </h1>
              <p className="mt-1 text-[13px] text-muted-foreground">
                {t("hub.devices.summary", {
                  space: spaceName,
                  online: onlineCount,
                  total: nonRevokedCount,
                })}
              </p>
            </div>
            <Button
              type="button"
              size="sm"
              onClick={() => onPairOpenChange(true)}
            >
              <QrCode data-icon="inline-start" />
              {t("hub.devices.pairNew")}
            </Button>
          </div>

          {/* Pairing Dialog aligned with Desktop */}
          <Dialog open={pairOpen} onOpenChange={onPairOpenChange}>
              <DialogContent className="dialog-surface sm:max-w-lg">
                <DialogHeader>
                  <DialogTitle>{t("hub.devices.pairDialogTitle")}</DialogTitle>
                  <DialogDescription>
                    {t("hub.devices.pairDialogDescription")}
                  </DialogDescription>
                </DialogHeader>
                <div className="flex flex-col gap-4">
                  <ToggleGroup
                    type="single"
                    variant="outline"
                    spacing={0}
                    className="w-full"
                    value={role}
                    onValueChange={(v) => {
                      if (v) {
                        setRole(v);
                        setTicket(undefined);
                        generateTicket(v);
                      }
                    }}
                  >
                    <ToggleGroupItem value="controller" className="flex-1">
                      <Smartphone data-icon="inline-start" />
                      {t("hub.devices.rolePhoneController")}
                    </ToggleGroupItem>
                    <ToggleGroupItem value="workstation" className="flex-1">
                      <Laptop data-icon="inline-start" />
                      {t("hub.devices.roleDesktopWorkstation")}
                    </ToggleGroupItem>
                    <ToggleGroupItem value="executor" className="flex-1">
                      <Server data-icon="inline-start" />
                      {t("hub.devices.roleServerExecutor")}
                    </ToggleGroupItem>
                  </ToggleGroup>

                  {ticket ? (
                    <div className="flex flex-col items-center gap-4 sm:flex-row sm:items-start">
                      {role !== "executor" && (
                        <div
                          className={`shrink-0 rounded-xl border border-(--surface-border) bg-white p-3 ${
                            ticketExpired ? "opacity-40" : ""
                          }`}
                        >
                          <QRCodeSVG value={link} size={148} marginSize={1} />
                        </div>
                      )}
                      <div className="flex min-w-0 flex-1 flex-col gap-2.5">
                        <div className="flex flex-wrap items-center gap-2">
                          <span className="font-mono text-lg font-semibold tracking-wider tabular-nums">
                            {ticket.code}
                          </span>
                          <Badge
                            variant={ticketExpired ? "destructive" : "outline"}
                            className="tabular-nums"
                          >
                            {ticketExpired
                              ? t("hub.devices.ticketExpired")
                              : t("hub.devices.ticketExpiresAt", {
                                  time: new Date(
                                    ticket.expires * 1000,
                                  ).toLocaleTimeString(i18n.resolvedLanguage),
                                })}
                          </Badge>
                        </div>
                        {role === "executor" ? (
                          <pre className="overflow-x-auto rounded-lg border border-(--surface-border) bg-(--panel-background) p-2.5 font-mono text-xs leading-relaxed">
                            {cliCommand}
                          </pre>
                        ) : (
                          <p className="text-xs leading-relaxed text-muted-foreground">
                            {role === "controller"
                              ? t("hub.devices.controllerHint")
                              : t("hub.devices.workstationHint")}
                          </p>
                        )}
                        <div className="flex flex-wrap items-center gap-2">
                          <Button
                            type="button"
                            size="sm"
                            disabled={ticketExpired}
                            onClick={() =>
                              void copy(
                                role === "executor" ? cliCommand : link,
                                "ticket",
                                role === "executor"
                                  ? t("hub.devices.copiedCli")
                                  : t("hub.devices.copiedLink"),
                              )
                            }
                          >
                            {copiedKey === "ticket" ? (
                              <Check data-icon="inline-start" />
                            ) : role === "executor" ? (
                              <Terminal data-icon="inline-start" />
                            ) : (
                              <Copy data-icon="inline-start" />
                            )}
                            {copiedKey === "ticket"
                              ? t("hub.devices.copied")
                              : role === "executor"
                                ? t("hub.devices.copyCli")
                                : t("hub.devices.copyLink")}
                          </Button>
                          {role === "executor" && (
                            <Button
                              type="button"
                              size="sm"
                              variant="outline"
                              disabled={ticketExpired}
                              onClick={() =>
                                void copy(
                                  ticket.code,
                                  "ticket-code",
                                  t("hub.devices.copiedCode"),
                                )
                              }
                            >
                              {copiedKey === "ticket-code" ? (
                                <Check data-icon="inline-start" />
                              ) : (
                                <Copy data-icon="inline-start" />
                              )}
                              {copiedKey === "ticket-code"
                                ? t("hub.devices.copied")
                                : t("hub.devices.copyCode")}
                            </Button>
                          )}
                          <Button
                            type="button"
                            size="sm"
                            variant="outline"
                            onClick={() => generateTicket(role)}
                          >
                            <RefreshCw data-icon="inline-start" />
                            {t("hub.devices.refresh")}
                          </Button>
                        </div>
                      </div>
                    </div>
                  ) : (
                    <div className="flex items-center justify-between gap-2 py-2 text-xs text-muted-foreground">
                      <span>{t("hub.devices.generatingTicket")}</span>
                      <Button
                        type="button"
                        size="sm"
                        variant="outline"
                        onClick={() => generateTicket(role)}
                      >
                        {t("hub.devices.generateTicket")}
                      </Button>
                    </div>
                  )}
                </div>
              </DialogContent>
            </Dialog>

          {/* Current Device ID */}
          {ownDevice && (
            <SettingsGroup title={t("hub.devices.thisDeviceGroup")}>
              <SettingsRow
                title={t("hub.devices.thisDeviceId")}
                description={t("hub.devices.thisDeviceIdDescription")}
              >
                <div className="flex items-center gap-2">
                  <code className="max-w-48 truncate rounded-md bg-muted px-2 py-1 font-mono text-xs text-muted-foreground">
                    {ownDevice}
                  </code>
                  <Button
                    type="button"
                    size="icon-sm"
                    variant="outline"
                    aria-label={t("hub.devices.copyDeviceId")}
                    title={t("hub.devices.copyDeviceId")}
                    onClick={() =>
                      void copy(
                        ownDevice,
                        "own",
                        t("hub.devices.copiedDeviceId"),
                      )
                    }
                  >
                    {copiedKey === "own" ? <Check /> : <Copy />}
                  </Button>
                </div>
              </SettingsRow>
            </SettingsGroup>
          )}

          {/* Paired Devices List */}
          <section className="settings-section">
            <h3>
              {t("hub.devices.pairedHeading", { count: visibleDevices.length })}
            </h3>
            {visibleDevices.length === 0 ? (
              <Empty className="panel-surface py-10">
                <EmptyHeader>
                  <EmptyTitle>
                    {devices.length === 0
                      ? t("hub.devices.emptyTitle")
                      : t("hub.devices.emptyFilteredTitle")}
                  </EmptyTitle>
                  <EmptyDescription>
                    {devices.length === 0
                      ? t("hub.devices.emptyDescription")
                      : t("hub.devices.emptyFilteredDescription")}
                  </EmptyDescription>
                </EmptyHeader>
                {devices.length === 0 && (
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    onClick={() => onPairOpenChange(true)}
                  >
                    <QrCode data-icon="inline-start" />
                    {t("hub.devices.pairNew")}
                  </Button>
                )}
              </Empty>
            ) : (
              <div className="panel-surface divide-y divide-(--surface-border) overflow-hidden">
                {visibleDevices.map((d) => {
                  const isSelf = d.id === ownDevice;
                  const isEditing = editingId === d.id;
                  return (
                    <div
                      key={d.id}
                      className="flex flex-col gap-3 px-5 py-3.5"
                    >
                      <div className="flex items-center justify-between gap-4">
                        <div className="flex min-w-0 flex-1 items-center gap-3">
                          <span className="flex size-8 shrink-0 items-center justify-center rounded-lg border border-(--surface-border) bg-background text-muted-foreground">
                            <HubDeviceIcon
                              platform={d.platform}
                              role={d.role}
                              className="size-4"
                            />
                          </span>
                          <div className="min-w-0 flex-1">
                            <div className="flex flex-wrap items-center gap-1.5">
                              <span className="truncate text-[14px] font-medium">
                                {d.name}
                              </span>
                              {isSelf && (
                                <Badge variant="secondary">
                                  {t("hub.devices.thisDeviceBadge")}
                                </Badge>
                              )}
                              <Badge
                                variant={
                                  d.revoked
                                    ? "destructive"
                                    : d.online && !d.draining
                                      ? "secondary"
                                      : "outline"
                                }
                              >
                                {d.online && !d.revoked && !d.draining && (
                                  <span className="size-1.5 rounded-full bg-emerald-500" />
                                )}
                                {deviceStatus(d)}
                              </Badge>
                              {d.node?.accessLevel &&
                                d.node.accessLevel !== "none" &&
                                d.role !== "controller" && (
                                  <Badge variant="outline">
                                    {accessLabels[d.node.accessLevel] ??
                                      d.node.accessLevel}
                                  </Badge>
                                )}
                              {d.node?.requireApproval && (
                                <Badge variant="outline">
                                  {t("hub.devices.requireApprovalBadge")}
                                </Badge>
                              )}
                            </div>
                            <div className="mt-0.5 text-xs text-muted-foreground">
                              {[
                                roleLabel(d.role),
                                d.platform || "unknown",
                                d.node?.leverVersion,
                              ]
                                .filter(Boolean)
                                .join(" · ")}
                            </div>
                          </div>
                        </div>

                        {!d.revoked && (
                          <Button
                            type="button"
                            size="sm"
                            variant="ghost"
                            onClick={() => {
                              setEditingId(isEditing ? undefined : d.id);
                              setConfirmRevokeId(undefined);
                            }}
                          >
                            {isEditing
                              ? t("hub.devices.collapse")
                              : t("hub.devices.manage")}
                          </Button>
                        )}
                      </div>

                      {isEditing && !d.revoked && (
                        <div className="flex flex-col gap-3 rounded-xl border border-(--surface-border) bg-background p-3.5">
                          <form
                            className="flex items-center gap-2"
                            onSubmit={(e) => {
                              e.preventDefault();
                              const name = new FormData(e.currentTarget).get(
                                "name",
                              );
                              void ws.act(async () => {
                                await ws.transport.request(
                                  ws.path + "/devices/" + d.id,
                                  "PATCH",
                                  { name },
                                );
                                setEditingId(undefined);
                                toast.success(t("hub.devices.renamed"));
                              });
                            }}
                          >
                            <Input
                              key={d.name}
                              aria-label={t("hub.devices.nameAria")}
                              name="name"
                              defaultValue={d.name}
                              className="flex-1"
                            />
                            <Button type="submit" size="sm" variant="outline">
                              {t("hub.devices.rename")}
                            </Button>
                          </form>

                          <div className="flex flex-wrap items-center justify-between gap-3">
                            {d.role !== "controller" ? (
                              <label className="flex cursor-pointer items-center gap-2 text-xs font-medium">
                                <Switch
                                  checked={d.draining}
                                  onCheckedChange={(draining) =>
                                    void ws.act(async () => {
                                      await ws.transport.request(
                                        ws.path + "/devices/" + d.id,
                                        "PATCH",
                                        { draining },
                                      );
                                    })
                                  }
                                />
                                <span>{t("hub.device.status.draining")}</span>
                              </label>
                            ) : (
                              <span />
                            )}
                            {!isSelf &&
                              (confirmRevokeId === d.id ? (
                                <div className="flex items-center gap-2">
                                  <Button
                                    type="button"
                                    size="sm"
                                    variant="ghost"
                                    onClick={() =>
                                      setConfirmRevokeId(undefined)
                                    }
                                  >
                                    {t("hub.devices.cancel")}
                                  </Button>
                                  <Button
                                    type="button"
                                    size="sm"
                                    variant="destructive"
                                    onClick={() =>
                                      void ws.act(async () => {
                                        await ws.transport.request(
                                          ws.path + "/devices/" + d.id,
                                          "DELETE",
                                        );
                                        setConfirmRevokeId(undefined);
                                        setEditingId(undefined);
                                        toast.success(t("hub.devices.revoked"));
                                      })
                                    }
                                  >
                                    {t("hub.devices.confirmRevoke")}
                                  </Button>
                                </div>
                              ) : (
                                <Button
                                  type="button"
                                  size="sm"
                                  variant="destructive"
                                  onClick={() => setConfirmRevokeId(d.id)}
                                >
                                  <Trash2 data-icon="inline-start" />
                                  {t("hub.devices.revoke")}
                                </Button>
                              ))}
                          </div>
                        </div>
                      )}
                    </div>
                  );
                })}
              </div>
            )}
          </section>
        </section>
      </div>
    </div>
  );
}

export function ProfilePanel({
  ws,
  logout,
  browser,
  ownDevice,
  spaceName,
  theme,
  onThemeChange,
  section = "all",
}: {
  ws: Workspace;
  logout: () => void;
  browser: boolean;
  ownDevice: string;
  spaceName: string;
  theme: Theme;
  onThemeChange: (next: Theme) => void;
  section?: HubSettingsSection;
}) {
  const { t, i18n } = useTranslation();
  const languagePreference = useLanguagePreference();
  const { preferences, updatePreferences } = usePreferences();
  const sessions = useQuery({
    queryKey: [ws.key, "sessions"],
    enabled: browser,
    queryFn: () =>
      ws.transport.request<
        { id: string; agent: string; current: boolean; expires: number }[]
      >("/api/sessions"),
  });
  const webPush = useQuery({
    queryKey: [ws.key, "web-push"],
    enabled: browser,
    queryFn: () =>
      ws.transport.request<{
        enabled: boolean;
        notifyRequests: boolean;
        notifyAlerts?: boolean;
        notifyResults: boolean;
        notifyFailures: boolean;
      }>("/api/push/web"),
  });
  const webPushSupported = isWebPushSupported();

  const widthLabels: Record<(typeof chatWidths)[number], string> = {
    comfortable: t("hub.settings.width.comfortable"),
    wide: t("hub.settings.width.wide"),
    full: t("hub.settings.width.full"),
  };

  const showGeneral = section === "all" || section === "general";
  const showNotifications =
    (section === "all" || section === "notifications") && browser;
  const showSessions = (section === "all" || section === "sessions") && browser;
  const showAccount = section === "all" || section === "account";

  return (
    <div className="settings-scroll">
      <div className="settings-content">
        {showGeneral && (
          <section className="settings-category">
            <h2 className="hub-heading-clearance">
              {t("hub.settings.general")}
            </h2>
            <SettingsGroup title={t("hub.settings.interface")}>
              <SettingsRow
                title={t("hub.settings.theme")}
                description={t("hub.settings.themeDescription")}
              >
                <ToggleGroup
                  type="single"
                  variant="outline"
                  spacing={0}
                  value={theme}
                  aria-label={t("hub.settings.theme")}
                  onValueChange={(v) => {
                    if (v === "system" || v === "light" || v === "dark") {
                      onThemeChange(v);
                    }
                  }}
                >
                  <ToggleGroupItem value="system">
                    <Monitor data-icon="inline-start" />
                    {t("settings.system")}
                  </ToggleGroupItem>
                  <ToggleGroupItem value="light">
                    <Sun data-icon="inline-start" />
                    {t("settings.light")}
                  </ToggleGroupItem>
                  <ToggleGroupItem value="dark">
                    <Moon data-icon="inline-start" />
                    {t("settings.dark")}
                  </ToggleGroupItem>
                </ToggleGroup>
              </SettingsRow>
              <SettingsChoiceRow
                title={t("hub.settings.language")}
                description={t("hub.settings.languageDescription")}
                value={languagePreference}
                onChange={(value) => {
                  void changeLanguage(value);
                }}
                options={[
                  { value: "system", label: t("settings.system") },
                  ...languages,
                ]}
              />
            </SettingsGroup>

            <SettingsGroup title={t("hub.settings.reading")}>
              <SettingsChoiceRow
                title={t("hub.settings.sendShortcut")}
                description={t("hub.settings.sendShortcutDescription")}
                value={preferences.sendShortcut}
                onChange={(value) => {
                  const next = sendShortcuts.find((o) => o === value);
                  if (next) updatePreferences({ sendShortcut: next });
                }}
                options={sendShortcuts.map((value) => ({
                  value,
                  label:
                    value === "enter"
                      ? "Enter"
                      : `${isMac ? "⌘" : "Ctrl"} + Enter`,
                }))}
              />
              <SettingsChoiceRow
                title={t("hub.settings.chatFontSize")}
                description={t("hub.settings.chatFontSizeDescription")}
                value={String(preferences.chatFontSize)}
                onChange={(value) => {
                  const next = chatFontSizes.find((s) => String(s) === value);
                  if (next) updatePreferences({ chatFontSize: next });
                }}
                options={chatFontSizes.map((value) => ({
                  value: String(value),
                  label:
                    value === 14
                      ? t("hub.settings.defaultFontSize", { size: value })
                      : `${value} px`,
                }))}
              />
              <SettingsChoiceRow
                title={t("hub.settings.chatWidth")}
                description={t("hub.settings.chatWidthDescription")}
                value={preferences.chatWidth}
                onChange={(value) => {
                  const next = chatWidths.find((w) => w === value);
                  if (next) updatePreferences({ chatWidth: next });
                }}
                options={chatWidths.map((value) => ({
                  value,
                  label: widthLabels[value],
                }))}
              />
            </SettingsGroup>
          </section>
        )}

        {showNotifications && (
          <section className="settings-category">
            <h2 className="hub-heading-clearance">
              {t("hub.settings.notifications")}
            </h2>
            {browser && (
              <SettingsGroup title={t("hub.settings.webPushGroup")}>
                <SettingsRow
                  id="hub-web-push-switch"
                  title={t("hub.settings.webPushTitle")}
                  description={
                    !webPushSupported
                      ? t("hub.settings.webPushUnsupported")
                      : t("hub.settings.webPushDescription")
                  }
                >
                  <div className="flex items-center gap-2">
                    {webPush.data?.enabled && (
                      <Button
                        type="button"
                        size="sm"
                        variant="outline"
                        onClick={() =>
                          void ws.act(async () => {
                            await ws.transport.request(
                              "/api/push/web/test",
                              "POST",
                            );
                            toast.success(t("hub.settings.webPushTestSent"));
                          })
                        }
                      >
                        {t("hub.settings.webPushSendTest")}
                      </Button>
                    )}
                    <Switch
                      id="hub-web-push-switch"
                      aria-label={t("hub.settings.webPushGroup")}
                      checked={webPush.data?.enabled ?? false}
                      disabled={!webPushSupported || webPush.isLoading}
                      onCheckedChange={(enabled) =>
                        void ws.act(async () => {
                          if (enabled) {
                            await enableBrowserWebPush(
                              ws.transport.request.bind(ws.transport),
                            );
                            toast.success(t("hub.settings.webPushEnabled"));
                          } else {
                            await disableBrowserWebPush(
                              ws.transport.request.bind(ws.transport),
                            );
                            toast.success(t("hub.settings.webPushDisabled"));
                          }
                          await webPush.refetch();
                        })
                      }
                    />
                  </div>
                </SettingsRow>
                {webPush.error && (
                  <p role="alert" className="py-2 text-xs text-destructive">
                    {String(webPush.error)}
                  </p>
                )}
              </SettingsGroup>
            )}
          </section>
        )}

        {showSessions && (
          <section className="settings-category">
            <h2 className="hub-heading-clearance">
              {t("hub.settings.sessions")}
            </h2>
            <SettingsGroup title={t("hub.settings.sessionsGroup")}>
              {(sessions.data?.length ?? 0) === 0 ? (
                <div className="py-6 text-center text-xs text-muted-foreground">
                  {t("hub.settings.sessionsEmpty")}
                </div>
              ) : (
                sessions.data!.map((s) => (
                  <SettingsRow
                    key={s.id}
                    title={
                      <span className="flex items-center gap-2">
                        <span className="truncate">
                          {s.current
                            ? t("hub.settings.currentBrowser")
                            : s.agent}
                        </span>
                        {s.current && (
                          <Badge variant="secondary">
                            {t("hub.settings.currentBadge")}
                          </Badge>
                        )}
                      </span>
                    }
                    description={t("hub.settings.expiresAt", {
                      date: new Date(s.expires * 1000).toLocaleDateString(
                        i18n.resolvedLanguage,
                      ),
                    })}
                  >
                    {!s.current && (
                      <Button
                        type="button"
                        size="sm"
                        variant="outline"
                        onClick={() =>
                          void ws.act(async () => {
                            await ws.transport.request(
                              "/api/sessions/" + s.id,
                              "DELETE",
                            );
                            toast.success(t("hub.settings.sessionRevoked"));
                          })
                        }
                      >
                        {t("hub.settings.revokeSession")}
                      </Button>
                    )}
                  </SettingsRow>
                ))
              )}
            </SettingsGroup>
          </section>
        )}

        {showAccount && (
          <section className="settings-category">
            <h2 className="hub-heading-clearance">
              {t("hub.settings.account")}
            </h2>
            <SettingsGroup title={t("hub.settings.currentConnection")}>
              <SettingsRow
                title={
                  <span className="flex items-center gap-3">
                    <LeverMark size={36} />
                    <span className="min-w-0">
                      <span className="block truncate font-semibold">
                        {spaceName}
                      </span>
                      <span className="block truncate text-xs font-normal text-muted-foreground">
                        {ws.origin || t("hub.settings.lanDirect")}
                      </span>
                    </span>
                  </span>
                }
              >
                {ownDevice ? (
                  <code className="rounded-md bg-muted px-2 py-1 font-mono text-xs text-muted-foreground">
                    {ownDevice.slice(0, 12)}…
                  </code>
                ) : (
                  <Badge variant="outline">Hub Web</Badge>
                )}
              </SettingsRow>

              {ws.transport.kind !== "host" && (
                <SettingsRow
                  title={
                    browser
                      ? t("hub.settings.signOut")
                      : t("hub.settings.unpairPhone")
                  }
                  description={
                    browser
                      ? t("hub.settings.signOutDescription")
                      : t("hub.settings.unpairPhoneDescription")
                  }
                >
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    className="text-destructive hover:text-destructive"
                    onClick={logout}
                  >
                    <LogOut data-icon="inline-start" />
                    {browser
                      ? t("hub.settings.signOut")
                      : t("hub.settings.unpairPhone")}
                  </Button>
                </SettingsRow>
              )}
            </SettingsGroup>
          </section>
        )}
      </div>
    </div>
  );
}
