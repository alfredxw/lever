package app.lever.mobile.ui.settings

import android.Manifest
import android.content.Intent
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Build
import android.provider.Settings
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.Canvas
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
import androidx.compose.ui.graphics.PathEffect
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.core.content.ContextCompat
import app.lever.mobile.BuildConfig
import app.lever.mobile.core.LeverBridge
import app.lever.mobile.core.push.LiveProgressNotifier
import app.lever.mobile.core.push.PushDisplayMode
import app.lever.mobile.i18n.AppLanguagePreference
import app.lever.mobile.i18n.L
import app.lever.mobile.model.*
import app.lever.mobile.store.LeverStore
import app.lever.mobile.store.LeverUiState
import app.lever.mobile.theme.LeverHaptics
import app.lever.mobile.theme.LeverTheme
import app.lever.mobile.theme.MonoCodeFamily
import app.lever.mobile.theme.TabularNumberStyle
import app.lever.mobile.theme.iosPressClickable
import app.lever.mobile.ui.agents.AgentCollaborationSettingsSheet
import app.lever.mobile.ui.agents.ArchivedAgentsSheet
import app.lever.mobile.ui.onboarding.QrScannerFullScreen
import kotlinx.coroutines.launch
import kotlinx.serialization.encodeToString
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import java.util.Locale

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun SettingsScreen(
    store: LeverStore,
    state: LeverUiState,
    onOpenAddPairing: (() -> Unit)? = null,
) {
    val colors = LeverTheme.colors
    val context = LocalContext.current
    val view = LocalView.current
    val scope = rememberCoroutineScope()

    var showUsageSheet by remember { mutableStateOf(false) }
    var showCloudRelaySheet by remember { mutableStateOf(false) }
    var showAgentCollabSheet by remember { mutableStateOf(false) }
    var showArchivedAgentsSheet by remember { mutableStateOf(false) }
    var cloudRefreshTick by remember { mutableIntStateOf(0) }
    var showQuickScanner by remember { mutableStateOf(false) }
    var pendingWebQrLink by remember { mutableStateOf<String?>(null) }
    var pendingWebQrName by remember { mutableStateOf("") }
    var pendingWebQrIsWeb by remember { mutableStateOf(true) }
    var showUnpairDialog by remember { mutableStateOf(false) }
    val pendingOAuth by store.pendingOAuthCallback.collectAsState()
    val cloudStatus = state.cloudStatus
    val relayStatus = state.relayConfigStatus

    LaunchedEffect(pendingOAuth) {
        if (pendingOAuth != null) {
            showCloudRelaySheet = true
        }
    }

    LaunchedEffect(showCloudRelaySheet, cloudRefreshTick) {
        store.refreshCloudSummary(cachedFirst = true, includeSecurity = false)
    }

    val cameraPermissionLauncher = rememberLauncherForActivityResult(
        ActivityResultContracts.RequestPermission(),
    ) { granted ->
        if (granted) {
            showQuickScanner = true
        } else {
            store.showBanner(L("需要相机权限以扫描二维码", "Camera permission is required to scan QR codes"))
        }
    }

    fun openQuickScanner() {
        val granted = ContextCompat.checkSelfPermission(context, Manifest.permission.CAMERA) == PackageManager.PERMISSION_GRANTED
        if (granted) showQuickScanner = true
        else cameraPermissionLauncher.launch(Manifest.permission.CAMERA)
    }

    fun handleQuickScannedQr(raw: String) {
        val trimmed = raw.trim()
        val parsedWebQr = parseMeWebQr(trimmed)
        if (parsedWebQr != null) {
            pendingWebQrLink = trimmed
            pendingWebQrName = parsedWebQr.first
            pendingWebQrIsWeb = parsedWebQr.second
            return
        }
        if (isMeCloudInviteQr(trimmed)) {
            scope.launch {
                val body = LeverJson.encodeToString(buildJsonObject { put("qrLink", trimmed) })
                runCatching { LeverBridge.requestVoid("POST", "/native/cloud/invite/join", body) }
                    .onSuccess {
                        LeverHaptics.confirm(view)
                        cloudRefreshTick += 1
                        store.refreshAll(silent = false, forceReconnect = true)
                        store.showBanner(L("已通过邀请二维码加入 Lever Cloud 并完成背书", "Joined Lever Cloud via invite QR"))
                    }
                    .onFailure {
                        LeverHaptics.reject(view)
                        store.showBanner(it.message ?: L("加入云端账号失败", "Failed to join cloud account"))
                    }
            }
            return
        }
        scope.launch {
            store.pair(trimmed, Build.MODEL.orEmpty().ifBlank { "Android" })
                .onSuccess {
                    LeverHaptics.confirm(view)
                    store.showBanner(L("已配对新设备", "Paired new device"))
                }
                .onFailure {
                    LeverHaptics.reject(view)
                    store.showBanner(it.message ?: L("扫码配对失败", "QR pairing failed"))
                }
        }
    }

    if (showQuickScanner) {
        QrScannerFullScreen(
            onClose = { showQuickScanner = false },
            hint = if (cloudStatus?.signedIn == true) {
                L("对准网页登录、新设备添加或电脑配对二维码", "Align a web login, device invite, or pairing QR code")
            } else {
                L("对准已有设备的添加二维码或电脑配对二维码", "Align a cloud invite QR or computer pairing QR code")
            },
            onScanned = { code ->
                showQuickScanner = false
                LeverHaptics.confirm(view)
                handleQuickScannedQr(code)
            },
        )
        return
    }
    var reconnectPeer by remember { mutableStateOf<DirectPeerEndpoint?>(null) }
    var removePeerTarget by remember { mutableStateOf<DirectPeerEndpoint?>(null) }
    var pushBusy by remember { mutableStateOf(false) }

    val notifPermLauncher = rememberLauncherForActivityResult(
        ActivityResultContracts.RequestPermission(),
    ) { granted ->
        if (granted) {
            scope.launch {
                pushBusy = true
                store.setPushEnabled(true).onFailure { store.showBanner(it.message ?: L("开启推送失败", "Failed to enable push")) }
                pushBusy = false
            }
        } else {
            store.showBanner(L("请在系统设置中允许 Lever 发送通知", "Please allow Lever to send notifications in system settings"))
        }
    }

    Column(
        modifier = Modifier
            .fillMaxSize()
            .background(colors.canvas)
            .verticalScroll(rememberScrollState())
            .statusBarsPadding()
            .padding(horizontal = 16.dp, vertical = 10.dp),
        verticalArrangement = Arrangement.spacedBy(16.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Text(L("我", "Me"), style = MaterialTheme.typography.headlineSmall, color = colors.inkPrimary)
            Box(
                contentAlignment = Alignment.Center,
                modifier = Modifier
                    .size(36.dp)
                    .clip(CircleShape)
                    .background(colors.surfaceInset)
                    .border(0.5.dp, colors.hairline, CircleShape)
                    .iosPressClickable {
                        LeverHaptics.light(view)
                        openQuickScanner()
                    },
            ) {
                Icon(
                    imageVector = Icons.Outlined.QrCodeScanner,
                    contentDescription = L("扫一扫", "Scan QR Code"),
                    tint = colors.inkPrimary,
                    modifier = Modifier.size(18.dp),
                )
            }
        }

        // 0. Scheme A: Lever Cloud Identity Card
        MeAccountIdentityCard(
            cloud = cloudStatus,
            relay = relayStatus,
            onClick = {
                LeverHaptics.light(view)
                showCloudRelaySheet = true
            },
        )

        // 1. Paired Devices & Connection
        SettingsSection(title = L("已连接设备", "Connected devices")) {
            state.hostDevices.forEachIndexed { idx, dev ->
                if (idx > 0) HorizontalDivider(color = colors.hairline, thickness = 0.5.dp)
                val directEp = state.directPeers.firstOrNull { it.nodeId == dev.id }
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .padding(horizontal = 14.dp, vertical = 11.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.SpaceBetween,
                ) {
                    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(10.dp), modifier = Modifier.weight(1f)) {
                        Box(
                            modifier = Modifier
                                .size(8.dp)
                                .clip(CircleShape)
                                .background(if (dev.online) colors.runningEmerald else colors.inkTertiary),
                        )
                        Column {
                            Text(dev.name.ifBlank { dev.id }, style = MaterialTheme.typography.titleSmall, color = colors.inkPrimary)
                            val level = dev.node?.accessLevel ?: "chat"
                            val statusText = if (dev.online) L("在线", "Online") else state.conciseOfflineLabel(dev)
                            val route = dev.route?.trim().orEmpty()
                            val relayNode = if (dev.accessMode == "standalone_relay") {
                                null
                            } else {
                                dev.relayDisplayLabel
                                    ?: directEp?.relayDisplayLabel
                                    ?: state.cloudStatus?.devices?.firstOrNull { it.id == dev.id }?.relayDisplayLabel
                            }
                            val routeText = if (dev.online && route.isNotEmpty()) {
                                val label = when (route) {
                                    "lan" -> L("局域网", "LAN")
                                    "relay" -> if (!relayNode.isNullOrBlank()) {
                                        L("中继 $relayNode", "Relay $relayNode")
                                    } else {
                                        L("云端中继", "Relay")
                                    }
                                    "ssh" -> "SSH"
                                    else -> route.uppercase()
                                }
                                val rtt = dev.rttMs?.takeIf { it > 0L }?.let { " ${it}ms" }.orEmpty()
                                " · $label$rtt"
                            } else if (!dev.online && state.isCloudOrRelayPeer(dev)) {
                                if (dev.accessMode == "standalone_relay") " · ${L("自建中继", "Self-hosted Relay")}" else " · Lever Cloud"
                            } else {
                                ""
                            }
                            Text(
                                text = L("$statusText$routeText · 权限：$level", "$statusText$routeText · Access: $level") + (dev.node?.leverVersion?.let { " · v$it" }.orEmpty()),
                                style = MaterialTheme.typography.bodySmall,
                                color = if (dev.online) colors.inkTertiary else colors.approvalAmber,
                            )
                        }
                    }
                    if (directEp != null) {
                        Row(horizontalArrangement = Arrangement.spacedBy(6.dp), verticalAlignment = Alignment.CenterVertically) {
                            Text(
                                text = L("重连", "Reconnect"),
                                fontSize = 12.sp,
                                color = colors.inkPrimary,
                                modifier = Modifier
                                    .clip(RoundedCornerShape(8.dp))
                                    .background(colors.surfaceInset)
                                    .iosPressClickable { reconnectPeer = directEp }
                                    .padding(horizontal = 9.dp, vertical = 5.dp),
                            )
                            Text(
                                text = L("移除", "Remove"),
                                fontSize = 12.sp,
                                color = colors.unreadRed,
                                modifier = Modifier
                                    .clip(RoundedCornerShape(8.dp))
                                    .background(colors.unreadRedSoft)
                                    .iosPressClickable { removePeerTarget = directEp }
                                    .padding(horizontal = 9.dp, vertical = 5.dp),
                            )
                        }
                    }
                }
            }
            if (state.hostDevices.isEmpty()) {
                Text(
                    text = if (state.isDemoMode) {
                        L("当前为本地离线演示模式 (Demo)", "Local offline demo mode (Demo)")
                    } else {
                        L("已通过 Lever Cloud / 自建中继或局域网直连", "Connected via Lever Cloud, Self-hosted Relay, or Direct LAN")
                    },
                    style = MaterialTheme.typography.bodySmall,
                    color = colors.inkSecondary,
                    modifier = Modifier.padding(14.dp),
                )
            }
            if (onOpenAddPairing != null && !state.isDemoMode) {
                HorizontalDivider(color = colors.hairline, thickness = 0.5.dp)
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .iosPressClickable {
                            LeverHaptics.light(view)
                            onOpenAddPairing()
                        }
                        .padding(horizontal = 14.dp, vertical = 12.dp),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                        Icon(Icons.Outlined.Add, contentDescription = null, tint = colors.inkSecondary, modifier = Modifier.size(19.dp))
                        Text(L("配对新设备", "Pair Another Device"), style = MaterialTheme.typography.bodyMedium, color = colors.inkPrimary)
                    }
                    Icon(Icons.Outlined.ChevronRight, contentDescription = null, tint = colors.inkTertiary, modifier = Modifier.size(18.dp))
                }
            }
            HorizontalDivider(color = colors.hairline, thickness = 0.5.dp)
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .iosPressClickable {
                        LeverHaptics.light(view)
                        state.hostDevices.forEach { store.fetchUsageOverview(it.id) }
                        showUsageSheet = true
                    }
                    .padding(horizontal = 14.dp, vertical = 12.dp),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    Icon(Icons.Outlined.DataUsage, contentDescription = null, tint = colors.inkSecondary, modifier = Modifier.size(18.dp))
                    Text(L("设备用量与订阅额度", "Device usage & plan limits"), style = MaterialTheme.typography.bodyMedium, color = colors.inkPrimary)
                }
                Icon(Icons.Outlined.ChevronRight, contentDescription = null, tint = colors.inkTertiary, modifier = Modifier.size(18.dp))
            }
            val hasAdminHost = state.hostDevices.any { it.online && !it.draining && it.node?.accessLevel == "admin" }
            if (hasAdminHost) {
                HorizontalDivider(color = colors.hairline, thickness = 0.5.dp)
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .iosPressClickable {
                            LeverHaptics.light(view)
                            showAgentCollabSheet = true
                        }
                        .padding(horizontal = 14.dp, vertical = 12.dp),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        Icon(Icons.Outlined.AdminPanelSettings, contentDescription = null, tint = colors.inkSecondary, modifier = Modifier.size(18.dp))
                        Text(L("Agent 权限与协作策略", "Agent permissions & collaboration"), style = MaterialTheme.typography.bodyMedium, color = colors.inkPrimary)
                    }
                    Icon(Icons.Outlined.ChevronRight, contentDescription = null, tint = colors.inkTertiary, modifier = Modifier.size(18.dp))
                }
                HorizontalDivider(color = colors.hairline, thickness = 0.5.dp)
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .iosPressClickable {
                            LeverHaptics.light(view)
                            showArchivedAgentsSheet = true
                        }
                        .padding(horizontal = 14.dp, vertical = 12.dp),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        Icon(Icons.Outlined.Archive, contentDescription = null, tint = colors.inkSecondary, modifier = Modifier.size(18.dp))
                        Text(L("已归档 Agent", "Archived agents"), style = MaterialTheme.typography.bodyMedium, color = colors.inkPrimary)
                    }
                    Icon(Icons.Outlined.ChevronRight, contentDescription = null, tint = colors.inkTertiary, modifier = Modifier.size(18.dp))
                }
            }
        }

        // 2. Push Notifications & Lockscreen Live Progress
        SettingsSection(title = L("通知与锁屏实时进度", "Notifications & live progress")) {
            val pushEnabled = state.coreStatus.pushEnabled == true || state.pushSettings.enabled
            SettingsSwitchRow(
                title = L("系统锁屏通知", "Push notifications"),
                subtitle = if (state.pushSettings.available || state.pushTargets.anyAvailable) {
                    L("待审批、失败与完成结果即时推送", "Instant alerts for approvals, failures, and completed runs")
                } else {
                    L("登录 Lever Cloud 或配置推送服务后可用", "Sign in to Lever Cloud or configure push notifications to enable")
                },
                checked = pushEnabled,
                enabled = !pushBusy,
                onCheckedChange = { want ->
                    LeverHaptics.light(view)
                    if (want && Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU && !LiveProgressNotifier.canPostNotifications(context)) {
                        notifPermLauncher.launch(Manifest.permission.POST_NOTIFICATIONS)
                    } else {
                        scope.launch {
                            pushBusy = true
                            store.setPushEnabled(want).onFailure { store.showBanner(it.message ?: L("推送切换失败", "Failed to update push setting")) }
                            pushBusy = false
                        }
                    }
                },
            )
            HorizontalDivider(color = colors.hairline, thickness = 0.5.dp)

            // Push Display Privacy Mode
            Column(modifier = Modifier.padding(horizontal = 14.dp, vertical = 10.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                Text(L("通知预览隐私", "Notification preview privacy"), style = MaterialTheme.typography.bodyMedium, color = colors.inkPrimary)
                SegmentedOptionRow(
                    options = PushDisplayMode.entries.map { it to it.label },
                    selected = state.pushDisplayMode,
                    onSelect = { store.setPushDisplayMode(it) },
                )
            }
            HorizontalDivider(color = colors.hairline, thickness = 0.5.dp)

            // Live Progress Mode (Android equivalent of iOS Live Activity)
            Column(modifier = Modifier.padding(horizontal = 14.dp, vertical = 10.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                Text(L("锁屏实时进度卡片", "Lock screen live progress"), style = MaterialTheme.typography.bodyMedium, color = colors.inkPrimary)
                SegmentedOptionRow(
                    options = LiveProgressMode.entries.map { it to it.label },
                    selected = state.liveProgressMode,
                    onSelect = { store.setLiveProgressMode(it) },
                )
                Text(state.liveProgressMode.descriptionText, style = MaterialTheme.typography.bodySmall, color = colors.inkTertiary)
            }
            HorizontalDivider(color = colors.hairline, thickness = 0.5.dp)

            SettingsSwitchRow(
                title = L("桌面端活跃时静默推送", "Silence when desktop is active"),
                subtitle = L("正在电脑前操作时减少手机重复弹窗", "Reduce duplicate phone alerts while using your computer"),
                checked = state.pushSettings.silenceWhenDesktopActive != false,
                onCheckedChange = { v ->
                    scope.launch { store.updatePushPreferences(PushPreferencesRequest(silenceWhenDesktopActive = v)) }
                },
            )
            HorizontalDivider(color = colors.hairline, thickness = 0.5.dp)

            if (pushEnabled) {
                SettingsSwitchRow(
                    title = L("待审批与提问", "Approvals & questions"),
                    subtitle = L("Agent 等待你确认命令、权限或回答问题时立即提醒", "Alert immediately when an Agent waits for approval, permission, or input"),
                    checked = state.pushSettings.notifyRequests != false,
                    onCheckedChange = { v ->
                        scope.launch { store.updatePushPreferences(PushPreferencesRequest(notifyRequests = v)) }
                    },
                )
                HorizontalDivider(color = colors.hairline, thickness = 0.5.dp)

                SettingsSwitchRow(
                    title = L("主动提醒与巡检通知", "Watch & Agent alerts"),
                    subtitle = L("巡检或 Agent 主动发起 notify 提醒时立即推送，不受「任务运行完成」开关影响", "Alert when a watch or Agent sends an explicit notify alert, independent of Completed Runs"),
                    checked = state.pushSettings.notifyAlerts != false,
                    onCheckedChange = { v ->
                        scope.launch { store.updatePushPreferences(PushPreferencesRequest(notifyAlerts = v)) }
                    },
                )
                HorizontalDivider(color = colors.hairline, thickness = 0.5.dp)

                SettingsSwitchRow(
                    title = L("任务运行完成", "Completed runs"),
                    subtitle = L("对话或话题任务执行完成并产出回复时提醒", "Alert when a chat or topic run finishes with a response"),
                    checked = state.pushSettings.notifyResults != false,
                    onCheckedChange = { v ->
                        scope.launch { store.updatePushPreferences(PushPreferencesRequest(notifyResults = v)) }
                    },
                )
                HorizontalDivider(color = colors.hairline, thickness = 0.5.dp)

                SettingsSwitchRow(
                    title = L("任务运行失败", "Failed runs"),
                    subtitle = L("任务异常中断、超时或报错时提醒", "Alert when a run fails, errors, or times out"),
                    checked = state.pushSettings.notifyFailures != false,
                    onCheckedChange = { v ->
                        scope.launch { store.updatePushPreferences(PushPreferencesRequest(notifyFailures = v)) }
                    },
                )
                HorizontalDivider(color = colors.hairline, thickness = 0.5.dp)
            }

            SettingsSwitchRow(
                title = L("任务截止本地定时提醒", "Local task deadline reminders"),
                subtitle = L("断网离线时依旧准点触发，支持推迟 15 分钟 / 1 小时", "Fires on time even offline, with 15m / 1h snooze actions"),
                checked = state.deadlineRemindersEnabled,
                onCheckedChange = { store.setDeadlineRemindersEnabled(it) },
            )
            HorizontalDivider(color = colors.hairline, thickness = 0.5.dp)

            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(horizontal = 14.dp, vertical = 10.dp),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Text(
                    text = L("系统通知渠道设置", "System notification channels"),
                    style = MaterialTheme.typography.bodyMedium,
                    color = colors.inkPrimary,
                    modifier = Modifier.iosPressClickable {
                        val intent = Intent(Settings.ACTION_APP_NOTIFICATION_SETTINGS).apply {
                            putExtra(Settings.EXTRA_APP_PACKAGE, context.packageName)
                        }
                        runCatching { context.startActivity(intent) }
                    },
                )
                if (pushEnabled) {
                    Text(
                        text = L("发送测试推送", "Send test push"),
                        fontSize = 12.5.sp,
                        fontWeight = FontWeight.Medium,
                        color = colors.inkPrimary,
                        modifier = Modifier
                            .clip(RoundedCornerShape(8.dp))
                            .background(colors.surfaceInset)
                            .iosPressClickable {
                                scope.launch {
                                    store.sendTestPush().onFailure { store.showBanner(it.message ?: L("测试推送失败", "Failed to send test push")) }
                                }
                            }
                            .padding(horizontal = 10.dp, vertical = 5.dp),
                    )
                }
            }
        }

        // 3. Appearance & Sorting
        SettingsSection(title = L("外观与排序", "Appearance & sorting")) {
            Column(modifier = Modifier.padding(horizontal = 14.dp, vertical = 10.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                Text(L("主题外观", "Theme"), style = MaterialTheme.typography.bodyMedium, color = colors.inkPrimary)
                SegmentedOptionRow(
                    options = AppThemePreference.entries.map { it to it.label },
                    selected = state.themePreference,
                    onSelect = { store.setThemePreference(it) },
                )
            }
            HorizontalDivider(color = colors.hairline, thickness = 0.5.dp)
            Column(modifier = Modifier.padding(horizontal = 14.dp, vertical = 10.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                Text(L("界面语言", "Language"), style = MaterialTheme.typography.bodyMedium, color = colors.inkPrimary)
                SegmentedOptionRow(
                    options = AppLanguagePreference.entries.map { it to it.label },
                    selected = state.languagePreference,
                    onSelect = { store.setLanguagePreference(it) },
                )
            }
            HorizontalDivider(color = colors.hairline, thickness = 0.5.dp)
            Column(modifier = Modifier.padding(horizontal = 14.dp, vertical = 10.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                Text(L("话题排序方式", "Topic sorting"), style = MaterialTheme.typography.bodyMedium, color = colors.inkPrimary)
                SegmentedOptionRow(
                    options = TopicSortPreference.entries.map { it to it.label },
                    selected = state.topicSortPreference,
                    onSelect = { store.setTopicSortPreference(it) },
                )
            }
            HorizontalDivider(color = colors.hairline, thickness = 0.5.dp)
            SettingsSwitchRow(
                title = L("待审批优先置顶", "Prioritize pending approvals"),
                subtitle = L("有等待审批或提问的 Agent 自动排在列表靠前", "Automatically place agents with pending approvals or questions at the top"),
                checked = state.prioritizePendingApprovals,
                onCheckedChange = { store.setPrioritizePendingApprovals(it) },
            )
        }

        // 4. Storage & Danger Zone
        SettingsSection(title = L("数据与账号", "Data & account")) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .iosPressClickable {
                        LeverHaptics.light(view)
                        store.clearMediaCache()
                    }
                    .padding(horizontal = 14.dp, vertical = 12.dp),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Text(L("清理图片与媒体缓存", "Clear image & media cache"), style = MaterialTheme.typography.bodyMedium, color = colors.inkPrimary)
                Icon(Icons.Outlined.CleaningServices, contentDescription = null, tint = colors.inkTertiary, modifier = Modifier.size(18.dp))
            }
            HorizontalDivider(color = colors.hairline, thickness = 0.5.dp)
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .iosPressClickable { showUnpairDialog = true }
                    .padding(horizontal = 14.dp, vertical = 12.dp),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Text(
                    if (state.isDemoMode) L("退出演示模式并清空示例缓存", "Exit demo mode & clear sample cache") else L("解除设备配对并清空本地缓存", "Unpair device & clear local cache"),
                    style = MaterialTheme.typography.bodyMedium,
                    color = colors.unreadRed,
                )
                Icon(Icons.Outlined.LinkOff, contentDescription = null, tint = colors.unreadRed, modifier = Modifier.size(18.dp))
            }
        }

        Text(
            text = L(
                "Lever Android v${BuildConfig.VERSION_NAME} · 原生 Jetpack Compose + 共享 Go Core",
                "Lever Android v${BuildConfig.VERSION_NAME} · Native Jetpack Compose + Shared Go Core",
            ),
            style = MaterialTheme.typography.bodySmall,
            color = colors.inkTertiary,
            modifier = Modifier.align(Alignment.CenterHorizontally).padding(bottom = 24.dp),
        )
    }

    if (showCloudRelaySheet) {
        CloudRelaySheet(
            store = store,
            onDismiss = { showCloudRelaySheet = false },
        )
    }

    if (showAgentCollabSheet) {
        AgentCollaborationSettingsSheet(
            devices = state.hostDevices,
            store = store,
            onDismiss = { showAgentCollabSheet = false },
        )
    }

    if (showArchivedAgentsSheet) {
        ArchivedAgentsSheet(
            devices = state.hostDevices,
            spaceId = state.spaceId,
            store = store,
            onDismiss = { showArchivedAgentsSheet = false },
        )
    }

    if (showUnpairDialog) {
        AlertDialog(
            onDismissRequest = { showUnpairDialog = false },
            containerColor = colors.surface,
            title = { Text(if (state.isDemoMode) L("退出演示模式？", "Exit demo mode?") else L("解除配对？", "Unpair device?"), color = colors.inkPrimary) },
            text = {
                Text(
                    if (state.isDemoMode) L("将退出本地演示工作区并清除示例缓存，返回配对页。", "Exit the local demo workspace, clear sample cache, and return to pairing.")
                    else L("将撤销当前手机凭证，并清除本地 SQLite 缓存、媒体缓存与推送注册。", "Revoke this phone's credentials and clear local SQLite cache, media cache, and push registration."),
                    color = colors.inkSecondary,
                )
            },
            confirmButton = {
                TextButton(
                    onClick = {
                        showUnpairDialog = false
                        scope.launch { store.unpair() }
                    },
                ) { Text(if (state.isDemoMode) L("退出演示", "Exit demo") else L("解除配对", "Unpair"), color = colors.unreadRed, fontWeight = FontWeight.SemiBold) }
            },
            dismissButton = {
                TextButton(onClick = { showUnpairDialog = false }) { Text(L("取消", "Cancel"), color = colors.inkPrimary) }
            },
        )
    }

    reconnectPeer?.let { peer ->
        val liveDev = state.hostDevices.firstOrNull { it.id == peer.nodeId }
        val isCloudOrRelay = liveDev?.let { state.isCloudOrRelayPeer(it) }
            ?: (peer.cloudManaged == true || peer.accessMode == "cloud" || peer.accessMode == "standalone_relay")
        val stage = liveDev?.let { state.effectiveDisconnectStage(it) }
            ?: (peer.disconnectStage?.takeIf { it.isNotBlank() } ?: if (isCloudOrRelay) "relay_unreachable" else "lan_unreachable")
        val isStandaloneRelay = peer.accessMode == "standalone_relay" || liveDev?.accessMode == "standalone_relay"
        val isRemoteServer = liveDev?.role == "executor" || liveDev?.platform?.equals("linux", ignoreCase = true) == true
        val relayNode = if (isStandaloneRelay) {
            null
        } else {
            liveDev?.relayDisplayLabel
                ?: peer.relayDisplayLabel
                ?: state.cloudStatus?.devices?.firstOrNull { it.id == peer.nodeId }?.relayDisplayLabel
        }
        val relayLabel = when {
            isStandaloneRelay -> L("自建中继", "Self-hosted Relay")
            !relayNode.isNullOrBlank() -> L("云端中继 ($relayNode)", "Cloud Relay ($relayNode)")
            else -> L("云端中继", "Cloud Relay")
        }
        val diagnosisText = when {
            liveDev?.online == true -> L("当前已在线，可点按立即刷新连接状态。", "Connected. Tap below to refresh the connection.")
            stage == "local_offline" -> L("本机无可用网络，请检查 Wi-Fi 或移动数据后重试。", "No internet on this phone. Check Wi-Fi or mobile data and retry.")
            stage == "cloud_auth_expired" -> L("Lever Cloud 登录态已过期，请前往账号页重新登录。", "Lever Cloud session expired. Sign in again to restore access.")
            stage == "cloud_unreachable" -> L("本机无法连接 Lever Cloud 控制面，请检查网络后重试。", "Cannot reach Lever Cloud control plane. Check network and retry.")
            stage == "relay_timeout" -> L("等待目标节点响应超时。请检查两端网络，确认节点在线并运行 Lever 后重试。", "Timed out waiting for the host. Check both connections and make sure Lever is running, then retry.")
            stage == "relay_unreachable" -> if (isStandaloneRelay) {
                L("本机 ↔ 自建中继连接中断，请检查网络或中继服务状态后重试。", "Phone ↔ Self-hosted Relay disconnected. Check network or relay server and retry.")
            } else {
                L("本机 ↔ 云端中继连接中断，请检查当前网络/代理后点击立即重连。", "Phone ↔ Cloud Relay disconnected. Check network/proxy and retry.")
            }
            stage == "host_offline" -> if (isRemoteServer) {
                L("本机已连上$relayLabel，但远端节点当前离线（可能容器已重启或 Lever 服务未运行，可在桌面端通过 SSH 一键唤醒）。", "Phone ↔ $relayLabel is reachable, but the remote node is offline (its daemon may have stopped; wake it via SSH from Desktop).")
            } else {
                L("本机已连上$relayLabel，但目标电脑当前离线（可能已休眠或未启动 Lever）。", "Phone ↔ $relayLabel is reachable, but the target computer is offline.")
            }
            else -> L("局域网未连接，可点按立即重试或在下方更新目标节点的局域网 IP:Port。", "LAN disconnected. Retry or update the host's LAN IP:Port below.")
        }
        var addrInput by remember(peer.nodeId) { mutableStateOf(peer.lanAddr.orEmpty()) }
        var showLanOverride by remember(peer.nodeId) { mutableStateOf(!isCloudOrRelay) }
        var busy by remember { mutableStateOf(false) }
        var retryErr by remember(peer.nodeId) { mutableStateOf<String?>(null) }
        AlertDialog(
            onDismissRequest = { reconnectPeer = null },
            containerColor = colors.surface,
            title = {
                Text(
                    if (isCloudOrRelay) L("连接诊断与重连", "Connection & Reconnect")
                    else L("局域网重连 ${peer.hostName.ifBlank { peer.nodeId }}", "LAN Reconnect ${peer.hostName.ifBlank { peer.nodeId }}"),
                    color = colors.inkPrimary,
                )
            },
            text = {
                Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                    if (isCloudOrRelay) {
                        val hop1Ok = liveDev?.online == true || stage == "host_offline"
                        val hop2Ok = liveDev?.online == true
                        Text(
                            text = "${L("本机", "Phone")} ${if (hop1Ok) "✓" else if (stage == "relay_timeout") "?" else "✗"} → $relayLabel ${if (hop2Ok) "✓" else if (hop1Ok) "✗" else "?"} → ${peer.hostName.ifBlank { L("目标节点", "Host") }}",
                            style = MaterialTheme.typography.labelMedium,
                            fontWeight = FontWeight.SemiBold,
                            color = if (hop2Ok) colors.runningEmerald else if (hop1Ok) colors.approvalAmber else colors.unreadRed,
                        )
                    }
                    Text(
                        diagnosisText,
                        style = MaterialTheme.typography.bodySmall,
                        color = colors.inkSecondary,
                    )
                    if (liveDev?.online != true && stage == "relay_unreachable") {
                        (liveDev?.disconnectReason ?: peer.disconnectReason)?.takeIf { it.isNotBlank() }?.let {
                            Text(it, style = MaterialTheme.typography.bodySmall, color = colors.inkSecondary)
                        }
                    }
                    if (!retryErr.isNullOrBlank()) {
                        Text(
                            retryErr.orEmpty(),
                            style = MaterialTheme.typography.bodySmall,
                            color = colors.unreadRed,
                        )
                    }
                    if (isCloudOrRelay && stage == "cloud_auth_expired") {
                        TextButton(
                            onClick = {
                                reconnectPeer = null
                                showCloudRelaySheet = true
                            },
                        ) {
                            Text(L("前往重新登录 Lever Cloud", "Open Lever Cloud Sign-In"), color = colors.inkPrimary, fontWeight = FontWeight.SemiBold)
                        }
                    }
                    if (isCloudOrRelay && !showLanOverride) {
                        Text(
                            text = L("高级：手动填写同局域网直连 IP ▾", "Advanced: Manual LAN IP ▾"),
                            style = MaterialTheme.typography.labelSmall,
                            color = colors.inkTertiary,
                            modifier = Modifier.iosPressClickable { showLanOverride = true },
                        )
                    }
                    if (showLanOverride) {
                        OutlinedTextField(
                            value = addrInput,
                            onValueChange = { addrInput = it },
                            placeholder = { Text("192.168.x.x:4779") },
                            singleLine = true,
                            modifier = Modifier.fillMaxWidth(),
                            shape = RoundedCornerShape(10.dp),
                        )
                    }
                }
            },
            confirmButton = {
                TextButton(
                    enabled = !busy,
                    onClick = {
                        busy = true
                        retryErr = null
                        scope.launch {
                            if (showLanOverride && addrInput.isNotBlank() && (!isCloudOrRelay || addrInput.trim() != peer.lanAddr.orEmpty())) {
                                store.reconnectDirectPeer(peer.nodeId, addrInput)
                                    .onSuccess { reconnectPeer = null }
                                    .onFailure { retryErr = it.message ?: L("重连失败", "Reconnect failed") }
                            } else {
                                store.reconnectPeer(peer.nodeId)
                                    .onSuccess { dev ->
                                        if (dev.online) {
                                            reconnectPeer = null
                                        } else {
                                            retryErr = state.conciseOfflineLabel(dev)
                                        }
                                    }
                                    .onFailure { retryErr = it.message ?: L("重连失败", "Reconnect failed") }
                            }
                            busy = false
                        }
                    },
                ) { Text(if (busy) L("重连中…", "Retrying…") else L("立即重连", "Retry Now"), color = colors.inkPrimary, fontWeight = FontWeight.SemiBold) }
            },
            dismissButton = {
                TextButton(onClick = { reconnectPeer = null }) { Text(L("关闭", "Close"), color = colors.inkSecondary) }
            },
        )
    }

    removePeerTarget?.let { peer ->
        AlertDialog(
            onDismissRequest = { removePeerTarget = null },
            containerColor = colors.surface,
            title = { Text(L("移除直连设备", "Remove Direct Device"), color = colors.inkPrimary) },
            text = {
                Text(
                    L("确定移除「${peer.hostName.ifBlank { peer.nodeId }}」吗？其他已连接设备不受影响。", "Remove \"${peer.hostName.ifBlank { peer.nodeId }}\"? Other paired devices remain connected."),
                    color = colors.inkSecondary,
                )
            },
            confirmButton = {
                TextButton(
                    onClick = {
                        removePeerTarget = null
                        scope.launch {
                            store.removeDirectPeer(peer.nodeId)
                                .onFailure { store.showBanner(it.message ?: L("移除失败", "Failed to remove device")) }
                        }
                    },
                ) { Text(L("移除", "Remove"), color = colors.unreadRed, fontWeight = FontWeight.SemiBold) }
            },
            dismissButton = {
                TextButton(onClick = { removePeerTarget = null }) { Text(L("取消", "Cancel"), color = colors.inkSecondary) }
            },
        )
    }

    pendingWebQrLink?.let { qrLink ->
        val isWeb = pendingWebQrIsWeb
        val targetName = pendingWebQrName
        var persistentWeb by remember(qrLink) { mutableStateOf(false) }
        AlertDialog(
            onDismissRequest = { pendingWebQrLink = null },
            containerColor = colors.surface,
            title = {
                Text(
                    if (isWeb) L("批准网页登录？", "Approve Web Login?")
                    else L("批准新设备登录并背书？", "Approve New Device Login?"),
                    color = colors.inkPrimary,
                )
            },
            text = {
                Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                    Text(
                        if (isWeb) {
                            L(
                                "为「$targetName」选择登录期限：借用或公共电脑请选「临时登录（7 天）」；本人常用电脑可选「长期登录」，随时可撤销。",
                                "Choose access duration for \"$targetName\": Temporary (7 days) for shared computers, or Keep Signed In for your own computer.",
                            )
                        } else {
                            L(
                                "将允许「$targetName」登录你的 Lever Cloud 账号并自动签发端到端背书。",
                                "Signs \"$targetName\" into your Lever Cloud account with E2EE endorsement.",
                            )
                        },
                        color = colors.inkSecondary,
                    )
                    if (isWeb) {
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
                        val persistent = isWeb && persistentWeb
                        pendingWebQrLink = null
                        scope.launch {
                            val body = LeverJson.encodeToString(
                                buildJsonObject {
                                    put("qrLink", qrLink)
                                    if (persistent) put("persistent", true)
                                },
                            )
                            runCatching { LeverBridge.requestVoid("POST", "/native/cloud/web-qr/approve", body) }
                                .onSuccess {
                                    LeverHaptics.confirm(view)
                                    cloudRefreshTick += 1
                                    store.showBanner(
                                        when {
                                            !isWeb -> L("已批准「$targetName」登录并完成端到端背书", "Approved & endorsed \"$targetName\"")
                                            persistent -> L("已批准「$targetName」长期登录", "Approved \"$targetName\" (persistent)")
                                            else -> L("已批准「$targetName」临时登录（7 天自动过期）", "Approved \"$targetName\" (7 days)")
                                        },
                                    )
                                }
                                .onFailure {
                                    LeverHaptics.reject(view)
                                    store.showBanner(it.message ?: L("批准登录失败", "Failed to approve login"))
                                }
                        }
                    },
                ) {
                    Text(
                        when {
                            !isWeb -> L("批准并背书", "Approve & Endorse")
                            persistentWeb -> L("批准（长期有效）", "Approve (Persistent)")
                            else -> L("批准（7 天有效）", "Approve (7 days)")
                        },
                        color = colors.inkPrimary,
                        fontWeight = FontWeight.SemiBold,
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

    if (showUsageSheet) {
        UsageOverviewSheet(state = state, onDismiss = { showUsageSheet = false })
    }
}

@Composable
private fun SettingsSection(
    title: String,
    content: @Composable ColumnScope.() -> Unit,
) {
    val colors = LeverTheme.colors
    Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
        Text(title, style = MaterialTheme.typography.labelMedium, color = colors.inkTertiary, modifier = Modifier.padding(start = 4.dp))
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .clip(RoundedCornerShape(14.dp))
                .background(colors.surface)
                .border(0.5.dp, colors.hairline, RoundedCornerShape(14.dp)),
            content = content,
        )
    }
}

@Composable
private fun SettingsSwitchRow(
    title: String,
    subtitle: String,
    checked: Boolean,
    enabled: Boolean = true,
    onCheckedChange: (Boolean) -> Unit,
) {
    val colors = LeverTheme.colors
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .padding(horizontal = 14.dp, vertical = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.SpaceBetween,
    ) {
        Column(modifier = Modifier.weight(1f).padding(end = 12.dp)) {
            Text(title, style = MaterialTheme.typography.bodyMedium, color = colors.inkPrimary)
            Text(subtitle, style = MaterialTheme.typography.bodySmall, color = colors.inkTertiary)
        }
        Switch(checked = checked, onCheckedChange = onCheckedChange, enabled = enabled)
    }
}

@Composable
private fun <T> SegmentedOptionRow(
    options: List<Pair<T, String>>,
    selected: T,
    onSelect: (T) -> Unit,
) {
    val colors = LeverTheme.colors
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(11.dp))
            .background(colors.surfaceInset)
            .padding(3.dp),
    ) {
        options.forEach { (value, label) ->
            val picked = value == selected
            Box(
                contentAlignment = Alignment.Center,
                modifier = Modifier
                    .weight(1f)
                    .clip(RoundedCornerShape(8.dp))
                    .background(if (picked) colors.segmentedThumb else Color.Transparent)
                    .iosPressClickable { onSelect(value) }
                    .padding(horizontal = 4.dp, vertical = 6.dp),
            ) {
                Text(
                    text = label,
                    fontSize = 12.5.sp,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    fontWeight = if (picked) FontWeight.SemiBold else FontWeight.Normal,
                    color = if (picked) colors.inkPrimary else colors.inkSecondary,
                )
            }
        }
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun UsageOverviewSheet(
    state: LeverUiState,
    onDismiss: () -> Unit,
) {
    val colors = LeverTheme.colors
    ModalBottomSheet(onDismissRequest = onDismiss, containerColor = colors.canvas) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .verticalScroll(rememberScrollState())
                .padding(horizontal = 16.dp)
                .padding(bottom = 32.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            Text(L("用量与订阅额度", "Usage & plan limits"), style = MaterialTheme.typography.titleMedium, color = colors.inkPrimary)
            state.hostDevices.forEach { dev ->
                val overview = state.usageByDevice[dev.id]
                val loading = dev.id in state.usageLoadingDevices
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(14.dp))
                        .background(colors.surface)
                        .border(0.5.dp, colors.hairline, RoundedCornerShape(14.dp))
                        .padding(14.dp),
                    verticalArrangement = Arrangement.spacedBy(10.dp),
                ) {
                    Text(dev.name.ifBlank { dev.id }, style = MaterialTheme.typography.titleSmall, color = colors.inkPrimary)
                    when {
                        loading && overview == null -> CircularProgressIndicator(modifier = Modifier.size(18.dp), strokeWidth = 2.dp, color = colors.inkSecondary)
                        overview == null -> Text(state.usageErrorByDevice[dev.id] ?: L("暂无用量数据", "No usage data yet"), style = MaterialTheme.typography.bodySmall, color = colors.inkTertiary)
                        else -> {
                            overview.local?.let { loc ->
                                Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceBetween) {
                                    UsageMetricTile(L("今日 Tokens", "Today's tokens"), formatTokens(loc.today.tokens))
                                    UsageMetricTile(L("7日 Tokens", "7d tokens"), formatTokens(loc.last7d.tokens))
                                    UsageMetricTile(L("7日费用", "7d cost"), String.format(Locale.US, "$%.2f", loc.last7d.costUsd))
                                }
                            }
                            overview.subscriptions.forEach { sub ->
                                Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                                    Text(sub.name, style = MaterialTheme.typography.labelMedium, color = colors.inkPrimary)
                                    if (sub.windows.isEmpty() && sub.notice == "read_failed") {
                                        Text(
                                            L("暂时无法读取实时额度，请稍后重试", "Unable to read live quota. Try again later."),
                                            fontSize = 11.5.sp,
                                            color = colors.inkTertiary,
                                        )
                                    } else {
                                        if (sub.stale == true || sub.notice == "last_reading") {
                                            Text(
                                                L("上次成功读取的额度", "Last successful reading"),
                                                fontSize = 11.sp,
                                                color = colors.inkTertiary,
                                            )
                                        }
                                        sub.windows.forEach { win ->
                                            val pct = (win.usedPercent / 100.0).toFloat().coerceIn(0f, 1f)
                                            Row(
                                                modifier = Modifier.fillMaxWidth(),
                                                horizontalArrangement = Arrangement.SpaceBetween,
                                            ) {
                                                Text(win.group ?: win.id, fontSize = 11.5.sp, color = colors.inkSecondary)
                                                Text("${win.usedPercent.toInt()}%", fontSize = 11.5.sp, fontFamily = MonoCodeFamily, color = colors.inkPrimary, style = TabularNumberStyle)
                                            }
                                            LinearProgressIndicator(
                                                progress = { pct },
                                                modifier = Modifier.fillMaxWidth().height(5.dp).clip(RoundedCornerShape(3.dp)),
                                                color = if (pct > 0.85f) colors.approvalAmber else colors.inkPrimary,
                                                trackColor = colors.surfaceInset,
                                            )
                                        }
                                    }
                                }
                            }
                        }
                    }
                }
            }
        }
    }
}

@Composable
private fun UsageMetricTile(label: String, value: String) {
    val colors = LeverTheme.colors
    Column {
        Text(label, fontSize = 11.sp, color = colors.inkTertiary)
        Text(value, fontSize = 15.sp, fontWeight = FontWeight.SemiBold, color = colors.inkPrimary, style = TabularNumberStyle)
    }
}

private fun formatTokens(count: Long): String = when {
    count >= 1_000_000L -> String.format(Locale.US, "%.1fM", count / 1_000_000.0)
    count >= 1_000L -> String.format(Locale.US, "%.1fK", count / 1_000.0)
    else -> count.toString()
}

private fun formatCloudBytesCompact(bytes: Long): String {
    if (bytes <= 0L) return "0 B"
    val units = arrayOf("B", "KB", "MB", "GB", "TB")
    var value = bytes.toDouble()
    var idx = 0
    while (value >= 1024.0 && idx < units.lastIndex) {
        value /= 1024.0
        idx += 1
    }
    return if (value >= 10.0 || idx == 0) {
        String.format(Locale.US, "%.0f %s", value, units[idx])
    } else {
        String.format(Locale.US, "%.1f %s", value, units[idx])
    }
}

private fun isMeCloudInviteQr(raw: String): Boolean {
    val uri = runCatching { Uri.parse(raw.trim()) }.getOrNull() ?: return false
    return uri.scheme.equals("leverdevice", ignoreCase = true) && uri.host.equals("cloud-invite", ignoreCase = true)
}

private fun parseMeWebQr(raw: String): Pair<String, Boolean>? {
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

@Composable
private fun MeAccountIdentityCard(
    cloud: CloudStatusResponse?,
    relay: RelayConfigStatus?,
    onClick: () -> Unit,
) {
    val colors = LeverTheme.colors
    val isSignedIn = cloud?.signedIn == true
    val email = cloud?.email?.trim().orEmpty()
    val handle = resolveCloudDisplayName(cloud?.displayName, cloud?.email)
    val planLabel = cloud?.entitlements?.plan?.trim()?.takeIf { it.isNotEmpty() }?.uppercase(Locale.US)
    val activeDeviceCount = cloud?.devices?.count { it.revokedAt.isNullOrBlank() } ?: 0

    val signedInMeta = remember(cloud, activeDeviceCount) {
        if (cloud == null || !cloud.signedIn) {
            ""
        } else if (!cloud.endorsed) {
            L("等待已有设备批准背书", "Waiting for device endorsement")
        } else {
            buildList {
                add(L("在线", "Online"))
                if (activeDeviceCount > 0) {
                    add(L("$activeDeviceCount 台设备", "$activeDeviceCount devices"))
                } else {
                    add(if (cloud.isRoot) L("根设备", "Root") else L("已背书", "Endorsed"))
                }
                val ent = cloud.entitlements
                if (ent != null) {
                    if (ent.isUnmetered) {
                        add(L("不限流量", "Unlimited"))
                    } else if (ent.monthlyRelayBytes > 0L) {
                        val used = (ent.usedBytesIn + ent.usedBytesOut).coerceAtLeast(0L)
                        add("${formatCloudBytesCompact(used)} / ${formatCloudBytesCompact(ent.monthlyRelayBytes)}")
                    }
                }
            }.joinToString(" · ")
        }
    }

    val signedOutSubtitle = if (relay?.enabled == true) {
        L("已启用自建中继 · 点击管理", "Self-hosted Relay On · Manage")
    } else {
        L("跨网端到端直连名下电脑与推送", "Zero-QR E2EE discovery & encrypted push")
    }

    Row(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(16.dp))
            .background(colors.surface)
            .border(0.5.dp, colors.hairline, RoundedCornerShape(16.dp))
            .iosPressClickable(onClick = onClick)
            .padding(horizontal = 14.dp, vertical = 13.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        // 48dp circular monogram/emoji avatar with status dot (or dashed cloud icon when signed out)
        Box(modifier = Modifier.size(48.dp), contentAlignment = Alignment.Center) {
            if (isSignedIn) {
                CloudAccountAvatarBadge(
                    displayName = cloud?.displayName,
                    email = cloud?.email,
                    avatar = cloud?.avatar,
                    sizeDp = 48,
                    statusColor = if (cloud?.endorsed == true) colors.runningEmerald else colors.approvalAmber,
                )
            } else {
                val dashColor = colors.hairlineStrong
                Box(
                    contentAlignment = Alignment.Center,
                    modifier = Modifier
                        .fillMaxSize()
                        .clip(CircleShape)
                        .background(colors.surfaceInset),
                ) {
                    Canvas(modifier = Modifier.fillMaxSize()) {
                        drawCircle(
                            color = dashColor,
                            radius = size.minDimension / 2f - 1.dp.toPx(),
                            style = Stroke(
                                width = 1.25.dp.toPx(),
                                pathEffect = PathEffect.dashPathEffect(floatArrayOf(10f, 8f), 0f),
                            ),
                        )
                    }
                    Icon(
                        imageVector = Icons.Outlined.Cloud,
                        contentDescription = null,
                        tint = colors.inkSecondary,
                        modifier = Modifier.size(21.dp),
                    )
                }
            }
        }

        Column(
            modifier = Modifier.weight(1f),
            verticalArrangement = Arrangement.spacedBy(2.dp),
        ) {
            if (isSignedIn) {
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    Text(
                        text = handle,
                        fontSize = 16.5.sp,
                        fontWeight = FontWeight.SemiBold,
                        color = colors.inkPrimary,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                        modifier = Modifier.weight(1f, fill = false),
                    )
                    if (planLabel != null) {
                        Text(
                            text = planLabel,
                            fontSize = 10.sp,
                            fontWeight = FontWeight.SemiBold,
                            color = colors.inkPrimary,
                            modifier = Modifier
                                .clip(CircleShape)
                                .background(colors.surfacePill)
                                .padding(horizontal = 6.dp, vertical = 1.5.dp),
                        )
                    }
                }
                if (email.isNotEmpty() && email != handle) {
                    Text(
                        text = email,
                        fontSize = 12.5.sp,
                        color = colors.inkSecondary,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
                Text(
                    text = signedInMeta,
                    fontSize = 11.5.sp,
                    fontWeight = if (cloud?.endorsed == true) FontWeight.Normal else FontWeight.Medium,
                    color = if (cloud?.endorsed == true) colors.inkTertiary else colors.approvalAmber,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    style = TabularNumberStyle,
                )
            } else {
                Text(
                    text = L("登录 Lever Cloud", "Sign in to Lever Cloud"),
                    fontSize = 16.sp,
                    fontWeight = FontWeight.SemiBold,
                    color = colors.inkPrimary,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
                Text(
                    text = signedOutSubtitle,
                    fontSize = 12.5.sp,
                    color = colors.inkSecondary,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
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
