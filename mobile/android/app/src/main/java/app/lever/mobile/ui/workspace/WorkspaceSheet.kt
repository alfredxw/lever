package app.lever.mobile.ui.workspace

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.outlined.ArrowBack
import androidx.compose.material.icons.outlined.*
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalClipboardManager
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import app.lever.mobile.core.LeverBridge
import app.lever.mobile.core.LeverCoreException
import app.lever.mobile.core.media.LeverMedia
import app.lever.mobile.i18n.L
import app.lever.mobile.model.*
import app.lever.mobile.store.LeverStore
import app.lever.mobile.theme.LeverHaptics
import app.lever.mobile.theme.LeverTheme
import app.lever.mobile.theme.MonoCodeFamily
import app.lever.mobile.theme.iosPressClickable
import app.lever.mobile.ui.chat.ChatFileLinkTarget
import app.lever.mobile.ui.chat.ChatLinkDestination
import app.lever.mobile.ui.chat.ChatLinkResolver
import app.lever.mobile.ui.chat.ChatMediaContext
import app.lever.mobile.ui.chat.DiffFileRowCard
import app.lever.mobile.ui.chat.InlineHtmlArtifactPreview
import app.lever.mobile.ui.chat.LocalChatLinkHandler
import app.lever.mobile.ui.chat.LocalChatMediaContext
import app.lever.mobile.ui.chat.MarkdownContentView
import app.lever.mobile.ui.chat.UnifiedDiffLinesView
import app.lever.mobile.ui.chat.isAllowedPreviewAssetPath
import app.lever.mobile.ui.chat.openExternalWebUrl
import app.lever.mobile.ui.chat.openSystemUrl
import coil3.compose.AsyncImage
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.serialization.encodeToString
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

private enum class WorkspaceSearchMode(val apiValue: String) {
    PATH("path"),
    CONTENT("content");

    val label: String
        get() = when (this) {
            PATH -> L("文件名", "Filename")
            CONTENT -> L("内容", "Content")
        }
}

private enum class WorkspaceTab {
    FILES,
    CHANGES,
    COMMITS,
    SEARCH;

    val label: String
        get() = when (this) {
            FILES -> L("文件", "Files")
            CHANGES -> L("变更", "Changes")
            COMMITS -> L("提交", "Commits")
            SEARCH -> L("搜索", "Search")
        }
}

private data class OpenedFileTarget(
    val root: WorkspaceRoot,
    val entry: WorkspaceFileEntry,
    val highlightLine: Int? = null,
    val preferHtmlPreview: Boolean = false,
)

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun WorkspaceSheet(
    device: DeviceInfo,
    agentId: String,
    initialRoots: List<WorkspaceRoot>,
    initialPrimaryRootId: String? = null,
    initialDestination: InitialWorkspaceDestination? = null,
    sessionId: String? = null,
    store: LeverStore,
    onDismiss: () -> Unit,
) {
    val colors = LeverTheme.colors
    val context = LocalContext.current
    val clipboard = LocalClipboardManager.current
    val view = LocalView.current
    val scope = rememberCoroutineScope()

    var showDesktop by remember(device.id) { mutableStateOf(false) }
    if (showDesktop) RemoteDesktopDialog(device) { showDesktop = false }

    val defaultRoot = remember(initialRoots, initialPrimaryRootId, initialDestination) {
        when (initialDestination) {
            is InitialWorkspaceDestination.File -> initialDestination.root
            is InitialWorkspaceDestination.Directory -> initialDestination.root
            else -> initialRoots.firstOrNull { it.id == initialPrimaryRootId } ?: initialRoots.firstOrNull()
        }
    }
    var roots by remember { mutableStateOf(initialRoots) }
    var primaryRootId by remember { mutableStateOf(initialPrimaryRootId) }
    var selectedRoot by remember { mutableStateOf(defaultRoot) }
    var activeTab by remember { mutableStateOf(WorkspaceTab.FILES) }

    // File Browser state (workspace or read-only host path)
    var currentDir by remember {
        mutableStateOf(
            when (initialDestination) {
                is InitialWorkspaceDestination.File -> initialDestination.path.substringBeforeLast('/', "")
                is InitialWorkspaceDestination.Directory ->
                    if (initialDestination.path == ".") "" else initialDestination.path.trimEnd('/')
                else -> ""
            },
        )
    }
    var activeHostDir by remember {
        mutableStateOf<String?>(
            when (initialDestination) {
                is InitialWorkspaceDestination.HostFile -> ChatLinkResolver.hostParentDirectory(initialDestination.path)
                is InitialWorkspaceDestination.HostDirectory -> initialDestination.path
                else -> null
            },
        )
    }
    var entries by remember { mutableStateOf<List<WorkspaceFileEntry>>(emptyList()) }
    var loadingEntries by remember { mutableStateOf(false) }
    var entriesError by remember { mutableStateOf<String?>(null) }
    var dirReloadToken by remember { mutableIntStateOf(0) }
    var fileStack by remember {
        mutableStateOf(
            when (initialDestination) {
                is InitialWorkspaceDestination.File -> listOf(
                    OpenedFileTarget(
                        root = initialDestination.root,
                        entry = WorkspaceFileEntry(
                            name = initialDestination.path.substringAfterLast('/'),
                            path = initialDestination.path,
                        ),
                        highlightLine = initialDestination.highlightLine,
                        preferHtmlPreview = initialDestination.preferHtmlPreview,
                    ),
                )
                is InitialWorkspaceDestination.HostFile -> {
                    val parent = ChatLinkResolver.hostParentDirectory(initialDestination.path)
                    listOf(
                        OpenedFileTarget(
                            root = WorkspaceRoot.host(parent),
                            entry = WorkspaceFileEntry(
                                name = initialDestination.path.substringAfterLast('/').ifEmpty { initialDestination.path },
                                path = initialDestination.path,
                            ),
                            highlightLine = initialDestination.highlightLine,
                            preferHtmlPreview = initialDestination.preferHtmlPreview,
                        ),
                    )
                }
                else -> emptyList()
            },
        )
    }

    // Git Changes & Commits state
    var gitDiff by remember { mutableStateOf<WorkspaceDiffResult?>(null) }
    var commits by remember { mutableStateOf<List<WorkspaceGitCommit>>(emptyList()) }
    var loadingCommits by remember { mutableStateOf(false) }
    var selectedCommit by remember { mutableStateOf<WorkspaceGitCommit?>(null) }
    var commitDiffFiles by remember { mutableStateOf<List<WorkspaceDiffFile>>(emptyList()) }
    var selectedDiffFile by remember { mutableStateOf<WorkspaceDiffFile?>(null) }
    var selectedDiffPatch by remember { mutableStateOf<String?>(null) }

    // Search state
    var searchQuery by remember { mutableStateOf("") }
    var searchMode by remember { mutableStateOf(WorkspaceSearchMode.CONTENT) }
    var searchMatches by remember { mutableStateOf<List<WorkspaceFileMatch>>(emptyList()) }
    var searchTruncated by remember { mutableStateOf(false) }
    var searchError by remember { mutableStateOf<String?>(null) }
    var searchNonce by remember { mutableIntStateOf(0) }
    var searching by remember { mutableStateOf(false) }

    // File CRUD dialogs state
    var showCreateEntry by remember { mutableStateOf(false) }
    var renamingEntry by remember { mutableStateOf<WorkspaceFileEntry?>(null) }
    var deletingEntry by remember { mutableStateOf<WorkspaceFileEntry?>(null) }
    var fileOpBusy by remember { mutableStateOf(false) }
    var liveFileVersion by remember { mutableIntStateOf(0) }
    val canMutateFiles = device.node?.readOnlyFs != true && selectedRoot != null && activeHostDir == null
    val watchSpec = remember(agentId, sessionId) {
        if (!sessionId.isNullOrBlank()) "$agentId:s:$sessionId" else agentId
    }

    DisposableEffect(device.id, watchSpec) {
        val startBody = LeverJson.encodeToString(
            buildJsonObject {
                put("node", device.id)
                put("agentId", agentId)
                put("sessionId", sessionId.orEmpty())
            },
        )
        CoroutineScope(Dispatchers.IO).launch {
            runCatching { LeverBridge.request<Boolean>("POST", "/native/workspace/watch", startBody) }
        }
        onDispose {
            val stopBody = LeverJson.encodeToString(
                buildJsonObject {
                    put("node", "")
                    put("agentId", "")
                },
            )
            CoroutineScope(Dispatchers.IO).launch {
                runCatching { LeverBridge.request<Boolean>("POST", "/native/workspace/watch", stopBody) }
            }
        }
    }

    LaunchedEffect(device.id, watchSpec) {
        var lastGitBumpMs = 0L
        LeverBridge.ephemeralEvents.collect { coreEvent ->
            if (coreEvent.kind != "workspace_event") return@collect
            val rootObj = runCatching { LeverJson.parseToJsonElement(coreEvent.payload) as? JsonObject }.getOrNull()
                ?: return@collect
            val evNode = (rootObj["nodeId"] as? JsonPrimitive)?.content.orEmpty()
            val evSpec = (rootObj["spec"] as? JsonPrimitive)?.content.orEmpty()
            if (evNode != device.id || evSpec != watchSpec) return@collect
            val ev = rootObj["event"] as? JsonObject ?: return@collect
            val overflow = (ev["overflow"] as? JsonPrimitive)?.booleanOrNull == true
            val hasDirs = (ev["dirs"] as? JsonArray)?.isNotEmpty() == true
            val hasPaths = (ev["paths"] as? JsonArray)?.isNotEmpty() == true
            val hasRemoved = (ev["removed"] as? JsonArray)?.isNotEmpty() == true
            val gitStatus = (ev["gitStatus"] as? JsonPrimitive)?.booleanOrNull == true
            val gitRefs = (ev["gitRefs"] as? JsonPrimitive)?.booleanOrNull == true

            val hasFileChange = overflow || hasDirs || hasPaths || hasRemoved
            if (hasFileChange) {
                liveFileVersion++
                if (activeTab == WorkspaceTab.FILES && !showCreateEntry && renamingEntry == null) {
                    dirReloadToken++
                }
            }
            if ((overflow || gitStatus || gitRefs) && (activeTab == WorkspaceTab.CHANGES || activeTab == WorkspaceTab.COMMITS)) {
                val now = System.currentTimeMillis()
                if (now - lastGitBumpMs >= 1500L) {
                    lastGitBumpMs = now
                    dirReloadToken++
                }
            }
        }
    }

    LaunchedEffect(device.id, agentId) {
        if (roots.isEmpty()) {
            runCatching {
                WorkspaceAPI.fetchRoots(device.id, agentId)
            }.getOrNull()?.let { (fetched, fetchedPrimary) ->
                roots = fetched
                primaryRootId = fetchedPrimary
                if (selectedRoot == null) {
                    selectedRoot = fetched.firstOrNull { it.id == fetchedPrimary } ?: fetched.firstOrNull()
                }
            }
        }
    }

    LaunchedEffect(selectedRoot?.id, currentDir, activeHostDir, activeTab, dirReloadToken) {
        val hostDir = activeHostDir
        if (hostDir != null) {
            loadingEntries = true
            entriesError = null
            runCatching {
                LeverBridge.request<List<WorkspaceFileEntry>>("GET", WorkspaceAPI.hostFilesPath(device.id, hostDir))
            }.onSuccess { list ->
                entries = list
                    .map { it.copy(path = ChatLinkResolver.joinHostPath(hostDir, it.name)) }
                    .sortedWith(compareByDescending<WorkspaceFileEntry> { it.directory }.thenBy { it.name.lowercase() })
            }.onFailure { err ->
                entries = emptyList()
                entriesError = if (err is LeverCoreException.Http && err.status == 404) {
                    L("目录不存在，或属于受保护路径暂不支持远程读取", "Directory does not exist or is a protected path unavailable remotely")
                } else {
                    err.message ?: L("读取目录失败", "Failed to read directory")
                }
            }
            loadingEntries = false
            return@LaunchedEffect
        }
        val root = selectedRoot ?: return@LaunchedEffect
        if (activeTab == WorkspaceTab.FILES) {
            loadingEntries = true
            entriesError = null
            runCatching {
                val q = buildList {
                    add("root" to root.id)
                    if (currentDir.isNotEmpty()) add("path" to currentDir)
                }
                LeverBridge.request<List<WorkspaceFileEntry>>("GET", WorkspaceAPI.agentPath(device.id, agentId, "files", q, sessionId))
            }.onSuccess { list ->
                entries = list.sortedWith(compareByDescending<WorkspaceFileEntry> { it.directory }.thenBy { it.name.lowercase() })
            }.onFailure { err ->
                entriesError = err.message ?: L("读取目录失败", "Failed to read directory")
            }
            loadingEntries = false
        } else if (activeTab == WorkspaceTab.CHANGES) {
            runCatching {
                val path = WorkspaceAPI.agentPath(device.id, agentId, "diff", listOf("root" to root.id, "mode" to "working"), sessionId)
                LeverBridge.request<WorkspaceDiffResult>("GET", path)
            }.onSuccess { gitDiff = it }
        } else if (activeTab == WorkspaceTab.COMMITS) {
            loadingCommits = true
            selectedCommit = null
            commitDiffFiles = emptyList()
            runCatching {
                val path = WorkspaceAPI.agentPath(device.id, agentId, "commits", listOf("root" to root.id), sessionId)
                LeverBridge.request<List<WorkspaceGitCommit>>("GET", path)
            }.onSuccess { commits = it }
            loadingCommits = false
        }
    }

    LaunchedEffect(activeTab, selectedRoot?.id, searchQuery, searchMode, sessionId, searchNonce) {
        if (activeTab != WorkspaceTab.SEARCH) return@LaunchedEffect
        val root = selectedRoot ?: return@LaunchedEffect
        val trimmed = searchQuery.trim()
        if (trimmed.isEmpty()) {
            searchMatches = emptyList()
            searchTruncated = false
            searchError = null
            searching = false
            return@LaunchedEffect
        }
        searching = true
        searchError = null
        delay(220)
        runCatching {
            val p = WorkspaceAPI.agentPath(
                device.id,
                agentId,
                "files/search",
                listOf(
                    "root" to root.id,
                    "query" to trimmed,
                    "mode" to searchMode.apiValue,
                ),
                sessionId,
            )
            LeverBridge.request<WorkspaceFileSearch>("GET", p)
        }.onSuccess { res ->
            searchMatches = res.matches.orEmpty()
            searchTruncated = res.truncated == true
        }.onFailure { err ->
            searchMatches = emptyList()
            searchTruncated = false
            searchError = err.message ?: L("搜索失败", "Search failed")
        }
        searching = false
    }

    fun openLinkedUrl(fromRoot: WorkspaceRoot, fromPath: String, rawUrl: String) {
        when (val dest = ChatLinkResolver.classify(rawUrl)) {
            is ChatLinkDestination.Web -> {
                LeverHaptics.light(view)
                openExternalWebUrl(context, dest.url)
            }
            is ChatLinkDestination.System -> openSystemUrl(context, dest.url)
            is ChatLinkDestination.Anchor, ChatLinkDestination.Unsupported -> Unit
            is ChatLinkDestination.File -> {
                LeverHaptics.light(view)
                val target = dest.target
                val resolved = ChatLinkResolver.resolveDocumentRelativePath(fromRoot, fromPath, rawUrl) ?: return
                if (ChatLinkResolver.isHostPath(resolved)) {
                    val hostLink = ChatFileLinkTarget(
                        path = resolved,
                        line = target.line,
                        column = target.column,
                        fragment = target.fragment,
                        isExplicitDirectory = target.isExplicitDirectory,
                        rawDisplayPath = resolved,
                    )
                    val wsMatch = ChatLinkResolver.resolveWorkspaceTarget(hostLink, roots, selectedRoot?.id ?: primaryRootId)
                    if (wsMatch != null) {
                        if (wsMatch.isDirectory) {
                            fileStack = emptyList()
                            activeHostDir = null
                            selectedRoot = wsMatch.root
                            currentDir = if (wsMatch.path == ".") "" else wsMatch.path
                            activeTab = WorkspaceTab.FILES
                        } else {
                            fileStack = fileStack + OpenedFileTarget(
                                root = wsMatch.root,
                                entry = WorkspaceFileEntry(
                                    name = wsMatch.path.substringAfterLast('/'),
                                    path = wsMatch.path,
                                ),
                                highlightLine = target.line,
                                preferHtmlPreview = target.isHtml,
                            )
                        }
                    } else if (device.supportsHostFiles) {
                        if (target.isExplicitDirectory || ChatLinkResolver.isHostRootDirectory(resolved)) {
                            fileStack = emptyList()
                            activeHostDir = resolved
                        } else {
                            val parent = ChatLinkResolver.hostParentDirectory(resolved)
                            fileStack = fileStack + OpenedFileTarget(
                                root = WorkspaceRoot.host(parent),
                                entry = WorkspaceFileEntry(
                                    name = resolved.substringAfterLast('/').ifEmpty { resolved },
                                    path = resolved,
                                ),
                                highlightLine = target.line,
                                preferHtmlPreview = target.isHtml,
                            )
                        }
                    } else {
                        store.showBanner(L("该文件在工作区之外，请先升级电脑端 Lever", "This file is outside the workspace. Please update Lever Desktop first."))
                    }
                } else {
                    if (target.isExplicitDirectory) {
                        fileStack = emptyList()
                        activeHostDir = null
                        selectedRoot = fromRoot
                        currentDir = resolved
                        activeTab = WorkspaceTab.FILES
                    } else {
                        fileStack = fileStack + OpenedFileTarget(
                            root = fromRoot,
                            entry = WorkspaceFileEntry(
                                name = resolved.substringAfterLast('/'),
                                path = resolved,
                            ),
                            highlightLine = target.line,
                            preferHtmlPreview = target.isHtml,
                        )
                    }
                }
            }
        }
    }

    ModalBottomSheet(
        onDismissRequest = onDismiss,
        containerColor = colors.canvas,
        sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = true),
    ) {
        BackHandler(enabled = fileStack.isNotEmpty() || selectedDiffFile != null) {
            when {
                fileStack.isNotEmpty() -> fileStack = fileStack.dropLast(1)
                selectedDiffFile != null -> {
                    selectedDiffFile = null
                    selectedDiffPatch = null
                }
            }
        }

        Column(
            modifier = Modifier
                .fillMaxWidth()
                .fillMaxHeight(0.92f)
                .padding(horizontal = 16.dp),
        ) {
            val activeFile = fileStack.lastOrNull()
            if (activeFile != null) {
                WorkspaceFileReaderPane(
                    device = device,
                    agentId = agentId,
                    root = activeFile.root,
                    entry = activeFile.entry,
                    roots = roots,
                    primaryRootId = selectedRoot?.id ?: primaryRootId,
                    sessionId = sessionId,
                    highlightLine = activeFile.highlightLine,
                    initialHtmlPreview = activeFile.preferHtmlPreview,
                    liveVersion = liveFileVersion,
                    store = store,
                    onBack = {
                        val popped = fileStack.lastOrNull()
                        val remaining = fileStack.dropLast(1)
                        fileStack = remaining
                        if (remaining.isEmpty() && popped != null) {
                            if (popped.root.isHost) {
                                activeHostDir = ChatLinkResolver.hostParentDirectory(popped.entry.path)
                            } else {
                                activeHostDir = null
                                selectedRoot = popped.root
                                currentDir = popped.entry.path.substringBeforeLast('/', "")
                            }
                        }
                    },
                    onOpenLinkedUrl = { rawUrl ->
                        openLinkedUrl(activeFile.root, activeFile.entry.path, rawUrl)
                    },
                    onOpenDirectory = { dirPath ->
                        fileStack = fileStack.dropLast(1)
                        if (activeFile.root.isHost) {
                            activeHostDir = dirPath
                        } else {
                            activeHostDir = null
                            selectedRoot = activeFile.root
                            currentDir = if (dirPath == ".") "" else dirPath.trimEnd('/')
                            activeTab = WorkspaceTab.FILES
                        }
                    },
                )
            } else if (activeHostDir != null) {
                val hostDir = activeHostDir!!
                val hostTitle = if (ChatLinkResolver.isHostRootDirectory(hostDir)) {
                    hostDir
                } else {
                    hostDir.trimEnd('/').substringAfterLast('/', hostDir)
                }
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.SpaceBetween,
                ) {
                    Row(
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(8.dp),
                        modifier = Modifier.weight(1f),
                    ) {
                        Text(
                            text = hostTitle,
                            style = MaterialTheme.typography.titleMedium,
                            color = colors.inkPrimary,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                        )
                        Text(
                            text = L("只读", "Read-Only"),
                            fontSize = 11.sp,
                            color = colors.inkTertiary,
                            modifier = Modifier
                                .clip(RoundedCornerShape(6.dp))
                                .background(colors.surfaceInset)
                                .padding(horizontal = 6.dp, vertical = 2.dp),
                        )
                    }
                    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(2.dp)) {
                        if (roots.isNotEmpty()) {
                            TextButton(
                                onClick = {
                                    activeHostDir = null
                                    activeTab = WorkspaceTab.FILES
                                },
                            ) { Text(L("工作区", "Workspace"), color = colors.inkSecondary, fontSize = 12.5.sp) }
                        }
                        TextButton(onClick = onDismiss) { Text(L("完成", "Done"), color = colors.inkPrimary) }
                    }
                }

                // Scrollable host path breadcrumbs
                val crumbs = remember(hostDir) { ChatLinkResolver.hostBreadcrumbs(hostDir) }
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(4.dp),
                    modifier = Modifier
                        .fillMaxWidth()
                        .horizontalScroll(rememberScrollState())
                        .padding(vertical = 6.dp),
                ) {
                    crumbs.forEachIndexed { idx, (label, path) ->
                        val isLast = idx == crumbs.lastIndex
                        Text(
                            text = label,
                            fontSize = 12.sp,
                            fontWeight = if (isLast) FontWeight.SemiBold else FontWeight.Normal,
                            color = if (isLast) colors.inkPrimary else colors.inkSecondary,
                            modifier = Modifier
                                .clip(RoundedCornerShape(8.dp))
                                .background(if (isLast) colors.surfaceInset else Color.Transparent)
                                .iosPressClickable {
                                    if (!isLast) {
                                        LeverHaptics.light(view)
                                        activeHostDir = path
                                    }
                                }
                                .padding(horizontal = 7.dp, vertical = 3.dp),
                        )
                        if (!isLast) {
                            Icon(
                                Icons.Outlined.ChevronRight,
                                contentDescription = null,
                                tint = colors.inkTertiary,
                                modifier = Modifier.size(13.dp),
                            )
                        }
                    }
                }

                when {
                    loadingEntries -> Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
                        CircularProgressIndicator(modifier = Modifier.size(22.dp), strokeWidth = 2.dp, color = colors.inkSecondary)
                    }
                    entriesError != null -> Column(
                        modifier = Modifier.fillMaxSize().padding(horizontal = 24.dp),
                        verticalArrangement = Arrangement.Center,
                        horizontalAlignment = Alignment.CenterHorizontally,
                    ) {
                        Icon(Icons.Outlined.ErrorOutline, contentDescription = null, tint = colors.inkTertiary, modifier = Modifier.size(28.dp))
                        Spacer(Modifier.height(10.dp))
                        Text(entriesError!!, color = colors.inkSecondary, fontSize = 13.5.sp, textAlign = TextAlign.Center)
                        Spacer(Modifier.height(14.dp))
                        Row(horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                            Button(onClick = { dirReloadToken++ }) { Text(L("重试", "Retry")) }
                            OutlinedButton(
                                onClick = {
                                    clipboard.setText(AnnotatedString(hostDir))
                                    LeverHaptics.light(view)
                                    store.showBanner(L("已复制目录路径", "Directory path copied"))
                                },
                            ) { Text(L("复制路径", "Copy Path")) }
                        }
                    }
                    entries.isEmpty() -> Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
                        Text(L("目录为空", "Empty directory"), color = colors.inkTertiary, fontSize = 13.5.sp)
                    }
                    else -> LazyColumn(
                        verticalArrangement = Arrangement.spacedBy(6.dp),
                        contentPadding = PaddingValues(bottom = 28.dp),
                        modifier = Modifier.weight(1f),
                    ) {
                        items(entries, key = { it.path }) { entry ->
                            Row(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .clip(RoundedCornerShape(11.dp))
                                    .background(colors.surface)
                                    .border(0.5.dp, colors.hairline, RoundedCornerShape(11.dp))
                                    .iosPressClickable {
                                        LeverHaptics.light(view)
                                        if (entry.directory) {
                                            activeHostDir = entry.path
                                        } else {
                                            val parent = ChatLinkResolver.hostParentDirectory(entry.path)
                                            fileStack = listOf(
                                                OpenedFileTarget(
                                                    root = WorkspaceRoot.host(parent),
                                                    entry = entry,
                                                    preferHtmlPreview = WorkspaceFileKind.classify(entry.path) == WorkspaceFileKind.HTML,
                                                ),
                                            )
                                        }
                                    }
                                    .padding(horizontal = 12.dp, vertical = 10.dp),
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(10.dp),
                            ) {
                                Icon(
                                    imageVector = if (entry.directory) Icons.Outlined.Folder else Icons.Outlined.Description,
                                    contentDescription = null,
                                    tint = colors.inkSecondary,
                                    modifier = Modifier.size(18.dp),
                                )
                                Text(
                                    text = entry.name,
                                    style = MaterialTheme.typography.bodyMedium,
                                    color = colors.inkPrimary,
                                    maxLines = 1,
                                    overflow = TextOverflow.Ellipsis,
                                    modifier = Modifier.weight(1f),
                                )
                                if (!entry.directory) {
                                    Text(formatByteSize(entry.size), fontSize = 11.sp, color = colors.inkTertiary)
                                } else {
                                    Icon(Icons.Outlined.ChevronRight, contentDescription = null, tint = colors.inkTertiary, modifier = Modifier.size(16.dp))
                                }
                            }
                        }
                    }
                }
            } else if (selectedDiffFile != null && selectedRoot != null) {
                Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    IconButton(onClick = { selectedDiffFile = null; selectedDiffPatch = null }) {
                        Icon(Icons.AutoMirrored.Outlined.ArrowBack, contentDescription = L("返回", "Back"), tint = colors.inkPrimary)
                    }
                    Text(selectedDiffFile!!.path, style = MaterialTheme.typography.titleSmall, color = colors.inkPrimary, maxLines = 1, overflow = TextOverflow.Ellipsis)
                }
                Spacer(Modifier.height(6.dp))
                val patch = selectedDiffPatch
                if (patch == null) {
                    Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
                        CircularProgressIndicator(modifier = Modifier.size(22.dp), strokeWidth = 2.dp, color = colors.inkSecondary)
                    }
                } else {
                    UnifiedDiffLinesView(patch = patch, modifier = Modifier.weight(1f))
                }
            } else {
                // Header + Root Switcher
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.SpaceBetween,
                ) {
                    Text(L("远程工作区", "Workspace"), style = MaterialTheme.typography.titleMedium, color = colors.inkPrimary, modifier = Modifier.weight(1f))
                    if (device.canOpenDesktop) {
                        IconButton(onClick = { showDesktop = true }) {
                            Icon(Icons.Outlined.DesktopWindows, contentDescription = L("远程桌面", "Remote Desktop"), tint = colors.inkPrimary)
                        }
                    }
                    TextButton(onClick = onDismiss) { Text(L("完成", "Done"), color = colors.inkPrimary) }
                }

                if (roots.size > 1) {
                    Row(
                        modifier = Modifier.horizontalScroll(rememberScrollState()).padding(vertical = 4.dp),
                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                    ) {
                        roots.forEach { r ->
                            val picked = r.id == selectedRoot?.id
                            Text(
                                text = r.displayName,
                                fontSize = 12.sp,
                                color = if (picked) colors.userBubbleInk else colors.inkSecondary,
                                modifier = Modifier
                                    .clip(RoundedCornerShape(10.dp))
                                    .background(if (picked) colors.userBubbleBg else colors.surfaceInset)
                                    .iosPressClickable {
                                        selectedRoot = r
                                        currentDir = ""
                                    }
                                    .padding(horizontal = 10.dp, vertical = 5.dp),
                            )
                        }
                    }
                }

                // Segmented Tabs
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .padding(vertical = 6.dp)
                        .clip(RoundedCornerShape(12.dp))
                        .background(colors.surfaceInset)
                        .padding(3.dp),
                ) {
                    WorkspaceTab.entries.forEach { tab ->
                        val picked = activeTab == tab
                        Box(
                            contentAlignment = Alignment.Center,
                            modifier = Modifier
                                .weight(1f)
                                .clip(RoundedCornerShape(9.dp))
                                .background(if (picked) colors.segmentedThumb else androidx.compose.ui.graphics.Color.Transparent)
                                .iosPressClickable { activeTab = tab }
                                .padding(vertical = 7.dp),
                        ) {
                            Text(
                                text = tab.label,
                                fontSize = 13.sp,
                                fontWeight = if (picked) FontWeight.SemiBold else FontWeight.Normal,
                                color = if (picked) colors.inkPrimary else colors.inkSecondary,
                            )
                        }
                    }
                }

                when (activeTab) {
                    WorkspaceTab.FILES -> {
                        if (currentDir.isNotEmpty() || canMutateFiles) {
                            Row(
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.SpaceBetween,
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .padding(vertical = 4.dp),
                            ) {
                                if (currentDir.isNotEmpty()) {
                                    Row(
                                        verticalAlignment = Alignment.CenterVertically,
                                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                                        modifier = Modifier
                                            .weight(1f)
                                            .iosPressClickable {
                                                currentDir = currentDir.substringBeforeLast('/', "")
                                            }
                                            .padding(vertical = 4.dp),
                                    ) {
                                        Icon(Icons.AutoMirrored.Outlined.ArrowBack, contentDescription = null, tint = colors.inkSecondary, modifier = Modifier.size(16.dp))
                                        Text(currentDir, fontFamily = MonoCodeFamily, fontSize = 12.sp, color = colors.inkSecondary, maxLines = 1, overflow = TextOverflow.Ellipsis)
                                    }
                                } else {
                                    Text(
                                        selectedRoot?.displayName.orEmpty(),
                                        fontFamily = MonoCodeFamily,
                                        fontSize = 12.sp,
                                        color = colors.inkTertiary,
                                        maxLines = 1,
                                        overflow = TextOverflow.Ellipsis,
                                        modifier = Modifier.weight(1f),
                                    )
                                }
                                if (canMutateFiles) {
                                    Row(
                                        verticalAlignment = Alignment.CenterVertically,
                                        horizontalArrangement = Arrangement.spacedBy(4.dp),
                                        modifier = Modifier
                                            .clip(RoundedCornerShape(8.dp))
                                            .background(colors.surfaceInset)
                                            .iosPressClickable {
                                                LeverHaptics.light(view)
                                                showCreateEntry = true
                                            }
                                            .padding(horizontal = 9.dp, vertical = 5.dp),
                                    ) {
                                        Icon(Icons.Outlined.Add, contentDescription = null, tint = colors.inkPrimary, modifier = Modifier.size(15.dp))
                                        Text(L("新建", "New"), fontSize = 12.sp, fontWeight = FontWeight.Medium, color = colors.inkPrimary)
                                    }
                                }
                            }
                        }
                        if (loadingEntries) {
                            Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
                                CircularProgressIndicator(modifier = Modifier.size(22.dp), strokeWidth = 2.dp, color = colors.inkSecondary)
                            }
                        } else {
                            LazyColumn(
                                verticalArrangement = Arrangement.spacedBy(6.dp),
                                contentPadding = PaddingValues(bottom = 28.dp),
                                modifier = Modifier.weight(1f),
                            ) {
                                items(entries, key = { it.path }) { entry ->
                                    var rowMenuExpanded by remember(entry.path) { mutableStateOf(false) }
                                    Row(
                                        modifier = Modifier
                                            .fillMaxWidth()
                                            .clip(RoundedCornerShape(11.dp))
                                            .background(colors.surface)
                                            .border(0.5.dp, colors.hairline, RoundedCornerShape(11.dp))
                                            .iosPressClickable {
                                                LeverHaptics.light(view)
                                                if (entry.directory) currentDir = entry.path
                                                else selectedRoot?.let { r ->
                                                    fileStack = listOf(
                                                        OpenedFileTarget(
                                                            root = r,
                                                            entry = entry,
                                                            preferHtmlPreview = WorkspaceFileKind.classify(entry.path) == WorkspaceFileKind.HTML,
                                                        ),
                                                    )
                                                }
                                            }
                                            .padding(horizontal = 12.dp, vertical = 10.dp),
                                        verticalAlignment = Alignment.CenterVertically,
                                        horizontalArrangement = Arrangement.spacedBy(10.dp),
                                    ) {
                                        Icon(
                                            imageVector = if (entry.directory) Icons.Outlined.Folder else Icons.Outlined.Description,
                                            contentDescription = null,
                                            tint = if (entry.isIgnored) colors.inkTertiary else colors.inkSecondary,
                                            modifier = Modifier.size(18.dp),
                                        )
                                        Text(
                                            text = entry.name,
                                            style = MaterialTheme.typography.bodyMedium,
                                            color = if (entry.isIgnored) colors.inkTertiary else colors.inkPrimary,
                                            maxLines = 1,
                                            overflow = TextOverflow.Ellipsis,
                                            modifier = Modifier.weight(1f),
                                        )
                                        if (!entry.directory) {
                                            Text(formatByteSize(entry.size), fontSize = 11.sp, color = colors.inkTertiary)
                                        } else {
                                            Icon(Icons.Outlined.ChevronRight, contentDescription = null, tint = colors.inkTertiary, modifier = Modifier.size(16.dp))
                                        }
                                        if (canMutateFiles) {
                                            Box {
                                                IconButton(
                                                    onClick = { rowMenuExpanded = true },
                                                    modifier = Modifier.size(28.dp),
                                                ) {
                                                    Icon(
                                                        Icons.Outlined.MoreVert,
                                                        contentDescription = L("更多操作", "More"),
                                                        tint = colors.inkTertiary,
                                                        modifier = Modifier.size(16.dp),
                                                    )
                                                }
                                                DropdownMenu(
                                                    expanded = rowMenuExpanded,
                                                    onDismissRequest = { rowMenuExpanded = false },
                                                    containerColor = colors.surface,
                                                ) {
                                                    DropdownMenuItem(
                                                        text = { Text(L("重命名", "Rename"), color = colors.inkPrimary) },
                                                        leadingIcon = { Icon(Icons.Outlined.Edit, contentDescription = null, tint = colors.inkSecondary, modifier = Modifier.size(16.dp)) },
                                                        onClick = {
                                                            rowMenuExpanded = false
                                                            renamingEntry = entry
                                                        },
                                                    )
                                                    DropdownMenuItem(
                                                        text = { Text(L("删除", "Delete"), color = colors.unreadRed) },
                                                        leadingIcon = { Icon(Icons.Outlined.DeleteOutline, contentDescription = null, tint = colors.unreadRed, modifier = Modifier.size(16.dp)) },
                                                        onClick = {
                                                            rowMenuExpanded = false
                                                            deletingEntry = entry
                                                        },
                                                    )
                                                }
                                            }
                                        }
                                    }
                                }
                            }
                        }
                    }

                    WorkspaceTab.CHANGES -> {
                        val tracked = gitDiff?.files.orEmpty()
                        val known = tracked.mapTo(HashSet()) { it.path }
                        val untracked = gitDiff?.untracked.orEmpty()
                            .filter { it !in known }
                            .map { WorkspaceDiffFile(path = it, status = "A") }
                        val files = tracked + untracked
                        if (files.isEmpty()) {
                            Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
                                Text(L("工作区干净，暂无未提交改动", "Working tree clean — no uncommitted changes"), color = colors.inkTertiary)
                            }
                        } else {
                            LazyColumn(
                                verticalArrangement = Arrangement.spacedBy(8.dp),
                                contentPadding = PaddingValues(bottom = 28.dp),
                                modifier = Modifier.weight(1f),
                            ) {
                                items(files, key = { it.path }) { file ->
                                    DiffFileRowCard(file = file) {
                                        val root = selectedRoot ?: return@DiffFileRowCard
                                        selectedDiffFile = file
                                        selectedDiffPatch = null
                                        scope.launch {
                                            runCatching {
                                                val p = WorkspaceAPI.agentPath(
                                                    device.id,
                                                    agentId,
                                                    "diff",
                                                    listOf("root" to root.id, "mode" to "working", "path" to file.path),
                                                    sessionId,
                                                )
                                                LeverBridge.request<WorkspaceDiffResult>("GET", p)
                                            }.onSuccess { selectedDiffPatch = it.patch }
                                                .onFailure { selectedDiffPatch = "" }
                                        }
                                    }
                                }
                            }
                        }
                    }

                    WorkspaceTab.COMMITS -> {
                        val activeCommit = selectedCommit
                        if (activeCommit != null) {
                            Row(
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(6.dp),
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .iosPressClickable {
                                        selectedCommit = null
                                        commitDiffFiles = emptyList()
                                    }
                                    .padding(vertical = 6.dp),
                            ) {
                                Icon(Icons.AutoMirrored.Outlined.ArrowBack, contentDescription = null, tint = colors.inkSecondary, modifier = Modifier.size(16.dp))
                                Text(
                                    "${activeCommit.shortHash}  ${activeCommit.subject}",
                                    style = MaterialTheme.typography.labelLarge,
                                    color = colors.inkPrimary,
                                    maxLines = 1,
                                    overflow = TextOverflow.Ellipsis,
                                )
                            }
                            if (commitDiffFiles.isEmpty()) {
                                Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
                                    Text(L("该提交暂无文本文件改动", "No text file changes in this commit"), color = colors.inkTertiary)
                                }
                            } else {
                                LazyColumn(
                                    verticalArrangement = Arrangement.spacedBy(8.dp),
                                    contentPadding = PaddingValues(bottom = 28.dp),
                                    modifier = Modifier.weight(1f),
                                ) {
                                    items(commitDiffFiles, key = { it.path }) { file ->
                                        DiffFileRowCard(file = file) {
                                            val root = selectedRoot ?: return@DiffFileRowCard
                                            selectedDiffFile = file
                                            selectedDiffPatch = null
                                            scope.launch {
                                                runCatching {
                                                    val p = WorkspaceAPI.agentPath(
                                                        device.id,
                                                        agentId,
                                                        "diff",
                                                        listOf(
                                                            "root" to root.id,
                                                            "mode" to "committed",
                                                            "head" to activeCommit.hash,
                                                            "path" to file.path,
                                                        ),
                                                        sessionId,
                                                    )
                                                    LeverBridge.request<WorkspaceDiffResult>("GET", p)
                                                }.onSuccess { selectedDiffPatch = it.patch }
                                                    .onFailure { selectedDiffPatch = "" }
                                            }
                                        }
                                    }
                                }
                            }
                        } else if (loadingCommits) {
                            Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
                                CircularProgressIndicator(modifier = Modifier.size(22.dp), strokeWidth = 2.dp, color = colors.inkSecondary)
                            }
                        } else if (commits.isEmpty()) {
                            Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
                                Text(L("暂无提交记录", "No commits yet"), color = colors.inkTertiary)
                            }
                        } else {
                            LazyColumn(
                                verticalArrangement = Arrangement.spacedBy(6.dp),
                                contentPadding = PaddingValues(bottom = 28.dp),
                                modifier = Modifier.weight(1f),
                            ) {
                                items(commits.take(30), key = { it.hash }) { commit ->
                                    Row(
                                        modifier = Modifier
                                            .fillMaxWidth()
                                            .clip(RoundedCornerShape(11.dp))
                                            .background(colors.surface)
                                            .border(0.5.dp, colors.hairline, RoundedCornerShape(11.dp))
                                            .iosPressClickable {
                                                val root = selectedRoot ?: return@iosPressClickable
                                                LeverHaptics.light(view)
                                                selectedCommit = commit
                                                commitDiffFiles = emptyList()
                                                scope.launch {
                                                    runCatching {
                                                        val p = WorkspaceAPI.agentPath(
                                                            device.id,
                                                            agentId,
                                                            "diff",
                                                            listOf("root" to root.id, "mode" to "committed", "head" to commit.hash),
                                                            sessionId,
                                                        )
                                                        LeverBridge.request<WorkspaceDiffResult>("GET", p)
                                                    }.onSuccess { commitDiffFiles = it.files.orEmpty() }
                                                }
                                            }
                                            .padding(horizontal = 12.dp, vertical = 10.dp),
                                        verticalAlignment = Alignment.CenterVertically,
                                        horizontalArrangement = Arrangement.spacedBy(10.dp),
                                    ) {
                                        Text(
                                            text = commit.shortHash,
                                            fontFamily = MonoCodeFamily,
                                            fontSize = 11.5.sp,
                                            color = colors.inkSecondary,
                                            modifier = Modifier
                                                .clip(RoundedCornerShape(6.dp))
                                                .background(colors.surfaceInset)
                                                .padding(horizontal = 6.dp, vertical = 2.dp),
                                        )
                                        Text(
                                            text = commit.subject.ifBlank { L("(无提交说明)", "(no commit message)") },
                                            style = MaterialTheme.typography.bodyMedium,
                                            color = colors.inkPrimary,
                                            maxLines = 2,
                                            overflow = TextOverflow.Ellipsis,
                                            modifier = Modifier.weight(1f),
                                        )
                                        Icon(Icons.Outlined.ChevronRight, contentDescription = null, tint = colors.inkTertiary, modifier = Modifier.size(16.dp))
                                    }
                                }
                            }
                        }
                    }

                    WorkspaceTab.SEARCH -> {
                        Row(
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(8.dp),
                            modifier = Modifier.fillMaxWidth().padding(vertical = 4.dp),
                        ) {
                            OutlinedTextField(
                                value = searchQuery,
                                onValueChange = { searchQuery = it },
                                placeholder = {
                                    Text(
                                        if (searchMode == WorkspaceSearchMode.PATH) {
                                            L("搜索文件名或路径…", "Search filename or path…")
                                        } else {
                                            L("在工作区搜索代码…", "Search code in workspace…")
                                        },
                                        color = colors.inkTertiary,
                                    )
                                },
                                singleLine = true,
                                shape = RoundedCornerShape(12.dp),
                                modifier = Modifier.weight(1f),
                            )
                            TextButton(
                                enabled = searchQuery.isNotBlank() && !searching,
                                onClick = { searchNonce++ },
                            ) {
                                Text(L("搜索", "Search"), color = colors.inkPrimary)
                            }
                        }

                        Row(
                            horizontalArrangement = Arrangement.spacedBy(6.dp),
                            modifier = Modifier.padding(bottom = 8.dp),
                        ) {
                            WorkspaceSearchMode.entries.forEach { mode ->
                                val selected = searchMode == mode
                                Text(
                                    text = mode.label,
                                    fontSize = 12.sp,
                                    fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Medium,
                                    color = if (selected) colors.inkPrimary else colors.inkSecondary,
                                    modifier = Modifier
                                        .clip(RoundedCornerShape(999.dp))
                                        .background(if (selected) colors.surfaceInset else Color.Transparent)
                                        .border(0.5.dp, if (selected) colors.hairline else Color.Transparent, RoundedCornerShape(999.dp))
                                        .iosPressClickable { searchMode = mode }
                                        .padding(horizontal = 12.dp, vertical = 5.dp),
                                )
                            }
                        }

                        when {
                            searchError != null -> {
                                Box(Modifier.weight(1f).fillMaxWidth(), contentAlignment = Alignment.Center) {
                                    Text(searchError!!, color = colors.inkSecondary, textAlign = TextAlign.Center)
                                }
                            }
                            searching && searchMatches.isEmpty() -> {
                                Box(Modifier.weight(1f).fillMaxWidth(), contentAlignment = Alignment.Center) {
                                    CircularProgressIndicator(modifier = Modifier.size(22.dp), strokeWidth = 2.dp, color = colors.inkSecondary)
                                }
                            }
                            searchQuery.isNotBlank() && searchMatches.isEmpty() -> {
                                Box(Modifier.weight(1f).fillMaxWidth(), contentAlignment = Alignment.Center) {
                                    Text(L("没有找到匹配内容", "No matches found"), color = colors.inkTertiary)
                                }
                            }
                            else -> {
                                LazyColumn(
                                    verticalArrangement = Arrangement.spacedBy(6.dp),
                                    contentPadding = PaddingValues(bottom = 28.dp),
                                    modifier = Modifier.weight(1f),
                                ) {
                                    items(searchMatches, key = { "${it.rootId}:${it.path}:${it.line}:${it.column}" }) { m ->
                                        Column(
                                            modifier = Modifier
                                                .fillMaxWidth()
                                                .clip(RoundedCornerShape(10.dp))
                                                .background(colors.surface)
                                                .border(0.5.dp, colors.hairline, RoundedCornerShape(10.dp))
                                                .iosPressClickable {
                                                    val targetRoot = roots.firstOrNull { it.id == m.rootId } ?: selectedRoot
                                                    targetRoot?.let { r ->
                                                        fileStack = listOf(
                                                            OpenedFileTarget(
                                                                root = r,
                                                                entry = WorkspaceFileEntry(
                                                                    name = m.path.substringAfterLast('/'),
                                                                    path = m.path,
                                                                ),
                                                                highlightLine = m.line.takeIf { it > 0 },
                                                            ),
                                                        )
                                                    }
                                                }
                                                .padding(10.dp),
                                        ) {
                                            Text(
                                                if (m.line > 0) "${m.path}:${m.line}" else m.path,
                                                fontFamily = MonoCodeFamily,
                                                fontSize = 11.5.sp,
                                                color = colors.inkSecondary,
                                            )
                                            if (m.text.isNotBlank()) {
                                                Text(m.text.trim(), fontFamily = MonoCodeFamily, fontSize = 12.sp, color = colors.inkPrimary, maxLines = 2)
                                            }
                                        }
                                    }
                                    if (searchTruncated) {
                                        item(key = "search-truncated") {
                                            Text(
                                                L("结果已达到上限，请缩小搜索范围。", "Results are limited. Narrow your search to see more."),
                                                fontSize = 12.sp,
                                                color = colors.inkTertiary,
                                                textAlign = TextAlign.Center,
                                                modifier = Modifier.fillMaxWidth().padding(vertical = 8.dp),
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

    val activeRoot = selectedRoot
    if (showCreateEntry && activeRoot != null) {
        CreateWorkspaceEntryDialog(
            currentDir = currentDir,
            busy = fileOpBusy,
            onDismiss = { showCreateEntry = false },
            onCreate = { name, isDir ->
                fileOpBusy = true
                scope.launch {
                    WorkspaceFileOpsApi.createEntry(device.id, agentId, activeRoot, currentDir, name, isDir, sessionId)
                        .onSuccess { created ->
                            showCreateEntry = false
                            dirReloadToken++
                            store.showBanner(if (isDir) L("已创建文件夹", "Folder created") else L("已创建文件", "File created"))
                            if (!isDir) {
                                fileStack = listOf(OpenedFileTarget(root = activeRoot, entry = created))
                            }
                        }
                        .onFailure { err ->
                            store.showBanner(err.message ?: L("创建失败", "Creation failed"))
                        }
                    fileOpBusy = false
                }
            },
        )
    }

    renamingEntry?.let { entry ->
        if (activeRoot != null) {
            RenameWorkspaceEntryDialog(
                entry = entry,
                busy = fileOpBusy,
                onDismiss = { renamingEntry = null },
                onRename = { newName ->
                    fileOpBusy = true
                    scope.launch {
                        WorkspaceFileOpsApi.renameEntry(device.id, agentId, activeRoot, entry, newName, sessionId)
                            .onSuccess {
                                renamingEntry = null
                                dirReloadToken++
                                store.showBanner(L("已重命名", "Renamed"))
                            }
                            .onFailure { err ->
                                store.showBanner(err.message ?: L("重命名失败", "Rename failed"))
                            }
                        fileOpBusy = false
                    }
                },
            )
        }
    }

    deletingEntry?.let { entry ->
        if (activeRoot != null) {
            DeleteWorkspaceEntryDialog(
                entry = entry,
                busy = fileOpBusy,
                onDismiss = { deletingEntry = null },
                onConfirm = {
                    fileOpBusy = true
                    scope.launch {
                        WorkspaceFileOpsApi.deleteEntry(device.id, agentId, activeRoot, entry, sessionId)
                            .onSuccess {
                                deletingEntry = null
                                dirReloadToken++
                                store.showBanner(L("已删除", "Deleted"))
                            }
                            .onFailure { err ->
                                store.showBanner(err.message ?: L("删除失败", "Delete failed"))
                            }
                        fileOpBusy = false
                    }
                },
            )
        }
    }
}

@Composable
private fun WorkspaceFileReaderPane(
    device: DeviceInfo,
    agentId: String,
    root: WorkspaceRoot,
    entry: WorkspaceFileEntry,
    roots: List<WorkspaceRoot>,
    primaryRootId: String?,
    sessionId: String? = null,
    highlightLine: Int? = null,
    initialHtmlPreview: Boolean = false,
    liveVersion: Int = 0,
    store: LeverStore,
    onBack: () -> Unit,
    onOpenLinkedUrl: (String) -> Unit,
    onOpenDirectory: (String) -> Unit,
) {
    val colors = LeverTheme.colors
    val clipboard = LocalClipboardManager.current
    val view = LocalView.current
    val scope = rememberCoroutineScope()
    val isHost = root.isHost
    val isReadOnly = isHost || device.node?.readOnlyFs == true

    var kind by remember(entry.path, root.id) { mutableStateOf(WorkspaceFileKind.classify(entry.path)) }
    var fileContent by remember(entry.path, root.id) { mutableStateOf<WorkspaceFileContent?>(null) }
    var previewMode by remember(entry.path, root.id, highlightLine, initialHtmlPreview) {
        val initialKind = WorkspaceFileKind.classify(entry.path)
        mutableStateOf(
            when (initialKind) {
                WorkspaceFileKind.MARKDOWN, WorkspaceFileKind.SVG -> highlightLine == null
                WorkspaceFileKind.HTML -> highlightLine == null && initialHtmlPreview
                else -> false
            },
        )
    }
    var editing by remember(entry.path, root.id) { mutableStateOf(false) }
    var editBuffer by remember(entry.path, root.id) { mutableStateOf("") }
    var saving by remember { mutableStateOf(false) }
    var error by remember(entry.path, root.id) { mutableStateOf<String?>(null) }
    var reloadToken by remember { mutableIntStateOf(0) }

    LaunchedEffect(liveVersion) {
        if (liveVersion == 0 || isHost) return@LaunchedEffect
        if (kind == WorkspaceFileKind.IMAGE || kind == WorkspaceFileKind.EXTERNAL) return@LaunchedEffect
        if (editing || saving) {
            if (editBuffer != fileContent?.content.orEmpty()) {
                store.showBanner(L("文件已在磁盘更新，请重新加载后再保存", "File changed on disk — reload before saving"))
            }
            return@LaunchedEffect
        }
        val reqPath = WorkspaceAPI.agentPath(device.id, agentId, "file", listOf("root" to root.id, "path" to entry.path), sessionId)
        runCatching { LeverBridge.request<WorkspaceFileContent>("GET", reqPath) }.onSuccess { fc ->
            if (fileContent?.version != fc.version || fileContent?.content != fc.content) {
                fileContent = fc
                editBuffer = fc.content
            }
        }
    }

    LaunchedEffect(entry.path, root.id, reloadToken) {
        if (kind == WorkspaceFileKind.IMAGE || kind == WorkspaceFileKind.EXTERNAL) return@LaunchedEffect
        error = null
        fileContent = null
        try {
            val reqPath = if (isHost) {
                WorkspaceAPI.hostFilePath(device.id, entry.path)
            } else {
                WorkspaceAPI.agentPath(device.id, agentId, "file", listOf("root" to root.id, "path" to entry.path), sessionId)
            }
            val fc = LeverBridge.request<WorkspaceFileContent>("GET", reqPath)
            fileContent = fc
            editBuffer = fc.content
        } catch (err: LeverCoreException.Http) {
            if (err.status == 400) {
                val dirPath = if (isHost) {
                    WorkspaceAPI.hostFilesPath(device.id, entry.path)
                } else {
                    WorkspaceAPI.agentPath(device.id, agentId, "files", listOf("root" to root.id, "path" to entry.path), sessionId)
                }
                val isDir = runCatching {
                    LeverBridge.request<List<WorkspaceFileEntry>>("GET", dirPath)
                }.isSuccess
                if (isDir) {
                    onOpenDirectory(entry.path)
                    return@LaunchedEffect
                }
                kind = WorkspaceFileKind.EXTERNAL
            } else if (isHost && err.status == 404) {
                error = L("文件不存在，或属于受保护路径暂不支持远程读取", "File does not exist or is a protected path unavailable remotely")
            } else {
                error = err.message ?: L("读取文件失败", "Failed to read file")
            }
        } catch (err: Throwable) {
            error = err.message ?: L("读取文件失败", "Failed to read file")
        }
    }

    val canTogglePreview = fileContent != null && !editing &&
        (kind == WorkspaceFileKind.MARKDOWN || kind == WorkspaceFileKind.HTML || kind == WorkspaceFileKind.SVG)
    val canEdit = !isReadOnly && fileContent != null && fileContent?.truncated != true &&
        (kind == WorkspaceFileKind.TEXT || kind == WorkspaceFileKind.MARKDOWN || kind == WorkspaceFileKind.HTML || kind == WorkspaceFileKind.SVG)

    Row(
        modifier = Modifier.fillMaxWidth(),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.SpaceBetween,
    ) {
        Row(verticalAlignment = Alignment.CenterVertically, modifier = Modifier.weight(1f)) {
            IconButton(
                onClick = {
                    if (editing) {
                        editing = false
                        editBuffer = fileContent?.content.orEmpty()
                    } else {
                        onBack()
                    }
                },
                modifier = Modifier.size(34.dp),
            ) {
                Icon(Icons.AutoMirrored.Outlined.ArrowBack, contentDescription = L("返回", "Back"), tint = colors.inkPrimary)
            }
            Text(
                text = entry.name,
                style = MaterialTheme.typography.titleSmall,
                color = colors.inkPrimary,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            if (isHost) {
                Spacer(Modifier.width(6.dp))
                Text(
                    text = L("只读", "Read-Only"),
                    fontSize = 10.5.sp,
                    color = colors.inkTertiary,
                    modifier = Modifier
                        .clip(RoundedCornerShape(5.dp))
                        .background(colors.surfaceInset)
                        .padding(horizontal = 5.dp, vertical = 1.dp),
                )
            }
        }
        Row(verticalAlignment = Alignment.CenterVertically) {
            if (canTogglePreview) {
                TextButton(onClick = { previewMode = !previewMode }) {
                    Text(if (previewMode) L("源码", "Source") else L("预览", "Preview"), color = colors.inkSecondary, fontSize = 12.5.sp)
                }
            }
            if (!editing) {
                IconButton(
                    onClick = {
                        clipboard.setText(AnnotatedString(entry.path))
                        LeverHaptics.light(view)
                        store.showBanner(if (isHost) L("已复制文件路径", "File path copied") else L("已复制相对路径", "Relative path copied"))
                    },
                    modifier = Modifier.size(34.dp),
                ) {
                    Icon(Icons.Outlined.ContentCopy, contentDescription = L("复制路径", "Copy path"), tint = colors.inkSecondary, modifier = Modifier.size(16.dp))
                }
            }
            if (editing) {
                TextButton(
                    enabled = !saving,
                    onClick = {
                        val fc = fileContent ?: return@TextButton
                        saving = true
                        scope.launch {
                            runCatching {
                                val p = WorkspaceAPI.agentPath(device.id, agentId, "file", listOf("root" to root.id, "path" to entry.path), sessionId)
                                LeverBridge.requestVoidTyped("PUT", p, WorkspaceFileWriteRequest(editBuffer, fc.version, root.path))
                            }.onSuccess {
                                fileContent = fc.copy(content = editBuffer)
                                editing = false
                                store.showBanner(L("文件已保存", "File saved"))
                            }.onFailure { store.showBanner(it.message ?: L("保存失败", "Failed to save")) }
                            saving = false
                        }
                    },
                ) { Text(L("保存", "Save"), color = colors.inkPrimary, fontWeight = FontWeight.SemiBold) }
            } else if (canEdit) {
                TextButton(onClick = { editing = true }) { Text(L("编辑", "Edit"), color = colors.inkPrimary) }
            }
        }
    }

    Spacer(Modifier.height(6.dp))

    when {
        kind == WorkspaceFileKind.IMAGE -> {
            val rawPath = if (isHost) {
                WorkspaceAPI.rawHostFileBinaryPath(device.id, entry.path)
            } else {
                WorkspaceAPI.rawFileBinaryPath(device.id, agentId, root.id, entry.path, sessionId)
            }
            val media = remember(rawPath) { LeverMedia.rawPath(rawPath) }
            Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
                if (media != null) {
                    AsyncImage(
                        model = media,
                        imageLoader = store.imagePipeline.imageLoader,
                        contentDescription = entry.name,
                        contentScale = ContentScale.Fit,
                        modifier = Modifier.fillMaxSize(),
                    )
                }
            }
        }
        kind == WorkspaceFileKind.EXTERNAL -> {
            Column(
                modifier = Modifier.fillMaxSize().padding(horizontal = 24.dp),
                verticalArrangement = Arrangement.Center,
                horizontalAlignment = Alignment.CenterHorizontally,
            ) {
                Icon(Icons.Outlined.Description, contentDescription = null, tint = colors.inkTertiary, modifier = Modifier.size(28.dp))
                Spacer(Modifier.height(10.dp))
                Text(L("该文件为二进制或非文本格式，暂不支持直接预览", "Binary or non-text file cannot be previewed directly"), color = colors.inkSecondary, fontSize = 13.5.sp, textAlign = TextAlign.Center)
                Spacer(Modifier.height(14.dp))
                OutlinedButton(
                    onClick = {
                        clipboard.setText(AnnotatedString(entry.path))
                        LeverHaptics.light(view)
                        store.showBanner(if (isHost) L("已复制文件路径", "File path copied") else L("已复制相对路径", "Relative path copied"))
                    },
                ) { Text(L("复制路径", "Copy Path")) }
            }
        }
        error != null -> {
            Column(
                modifier = Modifier.fillMaxSize().padding(horizontal = 24.dp),
                verticalArrangement = Arrangement.Center,
                horizontalAlignment = Alignment.CenterHorizontally,
            ) {
                Icon(Icons.Outlined.ErrorOutline, contentDescription = null, tint = colors.inkTertiary, modifier = Modifier.size(28.dp))
                Spacer(Modifier.height(10.dp))
                Text(error!!, color = colors.inkSecondary, fontSize = 13.5.sp, textAlign = TextAlign.Center)
                Spacer(Modifier.height(14.dp))
                Row(horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                    Button(onClick = { reloadToken++ }) { Text(L("重试", "Retry")) }
                    OutlinedButton(
                        onClick = {
                            clipboard.setText(AnnotatedString(entry.path))
                            LeverHaptics.light(view)
                            store.showBanner(if (isHost) L("已复制文件路径", "File path copied") else L("已复制相对路径", "Relative path copied"))
                        },
                    ) { Text(L("复制路径", "Copy Path")) }
                }
            }
        }
        fileContent == null -> Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
            CircularProgressIndicator(modifier = Modifier.size(22.dp), strokeWidth = 2.dp, color = colors.inkSecondary)
        }
        editing -> {
            OutlinedTextField(
                value = editBuffer,
                onValueChange = { editBuffer = it },
                textStyle = MaterialTheme.typography.bodySmall.copy(fontFamily = MonoCodeFamily, color = colors.inkPrimary),
                modifier = Modifier.fillMaxSize().padding(bottom = 16.dp),
                shape = RoundedCornerShape(12.dp),
            )
        }
        else -> {
            val loaded = fileContent!!
            Column(modifier = Modifier.fillMaxSize()) {
                if (loaded.truncated) {
                    Row(
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                        modifier = Modifier
                            .fillMaxWidth()
                            .padding(bottom = 6.dp)
                            .clip(RoundedCornerShape(8.dp))
                            .background(colors.surfaceElevated)
                            .padding(horizontal = 10.dp, vertical = 6.dp),
                    ) {
                        Icon(Icons.Outlined.Info, contentDescription = null, tint = colors.inkSecondary, modifier = Modifier.size(14.dp))
                        Text(L("文件较大，当前仅显示前段内容（只读）", "Large file — showing beginning only (read-only)"), fontSize = 12.sp, color = colors.inkSecondary)
                    }
                }
                when {
                    kind == WorkspaceFileKind.MARKDOWN && previewMode -> {
                        val docMedia = remember(device, agentId, roots, primaryRootId, root, entry.path) {
                            ChatMediaContext(
                                device = device,
                                agentId = agentId,
                                roots = roots,
                                primaryRootId = primaryRootId,
                                docRoot = root,
                                docPath = entry.path,
                            )
                        }
                        CompositionLocalProvider(
                            LocalChatLinkHandler provides onOpenLinkedUrl,
                            LocalChatMediaContext provides docMedia,
                        ) {
                            Column(
                                modifier = Modifier
                                    .fillMaxSize()
                                    .verticalScroll(rememberScrollState())
                                    .padding(bottom = 24.dp),
                            ) {
                                MarkdownContentView(
                                    text = loaded.content,
                                    deviceId = device.id,
                                    imageLoader = store.imagePipeline.imageLoader,
                                )
                            }
                        }
                    }
                    (kind == WorkspaceFileKind.HTML || kind == WorkspaceFileKind.SVG) && previewMode -> {
                        InlineHtmlArtifactPreview(
                            htmlSource = loaded.content,
                            isDark = colors.isDark,
                            filePath = entry.path,
                            assetBinaryPath = { assetRel ->
                                if (!isAllowedPreviewAssetPath(assetRel)) {
                                    null
                                } else if (isHost) {
                                    WorkspaceAPI.rawHostFileBinaryPath(device.id, assetRel)
                                } else {
                                    WorkspaceAPI.rawFileBinaryPath(device.id, agentId, root.id, assetRel, sessionId)
                                }
                            },
                            modifier = Modifier
                                .fillMaxSize()
                                .padding(bottom = 16.dp)
                                .clip(RoundedCornerShape(12.dp))
                                .border(0.5.dp, colors.hairline, RoundedCornerShape(12.dp)),
                        )
                    }
                    highlightLine != null -> {
                        val lines = remember(loaded.content) {
                            loaded.content.replace("\r\n", "\n").split('\n')
                        }
                        val listState = rememberLazyListState()
                        LaunchedEffect(highlightLine, lines.size) {
                            if (highlightLine in 1..lines.size) {
                                listState.scrollToItem((highlightLine - 4).coerceAtLeast(0))
                            }
                        }
                        val gutterWidth = (maxOf(2, lines.size.toString().length) * 8 + 14).dp
                        LazyColumn(
                            state = listState,
                            contentPadding = PaddingValues(vertical = 8.dp),
                            modifier = Modifier
                                .fillMaxSize()
                                .padding(bottom = 16.dp)
                                .clip(RoundedCornerShape(12.dp))
                                .background(colors.surface)
                                .border(0.5.dp, colors.hairline, RoundedCornerShape(12.dp)),
                        ) {
                            itemsIndexed(lines) { idx, line ->
                                val number = idx + 1
                                val isHit = number == highlightLine
                                Row(
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .background(if (isHit) colors.approvalAmberSoft else Color.Transparent)
                                        .padding(vertical = 1.5.dp, horizontal = 8.dp),
                                    verticalAlignment = Alignment.Top,
                                ) {
                                    Text(
                                        text = "$number",
                                        fontFamily = MonoCodeFamily,
                                        fontSize = 11.sp,
                                        color = if (isHit) colors.inkPrimary else colors.inkTertiary,
                                        textAlign = TextAlign.End,
                                        modifier = Modifier.width(gutterWidth).padding(end = 10.dp),
                                    )
                                    Text(
                                        text = if (line.isEmpty()) " " else line,
                                        fontFamily = MonoCodeFamily,
                                        fontSize = 12.sp,
                                        lineHeight = 17.5.sp,
                                        color = colors.inkPrimary,
                                        modifier = Modifier.weight(1f),
                                    )
                                }
                            }
                        }
                    }
                    else -> {
                        Box(
                            modifier = Modifier
                                .fillMaxSize()
                                .padding(bottom = 16.dp)
                                .clip(RoundedCornerShape(12.dp))
                                .background(colors.surface)
                                .border(0.5.dp, colors.hairline, RoundedCornerShape(12.dp))
                                .verticalScroll(rememberScrollState())
                                .horizontalScroll(rememberScrollState())
                                .padding(12.dp),
                        ) {
                            Text(
                                text = loaded.content,
                                fontFamily = MonoCodeFamily,
                                fontSize = 12.sp,
                                lineHeight = 17.5.sp,
                                color = colors.inkPrimary,
                            )
                        }
                    }
                }
            }
        }
    }
}
