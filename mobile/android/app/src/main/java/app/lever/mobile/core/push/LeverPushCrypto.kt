package app.lever.mobile.core.push

import android.content.Context
import app.lever.mobile.core.KeystoreSecretStore
import app.lever.mobile.i18n.L
import app.lever.mobile.model.LeverJson
import app.lever.mobile.model.PushNotice
import kotlinx.serialization.Serializable
import java.nio.charset.StandardCharsets
import java.util.Base64
import javax.crypto.Cipher
import javax.crypto.spec.GCMParameterSpec
import javax.crypto.spec.SecretKeySpec

enum class PushDisplayMode(val rawValue: String) {
    DETAILED("detailed"),
    HIDDEN("hidden");

    val label: String
        get() = when (this) {
            DETAILED -> L("详细摘要", "Detailed")
            HIDDEN -> L("隐私隐藏", "Private")
        }

    companion object {
        fun fromRaw(raw: String?): PushDisplayMode = entries.firstOrNull { it.rawValue == raw } ?: DETAILED
    }
}

data class FormattedPushAlert(
    val title: String,
    val subtitle: String,
    val body: String,
    val threadId: String,
    val category: String,
)

/**
 * Pure Kotlin AES-256-GCM push payload decryption matching iOS LeverPushCrypto.swift
 * and Go internal/remoteproto.OpenPush (nonce 12B || ciphertext || 16B tag, AAD = "lever-push-v1").
 */
object LeverPushCrypto {
    private const val PUSH_PREF_KEY = "push-controller-v1"
    private const val PAIRED_ACCOUNTS_KEY = "paired-controller-v1"
    private const val DISPLAY_MODE_KEY = "push-display-mode-v1"
    private val AAD = "lever-push-v1".toByteArray(StandardCharsets.UTF_8)

    @Serializable
    private data class StoredPushPref(
        val deviceId: String? = null,
        val token: String? = null,
        val key: String? = null, // Go marshals []byte as base64 string
    )

    @Serializable
    private data class StoredPairedHubRef(
        val id: String? = null,
    )

    @Serializable
    private data class StoredPairedMembershipRef(
        val hub: StoredPairedHubRef? = null,
    )

    @Serializable
    private data class StoredPairedPeerRef(
        val membership: StoredPairedMembershipRef? = null,
    )

    @Serializable
    private data class StoredPairedAccountsRef(
        val membership: StoredPairedMembershipRef? = null,
        val peers: List<StoredPairedPeerRef>? = null,
    )

    fun hasMultiplePairedHosts(context: Context): Boolean {
        val raw = KeystoreSecretStore(context).get(PAIRED_ACCOUNTS_KEY) ?: return false
        return hasMultiplePairedHosts(raw)
    }

    fun hasMultiplePairedHosts(accountsJson: String): Boolean {
        val accounts = runCatching {
            LeverJson.decodeFromString(StoredPairedAccountsRef.serializer(), accountsJson)
        }.getOrNull() ?: return false
        val hubIds = LinkedHashSet<String>()
        accounts.membership?.hub?.id?.trim()?.takeIf { it.isNotEmpty() }?.let { hubIds.add(it) }
        accounts.peers.orEmpty().forEach { peer ->
            peer.membership?.hub?.id?.trim()?.takeIf { it.isNotEmpty() }?.let { hubIds.add(it) }
        }
        return hubIds.size > 1
    }

    fun readDisplayMode(context: Context): PushDisplayMode {
        val raw = KeystoreSecretStore(context).get(DISPLAY_MODE_KEY)
        return PushDisplayMode.fromRaw(raw)
    }

    fun writeDisplayMode(context: Context, mode: PushDisplayMode) {
        KeystoreSecretStore(context).set(DISPLAY_MODE_KEY, mode.rawValue)
    }

    fun decryptNotice(context: Context, payload: String): PushNotice? {
        val sealKey = readSealKey(context) ?: return null
        return decryptNotice(payload, sealKey)
    }

    fun decryptNotice(payload: String, key: ByteArray): PushNotice? {
        if (key.size != 32 || payload.isBlank()) return null
        val raw = decodeBase64Url(payload) ?: return null
        if (raw.size < 28) return null
        return runCatching {
            val iv = raw.copyOfRange(0, 12)
            val cipherTextAndTag = raw.copyOfRange(12, raw.size)
            val cipher = Cipher.getInstance("AES/GCM/NoPadding")
            cipher.init(Cipher.DECRYPT_MODE, SecretKeySpec(key, "AES"), GCMParameterSpec(128, iv))
            cipher.updateAAD(AAD)
            val plaintext = cipher.doFinal(cipherTextAndTag)
            LeverJson.decodeFromString(PushNotice.serializer(), String(plaintext, StandardCharsets.UTF_8))
        }.getOrNull()
    }

    fun formatAlert(
        notice: PushNotice,
        displayMode: PushDisplayMode,
        showDeviceName: Boolean = false,
    ): FormattedPushAlert {
        val (category, fallbackBody) = when (notice.kind) {
            "request" -> (if (notice.requestKind == "question") "LEVER_REQUEST" else "LEVER_APPROVAL") to L("有请求等待你处理", "A request needs your attention")
            "failure" -> "LEVER_FAILURE" to (
                if (notice.subKind == "script_notice") L("收到一条告警通知", "Alert received")
                else L("有执行需要你查看", "A run needs your review")
            )
            "test" -> "LEVER_TEST" to L("Lever 推送通道连接正常", "Lever push notifications are working")
            else -> if (notice.subKind == "script_notice") {
                "LEVER_NOTICE" to L("收到一条会话提醒", "Session alert received")
            } else {
                "LEVER_RESULT" to L("有新的执行结果", "New run result available")
            }
        }

        val threadScope = notice.agentId ?: notice.chatId ?: notice.kind
        val threadId = "lever.${notice.deviceId}.$threadScope"

        if (displayMode == PushDisplayMode.HIDDEN) {
            return FormattedPushAlert(
                title = "Lever",
                subtitle = "",
                body = fallbackBody,
                threadId = threadId,
                category = category,
            )
        }

        if (notice.kind == "test") {
            return FormattedPushAlert(
                title = L("Lever · 测试通知", "Lever · Test notification"),
                subtitle = notice.deviceName.orEmpty(),
                body = notice.summary?.takeIf { it.isNotBlank() } ?: L("FCM 推送链路工作正常", "FCM push delivery is working"),
                threadId = "lever.test",
                category = category,
            )
        }

        val agent = notice.agentName.orEmpty().trim()
        val device = notice.deviceName.orEmpty().trim()
        val isTopic = !notice.sessionId.isNullOrBlank()
        val session = notice.sessionTitle.orEmpty().trim()
        val summary = notice.summary.orEmpty().trim()

        val title = when {
            agent.isNotEmpty() -> if (showDeviceName && device.isNotEmpty()) "$agent · $device" else agent
            device.isNotEmpty() -> "Lever · $device"
            else -> "Lever"
        }
        val subtitle = when {
            session.isNotEmpty() -> session
            isTopic -> L("话题", "Topic")
            else -> ""
        }
        val body = summary.ifEmpty { fallbackBody }

        return FormattedPushAlert(
            title = title,
            subtitle = subtitle,
            body = body,
            threadId = threadId,
            category = category,
        )
    }

    private fun readSealKey(context: Context): ByteArray? {
        val json = KeystoreSecretStore(context).get(PUSH_PREF_KEY) ?: return null
        val pref = runCatching { LeverJson.decodeFromString(StoredPushPref.serializer(), json) }.getOrNull()
        val b64 = pref?.key ?: return null
        return runCatching { Base64.getDecoder().decode(b64) }.getOrNull()?.takeIf { it.size == 32 }
    }

    fun decodeBase64Url(input: String): ByteArray? {
        var b64 = input.trim().replace('-', '+').replace('_', '/')
        val rem = b64.length % 4
        if (rem > 0) b64 += "=".repeat(4 - rem)
        return runCatching { Base64.getDecoder().decode(b64) }.getOrNull()
    }
}
