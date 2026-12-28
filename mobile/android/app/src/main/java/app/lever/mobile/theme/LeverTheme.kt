package app.lever.mobile.theme

import android.content.Context
import android.os.Build
import android.os.VibrationEffect
import android.os.Vibrator
import android.os.VibratorManager
import android.view.HapticFeedbackConstants
import android.view.View
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.spring
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.gestures.waitForUpOrCancellation
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Typography
import androidx.compose.material3.darkColorScheme
import androidx.compose.material3.lightColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.Modifier
import androidx.compose.ui.composed
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.sp
import app.lever.mobile.model.AppThemePreference

/**
 * Exact Light & Dark monochrome grayscale foundation ported from iOS LeverTheme.swift.
 * Material You dynamic color is intentionally disabled; color lives strictly in
 * Agent avatars and restrained semantic status cues.
 */
@Immutable
data class LeverColors(
    val isDark: Boolean,
    val canvas: Color,
    val surface: Color,
    val surfaceElevated: Color,
    val surfaceInset: Color,
    val surfacePill: Color,
    val glassControlFill: Color,
    val segmentedThumb: Color,
    val inkPrimary: Color,
    val inkSecondary: Color,
    val inkTertiary: Color,
    val hairline: Color,
    val hairlineStrong: Color,
    val userBubbleBg: Color,
    val userBubbleInk: Color,
    val userBubbleBorder: Color,
    val userBubbleCodeBg: Color,
    val userBubbleLink: Color,
    val runningEmerald: Color,
    val runningEmeraldSoft: Color,
    val approvalAmber: Color,
    val approvalAmberSoft: Color,
    val unreadRed: Color,
    val unreadRedSoft: Color,
    val accentBlue: Color,
    val accentBlueSoft: Color,
)

val LightLeverColors = LeverColors(
    isDark = false,
    canvas = Color(0xFFF5F5F7),
    surface = Color(0xFFFFFFFF),
    surfaceElevated = Color(0xFFF7F7F8),
    surfaceInset = Color(0xFFF0F0F2),
    surfacePill = Color(0xFFEAECEF),
    glassControlFill = Color.Black.copy(alpha = 0.065f),
    segmentedThumb = Color(0xFFFFFFFF),
    inkPrimary = Color(0xFF111114),
    inkSecondary = Color(0xFF52525B),
    inkTertiary = Color(0xFF8A8A93),
    hairline = Color.Black.copy(alpha = 0.075f),
    hairlineStrong = Color.Black.copy(alpha = 0.135f),
    userBubbleBg = Color(0xFF111114),
    userBubbleInk = Color(0xFFFFFFFF),
    userBubbleBorder = Color.Black.copy(alpha = 0.12f),
    userBubbleCodeBg = Color.White.copy(alpha = 0.16f),
    userBubbleLink = Color(0xFF60A5FA),
    runningEmerald = Color(0xFF10B981),
    runningEmeraldSoft = Color(0xFF10B981).copy(alpha = 0.13f),
    approvalAmber = Color(0xFFD97706),
    approvalAmberSoft = Color(0xFFF59E0B).copy(alpha = 0.14f),
    unreadRed = Color(0xFFDC2626),
    unreadRedSoft = Color(0xFFDC2626).copy(alpha = 0.12f),
    accentBlue = Color(0xFF2563EB),
    accentBlueSoft = Color(0xFF2563EB).copy(alpha = 0.12f),
)

val DarkLeverColors = LeverColors(
    isDark = true,
    canvas = Color(0xFF0C0C0E),
    surface = Color(0xFF141417),
    surfaceElevated = Color(0xFF1A1A1E),
    surfaceInset = Color(0xFF222227),
    surfacePill = Color(0xFF2A2A30),
    glassControlFill = Color.White.copy(alpha = 0.11f),
    segmentedThumb = Color(0xFF36363E),
    inkPrimary = Color(0xFFF4F4F6),
    inkSecondary = Color(0xFFA1A1AA),
    inkTertiary = Color(0xFF71717A),
    hairline = Color.White.copy(alpha = 0.085f),
    hairlineStrong = Color.White.copy(alpha = 0.145f),
    userBubbleBg = Color(0xFFF4F4F6),
    userBubbleInk = Color(0xFF111114),
    userBubbleBorder = Color.White.copy(alpha = 0.24f),
    userBubbleCodeBg = Color.Black.copy(alpha = 0.08f),
    userBubbleLink = Color(0xFF1D4ED8),
    runningEmerald = Color(0xFF34D399),
    runningEmeraldSoft = Color(0xFF34D399).copy(alpha = 0.16f),
    approvalAmber = Color(0xFFFBBF24),
    approvalAmberSoft = Color(0xFFFBBF24).copy(alpha = 0.16f),
    unreadRed = Color(0xFFF87171),
    unreadRedSoft = Color(0xFFF87171).copy(alpha = 0.16f),
    accentBlue = Color(0xFF60A5FA),
    accentBlueSoft = Color(0xFF60A5FA).copy(alpha = 0.16f),
)

val LocalLeverColors = staticCompositionLocalOf { LightLeverColors }

object LeverTheme {
    val colors: LeverColors
        @Composable get() = LocalLeverColors.current
}

private val LeverTypography = Typography(
    headlineSmall = TextStyle(fontWeight = FontWeight.SemiBold, fontSize = 20.sp, lineHeight = 26.sp, letterSpacing = (-0.2).sp),
    titleMedium = TextStyle(fontWeight = FontWeight.SemiBold, fontSize = 16.sp, lineHeight = 22.sp, letterSpacing = (-0.1).sp),
    titleSmall = TextStyle(fontWeight = FontWeight.Medium, fontSize = 14.5.sp, lineHeight = 20.sp),
    bodyLarge = TextStyle(fontWeight = FontWeight.Normal, fontSize = 15.5.sp, lineHeight = 22.5.sp),
    bodyMedium = TextStyle(fontWeight = FontWeight.Normal, fontSize = 14.sp, lineHeight = 20.sp),
    bodySmall = TextStyle(fontWeight = FontWeight.Normal, fontSize = 12.5.sp, lineHeight = 17.5.sp),
    labelMedium = TextStyle(fontWeight = FontWeight.Medium, fontSize = 12.sp, lineHeight = 16.sp),
    labelSmall = TextStyle(fontWeight = FontWeight.Medium, fontSize = 11.sp, lineHeight = 14.sp, fontFeatureSettings = "tnum"),
)

val TabularNumberStyle = TextStyle(fontFeatureSettings = "tnum")
val MonoCodeFamily = FontFamily.Monospace

@Composable
fun LeverAppTheme(
    preference: AppThemePreference = AppThemePreference.SYSTEM,
    content: @Composable () -> Unit,
) {
    val dark = when (preference) {
        AppThemePreference.SYSTEM -> isSystemInDarkTheme()
        AppThemePreference.LIGHT -> false
        AppThemePreference.DARK -> true
    }
    val leverColors = if (dark) DarkLeverColors else LightLeverColors
    val m3Scheme = if (dark) {
        darkColorScheme(
            primary = leverColors.inkPrimary,
            onPrimary = leverColors.canvas,
            secondary = leverColors.inkSecondary,
            onSecondary = leverColors.canvas,
            background = leverColors.canvas,
            onBackground = leverColors.inkPrimary,
            surface = leverColors.surface,
            onSurface = leverColors.inkPrimary,
            surfaceVariant = leverColors.surfaceInset,
            onSurfaceVariant = leverColors.inkSecondary,
            outline = leverColors.hairlineStrong,
            outlineVariant = leverColors.hairline,
            error = leverColors.unreadRed,
        )
    } else {
        lightColorScheme(
            primary = leverColors.inkPrimary,
            onPrimary = leverColors.surface,
            secondary = leverColors.inkSecondary,
            onSecondary = leverColors.surface,
            background = leverColors.canvas,
            onBackground = leverColors.inkPrimary,
            surface = leverColors.surface,
            onSurface = leverColors.inkPrimary,
            surfaceVariant = leverColors.surfaceInset,
            onSurfaceVariant = leverColors.inkSecondary,
            outline = leverColors.hairlineStrong,
            outlineVariant = leverColors.hairline,
            error = leverColors.unreadRed,
        )
    }

    CompositionLocalProvider(LocalLeverColors provides leverColors) {
        MaterialTheme(
            colorScheme = m3Scheme,
            typography = LeverTypography,
            content = content,
        )
    }
}

/**
 * Restrained iOS-style tactile press feedback (subtle scale + opacity dim)
 * replacing loud Material ripples on monochrome controls.
 */
fun Modifier.iosPressClickable(
    enabled: Boolean = true,
    scaleDown: Float = 0.97f,
    onClick: () -> Unit,
): Modifier = composed {
    var pressed by remember { mutableStateOf(false) }
    val scale by animateFloatAsState(
        targetValue = if (pressed && enabled) scaleDown else 1f,
        animationSpec = spring(dampingRatio = 0.72f, stiffness = 600f),
        label = "iosPressScale",
    )
    val alpha by animateFloatAsState(
        targetValue = if (pressed && enabled) 0.78f else 1f,
        animationSpec = spring(dampingRatio = 0.85f, stiffness = 700f),
        label = "iosPressAlpha",
    )
    this
        .graphicsLayer {
            scaleX = scale
            scaleY = scale
            this.alpha = alpha
        }
        .pointerInput(enabled) {
            if (!enabled) return@pointerInput
            awaitPointerEventScope {
                while (true) {
                    awaitFirstDown(requireUnconsumed = false)
                    pressed = true
                    waitForUpOrCancellation()
                    pressed = false
                }
            }
        }
        .clickable(
            enabled = enabled,
            interactionSource = remember { MutableInteractionSource() },
            indication = null,
            onClick = onClick,
        )
}

object LeverHaptics {
    fun light(view: View) {
        view.performHapticFeedback(HapticFeedbackConstants.CLOCK_TICK)
    }

    fun longPress(view: View) {
        view.performHapticFeedback(HapticFeedbackConstants.LONG_PRESS)
    }

    fun confirm(view: View) {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
            view.performHapticFeedback(HapticFeedbackConstants.CONFIRM)
        } else {
            view.performHapticFeedback(HapticFeedbackConstants.VIRTUAL_KEY)
        }
    }

    fun reject(view: View) {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
            view.performHapticFeedback(HapticFeedbackConstants.REJECT)
        } else {
            view.performHapticFeedback(HapticFeedbackConstants.LONG_PRESS)
        }
    }
}
