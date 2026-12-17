@echo off
setlocal
cd /d "%~dp0.." || exit /b 1

set "API_UPSTREAM=http://localhost:8080"
set "PORT=3000"
go run .\cmd\ui
exit /b %ERRORLEVEL%
