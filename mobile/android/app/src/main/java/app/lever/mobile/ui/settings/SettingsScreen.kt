package app.lever.mobile.ui.settings

import android.Manifest
import android.content.Intent
import android.os.Build
import android.provider.Settings
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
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
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import app.lever.mobile.BuildConfig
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
import kotlinx.coroutines.launch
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
    var cloudRelaySummary by remember { mutableStateOf("") }
    var showUnpairDialog by remember { mutableStateOf(false) }

    LaunchedEffect(showCloudRelaySheet) {
        val cloud = runCatching { app.lever.mobile.core.LeverBridge.request<CloudStatusResponse>("GET", "/native/cloud/status") }.getOrNull()
        val relay = runCatching { app.lever.mobile.core.LeverBridge.request<RelayConfigStatus>("GET", "/native/relay/config") }.getOrNull()
        cloudRelaySummary = when {
            cloud?.signedIn == true -> if (cloud.endorsed) cloud.email.ifBlank { L("已登录 Lever Cloud", "Signed in") } else L("${cloud.email} · 待背书", "${cloud.email} · Pending")
            relay?.enabled == true -> L("已启用独立盲中继", "Standalone Relay On")
            else -> L("未配置", "Not configured")
        }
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
        Text(L("设置", "Settings"), style = MaterialTheme.typography.headlineSmall, color = colors.inkPrimary)

        // 0. Lever Cloud & Self-Hosted Blind Relay
        SettingsSection(title = L("云端与盲中继", "Cloud & Blind Relay")) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .iosPressClickable {
                        LeverHaptics.light(view)
                        showCloudRelaySheet = true
                    }
                    .padding(horizontal = 14.dp, vertical = 12.dp),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(10.dp), modifier = Modifier.weight(1f)) {
                    Icon(Icons.Outlined.Cloud, contentDescription = null, tint = colors.inkSecondary, modifier = Modifier.size(19.dp))
                    Column {
                        Text(L("Lever Cloud 与盲中继", "Lever Cloud & Relay"), style = MaterialTheme.typography.bodyMedium, color = colors.inkPrimary)
                        if (cloudRelaySummary.isNotBlank()) {
                            Text(cloudRelaySummary, style = MaterialTheme.typography.bodySmall, color = colors.inkTertiary, maxLines = 1, overflow = TextOverflow.Ellipsis)
                        }
                    }
                }
                Icon(Icons.Outlined.ChevronRight, contentDescription = null, tint = colors.inkTertiary, modifier = Modifier.size(18.dp))
            }
        }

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
                            val statusText = if (dev.online) L("在线", "Online") else L("离线", "Offline")
                            val route = dev.route?.trim().orEmpty()
                            val routeText = if (dev.online && route.isNotEmpty()) {
                                val label = when (route) {
                                    "lan" -> L("局域网", "LAN")
                                    "hub" -> "Hub"
                                    "relay" -> L("盲中继", "Relay")
                                    "ssh" -> "SSH"
                                    else -> route.uppercase()
                                }
                                val rtt = dev.rttMs?.takeIf { it > 0L }?.let { " ${it}ms" }.orEmpty()
                                " · $label$rtt"
                            } else {
                                ""
                            }
                            Text(
                                text = L("$statusText$routeText · 权限：$level", "$statusText$routeText · Access: $level") + (dev.node?.leverVersion?.let { " · v$it" }.orEmpty()),
                                style = MaterialTheme.typography.bodySmall,
                                color = colors.inkTertiary,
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
                    text = when {
                        state.isDemoMode -> L("当前为本地离线演示模式 (Demo)", "Local offline demo mode (Demo)")
                        state.isDirectMode -> L("当前为免 Hub 局域网直连模式", "Direct LAN connection (no Hub)")
                        else -> L(
                            "已连接到 ${state.coreStatus.origin ?: "Lever Hub"}",
                            "Connected to ${state.coreStatus.origin ?: "Lever Hub"}",
                        )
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
                    L("当前模式未配置 Hub/FCM 推送", "Hub/FCM push is not configured in this mode")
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
        var addrInput by remember(peer.nodeId) { mutableStateOf(peer.lanAddr.orEmpty()) }
        var busy by remember { mutableStateOf(false) }
        AlertDialog(
            onDismissRequest = { reconnectPeer = null },
            containerColor = colors.surface,
            title = { Text(L("重连 ${peer.hostName.ifBlank { peer.nodeId }}", "Reconnect ${peer.hostName.ifBlank { peer.nodeId }}"), color = colors.inkPrimary) },
            text = {
                Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    Text(
                        L(
                            "若电脑更换了局域网 IP，请输入新的 IP:Port 或粘贴直连地址链接：",
                            "If your computer's LAN IP changed, enter the new IP:Port or paste a direct link:",
                        ),
                        style = MaterialTheme.typography.bodySmall,
                        color = colors.inkSecondary,
                    )
                    OutlinedTextField(
                        value = addrInput,
                        onValueChange = { addrInput = it },
                        placeholder = { Text("192.168.x.x:4779") },
                        singleLine = true,
                        modifier = Modifier.fillMaxWidth(),
                        shape = RoundedCornerShape(10.dp),
                    )
                }
            },
            confirmButton = {
                TextButton(
                    enabled = addrInput.isNotBlank() && !busy,
                    onClick = {
                        busy = true
                        scope.launch {
                            store.reconnectDirectPeer(peer.nodeId, addrInput)
                                .onSuccess { reconnectPeer = null }
                                .onFailure { store.showBanner(it.message ?: L("重连失败", "Reconnect failed")) }
                            busy = false
                        }
                    },
                ) { Text(if (busy) L("连接中…", "Connecting…") else L("重连", "Reconnect"), color = colors.inkPrimary, fontWeight = FontWeight.SemiBold) }
            },
            dismissButton = {
                TextButton(onClick = { reconnectPeer = null }) { Text(L("取消", "Cancel"), color = colors.inkSecondary) }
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
