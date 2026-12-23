package app.lever.mobile.core.push

import android.app.AlarmManager
import android.app.PendingIntent
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.net.Uri
import android.os.Build
import androidx.core.app.NotificationCompat
import androidx.core.app.NotificationManagerCompat
import app.lever.mobile.MainActivity
import app.lever.mobile.R
import app.lever.mobile.i18n.AppLocale
import app.lever.mobile.i18n.L
import app.lever.mobile.model.TaskReminderSettings
import app.lever.mobile.model.UnifiedTaskItem
import java.time.LocalDate
import java.time.LocalTime
import java.time.ZoneId
import kotlin.math.abs

internal data class PlannedDeadlineReminder(
    val requestCode: Int,
    val deviceId: String,
    val taskId: String,
    val title: String,
    val offsetMinutes: Int,
    val triggerAtMs: Long,
)

/**
 * Schedules local offline task deadline reminders using AlarmManager,
 * mirroring iOS UNUserNotificationCenter deadline alerts + 15m / 1h snooze actions.
 */
object DeadlineReminderScheduler {
    const val ACTION_DEADLINE_FIRE = "app.lever.mobile.ACTION_DEADLINE_FIRE"
    const val EXTRA_DEVICE_ID = "deviceId"
    const val EXTRA_TASK_ID = "taskId"
    const val EXTRA_TITLE = "title"
    const val EXTRA_OFFSET_MINUTES = "offsetMinutes"
    private const val PREFS_NAME = "lever_deadline_alarms"
    private const val KEY_ACTIVE_CODES = "active_request_codes"
    private const val MAX_PLANNED_REMINDERS = 40

    internal fun resolveDueTimestampMs(
        dueAt: Long?,
        dueDate: String?,
        allDayReminderTime: String = "09:00",
        zoneId: ZoneId = ZoneId.systemDefault(),
    ): Long? {
        if (dueAt != null && dueAt > 0L) return dueAt
        val rawDate = dueDate?.trim().orEmpty()
        if (rawDate.isEmpty()) return null
        val parsedDate = runCatching { LocalDate.parse(rawDate) }.getOrNull() ?: return null
        val parts = allDayReminderTime.trim().split(":")
        val hour = parts.getOrNull(0)?.toIntOrNull()?.coerceIn(0, 23) ?: 9
        val minute = parts.getOrNull(1)?.toIntOrNull()?.coerceIn(0, 59) ?: 0
        val localTime = LocalTime.of(hour, minute)
        return parsedDate.atTime(localTime).atZone(zoneId).toInstant().toEpochMilli()
    }

    internal fun planReminders(
        tasks: List<UnifiedTaskItem>,
        settingsByDevice: Map<String, TaskReminderSettings>,
        nowMs: Long,
        zoneId: ZoneId = ZoneId.systemDefault(),
    ): List<PlannedDeadlineReminder> {
        val planned = mutableListOf<PlannedDeadlineReminder>()
        for (task in tasks) {
            if (task.isCompletedOrClosed || task.isSnoozed(nowMs)) continue
            if (task.sourceKind == "external" && !task.accepted && !task.localDueOverride) continue
            val settings = settingsByDevice[task.deviceId] ?: TaskReminderSettings()
            val dueMs = resolveDueTimestampMs(
                dueAt = task.dueAt,
                dueDate = task.dueDate,
                allDayReminderTime = settings.allDayReminderTime,
                zoneId = zoneId,
            ) ?: continue
            val rawOffsets = task.remindOffsets ?: settings.defaultRemindOffsets
            val offsets = if (rawOffsets.isEmpty() && task.remindOffsets == null) listOf(0) else rawOffsets
            for (offset in offsets.distinct()) {
                val clampedOffset = offset.coerceAtLeast(0)
                val triggerAt = dueMs - clampedOffset * 60_000L
                if (triggerAt <= nowMs) continue
                val reqCode = abs("deadline:${task.deviceId}:${task.taskId}:$clampedOffset".hashCode())
                planned.add(
                    PlannedDeadlineReminder(
                        requestCode = reqCode,
                        deviceId = task.deviceId,
                        taskId = task.taskId,
                        title = task.title,
                        offsetMinutes = clampedOffset,
                        triggerAtMs = triggerAt,
                    ),
                )
            }
        }
        return planned
            .sortedWith(compareBy<PlannedDeadlineReminder> { it.triggerAtMs }.thenBy { it.requestCode })
            .take(MAX_PLANNED_REMINDERS)
    }

    fun syncReminders(
        context: Context,
        enabled: Boolean,
        tasks: List<UnifiedTaskItem>,
        settingsByDevice: Map<String, TaskReminderSettings> = emptyMap(),
    ) {
        val am = context.getSystemService(Context.ALARM_SERVICE) as AlarmManager
        val prefs = context.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
        val previousCodes = prefs.getStringSet(KEY_ACTIVE_CODES, emptySet()).orEmpty()
            .mapNotNull { it.toIntOrNull() }
            .toSet()

        val nowMs = System.currentTimeMillis()
        val planned = if (!enabled) emptyList() else planReminders(tasks, settingsByDevice, nowMs)

        val nextCodes = mutableSetOf<Int>()
        for (item in planned) {
            nextCodes.add(item.requestCode)
            val intent = Intent(context, DeadlineAlarmReceiver::class.java).apply {
                action = ACTION_DEADLINE_FIRE
                putExtra(EXTRA_DEVICE_ID, item.deviceId)
                putExtra(EXTRA_TASK_ID, item.taskId)
                putExtra(EXTRA_TITLE, item.title)
                putExtra(EXTRA_OFFSET_MINUTES, item.offsetMinutes)
            }
            val pi = PendingIntent.getBroadcast(
                context,
                item.requestCode,
                intent,
                PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
            )
            runCatching {
                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S && !am.canScheduleExactAlarms()) {
                    am.setAndAllowWhileIdle(AlarmManager.RTC_WAKEUP, item.triggerAtMs, pi)
                } else {
                    am.setExactAndAllowWhileIdle(AlarmManager.RTC_WAKEUP, item.triggerAtMs, pi)
                }
            }
        }

        // Cancel stale alarms for disabled reminders or completed/archived/deleted/snoozed tasks.
        for (staleCode in previousCodes - nextCodes) {
            val cancelIntent = Intent(context, DeadlineAlarmReceiver::class.java).apply {
                action = ACTION_DEADLINE_FIRE
            }
            val existing = PendingIntent.getBroadcast(
                context,
                staleCode,
                cancelIntent,
                PendingIntent.FLAG_NO_CREATE or PendingIntent.FLAG_IMMUTABLE,
            )
            if (existing != null) {
                runCatching { am.cancel(existing) }
                existing.cancel()
            }
        }
        prefs.edit().putStringSet(KEY_ACTIVE_CODES, nextCodes.map { it.toString() }.toSet()).apply()
    }

    fun scheduleSnooze(context: Context, deviceId: String, taskId: String, title: String, minutes: Int) {
        val am = context.getSystemService(Context.ALARM_SERVICE) as AlarmManager
        val triggerAt = System.currentTimeMillis() + minutes * 60_000L
        val reqCode = abs("snooze:$deviceId:$taskId".hashCode())
        val intent = Intent(context, DeadlineAlarmReceiver::class.java).apply {
            action = ACTION_DEADLINE_FIRE
            putExtra(EXTRA_DEVICE_ID, deviceId)
            putExtra(EXTRA_TASK_ID, taskId)
            putExtra(EXTRA_TITLE, title)
            putExtra(EXTRA_OFFSET_MINUTES, 0)
        }
        val pi = PendingIntent.getBroadcast(
            context,
            reqCode,
            intent,
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
        )
        runCatching { am.setAndAllowWhileIdle(AlarmManager.RTC_WAKEUP, triggerAt, pi) }
    }
}

class DeadlineAlarmReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        AppLocale.init(context)
        val deviceId = intent.getStringExtra(DeadlineReminderScheduler.EXTRA_DEVICE_ID).orEmpty()
        val taskId = intent.getStringExtra(DeadlineReminderScheduler.EXTRA_TASK_ID).orEmpty()
        val title = intent.getStringExtra(DeadlineReminderScheduler.EXTRA_TITLE).orEmpty().ifBlank { L("待办任务已到期", "Task deadline reached") }
        val offsetMinutes = intent.getIntExtra(DeadlineReminderScheduler.EXTRA_OFFSET_MINUTES, 0)
        if (!LiveProgressNotifier.canPostNotifications(context)) return

        LiveProgressNotifier.ensureChannels(context)
        val notifId = abs("deadline_notif:$deviceId:$taskId:$offsetMinutes".hashCode())

        val openIntent = Intent(context, MainActivity::class.java).apply {
            action = Intent.ACTION_VIEW
            data = Uri.parse("leverdevice://works?device=${Uri.encode(deviceId)}&task=${Uri.encode(taskId)}")
            flags = Intent.FLAG_ACTIVITY_SINGLE_TOP or Intent.FLAG_ACTIVITY_CLEAR_TOP
        }
        val openPi = PendingIntent.getActivity(
            context,
            notifId,
            openIntent,
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
        )

        val snooze15Pi = buildSnoozePendingIntent(context, notifId + 1, deviceId, taskId, title, 15, notifId)
        val snooze60Pi = buildSnoozePendingIntent(context, notifId + 2, deviceId, taskId, title, 60, notifId)

        val bodyText = if (offsetMinutes > 0) {
            L("将在 $offsetMinutes 分钟后截止", "Due in $offsetMinutes min")
        } else {
            L("已到截止时间", "Task is due now")
        }

        val notification = NotificationCompat.Builder(context, LiveProgressNotifier.CHANNEL_DEADLINES)
            .setSmallIcon(R.drawable.ic_notification)
            .setContentTitle(title)
            .setContentText(bodyText)
            .setAutoCancel(true)
            .setPriority(NotificationCompat.PRIORITY_HIGH)
            .setContentIntent(openPi)
            .addAction(0, L("推迟 15 分钟", "Snooze 15m"), snooze15Pi)
            .addAction(0, L("推迟 1 小时", "Snooze 1h"), snooze60Pi)
            .build()

        runCatching { NotificationManagerCompat.from(context).notify(notifId, notification) }
    }

    private fun buildSnoozePendingIntent(
        context: Context,
        reqCode: Int,
        deviceId: String,
        taskId: String,
        title: String,
        minutes: Int,
        notifId: Int,
    ): PendingIntent {
        val i = Intent(context, NotificationActionReceiver::class.java).apply {
            action = NotificationActionReceiver.ACTION_SNOOZE_DEADLINE
            putExtra(DeadlineReminderScheduler.EXTRA_DEVICE_ID, deviceId)
            putExtra(DeadlineReminderScheduler.EXTRA_TASK_ID, taskId)
            putExtra(DeadlineReminderScheduler.EXTRA_TITLE, title)
            putExtra(NotificationActionReceiver.EXTRA_SNOOZE_MINUTES, minutes)
            putExtra(NotificationActionReceiver.EXTRA_NOTIFICATION_ID, notifId)
        }
        return PendingIntent.getBroadcast(
            context,
            reqCode,
            i,
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
        )
    }
}
