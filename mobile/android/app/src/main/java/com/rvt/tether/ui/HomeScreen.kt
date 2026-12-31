package com.rvt.tether.ui

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.animateColorAsState
import androidx.compose.animation.core.FastOutSlowInEasing
import androidx.compose.animation.core.LinearEasing
import androidx.compose.animation.core.RepeatMode
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.tween
import androidx.compose.animation.expandVertically
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.shrinkVertically
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateListOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.PathEffect
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.StrokeJoin
import androidx.compose.ui.graphics.drawscope.DrawScope
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.platform.LocalClipboardManager
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.disabled
import androidx.compose.ui.semantics.role
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.PlatformTextStyle
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.rvt.tether.TetherService
import com.rvt.tether.TetherState
import kotlinx.coroutines.delay
import kotlin.math.cos
import kotlin.math.sin

private const val SPARKLINE_POINTS = 24

/**
 * 主界面（Precision Telemetry Studio 精密网络控制台风格，与桌面端视觉完全统一）。
 */
@Composable
fun TetherScreen(
    darkTheme: Boolean,
    onToggleTheme: () -> Unit,
    onToggle: () -> Unit,
) {
    val c = Rvt.c
    val running = TetherState.running
    val lastError = TetherState.lastError
    var busy by remember { mutableStateOf(false) }

    LaunchedEffect(busy) {
        if (busy) {
            delay(2500)
            busy = false
        }
    }
    LaunchedEffect(running) {
        if (running) busy = false
    }

    Box(
        modifier = Modifier
            .fillMaxSize()
            .background(c.bg),
        contentAlignment = Alignment.TopCenter,
    ) {
        AmbientBackdrop(Modifier.fillMaxSize())

        Column(
            modifier = Modifier
                .widthIn(max = 580.dp)
                .fillMaxSize()
                .safeDrawingPadding()
                .verticalScroll(rememberScrollState())
                .padding(horizontal = 16.dp),
        ) {
            Spacer(Modifier.height(14.dp))
            Header(
                running = running,
                hasError = !running && lastError != null,
                darkTheme = darkTheme,
                onToggleTheme = onToggleTheme,
            )

            Spacer(Modifier.height(16.dp))
            HeroControlCard(
                running = running,
                busy = busy,
                hasError = !running && lastError != null,
                onToggle = {
                    busy = true
                    onToggle()
                },
            )

            AnimatedVisibility(
                visible = lastError != null,
                enter = fadeIn() + expandVertically(),
                exit = fadeOut() + shrinkVertically(),
            ) {
                lastError?.let { msg ->
                    Column {
                        Spacer(Modifier.height(12.dp))
                        ErrorBanner(msg)
                    }
                }
            }

            Spacer(Modifier.height(14.dp))
            RateSection(running = running)

            Spacer(Modifier.height(14.dp))
            MetricsCard(running = running)

            Spacer(Modifier.height(14.dp))
            if (running) {
                TunnelInfoCard()
            } else {
                QuickGuideCard()
            }

            Spacer(Modifier.height(14.dp))
            LogCard(running = running)

            Spacer(Modifier.height(30.dp))
        }
    }
}

/** 柔粉 · 纯白 · 金属银 华丽奇幻光晕背景（白昼樱粉珍珠 / 暗夜蔷薇星纱）。 */
@Composable
private fun AmbientBackdrop(modifier: Modifier = Modifier) {
    val c = Rvt.c
    val pinkGlow = if (c.isDark) Color(0x36F09AC4) else Color(0x88F6BEDA)
    val silverGlow = if (c.isDark) Color(0x2BCAD6EC) else Color(0x94D4DDEE)
    val petalGlow = if (c.isDark) Color(0x26DA94C6) else Color(0x5CF4BAD6)
    val pearlGlow = if (c.isDark) Color.Transparent else Color(0xB8FFFFFF)

    Canvas(modifier) {
        drawRect(
            brush = Brush.radialGradient(
                colors = listOf(pinkGlow, Color.Transparent),
                center = Offset(size.width * 0.14f, size.height * 0.08f),
                radius = size.width * 0.96f,
            ),
        )
        drawRect(
            brush = Brush.radialGradient(
                colors = listOf(silverGlow, Color.Transparent),
                center = Offset(size.width * 0.88f, size.height * 0.18f),
                radius = size.width * 0.86f,
            ),
        )
        if (!c.isDark) {
            drawRect(
                brush = Brush.radialGradient(
                    colors = listOf(pearlGlow, Color.Transparent),
                    center = Offset(size.width * 0.42f, size.height * 0.46f),
                    radius = size.width * 0.72f,
                ),
            )
        }
        drawRect(
            brush = Brush.radialGradient(
                colors = listOf(petalGlow, Color.Transparent),
                center = Offset(size.width * 0.56f, size.height * 0.94f),
                radius = size.width * 0.90f,
            ),
        )
    }
}

@Composable
private fun Header(
    running: Boolean,
    hasError: Boolean,
    darkTheme: Boolean,
    onToggleTheme: () -> Unit,
) {
    val c = Rvt.c
    Row(
        modifier = Modifier.fillMaxWidth(),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Box(
            modifier = Modifier
                .size(44.dp)
                .telemetryGradientCard(
                    shape = RoundedCornerShape(16.dp),
                    brush = if (c.isDark) {
                        Brush.linearGradient(listOf(Color(0xEB3A2A48), Color(0xDB241A30)))
                    } else {
                        Brush.linearGradient(listOf(Color(0xF5FFFFFF), Color(0xDFF9E0ED)))
                    },
                    borderColor = c.silver,
                    elevation = 8.dp,
                    shadowColor = c.shadowInk,
                ),
            contentAlignment = Alignment.Center,
        ) {
            DoubleArrowMark(Modifier.size(19.dp))
        }

        Spacer(Modifier.width(11.dp))

        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(1.dp)) {
            Text(
                text = "反向网络共享",
                fontFamily = FontFamily.Serif,
                fontSize = 18.sp,
                fontWeight = FontWeight.Bold,
                color = c.text,
                letterSpacing = 0.4.sp,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            Text(
                text = "USB 全隧道 · 免 Root",
                fontSize = 11.5.sp,
                fontWeight = FontWeight.Medium,
                color = c.mute,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
        }

        Spacer(Modifier.width(8.dp))

        // 深浅主题一键切换按钮（48dp 无障碍触控热区 + 语义标签）
        Box(
            modifier = Modifier
                .size(48.dp)
                .clip(RoundedCornerShape(14.dp))
                .semantics {
                    contentDescription = if (darkTheme) "切换为浅色主题" else "切换为深色主题"
                    role = Role.Button
                }
                .clickable(onClick = onToggleTheme),
            contentAlignment = Alignment.Center,
        ) {
            Box(
                modifier = Modifier
                    .size(36.dp)
                    .clip(RoundedCornerShape(12.dp))
                    .background(c.surface)
                    .border(1.dp, c.line, RoundedCornerShape(12.dp)),
                contentAlignment = Alignment.Center,
            ) {
                ThemeMark(darkTheme = darkTheme, color = c.dim, modifier = Modifier.size(16.dp))
            }
        }

        Spacer(Modifier.width(8.dp))
        StatusPill(running = running, hasError = hasError)
    }
}

@Composable
private fun StatusPill(running: Boolean, hasError: Boolean) {
    val c = Rvt.c
    val bg by animateColorAsState(
        targetValue = when {
            running -> c.emeraldSoft
            hasError -> c.badSoft
            else -> c.surface
        },
        label = "pillBg",
    )
    val border by animateColorAsState(
        targetValue = when {
            running -> c.emeraldBorder
            hasError -> c.badBorder
            else -> c.line
        },
        label = "pillBorder",
    )
    val fg by animateColorAsState(
        targetValue = when {
            running -> c.emeraldDeep
            hasError -> c.badText
            else -> c.mute
        },
        label = "pillFg",
    )
    val dotColor = when {
        running -> c.emerald
        hasError -> c.bad
        else -> c.mute
    }
    val text = when {
        running -> "运行中"
        hasError -> "异常"
        else -> "未连接"
    }

    val reduceMotion = rememberReducedMotion()
    val pulseAlpha = if (running && !reduceMotion) {
        val transition = rememberInfiniteTransition(label = "dotPulse")
        val a by transition.animateFloat(
            initialValue = 0.42f,
            targetValue = 1f,
            animationSpec = infiniteRepeatable(
                animation = tween(1000, easing = FastOutSlowInEasing),
                repeatMode = RepeatMode.Reverse,
            ),
            label = "dotAlpha",
        )
        a
    } else {
        1f
    }

    Row(
        modifier = Modifier
            .clip(RoundedCornerShape(RvtRadius.Pill))
            .background(bg)
            .border(1.dp, border, RoundedCornerShape(RvtRadius.Pill))
            .padding(horizontal = 10.dp, vertical = 6.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        Box(
            Modifier
                .size(7.dp)
                .clip(CircleShape)
                .background(dotColor.copy(alpha = pulseAlpha)),
        )
        Text(
            text = text,
            fontSize = 11.5.sp,
            fontWeight = FontWeight.SemiBold,
            color = fg,
            maxLines = 1,
        )
    }
}

@Composable
private fun HeroControlCard(
    running: Boolean,
    busy: Boolean,
    hasError: Boolean,
    onToggle: () -> Unit,
) {
    val c = Rvt.c
    val shape = RoundedCornerShape(RvtRadius.Hero)
    val cardBrush = when {
        running && c.isDark -> Brush.linearGradient(
            listOf(Color(0xD438223A), Color(0xCC221A2E), Color(0xCC242236)),
        )
        running -> Brush.linearGradient(
            listOf(Color(0xEBFFF6FB), Color(0xE6FFFFFF), Color(0xE6F2F6FD)),
        )
        hasError && c.isDark -> Brush.verticalGradient(
            listOf(Color(0x28F47293), c.card),
        )
        hasError -> Brush.verticalGradient(
            listOf(Color(0xF5FFF2F6), c.card),
        )
        else -> Brush.verticalGradient(listOf(c.cardAlt, c.card))
    }
    val borderColor = when {
        running -> c.lakeBorder
        hasError -> c.badBorder
        else -> c.line
    }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .telemetryGradientCard(
                shape = shape,
                brush = cardBrush,
                borderColor = borderColor,
                elevation = if (running) 12.dp else 8.dp,
                shadowColor = if (running) c.champagne else c.shadowInk,
                filigree = true,
                ornateCorners = true,
                cornerRadius = RvtRadius.Hero,
            )
            .padding(20.dp),
    ) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            TunnelStatusRing(
                running = running,
                hasError = hasError,
                modifier = Modifier.size(60.dp),
            )
            Spacer(Modifier.width(14.dp))
            Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(5.dp)) {
                Text(
                    text = when {
                        busy && !running -> "正在建立隧道…"
                        running -> "全隧道已连接"
                        hasError -> "隧道启动失败"
                        else -> "准备就绪"
                    },
                    fontFamily = FontFamily.Serif,
                    fontSize = 20.sp,
                    lineHeight = 24.sp,
                    fontWeight = FontWeight.Bold,
                    color = if (hasError) c.badText else c.text,
                    letterSpacing = 0.2.sp,
                )
                Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                    TechTag("RVTM 双通道", active = running)
                    TechTag("MTU ${TetherService.MTU}", active = false)
                }
            }
        }

        Spacer(Modifier.height(12.dp))
        Text(
            text = when {
                running -> "手机全部流量正经双通道多路复用由 USB 转发至电脑"
                hasError -> "请确认 USB 调试已开启，且电脑端已启动反向网络共享"
                else -> "保持 USB 数据线连接并启动电脑端中继即可高速上网"
            },
            fontSize = 12.5.sp,
            lineHeight = 18.sp,
            color = c.mute,
        )

        if (running) {
            Spacer(Modifier.height(12.dp))
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                MetaChip(
                    label = "已运行",
                    value = formatUptime(TetherState.uptimeSecs),
                    modifier = Modifier.weight(1f),
                )
                MetaChip(
                    label = "中继",
                    value = TetherState.relay.ifBlank { "127.0.0.1" },
                    mono = true,
                    modifier = Modifier.weight(1.25f),
                )
            }
        }

        Spacer(Modifier.height(16.dp))
        PrimaryActionButton(
            running = running,
            busy = busy,
            onClick = onToggle,
        )
    }
}

@Composable
private fun TechTag(text: String, active: Boolean) {
    val c = Rvt.c
    Text(
        text = text,
        fontSize = 10.5.sp,
        fontWeight = FontWeight.SemiBold,
        fontFamily = FontFamily.Monospace,
        color = if (active) c.emeraldDeep else c.mute,
        modifier = Modifier
            .clip(RoundedCornerShape(6.dp))
            .background(if (active) c.emeraldSoft else c.surface)
            .border(
                1.dp,
                if (active) c.emeraldBorder else c.lineSoft,
                RoundedCornerShape(6.dp),
            )
            .padding(horizontal = 7.dp, vertical = 2.dp),
    )
}

@Composable
private fun MetaChip(
    label: String,
    value: String,
    modifier: Modifier = Modifier,
    mono: Boolean = false,
) {
    val c = Rvt.c
    Row(
        modifier = modifier
            .clip(RoundedCornerShape(RvtRadius.Small))
            .background(c.surface)
            .border(1.dp, c.lineSoft, RoundedCornerShape(RvtRadius.Small))
            .padding(horizontal = 10.dp, vertical = 7.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        Text(
            text = label,
            fontSize = 11.sp,
            fontWeight = FontWeight.Medium,
            color = c.mute,
            maxLines = 1,
        )
        Text(
            text = value,
            fontSize = 12.sp,
            fontWeight = FontWeight.SemiBold,
            fontFamily = if (mono) FontFamily.Monospace else FontFamily.Default,
            color = c.text,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
    }
}

@Composable
private fun TunnelStatusRing(running: Boolean, hasError: Boolean, modifier: Modifier = Modifier) {
    val c = Rvt.c
    val sweep = if (running) {
        val transition = rememberInfiniteTransition(label = "tunnelSweep")
        val v by transition.animateFloat(
            initialValue = 0f,
            targetValue = 360f,
            animationSpec = infiniteRepeatable(
                animation = tween(durationMillis = 1800, easing = LinearEasing),
                repeatMode = RepeatMode.Restart,
            ),
            label = "sweep",
        )
        v
    } else {
        0f
    }

    Canvas(modifier) {
        val stroke = 5.dp.toPx()
        val pad = stroke / 2 + 2.dp.toPx()
        val arcSize = Size(size.width - pad * 2, size.height - pad * 2)
        val topLeft = Offset(pad, pad)

        drawArc(
            color = when {
                running -> c.emeraldSoft
                hasError -> c.badSoft
                else -> c.surfaceDeep
            },
            startAngle = 0f,
            sweepAngle = 360f,
            useCenter = false,
            topLeft = topLeft,
            size = arcSize,
            style = Stroke(width = stroke),
        )

        if (running) {
            drawArc(
                color = c.silver.copy(alpha = 0.72f),
                startAngle = sweep + 115f,
                sweepAngle = 55f,
                useCenter = false,
                topLeft = topLeft,
                size = arcSize,
                style = Stroke(width = stroke, cap = StrokeCap.Round),
            )
            drawArc(
                brush = Brush.sweepGradient(listOf(c.champagne, c.silver, c.champagne)),
                startAngle = sweep,
                sweepAngle = 105f,
                useCenter = false,
                topLeft = topLeft,
                size = arcSize,
                style = Stroke(width = stroke, cap = StrokeCap.Round),
            )
        } else if (hasError) {
            drawArc(
                color = c.bad.copy(alpha = 0.72f),
                startAngle = -90f,
                sweepAngle = 360f,
                useCenter = false,
                topLeft = topLeft,
                size = arcSize,
                style = Stroke(width = stroke * 0.65f),
            )
        }

        val coreColor = when {
            running -> c.champagne
            hasError -> c.bad
            else -> c.silver
        }
        drawCircle(
            color = coreColor.copy(alpha = 0.18f),
            radius = 14.dp.toPx(),
            center = center,
        )
        drawCircle(
            color = coreColor,
            radius = 6.dp.toPx(),
            center = center,
        )
    }
}

@Composable
private fun PrimaryActionButton(running: Boolean, busy: Boolean, onClick: () -> Unit) {
    val c = Rvt.c
    val shape = RoundedCornerShape(RvtRadius.Pill)
    val bgBrush = when {
        running && c.isDark -> Brush.horizontalGradient(
            listOf(Color(0x57F47293), Color(0x42D2446A)),
        )
        running -> Brush.horizontalGradient(
            listOf(Color(0xFFE05A84), Color(0xFFC83D68)),
        )
        c.isDark -> Brush.horizontalGradient(
            listOf(Color(0xFFF5B4D1), Color(0xFFE484B0), Color(0xFFCF6D9C)),
        )
        else -> Brush.horizontalGradient(
            listOf(Color(0xFFF3A6C7), Color(0xFFE07AA7), Color(0xFFCB6595)),
        )
    }
    val borderColor = if (running) c.badBorder else Color.White.copy(alpha = if (c.isDark) 0.45f else 0.78f)
    val activeText = when {
        running -> Color.White
        c.isDark -> Color(0xFF1F0E1B)
        else -> Color.White
    }
    val contentColor = if (busy) activeText.copy(alpha = 0.68f) else activeText

    Box(
        modifier = Modifier
            .fillMaxWidth()
            .heightIn(min = 52.dp)
            .semantics {
                role = Role.Button
                if (busy) disabled()
            }
            .tactileClickable(enabled = !busy, onClick = onClick)
            .telemetryGradientCard(
                shape = shape,
                brush = bgBrush,
                borderColor = borderColor,
                elevation = if (busy) 0.dp else 10.dp,
                shadowColor = if (running) c.bad else c.champagne,
            )
            .padding(vertical = 15.dp),
        contentAlignment = Alignment.Center,
    ) {
        Row(
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(9.dp),
        ) {
            PowerMark(contentColor, Modifier.size(17.dp))
            Text(
                text = when {
                    busy -> if (running) "正在断开…" else "正在启动…"
                    running -> "断开共享"
                    else -> "启动 USB 隧道"
                },
                fontSize = 15.sp,
                fontWeight = FontWeight.SemiBold,
                color = contentColor,
            )
        }
    }
}

@Composable
private fun ErrorBanner(message: String) {
    val c = Rvt.c
    val shape = RoundedCornerShape(RvtRadius.Button)
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .clip(shape)
            .background(c.badSoft)
            .border(1.dp, c.badBorder, shape)
            .padding(horizontal = 14.dp, vertical = 12.dp),
        verticalAlignment = Alignment.Top,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Box(
            modifier = Modifier
                .padding(top = 2.dp)
                .size(16.dp)
                .clip(CircleShape)
                .background(c.bad),
            contentAlignment = Alignment.Center,
        ) {
            Text("!", fontSize = 11.sp, fontWeight = FontWeight.ExtraBold, color = Color.White)
        }
        Text(
            text = message,
            fontSize = 12.5.sp,
            lineHeight = 18.sp,
            color = c.badText,
            modifier = Modifier.weight(1f),
        )
    }
}

@Composable
private fun RateSection(running: Boolean) {
    val c = Rvt.c
    var up by remember { mutableStateOf(0.0) }
    var down by remember { mutableStateOf(0.0) }
    val downHistory = remember { mutableStateListOf<Float>() }
    val upHistory = remember { mutableStateListOf<Float>() }

    LaunchedEffect(running) {
        if (!running) {
            up = 0.0
            down = 0.0
            downHistory.clear()
            upHistory.clear()
            return@LaunchedEffect
        }
        var lastUp = TetherState.bytesUp
        var lastDown = TetherState.bytesDown
        var lastAt = System.currentTimeMillis()
        while (true) {
            delay(1000)
            val now = System.currentTimeMillis()
            val dt = (now - lastAt).coerceAtLeast(200) / 1000.0
            val curUp = TetherState.bytesUp
            val curDown = TetherState.bytesDown
            val curUpRate = (curUp - lastUp).coerceAtLeast(0) / dt
            val curDownRate = (curDown - lastDown).coerceAtLeast(0) / dt
            up = curUpRate
            down = curDownRate

            downHistory.add(curDownRate.toFloat())
            if (downHistory.size > SPARKLINE_POINTS) downHistory.removeAt(0)
            upHistory.add(curUpRate.toFloat())
            if (upHistory.size > SPARKLINE_POINTS) upHistory.removeAt(0)

            lastUp = curUp
            lastDown = curDown
            lastAt = now
        }
    }

    val downPeak = downHistory.maxOrNull()?.toDouble() ?: 0.0
    val upPeak = upHistory.maxOrNull()?.toDouble() ?: 0.0

    Row(horizontalArrangement = Arrangement.spacedBy(12.dp)) {
        RateCard(
            label = "下行速度",
            arrow = "↓",
            accent = c.down,
            softBg = c.lakeSoft,
            speed = speedParts(down),
            total = TetherState.human(TetherState.bytesDown),
            peak = if (downPeak > 0) speedParts(downPeak).let { "${it.first} ${it.second}" } else null,
            history = downHistory,
            dashed = false,
            modifier = Modifier.weight(1f),
        )
        RateCard(
            label = "上行速度",
            arrow = "↑",
            accent = c.up,
            softBg = c.up.copy(alpha = 0.14f),
            speed = speedParts(up),
            total = TetherState.human(TetherState.bytesUp),
            peak = if (upPeak > 0) speedParts(upPeak).let { "${it.first} ${it.second}" } else null,
            history = upHistory,
            dashed = true,
            modifier = Modifier.weight(1f),
        )
    }
}

@Composable
private fun RateCard(
    label: String,
    arrow: String,
    accent: Color,
    softBg: Color,
    speed: Pair<String, String>,
    total: String,
    peak: String?,
    history: List<Float>,
    dashed: Boolean = false,
    modifier: Modifier = Modifier,
) {
    val c = Rvt.c
    val shape = RoundedCornerShape(RvtRadius.Card)
    Column(
        modifier = modifier
            .telemetryCard(shape = shape, elevation = if (c.isDark) 6.dp else 4.dp),
    ) {
        // 顶部 2dp 语义信号条（与桌面端一致）
        Box(
            Modifier
                .fillMaxWidth()
                .height(2.dp)
                .background(Brush.horizontalGradient(listOf(accent, Color.Transparent))),
        )
        Column(Modifier.padding(14.dp)) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Box(
                    modifier = Modifier
                        .size(20.dp)
                        .clip(RoundedCornerShape(6.dp))
                        .background(softBg),
                    contentAlignment = Alignment.Center,
                ) {
                    Text(
                        text = arrow,
                        fontSize = 11.5.sp,
                        fontWeight = FontWeight.Bold,
                        color = accent,
                    )
                }
                Spacer(Modifier.width(6.dp))
                Text(
                    text = label,
                    fontSize = 11.5.sp,
                    fontWeight = FontWeight.SemiBold,
                    color = c.mute,
                    maxLines = 1,
                )
            }

            Spacer(Modifier.height(9.dp))
            Row(verticalAlignment = Alignment.Bottom) {
                Text(
                    text = speed.first,
                    fontSize = 23.sp,
                    fontWeight = FontWeight.Bold,
                    fontFamily = FontFamily.Monospace,
                    color = c.text,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
                Spacer(Modifier.width(4.dp))
                Text(
                    text = speed.second,
                    fontSize = 11.sp,
                    fontWeight = FontWeight.SemiBold,
                    color = c.mute,
                    maxLines = 1,
                    modifier = Modifier.padding(bottom = 3.dp),
                )
            }

            Spacer(Modifier.height(3.dp))
            Text(
                text = if (peak != null) "累计 $total · 峰 $peak" else "累计 $total",
                fontSize = 10.5.sp,
                fontFamily = FontFamily.Monospace,
                color = c.mute,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )

            Spacer(Modifier.height(10.dp))
            SparklineChart(
                samples = history,
                color = accent,
                dashed = dashed,
                modifier = Modifier
                    .fillMaxWidth()
                    .height(34.dp),
            )
        }
    }
}

/** 平滑三次贝塞尔迷你曲线图（下行实线 / 上行虚线双编码 + 末端脉冲光晕）。 */
@Composable
private fun SparklineChart(
    samples: List<Float>,
    color: Color,
    dashed: Boolean = false,
    modifier: Modifier = Modifier,
) {
    val dashEffect = remember(dashed) {
        if (dashed) PathEffect.dashPathEffect(floatArrayOf(10f, 6f), 0f) else null
    }
    Canvas(modifier) {
        val w = size.width
        val h = size.height
        val padTop = 5.dp.toPx()
        val baseY = h - 3.dp.toPx()

        if (samples.size < 2) {
            drawLine(
                color = color.copy(alpha = 0.24f),
                start = Offset(0f, baseY),
                end = Offset(w, baseY),
                strokeWidth = 1.4.dp.toPx(),
                cap = StrokeCap.Round,
            )
            return@Canvas
        }

        val maxVal = (samples.maxOrNull() ?: 0f).coerceAtLeast(1024f)
        val stepX = w / (SPARKLINE_POINTS - 1).coerceAtLeast(1)
        val startOffset = (SPARKLINE_POINTS - samples.size) * stepX
        val usableH = (baseY - padTop).coerceAtLeast(4f)

        val pts = samples.mapIndexed { idx, value ->
            val x = startOffset + idx * stepX
            val ratio = (value / maxVal).coerceIn(0f, 1f)
            Offset(x, baseY - ratio * usableH)
        }

        val linePath = Path().apply {
            moveTo(pts[0].x, pts[0].y)
            for (i in 0 until pts.lastIndex) {
                val p0 = pts[(i - 1).coerceAtLeast(0)]
                val p1 = pts[i]
                val p2 = pts[i + 1]
                val p3 = pts[(i + 2).coerceAtMost(pts.lastIndex)]
                val cp1x = p1.x + (p2.x - p0.x) / 6f
                val cp1y = (p1.y + (p2.y - p0.y) / 6f).coerceIn(padTop, baseY)
                val cp2x = p2.x - (p3.x - p1.x) / 6f
                val cp2y = (p2.y - (p3.y - p1.y) / 6f).coerceIn(padTop, baseY)
                cubicTo(cp1x, cp1y, cp2x, cp2y, p2.x, p2.y)
            }
        }

        val fillPath = Path().apply {
            addPath(linePath)
            lineTo(pts.last().x, baseY)
            lineTo(pts.first().x, baseY)
            close()
        }

        drawPath(
            path = fillPath,
            brush = Brush.verticalGradient(
                colors = listOf(color.copy(alpha = 0.28f), Color.Transparent),
                startY = 0f,
                endY = h,
            ),
        )
        drawPath(
            path = linePath,
            color = color,
            style = Stroke(
                width = 1.9.dp.toPx(),
                cap = StrokeCap.Round,
                join = StrokeJoin.Round,
                pathEffect = dashEffect,
            ),
        )

        val last = pts.last()
        drawCircle(color = color.copy(alpha = 0.28f), radius = 4.5.dp.toPx(), center = last)
        drawCircle(color = color, radius = 2.2.dp.toPx(), center = last)
    }
}

@Composable
private fun MetricsCard(running: Boolean) {
    val c = Rvt.c
    val shape = RoundedCornerShape(RvtRadius.Card)
    val hasFail = running && TetherState.failures > 0

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .telemetryCard(shape = shape, elevation = if (c.isDark) 6.dp else 4.dp)
            .padding(15.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            MetricItem(
                label = "TCP 活跃",
                value = if (running) TetherState.tcpActive.toString() else "—",
                accent = c.emerald,
                modifier = Modifier.weight(1f),
            )
            VerticalDividerLine()
            MetricItem(
                label = "UDP 活跃",
                value = if (running) TetherState.udpActive.toString() else "—",
                accent = c.lake,
                modifier = Modifier.weight(1f),
            )
            VerticalDividerLine()
            MetricItem(
                label = "连接失败",
                value = if (running) TetherState.failures.toString() else "—",
                valueColor = if (hasFail) c.warnText else c.text,
                accent = if (hasFail) c.warn else c.mute,
                modifier = Modifier.weight(1f),
            )
        }

        if (running) {
            Spacer(Modifier.height(12.dp))
            Box(
                Modifier
                    .fillMaxWidth()
                    .height(1.dp)
                    .background(c.lineSoft),
            )
            Spacer(Modifier.height(9.dp))
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
            ) {
                Text(
                    text = "RX ${formatCount(TetherState.rxPackets)} pkts",
                    fontSize = 11.sp,
                    fontFamily = FontFamily.Monospace,
                    color = c.mute,
                )
                Text(
                    text = "TX ${formatCount(TetherState.txPackets)} pkts",
                    fontSize = 11.sp,
                    fontFamily = FontFamily.Monospace,
                    color = c.mute,
                )
            }
        }
    }
}

@Composable
private fun VerticalDividerLine() {
    Box(
        Modifier
            .padding(horizontal = 4.dp)
            .width(1.dp)
            .height(28.dp)
            .background(Rvt.c.lineSoft),
    )
}

@Composable
private fun MetricItem(
    label: String,
    value: String,
    accent: Color,
    modifier: Modifier = Modifier,
    valueColor: Color = Rvt.c.text,
) {
    Column(
        modifier = modifier.padding(horizontal = 6.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(3.dp),
    ) {
        Text(
            text = value,
            fontSize = 18.sp,
            fontWeight = FontWeight.Bold,
            fontFamily = FontFamily.Monospace,
            color = valueColor,
            maxLines = 1,
        )
        Row(
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(4.dp),
        ) {
            Box(
                Modifier
                    .size(5.dp)
                    .clip(CircleShape)
                    .background(accent.copy(alpha = 0.8f)),
            )
            Text(
                text = label,
                fontSize = 11.sp,
                fontWeight = FontWeight.Medium,
                color = Rvt.c.mute,
                maxLines = 1,
            )
        }
    }
}

@Composable
private fun QuickGuideCard() {
    SectionCard(title = "快速开始", badge = "3 步连接") {
        GuideStep(1, "用 USB 数据线连接手机与电脑，并开启 USB 调试")
        GuideStep(2, "在电脑端运行桌面程序并点击「连接共享」")
        GuideStep(3, "首次启动请在手机弹出的 VPN 授权框中点击「确定」")
    }
}

@Composable
private fun GuideStep(index: Int, text: String) {
    val c = Rvt.c
    Row(
        verticalAlignment = Alignment.Top,
        horizontalArrangement = Arrangement.spacedBy(11.dp),
    ) {
        Box(
            modifier = Modifier
                .padding(top = 1.dp)
                .size(24.dp)
                .clip(CircleShape)
                .background(c.lakeSoft)
                .border(1.dp, c.lakeBorder, CircleShape),
            contentAlignment = Alignment.Center,
        ) {
            Text(
                text = index.toString(),
                fontSize = 11.5.sp,
                lineHeight = 12.sp,
                fontWeight = FontWeight.Bold,
                color = c.lake,
                style = TextStyle(platformStyle = PlatformTextStyle(includeFontPadding = false)),
            )
        }
        Text(
            text = text,
            fontSize = 12.5.sp,
            lineHeight = 18.5.sp,
            color = c.dim,
            modifier = Modifier.weight(1f),
        )
    }
}

@Composable
private fun TunnelInfoCard() {
    SectionCard(title = "隧道参数", badge = "全流量接管") {
        InfoRow("传输通道", "RVTM 双通道复用")
        InfoRow("中继地址", TetherState.relay.ifBlank { "—" })
        InfoRow("虚拟网卡", "${TetherService.TUN_IPV4}/24")
        InfoRow("MTU", "${TetherService.MTU} bytes")
        InfoRow("协议栈", "gVisor · SACK + CUBIC")
    }
}

@Composable
private fun SectionCard(
    title: String,
    badge: String,
    content: @Composable () -> Unit,
) {
    val c = Rvt.c
    val shape = RoundedCornerShape(RvtRadius.Card)
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .telemetryCard(shape = shape, elevation = if (c.isDark) 6.dp else 4.dp)
            .padding(16.dp),
        verticalArrangement = Arrangement.spacedBy(11.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Text(
                text = title,
                fontFamily = FontFamily.Serif,
                fontSize = 14.sp,
                fontWeight = FontWeight.Bold,
                color = c.text,
            )
            Text(
                text = badge,
                fontSize = 10.5.sp,
                fontWeight = FontWeight.SemiBold,
                color = c.mute,
                modifier = Modifier
                    .clip(RoundedCornerShape(RvtRadius.Pill))
                    .background(c.surface)
                    .border(1.dp, c.lineSoft, RoundedCornerShape(RvtRadius.Pill))
                    .padding(horizontal = 8.dp, vertical = 2.dp),
            )
        }
        content()
    }
}

@Composable
private fun InfoRow(label: String, value: String) {
    val c = Rvt.c
    Row(
        modifier = Modifier.fillMaxWidth(),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.SpaceBetween,
    ) {
        Text(
            text = label,
            fontSize = 12.5.sp,
            color = c.mute,
        )
        Text(
            text = value,
            fontSize = 12.5.sp,
            fontWeight = FontWeight.Medium,
            fontFamily = FontFamily.Monospace,
            color = c.text,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
    }
}

@Composable
private fun LogCard(running: Boolean) {
    val c = Rvt.c
    var open by remember { mutableStateOf(false) }
    var copied by remember { mutableStateOf(false) }
    val logs = TetherState.logs
    val clipboard = LocalClipboardManager.current
    val shape = RoundedCornerShape(RvtRadius.Card)

    LaunchedEffect(copied) {
        if (copied) {
            delay(1500)
            copied = false
        }
    }

    val lineCount = remember(logs) {
        if (logs.isBlank()) 0 else logs.trimEnd().count { it == '\n' } + 1
    }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .telemetryCard(shape = shape, elevation = if (c.isDark) 6.dp else 4.dp),
    ) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .heightIn(min = 52.dp)
                .semantics {
                    role = Role.Button
                    stateDescription = if (open) "已展开" else "已收起"
                }
                .clickable { open = !open }
                .padding(horizontal = 16.dp, vertical = 14.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Text(
                text = "运行日志",
                fontSize = 13.5.sp,
                fontWeight = FontWeight.Bold,
                color = c.text,
            )
            if (lineCount > 0) {
                Spacer(Modifier.width(8.dp))
                Text(
                    text = "$lineCount 条",
                    fontSize = 10.5.sp,
                    fontWeight = FontWeight.SemiBold,
                    fontFamily = FontFamily.Monospace,
                    color = c.mute,
                    modifier = Modifier
                        .clip(RoundedCornerShape(RvtRadius.Pill))
                        .background(c.surface)
                        .padding(horizontal = 7.dp, vertical = 2.dp),
                )
            }
            Spacer(Modifier.weight(1f))
            Text(
                text = when {
                    logs.isBlank() && !running -> "暂未启动"
                    open -> "收起"
                    else -> "展开"
                },
                fontSize = 12.sp,
                fontWeight = FontWeight.SemiBold,
                color = c.lake,
            )
        }

        AnimatedVisibility(
            visible = open,
            enter = fadeIn() + expandVertically(),
            exit = fadeOut() + shrinkVertically(),
        ) {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(start = 12.dp, end = 12.dp, bottom = 12.dp),
            ) {
                Box(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(14.dp))
                        .background(if (c.isDark) c.bgSubtle.copy(alpha = 0.72f) else c.surface)
                        .border(1.dp, c.line, RoundedCornerShape(14.dp)),
                ) {
                    Text(
                        text = logs.ifBlank { "暂无日志输出" },
                        modifier = Modifier
                            .fillMaxWidth()
                            .heightIn(min = 84.dp, max = 230.dp)
                            .verticalScroll(rememberScrollState())
                            .padding(13.dp),
                        fontSize = 11.5.sp,
                        lineHeight = 17.sp,
                        fontFamily = FontFamily.Monospace,
                        color = if (logs.isBlank()) c.mute else c.dim,
                    )
                }

                if (logs.isNotBlank()) {
                    Spacer(Modifier.height(10.dp))
                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        horizontalArrangement = Arrangement.End,
                    ) {
                        Box(
                            modifier = Modifier
                                .heightIn(min = 48.dp)
                                .clip(RoundedCornerShape(RvtRadius.Pill))
                                .background(if (copied) c.emeraldSoft else c.lakeSoft)
                                .border(
                                    1.dp,
                                    if (copied) c.emeraldBorder else c.lakeBorder,
                                    RoundedCornerShape(RvtRadius.Pill),
                                )
                                .semantics { role = Role.Button }
                                .clickable {
                                    clipboard.setText(AnnotatedString(logs))
                                    copied = true
                                }
                                .padding(horizontal = 18.dp, vertical = 12.dp),
                            contentAlignment = Alignment.Center,
                        ) {
                            Text(
                                text = if (copied) "已复制到剪贴板" else "复制全部日志",
                                fontSize = 12.sp,
                                fontWeight = FontWeight.SemiBold,
                                color = if (copied) c.emeraldDeep else c.lake,
                            )
                        }
                    }
                }
            }
        }
    }
}

/* ---------- 极简手绘矢量图标（零外部图标库依赖） ---------- */

@Composable
private fun DoubleArrowMark(modifier: Modifier = Modifier) {
    val upColor = Rvt.c.lake
    val downColor = Rvt.c.emerald
    Canvas(modifier) {
        val w = size.width
        val h = size.height
        val sw = 2.dp.toPx()
        val head = w * 0.22f
        arrow(Offset(w * 0.32f, h * 0.20f), Offset(w * 0.32f, h * 0.80f), head, downColor, sw)
        arrow(Offset(w * 0.68f, h * 0.80f), Offset(w * 0.68f, h * 0.20f), head, upColor, sw)
    }
}

private fun DrawScope.arrow(from: Offset, to: Offset, head: Float, color: Color, stroke: Float) {
    val dir = if (to.y >= from.y) 1f else -1f
    drawLine(
        color = color,
        start = from,
        end = Offset(to.x, to.y - dir * head * 0.6f),
        strokeWidth = stroke,
        cap = StrokeCap.Round,
    )
    val path = Path().apply {
        moveTo(to.x, to.y + dir * head * 0.45f)
        lineTo(to.x - head, to.y - dir * head * 0.55f)
        lineTo(to.x + head, to.y - dir * head * 0.55f)
        close()
    }
    drawPath(path, color)
}

@Composable
private fun ThemeMark(darkTheme: Boolean, color: Color, modifier: Modifier = Modifier) {
    Canvas(modifier) {
        val sw = 1.7.dp.toPx()
        if (darkTheme) {
            // 太阳图标（提示点击切浅色）
            val r = size.minDimension * 0.22f
            drawCircle(color = color, radius = r, center = center, style = Stroke(width = sw))
            val inner = size.minDimension * 0.34f
            val outer = size.minDimension * 0.46f
            for (i in 0 until 8) {
                val rad = Math.toRadians(i * 45.0)
                val sx = center.x + (inner * cos(rad)).toFloat()
                val sy = center.y + (inner * sin(rad)).toFloat()
                val ex = center.x + (outer * cos(rad)).toFloat()
                val ey = center.y + (outer * sin(rad)).toFloat()
                drawLine(color, Offset(sx, sy), Offset(ex, ey), strokeWidth = sw, cap = StrokeCap.Round)
            }
        } else {
            // 月亮图标（提示点击切深色）
            val pad = size.minDimension * 0.14f
            drawArc(
                color = color,
                startAngle = 35f,
                sweepAngle = 250f,
                useCenter = false,
                topLeft = Offset(pad, pad),
                size = Size(size.width - pad * 2, size.height - pad * 2),
                style = Stroke(width = sw, cap = StrokeCap.Round),
            )
        }
    }
}

@Composable
private fun PowerMark(color: Color, modifier: Modifier = Modifier) {
    Canvas(modifier) {
        val w = size.width
        val h = size.height
        val sw = 2.1.dp.toPx()
        val pad = sw / 2 + 1.dp.toPx()
        drawArc(
            color = color,
            startAngle = 300f,
            sweepAngle = 300f,
            useCenter = false,
            topLeft = Offset(pad, pad + h * 0.06f),
            size = Size(w - pad * 2, h - pad * 2 - h * 0.06f),
            style = Stroke(width = sw, cap = StrokeCap.Round),
        )
        drawLine(
            color = color,
            start = Offset(w / 2, h * 0.06f),
            end = Offset(w / 2, h * 0.44f),
            strokeWidth = sw,
            cap = StrokeCap.Round,
        )
    }
}
