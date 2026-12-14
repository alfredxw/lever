import type { ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import {
  AlertCircle,
  Check,
  ChevronDown,
  ChevronRight,
  Copy,
  ExternalLink,
  FolderOpen,
  RefreshCw,
  Wrench,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { desktopRuntime, Dialogs } from "@/api/desktop";
import type { MCPServer } from "@/api/types.gen";
import { Button } from "@/components/ui/button";
import {
  CHROME_REMOTE_DEBUGGING_URL,
  formatTokenCount,
} from "@/features/plugins/mcpPresets";
import type { MacPrivacyPane } from "@/features/plugins/mcpQuery";
import { copyTextToClipboard } from "@/lib/clipboard";
import { cn } from "@/lib/utils";
import type {
  ChromeReadinessModel,
  ReadinessItem,
} from "./automationReadiness";

export type SetupStepStatus = "ok" | "active" | "waiting" | "error";

export function SetupTargetChip({
  label,
  className,
}: {
  label: string;
  className?: string;
}) {
  if (!label) return null;
  return (
    <span
      title={label}
      className={cn(
        "inline-flex h-5 max-w-full items-center rounded-[5px] border border-[var(--surface-border)] bg-[var(--panel-background)] px-[7px] font-mono text-[11px] text-foreground/85",
        className,
      )}
    >
      <span className="truncate">{label}</span>
    </span>
  );
}

export function SetupStepGlyph({
  status,
  index,
}: {
  status: SetupStepStatus;
  index: number;
}) {
  if (status === "ok") {
    return (
      <span
        aria-hidden="true"
        className="inline-flex size-[18px] shrink-0 items-center justify-center rounded-full bg-[color-mix(in_srgb,var(--status-positive)_12%,transparent)] text-[var(--status-positive)]"
      >
        <Check className="size-[11px]" strokeWidth={2.75} />
      </span>
    );
  }
  if (status === "error") {
    return (
      <span
        aria-hidden="true"
        className="inline-flex size-[18px] shrink-0 items-center justify-center rounded-full bg-[color-mix(in_srgb,var(--destructive)_12%,transparent)] text-[10.5px] font-semibold text-destructive tabular-nums"
      >
        {index}
      </span>
    );
  }
  if (status === "active") {
    return (
      <span
        aria-hidden="true"
        className="inline-flex size-[18px] shrink-0 items-center justify-center rounded-full bg-[color-mix(in_srgb,var(--status-attention)_12%,transparent)] text-[10.5px] font-semibold text-[var(--status-attention)] shadow-[inset_0_0_0_1px_color-mix(in_srgb,var(--status-attention)_26%,transparent)] tabular-nums"
      >
        {index}
      </span>
    );
  }
  return (
    <span
      aria-hidden="true"
      className="inline-flex size-[18px] shrink-0 items-center justify-center rounded-full bg-[color-mix(in_srgb,var(--foreground)_6%,transparent)] text-[10.5px] font-semibold text-muted-foreground tabular-nums"
    >
      {index}
    </span>
  );
}

export function SetupQuietStatus({
  tone,
  children,
}: {
  tone: "ok" | "waiting" | "error";
  children: ReactNode;
}) {
  return (
    <span
      className={cn(
        "inline-flex items-center gap-1 text-xs font-medium whitespace-nowrap tabular-nums",
        tone === "ok" && "text-[var(--status-positive)]",
        tone === "waiting" && "text-muted-foreground/75",
        tone === "error" && "text-destructive",
      )}
    >
      {children}
    </span>
  );
}

export function SetupReadyBar({
  title,
  meta,
  actions,
}: {
  title: string;
  meta: string;
  actions?: ReactNode;
}) {
  return (
    <div className="flex flex-wrap items-center justify-between gap-2.5 rounded-lg border border-[color-mix(in_srgb,var(--status-positive)_24%,var(--surface-border))] bg-background px-3.5 py-2.5">
      <div className="flex min-w-0 flex-1 items-center gap-2.5">
        <SetupStepGlyph status="ok" index={1} />
        <div className="min-w-0">
          <div className="text-[13px] font-medium leading-snug text-foreground">
            {title}
          </div>
          <div className="mt-0.5 text-xs leading-relaxed text-muted-foreground tabular-nums">
            {meta}
          </div>
        </div>
      </div>
      {actions && (
        <div className="flex shrink-0 flex-wrap items-center gap-1.5">
          {actions}
        </div>
      )}
    </div>
  );
}

export function SetupStep({
  stepNumber,
  status,
  isLast = false,
  title,
  target,
  actions,
  children,
}: {
  stepNumber: number;
  status: SetupStepStatus;
  isLast?: boolean;
  title: ReactNode;
  target?: string;
  actions?: ReactNode;
  children?: ReactNode;
}) {
  const hasBody = Boolean(children);

  return (
    <div className="grid grid-cols-[22px_minmax(0,1fr)] gap-[11px]">
      <div className="flex flex-col items-center">
        <span
          aria-hidden="true"
          className={cn(
            "z-[1] mt-2.5 flex size-[22px] shrink-0 items-center justify-center rounded-full text-[11px] font-semibold tabular-nums",
            status === "ok" &&
              "bg-[color-mix(in_srgb,var(--status-positive)_12%,transparent)] text-[var(--status-positive)]",
            status === "active" &&
              "bg-primary text-primary-foreground shadow-[0_1px_3px_rgb(0_0_0/16%)]",
            status === "error" &&
              "bg-[color-mix(in_srgb,var(--destructive)_14%,transparent)] text-destructive",
            status === "waiting" &&
              "border border-[var(--surface-border)] bg-background text-muted-foreground/70",
          )}
        >
          {status === "ok" ? (
            <Check className="size-3" strokeWidth={2.7} />
          ) : (
            stepNumber
          )}
        </span>
        {!isLast && (
          <span
            aria-hidden="true"
            className={cn(
              "mt-[5px] -mb-[5px] min-h-3 w-[1.5px] flex-1 rounded-full",
              status === "ok"
                ? "bg-[color-mix(in_srgb,var(--status-positive)_45%,transparent)]"
                : "bg-[var(--surface-border)]",
            )}
          />
        )}
      </div>

      <div
        className={cn(
          "overflow-hidden rounded-lg border transition-colors",
          !isLast && "mb-2",
          status === "active" &&
            "border-[color-mix(in_srgb,var(--foreground)_18%,transparent)] bg-background shadow-[0_1px_3px_rgb(0_0_0/4%)] dark:border-white/17",
          status === "error" &&
            "border-[color-mix(in_srgb,var(--destructive)_34%,transparent)] bg-background",
          status === "ok" && "border-[var(--surface-border)] bg-background/80",
          status === "waiting" &&
            "border-dashed border-[var(--surface-border)] bg-background/55",
        )}
      >
        <div
          className={cn(
            "flex flex-wrap items-center justify-between gap-x-3 gap-y-2 px-3.5",
            hasBody ? "pt-[11px] pb-[9px]" : "py-2.5",
          )}
        >
          <div className="flex min-w-[160px] flex-1 flex-wrap items-center gap-[7px]">
            <span
              className={cn(
                "text-[13px] leading-snug",
                status === "waiting"
                  ? "font-medium text-muted-foreground"
                  : "font-medium text-foreground",
              )}
            >
              {title}
            </span>
            {target && <SetupTargetChip label={target} />}
          </div>
          {actions && (
            <div className="flex min-w-0 max-w-full flex-wrap items-center gap-1.5">
              {actions}
            </div>
          )}
        </div>

        {hasBody && <div className="px-3.5 pb-3">{children}</div>}
      </div>
    </div>
  );
}

export function MacHostAppHelp({
  hostApp,
  canEditHost,
  browserBusy,
  onSwitchToPlaywright,
}: {
  hostApp: string;
  canEditHost: boolean;
  browserBusy?: boolean;
  onSwitchToPlaywright?: () => void;
}) {
  const { t } = useTranslation();
  const { data: path } = useQuery({
    queryKey: ["desktop", "macAppBundlePath"],
    queryFn: Dialogs.macAppBundlePath,
    enabled: canEditHost && desktopRuntime().platform === "darwin",
    staleTime: Infinity,
    retry: false,
  });

  // A terminal or IDE can own the permission instead of the desktop bundle.
  const matchesBundle = Boolean(path && path.endsWith(`/${hostApp}.app`));

  return (
    <div className="mt-2.5 flex flex-col gap-2 rounded-[7px] border border-[var(--surface-border)] bg-[color-mix(in_srgb,var(--foreground)_2.6%,var(--background))] px-3 py-2.5 text-[11.5px] leading-[1.55] text-muted-foreground">
      <p className="text-pretty">
        {matchesBundle
          ? t("automation.readiness.addHostApp", { hostApp })
          : t("automation.browser.chromeMacPermissionDesc", { hostApp })}
      </p>
      {(matchesBundle || (canEditHost && onSwitchToPlaywright)) && (
        <div className="flex flex-wrap items-center justify-between gap-1.5">
          <div className="flex flex-wrap items-center gap-1.5">
            {matchesBundle && path && (
              <>
                <Button
                  type="button"
                  size="xs"
                  variant="outline"
                  title={path}
                  onClick={() =>
                    void Dialogs.showItemInFolder(path).catch((err) =>
                      toast.error(
                        err instanceof Error ? err.message : t("common.error"),
                      ),
                    )
                  }
                >
                  <FolderOpen data-icon="inline-start" aria-hidden="true" />
                  {t("files.revealInFinder")}
                </Button>
                <Button
                  type="button"
                  size="xs"
                  variant="outline"
                  title={path}
                  onClick={() =>
                    void copyTextToClipboard(path).then(
                      () => toast.success(t("common.copied")),
                      () => toast.error(t("automations.copyFailed")),
                    )
                  }
                >
                  <Copy data-icon="inline-start" aria-hidden="true" />
                  {t("settings.copyPath")}
                </Button>
              </>
            )}
          </div>
          {canEditHost && onSwitchToPlaywright && (
            <Button
              type="button"
              size="xs"
              variant="ghost"
              disabled={browserBusy}
              onClick={onSwitchToPlaywright}
            >
              {t("automation.browser.switchToPlaywright")}
            </Button>
          )}
        </div>
      )}
    </div>
  );
}

export function ChromeSetupStepper({
  chrome,
  server,
  isMac,
  canEditHost,
  npxAvailable,
  browserBusy,
  openingPrivacy,
  openingChrome,
  rechecking,
  connecting,
  expanded,
  onToggleExpanded,
  onOpenPrivacy,
  onOpenChromeDebug,
  onCopyDebugUrl,
  onRecheck,
  onConnect,
  onInspectTools,
  onSwitchToPlaywright,
}: {
  chrome: ChromeReadinessModel;
  server?: MCPServer;
  isMac: boolean;
  canEditHost: boolean;
  npxAvailable: boolean;
  browserBusy: boolean;
  openingPrivacy: MacPrivacyPane | null;
  openingChrome: boolean;
  rechecking: boolean;
  connecting: boolean;
  expanded: boolean;
  onToggleExpanded: () => void;
  onOpenPrivacy: (pane: MacPrivacyPane) => void;
  onOpenChromeDebug: () => void;
  onCopyDebugUrl: () => void;
  onRecheck: () => void;
  onConnect: () => void;
  onInspectTools: () => void;
  onSwitchToPlaywright: () => void;
}) {
  const { t } = useTranslation();
  const macHostFallback = t("automation.browser.chromeMacHostFallback");
  const tccItem = chrome.tcc;
  const hostAppRaw = tccItem?.targetLabel || macHostFallback;
  const hostAppChip =
    tccItem?.targetIsDev && tccItem.targetLabel
      ? t("automation.readiness.devHostSuffix", { host: tccItem.targetLabel })
      : hostAppRaw;

  if (chrome.allReady && !expanded) {
    const portPart = chrome.remoteDebugging.port
      ? t("automation.stepper.chromePortMeta", {
          port: chrome.remoteDebugging.port,
        })
      : t("automation.readiness.status.listening");
    const toolsPart = server?.probe?.ok
      ? t("mcp.toolCountTokens", {
          count: server.probe.toolCount,
          tokens: formatTokenCount(server.probe.estimatedTokens),
        })
      : "";
    const meta = toolsPart ? `${portPart} · ${toolsPart}` : portPart;

    return (
      <SetupReadyBar
        title={t("automation.stepper.chromeReadyTitle")}
        meta={meta}
        actions={
          <>
            {server && (
              <Button
                type="button"
                size="xs"
                variant="ghost"
                onClick={onInspectTools}
              >
                <Wrench data-icon="inline-start" aria-hidden="true" />
                {t("automation.inspectTools")}
              </Button>
            )}
            {canEditHost && (
              <Button
                type="button"
                size="xs"
                variant="outline"
                disabled={rechecking || connecting || !npxAvailable}
                onClick={onRecheck}
              >
                <RefreshCw
                  data-icon="inline-start"
                  className={rechecking || connecting ? "animate-spin" : undefined}
                  aria-hidden="true"
                />
                {t("automation.recheck")}
              </Button>
            )}
            <Button
              type="button"
              size="xs"
              variant="ghost"
              onClick={onToggleExpanded}
            >
              {t("automation.stepper.showSteps")}
              <ChevronRight data-icon="inline-end" aria-hidden="true" />
            </Button>
          </>
        }
      />
    );
  }

  const hasTccStep = Boolean(tccItem);
  const tccStatus: SetupStepStatus = !tccItem
    ? "ok"
    : tccItem.status === "ok"
      ? "ok"
      : tccItem.status === "error"
        ? "error"
        : "active";

  const debugStatus: SetupStepStatus =
    chrome.remoteDebugging.status === "ok"
      ? "ok"
      : chrome.remoteDebugging.status === "waiting"
        ? "waiting"
        : chrome.remoteDebugging.status === "error"
          ? "error"
          : "active";

  const connectStatus: SetupStepStatus = chrome.mcpConnected
    ? "ok"
    : debugStatus === "ok"
      ? server?.probe && !server.probe.ok
        ? "error"
        : "active"
      : "waiting";

  const debugStepNum = hasTccStep ? 2 : 1;
  const connectStepNum = hasTccStep ? 3 : 2;
  const pasteShortcut = t(
    isMac
      ? "automation.stepper.pasteShortcutMac"
      : "automation.stepper.pasteShortcutOther",
  );

  return (
    <div className="flex flex-col">
      {chrome.allReady && (
        <div className="mb-1.5 flex justify-end">
          <Button
            type="button"
            size="xs"
            variant="ghost"
            onClick={onToggleExpanded}
          >
            {t("automation.stepper.hideSteps")}
            <ChevronDown data-icon="inline-end" aria-hidden="true" />
          </Button>
        </div>
      )}

      {tccItem && (
        <SetupStep
          stepNumber={1}
          status={tccStatus}
          title={t("automation.readiness.item.chrome_tcc.title")}
          target={hostAppChip}
          actions={
            tccStatus === "ok" ? (
              <SetupQuietStatus tone="ok">
                {t("automation.readiness.status.passed")}
              </SetupQuietStatus>
            ) : !canEditHost ? (
              <SetupQuietStatus tone="waiting">
                {t("automation.readiness.peerOnly")}
              </SetupQuietStatus>
            ) : (
              <>
                <Button
                  type="button"
                  size="xs"
                  variant="default"
                  disabled={openingPrivacy === "filesAndFolders"}
                  onClick={() => onOpenPrivacy("filesAndFolders")}
                >
                  {t("automation.readiness.action.openFilesAndFolders")}
                </Button>
                <Button
                  type="button"
                  size="xs"
                  variant="outline"
                  disabled={openingPrivacy === "fullDiskAccess"}
                  onClick={() => onOpenPrivacy("fullDiskAccess")}
                >
                  {t("automation.readiness.action.openFullDiskAccess")}
                </Button>
              </>
            )
          }
        >
          {(tccStatus === "active" || tccStatus === "error") && (
            <>
              <p className="text-xs leading-[1.56] text-muted-foreground text-pretty">
                {t("automation.stepper.chromeTccDesc")}
              </p>
              {tccItem.errorDetail && (
                <p className="mt-1.5 flex items-start gap-1.5 break-all text-xs text-destructive">
                  <AlertCircle className="mt-0.5 size-3.5 shrink-0" />
                  <span>{tccItem.errorDetail}</span>
                </p>
              )}
              <MacHostAppHelp
                hostApp={hostAppRaw}
                canEditHost={canEditHost}
                browserBusy={browserBusy}
                onSwitchToPlaywright={onSwitchToPlaywright}
              />
            </>
          )}
        </SetupStep>
      )}

      <SetupStep
        stepNumber={debugStepNum}
        status={debugStatus}
        title={t("automation.browser.chromeStep1Title")}
        target={CHROME_REMOTE_DEBUGGING_URL}
        actions={
          debugStatus === "ok" ? (
            <SetupQuietStatus tone="ok">
              {chrome.remoteDebugging.port
                ? t("automation.readiness.status.listeningPort", {
                    port: chrome.remoteDebugging.port,
                  })
                : t("automation.readiness.status.listening")}
            </SetupQuietStatus>
          ) : debugStatus === "waiting" ? (
            <SetupQuietStatus tone="waiting">
              {t("automation.readiness.status.waitingFolder")}
            </SetupQuietStatus>
          ) : !canEditHost ? (
            <SetupQuietStatus tone="waiting">
              {t("automation.readiness.peerOnly")}
            </SetupQuietStatus>
          ) : (
            <>
              <Button
                type="button"
                size="xs"
                variant="ghost"
                disabled={rechecking}
                onClick={onRecheck}
              >
                <RefreshCw
                  data-icon="inline-start"
                  className={rechecking ? "animate-spin" : undefined}
                  aria-hidden="true"
                />
                {t("automation.stepper.recheckShort")}
              </Button>
              <Button
                type="button"
                size="xs"
                variant="default"
                disabled={openingChrome}
                onClick={onOpenChromeDebug}
              >
                <ExternalLink data-icon="inline-start" aria-hidden="true" />
                {t("automation.stepper.copyAndOpenChrome")}
              </Button>
            </>
          )
        }
      >
        {(debugStatus === "active" || debugStatus === "error") && (
          <>
            <p className="text-xs leading-[1.56] text-muted-foreground text-pretty">
              {t("automation.stepper.chromeDebugDesc", {
                shortcut: pasteShortcut,
              })}
            </p>
            <div className="mt-2 inline-flex max-w-full items-center gap-1 rounded-md border border-[var(--surface-border)] bg-[var(--panel-background)] py-0.5 pr-0.5 pl-2 font-mono text-[11px] text-foreground/85">
              <span className="truncate">{CHROME_REMOTE_DEBUGGING_URL}</span>
              <Button
                type="button"
                size="icon-xs"
                variant="ghost"
                className="size-5 shrink-0"
                aria-label={t("common.copy")}
                title={t("common.copy")}
                onClick={onCopyDebugUrl}
              >
                <Copy className="size-3" aria-hidden="true" />
              </Button>
            </div>
            {chrome.remoteDebugging.errorDetail && (
              <p className="mt-1.5 flex items-start gap-1.5 break-all text-xs text-destructive">
                <AlertCircle className="mt-0.5 size-3.5 shrink-0" />
                <span>{chrome.remoteDebugging.errorDetail}</span>
              </p>
            )}
            {server?.probe &&
              !server.probe.ok &&
              server.probe.errorCode === "chrome_remote_debugging_off" && (
                <p className="mt-1.5 flex items-start gap-1.5 text-xs leading-relaxed text-[var(--status-attention)]">
                  <AlertCircle className="mt-0.5 size-3.5 shrink-0" />
                  <span>
                    {t("automation.browser.chromeRemoteDebuggingOffDesc")}
                  </span>
                </p>
              )}
          </>
        )}
      </SetupStep>

      <SetupStep
        stepNumber={connectStepNum}
        status={connectStatus}
        isLast
        title={t("automation.browser.chromeStep2Title")}
        target="chrome-devtools-mcp"
        actions={
          connectStatus === "waiting" ? (
            <SetupQuietStatus tone="waiting">
              {debugStatus === "waiting"
                ? t("automation.readiness.status.waitingFolder")
                : t("automation.stepper.waitingDebug")}
            </SetupQuietStatus>
          ) : (
            <>
              {server && (
                <Button
                  type="button"
                  size="xs"
                  variant="ghost"
                  onClick={onInspectTools}
                >
                  <Wrench data-icon="inline-start" aria-hidden="true" />
                  {t("automation.inspectTools")}
                </Button>
              )}
              {connectStatus === "ok" && server?.probe?.ok && (
                <SetupQuietStatus tone="ok">
                  {t("mcp.toolCountTokens", {
                    count: server.probe.toolCount,
                    tokens: formatTokenCount(server.probe.estimatedTokens),
                  })}
                </SetupQuietStatus>
              )}
              {canEditHost && (
                <Button
                  type="button"
                  size="xs"
                  variant={connectStatus === "ok" ? "outline" : "default"}
                  disabled={connecting || !npxAvailable}
                  onClick={onConnect}
                >
                  <RefreshCw
                    data-icon="inline-start"
                    className={connecting ? "animate-spin" : undefined}
                    aria-hidden="true"
                  />
                  {connecting
                    ? t("mcp.probing")
                    : server?.probe
                      ? t("automation.recheck")
                      : t("automation.browser.verifyAndConnect")}
                </Button>
              )}
            </>
          )
        }
      >
        {(connectStatus === "active" || connectStatus === "error") && (
          <>
            <p className="text-xs leading-[1.56] text-muted-foreground text-pretty">
              {t("automation.browser.chromeStep2Desc")}
            </p>
            {server?.probe &&
              !server.probe.ok &&
              server.probe.errorCode !== "chrome_macos_permission" &&
              server.probe.errorCode !== "chrome_remote_debugging_off" && (
                <p className="mt-1.5 flex items-start gap-1.5 break-all text-xs text-destructive">
                  <AlertCircle className="mt-0.5 size-3.5 shrink-0" />
                  <span>{server.probe.error}</span>
                </p>
              )}
          </>
        )}
      </SetupStep>
    </div>
  );
}

export function CuaPermissionsSublist({
  items,
  canEditHost,
  openingPrivacy,
  verifyingCapture,
  onOpenPrivacy,
  onVerifyCapture,
}: {
  items: ReadinessItem[];
  canEditHost: boolean;
  openingPrivacy: MacPrivacyPane | null;
  verifyingCapture: boolean;
  onOpenPrivacy: (pane: MacPrivacyPane) => void;
  onVerifyCapture: () => void;
}) {
  const { t } = useTranslation();

  return (
    <div className="@container mt-2.5 overflow-hidden rounded-[7px] border border-[var(--surface-border)] bg-[var(--panel-background)] divide-y divide-[var(--surface-border)]">
      {items.map((item, idx) => {
        const status: SetupStepStatus =
          item.status === "ok"
            ? "ok"
            : item.status === "waiting"
              ? "waiting"
              : item.status === "error"
                ? "error"
                : "active";

        let actionEl: ReactNode = null;
        if (status === "ok") {
          actionEl = (
            <SetupQuietStatus tone="ok">
              {t("automation.readiness.status.passed")}
            </SetupQuietStatus>
          );
        } else if (status === "waiting") {
          actionEl = (
            <SetupQuietStatus tone="waiting">
              {t("automation.readiness.status.waitingScreen")}
            </SetupQuietStatus>
          );
        } else if (!canEditHost) {
          actionEl = (
            <SetupQuietStatus tone="waiting">
              {t("automation.readiness.peerOnly")}
            </SetupQuietStatus>
          );
        } else if (item.id === "cua_accessibility") {
          actionEl = (
            <Button
              type="button"
              size="xs"
              variant="default"
              disabled={openingPrivacy === "accessibility"}
              onClick={() => onOpenPrivacy("accessibility")}
            >
              {t("automation.readiness.action.openSettings")}
            </Button>
          );
        } else if (item.id === "cua_screen_recording") {
          actionEl = (
            <Button
              type="button"
              size="xs"
              variant="default"
              disabled={openingPrivacy === "screenRecording"}
              onClick={() => onOpenPrivacy("screenRecording")}
            >
              {t("automation.readiness.action.openSettings")}
            </Button>
          );
        } else if (item.id === "cua_direct_capture") {
          actionEl = (
            <Button
              type="button"
              size="xs"
              variant="default"
              disabled={verifyingCapture}
              onClick={onVerifyCapture}
            >
              {verifyingCapture && (
                <RefreshCw
                  data-icon="inline-start"
                  className="animate-spin"
                  aria-hidden="true"
                />
              )}
              {t(
                verifyingCapture
                  ? "automation.readiness.action.verifying"
                  : "automation.readiness.action.verifyCapture",
              )}
            </Button>
          );
        }

        return (
          <div
            key={item.id}
            className={cn(
              "grid grid-cols-[18px_minmax(0,1fr)] items-center gap-x-2.5 gap-y-2 bg-background px-[11px] py-[9px] @[420px]:grid-cols-[18px_minmax(0,1fr)_auto]",
              status === "active" &&
                "bg-[color-mix(in_srgb,var(--status-attention)_3%,var(--background))]",
            )}
          >
            <SetupStepGlyph status={status} index={idx + 1} />
            <div className="min-w-0">
              <div
                className={cn(
                  "text-[12.5px] font-medium leading-snug",
                  status === "ok"
                    ? "text-foreground/80"
                    : status === "waiting"
                      ? "text-muted-foreground"
                      : "text-foreground",
                )}
              >
                {t(`automation.readiness.item.${item.id}.title`)}
              </div>
              <div className="text-[11.5px] leading-relaxed text-muted-foreground">
                {t(`automation.readiness.item.${item.id}.purpose`)}
              </div>
            </div>
            <div className="col-start-2 flex items-center @[420px]:col-start-3 @[420px]:justify-end">
              {actionEl}
            </div>
          </div>
        );
      })}
    </div>
  );
}
