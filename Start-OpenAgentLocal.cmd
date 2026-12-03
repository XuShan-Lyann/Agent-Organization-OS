@echo off
setlocal
cd /d "%~dp0"
if not exist "data\local-workbench\OpenAgentLocal.exe" (
    echo Local workbench executable is missing. Build it with:
    echo go build -o data/local-workbench/OpenAgentLocal.exe ./cmd/cc-local-workbench
    pause
    exit /b 1
)
echo OpenAgent local workbench
echo Open http://127.0.0.1:14001/command-center/app in your browser.
echo Keep this window open while using the workbench; Ctrl+C stops it.
"data\local-workbench\OpenAgentLocal.exe"
pause
