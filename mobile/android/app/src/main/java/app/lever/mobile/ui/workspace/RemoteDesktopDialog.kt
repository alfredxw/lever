package app.lever.mobile.ui.workspace

import android.annotation.SuppressLint
import android.os.Build
import android.util.Base64
import android.view.ViewGroup.LayoutParams
import android.view.WindowManager
import android.webkit.*
import android.widget.Toast
import androidx.compose.foundation.background
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.outlined.VolumeOff
import androidx.compose.material.icons.automirrored.outlined.VolumeUp
import androidx.compose.material.icons.outlined.*
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalClipboardManager
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.compose.ui.viewinterop.AndroidView
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import androidx.compose.ui.window.DialogWindowProvider
import androidx.core.view.WindowCompat
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.LifecycleEventObserver
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.repeatOnLifecycle
import app.lever.mobile.core.LeverBridge
import app.lever.mobile.core.LeverCoreException
import app.lever.mobile.i18n.L
import app.lever.mobile.model.AttachmentLimits
import app.lever.mobile.model.DeviceInfo
import app.lever.mobile.theme.LeverHaptics
import app.lever.mobile.theme.LeverTheme
import kotlinx.coroutines.*
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.jsonPrimitive
import org.json.JSONObject

val DeviceInfo.canOpenDesktop: Boolean
    get() = node?.accessLevel == "admin" && node?.features?.contains("desktop_v1") == true

@Composable
fun RemoteDesktopDialog(device: DeviceInfo, onScreenshot: ((ByteArray) -> Unit)? = null, onDismiss: () -> Unit) {
    var attempt by remember { mutableIntStateOf(0) }
    var systemLogin by remember(device.id) { mutableStateOf(false) }
    Dialog(
        onDismissRequest = onDismiss,
        properties = DialogProperties(usePlatformDefaultWidth = false, decorFitsSystemWindows = false),
    ) {
        val window = (LocalView.current.parent as? DialogWindowProvider)?.window
        val dark = LeverTheme.colors.isDark
        LaunchedEffect(window, dark) {
            if (window == null) return@LaunchedEffect
            WindowCompat.getInsetsController(window, window.decorView).apply {
                isAppearanceLightStatusBars = !dark
                isAppearanceLightNavigationBars = !dark
            }
            if (Build.VERSION.SDK_INT >= 30) {
                // Compose handles the safe drawing insets inside the full-screen surface.
                window.attributes = window.attributes.apply {
                    setFitInsetsTypes(0)
                    layoutInDisplayCutoutMode = WindowManager.LayoutParams.LAYOUT_IN_DISPLAY_CUTOUT_MODE_ALWAYS
                }
            }
        }
        key(device.id, attempt) {
            CompositionLocalProvider(LocalContentColor provides LeverTheme.colors.inkPrimary) {
                DesktopBody(device, systemLogin, if (systemLogin) null else onScreenshot, onDismiss) {
                    systemLogin = it
                    attempt++
                }
            }
        }
    }
}

@SuppressLint("SetJavaScriptEnabled")
@Composable
private fun DesktopBody(
    device: DeviceInfo,
    systemLogin: Boolean,
    onScreenshot: ((ByteArray) -> Unit)?,
    dismiss: () -> Unit,
    retry: (Boolean) -> Unit,
) {
    val colors = LeverTheme.colors
    val context = LocalContext.current
    val lifecycle = LocalLifecycleOwner.current.lifecycle
    val clipboard = LocalClipboardManager.current
    val scope = rememberCoroutineScope()
    val path = "/api/nodes/${device.id}/remote-desktop"
    val disconnected = L("远程桌面连接已断开，请检查网络和主机状态。", "Disconnected. Check the network and host.")
    var web by remember { mutableStateOf<WebView?>(null) }
    var receiver by remember { mutableStateOf<String?>(null) }
    var status by remember { mutableStateOf<JSONObject?>(null) }
    var ready by remember { mutableStateOf<JSONObject?>(null) }
    var route by remember { mutableStateOf("") }
    var details by remember { mutableStateOf("") }
    var recovering by remember { mutableStateOf(false) }
    var error by remember { mutableStateOf<String?>(null) }
    var controlling by remember { mutableStateOf(false) }
    var showPad by remember { mutableStateOf(false) }
    var audio by remember { mutableStateOf(false) }
    var quality by remember { mutableStateOf("balanced") }
    var typing by remember { mutableStateOf(false) }
    var text by remember { mutableStateOf("") }
    var login by remember { mutableStateOf<JSONObject?>(null) }
    var screenHost by remember { mutableStateOf<String?>(null) }
    var screenURL by remember { mutableStateOf<String?>(null) }
    var authRequest by remember { mutableStateOf<Boolean?>(null) }
    var pendingShot by remember { mutableStateOf(false) }
    var sessionId by remember { mutableStateOf("") }
    var minimize by remember { mutableStateOf(false) }

    fun shotError() {
        pendingShot = false
        Toast.makeText(context, L("无法添加截图", "Cannot add screenshot"), Toast.LENGTH_SHORT).show()
    }

    fun send(action: String, value: Any = true) {
        web?.evaluateJavascript("window.desktopAction?.('$action', ${org.json.JSONArray().put(value).toString().drop(1).dropLast(1)})", null)
    }

    fun stopLogin() {
        val id = login?.optString("id") ?: return
        login = null
        scope.launch { runCatching { LeverBridge.requestVoid("DELETE", "/native/ports/forward/$id") } }
    }

    fun handle(view: WebView, event: JSONObject) {
        if (view !== web) return
        when (event.optString("type")) {
            "screen" -> {
                screenURL?.let { send("connect", it) }
                screenURL = null
            }
            "credentials" -> if (systemLogin) authRequest = event.optBoolean("username")
            "request" -> {
                if (systemLogin) return
                val action = event.optString("action")
                if (action !in setOf("prepare", "offer", "close", "stream", "ice")) return
                val id = event.optInt("id")
                val body = event.optJSONObject("body")?.toString() ?: "{}"
                if (body.length > 128 * 1024) return
                scope.launch {
                    try {
                        val result = if (action == "stream") {
                            require(sessionId.isNotEmpty() && view === web)
                            val endpoint = LeverBridge.request<String>("POST", "/native/remote-desktop/stream", JSONObject().put("node", device.id).toString())
                            val uri = android.net.Uri.parse(endpoint)
                            require(uri.scheme == "ws" && uri.host == "127.0.0.1" && uri.port > 0)
                            screenHost = "127.0.0.1:${uri.port}"
                            JSONObject.quote(endpoint)
                        } else LeverBridge.request<JsonElement>("POST", "$path/$action", body).toString()
                        if (action == "offer") sessionId = JSONObject(result).optString("id")
                        if (web === view) view.evaluateJavascript("window.desktopReply($id,$result)", null)
                    } catch (ex: CancellationException) { throw ex }
                    catch (ex: Exception) {
                        val http = ex as? LeverCoreException.Http
                        val reason = http?.message?.substringAfterLast(' ')?.takeIf { it.startsWith("desktop_") }
                            ?: if (http?.status == 403) "desktop_denied" else "desktop_network"
                        if (web === view) view.evaluateJavascript("window.desktopReply($id,null,${JSONObject.quote(reason)})", null)
                    }
                }
            }
            "ready" -> {
                ready = event
                send("hint", L("双指缩放画面 · 轻点单击 · 长按拖动 · 双指滚动", "Pinch the screen to zoom · Tap to click · Hold to drag · Two fingers to scroll"))
            }
            "notice" -> {
                if (event.optString("reason") == "privacy") controlling = false
                val message = when (event.optString("reason")) {
                    "restore" -> L("未能关闭隐私屏。断开远程桌面可恢复本机屏幕。", "Could not turn off the privacy screen. Disconnect to restore local displays.")
                    "privacy" -> L("隐私屏未开启，已切到只看。电脑本机的屏幕仍然可见。", "Privacy screen did not turn on. Switched to view only. Local displays are still visible.")
                    "window" -> L("无法移入当前窗口。请选择可移动的普通窗口后再试。", "Could not move the focused window. Try a regular, movable window.")
                    else -> return
                }
                Toast.makeText(context, message, Toast.LENGTH_LONG).show()
            }
            "error" -> {
                ready = null
                route = ""
                authRequest = null
                error = when (event.optString("error")) {
                    "desktop_locked" -> L("电脑已锁屏。请重新连接以检查系统登录，或在电脑上解锁。", "Computer locked. Reconnect to check system sign-in or unlock it locally.")
                    "desktop_busy" -> L("电脑正在共享，或连接请求过多。请稍后重试。", "The computer is sharing or has too many pending connections. Try again shortly.")
                    "desktop_offline" -> L("请打开电脑上的 Lever 桌面应用后重试。", "Open Lever Desktop on the computer and retry.")
                    "desktop_capture" -> L("无法获取画面。请在电脑的 Lever「设置 → 远程与设备 → 远程桌面」检查录屏权限和显示器。", "Cannot capture the screen. Check recording access and the display in Lever under Settings → Remote & Devices → Remote Desktop.")
                    "desktop_display" -> L("电脑的显示器已更改或不可用。请确认显示器已连接后重试。", "The display changed or is unavailable. Check the display connection and retry.")
                    "desktop_input" -> L("电脑无法接收操作。请在电脑的远程桌面设置中检查控制权限。", "The computer cannot accept input. Check control permissions in Remote Desktop settings.")
                    "desktop_timeout" -> L("等待远程桌面响应超时，请检查两端网络后重新连接。", "Remote desktop timed out. Check both connections and reconnect.")
                    "desktop_expired" -> L("连接请求已过期，请重新连接。", "Connection request expired. Reconnect to try again.")
                    "desktop_denied" -> L("请确认手机与电脑直接配对，并在电脑的「远程与设备」中授予管理权限。", "Pair the phone directly with the computer and grant Admin access under Remote & Devices.")
                    "desktop_stopped" -> L("远程桌面已断开。", "Remote desktop disconnected.")
                    "desktop_auth" -> L("系统登录失败，请检查账号和屏幕共享权限。", "Sign-in failed. Check your account and screen sharing permissions.")
                    else -> disconnected
                }
            }
            "recovering" -> {
                recovering = event.optBoolean("value")
                if (recovering) typing = false
            }
            "stats" -> {
                val label = when (event.optString("route")) {
                    "pictures" -> L("低帧率 · 暂无声音", "Low frame rate · No audio")
                    "relay" -> L("中继", "Relay")
                    "direct" -> L("直连", "Direct")
                    else -> L("已连接", "Connected")
                }
                val ms = event.optInt("ms")
                route = if (ms > 0) "$label · $ms ms" else label
                details = event.optString("details")
                event.optString("lossPercent").takeIf { it.isNotEmpty() }?.let {
                    details += L(" · 丢包率 $it%", " · $it% packet loss")
                }
            }
            "drag" -> LeverHaptics.light(view)
            "shot" -> if (pendingShot && onScreenshot != null) {
                pendingShot = false
                val data = runCatching { Base64.decode(event.optString("data"), Base64.DEFAULT) }.getOrNull()
                if (data != null && data.isNotEmpty() && data.size <= AttachmentLimits.MAX_IMAGE_BYTES) {
                    onScreenshot(data)
                    dismiss()
                } else shotError()
            }
            "shotError" -> if (pendingShot) shotError()
        }
    }

    LaunchedEffect(Unit) {
        try {
            var state = JSONObject(LeverBridge.request<JsonElement>("GET", path).toString())
            // The previous login tunnel may still be closing on the host.
            for (attempt in 1..5) {
                if (systemLogin || !state.optBoolean("resumeDesktop")) break
                delay(300)
                state = JSONObject(LeverBridge.request<JsonElement>("GET", path).toString())
            }
            status = state
            error = when {
                state.optString("mode") == "off" -> L("请在电脑的「设置 → 远程与设备」开启远程桌面。", "Enable Remote Desktop under Settings → Remote & Devices on the computer.")
                !state.optBoolean("online") -> L("请先打开电脑上的 Lever 桌面应用。", "Open Lever Desktop on the host.")
                state.optBoolean("busy") -> L("这台电脑已有远程会话。", "A session is already active.")
                systemLogin -> if (state.optBoolean("systemReady") && state.optString("os") == "darwin") null
                    else L("请在 Mac 上启用屏幕共享。", "Enable Screen Sharing on your Mac.")
                state.optBoolean("locked") -> when {
                    state.optBoolean("systemReady") -> L("电脑已锁屏，请使用系统登录或在电脑上解锁。", "Computer locked. Use system sign-in or unlock it locally.")
                    !state.optBoolean("system") -> L("电脑已锁屏。请在电脑上解锁。若要远程登录，需提前在主机允许控制和系统登录。", "Unlock the computer locally. Remote sign-in requires the host to allow control and system sign-in in advance.")
                    state.optString("os") == "darwin" -> L("电脑已锁屏。请在 Mac「系统设置 → 通用 → 共享」中开启「屏幕共享」，允许登录账号访问，再重新连接。", "Computer locked. On the Mac, enable Screen Sharing under System Settings → General → Sharing, allow your account and reconnect.")
                    else -> L("电脑已锁屏。请在 Windows「设置 → 系统 → 远程桌面」启用服务后重试。家庭版不支持系统登录。", "Computer locked. Enable Remote Desktop in Windows Settings → System → Remote Desktop. Windows Home cannot host sign-in.")
                }
                !state.optBoolean("capture") -> L("请在电脑上允许 Lever 录制屏幕。", "Allow Lever to record the screen on the computer.")
                else -> null
            }
            if (error == null) {
                val file = if (systemLogin) "login" else "desktop"
                if (systemLogin) {
                    val endpoint = LeverBridge.request<String>("POST", "/native/remote-desktop/screen", JSONObject().put("node", device.id).toString())
                    val uri = android.net.Uri.parse(endpoint)
                    require(uri.scheme == "ws" && uri.host == "127.0.0.1" && uri.port > 0)
                    screenURL = endpoint
                    screenHost = "127.0.0.1:${uri.port}"
                    route = L("系统登录", "System sign-in")
                }
                receiver = withContext(Dispatchers.IO) {
                    runCatching { context.assets.open("Desktop/$file.html").bufferedReader().use { it.readText() } }.getOrNull()
                }
                if (receiver == null) {
                    error = L("缺少远程桌面组件，请更新应用。", "Remote Desktop is missing. Update the app.")
                    return@LaunchedEffect
                }
                delay(35000)
                if (ready == null && authRequest == null && error == null) error = disconnected
            }
        } catch (ex: CancellationException) { throw ex }
        catch (ex: Exception) {
            error = when ((ex as? LeverCoreException.Http)?.status) {
                403 -> L("请确认手机与电脑直接配对，并在电脑的「远程与设备」中授予管理权限。", "Pair the phone directly with the computer and grant Admin access under Remote & Devices.")
                404, 426 -> L("请确认设备仍已配对，并更新电脑端 Lever 后重试。", "Check that the device is still paired and update Lever Desktop.")
                else -> L("无法连接电脑。请确认两端在线，并在电脑的「远程与设备 → 远程桌面」检查本机状态。", "Cannot reach the computer. Check both devices are online and review Remote & Devices → Remote Desktop on the host.")
            }
        }
    }
    LaunchedEffect(systemLogin, ready != null, lifecycle) {
        if (!systemLogin || ready == null || status?.optBoolean("locked") != true) return@LaunchedEffect
        lifecycle.repeatOnLifecycle(Lifecycle.State.RESUMED) {
            while (isActive && ready != null) {
                delay(2000)
                val canReturn = runCatching {
                    JSONObject(LeverBridge.request<JsonElement>("GET", path).toString()).optBoolean("resumeDesktop")
                }.getOrDefault(false)
                if (isActive && ready != null && canReturn) {
                    retry(false)
                    break
                }
            }
        }
    }
    DisposableEffect(lifecycle) {
        val observer = LifecycleEventObserver { _, event ->
            if (event == Lifecycle.Event.ON_PAUSE) send("pause")
            if (event == Lifecycle.Event.ON_RESUME) send("pause", false)
            if (systemLogin && event == Lifecycle.Event.ON_STOP) {
                authRequest = null
                ready = null
                error = L("远程桌面已断开。", "Remote desktop disconnected.")
            }
        }
        lifecycle.addObserver(observer)
        onDispose { lifecycle.removeObserver(observer) }
    }
    LaunchedEffect(login, lifecycle) {
        val id = login?.optString("id") ?: return@LaunchedEffect
        lifecycle.repeatOnLifecycle(Lifecycle.State.STARTED) {
            while (isActive) {
                val forwards = runCatching {
                    LeverBridge.request<List<JsonObject>>("GET", "/native/ports/forward")
                }.getOrNull()
                if (forwards != null && forwards.none { it["id"]?.jsonPrimitive?.content == id }) {
                    login = null
                    error = L("临时地址已失效，请重新打开系统登录。", "The temporary address expired. Open system sign-in again.")
                    break
                }
                delay(5000)
            }
        }
    }
    LaunchedEffect(Unit) {
        try { awaitCancellation() } finally {
            withContext(NonCancellable) {
                if (sessionId.isNotEmpty()) runCatching {
                    LeverBridge.requestVoid("POST", "$path/close", JSONObject().put("id", sessionId).toString())
                }
                screenHost?.let { host ->
                    runCatching { LeverBridge.requestVoid("POST", "/native/remote-desktop/screen/close", JSONObject().put("host", host).toString()) }
                }
                login?.optString("id")?.let { id ->
                    runCatching { LeverBridge.requestVoid("DELETE", "/native/ports/forward/$id") }
                }
            }
        }
    }

    BoxWithConstraints(Modifier.fillMaxSize().background(colors.canvas).safeDrawingPadding()) {
        val wide = maxWidth > maxHeight && ready != null && error == null
        val privacy = ready?.optBoolean("privacy") == true && !recovering
        val privateDesktop = privacy && ready?.optString("display") == "virtual"
        if (error == null && receiver != null) {
            AndroidView(
                modifier = Modifier.fillMaxSize().alpha(if (ready == null) 0f else 1f)
                    .padding(top = if (wide) 0.dp else 52.dp, bottom = if (wide) 0.dp else 56.dp),
                factory = { ctx ->
                    WebView(ctx).apply {
                        layoutParams = LayoutParams(LayoutParams.MATCH_PARENT, LayoutParams.MATCH_PARENT)
                        web = this
                        settings.javaScriptEnabled = true
                        settings.allowFileAccess = false
                        settings.allowContentAccess = false
                        settings.mediaPlaybackRequiresUserGesture = false
                        isLongClickable = false
                        webViewClient = object : WebViewClient() {
                            override fun shouldOverrideUrlLoading(view: WebView, request: WebResourceRequest) = true
                            override fun onRenderProcessGone(view: WebView, detail: RenderProcessGoneDetail): Boolean {
                                web = null
                                ready = null
                                route = ""
                                error = disconnected
                                return true
                            }
                        }
                        val target = this
                        addJavascriptInterface(object {
                            @JavascriptInterface fun postMessage(raw: String) {
                                if (raw.length > 8 * 1024 * 1024) return
                                val data = runCatching { JSONObject(raw) }.getOrNull() ?: return
                                target.post { handle(target, data) }
                            }
                        }, "LeverDesktop")
                        val origin = if (systemLogin) "http://$screenHost/" else "http://127.0.0.1/"
                        loadDataWithBaseURL(origin, receiver!!, "text/html", "utf-8", null)
                    }
                },
                onRelease = { view ->
                    if (web === view) {
                        send("close")
                        web = null
                        view.removeJavascriptInterface("LeverDesktop")
                    }
                    view.destroy()
                },
            )
        }
        if (ready == null || error != null) {
            Column(
                Modifier.align(Alignment.Center).padding(horizontal = 26.dp, vertical = 54.dp).verticalScroll(rememberScrollState()),
                horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.spacedBy(12.dp),
            ) {
                if (error == null) CircularProgressIndicator(color = colors.inkPrimary)
                else if (login != null) {
                    val address = "127.0.0.1:${login!!.optInt("localPort")}"
                    val client = if (login!!.optInt("remotePort") == 3389) "RDP" else "VNC"
                    Text(L("在 $client 客户端连接。系统挂起 Lever 时隧道可能中断。", "Connect using your $client client. The tunnel may pause in the background."), textAlign = TextAlign.Center, color = colors.inkPrimary)
                    OutlinedButton(onClick = { clipboard.setText(AnnotatedString(address)) }) { Text(address) }
                    TextButton(onClick = { stopLogin() }) { Text(L("停止隧道", "Stop tunnel")) }
                } else {
                    Text(error!!, color = colors.inkSecondary, textAlign = TextAlign.Center)
                    val canLogin = status?.optBoolean("systemReady") == true && status?.optBoolean("busy") != true
                    val loginFirst = canLogin && status?.optBoolean("locked") == true
                    if (!loginFirst) Button(onClick = { retry(false) }) { Text(L("重新连接", "Reconnect")) }
                    if (canLogin) {
                        val mac = status?.optString("os") == "darwin"
                        val openClient: () -> Unit = {
                            scope.launch {
                                val body = JSONObject().put("node", device.id).put("port", status?.optInt("systemPort"))
                                runCatching { JSONObject(LeverBridge.request<JsonElement>("POST", "/native/remote-desktop/forward", body.toString()).toString()) }
                                    .onSuccess { login = it }.onFailure { error = disconnected }
                            }
                        }
                        val signIn = if (mac) ({ retry(true) }) else openClient
                        val label = L("系统登录", "System sign-in")
                        if (loginFirst) Button(onClick = signIn) { Text(label) }
                        else OutlinedButton(onClick = signIn) { Text(label) }
                        if (mac && systemLogin) OutlinedButton(onClick = openClient) { Text(L("使用系统客户端", "Use external client")) }
                    }
                    if (loginFirst) OutlinedButton(onClick = { retry(false) }) { Text(L("重新连接", "Reconnect")) }
                }
            }
        }
        if (recovering && error == null) {
            Text(
                L("正在更新画面，已暂停远程输入。", "Refreshing the screen. Remote input is paused."),
                modifier = Modifier.align(Alignment.Center).clip(RoundedCornerShape(14.dp)).background(colors.canvas).padding(14.dp),
                color = colors.inkPrimary, textAlign = TextAlign.Center,
            )
        }
        val floating = Modifier.padding(8.dp).clip(RoundedCornerShape(24.dp)).background(colors.canvas)
        Row(
            if (wide) Modifier.align(Alignment.TopEnd).then(floating)
            else Modifier.fillMaxWidth().padding(horizontal = 6.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            if (!wide || !minimize) {
                IconButton(onClick = dismiss) { Icon(Icons.Outlined.Close, L("关闭", "Close"), tint = colors.inkPrimary) }
                Text(
                    (if (privacy) L("隐私屏 · ", "Privacy · ") else "") + route.ifBlank { device.name },
                    color = colors.inkPrimary, maxLines = 1,
                    modifier = if (wide) Modifier.widthIn(max = 156.dp) else Modifier.weight(1f),
                )
                if (!recovering && ready != null && error == null && onScreenshot != null) {
                    IconButton(onClick = { pendingShot = true; send("shot") }) {
                        Icon(Icons.Outlined.PhotoCamera, L("截屏添加到对话", "Add screenshot to chat"), tint = colors.inkPrimary)
                    }
                }
            }
            if (wide && minimize && privacy) {
                Text(L("隐私屏", "Privacy screen"), Modifier.padding(start = 12.dp), color = colors.inkPrimary)
            }
            if (wide) IconButton(onClick = { minimize = !minimize }) {
                Icon(if (minimize) Icons.Outlined.MoreHoriz else Icons.Outlined.ChevronRight, L("工具栏", "Toolbar"))
            }
        }
        if (!recovering && ready != null && error == null && (!wide || !minimize)) {
            Row(
                Modifier.align(Alignment.BottomCenter).then(if (wide) floating else Modifier)
                    .horizontalScroll(rememberScrollState()).padding(horizontal = 8.dp),
                horizontalArrangement = Arrangement.spacedBy(6.dp), verticalAlignment = Alignment.CenterVertically,
            ) {
                val chipColors = FilterChipDefaults.filterChipColors(
                    selectedContainerColor = colors.inkPrimary, selectedLabelColor = colors.canvas,
                )
                FilterChip(selected = !controlling, colors = chipColors, onClick = { controlling = false; send("control", false) }, label = { Text(L("只看", "View")) })
                if (ready!!.optBoolean("control")) {
                    FilterChip(selected = controlling, colors = chipColors, onClick = { controlling = true; send("control") }, label = { Text(L("控制", "Control")) })
                }
                if (controlling) {
                    IconButton(onClick = { typing = true }) { Icon(Icons.Outlined.Keyboard, L("输入文字", "Type text")) }
                    if (!systemLogin) IconButton(onClick = { send("right") }) { Icon(Icons.Outlined.Mouse, L("右键", "Right click")) }
                }
                if (ready!!.optBoolean("audio")) {
                    IconButton(onClick = { audio = !audio; send("audio", audio) }) {
                        Icon(if (audio) Icons.AutoMirrored.Outlined.VolumeUp else Icons.AutoMirrored.Outlined.VolumeOff, L("声音", "Sound"))
                    }
                }
                var menu by remember { mutableStateOf(false) }
                if (systemLogin) {
                    TextButton(onClick = { retry(false) }) { Text(L("返回桌面", "Desktop")) }
                } else Box {
                    IconButton(onClick = { menu = true }) { Icon(Icons.Outlined.MoreHoriz, L("桌面选项", "Desktop options")) }
                    DropdownMenu(expanded = menu, containerColor = colors.surface, onDismissRequest = { menu = false }) {
                        if (details.isNotEmpty()) Text(details, Modifier.padding(horizontal = 16.dp, vertical = 8.dp), color = colors.inkSecondary, style = MaterialTheme.typography.bodySmall)
                        val displays = ready!!.optJSONArray("displays")
                        if (displays != null && displays.length() > 1) {
                            for (i in 0 until displays.length()) {
                                val display = displays.getJSONObject(i)
                                val id = display.optString("id")
                                DropdownMenuItem(
                                    text = { Text(display.optString("name")) },
                                    trailingIcon = { if (id == ready?.optString("display")) Icon(Icons.Outlined.Check, null) },
                                    onClick = { send("display", id); menu = false },
                                )
                            }
                            HorizontalDivider()
                        }
                        if (ready?.has("privacy") == true && (controlling || privacy)) {
                            DropdownMenuItem(
                                text = { Text(L("隐私屏", "Privacy screen")) },
                                trailingIcon = { if (privacy) Icon(Icons.Outlined.Check, null) },
                                onClick = { send("privacy", !privacy); menu = false },
                            )
                        }
                        if (privateDesktop && controlling) {
                            DropdownMenuItem(
                                text = { Text(L("移入当前窗口", "Move focused window here")) },
                                onClick = { send("move-window"); menu = false },
                            )
                            DropdownMenuItem(
                                text = { Text(L("竖屏触控板", "Portrait trackpad")) },
                                trailingIcon = { if (showPad) Icon(Icons.Outlined.Check, null) },
                                onClick = { showPad = !showPad; send("pad", showPad); menu = false },
                            )
                        }
                        for ((key, label) in listOf("low" to L("省流", "Data saver"), "balanced" to L("平衡", "Balanced"), "high" to L("高清", "High"))) {
                            DropdownMenuItem(
                                text = { Text(label) },
                                trailingIcon = { if (quality == key) Icon(Icons.Outlined.Check, null) },
                                onClick = { quality = key; send("quality", key); menu = false },
                            )
                        }
                    }
                }
                if (controlling) {
                    val mac = status?.optString("os") == "darwin"
                    for (key in listOf("Escape", "Tab", "Enter", "Backspace", "KeyC", "KeyV", "KeyZ")) {
                        val modified = key.startsWith("Key")
                        TextButton(onClick = {
                            val keys = org.json.JSONArray()
                            if (modified) keys.put(if (mac) "MetaLeft" else "ControlLeft")
                            send("shortcut", keys.put(key))
                        }) { Text(if (modified) (if (mac) "⌘" else "Ctrl+") + key.last() else key) }
                    }
                }
            }
        }
    }
    authRequest?.let { needsUsername ->
        ScreenCredentials(device.name, needsUsername, cancel = {
            authRequest = null
            send("close")
            error = L("远程桌面已断开。", "Remote desktop disconnected.")
        }) { credentials ->
            send("credentials", credentials)
            authRequest = null
        }
    }
    if (typing) {
        AlertDialog(onDismissRequest = { typing = false; text = "" }, containerColor = colors.surface,
            title = { Text(L("输入文字", "Type text")) },
            text = { OutlinedTextField(value = text, onValueChange = { if (it.length <= 16384) text = it }) },
            confirmButton = { TextButton(onClick = { send("text", text); text = ""; typing = false }) { Text(L("输入", "Type")) } },
            dismissButton = { TextButton(onClick = { text = ""; typing = false }) { Text(L("取消", "Cancel")) } })
    }
}

@Composable
private fun ScreenCredentials(device: String, needsUsername: Boolean, cancel: () -> Unit, submit: (JSONObject) -> Unit) {
    var username by remember { mutableStateOf("") }
    var password by remember { mutableStateOf("") }
    AlertDialog(
        onDismissRequest = cancel,
        containerColor = LeverTheme.colors.surface,
        title = { Text(L("Mac 屏幕共享", "Mac Screen Sharing")) },
        text = {
            Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                Text(L("连接到 $device。Lever 不保存登录密码。", "Connecting to $device. Lever does not save your password."))
                if (needsUsername) OutlinedTextField(
                    value = username, onValueChange = { username = it }, singleLine = true,
                    label = { Text(L("Mac 用户名", "Mac username")) },
                )
                OutlinedTextField(
                    value = password, onValueChange = { password = it }, singleLine = true,
                    label = { Text(if (needsUsername) L("Mac 账户密码", "Mac account password") else L("VNC 专用密码", "VNC password")) },
                    visualTransformation = PasswordVisualTransformation(),
                    keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Password),
                )
            }
        },
        dismissButton = { TextButton(onClick = cancel) { Text(L("取消", "Cancel")) } },
        confirmButton = {
            TextButton(onClick = { submit(JSONObject().put("username", username).put("password", password)) }) {
                Text(L("登录", "Sign in"))
            }
        },
    )
}
