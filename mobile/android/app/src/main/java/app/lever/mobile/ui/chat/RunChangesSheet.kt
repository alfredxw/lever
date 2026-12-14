package app.lever.mobile.ui.chat

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.outlined.ArrowBack
import androidx.compose.material.icons.outlined.ContentCopy
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalClipboardManager
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import app.lever.mobile.core.LeverBridge
import app.lever.mobile.i18n.L
import app.lever.mobile.model.*
import app.lever.mobile.theme.LeverTheme
import app.lever.mobile.theme.MonoCodeFamily
import app.lever.mobile.theme.TabularNumberStyle
import app.lever.mobile.theme.iosPressClickable

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun RunChangesSheet(
    device: DeviceInfo?,
    agentId: String,
    agentRoots: List<WorkspaceRoot>,
    run: ArchiveRecord,
    onDismiss: () -> Unit,
    onOpenWorkspace: () -> Unit,
) {
    val colors = LeverTheme.colors
    var groups by remember { mutableStateOf<List<TurnReviewGroup>?>(null) }
    var error by remember { mutableStateOf<String?>(null) }
    var selectedFile by remember { mutableStateOf<Pair<String, WorkspaceDiffFile>?>(null) }

    LaunchedEffect(device?.id, run.id) {
        val reason = NodeAction.CHANGES.unavailableReason(device)
        if (reason != null || device == null) {
            error = reason ?: L("设备不可用", "Device unavailable")
            return@LaunchedEffect
        }
        runCatching {
            val path = WorkspaceAPI.agentPath(device.id, agentId, "changes", listOf("run" to run.id))
            LeverBridge.request<TurnReviewResponse>("GET", path)
        }.onSuccess { resp ->
            val native = resp.turnDiff
            groups = if (native != null) {
                if (native.reported && native.error.isNullOrEmpty()) {
                    listOf(TurnReviewGroup(root = native.root, available = true, files = native.files))
                } else {
                    emptyList()
                }
            } else {
                resp.changes
            }
        }.onFailure { err ->
            error = err.message ?: L("无法读取变更列表", "Failed to load changes")
        }
    }

    ModalBottomSheet(
        onDismissRequest = onDismiss,
        containerColor = colors.canvas,
        sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = true),
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .fillMaxHeight(0.88f)
                .padding(horizontal = 16.dp),
        ) {
            val currentSelection = selectedFile
            if (currentSelection != null && device != null) {
                SingleFileDiffPane(
                    device = device,
                    agentId = agentId,
                    rootId = currentSelection.first,
                    file = currentSelection.second,
                    runId = run.id,
                    onBack = { selectedFile = null },
                    onOpenWorkspace = onOpenWorkspace,
                )
            } else {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.SpaceBetween,
                ) {
                    Text(L("本轮文件变更", "Run Changes"), style = MaterialTheme.typography.titleMedium, color = colors.inkPrimary)
                    if (NodeAction.WORKSPACE.unavailableReason(device) == null) {
                        TextButton(onClick = onOpenWorkspace) {
                            Text(L("打开工作区", "Workspace"), color = colors.inkPrimary)
                        }
                    }
                }
                Spacer(Modifier.height(8.dp))

                when {
                    error != null -> Text(error!!, color = colors.inkSecondary, style = MaterialTheme.typography.bodyMedium)
                    groups == null -> Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
                        CircularProgressIndicator(modifier = Modifier.size(22.dp), strokeWidth = 2.dp, color = colors.inkSecondary)
                    }
                    groups!!.all { it.files.isNullOrEmpty() } -> Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
                        Text(L("本轮没有可查看的文件变更", "No file changes in this run"), color = colors.inkTertiary)
                    }
                    else -> {
                        LazyColumn(
                            verticalArrangement = Arrangement.spacedBy(8.dp),
                            contentPadding = PaddingValues(bottom = 28.dp),
                        ) {
                            groups!!.forEach { group ->
                                val files = group.files.orEmpty()
                                val rootName = agentRoots.firstOrNull { it.id == group.root.id }?.displayName ?: group.root.id
                                if (groups!!.size > 1) {
                                    item(key = "root:${group.root.id}") {
                                        Text(rootName, style = MaterialTheme.typography.labelMedium, color = colors.inkTertiary)
                                    }
                                }
                                items(files, key = { "${group.root.id}:${it.path}" }) { file ->
                                    DiffFileRowCard(file = file) {
                                        selectedFile = group.root.id to file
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
fun DiffFileRowCard(file: WorkspaceDiffFile, onClick: () -> Unit) {
    val colors = LeverTheme.colors
    val (letter, badgeColor) = when (file.status.lowercase()) {
        "added", "a" -> "A" to colors.runningEmerald
        "untracked", "?" -> "?" to colors.runningEmerald
        "deleted", "d" -> "D" to colors.unreadRed
        "renamed", "r" -> "R" to colors.approvalAmber
        else -> "M" to colors.inkSecondary
    }
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(12.dp))
            .background(colors.surface)
            .border(0.5.dp, colors.hairline, RoundedCornerShape(12.dp))
            .iosPressClickable { onClick() }
            .padding(horizontal = 12.dp, vertical = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Box(
            contentAlignment = Alignment.Center,
            modifier = Modifier
                .size(24.dp)
                .clip(RoundedCornerShape(6.dp))
                .background(badgeColor.copy(alpha = 0.14f)),
        ) {
            Text(letter, fontFamily = MonoCodeFamily, fontSize = 11.sp, fontWeight = FontWeight.Bold, color = badgeColor)
        }
        Column(modifier = Modifier.weight(1f)) {
            Text(
                text = file.path.substringAfterLast('/'),
                style = MaterialTheme.typography.titleSmall,
                color = colors.inkPrimary,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            Text(
                text = file.path,
                fontFamily = MonoCodeFamily,
                fontSize = 11.sp,
                color = colors.inkTertiary,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
        }
        if (file.binary == true) {
            Text(L("二进制", "Binary"), fontSize = 11.sp, color = colors.inkTertiary)
        } else {
            Row(horizontalArrangement = Arrangement.spacedBy(5.dp)) {
                if (file.additions > 0) Text("+${file.additions}", fontFamily = MonoCodeFamily, fontSize = 11.5.sp, color = colors.runningEmerald, style = TabularNumberStyle)
                if (file.deletions > 0) Text("-${file.deletions}", fontFamily = MonoCodeFamily, fontSize = 11.5.sp, color = colors.unreadRed, style = TabularNumberStyle)
            }
        }
    }
}

@Composable
private fun ColumnScope.SingleFileDiffPane(
    device: DeviceInfo,
    agentId: String,
    rootId: String,
    file: WorkspaceDiffFile,
    runId: String,
    onBack: () -> Unit,
    onOpenWorkspace: () -> Unit,
) {
    val colors = LeverTheme.colors
    val clipboard = LocalClipboardManager.current
    var patch by remember { mutableStateOf<String?>(null) }
    var error by remember { mutableStateOf<String?>(null) }

    LaunchedEffect(rootId, file.path) {
        val wsReason = NodeAction.WORKSPACE.unavailableReason(device)
        if (wsReason != null) {
            error = wsReason
            return@LaunchedEffect
        }
        if (file.binary == true) {
            error = L("二进制文件不支持纯文本差异预览", "Binary file diff preview is not supported")
            return@LaunchedEffect
        }
        runCatching {
            val path = WorkspaceAPI.agentPath(
                device.id,
                agentId,
                "diff",
                listOf("root" to rootId, "mode" to "turn", "path" to file.path, "run" to runId),
            )
            LeverBridge.request<WorkspaceDiffResult>("GET", path)
        }.onSuccess { res ->
            patch = res.patch
        }.onFailure { err ->
            error = err.message ?: L("无法读取文件差异", "Failed to load file diff")
        }
    }

    Row(
        modifier = Modifier.fillMaxWidth(),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        IconButton(onClick = onBack, modifier = Modifier.size(34.dp)) {
            Icon(Icons.AutoMirrored.Outlined.ArrowBack, contentDescription = L("返回列表", "Back to list"), tint = colors.inkPrimary)
        }
        Text(
            text = file.path.substringAfterLast('/'),
            style = MaterialTheme.typography.titleSmall,
            color = colors.inkPrimary,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
            modifier = Modifier.weight(1f),
        )
        if (!patch.isNullOrEmpty()) {
            IconButton(
                onClick = { clipboard.setText(AnnotatedString(patch!!)) },
                modifier = Modifier.size(34.dp),
            ) {
                Icon(Icons.Outlined.ContentCopy, contentDescription = L("复制补丁", "Copy patch"), tint = colors.inkSecondary, modifier = Modifier.size(17.dp))
            }
        }
    }

    Spacer(Modifier.height(6.dp))

    when {
        error != null -> {
            Column(verticalArrangement = Arrangement.spacedBy(10.dp), modifier = Modifier.padding(12.dp)) {
                Text(error!!, color = colors.inkSecondary)
                TextButton(onClick = onOpenWorkspace) { Text(L("前往工作区查看", "Open in Workspace"), color = colors.inkPrimary) }
            }
        }
        patch == null -> Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
            CircularProgressIndicator(modifier = Modifier.size(22.dp), strokeWidth = 2.dp, color = colors.inkSecondary)
        }
        else -> {
            UnifiedDiffLinesView(patch = patch!!, modifier = Modifier.weight(1f))
        }
    }
}

@Composable
fun UnifiedDiffLinesView(patch: String, modifier: Modifier = Modifier) {
    val colors = LeverTheme.colors
    val parsed = remember(patch) { UnifiedDiffParser.parse(patch).take(2000) }

    if (parsed.isEmpty()) {
        Box(modifier = modifier.fillMaxWidth(), contentAlignment = Alignment.Center) {
            Text(L("无文本差异", "No text diff"), color = colors.inkTertiary)
        }
        return
    }

    val hScroll = rememberScrollState()
    LazyColumn(
        modifier = modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(12.dp))
            .background(colors.surface)
            .border(0.5.dp, colors.hairline, RoundedCornerShape(12.dp)),
        contentPadding = PaddingValues(vertical = 8.dp),
    ) {
        items(parsed) { line ->
            val bg = when (line.kind) {
                DiffLineKind.ADD -> colors.runningEmeraldSoft
                DiffLineKind.DELETE -> colors.unreadRedSoft
                DiffLineKind.HUNK -> colors.surfaceInset
                else -> Color.Transparent
            }
            val fg = when (line.kind) {
                DiffLineKind.ADD -> colors.runningEmerald
                DiffLineKind.DELETE -> colors.unreadRed
                DiffLineKind.HUNK, DiffLineKind.HEADER -> colors.inkTertiary
                else -> colors.inkPrimary
            }
            val prefix = when (line.kind) {
                DiffLineKind.ADD -> "+"
                DiffLineKind.DELETE -> "-"
                DiffLineKind.CONTEXT -> " "
                else -> ""
            }
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .background(bg)
                    .padding(horizontal = 8.dp, vertical = 1.5.dp),
                verticalAlignment = Alignment.Top,
            ) {
                Text(
                    text = line.oldLine?.toString().orEmpty().padStart(4),
                    fontFamily = MonoCodeFamily,
                    fontSize = 11.sp,
                    color = colors.inkTertiary,
                    style = TabularNumberStyle,
                )
                Spacer(Modifier.width(4.dp))
                Text(
                    text = line.newLine?.toString().orEmpty().padStart(4),
                    fontFamily = MonoCodeFamily,
                    fontSize = 11.sp,
                    color = colors.inkTertiary,
                    style = TabularNumberStyle,
                )
                Spacer(Modifier.width(8.dp))
                Box(modifier = Modifier.weight(1f).horizontalScroll(hScroll)) {
                    Text(
                        text = "$prefix${line.text}",
                        fontFamily = MonoCodeFamily,
                        fontSize = 12.sp,
                        color = fg,
                        softWrap = false,
                    )
                }
            }
        }
    }
}
