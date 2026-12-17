@echo off
setlocal
"%~dp0bin\personal.exe" -stop
if errorlevel 1 (
  echo Could not stop automatically. Check Windows Settings, Network and Internet, Proxy.
  pause
  exit /b 1
)
echo Stop requested. The client restores the saved proxy settings before exit.
