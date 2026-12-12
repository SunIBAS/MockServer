@echo off
rem Mock Server - LAN mode.
rem WARNING: /admin becomes reachable by everyone on this network.
rem Set a management token first (recommended):
rem     set MOCK_ADMIN_TOKEN=change-me
cd /d "%~dp0"
if "%MOCK_ADMIN_TOKEN%"=="" (
  echo [WARN] MOCK_ADMIN_TOKEN is not set: anyone on this network can open /admin and change rules.
  echo        Set it before continuing, e.g.  set MOCK_ADMIN_TOKEN=change-me
  pause
)
mock_server.exe -addr 0.0.0.0:8080 -db mock_server.db
pause
