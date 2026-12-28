package app.lever.mobile.ui.feed

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.outlined.Article
import androidx.compose.material.icons.outlined.Close
import androidx.compose.material.icons.outlined.Search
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
import app.lever.mobile.model.ChatRoute
import app.lever.mobile.model.GlobalSearchHit
import app.lever.mobile.model.TaskNoteSummary
import app.lever.mobile.store.LeverStore
import app.lever.mobile.theme.AgentAvatarView
import app.lever.mobile.theme.LeverTheme
import app.lever.mobile.theme.iosPressClickable
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.withContext

private data class NoteSearchHit(
    val deviceId: String,
    val deviceName: String,
    val note: TaskNoteSummary,
)

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun GlobalSearchSheet(
    store: LeverStore,
    spaceId: String?,
    onOpenNote: ((deviceId: String, noteId: String) -> Unit)? = null,
    onDismiss: () -> Unit,
) {
    val colors = LeverTheme.colors
    var query by remember { mutableStateOf("") }
    var hits by remember { mutableStateOf<List<GlobalSearchHit>>(emptyList()) }
    var noteHits by remember { mutableStateOf<List<NoteSearchHit>>(emptyList()) }
    var searching by remember { mutableStateOf(false) }

    LaunchedEffect(query) {
        val trimmed = query.trim()
        if (trimmed.isEmpty()) {
            hits = emptyList()
            noteHits = emptyList()
            searching = false
            return@LaunchedEffect
        }
        searching = true
        delay(120L)
        val localHits = store.searchGlobal(trimmed)
        hits = localHits
        val ftsKeys = withContext(Dispatchers.IO) {
            runCatching { store.db.searchNotes(trimmed).toSet() }.getOrDefault(emptySet())
        }
        val worksByDev = store.worksStore.state.value.worksByDevice
        noteHits = buildList {
            for ((devId, snap) in worksByDev) {
                val devName = store.deviceById(devId)?.name ?: devId
                for (note in snap.notes) {
                    if (note.state == "deleted") continue
                    val matchesFts = (devId to note.id) in ftsKeys
                    val matchesMeta = note.title.contains(trimmed, ignoreCase = true) ||
                        note.project.orEmpty().contains(trimmed, ignoreCase = true)
                    if (matchesFts || matchesMeta) {
                        add(NoteSearchHit(devId, devName, note))
                    }
                }
            }
        }.sortedByDescending { it.note.updatedAt ?: 0L }.take(20)
        val remoteHits = store.searchRemoteMessages(trimmed)
        if (remoteHits.isNotEmpty()) {
            hits = store.mergeGlobalSearchHits(localHits, remoteHits)
        }
        searching = false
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
            OutlinedTextField(
                value = query,
                onValueChange = { query = it },
                placeholder = { Text(L("搜索 Agent、对话、话题、消息与笔记…", "Search agents, chats, topics, messages & notes…"), color = colors.inkTertiary) },
                leadingIcon = { Icon(Icons.Outlined.Search, contentDescription = null, tint = colors.inkSecondary) },
                trailingIcon = {
                    if (query.isNotEmpty()) {
                        IconButton(onClick = { query = "" }) {
                            Icon(Icons.Outlined.Close, contentDescription = L("清空", "Clear"), tint = colors.inkSecondary)
                        }
                    }
                },
                singleLine = true,
                shape = RoundedCornerShape(14.dp),
                modifier = Modifier.fillMaxWidth(),
                colors = OutlinedTextFieldDefaults.colors(
                    focusedBorderColor = colors.inkPrimary,
                    unfocusedBorderColor = colors.hairlineStrong,
                    focusedContainerColor = colors.surface,
                    unfocusedContainerColor = colors.surface,
                    focusedTextColor = colors.inkPrimary,
                    unfocusedTextColor = colors.inkPrimary,
                ),
            )

            Spacer(Modifier.height(12.dp))

            when {
                query.isBlank() -> {
                    Box(modifier = Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
                        Text(L("支持本地 SQLite 全文检索（含对话、话题与笔记正文）", "Instant local full-text search across chats, topics, and notes"), style = MaterialTheme.typography.bodySmall, color = colors.inkTertiary)
                    }
                }
                searching && hits.isEmpty() && noteHits.isEmpty() -> {
                    Box(modifier = Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
                        CircularProgressIndicator(modifier = Modifier.size(22.dp), strokeWidth = 2.dp, color = colors.inkSecondary)
                    }
                }
                hits.isEmpty() && noteHits.isEmpty() -> {
                    Box(modifier = Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
                        Text(L("未找到匹配内容", "No matches found"), style = MaterialTheme.typography.bodyMedium, color = colors.inkTertiary)
                    }
                }
                else -> {
                    LazyColumn(
                        verticalArrangement = Arrangement.spacedBy(8.dp),
                        contentPadding = PaddingValues(bottom = 24.dp),
                    ) {
                        if (noteHits.isNotEmpty() && onOpenNote != null) {
                            item(key = "header-notes") {
                                Text(
                                    text = L("工作笔记 (${noteHits.size})", "Notes (${noteHits.size})"),
                                    style = MaterialTheme.typography.labelMedium,
                                    color = colors.inkSecondary,
                                    modifier = Modifier.padding(top = 4.dp, bottom = 2.dp),
                                )
                            }
                            items(noteHits, key = { "note:${it.deviceId}:${it.note.id}" }) { nh ->
                                Row(
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .clip(RoundedCornerShape(12.dp))
                                        .background(colors.surface)
                                        .border(0.5.dp, colors.hairline, RoundedCornerShape(12.dp))
                                        .iosPressClickable {
                                            onDismiss()
                                            onOpenNote(nh.deviceId, nh.note.id)
                                        }
                                        .padding(12.dp),
                                    verticalAlignment = Alignment.CenterVertically,
                                    horizontalArrangement = Arrangement.spacedBy(10.dp),
                                ) {
                                    Box(
                                        contentAlignment = Alignment.Center,
                                        modifier = Modifier
                                            .size(36.dp)
                                            .clip(RoundedCornerShape(10.dp))
                                            .background(colors.surfaceInset),
                                    ) {
                                        Icon(
                                            Icons.AutoMirrored.Outlined.Article,
                                            contentDescription = null,
                                            tint = colors.inkSecondary,
                                            modifier = Modifier.size(20.dp),
                                        )
                                    }
                                    Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                                        Row(
                                            verticalAlignment = Alignment.CenterVertically,
                                            horizontalArrangement = Arrangement.spacedBy(6.dp),
                                        ) {
                                            Text(
                                                text = L("笔记", "Note"),
                                                fontSize = 10.sp,
                                                fontWeight = FontWeight.Medium,
                                                color = colors.inkSecondary,
                                                modifier = Modifier
                                                    .clip(RoundedCornerShape(4.dp))
                                                    .background(colors.surfaceInset)
                                                    .padding(horizontal = 5.dp, vertical = 1.dp),
                                            )
                                            Text(
                                                text = nh.note.title.ifBlank { L("未命名笔记", "Untitled Note") },
                                                style = MaterialTheme.typography.titleSmall,
                                                color = colors.inkPrimary,
                                                maxLines = 1,
                                                overflow = TextOverflow.Ellipsis,
                                                modifier = Modifier.weight(1f),
                                            )
                                        }
                                        val sub = listOfNotNull(
                                            nh.note.project?.takeIf { it.isNotBlank() },
                                            nh.deviceName.takeIf { it.isNotBlank() },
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
                                }
                            }
                        }
                        if (hits.isNotEmpty() && noteHits.isNotEmpty() && onOpenNote != null) {
                            item(key = "header-chats") {
                                Text(
                                    text = L("对话与消息 (${hits.size})", "Chats & Messages (${hits.size})"),
                                    style = MaterialTheme.typography.labelMedium,
                                    color = colors.inkSecondary,
                                    modifier = Modifier.padding(top = 8.dp, bottom = 2.dp),
                                )
                            }
                        }
                        items(hits, key = { it.id }) { hit ->
                            Row(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .clip(RoundedCornerShape(12.dp))
                                    .background(colors.surface)
                                    .border(0.5.dp, colors.hairline, RoundedCornerShape(12.dp))
                                    .iosPressClickable {
                                        onDismiss()
                                        store.openChat(
                                            ChatRoute(
                                                deviceId = hit.deviceId,
                                                agentId = hit.agentId,
                                                chatId = hit.chatId,
                                                isPrivate = hit.isPrivate,
                                                initialTopicId = hit.topicId,
                                            ),
                                        )
                                    }
                                    .padding(12.dp),
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(10.dp),
                            ) {
                                AgentAvatarView(
                                    name = hit.agentName,
                                    avatar = hit.avatar,
                                    avatarSpec = hit.avatarSpec,
                                    spaceId = spaceId,
                                    deviceId = hit.deviceId,
                                    imageLoader = store.imagePipeline.imageLoader,
                                    size = 36.dp,
                                )
                                Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                                    Row(
                                        verticalAlignment = Alignment.CenterVertically,
                                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                                    ) {
                                        Text(
                                            text = hit.kind.label,
                                            fontSize = 10.sp,
                                            fontWeight = FontWeight.Medium,
                                            color = colors.inkSecondary,
                                            modifier = Modifier
                                                .clip(RoundedCornerShape(4.dp))
                                                .background(colors.surfaceInset)
                                                .padding(horizontal = 5.dp, vertical = 1.dp),
                                        )
                                        Text(
                                            text = hit.title,
                                            style = MaterialTheme.typography.titleSmall,
                                            color = colors.inkPrimary,
                                            maxLines = 1,
                                            overflow = TextOverflow.Ellipsis,
                                            modifier = Modifier.weight(1f),
                                        )
                                        if (hit.timeText.isNotEmpty()) {
                                            Text(hit.timeText, fontSize = 11.sp, color = colors.inkTertiary)
                                        }
                                    }
                                    Text(
                                        text = hit.subtitle,
                                        style = MaterialTheme.typography.bodySmall,
                                        color = colors.inkSecondary,
                                        maxLines = 2,
                                        overflow = TextOverflow.Ellipsis,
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
