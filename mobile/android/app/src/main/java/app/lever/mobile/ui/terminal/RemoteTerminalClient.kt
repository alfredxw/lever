package app.lever.mobile.ui.terminal

import android.util.Base64
import app.lever.mobile.core.LeverBridge
import app.lever.mobile.i18n.L
import app.lever.mobile.model.LeverJson
import app.lever.mobile.model.MessageReference
import app.lever.mobile.model.TerminalSnippet
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import kotlinx.serialization.Serializable
import kotlinx.serialization.encodeToString
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.Response
import okhttp3.WebSocket
import okhttp3.WebSocketListener
import okio.ByteString
import okio.ByteString.Companion.toByteString
import java.net.URI
import java.net.URLEncoder
import java.nio.charset.StandardCharsets
import java.util.UUID
import java.util.concurrent.TimeUnit

@Serializable
data class RemoteTerminalSummary(
    val id: String,
    val agentId: String,
    val sessionId: String? = null,
    val cwd: String = "",
    val cols: Int = 80,
    val rows: Int = 24,
    val status: String = "running",
    val exitCode: Int? = null,
    val lastCommand: String? = null,
    val lastExitCode: Int? = null,
    val viewerCount: Int = 0,
    val createdAt: String = "",
    val updatedAt: String = "",
)

@Serializable
data class RemoteTerminalSnapshot(
    val terminalId: String = "",
    val cwd: String? = null,
    val status: String = "running",
    val command: String? = null,
    val exitCode: Int? = null,
    val text: String = "",
    val lines: Int = 0,
    val truncated: Boolean? = null,
    val altScreen: Boolean? = null,
    val sensitiveHint: Boolean? = null,
)

enum class RemoteTerminalMode(val wireValue: String) {
    CONTROL("control"),
    OBSERVE("observe"),
}

sealed interface TerminalSurfaceCommand {
    data object Reset : TerminalSurfaceCommand
    data class WriteBase64(val data: String) : TerminalSurfaceCommand
    data class Resize(val cols: Int, val rows: Int) : TerminalSurfaceCommand
    data class ReadOnly(val readOnly: Boolean) : TerminalSurfaceCommand
}

/**
 * Remote PTY WebSocket client aligned with internal/terminal/socket.go and iOS RemoteTerminalClient.swift:
 * - Discovers and shares active workspace terminals via GET /agents/{id}/terminals
 * - Supports observe vs control mode (restoring desktop dimensions on release)
 * - Auto-reconnects with exponential backoff and incremental (afterSeq, generation) resume
 * - Delegates VT/ANSI/UTF-8/TrueColor/CJK rendering to the offline @xterm/xterm WebView surface
 * - Sends {"type":"ack"} only after xterm finishes writing each frame (end-to-end flow control)
 */
class RemoteTerminalClient {
    @Serializable
    private data class TerminalOpenRequest(
        val node: String,
        val agent: String,
        val sessionId: String,
        val terminalId: String,
        val cols: Int,
        val rows: Int,
        val start: Boolean,
        val mode: String,
        val clientId: String,
        val clientType: String = "mobile",
        val afterSeq: Long? = null,
        val generation: String? = null,
        val proto: Int = 3,
    )

    @Serializable
    private data class CloseTerminalRequest(
        val ids: List<String>,
    )

    @Serializable
    private data class ControlFrame(
        val type: String = "",
        val cols: Int? = null,
        val rows: Int? = null,
        val code: Int? = null,
        val seq: Long? = null,
        val incremental: Boolean? = null,
        val resync: Boolean? = null,
        val generation: String? = null,
        val mode: String? = null,
        val controllerType: String? = null,
        val viewerCount: Int? = null,
        val message: String? = null,
    )

    data class UiState(
        val status: String = L("正在连接…", "Connecting…"),
        val connected: Boolean = false,
        val finished: Boolean = false,
        val canRestartFresh: Boolean = false,
        val mode: RemoteTerminalMode = RemoteTerminalMode.CONTROL,
        val terminalId: String = "",
        val viewerCount: Int = 1,
        val terminals: List<RemoteTerminalSummary> = emptyList(),
    )

    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
    private val httpClient = OkHttpClient.Builder()
        .pingInterval(15, TimeUnit.SECONDS)
        .readTimeout(0, TimeUnit.MILLISECONDS)
        .build()

    private val clientId = UUID.randomUUID().toString()
    private var deviceId: String = ""
    private var agentId: String = ""
    private var sessionId: String? = null
    private var terminalId: String = UUID.randomUUID().toString()
    private var mode: RemoteTerminalMode = RemoteTerminalMode.CONTROL
    private var startedCurrent = false
    private var bootstrapped = false
    private var paused = false
    private var disposed = false
    private var lastSeq: Long = 0L
    private var generation: String? = null

    @Volatile
    private var ready = false
    @Volatile
    private var socket: WebSocket? = null
    private var loopbackHost: String? = null
    private var connectJob: Job? = null
    private var resizeJob: Job? = null
    private var cols = 80
    private var rows = 24
    private var lastSentSize: Pair<Int, Int>? = null

    private val surfaceLock = Any()
    private var surfaceSink: ((TerminalSurfaceCommand) -> Unit)? = null
    private val pendingCommands = ArrayDeque<TerminalSurfaceCommand>()

    private val _uiState = MutableStateFlow(UiState(terminalId = terminalId))
    val uiState: StateFlow<UiState> = _uiState.asStateFlow()

    fun attachSurface(initialCols: Int, initialRows: Int, sink: (TerminalSurfaceCommand) -> Unit) {
        if (initialCols in 2..500) cols = initialCols
        if (initialRows in 1..300) rows = initialRows
        val backlog: List<TerminalSurfaceCommand>
        synchronized(surfaceLock) {
            surfaceSink = sink
            backlog = pendingCommands.toList()
            pendingCommands.clear()
        }
        for (cmd in backlog) {
            sink(cmd)
        }
    }

    fun detachSurface() {
        synchronized(surfaceLock) {
            surfaceSink = null
        }
    }

    private fun emitSurface(cmd: TerminalSurfaceCommand) {
        val sink = synchronized(surfaceLock) {
            val active = surfaceSink
            if (active == null) {
                if (cmd is TerminalSurfaceCommand.Reset) pendingCommands.clear()
                pendingCommands.addLast(cmd)
                while (pendingCommands.size > 256) pendingCommands.removeFirst()
                null
            } else {
                active
            }
        }
        sink?.invoke(cmd)
    }

    fun start(deviceId: String, agentId: String, sessionId: String?) {
        this.deviceId = deviceId
        this.agentId = agentId
        this.sessionId = sessionId
        paused = false
        if (bootstrapped) {
            launchConnectLoop()
            return
        }
        connectJob?.cancel()
        connectJob = scope.launch {
            val list = refreshTerminalsInternal()
            bootstrapped = true
            val existing = list.lastOrNull { it.status == "running" }
            if (existing != null) {
                terminalId = existing.id
                mode = if (existing.viewerCount > 0) RemoteTerminalMode.OBSERVE else RemoteTerminalMode.CONTROL
                startedCurrent = true
                lastSeq = 0L
                generation = null
            } else {
                terminalId = UUID.randomUUID().toString()
                mode = RemoteTerminalMode.CONTROL
                startedCurrent = false
                lastSeq = 0L
                generation = null
            }
            _uiState.value = _uiState.value.copy(terminalId = terminalId, mode = mode)
            runConnectLoop()
        }
    }

    fun pause() {
        if (paused || disposed) return
        paused = true
        connectJob?.cancel()
        connectJob = null
        closeActiveSocket()
        _uiState.value = _uiState.value.copy(status = L("后台保活中", "Backgrounded"), connected = false)
    }

    fun resume() {
        if (!paused || disposed || deviceId.isEmpty() || agentId.isEmpty()) return
        paused = false
        if (_uiState.value.finished && _uiState.value.canRestartFresh) return
        launchConnectLoop()
    }

    fun selectTerminal(id: String, observe: Boolean) {
        terminalId = id
        mode = if (observe) RemoteTerminalMode.OBSERVE else RemoteTerminalMode.CONTROL
        startedCurrent = true
        lastSeq = 0L
        generation = null
        _uiState.value = _uiState.value.copy(
            terminalId = terminalId,
            mode = mode,
            finished = false,
            canRestartFresh = false,
            connected = false,
            status = L("正在连接…", "Connecting…"),
        )
        launchConnectLoop()
    }

    fun startNewTerminal() {
        terminalId = UUID.randomUUID().toString()
        mode = RemoteTerminalMode.CONTROL
        startedCurrent = false
        lastSeq = 0L
        generation = null
        emitSurface(TerminalSurfaceCommand.Reset)
        _uiState.value = _uiState.value.copy(
            terminalId = terminalId,
            mode = mode,
            finished = false,
            canRestartFresh = false,
            connected = false,
            status = L("正在连接…", "Connecting…"),
        )
        launchConnectLoop()
    }

    fun retryOrRestart() {
        if (_uiState.value.canRestartFresh) {
            startNewTerminal()
        } else {
            _uiState.value = _uiState.value.copy(finished = false, status = L("正在重连…", "Reconnecting…"))
            launchConnectLoop()
        }
    }

    fun refreshTerminals() {
        scope.launch { refreshTerminalsInternal() }
    }

    fun terminateCurrent(onDone: () -> Unit) {
        val targetId = terminalId
        connectJob?.cancel()
        connectJob = null
        closeActiveSocket()
        scope.launch {
            runCatching {
                val path = buildAgentTerminalPath("terminal")
                LeverBridge.requestVoidTyped("DELETE", path, CloseTerminalRequest(ids = listOf(targetId)))
            }
            refreshTerminalsInternal()
            withContext(Dispatchers.Main) { onDone() }
        }
    }

    fun setMode(next: RemoteTerminalMode) {
        if (mode == next) return
        mode = next
        emitSurface(TerminalSurfaceCommand.ReadOnly(next == RemoteTerminalMode.OBSERVE))
        _uiState.value = _uiState.value.copy(
            mode = next,
            status = if (_uiState.value.connected) {
                if (next == RemoteTerminalMode.OBSERVE) L("只看中", "Observing") else L("已连接", "Connected")
            } else {
                _uiState.value.status
            },
        )
        if (ready) {
            if (next == RemoteTerminalMode.CONTROL) {
                socket?.send("""{"type":"control","cols":$cols,"rows":$rows}""")
                lastSentSize = null
                sendResizeNow()
            } else {
                socket?.send("""{"type":"observe"}""")
            }
        }
    }

    fun ackFrame() {
        socket?.send("""{"type":"ack"}""")
    }

    fun sendInput(bytes: ByteArray) {
        if (!ready || mode != RemoteTerminalMode.CONTROL || bytes.isEmpty()) return
        socket?.send(bytes.toByteString())
    }

    fun sendText(text: String) {
        sendInput(text.toByteArray(StandardCharsets.UTF_8))
    }

    fun sendInputBase64(b64: String) {
        val bytes = runCatching { Base64.decode(b64, Base64.DEFAULT) }.getOrNull() ?: return
        sendInput(bytes)
    }

    fun onViewportResize(newCols: Int, newRows: Int) {
        if (newCols !in 2..500 || newRows !in 1..300) return
        if (cols == newCols && rows == newRows) return
        cols = newCols
        rows = newRows
        if (!ready || mode != RemoteTerminalMode.CONTROL) return
        resizeJob?.cancel()
        resizeJob = scope.launch {
            delay(100)
            sendResizeNow()
        }
    }

    private fun sendResizeNow() {
        if (!ready || mode != RemoteTerminalMode.CONTROL) return
        val target = cols to rows
        if (lastSentSize == target) return
        lastSentSize = target
        socket?.send("""{"type":"resize","cols":$cols,"rows":$rows}""")
    }

    private fun launchConnectLoop() {
        connectJob?.cancel()
        closeActiveSocket()
        connectJob = scope.launch { runConnectLoop() }
    }

    private suspend fun runConnectLoop() {
        var retryDelayMs = 500L
        var reconnectStartedAtMs: Long? = null

        while (scope.isActive && !paused && !disposed) {
            ready = false
            lastSentSize = null
            emitSurface(TerminalSurfaceCommand.ReadOnly(true))
            _uiState.value = _uiState.value.copy(
                connected = false,
                finished = false,
                canRestartFresh = false,
                terminalId = terminalId,
                mode = mode,
                status = if (reconnectStartedAtMs == null && !startedCurrent) L("正在连接…", "Connecting…") else L("正在重连…", "Reconnecting…"),
            )

            var terminalStop = false
            var transientError: String? = null
            var hostToClose: String? = null

            try {
                val req = TerminalOpenRequest(
                    node = deviceId,
                    agent = agentId,
                    sessionId = sessionId.orEmpty(),
                    terminalId = terminalId,
                    cols = cols,
                    rows = rows,
                    start = !startedCurrent,
                    mode = mode.wireValue,
                    clientId = clientId,
                    afterSeq = if (lastSeq > 0L) lastSeq else null,
                    generation = if (lastSeq > 0L) generation else null,
                )
                val wsUrl = LeverBridge.requestTyped<TerminalOpenRequest, String>("POST", "/native/terminal", req)
                val uri = URI(wsUrl)
                require(uri.scheme == "ws" && uri.host == "127.0.0.1" && uri.port > 0) { L("无效的终端回环地址", "Invalid terminal loopback address") }
                val host = "127.0.0.1:${uri.port}"
                hostToClose = host
                loopbackHost = host

                val endedSignal = CompletableDeferred<Pair<Boolean, String?>>()
                val wsReq = Request.Builder().url(wsUrl).build()
                val ws = httpClient.newWebSocket(
                    wsReq,
                    object : WebSocketListener() {
                        override fun onMessage(webSocket: WebSocket, bytes: ByteString) {
                            lastSeq += 1L
                            val b64 = Base64.encodeToString(bytes.toByteArray(), Base64.NO_WRAP)
                            emitSurface(TerminalSurfaceCommand.WriteBase64(b64))
                        }

                        override fun onMessage(webSocket: WebSocket, text: String) {
                            val ctrl = runCatching {
                                LeverJson.decodeFromString(ControlFrame.serializer(), text)
                            }.getOrNull() ?: return
                            when (ctrl.type) {
                                "replay" -> {
                                    ready = false
                                    emitSurface(TerminalSurfaceCommand.ReadOnly(true))
                                    startedCurrent = true
                                    ctrl.seq?.let { lastSeq = it }
                                    ctrl.generation?.let { generation = it }
                                    ctrl.viewerCount?.let { vc ->
                                        _uiState.value = _uiState.value.copy(viewerCount = vc)
                                    }
                                    val replayMode = when (ctrl.mode) {
                                        "observe" -> RemoteTerminalMode.OBSERVE
                                        "control" -> RemoteTerminalMode.CONTROL
                                        else -> mode
                                    }
                                    mode = replayMode
                                    if (ctrl.incremental != true || ctrl.resync == true) {
                                        emitSurface(TerminalSurfaceCommand.Reset)
                                    }
                                    if (ctrl.cols != null && ctrl.rows != null) {
                                        lastSentSize = ctrl.cols to ctrl.rows
                                        emitSurface(TerminalSurfaceCommand.Resize(ctrl.cols, ctrl.rows))
                                    }
                                }
                                "state" -> {
                                    val prevMode = mode
                                    val resolvedMode = when (ctrl.mode) {
                                        "observe" -> RemoteTerminalMode.OBSERVE
                                        "control" -> RemoteTerminalMode.CONTROL
                                        else -> mode
                                    }
                                    mode = resolvedMode
                                    if (ready) {
                                        emitSurface(TerminalSurfaceCommand.ReadOnly(resolvedMode == RemoteTerminalMode.OBSERVE))
                                    }
                                    _uiState.value = _uiState.value.copy(
                                        mode = resolvedMode,
                                        viewerCount = ctrl.viewerCount ?: _uiState.value.viewerCount,
                                        status = if (_uiState.value.connected) {
                                            if (resolvedMode == RemoteTerminalMode.OBSERVE) L("只看中", "Observing") else L("已连接", "Connected")
                                        } else {
                                            _uiState.value.status
                                        },
                                    )
                                    if (ready && resolvedMode == RemoteTerminalMode.CONTROL && prevMode != RemoteTerminalMode.CONTROL) {
                                        lastSentSize = null
                                        sendResizeNow()
                                    }
                                }
                                "size" -> {
                                    ctrl.seq?.let { lastSeq = it }
                                    if (ctrl.cols != null && ctrl.rows != null) {
                                        lastSentSize = ctrl.cols to ctrl.rows
                                        emitSurface(TerminalSurfaceCommand.Resize(ctrl.cols, ctrl.rows))
                                    }
                                }
                                "ready" -> {
                                    ready = true
                                    retryDelayMs = 500L
                                    reconnectStartedAtMs = null
                                    ctrl.seq?.let { lastSeq = it }
                                    ctrl.generation?.let { generation = it }
                                    val resolvedMode = when (ctrl.mode) {
                                        "observe" -> RemoteTerminalMode.OBSERVE
                                        "control" -> RemoteTerminalMode.CONTROL
                                        else -> mode
                                    }
                                    mode = resolvedMode
                                    emitSurface(TerminalSurfaceCommand.ReadOnly(resolvedMode == RemoteTerminalMode.OBSERVE))
                                    _uiState.value = _uiState.value.copy(
                                        status = if (resolvedMode == RemoteTerminalMode.OBSERVE) L("只看中", "Observing") else L("已连接", "Connected"),
                                        connected = true,
                                        mode = resolvedMode,
                                        viewerCount = ctrl.viewerCount ?: _uiState.value.viewerCount,
                                    )
                                    if (resolvedMode == RemoteTerminalMode.CONTROL) {
                                        sendResizeNow()
                                    }
                                    scope.launch { refreshTerminalsInternal() }
                                }
                                "exit" -> {
                                    ready = false
                                    emitSurface(TerminalSurfaceCommand.ReadOnly(true))
                                    _uiState.value = _uiState.value.copy(
                                        status = L("终端已退出（${ctrl.code ?: 0}）", "Terminal exited (${ctrl.code ?: 0})"),
                                        connected = false,
                                        finished = true,
                                        canRestartFresh = true,
                                    )
                                    endedSignal.complete(true to null)
                                }
                                "ended", "error" -> {
                                    ready = false
                                    emitSurface(TerminalSurfaceCommand.ReadOnly(true))
                                    _uiState.value = _uiState.value.copy(
                                        status = ctrl.message ?: L("终端已关闭", "Terminal closed"),
                                        connected = false,
                                        finished = true,
                                        canRestartFresh = true,
                                    )
                                    endedSignal.complete(true to null)
                                }
                                "busy" -> {
                                    ready = false
                                    endedSignal.complete(false to null)
                                }
                            }
                        }

                        override fun onFailure(webSocket: WebSocket, t: Throwable, response: Response?) {
                            ready = false
                            endedSignal.complete(false to (t.message ?: L("连接中断", "Connection interrupted")))
                        }

                        override fun onClosed(webSocket: WebSocket, code: Int, reason: String) {
                            ready = false
                            val explicitEnd = code == 1000 && reason == "terminal ended"
                            if (explicitEnd) {
                                _uiState.value = _uiState.value.copy(
                                    status = L("终端已关闭", "Terminal closed"),
                                    connected = false,
                                    finished = true,
                                    canRestartFresh = true,
                                )
                            }
                            endedSignal.complete(explicitEnd to null)
                        }
                    },
                )
                socket = ws

                val (stopped, errMsg) = try {
                    endedSignal.await()
                } finally {
                    ws.close(1000, "closed")
                    if (socket === ws) socket = null
                }
                terminalStop = stopped
                transientError = errMsg
            } catch (ce: CancellationException) {
                closeLoopbackHost(hostToClose)
                throw ce
            } catch (t: Throwable) {
                transientError = t.message ?: L("连接失败", "Connection failed")
            } finally {
                closeLoopbackHost(hostToClose)
            }

            if (terminalStop || paused || disposed) return

            val now = System.currentTimeMillis()
            val startedAt = reconnectStartedAtMs ?: now
            reconnectStartedAtMs = startedAt
            if (now - startedAt >= 30_000L) {
                _uiState.value = _uiState.value.copy(
                    status = transientError ?: L("连接已断开", "Disconnected"),
                    connected = false,
                    finished = true,
                    canRestartFresh = false,
                )
                return
            }

            _uiState.value = _uiState.value.copy(status = L("正在重连…", "Reconnecting…"), connected = false)
            delay(retryDelayMs)
            retryDelayMs = (retryDelayMs * 2).coerceAtMost(5_000L)
        }
    }

    private suspend fun refreshTerminalsInternal(): List<RemoteTerminalSummary> {
        if (deviceId.isEmpty() || agentId.isEmpty()) return emptyList()
        val path = buildAgentTerminalPath("terminals")
        val list = runCatching {
            LeverBridge.request<List<RemoteTerminalSummary>>("GET", path)
        }.getOrElse { emptyList() }
        _uiState.value = _uiState.value.copy(terminals = list)
        return list
    }

    suspend fun fetchSnapshot(lines: Int = 80): Result<RemoteTerminalSnapshot> = withContext(Dispatchers.IO) {
        if (deviceId.isEmpty() || agentId.isEmpty() || terminalId.isEmpty()) {
            return@withContext Result.failure(IllegalStateException(L("终端未连接", "Terminal is not connected")))
        }
        val encodedId = URLEncoder.encode(terminalId, "UTF-8")
        val clamped = lines.coerceIn(1, 400)
        val params = mutableListOf("lines=$clamped")
        val sid = sessionId
        if (!sid.isNullOrEmpty()) {
            params.add("sessionId=${URLEncoder.encode(sid, "UTF-8")}")
        }
        val path = "/api/nodes/$deviceId/agents/$agentId/terminals/$encodedId/snapshot?${params.joinToString("&")}"
        runCatching {
            LeverBridge.request<RemoteTerminalSnapshot>("GET", path)
        }
    }

    fun buildTerminalReference(snapshot: RemoteTerminalSnapshot): MessageReference? {
        val cleaned = normalizeSnippetText(snapshot.text)
        if (cleaned.isEmpty()) return null
        val (clipped, wasClipped) = clipTailUtf8(cleaned, 16 * 1024)
        val lines = clipped.split('\n').size
        val cmd = snapshot.command?.trim()?.takeIf { it.isNotEmpty() }
        val exitCode = snapshot.exitCode
        val label = when {
            cmd != null -> {
                val shortCmd = if (cmd.length > 30) cmd.take(29) + "…" else cmd
                if (exitCode != null && exitCode != 0) "$shortCmd · exit $exitCode"
                else "$shortCmd · ${L("$lines 行", "$lines lines")}"
            }
            else -> {
                val dir = snapshot.cwd?.trimEnd('/', '\\')?.substringAfterLast('/')?.substringAfterLast('\\')?.takeIf { it.isNotEmpty() }
                val head = dir ?: L("终端", "Terminal")
                if (exitCode != null && exitCode != 0) "$head · exit $exitCode"
                else "$head · ${L("$lines 行", "$lines lines")}"
            }
        }
        val snippet = TerminalSnippet(
            terminalId = snapshot.terminalId.ifEmpty { terminalId },
            cwd = snapshot.cwd?.takeIf { it.isNotEmpty() },
            command = cmd,
            exitCode = exitCode,
            text = clipped,
            lines = lines,
            truncated = if (snapshot.truncated == true || wasClipped) true else null,
            sensitiveHint = if (snapshot.sensitiveHint == true) true else null,
        )
        return MessageReference(
            kind = "terminalOutput",
            name = label,
            path = "",
            description = snapshot.cwd,
            terminal = snippet,
        )
    }

    private fun normalizeSnippetText(raw: String): String {
        val unified = raw.replace("\r\n", "\n").replace('\r', '\n')
        val lines = unified.split('\n').map { it.trimEnd(' ', '\t') }.toMutableList()
        while (lines.isNotEmpty() && lines.first().isEmpty()) lines.removeAt(0)
        while (lines.isNotEmpty() && lines.last().isEmpty()) lines.removeAt(lines.lastIndex)
        return lines.joinToString("\n")
    }

    private fun clipTailUtf8(text: String, maxBytes: Int): Pair<String, Boolean> {
        val bytes = text.toByteArray(StandardCharsets.UTF_8)
        if (bytes.size <= maxBytes) return text to false
        var start = bytes.size - maxBytes
        while (start < bytes.size && (bytes[start].toInt() and 0xC0) == 0x80) {
            start += 1
        }
        return String(bytes, start, bytes.size - start, StandardCharsets.UTF_8) to true
    }

    private fun buildAgentTerminalPath(leaf: String): String {
        val base = "/api/nodes/$deviceId/agents/$agentId/$leaf"
        val sid = sessionId
        if (sid.isNullOrEmpty()) return base
        val encoded = URLEncoder.encode(sid, "UTF-8")
        return "$base?sessionId=$encoded"
    }

    private fun closeActiveSocket() {
        ready = false
        resizeJob?.cancel()
        resizeJob = null
        val ws = socket
        socket = null
        ws?.close(1000, "closed")
        val host = loopbackHost
        loopbackHost = null
        if (host != null) {
            scope.launch { closeLoopbackHost(host) }
        }
    }

    private suspend fun closeLoopbackHost(host: String?) {
        if (host.isNullOrEmpty()) return
        if (loopbackHost == host) loopbackHost = null
        runCatching {
            val body = LeverJson.encodeToString(buildJsonObject { put("host", host) })
            LeverBridge.requestVoid("POST", "/native/terminal/close", body)
        }
    }

    fun dispose() {
        if (disposed) return
        disposed = true
        detachSurface()
        connectJob?.cancel()
        connectJob = null
        val ws = socket
        socket = null
        ws?.close(1000, "closed")
        val host = loopbackHost
        loopbackHost = null
        if (host != null) {
            CoroutineScope(Dispatchers.IO).launch {
                runCatching {
                    val body = LeverJson.encodeToString(buildJsonObject { put("host", host) })
                    LeverBridge.requestVoid("POST", "/native/terminal/close", body)
                }
            }
        }
        scope.cancel()
    }
}
