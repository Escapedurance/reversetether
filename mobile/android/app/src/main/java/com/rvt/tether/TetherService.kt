package com.rvt.tether

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.net.VpnService
import android.os.Build
import android.os.ParcelFileDescriptor
import androidx.core.app.NotificationCompat
import com.rvt.core.Core
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

/**
 * 隧道服务。
 *
 * 职责只有三件事：建立 tun、把 fd 交给 Go 核心、维持前台通知。
 * 所有 IP 包的处理都在 Go 侧的 gVisor 协议栈里完成。
 */
class TetherService : VpnService() {

    private var tun: ParcelFileDescriptor? = null
    private var statsJob: Job? = null
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
    private var shuttingDown = false

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        when (intent?.action) {
            ACTION_STOP -> {
                shutdown()
                return START_NOT_STICKY
            }
            ACTION_START -> {
                shuttingDown = false
                val port = intent.getIntExtra(EXTRA_PORT, DEFAULT_PORT)
                val dns = intent.getStringExtra(EXTRA_DNS) ?: TUN_IPV4
                val keyHex = intent.getStringExtra(EXTRA_KEY) ?: ""
                val enableIpv6 = intent.getBooleanExtra(EXTRA_ENABLE_IPV6, false)
                val bypassApps = intent.getStringExtra(EXTRA_BYPASS_APPS) ?: ""
                intent.removeExtra(EXTRA_KEY)
                if (!startTunnel(port, dns, keyHex, enableIpv6, bypassApps)) {
                    shutdown()
                    return START_NOT_STICKY
                }
                return START_NOT_STICKY
            }
        }
        return START_NOT_STICKY
    }

    private fun startTunnel(
        port: Int,
        dns: String,
        keyHex: String = "",
        enableIpv6: Boolean = false,
        bypassApps: String = "",
    ): Boolean {
        if (Core.running()) return true

        createChannel()
        val notification = buildNotification()
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
            startForeground(NOTIF_ID, notification, ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE)
        } else {
            startForeground(NOTIF_ID, notification)
        }

        val builder = Builder()
            .setSession("rvt-tether")
            .setMtu(MTU)
            .addAddress(TUN_IPV4, 24)
            .addDnsServer(dns)
            .addRoute("0.0.0.0", 0)
            .setBlocking(true)
            .setMetered(false)

        // 默认不配 IPv6（防电脑无 IPv6 出口时超时）；当用户显式开启双栈开关时启用 IPv6 路由。
        if (enableIpv6) {
            builder.addAddress(TUN_IPV6, 64)
            builder.addRoute("::", 0)
        }

        // 必须把自己排除在隧道外，否则连接中继的 socket 也会被路由进 tun，形成死循环。
        try {
            builder.addDisallowedApplication(packageName)
        } catch (_: Exception) {
            // 极少数 ROM 上会抛异常，此时依赖 127.0.0.1 不走 VPN 的默认行为。
        }

        // 分应用代理（Split Tunneling）：将用户指定的包名排除在 VPN 隧道之外。
        if (bypassApps.isNotBlank()) {
            bypassApps.split(',', ';', ' ', '\n', '\r', '\t')
                .asSequence()
                .map { it.trim() }
                .filter { it.isNotEmpty() && it != packageName }
                .distinct()
                .forEach { pkg ->
                    try {
                        builder.addDisallowedApplication(pkg)
                    } catch (_: Exception) {
                        // 目标应用未安装或系统限制时静默跳过，避免影响整条隧道启动。
                    }
                }
        }

        val pfd = try {
            builder.establish()
        } catch (e: Exception) {
            TetherState.lastError = "建立 tun 失败: ${e.message}"
            return false
        }

        if (pfd == null) {
            TetherState.lastError = "VPN 授权失败，或已被其他 VPN 应用占用"
            return false
        }

        val rawFd = pfd.detachFd()
        return try {
            // 必须把 fd 的所有权交给 Go 侧（detachFd），不能传 pfd.fd。
            // 用 getFd() 让 Java 继续持有的话，Go 读到的是同一个描述符的副本，
            // 只能读到建立瞬间队列里的包，之后内核写入的数据再也读不到——
            // 表现为"隧道已连接"但上下行永远是 0，所有应用报无网络。
            if (keyHex.isNotEmpty()) {
                Core.startWithKey(
                    rawFd.toLong(),
                    MTU.toLong(),
                    "127.0.0.1:$port",
                    "$TUN_IPV4/24",
                    "$TUN_IPV6/64",
                    keyHex,
                )
            } else {
                Core.start(
                    rawFd.toLong(),
                    MTU.toLong(),
                    "127.0.0.1:$port",
                    "$TUN_IPV4/24",
                    "$TUN_IPV6/64",
                )
            }
            // detach 之后 pfd 不再持有 fd，由 Go 侧负责关闭。
            tun = null
            TetherState.lastError = null
            TetherState.running = true
            startStatsLoop()
            true
        } catch (e: Exception) {
            try {
                ParcelFileDescriptor.adoptFd(rawFd).close()
            } catch (_: Exception) {
            }
            TetherState.lastError = "核心启动失败: ${e.message}"
            false
        }
    }

    private fun startStatsLoop() {
        statsJob?.cancel()
        statsJob = scope.launch {
            while (isActive) {
                try {
                    // 核心因为与电脑失联而自行退出时，必须在这里把 VPN 一起收掉。
                    // 否则 tun 还挂着，应用的全部流量继续往一个已经不存在的中继里灌，
                    // 手机表现就是"连着 VPN 却完全没网"，而且没有任何提示。
                    if (!Core.running()) {
                        onCoreGone()
                        return@launch
                    }
                    TetherState.apply(Core.stats())
                    TetherState.logs = Core.logs()
                } catch (_: Exception) {
                    // 核心正在停止时读状态会抛异常，忽略即可。
                }
                delay(1000)
            }
        }
    }

    /** 核心已退出：收起前台服务与 tun，并把原因写给界面。 */
    private suspend fun onCoreGone() {
        val reason = try {
            if (Core.linkLost()) "与电脑的连接已断开，隧道已自动关闭" else "隧道已停止"
        } catch (_: Exception) {
            "隧道已停止"
        }
        withContext(Dispatchers.Main) {
            TetherState.lastError = reason
            shutdown(clearError = false)
        }
    }

    private fun shutdown(clearError: Boolean = true) {
        if (shuttingDown) return
        shuttingDown = true

        statsJob?.cancel()
        statsJob = null
        try {
            Core.stop()
        } catch (_: Exception) {
        }
        try {
            tun?.close()
        } catch (_: Exception) {
        }
        tun = null
        TetherState.running = false
        if (clearError) {
            TetherState.lastError = null
        }

        stopForeground(STOP_FOREGROUND_REMOVE)
        stopSelf()
    }

    /** 用户切换到其他 VPN 应用时系统会回调这里。 */
    override fun onRevoke() {
        shutdown()
        super.onRevoke()
    }

    override fun onDestroy() {
        scope.cancel()
        if (Core.running()) {
            shutdown()
        }
        super.onDestroy()
    }

    private fun createChannel() {
        val manager = getSystemService(NotificationManager::class.java)
        val channel = NotificationChannel(
            CHANNEL_ID,
            getString(R.string.notif_channel),
            NotificationManager.IMPORTANCE_LOW,
        ).apply {
            setShowBadge(false)
        }
        manager.createNotificationChannel(channel)
    }

    private fun buildNotification(): Notification {
        val open = PendingIntent.getActivity(
            this, 0,
            Intent(this, MainActivity::class.java),
            PendingIntent.FLAG_IMMUTABLE,
        )
        val stop = PendingIntent.getService(
            this, 1,
            stopIntent(this),
            PendingIntent.FLAG_IMMUTABLE,
        )
        return NotificationCompat.Builder(this, CHANNEL_ID)
            .setContentTitle(getString(R.string.notif_title))
            .setContentText(getString(R.string.notif_text))
            .setSmallIcon(R.drawable.ic_launcher_monochrome)
            .setOngoing(true)
            .setPriority(NotificationCompat.PRIORITY_LOW)
            .addAction(0, "断开", stop)
            .setContentIntent(open)
            .build()
    }

    companion object {
        const val ACTION_START = "com.rvt.tether.action.START"
        const val ACTION_STOP = "com.rvt.tether.action.STOP"
        const val EXTRA_PORT = "tunnel_port"
        const val EXTRA_DNS = "tunnel_dns"
        const val EXTRA_KEY = "tunnel_key"
        const val EXTRA_ENABLE_IPV6 = "enable_ipv6"
        const val EXTRA_BYPASS_APPS = "bypass_apps"
        const val EXTRA_AUTOSTART = "autostart"

        const val TUN_IPV4 = "10.66.0.1"
        const val TUN_IPV6 = "fd66::1"
        // 借鉴 sing-tun / mihomo：VpnService TUN 为本机内存接口且在 gVisor 做 L4 终结，
        // 9000 MTU 不会引起公网分片，可将 TUN read/write 系统调用与包分配次数降低约 6 倍。
        const val MTU = 9000
        const val DEFAULT_PORT = 31416

        private const val CHANNEL_ID = "rvt_tunnel"
        private const val NOTIF_ID = 1001

        fun startIntent(
            ctx: Context,
            port: Int,
            dns: String,
            keyHex: String = "",
            enableIpv6: Boolean = false,
            bypassApps: String = "",
        ): Intent =
            Intent(ctx, TetherService::class.java).apply {
                action = ACTION_START
                putExtra(EXTRA_PORT, port)
                putExtra(EXTRA_DNS, dns)
                if (keyHex.isNotEmpty()) {
                    putExtra(EXTRA_KEY, keyHex)
                }
                if (enableIpv6) {
                    putExtra(EXTRA_ENABLE_IPV6, true)
                }
                if (bypassApps.isNotBlank()) {
                    putExtra(EXTRA_BYPASS_APPS, bypassApps)
                }
            }

        fun stopIntent(ctx: Context): Intent =
            Intent(ctx, TetherService::class.java).apply { action = ACTION_STOP }
    }
}
