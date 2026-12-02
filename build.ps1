# Reverse tethering build script (Windows PowerShell).
#
# KEEP THIS FILE ASCII-ONLY. PowerShell 5.1 decodes a .ps1 without a BOM as
# ANSI, so any non-ASCII byte corrupts quote pairing and the whole script dies
# with a "missing string terminator" parser error before a single line runs.
# Do not add Chinese here.
#
#   .\build.ps1 desktop   build desktop app only
#   .\build.ps1 device    build device-side standalone binaries
#   .\build.ps1 ui        build the web UI and sync it into internal/assets/dist
#   .\build.ps1 all       all of the above
param([string]$Target = "all")

$ErrorActionPreference = "Stop"
$Root = Split-Path -Parent $MyInvocation.MyCommand.Path
Set-Location $Root

$Out = Join-Path $Root "dist"
$UiDist = Join-Path $Root "internal\assets\dist"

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

# Get-NdkCompiler locates the NDK cross compiler for a given architecture.
# Returns $null when the NDK is not installed.
function Get-NdkCompiler([string]$Arch) {
    $name = switch ($Arch) {
        "arm"   { "armv7a-linux-androideabi21-clang" }
        "amd64" { "x86_64-linux-android21-clang" }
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
    go build -trimpath -ldflags $ldflags -o (Join-Path $Out $exe) ./cmd/rvt
    if ($LASTEXITCODE -ne 0) { throw "go build failed" }
    Write-Host "    OK: $Out\$exe"
}

function Build-Device {
    if (-not (Get-Command go -ErrorAction SilentlyContinue)) {
        throw "go not found. Install Go 1.27+, or put go.exe under $env:USERPROFILE\bin\gosdk\go\bin."
    }
    New-Item -ItemType Directory -Force -Path $Out | Out-Null
    Write-Host "==> Building device-side binaries"
    $env:CGO_ENABLED = "0"
    foreach ($arch in @("arm64", "arm", "amd64")) {
        Write-Host "    -> android/$arch"
        if ($arch -eq "arm64") {
            $env:GOOS = "android"
            $env:GOARCH = "arm64"
            $env:CC = ""
            go build -trimpath -ldflags "-s -w" -o (Join-Path $Out "rvtdev-$arch") ./cmd/rvtdev
            if ($LASTEXITCODE -ne 0) { throw "go build failed for $arch" }
            continue
        }

        # arm and amd64 need the NDK cross compiler to link.
        $cc = Get-NdkCompiler $arch
        if (-not $cc) {
            Write-Host "    skip ${arch}: Android NDK cross compiler not found (needed to link this arch)" -ForegroundColor Yellow
            continue
        }
        $env:CGO_ENABLED = "1"
        $env:GOOS = "android"
        $env:GOARCH = $arch
        $env:CC = $cc
        go build -trimpath -ldflags "-s -w" -o (Join-Path $Out "rvtdev-$arch") ./cmd/rvtdev
        if ($LASTEXITCODE -ne 0) { throw "go build failed for $arch" }
    }
    Write-Host "    OK: $Out\rvtdev-*"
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
        "all"     { Build-Ui; Build-Desktop; Build-Device }
        default   { Write-Host "Usage: .\build.ps1 [desktop|device|ui|all]"; exit 2 }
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
