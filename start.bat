@echo off
rem Switch the console to UTF-8, otherwise non-ASCII text in this file is garbled in a GBK terminal.
chcp 65001 >nul 2>&1
rem Sentry supervisor start script (Windows)
rem
rem Usage:
rem   start.bat                  run in the foreground (Ctrl-C to stop)
rem   start.bat -addr :9000      extra flags are passed through to sentry verbatim
rem
rem It does just one thing: run sentry.exe, and after the process exits, decide whether to relaunch based on the exit code.
rem
rem   0      user stopped normally  -> exit the loop
rem   75     program requested restart -> relaunch immediately (the page clicked "one-click update" or "roll back")
rem   other  crash                 -> relaunch after a backoff (1->2->4… up to 60 seconds)
rem
rem Downloading, SHA256 verification, and binary swapping are not here; sentry does them all itself at startup
rem (the selfupdate package). The script stays foolproof; see the notes at the top of start.sh for details.

setlocal enabledelayedexpansion
cd /d "%~dp0"

set "BIN=sentry.exe"
if not exist "%BIN%" (
	echo [sentry] executable %BIN% not found 1>&2
	exit /b 1
)

set "RESTART_CODE=75"
set "MAX_DELAY=60"
set /a delay=1

:loop
"%BIN%" %*
set "code=!ERRORLEVEL!"

if "!code!"=="0" (
	echo [sentry] exited normally
	exit /b 0
)

if "!code!"=="%RESTART_CODE%" (
	rem Update/rollback is ready: after relaunch, sentry completes the swap at startup.
	echo [sentry] restart requested (applying the new version)…
	set /a delay=1
	goto loop
)

echo [sentry] abnormal exit ^(code=!code!^), restarting in !delay!s 1>&2
rem timeout fails in a redirected console, so fall back to ping (an N-second delay needs N+1 pings).
set /a pings=!delay!+1
ping -n !pings! 127.0.0.1 >nul 2>&1
set /a delay=!delay!*2
if !delay! gtr %MAX_DELAY% set /a delay=%MAX_DELAY%
goto loop
