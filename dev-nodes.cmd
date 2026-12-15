@echo off
setlocal
where pwsh.exe >nul 2>nul
if errorlevel 1 (
  echo PowerShell 7 is required to run local development nodes.
  pause
  exit /b 1
)
pwsh.exe -NoProfile -File "%~dp0scripts\dev-nodes.ps1" %*
set "result=%errorlevel%"
if not "%result%"=="0" pause
exit /b %result%
