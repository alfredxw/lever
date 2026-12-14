package app.lever.mobile.core.push

import android.app.PendingIntent
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.net.Uri
import android.util.Log
import androidx.core.app.NotificationCompat
import androidx.core.app.NotificationManagerCompat
import app.lever.mobile.MainActivity
import app.lever.mobile.R
import app.lever.mobile.core.LeverBridge
import app.lever.mobile.i18n.AppLocale
import app.lever.mobile.i18n.L
import app.lever.mobile.model.CommandIntent
import app.lever.mobile.model.CommandReceipt
import app.lever.mobile.model.LeverJson
import app.lever.mobile.model.PeerIndex
import app.lever.mobile.model.PushNotice
import app.lever.mobile.model.ReadMark
import app.lever.mobile.model.ReadSyncRequest
import app.lever.mobile.model.RequestAnswer
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.encodeToJsonElement
import kotlinx.serialization.json.put
import com.google.firebase.messaging.FirebaseMessagingService
import com.google.firebase.messaging.RemoteMessage
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.launch
import kotlinx.serialization.encodeToString
import java.util.UUID
import kotlin.math.abs

/**
 * Receives FCM messages (including encrypted data payloads when app is backgrounded/terminated),
 * decrypts the AES-256-GCM Lever payload locally, and renders categorized Android notifications
 * with one-tap background Approve / Deny / Mark Read actions matching iOS LeverAppDelegate.
 */
class LeverMessagingService : FirebaseMessagingService() {
    private val serviceScope = CoroutineScope(SupervisorJob() + Dispatchers.IO)

    override fun onNewToken(token: String) {
        serviceScope.launch {
            runCatching {
                LeverBridge.start(applicationContext)
                val status = LeverBridge.status()
                if (status.paired && status.pushEnabled == true) {
                    LeverBridge.registerPushToken(token)
                }
            }
        }
    }

    override fun onMessageReceived(message: RemoteMessage) {
        val leverPayload = message.data["lever"] ?: return
        if (leverPayload.length > 4096) return

        val notice = LeverPushCrypto.decryptNotice(applicationContext, leverPayload) ?: return
        if (!LiveProgressNotifier.canPostNotifications(applicationContext)) return

        AppLocale.init(applicationContext)
        LiveProgressNotifier.ensureChannels(applicationContext)
        val displayMode = LeverPushCrypto.readDisplayMode(applicationContext)
        val formatted = LeverPushCrypto.formatAlert(notice, displayMode)

        val channelId = when (notice.kind) {
            "request", "failure" -> LiveProgressNotifier.CHANNEL_APPROVALS
            else -> LiveProgressNotifier.CHANNEL_RESULTS
        }

        val notifId = abs("${notice.deviceId}:${notice.noticeId ?: notice.requestId ?: notice.runId ?: notice.sessionId ?: System.currentTimeMillis()}".hashCode())
        val openIntent = Intent(applicationContext, MainActivity::class.java).apply {
            action = Intent.ACTION_VIEW
            data = buildOpenUri(notice)
            putExtra(EXTRA_PUSH_PAYLOAD, leverPayload)
            flags = Intent.FLAG_ACTIVITY_SINGLE_TOP or Intent.FLAG_ACTIVITY_CLEAR_TOP
        }
        val openPi = PendingIntent.getActivity(
            applicationContext,
            notifId,
            openIntent,
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
        )

        val builder = NotificationCompat.Builder(applicationContext, channelId)
            .setSmallIcon(R.drawable.ic_notification)
            .setContentTitle(formatted.title)
            .setSubText(formatted.subtitle.takeIf { it.isNotBlank() })
            .setContentText(formatted.body)
            .setStyle(NotificationCompat.BigTextStyle().bigText(formatted.body))
            .setGroup(formatted.threadId)
            .setAutoCancel(true)
            .setContentIntent(openPi)
            .setPriority(
                if (channelId == LiveProgressNotifier.CHANNEL_APPROVALS) NotificationCompat.PRIORITY_HIGH
                else NotificationCompat.PRIORITY_DEFAULT,
            )

        if (formatted.category == "LEVER_APPROVAL" && !notice.requestId.isNullOrEmpty()) {
            builder.addAction(
                0,
                L("允许", "Allow"),
                buildActionPi(notifId + 1, NotificationActionReceiver.ACTION_APPROVE, leverPayload, notifId),
            )
            builder.addAction(
                0,
                L("拒绝", "Deny"),
                buildActionPi(notifId + 2, NotificationActionReceiver.ACTION_DENY, leverPayload, notifId),
            )
        } else if (formatted.category == "LEVER_RESULT") {
            builder.addAction(
                0,
                L("标为已读", "Mark read"),
                buildActionPi(notifId + 3, NotificationActionReceiver.ACTION_MARK_READ, leverPayload, notifId),
            )
        }

        runCatching { NotificationManagerCompat.from(applicationContext).notify(notifId, builder.build()) }
    }

    private fun buildActionPi(reqCode: Int, action: String, payload: String, notifId: Int): PendingIntent {
        val i = Intent(applicationContext, NotificationActionReceiver::class.java).apply {
            this.action = action
            putExtra(EXTRA_PUSH_PAYLOAD, payload)
            putExtra(NotificationActionReceiver.EXTRA_NOTIFICATION_ID, notifId)
        }
        return PendingIntent.getBroadcast(
            applicationContext,
            reqCode,
            i,
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
        )
    }

    private fun buildOpenUri(notice: PushNotice): Uri = Uri.Builder()
        .scheme("leverdevice")
        .authority("open")
        .appendQueryParameter("device", notice.deviceId)
        .apply {
            notice.agentId?.let { appendQueryParameter("agent", it) }
            notice.chatId?.let { appendQueryParameter("chat", it) }
            notice.sessionId?.let { appendQueryParameter("session", it) }
            if (notice.subKind == "script_notice") {
                notice.noticeId?.takeIf { it.isNotBlank() }?.let { appendQueryParameter("notice", it) }
            }
        }
        .build()

    companion object {
        const val EXTRA_PUSH_PAYLOAD = "lever_push_payload"
    }
}

class NotificationActionReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        val action = intent.action ?: return
        val notifId = intent.getIntExtra(EXTRA_NOTIFICATION_ID, 0)
        if (notifId != 0) {
            NotificationManagerCompat.from(context).cancel(notifId)
        }

        if (action == ACTION_SNOOZE_DEADLINE) {
            val deviceId = intent.getStringExtra(DeadlineReminderScheduler.EXTRA_DEVICE_ID).orEmpty()
            val taskId = intent.getStringExtra(DeadlineReminderScheduler.EXTRA_TASK_ID).orEmpty()
            val title = intent.getStringExtra(DeadlineReminderScheduler.EXTRA_TITLE).orEmpty()
            val minutes = intent.getIntExtra(EXTRA_SNOOZE_MINUTES, 15)
            DeadlineReminderScheduler.scheduleSnooze(context, deviceId, taskId, title, minutes)
            return
        }

        val payload = intent.getStringExtra(LeverMessagingService.EXTRA_PUSH_PAYLOAD) ?: return
        val pending = goAsync()
        CoroutineScope(Dispatchers.IO).launch {
            try {
                LeverBridge.start(context.applicationContext)
                val notice = LeverBridge.openPush(payload)
                val spacePath = "/api/spaces/${notice.spaceId}"
                when (action) {
                    ACTION_APPROVE, ACTION_DENY -> {
                        val allow = action == ACTION_APPROVE
                        val reqId = notice.requestId ?: return@launch
                        val cmdId = UUID.randomUUID().toString().lowercase()
                        val cmd = CommandIntent(
                            id = cmdId,
                            kind = "answer",
                            deviceId = notice.deviceId,
                            chatId = notice.chatId,
                            sessionId = notice.sessionId,
                            requestId = reqId,
                            answer = RequestAnswer(
                                allow = allow,
                                optionId = if (allow) notice.allowOptionId else notice.denyOptionId,
                            ),
                        )
                        val body = LeverJson.encodeToString(cmd.toPeerCommandJson())
                        LeverBridge.request<CommandReceipt>(
                            "POST",
                            "$spacePath/nodes/${notice.deviceId}/requests/$reqId/answer",
                            body,
                        )
                    }
                    ACTION_MARK_READ -> {
                        val overview = runCatching {
                            LeverBridge.request<PeerIndex>("GET", "$spacePath/nodes/${notice.deviceId}/overview")
                        }.getOrNull()
                        val sessions = overview?.toRecords().orEmpty().filter { it.kind == "session" }
                        val marks = buildList {
                            val targetSid = notice.sessionId?.takeIf { it.isNotBlank() }
                            if (targetSid != null) {
                                val sess = sessions.firstOrNull { it.id == targetSid }
                                val seq = maxOf(sess?.unreadSequence ?: 0L, sess?.sequence ?: 0L)
                                if (seq > 0L) add(ReadMark(targetSid, seq))
                            } else {
                                val targetChat = notice.chatId?.takeIf { it.isNotBlank() }
                                if (targetChat != null) {
                                    sessions.filter { it.chatId == targetChat }.forEach { s ->
                                        val seq = maxOf(s.unreadSequence ?: 0L, s.sequence ?: 0L)
                                        if (seq > 0L) add(ReadMark(s.id, seq))
                                    }
                                }
                            }
                        }
                        if (marks.isNotEmpty()) {
                            val itemsBody = LeverJson.encodeToString(
                                buildJsonObject {
                                    put("items", LeverJson.encodeToJsonElement(marks))
                                },
                            )
                            runCatching {
                                LeverBridge.requestVoid("POST", "$spacePath/nodes/${notice.deviceId}/sessions/read", itemsBody)
                            }
                            runCatching {
                                LeverBridge.requestVoidTyped("POST", "$spacePath/read", ReadSyncRequest(notice.deviceId, marks))
                            }
                        } else {
                            LeverBridge.prepareReconnect(false)
                        }
                    }
                }
            } catch (t: Throwable) {
                Log.w("LeverNotifAction", "Background notification action failed: ${t.message}")
            } finally {
                pending.finish()
            }
        }
    }

    companion object {
        const val ACTION_APPROVE = "app.lever.mobile.ACTION_APPROVE"
        const val ACTION_DENY = "app.lever.mobile.ACTION_DENY"
        const val ACTION_MARK_READ = "app.lever.mobile.ACTION_MARK_READ"
        const val ACTION_SNOOZE_DEADLINE = "app.lever.mobile.ACTION_SNOOZE_DEADLINE"
        const val EXTRA_NOTIFICATION_ID = "notification_id"
        const val EXTRA_SNOOZE_MINUTES = "snooze_minutes"
    }
}
