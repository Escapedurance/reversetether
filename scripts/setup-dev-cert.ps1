# Create and optionally trust a local self-signed Code Signing certificate
# for ReverseTether desktop builds (rvt.exe).
#
# KEEP THIS FILE ASCII-ONLY (PowerShell 5.1 UTF-8 without BOM compatibility).
#
# Usage:
#   .\scripts\setup-dev-cert.ps1 -InstallTrust
#   .\scripts\setup-dev-cert.ps1 -InstallTrust -ExportCer .\dist\rvt-dev-cert.cer
#   .\scripts\setup-dev-cert.ps1 -Force -InstallTrust
param(
    [string]$Subject = "CN=ReverseTether Local Dev",
    [int]$Days = 1825,
    [switch]$InstallTrust,
    [string]$ExportCer = "",
    [switch]$Force
)

$ErrorActionPreference = "Stop"

$existing = Get-ChildItem Cert:\CurrentUser\My -CodeSigningCert -ErrorAction SilentlyContinue |
    Where-Object { $_.Subject -eq $Subject -and $_.NotAfter -gt (Get-Date) } |
    Sort-Object NotAfter -Descending |
    Select-Object -First 1

if ($existing -and -not $Force) {
    $cert = $existing
    Write-Host "==> Reusing existing code-signing certificate:"
    Write-Host "    Subject:    $($cert.Subject)"
    Write-Host "    Thumbprint: $($cert.Thumbprint)"
    Write-Host "    NotAfter:   $($cert.NotAfter)"
} else {
    Write-Host "==> Creating self-signed code-signing certificate ($Subject, valid $Days days)..."
    $cert = New-SelfSignedCertificate `
        -Type CodeSigningCert `
        -Subject $Subject `
        -CertStoreLocation "Cert:\CurrentUser\My" `
        -KeyAlgorithm RSA `
        -KeyLength 3072 `
        -HashAlgorithm SHA256 `
        -KeyExportPolicy Exportable `
        -NotAfter (Get-Date).AddDays($Days)
    Write-Host "    Created: $($cert.Thumbprint)"
}

$tmpCer = Join-Path $env:TEMP ("rvt-codesign-" + $cert.Thumbprint + ".cer")
try {
    Export-Certificate -Cert $cert -FilePath $tmpCer -Force | Out-Null

    if ($ExportCer) {
        $parent = Split-Path -Parent $ExportCer
        if ($parent -and -not (Test-Path $parent)) {
            New-Item -ItemType Directory -Force -Path $parent | Out-Null
        }
        Copy-Item -Path $tmpCer -Destination $ExportCer -Force
        Write-Host "==> Exported public certificate: $ExportCer"
    }

    if ($InstallTrust) {
        Write-Host "==> Installing public certificate into CurrentUser\Root and CurrentUser\TrustedPublisher..."
        Import-Certificate -FilePath $tmpCer -CertStoreLocation "Cert:\CurrentUser\Root" | Out-Null
        Import-Certificate -FilePath $tmpCer -CertStoreLocation "Cert:\CurrentUser\TrustedPublisher" | Out-Null
        Write-Host "    OK: local builds signed with this cert will verify as Valid on this user profile."
    } else {
        Write-Host "    Tip: re-run with -InstallTrust so Windows recognizes signatures from this cert as Valid."
    }
}
finally {
    if (Test-Path $tmpCer) {
        Remove-Item -Path $tmpCer -Force -ErrorAction SilentlyContinue
    }
}

Write-Host ""
Write-Host "Next step: run .\build.ps1 desktop (auto-detects '$Subject', or set `$env:RVT_SIGN_THUMBPRINT='$($cert.Thumbprint)')."
