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
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Typography
import androidx.compose.material3.lightColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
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
 * 粘土拟态（Claymorphism）配色，与桌面端 web/src/styles.css 同一套粉彩。
 * 靠色相而不是明度区分层级：粉＝主行动，薰衣草＝次级，薄荷＝成功，柠檬＝提醒，天蓝＝链接。
 */
object Rvt {
    // 粉彩基色
    val Pink = Color(0xFFF8B4D9)
    val Cream = Color(0xFFFEF3C7)
    val Mint = Color(0xFFA7F3D0)
    val Lavender = Color(0xFFC4B5FD)
    val Lemon = Color(0xFFFCD34D)
    val Sky = Color(0xFFB6E9FF)

    // 表面
    val Bg = Cream
    val BgSoft = Color(0xFFFFE6F3)
    val Card = Color(0xFFFFF8E1)
    val Card2 = Color(0xFFFDE4A8)
    val Line = Color(0x247C3F58)
    val LineSoft = Color(0x147C3F58)

    // 文字
    val Text = Color(0xFF7C3F58)
    val Dim = Color(0xFF8D5671)
    val Mute = Color(0xFF946179)

    // 语义
    val Accent = Pink
    val AccentDeep = Color(0xFFC4568F)
    val AccentSoft = Color(0xFFFBC6E2)
    val Ok = Color(0xFF1F8A5F)
    val Warn = Color(0xFF946200)
    val Bad = Color(0xFFC0365F)

    val Up = Color(0xFF7C6BE0)
    val Down = Color(0xFF2FB082)

    // 阴影色
    val ShadowPink = Color(0xFFDB7093)
    val ShadowWarm = Color(0xFFA06E3C)
}

/** 圆角档位：按钮 24、卡片 32、容器 48、输入 16。 */
object ClayRadius {
    val Input = 16.dp
    val Button = 24.dp
    val Card = 32.dp
    val Hero = 48.dp
}

/**
 * 粘土体块：外阴影负责体积，渐变填充 + 左上高光/右下暗缘描边模拟内阴影。
 * Compose 没有 inset shadow，用对角渐变描边近似。
 */
fun Modifier.clay(
    shape: Shape,
    fill: Brush,
    shadowColor: Color = Rvt.ShadowWarm,
    elevation: Dp = 10.dp,
    darkEdge: Color = Rvt.ShadowPink,
): Modifier = this
    .shadow(elevation, shape, clip = false, ambientColor = shadowColor, spotColor = shadowColor)
    .clip(shape)
    .background(fill)
    .border(
        2.5.dp,
        Brush.linearGradient(
            0f to Color.White.copy(alpha = 0.85f),
            0.5f to Color.Transparent,
            1f to darkEdge.copy(alpha = 0.28f),
        ),
        shape,
    )

/** 凹陷：输入框、日志区等内嵌区域。 */
fun Modifier.claySunk(shape: Shape, fill: Color = Color.White.copy(alpha = 0.6f)): Modifier = this
    .clip(shape)
    .background(fill)
    .border(
        2.dp,
        Brush.linearGradient(
            0f to Rvt.ShadowPink.copy(alpha = 0.22f),
            0.5f to Color.Transparent,
            1f to Color.White.copy(alpha = 0.95f),
        ),
        shape,
    )

/**
 * 按下效果：横向拉宽 5%、纵向压扁 10%、下沉 8dp，用带回弹的弹簧还原。
 * 系统关闭动画（动画时长缩放为 0）时直接不做形变。
 */
@Composable
fun Modifier.clayPress(source: InteractionSource, enabled: Boolean = true): Modifier {
    val context = LocalContext.current
    val reduce = remember {
        Settings.Global.getFloat(context.contentResolver, Settings.Global.ANIMATOR_DURATION_SCALE, 1f) == 0f
    }
    val pressed by source.collectIsPressedAsState()
    val t by animateFloatAsState(
        targetValue = if (pressed && enabled && !reduce) 1f else 0f,
        animationSpec = spring(dampingRatio = 0.45f, stiffness = Spring.StiffnessMedium),
        label = "clayPress",
    )
    return graphicsLayer {
        scaleX = 1f + 0.05f * t
        scaleY = 1f - 0.10f * t
        translationY = 8.dp.toPx() * t
    }
}

/** 带按压形变的可点击粘土体块。 */
@Composable
fun Modifier.clayClickable(enabled: Boolean = true, onClick: () -> Unit): Modifier {
    val source = remember { MutableInteractionSource() }
    return this
        .clayPress(source, enabled)
        .clickable(interactionSource = source, indication = null, enabled = enabled, onClick = onClick)
}

private val RvtTypography = Typography(
    headlineSmall = TextStyle(fontSize = 24.sp, fontWeight = FontWeight.ExtraBold),
    titleMedium = TextStyle(fontSize = 18.sp, fontWeight = FontWeight.Bold),
    bodyMedium = TextStyle(fontSize = 15.sp, lineHeight = 24.sp),
    labelSmall = TextStyle(fontSize = 13.sp, fontWeight = FontWeight.Bold, letterSpacing = 0.06.sp),
)

@Composable
fun RvtTheme(content: @Composable () -> Unit) {
    MaterialTheme(
        colorScheme = lightColorScheme(
            primary = Rvt.Pink,
            onPrimary = Color.White,
            secondary = Rvt.Lavender,
            tertiary = Rvt.Mint,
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