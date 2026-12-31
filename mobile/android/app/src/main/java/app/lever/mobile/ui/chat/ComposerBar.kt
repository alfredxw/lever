package app.lever.mobile.ui.chat

import android.net.Uri
import android.provider.OpenableColumns
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.PickVisualMediaRequest
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.outlined.CallSplit
import androidx.compose.material.icons.outlined.*
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.platform.LocalClipboardManager
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.text.input.VisualTransformation
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import app.lever.mobile.core.LeverCoreException
import app.lever.mobile.i18n.L
import app.lever.mobile.model.*
import app.lever.mobile.store.LeverStore
import app.lever.mobile.store.WorksStore
import app.lever.mobile.theme.LeverHaptics
import app.lever.mobile.theme.LeverTheme
import app.lever.mobile.theme.MonoCodeFamily
import app.lever.mobile.theme.iosPressClickable
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import java.io.File
import java.io.FileOutputStream
import java.util.UUID
import kotlin.math.roundToInt

private data class PendingUploadItem(
    val id: String,
    val fileName: String,
    val isImage: Boolean,
    val isVideo: Boolean,
    val pendingUploadId: String? = null,
    val filePath: String? = null,
    val fileSize: Long = 0L,
    val progress: Float? = null,
    val error: String? = null,
)

@OptIn(ExperimentalMaterial3Api::class, ExperimentalFoundationApi::class)
@Composable
fun ComposerBar(
    deviceId: String,
    agentId: String,
    chatId: String?,
    isPrivate: Boolean = false,
    draftKey: String,
    isChatComposer: Boolean,
    initialDraft: ComposerDraft?,
    desktopScreenshot: ByteArray? = null,
    onDesktopScreenshotConsumed: () -> Unit = {},
    externalPrompt: Pair<Long, String>? = null,
    quotedMessage: MessageQuote? = null,
    onClearQuote: (() -> Unit)? = null,
    editingSentRun: ArchiveRecord? = null,
    onCancelEditSent: (() -> Unit)? = null,
    newSessionOnly: Boolean = false,
    defaultToMain: Boolean = false,
    isLaunchingNewTopic: Boolean = false,
    hasOtherModeDraft: Boolean = false,
    newTopicAgentName: String? = null,
    onToggleNewTopic: (() -> Unit)? = null,
    canStartSide: Boolean = false,
    sideSourceIsTopic: Boolean = !isChatComposer,
    onSendSide: ((
        text: String,
        attachments: List<AttachmentRef>,
        references: List<MessageReference>,
        selection: ModelSelection?,
    ) -> Unit)? = null,
    canResetContext: Boolean = false,
    resetContextBusy: Boolean = false,
    onResetContext: ((mode: String) -> Unit)? = null,
    startWithNewTopicSignal: Int = 0,
    providers: List<ProviderCatalog>,
    skills: List<MessageReference>,
    defaultProviderId: String?,
    defaultModelId: String?,
    defaultEffort: String?,
    defaultSpeed: String?,
    defaultPermission: String?,
    agentPermissionPolicy: String? = null,
    activeRun: ArchiveRecord?,
    store: LeverStore,
    onSend: (
        text: String,
        composeNewTopic: Boolean,
        attachments: List<AttachmentRef>,
        references: List<MessageReference>,
        selection: ModelSelection?,
    ) -> Unit,
    onSendWithDelivery: ((
        text: String,
        composeNewTopic: Boolean,
        attachments: List<AttachmentRef>,
        references: List<MessageReference>,
        selection: ModelSelection?,
        delivery: String?,
        steerRunId: String?,
    ) -> Unit)? = null,
    onStopActiveRun: (() -> Unit)? = null,
) {
    val colors = LeverTheme.colors
    val context = LocalContext.current
    val clipboard = LocalClipboardManager.current
    val view = LocalView.current
    val scope = rememberCoroutineScope()
    val focusRequester = remember { FocusRequester() }

    var text by remember(draftKey) { mutableStateOf(initialDraft?.text.orEmpty()) }
    LaunchedEffect(externalPrompt?.first) {
        val next = externalPrompt?.second ?: return@LaunchedEffect
        text = next
        store.saveDraft(
            draftKey,
            ComposerDraft(
                text = next,
                composeNewTopic = false,
            ),
        )
    }
    LaunchedEffect(isLaunchingNewTopic) {
        if (isLaunchingNewTopic) {
            runCatching { focusRequester.requestFocus() }
        }
    }
    var composeNewTopic by remember(draftKey) { mutableStateOf(initialDraft?.composeNewTopic ?: !defaultToMain) }
    var sideModeEnabled by remember(draftKey) { mutableStateOf(initialDraft?.side == true) }
    var showContextResetMenu by remember { mutableStateOf(false) }
    LaunchedEffect(startWithNewTopicSignal) {
        if (startWithNewTopicSignal > 0 && isChatComposer) {
            composeNewTopic = true
            sideModeEnabled = false
            runCatching { focusRequester.requestFocus() }
        }
    }
    LaunchedEffect(isLaunchingNewTopic) {
        if (isLaunchingNewTopic) {
            sideModeEnabled = false
        }
    }
    LaunchedEffect(editingSentRun?.id) {
        val target = editingSentRun ?: return@LaunchedEffect
        text = target.text.orEmpty()
        composeNewTopic = false
        sideModeEnabled = false
        runCatching { focusRequester.requestFocus() }
    }
    LaunchedEffect(quotedMessage) {
        if (quotedMessage != null) {
            runCatching { focusRequester.requestFocus() }
        }
    }
    var attachments by remember(draftKey) {
        mutableStateOf(initialDraft?.attachments.orEmpty().map { it.uploaded })
    }
    var references by remember(draftKey) {
        mutableStateOf(initialDraft?.references.orEmpty())
    }
    var previewTerminalRef by remember { mutableStateOf<MessageReference?>(null) }
    LaunchedEffect(draftKey, initialDraft?.updatedAt) {
        if (initialDraft != null && initialDraft.hasInput) {
            if (text.isEmpty() && attachments.isEmpty() && references.isEmpty()) {
                text = initialDraft.text
                attachments = initialDraft.attachments.map { it.uploaded }
                sideModeEnabled = initialDraft.side
            }
            if (initialDraft.references != references && initialDraft.references.isNotEmpty()) {
                references = initialDraft.references
            }
        }
    }
    var pendingUploads by remember(draftKey) { mutableStateOf<List<PendingUploadItem>>(emptyList()) }
    val uploadJobs = remember(draftKey) { mutableMapOf<String, Job>() }
    val hasActiveUpload = pendingUploads.any { it.error == null }

    DisposableEffect(draftKey) {
        onDispose {
            uploadJobs.values.forEach { it.cancel() }
            uploadJobs.clear()
            pendingUploads.forEach { item -> item.filePath?.let { runCatching { File(it).delete() } } }
        }
    }

    var selectedProviderId by remember(draftKey, defaultProviderId) {
        mutableStateOf(defaultProviderId ?: providers.firstOrNull()?.id)
    }
    var selectedModelId by remember(draftKey, defaultModelId) {
        mutableStateOf(
            defaultModelId ?: providers.firstOrNull { it.id == selectedProviderId }?.models?.firstOrNull()?.id,
        )
    }
    LaunchedEffect(providers) {
        if (selectedProviderId.isNullOrBlank()) {
            selectedProviderId = providers.firstOrNull()?.id
        }
        if (selectedModelId.isNullOrBlank()) {
            selectedModelId = providers.firstOrNull { it.id == selectedProviderId }?.models?.firstOrNull()?.id
        }
    }
    var selectedEffort by remember(draftKey, defaultEffort) { mutableStateOf(defaultEffort) }
    var selectedSpeed by remember(draftKey, defaultSpeed) { mutableStateOf(defaultSpeed) }
    var selectedPermission by remember(draftKey, defaultPermission) {
        mutableStateOf(defaultPermission?.takeIf { it.isNotBlank() })
    }
    var preferSteer by remember(draftKey, activeRun?.id) { mutableStateOf(activeRun?.canSteer == true) }
    var showModelSheet by remember { mutableStateOf(false) }
    var showDraftsSheet by remember { mutableStateOf(false) }
    var showSendContextMenu by remember { mutableStateOf(false) }
    var draftSheetItems by remember { mutableStateOf<List<WorksStore.NoteInputDraftItem>>(emptyList()) }
    var draftSheetNoteId by remember { mutableStateOf<String?>(null) }
    var draftSearchQuery by remember { mutableStateOf("") }
    var sourceNoteDraft by remember(draftKey) { mutableStateOf<Pair<String, String>?>(null) }

    fun persistDraftNow(
        nextText: String = text,
        nextNewTopic: Boolean = composeNewTopic,
        nextSide: Boolean = sideModeEnabled,
        nextAtts: List<AttachmentRef> = attachments,
        nextRefs: List<MessageReference> = references,
    ) {
        store.saveDraft(
            draftKey,
            ComposerDraft(
                text = nextText,
                composeNewTopic = nextNewTopic,
                side = nextSide,
                references = nextRefs,
                attachments = nextAtts.map { PersistedDraftAttachment(it.id, it.name, it.isImage, it) },
            ),
        )
    }

    fun checkAttachmentBudget(addingSize: Long, isImage: Boolean, excludingPendingId: String): String? {
        val activePending = pendingUploads.filter { it.id != excludingPendingId && it.error == null }
        val total = attachments.sumOf { it.size ?: 0L } + activePending.sumOf { it.fileSize }
        if (total + addingSize > AttachmentLimits.MAX_TOTAL_BYTES) {
            return L("附件总大小不能超过 400 MB", "Total attachments cannot exceed 400 MB")
        }
        if (isImage) {
            val imageTotal = attachments.filter { it.isImage }.sumOf { it.size ?: 0L } +
                activePending.filter { it.isImage }.sumOf { it.fileSize }
            if (imageTotal + addingSize > AttachmentLimits.MAX_IMAGE_TOTAL_BYTES) {
                return L("图片总大小不能超过 20 MB", "Total images cannot exceed 20 MB")
            }
        }
        return null
    }

    fun launchPendingUpload(item: PendingUploadItem) {
        val path = item.filePath ?: return
        uploadJobs.remove(item.id)?.cancel()
        pendingUploads = pendingUploads.map {
            if (it.id == item.id) it.copy(progress = if (item.pendingUploadId == null) 0f else 1f, error = null) else it
        }
        val job = scope.launch {
            try {
                val res = store.uploadAttachmentFile(
                    deviceId = deviceId,
                    chatId = chatId,
                    agentId = agentId,
                    fileName = item.fileName,
                    filePath = path,
                    fileSize = item.fileSize,
                    pendingUploadId = item.pendingUploadId,
                    onProgress = { frac ->
                        pendingUploads = pendingUploads.map {
                            if (it.id == item.id) it.copy(progress = frac) else it
                        }
                    },
                )
                res.onSuccess { uploaded ->
                    runCatching { File(path).delete() }
                    pendingUploads = pendingUploads.filterNot { it.id == item.id }
                    val nextAtts = attachments + uploaded
                    attachments = nextAtts
                    persistDraftNow(nextAtts = nextAtts)
                    LeverHaptics.confirm(view)
                }.onFailure { err ->
                    val pendingId = (err as? LeverCoreException.PendingUpload)?.uploadId
                    val msg = err.message ?: L("上传失败", "Upload failed")
                    pendingUploads = pendingUploads.map {
                        if (it.id == item.id) it.copy(progress = null, error = msg, pendingUploadId = pendingId) else it
                    }
                    store.showBanner(msg)
                }
            } catch (ce: CancellationException) {
                runCatching { File(path).delete() }
                throw ce
            } finally {
                uploadJobs.remove(item.id)
            }
        }
        uploadJobs[item.id] = job
    }

    fun cancelOrRemovePending(id: String) {
        uploadJobs.remove(id)?.cancel()
        val existing = pendingUploads.firstOrNull { it.id == id }
        existing?.filePath?.let { runCatching { File(it).delete() } }
        pendingUploads = pendingUploads.filterNot { it.id == id }
    }

    fun enqueueAttachment(initialName: String, mime: String?, openStream: () -> java.io.InputStream?) {
        if (attachments.size + pendingUploads.size >= AttachmentLimits.MAX_COUNT) {
            store.showBanner(L("单条消息最多添加 ${AttachmentLimits.MAX_COUNT} 个附件", "Up to ${AttachmentLimits.MAX_COUNT} attachments per message"))
            return
        }
        val pendingId = UUID.randomUUID().toString()
        val isImg = AttachmentLimits.isImage(mime, initialName)
        val isVid = !isImg && AttachmentLimits.isVideo(mime, initialName)
        val placeholder = PendingUploadItem(
            id = pendingId,
            fileName = initialName,
            isImage = isImg,
            isVideo = isVid,
            progress = 0f,
        )
        pendingUploads = pendingUploads + placeholder

        val copyJob = scope.launch {
            var tempFile: File? = null
            try {
                val copied = withContext(Dispatchers.IO) {
                    val maxBytes = if (isImg) AttachmentLimits.MAX_IMAGE_BYTES else AttachmentLimits.MAX_FILE_BYTES
                    val dir = File(context.cacheDir, "uploads").apply { mkdirs() }
                    val safeName = initialName.replace(Regex("[^a-zA-Z0-9._-]"), "_").ifBlank { "file" }
                    val dest = File(dir, "${pendingId}_$safeName")
                    tempFile = dest
                    var written = 0L
                    openStream()?.use { input ->
                        FileOutputStream(dest).use { output ->
                            val buf = ByteArray(64 * 1024)
                            while (true) {
                                ensureActive()
                                val n = input.read(buf)
                                if (n <= 0) break
                                written += n
                                if (written > maxBytes) {
                                    error(if (isImg) L("图片超过 5 MB 限制", "Image exceeds 5 MB limit") else L("文件超过 200 MB 限制", "File exceeds 200 MB limit"))
                                }
                                output.write(buf, 0, n)
                            }
                        }
                    } ?: error(L("无法读取文件", "Unable to read file"))
                    if (written <= 0L) error(L("文件为空", "File is empty"))
                    dest to written
                }
                val (file, size) = copied
                val budgetErr = checkAttachmentBudget(size, isImg, pendingId)
                if (budgetErr != null) {
                    runCatching { file.delete() }
                    pendingUploads = pendingUploads.filterNot { it.id == pendingId }
                    store.showBanner(budgetErr)
                    return@launch
                }
                val ready = placeholder.copy(filePath = file.absolutePath, fileSize = size, progress = 0f)
                pendingUploads = pendingUploads.map { if (it.id == pendingId) ready else it }
                launchPendingUpload(ready)
            } catch (ce: CancellationException) {
                tempFile?.let { runCatching { it.delete() } }
                throw ce
            } catch (t: Throwable) {
                tempFile?.let { runCatching { it.delete() } }
                pendingUploads = pendingUploads.filterNot { it.id == pendingId }
                store.showBanner(t.message ?: L("读取文件失败", "Failed to read file"))
            }
        }
        uploadJobs[pendingId] = copyJob
    }

    fun handlePickedUri(uri: Uri) {
        val resolver = context.contentResolver
        val mime = resolver.getType(uri)
        val initialName = resolver.query(uri, arrayOf(OpenableColumns.DISPLAY_NAME), null, null, null)?.use { c ->
            if (c.moveToFirst()) c.getString(0) else null
        }?.takeIf { it.isNotBlank() } ?: "attachment"
        enqueueAttachment(initialName, mime) { resolver.openInputStream(uri) }
    }

    LaunchedEffect(desktopScreenshot) {
        val bytes = desktopScreenshot ?: return@LaunchedEffect
        enqueueAttachment("desktop.jpg", "image/jpeg") { bytes.inputStream() }
        onDesktopScreenshotConsumed()
    }

    val photoPicker = rememberLauncherForActivityResult(ActivityResultContracts.PickVisualMedia()) { uri ->
        if (uri != null) handlePickedUri(uri)
    }
    val filePicker = rememberLauncherForActivityResult(ActivityResultContracts.GetContent()) { uri ->
        if (uri != null) handlePickedUri(uri)
    }

    val activeProvider = providers.firstOrNull { it.id == selectedProviderId }
    val activeModel = activeProvider?.models.orEmpty().firstOrNull { it.id == selectedModelId }
    val modelLabel = activeModel?.compactDisplayName ?: selectedModelId?.let(::compactModelDisplayName) ?: L("默认模型", "Default Model")

    val canSideNow = canStartSide && onSendSide != null && !isLaunchingNewTopic && editingSentRun == null
    val sidePrefix = remember(text) { SideCommandParser.extract(text) }
    val inlineSide = canSideNow &&
        !sideModeEnabled &&
        sidePrefix.matched &&
        (sidePrefix.hasDelimiter || attachments.isNotEmpty() || quotedMessage != null)
    val sideMode = canSideNow && (sideModeEnabled || inlineSide)
    val effectiveText = if (sideMode && sidePrefix.matched) sidePrefix.text else text
    val bareSideCommand = canSideNow &&
        sidePrefix.matched &&
        effectiveText.trim().isEmpty() &&
        attachments.isEmpty() &&
        references.isEmpty() &&
        quotedMessage == null

    fun cancelSideMode() {
        val nextText = if (sidePrefix.matched) sidePrefix.text else text
        sideModeEnabled = false
        if (sidePrefix.matched) {
            text = nextText
        }
        persistDraftNow(nextText = nextText, nextSide = false)
    }

    val canResetContextNow = canResetContext &&
        onResetContext != null &&
        isChatComposer &&
        !composeNewTopic &&
        !sideMode &&
        !isLaunchingNewTopic &&
        editingSentRun == null
    val trimmedCommand = text.trim()
    val bareResetMode = if (canResetContextNow &&
        attachments.isEmpty() &&
        references.isEmpty() &&
        quotedMessage == null
    ) {
        when {
            trimmedCommand.equals("/new", ignoreCase = true) -> "summary"
            trimmedCommand.equals("/clear", ignoreCase = true) -> "clear"
            else -> null
        }
    } else {
        null
    }

    val bareDraftCommand = attachments.isEmpty() &&
        references.isEmpty() &&
        quotedMessage == null &&
        editingSentRun == null &&
        trimmedCommand.equals("/draft", ignoreCase = true)

    val bareSecretCommand = attachments.isEmpty() &&
        quotedMessage == null &&
        editingSentRun == null &&
        trimmedCommand.equals("/secret", ignoreCase = true)

    var showAddSecretDialog by remember { mutableStateOf(false) }
    var secretSource by remember { mutableStateOf("inline") }
    var secretNameInput by remember { mutableStateOf("") }
    var secretValueInput by remember { mutableStateOf("") }
    var showSecretValue by remember { mutableStateOf(false) }
    var secretOnePasswordEnabled by remember { mutableStateOf(false) }
    var secretSubmitting by remember { mutableStateOf(false) }
    var secretError by remember { mutableStateOf<String?>(null) }

    LaunchedEffect(showAddSecretDialog, deviceId) {
        if (showAddSecretDialog) {
            val resp = store.fetchSecretProviders(deviceId)
            secretOnePasswordEnabled = resp?.config?.onePassword?.enabled == true && resp.onePassword.cliInstalled
        }
    }

    fun openDraftsSheet() {
        showDraftsSheet = true
        draftSearchQuery = ""
        scope.launch {
            val (noteId, items) = store.worksStore.loadInputDrafts(
                deviceId = deviceId,
                sessionId = if (isChatComposer) null else draftKey.substringAfterLast(':').takeIf { it.isNotBlank() },
                agentId = agentId,
            )
            draftSheetNoteId = noteId
            draftSheetItems = items
        }
    }

    fun saveCurrentInputDraft(explicitText: String? = null) {
        val toSave = (explicitText ?: effectiveText).trim()
        if (toSave.isEmpty() || editingSentRun != null) return
        val keptAtts = attachments.size
        text = ""
        sourceNoteDraft = null
        persistDraftNow(nextText = "")
        scope.launch {
            val saved = store.worksStore.saveInputDraft(
                deviceId = deviceId,
                text = toSave,
                agentId = agentId,
            )
            if (saved != null) {
                LeverHaptics.confirm(view)
                val title = saved.second
                store.showBanner(
                    if (keptAtts > 0) {
                        L("已存为草稿到「$title」，$keptAtts 个附件保留在输入框", "Saved draft to “$title” ($keptAtts attachment(s) kept)")
                    } else {
                        L("已存为草稿到「$title」", "Saved draft to “$title”")
                    },
                )
            } else {
                store.showBanner(L("保存草稿失败", "Failed to save draft"))
            }
        }
    }

    // Quick slash/skill autocomplete bar when typing `/` or `$`
    val lastWord = remember(text) { text.substringAfterLast(' ').substringAfterLast('\n') }
    val suggestions = remember(lastWord, activeProvider, skills, canSideNow, sideMode, canResetContextNow, editingSentRun) {
        when {
            lastWord.startsWith("/") -> {
                val query = lastWord.drop(1)
                val builtIn = buildList {
                    if (editingSentRun == null && ("draft".contains(query, ignoreCase = true) || query.isEmpty())) {
                        val beforeTrigger = text.dropLast(lastWord.length).trim()
                        add(
                            "/draft" to if (beforeTrigger.isNotEmpty()) {
                                L("将当前输入存为草稿", "Save current input as draft")
                            } else {
                                L("从笔记调出草稿", "Recall draft from Notes")
                            },
                        )
                    }
                    if (canResetContextNow) {
                        if ("new".contains(query, ignoreCase = true)) {
                            add("/new" to L("整理上一段对话并重置上下文", "Summarize & reset context"))
                        }
                        if ("clear".contains(query, ignoreCase = true)) {
                            add("/clear" to L("直接清空当前上下文", "Clear current context"))
                        }
                    }
                    if ((canSideNow || sideMode) && "side".contains(query, ignoreCase = true)) {
                        add(
                            "/side" to if (sideMode) {
                                L("取消分支话题", "Cancel side Topic")
                            } else {
                                L("基于当前上下文分支新话题", "Branch a Topic from this context")
                            },
                        )
                    }
                }
                val native = activeProvider?.commands.orEmpty()
                    .filter {
                        !it.name.equals("side", ignoreCase = true) &&
                            !it.name.equals("draft", ignoreCase = true) &&
                            (!canResetContextNow || (!it.name.equals("new", ignoreCase = true) && !it.name.equals("clear", ignoreCase = true))) &&
                            it.name.contains(query, ignoreCase = true)
                    }
                    .take(6)
                    .map { "/${it.name}" to it.description.orEmpty() }
                (builtIn + native).take(6)
            }
            lastWord.startsWith("$") -> skills
                .filter { it.name.contains(lastWord.drop(1), ignoreCase = true) }
                .take(6)
                .map { "\$${it.name}" to it.description.orEmpty() }
            else -> emptyList()
        }
    }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .background(colors.canvas)
            .navigationBarsPadding()
            .imePadding()
            .padding(horizontal = 12.dp, vertical = 8.dp),
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        // Slash / Skill suggestion strip
        if (suggestions.isNotEmpty()) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .horizontalScroll(rememberScrollState()),
                horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                suggestions.forEach { (token, _) ->
                    Text(
                        text = token,
                        fontSize = 12.sp,
                        color = colors.inkPrimary,
                        modifier = Modifier
                            .clip(RoundedCornerShape(10.dp))
                            .background(colors.surface)
                            .border(0.5.dp, colors.hairlineStrong, RoundedCornerShape(10.dp))
                            .iosPressClickable {
                                if (token == "/draft" && editingSentRun == null) {
                                    LeverHaptics.light(view)
                                    val stripped = text.dropLast(lastWord.length).trim()
                                    if (stripped.isNotEmpty()) {
                                        saveCurrentInputDraft(stripped)
                                    } else {
                                        text = ""
                                        persistDraftNow(nextText = "")
                                        openDraftsSheet()
                                    }
                                } else if ((token == "/new" || token == "/clear") && canResetContextNow && !resetContextBusy) {
                                    LeverHaptics.light(view)
                                    val stripped = text.dropLast(lastWord.length).trim()
                                    text = stripped
                                    persistDraftNow(nextText = stripped)
                                    onResetContext?.invoke(if (token == "/clear") "clear" else "summary")
                                } else if (token == "/side" && (canSideNow || sideMode)) {
                                    LeverHaptics.light(view)
                                    val stripped = text.dropLast(lastWord.length)
                                    if (sideMode) {
                                        sideModeEnabled = false
                                        text = stripped
                                        persistDraftNow(nextText = stripped, nextSide = false)
                                    } else {
                                        sideModeEnabled = true
                                        text = stripped
                                        persistDraftNow(nextText = stripped, nextSide = true)
                                    }
                                    runCatching { focusRequester.requestFocus() }
                                } else {
                                    val prefix = text.dropLast(lastWord.length)
                                    text = "$prefix$token "
                                    persistDraftNow(nextText = text)
                                }
                            }
                            .padding(horizontal = 10.dp, vertical = 5.dp),
                    )
                }
            }
        }

        // Uploaded, Pending Attachments & Reference Chips Strip
        if (attachments.isNotEmpty() || pendingUploads.isNotEmpty() || references.isNotEmpty()) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .horizontalScroll(rememberScrollState()),
                horizontalArrangement = Arrangement.spacedBy(6.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                references.forEach { ref ->
                    Row(
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(4.dp),
                        modifier = Modifier
                            .clip(RoundedCornerShape(10.dp))
                            .background(colors.surface)
                            .border(0.5.dp, colors.hairline, RoundedCornerShape(10.dp))
                            .iosPressClickable {
                                if (ref.kind == "terminalOutput" && ref.terminal != null) {
                                    previewTerminalRef = ref
                                }
                            }
                            .padding(horizontal = 8.dp, vertical = 5.dp),
                    ) {
                        Icon(
                            imageVector = when (ref.kind) {
                                "terminalOutput" -> Icons.Outlined.Terminal
                                "secret" -> if (ref.secret?.source == "1password") Icons.Outlined.Key else Icons.Outlined.Lock
                                else -> Icons.Outlined.AlternateEmail
                            },
                            contentDescription = null,
                            tint = colors.inkSecondary,
                            modifier = Modifier.size(13.dp),
                        )
                        Text(
                            text = if (ref.kind == "terminalOutput" || ref.kind == "secret") ref.name else "@${ref.name}",
                            fontSize = 12.sp,
                            fontFamily = if (ref.kind == "secret") MonoCodeFamily else null,
                            color = colors.inkPrimary,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                            modifier = Modifier.widthIn(max = 140.dp),
                        )
                        if (ref.terminal?.sensitiveHint == true) {
                            Icon(
                                imageVector = Icons.Outlined.WarningAmber,
                                contentDescription = L("可能包含敏感凭据", "May contain credentials"),
                                tint = colors.approvalAmber,
                                modifier = Modifier.size(13.dp),
                            )
                        }
                        Icon(
                            Icons.Outlined.Close,
                            contentDescription = L("移除", "Remove"),
                            tint = colors.inkTertiary,
                            modifier = Modifier
                                .size(14.dp)
                                .iosPressClickable {
                                    references = references.filterNot { it.stableId == ref.stableId }
                                    persistDraftNow(nextRefs = references)
                                    if (ref.kind == "secret" && !ref.refId.isNullOrBlank()) {
                                        scope.launch { store.revokeStagedSecret(deviceId, ref.refId) }
                                    }
                                },
                        )
                    }
                }
                attachments.forEach { att ->
                    Row(
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(4.dp),
                        modifier = Modifier
                            .clip(RoundedCornerShape(10.dp))
                            .background(colors.surface)
                            .border(0.5.dp, colors.hairline, RoundedCornerShape(10.dp))
                            .padding(horizontal = 8.dp, vertical = 5.dp),
                    ) {
                        Icon(
                            when {
                                att.isImage -> Icons.Outlined.Image
                                att.isVideo -> Icons.Outlined.Videocam
                                else -> Icons.Outlined.AttachFile
                            },
                            contentDescription = null,
                            tint = colors.inkSecondary,
                            modifier = Modifier.size(13.dp),
                        )
                        Text(
                            att.name,
                            fontSize = 12.sp,
                            color = colors.inkPrimary,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                            modifier = Modifier.widthIn(max = 120.dp),
                        )
                        Icon(
                            Icons.Outlined.Close,
                            contentDescription = L("移除", "Remove"),
                            tint = colors.inkTertiary,
                            modifier = Modifier
                                .size(14.dp)
                                .iosPressClickable {
                                    attachments = attachments.filterNot { it.id == att.id }
                                    persistDraftNow(nextAtts = attachments)
                                    store.deleteAttachment(deviceId, att.id)
                                },
                        )
                    }
                }
                pendingUploads.forEach { item ->
                    Row(
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(5.dp),
                        modifier = Modifier
                            .clip(RoundedCornerShape(10.dp))
                            .background(colors.surface)
                            .border(
                                0.5.dp,
                                if (item.error != null) colors.unreadRed.copy(alpha = 0.5f) else colors.hairline,
                                RoundedCornerShape(10.dp),
                            )
                            .padding(horizontal = 8.dp, vertical = 5.dp),
                    ) {
                        if (item.error == null) {
                            CircularProgressIndicator(
                                modifier = Modifier.size(13.dp),
                                strokeWidth = 1.6.dp,
                                color = colors.inkSecondary,
                            )
                        } else {
                            Icon(
                                when {
                                    item.isImage -> Icons.Outlined.Image
                                    item.isVideo -> Icons.Outlined.Videocam
                                    else -> Icons.Outlined.AttachFile
                                },
                                contentDescription = null,
                                tint = colors.unreadRed,
                                modifier = Modifier.size(13.dp),
                            )
                        }
                        Text(
                            text = item.fileName,
                            fontSize = 12.sp,
                            color = colors.inkPrimary,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                            modifier = Modifier.widthIn(max = 96.dp),
                        )
                        val statusText = when {
                            item.error != null -> L("失败", "Failed")
                            item.progress != null -> "${(item.progress * 100f).roundToInt()}%"
                            else -> "…"
                        }
                        Text(
                            text = statusText,
                            fontSize = 10.5.sp,
                            color = if (item.error != null) colors.unreadRed else colors.inkTertiary,
                        )
                        if (item.error != null && item.filePath != null) {
                            Icon(
                                Icons.Outlined.Refresh,
                                contentDescription = L("重试", "Retry"),
                                tint = colors.inkSecondary,
                                modifier = Modifier
                                    .size(14.dp)
                                    .iosPressClickable {
                                        val budgetErr = checkAttachmentBudget(item.fileSize, item.isImage, item.id)
                                        if (budgetErr != null) {
                                            store.showBanner(budgetErr)
                                        } else {
                                            launchPendingUpload(item)
                                        }
                                    },
                            )
                        }
                        Icon(
                            Icons.Outlined.Close,
                            contentDescription = if (item.error == null) L("取消上传", "Cancel upload") else L("移除", "Remove"),
                            tint = colors.inkTertiary,
                            modifier = Modifier
                                .size(14.dp)
                                .iosPressClickable { cancelOrRemovePending(item.id) },
                        )
                    }
                }
            }
        }

        // Main Composer Card
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .clip(RoundedCornerShape(20.dp))
                .background(colors.surface)
                .border(0.5.dp, colors.hairlineStrong, RoundedCornerShape(20.dp))
                .padding(horizontal = 12.dp, vertical = 10.dp),
            verticalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            if (sideMode) {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.SpaceBetween,
                ) {
                    Row(
                        modifier = Modifier.weight(1f),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(5.dp),
                    ) {
                        Icon(
                            imageVector = Icons.AutoMirrored.Outlined.CallSplit,
                            contentDescription = null,
                            tint = colors.inkPrimary,
                            modifier = Modifier.size(13.dp),
                        )
                        Text(
                            text = if (sideSourceIsTopic) {
                                L("基于当前话题分支新话题", "Branching a new Topic from this Topic")
                            } else {
                                L("基于当前对话分支新话题", "Branching a new Topic from this Chat")
                            },
                            fontSize = 12.sp,
                            fontWeight = FontWeight.SemiBold,
                            color = colors.inkPrimary,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                        )
                    }
                    Text(
                        text = L("取消", "Cancel"),
                        fontSize = 12.sp,
                        fontWeight = FontWeight.Medium,
                        color = colors.inkSecondary,
                        modifier = Modifier
                            .clip(RoundedCornerShape(8.dp))
                            .iosPressClickable {
                                LeverHaptics.light(view)
                                cancelSideMode()
                            }
                            .padding(horizontal = 4.dp, vertical = 2.dp),
                    )
                }
            } else if (!isChatComposer && isLaunchingNewTopic && onToggleNewTopic != null) {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.SpaceBetween,
                ) {
                    Row(
                        modifier = Modifier.weight(1f),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(5.dp),
                    ) {
                        Icon(
                            imageVector = Icons.Outlined.Forum,
                            contentDescription = null,
                            tint = colors.inkPrimary,
                            modifier = Modifier.size(13.dp),
                        )
                        Text(
                            text = L("新建话题", "New Topic"),
                            fontSize = 12.sp,
                            fontWeight = FontWeight.SemiBold,
                            color = colors.inkPrimary,
                        )
                        val targetAgent = newTopicAgentName?.trim().orEmpty()
                        if (targetAgent.isNotEmpty()) {
                            Text(
                                text = "· $targetAgent",
                                fontSize = 12.sp,
                                color = colors.inkSecondary,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis,
                            )
                        }
                    }
                    Text(
                        text = L("取消", "Cancel"),
                        fontSize = 12.sp,
                        fontWeight = FontWeight.Medium,
                        color = colors.inkSecondary,
                        modifier = Modifier
                            .clip(RoundedCornerShape(8.dp))
                            .iosPressClickable {
                                LeverHaptics.light(view)
                                onToggleNewTopic()
                            }
                            .padding(horizontal = 4.dp, vertical = 2.dp),
                    )
                }
            }

            if (editingSentRun != null && onCancelEditSent != null) {
                EditingSentBanner(
                    onCancel = {
                        text = ""
                        onCancelEditSent()
                    },
                )
            }
            if (quotedMessage != null && onClearQuote != null) {
                QuotedMessageBanner(
                    quote = quotedMessage,
                    onRemove = onClearQuote,
                )
            }

            Box(modifier = Modifier.fillMaxWidth().heightIn(min = 24.dp, max = 140.dp)) {
                if (text.isEmpty()) {
                    Text(
                        text = when {
                            sideMode -> L("基于当前上下文另起话题提问…", "Ask a side question with this context…")
                            isChatComposer && composeNewTopic -> L("发起新话题，或输入 / 命令…", "Start a new topic, or type / for commands…")
                            !isChatComposer && isLaunchingNewTopic -> L("发起新话题，或输入 / 命令…", "Start a new topic, or type / for commands…")
                            !isChatComposer -> L("继续回复此话题…", "Reply to this topic…")
                            else -> L("输入消息…", "Type a message…")
                        },
                        color = colors.inkTertiary,
                        fontSize = 15.sp,
                    )
                }
                BasicTextField(
                    value = text,
                    onValueChange = {
                        text = it
                        persistDraftNow(nextText = it)
                    },
                    textStyle = TextStyle(color = colors.inkPrimary, fontSize = 15.sp, lineHeight = 21.sp),
                    cursorBrush = SolidColor(colors.inkPrimary),
                    maxLines = 6,
                    modifier = Modifier
                        .fillMaxWidth()
                        .focusRequester(focusRequester),
                )
            }

            // Bottom Action Toolbar
            Row(
                modifier = Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.SpaceBetween,
            ) {
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                    modifier = Modifier.weight(1f).horizontalScroll(rememberScrollState()),
                ) {
                    // Photo & File pickers
                    IconButton(
                        onClick = {
                            LeverHaptics.light(view)
                            photoPicker.launch(PickVisualMediaRequest(ActivityResultContracts.PickVisualMedia.ImageAndVideo))
                        },
                        modifier = Modifier.size(30.dp),
                    ) {
                        Icon(Icons.Outlined.PhotoLibrary, contentDescription = L("相册", "Photos"), tint = colors.inkSecondary, modifier = Modifier.size(18.dp))
                    }
                    IconButton(
                        onClick = {
                            LeverHaptics.light(view)
                            filePicker.launch("*/*")
                        },
                        modifier = Modifier.size(30.dp),
                    ) {
                        Icon(Icons.Outlined.AttachFile, contentDescription = L("文件", "Files"), tint = colors.inkSecondary, modifier = Modifier.size(18.dp))
                    }
                    IconButton(
                        onClick = {
                            LeverHaptics.light(view)
                            secretSource = "inline"
                            secretNameInput = ""
                            secretValueInput = ""
                            showSecretValue = false
                            secretError = null
                            showAddSecretDialog = true
                        },
                        modifier = Modifier.size(30.dp),
                    ) {
                        Icon(Icons.Outlined.Lock, contentDescription = L("安全传入密钥（不存历史）", "Pass Secret Privately"), tint = colors.inkSecondary, modifier = Modifier.size(17.dp))
                    }

                    if (canResetContextNow) {
                        Box {
                            IconButton(
                                enabled = !resetContextBusy,
                                onClick = {
                                    LeverHaptics.light(view)
                                    showContextResetMenu = true
                                },
                                modifier = Modifier.size(30.dp),
                            ) {
                                if (resetContextBusy) {
                                    CircularProgressIndicator(
                                        modifier = Modifier.size(14.dp),
                                        strokeWidth = 1.6.dp,
                                        color = colors.inkSecondary,
                                    )
                                } else {
                                    Icon(
                                        Icons.Outlined.AutoAwesome,
                                        contentDescription = L("整理上下文 (/new)", "Reset Context (/new)"),
                                        tint = colors.inkSecondary,
                                        modifier = Modifier.size(17.dp),
                                    )
                                }
                            }
                            DropdownMenu(
                                expanded = showContextResetMenu,
                                containerColor = colors.surface,
                                onDismissRequest = { showContextResetMenu = false },
                            ) {
                                DropdownMenuItem(
                                    text = {
                                        Column {
                                            Text(L("整理并重置上下文 (/new)", "Summarize & reset context (/new)"), color = colors.inkPrimary, fontSize = 13.5.sp)
                                            Text(L("提炼承接要点，上方记录完整保留", "Carry over key points, keep messages above"), color = colors.inkTertiary, fontSize = 11.sp)
                                        }
                                    },
                                    leadingIcon = {
                                        Icon(Icons.Outlined.AutoAwesome, contentDescription = null, tint = colors.inkSecondary, modifier = Modifier.size(17.dp))
                                    },
                                    onClick = {
                                        showContextResetMenu = false
                                        onResetContext?.invoke("summary")
                                    },
                                )
                                DropdownMenuItem(
                                    text = {
                                        Column {
                                            Text(L("清空上下文 (/clear)", "Clear context (/clear)"), color = colors.inkPrimary, fontSize = 13.5.sp)
                                            Text(L("不带入上文，直接从新起点继续", "Start fresh without carrying over context"), color = colors.inkTertiary, fontSize = 11.sp)
                                        }
                                    },
                                    leadingIcon = {
                                        Icon(Icons.Outlined.CleaningServices, contentDescription = null, tint = colors.inkSecondary, modifier = Modifier.size(17.dp))
                                    },
                                    onClick = {
                                        showContextResetMenu = false
                                        onResetContext?.invoke("clear")
                                    },
                                )
                            }
                        }
                    }

                    // New Topic vs Main Chat Toggle (only in single-chat ChatDetailScreen)
                    if (isChatComposer && !newSessionOnly && !sideMode) {
                        Row(
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(3.dp),
                            modifier = Modifier
                                .clip(RoundedCornerShape(12.dp))
                                .background(if (composeNewTopic) colors.surfacePill else colors.surfaceInset)
                                .iosPressClickable {
                                    LeverHaptics.light(view)
                                    composeNewTopic = !composeNewTopic
                                    persistDraftNow(nextNewTopic = composeNewTopic)
                                }
                                .padding(horizontal = 8.dp, vertical = 4.dp),
                        ) {
                            Icon(
                                imageVector = if (composeNewTopic) Icons.Outlined.Forum else Icons.Outlined.ChatBubbleOutline,
                                contentDescription = null,
                                tint = colors.inkPrimary,
                                modifier = Modifier.size(13.dp),
                            )
                            Text(
                                text = if (composeNewTopic) L("新话题", "New Topic") else L("主对话", "Main Chat"),
                                fontSize = 11.5.sp,
                                fontWeight = FontWeight.Medium,
                                color = colors.inkPrimary,
                            )
                        }
                    } else if (onToggleNewTopic != null && !sideMode) {
                        // In-place New Topic Toggle inside TopicDetailScreen (Desktop & iOS parity)
                        Row(
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(4.dp),
                            modifier = Modifier
                                .clip(RoundedCornerShape(12.dp))
                                .background(if (isLaunchingNewTopic) colors.userBubbleBg else colors.surfaceInset)
                                .iosPressClickable {
                                    LeverHaptics.light(view)
                                    onToggleNewTopic()
                                }
                                .padding(horizontal = 8.dp, vertical = 4.dp),
                        ) {
                            Icon(
                                imageVector = Icons.Outlined.Forum,
                                contentDescription = null,
                                tint = if (isLaunchingNewTopic) colors.userBubbleInk else colors.inkSecondary,
                                modifier = Modifier.size(13.dp),
                            )
                            Text(
                                text = L("新话题", "New Topic"),
                                fontSize = 11.5.sp,
                                fontWeight = if (isLaunchingNewTopic) FontWeight.SemiBold else FontWeight.Medium,
                                color = if (isLaunchingNewTopic) colors.userBubbleInk else colors.inkPrimary,
                            )
                            if (hasOtherModeDraft) {
                                Box(
                                    modifier = Modifier
                                        .size(5.dp)
                                        .clip(CircleShape)
                                        .background(
                                            if (isLaunchingNewTopic) colors.userBubbleInk.copy(alpha = 0.85f)
                                            else colors.inkSecondary,
                                        ),
                                )
                            }
                        }
                    }

                    // Follow-up Steer vs Queue toggle when active run supports steering
                    val showSteerToggle = activeRun != null &&
                        activeRun.canSteer == true &&
                        !(isChatComposer && composeNewTopic) &&
                        !isLaunchingNewTopic &&
                        !sideMode &&
                        editingSentRun == null
                    if (showSteerToggle) {
                        Row(
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(3.dp),
                            modifier = Modifier
                                .clip(RoundedCornerShape(12.dp))
                                .background(if (preferSteer) colors.userBubbleBg else colors.surfaceInset)
                                .iosPressClickable {
                                    LeverHaptics.light(view)
                                    preferSteer = !preferSteer
                                }
                                .padding(horizontal = 8.dp, vertical = 4.dp),
                        ) {
                            Text(
                                text = if (preferSteer) L("插话", "Steer") else L("排队", "Queue"),
                                fontSize = 11.5.sp,
                                fontWeight = FontWeight.Medium,
                                color = if (preferSteer) colors.userBubbleInk else colors.inkPrimary,
                            )
                        }
                    }

                    // Model / Effort / Permission Pill
                    Row(
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(3.dp),
                        modifier = Modifier
                            .clip(RoundedCornerShape(12.dp))
                            .background(colors.surfaceInset)
                            .iosPressClickable {
                                LeverHaptics.light(view)
                                showModelSheet = true
                            }
                            .padding(horizontal = 8.dp, vertical = 4.dp),
                    ) {
                        Text(
                            text = modelLabel,
                            fontSize = 11.5.sp,
                            color = colors.inkSecondary,
                            maxLines = 1,
                        )
                        Icon(Icons.Outlined.KeyboardArrowDown, contentDescription = null, tint = colors.inkTertiary, modifier = Modifier.size(14.dp))
                    }
                }

                Spacer(Modifier.width(8.dp))

                val canSend = (bareSecretCommand || bareDraftCommand || bareResetMode != null || bareSideCommand || effectiveText.trim().isNotEmpty() || attachments.isNotEmpty() || references.isNotEmpty() || quotedMessage != null) && !hasActiveUpload && !resetContextBusy
                val hideStopForBackgroundDock = activeRun?.isBackgroundWaiting == true && activeRun.canFinishWaiting == true
                if (!canSend && !hasActiveUpload && !sideMode && activeRun != null && !hideStopForBackgroundDock && onStopActiveRun != null) {
                    Box(
                        contentAlignment = Alignment.Center,
                        modifier = Modifier
                            .size(34.dp)
                            .clip(CircleShape)
                            .background(colors.unreadRed)
                            .iosPressClickable {
                                LeverHaptics.reject(view)
                                onStopActiveRun()
                            },
                    ) {
                        Icon(Icons.Outlined.Stop, contentDescription = L("停止", "Stop"), tint = androidx.compose.ui.graphics.Color.White, modifier = Modifier.size(18.dp))
                    }
                } else {
                    Box {
                        Box(
                            contentAlignment = Alignment.Center,
                            modifier = Modifier
                                .size(34.dp)
                                .clip(CircleShape)
                                .background(if (canSend) colors.userBubbleBg else colors.surfaceInset)
                                .combinedClickable(
                                    enabled = canSend || editingSentRun == null,
                                    onLongClick = {
                                        if (editingSentRun == null) {
                                            LeverHaptics.light(view)
                                            showSendContextMenu = true
                                        }
                                    },
                                    onClick = {
                                        if (!canSend) return@combinedClickable
                                        if (bareSecretCommand) {
                                            LeverHaptics.light(view)
                                            text = ""
                                            persistDraftNow(nextText = "")
                                            secretSource = "inline"
                                            secretNameInput = ""
                                            secretValueInput = ""
                                            showSecretValue = false
                                            secretError = null
                                            showAddSecretDialog = true
                                            return@combinedClickable
                                        }
                                        if (bareDraftCommand) {
                                            LeverHaptics.light(view)
                                            text = ""
                                            persistDraftNow(nextText = "")
                                            openDraftsSheet()
                                            return@combinedClickable
                                        }
                                        if (bareResetMode != null) {
                                            LeverHaptics.light(view)
                                            text = ""
                                            store.saveDraft(draftKey, ComposerDraft(composeNewTopic = composeNewTopic))
                                            onResetContext?.invoke(bareResetMode)
                                            return@combinedClickable
                                        }
                                        if (bareSideCommand) {
                                            LeverHaptics.light(view)
                                            sideModeEnabled = true
                                            text = ""
                                            persistDraftNow(nextText = "", nextSide = true)
                                            runCatching { focusRequester.requestFocus() }
                                            return@combinedClickable
                                        }
                                        LeverHaptics.confirm(view)
                                        val sel = ModelSelection(
                                            provider = selectedProviderId,
                                            model = selectedModelId,
                                            effort = selectedEffort,
                                            speed = selectedSpeed,
                                            permission = selectedPermission?.takeIf { it.isNotBlank() },
                                        )
                                        val sideCallback = if (sideMode) onSendSide else null
                                        val payloadText = if (sideCallback != null) effectiveText else text
                                        val payloadAtts = attachments
                                        val payloadRefs = references
                                        val consumedDraft = sourceNoteDraft
                                        text = ""
                                        sourceNoteDraft = null
                                        sideModeEnabled = false
                                        attachments = emptyList()
                                        references = emptyList()
                                        store.saveDraft(draftKey, ComposerDraft(composeNewTopic = composeNewTopic))
                                        if (consumedDraft != null) {
                                            scope.launch {
                                                store.worksStore.removeInputDraft(deviceId, consumedDraft.first, consumedDraft.second)
                                            }
                                        }
                                        if (sideCallback != null) {
                                            sideCallback.invoke(payloadText, payloadAtts, payloadRefs, sel)
                                            return@combinedClickable
                                        }
                                        val useFollowUp = activeRun != null &&
                                            !(isChatComposer && composeNewTopic) &&
                                            !isLaunchingNewTopic &&
                                            editingSentRun == null
                                        if (onSendWithDelivery != null) {
                                            val delivery = when {
                                                !useFollowUp -> null
                                                activeRun?.canSteer == true && preferSteer -> "steer"
                                                else -> "queue"
                                            }
                                            val steerId = if (delivery == "steer") activeRun?.id else null
                                            onSendWithDelivery(payloadText, composeNewTopic, payloadAtts, payloadRefs, sel, delivery, steerId)
                                        } else {
                                            onSend(payloadText, composeNewTopic, payloadAtts, payloadRefs, sel)
                                        }
                                    },
                                ),
                        ) {
                            Icon(
                                imageVector = Icons.Outlined.ArrowUpward,
                                contentDescription = L("发送", "Send"),
                                tint = if (canSend) colors.userBubbleInk else colors.inkTertiary,
                                modifier = Modifier.size(18.dp),
                            )
                        }
                        DropdownMenu(
                            expanded = showSendContextMenu,
                            onDismissRequest = { showSendContextMenu = false },
                            containerColor = colors.surface,
                        ) {
                            if (effectiveText.trim().isNotEmpty()) {
                                DropdownMenuItem(
                                    text = { Text(L("存为草稿到笔记", "Save Draft to Notes"), color = colors.inkPrimary) },
                                    onClick = {
                                        showSendContextMenu = false
                                        saveCurrentInputDraft()
                                    },
                                )
                            }
                            DropdownMenuItem(
                                text = { Text(L("调出笔记草稿…", "Recall Note Draft…"), color = colors.inkPrimary) },
                                onClick = {
                                    showSendContextMenu = false
                                    openDraftsSheet()
                                },
                            )
                        }
                    }
                }
            }
        }
    }

    if (showAddSecretDialog) {
        AlertDialog(
            onDismissRequest = { if (!secretSubmitting) showAddSecretDialog = false },
            containerColor = colors.surface,
            title = {
                Text(
                    text = L("添加安全凭据", "Add Secret"),
                    fontSize = 16.sp,
                    fontWeight = FontWeight.SemiBold,
                    color = colors.inkPrimary,
                )
            },
            text = {
                Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                    Text(
                        text = L("直传宿主机并仅写入 0600 临时文件（24 小时清理），不会以明文保存在聊天历史或离线缓存中。", "Uploaded directly to the host as an owner-only 0600 file (24h TTL). Never saved in chat history or offline cache."),
                        fontSize = 12.sp,
                        color = colors.inkSecondary,
                    )
                    if (secretOnePasswordEnabled) {
                        Row(
                            horizontalArrangement = Arrangement.spacedBy(6.dp),
                            modifier = Modifier.fillMaxWidth(),
                        ) {
                            listOf("inline" to L("输入密文", "Value"), "1password" to "1Password").forEach { (key, label) ->
                                val selected = secretSource == key
                                Box(
                                    contentAlignment = Alignment.Center,
                                    modifier = Modifier
                                        .weight(1f)
                                        .clip(RoundedCornerShape(8.dp))
                                        .background(if (selected) colors.userBubbleBg else colors.surfaceInset)
                                        .iosPressClickable {
                                            secretSource = key
                                            secretError = null
                                        }
                                        .padding(vertical = 7.dp),
                                ) {
                                    Text(
                                        text = label,
                                        fontSize = 12.5.sp,
                                        fontWeight = FontWeight.Medium,
                                        color = if (selected) colors.userBubbleInk else colors.inkPrimary,
                                    )
                                }
                            }
                        }
                    }
                    OutlinedTextField(
                        value = secretValueInput,
                        onValueChange = {
                            secretValueInput = it
                            if (secretError != null) secretError = null
                        },
                        label = {
                            Text(
                                if (secretSource == "1password") L("1Password 引用", "1Password reference")
                                else L("凭据值", "Secret value"),
                            )
                        },
                        placeholder = {
                            Text(
                                if (secretSource == "1password") "op://Vault/Item/field"
                                else L("粘贴 API Key、Token 或密码", "Paste API key, token, or password"),
                            )
                        },
                        singleLine = true,
                        visualTransformation = if (secretSource == "1password" || showSecretValue) VisualTransformation.None else PasswordVisualTransformation(),
                        trailingIcon = if (secretSource == "inline") {
                            {
                                IconButton(onClick = { showSecretValue = !showSecretValue }) {
                                    Icon(
                                        imageVector = if (showSecretValue) Icons.Outlined.VisibilityOff else Icons.Outlined.Visibility,
                                        contentDescription = null,
                                        tint = colors.inkSecondary,
                                    )
                                }
                            }
                        } else null,
                        modifier = Modifier.fillMaxWidth(),
                    )
                    OutlinedTextField(
                        value = secretNameInput,
                        onValueChange = { secretNameInput = it },
                        label = { Text(L("标签名称（可选）", "Label (optional)")) },
                        placeholder = { Text("OPENAI_API_KEY") },
                        singleLine = true,
                        modifier = Modifier.fillMaxWidth(),
                    )
                    if (!secretError.isNullOrBlank()) {
                        Text(
                            text = secretError!!,
                            fontSize = 12.sp,
                            color = colors.unreadRed,
                        )
                    }
                }
            },
            confirmButton = {
                TextButton(
                    enabled = !secretSubmitting && secretValueInput.trim().isNotEmpty(),
                    onClick = {
                        val trimmed = secretValueInput.trim()
                        val effectiveSource = if (secretSource == "1password" || trimmed.startsWith("op://")) "1password" else "inline"
                        secretSubmitting = true
                        secretError = null
                        scope.launch {
                            val res = store.createEphemeralSecret(
                                deviceId = deviceId,
                                chatId = chatId,
                                sessionId = if (isChatComposer || isLaunchingNewTopic) null else draftKey.substringAfterLast(':').takeIf { it.isNotBlank() },
                                name = secretNameInput.trim().takeIf { it.isNotEmpty() },
                                source = effectiveSource,
                                value = if (effectiveSource == "1password") trimmed else secretValueInput,
                            )
                            secretSubmitting = false
                            res.onSuccess { ref ->
                                LeverHaptics.confirm(view)
                                references = references + ref
                                persistDraftNow(nextRefs = references)
                                showAddSecretDialog = false
                            }.onFailure { err ->
                                secretError = err.message ?: L("添加失败", "Failed to attach secret")
                            }
                        }
                    },
                ) {
                    Text(
                        text = if (secretSubmitting) L("上传中…", "Adding…") else L("添加", "Add"),
                        color = colors.inkPrimary,
                        fontWeight = FontWeight.SemiBold,
                    )
                }
            },
            dismissButton = {
                TextButton(
                    enabled = !secretSubmitting,
                    onClick = { showAddSecretDialog = false },
                ) {
                    Text(L("取消", "Cancel"), color = colors.inkSecondary)
                }
            },
        )
    }

    if (showDraftsSheet) {
        ModalBottomSheet(
            onDismissRequest = { showDraftsSheet = false },
            containerColor = colors.surface,
        ) {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .navigationBarsPadding()
                    .padding(horizontal = 16.dp, vertical = 8.dp),
                verticalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                Text(
                    text = L("笔记草稿", "Note Drafts"),
                    style = MaterialTheme.typography.titleMedium,
                    color = colors.inkPrimary,
                )
                OutlinedTextField(
                    value = draftSearchQuery,
                    onValueChange = { draftSearchQuery = it },
                    placeholder = { Text(L("搜索已存草稿…", "Search saved drafts…")) },
                    singleLine = true,
                    modifier = Modifier.fillMaxWidth(),
                )
                val qTokens = draftSearchQuery.trim().lowercase().split(Regex("\\s+")).filter { it.isNotEmpty() }
                val filtered = if (qTokens.isEmpty()) {
                    draftSheetItems
                } else {
                    draftSheetItems.filter { item ->
                        val hay = item.searchText.lowercase()
                        qTokens.all { hay.contains(it) }
                    }
                }
                if (filtered.isEmpty()) {
                    Text(
                        text = if (qTokens.isEmpty()) {
                            L("暂无已存草稿。输入内容后输入 /draft 或长按发送按钮可保存到笔记。", "No saved drafts yet. Type /draft or long-press Send to save input to Notes.")
                        } else {
                            L("没有匹配的草稿。", "No matching drafts.")
                        },
                        fontSize = 13.sp,
                        color = colors.inkTertiary,
                        modifier = Modifier.padding(vertical = 20.dp),
                    )
                } else {
                    Column(
                        modifier = Modifier
                            .fillMaxWidth()
                            .heightIn(max = 360.dp)
                            .verticalScroll(rememberScrollState()),
                        verticalArrangement = Arrangement.spacedBy(8.dp),
                    ) {
                        filtered.forEach { item ->
                            Row(
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(8.dp),
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .clip(RoundedCornerShape(12.dp))
                                    .background(colors.surfaceInset)
                                    .iosPressClickable {
                                        LeverHaptics.light(view)
                                        val nextText = if (text.isBlank()) {
                                            item.bodyMarkdown
                                        } else if (text.endsWith("\n")) {
                                            text + item.bodyMarkdown
                                        } else {
                                            text + "\n" + item.bodyMarkdown
                                        }
                                        text = nextText
                                        if (!draftSheetNoteId.isNullOrBlank()) {
                                            sourceNoteDraft = draftSheetNoteId!! to item.rawSection
                                        }
                                        persistDraftNow(nextText = nextText)
                                        showDraftsSheet = false
                                        runCatching { focusRequester.requestFocus() }
                                    }
                                    .padding(horizontal = 12.dp, vertical = 10.dp),
                            ) {
                                Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(3.dp)) {
                                    Text(
                                        text = item.preview,
                                        fontSize = 14.sp,
                                        fontWeight = FontWeight.Medium,
                                        color = colors.inkPrimary,
                                        maxLines = 2,
                                        overflow = TextOverflow.Ellipsis,
                                    )
                                    val meta = listOfNotNull(
                                        item.sessionLabel?.takeIf { it.isNotBlank() } ?: item.agentLabel?.takeIf { it.isNotBlank() },
                                        item.timestampLabel?.takeIf { it.isNotBlank() },
                                    ).joinToString(" · ")
                                    if (meta.isNotEmpty()) {
                                        Text(
                                            text = meta,
                                            fontSize = 11.5.sp,
                                            color = colors.inkTertiary,
                                            maxLines = 1,
                                            overflow = TextOverflow.Ellipsis,
                                        )
                                    }
                                }
                                IconButton(
                                    onClick = {
                                        val nid = draftSheetNoteId ?: return@IconButton
                                        LeverHaptics.light(view)
                                        draftSheetItems = draftSheetItems.filterNot { it.id == item.id }
                                        scope.launch {
                                            store.worksStore.removeInputDraft(deviceId, nid, item.rawSection)
                                        }
                                    },
                                    modifier = Modifier.size(28.dp),
                                ) {
                                    Icon(
                                        imageVector = Icons.Outlined.DeleteOutline,
                                        contentDescription = L("删除草稿", "Delete draft"),
                                        tint = colors.inkTertiary,
                                        modifier = Modifier.size(17.dp),
                                    )
                                }
                            }
                        }
                    }
                }
                Spacer(Modifier.height(8.dp))
            }
        }
    }

    if (previewTerminalRef?.terminal != null) {
        val ref = previewTerminalRef!!
        val snippet = ref.terminal!!
        AlertDialog(
            onDismissRequest = { previewTerminalRef = null },
            containerColor = colors.surface,
            title = {
                Text(
                    text = snippet.command ?: ref.name,
                    fontSize = 15.sp,
                    fontWeight = FontWeight.SemiBold,
                    color = colors.inkPrimary,
                    maxLines = 2,
                    overflow = TextOverflow.Ellipsis,
                )
            },
            text = {
                Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    if (!snippet.cwd.isNullOrEmpty()) {
                        Text(
                            text = snippet.cwd,
                            fontSize = 11.sp,
                            fontFamily = MonoCodeFamily,
                            color = colors.inkSecondary,
                            maxLines = 2,
                            overflow = TextOverflow.Ellipsis,
                        )
                    }
                    if (snippet.sensitiveHint == true) {
                        Text(
                            text = L("捕获内容中可能包含令牌或密钥，发送前请确认；关闭后可点击胶囊上的 × 移除。", "Captured output may include a token or secret. Review before sending, or tap × on the chip to remove it."),
                            fontSize = 11.5.sp,
                            color = colors.approvalAmber,
                        )
                    }
                    Box(
                        modifier = Modifier
                            .fillMaxWidth()
                            .heightIn(max = 260.dp)
                            .clip(RoundedCornerShape(10.dp))
                            .background(colors.canvas)
                            .border(0.5.dp, colors.hairline, RoundedCornerShape(10.dp))
                            .verticalScroll(rememberScrollState())
                            .padding(10.dp),
                    ) {
                        Text(
                            text = snippet.text,
                            fontSize = 11.5.sp,
                            fontFamily = MonoCodeFamily,
                            color = colors.inkPrimary,
                        )
                    }
                }
            },
            confirmButton = {
                TextButton(onClick = { previewTerminalRef = null }) {
                    Text(L("关闭", "Close"), color = colors.inkPrimary)
                }
            },
            dismissButton = {
                TextButton(
                    onClick = {
                        clipboard.setText(AnnotatedString(snippet.text))
                        previewTerminalRef = null
                    },
                ) {
                    Text(L("复制", "Copy"), color = colors.inkSecondary)
                }
            },
        )
    }

    if (showModelSheet) {
        var modelSearch by remember { mutableStateOf("") }
        var refreshingModels by remember { mutableStateOf(false) }
        var refreshError by remember { mutableStateOf<String?>(null) }

        LaunchedEffect(showModelSheet) {
            if (providers.isEmpty() && agentId.isNotBlank()) {
                store.fetchComposerMeta(deviceId, agentId)
            }
        }

        fun triggerRefresh() {
            if (refreshingModels) return
            val unavailable = store.modelRefreshUnavailableReason(deviceId)
            if (unavailable != null) {
                refreshError = unavailable
                return
            }
            refreshingModels = true
            refreshError = null
            val targetProvider = activeProvider?.id
            scope.launch {
                store.refreshComposerModels(deviceId, agentId, targetProvider)
                    .onSuccess { meta ->
                        val errs = meta.providerErrors.orEmpty()
                        if (errs.isNotEmpty()) {
                            refreshError = errs.values.joinToString(" · ")
                        } else {
                            LeverHaptics.light(view)
                            store.showBanner(L("已刷新模型列表", "Model list refreshed"))
                        }
                    }
                    .onFailure { err ->
                        refreshError = err.message ?: L("刷新模型列表失败", "Failed to refresh models")
                    }
                refreshingModels = false
            }
        }

        val uiState by store.state.collectAsState()
        val starredSet = remember(uiState.starredModelsByDevice, deviceId, selectedProviderId) {
            uiState.starredModelsByDevice[deviceId]?.get(selectedProviderId.orEmpty()).orEmpty().toSet()
        }
        val query = modelSearch.trim().lowercase()
        val allModels = activeProvider?.models.orEmpty()
        val filteredModels = remember(allModels, query, starredSet) {
            val matched = if (query.isEmpty()) {
                allModels
            } else {
                allModels.filter { m ->
                    m.displayName.lowercase().contains(query) ||
                        m.id.lowercase().contains(query) ||
                        (m.resolvedModel?.lowercase()?.contains(query) == true)
                }
            }
            matched.sortedByDescending { it.id in starredSet }
        }
        val refreshUnavailable = store.modelRefreshUnavailableReason(deviceId) != null

        ModalBottomSheet(
            onDismissRequest = { showModelSheet = false },
            containerColor = colors.surface,
            sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = true),
        ) {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(horizontal = 16.dp)
                    .padding(bottom = 28.dp),
                verticalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Text(L("模型与推理设置", "Model & Reasoning"), style = MaterialTheme.typography.titleMedium, color = colors.inkPrimary)
                    Box(
                        contentAlignment = Alignment.Center,
                        modifier = Modifier
                            .size(34.dp)
                            .clip(RoundedCornerShape(10.dp))
                            .background(colors.surfaceInset)
                            .iosPressClickable(enabled = !refreshingModels) {
                                LeverHaptics.light(view)
                                triggerRefresh()
                            },
                    ) {
                        if (refreshingModels) {
                            CircularProgressIndicator(
                                modifier = Modifier.size(16.dp),
                                strokeWidth = 1.8.dp,
                                color = colors.inkSecondary,
                            )
                        } else {
                            Icon(
                                Icons.Outlined.Refresh,
                                contentDescription = L("刷新模型列表", "Refresh model list"),
                                tint = if (refreshUnavailable) colors.inkTertiary else colors.inkSecondary,
                                modifier = Modifier.size(18.dp),
                            )
                        }
                    }
                }

                if (providers.size > 1) {
                    Row(
                        modifier = Modifier.horizontalScroll(rememberScrollState()),
                        horizontalArrangement = Arrangement.spacedBy(8.dp),
                    ) {
                        providers.forEach { p ->
                            val picked = p.id == selectedProviderId
                            Text(
                                text = p.name,
                                fontSize = 13.sp,
                                fontWeight = if (picked) FontWeight.SemiBold else FontWeight.Normal,
                                color = if (picked) colors.userBubbleInk else colors.inkPrimary,
                                modifier = Modifier
                                    .clip(RoundedCornerShape(10.dp))
                                    .background(if (picked) colors.userBubbleBg else colors.surfaceInset)
                                    .iosPressClickable {
                                        if (p.id != selectedProviderId) {
                                            selectedPermission = mapAndroidPermission(
                                                permission = selectedPermission,
                                                from = activeProvider,
                                                to = p,
                                            )
                                        }
                                        selectedProviderId = p.id
                                        selectedModelId = p.models?.firstOrNull()?.id
                                        refreshError = null
                                    }
                                    .padding(horizontal = 12.dp, vertical = 7.dp),
                            )
                        }
                    }
                }

                // Search bar
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(10.dp))
                        .background(colors.surfaceInset)
                        .padding(horizontal = 10.dp, vertical = 8.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    Icon(Icons.Outlined.Search, contentDescription = null, tint = colors.inkTertiary, modifier = Modifier.size(16.dp))
                    Box(modifier = Modifier.weight(1f)) {
                        if (modelSearch.isEmpty()) {
                            Text(L("搜索模型", "Search models"), fontSize = 14.sp, color = colors.inkTertiary)
                        }
                        BasicTextField(
                            value = modelSearch,
                            onValueChange = { modelSearch = it },
                            singleLine = true,
                            textStyle = TextStyle(color = colors.inkPrimary, fontSize = 14.sp),
                            cursorBrush = SolidColor(colors.inkPrimary),
                            modifier = Modifier.fillMaxWidth(),
                        )
                    }
                    if (modelSearch.isNotEmpty()) {
                        Icon(
                            Icons.Outlined.Close,
                            contentDescription = L("清空", "Clear"),
                            tint = colors.inkTertiary,
                            modifier = Modifier
                                .size(16.dp)
                                .iosPressClickable { modelSearch = "" },
                        )
                    }
                }

                refreshError?.let { err ->
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(10.dp))
                            .background(colors.surfaceElevated)
                            .border(0.5.dp, colors.hairline, RoundedCornerShape(10.dp))
                            .padding(horizontal = 10.dp, vertical = 8.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(8.dp),
                    ) {
                        Icon(Icons.Outlined.ErrorOutline, contentDescription = null, tint = colors.approvalAmber, modifier = Modifier.size(16.dp))
                        Text(err, style = MaterialTheme.typography.bodySmall, color = colors.inkSecondary, modifier = Modifier.weight(1f))
                        if (!refreshUnavailable && !refreshingModels) {
                            Text(
                                text = L("重试", "Retry"),
                                fontSize = 12.sp,
                                fontWeight = FontWeight.SemiBold,
                                color = colors.inkPrimary,
                                modifier = Modifier.iosPressClickable { triggerRefresh() },
                            )
                        }
                        Icon(
                            Icons.Outlined.Close,
                            contentDescription = L("关闭", "Dismiss"),
                            tint = colors.inkTertiary,
                            modifier = Modifier
                                .size(15.dp)
                                .iosPressClickable { refreshError = null },
                        )
                    }
                }

                // Scrollable complete models list (no truncation)
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .heightIn(max = 300.dp)
                        .verticalScroll(rememberScrollState()),
                    verticalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    if (filteredModels.isEmpty()) {
                        Column(
                            modifier = Modifier
                                .fillMaxWidth()
                                .padding(vertical = 20.dp),
                            horizontalAlignment = Alignment.CenterHorizontally,
                            verticalArrangement = Arrangement.spacedBy(8.dp),
                        ) {
                            Text(
                                text = if (query.isEmpty()) L("暂未获取到模型列表", "No models available") else L("未找到匹配的模型", "No matching models"),
                                style = MaterialTheme.typography.bodySmall,
                                color = colors.inkTertiary,
                            )
                            if (query.isEmpty()) {
                                Row(
                                    verticalAlignment = Alignment.CenterVertically,
                                    horizontalArrangement = Arrangement.spacedBy(4.dp),
                                    modifier = Modifier
                                        .clip(RoundedCornerShape(16.dp))
                                        .background(colors.surfaceInset)
                                        .iosPressClickable(enabled = !refreshingModels) {
                                            LeverHaptics.light(view)
                                            triggerRefresh()
                                        }
                                        .padding(horizontal = 12.dp, vertical = 6.dp),
                                ) {
                                    Icon(Icons.Outlined.Refresh, contentDescription = null, tint = colors.inkPrimary, modifier = Modifier.size(14.dp))
                                    Text(L("刷新模型列表", "Refresh model list"), fontSize = 12.5.sp, fontWeight = FontWeight.Medium, color = colors.inkPrimary)
                                }
                            }
                        }
                    } else {
                        filteredModels.forEach { m ->
                            val picked = m.id == selectedModelId
                            val isStarred = m.id in starredSet
                            Row(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .clip(RoundedCornerShape(10.dp))
                                    .background(if (picked) colors.surfacePill else colors.surfaceElevated)
                                    .iosPressClickable {
                                        selectedModelId = m.id
                                        selectedEffort = m.defaultEffort
                                        LeverHaptics.light(view)
                                    }
                                    .padding(horizontal = 12.dp, vertical = 10.dp),
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(8.dp),
                            ) {
                                Column(modifier = Modifier.weight(1f)) {
                                    Text(m.displayName, style = MaterialTheme.typography.titleSmall, color = colors.inkPrimary)
                                    m.subtitleText?.let { sub ->
                                        Text(sub, style = MaterialTheme.typography.bodySmall, color = colors.inkTertiary, maxLines = 1)
                                    }
                                }
                                Icon(
                                    imageVector = if (isStarred) Icons.Outlined.Star else Icons.Outlined.StarBorder,
                                    contentDescription = if (isStarred) L("取消星标", "Unstar model") else L("收藏模型", "Star model"),
                                    tint = if (isStarred) colors.approvalAmber else colors.inkTertiary,
                                    modifier = Modifier
                                        .size(20.dp)
                                        .iosPressClickable {
                                            LeverHaptics.light(view)
                                            selectedProviderId?.let { pid ->
                                                store.toggleStarredModel(deviceId, pid, m.id)
                                            }
                                        },
                                )
                                if (picked) {
                                    Icon(Icons.Outlined.Check, contentDescription = null, tint = colors.inkPrimary, modifier = Modifier.size(18.dp))
                                }
                            }
                        }
                    }
                }

                // Effort options
                val efforts = activeModel?.efforts.orEmpty()
                if (efforts.isNotEmpty()) {
                    Text(L("思考深度", "Reasoning Effort"), style = MaterialTheme.typography.labelMedium, color = colors.inkSecondary)
                    Row(horizontalArrangement = Arrangement.spacedBy(8.dp), modifier = Modifier.horizontalScroll(rememberScrollState())) {
                        efforts.forEach { eff ->
                            val picked = eff == selectedEffort
                            Text(
                                text = formatEffortLabel(eff),
                                fontSize = 12.5.sp,
                                color = if (picked) colors.userBubbleInk else colors.inkPrimary,
                                modifier = Modifier
                                    .clip(RoundedCornerShape(9.dp))
                                    .background(if (picked) colors.userBubbleBg else colors.surfaceInset)
                                    .iosPressClickable { selectedEffort = eff }
                                    .padding(horizontal = 10.dp, vertical = 6.dp),
                            )
                        }
                    }
                }

                // Speed options (Standard / Fast / Ultrafast)
                val speeds = activeModel?.availableSpeeds.orEmpty()
                if (speeds.isNotEmpty()) {
                    val speedChoices = listOf("" to L("标准", "Standard")) + speeds.map { sp ->
                        sp to when (sp) {
                            "ultrafast" -> L("极速", "Ultrafast")
                            "fast" -> L("快速", "Fast")
                            else -> sp
                        }
                    }
                    Text(L("速度档位", "Speed"), style = MaterialTheme.typography.labelMedium, color = colors.inkSecondary)
                    Row(horizontalArrangement = Arrangement.spacedBy(8.dp), modifier = Modifier.horizontalScroll(rememberScrollState())) {
                        speedChoices.forEach { (spVal, spLabel) ->
                            val picked = (selectedSpeed.orEmpty()) == spVal
                            Text(
                                text = spLabel,
                                fontSize = 12.5.sp,
                                color = if (picked) colors.userBubbleInk else colors.inkPrimary,
                                modifier = Modifier
                                    .clip(RoundedCornerShape(9.dp))
                                    .background(if (picked) colors.userBubbleBg else colors.surfaceInset)
                                    .iosPressClickable {
                                        LeverHaptics.light(view)
                                        selectedSpeed = spVal.ifEmpty { null }
                                    }
                                    .padding(horizontal = 10.dp, vertical = 6.dp),
                            )
                        }
                    }
                }

                // Permission options (live-mutable when activeRun.permissionMutable == true and option is not nextTurnOnly)
                val perms = activeProvider?.permissions.orEmpty()
                if (perms.isNotEmpty()) {
                    val effectivePermission = resolveAndroidEffectivePermission(
                        provider = activeProvider,
                        explicitPermission = selectedPermission,
                        agentPolicy = agentPermissionPolicy,
                    )
                    val isRunningSameProvider = !(isChatComposer && composeNewTopic) &&
                        !isLaunchingNewTopic &&
                        activeRun != null &&
                        (activeRun.status == "running" || activeRun.status == "waiting_user") &&
                        activeRun.provider == selectedProviderId
                    val canLiveRun = isRunningSameProvider && activeRun?.permissionMutable == true && !chatId.isNullOrEmpty()
                    Text(
                        text = when {
                            canLiveRun -> L("审批模式（支持实时切换）", "Approval Mode (live switch)")
                            isRunningSameProvider -> L("审批模式（下条消息生效）", "Approval Mode (applies next message)")
                            else -> L("审批模式", "Approval Mode")
                        },
                        style = MaterialTheme.typography.labelMedium,
                        color = colors.inkSecondary,
                    )
                    Row(horizontalArrangement = Arrangement.spacedBy(8.dp), modifier = Modifier.horizontalScroll(rememberScrollState())) {
                        perms.forEach { perm ->
                            val picked = perm.id == effectivePermission
                            val permLabel = perm.name ?: perm.id
                            Text(
                                text = permLabel,
                                fontSize = 12.5.sp,
                                color = if (picked) colors.userBubbleInk else colors.inkPrimary,
                                modifier = Modifier
                                    .clip(RoundedCornerShape(9.dp))
                                    .background(if (picked) colors.userBubbleBg else colors.surfaceInset)
                                    .iosPressClickable {
                                        LeverHaptics.light(view)
                                        selectedPermission = perm.id
                                        val canLiveOption = canLiveRun && perm.nextTurnOnly != true
                                        if (canLiveOption && !chatId.isNullOrEmpty()) {
                                            store.setRunPermission(deviceId, chatId, isPrivate, activeRun!!.id, perm.id)
                                        } else if (isRunningSameProvider) {
                                            store.showBanner(L("已设为「$permLabel」，下条消息生效", "Permission set to “$permLabel” (applies next message)"))
                                        }
                                    }
                                    .padding(horizontal = 10.dp, vertical = 6.dp),
                            )
                        }
                    }
                }
            }
        }
    }
}

private fun resolveAndroidEffectivePermission(
    provider: ProviderCatalog?,
    explicitPermission: String?,
    agentPolicy: String?,
): String? {
    val allPerms = provider?.permissions.orEmpty() + provider?.legacyPermissions.orEmpty()
    val trimmedExplicit = explicitPermission?.trim().orEmpty()
    if (trimmedExplicit.isNotEmpty() && (allPerms.isEmpty() || allPerms.any { it.id == trimmedExplicit })) {
        return trimmedExplicit
    }
    val trimmedPolicy = agentPolicy?.trim().orEmpty()
    if (trimmedPolicy.isNotEmpty()) {
        provider?.policyPermissions?.get(trimmedPolicy)?.takeIf { it.isNotBlank() }?.let { return it }
        allPerms.firstOrNull { it.id == trimmedPolicy || it.mode == trimmedPolicy }?.let { return it.id }
    }
    return provider?.defaultPermission?.takeIf { it.isNotBlank() }
}

private fun mapAndroidPermission(
    permission: String?,
    from: ProviderCatalog?,
    to: ProviderCatalog?,
): String? {
    val trimmed = permission?.trim().orEmpty()
    if (trimmed.isEmpty() || to == null) return null
    val sourceAll = from?.permissions.orEmpty() + from?.legacyPermissions.orEmpty()
    val targetAll = to.permissions.orEmpty() + to.legacyPermissions.orEmpty()
    if (targetAll.isEmpty()) return null
    val sourceOpt = sourceAll.firstOrNull { it.id == trimmed }
    val sourceMode = (sourceOpt?.mode ?: trimmed).trim().lowercase()
    if (sourceMode.isNotEmpty()) {
        to.policyPermissions?.get(sourceMode)?.takeIf { it.isNotBlank() }?.let { return it }
        targetAll.firstOrNull { it.mode?.lowercase() == sourceMode || it.id.lowercase() == sourceMode }?.let { return it.id }
    }
    return null
}
