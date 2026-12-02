package com.rvt.tether.ui

import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Typography
import androidx.compose.material3.darkColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.sp
import java.util.Locale

/**
 * 与桌面端 web/src/styles.css 一致的深色配色。
 * 两端同时开着的时候，视觉上是同一套东西。
 */
object Rvt {
    val Bg = Color(0xFF0B0F14)
    val BgSoft = Color(0xFF101720)
    val Card = Color(0xFF141B24)
    val Card2 = Color(0xFF1A2330)
    val Line = Color(0xFF25303E)
    val LineSoft = Color(0xFF1D2632)

    val Text = Color(0xFFE9EFF5)
    val Dim = Color(0xFFA9B6C2)
    val Mute = Color(0xFF7F8D9C)

    val Accent = Color(0xFF2F81F7)
    val AccentSoft = Color(0xFF58A6FF)
    val Ok = Color(0xFF3FB950)
    val Warn = Color(0xFFD29922)
    val Bad = Color(0xFFF85149)

    val Up = Color(0xFF58A6FF)
    val Down = Color(0xFF3FB950)
}

private val RvtTypography = Typography(
    headlineSmall = TextStyle(fontSize = 21.sp, fontWeight = FontWeight.SemiBold),
    titleMedium = TextStyle(fontSize = 15.sp, fontWeight = FontWeight.Medium),
    bodyMedium = TextStyle(fontSize = 13.sp, lineHeight = 19.sp),
    labelSmall = TextStyle(fontSize = 11.sp, fontWeight = FontWeight.Medium),
)

@Composable
fun RvtTheme(content: @Composable () -> Unit) {
    MaterialTheme(
        colorScheme = darkColorScheme(
            primary = Rvt.Accent,
            onPrimary = Color.White,
            secondary = Rvt.Ok,
            background = Rvt.Bg,
            onBackground = Rvt.Text,
            surface = Rvt.Card,
            onSurface = Rvt.Text,
            surfaceVariant = Rvt.Card2,
            onSurfaceVariant = Rvt.Dim,
            outline = Rvt.Line,
            error = Rvt.Bad,
        ),
        typography = RvtTypography,
        content = content,
    )
}

/**
 * 瞬时速率拆成「数值 + 单位」两段。
 * 系统字体放大到 1.45x 时整串 "1.24 MiB/s" 会超出卡片宽度，
 * 拆开之后单位可以用更小的字号独立收窄。
 */
fun speedParts(bytesPerSec: Double): Pair<String, String> {
    if (bytesPerSec < 1.0) return "0" to "B/s"
    val units = arrayOf("B/s", "KiB/s", "MiB/s", "GiB/s")
    var v = bytesPerSec
    var i = 0
    while (v >= 1024 && i < units.size - 1) {
        v /= 1024
        i++
    }
    val pattern = when {
        v >= 100 -> "%.0f"
        v >= 10 -> "%.1f"
        else -> "%.2f"
    }
    return String.format(Locale.US, pattern, v) to units[i]
}

fun formatUptime(seconds: Long): String {
    val h = seconds / 3600
    val m = (seconds % 3600) / 60
    val s = seconds % 60
    return when {
        h > 0 -> "${h} 小时 ${m} 分"
        m > 0 -> "${m} 分 ${s} 秒"
        else -> "${s} 秒"
    }
}
