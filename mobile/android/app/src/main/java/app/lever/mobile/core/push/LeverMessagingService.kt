package app.lever.mobile.core.push

import android.app.PendingIntent
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.net.Uri
import android.os.Bundle
import android.util.Log
import androidx.core.app.NotificationCompat
import androidx.core.app.NotificationManagerCompat
import app.lever.mobile.LeverApplication
import app.lever.mobile.MainActivity
import app.lever.mobile.R
import app.lever.mobile.core.LeverBridge
import app.lever.mobile.i18n.AppLocale
import app.lever.mobile.i18n.L
import app.lever.mobile.model.CommandIntent
import app.lever.mobile.model.CommandReceipt
import app.lever.mobile.model.LeverJson
import app.lever.mobile.model.NotificationActBody
import app.lever.mobile.model.NotificationActItemBody
import app.lever.mobile.model.PeerIndex
import app.lever.mobile.model.PushNotice
import app.lever.mobile.model.ReadMark
import app.lever.mobile.model.RequestAnswer
import app.lever.mobile.store.LeverStore
import com.google.firebase.messaging.FirebaseMessagingService
import com.google.firebase.messaging.RemoteMessage
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.launch
import kotlinx.serialization.encodeToString
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.encodeToJsonElement
import kotlinx.serialization.json.put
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

        // Suppress duplicate OS alerts when the user is actively viewing this exact conversation in foreground.
        val liveStore = (applicationContext as? LeverApplication)?.store
        if (liveStore != null && liveStore.isActivelyViewingNotice(notice)) {
            return
        }

        AppLocale.init(applicationContext)
        LiveProgressNotifier.ensureChannels(applicationContext)
        val displayMode = LeverPushCrypto.readDisplayMode(applicationContext)
        val showDeviceName = LeverPushCrypto.hasMultiplePairedHosts(applicationContext)
        val formatted = LeverPushCrypto.formatAlert(notice, displayMode, showDeviceName = showDeviceName)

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

        val metaExtras = Bundle().apply {
            putString(LiveProgressNotifier.EXTRA_NOTIF_DEVICE_ID, notice.deviceId)
            notice.chatId?.takeIf { it.isNotBlank() }?.let { putString(LiveProgressNotifier.EXTRA_NOTIF_CHAT_ID, it) }
            notice.sessionId?.takeIf { it.isNotBlank() }?.let { putString(LiveProgressNotifier.EXTRA_NOTIF_SESSION_ID, it) }
            notice.requestId?.takeIf { it.isNotBlank() }?.let { putString(LiveProgressNotifier.EXTRA_NOTIF_REQUEST_ID, it) }
            notice.runId?.takeIf { it.isNotBlank() }?.let { putString(LiveProgressNotifier.EXTRA_NOTIF_RUN_ID, it) }
        }

        val builder = NotificationCompat.Builder(applicationContext, channelId)
            .setSmallIcon(R.drawable.ic_notification)
            .setContentTitle(formatted.title)
            .setSubText(formatted.subtitle.takeIf { it.isNotBlank() })
            .setContentText(formatted.body)
            .setStyle(NotificationCompat.BigTextStyle().bigText(formatted.body))
            .setGroup(formatted.threadId)
            .setAutoCancel(true)
            .setContentIntent(openPi)
            .addExtras(metaExtras)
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
        } else if (formatted.category == "LEVER_RESULT" || formatted.category == "LEVER_NOTICE") {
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

    companion object {
        const val EXTRA_PUSH_PAYLOAD = "lever_push_payload"

        fun buildOpenUri(notice: PushNotice): Uri = Uri.Builder()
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
        val appContext = context.applicationContext
        val liveStore = (appContext as? LeverApplication)?.store
        val pending = goAsync()
        CoroutineScope(Dispatchers.IO).launch {
            var decodedNotice: PushNotice? = null
            try {
                AppLocale.init(appContext)
                LeverBridge.start(appContext)
                val notice = LeverBridge.openPush(payload)
                decodedNotice = notice
                val nodeBase = "/api/nodes/${LeverStore.enc(notice.deviceId)}"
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
                            "$nodeBase/requests/${LeverStore.enc(reqId)}/answer",
                            body,
                        )
                        LiveProgressNotifier.cancelNotificationsForRequest(appContext, notice.deviceId, requestId = reqId)
                        liveStore?.onBackgroundNotificationRequestAnswered(notice.deviceId, reqId)
                    }
                    ACTION_MARK_READ -> {
                        if (notice.subKind == "script_notice") {
                            val runId = notice.runId?.takeIf { it.isNotBlank() }
                            val noticeId = notice.noticeId?.takeIf { it.isNotBlank() }
                            if (runId != null && noticeId != null) {
                                val ackBody = LeverJson.encodeToString(
                                    NotificationActBody(
                                        commandId = "push-ack:$noticeId",
                                        items = listOf(
                                            NotificationActItemBody(
                                                noticeId = noticeId,
                                                actionId = "ack",
                                            ),
                                        ),
                                    ),
                                )
                                runCatching {
                                    LeverBridge.requestVoid(
                                        "POST",
                                        "$nodeBase/runs/${LeverStore.enc(runId)}/notifications/act",
                                        ackBody,
                                    )
                                }
                            }
                        }
                        val overview = runCatching {
                            LeverBridge.request<PeerIndex>("GET", "$nodeBase/overview")
                        }.getOrNull()
                        val sessions = overview?.toRecords().orEmpty().filter { it.kind == "session" }
                        val marks = buildList {
                            val targetSid = notice.sessionId?.takeIf { it.isNotBlank() }
                            if (targetSid != null) {
                                val sess = sessions.firstOrNull { it.id == targetSid }
                                val manualSeq = sess?.manualUnreadSequence ?: 0L
                                val seq = maxOf(sess?.unreadSequence ?: 0L, manualSeq, sess?.sequence ?: 0L)
                                if (seq > 0L || manualSeq > 0L || sess == null) {
                                    add(ReadMark(targetSid, maxOf(seq, 1L)))
                                }
                            } else {
                                val targetChat = notice.chatId?.takeIf { it.isNotBlank() }
                                if (targetChat != null) {
                                    sessions.filter { it.chatId == targetChat }.forEach { s ->
                                        val manualSeq = s.manualUnreadSequence ?: 0L
                                        val seq = maxOf(s.unreadSequence ?: 0L, manualSeq, s.sequence ?: 0L)
                                        if (seq > 0L || manualSeq > 0L) {
                                            add(ReadMark(s.id, maxOf(seq, 1L)))
                                        }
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
                            val ok = runCatching {
                                LeverBridge.requestVoid("POST", "$nodeBase/sessions/read", itemsBody)
                            }.isSuccess
                            if (ok) {
                                marks.forEach { m ->
                                    LiveProgressNotifier.cancelNotificationsForSession(
                                        appContext,
                                        notice.deviceId,
                                        sessionId = m.sessionId,
                                        chatId = notice.chatId,
                                    )
                                }
                                liveStore?.onBackgroundNotificationMarkedRead(notice.deviceId, marks)
                            }
                        } else {
                            LeverBridge.prepareReconnect(false)
                        }
                    }
                }
            } catch (t: Throwable) {
                Log.w("LeverNotifAction", "Background notification action failed: ${t.message}")
                if (action == ACTION_APPROVE || action == ACTION_DENY) {
                    postActionFailureFeedback(appContext, action, payload, decodedNotice, t.message)
                }
            } finally {
                pending.finish()
            }
        }
    }

    private fun postActionFailureFeedback(
        context: Context,
        action: String,
        payload: String,
        notice: PushNotice?,
        errorMessage: String?,
    ) {
        if (!LiveProgressNotifier.canPostNotifications(context)) return
        LiveProgressNotifier.ensureChannels(context)
        val label = if (action == ACTION_APPROVE) L("允许操作未能送达", "Allow action failed") else L("拒绝操作未能送达", "Deny action failed")
        val detail = errorMessage?.takeIf { it.isNotBlank() }
            ?: L("点击打开 Lever 查看并重试", "Tap to open Lever and retry")
        val failNotifId = abs("fail:${notice?.requestId ?: payload.hashCode()}".hashCode())
        val openIntent = Intent(context, MainActivity::class.java).apply {
            this.action = Intent.ACTION_VIEW
            if (notice != null) data = LeverMessagingService.buildOpenUri(notice)
            putExtra(LeverMessagingService.EXTRA_PUSH_PAYLOAD, payload)
            flags = Intent.FLAG_ACTIVITY_SINGLE_TOP or Intent.FLAG_ACTIVITY_CLEAR_TOP
        }
        val pi = PendingIntent.getActivity(
            context,
            failNotifId,
            openIntent,
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
        )
        val notification = NotificationCompat.Builder(context, LiveProgressNotifier.CHANNEL_APPROVALS)
            .setSmallIcon(R.drawable.ic_notification)
            .setContentTitle(label)
            .setContentText(detail)
            .setAutoCancel(true)
            .setContentIntent(pi)
            .setPriority(NotificationCompat.PRIORITY_HIGH)
            .build()
        runCatching { NotificationManagerCompat.from(context).notify(failNotifId, notification) }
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
