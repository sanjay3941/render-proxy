@echo off
setlocal
if not exist "%~dp0bin\personal.exe" (
  echo Build and pair the Windows client first. See README.md.
  pause
  exit /b 1
)
echo Starting your personal Render proxy. Keep this window open.
echo Run Stop Proxy.cmd or press Ctrl+C to restore Windows settings.
"%~dp0bin\personal.exe" -system
if errorlevel 1 pause
