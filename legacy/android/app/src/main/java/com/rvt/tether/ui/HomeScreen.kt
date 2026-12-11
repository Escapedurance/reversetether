package com.rvt.tether.ui

import androidx.compose.animation.core.LinearEasing
import androidx.compose.animation.core.RepeatMode
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.tween
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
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
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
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
import androidx.compose.ui.graphics.Shadow
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.drawscope.DrawScope
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.rvt.tether.TetherService
import com.rvt.tether.TetherState
import kotlinx.coroutines.delay

/**
 * 主界面（粘土拟态）。
 *
 * 信息层级：状态 → 速率 → 连接明细 → 日志。
 * 运行中最常看的是「通没通」和「快不快」，所以这两块占视觉重心。
 * 块与块之间至少 24dp，因为外阴影会互相侵占。
 */
@Composable
fun TetherScreen(onToggle: () -> Unit) {
    val running = TetherState.running
    var busy by remember { mutableStateOf(false) }

    // 点击后按钮短暂禁用，避免连点重复请求 VPN 授权；
    // 授权弹窗被取消时 running 不会变化，所以给一个兜底超时。
    LaunchedEffect(busy) {
        if (busy) {
            delay(2500)
            busy = false
        }
    }
    LaunchedEffect(running) {
        if (running) busy = false
    }

    Column(
        modifier = Modifier
            .fillMaxSize()
            .background(
                Brush.verticalGradient(
                    0f to Rvt.BgSoft,
                    0.4f to Rvt.Bg,
                    1f to Color(0xFFE3FBEF),
                ),
            )
            .safeDrawingPadding()
            .verticalScroll(rememberScrollState())
            .padding(horizontal = 24.dp),
    ) {
        Spacer(Modifier.height(24.dp))
        Header()
        Spacer(Modifier.height(24.dp))

        StatusCard(running)
        Spacer(Modifier.height(24.dp))

        ActionButton(
            running = running,
            busy = busy,
            onClick = {
                busy = true
                onToggle()
            },
        )

        TetherState.lastError?.let { msg ->
            Spacer(Modifier.height(24.dp))
            ErrorCard(msg)
        }

        Spacer(Modifier.height(24.dp))
        RateSection(running)

        Spacer(Modifier.height(24.dp))
        MetricsRow(running)

        Spacer(Modifier.height(24.dp))
        if (!running) GuideCard() else InfoCard()

        Spacer(Modifier.height(24.dp))
        LogSection(running)

        Spacer(Modifier.height(48.dp))
    }
}

@Composable
private fun Header() {
    Row(verticalAlignment = Alignment.CenterVertically) {
        Box(
            modifier = Modifier
                .size(48.dp)
                .clay(
                    RoundedCornerShape(ClayRadius.Button),
                    Brush.verticalGradient(listOf(Rvt.AccentSoft, Rvt.Pink)),
                    shadowColor = Rvt.ShadowPink,
                    elevation = 8.dp,
                ),
            contentAlignment = Alignment.Center,
        ) {
            DoubleArrowMark(Modifier.size(22.dp))
        }
        Spacer(Modifier.width(16.dp))
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            Text(
                "反向网络共享",
                fontSize = 20.sp,
                fontWeight = FontWeight.ExtraBold,
                color = Rvt.Text,
                letterSpacing = (-0.2).sp,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            Text(
                "USB 借用电脑网络 · 免 root",
                fontSize = 13.sp,
                fontWeight = FontWeight.Bold,
                color = Rvt.Mute,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
        }
    }
}

@Composable
private fun StatusCard(running: Boolean) {
    // 状态卡是页面的 hero 容器：48dp 超大圆角；运行中偏薄荷，未运行偏粉。
    val shape = RoundedCornerShape(ClayRadius.Hero)
    val fill = if (running) {
        Brush.linearGradient(listOf(Color(0xFFF1FFF8), Rvt.Mint))
    } else {
        Brush.linearGradient(listOf(Color(0xFFFFF1F8), Color(0xFFF9CFE6)))
    }
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .clay(
                shape,
                fill,
                shadowColor = if (running) Rvt.Ok else Rvt.ShadowPink,
                elevation = 14.dp,
            )
            .padding(28.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        StatusRing(running, Modifier.size(80.dp))
        Spacer(Modifier.width(24.dp))
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(4.dp)) {
            Text(
                when {
                    running -> "隧道已连接"
                    TetherState.lastError != null -> "启动失败"
                    else -> "等待启动"
                },
                fontSize = 24.sp,
                lineHeight = 30.sp,
                fontWeight = FontWeight.ExtraBold,
                color = if (!running && TetherState.lastError != null) Rvt.Bad else Rvt.Text,
            )
            Text(
                if (running) {
                    buildString {
                        append("已运行 ${formatUptime(TetherState.uptimeSecs)}")
                        if (TetherState.relay.isNotBlank()) append("\n中继 ${TetherState.relay}")
                    }
                } else {
                    "启动后保持 USB 连接即可上网"
                },
                fontSize = 15.sp,
                lineHeight = 22.sp,
                color = Rvt.Dim,
                maxLines = 3,
                overflow = TextOverflow.Ellipsis,
            )
        }
    }
}

@Composable
private fun StatusRing(running: Boolean, modifier: Modifier = Modifier) {
    // 只在运行时创建动画，未连接时是纯静态的一圈，不白耗电。
    val sweep = if (running) {
        val transition = rememberInfiniteTransition(label = "ring")
        val v by transition.animateFloat(
            initialValue = 0f,
            targetValue = 360f,
            animationSpec = infiniteRepeatable(
                animation = tween(durationMillis = 1700, easing = LinearEasing),
                repeatMode = RepeatMode.Restart,
            ),
            label = "sweep",
        )
        v
    } else {
        0f
    }

    Canvas(modifier) {
        val stroke = 9.dp.toPx()
        val pad = stroke / 2 + 3.dp.toPx()
        val arcSize = Size(size.width - pad * 2, size.height - pad * 2)
        val topLeft = Offset(pad, pad)

        drawArc(
            color = Color.White.copy(alpha = 0.75f),
            startAngle = 0f,
            sweepAngle = 360f,
            useCenter = false,
            topLeft = topLeft,
            size = arcSize,
            style = Stroke(width = stroke),
        )

        if (running) {
            drawArc(
                color = Rvt.Lavender,
                startAngle = sweep + 110f,
                sweepAngle = 40f,
                useCenter = false,
                topLeft = topLeft,
                size = arcSize,
                style = Stroke(width = stroke, cap = StrokeCap.Round),
            )
            drawArc(
                color = Rvt.AccentDeep,
                startAngle = sweep,
                sweepAngle = 100f,
                useCenter = false,
                topLeft = topLeft,
                size = arcSize,
                style = Stroke(width = stroke, cap = StrokeCap.Round),
            )
        }

        drawCircle(
            color = if (running) Rvt.Ok else Rvt.Mute.copy(alpha = 0.6f),
            radius = 8.dp.toPx(),
            center = center,
        )
    }
}

@Composable
private fun ActionButton(running: Boolean, busy: Boolean, onClick: () -> Unit) {
    val shape = RoundedCornerShape(ClayRadius.Button)
    val fill = if (running) {
        Brush.verticalGradient(listOf(Color(0xFFFFD2D9), Color(0xFFFBB1BF)))
    } else {
        Brush.verticalGradient(listOf(Rvt.AccentSoft, Rvt.Pink))
    }
    val tint = when {
        busy -> if (running) Rvt.Mute else Color.White.copy(alpha = 0.8f)
        running -> Color(0xFFA52A52)
        else -> Color.White
    }

    // 按下时横向拉宽 5%、纵向压扁 10%、下沉 8dp，带回弹还原。
    Box(
        Modifier
            .fillMaxWidth()
            .clayClickable(enabled = !busy, onClick = onClick)
            .clay(
                shape,
                fill,
                shadowColor = if (running) Rvt.Bad else Rvt.ShadowPink,
                elevation = if (busy) 3.dp else 10.dp,
            )
            .padding(vertical = 18.dp),
        contentAlignment = Alignment.Center,
    ) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            PowerMark(tint, Modifier.size(20.dp))
            Spacer(Modifier.width(12.dp))
            Text(
                when {
                    busy -> "正在启动…"
                    running -> "断开连接"
                    else -> "启动隧道"
                },
                fontSize = 18.sp,
                fontWeight = FontWeight.Bold,
                color = tint,
                style = if (running || busy) {
                    TextStyle.Default
                } else {
                    TextStyle(shadow = Shadow(Rvt.AccentDeep.copy(alpha = 0.6f), Offset(0f, 2f), 4f))
                },
            )
        }
    }
}

@Composable
private fun RateSection(running: Boolean) {
    var up by remember { mutableStateOf(0.0) }
    var down by remember { mutableStateOf(0.0) }

    // 核心只暴露累计字节数，速率在这里做一秒差分。
    LaunchedEffect(running) {
        if (!running) {
            up = 0.0
            down = 0.0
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
            up = (curUp - lastUp).coerceAtLeast(0) / dt
            down = (curDown - lastDown).coerceAtLeast(0) / dt
            lastUp = curUp
            lastDown = curDown
            lastAt = now
        }
    }

    Row(horizontalArrangement = Arrangement.spacedBy(24.dp)) {
        // 下行用薄荷、上行用薰衣草：靠色相区分，不靠明度。
        RateCard(
            label = "下行",
            arrow = "↓",
            tint = Rvt.Down,
            fill = Brush.linearGradient(listOf(Color(0xFFF1FFF8), Rvt.Mint)),
            shadowColor = Rvt.Ok,
            speed = speedParts(down),
            total = "累计 ${TetherState.human(TetherState.bytesDown)}",
            modifier = Modifier.weight(1f),
        )
        RateCard(
            label = "上行",
            arrow = "↑",
            tint = Rvt.Up,
            fill = Brush.linearGradient(listOf(Color(0xFFF6F2FF), Rvt.Lavender)),
            shadowColor = Rvt.Up,
            speed = speedParts(up),
            total = "累计 ${TetherState.human(TetherState.bytesUp)}",
            modifier = Modifier.weight(1f),
        )
    }
}

@Composable
private fun RateCard(
    label: String,
    arrow: String,
    tint: Color,
    fill: Brush,
    shadowColor: Color,
    speed: Pair<String, String>,
    total: String,
    modifier: Modifier = Modifier,
) {
    val shape = RoundedCornerShape(ClayRadius.Card)
    Column(
        modifier = modifier
            .clay(shape, fill, shadowColor = shadowColor, elevation = 10.dp)
            .padding(horizontal = 20.dp, vertical = 20.dp),
    ) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            Text(arrow, fontSize = 15.sp, fontWeight = FontWeight.ExtraBold, color = tint)
            Spacer(Modifier.width(6.dp))
            Text(label, fontSize = 13.sp, fontWeight = FontWeight.Bold, color = Rvt.Dim, maxLines = 1)
        }
        Spacer(Modifier.height(8.dp))
        Row(verticalAlignment = Alignment.Bottom) {
            Text(
                speed.first,
                fontSize = 24.sp,
                fontWeight = FontWeight.ExtraBold,
                color = Rvt.Text,
                maxLines = 1,
            )
            Spacer(Modifier.width(4.dp))
            Text(
                speed.second,
                fontSize = 12.sp,
                fontWeight = FontWeight.Bold,
                color = Rvt.Dim,
                maxLines = 1,
                modifier = Modifier.padding(bottom = 3.dp),
            )
        }
        Spacer(Modifier.height(4.dp))
        Text(total, fontSize = 12.sp, color = Rvt.Dim, maxLines = 1)
    }
}

@Composable
private fun MetricsRow(running: Boolean) {
    Row(horizontalArrangement = Arrangement.spacedBy(16.dp)) {
        MetricCell(
            label = "TCP",
            value = if (running) TetherState.tcpActive.toString() else "—",
            modifier = Modifier.weight(1f),
        )
        MetricCell(
            label = "UDP",
            value = if (running) TetherState.udpActive.toString() else "—",
            modifier = Modifier.weight(1f),
        )
        MetricCell(
            label = "失败",
            value = if (running) TetherState.failures.toString() else "—",
            valueColor = if (running && TetherState.failures > 0) Rvt.Warn else Rvt.Text,
            fill = if (running && TetherState.failures > 0) {
                Brush.linearGradient(listOf(Color(0xFFFFF6CF), Rvt.Lemon))
            } else {
                Brush.linearGradient(listOf(Color(0xFFFFFFFF), Color(0xFFFFF0C9)))
            },
            modifier = Modifier.weight(1f),
        )
    }
}

@Composable
private fun MetricCell(
    label: String,
    value: String,
    modifier: Modifier = Modifier,
    valueColor: Color = Rvt.Text,
    fill: Brush = Brush.linearGradient(listOf(Color(0xFFFFFFFF), Color(0xFFFFF0C9))),
) {
    val shape = RoundedCornerShape(ClayRadius.Button)
    Column(
        modifier = modifier
            .clay(shape, fill, elevation = 8.dp)
            .padding(vertical = 16.dp, horizontal = 16.dp),
        verticalArrangement = Arrangement.spacedBy(2.dp),
    ) {
        Text(value, fontSize = 20.sp, fontWeight = FontWeight.ExtraBold, color = valueColor, maxLines = 1)
        Text(label, fontSize = 13.sp, fontWeight = FontWeight.Bold, color = Rvt.Dim, letterSpacing = 0.5.sp)
    }
}

@Composable
private fun ErrorCard(message: String) {
    val shape = RoundedCornerShape(ClayRadius.Card)
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .clay(
                shape,
                Brush.linearGradient(listOf(Color(0xFFFFE3E8), Color(0xFFFFC7D2))),
                shadowColor = Rvt.Bad,
                elevation = 8.dp,
            )
            .padding(horizontal = 24.dp, vertical = 20.dp),
    ) {
        Box(
            Modifier
                .padding(top = 7.dp)
                .size(10.dp)
                .clip(RoundedCornerShape(50))
                .background(Rvt.Bad),
        )
        Spacer(Modifier.width(12.dp))
        Text(
            message,
            fontSize = 15.sp,
            lineHeight = 22.sp,
            color = Rvt.Bad,
        )
    }
}

@Composable
private fun GuideCard() {
    InfoPanel(
        title = "使用步骤",
        fill = Brush.linearGradient(listOf(Color(0xFFFFFBEA), Color(0xFFFDE4A8))),
    ) {
        GuideStep("1", "USB 连接手机和电脑", Rvt.Pink)
        GuideStep("2", "在电脑上启动桌面端并开启中继", Rvt.Lavender)
        GuideStep("3", "回到这里点「启动隧道」", Rvt.Mint)
    }
}

@Composable
private fun GuideStep(index: String, text: String, bubble: Color) {
    Row(verticalAlignment = Alignment.CenterVertically) {
        Box(
            modifier = Modifier
                .size(28.dp)
                .clay(
                    RoundedCornerShape(50),
                    Brush.verticalGradient(listOf(Color.White.copy(alpha = 0.7f), bubble)),
                    elevation = 4.dp,
                ),
            contentAlignment = Alignment.Center,
        ) {
            Text(index, fontSize = 13.sp, fontWeight = FontWeight.ExtraBold, color = Rvt.Text)
        }
        Spacer(Modifier.width(16.dp))
        Text(text, fontSize = 15.sp, lineHeight = 22.sp, color = Rvt.Dim)
    }
}

@Composable
private fun InfoCard() {
    InfoPanel(
        title = "连接信息",
        fill = Brush.linearGradient(listOf(Color(0xFFF6F2FF), Color(0xFFE2D9FD))),
    ) {
        InfoRow("中继", TetherState.relay.ifBlank { "—" })
        InfoRow("隧道", "${TetherService.TUN_IPV4}/24")
        InfoRow("MTU", TetherService.MTU.toString())
    }
}

@Composable
private fun InfoPanel(title: String, fill: Brush, content: @Composable () -> Unit) {
    val shape = RoundedCornerShape(ClayRadius.Card)
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clay(shape, fill, elevation = 10.dp)
            .padding(24.dp),
        verticalArrangement = Arrangement.spacedBy(16.dp),
    ) {
        Text(
            title,
            fontSize = 18.sp,
            fontWeight = FontWeight.Bold,
            color = Color(0xFF8A4A2D),
        )
        content()
    }
}

@Composable
private fun InfoRow(label: String, value: String) {
    Row(verticalAlignment = Alignment.CenterVertically) {
        Text(
            label,
            fontSize = 13.sp,
            fontWeight = FontWeight.Bold,
            color = Rvt.Mute,
            modifier = Modifier.width(56.dp),
        )
        Text(
            value,
            fontSize = 13.sp,
            color = Rvt.Dim,
            fontFamily = FontFamily.Monospace,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
            modifier = Modifier.weight(1f),
        )
    }
}

@Composable
private fun LogSection(running: Boolean) {
    var open by remember { mutableStateOf(false) }
    val logs = TetherState.logs
    val shape = RoundedCornerShape(ClayRadius.Button)

    Column {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .clip(RoundedCornerShape(ClayRadius.Input))
                .clickable { open = !open }
                .padding(vertical = 12.dp, horizontal = 8.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Text("运行日志", fontSize = 15.sp, fontWeight = FontWeight.Bold, color = Rvt.Dim)
            Spacer(Modifier.weight(1f))
            Text(
                when {
                    logs.isBlank() && !running -> "暂未启动"
                    logs.isBlank() -> "无输出"
                    open -> "收起"
                    else -> "展开"
                },
                fontSize = 13.sp,
                fontWeight = FontWeight.Bold,
                color = Rvt.Mute,
            )
        }

        if (open) {
            Spacer(Modifier.height(8.dp))
            // 凹陷的日志区：内阴影方向与凸起体块相反。
            Box(
                modifier = Modifier
                    .fillMaxWidth()
                    .claySunk(shape),
            ) {
                Text(
                    text = logs.ifBlank { "暂无日志输出" },
                    modifier = Modifier
                        .heightIn(max = 240.dp)
                        .verticalScroll(rememberScrollState())
                        .padding(20.dp),
                    fontSize = 12.sp,
                    lineHeight = 18.sp,
                    fontFamily = FontFamily.Monospace,
                    color = if (logs.isBlank()) Rvt.Mute else Rvt.Dim,
                )
            }
        }
    }
}

/* ---------- 手绘图标：不引入图标库，省体积也省依赖 ---------- */

@Composable
private fun DoubleArrowMark(modifier: Modifier = Modifier) {
    Canvas(modifier) {
        val w = size.width
        val h = size.height
        val sw = 2.2.dp.toPx()
        val head = w * 0.23f
        arrow(Offset(w * 0.31f, h * 0.2f), Offset(w * 0.31f, h * 0.8f), head, Color.White, sw)
        arrow(Offset(w * 0.69f, h * 0.8f), Offset(w * 0.69f, h * 0.2f), head, Color.White, sw)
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
private fun PowerMark(color: Color, modifier: Modifier = Modifier) {
    Canvas(modifier) {
        val w = size.width
        val h = size.height
        val sw = 2.4.dp.toPx()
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
