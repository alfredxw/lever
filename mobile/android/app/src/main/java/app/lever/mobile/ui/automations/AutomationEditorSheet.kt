package app.lever.mobile.ui.automations

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.Add
import androidx.compose.material.icons.outlined.ContentCopy
import androidx.compose.material.icons.outlined.DeleteOutline
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalClipboardManager
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import app.lever.mobile.i18n.L
import app.lever.mobile.model.*
import app.lever.mobile.theme.LeverTheme
import app.lever.mobile.theme.MonoCodeFamily
import app.lever.mobile.theme.iosPressClickable
import java.util.TimeZone
import java.util.UUID

object AutomationScheduleCodec {
    private val WORKDAYS = listOf(1, 2, 3, 4, 5)

    fun detectMode(trigger: AutomationTrigger): String {
        if (trigger.kind == "event") {
            return if (trigger.source != null) "source" else "webhook"
        }
        val sched = trigger.schedule ?: return "interval"
        return when {
            (sched.intervalMinutes ?: 0) > 0 -> "interval"
            !sched.date.isNullOrBlank() -> "once"
            (sched.dayOfMonth ?: 0) in 1..31 -> "monthly"
            !sched.weekdays.isNullOrEmpty() -> {
                val sorted = sched.weekdays.distinct().sorted()
                if (sorted == WORKDAYS) "weekdays" else "weekly"
            }
            else -> "daily"
        }
    }

    fun buildTrigger(
        mode: String,
        intervalMinutes: Int,
        afterFinish: Boolean,
        time: String,
        date: String,
        weekdays: List<Int>,
        dayOfMonth: Int,
        timezone: String,
        batchSize: Int,
        existingTrigger: AutomationTrigger? = null,
    ): AutomationTrigger {
        val tz = timezone.trim().ifBlank { TimeZone.getDefault().id }
        val cleanTime = time.trim().ifBlank { "09:00" }
        val existingExpires = existingTrigger?.schedule?.expiresAt
        return when (mode) {
            "source" -> AutomationTrigger(
                kind = "event",
                batchSize = batchSize.coerceIn(1, 100),
                source = existingTrigger?.source,
            )
            "webhook" -> AutomationTrigger(
                kind = "event",
                batchSize = batchSize.coerceIn(1, 100),
                source = null,
            )
            "interval" -> AutomationTrigger(
                kind = "schedule",
                schedule = AutomationSchedule(
                    intervalMinutes = intervalMinutes.coerceIn(5, 10080),
                    afterFinish = if (afterFinish) true else null,
                    expiresAt = existingExpires,
                ),
            )
            "daily" -> AutomationTrigger(
                kind = "schedule",
                schedule = AutomationSchedule(
                    time = cleanTime,
                    timezone = tz,
                    expiresAt = existingExpires,
                ),
            )
            "weekdays" -> AutomationTrigger(
                kind = "schedule",
                schedule = AutomationSchedule(
                    time = cleanTime,
                    timezone = tz,
                    weekdays = WORKDAYS,
                    expiresAt = existingExpires,
                ),
            )
            "weekly" -> AutomationTrigger(
                kind = "schedule",
                schedule = AutomationSchedule(
                    time = cleanTime,
                    timezone = tz,
                    weekdays = weekdays.filter { it in 0..6 }.distinct().sorted().ifEmpty { listOf(1) },
                    expiresAt = existingExpires,
                ),
            )
            "monthly" -> AutomationTrigger(
                kind = "schedule",
                schedule = AutomationSchedule(
                    time = cleanTime,
                    timezone = tz,
                    dayOfMonth = dayOfMonth.coerceIn(1, 31),
                    expiresAt = existingExpires,
                ),
            )
            "once" -> AutomationTrigger(
                kind = "schedule",
                schedule = AutomationSchedule(
                    date = date.trim(),
                    time = cleanTime,
                    timezone = tz,
                    expiresAt = existingExpires,
                ),
            )
            else -> AutomationTrigger(
                kind = "schedule",
                schedule = AutomationSchedule(
                    intervalMinutes = intervalMinutes.coerceIn(5, 10080),
                    expiresAt = existingExpires,
                ),
            )
        }
    }

    fun describeTrigger(trigger: AutomationTrigger): String {
        val mode = detectMode(trigger)
        val sched = trigger.schedule
        val time = sched?.time?.ifBlank { "09:00" } ?: "09:00"
        return when (mode) {
            "interval" -> {
                val mins = sched?.intervalMinutes ?: 60
                L("每 $mins 分钟", "Every $mins min")
            }
            "daily" -> L("每天 $time", "Daily at $time")
            "weekdays" -> L("工作日 $time", "Weekdays at $time")
            "weekly" -> {
                val days = sched?.weekdays.orEmpty().sorted().joinToString(" ") { weekdayShortLabel(it) }
                L("每周 $days $time", "Weekly ($days) at $time")
            }
            "monthly" -> L("每月 ${sched?.dayOfMonth ?: 1} 日 $time", "Monthly day ${sched?.dayOfMonth ?: 1} at $time")
            "once" -> L("单次 ${sched?.date.orEmpty()} $time", "Once ${sched?.date.orEmpty()} $time")
            "webhook" -> L("Webhook 事件触发", "Webhook trigger")
            "source" -> L("插件事件触发 (${trigger.source?.pluginId.orEmpty()})", "Event source (${trigger.source?.pluginId.orEmpty()})")
            else -> trigger.kind
        }
    }

    fun weekdayShortLabel(day: Int): String = when (day) {
        0 -> L("日", "Sun")
        1 -> L("一", "Mon")
        2 -> L("二", "Tue")
        3 -> L("三", "Wed")
        4 -> L("四", "Thu")
        5 -> L("五", "Fri")
        6 -> L("六", "Sat")
        else -> "$day"
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun AutomationEditorSheet(
    adminDevices: List<DeviceInfo>,
    initialDeviceId: String,
    existing: Automation?,
    isChannelSession: Boolean = false,
    agentsForDevice: (String) -> List<AgentFeedRow>,
    onCopyToast: (String) -> Unit,
    onDismiss: () -> Unit,
    onSave: (deviceId: String, input: AutomationInput) -> Unit,
    onDelete: ((deviceId: String, automation: Automation) -> Unit)? = null,
) {
    val colors = LeverTheme.colors
    val clipboard = LocalClipboardManager.current

    var deviceId by remember(initialDeviceId) { mutableStateOf(initialDeviceId) }
    val agents = remember(deviceId) { agentsForDevice(deviceId) }

    var name by remember(existing?.id) { mutableStateOf(existing?.name.orEmpty()) }
    var prompt by remember(existing?.id) { mutableStateOf(existing?.prompt.orEmpty()) }

    val isMessageAssistant = existing?.preRunHook?.kind == "larkx_assistant"
    val editorTrigger = existing?.trigger?.let {
        if (isMessageAssistant && it.kind == "schedule") it.copy(
            source = AutomationEventSource(
                pluginId = "lever.larkx", contributionId = "messages",
                config = mapOf("triggers" to "mention,dm", "quietSeconds" to "45", "ignoreMineOnly" to "true"),
            ),
        ) else it
    }
    val initialMode = remember(existing?.id) {
        existing?.trigger?.let { AutomationScheduleCodec.detectMode(it) } ?: "interval"
    }
    var triggerMode by remember(existing?.id) { mutableStateOf(initialMode) }
    var intervalMinutes by remember(existing?.id) {
        mutableStateOf((existing?.trigger?.schedule?.intervalMinutes ?: if (isMessageAssistant) 30 else 60).toString())
    }
    var afterFinish by remember(existing?.id) {
        mutableStateOf(existing?.trigger?.schedule?.afterFinish == true)
    }
    var scheduleTime by remember(existing?.id) {
        mutableStateOf(existing?.trigger?.schedule?.time?.ifBlank { "09:00" } ?: "09:00")
    }
    var scheduleDate by remember(existing?.id) {
        mutableStateOf(existing?.trigger?.schedule?.date.orEmpty())
    }
    var scheduleWeekdays by remember(existing?.id) {
        mutableStateOf(
            existing?.trigger?.schedule?.weekdays?.takeIf { it.isNotEmpty() }?.toSet() ?: setOf(1, 3, 5),
        )
    }
    var dayOfMonth by remember(existing?.id) {
        mutableStateOf((existing?.trigger?.schedule?.dayOfMonth ?: 1).toString())
    }
    var timezone by remember(existing?.id) {
        mutableStateOf(existing?.trigger?.schedule?.timezone?.ifBlank { TimeZone.getDefault().id } ?: TimeZone.getDefault().id)
    }
    var batchSize by remember(existing?.id) {
        mutableStateOf((existing?.trigger?.batchSize ?: 1).toString())
    }

    var destinationMode by remember(existing?.id) {
        val raw = existing?.destination?.mode?.ifBlank { "topic" } ?: "topic"
        mutableStateOf(if (raw == "newChat") "topic" else raw)
    }
    var deliveryMode by remember(existing?.id) { mutableStateOf(existing?.deliveryMode.orEmpty()) }
    var notifyPolicy by remember(existing?.id) { mutableStateOf(existing?.notifyPolicy.orEmpty()) }

    // Targets management (supports single or multi-target)
    var targets by remember(existing?.id, deviceId) {
        val init = when {
            !existing?.targets.isNullOrEmpty() -> existing!!.targets!!
            !existing?.destination?.agentId.isNullOrBlank() -> listOf(
                AutomationTarget(id = "primary", agentId = existing!!.destination.agentId!!, enabled = true),
            )
            else -> agents.firstOrNull()?.let {
                listOf(AutomationTarget(id = "primary", agentId = it.agentId, enabled = true))
            }.orEmpty()
        }
        mutableStateOf(init)
    }
    var showAddTargetPicker by remember { mutableStateOf(false) }

    val supportsMemory = existing?.supportsMemory ?: (destinationMode != "session")
    val showChannelDelivery = (existing?.sessionBound == true || destinationMode == "session") &&
        (isChannelSession || existing?.deliverToChannel == true)
    var memoryEnabled by remember(existing?.id) { mutableStateOf(existing?.isMemoryEnabled ?: true) }
    var deliverToChannel by remember(existing?.id) { mutableStateOf(existing?.deliverToChannel == true) }
    var quiet by remember(existing?.id) { mutableStateOf(existing?.quiet == true) }
    var workItem by remember(existing?.id) { mutableStateOf(existing?.workItem != false) }
    var showDeleteConfirm by remember { mutableStateOf(false) }

    val hasValidTrigger = when (triggerMode) {
        "once" -> Regex("""^\d{4}-\d{2}-\d{2}$""").matches(scheduleDate.trim())
        "weekly" -> scheduleWeekdays.isNotEmpty()
        else -> true
    }
    val primaryAgentId = targets.firstOrNull { it.enabled != false }?.agentId
        ?: targets.firstOrNull()?.agentId.orEmpty()
    val canSave = name.isNotBlank() && prompt.isNotBlank() && primaryAgentId.isNotBlank() && hasValidTrigger

    ModalBottomSheet(
        onDismissRequest = onDismiss,
        containerColor = colors.surface,
        sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = true),
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .fillMaxHeight(0.90f)
                .verticalScroll(rememberScrollState())
                .padding(horizontal = 16.dp)
                .padding(bottom = 28.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Text(
                    if (existing == null) L("新建自动化", "New Automation") else L("编辑自动化", "Edit Automation"),
                    style = MaterialTheme.typography.titleMedium,
                    color = colors.inkPrimary,
                )
                TextButton(
                    enabled = canSave,
                    onClick = {
                        val trigger = AutomationScheduleCodec.buildTrigger(
                            mode = triggerMode,
                            intervalMinutes = intervalMinutes.toIntOrNull() ?: 60,
                            afterFinish = afterFinish,
                            time = scheduleTime,
                            date = scheduleDate,
                            weekdays = scheduleWeekdays.toList(),
                            dayOfMonth = dayOfMonth.toIntOrNull() ?: 1,
                            timezone = timezone,
                            batchSize = batchSize.toIntOrNull() ?: 1,
                            existingTrigger = editorTrigger,
                        )
                        val normalizedMode = if (destinationMode == "newChat") "topic" else destinationMode
                        val dest = (existing?.destination ?: AutomationDestination()).copy(
                            mode = normalizedMode,
                            agentId = primaryAgentId,
                            chatId = if (normalizedMode == "session") existing?.destination?.chatId else null,
                        )
                        val keepTargets = if (targets.size > 1 || !existing?.targets.isNullOrEmpty()) targets else null
                        val input = (existing?.toInput() ?: AutomationInput(
                            name = name.trim(),
                            prompt = prompt.trim(),
                            trigger = trigger,
                            destination = dest,
                        )).copy(
                            name = name.trim(),
                            prompt = prompt.trim(),
                            trigger = trigger,
                            destination = dest,
                            targets = keepTargets,
                            deliveryMode = deliveryMode.ifBlank { null },
                            notifyPolicy = notifyPolicy.ifBlank { null },
                            memoryEnabled = if (supportsMemory) memoryEnabled else false,
                            deliverToChannel = if (showChannelDelivery) deliverToChannel else null,
                            quiet = quiet,
                            workItem = workItem,
                        )
                        onSave(deviceId, input)
                    },
                ) {
                    Text(
                        L("保存", "Save"),
                        color = if (canSave) colors.inkPrimary else colors.inkTertiary,
                        fontWeight = FontWeight.SemiBold,
                    )
                }
            }

            // Device Picker (when creating on multiple admin devices)
            if (existing == null && adminDevices.size > 1) {
                Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                    Text(L("运行设备", "Host Device"), style = MaterialTheme.typography.labelMedium, color = colors.inkSecondary)
                    Row(horizontalArrangement = Arrangement.spacedBy(6.dp), modifier = Modifier.horizontalScroll(rememberScrollState())) {
                        adminDevices.forEach { dev ->
                            FilterChip(
                                selected = dev.id == deviceId,
                                onClick = { deviceId = dev.id },
                                label = { Text(dev.name.ifBlank { dev.id }) },
                            )
                        }
                    }
                }
            }

            OutlinedTextField(
                value = name,
                onValueChange = { name = it },
                label = { Text(L("名称", "Name")) },
                singleLine = true,
                modifier = Modifier.fillMaxWidth(),
                shape = RoundedCornerShape(12.dp),
            )
            OutlinedTextField(
                value = prompt,
                onValueChange = { prompt = it },
                label = { Text(L("执行提示词", "Prompt")) },
                minLines = 3,
                maxLines = 6,
                modifier = Modifier.fillMaxWidth(),
                shape = RoundedCornerShape(12.dp),
            )

            // Trigger / Schedule Mode
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(12.dp))
                    .background(colors.canvas)
                    .border(0.5.dp, colors.hairline, RoundedCornerShape(12.dp))
                    .padding(12.dp),
                verticalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                Text(L("触发方式", "Trigger Schedule"), style = MaterialTheme.typography.labelMedium, color = colors.inkSecondary)
                val modes = buildList {
                    add("interval" to L("固定间隔", "Interval"))
                    add("daily" to L("每天", "Daily"))
                    add("weekdays" to L("工作日", "Weekdays"))
                    add("weekly" to L("每周", "Weekly"))
                    add("monthly" to L("每月", "Monthly"))
                    add("once" to L("单次", "Once"))
                    add("webhook" to "Webhook")
                    if (editorTrigger?.source != null) {
                        add("source" to L("插件事件", "Plugin Event"))
                    }
                }
                Row(horizontalArrangement = Arrangement.spacedBy(6.dp), modifier = Modifier.horizontalScroll(rememberScrollState())) {
                    modes.forEach { (k, lbl) ->
                        FilterChip(
                            selected = triggerMode == k,
                            onClick = { triggerMode = k },
                            label = { Text(lbl) },
                        )
                    }
                }

                when (triggerMode) {
                    "interval" -> {
                        OutlinedTextField(
                            value = intervalMinutes,
                            onValueChange = { intervalMinutes = it.filter(Char::isDigit) },
                            label = { Text(L("执行间隔（分钟，5-10080）", "Interval (minutes, 5-10080)")) },
                            singleLine = true,
                            modifier = Modifier.fillMaxWidth(),
                            shape = RoundedCornerShape(10.dp),
                        )
                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            horizontalArrangement = Arrangement.SpaceBetween,
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            Text(L("从上次完成后再计时", "Count interval after previous finish"), style = MaterialTheme.typography.bodySmall, color = colors.inkSecondary)
                            Switch(checked = afterFinish, onCheckedChange = { afterFinish = it })
                        }
                    }

                    "daily", "weekdays", "weekly", "monthly", "once" -> {
                        if (triggerMode == "once") {
                            OutlinedTextField(
                                value = scheduleDate,
                                onValueChange = { scheduleDate = it },
                                label = { Text(L("日期 (YYYY-MM-DD)", "Date (YYYY-MM-DD)")) },
                                placeholder = { Text("2026-12-31") },
                                singleLine = true,
                                modifier = Modifier.fillMaxWidth(),
                                shape = RoundedCornerShape(10.dp),
                            )
                        }
                        if (triggerMode == "weekly") {
                            Row(
                                modifier = Modifier.fillMaxWidth(),
                                horizontalArrangement = Arrangement.SpaceBetween,
                            ) {
                                (0..6).forEach { d ->
                                    val picked = d in scheduleWeekdays
                                    Box(
                                        contentAlignment = Alignment.Center,
                                        modifier = Modifier
                                            .size(36.dp)
                                            .clip(RoundedCornerShape(10.dp))
                                            .background(if (picked) colors.userBubbleBg else colors.surfaceInset)
                                            .iosPressClickable {
                                                scheduleWeekdays = if (picked) scheduleWeekdays - d else scheduleWeekdays + d
                                            },
                                    ) {
                                        Text(
                                            AutomationScheduleCodec.weekdayShortLabel(d),
                                            fontSize = 12.sp,
                                            fontWeight = if (picked) FontWeight.SemiBold else FontWeight.Normal,
                                            color = if (picked) colors.userBubbleInk else colors.inkSecondary,
                                        )
                                    }
                                }
                            }
                        }
                        if (triggerMode == "monthly") {
                            OutlinedTextField(
                                value = dayOfMonth,
                                onValueChange = { dayOfMonth = it.filter(Char::isDigit).take(2) },
                                label = { Text(L("每月第几天（1-31）", "Day of month (1-31)")) },
                                singleLine = true,
                                modifier = Modifier.fillMaxWidth(),
                                shape = RoundedCornerShape(10.dp),
                            )
                        }
                        Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                            OutlinedTextField(
                                value = scheduleTime,
                                onValueChange = { scheduleTime = it },
                                label = { Text(L("时间 (HH:MM)", "Time (HH:MM)")) },
                                singleLine = true,
                                modifier = Modifier.weight(1f),
                                shape = RoundedCornerShape(10.dp),
                            )
                            OutlinedTextField(
                                value = timezone,
                                onValueChange = { timezone = it },
                                label = { Text(L("时区", "Timezone")) },
                                singleLine = true,
                                modifier = Modifier.weight(1.3f),
                                shape = RoundedCornerShape(10.dp),
                            )
                        }
                    }

                    "webhook", "source" -> {
                        if (triggerMode == "source") {
                            Text(
                                L("插件事件源：${editorTrigger?.source?.pluginId.orEmpty()}", "Plugin event source: ${editorTrigger?.source?.pluginId.orEmpty()}"),
                                style = MaterialTheme.typography.bodySmall,
                                color = colors.inkSecondary,
                            )
                        }
                        OutlinedTextField(
                            value = batchSize,
                            onValueChange = { batchSize = it.filter(Char::isDigit).take(3) },
                            label = { Text(L("批处理事件数（默认 1）", "Batch Size (default 1)")) },
                            singleLine = true,
                            modifier = Modifier.fillMaxWidth(),
                            shape = RoundedCornerShape(10.dp),
                        )
                        existing?.eventUrl?.takeIf { it.isNotBlank() }?.let { url ->
                            Row(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .clip(RoundedCornerShape(8.dp))
                                    .background(colors.surface)
                                    .padding(horizontal = 10.dp, vertical = 8.dp),
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(8.dp),
                            ) {
                                Text(url, fontFamily = MonoCodeFamily, fontSize = 11.sp, color = colors.inkSecondary, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f))
                                IconButton(
                                    onClick = {
                                        clipboard.setText(AnnotatedString(url))
                                        onCopyToast(L("已复制 Webhook URL", "Webhook URL copied"))
                                    },
                                    modifier = Modifier.size(26.dp),
                                ) {
                                    Icon(Icons.Outlined.ContentCopy, contentDescription = null, tint = colors.inkPrimary, modifier = Modifier.size(15.dp))
                                }
                            }
                        }
                        existing?.eventToken?.takeIf { it.isNotBlank() }?.let { token ->
                            Row(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .clip(RoundedCornerShape(8.dp))
                                    .background(colors.surface)
                                    .padding(horizontal = 10.dp, vertical = 8.dp),
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(8.dp),
                            ) {
                                Text("Token: ${token.take(8)}…", fontFamily = MonoCodeFamily, fontSize = 11.sp, color = colors.inkSecondary, modifier = Modifier.weight(1f))
                                IconButton(
                                    onClick = {
                                        clipboard.setText(AnnotatedString(token))
                                        onCopyToast(L("已复制 Webhook Token", "Webhook token copied"))
                                    },
                                    modifier = Modifier.size(26.dp),
                                ) {
                                    Icon(Icons.Outlined.ContentCopy, contentDescription = null, tint = colors.inkPrimary, modifier = Modifier.size(15.dp))
                                }
                            }
                        }
                    }
                }
            }

            // Targets Section (Single & Multi-Agent)
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(12.dp))
                    .background(colors.canvas)
                    .border(0.5.dp, colors.hairline, RoundedCornerShape(12.dp))
                    .padding(12.dp),
                verticalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Text(L("执行目标 Agent (${targets.size})", "Target Agents (${targets.size})"), style = MaterialTheme.typography.labelMedium, color = colors.inkSecondary)
                    if (agents.isNotEmpty()) {
                        TextButton(
                            onClick = { showAddTargetPicker = !showAddTargetPicker },
                            contentPadding = PaddingValues(horizontal = 8.dp, vertical = 0.dp),
                        ) {
                            Icon(Icons.Outlined.Add, contentDescription = null, modifier = Modifier.size(15.dp))
                            Spacer(Modifier.width(2.dp))
                            Text(L("添加目标", "Add Target"), fontSize = 12.sp)
                        }
                    }
                }

                if (targets.size <= 1 && agents.isNotEmpty()) {
                    val activeAid = targets.firstOrNull()?.agentId.orEmpty()
                    Row(horizontalArrangement = Arrangement.spacedBy(6.dp), modifier = Modifier.horizontalScroll(rememberScrollState())) {
                        agents.forEach { a ->
                            FilterChip(
                                selected = a.agentId == activeAid,
                                onClick = {
                                    targets = listOf(
                                        (targets.firstOrNull() ?: AutomationTarget(id = "primary", agentId = a.agentId)).copy(agentId = a.agentId, enabled = true),
                                    )
                                },
                                label = { Text(a.name) },
                            )
                        }
                    }
                } else {
                    targets.forEachIndexed { idx, t ->
                        val agentName = agents.firstOrNull { it.agentId == t.agentId }?.name ?: t.agentId
                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .clip(RoundedCornerShape(10.dp))
                                .background(colors.surface)
                                .padding(horizontal = 10.dp, vertical = 6.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(8.dp),
                        ) {
                            Switch(
                                checked = t.enabled != false,
                                onCheckedChange = { en ->
                                    targets = targets.mapIndexed { i, item -> if (i == idx) item.copy(enabled = en) else item }
                                },
                            )
                            Text(agentName, style = MaterialTheme.typography.bodyMedium, color = colors.inkPrimary, modifier = Modifier.weight(1f), maxLines = 1, overflow = TextOverflow.Ellipsis)
                            if (targets.size > 1) {
                                IconButton(
                                    onClick = { targets = targets.filterIndexed { i, _ -> i != idx } },
                                    modifier = Modifier.size(28.dp),
                                ) {
                                    Icon(Icons.Outlined.DeleteOutline, contentDescription = L("移除", "Remove"), tint = colors.inkTertiary, modifier = Modifier.size(17.dp))
                                }
                            }
                        }
                    }
                }

                if (showAddTargetPicker && agents.isNotEmpty()) {
                    Row(horizontalArrangement = Arrangement.spacedBy(6.dp), modifier = Modifier.horizontalScroll(rememberScrollState())) {
                        agents.forEach { a ->
                            AssistChip(
                                onClick = {
                                    targets = targets + AutomationTarget(
                                        id = "target-${UUID.randomUUID().toString().take(8)}",
                                        agentId = a.agentId,
                                        enabled = true,
                                    )
                                    showAddTargetPicker = false
                                },
                                label = { Text("+ ${a.name}") },
                            )
                        }
                    }
                }
            }

            // Destination, Delivery & Notify
            if (destinationMode != "session") {
                Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                    Text(L("会话落点", "Destination"), style = MaterialTheme.typography.labelMedium, color = colors.inkSecondary)
                    Row(horizontalArrangement = Arrangement.spacedBy(6.dp), modifier = Modifier.horizontalScroll(rememberScrollState())) {
                        listOf(
                            "topic" to L("每次新建话题", "New Topic"),
                            "chat" to L("固定话题连续运行", "Fixed Topic"),
                        ).forEach { (k, lbl) ->
                            FilterChip(selected = (if (destinationMode == "chat") "chat" else "topic") == k, onClick = { destinationMode = k }, label = { Text(lbl) })
                        }
                    }
                }
            }

            Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                Text(L("交付方式", "Delivery Mode"), style = MaterialTheme.typography.labelMedium, color = colors.inkSecondary)
                Row(horizontalArrangement = Arrangement.spacedBy(6.dp), modifier = Modifier.horizontalScroll(rememberScrollState())) {
                    listOf(
                        "" to L("默认", "Default"),
                        "deliver" to L("直接交付", "Deliver"),
                        "audit" to L("只读巡检", "Audit"),
                        "propose" to L("提交建议", "Propose"),
                        "curate" to L("整理策展", "Curate"),
                    ).forEach { (k, lbl) ->
                        FilterChip(selected = deliveryMode == k, onClick = { deliveryMode = k }, label = { Text(lbl) })
                    }
                }
            }

            Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                Text(L("通知策略", "Notification Policy"), style = MaterialTheme.typography.labelMedium, color = colors.inkSecondary)
                Row(horizontalArrangement = Arrangement.spacedBy(6.dp), modifier = Modifier.horizontalScroll(rememberScrollState())) {
                    listOf(
                        "" to L("默认", "Default"),
                        "always" to L("每次通知", "Always"),
                        "actionable" to L("仅需关注时", "Actionable Only"),
                        "silent" to L("静默", "Silent"),
                    ).forEach { (k, lbl) ->
                        FilterChip(selected = notifyPolicy == k, onClick = { notifyPolicy = k }, label = { Text(lbl) })
                    }
                }
            }

            // Switches
            if (showChannelDelivery) {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Column(modifier = Modifier.weight(1f).padding(end = 8.dp)) {
                        Text(L("同步推送到原渠道", "Deliver Alerts to Channel"), style = MaterialTheme.typography.bodyMedium, color = colors.inkPrimary)
                        Text(L("默认仅留在 Lever 通知；开启后，仅在触发提醒或异常时回复原渠道", "Stay in Lever by default; when enabled, only alerted or failed runs reply back"), style = MaterialTheme.typography.bodySmall, color = colors.inkTertiary)
                    }
                    Switch(checked = deliverToChannel, onCheckedChange = { deliverToChannel = it })
                }
            }
            if (supportsMemory) {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Column(modifier = Modifier.weight(1f).padding(end = 8.dp)) {
                        Text(L("跨轮记忆（MEMORY.md）", "Cross-Run Memory"), style = MaterialTheme.typography.bodyMedium, color = colors.inkPrimary)
                        Text(L("跨次运行保持上下文，避免重复汇报", "Retain context across runs"), style = MaterialTheme.typography.bodySmall, color = colors.inkTertiary)
                    }
                    Switch(checked = memoryEnabled, onCheckedChange = { memoryEnabled = it })
                }
            }
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Column(modifier = Modifier.weight(1f).padding(end = 8.dp)) {
                    Text(L("写入待办看板", "Create Work Item"), style = MaterialTheme.typography.bodyMedium, color = colors.inkPrimary)
                    Text(L("每次运行在工作看板中生成跟踪条目", "Track runs as work items in Works"), style = MaterialTheme.typography.bodySmall, color = colors.inkTertiary)
                }
                Switch(checked = workItem, onCheckedChange = { workItem = it })
            }
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Column(modifier = Modifier.weight(1f).padding(end = 8.dp)) {
                    Text(L("安静模式（Quiet）", "Quiet Mode"), style = MaterialTheme.typography.bodyMedium, color = colors.inkPrimary)
                    Text(L("仅在需要人工处理或出错时浮现动态", "Only surface activity when attention is required"), style = MaterialTheme.typography.bodySmall, color = colors.inkTertiary)
                }
                Switch(checked = quiet, onCheckedChange = { quiet = it })
            }

            if (existing != null && onDelete != null) {
                OutlinedButton(
                    onClick = { showDeleteConfirm = true },
                    modifier = Modifier.fillMaxWidth().height(44.dp),
                    shape = RoundedCornerShape(12.dp),
                    colors = ButtonDefaults.outlinedButtonColors(contentColor = colors.unreadRed),
                ) {
                    Icon(Icons.Outlined.DeleteOutline, contentDescription = null, modifier = Modifier.size(17.dp))
                    Spacer(Modifier.width(6.dp))
                    Text(L("删除此自动化计划", "Delete Automation Plan"))
                }
            }
        }
    }

    if (showDeleteConfirm && existing != null && onDelete != null) {
        AlertDialog(
            onDismissRequest = { showDeleteConfirm = false },
            containerColor = colors.surface,
            title = { Text(L("删除「${existing.name.ifBlank { existing.id }}」？", "Delete \"${existing.name.ifBlank { existing.id }}\"?"), color = colors.inkPrimary) },
            text = {
                Text(
                    L("删除后将停止该自动化计划的后续触发，此操作无法撤销。", "This automation will stop running and cannot be restored."),
                    color = colors.inkSecondary,
                )
            },
            confirmButton = {
                Button(
                    onClick = {
                        showDeleteConfirm = false
                        onDelete(deviceId, existing)
                    },
                    colors = ButtonDefaults.buttonColors(containerColor = colors.unreadRed, contentColor = Color.White),
                    shape = RoundedCornerShape(10.dp),
                ) {
                    Text(L("确认删除", "Delete"))
                }
            },
            dismissButton = {
                TextButton(onClick = { showDeleteConfirm = false }) {
                    Text(L("取消", "Cancel"), color = colors.inkSecondary)
                }
            },
        )
    }
}
