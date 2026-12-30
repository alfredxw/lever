package app.lever.mobile.ui.agents

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.Archive
import androidx.compose.material.icons.outlined.ContentCopy
import androidx.compose.material.icons.outlined.Edit
import androidx.compose.material.icons.outlined.Refresh
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextDecoration
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import app.lever.mobile.i18n.L
import app.lever.mobile.model.*
import app.lever.mobile.store.LeverStore
import app.lever.mobile.theme.AgentAvatarView
import app.lever.mobile.theme.LeverTheme
import app.lever.mobile.theme.MonoCodeFamily
import app.lever.mobile.theme.iosPressClickable
import kotlinx.coroutines.launch
import kotlinx.serialization.json.encodeToJsonElement

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun AgentProfileSheet(
    device: DeviceInfo,
    agent: ArchiveRecord,
    store: LeverStore,
    onDuplicate: ((DeviceInfo, ArchiveRecord) -> Unit)? = null,
    onDismiss: () -> Unit,
) {
    val colors = LeverTheme.colors
    val scope = rememberCoroutineScope()
    val uiState by store.state.collectAsState()
    val canEdit = device.online && !device.draining && device.node?.supportsAgentManage == true
    val canViewMemory = device.node?.accessLevel == "admin"

    var name by remember(agent.id) { mutableStateOf(agent.title.orEmpty()) }
    var description by remember(agent.id) { mutableStateOf(agent.description.orEmpty()) }
    var instructions by remember(agent.id) { mutableStateOf(agent.instructions.orEmpty()) }
    var avatarSpec by remember(agent.id) { mutableStateOf(agent.avatarSpec) }
    var showAvatarPicker by remember(agent.id) { mutableStateOf(false) }
    var backgroundTopicModel by remember(device.id, agent.id) { mutableStateOf(agent.backgroundTopicModel) }
    var subagentModel by remember(device.id, agent.id) { mutableStateOf(agent.subagentModel) }
    var selectedProvider by remember(agent.id) { mutableStateOf(agent.provider.orEmpty()) }
    var selectedModel by remember(agent.id) { mutableStateOf(agent.model.orEmpty()) }
    var selectedPermission by remember(agent.id) { mutableStateOf(agent.permission.orEmpty()) }
    var selectedEffort by remember(agent.id) { mutableStateOf(agent.effort.orEmpty()) }
    var selectedSpeed by remember(agent.id) {
        mutableStateOf(
            when {
                !agent.speed.isNullOrBlank() -> agent.speed
                agent.fast == true -> "fast"
                else -> ""
            },
        )
    }
    var providers by remember(device.id, agent.id) { mutableStateOf<List<PeerAdminChoice>>(emptyList()) }
    var models by remember(device.id, agent.id) { mutableStateOf<List<PeerAdminModelInfo>>(emptyList()) }
    var installedSkills by remember(device.id, agent.id) { mutableStateOf<List<InstalledSkillInfo>>(emptyList()) }
    var selectedSkillPaths by remember(agent.id) { mutableStateOf(agent.skills.orEmpty().toSet()) }
    var disabledSkillNames by remember(agent.id) { mutableStateOf(agent.disabledSkills.orEmpty().toSet()) }
    var skillsLoaded by remember(device.id, agent.id) { mutableStateOf(false) }
    var refreshingModels by remember(device.id, agent.id) { mutableStateOf(false) }
    var modelRefreshError by remember(device.id, agent.id) { mutableStateOf<String?>(null) }
    var memoryEnabled by remember(agent.id) { mutableStateOf(agent.memoryEnabled != false) }
    var memoryIsolateExternal by remember(agent.id) { mutableStateOf(agent.memoryIsolateExternal != false) }
    var disableNativeMemory by remember(agent.id) { mutableStateOf(agent.disableNativeMemory == true) }
    var delegationPolicy by remember(agent.id) { mutableStateOf(agent.delegationPolicy.orEmpty()) }
    var delegationWaitMode by remember(agent.id) { mutableStateOf(agent.delegationWaitMode.orEmpty()) }
    var maxDelegationDepth by remember(agent.id) { mutableIntStateOf(agent.maxDelegationDepth ?: 0) }
    var delegationRules by remember(agent.id) { mutableStateOf(agent.delegations.orEmpty()) }
    var acceptDelegations by remember(agent.id) { mutableStateOf(agent.acceptDelegations != false) }
    var allowRemoteDelegation by remember(agent.id) { mutableStateOf(agent.allowRemoteDelegation != false) }
    var memoryPayload by remember(agent.id) { mutableStateOf<AgentMemoryPayload?>(null) }
    var memoryLoading by remember(agent.id) { mutableStateOf(false) }
    var memoryMutating by remember(agent.id) { mutableStateOf(false) }
    var showIgnoredMemory by remember(agent.id) { mutableStateOf(false) }
    var memoryError by remember(agent.id) { mutableStateOf<String?>(null) }
    var showMemoryEditor by remember(agent.id) { mutableStateOf(false) }
    var showArchiveConfirm by remember(agent.id) { mutableStateOf(false) }
    var archiving by remember(agent.id) { mutableStateOf(false) }
    var saving by remember { mutableStateOf(false) }

    LaunchedEffect(device.id, agent.id, canEdit) {
        if (!canEdit) return@LaunchedEffect
        store.fetchAdminProviders(device.id).onSuccess { list ->
            val avail = list.filter { it.available != false || it.id == selectedProvider }
            providers = avail
            if (selectedProvider.isBlank() && avail.isNotEmpty()) {
                selectedProvider = avail.first().id
            }
        }
        store.fetchInstalledSkills(device.id, agent.id).onSuccess { list ->
            installedSkills = list
            skillsLoaded = true
        }
    }

    LaunchedEffect(device.id, selectedProvider, canEdit) {
        modelRefreshError = null
        if (!canEdit || selectedProvider.isBlank()) {
            models = emptyList()
            return@LaunchedEffect
        }
        store.fetchAdminModels(device.id, selectedProvider).onSuccess { list ->
            models = list
        }
    }

    LaunchedEffect(device.id, agent.id, canViewMemory) {
        if (!canViewMemory) return@LaunchedEffect
        memoryLoading = true
        memoryError = null
        store.fetchAgentMemory(device.id, agent.id)
            .onSuccess { memoryPayload = it }
            .onFailure { memoryError = it.message }
        memoryLoading = false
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
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Text(L("Agent 配置", "Agent Settings"), style = MaterialTheme.typography.titleMedium, color = colors.inkPrimary)
                if (canEdit) {
                    TextButton(
                        enabled = !saving && name.isNotBlank(),
                        onClick = {
                            saving = true
                            scope.launch {
                                val res = store.updateAgentProfile(
                                    device.id,
                                    agent.id,
                                    PeerAgentEditBody(
                                        updatedAt = agent.updatedAt,
                                        avatar = avatarSpec,
                                        name = name.trim(),
                                        profile = PeerAgentProfilePatch(
                                            description = description.trim(),
                                            instructions = instructions,
                                            backgroundTopicModel = if (backgroundTopicModel != agent.backgroundTopicModel) LeverJson.encodeToJsonElement(backgroundTopicModel) else null,
                                            subagentModel = if (subagentModel != agent.subagentModel) LeverJson.encodeToJsonElement(subagentModel) else null,
                                            provider = selectedProvider.ifBlank { null },
                                            model = selectedModel.ifBlank { null },
                                            effort = selectedEffort,
                                            speed = selectedSpeed,
                                            fast = selectedSpeed == "fast",
                                            permission = selectedPermission,
                                            skills = if (skillsLoaded) selectedSkillPaths.toList() else null,
                                            disabledSkills = if (skillsLoaded) disabledSkillNames.toList() else null,
                                            delegationPolicy = delegationPolicy,
                                            delegations = if (delegationPolicy == "selected") delegationRules else null,
                                            maxDelegationDepth = maxDelegationDepth,
                                            delegationWaitMode = delegationWaitMode,
                                            acceptDelegations = acceptDelegations,
                                            allowRemoteDelegation = allowRemoteDelegation,
                                            memoryEnabled = memoryEnabled,
                                            memoryIsolateExternal = memoryIsolateExternal,
                                            disableNativeMemory = disableNativeMemory,
                                        ),
                                    ),
                                )
                                saving = false
                                if (res.isSuccess) onDismiss()
                            }
                        },
                    ) { Text(if (saving) L("保存中…", "Saving…") else L("保存", "Save"), color = colors.inkPrimary, fontWeight = FontWeight.SemiBold) }
                }
            }

            if (!canEdit) {
                Text(
                    text = if (!device.online) {
                        L("设备当前离线，以下配置为只读展示。", "Device is offline. Settings are read-only.")
                    } else {
                        L("当前设备未开放管理员权限（admin），以下配置为只读展示。", "Admin access is not granted on this device. Settings are read-only.")
                    },
                    style = MaterialTheme.typography.bodySmall,
                    color = colors.inkTertiary,
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(10.dp))
                        .background(colors.surfaceInset)
                        .padding(10.dp),
                )
            }

            // Avatar header row
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(12.dp))
                    .background(colors.surface)
                    .border(0.5.dp, colors.hairline, RoundedCornerShape(12.dp))
                    .padding(12.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(12.dp),
            ) {
                AgentAvatarView(
                    name = name.ifBlank { agent.id },
                    avatar = agent.avatar,
                    avatarSpec = avatarSpec,
                    spaceId = uiState.spaceId,
                    deviceId = device.id,
                    imageLoader = store.imagePipeline.imageLoader,
                    size = 48.dp,
                )
                Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                    Text(name.ifBlank { agent.id }, style = MaterialTheme.typography.titleSmall, color = colors.inkPrimary, maxLines = 1, overflow = TextOverflow.Ellipsis)
                    Text(device.name.ifBlank { device.id }, style = MaterialTheme.typography.bodySmall, color = colors.inkTertiary)
                }
                if (canEdit) {
                    OutlinedButton(
                        onClick = { showAvatarPicker = true },
                        shape = RoundedCornerShape(10.dp),
                        contentPadding = PaddingValues(horizontal = 10.dp, vertical = 6.dp),
                    ) {
                        Icon(Icons.Outlined.Edit, contentDescription = null, modifier = Modifier.size(14.dp))
                        Spacer(Modifier.width(4.dp))
                        Text(L("换头像", "Avatar"), fontSize = 12.sp)
                    }
                }
            }

            OutlinedTextField(
                value = name,
                onValueChange = { if (canEdit) name = it },
                readOnly = !canEdit,
                label = { Text(L("名称", "Name")) },
                singleLine = true,
                modifier = Modifier.fillMaxWidth(),
                shape = RoundedCornerShape(12.dp),
            )
            OutlinedTextField(
                value = description,
                onValueChange = { if (canEdit) description = it },
                readOnly = !canEdit,
                label = { Text(L("简介", "Description")) },
                minLines = 2,
                maxLines = 4,
                modifier = Modifier.fillMaxWidth(),
                shape = RoundedCornerShape(12.dp),
            )
            OutlinedTextField(
                value = instructions,
                onValueChange = { if (canEdit) instructions = it },
                readOnly = !canEdit,
                label = { Text(L("系统指令", "System Instructions")) },
                minLines = 3,
                maxLines = 8,
                modifier = Modifier.fillMaxWidth(),
                shape = RoundedCornerShape(12.dp),
            )

            // Runtime & Model selector with live refresh
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(12.dp))
                    .background(colors.surface)
                    .border(0.5.dp, colors.hairline, RoundedCornerShape(12.dp))
                    .padding(12.dp),
                verticalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Text(L("运行时与模型", "Runtime & Model"), style = MaterialTheme.typography.labelMedium, color = colors.inkSecondary)
                    if (canEdit && selectedProvider.isNotBlank()) {
                        TextButton(
                            enabled = !refreshingModels,
                            contentPadding = PaddingValues(horizontal = 8.dp, vertical = 0.dp),
                            onClick = {
                                val unavailable = store.modelRefreshUnavailableReason(device.id)
                                if (unavailable != null) {
                                    modelRefreshError = unavailable
                                    return@TextButton
                                }
                                refreshingModels = true
                                modelRefreshError = null
                                scope.launch {
                                    store.fetchAdminModels(device.id, selectedProvider, refresh = true)
                                        .onSuccess { list ->
                                            models = list
                                            store.showBanner(L("已刷新模型列表", "Model list refreshed"))
                                        }
                                        .onFailure { err ->
                                            modelRefreshError = err.message ?: L("刷新模型列表失败", "Failed to refresh models")
                                        }
                                    refreshingModels = false
                                }
                            },
                        ) {
                            if (refreshingModels) {
                                CircularProgressIndicator(modifier = Modifier.size(13.dp), strokeWidth = 1.6.dp, color = colors.inkSecondary)
                            } else {
                                Icon(Icons.Outlined.Refresh, contentDescription = null, modifier = Modifier.size(14.dp), tint = colors.inkSecondary)
                            }
                            Spacer(Modifier.width(4.dp))
                            Text(L("刷新模型", "Refresh"), fontSize = 12.sp, color = colors.inkSecondary)
                        }
                    }
                }
                if (canEdit && providers.isNotEmpty()) {
                    Row(
                        modifier = Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()),
                        horizontalArrangement = Arrangement.spacedBy(8.dp),
                    ) {
                        providers.forEach { prov ->
                            FilterChip(
                                selected = prov.id == selectedProvider,
                                onClick = {
                                    if (selectedProvider != prov.id) {
                                        selectedProvider = prov.id
                                        selectedModel = ""
                                    }
                                },
                                label = { Text(prov.name.ifBlank { prov.id }) },
                            )
                        }
                    }
                    modelRefreshError?.let { err ->
                        Text(err, style = MaterialTheme.typography.bodySmall, color = colors.approvalAmber)
                    }
                    if (models.isNotEmpty()) {
                        Row(
                            modifier = Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()),
                            horizontalArrangement = Arrangement.spacedBy(8.dp),
                        ) {
                            models.forEach { m ->
                                FilterChip(
                                    selected = m.id == selectedModel,
                                    onClick = { selectedModel = m.id },
                                    label = { Text(m.name.ifBlank { m.id }) },
                                )
                            }
                        }
                    }
                    if (device.node?.features?.contains("background_topic_model_v1") == true) {
                        ModelTargetRow(store, device.id, providers, selectedProvider, backgroundTopicModel, backgroundTopic = true) { backgroundTopicModel = it }
                    }
                    if (device.node?.features?.contains("subagent_model_v1") == true) {
                        ModelTargetRow(store, device.id, providers, selectedProvider, subagentModel) { subagentModel = it }
                    }
                    val currentModelInfo = models.firstOrNull { it.id == selectedModel }
                    val effortList = currentModelInfo?.efforts.orEmpty()
                    if (effortList.isNotEmpty()) {
                        Text(L("推理深度", "Reasoning Effort"), style = MaterialTheme.typography.labelSmall, color = colors.inkTertiary)
                        Row(
                            modifier = Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()),
                            horizontalArrangement = Arrangement.spacedBy(6.dp),
                        ) {
                            FilterChip(
                                selected = selectedEffort.isBlank(),
                                onClick = { selectedEffort = "" },
                                label = { Text(L("默认", "Default")) },
                            )
                            effortList.forEach { eff ->
                                FilterChip(
                                    selected = selectedEffort == eff,
                                    onClick = { selectedEffort = eff },
                                    label = { Text(eff) },
                                )
                            }
                        }
                    }
                    val speedList = currentModelInfo?.toModelOption()?.availableSpeeds.orEmpty()
                    if (speedList.isNotEmpty()) {
                        Text(L("输出速度", "Speed"), style = MaterialTheme.typography.labelSmall, color = colors.inkTertiary)
                        Row(
                            modifier = Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()),
                            horizontalArrangement = Arrangement.spacedBy(6.dp),
                        ) {
                            FilterChip(
                                selected = selectedSpeed.isBlank(),
                                onClick = { selectedSpeed = "" },
                                label = { Text(L("标准", "Standard")) },
                            )
                            speedList.forEach { spd ->
                                FilterChip(
                                    selected = selectedSpeed == spd,
                                    onClick = { selectedSpeed = spd },
                                    label = { Text(if (spd == "ultrafast") L("极速", "Ultrafast") else L("快速", "Fast")) },
                                )
                            }
                        }
                    }
                    Text(L("默认权限策略", "Default Permission"), style = MaterialTheme.typography.labelSmall, color = colors.inkTertiary)
                    Row(
                        modifier = Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()),
                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                    ) {
                        listOf(
                            "" to L("跟随全局", "Global Default"),
                            "auto" to L("智能审批", "Auto"),
                            "ask" to L("每次询问", "Ask"),
                            "full_access" to L("完全自动", "Full Access"),
                            "read_only" to L("仅只读", "Read-Only"),
                        ).forEach { (k, lbl) ->
                            FilterChip(
                                selected = selectedPermission == k,
                                onClick = { selectedPermission = k },
                                label = { Text(lbl) },
                            )
                        }
                    }
                } else {
                    val summary = listOf(selectedProvider, selectedModel).filter { it.isNotBlank() }.joinToString(" · ")
                    Text(
                        text = summary.ifBlank { L("默认运行时", "Default runtime") },
                        style = MaterialTheme.typography.bodyMedium,
                        color = colors.inkPrimary,
                    )
                }
            }

            if (canViewMemory) {
                val used = memoryPayload?.bytes ?: 0
                val limit = memoryPayload?.maxBytes ?: 8192
                val ratio = if (limit > 0) (used.toFloat() / limit.toFloat()).coerceIn(0f, 1f) else 0f
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(12.dp))
                        .background(colors.surface)
                        .border(0.5.dp, colors.hairline, RoundedCornerShape(12.dp))
                        .padding(horizontal = 12.dp, vertical = 8.dp),
                    verticalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        horizontalArrangement = Arrangement.SpaceBetween,
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Column(modifier = Modifier.weight(1f).padding(end = 8.dp)) {
                            Text(L("持久记忆", "Persistent Memory"), style = MaterialTheme.typography.bodyMedium, color = colors.inkPrimary)
                            Text(
                                L("跨话题与跨运行时共享 MEMORY.md，仅在首轮或 /compact 后冻结注入。", "Shared MEMORY.md across topics and runtimes, injected once at session start or after /compact."),
                                style = MaterialTheme.typography.bodySmall,
                                color = colors.inkTertiary,
                            )
                        }
                        Switch(checked = memoryEnabled, onCheckedChange = { if (canEdit) memoryEnabled = it }, enabled = canEdit)
                    }
                    HorizontalDivider(color = colors.hairline, thickness = 0.5.dp)
                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        horizontalArrangement = Arrangement.SpaceBetween,
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Row(
                            horizontalArrangement = Arrangement.spacedBy(8.dp),
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            Text("MEMORY.md", fontFamily = MonoCodeFamily, fontSize = 12.5.sp, color = colors.inkPrimary)
                            Text(
                                text = when {
                                    memoryLoading -> "…"
                                    used == 0 -> L("空（0 注入）", "Empty (0 injected)")
                                    else -> "${formatMemoryBytes(used)} / ${formatMemoryBytes(limit)}"
                                },
                                style = MaterialTheme.typography.bodySmall,
                                color = if (used > limit) MaterialTheme.colorScheme.error else colors.inkTertiary,
                            )
                        }
                        TextButton(
                            enabled = !memoryLoading,
                            onClick = { showMemoryEditor = true },
                        ) {
                            Text(if (canEdit) L("编辑", "Edit") else L("查看", "View"), color = colors.inkPrimary)
                        }
                    }
                    LinearProgressIndicator(
                        progress = { ratio },
                        modifier = Modifier
                            .fillMaxWidth()
                            .height(4.dp)
                            .clip(RoundedCornerShape(2.dp)),
                        color = if (used > limit) MaterialTheme.colorScheme.error else colors.inkSecondary,
                        trackColor = colors.surfaceInset,
                    )
                    if (memoryError != null) {
                        Text(
                            text = if (device.online) L("加载失败：$memoryError", "Failed to load: $memoryError") else L("设备离线，暂无缓存的 MEMORY.md", "Device offline — no cached MEMORY.md"),
                            style = MaterialTheme.typography.bodySmall,
                            color = colors.inkTertiary,
                        )
                    }
                    val pendingList = memoryPayload?.pending.orEmpty()
                    if (pendingList.isNotEmpty()) {
                        HorizontalDivider(color = colors.hairline, thickness = 0.5.dp)
                        Text(
                            text = L("待审建议（${pendingList.size}）", "Pending Suggestions (${pendingList.size})"),
                            style = MaterialTheme.typography.labelMedium,
                            color = colors.inkPrimary,
                        )
                        pendingList.forEach { sug ->
                            val isRemoval = sug.action == "replace" && sug.text.isEmpty()
                            val sign = if (sug.action == "replace") if (isRemoval) "−" else "~" else "+"
                            Column(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .clip(RoundedCornerShape(8.dp))
                                    .background(colors.surfaceInset)
                                    .padding(8.dp),
                                verticalArrangement = Arrangement.spacedBy(4.dp),
                            ) {
                                if (sug.action == "replace" && !sug.oldText.isNullOrEmpty()) {
                                    Text(
                                        text = sug.oldText,
                                        style = MaterialTheme.typography.bodySmall,
                                        color = colors.inkTertiary,
                                        textDecoration = TextDecoration.LineThrough,
                                    )
                                }
                                Text(
                                    text = "$sign ${if (isRemoval) L("建议移除", "Suggested removal") else sug.text}",
                                    style = MaterialTheme.typography.bodySmall,
                                    color = colors.inkPrimary,
                                )
                                if (!sug.reason.isNullOrEmpty()) {
                                    Text(
                                        text = sug.reason,
                                        style = MaterialTheme.typography.labelSmall,
                                        color = colors.inkTertiary,
                                    )
                                }
                                if (canEdit) {
                                    Row(
                                        modifier = Modifier.fillMaxWidth(),
                                        horizontalArrangement = Arrangement.End,
                                    ) {
                                        TextButton(
                                            enabled = !memoryMutating,
                                            onClick = {
                                                scope.launch {
                                                    memoryMutating = true
                                                    store.resolveAgentMemorySuggestion(device.id, agent.id, sug.id, "dismiss")
                                                        .onSuccess { memoryPayload = it; memoryError = null }
                                                        .onFailure { memoryError = it.message }
                                                    memoryMutating = false
                                                }
                                            },
                                        ) {
                                            Text(L("忽略", "Dismiss"), color = colors.inkSecondary)
                                        }
                                        TextButton(
                                            enabled = !memoryMutating && memoryEnabled,
                                            onClick = {
                                                scope.launch {
                                                    memoryMutating = true
                                                    store.resolveAgentMemorySuggestion(device.id, agent.id, sug.id, "accept")
                                                        .onSuccess { memoryPayload = it; memoryError = null }
                                                        .onFailure { memoryError = it.message }
                                                    memoryMutating = false
                                                }
                                            },
                                        ) {
                                            Text(L("应用", "Apply"), color = colors.inkPrimary)
                                        }
                                    }
                                }
                            }
                        }
                    }
                    val autoUpdate = memoryPayload?.lastAutoUpdate
                    if (autoUpdate != null) {
                        val added = autoUpdate.addedLines.orEmpty()
                        val removed = autoUpdate.removedLines.orEmpty()
                        HorizontalDivider(color = colors.hairline, thickness = 0.5.dp)
                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            horizontalArrangement = Arrangement.SpaceBetween,
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            Row(
                                horizontalArrangement = Arrangement.spacedBy(6.dp),
                                verticalAlignment = Alignment.CenterVertically,
                            ) {
                                Text(L("上次自动更新", "Last Auto-Update"), style = MaterialTheme.typography.labelMedium, color = colors.inkPrimary)
                                Text(
                                    "+${added.size} / -${removed.size}",
                                    fontFamily = MonoCodeFamily,
                                    fontSize = 11.5.sp,
                                    color = colors.inkTertiary,
                                )
                            }
                            if (canEdit) {
                                Row {
                                    TextButton(
                                        enabled = !memoryMutating,
                                        onClick = {
                                            scope.launch {
                                                memoryMutating = true
                                                store.actOnAgentMemoryAutoUpdate(device.id, agent.id, "undo")
                                                    .onSuccess { memoryPayload = it; memoryError = null }
                                                    .onFailure { memoryError = it.message }
                                                memoryMutating = false
                                            }
                                        },
                                    ) {
                                        Text(L("撤回", "Undo"), color = colors.inkSecondary)
                                    }
                                    TextButton(
                                        enabled = !memoryMutating,
                                        onClick = {
                                            scope.launch {
                                                memoryMutating = true
                                                store.actOnAgentMemoryAutoUpdate(device.id, agent.id, "dismiss")
                                                    .onSuccess { memoryPayload = it; memoryError = null }
                                                    .onFailure { memoryError = it.message }
                                                memoryMutating = false
                                            }
                                        },
                                    ) {
                                        Text(L("知道了", "Got it"), color = colors.inkTertiary)
                                    }
                                }
                            }
                        }
                        added.forEach { line ->
                            Row(
                                modifier = Modifier.fillMaxWidth(),
                                horizontalArrangement = Arrangement.SpaceBetween,
                                verticalAlignment = Alignment.CenterVertically,
                            ) {
                                Text(
                                    text = "+ $line",
                                    style = MaterialTheme.typography.bodySmall,
                                    color = colors.inkPrimary,
                                    modifier = Modifier.weight(1f),
                                )
                                if (canEdit) {
                                    TextButton(
                                        enabled = !memoryMutating,
                                        onClick = {
                                            scope.launch {
                                                memoryMutating = true
                                                store.actOnAgentMemoryAutoUpdate(device.id, agent.id, "remove_line", line = line, ignore = true)
                                                    .onSuccess { memoryPayload = it; memoryError = null }
                                                    .onFailure { memoryError = it.message }
                                                memoryMutating = false
                                            }
                                        },
                                    ) {
                                        Text(L("移除并屏蔽", "Remove & Block"), color = colors.inkSecondary)
                                    }
                                }
                            }
                        }
                        removed.forEach { line ->
                            Text(
                                text = "− $line",
                                style = MaterialTheme.typography.bodySmall,
                                color = colors.inkTertiary,
                                textDecoration = TextDecoration.LineThrough,
                            )
                        }
                    }
                    val ignoredList = memoryPayload?.ignored.orEmpty()
                    if (ignoredList.isNotEmpty()) {
                        HorizontalDivider(color = colors.hairline, thickness = 0.5.dp)
                        Text(
                            text = "${if (showIgnoredMemory) "▾" else "▸"} ${L("已忽略建议（${ignoredList.size}）", "Ignored Suggestions (${ignoredList.size})")}",
                            style = MaterialTheme.typography.labelMedium,
                            color = colors.inkSecondary,
                            modifier = Modifier
                                .fillMaxWidth()
                                .clickable { showIgnoredMemory = !showIgnoredMemory }
                                .padding(vertical = 2.dp),
                        )
                        if (showIgnoredMemory) {
                            ignoredList.forEach { item ->
                                Row(
                                    modifier = Modifier.fillMaxWidth(),
                                    horizontalArrangement = Arrangement.SpaceBetween,
                                    verticalAlignment = Alignment.CenterVertically,
                                ) {
                                    Text(
                                        text = item,
                                        style = MaterialTheme.typography.bodySmall,
                                        color = colors.inkTertiary,
                                        modifier = Modifier.weight(1f),
                                    )
                                    if (canEdit) {
                                        TextButton(
                                            enabled = !memoryMutating,
                                            onClick = {
                                                scope.launch {
                                                    memoryMutating = true
                                                    store.removeAgentMemoryIgnored(device.id, agent.id, item)
                                                        .onSuccess { memoryPayload = it; memoryError = null }
                                                        .onFailure { memoryError = it.message }
                                                    memoryMutating = false
                                                }
                                            },
                                        ) {
                                            Text(L("解除", "Unblock"), color = colors.inkSecondary)
                                        }
                                    }
                                }
                            }
                        }
                    }
                    HorizontalDivider(color = colors.hairline, thickness = 0.5.dp)
                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        horizontalArrangement = Arrangement.SpaceBetween,
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Column(modifier = Modifier.weight(1f).padding(end = 8.dp)) {
                            Text(L("第三方与共享会话隔离", "Isolate Third-Party & Shared Sessions"), style = MaterialTheme.typography.bodyMedium, color = colors.inkPrimary)
                            Text(
                                L("第三方/多人机器人渠道、远程委托与团队共享会话不读写记忆；个人号与管理员私聊不受限。", "Multi-user or non-admin bot channels, remote delegations, and team shared chats do not read or write memory. Personal channels and admin DMs keep access."),
                                style = MaterialTheme.typography.bodySmall,
                                color = colors.inkTertiary,
                            )
                        }
                        Switch(
                            checked = memoryIsolateExternal,
                            onCheckedChange = { if (canEdit) memoryIsolateExternal = it },
                            enabled = canEdit && memoryEnabled,
                        )
                    }
                    HorizontalDivider(color = colors.hairline, thickness = 0.5.dp)
                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        horizontalArrangement = Arrangement.SpaceBetween,
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Column(modifier = Modifier.weight(1f).padding(end = 8.dp)) {
                            Text(L("关闭运行时自带自动记忆", "Disable Runtime Native Memory"), style = MaterialTheme.typography.bodyMedium, color = colors.inkPrimary)
                            Text(
                                L("在 Claude Code / Codex 中禁用原生自动记忆，避免双份冲突。", "Disable built-in auto-memory in Claude Code / Codex to prevent conflicts."),
                                style = MaterialTheme.typography.bodySmall,
                                color = colors.inkTertiary,
                            )
                        }
                        Switch(
                            checked = disableNativeMemory,
                            onCheckedChange = { if (canEdit) disableNativeMemory = it },
                            enabled = canEdit,
                        )
                    }
                }
            }

            // Workspace Roots
            val roots = agent.workspaceRoots.orEmpty()
            if (roots.isNotEmpty()) {
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(12.dp))
                        .background(colors.surface)
                        .border(0.5.dp, colors.hairline, RoundedCornerShape(12.dp))
                        .padding(12.dp),
                    verticalArrangement = Arrangement.spacedBy(4.dp),
                ) {
                    Text(L("关联目录", "Workspace Roots"), style = MaterialTheme.typography.labelMedium, color = colors.inkSecondary)
                    roots.forEach { r ->
                        Text(r.path, fontFamily = MonoCodeFamily, fontSize = 12.sp, color = colors.inkPrimary)
                    }
                }
            }

            // Installed Skills
            if (canEdit && installedSkills.isNotEmpty()) {
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(12.dp))
                        .background(colors.surface)
                        .border(0.5.dp, colors.hairline, RoundedCornerShape(12.dp))
                        .padding(12.dp),
                    verticalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    Text(L("已安装技能 (${installedSkills.size})", "Installed Skills (${installedSkills.size})"), style = MaterialTheme.typography.labelMedium, color = colors.inkSecondary)
                    installedSkills.forEach { skill ->
                        val isAuto = skill.autoLoaded == true
                        val isDisabled = disabledSkillNames.any { it.equals(skill.name, ignoreCase = true) }
                        val checked = if (isAuto) {
                            !isDisabled
                        } else {
                            val p = skill.path.orEmpty()
                            p.isNotEmpty() && p in selectedSkillPaths && !isDisabled
                        }
                        val originLabel = when (skill.originKind) {
                            "managed" -> L("托管", "Managed")
                            "subscribed" -> skill.source?.takeIf { it.isNotBlank() } ?: L("订阅", "Subscribed")
                            "scope" -> skill.source?.takeIf { it.isNotBlank() } ?: L("项目", "Project")
                            "user" -> skill.source?.takeIf { it.isNotBlank() } ?: L("全局", "Global")
                            "external" -> skill.source?.takeIf { it.isNotBlank() } ?: L("外部", "External")
                            else -> if (isAuto) L("自动加载", "Auto") else skill.source?.takeIf { it.isNotBlank() }
                        }
                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .iosPressClickable {
                                    if (isAuto) {
                                        disabledSkillNames = if (checked) {
                                            disabledSkillNames + skill.name
                                        } else {
                                            disabledSkillNames.filterNot { it.equals(skill.name, ignoreCase = true) }.toSet()
                                        }
                                    } else {
                                        val p = skill.path.orEmpty()
                                        if (p.isNotEmpty()) {
                                            if (checked) {
                                                selectedSkillPaths = selectedSkillPaths - p
                                            } else {
                                                selectedSkillPaths = selectedSkillPaths + p
                                                disabledSkillNames = disabledSkillNames.filterNot { it.equals(skill.name, ignoreCase = true) }.toSet()
                                            }
                                        }
                                    }
                                }
                                .padding(vertical = 2.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(8.dp),
                        ) {
                            Checkbox(
                                checked = checked,
                                onCheckedChange = null,
                                modifier = Modifier.size(20.dp),
                            )
                            Column(modifier = Modifier.weight(1f)) {
                                Row(horizontalArrangement = Arrangement.spacedBy(6.dp), verticalAlignment = Alignment.CenterVertically) {
                                    Text(
                                        skill.title?.takeIf { it.isNotBlank() } ?: skill.name,
                                        style = MaterialTheme.typography.bodyMedium,
                                        color = colors.inkPrimary,
                                        maxLines = 1,
                                        overflow = TextOverflow.Ellipsis,
                                    )
                                    if (!originLabel.isNullOrBlank()) {
                                        Text(
                                            originLabel,
                                            fontSize = 10.sp,
                                            color = colors.inkTertiary,
                                            modifier = Modifier
                                                .clip(RoundedCornerShape(4.dp))
                                                .background(colors.surfaceInset)
                                                .padding(horizontal = 4.dp, vertical = 1.dp),
                                        )
                                    }
                                    if (skill.disableModelInvocation == true) {
                                        Text(
                                            L("仅手动", "Manual"),
                                            fontSize = 10.sp,
                                            color = colors.inkTertiary,
                                            modifier = Modifier
                                                .clip(RoundedCornerShape(4.dp))
                                                .background(colors.surfaceInset)
                                                .padding(horizontal = 4.dp, vertical = 1.dp),
                                        )
                                    }
                                }
                                if (skill.description.isNotBlank()) {
                                    Text(
                                        skill.description,
                                        style = MaterialTheme.typography.bodySmall,
                                        color = colors.inkTertiary,
                                        maxLines = 1,
                                        overflow = TextOverflow.Ellipsis,
                                    )
                                }
                            }
                        }
                    }
                }
            }

            // Delegation switches & policy
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(12.dp))
                    .background(colors.surface)
                    .border(0.5.dp, colors.hairline, RoundedCornerShape(12.dp))
                    .padding(horizontal = 12.dp, vertical = 8.dp),
                verticalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                Text(L("协作与委派", "Delegation & Collaboration"), style = MaterialTheme.typography.labelMedium, color = colors.inkSecondary)
                if (canEdit) {
                    Text(L("向外委派策略", "Outbound Delegation Policy"), style = MaterialTheme.typography.labelSmall, color = colors.inkTertiary)
                    Row(
                        modifier = Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()),
                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                    ) {
                        listOf(
                            "" to L("跟随全局", "Global"),
                            "none" to L("禁止", "None"),
                            "all" to L("全部 Agent", "All"),
                            "selected" to L("指定协作者", "Selected"),
                        ).forEach { (k, lbl) ->
                            FilterChip(
                                selected = delegationPolicy == k,
                                onClick = { delegationPolicy = k },
                                label = { Text(lbl) },
                            )
                        }
                    }
                    if (delegationPolicy == "selected") {
                        val candidates = remember(uiState.feedRows, agent.id) {
                            uiState.feedRows.filter { !(it.device.id == device.id && it.agentId == agent.id) }
                        }
                        if (candidates.isNotEmpty()) {
                            Text(L("允许协作的 Agent", "Allowed Collaborators"), style = MaterialTheme.typography.labelSmall, color = colors.inkTertiary)
                            Row(
                                modifier = Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()),
                                horizontalArrangement = Arrangement.spacedBy(6.dp),
                            ) {
                                candidates.forEach { row ->
                                    val targetDev = if (row.device.id == device.id) null else row.device.id
                                    val picked = delegationRules.any {
                                        it.agentId == row.agentId && (it.deviceId.orEmpty() == targetDev.orEmpty())
                                    }
                                    FilterChip(
                                        selected = picked,
                                        onClick = {
                                            delegationRules = if (picked) {
                                                delegationRules.filterNot {
                                                    it.agentId == row.agentId && (it.deviceId.orEmpty() == targetDev.orEmpty())
                                                }
                                            } else {
                                                delegationRules + DelegationRuleSpec(deviceId = targetDev, agentId = row.agentId)
                                            }
                                        },
                                        label = { Text(row.name) },
                                    )
                                }
                            }
                        }
                    }
                    Row(
                        modifier = Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()),
                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                    ) {
                        listOf(
                            "" to L("等待：全局", "Wait: Global"),
                            "auto" to L("自动协调", "Auto"),
                            "async" to L("异步派发", "Async"),
                        ).forEach { (k, lbl) ->
                            FilterChip(
                                selected = delegationWaitMode == k,
                                onClick = { delegationWaitMode = k },
                                label = { Text(lbl) },
                            )
                        }
                        listOf(0, 1, 2, 3).forEach { d ->
                            FilterChip(
                                selected = maxDelegationDepth == d,
                                onClick = { maxDelegationDepth = d },
                                label = { Text(if (d == 0) L("深度：全局", "Depth: Global") else L("$d 跳", "$d hops")) },
                            )
                        }
                    }
                    HorizontalDivider(color = colors.hairline, thickness = 0.5.dp)
                }
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Text(L("接受其他 Agent 委派", "Accept Agent Delegations"), style = MaterialTheme.typography.bodyMedium, color = colors.inkPrimary)
                    Switch(checked = acceptDelegations, onCheckedChange = { if (canEdit) acceptDelegations = it }, enabled = canEdit)
                }
                HorizontalDivider(color = colors.hairline, thickness = 0.5.dp)
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Text(L("允许跨设备远程委派", "Allow Cross-Device Delegation"), style = MaterialTheme.typography.bodyMedium, color = colors.inkPrimary)
                    Switch(checked = allowRemoteDelegation, onCheckedChange = { if (canEdit) allowRemoteDelegation = it }, enabled = canEdit)
                }
            }

            // Lifecycle actions (Duplicate & Archive)
            if (canEdit) {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.spacedBy(10.dp),
                ) {
                    if (onDuplicate != null) {
                        OutlinedButton(
                            onClick = {
                                onDismiss()
                                onDuplicate(device, agent)
                            },
                            modifier = Modifier.weight(1f),
                            shape = RoundedCornerShape(12.dp),
                        ) {
                            Icon(Icons.Outlined.ContentCopy, contentDescription = null, modifier = Modifier.size(16.dp))
                            Spacer(Modifier.width(6.dp))
                            Text(L("复制 Agent", "Duplicate"))
                        }
                    }
                    OutlinedButton(
                        onClick = { showArchiveConfirm = true },
                        modifier = Modifier.weight(1f),
                        shape = RoundedCornerShape(12.dp),
                        colors = ButtonDefaults.outlinedButtonColors(contentColor = colors.unreadRed),
                    ) {
                        Icon(Icons.Outlined.Archive, contentDescription = null, modifier = Modifier.size(16.dp))
                        Spacer(Modifier.width(6.dp))
                        Text(L("归档 Agent", "Archive"))
                    }
                }
            }
        }
    }

    if (showAvatarPicker) {
        AvatarPickerDialog(
            deviceId = device.id,
            spaceId = uiState.spaceId,
            agentName = name.ifBlank { agent.id },
            initialSpec = avatarSpec,
            store = store,
            onDismiss = { showAvatarPicker = false },
            onSelect = { spec ->
                avatarSpec = spec
                showAvatarPicker = false
            },
        )
    }

    if (showArchiveConfirm) {
        AlertDialog(
            onDismissRequest = { if (!archiving) showArchiveConfirm = false },
            containerColor = colors.surface,
            title = { Text(L("归档「${name.ifBlank { agent.id }}」？", "Archive \"${name.ifBlank { agent.id }}\"?"), color = colors.inkPrimary) },
            text = {
                Text(
                    L("归档后该 Agent 将从主列表隐藏，但保留历史记录，随时可在设置 → 已归档 Agent 中恢复。", "Archived agents are hidden from the main list while preserving history, and can be restored anytime from Settings -> Archived Agents."),
                    color = colors.inkSecondary,
                )
            },
            confirmButton = {
                Button(
                    enabled = !archiving,
                    onClick = {
                        archiving = true
                        scope.launch {
                            store.archiveAgent(device.id, agent.id, archived = true, updatedAt = agent.updatedAt)
                                .onSuccess {
                                    showArchiveConfirm = false
                                    onDismiss()
                                }
                                .onFailure { err ->
                                    store.showBanner(err.message ?: L("归档失败", "Archive failed"))
                                }
                            archiving = false
                        }
                    },
                    colors = ButtonDefaults.buttonColors(containerColor = colors.unreadRed, contentColor = Color.White),
                    shape = RoundedCornerShape(10.dp),
                ) {
                    Text(if (archiving) L("归档中…", "Archiving…") else L("确认归档", "Archive"))
                }
            },
            dismissButton = {
                TextButton(enabled = !archiving, onClick = { showArchiveConfirm = false }) {
                    Text(L("取消", "Cancel"), color = colors.inkSecondary)
                }
            },
        )
    }

    if (showMemoryEditor) {
        val initial = memoryPayload?.content.orEmpty()
        val maxBytes = memoryPayload?.maxBytes ?: 8192
        var draft by remember(initial) { mutableStateOf(initial) }
        var savingMemory by remember { mutableStateOf(false) }
        var saveErr by remember { mutableStateOf<String?>(null) }
        val draftBytes = remember(draft) { draft.toByteArray(Charsets.UTF_8).size }
        val overLimit = draftBytes > maxBytes

        AlertDialog(
            onDismissRequest = { if (!savingMemory) showMemoryEditor = false },
            containerColor = colors.surface,
            title = {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Text("MEMORY.md", fontFamily = MonoCodeFamily, fontSize = 15.sp, color = colors.inkPrimary)
                    Text(
                        "${formatMemoryBytes(draftBytes)} / ${formatMemoryBytes(maxBytes)}",
                        style = MaterialTheme.typography.bodySmall,
                        color = if (overLimit) MaterialTheme.colorScheme.error else colors.inkTertiary,
                    )
                }
            },
            text = {
                Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    Text(
                        text = if (canEdit) {
                            L("代码结构以仓库为准，仅记录偏好、决策与环境踩坑。", "Let the repo document code structure; keep only preferences, decisions, and gotchas here.")
                        } else {
                            L("设备离线或无管理权限，当前仅支持只读查看。", "Device is offline or lacks admin permission; viewing read-only.")
                        },
                        style = MaterialTheme.typography.bodySmall,
                        color = colors.inkTertiary,
                    )
                    if (saveErr != null) {
                        Text(saveErr!!, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.error)
                    }
                    OutlinedTextField(
                        value = draft,
                        onValueChange = { if (canEdit) draft = it },
                        readOnly = !canEdit,
                        minLines = 8,
                        maxLines = 14,
                        textStyle = MaterialTheme.typography.bodySmall.copy(fontFamily = MonoCodeFamily),
                        modifier = Modifier.fillMaxWidth(),
                        shape = RoundedCornerShape(10.dp),
                    )
                }
            },
            confirmButton = {
                if (canEdit) {
                    TextButton(
                        enabled = !savingMemory && !overLimit && draft != initial,
                        onClick = {
                            savingMemory = true
                            saveErr = null
                            scope.launch {
                                store.saveAgentMemory(device.id, agent.id, draft)
                                    .onSuccess {
                                        memoryPayload = it
                                        memoryError = null
                                        showMemoryEditor = false
                                    }
                                    .onFailure { saveErr = it.message ?: L("保存失败", "Failed to save") }
                                savingMemory = false
                            }
                        },
                    ) { Text(if (savingMemory) L("保存中…", "Saving…") else L("保存", "Save")) }
                }
            },
            dismissButton = {
                TextButton(enabled = !savingMemory, onClick = { showMemoryEditor = false }) {
                    Text(L("关闭", "Close"))
                }
            },
        )
    }
}

private fun formatMemoryBytes(bytes: Int): String {
    if (bytes < 1024) return "$bytes B"
    val kb = bytes / 1024.0
    return if (bytes % 1024 == 0) "${kb.toInt()} KB" else String.format(java.util.Locale.US, "%.1f KB", kb)
}

@Composable
internal fun ModelTargetRow(
    store: LeverStore,
    deviceId: String,
    providers: List<PeerAdminChoice>,
    mainProvider: String,
    value: ModelTargetSpec?,
    backgroundTopic: Boolean = false,
    onSelect: (ModelTargetSpec?) -> Unit,
) {
    val main = providers.find { it.id == mainProvider }
    val label = if (backgroundTopic) L("后台话题模型", "Background topic model") else L("子 Agent 模型", "Subagent model")
    val defaultLabel = if (backgroundTopic) L("跟随当前会话", "Use current conversation model") else L("跟随运行时", "Runtime default")
    var expanded by remember(deviceId) { mutableStateOf(false) }
    TextButton(onClick = { expanded = true }) {
        Text(label, modifier = Modifier.weight(1f))
        val name = providers.find { it.id == value?.provider }?.name
        Text(value?.let { "${name ?: it.provider} · ${it.model}" } ?: defaultLabel,
            modifier = Modifier.weight(1.5f, fill = false), maxLines = 1, overflow = TextOverflow.Ellipsis)
    }
    if (!expanded) return
    var filter by remember { mutableStateOf("") }
    AlertDialog(
        onDismissRequest = { expanded = false },
        title = { Text(label) },
        text = {
            Column {
                if (backgroundTopic) {
                    Text(L("仅用于此 Agent 新建并自动运行的话题。", "Only for new topics this agent starts automatically."))
                } else if (main?.capabilities?.mcp == false) {
                    Text(L("当前连接已关闭工具，无法启动 Lever 子 Agent。", "Tools are disabled on this connection. Lever can’t start subagents."))
                } else if (main != null && main.type != "codex" && main.type != "claude") {
                    Text(L("用于 Lever 启动的子 Agent。运行时自带的工具可能自行选择模型。", "Applies to subagents started by Lever. Native tools may choose their own model."))
                }
                OutlinedTextField(value = filter, onValueChange = { filter = it }, singleLine = true,
                    placeholder = { Text(L("搜索模型", "Search models")) })
                Column(Modifier.verticalScroll(rememberScrollState())) {
                    TextButton(onClick = { onSelect(null); expanded = false }) { Text(defaultLabel) }
                    providers.filter { it.available != false }.forEach { p ->
                        var models by remember(p.id) { mutableStateOf<List<PeerAdminModelInfo>?>(null) }
                        LaunchedEffect(p.id) { models = store.fetchAdminModels(deviceId, p.id).getOrDefault(emptyList()) }
                        if (models.isNullOrEmpty()) {
                            Text(p.name + " · " + if (models == null) L("加载中", "Loading") else L("暂无模型", "No models"))
                        }
                        models.orEmpty().filter { it.id.isNotBlank() && "${p.name} ${it.name} ${it.id}".contains(filter, true) }.forEach { m ->
                            TextButton(enabled = m.requiresVersion.isNullOrEmpty(), onClick = { onSelect(ModelTargetSpec(p.id, m.id)); expanded = false }) {
                                Text("${p.name} · ${m.name.ifBlank { m.id }}")
                            }
                        }
                    }
                }
            }
        },
        confirmButton = { TextButton(onClick = { expanded = false }) { Text(L("取消", "Cancel")) } },
    )
}
