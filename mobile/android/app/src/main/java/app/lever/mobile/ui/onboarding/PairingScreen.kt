package app.lever.mobile.ui.onboarding

import android.Manifest
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Build
import android.util.Size
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.camera.core.CameraSelector
import androidx.camera.core.ImageAnalysis
import androidx.camera.core.ImageProxy
import androidx.camera.core.Preview
import androidx.camera.core.resolutionselector.ResolutionSelector
import androidx.camera.core.resolutionselector.ResolutionStrategy
import androidx.camera.lifecycle.ProcessCameraProvider
import androidx.camera.view.PreviewView
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.*
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalClipboardManager
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalView
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.viewinterop.AndroidView
import androidx.core.content.ContextCompat
import app.lever.mobile.core.LeverBridge
import app.lever.mobile.model.LeverJson
import app.lever.mobile.i18n.L
import app.lever.mobile.store.LeverStore
import app.lever.mobile.ui.settings.CloudRelaySheet
import kotlinx.serialization.encodeToString
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import app.lever.mobile.theme.LeverHaptics
import app.lever.mobile.theme.LeverTheme
import app.lever.mobile.theme.iosPressClickable
import com.google.zxing.BinaryBitmap
import com.google.zxing.MultiFormatReader
import com.google.zxing.PlanarYUVLuminanceSource
import com.google.zxing.common.HybridBinarizer
import kotlinx.coroutines.launch
import java.util.concurrent.Executors

@Composable
fun PairingScreen(
    store: LeverStore,
    onClose: (() -> Unit)? = null,
) {
    val colors = LeverTheme.colors
    val context = LocalContext.current
    val view = LocalView.current
    val clipboard = LocalClipboardManager.current
    val scope = rememberCoroutineScope()

    var linkInput by remember { mutableStateOf("") }
    var deviceName by remember { mutableStateOf(Build.MODEL.orEmpty().ifBlank { "Android" }) }
    var isPairing by remember { mutableStateOf(false) }
    var errorText by remember { mutableStateOf<String?>(null) }
    var successText by remember { mutableStateOf<String?>(null) }
    var showScanner by remember { mutableStateOf(false) }
    var showCloudRelay by remember { mutableStateOf(false) }
    var pendingWebQrLink by remember { mutableStateOf<String?>(null) }
    var pendingWebQrName by remember { mutableStateOf("") }
    var pendingWebQrIsWeb by remember { mutableStateOf(true) }
    val pendingOAuth by store.pendingOAuthCallback.collectAsState()
    val uiState by store.state.collectAsState()

    LaunchedEffect(pendingOAuth) {
        if (pendingOAuth != null) {
            showCloudRelay = true
        }
    }

    LaunchedEffect(uiState.pendingPairLink) {
        val pending = store.consumePendingPairLink()
        if (!pending.isNullOrBlank()) {
            linkInput = pending
            errorText = null
            successText = null
        }
    }

    fun parseWebQr(raw: String): Pair<String, Boolean>? {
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

    fun isCloudInviteQr(raw: String): Boolean {
        val uri = runCatching { Uri.parse(raw.trim()) }.getOrNull() ?: return false
        return uri.scheme.equals("leverdevice", ignoreCase = true) && uri.host.equals("cloud-invite", ignoreCase = true)
    }

    val cameraPermissionLauncher = rememberLauncherForActivityResult(
        ActivityResultContracts.RequestPermission(),
    ) { granted ->
        if (granted) showScanner = true
        else errorText = L("需要相机权限以扫描配对二维码，或直接粘贴配对链接", "Camera permission is required to scan QR codes, or paste a pairing link directly.")
    }

    fun submitPair(rawLink: String) {
        val trimmed = rawLink.trim()
        if (trimmed.isEmpty()) {
            errorText = L("请输入或扫描配对链接", "Please enter or scan a pairing link")
            return
        }
        val parsedWebQr = parseWebQr(trimmed)
        if (parsedWebQr != null) {
            errorText = null
            successText = null
            pendingWebQrLink = trimmed
            pendingWebQrName = parsedWebQr.first
            pendingWebQrIsWeb = parsedWebQr.second
            return
        }
        if (isCloudInviteQr(trimmed)) {
            errorText = null
            successText = null
            isPairing = true
            scope.launch {
                val body = LeverJson.encodeToString(buildJsonObject { put("qrLink", trimmed) })
                runCatching { LeverBridge.requestVoid("POST", "/native/cloud/invite/join", body) }
                    .onSuccess {
                        LeverHaptics.confirm(view)
                        store.reloadAfterCloudOrRelayChange()
                        successText = L("已通过邀请二维码加入 Lever Cloud 并完成背书", "Joined Lever Cloud via invite QR")
                        onClose?.invoke()
                    }
                    .onFailure {
                        LeverHaptics.reject(view)
                        errorText = it.message ?: L("加入云端账号失败", "Failed to join cloud account")
                    }
                isPairing = false
            }
            return
        }
        if (LeverStore.isLegacyHubPairLink(trimmed)) {
            errorText = L(
                "当前版本已下线 Lever Hub，请改用 Lever Cloud、独立盲中继或局域网直连配对",
                "Lever Hub is no longer supported. Use Lever Cloud, Standalone Blind Relay, or LAN direct pairing instead.",
            )
            return
        }
        if (!LeverBridge.isValidPairLink(trimmed)) {
            errorText = L("配对链接格式无效，请在电脑端「设置 → 远程与设备」重新生成", "Invalid pairing link. Generate a new one in Desktop Settings → Remote & Devices.")
            return
        }
        errorText = null
        isPairing = true
        scope.launch {
            val res = store.pair(trimmed, deviceName.trim().ifEmpty { "Android" })
            isPairing = false
            res.onSuccess {
                LeverHaptics.confirm(view)
                onClose?.invoke()
            }
                .onFailure {
                    LeverHaptics.reject(view)
                    errorText = it.message ?: L("配对失败，请确认手机与电脑在同一局域网或中继服务可访问", "Pairing failed. Ensure your phone and computer are on the same LAN or relay is reachable.")
                }
        }
    }

    if (showScanner) {
        QrScannerFullScreen(
            onClose = { showScanner = false },
            onScanned = { code ->
                showScanner = false
                linkInput = code
                LeverHaptics.confirm(view)
                submitPair(code)
            },
        )
        return
    }

    Box(
        modifier = Modifier
            .fillMaxSize()
            .background(colors.canvas)
            .statusBarsPadding()
            .navigationBarsPadding()
            .imePadding(),
    ) {
        Column(
            modifier = Modifier
                .fillMaxSize()
                .verticalScroll(rememberScrollState())
                .padding(horizontal = 24.dp, vertical = 28.dp),
            horizontalAlignment = Alignment.CenterHorizontally,
        ) {
            Spacer(Modifier.height(if (onClose != null) 4.dp else 28.dp))

            if (onClose != null) {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.Start,
                ) {
                    TextButton(onClick = onClose) {
                        Text(L("返回", "Back"), color = colors.inkSecondary)
                    }
                }
            }

            // Monochrome Brand Emblem
            Box(
                contentAlignment = Alignment.Center,
                modifier = Modifier
                    .size(68.dp)
                    .clip(RoundedCornerShape(18.dp))
                    .background(colors.userBubbleBg)
                    .border(0.5.dp, colors.hairlineStrong, RoundedCornerShape(18.dp)),
            ) {
                Text(
                    text = "L",
                    color = colors.userBubbleInk,
                    fontSize = 32.sp,
                    fontWeight = FontWeight.Bold,
                )
            }

            Spacer(Modifier.height(18.dp))
            Text(
                text = L("连接你的 Lever", "Connect to Lever"),
                style = MaterialTheme.typography.headlineSmall,
                color = colors.inkPrimary,
            )
            Spacer(Modifier.height(8.dp))
            Text(
                text = L("登录 Lever Cloud 跨网直连你的电脑，或局域网扫码配对", "Sign in to Lever Cloud for cross-network access, or pair on your local network"),
                style = MaterialTheme.typography.bodyMedium,
                color = colors.inkSecondary,
                textAlign = TextAlign.Center,
            )

            Spacer(Modifier.height(24.dp))

            // Primary CTA: Sign in to Lever Cloud (aligned with iOS PairingView)
            Box(
                contentAlignment = Alignment.Center,
                modifier = Modifier
                    .fillMaxWidth()
                    .height(52.dp)
                    .clip(RoundedCornerShape(14.dp))
                    .background(colors.userBubbleBg)
                    .iosPressClickable(enabled = !isPairing) {
                        LeverHaptics.light(view)
                        showCloudRelay = true
                    },
            ) {
                Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    Icon(
                        imageVector = Icons.Outlined.Cloud,
                        contentDescription = null,
                        tint = colors.userBubbleInk,
                        modifier = Modifier.size(20.dp),
                    )
                    Text(
                        text = L("登录 Lever Cloud", "Sign in to Lever Cloud"),
                        color = colors.userBubbleInk,
                        fontSize = 15.5.sp,
                        fontWeight = FontWeight.SemiBold,
                    )
                }
            }

            Spacer(Modifier.height(10.dp))

            // Secondary CTA: Scan Computer or Invite QR
            Box(
                contentAlignment = Alignment.Center,
                modifier = Modifier
                    .fillMaxWidth()
                    .height(48.dp)
                    .clip(RoundedCornerShape(13.dp))
                    .background(colors.surfacePill)
                    .border(0.5.dp, colors.hairlineStrong, RoundedCornerShape(13.dp))
                    .iosPressClickable(enabled = !isPairing) {
                        LeverHaptics.light(view)
                        val granted = ContextCompat.checkSelfPermission(context, Manifest.permission.CAMERA) ==
                            PackageManager.PERMISSION_GRANTED
                        if (granted) showScanner = true
                        else cameraPermissionLauncher.launch(Manifest.permission.CAMERA)
                    },
            ) {
                Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    Icon(
                        imageVector = Icons.Outlined.QrCodeScanner,
                        contentDescription = null,
                        tint = colors.inkPrimary,
                        modifier = Modifier.size(19.dp),
                    )
                    Text(
                        text = L("扫码配对电脑或加入账号", "Scan Computer or Invite QR"),
                        color = colors.inkPrimary,
                        fontSize = 15.sp,
                        fontWeight = FontWeight.SemiBold,
                    )
                }
            }

            Spacer(Modifier.height(10.dp))

            Text(
                text = L("支持 Lever Cloud 跨网自动发现与加密推送、自部署独立盲中继（lever-relay）及局域网直连", "Supports Lever Cloud cross-network discovery & push, self-hosted blind relay, and LAN direct pairing"),
                style = MaterialTheme.typography.bodySmall,
                color = colors.inkSecondary,
                textAlign = TextAlign.Center,
            )

            Spacer(Modifier.height(20.dp))

            // Manual Link & Device Name Card
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(16.dp))
                    .background(colors.surface)
                    .border(0.5.dp, colors.hairline, RoundedCornerShape(16.dp))
                    .padding(16.dp),
                verticalArrangement = Arrangement.spacedBy(12.dp),
            ) {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Text(L("手动粘贴配对链接", "Paste Pairing Link"), style = MaterialTheme.typography.titleSmall, color = colors.inkPrimary)
                    Text(
                        text = L("从剪贴板粘贴", "Paste"),
                        style = MaterialTheme.typography.labelMedium,
                        color = colors.inkSecondary,
                        modifier = Modifier
                            .clip(RoundedCornerShape(8.dp))
                            .background(colors.surfaceInset)
                            .iosPressClickable {
                                clipboard.getText()?.text?.let { pasted ->
                                    linkInput = pasted.trim()
                                    errorText = null
                                }
                            }
                            .padding(horizontal = 10.dp, vertical = 5.dp),
                    )
                }

                OutlinedTextField(
                    value = linkInput,
                    onValueChange = { linkInput = it; errorText = null },
                    placeholder = { Text("leverdevice://pair?...", color = colors.inkTertiary) },
                    modifier = Modifier.fillMaxWidth(),
                    minLines = 2,
                    maxLines = 4,
                    shape = RoundedCornerShape(12.dp),
                    colors = OutlinedTextFieldDefaults.colors(
                        focusedBorderColor = colors.inkPrimary,
                        unfocusedBorderColor = colors.hairlineStrong,
                        focusedTextColor = colors.inkPrimary,
                        unfocusedTextColor = colors.inkPrimary,
                    ),
                )

                OutlinedTextField(
                    value = deviceName,
                    onValueChange = { deviceName = it },
                    label = { Text(L("本机显示名称", "Device Name"), color = colors.inkSecondary) },
                    singleLine = true,
                    modifier = Modifier.fillMaxWidth(),
                    shape = RoundedCornerShape(12.dp),
                    colors = OutlinedTextFieldDefaults.colors(
                        focusedBorderColor = colors.inkPrimary,
                        unfocusedBorderColor = colors.hairlineStrong,
                        focusedTextColor = colors.inkPrimary,
                        unfocusedTextColor = colors.inkPrimary,
                    ),
                )

                if (!errorText.isNullOrBlank()) {
                    Text(
                        text = errorText!!,
                        style = MaterialTheme.typography.bodySmall,
                        color = colors.unreadRed,
                    )
                }

                Box(
                    contentAlignment = Alignment.Center,
                    modifier = Modifier
                        .fillMaxWidth()
                        .height(46.dp)
                        .clip(RoundedCornerShape(12.dp))
                        .background(if (linkInput.isNotBlank() && !isPairing) colors.surfacePill else colors.surfaceInset)
                        .border(0.5.dp, colors.hairlineStrong, RoundedCornerShape(12.dp))
                        .iosPressClickable(enabled = linkInput.isNotBlank() && !isPairing) {
                            LeverHaptics.light(view)
                            submitPair(linkInput)
                        },
                ) {
                    if (isPairing) {
                        CircularProgressIndicator(
                            modifier = Modifier.size(18.dp),
                            strokeWidth = 2.dp,
                            color = colors.inkPrimary,
                        )
                    } else {
                        Text(
                            text = L("连接设备", "Connect"),
                            fontWeight = FontWeight.Medium,
                            color = if (linkInput.isNotBlank()) colors.inkPrimary else colors.inkTertiary,
                        )
                    }
                }
            }

            if (!successText.isNullOrBlank()) {
                Text(
                    text = successText!!,
                    style = MaterialTheme.typography.bodySmall,
                    color = colors.runningEmerald,
                    modifier = Modifier
                        .fillMaxWidth()
                        .padding(top = 12.dp)
                        .clip(RoundedCornerShape(10.dp))
                        .background(colors.runningEmerald.copy(alpha = 0.10f))
                        .padding(horizontal = 12.dp, vertical = 9.dp),
                )
            }

            Spacer(Modifier.height(20.dp))

            // Quick Guide Steps
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(14.dp))
                    .background(colors.surfaceElevated)
                    .border(0.5.dp, colors.hairline, RoundedCornerShape(14.dp))
                    .padding(14.dp),
                verticalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                Text(L("如何连接电脑端 Lever", "How to connect Lever Desktop"), style = MaterialTheme.typography.labelMedium, color = colors.inkPrimary)
                Text(
                    L(
                        "1. 在电脑端登录同一个 Lever Cloud 账号即可自动发现并跨网连接\n2. 如需局域网直连，打开电脑端 Lever「设置 → 远程与设备」\n3. 点击「配对新设备」并用本机扫描二维码",
                        "1. Sign in to the same Lever Cloud account on Desktop for automatic discovery\n2. For LAN Direct, open Lever Desktop → Settings → Remote & Devices\n3. Click Pair New Device and scan the QR code",
                    ),
                    style = MaterialTheme.typography.bodySmall,
                    color = colors.inkSecondary,
                )
            }

            Spacer(Modifier.height(12.dp))

            // Offline Demo Mode Entry
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(14.dp))
                    .background(colors.surface)
                    .border(0.5.dp, colors.hairline, RoundedCornerShape(14.dp))
                    .iosPressClickable(enabled = !isPairing) {
                        LeverHaptics.light(view)
                        submitPair(LeverStore.DEMO_PAIR_LINK)
                    }
                    .padding(horizontal = 14.dp, vertical = 13.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.SpaceBetween,
            ) {
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(10.dp),
                    modifier = Modifier.weight(1f),
                ) {
                    Icon(
                        imageVector = Icons.Outlined.PlayCircle,
                        contentDescription = null,
                        tint = colors.inkPrimary,
                        modifier = Modifier.size(20.dp),
                    )
                    Column(verticalArrangement = Arrangement.spacedBy(2.dp)) {
                        Text(
                            text = L("体验演示模式 (Demo)", "Try Demo Mode"),
                            style = MaterialTheme.typography.titleSmall,
                            color = colors.inkPrimary,
                        )
                        Text(
                            text = L("无需连接电脑，预览对话、审批、工作与自动化", "Preview chats, approvals, works, and automations without connecting a computer"),
                            style = MaterialTheme.typography.bodySmall,
                            color = colors.inkSecondary,
                        )
                    }
                }
                Icon(
                    imageVector = Icons.Outlined.ChevronRight,
                    contentDescription = null,
                    tint = colors.inkTertiary,
                    modifier = Modifier.size(18.dp),
                )
            }
        }
        if (showCloudRelay) {
            CloudRelaySheet(
                store = store,
                onDismiss = { showCloudRelay = false },
                dismissOnPair = true,
            )
        }
        val webQrLink = pendingWebQrLink
        if (webQrLink != null) {
            var persistentWeb by remember(webQrLink) { mutableStateOf(false) }
            AlertDialog(
                onDismissRequest = { pendingWebQrLink = null },
                containerColor = colors.surface,
                title = {
                    Text(
                        if (pendingWebQrIsWeb) L("批准网页登录？", "Approve Web Login?")
                        else L("批准新设备登录并背书？", "Approve New Device Login?"),
                        color = colors.inkPrimary,
                    )
                },
                text = {
                    Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                        Text(
                            if (pendingWebQrIsWeb) {
                                L("为「$pendingWebQrName」选择登录期限：借用或公共电脑请选「临时（7 天）」；本人常用电脑可选「长期登录」。", "Choose access duration for \"$pendingWebQrName\": Temporary (7d) for shared computers, or Keep Signed In for your own computer.")
                            } else {
                                L("将允许「$pendingWebQrName」登录你的 Lever Cloud 账号并自动签发端到端背书。", "Signs \"$pendingWebQrName\" into your Lever Cloud account with E2EE endorsement.")
                            },
                            style = MaterialTheme.typography.bodySmall,
                            color = colors.inkSecondary,
                        )
                        if (pendingWebQrIsWeb) {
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
                        onClick = {
                            val isWeb = pendingWebQrIsWeb
                            val targetName = pendingWebQrName
                            val persistent = isWeb && persistentWeb
                            pendingWebQrLink = null
                            val body = LeverJson.encodeToString(
                                buildJsonObject {
                                    put("qrLink", webQrLink)
                                    if (persistent) put("persistent", true)
                                },
                            )
                            scope.launch {
                                isPairing = true; errorText = null; successText = null
                                runCatching { LeverBridge.requestVoid("POST", "/native/cloud/web-qr/approve", body) }
                                    .onSuccess {
                                        LeverHaptics.confirm(view)
                                        successText = when {
                                            !isWeb -> L("已批准「$targetName」登录并完成端到端背书", "Approved & endorsed \"$targetName\"")
                                            persistent -> L("已批准「$targetName」长期登录", "Approved \"$targetName\" (persistent)")
                                            else -> L("已批准「$targetName」临时登录（7 天自动过期）", "Approved \"$targetName\" (7 days)")
                                        }
                                    }
                                    .onFailure {
                                        LeverHaptics.reject(view)
                                        errorText = it.message
                                    }
                                isPairing = false
                            }
                        },
                    ) {
                        Text(
                            when {
                                !pendingWebQrIsWeb -> L("批准并背书", "Approve & Endorse")
                                persistentWeb -> L("批准（长期有效）", "Approve (Persistent)")
                                else -> L("批准（7 天有效）", "Approve (7 days)")
                            },
                        )
                    }
                },
                dismissButton = {
                    TextButton(onClick = { pendingWebQrLink = null }) {
                        Text(L("取消", "Cancel"), color = colors.inkSecondary)
                    }
                },
            )
        }
    }
}

@Composable
internal fun QrScannerFullScreen(
    onClose: () -> Unit,
    onScanned: (String) -> Unit,
    hint: String = L("将电脑端 Lever 配对二维码置于框内", "Align the Lever Desktop QR code within the frame"),
    validator: (String) -> Boolean = { text ->
        LeverBridge.isValidPairLink(text) ||
            text.trim().startsWith("leverdevice://web-auth?", ignoreCase = true) ||
            text.trim().startsWith("leverdevice://cloud-invite?", ignoreCase = true) ||
            text.trim().startsWith("leverdevice://addr?", ignoreCase = true)
    },
) {
    val context = LocalContext.current
    val lifecycleOwner = LocalLifecycleOwner.current
    val executor = remember { Executors.newSingleThreadExecutor() }
    var handled by remember { mutableStateOf(false) }
    var torchOn by remember { mutableStateOf(false) }
    var cameraRef by remember { mutableStateOf<androidx.camera.core.Camera?>(null) }

    DisposableEffect(Unit) {
        onDispose { executor.shutdown() }
    }

    Box(modifier = Modifier.fillMaxSize().background(Color.Black)) {
        AndroidView(
            modifier = Modifier.fillMaxSize(),
            factory = { ctx ->
                val previewView = PreviewView(ctx)
                val future = ProcessCameraProvider.getInstance(ctx)
                future.addListener(
                    {
                        val provider = future.get()
                        val preview = Preview.Builder().build().apply {
                            surfaceProvider = previewView.surfaceProvider
                        }
                        val resolutionSelector = ResolutionSelector.Builder()
                            .setResolutionStrategy(
                                ResolutionStrategy(
                                    Size(1280, 720),
                                    ResolutionStrategy.FALLBACK_RULE_CLOSEST_HIGHER_THEN_LOWER,
                                ),
                            )
                            .build()
                        val analysis = ImageAnalysis.Builder()
                            .setResolutionSelector(resolutionSelector)
                            .setBackpressureStrategy(ImageAnalysis.STRATEGY_KEEP_ONLY_LATEST)
                            .build()
                        val reader = MultiFormatReader()
                        analysis.setAnalyzer(executor) { proxy ->
                            val text = decodeQrProxy(reader, proxy)
                            proxy.close()
                            if (text != null && !handled && validator(text)) {
                                handled = true
                                ContextCompat.getMainExecutor(ctx).execute { onScanned(text) }
                            }
                        }
                        runCatching {
                            provider.unbindAll()
                            cameraRef = provider.bindToLifecycle(
                                lifecycleOwner,
                                CameraSelector.DEFAULT_BACK_CAMERA,
                                preview,
                                analysis,
                            )
                        }
                    },
                    ContextCompat.getMainExecutor(ctx),
                )
                previewView
            },
        )

        // Subtle viewfinder frame
        Box(
            modifier = Modifier
                .align(Alignment.Center)
                .size(250.dp)
                .border(2.dp, Color.White.copy(alpha = 0.85f), RoundedCornerShape(24.dp)),
        )

        // Top Controls
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .statusBarsPadding()
                .padding(horizontal = 16.dp, vertical = 12.dp),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Box(
                contentAlignment = Alignment.Center,
                modifier = Modifier
                    .size(40.dp)
                    .clip(CircleShape)
                    .background(Color.Black.copy(alpha = 0.55f))
                    .iosPressClickable { onClose() },
            ) {
                Icon(Icons.Outlined.Close, contentDescription = L("关闭", "Close"), tint = Color.White)
            }
            Box(
                contentAlignment = Alignment.Center,
                modifier = Modifier
                    .size(40.dp)
                    .clip(CircleShape)
                    .background(Color.Black.copy(alpha = 0.55f))
                    .iosPressClickable {
                        torchOn = !torchOn
                        cameraRef?.cameraControl?.enableTorch(torchOn)
                    },
            ) {
                Icon(
                    imageVector = if (torchOn) Icons.Outlined.FlashOn else Icons.Outlined.FlashOff,
                    contentDescription = L("手电筒", "Flashlight"),
                    tint = Color.White,
                )
            }
        }

        Text(
            text = hint,
            color = Color.White.copy(alpha = 0.9f),
            style = MaterialTheme.typography.bodyMedium,
            modifier = Modifier
                .align(Alignment.BottomCenter)
                .navigationBarsPadding()
                .padding(bottom = 52.dp)
                .clip(RoundedCornerShape(20.dp))
                .background(Color.Black.copy(alpha = 0.55f))
                .padding(horizontal = 16.dp, vertical = 8.dp),
        )
    }
}

private fun decodeQrProxy(reader: MultiFormatReader, image: ImageProxy): String? {
    val plane = image.planes.firstOrNull() ?: return null
    val buffer = plane.buffer
    val data = ByteArray(buffer.remaining())
    buffer.get(data)
    val source = PlanarYUVLuminanceSource(
        data,
        image.width,
        image.height,
        0,
        0,
        image.width,
        image.height,
        false,
    )
    return runCatching {
        reader.decodeWithState(BinaryBitmap(HybridBinarizer(source))).text
    }.getOrNull().also {
        reader.reset()
    }
}
