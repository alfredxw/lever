package app.lever.mobile.core

import android.content.Context
import app.lever.mobile.i18n.L
import app.lever.mobile.model.AttachmentRef
import app.lever.mobile.model.CoreStatus
import app.lever.mobile.model.LeverJson
import app.lever.mobile.model.NativeDownloadRequest
import app.lever.mobile.model.NativeDownloadResult
import app.lever.mobile.model.NativeUploadRequest
import app.lever.mobile.model.PushNotice
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.channels.BufferOverflow
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.SharedFlow
import kotlinx.coroutines.flow.asSharedFlow
import kotlinx.coroutines.launch
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.coroutines.withContext
import kotlin.coroutines.resume
import kotlin.coroutines.resumeWithException
import kotlinx.serialization.Serializable
import kotlinx.serialization.decodeFromString
import kotlinx.serialization.encodeToString
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.decodeFromJsonElement
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicLong

sealed class LeverCoreException(message: String) : Exception(message) {
    class Http(val status: Int, message: String) : LeverCoreException(message)
    class Message(message: String) : LeverCoreException(message)
    class InvalidResponse : LeverCoreException(L("无效的内部响应格式", "Invalid internal response format"))
}

data class CoreEvent(
    val kind: String,
    val payload: String,
)

data class RequestResult<T>(
    val value: T,
    val fromCache: Boolean,
)

sealed class CoreWriteResult<out T> {
    data class Committed<T>(val value: T) : CoreWriteResult<T>()
    data object QueuedInDropbox : CoreWriteResult<Nothing>()
}

@Serializable
data class NativeOfflineRequestPayload(
    val method: String,
    val path: String,
    val body: String = "",
    val allowDropbox: Boolean = false,
    val dropboxId: String? = null,
    val replaceSlot: String? = null,
)

data class BinaryPayload(
    val data: ByteArray,
    val contentType: String,
)

@Serializable
data class CoreEnvelope(
    val ok: Boolean = false,
    val data: JsonElement? = null,
    val source: String? = null,
    val error: String? = null,
    val status: Int? = null,
)

@Serializable
data class TypedEnvelope<T>(
    val ok: Boolean = false,
    val data: T? = null,
    val source: String? = null,
    val error: String? = null,
    val status: Int? = null,
)

/**
 * Async Kotlin coroutine bridge around libLeverCore.so + libLeverCoreJNI.so.
 * Mirrors iOS LeverBridge.swift: blocking Go CGO calls run on Dispatchers.IO and
 * propagate coroutine cancellation immediately to Go via LeverCore_CancelRequest.
 */
object LeverBridge {
    private val started = AtomicBoolean(false)
    private val nextRequestId = AtomicLong(1L)
    private val watchGen = AtomicLong(0L)
    private val chatWatchGen = AtomicLong(0L)

    @OptIn(kotlinx.coroutines.ExperimentalCoroutinesApi::class)
    private val watchDispatcher = Dispatchers.IO.limitedParallelism(1)

    @OptIn(kotlinx.coroutines.ExperimentalCoroutinesApi::class)
    private val chatWatchDispatcher = Dispatchers.IO.limitedParallelism(1)

    @Volatile
    private var secretStore: KeystoreSecretStore? = null

    /** Durable control events (chat_event, node_event, refresh, unpaired) isolated from high-frequency progress frames. */
    private val _controlEvents = MutableSharedFlow<CoreEvent>(
        replay = 0,
        extraBufferCapacity = 1024,
        onBufferOverflow = BufferOverflow.DROP_OLDEST,
    )
    val controlEvents: SharedFlow<CoreEvent> = _controlEvents.asSharedFlow()

    /** High-frequency ephemeral progress frames (run_progress, transfer.progress). */
    private val _ephemeralEvents = MutableSharedFlow<CoreEvent>(
        replay = 0,
        extraBufferCapacity = 256,
        onBufferOverflow = BufferOverflow.DROP_OLDEST,
    )
    val ephemeralEvents: SharedFlow<CoreEvent> = _ephemeralEvents.asSharedFlow()

    /** Compatibility alias for ephemeral transfer/progress listeners. */
    val events: SharedFlow<CoreEvent> = ephemeralEvents

    internal fun isEphemeralEventKind(kind: String): Boolean =
        kind == "run_progress" || kind == "transfer.progress"

    internal fun dispatchCoreEvent(kind: String, payload: String) {
        val ev = CoreEvent(kind, payload)
        if (isEphemeralEventKind(kind)) {
            _ephemeralEvents.tryEmit(ev)
        } else {
            _controlEvents.tryEmit(ev)
        }
    }

    fun start(context: Context) {
        if (!started.compareAndSet(false, true)) return
        val appCtx = context.applicationContext
        val store = KeystoreSecretStore(appCtx)
        secretStore = store
        val discovery = AndroidMulticastDiscoveryHelper(appCtx)
        LeverCoreNative.ensureLoaded()
        LeverCoreNative.nativeSetPlatform("android", AndroidMulticastDiscoveryHelper.defaultDeviceName())
        LeverCoreNative.nativeInit(
            object : LeverCoreCallbacks {
                override fun onSecretGet(key: String): NativeSecretReadResult = when (val res = store.read(key)) {
                    is SecretReadResult.Found -> NativeSecretReadResult(NativeSecretReadResult.STATUS_OK, res.value)
                    SecretReadResult.NotFound -> NativeSecretReadResult(NativeSecretReadResult.STATUS_NOT_FOUND, null)
                    is SecretReadResult.Unavailable -> NativeSecretReadResult(NativeSecretReadResult.STATUS_TRANSIENT_ERROR, null)
                }
                override fun onSecretSet(key: String, value: String): Boolean = store.set(key, value)
                override fun onSecretDelete(key: String): Boolean = store.delete(key)
                override fun onEvent(kind: String, payload: String) {
                    dispatchCoreEvent(kind, payload)
                }
                override fun onDiscoveryHook() {
                    discovery.allowDiscovery()
                }
            },
        )
    }

    fun getSecretStore(): KeystoreSecretStore? = secretStore

    fun isValidPairLink(link: String): Boolean {
        LeverCoreNative.ensureLoaded()
        return LeverCoreNative.nativeValidPairLink(link)
    }

    suspend fun status(): CoreStatus = withContext(Dispatchers.IO) {
        decodeEnvelope<CoreStatus>(LeverCoreNative.nativeStatus()).value
    }

    suspend fun pair(link: String, deviceName: String = AndroidMulticastDiscoveryHelper.defaultDeviceName()) =
        withContext(Dispatchers.IO) {
            decodeEnvelope<Boolean>(LeverCoreNative.nativePair(link, deviceName))
            Unit
        }

    suspend fun unpair() = withContext(Dispatchers.IO) {
        decodeEnvelope<Boolean>(LeverCoreNative.nativeUnpair())
        Unit
    }

    suspend inline fun <reified T> request(
        method: String,
        path: String,
        bodyJson: String = "",
    ): T = requestWithSource<T>(method, path, bodyJson).value

    suspend inline fun <reified T> requestBody(
        method: String,
        path: String,
        body: Any?,
    ): T {
        val rawBody = when (body) {
            null -> ""
            is String -> body
            is JsonElement -> withContext(Dispatchers.IO) {
                LeverJson.encodeToString(JsonElement.serializer(), body)
            }
            else -> throw IllegalArgumentException("Use requestSerialized for typed bodies")
        }
        return requestWithSource<T>(method, path, rawBody).value
    }

    suspend inline fun <reified Req, reified Resp> requestTyped(
        method: String,
        path: String,
        body: Req,
    ): Resp {
        val rawBody = withContext(Dispatchers.IO) { LeverJson.encodeToString(body) }
        return requestWithSource<Resp>(method, path, rawBody).value
    }

    suspend inline fun <reified T> requestWithSource(
        method: String,
        path: String,
        bodyJson: String = "",
    ): RequestResult<T> {
        val raw = executeRawRequest(method, path, bodyJson)
        return withContext(Dispatchers.IO) { decodeEnvelope(raw) }
    }

    suspend fun requestVoid(method: String, path: String, bodyJson: String = "") {
        val raw = executeRawRequest(method, path, bodyJson)
        withContext(Dispatchers.IO) {
            val env = parseEnvelope(raw)
            if (!env.ok) throw envelopeError(env)
        }
    }

    suspend inline fun <reified T> requestWrite(
        method: String,
        path: String,
        bodyJson: String = "",
        allowDropbox: Boolean = false,
        dropboxId: String? = null,
        replaceSlot: String? = null,
    ): CoreWriteResult<T> {
        val raw = if (allowDropbox) {
            val payload = withContext(Dispatchers.IO) {
                LeverJson.encodeToString(
                    NativeOfflineRequestPayload(
                        method = method,
                        path = path,
                        body = bodyJson,
                        allowDropbox = true,
                        dropboxId = dropboxId,
                        replaceSlot = replaceSlot,
                    ),
                )
            }
            executeRawRequest("POST", "/native/offline-request", payload)
        } else {
            executeRawRequest(method, path, bodyJson)
        }
        return withContext(Dispatchers.IO) { decodeWriteEnvelope(raw) }
    }

    /**
     * Executes a void write that may opt into offline Relay Encrypted Dropbox.
     * Returns `true` if accepted into Relay Dropbox, or `false` if committed live by the Host.
     */
    suspend fun requestWriteVoid(
        method: String,
        path: String,
        bodyJson: String = "",
        allowDropbox: Boolean = false,
        dropboxId: String? = null,
        replaceSlot: String? = null,
    ): Boolean {
        val raw = if (allowDropbox) {
            val payload = withContext(Dispatchers.IO) {
                LeverJson.encodeToString(
                    NativeOfflineRequestPayload(
                        method = method,
                        path = path,
                        body = bodyJson,
                        allowDropbox = true,
                        dropboxId = dropboxId,
                        replaceSlot = replaceSlot,
                    ),
                )
            }
            executeRawRequest("POST", "/native/offline-request", payload)
        } else {
            executeRawRequest(method, path, bodyJson)
        }
        return withContext(Dispatchers.IO) {
            val env = parseEnvelope(raw)
            if (!env.ok) throw envelopeError(env)
            env.source == "dropbox"
        }
    }

    suspend inline fun <reified Req> requestVoidTyped(method: String, path: String, body: Req) {
        val rawBody = withContext(Dispatchers.IO) { LeverJson.encodeToString(body) }
        requestVoid(method, path, rawBody)
    }

    private val jniIoScope = CoroutineScope(SupervisorJob() + Dispatchers.IO)

    suspend fun executeRawRequest(method: String, path: String, bodyJson: String = ""): String? {
        val reqId = nextRequestId.getAndIncrement()
        return suspendCancellableCoroutine { cont ->
            cont.invokeOnCancellation {
                LeverCoreNative.nativeCancelRequest(reqId)
            }
            jniIoScope.launch {
                try {
                    val result = LeverCoreNative.nativeRequest(reqId, method, path, bodyJson)
                    if (cont.isActive) cont.resume(result)
                } catch (t: Throwable) {
                    if (cont.isActive) cont.resumeWithException(t)
                }
            }
        }
    }

    suspend fun fetchBinary(path: String): BinaryPayload {
        val reqId = nextRequestId.getAndIncrement()
        val res = suspendCancellableCoroutine<NativeBinaryResult?> { cont ->
            cont.invokeOnCancellation {
                LeverCoreNative.nativeCancelRequest(reqId)
            }
            jniIoScope.launch {
                try {
                    val result = LeverCoreNative.nativeFetchBinary(reqId, path)
                    if (cont.isActive) cont.resume(result)
                } catch (t: Throwable) {
                    if (cont.isActive) cont.resumeWithException(t)
                }
            }
        } ?: throw LeverCoreException.InvalidResponse()
        if (!res.error.isNullOrEmpty()) {
            if (res.status > 0) throw LeverCoreException.Http(res.status, res.error)
            throw LeverCoreException.Message(res.error)
        }
        return BinaryPayload(
            data = res.data ?: ByteArray(0),
            contentType = res.contentType ?: "application/octet-stream",
        )
    }

    suspend fun uploadAttachmentFile(
        transferId: String,
        deviceId: String,
        chatId: String,
        agentId: String,
        fileName: String,
        filePath: String,
    ): AttachmentRef = requestTyped(
        "POST",
        "/native/attachments/upload",
        NativeUploadRequest(
            transferId = transferId,
            deviceId = deviceId,
            chatId = chatId,
            agentId = agentId,
            name = fileName,
            path = filePath,
        ),
    )

    suspend fun downloadAttachmentFile(
        transferId: String,
        deviceId: String,
        attachmentId: String,
        destPath: String,
    ): NativeDownloadResult = requestTyped(
        "POST",
        "/native/attachments/download",
        NativeDownloadRequest(
            transferId = transferId,
            deviceId = deviceId,
            attachmentId = attachmentId,
            destPath = destPath,
        ),
    )

    suspend fun setWatch(active: Boolean) {
        val gen = watchGen.incrementAndGet()
        withContext(watchDispatcher) {
            val raw = LeverCoreNative.nativeWatch(active, gen)
            val env = parseEnvelope(raw)
            if (!env.ok) throw envelopeError(env)
        }
    }

    fun watchChat(nodeId: String, chatId: String, after: String = "latest") {
        val gen = chatWatchGen.incrementAndGet()
        jniIoScope.launch(chatWatchDispatcher) {
            if (chatWatchGen.get() != gen) return@launch
            LeverCoreNative.nativeWatchChat(nodeId, chatId, after)
        }
    }

    fun stopWatchChat() {
        watchChat("", "", "")
    }

    /**
     * Invalidates any still-queued watchChat job on chatWatchDispatcher without
     * issuing a network Unsubscribe frame (used right before setWatch(false) on
     * background transitions so we don't write onto a potentially dead socket).
     */
    fun cancelPendingChatWatch() {
        chatWatchGen.incrementAndGet()
    }

    fun setLANAvailable(available: Boolean) {
        LeverCoreNative.nativeSetLANAvailable(available)
    }

    fun networkChanged() {
        LeverCoreNative.nativeNetworkChanged()
    }

    suspend fun prepareReconnect(forceRestart: Boolean = false) = withContext(Dispatchers.IO) {
        LeverCoreNative.nativePrepareReconnect(forceRestart)
    }

    suspend fun clearSecretCache() = withContext(Dispatchers.IO) {
        LeverCoreNative.nativeClearSecretCache()
    }

    suspend fun registerPushToken(token: String) = withContext(Dispatchers.IO) {
        decodeEnvelope<Boolean>(LeverCoreNative.nativeRegisterPushToken(token))
        Unit
    }

    suspend fun disablePush() = withContext(Dispatchers.IO) {
        decodeEnvelope<Boolean>(LeverCoreNative.nativeDisablePush())
        Unit
    }

    suspend fun openPush(payload: String): PushNotice = withContext(Dispatchers.IO) {
        decodeEnvelope<PushNotice>(LeverCoreNative.nativeOpenPush(payload)).value
    }

    fun parseEnvelope(raw: String?): CoreEnvelope {
        if (raw.isNullOrEmpty()) throw LeverCoreException.InvalidResponse()
        return try {
            LeverJson.decodeFromString(CoreEnvelope.serializer(), raw)
        } catch (_: Throwable) {
            throw LeverCoreException.InvalidResponse()
        }
    }

    fun envelopeError(env: CoreEnvelope): LeverCoreException {
        val msg = env.error?.takeIf { it.isNotBlank() } ?: L("请求失败", "Request failed")
        return if (env.status != null && env.status > 0) {
            LeverCoreException.Http(env.status, msg)
        } else {
            LeverCoreException.Message(msg)
        }
    }

    inline fun <reified T> decodeEnvelope(raw: String?): RequestResult<T> {
        if (raw.isNullOrEmpty()) throw LeverCoreException.InvalidResponse()
        if (!raw.contains("\"ok\":false") && !raw.contains("\"source\":\"dropbox\"")) {
            val singlePass = runCatching { LeverJson.decodeFromString<TypedEnvelope<T>>(raw) }.getOrNull()
            if (singlePass != null && singlePass.ok && singlePass.source != "dropbox" && singlePass.data != null) {
                return RequestResult(singlePass.data, fromCache = singlePass.source == "cache")
            }
        }
        val env = parseEnvelope(raw)
        if (!env.ok) throw envelopeError(env)
        if (env.source == "dropbox") {
            throw LeverCoreException.Http(503, L("远端主机离线", "Remote host is offline"))
        }
        val data = env.data ?: throw LeverCoreException.InvalidResponse()
        val decoded = LeverJson.decodeFromJsonElement<T>(data)
        return RequestResult(decoded, fromCache = env.source == "cache")
    }

    inline fun <reified T> decodeWriteEnvelope(raw: String?): CoreWriteResult<T> {
        if (raw.isNullOrEmpty()) throw LeverCoreException.InvalidResponse()
        if (!raw.contains("\"ok\":false") && !raw.contains("\"source\":\"dropbox\"")) {
            val singlePass = runCatching { LeverJson.decodeFromString<TypedEnvelope<T>>(raw) }.getOrNull()
            if (singlePass != null && singlePass.ok && singlePass.source != "dropbox" && singlePass.data != null) {
                return CoreWriteResult.Committed(singlePass.data)
            }
        }
        val env = parseEnvelope(raw)
        if (!env.ok) throw envelopeError(env)
        if (env.source == "dropbox") {
            return CoreWriteResult.QueuedInDropbox
        }
        val data = env.data ?: throw LeverCoreException.InvalidResponse()
        val decoded = LeverJson.decodeFromJsonElement<T>(data)
        return CoreWriteResult.Committed(decoded)
    }
}
