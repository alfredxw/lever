import {
  useEffect,
  useImperativeHandle,
  useLayoutEffect,
  useRef,
  useState,
  type CSSProperties,
  type MouseEvent as ReactMouseEvent,
  type Ref,
} from "react";
import { useTranslation } from "react-i18next";
import { Terminal as XTerm, type IMarker } from "@xterm/xterm";
import { FitAddon } from "@xterm/addon-fit";
import { WebLinksAddon } from "@xterm/addon-web-links";
import {
  Copy,
  MessageSquarePlus,
  RotateCcw,
  Wrench,
  X,
} from "lucide-react";
import { toast } from "sonner";
import { createApiWebSocket } from "@/api/client";
import { Dialogs, isDesktopApp } from "@/api/desktop";
import { useHost } from "@/api/hostContext";
import {
  ActionContextMenu,
  type MenuAction,
} from "@/components/ui/action-context-menu";
import { Button } from "@/components/ui/button";
import { browserAddress } from "@/features/browser/browserAddress";
import { isMac } from "@/features/settings/shortcuts";
import { useEventCallback } from "@/hooks/useEventCallback";
import {
  countLines,
  normalizeTerminalSnippetText,
} from "./terminalReference";
import "@xterm/xterm/css/xterm.css";

// Match complete loopback URLs without surrounding log punctuation.
const loopbackLinkPattern =
  /(?<![\w/?#=&%])https?:\/\/(?:localhost|127\.0\.0\.1|\[::1\])(?::\d+)?(?:[/?#][^\s"'<>`\\]*?)?(?=[.,;!?)\]}]*(?:[\s"'<>`]|$))/i;

type Status =
  | { type: "connecting" | "reconnecting" | "ready" | "disconnected" | "ended" }
  | { type: "exited"; code: number }
  | { type: "error"; message: string };

export type TerminalResult =
  | { type: "exited"; code: number }
  | { type: "ended" | "disconnected" }
  | { type: "error"; message: string };

export type TerminalCommandBlock = {
  command?: string;
  exitCode?: number;
  text: string;
  lines: number;
};

export type TerminalPaneHandle = {
  focus: () => void;
  getSelectionText: () => string;
  getLastCommandBlock: () => TerminalCommandBlock | null;
};

type TrackedOscBlock = {
  command?: string;
  exitCode?: number;
  outputStart: IMarker;
  outputEnd?: IMarker;
};

type FailedCommandNotice = {
  id: number;
  command?: string;
  exitCode: number;
};

function readBufferSlice(
  term: XTerm,
  startLine: number,
  endLine: number,
  startCol = 0,
): string {
  const buf = term.buffer.active;
  const maxLine = Math.min(endLine, buf.length - 1);
  const firstLine = Math.max(0, startLine);
  if (firstLine > maxLine) return "";
  const logicalLines: string[] = [];
  for (let row = firstLine; row <= maxLine; row += 1) {
    const line = buf.getLine(row);
    if (!line) continue;
    const raw = line.translateToString(true, row === firstLine ? startCol : 0);
    if (line.isWrapped && logicalLines.length > 0) {
      logicalLines[logicalLines.length - 1] += raw;
    } else {
      logicalLines.push(raw);
    }
  }
  return normalizeTerminalSnippetText(logicalLines.join("\n"));
}

function theme() {
  const css = getComputedStyle(document.documentElement);
  const background = css.getPropertyValue("--background").trim();
  const foreground = css.getPropertyValue("--foreground").trim();
  return {
    background,
    foreground,
    cursor: foreground,
    cursorAccent: background,
    selectionBackground: css.getPropertyValue("--accent").trim(),
  };
}

export default function TerminalPane({
  path,
  terminalId,
  started,
  closing,
  onStarted,
  onRestart,
  dark,
  ref,
  style,
  selected,
  onSelect,
  readOnly = false,
  onResult,
  onOpenLocalPreview,
  onSendSelectionToChat,
  onSendCommandBlockToChat,
  onSendRecentToChat,
  initialCommand,
  onInitialCommandConsumed,
}: {
  path: string;
  terminalId: string;
  started: boolean;
  closing: boolean;
  onStarted?: () => void;
  onRestart?: () => Promise<void>;
  dark?: boolean;
  ref?: Ref<TerminalPaneHandle>;
  style: CSSProperties;
  selected: boolean;
  onSelect?: () => void;
  readOnly?: boolean;
  onResult?: (result: TerminalResult) => void;
  onOpenLocalPreview?: (url: string) => void;
  onSendSelectionToChat?: (text: string, fix: boolean) => void;
  onSendCommandBlockToChat?: (block: TerminalCommandBlock, fix: boolean) => void;
  onSendRecentToChat?: (fix?: boolean) => void;
  initialCommand?: string;
  onInitialCommandConsumed?: () => void;
}) {
  const { t } = useTranslation();
  const host = useHost();
  const container = useRef<HTMLDivElement>(null);
  const terminal = useRef<XTerm | null>(null);
  const clientIdRef = useRef(crypto.randomUUID());
  const startedRef = useRef(started);
  const notifyStarted = useRef(onStarted);
  notifyStarted.current = onStarted;
  const notifyResult = useRef(onResult);
  notifyResult.current = onResult;
  const initialCommandRef = useRef(initialCommand);
  const consumedInitialCommandRef = useRef(false);
  if (!consumedInitialCommandRef.current && initialCommand !== undefined) {
    initialCommandRef.current = initialCommand;
  }
  const consumeInitialCommandRef = useRef(onInitialCommandConsumed);
  consumeInitialCommandRef.current = onInitialCommandConsumed;
  const localPreviewEnabled = Boolean(onOpenLocalPreview);
  const openLocalPreview = useEventCallback(
    (event: MouseEvent, link: string) => {
      if (event.button !== 0 || !(isMac ? event.metaKey : event.ctrlKey))
        return;
      const url = browserAddress(link);
      if (
        !url ||
        !["localhost", "127.0.0.1", "[::1]"].includes(new URL(url).hostname)
      )
        return;
      event.preventDefault();
      onOpenLocalPreview?.(url);
    },
  );
  const localPreviewHint = useEventCallback(() =>
    t("terminal.openLocalPreview", { modifier: isMac ? "⌘" : "Ctrl" }),
  );
  const [attempt, setAttempt] = useState(0);
  const [restarting, setRestarting] = useState(false);
  const [trimmed, setTrimmed] = useState(false);
  const [status, setStatus] = useState<Status>({ type: "connecting" });
  const [viewerMode, setViewerMode] = useState<"control" | "observe">(
    readOnly ? "observe" : "control",
  );
  const [viewerCount, setViewerCount] = useState(1);
  const sendControlRef = useRef<((next: "control" | "observe") => void) | null>(
    null,
  );
  const [selectionLines, setSelectionLines] = useState(0);
  const [failedNotice, setFailedNotice] = useState<FailedCommandNotice | null>(
    null,
  );
  const [contextPoint, setContextPoint] = useState<{
    x: number;
    y: number;
  } | null>(null);
  const lastBlockRef = useRef<TrackedOscBlock | null>(null);
  const failedBlockRef = useRef<TrackedOscBlock | null>(null);
  const canSendToChat = !readOnly && Boolean(onSendSelectionToChat || onSendRecentToChat);

  const sendSelection = useEventCallback((fix: boolean) => {
    const term = terminal.current;
    if (!term || !onSendSelectionToChat) return;
    const text = normalizeTerminalSnippetText(term.getSelection());
    if (!text) return;
    onSendSelectionToChat(text, fix);
    term.clearSelection();
    setSelectionLines(0);
  });

  const sendRecent = useEventCallback((fix: boolean = false) => {
    onSendRecentToChat?.(fix);
  });

  const extractBlock = useEventCallback(
    (block: TrackedOscBlock | null): TerminalCommandBlock | null => {
      const term = terminal.current;
      if (!term || !block) return null;
      const startLine = block.outputStart.line;
      if (startLine < 0) return null;
      const buf = term.buffer.active;
      const endLine =
        block.outputEnd && block.outputEnd.line >= startLine
          ? Math.max(startLine, block.outputEnd.line - 1)
          : buf.baseY + buf.cursorY;
      const text = readBufferSlice(term, startLine, endLine);
      if (!text && !(typeof block.exitCode === "number" && block.exitCode !== 0)) {
        return null;
      }
      return {
        command: block.command,
        exitCode: block.exitCode,
        text,
        lines: countLines(text),
      };
    },
  );

  const sendFailedBlock = useEventCallback((fix: boolean) => {
    const block = extractBlock(failedBlockRef.current ?? lastBlockRef.current);
    if (block && block.text && onSendCommandBlockToChat) {
      onSendCommandBlockToChat(block, fix);
      setFailedNotice(null);
      return;
    }
    setFailedNotice(null);
    sendRecent(fix);
  });

  useImperativeHandle(
    ref,
    () => ({
      focus: () => terminal.current?.focus(),
      getSelectionText: () =>
        normalizeTerminalSnippetText(terminal.current?.getSelection() ?? ""),
      getLastCommandBlock: () => extractBlock(lastBlockRef.current),
    }),
    [extractBlock],
  );

  useLayoutEffect(() => {
    const element = container.current!;
    const term = new XTerm({
      cursorBlink: false,
      fontFamily: 'ui-monospace, "SF Mono", Menlo, Consolas, monospace',
      fontSize: 13,
      minimumContrastRatio: 4.5,
      scrollback: 5000,
      theme: theme(),
      screenReaderMode: false,
      allowProposedApi: false,
      disableStdin: true,
    });
    const fit = new FitAddon();
    term.loadAddon(fit);
    if (localPreviewEnabled) {
      term.loadAddon(
        new WebLinksAddon(openLocalPreview, {
          urlRegex: loopbackLinkPattern,
          hover: () => {
            element.title = localPreviewHint();
          },
          leave: () => element.removeAttribute("title"),
        }),
      );
    }
    term.open(element);
    terminal.current = term;
    const markers: IMarker[] = [];
    const trackMarker = (offset = 0) => {
      const marker = term.registerMarker(offset);
      if (marker) markers.push(marker);
      return marker;
    };
    let inputStartMarker: IMarker | undefined;
    let inputStartCol = 0;
    let activeBlock: TrackedOscBlock | null = null;
    let failedNoticeSeq = 0;
    const oscDisposable = term.parser.registerOscHandler(133, (data) => {
      const [kind, rawCode] = data.split(";");
      const buf = term.buffer.active;
      switch (kind) {
        case "A":
          inputStartMarker = undefined;
          break;
        case "B":
          inputStartMarker = trackMarker(0);
          inputStartCol = buf.cursorX;
          break;
        case "C": {
          const endLine = buf.baseY + buf.cursorY;
          const cmd =
            inputStartMarker && inputStartMarker.line >= 0
              ? readBufferSlice(
                  term,
                  inputStartMarker.line,
                  endLine,
                  inputStartCol,
                )
                  .split("\n")[0]
                  ?.trim()
              : undefined;
          inputStartMarker = undefined;
          const outputStart = trackMarker(0);
          if (outputStart) {
            activeBlock = {
              command: cmd || undefined,
              outputStart,
            };
            lastBlockRef.current = activeBlock;
          }
          setFailedNotice(null);
          break;
        }
        case "D": {
          const parsedCode =
            rawCode !== undefined && rawCode !== ""
              ? Number.parseInt(rawCode, 10)
              : Number.NaN;
          const exitCode = Number.isFinite(parsedCode) ? parsedCode : undefined;
          if (activeBlock) {
            activeBlock.outputEnd = trackMarker(0);
            activeBlock.exitCode = exitCode;
            lastBlockRef.current = activeBlock;
            if (typeof exitCode === "number" && exitCode !== 0) {
              failedBlockRef.current = activeBlock;
              failedNoticeSeq += 1;
              setFailedNotice({
                id: failedNoticeSeq,
                command: activeBlock.command,
                exitCode,
              });
            }
            activeBlock = null;
          }
          break;
        }
      }
      return true;
    });
    const selectionDisposable = term.onSelectionChange(() => {
      if (readOnly) return;
      const text = normalizeTerminalSnippetText(term.getSelection());
      setSelectionLines(text ? countLines(text) : 0);
    });
    const useV3 = host.capabilities.terminalV3;
    const clientType = host.isRemote ? "web" : "desktop";
    let socket: WebSocket | undefined;
    let timer: number | undefined;
    let initialCommandTimer: number | undefined;
    let sawOutput = false;
    let disposed = false;
    let writable = false;
    let finished = false;
    let applyingSize = false;
    let activeMode: "control" | "observe" = readOnly ? "observe" : "control";
    let reconnectSince: number | undefined;
    let lastSeq = 0;
    let generation: string | undefined;
    let requestedSize = { cols: term.cols, rows: term.rows };
    const result = (value: TerminalResult) => {
      setStatus(value);
      notifyResult.current?.(value);
    };
    const send = (message: object) => {
      if (socket?.readyState === WebSocket.OPEN)
        socket.send(JSON.stringify(message));
    };
    const applyMode = (
      nextMode: "control" | "observe",
      nextCount?: number,
    ) => {
      activeMode = nextMode;
      setViewerMode(nextMode);
      if (typeof nextCount === "number" && nextCount > 0) {
        setViewerCount(nextCount);
      }
      term.options.disableStdin =
        readOnly || !writable || nextMode !== "control";
    };
    sendControlRef.current = (next) => {
      if (readOnly || !writable || finished) return;
      if (next === "control") {
        send({ type: "control", ...requestedSize });
      } else {
        send({ type: "observe" });
      }
      if (!useV3) {
        applyMode(next);
        if (next === "control") send({ type: "resize", ...requestedSize });
      }
    };
    term.attachCustomKeyEventHandler((event) => {
      if (event.type !== "keydown" || readOnly) return true;
      const mod = isMac
        ? event.metaKey && !event.ctrlKey
        : event.ctrlKey && !event.metaKey;
      const isL =
        event.key.toLowerCase() === "l" || event.code === "KeyL";
      if (mod && event.shiftKey && !event.altKey && isL) {
        event.preventDefault();
        if (term.hasSelection() && term.getSelection().trim()) {
          sendSelection(false);
        } else {
          sendRecent(false);
        }
        return false;
      }
      // On Hub Web, typing while focused in observe mode seamlessly claims control.
      if (
        host.isRemote &&
        writable &&
        activeMode === "observe" &&
        !event.metaKey &&
        !event.ctrlKey &&
        !event.altKey &&
        (event.key.length === 1 ||
          event.key === "Enter" ||
          event.key === "Backspace")
      ) {
        sendControlRef.current?.("control");
      }
      return true;
    });
    const input = (data: Uint8Array) => {
      if (
        readOnly ||
        !writable ||
        activeMode !== "control" ||
        socket?.readyState !== WebSocket.OPEN
      )
        return;
      if (socket.bufferedAmount + data.byteLength > 1 << 20) {
        socket.close();
        return;
      }
      for (let offset = 0; offset < data.byteLength; offset += 16 << 10) {
        socket.send(data.slice(offset, offset + (16 << 10)));
      }
    };
    const encoder = new TextEncoder();
    const flushInitialCommand = () => {
      if (initialCommandTimer !== undefined) {
        window.clearTimeout(initialCommandTimer);
        initialCommandTimer = undefined;
      }
      const pending = initialCommandRef.current;
      if (
        !pending ||
        disposed ||
        finished ||
        readOnly ||
        !writable ||
        activeMode !== "control"
      )
        return;
      consumedInitialCommandRef.current = true;
      initialCommandRef.current = undefined;
      consumeInitialCommandRef.current?.();
      if (useV3) {
        send({ type: "init", command: pending });
      } else {
        input(encoder.encode(pending + "\r"));
      }
    };
    const scheduleInitialCommand = (delayMs: number) => {
      window.clearTimeout(initialCommandTimer);
      initialCommandTimer = window.setTimeout(flushInitialCommand, delayMs);
    };
    term.onData((data) => input(encoder.encode(data)));
    term.onBinary((data) =>
      input(Uint8Array.from(data, (char) => char.charCodeAt(0))),
    );
    function applySize(cols: number, rows: number) {
      applyingSize = true;
      term.resize(cols, rows);
      applyingSize = false;
    }
    let lastSentCols = 0;
    let lastSentRows = 0;
    let resizeFrame = 0;
    let cancelOutputFlush = () => {};
    const resize = (immediate = false) => {
      if (applyingSize || !element.clientWidth || !element.clientHeight) return;
      const run = () => {
        resizeFrame = 0;
        if (disposed || applyingSize || !element.clientWidth || !element.clientHeight)
          return;
        const size = fit.proposeDimensions();
        if (!size) return;
        const cols = Math.max(2, Math.min(size.cols, 500));
        const rows = Math.max(1, Math.min(size.rows, 300));
        if (cols === requestedSize.cols && rows === requestedSize.rows && cols === lastSentCols && rows === lastSentRows) {
          return;
        }
        requestedSize = { cols, rows };
        if (writable && activeMode === "control" && (cols !== lastSentCols || rows !== lastSentRows)) {
          lastSentCols = cols;
          lastSentRows = rows;
          send({ type: "resize", cols, rows });
        }
      };
      if (immediate) {
        if (resizeFrame) {
          cancelAnimationFrame(resizeFrame);
          resizeFrame = 0;
        }
        run();
        return;
      }
      if (!resizeFrame) {
        resizeFrame = requestAnimationFrame(run);
      }
    };
    const observer = new ResizeObserver(() => resize(false));
    observer.observe(element);
    const themeObserver = readOnly
      ? new MutationObserver(() => {
          term.options.theme = theme();
        })
      : undefined;
    themeObserver?.observe(document.documentElement, {
      attributeFilter: ["class"],
    });

    function connect() {
      if (disposed) return;
      lastSentCols = 0;
      lastSentRows = 0;
      resize(true);
      const url = new URL(host.apiUrl(path), location.href);
      url.protocol = location.protocol === "https:" ? "wss:" : "ws:";
      url.searchParams.set("terminalId", terminalId);
      if (!readOnly) url.searchParams.set("start", "1");
      url.searchParams.set("cols", String(requestedSize.cols));
      url.searchParams.set("rows", String(requestedSize.rows));
      url.searchParams.set("clientId", clientIdRef.current);
      url.searchParams.set("clientType", clientType);
      if (useV3) url.searchParams.set("proto", "3");
      if (readOnly) url.searchParams.set("mode", "observe");
      if (lastSeq > 0 && generation) {
        url.searchParams.set("afterSeq", String(lastSeq));
        url.searchParams.set("generation", generation);
      }
      const connection = createApiWebSocket(url);
      socket = connection;
      connection.binaryType = "arraybuffer";
      const active = () => !disposed && socket === connection;
      let receivingSnapshot = false;
      // Batch rapid binary PTY output frames per animation frame while preserving
      // exact ordering against control JSON frames and per-frame ack credits.
      let queuedChunks: Uint8Array[] = [];
      let queuedBytes = 0;
      let queuedFrames = 0;
      let queuedFirstOutput = false;
      let outputFlushFrame = 0;
      const clearQueuedOutput = () => {
        if (outputFlushFrame) {
          cancelAnimationFrame(outputFlushFrame);
          outputFlushFrame = 0;
        }
        queuedChunks = [];
        queuedBytes = 0;
        queuedFrames = 0;
        queuedFirstOutput = false;
      };
      cancelOutputFlush = clearQueuedOutput;
      const flushQueuedOutput = () => {
        if (outputFlushFrame) {
          cancelAnimationFrame(outputFlushFrame);
          outputFlushFrame = 0;
        }
        if (!active()) {
          clearQueuedOutput();
          return;
        }
        if (queuedChunks.length === 0) return;
        const chunks = queuedChunks;
        const frameCount = queuedFrames;
        const isFirst = queuedFirstOutput;
        let payload: Uint8Array;
        if (chunks.length === 1) {
          payload = chunks[0];
        } else {
          payload = new Uint8Array(queuedBytes);
          let offset = 0;
          for (const chunk of chunks) {
            payload.set(chunk, offset);
            offset += chunk.byteLength;
          }
        }
        queuedChunks = [];
        queuedBytes = 0;
        queuedFrames = 0;
        queuedFirstOutput = false;
        term.write(payload, () => {
          if (!active()) return;
          for (let i = 0; i < frameCount; i++) {
            send({ type: "ack" });
          }
          if (
            isFirst &&
            !useV3 &&
            writable &&
            activeMode === "control" &&
            initialCommandRef.current
          ) {
            scheduleInitialCommand(50);
          }
        });
      };
      // Control frames must run in the same xterm queue as output bytes.
      const afterOutput = (action: () => void) => {
        flushQueuedOutput();
        term.write(new Uint8Array(), () => {
          if (active()) action();
        });
      };
      connection.onmessage = ({ data }: MessageEvent<string | ArrayBuffer>) => {
        if (!active()) return;
        if (data instanceof ArrayBuffer) {
          lastSeq += 1;
          const chunk = new Uint8Array(data);
          if (!sawOutput && chunk.byteLength > 0) {
            sawOutput = true;
            queuedFirstOutput = true;
          }
          queuedChunks.push(chunk);
          queuedBytes += chunk.byteLength;
          queuedFrames += 1;
          if (queuedBytes >= 65536 || queuedFrames >= 16) {
            flushQueuedOutput();
          } else if (!outputFlushFrame) {
            outputFlushFrame = requestAnimationFrame(flushQueuedOutput);
          }
          return;
        }
        flushQueuedOutput();
        const message = JSON.parse(data) as
          | {
              type: "replay";
              cols: number;
              rows: number;
              trimmed: boolean;
              incremental?: boolean;
              resync?: boolean;
              seq?: number;
              generation?: string;
              mode?: "control" | "observe";
              viewerCount?: number;
            }
          | { type: "size"; cols: number; rows: number; seq?: number }
          | {
              type: "ready";
              seq?: number;
              generation?: string;
              mode?: "control" | "observe";
              viewerCount?: number;
            }
          | {
              type: "state";
              mode?: "control" | "observe";
              viewerCount?: number;
            }
          | { type: "ended" }
          | { type: "busy" }
          | { type: "exit"; code: number }
          | { type: "error"; message: string };
        switch (message.type) {
          case "replay":
            // Suppress stdin/VT query replies during both initial replay and
            // mid-session resync until the matching ready frame arrives.
            writable = false;
            term.options.disableStdin = true;
            setTrimmed(message.trimmed);
            if (typeof message.seq === "number") lastSeq = message.seq;
            if (message.generation) generation = message.generation;
            if (message.mode || typeof message.viewerCount === "number") {
              applyMode(
                readOnly
                  ? "observe"
                  : message.mode === "observe"
                    ? "observe"
                    : "control",
                message.viewerCount,
              );
            }
            if (!startedRef.current) {
              startedRef.current = true;
              notifyStarted.current?.();
            }
            receivingSnapshot = !message.incremental || !!message.resync;
            if (!receivingSnapshot) {
              // Incremental resume keeps existing screen and scrollback intact.
              afterOutput(() => applySize(message.cols, message.rows));
            } else {
              // Cancel an incomplete control string on the old socket, then
              // reset in-band so xterm also clears its escape parser.
              term.write("\x18\x1bc", () => {
                if (active()) applySize(message.cols, message.rows);
              });
            }
            break;
          case "size":
            if (typeof message.seq === "number") lastSeq = message.seq;
            afterOutput(() => applySize(message.cols, message.rows));
            break;
          case "ready": {
            receivingSnapshot = false;
            if (typeof message.seq === "number") lastSeq = message.seq;
            if (message.generation) generation = message.generation;
            const nextMode: "control" | "observe" = readOnly
              ? "observe"
              : message.mode === "observe"
                ? "observe"
                : "control";
            const nextCount = message.viewerCount;
            afterOutput(() => {
              if (connection.readyState !== WebSocket.OPEN || finished) return;
              writable = true;
              reconnectSince = undefined;
              applyMode(nextMode, nextCount);
              if (nextMode === "control") {
                send({ type: "resize", ...requestedSize });
              }
              setStatus({ type: "ready" });
              if (initialCommandRef.current && nextMode === "control") {
                if (useV3) {
                  flushInitialCommand();
                } else {
                  scheduleInitialCommand(sawOutput ? 50 : 1200);
                }
              }
            });
            break;
          }
          case "state": {
            const prevMode = activeMode;
            const nextMode: "control" | "observe" = readOnly
              ? "observe"
              : message.mode === "observe"
                ? "observe"
                : "control";
            applyMode(nextMode, message.viewerCount);
            if (
              writable &&
              nextMode === "control" &&
              prevMode !== "control"
            ) {
              send({ type: "resize", ...requestedSize });
            }
            break;
          }
          case "busy":
            break; // The previous connection is still being released.
          case "exit":
          case "ended":
          case "error":
            finished = true;
            writable = false;
            term.options.disableStdin = true;
            afterOutput(() =>
              result(
                message.type === "exit"
                  ? { type: "exited", code: message.code }
                  : message,
              ),
            );
            break;
          default:
            break;
        }
      };
      connection.onclose = (event) => {
        // lastSeq already includes these bytes. Keep them in xterm's ordered
        // write queue before reconnecting after that sequence.
        flushQueuedOutput();
        if (!active() || finished) return;
        // A full snapshot shares one sequence across all chunks. Until ready
        // confirms the entire screen, reconnect with a fresh snapshot.
        if (receivingSnapshot) lastSeq = 0;
        writable = false;
        term.options.disableStdin = true;
        if (event.code === 1000 && event.reason === "terminal ended") {
          result({ type: "ended" });
          return;
        }
        reconnectSince ??= performance.now();
        if (performance.now() - reconnectSince >= 20_000) {
          result({ type: "disconnected" });
          return;
        }
        setStatus({ type: "reconnecting" });
        timer = window.setTimeout(connect, 500);
      };
    }
    setStatus({ type: startedRef.current ? "reconnecting" : "connecting" });
    // The StrictMode mount probe ends before this frame can start a shell.
    const frame = requestAnimationFrame(connect);
    return () => {
      disposed = true;
      cancelAnimationFrame(frame);
      window.clearTimeout(timer);
      window.clearTimeout(initialCommandTimer);
      if (resizeFrame) cancelAnimationFrame(resizeFrame);
      cancelOutputFlush();
      observer.disconnect();
      themeObserver?.disconnect();
      oscDisposable.dispose();
      selectionDisposable.dispose();
      for (const marker of markers) marker.dispose();
      lastBlockRef.current = null;
      failedBlockRef.current = null;
      setSelectionLines(0);
      setFailedNotice(null);
      sendControlRef.current = null;
      socket?.close();
      term.dispose();
      element.removeAttribute("title");
      terminal.current = null;
    };
  }, [
    host,
    path,
    terminalId,
    attempt,
    readOnly,
    localPreviewEnabled,
    openLocalPreview,
    localPreviewHint,
  ]);

  useEffect(() => {
    terminal.current?.textarea?.setAttribute(
      "aria-label",
      t(readOnly ? "worktrees.setupOutput" : "terminal.input"),
    );
  }, [t, attempt, readOnly]);

  useEffect(() => {
    if (terminal.current) {
      terminal.current.options.cursorBlink =
        selected && !readOnly && viewerMode === "control";
    }
  }, [selected, readOnly, viewerMode, attempt]);

  useEffect(() => {
    const frame = requestAnimationFrame(() => {
      if (terminal.current) terminal.current.options.theme = theme();
    });
    return () => cancelAnimationFrame(frame);
  }, [dark, attempt]);

  async function restart() {
    if (!onRestart || restarting || closing) return;
    if (status.type === "disconnected") {
      setAttempt((value) => value + 1);
      requestAnimationFrame(() => terminal.current?.focus());
      return;
    }
    setRestarting(true);
    try {
      await onRestart();
    } catch (error) {
      toast.error(String(error));
    } finally {
      setRestarting(false);
    }
  }

  async function copySelection() {
    const text = terminal.current?.getSelection() ?? "";
    if (!text) return;
    try {
      if (isDesktopApp()) {
        await Dialogs.writeClipboard(text, "");
      } else {
        await navigator.clipboard.writeText(text);
      }
      toast.success(t("chat.copied"));
    } catch {
      toast.error(t("chat.copyFailed"));
    }
  }

  function handleContextMenu(event: ReactMouseEvent<HTMLDivElement>) {
    if (readOnly || !canSendToChat) return;
    event.preventDefault();
    event.stopPropagation();
    onSelect?.();
    setContextPoint({ x: event.clientX, y: event.clientY });
  }

  const shortcutLabel = isMac ? "⌘⇧L" : "Ctrl+Shift+L";
  const hasSelection = selectionLines > 0;
  const contextActions: (MenuAction | null)[] = [
    ...(hasSelection
      ? [
          {
            id: "copy",
            label: t("chat.copy"),
            icon: Copy,
            run: copySelection,
          },
          null,
          {
            id: "send-selection",
            label: `${t("terminal.quoteSelection")} (${shortcutLabel})`,
            icon: MessageSquarePlus,
            restoreFocus: false,
            run: () => sendSelection(false),
          },
          {
            id: "fix-selection",
            label: t("terminal.fixWithAgent"),
            icon: Wrench,
            restoreFocus: false,
            run: () => sendSelection(true),
          },
          null,
        ]
      : []),
    {
      id: "send-recent",
      label: hasSelection
        ? t("terminal.sendRecentOutput")
        : `${t("terminal.sendRecentOutput")} (${shortcutLabel})`,
      icon: MessageSquarePlus,
      restoreFocus: false,
      run: () => sendRecent(false),
    },
  ];

  return (
    <div
      className="terminal-pane"
      data-selected={selected}
      style={style}
      onPointerDown={onSelect}
      onFocus={onSelect}
      onContextMenu={handleContextMenu}
    >
      <div className="terminal-surface" ref={container} />
      {!readOnly &&
        status.type === "ready" &&
        (viewerMode === "observe" || viewerCount > 1) && (
          <div
            className="terminal-control-bar"
            role="status"
            onMouseDown={(event) => event.preventDefault()}
          >
            <span className="terminal-bar-meta tabular-nums">
              {viewerMode === "observe"
                ? viewerCount > 1
                  ? `${t("terminal.observing")} · ${t("terminal.viewersCount", { count: viewerCount })}`
                  : t("terminal.observing")
                : t("terminal.viewersCount", { count: viewerCount })}
            </span>
            <Button
              type="button"
              variant="ghost"
              size="xs"
              onClick={() =>
                sendControlRef.current?.(
                  viewerMode === "observe" ? "control" : "observe",
                )
              }
            >
              {t(
                viewerMode === "observe"
                  ? "terminal.takeControl"
                  : "terminal.switchToObserve",
              )}
            </Button>
          </div>
        )}
      {canSendToChat && hasSelection && (
        <div
          className="terminal-selection-bar"
          role="toolbar"
          aria-label={t("terminal.selectionActions")}
          onMouseDown={(event) => event.preventDefault()}
        >
          <span className="terminal-bar-meta tabular-nums">
            {t("terminal.linesCount", { count: selectionLines })}
          </span>
          <Button
            type="button"
            variant="ghost"
            size="xs"
            title={`${t("terminal.quoteSelection")} (${shortcutLabel})`}
            onClick={() => sendSelection(false)}
          >
            <MessageSquarePlus aria-hidden="true" />
            {t("terminal.quoteSelection")}
          </Button>
          <Button
            type="button"
            variant="ghost"
            size="xs"
            onClick={() => sendSelection(true)}
          >
            <Wrench aria-hidden="true" />
            {t("terminal.fixWithAgent")}
          </Button>
          <Button
            type="button"
            variant="ghost"
            size="icon-xs"
            aria-label={t("chat.copy")}
            title={t("chat.copy")}
            onClick={() => void copySelection()}
          >
            <Copy aria-hidden="true" />
          </Button>
        </div>
      )}
      {canSendToChat && !hasSelection && failedNotice && status.type === "ready" && (
        <div
          className="terminal-failed-bar"
          role="status"
          onMouseDown={(event) => event.preventDefault()}
        >
          <span className="terminal-failed-dot" aria-hidden="true" />
          <span className="terminal-bar-meta font-mono tabular-nums">
            {t("terminal.commandFailed", { code: failedNotice.exitCode })}
          </span>
          <Button
            type="button"
            variant="ghost"
            size="xs"
            onClick={() => sendFailedBlock(true)}
          >
            <Wrench aria-hidden="true" />
            {t("terminal.fixWithAgent")}
          </Button>
          <Button
            type="button"
            variant="ghost"
            size="icon-xs"
            aria-label={t("common.close")}
            title={t("common.close")}
            onClick={() => setFailedNotice(null)}
          >
            <X aria-hidden="true" />
          </Button>
        </div>
      )}
      {contextPoint && (
        <ActionContextMenu
          actions={contextActions}
          point={contextPoint}
          label={t("terminal.actions")}
          onClose={(restore) => {
            setContextPoint(null);
            if (restore) requestAnimationFrame(() => terminal.current?.focus());
          }}
        />
      )}
      {trimmed && status.type === "ready" && (
        <span className="terminal-status" role="status">
          {t("terminal.historyTrimmed")}
        </span>
      )}
      {!readOnly && status.type !== "ready" && (
        <div className="terminal-status">
          <span role={status.type === "error" ? "alert" : "status"}>
            {status.type === "exited"
              ? t("terminal.exited", { code: status.code })
              : status.type === "error"
                ? status.message
                : t(`terminal.${status.type}`)}
          </span>
          {onRestart &&
            status.type !== "connecting" &&
            status.type !== "reconnecting" && (
              <Button
                type="button"
                variant="ghost"
                size="xs"
                disabled={restarting || closing}
                onClick={restart}
              >
                <RotateCcw aria-hidden="true" />
                {t(
                  status.type === "disconnected"
                    ? "terminal.reconnect"
                    : "terminal.restart",
                )}
              </Button>
            )}
        </div>
      )}
    </div>
  );
}
