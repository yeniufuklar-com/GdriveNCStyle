@echo off
chcp 65001 >nul
title GDrive Araclari - Windows Derleyici
echo =====================================================================
echo    GDrive Araclari - Windows Derleme Baslatiliyor...
echo =====================================================================
powershell -NoProfile -ExecutionPolicy Bypass -File "%~dp0scripts\build_windows.ps1" %*
if %ERRORLEVEL% NEQ 0 (
    echo.
    echo [HATA] Derleme sirasinda bir hata olustu! Hata Kodu: %ERRORLEVEL%
    pause
    exit /b %ERRORLEVEL%
)
echo.
pause
