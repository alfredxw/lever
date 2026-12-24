import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  keepPreviousData,
  useMutation,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import {
  AlertTriangle,
  ArrowUpRight,
  CheckCircle2,
  Cloud,
  Copy,
  ExternalLink,
  Globe,
  Laptop,
  Loader2,
  LogOut,
  Mail,
  Pencil,
  ShieldCheck,
  Smartphone,
} from "lucide-react";
import { toast } from "sonner";
import { api } from "@/api/client";
import {
  OAuthProviderIcon,
  oauthProviderLabel,
} from "@/cloud/OAuthProviderButtons";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { FieldGroup } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import {
  SettingsGroup,
  SettingsRow,
} from "@/features/settings/SettingsControls";
import { copyTextToClipboard } from "@/lib/clipboard";
import { AccountAvatar } from "./AccountAvatar";
import { CloudReferralCard } from "./CloudReferralCard";
import { assertSafeHttpUrl, openSafeExternalUrl } from "./safeHttpUrl";
import {
  ChangeEmailDialog,
  DeleteAccountDialog,
  EditProfileDialog,
  StepUpReauthDialog,
} from "./AccountDialogs";
import {
  CLOUD_REFERRALS_QUERY_KEY,
  CLOUD_SECURITY_QUERY_KEY,
  CLOUD_STATUS_QUERY_KEY,
  accountDisplayName,
  activeCloudDevices,
  canShowCloudBillingPortal,
  canShowCloudMaxUpgrade,
  canShowCloudUpgrade,
  cloudUsagePercent,
  cloudUsedBytes,
  deriveCloudVisualState,
  formatCloudBytes,
  formatSessionLabel,
  isCustomDisplayName,
  isPrivateRelayEmail,
  isReauthRequiredError,
  isRelayQuotaExceeded,
  isRelayUnmetered,
  type CloudAccountAvatar,
  type CloudAuthProvidersResponse,
  type CloudReferralSummary,
  type CloudStatus,
  type PendingDesktopOAuth,
} from "./cloudStatusModel";

export function AccountSettingsSection({
  visible,
  titleId = "settings-section-account",
  openEditProfileNonce,
  onOpenRemoteDevices,
}: {
  visible: boolean;
  titleId?: string;
  openEditProfileNonce?: number;
  onOpenRemoteDevices?: () => void;
}) {
  const { t, i18n } = useTranslation();
  const qc = useQueryClient();

  const cloudQuery = useQuery({
    queryKey: CLOUD_STATUS_QUERY_KEY,
    enabled: visible,
    queryFn: () =>
      api<CloudStatus>("/remote", {
        action: "cloud_status",
        cloud: { scope: "summary" },
      }),
    placeholderData: keepPreviousData,
    refetchInterval: visible ? 15_000 : false,
    staleTime: 15_000,
    retry: false,
  });

  const cloud = cloudQuery.data;
  const visualState = deriveCloudVisualState(cloud);
  const signedIn = visualState !== "signed-out";

  const referralsQuery = useQuery({
    queryKey: CLOUD_REFERRALS_QUERY_KEY,
    enabled: visible && signedIn && !cloud?.ephemeral,
    queryFn: () =>
      api<CloudReferralSummary>("/remote", {
        action: "cloud_referrals",
      }),
    staleTime: 60_000,
    retry: false,
  });

  const claimReferralMutation = useMutation({
    mutationFn: (code: string) =>
      api<{
        ok: boolean;
        rewarded: boolean;
        referral?: CloudReferralSummary;
      }>("/remote", {
        action: "cloud_referral_claim",
        cloud: { referralCode: code },
      }),
    onSuccess: (res) => {
      const days = res.referral?.rewardDays ?? referralsQuery.data?.rewardDays ?? 14;
      toast.success(
        res.rewarded
          ? t("cloudReferral.claimSuccessRewarded", { days })
          : t("cloudReferral.claimSuccessPending"),
      );
      void qc.invalidateQueries({ queryKey: CLOUD_REFERRALS_QUERY_KEY });
      void qc.invalidateQueries({ queryKey: CLOUD_STATUS_QUERY_KEY });
    },
    onError: (err) => {
      toast.error(err instanceof Error ? err.message : String(err));
    },
  });

  // Sign-in form state (when signed out)
  const [loginEmail, setLoginEmail] = useState("");
  const [loginCode, setLoginCode] = useState("");
  const [otpSent, setOtpSent] = useState(false);
  const [showAdvanced, setShowAdvanced] = useState(false);
  const [customControlPlane, setCustomControlPlane] = useState("");

  // Dialogs & OAuth state
  const [securityDialogOpen, setSecurityDialogOpen] = useState(false);
  const [editProfileOpen, setEditProfileOpen] = useState(false);
  const [changeEmailOpen, setChangeEmailOpen] = useState(false);
  const [deleteDialogOpen, setDeleteDialogOpen] = useState(false);
  const [reauthOpen, setReauthOpen] = useState(false);
  const pendingRetryRef = useRef<(() => Promise<void>) | null>(null);

  const securityQuery = useQuery({
    queryKey: CLOUD_SECURITY_QUERY_KEY,
    enabled: visible && signedIn && securityDialogOpen,
    queryFn: () =>
      api<CloudStatus>("/remote", {
        action: "cloud_status",
        cloud: { scope: "security" },
      }),
    placeholderData: keepPreviousData,
    staleTime: 30_000,
    retry: false,
  });

  const [pendingOAuth, setPendingOAuth] = useState<PendingDesktopOAuth | null>(
    null,
  );
  const [startingOAuthProvider, setStartingOAuthProvider] = useState<
    string | null
  >(null);
  const [busySessionId, setBusySessionId] = useState<string | null>(null);
  const [revokingOthers, setRevokingOthers] = useState(false);
  const [unlinkingProvider, setUnlinkingProvider] = useState<string | null>(
    null,
  );

  // Open edit profile dialog when triggered from sidebar Popover shortcut
  const lastHandledNonce = useRef(0);
  useEffect(() => {
    if (
      openEditProfileNonce &&
      openEditProfileNonce !== lastHandledNonce.current &&
      signedIn
    ) {
      lastHandledNonce.current = openEditProfileNonce;
      setEditProfileOpen(true);
    }
  }, [openEditProfileNonce, signedIn]);

  const effectiveControlPlaneUrl =
    customControlPlane.trim() || cloud?.controlPlaneUrl || "";

  const providersQuery = useQuery({
    queryKey: ["remote", "cloud-providers", effectiveControlPlaneUrl],
    enabled: visible && (!signedIn || securityDialogOpen),
    queryFn: () =>
      api<CloudAuthProvidersResponse>("/remote", {
        action: "cloud_providers",
        cloud: effectiveControlPlaneUrl
          ? { controlPlaneUrl: effectiveControlPlaneUrl }
          : undefined,
      }),
    staleTime: 300_000,
    retry: false,
  });

  const oauthProviders = useMemo(
    () => (providersQuery.data?.oauth ?? []).filter((p) => p.webFlow),
    [providersQuery.data],
  );

  const invalidateAll = useCallback(() => {
    void qc.invalidateQueries({ queryKey: ["remote"] });
    void qc.invalidateQueries({ queryKey: ["nodes"] });
  }, [qc]);

  const triggerStepUpReauth = useCallback((retry?: () => Promise<void>) => {
    pendingRetryRef.current = retry ?? null;
    setReauthOpen(true);
  }, []);

  const runPendingRetry = useCallback(async () => {
    const fn = pendingRetryRef.current;
    pendingRetryRef.current = null;
    invalidateAll();
    if (fn) {
      await fn();
    }
  }, [invalidateAll]);

  // Poll browser OAuth flow (login / link / reauth)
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
          intent?: "login" | "link" | "reauth";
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
          const completedIntent = res.intent || pendingOAuth.intent;
          const completedProvider = pendingOAuth.provider;
          setPendingOAuth(null);
          if (completedIntent === "reauth") {
            toast.success(t("cloudAccount.reauthVerifiedToast"));
            setReauthOpen(false);
            await runPendingRetry();
          } else if (completedIntent === "link") {
            toast.success(
              t("cloudAccount.linkedProviderToast", {
                provider: oauthProviderLabel(completedProvider),
              }),
            );
            invalidateAll();
          } else {
            toast.success(
              t("cloudNav.oauthSignedInToast", {
                provider: oauthProviderLabel(completedProvider),
              }),
            );
            invalidateAll();
          }
        } else if (res.status === "failed") {
          setPendingOAuth(null);
          toast.error(res.error || t("cloudNav.oauthFailed"));
        } else if (res.status === "expired") {
          setPendingOAuth(null);
          toast.error(t("cloudNav.oauthExpired"));
        }
      } catch {
        // Ignore transient network errors while waiting for browser consent.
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
  }, [pendingOAuth, t, invalidateAll, runPendingRetry]);

  const startOAuth = async (
    provider: string,
    intent: "login" | "link" | "reauth",
  ) => {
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
          intent,
          clientType: "desktop",
          controlPlaneUrl:
            intent === "login" && customControlPlane.trim()
              ? customControlPlane.trim()
              : undefined,
        },
      });
      const safeAuthUrl = assertSafeHttpUrl(res.authUrl);
      setPendingOAuth({
        provider: res.provider || provider,
        intent,
        loginId: res.loginId,
        pollSecret: res.pollSecret,
        codeVerifier: res.codeVerifier,
        authUrl: safeAuthUrl,
        controlPlaneUrl: res.controlPlaneUrl || cloud?.controlPlaneUrl || "",
        expiresAt: res.expiresAt,
      });
      openSafeExternalUrl(safeAuthUrl);
    } catch (err) {
      if (isReauthRequiredError(err)) {
        triggerStepUpReauth(async () => {
          await startOAuth(provider, intent);
        });
        return;
      }
      toast.error(err instanceof Error ? err.message : String(err));
    } finally {
      setStartingOAuthProvider(null);
    }
  };

  const startOtpMutation = useMutation({
    mutationFn: () =>
      api<{ challengeId: string; expiresIn: number }>("/remote", {
        action: "cloud_email_start",
        cloud: {
          email: loginEmail.trim(),
          controlPlaneUrl: customControlPlane.trim() || undefined,
        },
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
          email: loginEmail.trim(),
          code: loginCode.trim(),
          controlPlaneUrl: customControlPlane.trim() || undefined,
        },
      }),
    onSuccess: () => {
      setLoginCode("");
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
        setLoginCode("");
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

  const handleUnlinkIdentity = async (provider: string) => {
    setUnlinkingProvider(provider);
    try {
      await api("/remote", {
        action: "cloud_unlink_identity",
        cloud: { provider },
      });
      toast.success(
        t("cloudAccount.unlinkedProviderToast", {
          provider: oauthProviderLabel(provider),
        }),
      );
      invalidateAll();
    } catch (err) {
      if (isReauthRequiredError(err)) {
        triggerStepUpReauth(async () => {
          await handleUnlinkIdentity(provider);
        });
        return;
      }
      toast.error(err instanceof Error ? err.message : String(err));
    } finally {
      setUnlinkingProvider(null);
    }
  };

  const handleRevokeSession = async (sessionId: string) => {
    setBusySessionId(sessionId);
    try {
      await api("/remote", {
        action: "cloud_revoke_session",
        cloud: { sessionId },
      });
      toast.success(t("cloudAccount.sessionRevokedToast"));
      invalidateAll();
    } catch (err) {
      if (isReauthRequiredError(err)) {
        triggerStepUpReauth(async () => {
          await handleRevokeSession(sessionId);
        });
        return;
      }
      toast.error(err instanceof Error ? err.message : String(err));
    } finally {
      setBusySessionId(null);
    }
  };

  const handleRevokeOtherSessions = async () => {
    setRevokingOthers(true);
    try {
      const res = await api<{ revoked?: number }>("/remote", {
        action: "cloud_revoke_other_sessions",
      });
      toast.success(
        t("cloudAccount.otherSessionsRevokedToast", {
          count: res.revoked ?? 0,
        }),
      );
      invalidateAll();
    } catch (err) {
      if (isReauthRequiredError(err)) {
        triggerStepUpReauth(async () => {
          await handleRevokeOtherSessions();
        });
        return;
      }
      toast.error(err instanceof Error ? err.message : String(err));
    } finally {
      setRevokingOthers(false);
    }
  };

  const resolvedName = accountDisplayName(
    cloud?.displayName,
    cloud?.email,
    t("cloudAccount.defaultUserName"),
  );
  const hasCustomName = isCustomDisplayName(cloud?.displayName);
  const securityCloud = securityQuery.data ?? cloud;
  const identities = securityCloud?.identities ?? [];
  const emailIdentity = identities.find((id) => id.provider === "email");
  const hasEmailIdentity = Boolean(emailIdentity);
  const identityByProvider = new Map(
    identities.map((id) => [id.provider, id]),
  );
  const oauthMethodIds = useMemo(() => {
    const ordered: string[] = [];
    const seen = new Set<string>();
    for (const p of oauthProviders) {
      if (!seen.has(p.id)) {
        seen.add(p.id);
        ordered.push(p.id);
      }
    }
    for (const id of identities) {
      if (id.provider !== "email" && !seen.has(id.provider)) {
        seen.add(id.provider);
        ordered.push(id.provider);
      }
    }
    return ordered;
  }, [oauthProviders, identities]);
  const sessions = securityCloud?.sessions ?? [];
  const otherSessionCount = sessions.filter((s) => !s.current).length;
  const devices = useMemo(
    () => activeCloudDevices(cloud?.devices),
    [cloud?.devices],
  );
  const onlineHosts = devices.filter(
    (d) => d.online && (d.role === "workstation" || d.role === "executor"),
  ).length;
  const entitlements = cloud?.entitlements;
  const usedBytes = cloudUsedBytes(entitlements);
  const usagePercent = cloudUsagePercent(entitlements);
  const unmeteredRelay = isRelayUnmetered(entitlements);
  const quotaExceeded = isRelayQuotaExceeded(entitlements);
  const unlimitedDevices = !entitlements || entitlements.maxDevices <= 0;
  const devicePercent =
    entitlements && entitlements.maxDevices > 0
      ? Math.min(100, (devices.length / entitlements.maxDevices) * 100)
      : 0;
  const hostPercent =
    entitlements && entitlements.maxOnlineHosts > 0
      ? Math.min(100, (onlineHosts / entitlements.maxOnlineHosts) * 100)
      : 0;
  const isSyncing =
    cloudActionMutation.isPending &&
    (cloudActionMutation.variables?.action === "cloud_sync" ||
      cloudActionMutation.variables?.action === "cloud_reconnect");

  const planTierBadge = (() => {
    const plan = (entitlements?.plan ?? "").toLowerCase();
    if (entitlements?.planSource === "referral" && entitlements.referralProUntil) {
      const d = new Date(entitlements.referralProUntil);
      const formatted = Number.isNaN(d.getTime())
        ? entitlements.referralProUntil.slice(0, 10)
        : d.toLocaleDateString(i18n.resolvedLanguage, {
            month: "short",
            day: "numeric",
          });
      return t("cloudAccount.planReferralBadge", { date: formatted });
    }
    if (plan === "free") return t("cloudAccount.planPersonalFree");
    if (plan === "pro") return t("cloudAccount.planProBadge");
    if (plan === "max") return t("cloudAccount.planMaxBadge");
    return entitlements?.plan ? entitlements.plan.toUpperCase() : "";
  })();

  const formattedPlanName = entitlements?.plan
    ? entitlements.plan.charAt(0).toUpperCase() +
      entitlements.plan.slice(1).toLowerCase()
    : "";

  const showPrivateRelayHint =
    signedIn &&
    isPrivateRelayEmail(cloud?.email) &&
    !hasCustomName;

  const formattedCreatedAt = useMemo(() => {
    if (!cloud?.createdAt) return "";
    const d = new Date(cloud.createdAt);
    if (Number.isNaN(d.getTime())) return "";
    return d.toLocaleDateString(i18n.resolvedLanguage, {
      year: "numeric",
      month: "short",
      day: "numeric",
    });
  }, [cloud?.createdAt, i18n.resolvedLanguage]);

  const shortAccountId = cloud?.accountId
    ? cloud.accountId.length > 12
      ? `${cloud.accountId.slice(0, 8)}…${cloud.accountId.slice(-4)}`
      : cloud.accountId
    : "";

  const handleCopy = async (value: string, successText: string) => {
    try {
      await copyTextToClipboard(value);
      toast.success(successText);
    } catch {
      /* Clipboard unavailable */
    }
  };

  const sessionIcon = (platform?: string) => {
    const p = (platform ?? "").toLowerCase();
    if (p === "ios" || p === "android") {
      return <Smartphone className="size-4 text-foreground/85" />;
    }
    if (p === "web" || p === "web_ephemeral") {
      return <Globe className="size-4 text-foreground/85" />;
    }
    return <Laptop className="size-4 text-foreground/85" />;
  };

  const pageHeader = (
    <div className="flex flex-wrap items-start justify-between gap-4">
      <div className="min-w-0 flex-1">
        <h2
          id={titleId}
          className="text-[length:var(--page-title-size)] leading-[1.4] font-semibold tracking-[-0.025em]"
        >
          {t("settings.account")}
        </h2>
        <p className="mt-1 text-[13px] text-muted-foreground">
          {t("cloudAccount.pageSubtitle")}
        </p>
      </div>
      {onOpenRemoteDevices && (
        <Button
          type="button"
          variant="ghost"
          size="sm"
          onClick={onOpenRemoteDevices}
        >
          <Laptop data-icon="inline-start" />
          {t("cloudAccount.manageDevicesLink")}
          <ArrowUpRight className="size-3.5 opacity-70" />
        </Button>
      )}
    </div>
  );

  if (!signedIn) {
    return (
      <div className="flex flex-col gap-6">
        {pageHeader}
        <div className="panel-surface p-5">
          <div className="flex items-start gap-3.5">
            <span className="account-method-icon size-10 rounded-xl">
              <Cloud className="size-5" />
            </span>
            <div className="min-w-0 flex-1 space-y-1">
              <div className="flex flex-wrap items-center gap-2">
                <h3 className="text-[15px] font-semibold text-foreground">
                  {t("cloudAccount.signedOutTitle")}
                </h3>
                <Badge variant="secondary" className="gap-1 font-normal">
                  <ShieldCheck className="size-3" />
                  {t("cloudNav.e2eeBadge")}
                </Badge>
              </div>
              <p className="text-xs leading-relaxed text-muted-foreground">
                {t("cloudAccount.signedOutDescription")}
              </p>
            </div>
          </div>

          {pendingOAuth && (
            <div className="mt-4 flex flex-wrap items-center justify-between gap-2 rounded-lg border border-[var(--surface-border)] bg-background px-3 py-2 text-xs">
              <span className="flex items-center gap-2 text-foreground">
                <Loader2 className="size-3.5 animate-spin" />
                {t("cloudNav.oauthWaiting", {
                  provider: oauthProviderLabel(pendingOAuth.provider),
                })}
              </span>
              <div className="flex items-center gap-2">
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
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
                </Button>
                <Button
                  type="button"
                  size="sm"
                  variant="ghost"
                  onClick={() => setPendingOAuth(null)}
                >
                  {t("cloudNav.oauthCancel")}
                </Button>
              </div>
            </div>
          )}

          {oauthProviders.length > 0 && (
            <div className="mt-4 space-y-3">
              <div className="flex flex-wrap gap-2">
                {oauthProviders.map((provider) => {
                  const busy =
                    startingOAuthProvider === provider.id ||
                    pendingOAuth?.provider === provider.id;
                  return (
                    <Button
                      key={provider.id}
                      type="button"
                      variant="outline"
                      size="sm"
                      disabled={
                        Boolean(startingOAuthProvider) ||
                        startOtpMutation.isPending ||
                        verifyOtpMutation.isPending
                      }
                      onClick={() => void startOAuth(provider.id, "login")}
                    >
                      {busy ? (
                        <Loader2 className="mr-1.5 size-3.5 animate-spin" />
                      ) : (
                        <OAuthProviderIcon
                          provider={provider.id}
                          className="mr-1.5 size-3.5"
                        />
                      )}
                      {oauthProviderLabel(provider.id)}
                    </Button>
                  );
                })}
              </div>
              <div className="text-[11px] text-muted-foreground">
                {t("cloudNav.orEmailOtp")}
              </div>
            </div>
          )}

          {!otpSent ? (
            <form
              className="mt-3 flex max-w-md items-center gap-2"
              onSubmit={(e) => {
                e.preventDefault();
                if (!loginEmail.trim() || startOtpMutation.isPending) return;
                startOtpMutation.mutate();
              }}
            >
              <Input
                type="email"
                placeholder={t("cloudNav.emailPlaceholder")}
                value={loginEmail}
                onChange={(e) => setLoginEmail(e.target.value)}
                disabled={startOtpMutation.isPending}
                className="bg-background"
              />
              <Button
                type="submit"
                size="sm"
                disabled={!loginEmail.trim() || startOtpMutation.isPending}
              >
                {startOtpMutation.isPending
                  ? t("cloudNav.sendingCode")
                  : t("cloudNav.emailContinue")}
              </Button>
            </form>
          ) : (
            <div className="mt-3 max-w-md space-y-2">
              <form
                className="flex items-center gap-2"
                onSubmit={(e) => {
                  e.preventDefault();
                  if (!loginCode.trim() || verifyOtpMutation.isPending) return;
                  verifyOtpMutation.mutate();
                }}
              >
                <Input
                  inputMode="numeric"
                  className="bg-background font-mono tracking-widest"
                  placeholder={t("cloudNav.otpPlaceholder")}
                  value={loginCode}
                  onChange={(e) => setLoginCode(e.target.value)}
                  disabled={verifyOtpMutation.isPending}
                  autoFocus
                />
                <Button
                  type="submit"
                  size="sm"
                  disabled={!loginCode.trim() || verifyOtpMutation.isPending}
                >
                  {verifyOtpMutation.isPending
                    ? t("cloudNav.verifying")
                    : t("cloudNav.verifySignIn")}
                </Button>
              </form>
              <div className="flex items-center gap-3 text-xs text-muted-foreground">
                <button
                  type="button"
                  className="hover:text-foreground hover:underline"
                  onClick={() => {
                    setOtpSent(false);
                    setLoginCode("");
                  }}
                >
                  {t("cloudNav.changeEmail")}
                </button>
                <button
                  type="button"
                  className="hover:text-foreground hover:underline"
                  disabled={startOtpMutation.isPending}
                  onClick={() => startOtpMutation.mutate()}
                >
                  {t("cloudNav.resend")}
                </button>
              </div>
            </div>
          )}

          <div className="mt-4 border-t border-[var(--surface-border)] pt-3">
            <button
              type="button"
              className="text-xs text-muted-foreground transition-colors hover:text-foreground"
              onClick={() => setShowAdvanced((v) => !v)}
            >
              {showAdvanced
                ? t("cloudAccount.hideAdvancedOrigin")
                : t("cloudAccount.showAdvancedOrigin")}
            </button>
            {showAdvanced && (
              <div className="mt-2 max-w-md space-y-1">
                <Input
                  placeholder="https://api.lever.wang"
                  value={customControlPlane}
                  onChange={(e) => setCustomControlPlane(e.target.value)}
                  className="bg-background font-mono text-xs"
                />
                <p className="text-[11px] text-muted-foreground">
                  {t("cloudAccount.advancedOriginHint")}
                </p>
              </div>
            )}
          </div>
        </div>
      </div>
    );
  }

  return (
    <div className="flex flex-col gap-6">
      {pageHeader}

      {/* Unified Identity Card (panel-surface aligned with Settings rhythm) */}
      <div className="panel-surface px-5 py-4">
        <div className="flex flex-wrap items-center gap-4">
          <button
            type="button"
            className="group relative rounded-full outline-none focus:outline-none focus-visible:outline-none"
            title={t("cloudAccount.editProfileAction")}
            aria-label={t("cloudAccount.editProfileAction")}
            onClick={() => setEditProfileOpen(true)}
          >
            <AccountAvatar
              displayName={cloud?.displayName}
              email={cloud?.email}
              avatar={cloud?.avatar}
              size="lg"
              className="size-11 text-[17px] transition-transform group-hover:scale-[1.03]"
            />
            <span
              className="pointer-events-none absolute inset-0 flex items-center justify-center rounded-full bg-black/45 text-white opacity-0 transition-opacity group-hover:opacity-100 group-focus-visible:opacity-100"
              aria-hidden="true"
            >
              <Pencil className="size-3.5" />
            </span>
          </button>

          <div className="min-w-0 flex-1 space-y-1">
            <div className="flex flex-wrap items-center gap-2">
              <span className="truncate text-base font-semibold tracking-tight text-foreground">
                {resolvedName}
              </span>
              {entitlements?.plan && (
                <Badge
                  variant="secondary"
                  className="h-[19px] px-1.5 text-[10.5px] uppercase"
                >
                  {entitlements.plan}
                </Badge>
              )}
            </div>

            <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1 text-xs text-muted-foreground">
              {cloud?.email && (
                <button
                  type="button"
                  className="-ml-1 inline-flex items-center gap-1 rounded px-1 py-0.5 transition-colors hover:bg-control-hover hover:text-foreground focus-visible:bg-control-focus focus-visible:text-foreground"
                  title={t("cloudNav.copyEmail")}
                  onClick={() =>
                    void handleCopy(
                      cloud.email!,
                      t("cloudNav.emailCopied", { email: cloud.email }),
                    )
                  }
                >
                  <span className="truncate">{cloud.email}</span>
                  <Copy className="size-3 opacity-70" />
                </button>
              )}
              {formattedCreatedAt && (
                <>
                  {cloud?.email && <span className="opacity-45">·</span>}
                  <span>
                    {t("cloudAccount.memberSince", {
                      date: formattedCreatedAt,
                    })}
                  </span>
                </>
              )}
              {shortAccountId && cloud?.accountId && (
                <>
                  <span className="opacity-45">·</span>
                  <button
                    type="button"
                    className="inline-flex h-[20px] items-center gap-1 rounded-[5px] bg-control-hover px-1.5 font-mono text-[11px] text-muted-foreground transition-colors hover:bg-control-selected hover:text-foreground focus-visible:bg-control-focus focus-visible:text-foreground"
                    title={cloud.accountId}
                    onClick={() =>
                      void handleCopy(
                        cloud.accountId!,
                        t("cloudAccount.accountIdCopied"),
                      )
                    }
                  >
                    <span>{shortAccountId}</span>
                    <Copy className="size-2.5 opacity-75" />
                  </button>
                </>
              )}
            </div>
          </div>

          <Button
            type="button"
            size="sm"
            variant="outline"
            onClick={() => setEditProfileOpen(true)}
          >
            <Pencil data-icon="inline-start" />
            {t("cloudAccount.editProfileAction")}
          </Button>
        </div>
      </div>

      {/* Contextual guidance banners */}
      {showPrivateRelayHint && (
        <div className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-[var(--surface-border)] bg-[var(--panel-background)] px-4 py-2.5 text-xs">
          <span className="text-muted-foreground">
            {t("cloudAccount.privateRelayHint")}
          </span>
          <div className="flex items-center gap-1.5">
            <Button
              type="button"
              size="sm"
              variant="outline"
              onClick={() => setEditProfileOpen(true)}
            >
              {t("cloudAccount.setNicknameNow")}
            </Button>
            <Button
              type="button"
              size="sm"
              variant="ghost"
              onClick={() => setChangeEmailOpen(true)}
            >
              {t("cloudAccount.bindRegularEmail")}
            </Button>
          </div>
        </div>
      )}

      {visualState === "pending" && (
        <div className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-[color-mix(in_srgb,var(--status-attention)_28%,transparent)] bg-[color-mix(in_srgb,var(--status-attention)_10%,transparent)] px-4 py-2.5 text-xs">
          <span className="flex items-center gap-2 text-foreground">
            <AlertTriangle className="size-3.5 shrink-0 text-[var(--status-attention)]" />
            {t("cloudNav.pendingBanner")}
          </span>
          {onOpenRemoteDevices && (
            <Button
              type="button"
              size="sm"
              variant="outline"
              onClick={onOpenRemoteDevices}
            >
              {t("cloudNav.goEndorse")}
            </Button>
          )}
        </div>
      )}

      {visualState === "error" && (cloud?.sessionExpired || cloud?.error) && (
        <div className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-destructive/30 bg-destructive/6 px-4 py-2.5 text-xs">
          <span className="text-foreground">
            {cloud?.sessionExpired
              ? t("cloudAccount.sessionExpiredBanner")
              : t("cloudAccount.offlineCachedHint", { error: cloud?.error ?? "" })}
          </span>
          {cloud?.sessionExpired ? (
            <Button
              type="button"
              size="sm"
              variant="outline"
              disabled={cloudActionMutation.isPending}
              onClick={() =>
                cloudActionMutation.mutate({ action: "cloud_logout" })
              }
            >
              {t("cloudNav.signOut")}
            </Button>
          ) : (
            <Button
              type="button"
              size="sm"
              variant="outline"
              disabled={isSyncing}
              onClick={() =>
                cloudActionMutation.mutate({ action: "cloud_reconnect" })
              }
            >
              {t("cloudNav.reconnect")}
            </Button>
          )}
        </div>
      )}

      {/* Group 1: Plan & Quota (3-column structured metric card) */}
      {entitlements && (
        <section className="settings-section" aria-labelledby="account-plan-heading">
          <div className="settings-section-heading">
            <h3 id="account-plan-heading">{t("cloudAccount.planGroup")}</h3>
          </div>

          <div className="panel-surface overflow-hidden">
            <div className="flex flex-wrap items-center justify-between gap-3.5 px-5 py-4">
              <div className="min-w-0 flex-1 space-y-1">
                <div className="flex flex-wrap items-center gap-2 text-[14px] font-medium text-foreground">
                  <span>Lever Cloud {formattedPlanName}</span>
                  {planTierBadge && (
                    <Badge
                      variant="secondary"
                      className="h-[19px] px-1.5 text-[10.5px] font-medium"
                    >
                      {planTierBadge}
                    </Badge>
                  )}
                </div>
                <p className="text-xs leading-relaxed text-muted-foreground">
                  {t("cloudAccount.planQuotaNote")}
                </p>
              </div>

              <div className="flex flex-wrap items-center gap-2">
                {canShowCloudUpgrade(entitlements) && (
                  <Button
                    type="button"
                    size="sm"
                    disabled={cloudActionMutation.isPending}
                    onClick={() =>
                      cloudActionMutation.mutate({
                        action: "cloud_checkout",
                        cloud: { plan: "pro" },
                      })
                    }
                  >
                    <ExternalLink data-icon="inline-start" />
                    {t("cloudNav.upgradePro")}
                  </Button>
                )}
                {canShowCloudMaxUpgrade(entitlements) && (
                  <Button
                    type="button"
                    size="sm"
                    variant={canShowCloudUpgrade(entitlements) ? "outline" : "default"}
                    disabled={cloudActionMutation.isPending}
                    onClick={() =>
                      cloudActionMutation.mutate({
                        action: "cloud_checkout",
                        cloud: { plan: "max" },
                      })
                    }
                  >
                    <ExternalLink data-icon="inline-start" />
                    {t("cloudNav.upgradeMax")}
                  </Button>
                )}
                {canShowCloudBillingPortal(entitlements) && (
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    disabled={cloudActionMutation.isPending}
                    onClick={() =>
                      cloudActionMutation.mutate({ action: "cloud_portal" })
                    }
                  >
                    <ExternalLink data-icon="inline-start" />
                    {t("cloudNav.manageBilling")}
                  </Button>
                )}
              </div>
            </div>

            {quotaExceeded && (
              <div className="border-t border-(--surface-border) bg-(--status-attention)/10 px-5 py-2.5 text-xs leading-relaxed text-(--status-attention)">
                {t("cloudAccount.planQuotaExceededHint")}
              </div>
            )}

            <div className="account-quota-grid">
              <div className="account-quota-metric">
                <span className="text-[11.5px] font-medium text-muted-foreground">
                  {t("cloudAccount.quotaRelayTraffic")}
                </span>
                {unmeteredRelay ? (
                  <>
                    <div className="flex items-baseline gap-1.5 text-[15px] font-semibold tracking-tight text-foreground">
                      <span>{t("cloudAccount.quotaUnmetered")}</span>
                    </div>
                    <span className="text-[11px] text-muted-foreground">
                      {t("cloudAccount.quotaUnmeteredDesc")}
                    </span>
                  </>
                ) : (
                  <>
                    <div className="flex items-baseline gap-1 text-[15px] font-semibold tracking-tight text-foreground tabular-nums">
                      <span>{formatCloudBytes(usedBytes)}</span>
                      <span className="text-xs font-normal text-muted-foreground">
                        / {formatCloudBytes(entitlements.monthlyRelayBytes)}
                      </span>
                    </div>
                    <div className="h-1 overflow-hidden rounded-full bg-control-selected">
                      <div
                        className="h-full rounded-full bg-foreground/72 transition-all"
                        style={{
                          width: `${Math.max(usedBytes > 0 ? 4 : 0, usagePercent)}%`,
                        }}
                      />
                    </div>
                  </>
                )}
              </div>

              <div className="account-quota-metric">
                <span className="text-[11.5px] font-medium text-muted-foreground">
                  {t("cloudAccount.quotaHostsLabel")}
                </span>
                <div className="flex items-baseline gap-1 text-[15px] font-semibold tracking-tight text-foreground tabular-nums">
                  <span>{onlineHosts}</span>
                  <span className="text-xs font-normal text-muted-foreground">
                    {t("cloudAccount.quotaCountOf", {
                      max: entitlements.maxOnlineHosts,
                    })}
                  </span>
                </div>
                <div className="h-1 overflow-hidden rounded-full bg-control-selected">
                  <div
                    className="h-full rounded-full bg-foreground/72 transition-all"
                    style={{ width: `${hostPercent}%` }}
                  />
                </div>
              </div>

              <div className="account-quota-metric">
                <span className="text-[11.5px] font-medium text-muted-foreground">
                  {t("cloudAccount.quotaDevicesLabel")}
                </span>
                <div className="flex items-baseline gap-1 text-[15px] font-semibold tracking-tight text-foreground tabular-nums">
                  <span>{devices.length}</span>
                  <span className="text-xs font-normal text-muted-foreground">
                    {unlimitedDevices
                      ? `/ ${t("cloudAccount.quotaUnlimited")}`
                      : t("cloudAccount.quotaCountOf", {
                          max: entitlements.maxDevices,
                        })}
                  </span>
                </div>
                {!unlimitedDevices && (
                  <div className="h-1 overflow-hidden rounded-full bg-control-selected">
                    <div
                      className="h-full rounded-full bg-foreground/72 transition-all"
                      style={{ width: `${devicePercent}%` }}
                    />
                  </div>
                )}
              </div>
            </div>
          </div>
        </section>
      )}

      {!cloud?.ephemeral && (
        <section className="settings-section" aria-labelledby="account-referral-heading">
          <div className="settings-section-heading">
            <h3 id="account-referral-heading">{t("cloudReferral.groupTitle")}</h3>
          </div>
          <CloudReferralCard
            summary={referralsQuery.data}
            loading={referralsQuery.isLoading}
            isClaiming={claimReferralMutation.isPending}
            onClaim={async (code) => {
              await claimReferralMutation.mutateAsync(code);
            }}
          />
        </section>
      )}

      {/* Group 2: Security & Account Actions (low-frequency sign-in channels & sessions tucked into tertiary dialog) */}
      <SettingsGroup title={t("cloudAccount.actionsGroup")}>
        <SettingsRow
          title={t("cloudAccount.securityGroup")}
          description={t("cloudAccount.securityEntryDesc")}
        >
          <Button
            type="button"
            size="sm"
            variant="outline"
            onClick={() => setSecurityDialogOpen(true)}
          >
            <ShieldCheck data-icon="inline-start" />
            {t("cloudAccount.manageSecurityBtn")}
          </Button>
        </SettingsRow>
        <SettingsRow
          title={t("cloudNav.signOut")}
          description={t("cloudAccount.signOutDescription")}
        >
          <Button
            type="button"
            size="sm"
            variant="outline"
            disabled={cloudActionMutation.isPending}
            onClick={() =>
              cloudActionMutation.mutate({ action: "cloud_logout" })
            }
          >
            <LogOut data-icon="inline-start" />
            {t("cloudNav.signOut")}
          </Button>
        </SettingsRow>

        <SettingsRow
          title={
            <span className="text-destructive">
              {t("cloudAccount.permanentDeleteTitle")}
            </span>
          }
          description={t("cloudAccount.permanentDeleteDesc")}
        >
          <Button
            type="button"
            size="sm"
            variant="outline"
            className="border-destructive/35 text-destructive hover:bg-destructive/10 hover:text-destructive"
            onClick={() => setDeleteDialogOpen(true)}
          >
            {t("cloudAccount.deleteAccountBtn")}
          </Button>
        </SettingsRow>
      </SettingsGroup>

      {/* Dialogs */}
      <Dialog open={securityDialogOpen} onOpenChange={setSecurityDialogOpen}>
        <DialogContent className="max-h-[82vh] max-w-xl overflow-y-auto">
          <DialogHeader>
            <DialogTitle>{t("cloudAccount.securityGroup")}</DialogTitle>
            <DialogDescription>
              {t("cloudAccount.securityEntryDesc")}
            </DialogDescription>
          </DialogHeader>

          {securityQuery.isPending && !securityQuery.data ? (
            <div className="flex items-center justify-center gap-2 py-8 text-xs text-muted-foreground">
              <Loader2 className="size-4 animate-spin" />
              <span>{t("cloudAccount.securityLoading")}</span>
            </div>
          ) : (
            <div className="flex flex-col gap-5 pt-1">
              <section className="settings-section" aria-labelledby="dialog-methods-heading">
                <div className="settings-section-heading">
                  <h3 id="dialog-methods-heading">
                    {t("cloudAccount.loginMethodsGroup")}
                  </h3>
                  {securityCloud?.freshPrimaryAuth ? (
                    <span className="inline-flex items-center gap-1 rounded-md bg-[color-mix(in_srgb,var(--status-positive)_12%,transparent)] px-2 py-0.5 text-[11px] font-medium text-[var(--status-positive)]">
                      <CheckCircle2 className="size-3" />
                      {t("cloudAccount.freshAuthActive")}
                    </span>
                  ) : (
                    <span className="text-xs text-muted-foreground">
                      {t("cloudAccount.reauthAutoHint")}
                    </span>
                  )}
                </div>

                <FieldGroup className="settings-group panel-surface">
                  <SettingsRow
                    title={
                      <span className="flex items-center gap-3">
                        <span className="account-method-icon" aria-hidden="true">
                          <Mail className="size-4 text-foreground/85" />
                        </span>
                        <span className="min-w-0">
                          <span className="flex flex-wrap items-center gap-1.5">
                            <span>{t("cloudAccount.emailProviderLabel")}</span>
                            {hasEmailIdentity && (
                              <Badge
                                variant="secondary"
                                className="h-[19px] px-1.5 text-[10.5px] font-medium"
                              >
                                {t("cloudAccount.primaryEmailBadge")}
                              </Badge>
                            )}
                          </span>
                          <span className="mt-0.5 block text-xs font-normal text-muted-foreground">
                            {hasEmailIdentity
                              ? emailIdentity?.email ||
                                cloud?.email ||
                                t("cloudAccount.noEmailYet")
                              : t("cloudAccount.linkEmailRowHint")}
                          </span>
                        </span>
                      </span>
                    }
                  >
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      onClick={() => setChangeEmailOpen(true)}
                    >
                      {hasEmailIdentity
                        ? t("cloudAccount.changeEmailBtn")
                        : t("cloudAccount.linkEmailBtn")}
                    </Button>
                  </SettingsRow>

                  {oauthMethodIds.map((providerId) => {
                    const linked = identityByProvider.get(providerId);
                    const canUnlink = identities.length > 1;
                    const unlinking = unlinkingProvider === providerId;
                    const linkingBusy =
                      startingOAuthProvider === providerId ||
                      (pendingOAuth?.intent === "link" &&
                        pendingOAuth.provider === providerId);
                    const label = oauthProviderLabel(providerId);

                    return (
                      <SettingsRow
                        key={providerId}
                        title={
                          <span className="flex items-center gap-3">
                            <span className="account-method-icon" aria-hidden="true">
                              <OAuthProviderIcon
                                provider={providerId}
                                className="size-4"
                              />
                            </span>
                            <span className="min-w-0">
                              <span className="flex flex-wrap items-center gap-1.5">
                                <span>{label}</span>
                                {linked && (
                                  <Badge
                                    variant="secondary"
                                    className="h-[19px] bg-[color-mix(in_srgb,var(--status-positive)_12%,transparent)] px-1.5 text-[10.5px] font-medium text-[var(--status-positive)]"
                                  >
                                    {t("cloudAccount.linkedBadge")}
                                  </Badge>
                                )}
                              </span>
                              <span className="mt-0.5 block text-xs font-normal text-muted-foreground">
                                {linked
                                  ? [
                                      linked.email,
                                      t("cloudAccount.linkedOneClickHint"),
                                    ]
                                      .filter(Boolean)
                                      .join(" · ")
                                  : t("cloudAccount.unlinkedOAuthHint")}
                              </span>
                            </span>
                          </span>
                        }
                      >
                        {linked ? (
                          <Button
                            type="button"
                            size="sm"
                            variant="ghost"
                            disabled={!canUnlink || unlinking}
                            title={
                              canUnlink
                                ? t("cloudAccount.unlinkMethodTitle", {
                                    provider: label,
                                  })
                                : t("cloudAccount.linkedMethodsDescription")
                            }
                            onClick={() => void handleUnlinkIdentity(providerId)}
                          >
                            {unlinking && (
                              <Loader2 className="mr-1.5 size-3.5 animate-spin" />
                            )}
                            {t("cloudAccount.unlinkBtn")}
                          </Button>
                        ) : (
                          <Button
                            type="button"
                            size="sm"
                            variant="outline"
                            disabled={
                              Boolean(startingOAuthProvider) ||
                              Boolean(pendingOAuth)
                            }
                            onClick={() => void startOAuth(providerId, "link")}
                          >
                            {linkingBusy && (
                              <Loader2 className="mr-1.5 size-3.5 animate-spin" />
                            )}
                            {t("cloudAccount.linkBtn")}
                          </Button>
                        )}
                      </SettingsRow>
                    );
                  })}

                  {pendingOAuth && pendingOAuth.intent === "link" && (
                    <div className="border-t border-[var(--surface-border)] py-3">
                      <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-[var(--surface-border)] bg-background px-3 py-2 text-xs">
                        <span className="flex items-center gap-2 text-foreground">
                          <Loader2 className="size-3.5 animate-spin text-muted-foreground" />
                          {t("cloudNav.oauthWaiting", {
                            provider: oauthProviderLabel(pendingOAuth.provider),
                          })}
                        </span>
                        <div className="flex items-center gap-1.5">
                          <Button
                            type="button"
                            size="sm"
                            variant="outline"
                            onClick={() => {
                              try {
                                openSafeExternalUrl(pendingOAuth.authUrl);
                              } catch (err) {
                                toast.error(
                                  err instanceof Error
                                    ? err.message
                                    : String(err),
                                );
                              }
                            }}
                          >
                            {t("cloudNav.oauthOpenBrowser")}
                          </Button>
                          <Button
                            type="button"
                            size="sm"
                            variant="ghost"
                            onClick={() => setPendingOAuth(null)}
                          >
                            {t("cloudNav.oauthCancel")}
                          </Button>
                        </div>
                      </div>
                    </div>
                  )}
                </FieldGroup>
              </section>

              <section className="settings-section" aria-labelledby="dialog-sessions-heading">
                <div className="settings-section-heading">
                  <div className="flex items-center gap-2">
                    <h3 id="dialog-sessions-heading">
                      {t("cloudAccount.sessionsGroup")}
                    </h3>
                    {sessions.length > 0 && (
                      <span className="inline-flex h-5 items-center rounded-full bg-control-hover px-2 text-[11px] font-medium text-muted-foreground tabular-nums">
                        {sessions.length}
                      </span>
                    )}
                  </div>
                  {otherSessionCount > 0 ? (
                    <Button
                      type="button"
                      size="xs"
                      variant="ghost"
                      disabled={revokingOthers}
                      onClick={() => void handleRevokeOtherSessions()}
                    >
                      {revokingOthers && (
                        <Loader2 className="mr-1 size-3 animate-spin" />
                      )}
                      {t("cloudAccount.revokeOthersBtn", {
                        count: otherSessionCount,
                      })}
                    </Button>
                  ) : sessions.length > 0 ? (
                    <span className="text-xs text-muted-foreground">
                      {t("cloudAccount.onlyCurrentSession")}
                    </span>
                  ) : null}
                </div>

                <FieldGroup className="settings-group panel-surface">
                  {sessions.length === 0 ? (
                    <div className="py-4 text-xs text-muted-foreground">
                      <div className="font-medium text-foreground">
                        {t("cloudAccount.noSessionsTitle")}
                      </div>
                      <div className="mt-0.5">
                        {t("cloudAccount.noSessionsDescription")}
                      </div>
                    </div>
                  ) : (
                    sessions.map((s) => {
                      const label = formatSessionLabel(
                        s,
                        t("cloudAccount.unknownClient"),
                      );
                      const createdStr = new Date(s.createdAt).toLocaleDateString(
                        i18n.resolvedLanguage,
                      );
                      const expiresStr = new Date(
                        s.refreshExpiresAt,
                      ).toLocaleDateString(i18n.resolvedLanguage);
                      return (
                        <SettingsRow
                          key={s.id}
                          title={
                            <span className="flex items-center gap-3">
                              <span
                                className="account-method-icon"
                                aria-hidden="true"
                              >
                                {sessionIcon(s.devicePlatform)}
                              </span>
                              <span className="min-w-0">
                                <span className="flex flex-wrap items-center gap-1.5">
                                  <span className="truncate">{label}</span>
                                  {s.current && (
                                    <Badge
                                      variant="secondary"
                                      className="h-[19px] px-1.5 text-[10.5px]"
                                    >
                                      {t("cloudAccount.currentSessionBadge")}
                                    </Badge>
                                  )}
                                  {s.ephemeral && (
                                    <Badge
                                      variant="outline"
                                      className="h-[19px] px-1.5 text-[10.5px]"
                                    >
                                      {t("cloudAccount.ephemeralSessionBadge")}
                                    </Badge>
                                  )}
                                </span>
                                <span className="mt-0.5 block text-xs font-normal text-muted-foreground tabular-nums">
                                  {t("cloudAccount.sessionMeta", {
                                    created: createdStr,
                                    expires: expiresStr,
                                  })}
                                </span>
                              </span>
                            </span>
                          }
                        >
                          {!s.current && (
                            <Button
                              type="button"
                              size="sm"
                              variant="ghost"
                              disabled={busySessionId === s.id || revokingOthers}
                              onClick={() => void handleRevokeSession(s.id)}
                            >
                              {busySessionId === s.id && (
                                <Loader2 className="mr-1.5 size-3 animate-spin" />
                              )}
                              {t("cloudAccount.signOutSessionBtn")}
                            </Button>
                          )}
                        </SettingsRow>
                      );
                    })
                  )}
                </FieldGroup>
              </section>
            </div>
          )}
        </DialogContent>
      </Dialog>

      <EditProfileDialog
        open={editProfileOpen}
        onOpenChange={setEditProfileOpen}
        displayName={cloud?.displayName}
        email={cloud?.email}
        avatar={cloud?.avatar}
        onSave={handleSaveProfile}
      />

      <ChangeEmailDialog
        open={changeEmailOpen}
        onOpenChange={setChangeEmailOpen}
        currentEmail={cloud?.email}
        hasEmailIdentity={hasEmailIdentity}
        onStartChange={async (newEmail) => {
          await api("/remote", {
            action: "cloud_email_change_start",
            cloud: { email: newEmail },
          });
        }}
        onConfirmChange={async (newEmail, code) => {
          await api("/remote", {
            action: "cloud_email_change_confirm",
            cloud: { email: newEmail, code },
          });
          invalidateAll();
        }}
        onReauthRequired={(retry) => triggerStepUpReauth(retry)}
      />

      <DeleteAccountDialog
        open={deleteDialogOpen}
        onOpenChange={setDeleteDialogOpen}
        email={cloud?.email}
        plan={entitlements?.plan}
        onDelete={async () => {
          await api("/remote", { action: "cloud_delete_account" });
          invalidateAll();
        }}
        onReauthRequired={(retry) => triggerStepUpReauth(retry)}
      />

      <StepUpReauthDialog
        open={reauthOpen}
        onOpenChange={(open) => {
          setReauthOpen(open);
          if (!open) {
            pendingRetryRef.current = null;
          }
        }}
        email={cloud?.email}
        identities={identities}
        pendingOAuthProvider={
          pendingOAuth?.intent === "reauth" ? pendingOAuth.provider : null
        }
        onStartEmailReauth={() =>
          api<{ email?: string; expiresIn: number }>("/remote", {
            action: "cloud_reauth_email_start",
          })
        }
        onVerifyEmailReauth={async (code) => {
          await api("/remote", {
            action: "cloud_reauth_email_verify",
            cloud: { code },
          });
        }}
        onStartOAuthReauth={async (provider) => {
          await startOAuth(provider, "reauth");
        }}
        onVerified={runPendingRetry}
      />
    </div>
  );
}
