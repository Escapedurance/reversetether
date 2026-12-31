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
import androidx.compose.ui.draw.drawWithContent
import androidx.compose.ui.draw.shadow
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.Shape
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.drawscope.DrawScope
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import java.util.Locale

/**
 * 柔粉 · 纯白 · 金属银 · 银丝雕花边框 · 磨砂玻璃 华丽奇幻美学系统，
 * 与桌面端 web/src/tokens.css + design-system.css 保持完全一致。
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
    val silver: Color,
    val filigreeLine: Color,
    val filigreeAccent: Color,
    val shadowInk: Color,
    val text: Color,
    val dim: Color,
    val mute: Color,
    val champagne: Color,
    val champagneDeep: Color,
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
    val downColor: Color,
    val upColor: Color,
) {
    val down: Color get() = downColor
    val up: Color get() = upColor
}

/** 晨露柔粉 · 银丝纯白（默认白昼奇幻主题） */
val LightPalette = RvtPalette(
    isDark = false,
    bg = Color(0xFFFDF6F9),
    bgSubtle = Color(0xFFF7ECF2),
    card = Color(0xD4FFFFFF),
    cardAlt = Color(0xECFFFFFF),
    surface = Color(0xB8FFF8FC),
    surfaceDeep = Color(0xFFF0E4EC),
    dotGrid = Color.Transparent,
    line = Color(0xA6BAC4D6),
    lineStrong = Color(0xC0D698B8),
    lineSoft = Color(0x78C4CCDC),
    silver = Color(0xFFC8D1E1),
    filigreeLine = Color(0x8AB6C0D4),
    filigreeAccent = Color(0x8CE28EB6),
    shadowInk = Color(0xFFB28EA8),
    text = Color(0xFF2C2130),
    dim = Color(0xFF53425A),
    mute = Color(0xFF826F8B),
    champagne = Color(0xFFE07AA7),
    champagneDeep = Color(0xFFCB6595),
    emerald = Color(0xFF1F9D84),
    emeraldDeep = Color(0xFF167C67),
    emeraldSoft = Color(0x1F1F9D84),
    emeraldBorder = Color(0x4D1F9D84),
    lake = Color(0xFFC85C91),
    lakeSoft = Color(0x24E07AA7),
    lakeBorder = Color(0x5CE07AA7),
    warn = Color(0xFFC77D33),
    warnText = Color(0xFF9A5818),
    warnSoft = Color(0x21D99244),
    warnBorder = Color(0x57D99244),
    bad = Color(0xFFCF3D67),
    badText = Color(0xFFA6264B),
    badSoft = Color(0x1ACF3D67),
    badBorder = Color(0x4DCF3D67),
    downColor = Color(0xFFD66598),
    upColor = Color(0xFF7D8EC4),
)

/** 月夜蔷薇 · 暗银星纱（深色奇幻主题） */
val DarkPalette = RvtPalette(
    isDark = true,
    bg = Color(0xFF16111C),
    bgSubtle = Color(0xFF0E0A13),
    card = Color(0xBD221A2C),
    cardAlt = Color(0xD62E243A),
    surface = Color(0x12FFF4FA),
    surfaceDeep = Color(0xFF231B2D),
    dotGrid = Color.Transparent,
    line = Color(0x36D8E0F0),
    lineStrong = Color(0x73F0A8CC),
    lineSoft = Color(0x22D8E0F0),
    silver = Color(0xFFCFD7E6),
    filigreeLine = Color(0x42D8E0F0),
    filigreeAccent = Color(0x66F2A4C8),
    shadowInk = Color(0xFF06030C),
    text = Color(0xFFFDF7FA),
    dim = Color(0xFFE8DAE7),
    mute = Color(0xFFBBA8C4),
    champagne = Color(0xFFF0A1C6),
    champagneDeep = Color(0xFFCF6D9C),
    emerald = Color(0xFF4FD6B8),
    emeraldDeep = Color(0xFF7BE8CF),
    emeraldSoft = Color(0x264FD6B8),
    emeraldBorder = Color(0x5C4FD6B8),
    lake = Color(0xFFF2A4C8),
    lakeSoft = Color(0x29F2A4C8),
    lakeBorder = Color(0x61F2A4C8),
    warn = Color(0xFFF4B76B),
    warnText = Color(0xFFFBD094),
    warnSoft = Color(0x24F4B76B),
    warnBorder = Color(0x59F4B76B),
    bad = Color(0xFFF47293),
    badText = Color(0xFFFDA8BE),
    badSoft = Color(0x26F47293),
    badBorder = Color(0x61F47293),
    downColor = Color(0xFFF39CC4),
    upColor = Color(0xFFB7C4EB),
)

val LocalRvtColors = staticCompositionLocalOf { LightPalette }

/** 当前主题语义色快捷访问器。 */
object Rvt {
    val c: RvtPalette
        @Composable get() = LocalRvtColors.current
}

/** 圆角档位 */
object RvtRadius {
    val Pill = 999.dp
    val Hero = 28.dp
    val Card = 24.dp
    val Button = 16.dp
    val Small = 14.dp
}

/** 绘制银丝雕花内框与卷草星菱四角纹饰（零额外图层，纯矢量抗锯齿）。 */
private fun DrawScope.drawSilverFiligree(
    cornerDp: Dp,
    lineColor: Color,
    accentColor: Color,
    allCorners: Boolean,
) {
    val inset = 4.5.dp.toPx()
    val w = size.width - inset * 2
    val h = size.height - inset * 2
    if (w <= 24f || h <= 24f) return

    val innerRadius = (cornerDp.toPx() - inset).coerceAtLeast(8f)
    drawRoundRect(
        color = lineColor.copy(alpha = lineColor.alpha * 0.62f),
        topLeft = Offset(inset, inset),
        size = Size(w, h),
        cornerRadius = CornerRadius(innerRadius, innerRadius),
        style = Stroke(width = 0.75.dp.toPx()),
    )

    val arm = 15.dp.toPx()
    val arcOff = 9.dp.toPx()
    val sw = 1.dp.toPx()
    val accentSw = 0.85.dp.toPx()

    fun drawCorner(cx: Float, cy: Float, dx: Float, dy: Float, withDiamond: Boolean) {
        val p = Path().apply {
            moveTo(cx, cy + dy * arm)
            quadraticTo(cx, cy, cx + dx * arm, cy)
        }
        drawPath(p, color = lineColor, style = Stroke(width = sw, cap = StrokeCap.Round))

        val innerArc = Path().apply {
            moveTo(cx + dx * 3.5.dp.toPx(), cy + dy * (arcOff + 4.dp.toPx()))
            quadraticTo(
                cx + dx * 3.5.dp.toPx(),
                cy + dy * 3.5.dp.toPx(),
                cx + dx * (arcOff + 4.dp.toPx()),
                cy + dy * 3.5.dp.toPx(),
            )
        }
        drawPath(innerArc, color = accentColor, style = Stroke(width = accentSw, cap = StrokeCap.Round))

        if (withDiamond) {
            val d = 2.2.dp.toPx()
            val dcx = cx + dx * 6.5.dp.toPx()
            val dcy = cy + dy * 6.5.dp.toPx()
            val diamond = Path().apply {
                moveTo(dcx, dcy - d)
                lineTo(dcx + d * 0.85f, dcy)
                lineTo(dcx, dcy + d)
                lineTo(dcx - d * 0.85f, dcy)
                close()
            }
            drawPath(diamond, color = accentColor)
        }
    }

    val m = 6.dp.toPx()
    drawCorner(m, m, 1f, 1f, withDiamond = allCorners)
    drawCorner(size.width - m, m, -1f, 1f, withDiamond = allCorners)
    if (allCorners) {
        drawCorner(m, size.height - m, 1f, -1f, withDiamond = false)
        drawCorner(size.width - m, size.height - m, -1f, -1f, withDiamond = false)
    }
}

/** 柔粉磨砂玻璃面板：金属银外框 + 顶边纯白高光 + 内嵌银丝雕花角饰。 */
@Composable
fun Modifier.telemetryCard(
    shape: Shape,
    background: Color = Rvt.c.card,
    borderColor: Color = Rvt.c.line,
    elevation: Dp = if (Rvt.c.isDark) 12.dp else 8.dp,
    shadowColor: Color = Rvt.c.shadowInk,
    filigree: Boolean = true,
    ornateCorners: Boolean = false,
    cornerRadius: Dp = RvtRadius.Card,
): Modifier {
    val c = Rvt.c
    val isDark = c.isDark
    val borderBrush = Brush.verticalGradient(
        colors = listOf(
            if (isDark) Color(0x52F2F5FB) else Color.White.copy(alpha = 0.98f),
            borderColor,
            if (isDark) Color(0x40100818) else c.silver.copy(alpha = 0.72f),
        ),
    )
    return this
        .shadow(
            elevation = elevation,
            shape = shape,
            clip = false,
            ambientColor = shadowColor.copy(alpha = if (isDark) 0.45f else 0.16f),
            spotColor = shadowColor.copy(alpha = if (isDark) 0.55f else 0.22f),
        )
        .clip(shape)
        .background(background)
        .border(1.dp, borderBrush, shape)
        .then(
            if (filigree) {
                Modifier.drawWithContent {
                    drawContent()
                    drawSilverFiligree(cornerRadius, c.filigreeLine, c.filigreeAccent, ornateCorners)
                }
            } else {
                Modifier
            },
        )
}

@Composable
fun Modifier.telemetryGradientCard(
    shape: Shape,
    brush: Brush,
    borderColor: Color = Rvt.c.line,
    elevation: Dp = if (Rvt.c.isDark) 14.dp else 10.dp,
    shadowColor: Color = Rvt.c.shadowInk,
    filigree: Boolean = false,
    ornateCorners: Boolean = false,
    cornerRadius: Dp = RvtRadius.Hero,
): Modifier {
    val c = Rvt.c
    val isDark = c.isDark
    val borderBrush = Brush.verticalGradient(
        colors = listOf(
            if (isDark) Color(0x66FFFFFF) else Color.White.copy(alpha = 0.98f),
            borderColor,
            if (isDark) Color(0x45100818) else c.silver.copy(alpha = 0.78f),
        ),
    )
    return this
        .shadow(
            elevation = elevation,
            shape = shape,
            clip = false,
            ambientColor = shadowColor.copy(alpha = if (isDark) 0.45f else 0.18f),
            spotColor = shadowColor.copy(alpha = if (isDark) 0.55f else 0.25f),
        )
        .clip(shape)
        .background(brush)
        .border(1.dp, borderBrush, shape)
        .then(
            if (filigree) {
                Modifier.drawWithContent {
                    drawContent()
                    drawSilverFiligree(cornerRadius, c.filigreeLine, c.filigreeAccent, ornateCorners)
                }
            } else {
                Modifier
            },
        )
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
        targetValue = if (pressed && enabled && !reduce) 0.965f else 1f,
        animationSpec = spring(dampingRatio = 0.68f, stiffness = Spring.StiffnessMedium),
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
    headlineSmall = TextStyle(
        fontFamily = FontFamily.Serif,
        fontSize = 22.sp,
        fontWeight = FontWeight.Bold,
        letterSpacing = 0.2.sp,
    ),
    titleMedium = TextStyle(
        fontFamily = FontFamily.Serif,
        fontSize = 16.sp,
        fontWeight = FontWeight.SemiBold,
    ),
    bodyMedium = TextStyle(fontSize = 14.sp, lineHeight = 21.sp),
    labelSmall = TextStyle(fontSize = 12.sp, fontWeight = FontWeight.SemiBold, letterSpacing = 0.2.sp),
)

@Composable
fun RvtTheme(
    darkTheme: Boolean = false,
    content: @Composable () -> Unit,
) {
    val palette = if (darkTheme) DarkPalette else LightPalette
    val scheme = if (darkTheme) {
        darkColorScheme(
            primary = palette.champagne,
            onPrimary = Color(0xFF1F0E1B),
            secondary = palette.silver,
            onSecondary = Color(0xFF16111C),
            tertiary = palette.emerald,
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
            primary = palette.champagne,
            onPrimary = Color.White,
            secondary = palette.silver,
            onSecondary = palette.text,
            tertiary = palette.emerald,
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
