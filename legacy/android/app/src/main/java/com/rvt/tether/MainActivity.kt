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
import com.rvt.tether.ui.RvtTheme
import com.rvt.tether.ui.TetherScreen

class MainActivity : ComponentActivity() {

    private var pendingPort = TetherService.DEFAULT_PORT
    private var pendingDns = TetherService.TUN_IPV4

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
        // 界面固定为浅色粘土风，系统栏图标必须用深色，否则深色系统下状态栏看不见。
        enableEdgeToEdge(
            statusBarStyle = SystemBarStyle.light(Color.TRANSPARENT, Color.TRANSPARENT),
            navigationBarStyle = SystemBarStyle.light(Color.TRANSPARENT, Color.TRANSPARENT),
        )
        super.onCreate(savedInstanceState)

        setContent {
            RvtTheme {
                TetherScreen(onToggle = ::toggle)
            }
        }

        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            notificationPermission.launch(Manifest.permission.POST_NOTIFICATIONS)
        }

        applyIntent(intent)
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        setIntent(intent)
        applyIntent(intent)
    }

    /** 读取 adb 传入的参数；带 autostart 时直接尝试连上。 */
    private fun applyIntent(intent: Intent?) {
        if (intent == null) return
        pendingPort = intent.getIntExtra(TetherService.EXTRA_PORT, TetherService.DEFAULT_PORT)
        pendingDns = intent.getStringExtra(TetherService.EXTRA_DNS) ?: TetherService.TUN_IPV4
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
        startForegroundService(TetherService.startIntent(this, pendingPort, pendingDns))
    }
}
