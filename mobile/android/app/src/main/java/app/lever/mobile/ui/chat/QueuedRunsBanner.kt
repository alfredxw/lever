package app.lever.mobile.ui.chat

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.Close
import androidx.compose.material.icons.outlined.FastForward
import androidx.compose.material.icons.outlined.Schedule
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import app.lever.mobile.i18n.L
import app.lever.mobile.model.ArchiveRecord
import app.lever.mobile.theme.LeverTheme
import app.lever.mobile.theme.iosPressClickable

/**
 * Queued follow-up messages bar above Composer mirroring iOS QueuedMessagesView.swift:
 * supports Steer (interrupt/send next), Cancel queued message, and Resume paused queue.
 */
@Composable
fun QueuedRunsBanner(
    queuedRuns: List<ArchiveRecord>,
    queuePaused: Boolean,
    onSteer: (String) -> Unit,
    onCancel: (String) -> Unit,
    onResumeQueue: (() -> Unit)? = null,
) {
    val colors = LeverTheme.colors
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .padding(horizontal = 12.dp, vertical = 4.dp)
            .clip(RoundedCornerShape(14.dp))
            .background(colors.surface)
            .border(0.5.dp, colors.hairlineStrong, RoundedCornerShape(14.dp))
            .padding(horizontal = 12.dp, vertical = 8.dp),
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(5.dp)) {
                Icon(Icons.Outlined.Schedule, contentDescription = null, tint = colors.inkSecondary, modifier = Modifier.size(14.dp))
                Text(
                    text = if (queuePaused) {
                        L("队列已暂停 ${queuedRuns.size}", "Queue paused ${queuedRuns.size}")
                    } else {
                        L("队列 ${queuedRuns.size}", "Queue ${queuedRuns.size}")
                    },
                    style = MaterialTheme.typography.labelMedium,
                    color = if (queuePaused) colors.approvalAmber else colors.inkSecondary,
                )
            }
            if (queuePaused && onResumeQueue != null) {
                Text(
                    text = L("恢复执行", "Resume"),
                    fontSize = 12.sp,
                    fontWeight = FontWeight.Medium,
                    color = colors.inkPrimary,
                    modifier = Modifier
                        .clip(RoundedCornerShape(8.dp))
                        .background(colors.surfaceInset)
                        .iosPressClickable { onResumeQueue() }
                        .padding(horizontal = 8.dp, vertical = 3.dp),
                )
            }
        }

        queuedRuns.take(3).forEach { run ->
            Row(
                modifier = Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                Text(
                    text = run.text.orEmpty().trim().ifEmpty { L("排队消息", "Queued message") },
                    style = MaterialTheme.typography.bodySmall,
                    color = colors.inkPrimary,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f),
                )
                Icon(
                    imageVector = Icons.Outlined.FastForward,
                    contentDescription = L("插队发送", "Send next"),
                    tint = colors.inkPrimary,
                    modifier = Modifier
                        .size(18.dp)
                        .iosPressClickable { onSteer(run.id) },
                )
                Icon(
                    imageVector = Icons.Outlined.Close,
                    contentDescription = L("取消排队", "Cancel queued"),
                    tint = colors.inkTertiary,
                    modifier = Modifier
                        .size(18.dp)
                        .iosPressClickable { onCancel(run.id) },
                )
            }
        }
    }
}
