import {
  lazy,
  Suspense,
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { QRCodeSVG } from "qrcode.react";
import { toast } from "sonner";
import {
  Bell,
  Check,
  Copy,
  ExternalLink,
  Flame,
  Laptop,
  Loader2,
  Lock,
  LogOut,
  Mail,
  Monitor,
  Pencil,
  Radio,
  RefreshCw,
  ShieldCheck,
  Smartphone,
  Trash2,
} from "lucide-react";
import App, {
  type HubNavigateTarget,
  type HubPrimaryPage,
  type HubWorkbenchHost,
} from "@/App";
import {
  bindMobileNodeRequests,
  bindNodeBlobFetcher,
  clearPeerCache,
  setApiWebSocketFactory,
} from "@/api/client";
import { clearClientNoteDrafts } from "@/api/noteDraftLifecycle";
import {
  createHostRuntime,
  HostProvider,
  HostRegistryProvider,
  sameHostList,
  type HostRuntime,
} from "@/api/hostContext";
import type { Device, NodeDescriptor } from "@/api/hub.gen";
import type { NodeDiagnostics, NodeOverview } from "@/features/nodes/nodes";
import {
  disconnectRealtimePath,
  setRealtimeWebSocketFactory,
} from "@/api/realtime";
import { Badge } from "@/components/ui/badge";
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
  ICON_RAIL_WIDTH,
  NAVIGATION_MAX_WIDTH,
  WorkbenchShell,
  type NavigationSizing,
} from "@/components/workbench/PrimaryNavigation";
import { NavigationSplitFooter } from "@/components/workbench/NavigationSplitFooter";

const LazyCloudAdminPage = lazy(() => import("./CloudAdminPage"));
import { SecondarySidebar } from "@/components/workbench/SecondarySidebar";
import { AccountAvatar } from "@/features/cloud/AccountAvatar";
import {
  ChangeEmailDialog,
  DeleteAccountDialog,
  EditProfileDialog,
  StepUpReauthDialog,
} from "@/features/cloud/AccountDialogs";
import {
  accountDisplayName,
  accountInitial as resolveAccountInitial,
  CLOUD_REFERRALS_QUERY_KEY,
  canShowCloudBillingPortal,
  canShowCloudMaxUpgrade,
  canShowCloudUpgrade,
  cloudUsagePercent,
  cloudUsedBytes,
  emailInitial,
  formatCloudBytes,
  formatSessionLabel,
  isCustomDisplayName,
  isReauthRequiredError,
  isRelayQuotaExceeded,
  isRelayUnmetered,
  type CloudAccountAvatar,
  type CloudVisualState,
} from "@/features/cloud/cloudStatusModel";
import { CloudReferralCard } from "@/features/cloud/CloudReferralCard";
import {
  chatFontSizes,
  chatWidths,
  sendShortcuts,
  usePreferences,
} from "@/features/settings/Preferences";
import { isMac } from "@/features/settings/shortcuts";
import {
  SettingsChoiceRow,
  SettingsGroup,
  SettingsRow,
} from "@/features/settings/SettingsControls";
import { useTheme, type Theme } from "@/hooks/useTheme";
import { CloudNavIcon, LeverMark } from "./CloudNavIcons";
import i18n, {
  changeLanguage,
  languages,
  useLanguagePreference,
} from "@/i18n";
import { copyTextToClipboard } from "@/lib/clipboard";
import { cn } from "@/lib/utils";
import {
  CloudAPIError,
  claimCloudReferral,
  confirmCloudEmailChange,
  createCloudBillingPortal,
  createCloudCheckout,
  deleteCloudAccount,
  exchangeOAuthCode,
  generatePKCE,
  getAuthProviders,
  getCloudMe,
  getCloudReferrals,
  getCloudWebPushState,
  listAuthIdentities,
  listCloudDevices,
  listCloudSessions,
  logoutCloud,
  mintWebE2EEConnectTicket,
  normalizeOrigin,
  pollWebQRLogin,
  refreshCloudSession,
  registerWebEphemeralDevice,
  revokeCloudDevice,
  revokeCloudSession,
  revokeOtherCloudSessions,
  startCloudEmailChange,
  startCloudReauthEmail,
  startEmailOTP,
  startOAuthLogin,
  startWebQRLogin,
  testCloudWebPush,
  unlinkAuthIdentity,
  updateCloudDevice,
  updateCloudProfile,
  verifyCloudReauthEmail,
  verifyEmailOTP,
  type CloudAccount,
  type CloudAuthProviderInfo,
  type CloudDevice,
  type CloudEntitlements,
  type CloudSessionTokens,
  type WebQRStartResponse,
} from "./cloudApi";
import {
  OAuthProviderButtons,
  OAuthProviderIcon,
  oauthProviderLabel,
} from "./OAuthProviderButtons";
import {
  clearCloudPushSealKeys,
  disableCloudBrowserWebPush,
  enableCloudBrowserWebPush,
  isWebPushSupported,
  syncCloudPushKeyToHost,
  updateCloudBrowserWebPushPrefs,
} from "./webPush";
import {
  buildCloudSectionUrl,
  cloudPageToSection,
  parseCloudLocation,
  parsePairLinkIntoFields,
  parsePushNavigateMessage,
  type CloudDeepLinkTarget,
  type CloudRouteSection,
} from "./cloudRouting";
import {
  b64Decode,
  b64urlDecode,
  deviceSafetyCode,
  deletePersistedBrowserIdentity,
  generateBrowserIdentity,
  persistBrowserIdentity,
  restoreBrowserIdentity,
  serializeBrowserIdentity,
  verifyEndorsementChain,
  type BrowserEd25519Identity,
  type SerializedBrowserIdentity,
} from "./crypto";
import {
  TerminalE2EEError,
  WebE2EEHostSession,
  type WebE2EEStatus,
} from "./webE2EESession";
import {
  assertSafeControlPlaneUrl,
  assertSafeHttpUrl,
  openSafeExternalUrl,
  resolveControlPlaneBootState,
} from "@/features/cloud/safeHttpUrl";
import { WebE2EERouter } from "./webE2EERouter";

const DEFAULT_CONTROL_PLANE = "https://api.lever.wang";
const STORAGE_KEY = "lever.cloud.web.session.v1";
const SAVED_CONTROL_PLANE_KEY = "lever.cloud.controlPlane.v1";
const OAUTH_PENDING_KEY = "lever.cloud.oauth.pending.v1";
const REFERRAL_CODE_SESSION_KEY = "lever.cloud.referral.code.v1";
const MAX_EAGER_CLOUD_TUNNELS = 8;

function sanitizeReferralCodeParam(raw: string | null | undefined): string {
  const cleaned = (raw ?? "").trim().toUpperCase();
  return /^[A-Z0-9]{4,16}$/.test(cleaned) ? cleaned : "";
}

function readInitialReferralCode(): string {
  if (typeof window === "undefined") return "";
  try {
    const params = new URLSearchParams(window.location.search);
    const fromQuery = sanitizeReferralCodeParam(params.get("ref"));
    if (fromQuery) {
      sessionStorage.setItem(REFERRAL_CODE_SESSION_KEY, fromQuery);
      return fromQuery;
    }
    return sanitizeReferralCodeParam(
      sessionStorage.getItem(REFERRAL_CODE_SESSION_KEY),
    );
  } catch {
    return "";
  }
}

function clearStoredReferralCode() {
  try {
    sessionStorage.removeItem(REFERRAL_CODE_SESSION_KEY);
  } catch {
    /* ignore storage errors */
  }
}

interface PendingWebOAuth {
  controlPlaneUrl: string;
  verifier: string;
  ephemeral: boolean;
  provider: string;
}

type LoginTab = "qr" | "email" | "relay";

interface PersistedCloudSession {
  mode: "cloud";
  ephemeral: boolean;
  controlPlaneUrl: string;
  identity: SerializedBrowserIdentity;
  account: CloudAccount;
  session: CloudSessionTokens;
  entitlements?: CloudEntitlements;
  pinnedRootPubB64?: string;
  activeHostId?: string;
  deviceName: string;
}

interface PersistedStandaloneSession {
  mode: "standalone";
  ephemeral: boolean;
  identity: SerializedBrowserIdentity;
  relayEndpoint: string;
  relaySecret: string;
  hostId: string;
  hostPubB64: string;
  hostName?: string;
  pairCode?: string;
  grant?: string;
  deviceName: string;
}

type PersistedWebSession = PersistedCloudSession | PersistedStandaloneSession;

function detectBrowserName(): string {
  if (typeof navigator === "undefined") return "Web Browser";
  const ua = navigator.userAgent;
  const browser = ua.includes("Edg/")
    ? "Edge"
    : ua.includes("Chrome/")
      ? "Chrome"
      : ua.includes("Firefox/")
        ? "Firefox"
        : ua.includes("Safari/")
          ? "Safari"
          : "Browser";
  const os = ua.includes("Mac OS")
    ? "macOS"
    : ua.includes("Windows")
      ? "Windows"
      : ua.includes("Linux")
        ? "Linux"
        : ua.includes("iPhone") || ua.includes("iPad")
          ? "iOS"
          : ua.includes("Android")
            ? "Android"
            : "";
  return os ? `${browser} on ${os}` : browser;
}

function loadSavedControlPlane(): string | null {
  try {
    return localStorage.getItem(SAVED_CONTROL_PLANE_KEY);
  } catch {
    return null;
  }
}

function saveCustomControlPlane(url: string) {
  try {
    const safe = assertSafeControlPlaneUrl(url);
    if (safe === DEFAULT_CONTROL_PLANE) {
      localStorage.removeItem(SAVED_CONTROL_PLANE_KEY);
    } else {
      localStorage.setItem(SAVED_CONTROL_PLANE_KEY, safe);
    }
  } catch {
    /* ignore storage errors */
  }
}

function stripControlPlaneQueryParam() {
  if (typeof window === "undefined") return;
  const params = new URLSearchParams(window.location.search);
  if (!params.has("cp")) return;
  params.delete("cp");
  const nextSearch = params.toString();
  const cleaned = `${window.location.pathname}${nextSearch ? `?${nextSearch}` : ""}${window.location.hash}`;
  window.history.replaceState(null, "", cleaned);
}

function loadPersistedSession(): PersistedWebSession | null {
  try {
    sessionStorage.removeItem(STORAGE_KEY);
    const raw = localStorage.getItem(STORAGE_KEY);
    if (!raw) return null;
    return JSON.parse(raw) as PersistedWebSession;
  } catch {
    return null;
  }
}

function savePersistedSession(data: PersistedWebSession) {
  try {
    sessionStorage.removeItem(STORAGE_KEY);
    localStorage.removeItem(STORAGE_KEY);
    // Ephemeral ("clear keys on tab close") strictly keeps keys & tokens in JS memory only.
    if (data.ephemeral) {
      return;
    }
    // Never serialize private key material into localStorage; only deviceId +
    // publicKeyB64 are persisted here while the non-extractable CryptoKey lives
    // in IndexedDB.
    const sanitized: PersistedWebSession = {
      ...data,
      identity: {
        deviceId: data.identity.deviceId,
        publicKeyB64: data.identity.publicKeyB64,
      },
    };
    localStorage.setItem(STORAGE_KEY, JSON.stringify(sanitized));
  } catch {
    /* private mode quota fallback */
  }
}

function clearPersistedSession() {
  try {
    sessionStorage.removeItem(STORAGE_KEY);
    localStorage.removeItem(STORAGE_KEY);
  } catch {
    /* ignore */
  }
}

function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB"];
  let v = bytes;
  let i = 0;
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024;
    i++;
  }
  return `${v >= 10 || i === 0 ? v.toFixed(0) : v.toFixed(1)} ${units[i]}`;
}

function decodePubKeyFlexible(raw: string): Uint8Array<ArrayBuffer> {
  const s = raw.trim();
  if (!s) throw new Error(i18n.t("cloudWeb.errorHostPubRequired"));
  const bytes = s.includes("-") || s.includes("_") || !s.includes("=")
    ? b64urlDecode(s)
    : b64Decode(s);
  if (bytes.byteLength !== 32) {
    throw new Error(i18n.t("cloudWeb.errorHostPubInvalid"));
  }
  return bytes;
}

export function CloudWorkbenchApp() {
  const { t } = useTranslation();
  const { theme, setTheme } = useTheme();
  const [stored, setStored] = useState<PersistedWebSession | null>(() => loadPersistedSession());
  const [identity, setIdentity] = useState<BrowserEd25519Identity | null>(null);
  const [restoring, setRestoring] = useState<boolean>(() => stored !== null);

  useEffect(() => {
    if (!stored) {
      setIdentity(null);
      setRestoring(false);
      return;
    }
    if (
      identity &&
      identity.deviceId === stored.identity.deviceId &&
      identity.publicKeyB64 === stored.identity.publicKeyB64 &&
      !stored.identity.pkcs8B64
    ) {
      setRestoring(false);
      return;
    }
    let cancelled = false;
    setRestoring(true);
    restoreBrowserIdentity(stored.identity)
      .then((id) => {
        if (!cancelled) {
          if (stored.identity.pkcs8B64) {
            const migrated: PersistedWebSession = {
              ...stored,
              identity: serializeBrowserIdentity(id),
            };
            savePersistedSession(migrated);
            setStored(migrated);
          }
          setIdentity(id);
          setRestoring(false);
        }
      })
      .catch(() => {
        if (!cancelled) {
          clearPersistedSession();
          void deletePersistedBrowserIdentity(stored.identity.deviceId);
          setStored(null);
          setIdentity(null);
          setRestoring(false);
        }
      });
    return () => {
      cancelled = true;
    };
  }, [stored?.identity.deviceId, stored?.identity.publicKeyB64, stored?.identity.pkcs8B64]);

  const handleAuthenticated = useCallback(
    (next: PersistedWebSession, nextIdentity: BrowserEd25519Identity) => {
      setIdentity(nextIdentity);
      setStored(next);
      if (!next.ephemeral) {
        void persistBrowserIdentity(nextIdentity).then((persisted) => {
          if (persisted) {
            savePersistedSession(next);
          } else {
            // Strict private browsing without IndexedDB: stay ephemeral in
            // memory rather than falling back to plaintext localStorage keys.
            const fallback: PersistedWebSession = { ...next, ephemeral: true };
            savePersistedSession(fallback);
            setStored((cur) =>
              cur?.identity.deviceId === next.identity.deviceId ? fallback : cur,
            );
          }
        });
      } else {
        savePersistedSession(next);
      }
    },
    [],
  );

  const handleBurnLogout = useCallback(
    async (opts?: { reason?: "expired" }) => {
      const cur = stored;
      const curIdentity = identity;
      bindMobileNodeRequests(undefined);
      bindNodeBlobFetcher(undefined);
      setApiWebSocketFactory(undefined);
      setRealtimeWebSocketFactory(null);
      clearPersistedSession();
      void deletePersistedBrowserIdentity(cur?.identity.deviceId);
      setStored(null);
      setIdentity(null);
      if (cur?.mode === "cloud" && opts?.reason !== "expired") {
        try {
          await revokeCloudDevice(
            cur.controlPlaneUrl,
            cur.session.accessToken,
            cur.identity.deviceId,
            curIdentity ?? undefined,
          );
        } catch {
          /* best-effort revoke */
        }
        try {
          await logoutCloud(cur.controlPlaneUrl, cur.session.accessToken);
        } catch {
          /* best-effort logout */
        }
      }
      toast.success(
        opts?.reason === "expired"
          ? t("cloudWeb.sessionExpiredToast")
          : t("cloudWeb.loggedOutBurnToast"),
      );
    },
    [stored, identity, t],
  );

  const handleUpdatePersisted = useCallback((next: PersistedWebSession) => {
    savePersistedSession(next);
    setStored(next);
  }, []);

  if (restoring) {
    return (
      <div className="flex min-h-screen items-center justify-center bg-(--canvas-background) text-sm text-muted-foreground">
        {t("cloudWeb.restoringSession")}
      </div>
    );
  }

  if (!stored || !identity) {
    return <CloudLoginView onAuthenticated={handleAuthenticated} />;
  }

  return (
    <AuthenticatedCloudWorkbench
      persisted={stored}
      identity={identity}
      theme={theme}
      onThemeChange={setTheme}
      onUpdatePersisted={handleUpdatePersisted}
      onBurnLogout={handleBurnLogout}
    />
  );
}

// ============================================================================
// Login View: QR Temporary Login (default) · Email OTP · Standalone Blind Relay
// ============================================================================

function CloudLoginView({
  onAuthenticated,
}: {
  onAuthenticated: (
    session: PersistedWebSession,
    identity: BrowserEd25519Identity,
  ) => void;
}) {
  const { t, i18n: i18nInst } = useTranslation();
  const isZh = i18nInst.language.toLowerCase().startsWith("zh");
  const initialCp = useMemo(
    () =>
      resolveControlPlaneBootState({
        search: typeof window !== "undefined" ? window.location.search : "",
        savedControlPlane: loadSavedControlPlane(),
        defaultControlPlane: DEFAULT_CONTROL_PLANE,
      }),
    [],
  );
  const [referralCode] = useState<string>(() => readInitialReferralCode());
  const [tab, setTab] = useState<LoginTab>(() =>
    readInitialReferralCode() ? "email" : "qr",
  );
  const [ephemeral, setEphemeral] = useState(true);
  const [controlPlaneUrl, setControlPlaneUrl] = useState(initialCp.activeUrl);
  const [pendingControlPlaneUrl, setPendingControlPlaneUrl] = useState<string | null>(
    initialCp.pendingUrl,
  );
  const [draftControlPlaneUrl, setDraftControlPlaneUrl] = useState(
    initialCp.draftUrl,
  );
  const [showAdvanced, setShowAdvanced] = useState(initialCp.expandAdvanced);
  const [error, setError] = useState(() =>
    initialCp.invalidQueryCp
      ? isZh
        ? "已忽略链接中无效的自定义服务器地址，当前使用默认服务器。"
        : "Ignored an invalid custom server URL from the link; using the default server."
      : "",
  );
  const deviceName = useMemo(() => detectBrowserName(), []);

  // --- Tab 1: QR Temporary Login ---
  const qrIdentityRef = useRef<BrowserEd25519Identity | null>(null);
  const lastAutoQrKeyRef = useRef<string | null>(null);
  const [qrChallenge, setQrChallenge] = useState<WebQRStartResponse | null>(null);
  const [qrLoading, setQrLoading] = useState(false);
  const [qrRemainingSec, setQrRemainingSec] = useState(0);
  const [copiedLink, setCopiedLink] = useState(false);

  // --- Tab 2: Account Login (OAuth + Email OTP) ---
  const [email, setEmail] = useState("");
  const [otpCode, setOtpCode] = useState("");
  const [otpSent, setOtpSent] = useState(false);
  const [busy, setBusy] = useState(false);
  const [oauthProviders, setOauthProviders] = useState<CloudAuthProviderInfo[]>([]);
  const [oauthBusyProvider, setOauthBusyProvider] = useState<string | null>(null);

  useEffect(() => {
    if (initialCp.invalidQueryCp) {
      stripControlPlaneQueryParam();
    }
  }, [initialCp.invalidQueryCp]);

  const applyControlPlane = useCallback((rawUrl: string) => {
    try {
      const safe = assertSafeControlPlaneUrl(rawUrl);
      saveCustomControlPlane(safe);
      stripControlPlaneQueryParam();
      setControlPlaneUrl(safe);
      setDraftControlPlaneUrl(safe);
      setPendingControlPlaneUrl(null);
      setError("");
      setQrChallenge(null);
      setOtpSent(false);
      setOtpCode("");
      lastAutoQrKeyRef.current = null;
      return safe;
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
      return null;
    }
  }, []);

  const useDefaultControlPlane = useCallback(() => {
    saveCustomControlPlane(DEFAULT_CONTROL_PLANE);
    stripControlPlaneQueryParam();
    setControlPlaneUrl(DEFAULT_CONTROL_PLANE);
    setDraftControlPlaneUrl(DEFAULT_CONTROL_PLANE);
    setPendingControlPlaneUrl(null);
    setError("");
    setQrChallenge(null);
    setOtpSent(false);
    setOtpCode("");
    lastAutoQrKeyRef.current = null;
  }, []);

  const startFreshQR = useCallback(
    async (overrideUrl?: string, opts?: { preserveError?: boolean }) => {
      if (!opts?.preserveError) {
        setError("");
      }
      setQrLoading(true);
      try {
        const cp = assertSafeControlPlaneUrl(overrideUrl ?? controlPlaneUrl);
        lastAutoQrKeyRef.current = `qr:${cp}`;
        const id = await generateBrowserIdentity();
        qrIdentityRef.current = id;
        const res = await startWebQRLogin(cp, id, deviceName);
        setQrChallenge(res);
        const sec = Math.max(0, Math.floor((Date.parse(res.expiresAt) - Date.now()) / 1000));
        setQrRemainingSec(sec);
      } catch (e) {
        setQrChallenge(null);
        setError(e instanceof Error ? e.message : String(e));
      } finally {
        setQrLoading(false);
      }
    },
    [controlPlaneUrl, deviceName],
  );

  useEffect(() => {
    if (tab !== "qr" || pendingControlPlaneUrl) {
      lastAutoQrKeyRef.current = null;
      return;
    }
    const attemptKey = `${tab}:${controlPlaneUrl}`;
    if (!qrChallenge && !qrLoading && lastAutoQrKeyRef.current !== attemptKey) {
      lastAutoQrKeyRef.current = attemptKey;
      void startFreshQR(undefined, {
        preserveError: initialCp.invalidQueryCp && Boolean(error),
      });
    }
  }, [
    tab,
    pendingControlPlaneUrl,
    controlPlaneUrl,
    qrChallenge,
    qrLoading,
    startFreshQR,
    initialCp.invalidQueryCp,
    error,
  ]);

  // Countdown + 2s polling while QR challenge is active
  useEffect(() => {
    if (tab !== "qr" || pendingControlPlaneUrl || !qrChallenge) return;
    const ctrl = new AbortController();
    const tick = setInterval(() => {
      const sec = Math.max(0, Math.floor((Date.parse(qrChallenge.expiresAt) - Date.now()) / 1000));
      setQrRemainingSec(sec);
    }, 1000);
    const poll = setInterval(async () => {
      try {
        const res = await pollWebQRLogin(
          controlPlaneUrl,
          qrChallenge.challengeId,
          qrChallenge.pollSecret,
          ctrl.signal,
        );
        if (res.status === "expired") {
          setQrRemainingSec(0);
          clearInterval(poll);
          return;
        }
        if (res.status === "approved" && res.account && res.session && qrIdentityRef.current) {
          clearInterval(poll);
          const id = qrIdentityRef.current;
          const safeCp = assertSafeControlPlaneUrl(controlPlaneUrl);
          saveCustomControlPlane(safeCp);
          onAuthenticated(
            {
              mode: "cloud",
              ephemeral,
              controlPlaneUrl: safeCp,
              identity: serializeBrowserIdentity(id),
              account: res.account,
              session: res.session,
              entitlements: res.entitlements,
              deviceName,
            },
            id,
          );
        }
      } catch {
        /* transient poll error; keep polling */
      }
    }, 2000);
    return () => {
      ctrl.abort();
      clearInterval(tick);
      clearInterval(poll);
    };
  }, [tab, pendingControlPlaneUrl, qrChallenge, controlPlaneUrl, ephemeral, deviceName, onAuthenticated]);

  useEffect(() => {
    if (pendingControlPlaneUrl) {
      setOauthProviders([]);
      return;
    }
    const ctrl = new AbortController();
    getAuthProviders(controlPlaneUrl, ctrl.signal)
      .then((res) => {
        if (!ctrl.signal.aborted) {
          setOauthProviders((res.oauth ?? []).filter((p) => p.webFlow));
        }
      })
      .catch(() => {
        if (!ctrl.signal.aborted) {
          setOauthProviders([]);
        }
      });
    return () => ctrl.abort();
  }, [controlPlaneUrl, pendingControlPlaneUrl]);

  // Complete browser redirect OAuth callback (?oauth_code=... or ?oauth_error=...).
  useEffect(() => {
    if (typeof window === "undefined") return;
    const params = new URLSearchParams(window.location.search);
    const oauthCode = params.get("oauth_code")?.trim() ?? "";
    const oauthErr = params.get("oauth_error")?.trim() ?? "";
    const returnedProvider = params.get("provider")?.trim() ?? "";
    if (!oauthCode && !oauthErr) return;

    // Immediately strip one-time OAuth query parameters from browser history.
    params.delete("oauth_code");
    params.delete("oauth_error");
    params.delete("provider");
    params.delete("intent");
    params.delete("state");
    const nextSearch = params.toString();
    const cleanedUrl = `${window.location.pathname}${nextSearch ? `?${nextSearch}` : ""}${window.location.hash}`;
    window.history.replaceState(null, "", cleanedUrl);

    setTab("email");
    let pending: PendingWebOAuth | null = null;
    try {
      const raw = sessionStorage.getItem(OAUTH_PENDING_KEY);
      sessionStorage.removeItem(OAUTH_PENDING_KEY);
      if (raw) pending = JSON.parse(raw) as PendingWebOAuth;
    } catch {
      pending = null;
    }

    if (oauthErr) {
      setError(oauthErr);
      return;
    }
    if (!pending?.verifier) {
      setError(t("cloudWeb.oauthStateExpired"));
      return;
    }

    let cancelled = false;
    setBusy(true);
    setOauthBusyProvider(pending.provider || returnedProvider || "oauth");
    (async () => {
      try {
        const cp = assertSafeControlPlaneUrl(
          pending.controlPlaneUrl || controlPlaneUrl,
        );
        const res = await exchangeOAuthCode(cp, oauthCode, pending.verifier);
        if (cancelled) return;
        if (!res.account || !res.session) {
          throw new Error(res.error || t("cloudWeb.oauthMissingSession"));
        }
        const id = await generateBrowserIdentity();
        await registerWebEphemeralDevice(
          cp,
          res.session.accessToken,
          id,
          res.account.id,
          deviceName,
        );
        if (cancelled) return;
        saveCustomControlPlane(cp);
        clearStoredReferralCode();
        onAuthenticated(
          {
            mode: "cloud",
            ephemeral: pending.ephemeral,
            controlPlaneUrl: cp,
            identity: serializeBrowserIdentity(id),
            account: res.account,
            session: res.session,
            entitlements: res.entitlements,
            deviceName,
          },
          id,
        );
      } catch (e) {
        if (!cancelled) {
          setError(e instanceof Error ? e.message : String(e));
        }
      } finally {
        if (!cancelled) {
          setBusy(false);
          setOauthBusyProvider(null);
        }
      }
    })();

    return () => {
      cancelled = true;
    };
  }, [controlPlaneUrl, deviceName, onAuthenticated, t]);

  const resolveActiveControlPlaneForSubmit = () => {
    if (pendingControlPlaneUrl) {
      throw new Error(
        isZh
          ? "请先确认或恢复控制面服务器地址后再登录"
          : "Confirm or reset the custom control plane server before signing in",
      );
    }
    const candidate = showAdvanced ? draftControlPlaneUrl : controlPlaneUrl;
    const safe = assertSafeControlPlaneUrl(candidate);
    if (safe !== controlPlaneUrl) {
      saveCustomControlPlane(safe);
      stripControlPlaneQueryParam();
      setControlPlaneUrl(safe);
      setDraftControlPlaneUrl(safe);
      setOtpSent(false);
      setOtpCode("");
    }
    return safe;
  };

  const handleStartOAuth = async (provider: string) => {
    setError("");
    setBusy(true);
    setOauthBusyProvider(provider);
    try {
      const cp = resolveActiveControlPlaneForSubmit();
      const { verifier, challenge } = await generatePKCE();
      const returnUrl = `${window.location.origin}${window.location.pathname}`;
      const started = await startOAuthLogin(cp, provider, {
        clientType: "web",
        handoffMode: "redirect",
        returnUrl,
        codeChallenge: challenge,
        intent: "login",
        referralCode: referralCode || undefined,
      });
      const safeAuthUrl = assertSafeHttpUrl(started.authUrl);
      const pending: PendingWebOAuth = {
        controlPlaneUrl: cp,
        verifier,
        ephemeral,
        provider,
      };
      sessionStorage.setItem(OAUTH_PENDING_KEY, JSON.stringify(pending));
      window.location.assign(safeAuthUrl);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
      setBusy(false);
      setOauthBusyProvider(null);
    }
  };

  const handleSendOtp = async () => {
    setError("");
    setBusy(true);
    try {
      const cp = resolveActiveControlPlaneForSubmit();
      await startEmailOTP(cp, email.trim());
      setOtpSent(true);
      toast.success(t("cloudNav.otpSentToast"));
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const handleVerifyOtp = async () => {
    setError("");
    setBusy(true);
    try {
      const cp = resolveActiveControlPlaneForSubmit();
      const auth = await verifyEmailOTP(
        cp,
        email.trim(),
        otpCode.trim(),
        referralCode || undefined,
      );
      const id = await generateBrowserIdentity();
      await registerWebEphemeralDevice(
        cp,
        auth.session.accessToken,
        id,
        auth.account.id,
        deviceName,
      );
      saveCustomControlPlane(cp);
      clearStoredReferralCode();
      onAuthenticated(
        {
          mode: "cloud",
          ephemeral,
          controlPlaneUrl: cp,
          identity: serializeBrowserIdentity(id),
          account: auth.account,
          session: auth.session,
          entitlements: auth.entitlements,
          deviceName,
        },
        id,
      );
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  // --- Tab 3: Standalone Blind Relay ---
  const [relayEndpoint, setRelayEndpoint] = useState("");
  const [relaySecret, setRelaySecret] = useState("");
  const [pairLink, setPairLink] = useState("");
  const [hostId, setHostId] = useState("");
  const [hostPub, setHostPub] = useState("");
  const [pairCode, setPairCode] = useState("");

  const handleStandaloneConnect = async () => {
    setError("");
    setBusy(true);
    try {
      const ep = normalizeOrigin(relayEndpoint);
      if (!ep || !relaySecret.trim()) {
        throw new Error(t("cloudWeb.errorRelayRequired"));
      }
      if (!hostId.trim() || !hostPub.trim() || !pairCode.trim()) {
        throw new Error(t("cloudWeb.errorRelayTargetRequired"));
      }
      const pubBytes = decodePubKeyFlexible(hostPub);
      const id = await generateBrowserIdentity();
      onAuthenticated(
        {
          mode: "standalone",
          ephemeral,
          identity: serializeBrowserIdentity(id),
          relayEndpoint: ep,
          relaySecret: relaySecret.trim(),
          hostId: hostId.trim(),
          hostPubB64: btoa(String.fromCharCode(...pubBytes)),
          pairCode: pairCode.trim(),
          deviceName,
        },
        id,
      );
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const mm = String(Math.floor(qrRemainingSec / 60)).padStart(2, "0");
  const ss = String(qrRemainingSec % 60).padStart(2, "0");

  return (
    <div className="flex min-h-screen flex-col items-center justify-center bg-(--canvas-background) px-4 py-10 text-foreground">
      <div className="panel-surface w-full max-w-[440px] rounded-2xl border border-(--surface-border) p-6 shadow-sm">
        <div className="mb-5 flex flex-col items-center text-center">
          <div className="mb-3">
            <LeverMark size={44} />
          </div>
          <h1 className="text-[20px] font-semibold tracking-tight">Lever Web</h1>
          <p className="mt-1 text-xs text-muted-foreground">
            {t("cloudWeb.loginSubtitle")}
          </p>
        </div>

        <ToggleGroup
          type="single"
          variant="segmented"
          size="sm"
          value={tab}
          onValueChange={(v) => {
            if (v) {
              setTab(v as LoginTab);
              setError("");
            }
          }}
          className="mb-5 w-full"
        >
          <ToggleGroupItem value="qr" className="flex-1">
            {t("cloudWeb.tabQr")}
          </ToggleGroupItem>
          <ToggleGroupItem value="email" className="flex-1">
            {oauthProviders.length > 0
              ? t("cloudWeb.tabAccount")
              : t("cloudAccount.emailProviderLabel")}
          </ToggleGroupItem>
          <ToggleGroupItem value="relay" className="flex-1">
            {t("cloudWeb.tabRelay")}
          </ToggleGroupItem>
        </ToggleGroup>

        {error && (
          <div className="mb-4 rounded-lg border border-destructive/30 bg-destructive/10 px-3 py-2 text-xs text-destructive">
            {error}
          </div>
        )}

        {tab === "qr" && (
          pendingControlPlaneUrl ? (
            <div className="flex flex-col items-center gap-3 rounded-xl border border-(--surface-border) bg-muted/40 p-4 text-center">
              <p className="text-xs leading-relaxed text-foreground">
                {isZh
                  ? "此链接请求连接到自定义控制面服务器，确认后再生成登录二维码："
                  : "This link specifies a custom control plane server. Confirm before generating a sign-in QR code:"}
              </p>
              <code className="max-w-full truncate rounded-md border border-(--surface-border) bg-background px-2.5 py-1 font-mono text-xs text-foreground">
                {pendingControlPlaneUrl}
              </code>
              <div className="flex w-full items-center gap-2 pt-1">
                <Button
                  type="button"
                  size="sm"
                  className="flex-1"
                  onClick={() => {
                    const safe = applyControlPlane(pendingControlPlaneUrl);
                    if (safe) void startFreshQR(safe);
                  }}
                >
                  {isZh ? "使用此服务器" : "Use this server"}
                </Button>
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  onClick={useDefaultControlPlane}
                >
                  {isZh ? "使用默认服务器" : "Use default"}
                </Button>
              </div>
            </div>
          ) : (
            <div className="flex flex-col items-center gap-4">
              <div className="relative flex size-[216px] items-center justify-center rounded-xl border border-(--surface-border) bg-white p-3">
                {qrLoading ? (
                  <span className="text-xs text-neutral-500">
                    {t("cloudWeb.qrGenerating")}
                  </span>
                ) : qrChallenge && qrRemainingSec > 0 ? (
                  <QRCodeSVG
                    value={qrChallenge.qrLink}
                    size={190}
                    bgColor="#ffffff"
                    fgColor="#111111"
                    level="M"
                  />
                ) : (
                  <div className="flex flex-col items-center gap-2 text-center">
                    <span className="text-xs text-neutral-600">
                      {t("cloudWeb.qrExpired")}
                    </span>
                    <Button size="sm" variant="outline" onClick={() => void startFreshQR()}>
                      <RefreshCw data-icon="inline-start" />
                      {t("cloudWeb.qrRefresh")}
                    </Button>
                  </div>
                )}
              </div>

              <div className="text-center text-xs leading-relaxed text-muted-foreground">
                <p>{t("cloudWeb.qrInstructions")}</p>
                <p className="mt-0.5 tabular-nums">
                  {qrChallenge && qrRemainingSec > 0
                    ? t("cloudWeb.qrCountdown", { mm, ss })
                    : t("cloudWeb.qrNoPasswordHint")}
                </p>
              </div>

              <div className="flex w-full items-center gap-2">
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  className="flex-1"
                  disabled={!qrChallenge || qrRemainingSec <= 0}
                  onClick={async () => {
                    if (!qrChallenge) return;
                    await copyTextToClipboard(qrChallenge.qrLink);
                    setCopiedLink(true);
                    toast.success(t("cloudWeb.qrLinkCopiedToast"));
                    setTimeout(() => setCopiedLink(false), 2000);
                  }}
                >
                  {copiedLink ? (
                    <Check data-icon="inline-start" />
                  ) : (
                    <Copy data-icon="inline-start" />
                  )}
                  {t("cloudWeb.qrCopyLink")}
                </Button>
                <Button
                  type="button"
                  variant="ghost"
                  size="sm"
                  disabled={qrLoading}
                  onClick={() => void startFreshQR()}
                >
                  <RefreshCw data-icon="inline-start" />
                  {t("cloudWeb.refresh")}
                </Button>
              </div>
            </div>
          )
        )}

        {tab === "email" && (
          <div className="flex flex-col gap-3">
            {referralCode && (
              <div className="rounded-lg border border-(--surface-border) bg-muted/40 px-3 py-2 text-xs leading-relaxed text-foreground">
                {t("cloudReferral.loginInviteBanner", { code: referralCode })}
              </div>
            )}
            {pendingControlPlaneUrl && (
              <div className="rounded-lg border border-(--surface-border) bg-muted/40 px-3 py-2 text-xs text-muted-foreground">
                {isZh
                  ? "请先在下方确认自定义服务器地址，或恢复默认服务器。"
                  : "Confirm the custom server URL below or switch back to the default server before signing in."}
              </div>
            )}
            {oauthProviders.length > 0 && (
              <>
                <OAuthProviderButtons
                  providers={oauthProviders}
                  layout="stack"
                  activeProvider={oauthBusyProvider}
                  disabled={busy || Boolean(pendingControlPlaneUrl)}
                  onSelect={(provider) => void handleStartOAuth(provider)}
                />
                {oauthBusyProvider && (
                  <p className="text-center text-xs text-muted-foreground">
                    {t("cloudWeb.oauthCompleting", {
                      provider: oauthProviderLabel(oauthBusyProvider),
                    })}
                  </p>
                )}
                <div className="flex items-center gap-3 text-[12px] text-muted-foreground">
                  <span className="h-px flex-1 bg-border" />
                  <span>{t("cloudWeb.orUseEmailCode")}</span>
                  <span className="h-px flex-1 bg-border" />
                </div>
              </>
            )}
            <Input
              type="email"
              placeholder={t("cloudWeb.emailPlaceholder")}
              value={email}
              onChange={(e) => setEmail(e.target.value)}
              disabled={busy || Boolean(pendingControlPlaneUrl)}
            />
            {!otpSent ? (
              <Button
                type="button"
                disabled={!email.trim() || busy || Boolean(pendingControlPlaneUrl)}
                onClick={() => void handleSendOtp()}
              >
                {busy ? t("cloudNav.sendingCode") : t("cloudWeb.sendOtpButton")}
              </Button>
            ) : (
              <>
                <Input
                  inputMode="numeric"
                  placeholder={t("cloudWeb.otpInputPlaceholder")}
                  value={otpCode}
                  onChange={(e) => setOtpCode(e.target.value)}
                  disabled={busy || Boolean(pendingControlPlaneUrl)}
                  className="font-mono tracking-widest"
                />
                <div className="flex items-center gap-2">
                  <Button
                    type="button"
                    className="flex-1"
                    disabled={
                      otpCode.trim().length < 6 ||
                      busy ||
                      Boolean(pendingControlPlaneUrl)
                    }
                    onClick={() => void handleVerifyOtp()}
                  >
                    {busy ? t("cloudNav.verifying") : t("cloudWeb.verifyAndSignIn")}
                  </Button>
                  <Button
                    type="button"
                    variant="ghost"
                    disabled={busy || Boolean(pendingControlPlaneUrl)}
                    onClick={() => void handleSendOtp()}
                  >
                    {t("cloudNav.resend")}
                  </Button>
                </div>
              </>
            )}
            <p className="text-xs leading-relaxed text-muted-foreground">
              {t("cloudWeb.emailEndorseHint")}
            </p>
          </div>
        )}

        {tab === "relay" && (
          <div className="flex flex-col gap-2.5">
            <Input
              placeholder={t("cloudWeb.relayEndpointPlaceholder")}
              value={relayEndpoint}
              onChange={(e) => setRelayEndpoint(e.target.value)}
              disabled={busy}
              className="font-mono text-xs"
            />
            <Input
              type="password"
              placeholder={t("cloudWeb.relaySecretPlaceholder")}
              value={relaySecret}
              onChange={(e) => setRelaySecret(e.target.value)}
              disabled={busy}
              className="font-mono text-xs"
            />
            <Input
              placeholder={t("cloudWeb.relayPairLinkPlaceholder")}
              value={pairLink}
              onChange={(e) => {
                const val = e.target.value;
                setPairLink(val);
                const parsed = parsePairLinkIntoFields(val);
                if (parsed) {
                  if (parsed.hostId) setHostId(parsed.hostId);
                  if (parsed.hostPub) setHostPub(parsed.hostPub);
                  if (parsed.code) setPairCode(parsed.code);
                }
              }}
              disabled={busy}
              className="font-mono text-xs"
            />
            <div className="grid grid-cols-2 gap-2">
              <Input
                placeholder={t("cloudWeb.relayHostIdPlaceholder")}
                value={hostId}
                onChange={(e) => setHostId(e.target.value)}
                disabled={busy}
                className="font-mono text-xs"
              />
              <Input
                placeholder={t("cloudWeb.relayPairCodePlaceholder")}
                value={pairCode}
                onChange={(e) => setPairCode(e.target.value)}
                disabled={busy}
                className="font-mono text-xs"
              />
            </div>
            <Input
              placeholder={t("cloudWeb.relayHostPubPlaceholder")}
              value={hostPub}
              onChange={(e) => setHostPub(e.target.value)}
              disabled={busy}
              className="font-mono text-xs"
            />
            <Button
              type="button"
              disabled={busy || !relayEndpoint.trim() || !relaySecret.trim() || !hostId.trim()}
              onClick={() => void handleStandaloneConnect()}
            >
              {busy ? t("cloudWeb.relayConnecting") : t("cloudWeb.relayConnectButton")}
            </Button>
          </div>
        )}

        <div className="mt-5 flex items-center justify-between border-t border-(--surface-border) pt-4">
          <div className="pr-3">
            <div className="text-[13px] font-medium">
              {t("cloudWeb.ephemeralTitle")}
            </div>
            <div className="text-[12px] text-muted-foreground">
              {ephemeral
                ? t("cloudWeb.ephemeralOnDesc")
                : t("cloudWeb.ephemeralOffDesc")}
            </div>
          </div>
          <Switch checked={ephemeral} onCheckedChange={setEphemeral} />
        </div>

        {tab !== "relay" && (
          <div className="mt-3 flex flex-col gap-2">
            <button
              type="button"
              className="self-start text-[12px] text-muted-foreground transition-colors hover:text-foreground"
              onClick={() => setShowAdvanced((v) => !v)}
            >
              {showAdvanced
                ? t("cloudWeb.hideControlPlane")
                : t("cloudWeb.customControlPlane")}
            </button>
            {showAdvanced && (
              <div className="flex flex-col gap-2">
                <div className="flex items-center gap-2">
                  <Input
                    value={draftControlPlaneUrl}
                    onChange={(e) => setDraftControlPlaneUrl(e.target.value)}
                    placeholder={DEFAULT_CONTROL_PLANE}
                    className="font-mono text-xs"
                  />
                  <Button
                    size="sm"
                    variant={pendingControlPlaneUrl ? "default" : "outline"}
                    onClick={() => {
                      const safe = applyControlPlane(draftControlPlaneUrl);
                      if (safe && tab === "qr") void startFreshQR(safe);
                    }}
                  >
                    {pendingControlPlaneUrl
                      ? isZh
                        ? "使用此服务器"
                        : "Use this server"
                      : t("cloudWeb.apply")}
                  </Button>
                </div>
                {(pendingControlPlaneUrl ||
                  controlPlaneUrl !== DEFAULT_CONTROL_PLANE) && (
                  <button
                    type="button"
                    className="self-start text-[11px] text-muted-foreground transition-colors hover:text-foreground"
                    onClick={useDefaultControlPlane}
                  >
                    {isZh
                      ? `恢复默认 (${DEFAULT_CONTROL_PLANE})`
                      : `Reset to default (${DEFAULT_CONTROL_PLANE})`}
                  </button>
                )}
              </div>
            )}
          </div>
        )}
      </div>

      <div className="mt-4 flex items-center gap-1.5 text-[12px] text-muted-foreground">
        <Lock className="size-3.5" aria-hidden="true" />
        <span>{t("cloudWeb.cryptoFootnote")}</span>
      </div>
    </div>
  );
}

// ============================================================================
// Authenticated Workbench: Reuses Lever's Full Desktop/Hub `<App hub={...} />`
// ============================================================================

interface CloudTunnelEntry {
  status: WebE2EEStatus | "offline";
  error?: string;
  device?: Device;
  rttMs?: number;
}

interface CloudTargetSpec {
  hostId: string;
  publicKey: string;
  name: string;
}

function AuthenticatedCloudWorkbench({
  persisted,
  identity,
  theme,
  onThemeChange,
  onUpdatePersisted,
  onBurnLogout,
}: {
  persisted: PersistedWebSession;
  identity: BrowserEd25519Identity;
  theme: Theme;
  onThemeChange: (next: Theme) => void;
  onUpdatePersisted: (next: PersistedWebSession) => void;
  onBurnLogout: (opts?: { reason?: "expired" }) => Promise<void>;
}) {
  const qc = useQueryClient();
  const { t } = useTranslation();
  const { preferences, updatePreferences } = usePreferences();
  const languagePreference = useLanguagePreference();
  const initialRoute = useMemo(
    () =>
      typeof window !== "undefined"
        ? parseCloudLocation(window.location)
        : {
            section: "agents" as const,
            page: "agents" as const,
            hasDeepLinkQuery: false,
          },
    [],
  );
  const [section, setSectionState] = useState<HubPrimaryPage>(initialRoute.page);
  const inboxOpenRef = useRef(initialRoute.section === "inbox");
  const navKeyRef = useRef(0);
  const [navigateTarget, setNavigateTarget] = useState<
    HubNavigateTarget | undefined
  >(() =>
    initialRoute.target
      ? { ...initialRoute.target, key: ++navKeyRef.current }
      : undefined,
  );
  const [sidebarOpen, setSidebarOpen] = useState(true);
  const [accountMenuOpen, setAccountMenuOpen] = useState(false);
  const [tunnels, setTunnels] = useState<Record<string, CloudTunnelEntry>>({});
  const [manualHostIds, setManualHostIds] = useState<string[]>(() =>
    initialRoute.target?.hostId ? [initialRoute.target.hostId] : [],
  );

  const syncUrlSection = useCallback(
    (
      nextRouteSection: CloudRouteSection,
      mode: "push" | "replace" = "push",
    ) => {
      if (typeof window === "undefined") return;
      const nextUrl = buildCloudSectionUrl(nextRouteSection, window.location);
      const currentUrl = `${window.location.pathname}${window.location.search}${window.location.hash}`;
      if (currentUrl === nextUrl) return;
      if (mode === "replace") {
        window.history.replaceState(null, "", nextUrl);
      } else {
        window.history.pushState(null, "", nextUrl);
      }
    },
    [],
  );

  const setSection = useCallback(
    (next: HubPrimaryPage) => {
      const closingInbox = next === "agents" && inboxOpenRef.current;
      if (next !== "agents" || closingInbox) {
        inboxOpenRef.current = false;
      }
      setSectionState(next);
      syncUrlSection(cloudPageToSection(next, false), "push");
      if (closingInbox) {
        setNavigateTarget({ closeInbox: true, key: ++navKeyRef.current });
      }
    },
    [syncUrlSection],
  );

  const handleInboxChange = useCallback(
    (open: boolean) => {
      inboxOpenRef.current = open;
      if (section === "agents") {
        syncUrlSection(open ? "inbox" : "agents", "push");
      }
    },
    [section, syncUrlSection],
  );

  const applyDeepLink = useCallback(
    (
      nextPage: HubPrimaryPage,
      nextRouteSection: CloudRouteSection,
      target?: CloudDeepLinkTarget,
      opts?: { syncHash?: "push" | "replace" | "none" },
    ) => {
      setSectionState(nextPage);
      if (target?.hostId) {
        const targetHostId = target.hostId;
        setManualHostIds((prev) =>
          prev.includes(targetHostId) ? prev : [...prev, targetHostId],
        );
      }
      if (target) {
        inboxOpenRef.current = Boolean(target.openInbox);
        setNavigateTarget({ ...target, key: ++navKeyRef.current });
      } else if (nextRouteSection !== "inbox" && inboxOpenRef.current) {
        inboxOpenRef.current = false;
        setNavigateTarget({ closeInbox: true, key: ++navKeyRef.current });
      }
      if (opts?.syncHash && opts.syncHash !== "none") {
        syncUrlSection(nextRouteSection, opts.syncHash);
      }
    },
    [syncUrlSection],
  );

  useEffect(() => {
    if (typeof window === "undefined") return;
    if (!window.location.hash && !initialRoute.hasDeepLinkQuery) {
      syncUrlSection(initialRoute.section, "replace");
    }
  }, [initialRoute, syncUrlSection]);

  useEffect(() => {
    if (typeof window === "undefined") return;
    const onLocationChange = () => {
      const parsed = parseCloudLocation(window.location);
      applyDeepLink(parsed.page, parsed.section, parsed.target, {
        syncHash: "none",
      });
    };
    window.addEventListener("popstate", onLocationChange);
    window.addEventListener("hashchange", onLocationChange);
    return () => {
      window.removeEventListener("popstate", onLocationChange);
      window.removeEventListener("hashchange", onLocationChange);
    };
  }, [applyDeepLink]);

  useEffect(() => {
    if (typeof navigator === "undefined" || !("serviceWorker" in navigator)) {
      return;
    }
    const onSwMessage = (event: MessageEvent) => {
      const parsed = parsePushNavigateMessage(
        event.data,
        typeof window !== "undefined" ? window.location.origin : undefined,
      );
      if (!parsed) return;
      applyDeepLink(parsed.page, parsed.section, parsed.target, {
        syncHash: "push",
      });
    };
    navigator.serviceWorker.addEventListener("message", onSwMessage);
    return () => {
      navigator.serviceWorker.removeEventListener("message", onSwMessage);
    };
  }, [applyDeepLink]);

  const handleNavigateHandled = useCallback(
    (key: number) => {
      setNavigateTarget((prev) => (prev?.key === key ? undefined : prev));
      if (typeof window !== "undefined") {
        const current = parseCloudLocation(window.location);
        if (current.hasDeepLinkQuery) {
          syncUrlSection(current.section, "replace");
        }
      }
    },
    [syncUrlSection],
  );
  const [editingDeviceId, setEditingDeviceId] = useState<string | undefined>();
  const [confirmRevokeDeviceId, setConfirmRevokeDeviceId] = useState<
    string | undefined
  >();
  const [deviceBusyId, setDeviceBusyId] = useState<string | undefined>();
  const [webPushBusy, setWebPushBusy] = useState(false);
  const [editProfileOpen, setEditProfileOpen] = useState(false);
  const [changeEmailOpen, setChangeEmailOpen] = useState(false);
  const [deleteAccountOpen, setDeleteAccountOpen] = useState(false);
  const [reauthOpen, setReauthOpen] = useState(false);
  const [securityDialogOpen, setSecurityDialogOpen] = useState(false);
  const pendingReauthRetryRef = useRef<(() => Promise<void>) | null>(null);
  const syncedPushHostsRef = useRef<Map<string, string>>(new Map());
  const offlineMissCountRef = useRef<Map<string, number>>(new Map());

  const routerRef = useRef<WebE2EERouter | null>(null);
  if (!routerRef.current) routerRef.current = new WebE2EERouter();
  const sessionsRef = useRef<
    Map<string, { session: WebE2EEHostSession; publicKey: string }>
  >(new Map());
  const hostRuntimesRef = useRef<Map<string, HostRuntime>>(new Map());
  const tunnelsRef = useRef(tunnels);
  tunnelsRef.current = tunnels;
  const persistedRef = useRef(persisted);
  persistedRef.current = persisted;
  const inflightRefreshRef = useRef<Promise<string> | null>(null);
  const expiredHandledRef = useRef(false);
  const endorsementCacheRef = useRef<{
    fingerprint: string;
    verifiedIds: Set<string>;
  } | null>(null);
  const prevVerifiedHostsRef = useRef<CloudDevice[]>([]);

  const handleSessionExpired = useCallback(() => {
    if (expiredHandledRef.current) return;
    expiredHandledRef.current = true;
    for (const [, entry] of sessionsRef.current.entries()) {
      entry.session.dispose();
    }
    routerRef.current?.clear();
    sessionsRef.current.clear();
    for (const rt of hostRuntimesRef.current.values()) {
      clearClientNoteDrafts(rt.client);
      clearPeerCache(rt.client);
      rt.client.clear();
    }
    hostRuntimesRef.current.clear();
    void onBurnLogout({ reason: "expired" });
  }, [onBurnLogout]);

  // Keep sibling browser tabs synchronized when another tab rotates tokens.
  useEffect(() => {
    if (typeof window === "undefined") return;
    const onStorage = (ev: StorageEvent) => {
      if (ev.key !== STORAGE_KEY || !ev.newValue) return;
      const cur = persistedRef.current;
      if (cur.mode !== "cloud" || cur.ephemeral) return;
      try {
        const next = JSON.parse(ev.newValue) as PersistedWebSession;
        if (
          next.mode === "cloud" &&
          next.account.id === cur.account.id &&
          next.session.accessToken !== cur.session.accessToken
        ) {
          persistedRef.current = next;
          onUpdatePersisted(next);
        }
      } catch {
        /* ignore malformed storage event */
      }
    };
    window.addEventListener("storage", onStorage);
    return () => window.removeEventListener("storage", onStorage);
  }, [onUpdatePersisted]);

  // Token auto-refresh helper for Cloud mode with singleflight + cross-tab
  // Web Locks deduplication so concurrent tabs/tunnels never race on rotating tokens.
  const getValidAccessToken = useCallback(
    async (forceRefresh = false): Promise<string> => {
      const cur = persistedRef.current;
      if (cur.mode !== "cloud") return "";
      const expMs = Date.parse(cur.session.accessExpiresAt);
      if (!forceRefresh && Number.isFinite(expMs) && expMs - Date.now() > 60_000) {
        return cur.session.accessToken;
      }
      if (inflightRefreshRef.current) {
        return inflightRefreshRef.current;
      }
      const failedAccessToken = cur.session.accessToken;
      const runRefresh = async (): Promise<string> => {
        // Re-read shared localStorage inside the cross-tab lock in case a
        // sibling tab already rotated and persisted a fresh token pair.
        let latest = persistedRef.current;
        if (latest.mode !== "cloud") return "";
        if (!latest.ephemeral) {
          const disk = loadPersistedSession();
          if (
            disk &&
            disk.mode === "cloud" &&
            disk.account.id === latest.account.id &&
            disk.session.accessToken !== failedAccessToken
          ) {
            const diskExpMs = Date.parse(disk.session.accessExpiresAt);
            if (Number.isFinite(diskExpMs) && diskExpMs - Date.now() > 60_000) {
              persistedRef.current = disk;
              onUpdatePersisted(disk);
              return disk.session.accessToken;
            }
            latest = disk;
          }
        }
        const latestExpMs = Date.parse(latest.session.accessExpiresAt);
        if (
          !forceRefresh &&
          Number.isFinite(latestExpMs) &&
          latestExpMs - Date.now() > 60_000
        ) {
          return latest.session.accessToken;
        }
        try {
          const refreshed = await refreshCloudSession(
            latest.controlPlaneUrl,
            latest.session.refreshToken,
          );
          const updated: PersistedCloudSession = {
            ...latest,
            account: refreshed.account,
            session: refreshed.session,
          };
          persistedRef.current = updated;
          onUpdatePersisted(updated);
          return refreshed.session.accessToken;
        } catch (err) {
          if (err instanceof CloudAPIError && err.status === 401) {
            handleSessionExpired();
          }
          throw err;
        }
      };

      const refreshPromise = (async () => {
        const locks =
          typeof navigator !== "undefined" ? navigator.locks : undefined;
        if (locks && typeof locks.request === "function") {
          return await locks.request("lever-cloud-refresh-v1", runRefresh);
        }
        return await runRefresh();
      })().finally(() => {
        inflightRefreshRef.current = null;
      });
      inflightRefreshRef.current = refreshPromise;
      return refreshPromise;
    },
    [onUpdatePersisted, handleSessionExpired],
  );

  // Execute a Cloud API call with one forced-refresh retry on 401 so stale
  // access tokens never falsely log out the browser.
  const withCloudAuthRetry = useCallback(
    async <T,>(fn: (token: string) => Promise<T>): Promise<T> => {
      const token = await getValidAccessToken(false);
      try {
        return await fn(token);
      } catch (err) {
        if (err instanceof CloudAPIError && err.status === 401) {
          const fresh = await getValidAccessToken(true);
          return await fn(fresh);
        }
        throw err;
      }
    },
    [getValidAccessToken],
  );

  // Refresh profile, subscription & relay quota and persist cross-device profile updates.
  const cloudMeQuery = useQuery({
    queryKey: [
      "cloud-web:me",
      persisted.mode === "cloud" ? persisted.account.id : "none",
    ],
    enabled: persisted.mode === "cloud",
    staleTime: 60_000,
    queryFn: async () => {
      const cur = persistedRef.current;
      if (cur.mode !== "cloud") return null;
      const me = await withCloudAuthRetry((token) =>
        getCloudMe(cur.controlPlaneUrl, token),
      );
      const latest = persistedRef.current;
      if (latest.mode === "cloud") {
        const accountChanged =
          JSON.stringify(me.account) !== JSON.stringify(latest.account);
        const entChanged =
          Boolean(me.entitlements) &&
          JSON.stringify(me.entitlements) !== JSON.stringify(latest.entitlements);
        if (accountChanged || entChanged) {
          onUpdatePersisted({
            ...latest,
            account: me.account ?? latest.account,
            entitlements: me.entitlements ?? latest.entitlements,
          });
        }
      }
      return me;
    },
    retry: false,
  });

  const triggerWebReauth = useCallback((retry?: () => Promise<void>) => {
    pendingReauthRetryRef.current = retry ?? null;
    setReauthOpen(true);
  }, []);

  const runWebReauthRetry = useCallback(async () => {
    const fn = pendingReauthRetryRef.current;
    pendingReauthRetryRef.current = null;
    void cloudMeQuery.refetch();
    if (fn) await fn();
  }, [cloudMeQuery]);

  // Fetch & locally verify Cloud devices (polls every 3s while unendorsed, 15s once endorsed)
  const cloudDevicesQuery = useQuery({
    queryKey: [
      "cloud-web:devices",
      persisted.mode === "cloud" ? persisted.account.id : "none",
    ],
    enabled: persisted.mode === "cloud",
    queryFn: async () => {
      const cur = persistedRef.current;
      if (cur.mode !== "cloud") return null;
      const { devices, policyVersion } = await withCloudAuthRetry((token) =>
        listCloudDevices(cur.controlPlaneUrl, token),
      );

      // Skip Ed25519 re-verification when endorsement fields & policyVersion are unchanged.
      const fingerprint =
        `${cur.account.id}|${cur.pinnedRootPubB64 ?? ""}|${policyVersion}|` +
        devices
          .map(
            (d) =>
              `${d.id}:${d.role}:${d.publicKey}:${d.isRoot ? 1 : 0}:${d.endorsedBy ?? ""}:${d.endorsementSig ?? ""}:${d.endorsementExp ?? ""}:${d.revokedAt ?? ""}`,
          )
          .join(";");
      let verifiedMap: Map<string, CloudDevice>;
      const nowMs = Date.now();
      const cached = endorsementCacheRef.current;
      if (
        cached &&
        cached.fingerprint === fingerprint &&
        devices.every(
          (d) =>
            !cached.verifiedIds.has(d.id) ||
            !d.endorsementExp ||
            Date.parse(d.endorsementExp) > nowMs,
        )
      ) {
        verifiedMap = new Map<string, CloudDevice>();
        for (const d of devices) {
          if (cached.verifiedIds.has(d.id)) verifiedMap.set(d.id, d);
        }
      } else {
        const pinned = cur.pinnedRootPubB64 ? b64Decode(cur.pinnedRootPubB64) : null;
        verifiedMap = await verifyEndorsementChain(
          cur.account.id,
          devices,
          pinned,
          nowMs,
        );
        endorsementCacheRef.current = {
          fingerprint,
          verifiedIds: new Set(verifiedMap.keys()),
        };
      }

      // Pin root public key once on first verified sync.
      if (!cur.pinnedRootPubB64) {
        for (const d of verifiedMap.values()) {
          if (d.isRoot && d.publicKey) {
            const latest = persistedRef.current;
            if (latest.mode === "cloud" && !latest.pinnedRootPubB64) {
              const updated: PersistedCloudSession = {
                ...latest,
                pinnedRootPubB64: d.publicKey,
              };
              persistedRef.current = updated;
              onUpdatePersisted(updated);
            }
            break;
          }
        }
      }

      const selfVerified = verifiedMap.get(identity.deviceId) ?? null;
      const nextHosts = Array.from(verifiedMap.values()).filter(
        (d) =>
          d.id !== identity.deviceId &&
          (d.role === "workstation" || d.role === "executor"),
      );
      // Keep verifiedHosts referentially stable when only volatile telemetry (e.g. lastSeenAt) changed.
      const prevHosts = prevVerifiedHostsRef.current;
      const hosts =
        prevHosts.length === nextHosts.length &&
        prevHosts.every(
          (prev, i) =>
            prev.id === nextHosts[i].id &&
            prev.name === nextHosts[i].name &&
            prev.online === nextHosts[i].online &&
            Boolean(prev.draining) === Boolean(nextHosts[i].draining) &&
            prev.publicKey === nextHosts[i].publicKey &&
            prev.role === nextHosts[i].role &&
            prev.revokedAt === nextHosts[i].revokedAt,
        )
          ? prevHosts
          : (prevVerifiedHostsRef.current = nextHosts);
      return {
        policyVersion,
        devices,
        verifiedMap,
        selfVerified,
        hosts,
      };
    },
    refetchInterval: (q) => (q.state.data?.selfVerified ? 15_000 : 3_000),
    retry: (count, err) => {
      if (err instanceof CloudAPIError && err.status === 401) return false;
      return count < 2;
    },
  });

  const verifiedHosts: CloudDevice[] = cloudDevicesQuery.data?.hosts ?? [];
  const isCloudEndorsed =
    persisted.mode === "standalone" ||
    Boolean(cloudDevicesQuery.data?.selfVerified);
  const [selfSafetyCode, setSelfSafetyCode] = useState("");
  useEffect(() => {
    let cancelled = false;
    void deviceSafetyCode(identity.deviceId, identity.publicKeyRaw).then(
      (code) => {
        if (!cancelled) setSelfSafetyCode(code);
      },
    );
    return () => {
      cancelled = true;
    };
  }, [identity.deviceId, identity.publicKeyRaw]);
  const trustedApproverNames = useMemo(() => {
    const map = cloudDevicesQuery.data?.verifiedMap;
    if (!map) return [];
    return Array.from(map.values())
      .filter(
        (d) =>
          d.id !== identity.deviceId &&
          !d.revokedAt &&
          d.platform !== "web" &&
          d.platform !== "web_ephemeral",
      )
      .map((d) => d.name)
      .slice(0, 4);
  }, [cloudDevicesQuery.data?.verifiedMap, identity.deviceId]);
  const selfCloudDevice =
    persisted.mode === "cloud"
      ? cloudDevicesQuery.data?.devices.find((d) => d.id === identity.deviceId)
      : undefined;
  const isTemporaryCloudSession =
    persisted.mode === "cloud" &&
    (Boolean(persisted.session.ephemeral) ||
      Boolean(selfCloudDevice?.endorsementExp) ||
      Boolean(cloudMeQuery.data?.session?.ephemeral));
  const isCloudAdmin =
    persisted.mode === "cloud" &&
    !isTemporaryCloudSession &&
    Boolean(cloudMeQuery.data?.isAdmin);

  const [claimingReferral, setClaimingReferral] = useState(false);
  const cloudReferralsQuery = useQuery({
    queryKey: [
      ...CLOUD_REFERRALS_QUERY_KEY,
      persisted.mode === "cloud" ? persisted.account.id : "none",
    ],
    enabled: persisted.mode === "cloud" && !isTemporaryCloudSession,
    staleTime: 60_000,
    queryFn: async () => {
      const cur = persistedRef.current;
      if (cur.mode !== "cloud") return null;
      return await withCloudAuthRetry((token) =>
        getCloudReferrals(cur.controlPlaneUrl, token),
      );
    },
    retry: false,
  });

  useEffect(() => {
    if (
      cloudDevicesQuery.error instanceof CloudAPIError &&
      cloudDevicesQuery.error.status === 401
    ) {
      handleSessionExpired();
    }
  }, [cloudDevicesQuery.error, handleSessionExpired]);

  const webPushSupported = isWebPushSupported();

  // Zero-knowledge Browser Web Push subscription state (queried once endorsed so
  // connected hosts automatically receive this browser's AES-256-GCM sealKey).
  const cloudWebPushQuery = useQuery({
    queryKey: [
      "cloud-web:web-push",
      persisted.mode === "cloud" ? persisted.account.id : "none",
      identity.deviceId,
    ],
    enabled: persisted.mode === "cloud" && isCloudEndorsed && webPushSupported,
    staleTime: 60_000,
    queryFn: async () => {
      const cur = persistedRef.current;
      if (cur.mode !== "cloud") return null;
      const token = await getValidAccessToken();
      return getCloudWebPushState(cur.controlPlaneUrl, token, identity);
    },
    retry: false,
  });

  const cloudSessionsQuery = useQuery({
    queryKey: [
      "cloud-web:sessions",
      persisted.mode === "cloud" ? persisted.account.id : "none",
    ],
    enabled: persisted.mode === "cloud" && securityDialogOpen,
    staleTime: 30_000,
    queryFn: async () => {
      const cur = persistedRef.current;
      if (cur.mode !== "cloud") return [];
      return withCloudAuthRetry((token) =>
        listCloudSessions(cur.controlPlaneUrl, token),
      );
    },
    retry: false,
  });

  const cloudIdentitiesQuery = useQuery({
    queryKey: [
      "cloud-web:identities",
      persisted.mode === "cloud" ? persisted.account.id : "none",
    ],
    enabled:
      persisted.mode === "cloud" &&
      (securityDialogOpen || reauthOpen || changeEmailOpen),
    staleTime: 60_000,
    queryFn: async () => {
      const cur = persistedRef.current;
      if (cur.mode !== "cloud") return [];
      return withCloudAuthRetry((token) =>
        listAuthIdentities(cur.controlPlaneUrl, token),
      );
    },
    retry: false,
  });

  // Automatically share this browser's local AES-256-GCM push sealKey over E2EE
  // whenever a Host connects while Cloud Web Push is enabled.
  const webPushEnabled = Boolean(cloudWebPushQuery.data?.enabled);
  const webPushPrefsSig = cloudWebPushQuery.data
    ? `${cloudWebPushQuery.data.notifyRequests ? 1 : 0}:${cloudWebPushQuery.data.notifyAlerts !== false ? 1 : 0}:${cloudWebPushQuery.data.notifyResults ? 1 : 0}:${cloudWebPushQuery.data.notifyFailures ? 1 : 0}`
    : "";
  const connectedHostIdsSig = Object.entries(tunnels)
    .filter(([, entry]) => entry.status === "connected")
    .map(([hostId]) => hostId)
    .sort()
    .join(",");

  useEffect(() => {
    if (persisted.mode !== "cloud" || !webPushEnabled) {
      syncedPushHostsRef.current.clear();
      return;
    }
    const pushState = cloudWebPushQuery.data;
    if (!pushState?.enabled) return;
    const connectedIds = connectedHostIdsSig
      ? connectedHostIdsSig.split(",")
      : [];
    for (const hostId of connectedIds) {
      if (syncedPushHostsRef.current.get(hostId) === webPushPrefsSig) continue;
      const entry = sessionsRef.current.get(hostId);
      if (!entry) continue;
      syncedPushHostsRef.current.set(hostId, webPushPrefsSig);
      void syncCloudPushKeyToHost(hostId, entry.session, identity.deviceId, {
        notifyRequests: pushState.notifyRequests,
        notifyAlerts: pushState.notifyAlerts ?? true,
        notifyResults: pushState.notifyResults,
        notifyFailures: pushState.notifyFailures,
      }).catch(() => {
        syncedPushHostsRef.current.delete(hostId);
      });
    }
  }, [
    persisted.mode,
    webPushEnabled,
    webPushPrefsSig,
    connectedHostIdsSig,
    cloudWebPushQuery.data,
    identity.deviceId,
  ]);

  const sessionMode = persisted.mode;
  const sessionAccountId =
    persisted.mode === "cloud" ? persisted.account.id : "";
  const standaloneHostId =
    persisted.mode === "standalone" ? persisted.hostId : "";
  const standaloneHostPubB64 =
    persisted.mode === "standalone" ? persisted.hostPubB64 : "";
  const standaloneHostName =
    persisted.mode === "standalone"
      ? persisted.hostName || persisted.hostId.slice(0, 8)
      : "";
  const standaloneRelayEndpoint =
    persisted.mode === "standalone" ? persisted.relayEndpoint : "";
  const standaloneRelaySecret =
    persisted.mode === "standalone" ? persisted.relaySecret : "";
  const browserDeviceName = persisted.deviceName;

  // Bind all 4 global transport hooks ONCE to the stable multi-host router so
  // individual E2EE tunnels can come and go without disrupting other hosts.
  useEffect(() => {
    const router = routerRef.current!;
    bindMobileNodeRequests((path, method, body, signal) =>
      router.requestNodeApi(path, method, body, signal),
    );
    bindNodeBlobFetcher((path, signal) => router.fetchNodeBlob(path, signal));
    setApiWebSocketFactory((url, protocols) =>
      router.createWebSocket(url, protocols),
    );
    setRealtimeWebSocketFactory(router.createRealtimeWebSocketConstructor());

    return () => {
      for (const [hostId, entry] of sessionsRef.current) {
        entry.session.dispose();
        disconnectRealtimePath(
          `/api/spaces/${encodeURIComponent(hostId)}/realtime`,
        );
      }
      sessionsRef.current.clear();
      router.clear();
      bindMobileNodeRequests(undefined);
      bindNodeBlobFetcher(undefined);
      setApiWebSocketFactory(undefined);
      setRealtimeWebSocketFactory(null);
      for (const rt of hostRuntimesRef.current.values()) {
        clearClientNoteDrafts(rt.client);
        clearPeerCache(rt.client);
        rt.client.clear();
      }
      hostRuntimesRef.current.clear();
    };
  }, []);

  const disposeHostSession = useCallback(
    (hostId: string, options: { removeRuntime: boolean }) => {
      const existing = sessionsRef.current.get(hostId);
      if (existing) {
        sessionsRef.current.delete(hostId);
        routerRef.current?.deleteSession(hostId, existing.session);
        existing.session.dispose();
      }
      disconnectRealtimePath(
        `/api/spaces/${encodeURIComponent(hostId)}/realtime`,
      );
      if (options.removeRuntime) {
        const rt = hostRuntimesRef.current.get(hostId);
        if (rt) {
          clearClientNoteDrafts(rt.client);
          clearPeerCache(rt.client);
          rt.client.clear();
          hostRuntimesRef.current.delete(hostId);
        }
        setTunnels((prev) => {
          if (!(hostId in prev)) return prev;
          const next = { ...prev };
          delete next[hostId];
          return next;
        });
      } else {
        setTunnels((prev) => {
          const cur = prev[hostId];
          if (!cur) return prev;
          if (!cur.device) {
            const next = { ...prev };
            delete next[hostId];
            return next;
          }
          if (cur.status === "offline" && !cur.error) return prev;
          return {
            ...prev,
            [hostId]: {
              device: cur.device,
              status: "offline",
              error: undefined,
            },
          };
        });
      }
    },
    [],
  );

  const openHostSession = useCallback(
    (target: CloudTargetSpec) => {
      const cur = persistedRef.current;
      const hostId = target.hostId;
      const prevEntry = sessionsRef.current.get(hostId);
      if (prevEntry) {
        sessionsRef.current.delete(hostId);
        routerRef.current?.deleteSession(hostId, prevEntry.session);
        prevEntry.session.dispose();
      }

      const hostPubRaw = b64Decode(target.publicKey);
      let authCfg: ConstructorParameters<typeof WebE2EEHostSession>[0]["auth"];

      if (cur.mode === "cloud") {
        const accountId = cur.account.id;
        const deviceName = cur.deviceName;
        authCfg = {
          mode: "cloud_ephemeral",
          accountId,
          deviceName,
          getConnectTarget: async () => {
            const latest = persistedRef.current;
            if (latest.mode !== "cloud") throw new Error("not in cloud mode");
            const ct = await withCloudAuthRetry((token) =>
              mintWebE2EEConnectTicket(
                latest.controlPlaneUrl,
                token,
                identity,
                hostId,
              ),
            );
            const relayEndpoint = ct.customRelayUrl || ct.relay.endpoint;
            return {
              relayEndpoint,
              ticket: ct.ticket,
              expiresAt: ct.expiresAt,
              reusable: ct.reusable,
            };
          },
        };
      } else {
        authCfg = {
          mode: "standalone",
          relayEndpoint: cur.relayEndpoint,
          relaySecret: cur.relaySecret,
          deviceName: cur.deviceName,
          pairCode: cur.pairCode,
          grant: cur.grant,
          onGrantIssued: (grant) => {
            const latest = persistedRef.current;
            if (latest.mode === "standalone" && latest.grant !== grant) {
              onUpdatePersisted({ ...latest, grant, pairCode: undefined });
            }
          },
        };
      }

      const isCurrent = (candidate: WebE2EEHostSession) =>
        sessionsRef.current.get(hostId)?.session === candidate;

      const sess = new WebE2EEHostSession({
        hostId,
        hostPublicKeyRaw: hostPubRaw,
        identity,
        auth: authCfg,
        onStatus: (st, detail) => {
          if (!isCurrent(sess)) return;
          setTunnels((prev) => {
            const existing = prev[hostId];
            const nextError =
              st === "connected" || st === "connecting"
                ? undefined
                : detail ?? existing?.error;
            if (existing?.status === st && existing?.error === nextError) {
              return prev;
            }
            return {
              ...prev,
              [hostId]: {
                ...existing,
                status: st,
                error: nextError,
              },
            };
          });
        },
        onHostDescriptor: (dev) => {
          if (!isCurrent(sess)) return;
          setTunnels((prev) => ({
            ...prev,
            [hostId]: {
              status: prev[hostId]?.status ?? "connecting",
              error: prev[hostId]?.error,
              rttMs: prev[hostId]?.rttMs,
              device: dev,
            },
          }));
        },
        onRtt: (rttMs) => {
          if (!isCurrent(sess)) return;
          const rt = hostRuntimesRef.current.get(hostId);
          if (rt?.node) {
            rt.updateDescriptor(rt.node, "relay", rttMs, hostId);
          }
          setTunnels((prev) => {
            const existing = prev[hostId];
            if (!existing || existing.rttMs === rttMs) return prev;
            // Only trigger React state update when crossing coarse thresholds or >15% delta.
            if (
              existing.rttMs !== undefined &&
              Math.abs(existing.rttMs - rttMs) < 80 &&
              (existing.rttMs >= 500) === (rttMs >= 500)
            ) {
              return prev;
            }
            return {
              ...prev,
              [hostId]: {
                ...existing,
                rttMs,
              },
            };
          });
        },
      });

      sessionsRef.current.set(hostId, {
        session: sess,
        publicKey: target.publicKey,
      });
      routerRef.current?.setSession(hostId, sess);
      setTunnels((prev) => ({
        ...prev,
        [hostId]: {
          ...prev[hostId],
          status: "connecting",
          error: undefined,
        },
      }));

      void sess.connect().catch((err) => {
        if (!isCurrent(sess)) return;
        const message = err instanceof Error ? err.message : String(err);
        const isTerminal = err instanceof TerminalE2EEError;
        setTunnels((prev) => ({
          ...prev,
          [hostId]: {
            ...prev[hostId],
            status: isTerminal ? "error" : "reconnecting",
            error: message,
          },
        }));
      });
    },
    [getValidAccessToken, identity, onUpdatePersisted],
  );

  // Compute the set of hosts that should currently hold active E2EE tunnels:
  // - Standalone: the single paired host
  // - Cloud: all online verified hosts (up to MAX_EAGER_CLOUD_TUNNELS) plus
  //   any verified hosts explicitly requested by the user.
  const targetHosts = useMemo<CloudTargetSpec[]>(() => {
    if (!isCloudEndorsed) return [];
    if (sessionMode === "standalone") {
      if (!standaloneHostId || !standaloneHostPubB64) return [];
      return [
        {
          hostId: standaloneHostId,
          publicKey: standaloneHostPubB64,
          name: standaloneHostName,
        },
      ];
    }
    const manualSet = new Set(manualHostIds);
    const selected: CloudTargetSpec[] = [];
    const seen = new Set<string>();
    for (const h of verifiedHosts) {
      if (!h.online) continue;
      if (selected.length >= MAX_EAGER_CLOUD_TUNNELS && !manualSet.has(h.id)) {
        continue;
      }
      seen.add(h.id);
      selected.push({ hostId: h.id, publicKey: h.publicKey, name: h.name });
    }
    for (const h of verifiedHosts) {
      if (!seen.has(h.id) && manualSet.has(h.id)) {
        seen.add(h.id);
        selected.push({ hostId: h.id, publicKey: h.publicKey, name: h.name });
      }
    }
    return selected;
  }, [
    isCloudEndorsed,
    sessionMode,
    standaloneHostId,
    standaloneHostPubB64,
    standaloneHostName,
    verifiedHosts,
    manualHostIds,
  ]);

  // Reconcile open E2EE tunnels in parallel against targetHosts & verifiedHosts.
  useEffect(() => {
    if (!isCloudEndorsed) {
      for (const hostId of Array.from(sessionsRef.current.keys())) {
        disposeHostSession(hostId, { removeRuntime: true });
      }
      return;
    }

    const validHostIds =
      sessionMode === "standalone"
        ? new Set(standaloneHostId ? [standaloneHostId] : [])
        : new Set(verifiedHosts.map((h) => h.id));
    const targetById = new Map(targetHosts.map((t) => [t.hostId, t]));

    // 1. Tear down revoked hosts completely; tear down offline hosts whose
    //    tunnels are no longer connected (keeping cached HostRuntime read-only).
    for (const hostId of Array.from(sessionsRef.current.keys())) {
      if (!validHostIds.has(hostId)) {
        disposeHostSession(hostId, { removeRuntime: true });
        continue;
      }
      if (!targetById.has(hostId)) {
        const curStatus = tunnelsRef.current[hostId]?.status;
        if (curStatus === "connected") {
          offlineMissCountRef.current.delete(hostId);
        } else if (curStatus === "reconnecting" || curStatus === "connecting") {
          // Tolerate transient presence blips during active reconnects (~30s).
          const misses = (offlineMissCountRef.current.get(hostId) ?? 0) + 1;
          offlineMissCountRef.current.set(hostId, misses);
          if (misses >= 2) {
            offlineMissCountRef.current.delete(hostId);
            disposeHostSession(hostId, { removeRuntime: false });
          }
        } else {
          offlineMissCountRef.current.delete(hostId);
          disposeHostSession(hostId, { removeRuntime: false });
        }
      } else {
        offlineMissCountRef.current.delete(hostId);
      }
    }

    // Also prune cached HostRuntimes for hosts that were revoked while offline.
    for (const hostId of Array.from(hostRuntimesRef.current.keys())) {
      if (!validHostIds.has(hostId)) {
        disposeHostSession(hostId, { removeRuntime: true });
      }
    }

      // Prune revoked host IDs from manualHostIds so disconnected IDs do not accumulate.
      setManualHostIds((prev) => {
        const next = prev.filter((id) => validHostIds.has(id));
        return next.length === prev.length ? prev : next;
      });

      // 2. Open or rotate tunnels for every desired target in parallel.
    for (const target of targetHosts) {
      const existing = sessionsRef.current.get(target.hostId);
      if (existing && existing.publicKey === target.publicKey) {
        continue;
      }
      openHostSession(target);
    }
  }, [
    isCloudEndorsed,
    sessionMode,
    sessionAccountId,
    standaloneHostId,
    standaloneHostPubB64,
    standaloneRelayEndpoint,
    standaloneRelaySecret,
    browserDeviceName,
    verifiedHosts,
    targetHosts,
    cloudDevicesQuery.dataUpdatedAt,
    disposeHostSession,
    openHostSession,
  ]);

  const reconnectHost = useCallback(
    (hostId: string) => {
      if (persistedRef.current.mode === "standalone") {
        if (hostId !== persistedRef.current.hostId) return;
        openHostSession({
          hostId: persistedRef.current.hostId,
          publicKey: persistedRef.current.hostPubB64,
          name:
            persistedRef.current.hostName ||
            persistedRef.current.hostId.slice(0, 8),
        });
        return;
      }
      const target = verifiedHosts.find((h) => h.id === hostId);
      if (!target) return;
      setManualHostIds((prev) =>
        prev.includes(hostId) ? prev : [...prev, hostId],
      );
      openHostSession({
        hostId: target.id,
        publicKey: target.publicKey,
        name: target.name,
      });
    },
    [verifiedHosts, openHostSession],
  );

  const handleFullLogout = useCallback(async () => {
    const entries = Array.from(sessionsRef.current.entries());
    const cur = persistedRef.current;
    if (cur.mode === "cloud") {
      try {
        const activeSessions = new Map(
          entries.map(([hostId, entry]) => [hostId, entry.session]),
        );
        const token = await getValidAccessToken().catch(
          () => cur.session.accessToken,
        );
        await disableCloudBrowserWebPush({
          controlPlaneUrl: cur.controlPlaneUrl,
          accessToken: token,
          identity,
          sessions: activeSessions,
        });
      } catch {
        await clearCloudPushSealKeys().catch(() => {});
      }
    } else {
      await Promise.allSettled(
        entries.map(([, entry]) => entry.session.unpair()),
      );
      await clearCloudPushSealKeys().catch(() => {});
    }
    for (const [hostId, entry] of entries) {
      entry.session.dispose();
      disconnectRealtimePath(
        `/api/spaces/${encodeURIComponent(hostId)}/realtime`,
      );
    }
    sessionsRef.current.clear();
    syncedPushHostsRef.current.clear();
    routerRef.current?.clear();
    for (const rt of hostRuntimesRef.current.values()) {
      clearClientNoteDrafts(rt.client);
      clearPeerCache(rt.client);
      rt.client.clear();
    }
    hostRuntimesRef.current.clear();
    await onBurnLogout();
  }, [getValidAccessToken, identity, onBurnLogout]);

  const renderNavigation = useCallback(
    (navigation: NavigationSizing) => {
      const { sizing, restingWidth, width, resizing, toggle, handleProps } =
        navigation;

      const cloudEntitlements =
        persisted.mode === "cloud"
          ? cloudMeQuery.data?.entitlements ?? persisted.entitlements
          : undefined;
      const cloudUsed = cloudUsedBytes(cloudEntitlements);
      const cloudUsagePct = cloudUsagePercent(cloudEntitlements);
      const connectedHosts = verifiedHosts.filter(
        (h) => tunnels[h.id]?.status === "connected",
      );
      const hasReconnectingHost = Object.values(tunnels).some(
        (entry) =>
          entry.status === "reconnecting" || entry.status === "connecting",
      );
      const hasErroredHost = Object.values(tunnels).some(
        (entry) => entry.status === "error",
      );
      const standaloneTunnel =
        persisted.mode === "standalone" ? tunnels[persisted.hostId] : undefined;

      const footerVisualState: CloudVisualState =
        persisted.mode === "cloud"
          ? !isCloudEndorsed
            ? "pending"
            : connectedHosts.length > 0
              ? "online"
              : hasReconnectingHost
                ? "pending"
                : hasErroredHost
                  ? "error"
                  : "offline"
          : standaloneTunnel?.status === "connected"
            ? "online"
            : standaloneTunnel?.status === "error"
              ? "error"
              : "pending";

      const accountLabel =
        persisted.mode === "cloud"
          ? accountDisplayName(
              persisted.account.displayName,
              persisted.account.email,
              t("cloudAccount.defaultUserName"),
            )
          : standaloneTunnel?.device?.name ||
            persisted.hostName ||
            persisted.hostId.slice(0, 8);
      const accountEmailOrHost =
        persisted.mode === "cloud" ? persisted.account.email : accountLabel;
      const accountInitial =
        persisted.mode === "cloud"
          ? resolveAccountInitial(
              persisted.account.displayName,
              persisted.account.email,
            )
          : emailInitial(accountEmailOrHost);
      const accountSublabel =
        persisted.mode === "cloud"
          ? !isCloudEndorsed
            ? t("cloudNav.statusPending")
            : connectedHosts.length > 0
              ? t("cloudNav.statusOnlineDevices", {
                  count: connectedHosts.length,
                })
              : hasErroredHost
                ? t("cloudNav.statusError")
                : t("cloudNav.statusOffline")
          : footerVisualState === "online"
            ? t("cloudNav.e2eeBadge")
            : footerVisualState === "error"
              ? t("cloudNav.statusError")
              : t("cloudNav.statusPending");

      const statusPillText =
        footerVisualState === "online"
          ? t("cloudNav.statusConnected")
          : footerVisualState === "pending"
            ? t("cloudNav.statusPending")
            : footerVisualState === "error"
              ? t("cloudNav.statusError")
              : t("cloudNav.statusOffline");

      const popoverContent = (
        <>
          <div className="cloud-pop-section">
            <div className="cloud-pop-identity">
              {persisted.mode === "cloud" ? (
                <AccountAvatar
                  displayName={persisted.account.displayName}
                  email={persisted.account.email}
                  avatar={persisted.account.avatar}
                  size="md"
                  statusState={footerVisualState}
                  className="cloud-pop-avatar-lg"
                />
              ) : (
                <span className="cloud-pop-avatar-lg" aria-hidden="true">
                  {accountInitial}
                  <span
                    className="cloud-nav-avatar-dot"
                    data-state={footerVisualState}
                  />
                </span>
              )}
              <div className="cloud-pop-id-meta">
                {persisted.mode === "cloud" ? (
                  <>
                    <div className="account-pop-name-row">
                      <span className="account-pop-name">{accountLabel}</span>
                      {cloudEntitlements?.plan && (
                        <span className="cloud-pop-pill cloud-pop-plan-tag">
                          {cloudEntitlements.plan.toUpperCase()}
                        </span>
                      )}
                      {!isTemporaryCloudSession && (
                        <button
                          type="button"
                          className="account-pop-edit-btn ms-auto"
                          title={t("cloudAccount.editProfileAction")}
                          aria-label={t("cloudAccount.editProfileAction")}
                          onClick={() => {
                            setAccountMenuOpen(false);
                            setEditProfileOpen(true);
                          }}
                        >
                          <Pencil className="size-3" />
                        </button>
                      )}
                    </div>
                    <button
                      type="button"
                      className="cloud-pop-email-btn account-pop-email-sub"
                      title={t("cloudNav.copyEmail")}
                      onClick={() => {
                        void copyTextToClipboard(persisted.account.email)
                          .then(() =>
                            toast.success(
                              t("cloudNav.emailCopied", {
                                email: persisted.account.email,
                              }),
                            ),
                          )
                          .catch(() => {});
                      }}
                    >
                      <span className="cloud-pop-email-text">
                        {persisted.account.email}
                      </span>
                      <Copy className="size-[10.5px] shrink-0 text-muted-foreground" />
                    </button>
                  </>
                ) : (
                  <div className="truncate text-[13px] font-semibold text-foreground">
                    {accountLabel}
                  </div>
                )}
              </div>
            </div>
          </div>

          <div className="cloud-pop-section cloud-pop-telemetry">
            <div className="cloud-pop-stat-row">
              <span className="cloud-pop-conn-status">
                <span
                  className="cloud-pop-status-dot"
                  data-state={footerVisualState}
                  aria-hidden="true"
                />
                <span className="truncate">
                  {statusPillText} · {t("cloudNav.e2eeBadge")}
                </span>
              </span>
              {persisted.mode === "cloud" && (
                <button
                  type="button"
                  className="account-pop-edit-btn"
                  title={t("cloudNav.webRefreshDevices")}
                  aria-label={t("cloudNav.webRefreshDevices")}
                  onClick={() => {
                    void qc.invalidateQueries({
                      queryKey: ["cloud-web:devices"],
                    });
                    void qc.invalidateQueries({ queryKey: ["cloud-web:me"] });
                    toast.success(t("cloudNav.syncedToast"));
                  }}
                >
                  <RefreshCw className="size-3" />
                </button>
              )}
            </div>
            {persisted.mode === "cloud" &&
              cloudEntitlements &&
              (isRelayUnmetered(cloudEntitlements) ? (
                <div className="cloud-pop-stat-row">
                  <span>{t("cloudNav.monthlyTraffic")}</span>
                  <strong>{t("cloudNav.unmeteredTraffic")}</strong>
                </div>
              ) : (
                cloudEntitlements.monthlyRelayBytes > 0 && (
                  <>
                    <div className="cloud-pop-stat-row">
                      <span>{t("cloudNav.monthlyTraffic")}</span>
                      <strong>
                        {formatCloudBytes(cloudUsed)} /{" "}
                        {formatCloudBytes(cloudEntitlements.monthlyRelayBytes)}
                      </strong>
                    </div>
                    <div className="cloud-pop-progress" aria-hidden="true">
                      <div
                        className="cloud-pop-progress-fill"
                        style={{ width: `${cloudUsagePct}%` }}
                      />
                    </div>
                  </>
                )
              ))}
            {persisted.mode === "cloud" && verifiedHosts.length > 0 && (
              <div className="cloud-pop-devices">
                {verifiedHosts.slice(0, 4).map((host) => {
                  const online = tunnels[host.id]?.status === "connected";
                  return (
                    <span
                      key={host.id}
                      className="cloud-pop-device-chip"
                      data-online={online ? "true" : "false"}
                      title={host.name}
                    >
                      <span
                        className="cloud-pop-device-dot"
                        data-online={online ? "true" : "false"}
                      />
                      <span className="truncate">{host.name}</span>
                    </span>
                  );
                })}
                {verifiedHosts.length > 4 && (
                  <span className="cloud-pop-device-chip tabular-nums">
                    {t("cloudNav.moreDevices", {
                      count: verifiedHosts.length - 4,
                    })}
                  </span>
                )}
              </div>
            )}
          </div>

          <div className="cloud-pop-menu">
            {persisted.mode === "cloud" && (
              <button
                type="button"
                className="cloud-pop-menu-item"
                onClick={() => {
                  setAccountMenuOpen(false);
                  setSection("devices");
                }}
              >
                <Laptop className="size-3.5" />
                <span>{t("cloudNav.webManageDevices")}</span>
                {verifiedHosts.length > 0 && (
                  <span className="cloud-pop-menu-right">
                    {t("cloudNav.deviceCount", {
                      count: verifiedHosts.length,
                    })}
                  </span>
                )}
              </button>
            )}
            <button
              type="button"
              className="cloud-pop-menu-item is-danger"
              onClick={() => {
                setAccountMenuOpen(false);
                void handleFullLogout();
              }}
            >
              <LogOut className="size-3.5" />
              <span>{t("cloudNav.webSessionBurn")}</span>
            </button>
            <div className="cloud-pop-menu-sep" role="separator" />
            <button
              type="button"
              className="cloud-pop-menu-item is-settings-anchor"
              onClick={() => {
                setAccountMenuOpen(false);
                setSection("settings");
              }}
            >
              <CloudNavIcon name="settings" size={15} />
              <span>{t("cloudNav.webOpenSettings")}</span>
            </button>
          </div>
        </>
      );

      return (
        <nav
          aria-label={t("cloudWeb.navAriaLabel")}
          className="primary-navigation"
          data-expanded={sizing.expanded}
          data-resizing={resizing}
        >
          <div className="navigation-drag-area" aria-hidden="true">
            <span className="navigation-wordmark">Lever</span>
          </div>

          <button
            type="button"
            className={cn("navigation-item", section === "agents" && "active")}
            aria-label={t("nav.agents")}
            title={t("nav.agents")}
            aria-current={section === "agents" ? "page" : undefined}
            onClick={() => setSection("agents")}
          >
            <CloudNavIcon name="agents" />
            <span>{t("nav.agents")}</span>
          </button>

          <button
            type="button"
            className={cn("navigation-item", section === "tasks" && "active")}
            aria-label={t("nav.tasks")}
            title={t("nav.tasks")}
            aria-current={section === "tasks" ? "page" : undefined}
            onClick={() => setSection("tasks")}
          >
            <CloudNavIcon name="tasks" />
            <span>{t("nav.tasks")}</span>
          </button>

          <button
            type="button"
            className={cn(
              "navigation-item",
              section === "automations" && "active",
            )}
            aria-label={t("nav.automations")}
            title={t("nav.automations")}
            aria-current={section === "automations" ? "page" : undefined}
            onClick={() => setSection("automations")}
          >
            <CloudNavIcon name="automations" />
            <span>{t("nav.automations")}</span>
          </button>

          <button
            type="button"
            className={cn("navigation-item", section === "devices" && "active")}
            aria-label={t("hub.nav.devices")}
            title={t("hub.nav.devices")}
            aria-current={section === "devices" ? "page" : undefined}
            onClick={() => setSection("devices")}
          >
            <CloudNavIcon name="devices" />
            <span>{t("hub.nav.devices")}</span>
          </button>

          <div className="hub-nav-spacer flex-1" />

          {isCloudAdmin && (
            <button
              type="button"
              className={cn(
                "navigation-item",
                section === "admin" && "active",
              )}
              aria-label={t("cloudAdmin.navLabel")}
              title={t("cloudAdmin.navLabel")}
              aria-current={section === "admin" ? "page" : undefined}
              onClick={() => setSection("admin")}
            >
              <CloudNavIcon name="admin" />
              <span>{t("cloudAdmin.navLabel")}</span>
            </button>
          )}

          <NavigationSplitFooter
            visualState={footerVisualState}
            label={accountLabel}
            initial={accountInitial}
            avatar={
              persisted.mode === "cloud" ? (
                <AccountAvatar
                  displayName={persisted.account.displayName}
                  email={persisted.account.email}
                  avatar={persisted.account.avatar}
                  size="xs"
                  statusState={footerVisualState}
                  className="cloud-nav-avatar"
                />
              ) : undefined
            }
            sublabel={accountSublabel}
            active={section === "settings"}
            accountTitle={`${accountEmailOrHost} · ${accountSublabel}`}
            accountAriaLabel={`${accountEmailOrHost} · ${accountSublabel}`}
            popoverOpen={accountMenuOpen}
            onPopoverOpenChange={setAccountMenuOpen}
            popoverContent={popoverContent}
          />

          <div
            className="navigation-resize"
            role="separator"
            tabIndex={0}
            aria-label={t("cloudWeb.resizeNavAria")}
            aria-orientation="vertical"
            aria-valuemin={ICON_RAIL_WIDTH}
            aria-valuemax={NAVIGATION_MAX_WIDTH}
            aria-valuenow={resizing ? Math.round(width.get()) : restingWidth}
            onDoubleClick={toggle}
            {...handleProps}
          />
        </nav>
      );
    },
    [
      section,
      setSection,
      persisted,
      cloudMeQuery.data?.entitlements,
      verifiedHosts,
      tunnels,
      isCloudEndorsed,
      isCloudAdmin,
      accountMenuOpen,
      handleFullLogout,
      qc,
      t,
    ],
  );

  // Only show the quiet E2EE status strip in Standalone Blind Relay mode;
  // Cloud mode merges all connected hosts' Agents flat with zero switcher UI.
  const deviceSelector = useMemo(() => {
    if (persisted.mode !== "standalone") return undefined;
    const standaloneTunnel = tunnels[persisted.hostId];
    const status = standaloneTunnel?.status ?? "connecting";
    return (
      <div className="mx-(--sidebar-gutter) mb-1 flex items-center gap-1.5 rounded-md border border-(--surface-border) bg-muted/40 px-2.5 py-1 text-[11px] text-muted-foreground">
        <span
          className={cn(
            "size-1.5 shrink-0 rounded-full",
            status === "connected"
              ? "bg-emerald-500"
              : status === "error"
                ? "bg-destructive"
                : "bg-amber-500",
          )}
        />
        <span className="truncate">
          {standaloneTunnel?.device?.name ||
            persisted.hostName ||
            persisted.hostId.slice(0, 8)}{" "}
          · {t("cloudNav.e2eeBadge")}
        </span>
      </div>
    );
  }, [persisted, tunnels, t]);

  const pageDataActive = section === "devices" || section === "settings";
  const renderPageDevicesData = pageDataActive ? cloudDevicesQuery.data : undefined;
  const renderPageEntitlements = pageDataActive
    ? cloudMeQuery.data?.entitlements
    : undefined;
  const renderPageWebPush = pageDataActive ? cloudWebPushQuery.data : undefined;
  const renderPageSessions = pageDataActive ? cloudSessionsQuery.data : undefined;
  const renderPageIdentities = pageDataActive
    ? cloudIdentitiesQuery.data
    : undefined;
  const renderPageTunnels = pageDataActive ? tunnels : undefined;

  const activeConnectedSessionsMap = useCallback(() => {
    const map = new Map<string, WebE2EEHostSession>();
    for (const [hostId, entry] of sessionsRef.current) {
      if (tunnelsRef.current[hostId]?.status === "connected") {
        map.set(hostId, entry.session);
      }
    }
    return map;
  }, []);

  const renderPage = useCallback(
    (page: Exclude<HubPrimaryPage, "agents" | "tasks" | "automations">) => {
      if (page === "admin") {
        if (persisted.mode === "cloud" && isCloudAdmin) {
          return (
            <Suspense
              fallback={
                <div className="workspace-frame flex items-center justify-center">
                  <Loader2 className="size-5 animate-spin text-muted-foreground" />
                </div>
              }
            >
              <LazyCloudAdminPage
                controlPlaneUrl={persisted.controlPlaneUrl}
                currentAccountId={persisted.account.id}
                getAccessToken={getValidAccessToken}
                sidebarOpen={sidebarOpen}
                onSidebarOpenChange={setSidebarOpen}
              />
            </Suspense>
          );
        }
        return (
          <div className="workspace-frame flex items-center justify-center p-6">
            {persisted.mode === "cloud" && cloudMeQuery.isLoading ? (
              <Loader2 className="size-5 animate-spin text-muted-foreground" />
            ) : (
              <Empty>
                <EmptyHeader>
                  <EmptyTitle>{t("cloudAdmin.noAccessTitle")}</EmptyTitle>
                  <EmptyDescription>
                    {t("cloudAdmin.noAccessDesc")}
                  </EmptyDescription>
                </EmptyHeader>
              </Empty>
            )}
          </div>
        );
      }
      const devices =
        cloudDevicesQuery.data?.devices.filter((d) => !d.revokedAt) ?? [];
      const verifiedMap = cloudDevicesQuery.data?.verifiedMap;
      const entitlements =
        persisted.mode === "cloud"
          ? cloudMeQuery.data?.entitlements ?? persisted.entitlements
          : undefined;
      const usedBytes = entitlements
        ? (entitlements.usedBytesIn ?? 0) + (entitlements.usedBytesOut ?? 0)
        : 0;
      const standaloneTunnel =
        persisted.mode === "standalone" ? tunnels[persisted.hostId] : undefined;
      const widthLabels: Record<(typeof chatWidths)[number], string> = {
        comfortable: t("hub.settings.width.comfortable"),
        wide: t("hub.settings.width.wide"),
        full: t("hub.settings.width.full"),
      };
      const cloudSessions = cloudSessionsQuery.data ?? [];
      const cloudIdentities = cloudIdentitiesQuery.data ?? [];
      const webPushData = cloudWebPushQuery.data;

      return (
        <div
          className={cn("workspace-frame", page === "settings" && "settings-page")}
        >
          <SecondarySidebar
            id={`cloud-${page}-sidebar`}
            open={sidebarOpen}
            onOpenChange={setSidebarOpen}
            label={
              sidebarOpen
                ? t("cloudWeb.hideSidebar")
                : t("cloudWeb.showSidebar")
            }
          >
            <div className="sidebar-heading">
              <h1>
                {page === "devices"
                  ? t("cloudWeb.devicesTitle")
                  : t("cloudWeb.settingsTitle")}
              </h1>
              {persisted.mode === "cloud" && (
                <Button
                  type="button"
                  variant="ghost"
                  size="icon-sm"
                  aria-label={t("cloudWeb.refreshDevicesAria")}
                  onClick={() =>
                    void qc.invalidateQueries({
                      queryKey: ["cloud-web:devices"],
                    })
                  }
                >
                  <RefreshCw className="size-4" />
                </Button>
              )}
            </div>
            <div className="px-(--sidebar-gutter) py-2 text-xs leading-relaxed text-muted-foreground">
              {page === "devices"
                ? t("cloudWeb.devicesSidebarDesc")
                : t("cloudWeb.settingsSidebarDesc")}
            </div>
          </SecondarySidebar>

          <main className="workbench overflow-y-auto px-(--page-gutter) py-6">
            <div className="mx-auto flex w-full max-w-[720px] flex-col gap-6">
              {page === "devices" ? (
                <SettingsGroup title={t("cloudWeb.connectedDevicesGroup")}>
                  {persisted.mode === "standalone" ? (
                    <SettingsRow
                      title={
                        standaloneTunnel?.device?.name ||
                        persisted.hostName ||
                        persisted.hostId
                      }
                      description={t("cloudWeb.standaloneRelayDesc", {
                        endpoint: persisted.relayEndpoint,
                        status:
                          standaloneTunnel?.status === "connected"
                            ? t("cloudWeb.e2eeConnected")
                            : standaloneTunnel?.error ||
                              t("cloudWeb.connecting"),
                      })}
                    >
                      <div className="flex items-center gap-2">
                        {standaloneTunnel?.status === "error" && (
                          <Button
                            size="sm"
                            variant="outline"
                            onClick={() => reconnectHost(persisted.hostId)}
                          >
                            <RefreshCw data-icon="inline-start" />
                            {t("cloudWeb.retryConnect")}
                          </Button>
                        )}
                        <Badge variant="outline">
                          <Radio className="mr-1 size-3" />
                          {t("cloudWeb.selfHostedRelayBadge")}
                        </Badge>
                      </div>
                    </SettingsRow>
                  ) : devices.length === 0 ? (
                    <div className="px-4 py-6 text-center text-xs text-muted-foreground">
                      {t("cloudWeb.noRegisteredDevices")}
                    </div>
                  ) : (
                    devices.map((d) => {
                      const isSelf = d.id === identity.deviceId;
                      const isHost =
                        d.role === "workstation" || d.role === "executor";
                      const isVerified = Boolean(verifiedMap?.has(d.id));
                      const isEditing = editingDeviceId === d.id;
                      const isBusy = deviceBusyId === d.id;
                      const tunnel = tunnels[d.id];
                      const dotClass = d.draining
                        ? "bg-amber-500"
                        : isHost && tunnel && tunnel.status !== "offline"
                          ? tunnel.status === "connected"
                            ? "bg-emerald-500"
                            : tunnel.status === "error"
                              ? "bg-destructive"
                              : "bg-amber-500"
                          : d.online
                            ? "bg-emerald-500"
                            : "bg-muted-foreground/40";
                      const tunnelBadge =
                        isHost && isVerified ? (
                          tunnel?.status === "connected" ? (
                            <Badge variant="secondary">
                              {t("cloudWeb.tunnelConnected")}
                            </Badge>
                          ) : tunnel?.status === "connecting" ? (
                            <Badge variant="outline">
                              {t("cloudWeb.tunnelHandshaking")}
                            </Badge>
                          ) : tunnel?.status === "reconnecting" ? (
                            <Badge variant="outline">
                              {t("cloudWeb.tunnelReconnecting")}
                            </Badge>
                          ) : tunnel?.status === "error" ? (
                            <Badge variant="outline">
                              {t("cloudWeb.tunnelError")}
                            </Badge>
                          ) : d.online ? (
                            <Badge variant="outline">
                              {t("cloudWeb.tunnelPending")}
                            </Badge>
                          ) : (
                            <Badge variant="outline">
                              {t("hub.device.status.offline")}
                            </Badge>
                          )
                        ) : null;
                      const cloudRelayTag =
                        d.relayNodeId?.trim() || d.relayRegion?.trim() || "";
                      const baseDescription = `${d.platform} · ${d.role}${
                        cloudRelayTag ? ` · ${cloudRelayTag}` : ""
                      }`;
                      const description =
                        tunnel?.status === "error" && tunnel.error
                          ? `${baseDescription} · ${tunnel.error}`
                          : baseDescription;

                      return (
                        <div key={d.id} className="flex flex-col">
                          <SettingsRow
                            title={
                              <span className="flex flex-wrap items-center gap-2">
                                <span
                                  className={cn(
                                    "size-1.5 shrink-0 rounded-full",
                                    dotClass,
                                  )}
                                />
                                {d.platform === "ios" ||
                                d.platform === "android" ? (
                                  <Smartphone className="size-3.5 text-muted-foreground" />
                                ) : isHost ? (
                                  <Laptop className="size-3.5 text-muted-foreground" />
                                ) : (
                                  <Monitor className="size-3.5 text-muted-foreground" />
                                )}
                                <span className="text-[13px] font-medium">
                                  {d.name}
                                </span>
                                {isSelf && (
                                  <Badge variant="secondary">
                                    {t("cloudWeb.currentBrowserBadge")}
                                  </Badge>
                                )}
                                {d.isRoot && (
                                  <Badge variant="outline">
                                    {t("cloudNav.roleRoot")}
                                  </Badge>
                                )}
                                {d.draining && (
                                  <Badge variant="outline">
                                    {t("hub.device.status.draining")}
                                  </Badge>
                                )}
                                {(d.platform === "web" ||
                                  d.platform === "web_ephemeral") && (
                                  <Badge variant="outline">
                                    {d.endorsementExp
                                      ? t("cloudAccount.ephemeralSessionBadge")
                                      : t("cloudWeb.persistentWebBadge")}
                                  </Badge>
                                )}
                                {isVerified ? (
                                  <Badge variant="outline">
                                    <ShieldCheck className="mr-1 size-3" />
                                    {t("cloudWeb.verifiedBadge")}
                                  </Badge>
                                ) : (
                                  <Badge variant="outline">
                                    {t("cloudNav.rolePending")}
                                  </Badge>
                                )}
                                {tunnelBadge}
                              </span>
                            }
                            description={description}
                          >
                            <div className="flex items-center gap-2">
                              {isHost &&
                                isVerified &&
                                tunnel?.status === "error" && (
                                  <Button
                                    size="sm"
                                    variant="outline"
                                    onClick={() => reconnectHost(d.id)}
                                  >
                                    <RefreshCw data-icon="inline-start" />
                                    {t("cloudWeb.retryConnect")}
                                  </Button>
                                )}
                              {isHost &&
                                isVerified &&
                                (!tunnel || tunnel.status === "offline") &&
                                d.online && (
                                  <Button
                                    size="sm"
                                    variant="outline"
                                    onClick={() => reconnectHost(d.id)}
                                  >
                                    {t("cloudWeb.connectButton")}
                                  </Button>
                                )}
                              {!isTemporaryCloudSession && (
                                <Button
                                  type="button"
                                  size="sm"
                                  variant="ghost"
                                  onClick={() => {
                                    setEditingDeviceId(
                                      isEditing ? undefined : d.id,
                                    );
                                    setConfirmRevokeDeviceId(undefined);
                                  }}
                                >
                                  {isEditing
                                    ? t("cloudWeb.collapse")
                                    : t("cloudWeb.manage")}
                                </Button>
                              )}
                            </div>
                          </SettingsRow>

                          {isEditing && (
                            <div className="mx-4 mb-3 flex flex-col gap-3 rounded-xl border border-(--surface-border) bg-background p-3.5">
                              <form
                                className="flex items-center gap-2"
                                onSubmit={async (e) => {
                                  e.preventDefault();
                                  const nextName = String(
                                    new FormData(e.currentTarget).get("name") ??
                                      "",
                                  ).trim();
                                  if (!nextName) return;
                                  setDeviceBusyId(d.id);
                                  try {
                                    const tok = await getValidAccessToken();
                                    await updateCloudDevice(
                                      persisted.controlPlaneUrl,
                                      tok,
                                      d.id,
                                      { name: nextName },
                                      identity,
                                    );
                                    setEditingDeviceId(undefined);
                                    toast.success(
                                      t("cloudWeb.deviceRenamedToast"),
                                    );
                                    void qc.invalidateQueries({
                                      queryKey: ["cloud-web:devices"],
                                    });
                                  } catch (err) {
                                    toast.error(
                                      err instanceof Error
                                        ? err.message
                                        : String(err),
                                    );
                                  } finally {
                                    setDeviceBusyId(undefined);
                                  }
                                }}
                              >
                                <Input
                                  key={d.name}
                                  name="name"
                                  aria-label={t("cloudWeb.deviceNameAria")}
                                  defaultValue={d.name}
                                  disabled={isBusy}
                                  className="flex-1"
                                />
                                <Button
                                  type="submit"
                                  size="sm"
                                  variant="outline"
                                  disabled={isBusy}
                                >
                                  {t("cloudWeb.rename")}
                                </Button>
                              </form>

                              <div className="flex flex-wrap items-center justify-between gap-3">
                                {isHost ? (
                                  <label className="flex cursor-pointer items-center gap-2 text-xs font-medium">
                                    <Switch
                                      checked={Boolean(d.draining)}
                                      disabled={isBusy}
                                      onCheckedChange={async (draining) => {
                                        setDeviceBusyId(d.id);
                                        try {
                                          const tok =
                                            await getValidAccessToken();
                                          await updateCloudDevice(
                                            persisted.controlPlaneUrl,
                                            tok,
                                            d.id,
                                            { draining },
                                            identity,
                                          );
                                          toast.success(
                                            draining
                                              ? t(
                                                  "cloudWeb.drainingEnabledToast",
                                                )
                                              : t(
                                                  "cloudWeb.drainingDisabledToast",
                                                ),
                                          );
                                          void qc.invalidateQueries({
                                            queryKey: ["cloud-web:devices"],
                                          });
                                        } catch (err) {
                                          toast.error(
                                            err instanceof Error
                                              ? err.message
                                              : String(err),
                                          );
                                        } finally {
                                          setDeviceBusyId(undefined);
                                        }
                                      }}
                                    />
                                    <span>{t("cloudWeb.drainingLabel")}</span>
                                  </label>
                                ) : (
                                  <span />
                                )}

                                {!isSelf &&
                                  (confirmRevokeDeviceId === d.id ? (
                                    <div className="flex items-center gap-2">
                                      <Button
                                        type="button"
                                        size="sm"
                                        variant="ghost"
                                        disabled={isBusy}
                                        onClick={() =>
                                          setConfirmRevokeDeviceId(undefined)
                                        }
                                      >
                                        {t("cloudWeb.cancel")}
                                      </Button>
                                      <Button
                                        type="button"
                                        size="sm"
                                        variant="destructive"
                                        disabled={isBusy}
                                        onClick={async () => {
                                          setDeviceBusyId(d.id);
                                          try {
                                            const tok =
                                              await getValidAccessToken();
                                            await revokeCloudDevice(
                                              persisted.controlPlaneUrl,
                                              tok,
                                              d.id,
                                              identity,
                                            );
                                            disposeHostSession(d.id, {
                                              removeRuntime: true,
                                            });
                                            setConfirmRevokeDeviceId(undefined);
                                            setEditingDeviceId(undefined);
                                            toast.success(
                                              t("cloudWeb.deviceRevokedToast"),
                                            );
                                            void qc.invalidateQueries({
                                              queryKey: ["cloud-web:devices"],
                                            });
                                          } catch (err) {
                                            toast.error(
                                              err instanceof Error
                                                ? err.message
                                                : String(err),
                                            );
                                          } finally {
                                            setDeviceBusyId(undefined);
                                          }
                                        }}
                                      >
                                        {t("cloudWeb.confirmRevoke")}
                                      </Button>
                                    </div>
                                  ) : (
                                    <Button
                                      type="button"
                                      size="sm"
                                      variant="ghost"
                                      disabled={isBusy}
                                      onClick={() =>
                                        setConfirmRevokeDeviceId(d.id)
                                      }
                                    >
                                      <Trash2 data-icon="inline-start" />
                                      {t("cloudWeb.revokeDevice")}
                                    </Button>
                                  ))}
                              </div>
                            </div>
                          )}
                        </div>
                      );
                    })
                  )}
                </SettingsGroup>
              ) : (
                <>
                  {persisted.mode === "cloud" && (
                    <div className="account-hero-card mb-4">
                      <div className="flex flex-wrap items-center gap-4">
                        <AccountAvatar
                          displayName={persisted.account.displayName}
                          email={persisted.account.email}
                          avatar={persisted.account.avatar}
                          size="lg"
                        />
                        <div className="min-w-0 flex-1 space-y-1">
                          <div className="flex flex-wrap items-center gap-2">
                            <span className="truncate text-base font-semibold text-foreground">
                              {accountDisplayName(
                                persisted.account.displayName,
                                persisted.account.email,
                                t("cloudAccount.defaultUserName"),
                              )}
                            </span>
                            {!isCustomDisplayName(
                              persisted.account.displayName,
                            ) && (
                              <Badge
                                variant="secondary"
                                className="text-[11px] font-normal"
                              >
                                {t("cloudAccount.defaultNameBadge")}
                              </Badge>
                            )}
                            {entitlements?.plan && (
                              <Badge
                                variant="outline"
                                className="text-[11px] uppercase tracking-[0.06em]"
                              >
                                {entitlements.plan}
                              </Badge>
                            )}
                          </div>
                          <div className="truncate text-xs text-muted-foreground">
                            {persisted.account.email}
                          </div>
                        </div>
                        {!isTemporaryCloudSession && (
                          <div className="flex flex-wrap items-center gap-2">
                            <Button
                              type="button"
                              size="sm"
                              variant="outline"
                              onClick={() => setChangeEmailOpen(true)}
                            >
                              <Mail data-icon="inline-start" />
                              {t("cloudAccount.changeEmailBtn")}
                            </Button>
                            <Button
                              type="button"
                              size="sm"
                              onClick={() => setEditProfileOpen(true)}
                            >
                              <Pencil data-icon="inline-start" />
                              {t("cloudAccount.editProfileAction")}
                            </Button>
                          </div>
                        )}
                      </div>
                    </div>
                  )}

                  <SettingsGroup title={t("cloudWeb.appearanceGroup")}>
                    <SettingsRow
                      title={t("cloudWeb.themeTitle")}
                      description={t("cloudWeb.themeDescription")}
                    >
                      <ToggleGroup
                        type="single"
                        variant="segmented"
                        size="sm"
                        value={theme}
                        onValueChange={(v) => {
                          if (v) onThemeChange(v as Theme);
                        }}
                      >
                        <ToggleGroupItem value="system">
                          {t("settings.system")}
                        </ToggleGroupItem>
                        <ToggleGroupItem value="light">
                          {t("cloudWeb.themeLight")}
                        </ToggleGroupItem>
                        <ToggleGroupItem value="dark">
                          {t("cloudWeb.themeDark")}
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
                        const next = chatFontSizes.find(
                          (s) => String(s) === value,
                        );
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

                  {persisted.mode === "cloud" && (
                    <SettingsGroup title={t("cloudWeb.webPushGroup")}>
                      <SettingsRow
                        id="cloud-web-push-switch"
                        title={t("cloudWeb.webPushTitle")}
                        description={
                          !webPushSupported
                            ? t("cloudWeb.webPushUnsupportedDesc")
                            : t("cloudWeb.webPushDesc")
                        }
                      >
                        <div className="flex items-center gap-2">
                          {webPushData?.enabled && (
                            <Button
                              type="button"
                              size="sm"
                              variant="outline"
                              disabled={webPushBusy}
                              onClick={async () => {
                                setWebPushBusy(true);
                                try {
                                  const tok = await getValidAccessToken();
                                  await testCloudWebPush(
                                    persisted.controlPlaneUrl,
                                    tok,
                                    identity,
                                  );
                                  toast.success(
                                    t("cloudWeb.webPushTestSentToast"),
                                  );
                                } catch (err) {
                                  toast.error(
                                    err instanceof Error
                                      ? err.message
                                      : String(err),
                                  );
                                } finally {
                                  setWebPushBusy(false);
                                }
                              }}
                            >
                              <Bell data-icon="inline-start" />
                              {t("cloudWeb.webPushSendTest")}
                            </Button>
                          )}
                          <Switch
                            id="cloud-web-push-switch"
                            aria-label={t("cloudWeb.webPushTitle")}
                            checked={Boolean(webPushData?.enabled)}
                            disabled={
                              !webPushSupported ||
                              !isCloudEndorsed ||
                              webPushBusy ||
                              cloudWebPushQuery.isLoading
                            }
                            onCheckedChange={async (enabled) => {
                              setWebPushBusy(true);
                              try {
                                const tok = await getValidAccessToken();
                                const sessions = activeConnectedSessionsMap();
                                if (enabled) {
                                  await enableCloudBrowserWebPush({
                                    controlPlaneUrl: persisted.controlPlaneUrl,
                                    accessToken: tok,
                                    identity,
                                    sessions,
                                  });
                                  syncedPushHostsRef.current.clear();
                                  toast.success(
                                    t("cloudWeb.webPushEnabledToast"),
                                  );
                                } else {
                                  await disableCloudBrowserWebPush({
                                    controlPlaneUrl: persisted.controlPlaneUrl,
                                    accessToken: tok,
                                    identity,
                                    sessions,
                                  });
                                  syncedPushHostsRef.current.clear();
                                  toast.success(
                                    t("cloudWeb.webPushDisabledToast"),
                                  );
                                }
                                await cloudWebPushQuery.refetch();
                              } catch (err) {
                                toast.error(
                                  err instanceof Error
                                    ? err.message
                                    : String(err),
                                );
                              } finally {
                                setWebPushBusy(false);
                              }
                            }}
                          />
                        </div>
                      </SettingsRow>

                      {webPushData?.enabled && (
                        <>
                          {(
                            [
                              {
                                key: "notifyRequests",
                                title: t("cloudWeb.webPushNotifyRequests"),
                                checked: webPushData.notifyRequests,
                              },
                              {
                                key: "notifyAlerts",
                                title: t("cloudWeb.webPushNotifyAlerts"),
                                checked: webPushData.notifyAlerts ?? true,
                              },
                              {
                                key: "notifyResults",
                                title: t("cloudWeb.webPushNotifyResults"),
                                checked: webPushData.notifyResults,
                              },
                              {
                                key: "notifyFailures",
                                title: t("cloudWeb.webPushNotifyFailures"),
                                checked: webPushData.notifyFailures,
                              },
                            ] as const
                          ).map((item) => (
                            <SettingsRow key={item.key} title={item.title}>
                              <Switch
                                aria-label={item.title}
                                checked={item.checked}
                                disabled={webPushBusy}
                                onCheckedChange={async (val) => {
                                  setWebPushBusy(true);
                                  try {
                                    const tok = await getValidAccessToken();
                                    await updateCloudBrowserWebPushPrefs({
                                      controlPlaneUrl:
                                        persisted.controlPlaneUrl,
                                      accessToken: tok,
                                      identity,
                                      sessions: activeConnectedSessionsMap(),
                                      prefs: { [item.key]: val },
                                    });
                                    syncedPushHostsRef.current.clear();
                                    await cloudWebPushQuery.refetch();
                                  } catch (err) {
                                    toast.error(
                                      err instanceof Error
                                        ? err.message
                                        : String(err),
                                    );
                                  } finally {
                                    setWebPushBusy(false);
                                  }
                                }}
                              />
                            </SettingsRow>
                          ))}
                        </>
                      )}
                    </SettingsGroup>
                  )}

                  {persisted.mode === "cloud" && (
                    <SettingsGroup title={t("cloudAccount.securityGroup")}>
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
                    </SettingsGroup>
                  )}

                  {persisted.mode === "cloud" && !isTemporaryCloudSession && (
                    <CloudReferralCard
                      summary={cloudReferralsQuery.data ?? undefined}
                      loading={cloudReferralsQuery.isLoading}
                      isClaiming={claimingReferral}
                      onClaim={async (code) => {
                        setClaimingReferral(true);
                        try {
                          const res = await withCloudAuthRetry((tok) =>
                            claimCloudReferral(
                              persisted.controlPlaneUrl,
                              tok,
                              code,
                            ),
                          );
                          toast.success(
                            res.rewarded
                              ? t("cloudReferral.claimSuccessRewarded", {
                                  days: res.referral?.rewardDays || 14,
                                })
                              : t("cloudReferral.claimSuccessPending"),
                          );
                          await Promise.all([
                            qc.invalidateQueries({
                              queryKey: CLOUD_REFERRALS_QUERY_KEY,
                            }),
                            qc.invalidateQueries({
                              queryKey: ["cloud-web:me"],
                            }),
                          ]);
                        } catch (err) {
                          toast.error(
                            err instanceof Error ? err.message : String(err),
                          );
                          throw err;
                        } finally {
                          setClaimingReferral(false);
                        }
                      }}
                    />
                  )}

                  <SettingsGroup
                    title={
                      isTemporaryCloudSession
                        ? t("cloudWeb.tempSessionGroup")
                        : t("cloudWeb.webSessionGroup")
                    }
                  >
                    {persisted.mode === "cloud" && (
                      <SettingsRow
                        title={persisted.account.email}
                        description={
                          entitlements
                            ? isRelayUnmetered(entitlements)
                              ? t("cloudWeb.planUnmeteredSummary", {
                                  plan: entitlements.plan.toUpperCase(),
                                  hosts: entitlements.maxOnlineHosts || 10,
                                })
                              : t("cloudWeb.planUsageSummary", {
                                  plan: entitlements.plan.toUpperCase(),
                                  used: formatBytes(usedBytes),
                                  quota: formatBytes(
                                    entitlements.monthlyRelayBytes,
                                  ),
                                })
                            : t("cloudWeb.e2eeSessionDesc")
                        }
                      >
                        <Badge variant="secondary">
                          {persisted.ephemeral
                            ? t("cloudWeb.burnOnCloseBadge")
                            : isTemporaryCloudSession
                              ? t("cloudWeb.temp7DayBadge")
                              : t("cloudWeb.trustedBrowserBadge")}
                        </Badge>
                      </SettingsRow>
                    )}
                    {isTemporaryCloudSession && (
                      <div className="px-4 py-2.5 text-xs leading-relaxed text-muted-foreground">
                        {t("cloudWeb.tempSessionNotice")}
                      </div>
                    )}
                    {persisted.mode === "cloud" &&
                      isRelayQuotaExceeded(entitlements) && (
                        <div className="px-4 py-2.5 text-xs leading-relaxed text-muted-foreground">
                          {t("cloudAccount.planQuotaExceededHint")}
                        </div>
                      )}
                    {persisted.mode === "cloud" &&
                      !isTemporaryCloudSession &&
                      (canShowCloudUpgrade(entitlements) ||
                        canShowCloudMaxUpgrade(entitlements) ||
                        canShowCloudBillingPortal(entitlements)) && (
                        <SettingsRow
                          title={t("cloudAccount.planGroup")}
                          description={
                            entitlements
                              ? isRelayUnmetered(entitlements)
                                ? t("cloudWeb.planUnmeteredSummary", {
                                    plan: entitlements.plan.toUpperCase(),
                                    hosts: entitlements.maxOnlineHosts || 10,
                                  })
                                : t("cloudWeb.planUsageSummary", {
                                    plan: entitlements.plan.toUpperCase(),
                                    used: formatBytes(usedBytes),
                                    quota: formatBytes(
                                      entitlements.monthlyRelayBytes,
                                    ),
                                  })
                              : undefined
                          }
                        >
                          <div className="flex flex-wrap items-center gap-2">
                            {canShowCloudUpgrade(entitlements) && (
                              <Button
                                type="button"
                                size="sm"
                                onClick={async () => {
                                  try {
                                    const tok = await getValidAccessToken();
                                    const { url } = await createCloudCheckout(
                                      persisted.controlPlaneUrl,
                                      tok,
                                      "pro",
                                    );
                                    if (url) openSafeExternalUrl(url);
                                  } catch (err) {
                                    toast.error(
                                      err instanceof Error
                                        ? err.message
                                        : String(err),
                                    );
                                  }
                                }}
                              >
                                <ExternalLink data-icon="inline-start" />
                                {t("cloudNav.upgradePro")}
                              </Button>
                            )}
                            {canShowCloudMaxUpgrade(entitlements) && (
                              <Button
                                type="button"
                                size="sm"
                                variant={
                                  canShowCloudUpgrade(entitlements)
                                    ? "outline"
                                    : "default"
                                }
                                onClick={async () => {
                                  try {
                                    const tok = await getValidAccessToken();
                                    const { url } = await createCloudCheckout(
                                      persisted.controlPlaneUrl,
                                      tok,
                                      "max",
                                    );
                                    if (url) openSafeExternalUrl(url);
                                  } catch (err) {
                                    toast.error(
                                      err instanceof Error
                                        ? err.message
                                        : String(err),
                                    );
                                  }
                                }}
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
                                onClick={async () => {
                                  try {
                                    const tok = await getValidAccessToken();
                                    const { url } =
                                      await createCloudBillingPortal(
                                        persisted.controlPlaneUrl,
                                        tok,
                                      );
                                    if (url) openSafeExternalUrl(url);
                                  } catch (err) {
                                    toast.error(
                                      err instanceof Error
                                        ? err.message
                                        : String(err),
                                    );
                                  }
                                }}
                              >
                                <ExternalLink data-icon="inline-start" />
                                {t("cloudNav.manageBilling")}
                              </Button>
                            )}
                          </div>
                        </SettingsRow>
                      )}
                    <SettingsRow
                      title={t("cloudWeb.burnLogoutTitle")}
                      description={t("cloudWeb.burnLogoutDesc")}
                    >
                      <Button
                        variant="outline"
                        size="sm"
                        onClick={() => void handleFullLogout()}
                      >
                        <Flame data-icon="inline-start" />
                        {t("cloudNav.webSessionBurn")}
                      </Button>
                    </SettingsRow>
                    {persisted.mode === "cloud" && !isTemporaryCloudSession && (
                      <SettingsRow
                        title={t("cloudAccount.deleteRowTitle")}
                        description={t("cloudAccount.deleteRowDescription")}
                      >
                        <Button
                          variant="destructive"
                          size="sm"
                          onClick={() => setDeleteAccountOpen(true)}
                        >
                          <Trash2 data-icon="inline-start" />
                          {t("cloudAccount.deleteAccountBtn")}
                        </Button>
                      </SettingsRow>
                    )}
                  </SettingsGroup>
                </>
              )}
            </div>
          </main>
        </div>
      );
    },
    [
      renderPageDevicesData,
      renderPageEntitlements,
      renderPageWebPush,
      renderPageSessions,
      renderPageIdentities,
      persisted,
      sidebarOpen,
      renderPageTunnels,
      identity,
      isCloudEndorsed,
      isCloudAdmin,
      cloudMeQuery.isLoading,
      isTemporaryCloudSession,
      webPushSupported,
      webPushBusy,
      editingDeviceId,
      confirmRevokeDeviceId,
      deviceBusyId,
      theme,
      onThemeChange,
      languagePreference,
      preferences,
      updatePreferences,
      t,
      reconnectHost,
      disposeHostSession,
      getValidAccessToken,
      activeConnectedSessionsMap,
      handleFullLogout,
      cloudWebPushQuery,
      cloudSessionsQuery,
      cloudIdentitiesQuery,
      qc,
      triggerWebReauth,
    ],
  );

  const prevCloudHostsRef = useRef<readonly HostRuntime[]>([]);

  // Build concurrent HostRuntimes for every host whose E2EE handshake has
  // yielded a NodeDescriptor. Always use `spaceId: hostId` so each host owns an
  // isolated Centrifuge realtime connection in `realtime.ts`'s pool.
  const cloudHostEntries = useMemo(() => {
    const orderedIds =
      sessionMode === "standalone"
        ? standaloneHostId
          ? [standaloneHostId]
          : []
        : verifiedHosts.map((h) => h.id);
    const cloudById = new Map(verifiedHosts.map((h) => [h.id, h]));
    const targetHostIdSet = new Set(targetHosts.map((t) => t.hostId));
    const entries: Array<{
      hostId: string;
      node: NodeDescriptor;
      rttMs?: number;
      reconnecting: boolean;
      connecting: boolean;
      diagnostics: NodeDiagnostics;
    }> = [];
    const list: HostRuntime[] = [];

    const hasAnyHandshakenHost = orderedIds.some((hostId) =>
      Boolean(tunnels[hostId]?.device?.node),
    );

    for (const hostId of orderedIds) {
      const tunnel = tunnels[hostId];
      const dev = tunnel?.device;
      const cloudHost = cloudById.get(hostId);
      if (!dev?.node) {
        // When the workbench is already open on at least one connected host,
        // keep offline verified cloud hosts visible in HostRegistry so unified
        // Attention reports them explicitly in offlineHosts[] instead of folding
        // their count into 0.
        if (!hasAnyHandshakenHost || sessionMode !== "cloud" || !cloudHost) {
          continue;
        }
        const reconnecting = false;
        const connecting = Boolean(
          cloudHost.online &&
            (tunnel?.status === "connecting" ||
              (!tunnel && targetHostIdSet.has(hostId))),
        );
        let disconnectStage: string | undefined;
        if (!cloudHost.online) {
          disconnectStage = "host_offline";
        } else if (tunnel && tunnel.status !== "connecting") {
          const lowerErr = (tunnel.error ?? "").toLowerCase();
          if (lowerErr.includes("控制面") || lowerErr.includes("cloud")) {
            disconnectStage = "cloud_unreachable";
          } else {
            disconnectStage = "relay_unreachable";
          }
        }
        const diagnostics: NodeDiagnostics = {
          accessMode: "cloud",
          cloudManaged: true,
          lastRoute: "relay",
          disconnectStage,
          disconnectReason: tunnel?.error,
          lastSeenAt: cloudHost.lastSeenAt,
        };
        const node: NodeDescriptor = {
          nodeId: hostId,
          name: cloudHost.name,
          platform: cloudHost.platform ?? "",
          publicKey: cloudHost.publicKey,
          online: false,
          draining: Boolean(cloudHost.draining),
          accessLevel: "admin",
          canControl: false,
          readOnlyFs: true,
          features: [],
          protocolVersion: 0,
          minCompatibleProtocol: 0,
        };
        let runtime = hostRuntimesRef.current.get(hostId);
        if (!runtime) {
          runtime = createHostRuntime({
            id: hostId,
            node,
            route: "relay",
            spaceId: hostId,
            reconnecting,
            connecting,
            diagnostics,
          });
          hostRuntimesRef.current.set(hostId, runtime);
        }
        entries.push({ hostId, node, reconnecting, connecting, diagnostics });
        list.push(runtime);
        continue;
      }
      const reconnecting =
        tunnel.status === "reconnecting" || tunnel.status === "connecting";
      const connecting = tunnel.status === "connecting";
      const online = tunnel.status === "connected";
      let disconnectStage: string | undefined;
      if (!online) {
        const lowerErr = (tunnel.error ?? "").toLowerCase();
        if (lowerErr.includes("控制面") || lowerErr.includes("cloud")) {
          disconnectStage = "cloud_unreachable";
        } else if (
          (sessionMode === "cloud" && cloudHost && !cloudHost.online) ||
          lowerErr.includes("host_offline") ||
          lowerErr.includes("offline") ||
          lowerErr.includes("离线")
        ) {
          disconnectStage = "host_offline";
        } else {
          disconnectStage = "relay_unreachable";
        }
      }
      const diagnostics: NodeDiagnostics = {
        accessMode: sessionMode === "cloud" ? "cloud" : "standalone_relay",
        cloudManaged: sessionMode === "cloud",
        lastRoute: "relay",
        disconnectStage,
        disconnectReason: online ? undefined : tunnel.error,
        lastSeenAt: cloudHost?.lastSeenAt,
      };
      const node: NodeDescriptor = {
        ...dev.node,
        nodeId: hostId,
        name: cloudHost?.name || dev.name || dev.node.name,
        online,
        draining: Boolean(cloudHost?.draining || dev.node.draining),
      };
      let runtime = hostRuntimesRef.current.get(hostId);
      if (!runtime) {
        runtime = createHostRuntime({
          id: hostId,
          node,
          route: "relay",
          rttMs: tunnel.rttMs,
          spaceId: hostId,
          reconnecting,
          connecting,
          diagnostics,
        });
        hostRuntimesRef.current.set(hostId, runtime);
      }
      entries.push({
        hostId,
        node,
        rttMs: tunnel.rttMs,
        reconnecting,
        connecting,
        diagnostics,
      });
      list.push(runtime);
    }
    const hosts = sameHostList(prevCloudHostsRef.current, list)
      ? prevCloudHostsRef.current
      : (prevCloudHostsRef.current = list);
    return { hosts, entries };
  }, [sessionMode, standaloneHostId, verifiedHosts, targetHosts, tunnels]);

  const cloudHosts = cloudHostEntries.hosts;

  // Apply descriptor/reconnecting changes outside render so useSyncExternalStore
  // listeners are never notified synchronously during render.
  useLayoutEffect(() => {
    for (const {
      hostId,
      node,
      rttMs,
      reconnecting,
      connecting,
      diagnostics,
    } of cloudHostEntries.entries) {
      hostRuntimesRef.current
        .get(hostId)
        ?.updateDescriptor(
          node,
          "relay",
          rttMs,
          hostId,
          reconnecting,
          diagnostics,
          connecting,
        );
    }
  }, [cloudHostEntries]);

  const defaultCloudHost = useMemo(
    () => cloudHosts.find((h) => h.node?.online) ?? cloudHosts[0] ?? null,
    [cloudHosts],
  );

  const cloudDirectorySignature = cloudHostEntries.entries
    .map(
      ({ hostId, node, diagnostics }) =>
        `${hostId}:${node.name}:${node.online ? 1 : 0}:${node.draining ? 1 : 0}:${node.accessLevel}:${diagnostics.disconnectStage ?? ""}:${diagnostics.disconnectReason ?? ""}`,
    )
    .join("|");

  const cloudDirectory = useMemo<readonly NodeOverview[]>(
    () =>
      cloudHostEntries.entries.map(({ node, diagnostics }) => ({
        node,
        route: "relay",
        ...diagnostics,
        agents: [],
        chats: [],
        conversations: [],
        cursor: 0,
      })),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [cloudDirectorySignature],
  );

  const handleReconnectPeer = useCallback(
    async (hostId: string) => {
      reconnectHost(hostId);
    },
    [reconnectHost],
  );

  const cloudDialogs =
    persisted.mode === "cloud" ? (
      <>
        <Dialog open={securityDialogOpen} onOpenChange={setSecurityDialogOpen}>
          <DialogContent className="max-h-[82vh] max-w-xl overflow-y-auto">
            <DialogHeader>
              <DialogTitle>{t("cloudAccount.securityGroup")}</DialogTitle>
              <DialogDescription>
                {t("cloudAccount.securityEntryDesc")}
              </DialogDescription>
            </DialogHeader>

            {(cloudIdentitiesQuery.isPending && !cloudIdentitiesQuery.data) ||
            (cloudSessionsQuery.isPending && !cloudSessionsQuery.data) ? (
              <div className="flex items-center justify-center gap-2 py-8 text-xs text-muted-foreground">
                <Loader2 className="size-4 animate-spin" />
                <span>{t("cloudAccount.securityLoading")}</span>
              </div>
            ) : (
              <div className="flex flex-col gap-5 pt-1">
                {(cloudIdentitiesQuery.data ?? []).length > 0 && (
                  <SettingsGroup title={t("cloudAccount.linkedMethodsRow")}>
                    <SettingsRow
                      title={t("cloudWeb.linkedMethodsTitle")}
                      description={t("cloudWeb.linkedMethodsDesc")}
                    >
                      <div className="flex flex-wrap items-center justify-end gap-1.5">
                        {(cloudIdentitiesQuery.data ?? []).map((id) => (
                          <span
                            key={`${id.provider}-${id.email ?? ""}`}
                            className="inline-flex items-center gap-1.5 rounded-md border border-border bg-background px-2 py-1 text-xs"
                          >
                            <OAuthProviderIcon
                              provider={id.provider}
                              className="size-3.5 shrink-0"
                            />
                            <span>{oauthProviderLabel(id.provider)}</span>
                            {(cloudIdentitiesQuery.data ?? []).length > 1 &&
                              !isTemporaryCloudSession && (
                                <button
                                  type="button"
                                  className="ml-0.5 text-muted-foreground transition-colors hover:text-destructive"
                                  aria-label={t(
                                    "cloudAccount.unlinkMethodTitle",
                                    {
                                      provider: oauthProviderLabel(id.provider),
                                    },
                                  )}
                                  onClick={async () => {
                                    try {
                                      const tok = await getValidAccessToken();
                                      await unlinkAuthIdentity(
                                        persisted.controlPlaneUrl,
                                        tok,
                                        id.provider,
                                      );
                                      toast.success(
                                        t(
                                          "cloudAccount.unlinkedProviderToast",
                                          {
                                            provider: oauthProviderLabel(
                                              id.provider,
                                            ),
                                          },
                                        ),
                                      );
                                      void cloudIdentitiesQuery.refetch();
                                    } catch (err) {
                                      toast.error(
                                        err instanceof Error
                                          ? err.message
                                          : String(err),
                                      );
                                    }
                                  }}
                                >
                                  ×
                                </button>
                              )}
                          </span>
                        ))}
                      </div>
                    </SettingsRow>
                  </SettingsGroup>
                )}

                <SettingsGroup title={t("cloudAccount.sessionsGroup")}>
                  {(cloudSessionsQuery.data ?? []).length === 0 ? (
                    <div className="px-4 py-5 text-center text-xs text-muted-foreground">
                      {t("cloudWeb.noOtherSessions")}
                    </div>
                  ) : (
                    (cloudSessionsQuery.data ?? []).map((s) => (
                      <SettingsRow
                        key={s.id}
                        title={
                          <span className="flex flex-wrap items-center gap-2">
                            <span className="truncate">
                              {formatSessionLabel(
                                s,
                                s.current
                                  ? t("cloudWeb.currentBrowserSession")
                                  : t("cloudAccount.unknownClient"),
                              )}
                            </span>
                            {s.current && (
                              <Badge variant="secondary">
                                {t("cloudAccount.currentSessionBadge")}
                              </Badge>
                            )}
                            {s.ephemeral && (
                              <Badge variant="outline">
                                {t("cloudAccount.ephemeralSessionBadge")}
                              </Badge>
                            )}
                          </span>
                        }
                        description={t("cloudWeb.sessionExpiresAt", {
                          date: new Date(
                            s.refreshExpiresAt,
                          ).toLocaleDateString(i18n.resolvedLanguage),
                        })}
                      >
                        {!s.current && !isTemporaryCloudSession && (
                          <Button
                            type="button"
                            size="sm"
                            variant="outline"
                            onClick={async () => {
                              const runRevoke = async () => {
                                const tok = await getValidAccessToken();
                                await revokeCloudSession(
                                  persisted.controlPlaneUrl,
                                  tok,
                                  s.id,
                                  identity,
                                );
                                toast.success(
                                  t("cloudAccount.sessionRevokedToast"),
                                );
                                void cloudSessionsQuery.refetch();
                              };
                              try {
                                await runRevoke();
                              } catch (err) {
                                if (isReauthRequiredError(err)) {
                                  triggerWebReauth(runRevoke);
                                  return;
                                }
                                toast.error(
                                  err instanceof Error
                                    ? err.message
                                    : String(err),
                                );
                              }
                            }}
                          >
                            {t("cloudAccount.signOutSessionBtn")}
                          </Button>
                        )}
                      </SettingsRow>
                    ))
                  )}
                  {!isTemporaryCloudSession &&
                    (cloudSessionsQuery.data ?? []).some((s) => !s.current) && (
                      <SettingsRow
                        title={t("cloudAccount.revokeOthersTitle")}
                        description={t("cloudAccount.devicesDistinctionDesc")}
                      >
                        <Button
                          type="button"
                          size="sm"
                          variant="outline"
                          onClick={async () => {
                            const runRevokeAll = async () => {
                              const tok = await getValidAccessToken();
                              const res = await revokeOtherCloudSessions(
                                persisted.controlPlaneUrl,
                                tok,
                                identity,
                              );
                              toast.success(
                                t("cloudAccount.otherSessionsRevokedToast", {
                                  count: res.revoked ?? 0,
                                }),
                              );
                              void cloudSessionsQuery.refetch();
                            };
                            try {
                              await runRevokeAll();
                            } catch (err) {
                              if (isReauthRequiredError(err)) {
                                triggerWebReauth(runRevokeAll);
                                return;
                              }
                              toast.error(
                                err instanceof Error
                                  ? err.message
                                  : String(err),
                              );
                            }
                          }}
                        >
                          {t("cloudAccount.revokeOthersBtn", {
                            count: (cloudSessionsQuery.data ?? []).filter(
                              (s) => !s.current,
                            ).length,
                          })}
                        </Button>
                      </SettingsRow>
                    )}
                </SettingsGroup>
              </div>
            )}
          </DialogContent>
        </Dialog>

        <EditProfileDialog
          open={editProfileOpen}
          onOpenChange={setEditProfileOpen}
          displayName={persisted.account.displayName}
          email={persisted.account.email}
          avatar={persisted.account.avatar}
          onSave={async (patch: {
            displayName: string;
            avatar: CloudAccountAvatar | null;
          }) => {
            const cur = persistedRef.current;
            if (cur.mode !== "cloud") return;
            const tok = await getValidAccessToken();
            const { account } = await updateCloudProfile(
              cur.controlPlaneUrl,
              tok,
              patch,
            );
            const latest = persistedRef.current;
            if (latest.mode === "cloud") {
              onUpdatePersisted({ ...latest, account });
            }
            void cloudMeQuery.refetch();
          }}
        />
        <ChangeEmailDialog
          open={changeEmailOpen}
          onOpenChange={setChangeEmailOpen}
          currentEmail={persisted.account.email}
          hasEmailIdentity={(cloudIdentitiesQuery.data ?? []).some(
            (id) => id.provider === "email",
          )}
          onStartChange={async (newEmail) => {
            const cur = persistedRef.current;
            if (cur.mode !== "cloud") return;
            const tok = await getValidAccessToken();
            await startCloudEmailChange(cur.controlPlaneUrl, tok, newEmail);
          }}
          onConfirmChange={async (newEmail, code) => {
            const cur = persistedRef.current;
            if (cur.mode !== "cloud") return;
            const tok = await getValidAccessToken();
            const { account } = await confirmCloudEmailChange(
              cur.controlPlaneUrl,
              tok,
              newEmail,
              code,
            );
            const latest = persistedRef.current;
            if (latest.mode === "cloud") {
              onUpdatePersisted({ ...latest, account });
            }
            void cloudMeQuery.refetch();
            void cloudIdentitiesQuery.refetch();
          }}
          onReauthRequired={(retry) => triggerWebReauth(retry)}
        />
        <DeleteAccountDialog
          open={deleteAccountOpen}
          onOpenChange={setDeleteAccountOpen}
          email={persisted.account.email}
          plan={
            cloudMeQuery.data?.entitlements?.plan ??
            persisted.entitlements?.plan
          }
          onDelete={async () => {
            const cur = persistedRef.current;
            if (cur.mode !== "cloud") return;
            const tok = await getValidAccessToken();
            await deleteCloudAccount(cur.controlPlaneUrl, tok, identity);
            await onBurnLogout();
          }}
          onReauthRequired={(retry) => triggerWebReauth(retry)}
        />
        <StepUpReauthDialog
          open={reauthOpen}
          onOpenChange={(open) => {
            setReauthOpen(open);
            if (!open) pendingReauthRetryRef.current = null;
          }}
          email={persisted.account.email}
          identities={cloudIdentitiesQuery.data}
          onStartEmailReauth={async () => {
            const cur = persistedRef.current;
            if (cur.mode !== "cloud") {
              throw new Error("not signed in");
            }
            const tok = await getValidAccessToken();
            return startCloudReauthEmail(cur.controlPlaneUrl, tok);
          }}
          onVerifyEmailReauth={async (code) => {
            const cur = persistedRef.current;
            if (cur.mode !== "cloud") return;
            const tok = await getValidAccessToken();
            await verifyCloudReauthEmail(cur.controlPlaneUrl, tok, code);
          }}
          onVerified={runWebReauthRetry}
        />
      </>
    ) : null;

  const hubHost = useMemo<HubWorkbenchHost | undefined>(() => {
    if (!defaultCloudHost || cloudHosts.length === 0) return undefined;
    return {
      page: section,
      onPageChange: setSection,
      onInboxChange: handleInboxChange,
      deviceSelector,
      renderNavigation,
      renderPage,
      navigateTarget,
      onNavigateHandled: handleNavigateHandled,
    };
  }, [
    defaultCloudHost,
    cloudHosts.length,
    section,
    setSection,
    handleInboxChange,
    deviceSelector,
    renderNavigation,
    renderPage,
    navigateTarget,
    handleNavigateHandled,
  ]);

  // Mount ONE persistent Workbench App once at least one E2EE host is ready;
  // additional hosts seamlessly appear in HostRegistryProvider without remounting.
  if (hubHost && defaultCloudHost && cloudHosts.length > 0) {
    return (
      <>
        <HostRegistryProvider
          hosts={cloudHosts}
          localHost={null}
          nodeDirectory={cloudDirectory}
          nodeDirectoryLoaded={true}
          reconnectPeer={handleReconnectPeer}
        >
          <HostProvider host={defaultCloudHost}>
            <App
              key={
                persisted.mode === "cloud"
                  ? persisted.account.id
                  : persisted.hostId
              }
              hub={hubHost}
            />
          </HostProvider>
        </HostRegistryProvider>
        {cloudDialogs}
      </>
    );
  }

  // Fallback shell while waiting for endorsement, online hosts, or initial E2EE handshakes
  const erroredTargets = targetHosts.filter(
    (t) => tunnels[t.hostId]?.status === "error",
  );
  const allTargetsErrored =
    targetHosts.length > 0 && erroredTargets.length === targetHosts.length;
  const firstTargetError = erroredTargets
    .map((t) => tunnels[t.hostId]?.error)
    .find(Boolean);
  const hasOfflineVerifiedHosts =
    persisted.mode === "cloud" &&
    verifiedHosts.length > 0 &&
    targetHosts.length === 0;

  const noop = () => {};
  return (
    <WorkbenchShell
      className="hub-workbench-shell"
      customNavigation={renderNavigation}
      secondarySidebarWidth={preferences.secondarySidebarWidth}
      page="agents"
      providers={[]}
      onPreview={noop}
      onAgents={() => setSection("agents")}
      onTasks={() => setSection("tasks")}
      onAutomations={() => setSection("automations")}
      onSkills={noop}
      onUsageStats={noop}
      onSettings={() => setSection("settings")}
      onPlugins={noop}
    >
      {section !== "agents" &&
      section !== "tasks" &&
      section !== "automations" ? (
        renderPage(section)
      ) : (
        <div className="workspace-frame agents-frame">
          <main className="workbench">
            <div className="flex flex-1 items-center justify-center p-6">
              {!isCloudEndorsed ? (
                <div className="cloud-web-pending-card">
                  <div className="cloud-web-pending-mark">
                    <span className="cloud-web-pending-ring" aria-hidden="true" />
                    <LeverMark size={52} />
                  </div>
                  <div className="flex flex-col items-center gap-1.5">
                    <h1 className="text-[20px] leading-[1.3] font-semibold tracking-[-0.025em] text-foreground">
                      {t("cloudWeb.emptyPendingTitle")}
                    </h1>
                    <p className="max-w-[360px] text-[13px] leading-[1.6] text-muted-foreground">
                      {t("cloudWeb.emptyPendingDesc", {
                        device: persisted.deviceName,
                      })}
                    </p>
                  </div>
                  {selfSafetyCode && (
                    <div className="cloud-web-pending-codebox">
                      <span className="text-[12px] font-medium text-muted-foreground">
                        {t("cloudWeb.emptyPendingCodeLabel")}
                      </span>
                      <div className="cloud-web-pending-digits">
                        <span className="cloud-web-pending-part">
                          {selfSafetyCode.slice(0, 4)}
                        </span>
                        <span
                          className="cloud-web-pending-sep"
                          aria-hidden="true"
                        >
                          ·
                        </span>
                        <span className="cloud-web-pending-part">
                          {selfSafetyCode.slice(-4)}
                        </span>
                      </div>
                      <span className="text-[12px] text-muted-foreground">
                        {persisted.deviceName}
                        {cloudMeQuery.data?.account.email
                          ? ` · ${cloudMeQuery.data.account.email}`
                          : ""}
                      </span>
                    </div>
                  )}
                  <div className="cloud-web-pending-steps">
                    <div className="cloud-web-pending-step" data-state="done">
                      <span className="cloud-web-pending-step-dot">
                        <Check className="size-[11px]" aria-hidden="true" />
                      </span>
                      <span>{t("cloudWeb.emptyPendingStep1")}</span>
                    </div>
                    <div className="cloud-web-pending-step" data-state="active">
                      <span className="cloud-web-pending-step-dot tabular-nums">
                        2
                      </span>
                      <span>{t("cloudWeb.emptyPendingStep2")}</span>
                    </div>
                    <div className="cloud-web-pending-step">
                      <span className="cloud-web-pending-step-dot tabular-nums">
                        3
                      </span>
                      <span>{t("cloudWeb.emptyPendingStep3")}</span>
                    </div>
                  </div>
                  {trustedApproverNames.length > 0 ? (
                    <p className="text-[12px] text-muted-foreground">
                      {t("cloudWeb.emptyPendingNotified", {
                        devices: trustedApproverNames.join(" · "),
                      })}
                    </p>
                  ) : (
                    <p className="text-[12px] text-muted-foreground">
                      {t("cloudWeb.emptyPendingFallback", {
                        device: persisted.deviceName,
                      })}
                    </p>
                  )}
                  <div className="flex flex-wrap items-center justify-center gap-2">
                    <Button
                      size="sm"
                      variant="ghost"
                      onClick={() => void handleFullLogout()}
                    >
                      <LogOut data-icon="inline-start" />
                      {t("cloudNav.webSessionBurn")}
                    </Button>
                  </div>
                </div>
              ) : (
              <Empty>
                <EmptyHeader>
                  <div className="mb-2 flex justify-center">
                    <LeverMark size={48} />
                  </div>
                  <EmptyTitle>
                    {allTargetsErrored
                        ? t("cloudWeb.emptyErrorTitle")
                        : targetHosts.length > 0
                          ? t("cloudWeb.emptyConnectingTitle")
                          : hasOfflineVerifiedHosts
                            ? t("cloudWeb.emptyOfflineHostsTitle")
                            : t("cloudWeb.emptyNoHostsTitle")}
                  </EmptyTitle>
                  <EmptyDescription>
                    {allTargetsErrored
                        ? firstTargetError || t("cloudWeb.emptyErrorDesc")
                        : targetHosts.length > 0
                          ? targetHosts.length > 1
                            ? t("cloudWeb.emptyConnectingMultiDesc", {
                                count: targetHosts.length,
                              })
                            : t("cloudWeb.emptyConnectingSingleDesc")
                          : hasOfflineVerifiedHosts
                            ? t("cloudWeb.emptyOfflineHostsDesc")
                            : t("cloudWeb.emptyNoHostsDesc")}
                  </EmptyDescription>
                </EmptyHeader>
                <div className="flex flex-wrap items-center justify-center gap-2">
                  {allTargetsErrored && (
                    <Button
                      size="sm"
                      variant="outline"
                      onClick={() => {
                        for (const target of erroredTargets) {
                          reconnectHost(target.hostId);
                        }
                      }}
                    >
                      <RefreshCw data-icon="inline-start" />
                      {t("cloudWeb.retryConnect")}
                    </Button>
                  )}
                  {hasOfflineVerifiedHosts && (
                    <>
                      <Button
                        size="sm"
                        variant="outline"
                        onClick={() =>
                          void qc.invalidateQueries({
                            queryKey: ["cloud-web:devices"],
                          })
                        }
                      >
                        <RefreshCw data-icon="inline-start" />
                        {t("cloudWeb.refreshStatus")}
                      </Button>
                      <Button
                        size="sm"
                        variant="outline"
                        onClick={() => setSection("devices")}
                      >
                        {t("cloudWeb.viewDevices")}
                      </Button>
                    </>
                  )}
                  <Button
                    size="sm"
                    variant="ghost"
                    onClick={() => void handleFullLogout()}
                  >
                    <LogOut data-icon="inline-start" />
                    {t("cloudNav.webSessionBurn")}
                  </Button>
                </div>
              </Empty>
              )}
            </div>
          </main>
        </div>
      )}
      {cloudDialogs}
    </WorkbenchShell>
  );
}
