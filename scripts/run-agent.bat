@echo off
setlocal
cd /d "%~dp0.." || exit /b 1

if not exist ".state\agent-1\" mkdir ".state\agent-1"
if not exist ".state\agent-1\" exit /b 1

set "DEVICE_ID=1"
set "STATE_DIR=.state\agent-1"
set "POLL_INTERVAL=5s"
go run .\cmd\agent
exit /b %ERRORLEVEL%
