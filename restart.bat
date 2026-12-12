@echo off
setlocal EnableExtensions
rem ============================================================
rem  Mock Server - rebuild and restart
rem
rem  1) Build to mock_server.new.exe first: a failed build leaves
rem     the running instance untouched.
rem  2) Stop only processes whose executable path is exactly
rem     <this folder>\mock_server.exe. Other listeners on port
rem     8080 (for example simple-gateway.exe) are never touched.
rem  3) Replace the exe and start with mock_server.db. Existing
rem     rules and cache entries are preserved (columns are added
rem     automatically on startup).
rem ============================================================
cd /d "%~dp0"

set "EXE=%~dp0mock_server.exe"
set "NEW=%~dp0mock_server.new.exe"
set "ADDR=127.0.0.1:8080"
set "DB=mock_server.db"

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

echo [3/4] Stopping old mock_server.exe from this folder...
powershell -NoProfile -ExecutionPolicy Bypass -Command "$exe='%~dp0mock_server.exe'; Get-Process -Name mock_server -ErrorAction SilentlyContinue | Where-Object { $_.Path -and ($_.Path -ieq $exe) } | ForEach-Object { Write-Host ('  stop PID ' + $_.Id); Stop-Process -Id $_.Id -Force }"

for /l %%i in (1,1,10) do (
  if not exist "%EXE%" goto :swap
  del /f /q "%EXE%" >nul 2>nul
  if not exist "%EXE%" goto :swap
  ping -n 2 127.0.0.1 >nul
)
echo [ERROR] mock_server.exe is still locked (maybe started from another folder).
echo         Stop it manually and run this script again.
echo         The new build is kept as mock_server.new.exe.
goto :end

:swap
move /y "%NEW%" "%EXE%" >nul
if errorlevel 1 (
  echo [ERROR] Failed to replace the executable. New build kept as mock_server.new.exe.
  goto :end
)

echo [4/4] Starting: http://%ADDR%/admin/
echo       Database: %DB% (migrated on startup, data preserved)
echo       Press Ctrl+C to stop the server.
echo.
"%EXE%" -addr %ADDR% -db "%DB%"

:end
echo.
pause
