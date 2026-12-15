import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import {
  AlertTriangle,
  ArrowUpRight,
  CheckCircle2,
  Cloud,
  Copy,
  ExternalLink,
  Laptop,
  Loader2,
  LogOut,
  Mail,
  Monitor,
  Pencil,
  RefreshCw,
  ShieldCheck,
  Smartphone,
  Trash2,
  X,
} from "lucide-react";
import { toast } from "sonner";
import { api } from "@/api/client";
import {
  OAuthProviderIcon,
  oauthProviderLabel,
} from "@/cloud/OAuthProviderButtons";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  SettingsGroup,
  SettingsRow,
} from "@/features/settings/SettingsControls";
import { copyTextToClipboard } from "@/lib/clipboard";
import { AccountAvatar } from "./AccountAvatar";
import {
  ChangeEmailDialog,
  DeleteAccountDialog,
  EditProfileDialog,
  StepUpReauthDialog,
} from "./AccountDialogs";
import {
  CLOUD_STATUS_QUERY_KEY,
  accountDisplayName,
  activeCloudDevices,
  canShowCloudBillingPortal,
  canShowCloudUpgrade,
  cloudUsagePercent,
  cloudUsedBytes,
  deriveCloudVisualState,
  formatCloudBytes,
  formatSessionLabel,
  isCustomDisplayName,
  isPrivateRelayEmail,
  isReauthRequiredError,
  type CloudAccountAvatar,
  type CloudAuthProvidersResponse,
  type CloudStatus,
  type PendingDesktopOAuth,
} from "./cloudStatusModel";

export function AccountSettingsSection({
  visible,
  openEditProfileNonce,
  onOpenRemoteDevices,
}: {
  visible: boolean;
  openEditProfileNonce?: number;
  onOpenRemoteDevices?: () => void;
}) {
  const { t, i18n } = useTranslation();
  const qc = useQueryClient();

  const cloudQuery = useQuery({
    queryKey: CLOUD_STATUS_QUERY_KEY,
    enabled: visible,
    queryFn: () => api<CloudStatus>("/remote", { action: "cloud_status" }),
    refetchInterval: visible ? 15_000 : false,
    staleTime: 5_000,
    retry: false,
  });

  const cloud = cloudQuery.data;
  const visualState = deriveCloudVisualState(cloud);
  const signedIn = visualState !== "signed-out";

  // Sign-in form state (when signed out)
  const [loginEmail, setLoginEmail] = useState("");
  const [loginCode, setLoginCode] = useState("");
  const [otpSent, setOtpSent] = useState(false);
  const [showAdvanced, setShowAdvanced] = useState(false);
  const [customControlPlane, setCustomControlPlane] = useState("");

  // Dialogs & OAuth state
  const [editProfileOpen, setEditProfileOpen] = useState(false);
  const [changeEmailOpen, setChangeEmailOpen] = useState(false);
  const [deleteDialogOpen, setDeleteDialogOpen] = useState(false);
  const [reauthOpen, setReauthOpen] = useState(false);
  const pendingRetryRef = useRef<(() => Promise<void>) | null>(null);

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
    enabled: visible,
    queryFn: () =>
      api<CloudAuthProvidersResponse>("/remote", {
        action: "cloud_providers",
        cloud: effectiveControlPlaneUrl
          ? { controlPlaneUrl: effectiveControlPlaneUrl }
          : undefined,
      }),
    staleTime: 60_000,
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
      setPendingOAuth({
        provider: res.provider || provider,
        intent,
        loginId: res.loginId,
        pollSecret: res.pollSecret,
        codeVerifier: res.codeVerifier,
        authUrl: res.authUrl,
        controlPlaneUrl: res.controlPlaneUrl || cloud?.controlPlaneUrl || "",
        expiresAt: res.expiresAt,
      });
      window.open(res.authUrl, "_blank", "noopener,noreferrer");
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
      } else if (action === "cloud_logout") {
        setPendingOAuth(null);
        setOtpSent(false);
        setLoginCode("");
        toast.success(t("cloudNav.signedOutToast"));
      } else if (action === "cloud_checkout" || action === "cloud_portal") {
        const url = typeof res?.url === "string" ? res.url : "";
        if (url) window.open(url, "_blank", "noopener,noreferrer");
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
  const identities = cloud?.identities ?? [];
  const hasEmailIdentity = identities.some((id) => id.provider === "email");
  const linkedProviderSet = new Set(identities.map((id) => id.provider));
  const linkableOAuth = oauthProviders.filter(
    (p) => !linkedProviderSet.has(p.id),
  );
  const sessions = cloud?.sessions ?? [];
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
  const isSyncing =
    cloudActionMutation.isPending &&
    cloudActionMutation.variables?.action === "cloud_sync";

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
      return <Smartphone className="size-3.5 text-muted-foreground" />;
    }
    if (p === "web" || p === "web_ephemeral") {
      return <Cloud className="size-3.5 text-muted-foreground" />;
    }
    return <Laptop className="size-3.5 text-muted-foreground" />;
  };

  if (!signedIn) {
    return (
      <div className="space-y-4">
        <div className="rounded-xl border border-border/80 bg-card p-5">
          <div className="flex items-start gap-3.5">
            <span className="inline-flex size-10 shrink-0 items-center justify-center rounded-xl border border-border/80 bg-muted/40 text-foreground">
              <Cloud className="size-5" />
            </span>
            <div className="min-w-0 flex-1 space-y-1">
              <div className="flex flex-wrap items-center gap-2">
                <h3 className="text-sm font-semibold text-foreground">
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
            <div className="mt-4 flex flex-wrap items-center justify-between gap-2 rounded-lg border border-border bg-muted/40 px-3 py-2 text-xs">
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
                  onClick={() =>
                    window.open(
                      pendingOAuth.authUrl,
                      "_blank",
                      "noopener,noreferrer",
                    )
                  }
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
                  className="font-mono tracking-widest"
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

          <div className="mt-4 border-t border-border/60 pt-3">
            <button
              type="button"
              className="text-xs text-muted-foreground hover:text-foreground"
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
    <div className="space-y-5">
      {/* Profile Hero Card */}
      <div className="account-hero-card">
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
              editable
              className="transition-transform group-hover:scale-[1.03]"
            />
          </button>

          <div className="min-w-0 flex-1 space-y-1">
            <div className="flex flex-wrap items-center gap-2">
              <span className="truncate text-base font-semibold tracking-tight text-foreground">
                {resolvedName}
              </span>
              {!hasCustomName && (
                <Badge variant="secondary" className="text-[10.5px] font-normal">
                  {t("cloudAccount.defaultNameBadge")}
                </Badge>
              )}
              {entitlements?.plan && (
                <Badge variant="outline" className="text-[10.5px] uppercase">
                  {entitlements.plan}
                </Badge>
              )}
              {cloud?.freshPrimaryAuth && (
                <span className="inline-flex items-center gap-1 rounded-md bg-emerald-500/10 px-1.5 py-0.5 text-[10.5px] font-medium text-emerald-600 dark:text-emerald-400">
                  <CheckCircle2 className="size-3" />
                  {t("cloudAccount.freshAuthActive")}
                </span>
              )}
            </div>

            {cloud?.email && (
              <div className="flex flex-wrap items-center gap-x-2 gap-y-0.5 text-xs text-muted-foreground">
                <button
                  type="button"
                  className="inline-flex items-center gap-1 rounded px-1 -ml-1 py-0.5 transition-colors hover:bg-accent hover:text-foreground"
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
              </div>
            )}

            <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-[11px] text-muted-foreground">
              {formattedCreatedAt && (
                <span>
                  {t("cloudAccount.memberSince", { date: formattedCreatedAt })}
                </span>
              )}
              {shortAccountId && cloud?.accountId && (
                <button
                  type="button"
                  className="inline-flex items-center gap-1 font-mono transition-colors hover:text-foreground"
                  title={cloud.accountId}
                  onClick={() =>
                    void handleCopy(
                      cloud.accountId!,
                      t("cloudAccount.accountIdCopied"),
                    )
                  }
                >
                  <span>ID: {shortAccountId}</span>
                  <Copy className="size-2.5 opacity-70" />
                </button>
              )}
            </div>
          </div>

          <div className="flex items-center gap-2">
            <Button
              type="button"
              size="sm"
              variant="outline"
              disabled={isSyncing}
              onClick={() =>
                cloudActionMutation.mutate({ action: "cloud_sync" })
              }
            >
              <RefreshCw
                className={
                  isSyncing ? "mr-1.5 size-3.5 animate-spin" : "mr-1.5 size-3.5"
                }
              />
              {isSyncing ? t("cloudNav.syncing") : t("cloudNav.syncNow")}
            </Button>
            <Button
              type="button"
              size="sm"
              onClick={() => setEditProfileOpen(true)}
            >
              <Pencil className="mr-1.5 size-3.5" />
              {t("cloudAccount.editProfileAction")}
            </Button>
          </div>
        </div>
      </div>

      {/* Contextual guidance banners */}
      {showPrivateRelayHint && (
        <div className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-border/80 bg-muted/35 px-3.5 py-2.5 text-xs">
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
        <div className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-amber-500/30 bg-amber-500/8 px-3.5 py-2.5 text-xs">
          <span className="flex items-center gap-2 text-foreground">
            <AlertTriangle className="size-3.5 shrink-0 text-amber-600 dark:text-amber-400" />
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

      {visualState === "error" && cloud?.error && (
        <div className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-destructive/30 bg-destructive/6 px-3.5 py-2.5 text-xs">
          <span className="text-foreground">
            {t("cloudAccount.offlineCachedHint", { error: cloud.error })}
          </span>
          <Button
            type="button"
            size="sm"
            variant="outline"
            disabled={isSyncing}
            onClick={() => cloudActionMutation.mutate({ action: "cloud_sync" })}
          >
            {t("cloudNav.reconnect")}
          </Button>
        </div>
      )}

      {/* Group 1: Sign-in & Security */}
      <SettingsGroup title={t("cloudAccount.securityGroup")}>
        <SettingsRow
          title={t("cloudAccount.primaryEmailRow")}
          description={
            hasEmailIdentity
              ? cloud?.email || t("cloudAccount.noEmailYet")
              : t("cloudAccount.linkEmailRowHint")
          }
        >
          <Button
            type="button"
            size="sm"
            variant="outline"
            onClick={() => setChangeEmailOpen(true)}
          >
            <Mail className="mr-1.5 size-3.5" />
            {hasEmailIdentity
              ? t("cloudAccount.changeEmailBtn")
              : t("cloudAccount.linkEmailBtn")}
          </Button>
        </SettingsRow>

        <SettingsRow
          title={t("cloudAccount.linkedMethodsRow")}
          description={t("cloudAccount.linkedMethodsDescription")}
        >
          <div className="flex flex-col items-end gap-2">
            {identities.length > 0 && (
              <div className="flex flex-wrap gap-1.5">
                {identities.map((id) => {
                  const canUnlink = identities.length > 1;
                  const unlinking = unlinkingProvider === id.provider;
                  return (
                    <span
                      key={id.provider}
                      className="inline-flex items-center gap-1.5 rounded-lg border border-border/80 bg-muted/35 px-2.5 py-1 text-xs text-foreground"
                    >
                      {id.provider === "email" ? (
                        <Mail className="size-3.5 text-muted-foreground" />
                      ) : (
                        <OAuthProviderIcon
                          provider={id.provider}
                          className="size-3.5"
                        />
                      )}
                      <span className="font-medium">
                        {id.provider === "email"
                          ? t("cloudAccount.emailProviderLabel")
                          : oauthProviderLabel(id.provider)}
                      </span>
                      {id.email && (
                        <span className="max-w-[180px] truncate text-muted-foreground">
                          {id.email}
                        </span>
                      )}
                      {canUnlink && (
                        <button
                          type="button"
                          className="ml-0.5 inline-flex size-4 items-center justify-center rounded text-muted-foreground transition-colors hover:bg-accent hover:text-foreground"
                          title={t("cloudAccount.unlinkMethodTitle", {
                            provider: oauthProviderLabel(id.provider),
                          })}
                          aria-label={t("cloudAccount.unlinkMethodTitle", {
                            provider: oauthProviderLabel(id.provider),
                          })}
                          disabled={unlinking}
                          onClick={() => void handleUnlinkIdentity(id.provider)}
                        >
                          {unlinking ? (
                            <Loader2 className="size-3 animate-spin" />
                          ) : (
                            <X className="size-3" />
                          )}
                        </button>
                      )}
                    </span>
                  );
                })}
              </div>
            )}

            {linkableOAuth.length > 0 && (
              <div className="flex flex-wrap gap-1.5">
                {linkableOAuth.map((provider) => {
                  const busy =
                    startingOAuthProvider === provider.id ||
                    (pendingOAuth?.intent === "link" &&
                      pendingOAuth.provider === provider.id);
                  return (
                    <Button
                      key={provider.id}
                      type="button"
                      size="sm"
                      variant="outline"
                      disabled={Boolean(startingOAuthProvider)}
                      onClick={() => void startOAuth(provider.id, "link")}
                    >
                      {busy ? (
                        <Loader2 className="mr-1.5 size-3.5 animate-spin" />
                      ) : (
                        <OAuthProviderIcon
                          provider={provider.id}
                          className="mr-1.5 size-3.5"
                        />
                      )}
                      {t("cloudAccount.linkProviderBtn", {
                        provider: oauthProviderLabel(provider.id),
                      })}
                    </Button>
                  );
                })}
              </div>
            )}

            {pendingOAuth && pendingOAuth.intent === "link" && (
              <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-border bg-muted/40 px-3 py-2 text-xs">
                <span className="flex items-center gap-2">
                  <Loader2 className="size-3.5 animate-spin" />
                  {t("cloudNav.oauthWaiting", {
                    provider: oauthProviderLabel(pendingOAuth.provider),
                  })}
                </span>
                <div className="flex items-center gap-1.5">
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    onClick={() =>
                      window.open(
                        pendingOAuth.authUrl,
                        "_blank",
                        "noopener,noreferrer",
                      )
                    }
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
          </div>
        </SettingsRow>

        <SettingsRow
          title={t("cloudAccount.reauthRowTitle")}
          description={
            cloud?.freshPrimaryAuth
              ? t("cloudAccount.reauthRowActiveDesc")
              : t("cloudAccount.reauthRowIdleDesc")
          }
        >
          {cloud?.freshPrimaryAuth ? (
            <Badge variant="secondary" className="gap-1 font-normal">
              <CheckCircle2 className="size-3 text-emerald-600 dark:text-emerald-400" />
              {t("cloudAccount.freshAuthActive")}
            </Badge>
          ) : (
            <Button
              type="button"
              size="sm"
              variant="outline"
              onClick={() => triggerStepUpReauth()}
            >
              <ShieldCheck className="mr-1.5 size-3.5" />
              {t("cloudAccount.verifyNowBtn")}
            </Button>
          )}
        </SettingsRow>
      </SettingsGroup>

      {/* Group 2: Active Sessions */}
      <SettingsGroup title={t("cloudAccount.sessionsGroup")}>
        {sessions.length === 0 ? (
          <div className="px-4 py-4 text-xs text-muted-foreground">
            <div className="font-medium text-foreground">
              {t("cloudAccount.noSessionsTitle")}
            </div>
            <div className="mt-0.5">{t("cloudAccount.noSessionsDescription")}</div>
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
            const expiresStr = new Date(s.refreshExpiresAt).toLocaleDateString(
              i18n.resolvedLanguage,
            );
            return (
              <SettingsRow
                key={s.id}
                title={
                  <span className="inline-flex flex-wrap items-center gap-1.5">
                    {sessionIcon(s.devicePlatform)}
                    <span>{label}</span>
                    {s.current && (
                      <Badge variant="secondary" className="text-[10.5px]">
                        {t("cloudAccount.currentSessionBadge")}
                      </Badge>
                    )}
                    {s.ephemeral && (
                      <Badge variant="outline" className="text-[10.5px]">
                        {t("cloudAccount.ephemeralSessionBadge")}
                      </Badge>
                    )}
                  </span>
                }
                description={t("cloudAccount.sessionMeta", {
                  created: createdStr,
                  expires: expiresStr,
                })}
              >
                {!s.current && (
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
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

        <SettingsRow
          title={
            otherSessionCount > 0
              ? t("cloudAccount.revokeOthersTitle")
              : t("cloudAccount.devicesDistinctionTitle")
          }
          description={t("cloudAccount.devicesDistinctionDesc")}
        >
          <div className="flex flex-wrap items-center gap-2">
            {onOpenRemoteDevices && (
              <Button
                type="button"
                size="sm"
                variant="ghost"
                onClick={onOpenRemoteDevices}
              >
                <Monitor className="mr-1.5 size-3.5" />
                {t("cloudAccount.manageDevicesLink")}
                <ArrowUpRight className="ml-1 size-3" />
              </Button>
            )}
            {otherSessionCount > 0 && (
              <Button
                type="button"
                size="sm"
                variant="outline"
                disabled={revokingOthers}
                onClick={() => void handleRevokeOtherSessions()}
              >
                {revokingOthers && (
                  <Loader2 className="mr-1.5 size-3.5 animate-spin" />
                )}
                {t("cloudAccount.revokeOthersBtn", {
                  count: otherSessionCount,
                })}
              </Button>
            )}
          </div>
        </SettingsRow>
      </SettingsGroup>

      {/* Group 3: Plan & Quota */}
      {entitlements && (
        <SettingsGroup title={t("cloudAccount.planGroup")}>
          <SettingsRow
            title={
              <span className="inline-flex items-center gap-2">
                <span>
                  {t("cloudAccount.planTierLabel", {
                    plan: entitlements.plan.toUpperCase(),
                  })}
                </span>
                <Badge variant="secondary" className="text-[10.5px] uppercase">
                  {entitlements.status || "active"}
                </Badge>
              </span>
            }
            description={t("cloudAccount.planQuotaSummary", {
              devices: devices.length,
              maxDevices: entitlements.maxDevices,
              hosts: onlineHosts,
              maxHosts: entitlements.maxOnlineHosts,
            })}
          >
            {canShowCloudUpgrade(entitlements) ? (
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
                <ExternalLink className="mr-1.5 size-3.5" />
                {t("cloudNav.upgradePro")}
              </Button>
            ) : canShowCloudBillingPortal(entitlements) ? (
              <Button
                type="button"
                size="sm"
                variant="outline"
                disabled={cloudActionMutation.isPending}
                onClick={() =>
                  cloudActionMutation.mutate({ action: "cloud_portal" })
                }
              >
                <ExternalLink className="mr-1.5 size-3.5" />
                {t("cloudNav.manageBilling")}
              </Button>
            ) : null}
          </SettingsRow>

          {entitlements.monthlyRelayBytes > 0 && (
            <SettingsRow
              title={t("cloudNav.monthlyTraffic")}
              description={`${formatCloudBytes(usedBytes)} / ${formatCloudBytes(entitlements.monthlyRelayBytes)}`}
            >
              <div className="flex w-44 items-center gap-2">
                <div className="h-1.5 flex-1 overflow-hidden rounded-full bg-muted">
                  <div
                    className="h-full rounded-full bg-foreground/75 transition-all"
                    style={{ width: `${usagePercent}%` }}
                  />
                </div>
                <span className="text-[11px] tabular-nums text-muted-foreground">
                  {Math.round(usagePercent)}%
                </span>
              </div>
            </SettingsRow>
          )}
        </SettingsGroup>
      )}

      {/* Group 4: Account Actions */}
      <SettingsGroup title={t("cloudAccount.actionsGroup")}>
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
            <LogOut className="mr-1.5 size-3.5" />
            {t("cloudNav.signOut")}
          </Button>
        </SettingsRow>

        <SettingsRow
          title={t("cloudAccount.deleteRowTitle")}
          description={t("cloudAccount.deleteRowDescription")}
        >
          <Button
            type="button"
            size="sm"
            variant="destructive"
            onClick={() => setDeleteDialogOpen(true)}
          >
            <Trash2 className="mr-1.5 size-3.5" />
            {t("cloudAccount.deleteAccountBtn")}
          </Button>
        </SettingsRow>
      </SettingsGroup>

      {/* Dialogs */}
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
