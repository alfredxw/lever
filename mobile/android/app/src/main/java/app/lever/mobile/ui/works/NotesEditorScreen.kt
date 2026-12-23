package app.lever.mobile.ui.works

import android.annotation.SuppressLint
import android.content.Context
import android.content.Intent
import android.net.Uri
import android.util.Base64
import android.webkit.JavascriptInterface
import android.webkit.MimeTypeMap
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
import androidx.core.content.FileProvider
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
import androidx.compose.ui.platform.LocalLifecycleOwner
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.viewinterop.AndroidView
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.LifecycleEventObserver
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
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull
import kotlin.coroutines.resume
import java.io.ByteArrayInputStream
import java.io.File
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
    val lifecycleOwner = LocalLifecycleOwner.current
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
    var latestEditGen by remember { mutableIntStateOf(0) }
    var latestSessionId by remember { mutableStateOf("") }
    var pendingAssets by remember { mutableStateOf<List<String>>(emptyList()) }
    var autosaveJob by remember { mutableStateOf<Job?>(null) }
    var pendingFileChooser by remember { mutableStateOf<ValueCallback<Array<Uri>>?>(null) }
    var saveInFlight by remember { mutableStateOf(false) }
    var pendingSaveQueued by remember { mutableStateOf(false) }
    var pendingSaveForceOverwrite by remember { mutableStateOf(false) }
    var pendingSaveShowToast by remember { mutableStateOf(false) }
    var pendingSaveEditGen by remember { mutableIntStateOf(0) }
    var pendingSaveSessionId by remember { mutableStateOf("") }
    var ackSeqCounter by remember { mutableIntStateOf(0) }
    var closing by remember { mutableStateOf(false) }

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
        val base = worksStore.state.value.noteDrafts["$deviceId|${target.id}"]?.base ?: target
        val payload = buildJsonObject {
            put("id", target.id)
            put("version", target.version)
            put("title", target.title)
            put("project", target.project.orEmpty())
            put("markdown", target.markdown)
            put("baseMarkdown", base.markdown)
            put("baseTitle", base.title)
            put("baseProject", base.project.orEmpty())
            put("agents", agentsPayload)
            put("editable", true)
            put("dark", isDark)
            put("locale", AppLocale.effectiveLanguageTag)
            put("force", force)
        }
        return LeverJson.encodeToString(payload)
    }

    fun sendAckToWebView(
        updated: TaskNote,
        sentTitle: String,
        sentProject: String?,
        sentMarkdown: String,
        editGen: Int,
        sessionId: String,
    ) {
        val wv = webViewRef ?: return
        ackSeqCounter += 1
        val seq = ackSeqCounter
        val ack = LeverJson.encodeToString(
            buildJsonObject {
                put("seq", seq)
                put("version", updated.version)
                put("clientEditGen", editGen)
                put("clientSessionId", sessionId)
                put("merged", updated.merged == true)
                put("savedMarkdown", updated.markdown)
                put("sentMarkdown", sentMarkdown)
                put("title", updated.title)
                updated.project?.let { put("project", it) }
                put("sentTitle", sentTitle)
                sentProject?.let { put("sentProject", it) }
            },
        )
        wv.post {
            webViewRef?.evaluateJavascript("window.leverNote && window.leverNote.ackSave($ack);", null)
        }
    }

    fun applyRemoteNoteToWebView(remote: TaskNote) {
        if (saving || saveInFlight) return
        val current = note ?: return
        if (remote.version.isNotBlank() && remote.version == current.version) return
        if (worksStore.isLocalSavedVersion(deviceId, noteId, remote.version)) return
        val wv = webViewRef
        note = remote
        if (wv != null && webReady) {
            val payload = LeverJson.encodeToString(
                buildJsonObject {
                    put("version", remote.version)
                    put("title", remote.title)
                    put("project", remote.project.orEmpty())
                    put("markdown", remote.markdown)
                    put("baseMarkdown", current.markdown)
                    put("baseTitle", current.title)
                    put("baseProject", current.project.orEmpty())
                },
            )
            wv.post {
                webViewRef?.evaluateJavascript("window.leverNote && window.leverNote.applyRemote($payload);", null)
            }
        } else {
            latestTitle = remote.title
            latestProject = remote.project
            latestMarkdown = remote.markdown
        }
    }

    fun hasLocalUnsavedEdits(): Boolean {
        val base = note ?: return false
        val normalizedTitle = latestTitle.trim().ifEmpty { L("未命名笔记", "Untitled Note") }
        val normalizedBaseTitle = base.title.trim().ifEmpty { L("未命名笔记", "Untitled Note") }
        return normalizedTitle != normalizedBaseTitle ||
            latestProject.orEmpty() != base.project.orEmpty() ||
            latestMarkdown != base.markdown ||
            pendingAssets.isNotEmpty()
    }

    fun persistCurrent(
        forceOverwrite: Boolean = false,
        editGen: Int = latestEditGen,
        sessionId: String = latestSessionId,
        showToast: Boolean = false,
    ) {
        if (note == null) return
        autosaveJob?.cancel()
        if (saveInFlight) {
            pendingSaveQueued = true
            pendingSaveForceOverwrite = pendingSaveForceOverwrite || forceOverwrite
            pendingSaveShowToast = pendingSaveShowToast || showToast
            pendingSaveEditGen = editGen
            pendingSaveSessionId = sessionId
            return
        }
        saveInFlight = true
        saving = true
        // Run on store.scope so leaving the screen never cancels an in-flight or close-flushed save.
        store.scope.launch {
            var nextForce = forceOverwrite
            var nextToast = showToast
            var nextEditGen = editGen
            var nextSessionId = sessionId
            try {
                while (true) {
                    val base = note ?: break
                    val submitTitle = latestTitle.trim().ifEmpty { L("未命名笔记", "Untitled Note") }
                    val submitProject = latestProject
                    val submitMarkdown = latestMarkdown
                    val submitAssets = pendingAssets.toList()
                    val res = worksStore.saveNote(
                        deviceId = deviceId,
                        baseNote = base,
                        title = submitTitle,
                        project = submitProject,
                        markdown = submitMarkdown,
                        assets = submitAssets,
                        forceOverwrite = nextForce,
                    )
                    res.onSuccess { saveResult ->
                        if (saveResult.committed) {
                            val updated = saveResult.note
                            note = updated
                            if (submitAssets.isNotEmpty()) {
                                val uploaded = submitAssets.toHashSet()
                                pendingAssets = pendingAssets.filterNot { it in uploaded }
                            }
                            sendAckToWebView(
                                updated = updated,
                                sentTitle = submitTitle,
                                sentProject = submitProject,
                                sentMarkdown = submitMarkdown,
                                editGen = nextEditGen,
                                sessionId = nextSessionId,
                            )
                            if (nextToast) {
                                store.showBanner(L("笔记已保存", "Note saved"))
                            }
                        }
                    }
                    if (!pendingSaveQueued) break
                    pendingSaveQueued = false
                    nextForce = pendingSaveForceOverwrite
                    nextToast = pendingSaveShowToast
                    nextEditGen = pendingSaveEditGen
                    nextSessionId = pendingSaveSessionId
                    pendingSaveForceOverwrite = false
                    pendingSaveShowToast = false
                }
            } finally {
                saveInFlight = false
                saving = false
            }
        }
    }

    suspend fun flushFromWebView(timeoutMs: Long = 300L) {
        val wv = webViewRef ?: return
        if (!webReady) return
        withTimeoutOrNull(timeoutMs) {
            suspendCancellableCoroutine<Unit> { cont ->
                wv.post {
                    wv.evaluateJavascript("window.leverNote && window.leverNote.flush();") {
                        // Allow queued postMessage handler runnables from flush() to settle on Main.
                        wv.post {
                            if (cont.isActive) cont.resume(Unit)
                        }
                    }
                }
            }
        }
    }

    fun flushAndPersist(closeAfter: Boolean) {
        if (closeAfter && closing) return
        if (closeAfter) closing = true
        autosaveJob?.cancel()
        store.scope.launch {
            flushFromWebView(300L)
            if (hasLocalUnsavedEdits() || pendingSaveQueued) {
                persistCurrent(editGen = latestEditGen, sessionId = latestSessionId)
            }
            if (closeAfter) {
                onClose()
            }
        }
    }

    fun scheduleAutosave(editGen: Int, sessionId: String, immediate: Boolean) {
        latestEditGen = editGen
        latestSessionId = sessionId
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
        flushAndPersist(closeAfter = true)
    }

    DisposableEffect(lifecycleOwner) {
        val observer = LifecycleEventObserver { _, event ->
            if (event == Lifecycle.Event.ON_PAUSE || event == Lifecycle.Event.ON_STOP) {
                flushAndPersist(closeAfter = false)
            }
        }
        lifecycleOwner.lifecycle.addObserver(observer)
        onDispose {
            lifecycleOwner.lifecycle.removeObserver(observer)
        }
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

    // Live remote note updates pushed via node_event("task-note")
    LaunchedEffect(deviceId, noteId) {
        worksStore.remoteNoteUpdates.collect { (evDeviceId, remoteNote) ->
            if (evDeviceId == deviceId && remoteNote.id == noteId) {
                applyRemoteNoteToWebView(remoteNote)
            }
        }
    }

    // Also detect remote version bumps arriving via Works snapshot refresh
    val remoteSummaryVersion = worksState.worksByDevice[deviceId]
        ?.notes
        ?.firstOrNull { it.id == noteId }
        ?.version
    LaunchedEffect(remoteSummaryVersion, webReady) {
        val summaryVer = remoteSummaryVersion?.takeIf { it.isNotBlank() } ?: return@LaunchedEffect
        val currentVer = note?.version.orEmpty()
        if (summaryVer == currentVer || worksStore.isLocalSavedVersion(deviceId, noteId, summaryVer)) {
            return@LaunchedEffect
        }
        if (saving || saveInFlight) return@LaunchedEffect
        val fresh = worksStore.fetchRemoteNoteForApply(deviceId, noteId) ?: return@LaunchedEffect
        applyRemoteNoteToWebView(fresh)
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
                        flushAndPersist(closeAfter = true)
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
                        store.scope.launch {
                            flushFromWebView(300L)
                            persistCurrent(showToast = true)
                        }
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
                                        NOTE_ASSET_RESPONSE_HEADERS,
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
                                            NOTE_ASSET_RESPONSE_HEADERS,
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
                                            NOTE_ASSET_RESPONSE_HEADERS,
                                            ByteArrayInputStream(fetched.data),
                                        )
                                    }
                                }
                                return WebResourceResponse("text/plain", "UTF-8", 404, "Not Found", emptyMap(), ByteArrayInputStream(ByteArray(0)))
                            }
                            return assetLoader.shouldInterceptRequest(url)
                        }

                        override fun shouldOverrideUrlLoading(view: WebView, request: WebResourceRequest): Boolean {
                            val url = request.url
                            val path = url.path.orEmpty()
                            if (url.scheme.equals("https", ignoreCase = true) &&
                                url.host == "appassets.androidplatform.net" &&
                                path == "/assets/NoteEditor/mobile-note.html"
                            ) {
                                return false
                            }
                            if (url.host == "appassets.androidplatform.net" && path.startsWith("/api/tasks/note-assets/")) {
                                val hash = path.removePrefix("/api/tasks/note-assets/").substringBefore("/")
                                val preferredName = url.getQueryParameter("name").orEmpty()
                                if (hash.matches(NOTE_ASSET_HASH_PATTERN)) {
                                    scope.launch {
                                        openNoteAssetExternally(
                                            context = ctx,
                                            deviceId = deviceId,
                                            hash = hash,
                                            preferredName = preferredName,
                                            worksStore = worksStore,
                                            onError = { msg -> store.showBanner(msg) },
                                        )
                                    }
                                }
                                return true
                            }
                            return true
                        }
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
            onRelease = { wv ->
                wv.removeJavascriptInterface("leverNoteAndroid")
                wv.stopLoading()
                wv.webChromeClient = null
                wv.webViewClient = WebViewClient()
                if (webViewRef === wv) {
                    webViewRef = null
                }
                wv.destroy()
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
                        val draftAssets = worksStore.state.value.noteDrafts["$deviceId|$noteId"]?.assets.orEmpty()
                        val allAssets = (draftAssets + pendingAssets).distinct()
                        store.scope.launch {
                            worksStore.saveNote(
                                deviceId = deviceId,
                                baseNote = conflict.serverNote,
                                title = conflict.localTitle,
                                project = conflict.localProject,
                                markdown = conflict.localMarkdown,
                                assets = allAssets,
                                forceOverwrite = true,
                            ).onSuccess { saveResult ->
                                if (saveResult.committed) {
                                    val updated = saveResult.note
                                    note = updated
                                    if (allAssets.isNotEmpty()) {
                                        val uploaded = allAssets.toHashSet()
                                        pendingAssets = pendingAssets.filterNot { it in uploaded }
                                    }
                                    sendAckToWebView(
                                        updated = updated,
                                        sentTitle = conflict.localTitle,
                                        sentProject = conflict.localProject,
                                        sentMarkdown = conflict.localMarkdown,
                                        editGen = latestEditGen,
                                        sessionId = latestSessionId,
                                    )
                                    store.showBanner(L("已以本机版本覆盖保存", "Overwritten with local version"))
                                }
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
                            store.scope.launch {
                                worksStore.createNote(
                                    deviceId = deviceId,
                                    title = "${conflict.localTitle} (copy)",
                                    project = conflict.localProject,
                                    markdown = worksStore.renewTasks(conflict.localMarkdown),
                                ).onSuccess {
                                    worksStore.discardLocalNoteChanges(deviceId, noteId)
                                    pendingAssets = emptyList()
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
                            pendingAssets = emptyList()
                            note = conflict.serverNote
                            latestTitle = conflict.serverNote.title
                            latestProject = conflict.serverNote.project
                            latestMarkdown = conflict.serverNote.markdown
                            val json = buildLoadJson(conflict.serverNote, colors.isDark, force = true)
                            webViewRef?.evaluateJavascript("window.leverNote && window.leverNote.load($json);", null)
                            store.scope.launch {
                                worksStore.discardLocalNoteChanges(deviceId, noteId)
                            }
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

private val NOTE_ASSET_RESPONSE_HEADERS = mapOf(
    "Cache-Control" to "private, max-age=31536000, immutable",
    "Content-Security-Policy" to "sandbox; default-src 'none'; style-src 'unsafe-inline'; img-src data:",
    "X-Content-Type-Options" to "nosniff",
)

private val SAFE_NOTE_ASSET_MIMES = setOf(
    "image/png",
    "image/jpeg",
    "image/gif",
    "image/webp",
    "image/avif",
    "image/bmp",
    "image/svg+xml",
    "application/pdf",
    "application/octet-stream",
)

private val DENIED_EXTERNAL_ATTACHMENT_EXTENSIONS = setOf(
    "apk", "apks", "xapk", "aab",
    "html", "htm", "xhtml", "mhtml", "mht",
    "js", "mjs", "cjs", "jsx",
    "sh", "bash", "zsh", "bat", "cmd", "ps1",
    "exe", "msi", "dll", "scr", "com", "vbs", "jar", "dex",
)

private val DENIED_EXTERNAL_ATTACHMENT_MIMES = setOf(
    "application/vnd.android.package-archive",
    "text/html",
    "application/xhtml+xml",
    "text/javascript",
    "application/javascript",
    "application/x-javascript",
    "application/x-msdownload",
    "application/x-dosexec",
    "application/x-sh",
    "application/x-shellscript",
    "application/java-archive",
)

internal fun resolveExternalAttachmentMime(fileName: String, contentType: String?): String? {
    val ext = fileName.substringAfterLast('/', fileName)
        .substringAfterLast('\\')
        .substringAfterLast('.', "")
        .trim()
        .lowercase()
    if (ext in DENIED_EXTERNAL_ATTACHMENT_EXTENSIONS) {
        return null
    }
    val cleanedCt = contentType?.substringBefore(';')?.trim()?.lowercase().orEmpty()
    if (cleanedCt in DENIED_EXTERNAL_ATTACHMENT_MIMES) {
        return null
    }
    val fromExt = when (ext) {
        "txt", "log", "ini", "conf", "cfg" -> "text/plain"
        "md", "markdown" -> "text/markdown"
        "csv" -> "text/csv"
        "tsv" -> "text/tab-separated-values"
        "json" -> "application/json"
        "xml" -> "application/xml"
        "yaml", "yml" -> "text/yaml"
        "pdf" -> "application/pdf"
        "doc" -> "application/msword"
        "docx" -> "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
        "xls" -> "application/vnd.ms-excel"
        "xlsx" -> "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
        "ppt" -> "application/vnd.ms-powerpoint"
        "pptx" -> "application/vnd.openxmlformats-officedocument.presentationml.presentation"
        "rtf" -> "application/rtf"
        "epub" -> "application/epub+zip"
        "png" -> "image/png"
        "jpg", "jpeg" -> "image/jpeg"
        "gif" -> "image/gif"
        "webp" -> "image/webp"
        "avif" -> "image/avif"
        "bmp" -> "image/bmp"
        "svg" -> "image/svg+xml"
        "heic" -> "image/heic"
        "heif" -> "image/heif"
        "mp3" -> "audio/mpeg"
        "wav" -> "audio/wav"
        "m4a" -> "audio/mp4"
        "aac" -> "audio/aac"
        "ogg", "oga", "opus" -> "audio/ogg"
        "flac" -> "audio/flac"
        "mp4", "m4v" -> "video/mp4"
        "mov" -> "video/quicktime"
        "webm" -> "video/webm"
        "mkv" -> "video/x-matroska"
        "avi" -> "video/x-msvideo"
        "zip" -> "application/zip"
        "gz", "gzip" -> "application/gzip"
        "tar" -> "application/x-tar"
        "7z" -> "application/x-7z-compressed"
        "rar" -> "application/vnd.rar"
        else -> if (ext.isNotEmpty()) {
            MimeTypeMap.getSingleton().getMimeTypeFromExtension(ext)
        } else {
            null
        }
    }
    if (!fromExt.isNullOrBlank()) {
        return if (fromExt.lowercase() in DENIED_EXTERNAL_ATTACHMENT_MIMES) null else fromExt
    }
    if (cleanedCt.isNotEmpty() && cleanedCt != "application/octet-stream") {
        return cleanedCt
    }
    return "application/octet-stream"
}

private suspend fun openNoteAssetExternally(
    context: Context,
    deviceId: String,
    hash: String,
    preferredName: String,
    worksStore: WorksStore,
    onError: (String) -> Unit,
) {
    var blockedForSecurity = false
    val prepared = withContext(Dispatchers.IO) {
        var contentType: String? = null
        val bytes = worksStore.readCachedNoteAsset(hash) ?: run {
            if (deviceId.isBlank()) return@withContext null
            val fetched = runCatching {
                LeverBridge.fetchBinary("/api/nodes/${LeverStore.enc(deviceId)}/tasks/note-assets/$hash")
            }.getOrNull() ?: return@withContext null
            if (fetched.data.isEmpty()) return@withContext null
            worksStore.cacheNoteAssetBytes(hash, fetched.data)
            contentType = fetched.contentType
            fetched.data
        }
        val externalMime = resolveExternalAttachmentMime(preferredName, contentType)
        if (externalMime == null) {
            blockedForSecurity = true
            return@withContext null
        }
        val mime = if (externalMime != "application/octet-stream") {
            externalMime
        } else {
            val sniffed = sniffNoteAssetMime(bytes, contentType, preferredName)
            if (sniffed in DENIED_EXTERNAL_ATTACHMENT_MIMES) "application/octet-stream" else sniffed
        }
        val cleanBase = preferredName
            .substringAfterLast('/')
            .substringAfterLast('\\')
            .replace(Regex("[^A-Za-z0-9._-]"), "_")
            .trim('.')
            .take(80)
            .ifBlank { "note-asset-${hash.take(12)}" }
        val dir = File(context.cacheDir, "attachments").apply { mkdirs() }
        val target = File(dir, "note_${hash.take(12)}_$cleanBase")
        if (!target.exists() || target.length() != bytes.size.toLong()) {
            target.writeBytes(bytes)
        }
        Triple(target, cleanBase, mime)
    }
    if (blockedForSecurity) {
        onError(L("出于安全原因，不支持直接打开可执行或网页类型附件", "Opening executable or HTML attachments directly is blocked for security"))
        return
    }
    if (prepared == null) {
        onError(L("无法加载该附件（设备可能离线）", "Unable to load attachment (device may be offline)"))
        return
    }
    val (file, displayName, mime) = prepared
    runCatching {
        val uri = FileProvider.getUriForFile(context, "${context.packageName}.fileprovider", file)
        val intent = Intent(Intent.ACTION_VIEW).apply {
            setDataAndType(uri, mime)
            addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
        }
        context.startActivity(Intent.createChooser(intent, displayName))
    }.onFailure {
        onError(L("暂无可用应用打开该附件", "No app available to open this attachment"))
    }
}

internal fun sniffNoteAssetMime(bytes: ByteArray, rawContentType: String?, fileName: String): String {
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
    if (bytes.size >= 5 && String(bytes, 0, 5, Charsets.US_ASCII) == "%PDF-") {
        return "application/pdf"
    }
    if (bytes.isNotEmpty()) {
        val head = String(bytes, 0, minOf(bytes.size, 512), Charsets.UTF_8).trimStart()
        if (head.startsWith("<svg", ignoreCase = true) ||
            (head.startsWith("<?xml", ignoreCase = true) && head.contains("<svg", ignoreCase = true))
        ) {
            return "image/svg+xml"
        }
    }
    val cleaned = rawContentType?.substringBefore(';')?.trim()?.lowercase().orEmpty()
    if (cleaned in SAFE_NOTE_ASSET_MIMES && cleaned != "application/octet-stream") {
        return cleaned
    }
    return when (fileName.substringAfterLast('.', "").lowercase()) {
        "png" -> "image/png"
        "jpg", "jpeg" -> "image/jpeg"
        "gif" -> "image/gif"
        "webp" -> "image/webp"
        "avif" -> "image/avif"
        "bmp" -> "image/bmp"
        "svg" -> "image/svg+xml"
        "pdf" -> "application/pdf"
        else -> "application/octet-stream"
    }
}
