package com.rvt.tether

import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import org.json.JSONObject

/**
 * 进程内的运行状态。Service 写入，Compose 直接读取，
 * 避免 Activity 与 Service 之间来回绑定。
 */
object TetherState {
    var running by mutableStateOf(false)
    var relay by mutableStateOf("")
    var rxPackets by mutableStateOf(0L)
    var txPackets by mutableStateOf(0L)
    var tcpActive by mutableStateOf(0L)
    var udpActive by mutableStateOf(0L)
    var bytesUp by mutableStateOf(0L)
    var bytesDown by mutableStateOf(0L)
    var failures by mutableStateOf(0L)
    var uptimeSecs by mutableStateOf(0L)
    var lastError by mutableStateOf<String?>(null)
    var logs by mutableStateOf("")

    /** 仅驻留进程内存的当前会话 RVTS 密钥（不落盘、不留在 Intent），供同会话内手机端手动重连复用。 */
    @Volatile
    var sessionKey: String = ""

    /** 解析 Go 核心返回的状态 JSON。 */
    fun apply(json: String) {
        try {
            val o = JSONObject(json)
            running = o.optBoolean("running", false)
            relay = o.optString("relay", "")
            rxPackets = o.optLong("rxPackets")
            txPackets = o.optLong("txPackets")
            tcpActive = o.optLong("tcpActive")
            udpActive = o.optLong("udpActive")
            bytesUp = o.optLong("bytesUp")
            bytesDown = o.optLong("bytesDown")
            failures = o.optLong("failures")
            uptimeSecs = o.optLong("uptimeSecs")
        } catch (_: Exception) {
            // 状态串格式异常时保留上一次的值即可。
        }
    }

    /** 把字节数格式化成易读单位。 */
    fun human(n: Long): String {
        if (n < 1024) return "$n B"
        val units = arrayOf("KiB", "MiB", "GiB", "TiB")
        var v = n.toDouble() / 1024
        var i = 0
        while (v >= 1024 && i < units.size - 1) {
            v /= 1024
            i++
        }
        return String.format("%.1f %s", v, units[i])
    }
}
