@echo off
rem Mock Server - cache proxy (this machine only)
rem Listen address: uses the value saved in the admin settings page.
rem First run (nothing saved yet) falls back to 127.0.0.1:8080.
rem For LAN access use start-lan.bat
cd /d "%~dp0\.."
if not exist "bin\mock_server.exe" (
  echo [ERROR] bin\mock_server.exe not found. Run scripts\build.bat first (double-click to build).
  pause
  exit /b 1
)
rem No -addr on purpose: an explicit flag would override the saved setting.
rem -db is only passed for the legacy single-file layout so it gets split on startup.
set "DBARG="
if exist "data\system.db" goto :run
if exist "data\mock_server.db" set "DBARG=-db data\mock_server.db"
:run
bin\mock_server.exe %DBARG%
pause
