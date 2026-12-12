@echo off
REM AirGap-LLM launcher for Windows. Keep this window open while you use AirGap-LLM.
cd /d "%~dp0"
if /i "%PROCESSOR_ARCHITECTURE%"=="ARM64" (
  if exist "AirGap-LLM-windows-arm64.exe" ( "AirGap-LLM-windows-arm64.exe" %* & goto :eof )
)
"AirGap-LLM-windows-x64.exe" %*
