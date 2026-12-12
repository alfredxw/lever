package app.lever.mobile.ui.settings

import android.os.Build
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
import androidx.compose.ui.platform.LocalClipboardManager
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import app.lever.mobile.core.LeverBridge
import app.lever.mobile.i18n.L
import app.lever.mobile.model.*
import app.lever.mobile.store.LeverStore
import app.lever.mobile.theme.LeverHaptics
import app.lever.mobile.theme.LeverTheme
import app.lever.mobile.theme.MonoCodeFamily
import app.lever.mobile.theme.iosPressClickable
import kotlinx.coroutines.launch
import kotlinx.serialization.encodeToString
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import java.util.Locale

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun CloudRelaySheet(
    store: LeverStore,
    onDismiss: () -> Unit,
    dismissOnPair: Boolean = false,
) {
    val colors = LeverTheme.colors
    val view = LocalView.current
    val clipboard = LocalClipboardManager.current
    val scope = rememberCoroutineScope()

    var cloudStatus by remember { mutableStateOf<CloudStatusResponse?>(null) }
    var relayStatus by remember { mutableStateOf<RelayConfigStatus?>(null) }
    var busy by remember { mutableStateOf(false) }
    var bannerText by remember { mutableStateOf<String?>(null) }
    var errorText by remember { mutableStateOf<String?>(null) }

    // Cloud OTP form
    var emailInput by remember { mutableStateOf("") }
    var codeInput by remember { mutableStateOf("") }
    var otpSent by remember { mutableStateOf(false) }
    var showAdvancedCloud by remember { mutableStateOf(false) }
    var controlPlaneInput by remember { mutableStateOf("") }
    var recoveryKeyBanner by remember { mutableStateOf("") }

    // Dialogs
    var showRecoverDialog by remember { mutableStateOf(false) }
    var recoverKeyInput by remember { mutableStateOf("") }
    var showWebQrDialog by remember { mutableStateOf(false) }
    var webQrInput by remember { mutableStateOf("") }
    var showDeleteDialog by remember { mutableStateOf(false) }

    // Standalone blind relay form
    var relayEnabled by remember { mutableStateOf(false) }
    var relayEndpoint by remember { mutableStateOf("") }
    var relayQuicPort by remember { mutableStateOf("") }
    var relaySecret by remember { mutableStateOf("") }
    var relayTlsPin by remember { mutableStateOf("") }
    var relayFormLoaded by remember { mutableStateOf(false) }

    suspend fun loadAll() {
        runCatching { LeverBridge.request<CloudStatusResponse>("GET", "/native/cloud/status") }
            .onSuccess { st ->
                cloudStatus = st
                if (controlPlaneInput.isBlank() && st.controlPlaneUrl.isNotBlank()) {
                    controlPlaneInput = st.controlPlaneUrl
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
    }

    LaunchedEffect(Unit) {
        loadAll()
    }

    val fieldColors = OutlinedTextFieldDefaults.colors(
        focusedBorderColor = colors.inkPrimary,
        unfocusedBorderColor = colors.hairlineStrong,
        focusedTextColor = colors.inkPrimary,
        unfocusedTextColor = colors.inkPrimary,
    )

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

            // One-time Recovery Key Banner
            if (recoveryKeyBanner.isNotBlank()) {
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(14.dp))
                        .background(colors.surface)
                        .border(0.8.dp, colors.approvalAmber, RoundedCornerShape(14.dp))
                        .padding(14.dp),
                    verticalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    Text(
                        text = L("请立即保存离线恢复密钥（仅显示一次）", "Save Recovery Key Offline (Shown Once)"),
                        style = MaterialTheme.typography.titleSmall,
                        color = colors.inkPrimary,
                    )
                    Text(
                        text = L("若所有已背书设备丢失，仅此恢复密钥可在新设备上重建根设备身份；云端不保存明文。", "If all endorsed devices are lost, only this key can recover root trust."),
                        style = MaterialTheme.typography.bodySmall,
                        color = colors.inkSecondary,
                    )
                    Text(
                        text = recoveryKeyBanner,
                        fontFamily = MonoCodeFamily,
                        fontSize = 12.5.sp,
                        color = colors.inkPrimary,
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(8.dp))
                            .background(colors.surfaceInset)
                            .padding(10.dp),
                    )
                    Row(horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                        OutlinedButton(onClick = {
                            clipboard.setText(AnnotatedString(recoveryKeyBanner))
                            LeverHaptics.confirm(view)
                            bannerText = L("已复制离线恢复密钥", "Recovery key copied")
                        }) {
                            Text(L("复制密钥", "Copy Key"))
                        }
                        TextButton(onClick = { recoveryKeyBanner = "" }) {
                            Text(L("我已保存", "Saved"), color = colors.inkSecondary)
                        }
                    }
                }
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
                        L("等待已背书设备批准背书，或使用恢复密钥接管根设备。", "Waiting for endorsement from an existing trusted device, or use recovery key.")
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
                                            if (dismissOnPair && store.state.value.isPaired && recoveryKeyBanner.isBlank()) {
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
                                            recoveryKeyBanner = ""
                                            bannerText = L("已退出 Lever Cloud", "Signed out")
                                            loadAll()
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
                        OutlinedButton(
                            enabled = !busy,
                            onClick = { showWebQrDialog = true },
                            modifier = Modifier.fillMaxWidth(),
                        ) {
                            Text(L("授权临时网页登录（7 天自动过期）", "Approve Temporary Web Login (7d)"))
                        }
                    } else {
                        OutlinedButton(
                            enabled = !busy,
                            onClick = { showRecoverDialog = true },
                            modifier = Modifier.fillMaxWidth(),
                        ) {
                            Text(L("使用离线恢复密钥接管根设备", "Recover Root with Recovery Key"))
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

                    HorizontalDivider(color = colors.hairline, thickness = 0.5.dp)
                    TextButton(
                        enabled = !busy,
                        onClick = { showDeleteDialog = true },
                    ) {
                        Text(L("注销 Lever Cloud 账号", "Delete Cloud Account"), color = colors.unreadRed)
                    }
                } else {
                    Text(
                        text = L("使用邮箱验证码登录即可跨网端到端自动连接名下电脑，并自动配置推送通知。", "Sign in with email OTP to connect to your computers E2EE across networks with push notifications."),
                        style = MaterialTheme.typography.bodySmall,
                        color = colors.inkSecondary,
                    )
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
                                            .onSuccess { res ->
                                                otpSent = false
                                                codeInput = ""
                                                if (!res.recoveryKey.isNullOrBlank()) {
                                                    recoveryKeyBanner = res.recoveryKey
                                                }
                                                bannerText = L("已登录 Lever Cloud", "Signed in to Lever Cloud")
                                                LeverHaptics.confirm(view)
                                                loadAll()
                                                store.reloadAfterCloudOrRelayChange()
                                                if (dismissOnPair && store.state.value.isPaired && recoveryKeyBanner.isBlank()) {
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
                        OutlinedTextField(
                            value = controlPlaneInput,
                            onValueChange = { controlPlaneInput = it },
                            placeholder = { Text("https://api.lever.wang", color = colors.inkTertiary) },
                            singleLine = true,
                            modifier = Modifier.fillMaxWidth(),
                            shape = RoundedCornerShape(10.dp),
                            colors = fieldColors,
                        )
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

    if (showRecoverDialog) {
        AlertDialog(
            onDismissRequest = { showRecoverDialog = false },
            containerColor = colors.surface,
            title = { Text(L("使用恢复密钥接管根设备", "Recover Root Device"), color = colors.inkPrimary) },
            text = {
                Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    Text(
                        L("输入首次初始化账号时保存的离线恢复密钥（lvrec_...），成功后会生成新密钥。", "Enter your offline recovery key (lvrec_...). A new key will be issued upon success."),
                        style = MaterialTheme.typography.bodySmall,
                        color = colors.inkSecondary,
                    )
                    OutlinedTextField(
                        value = recoverKeyInput,
                        onValueChange = { recoverKeyInput = it },
                        placeholder = { Text("lvrec_...", color = colors.inkTertiary) },
                        singleLine = true,
                        colors = fieldColors,
                    )
                }
            },
            confirmButton = {
                TextButton(
                    enabled = recoverKeyInput.trim().isNotEmpty() && !busy,
                    onClick = {
                        val rk = recoverKeyInput.trim()
                        showRecoverDialog = false
                        recoverKeyInput = ""
                        scope.launch {
                            busy = true; errorText = null; bannerText = null
                            val body = LeverJson.encodeToString(buildJsonObject {
                                put("recoveryKey", rk)
                                put("deviceName", Build.MODEL.orEmpty().ifBlank { "Android" })
                            })
                            runCatching { LeverBridge.request<CloudRecoverResponse>("POST", "/native/cloud/recover-root", body) }
                                .onSuccess { res ->
                                    if (!res.recoveryKey.isNullOrBlank()) recoveryKeyBanner = res.recoveryKey
                                    bannerText = L("已接管为新的根设备", "Recovered as new root device")
                                    loadAll()
                                    store.reloadAfterCloudOrRelayChange()
                                }
                                .onFailure { errorText = it.message }
                            busy = false
                        }
                    },
                ) {
                    Text(L("确认接管", "Recover"))
                }
            },
            dismissButton = {
                TextButton(onClick = { showRecoverDialog = false }) {
                    Text(L("取消", "Cancel"), color = colors.inkSecondary)
                }
            },
        )
    }

    if (showWebQrDialog) {
        AlertDialog(
            onDismissRequest = { showWebQrDialog = false },
            containerColor = colors.surface,
            title = { Text(L("授权临时网页登录", "Approve Temporary Web Login"), color = colors.inkPrimary) },
            text = {
                Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    Text(
                        L("粘贴陌生电脑网页版 Lever 显示的临时登录链接（或使用首页扫码直接识别），签发 7 天自动过期的临时端到端访问权限。", "Paste the temporary web login link shown in Lever Web (or scan its QR from the Pairing screen) to grant 7-day auto-expiring E2EE access."),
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
                        showWebQrDialog = false
                        webQrInput = ""
                        scope.launch {
                            busy = true; errorText = null; bannerText = null
                            val body = LeverJson.encodeToString(buildJsonObject { put("qrLink", link) })
                            runCatching { LeverBridge.requestVoid("POST", "/native/cloud/web-qr/approve", body) }
                                .onSuccess {
                                    LeverHaptics.confirm(view)
                                    bannerText = L("已批准临时网页登录（7 天自动过期）", "Approved temporary web login (7 days)")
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
                                    recoveryKeyBanner = ""
                                    bannerText = L("已注销 Lever Cloud 账号", "Cloud account deleted")
                                    loadAll()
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
