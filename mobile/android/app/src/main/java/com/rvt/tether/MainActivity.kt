package com.rvt.tether

import android.Manifest
import android.content.Intent
import android.graphics.Color
import android.net.VpnService
import android.os.Build
import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.SystemBarStyle
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import com.rvt.tether.ui.RvtTheme
import com.rvt.tether.ui.TetherScreen

class MainActivity : ComponentActivity() {

    private var pendingPort = TetherService.DEFAULT_PORT
    private var pendingDns = TetherService.TUN_IPV4
    private var pendingEnableIpv6 = false
    private var pendingBypassApps = ""

    /** VPN 授权结果回调。系统只在首次请求时弹窗。 */
    private val vpnPermission =
        registerForActivityResult(ActivityResultContracts.StartActivityForResult()) { result ->
            if (result.resultCode == RESULT_OK) {
                launchService()
            } else {
                TetherState.lastError = "你取消了 VPN 授权，隧道无法建立"
            }
        }

    private val notificationPermission =
        registerForActivityResult(ActivityResultContracts.RequestPermission()) { }

    override fun onCreate(savedInstanceState: Bundle?) {
        val prefs = getSharedPreferences("rvt_ui", MODE_PRIVATE)
        val initialDark = prefs.getBoolean("dark_theme_v2", false)
        applySystemBars(initialDark)
        super.onCreate(savedInstanceState)

        setContent {
            var darkTheme by remember { mutableStateOf(initialDark) }
            LaunchedEffect(darkTheme) {
                applySystemBars(darkTheme)
                prefs.edit().putBoolean("dark_theme_v2", darkTheme).apply()
            }
            RvtTheme(darkTheme = darkTheme) {
                TetherScreen(
                    darkTheme = darkTheme,
                    onToggleTheme = { darkTheme = !darkTheme },
                    onToggle = ::toggle,
                )
            }
        }

        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            notificationPermission.launch(Manifest.permission.POST_NOTIFICATIONS)
        }

        applyIntent(intent)
    }

    private fun applySystemBars(darkTheme: Boolean) {
        val style = if (darkTheme) {
            SystemBarStyle.dark(Color.TRANSPARENT)
        } else {
            SystemBarStyle.light(Color.TRANSPARENT, Color.TRANSPARENT)
        }
        enableEdgeToEdge(statusBarStyle = style, navigationBarStyle = style)
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        setIntent(intent)
        applyIntent(intent)
    }

    private fun isTrustedControlCaller(): Boolean {
        val caller = callingPackage
        if (caller != null && caller != packageName && caller != "com.android.shell") {
            return false
        }
        val ref = referrer
        if (ref != null && ref.scheme == "android-app") {
            val host = ref.host
            if (!host.isNullOrEmpty() && host != packageName && host != "com.android.shell") {
                return false
            }
        }
        return true
    }

    /** 读取 adb 传入的参数；带 autostart 时直接尝试连上。 */
    private fun applyIntent(intent: Intent?) {
        if (intent == null) return
        val incomingKey = intent.getStringExtra(TetherService.EXTRA_KEY) ?: ""
        // 读出后立刻从 Intent 抹除会话密钥，避免长期驻留在 ActivityManager dumpsys 历史中。
        intent.removeExtra(TetherService.EXTRA_KEY)
        if (!isTrustedControlCaller() || TetherState.running) return

        pendingPort = intent.getIntExtra(TetherService.EXTRA_PORT, TetherService.DEFAULT_PORT)
        pendingDns = intent.getStringExtra(TetherService.EXTRA_DNS) ?: TetherService.TUN_IPV4
        pendingEnableIpv6 = intent.getBooleanExtra(TetherService.EXTRA_ENABLE_IPV6, false)
        pendingBypassApps = intent.getStringExtra(TetherService.EXTRA_BYPASS_APPS) ?: ""
        if (incomingKey.isNotEmpty()) {
            TetherState.sessionKey = incomingKey
        }
        val autostart = intent.getBooleanExtra(TetherService.EXTRA_AUTOSTART, false)
        if (autostart && !TetherState.running) {
            toggle()
        }
    }

    private fun toggle() {
        // 这里任何异常都不能静默吞掉：服务没起来用户只会看到按钮没反应。
        try {
            if (TetherState.running) {
                startService(TetherService.stopIntent(this))
                return
            }
            val request = VpnService.prepare(this)
            if (request != null) {
                vpnPermission.launch(request)
            } else {
                launchService()
            }
        } catch (e: Exception) {
            TetherState.lastError = "启动失败: ${e.message}"
            android.util.Log.e("RVT", "toggle failed", e)
        }
    }

    private fun launchService() {
        val key = TetherState.sessionKey
        startForegroundService(
            TetherService.startIntent(
                this,
                pendingPort,
                pendingDns,
                key,
                pendingEnableIpv6,
                pendingBypassApps,
            ),
        )
    }
}
