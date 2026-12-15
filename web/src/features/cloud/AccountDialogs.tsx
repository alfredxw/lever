import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { Check, Loader2, ShieldAlert, ShieldCheck, X } from "lucide-react";
import { toast } from "sonner";
import {
  OAuthProviderIcon,
  oauthProviderLabel,
} from "@/cloud/OAuthProviderButtons";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { cn } from "@/lib/utils";
import { AccountAvatar } from "./AccountAvatar";
import {
  ACCOUNT_AVATAR_COLORS,
  ACCOUNT_AVATAR_EMOJIS,
  accountDisplayName,
  isReauthRequiredError,
  type CloudAccountAvatar,
  type CloudAuthIdentity,
} from "./cloudStatusModel";

const MAX_DISPLAY_NAME_RUNES = 40;

function runeLength(str: string): number {
  return Array.from(str).length;
}

export function EditProfileDialog({
  open,
  onOpenChange,
  displayName,
  email,
  avatar,
  onSave,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  displayName?: string;
  email?: string;
  avatar?: CloudAccountAvatar;
  onSave: (patch: {
    displayName: string;
    avatar: CloudAccountAvatar | null;
  }) => Promise<void>;
}) {
  const { t } = useTranslation();
  const [name, setName] = useState(displayName ?? "");
  const [kind, setKind] = useState<"monogram" | "emoji">(
    avatar?.kind === "emoji" ? "emoji" : "monogram",
  );
  const [color, setColor] = useState(avatar?.color || "default");
  const [emoji, setEmoji] = useState(
    avatar?.kind === "emoji" && avatar.value
      ? avatar.value
      : ACCOUNT_AVATAR_EMOJIS[0],
  );
  const [saving, setSaving] = useState(false);

  useEffect(() => {
    if (!open) return;
    setName(displayName ?? "");
    setKind(avatar?.kind === "emoji" ? "emoji" : "monogram");
    setColor(avatar?.color || "default");
    setEmoji(
      avatar?.kind === "emoji" && avatar.value
        ? avatar.value
        : ACCOUNT_AVATAR_EMOJIS[0],
    );
  }, [open, displayName, avatar]);

  const trimmedName = name.trim();
  const count = runeLength(trimmedName);
  const tooLong = count > MAX_DISPLAY_NAME_RUNES;

  const previewAvatar: CloudAccountAvatar | undefined =
    kind === "emoji"
      ? { kind: "emoji", color, value: emoji }
      : color === "default"
        ? undefined
        : { kind: "monogram", color };

  const resolvedPreviewName = accountDisplayName(
    trimmedName,
    email,
    t("cloudAccount.defaultUserName"),
  );

  const handleSubmit = async () => {
    if (tooLong || saving) return;
    setSaving(true);
    try {
      const nextAvatar: CloudAccountAvatar | null =
        kind === "emoji"
          ? { kind: "emoji", color, value: emoji }
          : color === "default"
            ? null
            : { kind: "monogram", color };
      await onSave({
        displayName: trimmedName,
        avatar: nextAvatar,
      });
      toast.success(t("cloudAccount.profileSavedToast"));
      onOpenChange(false);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err));
    } finally {
      setSaving(false);
    }
  };

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-[440px]">
        <DialogHeader>
          <DialogTitle>{t("cloudAccount.editProfileTitle")}</DialogTitle>
          <DialogDescription>
            {t("cloudAccount.editProfileDescription")}
          </DialogDescription>
        </DialogHeader>

        <div className="space-y-4">
          {/* Live preview */}
          <div className="flex items-center gap-3.5 rounded-xl border border-border/70 bg-muted/30 px-3.5 py-3">
            <AccountAvatar
              displayName={trimmedName}
              email={email}
              avatar={previewAvatar}
              size="xl"
            />
            <div className="min-w-0 flex-1">
              <div className="truncate text-sm font-semibold text-foreground">
                {resolvedPreviewName}
              </div>
              {email && (
                <div className="truncate text-xs text-muted-foreground">
                  {email}
                </div>
              )}
              {!trimmedName && (
                <div className="mt-0.5 text-[11px] text-muted-foreground">
                  {t("cloudAccount.fallbackPreviewHint")}
                </div>
              )}
            </div>
          </div>

          {/* Display name */}
          <div className="space-y-1.5">
            <div className="flex items-center justify-between gap-2">
              <label
                htmlFor="cloud-profile-display-name"
                className="text-xs font-medium text-foreground"
              >
                {t("cloudAccount.displayNameLabel")}
              </label>
              <span
                className={cn(
                  "text-[11px] tabular-nums",
                  tooLong ? "text-destructive" : "text-muted-foreground",
                )}
              >
                {count}/{MAX_DISPLAY_NAME_RUNES}
              </span>
            </div>
            <div className="flex items-center gap-1.5">
              <Input
                id="cloud-profile-display-name"
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder={t("cloudAccount.displayNamePlaceholder")}
                disabled={saving}
                maxLength={80}
                onKeyDown={(e) => {
                  if (e.key === "Enter") {
                    e.preventDefault();
                    void handleSubmit();
                  }
                }}
              />
              {name.length > 0 && (
                <Button
                  type="button"
                  size="icon-sm"
                  variant="ghost"
                  title={t("cloudAccount.clearDisplayName")}
                  aria-label={t("cloudAccount.clearDisplayName")}
                  disabled={saving}
                  onClick={() => setName("")}
                >
                  <X className="size-3.5" />
                </Button>
              )}
            </div>
            <p className="text-[11px] leading-relaxed text-muted-foreground">
              {t("cloudAccount.displayNameHint")}
            </p>
          </div>

          {/* Avatar mode */}
          <div className="space-y-2.5">
            <div className="flex items-center justify-between gap-2">
              <span className="text-xs font-medium text-foreground">
                {t("cloudAccount.avatarStyleLabel")}
              </span>
              <ToggleGroup
                type="single"
                variant="segmented"
                value={kind}
                onValueChange={(v) => {
                  if (v === "monogram" || v === "emoji") setKind(v);
                }}
              >
                <ToggleGroupItem value="monogram" size="sm">
                  {t("cloudAccount.avatarKindMonogram")}
                </ToggleGroupItem>
                <ToggleGroupItem value="emoji" size="sm">
                  {t("cloudAccount.avatarKindEmoji")}
                </ToggleGroupItem>
              </ToggleGroup>
            </div>

            {/* Color palette */}
            <div className="grid grid-cols-10 gap-1.5">
              {ACCOUNT_AVATAR_COLORS.map((swatch) => {
                const selected = color === swatch.id;
                return (
                  <button
                    key={swatch.id}
                    type="button"
                    className={cn(
                      "relative inline-flex size-7 items-center justify-center rounded-full transition-transform",
                      "outline-none focus:outline-none focus-visible:outline-none",
                      selected
                        ? "scale-105 shadow-[inset_0_0_0_2px_var(--background),0_0_0_1.5px_var(--foreground)]"
                        : "opacity-85 hover:scale-105 hover:opacity-100",
                    )}
                    style={{
                      background: swatch.background,
                      color: swatch.foreground,
                    }}
                    title={swatch.id}
                    aria-label={swatch.id}
                    aria-pressed={selected}
                    disabled={saving}
                    onClick={() => setColor(swatch.id)}
                  >
                    {selected && <Check className="size-3.5" strokeWidth={2.5} />}
                  </button>
                );
              })}
            </div>

            {/* Emoji picker */}
            {kind === "emoji" && (
              <div className="grid grid-cols-6 gap-1.5 pt-0.5">
                {ACCOUNT_AVATAR_EMOJIS.map((item) => {
                  const selected = emoji === item;
                  return (
                    <button
                      key={item}
                      type="button"
                      className={cn(
                        "inline-flex h-8 items-center justify-center rounded-lg border text-base transition-colors",
                        "outline-none focus:outline-none focus-visible:outline-none",
                        selected
                          ? "border-foreground/50 bg-accent"
                          : "border-border/70 bg-transparent hover:bg-accent/50",
                      )}
                      aria-pressed={selected}
                      disabled={saving}
                      onClick={() => setEmoji(item)}
                    >
                      {item}
                    </button>
                  );
                })}
              </div>
            )}
          </div>
        </div>

        <DialogFooter>
          <Button
            type="button"
            variant="outline"
            size="sm"
            disabled={saving}
            onClick={() => onOpenChange(false)}
          >
            {t("common.cancel")}
          </Button>
          <Button
            type="button"
            size="sm"
            disabled={saving || tooLong}
            onClick={() => void handleSubmit()}
          >
            {saving && <Loader2 className="mr-1.5 size-3.5 animate-spin" />}
            {t("common.save")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export function StepUpReauthDialog({
  open,
  onOpenChange,
  email,
  identities,
  pendingOAuthProvider,
  onStartEmailReauth,
  onVerifyEmailReauth,
  onStartOAuthReauth,
  onVerified,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  email?: string;
  identities?: readonly CloudAuthIdentity[];
  pendingOAuthProvider?: string | null;
  onStartEmailReauth: () => Promise<{ email?: string; expiresIn: number }>;
  onVerifyEmailReauth: (code: string) => Promise<void>;
  onStartOAuthReauth?: (provider: string) => Promise<void>;
  onVerified: () => void | Promise<void>;
}) {
  const { t } = useTranslation();
  const [sentEmail, setSentEmail] = useState<string | null>(null);
  const [code, setCode] = useState("");
  const [sending, setSending] = useState(false);
  const [verifying, setVerifying] = useState(false);
  const [startingOAuth, setStartingOAuth] = useState<string | null>(null);

  useEffect(() => {
    if (!open) {
      setSentEmail(null);
      setCode("");
      setSending(false);
      setVerifying(false);
      setStartingOAuth(null);
    }
  }, [open]);

  const linkedOAuth = (identities ?? []).filter(
    (id) =>
      id.provider === "google" ||
      id.provider === "github" ||
      id.provider === "apple",
  );

  const handleSendCode = async () => {
    setSending(true);
    try {
      const res = await onStartEmailReauth();
      setSentEmail(res.email || email || "");
      toast.success(t("cloudAccount.reauthCodeSentToast"));
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err));
    } finally {
      setSending(false);
    }
  };

  const handleVerifyCode = async () => {
    const trimmed = code.trim();
    if (!trimmed || verifying) return;
    setVerifying(true);
    try {
      await onVerifyEmailReauth(trimmed);
      toast.success(t("cloudAccount.reauthVerifiedToast"));
      onOpenChange(false);
      await onVerified();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err));
    } finally {
      setVerifying(false);
    }
  };

  const handleOAuth = async (provider: string) => {
    if (!onStartOAuthReauth) return;
    setStartingOAuth(provider);
    try {
      await onStartOAuthReauth(provider);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err));
    } finally {
      setStartingOAuth(null);
    }
  };

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-[420px]">
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2">
            <ShieldCheck className="size-4 text-foreground" />
            {t("cloudAccount.reauthTitle")}
          </DialogTitle>
          <DialogDescription>
            {t("cloudAccount.reauthDescription")}
          </DialogDescription>
        </DialogHeader>

        <div className="space-y-3.5">
          {onStartOAuthReauth && linkedOAuth.length > 0 && (
            <div className="space-y-2">
              <div className="text-xs font-medium text-muted-foreground">
                {t("cloudAccount.reauthWithOAuth")}
              </div>
              <div className="flex flex-wrap gap-2">
                {linkedOAuth.map((item) => {
                  const busy =
                    startingOAuth === item.provider ||
                    pendingOAuthProvider === item.provider;
                  return (
                    <Button
                      key={item.provider}
                      type="button"
                      size="sm"
                      variant="outline"
                      disabled={Boolean(startingOAuth) || Boolean(pendingOAuthProvider)}
                      onClick={() => void handleOAuth(item.provider)}
                    >
                      {busy ? (
                        <Loader2 className="mr-1.5 size-3.5 animate-spin" />
                      ) : (
                        <OAuthProviderIcon
                          provider={item.provider}
                          className="mr-1.5 size-3.5"
                        />
                      )}
                      {oauthProviderLabel(item.provider)}
                    </Button>
                  );
                })}
              </div>
              {pendingOAuthProvider && (
                <p className="text-xs text-muted-foreground">
                  {t("cloudNav.oauthWaiting", {
                    provider: oauthProviderLabel(pendingOAuthProvider),
                  })}
                </p>
              )}
              <div className="relative py-1 text-center text-[11px] text-muted-foreground">
                <span className="bg-background px-2">
                  {t("cloudAccount.reauthOrEmail")}
                </span>
              </div>
            </div>
          )}

          {!sentEmail ? (
            <div className="space-y-2.5 rounded-xl border border-border/70 bg-muted/25 p-3">
              <div className="text-xs text-muted-foreground">
                {t("cloudAccount.reauthEmailHint", {
                  email: email || t("cloudAccount.currentEmailFallback"),
                })}
              </div>
              <Button
                type="button"
                size="sm"
                variant="default"
                className="w-full"
                disabled={sending || Boolean(pendingOAuthProvider)}
                onClick={() => void handleSendCode()}
              >
                {sending && <Loader2 className="mr-1.5 size-3.5 animate-spin" />}
                {t("cloudAccount.reauthSendCode")}
              </Button>
            </div>
          ) : (
            <form
              className="space-y-2.5"
              onSubmit={(e) => {
                e.preventDefault();
                void handleVerifyCode();
              }}
            >
              <div className="text-xs text-muted-foreground">
                {t("cloudAccount.reauthCodeSentTo", { email: sentEmail })}
              </div>
              <Input
                inputMode="numeric"
                className="font-mono tracking-widest"
                placeholder={t("cloudNav.otpPlaceholder")}
                value={code}
                onChange={(e) => setCode(e.target.value)}
                disabled={verifying}
                autoFocus
              />
              <div className="flex items-center justify-between gap-2">
                <Button
                  type="button"
                  variant="ghost"
                  size="sm"
                  disabled={sending || verifying}
                  onClick={() => void handleSendCode()}
                >
                  {t("cloudNav.resend")}
                </Button>
                <Button
                  type="submit"
                  size="sm"
                  disabled={!code.trim() || verifying}
                >
                  {verifying && (
                    <Loader2 className="mr-1.5 size-3.5 animate-spin" />
                  )}
                  {t("cloudAccount.reauthVerifyBtn")}
                </Button>
              </div>
            </form>
          )}
        </div>

        <DialogFooter>
          <Button
            type="button"
            variant="outline"
            size="sm"
            onClick={() => onOpenChange(false)}
          >
            {t("common.cancel")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export function ChangeEmailDialog({
  open,
  onOpenChange,
  currentEmail,
  hasEmailIdentity,
  onStartChange,
  onConfirmChange,
  onReauthRequired,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  currentEmail?: string;
  hasEmailIdentity: boolean;
  onStartChange: (newEmail: string) => Promise<void>;
  onConfirmChange: (newEmail: string, code: string) => Promise<void>;
  onReauthRequired: (retry: () => Promise<void>) => void;
}) {
  const { t } = useTranslation();
  const [newEmail, setNewEmail] = useState("");
  const [code, setCode] = useState("");
  const [step, setStep] = useState<"email" | "code">("email");
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    if (!open) {
      setNewEmail("");
      setCode("");
      setStep("email");
      setBusy(false);
    }
  }, [open]);

  const sendCode = async (targetEmail: string) => {
    setBusy(true);
    try {
      await onStartChange(targetEmail);
      setStep("code");
      toast.success(t("cloudAccount.emailChangeCodeSentToast"));
    } catch (err) {
      if (isReauthRequiredError(err)) {
        onReauthRequired(async () => {
          await sendCode(targetEmail);
        });
        return;
      }
      toast.error(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  };

  const confirmCode = async (targetEmail: string, otp: string) => {
    setBusy(true);
    try {
      await onConfirmChange(targetEmail, otp);
      toast.success(t("cloudAccount.emailChangedToast"));
      onOpenChange(false);
    } catch (err) {
      if (isReauthRequiredError(err)) {
        onReauthRequired(async () => {
          await confirmCode(targetEmail, otp);
        });
        return;
      }
      toast.error(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  };

  const trimmedEmail = newEmail.trim();

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-[420px]">
        <DialogHeader>
          <DialogTitle>
            {hasEmailIdentity
              ? t("cloudAccount.changeEmailTitle")
              : t("cloudAccount.linkEmailTitle")}
          </DialogTitle>
          <DialogDescription>
            {hasEmailIdentity
              ? t("cloudAccount.changeEmailDescription", {
                  email: currentEmail || "",
                })
              : t("cloudAccount.linkEmailDescription")}
          </DialogDescription>
        </DialogHeader>

        {step === "email" ? (
          <form
            className="space-y-3"
            onSubmit={(e) => {
              e.preventDefault();
              if (!trimmedEmail || busy) return;
              void sendCode(trimmedEmail);
            }}
          >
            <div className="space-y-1.5">
              <label
                htmlFor="cloud-new-email-input"
                className="text-xs font-medium text-foreground"
              >
                {t("cloudAccount.newEmailLabel")}
              </label>
              <Input
                id="cloud-new-email-input"
                type="email"
                placeholder={t("cloudNav.emailPlaceholder")}
                value={newEmail}
                onChange={(e) => setNewEmail(e.target.value)}
                disabled={busy}
                autoFocus
              />
            </div>
            <DialogFooter>
              <Button
                type="button"
                variant="outline"
                size="sm"
                disabled={busy}
                onClick={() => onOpenChange(false)}
              >
                {t("common.cancel")}
              </Button>
              <Button
                type="submit"
                size="sm"
                disabled={!trimmedEmail || busy}
              >
                {busy && <Loader2 className="mr-1.5 size-3.5 animate-spin" />}
                {t("cloudAccount.sendVerificationCode")}
              </Button>
            </DialogFooter>
          </form>
        ) : (
          <form
            className="space-y-3"
            onSubmit={(e) => {
              e.preventDefault();
              if (!code.trim() || busy) return;
              void confirmCode(trimmedEmail, code.trim());
            }}
          >
            <p className="text-xs leading-relaxed text-muted-foreground">
              {t("cloudAccount.emailChangeOtpHint", { email: trimmedEmail })}
            </p>
            <Input
              inputMode="numeric"
              className="font-mono tracking-widest"
              placeholder={t("cloudNav.otpPlaceholder")}
              value={code}
              onChange={(e) => setCode(e.target.value)}
              disabled={busy}
              autoFocus
            />
            <div className="flex items-center justify-between text-xs">
              <button
                type="button"
                className="text-muted-foreground underline-offset-4 hover:text-foreground hover:underline"
                onClick={() => {
                  setStep("email");
                  setCode("");
                }}
              >
                {t("cloudNav.changeEmail")}
              </button>
              <button
                type="button"
                className="text-muted-foreground underline-offset-4 hover:text-foreground hover:underline"
                disabled={busy}
                onClick={() => void sendCode(trimmedEmail)}
              >
                {t("cloudNav.resend")}
              </button>
            </div>
            <DialogFooter>
              <Button
                type="button"
                variant="outline"
                size="sm"
                disabled={busy}
                onClick={() => onOpenChange(false)}
              >
                {t("common.cancel")}
              </Button>
              <Button
                type="submit"
                size="sm"
                disabled={!code.trim() || busy}
              >
                {busy && <Loader2 className="mr-1.5 size-3.5 animate-spin" />}
                {t("cloudAccount.confirmEmailChange")}
              </Button>
            </DialogFooter>
          </form>
        )}
      </DialogContent>
    </Dialog>
  );
}

export function DeleteAccountDialog({
  open,
  onOpenChange,
  email,
  plan,
  onDelete,
  onReauthRequired,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  email?: string;
  plan?: string;
  onDelete: () => Promise<void>;
  onReauthRequired: (retry: () => Promise<void>) => void;
}) {
  const { t } = useTranslation();
  const [confirmText, setConfirmText] = useState("");
  const [deleting, setDeleting] = useState(false);

  useEffect(() => {
    if (!open) {
      setConfirmText("");
      setDeleting(false);
    }
  }, [open]);

  const expected = (email ?? "").trim();
  const matches =
    !expected || confirmText.trim().toLowerCase() === expected.toLowerCase();
  const isPaidPlan = Boolean(plan && plan.toLowerCase() !== "free");

  const runDelete = async () => {
    setDeleting(true);
    try {
      await onDelete();
      toast.success(t("cloudAccount.accountDeletedToast"));
      onOpenChange(false);
    } catch (err) {
      if (isReauthRequiredError(err)) {
        onReauthRequired(async () => {
          await runDelete();
        });
        return;
      }
      toast.error(err instanceof Error ? err.message : String(err));
    } finally {
      setDeleting(false);
    }
  };

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-[440px]">
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2 text-destructive">
            <ShieldAlert className="size-4" />
            {t("cloudAccount.deleteTitle")}
          </DialogTitle>
          <DialogDescription>
            {t("cloudAccount.deleteDescription")}
          </DialogDescription>
        </DialogHeader>

        <div className="space-y-3">
          <div className="space-y-1.5 rounded-xl border border-destructive/30 bg-destructive/5 p-3 text-xs leading-relaxed text-foreground">
            <div>• {t("cloudAccount.deleteBulletCloud")}</div>
            {isPaidPlan && (
              <div>• {t("cloudAccount.deleteBulletBilling")}</div>
            )}
            <div>• {t("cloudAccount.deleteBulletLocalSafe")}</div>
          </div>

          {expected && (
            <div className="space-y-1.5">
              <label
                htmlFor="cloud-delete-confirm-email"
                className="text-xs font-medium text-foreground"
              >
                {t("cloudAccount.deleteConfirmPrompt", { email: expected })}
              </label>
              <Input
                id="cloud-delete-confirm-email"
                type="email"
                placeholder={expected}
                value={confirmText}
                onChange={(e) => setConfirmText(e.target.value)}
                disabled={deleting}
              />
            </div>
          )}
        </div>

        <DialogFooter>
          <Button
            type="button"
            variant="outline"
            size="sm"
            disabled={deleting}
            onClick={() => onOpenChange(false)}
          >
            {t("common.cancel")}
          </Button>
          <Button
            type="button"
            variant="destructive"
            size="sm"
            disabled={!matches || deleting}
            onClick={() => void runDelete()}
          >
            {deleting && <Loader2 className="mr-1.5 size-3.5 animate-spin" />}
            {t("cloudAccount.deleteConfirmBtn")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
