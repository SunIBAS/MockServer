@echo off
rem Mock Server - LAN mode.
rem WARNING: /admin becomes reachable by everyone on this network.
rem Set a management token first (recommended):
rem     set MOCK_ADMIN_TOKEN=change-me
rem
rem This script intentionally passes -addr 0.0.0.0:8080 so the first start also
rem works before any address is saved. To use the address saved in the admin
rem settings page instead, run scripts\start.bat.
cd /d "%~dp0\.."
if not exist "bin\mock_server.exe" (
  echo [ERROR] bin\mock_server.exe not found. Run scripts\build.bat first (double-click to build).
  pause
  exit /b 1
)
if "%MOCK_ADMIN_TOKEN%"=="" (
  echo [WARN] MOCK_ADMIN_TOKEN is not set: anyone on this network can open /admin and change rules.
  echo        Set it before continuing, e.g.  set MOCK_ADMIN_TOKEN=change-me
  pause
)
set "DBARG="
if exist "data\system.db" goto :run
if exist "data\mock_server.db" set "DBARG=-db data\mock_server.db"
:run
bin\mock_server.exe -addr 0.0.0.0:8080 %DBARG%
pause
