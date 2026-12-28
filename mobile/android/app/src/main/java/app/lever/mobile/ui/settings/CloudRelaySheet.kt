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
import androidx.compose.ui.graphics.Brush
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
import androidx.compose.ui.text.style.TextOverflow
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
import kotlinx.serialization.json.putJsonObject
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
    val uiState by store.state.collectAsState()

    var cloudStatus by remember { mutableStateOf<CloudStatusResponse?>(uiState.cloudStatus) }
    var relayStatus by remember { mutableStateOf<RelayConfigStatus?>(uiState.relayConfigStatus) }
    var referralSummary by remember { mutableStateOf<CloudReferralSummary?>(null) }
    var referralClaimInput by remember { mutableStateOf("") }
    var claimingReferral by remember { mutableStateOf(false) }
    var authProviders by remember { mutableStateOf<List<CloudAuthProviderInfo>>(emptyList()) }
    var isLoadingInitial by remember { mutableStateOf(uiState.cloudStatus == null) }
    var showLoginSecurityDialog by remember { mutableStateOf(false) }
    var isLoadingSecurity by remember { mutableStateOf(false) }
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
    var deleteEmailInput by remember { mutableStateOf("") }
    var showEditProfileDialog by remember { mutableStateOf(false) }
    var profileNameInput by remember { mutableStateOf("") }
    var profileAvatarKind by remember { mutableStateOf("monogram") }
    var profileAvatarColor by remember { mutableStateOf("default") }
    var profileAvatarEmoji by remember { mutableStateOf("🦊") }
    var showChangeEmailDialog by remember { mutableStateOf(false) }
    var changeEmailInput by remember { mutableStateOf("") }
    var changeEmailCodeInput by remember { mutableStateOf("") }
    var changeEmailStep by remember { mutableStateOf(0) }
    var showReauthDialog by remember { mutableStateOf(false) }
    var reauthCodeSent by remember { mutableStateOf(false) }
    var reauthTargetEmail by remember { mutableStateOf("") }
    var reauthCodeInput by remember { mutableStateOf("") }
    var pendingReauthRetry by remember { mutableStateOf<(suspend () -> Unit)?>(null) }
    var activeScannerMode by remember { mutableStateOf<String?>(null) } // "join" | "approve"
    var pendingCameraMode by remember { mutableStateOf<String?>(null) }
    var showInviteQrDialog by remember { mutableStateOf(false) }
    var activeInviteId by remember { mutableStateOf<String?>(null) }
    var activeInviteLink by remember { mutableStateOf("") }
    var activeInviteExpired by remember { mutableStateOf(false) }
    var pendingApproveQrLink by remember { mutableStateOf<String?>(null) }
    var pendingApproveQrName by remember { mutableStateOf("") }
    var pendingApproveQrIsWeb by remember { mutableStateOf(true) }
    var pendingEndorseWebDevice by remember { mutableStateOf<CloudDeviceView?>(null) }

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
        val isWeb = plat.isEmpty() || plat == "web" || plat == "web_ephemeral"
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
        if (cloudStatus == null) {
            runCatching { LeverBridge.request<CloudStatusResponse>("GET", "/native/cloud/status?cached=1&scope=summary") }
                .onSuccess { st ->
                    cloudStatus = st
                    store.updateCachedCloudStatus(st)
                    if (controlPlaneInput.isBlank() && st.controlPlaneUrl.isNotBlank()) {
                        controlPlaneInput = st.controlPlaneUrl
                        cpForProviders = st.controlPlaneUrl
                    }
                }
        }
        runCatching { LeverBridge.request<CloudStatusResponse>("GET", "/native/cloud/status?scope=summary") }
            .onSuccess { st ->
                cloudStatus = st
                store.updateCachedCloudStatus(st)
                if (controlPlaneInput.isBlank() && st.controlPlaneUrl.isNotBlank()) {
                    controlPlaneInput = st.controlPlaneUrl
                    cpForProviders = st.controlPlaneUrl
                }
            }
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
        isLoadingInitial = false
        if (cloudStatus?.signedIn == true) {
            runCatching { LeverBridge.request<CloudReferralSummary>("GET", "/native/cloud/referrals") }
                .onSuccess { referralSummary = it }
        } else {
            referralSummary = null
            loadProviders(cpForProviders)
        }
    }

    suspend fun loadSecurityDetails() {
        isLoadingSecurity = true
        runCatching { LeverBridge.request<CloudStatusResponse>("GET", "/native/cloud/status?scope=security") }
            .onSuccess { st ->
                cloudStatus = st
                store.updateCachedCloudStatus(st)
            }
        loadProviders(controlPlaneInput)
        isLoadingSecurity = false
    }

    fun triggerReauth(retry: suspend () -> Unit) {
        pendingReauthRetry = retry
        reauthCodeSent = false
        reauthCodeInput = ""
        reauthTargetEmail = cloudStatus?.email.orEmpty()
        showReauthDialog = true
    }

    fun openEditProfile() {
        profileNameInput = cloudStatus?.displayName.orEmpty()
        profileAvatarKind = if (cloudStatus?.avatar?.kind == "emoji") "emoji" else "monogram"
        profileAvatarColor = cloudStatus?.avatar?.color?.ifBlank { "default" } ?: "default"
        profileAvatarEmoji = cloudStatus?.avatar?.takeIf { it.kind == "emoji" }?.value?.ifBlank { "🦊" } ?: "🦊"
        showEditProfileDialog = true
    }

    fun openChangeEmail() {
        changeEmailInput = ""
        changeEmailCodeInput = ""
        changeEmailStep = 0
        showChangeEmailDialog = true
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
                if (res.intent == "reauth" || cb.intent == "reauth") {
                    bannerText = L("身份验证通过", "Identity verified")
                    LeverHaptics.confirm(view)
                    showReauthDialog = false
                    loadAll()
                    val retry = pendingReauthRetry
                    pendingReauthRetry = null
                    if (retry != null) retry()
                } else if (res.intent == "link" || cb.intent == "link") {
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
                text = L("Lever Cloud 与自建中继", "Lever Cloud & Self-hosted Relay"),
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
                    if (st.sessionExpired) {
                        Text(
                            text = L("云端登录态已过期，请退出后重新登录以恢复远程连接。", "Cloud session expired. Sign out and sign in again to restore remote access."),
                            style = MaterialTheme.typography.bodySmall,
                            color = colors.approvalAmber,
                        )
                    }
                    val resolvedName = resolveCloudDisplayName(st.displayName, st.email)
                    val hasCustomName = st.displayName.trim().isNotEmpty()
                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(12.dp),
                    ) {
                        Box(modifier = Modifier.iosPressClickable(enabled = !busy) { openEditProfile() }) {
                            CloudAccountAvatarBadge(
                                displayName = st.displayName,
                                email = st.email,
                                avatar = st.avatar,
                                sizeDp = 48,
                                statusColor = if (st.endorsed) colors.runningEmerald else colors.approvalAmber,
                            )
                        }
                        Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                            Row(
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(6.dp),
                            ) {
                                Text(
                                    text = resolvedName,
                                    style = MaterialTheme.typography.bodyLarge,
                                    fontWeight = FontWeight.SemiBold,
                                    color = colors.inkPrimary,
                                    maxLines = 1,
                                    overflow = TextOverflow.Ellipsis,
                                    modifier = Modifier.weight(1f, fill = false),
                                )
                                if (!hasCustomName) {
                                    Text(
                                        text = L("默认", "Default"),
                                        fontSize = 10.sp,
                                        color = colors.inkSecondary,
                                        modifier = Modifier
                                            .clip(RoundedCornerShape(999.dp))
                                            .background(colors.surfaceInset)
                                            .padding(horizontal = 6.dp, vertical = 1.5.dp),
                                    )
                                }
                                st.entitlements?.plan?.takeIf { it.isNotBlank() }?.let { plan ->
                                    Text(
                                        text = plan.uppercase(Locale.US),
                                        fontSize = 10.sp,
                                        fontWeight = FontWeight.SemiBold,
                                        color = colors.inkPrimary,
                                        modifier = Modifier
                                            .clip(RoundedCornerShape(999.dp))
                                            .background(colors.surfaceInset)
                                            .padding(horizontal = 7.dp, vertical = 1.5.dp),
                                    )
                                }
                            }
                            if (st.email.isNotBlank()) {
                                Text(
                                    text = st.email,
                                    style = MaterialTheme.typography.bodySmall,
                                    color = colors.inkSecondary,
                                    maxLines = 1,
                                    overflow = TextOverflow.Ellipsis,
                                )
                            }
                        }
                        OutlinedButton(
                            enabled = !busy,
                            onClick = { openEditProfile() },
                            contentPadding = PaddingValues(horizontal = 10.dp, vertical = 6.dp),
                        ) {
                            Text(L("编辑资料", "Edit"), fontSize = 12.sp)
                        }
                    }

                    if (isPrivateRelayEmail(st.email) && !hasCustomName) {
                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .clip(RoundedCornerShape(10.dp))
                                .background(colors.surfaceInset)
                                .padding(horizontal = 10.dp, vertical = 8.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(8.dp),
                        ) {
                            Text(
                                text = L("使用隐私中转邮箱时，建议设置自定义昵称或绑定常用邮箱。", "Using a private relay email. Set a custom nickname or bind a regular email."),
                                style = MaterialTheme.typography.bodySmall,
                                color = colors.inkSecondary,
                                modifier = Modifier.weight(1f),
                            )
                            Text(
                                text = L("设昵称", "Set"),
                                fontSize = 12.sp,
                                fontWeight = FontWeight.SemiBold,
                                color = colors.inkPrimary,
                                modifier = Modifier
                                    .clip(RoundedCornerShape(8.dp))
                                    .background(colors.surface)
                                    .iosPressClickable { openEditProfile() }
                                    .padding(horizontal = 8.dp, vertical = 4.dp),
                            )
                        }
                    }

                    val subText = if (!st.endorsed) {
                        L("等待已背书设备批准背书；若旧设备已全部丢失，可重置设备信任。", "Waiting for endorsement from an existing trusted device, or reset device trust if all old devices are lost.")
                    } else {
                        val roleLabel = if (st.isRoot) L("根设备", "Root") else L("已背书", "Endorsed")
                        val ent = st.entitlements
                        if (ent != null && ent.isUnmetered) {
                            val hostsSuffix = if (ent.maxOnlineHosts > 0) " · ${L("最多 ${ent.maxOnlineHosts} 台宿主机", "Up to ${ent.maxOnlineHosts} hosts")}" else ""
                            "$roleLabel · ${L("不限流量", "Unlimited relay")}$hostsSuffix"
                        } else if (ent != null && ent.monthlyRelayBytes > 0) {
                            val used = ent.usedBytesIn + ent.usedBytesOut
                            "$roleLabel · ${L("本月流量", "Monthly")} ${formatCloudBytes(used)} / ${formatCloudBytes(ent.monthlyRelayBytes)}"
                        } else {
                            roleLabel
                        }
                    }
                    Text(subText, style = MaterialTheme.typography.bodySmall, color = colors.inkSecondary)

                    if (st.entitlements?.isQuotaExceeded == true) {
                        Text(
                            text = L(
                                "本月 10 GiB 免费云端中继流量已用完：文字对话、审批与终端保底可用，已暂停跨网远程桌面中继（局域网/P2P 直连不受影响）。",
                                "Monthly 10 GiB Free relay allowance reached: chat, approvals, and terminals stay connected at fallback speed while cross-network TURN is paused (LAN/P2P direct unaffected).",
                            ),
                            style = MaterialTheme.typography.bodySmall,
                            color = colors.inkSecondary,
                            modifier = Modifier
                                .fillMaxWidth()
                                .clip(RoundedCornerShape(10.dp))
                                .background(colors.surfaceInset)
                                .padding(horizontal = 10.dp, vertical = 8.dp),
                        )
                    }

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
                                        val metaParts = buildList {
                                            add(dev.platform)
                                            add(dev.role)
                                            if (dev.online) {
                                                dev.relayDisplayLabel?.let { add(it) }
                                            }
                                            add(if (dev.verifiedEndorsed) L("已背书", "Endorsed") else L("待背书", "Pending"))
                                        }
                                        Text(
                                            text = metaParts.joinToString(" · "),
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
                                                    if (dev.platform == "web" || dev.platform == "web_ephemeral") {
                                                        pendingEndorseWebDevice = dev
                                                    } else {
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

                    HorizontalDivider(color = colors.hairline, thickness = 0.5.dp)

                    // Bilateral referral section
                    val refSummary = referralSummary
                    val refDays = refSummary?.rewardDays?.takeIf { it > 0 } ?: 14
                    Column(
                        modifier = Modifier.fillMaxWidth(),
                        verticalArrangement = Arrangement.spacedBy(8.dp),
                    ) {
                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.SpaceBetween,
                        ) {
                            Text(
                                text = L("邀请好友，双方各得 $refDays 天 Pro", "Invite friends, both get ${refDays}d Pro"),
                                style = MaterialTheme.typography.bodyMedium,
                                fontWeight = FontWeight.Medium,
                                color = colors.inkPrimary,
                            )
                            if (refSummary != null && refSummary.rewardedCount > 0) {
                                Text(
                                    text = L("已成功 ${refSummary.rewardedCount} 人 · +${refSummary.totalRewardDays} 天", "${refSummary.rewardedCount} joined · +${refSummary.totalRewardDays}d"),
                                    fontSize = 11.sp,
                                    color = colors.inkSecondary,
                                    modifier = Modifier
                                        .clip(RoundedCornerShape(999.dp))
                                        .background(colors.surfaceInset)
                                        .padding(horizontal = 7.dp, vertical = 2.dp),
                                )
                            }
                        }
                        Text(
                            text = L(
                                "好友注册并绑定首台电脑后自动到账，享不限流量与 10 台在线宿主机。",
                                "Unlocked automatically once they sign up and connect their first computer — unmetered relay and 10 hosts.",
                            ),
                            style = MaterialTheme.typography.bodySmall,
                            color = colors.inkTertiary,
                        )

                        if (refSummary != null && refSummary.code.isNotBlank()) {
                            Row(
                                modifier = Modifier.fillMaxWidth(),
                                horizontalArrangement = Arrangement.spacedBy(8.dp),
                                verticalAlignment = Alignment.CenterVertically,
                            ) {
                                Text(
                                    text = refSummary.code,
                                    fontSize = 13.sp,
                                    fontWeight = FontWeight.SemiBold,
                                    color = colors.inkPrimary,
                                    modifier = Modifier
                                        .clip(RoundedCornerShape(10.dp))
                                        .background(colors.surfaceInset)
                                        .iosPressClickable {
                                            LeverHaptics.light(view)
                                            clipboard.setText(AnnotatedString(refSummary.code))
                                            bannerText = L("已复制邀请码 ${refSummary.code}", "Copied referral code ${refSummary.code}")
                                        }
                                        .padding(horizontal = 12.dp, vertical = 8.dp),
                                )
                                OutlinedButton(
                                    onClick = {
                                        val shareText = L(
                                            "用 Lever 跨端管理你的 AI 编程工作台，通过我的链接注册并绑定首台电脑，双方各得 $refDays 天不限流量 Pro：${refSummary.inviteUrl}（邀请码：${refSummary.code}）",
                                            "Manage your AI coding agents from anywhere with Lever. Sign up via my link and connect your first computer so both of us get $refDays days of unmetered Pro: ${refSummary.inviteUrl} (code: ${refSummary.code})",
                                        )
                                        val sendIntent = Intent(Intent.ACTION_SEND).apply {
                                            type = "text/plain"
                                            putExtra(Intent.EXTRA_TEXT, shareText)
                                        }
                                        runCatching {
                                            context.startActivity(Intent.createChooser(sendIntent, L("分享邀请链接", "Share invite link")))
                                        }
                                    },
                                    contentPadding = PaddingValues(horizontal = 10.dp, vertical = 6.dp),
                                ) {
                                    Text(L("分享链接", "Share"), fontSize = 12.sp)
                                }
                                OutlinedButton(
                                    onClick = {
                                        LeverHaptics.light(view)
                                        val prompt = L(
                                            "帮我在这台电脑上安装并配置 Lever（https://github.com/alfredxw/lever），安装后登录 Lever Cloud 并在 7 天内填写好友邀请码 ${refSummary.code}（或通过 ${refSummary.inviteUrl} 登录），绑定首台电脑后双方各得 $refDays 天不限流量 Pro。",
                                            "Install and set up Lever (https://github.com/alfredxw/lever) on this machine, then remind me to sign in to Lever Cloud and apply referral code ${refSummary.code} within 7 days (or via ${refSummary.inviteUrl}) so both of us get $refDays days of unmetered Pro once this host connects.",
                                        )
                                        clipboard.setText(AnnotatedString(prompt))
                                        bannerText = L("已复制带邀请码的 Agent 安装提示词", "Copied Agent install prompt with referral code")
                                    },
                                    contentPadding = PaddingValues(horizontal = 10.dp, vertical = 6.dp),
                                ) {
                                    Text(L("复制提示词", "Copy Prompt"), fontSize = 12.sp)
                                }
                            }
                        }

                        refSummary?.referredBy?.let { rb ->
                            val rbStatus = when (rb.status) {
                                "rewarded" -> L("已到账 +${rb.rewardDays.takeIf { it > 0 } ?: refDays} 天 Pro", "+${rb.rewardDays.takeIf { it > 0 } ?: refDays}d Pro granted")
                                "pending_host" -> L("待绑定首台电脑", "Waiting for first host")
                                "expired" -> L("已过激活期", "Expired")
                                else -> rb.status
                            }
                            Text(
                                text = L("已绑定邀请码 ${rb.code}（$rbStatus）", "Referred with ${rb.code} ($rbStatus)"),
                                style = MaterialTheme.typography.bodySmall,
                                color = colors.inkSecondary,
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .clip(RoundedCornerShape(10.dp))
                                    .background(colors.surfaceInset)
                                    .padding(horizontal = 10.dp, vertical = 7.dp),
                            )
                        }

                        if (refSummary?.canClaim == true) {
                            Row(
                                modifier = Modifier.fillMaxWidth(),
                                horizontalArrangement = Arrangement.spacedBy(8.dp),
                                verticalAlignment = Alignment.CenterVertically,
                            ) {
                                OutlinedTextField(
                                    value = referralClaimInput,
                                    onValueChange = { referralClaimInput = it.uppercase(Locale.US).take(16) },
                                    singleLine = true,
                                    enabled = !claimingReferral,
                                    placeholder = { Text(L("输入好友邀请码", "Friend's code"), fontSize = 12.5.sp) },
                                    modifier = Modifier.weight(1f),
                                )
                                Button(
                                    enabled = referralClaimInput.trim().length >= 4 && !claimingReferral,
                                    onClick = {
                                        val code = referralClaimInput.trim()
                                        scope.launch {
                                            claimingReferral = true
                                            errorText = null
                                            bannerText = null
                                            val body = buildJsonObject { put("code", code) }.toString()
                                            runCatching {
                                                LeverBridge.request<CloudReferralClaimResult>("POST", "/native/cloud/referrals/claim", body)
                                            }.onSuccess { res ->
                                                referralClaimInput = ""
                                                if (res.referral != null) referralSummary = res.referral
                                                bannerText = if (res.rewarded) {
                                                    L("邀请码已生效，双方各得 ${res.referral?.rewardDays ?: 14} 天 Pro", "Referral active — both got ${res.referral?.rewardDays ?: 14}d Pro")
                                                } else {
                                                    L("已绑定邀请码，连接首台电脑后自动发放 Pro", "Code applied — Pro activates once your first host connects")
                                                }
                                                loadAll()
                                                store.reloadAfterCloudOrRelayChange()
                                            }.onFailure { err ->
                                                errorText = err.message
                                            }
                                            claimingReferral = false
                                        }
                                    },
                                ) {
                                    Text(if (claimingReferral) L("提交中", "…") else L("绑定", "Apply"), fontSize = 12.5.sp)
                                }
                            }
                        }

                        if (refSummary != null && refSummary.items.isNotEmpty()) {
                            Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                                refSummary.items.take(5).forEach { item ->
                                    val statusLabel = when (item.status) {
                                        "rewarded" -> L("已到账 +${item.rewardDays.takeIf { it > 0 } ?: refDays} 天", "+${item.rewardDays.takeIf { it > 0 } ?: refDays}d Pro")
                                        "pending_host" -> L("待绑定电脑", "Pending host")
                                        "expired" -> L("已过期", "Expired")
                                        "rejected" -> L("未通过", "Rejected")
                                        else -> item.status
                                    }
                                    Row(
                                        modifier = Modifier.fillMaxWidth(),
                                        horizontalArrangement = Arrangement.SpaceBetween,
                                        verticalAlignment = Alignment.CenterVertically,
                                    ) {
                                        Text(
                                            text = item.refereeEmail,
                                            style = MaterialTheme.typography.bodySmall,
                                            color = colors.inkPrimary,
                                            maxLines = 1,
                                            overflow = TextOverflow.Ellipsis,
                                            modifier = Modifier.weight(1f),
                                        )
                                        Text(
                                            text = statusLabel,
                                            fontSize = 11.sp,
                                            color = colors.inkSecondary,
                                        )
                                    }
                                }
                            }
                        }
                    }

                    HorizontalDivider(color = colors.hairline, thickness = 0.5.dp)
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(10.dp))
                            .iosPressClickable {
                                showLoginSecurityDialog = true
                                scope.launch { loadSecurityDetails() }
                            }
                            .padding(vertical = 8.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.SpaceBetween,
                    ) {
                        Column(modifier = Modifier.weight(1f)) {
                            Text(
                                text = L("登录方式与安全", "Sign-In & Security"),
                                style = MaterialTheme.typography.bodyMedium,
                                fontWeight = FontWeight.Medium,
                                color = colors.inkPrimary,
                            )
                            Text(
                                text = st.email.ifBlank { L("主邮箱、第三方登录与活跃会话", "Email, OAuth providers & active sessions") },
                                style = MaterialTheme.typography.bodySmall,
                                color = colors.inkTertiary,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis,
                            )
                        }
                        Text(
                            text = L("管理 ›", "Manage ›"),
                            fontSize = 12.sp,
                            fontWeight = FontWeight.Medium,
                            color = colors.inkSecondary,
                        )
                    }

                    HorizontalDivider(color = colors.hairline, thickness = 0.5.dp)
                    TextButton(
                        enabled = !busy,
                        onClick = {
                            deleteEmailInput = ""
                            showDeleteDialog = true
                        },
                    ) {
                        Text(L("注销 Lever Cloud 账号", "Delete Cloud Account"), color = colors.unreadRed)
                    }

                    if (showLoginSecurityDialog) {
                        val linkedIds = st.identities
                        val linkedSet = linkedIds.map { it.provider }.toSet()
                        val linkable = authProviders.filter { !linkedSet.contains(it.id) }
                        val hasEmailId = linkedSet.contains("email")
                        AlertDialog(
                            onDismissRequest = { showLoginSecurityDialog = false },
                            containerColor = colors.surface,
                            title = { Text(L("登录方式与安全", "Sign-In & Security"), color = colors.inkPrimary) },
                            text = {
                                Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                                    if (isLoadingSecurity && linkedIds.isEmpty() && st.sessions.isEmpty()) {
                                        Text(L("正在加载…", "Loading…"), style = MaterialTheme.typography.bodySmall, color = colors.inkTertiary)
                                    }
                                    Row(
                                        modifier = Modifier.fillMaxWidth(),
                                        verticalAlignment = Alignment.CenterVertically,
                                        horizontalArrangement = Arrangement.SpaceBetween,
                                    ) {
                                        Column(modifier = Modifier.weight(1f)) {
                                            Text(L("主邮箱", "Primary Email"), style = MaterialTheme.typography.bodyMedium, color = colors.inkPrimary)
                                            Text(st.email.ifBlank { L("未设置", "Not set") }, style = MaterialTheme.typography.bodySmall, color = colors.inkTertiary)
                                        }
                                        Text(
                                            text = if (hasEmailId) L("更换", "Change") else L("绑定", "Link"),
                                            fontSize = 12.sp,
                                            color = colors.inkPrimary,
                                            modifier = Modifier
                                                .clip(RoundedCornerShape(8.dp))
                                                .background(colors.surfaceInset)
                                                .iosPressClickable(enabled = !busy) {
                                                    showLoginSecurityDialog = false
                                                    openChangeEmail()
                                                }
                                                .padding(horizontal = 9.dp, vertical = 5.dp),
                                        )
                                    }
                                    if (linkedIds.isNotEmpty() || linkable.isNotEmpty()) {
                                        HorizontalDivider(color = colors.hairline, thickness = 0.5.dp)
                                        Text(L("登录方式", "Sign-In Methods"), style = MaterialTheme.typography.labelMedium, color = colors.inkSecondary)
                                        linkedIds.forEach { identity ->
                                            Row(
                                                modifier = Modifier.fillMaxWidth(),
                                                verticalAlignment = Alignment.CenterVertically,
                                                horizontalArrangement = Arrangement.SpaceBetween,
                                            ) {
                                                Column(modifier = Modifier.weight(1f)) {
                                                    Text(cloudProviderLabel(identity.provider), style = MaterialTheme.typography.bodyMedium, color = colors.inkPrimary)
                                                    if (identity.email.isNotBlank()) {
                                                        Text(identity.email, style = MaterialTheme.typography.bodySmall, color = colors.inkTertiary)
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
                                                                fun doUnlink() {
                                                                    scope.launch {
                                                                        busy = true; errorText = null; bannerText = null
                                                                        runCatching { LeverBridge.requestVoid("DELETE", "/native/cloud/identities/${identity.provider}") }
                                                                            .onSuccess {
                                                                                bannerText = L("已解绑 ${cloudProviderLabel(identity.provider)} 登录", "Unlinked ${cloudProviderLabel(identity.provider)}")
                                                                                loadSecurityDetails()
                                                                            }
                                                                            .onFailure { err ->
                                                                                if (isReauthRequiredMessage(err.message)) {
                                                                                    triggerReauth { doUnlink() }
                                                                                } else {
                                                                                    errorText = err.message
                                                                                }
                                                                            }
                                                                        busy = false
                                                                    }
                                                                }
                                                                doUnlink()
                                                            }
                                                            .padding(horizontal = 9.dp, vertical = 5.dp),
                                                    )
                                                }
                                            }
                                        }
                                        if (linkable.isNotEmpty()) {
                                            Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                                                linkable.forEach { p ->
                                                    OutlinedButton(
                                                        enabled = !busy,
                                                        onClick = { startOAuth(p.id, "link") },
                                                        modifier = Modifier.weight(1f),
                                                        contentPadding = PaddingValues(horizontal = 8.dp, vertical = 6.dp),
                                                    ) {
                                                        Text(L("关联 ${cloudProviderLabel(p.id)}", "Link ${cloudProviderLabel(p.id)}"), fontSize = 12.sp, maxLines = 1)
                                                    }
                                                }
                                            }
                                        }
                                    }
                                    if (st.sessions.isNotEmpty()) {
                                        val otherCount = st.sessions.count { !it.current }
                                        HorizontalDivider(color = colors.hairline, thickness = 0.5.dp)
                                        Row(
                                            modifier = Modifier.fillMaxWidth(),
                                            verticalAlignment = Alignment.CenterVertically,
                                            horizontalArrangement = Arrangement.SpaceBetween,
                                        ) {
                                            Text(L("活跃会话 (${st.sessions.size})", "Active Sessions (${st.sessions.size})"), style = MaterialTheme.typography.labelMedium, color = colors.inkSecondary)
                                            if (otherCount > 0) {
                                                Text(
                                                    text = L("下线其余 $otherCount 个", "Sign out $otherCount other"),
                                                    fontSize = 12.sp,
                                                    color = colors.inkSecondary,
                                                    modifier = Modifier.iosPressClickable(enabled = !busy) {
                                                        fun doRevokeOthers() {
                                                            scope.launch {
                                                                busy = true; errorText = null; bannerText = null
                                                                runCatching { LeverBridge.requestVoid("POST", "/native/cloud/sessions/revoke-others") }
                                                                    .onSuccess {
                                                                        bannerText = L("已下线其他所有会话", "Signed out all other sessions")
                                                                        loadSecurityDetails()
                                                                    }
                                                                    .onFailure { err ->
                                                                        if (isReauthRequiredMessage(err.message)) {
                                                                            triggerReauth { doRevokeOthers() }
                                                                        } else {
                                                                            errorText = err.message
                                                                        }
                                                                    }
                                                                busy = false
                                                            }
                                                        }
                                                        doRevokeOthers()
                                                    },
                                                )
                                            }
                                        }
                                        st.sessions.forEach { sess ->
                                            Row(
                                                modifier = Modifier.fillMaxWidth(),
                                                verticalAlignment = Alignment.CenterVertically,
                                                horizontalArrangement = Arrangement.SpaceBetween,
                                            ) {
                                                Text(
                                                    text = formatCloudSessionLabel(sess) + if (sess.current) " (${L("当前", "Current")})" else "",
                                                    style = MaterialTheme.typography.bodySmall,
                                                    color = colors.inkPrimary,
                                                    maxLines = 1,
                                                    overflow = TextOverflow.Ellipsis,
                                                    modifier = Modifier.weight(1f),
                                                )
                                                if (!sess.current) {
                                                    Text(
                                                        text = L("下线", "Sign Out"),
                                                        fontSize = 11.sp,
                                                        color = colors.inkSecondary,
                                                        modifier = Modifier
                                                            .clip(RoundedCornerShape(8.dp))
                                                            .background(colors.surfaceInset)
                                                            .iosPressClickable(enabled = !busy) {
                                                                fun doRevokeOne() {
                                                                    scope.launch {
                                                                        busy = true; errorText = null; bannerText = null
                                                                        runCatching { LeverBridge.requestVoid("DELETE", "/native/cloud/sessions/${sess.id}") }
                                                                            .onSuccess {
                                                                                bannerText = L("已下线该会话", "Session signed out")
                                                                                loadSecurityDetails()
                                                                            }
                                                                            .onFailure { err ->
                                                                                if (isReauthRequiredMessage(err.message)) {
                                                                                    triggerReauth { doRevokeOne() }
                                                                                } else {
                                                                                    errorText = err.message
                                                                                }
                                                                            }
                                                                        busy = false
                                                                    }
                                                                }
                                                                doRevokeOne()
                                                            }
                                                            .padding(horizontal = 8.dp, vertical = 4.dp),
                                                    )
                                                }
                                            }
                                        }
                                    }
                                }
                            },
                            confirmButton = {
                                TextButton(onClick = { showLoginSecurityDialog = false }) {
                                    Text(L("完成", "Done"), color = colors.inkPrimary)
                                }
                            },
                        )
                    }
                } else if (st == null && isLoadingInitial) {
                    Text(
                        text = L("正在加载账号状态…", "Loading account status…"),
                        style = MaterialTheme.typography.bodySmall,
                        color = colors.inkTertiary,
                        modifier = Modifier.padding(vertical = 12.dp),
                    )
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

            // 2. Self-Hosted Relay Card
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
                        Text(L("自建中继（lever-relay）", "Self-hosted Relay"), style = MaterialTheme.typography.titleSmall, color = colors.inkPrimary)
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
                                    bannerText = if (relayEnabled) L("自建中继配置已保存", "Self-hosted relay saved") else L("已关闭自建中继", "Self-hosted relay disabled")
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
                    Text(if (relayEnabled) L("保存并应用自建中继", "Save & Apply Relay") else L("保存关闭状态", "Save Disabled State"))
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

    pendingEndorseWebDevice?.let { dev ->
        var persistentWeb by remember(dev.id) { mutableStateOf(false) }
        AlertDialog(
            onDismissRequest = { pendingEndorseWebDevice = null },
            containerColor = colors.surface,
            title = { Text(L("背书网页浏览器？", "Endorse Web Browser?"), color = colors.inkPrimary) },
            text = {
                Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                    Text(
                        L("为「${dev.name}」选择背书期限，期间随时可在设备列表中撤销。", "Choose endorsement duration for \"${dev.name}\". You can revoke it anytime."),
                        style = MaterialTheme.typography.bodySmall,
                        color = colors.inkSecondary,
                    )
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(10.dp))
                            .background(colors.surfaceInset)
                            .padding(3.dp),
                        horizontalArrangement = Arrangement.spacedBy(4.dp),
                    ) {
                        listOf(
                            false to L("临时（7 天）", "Temporary (7d)"),
                            true to L("长期（本人电脑）", "Keep Signed In"),
                        ).forEach { (isLong, label) ->
                            val selected = persistentWeb == isLong
                            Box(
                                modifier = Modifier
                                    .weight(1f)
                                    .clip(RoundedCornerShape(8.dp))
                                    .background(if (selected) colors.surface else Color.Transparent)
                                    .iosPressClickable { persistentWeb = isLong }
                                    .padding(vertical = 8.dp),
                                contentAlignment = Alignment.Center,
                            ) {
                                Text(
                                    label,
                                    fontSize = 12.sp,
                                    fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Normal,
                                    color = if (selected) colors.inkPrimary else colors.inkSecondary,
                                )
                            }
                        }
                    }
                }
            },
            confirmButton = {
                TextButton(
                    enabled = !busy,
                    onClick = {
                        val persistent = persistentWeb
                        pendingEndorseWebDevice = null
                        scope.launch {
                            busy = true; errorText = null; bannerText = null
                            val body = LeverJson.encodeToString(
                                buildJsonObject {
                                    put("targetDeviceId", dev.id)
                                    if (persistent) put("persistent", true)
                                },
                            )
                            runCatching { LeverBridge.requestVoid("POST", "/native/cloud/endorse", body) }
                                .onSuccess {
                                    bannerText = if (persistent) {
                                        L("已签发长期端到端背书", "Endorsed browser (persistent)")
                                    } else {
                                        L("已签发 7 天临时端到端背书", "Endorsed browser (7 days)")
                                    }
                                    loadAll()
                                    store.reloadAfterCloudOrRelayChange()
                                }
                                .onFailure { errorText = it.message }
                            busy = false
                        }
                    },
                ) {
                    Text(if (persistentWeb) L("批准（长期有效）", "Endorse (Persistent)") else L("批准（7 天有效）", "Endorse (7 days)"))
                }
            },
            dismissButton = {
                TextButton(onClick = { pendingEndorseWebDevice = null }) {
                    Text(L("取消", "Cancel"), color = colors.inkSecondary)
                }
            },
        )
    }

    val approveLink = pendingApproveQrLink
    if (approveLink != null) {
        var persistentWeb by remember(approveLink) { mutableStateOf(false) }
        AlertDialog(
            onDismissRequest = { pendingApproveQrLink = null },
            containerColor = colors.surface,
            title = {
                Text(
                    if (pendingApproveQrIsWeb) L("批准网页登录？", "Approve Web Login?")
                    else L("批准新设备登录并背书？", "Approve New Device Login?"),
                    color = colors.inkPrimary,
                )
            },
            text = {
                Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                    Text(
                        if (pendingApproveQrIsWeb) {
                            L("为「$pendingApproveQrName」选择登录期限：借用或公共电脑请选「临时（7 天）」；本人常用电脑可选「长期登录」。", "Choose access duration for \"$pendingApproveQrName\": Temporary (7d) for shared computers, or Keep Signed In for your own computer.")
                        } else {
                            L("将允许「$pendingApproveQrName」登录你的 Lever Cloud 账号并自动签发端到端背书。", "Signs \"$pendingApproveQrName\" into your Lever Cloud account with E2EE endorsement.")
                        },
                        style = MaterialTheme.typography.bodySmall,
                        color = colors.inkSecondary,
                    )
                    if (pendingApproveQrIsWeb) {
                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .clip(RoundedCornerShape(10.dp))
                                .background(colors.surfaceInset)
                                .padding(3.dp),
                            horizontalArrangement = Arrangement.spacedBy(4.dp),
                        ) {
                            listOf(
                                false to L("临时（7 天）", "Temporary (7d)"),
                                true to L("长期（本人电脑）", "Keep Signed In"),
                            ).forEach { (isLong, label) ->
                                val selected = persistentWeb == isLong
                                Box(
                                    modifier = Modifier
                                        .weight(1f)
                                        .clip(RoundedCornerShape(8.dp))
                                        .background(if (selected) colors.surface else Color.Transparent)
                                        .iosPressClickable { persistentWeb = isLong }
                                        .padding(vertical = 8.dp),
                                    contentAlignment = Alignment.Center,
                                ) {
                                    Text(
                                        label,
                                        fontSize = 12.sp,
                                        fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Normal,
                                        color = if (selected) colors.inkPrimary else colors.inkSecondary,
                                    )
                                }
                            }
                        }
                    }
                }
            },
            confirmButton = {
                TextButton(
                    enabled = !busy,
                    onClick = {
                        val isWeb = pendingApproveQrIsWeb
                        val targetName = pendingApproveQrName
                        val persistent = isWeb && persistentWeb
                        pendingApproveQrLink = null
                        scope.launch {
                            busy = true; errorText = null; bannerText = null
                            val body = LeverJson.encodeToString(
                                buildJsonObject {
                                    put("qrLink", approveLink)
                                    if (persistent) put("persistent", true)
                                },
                            )
                            runCatching { LeverBridge.requestVoid("POST", "/native/cloud/web-qr/approve", body) }
                                .onSuccess {
                                    LeverHaptics.confirm(view)
                                    bannerText = when {
                                        !isWeb -> L("已批准「$targetName」登录并完成端到端背书", "Approved & endorsed \"$targetName\"")
                                        persistent -> L("已批准「$targetName」长期登录", "Approved \"$targetName\" (persistent)")
                                        else -> L("已批准「$targetName」临时网页登录（7 天自动过期）", "Approved \"$targetName\" (7 days)")
                                    }
                                    loadAll()
                                }
                                .onFailure { errorText = it.message }
                            busy = false
                        }
                    },
                ) {
                    Text(
                        when {
                            !pendingApproveQrIsWeb -> L("批准并背书", "Approve & Endorse")
                            persistentWeb -> L("批准（长期有效）", "Approve (Persistent)")
                            else -> L("批准（7 天有效）", "Approve (7 days)")
                        },
                    )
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
        var persistentWeb by remember { mutableStateOf(false) }
        val parsedPreview = parseWebQrLink(webQrInput)
        val isWebLink = parsedPreview == null || parsedPreview.second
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
                    if (isWebLink) {
                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .clip(RoundedCornerShape(10.dp))
                                .background(colors.surfaceInset)
                                .padding(3.dp),
                            horizontalArrangement = Arrangement.spacedBy(4.dp),
                        ) {
                            listOf(
                                false to L("临时（7 天）", "Temporary (7d)"),
                                true to L("长期（本人电脑）", "Keep Signed In"),
                            ).forEach { (isLong, label) ->
                                val selected = persistentWeb == isLong
                                Box(
                                    modifier = Modifier
                                        .weight(1f)
                                        .clip(RoundedCornerShape(8.dp))
                                        .background(if (selected) colors.surface else Color.Transparent)
                                        .iosPressClickable { persistentWeb = isLong }
                                        .padding(vertical = 8.dp),
                                    contentAlignment = Alignment.Center,
                                ) {
                                    Text(
                                        label,
                                        fontSize = 12.sp,
                                        fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Normal,
                                        color = if (selected) colors.inkPrimary else colors.inkSecondary,
                                    )
                                }
                            }
                        }
                    }
                }
            },
            confirmButton = {
                TextButton(
                    enabled = webQrInput.trim().isNotEmpty() && !busy,
                    onClick = {
                        val link = webQrInput.trim()
                        val parsed = parseWebQrLink(link)
                        val isWeb = parsed?.second != false
                        val persistent = isWeb && persistentWeb
                        showWebQrDialog = false
                        webQrInput = ""
                        scope.launch {
                            busy = true; errorText = null; bannerText = null
                            val body = LeverJson.encodeToString(
                                buildJsonObject {
                                    put("qrLink", link)
                                    if (persistent) put("persistent", true)
                                },
                            )
                            runCatching { LeverBridge.requestVoid("POST", "/native/cloud/web-qr/approve", body) }
                                .onSuccess {
                                    LeverHaptics.confirm(view)
                                    bannerText = when {
                                        !isWeb -> L("已批准新设备登录并完成端到端背书", "Approved & endorsed new device")
                                        persistent -> L("已批准网页长期登录", "Approved persistent web login")
                                        else -> L("已批准临时网页登录（7 天自动过期）", "Approved temporary web login (7 days)")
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

    if (showEditProfileDialog) {
        val trimmedName = profileNameInput.trim()
        val tooLong = trimmedName.codePointCount(0, trimmedName.length) > 40
        val previewAvatar = when {
            profileAvatarKind == "emoji" -> CloudAccountAvatar("emoji", profileAvatarColor, profileAvatarEmoji)
            profileAvatarColor != "default" -> CloudAccountAvatar("monogram", profileAvatarColor, "")
            else -> null
        }
        AlertDialog(
            onDismissRequest = { showEditProfileDialog = false },
            containerColor = colors.surface,
            title = { Text(L("编辑昵称与头像", "Edit Nickname & Avatar"), color = colors.inkPrimary) },
            text = {
                Column(
                    modifier = Modifier.verticalScroll(rememberScrollState()),
                    verticalArrangement = Arrangement.spacedBy(12.dp),
                ) {
                    Row(
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(12.dp),
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(12.dp))
                            .background(colors.surfaceInset)
                            .padding(12.dp),
                    ) {
                        CloudAccountAvatarBadge(
                            displayName = trimmedName,
                            email = cloudStatus?.email,
                            avatar = previewAvatar,
                            sizeDp = 48,
                        )
                        Column(modifier = Modifier.weight(1f)) {
                            Text(
                                text = resolveCloudDisplayName(trimmedName, cloudStatus?.email),
                                style = MaterialTheme.typography.bodyMedium,
                                fontWeight = FontWeight.SemiBold,
                                color = colors.inkPrimary,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis,
                            )
                            if (!cloudStatus?.email.isNullOrBlank()) {
                                Text(
                                    text = cloudStatus?.email.orEmpty(),
                                    style = MaterialTheme.typography.bodySmall,
                                    color = colors.inkSecondary,
                                    maxLines = 1,
                                    overflow = TextOverflow.Ellipsis,
                                )
                            }
                        }
                    }

                    OutlinedTextField(
                        value = profileNameInput,
                        onValueChange = { profileNameInput = it },
                        label = { Text(L("昵称（最多 40 字，留空恢复默认）", "Nickname (max 40 chars)"), color = colors.inkSecondary) },
                        singleLine = true,
                        isError = tooLong,
                        supportingText = {
                            Text(
                                "${trimmedName.codePointCount(0, trimmedName.length)}/40",
                                color = if (tooLong) colors.unreadRed else colors.inkTertiary,
                            )
                        },
                        modifier = Modifier.fillMaxWidth(),
                        shape = RoundedCornerShape(10.dp),
                        colors = fieldColors,
                    )

                    Row(horizontalArrangement = Arrangement.spacedBy(8.dp), modifier = Modifier.fillMaxWidth()) {
                        listOf("monogram" to L("首字", "Initial"), "emoji" to L("表情", "Emoji")).forEach { (kindKey, label) ->
                            val selected = profileAvatarKind == kindKey
                            Text(
                                text = label,
                                fontSize = 13.sp,
                                fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Normal,
                                color = if (selected) colors.surface else colors.inkPrimary,
                                textAlign = TextAlign.Center,
                                modifier = Modifier
                                    .weight(1f)
                                    .clip(RoundedCornerShape(10.dp))
                                    .background(if (selected) colors.inkPrimary else colors.surfaceInset)
                                    .iosPressClickable { profileAvatarKind = kindKey }
                                    .padding(vertical = 8.dp),
                            )
                        }
                    }

                    // 10 curated palette swatches (2 rows x 5)
                    CLOUD_AVATAR_PALETTE_KEYS.chunked(5).forEach { rowKeys ->
                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            horizontalArrangement = Arrangement.SpaceBetween,
                        ) {
                            rowKeys.forEach { key ->
                                val selected = profileAvatarColor == key
                                Box(
                                    contentAlignment = Alignment.Center,
                                    modifier = Modifier
                                        .size(34.dp)
                                        .clip(CircleShape)
                                        .background(cloudAvatarBrush(key, colors.inkPrimary))
                                        .then(
                                            if (selected) Modifier.border(2.dp, colors.inkPrimary, CircleShape)
                                            else Modifier,
                                        )
                                        .iosPressClickable { profileAvatarColor = key },
                                ) {
                                    if (selected) {
                                        Icon(
                                            Icons.Outlined.Check,
                                            contentDescription = null,
                                            tint = if (key == "default") colors.surface else Color.White,
                                            modifier = Modifier.size(16.dp),
                                        )
                                    }
                                }
                            }
                        }
                    }

                    if (profileAvatarKind == "emoji") {
                        CLOUD_AVATAR_EMOJIS.chunked(6).forEach { rowEmojis ->
                            Row(
                                modifier = Modifier.fillMaxWidth(),
                                horizontalArrangement = Arrangement.spacedBy(6.dp),
                            ) {
                                rowEmojis.forEach { item ->
                                    val selected = profileAvatarEmoji == item
                                    Box(
                                        contentAlignment = Alignment.Center,
                                        modifier = Modifier
                                            .weight(1f)
                                            .height(36.dp)
                                            .clip(RoundedCornerShape(8.dp))
                                            .background(if (selected) colors.surfacePill else colors.surfaceInset)
                                            .then(
                                                if (selected) Modifier.border(1.dp, colors.inkPrimary, RoundedCornerShape(8.dp))
                                                else Modifier,
                                            )
                                            .iosPressClickable { profileAvatarEmoji = item },
                                    ) {
                                        Text(item, fontSize = 18.sp)
                                    }
                                }
                            }
                        }
                    }
                }
            },
            confirmButton = {
                TextButton(
                    enabled = !busy && !tooLong,
                    onClick = {
                        scope.launch {
                            busy = true; errorText = null; bannerText = null
                            val body = LeverJson.encodeToString(
                                buildJsonObject {
                                    put("displayName", trimmedName)
                                    put("avatarSet", true)
                                    if (previewAvatar != null) {
                                        putJsonObject("avatar") {
                                            put("kind", previewAvatar.kind)
                                            if (previewAvatar.color.isNotBlank()) put("color", previewAvatar.color)
                                            if (previewAvatar.value.isNotBlank()) put("value", previewAvatar.value)
                                        }
                                    }
                                },
                            )
                            runCatching { LeverBridge.requestVoid("PATCH", "/native/cloud/profile", body) }
                                .onSuccess {
                                    showEditProfileDialog = false
                                    bannerText = L("账号资料已更新", "Account profile updated")
                                    LeverHaptics.confirm(view)
                                    loadAll()
                                }
                                .onFailure { errorText = it.message }
                            busy = false
                        }
                    },
                ) {
                    Text(L("保存", "Save"))
                }
            },
            dismissButton = {
                TextButton(onClick = { showEditProfileDialog = false }) {
                    Text(L("取消", "Cancel"), color = colors.inkSecondary)
                }
            },
        )
    }

    if (showChangeEmailDialog) {
        AlertDialog(
            onDismissRequest = { showChangeEmailDialog = false },
            containerColor = colors.surface,
            title = { Text(L("更换主邮箱", "Change Primary Email"), color = colors.inkPrimary) },
            text = {
                Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                    if (changeEmailStep == 0) {
                        Text(
                            L("输入新邮箱并接收 6 位验证码以完成更换。", "Enter a new email address and verify the 6-digit code."),
                            style = MaterialTheme.typography.bodySmall,
                            color = colors.inkSecondary,
                        )
                        OutlinedTextField(
                            value = changeEmailInput,
                            onValueChange = { changeEmailInput = it },
                            label = { Text(L("新邮箱地址", "New email"), color = colors.inkSecondary) },
                            singleLine = true,
                            keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Email),
                            modifier = Modifier.fillMaxWidth(),
                            shape = RoundedCornerShape(10.dp),
                            colors = fieldColors,
                        )
                    } else {
                        Text(
                            L("请输入发送至 ${changeEmailInput.trim()} 的 6 位验证码", "Enter the 6-digit code sent to ${changeEmailInput.trim()}"),
                            style = MaterialTheme.typography.bodySmall,
                            color = colors.inkSecondary,
                        )
                        OutlinedTextField(
                            value = changeEmailCodeInput,
                            onValueChange = { changeEmailCodeInput = it },
                            label = { Text(L("6 位验证码", "6-digit code"), color = colors.inkSecondary) },
                            singleLine = true,
                            keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Number),
                            modifier = Modifier.fillMaxWidth(),
                            shape = RoundedCornerShape(10.dp),
                            colors = fieldColors,
                        )
                    }
                }
            },
            confirmButton = {
                if (changeEmailStep == 0) {
                    TextButton(
                        enabled = !busy && changeEmailInput.trim().isNotEmpty(),
                        onClick = {
                            fun doStart() {
                                scope.launch {
                                    busy = true; errorText = null
                                    val body = LeverJson.encodeToString(buildJsonObject { put("email", changeEmailInput.trim()) })
                                    runCatching { LeverBridge.requestVoid("POST", "/native/cloud/email/change/start", body) }
                                        .onSuccess {
                                            changeEmailStep = 1
                                            showChangeEmailDialog = true
                                        }
                                        .onFailure { err ->
                                            if (isReauthRequiredMessage(err.message)) {
                                                showChangeEmailDialog = false
                                                triggerReauth { doStart() }
                                            } else {
                                                errorText = err.message
                                            }
                                        }
                                    busy = false
                                }
                            }
                            doStart()
                        },
                    ) {
                        Text(L("发送验证码", "Send Code"))
                    }
                } else {
                    TextButton(
                        enabled = !busy && changeEmailCodeInput.trim().length >= 6,
                        onClick = {
                            fun doConfirm() {
                                scope.launch {
                                    busy = true; errorText = null
                                    val body = LeverJson.encodeToString(
                                        buildJsonObject {
                                            put("email", changeEmailInput.trim())
                                            put("code", changeEmailCodeInput.trim())
                                        },
                                    )
                                    runCatching { LeverBridge.requestVoid("POST", "/native/cloud/email/change/confirm", body) }
                                        .onSuccess {
                                            showChangeEmailDialog = false
                                            bannerText = L("账号邮箱已更新", "Account email updated")
                                            LeverHaptics.confirm(view)
                                            loadAll()
                                        }
                                        .onFailure { err ->
                                            if (isReauthRequiredMessage(err.message)) {
                                                showChangeEmailDialog = false
                                                triggerReauth { doConfirm() }
                                            } else {
                                                errorText = err.message
                                            }
                                        }
                                    busy = false
                                }
                            }
                            doConfirm()
                        },
                    ) {
                        Text(L("确认更换", "Confirm"))
                    }
                }
            },
            dismissButton = {
                TextButton(onClick = { showChangeEmailDialog = false }) {
                    Text(L("取消", "Cancel"), color = colors.inkSecondary)
                }
            },
        )
    }

    if (showReauthDialog) {
        val linkedOAuthIds = cloudStatus?.identities.orEmpty().filter { it.provider != "email" }
        AlertDialog(
            onDismissRequest = {
                pendingReauthRetry = null
                showReauthDialog = false
            },
            containerColor = colors.surface,
            title = { Text(L("验证你的身份", "Verify Your Identity"), color = colors.inkPrimary) },
            text = {
                Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                    Text(
                        L("此操作涉及账号安全，请完成一次即时身份验证（15 分钟内有效），验证后将自动继续。", "This sensitive action requires recent verification (valid for 15 minutes)."),
                        style = MaterialTheme.typography.bodySmall,
                        color = colors.inkSecondary,
                    )
                    if (linkedOAuthIds.isNotEmpty()) {
                        linkedOAuthIds.forEach { id ->
                            OutlinedButton(
                                enabled = !busy,
                                onClick = { startOAuth(id.provider, "reauth") },
                                modifier = Modifier.fillMaxWidth(),
                            ) {
                                Text(L("使用 ${cloudProviderLabel(id.provider)} 验证", "Verify with ${cloudProviderLabel(id.provider)}"))
                            }
                        }
                    }
                    if (!reauthCodeSent) {
                        Button(
                            enabled = !busy,
                            onClick = {
                                scope.launch {
                                    busy = true; errorText = null
                                    runCatching { LeverBridge.request<CloudReauthStartResponse>("POST", "/native/cloud/reauth/email/start") }
                                        .onSuccess { res ->
                                            if (res.email.isNotBlank()) reauthTargetEmail = res.email
                                            reauthCodeSent = true
                                        }
                                        .onFailure { errorText = it.message }
                                    busy = false
                                }
                            },
                            modifier = Modifier.fillMaxWidth(),
                        ) {
                            Text(L("发送邮箱安全验证码", "Send Email Security Code"))
                        }
                    } else {
                        Text(
                            L("已向 $reauthTargetEmail 发送 6 位安全验证码", "Enter the 6-digit code sent to $reauthTargetEmail"),
                            style = MaterialTheme.typography.bodySmall,
                            color = colors.inkSecondary,
                        )
                        OutlinedTextField(
                            value = reauthCodeInput,
                            onValueChange = { reauthCodeInput = it },
                            label = { Text(L("6 位验证码", "6-digit code"), color = colors.inkSecondary) },
                            singleLine = true,
                            keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Number),
                            modifier = Modifier.fillMaxWidth(),
                            shape = RoundedCornerShape(10.dp),
                            colors = fieldColors,
                        )
                    }
                }
            },
            confirmButton = {
                if (reauthCodeSent) {
                    TextButton(
                        enabled = !busy && reauthCodeInput.trim().length >= 6,
                        onClick = {
                            scope.launch {
                                busy = true; errorText = null
                                val body = LeverJson.encodeToString(buildJsonObject { put("code", reauthCodeInput.trim()) })
                                runCatching { LeverBridge.requestVoid("POST", "/native/cloud/reauth/email/verify", body) }
                                    .onSuccess {
                                        showReauthDialog = false
                                        LeverHaptics.confirm(view)
                                        loadAll()
                                        val retry = pendingReauthRetry
                                        pendingReauthRetry = null
                                        if (retry != null) retry()
                                    }
                                    .onFailure { errorText = it.message }
                                busy = false
                            }
                        },
                    ) {
                        Text(L("验证并继续", "Verify & Continue"))
                    }
                }
            },
            dismissButton = {
                TextButton(onClick = {
                    pendingReauthRetry = null
                    showReauthDialog = false
                }) {
                    Text(L("取消", "Cancel"), color = colors.inkSecondary)
                }
            },
        )
    }

    if (showDeleteDialog) {
        val expectedEmail = cloudStatus?.email?.trim().orEmpty()
        val isPaid = (cloudStatus?.entitlements?.plan ?: "free").lowercase(Locale.US) != "free"
        val emailMatches = expectedEmail.isEmpty() || deleteEmailInput.trim().equals(expectedEmail, ignoreCase = true)
        AlertDialog(
            onDismissRequest = { showDeleteDialog = false },
            containerColor = colors.surface,
            title = { Text(L("确认注销 Lever Cloud 账号？", "Delete Lever Cloud Account?"), color = colors.inkPrimary) },
            text = {
                Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                    Text(
                        buildString {
                            append("• ")
                            append(L("永久删除云端账号、活跃会话与设备背书记录。", "Permanently deletes your cloud account, sessions, and device endorsements."))
                            if (isPaid) {
                                append("\n• ")
                                append(L("注销前将自动取消付费订阅，避免后续扣费。", "Automatically cancels your active paid subscription before deletion."))
                            }
                            append("\n• ")
                            append(L("电脑与手机本地代码与聊天记录不受影响。", "Local files and chat history on your devices are not affected."))
                        },
                        style = MaterialTheme.typography.bodySmall,
                        color = colors.inkSecondary,
                    )
                    if (expectedEmail.isNotEmpty()) {
                        OutlinedTextField(
                            value = deleteEmailInput,
                            onValueChange = { deleteEmailInput = it },
                            label = { Text(L("输入 $expectedEmail 确认", "Type $expectedEmail to confirm"), color = colors.inkSecondary) },
                            singleLine = true,
                            keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Email),
                            modifier = Modifier.fillMaxWidth(),
                            shape = RoundedCornerShape(10.dp),
                            colors = fieldColors,
                        )
                    }
                }
            },
            confirmButton = {
                TextButton(
                    enabled = !busy && emailMatches,
                    onClick = {
                        fun doDelete() {
                            scope.launch {
                                busy = true; errorText = null; bannerText = null
                                runCatching { LeverBridge.requestVoid("DELETE", "/native/cloud/account") }
                                    .onSuccess {
                                        showDeleteDialog = false
                                        bannerText = L("已注销 Lever Cloud 账号", "Cloud account deleted")
                                        loadAll()
                                        store.reloadAfterCloudOrRelayChange()
                                    }
                                    .onFailure { err ->
                                        if (isReauthRequiredMessage(err.message)) {
                                            showDeleteDialog = false
                                            triggerReauth { doDelete() }
                                        } else {
                                            errorText = err.message
                                        }
                                    }
                                busy = false
                            }
                        }
                        doDelete()
                    },
                ) {
                    Text(
                        L("确认永久注销", "Delete Permanently"),
                        color = if (emailMatches) colors.unreadRed else colors.inkTertiary,
                    )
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

internal val CLOUD_AVATAR_PALETTE_KEYS = listOf(
    "default", "slate", "blue", "green", "amber", "clay", "violet",
    "gradient-coast", "gradient-prism", "gradient-jade",
)

internal val CLOUD_AVATAR_EMOJIS = listOf(
    "🦊", "🐙", "⚡", "🧭", "🪐", "🌿", "🛠️", "🎯", "🚀", "✨", "🧠", "☕",
)

internal fun isPrivateRelayEmail(email: String?): Boolean {
    val lower = email.orEmpty().trim().lowercase(Locale.US)
    return lower.endsWith("@privaterelay.appleid.com") || lower.endsWith("@users.noreply.github.com")
}

internal fun resolveCloudDisplayName(displayName: String?, email: String?): String {
    val trimmed = displayName.orEmpty().trim()
    if (trimmed.isNotEmpty()) return trimmed
    val cleanEmail = email.orEmpty().trim()
    if (cleanEmail.isNotEmpty() && !isPrivateRelayEmail(cleanEmail)) {
        val at = cleanEmail.indexOf('@')
        return if (at > 0) cleanEmail.substring(0, at) else cleanEmail
    }
    return L("Lever 用户", "Lever User")
}

internal fun resolveCloudInitial(displayName: String?, email: String?): String {
    val trimmed = displayName.orEmpty().trim()
    if (trimmed.isNotEmpty()) return trimmed.first().uppercaseChar().toString()
    val cleanEmail = email.orEmpty().trim()
    if (cleanEmail.isNotEmpty() && !isPrivateRelayEmail(cleanEmail)) {
        return cleanEmail.first().uppercaseChar().toString()
    }
    return "L"
}

internal fun isReauthRequiredMessage(msg: String?): Boolean {
    val lower = msg.orEmpty().lowercase(Locale.US)
    return lower.contains("reauth_required") || lower.contains("recent sign-in verification")
}

internal fun formatCloudSessionLabel(session: CloudSessionInfo): String {
    val name = session.deviceName.trim()
    val plat = when (session.devicePlatform.trim().lowercase(Locale.US)) {
        "darwin", "macos" -> "macOS"
        "windows" -> "Windows"
        "linux" -> "Linux"
        "ios" -> "iOS"
        "android" -> "Android"
        "web", "web_ephemeral" -> "Web"
        else -> session.devicePlatform.trim()
    }
    if (name.isNotEmpty() && plat.isNotEmpty()) return "$name · $plat"
    if (name.isNotEmpty()) return name
    val ua = session.userAgent.trim()
    return when {
        ua.startsWith("Lever-Desktop") -> "Lever Desktop"
        ua.startsWith("Lever-Mobile") -> "Lever Mobile"
        ua.startsWith("Lever-Client") || ua.startsWith("Go-http-client") -> "Lever Client"
        ua.contains("Chrome", ignoreCase = true) -> "Chrome"
        ua.contains("Safari", ignoreCase = true) -> "Safari"
        ua.contains("Firefox", ignoreCase = true) -> "Firefox"
        ua.isEmpty() -> L("Lever 客户端", "Lever Client")
        else -> ua.take(40)
    }
}

internal fun cloudAvatarBrush(colorKey: String?, defaultColor: Color): Brush = when (colorKey.orEmpty().lowercase(Locale.US)) {
    "slate" -> Brush.linearGradient(listOf(Color(0xFF475569), Color(0xFF475569)))
    "blue" -> Brush.linearGradient(listOf(Color(0xFF2563EB), Color(0xFF2563EB)))
    "green" -> Brush.linearGradient(listOf(Color(0xFF15803D), Color(0xFF15803D)))
    "amber" -> Brush.linearGradient(listOf(Color(0xFFD97706), Color(0xFFD97706)))
    "clay" -> Brush.linearGradient(listOf(Color(0xFFC2410C), Color(0xFFC2410C)))
    "violet" -> Brush.linearGradient(listOf(Color(0xFF7C3AED), Color(0xFF7C3AED)))
    "gradient-coast" -> Brush.linearGradient(listOf(Color(0xFF0284C7), Color(0xFF0D9488)))
    "gradient-prism" -> Brush.linearGradient(listOf(Color(0xFF4F46E5), Color(0xFFDB2777)))
    "gradient-jade" -> Brush.linearGradient(listOf(Color(0xFF059669), Color(0xFF2563EB)))
    else -> Brush.linearGradient(listOf(defaultColor, defaultColor))
}

@Composable
internal fun CloudAccountAvatarBadge(
    displayName: String?,
    email: String?,
    avatar: CloudAccountAvatar?,
    sizeDp: Int = 48,
    statusColor: Color? = null,
) {
    val colors = LeverTheme.colors
    val isEmoji = avatar?.kind == "emoji" && avatar.value.isNotBlank()
    val glyph = if (isEmoji) avatar!!.value.trim() else resolveCloudInitial(displayName, email)
    val colorKey = avatar?.color?.ifBlank { "default" } ?: "default"
    val fgColor = if (colorKey == "default") colors.surface else Color.White

    Box(modifier = Modifier.size(sizeDp.dp), contentAlignment = Alignment.Center) {
        Box(
            contentAlignment = Alignment.Center,
            modifier = Modifier
                .fillMaxSize()
                .clip(CircleShape)
                .background(cloudAvatarBrush(colorKey, colors.inkPrimary)),
        ) {
            Text(
                text = glyph,
                fontSize = (if (isEmoji) sizeDp * 0.46f else sizeDp * 0.39f).sp,
                fontWeight = FontWeight.SemiBold,
                color = fgColor,
            )
        }
        if (statusColor != null) {
            Box(
                modifier = Modifier
                    .align(Alignment.BottomEnd)
                    .offset(x = 1.dp, y = 1.dp)
                    .size(13.dp)
                    .clip(CircleShape)
                    .background(colors.surface)
                    .padding(2.dp)
                    .clip(CircleShape)
                    .background(statusColor),
            )
        }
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
