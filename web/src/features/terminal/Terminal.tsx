import {
  memo,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type ComponentProps,
  type CSSProperties,
} from "react";
import { useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import {
  LoaderCircle,
  MessageSquarePlus,
  Play,
  Plus,
  RefreshCw,
  SquareSplitHorizontal,
  SquareSplitVertical,
  TerminalSquare,
  Trash2,
  X,
} from "lucide-react";
import { toast } from "sonner";
import { useHost } from "@/api/hostContext";
import type { LaunchConfig } from "@/api/types.gen";
import { registerTerminalHandle } from "@/components/workbench/commandBridge";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { isMac } from "@/features/settings/shortcuts";
import TerminalPane, {
  type TerminalCommandBlock,
  type TerminalPaneHandle,
} from "./TerminalPane";
import {
  buildTerminalChatContext,
  type TerminalChatContext,
} from "./terminalReference";
import {
  closeTerminals,
  fetchTerminalSnapshot,
  listTerminals,
  terminalPath,
  type SplitDirection,
  type TerminalLayout,
  type TerminalLeaf,
} from "./terminalSession";

const MAX_PANES = 4;

function replacePane(
  layout: TerminalLayout,
  id: string,
  replace: (leaf: TerminalLeaf) => TerminalLayout | null,
): TerminalLayout | null {
  if ("id" in layout) return layout.id === id ? replace(layout) : layout;
  const first = replacePane(layout.first, id, replace);
  const second = replacePane(layout.second, id, replace);
  if (!first || !second) return first ?? second;
  return { ...layout, first, second };
}

// Keep the surfaces as keyed siblings. A split or collapse only changes
// their bounds, so React never remounts a surviving shell.
function paneBounds(
  layout: TerminalLayout,
  x = 0,
  y = 0,
  width = 100,
  height = 100,
): (TerminalLeaf & { style: CSSProperties })[] {
  if ("id" in layout) {
    return [
      {
        ...layout,
        style: {
          left: `${x}%`,
          top: `${y}%`,
          width: `${width}%`,
          height: `${height}%`,
          borderInlineStartWidth: x > 0 ? 1 : 0,
          borderTopWidth: y > 0 ? 1 : 0,
        },
      },
    ];
  }
  if (layout.direction === "right") {
    const half = width / 2;
    return [
      ...paneBounds(layout.first, x, y, half, height),
      ...paneBounds(layout.second, x + half, y, half, height),
    ];
  }
  const half = height / 2;
  return [
    ...paneBounds(layout.first, x, y, width, half),
    ...paneBounds(layout.second, x, y + half, width, half),
  ];
}

const Terminal = memo(function Terminal({
  focused,
  layout,
  closingTab,
  onLayoutChange,
  onNew,
  onClose,
  onOpenLocalPreview,
  onSendToChat,
  ...session
}: Pick<ComponentProps<typeof TerminalPane>, "dark" | "onOpenLocalPreview"> & {
  agentId: string;
  sessionId?: string;
  focused: boolean;
  layout: TerminalLayout;
  closingTab: boolean;
  onLayoutChange: (change: (layout: TerminalLayout) => TerminalLayout) => void;
  onNew: () => void;
  onClose: () => void;
  onSendToChat?: (context: TerminalChatContext, sessionId?: string) => void;
}) {
  const { t } = useTranslation();
  const host = useHost();
  const panel = useRef<HTMLElement>(null);
  const paneHandles = useRef(new Map<string, TerminalPaneHandle>());
  const [selection, setSelected] = useState<string>();
  const [closing, setClosing] = useState(false);
  const [capturing, setCapturing] = useState(false);
  const pendingCommands = useRef(new Map<string, string>());
  const peerMode = host.isRemote;
  const launchQuery = useQuery({
    queryKey: ["launch-configs", session.agentId, session.sessionId ?? ""],
    queryFn: ({ signal }) => {
      const base = `/agents/${encodeURIComponent(session.agentId)}/launch-configs`;
      return host.api<LaunchConfig[]>(
        session.sessionId
          ? `${base}?sessionId=${encodeURIComponent(session.sessionId)}`
          : base,
        undefined,
        undefined,
        signal,
      );
    },
    enabled: focused && !peerMode && !!session.agentId,
    staleTime: 15_000,
    retry: false,
  });
  const launchConfigs = launchQuery.data ?? [];
  const activeTerminalsQuery = useQuery({
    queryKey: ["active-terminals", session.agentId, session.sessionId ?? ""],
    queryFn: ({ client }) => listTerminals(session.agentId, session.sessionId, client),
    enabled: focused && !!session.agentId,
    staleTime: 10_000,
    retry: false,
  });
  const panes = paneBounds(layout);
  const openPaneIds = new Set(panes.map((pane) => pane.id));
  const backgroundTerminals = (activeTerminalsQuery.data ?? []).filter(
    (item) => item.status === "running" && !openPaneIds.has(item.id),
  );
  const selected =
    panes.find((pane) => pane.id === selection)?.id ?? panes[0].id;
  const atSplitLimit = panes.length >= MAX_PANES;

  const focusSelectedPane = () => {
    paneHandles.current.get(selected)?.focus();
  };

  useEffect(() => {
    if (!focused) return;
    const frame = requestAnimationFrame(() => {
      if (!panel.current?.contains(document.activeElement))
        paneHandles.current.get(selected)?.focus();
    });
    return () => cancelAnimationFrame(frame);
  }, [focused, selected]);

  const focusRequested = useRef<string>(undefined);
  useLayoutEffect(() => {
    if (focusRequested.current !== selected) return;
    const frame = requestAnimationFrame(() => {
      if (focusRequested.current !== selected) return;
      focusRequested.current = undefined;
      paneHandles.current.get(selected)?.focus();
    });
    return () => cancelAnimationFrame(frame);
  }, [selected, layout]);

  function summaryForPane(paneId: string) {
    return (activeTerminalsQuery.data ?? []).find((item) => item.id === paneId);
  }

  function deliverTerminalContext(context: TerminalChatContext | null) {
    if (!context || !onSendToChat) return;
    onSendToChat(context, session.sessionId);
  }

  function sendPaneSelection(paneId: string, text: string, fix: boolean) {
    if (!onSendToChat) return;
    const summary = summaryForPane(paneId);
    const context = buildTerminalChatContext({
      terminalId: paneId,
      cwd: summary?.cwd,
      text,
      fallbackLabel: t("workspace.terminal"),
      formatLines: (count) => t("terminal.linesCount", { count }),
      prefillText: fix ? t("terminal.fixPrefill") : undefined,
    });
    deliverTerminalContext(context);
  }

  function sendPaneBlock(
    paneId: string,
    block: TerminalCommandBlock,
    fix: boolean,
  ) {
    if (!onSendToChat) return;
    const summary = summaryForPane(paneId);
    const context = buildTerminalChatContext({
      terminalId: paneId,
      cwd: summary?.cwd,
      command: block.command,
      exitCode: block.exitCode,
      text: block.text,
      lines: block.lines,
      fallbackLabel: t("workspace.terminal"),
      formatLines: (count) => t("terminal.linesCount", { count }),
      prefillText: fix ? t("terminal.fixPrefill") : undefined,
    });
    deliverTerminalContext(context);
  }

  async function sendPaneRecent(paneId: string, fix = false) {
    if (!onSendToChat || capturing) return;
    const handle = paneHandles.current.get(paneId);
    const selectedText = handle?.getSelectionText();
    if (selectedText) {
      sendPaneSelection(paneId, selectedText, fix);
      return;
    }
    const oscBlock = handle?.getLastCommandBlock();
    if (oscBlock && oscBlock.text) {
      sendPaneBlock(paneId, oscBlock, fix);
      return;
    }
    setCapturing(true);
    try {
      const snap = await fetchTerminalSnapshot(
        session.agentId,
        paneId,
        session.sessionId,
        80,
        host.client,
      );
      if (!snap.text.trim()) {
        toast.info(
          t(snap.altScreen ? "terminal.altScreenHint" : "terminal.noOutput"),
        );
        return;
      }
      const context = buildTerminalChatContext({
        terminalId: snap.terminalId || paneId,
        cwd: snap.cwd,
        command: snap.command,
        exitCode: snap.exitCode,
        text: snap.text,
        lines: snap.lines,
        truncated: snap.truncated,
        sensitiveHint: snap.sensitiveHint,
        fallbackLabel: t("workspace.terminal"),
        formatLines: (count) => t("terminal.linesCount", { count }),
        prefillText: fix ? t("terminal.fixPrefill") : undefined,
      });
      deliverTerminalContext(context);
    } catch (error) {
      toast.error(error instanceof Error ? error.message : String(error));
    } finally {
      setCapturing(false);
    }
  }

  function selectPane(id: string) {
    focusRequested.current = id;
    setSelected(id);
  }

  function split(
    direction: SplitDirection,
    initialCommand?: string,
    attachId?: string,
  ) {
    if (atSplitLimit || closing || closingTab) return;
    const id = attachId ?? crypto.randomUUID();
    if (initialCommand) {
      pendingCommands.current.set(id, initialCommand);
    }
    onLayoutChange(
      (current) =>
        replacePane(current, selected, (leaf) => ({
          direction,
          first: leaf,
          second: attachId ? { id, started: true } : { id },
        }))!,
    );
    selectPane(id);
  }

  async function closePane() {
    if (closing || closingTab) return;
    if (panes.length === 1) {
      onClose();
      return;
    }
    setClosing(true);
    try {
      pendingCommands.current.delete(selected);
      await closeTerminals(session.agentId, session.sessionId, [selected], host.client);
      onLayoutChange(
        (current) => replacePane(current, selected, () => null) ?? current,
      );
      const index = panes.findIndex((pane) => pane.id === selected);
      selectPane((panes[index + 1] ?? panes[index - 1]).id);
    } catch (error) {
      toast.error(String(error));
    } finally {
      setClosing(false);
    }
  }

  const handleRef = useRef({
    canSplit: () => !atSplitLimit && !closing && !closingTab,
    canClose: () => !closing && !closingTab,
    splitRight: () => split("right"),
    splitDown: () => split("down"),
    newTerminal: () => onNew(),
    closePane: () => {
      void closePane();
    },
    focus: () => focusSelectedPane(),
  });
  handleRef.current = {
    canSplit: () => !atSplitLimit && !closing && !closingTab,
    canClose: () => !closing && !closingTab,
    splitRight: () => split("right"),
    splitDown: () => split("down"),
    newTerminal: () => onNew(),
    closePane: () => {
      void closePane();
    },
    focus: () => focusSelectedPane(),
  };
  useEffect(
    () =>
      registerTerminalHandle({
        element: () => panel.current,
        canSplit: () => handleRef.current.canSplit(),
        canClose: () => handleRef.current.canClose(),
        splitRight: () => handleRef.current.splitRight(),
        splitDown: () => handleRef.current.splitDown(),
        newTerminal: () => handleRef.current.newTerminal(),
        closePane: () => handleRef.current.closePane(),
        focus: () => handleRef.current.focus(),
      }),
    [],
  );

  const actions = [
    {
      icon: SquareSplitHorizontal,
      label: "splitRight",
      run: () => split("right"),
      disabled: atSplitLimit || closing || closingTab,
    },
    {
      icon: SquareSplitVertical,
      label: "splitDown",
      run: () => split("down"),
      disabled: atSplitLimit || closing || closingTab,
    },
    { icon: Plus, label: "new", run: onNew, disabled: false },
    {
      icon: Trash2,
      label: "close",
      run: closePane,
      disabled: closing || closingTab,
    },
  ] as const;

  return (
    <section
      ref={panel}
      className="terminal-panel"
      aria-label={t("workspace.terminal")}
    >
      <div className="terminal-panes">
        {panes.map(({ id, style, started }) => (
          <TerminalPane
            key={id}
            ref={(handle) => {
              if (handle) paneHandles.current.set(id, handle);
              else paneHandles.current.delete(id);
            }}
            style={style}
            terminalId={id}
            started={started === true}
            closing={closingTab || closing}
            onStarted={() =>
              onLayoutChange(
                (current) =>
                  replacePane(current, id, () => ({ id, started: true })) ??
                  current,
              )
            }
            onRestart={async () => {
              await closeTerminals(session.agentId, session.sessionId, [id], host.client);
              const next = crypto.randomUUID();
              onLayoutChange(
                (current) =>
                  replacePane(current, id, () => ({ id: next })) ?? current,
              );
              if (selected === id) selectPane(next);
            }}
            selected={panes.length > 1 && selected === id}
            onSelect={() => setSelected(id)}
            onOpenLocalPreview={onOpenLocalPreview}
            onSendSelectionToChat={
              onSendToChat
                ? (text, fix) => sendPaneSelection(id, text, fix)
                : undefined
            }
            onSendCommandBlockToChat={
              onSendToChat
                ? (block, fix) => sendPaneBlock(id, block, fix)
                : undefined
            }
            onSendRecentToChat={
              onSendToChat
                ? (fix) => {
                    void sendPaneRecent(id, fix);
                  }
                : undefined
            }
            initialCommand={pendingCommands.current.get(id)}
            onInitialCommandConsumed={() => {
              pendingCommands.current.delete(id);
            }}
            path={terminalPath(session.agentId, session.sessionId)}
            dark={session.dark}
          />
        ))}
      </div>
      <div
        className="terminal-actions"
        role="group"
        aria-label={t("terminal.actions")}
      >
        {onSendToChat && (
          <Button
            type="button"
            variant="ghost"
            size="icon-sm"
            aria-label={t("terminal.sendRecentOutput")}
            title={`${t("terminal.sendRecentOutput")} (${isMac ? "⌘⇧L" : "Ctrl+Shift+L"})`}
            disabled={closing || closingTab || capturing}
            onClick={() => void sendPaneRecent(selected, false)}
          >
            {capturing ? (
              <LoaderCircle
                aria-hidden="true"
                className="motion-safe:animate-spin"
              />
            ) : (
              <MessageSquarePlus aria-hidden="true" />
            )}
          </Button>
        )}
        {backgroundTerminals.length > 0 && (
          <DropdownMenu
            onOpenChange={(open) => {
              if (open) void activeTerminalsQuery.refetch();
            }}
          >
            <DropdownMenuTrigger asChild>
              <Button
                type="button"
                variant="ghost"
                size="icon-sm"
                aria-label={t("terminal.activeSessions")}
                title={t("terminal.activeSessions")}
                disabled={closing || closingTab}
              >
                <TerminalSquare aria-hidden="true" />
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent side="left" align="start" className="w-72">
              <DropdownMenuLabel className="flex items-center justify-between text-xs">
                <span>{t("terminal.activeSessions")}</span>
                <Button
                  type="button"
                  variant="ghost"
                  size="icon-xs"
                  aria-label={t("browser.reload")}
                  onClick={(event) => {
                    event.preventDefault();
                    event.stopPropagation();
                    void activeTerminalsQuery.refetch();
                  }}
                >
                  <RefreshCw
                    size={12}
                    className={
                      activeTerminalsQuery.isFetching
                        ? "motion-safe:animate-spin"
                        : undefined
                    }
                  />
                </Button>
              </DropdownMenuLabel>
              <DropdownMenuSeparator />
              {backgroundTerminals.map((item) => (
                <DropdownMenuItem
                  key={item.id}
                  disabled={atSplitLimit || closing || closingTab}
                  onSelect={() => split("right", undefined, item.id)}
                  className="flex items-center justify-between gap-2 py-1.5"
                >
                  <div className="flex min-w-0 flex-col gap-0.5">
                    <span className="truncate font-mono text-xs font-medium">
                      {item.id.slice(0, 8)}
                    </span>
                    <span className="truncate font-mono text-[11px] text-muted-foreground">
                      {item.cwd}
                    </span>
                  </div>
                  <Button
                    type="button"
                    variant="ghost"
                    size="icon-xs"
                    aria-label={t("terminal.terminateSession")}
                    title={t("terminal.terminateSession")}
                    onClick={(event) => {
                      event.preventDefault();
                      event.stopPropagation();
                      void closeTerminals(
                        session.agentId,
                        session.sessionId,
                        [item.id],
                        host.client,
                      ).then(
                        () => void activeTerminalsQuery.refetch(),
                        (error) => toast.error(String(error)),
                      );
                    }}
                  >
                    <X size={12} aria-hidden="true" />
                  </Button>
                </DropdownMenuItem>
              ))}
            </DropdownMenuContent>
          </DropdownMenu>
        )}
        {launchConfigs.length > 0 && (
          <DropdownMenu
            onOpenChange={(open) => {
              if (open) void launchQuery.refetch();
            }}
          >
            <DropdownMenuTrigger asChild>
              <Button
                type="button"
                variant="ghost"
                size="icon-sm"
                aria-label={t("terminal.runConfig")}
                title={t("terminal.runConfig")}
                disabled={closing || closingTab}
              >
                <Play aria-hidden="true" />
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent side="left" align="start" className="w-72">
              <DropdownMenuLabel className="flex items-center justify-between text-xs">
                <span>{t("terminal.launchConfigs")}</span>
                <Button
                  type="button"
                  variant="ghost"
                  size="icon-xs"
                  aria-label={t("browser.reload")}
                  onClick={(event) => {
                    event.preventDefault();
                    event.stopPropagation();
                    void launchQuery.refetch();
                  }}
                >
                  <RefreshCw
                    size={12}
                    className={
                      launchQuery.isFetching
                        ? "motion-safe:animate-spin"
                        : undefined
                    }
                  />
                </Button>
              </DropdownMenuLabel>
              <DropdownMenuSeparator />
              {launchConfigs.map((cfg, index) => (
                <DropdownMenuItem
                  key={`${cfg.source}:${cfg.name}:${index}`}
                  disabled={atSplitLimit || closing || closingTab}
                  title={cfg.command}
                  onSelect={() => split("right", cfg.command)}
                  className="flex flex-col items-stretch gap-0.5 py-1.5"
                >
                  <div className="flex items-center justify-between gap-2 text-xs">
                    <span className="truncate font-medium">{cfg.name}</span>
                    {cfg.port ? (
                      <span className="shrink-0 text-[11px] text-muted-foreground tabular-nums">
                        :{cfg.port}
                      </span>
                    ) : null}
                  </div>
                  <span className="truncate font-mono text-[11px] text-muted-foreground">
                    {cfg.command}
                  </span>
                </DropdownMenuItem>
              ))}
              {atSplitLimit && (
                <>
                  <DropdownMenuSeparator />
                  <div className="px-2 py-1 text-[11px] text-muted-foreground">
                    {t("terminal.splitLimit", { count: MAX_PANES })}
                  </div>
                </>
              )}
            </DropdownMenuContent>
          </DropdownMenu>
        )}
        {actions.map(({ icon: Icon, label, run, disabled }) => (
          <Button
            key={label}
            type="button"
            variant="ghost"
            size="icon-sm"
            aria-label={t(`terminal.${label}`)}
            title={
              disabled
                ? t("terminal.splitLimit", { count: MAX_PANES })
                : t(`terminal.${label}`)
            }
            aria-disabled={disabled || undefined}
            onClick={run}
          >
            <Icon aria-hidden="true" />
          </Button>
        ))}
      </div>
    </section>
  );
});

export default Terminal;
