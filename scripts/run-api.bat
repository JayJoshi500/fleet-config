@echo off
setlocal
cd /d "%~dp0.." || exit /b 1

if not exist ".state\" mkdir ".state"
if not exist ".state\" exit /b 1

set "SEED_DEMO=true"
set "DB_PATH=.state\fleet.db"
go run .\cmd\api
exit /b %ERRORLEVEL%
