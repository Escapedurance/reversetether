export interface ErrorFixTip {
  title: string;
  steps: string[];
}

/**
 * 根据后端/adb 常见报错文本（含国产 ROM 拦截场景）生成可执行的简明排障建议。
 */
export function diagnoseErrorTip(message: string): ErrorFixTip | null {
  const text = (message || '').trim();
  if (!text) return null;
  const lower = text.toLowerCase();

  if (
    lower.includes('install_failed_user_restricted') ||
    lower.includes('install_failed_aborted') ||
    lower.includes('securityexception') ||
    lower.includes('install via usb')
  ) {
    return {
      title: '手机拦截了 USB 自动安装',
      steps: [
        '小米 / HyperOS：进入「开发者选项」开启「USB 安装」与「USB 调试（安全设置）」，安装弹窗出现时点击「允许」。',
        'OPPO / vivo / 华为：关闭「监控 ADB 安装应用」或先在系统设置中允许通过 USB 安装，再点击重试。',
        '若仍被系统限制，可将电脑目录中的 rvt-tether.apk 传到手机手动安装一次。',
      ],
    };
  }

  if (lower.includes('unauthorized') || text.includes('未授权')) {
    return {
      title: '手机尚未授予 USB 调试信任',
      steps: [
        '解锁手机屏幕，在弹出的「允许 USB 调试」对话框中勾选「一律允许」并点确定。',
        '若未弹窗，在「开发者选项」中点击「撤销 USB 调试授权」后重新插拔数据线。',
      ],
    };
  }

  if (lower.includes('offline') || lower.includes('device not found') || lower.includes('no devices')) {
    return {
      title: 'USB 连接不稳定或设备离线',
      steps: [
        '确认使用的是带数据传输功能的数据线（部分充电线无法通信），并优先插主板后置 USB 口。',
        '在手机下拉通知栏将 USB 用途切换为「传输文件 (MTP)」，再点右上角刷新。',
      ],
    };
  }

  if (lower.includes('vpn') && (lower.includes('denied') || lower.includes('cancel') || text.includes('权限') || text.includes('拒绝'))) {
    return {
      title: '手机端未允许 VPN 隧道权限',
      steps: [
        '点击「连接共享」后解锁手机屏幕，在系统弹出的「网络连接请求」中点击「确定」。',
        '为防锁屏后断流，建议在手机电池设置中将「反向网络共享」设为「无限制 / 允许后台运行」。',
      ],
    };
  }

  return null;
}
