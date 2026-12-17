$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.Runtime.WindowsRuntime
$null = [Windows.Networking.Connectivity.NetworkInformation, Windows.Networking.Connectivity, ContentType = WindowsRuntime]
$null = [Windows.Networking.NetworkOperators.NetworkOperatorTetheringManager, Windows.Networking.NetworkOperators, ContentType = WindowsRuntime]

$ext = [System.WindowsRuntimeSystemExtensions]
$asTaskOp = $ext.GetMethods() | Where-Object { $_.Name -eq 'AsTask' -and $_.GetParameters().Count -eq 1 -and $_.GetParameters()[0].ParameterType.Name -eq 'IAsyncOperation`1' } | Select-Object -First 1
$asTaskAct = $ext.GetMethod('AsTask', [Type[]]@([Windows.Foundation.IAsyncAction]))

function Wait-Op($op, $type) {
  $t = $asTaskOp.MakeGenericMethod($type).Invoke($null, @($op))
  $t.Wait(-1) | Out-Null
  $t.Result
}

function Wait-Act($act) {
  $t = $asTaskAct.Invoke($null, @($act))
  $t.Wait(-1) | Out-Null
}

function Emit($supported, $m, $err) {
  $ssid = ''
  $running = $false
  $clients = 0
  $max = 0
  if ($m) {
    $ssid = $m.GetCurrentAccessPointConfiguration().Ssid
    $running = ($m.TetheringOperationalState -eq 'On')
    $clients = $m.ClientCount
    $max = $m.MaxClientCount
  }
  $json = @{ supported = $supported; running = $running; ssid = $ssid; clients = $clients; maxClients = $max; error = $err } | ConvertTo-Json -Compress
  [regex]::Replace($json, '[^\x00-\x7F]', { param($m) '\u{0:x4}' -f [int][char]$m.Value })
}

$opResult = [Windows.Networking.NetworkOperators.NetworkOperatorTetheringOperationResult]
$p = [Windows.Networking.Connectivity.NetworkInformation]::GetInternetConnectionProfile()
if (-not $p) { Emit $false $null 'no_profile'; exit 0 }
$cap = [Windows.Networking.NetworkOperators.NetworkOperatorTetheringManager]::GetTetheringCapabilityFromConnectionProfile($p)
if ($cap -ne 'Enabled') { Emit $false $null ('capability:' + $cap); exit 0 }
$m = [Windows.Networking.NetworkOperators.NetworkOperatorTetheringManager]::CreateFromConnectionProfile($p)

switch ($env:RVT_HOTSPOT_ACTION) {
  'start' {
    if ($env:RVT_HOTSPOT_SSID -and $env:RVT_HOTSPOT_PASSWORD) {
      $c = $m.GetCurrentAccessPointConfiguration()
      $c.Ssid = $env:RVT_HOTSPOT_SSID
      $c.Passphrase = $env:RVT_HOTSPOT_PASSWORD
      Wait-Act ($m.ConfigureAccessPointAsync($c))
    }
    if ($m.TetheringOperationalState -ne 'On') {
      $r = Wait-Op ($m.StartTetheringAsync()) $opResult
      if ($r.Status -ne 'Success') { Emit $true $m ('start_failed:' + $r.Status + ' ' + $r.AdditionalErrorMessage); exit 0 }
    }
  }
  'stop' {
    if ($m.TetheringOperationalState -eq 'On') {
      $r = Wait-Op ($m.StopTetheringAsync()) $opResult
      if ($r.Status -ne 'Success') { Emit $true $m ('stop_failed:' + $r.Status); exit 0 }
    }
  }
}
Emit $true $m ''
