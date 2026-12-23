package app.lever.mobile.ui.chat

import android.content.Context
import android.content.Intent
import android.widget.MediaController
import android.widget.VideoView
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.gestures.detectTransformGestures
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.*
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.viewinterop.AndroidView
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import androidx.core.content.FileProvider
import app.lever.mobile.core.LeverBridge
import app.lever.mobile.core.media.LeverMedia
import app.lever.mobile.i18n.L
import app.lever.mobile.model.AttachmentRef
import app.lever.mobile.model.DeviceInfo
import app.lever.mobile.model.LeverJson
import app.lever.mobile.model.NodeAction
import app.lever.mobile.model.TransferProgressEvent
import app.lever.mobile.model.formatByteSize
import app.lever.mobile.store.LeverStore
import app.lever.mobile.theme.LeverTheme
import app.lever.mobile.theme.iosPressClickable
import coil3.compose.AsyncImage
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import java.io.File
import java.util.UUID
import kotlin.math.roundToInt

private const val MAX_ATTACHMENT_CACHE_BYTES: Long = 512L shl 20

private fun openExternalAttachment(context: Context, file: File, name: String, mimeType: String) {
    val uri = FileProvider.getUriForFile(context, "${context.packageName}.fileprovider", file)
    val intent = Intent(Intent.ACTION_VIEW).apply {
        setDataAndType(uri, mimeType)
        addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
    }
    context.startActivity(Intent.createChooser(intent, name))
}

private fun trimAttachmentCache(dir: File, keep: File) {
    val files = dir.listFiles()?.filter { it.isFile } ?: return
    var total = files.sumOf { it.length() }
    if (total <= MAX_ATTACHMENT_CACHE_BYTES) return
    val keepPath = keep.canonicalPath
    for (entry in files.sortedBy { it.lastModified() }) {
        if (total <= MAX_ATTACHMENT_CACHE_BYTES) break
        if (entry.canonicalPath == keepPath) continue
        val len = entry.length()
        if (entry.delete()) total -= len
    }
}

@Composable
fun MessageAttachmentsView(
    attachments: List<AttachmentRef>,
    device: DeviceInfo?,
    spaceId: String?,
    store: LeverStore,
    inverted: Boolean = false,
) {
    if (attachments.isEmpty()) return
    val colors = LeverTheme.colors
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    val canFetch = NodeAction.ATTACHMENT.unavailableReason(device) == null
    var lightboxMedia by remember { mutableStateOf<Pair<AttachmentRef, LeverMedia>?>(null) }
    var videoPreview by remember { mutableStateOf<Triple<AttachmentRef, File, String>?>(null) }
    var downloadingId by remember { mutableStateOf<String?>(null) }
    var downloadProgress by remember { mutableStateOf<Float?>(null) }
    var downloadJob by remember { mutableStateOf<Job?>(null) }

    DisposableEffect(Unit) {
        onDispose { downloadJob?.cancel() }
    }

    val images = attachments.filter { it.isImage }
    val files = attachments.filter { !it.isImage }

    Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
        if (images.isNotEmpty() && canFetch && device != null) {
            if (images.size == 1) {
                val img = images[0]
                val media = remember(spaceId, device.id, img.id) { LeverMedia.attachment(spaceId, device.id, img.id) }
                if (media != null) {
                    AsyncImage(
                        model = media,
                        imageLoader = store.imagePipeline.imageLoader,
                        contentDescription = img.name,
                        contentScale = ContentScale.Crop,
                        modifier = Modifier
                            .widthIn(max = 240.dp)
                            .heightIn(min = 120.dp, max = 220.dp)
                            .clip(RoundedCornerShape(12.dp))
                            .background(colors.surfaceInset)
                            .iosPressClickable { lightboxMedia = img to media },
                    )
                }
            } else {
                Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                    images.take(3).forEach { img ->
                        val media = remember(spaceId, device.id, img.id) { LeverMedia.attachment(spaceId, device.id, img.id) }
                        if (media != null) {
                            AsyncImage(
                                model = media,
                                imageLoader = store.imagePipeline.imageLoader,
                                contentDescription = img.name,
                                contentScale = ContentScale.Crop,
                                modifier = Modifier
                                    .size(92.dp)
                                    .clip(RoundedCornerShape(10.dp))
                                    .background(colors.surfaceInset)
                                    .iosPressClickable { lightboxMedia = img to media },
                            )
                        }
                    }
                }
            }
        }

        val pillFiles = if (canFetch && device != null) files else attachments
        pillFiles.forEach { att ->
            Row(
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(6.dp),
                modifier = Modifier
                    .clip(RoundedCornerShape(10.dp))
                    .background(if (inverted) colors.userBubbleCodeBg else colors.surfaceInset)
                    .border(0.5.dp, colors.hairline, RoundedCornerShape(10.dp))
                    .iosPressClickable {
                        val reason = NodeAction.ATTACHMENT.unavailableReason(device)
                        if (reason != null || device == null || spaceId == null) {
                            store.showBanner(reason ?: L("无法打开附件", "Unable to open attachment"))
                            return@iosPressClickable
                        }
                        val media = LeverMedia.attachment(spaceId, device.id, att.id) ?: return@iosPressClickable
                        if (att.isImage) {
                            lightboxMedia = att to media
                            return@iosPressClickable
                        }
                        if (downloadingId == att.id) {
                            downloadJob?.cancel()
                            downloadJob = null
                            downloadingId = null
                            downloadProgress = null
                            return@iosPressClickable
                        }
                        downloadJob?.cancel()
                        downloadingId = att.id
                        downloadProgress = 0f
                        downloadJob = scope.launch {
                            var progressJob: Job? = null
                            try {
                                val dir = File(context.cacheDir, "attachments").apply { mkdirs() }
                                val safeName = att.name.replace(Regex("[^a-zA-Z0-9._-]"), "_").ifBlank { att.id }
                                val target = File(dir, "${att.id}_$safeName")
                                val expectedSize = att.size ?: 0L
                                val hasCache = target.exists() && target.length() > 0L && (expectedSize <= 0L || target.length() == expectedSize)
                                val resolvedMime = if (hasCache) {
                                    target.setLastModified(System.currentTimeMillis())
                                    att.mediaType ?: if (att.isVideo) "video/*" else "application/octet-stream"
                                } else {
                                    val transferId = UUID.randomUUID().toString().lowercase()
                                    progressJob = launch {
                                        LeverBridge.ephemeralEvents.collect { event ->
                                            if (event.kind != "transfer.progress") return@collect
                                            val prog = runCatching {
                                                LeverJson.decodeFromString(TransferProgressEvent.serializer(), event.payload)
                                            }.getOrNull() ?: return@collect
                                            if (prog.transferId == transferId && prog.direction == "download") {
                                                val total = if (prog.total > 0L) prog.total else expectedSize
                                                downloadProgress = if (total > 0L) (prog.done.toFloat() / total.toFloat()).coerceIn(0f, 1f) else 0f
                                            }
                                        }
                                    }
                                    val res = LeverBridge.downloadAttachmentFile(
                                        transferId = transferId,
                                        deviceId = device.id,
                                        attachmentId = att.id,
                                        destPath = target.absolutePath,
                                    )
                                    withContext(Dispatchers.IO) { trimAttachmentCache(dir, target) }
                                    att.mediaType ?: res.contentType
                                }
                                if (att.isVideo) {
                                    videoPreview = Triple(att, target, resolvedMime)
                                } else {
                                    openExternalAttachment(context, target, att.name, resolvedMime)
                                }
                            } catch (ce: CancellationException) {
                                throw ce
                            } catch (t: Throwable) {
                                store.showBanner(t.message ?: L("无法预览该附件", "Unable to preview attachment"))
                            } finally {
                                progressJob?.cancel()
                                if (downloadingId == att.id) {
                                    downloadingId = null
                                    downloadProgress = null
                                }
                            }
                        }
                    }
                    .padding(horizontal = 10.dp, vertical = 6.dp),
            ) {
                if (downloadingId == att.id) {
                    CircularProgressIndicator(modifier = Modifier.size(14.dp), strokeWidth = 1.6.dp, color = if (inverted) colors.userBubbleInk else colors.inkPrimary)
                } else {
                    Icon(
                        imageVector = when {
                            att.isImage -> Icons.Outlined.Image
                            att.isVideo -> Icons.Outlined.PlayCircle
                            else -> Icons.Outlined.Description
                        },
                        contentDescription = null,
                        tint = if (inverted) colors.userBubbleInk else colors.inkSecondary,
                        modifier = Modifier.size(15.dp),
                    )
                }
                Text(
                    text = att.name,
                    fontSize = 12.5.sp,
                    color = if (inverted) colors.userBubbleInk else colors.inkPrimary,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f, fill = false),
                )
                val trailingLabel = if (downloadingId == att.id && downloadProgress != null) {
                    "${((downloadProgress ?: 0f) * 100f).roundToInt()}%"
                } else {
                    formatByteSize(att.size)
                }
                if (trailingLabel.isNotEmpty()) {
                    Text(
                        text = trailingLabel,
                        fontSize = 11.sp,
                        color = if (inverted) colors.userBubbleInk.copy(alpha = 0.7f) else colors.inkTertiary,
                    )
                }
            }
        }
    }

    lightboxMedia?.let { (att, media) ->
        AttachmentLightboxDialog(
            attachment = att,
            media = media,
            store = store,
            onDismiss = { lightboxMedia = null },
        )
    }

    videoPreview?.let { (att, file, mime) ->
        VideoPreviewDialog(
            attachment = att,
            file = file,
            mimeType = mime,
            onOpenExternal = {
                runCatching { openExternalAttachment(context, file, att.name, mime) }
                    .onFailure { store.showBanner(it.message ?: L("无法打开外部播放器", "Unable to open external player")) }
            },
            onDismiss = { videoPreview = null },
        )
    }
}

@Composable
fun AttachmentLightboxDialog(
    attachment: AttachmentRef,
    media: LeverMedia,
    store: LeverStore,
    onDismiss: () -> Unit,
) {
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    var scale by remember { mutableFloatStateOf(1f) }
    var offset by remember { mutableStateOf(Offset.Zero) }

    Dialog(
        onDismissRequest = onDismiss,
        properties = DialogProperties(usePlatformDefaultWidth = false, decorFitsSystemWindows = false),
    ) {
        Box(
            modifier = Modifier
                .fillMaxSize()
                .background(Color.Black),
        ) {
            AsyncImage(
                model = media,
                imageLoader = store.imagePipeline.imageLoader,
                contentDescription = attachment.name,
                contentScale = ContentScale.Fit,
                modifier = Modifier
                    .fillMaxSize()
                    .pointerInput(Unit) {
                        detectTapGestures(
                            onDoubleTap = {
                                if (scale > 1.2f) {
                                    scale = 1f
                                    offset = Offset.Zero
                                } else {
                                    scale = 2.5f
                                }
                            },
                        )
                    }
                    .pointerInput(Unit) {
                        detectTransformGestures { _, pan, zoom, _ ->
                            val nextScale = (scale * zoom).coerceIn(1f, 5f)
                            scale = nextScale
                            offset = if (nextScale > 1f) offset + pan else Offset.Zero
                        }
                    }
                    .graphicsLayer {
                        scaleX = scale
                        scaleY = scale
                        translationX = offset.x
                        translationY = offset.y
                    },
            )

            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .statusBarsPadding()
                    .padding(horizontal = 16.dp, vertical = 12.dp),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Box(
                    contentAlignment = Alignment.Center,
                    modifier = Modifier
                        .size(38.dp)
                        .clip(CircleShape)
                        .background(Color.Black.copy(alpha = 0.6f))
                        .iosPressClickable { onDismiss() },
                ) {
                    Icon(Icons.Outlined.Close, contentDescription = L("关闭", "Close"), tint = Color.White)
                }

                Text(
                    text = attachment.name,
                    color = Color.White,
                    style = MaterialTheme.typography.titleSmall,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f).padding(horizontal = 12.dp),
                )

                Box(
                    contentAlignment = Alignment.Center,
                    modifier = Modifier
                        .size(38.dp)
                        .clip(CircleShape)
                        .background(Color.Black.copy(alpha = 0.6f))
                        .iosPressClickable {
                            scope.launch {
                                runCatching {
                                    val payload = LeverBridge.fetchBinary(media.path)
                                    val dir = File(context.cacheDir, "attachments").apply { mkdirs() }
                                    val target = File(dir, attachment.name.ifBlank { "${attachment.id}.png" })
                                    target.writeBytes(payload.data)
                                    val uri = FileProvider.getUriForFile(context, "${context.packageName}.fileprovider", target)
                                    val share = Intent(Intent.ACTION_SEND).apply {
                                        type = attachment.mediaType ?: payload.contentType
                                        putExtra(Intent.EXTRA_STREAM, uri)
                                        addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
                                    }
                                    context.startActivity(Intent.createChooser(share, L("分享图片", "Share Image")))
                                }
                            }
                        },
                ) {
                    Icon(Icons.Outlined.Share, contentDescription = L("分享", "Share"), tint = Color.White, modifier = Modifier.size(18.dp))
                }
            }
        }
    }
}

@Composable
private fun VideoPreviewDialog(
    attachment: AttachmentRef,
    file: File,
    mimeType: String,
    onOpenExternal: () -> Unit,
    onDismiss: () -> Unit,
) {
    val context = LocalContext.current
    var playbackFailed by remember(file.absolutePath) { mutableStateOf(false) }

    Dialog(
        onDismissRequest = onDismiss,
        properties = DialogProperties(usePlatformDefaultWidth = false, decorFitsSystemWindows = false),
    ) {
        Box(
            modifier = Modifier
                .fillMaxSize()
                .background(Color.Black),
        ) {
            if (playbackFailed) {
                Column(
                    modifier = Modifier
                        .align(Alignment.Center)
                        .padding(24.dp),
                    horizontalAlignment = Alignment.CenterHorizontally,
                    verticalArrangement = Arrangement.spacedBy(12.dp),
                ) {
                    Text(L("内置播放器不支持当前视频格式", "Built-in player doesn't support this video format"), color = Color.White, fontSize = 14.sp)
                    Box(
                        modifier = Modifier
                            .clip(RoundedCornerShape(10.dp))
                            .background(Color.White.copy(alpha = 0.16f))
                            .iosPressClickable { onOpenExternal() }
                            .padding(horizontal = 16.dp, vertical = 9.dp),
                    ) {
                        Text(L("使用其他应用打开", "Open in Another App"), color = Color.White, fontSize = 13.5.sp)
                    }
                }
            } else {
                AndroidView(
                    factory = { ctx ->
                        VideoView(ctx).apply {
                            val controller = MediaController(ctx)
                            controller.setAnchorView(this)
                            setMediaController(controller)
                            setOnPreparedListener { mp ->
                                mp.isLooping = false
                                start()
                            }
                            setOnErrorListener { _, _, _ ->
                                playbackFailed = true
                                true
                            }
                            setVideoPath(file.absolutePath)
                        }
                    },
                    onRelease = { view ->
                        view.stopPlayback()
                    },
                    modifier = Modifier
                        .fillMaxSize()
                        .align(Alignment.Center),
                )
            }

            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .statusBarsPadding()
                    .padding(horizontal = 16.dp, vertical = 12.dp),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Box(
                    contentAlignment = Alignment.Center,
                    modifier = Modifier
                        .size(38.dp)
                        .clip(CircleShape)
                        .background(Color.Black.copy(alpha = 0.6f))
                        .iosPressClickable { onDismiss() },
                ) {
                    Icon(Icons.Outlined.Close, contentDescription = L("关闭", "Close"), tint = Color.White)
                }

                Text(
                    text = attachment.name,
                    color = Color.White,
                    style = MaterialTheme.typography.titleSmall,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f).padding(horizontal = 12.dp),
                )

                Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    Box(
                        contentAlignment = Alignment.Center,
                        modifier = Modifier
                            .size(38.dp)
                            .clip(CircleShape)
                            .background(Color.Black.copy(alpha = 0.6f))
                            .iosPressClickable { onOpenExternal() },
                    ) {
                        Icon(Icons.Outlined.OpenInNew, contentDescription = L("外部打开", "Open externally"), tint = Color.White, modifier = Modifier.size(18.dp))
                    }
                    Box(
                        contentAlignment = Alignment.Center,
                        modifier = Modifier
                            .size(38.dp)
                            .clip(CircleShape)
                            .background(Color.Black.copy(alpha = 0.6f))
                            .iosPressClickable {
                                runCatching {
                                    val uri = FileProvider.getUriForFile(context, "${context.packageName}.fileprovider", file)
                                    val share = Intent(Intent.ACTION_SEND).apply {
                                        type = mimeType
                                        putExtra(Intent.EXTRA_STREAM, uri)
                                        addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
                                    }
                                    context.startActivity(Intent.createChooser(share, L("分享视频", "Share Video")))
                                }
                            },
                    ) {
                        Icon(Icons.Outlined.Share, contentDescription = L("分享", "Share"), tint = Color.White, modifier = Modifier.size(18.dp))
                    }
                }
            }
        }
    }
}
