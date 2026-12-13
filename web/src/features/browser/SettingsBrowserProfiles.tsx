import { useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import {
  Check,
  Download,
  Globe,
  MoreVertical,
  Plus,
  Trash2,
  X,
} from "lucide-react";
import { toast } from "sonner";
import { useHost } from "@/api/hostContext";
import { Browser, isDesktopApp, type BrowserProfile } from "@/api/desktop";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { Input } from "@/components/ui/input";
import { usePreferences } from "@/features/settings/Preferences";
import { BrowserImportDialog } from "./BrowserImportDialog";
import {
  BROWSER_PROFILE_MAX_COUNT,
  BROWSER_PROFILE_NAME_MAX_LENGTH,
  createBrowserProfileId,
  DEFAULT_BROWSER_PROFILE_ID,
  isBuiltInBrowserProfileId,
  resolveDefaultBrowserProfileId,
  resolvePersistentBrowserProfiles,
  uniqueBrowserProfileName,
} from "./browserProfiles";

export function SettingsBrowserProfiles() {
  const { t } = useTranslation();
  const host = useHost();
  const desktopLocal = isDesktopApp() && !host.isRemote;
  const { preferences, updatePreferences } = usePreferences();

  const persistentProfiles = useMemo(
    () => resolvePersistentBrowserProfiles(preferences.browserProfiles),
    [preferences.browserProfiles],
  );
  const defaultProfileId = useMemo(
    () =>
      resolveDefaultBrowserProfileId(
        preferences.browserProfiles,
        preferences.browserDefaultProfileId,
      ),
    [preferences.browserProfiles, preferences.browserDefaultProfileId],
  );
  const atLimit = preferences.browserProfiles.length >= BROWSER_PROFILE_MAX_COUNT;

  const [importDialogState, setImportDialogState] = useState<{
    open: boolean;
    targetProfileId?: string;
  }>({ open: false });
  const [renamingId, setRenamingId] = useState<string | null>(null);
  const [renameDraft, setRenameDraft] = useState("");
  const [pendingClear, setPendingClear] = useState<BrowserProfile | null>(null);
  const [pendingRemove, setPendingRemove] = useState<BrowserProfile | null>(null);
  const [busy, setBusy] = useState(false);

  function profileLabel(profile: BrowserProfile): string {
    if (profile.id === DEFAULT_BROWSER_PROFILE_ID) {
      return t("browser.profileDefault");
    }
    return profile.name;
  }

  function handleCreateBlankProfile() {
    if (atLimit) return;
    const name = uniqueBrowserProfileName(
      t("browser.profiles.newDefaultName"),
      persistentProfiles,
    );
    const created: BrowserProfile = {
      id: createBrowserProfileId(),
      name,
      kind: "persistent",
    };
    updatePreferences({
      browserProfiles: [...preferences.browserProfiles, created],
    });
    setRenamingId(created.id);
    setRenameDraft(created.name);
  }

  function commitRename(profileId: string) {
    const trimmed = renameDraft.trim().slice(0, BROWSER_PROFILE_NAME_MAX_LENGTH);
    setRenamingId(null);
    if (!trimmed) return;
    updatePreferences({
      browserProfiles: preferences.browserProfiles.map((profile) =>
        profile.id === profileId ? { ...profile, name: trimmed } : profile,
      ),
    });
  }

  async function confirmClearProfile() {
    if (!pendingClear || busy) return;
    const target = pendingClear;
    setBusy(true);
    try {
      await Browser.clearProfileData(target.id, "all");
      toast.success(
        t("browser.profiles.clearedToast", { name: profileLabel(target) }),
      );
      setPendingClear(null);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : t("common.error"));
    } finally {
      setBusy(false);
    }
  }

  async function confirmRemoveProfile() {
    if (!pendingRemove || busy) return;
    const target = pendingRemove;
    setBusy(true);
    try {
      await Browser.clearProfileData(target.id, "all");
      const nextProfiles = preferences.browserProfiles.filter(
        (profile) => profile.id !== target.id,
      );
      updatePreferences({
        browserProfiles: nextProfiles,
        ...(preferences.browserDefaultProfileId === target.id
          ? { browserDefaultProfileId: DEFAULT_BROWSER_PROFILE_ID }
          : {}),
      });
      toast.success(
        t("browser.profiles.removedToast", { name: profileLabel(target) }),
      );
      setPendingRemove(null);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : t("common.error"));
    } finally {
      setBusy(false);
    }
  }

  return (
    <section
      className="flex flex-col gap-2"
      aria-labelledby="settings-browser-profiles-heading"
    >
      <div className="flex flex-wrap items-center justify-between gap-2 px-0.5">
        <h3
          id="settings-browser-profiles-heading"
          className="text-sm font-semibold"
        >
          {t("browser.profiles.sectionTitle")}
        </h3>
        {desktopLocal && (
          <div className="flex items-center gap-1.5">
            <Button
              type="button"
              size="xs"
              variant="outline"
              disabled={atLimit}
              onClick={handleCreateBlankProfile}
            >
              <Plus data-icon="inline-start" />
              {t("browser.profiles.addBlank")}
            </Button>
            <Button
              type="button"
              size="xs"
              variant="outline"
              onClick={() =>
                setImportDialogState({ open: true, targetProfileId: undefined })
              }
            >
              <Download data-icon="inline-start" />
              {t("browser.profiles.importAction")}
            </Button>
          </div>
        )}
      </div>

      <div className="panel-surface divide-y divide-border overflow-hidden rounded-[10px]">
        <div className="flex items-start gap-3 px-4 py-3.5">
          <span className="mt-0.5 flex size-8 shrink-0 items-center justify-center rounded-lg border border-border bg-background text-foreground">
            <Globe className="size-4" aria-hidden="true" />
          </span>
          <div className="min-w-0 flex-1">
            <div className="text-sm font-medium leading-snug">
              {t("browser.profiles.cardTitle")}
            </div>
            <p className="mt-0.5 text-xs leading-relaxed text-muted-foreground">
              {desktopLocal
                ? t("browser.profiles.cardDesc")
                : t("browser.profiles.desktopOnlyHint")}
            </p>
          </div>
        </div>

        {desktopLocal && (
          <div className="divide-y divide-border">
            {persistentProfiles.map((profile) => {
              const builtIn = isBuiltInBrowserProfileId(profile.id);
              const isDefault = profile.id === defaultProfileId;
              const isRenaming = renamingId === profile.id;
              const label = profileLabel(profile);
              return (
                <div
                  key={profile.id}
                  className="flex items-center justify-between gap-3 px-4 py-2.5"
                >
                  <div className="flex min-w-0 flex-1 items-center gap-2">
                    {isRenaming ? (
                      <form
                        className="flex min-w-0 flex-1 items-center gap-1.5"
                        onSubmit={(e) => {
                          e.preventDefault();
                          commitRename(profile.id);
                        }}
                      >
                        <Input
                          autoFocus
                          value={renameDraft}
                          maxLength={BROWSER_PROFILE_NAME_MAX_LENGTH}
                          onChange={(e) => setRenameDraft(e.target.value)}
                          onKeyDown={(e) => {
                            if (e.key === "Escape") {
                              setRenamingId(null);
                            }
                          }}
                          aria-label={t("browser.profiles.renameInputLabel")}
                          className="h-7 max-w-56 text-xs"
                        />
                        <Button
                          type="submit"
                          size="icon-xs"
                          variant="ghost"
                          aria-label={t("common.save")}
                        >
                          <Check className="size-3.5" />
                        </Button>
                        <Button
                          type="button"
                          size="icon-xs"
                          variant="ghost"
                          aria-label={t("common.cancel")}
                          onClick={() => setRenamingId(null)}
                        >
                          <X className="size-3.5" />
                        </Button>
                      </form>
                    ) : (
                      <>
                        <span className="truncate text-[13px] font-medium text-foreground">
                          {label}
                        </span>
                        {isDefault && (
                          <Badge
                            variant="outline"
                            className="h-5 px-2 text-[10.5px] font-medium text-muted-foreground"
                          >
                            {t("browser.profileDefault")}
                          </Badge>
                        )}
                      </>
                    )}
                  </div>

                  {!isRenaming && (
                    <DropdownMenu>
                      <DropdownMenuTrigger asChild>
                        <Button
                          type="button"
                          size="icon-xs"
                          variant="ghost"
                          aria-label={t("browser.profiles.rowActions", {
                            name: label,
                          })}
                        >
                          <MoreVertical className="size-3.5" />
                        </Button>
                      </DropdownMenuTrigger>
                      <DropdownMenuContent align="end" className="min-w-44">
                        <DropdownMenuItem
                          disabled={isDefault}
                          onSelect={() =>
                            updatePreferences({
                              browserDefaultProfileId: profile.id,
                            })
                          }
                        >
                          {t("browser.profiles.setDefault")}
                        </DropdownMenuItem>
                        <DropdownMenuItem
                          onSelect={() =>
                            setImportDialogState({
                              open: true,
                              targetProfileId: profile.id,
                            })
                          }
                        >
                          {t("browser.profiles.importIntoThis")}
                        </DropdownMenuItem>
                        {!builtIn && (
                          <DropdownMenuItem
                            onSelect={() => {
                              setRenamingId(profile.id);
                              setRenameDraft(profile.name);
                            }}
                          >
                            {t("browser.profiles.rename")}
                          </DropdownMenuItem>
                        )}
                        <DropdownMenuSeparator />
                        <DropdownMenuItem
                          onSelect={() => setPendingClear(profile)}
                        >
                          {t("browser.profiles.clearAll")}
                        </DropdownMenuItem>
                        {!builtIn && (
                          <DropdownMenuItem
                            variant="destructive"
                            onSelect={() => setPendingRemove(profile)}
                          >
                            <Trash2 className="mr-2 size-3.5" aria-hidden="true" />
                            {t("browser.profiles.remove")}
                          </DropdownMenuItem>
                        )}
                      </DropdownMenuContent>
                    </DropdownMenu>
                  )}
                </div>
              );
            })}
          </div>
        )}
      </div>

      {desktopLocal && (
        <>
          <BrowserImportDialog
            open={importDialogState.open}
            onOpenChange={(open) =>
              setImportDialogState((prev) => ({ ...prev, open }))
            }
            initialTargetProfileId={importDialogState.targetProfileId}
            userProfiles={preferences.browserProfiles}
            onCreateProfile={(profile) => {
              updatePreferences({
                browserProfiles: [...preferences.browserProfiles, profile],
              });
            }}
          />

          <Dialog
            open={pendingClear !== null}
            onOpenChange={(open) => {
              if (!open && !busy) setPendingClear(null);
            }}
          >
            <DialogContent>
              <DialogHeader>
                <DialogTitle>
                  {pendingClear &&
                    t("browser.profiles.clearConfirmTitle", {
                      name: profileLabel(pendingClear),
                    })}
                </DialogTitle>
                <DialogDescription>
                  {t("browser.profiles.clearConfirmDesc")}
                </DialogDescription>
              </DialogHeader>
              <DialogFooter>
                <Button
                  type="button"
                  variant="outline"
                  disabled={busy}
                  onClick={() => setPendingClear(null)}
                >
                  {t("common.cancel")}
                </Button>
                <Button
                  type="button"
                  variant="destructive"
                  disabled={busy}
                  onClick={() => void confirmClearProfile()}
                >
                  {t("browser.clear")}
                </Button>
              </DialogFooter>
            </DialogContent>
          </Dialog>

          <Dialog
            open={pendingRemove !== null}
            onOpenChange={(open) => {
              if (!open && !busy) setPendingRemove(null);
            }}
          >
            <DialogContent>
              <DialogHeader>
                <DialogTitle>
                  {pendingRemove &&
                    t("browser.profiles.removeConfirmTitle", {
                      name: profileLabel(pendingRemove),
                    })}
                </DialogTitle>
                <DialogDescription>
                  {t("browser.profiles.removeConfirmDesc")}
                </DialogDescription>
              </DialogHeader>
              <DialogFooter>
                <Button
                  type="button"
                  variant="outline"
                  disabled={busy}
                  onClick={() => setPendingRemove(null)}
                >
                  {t("common.cancel")}
                </Button>
                <Button
                  type="button"
                  variant="destructive"
                  disabled={busy}
                  onClick={() => void confirmRemoveProfile()}
                >
                  {t("browser.profiles.remove")}
                </Button>
              </DialogFooter>
            </DialogContent>
          </Dialog>
        </>
      )}
    </section>
  );
}
