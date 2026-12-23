package app.lever.mobile.core.push

import android.Manifest
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Build
import androidx.core.app.NotificationCompat
import androidx.core.app.NotificationManagerCompat
import androidx.core.content.ContextCompat
import app.lever.mobile.MainActivity
import app.lever.mobile.R
import app.lever.mobile.i18n.L
import app.lever.mobile.model.LiveProgressMode

/**
 * Android counterpart to iOS ActivityKit Live Activities:
 * maintains a single low-distraction ongoing status card on lock screen & notification shade
 * showing aggregate running/pending-approval status with one-tap deep link to the active session.
 * Strictly obeys Lever's zero-plaintext lockscreen privacy invariant.
 */
object LiveProgressNotifier {
    const val CHANNEL_LIVE_PROGRESS = "lever_live_progress"
    const val CHANNEL_APPROVALS = "lever_approvals"
    const val CHANNEL_RESULTS = "lever_results"
    const val CHANNEL_DEADLINES = "lever_deadlines"
    const val EXTRA_NOTIF_DEVICE_ID = "lever_notif_device_id"
    const val EXTRA_NOTIF_CHAT_ID = "lever_notif_chat_id"
    const val EXTRA_NOTIF_SESSION_ID = "lever_notif_session_id"
    const val EXTRA_NOTIF_REQUEST_ID = "lever_notif_request_id"
    const val EXTRA_NOTIF_RUN_ID = "lever_notif_run_id"
    private const val LIVE_NOTIFICATION_ID = 77001

    fun cancelNotificationsForSession(
        context: Context,
        deviceId: String,
        sessionId: String?,
        chatId: String? = null,
    ) {
        if (deviceId.isBlank()) return
        runCatching {
            val nm = context.getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager
            for (sbn in nm.activeNotifications) {
                if (sbn.id == LIVE_NOTIFICATION_ID) continue
                val extras = sbn.notification.extras ?: continue
                if (extras.getString(EXTRA_NOTIF_DEVICE_ID) != deviceId) continue
                val nSession = extras.getString(EXTRA_NOTIF_SESSION_ID).orEmpty()
                val nChat = extras.getString(EXTRA_NOTIF_CHAT_ID).orEmpty()
                val matched = when {
                    !sessionId.isNullOrBlank() && nSession.isNotEmpty() -> nSession == sessionId
                    !sessionId.isNullOrBlank() && nSession.isEmpty() && !chatId.isNullOrBlank() -> nChat == chatId
                    sessionId.isNullOrBlank() && !chatId.isNullOrBlank() -> nChat == chatId
                    else -> false
                }
                if (matched) {
                    nm.cancel(sbn.tag, sbn.id)
                }
            }
        }
    }

    fun cancelNotificationsForRequest(
        context: Context,
        deviceId: String,
        requestId: String? = null,
        runId: String? = null,
    ) {
        if (deviceId.isBlank()) return
        if (requestId.isNullOrBlank() && runId.isNullOrBlank()) return
        runCatching {
            val nm = context.getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager
            for (sbn in nm.activeNotifications) {
                if (sbn.id == LIVE_NOTIFICATION_ID) continue
                val extras = sbn.notification.extras ?: continue
                if (extras.getString(EXTRA_NOTIF_DEVICE_ID) != deviceId) continue
                val nReq = extras.getString(EXTRA_NOTIF_REQUEST_ID).orEmpty()
                val nRun = extras.getString(EXTRA_NOTIF_RUN_ID).orEmpty()
                val matched = (!requestId.isNullOrBlank() && nReq == requestId) ||
                    (!runId.isNullOrBlank() && nRun == runId && nReq.isNotEmpty())
                if (matched) {
                    nm.cancel(sbn.tag, sbn.id)
                }
            }
        }
    }

    fun ensureChannels(context: Context) {
        val nm = context.getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager
        val channels = listOf(
            NotificationChannel(CHANNEL_APPROVALS, L("待审批与提问", "Approvals & questions"), NotificationManager.IMPORTANCE_HIGH).apply {
                description = L("Agent 等待确认审批、回答问题或执行失败时立即提醒", "Alert immediately when an agent needs approval, asks a question, or fails")
                enableVibration(true)
            },
            NotificationChannel(CHANNEL_RESULTS, L("执行结果", "Run results"), NotificationManager.IMPORTANCE_DEFAULT).apply {
                description = L("Agent 完成任务后的结果摘要通知", "Summary notifications when an agent finishes a run")
            },
            NotificationChannel(CHANNEL_DEADLINES, L("任务截止提醒", "Task deadline reminders"), NotificationManager.IMPORTANCE_HIGH).apply {
                description = L("本地离线的任务截止时间定时提醒", "Local offline reminders for task deadlines")
            },
            NotificationChannel(CHANNEL_LIVE_PROGRESS, L("实时运行进度", "Live progress"), NotificationManager.IMPORTANCE_LOW).apply {
                description = L("锁屏与状态栏实时展示正在运行的 Agent 数量与待审批状态", "Shows active agent runs and pending approvals on the lock screen and notification shade")
                setShowBadge(false)
            },
        )
        channels.forEach { nm.createNotificationChannel(it) }
    }

    fun update(
        context: Context,
        mode: LiveProgressMode,
        runningCount: Int,
        pendingApprovalCount: Int,
        primaryAgentName: String?,
        primaryTitle: String?,
        deepLinkUri: String?,
    ) {
        ensureChannels(context)
        val nm = NotificationManagerCompat.from(context)
        if (!canPostNotifications(context)) return

        val shouldShow = when (mode) {
            LiveProgressMode.OFF -> false
            LiveProgressMode.ATTENTION -> pendingApprovalCount > 0
            LiveProgressMode.ALWAYS -> runningCount > 0 || pendingApprovalCount > 0
        }

        if (!shouldShow) {
            nm.cancel(LIVE_NOTIFICATION_ID)
            return
        }

        val title = when {
            pendingApprovalCount > 0 -> L(
                "Lever · $pendingApprovalCount 项等你审批",
                if (pendingApprovalCount == 1) "Lever · 1 approval pending" else "Lever · $pendingApprovalCount approvals pending",
            )
            runningCount == 1 && !primaryAgentName.isNullOrBlank() -> L("$primaryAgentName · 运行中", "$primaryAgentName · Running")
            else -> L(
                "Lever · $runningCount 个任务运行中",
                if (runningCount == 1) "Lever · 1 task running" else "Lever · $runningCount tasks running",
            )
        }
        val subtitle = when {
            pendingApprovalCount > 0 && runningCount > 0 -> L(
                "另有 $runningCount 个运行中 · 点击处理",
                "$runningCount more running · Tap to review",
            )
            !primaryTitle.isNullOrBlank() -> primaryTitle.take(40)
            else -> L("点击返回 Lever 查看实时进度", "Tap to open Lever and view live progress")
        }

        val tapIntent = Intent(context, MainActivity::class.java).apply {
            action = Intent.ACTION_VIEW
            data = Uri.parse(deepLinkUri ?: "leverdevice://open")
            flags = Intent.FLAG_ACTIVITY_SINGLE_TOP or Intent.FLAG_ACTIVITY_CLEAR_TOP
        }
        val pi = PendingIntent.getActivity(
            context,
            LIVE_NOTIFICATION_ID,
            tapIntent,
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
        )

        val builder = NotificationCompat.Builder(context, CHANNEL_LIVE_PROGRESS)
            .setSmallIcon(R.drawable.ic_notification)
            .setContentTitle(title)
            .setContentText(subtitle)
            .setOngoing(true)
            .setOnlyAlertOnce(true)
            .setSilent(pendingApprovalCount == 0)
            .setCategory(NotificationCompat.CATEGORY_PROGRESS)
            .setVisibility(NotificationCompat.VISIBILITY_PUBLIC)
            .setContentIntent(pi)
            .setProgress(0, 0, runningCount > 0 && pendingApprovalCount == 0)

        runCatching { nm.notify(LIVE_NOTIFICATION_ID, builder.build()) }
    }

    fun dismiss(context: Context) {
        NotificationManagerCompat.from(context).cancel(LIVE_NOTIFICATION_ID)
    }

    fun canPostNotifications(context: Context): Boolean {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.TIRAMISU) return true
        return ContextCompat.checkSelfPermission(context, Manifest.permission.POST_NOTIFICATIONS) ==
            PackageManager.PERMISSION_GRANTED
    }
}
