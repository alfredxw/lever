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
import androidx.compose.material.icons.outlined.ChevronRight
import androidx.compose.material.icons.outlined.CreateNewFolder
import androidx.compose.material.icons.outlined.Folder
import androidx.compose.material.icons.outlined.Refresh
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import app.lever.mobile.i18n.L
import app.lever.mobile.model.*
import kotlinx.serialization.json.encodeToJsonElement
import app.lever.mobile.store.LeverStore
import app.lever.mobile.theme.LeverTheme
import app.lever.mobile.theme.MonoCodeFamily
import kotlinx.coroutines.launch

private fun joinRemotePath(base: String, rel: String): String {
    val cleanBase = base.trimEnd('/', '\\').ifEmpty { "/" }
    val cleanRel = rel.trim().trim('/', '\\')
    if (cleanRel.isEmpty() || cleanRel == ".") return cleanBase
    return if (cleanBase == "/") "/$cleanRel" else "$cleanBase/$cleanRel"
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun CreateAgentSheet(
    devices: List<DeviceInfo>,
    initialDeviceId: String? = null,
    initialTemplate: ArchiveRecord? = null,
    store: LeverStore,
    onDismiss: () -> Unit,
    onCreated: (deviceId: String, agentId: String) -> Unit = { _, _ -> },
) {
    val colors = LeverTheme.colors
    val scope = rememberCoroutineScope()

    var selectedDeviceId by remember(devices, initialDeviceId) {
        mutableStateOf(
            devices.firstOrNull { it.id == initialDeviceId }?.id
                ?: devices.firstOrNull()?.id.orEmpty(),
        )
    }
    val selectedDevice = devices.firstOrNull { it.id == selectedDeviceId }

    var name by remember(initialTemplate?.id) {
        mutableStateOf(
            initialTemplate?.title?.takeIf { it.isNotBlank() }?.let { L("$it 副本", "$it Copy") }.orEmpty(),
        )
    }
    var description by remember(initialTemplate?.id) { mutableStateOf(initialTemplate?.description.orEmpty()) }
    var instructions by remember(initialTemplate?.id) { mutableStateOf(initialTemplate?.instructions.orEmpty()) }

    var providers by remember { mutableStateOf<List<PeerAdminChoice>>(emptyList()) }
    var backgroundTopicModel by remember(selectedDeviceId, initialTemplate?.id) {
        mutableStateOf(initialTemplate?.backgroundTopicModel?.takeIf { selectedDeviceId == initialDeviceId })
    }
    var subagentModel by remember(selectedDeviceId, initialTemplate?.id) {
        mutableStateOf(initialTemplate?.subagentModel?.takeIf { selectedDeviceId == initialDeviceId })
    }
    var selectedProvider by remember(initialTemplate?.id) { mutableStateOf(initialTemplate?.provider.orEmpty()) }
    var models by remember { mutableStateOf<List<PeerAdminModelInfo>>(emptyList()) }
    var selectedModel by remember(initialTemplate?.id) { mutableStateOf(initialTemplate?.model.orEmpty()) }
    var refreshingModels by remember { mutableStateOf(false) }
    var modelRefreshError by remember { mutableStateOf<String?>(null) }

    var projects by remember { mutableStateOf<List<PeerAdminChoice>>(emptyList()) }
    var browseRoots by remember { mutableStateOf<List<PeerBrowseRoot>>(emptyList()) }
    var useProject by remember { mutableStateOf(false) }
    var selectedProjectId by remember { mutableStateOf("") }
    var selectedRootId by remember { mutableStateOf("") }
    var relPath by remember { mutableStateOf("") }
    var subDirs by remember { mutableStateOf<List<PeerBrowseEntry>>(emptyList()) }
    var loadingMeta by remember { mutableStateOf(false) }
    var loadingDirs by remember { mutableStateOf(false) }
    var showMkdir by remember { mutableStateOf(false) }
    var newFolderName by remember { mutableStateOf("") }
    var creatingFolder by remember { mutableStateOf(false) }

    var errorText by remember { mutableStateOf<String?>(null) }
    var saving by remember { mutableStateOf(false) }

    LaunchedEffect(selectedDeviceId) {
        if (selectedDeviceId.isBlank()) return@LaunchedEffect
        loadingMeta = true
        errorText = null
        val preferredProvider = initialTemplate?.provider.orEmpty()
        val preferredModel = initialTemplate?.model.orEmpty()
        providers = emptyList()
        selectedProvider = preferredProvider
        models = emptyList()
        selectedModel = preferredModel
        projects = emptyList()
        browseRoots = emptyList()
        selectedRootId = ""
        relPath = ""
        subDirs = emptyList()

        val provRes = store.fetchAdminProviders(selectedDeviceId)
        val projRes = store.fetchAdminProjects(selectedDeviceId)
        val rootRes = store.fetchBrowseRoots(selectedDeviceId)

        provRes.onSuccess { list ->
            val avail = list.filter { it.available != false }
            providers = avail
            if (selectedProvider.isBlank() || avail.none { it.id == selectedProvider }) {
                if (avail.isNotEmpty()) selectedProvider = avail.first().id
            }
        }.onFailure { err ->
            errorText = err.message
        }
        projRes.onSuccess { list ->
            projects = list
        }
        rootRes.onSuccess { list ->
            browseRoots = list
            val tplProjectId = initialTemplate?.projectId.orEmpty()
            if (tplProjectId.isNotBlank() && projects.any { it.id == tplProjectId }) {
                useProject = true
                selectedProjectId = tplProjectId
            } else if (list.isNotEmpty()) {
                selectedRootId = list.first().id
                useProject = false
            } else if (projects.isNotEmpty()) {
                useProject = true
                selectedProjectId = projects.first().id
            }
        }
        loadingMeta = false
    }

    LaunchedEffect(selectedDeviceId, selectedProvider) {
        modelRefreshError = null
        if (selectedDeviceId.isBlank() || selectedProvider.isBlank()) {
            models = emptyList()
            selectedModel = ""
            return@LaunchedEffect
        }
        store.fetchAdminModels(selectedDeviceId, selectedProvider)
            .onSuccess { list ->
                models = list
                val keepTemplateModel = selectedModel.isNotBlank() && list.any { it.id == selectedModel }
                if (!keepTemplateModel) {
                    selectedModel = list.firstOrNull { it.default }?.id ?: list.firstOrNull()?.id.orEmpty()
                }
            }
            .onFailure {
                models = emptyList()
                selectedModel = ""
            }
    }

    LaunchedEffect(selectedDeviceId, selectedRootId, relPath) {
        if (selectedDeviceId.isBlank() || selectedRootId.isBlank()) {
            subDirs = emptyList()
            return@LaunchedEffect
        }
        loadingDirs = true
        store.browseRemoteDirectory(selectedDeviceId, selectedRootId, relPath)
            .onSuccess { entries ->
                subDirs = entries
                    .filter { it.directory }
                    .sortedWith(compareBy<PeerBrowseEntry> { it.name.startsWith(".") }.thenBy { it.name.lowercase() })
            }
            .onFailure {
                subDirs = emptyList()
            }
        loadingDirs = false
    }

    val activeRoot = browseRoots.firstOrNull { it.id == selectedRootId }
    val currentAbsPath = activeRoot?.let { joinRemotePath(it.path, relPath) }.orEmpty()
    val hasScope = if (useProject) selectedProjectId.isNotBlank() else currentAbsPath.isNotBlank()
    val canSubmit = !saving && selectedDevice != null && name.isNotBlank() && selectedProvider.isNotBlank() && hasScope

    ModalBottomSheet(
        onDismissRequest = onDismiss,
        containerColor = colors.canvas,
        sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = true),
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .fillMaxHeight(0.90f)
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
                Text(
                    if (initialTemplate != null) L("复制 Agent", "Duplicate Agent") else L("创建远程 Agent", "New Remote Agent"),
                    style = MaterialTheme.typography.titleMedium,
                    color = colors.inkPrimary,
                )
                TextButton(
                    enabled = canSubmit,
                    onClick = {
                        val dev = selectedDevice ?: return@TextButton
                        saving = true
                        errorText = null
                        scope.launch {
                            val profile = PeerAgentProfilePatch(
                                description = description.trim(),
                                instructions = instructions,
                                backgroundTopicModel = backgroundTopicModel?.takeIf { selectedDevice?.node?.features?.contains("background_topic_model_v1") == true }?.let { LeverJson.encodeToJsonElement(it) },
                                subagentModel = subagentModel?.takeIf { selectedDevice?.node?.features?.contains("subagent_model_v1") == true }?.let { LeverJson.encodeToJsonElement(it) },
                                provider = selectedProvider,
                                model = selectedModel.ifBlank { null },
                                effort = initialTemplate?.effort,
                                fast = initialTemplate?.fast,
                                speed = initialTemplate?.speed,
                                permission = initialTemplate?.permission,
                                projectId = if (useProject) selectedProjectId else "",
                                roots = if (useProject) null else listOf(WorkspaceRoot(id = "root", path = currentAbsPath)),
                                primaryRootId = if (useProject) null else "root",
                                skills = initialTemplate?.skills,
                                disabledSkills = initialTemplate?.disabledSkills,
                                delegationPolicy = initialTemplate?.delegationPolicy,
                                delegations = initialTemplate?.delegations,
                                acceptDelegations = initialTemplate?.acceptDelegations,
                                allowRemoteDelegation = initialTemplate?.allowRemoteDelegation,
                                maxDelegationDepth = initialTemplate?.maxDelegationDepth,
                                delegationWaitMode = initialTemplate?.delegationWaitMode,
                                memoryEnabled = initialTemplate?.memoryEnabled,
                                memoryIsolateExternal = initialTemplate?.memoryIsolateExternal,
                                disableNativeMemory = initialTemplate?.disableNativeMemory,
                            )
                            val res = store.createRemoteAgent(
                                dev.id,
                                PeerAgentEditBody(
                                    name = name.trim(),
                                    avatar = initialTemplate?.avatarSpec,
                                    profile = profile,
                                ),
                            )
                            saving = false
                            res.onSuccess { created ->
                                onCreated(dev.id, created.id)
                                onDismiss()
                            }.onFailure { err ->
                                errorText = err.message ?: L("创建失败", "Failed to create")
                            }
                        }
                    },
                ) {
                    Text(
                        if (saving) L("创建中…", "Creating…") else L("创建", "Create"),
                        color = if (canSubmit) colors.inkPrimary else colors.inkTertiary,
                        fontWeight = FontWeight.SemiBold,
                    )
                }
            }

            // Target device selector
            Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                Text(L("运行设备", "Host Device"), style = MaterialTheme.typography.labelMedium, color = colors.inkSecondary)
                Row(
                    modifier = Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()),
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    devices.forEach { dev ->
                        val selected = dev.id == selectedDeviceId
                        FilterChip(
                            selected = selected,
                            onClick = { selectedDeviceId = dev.id },
                            label = { Text(dev.name.ifBlank { dev.id }, maxLines = 1, overflow = TextOverflow.Ellipsis) },
                        )
                    }
                }
            }

            OutlinedTextField(
                value = name,
                onValueChange = { name = it },
                label = { Text(L("名称", "Name")) },
                placeholder = { Text(L("例如：${selectedDevice?.name.orEmpty()} 开发助手", "e.g., ${selectedDevice?.name.orEmpty()} Dev Assistant")) },
                singleLine = true,
                modifier = Modifier.fillMaxWidth(),
                shape = RoundedCornerShape(12.dp),
            )

            if (loadingMeta) {
                Row(
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    CircularProgressIndicator(modifier = Modifier.size(16.dp), strokeWidth = 2.dp, color = colors.inkPrimary)
                    Text(L("正在读取远端设备环境…", "Loading device environment…"), style = MaterialTheme.typography.bodySmall, color = colors.inkTertiary)
                }
            }

            // Runtime selector
            if (providers.isNotEmpty()) {
                Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                    Text(L("运行时", "Runtime"), style = MaterialTheme.typography.labelMedium, color = colors.inkSecondary)
                    Row(
                        modifier = Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()),
                        horizontalArrangement = Arrangement.spacedBy(8.dp),
                    ) {
                        providers.forEach { prov ->
                            FilterChip(
                                selected = prov.id == selectedProvider,
                                onClick = { selectedProvider = prov.id },
                                label = { Text(prov.name.ifBlank { prov.id }) },
                            )
                        }
                    }
                }
            }

            // Model selector
            if (selectedProvider.isNotBlank()) {
                Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        horizontalArrangement = Arrangement.SpaceBetween,
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Text(L("模型", "Model"), style = MaterialTheme.typography.labelMedium, color = colors.inkSecondary)
                        TextButton(
                            enabled = !refreshingModels,
                            contentPadding = PaddingValues(horizontal = 8.dp, vertical = 0.dp),
                            onClick = {
                                val unavailable = store.modelRefreshUnavailableReason(selectedDeviceId)
                                if (unavailable != null) {
                                    modelRefreshError = unavailable
                                    return@TextButton
                                }
                                refreshingModels = true
                                modelRefreshError = null
                                scope.launch {
                                    store.fetchAdminModels(selectedDeviceId, selectedProvider, refresh = true)
                                        .onSuccess { list ->
                                            models = list
                                            if (selectedModel.isBlank() || list.none { it.id == selectedModel }) {
                                                selectedModel = list.firstOrNull { it.default }?.id ?: list.firstOrNull()?.id.orEmpty()
                                            }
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
                }
            }

            if (selectedDevice?.node?.features?.contains("background_topic_model_v1") == true) {
                ModelTargetRow(store, selectedDeviceId, providers, selectedProvider, backgroundTopicModel, backgroundTopic = true) { backgroundTopicModel = it }
            }
            if (selectedDevice?.node?.features?.contains("subagent_model_v1") == true) {
                ModelTargetRow(store, selectedDeviceId, providers, selectedProvider, subagentModel) { subagentModel = it }
            }

            // Remote directory / project selector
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
                    Text(L("远端工作目录", "Remote Working Directory"), style = MaterialTheme.typography.labelLarge, color = colors.inkPrimary)
                    if (browseRoots.isNotEmpty() && projects.isNotEmpty()) {
                        Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                            FilterChip(
                                selected = !useProject,
                                onClick = { useProject = false },
                                label = { Text(L("浏览目录", "Browse"), fontSize = 12.sp) },
                            )
                            FilterChip(
                                selected = useProject,
                                onClick = {
                                    useProject = true
                                    if (selectedProjectId.isBlank()) selectedProjectId = projects.first().id
                                },
                                label = { Text(L("已有项目", "Projects"), fontSize = 12.sp) },
                            )
                        }
                    }
                }

                if (useProject) {
                    Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                        projects.forEach { proj ->
                            val selected = proj.id == selectedProjectId
                            Row(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .clip(RoundedCornerShape(8.dp))
                                    .background(if (selected) colors.surfaceInset else colors.surface)
                                    .clickable { selectedProjectId = proj.id }
                                    .padding(horizontal = 10.dp, vertical = 8.dp),
                                verticalAlignment = Alignment.CenterVertically,
                            ) {
                                Text(
                                    text = proj.name.ifBlank { proj.id },
                                    style = MaterialTheme.typography.bodyMedium,
                                    color = colors.inkPrimary,
                                    fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Normal,
                                )
                            }
                        }
                    }
                } else if (browseRoots.isNotEmpty()) {
                    if (browseRoots.size > 1) {
                        Row(
                            modifier = Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()),
                            horizontalArrangement = Arrangement.spacedBy(6.dp),
                        ) {
                            browseRoots.forEach { root ->
                                FilterChip(
                                    selected = root.id == selectedRootId,
                                    onClick = {
                                        selectedRootId = root.id
                                        relPath = ""
                                    },
                                    label = { Text(root.path, fontFamily = MonoCodeFamily, fontSize = 11.5.sp) },
                                )
                            }
                        }
                    }

                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(8.dp))
                            .background(colors.surfaceInset)
                            .padding(horizontal = 10.dp, vertical = 7.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.SpaceBetween,
                    ) {
                        Text(
                            text = currentAbsPath,
                            fontFamily = MonoCodeFamily,
                            fontSize = 12.sp,
                            color = colors.inkPrimary,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                            modifier = Modifier.weight(1f),
                        )
                        IconButton(
                            onClick = { showMkdir = !showMkdir },
                            modifier = Modifier.size(28.dp),
                        ) {
                            Icon(
                                Icons.Outlined.CreateNewFolder,
                                contentDescription = L("新建目录", "New Folder"),
                                tint = colors.inkPrimary,
                                modifier = Modifier.size(18.dp),
                            )
                        }
                    }

                    if (showMkdir) {
                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            horizontalArrangement = Arrangement.spacedBy(8.dp),
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            OutlinedTextField(
                                value = newFolderName,
                                onValueChange = { newFolderName = it },
                                placeholder = { Text(L("新文件夹名称", "New folder name")) },
                                singleLine = true,
                                modifier = Modifier.weight(1f),
                                shape = RoundedCornerShape(10.dp),
                            )
                            Button(
                                enabled = newFolderName.isNotBlank() && !creatingFolder,
                                onClick = {
                                    creatingFolder = true
                                    scope.launch {
                                        store.createRemoteDirectory(
                                            selectedDeviceId,
                                            selectedRootId,
                                            relPath,
                                            newFolderName.trim(),
                                        ).onSuccess { created ->
                                            relPath = created.relative
                                            newFolderName = ""
                                            showMkdir = false
                                        }.onFailure { err ->
                                            errorText = err.message ?: L("新建目录失败", "Failed to create folder")
                                        }
                                        creatingFolder = false
                                    }
                                },
                            ) { Text(L("创建", "Create")) }
                        }
                    }

                    if (relPath.isNotEmpty()) {
                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .clip(RoundedCornerShape(8.dp))
                                .clickable {
                                    relPath = relPath.substringBeforeLast('/', "")
                                }
                                .padding(horizontal = 8.dp, vertical = 6.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(8.dp),
                        ) {
                            Icon(Icons.Outlined.Folder, contentDescription = null, tint = colors.inkTertiary, modifier = Modifier.size(16.dp))
                            Text(L(".. 返回上一级", ".. Parent Directory"), style = MaterialTheme.typography.bodySmall, color = colors.inkSecondary)
                        }
                    }

                    if (loadingDirs) {
                        Text(L("正在加载子目录…", "Loading folders…"), style = MaterialTheme.typography.bodySmall, color = colors.inkTertiary)
                    } else {
                        Column(verticalArrangement = Arrangement.spacedBy(2.dp)) {
                            subDirs.take(24).forEach { entry ->
                                val nextRel = if (relPath.isEmpty()) entry.name else "$relPath/${entry.name}"
                                Row(
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .clip(RoundedCornerShape(8.dp))
                                        .clickable { relPath = nextRel }
                                        .padding(horizontal = 8.dp, vertical = 7.dp),
                                    verticalAlignment = Alignment.CenterVertically,
                                    horizontalArrangement = Arrangement.SpaceBetween,
                                ) {
                                    Row(
                                        verticalAlignment = Alignment.CenterVertically,
                                        horizontalArrangement = Arrangement.spacedBy(8.dp),
                                        modifier = Modifier.weight(1f),
                                    ) {
                                        Icon(Icons.Outlined.Folder, contentDescription = null, tint = colors.inkSecondary, modifier = Modifier.size(16.dp))
                                        Text(
                                            text = entry.name,
                                            fontFamily = MonoCodeFamily,
                                            fontSize = 12.5.sp,
                                            color = colors.inkPrimary,
                                            maxLines = 1,
                                            overflow = TextOverflow.Ellipsis,
                                        )
                                    }
                                    Icon(Icons.Outlined.ChevronRight, contentDescription = null, tint = colors.inkTertiary, modifier = Modifier.size(16.dp))
                                }
                            }
                        }
                    }
                } else if (!loadingMeta) {
                    Text(
                        text = L("目标设备未开放可浏览目录或项目，请在对应设备的「远程与设备」中配置允许目录。", "No browsable directories or projects exposed. Configure allowed paths in Remote & Devices on the host."),
                        style = MaterialTheme.typography.bodySmall,
                        color = colors.inkTertiary,
                    )
                }
            }

            OutlinedTextField(
                value = description,
                onValueChange = { description = it },
                label = { Text(L("简介（可选）", "Description (optional)")) },
                singleLine = true,
                modifier = Modifier.fillMaxWidth(),
                shape = RoundedCornerShape(12.dp),
            )
            OutlinedTextField(
                value = instructions,
                onValueChange = { instructions = it },
                label = { Text(L("系统指令（可选）", "System Instructions (optional)")) },
                minLines = 3,
                maxLines = 6,
                modifier = Modifier.fillMaxWidth(),
                shape = RoundedCornerShape(12.dp),
            )

            if (errorText != null) {
                Text(
                    text = errorText!!,
                    style = MaterialTheme.typography.bodySmall,
                    color = MaterialTheme.colorScheme.error,
                )
            }
        }
    }
}
