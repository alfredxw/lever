import { useEffect, useMemo, useRef, useState } from "react";
import { focusManager, useMutation, useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import {
  Check,
  ChevronRight,
  Copy,
  ExternalLink,
  LoaderCircle,
  RefreshCw,
  Settings2,
  Terminal,
} from "lucide-react";
import { api, localQueryClient } from "@/api/client";
import { desktopRuntime } from "@/api/desktop";
import type {
  Provider,
  ProviderCandidate,
  ProviderCLIInstall,
  ProviderInfo,
} from "@/api/types.gen";
import { RuntimeIcon } from "@/components/RuntimeIcon";
import { Button } from "@/components/ui/button";
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "@/components/ui/collapsible";
import {
  installProviderCLI,
  providerCandidatesQuery,
  providerInstallsQuery,
  providersQuery,
  scanLocalProviders,
} from "@/features/runtime/queries";
import { providerConfiguration } from "@/features/runtime/connections";
import { installationGuides } from "@/features/settings/ProviderDetails";
import leverIcon from "../../../../desktop/build/icon.png";
import { cn } from "@/lib/utils";

type RuntimeOption = {
  pluginId: string;
  contributionId: string;
  type: string;
  name: string;
  descKey: string;
  featured: boolean;
  oneClick: boolean;
  managed?: boolean;
  unixCmd?: string;
  winCmd?: string;
};

const RUNTIME_OPTIONS: readonly RuntimeOption[] = [
  {
    pluginId: "lever.claude",
    contributionId: "claude",
    type: "claude",
    name: "Claude Code",
    descKey: "onboarding.runtime.claudeDesc",
    featured: true,
    oneClick: true,
    unixCmd: "curl -fsSL https://claude.ai/install.sh | bash",
    winCmd: "irm https://claude.ai/install.ps1 | iex",
  },
  {
    pluginId: "lever.codex",
    contributionId: "codex",
    type: "codex",
    name: "Codex",
    descKey: "onboarding.runtime.codexDesc",
    featured: true,
    oneClick: true,
    unixCmd: "curl -fsSL https://chatgpt.com/codex/install.sh | sh",
    winCmd: "irm https://chatgpt.com/codex/install.ps1 | iex",
  },
  {
    pluginId: "lever.antigravity",
    contributionId: "antigravity",
    type: "antigravity",
    name: "Antigravity",
    descKey: "onboarding.runtime.antigravityDesc",
    featured: true,
    oneClick: true,
    managed: true,
  },
  {
    pluginId: "lever.pi",
    contributionId: "pi",
    type: "pi",
    name: "Pi",
    descKey: "onboarding.runtime.piDesc",
    featured: false,
    oneClick: true,
    unixCmd: "curl -fsSL https://pi.dev/install.sh | sh",
    winCmd: "npm install -g --ignore-scripts @earendil-works/pi-coding-agent",
  },
  {
    pluginId: "lever.dsh",
    contributionId: "dsh",
    type: "acp",
    name: "DeepSeek Harness",
    descKey: "onboarding.runtime.dshDesc",
    featured: false,
    oneClick: false,
    unixCmd: "npx @deepseek-ai/dsh web",
    winCmd: "npx @deepseek-ai/dsh web",
  },
  {
    pluginId: "lever.acp",
    contributionId: "acp",
    type: "acp",
    name: "Custom ACP",
    descKey: "onboarding.runtime.acpDesc",
    featured: false,
    oneClick: false,
  },
];

function isWindowsHost(): boolean {
  const platform = desktopRuntime().platform;
  if (platform) return platform === "win32";
  return typeof navigator !== "undefined" && /win/i.test(navigator.platform);
}

function isInstallBusy(phase?: string): boolean {
  return phase === "installing" || phase === "cancelling";
}

export function QuickConnectCard({
  providers,
  onOpenSettings,
}: {
  providers: readonly ProviderInfo[];
  onOpenSettings: (pluginId?: string) => void;
}) {
  const { t } = useTranslation();
  const isWin = useMemo(() => isWindowsHost(), []);
  const [moreOpen, setMoreOpen] = useState(false);
  const [manualOpenIds, setManualOpenIds] = useState<ReadonlySet<string>>(
    () => new Set(),
  );
  const [logOpenIds, setLogOpenIds] = useState<ReadonlySet<string>>(
    () => new Set(),
  );
  const [copiedId, setCopiedId] = useState<string | null>(null);
  const handledInstallsRef = useRef<Record<string, string>>({});

  const candidates = useQuery(providerCandidatesQuery);
  const installs = useQuery({
    ...providerInstallsQuery,
    refetchInterval: (query) => {
      const map = query.state.data;
      if (!map) return false;
      return Object.values(map).some((item) => isInstallBusy(item.phase))
        ? 1000
        : false;
    },
  });

  const refreshAll = () =>
    Promise.all([
      localQueryClient.invalidateQueries({ queryKey: providersQuery.queryKey }),
      localQueryClient.invalidateQueries({
        queryKey: ["providers", "connections"],
      }),
      localQueryClient.invalidateQueries({
        queryKey: providerCandidatesQuery.queryKey,
      }),
      localQueryClient.invalidateQueries({ queryKey: ["overview"] }),
    ]);

  const scan = useMutation({
    mutationFn: (_manual: boolean) => scanLocalProviders(localQueryClient),
    onSuccess: (result, manual) => {
      if (result?.connected || manual) {
        void refreshAll();
      }
      if (manual && !result?.connected) {
        toast.info(t("onboarding.quickConnect.scanNone"));
      }
    },
  });

  const runScan = scan.mutate;
  useEffect(() => {
    runScan(false);
    return focusManager.subscribe((focused) => {
      if (focused) runScan(false);
    });
  }, [runScan]);

  // Refresh providers & overview automatically when any one-click install finishes.
  useEffect(() => {
    const map = installs.data;
    if (!map) return;
    let shouldRefresh = false;
    for (const [pluginId, state] of Object.entries(map)) {
      const prev = handledInstallsRef.current[pluginId];
      handledInstallsRef.current[pluginId] = state.phase;
      if (state.phase === "installed" && prev !== "installed") {
        shouldRefresh = true;
      }
    }
    if (shouldRefresh) {
      void refreshAll();
    }
  }, [installs.data]);

  const installMutation = useMutation({
    mutationFn: ({
      pluginId,
      action,
    }: {
      pluginId: string;
      action: "install" | "cancel";
    }) => installProviderCLI(pluginId, action, localQueryClient),
    onSuccess: (updated) => {
      localQueryClient.setQueryData<Record<string, ProviderCLIInstall> | null>(
        providerInstallsQuery.queryKey,
        (prev) => ({ ...(prev ?? {}), [updated.pluginId]: updated }),
      );
      if (updated.phase === "installed") {
        void refreshAll();
      }
    },
    onError: (err) => {
      toast.error(err instanceof Error ? err.message : t("common.error"));
    },
  });

  const connectCandidate = useMutation({
    mutationFn: (candidate: ProviderCandidate) =>
      api<Provider>(
        `/provider-candidates/${encodeURIComponent(candidate.pluginId)}/${encodeURIComponent(candidate.contributionId)}`,
        {},
      ),
    onSuccess: () => {
      void refreshAll();
    },
    onError: (err) => {
      toast.error(err instanceof Error ? err.message : t("common.error"));
    },
  });

  const enableProvider = useMutation({
    mutationFn: (p: ProviderInfo) =>
      api<Provider>("/providers", {
        ...providerConfiguration(p),
        enabled: true,
      }),
    onSuccess: () => {
      void refreshAll();
    },
    onError: (err) => {
      toast.error(err instanceof Error ? err.message : t("common.error"));
    },
  });

  const candidateByPlugin = useMemo(() => {
    const map = new Map<string, ProviderCandidate>();
    for (const item of candidates.data ?? []) {
      if (!map.has(item.pluginId)) map.set(item.pluginId, item);
    }
    return map;
  }, [candidates.data]);

  const providerByPlugin = useMemo(() => {
    const map = new Map<string, ProviderInfo>();
    for (const item of providers) {
      if (!map.has(item.pluginId)) map.set(item.pluginId, item);
    }
    return map;
  }, [providers]);

  const installSupported = installs.data !== null;
  const featured = RUNTIME_OPTIONS.filter((item) => item.featured);
  const others = RUNTIME_OPTIONS.filter((item) => !item.featured);

  function toggleSet(
    setter: React.Dispatch<React.SetStateAction<ReadonlySet<string>>>,
    id: string,
  ) {
    setter((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  }

  function copyManualCommand(option: RuntimeOption) {
    const cmd = isWin ? option.winCmd : option.unixCmd;
    if (!cmd) return;
    void navigator.clipboard?.writeText(cmd).then(() => {
      setCopiedId(option.pluginId);
      toast.success(t("onboarding.quickConnect.copied"));
      window.setTimeout(() => {
        setCopiedId((cur) => (cur === option.pluginId ? null : cur));
      }, 1800);
    });
  }

  function renderRow(option: RuntimeOption) {
    const installState = installs.data?.[option.pluginId];
    const candidate = candidateByPlugin.get(option.pluginId);
    const existing = providerByPlugin.get(option.pluginId);
    const phase = installState?.phase ?? "idle";
    const busy = isInstallBusy(phase);
    const failed = phase === "failed";
    const installed = phase === "installed";
    const manualCmd = isWin ? option.winCmd : option.unixCmd;
    const guideUrl = installationGuides[option.pluginId];
    const manualOpen = manualOpenIds.has(option.pluginId);
    const logOpen = logOpenIds.has(option.pluginId) || failed;
    const canOneClickHere = option.oneClick && installSupported;

    let dotClass = "bg-muted-foreground/45";
    let statusLabel = t("settings.notInstalled");
    if (busy) {
      dotClass = "bg-(--status-attention)";
      statusLabel =
        phase === "cancelling"
          ? t("onboarding.quickConnect.cancelling")
          : t("onboarding.quickConnect.installing");
    } else if (failed) {
      dotClass = "bg-destructive";
      statusLabel = t("onboarding.quickConnect.installFailed");
    } else if (installed) {
      dotClass = "bg-(--status-positive)";
      statusLabel =
        installState?.loginStatus === "signedIn"
          ? t("onboarding.quickConnect.readyAutoAuth")
          : t("onboarding.quickConnect.installed");
    } else if (candidate || (existing && !existing.enabled && existing.installed)) {
      dotClass = "bg-(--status-positive)";
      statusLabel = t("plugins.status.detected");
    }

    return (
      <div key={option.pluginId} className="flex flex-col gap-2.5 px-3.5 py-3">
        <div className="flex items-center gap-3">
          <span
            className="grid size-8 shrink-0 place-items-center rounded-md border border-(--surface-border) bg-background text-foreground"
            aria-hidden="true"
          >
            <RuntimeIcon
              provider={{ pluginId: option.pluginId, type: option.type }}
              size={17}
            />
          </span>

          <div className="min-w-0 flex-1">
            <div className="flex flex-wrap items-center gap-x-2 gap-y-0.5">
              <span className="text-[13.5px] font-semibold text-foreground">
                {option.pluginId === "lever.acp"
                  ? t("onboarding.runtime.acpName")
                  : option.name}
              </span>
              <span className="inline-flex items-center gap-1.5 text-[11.5px] text-muted-foreground">
                <span
                  className={cn("size-[7px] shrink-0 rounded-full", dotClass)}
                  aria-hidden="true"
                />
                {statusLabel}
              </span>
            </div>
            <p className="mt-0.5 truncate text-xs text-muted-foreground">
              {t(option.descKey)}
            </p>
          </div>

          <div className="flex shrink-0 items-center gap-1.5">
            {busy ? (
              <Button
                type="button"
                size="sm"
                variant="outline"
                disabled={phase === "cancelling" || installMutation.isPending}
                onClick={() =>
                  installMutation.mutate({
                    pluginId: option.pluginId,
                    action: "cancel",
                  })
                }
              >
                {t("common.cancel")}
              </Button>
            ) : candidate ? (
              <Button
                type="button"
                size="sm"
                disabled={connectCandidate.isPending}
                onClick={() => connectCandidate.mutate(candidate)}
              >
                {t("onboarding.quickConnect.connect")}
              </Button>
            ) : existing && !existing.enabled && existing.installed ? (
              <Button
                type="button"
                size="sm"
                disabled={enableProvider.isPending}
                onClick={() => enableProvider.mutate(existing)}
              >
                {t("onboarding.quickConnect.enable")}
              </Button>
            ) : canOneClickHere ? (
              <>
                {manualCmd && (
                  <Button
                    type="button"
                    size="icon-sm"
                    variant="ghost"
                    className="size-7 text-muted-foreground"
                    title={t("onboarding.quickConnect.manualCommand")}
                    aria-label={t("onboarding.quickConnect.manualCommand")}
                    aria-expanded={manualOpen}
                    onClick={() => toggleSet(setManualOpenIds, option.pluginId)}
                  >
                    <Terminal className="size-3.5" aria-hidden="true" />
                  </Button>
                )}
                <Button
                  type="button"
                  size="sm"
                  variant={failed ? "outline" : "default"}
                  disabled={installMutation.isPending}
                  onClick={() =>
                    installMutation.mutate({
                      pluginId: option.pluginId,
                      action: "install",
                    })
                  }
                >
                  {failed
                    ? t("common.retry")
                    : t("onboarding.quickConnect.oneClickInstall")}
                </Button>
              </>
            ) : option.pluginId === "lever.acp" ? (
              <Button
                type="button"
                size="sm"
                variant="outline"
                onClick={() => onOpenSettings(option.pluginId)}
              >
                {t("onboarding.quickConnect.configure")}
              </Button>
            ) : (
              <Button
                type="button"
                size="sm"
                variant="outline"
                aria-expanded={manualOpen}
                onClick={() => toggleSet(setManualOpenIds, option.pluginId)}
              >
                {t("onboarding.quickConnect.manualInstall")}
              </Button>
            )}
          </div>
        </div>

        {(busy || failed) && (
          <div
            className={cn(
              "flex flex-col gap-2 rounded-lg border p-2.5 text-xs",
              failed
                ? "border-destructive/35 bg-destructive/[0.04]"
                : "border-(--surface-border) bg-background",
            )}
          >
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span
                className={cn(
                  "flex min-w-0 items-center gap-1.5 font-medium",
                  failed ? "text-destructive" : "text-foreground",
                )}
              >
                {busy && (
                  <LoaderCircle
                    className="size-3.5 shrink-0 animate-spin"
                    aria-hidden="true"
                  />
                )}
                <span className="truncate">
                  {failed
                    ? installState?.error ||
                      t("onboarding.quickConnect.installFailed")
                    : phase === "cancelling"
                      ? t("onboarding.quickConnect.cancelling")
                      : t("onboarding.quickConnect.installingHint")}
                </span>
              </span>
              <div className="flex shrink-0 items-center gap-1">
                {installState?.log && !failed && (
                  <Button
                    type="button"
                    size="xs"
                    variant="ghost"
                    onClick={() => toggleSet(setLogOpenIds, option.pluginId)}
                  >
                    {logOpen
                      ? t("onboarding.quickConnect.hideLog")
                      : t("onboarding.quickConnect.viewLog")}
                  </Button>
                )}
                {failed && manualCmd && (
                  <Button
                    type="button"
                    size="xs"
                    variant="outline"
                    onClick={() => copyManualCommand(option)}
                  >
                    {copiedId === option.pluginId ? (
                      <Check className="size-3" aria-hidden="true" />
                    ) : (
                      <Copy className="size-3" aria-hidden="true" />
                    )}
                    {t("onboarding.quickConnect.copyCommand")}
                  </Button>
                )}
                {failed && guideUrl && (
                  <Button asChild size="xs" variant="ghost">
                    <a href={guideUrl} target="_blank" rel="noreferrer">
                      {t("providers.installGuide")}
                      <ExternalLink className="size-3" aria-hidden="true" />
                    </a>
                  </Button>
                )}
              </div>
            </div>
            {logOpen && installState?.log && (
              <pre className="max-h-36 overflow-auto rounded-md bg-neutral-950 px-2.5 py-2 font-mono text-[11px] leading-relaxed whitespace-pre-wrap text-neutral-200">
                {installState.log}
              </pre>
            )}
          </div>
        )}

        {manualOpen && !busy && !failed && manualCmd && (
          <div className="flex flex-col gap-2 rounded-lg border border-(--surface-border) bg-background p-2.5">
            <div className="flex items-center gap-2 rounded-md border border-(--surface-border) bg-(--panel-background) px-2.5 py-1.5">
              <code className="min-w-0 flex-1 overflow-x-auto font-mono text-[11.5px] whitespace-nowrap text-foreground">
                {manualCmd}
              </code>
              <Button
                type="button"
                size="xs"
                variant="outline"
                onClick={() => copyManualCommand(option)}
              >
                {copiedId === option.pluginId ? (
                  <Check className="size-3" aria-hidden="true" />
                ) : (
                  <Copy className="size-3" aria-hidden="true" />
                )}
                {t("common.copy")}
              </Button>
            </div>
            <div className="flex items-center justify-between gap-2 text-[11.5px] text-muted-foreground">
              <span>{t("onboarding.quickConnect.manualHint")}</span>
              {guideUrl && (
                <a
                  href={guideUrl}
                  target="_blank"
                  rel="noreferrer"
                  className="inline-flex shrink-0 items-center gap-1 hover:text-foreground"
                >
                  {t("providers.installGuide")}
                  <ExternalLink className="size-3" aria-hidden="true" />
                </a>
              )}
            </div>
          </div>
        )}
      </div>
    );
  }

  return (
    <div className="flex min-h-0 flex-1 flex-col overflow-auto px-(--page-gutter) pt-6 pb-[clamp(24px,8vh,72px)]">
      <div className="mx-auto my-auto w-full max-w-[32.5rem] shrink-0">
        <header className="mb-5 flex flex-col items-center text-center">
          <img
            src={leverIcon}
            width={52}
            height={52}
            alt="Lever"
            className="mb-3 rounded-[13px] border border-(--surface-border) shadow-xs"
          />
          <h2 className="text-xl font-semibold tracking-tight text-foreground">
            {t("onboarding.quickConnect.title")}
          </h2>
          <p className="mt-1 text-[13px] leading-relaxed text-muted-foreground">
            {t("onboarding.quickConnect.subtitle")}
          </p>
        </header>

        <section
          className="panel-surface divide-y divide-(--surface-border) overflow-hidden"
          aria-label={t("onboarding.quickConnect.featuredLabel")}
        >
          {featured.map(renderRow)}
        </section>

        <Collapsible open={moreOpen} onOpenChange={setMoreOpen} className="mt-2.5">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <CollapsibleTrigger asChild>
              <Button
                type="button"
                variant="ghost"
                size="sm"
                className="text-muted-foreground"
              >
                <ChevronRight
                  className={cn(
                    "size-3.5 transition-transform",
                    moreOpen && "rotate-90",
                  )}
                  aria-hidden="true"
                />
                {t("onboarding.quickConnect.moreRuntimes", {
                  count: others.length,
                })}
              </Button>
            </CollapsibleTrigger>

            <div className="flex items-center gap-1">
              <Button
                type="button"
                variant="ghost"
                size="sm"
                className="text-muted-foreground"
                disabled={scan.isPending}
                onClick={() => scan.mutate(true)}
              >
                <RefreshCw
                  className={cn("size-3.5", scan.isPending && "animate-spin")}
                  aria-hidden="true"
                />
                {t("onboarding.quickConnect.rescan")}
              </Button>
              <Button
                type="button"
                variant="ghost"
                size="sm"
                className="text-muted-foreground"
                onClick={() => onOpenSettings()}
              >
                <Settings2 className="size-3.5" aria-hidden="true" />
                {t("onboarding.quickConnect.allSettings")}
              </Button>
            </div>
          </div>

          <CollapsibleContent className="mt-2">
            <section
              className="panel-surface divide-y divide-(--surface-border) overflow-hidden"
              aria-label={t("onboarding.quickConnect.moreLabel")}
            >
              {others.map(renderRow)}
            </section>
          </CollapsibleContent>
        </Collapsible>
      </div>
    </div>
  );
}
