package app.lever.mobile.ui.chat

import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.rounded.Close
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import app.lever.mobile.i18n.L
import app.lever.mobile.model.SessionRecap
import app.lever.mobile.theme.LeverTheme

@Composable
fun SessionRecapCard(
    recap: SessionRecap,
    onDismiss: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val colors = LeverTheme.colors
    Surface(
        modifier = modifier
            .fillMaxWidth()
            .padding(horizontal = 12.dp, vertical = 4.dp),
        shape = RoundedCornerShape(12.dp),
        color = colors.surfaceInset,
        border = BorderStroke(0.5.dp, colors.hairline),
    ) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(start = 12.dp, top = 8.dp, bottom = 8.dp, end = 6.dp),
            verticalAlignment = Alignment.Top,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            Column(
                modifier = Modifier.weight(1f),
                verticalArrangement = Arrangement.spacedBy(3.dp),
            ) {
                val ask = recap.ask?.trim().orEmpty()
                if (ask.isNotEmpty()) {
                    Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                        Text(
                            text = L("最初目标", "Original goal"),
                            fontSize = 11.sp,
                            fontWeight = FontWeight.Medium,
                            color = colors.inkSecondary,
                        )
                        Text(
                            text = ask,
                            fontSize = 12.sp,
                            color = colors.inkSecondary,
                            maxLines = 2,
                            overflow = TextOverflow.Ellipsis,
                        )
                    }
                }
                Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                    Text(
                        text = L("当前进展", "Where things stand"),
                        fontSize = 11.sp,
                        fontWeight = FontWeight.Medium,
                        color = colors.inkTertiary,
                    )
                    Text(
                        text = recap.recap,
                        fontSize = 13.sp,
                        lineHeight = 18.sp,
                        color = colors.inkPrimary,
                    )
                }
            }
            IconButton(
                onClick = onDismiss,
                modifier = Modifier.size(26.dp),
            ) {
                Icon(
                    imageVector = Icons.Rounded.Close,
                    contentDescription = L("收起回看摘要", "Dismiss return recap"),
                    tint = colors.inkTertiary,
                    modifier = Modifier.size(15.dp),
                )
            }
        }
    }
}
