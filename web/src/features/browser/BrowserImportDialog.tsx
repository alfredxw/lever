import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import {
  AlertCircle,
  ArrowLeft,
  Check,
  Globe,
  Plus,
  RefreshCw,
  Search,
} from "lucide-react";
import {
  Browser,
  desktopRuntime,
  type BrowserImportDomainSummary,
  type BrowserImportSource,
  type BrowserProfile,
} from "@/api/desktop";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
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
import {
  BROWSER_PROFILE_MAX_COUNT,
  createBrowserProfileId,
  defaultDomainsForUrl,
  extractHostFromUrl,
  parseCustomDomainInput,
  resolvePersistentBrowserProfiles,
  uniqueBrowserProfileName,
} from "./browserProfiles";
import {
  filterVisibleImportSources,
  isRetryableImportFailure,
  isSourceSelectable,
  parseBrowserImportFailureReason,
  stepForSelectedSource,
  suggestedImportedProfileName,
  type ImportScopeMode,
  type ImportTargetSelection,
  type ImportWizardStep,
} from "./browserImportLogic";

export interface BrowserImportDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  /** Pre-selected source when launched from a browser dropdown menu. */
  initialSource?: BrowserImportSource | null;
  /** Optional active page URL (used to default to per-site mode and pre-select matching domains). */
  currentUrl?: string;
  /** Optional target profile to pre-select when importing into a specific existing profile. */
  initialTargetProfileId?: string;
  userProfiles: readonly BrowserProfile[];
  onCreateProfile: (profile: BrowserProfile) => void;
  /** Called after a successful import so callers can activate/reload the target profile. */
  onImported?: (result: {
    targetProfileId: string;
    targetProfileName: string;
    imported: number;
    shouldReload: boolean;
  }) => void;
}

export function BrowserImportDialog({
  open,
  onOpenChange,
  initialSource = null,
  currentUrl,
  initialTargetProfileId,
  userProfiles,
  onCreateProfile,
  onImported,
}: BrowserImportDialogProps) {
  const { t } = useTranslation();
  const isMac = desktopRuntime().platform === "darwin";
  const persistentProfiles = useMemo(
    () => resolvePersistentBrowserProfiles(userProfiles),
    [userProfiles],
  );
  const canCreateProfile = userProfiles.length < BROWSER_PROFILE_MAX_COUNT;
  const currentHost = useMemo(() => extractHostFromUrl(currentUrl), [currentUrl]);

  const [sources, setSources] = useState<BrowserImportSource[] | null>(null);
  const [sourcesLoading, setSourcesLoading] = useState(false);
  const [selectedSource, setSelectedSource] =
    useState<BrowserImportSource | null>(null);
  const [step, setStep] = useState<ImportWizardStep>({ step: "sources" });
  const [sourceProfileDirectory, setSourceProfileDirectory] = useState("");
  const [scopeMode, setScopeMode] = useState<ImportScopeMode>("all");
  const [domains, setDomains] = useState<BrowserImportDomainSummary[] | null>(
    null,
  );
  const [domainsLoading, setDomainsLoading] = useState(false);
  const [selectedDomains, setSelectedDomains] = useState<string[]>([]);
  const [domainQuery, setDomainQuery] = useState("");
  const [customDomains, setCustomDomains] = useState<string[]>([]);
  const [target, setTarget] = useState<ImportTargetSelection>({ kind: "new" });

  const inFlightRef = useRef(false);
  const wasOpenRef = useRef(false);
  const domainRequestRef = useRef(0);
  const newProfileIdRef = useRef(createBrowserProfileId());

  const loadSources = useCallback(async () => {
    setSourcesLoading(true);
    try {
      const list = await Browser.listImportSources();
      setSources(list);
      return list;
    } catch {
      setSources([]);
      return [];
    } finally {
      setSourcesLoading(false);
    }
  }, []);

  const chooseSource = useCallback(
    (source: BrowserImportSource) => {
      setSelectedSource(source);
      setSourceProfileDirectory(source.profiles[0]?.directory ?? "");
      setDomains(null);
      setSelectedDomains([]);
      setCustomDomains([]);
      setDomainQuery("");
      setScopeMode(currentHost ? "domains" : "all");
      setStep(stepForSelectedSource(source));
    },
    [currentHost],
  );

  // Reset wizard state only on the closed -> open transition so saving a new
  // profile mid-flow never resets the completion step.
  useEffect(() => {
    if (!open) {
      wasOpenRef.current = false;
      return;
    }
    if (wasOpenRef.current) return;
    wasOpenRef.current = true;

    newProfileIdRef.current = createBrowserProfileId();
    inFlightRef.current = false;
    setDomainQuery("");
    setCustomDomains([]);
    setSelectedDomains([]);
    setDomains(null);

    if (
      initialTargetProfileId &&
      persistentProfiles.some((p) => p.id === initialTargetProfileId)
    ) {
      setTarget({ kind: "existing", profileId: initialTargetProfileId });
    } else if (canCreateProfile) {
      setTarget({ kind: "new" });
    } else {
      setTarget({
        kind: "existing",
        profileId: persistentProfiles[0]?.id ?? "default",
      });
    }

    if (initialSource) {
      setSources([initialSource]);
      chooseSource(initialSource);
    } else {
      setSelectedSource(null);
      setStep({ step: "sources" });
      void loadSources();
    }
  }, [
    open,
    initialSource,
    initialTargetProfileId,
    canCreateProfile,
    persistentProfiles,
    chooseSource,
    loadSources,
  ]);

  // Load domain summaries (keyless) when entering configure step or changing source profile.
  useEffect(() => {
    if (
      !open ||
      step.step !== "configure" ||
      !selectedSource ||
      !sourceProfileDirectory
    ) {
      return;
    }
    const reqId = ++domainRequestRef.current;
    setDomainsLoading(true);
    setDomains(null);
    setSelectedDomains([]);
    setCustomDomains([]);
    void Browser.listImportDomains(selectedSource.id, sourceProfileDirectory)
      .then((list) => {
        if (domainRequestRef.current !== reqId) return;
        setDomains(list);
        const autoMatched = defaultDomainsForUrl(currentUrl, list);
        if (autoMatched.length > 0) {
          setSelectedDomains(autoMatched);
          setScopeMode("domains");
        } else if (currentHost) {
          // Current site has no cookies in this browser profile yet; keep domains mode with query hint or let user pick.
          setSelectedDomains([]);
        }
      })
      .catch(() => {
        if (domainRequestRef.current !== reqId) return;
        setDomains([]);
      })
      .finally(() => {
        if (domainRequestRef.current === reqId) {
          setDomainsLoading(false);
        }
      });
  }, [open, step.step, selectedSource, sourceProfileDirectory, currentUrl, currentHost]);

  const visibleSources = useMemo(
    () => filterVisibleImportSources(sources ?? []),
    [sources],
  );

  const combinedDomains = useMemo(() => {
    const map = new Map<string, number>();
    for (const item of domains ?? []) {
      map.set(item.domain, item.cookieCount);
    }
    for (const custom of customDomains) {
      if (!map.has(custom)) {
        map.set(custom, 0);
      }
    }
    const q = domainQuery.trim().toLowerCase();
    return Array.from(map.entries())
      .map(([domain, cookieCount]) => ({ domain, cookieCount }))
      .filter((item) => !q || item.domain.toLowerCase().includes(q));
  }, [domains, customDomains, domainQuery]);

  const parsedCustomDomain = useMemo(() => {
    const candidate = parseCustomDomainInput(domainQuery);
    if (!candidate) return null;
    const exists =
      (domains ?? []).some((d) => d.domain.toLowerCase() === candidate) ||
      customDomains.includes(candidate);
    return exists ? null : candidate;
  }, [domainQuery, domains, customDomains]);

  function toggleDomain(domain: string) {
    setSelectedDomains((prev) =>
      prev.includes(domain)
        ? prev.filter((item) => item !== domain)
        : [...prev, domain],
    );
  }

  function addCustomDomain(domain: string) {
    setCustomDomains((prev) => (prev.includes(domain) ? prev : [domain, ...prev]));
    setSelectedDomains((prev) => (prev.includes(domain) ? prev : [domain, ...prev]));
    setDomainQuery("");
  }

  async function recheckSourceAfterQuit() {
    if (!selectedSource) return;
    setStep({ step: "checking" });
    const latest = await loadSources();
    const updated = latest.find((s) => s.id === selectedSource.id);
    if (!updated) {
      setStep({ step: "blocked", reason: "unknownSource" });
      return;
    }
    chooseSource(updated);
  }

  async function runImport() {
    if (inFlightRef.current || !selectedSource || !sourceProfileDirectory) return;
    if (scopeMode === "domains" && selectedDomains.length === 0) return;

    const isNew = target.kind === "new";
    const targetProfileId = isNew
      ? newProfileIdRef.current
      : target.profileId;
    const existingProfile = isNew
      ? undefined
      : persistentProfiles.find((p) => p.id === targetProfileId);
    if (!isNew && !existingProfile) {
      setStep({ step: "blocked", reason: "sessionUnavailable" });
      return;
    }

    const sourceProfile = selectedSource.profiles.find(
      (p) => p.directory === sourceProfileDirectory,
    );
    const suggestedName = uniqueBrowserProfileName(
      suggestedImportedProfileName({
        sourceName: selectedSource.name,
        sourceProfileName: sourceProfile?.name,
        scopeMode,
        selectedDomains,
      }),
      persistentProfiles,
    );
    const targetProfileName = isNew
      ? suggestedName
      : profileDisplayName(existingProfile!);

    inFlightRef.current = true;
    setStep({ step: "importing" });
    try {
      const result = await Browser.importCookies({
        sourceId: selectedSource.id,
        sourceProfileDirectory,
        targetProfileId,
        ...(scopeMode === "domains" ? { domains: selectedDomains } : {}),
      });

      if (isNew && result.imported > 0) {
        onCreateProfile({
          id: targetProfileId,
          name: targetProfileName,
          kind: "persistent",
        });
      }

      setStep({
        step: "done",
        imported: result.imported,
        skipped: result.skipped,
        skippedDomains: result.skippedDomains,
        targetProfileId,
        targetProfileName,
      });
    } catch (err) {
      const reason = parseBrowserImportFailureReason(err);
      if (reason === "browserRunning") {
        setStep({ step: "quit" });
      } else {
        setStep({ step: "blocked", reason });
      }
    } finally {
      inFlightRef.current = false;
    }
  }

  const canClose = step.step !== "importing" && step.step !== "checking";

  function handleDone(shouldReload: boolean) {
    if (step.step === "done") {
      onImported?.({
        targetProfileId: step.targetProfileId,
        targetProfileName: step.targetProfileName,
        imported: step.imported,
        shouldReload,
      });
    }
    onOpenChange(false);
  }

  function profileDisplayName(profile: BrowserProfile): string {
    if (profile.id === "default") return t("browser.profileDefault");
    if (profile.id === "incognito") return t("browser.profileIncognito");
    return profile.name;
  }

  return (
    <Dialog
      open={open}
      onOpenChange={(nextOpen) => {
        if (!nextOpen && !canClose) return;
        onOpenChange(nextOpen);
      }}
    >
      <DialogContent className="sm:max-w-lg" showCloseButton={canClose}>
        {step.step === "sources" && (
          <>
            <DialogHeader>
              <DialogTitle>{t("browser.import.title")}</DialogTitle>
              <DialogDescription>
                {t("browser.import.chooseSourceDesc")}
              </DialogDescription>
            </DialogHeader>
            <div className="flex max-h-72 flex-col gap-1.5 overflow-y-auto">
              {sourcesLoading && sources === null ? (
                <div className="flex items-center gap-2 py-6 text-xs text-muted-foreground">
                  <RefreshCw className="size-3.5 animate-spin" aria-hidden="true" />
                  <span>{t("browser.import.scanning")}</span>
                </div>
              ) : visibleSources.length === 0 ? (
                <div className="flex flex-col items-center gap-2 rounded-lg border border-border bg-[var(--panel-background)] px-4 py-6 text-center text-xs text-muted-foreground">
                  <Globe className="size-5 opacity-70" aria-hidden="true" />
                  <span>{t("browser.import.noSources")}</span>
                </div>
              ) : (
                visibleSources.map((source) => {
                  const selectable = isSourceSelectable(source);
                  const totalCookies = source.profiles.reduce(
                    (sum, item) => sum + (item.cookieCount ?? 0),
                    0,
                  );
                  const subtitle =
                    source.unavailable === "browserRunning"
                      ? t("browser.import.statusRunning")
                      : source.unavailable === "needsDiskAccess"
                        ? t("browser.import.reason.needsDiskAccess")
                        : source.unavailable === "unsupportedPlatform"
                          ? t("browser.import.reason.unsupportedPlatform")
                          : source.profiles.length > 0
                            ? t("browser.import.profileCount", {
                                profiles: source.profiles.length,
                                cookies: totalCookies.toLocaleString(),
                              })
                            : undefined;
                  return (
                    <button
                      key={source.id}
                      type="button"
                      disabled={!selectable}
                      onClick={() => chooseSource(source)}
                      className={cn(
                        "flex w-full items-center justify-between gap-3 rounded-lg border border-border px-3 py-2.5 text-left transition-colors outline-none",
                        selectable
                          ? "cursor-pointer bg-background hover:bg-[var(--control-hover)] focus-visible:bg-[var(--control-focus)]"
                          : "cursor-not-allowed bg-[var(--panel-background)] opacity-60",
                      )}
                    >
                      <span className="min-w-0 flex-1">
                        <span className="block truncate text-sm font-medium text-foreground">
                          {source.name}
                        </span>
                        {subtitle && (
                          <span className="mt-0.5 block text-xs leading-snug text-muted-foreground tabular-nums">
                            {subtitle}
                          </span>
                        )}
                      </span>
                      {source.unavailable === "browserRunning" && (
                        <Badge variant="outline" className="shrink-0 text-[11px]">
                          {t("browser.import.runningBadge")}
                        </Badge>
                      )}
                      {source.unavailable === "needsDiskAccess" && (
                        <Badge variant="outline" className="shrink-0 text-[11px]">
                          {t("browser.import.permissionBadge")}
                        </Badge>
                      )}
                    </button>
                  );
                })
              )}
            </div>
            <DialogFooter>
              <Button
                type="button"
                variant="ghost"
                size="sm"
                disabled={sourcesLoading}
                onClick={() => void loadSources()}
                className="sm:mr-auto"
              >
                <RefreshCw
                  data-icon="inline-start"
                  className={sourcesLoading ? "animate-spin" : undefined}
                />
                {t("browser.reload")}
              </Button>
              <Button
                type="button"
                variant="outline"
                onClick={() => onOpenChange(false)}
              >
                {t("common.cancel")}
              </Button>
            </DialogFooter>
          </>
        )}

        {step.step === "quit" && selectedSource && (
          <>
            <DialogHeader>
              <DialogTitle>
                {t("browser.import.quitTitle", { name: selectedSource.name })}
              </DialogTitle>
              <DialogDescription>
                {t("browser.import.quitDesc", { name: selectedSource.name })}
              </DialogDescription>
            </DialogHeader>
            <DialogFooter>
              {!initialSource && (
                <Button
                  type="button"
                  variant="ghost"
                  onClick={() => setStep({ step: "sources" })}
                  className="sm:mr-auto"
                >
                  <ArrowLeft data-icon="inline-start" />
                  {t("browser.back")}
                </Button>
              )}
              <Button
                type="button"
                variant="outline"
                onClick={() => onOpenChange(false)}
              >
                {t("common.cancel")}
              </Button>
              <Button type="button" onClick={() => void recheckSourceAfterQuit()}>
                {t("browser.import.recheckAfterQuit")}
              </Button>
            </DialogFooter>
          </>
        )}

        {step.step === "checking" && selectedSource && (
          <>
            <DialogHeader>
              <DialogTitle>
                {t("browser.import.checkingTitle", { name: selectedSource.name })}
              </DialogTitle>
              <DialogDescription>
                {t("browser.import.checkingDesc")}
              </DialogDescription>
            </DialogHeader>
            <div className="flex items-center gap-2.5 py-2 text-sm text-muted-foreground">
              <RefreshCw className="size-4 animate-spin" aria-hidden="true" />
              <span>{t("browser.import.checking")}</span>
            </div>
          </>
        )}

        {step.step === "configure" && selectedSource && (
          <>
            <DialogHeader>
              <DialogTitle>
                {t("browser.import.fromTitle", { name: selectedSource.name })}
              </DialogTitle>
              <DialogDescription>
                {t("browser.import.configureDesc")}
              </DialogDescription>
            </DialogHeader>

            <div className="flex max-h-[60vh] flex-col gap-4 overflow-y-auto pr-0.5">
              {/* Source browser profile */}
              <div className="flex flex-col gap-1.5">
                <div className="text-xs font-medium text-muted-foreground">
                  {t("browser.import.sourceProfileLabel")}
                </div>
                <div className="grid grid-cols-1 gap-1.5 sm:grid-cols-2">
                  {selectedSource.profiles.map((profile) => {
                    const active = sourceProfileDirectory === profile.directory;
                    return (
                      <button
                        key={profile.directory}
                        type="button"
                        aria-pressed={active}
                        onClick={() => setSourceProfileDirectory(profile.directory)}
                        className={cn(
                          "flex items-center justify-between gap-2 rounded-lg border px-3 py-2 text-left transition-colors outline-none focus-visible:bg-[var(--control-focus)]",
                          active
                            ? "border-foreground/30 bg-[var(--control-selected)]"
                            : "border-border bg-background hover:bg-[var(--control-hover)]",
                        )}
                      >
                        <span className="min-w-0 flex-1">
                          <span className="block truncate text-[13px] font-medium text-foreground">
                            {profile.name}
                          </span>
                          {profile.cookieCount !== undefined && (
                            <span className="block truncate text-xs text-muted-foreground tabular-nums">
                              {t("browser.import.cookieCount", {
                                count: profile.cookieCount.toLocaleString(),
                              })}
                            </span>
                          )}
                        </span>
                        <span
                          className={cn(
                            "flex size-4 shrink-0 items-center justify-center rounded-full border",
                            active
                              ? "border-foreground bg-foreground text-background"
                              : "border-border",
                          )}
                        >
                          {active && <Check className="size-2.5" strokeWidth={3} />}
                        </span>
                      </button>
                    );
                  })}
                </div>
              </div>

              {/* Scope mode: Selected domains vs All sites */}
              <div className="flex flex-col gap-2">
                <div className="flex items-center justify-between gap-2">
                  <span className="text-xs font-medium text-muted-foreground">
                    {t("browser.import.scopeLabel")}
                  </span>
                  <ToggleGroup
                    type="single"
                    required
                    variant="segmented"
                    size="sm"
                    value={scopeMode}
                    onValueChange={(value) => {
                      if (value === "domains" || value === "all") {
                        setScopeMode(value);
                      }
                    }}
                    aria-label={t("browser.import.scopeLabel")}
                  >
                    <ToggleGroupItem value="domains">
                      {t("browser.import.scopeDomains")}
                    </ToggleGroupItem>
                    <ToggleGroupItem value="all">
                      {t("browser.import.scopeAll")}
                    </ToggleGroupItem>
                  </ToggleGroup>
                </div>

                {scopeMode === "domains" && (
                  <div className="flex flex-col gap-2 rounded-lg border border-border bg-[var(--panel-background)] p-2.5">
                    <div className="relative flex items-center gap-1.5">
                      <Search
                        className="pointer-events-none absolute left-2.5 size-3.5 text-muted-foreground"
                        aria-hidden="true"
                      />
                      <Input
                        value={domainQuery}
                        onChange={(e) => setDomainQuery(e.target.value)}
                        onKeyDown={(e) => {
                          if (e.key === "Enter" && parsedCustomDomain) {
                            e.preventDefault();
                            addCustomDomain(parsedCustomDomain);
                          }
                        }}
                        placeholder={t("browser.import.domainSearchPlaceholder")}
                        className="h-8 bg-background pl-8 text-xs"
                        aria-label={t("browser.import.domainSearchPlaceholder")}
                      />
                      {parsedCustomDomain && (
                        <Button
                          type="button"
                          size="xs"
                          variant="outline"
                          onClick={() => addCustomDomain(parsedCustomDomain)}
                        >
                          <Plus data-icon="inline-start" />
                          {t("browser.import.addDomain")}
                        </Button>
                      )}
                    </div>

                    {selectedDomains.length > 0 && (
                      <div className="flex flex-wrap items-center gap-1">
                        {selectedDomains.map((domain) => (
                          <button
                            key={domain}
                            type="button"
                            onClick={() => toggleDomain(domain)}
                            className="inline-flex items-center gap-1 rounded-md border border-border bg-background px-2 py-0.5 text-[11.5px] text-foreground transition-colors outline-none hover:bg-[var(--control-hover)] focus-visible:bg-[var(--control-focus)]"
                            title={t("browser.import.removeDomain", { domain })}
                          >
                            <span>{domain}</span>
                            <span className="text-muted-foreground">×</span>
                          </button>
                        ))}
                      </div>
                    )}

                    <div className="flex max-h-36 flex-col gap-0.5 overflow-y-auto">
                      {domainsLoading ? (
                        <div className="flex items-center gap-2 px-1 py-3 text-xs text-muted-foreground">
                          <RefreshCw
                            className="size-3 animate-spin"
                            aria-hidden="true"
                          />
                          <span>{t("browser.import.loadingDomains")}</span>
                        </div>
                      ) : combinedDomains.length === 0 ? (
                        <div className="px-1 py-3 text-xs text-muted-foreground">
                          {t("browser.import.noMatchingDomains")}
                        </div>
                      ) : (
                        combinedDomains.slice(0, 80).map((entry) => {
                          const checked = selectedDomains.includes(entry.domain);
                          return (
                            <label
                              key={entry.domain}
                              className="flex cursor-pointer items-center gap-2 rounded-md px-2 py-1.5 text-xs transition-colors hover:bg-[var(--control-hover)]"
                            >
                              <Checkbox
                                checked={checked}
                                onCheckedChange={() => toggleDomain(entry.domain)}
                              />
                              <span className="min-w-0 flex-1 truncate text-foreground">
                                {entry.domain}
                              </span>
                              {entry.cookieCount > 0 && (
                                <span className="shrink-0 text-[11px] text-muted-foreground tabular-nums">
                                  {entry.cookieCount}
                                </span>
                              )}
                            </label>
                          );
                        })
                      )}
                    </div>
                  </div>
                )}
              </div>

              {/* Target Lever browser profile */}
              <div className="flex flex-col gap-1.5">
                <div className="text-xs font-medium text-muted-foreground">
                  {t("browser.import.targetProfileLabel")}
                </div>
                <div className="grid grid-cols-1 gap-1.5 sm:grid-cols-2">
                  {canCreateProfile && (
                    <button
                      type="button"
                      aria-pressed={target.kind === "new"}
                      onClick={() => setTarget({ kind: "new" })}
                      className={cn(
                        "flex items-center justify-between gap-2 rounded-lg border px-3 py-2 text-left transition-colors outline-none focus-visible:bg-[var(--control-focus)]",
                        target.kind === "new"
                          ? "border-foreground/30 bg-[var(--control-selected)]"
                          : "border-border bg-background hover:bg-[var(--control-hover)]",
                      )}
                    >
                      <span className="min-w-0 flex-1">
                        <span className="block truncate text-[13px] font-medium text-foreground">
                          {t("browser.import.newProfileOption")}
                        </span>
                        <span className="block truncate text-xs text-muted-foreground">
                          {t("browser.import.newProfileHint")}
                        </span>
                      </span>
                      <span
                        className={cn(
                          "flex size-4 shrink-0 items-center justify-center rounded-full border",
                          target.kind === "new"
                            ? "border-foreground bg-foreground text-background"
                            : "border-border",
                        )}
                      >
                        {target.kind === "new" && (
                          <Check className="size-2.5" strokeWidth={3} />
                        )}
                      </span>
                    </button>
                  )}
                  {persistentProfiles.map((profile) => {
                    const active =
                      target.kind === "existing" &&
                      target.profileId === profile.id;
                    return (
                      <button
                        key={profile.id}
                        type="button"
                        aria-pressed={active}
                        onClick={() =>
                          setTarget({ kind: "existing", profileId: profile.id })
                        }
                        className={cn(
                          "flex items-center justify-between gap-2 rounded-lg border px-3 py-2 text-left transition-colors outline-none focus-visible:bg-[var(--control-focus)]",
                          active
                            ? "border-foreground/30 bg-[var(--control-selected)]"
                            : "border-border bg-background hover:bg-[var(--control-hover)]",
                        )}
                      >
                        <span className="min-w-0 flex-1">
                          <span className="block truncate text-[13px] font-medium text-foreground">
                            {profileDisplayName(profile)}
                          </span>
                          <span className="block truncate text-xs text-muted-foreground">
                            {t("browser.import.existingProfileHint")}
                          </span>
                        </span>
                        <span
                          className={cn(
                            "flex size-4 shrink-0 items-center justify-center rounded-full border",
                            active
                              ? "border-foreground bg-foreground text-background"
                              : "border-border",
                          )}
                        >
                          {active && <Check className="size-2.5" strokeWidth={3} />}
                        </span>
                      </button>
                    );
                  })}
                </div>
              </div>

              <p className="text-xs leading-relaxed text-muted-foreground">
                {t("browser.import.oneTimeNote")}
              </p>
            </div>

            <DialogFooter>
              {!initialSource && (
                <Button
                  type="button"
                  variant="ghost"
                  onClick={() => setStep({ step: "sources" })}
                  className="sm:mr-auto"
                >
                  <ArrowLeft data-icon="inline-start" />
                  {t("browser.back")}
                </Button>
              )}
              <Button
                type="button"
                variant="outline"
                onClick={() => onOpenChange(false)}
              >
                {t("common.cancel")}
              </Button>
              <Button
                type="button"
                disabled={
                  !sourceProfileDirectory ||
                  (scopeMode === "domains" && selectedDomains.length === 0)
                }
                onClick={() => void runImport()}
              >
                {t("browser.import.startAction")}
              </Button>
            </DialogFooter>
          </>
        )}

        {step.step === "importing" && (
          <>
            <DialogHeader>
              <DialogTitle>{t("browser.import.importingTitle")}</DialogTitle>
              <DialogDescription>
                {isMac && selectedSource?.id !== "firefox" && selectedSource?.id !== "zen"
                  ? t("browser.import.keychainHint")
                  : t("browser.import.importingDesc")}
              </DialogDescription>
            </DialogHeader>
            <div className="flex items-center gap-2.5 py-2 text-sm text-muted-foreground">
              <RefreshCw className="size-4 animate-spin" aria-hidden="true" />
              <span>{t("browser.import.importing")}</span>
            </div>
          </>
        )}

        {step.step === "done" && (
          <>
            <DialogHeader>
              <DialogTitle>
                {step.imported > 0
                  ? t("browser.import.doneImportedTitle", {
                      count: step.imported.toLocaleString(),
                    })
                  : step.skipped > 0
                    ? t("browser.import.doneSkippedTitle", {
                        count: step.skipped.toLocaleString(),
                      })
                    : t("browser.import.doneEmptyTitle")}
              </DialogTitle>
              <DialogDescription>
                {step.imported > 0
                  ? step.skipped > 0
                    ? t("browser.import.doneImportedWithSkipped", {
                        target: step.targetProfileName,
                        skipped: step.skipped.toLocaleString(),
                      })
                    : t("browser.import.doneImportedDesc", {
                        target: step.targetProfileName,
                      })
                  : t("browser.import.doneNothingDesc")}
              </DialogDescription>
            </DialogHeader>
            {step.skippedDomains.length > 0 && (
              <div className="rounded-lg border border-border bg-[var(--panel-background)] px-3 py-2 text-xs">
                <div className="font-medium text-muted-foreground">
                  {t("browser.import.skippedDomainsLabel")}
                </div>
                <div className="mt-1 break-words text-foreground">
                  {step.skippedDomains.slice(0, 6).join(", ")}
                  {step.skippedDomains.length > 6
                    ? t("browser.import.moreDomains", {
                        count: step.skippedDomains.length - 6,
                      })
                    : ""}
                </div>
              </div>
            )}
            <DialogFooter>
              {currentUrl && step.imported > 0 ? (
                <>
                  <Button
                    type="button"
                    variant="outline"
                    onClick={() => handleDone(false)}
                  >
                    {t("browser.import.doneClose")}
                  </Button>
                  <Button type="button" onClick={() => handleDone(true)}>
                    {t("browser.import.doneUseAndReload")}
                  </Button>
                </>
              ) : (
                <Button type="button" onClick={() => handleDone(false)}>
                  {t("browser.import.doneClose")}
                </Button>
              )}
            </DialogFooter>
          </>
        )}

        {step.step === "blocked" && (
          <>
            <DialogHeader>
              <DialogTitle className="flex items-center gap-2">
                <AlertCircle
                  className="size-4 shrink-0 text-[var(--status-attention)]"
                  aria-hidden="true"
                />
                <span>
                  {t("browser.import.failedTitle", {
                    name: selectedSource?.name ?? "",
                  })}
                </span>
              </DialogTitle>
              <DialogDescription>
                {t(`browser.import.reason.${step.reason}`)}
              </DialogDescription>
            </DialogHeader>
            <DialogFooter>
              {!initialSource && (
                <Button
                  type="button"
                  variant="ghost"
                  onClick={() => setStep({ step: "sources" })}
                  className="sm:mr-auto"
                >
                  <ArrowLeft data-icon="inline-start" />
                  {t("browser.back")}
                </Button>
              )}
              <Button
                type="button"
                variant="outline"
                onClick={() => onOpenChange(false)}
              >
                {t("common.close")}
              </Button>
              {isRetryableImportFailure(step.reason) && (
                <Button type="button" onClick={() => void runImport()}>
                  {t("browser.import.retry")}
                </Button>
              )}
            </DialogFooter>
          </>
        )}
      </DialogContent>
    </Dialog>
  );
}
