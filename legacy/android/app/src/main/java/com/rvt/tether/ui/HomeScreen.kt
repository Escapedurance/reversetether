package com.rvt.tether.ui

import androidx.compose.animation.core.LinearEasing
import androidx.compose.animation.core.RepeatMode
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.tween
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
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.drawscope.DrawScope
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.rvt.tether.TetherService
import com.rvt.tether.TetherState
import kotlinx.coroutines.delay

/**
 * 主界面。
 *
 * 信息层级：状态 → 速率 → 连接明细 → 日志。
 * 运行中最常看的是「通没通」和「快不快」，所以这两块占视觉重心。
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
                    0.35f to Rvt.Bg,
                    1f to Rvt.Bg,
                ),
            )
            .safeDrawingPadding()
            .verticalScroll(rememberScrollState())
            .padding(horizontal = 18.dp),
    ) {
        Spacer(Modifier.height(14.dp))
        Header()
        Spacer(Modifier.height(20.dp))

        StatusCard(running)
        Spacer(Modifier.height(14.dp))

        ActionButton(
            running = running,
            busy = busy,
            onClick = {
                busy = true
                onToggle()
            },
        )

        TetherState.lastError?.let { msg ->
            Spacer(Modifier.height(12.dp))
            ErrorCard(msg)
        }

        Spacer(Modifier.height(20.dp))
        RateSection(running)

        Spacer(Modifier.height(12.dp))
        MetricsRow(running)

        if (!running) {
            Spacer(Modifier.height(20.dp))
            GuideCard()
        } else {
            Spacer(Modifier.height(20.dp))
            InfoCard()
        }

        Spacer(Modifier.height(20.dp))
        LogSection(running)

        Spacer(Modifier.height(28.dp))
    }
}

@Composable
private fun Header() {
    Row(verticalAlignment = Alignment.CenterVertically) {
        Box(
            modifier = Modifier
                .size(36.dp)
                .clip(RoundedCornerShape(11.dp))
                .background(
                    Brush.linearGradient(
                        listOf(Rvt.AccentSoft, Rvt.Accent, Color(0xFF0B4BB3)),
                    ),
                ),
            contentAlignment = Alignment.Center,
        ) {
            DoubleArrowMark(Modifier.size(19.dp))
        }
        Spacer(Modifier.width(12.dp))
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            Text(
                "反向网络共享",
                fontSize = 17.sp,
                fontWeight = FontWeight.SemiBold,
                color = Rvt.Text,
                letterSpacing = 0.2.sp,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            Text(
                "USB 借用电脑网络 · 免 root",
                fontSize = 10.5.sp,
                color = Rvt.Mute,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
        }
    }
}

@Composable
private fun StatusCard(running: Boolean) {
    val shape = RoundedCornerShape(18.dp)
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .clip(shape)
            .background(Brush.linearGradient(listOf(Rvt.Card2, Rvt.Card)))
            .border(1.dp, Rvt.Line, shape)
            .padding(18.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        StatusRing(running, Modifier.size(76.dp))
        Spacer(Modifier.width(16.dp))
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(4.dp)) {
            Text(
                when {
                    running -> "隧道已连接"
                    TetherState.lastError != null -> "启动失败"
                    else -> "等待启动"
                },
                fontSize = 19.sp,
                fontWeight = FontWeight.SemiBold,
                color = when {
                    running -> Rvt.Text
                    TetherState.lastError != null -> Rvt.Bad
                    else -> Rvt.Text
                },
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
                fontSize = 11.5.sp,
                lineHeight = 16.sp,
                color = Rvt.Mute,
                maxLines = 2,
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
        val stroke = 4.5.dp.toPx()
        val pad = stroke / 2 + 3.dp.toPx()
        val arcSize = Size(size.width - pad * 2, size.height - pad * 2)
        val topLeft = Offset(pad, pad)

        drawArc(
            color = Color(0xFF2E3B4A),
            startAngle = 0f,
            sweepAngle = 360f,
            useCenter = false,
            topLeft = topLeft,
            size = arcSize,
            style = Stroke(width = stroke),
        )

        if (running) {
            drawArc(
                color = Rvt.Accent,
                startAngle = sweep,
                sweepAngle = 100f,
                useCenter = false,
                topLeft = topLeft,
                size = arcSize,
                style = Stroke(width = stroke, cap = StrokeCap.Round),
            )
            drawArc(
                color = Rvt.Accent.copy(alpha = 0.28f),
                startAngle = sweep + 110f,
                sweepAngle = 22f,
                useCenter = false,
                topLeft = topLeft,
                size = arcSize,
                style = Stroke(width = stroke, cap = StrokeCap.Round),
            )
        }

        drawCircle(
            color = if (running) Rvt.Ok else Rvt.Mute.copy(alpha = 0.55f),
            radius = 4.5.dp.toPx(),
            center = center,
        )
    }
}

@Composable
private fun ActionButton(running: Boolean, busy: Boolean, onClick: () -> Unit) {
    val shape = RoundedCornerShape(16.dp)
    val base = Modifier
        .fillMaxWidth()
        .clip(shape)
        .clickable(enabled = !busy, onClick = onClick)
    val deco = if (running) {
        Modifier
            .background(Rvt.Card2)
            .border(1.dp, Rvt.Bad.copy(alpha = 0.55f), shape)
    } else {
        Modifier.background(
            Brush.horizontalGradient(listOf(Rvt.AccentSoft, Rvt.Accent)),
        )
    }
    val tint = when {
        busy -> if (running) Rvt.Mute else Color.White.copy(alpha = 0.75f)
        running -> Rvt.Bad
        else -> Color.White
    }

    Box(
        base.then(deco).padding(vertical = 15.dp),
        contentAlignment = Alignment.Center,
    ) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            PowerMark(tint, Modifier.size(17.dp))
            Spacer(Modifier.width(9.dp))
            Text(
                when {
                    busy -> "正在启动…"
                    running -> "断开连接"
                    else -> "启动隧道"
                },
                fontSize = 15.5.sp,
                fontWeight = FontWeight.SemiBold,
                color = tint,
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

    Row(horizontalArrangement = Arrangement.spacedBy(12.dp)) {
        RateCard(
            label = "下行",
            arrow = "↓",
            tint = Rvt.Down,
            speed = speedParts(down),
            total = "累计 ${TetherState.human(TetherState.bytesDown)}",
            modifier = Modifier.weight(1f),
        )
        RateCard(
            label = "上行",
            arrow = "↑",
            tint = Rvt.Up,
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
    speed: Pair<String, String>,
    total: String,
    modifier: Modifier = Modifier,
) {
    val shape = RoundedCornerShape(15.dp)
    Column(
        modifier = modifier
            .clip(shape)
            .background(Rvt.Card)
            .border(1.dp, Rvt.LineSoft, shape)
            .padding(horizontal = 12.dp, vertical = 12.dp),
    ) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            Text(arrow, fontSize = 12.sp, fontWeight = FontWeight.Bold, color = tint)
            Spacer(Modifier.width(5.dp))
            Text(label, fontSize = 10.5.sp, color = Rvt.Mute, maxLines = 1)
        }
        Spacer(Modifier.height(6.dp))
        Row(verticalAlignment = Alignment.Bottom) {
            Text(
                speed.first,
                fontSize = 19.sp,
                fontWeight = FontWeight.SemiBold,
                color = Rvt.Text,
                maxLines = 1,
            )
            Spacer(Modifier.width(3.dp))
            Text(
                speed.second,
                fontSize = 9.5.sp,
                color = Rvt.Mute,
                maxLines = 1,
                modifier = Modifier.padding(bottom = 2.dp),
            )
        }
        Spacer(Modifier.height(2.dp))
        Text(total, fontSize = 10.sp, color = Rvt.Mute, maxLines = 1)
    }
}

@Composable
private fun MetricsRow(running: Boolean) {
    Row(horizontalArrangement = Arrangement.spacedBy(10.dp)) {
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
) {
    val shape = RoundedCornerShape(13.dp)
    Column(
        modifier = modifier
            .clip(shape)
            .background(Rvt.Card)
            .border(1.dp, Rvt.LineSoft, shape)
            .padding(vertical = 11.dp, horizontal = 12.dp),
        verticalArrangement = Arrangement.spacedBy(3.dp),
    ) {
        Text(value, fontSize = 17.sp, fontWeight = FontWeight.SemiBold, color = valueColor)
        Text(label, fontSize = 10.5.sp, color = Rvt.Mute)
    }
}

@Composable
private fun ErrorCard(message: String) {
    val shape = RoundedCornerShape(13.dp)
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .clip(shape)
            .background(Rvt.Bad.copy(alpha = 0.08f))
            .border(1.dp, Rvt.Bad.copy(alpha = 0.35f), shape)
            .padding(horizontal = 13.dp, vertical = 11.dp),
    ) {
        Box(
            Modifier
                .padding(top = 5.dp)
                .size(6.dp)
                .clip(RoundedCornerShape(50))
                .background(Rvt.Bad),
        )
        Spacer(Modifier.width(9.dp))
        Text(
            message,
            fontSize = 12.sp,
            lineHeight = 17.sp,
            color = Rvt.Bad,
        )
    }
}

@Composable
private fun GuideCard() {
    val shape = RoundedCornerShape(15.dp)
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(shape)
            .background(Rvt.Card.copy(alpha = 0.6f))
            .border(1.dp, Rvt.LineSoft, shape)
            .padding(horizontal = 16.dp, vertical = 14.dp),
        verticalArrangement = Arrangement.spacedBy(9.dp),
    ) {
        Text(
            "使用步骤",
            fontSize = 11.sp,
            fontWeight = FontWeight.Medium,
            color = Rvt.Mute,
            letterSpacing = 0.6.sp,
        )
        GuideStep("1", "USB 连接手机和电脑")
        GuideStep("2", "在电脑上启动桌面端并开启中继")
        GuideStep("3", "回到这里点「启动隧道」")
    }
}

@Composable
private fun GuideStep(index: String, text: String) {
    Row(verticalAlignment = Alignment.CenterVertically) {
        Box(
            modifier = Modifier
                .size(17.dp)
                .clip(RoundedCornerShape(50))
                .background(Rvt.Accent.copy(alpha = 0.14f)),
            contentAlignment = Alignment.Center,
        ) {
            Text(index, fontSize = 9.5.sp, fontWeight = FontWeight.Bold, color = Rvt.AccentSoft)
        }
        Spacer(Modifier.width(9.dp))
        Text(text, fontSize = 12.sp, lineHeight = 17.sp, color = Rvt.Dim)
    }
}

@Composable
private fun InfoCard() {
    val shape = RoundedCornerShape(15.dp)
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(shape)
            .background(Rvt.Card.copy(alpha = 0.6f))
            .border(1.dp, Rvt.LineSoft, shape)
            .padding(horizontal = 16.dp, vertical = 14.dp),
        verticalArrangement = Arrangement.spacedBy(9.dp),
    ) {
        Text(
            "连接信息",
            fontSize = 11.sp,
            fontWeight = FontWeight.Medium,
            color = Rvt.Mute,
            letterSpacing = 0.6.sp,
        )
        InfoRow("中继", TetherState.relay.ifBlank { "—" })
        InfoRow("隧道", "${TetherService.TUN_IPV4}/24")
        InfoRow("MTU", TetherService.MTU.toString())
    }
}

@Composable
private fun InfoRow(label: String, value: String) {
    Row(verticalAlignment = Alignment.CenterVertically) {
        Text(
            label,
            fontSize = 11.5.sp,
            color = Rvt.Mute,
            modifier = Modifier.width(52.dp),
        )
        Text(
            value,
            fontSize = 11.5.sp,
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
    val shape = RoundedCornerShape(13.dp)

    Column {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .clip(RoundedCornerShape(10.dp))
                .clickable { open = !open }
                .padding(vertical = 8.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Text("运行日志", fontSize = 12.sp, fontWeight = FontWeight.Medium, color = Rvt.Dim)
            Spacer(Modifier.weight(1f))
            Text(
                when {
                    logs.isBlank() && !running -> "暂未启动"
                    logs.isBlank() -> "无输出"
                    open -> "收起"
                    else -> "展开"
                },
                fontSize = 11.sp,
                color = Rvt.Mute,
            )
        }

        if (open) {
            Spacer(Modifier.height(6.dp))
            Box(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(shape)
                    .background(Color(0xFF090D12))
                    .border(1.dp, Rvt.LineSoft, shape),
            ) {
                Text(
                    text = logs.ifBlank { "暂无日志输出" },
                    modifier = Modifier
                        .heightIn(max = 240.dp)
                        .verticalScroll(rememberScrollState())
                        .padding(12.dp),
                    fontSize = 10.5.sp,
                    lineHeight = 15.sp,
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
        val sw = 1.6.dp.toPx()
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
        val sw = 1.9.dp.toPx()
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
