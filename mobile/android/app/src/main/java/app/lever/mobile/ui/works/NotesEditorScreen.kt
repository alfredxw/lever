package app.lever.mobile.ui.works

import android.annotation.SuppressLint
import android.net.Uri
import android.util.Base64
import android.webkit.JavascriptInterface
import android.webkit.ValueCallback
import android.webkit.WebChromeClient
import android.webkit.WebResourceRequest
import android.webkit.WebResourceResponse
import android.webkit.WebSettings
import android.webkit.WebView
import android.webkit.WebViewClient
import androidx.activity.compose.BackHandler
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.outlined.ArrowBack
import androidx.compose.material.icons.automirrored.outlined.Redo
import androidx.compose.material.icons.automirrored.outlined.Undo
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.viewinterop.AndroidView
import androidx.webkit.WebViewAssetLoader
import app.lever.mobile.core.LeverBridge
import app.lever.mobile.i18n.AppLocale
import app.lever.mobile.i18n.L
import app.lever.mobile.model.LeverJson
import app.lever.mobile.model.TaskNote
import app.lever.mobile.store.LeverStore
import app.lever.mobile.store.WorksStore
import app.lever.mobile.theme.LeverTheme
import app.lever.mobile.theme.iosPressClickable
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import java.io.ByteArrayInputStream
import kotlinx.serialization.encodeToString
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.buildJsonArray
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.intOrNull
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import kotlinx.serialization.json.put

/**
 * Unified WYSIWYG Markdown Notes Editor mirroring Desktop and iOS:
 * - Loads the offline TipTap Markdown bundle (`assets/NoteEditor/mobile-note.html`)
 *   via WebViewAssetLoader + `@JavascriptInterface("leverNoteAndroid")`.
 * - Exchanges pure Markdown strings with the Host (standard `.md` single-track format)
 *   and relies on Host line-level three-way merge (`diff3`).
 * - Handles 409 conflicts with Save Copy / Overwrite / Discard resolution dialog.
 */
@SuppressLint("SetJavaScriptEnabled")
@Composable
fun NotesEditorScreen(
    deviceId: String,
    noteId: String,
    store: LeverStore,
    worksStore: WorksStore,
    onClose: () -> Unit,
) {
    val colors = LeverTheme.colors
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    val worksState by worksStore.state.collectAsState()
    val storeState by store.state.collectAsState()

    var note by remember { mutableStateOf<TaskNote?>(null) }
    var loading by remember { mutableStateOf(true) }
    var saving by remember { mutableStateOf(false) }

    var webViewRef by remember { mutableStateOf<WebView?>(null) }
    var webReady by remember { mutableStateOf(false) }
    var latestTitle by remember { mutableStateOf("") }
    var latestProject by remember { mutableStateOf<String?>(null) }
    var latestMarkdown by remember { mutableStateOf("") }
    var pendingAssets by remember { mutableStateOf<List<String>>(emptyList()) }
    var autosaveJob by remember { mutableStateOf<Job?>(null) }
    var pendingFileChooser by remember { mutableStateOf<ValueCallback<Array<Uri>>?>(null) }

    val multiFileLauncher = rememberLauncherForActivityResult(
        ActivityResultContracts.OpenMultipleDocuments(),
    ) { uris ->
        val cb = pendingFileChooser
        pendingFileChooser = null
        cb?.onReceiveValue(if (uris.isNotEmpty()) uris.toTypedArray() else null)
    }
    val singleFileLauncher = rememberLauncherForActivityResult(
        ActivityResultContracts.OpenDocument(),
    ) { uri ->
        val cb = pendingFileChooser
        pendingFileChooser = null
        cb?.onReceiveValue(if (uri != null) arrayOf(uri) else null)
    }

    DisposableEffect(Unit) {
        onDispose {
            pendingFileChooser?.onReceiveValue(null)
            pendingFileChooser = null
        }
    }

    val localeTag = AppLocale.effectiveLanguageTag
    val agentsPayload = remember(storeState.feedRows, deviceId) {
        buildJsonArray {
            storeState.feedRows.filter { it.device.id == deviceId }.forEach { row ->
                add(
                    buildJsonObject {
                        put("id", row.agentId)
                        put("name", row.name)
                    },
                )
            }
        }
    }

    fun buildLoadJson(target: TaskNote, isDark: Boolean, force: Boolean = false): String {
        val payload = buildJsonObject {
            put("id", target.id)
            put("version", target.version)
            put("title", target.title)
            put("project", target.project.orEmpty())
            put("markdown", target.markdown)
            put("baseMarkdown", target.markdown)
            put("baseTitle", target.title)
            put("baseProject", target.project.orEmpty())
            put("agents", agentsPayload)
            put("editable", true)
            put("dark", isDark)
            put("locale", AppLocale.effectiveLanguageTag)
            put("force", force)
        }
        return LeverJson.encodeToString(payload)
    }

    fun persistCurrent(
        forceOverwrite: Boolean = false,
        editGen: Int = 0,
        sessionId: String = "",
        showToast: Boolean = false,
    ) {
        val base = note ?: return
        val submitTitle = latestTitle.trim().ifEmpty { L("未命名笔记", "Untitled Note") }
        val submitProject = latestProject
        val submitMarkdown = latestMarkdown
        val submitAssets = pendingAssets
        autosaveJob?.cancel()
        scope.launch {
            saving = true
            val res = worksStore.saveNote(
                deviceId = deviceId,
                baseNote = base,
                title = submitTitle,
                project = submitProject,
                markdown = submitMarkdown,
                assets = submitAssets,
                forceOverwrite = forceOverwrite,
            )
            saving = false
            res.onSuccess { updated ->
                note = updated
                pendingAssets = emptyList()
                val ack = LeverJson.encodeToString(
                    buildJsonObject {
                        put("version", updated.version)
                        put("clientEditGen", editGen)
                        put("clientSessionId", sessionId)
                        put("merged", updated.merged == true)
                        put("savedMarkdown", updated.markdown)
                        put("sentMarkdown", submitMarkdown)
                        put("title", updated.title)
                        updated.project?.let { put("project", it) }
                        put("sentTitle", submitTitle)
                        submitProject?.let { put("sentProject", it) }
                    },
                )
                webViewRef?.post {
                    webViewRef?.evaluateJavascript("window.leverNote && window.leverNote.ackSave($ack);", null)
                }
                if (showToast) {
                    store.showBanner(L("笔记已保存", "Note saved"))
                }
            }
        }
    }

    fun scheduleAutosave(editGen: Int, sessionId: String, immediate: Boolean) {
        autosaveJob?.cancel()
        if (immediate) {
            persistCurrent(editGen = editGen, sessionId = sessionId)
            return
        }
        autosaveJob = scope.launch {
            delay(1_200)
            persistCurrent(editGen = editGen, sessionId = sessionId)
        }
    }

    BackHandler {
        webViewRef?.evaluateJavascript("window.leverNote && window.leverNote.flush();", null)
        onClose()
    }

    LaunchedEffect(deviceId, noteId) {
        loading = true
        val loaded = worksStore.loadNote(deviceId, noteId)
        note = loaded
        if (loaded != null) {
            latestTitle = loaded.title
            latestProject = loaded.project
            latestMarkdown = loaded.markdown
        }
        loading = false
    }

    LaunchedEffect(localeTag, webReady) {
        if (!webReady) return@LaunchedEffect
        val meta = LeverJson.encodeToString(
            buildJsonObject {
                put("locale", localeTag)
            },
        )
        webViewRef?.evaluateJavascript("window.leverNote && window.leverNote.sync && window.leverNote.sync($meta);", null)
    }

    DisposableEffect(Unit) {
        onDispose {
            autosaveJob?.cancel()
        }
    }

    fun sendTipTapCommand(cmdJson: String) {
        webViewRef?.evaluateJavascript("window.leverNote && window.leverNote.command($cmdJson);", null)
    }

    Column(
        modifier = Modifier
            .fillMaxSize()
            .background(colors.canvas)
            .statusBarsPadding()
            .navigationBarsPadding()
            .imePadding(),
    ) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 10.dp, vertical = 8.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Row(verticalAlignment = Alignment.CenterVertically, modifier = Modifier.weight(1f)) {
                IconButton(
                    onClick = {
                        webViewRef?.evaluateJavascript("window.leverNote && window.leverNote.flush();", null)
                        onClose()
                    },
                ) {
                    Icon(Icons.AutoMirrored.Outlined.ArrowBack, contentDescription = L("返回", "Back"), tint = colors.inkPrimary)
                }
                Text(
                    text = latestTitle.ifBlank { note?.title?.ifBlank { L("未命名笔记", "Untitled Note") } ?: L("加载笔记…", "Loading note…") },
                    style = MaterialTheme.typography.titleMedium,
                    color = colors.inkPrimary,
                    maxLines = 1,
                )
            }
            if (note != null) {
                TextButton(
                    enabled = !saving,
                    onClick = {
                        webViewRef?.evaluateJavascript("window.leverNote && window.leverNote.flush();", null)
                        persistCurrent(showToast = true)
                    },
                ) {
                    Text(if (saving) L("同步中…", "Syncing…") else L("保存", "Save"), color = colors.inkPrimary, fontWeight = FontWeight.SemiBold)
                }
            }
        }

        if (loading) {
            Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
                CircularProgressIndicator(modifier = Modifier.size(22.dp), strokeWidth = 2.dp, color = colors.inkSecondary)
            }
            return@Column
        }

        val currentNote = note
        if (currentNote == null) {
            Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
                Text(L("无法加载该笔记（设备可能离线且本地无缓存）", "Unable to load note (device may be offline with no local cache)"), color = colors.inkTertiary)
            }
            return@Column
        }

        val assetLoader = remember(context) {
            WebViewAssetLoader.Builder()
                .addPathHandler("/assets/", WebViewAssetLoader.AssetsPathHandler(context))
                .build()
        }
        val isDark = colors.isDark

        AndroidView(
            modifier = Modifier.weight(1f).fillMaxWidth(),
            factory = { ctx ->
                WebView(ctx).apply {
                    webViewRef = this
                    settings.javaScriptEnabled = true
                    settings.domStorageEnabled = true
                    settings.allowFileAccess = false
                    settings.allowContentAccess = false
                    settings.cacheMode = WebSettings.LOAD_NO_CACHE
                    setBackgroundColor(if (isDark) 0xFF0C0C0E.toInt() else 0xFFF5F5F7.toInt())

                    addJavascriptInterface(
                        object {
                            @JavascriptInterface
                            fun postMessage(rawJson: String) {
                                val msg = runCatching { LeverJson.parseToJsonElement(rawJson).jsonObject }.getOrNull() ?: return
                                val type = msg["type"]?.jsonPrimitive?.contentOrNull ?: return
                                when (type) {
                                    "loaded" -> {
                                        val target = note ?: currentNote
                                        val json = buildLoadJson(target, isDark)
                                        post {
                                            webReady = true
                                            evaluateJavascript("window.leverNote && window.leverNote.load($json);", null)
                                        }
                                    }
                                    "change" -> {
                                        val md = msg["markdown"]?.jsonPrimitive?.contentOrNull ?: return
                                        val editGen = msg["editGen"]?.jsonPrimitive?.intOrNull ?: 0
                                        val sessionId = msg["sessionId"]?.jsonPrimitive?.contentOrNull.orEmpty()
                                        val immediate = msg["immediate"]?.jsonPrimitive?.booleanOrNull == true
                                        post {
                                            latestMarkdown = md
                                            scheduleAutosave(editGen, sessionId, immediate)
                                        }
                                    }
                                    "metaChange" -> {
                                        val nextTitle = msg["title"]?.jsonPrimitive?.contentOrNull
                                        val nextProject = msg["project"]?.jsonPrimitive?.contentOrNull
                                        val editGen = msg["editGen"]?.jsonPrimitive?.intOrNull ?: 0
                                        val sessionId = msg["sessionId"]?.jsonPrimitive?.contentOrNull.orEmpty()
                                        val immediate = msg["immediate"]?.jsonPrimitive?.booleanOrNull == true
                                        post {
                                            if (nextTitle != null) latestTitle = nextTitle
                                            if (nextProject != null) latestProject = nextProject
                                            scheduleAutosave(editGen, sessionId, immediate)
                                        }
                                    }
                                    "rebased" -> {
                                        val md = msg["markdown"]?.jsonPrimitive?.contentOrNull ?: return
                                        val nextTitle = msg["title"]?.jsonPrimitive?.contentOrNull
                                        val nextProject = msg["project"]?.jsonPrimitive?.contentOrNull
                                        val editGen = msg["editGen"]?.jsonPrimitive?.intOrNull ?: 0
                                        val sessionId = msg["sessionId"]?.jsonPrimitive?.contentOrNull.orEmpty()
                                        post {
                                            if (nextTitle != null) latestTitle = nextTitle
                                            if (nextProject != null) latestProject = nextProject
                                            latestMarkdown = md
                                            scheduleAutosave(editGen, sessionId, false)
                                        }
                                    }
                                    "storeAsset" -> {
                                        val reqId = msg["requestId"]?.jsonPrimitive?.contentOrNull ?: return
                                        val b64 = msg["data"]?.jsonPrimitive?.contentOrNull ?: return
                                        val name = msg["name"]?.jsonPrimitive?.contentOrNull ?: "asset"
                                        val mime = msg["mimeType"]?.jsonPrimitive?.contentOrNull.orEmpty()
                                        val bytes = runCatching { Base64.decode(b64, Base64.DEFAULT) }.getOrNull() ?: return
                                        val hash = worksStore.storeLocalNoteAsset(bytes)
                                        val assetJson = LeverJson.encodeToString(
                                            buildJsonObject {
                                                put("path", ".assets/$hash")
                                                put("name", name)
                                                put("image", mime.startsWith("image/"))
                                            },
                                        )
                                        post {
                                            if (!pendingAssets.contains(hash)) {
                                                pendingAssets = pendingAssets + hash
                                            }
                                            evaluateJavascript(
                                                "window.leverNote && window.leverNote.resolveAsset(${LeverJson.encodeToString(reqId)}, $assetJson);",
                                                null,
                                            )
                                        }
                                    }
                                    "openConversation" -> {
                                        val sid = msg["sessionId"]?.jsonPrimitive?.contentOrNull.orEmpty()
                                        val cid = msg["chatId"]?.jsonPrimitive?.contentOrNull
                                        val kind = msg["kind"]?.jsonPrimitive?.contentOrNull ?: "topic"
                                        if (sid.isNotEmpty()) {
                                            post {
                                                val opened = store.openNoteConversation(deviceId, sid, cid, kind)
                                                if (opened) {
                                                    onClose()
                                                } else {
                                                    store.showBanner(L("该会话未同步或已不可访问", "Conversation unavailable or not synced yet"))
                                                }
                                            }
                                        }
                                    }
                                }
                            }
                        },
                        "leverNoteAndroid",
                    )

                    webViewClient = object : WebViewClient() {
                        override fun shouldInterceptRequest(view: WebView, request: WebResourceRequest): WebResourceResponse? {
                            val url = request.url
                            val path = url.path.orEmpty()
                            if (url.host == "appassets.androidplatform.net" && path.startsWith("/api/tasks/note-assets/")) {
                                val hash = path.removePrefix("/api/tasks/note-assets/").substringBefore("/")
                                val preferredName = url.getQueryParameter("name").orEmpty()
                                val cached = worksStore.readCachedNoteAsset(hash)
                                if (cached != null) {
                                    val mime = sniffNoteAssetMime(cached, null, preferredName)
                                    return WebResourceResponse(
                                        mime,
                                        null,
                                        200,
                                        "OK",
                                        mapOf("Cache-Control" to "private, max-age=31536000, immutable"),
                                        ByteArrayInputStream(cached),
                                    )
                                }
                                if (deviceId.isNotBlank() && hash.matches(NOTE_ASSET_HASH_PATTERN)) {
                                    val fetched = runCatching {
                                        runBlocking {
                                            LeverBridge.fetchBinary("/api/nodes/${LeverStore.enc(deviceId)}/tasks/note-assets/$hash")
                                        }
                                    }.getOrNull()
                                    if (fetched != null && fetched.data.isNotEmpty()) {
                                        worksStore.cacheNoteAssetBytes(hash, fetched.data)
                                        val mime = sniffNoteAssetMime(fetched.data, fetched.contentType, preferredName)
                                        return WebResourceResponse(
                                            mime,
                                            null,
                                            200,
                                            "OK",
                                            mapOf("Cache-Control" to "private, max-age=31536000, immutable"),
                                            ByteArrayInputStream(fetched.data),
                                        )
                                    }
                                }
                                return WebResourceResponse("text/plain", "UTF-8", 404, "Not Found", emptyMap(), ByteArrayInputStream(ByteArray(0)))
                            }
                            if (url.host == "appassets.androidplatform.net" && path.startsWith("/api/avatars/")) {
                                val hash = path.removePrefix("/api/avatars/").substringBefore("/")
                                if (deviceId.isNotBlank() && hash.isNotBlank()) {
                                    val fetched = runCatching {
                                        runBlocking {
                                            LeverBridge.fetchBinary("/api/nodes/${LeverStore.enc(deviceId)}/avatars/${LeverStore.enc(hash)}")
                                        }
                                    }.getOrNull()
                                    if (fetched != null && fetched.data.isNotEmpty()) {
                                        val mime = sniffNoteAssetMime(fetched.data, fetched.contentType, "avatar.png")
                                        return WebResourceResponse(
                                            mime,
                                            null,
                                            200,
                                            "OK",
                                            mapOf("Cache-Control" to "private, max-age=31536000, immutable"),
                                            ByteArrayInputStream(fetched.data),
                                        )
                                    }
                                }
                                return WebResourceResponse("text/plain", "UTF-8", 404, "Not Found", emptyMap(), ByteArrayInputStream(ByteArray(0)))
                            }
                            return assetLoader.shouldInterceptRequest(url)
                        }

                        override fun shouldOverrideUrlLoading(view: WebView, request: WebResourceRequest): Boolean =
                            request.url.host != "appassets.androidplatform.net"
                    }

                    webChromeClient = object : WebChromeClient() {
                        override fun onShowFileChooser(
                            webView: WebView?,
                            filePathCallback: ValueCallback<Array<Uri>>?,
                            fileChooserParams: FileChooserParams?,
                        ): Boolean {
                            pendingFileChooser?.onReceiveValue(null)
                            pendingFileChooser = filePathCallback
                            val acceptTypes = fileChooserParams?.acceptTypes
                                ?.map { it.trim() }
                                ?.filter { it.isNotEmpty() }
                                ?.toTypedArray()
                                ?.takeIf { it.isNotEmpty() }
                                ?: arrayOf("*/*")
                            val allowMultiple = fileChooserParams?.mode == FileChooserParams.MODE_OPEN_MULTIPLE
                            val launched = runCatching {
                                if (allowMultiple) {
                                    multiFileLauncher.launch(acceptTypes)
                                } else {
                                    singleFileLauncher.launch(acceptTypes)
                                }
                            }.isSuccess
                            if (!launched) {
                                pendingFileChooser?.onReceiveValue(null)
                                pendingFileChooser = null
                            }
                            return launched
                        }
                    }

                    loadUrl("https://appassets.androidplatform.net/assets/NoteEditor/mobile-note.html")
                }
            },
            update = { wv ->
                wv.evaluateJavascript("window.leverNote && window.leverNote.setDark($isDark);", null)
            },
        )

        // Native Compose TipTap Markdown Formatting Bar
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .background(colors.surface)
                .border(0.5.dp, colors.hairline)
                .horizontalScroll(rememberScrollState())
                .padding(horizontal = 10.dp, vertical = 6.dp),
            horizontalArrangement = Arrangement.spacedBy(8.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            NoteToolIcon(Icons.AutoMirrored.Outlined.Undo, L("撤销", "Undo")) { sendTipTapCommand("""{"name":"undo"}""") }
            NoteToolIcon(Icons.AutoMirrored.Outlined.Redo, L("重做", "Redo")) { sendTipTapCommand("""{"name":"redo"}""") }
            NoteToolPill("H1") { sendTipTapCommand("""{"name":"block","block":1}""") }
            NoteToolPill("H2") { sendTipTapCommand("""{"name":"block","block":2}""") }
            NoteToolPill(L("待办", "Task")) { sendTipTapCommand("""{"name":"block","block":"task"}""") }
            NoteToolPill(L("列表", "List")) { sendTipTapCommand("""{"name":"block","block":"bulletList"}""") }
            NoteToolPill(L("表格", "Table")) { sendTipTapCommand("""{"name":"block","block":"table"}""") }
            NoteToolPill(L("提示", "Callout")) { sendTipTapCommand("""{"name":"block","block":"callout"}""") }
            NoteToolPill(L("引用", "Quote")) { sendTipTapCommand("""{"name":"block","block":"blockquote"}""") }
            NoteToolPill(L("代码", "Code")) { sendTipTapCommand("""{"name":"block","block":"codeBlock"}""") }
            NoteToolPill(L("加粗", "Bold")) { sendTipTapCommand("""{"name":"mark","mark":"bold"}""") }
            NoteToolPill(L("斜体", "Italic")) { sendTipTapCommand("""{"name":"mark","mark":"italic"}""") }
            NoteToolPill(L("行内代码", "Inline Code")) { sendTipTapCommand("""{"name":"mark","mark":"code"}""") }
        }
    }

    // 409 Conflict Resolution Dialog (Save Copy / Force Overwrite / Discard)
    worksState.noteConflict?.takeIf { it.deviceId == deviceId && it.noteId == noteId }?.let { conflict ->
        AlertDialog(
            onDismissRequest = { worksStore.dismissNoteConflict() },
            containerColor = colors.surface,
            title = { Text(L("检测到并发编辑冲突", "Editing Conflict Detected"), color = colors.inkPrimary) },
            text = { Text(L("该笔记在桌面端有较新修改且与本地修改重叠，请选择处理方式：", "This note has newer edits on Desktop that overlap with your local changes. Choose how to resolve:"), color = colors.inkSecondary) },
            confirmButton = {
                TextButton(
                    onClick = {
                        worksStore.dismissNoteConflict()
                        scope.launch {
                            worksStore.saveNote(
                                deviceId = deviceId,
                                baseNote = conflict.serverNote,
                                title = conflict.localTitle,
                                project = conflict.localProject,
                                markdown = conflict.localMarkdown,
                                forceOverwrite = true,
                            ).onSuccess {
                                note = it
                                store.showBanner(L("已以本机版本覆盖保存", "Overwritten with local version"))
                            }
                        }
                    },
                ) { Text(L("用本机版本", "Keep Local"), color = colors.inkPrimary, fontWeight = FontWeight.SemiBold) }
            },
            dismissButton = {
                Row {
                    TextButton(
                        onClick = {
                            worksStore.dismissNoteConflict()
                            scope.launch {
                                worksStore.createNote(
                                    deviceId = deviceId,
                                    title = "${conflict.localTitle} (copy)",
                                    project = conflict.localProject,
                                    markdown = worksStore.renewTasks(conflict.localMarkdown),
                                ).onSuccess {
                                    note = conflict.serverNote
                                    latestTitle = conflict.serverNote.title
                                    latestProject = conflict.serverNote.project
                                    latestMarkdown = conflict.serverNote.markdown
                                    val json = buildLoadJson(conflict.serverNote, colors.isDark, force = true)
                                    webViewRef?.evaluateJavascript("window.leverNote && window.leverNote.load($json);", null)
                                    store.showBanner(L("已另存为副本", "Saved as a copy"))
                                }
                            }
                        },
                    ) { Text(L("另存一份", "Save Copy"), color = colors.inkPrimary) }
                    TextButton(
                        onClick = {
                            worksStore.dismissNoteConflict()
                            note = conflict.serverNote
                            latestTitle = conflict.serverNote.title
                            latestProject = conflict.serverNote.project
                            latestMarkdown = conflict.serverNote.markdown
                            val json = buildLoadJson(conflict.serverNote, colors.isDark, force = true)
                            webViewRef?.evaluateJavascript("window.leverNote && window.leverNote.load($json);", null)
                        },
                    ) { Text(L("放弃修改", "Discard"), color = colors.unreadRed) }
                }
            },
        )
    }
}

@Composable
private fun NoteToolIcon(icon: androidx.compose.ui.graphics.vector.ImageVector, desc: String, onClick: () -> Unit) {
    val colors = LeverTheme.colors
    Box(
        contentAlignment = Alignment.Center,
        modifier = Modifier
            .size(32.dp)
            .clip(RoundedCornerShape(8.dp))
            .background(colors.surfaceInset)
            .iosPressClickable { onClick() },
    ) {
        Icon(icon, contentDescription = desc, tint = colors.inkPrimary, modifier = Modifier.size(17.dp))
    }
}

@Composable
private fun NoteToolPill(label: String, onClick: () -> Unit) {
    val colors = LeverTheme.colors
    Text(
        text = label,
        fontSize = 12.sp,
        fontWeight = FontWeight.Medium,
        color = colors.inkPrimary,
        modifier = Modifier
            .clip(RoundedCornerShape(8.dp))
            .background(colors.surfaceInset)
            .iosPressClickable { onClick() }
            .padding(horizontal = 10.dp, vertical = 6.dp),
    )
}

private val NOTE_ASSET_HASH_PATTERN = Regex("^[a-f0-9]{64}$")

private fun sniffNoteAssetMime(bytes: ByteArray, rawContentType: String?, fileName: String): String {
    if (bytes.size >= 8 &&
        bytes[0] == 0x89.toByte() && bytes[1] == 0x50.toByte() &&
        bytes[2] == 0x4E.toByte() && bytes[3] == 0x47.toByte()
    ) {
        return "image/png"
    }
    if (bytes.size >= 3 &&
        bytes[0] == 0xFF.toByte() && bytes[1] == 0xD8.toByte() && bytes[2] == 0xFF.toByte()
    ) {
        return "image/jpeg"
    }
    if (bytes.size >= 6) {
        val header = String(bytes, 0, 6, Charsets.US_ASCII)
        if (header == "GIF87a" || header == "GIF89a") return "image/gif"
    }
    if (bytes.size >= 12 &&
        String(bytes, 0, 4, Charsets.US_ASCII) == "RIFF" &&
        String(bytes, 8, 4, Charsets.US_ASCII) == "WEBP"
    ) {
        return "image/webp"
    }
    val cleaned = rawContentType?.substringBefore(';')?.trim()?.lowercase().orEmpty()
    if (cleaned.isNotEmpty() && cleaned != "application/octet-stream") {
        return cleaned
    }
    return when (fileName.substringAfterLast('.', "").lowercase()) {
        "png" -> "image/png"
        "jpg", "jpeg" -> "image/jpeg"
        "gif" -> "image/gif"
        "webp" -> "image/webp"
        "svg" -> "image/svg+xml"
        "pdf" -> "application/pdf"
        else -> "application/octet-stream"
    }
}
