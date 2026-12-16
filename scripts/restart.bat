@echo off
setlocal EnableExtensions
rem ============================================================
rem  Mock Server - rebuild and restart
rem
rem  1) Build to bin\mock_server.new.exe first: a failed build leaves
rem     the running instance untouched.
rem  2) Stop only processes whose executable path is exactly
rem     bin\mock_server.exe. Other listeners on port
rem     8080 (for example simple-gateway.exe) are never touched.
rem  3) Replace the exe and start it. No -addr is passed: the listen address
rem     saved in the admin settings page (or the default) is used, so this
rem     script never overwrites the address configured in the UI. Existing
rem     rules and cache entries are preserved (columns are added automatically
rem     on startup).
rem ============================================================
cd /d "%~dp0\.."

set "EXE=%~dp0..\bin\mock_server.exe"
set "NEW=%~dp0..\bin\mock_server.new.exe"
rem No -addr on purpose: an explicit flag would override the saved setting.
rem -db is only passed for the legacy single-file layout (split on startup).
set "DBARG="
if not exist "data\system.db" if exist "data\mock_server.db" set "DBARG=-db data\mock_server.db"

echo [1/4] Checking Go toolchain...
where go >nul 2>nul
if errorlevel 1 (
  echo [ERROR] go not found in PATH. Install Go or add it to PATH.
  goto :end
)

echo [2/4] Building...
go build -o "%NEW%" .
if errorlevel 1 (
  if exist "%NEW%" del /f /q "%NEW%" >nul 2>nul
  echo [ERROR] Build failed. The running instance was not changed.
  goto :end
)

echo [3/4] Stopping old bin\mock_server.exe ...
powershell -NoProfile -ExecutionPolicy Bypass -File "%~dp0stop-mock.ps1" -Exe "%EXE%"

for /l %%i in (1,1,10) do (
  if not exist "%EXE%" goto :swap
  del /f /q "%EXE%" >nul 2>nul
  if not exist "%EXE%" goto :swap
  ping -n 2 127.0.0.1 >nul
)
echo [ERROR] bin\mock_server.exe is still locked (maybe started from another folder).
echo         Stop it manually and run this script again.
echo         The new build is kept as bin\mock_server.new.exe.
goto :end

:swap
move /y "%NEW%" "%EXE%" >nul
if errorlevel 1 goto :replace_failed

echo [4/4] Starting with the saved listen address (first run: http://127.0.0.1:8080/admin/)
echo       Change it in the admin settings page; takes effect after restart.
echo       Legacy data\mock_server.db is split on startup, existing data preserved.
echo       Press Ctrl+C to stop the server.
echo.
"%EXE%" %DBARG%
goto :end

:replace_failed
echo [ERROR] Failed to replace bin\mock_server.exe. New build kept as bin\mock_server.new.exe.

:end
echo.
pause
