package com.rvt.tether.ui

import android.provider.Settings
import androidx.compose.animation.core.Spring
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.spring
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.InteractionSource
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.interaction.collectIsPressedAsState
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Typography
import androidx.compose.material3.darkColorScheme
import androidx.compose.material3.lightColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.shadow
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Shape
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import java.util.Locale

/**
 * 玻璃拟态 — 夜色里的光学 (Liquid Glass Optical Design System)，与桌面端 web/src/design-system.css 保持一致：
 * - 降低香槟金占比：香槟金 (#E4B863) 仅用于主行动按钮 (CTA)；
 * - 运行态/下行使用清透翡翠绿 (#2DD4A8)，品牌/上行/辅助链接使用清透冰蓝 (#5CC8FF)。
 */
@Immutable
data class RvtPalette(
    val isDark: Boolean,
    val bg: Color,
    val bgSubtle: Color,
    val card: Color,
    val cardAlt: Color,
    val surface: Color,
    val surfaceDeep: Color,
    val dotGrid: Color,
    val line: Color,
    val lineStrong: Color,
    val lineSoft: Color,
    val shadowInk: Color,
    val text: Color,
    val dim: Color,
    val mute: Color,
    val champagne: Color,
    val emerald: Color,
    val emeraldDeep: Color,
    val emeraldSoft: Color,
    val emeraldBorder: Color,
    val lake: Color,
    val lakeSoft: Color,
    val lakeBorder: Color,
    val warn: Color,
    val warnText: Color,
    val warnSoft: Color,
    val warnBorder: Color,
    val bad: Color,
    val badText: Color,
    val badSoft: Color,
    val badBorder: Color,
) {
    val down: Color get() = emerald
    val up: Color get() = lake
}

val DarkPalette = RvtPalette(
    isDark = true,
    bg = Color(0xFF0B1322),
    bgSubtle = Color(0xFF060A13),
    card = Color(0x14FFFFFF),
    cardAlt = Color(0x1EFFFFFF),
    surface = Color(0x0DFFFFFF),
    surfaceDeep = Color(0xFF16233A),
    dotGrid = Color.Transparent,
    line = Color(0x26FFFFFF),
    lineStrong = Color(0x4DFFFFFF),
    lineSoft = Color(0x1AFFFFFF),
    shadowInk = Color(0xFF030712),
    text = Color(0xFFFFFFFF),
    dim = Color(0xFFDBE7F6),
    mute = Color(0xFF7C9CC4),
    champagne = Color(0xFFE4B863),
    emerald = Color(0xFF2DD4A8),
    emeraldDeep = Color(0xFF6EE7C8),
    emeraldSoft = Color(0x242DD4A8),
    emeraldBorder = Color(0x572DD4A8),
    lake = Color(0xFF5CC8FF),
    lakeSoft = Color(0x245CC8FF),
    lakeBorder = Color(0x575CC8FF),
    warn = Color(0xFFE4B863),
    warnText = Color(0xFFF3D28C),
    warnSoft = Color(0x1FE4B863),
    warnBorder = Color(0x52E4B863),
    bad = Color(0xFFF26B7A),
    badText = Color(0xFFFDA4AF),
    badSoft = Color(0x24F26B7A),
    badBorder = Color(0x5CF26B7A),
)

val LightPalette = RvtPalette(
    isDark = false,
    bg = Color(0xFFEEF2F8),
    bgSubtle = Color(0xFFE4EBF4),
    card = Color(0xB3FFFFFF),
    cardAlt = Color(0xCCFFFFFF),
    surface = Color(0x80FFFFFF),
    surfaceDeep = Color(0xFFDCE5F2),
    dotGrid = Color.Transparent,
    line = Color(0x1A0B1322),
    lineStrong = Color(0x330B1322),
    lineSoft = Color(0x120B1322),
    shadowInk = Color(0xFF0B1322),
    text = Color(0xFF0B1322),
    dim = Color(0xFF263954),
    mute = Color(0xFF526F96),
    champagne = Color(0xFFE4B863),
    emerald = Color(0xFF059669),
    emeraldDeep = Color(0xFF047857),
    emeraldSoft = Color(0x1C059669),
    emeraldBorder = Color(0x47059669),
    lake = Color(0xFF0284C7),
    lakeSoft = Color(0x1C0284C7),
    lakeBorder = Color(0x420284C7),
    warn = Color(0xFFB9821E),
    warnText = Color(0xFF855809),
    warnSoft = Color(0x1FC9922E),
    warnBorder = Color(0x4DC9922E),
    bad = Color(0xFFDC264C),
    badText = Color(0xFF9F1239),
    badSoft = Color(0x17DC264C),
    badBorder = Color(0x40DC264C),
)

val LocalRvtColors = staticCompositionLocalOf { DarkPalette }

/** 当前主题语义色快捷访问器。 */
object Rvt {
    val c: RvtPalette
        @Composable get() = LocalRvtColors.current
}

/** 圆角档位，对齐玻璃拟态规范（panels 28-32dp / cards 24dp / pills 999dp / inputs 14dp）。 */
object RvtRadius {
    val Pill = 999.dp
    val Hero = 28.dp
    val Card = 24.dp
    val Button = 16.dp
    val Small = 14.dp
}

/** 玻璃拟态面板容器：外层深阴影 + 顶边白色高光 / 底边深色暗缘的定向光学描边。 */
@Composable
fun Modifier.telemetryCard(
    shape: Shape,
    background: Color = Rvt.c.card,
    borderColor: Color = Rvt.c.line,
    elevation: Dp = if (Rvt.c.isDark) 12.dp else 6.dp,
    shadowColor: Color = Rvt.c.shadowInk,
): Modifier {
    val isDark = Rvt.c.isDark
    val borderBrush = Brush.verticalGradient(
        colors = listOf(
            if (isDark) Color.White.copy(alpha = 0.24f) else Color.White.copy(alpha = 0.92f),
            borderColor,
            if (isDark) Color(0x59020610) else Color(0x140B1322),
        ),
    )
    return this
        .shadow(
            elevation = elevation,
            shape = shape,
            clip = false,
            ambientColor = shadowColor.copy(alpha = if (isDark) 0.45f else 0.08f),
            spotColor = shadowColor.copy(alpha = if (isDark) 0.55f else 0.12f),
        )
        .clip(shape)
        .background(background)
        .border(1.dp, borderBrush, shape)
}

@Composable
fun Modifier.telemetryGradientCard(
    shape: Shape,
    brush: Brush,
    borderColor: Color = Rvt.c.line,
    elevation: Dp = if (Rvt.c.isDark) 14.dp else 8.dp,
    shadowColor: Color = Rvt.c.shadowInk,
): Modifier {
    val isDark = Rvt.c.isDark
    val borderBrush = Brush.verticalGradient(
        colors = listOf(
            if (isDark) Color.White.copy(alpha = 0.28f) else Color.White.copy(alpha = 0.95f),
            borderColor,
            if (isDark) Color(0x59020610) else Color(0x140B1322),
        ),
    )
    return this
        .shadow(
            elevation = elevation,
            shape = shape,
            clip = false,
            ambientColor = shadowColor.copy(alpha = if (isDark) 0.45f else 0.10f),
            spotColor = shadowColor.copy(alpha = if (isDark) 0.55f else 0.14f),
        )
        .clip(shape)
        .background(brush)
        .border(1.dp, borderBrush, shape)
}

/** 检查系统是否开启「关闭动画 / 减少动态效果」无障碍设置。 */
@Composable
fun rememberReducedMotion(): Boolean {
    val context = LocalContext.current
    return remember {
        Settings.Global.getFloat(context.contentResolver, Settings.Global.ANIMATOR_DURATION_SCALE, 1f) == 0f
    }
}

/** 轻盈按压缩放反馈，尊重系统「关闭动画」无障碍设置。 */
@Composable
fun Modifier.pressScale(source: InteractionSource, enabled: Boolean = true): Modifier {
    val reduce = rememberReducedMotion()
    val pressed by source.collectIsPressedAsState()
    val scale by animateFloatAsState(
        targetValue = if (pressed && enabled && !reduce) 0.975f else 1f,
        animationSpec = spring(dampingRatio = 0.7f, stiffness = Spring.StiffnessMediumLow),
        label = "pressScale",
    )
    return graphicsLayer {
        scaleX = scale
        scaleY = scale
    }
}

@Composable
fun Modifier.tactileClickable(enabled: Boolean = true, onClick: () -> Unit): Modifier {
    val source = remember { MutableInteractionSource() }
    return this
        .pressScale(source, enabled)
        .clickable(interactionSource = source, indication = null, enabled = enabled, onClick = onClick)
}

private val RvtTypography = Typography(
    headlineSmall = TextStyle(fontSize = 22.sp, fontWeight = FontWeight.Bold, letterSpacing = (-0.3).sp),
    titleMedium = TextStyle(fontSize = 16.sp, fontWeight = FontWeight.SemiBold),
    bodyMedium = TextStyle(fontSize = 14.sp, lineHeight = 21.sp),
    labelSmall = TextStyle(fontSize = 12.sp, fontWeight = FontWeight.SemiBold, letterSpacing = 0.2.sp),
)

@Composable
fun RvtTheme(
    darkTheme: Boolean = true,
    content: @Composable () -> Unit,
) {
    val palette = if (darkTheme) DarkPalette else LightPalette
    val scheme = if (darkTheme) {
        darkColorScheme(
            primary = palette.emerald,
            onPrimary = Color.White,
            secondary = palette.lake,
            onSecondary = Color.White,
            tertiary = palette.warn,
            background = palette.bg,
            onBackground = palette.text,
            surface = palette.card,
            onSurface = palette.text,
            surfaceVariant = palette.surface,
            onSurfaceVariant = palette.dim,
            outline = palette.line,
            error = palette.bad,
        )
    } else {
        lightColorScheme(
            primary = palette.emerald,
            onPrimary = Color.White,
            secondary = palette.lake,
            onSecondary = Color.White,
            tertiary = palette.warn,
            background = palette.bg,
            onBackground = palette.text,
            surface = palette.card,
            onSurface = palette.text,
            surfaceVariant = palette.surface,
            onSurfaceVariant = palette.dim,
            outline = palette.line,
            error = palette.bad,
        )
    }

    CompositionLocalProvider(LocalRvtColors provides palette) {
        MaterialTheme(
            colorScheme = scheme,
            typography = RvtTypography,
            content = content,
        )
    }
}

/** 瞬时速率拆成「数值 + 单位」两段，大字体下单位独立收窄避免溢出。 */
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
        h > 0 -> String.format(Locale.US, "%d:%02d:%02d", h, m, s)
        m > 0 -> "${m} 分 ${s} 秒"
        else -> "${s} 秒"
    }
}

fun formatCount(n: Long): String = when {
    n >= 1_000_000 -> String.format(Locale.US, "%.1fM", n / 1_000_000.0)
    n >= 1_000 -> String.format(Locale.US, "%.1fK", n / 1_000.0)
    else -> n.toString()
}
