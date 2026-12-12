@echo off
rem Mock Server - cache proxy (this machine only)
rem For LAN access use start-lan.bat
cd /d "%~dp0"
mock_server.exe -addr 127.0.0.1:8080 -db mock_server.db
pause
