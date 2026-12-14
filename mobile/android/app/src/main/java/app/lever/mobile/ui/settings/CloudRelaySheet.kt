package app.lever.mobile.ui.settings

import android.Manifest
import android.content.Intent
import android.content.pm.PackageManager
import android.graphics.Bitmap
import android.net.Uri
import android.os.Build
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.browser.customtabs.CustomTabsIntent
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.*
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.platform.LocalClipboardManager
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.core.content.ContextCompat
import app.lever.mobile.core.LeverBridge
import app.lever.mobile.i18n.L
import app.lever.mobile.model.*
import app.lever.mobile.store.LeverStore
import app.lever.mobile.theme.LeverHaptics
import app.lever.mobile.theme.LeverTheme
import app.lever.mobile.theme.iosPressClickable
import app.lever.mobile.ui.onboarding.QrScannerFullScreen
import com.google.zxing.BarcodeFormat
import com.google.zxing.qrcode.QRCodeWriter
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.serialization.encodeToString
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import java.net.URLEncoder
import java.util.Locale

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun CloudRelaySheet(
    store: LeverStore,
    onDismiss: () -> Unit,
    dismissOnPair: Boolean = false,
) {
    val colors = LeverTheme.colors
    val context = LocalContext.current
    val view = LocalView.current
    val clipboard = LocalClipboardManager.current
    val scope = rememberCoroutineScope()
    val pendingOAuth by store.pendingOAuthCallback.collectAsState()

    var cloudStatus by remember { mutableStateOf<CloudStatusResponse?>(null) }
    var relayStatus by remember { mutableStateOf<RelayConfigStatus?>(null) }
    var authProviders by remember { mutableStateOf<List<CloudAuthProviderInfo>>(emptyList()) }
    var activeOAuthProvider by remember { mutableStateOf<String?>(null) }
    var busy by remember { mutableStateOf(false) }
    var bannerText by remember { mutableStateOf<String?>(null) }
    var errorText by remember { mutableStateOf<String?>(null) }

    // Cloud OTP form
    var emailInput by remember { mutableStateOf("") }
    var codeInput by remember { mutableStateOf("") }
    var otpSent by remember { mutableStateOf(false) }
    var showAdvancedCloud by remember { mutableStateOf(false) }
    var controlPlaneInput by remember { mutableStateOf("") }

    // Dialogs & QR state
    var showResetRootDialog by remember { mutableStateOf(false) }
    var showWebQrDialog by remember { mutableStateOf(false) }
    var webQrInput by remember { mutableStateOf("") }
    var showDeleteDialog by remember { mutableStateOf(false) }
    var activeScannerMode by remember { mutableStateOf<String?>(null) } // "join" | "approve"
    var pendingCameraMode by remember { mutableStateOf<String?>(null) }
    var showInviteQrDialog by remember { mutableStateOf(false) }
    var activeInviteId by remember { mutableStateOf<String?>(null) }
    var activeInviteLink by remember { mutableStateOf("") }
    var activeInviteExpired by remember { mutableStateOf(false) }
    var pendingApproveQrLink by remember { mutableStateOf<String?>(null) }
    var pendingApproveQrName by remember { mutableStateOf("") }
    var pendingApproveQrIsWeb by remember { mutableStateOf(true) }

    val cameraPermissionLauncher = rememberLauncherForActivityResult(
        ActivityResultContracts.RequestPermission(),
    ) { granted ->
        val mode = pendingCameraMode
        pendingCameraMode = null
        if (granted && mode != null) {
            activeScannerMode = mode
        } else if (!granted) {
            errorText = L("需要相机权限以扫描二维码", "Camera permission is required to scan QR codes")
        }
    }

    fun launchQrScanner(mode: String) {
        val granted = ContextCompat.checkSelfPermission(context, Manifest.permission.CAMERA) ==
            PackageManager.PERMISSION_GRANTED
        if (granted) {
            activeScannerMode = mode
        } else {
            pendingCameraMode = mode
            cameraPermissionLauncher.launch(Manifest.permission.CAMERA)
        }
    }

    fun parseWebQrLink(raw: String): Pair<String, Boolean>? {
        val uri = runCatching { Uri.parse(raw.trim()) }.getOrNull() ?: return null
        if (!uri.scheme.equals("leverdevice", ignoreCase = true) || !uri.host.equals("web-auth", ignoreCase = true)) {
            return null
        }
        val id = uri.getQueryParameter("id").orEmpty()
        val dev = uri.getQueryParameter("dev").orEmpty()
        val pub = uri.getQueryParameter("pub").orEmpty()
        if (id.isBlank() || dev.isBlank() || pub.isBlank()) return null
        val plat = uri.getQueryParameter("plat")?.trim().orEmpty()
        val isWeb = plat.isEmpty() || plat == "web_ephemeral"
        val name = uri.getQueryParameter("name")?.trim().orEmpty().ifBlank { if (isWeb) "Web Browser" else "Lever" }
        return name to isWeb
    }

    fun isCloudInviteLink(raw: String): Boolean {
        val uri = runCatching { Uri.parse(raw.trim()) }.getOrNull() ?: return false
        if (!uri.scheme.equals("leverdevice", ignoreCase = true) || !uri.host.equals("cloud-invite", ignoreCase = true)) {
            return false
        }
        return !uri.getQueryParameter("id").isNullOrBlank() && !uri.getQueryParameter("k").isNullOrBlank()
    }

    // Standalone blind relay form
    var relayEnabled by remember { mutableStateOf(false) }
    var relayEndpoint by remember { mutableStateOf("") }
    var relayQuicPort by remember { mutableStateOf("") }
    var relaySecret by remember { mutableStateOf("") }
    var relayTlsPin by remember { mutableStateOf("") }
    var relayFormLoaded by remember { mutableStateOf(false) }

    suspend fun loadProviders(cpOverride: String = controlPlaneInput) {
        val cp = cpOverride.trim()
        val path = if (cp.isNotEmpty()) {
            "/native/cloud/providers?controlPlaneUrl=${URLEncoder.encode(cp, "UTF-8")}"
        } else {
            "/native/cloud/providers"
        }
        runCatching { LeverBridge.request<CloudAuthProvidersResponse>("GET", path) }
            .onSuccess { res ->
                authProviders = res.oauth.filter { it.webFlow }
            }
    }

    suspend fun loadAll() {
        var cpForProviders = controlPlaneInput
        runCatching { LeverBridge.request<CloudStatusResponse>("GET", "/native/cloud/status") }
            .onSuccess { st ->
                cloudStatus = st
                if (controlPlaneInput.isBlank() && st.controlPlaneUrl.isNotBlank()) {
                    controlPlaneInput = st.controlPlaneUrl
                    cpForProviders = st.controlPlaneUrl
                }
            }
        loadProviders(cpForProviders)
        runCatching { LeverBridge.request<RelayConfigStatus>("GET", "/native/relay/config") }
            .onSuccess { rs ->
                relayStatus = rs
                if (!relayFormLoaded) {
                    relayEnabled = rs.enabled
                    relayEndpoint = rs.endpoint
                    relayQuicPort = if (rs.quicPort > 0) rs.quicPort.toString() else ""
                    relayTlsPin = rs.tlsPin
                    relayFormLoaded = true
                }
            }
    }

    fun startOAuth(providerId: String, intent: String) {
        scope.launch {
            busy = true
            activeOAuthProvider = providerId
            errorText = null
            bannerText = null
            val body = LeverJson.encodeToString(buildJsonObject {
                put("provider", providerId)
                put("intent", intent)
                if (intent == "login" && controlPlaneInput.trim().isNotEmpty()) {
                    put("controlPlaneUrl", controlPlaneInput.trim())
                }
            })
            runCatching { LeverBridge.request<CloudOAuthStartResponse>("POST", "/native/cloud/oauth/start", body) }
                .onSuccess { started ->
                    val uri = Uri.parse(started.authUrl)
                    val launched = runCatching {
                        CustomTabsIntent.Builder().setShowTitle(true).build().launchUrl(context, uri)
                        true
                    }.getOrElse { false }
                    if (!launched) {
                        runCatching {
                            context.startActivity(Intent(Intent.ACTION_VIEW, uri))
                        }.onFailure {
                            errorText = it.message ?: L("无法打开系统浏览器", "Unable to open browser")
                        }
                    }
                }
                .onFailure { errorText = it.message }
            busy = false
            activeOAuthProvider = null
        }
    }

    LaunchedEffect(Unit) {
        loadAll()
    }

    LaunchedEffect(pendingOAuth) {
        val cb = pendingOAuth ?: return@LaunchedEffect
        store.consumePendingOAuthCallback()
        if (!cb.error.isNullOrBlank()) {
            errorText = cb.error
            return@LaunchedEffect
        }
        val code = cb.code.orEmpty()
        if (code.isBlank()) {
            errorText = L("授权回调缺少一次性授权码", "Authorization callback missing code")
            return@LaunchedEffect
        }
        busy = true
        activeOAuthProvider = cb.provider
        errorText = null
        bannerText = null
        val body = LeverJson.encodeToString(buildJsonObject {
            put("code", code)
            if (!cb.state.isNullOrBlank()) put("loginId", cb.state)
            put("deviceName", Build.MODEL.orEmpty().ifBlank { "Android" })
        })
        runCatching { LeverBridge.request<CloudVerifyResponse>("POST", "/native/cloud/oauth/exchange", body) }
            .onSuccess { res ->
                if (res.intent == "link" || cb.intent == "link") {
                    val label = cloudProviderLabel(res.provider.ifBlank { cb.provider.orEmpty() })
                    bannerText = L("已关联 $label 登录", "Linked $label")
                    LeverHaptics.confirm(view)
                    loadAll()
                } else {
                    bannerText = L("已登录 Lever Cloud", "Signed in to Lever Cloud")
                    LeverHaptics.confirm(view)
                    loadAll()
                    store.reloadAfterCloudOrRelayChange()
                    if (dismissOnPair && store.state.value.isPaired) {
                        onDismiss()
                    }
                }
            }
            .onFailure { errorText = it.message }
        busy = false
        activeOAuthProvider = null
    }

    LaunchedEffect(showInviteQrDialog, activeInviteId) {
        val id = activeInviteId
        if (!showInviteQrDialog || id.isNullOrBlank()) return@LaunchedEffect
        while (showInviteQrDialog && activeInviteId == id) {
            delay(1200)
            if (!showInviteQrDialog || activeInviteId != id) break
            val body = LeverJson.encodeToString(buildJsonObject { put("inviteId", id) })
            val res = runCatching { LeverBridge.request<CloudInvitePollResponse>("POST", "/native/cloud/invite/poll", body) }
            res.onSuccess { polled ->
                if (polled.status == "approved") {
                    val label = polled.device?.name?.takeIf { it.isNotBlank() } ?: L("新设备", "New Device")
                    activeInviteId = null
                    showInviteQrDialog = false
                    bannerText = L("已添加并背书「$label」", "Added & endorsed \"$label\"")
                    LeverHaptics.confirm(view)
                    loadAll()
                } else if (polled.status == "expired" || polled.status == "consumed") {
                    activeInviteId = null
                    activeInviteExpired = true
                }
            }.onFailure {
                activeInviteId = null
                activeInviteExpired = true
                errorText = it.message
            }
        }
    }

    fun startInviteQr() {
        scope.launch {
            activeInviteExpired = false
            activeInviteLink = ""
            activeInviteId = null
            showInviteQrDialog = true
            errorText = null
            val body = LeverJson.encodeToString(buildJsonObject {
                put("deviceName", Build.MODEL.orEmpty().ifBlank { "Android" })
            })
            runCatching { LeverBridge.request<CloudInviteStartResponse>("POST", "/native/cloud/invite/start", body) }
                .onSuccess { started ->
                    activeInviteId = started.inviteId
                    activeInviteLink = started.qrLink
                }
                .onFailure {
                    activeInviteExpired = true
                    errorText = it.message
                }
        }
    }

    fun closeInviteQrDialog() {
        val id = activeInviteId
        showInviteQrDialog = false
        activeInviteId = null
        activeInviteExpired = false
        if (!id.isNullOrBlank()) {
            scope.launch {
                val body = LeverJson.encodeToString(buildJsonObject { put("inviteId", id) })
                runCatching { LeverBridge.requestVoid("POST", "/native/cloud/invite/cancel", body) }
            }
        }
    }

    fun joinCloudInvite(qrLink: String) {
        scope.launch {
            busy = true; errorText = null; bannerText = null
            val body = LeverJson.encodeToString(buildJsonObject {
                put("qrLink", qrLink.trim())
                put("deviceName", Build.MODEL.orEmpty().ifBlank { "Android" })
            })
            runCatching { LeverBridge.requestVoid("POST", "/native/cloud/invite/join", body) }
                .onSuccess {
                    LeverHaptics.confirm(view)
                    bannerText = L("已扫码加入账号并完成端到端背书", "Joined account and endorsed")
                    loadAll()
                    store.reloadAfterCloudOrRelayChange()
                    if (dismissOnPair && store.state.value.isPaired) {
                        onDismiss()
                    }
                }
                .onFailure {
                    LeverHaptics.reject(view)
                    errorText = it.message
                }
            busy = false
        }
    }

    val fieldColors = OutlinedTextFieldDefaults.colors(
        focusedBorderColor = colors.inkPrimary,
        unfocusedBorderColor = colors.hairlineStrong,
        focusedTextColor = colors.inkPrimary,
        unfocusedTextColor = colors.inkPrimary,
    )

    val scannerMode = activeScannerMode
    if (scannerMode != null) {
        QrScannerFullScreen(
            onClose = { activeScannerMode = null },
            hint = if (scannerMode == "join") {
                L("对准已登录电脑或手机上「生成添加二维码」显示的二维码", "Align the device invite QR code from a signed-in Lever device")
            } else {
                L("对准新电脑或网页版 Lever 显示的登录二维码", "Align the login QR code shown on Lever Desktop or Web")
            },
            validator = { text ->
                if (scannerMode == "join") isCloudInviteLink(text) else parseWebQrLink(text) != null
            },
            onScanned = { scanned ->
                activeScannerMode = null
                LeverHaptics.confirm(view)
                if (scannerMode == "join") {
                    joinCloudInvite(scanned)
                } else {
                    val parsed = parseWebQrLink(scanned)
                    if (parsed != null) {
                        pendingApproveQrLink = scanned
                        pendingApproveQrName = parsed.first
                        pendingApproveQrIsWeb = parsed.second
                    } else {
                        errorText = L("未识别到有效的扫码登录二维码", "Invalid login QR code")
                    }
                }
            },
        )
        return
    }

    ModalBottomSheet(onDismissRequest = onDismiss, containerColor = colors.canvas) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .verticalScroll(rememberScrollState())
                .padding(horizontal = 16.dp)
                .padding(bottom = 36.dp),
            verticalArrangement = Arrangement.spacedBy(14.dp),
        ) {
            Text(
                text = L("Lever Cloud 与独立盲中继", "Lever Cloud & Blind Relay"),
                style = MaterialTheme.typography.titleMedium,
                color = colors.inkPrimary,
            )

            if (!bannerText.isNullOrBlank()) {
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(12.dp))
                        .background(colors.surface)
                        .border(0.5.dp, colors.hairline, RoundedCornerShape(12.dp))
                        .padding(horizontal = 12.dp, vertical = 10.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    Icon(Icons.Outlined.CheckCircle, contentDescription = null, tint = colors.runningEmerald, modifier = Modifier.size(18.dp))
                    Text(bannerText!!, style = MaterialTheme.typography.bodySmall, color = colors.inkPrimary)
                }
            }

            if (!errorText.isNullOrBlank()) {
                Text(
                    text = errorText!!,
                    style = MaterialTheme.typography.bodySmall,
                    color = colors.unreadRed,
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(10.dp))
                        .background(colors.unreadRed.copy(alpha = 0.08f))
                        .padding(horizontal = 12.dp, vertical = 9.dp),
                )
            }

            // 1. Lever Cloud Card
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(14.dp))
                    .background(colors.surface)
                    .border(0.5.dp, colors.hairline, RoundedCornerShape(14.dp))
                    .padding(14.dp),
                verticalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                Text("Lever Cloud", style = MaterialTheme.typography.titleSmall, color = colors.inkPrimary)

                val st = cloudStatus
                if (st != null && st.signedIn) {
                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.SpaceBetween,
                    ) {
                        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                            Box(
                                modifier = Modifier
                                    .size(8.dp)
                                    .clip(CircleShape)
                                    .background(if (st.endorsed) colors.runningEmerald else colors.approvalAmber),
                            )
                            Text(st.email.ifBlank { "Lever Cloud" }, style = MaterialTheme.typography.bodyMedium, fontWeight = FontWeight.SemiBold, color = colors.inkPrimary)
                        }
                        st.entitlements?.plan?.takeIf { it.isNotBlank() }?.let { plan ->
                            Text(
                                text = plan.uppercase(Locale.US),
                                fontSize = 11.sp,
                                fontWeight = FontWeight.SemiBold,
                                color = colors.inkPrimary,
                                modifier = Modifier
                                    .clip(RoundedCornerShape(999.dp))
                                    .background(colors.surfaceInset)
                                    .padding(horizontal = 8.dp, vertical = 2.dp),
                            )
                        }
                    }

                    val subText = if (!st.endorsed) {
                        L("等待已背书设备批准背书；若旧设备已全部丢失，可重置设备信任。", "Waiting for endorsement from an existing trusted device, or reset device trust if all old devices are lost.")
                    } else {
                        val roleLabel = if (st.isRoot) L("根设备", "Root") else L("已背书", "Endorsed")
                        val ent = st.entitlements
                        if (ent != null && ent.monthlyRelayBytes > 0) {
                            val used = ent.usedBytesIn + ent.usedBytesOut
                            "$roleLabel · ${L("本月流量", "Monthly")} ${formatCloudBytes(used)} / ${formatCloudBytes(ent.monthlyRelayBytes)}"
                        } else {
                            roleLabel
                        }
                    }
                    Text(subText, style = MaterialTheme.typography.bodySmall, color = colors.inkSecondary)

                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        horizontalArrangement = Arrangement.spacedBy(8.dp),
                    ) {
                        Button(
                            enabled = !busy,
                            onClick = {
                                scope.launch {
                                    busy = true; errorText = null; bannerText = null
                                    runCatching { LeverBridge.request<CloudSyncResponse>("POST", "/native/cloud/sync") }
                                        .onSuccess { res ->
                                            loadAll()
                                            store.reloadAfterCloudOrRelayChange()
                                            bannerText = if (res.syncedHosts > 0) {
                                                L("已同步 ${res.syncedHosts} 台云端主机", "Synced ${res.syncedHosts} cloud host(s)")
                                            } else {
                                                L("已刷新云端设备状态", "Cloud devices refreshed")
                                            }
                                            if (dismissOnPair && store.state.value.isPaired) {
                                                onDismiss()
                                            }
                                        }
                                        .onFailure { errorText = it.message }
                                    busy = false
                                }
                            },
                            modifier = Modifier.weight(1f),
                        ) {
                            Text(L("同步设备", "Sync Devices"))
                        }
                        OutlinedButton(
                            enabled = !busy,
                            onClick = {
                                scope.launch {
                                    busy = true; errorText = null; bannerText = null
                                    runCatching { LeverBridge.requestVoid("POST", "/native/cloud/logout") }
                                        .onSuccess {
                                            bannerText = L("已退出 Lever Cloud", "Signed out")
                                            loadAll()
                                            store.reloadAfterCloudOrRelayChange()
                                        }
                                        .onFailure { errorText = it.message }
                                    busy = false
                                }
                            },
                        ) {
                            Text(L("退出", "Sign Out"))
                        }
                    }

                    if (st.endorsed) {
                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            horizontalArrangement = Arrangement.spacedBy(8.dp),
                        ) {
                            OutlinedButton(
                                enabled = !busy,
                                onClick = { startInviteQr() },
                                modifier = Modifier.weight(1f),
                                contentPadding = PaddingValues(horizontal = 8.dp, vertical = 8.dp),
                            ) {
                                Text(L("生成添加二维码", "Add Device QR"), fontSize = 12.5.sp, maxLines = 1)
                            }
                            OutlinedButton(
                                enabled = !busy,
                                onClick = { launchQrScanner("approve") },
                                modifier = Modifier.weight(1f),
                                contentPadding = PaddingValues(horizontal = 8.dp, vertical = 8.dp),
                            ) {
                                Text(L("扫码批准登录", "Scan to Approve"), fontSize = 12.5.sp, maxLines = 1)
                            }
                        }
                        TextButton(
                            enabled = !busy,
                            onClick = { showWebQrDialog = true },
                            contentPadding = PaddingValues(horizontal = 4.dp, vertical = 0.dp),
                        ) {
                            Text(
                                L("或手动粘贴扫码登录链接", "Or paste login QR link manually"),
                                style = MaterialTheme.typography.labelMedium,
                                color = colors.inkSecondary,
                            )
                        }
                    } else {
                        OutlinedButton(
                            enabled = !busy,
                            onClick = { showResetRootDialog = true },
                            modifier = Modifier.fillMaxWidth(),
                        ) {
                            Text(L("重置设备信任（设为新根设备）", "Reset Device Trust (Set as Root)"))
                        }
                    }

                    val activeDevices = st.devices.filter { it.revokedAt.isNullOrBlank() }
                    if (activeDevices.isNotEmpty()) {
                        HorizontalDivider(color = colors.hairline, thickness = 0.5.dp)
                        Text(
                            L("云端设备 (${activeDevices.size})", "Cloud Devices (${activeDevices.size})"),
                            style = MaterialTheme.typography.labelMedium,
                            color = colors.inkSecondary,
                        )
                        activeDevices.forEach { dev ->
                            Row(
                                modifier = Modifier.fillMaxWidth().padding(vertical = 4.dp),
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.SpaceBetween,
                            ) {
                                Row(
                                    verticalAlignment = Alignment.CenterVertically,
                                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                                    modifier = Modifier.weight(1f),
                                ) {
                                    Box(
                                        modifier = Modifier
                                            .size(7.dp)
                                            .clip(CircleShape)
                                            .background(if (dev.online) colors.runningEmerald else colors.inkTertiary),
                                    )
                                    Column {
                                        val tags = buildList {
                                            if (dev.current) add(L("本机", "This"))
                                            if (dev.isRoot) add(L("根设备", "Root"))
                                        }.joinToString(" · ")
                                        Text(
                                            text = dev.name.ifBlank { dev.id.take(8) } + if (tags.isNotEmpty()) " ($tags)" else "",
                                            style = MaterialTheme.typography.bodyMedium,
                                            color = colors.inkPrimary,
                                        )
                                        Text(
                                            text = "${dev.platform} · ${dev.role} · ${if (dev.verifiedEndorsed) L("已背书", "Endorsed") else L("待背书", "Pending")}",
                                            style = MaterialTheme.typography.bodySmall,
                                            color = colors.inkTertiary,
                                        )
                                    }
                                }
                                Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                                    if (!dev.verifiedEndorsed && st.endorsed) {
                                        Text(
                                            text = L("背书", "Endorse"),
                                            fontSize = 12.sp,
                                            fontWeight = FontWeight.SemiBold,
                                            color = colors.userBubbleInk,
                                            modifier = Modifier
                                                .clip(RoundedCornerShape(8.dp))
                                                .background(colors.userBubbleBg)
                                                .iosPressClickable(enabled = !busy) {
                                                    scope.launch {
                                                        busy = true; errorText = null; bannerText = null
                                                        val body = LeverJson.encodeToString(buildJsonObject { put("targetDeviceId", dev.id) })
                                                        runCatching { LeverBridge.requestVoid("POST", "/native/cloud/endorse", body) }
                                                            .onSuccess {
                                                                bannerText = L("已为该设备签发背书", "Device endorsed")
                                                                loadAll()
                                                                store.reloadAfterCloudOrRelayChange()
                                                            }
                                                            .onFailure { errorText = it.message }
                                                        busy = false
                                                    }
                                                }
                                                .padding(horizontal = 10.dp, vertical = 5.dp),
                                        )
                                    }
                                    if (!dev.current) {
                                        Text(
                                            text = L("吊销", "Revoke"),
                                            fontSize = 12.sp,
                                            color = colors.unreadRed,
                                            modifier = Modifier
                                                .clip(RoundedCornerShape(8.dp))
                                                .background(colors.surfaceInset)
                                                .iosPressClickable(enabled = !busy) {
                                                    scope.launch {
                                                        busy = true; errorText = null; bannerText = null
                                                        runCatching { LeverBridge.requestVoid("DELETE", "/native/cloud/devices/${dev.id}") }
                                                            .onSuccess {
                                                                bannerText = L("已吊销该设备并断开中继", "Device revoked")
                                                                loadAll()
                                                                store.reloadAfterCloudOrRelayChange()
                                                            }
                                                            .onFailure { errorText = it.message }
                                                        busy = false
                                                    }
                                                }
                                                .padding(horizontal = 9.dp, vertical = 5.dp),
                                        )
                                    }
                                }
                            }
                        }
                    }

                    val linkedIds = st.identities
                    val linkedSet = linkedIds.map { it.provider }.toSet()
                    val linkable = authProviders.filter { !linkedSet.contains(it.id) }
                    if (linkedIds.isNotEmpty() || linkable.isNotEmpty()) {
                        HorizontalDivider(color = colors.hairline, thickness = 0.5.dp)
                        Text(
                            L("已关联登录方式", "Linked Sign-In Methods"),
                            style = MaterialTheme.typography.labelMedium,
                            color = colors.inkSecondary,
                        )
                        linkedIds.forEach { identity ->
                            Row(
                                modifier = Modifier.fillMaxWidth().padding(vertical = 3.dp),
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.SpaceBetween,
                            ) {
                                Column(modifier = Modifier.weight(1f)) {
                                    Text(
                                        text = cloudProviderLabel(identity.provider),
                                        style = MaterialTheme.typography.bodyMedium,
                                        color = colors.inkPrimary,
                                    )
                                    if (identity.email.isNotBlank()) {
                                        Text(
                                            text = identity.email,
                                            style = MaterialTheme.typography.bodySmall,
                                            color = colors.inkTertiary,
                                        )
                                    }
                                }
                                if (linkedIds.size > 1) {
                                    Text(
                                        text = L("解绑", "Unlink"),
                                        fontSize = 12.sp,
                                        color = colors.unreadRed,
                                        modifier = Modifier
                                            .clip(RoundedCornerShape(8.dp))
                                            .background(colors.surfaceInset)
                                            .iosPressClickable(enabled = !busy) {
                                                scope.launch {
                                                    busy = true; errorText = null; bannerText = null
                                                    runCatching { LeverBridge.requestVoid("DELETE", "/native/cloud/identities/${identity.provider}") }
                                                        .onSuccess {
                                                            bannerText = L("已解绑 ${cloudProviderLabel(identity.provider)} 登录", "Unlinked ${cloudProviderLabel(identity.provider)}")
                                                            loadAll()
                                                        }
                                                        .onFailure { errorText = it.message }
                                                    busy = false
                                                }
                                            }
                                            .padding(horizontal = 9.dp, vertical = 5.dp),
                                    )
                                }
                            }
                        }
                        if (linkable.isNotEmpty()) {
                            Row(
                                modifier = Modifier.fillMaxWidth(),
                                horizontalArrangement = Arrangement.spacedBy(8.dp),
                            ) {
                                linkable.forEach { p ->
                                    OutlinedButton(
                                        enabled = !busy,
                                        onClick = { startOAuth(p.id, "link") },
                                        modifier = Modifier.weight(1f),
                                        contentPadding = PaddingValues(horizontal = 8.dp, vertical = 8.dp),
                                    ) {
                                        Text(
                                            text = L("关联 ${cloudProviderLabel(p.id)}", "Link ${cloudProviderLabel(p.id)}"),
                                            fontSize = 12.sp,
                                            maxLines = 1,
                                        )
                                    }
                                }
                            }
                        }
                    }

                    HorizontalDivider(color = colors.hairline, thickness = 0.5.dp)
                    TextButton(
                        enabled = !busy,
                        onClick = { showDeleteDialog = true },
                    ) {
                        Text(L("注销 Lever Cloud 账号", "Delete Cloud Account"), color = colors.unreadRed)
                    }
                } else {
                    Text(
                        text = if (authProviders.isEmpty()) {
                            L("扫码加入已有账号或使用邮箱验证码登录，自动发现名下电脑并启用加密推送。", "Scan an invite QR from a signed-in device or sign in with email OTP.")
                        } else {
                            L("扫码加入已有账号、第三方一键登录或邮箱验证码登录，自动发现名下电脑并启用加密推送。", "Scan an invite QR from a signed-in device, or sign in with Google, GitHub, Apple, or email OTP.")
                        },
                        style = MaterialTheme.typography.bodySmall,
                        color = colors.inkSecondary,
                    )
                    Button(
                        enabled = !busy,
                        onClick = { launchQrScanner("join") },
                        modifier = Modifier.fillMaxWidth().height(44.dp),
                        shape = RoundedCornerShape(10.dp),
                    ) {
                        Icon(Icons.Outlined.QrCodeScanner, contentDescription = null, modifier = Modifier.size(18.dp))
                        Spacer(Modifier.width(8.dp))
                        Text(L("扫码加入已有账号（一步登录+背书）", "Scan QR to Join Account"))
                    }
                    if (authProviders.isNotEmpty()) {
                        Column(
                            modifier = Modifier.fillMaxWidth(),
                            verticalArrangement = Arrangement.spacedBy(8.dp),
                        ) {
                            authProviders.forEach { provider ->
                                OutlinedButton(
                                    enabled = !busy,
                                    onClick = { startOAuth(provider.id, "login") },
                                    modifier = Modifier.fillMaxWidth().height(44.dp),
                                    shape = RoundedCornerShape(10.dp),
                                ) {
                                    if (activeOAuthProvider == provider.id) {
                                        CircularProgressIndicator(
                                            modifier = Modifier.size(16.dp),
                                            strokeWidth = 2.dp,
                                            color = colors.inkPrimary,
                                        )
                                        Spacer(Modifier.width(8.dp))
                                    }
                                    Text(
                                        text = L("使用 ${cloudProviderLabel(provider.id)} 登录", "Continue with ${cloudProviderLabel(provider.id)}"),
                                        color = colors.inkPrimary,
                                        fontWeight = FontWeight.Medium,
                                    )
                                }
                            }
                        }
                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(8.dp),
                        ) {
                            HorizontalDivider(modifier = Modifier.weight(1f), color = colors.hairline, thickness = 0.5.dp)
                            Text(L("或使用邮箱验证码", "Or continue with email"), style = MaterialTheme.typography.labelSmall, color = colors.inkTertiary)
                            HorizontalDivider(modifier = Modifier.weight(1f), color = colors.hairline, thickness = 0.5.dp)
                        }
                    }
                    OutlinedTextField(
                        value = emailInput,
                        onValueChange = { emailInput = it },
                        label = { Text(L("邮箱地址", "Email"), color = colors.inkSecondary) },
                        singleLine = true,
                        keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Email),
                        modifier = Modifier.fillMaxWidth(),
                        shape = RoundedCornerShape(10.dp),
                        colors = fieldColors,
                    )
                    if (otpSent) {
                        OutlinedTextField(
                            value = codeInput,
                            onValueChange = { codeInput = it },
                            label = { Text(L("6 位验证码", "6-digit Code"), color = colors.inkSecondary) },
                            singleLine = true,
                            keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Number),
                            modifier = Modifier.fillMaxWidth(),
                            shape = RoundedCornerShape(10.dp),
                            colors = fieldColors,
                        )
                        Row(horizontalArrangement = Arrangement.spacedBy(8.dp), modifier = Modifier.fillMaxWidth()) {
                            Button(
                                enabled = !busy && codeInput.trim().isNotEmpty(),
                                onClick = {
                                    scope.launch {
                                        busy = true; errorText = null; bannerText = null
                                        val body = LeverJson.encodeToString(buildJsonObject {
                                            put("email", emailInput.trim())
                                            put("code", codeInput.trim())
                                            put("deviceName", Build.MODEL.orEmpty().ifBlank { "Android" })
                                            if (controlPlaneInput.trim().isNotEmpty()) {
                                                put("controlPlaneUrl", controlPlaneInput.trim())
                                            }
                                        })
                                        runCatching { LeverBridge.request<CloudVerifyResponse>("POST", "/native/cloud/email/verify", body) }
                                            .onSuccess {
                                                otpSent = false
                                                codeInput = ""
                                                bannerText = L("已登录 Lever Cloud", "Signed in to Lever Cloud")
                                                LeverHaptics.confirm(view)
                                                loadAll()
                                                store.reloadAfterCloudOrRelayChange()
                                                if (dismissOnPair && store.state.value.isPaired) {
                                                    onDismiss()
                                                }
                                            }
                                            .onFailure { errorText = it.message }
                                        busy = false
                                    }
                                },
                                modifier = Modifier.weight(1f),
                            ) {
                                Text(L("验证并登录", "Verify & Sign In"))
                            }
                            TextButton(
                                enabled = !busy,
                                onClick = {
                                    scope.launch {
                                        busy = true; errorText = null
                                        val body = LeverJson.encodeToString(buildJsonObject {
                                            put("email", emailInput.trim())
                                            if (controlPlaneInput.trim().isNotEmpty()) put("controlPlaneUrl", controlPlaneInput.trim())
                                        })
                                        runCatching { LeverBridge.requestVoid("POST", "/native/cloud/email/start", body) }
                                            .onSuccess { bannerText = L("验证码已重新发送", "Code resent") }
                                            .onFailure { errorText = it.message }
                                        busy = false
                                    }
                                },
                            ) {
                                Text(L("重发", "Resend"), color = colors.inkSecondary)
                            }
                        }
                    } else {
                        Button(
                            enabled = !busy && emailInput.trim().isNotEmpty(),
                            onClick = {
                                scope.launch {
                                    busy = true; errorText = null; bannerText = null
                                    val body = LeverJson.encodeToString(buildJsonObject {
                                        put("email", emailInput.trim())
                                        if (controlPlaneInput.trim().isNotEmpty()) put("controlPlaneUrl", controlPlaneInput.trim())
                                    })
                                    runCatching { LeverBridge.requestVoid("POST", "/native/cloud/email/start", body) }
                                        .onSuccess {
                                            otpSent = true
                                            bannerText = L("验证码已发送到邮箱", "Verification code sent")
                                        }
                                        .onFailure { errorText = it.message }
                                    busy = false
                                }
                            },
                            modifier = Modifier.fillMaxWidth(),
                        ) {
                            Text(L("发送验证码", "Send Code"))
                        }
                    }

                    Text(
                        text = if (showAdvancedCloud) L("隐藏控制面地址", "Hide Control Plane URL") else L("自定义控制面地址（可选）", "Custom Control Plane URL"),
                        style = MaterialTheme.typography.bodySmall,
                        color = colors.inkSecondary,
                        modifier = Modifier.iosPressClickable { showAdvancedCloud = !showAdvancedCloud },
                    )
                    if (showAdvancedCloud) {
                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            horizontalArrangement = Arrangement.spacedBy(8.dp),
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            OutlinedTextField(
                                value = controlPlaneInput,
                                onValueChange = { controlPlaneInput = it },
                                placeholder = { Text("https://api.lever.wang", color = colors.inkTertiary) },
                                singleLine = true,
                                modifier = Modifier.weight(1f),
                                shape = RoundedCornerShape(10.dp),
                                colors = fieldColors,
                            )
                            TextButton(
                                enabled = !busy,
                                onClick = { scope.launch { loadProviders(controlPlaneInput) } },
                            ) {
                                Text(L("刷新", "Refresh"), color = colors.inkSecondary)
                            }
                        }
                    }
                }
            }

            // 2. Standalone Self-Hosted Blind Relay Card
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(14.dp))
                    .background(colors.surface)
                    .border(0.5.dp, colors.hairline, RoundedCornerShape(14.dp))
                    .padding(14.dp),
                verticalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Column(modifier = Modifier.weight(1f)) {
                        Text(L("独立盲中继（自部署 lever-relay）", "Standalone Blind Relay"), style = MaterialTheme.typography.titleSmall, color = colors.inkPrimary)
                        Text(L("无需账号与数据库，端到端加密转发", "Zero-account stateless E2EE relay"), style = MaterialTheme.typography.bodySmall, color = colors.inkTertiary)
                    }
                    Switch(
                        checked = relayEnabled,
                        onCheckedChange = { relayEnabled = it },
                    )
                }

                if (relayEnabled) {
                    OutlinedTextField(
                        value = relayEndpoint,
                        onValueChange = { relayEndpoint = it },
                        label = { Text(L("中继地址（HTTPS）", "Relay URL (HTTPS)"), color = colors.inkSecondary) },
                        placeholder = { Text("https://relay.example.com", color = colors.inkTertiary) },
                        singleLine = true,
                        modifier = Modifier.fillMaxWidth(),
                        shape = RoundedCornerShape(10.dp),
                        colors = fieldColors,
                    )
                    OutlinedTextField(
                        value = relayQuicPort,
                        onValueChange = { relayQuicPort = it },
                        label = { Text(L("QUIC UDP 端口（可选）", "QUIC UDP Port (Optional)"), color = colors.inkSecondary) },
                        placeholder = { Text("443", color = colors.inkTertiary) },
                        singleLine = true,
                        keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Number),
                        modifier = Modifier.fillMaxWidth(),
                        shape = RoundedCornerShape(10.dp),
                        colors = fieldColors,
                    )
                    OutlinedTextField(
                        value = relaySecret,
                        onValueChange = { relaySecret = it },
                        label = {
                            Text(
                                if (relayStatus?.hasSecret == true) L("接入密钥（已保存，留空不变）", "Secret (saved; leave blank to keep)")
                                else L("接入密钥 RELAY_SECRET", "Relay Secret"),
                                color = colors.inkSecondary,
                            )
                        },
                        singleLine = true,
                        visualTransformation = PasswordVisualTransformation(),
                        modifier = Modifier.fillMaxWidth(),
                        shape = RoundedCornerShape(10.dp),
                        colors = fieldColors,
                    )
                    OutlinedTextField(
                        value = relayTlsPin,
                        onValueChange = { relayTlsPin = it },
                        label = { Text(L("自签证书 TLS SPKI 指纹（可选）", "Self-Signed TLS SPKI Pin (Optional)"), color = colors.inkSecondary) },
                        placeholder = { Text("sha256:...", color = colors.inkTertiary) },
                        singleLine = true,
                        modifier = Modifier.fillMaxWidth(),
                        shape = RoundedCornerShape(10.dp),
                        colors = fieldColors,
                    )
                }

                Button(
                    enabled = !busy && (!relayEnabled || (relayEndpoint.trim().isNotEmpty() && (relaySecret.trim().isNotEmpty() || relayStatus?.hasSecret == true))),
                    onClick = {
                        scope.launch {
                            busy = true; errorText = null; bannerText = null
                            val portVal = relayQuicPort.trim().toIntOrNull() ?: 0
                            val body = LeverJson.encodeToString(buildJsonObject {
                                put("enabled", relayEnabled)
                                put("endpoint", relayEndpoint.trim())
                                put("quicPort", portVal)
                                put("secret", relaySecret.trim())
                                put("tlsPin", relayTlsPin.trim())
                            })
                            runCatching { LeverBridge.requestVoid("PUT", "/native/relay/config", body) }
                                .onSuccess {
                                    relaySecret = ""
                                    bannerText = if (relayEnabled) L("独立盲中继配置已保存", "Standalone relay saved") else L("已关闭独立盲中继", "Standalone relay disabled")
                                    LeverHaptics.confirm(view)
                                    loadAll()
                                    store.reloadAfterCloudOrRelayChange()
                                }
                                .onFailure { errorText = it.message }
                            busy = false
                        }
                    },
                    modifier = Modifier.fillMaxWidth(),
                ) {
                    Text(if (relayEnabled) L("保存并应用盲中继", "Save & Apply Relay") else L("保存关闭状态", "Save Disabled State"))
                }
            }
        }
    }

    if (showResetRootDialog) {
        AlertDialog(
            onDismissRequest = { showResetRootDialog = false },
            containerColor = colors.surface,
            title = { Text(L("重置设备信任并设为新根设备？", "Reset Device Trust?"), color = colors.inkPrimary) },
            text = {
                Text(
                    L("若所有旧设备已丢失，此操作将吊销账号下全部旧设备与会话并立即断开旧中继，仅保留本机作为新根设备。账号与订阅不受影响。", "Revokes all previous devices and sessions, disconnects old relays, and sets this device as the new root. Your account and subscription are unaffected."),
                    style = MaterialTheme.typography.bodySmall,
                    color = colors.inkSecondary,
                )
            },
            confirmButton = {
                TextButton(
                    enabled = !busy,
                    onClick = {
                        showResetRootDialog = false
                        scope.launch {
                            busy = true; errorText = null; bannerText = null
                            val body = LeverJson.encodeToString(buildJsonObject {
                                put("deviceName", Build.MODEL.orEmpty().ifBlank { "Android" })
                            })
                            runCatching { LeverBridge.requestVoid("POST", "/native/cloud/reset-root", body) }
                                .onSuccess {
                                    LeverHaptics.confirm(view)
                                    bannerText = L("已重置设备信任并将本机设为新根设备", "Reset device trust and set as new root")
                                    loadAll()
                                    store.reloadAfterCloudOrRelayChange()
                                }
                                .onFailure { errorText = it.message }
                            busy = false
                        }
                    },
                ) {
                    Text(L("确认重置并接管", "Reset & Take Over"), color = colors.unreadRed)
                }
            },
            dismissButton = {
                TextButton(onClick = { showResetRootDialog = false }) {
                    Text(L("取消", "Cancel"), color = colors.inkSecondary)
                }
            },
        )
    }

    if (showInviteQrDialog) {
        val qrBitmap = remember(activeInviteLink) {
            if (activeInviteLink.isNotBlank()) generateQrImageBitmap(activeInviteLink, 512) else null
        }
        AlertDialog(
            onDismissRequest = { closeInviteQrDialog() },
            containerColor = colors.surface,
            title = { Text(L("扫码添加新设备", "Add New Device"), color = colors.inkPrimary) },
            text = {
                Column(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalAlignment = Alignment.CenterHorizontally,
                    verticalArrangement = Arrangement.spacedBy(12.dp),
                ) {
                    Text(
                        L("用新手机或新电脑扫描此二维码（或复制链接），一步完成登录与端到端背书。保持此弹窗打开直至完成。", "Scan with your new device to sign in and endorse in one step. Keep this dialog open until finished."),
                        style = MaterialTheme.typography.bodySmall,
                        color = colors.inkSecondary,
                        textAlign = TextAlign.Center,
                    )
                    if (activeInviteExpired) {
                        Text(L("二维码已过期，请重新生成", "QR code expired"), style = MaterialTheme.typography.bodySmall, color = colors.inkSecondary)
                        OutlinedButton(onClick = { startInviteQr() }) {
                            Text(L("重新生成", "Regenerate"))
                        }
                    } else if (qrBitmap != null) {
                        Box(
                            modifier = Modifier
                                .clip(RoundedCornerShape(14.dp))
                                .background(Color.White)
                                .padding(12.dp),
                        ) {
                            Image(
                                bitmap = qrBitmap,
                                contentDescription = L("设备邀请二维码", "Device invite QR code"),
                                modifier = Modifier.size(196.dp),
                            )
                        }
                        Text(
                            L("等待新设备扫码加入（5 分钟内有效）…", "Waiting for new device (valid 5 min)…"),
                            style = MaterialTheme.typography.labelSmall,
                            color = colors.inkTertiary,
                        )
                    } else {
                        CircularProgressIndicator(modifier = Modifier.size(28.dp), strokeWidth = 2.dp, color = colors.inkPrimary)
                    }
                }
            },
            confirmButton = {
                if (activeInviteLink.isNotBlank() && !activeInviteExpired) {
                    TextButton(onClick = {
                        clipboard.setText(AnnotatedString(activeInviteLink))
                        LeverHaptics.confirm(view)
                        bannerText = L("已复制设备邀请链接", "Invite link copied")
                    }) {
                        Text(L("复制链接", "Copy Link"))
                    }
                }
            },
            dismissButton = {
                TextButton(onClick = { closeInviteQrDialog() }) {
                    Text(L("关闭", "Close"), color = colors.inkSecondary)
                }
            },
        )
    }

    val approveLink = pendingApproveQrLink
    if (approveLink != null) {
        AlertDialog(
            onDismissRequest = { pendingApproveQrLink = null },
            containerColor = colors.surface,
            title = {
                Text(
                    if (pendingApproveQrIsWeb) L("批准临时网页登录？", "Approve Temporary Web Login?")
                    else L("批准新设备登录并背书？", "Approve New Device Login?"),
                    color = colors.inkPrimary,
                )
            },
            text = {
                Text(
                    if (pendingApproveQrIsWeb) {
                        L("将为「$pendingApproveQrName」签发 7 天自动过期的临时端到端访问权限。", "Grants 7-day auto-expiring E2EE access to \"$pendingApproveQrName\".")
                    } else {
                        L("将允许「$pendingApproveQrName」登录你的 Lever Cloud 账号并自动签发端到端背书。", "Signs \"$pendingApproveQrName\" into your Lever Cloud account with E2EE endorsement.")
                    },
                    style = MaterialTheme.typography.bodySmall,
                    color = colors.inkSecondary,
                )
            },
            confirmButton = {
                TextButton(
                    enabled = !busy,
                    onClick = {
                        val isWeb = pendingApproveQrIsWeb
                        val targetName = pendingApproveQrName
                        pendingApproveQrLink = null
                        scope.launch {
                            busy = true; errorText = null; bannerText = null
                            val body = LeverJson.encodeToString(buildJsonObject { put("qrLink", approveLink) })
                            runCatching { LeverBridge.requestVoid("POST", "/native/cloud/web-qr/approve", body) }
                                .onSuccess {
                                    LeverHaptics.confirm(view)
                                    bannerText = if (isWeb) {
                                        L("已批准「$targetName」临时网页登录（7 天自动过期）", "Approved \"$targetName\" (7 days)")
                                    } else {
                                        L("已批准「$targetName」登录并完成端到端背书", "Approved & endorsed \"$targetName\"")
                                    }
                                    loadAll()
                                }
                                .onFailure { errorText = it.message }
                            busy = false
                        }
                    },
                ) {
                    Text(if (pendingApproveQrIsWeb) L("批准（7 天有效）", "Approve (7 days)") else L("批准并背书", "Approve & Endorse"))
                }
            },
            dismissButton = {
                TextButton(onClick = { pendingApproveQrLink = null }) {
                    Text(L("取消", "Cancel"), color = colors.inkSecondary)
                }
            },
        )
    }

    if (showWebQrDialog) {
        AlertDialog(
            onDismissRequest = { showWebQrDialog = false },
            containerColor = colors.surface,
            title = { Text(L("批准扫码登录链接", "Approve QR Login Link"), color = colors.inkPrimary) },
            text = {
                Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    Text(
                        L("粘贴新电脑或网页版 Lever 显示的登录链接，一步批准登录并签发端到端背书。", "Paste the login link from Lever Desktop or Web to approve sign-in and endorse."),
                        style = MaterialTheme.typography.bodySmall,
                        color = colors.inkSecondary,
                    )
                    OutlinedTextField(
                        value = webQrInput,
                        onValueChange = { webQrInput = it },
                        singleLine = true,
                        placeholder = { Text("leverdevice://web-auth?...", color = colors.inkTertiary) },
                        colors = fieldColors,
                    )
                }
            },
            confirmButton = {
                TextButton(
                    enabled = webQrInput.trim().isNotEmpty() && !busy,
                    onClick = {
                        val link = webQrInput.trim()
                        val parsed = parseWebQrLink(link)
                        showWebQrDialog = false
                        webQrInput = ""
                        scope.launch {
                            busy = true; errorText = null; bannerText = null
                            val body = LeverJson.encodeToString(buildJsonObject { put("qrLink", link) })
                            runCatching { LeverBridge.requestVoid("POST", "/native/cloud/web-qr/approve", body) }
                                .onSuccess {
                                    LeverHaptics.confirm(view)
                                    bannerText = if (parsed?.second != false) {
                                        L("已批准临时网页登录（7 天自动过期）", "Approved temporary web login (7 days)")
                                    } else {
                                        L("已批准新设备登录并完成端到端背书", "Approved & endorsed new device")
                                    }
                                    loadAll()
                                }
                                .onFailure { errorText = it.message }
                            busy = false
                        }
                    },
                ) {
                    Text(L("批准登录", "Approve"))
                }
            },
            dismissButton = {
                TextButton(onClick = { showWebQrDialog = false }) {
                    Text(L("取消", "Cancel"), color = colors.inkSecondary)
                }
            },
        )
    }

    if (showDeleteDialog) {
        AlertDialog(
            onDismissRequest = { showDeleteDialog = false },
            containerColor = colors.surface,
            title = { Text(L("确认注销 Lever Cloud 账号？", "Delete Lever Cloud Account?"), color = colors.inkPrimary) },
            text = {
                Text(
                    L("此操作不可撤销，会永久删除云端账号与背书记录并断开云中继，不会影响电脑本地数据。", "Permanently deletes your cloud account and disconnects cloud relays. Local computer data is unaffected."),
                    style = MaterialTheme.typography.bodySmall,
                    color = colors.inkSecondary,
                )
            },
            confirmButton = {
                TextButton(
                    onClick = {
                        showDeleteDialog = false
                        scope.launch {
                            busy = true; errorText = null; bannerText = null
                            runCatching { LeverBridge.requestVoid("DELETE", "/native/cloud/account") }
                                .onSuccess {
                                    bannerText = L("已注销 Lever Cloud 账号", "Cloud account deleted")
                                    loadAll()
                                    store.reloadAfterCloudOrRelayChange()
                                }
                                .onFailure { errorText = it.message }
                            busy = false
                        }
                    },
                ) {
                    Text(L("确认注销", "Delete"), color = colors.unreadRed)
                }
            },
            dismissButton = {
                TextButton(onClick = { showDeleteDialog = false }) {
                    Text(L("取消", "Cancel"), color = colors.inkSecondary)
                }
            },
        )
    }
}

private fun generateQrImageBitmap(content: String, sizePx: Int): ImageBitmap? = runCatching {
    val matrix = QRCodeWriter().encode(content, BarcodeFormat.QR_CODE, sizePx, sizePx)
    val bmp = Bitmap.createBitmap(sizePx, sizePx, Bitmap.Config.ARGB_8888)
    for (x in 0 until sizePx) {
        for (y in 0 until sizePx) {
            bmp.setPixel(x, y, if (matrix.get(x, y)) android.graphics.Color.BLACK else android.graphics.Color.WHITE)
        }
    }
    bmp.asImageBitmap()
}.getOrNull()

private fun cloudProviderLabel(provider: String): String = when (provider.lowercase(Locale.US)) {
    "google" -> "Google"
    "github" -> "GitHub"
    "apple" -> "Apple"
    "email" -> L("邮箱验证码", "Email OTP")
    else -> provider
}

private fun formatCloudBytes(bytes: Long): String {
    if (bytes <= 0L) return "0 B"
    val units = arrayOf("B", "KB", "MB", "GB", "TB")
    var v = bytes.toDouble()
    var i = 0
    while (v >= 1024.0 && i < units.lastIndex) {
        v /= 1024.0
        i++
    }
    return if (v >= 10.0 || i == 0) String.format(Locale.US, "%.0f %s", v, units[i])
    else String.format(Locale.US, "%.1f %s", v, units[i])
}
