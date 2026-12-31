# Reverse tethering build script (Windows PowerShell).
#
# KEEP THIS FILE ASCII-ONLY. PowerShell 5.1 decodes a .ps1 without a BOM as
# ANSI, so any non-ASCII byte corrupts quote pairing and the whole script dies
# with a "missing string terminator" parser error before a single line runs.
# Do not add Chinese here.
#
#   .\build.ps1 desktop             build desktop app only
#   .\build.ps1 ui                  build the web UI and sync it into internal/assets/dist
#   .\build.ps1 android             build 16KB-aligned mobile core.aar and rvt-tether.apk
#   .\build.ps1 all                 build UI and desktop app
#   .\build.ps1 all -Obfuscate      obfuscated build via garble (-literals -tiny -seed=random)
param(
    [string]$Target = "all",
    [switch]$Obfuscate
)

$ErrorActionPreference = "Stop"
$Root = Split-Path -Parent $MyInvocation.MyCommand.Path
Set-Location $Root

$Out = Join-Path $Root "dist"
$UiDist = Join-Path $Root "internal\assets\dist"
# Deploy directory constructed with Unicode escapes so this script stays ASCII-only.
$DeployDir = Join-Path $Root ([string]([char]0x6784) + [char]0x5EFA + [char]0x8BBE + [char]0x5907 + [char]0x7AEF)

# Sync-DeployFile copies a built artifact into the deploy directory.
# If the destination file is currently locked by a running process (e.g. rvt.exe),
# it stages a .pending copy and spawns a hidden background watcher that overwrites
# the file automatically as soon as the running process exits.
function Sync-DeployFile([string]$Src, [string]$Name) {
    if (-not (Test-Path $DeployDir) -or -not (Test-Path $Src)) { return }
    $dst = Join-Path $DeployDir $Name
    try {
        Copy-Item -Path $Src -Destination $dst -Force -ErrorAction Stop
        $pending = "$dst.pending"
        if (Test-Path $pending) { Remove-Item -Path $pending -Force -ErrorAction SilentlyContinue }
        Write-Host "    SYNC OK: $dst"
        return
    } catch {
        # Destination is likely locked by a running rvt.exe instance.
    }

    $pending = "$dst.pending"
    Copy-Item -Path $Src -Destination $pending -Force
    $b64Src = [Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes($pending))
    $b64Dst = [Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes($dst))
    $waitScript = @"
`$src = [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String('$b64Src'))
`$dst = [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String('$b64Dst'))
while (Test-Path `$src) {
    try {
        Move-Item -Path `$src -Destination `$dst -Force -ErrorAction Stop
        break
    } catch {
        Start-Sleep -Milliseconds 500
    }
}
"@
    Start-Process -FilePath "powershell.exe" `
        -ArgumentList @("-NoProfile", "-ExecutionPolicy", "Bypass", "-WindowStyle", "Hidden", "-Command", $waitScript) `
        -WindowStyle Hidden | Out-Null
    Write-Host "    SYNC DEFERRED: $dst is in use; staged $pending and will auto-overwrite once it exits" -ForegroundColor Yellow
}

# Resolve-GoExe finds go even when it is not on PATH.
#
# The Go toolchain is commonly installed outside PATH on Windows (zip install,
# per-user sdk dirs). Without this the script dies at Assert-Cmd with
# "Command not found: go" even though go is present on disk.
function Resolve-GoExe {
    $cmd = Get-Command go -ErrorAction SilentlyContinue
    if ($cmd) { return $cmd.Source }

    $candidates = @(
        (Join-Path $env:USERPROFILE "bin\gosdk\go\bin\go.exe"),
        (Join-Path $env:USERPROFILE "sdk\go\bin\go.exe"),
        (Join-Path $env:USERPROFILE "go\bin\go.exe"),
        (Join-Path $env:LOCALAPPDATA "Programs\Go\bin\go.exe"),
        (Join-Path $env:ProgramFiles "Go\bin\go.exe"),
        "C:\Go\bin\go.exe"
    )
    foreach ($c in $candidates) {
        if ($c -and (Test-Path $c)) { return $c }
    }
    return $null
}

# Prepend the discovered Go bin dir to PATH so plain "go" calls work below.
$goExe = Resolve-GoExe
if ($goExe) {
    $goDir = Split-Path -Parent $goExe
    if (($env:PATH -split ';') -notcontains $goDir) {
        $env:PATH = "$goDir;$env:PATH"
    }
}

function Assert-Cmd([string]$Name) {
    if (-not (Get-Command $Name -ErrorAction SilentlyContinue)) {
        throw "Command not found: $Name"
    }
}

function Resolve-GarbleExe {
    $cmd = Get-Command garble -ErrorAction SilentlyContinue
    if ($cmd) { return $cmd.Source }
    $cand = Join-Path $env:USERPROFILE "go\bin\garble.exe"
    if (Test-Path $cand) { return $cand }
    return $null
}

function Invoke-GoBuild([string]$Ldflags, [string]$OutPath, [string]$Pkg) {
    $fullLdflags = "$Ldflags -buildid=".Trim()
    if ($Obfuscate) {
        $garble = Resolve-GarbleExe
        if (-not $garble) {
            throw "garble not found. Install it with: go install mvdan.cc/garble@latest"
        }
        Write-Host "    [obfuscate] using garble (-literals -tiny -seed=random)" -ForegroundColor Cyan
        & $garble -literals -tiny -seed=random build -trimpath -ldflags $fullLdflags -o $OutPath $Pkg
    } else {
        go build -trimpath -ldflags $fullLdflags -o $OutPath $Pkg
    }
    if ($LASTEXITCODE -ne 0) { throw "go build failed for $Pkg" }
}

# Get-NdkCompiler locates the NDK cross compiler for a given architecture.
# Returns $null when the NDK is not installed.
function Get-NdkCompiler([string]$Arch) {
    $name = switch ($Arch) {
        "arm"   { "armv7a-linux-androideabi21-clang.cmd" }
        "amd64" { "x86_64-linux-android21-clang.cmd" }
        default { return $null }
    }

    $roots = @()
    foreach ($envName in @("ANDROID_HOME", "ANDROID_SDK_ROOT")) {
        $v = [Environment]::GetEnvironmentVariable($envName)
        if ($v) { $roots += $v }
    }
    $roots += "$env:LOCALAPPDATA\Android\Sdk"
    $roots += "$env:USERPROFILE\bin\android-sdk"

    foreach ($r in $roots) {
        $ndkRoot = Join-Path $r "ndk"
        if (-not (Test-Path $ndkRoot)) { continue }
        foreach ($ndk in Get-ChildItem $ndkRoot -Directory -ErrorAction SilentlyContinue) {
            $bin = Get-ChildItem (Join-Path $ndk.FullName "toolchains\llvm\prebuilt") -Directory -ErrorAction SilentlyContinue |
                   ForEach-Object { Join-Path $_.FullName "bin" } |
                   Where-Object { Test-Path (Join-Path $_ $name) }
            foreach ($b in $bin) { return (Join-Path $b $name) }
        }
    }
    return $null
}

# Invoke-Winres regenerates the Windows resource object (.syso) that carries
# the VERSIONINFO block, the manifest and the icon.
#
# Those are what make the exe look like a normal signed-up application in the
# file properties sheet and in firewall / antivirus prompts. Without them the
# binary looks like an anonymous Go blob and heuristics are much more likely
# to flag it.
#
# The resource definition lives in winres/winres.json because this script must
# stay ASCII-only (see the header note) and the product strings are Chinese.
function Invoke-Winres {
    $winres = Join-Path $env:USERPROFILE "go\bin\go-winres.exe"
    if (-not (Test-Path $winres)) {
        $cmd = Get-Command go-winres -ErrorAction SilentlyContinue
        if ($cmd) { $winres = $cmd.Source }
    }

    $syso = Join-Path $Root "cmd\rvt\rsrc_windows_amd64.syso"
    if (-not (Test-Path $winres)) {
        if (Test-Path $syso) {
            Write-Host "    keep existing version resource (go-winres not installed)" -ForegroundColor Yellow
        } else {
            Write-Host "    no version resource: run 'go install github.com/tc-hib/go-winres@latest'" -ForegroundColor Yellow
        }
        return
    }

    Write-Host "==> Generating Windows version resource"
    # Build-Desktop blanks GOOS/GOARCH to avoid inheriting an Android target;
    # go-winres expands %GOARCH% and chokes on the empty value, so pass it explicitly.
    & $winres make --arch "amd64,386" --in "winres/winres.json" --out "cmd/rvt/rsrc"
    if ($LASTEXITCODE -ne 0) { throw "go-winres failed" }
}

function Build-Ui {
    Assert-Cmd "node"
    Assert-Cmd "npm"
    Write-Host "==> Building web UI"
    Push-Location (Join-Path $Root "web")
    try {
        npm install --no-audit --no-fund
        if ($LASTEXITCODE -ne 0) { throw "npm install failed" }
        npm run build
        if ($LASTEXITCODE -ne 0) { throw "npm run build failed" }
    }
    finally { Pop-Location }

    if (Test-Path $UiDist) { Remove-Item $UiDist -Recurse -Force }
    New-Item -ItemType Directory -Force -Path $UiDist | Out-Null
    Copy-Item (Join-Path $Root "web\dist\*") $UiDist -Recurse -Force
    Write-Host "    OK: $UiDist"
}

function Sign-DesktopExe([string]$ExePath) {
    $thumb = $env:RVT_SIGN_THUMBPRINT
    $cert = $null
    if ($thumb) {
        $cert = Get-Item "Cert:\CurrentUser\My\$thumb" -ErrorAction SilentlyContinue
        if (-not $cert) {
            $cert = Get-Item "Cert:\LocalMachine\My\$thumb" -ErrorAction SilentlyContinue
        }
    } else {
        $cert = Get-ChildItem Cert:\CurrentUser\My -CodeSigningCert -ErrorAction SilentlyContinue |
            Where-Object { $_.Subject -eq "CN=ReverseTether Local Dev" -and $_.NotAfter -gt (Get-Date) } |
            Select-Object -First 1
    }
    if (-not $cert) {
        Write-Host "    SIGN SKIP: no code-signing cert found (run .\scripts\setup-dev-cert.ps1 -InstallTrust or set RVT_SIGN_THUMBPRINT)" -ForegroundColor Yellow
        return
    }
    $timestampUrl = $env:RVT_TIMESTAMP_URL
    if (-not $timestampUrl -and $cert.Issuer -ne $cert.Subject) {
        $timestampUrl = "http://timestamp.digicert.com"
    }
    if ($timestampUrl) {
        $sig = Set-AuthenticodeSignature -FilePath $ExePath -Certificate $cert -HashAlgorithm SHA256 -TimestampServer $timestampUrl
        if ($sig.Status -eq "NotSigned" -or -not $sig.SignerCertificate) {
            Write-Host "    SIGN WARN: timestamp server failed ($timestampUrl), retrying without timestamp" -ForegroundColor Yellow
            $sig = Set-AuthenticodeSignature -FilePath $ExePath -Certificate $cert -HashAlgorithm SHA256
        }
    } else {
        $sig = Set-AuthenticodeSignature -FilePath $ExePath -Certificate $cert -HashAlgorithm SHA256
    }
    if ($sig.Status -eq "NotSigned" -or -not $sig.SignerCertificate) {
        throw "Failed to sign ${ExePath}: $($sig.Status) - $($sig.StatusMessage)"
    }
    Write-Host "    SIGN OK: $($cert.Subject) ($($sig.Status))"
}

function Build-Desktop {
    if (-not (Get-Command go -ErrorAction SilentlyContinue)) {
        throw "go not found. Install Go 1.27+, or put go.exe under $env:USERPROFILE\bin\gosdk\go\bin."
    }
    New-Item -ItemType Directory -Force -Path $Out | Out-Null
    Write-Host "==> Building desktop app"
    # Build-Device exports GOOS=android into this process. If it ran earlier in
    # the same session, a cross-targeted GOOS would silently turn the desktop
    # build into an Android binary. Reset to the host target explicitly.
    $env:GOOS = ""
    $env:GOARCH = ""
    $env:CGO_ENABLED = "0"
    # GOHOSTOS ignores GOOS/GOARCH, so it always reflects this machine.
    $hostOs = (& go env GOHOSTOS).Trim()
    $exe = if ($hostOs -eq "windows") { "rvt.exe" } else { "rvt" }
    # On Windows use the GUI subsystem so double-clicking never shows a console window.
    $ldflags = if ($hostOs -eq "windows") { "-s -w -H=windowsgui" } else { "-s -w" }
    if ($hostOs -eq "windows") { Invoke-Winres }
    Invoke-GoBuild -Ldflags $ldflags -OutPath (Join-Path $Out $exe) -Pkg "./cmd/rvt"
    if ($hostOs -eq "windows") { Sign-DesktopExe (Join-Path $Out $exe) }
    Write-Host "    OK: $Out\$exe"
    if ($hostOs -eq "windows") { Sync-DeployFile (Join-Path $Out $exe) $exe }
}

function Build-Device {
    Write-Host "    SKIP: standalone root binary (cmd/rvtdev) has been retired; use '.\build.ps1 android' for App mode APK." -ForegroundColor Yellow
}

function Resolve-AndroidSdk {
    foreach ($envName in @("ANDROID_HOME", "ANDROID_SDK_ROOT")) {
        $v = [Environment]::GetEnvironmentVariable($envName)
        if ($v -and (Test-Path $v)) { return $v }
    }
    foreach ($cand in @("$env:USERPROFILE\bin\android-sdk", "$env:LOCALAPPDATA\Android\Sdk")) {
        if ($cand -and (Test-Path $cand)) { return $cand }
    }
    return $null
}

function Build-Android {
    Assert-Cmd "go"
    $gomobile = Get-Command gomobile -ErrorAction SilentlyContinue
    if (-not $gomobile) {
        $cand = Join-Path $env:USERPROFILE "go\bin\gomobile.exe"
        if (Test-Path $cand) {
            $env:PATH = (Split-Path -Parent $cand) + ";" + $env:PATH
        } else {
            throw "gomobile not found. Install it from mobile module: go -C mobile install golang.org/x/mobile/cmd/gomobile"
        }
    }

    $sdk = Resolve-AndroidSdk
    if (-not $sdk) { throw "Android SDK not found. Set ANDROID_HOME." }
    $env:ANDROID_HOME = $sdk

    $ndkDir = Get-ChildItem (Join-Path $sdk "ndk") -Directory -ErrorAction SilentlyContinue | Sort-Object Name -Descending | Select-Object -First 1
    if (-not $ndkDir) { throw "Android NDK not found under $sdk\ndk" }
    $env:ANDROID_NDK_HOME = $ndkDir.FullName

    # Enforce 16KB ELF PT_LOAD page alignment for Android 15+/16KB-page devices.
    $pageFlags = "-Wl,-z,max-page-size=16384 -Wl,-z,common-page-size=16384"
    $env:CGO_LDFLAGS = $pageFlags

    Write-Host "==> Building 16KB-aligned mobile core.aar (NDK $($ndkDir.Name))"
    Push-Location (Join-Path $Root "mobile")
    try {
        & gomobile bind -v "-target=android/arm64,android/arm" "-androidapi=26" "-javapkg=com.rvt" "-ldflags=-s -w -extldflags=-Wl,-z,max-page-size=16384" -o "android\app\libs\core.aar" ./core
        if ($LASTEXITCODE -ne 0) { throw "gomobile bind failed" }
    }
    finally {
        $env:CGO_LDFLAGS = ""
        Pop-Location
    }

    # Prefer JDK 17 for Gradle 8.13 compatibility when host default Java is newer (e.g. JDK 25).
    $jdk17 = Join-Path $env:USERPROFILE "bin\jdk17"
    if (Test-Path $jdk17) {
        $env:JAVA_HOME = $jdk17
    }

    $gradle = Get-Command gradle -ErrorAction SilentlyContinue
    $gradleExe = if ($gradle) { $gradle.Source } else { Join-Path $env:USERPROFILE "bin\gradle-8.13\bin\gradle.bat" }
    if (-not (Test-Path $gradleExe)) {
        throw "gradle not found. Install Gradle 8.13 or put gradle.bat on PATH."
    }

    Write-Host "==> Assembling rvt-tether.apk (Gradle will also enforce 16KB ELF check)"
    Push-Location (Join-Path $Root "mobile\android")
    try {
        & $gradleExe assembleDebug --no-daemon --offline
        if ($LASTEXITCODE -ne 0) { throw "Gradle assembleDebug failed" }
    }
    finally { Pop-Location }

    $apkOut = Join-Path $Root "mobile\android\app\build\outputs\apk\debug\app-debug.apk"
    $zipalign = Get-ChildItem (Join-Path $sdk "build-tools") -Recurse -Filter "zipalign.exe" -ErrorAction SilentlyContinue | Sort-Object FullName -Descending | Select-Object -First 1
    if ($zipalign) {
        Write-Host "==> Verifying 16KB APK zipalign ($($zipalign.FullName))"
        & $zipalign.FullName -c -P 16 4 $apkOut
        if ($LASTEXITCODE -ne 0) { throw "APK failed 16KB zipalign verification" }
    }

    Sync-DeployFile $apkOut "rvt-tether.apk"
}

# Record everything to build.log. When the build is triggered from start.vbs
# the console flashes and closes, so without a log the user has no way to see
# why it failed.
$Log = Join-Path $Root "build.log"
$transcript = $false
try {
    Start-Transcript -Path $Log -Force | Out-Null
    $transcript = $true
} catch {
    Write-Host "    (cannot open build.log, continuing without a log)"
}

try {
    switch ($Target) {
        "desktop" { Build-Desktop }
        "device"  { Build-Device }
        "ui"      { Build-Ui }
        "android" { Build-Android }
        "all"     { Build-Ui; Build-Desktop }
        default   { Write-Host "Usage: .\build.ps1 [desktop|ui|android|all]"; exit 2 }
    }
}
catch {
    Write-Host ""
    Write-Host "BUILD FAILED: $($_.Exception.Message)" -ForegroundColor Red
    Write-Host "Full log: $Log" -ForegroundColor Yellow
    throw
}
finally {
    if ($transcript) { try { Stop-Transcript | Out-Null } catch {} }
}
