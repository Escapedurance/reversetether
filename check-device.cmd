@echo off
rem Reverse Tethering - device self-check (wrapper; all text is in the .ps1)
setlocal
chcp 65001 >nul
cd /d "%~dp0"

powershell -NoProfile -ExecutionPolicy Bypass -File "%~dp0check-device.ps1" %*
set RC=%ERRORLEVEL%

if "%~1"=="" (
    echo.
    pause
)
exit /b %RC%
