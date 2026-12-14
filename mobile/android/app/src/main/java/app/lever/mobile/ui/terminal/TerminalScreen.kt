package app.lever.mobile.ui.terminal

import android.annotation.SuppressLint
import android.util.Base64
import android.webkit.JavascriptInterface
import android.webkit.WebResourceRequest
import android.webkit.WebResourceResponse
import android.webkit.WebSettings
import android.webkit.WebView
import android.webkit.WebViewClient
import androidx.activity.compose.BackHandler
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.*
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.Text
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalClipboardManager
import androidx.compose.ui.platform.LocalSoftwareKeyboardController
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.viewinterop.AndroidView
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.LifecycleEventObserver
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.webkit.WebViewAssetLoader
import app.lever.mobile.i18n.L
import app.lever.mobile.model.LeverJson
import app.lever.mobile.model.MessageReference
import app.lever.mobile.theme.LeverHaptics
import app.lever.mobile.theme.LeverTheme
import app.lever.mobile.theme.MonoCodeFamily
import app.lever.mobile.theme.iosPressClickable
import kotlinx.coroutines.launch
import kotlinx.serialization.encodeToString

/**
 * Fullscreen remote PTY terminal backed by the offline @xterm/xterm WebView
 * bundle (`assets/Terminal/mobile-terminal.html`) for complete VT100/ANSI,
 * 256/TrueColor, UTF-8 streaming, CJK wide-character, and interactive TUI support.
 */
@SuppressLint("SetJavaScriptEnabled")
@Composable
fun TerminalScreen(
    deviceId: String,
    deviceName: String,
    agentId: String,
    sessionId: String?,
    onSendToChat: ((MessageReference) -> Unit)? = null,
    onClose: () -> Unit,
) {
    val colors = LeverTheme.colors
    val view = LocalView.current
    val lifecycleOwner = LocalLifecycleOwner.current
    val clipboard = LocalClipboardManager.current
    val keyboard = LocalSoftwareKeyboardController.current
    val scope = rememberCoroutineScope()

    val client = remember { RemoteTerminalClient() }
    val state by client.uiState.collectAsState()

    var fontSizePx by remember { mutableFloatStateOf(13f) }
    var ctrlSticky by remember { mutableStateOf(false) }
    var menuExpanded by remember { mutableStateOf(false) }
    var capturingSnapshot by remember { mutableStateOf(false) }
    var snapshotNotice by remember { mutableStateOf<String?>(null) }
    var webViewRef by remember { mutableStateOf<WebView?>(null) }
    var surfaceReady by remember { mutableStateOf(false) }

    val ctrlStickyRef = rememberUpdatedState(ctrlSticky)

    BackHandler { onClose() }

    DisposableEffect(lifecycleOwner) {
        val observer = LifecycleEventObserver { _, event ->
            when (event) {
                Lifecycle.Event.ON_STOP -> client.pause()
                Lifecycle.Event.ON_START -> client.resume()
                else -> Unit
            }
        }
        lifecycleOwner.lifecycle.addObserver(observer)
        onDispose {
            lifecycleOwner.lifecycle.removeObserver(observer)
            client.dispose()
        }
    }

    LaunchedEffect(surfaceReady, deviceId, agentId, sessionId) {
        if (surfaceReady) {
            client.start(deviceId, agentId, sessionId)
        }
    }

    LaunchedEffect(webViewRef, surfaceReady, fontSizePx) {
        if (surfaceReady) {
            webViewRef?.evaluateJavascript("window.leverTerminal && window.leverTerminal.setFontSize($fontSizePx);", null)
        }
    }

    val termBg = Color(0xFF0A0A0C)
    val termFg = Color(0xFFF4F4F6)

    Column(
        modifier = Modifier
            .fillMaxSize()
            .background(termBg)
            .statusBarsPadding()
            .navigationBarsPadding()
            .imePadding(),
    ) {
        // Top Header Bar
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .background(Color(0xFF18181B))
                .padding(horizontal = 8.dp, vertical = 6.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Row(
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(6.dp),
                modifier = Modifier.weight(1f),
            ) {
                IconButton(onClick = onClose, modifier = Modifier.size(34.dp)) {
                    Icon(Icons.Outlined.Close, contentDescription = L("关闭终端", "Close terminal"), tint = termFg)
                }
                Column {
                    Text(L("远程终端 · $deviceName", "Terminal · $deviceName"), color = termFg, fontSize = 14.sp, fontWeight = FontWeight.SemiBold, maxLines = 1)
                    val subtitle = buildString {
                        append(state.status)
                        if (state.connected && state.viewerCount > 1) {
                            append(L(" · ${state.viewerCount} 端共享", " · ${state.viewerCount} viewers"))
                        }
                    }
                    Text(
                        text = subtitle,
                        color = if (state.connected) colors.runningEmerald else Color(0xFFA1A1AA),
                        fontSize = 11.5.sp,
                        maxLines = 1,
                    )
                }
            }

            Row(horizontalArrangement = Arrangement.spacedBy(4.dp), verticalAlignment = Alignment.CenterVertically) {
                if (state.connected) {
                    Text(
                        text = if (state.mode == RemoteTerminalMode.OBSERVE) L("接管", "Control") else L("只看", "Observe"),
                        color = termFg,
                        fontSize = 11.5.sp,
                        modifier = Modifier
                            .clip(RoundedCornerShape(8.dp))
                            .background(Color.White.copy(alpha = 0.12f))
                            .iosPressClickable {
                                val next = if (state.mode == RemoteTerminalMode.OBSERVE) {
                                    RemoteTerminalMode.CONTROL
                                } else {
                                    RemoteTerminalMode.OBSERVE
                                }
                                client.setMode(next)
                            }
                            .padding(horizontal = 8.dp, vertical = 4.dp),
                    )
                }
                if (state.finished) {
                    Text(
                        text = if (state.canRestartFresh) L("新建", "New") else L("重连", "Reconnect"),
                        color = termFg,
                        fontSize = 11.5.sp,
                        modifier = Modifier
                            .clip(RoundedCornerShape(8.dp))
                            .background(Color.White.copy(alpha = 0.16f))
                            .iosPressClickable { client.retryOrRestart() }
                            .padding(horizontal = 8.dp, vertical = 4.dp),
                    )
                }
                if (onSendToChat != null) {
                    IconButton(
                        enabled = !capturingSnapshot,
                        onClick = {
                            LeverHaptics.light(view)
                            snapshotNotice = null
                            capturingSnapshot = true
                            scope.launch {
                                val res = client.fetchSnapshot(80)
                                capturingSnapshot = false
                                res.onSuccess { snap ->
                                    val ref = client.buildTerminalReference(snap)
                                    if (ref == null) {
                                        snapshotNotice = if (snap.altScreen == true) {
                                            L("当前处于全屏交互界面，退出全屏后可发送输出", "Terminal is in full-screen mode; exit full-screen to capture output")
                                        } else {
                                            L("当前终端暂无可发送的输出", "No terminal output to send yet")
                                        }
                                    } else {
                                        onSendToChat(ref)
                                    }
                                }.onFailure { err ->
                                    snapshotNotice = err.message ?: L("获取终端输出失败", "Failed to capture terminal output")
                                }
                            }
                        },
                        modifier = Modifier.size(32.dp),
                    ) {
                        if (capturingSnapshot) {
                            CircularProgressIndicator(
                                modifier = Modifier.size(15.dp),
                                strokeWidth = 1.8.dp,
                                color = termFg,
                            )
                        } else {
                            Icon(
                                Icons.Outlined.AddComment,
                                contentDescription = L("发送输出到对话", "Send output to chat"),
                                tint = termFg,
                                modifier = Modifier.size(18.dp),
                            )
                        }
                    }
                }
                IconButton(onClick = { fontSizePx = (fontSizePx - 1f).coerceAtLeast(10f) }, modifier = Modifier.size(30.dp)) {
                    Text("A-", color = termFg, fontSize = 11.5.sp, fontFamily = MonoCodeFamily)
                }
                IconButton(onClick = { fontSizePx = (fontSizePx + 1f).coerceAtMost(18f) }, modifier = Modifier.size(30.dp)) {
                    Text("A+", color = termFg, fontSize = 11.5.sp, fontFamily = MonoCodeFamily)
                }
                Box {
                    IconButton(
                        onClick = {
                            client.refreshTerminals()
                            menuExpanded = true
                        },
                        modifier = Modifier.size(32.dp),
                    ) {
                        Icon(Icons.Outlined.MoreVert, contentDescription = L("终端菜单", "Terminal menu"), tint = termFg)
                    }
                    DropdownMenu(
                        expanded = menuExpanded,
                        onDismissRequest = { menuExpanded = false },
                    ) {
                        DropdownMenuItem(
                            text = { Text(L("新建终端", "New Terminal")) },
                            onClick = {
                                menuExpanded = false
                                client.startNewTerminal()
                            },
                        )
                        if (state.terminals.isNotEmpty()) {
                            HorizontalDivider()
                            state.terminals.forEach { item ->
                                val marker = if (item.id == state.terminalId) "● " else ""
                                DropdownMenuItem(
                                    text = { Text("$marker${item.id.take(8)} (${item.cols}×${item.rows})") },
                                    onClick = {
                                        menuExpanded = false
                                        val observe = item.viewerCount > 0 && item.id != state.terminalId
                                        client.selectTerminal(item.id, observe = observe)
                                    },
                                )
                            }
                        }
                        HorizontalDivider()
                        DropdownMenuItem(
                            text = { Text(L("结束当前终端进程", "Terminate Session"), color = Color(0xFFEF4444)) },
                            onClick = {
                                menuExpanded = false
                                client.terminateCurrent { onClose() }
                            },
                        )
                    }
                }
            }
        }

        if (snapshotNotice != null) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .background(Color(0xFF27272A))
                    .padding(horizontal = 12.dp, vertical = 6.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.SpaceBetween,
            ) {
                Text(
                    text = snapshotNotice.orEmpty(),
                    color = Color(0xFFE4E4E7),
                    fontSize = 12.sp,
                    modifier = Modifier.weight(1f),
                )
                IconButton(onClick = { snapshotNotice = null }, modifier = Modifier.size(24.dp)) {
                    Icon(Icons.Outlined.Close, contentDescription = L("关闭", "Close"), tint = Color(0xFFA1A1AA), modifier = Modifier.size(14.dp))
                }
            }
        }

        // Offline @xterm/xterm Terminal Surface
        AndroidView(
            modifier = Modifier
                .weight(1f)
                .fillMaxWidth()
                .background(termBg),
            factory = { ctx ->
                val assetLoader = WebViewAssetLoader.Builder()
                    .addPathHandler("/assets/", WebViewAssetLoader.AssetsPathHandler(ctx))
                    .build()

                WebView(ctx).apply {
                    setBackgroundColor(android.graphics.Color.parseColor("#0A0A0C"))
                    isFocusable = true
                    isFocusableInTouchMode = true
                    settings.apply {
                        javaScriptEnabled = true
                        domStorageEnabled = false
                        allowFileAccess = false
                        allowContentAccess = false
                        cacheMode = WebSettings.LOAD_NO_CACHE
                        useWideViewPort = true
                        loadWithOverviewMode = true
                    }
                    addJavascriptInterface(
                        object {
                            @JavascriptInterface
                            fun onReady(initCols: Int, initRows: Int) {
                                post {
                                    evaluateJavascript("window.leverTerminal && window.leverTerminal.setTheme(true);", null)
                                    evaluateJavascript("window.leverTerminal && window.leverTerminal.setFontSize($fontSizePx);", null)
                                    client.attachSurface(initCols, initRows) { cmd ->
                                        post {
                                            when (cmd) {
                                                is TerminalSurfaceCommand.Reset ->
                                                    evaluateJavascript("window.leverTerminal && window.leverTerminal.reset();", null)
                                                is TerminalSurfaceCommand.WriteBase64 -> {
                                                    val quoted = LeverJson.encodeToString(cmd.data)
                                                    evaluateJavascript("window.leverTerminal && window.leverTerminal.writeBase64($quoted);", null)
                                                }
                                                is TerminalSurfaceCommand.Resize ->
                                                    evaluateJavascript("window.leverTerminal && window.leverTerminal.applyRemoteSize(${cmd.cols}, ${cmd.rows});", null)
                                                is TerminalSurfaceCommand.ReadOnly ->
                                                    evaluateJavascript("window.leverTerminal && window.leverTerminal.setReadOnly(${cmd.readOnly});", null)
                                            }
                                        }
                                    }
                                    surfaceReady = true
                                }
                            }

                            @JavascriptInterface
                            fun onAck() {
                                client.ackFrame()
                            }

                            @JavascriptInterface
                            fun onInputBase64(b64: String) {
                                val bytes = runCatching { Base64.decode(b64, Base64.DEFAULT) }.getOrNull() ?: return
                                if (ctrlStickyRef.value && bytes.size == 1) {
                                    val ch = bytes[0].toInt().toChar().uppercaseChar()
                                    if (ch in 'A'..'Z') {
                                        post { ctrlSticky = false }
                                        client.sendInput(byteArrayOf((ch.code - 64).toByte()))
                                        return
                                    }
                                }
                                client.sendInput(bytes)
                            }

                            @JavascriptInterface
                            fun onResize(newCols: Int, newRows: Int) {
                                client.onViewportResize(newCols, newRows)
                            }
                        },
                        "leverTerminalAndroid",
                    )
                    webViewClient = object : WebViewClient() {
                        override fun shouldInterceptRequest(
                            view: WebView,
                            request: WebResourceRequest,
                        ): WebResourceResponse? = assetLoader.shouldInterceptRequest(request.url)

                        override fun shouldOverrideUrlLoading(
                            view: WebView,
                            request: WebResourceRequest,
                        ): Boolean = request.url.host != "appassets.androidplatform.net"
                    }
                    loadUrl("https://appassets.androidplatform.net/assets/Terminal/mobile-terminal.html")
                    webViewRef = this
                }
            },
            onRelease = { wv ->
                client.detachSurface()
                wv.removeJavascriptInterface("leverTerminalAndroid")
                wv.destroy()
            },
        )

        // Mobile Extended Accessory Key Bar (Esc / Tab / Ctrl / Ctrl+C / Arrows / Paste / Hide KB)
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .background(Color(0xFF121215))
                .horizontalScroll(rememberScrollState())
                .padding(horizontal = 8.dp, vertical = 6.dp),
            horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            TermKeyPill("Esc") { client.sendInput(byteArrayOf(0x1B)) }
            TermKeyPill("Tab") { client.sendInput(byteArrayOf(0x09)) }
            TermKeyPill("Ctrl", highlighted = ctrlSticky) {
                LeverHaptics.light(view)
                ctrlSticky = !ctrlSticky
            }
            TermKeyPill("^C") {
                LeverHaptics.reject(view)
                client.sendInput(byteArrayOf(0x03))
            }
            TermKeyPill("^D") { client.sendInput(byteArrayOf(0x04)) }
            TermKeyPill("↑") { client.sendText("\u001B[A") }
            TermKeyPill("↓") { client.sendText("\u001B[B") }
            TermKeyPill("←") { client.sendText("\u001B[D") }
            TermKeyPill("→") { client.sendText("\u001B[C") }
            TermKeyPill(L("粘贴", "Paste")) {
                clipboard.getText()?.text?.let { client.sendText(it) }
            }
            TermKeyPill(L("收起", "Hide")) {
                keyboard?.hide()
                webViewRef?.clearFocus()
            }
        }
    }
}

@Composable
private fun TermKeyPill(
    label: String,
    highlighted: Boolean = false,
    onClick: () -> Unit,
) {
    Text(
        text = label,
        fontFamily = MonoCodeFamily,
        fontSize = 12.sp,
        fontWeight = FontWeight.Medium,
        color = if (highlighted) Color.Black else Color(0xFFF4F4F6),
        modifier = Modifier
            .clip(RoundedCornerShape(8.dp))
            .background(if (highlighted) Color.White else Color(0xFF27272A))
            .border(0.5.dp, Color.White.copy(alpha = 0.14f), RoundedCornerShape(8.dp))
            .iosPressClickable { onClick() }
            .padding(horizontal = 11.dp, vertical = 6.dp),
    )
}
