package app.lever.mobile

import app.lever.mobile.core.push.LeverPushCrypto
import app.lever.mobile.core.push.PushDisplayMode
import app.lever.mobile.i18n.AppLanguagePreference
import app.lever.mobile.i18n.AppLocale
import app.lever.mobile.model.LeverJson
import app.lever.mobile.model.PushNotice
import kotlinx.serialization.encodeToString
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Test
import java.nio.charset.StandardCharsets
import java.security.SecureRandom
import java.util.Base64
import javax.crypto.Cipher
import javax.crypto.spec.GCMParameterSpec
import javax.crypto.spec.SecretKeySpec

class LeverPushCryptoTest {
    private fun seal(notice: PushNotice, key: ByteArray): String {
        val iv = ByteArray(12).also { SecureRandom().nextBytes(it) }
        val cipher = Cipher.getInstance("AES/GCM/NoPadding")
        cipher.init(Cipher.ENCRYPT_MODE, SecretKeySpec(key, "AES"), GCMParameterSpec(128, iv))
        cipher.updateAAD("lever-push-v1".toByteArray(StandardCharsets.UTF_8))
        val plaintext = LeverJson.encodeToString(notice).toByteArray(StandardCharsets.UTF_8)
        val encrypted = cipher.doFinal(plaintext)
        val combined = iv + encrypted
        return Base64.getUrlEncoder().withoutPadding().encodeToString(combined)
    }

    @Test
    fun decryptsValidSealedPushPayloadAndRejectsWrongKey() {
        val key = ByteArray(32) { (it + 7).toByte() }
        val wrongKey = ByteArray(32) { (it + 9).toByte() }
        val notice = PushNotice(
            hubId = "hub-1",
            spaceId = "space-1",
            deviceId = "dev-1",
            chatId = "chat-1",
            sessionId = "sess-1",
            requestId = "req-1",
            kind = "request",
            requestKind = "approval",
            allowOptionId = "allow",
            denyOptionId = "deny",
            agentName = "Coder",
            sessionTitle = "Refactor Android",
            summary = "Run gradle test?",
        )

        val sealed = seal(notice, key)
        val decrypted = LeverPushCrypto.decryptNotice(sealed, key)
        assertNotNull(decrypted)
        assertEquals("req-1", decrypted?.requestId)
        assertEquals("Coder", decrypted?.agentName)
        assertNull(LeverPushCrypto.decryptNotice(sealed, wrongKey))
    }

    @Test
    fun formatsDetailedVsHiddenPrivacyAlerts() {
        val topicNotice = PushNotice(
            deviceId = "dev-1",
            chatId = "chat-1",
            sessionId = "topic-1",
            kind = "request",
            requestKind = "approval",
            deviceName = "Office Mac",
            agentName = "Coder",
            sessionTitle = "Build",
            summary = "Execute command",
        )
        val detailedTopic = LeverPushCrypto.formatAlert(topicNotice, PushDisplayMode.DETAILED)
        assertEquals("Coder", detailedTopic.title)
        assertEquals("Build", detailedTopic.subtitle)
        assertEquals("Execute command", detailedTopic.body)
        assertEquals("LEVER_APPROVAL", detailedTopic.category)

        val multiHostTopic = LeverPushCrypto.formatAlert(topicNotice, PushDisplayMode.DETAILED, showDeviceName = true)
        assertEquals("Coder · Office Mac", multiHostTopic.title)
        assertEquals("Build", multiHostTopic.subtitle)

        // Main chat shows current user message/receipt subtitle when present, and omits subtitle when empty.
        val mainWithPrompt = topicNotice.copy(sessionId = null, sessionTitle = "Fix push subtitle")
        val singleHostMain = LeverPushCrypto.formatAlert(mainWithPrompt, PushDisplayMode.DETAILED, showDeviceName = false)
        assertEquals("Coder", singleHostMain.title)
        assertEquals("Fix push subtitle", singleHostMain.subtitle)
        assertEquals("Execute command", singleHostMain.body)

        val mainEmpty = topicNotice.copy(sessionId = null, sessionTitle = null)
        val singleHostMainEmpty = LeverPushCrypto.formatAlert(mainEmpty, PushDisplayMode.DETAILED, showDeviceName = false)
        assertEquals("Coder", singleHostMainEmpty.title)
        assertEquals("", singleHostMainEmpty.subtitle)

        val multiHostMain = LeverPushCrypto.formatAlert(mainWithPrompt, PushDisplayMode.DETAILED, showDeviceName = true)
        assertEquals("Coder · Office Mac", multiHostMain.title)
        assertEquals("Fix push subtitle", multiHostMain.subtitle)

        AppLocale.setPreference(null, AppLanguagePreference.ZH_CN)
        try {
            val untitledTopicZh = LeverPushCrypto.formatAlert(
                topicNotice.copy(sessionTitle = null),
                PushDisplayMode.DETAILED,
            )
            assertEquals("话题", untitledTopicZh.subtitle)

            val hiddenZh = LeverPushCrypto.formatAlert(topicNotice, PushDisplayMode.HIDDEN)
            assertEquals("Lever", hiddenZh.title)
            assertEquals("", hiddenZh.subtitle)
            assertEquals("有请求等待你处理", hiddenZh.body)

            AppLocale.setPreference(null, AppLanguagePreference.EN_US)
            val untitledTopicEn = LeverPushCrypto.formatAlert(
                topicNotice.copy(sessionTitle = ""),
                PushDisplayMode.DETAILED,
            )
            assertEquals("Topic", untitledTopicEn.subtitle)

            val hiddenEn = LeverPushCrypto.formatAlert(topicNotice, PushDisplayMode.HIDDEN)
            assertEquals("Lever", hiddenEn.title)
            assertEquals("", hiddenEn.subtitle)
            assertEquals("A request needs your attention", hiddenEn.body)

            AppLocale.setPreference(null, AppLanguagePreference.SYSTEM)
            AppLocale.updateSystemLocale(java.util.Locale.US)
            assertEquals("en-US", AppLocale.effectiveLanguageTag)
            AppLocale.updateSystemLocale(java.util.Locale.SIMPLIFIED_CHINESE)
            assertEquals("zh-CN", AppLocale.effectiveLanguageTag)
        } finally {
            AppLocale.setPreference(null, AppLanguagePreference.SYSTEM)
            AppLocale.updateSystemLocale(java.util.Locale.getDefault())
        }
    }

    @Test
    fun detectsMultiplePairedHostsFromAccountsJson() {
        val single = """{"membership":{"hub":{"id":"host-a"}}}"""
        val duplicate = """{"membership":{"hub":{"id":"host-a"}},"peers":[{"membership":{"hub":{"id":"host-a"}}}]}"""
        val multiple = """{"membership":{"hub":{"id":"host-a"}},"peers":[{"membership":{"hub":{"id":"host-b"}}}]}"""
        assertEquals(false, LeverPushCrypto.hasMultiplePairedHosts(single))
        assertEquals(false, LeverPushCrypto.hasMultiplePairedHosts(duplicate))
        assertEquals(true, LeverPushCrypto.hasMultiplePairedHosts(multiple))
    }

    @Test
    fun formatsScriptNoticeAlertsInDetailedAndHiddenModes() {
        val key = ByteArray(32) { (it + 13).toByte() }
        val infoNotice = PushNotice(
            deviceId = "dev-1",
            chatId = "chat-1",
            sessionId = "topic-1",
            runId = "run-1",
            kind = "result",
            subKind = "script_notice",
            noticeId = "n-42",
            agentName = "Watcher",
            sessionTitle = "Release",
            summary = "Canary passed · Ready to promote",
        )
        val decrypted = LeverPushCrypto.decryptNotice(seal(infoNotice, key), key)
        assertEquals("script_notice", decrypted?.subKind)
        assertEquals("n-42", decrypted?.noticeId)

        val detailed = LeverPushCrypto.formatAlert(infoNotice, PushDisplayMode.DETAILED)
        assertEquals("Watcher", detailed.title)
        assertEquals("Release", detailed.subtitle)
        assertEquals("Canary passed · Ready to promote", detailed.body)
        assertEquals("LEVER_NOTICE", detailed.category)

        val errNotice = infoNotice.copy(kind = "failure", summary = "Approval gate blocked")
        val detailedErr = LeverPushCrypto.formatAlert(errNotice, PushDisplayMode.DETAILED)
        assertEquals("LEVER_FAILURE", detailedErr.category)

        AppLocale.setPreference(null, AppLanguagePreference.ZH_CN)
        try {
            assertEquals("收到一条会话提醒", LeverPushCrypto.formatAlert(infoNotice, PushDisplayMode.HIDDEN).body)
            assertEquals("收到一条告警通知", LeverPushCrypto.formatAlert(errNotice, PushDisplayMode.HIDDEN).body)
        } finally {
            AppLocale.setPreference(null, AppLanguagePreference.SYSTEM)
            AppLocale.updateSystemLocale(java.util.Locale.getDefault())
        }
    }
}
