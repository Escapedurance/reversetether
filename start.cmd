@echo off
rem rvt launcher (Windows).
rem
rem Keep this file ASCII-only: cmd.exe mis-parses UTF-8 batch files once the
rem code page changes, which silently turns echo lines into commands.
rem
rem IMPORTANT: a .cmd file ALWAYS opens a console window when double-clicked,
rem there is no way to suppress it from inside the batch file. So this script
rem does the only sane thing: it immediately hands over to start.vbs, which is
rem windowless, and exits. The console flashes for a fraction of a second.
rem
rem For a truly windowless launch, double-click dist\rvt.exe or start.vbs
rem directly instead.
setlocal
cd /d "%~dp0"

set "VBS=start.vbs"
set "EXE=dist\rvt.exe"

if /i "%~1"=="build" goto build
if /i "%~1"=="help"  goto help
if /i "%~1"=="-h"    goto help
if /i "%~1"=="--help" goto help

rem Hand over to the VBS launcher (creates nothing visible) and get out of the
rem way so this console closes immediately.
if exist "%VBS%" (
    start "" wscript.exe "%~dp0%VBS%"
    exit /b 0
)

rem No VBS launcher available: start the GUI executable directly.
if exist "%EXE%" (
    start "" "%EXE%" %*
    exit /b 0
)

echo.
echo   %EXE% not found.
echo   Build it first:  start.cmd build
echo.
pause
exit /b 1

:build
if not exist "%~dp0build.ps1" goto nobuildscript
powershell -NoProfile -ExecutionPolicy Bypass -File "%~dp0build.ps1" all
echo.
pause
exit /b 0

:help
echo.
echo   start.cmd          launch the desktop app (no console stays open)
echo   start.cmd build    build the desktop app, device agent and web UI
echo.
echo   To launch with zero flashing, double-click dist\rvt.exe or start.vbs
echo   instead of this file.
echo.
pause
exit /b 0

:nobuildscript
echo.
echo   build.ps1 not found next to this script.
pause
exit /b 1
