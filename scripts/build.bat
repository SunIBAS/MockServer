@echo off
setlocal EnableExtensions
rem ============================================================
rem  Mock Server - build only (double-click to produce bin\mock_server.exe)
rem  Does not start the server and does not touch data\mock_server.db.
rem  For build + start use scripts\restart.bat.
rem ============================================================
cd /d "%~dp0\.."

set "EXE=%~dp0..\bin\mock_server.exe"
set "NEW=%~dp0..\bin\mock_server.new.exe"

echo [1/3] Checking Go toolchain...
where go >nul 2>nul
if errorlevel 1 (
  echo [ERROR] go not found in PATH. Install Go or add it to PATH.
  goto :end
)

echo [2/3] Building to bin\mock_server.new.exe ...
go build -o "%NEW%" .
if errorlevel 1 (
  if exist "%NEW%" del /f /q "%NEW%" >nul 2>nul
  echo [ERROR] Build failed.
  goto :end
)

echo [3/3] Replacing bin\mock_server.exe ...
powershell -NoProfile -ExecutionPolicy Bypass -File "%~dp0stop-mock.ps1" -Exe "%EXE%"
ping -n 2 127.0.0.1 >nul
if exist "%EXE%" del /f /q "%EXE%" >nul 2>nul
if exist "%EXE%" goto :locked
move /y "%NEW%" "%EXE%" >nul
if errorlevel 1 goto :replace_failed
echo.
echo [OK] bin\mock_server.exe is up to date.
echo      Start it with scripts\start.bat, or double-click scripts\restart.bat to build and start.
goto :end

:locked
echo [ERROR] bin\mock_server.exe is still locked. Stop the running instance (maybe started from another folder) and run again.
echo         The new build is kept as bin\mock_server.new.exe.
goto :end

:replace_failed
echo [ERROR] Failed to replace bin\mock_server.exe. New build kept as bin\mock_server.new.exe.

:end
echo.
pause
