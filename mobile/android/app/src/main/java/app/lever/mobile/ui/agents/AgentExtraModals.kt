package app.lever.mobile.ui.agents

import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.PickVisualMediaRequest
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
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
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import app.lever.mobile.i18n.L
import app.lever.mobile.model.*
import app.lever.mobile.store.LeverStore
import app.lever.mobile.theme.AgentAvatarView
import app.lever.mobile.theme.LeverTheme
import app.lever.mobile.theme.iosPressClickable
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

private val AVATAR_SWATCH_CHOICES = listOf(
    "black" to Color(0xFF000000),
    "gray" to Color(0xFFA3A3A3),
    "blue" to Color(0xFF315FA0),
    "green" to Color(0xFF72AD87),
    "amber" to Color(0xFFDCA753),
    "orange" to Color(0xFFED945D),
    "red" to Color(0xFFAD3849),
    "violet" to Color(0xFFB097DF),
)

private val EMOJI_PRESETS = listOf(
    "🤖", "🧠", "⚡", "🛠️", "🔍", "📦", "🚀", "🧪",
    "📝", "🎨", "🛡️", "🌐", "📊", "💡", "🎯", "🧩",
)

@Composable
fun AvatarPickerDialog(
    deviceId: String,
    spaceId: String?,
    agentName: String,
    initialSpec: AvatarSpec?,
    store: LeverStore,
    onDismiss: () -> Unit,
    onSelect: (AvatarSpec) -> Unit,
) {
    val colors = LeverTheme.colors
    val context = LocalContext.current
    val scope = rememberCoroutineScope()

    var mode by remember {
        mutableStateOf(
            when (initialSpec?.kind) {
                "emoji" -> "emoji"
                "image" -> "image"
                else -> "monogram"
            },
        )
    }
    var emojiText by remember { mutableStateOf(if (initialSpec?.kind == "emoji") initialSpec.value.orEmpty() else "🤖") }
    var monogramText by remember {
        mutableStateOf(
            if (initialSpec?.kind == "monogram") initialSpec.value.orEmpty()
            else agentName.trim().take(2).uppercase(),
        )
    }
    var selectedColor by remember { mutableStateOf(initialSpec?.color ?: "black") }
    var uploadedImageSpec by remember { mutableStateOf(if (initialSpec?.kind == "image") initialSpec else null) }
    var uploading by remember { mutableStateOf(false) }
    var uploadErr by remember { mutableStateOf<String?>(null) }

    val photoPicker = rememberLauncherForActivityResult(ActivityResultContracts.PickVisualMedia()) { uri ->
        if (uri == null) return@rememberLauncherForActivityResult
        uploading = true
        uploadErr = null
        scope.launch {
            val bytes = withContext(Dispatchers.IO) {
                runCatching {
                    context.contentResolver.openInputStream(uri)?.use { it.readBytes() }
                }.getOrNull()
            }
            if (bytes == null || bytes.isEmpty()) {
                uploadErr = L("无法读取所选图片", "Failed to read selected image")
                uploading = false
                return@launch
            }
            if (bytes.size > 5 * 1024 * 1024) {
                uploadErr = L("图片不能超过 5 MB", "Image must be 5 MB or smaller")
                uploading = false
                return@launch
            }
            store.uploadAvatar(deviceId, bytes)
                .onSuccess { spec ->
                    uploadedImageSpec = spec
                    mode = "image"
                }
                .onFailure { err ->
                    uploadErr = err.message ?: L("上传头像失败", "Avatar upload failed")
                }
            uploading = false
        }
    }

    val previewSpec: AvatarSpec = when (mode) {
        "emoji" -> AvatarSpec(kind = "emoji", value = emojiText.ifBlank { "🤖" }, color = selectedColor)
        "image" -> uploadedImageSpec ?: AvatarSpec(kind = "monogram", value = monogramText.ifBlank { agentName.take(1) }, color = selectedColor)
        else -> AvatarSpec(kind = "monogram", value = monogramText.trim().take(2), color = selectedColor)
    }

    AlertDialog(
        onDismissRequest = { if (!uploading) onDismiss() },
        containerColor = colors.surface,
        title = { Text(L("设置 Agent 头像", "Edit Agent Avatar"), color = colors.inkPrimary) },
        text = {
            Column(
                modifier = Modifier.verticalScroll(rememberScrollState()),
                verticalArrangement = Arrangement.spacedBy(12.dp),
            ) {
                Box(modifier = Modifier.fillMaxWidth(), contentAlignment = Alignment.Center) {
                    AgentAvatarView(
                        name = agentName,
                        avatarSpec = previewSpec,
                        spaceId = spaceId,
                        deviceId = deviceId,
                        imageLoader = store.imagePipeline.imageLoader,
                        size = 64.dp,
                    )
                }

                // Mode toggle
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(10.dp))
                        .background(colors.surfaceInset)
                        .padding(3.dp),
                    horizontalArrangement = Arrangement.spacedBy(3.dp),
                ) {
                    listOf(
                        "monogram" to L("字母", "Letter"),
                        "emoji" to "Emoji",
                        "image" to L("图片", "Photo"),
                    ).forEach { (k, lbl) ->
                        val picked = mode == k
                        Box(
                            contentAlignment = Alignment.Center,
                            modifier = Modifier
                                .weight(1f)
                                .clip(RoundedCornerShape(8.dp))
                                .background(if (picked) colors.segmentedThumb else Color.Transparent)
                                .iosPressClickable { mode = k }
                                .padding(vertical = 6.dp),
                        ) {
                            Text(
                                lbl,
                                fontSize = 12.5.sp,
                                fontWeight = if (picked) FontWeight.SemiBold else FontWeight.Normal,
                                color = if (picked) colors.inkPrimary else colors.inkSecondary,
                            )
                        }
                    }
                }

                when (mode) {
                    "emoji" -> {
                        OutlinedTextField(
                            value = emojiText,
                            onValueChange = { emojiText = it.take(4) },
                            label = { Text(L("输入 Emoji", "Custom Emoji")) },
                            singleLine = true,
                            modifier = Modifier.fillMaxWidth(),
                            shape = RoundedCornerShape(10.dp),
                        )
                        Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                            EMOJI_PRESETS.chunked(8).forEach { row ->
                                Row(
                                    modifier = Modifier.fillMaxWidth(),
                                    horizontalArrangement = Arrangement.SpaceBetween,
                                ) {
                                    row.forEach { e ->
                                        val picked = emojiText == e
                                        Box(
                                            contentAlignment = Alignment.Center,
                                            modifier = Modifier
                                                .size(32.dp)
                                                .clip(RoundedCornerShape(8.dp))
                                                .background(if (picked) colors.surfaceInset else Color.Transparent)
                                                .iosPressClickable { emojiText = e },
                                        ) {
                                            Text(e, fontSize = 18.sp)
                                        }
                                    }
                                }
                            }
                        }
                    }

                    "monogram" -> {
                        OutlinedTextField(
                            value = monogramText,
                            onValueChange = { monogramText = it.take(2) },
                            label = { Text(L("显示文字（1-2 字）", "Initials (1-2 chars)")) },
                            singleLine = true,
                            modifier = Modifier.fillMaxWidth(),
                            shape = RoundedCornerShape(10.dp),
                        )
                    }

                    "image" -> {
                        OutlinedButton(
                            enabled = !uploading,
                            onClick = {
                                photoPicker.launch(
                                    PickVisualMediaRequest(ActivityResultContracts.PickVisualMedia.ImageOnly),
                                )
                            },
                            modifier = Modifier.fillMaxWidth(),
                            shape = RoundedCornerShape(10.dp),
                        ) {
                            if (uploading) {
                                CircularProgressIndicator(modifier = Modifier.size(16.dp), strokeWidth = 2.dp)
                                Spacer(Modifier.width(8.dp))
                                Text(L("正在上传图片…", "Uploading image…"))
                            } else {
                                Icon(Icons.Outlined.PhotoLibrary, contentDescription = null, modifier = Modifier.size(18.dp))
                                Spacer(Modifier.width(6.dp))
                                Text(L("从相册选择图片", "Choose Photo from Library"))
                            }
                        }
                        uploadErr?.let { err ->
                            Text(err, style = MaterialTheme.typography.bodySmall, color = colors.unreadRed)
                        }
                    }
                }

                if (mode != "image") {
                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        horizontalArrangement = Arrangement.SpaceBetween,
                    ) {
                        AVATAR_SWATCH_CHOICES.forEach { (key, swatch) ->
                            val picked = selectedColor == key
                            Box(
                                modifier = Modifier
                                    .size(28.dp)
                                    .clip(CircleShape)
                                    .background(swatch)
                                    .border(
                                        width = if (picked) 2.5.dp else 0.5.dp,
                                        color = if (picked) colors.inkPrimary else colors.hairline,
                                        shape = CircleShape,
                                    )
                                    .iosPressClickable { selectedColor = key },
                            )
                        }
                    }
                }
            }
        },
        confirmButton = {
            Button(
                enabled = !uploading && (mode != "image" || uploadedImageSpec != null),
                onClick = { onSelect(previewSpec) },
                shape = RoundedCornerShape(10.dp),
            ) {
                Text(L("使用头像", "Apply"))
            }
        },
        dismissButton = {
            TextButton(enabled = !uploading, onClick = onDismiss) {
                Text(L("取消", "Cancel"), color = colors.inkSecondary)
            }
        },
    )
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun AgentCollaborationSettingsSheet(
    devices: List<DeviceInfo>,
    store: LeverStore,
    onDismiss: () -> Unit,
) {
    val colors = LeverTheme.colors
    val scope = rememberCoroutineScope()
    val adminDevices = remember(devices) {
        devices.filter { it.online && !it.draining && it.node?.accessLevel == "admin" }
    }
    var selectedDeviceId by remember(adminDevices) { mutableStateOf(adminDevices.firstOrNull()?.id.orEmpty()) }
    var loading by remember { mutableStateOf(false) }
    var saving by remember { mutableStateOf(false) }
    var errorText by remember { mutableStateOf<String?>(null) }

    var permMode by remember { mutableStateOf("auto") }
    var defaultPolicy by remember { mutableStateOf("none") }
    var waitMode by remember { mutableStateOf("auto") }
    var visibility by remember { mutableStateOf("silent") }
    var chatMode by remember { mutableStateOf("single") }
    var maxDepth by remember { mutableIntStateOf(2) }
    var maxConcurrent by remember { mutableIntStateOf(5) }

    LaunchedEffect(selectedDeviceId) {
        if (selectedDeviceId.isBlank()) return@LaunchedEffect
        loading = true
        errorText = null
        val pRes = store.fetchPermissionSettings(selectedDeviceId)
        val dRes = store.fetchDelegationSettings(selectedDeviceId)
        pRes.onSuccess { permMode = it.defaultMode.ifBlank { "auto" } }
            .onFailure { errorText = it.message }
        dRes.onSuccess { d ->
            defaultPolicy = d.defaultPolicy.ifBlank { "none" }
            waitMode = d.waitMode?.ifBlank { "auto" } ?: "auto"
            visibility = d.effectiveVisibility
            chatMode = d.chatMode?.ifBlank { "single" } ?: "single"
            maxDepth = (d.maxDepth ?: 2).coerceIn(1, 3)
            maxConcurrent = (d.maxConcurrent ?: 5).coerceIn(1, 20)
        }.onFailure { if (errorText == null) errorText = it.message }
        loading = false
    }

    ModalBottomSheet(
        onDismissRequest = onDismiss,
        containerColor = colors.canvas,
        sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = true),
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .fillMaxHeight(0.86f)
                .verticalScroll(rememberScrollState())
                .padding(horizontal = 16.dp)
                .padding(bottom = 28.dp),
            verticalArrangement = Arrangement.spacedBy(14.dp),
        ) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Text(L("Agent 权限与协作策略", "Permissions & Collaboration"), style = MaterialTheme.typography.titleMedium, color = colors.inkPrimary)
                if (selectedDeviceId.isNotBlank()) {
                    TextButton(
                        enabled = !saving && !loading,
                        onClick = {
                            saving = true
                            scope.launch {
                                val p = store.savePermissionSettings(selectedDeviceId, permMode)
                                val d = store.saveDelegationSettings(
                                    selectedDeviceId,
                                    DelegationSettingsSpec(
                                        defaultPolicy = defaultPolicy,
                                        maxDepth = maxDepth,
                                        maxConcurrent = maxConcurrent,
                                        visibility = visibility,
                                        chatMode = chatMode,
                                        waitMode = waitMode,
                                    ),
                                )
                                saving = false
                                if (p.isSuccess && d.isSuccess) {
                                    onDismiss()
                                } else {
                                    errorText = p.exceptionOrNull()?.message ?: d.exceptionOrNull()?.message
                                }
                            }
                        },
                    ) {
                        Text(
                            if (saving) L("保存中…", "Saving…") else L("保存", "Save"),
                            color = colors.inkPrimary,
                            fontWeight = FontWeight.SemiBold,
                        )
                    }
                }
            }

            if (adminDevices.isEmpty()) {
                Text(
                    L("当前没有具备管理员权限（admin）的在线设备。", "No online devices with admin permission."),
                    style = MaterialTheme.typography.bodyMedium,
                    color = colors.inkSecondary,
                )
            } else {
                if (adminDevices.size > 1) {
                    Row(
                        horizontalArrangement = Arrangement.spacedBy(8.dp),
                        modifier = Modifier.horizontalScroll(rememberScrollState()),
                    ) {
                        adminDevices.forEach { dev ->
                            FilterChip(
                                selected = dev.id == selectedDeviceId,
                                onClick = { selectedDeviceId = dev.id },
                                label = { Text(dev.name.ifBlank { dev.id }) },
                            )
                        }
                    }
                }

                if (loading) {
                    Box(modifier = Modifier.fillMaxWidth().padding(vertical = 32.dp), contentAlignment = Alignment.Center) {
                        CircularProgressIndicator(modifier = Modifier.size(22.dp), strokeWidth = 2.dp, color = colors.inkSecondary)
                    }
                } else {
                    errorText?.let { err ->
                        Text(err, style = MaterialTheme.typography.bodySmall, color = colors.unreadRed)
                    }

                    // Global Permission Mode
                    SettingsCardBlock(title = L("默认运行权限", "Default Permission Mode")) {
                        OptionChipRow(
                            options = listOf(
                                "auto" to L("智能审批 (Auto)", "Auto"),
                                "yolo" to L("完全自动 (YOLO)", "YOLO"),
                            ),
                            selected = permMode,
                            onSelect = { permMode = it },
                        )
                        Text(
                            if (permMode == "yolo") {
                                L("新建会话与默认运行将自动放行命令和文件修改（无需人工审批）。", "New runs auto-approve commands and file edits without prompting.")
                            } else {
                                L("安全操作自动通过，高风险命令或越界改动会弹窗征求审批。", "Safe actions auto-run while risky operations request approval.")
                            },
                            style = MaterialTheme.typography.bodySmall,
                            color = colors.inkTertiary,
                        )
                    }

                    // Global Delegation Settings
                    SettingsCardBlock(title = L("默认委派策略", "Default Delegation Policy")) {
                        OptionChipRow(
                            options = listOf(
                                "none" to L("默认关闭", "Disabled"),
                                "all" to L("允许全部协作", "Allow All"),
                            ),
                            selected = defaultPolicy,
                            onSelect = { defaultPolicy = it },
                        )
                    }

                    SettingsCardBlock(title = L("委派等待模式", "Delegation Wait Mode")) {
                        OptionChipRow(
                            options = listOf(
                                "auto" to L("自动协调 (Auto)", "Auto"),
                                "async" to L("异步派发 (Async)", "Async"),
                            ),
                            selected = waitMode,
                            onSelect = { waitMode = it },
                        )
                    }

                    SettingsCardBlock(title = L("协作会话可见性", "Delegation Visibility")) {
                        OptionChipRow(
                            options = listOf(
                                "silent" to L("静默", "Silent"),
                                "running" to L("运行中可见", "While Running"),
                                "always" to L("始终可见", "Always"),
                            ),
                            selected = visibility,
                            onSelect = { visibility = it },
                        )
                    }

                    SettingsCardBlock(title = L("委派会话承载模式", "Delegation Chat Mode")) {
                        OptionChipRow(
                            options = listOf(
                                "single" to L("单会话复用", "Single"),
                                "bySender" to L("按发起方隔离", "By Sender"),
                                "newChat" to L("每次新建", "New Chat"),
                            ),
                            selected = chatMode,
                            onSelect = { chatMode = it },
                        )
                    }

                    SettingsCardBlock(title = L("最大委派深度 (Max Depth)", "Max Delegation Depth")) {
                        OptionChipRow(
                            options = listOf(1, 2, 3).map { it.toString() to L("$it 跳", "$it hops") },
                            selected = maxDepth.toString(),
                            onSelect = { maxDepth = it.toIntOrNull() ?: 2 },
                        )
                    }

                    SettingsCardBlock(title = L("最大并发委派数 (Max Concurrent)", "Max Concurrent Delegations")) {
                        OptionChipRow(
                            options = listOf(1, 3, 5, 10, 20).map { it.toString() to "$it" },
                            selected = maxConcurrent.toString(),
                            onSelect = { maxConcurrent = it.toIntOrNull() ?: 5 },
                        )
                    }
                }
            }
        }
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun ArchivedAgentsSheet(
    devices: List<DeviceInfo>,
    spaceId: String?,
    store: LeverStore,
    onDismiss: () -> Unit,
) {
    val colors = LeverTheme.colors
    val scope = rememberCoroutineScope()
    val adminDevices = remember(devices) {
        devices.filter { it.online && !it.draining && it.node?.supportsAgentManage == true }
    }
    var archivedList by remember { mutableStateOf<List<Pair<DeviceInfo, ArchiveRecord>>>(emptyList()) }
    var loading by remember { mutableStateOf(true) }
    var restoringKey by remember { mutableStateOf<String?>(null) }

    LaunchedEffect(adminDevices) {
        loading = true
        val collected = mutableListOf<Pair<DeviceInfo, ArchiveRecord>>()
        for (dev in adminDevices) {
            store.fetchArchivedAgents(dev.id).onSuccess { items ->
                items.forEach { collected.add(dev to it) }
            }
        }
        archivedList = collected
        loading = false
    }

    ModalBottomSheet(
        onDismissRequest = onDismiss,
        containerColor = colors.canvas,
        sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = true),
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .fillMaxHeight(0.75f)
                .padding(horizontal = 16.dp)
                .padding(bottom = 24.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Text(L("已归档 Agent", "Archived Agents"), style = MaterialTheme.typography.titleMedium, color = colors.inkPrimary)
                TextButton(onClick = onDismiss) { Text(L("完成", "Done"), color = colors.inkPrimary) }
            }

            when {
                adminDevices.isEmpty() -> {
                    Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
                        Text(L("没有在线的管理员权限设备", "No online admin devices"), color = colors.inkTertiary)
                    }
                }
                loading -> {
                    Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
                        CircularProgressIndicator(modifier = Modifier.size(22.dp), strokeWidth = 2.dp, color = colors.inkSecondary)
                    }
                }
                archivedList.isEmpty() -> {
                    Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
                        Text(L("暂无已归档 Agent", "No archived agents"), color = colors.inkTertiary)
                    }
                }
                else -> {
                    LazyColumn(
                        verticalArrangement = Arrangement.spacedBy(8.dp),
                        modifier = Modifier.weight(1f),
                    ) {
                        items(archivedList, key = { "${it.first.id}:${it.second.id}" }) { (dev, agent) ->
                            val rowKey = "${dev.id}:${agent.id}"
                            val busy = restoringKey == rowKey
                            Row(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .clip(RoundedCornerShape(12.dp))
                                    .background(colors.surface)
                                    .border(0.5.dp, colors.hairline, RoundedCornerShape(12.dp))
                                    .padding(12.dp),
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(10.dp),
                            ) {
                                AgentAvatarView(
                                    name = agent.title.orEmpty().ifBlank { agent.id },
                                    avatar = agent.avatar,
                                    avatarSpec = agent.avatarSpec,
                                    spaceId = spaceId,
                                    deviceId = dev.id,
                                    imageLoader = store.imagePipeline.imageLoader,
                                    size = 38.dp,
                                )
                                Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                                    Text(
                                        text = agent.title.orEmpty().ifBlank { agent.id },
                                        style = MaterialTheme.typography.titleSmall,
                                        color = colors.inkPrimary,
                                        maxLines = 1,
                                        overflow = TextOverflow.Ellipsis,
                                    )
                                    val sub = listOfNotNull(
                                        agent.description?.takeIf { it.isNotBlank() },
                                        if (adminDevices.size > 1) dev.name.ifBlank { dev.id } else null,
                                    ).joinToString(" · ")
                                    if (sub.isNotEmpty()) {
                                        Text(
                                            text = sub,
                                            style = MaterialTheme.typography.bodySmall,
                                            color = colors.inkSecondary,
                                            maxLines = 1,
                                            overflow = TextOverflow.Ellipsis,
                                        )
                                    }
                                }
                                OutlinedButton(
                                    enabled = !busy,
                                    onClick = {
                                        restoringKey = rowKey
                                        scope.launch {
                                            store.archiveAgent(dev.id, agent.id, archived = false, updatedAt = agent.updatedAt)
                                                .onSuccess {
                                                    archivedList = archivedList.filterNot { it.first.id == dev.id && it.second.id == agent.id }
                                                }
                                                .onFailure { err ->
                                                    store.showBanner(err.message ?: L("恢复失败", "Restore failed"))
                                                }
                                            restoringKey = null
                                        }
                                    },
                                    shape = RoundedCornerShape(10.dp),
                                    contentPadding = PaddingValues(horizontal = 12.dp, vertical = 6.dp),
                                ) {
                                    Text(if (busy) L("恢复中…", "Restoring…") else L("恢复", "Restore"), fontSize = 12.5.sp)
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
private fun SettingsCardBlock(
    title: String,
    content: @Composable ColumnScope.() -> Unit,
) {
    val colors = LeverTheme.colors
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(12.dp))
            .background(colors.surface)
            .border(0.5.dp, colors.hairline, RoundedCornerShape(12.dp))
            .padding(12.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Text(title, style = MaterialTheme.typography.labelMedium, color = colors.inkSecondary)
        content()
    }
}

@Composable
private fun OptionChipRow(
    options: List<Pair<String, String>>,
    selected: String,
    onSelect: (String) -> Unit,
) {
    val colors = LeverTheme.colors
    Row(
        horizontalArrangement = Arrangement.spacedBy(6.dp),
        modifier = Modifier.horizontalScroll(rememberScrollState()),
    ) {
        options.forEach { (key, label) ->
            val picked = selected == key
            Text(
                text = label,
                fontSize = 12.sp,
                fontWeight = if (picked) FontWeight.SemiBold else FontWeight.Normal,
                color = if (picked) colors.userBubbleInk else colors.inkSecondary,
                modifier = Modifier
                    .clip(RoundedCornerShape(12.dp))
                    .background(if (picked) colors.userBubbleBg else colors.surfaceInset)
                    .iosPressClickable { onSelect(key) }
                    .padding(horizontal = 11.dp, vertical = 6.dp),
            )
        }
    }
}
