package app.lever.mobile.ui.workspace

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import app.lever.mobile.core.LeverBridge
import app.lever.mobile.i18n.L
import app.lever.mobile.model.*
import app.lever.mobile.theme.LeverTheme
import app.lever.mobile.theme.MonoCodeFamily
import app.lever.mobile.theme.iosPressClickable
import kotlinx.serialization.encodeToString
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

object WorkspaceFileOpsApi {
    fun joinRelPath(parentDir: String, name: String): String {
        val cleanName = name.trim().trim('/')
        val cleanParent = parentDir.trim().trim('/')
        return if (cleanParent.isEmpty()) cleanName else "$cleanParent/$cleanName"
    }

    fun siblingRelPath(existingPath: String, newName: String): String {
        val cleanNew = newName.trim().trim('/')
        val parent = existingPath.substringBeforeLast('/', "")
        return if (parent.isEmpty()) cleanNew else "$parent/$cleanNew"
    }

    fun buildCreatePayload(rootPath: String, directory: Boolean): JsonObject = buildJsonObject {
        put("rootPath", rootPath)
        put("directory", directory)
    }

    fun buildRenamePayload(rootPath: String, destination: String): JsonObject = buildJsonObject {
        put("rootPath", rootPath)
        put("operation", "move")
        put("destination", destination)
    }

    fun buildDeletePayload(rootPath: String): JsonObject = buildJsonObject {
        put("rootPath", rootPath)
        put("operation", "delete")
    }

    suspend fun createEntry(
        deviceId: String,
        agentId: String,
        root: WorkspaceRoot,
        parentDir: String,
        name: String,
        directory: Boolean,
        sessionId: String? = null,
    ): Result<WorkspaceFileEntry> = runCatching {
        val relPath = joinRelPath(parentDir, name)
        val path = WorkspaceAPI.agentPath(
            deviceId,
            agentId,
            "files",
            listOf("root" to root.id, "path" to relPath),
            sessionId,
        )
        LeverBridge.request<WorkspaceFileEntry>(
            "POST",
            path,
            LeverJson.encodeToString(buildCreatePayload(root.path, directory)),
        )
    }

    suspend fun renameEntry(
        deviceId: String,
        agentId: String,
        root: WorkspaceRoot,
        entry: WorkspaceFileEntry,
        newName: String,
        sessionId: String? = null,
    ): Result<WorkspaceFileEntry> = runCatching {
        val destination = siblingRelPath(entry.path, newName)
        val path = WorkspaceAPI.agentPath(
            deviceId,
            agentId,
            "files/operation",
            listOf("root" to root.id, "path" to entry.path),
            sessionId,
        )
        LeverBridge.request<WorkspaceFileEntry>(
            "POST",
            path,
            LeverJson.encodeToString(buildRenamePayload(root.path, destination)),
        )
    }

    suspend fun deleteEntry(
        deviceId: String,
        agentId: String,
        root: WorkspaceRoot,
        entry: WorkspaceFileEntry,
        sessionId: String? = null,
    ): Result<Unit> = runCatching {
        val path = WorkspaceAPI.agentPath(
            deviceId,
            agentId,
            "files/operation",
            listOf("root" to root.id, "path" to entry.path),
            sessionId,
        )
        LeverBridge.requestVoid(
            "POST",
            path,
            LeverJson.encodeToString(buildDeletePayload(root.path)),
        )
    }
}

@Composable
fun CreateWorkspaceEntryDialog(
    currentDir: String,
    busy: Boolean,
    onDismiss: () -> Unit,
    onCreate: (name: String, isDirectory: Boolean) -> Unit,
) {
    val colors = LeverTheme.colors
    var isDir by remember { mutableStateOf(false) }
    var name by remember { mutableStateOf("") }
    val validName = name.trim().let { it.isNotEmpty() && !it.contains('/') && it != "." && it != ".." }

    AlertDialog(
        onDismissRequest = { if (!busy) onDismiss() },
        containerColor = colors.surface,
        title = { Text(L("新建文件或文件夹", "New File or Folder"), color = colors.inkPrimary) },
        text = {
            Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(10.dp))
                        .background(colors.surfaceInset)
                        .padding(3.dp),
                    horizontalArrangement = Arrangement.spacedBy(3.dp),
                ) {
                    listOf(false to L("文件", "File"), true to L("文件夹", "Folder")).forEach { (dirFlag, label) ->
                        val picked = isDir == dirFlag
                        Box(
                            contentAlignment = Alignment.Center,
                            modifier = Modifier
                                .weight(1f)
                                .clip(RoundedCornerShape(8.dp))
                                .background(if (picked) colors.segmentedThumb else Color.Transparent)
                                .iosPressClickable { isDir = dirFlag }
                                .padding(vertical = 7.dp),
                        ) {
                            Text(
                                text = label,
                                fontSize = 13.sp,
                                fontWeight = if (picked) FontWeight.SemiBold else FontWeight.Normal,
                                color = if (picked) colors.inkPrimary else colors.inkSecondary,
                            )
                        }
                    }
                }
                if (currentDir.isNotEmpty()) {
                    Text(
                        text = L("位于：$currentDir/", "In: $currentDir/"),
                        fontFamily = MonoCodeFamily,
                        fontSize = 11.5.sp,
                        color = colors.inkTertiary,
                    )
                }
                OutlinedTextField(
                    value = name,
                    onValueChange = { name = it },
                    placeholder = {
                        Text(
                            if (isDir) L("例如：docs", "e.g. docs") else L("例如：notes.md", "e.g. notes.md"),
                            color = colors.inkTertiary,
                        )
                    },
                    singleLine = true,
                    enabled = !busy,
                    modifier = Modifier.fillMaxWidth(),
                    shape = RoundedCornerShape(10.dp),
                )
            }
        },
        confirmButton = {
            Button(
                onClick = { onCreate(name.trim(), isDir) },
                enabled = validName && !busy,
                shape = RoundedCornerShape(10.dp),
            ) {
                Text(if (busy) L("创建中…", "Creating…") else L("创建", "Create"))
            }
        },
        dismissButton = {
            TextButton(onClick = onDismiss, enabled = !busy) {
                Text(L("取消", "Cancel"), color = colors.inkSecondary)
            }
        },
    )
}

@Composable
fun RenameWorkspaceEntryDialog(
    entry: WorkspaceFileEntry,
    busy: Boolean,
    onDismiss: () -> Unit,
    onRename: (newName: String) -> Unit,
) {
    val colors = LeverTheme.colors
    var name by remember(entry.path) { mutableStateOf(entry.name) }
    val trimmed = name.trim()
    val valid = trimmed.isNotEmpty() && trimmed != entry.name && !trimmed.contains('/') && trimmed != "." && trimmed != ".."

    AlertDialog(
        onDismissRequest = { if (!busy) onDismiss() },
        containerColor = colors.surface,
        title = { Text(if (entry.directory) L("重命名文件夹", "Rename Folder") else L("重命名文件", "Rename File"), color = colors.inkPrimary) },
        text = {
            OutlinedTextField(
                value = name,
                onValueChange = { name = it },
                singleLine = true,
                enabled = !busy,
                modifier = Modifier.fillMaxWidth(),
                shape = RoundedCornerShape(10.dp),
            )
        },
        confirmButton = {
            Button(
                onClick = { onRename(trimmed) },
                enabled = valid && !busy,
                shape = RoundedCornerShape(10.dp),
            ) {
                Text(if (busy) L("保存中…", "Saving…") else L("重命名", "Rename"))
            }
        },
        dismissButton = {
            TextButton(onClick = onDismiss, enabled = !busy) {
                Text(L("取消", "Cancel"), color = colors.inkSecondary)
            }
        },
    )
}

@Composable
fun DeleteWorkspaceEntryDialog(
    entry: WorkspaceFileEntry,
    busy: Boolean,
    onDismiss: () -> Unit,
    onConfirm: () -> Unit,
) {
    val colors = LeverTheme.colors
    AlertDialog(
        onDismissRequest = { if (!busy) onDismiss() },
        containerColor = colors.surface,
        title = { Text(if (entry.directory) L("删除文件夹？", "Delete Folder?") else L("删除文件？", "Delete File?"), color = colors.inkPrimary) },
        text = {
            Text(
                text = if (entry.directory) {
                    L("将永久删除文件夹「${entry.name}」及其中的全部内容，此操作无法撤销。", "Permanently delete folder \"${entry.name}\" and all of its contents? This cannot be undone.")
                } else {
                    L("将永久删除文件「${entry.name}」，此操作无法撤销。", "Permanently delete file \"${entry.name}\"? This cannot be undone.")
                },
                color = colors.inkSecondary,
            )
        },
        confirmButton = {
            Button(
                onClick = onConfirm,
                enabled = !busy,
                colors = ButtonDefaults.buttonColors(containerColor = colors.unreadRed, contentColor = Color.White),
                shape = RoundedCornerShape(10.dp),
            ) {
                Text(if (busy) L("删除中…", "Deleting…") else L("确认删除", "Delete"))
            }
        },
        dismissButton = {
            TextButton(onClick = onDismiss, enabled = !busy) {
                Text(L("取消", "Cancel"), color = colors.inkSecondary)
            }
        },
    )
}
