import { useEffect, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import {
  Globe,
  Laptop,
  Loader2,
  Lock,
  ShieldAlert,
  ShieldCheck,
  Smartphone,
} from "lucide-react";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import {
  isWebCloudPlatform,
  summarizePendingDeviceNames,
  type CloudDeviceView,
} from "./cloudStatusModel";

function DevicePlatformIcon({
  platform,
  className = "size-[18px]",
}: {
  platform?: string;
  className?: string;
}) {
  const p = (platform ?? "").trim().toLowerCase();
  if (p === "web" || p === "web_ephemeral") {
    return <Globe className={className} aria-hidden="true" />;
  }
  if (p === "ios" || p === "android") {
    return <Smartphone className={className} aria-hidden="true" />;
  }
  return <Laptop className={className} aria-hidden="true" />;
}

function deviceKindLabel(
  platform: string | undefined,
  t: ReturnType<typeof useTranslation>["t"],
): string {
  const p = (platform ?? "").trim().toLowerCase();
  if (p === "web" || p === "web_ephemeral") return t("deviceEndorse.kindWeb");
  if (p === "ios") return t("deviceEndorse.kindIOS");
  if (p === "android") return t("deviceEndorse.kindAndroid");
  return t("deviceEndorse.kindDesktop");
}

function formatRequestTime(
  createdAt: string | undefined,
  locale: string,
  justNowLabel: string,
): string {
  if (!createdAt) return justNowLabel;
  const ms = Date.parse(createdAt);
  if (!Number.isFinite(ms)) return justNowLabel;
  const diffSec = Math.max(0, Math.floor((Date.now() - ms) / 1000));
  if (diffSec < 90) return justNowLabel;
  try {
    return new Intl.DateTimeFormat(locale, {
      month: "short",
      day: "numeric",
      hour: "2-digit",
      minute: "2-digit",
    }).format(new Date(ms));
  } catch {
    return justNowLabel;
  }
}

export function DeviceEndorsementStrip({
  devices,
  onReview,
  onLater,
}: {
  devices: readonly CloudDeviceView[];
  onReview: () => void;
  onLater: () => void;
}) {
  const { t, i18n } = useTranslation();
  if (!devices.length) return null;

  const first = devices[0];
  const isMulti = devices.length > 1;
  const separator = i18n.language.toLowerCase().startsWith("zh") ? "、" : ", ";
  const summary = isMulti
    ? summarizePendingDeviceNames(devices, separator)
    : first.name;
  const timeText = formatRequestTime(
    first.createdAt,
    i18n.language,
    t("deviceEndorse.justNow"),
  );

  return (
    <div
      className="trust-top-strip"
      role="region"
      aria-label={t("deviceEndorse.stripRegion")}
    >
      <div className="trust-top-left">
        <span className="trust-pulse-wrap" aria-hidden="true">
          <ShieldAlert className="size-[13.5px]" />
        </span>
        <div className="trust-top-copy">
          <span className="trust-top-headline">
            {isMulti
              ? t("deviceEndorse.stripMultiTitle", { count: devices.length })
              : t("deviceEndorse.stripSingleTitle")}
          </span>
          <span className="trust-top-meta">
            {summary} · {timeText}
          </span>
          {!isMulti && first.safetyCode && (
            <span
              className="trust-code-pill"
              title={t("deviceEndorse.safetyCodeTooltip")}
            >
              {first.safetyCode}
            </span>
          )}
        </div>
      </div>
      <div className="trust-top-actions">
        <Button
          type="button"
          variant="ghost"
          size="xs"
          onClick={onLater}
          className="h-[26px] px-2.5 text-[12px]"
        >
          {t("deviceEndorse.later")}
        </Button>
        <Button
          type="button"
          size="xs"
          onClick={onReview}
          className="h-[26px] px-2.5 text-[12px]"
        >
          {isMulti
            ? t("deviceEndorse.stripActionMulti", { count: devices.length })
            : t("deviceEndorse.stripActionSingle")}
        </Button>
      </div>
    </div>
  );
}

export function DeviceEndorsementRailPill({
  count,
  onClick,
}: {
  count: number;
  onClick: () => void;
}) {
  const { t } = useTranslation();
  if (count <= 0) return null;
  const aria = t("deviceEndorse.railAria", { count });
  return (
    <button
      type="button"
      className="navigation-pending-endorse-pill"
      aria-label={aria}
      title={aria}
      onClick={onClick}
    >
      <ShieldAlert className="size-[15px] shrink-0" aria-hidden="true" />
      <span className="navigation-pending-endorse-label">
        {t("deviceEndorse.railLabel")}
      </span>
      <span className="navigation-pending-endorse-count tabular-nums">
        {count}
      </span>
    </button>
  );
}

export function DeviceEndorsementDialog({
  open,
  devices,
  selectedDevice,
  currentDeviceName,
  accountEmail,
  endorsing,
  rejecting,
  onSelectDevice,
  onOpenChange,
  onLater,
  onApprove,
  onReject,
}: {
  open: boolean;
  devices: readonly CloudDeviceView[];
  selectedDevice: CloudDeviceView | null;
  currentDeviceName: string;
  accountEmail?: string;
  endorsing: boolean;
  rejecting: boolean;
  onSelectDevice: (deviceId: string) => void;
  onOpenChange: (open: boolean) => void;
  onLater: () => void;
  onApprove: (
    device: CloudDeviceView,
    options?: { persistent?: boolean },
  ) => Promise<void>;
  onReject: (device: CloudDeviceView) => Promise<void>;
}) {
  const { t, i18n } = useTranslation();
  const [step, setStep] = useState<"review" | "deny" | "approved">("review");
  const [leaseByDevice, setLeaseByDevice] = useState<
    Record<string, "7d" | "permanent">
  >({});
  const [approvedName, setApprovedName] = useState("");

  useEffect(() => {
    if (!open) {
      setStep("review");
      setApprovedName("");
    }
  }, [open]);

  useEffect(() => {
    setStep("review");
  }, [selectedDevice?.id]);

  const busy = endorsing || rejecting;
  const device = selectedDevice ?? devices[0] ?? null;
  const isWeb = isWebCloudPlatform(device?.platform);
  const lease: "7d" | "permanent" = device
    ? (leaseByDevice[device.id] ?? "7d")
    : "7d";

  const shortTargetName = useMemo(() => {
    if (!device) return "";
    return device.name.split(" · ")[0]?.trim() || device.name;
  }, [device]);

  const timeText = formatRequestTime(
    device?.createdAt,
    i18n.language,
    t("deviceEndorse.justNow"),
  );

  const handleApprove = async () => {
    if (!device || busy) return;
    const isLast = devices.length <= 1;
    setApprovedName(device.name);
    try {
      await onApprove(device, { persistent: isWeb && lease === "permanent" });
      if (isLast) {
        setStep("approved");
        window.setTimeout(() => {
          onOpenChange(false);
        }, 620);
      } else {
        setStep("review");
      }
    } catch {
      setStep("review");
    }
  };

  const handleReject = async () => {
    if (!device || busy) return;
    const isLast = devices.length <= 1;
    try {
      await onReject(device);
      if (isLast) {
        onOpenChange(false);
      } else {
        setStep("review");
      }
    } catch {
      /* Error toast already shown by hook. */
    }
  };

  if (!device && step !== "approved") return null;

  const approveLabel = isWeb
    ? lease === "permanent"
      ? t("deviceEndorse.approveWebPermanent")
      : t("deviceEndorse.approveWeb7d")
    : t("deviceEndorse.approveNative");

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="gap-0 overflow-hidden p-0 sm:max-w-[444px]">
        {step === "approved" ? (
          <div className="trust-dlg-success">
            <span className="trust-dlg-success-badge" aria-hidden="true">
              <ShieldCheck className="size-[22px]" />
            </span>
            <h3 className="mt-0.5 text-[16px] font-semibold tracking-[-0.015em]">
              {t("deviceEndorse.approvedTitle")}
            </h3>
            <p className="text-[13px] text-muted-foreground">
              {t("deviceEndorse.approvedDesc", { name: approvedName })}
            </p>
          </div>
        ) : step === "deny" && device ? (
          <>
            <div className="flex flex-col gap-3.5 p-5 pb-4">
              <span className="inline-flex items-center gap-1.5 text-[12px] font-medium text-destructive">
                <ShieldAlert className="size-3.5" aria-hidden="true" />
                {t("deviceEndorse.denyEyebrow")}
              </span>
              <DialogHeader className="gap-1.5">
                <DialogTitle className="text-[17px] tracking-[-0.02em]">
                  {t("deviceEndorse.denyTitle", { name: device.name })}
                </DialogTitle>
                <DialogDescription className="text-[13px] leading-[1.58]">
                  {t("deviceEndorse.denyDesc")}
                </DialogDescription>
              </DialogHeader>
            </div>
            <DialogFooter className="mx-0 mb-0 flex-row items-center justify-between gap-2 rounded-none px-5 py-3.5 sm:justify-between">
              <Button
                type="button"
                variant="ghost"
                size="sm"
                disabled={busy}
                onClick={() => setStep("review")}
              >
                {t("deviceEndorse.denyBack")}
              </Button>
              <Button
                type="button"
                variant="destructive"
                size="sm"
                disabled={busy}
                onClick={() => void handleReject()}
              >
                {rejecting && (
                  <Loader2 className="size-3.5 animate-spin" aria-hidden="true" />
                )}
                {t("deviceEndorse.denyConfirm")}
              </Button>
            </DialogFooter>
          </>
        ) : device ? (
          <>
            <div className="flex flex-col gap-4 p-5 pb-[18px]">
              <span className="inline-flex items-center gap-1.5 text-[12px] font-medium text-muted-foreground">
                <ShieldCheck
                  className="size-3.5 text-[var(--status-attention)]"
                  aria-hidden="true"
                />
                {t("deviceEndorse.eyebrow")}
              </span>

              {devices.length > 1 && (
                <div
                  className="trust-dlg-queue"
                  role="tablist"
                  aria-label={t("deviceEndorse.queueLabel")}
                >
                  {devices.map((item, idx) => (
                    <button
                      key={item.id}
                      type="button"
                      role="tab"
                      aria-selected={item.id === device.id}
                      className="trust-dlg-queue-tab"
                      onClick={() => onSelectDevice(item.id)}
                    >
                      <span className="truncate">
                        {idx + 1}. {item.name}
                      </span>
                    </button>
                  ))}
                </div>
              )}

              <DialogHeader className="gap-1.5">
                <DialogTitle className="text-[17px] leading-[1.32] tracking-[-0.02em]">
                  {isWeb
                    ? t("deviceEndorse.titleWeb")
                    : t("deviceEndorse.titleNative")}
                </DialogTitle>
                <DialogDescription className="text-[13px] leading-[1.55]">
                  {t("deviceEndorse.desc")}
                </DialogDescription>
              </DialogHeader>

              <div className="trust-dlg-card">
                <div className="flex items-center gap-3 px-3.5 py-3">
                  <span className="trust-dlg-device-icon">
                    <DevicePlatformIcon platform={device.platform} />
                  </span>
                  <div className="min-w-0 flex-1">
                    <div className="flex flex-wrap items-center gap-1.5">
                      <span className="truncate text-[14px] font-semibold tracking-[-0.01em] text-foreground">
                        {device.name}
                      </span>
                      <span className="trust-kind-tag">
                        {deviceKindLabel(device.platform, t)}
                      </span>
                    </div>
                    <div className="mt-0.5 truncate text-[12px] text-muted-foreground tabular-nums">
                      {accountEmail ? `${timeText} · ${accountEmail}` : timeText}
                    </div>
                  </div>
                </div>

                <div className="trust-dlg-chain">
                  <div className="trust-dlg-bridge">
                    <span className="max-w-[96px] truncate font-medium text-foreground/85">
                      {currentDeviceName}
                    </span>
                    <span className="trust-dlg-bridge-line" aria-hidden="true">
                      <span className="trust-dlg-bridge-rule" />
                      <Lock className="size-[11px] text-[var(--status-positive)]" />
                      <span className="trust-dlg-bridge-rule" />
                    </span>
                    <span className="max-w-[96px] truncate font-medium text-foreground/85">
                      {shortTargetName}
                    </span>
                  </div>
                  {device.safetyCode && (
                    <div
                      className="flex items-center gap-1.5"
                      title={t("deviceEndorse.safetyCodeTooltip")}
                    >
                      <span className="text-[11px] text-muted-foreground">
                        {t("deviceEndorse.safetyCodeLabel")}
                      </span>
                      <span className="trust-safety-code">
                        {device.safetyCode}
                      </span>
                    </div>
                  )}
                </div>
              </div>

              {isWeb ? (
                <div className="flex flex-col gap-1.5">
                  <div className="flex items-center justify-between gap-3">
                    <span className="text-[13px] font-medium text-foreground">
                      {t("deviceEndorse.leaseLabel")}
                    </span>
                    <ToggleGroup
                      type="single"
                      variant="segmented"
                      size="sm"
                      required
                      value={lease}
                      onValueChange={(value) => {
                        if (value === "7d" || value === "permanent") {
                          setLeaseByDevice((prev) => ({
                            ...prev,
                            [device.id]: value,
                          }));
                        }
                      }}
                    >
                      <ToggleGroupItem value="7d">
                        {t("deviceEndorse.lease7d")}
                      </ToggleGroupItem>
                      <ToggleGroupItem value="permanent">
                        {t("deviceEndorse.leasePermanent")}
                      </ToggleGroupItem>
                    </ToggleGroup>
                  </div>
                  <p className="text-[12px] leading-[1.5] text-muted-foreground">
                    {lease === "permanent"
                      ? t("deviceEndorse.leaseHintPermanent")
                      : t("deviceEndorse.leaseHint7d")}
                  </p>
                </div>
              ) : (
                <div className="flex items-center justify-between gap-2.5 rounded-[9px] border border-[var(--surface-border)] bg-background px-3 py-2 text-[12px]">
                  <strong className="shrink-0 font-medium text-foreground">
                    {t("deviceEndorse.nativeTrustTitle")}
                  </strong>
                  <span className="truncate text-muted-foreground">
                    {t("deviceEndorse.nativeTrustDesc")}
                  </span>
                </div>
              )}
            </div>

            <DialogFooter className="mx-0 mb-0 flex-row items-center justify-between gap-2 rounded-none px-5 py-3.5 sm:justify-between">
              <Button
                type="button"
                variant="ghost"
                size="sm"
                disabled={busy}
                className="text-destructive hover:bg-destructive/10 hover:text-destructive"
                onClick={() => setStep("deny")}
              >
                {t("deviceEndorse.notMe")}
              </Button>
              <div className="ml-auto flex items-center gap-2">
                <Button
                  type="button"
                  variant="ghost"
                  size="sm"
                  disabled={busy}
                  onClick={onLater}
                >
                  {t("deviceEndorse.later")}
                </Button>
                <Button
                  type="button"
                  size="sm"
                  disabled={busy}
                  onClick={() => void handleApprove()}
                >
                  {endorsing ? (
                    <Loader2
                      className="size-3.5 animate-spin"
                      aria-hidden="true"
                    />
                  ) : (
                    <ShieldCheck data-icon="inline-start" />
                  )}
                  <span>{approveLabel}</span>
                </Button>
              </div>
            </DialogFooter>
          </>
        ) : null}
      </DialogContent>
    </Dialog>
  );
}
