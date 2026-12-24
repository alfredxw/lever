import { useEffect, useMemo, useState, type ReactNode } from "react";
import {
  keepPreviousData,
  useMutation,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import {
  Cloud,
  Copy,
  ExternalLink,
  Laptop,
  Loader2,
  LogOut,
  Pencil,
  RefreshCw,
  ShieldAlert,
  ShieldCheck,
  User,
} from "lucide-react";
import { toast } from "sonner";
import { api } from "@/api/client";
import {
  OAuthProviderIcon,
  oauthProviderLabel,
} from "@/cloud/OAuthProviderButtons";
import { NavigationSplitFooter } from "@/components/workbench/NavigationSplitFooter";
import { AccountAvatar } from "@/features/cloud/AccountAvatar";
import { EditProfileDialog } from "@/features/cloud/AccountDialogs";
import {
  accountDisplayName,
  accountInitial,
  activeCloudDevices,
  canShowCloudBillingPortal,
  canShowCloudUpgrade,
  CLOUD_STATUS_QUERY_KEY,
  cloudUsagePercent,
  cloudUsedBytes,
  deriveCloudVisualState,
  formatCloudBytes,
  isRelayUnmetered,
  summarizePendingDeviceNames,
  type CloudAccountAvatar,
  type CloudAuthProvidersResponse,
  type CloudDeviceView,
  type CloudStatus,
  type PendingDesktopOAuth,
} from "@/features/cloud/cloudStatusModel";
import { copyTextToClipboard } from "@/lib/clipboard";
import { assertSafeHttpUrl, openSafeExternalUrl } from "./safeHttpUrl";

const MAX_CHIP_DEVICES = 4;

export function CloudAccountFooter({
  settingsActive,
  settingsAlert = false,
  settingsAlertLabel,
  settingsLabel,
  settingsTitle,
  settingsShortcutLabel,
  settingsShortcutAria,
  settingsIcon,
  onSettings,
  onOpenCloudSettings,
  onOpenAccountSettings,
  pendingEndorseDevices = [],
  onReviewPendingEndorse,
}: {
  settingsActive: boolean;
  settingsAlert?: boolean;
  settingsAlertLabel?: string;
  settingsLabel: string;
  settingsTitle: string;
  settingsShortcutLabel?: string;
  settingsShortcutAria?: string;
  settingsIcon: ReactNode;
  onSettings: () => void;
  onOpenCloudSettings?: () => void;
  onOpenAccountSettings?: () => void;
  pendingEndorseDevices?: readonly CloudDeviceView[];
  onReviewPendingEndorse?: () => void;
}) {
  const { t, i18n } = useTranslation();
  const qc = useQueryClient();
  const [open, setOpen] = useState(false);
  const [editProfileOpen, setEditProfileOpen] = useState(false);

  // Quick sign-in state inside Popover
  const [email, setEmail] = useState("");
  const [code, setCode] = useState("");
  const [otpSent, setOtpSent] = useState(false);
  const [pendingOAuth, setPendingOAuth] = useState<PendingDesktopOAuth | null>(
    null,
  );
  const [startingOAuthProvider, setStartingOAuthProvider] = useState<
    string | null
  >(null);

  const cloudQuery = useQuery({
    queryKey: CLOUD_STATUS_QUERY_KEY,
    queryFn: () =>
      api<CloudStatus>("/remote", {
        action: "cloud_status",
        cloud: { scope: "summary" },
      }),
    placeholderData: keepPreviousData,
    refetchInterval: open ? 10_000 : 30_000,
    staleTime: 10_000,
    retry: false,
  });

  const cloud = cloudQuery.data;
  const visualState = deriveCloudVisualState(cloud);
  const signedIn = visualState !== "signed-out";

  const providersQuery = useQuery({
    queryKey: ["remote", "cloud-providers", cloud?.controlPlaneUrl ?? ""],
    enabled: open && !signedIn,
    queryFn: () =>
      api<CloudAuthProvidersResponse>("/remote", {
        action: "cloud_providers",
        cloud: cloud?.controlPlaneUrl
          ? { controlPlaneUrl: cloud.controlPlaneUrl }
          : undefined,
      }),
    staleTime: 60_000,
    retry: false,
  });

  const oauthProviders = useMemo(
    () => (providersQuery.data?.oauth ?? []).filter((p) => p.webFlow),
    [providersQuery.data],
  );

  const invalidateAll = () => {
    void qc.invalidateQueries({ queryKey: ["remote"] });
    void qc.invalidateQueries({ queryKey: ["nodes"] });
  };

  // Poll browser OAuth flow while waiting for consent
  useEffect(() => {
    if (!pendingOAuth) return;
    let cancelled = false;
    let inFlight = false;

    const pollOnce = async () => {
      if (cancelled || inFlight) return;
      inFlight = true;
      try {
        const res = await api<{
          status: "pending" | "completed" | "failed" | "expired";
          provider?: string;
          error?: string;
        }>("/remote", {
          action: "cloud_oauth_poll",
          cloud: {
            loginId: pendingOAuth.loginId,
            pollSecret: pendingOAuth.pollSecret,
            codeVerifier: pendingOAuth.codeVerifier,
            controlPlaneUrl: pendingOAuth.controlPlaneUrl || undefined,
          },
        });
        if (cancelled) return;
        if (res.status === "completed") {
          setPendingOAuth(null);
          toast.success(
            t("cloudNav.oauthSignedInToast", {
              provider: oauthProviderLabel(pendingOAuth.provider),
            }),
          );
          invalidateAll();
        } else if (res.status === "failed") {
          setPendingOAuth(null);
          toast.error(res.error || t("cloudNav.oauthFailed"));
        } else if (res.status === "expired") {
          setPendingOAuth(null);
          toast.error(t("cloudNav.oauthExpired"));
        }
      } catch {
        // Ignore transient network errors while user completes browser consent.
      } finally {
        inFlight = false;
      }
    };

    const timer = window.setInterval(() => {
      void pollOnce();
    }, 1500);
    return () => {
      cancelled = true;
      window.clearInterval(timer);
    };
  }, [pendingOAuth, t]);

  const startOAuth = async (provider: string) => {
    setStartingOAuthProvider(provider);
    try {
      const res = await api<{
        loginId: string;
        provider: string;
        authUrl: string;
        pollSecret: string;
        codeVerifier: string;
        expiresAt: string;
        controlPlaneUrl: string;
      }>("/remote", {
        action: "cloud_oauth_start",
        cloud: {
          provider,
          intent: "login",
          clientType: "desktop",
        },
      });
      const safeAuthUrl = assertSafeHttpUrl(res.authUrl);
      setPendingOAuth({
        provider: res.provider || provider,
        intent: "login",
        loginId: res.loginId,
        pollSecret: res.pollSecret,
        codeVerifier: res.codeVerifier,
        authUrl: safeAuthUrl,
        controlPlaneUrl: res.controlPlaneUrl || cloud?.controlPlaneUrl || "",
        expiresAt: res.expiresAt,
      });
      openSafeExternalUrl(safeAuthUrl);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err));
    } finally {
      setStartingOAuthProvider(null);
    }
  };

  const startOtpMutation = useMutation({
    mutationFn: () =>
      api<{ challengeId: string; expiresIn: number }>("/remote", {
        action: "cloud_email_start",
        cloud: { email: email.trim() },
      }),
    onSuccess: () => {
      setOtpSent(true);
      toast.success(t("cloudNav.otpSentToast"));
    },
    onError: (err) => {
      toast.error(err instanceof Error ? err.message : String(err));
    },
  });

  const verifyOtpMutation = useMutation({
    mutationFn: () =>
      api<{ status: CloudStatus }>("/remote", {
        action: "cloud_email_verify",
        cloud: {
          email: email.trim(),
          code: code.trim(),
        },
      }),
    onSuccess: () => {
      setCode("");
      setOtpSent(false);
      toast.success(t("cloudNav.signedInToast"));
      invalidateAll();
    },
    onError: (err) => {
      toast.error(err instanceof Error ? err.message : String(err));
    },
  });

  const cloudActionMutation = useMutation({
    mutationFn: (payload: Record<string, unknown>) =>
      api<Record<string, unknown>>("/remote", payload),
    onSuccess: (res, payload) => {
      const action = String(payload.action ?? "");
      if (action === "cloud_sync") {
        toast.success(t("cloudNav.syncedToast"));
      } else if (action === "cloud_reconnect") {
        toast.success(t("cloudNav.reconnectingToast"));
      } else if (action === "cloud_logout") {
        setPendingOAuth(null);
        setOtpSent(false);
        setCode("");
        toast.success(t("cloudNav.signedOutToast"));
      } else if (action === "cloud_checkout" || action === "cloud_portal") {
        const url = typeof res?.url === "string" ? res.url : "";
        if (url) {
          try {
            openSafeExternalUrl(url);
          } catch (err) {
            toast.error(err instanceof Error ? err.message : String(err));
          }
        }
      }
      invalidateAll();
    },
    onError: (err) => {
      toast.error(err instanceof Error ? err.message : String(err));
    },
  });

  const devices = useMemo(
    () => activeCloudDevices(cloud?.devices),
    [cloud?.devices],
  );
  const onlineDeviceCount = useMemo(
    () => devices.filter((d) => d.online).length,
    [devices],
  );
  const entitlements = cloud?.entitlements;
  const usedBytes = cloudUsedBytes(entitlements);
  const usagePercent = cloudUsagePercent(entitlements);
  const displayName = accountDisplayName(
    cloud?.displayName,
    cloud?.email,
    t("cloudAccount.defaultUserName"),
  );
  const initial = accountInitial(cloud?.displayName, cloud?.email);

  const pendingEndorseCount =
    visualState !== "pending" ? pendingEndorseDevices.length : 0;
  const effectiveVisualState =
    pendingEndorseCount > 0 && visualState === "online"
      ? "pending"
      : visualState;

  const shortStatusLabel = (() => {
    if (pendingEndorseCount > 0) {
      return t("deviceEndorse.footerSubPending", {
        count: pendingEndorseCount,
      });
    }
    switch (visualState) {
      case "online":
        return onlineDeviceCount > 0
          ? t("cloudNav.statusOnlineDevices", { count: onlineDeviceCount })
          : t("cloudNav.statusOnline");
      case "pending":
        return t("cloudNav.statusPending");
      case "error":
        return t("cloudNav.statusError");
      case "offline":
        return t("cloudNav.statusOffline");
      default:
        return t("cloudNav.subtitle");
    }
  })();

  const connectionStatusText = (() => {
    switch (visualState) {
      case "online":
        return cloud?.relayId
          ? `${t("cloudNav.statusConnected")} · ${cloud.relayId}`
          : t("cloudNav.relayControlPlane");
      case "pending":
        return t("cloudNav.statusPending");
      case "error":
        return t("cloudNav.statusError");
      default:
        return t("cloudNav.statusOffline");
    }
  })();

  const openCloudSettings = () => {
    setOpen(false);
    if (onOpenCloudSettings) onOpenCloudSettings();
    else onSettings();
  };

  const openAccountSettings = () => {
    setOpen(false);
    if (onOpenAccountSettings) onOpenAccountSettings();
    else openCloudSettings();
  };

  const openGeneralSettings = () => {
    setOpen(false);
    onSettings();
  };

  const handleSaveProfile = async (patch: {
    displayName: string;
    avatar: CloudAccountAvatar | null;
  }) => {
    await api("/remote", {
      action: "cloud_update_profile",
      cloud: {
        displayName: patch.displayName,
        avatarSet: true,
        avatar: patch.avatar ?? undefined,
      },
    });
    invalidateAll();
  };

  const handleCopyEmail = async () => {
    if (!cloud?.email) return;
    try {
      await copyTextToClipboard(cloud.email);
      toast.success(t("cloudNav.emailCopied", { email: cloud.email }));
    } catch {
      /* Clipboard may be unavailable in restricted contexts. */
    }
  };

  const isSyncing =
    cloudActionMutation.isPending &&
    cloudActionMutation.variables?.action === "cloud_sync";

  const popoverContent = !signedIn ? (
    <>
      <div className="cloud-pop-section">
        <div className="cloud-pop-login-head">
          <span className="cloud-pop-login-icon" aria-hidden="true">
            <Cloud className="size-4" />
          </span>
          <div className="min-w-0 flex-1">
            <div className="flex flex-wrap items-center gap-1.5 text-[13px] font-semibold">
              <span>{t("cloudNav.subtitle")}</span>
              <span className="cloud-pop-pill">
                <ShieldCheck className="size-[11px]" />
                {t("cloudNav.e2eeBadge")}
              </span>
            </div>
            <p className="mt-1 text-[11.5px] leading-relaxed text-muted-foreground">
              {t("cloudNav.signInDesc")}
            </p>
          </div>
        </div>

        {pendingOAuth && (
          <div className="cloud-pop-alert mt-2.5" data-tone="attention">
            <div className="flex items-center gap-1.5">
              <Loader2 className="size-3.5 shrink-0 animate-spin" />
              <span>
                {t("cloudNav.oauthWaiting", {
                  provider: oauthProviderLabel(pendingOAuth.provider),
                })}
              </span>
            </div>
            <div className="flex flex-wrap items-center gap-1.5">
              <button
                type="button"
                className="cloud-pop-alert-cta"
                onClick={() => {
                  try {
                    openSafeExternalUrl(pendingOAuth.authUrl);
                  } catch (err) {
                    toast.error(
                      err instanceof Error ? err.message : String(err),
                    );
                  }
                }}
              >
                {t("cloudNav.oauthOpenBrowser")}
              </button>
              <button
                type="button"
                className="cloud-pop-alert-cta"
                onClick={() => {
                  void copyTextToClipboard(pendingOAuth.authUrl)
                    .then(() => toast.success(t("cloudNav.oauthLinkCopied")))
                    .catch(() => {});
                }}
              >
                {t("cloudNav.oauthCopyLink")}
              </button>
              <button
                type="button"
                className="cloud-pop-text-link"
                onClick={() => setPendingOAuth(null)}
              >
                {t("cloudNav.oauthCancel")}
              </button>
            </div>
          </div>
        )}

        {oauthProviders.length > 0 && (
          <>
            <div className="cloud-pop-oauth-grid">
              {oauthProviders.map((provider) => {
                const busy =
                  startingOAuthProvider === provider.id ||
                  pendingOAuth?.provider === provider.id;
                return (
                  <button
                    key={provider.id}
                    type="button"
                    className="cloud-pop-oauth-btn"
                    disabled={
                      Boolean(startingOAuthProvider) ||
                      startOtpMutation.isPending ||
                      verifyOtpMutation.isPending
                    }
                    onClick={() => void startOAuth(provider.id)}
                  >
                    {busy ? (
                      <Loader2 className="size-3.5 animate-spin" />
                    ) : (
                      <OAuthProviderIcon
                        provider={provider.id}
                        className="size-3.5"
                      />
                    )}
                    <span>{oauthProviderLabel(provider.id)}</span>
                  </button>
                );
              })}
            </div>
            <div className="cloud-pop-or">{t("cloudNav.orEmailOtp")}</div>
          </>
        )}

        {!otpSent ? (
          <form
            className={
              oauthProviders.length > 0
                ? "cloud-pop-email-form"
                : "cloud-pop-email-form mt-2.5"
            }
            onSubmit={(e) => {
              e.preventDefault();
              if (!email.trim() || startOtpMutation.isPending) return;
              startOtpMutation.mutate();
            }}
          >
            <input
              type="email"
              className="cloud-pop-input"
              placeholder={t("cloudNav.emailPlaceholder")}
              value={email}
              onChange={(e) => setEmail(e.target.value)}
              disabled={startOtpMutation.isPending}
              aria-label={t("cloudNav.emailPlaceholder")}
            />
            <button
              type="submit"
              className="cloud-pop-submit-btn"
              disabled={!email.trim() || startOtpMutation.isPending}
            >
              {startOtpMutation.isPending
                ? t("cloudNav.sendingCode")
                : t("cloudNav.emailContinue")}
            </button>
          </form>
        ) : (
          <div className="mt-2.5">
            <form
              className="cloud-pop-email-form"
              onSubmit={(e) => {
                e.preventDefault();
                if (!code.trim() || verifyOtpMutation.isPending) return;
                verifyOtpMutation.mutate();
              }}
            >
              <input
                inputMode="numeric"
                className="cloud-pop-input font-mono"
                placeholder={t("cloudNav.otpPlaceholder")}
                value={code}
                onChange={(e) => setCode(e.target.value)}
                disabled={verifyOtpMutation.isPending}
                aria-label={t("cloudNav.otpPlaceholder")}
                autoFocus
              />
              <button
                type="submit"
                className="cloud-pop-submit-btn"
                disabled={!code.trim() || verifyOtpMutation.isPending}
              >
                {verifyOtpMutation.isPending
                  ? t("cloudNav.verifying")
                  : t("cloudNav.verifySignIn")}
              </button>
            </form>
            <div className="cloud-pop-otp-actions">
              <button
                type="button"
                className="cloud-pop-text-link"
                onClick={() => {
                  setOtpSent(false);
                  setCode("");
                }}
              >
                {t("cloudNav.changeEmail")}
              </button>
              <button
                type="button"
                className="cloud-pop-text-link"
                disabled={startOtpMutation.isPending}
                onClick={() => startOtpMutation.mutate()}
              >
                {t("cloudNav.resend")}
              </button>
            </div>
          </div>
        )}
      </div>

      <div className="cloud-pop-menu">
        <button
          type="button"
          className="cloud-pop-menu-item is-settings-anchor"
          aria-label={settingsLabel}
          aria-keyshortcuts={settingsShortcutAria}
          title={settingsTitle}
          onClick={openGeneralSettings}
        >
          {settingsIcon}
          <span>{settingsLabel}</span>
          <span className="cloud-pop-menu-right">
            {settingsAlert && (
              <span
                className="cloud-pop-pill"
                data-tone="attention"
                aria-label={settingsAlertLabel}
              >
                {t("cloudNav.updatesAvailableShort")}
              </span>
            )}
            {settingsShortcutLabel && (
              <kbd className="cloud-pop-kbd">{settingsShortcutLabel}</kbd>
            )}
          </span>
        </button>
      </div>
    </>
  ) : (
    <>
      <div className="cloud-pop-section">
        <div className="cloud-pop-identity">
          <AccountAvatar
            displayName={cloud?.displayName}
            email={cloud?.email}
            avatar={cloud?.avatar}
            size="md"
            statusState={visualState}
            className="cloud-pop-avatar-lg"
          />
          <div className="cloud-pop-id-meta">
            <div className="account-pop-name-row">
              <span className="account-pop-name">{displayName}</span>
              {entitlements?.plan && (
                <span className="cloud-pop-pill cloud-pop-plan-tag">
                  {entitlements.plan.toUpperCase()}
                </span>
              )}
              <button
                type="button"
                className="account-pop-edit-btn ms-auto"
                title={t("cloudAccount.editProfileAction")}
                aria-label={t("cloudAccount.editProfileAction")}
                onClick={() => {
                  setOpen(false);
                  setEditProfileOpen(true);
                }}
              >
                <Pencil className="size-3" />
              </button>
            </div>
            {cloud?.email && (
              <button
                type="button"
                className="cloud-pop-email-btn account-pop-email-sub"
                title={t("cloudNav.copyEmail")}
                onClick={() => void handleCopyEmail()}
              >
                <span className="cloud-pop-email-text">{cloud.email}</span>
                <Copy className="size-[10.5px] shrink-0 text-muted-foreground" />
              </button>
            )}
          </div>
        </div>

        {visualState === "pending" && (
          <div className="cloud-pop-alert" data-tone="attention">
            <span>{t("cloudNav.pendingBanner")}</span>
            <button
              type="button"
              className="cloud-pop-alert-cta"
              onClick={openCloudSettings}
            >
              {t("cloudNav.goEndorse")}
            </button>
          </div>
        )}

        {pendingEndorseCount > 0 && (
          <div className="cloud-pop-alert" data-tone="attention">
            <div className="flex items-center gap-1.5 font-semibold">
              <ShieldAlert className="size-3.5 shrink-0" aria-hidden="true" />
              <span>
                {pendingEndorseCount > 1
                  ? t("deviceEndorse.popoverTitleMulti", {
                      count: pendingEndorseCount,
                    })
                  : t("deviceEndorse.popoverTitleSingle")}
              </span>
            </div>
            <span className="text-foreground/85">
              {pendingEndorseCount > 1
                ? t("deviceEndorse.popoverDescMulti", {
                    names: summarizePendingDeviceNames(
                      pendingEndorseDevices,
                      i18n.language.toLowerCase().startsWith("zh")
                        ? "、"
                        : ", ",
                    ),
                  })
                : pendingEndorseDevices[0]?.safetyCode
                  ? t("deviceEndorse.popoverDescSingle", {
                      name: pendingEndorseDevices[0].name,
                      code: pendingEndorseDevices[0].safetyCode,
                    })
                  : t("deviceEndorse.popoverDescSingleNoCode", {
                      name: pendingEndorseDevices[0]?.name ?? "",
                    })}
            </span>
            <button
              type="button"
              className="cloud-pop-alert-cta"
              onClick={() => {
                setOpen(false);
                if (onReviewPendingEndorse) onReviewPendingEndorse();
                else openCloudSettings();
              }}
            >
              {t("deviceEndorse.popoverAction")}
            </button>
          </div>
        )}

        {visualState === "error" && (
          <div className="cloud-pop-alert" data-tone="danger">
            <span>
              {cloud?.sessionExpired
                ? t("cloudAccount.sessionExpiredBanner")
                : t("cloudNav.errorBanner", { error: cloud?.error ?? "" })}
            </span>
            {cloud?.sessionExpired ? (
              <button
                type="button"
                className="cloud-pop-alert-cta"
                onClick={openAccountSettings}
              >
                {t("cloudAccount.accountAndSecurityMenu")}
              </button>
            ) : (
              <button
                type="button"
                className="cloud-pop-alert-cta"
                disabled={cloudActionMutation.isPending}
                onClick={() =>
                  cloudActionMutation.mutate({ action: "cloud_reconnect" })
                }
              >
                {t("cloudNav.reconnect")}
              </button>
            )}
          </div>
        )}
      </div>

      <div className="cloud-pop-section cloud-pop-telemetry">
        <div className="cloud-pop-stat-row">
          <span className="cloud-pop-conn-status">
            <span
              className="cloud-pop-status-dot"
              data-state={visualState}
              aria-hidden="true"
            />
            <span className="truncate">{connectionStatusText}</span>
          </span>
          <button
            type="button"
            className="account-pop-edit-btn"
            title={isSyncing ? t("cloudNav.syncing") : t("cloudNav.syncNow")}
            aria-label={
              isSyncing ? t("cloudNav.syncing") : t("cloudNav.syncNow")
            }
            disabled={cloudActionMutation.isPending}
            onClick={() => cloudActionMutation.mutate({ action: "cloud_sync" })}
          >
            <RefreshCw
              className={isSyncing ? "size-3 animate-spin" : "size-3"}
            />
          </button>
        </div>
        {entitlements &&
          (isRelayUnmetered(entitlements) ? (
            <div className="cloud-pop-stat-row">
              <span>{t("cloudNav.monthlyTraffic")}</span>
              <strong>{t("cloudNav.unmeteredTraffic")}</strong>
            </div>
          ) : entitlements.monthlyRelayBytes > 0 ? (
            <>
              <div className="cloud-pop-stat-row">
                <span>{t("cloudNav.monthlyTraffic")}</span>
                <strong>
                  {formatCloudBytes(usedBytes)} /{" "}
                  {formatCloudBytes(entitlements.monthlyRelayBytes)}
                </strong>
              </div>
              <div className="cloud-pop-progress" aria-hidden="true">
                <div
                  className="cloud-pop-progress-fill"
                  style={{ width: `${usagePercent}%` }}
                />
              </div>
            </>
          ) : null)}
        {devices.length > 0 && (
          <div className="cloud-pop-devices">
            {devices.slice(0, MAX_CHIP_DEVICES).map((dev) => (
              <span
                key={dev.id}
                className="cloud-pop-device-chip"
                data-online={dev.online ? "true" : "false"}
                title={dev.name}
              >
                <span
                  className="cloud-pop-device-dot"
                  data-online={dev.online ? "true" : "false"}
                />
                <span className="truncate">
                  {dev.name}
                  {dev.current ? ` · ${t("cloudNav.thisDevice")}` : ""}
                </span>
              </span>
            ))}
            {devices.length > MAX_CHIP_DEVICES && (
              <span className="cloud-pop-device-chip tabular-nums">
                {t("cloudNav.moreDevices", {
                  count: devices.length - MAX_CHIP_DEVICES,
                })}
              </span>
            )}
          </div>
        )}
      </div>

      <div className="cloud-pop-menu">
        <button
          type="button"
          className="cloud-pop-menu-item"
          onClick={openAccountSettings}
        >
          <User className="size-3.5" />
          <span>{t("cloudAccount.accountAndSecurityMenu")}</span>
        </button>

        <button
          type="button"
          className="cloud-pop-menu-item"
          onClick={openCloudSettings}
        >
          <Laptop className="size-3.5" />
          <span>{t("settings.remoteDevices")}</span>
          {devices.length > 0 && (
            <span className="cloud-pop-menu-right">
              {t("cloudNav.deviceCount", { count: devices.length })}
            </span>
          )}
        </button>

        {canShowCloudUpgrade(entitlements) ? (
          <button
            type="button"
            className="cloud-pop-menu-item"
            disabled={cloudActionMutation.isPending}
            onClick={() =>
              cloudActionMutation.mutate({
                action: "cloud_checkout",
                cloud: { plan: "pro" },
              })
            }
          >
            <ExternalLink className="size-3.5" />
            <span>{t("cloudNav.upgradePro")}</span>
          </button>
        ) : canShowCloudBillingPortal(entitlements) ? (
          <button
            type="button"
            className="cloud-pop-menu-item"
            disabled={cloudActionMutation.isPending}
            onClick={() =>
              cloudActionMutation.mutate({ action: "cloud_portal" })
            }
          >
            <ExternalLink className="size-3.5" />
            <span>{t("cloudNav.manageBilling")}</span>
          </button>
        ) : null}

        <button
          type="button"
          className="cloud-pop-menu-item is-danger"
          disabled={cloudActionMutation.isPending}
          onClick={() => cloudActionMutation.mutate({ action: "cloud_logout" })}
        >
          <LogOut className="size-3.5" />
          <span>{t("cloudNav.signOut")}</span>
        </button>

        <div className="cloud-pop-menu-sep" role="separator" />

        <button
          type="button"
          className="cloud-pop-menu-item is-settings-anchor"
          aria-label={settingsLabel}
          aria-keyshortcuts={settingsShortcutAria}
          title={settingsTitle}
          onClick={openGeneralSettings}
        >
          {settingsIcon}
          <span>{settingsLabel}</span>
          <span className="cloud-pop-menu-right">
            {settingsAlert && (
              <span
                className="cloud-pop-pill"
                data-tone="attention"
                aria-label={settingsAlertLabel}
              >
                {t("cloudNav.updatesAvailableShort")}
              </span>
            )}
            {settingsShortcutLabel && (
              <kbd className="cloud-pop-kbd">{settingsShortcutLabel}</kbd>
            )}
          </span>
        </button>
      </div>
    </>
  );

  const accountTitle = signedIn
    ? `${displayName}${cloud?.email ? ` (${cloud.email})` : ""} · ${shortStatusLabel}`
    : t("cloudNav.signInTitle");

  return (
    <>
      <NavigationSplitFooter
        visualState={effectiveVisualState}
        label={signedIn ? displayName : t("cloudNav.signIn")}
        initial={initial}
        avatar={
          signedIn ? (
            <AccountAvatar
              displayName={cloud?.displayName}
              email={cloud?.email}
              avatar={cloud?.avatar}
              size="xs"
              statusState={effectiveVisualState}
              className="cloud-nav-avatar"
            />
          ) : undefined
        }
        sublabel={shortStatusLabel}
        active={settingsActive}
        alert={settingsAlert || pendingEndorseCount > 0}
        alertLabel={
          pendingEndorseCount > 0
            ? t("deviceEndorse.railAria", { count: pendingEndorseCount })
            : settingsAlertLabel
        }
        accountTitle={accountTitle}
        accountAriaLabel={accountTitle}
        popoverOpen={open}
        onPopoverOpenChange={setOpen}
        popoverContent={popoverContent}
      />
      <EditProfileDialog
        open={editProfileOpen}
        onOpenChange={setEditProfileOpen}
        displayName={cloud?.displayName}
        email={cloud?.email}
        avatar={cloud?.avatar}
        onSave={handleSaveProfile}
      />
    </>
  );
}
