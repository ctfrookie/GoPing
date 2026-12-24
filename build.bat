@echo off
setlocal
cd /d "%~dp0"

echo ========================================
echo   GoPing - Windows GUI Build
echo ========================================
echo.

where go >nul 2>&1
if errorlevel 1 (
    echo [ERROR] Go is not installed or is not available in PATH.
    echo Download it from https://go.dev/dl/
    pause
    exit /b 1
)

if not exist "dist" mkdir "dist"

echo [1/2] Resolving dependencies...
go mod download
if errorlevel 1 goto :failed

echo [2/2] Building dist\GoPing.exe...
go build -trimpath -ldflags="-H=windowsgui -s -w" -o "dist\GoPing.exe" .
if errorlevel 1 goto :failed

echo.
echo Build completed successfully: %CD%\dist\GoPing.exe
echo.
pause
exit /b 0

:failed
echo.
echo [ERROR] Build failed. Review the messages above.
pause
exit /b 1
