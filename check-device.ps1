#requires -Version 5.1
<#
.SYNOPSIS
    反向网络共享 - 设备接入自检
.DESCRIPTION
    重启 adb 服务端、列出设备状态、检查 USB 总线是否枚举到手机，
    并按具体情况给出排查建议。纯只读诊断，除重启 adb 服务端外不改动系统。
.PARAMETER Install
    检测到可用设备后顺带安装 dist\rvt.apk（已安装则跳过）
.PARAMETER WaitSec
    等待设备接入的秒数，默认 0 表示只查一次
.EXAMPLE
    .\check-device.cmd
    .\check-device.cmd -Install
    .\check-device.cmd -WaitSec 30 -Install
#>
[CmdletBinding()]
param(
    [switch]$Install,
    [int]$WaitSec = 0
)

$ErrorActionPreference = 'SilentlyContinue'
$ProgressPreference = 'SilentlyContinue'

$root = Split-Path -Parent $MyInvocation.MyCommand.Path
$apk = Join-Path $root 'dist\rvt.apk'
$pkg = 'com.rvt.tether'

function Head($t) { Write-Host "`n== $t ==" -ForegroundColor Cyan }
function Ok($t) { Write-Host "[ok] $t" -ForegroundColor Green }
function Bad($t) { Write-Host "[x]  $t" -ForegroundColor Red }
function Warn($t) { Write-Host "[!]  $t" -ForegroundColor Yellow }
function Step($t) { Write-Host "     $t" -ForegroundColor Gray }

# ---------------------------------------------------------------- 1. 定位 adb
Head '定位 adb'

$cands = @()
$cmdFound = Get-Command adb -ErrorAction SilentlyContinue
if ($cmdFound) { $cands += $cmdFound.Source }
foreach ($h in @($env:ANDROID_HOME, $env:ANDROID_SDK_ROOT)) {
    if ($h) { $cands += (Join-Path $h 'platform-tools\adb.exe') }
}
if ($env:LOCALAPPDATA) { $cands += (Join-Path $env:LOCALAPPDATA 'Android\Sdk\platform-tools\adb.exe') }
$cands += 'C:\Android\platform-tools\adb.exe'
$cands += (Join-Path $root 'platform-tools\adb.exe')

$adb = $cands | Where-Object { $_ -and (Test-Path $_) } | Select-Object -First 1
if (-not $adb) {
    Bad '找不到 adb.exe'
    Step '请安装 Android SDK Platform-Tools，或把 platform-tools 目录加进 PATH'
    exit 1
}
Ok "adb = $adb"

$ver = (& $adb version 2>&1 | Select-Object -First 1)
Ok "版本 $ver"

# ------------------------------------------------------- 2. 重启 adb 服务端
Head '重启 adb 服务端'

& $adb kill-server 2>&1 | Out-Null
Start-Sleep -Milliseconds 300
& $adb start-server 2>&1 | Out-Null

$deadline = (Get-Date).AddSeconds([Math]::Max($WaitSec, 1))
$rows = @()
do {
    Start-Sleep -Milliseconds 700
    $rows = @(& $adb devices 2>$null | Select-Object -Skip 1 | Where-Object { $_ -match '\S' })
} while ($rows.Count -eq 0 -and (Get-Date) -lt $deadline)
Ok '服务端已重启'

# ------------------------------------------------------------- 3. 设备状态
Head '设备列表'

$ready = @()
$unauth = @()
$offline = @()

foreach ($line in $rows) {
    if ($line -match '^(\S+)\s+(\S+)') {
        $serial = $matches[1]
        $state = $matches[2]
        switch ($state) {
            'device' { $ready += $serial; Ok "$serial  device（可用）" }
            'unauthorized' { $unauth += $serial; Warn "$serial  unauthorized（未授权）" }
            'offline' { $offline += $serial; Warn "$serial  offline（离线）" }
            default { Warn "$serial  $state" }
        }
    }
}
if ($rows.Count -eq 0) { Bad 'adb 没有列出任何设备' }

# --------------------------------------------------------- 4. USB 总线枚举
Head 'USB 总线枚举'

$android = @(Get-PnpDevice -PresentOnly | Where-Object {
        $_.InstanceId -like '*VID_2717*' -or
        $_.InstanceId -like '*VID_18D1*' -or
        $_.InstanceId -like '*VID_04E8*' -or
        $_.InstanceId -like '*VID_12D1*' -or
        $_.Class -in @('ADB', 'AndroidUsbDeviceClass', 'WPD') -or
        $_.FriendlyName -like '*Android*' -or
        $_.FriendlyName -like '*Xiaomi*' -or
        $_.FriendlyName -like '*HyperOS*'
    })

$abnormal = @(Get-PnpDevice -PresentOnly | Where-Object {
        $_.Status -ne 'OK' -and $_.InstanceId -like 'USB*'
    })

$usbCount = @(Get-PnpDevice -PresentOnly -Class USB).Count
Write-Host "     当前 USB 设备总数: $usbCount"

if ($android.Count -gt 0) {
    Ok '系统已枚举到 Android 相关设备：'
    $android | ForEach-Object { Step ("{0,-12} {1,-10} {2}" -f $_.Status, $_.Class, $_.FriendlyName) }
} else {
    Bad 'USB 总线上没有任何 Android 设备'
    Step '手机要么没插好，要么处于「仅充电」模式（该模式下 Windows 完全看不到设备）'
}

if ($abnormal.Count -gt 0) {
    Warn '存在驱动异常的 USB 设备：'
    $abnormal | ForEach-Object { Step ("{0,-12} {1}" -f $_.Status, $_.FriendlyName) }
}

$hasAdbIface = @($android | Where-Object { $_.Class -eq 'ADB' -or $_.FriendlyName -like '*ADB*' }).Count -gt 0
$hasWpdIface = @($android | Where-Object { $_.Class -eq 'WPD' }).Count -gt 0

# -------------------------------------------------------------- 5. 结论
Head '结论'

if ($ready.Count -gt 0) {
    Ok "设备可用: $($ready -join ', ')"
    $d = $ready[0]

    $model = (& $adb -s $d shell getprop ro.product.model 2>&1 | Out-String).Trim()
    $rel = (& $adb -s $d shell getprop ro.build.version.release 2>&1 | Out-String).Trim()
    $sdk = (& $adb -s $d shell getprop ro.build.version.sdk 2>&1 | Out-String).Trim()
    $abi = (& $adb -s $d shell getprop ro.product.cpu.abi 2>&1 | Out-String).Trim()
    Ok "机型 $model · Android $rel (SDK $sdk) · $abi"

    $installed = ((& $adb -s $d shell pm list packages $pkg 2>&1 | Out-String).Trim() -eq "package:$pkg")
    if ($installed) {
        Ok "设备端已安装（$pkg）"
    } else {
        Warn "设备端未安装（$pkg）"
        if ($Install) {
            if (-not (Test-Path $apk)) {
                Bad "缺少 $apk"
                Step '先构建设备端：build.ps1 android  或  build.sh android'
            } else {
                Write-Host "     正在安装 $apk ..." -NoNewline
                $out = (& $adb -s $d install -r -g $apk 2>&1 | Out-String)
                if ($out -match 'Success') { Write-Host ' 完成' -ForegroundColor Green }
                else { Write-Host " 失败`n$out" -ForegroundColor Red }
            }
        } else {
            Step '加 -Install 参数可自动安装，或直接运行 start.cmd'
        }
    }

    Head '下一步'
    Step '运行 start.cmd 即可启动（会自动建端口反转、起中继、拉起设备端界面）'
    Write-Host ''
    exit 0
}

if ($unauth.Count -gt 0) {
    Warn '手机已连接，但没有授权这台电脑'
    Step '看手机屏幕，点「允许 USB 调试」；建议勾选「一律允许使用这台计算机进行调试」'
    Step '手机没弹窗时：开发者选项 → 撤销 USB 调试授权，然后重新插拔'
    exit 2
}

if ($offline.Count -gt 0) {
    Warn '设备离线'
    Step '拔插数据线，或重启手机后重试；也可以在手机上关闭再打开「USB 调试」'
    exit 2
}

# 走到这里说明 adb 完全没看到设备，用 USB 枚举结果区分原因
if ($android.Count -gt 0 -and -not $hasAdbIface) {
    Warn '系统能看到手机，但没有 ADB 接口'
    if ($hasWpdIface) {
        Step '当前只暴露了 MTP（文件传输）接口，说明「USB 调试」没生效'
    }
    Step '开发者选项 → 打开「USB 调试」；HyperOS 还需打开「USB 调试（安全设置）」'
    Step '若已打开仍无 ADB 接口：撤销 USB 调试授权后重新插拔'
    exit 2
}

Bad '手机在 USB 总线上完全不存在'
Step '1. 换 USB 口，直插主板后置口，不要经过集线器 / 扩展坞'
Step '2. 换一根确认能传文件的数据线（纯充电线只能供电，Windows 看不到设备）'
Step '3. 手机下拉通知栏 → USB 用途 → 选「传输文件 / MTP」，不要停在「仅充电」'
Step '4. 手机没反应时重启手机再插'
Write-Host ''
exit 3
